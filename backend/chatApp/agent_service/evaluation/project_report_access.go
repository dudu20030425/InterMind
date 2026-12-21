package evaluation

import (
	"context"

	"ai-eino-interview-agent/chatApp/agent_service/reporting"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/internal/repository"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"
)

func currentProjectReportAccess() reporting.ProjectAccessFunc {
	repository, err := projectrepo.New(repository.GetDB())
	if err != nil {
		return func(context.Context, uint, fv.TrustedProjectBinding) bool { return false }
	}
	resolver, err := projectservice.NewInterviewBindingResolver(repository)
	if err != nil {
		return func(context.Context, uint, fv.TrustedProjectBinding) bool { return false }
	}
	return func(ctx context.Context, user uint, expected fv.TrustedProjectBinding) bool {
		binding, resolveErr := resolver.ResolveVersion(
			ctx, uint64(user), expected.ProjectID, expected.VersionID,
		)
		return resolveErr == nil && binding != nil &&
			binding.OwnerID == uint64(user) &&
			binding.ProjectID == expected.ProjectID &&
			binding.VersionID == expected.VersionID &&
			binding.SnapshotBuildID == expected.SnapshotBuildID &&
			binding.SnapshotManifestHash == expected.SnapshotManifestHash &&
			binding.Fixture == expected.Fixture
	}
}
