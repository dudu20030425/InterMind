// Package factverification adapts trusted Stage2-4 project context to the
// Opt2 fact-verification availability contract. It does not execute retrieval,
// persist state, expose a handler or define a second authorization system.
package factverification

import (
	"context"
	"errors"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	project "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
)

// ReadyProjectReader reuses the existing Stage2/3 READY-version and fixture
// snapshot boundaries. It is a narrow adapter seam for future composition.
type ReadyProjectReader interface {
	GetReadyVersion(context.Context, project.Scope) (project.ProjectVersion, error)
	ResolveFixtureIndex(context.Context, project.Scope) (project.IndexBuild, error)
}

// CheckPrivateProjectAvailability adapts a trusted interview binding to
// existing project reads. It creates no database state and never falls back
// from an unavailable private scope to public verification. Production private
// retrieval remains disabled, so non-fixture input is explicitly not checked.
func CheckPrivateProjectAvailability(ctx context.Context, reads ReadyProjectReader, binding fv.TrustedProjectBinding) fv.PrivateProjectAvailability {
	out := fv.PrivateProjectAvailability{Status: fv.ProjectCheckFailed, Project: binding}
	if binding.OwnerID == 0 && binding.ProjectID == 0 && binding.VersionID == 0 {
		out.Status = fv.ProjectUnbound
		return out
	}
	if ctx == nil || ctx.Err() != nil || reads == nil ||
		binding.OwnerID == 0 || binding.ProjectID == 0 || binding.VersionID == 0 ||
		!project.Hash(binding.SnapshotBuildID).Valid() || !project.Hash(binding.SnapshotManifestHash).Valid() {
		out.Status = fv.ProjectVersionMismatch
		return out
	}
	if !binding.Fixture {
		out.Status = fv.ProjectNotChecked
		return out
	}
	scope := project.Scope{OwnerID: binding.OwnerID, ProjectID: binding.ProjectID, VersionID: binding.VersionID}
	version, err := reads.GetReadyVersion(ctx, scope)
	if err != nil {
		out.Status = projectReadStatus(err)
		return out
	}
	build, err := reads.ResolveFixtureIndex(ctx, scope)
	if err != nil {
		out.Status = projectReadStatus(err)
		return out
	}
	if version.VersionID != scope.VersionID || version.ProjectID != scope.ProjectID ||
		version.Status != project.Ready || version.DeletedAt != nil ||
		version.ManifestHash == nil || !version.ManifestHash.Valid() ||
		string(*version.ManifestHash) != binding.SnapshotManifestHash ||
		build.Scope != scope || !build.BuildID.Valid() || !build.ManifestHash.Valid() ||
		string(build.BuildID) != binding.SnapshotBuildID ||
		string(build.ManifestHash) != binding.SnapshotManifestHash ||
		!build.Target.Fixture {
		out.Status = fv.ProjectVersionMismatch
		return out
	}
	out.Status = fv.ProjectAvailable
	return out
}

func projectReadStatus(err error) fv.ProjectAvailabilityStatus {
	switch {
	case errors.Is(err, repo.ErrNotReady):
		return fv.ProjectNotReady
	case errors.Is(err, repo.ErrNotFound):
		return fv.ProjectUnauthorized
	default:
		return fv.ProjectCheckFailed
	}
}
