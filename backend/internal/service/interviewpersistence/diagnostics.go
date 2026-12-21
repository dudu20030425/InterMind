package interviewpersistence

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

var (
	errAdaptInput       = errors.New("adapter input mismatch")
	errAdaptAssessment  = errors.New("adapter assessment payload invalid")
	errAdaptRoute       = errors.New("adapter route recheck failed")
	errAdaptConsistency = errors.New("adapter result consistency failed")
	errAdaptQuestion    = errors.New("adapter question invalid")
	errAdaptContext     = errors.New("adapter context ended")
	errAdaptProjection  = errors.New("adapter projection failed")
	errAdaptState       = errors.New("adapter state invalid")
	errEventsFor        = errors.New("evaluation events rejected")
	errHybridV1Encode   = errors.New("hybrid v1 detail encode failed")
	errHybridV2Encode   = errors.New("hybrid v2 detail encode failed")
)

func adaptFailure(kind, cause error) error {
	return errors.Join(kind, cause)
}

type persistenceDiagnostic struct {
	ReportID             uint64 `json:"report_id"`
	CurrentQuestionIndex int32  `json:"current_question_index"`
	NextQuestionIndex    int32  `json:"next_question_index"`
	Stage                string `json:"stage"`
	CauseStage           string `json:"cause_stage,omitempty"`
	ErrorCode            string `json:"error_code"`
	Strategy             string `json:"strategy,omitempty"`
	CommitEntered        bool   `json:"commit_entered"`
	CommitSucceeded      bool   `json:"commit_succeeded"`
	ElapsedMS            int64  `json:"elapsed_ms"`
	StartedAt            string `json:"started_at"`
	EndedAt              string `json:"ended_at"`
	DeadlineReached      bool   `json:"deadline_reached"`
}

func emitPersistenceDiagnostic(d persistenceDiagnostic) {
	if d.ElapsedMS < 0 {
		d.ElapsedMS = 0
	}
	data, err := json.Marshal(d)
	if err != nil {
		return
	}
	log.Printf("[InterviewPersistenceDiag] %s", data)
}

func persistenceErrorClassification(err error) (causeStage, code string) {
	if err == nil {
		return "", "ok"
	}
	if stage, stableCode, ok := repo.PersistenceFailure(err); ok {
		return stage, stableCode
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "", "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "", "context_deadline_exceeded"
	case errors.Is(err, feedback.ErrAllAssessmentsFailed):
		return "assessment", "both_assessments_failed"
	case errors.Is(err, errAdaptInput):
		return "adapt", "input_mismatch"
	case errors.Is(err, errAdaptAssessment):
		return "adapt", "assessment_payload_invalid"
	case errors.Is(err, errAdaptRoute):
		return "adapt", "route_recheck_failed"
	case errors.Is(err, errAdaptConsistency):
		return "adapt", "result_consistency_failed"
	case errors.Is(err, errAdaptQuestion):
		return "adapt", "question_invalid"
	case errors.Is(err, errAdaptContext):
		return "adapt", "context_ended"
	case errors.Is(err, errAdaptProjection):
		return "adapt", "projection_failed"
	case errors.Is(err, errAdaptState):
		return "adapt", "state_invalid"
	case errors.Is(err, errEventsFor):
		return "events_for", "events_rejected"
	case errors.Is(err, errHybridV1Encode):
		return "hybrid_encode", "hybrid_v1_encode_failed"
	case errors.Is(err, errHybridV2Encode):
		return "hybrid_encode", "hybrid_v2_encode_failed"
	case errors.Is(err, ErrStage4QuestionBinding):
		return "question_generation", "stage4_question_binding"
	case errors.Is(err, ErrInvalid):
		return "", "invalid"
	case errors.Is(err, ErrAlreadyAssessed):
		return "", "already_assessed"
	case errors.Is(err, ErrRecoveryRequired):
		return "", "recovery_required"
	case errors.Is(err, ErrTargetUnsupported):
		return "", "target_unsupported"
	case errors.Is(err, ErrAssociationUnavailable):
		return "", "association_unavailable"
	case errors.Is(err, repo.ErrVersionConflict):
		return "transaction", "version_conflict"
	case errors.Is(err, repo.ErrIdempotencyConflict):
		return "transaction", "duplicate_command"
	case errors.Is(err, repo.ErrPublicationUncertain):
		return "transaction", "publication_uncertain"
	case errors.Is(err, repo.ErrOwnership):
		return "transaction", "ownership_error"
	case errors.Is(err, repo.ErrClosed):
		return "transaction", "session_closed"
	case errors.Is(err, repo.ErrCorruptState):
		return "transaction", "corrupt_state"
	case errors.Is(err, repo.ErrStorage):
		return "transaction", "storage_error"
	case errors.Is(err, repo.ErrCommitUnknown):
		return "transaction", "commit_unknown"
	case errors.Is(err, repo.ErrNotReady):
		return "state", "not_ready"
	case errors.Is(err, repo.ErrInvalid):
		return "precondition", "repository_invalid"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "hybrid v2"):
		return "validation", "hybrid_v2_validation"
	case strings.Contains(lower, "hybrid v1"), strings.Contains(lower, "hybrid detail"):
		return "validation", "hybrid_v1_validation"
	default:
		return "", "persistence_failure"
	}
}

func newPersistenceDiagnostic(
	reportID uint64,
	current, next int32,
	stage, strategy string,
	err error,
	commitEntered, commitSucceeded bool,
	started time.Time,
) persistenceDiagnostic {
	causeStage, code := persistenceErrorClassification(err)
	ended := time.Now()
	return persistenceDiagnostic{
		ReportID:             reportID,
		CurrentQuestionIndex: current,
		NextQuestionIndex:    next,
		Stage:                stage,
		CauseStage:           causeStage,
		ErrorCode:            code,
		Strategy:             strategy,
		CommitEntered:        commitEntered,
		CommitSucceeded:      commitSucceeded,
		ElapsedMS:            ended.Sub(started).Milliseconds(),
		StartedAt:            started.UTC().Format(time.RFC3339Nano),
		EndedAt:              ended.UTC().Format(time.RFC3339Nano),
		DeadlineReached:      errors.Is(err, context.DeadlineExceeded),
	}
}
