package specialized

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

// NewPythonSpecializedAgent 创建 Python 专项面试官智能体
func NewPythonSpecializedAgent(userId uint, needResumeTool bool) (adk.Agent, error) {
	ctx := context.Background()
	chatModel, err := chat.CreatOpenAiChatModel(ctx, userId)
	if err != nil {
		return nil, fmt.Errorf("failed to create OpenAI chat model: %w", err)
	}
	return NewPythonSpecializedAgentWithModel(ctx, chatModel, needResumeTool)
}

// NewPythonSpecializedAgentWithModel shares the production agent configuration
// while allowing callers to inject a model and propagate their context.
func NewPythonSpecializedAgentWithModel(ctx context.Context, chatModel model.ToolCallingChatModel, needResumeTool bool) (adk.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chatModel == nil {
		return nil, fmt.Errorf("Python specialized agent: model is required")
	}

	var toolsConfig adk.ToolsConfig
	if needResumeTool {
		toolsConfig = adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: []componenttool.BaseTool{
					tool2.GetResumeInfoTool(),
				},
			},
		}
	}

	baseAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:          "PythonSpecializedAgent",
		Description:   "Python 专项面试官智能体，专注于评估候选人的 Python 专业技能和工程实践能力",
		Instruction:   PythonSpecializedAgentInstruction,
		Model:         chatModel,
		ToolsConfig:   toolsConfig,
		MaxIterations: 15,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create Python specialized agent: %w", err)
	}

	return baseAgent, nil
}
