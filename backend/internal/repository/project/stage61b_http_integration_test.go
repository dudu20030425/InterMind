package project_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"strconv"
	"testing"
	"time"

	handler "ai-eino-interview-agent/api/handler/project"
	projectapi "ai-eino-interview-agent/api/model/project"
	interviewrouter "ai-eino-interview-agent/api/router/interview"
	projectrouter "ai-eino-interview-agent/api/router/project"
	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	appmiddleware "ai-eino-interview-agent/internal/middleware"
	repo "ai-eino-interview-agent/internal/repository/project"
	projectservice "ai-eino-interview-agent/internal/service/project"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/golang-jwt/jwt/v5"
)

type stage61bEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func TestStage61BHTTPToActualRepository(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	uploader, err := projectservice.New(r, projectservice.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	query, err := projectservice.NewQueryService(r)
	if err != nil {
		t.Fatal(err)
	}
	handler.ConfigureUpload(uploader)
	handler.ConfigureManagement(query)
	t.Cleanup(func() {
		handler.ConfigureUpload(nil)
		handler.ConfigureManagement(nil)
	})
	config.Global.Security.JWTSecret = "unit-" + "fixture"
	config.Global.Security.JWTExpiration = "1h"
	tokenA := stage61bToken(t, 7, "a")
	tokenB := stage61bToken(t, 8, "b")
	h := server.New(
		server.WithDisablePreParseMultipartForm(true),
		server.WithMaxRequestBodySize(projectservice.DefaultTransportBodyLimit()),
	)
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	projectrouter.Register(h)

	archiveA := stage61bZIP(t, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc main() {}\n"),
		"README.md":   []byte("# stage 6.1B\n"),
		".env":        []byte("must-not-persist"),
	})
	createKey := "create-1"
	status, body := stage61bUpload(t, h, "/api/projects", tokenA, archiveA, map[string]string{
		"name":                   "Stage 6.1B project",
		"request_key":            createKey,
		"external_model_consent": "true",
	})
	if status != 200 {
		t.Fatalf("create status=%d body=%s", status, body)
	}
	var created projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &created)
	if created.ProjectID == "" || created.VersionID == "" || created.VersionNo != "1" || created.JobID == "" ||
		created.VersionStatus != string(p.Pending) || created.JobStatus != string(p.JobPending) || created.Reused {
		t.Fatalf("created=%+v", created)
	}
	projectID, _ := strconv.ParseUint(created.ProjectID, 10, 64)
	versionID, _ := strconv.ParseUint(created.VersionID, 10, 64)
	scope := p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: versionID}
	project, err := r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.Name != "Stage 6.1B project" || project.OwnerID != 7 {
		t.Fatalf("project=%+v err=%v", project, err)
	}
	version, err := r.GetVersion(t.Context(), scope)
	if err != nil || version.ExternalModelConsent != true || version.ManifestHash == nil || version.Status != p.Pending {
		t.Fatalf("version=%+v err=%v", version, err)
	}
	job, err := r.GetJob(t.Context(), scope)
	if err != nil || job.Status != p.JobPending || job.VersionID != versionID {
		t.Fatalf("job=%+v err=%v", job, err)
	}
	files, err := r.ListFiles(t.Context(), scope)
	if err != nil || len(files) != 3 {
		t.Fatalf("files=%+v err=%v", files, err)
	}
	for _, file := range files {
		if file.Disposition == p.Included {
			if file.ContentHash == nil || *file.ContentHash != p.HashBytes(file.RawContent) {
				t.Fatalf("included hash/file=%+v", file)
			}
		} else if file.RawContent != nil || file.ContentHash != nil {
			t.Fatalf("excluded source persisted: %+v", file)
		}
	}

	status, body = stage61bGet(t, h, "/api/projects", tokenA)
	stage61bRequireStatus(t, status, body, 200)
	var listed projectapi.ListProjectsResponse
	stage61bDecodeData(t, body, &listed)
	if len(listed.Projects) != 1 || listed.Projects[0].ProjectID != created.ProjectID {
		t.Fatalf("listed=%+v", listed.Projects)
	}
	status, body = stage61bGet(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenA)
	stage61bRequireStatus(t, status, body, 200)
	var versions projectapi.ListProjectVersionsResponse
	stage61bDecodeData(t, body, &versions)
	if len(versions.Versions) != 1 || versions.Versions[0].VersionStatus != string(p.Pending) {
		t.Fatalf("versions=%+v", versions.Versions)
	}
	status, body = stage61bGet(t, h, "/api/projects/"+created.ProjectID+"/versions/"+created.VersionID, tokenA)
	stage61bRequireStatus(t, status, body, 200)
	var versionReadback projectapi.GetProjectVersionResponse
	stage61bDecodeData(t, body, &versionReadback)
	if versionReadback.Job.JobID != created.JobID || versionReadback.Job.Status != string(p.JobPending) {
		t.Fatalf("version readback=%+v", versionReadback)
	}

	projectInsertSQL := repo.QueryCountForTest(r, "INSERT INTO `opt2_projects`")
	versionInsertSQL := repo.QueryCountForTest(r, "INSERT INTO `opt2_project_versions`")
	jobInsertSQL := repo.QueryCountForTest(r, "INSERT INTO `opt2_import_jobs`")
	status, body = stage61bUpload(t, h, "/api/projects", tokenA, archiveA, map[string]string{
		"name":                   "Stage 6.1B project",
		"request_key":            createKey,
		"external_model_consent": "true",
	})
	stage61bRequireStatus(t, status, body, 200)
	var replay projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &replay)
	if !replay.Reused || replay.ProjectID != created.ProjectID || replay.VersionID != created.VersionID ||
		repo.QueryCountForTest(r, "INSERT INTO `opt2_projects`") != projectInsertSQL ||
		repo.QueryCountForTest(r, "INSERT INTO `opt2_project_versions`") != versionInsertSQL ||
		repo.QueryCountForTest(r, "INSERT INTO `opt2_import_jobs`") != jobInsertSQL {
		t.Fatalf("replay=%+v insert counts changed", replay)
	}

	archiveConflict := stage61bZIP(t, map[string][]byte{"src/main.go": []byte("package main\n// changed\n")})
	status, body = stage61bUpload(t, h, "/api/projects", tokenA, archiveConflict, map[string]string{
		"name":                   "Stage 6.1B project",
		"request_key":            createKey,
		"external_model_consent": "true",
	})
	stage61bRequireStatus(t, status, body, 409)

	if err := repo.Stage61BMarkVersionReadyForTest(r, scope); err != nil {
		t.Fatal(err)
	}
	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenA, archiveConflict, map[string]string{
		"request_key":            "version-2",
		"external_model_consent": "false",
	})
	stage61bRequireStatus(t, status, body, 200)
	var version2 projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &version2)
	if version2.VersionNo != "2" || version2.ProjectID != created.ProjectID ||
		version2.VersionStatus != string(p.Pending) || version2.Reused {
		t.Fatalf("version2=%+v", version2)
	}
	project, err = r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != versionID {
		t.Fatalf("old active version lost: project=%+v err=%v", project, err)
	}
	version2ID, _ := strconv.ParseUint(version2.VersionID, 10, 64)
	version2Value, err := r.GetVersion(t.Context(), p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: version2ID})
	if err != nil || version2Value.ExternalModelConsent {
		t.Fatalf("version2 consent=%+v err=%v", version2Value, err)
	}
	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenA, archiveConflict, map[string]string{
		"request_key":            "version-2",
		"external_model_consent": "false",
	})
	stage61bRequireStatus(t, status, body, 200)
	var version2Replay projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &version2Replay)
	if !version2Replay.Reused || version2Replay.VersionID != version2.VersionID {
		t.Fatalf("pending version replay=%+v", version2Replay)
	}
	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenA, archiveA, map[string]string{
		"request_key": "version-3",
	})
	stage61bRequireStatus(t, status, body, 409)

	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenB, archiveConflict, map[string]string{
		"request_key": "other-owner",
	})
	stage61bRequireStatus(t, status, body, 404)

	status, body = stage61bUpload(t, h, "/api/projects", tokenB, archiveA, map[string]string{
		"name":        "Owner B project",
		"request_key": createKey,
	})
	stage61bRequireStatus(t, status, body, 200)
	var ownerBCreated projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &ownerBCreated)
	if ownerBCreated.ProjectID == created.ProjectID {
		t.Fatal("idempotency key crossed owner scope")
	}
	ownerBProjects, err := r.ListProjects(t.Context(), 8)
	if err != nil || len(ownerBProjects) != 1 || ownerBProjects[0].ProjectID != mustUint64(t, ownerBCreated.ProjectID) {
		t.Fatalf("owner B projects=%+v err=%v", ownerBProjects, err)
	}

	projectsBeforeInvalid, err := r.ListProjects(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	emptySource := stage61bZIP(t, map[string][]byte{".env": []byte("excluded")})
	status, body = stage61bUpload(t, h, "/api/projects", tokenA, emptySource, map[string]string{
		"name":        "empty source",
		"request_key": "empty-source",
	})
	stage61bRequireStatus(t, status, body, 400)
	projectsAfterInvalid, err := r.ListProjects(t.Context(), 7)
	if err != nil || len(projectsAfterInvalid) != len(projectsBeforeInvalid) {
		t.Fatalf("invalid uploads changed projects: before=%d after=%d err=%v", len(projectsBeforeInvalid), len(projectsAfterInvalid), err)
	}
	status, body = stage61bUpload(t, h, "/api/projects", tokenA, []byte("not-a-zip"), map[string]string{
		"name":        "invalid zip",
		"request_key": "invalid-zip",
	})
	stage61bRequireStatus(t, status, body, 400)
	projectsAfterInvalid, err = r.ListProjects(t.Context(), 7)
	if err != nil || len(projectsAfterInvalid) != len(projectsBeforeInvalid) {
		t.Fatalf("invalid ZIP changed projects: before=%d after=%d err=%v", len(projectsBeforeInvalid), len(projectsAfterInvalid), err)
	}

	if err := r.DeleteProject(t.Context(), 7, projectID); err != nil {
		t.Fatal(err)
	}
	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", tokenA, archiveConflict, map[string]string{
		"request_key": "deleted-project",
	})
	stage61bRequireStatus(t, status, body, 404)
}

