package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"reflect"
	"sort"
)

type ManagedService struct {
	repo       ImportRepository
	embed      EmbeddingBackend
	bound      BoundUpsertClient
	verify     VerificationBackend
	approval   ApprovalBackend
	newAttempt func() (string, error) // private entropy seam, never a request parameter
}

func NewManagedService(repo ImportRepository, e EmbeddingBackend, b BoundUpsertClient, v VerificationBackend, a ApprovalBackend) (*ManagedService, error) {
	if nilValue(repo) || nilValue(e) || nilValue(b.Client) || !physicalName(b.Database) || nilValue(v) || nilValue(a) {
		return nil, ErrConfig
	}
	return &ManagedService{repo: repo, embed: e, bound: b, verify: v, approval: a, newAttempt: newAttemptID}, nil
}

func newAttemptID() (string, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", ErrAttemptID
	}
	return hex.EncodeToString(bytes[:]), nil
}

// The request identity is generated once before Change and survives unknown
// outcomes. Stable task/content identities deliberately do not include it.
func (s *ManagedService) acquire(ctx context.Context, out ManagedResult, kind ChangeKind) (ManagedResult, error) {
	if err := contextError(ctx); err != nil {
		return out, err
	}
	if s.newAttempt == nil {
		return out, ErrAttemptID
	}
	id, err := s.newAttempt()
	if err != nil || !digestID(id) {
		return out, ErrAttemptID
	}
	out.AttemptID = id
	out.ExecutionToken = 0
	if err := contextError(ctx); err != nil {
		return out, err
	}
	return s.apply(ctx, out, TaskChange{Kind: kind, ImportID: out.State.ImportID, ExpectedVersion: out.State.Version, AttemptID: id})
}

func ownsExecution(out ManagedResult) bool {
	return out.StateKnown && digestID(out.AttemptID) && out.ExecutionToken != 0 && out.State.AttemptID == out.AttemptID && out.State.Executor == out.ExecutionToken
}
func repoError(raw error, ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return errors.Join(ErrJournal, err)
	}
	if errors.Is(raw, context.Canceled) {
		return errors.Join(ErrJournal, context.Canceled)
	}
	if errors.Is(raw, context.DeadlineExceeded) {
		return errors.Join(ErrJournal, context.DeadlineExceeded)
	}
	for _, kind := range []error{ErrConfig, ErrAttemptID, ErrConflict, ErrCAS, ErrBusy, ErrRecoveryRequired, ErrPlan, ErrPublished, ErrNotReady, ErrVerification, ErrResourceLimit} {
		if errors.Is(raw, kind) {
			return errors.Join(ErrJournal, kind)
		}
	}
	return safeError(ErrJournal, raw, ctx)
}
func (s *ManagedService) valid() bool {
	return s != nil && !nilValue(s.repo) && !nilValue(s.embed) && !nilValue(s.bound.Client) && !nilValue(s.verify) && !nilValue(s.approval)
}
func (s *ManagedService) loadGeneration(ctx context.Context, id string) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if !s.valid() {
		return GenerationState{}, ErrConfig
	}
	g, err := s.repo.Generation(ctx, id)
	if err != nil {
		return GenerationState{}, repoError(err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return g, err
	}
	m, err := normalizeManifest(g.Manifest)
	if err != nil || !reflect.DeepEqual(m, g.Manifest) || g.ManifestDigest != digestJSON(m) || m.GenerationID != id || m.Database != s.bound.Database {
		return g, ErrPlan
	}
	return g, nil
}
func (s *ManagedService) checkApproval(ctx context.Context, a DocumentApproval) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if a.Source.ValidateForEvidence() != nil {
		return ErrAuthorization
	}
	if err := s.approval.Check(ctx, cloneApproval(a)); err != nil {
		return safeError(ErrAuthorization, err, ctx)
	}
	return contextError(ctx)
}

