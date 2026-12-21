// Package interviewpersistence implements an isolated MySQL persistence boundary.
// It never opens connections, invokes agents or publishes network messages.
package interviewpersistence

import (
	hv "ai-eino-interview-agent/chatApp/contract/interviewhybrid"
	"context"
	"encoding/json"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
)

type OwnerKey = p.Scope
type CommandMeta struct {
	ID              string `json:"command_id"`
	ExpectedVersion uint64 `json:"expected_version"`
}

// A receipt is returned unchanged on an exact retry, even after later commands.
type CommitReceipt struct {
	CommandID     string  `json:"command_id"`
	Version       uint64  `json:"version"`
	FirstEventSeq *uint64 `json:"first_event_seq"`
	LastEventSeq  *uint64 `json:"last_event_seq"`
	RunID         *uint64 `json:"run_id"`
}
type CreateCommand struct {
	CommandID     string                    `json:"command_id"`
	TotalLimit    int32                     `json:"total_limit"`
	FollowUpLimit int                       `json:"follow_up_limit"`
	Project       *fv.TrustedProjectBinding `json:"project,omitempty"`
}

// AssessmentPayload is an unallocated command, NOT an AssessmentDTO with a fake
// RunID. Only after INSERT assigns a real ID is a terminal DTO constructed.
type AssessmentPayload struct {
	SchemaVersion         uint16                                     `json:"schema_version"`
	AttemptID             string                                     `json:"attempt_id"`
	Input                 p.InputDTO                                 `json:"input"`
	Quality               p.RoleDTO[intervieweval.QualityAssessment] `json:"quality"`
	Fact                  p.RoleDTO[intervieweval.FactAssessment]    `json:"fact"`
	Status                p.AssessmentStatus                         `json:"assessment_status"`
	Error                 *p.ErrorDTO                                `json:"assessment_error"`
	WorkflowStatus        p.WorkflowStatus                           `json:"workflow_status"`
	WorkflowError         *p.ErrorDTO                                `json:"workflow_error"`
	Decision              *p.DecisionDTO                             `json:"decision"`
	SelectedFactIndex     *int                                       `json:"selected_fact_index"`
	GeneratedQuestionHash *string                                    `json:"generated_question_hash"`
}
type RunRef struct {
	Current bool   `json:"current"`
	RunID   uint64 `json:"run_id"`
}

// These are observation provenance categories, not technical fact verdicts.
type UnconfirmedReason string

const (
	NoCheckableClaims UnconfirmedReason = "no_checkable_claims"
	NoAssociatedFact  UnconfirmedReason = "no_associated_fact"
	AssociationFailed UnconfirmedReason = "association_failed"
)

type EventPayload struct {
	ID              string                         `json:"event_id"`
	TopicID         string                         `json:"topic_id"`
	Kind            interviewstate.Kind            `json:"kind"`
	QuestionIndex   int32                          `json:"question_index"`
	TargetErrorID   string                         `json:"target_error_id"`
	Strategy        strategy.Strategy              `json:"strategy"`
	FactIndex       int                            `json:"fact_index"`
	Fact            *intervieweval.FactCheckResult `json:"fact"`
	AnswerRef       *p.DialogueRef                 `json:"answer_ref"`
	SourceRun       *RunRef                        `json:"source_run"`
	SourceFactIndex *int                           `json:"source_fact_index"`
	// VerificationFailed explicitly references a terminal failed verification;
	// it is an observation, never an invented fact/correction.
	FailureRun          *RunRef           `json:"failure_run"`
	ObservationRun      *RunRef           `json:"observation_run"`
	ObservationQuestion *p.DialogueRef    `json:"observation_question"`
	UnconfirmedReason   UnconfirmedReason `json:"unconfirmed_reason"`
	ObservationError    *p.ErrorDTO       `json:"observation_error"`
	Reason              string            `json:"reason"`
}
type EvaluationCommand struct {
	Assessment   AssessmentPayload `json:"assessment"`
	UseForReport bool              `json:"use_for_report"`
	Adopt        bool              `json:"adopt"`
	Events       []EventPayload    `json:"events"`
}
type EventsCommand struct {
	Events []EventPayload `json:"events"`
}
type PrepareQuestionCommand struct {
	QuestionIndex      int32             `json:"question_index"`
	QuestionText       string            `json:"question_text"`
	TopicID            string            `json:"topic_id"`
	Strategy           strategy.Strategy `json:"strategy"`
	TargetErrorID      string            `json:"target_error_id"`
	Initial            bool              `json:"initial"`
	SourceRunID        *uint64           `json:"source_run_id"`
	AssociationEventID *string           `json:"association_event_id"`
}
type DeliveryStatus string

