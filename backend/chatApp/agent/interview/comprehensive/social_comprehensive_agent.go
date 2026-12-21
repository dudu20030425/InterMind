package comprehensive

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

// NewSocialComprehensiveAgent 创建社招综合面试官智能体
// 专注于评估有工作经验的候选人的综合能力，包括实战经验、架构设计和领导力
func NewSocialComprehensiveAgent(userId uint, needResumeTool bool) (adk.Agent, error) {
	ctx := context.Background()

	model, err := chat.CreatOpenAiChatModel(ctx, userId)
	if err != nil {
		return nil, fmt.Errorf("failed to create OpenAI chat model: %w", err)
	}

	return NewSocialComprehensiveAgentWithModel(ctx, model, needResumeTool)
}

// NewSocialComprehensiveAgentWithModel reuses the original instruction and resume tools.
func NewSocialComprehensiveAgentWithModel(ctx context.Context, chatModel model.ToolCallingChatModel, needResumeTool bool) (adk.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chatModel == nil {
		return nil, fmt.Errorf("comprehensive agent: model is required")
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
		Name:          "SocialComprehensiveAgent",
		Description:   "社招综合面试官智能体，全面评估有工作经验的候选人的综合能力",
		Instruction:   SocialComprehensiveAgentInstruction,
		Model:         chatModel,
		ToolsConfig:   toolsConfig,
		MaxIterations: 15,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create social comprehensive agent: %w", err)
	}
	return baseAgent, nil
}
