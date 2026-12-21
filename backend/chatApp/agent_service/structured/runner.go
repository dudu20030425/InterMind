// Package structured executes non-streaming ADK agents and decodes strict JSON.
package structured

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

// RunErrorInfo is a content-free classification of RunText failures.
type RunErrorInfo struct {
	Code       string
	Candidates int
}

// ClassifyRunError maps runner failures to stable diagnostics without copying
// provider messages or response content.
func ClassifyRunError(err error) RunErrorInfo {
	if err == nil {
		return RunErrorInfo{}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return RunErrorInfo{Code: "deadline_exceeded"}
	}
	if errors.Is(err, context.Canceled) {
		return RunErrorInfo{Code: "canceled"}
	}
	text := err.Error()
	const candidatePrefix = "structured runner: expected one final text candidate, got "
	switch {
	case strings.HasPrefix(text, "structured runner: event:"):
		return RunErrorInfo{Code: "model_execution_failed"}
	case strings.Contains(text, "control actions are unsupported"):
		return RunErrorInfo{Code: "runner_control_action"}
	case strings.Contains(text, "streaming output is unsupported"):
		return RunErrorInfo{Code: "runner_streaming_unsupported"}
	case strings.Contains(text, "non-final finish reason"):
		return RunErrorInfo{Code: "model_finish_non_stop"}
	case strings.HasPrefix(text, candidatePrefix):
		count, parseErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(text, candidatePrefix)))
		if parseErr != nil {
			count = -1
		}
		code := "runner_candidate_count_invalid"
		switch count {
		case 0:
			code = "no_final_assistant_text"
		case 1:
			code = "final_candidate_invalid"
		default:
			if count > 1 {
				code = "multiple_final_assistant_texts"
			}
		}
		return RunErrorInfo{Code: code, Candidates: count}
	case strings.Contains(text, "last assistant output is not final text"):
		return RunErrorInfo{Code: "last_assistant_not_final"}
	case strings.Contains(text, "agent is required") || strings.Contains(text, "agent name is required"):
		return RunErrorInfo{Code: "runner_configuration_invalid"}
	default:
		return RunErrorInfo{Code: "runner_failed"}
	}
}

// RunText accepts exactly one nonempty final assistant text from agent. It drains
// the iterator before returning success, so a later event error cannot be hidden.
// Cancellation returns promptly; the consumer continues draining until ADK ends.
// Injected agents/models must honor context to release their own resources.
func RunText(ctx context.Context, agent adk.Agent, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if agent == nil {
		return "", fmt.Errorf("structured runner: agent is required")
	}
	target := agent.Name(ctx)
	if strings.TrimSpace(target) == "" {
		return "", fmt.Errorf("structured runner: agent name is required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runner := adk.NewRunner(runCtx, adk.RunnerConfig{Agent: agent, EnableStreaming: false})
	iter := runner.Run(runCtx, []adk.Message{schema.UserMessage(prompt)})
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := collectText(iter, target)
		done <- result{text, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case out := <-done:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return out.text, out.err
	}
}

func collectText(iter *adk.AsyncIterator[*adk.AgentEvent], target string) (string, error) {
	var text string
	var firstErr error
	candidates := 0
	lastAssistantFinal := false
	for {
		event, ok := iter.Next()
		if !ok {
			break
		}
		if event == nil {
			continue
		}
		if event.Err != nil && firstErr == nil {
			firstErr = fmt.Errorf("structured runner: event: %w", event.Err)
		}
		if event.Action != nil && firstErr == nil {
			firstErr = fmt.Errorf("structured runner: control actions are unsupported")
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			continue
		}
		mv := event.Output.MessageOutput
		if mv.MessageStream != nil {
			mv.MessageStream.Close()
		}
		if event.AgentName != target {
			continue
		}
		if mv.IsStreaming || mv.MessageStream != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("structured runner: streaming output is unsupported")
			}
			continue
		}
		msg := mv.Message
		if msg == nil || mv.Role != schema.Assistant || msg.Role != schema.Assistant {
			continue
		}
		lastAssistantFinal = false
		if len(msg.ToolCalls) != 0 {
			continue
		}
		if msg.ResponseMeta != nil && msg.ResponseMeta.FinishReason != "" && msg.ResponseMeta.FinishReason != "stop" {
			if firstErr == nil {
				firstErr = fmt.Errorf("structured runner: non-final finish reason %q", msg.ResponseMeta.FinishReason)
			}
			continue
		}
		if strings.TrimSpace(msg.Content) != "" {
			candidates++
			text = msg.Content
			lastAssistantFinal = true
		}
	}
	if firstErr != nil {
		return "", firstErr
	}
	if candidates != 1 {
		return "", fmt.Errorf("structured runner: expected one final text candidate, got %d", candidates)
	}
	if !lastAssistantFinal {
		return "", fmt.Errorf("structured runner: last assistant output is not final text")
	}
	return text, nil
}
