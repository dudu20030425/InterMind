package project_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	interviewsapi "ai-eino-interview-agent/api/model/interviews"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	dbmodel "ai-eino-interview-agent/internal/model"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviews "ai-eino-interview-agent/internal/service/interviews"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type budgetRecords struct {
	interviews.InterviewManager
	calls  atomic.Int32
	status atomic.Value
}

func (r *budgetRecords) UpdateInterviewRecord(_ context.Context, v *interviewsapi.InterviewRecordDTO) error {
	r.calls.Add(1)
	if v != nil {
		r.status.Store(v.Status)
	}
	return nil
}

type budgetDelayFactV2 struct {
	inner svc.FactV2Verifier
	delay time.Duration
}

func (v *budgetDelayFactV2) VerifyV2(
	ctx context.Context,
	in ie.AssessmentInput,
	ref fv.InputRef,
	topic fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	timer := time.NewTimer(v.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return svc.FactV2Outcome{}, ctx.Err()
	case <-timer.C:
	}
	return v.inner.VerifyV2(ctx, in, ref, topic)
}

type budgetFailFactV2 struct{}

func (*budgetFailFactV2) VerifyV2(
	context.Context,
	ie.AssessmentInput,
	fv.InputRef,
	fv.TrustedTopicContext,
) (svc.FactV2Outcome, error) {
	return svc.FactV2Outcome{}, errors.New("synthetic fact assessment failure")
}

type budgetCommitFailRepository struct {
	iprepo.HybridRepository
	attempts atomic.Int32
}

func (r *budgetCommitFailRepository) CommitHybridEvaluation(
	ctx context.Context,
	owner iprepo.OwnerKey,
	meta iprepo.CommandMeta,
	command iprepo.HybridEvaluationCommand,
) (iprepo.CommitReceipt, error) {
	if r.attempts.Add(1) == 1 {
		return iprepo.CommitReceipt{}, &iprepo.StageError{
			Stage: "transaction",
			Code:  "validation_rejected",
			Err:   iprepo.ErrInvalid,
		}
	}
	return r.HybridRepository.CommitHybridEvaluation(ctx, owner, meta, command)
}

type budgetJointTopicModel struct {
	stage43TopicModel
	jd int
}

func (m *budgetJointTopicModel) Generate(
	ctx context.Context,
	messages []*schema.Message,
	options ...model.Option,
) (*schema.Message, error) {
	if len(messages) == 2 && strings.Contains(messages[0].Content, "岗位 JD 结构化解析器") {
		m.jd++
		return schema.AssistantMessage(
			`{"targets":[{"name":"Code RAG","priority":"high","kind":"technical","competencies":["mechanism_application","systems_engineering"]}]}`,
			nil,
		), nil
	}
	return m.stage43TopicModel.Generate(ctx, messages, options...)
}

type budgetTopicContext struct {
	inner         func(context.Context, iprepo.LoadedSession, ie.AssessmentInput) (fv.TrustedTopicContext, error)
	fail          bool
	failImmediate bool
	calls         atomic.Int32
}

func (t *budgetTopicContext) Topic(
	ctx context.Context,
	loaded iprepo.LoadedSession,
	in ie.AssessmentInput,
) (fv.TrustedTopicContext, error) {
	t.calls.Add(1)
	if t.failImmediate {
		return fv.TrustedTopicContext{}, errors.New("synthetic topic construction failure")
	}
	if t.fail {
		<-ctx.Done()
		return fv.TrustedTopicContext{}, ctx.Err()
	}
	return t.inner(ctx, loaded, in)
}

type budgetQuestionGeneratorV2 struct {
	inner        svc.QuestionGeneratorV2
	minRemaining time.Duration
	failWait     bool
	calls        atomic.Int32
	remainingMS  atomic.Int64
}

