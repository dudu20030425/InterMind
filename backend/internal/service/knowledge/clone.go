package knowledge

import domain "ai-eino-interview-agent/internal/domain/knowledge"

// cloneResult preserves nil/empty lists and exact values, including invalid
// floats which validation will reject. Call only after bounding Evidence count.
// Strings and value-only records need no allocation. The backend must honor
// the handoff contract: copying is not synchronization with concurrent mutation.
func cloneResult(in domain.RetrievalResult) domain.RetrievalResult {
	out := in
	if in.Evidence == nil {
		return out
	}
	out.Evidence = make([]domain.Evidence, len(in.Evidence))
	for i, e := range in.Evidence {
		out.Evidence[i] = e
		if e.Score != nil {
			score := *e.Score
			out.Evidence[i].Score = &score
		}
		if versions := e.Document.TechnicalApplicability.Versions; versions != nil {
			out.Evidence[i].Document.TechnicalApplicability.Versions = make([]string, len(versions))
			copy(out.Evidence[i].Document.TechnicalApplicability.Versions, versions)
		}
	}
	return out
}
