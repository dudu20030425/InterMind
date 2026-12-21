package indexing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"errors"
	"strconv"
	"time"
)

type Config struct {
	WorkerConcurrency, BatchSize    int
	Policy                          p.JobPolicy
	PollInterval, HeartbeatInterval time.Duration
}

func DefaultConfig() Config {
	return Config{WorkerConcurrency: 1, BatchSize: 16, Policy: p.DefaultJobPolicy(), PollInterval: 5 * time.Second, HeartbeatInterval: 15 * time.Second}
}

type Worker struct {
	repository *repo.MySQL
	embedding  p.Embedder
	index      p.IndexAdapter
	production *privateindex.LocalProduction
	config     Config
	spec       p.EmbeddingSpec
}
type Result struct {
	Claimed         bool
	JobID           uint64
	BuildID         p.Hash
	IndexAttempts   uint32
	Inputs, Batches int
	Outcome         string
}

func New(r *repo.MySQL, e p.Embedder, i p.IndexAdapter, c Config) (*Worker, error) {
	if e == nil || i == nil || p.CheckEmbeddingUse(e.Spec(), false) != nil || !i.Target().Fixture {
		return nil, p.ErrProductionIndexDisabled
	}
	return newWorker(r, e, i, nil, c)
}

// NewLocalProduction requires concrete, validated local model and index
// capabilities. It cannot be reached with fixture or injected implementations.
func NewLocalProduction(r *repo.MySQL, e *localembedding.LocalOllama, i *privateindex.LocalProduction, c Config) (*Worker, error) {
	if err := i.CheckUse(i.Target(), e.Spec(), true); err != nil {
		return nil, err
	}
	return newWorker(r, e, i, i, c)
}

