// Package interviewpersist defines versioned persistence contracts and pure
// recovery. It performs no I/O. Hashes detect content changes, not authenticity.
package interviewpersist

import (
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

const (
	SchemaV1           uint16 = 1
	MaxEventBytes             = 64 << 10
	MaxAssessmentBytes        = 1 << 20
	MaxSnapshotBytes          = 4 << 20
	MaxStringBytes            = 64 << 10
	MaxErrorDepth             = 4
	MaxErrorNodes             = 8
)

type Scope struct {
	UserID    uint64 `json:"user_id"`
	ReportID  uint64 `json:"report_id"`
	SessionID string `json:"session_id"`
}

// DialogueRef contains no raw question/answer. Hashes cover exact UTF-8 text.
type DialogueRef struct {
	DialogueID    uint64 `json:"dialogue_id"`
	QuestionIndex int32  `json:"question_index"`
	QuestionHash  string `json:"question_hash"`
	AnswerHash    string `json:"answer_hash"`
}
type InputDTO struct {
	SchemaVersion uint16        `json:"schema_version"`
	Domain        string        `json:"domain"`
	Difficulty    string        `json:"difficulty"`
	Current       DialogueRef   `json:"current"`
	History       []DialogueRef `json:"history"`
}

type ErrorCode string
type ErrorStage string

const (
	ExecutionFailed      ErrorCode  = "execution_failed"
	ContextCanceled      ErrorCode  = "context_canceled"
	DeadlineExceeded     ErrorCode  = "deadline_exceeded"
	AllAssessmentsFailed ErrorCode  = "both_assessments_failed"
	StageQuality         ErrorStage = "quality"
	StageFact            ErrorStage = "fact"
	StageAssessment      ErrorStage = "assessment"
	StageRouter          ErrorStage = "router"
	StageInterviewer     ErrorStage = "interviewer"
	StageWorkflow        ErrorStage = "workflow"
)

// SafeMessage is a fixed code-specific string, never err.Error().
type ErrorDTO struct {
	Code        ErrorCode  `json:"code"`
	Stage       ErrorStage `json:"stage"`
	Category    string     `json:"category"`
	SafeMessage string     `json:"safe_message"`
	Retryable   bool       `json:"retryable"`
	Causes      []ErrorDTO `json:"causes"`
}
type RoleDTO[T any] struct {
	Status feedback.ExecutionStatus `json:"status"`
	Value  *T                       `json:"value"`
	Error  *ErrorDTO                `json:"error"`
}
type AssessmentStatus string

const (
	FullSuccess        AssessmentStatus = "full_success"
	PartialSuccess     AssessmentStatus = "partial_success"
	AssessmentDegraded AssessmentStatus = "degraded"
	AssessmentFailed   AssessmentStatus = "failed"
	AssessmentCanceled AssessmentStatus = "canceled"
	AssessmentDeadline AssessmentStatus = "deadline"
	PreflightFailed    AssessmentStatus = "preflight_failed"
)

type WorkflowStatus string

const (
	NotRun                   WorkflowStatus = "not_run"
	Stopped                  WorkflowStatus = "stopped"
	Generated                WorkflowStatus = "generated"
	InterviewerFailed        WorkflowStatus = "interviewer_failed"
	RoutingFailed            WorkflowStatus = "routing_failed"
	WorkflowAssessmentFailed WorkflowStatus = "assessment_failed"
	WorkflowCanceled         WorkflowStatus = "canceled"
	WorkflowDeadline         WorkflowStatus = "deadline"
)

type DecisionDTO struct {
	BaseVersion uint64            `json:"base_version"`
	Budget      strategy.Budget   `json:"budget"`
	Decision    strategy.Decision `json:"decision"`
}
type AssessmentDTO struct {
	SchemaVersion         uint16                                   `json:"schema_version"`
	Scope                 Scope                                    `json:"scope"`
	RunID                 uint64                                   `json:"run_id"`
	AttemptID             string                                   `json:"attempt_id"`
	Input                 InputDTO                                 `json:"input"`
	Quality               RoleDTO[intervieweval.QualityAssessment] `json:"quality"`
	Fact                  RoleDTO[intervieweval.FactAssessment]    `json:"fact"`
	Status                AssessmentStatus                         `json:"assessment_status"`
	Error                 *ErrorDTO                                `json:"assessment_error"`
	WorkflowStatus        WorkflowStatus                           `json:"workflow_status"`
	WorkflowError         *ErrorDTO                                `json:"workflow_error"`
	Decision              *DecisionDTO                             `json:"decision"`
	SelectedFactIndex     *int                                     `json:"selected_fact_index"`
	GeneratedQuestionHash *string                                  `json:"generated_question_hash"`
}

type FactSource struct {
	RunID     uint64 `json:"run_id"`
	FactIndex int    `json:"fact_index"`
}
type ErrorSource struct {
	ErrorID string     `json:"error_id"`
	Source  FactSource `json:"source"`
}
type CanonicalRun struct {
	QuestionIndex int32  `json:"question_index"`
	RunID         uint64 `json:"run_id"`
	AttemptID     string `json:"attempt_id"`
	ContentHash   string `json:"content_hash"`
}
type EventDTO struct {
	SchemaVersion  uint16                         `json:"schema_version"`
	Scope          Scope                          `json:"scope"`
	EventSeq       uint64                         `json:"event_seq"`
	AppliedVersion uint64                         `json:"applied_version"`
	EventID        string                         `json:"event_id"`
	TopicID        string                         `json:"topic_id"`
	Kind           interviewstate.Kind            `json:"kind"`
	QuestionIndex  int32                          `json:"question_index"`
	TargetErrorID  string                         `json:"target_error_id"`
	Strategy       strategy.Strategy              `json:"strategy"`
	FactIndex      int                            `json:"fact_index"`
	Fact           *intervieweval.FactCheckResult `json:"fact"`
	AnswerRef      *DialogueRef                   `json:"answer_ref"`
	Source         *FactSource                    `json:"source"`
	Reason         string                         `json:"reason"`
}
type TopicDTO struct {
	ID            string `json:"id"`
	MaxFollowUps  int    `json:"max_follow_ups"`
	FollowUpsUsed int    `json:"follow_ups_used"`
}
type QuestionDTO struct {
	Index         int32             `json:"index"`
	TopicID       string            `json:"topic_id"`
	TargetErrorID string            `json:"target_error_id"`
	Strategy      strategy.Strategy `json:"strategy"`
}
type ObservationDTO struct {
	EventID       string                         `json:"event_id"`
	QuestionIndex int32                          `json:"question_index"`
	Kind          interviewstate.Kind            `json:"kind"`
	Reason        string                         `json:"reason"`
	Fact          *intervieweval.FactCheckResult `json:"fact"`
}
type TransitionDTO struct {
	EventID       string                `json:"event_id"`
	QuestionIndex int32                 `json:"question_index"`
	Kind          interviewstate.Kind   `json:"kind"`
	From          interviewstate.Status `json:"from"`
	To            interviewstate.Status `json:"to"`
	Reason        string                `json:"reason"`
}
type ErrorRecordDTO struct {
	ID             string                        `json:"id"`
	SessionID      string                        `json:"session_id"`
	TopicID        string                        `json:"topic_id"`
	FirstQuestion  int32                         `json:"first_question"`
	FirstFactIndex int                           `json:"first_fact_index"`
	Original       intervieweval.FactCheckResult `json:"original"`
	Status         interviewstate.Status         `json:"status"`
	FollowUps      int                           `json:"follow_ups"`
	LastQuestion   int32                         `json:"last_question"`
	Latest         *ObservationDTO               `json:"latest"`
	StopReasons    []interviewstate.StopReason   `json:"stop_reasons"`
	History        []TransitionDTO               `json:"history"`
}

// Unordered registries are arrays sorted canonically by ID/index. History stays ordered.
// Events are stored separately and must cover 1..LastEventSeq; never reconstruct
// their order from a map. Version can exceed LastEventSeq (non-event commits).
type SnapshotDTO struct {
	SchemaVersion        uint16           `json:"schema_version"`
	Scope                Scope            `json:"scope"`
	Version              uint64           `json:"version"`
	LastEventSeq         uint64           `json:"last_event_seq"`
	LedgerHash           string           `json:"ledger_hash"`
	TotalLimit           int32            `json:"total_limit"`
	Published            int32            `json:"published"`
	DefaultFollowUpLimit int              `json:"default_follow_up_limit"`
	CurrentTopic         string           `json:"current_topic"`
	Ended                bool             `json:"ended"`
	Budget               strategy.Budget  `json:"budget"`
	Topics               []TopicDTO       `json:"topics"`
	Questions            []QuestionDTO    `json:"questions"`
	Errors               []ErrorRecordDTO `json:"errors"`
	ErrorSources         []ErrorSource    `json:"error_sources"`
	CanonicalRuns        []CanonicalRun   `json:"canonical_runs"`
}

// SourceData is caller-supplied, read-only trusted source material, not a stored
// document. Persisted documents never contain these raw answers. The caller must
// not mutate it concurrently. CanonicalRuns is an independently pinned registry;
// replacing both it and all documents is outside hash integrity guarantees.
type DialogueSource struct {
	Scope         Scope
	ID            uint64
	QuestionIndex int32
	Question      string
	Answer        string
}
type SourceData struct {
	HybridPolicies []HybridPolicyBinding
	Dialogues      []DialogueSource
	Runs           []AssessmentDTO
	CanonicalRuns  []CanonicalRun
}
