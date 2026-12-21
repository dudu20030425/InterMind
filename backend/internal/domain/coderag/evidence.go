package coderag

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"encoding/json"
)

type EvidenceOrigin string

const (
	SeedSource    EvidenceOrigin = "seed"
	ParentSource  EvidenceOrigin = "parent"
	ForwardSource EvidenceOrigin = "forward_definition"
	ReverseSource EvidenceOrigin = "reverse_reference"
)

type EvidenceRelation struct {
	Direction      EvidenceOrigin
	SeedChunkID    string
	AnchorSymbolID uint64
	Occurrence     p.Occurrence
}

type EvidenceParent struct {
	SeedChunkID string
	SymbolID    uint64
}

// EvidenceClosure identifies the enclosing function literal and its static use.
// A call association says nothing about whether the closure executes at runtime.
type EvidenceClosure struct {
	Span     p.ByteSpan
	Use      string
	CallSpan p.ByteSpan `json:",omitzero"`
}

type EvidenceRoleAnchor struct {
	Role                   EvidenceRole
	Span                   p.ByteSpan
	SymbolID, OccurrenceID uint64
	Rule                   string
	CallSourceSymbolID     uint64          `json:",omitempty"` // Exact caller for a Call anchor. SymbolID is its callee.
	Closure                EvidenceClosure `json:",omitzero"`
	ActionSpan             p.ByteSpan      `json:",omitzero"` // Concrete return or state update backing an Exception.
}

// EvidenceSeed keeps the original votes and rank on their own chunk and location.
type EvidenceSeed struct {
	ChunkID                      string
	Location                     p.SourceLocation
	Vector                       *VectorVote
	Keyword                      *KeywordVote
	Symbol                       *SymbolVote
	Contributions                RRFContributions
	RRFScore                     float64
	RRFNumerator, RRFDenominator int64
	RRFRank, SeedRank            int
	ExactTarget                  bool
	SelectionReason              string
}

type EvidenceTargetAnchor struct {
	SymbolID, OccurrenceID uint64
	Span                   p.ByteSpan
}

type CodeEvidence struct {
	EvidenceID      string
	Location        p.SourceLocation
	Source          string
	ChunkID         string // Only set for an actual persisted chunk with this exact range.
	Origins         []EvidenceOrigin
	Seeds           []EvidenceSeed
	Relations       []EvidenceRelation
	Parents         []EvidenceParent
	Roles           []EvidenceRoleAnchor
	Targets         []EvidenceTargetAnchor
	SelectionReason string
}

// Source identity is independent of the query, retrieval route and Build.
func SourceEvidenceID(scope p.Scope, loc p.SourceLocation) string {
	identity, _ := json.Marshal(struct {
		Protocol string
		Scope    p.Scope
		Locator  p.Locator
	}{"code-evidence-v1", scope, loc.Locator})
	return string(p.HashBytes(identity))
}

type EvidenceTarget struct {
	Hint        SymbolHint
	SymbolID    uint64 // Set only when the intent matches one persisted symbol.
	EvidenceIDs []string
	State       string                    // Whether the target was located in the final evidence.
	ByRole      map[EvidenceRole][]string `json:",omitempty"` // Effective evidence by role for this specific target.
}

// EvidenceCoverage counts effective roles. CodeEvidence.Roles retains raw source observations.
type EvidenceCoverage struct {
	RequiredRoles, FoundRoles, MissingRoles []EvidenceRole
	ByRole                                  map[EvidenceRole][]string
	Targets                                 []EvidenceTarget
	Gaps                                    []string
}

// EvidencePayload is the exact JSON envelope counted by an injected counter.
// Transport framing and other prompt content must be reserved by the caller.
type EvidencePayload struct {
	QueryID          string
	Purpose          Purpose
	Objective, Claim string
	Snapshot         p.IndexBuild
	FilterProfile    string
	Evidence         []CodeEvidence
	Coverage         EvidenceCoverage
}

type TokenState string

const (
	TokensUnknown    TokenState = "UNKNOWN"
	TokensCounted    TokenState = "COUNTED"
	TokensRestricted TokenState = "RESTRICTED"
)

type EvidenceTokens struct {
	State        TokenState
	Limit, Count int
}

type CodeEvidenceBundle struct {
	EvidencePayload
	Status  Status
	Skipped bool
	Tokens  EvidenceTokens
}