func (g *budgetQuestionGeneratorV2) GenerateVerified(
	ctx context.Context,
	request strategy.Request,
	decision strategy.Decision,
	focus *fv.VerificationContext,
	eligible []int,
) (interviewnext.Question, error) {
	g.calls.Add(1)
	if g.failWait {
		<-ctx.Done()
		return interviewnext.Question{}, ctx.Err()
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return interviewnext.Question{}, errors.New("generation context has no deadline")
	}
	remaining := time.Until(deadline)
	g.remainingMS.Store(remaining.Milliseconds())
	if remaining < g.minRemaining {
		return interviewnext.Question{}, errors.New("generation inherited exhausted evaluation budget")
	}
	return g.inner.GenerateVerified(ctx, request, decision, focus, eligible)
}

type budgetHarness struct {
	fixture   stage43Fixture
	binding   *fv.TrustedProjectBinding
	session   *mianshi.InterviewSession
	sm        *mianshi.SessionManager
	engine    *mianshi.InterviewEngine
	records   *budgetRecords
	ctx       context.Context
	cancel    context.CancelFunc
	questions chan map[string]interface{}
	output    bytes.Buffer
	generator *budgetQuestionGeneratorV2
	topic     *budgetTopicContext
}

type budgetConfig struct {
	evaluationTimeout      time.Duration
	generationTimeout      time.Duration
	modelTimeout           time.Duration
	factDelay              time.Duration
	minGenerationRemaining time.Duration
	failGeneration         bool
	failTopic              bool
	failTopicImmediate     bool
	generalFirst           bool
	factMode               string
	failFact               bool
	failFirstHybridCommit  bool
}

func newBudgetHarness(t *testing.T, cfg budgetConfig) *budgetHarness {
	t.Helper()
	fixture := stage43Ready(t)
	build := fixture.snapshot.Build()
	binding := &fv.TrustedProjectBinding{
		OwnerID:              build.Scope.OwnerID,
		ProjectID:            build.Scope.ProjectID,
		VersionID:            build.Scope.VersionID,
		SnapshotBuildID:      string(build.BuildID),
		SnapshotManifestHash: string(build.ManifestHash),
		Fixture:              true,
	}
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(
		uint(binding.OwnerID),
		fixture.session.ReportID+50000,
		0,
		false,
		"",
		"综合面试",
		"校招简历面试",
		"中等",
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
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := sessionRepository.CreateOwnedForReport(
		ctx,
		scope,
		iprepo.CreateCommand{CommandID: "engine:create", TotalLimit: 2, FollowUpLimit: 2, Project: binding},
	); err != nil {
		cancel()
		t.Fatal(err)
	}
	questions := make(chan map[string]interface{}, 4)
	transport := &stage63CTransport{questions: questions}
	var topicModel model.ToolCallingChatModel = &budgetJointTopicModel{}
	if cfg.generalFirst {
		topicModel = &optimization03JDModel{topics: fixture.topicModel}
	}
	var atomicModel model.ToolCallingChatModel = &syntheticJointFactModel{}
	if cfg.factMode != "" {
		atomicModel = &stage63CAtomicModel{mode: cfg.factMode}
	}
	var factorySessionRepository iprepo.HybridRepository = sessionRepository
	if cfg.failFirstHybridCommit {
		factorySessionRepository = &budgetCommitFailRepository{HybridRepository: sessionRepository}
	}
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: fixture.repo,
		SessionRepository: factorySessionRepository,
		Snapshot:          fixture.snapshot,
		Hybrid:            fixture.hybrid,
		TopicModel:        topicModel,
		QuestionModel:     &optimization03QuestionModel{},
		AtomicModel:       atomicModel,
		SemanticModel:     &stage63CSemanticModel{},
		AssociationModel:  &stage55PrivateAssociationModel{relation: "corrected"},
		QualityModel:      &stage55FixQualityModel{},
		TotalQuestions:    2,
		Transport:         transport,
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	options, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{
		UserID:         session.UserID,
		ReportID:       session.RecordID,
		SessionID:      session.SessionID,
		Type:           "综合面试",
		Domain:         "校招简历面试",
		Difficulty:     "中等",
		Binding:        binding,
		JobDescription: "负责 Code RAG、快照版本校验与可靠性边界。",
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	options.Hybrid.EvaluationTimeout = cfg.evaluationTimeout
	options.Hybrid.GenerationTimeout = cfg.generationTimeout
	options.ModelTimeout = cfg.modelTimeout
	options.TerminalTimeout = 2 * time.Second
	options.Hybrid.FactV2 = &budgetDelayFactV2{inner: options.Hybrid.FactV2, delay: cfg.factDelay}
	if cfg.failFact {
		options.Hybrid.FactV2 = &budgetFailFactV2{}
	}
	generator := &budgetQuestionGeneratorV2{
		inner:        options.Hybrid.QuestionGeneratorV2,
		minRemaining: cfg.minGenerationRemaining,
		failWait:     cfg.failGeneration,
	}
	options.Hybrid.QuestionGeneratorV2 = generator
	topic := &budgetTopicContext{
		inner: options.Hybrid.Topic,
		fail:  cfg.failTopic, failImmediate: cfg.failTopicImmediate,
	}
	options.Hybrid.Topic = topic.Topic
	options.SaveDialogue = func(_ context.Context, dialogue *dbmodel.InterviewDialogue) error {
		if dialogue == nil || dialogue.QuestionIndex == nil {
			return errors.New("dialogue identity missing")
		}
		return fixture.repo.Stage55SeedDialogueForTest(
			scope, *dialogue.QuestionIndex, dialogue.Question, dialogue.Answer,
		)
	}
	options.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		cancel()
		t.Fatal("project binding rejected")
	}
	h := &budgetHarness{
		fixture: fixture, binding: binding, session: session, sm: sm,
		records: &budgetRecords{}, ctx: ctx, cancel: cancel,
		questions: questions, generator: generator, topic: topic,
	}
	h.engine = mianshi.NewInterviewEngineWithOptimization(sm, h.records, &h.output, options)
	return h
}

func (h *budgetHarness) submitWhenReady(t *testing.T, index int32, answer string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		err := h.sm.SubmitAnswer(h.session.SessionID, index, answer)
		if err == nil {
			return
		}
		if !errors.Is(err, mianshi.ErrAnswerNotReady) {
			t.Fatal(err)
		}
		select {
		case <-h.session.LoopDone:
			_, _, _, loopErr := h.session.Snapshot()
			t.Fatalf("session ended before answer %d: %v", index, loopErr)
		case <-deadline.C:
			t.Fatalf("timed out submitting answer %d", index)
		case <-time.After(time.Millisecond):
		}
	}
}

