package fact_verifier

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/structured"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type atomicAgentProbe struct {
	calls, streams, bindings atomic.Int32
	messages                 []*schema.Message
}

func (m *atomicAgentProbe) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	m.messages = in
	return schema.AssistantMessage(AtomicExtractionExample, nil), nil
}
func (m *atomicAgentProbe) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.streams.Add(1)
	return nil, errors.New("unexpected stream")
}
func (m *atomicAgentProbe) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.bindings.Add(1)
	return nil, errors.New("unexpected tools")
}

func TestAtomicAgentConstruction(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, release := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer release()
	var typedNil *atomicAgentProbe
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		m     model.ToolCallingChatModel
		cause error
	}{
		{"nil_context", nil, &atomicAgentProbe{}, nil},
		{"canceled", canceled, &atomicAgentProbe{}, context.Canceled},
		{"expired", expired, &atomicAgentProbe{}, context.DeadlineExceeded},
		{"nil_model", context.Background(), nil, nil},
		{"typed_nil", context.Background(), typedNil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewAtomicAgent(tc.ctx, tc.m)
			if err == nil || a != nil {
				t.Fatal("invalid construction", a, err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatal("context cause lost", err)
			}
		})
	}
	m := &atomicAgentProbe{}
	a, err := NewAtomicAgent(context.Background(), m)
	if err != nil || a == nil || a.Name(context.Background()) != AtomicAgentName || AtomicAgentName == Name || a.Description(context.Background()) == "" {
		t.Fatal("atomic identity", a, err)
	}
	if m.calls.Load() != 0 || m.streams.Load() != 0 || m.bindings.Load() != 0 {
		t.Fatal("construction executed model")
	}
	text, err := structured.RunText(context.Background(), a, `{"answer":"人工输入"}`)
	if err != nil || text != AtomicExtractionExample {
		t.Fatal("real ADK execution", err)
	}
	if m.calls.Load() != 1 || m.streams.Load() != 0 || m.bindings.Load() != 0 {
		t.Fatal("single generation/no tools")
	}
	if len(m.messages) != 2 || m.messages[0].Role != schema.System || m.messages[0].Content != AtomicExtractionInstruction || m.messages[1].Role != schema.User || m.messages[1].Content != `{"answer":"人工输入"}` {
		t.Fatal("actual ADK messages", m.messages)
	}
}
