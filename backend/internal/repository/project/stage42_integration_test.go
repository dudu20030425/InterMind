package project_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
)

func stage42TopicResult(t *testing.T) (*repo.MySQL, p.Scope, rag.Snapshot, projecttopic.RunResult) {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range []string{
		"chatApp/agent_service/structured/runner.go",
		"internal/service/coderag/source.go",
		"api/handler/interview/mianshi/engine.go",
		"internal/service/interviewpersistence/service.go",
	} {
		files[name] = readRealSourceFile(t, name)
	}
	files["go.mod"] = readRealSourceFile(t, "go.mod")
	readme, err := os.ReadFile("../../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	files["README.md"] = readme
	r, scope, embedding, indexStore := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, scope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage42",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, scope.ProjectID, scope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage41FixtureModel{}
	profile := topic.DefaultProfile("fixture-stage42-topics")
	generator, _ := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	service, _ := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	topics, err := service.Ensure(jobContext, snapshot, profile)
	if err != nil || topics.Status != topic.GenerationReady || topics.ModelCalls != 1 {
		t.Fatalf("topics=%+v err=%v", topics, err)
	}
	return r, scope, snapshot, topics
}

func stage42Session(t *testing.T, r *repo.MySQL, value ip.Scope) {
	t.Helper()
	if err := r.Stage42SeedSessionForTest(value); err != nil {
		t.Fatal(err)
	}
}

func TestStage42RealTopicsJobPlansCoverageAndReuse(t *testing.T) {
	r, projectScope, _, topics := stage42TopicResult(t)
	service, _ := interviewplan.New(r, interviewplan.ServiceConfig{Now: func() time.Time {
		return time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	}})
	aiSession := ip.Scope{UserID: projectScope.OwnerID, ReportID: 401, SessionID: "Stage42-AI"}
	goSession := ip.Scope{UserID: projectScope.OwnerID, ReportID: 402, SessionID: "Stage42-Go"}
	defaultSession := ip.Scope{UserID: projectScope.OwnerID, ReportID: 403, SessionID: "Stage42-Default"}
	stage42Session(t, r, aiSession)
	stage42Session(t, r, goSession)
	stage42Session(t, r, defaultSession)
	aiTargets := plan.CompetencyTargets{Targets: []plan.CompetencyTarget{
		{Name: "RAG", Priority: plan.PriorityHigh},
		{Name: "Agent", Priority: plan.PriorityHigh},
		{Name: "Go 并发", Priority: plan.PriorityNormal},
	}}
	ai, err := service.Ensure(jobContext, topics, nil, interviewplan.SessionConfig{
		Scope: aiSession, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, aiTargets)
	if err != nil || ai.Status != interviewplan.BuildReady || ai.ChatCalls != 0 || ai.Embedding != 0 || ai.CodeRAG != 0 {
		t.Fatalf("AI plan=%+v err=%v", ai, err)
	}
	if !planHasGrounding(ai.Plan, plan.ProjectGrounded) || !planHasGrounding(ai.Plan, plan.General) {
		t.Fatalf("AI plan missing project/general distinction: %+v", ai.Plan.Entries)
	}
	goTargets := plan.CompetencyTargets{Targets: []plan.CompetencyTarget{
		{Name: "Go", Priority: plan.PriorityHigh},
		{Name: "MySQL", Priority: plan.PriorityNormal},
	}}
	goPlan, err := service.Ensure(jobContext, topics, nil, interviewplan.SessionConfig{
		Scope: goSession, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, goTargets)
	if err != nil || goPlan.Status != interviewplan.BuildReady || ai.Plan.PlanHash == goPlan.Plan.PlanHash {
		t.Fatalf("Go plan=%+v err=%v", goPlan, err)
	}
	defaultPlan, err := service.Ensure(jobContext, topics, nil, interviewplan.SessionConfig{
		Scope: defaultSession, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, plan.CompetencyTargets{})
	if err != nil || defaultPlan.Status != interviewplan.BuildReady || len(defaultPlan.Plan.Targets.Targets) != 0 || len(defaultPlan.Plan.Entries) == 0 {
		t.Fatalf("default plan=%+v err=%v", defaultPlan, err)
	}
	read, err := r.GetInterviewPlan(jobContext, aiSession)
	if err != nil || read.PlanHash != ai.Plan.PlanHash {
		t.Fatalf("readback=%+v err=%v", read, err)
	}
	if _, err := service.RecordEvaluation(jobContext, aiSession, plan.EvaluationEvent{EvaluationID: "E-before-publish", QuestionID: "Q-missing", Failed: true, Correctness: plan.CorrectnessNotAssessed, OccurredAt: read.UpdatedAt.Add(time.Minute)}); err == nil {
		t.Fatal("failed evaluation without publication was accepted")
	}
	selectionStarted := time.Now()
	selection, err := service.SelectInitial(jobContext, read, strategy.Budget{RemainingQuestions: 5})
	selectionDuration := time.Since(selectionStarted)
	if err != nil || !selection.Selected || selection.Entry == nil {
		t.Fatalf("initial selection=%+v err=%v", selection, err)
	}
	firstEntry := *selection.Entry
	published, err := service.RecordPublication(jobContext, aiSession, plan.PublicationEvent{
		SessionID: aiSession.SessionID, QuestionID: "Stage42-Q1", QuestionIndex: 1,
		EntryID: firstEntry.EntryID, CoverageKeys: firstEntry.CoverageKeys,
		Confirmed: true, OccurredAt: read.CreatedAt.Add(time.Minute),
	})
	if err != nil || published.Status != "published" || !published.Changed {
		t.Fatalf("publication=%+v err=%v", published, err)
	}
	duplicate, err := service.RecordPublication(jobContext, aiSession, plan.PublicationEvent{
		SessionID: aiSession.SessionID, QuestionID: "Stage42-Q1", QuestionIndex: 1,
		EntryID: firstEntry.EntryID, CoverageKeys: firstEntry.CoverageKeys,
		Confirmed: true, OccurredAt: read.CreatedAt.Add(time.Minute),
	})
	if err != nil || duplicate.Status != "unchanged" || duplicate.Plan.Revision != published.Plan.Revision {
		t.Fatalf("duplicate publication=%+v err=%v", duplicate, err)
	}
	evaluated, err := service.RecordEvaluation(jobContext, aiSession, plan.EvaluationEvent{
		EvaluationID: "Stage42-E1", QuestionID: "Stage42-Q1", Correctness: plan.CorrectnessIncorrect,
		Observations: []plan.CoverageObservation{{Key: firstEntry.CoverageKeys[0], Status: plan.CoverageSufficient}},
		OccurredAt:   read.CreatedAt.Add(2 * time.Minute),
	})
	if err != nil || evaluated.Status != "evaluated" || !evaluated.Changed {
		t.Fatalf("evaluation=%+v err=%v", evaluated, err)
	}
	if plan.PlanEntryCoverage(evaluated.Plan, firstEntry) != plan.CoverageSufficient {
		t.Fatal("incorrect answer did not preserve sufficient coverage")
	}
	failedEvaluation, err := service.RecordEvaluation(jobContext, aiSession, plan.EvaluationEvent{
		EvaluationID: "Stage42-E-failed", QuestionID: "Stage42-Q1", Failed: true,
		Correctness: plan.CorrectnessNotAssessed, OccurredAt: read.CreatedAt.Add(3 * time.Minute),
	})
	if err != nil || failedEvaluation.Status != "evaluation_failed" || failedEvaluation.Plan.Revision != evaluated.Plan.Revision {
		t.Fatalf("failed evaluation=%+v err=%v", failedEvaluation, err)
	}
	failedPublication, err := service.RecordPublication(jobContext, aiSession, plan.PublicationEvent{
		SessionID: aiSession.SessionID, QuestionID: "Stage42-Q-failed", QuestionIndex: 9,
		EntryID: firstEntry.EntryID, CoverageKeys: firstEntry.CoverageKeys, Confirmed: false,
		OccurredAt: read.CreatedAt.Add(4 * time.Minute),
	})
	if err != nil || failedPublication.Status != "not_published" || failedPublication.Plan.Revision != evaluated.Plan.Revision {
		t.Fatalf("failed publication=%+v err=%v", failedPublication, err)
	}
	routerRequest := strategy.Request{
		Input:      intervieweval.AssessmentInput{QuestionIndex: 2, Question: "随后如何设计？", Answer: "继续说明", Domain: "Go", Difficulty: "advanced", History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景？", Answer: "项目回答"}}},
		Assessment: feedback.ParallelAssessment{QuestionIndex: 2},
		Budget:     strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 2, RemainingQuestions: 2},
	}
	quality := intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}
	routerRequest.Assessment.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &quality}
	routerRequest.Assessment.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact}
	decision, err := strategy.Route(jobContext, routerRequest)
	if err != nil || decision.Strategy != strategy.NewTopic || decision.ReasonCode != strategy.FollowUpsExhausted {
		t.Fatalf("router decision=%+v err=%v", decision, err)
	}
	next, err := service.SelectNext(jobContext, evaluated.Plan, decision, routerRequest.Budget, firstEntry.EntryID)
	if err != nil || !next.Selected || next.Entry == nil || next.Entry.EntryID == firstEntry.EntryID || next.Target == nil || next.Target.CoverageKey == "" {
		t.Fatalf("coverage/NewTopic did not change selection=%+v err=%v", next, err)
	}
	reused, err := service.Ensure(jobContext, topics, nil, interviewplan.SessionConfig{
		Scope: aiSession, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, aiTargets)
	if err != nil || reused.Status != interviewplan.BuildReused || reused.Plan.Revision != evaluated.Plan.Revision {
		t.Fatalf("reuse=%+v err=%v", reused, err)
	}
	result := map[string]any{
		"ai_plan": ai.Plan, "go_plan": goPlan.Plan, "default_plan": defaultPlan.Plan, "initial_selection": selection,
		"next_selection": next, "published": published.Plan, "evaluated": evaluated.Plan,
		"reused_status": reused.Status,
		"metrics": map[string]any{
			"ai_plan_ms": float64(ai.PlanDuration.Microseconds()) / 1000, "ai_save_ms": float64(ai.SaveDuration.Microseconds()) / 1000,
			"ai_readback_ms": float64(ai.ReadDuration.Microseconds()) / 1000, "selection_ms": float64(selectionDuration.Microseconds()) / 1000,
			"chat_calls": ai.ChatCalls, "embedding_calls": ai.Embedding, "code_rag_calls": ai.CodeRAG,
		},
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	dir := t.TempDir()
	if configured := os.Getenv("STAGE42_FIX2_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "job-plans-and-coverage.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("AI entries=%d Go entries=%d default entries=%d initial=%s next=%s revision=%d plan_ms=%.3f save_ms=%.3f read_ms=%.3f select_ms=%.3f calls=%d/%d/%d", len(ai.Plan.Entries), len(goPlan.Plan.Entries), len(defaultPlan.Plan.Entries), topicNameByID(ai.Plan, firstEntry.TopicID), topicNameByID(evaluated.Plan, next.Entry.TopicID), evaluated.Plan.Revision, float64(ai.PlanDuration.Microseconds())/1000, float64(ai.SaveDuration.Microseconds())/1000, float64(ai.ReadDuration.Microseconds())/1000, float64(selectionDuration.Microseconds())/1000, ai.ChatCalls, ai.Embedding, ai.CodeRAG)
}

func planHasGrounding(value plan.TopicPlan, wanted plan.SourceIntent) bool {
	for _, entry := range value.Entries {
		if entry.SourceIntent == wanted {
			return true
		}
	}
	return false
}

func topicNameByID(value plan.TopicPlan, id string) string {
	if id == "" {
		return "general"
	}
	for _, entry := range value.Entries {
		if entry.TopicID == id {
			for _, target := range entry.Targets {
				return target.Name
			}
		}
	}
	return id
}