func (h *budgetHarness) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-h.session.LoopDone:
	case <-time.After(8 * time.Second):
		_, _, _, err := h.session.Snapshot()
		t.Fatalf("interview did not close: %v", err)
	}
}

func (h *budgetHarness) waitGenerationStarted(t *testing.T) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for h.generator.calls.Load() == 0 {
		select {
		case <-h.session.LoopDone:
			_, _, _, err := h.session.Snapshot()
			t.Fatalf("session ended before generation started: %v", err)
		case <-deadline.C:
			t.Fatal("generation did not start")
		case <-time.After(time.Millisecond):
		}
	}
}

func (h *budgetHarness) waitBasisPublished(
	t *testing.T,
	scope iprepo.OwnerKey,
	index int32,
) plan.QuestionBasis {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		basis, err := h.fixture.repo.GetQuestionBasis(context.Background(), scope, index)
		if err == nil && basis.Publication != nil {
			return basis
		}
		lastErr = err
		select {
		case <-h.session.LoopDone:
			_, _, _, loopErr := h.session.Snapshot()
			t.Fatalf("question %d basis was not published before loop ended: %v", index, loopErr)
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Fatalf("question %d basis was not published: %v", index, lastErr)
	return plan.QuestionBasis{}
}

func TestCampusGeneralFirstAnswerPublishesGeneralSecondQuestion(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout: 2 * time.Second,
		generationTimeout: 3 * time.Second,
		modelTimeout:      6 * time.Second,
		generalFirst:      true,
		failFact:          true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		_, _, _, loopErr := h.session.Snapshot()
		t.Fatalf("general first question was not published: %v", loopErr)
	}
	h.submitWhenReady(t, 1, "我会说明 Kubernetes 的调度与隔离机制，并严格区分通用知识与项目经历。")
	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	first := h.waitBasisPublished(t, scope, 1)
	if first.SourceIntent != plan.General || first.Publication == nil ||
		len(first.EvidenceRefs) != 0 || first.ProjectVersionID != h.binding.VersionID {
		t.Fatalf("first General basis intent=%s publication=%t evidence=%d version=%d err=%v",
			first.SourceIntent, first.Publication != nil, len(first.EvidenceRefs), first.ProjectVersionID, nil)
	}
	if stage63CWaitQuestion(t, h.questions, 2, h.session, &h.output) == nil {
		status, count, _, loopErr := h.session.Snapshot()
		t.Fatalf("second General question was not published: status=%s count=%d err=%v", status, count, loopErr)
	}
	second := h.waitBasisPublished(t, scope, 2)
	if second.SourceIntent != plan.General ||
		second.SourceStatus != plan.EvidenceNotRequested || len(second.EvidenceRefs) != 0 ||
		second.Strategy != strategy.NewTopic ||
		second.QuestionPlan.DecisionReasonCode != strategy.NoPriorityIssue ||
		second.ProjectVersionID != h.binding.VersionID {
		t.Fatalf("second General basis intent=%s source_status=%s evidence=%d strategy=%s publication=%t",
			second.SourceIntent, second.SourceStatus, len(second.EvidenceRefs),
			second.Strategy, second.Publication != nil)
	}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Publications) != 2 || len(loaded.Sources.Dialogues) != 1 ||
		len(loaded.Sources.Runs) != 1 || loaded.Publications[0].TerminalRunID == nil {
		t.Fatalf("general branch persistence: pubs=%d dlg=%d runs=%d",
			len(loaded.Publications), len(loaded.Sources.Dialogues), len(loaded.Sources.Runs))
	}
	h.session.BeginEnd()
	h.waitDone(t)
}

