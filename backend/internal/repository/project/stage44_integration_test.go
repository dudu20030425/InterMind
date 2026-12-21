package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	repo "ai-eino-interview-agent/internal/repository/project"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	questiongeneration "ai-eino-interview-agent/internal/service/questiongeneration"
	questionplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage44QuestionModel struct {
	calls   int
	prompts []string
}

type stage44Prompt struct {
	ModelEvidenceContext struct {
		Evidence []struct {
			RefID string `json:"ref_id"`
			Path  string `json:"path"`
		} `json:"evidence"`
	} `json:"model_evidence_context"`
}

func (m *stage44QuestionModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
		return nil, errors.New("unexpected stage4.4 model messages")
	}
	m.prompts = append(m.prompts, messages[0].Content+"\n"+messages[1].Content)
	ref := "E1"
	var prompt stage44Prompt
	if start := strings.Index(messages[1].Content, "\n{"); start >= 0 {
		_ = json.Unmarshal([]byte(messages[1].Content[start+1:]), &prompt)
	}
	selectRef := func(suffix string) {
		for _, evidence := range prompt.ModelEvidenceContext.Evidence {
			if strings.HasSuffix(filepath.ToSlash(evidence.Path), suffix) {
				ref = evidence.RefID
				return
			}
		}
	}
	if strings.Contains(messages[1].Content, "Eino 结构化执行与严格文本输出") {
		selectRef("chatApp/agent_service/structured/runner.go")
	} else {
		selectRef("internal/service/coderag/snapshot.go")
	}
	text := "请结合当前项目证据，说明该机制在版本变化或异常边界下如何保持可信，并分析关键校验条件。"
	description := "能够依据当前源码证据说明快照版本绑定、失败处理和工程边界"
	pointKind := "project_fact"
	evidenceRefs := []string{ref}
	if strings.Contains(messages[1].Content, "Eino 结构化执行与严格文本输出") {
		text = "如果结构化模型输出不满足严格字段契约，你会怎样设计执行边界并避免把失败结果误当成有效问题？"
		description = "比较严格解码、失败回退与结构化执行边界的合理设计方案"
		pointKind = "open_design"
		evidenceRefs = []string{}
	}
	output, err := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description":             description,
			"kind":                    pointKind,
			"importance":              "required",
			"evidence_refs":           evidenceRefs,
			"evaluation_criteria":     "准确解释相关校验条件，并区分静态实现与未观察到的运行结果",
			"acceptable_alternatives": []string{},
		}},
		"question_text": text,
	})
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(output), nil), nil
}

