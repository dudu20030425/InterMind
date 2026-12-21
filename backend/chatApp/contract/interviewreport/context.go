// Package interviewreport defines deterministic report sources, not model verdicts.
package interviewreport

import (
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

const SchemaVersion uint16 = 1

type Context struct {
	SchemaVersion uint16     `json:"schema_version"`
	Scope         p.Scope    `json:"scope"`
	ReadyVersion  uint64     `json:"ready_version"`
	Ended         bool       `json:"ended"`
	Questions     []Question `json:"questions"`
	Errors        []Error    `json:"errors"`
	Statistics    Statistics `json:"statistics"`
}
type Question struct {
	QuestionIndex     int32             `json:"question_index"`
	TopicID           string            `json:"topic_id"`
	Question          string            `json:"question"`
	Answer            string            `json:"answer"`
	Answered          bool              `json:"answered"`
	PublishedStrategy strategy.Strategy `json:"published_strategy"`
	TargetErrorID     string            `json:"target_error_id"`
	Assessment        *p.AssessmentDTO  `json:"assessment"`
	Canonical         *p.CanonicalRun   `json:"canonical"`
	FactSources       []p.FactSource    `json:"fact_sources"`
}
type Error struct {
	Record       p.ErrorRecordDTO `json:"record"`
	Source       p.FactSource     `json:"source"`
	Observations []Observation    `json:"observations"`
}
type Observation struct {
	Event             p.EventDTO     `json:"event"`
	ObservationRunID  *uint64        `json:"observation_run_id"`
	QuestionRef       *p.DialogueRef `json:"question_ref"`
	UnconfirmedReason string         `json:"unconfirmed_reason"`
	AssociationError  *p.ErrorDTO    `json:"association_error"`
}
type Statistics struct {
	Published                int     `json:"published"`
	Answered                 int     `json:"answered"`
	Unanswered               []int32 `json:"unanswered"`
	Errors                   int     `json:"errors"`
	E1                       int     `json:"e1"`
	E2                       int     `json:"e2"`
	E3                       int     `json:"e3"`
	Resolved                 int     `json:"resolved"`
	Partial                  int     `json:"partial"`
	Unresolved               int     `json:"unresolved"`
	Detected                 int     `json:"detected"`
	Challenged               int     `json:"challenged"`
	UnknownClaims            int     `json:"unknown_claims"`
	CorrectClaims            int     `json:"correct_claims"`
	NoCheckableAnswers       int     `json:"no_checkable_answers"`
	QualityExecutionFailures int     `json:"quality_execution_failures"`
	FactExecutionFailures    int     `json:"fact_execution_failures"`
	QualityCanceled          int     `json:"quality_canceled_or_deadline"`
	FactCanceled             int     `json:"fact_canceled_or_deadline"`
	QualityNotStarted        int     `json:"quality_not_started"`
	FactNotStarted           int     `json:"fact_not_started"`
	FullSuccess              int     `json:"full_success"`
	PartialSuccess           int     `json:"partial_success"`
	AssessmentFailures       int     `json:"assessment_failures"`
	AssociationFailures      int     `json:"association_failures"`
	UnconfirmedObservations  int     `json:"unconfirmed_observations"`
}

// Metadata lives in an existing report JSON column, once on its first element.
// Context is the complete traceable source; never an unversioned prose summary.
type Metadata struct {
	SchemaVersion   uint16  `json:"schema_version"`
	Kind            string  `json:"kind"`
	GenerationState string  `json:"generation_state"`
	ContextHash     string  `json:"context_hash"`
	OutputHash      string  `json:"output_hash"`
	Context         Context `json:"context"`
}
