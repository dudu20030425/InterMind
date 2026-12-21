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
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	interviewplan "ai-eino-interview-agent/internal/service/interviewplan"
	projecttopic "ai-eino-interview-agent/internal/service/projecttopic"
	questionplan "ai-eino-interview-agent/internal/service/questionplan"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage43TopicModel struct {
	calls  int
	prompt string
}

func (m *stage43TopicModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
		return nil, errors.New("unexpected stage4.3 fixture prompt")
	}
	m.prompt = messages[1].Content
	var input stage41PromptInput
	if err := json.Unmarshal([]byte(m.prompt), &input); err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, evidence := range input.Evidence {
		filePath := filepath.ToSlash(evidence.Path)
		for suffix, key := range map[string]string{
			"internal/service/coderag/snapshot.go":             "snapshot",
			"chatApp/agent_service/structured/runner.go":       "structured",
			"api/handler/interview/mianshi/engine.go":          "engine",
			"internal/service/interviewpersistence/service.go": "persistence",
			"README.md": "documentation",
		} {
			if refs[key] == "" && strings.HasSuffix(filePath, suffix) {
				refs[key] = evidence.RefID
			}
		}
	}
	topics := []map[string]any{}
	add := func(name, mechanism, tag, ref string, intents, depths []string, importance string) {
		if ref == "" {
			return
		}
		topics = append(topics, map[string]any{
			"name": name, "aliases": []string{}, "business_scenario": "基于指定版本工程源码的离线验收场景",
			"mechanisms":     []map[string]any{{"name": mechanism, "source_refs": []string{ref}}},
			"technical_tags": []string{tag}, "competencies": []string{"mechanism_application", "systems_engineering"},
			"question_intents": intents, "cognitive_depths": depths, "importance": importance,
		})
	}
	add("可信 Code RAG 快照机制", "READY 快照、原文完整性与证据身份校验", "Code RAG", refs["snapshot"], []string{"mechanism", "reliability_boundary"}, []string{"analyze", "evaluate"}, "high")
	add("有界结构化模型输出", "Eino 结构化执行与严格文本输出", "Agent", refs["structured"], []string{"mechanism"}, []string{"analyze"}, "normal")
	add("面试会话生命周期", "会话启动、回答与结束流程", "会话管理", refs["engine"], []string{"system_design"}, []string{"apply", "analyze"}, "normal")
	add("面试持久化服务", "会话加载、冻结重试与持久化边界", "持久化", refs["persistence"], []string{"mechanism", "reliability_boundary"}, []string{"analyze"}, "normal")
	add("项目说明中的能力描述", "README 描述的工程能力", "项目文档", refs["documentation"], []string{"mechanism"}, []string{"understand"}, "normal")
	encoded, err := json.Marshal(map[string]any{"topics": topics})
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(encoded), nil), nil
}

func (m *stage43TopicModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stage4.3 fixture stream")
}

