package project_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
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
	"ai-eino-interview-agent/internal/service/project/application"
	index "ai-eino-interview-agent/internal/service/project/indexing"

	"github.com/cloudwego/hertz/pkg/app/server"
)

func TestStage61DMultiVersionHTTPWorkersAndFailureLifecycle(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61d-multiversion")
	configValue := application.DefaultConfig()
	configValue.ParseWorker.PollInterval = 2 * time.Millisecond
	configValue.IndexWorker.PollInterval = 2 * time.Millisecond
	runtime, err := application.NewIsolated(r, embedding, store, configValue)
	if err != nil {
		t.Fatal(err)
	}
	handler.ConfigureManagement(runtime.Query())
	handler.ConfigureUpload(runtime.Upload())
	t.Cleanup(func() {
		handler.ConfigureManagement(nil)
		handler.ConfigureUpload(nil)
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := runtime.Shutdown(shutdown); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("shutdown: %v", err)
		}
	})
	appCtx, cancelApp := context.WithCancel(context.Background())
	t.Cleanup(cancelApp)
	if err := runtime.Start(appCtx); err != nil {
		t.Fatal(err)
	}

	config.Global.Security.JWTSecret = "stage61d-multiversion-secret"
	config.Global.Security.JWTExpiration = "1h"
	token := stage61bToken(t, 7, "stage61d")
	h := server.New(
		server.WithDisablePreParseMultipartForm(true),
		server.WithMaxRequestBodySize(projectservice.DefaultTransportBodyLimit()),
	)
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	projectrouter.Register(h)

	archiveV1 := stage61bZIP(t, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc helper() int { return 1 }\n\nfunc main() { _ = helper() }\n"),
		"README.md":   []byte("# version one"),
		".env":        []byte("MUST_NOT_PERSIST=1"),
	})
	status, body := stage61bUpload(t, h, "/api/projects", token, archiveV1, map[string]string{
		"name":        "Stage 6.1D multi-version",
		"request_key": "stage61d-v1",
	})
	stage61bRequireStatus(t, status, body, 200)
	var v1 projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &v1)
	if v1.VersionNo != "1" || v1.VersionStatus != string(p.Pending) || v1.JobStatus != string(p.JobPending) {
		t.Fatalf("v1 create=%+v", v1)
	}
	projectID := mustUint64(t, v1.ProjectID)
	v1ID := mustUint64(t, v1.VersionID)
	v1Scope := p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: v1ID}
	stage61dWaitReady(t, h, token, v1.ProjectID, v1.VersionID)

	status, body = stage61bGet(t, h, "/api/projects", token)
	stage61bRequireStatus(t, status, body, 200)
	var listed projectapi.ListProjectsResponse
	stage61bDecodeData(t, body, &listed)
	if len(listed.Projects) != 1 || listed.Projects[0].ProjectID != v1.ProjectID ||
		listed.Projects[0].ActiveVersionID == nil || *listed.Projects[0].ActiveVersionID != v1.VersionID {
		t.Fatalf("project list=%+v", listed.Projects)
	}
	status, body = stage61bGet(t, h, "/api/projects/"+v1.ProjectID, token)
	stage61bRequireStatus(t, status, body, 200)
	var projectDetail projectapi.GetProjectResponse
	stage61bDecodeData(t, body, &projectDetail)
	if projectDetail.Project.ActiveVersionID == nil || *projectDetail.Project.ActiveVersionID != v1.VersionID {
		t.Fatalf("project detail=%+v", projectDetail.Project)
	}

	v1Files, err := r.ListFiles(t.Context(), v1Scope)
	if err != nil {
		t.Fatal(err)
	}
	v1Hashes := map[string]p.Hash{}
	included := 0
	for _, file := range v1Files {
		if file.Path == ".env" {
			if file.Disposition != p.Excluded || file.RawContent != nil || file.ContentHash != nil {
				t.Fatalf("v1 excluded secret persisted: %+v", file)
			}
			continue
		}
		if file.Disposition == p.Included {
			included++
			if file.ContentHash == nil || *file.ContentHash != p.HashBytes(file.RawContent) ||
				file.Language == "go" && file.ParseStatus != p.ParseParsed {
				t.Fatalf("v1 included file=%+v", file)
			}
			v1Hashes[file.Path] = *file.ContentHash
		}
	}
	v1Symbols, err := r.ListSymbols(t.Context(), v1Scope)
	if err != nil || len(v1Symbols) < 2 {
		t.Fatalf("v1 symbols=%d err=%v", len(v1Symbols), err)
	}
	v1Occurrences, err := r.ListOccurrences(t.Context(), v1Scope)
	if err != nil || len(v1Occurrences) == 0 {
		t.Fatalf("v1 occurrences=%d err=%v", len(v1Occurrences), err)
	}
	v1Chunks, err := r.ListChunks(t.Context(), v1Scope)
	if err != nil || len(v1Chunks) == 0 {
		t.Fatalf("v1 chunks=%d err=%v", len(v1Chunks), err)
	}
	v1ChunkIDs := make([]string, 0, len(v1Chunks))
	for _, chunk := range v1Chunks {
		v1ChunkIDs = append(v1ChunkIDs, chunk.ChunkID)
	}
	v1Build, err := r.ResolveFixtureIndex(t.Context(), v1Scope)
	if err != nil {
		t.Fatal(err)
	}
	v1Records, err := store.Inspect(t.Context(), v1Build)
	if err != nil || len(v1Records) == 0 || included == 0 {
		t.Fatalf("v1 index records=%d included=%d err=%v", len(v1Records), included, err)
	}

	v2Entered := make(chan struct{})
	v2Release := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	releaseV2 := func() { releaseOnce.Do(func() { close(v2Release) }) }
	t.Cleanup(releaseV2)
	store.BeforeUpsert = func(ctx context.Context, build p.IndexBuild, _ []p.VectorRecord) error {
		if build.Scope.VersionID == v1ID {
			return nil
		}
		enteredOnce.Do(func() { close(v2Entered) })
		select {
		case <-v2Release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	archiveV2 := stage61bZIP(t, map[string][]byte{
		"src/main.go":    []byte("package main\n\nfunc helper() int { return 2 }\n\nfunc main() { println(helper()) }\n"),
		"src/feature.go": []byte("package main\n\nfunc feature() bool { return true }\n"),
		"README.md":      []byte("# version two"),
	})
	status, body = stage61bUpload(t, h, "/api/projects/"+v1.ProjectID+"/versions", token, archiveV2, map[string]string{
		"request_key": "stage61d-v2",
	})
	stage61bRequireStatus(t, status, body, 200)
	var v2 projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &v2)
	if v2.ProjectID != v1.ProjectID || v2.VersionID == v1.VersionID || v2.VersionNo != "2" ||
		v2.VersionStatus != string(p.Pending) || v2.JobStatus != string(p.JobPending) {
		t.Fatalf("v2 create=%+v", v2)
	}
	v2ID := mustUint64(t, v2.VersionID)
	v2Scope := p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: v2ID}
	stage61dAwaitSignal(t, v2Entered, "V2 index upsert barrier")
	project, err := r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != v1ID {
		t.Fatalf("active switched before V2 publish: project=%+v err=%v", project, err)
	}
	status, body = stage61bGet(t, h, "/api/projects/"+v1.ProjectID+"/versions/"+v2.VersionID, token)
	stage61bRequireStatus(t, status, body, 200)
	var v2Pending projectapi.GetProjectVersionResponse
	stage61bDecodeData(t, body, &v2Pending)
	if v2Pending.Version.VersionStatus == string(p.Ready) || v2Pending.Job.Status == string(p.JobSucceeded) {
		t.Fatalf("V2 prematurely ready=%+v", v2Pending)
	}

	releaseV2()
	stage61dWaitReady(t, h, token, v2.ProjectID, v2.VersionID)
	project, err = r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != v2ID {
		t.Fatalf("active did not switch to V2: project=%+v err=%v", project, err)
	}
	status, body = stage61bGet(t, h, "/api/projects/"+v1.ProjectID+"/versions", token)
	stage61bRequireStatus(t, status, body, 200)
	var versions projectapi.ListProjectVersionsResponse
	stage61bDecodeData(t, body, &versions)
	if len(versions.Versions) != 2 || versions.Versions[0].VersionID != v1.VersionID || versions.Versions[1].VersionID != v2.VersionID {
		t.Fatalf("version list=%+v", versions.Versions)
	}
	stage61dWaitReady(t, h, token, v1.ProjectID, v1.VersionID)
	v1FilesAfter, err := r.ListFiles(t.Context(), v1Scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range v1FilesAfter {
		if hash, ok := v1Hashes[file.Path]; ok && (file.ContentHash == nil || *file.ContentHash != hash) {
			t.Fatalf("V1 source changed: %+v", file)
		}
	}
	v1ChunksAfter, err := r.ListChunks(t.Context(), v1Scope)
	if err != nil {
		t.Fatal(err)
	}
	v1ChunkIDsAfter := make([]string, 0, len(v1ChunksAfter))
	for _, chunk := range v1ChunksAfter {
		v1ChunkIDsAfter = append(v1ChunkIDsAfter, chunk.ChunkID)
	}
	if !reflect.DeepEqual(v1ChunkIDsAfter, v1ChunkIDs) {
		t.Fatalf("V1 chunk identity changed: before=%v after=%v", v1ChunkIDs, v1ChunkIDsAfter)
	}
	v2Build, err := r.ResolveFixtureIndex(t.Context(), v2Scope)
	if err != nil {
		t.Fatal(err)
	}
	if v1Build.BuildID == v2Build.BuildID || v1Build.ManifestHash == v2Build.ManifestHash || v1Build.Scope.VersionID == v2Build.Scope.VersionID {
		t.Fatalf("V1/V2 build identity collision: v1=%+v v2=%+v", v1Build, v2Build)
	}
	v1RecordsAfter, err := store.Inspect(t.Context(), v1Build)
	if err != nil || !reflect.DeepEqual(v1RecordsAfter, v1Records) {
		t.Fatalf("V1 fixture records changed err=%v", err)
	}
	v2Records, err := store.Inspect(t.Context(), v2Build)
	if err != nil || len(v2Records) == 0 {
		t.Fatalf("V2 fixture records=%d err=%v", len(v2Records), err)
	}
	for _, record := range v2Records {
		if record.VersionID != v2.VersionID || record.BuildID != v2Build.BuildID {
			t.Fatalf("V2 record crossed build/version: %+v", record)
		}
	}

	embedding.SetFault("dimension")
	archiveV3 := stage61bZIP(t, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc helper() int { return 3 }\n\nfunc main() { _ = helper() }\n"),
	})
	status, body = stage61bUpload(t, h, "/api/projects/"+v1.ProjectID+"/versions", token, archiveV3, map[string]string{
		"request_key": "stage61d-v3",
	})
	stage61bRequireStatus(t, status, body, 200)
	var v3 projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &v3)
	if v3.VersionNo != "3" || v3.VersionStatus != string(p.Pending) || v3.JobStatus != string(p.JobPending) {
		t.Fatalf("v3 create=%+v", v3)
	}
	failed := stage61dWaitVersion(t, h, token, v3.ProjectID, v3.VersionID, func(value projectapi.GetProjectVersionResponse) bool {
		return value.Version.VersionStatus == string(p.Failed) || value.Job.Status == string(p.JobFailed)
	})
	if failed.Version.VersionStatus != string(p.Failed) || failed.Job.Status != string(p.JobFailed) {
		t.Fatalf("V3 failure state=%+v", failed)
	}
	project, err = r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != v2ID {
		t.Fatalf("V3 failure changed active: project=%+v err=%v", project, err)
	}
	stage61dWaitReady(t, h, token, v2.ProjectID, v2.VersionID)
	v2BuildAfter, err := r.ResolveFixtureIndex(t.Context(), v2Scope)
	if err != nil || v2BuildAfter.BuildID != v2Build.BuildID {
		t.Fatalf("V2 build changed after V3 failure: before=%+v after=%+v err=%v", v2Build, v2BuildAfter, err)
	}
	if _, err := r.ResolveFixtureIndex(t.Context(), p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: mustUint64(t, v3.VersionID)}); !errors.Is(err, repo.ErrNotReady) && !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("failed V3 unexpectedly resolves: %v", err)
	}
}

