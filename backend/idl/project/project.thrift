namespace go project

// Project and import management API. ZIP files are submitted as multipart
// form data and persisted through the existing source submission service.

struct ProjectDTO {
    1: required string project_id
    2: required string name
    3: optional string active_version_id
    4: required string created_at
    5: required string updated_at
}

struct ProjectVersionDTO {
    1: required string project_id
    2: required string version_id
    3: required string version_no
    4: required string version_status
    5: required string created_at
    6: optional string ready_at
}

struct ImportJobDTO {
    1: required string job_id
    2: required string status
    3: required string phase
    4: optional string failure_code
}

struct ProjectImportStatsDTO {
    1: required string included_count
    2: required string excluded_count
    3: required string included_bytes
}

struct CreateProjectRequest {
    1: required string file (api.form="file")
    2: required string name (api.form="name")
    3: optional string request_key (api.form="request_key")
    4: optional bool external_model_consent (api.form="external_model_consent")
}

struct CreateProjectVersionRequest {
    1: required string project_id (api.path="id")
    2: required string file (api.form="file")
    3: optional string request_key (api.form="request_key")
    4: optional bool external_model_consent (api.form="external_model_consent")
}

struct SubmissionResultDTO {
    1: required string project_id
    2: required string version_id
    3: required string version_no
    4: required string job_id
    5: required string version_status
    6: required string job_status
    7: required bool reused
    8: optional ProjectImportStatsDTO stats
}

struct ListProjectsRequest {
}

struct ListProjectsResponse {
    1: required list<ProjectDTO> projects
}

struct GetProjectRequest {
    1: required string project_id (api.path="id")
}

struct GetProjectResponse {
    1: required ProjectDTO project
}

struct ListProjectVersionsRequest {
    1: required string project_id (api.path="id")
}

struct ListProjectVersionsResponse {
    1: required list<ProjectVersionDTO> versions
}

struct GetProjectVersionRequest {
    1: required string project_id (api.path="id")
    2: required string version_id (api.path="vid")
}

struct GetProjectVersionResponse {
    1: required string project_id
    2: required ProjectVersionDTO version
    3: required ImportJobDTO job
    4: optional ProjectImportStatsDTO stats
}

service ProjectService {
    SubmissionResultDTO CreateProject(1: CreateProjectRequest request) (
        api.post="/api/projects",
        api.category="projects",
        api.gen_path="projects"
    )

    ListProjectsResponse ListProjects(1: ListProjectsRequest request) (
        api.get="/api/projects",
        api.category="projects",
        api.gen_path="projects"
    )

    GetProjectResponse GetProject(1: GetProjectRequest request) (
        api.get="/api/projects/:id",
        api.category="projects",
        api.gen_path="projects"
    )

    SubmissionResultDTO CreateProjectVersion(1: CreateProjectVersionRequest request) (
        api.post="/api/projects/:id/versions",
        api.category="projects",
        api.gen_path="projects"
    )

    ListProjectVersionsResponse ListProjectVersions(1: ListProjectVersionsRequest request) (
        api.get="/api/projects/:id/versions",
        api.category="projects",
        api.gen_path="projects"
    )

    GetProjectVersionResponse GetProjectVersion(1: GetProjectVersionRequest request) (
        api.get="/api/projects/:id/versions/:vid",
        api.category="projects",
        api.gen_path="projects"
    )
}
