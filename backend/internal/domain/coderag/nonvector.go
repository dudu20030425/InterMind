package coderag

import p "ai-eino-interview-agent/internal/domain/project"

type SourceMatch struct {
	Kind, Term   string
	Frequency    int
	Contribution float64
	SymbolID     uint64
	// This is the original persisted relation, never an inferred runtime call.
	Occurrence *p.Occurrence
}

// SourceCandidate deliberately has no VectorID or COSINE score.
type SourceCandidate struct {
	ChunkID      string
	Scope        p.Scope
	Location     p.SourceLocation
	Source       []byte
	Channel      string
	ChannelRank  int
	KeywordScore *float64
	SymbolGrade  int
	Matches      []SourceMatch
}
