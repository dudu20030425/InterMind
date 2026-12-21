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

func NewRecordEvaluationAgent(userId uint) (adk.Agent, error) {
	ctx := context.Background()
	m, err := chat.CreatOpenAiChatModel(ctx, userId)
	if err != nil {
		return nil, fmt.Errorf("failed to create OpenAI chat model: %w", err)
	}
	return NewRecordEvaluationAgentWithModel(ctx, m, true)
}

// WithModel reuses the original agent and scoring instruction. Fixed structured
// reports disable mutable database tools; legacy constructors keep the tool.
func NewRecordEvaluationAgentWithModel(ctx context.Context, m model.ToolCallingChatModel, useTool bool) (adk.Agent, error) {
	return newRecordEvaluationAgent(ctx, m, useTool, StructuredReportInstruction)
}

// WithInstruction is the explicit versioned report entry; the old constructor
// keeps its exact function signature and default instruction.
func NewRecordEvaluationAgentWithInstruction(ctx context.Context, m model.ToolCallingChatModel, instruction string) (adk.Agent, error) {
	return newRecordEvaluationAgent(ctx, m, false, instruction)
}
func newRecordEvaluationAgent(ctx context.Context, m model.ToolCallingChatModel, useTool bool, structuredInstruction string) (adk.Agent, error) {
	if ctx == nil || m == nil {
		return nil, fmt.Errorf("report agent: missing context/model")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instruction := RecordEvaluationInstruction
	tools := adk.ToolsConfig{}
	if useTool {
		tools.ToolsNodeConfig = compose.ToolsNodeConfig{Tools: []componenttool.BaseTool{tool2.GetMianshiInfoTool()}}
	} else {
		instruction += structuredInstruction
	}
	return adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: "RecordEvaluationAgent", Description: "一个专业评估面试记录并生成专业报告的智能体", Model: m, Instruction: instruction, ToolsConfig: tools, MaxIterations: 15})
}
