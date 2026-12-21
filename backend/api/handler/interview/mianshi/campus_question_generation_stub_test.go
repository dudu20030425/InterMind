package mianshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	d "ai-eino-interview-agent/internal/domain/coderag"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
	dbmodel "ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	qg "ai-eino-interview-agent/internal/service/questiongeneration"
	qplan "ai-eino-interview-agent/internal/service/questionplan"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type campusQuestionChat struct {
	responses []string
	calls     int
}

func (m *campusQuestionChat) Generate(_ context.Context, messages []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.calls++
	if len(messages) != 2 || messages[0].Role != schema.System || messages[1].Role != schema.User {
		return nil, errors.New("unexpected model messages")
	}
	if m.calls > len(m.responses) {
		return nil, errors.New("missing scripted response")
	}
	return schema.AssistantMessage(m.responses[m.calls-1], nil), nil
}

type campusQuestionStore struct {
	values   map[string]plan.QuestionBasis
	attempts int
	stored   int
	saveErr  error
}

func newCampusQuestionStore() *campusQuestionStore {
	return &campusQuestionStore{values: map[string]plan.QuestionBasis{}}
}

func campusBasisKey(scope ip.Scope, index int32) string {
	return fmt.Sprintf("%d/%d/%s/%d", scope.UserID, scope.ReportID, scope.SessionID, index)
}

func (s *campusQuestionStore) SaveQuestionBasis(_ context.Context, value plan.QuestionBasis) (plan.QuestionBasis, bool, error) {
	s.attempts++
	if s.saveErr != nil {
		return plan.QuestionBasis{}, false, s.saveErr
	}
	s.values[campusBasisKey(value.Scope, value.QuestionIndex)] = value
	s.stored++
	return value, false, nil
}

func (s *campusQuestionStore) GetQuestionBasis(_ context.Context, scope ip.Scope, index int32) (plan.QuestionBasis, error) {
	value, ok := s.values[campusBasisKey(scope, index)]
	if !ok {
		return plan.QuestionBasis{}, errors.New("not found")
	}
	return value, nil
}

type campusQuestionRepositoryStub struct {
	repo.Repository
	binding       *fv.TrustedProjectBinding
	version       uint64
	prepareCalls  int
	deliveryCalls int
	confirmCalls  int
	finalizeCalls int
}

func (s *campusQuestionRepositoryStub) CreateOwnedForReport(context.Context, repo.OwnerKey, repo.CreateCommand) (repo.CommitReceipt, error) {
	s.version = 1
	return repo.CommitReceipt{CommandID: "engine:create", Version: s.version}, nil
}

func (s *campusQuestionRepositoryStub) LoadOwned(_ context.Context, key repo.OwnerKey) (repo.LoadedSession, error) {
	return repo.LoadedSession{
		Project: s.binding,
		Snapshot: ip.SnapshotDTO{
			Scope:                key,
			Version:              s.version,
			TotalLimit:           20,
			DefaultFollowUpLimit: 2,
		},
	}, nil
}

func (s *campusQuestionRepositoryStub) CommitEvaluation(context.Context, repo.OwnerKey, repo.CommandMeta, repo.EvaluationCommand) (repo.CommitReceipt, error) {
	return repo.CommitReceipt{}, errors.New("unexpected evaluation")
}

func (s *campusQuestionRepositoryStub) CommitEvents(context.Context, repo.OwnerKey, repo.CommandMeta, repo.EventsCommand) (repo.CommitReceipt, error) {
	return repo.CommitReceipt{}, errors.New("unexpected events")
}

func (s *campusQuestionRepositoryStub) PrepareQuestion(_ context.Context, _ repo.OwnerKey, meta repo.CommandMeta, command repo.PrepareQuestionCommand) (repo.CommitReceipt, error) {
	if !command.Initial || strings.TrimSpace(command.QuestionText) == "" {
		return repo.CommitReceipt{}, errors.New("invalid initial prepare")
	}
	s.prepareCalls++
	s.version++
	return repo.CommitReceipt{CommandID: meta.ID, Version: s.version}, nil
}

func (s *campusQuestionRepositoryStub) RecordDelivery(_ context.Context, _ repo.OwnerKey, meta repo.CommandMeta, _ repo.DeliveryCommand) (repo.CommitReceipt, error) {
	s.deliveryCalls++
	s.version++
	return repo.CommitReceipt{CommandID: meta.ID, Version: s.version}, nil
}

func (s *campusQuestionRepositoryStub) ConfirmPublication(_ context.Context, _ repo.OwnerKey, meta repo.CommandMeta, _ repo.ConfirmationCommand) (repo.CommitReceipt, error) {
	s.confirmCalls++
	s.version++
	return repo.CommitReceipt{CommandID: meta.ID, Version: s.version}, nil
}

func (s *campusQuestionRepositoryStub) Finalize(_ context.Context, _ repo.OwnerKey, meta repo.CommandMeta, _ repo.FinalizeCommand) (repo.CommitReceipt, error) {
	s.finalizeCalls++
	s.version++
	return repo.CommitReceipt{CommandID: meta.ID, Version: s.version}, nil
}

