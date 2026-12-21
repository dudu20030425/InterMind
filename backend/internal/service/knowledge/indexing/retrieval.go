package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"sort"
)

func (r *RetrievalAdapter) Retrieve(ctx context.Context, route access.AuthorizedRoute, query string, topK int) (domain.RetrievalResult, error) {
	var zero domain.RetrievalResult
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	if r == nil || nilValue(r.repo) || nilValue(r.model.Backend) || nilValue(r.bound.Client) || nilValue(r.approval) {
		return zero, ErrConfig
	}
	request := domain.RetrievalRequest{Query: query, Scope: route.Scope, TopK: topK}
	if route != r.route || len(query) > 4096 || request.Validate() != nil || topK > r.ef {
		return zero, ErrRetrievalRequest
	}
	a, err := r.active(ctx)
	if err != nil {
		return zero, err
	}
	g, err := r.generation(ctx, a)
	if err != nil {
		return zero, err
	}
	for _, approval := range g.Manifest.Documents {
		if err := r.checkCurrent(ctx, approval); err != nil {
			return zero, err
		}
	}
	if err := r.checkReadSchema(ctx, g); err != nil {
		return zero, err
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	vectors, err := r.model.Backend.Embed(ctx, []string{query})
	if err != nil {
		return zero, safeError(ErrEmbedding, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	if len(vectors) != 1 {
		return zero, ErrVector
	}
	v, err := vector32(vectors[0], g.Manifest.Profile.Dimension)
	if err != nil {
		return zero, ErrVector
	}
	groups, err := r.search(ctx, g, v, topK)
	if err != nil {
		return zero, err
	}
	result, used, err := r.convert(ctx, g, groups, topK)
	if err != nil {
		return zero, err
	}
	// Recheck only the actual candidate documents, once each and deterministically.
	for _, approval := range g.Manifest.Documents {
		if used[approval.Document.DocumentID] {
			if err := r.checkCurrent(ctx, approval); err != nil {
				return zero, err
			}
		}
	}
	sort.Slice(result.Evidence, func(i, j int) bool {
		a, b := result.Evidence[i], result.Evidence[j]
		if *a.Score != *b.Score {
			return *a.Score > *b.Score
		}
		return a.Chunk.ChunkID < b.Chunk.ChunkID
	})
	if result.ValidateFor(request) != nil {
		return zero, ErrSearchResult
	}
	latest, err := r.active(ctx)
	if err != nil {
		return zero, err
	}
	if latest != a {
		return zero, ErrGenerationChanged
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	return result, nil
}
