package fact_verifier

import (
	"context"
	"fmt"
	"reflect"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
)

const AtomicAgentName = "AtomicFactExtractor"

// NewAtomicAgent explicitly selects the frozen atomic extraction protocol. It
// neither calls the model nor changes NewAgent. Run it with streaming disabled.
func NewAtomicAgent(ctx context.Context, chatModel model.ToolCallingChatModel) (adk.Agent, error) {
	if ctx == nil {
		return nil, fmt.Errorf("atomic agent: context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("atomic agent: %w", err)
	}
	if chatModel == nil {
		return nil, fmt.Errorf("atomic agent: model is required")
	}
	v := reflect.ValueOf(chatModel)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if v.IsNil() {
			return nil, fmt.Errorf("atomic agent: model is required")
		}
	}
	a, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: AtomicAgentName, Description: "抽取当前回答中的原子技术事实并提供非最终LLM初判",
		Instruction: AtomicExtractionInstruction, Model: chatModel, MaxIterations: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("atomic agent: construction failed")
	}
	return a, nil
}
