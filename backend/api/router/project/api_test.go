package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	handler "ai-eino-interview-agent/api/handler/project"
	projectapi "ai-eino-interview-agent/api/model/project"
	"ai-eino-interview-agent/api/router"
	interviewrouter "ai-eino-interview-agent/api/router/interview"
	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	appmiddleware "ai-eino-interview-agent/internal/middleware"
	repository "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

type responseEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type queryRepositoryFake struct {
	projects map[uint64]p.Project
	versions map[uint64][]p.ProjectVersion
	jobs     map[string]p.ImportJob
	reads    int
	readErr  error
}

func newQueryRepositoryFake() *queryRepositoryFake {
	return &queryRepositoryFake{
		projects: map[uint64]p.Project{},
		versions: map[uint64][]p.ProjectVersion{},
		jobs:     map[string]p.ImportJob{},
	}
}

func (f *queryRepositoryFake) ListProjects(_ context.Context, owner uint64) ([]p.Project, error) {
	f.reads++
	if f.readErr != nil {
		return nil, f.readErr
	}
	out := make([]p.Project, 0)
	for _, project := range f.projects {
		if project.OwnerID == owner {
			out = append(out, project)
		}
	}
	return out, nil
}

func (f *queryRepositoryFake) GetProject(_ context.Context, owner, projectID uint64) (p.Project, error) {
	f.reads++
	if f.readErr != nil {
		return p.Project{}, f.readErr
	}
	project, ok := f.projects[projectID]
	if !ok || project.OwnerID != owner {
		return p.Project{}, repository.ErrNotFound
	}
	return project, nil
}

func (f *queryRepositoryFake) ListVersions(_ context.Context, owner, projectID uint64) ([]p.ProjectVersion, error) {
	f.reads++
	project, ok := f.projects[projectID]
	if !ok || project.OwnerID != owner {
		return nil, repository.ErrNotFound
	}
	return append([]p.ProjectVersion(nil), f.versions[projectID]...), nil
}

func (f *queryRepositoryFake) GetVersionJob(_ context.Context, scope p.Scope) (p.VersionJob, error) {
	f.reads++
	project, ok := f.projects[scope.ProjectID]
	if !ok || project.OwnerID != scope.OwnerID {
		return p.VersionJob{}, repository.ErrNotFound
	}
	for _, version := range f.versions[scope.ProjectID] {
		if version.VersionID == scope.VersionID {
			key := strconv.FormatUint(scope.ProjectID, 10) + ":" + strconv.FormatUint(scope.VersionID, 10)
			job, ok := f.jobs[key]
			if !ok || job.OwnerID != 0 && job.OwnerID != scope.OwnerID || job.ProjectID != scope.ProjectID || job.VersionID != scope.VersionID {
				return p.VersionJob{}, repository.ErrNotFound
			}
			return p.VersionJob{Version: version, Job: job}, nil
		}
	}
	return p.VersionJob{}, repository.ErrNotFound
}

