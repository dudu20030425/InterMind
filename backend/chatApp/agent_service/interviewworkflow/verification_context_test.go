package interviewworkflow

import (
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"context"
	"errors"
	"github.com/cloudwego/eino/schema"
	"strings"
	"testing"
)

func TestVerifiedInterviewerContextAndRouterRevalidation(t *testing.T) {
	h := setup(t, [3]string{qJSON, fJSON, questionJSON}, [3]error{}, false)
	in, b := input(), budget()
	assessment, err := h.svc.Assess(context.Background(), in, b)
	if err != nil {
		t.Fatal(err)
	}
	request := strategy.Request{Input: in, Assessment: assessment, Budget: b}
	decision, err := strategy.Route(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	var messages []*schema.Message
	agent, err := NewPythonInterviewer(context.Background(), &mockModel{fn: func(_ context.Context, in []*schema.Message) (*schema.Message, error) {
		messages = in
		return schema.AssistantMessage(questionJSON, nil), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	v := &fv.VerificationContext{TargetClaimID: "trusted-claim", FactIndex: *decision.FactIndex, Verdict: "incorrect", Severity: "E3", DecisionBasis: "rule_refuted", Relation: "same_error", ErrorID: "stable-error"}
	if _, err = agent.GenerateVerified(context.Background(), request, decision, v); err != nil {
		t.Fatal(err)
	}
	text := messages[1].Content
	for _, token := range []string{`"verification_context"`, `"target_claim_id":"trusted-claim"`, `"error_id":"stable-error"`, `"fact_index":1`, "自主纠正"} {
		if !strings.Contains(text, token) {
			t.Fatal("missing context", token)
		}
	}
	if strings.Contains(text, "SECRET_REFERENCE") || strings.Contains(text, `"correction"`) {
		t.Fatal("answer leaked")
	}
	bad := decision
	wrong := 0
	bad.FactIndex = &wrong
	if _, err = agent.GenerateVerified(context.Background(), request, bad, v); err == nil {
		t.Fatal("router target bypassed")
	}
	request.Budget.FollowUpsUsed = request.Budget.MaxFollowUps
	exhausted, err := strategy.Route(context.Background(), request)
	if err != nil || exhausted.Strategy != strategy.NewTopic {
		t.Fatal(exhausted, err)
	}
	if _, err = agent.GenerateVerified(context.Background(), request, decision, v); err == nil {
		t.Fatal("budget bypassed")
	}
	t.Log("ACTUAL_EINO_CONTEXT trusted-claim fact_index=1, no correction, original router revalidated, budget unchanged")
}
func TestVerifiedUnknownAndFailureDoNotAccuse(t *testing.T) {
	unknown := `{"status":"completed","claims":[{"quote":"甲","claim":"主张甲","claim_type":"principle","verdict":"unknown","severity":"none","reason":"missing conditions","correction":""}]}`
	h := setup(t, [3]string{qJSON, unknown, questionJSON}, [3]error{}, false)
	in, b := input(), budget()
	assessment, err := h.svc.Assess(context.Background(), in, b)
	if err != nil {
		t.Fatal(err)
	}
	r := strategy.Request{Input: in, Assessment: assessment, Budget: b}
	d, err := strategy.Route(context.Background(), r)
	if err != nil || d.Strategy != strategy.Clarification {
		t.Fatal(d, err)
	}
	var captured string
	agent, err := NewPythonInterviewer(context.Background(), &mockModel{fn: func(_ context.Context, msg []*schema.Message) (*schema.Message, error) {
		captured = msg[1].Content
		return schema.AssistantMessage(questionJSON, nil), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	v := &fv.VerificationContext{TargetClaimID: "unknown-claim", FactIndex: 0, Verdict: "unknown", Severity: "none", DecisionBasis: "unverified", Uncertainty: "missing conditions"}
	if _, err = agent.GenerateVerified(context.Background(), r, d, v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(captured, "不直接断言候选人错误") || strings.Contains(captured, "当前目标有独立核验依据") {
		t.Fatal(captured)
	}
	r.Assessment.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("retrieval failure")}
	d, err = strategy.Route(context.Background(), r)
	if err != nil || d.Strategy == strategy.Corrective || d.FactIndex != nil {
		t.Fatal(d, err)
	}
	if r.Budget != b {
		t.Fatal("generation spent budget")
	}
}