func newWorker(r *repo.MySQL, e p.Embedder, i p.IndexAdapter, production *privateindex.LocalProduction, c Config) (*Worker, error) {
	if r == nil || e == nil || i == nil || e.Spec().Validate() != nil || !i.Target().Valid() || c.WorkerConcurrency != 1 || c.BatchSize < 1 || c.BatchSize > e.Spec().MaxBatchItems || c.Policy.Validate() != nil || c.PollInterval <= 0 || c.HeartbeatInterval <= 0 || c.HeartbeatInterval >= c.Policy.LeaseDuration {
		return nil, p.ErrInvalid
	}
	return &Worker{repository: r, embedding: e, index: i, production: production, config: c, spec: e.Spec()}, nil
}
func (w *Worker) build(ctx context.Context, c p.IndexClaim, out *Result) error {
	snapshot, err := w.repository.ReadIndexSnapshot(ctx, c.Execution)
	if err != nil {
		return err
	}
	files := map[uint64]p.ProjectFile{}
	for _, f := range snapshot.Files {
		files[f.FileID] = f
	}
	if _, _, err = p.NewIndexManifest(snapshot.Build, snapshot.Chunks); err != nil {
		return err
	}
	inputs := []p.EmbeddingInput{}
	flush := func() error {
		if len(inputs) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.repository.HeartbeatIndexJob(ctx, c.Execution, w.config.Policy); err != nil {
			return err
		}
		vectors, err := w.embedding.Embed(ctx, inputs)
		out.Batches++
		out.Inputs += len(inputs)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, p.ErrIndexIntegrity) || errors.Is(err, p.ErrDerivedLimit) || errors.Is(err, p.ErrProductionIndexDisabled) {
				return err
			}
			return p.ErrIndexTemporary
		}
		if len(vectors) != len(inputs) {
			return p.ErrIndexIntegrity
		}
		expected := map[string]p.EmbeddingInput{}
		for _, x := range inputs {
			expected[x.ChunkID] = x
		}
		records := []p.VectorRecord{}
		for _, v := range vectors {
			x, ok := expected[v.ChunkID]
			if !ok || x.InputHash != v.InputHash || !p.ValidVector(v.Vector, w.spec.Dimension) {
				return p.ErrIndexIntegrity
			}
			delete(expected, v.ChunkID)
			records = append(records, p.VectorRecord{VectorID: p.VectorIdentity(c.Build.BuildID, x.ChunkID), ChunkID: x.ChunkID, OwnerID: strconv.FormatUint(c.Build.Scope.OwnerID, 10), ProjectID: strconv.FormatUint(c.Build.Scope.ProjectID, 10), VersionID: strconv.FormatUint(c.Build.Scope.VersionID, 10), BuildID: c.Build.BuildID, ManifestHash: c.Build.ManifestHash, EmbeddingInputHash: x.InputHash, EmbeddingProfile: w.spec.Profile(), Vector: v.Vector, Visible: true})
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = w.repository.HeartbeatIndexJob(ctx, c.Execution, w.config.Policy); err != nil {
			return err
		}
		if err = w.index.Upsert(ctx, c.Build, records); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return p.ErrIndexTemporary
		}
		inputs = inputs[:0]
		return nil
	}
	bytes := 0
	for _, chunk := range snapshot.Chunks {
		if !chunk.Indexable {
			continue
		}
		_, raw, err := p.LocateChunk(files[chunk.FileID], chunk)
		if err != nil || chunk.EmbeddingInputHash == nil || p.HashBytes(raw) != *chunk.EmbeddingInputHash {
			return p.ErrIndexIntegrity
		}
		if len(raw) > w.spec.MaxInputBytes || len(raw) > w.spec.MaxBatchBytes {
			return p.ErrDerivedLimit
		}
		if len(inputs) >= w.config.BatchSize || bytes+len(raw) > w.spec.MaxBatchBytes {
			if err = flush(); err != nil {
				return err
			}
			bytes = 0
		}
		inputs = append(inputs, p.EmbeddingInput{ChunkID: chunk.ChunkID, InputHash: *chunk.EmbeddingInputHash, Text: string(raw)})
		bytes += len(raw)
	}
	return flush()
}
func (w *Worker) RunOnce(ctx context.Context) (Result, error) {
	var claim p.IndexClaim
	var err error
	if w.production == nil {
		claim, err = w.repository.ClaimIndexJob(ctx, w.config.Policy, w.spec, w.index.Target())
	} else {
		claim, err = w.repository.ClaimLocalProductionIndexJob(ctx, w.config.Policy, w.spec, w.production)
	}
	if errors.Is(err, repo.ErrNoJob) {
		return Result{Outcome: "idle"}, nil
	}
	if err != nil {
		return Result{}, err
	}
	out := Result{Claimed: true, JobID: claim.Execution.JobID, BuildID: claim.Build.BuildID, IndexAttempts: claim.IndexAttempts}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	hb, stop := context.WithCancel(work)
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(w.config.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hb.Done():
				done <- nil
				return
			case <-ticker.C:
				if e := w.repository.HeartbeatIndexJob(hb, claim.Execution, w.config.Policy); e != nil {
					if hb.Err() != nil {
						done <- nil
						return
					}
					cancel()
					done <- e
					return
				}
			}
		}
	}()
	err = w.build(work, claim, &out)
	var verified repo.VerifiedFixtureIndex
	var actual repo.VerifiedLocalIndex
	if err == nil {
		if w.production == nil {
			verified, err = w.repository.VerifyFixtureIndex(work, claim.Execution, w.index)
		} else {
			actual, err = w.repository.VerifyLocalProductionIndex(work, claim.Execution, w.production)
		}
	}
	stop()
	heartbeatErr := <-done
	if heartbeatErr != nil {
		out.Outcome = "ownership_uncertain"
		if errors.Is(heartbeatErr, repo.ErrLeaseLost) {
			out.Outcome = "lease_lost"
		}
		return out, heartbeatErr
	}
	if ctx.Err() != nil {
		out.Outcome = "cancelled"
		return out, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, repo.ErrLeaseLost) || errors.Is(err, repo.ErrNotFound) {
			out.Outcome = "lease_lost"
			return out, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			out.Outcome = "cancelled"
			return out, err
		}
		failure := p.FailureTemporary
		if errors.Is(err, p.ErrIndexIntegrity) || errors.Is(err, repo.ErrIntegrity) || errors.Is(err, p.ErrEmptyIndex) {
			failure = p.FailureIntegrity
		} else if errors.Is(err, p.ErrDerivedLimit) {
			failure = p.FailureCapacity
		} else if errors.Is(err, p.ErrInvalid) || errors.Is(err, repo.ErrConflict) {
			failure = p.FailureContract
		}
		if e := w.repository.FailIndexJob(ctx, claim.Execution, w.config.Policy, failure); e != nil {
			out.Outcome = "failure_unconfirmed"
			return out, e
		}
		out.Outcome = "retry"
		if failure != p.FailureTemporary || claim.IndexAttempts >= w.config.Policy.MaxAttempts {
			out.Outcome = "failed"
		}
		return out, err
	}
	if w.production == nil {
		err = w.repository.PublishFixtureIndex(ctx, claim.Execution, verified)
		out.Outcome = "fixture_ready"
	} else {
		err = w.repository.PublishLocalProductionIndex(ctx, claim.Execution, actual)
		out.Outcome = "production_ready"
	}
	if err != nil {
		out.Outcome = "publication_unconfirmed"
		return out, err
	}
	return out, nil
}
func (w *Worker) Run(ctx context.Context) error {
	for {
		out, err := w.RunOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && out.Outcome != "retry" && out.Outcome != "failed" && out.Outcome != "lease_lost" {
			return err
		}
		timer := time.NewTimer(w.config.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type Cleaner struct {
	Repository *repo.MySQL
	Indexes    map[p.IndexTarget]p.IndexAdapter
}

func (c Cleaner) RunProject(ctx context.Context, trustedOwner, project uint64) error {
	if c.Repository == nil {
		return p.ErrInvalid
	}
	plan, err := c.Repository.ReadCleanupPlan(ctx, trustedOwner, project)
	if err != nil {
		return err
	}
	for _, target := range plan.Targets {
		adapter := c.Indexes[target]
		if adapter == nil || adapter.Target() != target || !target.Fixture {
			return p.ErrProductionIndexDisabled
		}
		if err = adapter.DeleteProject(ctx, trustedOwner, project); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e := c.Repository.CleanupProjectMySQL(ctx, trustedOwner, project, false); e != nil {
				return e
			}
			return p.ErrIndexTemporary
		}
	}
	return c.Repository.CleanupProjectMySQL(ctx, trustedOwner, project, true)
}