func (s *ManagedService) RegisterGeneration(ctx context.Context, input GenerationManifest) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if !s.valid() {
		return GenerationState{}, ErrConfig
	}
	m, err := normalizeManifest(input)
	if err != nil {
		return GenerationState{}, err
	}
	if m.Database != s.bound.Database {
		return GenerationState{}, ErrConfig
	}
	for _, a := range m.Documents {
		if err := s.checkApproval(ctx, a); err != nil {
			return GenerationState{}, err
		}
	}
	g, err := s.repo.Register(ctx, m)
	if err != nil {
		if contextError(ctx) != nil {
			return g, safeError(ErrJournal, err, ctx)
		}
		loaded, readErr := s.repo.Generation(ctx, m.GenerationID)
		if readErr == nil && reflect.DeepEqual(loaded.Manifest, m) {
			return loaded, contextError(ctx)
		}
		return g, repoError(err, ctx)
	}
	return g, contextError(ctx)
}

func (s *ManagedService) loadTask(ctx context.Context, id string) (ManagedResult, error) {
	if err := contextError(ctx); err != nil {
		return ManagedResult{}, err
	}
	t, err := s.repo.Task(ctx, id)
	if err != nil {
		return ManagedResult{}, repoError(err, ctx)
	}
	return ManagedResult{State: t, StateKnown: true}, contextError(ctx)
}

// On a mutation error, an authoritative reread resolves a lost response only
// when the exact immutable operation stamp committed. No further side effect
// is allowed if the state cannot be read. No ExpectedVersion is rewritten.
func (s *ManagedService) apply(ctx context.Context, out ManagedResult, c TaskChange) (ManagedResult, error) {
	if err := contextError(ctx); err != nil {
		return out, err
	}
	acquiring := c.Kind == Acquire || c.Kind == AcquireRecovery
	if !digestID(out.AttemptID) || c.AttemptID != out.AttemptID || c.ImportID != out.State.ImportID {
		return out, ErrBusy
	}
	if acquiring {
		if c.Executor != 0 {
			return out, ErrConfig
		}
	} else if !ownsExecution(out) || c.Executor != out.ExecutionToken {
		return out, ErrBusy
	}
	t, err := s.repo.Change(ctx, c)
	if err == nil {
		out.State = t
		out.StateKnown = true
		if t.ImportID != c.ImportID || t.AttemptID != out.AttemptID || t.Executor == 0 {
			return out, ErrBusy
		}
		if acquiring {
			if t.LastCommand != changeID(c) || !t.Running || t.Status != Executing {
				return out, ErrBusy
			}
			out.ExecutionToken = t.Executor
		} else if t.Executor != out.ExecutionToken {
			return out, ErrBusy
		}
		return out, contextError(ctx)
	}
	if contextError(ctx) != nil {
		out.StateKnown = false
		return out, safeError(ErrJournal, err, ctx)
	}
	read, readErr := s.repo.Task(ctx, c.ImportID)
	if readErr != nil {
		out.StateKnown = false
		return out, repoError(readErr, ctx)
	}
	out.State = read
	out.StateKnown = true
	if contextError(ctx) != nil {
		return out, contextError(ctx)
	}
	// A CAS/Busy rejection is not a lost receipt. In particular a different
	// attempt's LastCommand can never establish ownership for this call.
	if errors.Is(err, ErrCAS) || errors.Is(err, ErrBusy) {
		return out, repoError(err, ctx)
	}
	if read.ImportID != c.ImportID || read.AttemptID != out.AttemptID || read.Executor == 0 {
		return out, errors.Join(repoError(err, ctx), ErrBusy)
	}
	if read.LastCommand == changeID(c) {
		if acquiring {
			if !read.Running || read.Status != Executing {
				return out, ErrBusy
			}
			out.ExecutionToken = read.Executor
		} else if read.Executor != out.ExecutionToken {
			return out, ErrBusy
		}
		return out, nil
	}
	return out, repoError(err, ctx)
}
func taskChange(t ImportState, kind ChangeKind) TaskChange {
	return TaskChange{Kind: kind, ImportID: t.ImportID, ExpectedVersion: t.Version, Executor: t.Executor, AttemptID: t.AttemptID}
}

func (s *ManagedService) fail(ctx context.Context, out ManagedResult, cause error) (ManagedResult, error) {
	if out.State.Running && ownsExecution(out) && contextError(ctx) == nil {
		next, err := s.apply(ctx, out, taskChange(out.State, ReleaseWriter))
		out = next
		if err != nil {
			cause = errors.Join(cause, err)
		}
	}
	if out.State.Running || !out.StateKnown {
		cause = errors.Join(cause, ErrRecoveryRequired)
	}
	return out, cause
}

