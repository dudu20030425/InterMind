package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"sync"
)

type Identity struct {
	GenerationID   string                    `json:"generation_id"`
	ActiveVersion  uint64                    `json:"active_version"`
	ManifestDigest string                    `json:"manifest_digest"`
	Profile        indexing.EmbeddingProfile `json:"declared_embedding_profile"`
	QueryPolicy    string                    `json:"query_policy"`
	DatasetDigest  string                    `json:"dataset_digest"`
}
type CalibrationReport struct {
	Identity                Identity      `json:"pinned_identity"`
	Runs                    []PointReport `json:"calibration_runs"`
	ProviderWeightsVerified bool          `json:"provider_weights_verified"`
}
type HoldoutReport struct {
	Identity                Identity    `json:"frozen_identity"`
	Run                     PointReport `json:"holdout_run"`
	ProviderWeightsVerified bool        `json:"provider_weights_verified"`
}

// Experiment is a process-local offline workflow: calibrate one explicit grid,
// let a human explicitly freeze one tested point, then consume holdout once.
// It is not a persistent embargo system, optimizer, model factory or service.
type Experiment struct {
	mu          sync.Mutex
	config      indexing.EvidenceSelectorConfig
	repo        indexing.RetrievalRepository
	bound       indexing.BoundSearchClient
	approval    indexing.ApprovalBackend
	principal   access.Principal
	data        DatasetPair
	pinned      Identity
	calibrated  bool
	runs        map[Point]bool
	chosen      *Point
	holdoutUsed bool
}

// A real EvidenceSelector is always constructed. There is no injectable
// Retrieve function or caller-supplied Evidence list on this execution path.
func NewExperiment(cfg indexing.EvidenceSelectorConfig, repo indexing.RetrievalRepository, bound indexing.BoundSearchClient, approval indexing.ApprovalBackend, principal access.Principal, data DatasetPair) (*Experiment, error) {
	if err := data.Validate(); err != nil {
		return nil, err
	}
	if data.PendingSources {
		return nil, ErrPending
	}
	if _, err := indexing.NewEvidenceSelector(cfg, repo, bound, approval); err != nil {
		return nil, ErrParameters
	}
	score := *cfg.Policy.MinScore
	cfg.Policy.MinScore = &score
	cfg.Sources = append([]domain.SourceRecord(nil), cfg.Sources...)
	return &Experiment{config: cfg, repo: repo, bound: bound, approval: approval, principal: principal, data: freezeData(data), runs: map[Point]bool{}}, nil
}

func experimentError(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrIdentity
}
func (e *Experiment) identity(ctx context.Context) (Identity, error) {
	if ctx == nil || ctx.Err() != nil {
		return Identity{}, experimentError(ctx)
	}
	a, err := e.repo.Active(ctx, e.config.Retrieval.Registration.Scope)
	if err != nil {
		return Identity{}, experimentError(ctx)
	}
	g, err := e.repo.Generation(ctx, a.GenerationID)
	if err != nil || ctx.Err() != nil {
		return Identity{}, experimentError(ctx)
	}
	if a.GenerationID == "" || a.Version == 0 || g.Manifest.GenerationID != a.GenerationID || g.Status != indexing.Published || g.Writer != "" || len(g.ManifestDigest) != 64 || g.Manifest.Profile != e.config.Model.Profile || g.Manifest.Scope != e.config.Retrieval.Registration.Scope || g.Manifest.Database != e.bound.Database || len(g.Manifest.Documents) != len(e.data.Catalog) {
		return Identity{}, ErrIdentity
	}
	seen := map[string]bool{}
	for _, a := range g.Manifest.Documents {
		if seen[a.Source.SourceID] {
			return Identity{}, ErrIdentity
		}
		seen[a.Source.SourceID] = true
		if v, ok := e.data.Versions[a.Source.SourceID]; ok && v != a.Document.VersionID {
			return Identity{}, ErrIdentity
		}
	}
	for _, id := range e.data.Catalog {
		if !seen[id] {
			return Identity{}, ErrIdentity
		}
	}
	return Identity{a.GenerationID, a.Version, g.ManifestDigest, g.Manifest.Profile, e.config.Model.QueryPolicy, e.data.Digest()}, nil
}

