package quality_evaluator

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

func NewOpt2Agent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chatModel == nil {
		return nil, fmt.Errorf("opt2 quality evaluator: model is required")
	}
	return adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: Name + "Opt2", Description: "单次评价回答质量与实际考察点覆盖",
		Instruction: Opt2Instruction, Model: chatModel, MaxIterations: 1,
	})
}
