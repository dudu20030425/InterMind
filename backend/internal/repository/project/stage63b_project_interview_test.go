package project_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	interviewplanDomain "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	interviews "ai-eino-interview-agent/internal/service/interviews"
	upload "ai-eino-interview-agent/internal/service/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type stage63BRecords struct{ interviews.InterviewManager }

func (*stage63BRecords) UpdateInterviewRecord(context.Context, *interviewsapi.InterviewRecordDTO) error {
	return nil
}

type stage63BNoCallModel struct{}

func (*stage63BNoCallModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("model is outside this Stage6.3B initial-question test")
}

func (*stage63BNoCallModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("model is outside this Stage6.3B initial-question test")
}

func (*stage63BNoCallModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return &stage63BNoCallModel{}, nil
}

type stage63BTransport struct {
	question chan map[string]interface{}
	cancel   context.CancelFunc
}

func (t *stage63BTransport) SendQuestion(
	_ context.Context,
	payload map[string]interface{},
) (mianshi.DeliveryEvidence, error) {
	select {
	case t.question <- payload:
	default:
	}
	t.cancel()
	return mianshi.DeliveryEvidence{
		Status: iprepo.Written, Reference: "stage63b-fixture-server-write",
	}, nil
}

type stage63BNoEvidenceModel struct{ calls int }

func (m *stage63BNoEvidenceModel) Generate(
	_ context.Context,
	_ []*schema.Message,
	_ ...model.Option,
) (*schema.Message, error) {
	m.calls++
	return schema.AssistantMessage(`{
		"assessment_points":[{
			"description":"说明缺少可信源码证据时如何保持边界，不把推测表述为项目事实",
			"kind":"reasoning",
			"importance":"required",
			"evidence_refs":[],
			"evaluation_criteria":"明确承认证据不足并提出可验证的补充方式",
			"acceptable_alternatives":[]
		}],
		"question_text":"当前固定版本没有检索到足以支持项目事实考察的源码证据。你会如何验证边界并选择下一步？"
	}`, nil), nil
}

