package interviewplan

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

func questionSnapshot(value TopicPlan) p.IndexBuild {
	return p.IndexBuild{
		Scope:        p.Scope{OwnerID: value.Scope.UserID, ProjectID: value.ProjectID, VersionID: value.ProjectVersionID},
		BuildID:      p.HashBytes([]byte("question-build-" + value.PlanHash)),
		ManifestHash: p.HashBytes([]byte("question-manifest-" + value.PlanHash)),
	}
}

func projectQuestionFixture(t *testing.T) (topic.TopicSet, TopicPlan, Selection, p.IndexBuild) {
	t.Helper()
	set, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "RAG", Priority: PriorityHigh},
		{Name: "Agent", Priority: PriorityHigh},
	}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	selection := mustSelect(t, value, 5)
	if !selection.Selected || selection.Entry == nil || selection.Target == nil {
		t.Fatalf("selection=%+v", selection)
	}
	return set, value, selection, questionSnapshot(value)
}

func TestQuestionPlanInitialAndSearchMapping(t *testing.T) {
	topics, value, selection, snapshot := projectQuestionFixture(t)
	question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
		Plan: value, Snapshot: snapshot, Topics: topics, Selection: selection,
		Budget: strategy.Budget{RemainingQuestions: 5}, Initial: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if question.SourceIntent != ProjectGrounded || question.EntryID != selection.Target.EntryID || question.CoverageKey != selection.Target.CoverageKey || question.Mechanism == "" {
		t.Fatalf("question binding=%+v", question)
	}
	if question.QuestionIntent != topic.IntentMechanism || question.CognitiveDepth != topic.DepthAnalyze {
		t.Fatalf("intent/depth=%s/%s", question.QuestionIntent, question.CognitiveDepth)
	}
	if !containsRole(question.RequiredEvidence, d.Definition) || !containsRole(question.RequiredEvidence, d.Implementation) {
		t.Fatalf("roles=%v", question.RequiredEvidence)
	}
	request, err := BuildQuestionSearchRequest(question, topics)
	if err != nil {
		t.Fatal(err)
	}
	if request.Purpose != d.Question || request.Objective != question.Objective || !strings.Contains(request.SemanticQuery, question.Mechanism) || len(request.Keywords) == 0 || request.Budget != d.DefaultSearchBudget() {
		t.Fatalf("request=%+v", request)
	}
	if len(request.Symbols) != 0 {
		t.Fatalf("fixture had no trusted qualified symbols but got %+v", request.Symbols)
	}
	raw, _ := json.Marshal(question)
	if strings.Contains(string(raw), "correction") || strings.Contains(string(raw), "question_text") {
		t.Fatalf("question plan crossed the Stage4.3 boundary: %s", raw)
	}
}