func stage61bZIP(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func stage61bUpload(t *testing.T, h *server.Hertz, path, token string, archive []byte, fields map[string]string) (int, []byte) {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	file, err := writer.CreateFormFile("file", "source.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(file, bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return stage61bPerform(h, consts.MethodPost, path, token, &ut.Body{Body: bytes.NewReader(buffer.Bytes()), Len: buffer.Len()}, writer.FormDataContentType())
}

func stage61bGet(t *testing.T, h *server.Hertz, path, token string) (int, []byte) {
	t.Helper()
	return stage61bPerform(h, consts.MethodGet, path, token, nil, "")
}

func stage61bPerform(h *server.Hertz, method, path, token string, body *ut.Body, contentType string) (int, []byte) {
	headers := []ut.Header{}
	if token != "" {
		headers = append(headers, ut.Header{Key: "Authorization", Value: "Bearer " + token})
	}
	if contentType != "" {
		headers = append(headers, ut.Header{Key: "Content-Type", Value: contentType})
	}
	response := ut.PerformRequest(h.Engine, method, path, body, headers...)
	return response.Code, append([]byte(nil), response.Body.Bytes()...)
}

func stage61bDecodeData(t *testing.T, body []byte, target any) {
	t.Helper()
	var envelope stage61bEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 200 || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		t.Fatalf("envelope=%+v body=%s", envelope, body)
	}
	if err := json.Unmarshal(envelope.Data, target); err != nil {
		t.Fatal(err)
	}
}

func stage61bRequireStatus(t *testing.T, status int, body []byte, want int) {
	t.Helper()
	if status != want {
		t.Fatalf("status=%d want=%d body=%s", status, want, body)
	}
}

func stage61bToken(t *testing.T, owner uint, username string) string {
	t.Helper()
	claims := appmiddleware.JWTClaims{
		UserID:   owner,
		Username: username,
		Role:     "user",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			NotBefore: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			Issuer:    "interview-agent",
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(config.Global.Security.JWTSecret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func mustUint64(t *testing.T, raw string) uint64 {
	t.Helper()
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
