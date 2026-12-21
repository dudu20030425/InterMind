// Package interviewpersistence adapts the existing workflow and repository.
// It performs no database connection or network publication. Operations are
// explicit process-local retry handles, not durable jobs or session locks.
package interviewpersistence

import (
	"context"
	"errors"
	"sync"

	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

var (
	ErrInvalid                = errors.New("invalid persistence service input/result")
	ErrAlreadyAssessed        = errors.New("answer terminal assessment already fixed")
	ErrRecoveryRequired       = errors.New("existing attempt requires original retry handle or explicit recovery procedure")
	ErrTargetUnsupported      = errors.New("existing repository cannot preserve this cross-round question target")
	ErrAssociationUnavailable = errors.New("explicit correction association unavailable")
)

type Workflow interface {
	Run(context.Context, intervieweval.AssessmentInput, strategy.Budget) (interviewworkflow.Result, error)
}
type Identity struct {
	OperationID         string
	AttemptID           string
	EvaluationCommandID string
	PrepareCommandID    string
}
type Request struct {
	Owner         repo.OwnerKey
	QuestionIndex int32
	Identity      Identity
	// TerminalFailure records an explicit context failure without invoking
	// models. It is used only for bounded recovery after the original request
	// context has already ended.
	TerminalFailure error
	// Parent metadata is not exposed by the current LoadedSession. The caller
	// supplies its stable domain/difficulty; raw QA always comes from Dialogue.
	Domain      string
	Difficulty  string
	NextTopicID string
}
type Observation struct {
	EventID       string
	TargetErrorID string
	Question      p.DialogueRef
	Kind          interviewstate.Kind
	FactIndex     *int
	NoFactReason  repo.UnconfirmedReason
	Reason        string
}
type ObservationInput struct {
	Owner           repo.OwnerKey
	Question        p.DialogueRef
	PublishedTarget string
	Assessment      repo.AssessmentPayload
}
type DiscoverySelection struct {
	Allowed, Repeated, Deferred []int
}

type Observations struct {
	// Non-nil explicitly enables semantic discovery filtering, including no-target rounds.
	Discovery   *DiscoverySelection
	Corrections []Observation
	// On a targeted follow-up, explicitly identify unrelated current facts.
	// Incorrect ones become new errors; unknown ones remain unknown. An
	// unclassified fact is never assumed to be a new error identity.
	NewFactIndices []int
}
type Observer interface {
	Observe(context.Context, ObservationInput) (Observations, error)
}
type Linkage struct {
	TargetErrorID string
	FactIndex     *int
	Status        string // applied / not_linked / target_blocked
	ReasonCode    string
}
type Draft struct {
	QuestionIndex      int32
	QuestionText       string
	TopicID            string
	Strategy           strategy.Strategy
	TargetErrorID      string
	AssociationEventID *string
	Prepared           bool
}
type Result struct {
	Assessment        repo.AssessmentPayload
	Decision          *p.DecisionDTO
	EvaluationReceipt *repo.CommitReceipt
	PrepareReceipt    *repo.CommitReceipt
	Draft             *Draft
	Linkages          []Linkage
	ExecutionError    *p.ErrorDTO
	AssociationError  *p.ErrorDTO
	VersionBlocked    bool
}

// Operation owns its frozen commands and generated text. Keep it after any
// failure. Start is one-shot; retry Resume with this SAME handle. It is not
// serializable, and a new Start is not an idempotent retry of a model call.
type Operation struct {
	mu            sync.Mutex
	service       *Service
	owner         repo.OwnerKey
	meta          repo.CommandMeta
	command       repo.EvaluationCommand
	prepareID     string
	prepare       *repo.PrepareQuestionCommand
	prepareMeta   *repo.CommandMeta
	result        Result
	blocked       error
	hybridDetails []byte
	versionError  error
}
type Service struct {
	hybrid     *HybridOptions
	repository repo.Repository
	workflow   Workflow
	observer   Observer
	pipeline   Pipeline
}

// DeliveryRecord is only a storage acknowledgement. It NEVER grants a network
// send permit, including on the first call. The future Engine owns serialization
// and single-use network authority; a replayed Sending receipt cannot grant it.
type DeliveryRecord struct {
	Receipt              repo.CommitReceipt
	NetworkSendPermitted bool
}
type FinishResult struct {
	Receipt *repo.CommitReceipt
	Bundle  *repo.ReadyBundle
}
