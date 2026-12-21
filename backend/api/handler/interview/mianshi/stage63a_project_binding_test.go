package mianshi

import (
	"context"
	"errors"
	"io"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/interviewpersist"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
)

type stage63OptimizationRepositoryStub struct {
	repo.Repository
	loaded      repo.LoadedSession
	loadErr     error
	createCalls int
}

func (s *stage63OptimizationRepositoryStub) LoadOwned(context.Context, repo.OwnerKey) (repo.LoadedSession, error) {
	return s.loaded, s.loadErr
}

func (s *stage63OptimizationRepositoryStub) CreateOwnedForReport(context.Context, repo.OwnerKey, repo.CreateCommand) (repo.CommitReceipt, error) {
	s.createCalls++
	return repo.CommitReceipt{CommandID: "engine:create"}, nil
}

type stage63PipelineStub struct{ service.Pipeline }
type stage63TransportStub struct{ QuestionTransport }

func stage63OptimizationBinding() *fv.TrustedProjectBinding {
	return &fv.TrustedProjectBinding{
		OwnerID:              7,
		ProjectID:            9007199254740993,
		VersionID:            9007199254740995,
		SnapshotBuildID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SnapshotManifestHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Fixture:              true,
	}
}

func TestStage63AOptimizationReusesPersistedProjectSession(t *testing.T) {
	binding := stage63OptimizationBinding()
	repository := &stage63OptimizationRepositoryStub{loaded: repo.LoadedSession{
		Project: binding,
		Snapshot: interviewpersist.SnapshotDTO{
			TotalLimit: 20, DefaultFollowUpLimit: 2,
		},
	}}
	sm := NewSessionManager()
	session := sm.CreateSession(7, 11, 0, false, "", "专项面试", "Python", "中等")
	session.BindProject(binding)
	engine := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{
		Enabled: true, Repository: repository, Pipeline: &stage63PipelineStub{},
		Transport: &stage63TransportStub{}, TotalQuestions: 20,
	})
	if err := engine.initializeOptimization(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	if repository.createCalls != 0 || session.optimizationRun == nil {
		t.Fatalf("create calls=%d run=%#v", repository.createCalls, session.optimizationRun)
	}
}

func TestStage63AOptimizationRejectsRestoredBindingMismatch(t *testing.T) {
	binding := stage63OptimizationBinding()
	other := *binding
	other.VersionID++
	repository := &stage63OptimizationRepositoryStub{loaded: repo.LoadedSession{
		Project: &other,
		Snapshot: interviewpersist.SnapshotDTO{
			TotalLimit: 20, DefaultFollowUpLimit: 2,
		},
	}}
	sm := NewSessionManager()
	session := sm.CreateSession(7, 11, 0, false, "", "专项面试", "Python", "中等")
	session.BindProject(binding)
	engine := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{
		Enabled: true, Repository: repository, Pipeline: &stage63PipelineStub{},
		Transport: &stage63TransportStub{}, TotalQuestions: 20,
	})
	err := engine.initializeOptimization(context.Background(), session)
	if err == nil {
		t.Fatal("binding mismatch was accepted")
	}
	if repository.createCalls != 0 {
		t.Fatal("binding mismatch attempted a duplicate create")
	}
}

func TestStage63AOptimizationCreatesSessionForOrdinaryInterview(t *testing.T) {
	repository := &stage63OptimizationRepositoryStub{loadErr: repo.ErrNotFound}
	sm := NewSessionManager()
	session := sm.CreateSession(7, 11, 0, false, "", "专项面试", "Python", "中等")
	engine := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{
		Enabled: true, Repository: repository, Pipeline: &stage63PipelineStub{},
		Transport: &stage63TransportStub{}, TotalQuestions: 20,
	})
	if err := engine.initializeOptimization(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	if repository.createCalls != 1 {
		t.Fatalf("ordinary optimization create calls=%d", repository.createCalls)
	}
}

func TestStage63AOptimizationDoesNotHideRepositoryFailure(t *testing.T) {
	repository := &stage63OptimizationRepositoryStub{loadErr: errors.New("repository unavailable")}
	sm := NewSessionManager()
	session := sm.CreateSession(7, 11, 0, false, "", "专项面试", "Python", "中等")
	engine := NewInterviewEngineWithOptimization(sm, &recordStub{}, io.Discard, OptimizationOptions{
		Enabled: true, Repository: repository, Pipeline: &stage63PipelineStub{},
		Transport: &stage63TransportStub{}, TotalQuestions: 20,
	})
	if err := engine.initializeOptimization(context.Background(), session); err == nil {
		t.Fatal("repository failure was hidden")
	}
	if repository.createCalls != 0 {
		t.Fatal("repository failure attempted create")
	}
}

func TestStage63AFixDefaultEngineRemainsUnoptimized(t *testing.T) {
	sm := NewSessionManager()
	engine := NewInterviewEngine(sm, &recordStub{}, io.Discard)
	if engine.optimization != nil {
		t.Fatal("default engine changed optimization opt-in semantics")
	}
}
