package project

import (
	"context"
	"errors"

	p "ai-eino-interview-agent/internal/domain/project"
	repository "ai-eino-interview-agent/internal/repository/project"
)

var (
	ErrInvalid     = p.ErrInvalid
	ErrNotFound    = repository.ErrNotFound
	ErrConflict    = repository.ErrConflict
	ErrBusy        = repository.ErrBusy
	ErrUnavailable = errors.New("project service unavailable")
)

// ManagementRepository is the read-only subset needed by the project
// management API. The production implementation is repository/project.MySQL.
type ManagementRepository interface {
	ListProjects(context.Context, uint64) ([]p.Project, error)
	GetProject(context.Context, uint64, uint64) (p.Project, error)
	ListVersions(context.Context, uint64, uint64) ([]p.ProjectVersion, error)
	GetVersionJob(context.Context, p.Scope) (p.VersionJob, error)
}

type QueryService struct {
	repository ManagementRepository
}

type VersionDetails struct {
	Version p.ProjectVersion
	Job     p.ImportJob
}

func NewQueryService(repository ManagementRepository) (*QueryService, error) {
	if repository == nil {
		return nil, ErrInvalid
	}
	return &QueryService{repository: repository}, nil
}

func (s *QueryService) ListProjects(ctx context.Context, ownerID uint64) ([]p.Project, error) {
	if s == nil || s.repository == nil || ownerID == 0 {
		return nil, ErrInvalid
	}
	return s.repository.ListProjects(ctx, ownerID)
}

func (s *QueryService) GetProject(ctx context.Context, ownerID, projectID uint64) (p.Project, error) {
	if s == nil || s.repository == nil || ownerID == 0 || projectID == 0 {
		return p.Project{}, ErrInvalid
	}
	return s.repository.GetProject(ctx, ownerID, projectID)
}

func (s *QueryService) ListVersions(ctx context.Context, ownerID, projectID uint64) ([]p.ProjectVersion, error) {
	if s == nil || s.repository == nil || ownerID == 0 || projectID == 0 {
		return nil, ErrInvalid
	}
	return s.repository.ListVersions(ctx, ownerID, projectID)
}

func (s *QueryService) GetVersion(ctx context.Context, ownerID, projectID, versionID uint64) (VersionDetails, error) {
	if s == nil || s.repository == nil || ownerID == 0 || projectID == 0 || versionID == 0 {
		return VersionDetails{}, ErrInvalid
	}
	scope := p.Scope{OwnerID: ownerID, ProjectID: projectID, VersionID: versionID}
	snapshot, err := s.repository.GetVersionJob(ctx, scope)
	if err != nil {
		return VersionDetails{}, err
	}
	return VersionDetails{Version: snapshot.Version, Job: snapshot.Job}, nil
}
