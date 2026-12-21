package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
)

// Read-only projection binds Active.Version to the atomically saved publication
// receipt. Generation.Version is a different counter and cannot stand in for it.
type RetrievalPublication struct {
	Receipt        PublishReceipt
	Scope          domain.KnowledgeScope
	ManifestDigest string
	Proof          string
}

// Publication adds no mutation to the existing ImportRepository protocol. Future
// persistent repositories must provide an equally audited read-only projection.
func (r *MemoryImportRepository) Publication(ctx context.Context, id string) (RetrievalPublication, error) {
	if err := contextError(ctx); err != nil {
		return RetrievalPublication{}, err
	}
	if r == nil {
		return RetrievalPublication{}, ErrConfig
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := contextError(ctx); err != nil {
		return RetrievalPublication{}, err
	}
	g, err := r.auditGeneration(id)
	if err != nil {
		return RetrievalPublication{}, err
	}
	if g.state.Status != Published || g.state.Writer != "" || g.receipt == nil || g.request == nil {
		return RetrievalPublication{}, ErrNotReady
	}
	p, q := *g.receipt, *g.request
	if p.GenerationID != id || p.Active.GenerationID != id || p.Active.Version == 0 || p.GenerationVersion != g.state.Version || q.GenerationID != id || q.ExpectedVersion == ^uint64(0) || q.ExpectedVersion+1 != p.GenerationVersion || q.ExpectedActive.Version == ^uint64(0) || q.ExpectedActive.Version+1 != p.Active.Version || q.Proof != g.state.Proof || !digestID(q.Proof) {
		return RetrievalPublication{}, ErrPlan
	}
	return RetrievalPublication{p, g.state.Manifest.Scope, g.state.ManifestDigest, g.state.Proof}, nil
}