func TestCampusAssessmentCommitFailurePreservesAnswerAndClosesSession(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout:     2 * time.Second,
		generationTimeout:     3 * time.Second,
		modelTimeout:          6 * time.Second,
		generalFirst:          true,
		factMode:              "public",
		failFirstHybridCommit: true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("general first question was not published")
	}
	h.submitWhenReady(t, 1, "标准Attention的分母为sqrt(d_k)。")
	h.waitDone(t)

	status, count, _, loopErr := h.session.Snapshot()
	if status != "failed" || count != 1 || loopErr == nil {
		t.Fatalf("commit failure status=%s count=%d err=%v", status, count, loopErr)
	}
	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.State.Ended || loaded.ReadyVersion == nil || len(loaded.Publications) != 1 ||
		loaded.Publications[0].TerminalRunID == nil || loaded.Publications[0].DialogueID == nil ||
		len(loaded.Sources.Dialogues) != 1 || len(loaded.Sources.Runs) != 1 {
		t.Fatalf("commit failure finalization: ended=%t ready=%v pubs=%d dlg=%d runs=%d",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Publications),
			len(loaded.Sources.Dialogues), len(loaded.Sources.Runs))
	}
	run := loaded.Sources.Runs[0]
	if run.Quality.Value != nil || run.Fact.Value != nil ||
		run.Status == p.FullSuccess || run.Status == p.PartialSuccess ||
		run.WorkflowStatus == p.Generated {
		t.Fatalf("terminal recovery fabricated success: status=%s workflow=%s quality=%t fact=%t",
			run.Status, run.WorkflowStatus, run.Quality.Value != nil, run.Fact.Value != nil)
	}
	if len(h.questions) != 0 || h.records.calls.Load() != 1 {
		t.Fatalf("commit failure published or wrote repeatedly: queued=%d writes=%d",
			len(h.questions), h.records.calls.Load())
	}
	h.engine.RunInterviewLoop(h.ctx, h.session)
	if h.records.calls.Load() != 1 {
		t.Fatalf("repeated finish wrote record %d times", h.records.calls.Load())
	}
}

