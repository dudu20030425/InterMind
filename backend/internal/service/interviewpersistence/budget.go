package interviewpersistence

import (
	"context"
	"errors"
	"log"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/perfdiag"
)

const defaultGenerationBudget = perfdiag.GenerationTimeout

func (s *Service) evaluationBudget() time.Duration {
	if s != nil && s.hybrid != nil && s.hybrid.EvaluationTimeout > 0 {
		return s.hybrid.EvaluationTimeout
	}
	return time.Duration(fv.DefaultRoutingPolicy().Budget.TotalMS) * time.Millisecond
}

func (s *Service) generationBudget() time.Duration {
	if s != nil && s.hybrid != nil && s.hybrid.GenerationTimeout > 0 {
		return s.hybrid.GenerationTimeout
	}
	return defaultGenerationBudget
}

func (s *Service) associationBudget() time.Duration {
	if s != nil && s.hybrid != nil && s.hybrid.AssociationBudget > 0 {
		return s.hybrid.AssociationBudget
	}
	return perfdiag.AssociationTimeout
}

// noteBudgetFailure emits only stable identifiers, the failure class and
// elapsed time. It never records model input/output, answers or source text.
func noteBudgetFailure(
	reportID uint64,
	stage string,
	parent, phase context.Context,
	started time.Time,
	failure error,
) {
	code := budgetFailureCode(stage, parent, phase, failure)
	if code == "" {
		return
	}
	elapsed := time.Since(started).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	log.Printf(
		"[InterviewBudgetDiag] {\"report_id\":%d,\"stage\":\"%s\",\"code\":\"%s\",\"elapsed_ms\":%d}",
		reportID, stage, code, elapsed,
	)
}

func budgetFailureCode(stage string, parent, phase context.Context, failure error) string {
	if parent != nil && errors.Is(parent.Err(), context.DeadlineExceeded) {
		return "overall_timeout"
	}
	if parent != nil && errors.Is(parent.Err(), context.Canceled) {
		return "request_canceled"
	}
	if phase != nil && errors.Is(phase.Err(), context.Canceled) {
		return "request_canceled"
	}
	if (phase != nil && errors.Is(phase.Err(), context.DeadlineExceeded)) ||
		(failure != nil && errors.Is(failure, context.DeadlineExceeded)) {
		if stage == "generation" {
			return "generation_timeout"
		}
		return "evaluation_timeout"
	}
	return ""
}