func (s *campusQuestionRepositoryStub) LoadReadyBundle(context.Context, repo.OwnerKey) (repo.ReadyBundle, error) {
	return repo.ReadyBundle{Version: s.version}, nil
}

type campusQuestionTransportStub struct {
	calls  int
	cancel context.CancelFunc
}

func (s *campusQuestionTransportStub) SendQuestion(context.Context, map[string]interface{}) (DeliveryEvidence, error) {
	s.calls++
	if s.cancel != nil {
		s.cancel()
	}
	return DeliveryEvidence{Status: repo.Written, Reference: "stub:write-accepted"}, nil
}

func campusQuestionBinding() *fv.TrustedProjectBinding {
	return &fv.TrustedProjectBinding{
		OwnerID:              7,
		ProjectID:            4,
		VersionID:            5,
		SnapshotBuildID:      strings.Repeat("a", 64),
		SnapshotManifestHash: strings.Repeat("b", 64),
		Fixture:              true,
	}
}

func campusQuestionPlanFor(sessionID string, binding *fv.TrustedProjectBinding) plan.QuestionPlan {
	value := plan.QuestionPlan{
		Profile:           plan.QuestionPlanProfile,
		Scope:             ip.Scope{UserID: binding.OwnerID, ReportID: 62, SessionID: sessionID},
		TopicPlanHash:     p.HashBytes([]byte("campus-topic-plan")),
		TopicPlanRevision: 1,
		ProjectID:         binding.ProjectID,
		ProjectVersionID:  binding.VersionID,
		SnapshotBuildID:   p.Hash(binding.SnapshotBuildID),
		SnapshotManifest:  p.Hash(binding.SnapshotManifestHash),
		Initial:           true,
		SourceIntent:      plan.ProjectGrounded,
		EntryID:           string(p.HashBytes([]byte("campus-entry"))),
		TargetID:          string(p.HashBytes([]byte("campus-target"))),
		CoverageKey:       string(p.HashBytes([]byte("campus-coverage"))),
		TargetName:        "campus-stub-target",
		QuestionIntent:    topic.IntentReliability,
		CognitiveDepth:    topic.DepthAnalyze,
		Objective:         "Verify a concrete project implementation boundary.",
		RequiredEvidence:  []d.EvidenceRole{d.Implementation, d.Condition},
		Reason:            "campus stub fixture",
	}
	value.TopicID = string(p.HashBytes([]byte("campus-topic")))
	if err := value.Validate(); err != nil {
		panic(err)
	}
	return value
}

func campusStage43Result(question plan.QuestionPlan) qplan.Result {
	result := qplan.Result{Status: qplan.StatusFound, Question: question}
	result.View.Context.QueryID = "campus-query"
	result.View.Context.Objective = question.Objective
	result.Retrieval.QueryID = "campus-query"
	result.Retrieval.Purpose = d.Question
	result.Retrieval.Objective = question.Objective
	result.Retrieval.Status = d.Found
	result.Retrieval.Snapshot = p.IndexBuild{
		Scope:        p.Scope{OwnerID: question.Scope.UserID, ProjectID: question.ProjectID, VersionID: question.ProjectVersionID},
		BuildID:      question.SnapshotBuildID,
		ManifestHash: question.SnapshotManifest,
	}
	source := "func campusStub() { return }"
	loc := p.SourceLocation{
		Locator: p.Locator{
			VersionID:   question.ProjectVersionID,
			FileID:      1,
			Path:        "internal/campus/stub.go",
			FileHash:    p.HashBytes([]byte("campus-file")),
			ByteSpan:    p.ByteSpan{StartByte: 0, EndByte: uint64(len(source))},
			ContentHash: p.HashBytes([]byte(source)),
		},
		StartLine: 1,
		EndLine:   1,
	}
	id := d.SourceEvidenceID(
		p.Scope{OwnerID: question.Scope.UserID, ProjectID: question.ProjectID, VersionID: question.ProjectVersionID},
		loc,
	)
	result.View.Context.Evidence = []qplan.ModelEvidence{{
		RefID: "E1", EvidenceID: id, Path: loc.Path, StartLine: 1, EndLine: 1,
		StartByte: 0, EndByte: uint64(len(source)), Source: source,
		Roles: []d.EvidenceRole{d.Implementation}, SourceKind: topic.SourceFile,
	}}
	result.Retrieval.Evidence = []d.CodeEvidence{{
		EvidenceID: id, Location: loc, Source: source,
		ChunkID: string(p.HashBytes([]byte("campus-chunk"))),
	}}
	return result
}

func campusModelOutput(question, evidenceRef, point string) string {
	data, _ := json.Marshal(map[string]any{
		"assessment_points": []map[string]any{{
			"description": point, "kind": "project_fact", "importance": "required",
			"evidence_refs":           []string{evidenceRef},
			"evaluation_criteria":     "Explain the implementation boundary.",
			"acceptable_alternatives": []string{},
		}},
		"question_text": question,
	})
	return string(data)
}

