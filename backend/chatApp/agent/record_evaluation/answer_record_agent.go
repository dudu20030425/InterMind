package record_evaluation

import (
	"ai-eino-interview-agent/chatApp/chat"
	tool2 "ai-eino-interview-agent/chatApp/tool"
	"context"
	"fmt"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	componenttool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
)

func NewAnswerRecordAgent(userId uint) (adk.Agent, error) {
	ctx := context.Background()
	m, err := chat.CreatOpenAiChatModel(ctx, userId)
	if err != nil {
		return nil, fmt.Errorf("failed to create OpenAI chat model: %w", err)
	}
	return NewAnswerRecordAgentWithModel(ctx, m, true)
}

// WithModel reuses the original agent and scoring instruction. Fixed structured
// reports disable mutable database tools; legacy constructors keep the tool.
func NewAnswerRecordAgentWithModel(ctx context.Context, m model.ToolCallingChatModel, useTool bool) (adk.Agent, error) {
	return newAnswerRecordAgent(ctx, m, useTool, StructuredReportInstruction)
}

// WithInstruction is the explicit versioned report entry; the old constructor
// keeps its exact function signature and default instruction.
func NewAnswerRecordAgentWithInstruction(ctx context.Context, m model.ToolCallingChatModel, instruction string) (adk.Agent, error) {
	return newAnswerRecordAgent(ctx, m, false, instruction)
}
func newAnswerRecordAgent(ctx context.Context, m model.ToolCallingChatModel, useTool bool, structuredInstruction string) (adk.Agent, error) {
	if ctx == nil || m == nil {
		return nil, fmt.Errorf("report agent: missing context/model")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instruction := AnswerRecordAgentInstruction
	tools := adk.ToolsConfig{}
	if useTool {
		tools.ToolsNodeConfig = compose.ToolsNodeConfig{Tools: []componenttool.BaseTool{tool2.GetMianshiInfoTool()}}
	} else {
		instruction += structuredInstruction
	}
	return adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: "AnswerRecordAgent", Description: "一个专业用于评价答题记录中每个parent问题和子问题的记录的智能体", Model: m, Instruction: instruction, ToolsConfig: tools, MaxIterations: 15})
}
