package knowledge

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
)

// RetrievalBackend is a trusted, injected server dependency, never a client or
// LLM interface. It must execute exactly the supplied route and respect ctx.
// Results are unvalidated candidates. Data must not be modified concurrently
// during handoff/copy by Service; deep copying cannot fix concurrent writers.
// Service does not own, close or serialize access to this dependency: a shared
// backend must support concurrent calls. No real implementation is provided here.
type RetrievalBackend interface {
	Retrieve(ctx context.Context, route AuthorizedRoute, query string, topK int) (domain.RetrievalResult, error)
}