func campusQuestionEngine(
	t *testing.T,
	chat *campusQuestionChat,
	store *campusQuestionStore,
	cancelOnPublish bool,
) (*InterviewSession, *campusQuestionRepositoryStub, *campusQuestionTransportStub) {
	t.Helper()
	binding := campusQuestionBinding()
	repository := &campusQuestionRepositoryStub{binding: binding, version: 3}
	transport := &campusQuestionTransportStub{}
	sm := NewSessionManager()
	session := sm.CreateSession(
		uint(binding.OwnerID),
		uint64(62),
		0,
		false,
		"",
		"综合面试",
		"校招简历面试",
		"中等",
	)
	session.BindProject(binding)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if cancelOnPublish {
		transport.cancel = cancel
	}
	question := campusQuestionPlanFor(session.SessionID, binding)
	evidence := campusStage43Result(question)
	service, err := qg.New(chat, store, qg.Config{MaxInputBytes: 64 * 1024, MaxHistory: 6, ModelProfile: "campus-stub"})
	if err != nil {
		t.Fatal(err)
	}
	followUps := 2
	engine := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{
		Enabled:        true,
		Repository:     repository,
		Pipeline:       &stage63PipelineStub{},
		Transport:      transport,
		TotalQuestions: 20,
		MaxFollowUps:   &followUps,
		GenerateInitial: func(runCtx context.Context, _ string) (string, error) {
			result, runErr := service.Run(runCtx, qg.Request{
				Evidence: evidence, QuestionIndex: 1, AllowRewrite: true,
			})
			if runErr != nil {
				return "", runErr
			}
			if result.Status != qg.StatusGenerated ||
				result.Basis.ProjectID != binding.ProjectID ||
				result.Basis.ProjectVersionID != binding.VersionID ||
				string(result.Basis.SnapshotBuildID) != binding.SnapshotBuildID ||
				string(result.Basis.SnapshotManifest) != binding.SnapshotManifestHash {
				return "", qg.ErrPersistence
			}
			return result.Candidate.QuestionText, nil
		},
		InitialTopic: func(context.Context, repo.OwnerKey, string) (string, error) {
			return "topic:1", nil
		},
		SaveDialogue:    func(context.Context, *dbmodel.InterviewDialogue) error { return nil },
		DispatchReports: func(context.Context, uint, uint64) error { return nil },
	})
	engine.RunInterviewLoop(ctx, session)
	return session, repository, transport
}

func TestCampusInitialQuestionRewritePublishesOnlyAfterBasisSave(t *testing.T) {
	chat := &campusQuestionChat{responses: []string{
		strings.Replace(campusModelOutput("first rejected question", "E1", "first invalid kind"), `"kind":"project_fact"`, `"kind":"conceptual"`, 1),
		campusModelOutput("rewritten valid question", "E1", "rewritten valid evidence reference"),
	}}
	store := newCampusQuestionStore()
	_, repository, transport := campusQuestionEngine(t, chat, store, true)
	if chat.calls != 2 || store.attempts != 1 || store.stored != 1 ||
		repository.prepareCalls != 1 || repository.confirmCalls != 1 || transport.calls != 1 {
		t.Fatalf(
			"publish chain chat=%d store_attempts=%d stored=%d prepare=%d confirm=%d transport=%d",
			chat.calls, store.attempts, store.stored, repository.prepareCalls, repository.confirmCalls, transport.calls,
		)
	}
}

func TestCampusInitialQuestionRewriteFailureDoesNotPublish(t *testing.T) {
	chat := &campusQuestionChat{responses: []string{
		strings.Replace(campusModelOutput("first invalid question", "E1", "first invalid kind"), `"kind":"project_fact"`, `"kind":"conceptual"`, 1),
		strings.Replace(campusModelOutput("second invalid question", "E1", "second invalid kind"), `"kind":"project_fact"`, `"kind":"conceptual"`, 1),
	}}
	store := newCampusQuestionStore()
	_, repository, transport := campusQuestionEngine(t, chat, store, false)
	if chat.calls != 2 || store.attempts != 0 || store.stored != 0 ||
		repository.prepareCalls != 0 || repository.confirmCalls != 0 || transport.calls != 0 {
		t.Fatalf(
			"rewrite failure published chat=%d store_attempts=%d stored=%d prepare=%d confirm=%d transport=%d",
			chat.calls, store.attempts, store.stored, repository.prepareCalls, repository.confirmCalls, transport.calls,
		)
	}
}

func TestCampusInitialQuestionBasisWriteFailureDoesNotPublish(t *testing.T) {
	chat := &campusQuestionChat{responses: []string{
		campusModelOutput("valid question", "E1", "valid evidence reference"),
	}}
	store := newCampusQuestionStore()
	store.saveErr = errors.New("database unavailable")
	_, repository, transport := campusQuestionEngine(t, chat, store, false)
	if chat.calls != 1 || store.attempts != 1 || store.stored != 0 ||
		repository.prepareCalls != 0 || repository.confirmCalls != 0 || transport.calls != 0 {
		t.Fatalf(
			"basis write failure published chat=%d store_attempts=%d stored=%d prepare=%d confirm=%d transport=%d",
			chat.calls, store.attempts, store.stored, repository.prepareCalls, repository.confirmCalls, transport.calls,
		)
	}
}
