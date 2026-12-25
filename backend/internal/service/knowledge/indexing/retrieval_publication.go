package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
)

// Read-only projection binds Active.Version to the atomically saved publication
// receipt. Generation.Version is a different counter and cannot stand in for it.
type RetrievalPublication struct {
	Receipt        PublishReceipt
	Scope          domain.KnowledgeScope
	ManifestDigest string
	Proof          string
}