func TestQuestionPlanFollowUpsUseRouterSelections(t *testing.T) {
	topics, value, initial, snapshot := projectQuestionFixture(t)
	answer := "RAG 只需要向量检索，不需要关键词召回。"
	fact := &intervieweval.FactAssessment{
		Status: intervieweval.FactStatusCompleted,
		Claims: []intervieweval.FactCheckResult{{
			Quote: "不需要关键词召回", Claim: "RAG 只需要向量检索", ClaimType: intervieweval.ClaimTypeDefinition,
			Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2,
			Reason: "缺少关键词通道", Correction: "不向问题规划传递",
		}},
	}
	quality := &intervieweval.QualityAssessment{
		Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualityInsufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable, Strengths: []string{},
		Deficiencies: []string{"缺少异常路径"}, FollowUpTopics: []string{"检索失败处理"},
	}
	cases := []struct {
		name    string
		fact    *intervieweval.FactAssessment
		quality *intervieweval.QualityAssessment
	}{
		{"corrective", fact, quality},
		{"clarification", &intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{{
			Quote: "不需要关键词召回", Claim: "关键词召回是否必要", ClaimType: intervieweval.ClaimTypeDefinition,
			Verdict: intervieweval.VerdictUnknown, Severity: intervieweval.SeverityNone,
			Reason: "版本和条件不足", Correction: "",
		}}}, quality},
		{"deepening", nil, quality},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assessment := feedback.ParallelAssessment{
				QuestionIndex: 2,
				Quality:       feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: tc.quality},
				Fact:          feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: tc.fact},
			}
			if tc.fact == nil {
				assessment.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}}
			}
			request := strategy.Request{
				Input: intervieweval.AssessmentInput{
					QuestionIndex: 2, Question: "请解释", Answer: answer, Domain: "AI", Difficulty: "advanced",
					History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景", Answer: "历史回答"}},
				},
				Assessment: assessment,
				Budget:     strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 0, RemainingQuestions: 3},
			}
			decision, err := strategy.Route(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			selection, err := SelectNext(context.Background(), value, decision, request.Budget, initial.Entry.EntryID, initial.Target.CoverageKey)
			if err != nil {
				t.Fatal(err)
			}
			question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
				Plan: value, Snapshot: snapshot, Topics: topics, Selection: selection,
				Decision: decision, Budget: request.Budget, Fact: tc.fact, Quality: tc.quality,
			})
			if err != nil {
				t.Fatal(err)
			}
			if question.Strategy != decision.Strategy || question.EntryID != initial.Entry.EntryID || question.CoverageKey != initial.Target.CoverageKey {
				t.Fatalf("router target not preserved decision=%+v question=%+v", decision, question)
			}
			switch tc.name {
			case "corrective":
				if question.Claim == nil || question.Claim.Verdict != intervieweval.VerdictIncorrect || strings.Contains(question.Objective, "不向问题规划传递") {
					t.Fatalf("claim=%+v objective=%s", question.Claim, question.Objective)
				}
			case "clarification":
				if question.Claim == nil || question.Claim.Verdict != intervieweval.VerdictUnknown {
					t.Fatalf("claim=%+v", question.Claim)
				}
			case "deepening":
				if question.QualityGap == nil || len(question.QualityGap.Dimensions) == 0 || !strings.Contains(question.Objective, "缺少异常路径") {
					t.Fatalf("gap=%+v objective=%s", question.QualityGap, question.Objective)
				}
			}
		})
	}
}

func TestQuestionPlanGeneralAndStopDoNotPlanSearch(t *testing.T) {
	set, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{{Name: "Java", Priority: PriorityHigh}}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	selection := mustSelect(t, value, 3)
	if selection.Entry == nil || selection.Entry.SourceIntent != General {
		t.Fatalf("selection=%+v", selection)
	}
	question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
		Plan: value, Snapshot: questionSnapshot(value), Topics: set, Selection: selection,
		Budget: strategy.Budget{RemainingQuestions: 3}, Initial: true,
	})
	if err != nil || question.SourceIntent != General || question.TopicID != "" {
		t.Fatalf("question=%+v err=%v", question, err)
	}
	if _, err = BuildQuestionSearchRequest(question, set); !errors.Is(err, ErrQuestionPlanBinding) {
		t.Fatalf("general search request err=%v", err)
	}
	decision := strategy.Decision{Status: strategy.Stop, CanGenerate: false, Strategy: strategy.NewTopic}
	_, err = BuildQuestionPlan(context.Background(), QuestionPlanInput{
		Plan: value, Snapshot: questionSnapshot(value), Topics: set, Selection: planStopSelection(selection),
		Decision: decision, Budget: strategy.Budget{RemainingQuestions: 2},
	})
	if !errors.Is(err, ErrNoQuestionPlan) {
		t.Fatalf("stop err=%v", err)
	}
}