func TestCampusProjectTopicFollowupStillPublishes(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout: 2 * time.Second,
		generationTimeout: 3 * time.Second,
		modelTimeout:      6 * time.Second,
		factMode:          "public",
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("project first question was not published")
	}
	h.submitWhenReady(t, 1, "标准Attention的分母为d_k。")
	if stage63CWaitQuestion(t, h.questions, 2, h.session, &h.output) == nil {
		status, count, _, loopErr := h.session.Snapshot()
		t.Fatalf("project follow-up was not published: status=%s count=%d err=%v", status, count, loopErr)
	}
	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	first := h.waitBasisPublished(t, scope, 1)
	second := h.waitBasisPublished(t, scope, 2)
	if first.SourceIntent != plan.ProjectGrounded || len(first.EvidenceRefs) == 0 ||
		second.SourceIntent != plan.ProjectGrounded || len(second.EvidenceRefs) == 0 ||
		second.Strategy == strategy.NewTopic || second.ProjectVersionID != h.binding.VersionID {
		t.Fatalf("project follow-up routing: first_intent=%s first_evidence=%d second_intent=%s second_strategy=%s second_evidence=%d",
			first.SourceIntent, len(first.EvidenceRefs), second.SourceIntent,
			second.Strategy, len(second.EvidenceRefs))
	}
	h.session.BeginEnd()
	h.waitDone(t)
}

func TestCampusSecondQuestionUsesIndependentGenerationBudget(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout:      500 * time.Millisecond,
		generationTimeout:      800 * time.Millisecond,
		modelTimeout:           4 * time.Second,
		factDelay:              400 * time.Millisecond,
		minGenerationRemaining: 600 * time.Millisecond,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("first ProjectGrounded question was not published")
	}
	h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
	if stage63CWaitQuestion(t, h.questions, 2, h.session, &h.output) == nil {
		t.Fatal("second question was not published after evaluation consumed most of its old shared budget")
	}
	if h.generator.calls.Load() != 1 || h.generator.remainingMS.Load() < 600 {
		t.Fatalf("generation budget was not independent: calls=%d remaining_ms=%d",
			h.generator.calls.Load(), h.generator.remainingMS.Load())
	}

	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	for _, index := range []int32{1, 2} {
		basis, err := h.fixture.repo.GetQuestionBasis(context.Background(), scope, index)
		if err != nil || basis.Publication == nil ||
			basis.ProjectID != h.binding.ProjectID ||
			basis.ProjectVersionID != h.binding.VersionID ||
			string(basis.SnapshotBuildID) != h.binding.SnapshotBuildID {
			t.Fatalf("question %d fixed-version basis/publication: basis=%+v err=%v", index, basis, err)
		}
		if index == 1 && basis.SourceIntent != plan.ProjectGrounded {
			t.Fatalf("first question source intent=%s want project_grounded", basis.SourceIntent)
		}
	}

	h.session.BeginEnd()
	h.waitDone(t)
	status, _, _, _ := h.session.Snapshot()
	if status != "completed" || h.records.calls.Load() != 1 {
		t.Fatalf("active end status=%s record_writes=%d", status, h.records.calls.Load())
	}
	h.engine.RunInterviewLoop(h.ctx, h.session)
	if h.records.calls.Load() != 1 {
		t.Fatalf("repeated loop wrote record %d times", h.records.calls.Load())
	}
}

