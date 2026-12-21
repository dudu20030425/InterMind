package knowledge

import "fmt"

type RetrievalStatus string

const (
	RetrievalMatched RetrievalStatus = "matched"
	RetrievalNoMatch RetrievalStatus = "no_match"
)

// Scope must be chosen by trusted business code, not an unverified client/LLM.
// No physical collection, expression or arbitrary authorization filter exists.
type RetrievalRequest struct {
	Query string         `json:"query"`
	Scope KnowledgeScope `json:"scope"`
	TopK  int            `json:"top_k"`
}

func (r RetrievalRequest) Validate() error {
	if err := text("query", r.Query); err != nil {
		return err
	}
	if len(r.Query) > 4096 {
		return fmt.Errorf("query: exceeds 4096 UTF-8 bytes")
	}
	if err := r.Scope.Validate(); err != nil {
		return fmt.Errorf("scope: %w", err)
	}
	if r.TopK <= 0 || r.TopK > 20 {
		return fmt.Errorf("top_k: must be in [1,20]")
	}
	return nil
}

// Execution failure is a Go error from a future executor, never no_match.
// Nil/empty Evidence lists are equivalent for no_match in this Go contract;
// a future wire codec may enforce [] separately. No strict decoder is provided.
type RetrievalResult struct {
	Status   RetrievalStatus `json:"status"`
	Evidence []Evidence      `json:"evidence"`
}

func (r RetrievalResult) Validate() error {
	switch r.Status {
	case RetrievalMatched:
		if len(r.Evidence) == 0 {
			return fmt.Errorf("evidence: matched requires at least one item")
		}
	case RetrievalNoMatch:
		if len(r.Evidence) != 0 {
			return fmt.Errorf("evidence: no_match requires an empty list")
		}
	default:
		return fmt.Errorf("status: unsupported retrieval status")
	}
	seen := make(map[ChunkID]struct{}, len(r.Evidence))
	for i, e := range r.Evidence {
		if err := e.Validate(); err != nil {
			return fmt.Errorf("evidence[%d]: %w", i, err)
		}
		if _, ok := seen[e.Chunk.ChunkID]; ok {
			return fmt.Errorf("evidence[%d].chunk_id: duplicate", i)
		}
		seen[e.Chunk.ChunkID] = struct{}{}
	}
	return nil
}

func (r RetrievalResult) ValidateFor(request RetrievalRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if len(r.Evidence) > request.TopK {
		return fmt.Errorf("evidence: count exceeds request.top_k")
	}
	for i, e := range r.Evidence {
		if !e.Source.Scope.Equal(request.Scope) {
			return fmt.Errorf("evidence[%d].scope: does not match request.scope", i)
		}
	}
	return nil
}
