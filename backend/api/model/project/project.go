// Stage6.1A/B contract models. The IDL source is idl/project/project.thrift.
// This file is maintained manually because hz v0.9.7 is unavailable locally;
// it is not represented as generator output.
package project

type ProjectDTO struct {
	ProjectID       string  `json:"project_id" thrift:"project_id,1,required"`
	Name            string  `json:"name" thrift:"name,2,required"`
	ActiveVersionID *string `json:"active_version_id,omitempty" thrift:"active_version_id,3,optional"`
	CreatedAt       string  `json:"created_at" thrift:"created_at,4,required"`
	UpdatedAt       string  `json:"updated_at" thrift:"updated_at,5,required"`
}

type ProjectVersionDTO struct {
	ProjectID     string  `json:"project_id" thrift:"project_id,1,required"`
	VersionID     string  `json:"version_id" thrift:"version_id,2,required"`
	VersionNo     string  `json:"version_no" thrift:"version_no,3,required"`
	VersionStatus string  `json:"version_status" thrift:"version_status,4,required"`
	CreatedAt     string  `json:"created_at" thrift:"created_at,5,required"`
	ReadyAt       *string `json:"ready_at,omitempty" thrift:"ready_at,6,optional"`
}

type ImportJobDTO struct {
	JobID       string  `json:"job_id" thrift:"job_id,1,required"`
	Status      string  `json:"status" thrift:"status,2,required"`
	Phase       string  `json:"phase" thrift:"phase,3,required"`
	FailureCode *string `json:"failure_code,omitempty" thrift:"failure_code,4,optional"`
}

type ProjectImportStatsDTO struct {
	IncludedCount string `json:"included_count" thrift:"included_count,1,required"`
	ExcludedCount string `json:"excluded_count" thrift:"excluded_count,2,required"`
	IncludedBytes string `json:"included_bytes" thrift:"included_bytes,3,required"`
}

type CreateProjectRequest struct {
	File                 string  `form:"file,required" json:"file" thrift:"file,1,required"`
	Name                 string  `form:"name,required" json:"name" thrift:"name,2,required"`
	RequestKey           *string `form:"request_key" json:"request_key,omitempty" thrift:"request_key,3,optional"`
	ExternalModelConsent *bool   `form:"external_model_consent" json:"external_model_consent,omitempty" thrift:"external_model_consent,4,optional"`
}

type CreateProjectVersionRequest struct {
	ProjectID            string  `path:"id,required" form:"project_id" json:"project_id" thrift:"project_id,1,required"`
	File                 string  `form:"file,required" json:"file" thrift:"file,2,required"`
	RequestKey           *string `form:"request_key" json:"request_key,omitempty" thrift:"request_key,3,optional"`
	ExternalModelConsent *bool   `form:"external_model_consent" json:"external_model_consent,omitempty" thrift:"external_model_consent,4,optional"`
}

type SubmissionResultDTO struct {
	ProjectID     string                 `json:"project_id" thrift:"project_id,1,required"`
	VersionID     string                 `json:"version_id" thrift:"version_id,2,required"`
	VersionNo     string                 `json:"version_no" thrift:"version_no,3,required"`
	JobID         string                 `json:"job_id" thrift:"job_id,4,required"`
	VersionStatus string                 `json:"version_status" thrift:"version_status,5,required"`
	JobStatus     string                 `json:"job_status" thrift:"job_status,6,required"`
	Reused        bool                   `json:"reused" thrift:"reused,7,required"`
	Stats         *ProjectImportStatsDTO `json:"stats,omitempty" thrift:"stats,8,optional"`
}

type CreateProjectResponse = SubmissionResultDTO
type CreateProjectVersionResponse = SubmissionResultDTO

type ListProjectsRequest struct{}

type ListProjectsResponse struct {
	Projects []*ProjectDTO `json:"projects" thrift:"projects,1,required"`
}

type GetProjectRequest struct {
	ProjectID string `path:"id,required" json:"project_id" thrift:"project_id,1,required"`
}

type GetProjectResponse struct {
	Project ProjectDTO `json:"project" thrift:"project,1,required"`
}

type ListProjectVersionsRequest struct {
	ProjectID string `path:"id,required" json:"project_id" thrift:"project_id,1,required"`
}

type ListProjectVersionsResponse struct {
	Versions []*ProjectVersionDTO `json:"versions" thrift:"versions,1,required"`
}

type GetProjectVersionRequest struct {
	ProjectID string `path:"id,required" json:"project_id" thrift:"project_id,1,required"`
	VersionID string `path:"vid,required" json:"version_id" thrift:"version_id,2,required"`
}

type GetProjectVersionResponse struct {
	ProjectID string                 `json:"project_id" thrift:"project_id,1,required"`
	Version   ProjectVersionDTO      `json:"version" thrift:"version,2,required"`
	Job       ImportJobDTO           `json:"job" thrift:"job,3,required"`
	Stats     *ProjectImportStatsDTO `json:"stats,omitempty" thrift:"stats,4,optional"`
}