func TestStage61DPendingJobResumesInNewRuntime(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	scope, _, _ := zipUpload(t, r, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc main() {}\n"),
	})
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61d-resume")

	firstConfig := application.DefaultConfig()
	firstConfig.ParseWorker.PollInterval = time.Hour
	firstConfig.IndexWorker.PollInterval = time.Hour
	first, err := application.NewIsolated(r, embedding, store, firstConfig)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := first.Start(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled first runtime=%v", err)
	}
	await := func(done <-chan struct{}) {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("first runtime did not stop")
		}
	}
	await(first.Done())
	job, err := r.GetJob(t.Context(), scope)
	if err != nil || job.Status != p.JobPending || job.LeaseToken != nil {
		t.Fatalf("pending job before restart=%+v err=%v", job, err)
	}

	secondConfig := application.DefaultConfig()
	secondConfig.ParseWorker.PollInterval = 2 * time.Millisecond
	secondConfig.IndexWorker.PollInterval = 2 * time.Millisecond
	second, err := application.NewIsolated(r, embedding, store, secondConfig)
	if err != nil {
		t.Fatal(err)
	}
	appCtx, cancelApp := context.WithCancel(context.Background())
	if err := second.Start(appCtx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancelApp()
		shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := second.Shutdown(shutdown); err != nil {
			t.Errorf("second runtime shutdown: %v", err)
		}
	})
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		version, readErr := r.GetVersion(t.Context(), scope)
		if readErr == nil && version.Status == p.Ready {
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("pending job did not resume: version=%+v err=%v", version, readErr)
		case <-ticker.C:
		}
	}
	job, err = r.GetJob(t.Context(), scope)
	if err != nil || job.Status != p.JobSucceeded || job.LeaseToken != nil || job.LeaseUntil != nil {
		t.Fatalf("resumed job=%+v err=%v", job, err)
	}
	if _, err := r.ResolveFixtureIndex(t.Context(), scope); err != nil {
		t.Fatalf("resumed fixture index=%v", err)
	}
}

func stage61dWaitReady(t *testing.T, h *server.Hertz, token, projectID, versionID string) projectapi.GetProjectVersionResponse {
	t.Helper()
	return stage61dWaitVersion(t, h, token, projectID, versionID, func(value projectapi.GetProjectVersionResponse) bool {
		return value.Version.VersionStatus == string(p.Ready) && value.Job.Status == string(p.JobSucceeded)
	})
}

func stage61dWaitVersion(t *testing.T, h *server.Hertz, token, projectID, versionID string, done func(projectapi.GetProjectVersionResponse) bool) projectapi.GetProjectVersionResponse {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, body := stage61bGet(t, h, "/api/projects/"+projectID+"/versions/"+versionID, token)
		stage61bRequireStatus(t, status, body, 200)
		var value projectapi.GetProjectVersionResponse
		stage61bDecodeData(t, body, &value)
		if done(value) {
			return value
		}
		select {
		case <-deadline.C:
			t.Fatalf("version %s did not reach expected state: %+v", versionID, value)
		case <-ticker.C:
		}
	}
}

func stage61dAwaitSignal(t *testing.T, signal <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}
