package project

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	projectapi "ai-eino-interview-agent/api/model/project"
	"ai-eino-interview-agent/api/response"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/middleware"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app"
)

var management = struct {
	sync.RWMutex
	service *projectservice.QueryService
	upload  Uploader
}{}

// ConfigureManagement explicitly enables the Stage6.1A read API. Main does not
// call this function, so project management remains disabled by default.
func ConfigureManagement(service *projectservice.QueryService) {
	management.Lock()
	management.service = service
	management.Unlock()
}

func ConfigureUpload(service Uploader) {
	management.Lock()
	management.upload = service
	management.Unlock()
}

func currentManagement() *projectservice.QueryService {
	management.RLock()
	defer management.RUnlock()
	return management.service
}

func currentUpload() Uploader {
	management.RLock()
	defer management.RUnlock()
	return management.upload
}

func ListProjects(ctx context.Context, c *app.RequestContext) {
	ownerID := middleware.GetUserID(c)
	if ownerID == 0 {
		response.Unauthorized(ctx, c, "Authorization token is required")
		return
	}
	service := currentManagement()
	if service == nil {
		response.Error(ctx, c, 503, "Project management is not enabled")
		return
	}
	projects, err := service.ListProjects(ctx, uint64(ownerID))
	if err != nil {
		writeQueryError(ctx, c, err)
		return
	}
	data := make([]*projectapi.ProjectDTO, 0, len(projects))
	for _, project := range projects {
		value := projectDTO(project)
		data = append(data, &value)
	}
	response.Success(ctx, c, &projectapi.ListProjectsResponse{Projects: data})
}

func GetProject(ctx context.Context, c *app.RequestContext) {
	projectID, ok := pathID(ctx, c, "id")
	if !ok {
		return
	}
	ownerID, service, ok := authenticatedManagement(ctx, c)
	if !ok {
		return
	}
	project, err := service.GetProject(ctx, ownerID, projectID)
	if err != nil {
		writeQueryError(ctx, c, err)
		return
	}
	response.Success(ctx, c, &projectapi.GetProjectResponse{Project: projectDTO(project)})
}

func ListProjectVersions(ctx context.Context, c *app.RequestContext) {
	projectID, ok := pathID(ctx, c, "id")
	if !ok {
		return
	}
	ownerID, service, ok := authenticatedManagement(ctx, c)
	if !ok {
		return
	}
	versions, err := service.ListVersions(ctx, ownerID, projectID)
	if err != nil {
		writeQueryError(ctx, c, err)
		return
	}
	data := make([]*projectapi.ProjectVersionDTO, 0, len(versions))
	for _, version := range versions {
		value := versionDTO(version)
		data = append(data, &value)
	}
	response.Success(ctx, c, &projectapi.ListProjectVersionsResponse{Versions: data})
}

func GetProjectVersion(ctx context.Context, c *app.RequestContext) {
	projectID, ok := pathID(ctx, c, "id")
	if !ok {
		return
	}
	versionID, ok := pathID(ctx, c, "vid")
	if !ok {
		return
	}
	ownerID, service, ok := authenticatedManagement(ctx, c)
	if !ok {
		return
	}
	details, err := service.GetVersion(ctx, ownerID, projectID, versionID)
	if err != nil {
		writeQueryError(ctx, c, err)
		return
	}
	response.Success(ctx, c, &projectapi.GetProjectVersionResponse{
		ProjectID: strconv.FormatUint(projectID, 10),
		Version:   versionDTO(details.Version),
		Job:       jobDTO(details.Job),
		Stats:     statsDTO(details.Version.Counts),
	})
}

func authenticatedManagement(ctx context.Context, c *app.RequestContext) (uint64, *projectservice.QueryService, bool) {
	ownerID := middleware.GetUserID(c)
	if ownerID == 0 {
		response.Unauthorized(ctx, c, "Authorization token is required")
		return 0, nil, false
	}
	service := currentManagement()
	if service == nil {
		response.Error(ctx, c, 503, "Project management is not enabled")
		return 0, nil, false
	}
	return uint64(ownerID), service, true
}

func pathID(ctx context.Context, c *app.RequestContext, name string) (uint64, bool) {
	raw := string(c.Param(name))
	if raw == "" {
		response.BadRequest(ctx, c, "Invalid project or version identifier")
		return 0, false
	}
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			response.BadRequest(ctx, c, "Invalid project or version identifier")
			return 0, false
		}
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		response.BadRequest(ctx, c, "Invalid project or version identifier")
		return 0, false
	}
	return id, true
}

func writeQueryError(ctx context.Context, c *app.RequestContext, err error) {
	switch {
	case errors.Is(err, projectservice.ErrInvalid):
		response.BadRequest(ctx, c, "Invalid project or version identifier")
	case errors.Is(err, projectservice.ErrNotFound):
		response.NotFound(ctx, c, "Project not found")
	default:
		response.InternalServerError(ctx, c, "Project service unavailable")
	}
}

func projectDTO(project p.Project) projectapi.ProjectDTO {
	out := projectapi.ProjectDTO{
		ProjectID: strconv.FormatUint(project.ProjectID, 10),
		Name:      project.Name,
		CreatedAt: timestamp(project.CreatedAt),
		UpdatedAt: timestamp(project.UpdatedAt),
	}
	if project.ActiveVersionID != nil {
		value := strconv.FormatUint(*project.ActiveVersionID, 10)
		out.ActiveVersionID = &value
	}
	return out
}

func versionDTO(version p.ProjectVersion) projectapi.ProjectVersionDTO {
	out := projectapi.ProjectVersionDTO{
		ProjectID:     strconv.FormatUint(version.ProjectID, 10),
		VersionID:     strconv.FormatUint(version.VersionID, 10),
		VersionNo:     strconv.FormatUint(version.VersionNo, 10),
		VersionStatus: string(version.Status),
		CreatedAt:     timestamp(version.CreatedAt),
	}
	if version.ReadyAt != nil {
		value := timestamp(*version.ReadyAt)
		out.ReadyAt = &value
	}
	return out
}

func jobDTO(job p.ImportJob) projectapi.ImportJobDTO {
	out := projectapi.ImportJobDTO{
		JobID:  strconv.FormatUint(job.JobID, 10),
		Status: string(job.Status),
		Phase:  job.Phase,
	}
	if job.Status == p.JobFailed {
		value := "import_failed"
		out.FailureCode = &value
	}
	return out
}

func statsDTO(raw []byte) *projectapi.ProjectImportStatsDTO {
	if len(raw) == 0 {
		return nil
	}
	var stats struct {
		IncludedCount int
		ExcludedCount int
		IncludedBytes uint64
	}
	if json.Unmarshal(raw, &stats) != nil {
		return nil
	}
	return &projectapi.ProjectImportStatsDTO{
		IncludedCount: strconv.Itoa(stats.IncludedCount),
		ExcludedCount: strconv.Itoa(stats.ExcludedCount),
		IncludedBytes: strconv.FormatUint(stats.IncludedBytes, 10),
	}
}

func timestamp(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}