func (m *stage43TopicModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type stage43Fixture struct {
	repo         *repo.MySQL
	projectScope p.Scope
	session      ip.Scope
	snapshot     rag.Snapshot
	topics       projecttopic.RunResult
	plan         interviewplan.BuildResult
	selection    plan.Selection
	hybrid       *rag.HybridRetriever
	retriever    *stage43CountingRetriever
	service      *questionplan.Service
	topicModel   *stage43TopicModel
}

type stage43CountingRetriever struct {
	inner qplanRetriever
	calls int
}

type qplanRetriever interface {
	RetrieveEvidence(context.Context, rag.Snapshot, d.CodeSearchRequest, rag.EvidenceOptions) (rag.EvidenceResult, error)
}

func (r *stage43CountingRetriever) RetrieveEvidence(ctx context.Context, snapshot rag.Snapshot, request d.CodeSearchRequest, options rag.EvidenceOptions) (rag.EvidenceResult, error) {
	r.calls++
	return r.inner.RetrieveEvidence(ctx, snapshot, request, options)
}

type stage43ScriptedRetriever struct {
	mode  string
	calls int
}

func (r *stage43ScriptedRetriever) RetrieveEvidence(_ context.Context, snapshot rag.Snapshot, request d.CodeSearchRequest, _ rag.EvidenceOptions) (rag.EvidenceResult, error) {
	r.calls++
	if r.mode == "error" {
		return rag.EvidenceResult{}, d.ErrExecution
	}
	status := d.Partial
	if r.mode == "no_match" {
		status = d.NoMatch
	}
	return rag.EvidenceResult{
		CodeEvidenceBundle: d.CodeEvidenceBundle{
			EvidencePayload: d.EvidencePayload{
				QueryID: request.QueryID, Purpose: request.Purpose, Objective: request.Objective, Snapshot: snapshot.Build(),
				Coverage: d.EvidenceCoverage{
					RequiredRoles: append([]d.EvidenceRole(nil), request.RequiredEvidence...),
					MissingRoles:  append([]d.EvidenceRole(nil), request.RequiredEvidence...),
					Gaps:          []string{"required_roles"},
				},
			},
			Status: status,
			Tokens: d.EvidenceTokens{State: d.TokensUnknown},
		},
	}, nil
}

func stage43Ready(t *testing.T) stage43Fixture {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range []string{
		"chatApp/agent_service/structured/runner.go",
		"internal/service/coderag/source.go",
		"internal/service/coderag/snapshot.go",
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
	r, projectScope, embedding, indexStore := stage41Ready(t, files)
	boundary, err := rag.NewFixtureBoundary(r, projectScope.OwnerID, rag.Registration{
		Target: indexStore.Target(), Embedding: embedding.Spec(),
		Database: "private_test", Collection: "private_code_stage43",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(jobContext, projectScope.ProjectID, projectScope.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	modelImpl := &stage43TopicModel{}
	profile := topic.DefaultProfile("fixture-stage43-topics")
	generator, err := projecttopic.NewGenerator(modelImpl, projecttopic.GeneratorConfig{Profile: profile, MaxMessageBytes: 96 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	topicService, err := projecttopic.NewService(r, generator, projecttopic.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	topics, err := topicService.Ensure(jobContext, snapshot, profile)
	if err != nil || topics.Status != topic.GenerationReady {
		t.Fatalf("topics=%+v err=%v", topics, err)
	}
	session := ip.Scope{UserID: projectScope.OwnerID, ReportID: 431, SessionID: "Stage43-AI"}
	if err := r.Stage42SeedSessionForTest(session); err != nil {
		t.Fatal(err)
	}
	planService, err := interviewplan.New(r, interviewplan.ServiceConfig{Now: func() time.Time {
		return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	}})
	if err != nil {
		t.Fatal(err)
	}
	built, err := planService.Ensure(jobContext, topics, nil, interviewplan.SessionConfig{
		Scope: session, ProjectID: projectScope.ProjectID, ProjectVersionID: projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, plan.CompetencyTargets{Targets: []plan.CompetencyTarget{
		{Name: "RAG", Priority: plan.PriorityHigh},
		{Name: "Agent", Priority: plan.PriorityHigh},
		{Name: "Go 并发", Priority: plan.PriorityNormal},
	}})
	if err != nil || built.Status != interviewplan.BuildReady {
		t.Fatalf("plan=%+v err=%v", built, err)
	}
	selection, err := planService.SelectInitial(jobContext, built.Plan, strategy.Budget{RemainingQuestions: 5})
	if err != nil || !selection.Selected || selection.Entry == nil || selection.Target == nil {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	hybrid, _ := stage35Hybrid(t, embedding, indexStore, boundary, snapshot)
	retriever := &stage43CountingRetriever{inner: hybrid}
	service, err := questionplan.New(r, retriever, questionplan.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return stage43Fixture{
		repo: r, projectScope: projectScope, session: session, snapshot: snapshot, topics: topics,
		plan: built, selection: selection, hybrid: hybrid,
		retriever: retriever, service: service, topicModel: modelImpl,
	}
}

func TestStage43RealQuestionPlanEvidenceChainAndFallbacks(t *testing.T) {
	fixture := stage43Ready(t)
	request := questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: fixture.selection, Budget: strategy.Budget{RemainingQuestions: 5}, Initial: true,
	}
	started := time.Now()
	initial, err := fixture.service.Run(jobContext, request)
	totalDuration := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Question.EntryID != fixture.selection.Entry.EntryID || initial.Question.CoverageKey != fixture.selection.Target.CoverageKey || initial.SearchRequest.Purpose != d.Question || fixture.retriever.calls != 1 || initial.ChatCalls != 0 {
		t.Fatalf("initial=%+v calls=%d", initial, fixture.retriever.calls)
	}
	if initial.Status != questionplan.StatusFound && initial.Status != questionplan.StatusPartial {
		t.Fatalf("real project status=%s reason=%s", initial.Status, initial.FallbackReason)
	}
	reference := []struct {
		Path     string
		Needles  []string
		Any      bool
		Matching []string
	}{{
		Path: "internal/service/coderag/snapshot.go", Needles: []string{"PrepareFixture", "ManifestHash", "recheck"},
	}}
	for _, evidence := range initial.View.Context.Evidence {
		for i := range reference {
			if evidence.Path != reference[i].Path {
				continue
			}
			reference[i].Any = true
			for _, needle := range reference[i].Needles {
				if strings.Contains(evidence.Source, needle) {
					reference[i].Matching = append(reference[i].Matching, needle)
				}
			}
		}
	}
	if !reference[0].Any || len(reference[0].Matching) == 0 {
		t.Fatalf("targeted evidence missed snapshot.go reference: %+v evidence=%+v", reference[0], initial.View.Context.Evidence)
	}
	for _, evidence := range initial.View.Context.Evidence {
		if evidence.EvidenceID == "" || evidence.RefID == "" || evidence.Source == "" || !evidence.SourceKind.Valid() || evidence.Path == "" {
			t.Fatalf("invalid model evidence=%+v", evidence)
		}
	}

	before := fixture.retriever.calls
	stop, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Budget:   strategy.Budget{RemainingQuestions: 2},
		Decision: strategy.Decision{Status: strategy.Stop, CanGenerate: false, Strategy: strategy.NewTopic},
	})
	if err != nil || stop.Status != questionplan.StatusSkipped || fixture.retriever.calls != before {
		t.Fatalf("stop=%+v err=%v calls=%d", stop, err, fixture.retriever.calls)
	}

	generalSession := ip.Scope{UserID: fixture.projectScope.OwnerID, ReportID: 432, SessionID: "Stage43-General"}
	if err := fixture.repo.Stage42SeedSessionForTest(generalSession); err != nil {
		t.Fatal(err)
	}
	planService, _ := interviewplan.New(fixture.repo, interviewplan.DefaultServiceConfig())
	generalPlan, err := planService.Ensure(jobContext, fixture.topics, nil, interviewplan.SessionConfig{
		Scope: generalSession, ProjectID: fixture.projectScope.ProjectID, ProjectVersionID: fixture.projectScope.VersionID,
		InterviewType: "专项面试", Difficulty: "advanced",
	}, plan.CompetencyTargets{Targets: []plan.CompetencyTarget{{Name: "Java", Priority: plan.PriorityHigh}}})
	if err != nil {
		t.Fatal(err)
	}
	generalSelection, err := planService.SelectInitial(jobContext, generalPlan.Plan, strategy.Budget{RemainingQuestions: 3})
	if err != nil {
		t.Fatal(err)
	}
	before = fixture.retriever.calls
	general, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: generalSession, PlanRevision: generalPlan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: generalSelection, Budget: strategy.Budget{RemainingQuestions: 3}, Initial: true,
	})
	if err != nil || general.Status != questionplan.StatusNotRequested || general.Question.SourceIntent != plan.General || fixture.retriever.calls != before {
		t.Fatalf("general=%+v err=%v calls=%d", general, err, fixture.retriever.calls)
	}

	before = fixture.retriever.calls
	_, err = fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision + 1, Snapshot: fixture.snapshot,
		Selection: fixture.selection, Budget: strategy.Budget{RemainingQuestions: 4}, Initial: true,
	})
	if !errors.Is(err, questionplan.ErrRevisionConflict) || fixture.retriever.calls != before {
		t.Fatalf("revision err=%v calls=%d", err, fixture.retriever.calls)
	}

	fallbacks := map[string]map[string]any{}
	for _, mode := range []string{"partial", "no_match", "error"} {
		scripted := &stage43ScriptedRetriever{mode: mode}
		service, err := questionplan.New(fixture.repo, scripted, questionplan.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		result, runErr := service.Run(jobContext, request)
		fallbacks[mode] = map[string]any{"status": result.Status, "reason": result.FallbackReason, "candidate": result.FallbackCandidate, "calls": scripted.calls, "error": errorText(runErr), "evidence_count": len(result.Retrieval.Evidence)}
		switch mode {
		case "partial":
			if runErr != nil || result.Status != questionplan.StatusPartial {
				t.Fatalf("partial=%+v err=%v", result, runErr)
			}
		case "no_match":
			if runErr != nil || result.Status != questionplan.StatusNoMatch {
				t.Fatalf("no_match=%+v err=%v", result, runErr)
			}
		case "error":
			if !errors.Is(runErr, d.ErrExecution) || result.Status != questionplan.StatusError || len(result.Retrieval.Evidence) != 0 {
				t.Fatalf("hard error=%+v err=%v", result, runErr)
			}
		}
	}

	observation := map[string]any{
		"kind":  "stage43_offline_fixture_engineering_chain_not_semantic_quality",
		"scope": fixture.projectScope, "plan_revision": fixture.plan.Plan.Revision,
		"selection": fixture.selection, "question": initial.Question, "search_request": initial.SearchRequest,
		"status": initial.Status, "fallback_reason": initial.FallbackReason, "coverage": initial.Retrieval.Coverage,
		"evidence": initial.View.Context.Evidence, "view_metrics": initial.View,
		"reference": reference, "general": general, "stop": stop, "fallbacks": fallbacks,
		"metrics": map[string]any{
			"total_ms":                  float64(totalDuration.Microseconds()) / 1000,
			"plan_read_ms":              float64(initial.PlanReadDuration.Microseconds()) / 1000,
			"question_plan_ms":          float64(initial.PlanDuration.Microseconds()) / 1000,
			"rag_ms":                    float64(initial.RAGDuration.Microseconds()) / 1000,
			"view_ms":                   float64(initial.ViewDuration.Microseconds()) / 1000,
			"chat_calls_stage43":        initial.ChatCalls,
			"code_rag_calls":            initial.CodeRAGCalls,
			"embedding_calls_initial":   initial.EmbeddingCalls,
			"topic_model_calls_fixture": fixture.topicModel.calls,
		},
	}
	data, err := json.MarshalIndent(observation, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if configured := os.Getenv("STAGE43_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "question-plan-e2e.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("status=%s evidence=%d source_bytes=%d payload_bytes=%d model_bytes=%d rag_ms=%.3f embedding_calls=%d chat_calls=%d", initial.Status, len(initial.View.Context.Evidence), initial.View.RetrievedSourceBytes, initial.View.FullPayloadBytes, initial.View.ModelContextBytes, float64(initial.RAGDuration.Microseconds())/1000, initial.EmbeddingCalls, initial.ChatCalls)
}

func TestStage43FixNewTopicProjectRetrieval(t *testing.T) {
	fixture := stage43Ready(t)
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
			History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景", Answer: "历史回答"}},
		},
		Assessment: feedback.ParallelAssessment{
			QuestionIndex: 2,
			Quality:       feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &quality},
			Fact:          feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact},
		},
		Budget: strategy.Budget{MaxFollowUps: 2, FollowUpsUsed: 2, RemainingQuestions: 3},
	}
	decision, err := strategy.Route(jobContext, routerRequest)
	if err != nil || decision.Strategy != strategy.NewTopic || decision.ReasonCode != strategy.FollowUpsExhausted {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	planService, err := interviewplan.New(fixture.repo, interviewplan.DefaultServiceConfig())
	if err != nil {
		t.Fatal(err)
	}
	selection, err := planService.SelectNext(jobContext, fixture.plan.Plan, decision, routerRequest.Budget, fixture.selection.Entry.EntryID, fixture.selection.Target.CoverageKey)
	if err != nil || !selection.Selected || selection.Entry == nil || selection.Target == nil || selection.Entry.EntryID == fixture.selection.Entry.EntryID || selection.Entry.SourceIntent != plan.ProjectGrounded {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	before := fixture.retriever.calls
	result, err := fixture.service.Run(jobContext, questionplan.Request{
		Scope: fixture.session, PlanRevision: fixture.plan.Plan.Revision, Snapshot: fixture.snapshot,
		Selection: selection, Decision: decision, Budget: routerRequest.Budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.retriever.calls != before+1 || result.CodeRAGCalls != 1 || result.ChatCalls != 0 || result.EmbeddingCalls != 1 ||
		result.Question.Strategy != strategy.NewTopic || result.Question.EntryID != selection.Entry.EntryID ||
		result.Question.CoverageKey != selection.Target.CoverageKey || result.SearchRequest.Purpose != d.Question ||
		!strings.Contains(result.SearchRequest.SemanticQuery, selection.Target.Mechanism) ||
		(result.Status != questionplan.StatusFound && result.Status != questionplan.StatusPartial) {
		t.Fatalf("newtopic=%+v calls=%d err=%v", result, fixture.retriever.calls, err)
	}
	observation := map[string]any{
		"kind": "stage43_fix_newtopic_project_retrieval", "router_decision": decision, "selection": selection,
		"question": result.Question, "search_request": result.SearchRequest, "status": result.Status,
		"fallback_reason": result.FallbackReason, "fallback_candidate": result.FallbackCandidate,
		"coverage": result.Retrieval.Coverage, "evidence": result.View.Context.Evidence,
		"targets": result.View.Context.Targets, "gaps": result.View.Context.Gaps,
		"view_metrics": result.View,
		"metrics": map[string]any{
			"code_rag_calls": result.CodeRAGCalls, "embedding_calls": result.EmbeddingCalls,
			"chat_calls_stage43": result.ChatCalls,
			"rag_ms":             float64(result.RAGDuration.Microseconds()) / 1000,
		},
	}
	data, err := json.MarshalIndent(observation, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if configured := os.Getenv("STAGE43_FIX_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "newtopic-project-e2e.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("newtopic status=%s evidence=%d source_bytes=%d model_bytes=%d rag_calls=%d embedding_calls=%d chat_calls=%d", result.Status, len(result.View.Context.Evidence), result.View.RetrievedSourceBytes, result.View.ModelContextBytes, result.CodeRAGCalls, result.EmbeddingCalls, result.ChatCalls)
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