func TestCampusSecondQuestionTimeoutClosesSessionWithoutQuestion(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout: 500 * time.Millisecond,
		generationTimeout: 180 * time.Millisecond,
		modelTimeout:      4 * time.Second,
		failGeneration:    true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("first question was not published")
	}
	h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
	select {
	case payload := <-h.questions:
		t.Fatalf("published question after generation timeout: %+v", payload)
	case <-h.session.LoopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for failed session to close")
	}

	status, count, _, loopErr := h.session.Snapshot()
	if status != "failed" || count != 1 || !errors.Is(loopErr, context.DeadlineExceeded) {
		t.Fatalf("status=%s count=%d err=%v", status, count, loopErr)
	}
	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.State.Ended || loaded.ReadyVersion == nil ||
		len(loaded.Publications) != 1 || loaded.Publications[0].TerminalRunID == nil ||
		len(loaded.Sources.Dialogues) != 1 || len(loaded.Sources.Runs) != 1 {
		t.Fatalf("failed session did not close consistently: ended=%t ready=%v pubs=%d dlg=%d runs=%d",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Publications),
			len(loaded.Sources.Dialogues), len(loaded.Sources.Runs))
	}
	run := loaded.Sources.Runs[0]
	if run.Fact.Value == nil || (run.Quality.Value == nil && run.Quality.Error == nil) ||
		run.WorkflowStatus != p.WorkflowDeadline {
		t.Fatalf("failed session did not close consistently: ended=%t ready=%v pubs=%d dlg=%d runs=%d quality=%t/%v fact=%t/%v workflow=%s",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Publications),
			len(loaded.Sources.Dialogues), len(loaded.Sources.Runs),
			run.Quality.Value != nil, run.Quality.Status,
			run.Fact.Value != nil, run.Fact.Status, run.WorkflowStatus)
	}
	if _, err := h.fixture.repo.GetQuestionBasis(context.Background(), scope, 2); err == nil {
		t.Fatal("timed-out second question unexpectedly saved a Question Basis")
	}
	if len(h.questions) != 0 || h.records.calls.Load() != 1 {
		t.Fatalf("duplicate publish/write: queued=%d record_writes=%d",
			len(h.questions), h.records.calls.Load())
	}

	h.engine.RunInterviewLoop(h.ctx, h.session)
	if h.records.calls.Load() != 1 || len(h.questions) != 0 {
		t.Fatalf("repeated finish duplicated work: record_writes=%d queued=%d",
			h.records.calls.Load(), len(h.questions))
	}
}

func TestCampusEvaluationFailureUsesModelFreeTerminalFallback(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout: 120 * time.Millisecond,
		generationTimeout: 500 * time.Millisecond,
		modelTimeout:      2 * time.Second,
		failTopic:         true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("first question was not published")
	}
	h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
	h.waitDone(t)

	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.State.Ended || loaded.ReadyVersion == nil ||
		len(loaded.Sources.Dialogues) != 1 || len(loaded.Sources.Runs) != 1 ||
		len(loaded.Publications) != 1 || loaded.Publications[0].TerminalRunID == nil ||
		loaded.Sources.Runs[0].WorkflowStatus != p.WorkflowDeadline ||
		h.topic.calls.Load() != 1 || h.generator.calls.Load() != 0 {
		t.Fatalf("terminal fallback state: ended=%t ready=%v dlg=%d runs=%d pubs=%d workflow=%s topic_calls=%d generator_calls=%d",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Sources.Dialogues),
			len(loaded.Sources.Runs), len(loaded.Publications),
			loaded.Sources.Runs[0].WorkflowStatus, h.topic.calls.Load(), h.generator.calls.Load())
	}
	if len(h.questions) != 0 || h.records.calls.Load() != 1 {
		t.Fatalf("terminal fallback published or wrote repeatedly: queued=%d record_writes=%d",
			len(h.questions), h.records.calls.Load())
	}
}

func TestCampusNonContextStartFailureClosesSessionModelFree(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout:  2 * time.Second,
		generationTimeout:  3 * time.Second,
		modelTimeout:       6 * time.Second,
		failTopicImmediate: true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("first question was not published")
	}
	h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
	h.waitDone(t)

	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.State.Ended || loaded.ReadyVersion == nil ||
		len(loaded.Sources.Dialogues) != 1 || len(loaded.Sources.Runs) != 1 ||
		len(loaded.Publications) != 1 || loaded.Publications[0].TerminalRunID == nil ||
		loaded.Sources.Runs[0].WorkflowStatus != p.WorkflowAssessmentFailed ||
		loaded.Sources.Runs[0].Quality.Value != nil || loaded.Sources.Runs[0].Fact.Value != nil ||
		h.topic.calls.Load() != 1 || h.generator.calls.Load() != 0 {
		t.Fatalf("non-context terminal recovery: ended=%t ready=%v dlg=%d runs=%d pubs=%d workflow=%s quality=%t fact=%t topic_calls=%d generator_calls=%d",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Sources.Dialogues),
			len(loaded.Sources.Runs), len(loaded.Publications),
			loaded.Sources.Runs[0].WorkflowStatus,
			loaded.Sources.Runs[0].Quality.Value != nil, loaded.Sources.Runs[0].Fact.Value != nil,
			h.topic.calls.Load(), h.generator.calls.Load())
	}
	if len(h.questions) != 0 || h.records.calls.Load() != 1 {
		t.Fatalf("non-context recovery published or wrote repeatedly: queued=%d writes=%d",
			len(h.questions), h.records.calls.Load())
	}
}

