// Package factverification defines pure extraction contracts. All classifications
// and preliminary judgments are supplied claims, not verified evidence. There is
// no model execution, authorization, persistence, routing or error lifecycle here.
package factverification

import "ai-eino-interview-agent/chatApp/contract/intervieweval"

const (
	SchemaV1           = "fact-extraction/v1"
	MaxAnswerBytes     = 16 << 10
	MaxClaims          = 12
	MaxSpans           = 12
	MaxConditions      = 8
	MaxTextBytes       = 2 << 10
	MaxIdentifierBytes = 128
	MaxCanonicalBytes  = 64 << 10
)

// OwnerScope mirrors interviewpersist.Scope / repository.OwnerKey to avoid
// importing persistence's feedback/strategy/agent dependency graph. Every field
// must come from a trusted server caller. Validation cannot establish ownership.
type OwnerScope struct {
	UserID    uint64 `json:"user_id"`
	ReportID  uint64 `json:"report_id"`
	SessionID string `json:"session_id"`
}

// InputRef is an equivalent current-answer reference: DialogueID and
// QuestionIndex correspond to interviewpersist.DialogueRef. AnswerHash uses
// this package's own domain, NOT interviewpersist.TextHash. No RunID exists yet.
type InputRef struct {
	Owner         OwnerScope `json:"owner"`
	AttemptID     string     `json:"attempt_id"`
	QuestionIndex int32      `json:"question_index"`
	DialogueID    uint64     `json:"dialogue_id"`
	AnswerHash    string     `json:"answer_hash"`
}

// QuoteSpan is an exact UTF-8 byte half-open interval [Start, End).
type QuoteSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type SpeechAct string

const (
	Assertion     SpeechAct = "assertion"
	Opinion       SpeechAct = "opinion"
	Question      SpeechAct = "question"
	Hypothesis    SpeechAct = "hypothesis"
	Quotation     SpeechAct = "quotation"
	SpeechUnknown SpeechAct = "unknown"
)

type PublicCheckability string

const (
	PublicTechnical     PublicCheckability = "public_technical"
	PrivateProject      PublicCheckability = "private_project"
	PublicNotApplicable PublicCheckability = "not_applicable"
	PublicUnknown       PublicCheckability = "unknown"
)

type Criticality string

const (
	Core               Criticality = "core"
	Secondary          Criticality = "secondary"
	CriticalityUnknown Criticality = "unknown"
)

// ContextStatus describes what was expressed, not whether missing context is
// unnecessary. Unknown preserves ambiguity; NotExpressed asserts no expression.
type ContextStatus string

const (
	ContextUnknown ContextStatus = "unknown"
	NotExpressed   ContextStatus = "not_expressed"
	Expressed      ContextStatus = "expressed"
)

type Conditions struct {
	Status ContextStatus `json:"status"`
	Texts  []string      `json:"texts"`
}
type VersionContext struct {
	Status ContextStatus `json:"status"`
	Text   string        `json:"text"`
}
type Negation string

const (
	Affirmed        Negation = "affirmed"
	Negated         Negation = "negated"
	NegationUnknown Negation = "unknown"
)

// CandidateSemantics is auxiliary supplied information, never an NLP proof.
// Empty strings explicitly mean absent; quantifiers/units can also stay in text.
type CandidateSemantics struct {
	Subject    string `json:"subject"`
	Relation   string `json:"relation"`
	Object     string `json:"object"`
	Quantifier string `json:"quantifier"`
}
type AtomicClaim struct {
	ClaimID              string                  `json:"claim_id"`
	Ordinal              int                     `json:"ordinal"`
	InputRef             InputRef                `json:"input_ref"`
	QuoteSpans           []QuoteSpan             `json:"quote_spans"`
	LegacyQuote          string                  `json:"legacy_quote"`
	ClaimText            string                  `json:"claim_text"`
	ClaimType            intervieweval.ClaimType `json:"claim_type"`
	Candidates           CandidateSemantics      `json:"candidates"`
	Negation             Negation                `json:"negation"`
	Conditions           Conditions              `json:"conditions"`
	VersionContext       VersionContext          `json:"version_context"`
	Comparison           string                  `json:"comparison"`
	Formula              string                  `json:"formula"`
	SpeechAct            SpeechAct               `json:"speech_act"`
	PublicCheckability   PublicCheckability      `json:"public_checkability"`
	Criticality          Criticality             `json:"criticality"`
	ExtractionVersion    string                  `json:"extraction_version"`
	ModelDeclaredProfile string                  `json:"model_declared_profile"`
}
type PreliminaryVerdict string

const (
	ProvisionalCorrect   PreliminaryVerdict = "provisional_correct"
	ProvisionalIncorrect PreliminaryVerdict = "provisional_incorrect"
	PreliminaryUnknown   PreliminaryVerdict = "unknown"
)

// PreliminarySeverity is deliberately distinct from lifecycle severity.
type PreliminarySeverity string

const (
	SeverityNone PreliminarySeverity = "none"
	SeverityE1   PreliminarySeverity = "E1"
	SeverityE2   PreliminarySeverity = "E2"
	SeverityE3   PreliminarySeverity = "E3"
)

// Reason is model reasoning, not an external evidence citation. Nothing here
// confirms an error, resolves an old error, or asserts a final verdict.
type PreliminaryLLM struct {
	Verdict    PreliminaryVerdict  `json:"verdict"`
	Severity   PreliminarySeverity `json:"severity"`
	Reason     string              `json:"reason"`
	Correction string              `json:"correction"`
}
type CoverageStatus string

const (
	DeclaredComplete    CoverageStatus = "declared_complete"
	DeclaredIncomplete  CoverageStatus = "declared_incomplete"
	NoCheckableClaims   CoverageStatus = "no_checkable_claims"
	UncertainCandidates CoverageStatus = "uncertain_candidates"
)

// Coverage is a model declaration, not a completeness proof or execution status.
// Incomplete can be empty with a reason. Invalid input/execution returns error.
type ExtractionCoverage struct {
	Status CoverageStatus `json:"status"`
	Reason string         `json:"reason"`
}
type ExtractionEntry struct {
	Claim       AtomicClaim    `json:"claim"`
	Preliminary PreliminaryLLM `json:"preliminary"`
}

// ExtractionEnvelope is extraction/precheck only, not VerificationEnvelope.
// All collections must be nonnil. Callers must not mutate them concurrently.
type ExtractionEnvelope struct {
	SchemaVersion        string             `json:"schema_version"`
	InputRef             InputRef           `json:"input_ref"`
	ExtractionVersion    string             `json:"extraction_version"`
	Coverage             ExtractionCoverage `json:"coverage"`
	Entries              []ExtractionEntry  `json:"entries"`
	ModelDeclaredProfile string             `json:"model_declared_profile"`
}
