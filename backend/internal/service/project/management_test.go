package project

import (
	"context"
	"errors"
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
)

type managementRepositoryFake struct {
	projects []p.Project
	versions []p.ProjectVersion
	job      p.ImportJob
	scope    p.Scope
}

func (f *managementRepositoryFake) ListProjects(context.Context, uint64) ([]p.Project, error) {
	return f.projects, nil
}

func (f *managementRepositoryFake) GetProject(context.Context, uint64, uint64) (p.Project, error) {
	if len(f.projects) == 0 {
		return p.Project{}, ErrNotFound
	}
	return f.projects[0], nil
}

func (f *managementRepositoryFake) ListVersions(context.Context, uint64, uint64) ([]p.ProjectVersion, error) {
	return f.versions, nil
}

func (f *managementRepositoryFake) GetVersionJob(_ context.Context, scope p.Scope) (p.VersionJob, error) {
	f.scope = scope
	return p.VersionJob{Version: f.versions[0], Job: f.job}, nil
}

func TestStage61AQueryServiceReusesRepositoryReads(t *testing.T) {
	repo := &managementRepositoryFake{
		projects: []p.Project{{ProjectID: 9, OwnerID: 7, Name: "project"}},
		versions: []p.ProjectVersion{{ProjectID: 9, VersionID: 11, VersionNo: 1, Status: p.Ready}},
		job:      p.ImportJob{JobID: 13, ProjectID: 9, VersionID: 11, Status: p.JobSucceeded, Phase: p.JobPhaseIndex},
	}
	service, err := NewQueryService(repo)
	if err != nil {
		t.Fatal(err)
	}
	projects, err := service.ListProjects(context.Background(), 7)
	if err != nil || len(projects) != 1 || projects[0].ProjectID != 9 {
		t.Fatalf("projects=%+v err=%v", projects, err)
	}
	versions, err := service.ListVersions(context.Background(), 7, 9)
	if err != nil || len(versions) != 1 || versions[0].VersionID != 11 {
		t.Fatalf("versions=%+v err=%v", versions, err)
	}
	details, err := service.GetVersion(context.Background(), 7, 9, 11)
	if err != nil || details.Version.Status != p.Ready || details.Job.Status != p.JobSucceeded {
		t.Fatalf("details=%+v err=%v", details, err)
	}
	if repo.scope != (p.Scope{OwnerID: 7, ProjectID: 9, VersionID: 11}) {
		t.Fatalf("untrusted scope forwarded: %+v", repo.scope)
	}
}

func TestStage61AQueryServiceRejectsInvalidInputs(t *testing.T) {
	if _, err := NewQueryService(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil repository: %v", err)
	}
	service, _ := NewQueryService(&managementRepositoryFake{})
	if _, err := service.ListProjects(context.Background(), 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner: %v", err)
	}
	if _, err := service.GetProject(context.Background(), 7, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("project: %v", err)
	}
	if _, err := service.GetVersion(context.Background(), 7, 9, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("version: %v", err)
	}
}
