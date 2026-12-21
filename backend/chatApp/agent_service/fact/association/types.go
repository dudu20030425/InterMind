// Package association proposes cross-round relations; it owns no error IDs,
// lifecycle, persistence command or follow-up budget. History is trusted server
// data from the owned SourceResolver, never model-selected database identifiers.
package association

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
)

type Relation string

const (
	Same        Relation = "same_error"
	Paraphrase  Relation = "paraphrase_same_error"
	Corrected   Relation = "corrected"
	Partly      Relation = "partly_corrected"
	Independent Relation = "independent_new_error"
	// IndependentFact is a verified Correct fact that does not match any
	// historical error. It is deliberately distinct from Independent (new
	// error) and can never be selected for discovery or error resolution.
	IndependentFact Relation = "independent_fact"
	Unconfirmed     Relation = "unconfirmed"
	Recurrence      Relation = "recurrence"
)

type HistoryErrorSource struct {
	Record                    st.ErrorRecord
	Source                    p.FactSource
	CanonicalRun              p.CanonicalRun
	Question, Answer, TopicID string
	EvidenceStatus            string // independently_verified / legacy_unavailable
	Verification              *fact.VerificationEnvelope
	VerificationV2            *fact.VerificationEnvelopeV2
}
type HistorySnapshot struct {
	Owner                    p.Scope
	Version                  uint64
	PublishedTarget, TopicID string
	PublishedStrategy        strategy.Strategy
	Errors                   []HistoryErrorSource
}
type Proposal struct {
	ClaimID                string
	FactIndex              int
	ErrorID                string
	OriginalSource         p.FactSource
	Relation               Relation
	Status, Basis, Reason  string
	ScopeComparison        string
	OldQuote, CurrentQuote string
	Covered, Missing       []string
}
type Plan struct {
	InputRef                                                      fv.InputRef
	SnapshotVersion                                               uint64
	Proposals                                                     []Proposal // source Ordinal; never removes/reindexes canonical facts
	DiscoverFactIndices, RepeatedFactIndices, DeferredFactIndices []int
	CandidateCount, PairCount, GenerateCalls                      int
	ModelStatus                                                   string
	ModelErrorCode                                                string
	Target                                                        *TargetDiagnostic
}

// TargetDiagnostic is fixed-vocabulary operational evidence for the error
// bound to the current CORRECTIVE question. It never carries claim, answer or
// source text.
type TargetDiagnostic struct {
	TargetErrorID    string
	MatchResult      string
	Coverage         string
	StateTransition  string
	UnresolvedReason string
}
type Current struct {
	Envelope        fact.VerificationEnvelope
	Answer, TopicID string
}

type CurrentV2 struct {
	Envelope        fact.VerificationEnvelopeV2
	Answer, TopicID string
}

func decisive(c fv.ClaimVerification) bool {
	return c.FinalizationStatus == fv.Finalized && (c.FinalVerdict == ie.VerdictCorrect || c.FinalVerdict == ie.VerdictIncorrect)
}
