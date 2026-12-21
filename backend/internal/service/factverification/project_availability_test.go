package factverification

import (
	"context"
	"errors"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	project "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
)

type projectAvailabilityFixture struct {
	version    project.ProjectVersion
	build      project.IndexBuild
	versionErr error
	buildErr   error
}

func (f projectAvailabilityFixture) GetReadyVersion(_ context.Context, _ project.Scope) (project.ProjectVersion, error) {
	return f.version, f.versionErr
}

func (f projectAvailabilityFixture) ResolveFixtureIndex(_ context.Context, _ project.Scope) (project.IndexBuild, error) {
	return f.build, f.buildErr
}

func validProjectFixture(t *testing.T) (projectAvailabilityFixture, fv.TrustedProjectBinding) {
	t.Helper()
	scope := project.Scope{OwnerID: 7, ProjectID: 11, VersionID: 13}
	buildID := project.HashBytes([]byte("stage51-build"))
	manifest := project.HashBytes([]byte("stage51-manifest"))
	binding := fv.TrustedProjectBinding{
		OwnerID: scope.OwnerID, ProjectID: scope.ProjectID, VersionID: scope.VersionID,
		SnapshotBuildID: string(buildID), SnapshotManifestHash: string(manifest), Fixture: true,
	}
	fixture := projectAvailabilityFixture{
		version: project.ProjectVersion{VersionID: scope.VersionID, ProjectID: scope.ProjectID, Status: project.Ready, ManifestHash: &manifest},
		build: project.IndexBuild{
			Scope: scope, BuildID: buildID, ManifestHash: manifest,
			Target: project.IndexTarget{Name: "stage51-fixture", Fixture: true},
		},
	}
	return fixture, binding
}

func TestProjectAvailabilityReusesTrustedReadySnapshot(t *testing.T) {
	fixture, binding := validProjectFixture(t)
	got := CheckPrivateProjectAvailability(context.Background(), fixture, binding)
	if got.Status != fv.ProjectAvailable || got.Project != binding {
		t.Fatal("valid trusted fixture not available", got)
	}
	for _, tc := range []struct {
		name   string
		change func(*projectAvailabilityFixture, *fv.TrustedProjectBinding)
		status fv.ProjectAvailabilityStatus
	}{
		{"unbound", func(_ *projectAvailabilityFixture, b *fv.TrustedProjectBinding) { *b = fv.TrustedProjectBinding{} }, fv.ProjectUnbound},
		{"not_fixture", func(_ *projectAvailabilityFixture, b *fv.TrustedProjectBinding) { b.Fixture = false }, fv.ProjectNotChecked},
		{"not_ready", func(f *projectAvailabilityFixture, _ *fv.TrustedProjectBinding) { f.versionErr = repo.ErrNotReady }, fv.ProjectNotReady},
		{"unauthorized_or_missing", func(f *projectAvailabilityFixture, _ *fv.TrustedProjectBinding) { f.versionErr = repo.ErrNotFound }, fv.ProjectUnauthorized},
		{"check_failed", func(f *projectAvailabilityFixture, _ *fv.TrustedProjectBinding) { f.buildErr = errors.New("synthetic") }, fv.ProjectCheckFailed},
		{"cross_version", func(_ *projectAvailabilityFixture, b *fv.TrustedProjectBinding) { b.VersionID++ }, fv.ProjectVersionMismatch},
		{"snapshot_mismatch", func(_ *projectAvailabilityFixture, b *fv.TrustedProjectBinding) {
			b.SnapshotManifestHash = string(project.HashBytes([]byte("other")))
		}, fv.ProjectVersionMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture
			b := binding
			tc.change(&f, &b)
			got := CheckPrivateProjectAvailability(context.Background(), f, b)
			if got.Status != tc.status {
				t.Fatalf("status=%s want %s", got.Status, tc.status)
			}
		})
	}
}