func TestCampusActiveEndDuringGenerationStillClosesCompleted(t *testing.T) {
	h := newBudgetHarness(t, budgetConfig{
		evaluationTimeout: 500 * time.Millisecond,
		generationTimeout: 2 * time.Second,
		modelTimeout:      4 * time.Second,
		failGeneration:    true,
	})
	defer h.cancel()
	go h.engine.RunInterviewLoop(h.ctx, h.session)

	if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
		t.Fatal("first question was not published")
	}
	h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
	h.waitGenerationStarted(t)
	h.session.BeginEnd()
	h.waitDone(t)

	status, count, _, loopErr := h.session.Snapshot()
	if status != "completed" || count != 1 || loopErr != nil {
		t.Fatalf("active end status=%s count=%d err=%v", status, count, loopErr)
	}
	scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
	sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.State.Ended || loaded.ReadyVersion == nil ||
		len(loaded.Publications) != 1 || len(loaded.Sources.Dialogues) != 1 ||
		len(loaded.Sources.Runs) != 1 || h.records.calls.Load() != 1 ||
		len(h.questions) != 0 {
		t.Fatalf("active end finalization: ended=%t ready=%v pubs=%d dlg=%d runs=%d writes=%d queued=%d",
			loaded.State.Ended, loaded.ReadyVersion, len(loaded.Publications),
			len(loaded.Sources.Dialogues), len(loaded.Sources.Runs),
			h.records.calls.Load(), len(h.questions))
	}
}

func TestCampusOverallTimeoutAndDisconnectStillFinalizeOnce(t *testing.T) {
	for _, mode := range []string{"overall_timeout", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			cfg := budgetConfig{
				evaluationTimeout: 900 * time.Millisecond,
				generationTimeout: 900 * time.Millisecond,
				modelTimeout:      600 * time.Millisecond,
				failGeneration:    mode == "overall_timeout",
			}
			h := newBudgetHarness(t, cfg)
			defer h.cancel()
			go h.engine.RunInterviewLoop(h.ctx, h.session)

			if stage63CWaitQuestion(t, h.questions, 1, h.session, &h.output) == nil {
				t.Fatal("first question was not published")
			}
			h.submitWhenReady(t, 1, "项目快照调用 PrepareFixture 并校验 ManifestHash。")
			if mode == "disconnect" {
				if stage63CWaitQuestion(t, h.questions, 2, h.session, &h.output) == nil {
					t.Fatal("second question was not published before disconnect")
				}
				h.cancel()
			}
			h.waitDone(t)

			scope := iprepo.OwnerKey{UserID: uint64(h.session.UserID), ReportID: h.session.RecordID, SessionID: h.session.SessionID}
			sessionRepository, err := iprepo.New(h.fixture.repo.Stage55DBForTest(), 8*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := sessionRepository.LoadOwned(context.Background(), scope)
			if err != nil {
				t.Fatal(err)
			}
			if !loaded.State.Ended || loaded.ReadyVersion == nil || h.records.calls.Load() != 1 {
				t.Fatalf("terminal state missing: ended=%t ready=%v record_writes=%d",
					loaded.State.Ended, loaded.ReadyVersion, h.records.calls.Load())
			}
			h.engine.RunInterviewLoop(h.ctx, h.session)
			if h.records.calls.Load() != 1 {
				t.Fatalf("repeated finish wrote record %d times", h.records.calls.Load())
			}
		})
	}
}