func stage63BCreateV2AndActivate(t *testing.T, fixture stage43Fixture) p.Scope {
	t.Helper()
	archive := stage61bZIP(t, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc main() { println(\"v2\") }\n"),
		"README.md":   []byte("# V2 source snapshot\n"),
	})
	key := "stage63b-v2"
	service, err := upload.New(fixture.repo, upload.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.SubmitZIP(
		context.Background(),
		p.SubmitRequest{
			OwnerID:    fixture.projectScope.OwnerID,
			ProjectID:  fixture.projectScope.ProjectID,
			RequestKey: &key,
		},
		bytes.NewReader(archive),
		int64(len(archive)),
	)
	if err != nil {
		t.Fatal(err)
	}
	runParseWorker(t, fixture.repo)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage41")
	if _, err := newIndexWorker(t, fixture.repo, embedding, store).RunOnce(jobContext); err != nil {
		t.Fatal(err)
	}
	scope := p.Scope{
		OwnerID:   fixture.projectScope.OwnerID,
		ProjectID: result.ProjectID,
		VersionID: result.VersionID,
	}
	project, err := fixture.repo.GetProject(jobContext, scope.OwnerID, scope.ProjectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != scope.VersionID {
		t.Fatalf("V2 did not become active: project=%+v err=%v", project, err)
	}
	return scope
}

func TestStage63BRealEntryPublishesFixedVersionQuestionBasis(t *testing.T) {
	fixture := stage43Ready(t)
	v2 := stage63BCreateV2AndActivate(t, fixture)
	if v2.VersionID == fixture.projectScope.VersionID {
		t.Fatal("V2 identity did not change")
	}

	if err := fixture.repo.Stage55DeleteSessionForTest(fixture.session); err != nil {
		t.Fatal(err)
	}
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(fixture.session.UserID), fixture.session.ReportID+10000, 0, false, "",
		"专项面试", "Python", "advanced",
	)
	scope := iprepo.OwnerKey{
		UserID: uint64(session.UserID), ReportID: session.RecordID, SessionID: session.SessionID,
	}
	if err := fixture.repo.Stage55EnsureInterviewRecordForTest(scope); err != nil {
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
	if _, err := sessionRepository.CreateOwnedForReport(
		context.Background(), scope,
		iprepo.CreateCommand{
			CommandID: "engine:create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
		},
	); err != nil {
		t.Fatal(err)
	}

	questionModel := &stage45QuestionModel{}
	ctx, cancel := context.WithCancel(context.Background())
	encodedQuestion := make(chan map[string]interface{}, 1)
	transport := &stage63BTransport{question: encodedQuestion, cancel: cancel}
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        fixture.topicModel,
		QuestionModel:     questionModel,
		AtomicModel:       &stage63BNoCallModel{},
		SemanticModel:     &stage63BNoCallModel{},
		AssociationModel:  &stage63BNoCallModel{},
		QualityModel:      &stage55FixQualityModel{},
		Transport:         transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	wrongBinding := *binding
	wrongBinding.VersionID++
	if _, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID, SessionID: session.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: &wrongBinding,
	}); err == nil {
		t.Fatal("cross-version project execution scope was accepted")
	}
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID: session.UserID, ReportID: session.RecordID,
		SessionID: session.SessionID, Type: "专项面试", Domain: "Python",
		Difficulty: "advanced", Binding: binding,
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
	engine := mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, options)
	engine.RunInterviewLoop(ctx, session)

	select {
	case <-session.LoopDone:
	case <-time.After(15 * time.Second):
		t.Fatal("project interview loop did not terminate")
	}
	var data map[string]interface{}
	select {
	case payload := <-encodedQuestion:
		data, _ = payload["data"].(map[string]interface{})
		if payload["type"] != "question" || strings.TrimSpace(data["question_text"].(string)) == "" {
			t.Fatalf("published question payload=%+v", payload)
		}
	case <-time.After(time.Second):
		_, _, _, loopErr := session.Snapshot()
		t.Fatalf("no project question reached the transport: loop=%v output=%s", loopErr, output.String())
	}

	basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil {
		t.Fatal(err)
	}
	if basis.ProjectID != fixture.projectScope.ProjectID ||
		basis.ProjectVersionID != fixture.projectScope.VersionID ||
		basis.ProjectVersionID == v2.VersionID ||
		string(basis.SnapshotBuildID) != binding.SnapshotBuildID ||
		basis.SourceIntent != interviewplanDomain.ProjectGrounded ||
		len(basis.EvidenceRefs) == 0 ||
		basis.Publication == nil ||
		basis.QuestionText != data["question_text"].(string) {
		t.Fatalf("fixed V1 basis/publication=%+v v2=%+v", basis, v2)
	}
	loadedState, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil || loadedState.State.CurrentTopic != basis.QuestionPlan.TopicID {
		t.Fatalf("initial Opt1 topic=%q basis topic=%q err=%v",
			loadedState.State.CurrentTopic, basis.QuestionPlan.TopicID, err)
	}
	if questionModel.calls == 0 {
		t.Fatal("Stage4.4 question model was not called")
	}

	next, err := options.Hybrid.QuestionGeneratorV2.GenerateVerified(
		context.Background(),
		strategy.Request{
			Input: ie.AssessmentInput{
				QuestionIndex: 1, Question: basis.QuestionText,
				Answer: "V1 的源码快照通过固定版本和 ManifestHash 校验。",
				Domain: "Python", Difficulty: "advanced",
				History: []ie.DialogueTurn{},
			},
			Budget: strategy.Budget{RemainingQuestions: 19},
		},
		strategy.Decision{
			Status: strategy.Generate, Strategy: strategy.NewTopic, CanGenerate: true,
		},
		nil,
		nil,
	)
	if err != nil || strings.TrimSpace(next.QuestionText) == "" {
		t.Fatalf("Stage4.3/4.4 follow-up generation: %+v err=%v", next, err)
	}
	nextBasis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 2)
	if err != nil || nextBasis.ProjectVersionID != fixture.projectScope.VersionID ||
		nextBasis.Publication != nil || nextBasis.QuestionText != next.QuestionText {
		t.Fatalf("follow-up fixed-version draft=%+v err=%v", nextBasis, err)
	}
}

