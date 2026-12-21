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
	"ai-eino-interview-agent/chatApp/agent_service/quality"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	repo "ai-eino-interview-agent/internal/repository/project"
	interviewcycle "ai-eino-interview-agent/internal/service/interviewcycle"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	questiongeneration "ai-eino-interview-agent/internal/service/questiongeneration"
	questionplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage45QuestionModel struct {
	calls int
}

func (m *stage45QuestionModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	var payload struct {
		ModelEvidenceContext struct {
			Evidence []struct {
				RefID string `json:"ref_id"`
				Path  string `json:"path"`
			} `json:"evidence"`
		} `json:"model_evidence_context"`
	}
	start := strings.Index(messages[1].Content, "\n{")
	if start >= 0 {
		_ = json.Unmarshal([]byte(messages[1].Content[start+1:]), &payload)
	}
	ref := "E1"
	if len(payload.ModelEvidenceContext.Evidence) > 0 {
		ref = payload.ModelEvidenceContext.Evidence[0].RefID
	}
	text := "如果证据在问题生成期间发生变化，你会如何验证版本一致并避免使用过期快照？"
	description := "说明检查失败时如何阻止过期证据进入问题依据"
	if m.calls == 2 {
		text = "当证据无法证明完整检查链路时，你会怎样缩小问题范围并保留不确定性？"
		description = "说明证据不足时如何保守缩小范围而不虚构项目事实"
	} else if m.calls >= 3 {
		text = "切换到新的能力目标后，你会如何选择一个可以被源码证据支持的考察重点？"
		description = "说明新主题下如何从实际证据选择考察方向"
	}
	output, _ := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": description, "kind": "project_fact", "importance": "required",
			"evidence_refs": []string{ref}, "evaluation_criteria": "解释失败处理与边界",
			"acceptable_alternatives": []string{},
		}},
		"question_text": text,
	})
	return schema.AssistantMessage(string(output), nil), nil
}

type stage45QualityModel struct {
	calls       int
	prompts     []string
	outputBytes int
}

func (m *stage45QualityModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	m.prompts = append(m.prompts, messages[1].Content)
	var payload struct {
		Assessment struct {
			Answer string `json:"answer"`
		} `json:"assessment"`
		AssessmentPoints []struct {
			PointID string `json:"point_id"`
		} `json:"assessment_points"`
	}
	start := strings.Index(messages[1].Content, "\n{")
	if start >= 0 {
		if err := json.Unmarshal([]byte(messages[1].Content[start+1:]), &payload); err != nil {
			return nil, err
		}
	}
	status, quote, reason := "missing", "", "当前回答没有说明版本校验失败后的处理"
	if m.calls > 1 {
		status, quote, reason = "covered", payload.Assessment.Answer, "回答补充了版本与清单校验"
	}
	checklist := []map[string]any{}
	for _, point := range payload.AssessmentPoints {
		checklist = append(checklist, map[string]any{
			"point_id": point.PointID, "coverage_status": status,
			"answer_quote": quote, "reason": reason,
		})
	}
	output, _ := json.Marshal(map[string]any{
		"quality": map[string]any{
			"completeness": "sufficient", "depth": "sufficient", "reasoning": "sufficient",
			"engineering": "sufficient", "innovation": "not_applicable",
			"strengths": []string{}, "deficiencies": []string{}, "follow_up_topics": []string{},
		},
		"checklist": checklist,
	})
	m.outputBytes += len(output)
	return schema.AssistantMessage(string(output), nil), nil
}

