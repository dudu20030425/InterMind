// Package interviewworkflow orchestrates parallel assessment, routing and supported interview
// questioning independently of the production interview engine.
package interviewworkflow

import (
	"ai-eino-interview-agent/chatApp/agent_service/interview"
	"context"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/components/model"
)

type Service struct {
	feedback    *feedback.Service
	interviewer *PythonInterviewer
}

type Result struct {
	Assessment  feedback.ParallelAssessment
	Decision    strategy.Decision
	FactRouting []strategy.FactRoutingSignal
	Question    *interviewnext.Question
	Err         error
}

func (r Result) Generated() bool { return r.Err == nil && r.Question != nil }

func NewService(ctx context.Context, qualityModel, factModel, interviewerModel model.ToolCallingChatModel) (*Service, error) {
	f, err := feedback.NewService(ctx, qualityModel, factModel)
	if err != nil {
		return nil, err
	}
	i, err := NewPythonInterviewer(ctx, interviewerModel)
	if err != nil {
		return nil, err
	}
	return &Service{feedback: f, interviewer: i}, nil
}

func preflight(input intervieweval.AssessmentInput, b strategy.Budget) error {
	if err := input.Validate(); err != nil {
		return fmt.Errorf("workflow input: %w", err)
	}
	if _, ok := interview.OptimizationAgentType(input.Domain); !ok {
		return fmt.Errorf("workflow: unsupported interview domain")
	}
	// Only pre-model budget validation is repeated; routing priority stays in Route.
	if b.FollowUpsUsed < 0 || b.MaxFollowUps < 0 || b.RemainingQuestions < 0 || b.FollowUpsUsed > b.MaxFollowUps {
		return fmt.Errorf("workflow: invalid budget")
	}
	return nil
}

// Run preserves available assessment and decision on later failure. Question is
// non-nil only after successful execution, decoding, validation and context check.
// The caller must not mutate History while the entry snapshot is being copied.
func (s *Service) Run(ctx context.Context, input intervieweval.AssessmentInput, budget strategy.Budget) (out Result, err error) {
	defer func() { out.Err = err }()
	if err = ctx.Err(); err != nil {
		return
	}
	if s == nil || s.feedback == nil || s.interviewer == nil || s.interviewer.agent == nil {
		err = fmt.Errorf("workflow: uninitialized service")
		return
	}
	input.History = append([]intervieweval.DialogueTurn(nil), input.History...)
	if err = preflight(input, budget); err != nil {
		return
	}
	out.Assessment, err = s.feedback.AssessParallel(ctx, input)
	if err != nil {
		return
	}
	request := strategy.Request{Input: input, Assessment: out.Assessment, Budget: budget}
	out.Decision, err = strategy.Route(ctx, request)
	if err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	if out.Decision.Status == strategy.Stop {
		return
	}
	var question interviewnext.Question
	question, err = s.interviewer.GenerateNext(ctx, request, out.Decision)
	if err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	out.Question = &question
	return
}