const (
	Prepared   DeliveryStatus = "prepared"
	Sending    DeliveryStatus = "sending"
	Written    DeliveryStatus = "written"
	SendFailed DeliveryStatus = "send_failed"
	Uncertain  DeliveryStatus = "uncertain"
	Confirmed  DeliveryStatus = "confirmed"
	Abandoned  DeliveryStatus = "abandoned"
)

type DeliveryCommand struct {
	QuestionIndex int32          `json:"question_index"`
	AttemptID     string         `json:"attempt_id"`
	Status        DeliveryStatus `json:"status"`
	Error         *p.ErrorDTO    `json:"error"`
}
type ConfirmationCommand struct {
	QuestionIndex int32  `json:"question_index"`
	EventID       string `json:"event_id"`
	AttemptID     string `json:"attempt_id"`
	Basis         string `json:"basis"`
	Reference     string `json:"reference"`
	Reason        string `json:"reason"`
}
type FinalizeCommand struct {
	EndEventID      string  `json:"end_event_id"`
	Reason          string  `json:"reason"`
	Unanswered      []int32 `json:"unanswered"`
	AbandonPrepared bool    `json:"abandon_prepared"`
}
type HybridEvaluationCommand struct {
	Evaluation EvaluationCommand `json:"evaluation"`
	Details    json.RawMessage   `json:"details"`
	Digest     string            `json:"digest"`
}
type HybridRepository interface {
	Repository
	CommitHybridEvaluation(context.Context, OwnerKey, CommandMeta, HybridEvaluationCommand) (CommitReceipt, error)
	LoadVerification(context.Context, OwnerKey, p.FactSource) (*hv.Payload, error)
}

type HybridV2Repository interface {
	HybridRepository
	LoadVerificationV2(context.Context, OwnerKey, p.FactSource) (*hv.PayloadV2, error)
}

type LoadedSession struct {
	Verifications   []hv.Binding
	V2Verifications []hv.BindingV2
	Project         *fv.TrustedProjectBinding
	Snapshot        p.SnapshotDTO
	State           interviewstate.State
	Events          []p.EventDTO
	Sources         p.SourceData
	Publications    []model.InterviewQuestionPublication
	ReadyVersion    *uint64
	// Raw answers for the single next question whose actual sending attempt is
	// not yet confirmed. They are NOT FSM sources or model assessment input.
	PendingDialogues []PendingDialogue
}

// PendingDialogue is reconstructed from the original Dialogue and the fully
// audited publication/command journal. It changes no SQL or persisted DTO schema.
type PendingDialogue struct {
	Dialogue          p.DialogueSource
	PublicationID     uint64
	DeliveryAttemptID string
	DeliveryStatus    DeliveryStatus
	PrepareCommandID  string
	PrepareVersion    uint64
}
type ReadyBundle struct {
	Session             LoadedSession
	Version             uint64
	TerminalAssessments []p.AssessmentDTO
	Unanswered          []int32
}
type Repository interface {
	CreateOwnedForReport(context.Context, OwnerKey, CreateCommand) (CommitReceipt, error)
	LoadOwned(context.Context, OwnerKey) (LoadedSession, error)
	CommitEvaluation(context.Context, OwnerKey, CommandMeta, EvaluationCommand) (CommitReceipt, error)
	CommitEvents(context.Context, OwnerKey, CommandMeta, EventsCommand) (CommitReceipt, error)
	PrepareQuestion(context.Context, OwnerKey, CommandMeta, PrepareQuestionCommand) (CommitReceipt, error)
	RecordDelivery(context.Context, OwnerKey, CommandMeta, DeliveryCommand) (CommitReceipt, error)
	ConfirmPublication(context.Context, OwnerKey, CommandMeta, ConfirmationCommand) (CommitReceipt, error)
	Finalize(context.Context, OwnerKey, CommandMeta, FinalizeCommand) (CommitReceipt, error)
	LoadReadyBundle(context.Context, OwnerKey) (ReadyBundle, error)
}
