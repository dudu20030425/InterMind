package project

import (
	"context"
	"errors"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
	interviews "ai-eino-interview-agent/internal/repository/interviewpersistence"
	repository "ai-eino-interview-agent/internal/repository/project"
)

type interviewBindingRepositoryStub struct {
	snapshot p.VersionJob
	build    p.IndexBuild
	getErr   error
	indexErr error
	scope    p.Scope
}

func (s *interviewBindingRepositoryStub) GetVersionJob(_ context.Context, scope p.Scope) (p.VersionJob, error) {
	s.scope = scope
	return s.snapshot, s.getErr
}

func (s *interviewBindingRepositoryStub) ResolveFixtureIndex(_ context.Context, scope p.Scope) (p.IndexBuild, error) {
	s.scope = scope
	return s.build, s.indexErr
}

func readyInterviewBindingRepository() *interviewBindingRepositoryStub {
	scope := p.Scope{OwnerID: 7, ProjectID: 9007199254740993, VersionID: 9007199254740995}
	buildID := p.HashBytes([]byte("stage63a-build"))
	manifest := p.HashBytes([]byte("stage63a-manifest"))
	return &interviewBindingRepositoryStub{
		snapshot: p.VersionJob{
			Version: p.ProjectVersion{ProjectID: scope.ProjectID, VersionID: scope.VersionID, Status: p.Ready},
			Job:     p.ImportJob{OwnerID: scope.OwnerID, ProjectID: scope.ProjectID, VersionID: scope.VersionID, Status: p.JobSucceeded},
		},
		build: p.IndexBuild{
			Scope:        scope,
			BuildID:      buildID,
			ManifestHash: manifest,
			Target:       p.IndexTarget{Name: "fixture", Fixture: true},
		},
	}
}

func TestStage63AInterviewBindingResolverUsesTrustedVersionAndPublishedFixture(t *testing.T) {
	repository := readyInterviewBindingRepository()
	resolver, err := NewInterviewBindingResolver(repository)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := resolver.ResolveVersion(context.Background(), 7, 9007199254740993, 9007199254740995)
	if err != nil {
		t.Fatal(err)
	}
	if binding.OwnerID != 7 || binding.ProjectID != 9007199254740993 ||
		binding.VersionID != 9007199254740995 || !binding.Fixture ||
		binding.SnapshotBuildID != string(repository.build.BuildID) ||
		binding.SnapshotManifestHash != string(repository.build.ManifestHash) {
		t.Fatalf("binding = %#v", binding)
	}
	if repository.scope != repository.build.Scope {
		t.Fatalf("resolver used scope %#v", repository.scope)
	}
}

func TestStage63AInterviewBindingResolverRejectsInvalidAvailability(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*interviewBindingRepositoryStub)
		want   error
	}{
		{"foreign project", func(r *interviewBindingRepositoryStub) { r.getErr = repository.ErrNotFound }, repository.ErrNotFound},
		{"deleted project", func(r *interviewBindingRepositoryStub) { r.getErr = repository.ErrNotFound }, repository.ErrNotFound},
		{"other project version", func(r *interviewBindingRepositoryStub) {
			r.snapshot.Version.ProjectID++
		}, repository.ErrNotFound},
		{"version processing", func(r *interviewBindingRepositoryStub) {
			r.snapshot.Version.Status = p.Processing
		}, repository.ErrNotReady},
		{"job running", func(r *interviewBindingRepositoryStub) {
			r.snapshot.Job.Status = p.JobRunning
		}, repository.ErrNotReady},
		{"index not published", func(r *interviewBindingRepositoryStub) {
			r.indexErr = repository.ErrNotReady
		}, repository.ErrNotReady},
		{"production gate closed", func(r *interviewBindingRepositoryStub) {
			r.indexErr = p.ErrProductionIndexDisabled
		}, p.ErrProductionIndexDisabled},
		{"scope drift", func(r *interviewBindingRepositoryStub) {
			r.build.Scope.VersionID++
		}, p.ErrProductionIndexDisabled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := readyInterviewBindingRepository()
			test.mutate(repository)
			resolver, err := NewInterviewBindingResolver(repository)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = resolver.ResolveVersion(context.Background(), 7, 9007199254740993, 9007199254740995); !errors.Is(err, test.want) {
				t.Fatalf("got %v want %v", err, test.want)
			}
		})
	}
}

type projectInterviewSessionStoreStub struct {
	owner   interviews.OwnerKey
	command interviews.CreateCommand
	err     error
}

func (s *projectInterviewSessionStoreStub) CreateOwnedForReport(
	_ context.Context,
	owner interviews.OwnerKey,
	command interviews.CreateCommand,
) (interviews.CommitReceipt, error) {
	s.owner, s.command = owner, command
	return interviews.CommitReceipt{CommandID: command.CommandID}, s.err
}

func TestStage63AProjectInterviewRuntimePersistsBindingThroughExistingSessionStore(t *testing.T) {
	versions := readyInterviewBindingRepository()
	resolver, err := NewInterviewBindingResolver(versions)
	if err != nil {
		t.Fatal(err)
	}
	store := &projectInterviewSessionStoreStub{}
	runtime, err := NewProjectInterviewRuntime(resolver, store)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := runtime.ResolveVersion(context.Background(), 7, 9007199254740993, 9007199254740995)
	if err != nil {
		t.Fatal(err)
	}
	if err = runtime.PersistSession(context.Background(), 7, 11, "Session-A", binding); err != nil {
		t.Fatal(err)
	}
	if store.owner != (interviews.OwnerKey{UserID: 7, ReportID: 11, SessionID: "Session-A"}) ||
		store.command.CommandID != "engine:create" || store.command.TotalLimit != 20 ||
		store.command.FollowUpLimit != 2 || store.command.Project == nil ||
		*store.command.Project != *binding {
		t.Fatalf("persisted owner=%#v command=%#v", store.owner, store.command)
	}
}
