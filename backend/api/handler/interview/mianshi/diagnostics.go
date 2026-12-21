package mianshi

import (
	"context"
	"errors"
	"log"
	"time"

	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func logBudgetDiagnostic(reportID uint64, stage, code string, elapsed time.Duration) {
	if stage == "" || code == "" {
		return
	}
	ms := elapsed.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	log.Printf(
		"[InterviewBudgetDiag] {\"report_id\":%d,\"stage\":\"%s\",\"code\":\"%s\",\"elapsed_ms\":%d}",
		reportID, stage, code, ms,
	)
}

func logFinalizeDiagnostic(reportID uint64, err error, ending bool, elapsed time.Duration) {
	code, cause := "finalized", ""
	if err != nil {
		code = "finalize_failed"
		cause = finalizeFailureClass(err)
	}
	ms := elapsed.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	log.Printf(
		"[InterviewFinalizeDiag] {\"report_id\":%d,\"code\":\"%s\",\"cause\":\"%s\",\"ending\":%t,\"elapsed_ms\":%d}",
		reportID, code, cause, ending, ms,
	)
}

func logPublishDiagnostic(
	reportID uint64,
	current, next int32,
	stage, code, strategy string,
	started, ended time.Time,
	elapsed time.Duration,
	deadlineReached bool,
) {
	ms := elapsed.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	log.Printf(
		"[InterviewPublishDiag] {\"report_id\":%d,\"current_question_index\":%d,\"next_question_index\":%d,\"stage\":\"%s\",\"error_code\":\"%s\",\"strategy\":\"%s\",\"elapsed_ms\":%d,\"started_at\":\"%s\",\"ended_at\":\"%s\",\"deadline_reached\":%t}",
		reportID, current, next, stage, code, strategy, ms,
		started.UTC().Format(time.RFC3339Nano), ended.UTC().Format(time.RFC3339Nano),
		deadlineReached,
	)
}

func finalizeFailureClass(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, repo.ErrPublicationUncertain):
		return "publication_uncertain"
	case errors.Is(err, repo.ErrNotReady):
		return "not_ready"
	case errors.Is(err, repo.ErrCommitUnknown):
		return "commit_unknown"
	case errors.Is(err, repo.ErrStorage):
		return "storage_error"
	case errors.Is(err, repo.ErrCorruptState):
		return "corrupt_state"
	case errors.Is(err, repo.ErrInvalid):
		return "invalid_state"
	default:
		return "finalize_failed"
	}
}
