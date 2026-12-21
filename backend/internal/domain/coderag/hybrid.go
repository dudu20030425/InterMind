package coderag

import p "ai-eino-interview-agent/internal/domain/project"

// Scores retain their lane-specific meaning. RRF is rank fusion, not confidence.
type VectorVote struct {
	Rank     int
	VectorID string
	Cosine   float32
}
type KeywordVote struct {
	Rank    int
	Score   float64
	Matches []SourceMatch
}
type SymbolVote struct {
	Rank, Grade int
	Matches     []SourceMatch
}
type RRFContributions struct{ Vector, Keyword, Symbol float64 }
type HybridCandidate struct {
	ChunkID               string
	Scope                 p.Scope
	BuildID, ManifestHash p.Hash
	Location              p.SourceLocation
	Source                []byte
	Vector                *VectorVote
	Keyword               *KeywordVote
	Symbol                *SymbolVote
	Contributions         RRFContributions
	RRFScore              float64
	// Exact rational key is bounded by the fixed k and lane rank maxima.
	RRFNumerator, RRFDenominator int64
	RRFRank, SeedRank            int
	ExactTarget                  bool
	SelectionReason              string
}