func TestStage61AHTTPProjectQueryContractAndIsolation(t *testing.T) {
	const (
		ownerA   uint = 7
		ownerB   uint = 8
		ownerC   uint = 9
		projectA      = uint64(math.MaxUint64 - 9)
		projectB      = uint64(math.MaxUint64 - 19)
		projectC      = uint64(math.MaxUint64 - 29)
	)
	now := time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC)
	active := projectA - 1
	repo := newQueryRepositoryFake()
	repo.projects[projectA] = p.Project{ProjectID: projectA, OwnerID: uint64(ownerA), Name: "A", ActiveVersionID: &active, CreatedAt: now, UpdatedAt: now}
	repo.projects[projectB] = p.Project{ProjectID: projectB, OwnerID: uint64(ownerB), Name: "B", CreatedAt: now, UpdatedAt: now}
	repo.projects[projectC] = p.Project{ProjectID: projectC, OwnerID: uint64(ownerA), Name: "empty", CreatedAt: now, UpdatedAt: now}
	statuses := []struct {
		version p.VersionStatus
		job     p.JobStatus
		phase   string
	}{
		{p.Pending, p.JobPending, p.JobPhasePending},
		{p.Processing, p.JobRunning, p.JobPhaseParse},
		{p.Ready, p.JobSucceeded, p.JobPhaseIndex},
		{p.Failed, p.JobFailed, p.JobPhaseIndex},
	}
	readyAt := now.Add(time.Minute)
	for index, state := range statuses {
		versionID := active - uint64(index)
		version := p.ProjectVersion{
			ProjectID: projectA, VersionID: versionID, VersionNo: uint64(index + 1),
			Status: state.version, CreatedAt: now,
		}
		if state.version == p.Ready {
			version.ReadyAt = &readyAt
			version.Counts = []byte(`{"IncludedCount":2,"ExcludedCount":1,"IncludedBytes":12345678901234567890,"Diagnostics":"never-return"}`)
		}
		repo.versions[projectA] = append(repo.versions[projectA], version)
		repo.jobs[strconv.FormatUint(projectA, 10)+":"+strconv.FormatUint(versionID, 10)] = p.ImportJob{
			JobID: versionID - 1, ProjectID: projectA, VersionID: versionID,
			Status: state.job, Phase: state.phase, LeaseToken: stringPtr("private-lease"),
		}
	}
	repo.versions[projectB] = []p.ProjectVersion{{
		ProjectID: projectB, VersionID: projectB - 1, VersionNo: 1, Status: p.Ready, CreatedAt: now,
	}}
	repo.jobs[strconv.FormatUint(projectB, 10)+":"+strconv.FormatUint(projectB-1, 10)] = p.ImportJob{
		JobID: projectB - 2, ProjectID: projectB, VersionID: projectB - 1, Status: p.JobSucceeded, Phase: p.JobPhaseIndex,
	}
	service, err := projectservice.NewQueryService(repo)
	if err != nil {
		t.Fatal(err)
	}
	handler.ConfigureManagement(service)
	t.Cleanup(func() { handler.ConfigureManagement(nil) })
	config.Global.Security.JWTSecret = "stage61a-test-secret"
	config.Global.Security.JWTExpiration = "1h"
	tokenA := mustToken(t, ownerA, "a")
	tokenB := mustToken(t, ownerB, "b")
	tokenC := mustToken(t, ownerC, "c")
	h := testRouter()

	t.Run("six routes", func(t *testing.T) {
		want := map[string]bool{
			"POST /api/projects":                  false,
			"GET /api/projects":                   false,
			"GET /api/projects/:id":               false,
			"POST /api/projects/:id/versions":     false,
			"GET /api/projects/:id/versions":      false,
			"GET /api/projects/:id/versions/:vid": false,
		}
		for _, route := range h.Routes() {
			key := route.Method + " " + route.Path
			if _, ok := want[key]; ok {
				want[key] = true
			}
		}
		for route, seen := range want {
			if !seen {
				t.Errorf("route not registered: %s", route)
			}
		}
		existing := map[string]bool{}
		for _, route := range h.Routes() {
			existing[route.Method+" "+route.Path] = true
		}
		for _, route := range []string{
			"POST /api/user/login",
			"POST /api/resume/upload",
			"POST /api/mianshi/stream/start",
			"POST /api/prediction/start",
		} {
			if !existing[route] {
				t.Errorf("existing route not registered: %s", route)
			}
		}
	})

	t.Run("authentication and default disabled", func(t *testing.T) {
		status, body := perform(h, consts.MethodGet, "/api/projects", "")
		requireError(t, status, body, 401)
		handler.ConfigureManagement(nil)
		status, body = perform(h, consts.MethodGet, "/api/projects", tokenA)
		requireError(t, status, body, 503)
		status, body = perform(h, consts.MethodPost, "/api/projects", tokenA)
		requireError(t, status, body, 503)
		handler.ConfigureManagement(service)
	})

	t.Run("list and detail use trusted owner and string ids", func(t *testing.T) {
		status, body := perform(h, consts.MethodGet, "/api/projects", tokenA)
		requireStatus(t, status, body, 200)
		var list projectapi.ListProjectsResponse
		decodeData(t, body, &list)
		if len(list.Projects) != 2 || list.Projects[0].ProjectID == strconv.FormatUint(projectB, 10) {
			t.Fatalf("projects=%+v", list.Projects)
		}
		status, body = perform(h, consts.MethodGet, "/api/projects/"+strconv.FormatUint(projectA, 10), tokenA)
		requireStatus(t, status, body, 200)
		var detail projectapi.GetProjectResponse
		decodeData(t, body, &detail)
		if detail.Project.ProjectID != strconv.FormatUint(projectA, 10) ||
			detail.Project.ActiveVersionID == nil || *detail.Project.ActiveVersionID != strconv.FormatUint(active, 10) {
			t.Fatalf("project=%+v", detail.Project)
		}
		status, body = perform(h, consts.MethodGet, "/api/projects", tokenB)
		requireStatus(t, status, body, 200)
		decodeData(t, body, &list)
		if len(list.Projects) != 1 || list.Projects[0].ProjectID != strconv.FormatUint(projectB, 10) {
			t.Fatalf("owner B projects=%+v", list.Projects)
		}
		status, body = perform(h, consts.MethodGet, "/api/projects", tokenC)
		requireStatus(t, status, body, 200)
		decodeData(t, body, &list)
		if list.Projects == nil || len(list.Projects) != 0 {
			t.Fatalf("empty project list must be []: %s", body)
		}
	})

	t.Run("not found and invalid ids", func(t *testing.T) {
		statusA, bodyA := perform(h, consts.MethodGet, "/api/projects/"+strconv.FormatUint(projectB, 10), tokenA)
		statusMissing, bodyMissing := perform(h, consts.MethodGet, "/api/projects/999", tokenA)
		requireError(t, statusA, bodyA, 404)
		requireError(t, statusMissing, bodyMissing, 404)
		if !strings.EqualFold(string(bodyA), string(bodyMissing)) {
			t.Fatalf("forbidden and missing differ: %s / %s", bodyA, bodyMissing)
		}
		status, body := perform(h, consts.MethodGet, "/api/projects/not-a-number", tokenA)
		requireError(t, status, body, 400)
		status, body = perform(h, consts.MethodGet, "/api/projects/"+strconv.FormatUint(projectB, 10)+"/versions", tokenA)
		requireError(t, status, body, 404)
	})

	t.Run("version lists and every import state", func(t *testing.T) {
		base := "/api/projects/" + strconv.FormatUint(projectA, 10) + "/versions"
		status, body := perform(h, consts.MethodGet, base, tokenA)
		requireStatus(t, status, body, 200)
		var list projectapi.ListProjectVersionsResponse
		decodeData(t, body, &list)
		if len(list.Versions) != len(statuses) {
			t.Fatalf("versions=%+v", list.Versions)
		}
		for index, state := range statuses {
			version := list.Versions[index]
			if version.VersionStatus != string(state.version) || version.VersionID == "" || version.ProjectID != strconv.FormatUint(projectA, 10) {
				t.Fatalf("version[%d]=%+v", index, version)
			}
			status, body := perform(h, consts.MethodGet, base+"/"+version.VersionID, tokenA)
			requireStatus(t, status, body, 200)
			var detail projectapi.GetProjectVersionResponse
			decodeData(t, body, &detail)
			if detail.Version.VersionStatus != string(state.version) || detail.Job.Status != string(state.job) ||
				detail.Job.Phase != state.phase || detail.Job.JobID == "" {
				t.Fatalf("detail=%+v", detail)
			}
			if state.version == p.Failed && (detail.Job.FailureCode == nil || *detail.Job.FailureCode != "import_failed") {
				t.Fatalf("failure state=%+v", detail.Job)
			}
			assertNoPrivateFields(t, body)
		}
		status, body = perform(h, consts.MethodGet, base+"/"+list.Versions[2].VersionID, tokenA)
		requireStatus(t, status, body, 200)
		var ready projectapi.GetProjectVersionResponse
		decodeData(t, body, &ready)
		if ready.Stats == nil || ready.Stats.IncludedCount != "2" || ready.Stats.ExcludedCount != "1" ||
			ready.Stats.IncludedBytes != "12345678901234567890" {
			t.Fatalf("stats=%+v", ready.Stats)
		}
	})

	t.Run("cross-project version and empty collections", func(t *testing.T) {
		baseA := "/api/projects/" + strconv.FormatUint(projectA, 10) + "/versions/"
		otherVersion := strconv.FormatUint(projectB-1, 10)
		status, body := perform(h, consts.MethodGet, baseA+otherVersion, tokenA)
		requireError(t, status, body, 404)
		status, body = perform(h, consts.MethodGet, "/api/projects/"+strconv.FormatUint(projectC, 10)+"/versions", tokenA)
		requireStatus(t, status, body, 200)
		var list projectapi.ListProjectVersionsResponse
		decodeData(t, body, &list)
		if list.Versions == nil || len(list.Versions) != 0 {
			t.Fatalf("empty versions must be []: %s", body)
		}
	})

	t.Run("upload contract is authenticated and unavailable without writes", func(t *testing.T) {
		before := repo.reads
		status, body := perform(h, consts.MethodPost, "/api/projects", "")
		requireError(t, status, body, 401)
		status, body = perform(h, consts.MethodPost, "/api/projects", tokenA)
		requireError(t, status, body, 503)
		status, body = perform(h, consts.MethodPost, "/api/projects/"+strconv.FormatUint(projectA, 10)+"/versions", tokenA)
		requireError(t, status, body, 503)
		if repo.reads != before {
			t.Fatalf("reserved upload called repository reads: before=%d after=%d", before, repo.reads)
		}
	})

	t.Run("public login remains public and internal errors are redacted", func(t *testing.T) {
		status, body := perform(h, consts.MethodPost, "/api/user/login", "")
		if status == consts.StatusUnauthorized {
			t.Fatalf("login must remain in JWT public routes: %s", body)
		}
		repo.readErr = errors.New("database password and source content")
		defer func() { repo.readErr = nil }()
		status, body = perform(h, consts.MethodGet, "/api/projects", tokenA)
		requireError(t, status, body, 500)
		if strings.Contains(strings.ToLower(string(body)), "database password") || strings.Contains(strings.ToLower(string(body)), "source content") {
			t.Fatalf("internal error leaked: %s", body)
		}
	})
}