func (s *ManagedService) Import(ctx context.Context, generationID string, b document.DocumentBundle) (ManagedResult, error) {
	g, err := s.loadGeneration(ctx, generationID)
	if err != nil {
		return ManagedResult{}, err
	}
	if document.ValidateBundle(b) != nil {
		return ManagedResult{}, ErrDocument
	}
	a, ok := approvalFor(g.Manifest, b.Document.DocumentID)
	if !ok || a.Source != b.Source || !reflect.DeepEqual(a.Document, b.Document) || a.SplitterVersion != b.SplitterVersion {
		return ManagedResult{}, ErrAuthorization
	}
	ids := make([]domain.ChunkID, len(b.Chunks))
	for i, c := range b.Chunks {
		ids[i] = c.ChunkID
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if !reflect.DeepEqual(ids, a.ChunkIDs) {
		return ManagedResult{}, ErrAuthorization
	}
	if err := s.checkApproval(ctx, a); err != nil {
		return ManagedResult{}, err
	}
	id, err := ImportID(g.Manifest, a)
	if err != nil {
		return ManagedResult{}, err
	}
	out, err := s.loadTask(ctx, id)
	if err != nil {
		return out, err
	}
	if out.State.Status == Verified {
		return out, nil
	}
	if out.State.Running {
		return out, ErrBusy
	}
	if g.Status != Staging {
		return out, ErrPublished
	}
	if out.State.Plan != nil {
		return out, ErrRecoveryRequired
	}
	out, err = s.acquire(ctx, out, Acquire)
	if err != nil {
		return out, err
	}
	cfg := importConfig(g.Manifest, a)
	if err := (milvusAdapter{client: s.bound.Client, config: cfg}).checkSchema(ctx); err != nil {
		return s.fail(ctx, out, err)
	}
	rs, err := prepareRecords(b, cfg)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	if err := embedRecords(ctx, s.embed, rs, cfg); err != nil {
		return s.fail(ctx, out, err)
	}
	p, err := freezeRecords(rs, g.Manifest, id)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	if validatePlan(p, g.Manifest, a) != nil {
		return s.fail(ctx, out, ErrPlan)
	}
	c := taskChange(out.State, SavePlan)
	c.Plan = p
	out, err = s.apply(ctx, out, c)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	out, err = s.writeFrozen(ctx, g, out, nil)
	if err != nil {
		return s.fail(ctx, out, err)
	}
	return s.verifyImport(ctx, g, out)
}

// ConfirmStopped is an explicit trusted-runtime assertion that the former call,
// including any cancellation-ignoring backend, has actually RETURNED. Never call
// it merely because a deadline elapsed. It is not lease expiry or takeover.
func (s *ManagedService) ConfirmStopped(ctx context.Context, id string, attemptID string, executor uint64) (ManagedResult, error) {
	if err := contextError(ctx); err != nil {
		return ManagedResult{}, err
	}
	if !s.valid() {
		return ManagedResult{}, ErrConfig
	}
	out, err := s.loadTask(ctx, id)
	out.AttemptID = attemptID
	if err != nil {
		return out, err
	}
	if !digestID(attemptID) || out.State.AttemptID != attemptID || out.State.Executor != executor || executor == 0 {
		return out, ErrCAS
	}
	out.ExecutionToken = executor
	if !out.State.Running {
		return out, nil
	}
	return s.apply(ctx, out, taskChange(out.State, ReleaseWriter))
}

func changeID(c TaskChange) string {
	// A plan's exact bytes are independently verified and pinned before acceptance.
	plan := ""
	if c.Plan != nil {
		plan = c.Plan.Digest
	}
	return digestJSON(struct {
		Kind              ChangeKind
		ID                string
		Version, Executor uint64
		Batch             int
		Plan, Proof       string
		AttemptID         string
	}{c.Kind, c.ImportID, c.ExpectedVersion, c.Executor, c.Batch, plan, c.Proof, c.AttemptID})
}
