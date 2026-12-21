package fact_verifier

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

// NewAgent uses the injected model without tools, database or model factory.
func NewAgent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chatModel == nil {
		return nil, fmt.Errorf("fact verifier: model is required")
	}
	return adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: Name, Description: "基于模型自身知识初步核验当前回答的关键技术事实",
		Instruction: Instruction, Model: chatModel, MaxIterations: 1,
	})
}
