package interviewworkflow

import (
	"context"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// HistoricalTarget is explicit caller-validated identity, not semantic matching.
// Original source stays pinned; the current fact is still selected by Route.
// Correction/reference answers are deliberately absent.
type HistoricalTarget struct {
	ErrorID             string `json:"error_id"`
	FirstQuestion       int32  `json:"first_question"`
	OriginalSourceRunID uint64 `json:"original_source_run_id"`
	OriginalFactIndex   int    `json:"original_fact_index"`
	OriginalQuote       string `json:"original_quote"`
	OriginalClaim       string `json:"original_claim"`
	Observation         string `json:"observation"`
	AssociationEventID  string `json:"association_event_id"`
	CurrentAttemptID    string `json:"current_attempt_id"`
}

// Assess exposes the existing parallel evaluator without routing/generation.
// Run remains the Stage 2 baseline and keeps its public signature and behavior.
func (s *Service) Assess(ctx context.Context, input intervieweval.AssessmentInput, budget strategy.Budget) (feedback.ParallelAssessment, error) {
	if ctx == nil || s == nil || s.feedback == nil {
		return feedback.ParallelAssessment{}, fmt.Errorf("workflow: uninitialized assessment")
	}
	if err := ctx.Err(); err != nil {
		return feedback.ParallelAssessment{}, err
	}
	if err := preflight(input, budget); err != nil {
		return feedback.ParallelAssessment{}, err
	}
	return s.feedback.AssessParallel(ctx, input)
}

func (s *Service) Generate(ctx context.Context, request strategy.Request, decision strategy.Decision, target *HistoricalTarget) (interviewnext.Question, error) {
	if ctx == nil || s == nil || s.interviewer == nil {
		return interviewnext.Question{}, fmt.Errorf("workflow: uninitialized interviewer")
	}
	return s.interviewer.generate(ctx, request, decision, target)
}
