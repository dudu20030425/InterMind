package record_evaluation

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type legacyModel struct {
	tools []*schema.ToolInfo
	input []*schema.Message
}

func (m *legacyModel) WithTools(v []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.tools = v
	return m, nil
}
func (m *legacyModel) Generate(_ context.Context, v []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.input = v
	return schema.AssistantMessage(`{"legacy":"ok"}`, nil), nil
}
func (*legacyModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func TestLegacyReportAgentsRetainInstructionAndTool(t *testing.T) {
	for _, tc := range []struct {
		name, instruction string
		new               func(context.Context, model.ToolCallingChatModel, bool) (adk.Agent, error)
	}{{"RecordEvaluationAgent", RecordEvaluationInstruction, NewRecordEvaluationAgentWithModel}, {"AnswerRecordAgent", AnswerRecordAgentInstruction, NewAnswerRecordAgentWithModel}} {
		t.Run(tc.name, func(t *testing.T) {
			m := &legacyModel{}
			a, err := tc.new(context.Background(), m, true)
			if err != nil {
				t.Fatal(err)
			}
			// No tool call is emitted. The real ADK binds its schema, without DB IO.
			_, err = structured.RunText(context.Background(), a, "legacy input")
			if err != nil {
				t.Fatal(err)
			}
			if len(m.tools) != 1 || len(m.input) != 2 || m.input[0].Content != tc.instruction || strings.Contains(m.input[0].Content, StructuredReportInstruction) || m.input[1].Content != "legacy input" {
				t.Fatal("legacy Agent instruction/input/tool changed")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err = tc.new(ctx, m, false); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}
