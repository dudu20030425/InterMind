package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"reflect"
)

const (
	RawQueryV1                        = "raw-query-v1"
	DefaultSearchEF                   = 64
	MaxSearchEF                       = 1024
	ErrRetrievalRequest    indexError = "retrieval: invalid request or trusted route binding"
	ErrNoActiveGeneration  indexError = "retrieval: no published active generation"
	ErrActiveGeneration    indexError = "retrieval: invalid active generation"
	ErrGenerationChanged   indexError = "retrieval: active generation changed during request"
	ErrRetrievalRepository indexError = "retrieval: repository read failed"
	ErrQueryProfile        indexError = "retrieval: incompatible query embedding profile"
	ErrSearch              indexError = "retrieval: SDK search failed"
	ErrSearchResult        indexError = "retrieval: invalid SDK result"
	ErrRetrievedRecord     indexError = "retrieval: candidate does not match trusted generation records"
)

// Only readonly methods are reachable through the retrieval dependency.
type RetrievalRepository interface {
	Active(context.Context, domain.KnowledgeScope) (ActiveGeneration, error)
	Generation(context.Context, string) (GenerationState, error)
	Task(context.Context, string) (ImportState, error)
	Publication(context.Context, string) (RetrievalPublication, error)
}

var _ RetrievalRepository = (*MemoryImportRepository)(nil)

// The supplied model instance is bound by trusted initialization, not by a
// provider response or document. RawQueryV1 has no prefixes or normalization;
// compatibility with ExactChunkContentV1 is an explicit v1 model assumption.
type QueryEmbeddingBinding struct {
	Profile     EmbeddingProfile
	QueryPolicy string
	Backend     EmbeddingBackend
}
type RetrievalConfig struct {
	Registration access.Registration
	EF           int
}

type RetrievalAdapter struct {
	route    access.AuthorizedRoute
	repo     RetrievalRepository
	model    QueryEmbeddingBinding
	bound    BoundSearchClient
	approval ApprovalBackend
	ef       int
}

var _ access.RetrievalBackend = (*RetrievalAdapter)(nil)

// One adapter binds one registered scope. It is a trusted internal backend for
// knowledge.Service, not an independently authenticated HTTP or tool endpoint.
func NewRetrievalBackend(c RetrievalConfig, r RetrievalRepository, q QueryEmbeddingBinding, b BoundSearchClient, a ApprovalBackend) (*RetrievalAdapter, error) {
	if nilValue(r) || nilValue(q.Backend) || nilValue(b.Client) || nilValue(a) || q.Profile.Validate() != nil || q.QueryPolicy != RawQueryV1 || !c.Registration.Enabled || b.Database != c.Registration.Database {
		return nil, ErrConfig
	}
	if _, err := access.NewRegistry([]access.Registration{c.Registration}); err != nil {
		return nil, ErrConfig
	}
	if c.EF == 0 {
		c.EF = DefaultSearchEF
	}
	if c.EF < 1 || c.EF > MaxSearchEF {
		return nil, ErrConfig
	}
	return &RetrievalAdapter{route: access.AuthorizedRoute{Scope: c.Registration.Scope, Database: c.Registration.Database, Collection: c.Registration.Collection}, repo: r, model: q, bound: b, approval: a, ef: c.EF}, nil
}

func (r *RetrievalAdapter) active(ctx context.Context) (ActiveGeneration, error) {
	if err := contextError(ctx); err != nil {
		return ActiveGeneration{}, err
	}
	a, err := r.repo.Active(ctx, r.route.Scope)
	if err != nil {
		return ActiveGeneration{}, safeError(ErrRetrievalRepository, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return ActiveGeneration{}, err
	}
	if a.GenerationID == "" && a.Version == 0 {
		return a, ErrNoActiveGeneration
	}
	if !validText(a.GenerationID, 128) || a.Version == 0 {
		return a, ErrActiveGeneration
	}
	return a, nil
}

func (r *RetrievalAdapter) generation(ctx context.Context, a ActiveGeneration) (GenerationState, error) {
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	g, err := r.repo.Generation(ctx, a.GenerationID)
	if err != nil {
		return GenerationState{}, safeError(ErrRetrievalRepository, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	m, err := normalizeManifest(g.Manifest)
	if err != nil || !reflect.DeepEqual(m, g.Manifest) || m.GenerationID != a.GenerationID || m.Scope != r.route.Scope || m.Database != r.route.Database || m.Database != r.bound.Database || g.ManifestDigest != digestJSON(m) || g.Status != Published || g.Writer != "" || g.Version == 0 || !digestID(g.Proof) || len(g.Imports) != len(m.Documents) {
		return GenerationState{}, ErrActiveGeneration
	}
	imports := map[string]ImportSummary{}
	for _, s := range g.Imports {
		if !digestID(s.ImportID) || s.Status != Verified || s.Running || s.Version == 0 {
			return GenerationState{}, ErrActiveGeneration
		}
		if _, exists := imports[s.ImportID]; exists {
			return GenerationState{}, ErrActiveGeneration
		}
		imports[s.ImportID] = s
	}
	for _, d := range m.Documents {
		id, err := ImportID(m, d)
		if err != nil {
			return GenerationState{}, ErrActiveGeneration
		}
		if _, ok := imports[id]; !ok {
			return GenerationState{}, ErrActiveGeneration
		}
	}
	if m.Profile != r.model.Profile {
		return GenerationState{}, ErrQueryProfile
	}
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	p, err := r.repo.Publication(ctx, a.GenerationID)
	if err != nil {
		return GenerationState{}, safeError(ErrRetrievalRepository, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return GenerationState{}, err
	}
	if p.Receipt.Active != a || p.Receipt.GenerationID != a.GenerationID || p.Receipt.GenerationVersion != g.Version || p.Scope != m.Scope || p.ManifestDigest != g.ManifestDigest || p.Proof != g.Proof {
		return GenerationState{}, ErrActiveGeneration
	}
	return g, nil
}

func (r *RetrievalAdapter) checkCurrent(ctx context.Context, a DocumentApproval) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if a.Source.ValidateForEvidence() != nil {
		return ErrAuthorization
	}
	if err := r.approval.Check(ctx, cloneApproval(a)); err != nil {
		return safeError(ErrAuthorization, err, ctx)
	}
	return contextError(ctx)
}
