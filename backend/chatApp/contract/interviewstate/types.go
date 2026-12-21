// Package interviewstate implements in-memory, pure interview state transitions.
// Facts and correction outcomes are caller-supplied provisional assessments,
// never authoritative evidence or automatically matched semantic identities.
package interviewstate

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

type Status string

const (
	Detected   Status = "detected"
	Challenged Status = "challenged"
	Resolved   Status = "resolved"
	Partial    Status = "partial"
	Unresolved Status = "unresolved"
)

type Kind string

const (
	Discover           Kind = "discover"
	QuestionPlanned    Kind = "question_planned"
	GenerationFailed   Kind = "generation_failed"
	QuestionPublished  Kind = "question_published"
	Corrected          Kind = "corrected"
	PartlyCorrected    Kind = "partly_corrected"
	StillIncorrect     Kind = "still_incorrect"
	Unconfirmed        Kind = "unconfirmed"
	VerificationFailed Kind = "verification_failed"
	BudgetExhausted    Kind = "budget_exhausted"
	InterviewEnded     Kind = "interview_ended"
)

type StopReason string

const (
	TopicBudgetExhausted StopReason = "topic_budget_exhausted"
	SessionEnded         StopReason = "interview_ended"
)

// Event IDs are session-wide idempotency keys. Assessment events must explicitly
// name TargetErrorID and the already published question associated with it.
type Event struct {
	ID, SessionID, TopicID string
	Kind                   Kind
	QuestionIndex          int32
	TargetErrorID          string
	Strategy               strategy.Strategy
	FactIndex              int
	Fact                   *intervieweval.FactCheckResult
	Answer                 string
	Reason                 string
}
type Observation struct {
	EventID       string
	QuestionIndex int32
	Kind          Kind
	Reason        string
	Fact          *intervieweval.FactCheckResult
}
type Transition struct {
	EventID       string
	QuestionIndex int32
	Kind          Kind
	From, To      Status
	Reason        string
}
type ErrorRecord struct {
	ID, SessionID, TopicID string
	FirstQuestion          int32
	FirstFactIndex         int
	Original               intervieweval.FactCheckResult
	Status                 Status
	FollowUps              int
	LastQuestion           int32
	Latest                 *Observation
	StopReasons            []StopReason
	History                []Transition
}

func (e ErrorRecord) Stopped() bool { return len(e.StopReasons) > 0 }

type Topic struct {
	ID                          string
	MaxFollowUps, FollowUpsUsed int
}
type PublishedQuestion struct {
	Index                  int32
	TopicID, TargetErrorID string
	Strategy               strategy.Strategy
}
type State struct {
	SessionID             string
	TotalLimit, Published int32
	DefaultFollowUpLimit  int
	CurrentTopic          string
	Ended                 bool
	Topics                map[string]Topic
	Errors                map[string]ErrorRecord
	Questions             map[int32]PublishedQuestion
	Events                map[string]Event
}

// ErrorID uses a canonical tuple, not a per-round FactIndex alone or claim text.
func ErrorID(session string, firstQuestion int32, firstFactIndex int) string {
	data, _ := json.Marshal([]any{session, firstQuestion, firstFactIndex})
	return fmt.Sprintf("err_%x", sha256.Sum256(data))
}
func New(session string, totalLimit int32, topicFollowUpLimit int) (State, error) {
	s := State{SessionID: session, TotalLimit: totalLimit, DefaultFollowUpLimit: topicFollowUpLimit, Topics: map[string]Topic{}, Errors: map[string]ErrorRecord{}, Questions: map[int32]PublishedQuestion{}, Events: map[string]Event{}}
	return s, s.Validate()
}

// Budget is a snapshot for the existing router; it changes no counters.
// Ended sessions expose zero remaining questions even if unused slots remain.
func (s State) Budget() (strategy.Budget, error) {
	if err := s.Validate(); err != nil {
		return strategy.Budget{}, err
	}
	b := strategy.Budget{MaxFollowUps: s.DefaultFollowUpLimit, RemainingQuestions: int(s.TotalLimit - s.Published)}
	if t, ok := s.Topics[s.CurrentTopic]; ok {
		b.MaxFollowUps, b.FollowUpsUsed = t.MaxFollowUps, t.FollowUpsUsed
	}
	if s.Ended {
		b.RemainingQuestions = 0
	}
	return b, nil
}