func (e *Experiment) measure(ctx context.Context, point Point, cases []Case) (PointReport, error) {
	cfg := e.config
	cfg.Policy.MinScore = &point.MinScore
	selector, err := indexing.NewEvidenceSelector(cfg, e.repo, e.bound, e.approval)
	if err != nil {
		return PointReport{}, ErrParameters
	}
	outcomes := make([]Outcome, len(cases))
	for i, c := range cases {
		o := Outcome{CaseID: c.CaseID}
		id, err := e.identity(ctx)
		if err != nil {
			o.Err = err
		} else if id != e.pinned {
			o.Err = ErrIdentity
		} else {
			// Only raw Query, trusted Scope and TopK reach retrieval. No labels,
			// sufficiency flags, fact answers, anchors or model override are sent.
			o.Selection, o.Err = selector.Select(ctx, e.principal, domain.RetrievalRequest{Query: c.Query, Scope: cfg.Retrieval.Registration.Scope, TopK: point.TopK})
			id, err = e.identity(ctx)
			if err != nil || id != e.pinned {
				o.Selection = indexing.EvidenceSelectionResult{}
				o.Err = experimentError(ctx)
			}
		}
		outcomes[i] = o
	}
	return Calculate(MeasureConfig{Scope: cfg.Retrieval.Registration.Scope, Profile: cfg.Model.Profile, PolicyVersion: cfg.Policy.Version, Point: point}, e.data.Catalog, cases, outcomes)
}

func (e *Experiment) Calibrate(ctx context.Context, grid []Point) (CalibrationReport, error) {
	if e == nil {
		return CalibrationReport{}, ErrPhase
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.calibrated || e.chosen != nil || e.holdoutUsed {
		return CalibrationReport{}, ErrPhase
	}
	if len(grid) == 0 || len(grid) > 64 {
		return CalibrationReport{}, ErrParameters
	}
	seen := map[Point]bool{}
	for _, p := range grid {
		if p.validate(e.config.Retrieval.Registration.Scope) != nil || seen[p] {
			return CalibrationReport{}, ErrParameters
		}
		seen[p] = true
	}
	id, err := e.identity(ctx)
	if err != nil {
		return CalibrationReport{}, err
	}
	e.pinned = id
	report := CalibrationReport{Identity: id, Runs: []PointReport{}}
	for _, point := range grid {
		run, err := e.measure(ctx, point, e.data.Calibration)
		if err != nil {
			return CalibrationReport{}, err
		}
		report.Runs = append(report.Runs, run)
		e.runs[point] = run.ExecutionComplete
	}
	e.calibrated = true
	return report, nil
}

// Freeze performs no metric optimization and never observes Holdout labels or
// results to choose parameters. The caller must state the tradeoff externally.
func (e *Experiment) Freeze(point Point) error {
	if e == nil {
		return ErrPhase
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.calibrated || e.chosen != nil || e.holdoutUsed || !e.runs[point] {
		return ErrPhase
	}
	copy := point
	e.chosen = &copy
	return nil
}

func (e *Experiment) Holdout(ctx context.Context) (HoldoutReport, error) {
	if e == nil {
		return HoldoutReport{}, ErrPhase
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chosen == nil || e.holdoutUsed {
		return HoldoutReport{}, ErrPhase
	}
	e.holdoutUsed = true
	run, err := e.measure(ctx, *e.chosen, e.data.Holdout)
	if err != nil {
		return HoldoutReport{}, err
	}
	return HoldoutReport{Identity: e.pinned, Run: run}, nil
}
