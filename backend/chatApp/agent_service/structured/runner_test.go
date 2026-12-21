package structured

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

func event(text, name string, role schema.RoleType) *adk.AgentEvent {
	e := adk.EventFromMessage(&schema.Message{Role: role, Content: text}, nil, role, "")
	e.AgentName = name
	return e
}

func iterator(events ...*adk.AgentEvent) *adk.AsyncIterator[*adk.AgentEvent] {
	iter, gen := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
	for _, e := range events {
		gen.Send(e)
	}
	gen.Close()
	return iter
}

func TestCollectText(t *testing.T) {
	sentinel := errors.New("late failure")
	toolCall := event("calling tool", "target", schema.Assistant)
	toolCall.Output.MessageOutput.Message.ToolCalls = []schema.ToolCall{{ID: "call"}}
	truncated := event("partial", "target", schema.Assistant)
	truncated.Output.MessageOutput.Message.ResponseMeta = &schema.ResponseMeta{FinishReason: "length"}
	filtered := event("", "target", schema.Assistant)
	filtered.Output.MessageOutput.Message.ResponseMeta = &schema.ResponseMeta{FinishReason: "content_filter"}
	stopped := event("final", "target", schema.Assistant)
	stopped.Output.MessageOutput.Message.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}
	tests := []struct {
		name   string
		events []*adk.AgentEvent
		want   string
		bad    bool
	}{
		{"one", []*adk.AgentEvent{stopped}, "final", false},
		{"nil_and_empty", []*adk.AgentEvent{nil, {}, {Output: &adk.AgentOutput{}}, event(" \n", "target", schema.Assistant), event("final", "target", schema.Assistant)}, "final", false},
		{"nil_message", []*adk.AgentEvent{{AgentName: "target", Output: &adk.AgentOutput{MessageOutput: &adk.MessageVariant{Role: schema.Assistant}}}}, "", true},
		{"filter_tools", []*adk.AgentEvent{toolCall, event("tool data", "target", schema.Tool), event("other", "other", schema.Assistant), stopped}, "final", false},
		{"only_other", []*adk.AgentEvent{event("other", "other", schema.Assistant)}, "", true},
		{"only_tool_call", []*adk.AgentEvent{toolCall}, "", true},
		{"tool_call_after_text", []*adk.AgentEvent{stopped, toolCall}, "", true},
		{"empty_after_text", []*adk.AgentEvent{stopped, event("", "target", schema.Assistant)}, "", true},
		{"empty", nil, "", true},
		{"two_candidates", []*adk.AgentEvent{stopped, event("second", "target", schema.Assistant)}, "", true},
		{"duplicate_candidates", []*adk.AgentEvent{stopped, stopped}, "", true},
		{"truncated", []*adk.AgentEvent{truncated}, "", true},
		{"truncated_after_final", []*adk.AgentEvent{stopped, truncated}, "", true},
		{"filtered", []*adk.AgentEvent{filtered}, "", true},
		{"late_error", []*adk.AgentEvent{stopped, {Err: sentinel}}, "", true},
		{"action", []*adk.AgentEvent{stopped, {Action: adk.NewExitAction()}}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			iter := iterator(tt.events...)
			text, err := collectText(iter, "target")
			if (err != nil) != tt.bad || text != tt.want {
				t.Fatalf("got (%q, %v), want (%q, bad=%v)", text, err, tt.want, tt.bad)
			}
			if _, ok := iter.Next(); ok {
				t.Fatal("iterator was not drained")
			}
			if tt.name == "late_error" && !errors.Is(err, sentinel) {
				t.Fatal("event error was not wrapped")
			}
		})
	}
}

type stubAgent struct {
	run func(context.Context, *adk.AgentInput) *adk.AsyncIterator[*adk.AgentEvent]
}

func (a stubAgent) Name(context.Context) string        { return "target" }
func (a stubAgent) Description(context.Context) string { return "test agent" }
func (a stubAgent) Run(ctx context.Context, input *adk.AgentInput, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	return a.run(ctx, input)
}

func TestRunTextADK(t *testing.T) {
	a := stubAgent{run: func(_ context.Context, input *adk.AgentInput) *adk.AsyncIterator[*adk.AgentEvent] {
		if input.EnableStreaming || len(input.Messages) != 1 || input.Messages[0].Role != schema.User || input.Messages[0].Content != "input" {
			t.Error("unexpected ADK input")
		}
		return iterator(event("final", "", schema.Assistant))
	}}
	text, err := RunText(context.Background(), a, "input")
	if err != nil || text != "final" {
		t.Fatalf("got (%q, %v)", text, err)
	}
	if _, err := RunText(context.Background(), nil, "input"); err == nil {
		t.Fatal("nil agent accepted")
	}
}

func TestRunTextCancellation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[deadline], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
			}
			defer cancel()
			started, released := make(chan struct{}), make(chan struct{})
			a := stubAgent{run: func(ctx context.Context, _ *adk.AgentInput) *adk.AsyncIterator[*adk.AgentEvent] {
				iter, gen := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
				go func() {
					close(started)
					<-ctx.Done()
					gen.Close()
					close(released)
				}()
				return iter
			}}
			if !deadline {
				go func() { <-started; cancel() }()
			}
			_, err := RunText(ctx, a, "input")
			if !errors.Is(err, ctx.Err()) || err == nil {
				t.Fatalf("got %v, want %v", err, ctx.Err())
			}
			select {
			case <-released:
			case <-time.After(time.Second):
				t.Fatal("cancellation did not reach agent")
			}
		})
	}
}

func TestCollectRejectsStreaming(t *testing.T) {
	stream := schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("chunk", nil)})
	e := adk.EventFromMessage(nil, stream, schema.Assistant, "")
	e.AgentName = "target"
	if _, err := collectText(iterator(e), "target"); err == nil || !strings.Contains(err.Error(), "streaming") {
		t.Fatalf("got %v", err)
	}
}

func TestClassifyRunErrorIsContentFree(t *testing.T) {
	tests := []struct {
		text string
		code string
	}{
		{"structured runner: expected one final text candidate, got 0", "no_final_assistant_text"},
		{"structured runner: expected one final text candidate, got 2", "multiple_final_assistant_texts"},
		{"structured runner: event: provider said secret", "model_execution_failed"},
		{"structured runner: non-final finish reason \"length\"", "model_finish_non_stop"},
		{"structured runner: last assistant output is not final text", "last_assistant_not_final"},
	}
	for _, tc := range tests {
		info := ClassifyRunError(errors.New(tc.text))
		if info.Code != tc.code {
			t.Fatalf("%q classified as %q, want %q", tc.text, info.Code, tc.code)
		}
	}
}
