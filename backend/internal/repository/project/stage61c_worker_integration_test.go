package project_test

import (
	"context"
	"errors"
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

func TestStage61CApplicationHTTPWorkersAndFixturePublication(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61c-auto")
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
		if err := runtime.Shutdown(shutdown); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})

	appCtx, cancelApp := context.WithCancel(context.Background())
	t.Cleanup(cancelApp)
	if err := runtime.Start(appCtx); err != nil {
		t.Fatal(err)
	}

	config.Global.Security.JWTSecret = "stage61c-auto-secret"
	config.Global.Security.JWTExpiration = "1h"
	token := stage61bToken(t, 7, "stage61c")
	h := server.New(
		server.WithDisablePreParseMultipartForm(true),
		server.WithMaxRequestBodySize(projectservice.DefaultTransportBodyLimit()),
	)
	h.Use(appmiddleware.JWTMiddlewareWithSkipper(interviewrouter.AuthSkipper()))
	projectrouter.Register(h)

	archive := stage61bZIP(t, map[string][]byte{
		"src/main.go":   []byte("package main\n\nfunc helper() int { return 1 }\n\nfunc main() { _ = helper() }\n"),
		"src/config.go": []byte("package main\n\nconst configured = true\n"),
		".env":          []byte("MUST_NOT_PERSIST=1"),
	})
	status, body := stage61bUpload(t, h, "/api/projects", token, archive, map[string]string{
		"name":        "Stage 6.1C auto",
		"request_key": "stage61c-auto",
	})
	stage61bRequireStatus(t, status, body, 200)
	var created projectapi.SubmissionResultDTO
	stage61bDecodeData(t, body, &created)
	if created.VersionStatus != string(p.Pending) || created.JobStatus != string(p.JobPending) {
		t.Fatalf("created=%+v", created)
	}
	projectID := mustUint64(t, created.ProjectID)
	versionID := mustUint64(t, created.VersionID)
	scope := p.Scope{OwnerID: 7, ProjectID: projectID, VersionID: versionID}

	var ready projectapi.GetProjectVersionResponse
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, body = stage61bGet(t, h, "/api/projects/"+created.ProjectID+"/versions/"+created.VersionID, token)
		stage61bRequireStatus(t, status, body, 200)
		stage61bDecodeData(t, body, &ready)
		if ready.Version.VersionStatus == string(p.Ready) && ready.Job.Status == string(p.JobSucceeded) {
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("project did not become READY: version=%s job=%s phase=%s", ready.Version.VersionStatus, ready.Job.Status, ready.Job.Phase)
		case <-ticker.C:
		}
	}
	if ready.Job.Phase != p.JobPhaseIndex || ready.Stats == nil || ready.Stats.IncludedCount == "0" {
		t.Fatalf("readback=%+v", ready)
	}

	project, err := r.GetProject(t.Context(), 7, projectID)
	if err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != versionID {
		t.Fatalf("active version: project=%+v err=%v", project, err)
	}
	files, err := r.ListFiles(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	included := 0
	for _, file := range files {
		if file.Path == ".env" {
			if file.Disposition != p.Excluded || file.RawContent != nil || file.ContentHash != nil {
				t.Fatalf("excluded secret file persisted with source: %+v", file)
			}
		}
		if file.Disposition == p.Included {
			included++
			if file.ParseStatus != p.ParseParsed {
				t.Fatalf("included file not parsed: %+v", file)
			}
		}
	}
	symbols, err := r.ListSymbols(t.Context(), scope)
	if err != nil || len(symbols) < 2 {
		t.Fatalf("symbols=%d err=%v", len(symbols), err)
	}
	occurrences, err := r.ListOccurrences(t.Context(), scope)
	if err != nil || len(occurrences) == 0 {
		t.Fatalf("occurrences=%d err=%v", len(occurrences), err)
	}
	chunks, err := r.ListChunks(t.Context(), scope)
	if err != nil || len(chunks) == 0 {
		t.Fatalf("chunks=%d err=%v", len(chunks), err)
	}
	indexable := 0
	for _, chunk := range chunks {
		if chunk.Indexable {
			indexable++
			if chunk.IndexState != p.Indexed {
				t.Fatalf("indexable chunk not published: %+v", chunk)
			}
		}
	}
	if included == 0 || indexable == 0 || embedding.Stats().Calls == 0 || embedding.Stats().Inputs < indexable {
		t.Fatalf("included=%d indexable=%d embedding=%+v", included, indexable, embedding.Stats())
	}
	build, err := r.ResolveFixtureIndex(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.Inspect(t.Context(), build)
	if err != nil || len(records) != indexable {
		t.Fatalf("fixture records=%d err=%v", len(records), err)
	}

	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelShutdown()
	if err := runtime.Shutdown(shutdown); err != nil {
		t.Fatal(err)
	}
	if runtime.State() != application.StateStopped {
		t.Fatalf("state=%s", runtime.State())
	}
	if _, err := runtime.Upload().SubmitZIP(context.Background(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) {
		t.Fatalf("upload after shutdown=%v", err)
	}
	status, body = stage61bUpload(t, h, "/api/projects/"+created.ProjectID+"/versions", token, archive, map[string]string{
		"request_key": "after-shutdown",
	})
	stage61bRequireStatus(t, status, body, 503)
}

func TestStage61CVersionJobWorkerTransitionsStayConsistent(t *testing.T) {
	r, scope, _, _, _, _ := indexFixture(t)
	query, err := projectservice.NewQueryService(r)
	if err != nil {
		t.Fatal(err)
	}
	before, err := query.GetVersion(context.Background(), scope.OwnerID, scope.ProjectID, scope.VersionID)
	if err != nil || before.Version.VersionID != scope.VersionID || before.Version.Status != p.Processing ||
		before.Job.Status != p.JobPending || before.Job.VersionID != scope.VersionID {
		t.Fatalf("before index=%+v err=%v", before, err)
	}
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61c-transition")
	worker := newIndexWorker(t, r, embedding, store)
	if out, err := worker.RunOnce(jobContext); err != nil || out.Outcome != "fixture_ready" {
		t.Fatalf("index worker=%+v err=%v", out, err)
	}
	after, err := query.GetVersion(context.Background(), scope.OwnerID, scope.ProjectID, scope.VersionID)
	if err != nil || after.Version.Status != p.Ready || after.Job.Status != p.JobSucceeded {
		t.Fatalf("after index=%+v err=%v", after, err)
	}
	if _, err := query.GetVersion(context.Background(), scope.OwnerID+1, scope.ProjectID, scope.VersionID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("foreign owner=%v", err)
	}
	if err := r.DeleteProject(context.Background(), scope.OwnerID, scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := query.GetVersion(context.Background(), scope.OwnerID, scope.ProjectID, scope.VersionID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("deleted version=%v", err)
	}

	r, failedScope, _, _, _, _ := indexFixture(t)
	failedQuery, _ := projectservice.NewQueryService(r)
	failingEmbedding := index.NewFixtureEmbedding(8)
	failingEmbedding.SetFault("dimension")
	failedWorker := newIndexWorker(t, r, failingEmbedding, index.NewFixtureIndex("stage61c-failed"))
	if _, err := failedWorker.RunOnce(jobContext); err == nil {
		t.Fatal("faulted index worker unexpectedly succeeded")
	}
	failed, err := failedQuery.GetVersion(context.Background(), failedScope.OwnerID, failedScope.ProjectID, failedScope.VersionID)
	if err != nil || failed.Version.Status != p.Failed || failed.Job.Status != p.JobFailed {
		t.Fatalf("after failure=%+v err=%v", failed, err)
	}
}

func TestStage61CVersionJobPreservesNoJobContract(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	project, err := r.CreateProject(context.Background(), 7, "no job")
	if err != nil {
		t.Fatal(err)
	}
	version, err := r.CreateVersion(context.Background(), 7, project.ProjectID, 1)
	if err != nil {
		t.Fatal(err)
	}
	query, _ := projectservice.NewQueryService(r)
	if _, err := query.GetVersion(context.Background(), 7, project.ProjectID, version.VersionID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("missing job=%v", err)
	}
	if _, err := query.GetVersion(context.Background(), 7, project.ProjectID, 0); !errors.Is(err, projectservice.ErrInvalid) {
		t.Fatalf("fixed version validation=%v", err)
	}
}

func TestStage61CCancellationLeavesCommittedJobStateUnchanged(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	scope, _, _ := zipUpload(t, r, map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc main() {}\n"),
	})
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61c-cancel")
	configValue := application.DefaultConfig()
	configValue.ParseWorker.PollInterval = time.Hour
	configValue.IndexWorker.PollInterval = time.Hour
	runtime, err := application.NewIsolated(r, embedding, store, configValue)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runtime.Start(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled parent start=%v", err)
	}
	select {
	case <-runtime.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled runtime did not stop")
	}
	version, err := r.GetVersion(t.Context(), scope)
	if err != nil || version.Status != p.Pending {
		t.Fatalf("version after cancellation=%+v err=%v", version, err)
	}
	job, err := r.GetJob(t.Context(), scope)
	if err != nil || job.Status != p.JobPending || job.Phase != p.JobPhasePending || job.LeaseToken != nil || job.LeaseUntil != nil {
		t.Fatalf("job after cancellation=%+v err=%v", job, err)
	}
	if runtime.State() != application.StateStopped {
		t.Fatalf("state after cancellation=%s", runtime.State())
	}
	if _, err := runtime.Upload().SubmitZIP(t.Context(), p.SubmitRequest{}, nil, 0); !errors.Is(err, projectservice.ErrUnavailable) {
		t.Fatalf("upload after cancelled start=%v", err)
	}
}

func TestStage61CFixProductionRejectsFixtureDependencies(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("stage61c-fix-production")
	realSpec := embedding.Spec()
	realSpec.Fixture = false
	realSpec.External = true
	nonFixtureIndex := targetIndex{IndexAdapter: store, target: p.IndexTarget{Name: "production-index"}}
	projectsBefore, err := r.ListProjects(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		deps application.ProductionDependencies
	}{
		{"empty", application.ProductionDependencies{}},
		{"fixture", application.ProductionDependencies{Repository: r, Embedding: embedding, Index: store, Config: application.DefaultConfig()}},
		{"real-spec-non-fixture-index", application.ProductionDependencies{Repository: r, Embedding: specEmbedding{Embedder: embedding, spec: realSpec}, Index: nonFixtureIndex, Config: application.DefaultConfig()}},
		{"fixture-embedding-non-fixture-index", application.ProductionDependencies{Repository: r, Embedding: embedding, Index: nonFixtureIndex, Config: application.DefaultConfig()}},
		{"non-fixture-embedding-fixture-index", application.ProductionDependencies{Repository: r, Embedding: specEmbedding{Embedder: embedding, spec: realSpec}, Index: store, Config: application.DefaultConfig()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime, err := application.NewProduction(t.Context(), tc.deps)
			if runtime != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
				t.Fatalf("production accepted dependencies: runtime=%v err=%v", runtime, err)
			}
		})
	}
	isolated, err := application.NewIsolated(r, embedding, store, application.DefaultConfig())
	if err != nil {
		t.Fatalf("isolated fixture rejected: %v", err)
	}
	if err := isolated.Shutdown(t.Context()); err != nil {
		t.Fatalf("isolated shutdown: %v", err)
	}
	projectsAfter, err := r.ListProjects(t.Context(), 7)
	if err != nil || len(projectsAfter) != len(projectsBefore) {
		t.Fatalf("rejected production wrote projects: before=%d after=%d err=%v", len(projectsBefore), len(projectsAfter), err)
	}
}

type specEmbedding struct {
	p.Embedder
	spec p.EmbeddingSpec
}

func (e specEmbedding) Spec() p.EmbeddingSpec { return e.spec }

type targetIndex struct {
	p.IndexAdapter
	target p.IndexTarget
}

func (i targetIndex) Target() p.IndexTarget { return i.target }
