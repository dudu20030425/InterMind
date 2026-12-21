// Package feedback sequentially aggregates quality and fact assessments.
package feedback

import (
	"context"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/quality"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/components/model"
)

type QualityEvaluator interface {
	EvaluateQuality(context.Context, intervieweval.AssessmentInput) (intervieweval.QualityAssessment, error)
}
type ChecklistQualityEvaluator interface {
	EvaluateQualityWithChecklist(context.Context, intervieweval.AssessmentInput, intervieweval.ChecklistBasis) (intervieweval.Opt2QualityAssessment, error)
}
type FactVerifier interface {
	VerifyFacts(context.Context, intervieweval.AssessmentInput) (intervieweval.FactAssessment, error)
}
type Service struct {
	quality QualityEvaluator
	fact    FactVerifier
}

// Explicit evaluators let the Hybrid role reuse the original parallel runner.
func NewWithEvaluators(q QualityEvaluator, f FactVerifier) (*Service, error) {
	if q == nil || f == nil {
		return nil, fmt.Errorf("feedback: evaluators required")
	}
	return &Service{quality: q, fact: f}, nil
}

func NewService(ctx context.Context, qualityModel, factModel model.ToolCallingChatModel) (*Service, error) {
	q, err := quality.NewService(ctx, qualityModel)
	if err != nil {
		return nil, fmt.Errorf("feedback: %w", err)
	}
	f, err := fact.NewService(ctx, factModel)
	if err != nil {
		return nil, fmt.Errorf("feedback: %w", err)
	}
	return &Service{quality: q, fact: f}, nil
}

func (s *Service) Assess(ctx context.Context, input intervieweval.AssessmentInput) (intervieweval.AnswerAssessment, error) {
	var zero intervieweval.AnswerAssessment
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if s == nil || s.quality == nil || s.fact == nil {
		return zero, fmt.Errorf("feedback: uninitialized service")
	}
	if err := input.Validate(); err != nil {
		return zero, fmt.Errorf("feedback input: %w", err)
	}
	q, err := s.quality.EvaluateQuality(ctx, input)
	if err != nil {
		return zero, fmt.Errorf("feedback quality: %w", err)
	}
	f, err := s.fact.VerifyFacts(ctx, input)
	if err != nil {
		return zero, fmt.Errorf("feedback fact: %w", err)
	}
	result := intervieweval.AnswerAssessment{QuestionIndex: input.QuestionIndex, Quality: q, Fact: f}
	if err := result.Validate(input); err != nil {
		return zero, fmt.Errorf("feedback validation: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return result, nil
}
