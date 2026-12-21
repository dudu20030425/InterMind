package fact

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agent "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"github.com/cloudwego/eino/schema"
)

func TestBuildAtomicExtractionInputWithFocusIncludesTrustedBasis(t *testing.T) {
	input := intervieweval.AssessmentInput{
		QuestionIndex: 1,
		Question:      "固定版本中如何读取并缓存项目数据？",
		Answer:        "项目通过客户端读取缓存后返回结果。",
		Domain:        "综合面试",
		Difficulty:    "复杂",
		History:       []intervieweval.DialogueTurn{},
	}
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true,
		TargetName:      "项目检索链路",
		Objective:       "核验固定版本中的真实项目调用关系",
		AssessmentPoints: []AtomicFocusPoint{{
			PointID: "p1", Description: "读取链路是否真实调用项目客户端",
			Kind: "project_fact", Importance: "required", EvaluationCriteria: "必须由固定版本源码支持",
		}},
	}
	base, err := BuildAtomicExtractionInput(input)
	if err != nil {
		t.Fatal(err)
	}
	withFocus, err := BuildAtomicExtractionInputWithFocus(input, focus)
	if err != nil {
		t.Fatal(err)
	}
	if string(base) == string(withFocus) {
		t.Fatal("focused project input did not include trusted focus")
	}
	var decoded struct {
		Question string                 `json:"question"`
		Focus    *AtomicExtractionFocus `json:"extraction_focus"`
		Answer   string                 `json:"answer"`
	}
	if err := json.Unmarshal(withFocus, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Question != input.Question || decoded.Answer != input.Answer || decoded.Focus == nil ||
		!decoded.Focus.ProjectGrounded || decoded.Focus.TargetName != focus.TargetName ||
		len(decoded.Focus.AssessmentPoints) != 1 {
		t.Fatalf("focused input=%+v", decoded)
	}
	plain, err := BuildAtomicExtractionInputWithFocus(input, nil)
	if err != nil || string(plain) != string(base) {
		t.Fatalf("nil focus changed base input: err=%v", err)
	}
}

func TestAtomicServiceProjectFocusUsesFocusedInstructionAndPayload(t *testing.T) {
	answer := "Attention 的分母是 d_k"
	seen := make(chan []*schema.Message, 1)
	model := &atomicExecutionModel{
		seen: seen,
		generate: func(context.Context, []*schema.Message) (*schema.Message, error) {
			return schema.AssistantMessage(agent.AtomicClassificationExample, nil), nil
		},
	}
	service := newAtomicExecutionService(t, model)
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true,
		TargetName:      "固定版本核验",
		Objective:       "优先核验项目实现主张",
		AssessmentPoints: []AtomicFocusPoint{{
			PointID: "p1", Description: "保留核心可核验错误", Kind: "project_fact", Importance: "required",
		}},
	}
	ref := atomicTestRef(t, answer)
	ref.QuestionIndex = 1
	result, err := service.ExtractAndClassifyWithFocus(
		context.Background(),
		intervieweval.AssessmentInput{
			QuestionIndex: 1, Question: "项目如何实现该行为？", Answer: answer,
			Domain: "综合面试", Difficulty: "复杂", History: []intervieweval.DialogueTurn{},
		},
		ref, focus,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Extraction.Entries) == 0 {
		t.Fatal("valid focused fixture produced no claims")
	}
	messages := <-seen
	if len(messages) != 2 || messages[0].Content != agent.ProjectAtomicClassificationInstruction ||
		!strings.Contains(messages[1].Content, `"extraction_focus"`) ||
		!strings.Contains(messages[1].Content, `"project_grounded":true`) {
		t.Fatalf("focused prompt was not preserved")
	}
	assertAtomicCalls(t, model, 1)
}