func TestQuestionPlanNewTopicUsesActualRouterSelection(t *testing.T) {
	topics, value, initial, snapshot := projectQuestionFixture(t)
	request := routerRequestWithoutIssues()
	request.Budget = strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 2, RemainingQuestions: 3}
	decision, err := strategy.Route(context.Background(), request)
	if err != nil || decision.Strategy != strategy.NewTopic || decision.ReasonCode != strategy.FollowUpsExhausted {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	selection, err := SelectNext(context.Background(), value, decision, request.Budget, initial.Entry.EntryID)
	if err != nil || !selection.Selected || selection.Target == nil || selection.Entry.EntryID == initial.Entry.EntryID {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
		Plan: value, Snapshot: snapshot, Topics: topics, Selection: selection,
		Decision: decision, Budget: request.Budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	if question.Strategy != strategy.NewTopic || question.EntryID != selection.Entry.EntryID || question.CoverageKey != selection.Target.CoverageKey {
		t.Fatalf("question=%+v selection=%+v", question, selection)
	}
}

func TestQuestionPlanGeneralFollowUpObjectives(t *testing.T) {
	topics, input := fixtureSet(t)
	input.Targets = CompetencyTargets{Targets: []CompetencyTarget{
		{Name: "Java", Priority: PriorityHigh},
		{Name: "Kotlin", Priority: PriorityHigh},
	}}
	value, err := Build(input)
	if err != nil {
		t.Fatal(err)
	}
	initial := mustSelect(t, value, 4)
	if initial.Entry == nil || initial.Entry.SourceIntent != General {
		t.Fatalf("initial=%+v", initial)
	}
	answer := "Java 对象都会复制，并发边界也不存在。"
	incorrect := &intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{{
		Quote: "对象都会复制", Claim: "Java 对象都会复制", ClaimType: intervieweval.ClaimTypeOther,
		Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2,
		Reason: "引用传递场景被遗漏", Correction: "internal only",
	}}}
	unknown := &intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{{
		Quote: "并发边界也不存在", Claim: "Java 并发边界不存在", ClaimType: intervieweval.ClaimTypePrinciple,
		Verdict: intervieweval.VerdictUnknown, Severity: intervieweval.SeverityNone,
		Reason: "版本和场景不足", Correction: "",
	}}}
	gap := &intervieweval.QualityAssessment{
		Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualityInsufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable, Strengths: []string{},
		Deficiencies: []string{"缺少并发边界分析"}, FollowUpTopics: []string{"Java 内存模型"},
	}
	cases := []struct {
		name    string
		fact    *intervieweval.FactAssessment
		quality *intervieweval.QualityAssessment
		check   string
	}{
		{"corrective", incorrect, gap, incorrect.Claims[0].Claim},
		{"clarification", unknown, gap, unknown.Claims[0].Claim},
		{"deepening", &intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}, gap, "缺少并发边界分析"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := strategy.Request{
				Input: intervieweval.AssessmentInput{
					QuestionIndex: 2, Question: "继续说明", Answer: answer, Domain: "Java", Difficulty: "advanced",
					History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景", Answer: "历史回答"}},
				},
				Assessment: feedback.ParallelAssessment{
					QuestionIndex: 2,
					Quality:       feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: tc.quality},
					Fact:          feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: tc.fact},
				},
				Budget: strategy.Budget{MaxFollowUps: 2, RemainingQuestions: 3},
			}
			decision, err := strategy.Route(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			selection, err := SelectNext(context.Background(), value, decision, request.Budget, initial.Entry.EntryID, initial.Target.CoverageKey)
			if err != nil {
				t.Fatal(err)
			}
			question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
				Plan: value, Snapshot: questionSnapshot(value), Topics: topics, Selection: selection,
				Decision: decision, Budget: request.Budget, Fact: tc.fact, Quality: tc.quality,
			})
			if err != nil {
				t.Fatal(err)
			}
			if question.SourceIntent != General || question.Strategy != decision.Strategy || !strings.Contains(question.Objective, tc.check) || strings.Contains(question.Objective, "实现原理") {
				t.Fatalf("decision=%+v objective=%s", decision, question.Objective)
			}
			t.Logf("strategy=%s claim_or_gap=%q objective=%q", decision.Strategy, tc.check, question.Objective)
		})
	}

	request := routerRequestWithoutIssues()
	request.Budget = strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 2, RemainingQuestions: 3}
	decision, err := strategy.Route(context.Background(), request)
	if err != nil || decision.Strategy != strategy.NewTopic {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	selection, err := SelectNext(context.Background(), value, decision, request.Budget, initial.Entry.EntryID)
	if err != nil || selection.Entry == nil || selection.Entry.EntryID == initial.Entry.EntryID {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	question, err := BuildQuestionPlan(context.Background(), QuestionPlanInput{
		Plan: value, Snapshot: questionSnapshot(value), Topics: topics, Selection: selection,
		Decision: decision, Budget: request.Budget,
	})
	if err != nil || question.SourceIntent != General || question.Strategy != strategy.NewTopic || !strings.Contains(question.Objective, question.TargetName) {
		t.Fatalf("question=%+v err=%v", question, err)
	}
	t.Logf("strategy=%s target=%q objective=%q", question.Strategy, question.TargetName, question.Objective)
}

func planStopSelection(selection Selection) Selection {
	selection.Selected = false
	selection.Preserved = false
	return selection
}

func containsRole(values []d.EvidenceRole, wanted d.EvidenceRole) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