func testRouter() *server.Hertz {
	h := server.New(
		server.WithDisablePreParseMultipartForm(true),
		server.WithMaxRequestBodySize(projectservice.DefaultTransportBodyLimit()),
	)
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	router.GeneratedRegister(h)
	return h
}

func mustToken(t *testing.T, owner uint, username string) string {
	t.Helper()
	token, err := appmiddleware.GenerateToken(owner, username, "user")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func perform(h *server.Hertz, method, path, token string) (int, []byte) {
	headers := []ut.Header{}
	if token != "" {
		headers = append(headers, ut.Header{Key: "Authorization", Value: "Bearer " + token})
	}
	response := ut.PerformRequest(h.Engine, method, path, nil, headers...)
	return response.Code, append([]byte(nil), response.Body.Bytes()...)
}

func requireStatus(t *testing.T, status int, body []byte, want int) {
	t.Helper()
	if status != want {
		t.Fatalf("status=%d want=%d body=%s", status, want, body)
	}
}

func requireError(t *testing.T, status int, body []byte, want int) {
	t.Helper()
	requireStatus(t, status, body, want)
	var envelope responseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != want || string(envelope.Data) != "null" {
		t.Fatalf("envelope=%+v", envelope)
	}
}

func decodeData(t *testing.T, body []byte, target any) {
	t.Helper()
	var envelope responseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 200 || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		t.Fatalf("envelope=%+v", envelope)
	}
	if err := json.Unmarshal(envelope.Data, target); err != nil {
		t.Fatal(err)
	}
}

func assertNoPrivateFields(t *testing.T, body []byte) {
	t.Helper()
	text := strings.ToLower(string(body))
	for _, field := range []string{"owner_id", "lease_token", "request_fingerprint", "raw_content", "diagnostics", "private-lease"} {
		if strings.Contains(text, strings.ToLower(field)) {
			t.Fatalf("private field %q exposed: %s", field, body)
		}
	}
}

func stringPtr(value string) *string { return &value }
