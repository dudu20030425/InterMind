package quality_evaluator

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

// NewAgent uses only the injected model; no tools, database or model factory.
func NewAgent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chatModel == nil {
		return nil, fmt.Errorf("quality evaluator: model is required")
	}
	return adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: Name, Description: "独立评价面试回答的五项质量维度",
		Instruction: Instruction, Model: chatModel, MaxIterations: 1,
	})
}