func TestStage44EvidenceFirstInitialAndNewTopic(t *testing.T) {
	fixture := stage43Ready(t)
	initialStage43, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: fixture.selection, Budget: strategy.Budget{RemainingQuestions: 5}, Initial: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if initialStage43.Status != questionplan.StatusFound && initialStage43.Status != questionplan.StatusPartial {
		t.Fatalf("initial stage4.3=%+v", initialStage43)
	}

	chat := &stage44QuestionModel{}
	service, err := questiongeneration.New(chat, fixture.repo, questiongeneration.Config{
		MaxInputBytes: 64 * 1024, MaxHistory: 6, ModelProfile: "mock-stage44-chatmodel",
	})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := service.Run(jobContext, questiongeneration.Request{Evidence: initialStage43, QuestionIndex: 1})
	if err != nil {
		t.Fatal(err)
	}
	if initial.Status != questiongeneration.StatusGenerated || chat.calls != 1 || initial.Metrics.ChatCalls != 1 ||
		initial.Metrics.NewCodeRAGCalls != 0 || initial.Metrics.NewEmbeddingCalls != 0 ||
		len(initial.Basis.AssessmentPoints) == 0 || len(initial.Basis.EvidenceRefs) == 0 ||
		initial.Basis.QuestionIndex != 1 || initial.Basis.BasisStatus != plan.QuestionBasisDraft {
		t.Fatalf("initial stage4.4=%+v calls=%d", initial, chat.calls)
	}
	initialRead, err := fixture.repo.GetQuestionBasis(jobContext, fixture.session, 1)
	if err != nil || initialRead.BasisHash != initial.Basis.BasisHash || initialRead.Candidate() != initial.Candidate {
		t.Fatalf("initial read=%+v err=%v", initialRead, err)
	}
	visible, _ := json.Marshal(initial.Candidate)
	if strings.Contains(string(visible), "assessment_points") || strings.Contains(string(visible), "evidence_refs") {
		t.Fatalf("internal basis leaked in candidate output: %s", visible)
	}
	reused, wasReused, err := fixture.repo.SaveQuestionBasis(jobContext, initialRead)
	if err != nil || !wasReused || reused.BasisHash != initialRead.BasisHash {
		t.Fatalf("idempotent save=%+v reused=%v err=%v", reused, wasReused, err)
	}
	conflict := initialRead
	conflict.QuestionText += "（冲突内容）"
	if err := conflict.Seal(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fixture.repo.SaveQuestionBasis(jobContext, conflict); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("same identity conflict err=%v", err)
	}
	invalidNoMatch := initialRead
	invalidNoMatch.SourceStatus = plan.EvidenceNoMatch
	invalidNoMatch.SourceMode = plan.NeutralNoMatch
	if _, _, err := fixture.repo.SaveQuestionBasis(jobContext, invalidNoMatch); !errors.Is(err, repo.ErrInvalid) {
		t.Fatalf("invalid no_match basis save err=%v", err)
	}
	if _, err := fixture.repo.GetQuestionBasis(jobContext, ip.Scope{UserID: fixture.session.UserID, ReportID: fixture.session.ReportID, SessionID: "other-session"}, 1); err == nil {
		t.Fatal("cross-session question basis read unexpectedly succeeded")
	}

	quality := intervieweval.QualityAssessment{
		Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable, Strengths: []string{},
		Deficiencies: []string{}, FollowUpTopics: []string{},
	}
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}
	routerRequest := strategy.Request{
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: "请继续说明", Answer: "当前主题回答", Domain: "AI", Difficulty: "advanced",
			History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: initial.Candidate.QuestionText, Answer: "历史回答"}},
		},
		Assessment: feedback.ParallelAssessment{
			QuestionIndex: 2,
			Quality:       feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &quality},
			Fact:          feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact},
		},
		Budget: strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 2, RemainingQuestions: 3},
	}
	decision, err := strategy.Route(jobContext, routerRequest)
	if err != nil || decision.Strategy != strategy.NewTopic {
		t.Fatalf("router=%+v err=%v", decision, err)
	}
	planService, err := interviewplan.New(fixture.repo, interviewplan.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	selection, err := planService.SelectNext(jobContext, fixture.plan.Plan, decision, routerRequest.Budget, fixture.selection.Entry.EntryID, fixture.selection.Target.CoverageKey)
	if err != nil || !selection.Selected || selection.Entry == nil || selection.Target == nil {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	newTopicStage43, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: selection, Decision: decision, Budget: routerRequest.Budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	points := make([]string, 0, len(initial.Basis.AssessmentPoints))
	for _, point := range initial.Basis.AssessmentPoints {
		points = append(points, point.Description)
	}
	newTopic, err := service.Run(jobContext, questiongeneration.Request{
		Evidence: newTopicStage43, QuestionIndex: 2,
		History: []questiongeneration.HistoryQuestion{{
			QuestionIndex: 1, QuestionText: initial.Candidate.QuestionText, AnswerText: "历史回答",
			TargetID: fixture.selection.Target.TargetID, CoverageKey: fixture.selection.Target.CoverageKey, AssessmentPoints: points,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if newTopic.Status != questiongeneration.StatusGenerated || newTopic.Basis.Strategy != strategy.NewTopic ||
		newTopic.Basis.QuestionPlan.EntryID != selection.Entry.EntryID || newTopic.Basis.QuestionIndex != 2 ||
		chat.calls != 2 || newTopic.Metrics.ChatCalls != 1 {
		t.Fatalf("new topic=%+v calls=%d", newTopic, chat.calls)
	}
	newTopicRead, err := fixture.repo.GetQuestionBasis(jobContext, fixture.session, 2)
	if err != nil || newTopicRead.BasisHash != newTopic.Basis.BasisHash ||
		newTopicRead.QuestionPlan.CoverageKey != selection.Target.CoverageKey {
		t.Fatalf("new topic read=%+v err=%v", newTopicRead, err)
	}

	observation := map[string]any{
		"kind":  "stage44_offline_real_source_initial_and_newtopic_not_semantic_quality",
		"scope": fixture.session, "project_scope": fixture.projectScope,
		"stage43_initial_status": initialStage43.Status, "stage44_initial": initial,
		"initial_basis":           initial.Basis,
		"stage43_newtopic_status": newTopicStage43.Status, "stage44_newtopic": newTopic,
		"newtopic_basis":  newTopic.Basis,
		"router_decision": decision, "selection": selection,
		"initial_readback_hash": initialRead.BasisHash, "newtopic_readback_hash": newTopicRead.BasisHash,
		"visible_output": initial.Candidate, "generation_profile": initial.Basis.Generation,
		"metrics": map[string]any{
			"stage44_chat_calls":          chat.calls,
			"stage44_new_code_rag_calls":  initial.Metrics.NewCodeRAGCalls + newTopic.Metrics.NewCodeRAGCalls,
			"stage44_new_embedding_calls": initial.Metrics.NewEmbeddingCalls + newTopic.Metrics.NewEmbeddingCalls,
			"stage43_code_rag_calls":      initialStage43.CodeRAGCalls + newTopicStage43.CodeRAGCalls,
			"stage43_embedding_calls":     initialStage43.EmbeddingCalls + newTopicStage43.EmbeddingCalls,
			"initial_input_bytes":         initial.Metrics.InputBytes,
			"initial_output_bytes":        initial.Metrics.OutputBytes,
			"newtopic_input_bytes":        newTopic.Metrics.InputBytes,
			"newtopic_output_bytes":       newTopic.Metrics.OutputBytes,
			"initial_total_ms":            float64(initial.Metrics.TotalDuration.Microseconds()) / 1000,
			"newtopic_total_ms":           float64(newTopic.Metrics.TotalDuration.Microseconds()) / 1000,
			"initial_source_bytes":        initialStage43.View.RetrievedSourceBytes,
			"newtopic_source_bytes":       newTopicStage43.View.RetrievedSourceBytes,
		},
	}
	data, err := json.MarshalIndent(observation, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if configured := os.Getenv("STAGE44_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stage44-e2e.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	promptData, err := json.MarshalIndent(chat.prompts, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stage44-model-prompts.json"), promptData, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("initial=%fms newtopic=%fms chat_calls=%d new_rag_calls=%d evidence=%d/%d input_bytes=%d/%d",
		float64(initial.Metrics.TotalDuration.Microseconds())/1000,
		float64(newTopic.Metrics.TotalDuration.Microseconds())/1000,
		chat.calls, initial.Metrics.NewCodeRAGCalls+newTopic.Metrics.NewCodeRAGCalls,
		len(initial.Basis.EvidenceRefs), len(newTopic.Basis.EvidenceRefs),
		initial.Metrics.InputBytes, newTopic.Metrics.InputBytes)
}
