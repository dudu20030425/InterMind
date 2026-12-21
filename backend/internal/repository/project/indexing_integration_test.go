package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	upload "ai-eino-interview-agent/internal/service/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	parseworker "ai-eino-interview-agent/internal/service/project/worker"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func indexEvidence(t *testing.T, name string, value any) {
	t.Helper()
	writeJSONEvidence(t, evidenceOutputDir(t, "STAGE26_EVIDENCE_DIR"), name, value)
}
func runParseWorker(t *testing.T, r *repo.MySQL) {
	t.Helper()
	w, e := parseworker.New(r, parseworker.DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	out, e := w.RunOnce(jobContext)
	if e != nil || out.Outcome != "index_pending" {
		t.Fatal(out, e)
	}
}
func indexFixture(t *testing.T) (*repo.MySQL, p.Scope, func(time.Time), func(repo.WorkerTestFault), p.SubmitRequest, []byte) {
	t.Helper()
	r, clock, fault := repo.NewWorkerTestRepository(t)
	s, request, archive := zipUpload(t, r, smallWorkerInputs())
	runParseWorker(t, r)
	return r, s, clock, fault, request, archive
}
func newIndexWorker(t *testing.T, r *repo.MySQL, e *index.FixtureEmbedding, i *index.FixtureIndex) *index.Worker {
	t.Helper()
	w, err := index.New(r, e, i, index.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return w
}
func indexMarker(t *testing.T, r *repo.MySQL, s p.Scope) p.IndexingMarker {
	t.Helper()
	v, err := r.GetVersion(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	var m p.IndexingMarker
	if json.Unmarshal(v.Counts, &all) != nil || json.Unmarshal(all["Indexing"], &m) != nil {
		t.Fatal("missing Indexing marker")
	}
	return m
}
func claimIndex(t *testing.T, r *repo.MySQL, e *index.FixtureEmbedding, i *index.FixtureIndex) p.IndexClaim {
	t.Helper()
	c, err := r.ClaimIndexJob(jobContext, p.DefaultJobPolicy(), e.Spec(), i.Target())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Only test setup of external records; publication, verification, locking and
// state transitions below always execute the real production Repository.
func buildRecords(t *testing.T, r *repo.MySQL, c p.IndexClaim, e *index.FixtureEmbedding) []p.VectorRecord {
	t.Helper()
	snapshot, err := r.ReadIndexSnapshot(jobContext, c.Execution)
	if err != nil {
		t.Fatal(err)
	}
	files := map[uint64]p.ProjectFile{}
	for _, f := range snapshot.Files {
		files[f.FileID] = f
	}
	inputs := []p.EmbeddingInput{}
	for _, chunk := range snapshot.Chunks {
		if !chunk.Indexable {
			continue
		}
		_, raw, err := p.LocateChunk(files[chunk.FileID], chunk)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, p.EmbeddingInput{ChunkID: chunk.ChunkID, InputHash: *chunk.EmbeddingInputHash, Text: string(raw)})
	}
	vectors, err := e.Embed(jobContext, inputs)
	if err != nil {
		t.Fatal(err)
	}
	records := []p.VectorRecord{}
	b := c.Build
	for _, v := range vectors {
		records = append(records, p.VectorRecord{VectorID: p.VectorIdentity(b.BuildID, v.ChunkID), ChunkID: v.ChunkID, OwnerID: strconv.FormatUint(b.Scope.OwnerID, 10), ProjectID: strconv.FormatUint(b.Scope.ProjectID, 10), VersionID: strconv.FormatUint(b.Scope.VersionID, 10), BuildID: b.BuildID, ManifestHash: b.ManifestHash, EmbeddingInputHash: v.InputHash, EmbeddingProfile: b.Embedding.Profile(), Vector: v.Vector, Visible: true})
	}
	return records
}
func verifiedBuild(t *testing.T, r *repo.MySQL, e *index.FixtureEmbedding, i *index.FixtureIndex) (p.IndexClaim, repo.VerifiedFixtureIndex) {
	t.Helper()
	c := claimIndex(t, r, e, i)
	if err := i.Upsert(jobContext, c.Build, buildRecords(t, r, c, e)); err != nil {
		t.Fatal(err)
	}
	v, err := r.VerifyFixtureIndex(jobContext, c.Execution, i)
	if err != nil {
		t.Fatal(err)
	}
	return c, v
}

func TestIndexFiveFilesFixturePublication(t *testing.T) {
	r, _, _ := repo.NewWorkerTestRepository(t)
	inputs := map[string][]byte{}
	for _, name := range []string{"api/handler/interview/mianshi/engine.go", "api/handler/interview/mianshi/types.go", "chatApp/agent_service/fact/verification_route.go", "internal/service/interviewpersistence/service.go", "internal/service/knowledge/indexing/retrieval_sdk.go"} {
		raw, err := os.ReadFile(filepath.Join("../../..", name))
		if err != nil {
			t.Fatal(err)
		}
		inputs[name] = raw
	}
	s, _, _ := zipUpload(t, r, inputs)
	runParseWorker(t, r)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("fixture-private-v1")
	w := newIndexWorker(t, r, embedding, store)
	out, err := w.RunOnce(jobContext)
	if err != nil || out.Outcome != "fixture_ready" {
		t.Fatal(out, err)
	}
	v, err := r.GetVersion(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	files, err := r.ListFiles(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := parsing.Analyze(jobContext, s.VersionID, *v.ManifestHash, files)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.MarshalIndent(parsed, "", "  ")
	digest := p.HashBytes(raw)
	if digest != "3ec610aca5f44f4828d6e6a32b384c8e51c6e1f69c7b50df70f77ea0e29754d3" {
		t.Fatal("parse baseline drift", digest)
	}
	chunks, err := r.ListChunks(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	covered := 0
	for _, chunk := range chunks {
		_, raw, err := r.ReadReadyChunkSource(jobContext, s, chunk.ChunkID)
		if err != nil || chunk.IndexState != p.Indexed {
			t.Fatal("readback/index state", err)
		}
		covered += len(raw)
	}
	m := indexMarker(t, r, s)
	vectors, err := store.Inspect(jobContext, m.Current)
	if err != nil {
		t.Fatal(err)
	}
	manifest, entries, err := p.NewIndexManifest(m.Current, chunks)
	if err != nil || p.VerifyIndexRecords(manifest, entries, vectors) != nil {
		t.Fatal("actual vector set", err)
	}
	job, err := r.GetJob(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	project, err := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	occ, err := r.ListOccurrences(jobContext, s)
	if err != nil {
		t.Fatal(err)
	}
	targets := 0
	for _, o := range occ {
		if o.Resolution == p.Candidate && o.TargetSymbolID != nil {
			targets++
		}
	}
	stats := embedding.Stats()
	if v.Status != p.Ready || v.ReadyAt == nil || v.EmbeddingProfile == nil || *v.EmbeddingProfile != embedding.Spec().Profile() || job.Status != p.JobSucceeded || job.Attempts != 1 || job.LeaseToken != nil || job.LeaseUntil != nil || job.NextRunAt != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != s.VersionID || m.Attempts != 1 || m.PublishedBuildID != out.BuildID || stats.Inputs != 20 || stats.Calls != 2 || len(vectors) != 20 || covered != 42270 || parsed.Stats.Symbols != 95 || parsed.Stats.References != 507 || parsed.Stats.Exact != 0 || parsed.Stats.Candidate != 440 || parsed.Stats.Unresolved != 67 || len(occ) != 507 || targets != 245 {
		t.Fatal("fixture publication/baseline invariant")
	}
	if v.ExternalModelConsent {
		t.Fatal("fixture changed consent")
	}
	if _, err = r.ResolveProductionIndex(jobContext, s); !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatal("fixture entered production", err)
	}
	if out, err = w.RunOnce(jobContext); err != nil || out.Claimed {
		t.Fatal("published job reclaimed", out, err)
	}
	indexEvidence(t, "real-five-file-index.json", map[string]any{"scope": s, "job_id": job.JobID, "job_status": job.Status, "job_phase": job.Phase, "parse_attempts": job.Attempts, "indexing": m, "active_version_id": project.ActiveVersionID, "version_status": v.Status, "ready_at": v.ReadyAt, "embedding_stats": stats, "vectors": len(vectors), "covered_bytes": covered, "readback": len(chunks), "parse_stats": parsed.Stats, "parse_sha256": digest, "occurrences": len(occ), "candidate_target": targets, "fixture": true, "production_resolution_rejected": true})
	indexEvidence(t, "index-manifest.json", manifest)
	t.Logf("fixture READY: symbols95 occurrence507 chunks20 vectors20 raw42270B readback20/20 embed inputs%d batches%d dim8 parseSHA=%s", stats.Inputs, stats.Calls, digest)
}

func TestIndexRetriesShapesAndIndependentBudget(t *testing.T) {
	results := []any{}
	for _, mode := range []string{"embedding-temporary", "embedding-count", "embedding-dimension", "embedding-nonfinite", "embedding-mapping", "partial", "lost-response", "claim-unknown", "last-crash", "three-failures"} {
		t.Run(mode, func(t *testing.T) {
			r, clock, fault := repo.NewWorkerTestRepository(t)
			s, _, _ := zipUpload(t, r, smallWorkerInputs())
			policy := p.DefaultJobPolicy()
			// Consume all three parse claims, then demonstrate an independent index budget.
			for a := 0; a < 2; a++ {
				c, err := r.ClaimJob(jobContext, policy)
				if err != nil {
					t.Fatal(err)
				}
				if err = r.FailJob(jobContext, c.Execution, policy, p.FailureTemporary); err != nil {
					t.Fatal(err)
				}
				job, _ := r.GetJob(jobContext, s)
				clock(*job.NextRunAt)
			}
			runParseWorker(t, r)
			before := workerState(t, r, s)
			embedding := index.NewFixtureEmbedding(8)
			store := index.NewFixtureIndex("fixture-private-v1")
			w := newIndexWorker(t, r, embedding, store)
			if mode == "claim-unknown" {
				fault(repo.WorkerTestFault{UnknownCommit: true})
				out, err := w.RunOnce(jobContext)
				if err == nil || out.Claimed {
					t.Fatal("unknown claim authority")
				}
				m := indexMarker(t, r, s)
				if m.Attempts != 1 {
					t.Fatal(m.Attempts)
				}
				job, _ := r.GetJob(jobContext, s)
				clock(*job.LeaseUntil)
			} else if mode == "last-crash" {
				for a := 0; a < 3; a++ {
					c := claimIndex(t, r, embedding, store)
					job, _ := r.GetJob(jobContext, s)
					clock(*job.LeaseUntil)
					if c.IndexAttempts != uint32(a+1) {
						t.Fatal(c.IndexAttempts)
					}
				}
				if _, err := r.ClaimIndexJob(jobContext, policy, embedding.Spec(), store.Target()); !errors.Is(err, repo.ErrNoJob) {
					t.Fatal(err)
				}
			} else if mode == "three-failures" {
				for a := 0; a < 3; a++ {
					embedding.SetFault("temporary")
					out, err := w.RunOnce(jobContext)
					if err == nil {
						t.Fatal(out)
					}
					job, _ := r.GetJob(jobContext, s)
					if a < 2 {
						if out.Outcome != "retry" {
							t.Fatal(out)
						}
						clock(*job.NextRunAt)
					} else if out.Outcome != "failed" {
						t.Fatal(out)
					}
				}
			} else {
				if len(mode) > 10 && mode[:10] == "embedding-" {
					embedding.SetFault(mode[10:])
				} else {
					store.SetFault(mode, "", false)
				}
				out, err := w.RunOnce(jobContext)
				if err == nil {
					t.Fatal("fault ignored", out)
				}
				job, _ := r.GetJob(jobContext, s)
				if mode == "embedding-temporary" || mode == "partial" || mode == "lost-response" {
					if out.Outcome != "retry" || job.NextRunAt == nil {
						t.Fatal(out)
					}
					if idle, err := w.RunOnce(jobContext); err != nil || idle.Claimed {
						t.Fatal("early retry")
					}
					clock(*job.NextRunAt)
				} else if out.Outcome != "failed" {
					t.Fatal(out)
				}
			}
			if mode == "embedding-temporary" || mode == "partial" || mode == "lost-response" || mode == "claim-unknown" {
				out, err := w.RunOnce(jobContext)
				if err != nil || out.Outcome != "fixture_ready" {
					t.Fatal(out, err)
				}
			}
			after := workerState(t, r, s)
			if !reflect.DeepEqual(before["manifest"], after["manifest"]) || !reflect.DeepEqual(before["parsing"], after["parsing"]) || !reflect.DeepEqual(before["derivation"], after["derivation"]) || !reflect.DeepEqual(before["occurrence_ids"], after["occurrence_ids"]) || !reflect.DeepEqual(before["chunk_ids"], after["chunk_ids"]) {
				t.Fatal("source/derived identity changed")
			}
			job, _ := r.GetJob(jobContext, s)
			if job.Attempts != 3 {
				t.Fatal("parse budget changed")
			}
			results = append(results, map[string]any{"mode": mode, "after": after, "parse_attempts": job.Attempts, "index_attempts": indexMarker(t, r, s).Attempts})
		})
	}
	indexEvidence(t, "index-retry-results.json", results)
}

func TestIndexActualSetVerification(t *testing.T) {
	results := []any{}
	for _, mode := range []string{"missing", "extra", "wrong-id", "scope", "version", "build", "hash", "profile", "dimension", "nonfinite", "invisible"} {
		t.Run(mode, func(t *testing.T) {
			r, s, _, _, _, _ := indexFixture(t)
			e := index.NewFixtureEmbedding(8)
			i := index.NewFixtureIndex("fixture-private-v1")
			i.SetFault("", mode, false)
			w := newIndexWorker(t, r, e, i)
			out, err := w.RunOnce(jobContext)
			if !errors.Is(err, p.ErrIndexIntegrity) || out.Outcome != "failed" {
				t.Fatal(out, err)
			}
			v, _ := r.GetVersion(jobContext, s)
			project, _ := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
			if v.Status == p.Ready || project.ActiveVersionID != nil {
				t.Fatal("bad index published")
			}
			results = append(results, map[string]any{"fault": mode, "rejected": true, "same_count": mode != "missing" && mode != "extra"})
		})
	}
	indexEvidence(t, "index-verification-results.json", results)
}

func TestIndexTakeoverAndLateExternalWrite(t *testing.T) {
	r, s, clock, _, _, _ := indexFixture(t)
	embedding := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("fixture-private-v1")
	a := claimIndex(t, r, embedding, store)
	records := buildRecords(t, r, a, embedding)
	if err := store.Upsert(jobContext, a.Build, records[:1]); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	store.BeforeUpsert = func(_ context.Context, b p.IndexBuild, _ []p.VectorRecord) error {
		if b.BuildID == a.Build.BuildID {
			close(entered)
			<-release
		}
		return nil
	}
	late := make(chan error, 1)
	go func() { late <- store.Upsert(jobContext, a.Build, records) }()
	<-entered
	job, _ := r.GetJob(jobContext, s)
	clock(*job.LeaseUntil)
	w := newIndexWorker(t, r, embedding, store)
	out, err := w.RunOnce(jobContext)
	if err != nil || out.Outcome != "fixture_ready" || out.BuildID == a.Build.BuildID {
		t.Fatal(out, err)
	}
	close(release)
	if err = <-late; err != nil {
		t.Fatal(err)
	}
	m := indexMarker(t, r, s)
	resolved, resolveErr := r.ResolveFixtureIndex(jobContext, s)
	if resolveErr != nil || resolved.BuildID != out.BuildID {
		t.Fatal("offline resolver selected unpublished build", resolveErr)
	}
	if m.PublishedBuildID != out.BuildID {
		t.Fatal("old build selected")
	}
	if err = r.HeartbeatIndexJob(jobContext, a.Execution, p.DefaultJobPolicy()); err == nil {
		t.Fatal("old heartbeat")
	}
	if err = r.FailIndexJob(jobContext, a.Execution, p.DefaultJobPolicy(), p.FailureTemporary); err == nil {
		t.Fatal("old failure")
	}
	if err = r.PublishFixtureIndex(jobContext, a.Execution, repo.VerifiedFixtureIndex{}); err == nil {
		t.Fatal("untrusted publication receipt")
	}
	old, _ := store.Inspect(jobContext, a.Build)
	current, _ := store.Inspect(jobContext, m.Current)
	if len(old) != len(records) || len(current) != len(records) {
		t.Fatal("builds overwrote one another")
	}
	seen := map[string]bool{}
	for _, x := range old {
		seen[x.VectorID] = true
	}
	for _, x := range current {
		if seen[x.VectorID] {
			t.Fatal("VectorID collision")
		}
	}
	indexEvidence(t, "stale-build-results.json", map[string]any{"scope": s, "old_build": a.Build.BuildID, "published_build": m.PublishedBuildID, "old_vectors": len(old), "published_vectors": len(current), "index_attempts": m.Attempts, "late_write_did_execute": true, "old_mysql_mutations_rejected": true, "production_resolver_rejects_fixture": true})
}

func submitNext(t *testing.T, r *repo.MySQL, request p.SubmitRequest, archive []byte) p.Scope {
	t.Helper()
	service, _ := upload.New(r, upload.DefaultLimits())
	out, err := service.SubmitZIP(jobContext, request, bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	return p.Scope{OwnerID: request.OwnerID, ProjectID: out.ProjectID, VersionID: out.VersionID}
}
func TestIndexAtomicPublicationAndReadyHistory(t *testing.T) {
	records := []any{}
	for _, mode := range []string{"v2-failure", "v2-success", "publication-rollback", "unknown-publication", "index-claim-rollback", "stale-publish", "publish-crosses-expiry"} {
		t.Run(mode, func(t *testing.T) {
			r, s, clock, fault, request, archive := indexFixture(t)
			embedding := index.NewFixtureEmbedding(8)
			store := index.NewFixtureIndex("fixture-private-v1")
			w := newIndexWorker(t, r, embedding, store)
			if mode == "stale-publish" || mode == "publish-crosses-expiry" {
				c, verified := verifiedBuild(t, r, embedding, store)
				if mode == "stale-publish" {
					job, _ := r.GetJob(jobContext, s)
					clock(*job.LeaseUntil)
					b := claimIndex(t, r, embedding, store)
					prior := indexMarker(t, r, s)
					if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); !errors.Is(err, repo.ErrLeaseLost) {
						t.Fatal("old verified build published", err)
					}
					if !reflect.DeepEqual(prior, indexMarker(t, r, s)) {
						t.Fatal("old publish mutated B")
					}
					if err := r.HeartbeatIndexJob(jobContext, c.Execution, p.DefaultJobPolicy()); !errors.Is(err, repo.ErrLeaseLost) {
						t.Fatal(err)
					}
					if b.Build.BuildID == c.Build.BuildID {
						t.Fatal("build reused")
					}
				} else {
					fault(repo.WorkerTestFault{AdvanceOnSQL: "UPDATE `opt2_chunks`", AdvanceBy: 60 * time.Second})
					if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); !errors.Is(err, repo.ErrLeaseLost) {
						t.Fatal("expired publication", err)
					}
					v, _ := r.GetVersion(jobContext, s)
					job, _ := r.GetJob(jobContext, s)
					chunks, _ := r.ListChunks(jobContext, s)
					if v.Status != p.Processing || job.Status != p.JobRunning {
						t.Fatal("expired publish not rolled back")
					}
					for _, chunk := range chunks {
						if chunk.Indexable && chunk.IndexState != p.IndexPending {
							t.Fatal("expired chunk state")
						}
					}
				}
				records = append(records, map[string]any{"scenario": mode, "rejected": true})
				return
			}
			if mode == "index-claim-rollback" {
				fault(repo.WorkerTestFault{SQL: "UPDATE `opt2_import_jobs`"})
				if _, err := w.RunOnce(jobContext); err == nil {
					t.Fatal("claim failure ignored")
				}
				job, _ := r.GetJob(jobContext, s)
				v, _ := r.GetVersion(jobContext, s)
				var all map[string]json.RawMessage
				json.Unmarshal(v.Counts, &all)
				if job.Status != p.JobPending || len(all["Indexing"]) != 0 {
					t.Fatal("partial claim")
				}
				return
			}
			if mode == "publication-rollback" || mode == "unknown-publication" {
				c, verified := verifiedBuild(t, r, embedding, store)
				if mode == "publication-rollback" {
					fault(repo.WorkerTestFault{SQL: "UPDATE `opt2_project_versions`"})
				} else {
					fault(repo.WorkerTestFault{UnknownCommit: true})
				}
				if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); err == nil {
					t.Fatal("unknown/failed publication returned success")
				}
				v, _ := r.GetVersion(jobContext, s)
				job, _ := r.GetJob(jobContext, s)
				project, _ := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
				chunks, _ := r.ListChunks(jobContext, s)
				if mode == "publication-rollback" {
					if v.Status != p.Processing || job.Status != p.JobRunning || project.ActiveVersionID != nil {
						t.Fatal("partial publication")
					}
					for _, chunk := range chunks {
						if chunk.Indexable && chunk.IndexState != p.IndexPending {
							t.Fatal("chunk not rolled back")
						}
					}
					if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); err != nil {
						t.Fatal(err)
					}
				} else {
					if v.Status != p.Ready || job.Status != p.JobSucceeded || project.ActiveVersionID == nil || indexMarker(t, r, s).PublishedBuildID != c.Build.BuildID {
						t.Fatal("unknown state recovery")
					}
				}
				if out, err := w.RunOnce(jobContext); err != nil || out.Claimed {
					t.Fatal("ready reclaimed")
				}
				records = append(records, map[string]any{"scenario": mode, "confirmed_build": indexMarker(t, r, s).PublishedBuildID})
				return
			}
			if _, err := w.RunOnce(jobContext); err != nil {
				t.Fatal(err)
			}
			v1 := indexMarker(t, r, s)
			v1state := workerState(t, r, s)
			chunks, _ := r.ListChunks(jobContext, s)
			if len(chunks) == 0 {
				t.Fatal("no v1 chunks")
			}
			key := "v2"
			request.ProjectID = s.ProjectID
			request.Name = ""
			request.RequestKey = &key
			s2 := submitNext(t, r, request, archive)
			runParseWorker(t, r)
			project, _ := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
			if project.ActiveVersionID == nil || *project.ActiveVersionID != s.VersionID {
				t.Fatal("active switched during build")
			}
			if mode == "v2-failure" {
				embedding.SetFault("dimension")
			}
			out, err := w.RunOnce(jobContext)
			if mode == "v2-failure" {
				if err == nil || out.Outcome != "failed" {
					t.Fatal(out, err)
				}
			} else if err != nil || out.Outcome != "fixture_ready" {
				t.Fatal(out, err)
			}
			project, _ = r.GetProject(jobContext, s.OwnerID, s.ProjectID)
			expected := s2.VersionID
			if mode == "v2-failure" {
				expected = s.VersionID
			}
			if project.ActiveVersionID == nil || *project.ActiveVersionID != expected {
				t.Fatal("active isolation")
			}
			afterV1 := workerState(t, r, s)
			delete(v1state, "active_version_id")
			delete(afterV1, "active_version_id")
			if !reflect.DeepEqual(v1, indexMarker(t, r, s)) || !reflect.DeepEqual(v1state, afterV1) {
				t.Fatal("old READY data changed")
			}
			if _, _, err = r.ReadReadyChunkSource(jobContext, s, chunks[0].ChunkID); err != nil {
				t.Fatal("fixed version read failed", err)
			}
			records = append(records, map[string]any{"scenario": mode, "v1": s, "v2": s2, "active": project.ActiveVersionID, "v1_build": v1.PublishedBuildID, "v2_state": workerState(t, r, s2)})
			_ = clock
		})
	}
	indexEvidence(t, "version-publication-results.json", records)
}

func TestProjectDeletionCleanupAndRevocation(t *testing.T) {
	for _, mode := range []string{"READY", "PROCESSING"} {
		t.Run(mode, func(t *testing.T) {
			r, s, _, fault, _, archive := indexFixture(t)
			embedding := index.NewFixtureEmbedding(8)
			store := index.NewFixtureIndex("fixture-private-v1")
			c, verified := verifiedBuild(t, r, embedding, store)
			vectors, _ := store.Inspect(jobContext, c.Build)
			if mode == "READY" {
				if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); err != nil {
					t.Fatal(err)
				}
			}
			other := submitNext(t, r, p.SubmitRequest{OwnerID: 8, Name: "other-owner"}, archive)
			runParseWorker(t, r)
			if err := r.DeleteProject(jobContext, 8, s.ProjectID); !errors.Is(err, repo.ErrNotFound) {
				t.Fatal("wrong owner deletion", err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			store.BeforeUpsert = func(_ context.Context, _ p.IndexBuild, _ []p.VectorRecord) error {
				close(entered)
				<-release
				return nil
			}
			late := make(chan error, 1)
			go func() { late <- store.Upsert(jobContext, c.Build, vectors) }()
			<-entered
			if err := r.DeleteProject(jobContext, s.OwnerID, s.ProjectID); err != nil {
				t.Fatal(err)
			}
			if err := r.DeleteProject(jobContext, s.OwnerID, s.ProjectID); err != nil {
				t.Fatal("repeat delete", err)
			}
			checks := []func() error{func() error { _, e := r.GetProject(jobContext, s.OwnerID, s.ProjectID); return e }, func() error { _, e := r.GetVersion(jobContext, s); return e }, func() error { _, e := r.ListFiles(jobContext, s); return e }, func() error { _, e := r.ListSymbols(jobContext, s); return e }, func() error { _, e := r.ListOccurrences(jobContext, s); return e }, func() error { _, e := r.ListChunks(jobContext, s); return e }, func() error { _, _, e := r.ReadChunkSource(jobContext, s, vectors[0].ChunkID); return e }, func() error { _, e := r.ResolveProductionIndex(jobContext, s); return e }, func() error { return r.PublishFixtureIndex(jobContext, c.Execution, verified) }}
			for n, check := range checks {
				if err := check(); !errors.Is(err, repo.ErrNotFound) {
					t.Fatalf("deleted read/write %d: %v", n, err)
				}
			}
			cleaner := index.Cleaner{Repository: r, Indexes: map[p.IndexTarget]p.IndexAdapter{store.Target(): store}}
			store.SetFault("", "", true)
			if err := cleaner.RunProject(jobContext, s.OwnerID, s.ProjectID); !errors.Is(err, p.ErrIndexTemporary) {
				t.Fatal("cleanup error lost", err)
			}
			if _, err := r.GetProject(jobContext, s.OwnerID, s.ProjectID); !errors.Is(err, repo.ErrNotFound) {
				t.Fatal("cleanup failure restored access")
			}
			store.SetFault("", "", false)
			fault(repo.WorkerTestFault{SQL: "DELETE FROM `opt2_symbols`"})
			if err := cleaner.RunProject(jobContext, s.OwnerID, s.ProjectID); err == nil {
				t.Fatal("partial mysql cleanup error ignored")
			}
			if err := cleaner.RunProject(jobContext, s.OwnerID, s.ProjectID); err != nil {
				t.Fatal(err)
			}
			close(release)
			if err := <-late; err != nil {
				t.Fatal(err)
			}
			residue, _ := store.Inspect(jobContext, c.Build)
			if len(residue) == 0 {
				t.Fatal("late write not exercised")
			}
			if err := r.PublishFixtureIndex(jobContext, c.Execution, verified); err == nil {
				t.Fatal("deleted build republished")
			}
			if err := cleaner.RunProject(jobContext, s.OwnerID, s.ProjectID); err != nil {
				t.Fatal(err)
			}
			residue, _ = store.Inspect(jobContext, c.Build)
			if len(residue) != 0 {
				t.Fatal("late residue not cleared")
			}
			audit := repo.IndexDeletionAuditForTest(t, r, s.OwnerID, s.ProjectID)
			for _, n := range audit["physical_rows"].(map[string]int64) {
				if n != 0 {
					t.Fatal("source data remains", audit)
				}
			}
			plan, err := r.ReadCleanupPlan(jobContext, s.OwnerID, s.ProjectID)
			if err != nil || len(plan.Targets) != 1 {
				t.Fatal("lost tombstone targets", err)
			}
			if _, err = r.GetVersion(jobContext, other); err != nil {
				t.Fatal("other owner harmed", err)
			}
			indexEvidence(t, "deletion-"+mode+".json", map[string]any{"scope": s, "build": c.Build.BuildID, "other_scope": other, "read_checks": len(checks), "cleanup_plan": plan, "physical_audit": audit, "late_write_reappeared": true, "repeat_cleanup_empty": true, "permanent_external_erasure_claimed": false})
		})
	}
}

type limitedEmbedding struct {
	base *index.FixtureEmbedding
	spec p.EmbeddingSpec
}

func (e limitedEmbedding) Spec() p.EmbeddingSpec { return e.spec }
func (e limitedEmbedding) Embed(c context.Context, in []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	return e.base.Embed(c, in)
}
func TestIndexResourcePrivacyAndLifecycle(t *testing.T) {
	t.Run("nonindexable-and-no-consent", func(t *testing.T) {
		r, _, _ := repo.NewWorkerTestRepository(t)
		s, _, _ := zipUpload(t, r, map[string][]byte{"a.go": []byte("package p\nfunc F(){}"), "blank.md": []byte(" \r\n\t")})
		runParseWorker(t, r)
		e := index.NewFixtureEmbedding(8)
		i := index.NewFixtureIndex("fixture-private-v1")
		if _, err := newIndexWorker(t, r, e, i).RunOnce(jobContext); err != nil {
			t.Fatal(err)
		}
		chunks, _ := r.ListChunks(jobContext, s)
		count := 0
		for _, c := range chunks {
			if c.Indexable {
				count++
			} else if c.IndexState != p.IndexSkipped {
				t.Fatal(c.IndexState)
			}
		}
		if e.Stats().Inputs != count {
			t.Fatal("blank sent")
		}
		v, _ := r.GetVersion(jobContext, s)
		if v.ExternalModelConsent {
			t.Fatal("consent changed")
		}
	})
	t.Run("external-denied", func(t *testing.T) {
		r, _, _, _, _, _ := indexFixture(t)
		e := index.NewFixtureEmbedding(8)
		spec := e.Spec()
		spec.External = true
		spec.Fixture = false
		i := index.NewFixtureIndex("fixture-private-v1")
		w, err := index.New(r, limitedEmbedding{e, spec}, i, index.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.RunOnce(jobContext); !errors.Is(err, p.ErrEmbeddingConsent) {
			t.Fatal(err)
		}
		if e.Stats().Calls != 0 {
			t.Fatal("unauthorized outgoing request")
		}
		if err = p.CheckEmbeddingUse(spec, true); !errors.Is(err, p.ErrProductionIndexDisabled) {
			t.Fatal("unverified production enabled")
		}
	})
	t.Run("no-truncation", func(t *testing.T) {
		r, _, _, _, _, _ := indexFixture(t)
		e := index.NewFixtureEmbedding(8)
		spec := e.Spec()
		spec.MaxInputBytes = 4
		i := index.NewFixtureIndex("fixture-private-v1")
		w, err := index.New(r, limitedEmbedding{e, spec}, i, index.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		out, err := w.RunOnce(jobContext)
		if !errors.Is(err, p.ErrDerivedLimit) || out.Outcome != "failed" || e.Stats().Calls != 0 {
			t.Fatal(out, err)
		}
	})
	t.Run("active-heartbeat-cancel", func(t *testing.T) {
		r, s, _, _, _, _ := indexFixture(t)
		cfg := index.DefaultConfig()
		cfg.HeartbeatInterval = time.Millisecond
		i := index.NewFixtureIndex("fixture-private-v1")
		i.BeforeUpsert = func(ctx context.Context, _ p.IndexBuild, _ []p.VectorRecord) error { <-ctx.Done(); return ctx.Err() }
		w, err := index.New(r, index.NewFixtureEmbedding(8), i, cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(jobContext, 20*time.Millisecond)
		defer cancel()
		out, err := w.RunOnce(ctx)
		if !errors.Is(err, context.DeadlineExceeded) || out.Outcome != "cancelled" {
			t.Fatal(out, err)
		}
		job, err := r.GetJob(jobContext, s)
		if err != nil || job.Status != p.JobRunning {
			t.Fatal("shutdown marked terminal", err)
		}
	})
	t.Run("profile-stable-after-retry", func(t *testing.T) {
		r, s, clock, _, _, _ := indexFixture(t)
		e := index.NewFixtureEmbedding(8)
		i := index.NewFixtureIndex("fixture-private-v1")
		w := newIndexWorker(t, r, e, i)
		e.SetFault("temporary")
		if out, err := w.RunOnce(jobContext); err == nil || out.Outcome != "retry" {
			t.Fatal(out, err)
		}
		prior := indexMarker(t, r, s)
		job, _ := r.GetJob(jobContext, s)
		clock(*job.NextRunAt)
		other := index.NewFixtureEmbedding(16)
		if _, err := newIndexWorker(t, r, other, i).RunOnce(jobContext); !errors.Is(err, repo.ErrConflict) {
			t.Fatal("profile silently changed", err)
		}
		if !reflect.DeepEqual(prior, indexMarker(t, r, s)) || other.Stats().Calls != 0 {
			t.Fatal("profile drift wrote data")
		}
		if _, err := w.RunOnce(jobContext); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("idle-cancel", func(t *testing.T) {
		r, _, _ := repo.NewWorkerTestRepository(t)
		cfg := index.DefaultConfig()
		cfg.PollInterval = time.Millisecond
		w, err := index.New(r, index.NewFixtureEmbedding(8), index.NewFixtureIndex("fixture-private-v1"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(jobContext, 5*time.Millisecond)
		defer cancel()
		if err = w.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	})
}
