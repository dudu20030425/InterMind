package project_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type optimization03JDModel struct {
	topics     *stage43TopicModel
	jdCalls    int
	topicCalls int
}

func (m *optimization03JDModel) Generate(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.Message, error) {
	if len(messages) == 2 && strings.Contains(messages[0].Content, "岗位 JD 结构解析器") {
		m.jdCalls++
		return schema.AssistantMessage(`{"targets":[
			{"name":"Kubernetes","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"Terraform","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"AWS","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"Linux 内核调优","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"eBPF","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"Envoy","priority":"high","kind":"technical","competencies":["systems_engineering"]},
			{"name":"PostgreSQL","priority":"high","kind":"technical","competencies":["mechanism_application"]},
			{"name":"分布式追踪","priority":"high","kind":"technical","competencies":["systems_engineering"]}
		]}`, nil), nil
	}
	m.topicCalls++
	return m.topics.Generate(ctx, messages, options...)
}

func (m *optimization03JDModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (m *optimization03JDModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type optimization03QuestionModel struct {
	calls int
}

func (m *optimization03QuestionModel) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	var payload struct {
		SourceIntent         string `json:"source_intent"`
		ModelEvidenceContext struct {
			Evidence []struct {
				RefID string `json:"ref_id"`
			} `json:"evidence"`
		} `json:"model_evidence_context"`
	}
	if start := strings.Index(messages[1].Content, "\n{"); start >= 0 {
		_ = json.Unmarshal([]byte(messages[1].Content[start+1:]), &payload)
	}
	kind, refs, text := "reasoning", []string{}, "请说明 Kubernetes 的核心机制和生产使用边界。"
	if payload.SourceIntent != string(interviewplanDomain.General) && len(payload.ModelEvidenceContext.Evidence) > 0 {
		kind = "project_fact"
		refs = []string{payload.ModelEvidenceContext.Evidence[0].RefID}
		text = "请结合项目源码说明已有工程机制如何保证可靠性。"
	}
	if m.calls > 1 {
		text = "如果切换到另一项岗位要求，你会如何验证方案边界并避免虚构项目经历？"
	}
	output, err := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": "说明技术边界、取舍与可验证方式", "kind": kind, "importance": "required",
			"evidence_refs": refs, "evaluation_criteria": "回答包含清晰机制和可验证边界",
			"acceptable_alternatives": []string{},
		}},
		"question_text": text,
	})
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(output), nil), nil
}

func (m *optimization03QuestionModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected stream")
}

func (m *optimization03QuestionModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestOptimization03GeneralJDQuestionPublishesAndContinues(t *testing.T) {
	fixture := stage43Ready(t)
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(fixture.session.UserID), fixture.session.ReportID+40000, 0, false, "",
		"专项面试", "Python", "advanced",
	)
	scope := iprepo.OwnerKey{UserID: uint64(session.UserID), ReportID: session.RecordID, SessionID: session.SessionID}
	if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
		t.Fatal(err)
	}
	if err := fixture.repo.Stage55DeleteSessionForTest(scope); err != nil {
		t.Fatal(err)
	}
	fixture.repo.Stage55EnsureInterviewCountersForTest()
	sessionRepository, err := iprepo.New(fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	build := fixture.snapshot.Build()
	binding := &fv.TrustedProjectBinding{
		OwnerID: build.Scope.OwnerID, ProjectID: build.Scope.ProjectID, VersionID: build.Scope.VersionID,
		SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash),
		Fixture: true,
	}
	if _, err := sessionRepository.CreateOwnedForReport(context.Background(), scope, iprepo.CreateCommand{
		CommandID: "engine:create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
	}); err != nil {
		t.Fatal(err)
	}

	topicModel := &optimization03JDModel{topics: fixture.topicModel}
	questionModel := &optimization03QuestionModel{}
	ctx, cancel := context.WithCancel(context.Background())
	questions := make(chan map[string]interface{}, 1)
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        topicModel,
		QuestionModel:     questionModel,
		AtomicModel:       &stage63BNoCallModel{},
		SemanticModel:     &stage63BNoCallModel{},
		AssociationModel:  &stage63BNoCallModel{},
		QualityModel:      &stage55FixQualityModel{},
		Transport:         &stage63BTransport{question: questions, cancel: cancel},
	})
	if err != nil {
		t.Fatal(err)
	}
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID, SessionID: session.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced",
		JobDescription: "负责 Kubernetes 平台与 Terraform 基础设施自动化。",
		Binding:        binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	options.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		t.Fatal("fixed project binding was not accepted")
	}
	var output bytes.Buffer
	mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, options).RunInterviewLoop(ctx, session)

	select {
	case <-session.LoopDone:
	case <-time.After(15 * time.Second):
		t.Fatal("general JD interview loop did not terminate")
	}
	var payload map[string]interface{}
	select {
	case payload = <-questions:
	case <-time.After(time.Second):
		_, _, _, loopErr := session.Snapshot()
		t.Fatalf("general question was not published: loop=%v output=%s", loopErr, output.String())
	}
	data, _ := payload["data"].(map[string]interface{})
	if payload["type"] != "question" || data == nil || strings.TrimSpace(data["question_text"].(string)) == "" {
		t.Fatalf("published question payload=%+v", payload)
	}
	basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil {
		t.Fatal(err)
	}
	if basis.SourceIntent != interviewplanDomain.General || basis.QuestionPlan.TopicID != "" ||
		len(basis.EvidenceRefs) != 0 || basis.Publication == nil ||
		basis.QuestionText != data["question_text"].(string) {
		t.Fatalf("general basis/publication=%+v", basis)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil || loaded.State.Published != 1 ||
		loaded.State.CurrentTopic != basis.QuestionPlan.EntryID ||
		loaded.State.CurrentTopic == basis.QuestionPlan.TopicID {
		t.Fatalf("Opt1 state=%+v basis=%+v err=%v", loaded.State, basis, err)
	}

	next, err := options.Hybrid.QuestionGeneratorV2.GenerateVerified(
		context.Background(),
		strategy.Request{
			Input: ie.AssessmentInput{
				QuestionIndex: 1, Question: basis.QuestionText,
				Answer: "我会说明 Kubernetes 的调度与隔离机制，并严格区分通用知识与项目经历。",
				Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{},
			},
			Budget: strategy.Budget{RemainingQuestions: 19},
		},
		strategy.Decision{Status: strategy.Generate, Strategy: strategy.NewTopic, CanGenerate: true},
		nil,
		nil,
	)
	if err != nil || strings.TrimSpace(next.QuestionText) == "" || questionModel.calls < 2 {
		t.Fatalf("subsequent general flow=%+v calls=%d err=%v", next, questionModel.calls, err)
	}
	nextBasis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 2)
	if err != nil || nextBasis.QuestionText != next.QuestionText || nextBasis.Publication != nil {
		t.Fatalf("subsequent draft=%+v err=%v", nextBasis, err)
	}
	if nextBasis.SourceIntent != interviewplanDomain.General || nextBasis.QuestionPlan.TopicID != "" ||
		len(nextBasis.EvidenceRefs) != 0 {
		t.Fatalf("subsequent general basis=%+v", nextBasis)
	}
	if topicModel.jdCalls != 1 {
		t.Fatalf("JD model calls=%d, want one session-scoped parse", topicModel.jdCalls)
	}
}
