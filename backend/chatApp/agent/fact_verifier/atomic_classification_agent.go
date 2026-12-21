package fact_verifier

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

const AtomicClassificationAgentName = "AtomicFactClassifier"

// NewAtomicClassificationAgent selects the explicit Opt2 Stage5.1 protocol.
// The legacy NewAtomicAgent and its one-call instruction remain unchanged.
func NewAtomicClassificationAgent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	return NewAtomicClassificationAgentWithInstruction(ctx, chatModel, AtomicClassificationInstruction)
}

func NewAtomicClassificationAgentWithInstruction(
	ctx context.Context,
	chatModel model.ToolCallingChatModel,
	instruction string,
) (adk.Agent, error) {
	if ctx == nil {
		return nil, fmt.Errorf("atomic classification agent: context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("atomic classification agent: %w", err)
	}
	if chatModel == nil {
		return nil, fmt.Errorf("atomic classification agent: model is required")
	}
	if strings.TrimSpace(instruction) == "" {
		return nil, fmt.Errorf("atomic classification agent: instruction is required")
	}
	v := reflect.ValueOf(chatModel)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if v.IsNil() {
			return nil, fmt.Errorf("atomic classification agent: model is required")
		}
	}
	a, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: AtomicClassificationAgentName, Description: "一次抽取原子事实、原文、初判及必要证据域候选分类",
		Instruction: instruction, Model: chatModel, MaxIterations: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("atomic classification agent: construction failed")
	}
	return a, nil
}
