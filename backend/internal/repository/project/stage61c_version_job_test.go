package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"testing"
)

func TestStage61CVersionJobUsesOneRepositoryStatement(t *testing.T) {
	r := NewOfflineRepositoryForTest(t)
	project, err := r.CreateProject(context.Background(), 7, "single snapshot")
	if err != nil {
		t.Fatal(err)
	}
	version, err := r.CreateVersion(context.Background(), 7, project.ProjectID, 1)
	if err != nil {
		t.Fatal(err)
	}
	scope := p.Scope{OwnerID: 7, ProjectID: project.ProjectID, VersionID: version.VersionID}
	job, err := r.CreateJob(context.Background(), scope, nil, p.HashBytes([]byte("request")))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.GetVersionJob(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Version.VersionID != version.VersionID || snapshot.Version.Status != p.Pending ||
		snapshot.Job.JobID != job.JobID || snapshot.Job.Status != p.JobPending ||
		snapshot.Job.OwnerID != 7 || snapshot.Job.ProjectID != project.ProjectID || snapshot.Job.VersionID != version.VersionID {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	if got := QueryCountForTest(r, "JOIN `opt2_import_jobs` AS j"); got != 1 {
		t.Fatalf("joined statement count=%d", got)
	}
}
