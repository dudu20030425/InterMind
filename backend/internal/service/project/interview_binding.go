package project

import (
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"context"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
)

// InterviewBindingRepository exposes the existing authorized version read and
// published fixture-index resolution without duplicating Stage6.1 checks.
type InterviewBindingRepository interface {
	GetVersionJob(context.Context, p.Scope) (p.VersionJob, error)
	ResolveFixtureIndex(context.Context, p.Scope) (p.IndexBuild, error)
}

type ownedVersionRepository interface {
	GetVersionJob(context.Context, p.Scope) (p.VersionJob, error)
}

type InterviewBindingResolver struct {
	repository ownedVersionRepository
	resolve    func(context.Context, p.Scope) (p.IndexBuild, error)
	local      *privateindex.LocalProduction
}

func NewInterviewBindingResolver(repository InterviewBindingRepository) (*InterviewBindingResolver, error) {
	if repository == nil {
		return nil, ErrInvalid
	}
	return &InterviewBindingResolver{repository: repository, resolve: repository.ResolveFixtureIndex}, nil
}

func NewLocalInterviewBindingResolver(r *repository.MySQL, index *privateindex.LocalProduction) (*InterviewBindingResolver, error) {
	if r == nil {
		return nil, p.ErrInvalid
	}
	reg := index.Registration()
	if err := index.CheckUse(reg.Target, reg.Embedding, true); err != nil {
		return nil, err
	}
	return &InterviewBindingResolver{repository: r, local: index, resolve: func(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
		return r.ResolveLocalProductionIndex(ctx, s, index)
	}}, nil
}

func (s *InterviewBindingResolver) ResolveVersion(
	ctx context.Context,
	ownerID, projectID, versionID uint64,
) (*fv.TrustedProjectBinding, error) {
	if s == nil || s.repository == nil || ctx == nil || ownerID == 0 || projectID == 0 || versionID == 0 {
		return nil, ErrInvalid
	}
	scope := p.Scope{OwnerID: ownerID, ProjectID: projectID, VersionID: versionID}
	snapshot, err := s.repository.GetVersionJob(ctx, scope)
	if err != nil {
		return nil, err
	}
	if snapshot.Version.ProjectID != projectID || snapshot.Version.VersionID != versionID ||
		snapshot.Job.OwnerID != ownerID || snapshot.Job.ProjectID != projectID ||
		snapshot.Job.VersionID != versionID {
		return nil, repository.ErrNotFound
	}
	if snapshot.Version.Status != p.Ready {
		return nil, repository.ErrNotReady
	}
	if snapshot.Job.Status != p.JobSucceeded {
		return nil, repository.ErrNotReady
	}
	build, err := s.resolve(ctx, scope)
	if err != nil {
		return nil, err
	}
	if build.Scope != scope || !build.BuildID.Valid() || !build.ManifestHash.Valid() {
		return nil, p.ErrProductionIndexDisabled
	}
	mode := ""
	if s.local != nil {
		if err := s.local.CheckUse(build.Target, build.Embedding, snapshot.Version.ExternalModelConsent); err != nil {
			return nil, err
		}
		mode = fv.LocalProjectBindingV1
	} else if !build.Target.Fixture || p.CheckEmbeddingUse(build.Embedding, false) != nil {
		return nil, p.ErrProductionIndexDisabled
	}
	binding := &fv.TrustedProjectBinding{
		OwnerID:              ownerID,
		ProjectID:            projectID,
		VersionID:            versionID,
		SnapshotBuildID:      string(build.BuildID),
		SnapshotManifestHash: string(build.ManifestHash),
		Fixture:              s.local == nil,
		Mode:                 mode,
	}
	if err := binding.Validate(); err != nil {
		return nil, repository.ErrNotFound
	}
	return binding, nil
}
