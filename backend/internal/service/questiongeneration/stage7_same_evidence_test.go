package questiongeneration

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/schema"
)

// Exercise the generation boundary with fixed responses and exactly the same
// objective, source evidence and history for both generation methods.
func TestStage7SameEvidenceGenerationFixture(t *testing.T) {
	question := syntheticQuestionPlan(plan.ProjectGrounded, "")
	evidence := syntheticStage43Result(question, qplan.StatusFound, 2)
	const prompt = "如果检索中途快照改变，你会如何验证证据？"
	chat := &scriptedQuestionChat{responses: []string{projectModelOutput(prompt, "E1", "说明快照版本与证据定位的共同校验条件"), prompt}}
	store := newFakeBasisStore()
	service, err := New(chat, store, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Run(context.Background(), Request{Evidence: evidence, QuestionIndex: 1})
	if err != nil || result.Status != StatusGenerated || store.saves != 1 {
		t.Fatalf("evidence-first: %v %v", result.Status, err)
	}
	_, payload, ok := strings.Cut(chat.users[0], questionUserInstruction+"\n")
	var input promptPayload
	if !ok || json.Unmarshal([]byte(payload), &input) != nil || len(input.ModelEvidenceContext.Evidence) != 2 {
		t.Fatal("expected both fixed evidence items in generation input")
	}
	direct, err := chat.Generate(context.Background(), []*schema.Message{
		schema.SystemMessage("基于给定计划、证据和历史直接生成一个面试问题。"),
		schema.UserMessage(payload),
	})
	if err != nil || direct.Content != prompt || chat.calls != 2 || chat.users[1] != payload {
		t.Fatal("direct fixture failed")
	}
}

func TestStage7VectorDirectFixture(t *testing.T) {
	file := os.Getenv("STAGE7_VECTOR_INPUT")
	if file == "" {
		t.Skip("run stage7_offline.py to generate vector-only evidence")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		Objective string
		Sources   []string
	}
	if err := json.Unmarshal(data, &input); err != nil || len(input.Sources) == 0 || input.Objective == "" {
		t.Fatal("missing vector-only generation input", err)
	}
	const response = "请结合给出的源码说明该机制的实现和边界。"
	chat := &scriptedQuestionChat{responses: []string{response}}
	out, err := chat.Generate(context.Background(), []*schema.Message{
		schema.SystemMessage("仅依据提供的向量检索源码，直接生成一个面试问题。"),
		schema.UserMessage(string(data)),
	})
	if err != nil || out.Content != response || chat.calls != 1 || chat.users[0] != string(data) {
		t.Fatal("vector direct-generation fixture failed")
	}
}
