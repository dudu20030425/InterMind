package fact

import (
	"context"
	"encoding/json"
	"fmt"

	"ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

type Service struct {
	agent adk.Agent
}

func NewService(ctx context.Context, chatModel model.ToolCallingChatModel) (*Service, error) {
	agent, err := fact_verifier.NewAgent(ctx, chatModel)
	if err != nil {
		return nil, fmt.Errorf("fact service: %w", err)
	}
	return &Service{agent: agent}, nil
}

// VerifyFacts returns a validated provisional LLM assessment, not external proof.
func (s *Service) VerifyFacts(ctx context.Context, input intervieweval.AssessmentInput) (intervieweval.FactAssessment, error) {
	var zero intervieweval.FactAssessment
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if s == nil || s.agent == nil {
		return zero, fmt.Errorf("fact service: uninitialized service")
	}
	if err := input.Validate(); err != nil {
		return zero, fmt.Errorf("fact input: %w", err)
	}
	if input.History == nil {
		input.History = []intervieweval.DialogueTurn{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return zero, fmt.Errorf("fact input JSON: %w", err)
	}
	text, err := structured.RunText(ctx, s.agent, "仅核验以下 JSON 数据中当前回答的事实主张：\n"+string(data))
	if err != nil {
		return zero, fmt.Errorf("fact execution: %w", err)
	}
	result, err := structured.DecodeObject[intervieweval.FactAssessment](text)
	if err != nil {
		return zero, fmt.Errorf("fact decode: %w", err)
	}
	if err := result.Validate(input.Answer); err != nil {
		return zero, fmt.Errorf("fact validation: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return result, nil
}
