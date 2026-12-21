package project_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	dbmodel "ai-eino-interview-agent/internal/model"
	iprepo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"ai-eino-interview-agent/internal/service/project/application"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type syntheticJointTopicModel struct {
	stage43TopicModel
	jd int
}

func (m *syntheticJointTopicModel) Generate(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.Message, error) {
	if len(messages) == 2 && strings.Contains(messages[0].Content, "岗位 JD 结构解析器") {
		m.jd++
		return schema.AssistantMessage(`{"targets":[{"name":"Kubernetes","priority":"high","kind":"technical","competencies":["systems_engineering"]},{"name":"Code RAG","priority":"normal","kind":"technical","competencies":["mechanism_application"]}]}`, nil), nil
	}
	return m.stage43TopicModel.Generate(ctx, messages, options...)
}

type syntheticJointFactModel struct {
	stage63BNoCallModel
	calls int
}

func (m *syntheticJointFactModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	m.calls++
	return schema.AssistantMessage(`{"coverage_status":"no_checkable_claims","coverage_reason":"回答仅描述拟采用的验证步骤，不声称真实事实","claims":[]}`, nil), nil
}

func TestOpt123SyntheticZIPJDReportChain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	r := repo.NewOfflineRepositoryForTest(t)
	embedding, vectors := index.NewFixtureEmbedding(8), index.NewFixtureIndex("opt123-synthetic")
	cfg := application.DefaultConfig()
	cfg.ParseWorker.PollInterval, cfg.IndexWorker.PollInterval = 2*time.Millisecond, 2*time.Millisecond
	rt, err := application.NewIsolated(r, embedding, vectors, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if err := rt.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	const path = "internal/service/coderag/snapshot.go"
	const source = "package synthetic\n\n// CheckManifest rechecks a fixed version's ManifestHash before returning source.\nfunc CheckManifest(want, got string) bool { return want != \"\" && want == got }\n"
	archive := stage61bZIP(t, map[string][]byte{path: []byte(source)})
	submit := func(project uint64) p.Scope {
		id, err := rt.Upload().SubmitZIP(ctx, p.SubmitRequest{OwnerID: 7, ProjectID: project, Name: "Synthetic private snapshot"}, bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			t.Fatal(err)
		}
		s := p.Scope{OwnerID: 7, ProjectID: id.ProjectID, VersionID: id.VersionID}
		for {
			_, err := r.GetReadyVersion(ctx, s)
			if err == nil {
				return s
			}
			if !errors.Is(err, repo.ErrNotReady) {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				t.Fatal("synthetic ZIP failed to reach READY:", ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	project := submit(0)
	boundary, err := rag.NewFixtureBoundary(r, 7, rag.Registration{Target: vectors.Target(), Embedding: embedding.Spec(), Database: "private_test", Collection: "private_code_opt123"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := boundary.PrepareFixture(ctx, project.ProjectID, project.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	build := snapshot.Build()
	chunks, err := r.ListChunks(ctx, project)
	if err != nil || len(chunks) == 0 {
		t.Fatalf("READY chunk read: %v", err)
	}
	checked := 0
	for _, chunk := range chunks {
		if !chunk.Indexable {
			continue
		}
		loc, raw, err := r.ReadReadyChunkSource(ctx, project, chunk.ChunkID)
		if err != nil || loc.Path != path || loc.VersionID != project.VersionID || p.HashBytes(raw) != loc.ContentHash || !strings.Contains(source, string(raw)) {
			t.Fatalf("private source did not resolve against synthetic input: %v", err)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no authoritative source read")
	}
	binding := &fv.TrustedProjectBinding{OwnerID: 7, ProjectID: project.ProjectID, VersionID: project.VersionID, SnapshotBuildID: string(build.BuildID), SnapshotManifestHash: string(build.ManifestHash), Fixture: true}
	hybrid, _ := stage35Hybrid(t, embedding, vectors, boundary, snapshot)
	sm := mianshi.NewSessionManager()
	session := sm.CreateSession(7, 82143, 0, false, "", "专项面试", "Python", "advanced")
	scope := iprepo.OwnerKey{UserID: 7, ReportID: session.RecordID, SessionID: session.SessionID}
	if err := r.Stage55EnsureInterviewRecordForTest(scope); err != nil {
		t.Fatal(err)
	}
	r.Stage55EnsureInterviewCountersForTest()
	sessions, err := iprepo.New(r.Stage55DBForTest(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sessions.CreateOwnedForReport(ctx, scope, iprepo.CreateCommand{CommandID: "engine:create", TotalLimit: 2, FollowUpLimit: 2, Project: binding}); err != nil {
		t.Fatal(err)
	}
	topics, facts, quality := &syntheticJointTopicModel{}, &syntheticJointFactModel{}, &stage45QualityModel{}
	questions := make(chan map[string]interface{}, 4)
	factory, err := mianshi.NewProjectOptimizationFactory(mianshi.ProjectOptimizationDependencies{
		ProjectRepository: r, SessionRepository: sessions, Snapshot: snapshot, Hybrid: hybrid,
		TopicModel: topics, QuestionModel: &optimization03QuestionModel{}, AtomicModel: facts,
		SemanticModel: &stage63BNoCallModel{}, AssociationModel: &stage63BNoCallModel{}, QualityModel: quality,
		Transport: &stage63CTransport{questions: questions}, TotalQuestions: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts, err := factory.BuildProjectInterview(ctx, mianshi.ProjectOptimizationRequest{UserID: 7, ReportID: scope.ReportID, SessionID: scope.SessionID, Type: "专项面试", Domain: "Python", Difficulty: "advanced", Binding: binding, JobDescription: "负责 Kubernetes。读写 Code RAG 的版本快照。"})
	if err != nil {
		t.Fatal(err)
	}
	opts.SaveDialogue = func(_ context.Context, d *dbmodel.InterviewDialogue) error {
		return r.Stage55SeedDialogueForTest(scope, *d.QuestionIndex, d.Question, d.Answer)
	}
	opts.DispatchReports = func(context.Context, uint, uint64) error { return nil }
	session.SetCancel(cancel)
	if !session.BindProject(binding) {
		t.Fatal("fixed version binding refused")
	}
	var output bytes.Buffer
	go mianshi.NewInterviewEngineWithOptimization(sm, &stage63BRecords{}, &output, opts).RunInterviewLoop(ctx, session)
	plannedProject, firstProject, kubernetes := false, false, false
	answers := []string{"我会针对需求设计验证步骤。", "我会重新核对版本与 ManifestHash，再写验证步骤。"}
	for i, answer := range answers {
		n := int32(i + 1)
		if stage63CWaitQuestion(t, questions, int(n), session, &output) == nil {
			_, _, _, endErr := session.Snapshot()
			t.Fatalf("missing question %d: %v", n, endErr)
		}
		for {
			err := sm.SubmitAnswer(session.SessionID, n, answer)
			if err == nil {
				break
			}
			if err != mianshi.ErrAnswerNotReady {
				t.Fatal(err)
			}
			select {
			case <-session.LoopDone:
				_, _, _, endErr := session.Snapshot()
				t.Fatalf("session ended before Q%d accepted: %v", n, endErr)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	select {
	case <-session.LoopDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for n := int32(1); n <= 2; n++ {
		basis, err := r.GetQuestionBasis(ctx, scope, n)
		if err != nil || basis.Publication == nil || basis.ProjectVersionID != project.VersionID || basis.SnapshotBuildID != build.BuildID {
			t.Fatalf("fixed published basis %d: publication=%t version=%d build=%s err=%v", n, basis.Publication != nil, basis.ProjectVersionID, basis.SnapshotBuildID, err)
		}
		if basis.SourceIntent == plan.General {
			if basis.QuestionPlan.TopicID != "" || len(basis.EvidenceRefs) != 0 {
				t.Fatal("General invented project evidence")
			}
		} else if n == 1 && basis.SourceIntent == plan.ProjectGrounded {
			firstProject = true
		}
	}
	jdPlan, err := r.GetInterviewPlan(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range jdPlan.Entries {
		plannedProject = plannedProject || entry.SourceIntent == plan.ProjectGrounded
		for _, target := range entry.Targets {
			if strings.EqualFold(target.Name, "Kubernetes") {
				kubernetes = true
				if entry.SourceIntent == plan.General && entry.TopicID == "" {
					continue
				}
				t.Fatal("synthetic Kubernetes JD was wired to private source")
			}
		}
	}
	if !firstProject || !plannedProject || !kubernetes || quality.calls != 2 || facts.calls != 2 || topics.jd != 1 {
		t.Fatalf("route/calls: firstProject=%t project=%t kubernetes=%t quality=%d fact=%d JD=%d", firstProject, plannedProject, kubernetes, quality.calls, facts.calls, topics.jd)
	}
	dialogues, err := r.Stage55DialoguesForTest(scope)
	if err != nil || len(dialogues) != 2 || dialogues[0].Answer != answers[0] || dialogues[1].Answer != answers[1] {
		t.Fatalf("answer rows: count=%d err=%v", len(dialogues), err)
	}
	bundle, err := sessions.LoadReadyBundle(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	store := &stage64ReportStore{read: iprepo.ReportRead{Bundle: bundle}}
	modelCalls := 0
	report, err := reporting.New(store, func(context.Context, uint, reporting.Kind) (model.ToolCallingChatModel, error) {
		modelCalls++
		return &stage64ReportModel{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	report.SetProjectAccess(func(_ context.Context, owner uint, b fv.TrustedProjectBinding) bool {
		return owner == 7 && b == *binding
	})
	for i := 0; i < 2; i++ {
		got, outcome, err := report.Answers(ctx, 7, scope.ReportID)
		if err != nil || got == nil || len(got.Records) != 2 || outcome.Cached != (i == 1) || modelCalls != 1 {
			t.Fatalf("report/cache pass %d: %+v err=%v calls=%d", i, outcome, err, modelCalls)
		}
	}
}