func TestStage63BPublicationFailureDoesNotBindBasis(t *testing.T) {
	fixture := stage43Ready(t)
	scope := iprepo.OwnerKey{
		UserID: fixture.session.UserID, ReportID: fixture.session.ReportID + 20000,
		SessionID: "stage63b-publication-failure",
	}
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
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        &stage43TopicModel{},
		QuestionModel:     &stage45QuestionModel{},
		AtomicModel:       &stage63BNoCallModel{},
		SemanticModel:     &stage63BNoCallModel{},
		AssociationModel:  &stage63BNoCallModel{},
		QualityModel:      &stage55FixQualityModel{},
		Transport:         &stage63BTransport{cancel: func() {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	options, err := factory.BuildProjectInterview(context.Background(), mianshi.ProjectOptimizationRequest{
		UserID: uint(scope.UserID), ReportID: scope.ReportID,
		SessionID: scope.SessionID, Type: "专项面试", Domain: "Python",
		Difficulty: "advanced", Binding: binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionRepository.CreateOwnedForReport(
		context.Background(), scope,
		iprepo.CreateCommand{
			CommandID: "engine:create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
		},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := options.GenerateInitial(context.Background(), "ignored"); err != nil {
		t.Fatal(err)
	}
	basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil || basis.Publication != nil {
		t.Fatalf("initial basis before publication=%+v err=%v", basis, err)
	}
	if err := options.Hybrid.PublishQuestionBasis(
		context.Background(), scope, 1, "missing-publication",
	); err == nil {
		t.Fatal("publication failure was reported as success")
	}
	basis, err = fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil || basis.Publication != nil {
		t.Fatalf("failed publication bound a basis=%+v err=%v", basis, err)
	}
}

func TestStage63BNoEvidenceUsesStage4NeutralContract(t *testing.T) {
	fixture := stage43Ready(t)
	scope := iprepo.OwnerKey{
		UserID: fixture.session.UserID, ReportID: fixture.session.ReportID + 30000,
		SessionID: "stage63b-no-evidence",
	}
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
	if _, err := sessionRepository.CreateOwnedForReport(
		context.Background(), scope,
		iprepo.CreateCommand{
			CommandID: "engine:create", TotalLimit: 20, FollowUpLimit: 2, Project: binding,
		},
	); err != nil {
		t.Fatal(err)
	}
	questionModel := &stage63BNoEvidenceModel{}
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: sessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		QuestionRetriever: &stage43ScriptedRetriever{mode: "no_match"},
		TopicModel:        &stage43TopicModel{},
		QuestionModel:     questionModel,
		AtomicModel:       &stage63BNoCallModel{},
		SemanticModel:     &stage63BNoCallModel{},
		AssociationModel:  &stage63BNoCallModel{},
		QualityModel:      &stage55FixQualityModel{},
		Transport:         &stage63BTransport{cancel: func() {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	options, err := factory.BuildProjectInterview(context.Background(), mianshi.ProjectOptimizationRequest{
		UserID: uint(scope.UserID), ReportID: scope.ReportID, SessionID: scope.SessionID,
		Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: binding,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := options.GenerateInitial(context.Background(), "ignored"); err != nil {
		t.Fatal(err)
	}
	basis, err := fixture.repo.GetQuestionBasis(context.Background(), scope, 1)
	if err != nil || basis.SourceStatus != interviewplanDomain.EvidenceNoMatch ||
		basis.SourceMode != interviewplanDomain.NeutralNoMatch ||
		len(basis.EvidenceRefs) != 0 || questionModel.calls != 1 {
		t.Fatalf("neutral no-match basis=%+v calls=%d err=%v", basis, questionModel.calls, err)
	}
}
