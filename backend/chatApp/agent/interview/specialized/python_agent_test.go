package specialized

import (
	"context"
	"errors"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// Compile-time check that the original production signature remains unchanged.
var _ func(uint, bool) (adk.Agent, error) = NewPythonSpecializedAgent

type pythonMock struct {
	tools []*schema.ToolInfo
}

var bindStopped = errors.New("stop before tool execution")

func (m *pythonMock) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	if len(messages) != 2 || messages[0].Content != PythonSpecializedAgentInstruction || messages[0].Role != schema.System {
		return nil, errors.New("original Python instruction lost")
	}
	return schema.AssistantMessage(`{"question_text":"讨论一个 Python 边界条件。"}`, nil), nil
}
func (m *pythonMock) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}
func (m *pythonMock) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.tools = tools
	return nil, bindStopped
}

func TestPythonInjectedModel(t *testing.T) {
	for _, resume := range []bool{false, true} {
		cm := &pythonMock{}
		a, err := NewPythonSpecializedAgentWithModel(context.Background(), cm, resume)
		if err != nil {
			t.Fatal(err)
		}
		if a.Name(context.Background()) != "PythonSpecializedAgent" {
			t.Fatal("original agent identity changed")
		}
		_, err = structured.RunText(context.Background(), a, "讨论 Python。")
		if resume {
			if !errors.Is(err, bindStopped) || len(cm.tools) != 1 || cm.tools[0].Name != "get_resume_info" {
				t.Fatalf("resume tool registration changed: %v / %+v", err, cm.tools)
			}
		} else if err != nil || len(cm.tools) != 0 {
			t.Fatalf("unexpected tools or error: %v / %+v", err, cm.tools)
		}
	}
	if _, err := NewPythonSpecializedAgentWithModel(context.Background(), nil, false); err == nil {
		t.Fatal("nil model accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewPythonSpecializedAgentWithModel(ctx, &pythonMock{}, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled construction: %v", err)
	}
}