func (m *stage45QualityModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (m *stage45QualityModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage45Fact struct{ calls int }

func (f *stage45Fact) VerifyFacts(context.Context, intervieweval.AssessmentInput) (intervieweval.FactAssessment, error) {
	f.calls++
	return intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}, nil
}

type stage45PlanReader struct{ value interviewplanDomain.TopicPlan }

func (r stage45PlanReader) GetInterviewPlan(context.Context, ip.Scope) (interviewplanDomain.TopicPlan, error) {
	return r.value, nil
}

type stage45CountingAssessor struct {
	inner *feedback.Service
	calls int
}

func (a *stage45CountingAssessor) AssessParallelWithChecklist(ctx context.Context, input intervieweval.AssessmentInput, basis intervieweval.ChecklistBasis) (feedback.ParallelAssessment, error) {
	a.calls++
	return a.inner.AssessParallelWithChecklist(ctx, input, basis)
}

func TestStage45ChecklistCoveragePublicationAndDynamicFollowUp(t *testing.T) {
	startedAt := time.Now()
	fixture := stage43Ready(t)
	questionModel := &stage45QuestionModel{}
	questionService, err := questiongeneration.New(questionModel, fixture.repo, questiongeneration.Config{
		MaxInputBytes: 64 * 1024, MaxHistory: 6, ModelProfile: "mock-stage45-question",
	})
	if err != nil {
		t.Fatal(err)
	}
	stage43Initial, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: fixture.selection, Budget: strategy.Budget{RemainingQuestions: 5}, Initial: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := questionService.Run(jobContext, questiongeneration.Request{Evidence: stage43Initial, QuestionIndex: 1})
	if err != nil {
		t.Fatal(err)
	}
	planService, err := interviewplan.New(fixture.repo, interviewplan.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	qualityModel := &stage45QualityModel{}
	qualityService, err := quality.NewService(jobContext, qualityModel)
	if err != nil {
		t.Fatal(err)
	}
	fact := &stage45Fact{}
	feedbackService, err := feedback.NewWithEvaluators(qualityService, fact)
	if err != nil {
		t.Fatal(err)
	}
	now := fixture.plan.Plan.UpdatedAt.Add(time.Minute)
	cycle, err := interviewcycle.New(fixture.repo, fixture.repo, planService, feedbackService, func() time.Time {
		now = now.Add(time.Second)
		return now
	})
	if err != nil {
		t.Fatal(err)
	}
	draftInput := intervieweval.AssessmentInput{
		QuestionIndex: 1, Question: initial.Candidate.QuestionText,
		Answer: "我只确认了当前读取到的路径，没有说明证据版本变化后的处理。",
		Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
	}
	if _, err := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session, Input: draftInput,
		Budget: strategy.Budget{MaxFollowUps: 2, RemainingQuestions: 4}, EvaluationID: "draft-eval",
	}); !errors.Is(err, interviewcycle.ErrNotBound) || qualityModel.calls != 0 {
		t.Fatalf("draft evaluated: err=%v quality_calls=%d", err, qualityModel.calls)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 1, initial.Candidate.QuestionText, "published-q1", "prepared"); err != nil {
		t.Fatal(err)
	}
	if _, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 1, EventID: "published-q1"}); !errors.Is(err, interviewplanDomain.ErrNotPublished) {
		t.Fatalf("prepared publication accepted: %v", err)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 1, initial.Candidate.QuestionText+"-different", "published-q1", "confirmed"); err != nil {
		t.Fatal(err)
	}
	if _, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 1, EventID: "published-q1"}); !errors.Is(err, interviewplanDomain.ErrNotPublished) {
		t.Fatalf("mismatched question accepted: %v", err)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 1, initial.Candidate.QuestionText, "published-q1", "confirmed"); err != nil {
		t.Fatal(err)
	}
	published, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 1, EventID: "published-q1"})
	if err != nil {
		t.Fatal(err)
	}
	if published.Basis.Publication == nil || published.Coverage.Revision != 2 || !published.Changed {
		t.Fatalf("published=%+v", published)
	}
	updatesBeforeCheck := repo.QueryCountForTest(fixture.repo, "UPDATE `opt2_question_bases`")
	if err := fixture.repo.CheckQuestionBasisPublication(jobContext, fixture.session, 1, *published.Basis.Publication); err != nil {
		t.Fatalf("read-only publication confirmation: %v", err)
	}
	if repo.QueryCountForTest(fixture.repo, "UPDATE `opt2_question_bases`") != updatesBeforeCheck {
		t.Fatal("publication confirmation mutated basis")
	}
	updatesBeforeRetry := repo.QueryCountForTest(fixture.repo, "UPDATE `opt2_question_bases`")
	publishedRetry, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 1, EventID: "published-q1"})
	updatesAfterRetry := repo.QueryCountForTest(fixture.repo, "UPDATE `opt2_question_bases`")
	if err != nil || publishedRetry.Coverage.Revision != 2 || publishedRetry.Changed ||
		updatesAfterRetry != updatesBeforeRetry {
		t.Fatalf("publication retry changed revision: %+v err=%v", publishedRetry, err)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 1, initial.Candidate.QuestionText, "published-q1-conflict", "confirmed"); err != nil {
		t.Fatal(err)
	}
	if _, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 1, EventID: "published-q1-conflict"}); !errors.Is(err, interviewplanDomain.ErrQuestionBasisConflict) {
		t.Fatalf("conflicting binding accepted: %v", err)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 1, initial.Candidate.QuestionText, "published-q1", "confirmed"); err != nil {
		t.Fatal(err)
	}
	budget1 := strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 0, RemainingQuestions: 4}
	assessment1Started := time.Now()
	round1, err := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 1, Question: initial.Candidate.QuestionText,
			Answer: "我只确认了当前读取到的路径，没有说明证据版本变化后的处理。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: budget1, EvaluationID: "eval-q1",
	})
	if err != nil || round1.Decision.Strategy != strategy.Deepening || qualityModel.calls != 1 || fact.calls != 1 {
		t.Fatalf("round1=%+v err=%v quality=%d fact=%d", round1, err, qualityModel.calls, fact.calls)
	}
	if round1.Assessment.Checklist == nil || round1.Coverage.Revision != 2 || round1.Changed {
		t.Fatalf("round1 checklist/coverage=%+v", round1)
	}
	assessment1Duration := time.Since(assessment1Started)

	nextSelection, err := planService.SelectNext(jobContext, round1.Coverage, round1.Decision, budget1, initial.Basis.QuestionPlan.EntryID, initial.Basis.QuestionPlan.CoverageKey)
	if err != nil || !nextSelection.Preserved || nextSelection.Entry == nil || nextSelection.Target == nil {
		t.Fatalf("next selection=%+v err=%v", nextSelection, err)
	}
	stage43Round2, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: round1.Coverage.Revision, Snapshot: fixture.snapshot,
		Selection: nextSelection, Decision: round1.Decision, Budget: budget1, Quality: round1.Assessment.Quality.Value,
	})
	if err != nil {
		t.Fatal(err)
	}
	round2Question, err := questionService.Run(jobContext, questiongeneration.Request{
		Evidence: stage43Round2, QuestionIndex: 2,
		History: []questiongeneration.HistoryQuestion{{
			QuestionIndex: 1, QuestionText: initial.Candidate.QuestionText,
			AnswerText: "我只确认了当前读取到的路径", TargetID: initial.Basis.QuestionPlan.TargetID,
			CoverageKey:      initial.Basis.QuestionPlan.CoverageKey,
			AssessmentPoints: []string{initial.Basis.AssessmentPoints[0].Description},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.repo.Stage45SeedPublicationForTest(fixture.session, 2, round2Question.Candidate.QuestionText, "published-q2", "confirmed"); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.repo.BindQuestionBasisPublication(jobContext, fixture.session, 2, "published-q2"); err != nil {
		t.Fatal(err)
	}
	countingAssessor := &stage45CountingAssessor{inner: feedbackService}
	hiddenCycle, err := interviewcycle.New(fixture.repo, stage45PlanReader{value: round1.Coverage}, planService, countingAssessor, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hiddenCycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: round2Question.Candidate.QuestionText,
			Answer: "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 1, RemainingQuestions: 3}, EvaluationID: "eval-q2-missing-publication",
	}); !errors.Is(err, interviewcycle.ErrCoverageOrder) || countingAssessor.calls != 0 {
		t.Fatalf("Q2 evaluated without own publication: err=%v calls=%d", err, countingAssessor.calls)
	}
	published2, err := cycle.Publish(jobContext, interviewcycle.PublicationRequest{Scope: fixture.session, QuestionIndex: 2, EventID: "published-q2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: round2Question.Candidate.QuestionText + "-wrong",
			Answer: "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 1, RemainingQuestions: 3}, EvaluationID: "eval-q2-wrong-input",
	}); !errors.Is(err, interviewcycle.ErrInvalid) || qualityModel.calls != 1 {
		t.Fatalf("wrong question accepted: err=%v quality_calls=%d", err, qualityModel.calls)
	}
	budget2 := strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 1, RemainingQuestions: 3}
	assessment2Started := time.Now()
	round2, err := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: round2Question.Candidate.QuestionText,
			Answer: "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: budget2, EvaluationID: "eval-q2",
	})
	if err != nil || round2.Decision.Strategy != strategy.NewTopic || qualityModel.calls != 2 || fact.calls != 2 || !round2.Changed {
		t.Fatalf("round2=%+v err=%v quality=%d fact=%d", round2, err, qualityModel.calls, fact.calls)
	}
	assessment2Duration := time.Since(assessment2Started)
	key1, key2 := initial.Basis.QuestionPlan.CoverageKey, round2Question.Basis.QuestionPlan.CoverageKey
	if key1 != key2 {
		t.Fatalf("deepening changed coverage key: %s vs %s", key1, key2)
	}
	var initialStatus, finalStatus interviewplanDomain.CoverageStatus
	for _, record := range round2.Coverage.Coverage {
		if record.Key == key1 {
			finalStatus = record.Status
		}
	}
	for _, record := range published.Coverage.Coverage {
		if record.Key == key1 {
			initialStatus = record.Status
		}
	}
	if initialStatus != interviewplanDomain.CoverageAsked || finalStatus != interviewplanDomain.CoveragePartial {
		t.Fatalf("coverage statuses initial=%s final=%s", initialStatus, finalStatus)
	}

	thirdSelection, err := planService.SelectNext(jobContext, round2.Coverage, round2.Decision, budget2, round2Question.Basis.QuestionPlan.EntryID, round2Question.Basis.QuestionPlan.CoverageKey)
	if err != nil || !thirdSelection.Selected || thirdSelection.Entry == nil || thirdSelection.Target == nil {
		t.Fatalf("third selection=%+v err=%v", thirdSelection, err)
	}
	stage43Round3, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: round2.Coverage.Revision, Snapshot: fixture.snapshot,
		Selection: thirdSelection, Decision: round2.Decision, Budget: budget2,
	})
	if err != nil {
		t.Fatal(err)
	}
	round3Question, err := questionService.Run(jobContext, questiongeneration.Request{
		Evidence: stage43Round3, QuestionIndex: 3,
		History: []questiongeneration.HistoryQuestion{
			{QuestionIndex: 1, QuestionText: initial.Candidate.QuestionText, AnswerText: "我只确认了当前读取到的路径", TargetID: initial.Basis.QuestionPlan.TargetID, CoverageKey: initial.Basis.QuestionPlan.CoverageKey},
			{QuestionIndex: 2, QuestionText: round2Question.Candidate.QuestionText, AnswerText: "我会重新核对版本与 ManifestHash", TargetID: round2Question.Basis.QuestionPlan.TargetID, CoverageKey: round2Question.Basis.QuestionPlan.CoverageKey},
		},
	})
	if err != nil || round3Question.Basis.QuestionIndex != 3 {
		t.Fatalf("third question=%+v err=%v", round3Question, err)
	}

	observation := map[string]any{
		"kind":          "stage45_offline_multiround_engineering_not_semantic_quality",
		"initial_basis": initial.Basis, "initial_stage43_status": stage43Initial.Status,
		"published_q1": published,
		"round1": map[string]any{
			"question": initial.Candidate.QuestionText, "answer": "我只确认了当前读取到的路径，没有说明证据版本变化后的处理。",
			"assessment": round1.Assessment, "decision": round1.Decision, "revision": round1.Coverage.Revision, "changed": round1.Changed,
		},
		"round2_question": round2Question, "round2_basis": round2Question.Basis, "round2_stage43_status": stage43Round2.Status,
		"published_q2": published2,
		"round2": map[string]any{
			"question": round2Question.Candidate.QuestionText, "answer": "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			"assessment": round2.Assessment, "decision": round2.Decision, "revision": round2.Coverage.Revision, "changed": round2.Changed,
		},
		"round3_question": round3Question, "round3_basis": round3Question.Basis,
		"round3_stage43_status": stage43Round3.Status, "round3_selection": thirdSelection,
		"coverage": map[string]any{"key": key1, "after_publication": initialStatus, "final": finalStatus},
		"calls": map[string]any{
			"quality": qualityModel.calls, "checklist_independent": 0, "fact": fact.calls,
			"question_generation": questionModel.calls, "stage43_code_rag": stage43Initial.CodeRAGCalls + stage43Round2.CodeRAGCalls + stage43Round3.CodeRAGCalls,
			"stage43_embedding": stage43Initial.EmbeddingCalls + stage43Round2.EmbeddingCalls + stage43Round3.EmbeddingCalls,
		},
		"binding_guards": map[string]any{
			"draft_rejected": true, "prepared_rejected": true, "wrong_question_rejected": true,
			"own_publication_required": true, "conflicting_binding_rejected": true,
		},
		"publication_retry": map[string]any{
			"revision": publishedRetry.Coverage.Revision, "changed": publishedRetry.Changed,
			"basis_updates_before": updatesBeforeRetry, "basis_updates_after": updatesAfterRetry,
		},
		"timing_ms": map[string]any{
			"round1_quality_fact": float64(assessment1Duration.Microseconds()) / 1000,
			"round2_quality_fact": float64(assessment2Duration.Microseconds()) / 1000,
			"total":               float64(time.Since(startedAt).Microseconds()) / 1000,
		},
		"question_generation_metrics": map[string]any{
			"initial": initial.Metrics, "round2": round2Question.Metrics,
		},
		"stage43_metrics": map[string]any{
			"initial": stage43Initial, "round2": stage43Round2,
		},
	}
	raw, _ := json.MarshalIndent(observation, "", "  ")
	dir := t.TempDir()
	if configured := os.Getenv("STAGE45_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stage45-multiround.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	promptRaw, _ := json.MarshalIndent(map[string]any{
		"prompts": qualityModel.prompts, "calls": qualityModel.calls,
		"input_bytes": func() []int {
			out := []int{}
			for _, prompt := range qualityModel.prompts {
				out = append(out, len(prompt))
			}
			return out
		}(),
		"output_bytes": qualityModel.outputBytes,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "stage45-quality-prompts.json"), promptRaw, 0600); err != nil {
		t.Fatal(err)
	}
	publicationRetryEvidence, _ := json.MarshalIndent(map[string]any{
		"kind": "stage45_publication_retry", "revision": publishedRetry.Coverage.Revision,
		"changed": publishedRetry.Changed, "basis_updates_before": updatesBeforeRetry,
		"basis_updates_after": updatesAfterRetry,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "stage45-publication-idempotency.json"), publicationRetryEvidence, 0600); err != nil {
		t.Fatal(err)
	}
	_, routerErr := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: round2Question.Candidate.QuestionText,
			Answer: "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: strategy.Budget{MaxFollowUps: 0, FollowUpsUsed: 1, RemainingQuestions: 3}, EvaluationID: "eval-q2-invalid-budget",
	})
	afterRouterFailure, readErr := fixture.repo.GetInterviewPlan(jobContext, fixture.session)
	if routerErr == nil || readErr != nil || afterRouterFailure.Revision != round2.Coverage.Revision {
		t.Fatalf("router failure changed coverage: err=%v revision=%d want=%d read=%v", routerErr, afterRouterFailure.Revision, round2.Coverage.Revision, readErr)
	}
	routerEvidence, _ := json.MarshalIndent(map[string]any{
		"kind": "stage45_router_validation_before_coverage", "error": errorText(routerErr),
		"revision_after": afterRouterFailure.Revision, "quality_calls": qualityModel.calls, "fact_calls": fact.calls,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "stage45-router-failure.json"), routerEvidence, 0600); err != nil {
		t.Fatal(err)
	}
	round2Retry, err := cycle.Evaluate(jobContext, interviewcycle.EvaluationRequest{
		Scope: fixture.session,
		Input: intervieweval.AssessmentInput{
			QuestionIndex: 2, Question: round2Question.Candidate.QuestionText,
			Answer: "我会重新核对版本与 ManifestHash，并在不一致时拒绝这份证据。",
			Domain: "AI", Difficulty: "advanced", History: []intervieweval.DialogueTurn{},
		},
		Budget: budget2, EvaluationID: "eval-q2",
	})
	if err != nil || round2Retry.Coverage.Revision != round2.Coverage.Revision || round2Retry.Changed {
		t.Fatalf("evaluation retry advanced revision: before=%d after=%+v err=%v", round2.Coverage.Revision, round2Retry, err)
	}
	idempotency, _ := json.MarshalIndent(map[string]any{
		"kind": "stage45_evaluation_idempotency", "revision": round2Retry.Coverage.Revision, "changed": round2Retry.Changed,
		"decision": round2Retry.Decision, "quality_calls": qualityModel.calls, "fact_calls": fact.calls,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "stage45-idempotency.json"), idempotency, 0600); err != nil {
		t.Fatal(err)
	}
}
