package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	service "ai-eino-interview-agent/internal/service/project"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	worker "ai-eino-interview-agent/internal/service/project/worker"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

var jobContext = context.Background()

func workerState(t *testing.T, r *repo.MySQL, s p.Scope) map[string]any {
	t.Helper()
	job, e := r.GetJob(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.GetVersion(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	project, e := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	occ, e := r.ListOccurrences(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e := r.ListChunks(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	occIDs, chunkIDs := []uint64{}, []string{}
	for _, o := range occ {
		occIDs = append(occIDs, o.OccurrenceID)
	}
	for _, c := range chunks {
		chunkIDs = append(chunkIDs, c.ChunkID)
	}
	var counts map[string]json.RawMessage
	json.Unmarshal(v.Counts, &counts)
	fingerprint := ""
	if job.LeaseToken != nil {
		fingerprint = string(p.HashBytes([]byte(*job.LeaseToken)))
	}
	return map[string]any{"job_id": job.JobID, "scope": s, "job_status": job.Status, "phase": job.Phase, "attempts": job.Attempts, "token_fingerprint": fingerprint, "lease_until": job.LeaseUntil, "next_run_at": job.NextRunAt, "version_status": v.Status, "active_version_id": project.ActiveVersionID, "manifest": v.ManifestHash, "parsing": counts["Parsing"], "derivation": counts["Derivation"], "symbols": len(symbols), "occurrences": len(occ), "chunks": len(chunks), "occurrence_ids": occIDs, "chunk_ids": chunkIDs}
}
func workerEvidence(t *testing.T, name string, value any) {
	t.Helper()
	writeJSONEvidence(t, evidenceOutputDir(t, "STAGE25_WORKER_EVIDENCE_DIR"), name, value)
}
func smallWorkerInputs() map[string][]byte {
	return map[string][]byte{"a.go": []byte("package p\nfunc A(){B()}\n"), "b.go": []byte("package p\nfunc B(){}\n"), "readme.md": []byte("# project"), "other.py": []byte("def f(): pass")}
}
func TestWorkerCheckpointRecoveryAndNestedFencing(t *testing.T) {
	records := []any{}
	for _, checkpoint := range []string{"uploaded", "parse-committed", "derivation-committed"} {
		t.Run(checkpoint, func(t *testing.T) {
			var tokenHistory []string
			r, setTime, _ := repo.NewWorkerTestRepository(t, &tokenHistory)
			scope, _, _ := zipUpload(t, r, smallWorkerInputs())
			policy := p.DefaultJobPolicy()
			initial := workerState(t, r, scope)
			var before map[string]any
			var symbolIDs []uint64
			var oldToken string
			var staleRepo *repo.MySQL
			if checkpoint != "uploaded" {
				claimed, e := r.ClaimJob(jobContext, policy)
				if e != nil {
					t.Fatal(e)
				}
				oldToken = claimed.Execution.LeaseToken
				staleRepo, e = r.WithJobExecution(claimed.Execution)
				if e != nil {
					t.Fatal(e)
				}
				parser, _ := parsing.New(staleRepo)
				if _, e = parser.ParseVersion(jobContext, scope); e != nil {
					t.Fatal(e)
				}
				symbols, e := r.ListSymbols(jobContext, scope)
				if e != nil {
					t.Fatal(e)
				}
				for _, s := range symbols {
					symbolIDs = append(symbolIDs, s.SymbolID)
				}
				if checkpoint == "derivation-committed" {
					if e = r.AdvanceJobPhase(jobContext, claimed.Execution); e != nil {
						t.Fatal(e)
					}
					builder, _ := service.NewDerivation(staleRepo, p.DefaultSplitterConfig())
					if _, e = builder.BuildDerivedKnowledge(jobContext, scope); e != nil {
						t.Fatal(e)
					}
				}
				before = workerState(t, r, scope)
				setTime(*claimed.Job.LeaseUntil)
			} else {
				before = workerState(t, r, scope)
			}
			w, e := worker.New(r, worker.DefaultConfig())
			if e != nil {
				t.Fatal(e)
			}
			out, e := w.RunOnce(jobContext)
			if e != nil || out.Outcome != "index_pending" {
				t.Fatal(out, e)
			}
			after := workerState(t, r, scope)
			if !reflect.DeepEqual(initial["manifest"], after["manifest"]) || after["version_status"] != p.Processing || after["active_version_id"] != (*uint64)(nil) {
				t.Fatal("snapshot or publication changed")
			}
			expectedClaims := 1
			if checkpoint != "uploaded" {
				expectedClaims = 2
			}
			if len(tokenHistory) != expectedClaims {
				t.Fatal("committed claim identities", tokenHistory)
			}
			job, e := r.GetJob(jobContext, scope)
			if e != nil {
				t.Fatal(e)
			}
			if job.Status != p.JobPending || job.Phase != p.JobPhaseIndex || job.LeaseToken != nil || job.LeaseUntil != nil || job.NextRunAt != nil {
				t.Fatal("handoff", job)
			}
			if checkpoint != "uploaded" {
				symbols, e := r.ListSymbols(jobContext, scope)
				if e != nil {
					t.Fatal(e)
				}
				ids := []uint64{}
				for _, s := range symbols {
					ids = append(ids, s.SymbolID)
				}
				if !reflect.DeepEqual(ids, symbolIDs) || !reflect.DeepEqual(before["parsing"], after["parsing"]) {
					t.Fatal("parse not reused")
				}
				if checkpoint == "derivation-committed" && (!reflect.DeepEqual(before["derivation"], after["derivation"]) || !reflect.DeepEqual(before["occurrence_ids"], after["occurrence_ids"]) || !reflect.DeepEqual(before["chunk_ids"], after["chunk_ids"])) {
					t.Fatal("derived not reused")
				}
				// The old bound repository is deliberately reused through the real nested
				// BuildDerivedKnowledge -> ParseVersion -> SaveParseResult chain.
				staleBuilder, _ := service.NewDerivation(staleRepo, p.DefaultSplitterConfig())
				if _, e = staleBuilder.BuildDerivedKnowledge(jobContext, scope); e == nil {
					t.Fatal("nested stale execution accepted")
				}
			}
			again, e := w.RunOnce(jobContext)
			if e != nil || again.Claimed {
				t.Fatal("INDEX consumed again", again, e)
			}
			records = append(records, map[string]any{"checkpoint": checkpoint, "committed_token_fingerprints": tokenHistory, "initial": initial, "before_restart": before, "after": after, "existing_symbol_ids_preserved": true, "old_token_was_present": oldToken != "", "no_duplicate_insert": true})
		})
	}
	workerEvidence(t, "checkpoint-recovery-results.json", records)
}
func TestWorkerFailuresCancellationAndRunLifecycle(t *testing.T) {
	t.Run("temporary-symbol-failure", func(t *testing.T) {
		r, setTime, fault := repo.NewWorkerTestRepository(t)
		scope, _, _ := zipUpload(t, r, smallWorkerInputs())
		fault(repo.WorkerTestFault{SQL: "INSERT INTO `opt2_symbols`", After: 1})
		w, _ := worker.New(r, worker.DefaultConfig())
		result, e := w.RunOnce(jobContext)
		if e == nil || result.Outcome != "retry" || result.Failure != p.FailureTemporary {
			t.Fatal(result, e)
		}
		job, e := r.GetJob(jobContext, scope)
		if e != nil {
			t.Fatal(e)
		}
		if job.Attempts != 1 || job.NextRunAt == nil {
			t.Fatal(job)
		}
		setTime(*job.NextRunAt)
		result, e = w.RunOnce(jobContext)
		if e != nil || result.Outcome != "index_pending" {
			t.Fatal(result, e)
		}
	})
	t.Run("phase-update-failure", func(t *testing.T) {
		r, setTime, fault := repo.NewWorkerTestRepository(t)
		scope, _, _ := zipUpload(t, r, smallWorkerInputs())
		fault(repo.WorkerTestFault{SQL: "UPDATE `opt2_import_jobs`", After: 1})
		w, _ := worker.New(r, worker.DefaultConfig())
		result, e := w.RunOnce(jobContext)
		if e == nil || result.Outcome != "retry" {
			t.Fatal(result, e)
		}
		job, e := r.GetJob(jobContext, scope)
		if e != nil {
			t.Fatal(e)
		}
		if job.Phase != p.JobPhaseParse || job.NextRunAt == nil {
			t.Fatal(job)
		}
		before := workerState(t, r, scope)
		if before["symbols"].(int) == 0 {
			t.Fatal("parse checkpoint lost")
		}
		setTime(*job.NextRunAt)
		if _, e = w.RunOnce(jobContext); e != nil {
			t.Fatal(e)
		}
		after := workerState(t, r, scope)
		if !reflect.DeepEqual(before["parsing"], after["parsing"]) {
			t.Fatal("parse duplicated")
		}
	})
	t.Run("cancel-active-job", func(t *testing.T) {
		r, setTime, fault := repo.NewWorkerTestRepository(t)
		scope, _, _ := zipUpload(t, r, smallWorkerInputs())
		fault(repo.WorkerTestFault{BlockSQL: "FROM `opt2_project_files`"})
		w, _ := worker.New(r, worker.DefaultConfig())
		ctx, cancel := context.WithTimeout(jobContext, 15*time.Millisecond)
		defer cancel()
		result, e := w.RunOnce(ctx)
		if !errors.Is(e, context.DeadlineExceeded) || result.Outcome != "cancelled" {
			t.Fatal(result, e)
		}
		fault(repo.WorkerTestFault{})
		job, e := r.GetJob(jobContext, scope)
		if e != nil || job.Status != p.JobRunning {
			t.Fatal("shutdown marked terminal", job, e)
		}
		setTime(*job.LeaseUntil)
		if _, e = w.RunOnce(jobContext); e != nil {
			t.Fatal(e)
		}
	})
	t.Run("idle-loop-cancel", func(t *testing.T) {
		r, _, _ := repo.NewWorkerTestRepository(t)
		cfg := worker.DefaultConfig()
		cfg.PollInterval = time.Millisecond
		w, _ := worker.New(r, cfg)
		ctx, cancel := context.WithTimeout(jobContext, 5*time.Millisecond)
		defer cancel()
		if e := w.Run(ctx); !errors.Is(e, context.DeadlineExceeded) {
			t.Fatal(e)
		}
	})
	t.Run("unknown-handoff", func(t *testing.T) {
		r, _, fault := repo.NewWorkerTestRepository(t)
		scope, _, _ := zipUpload(t, r, smallWorkerInputs())
		c, e := r.ClaimJob(jobContext, p.DefaultJobPolicy())
		if e != nil {
			t.Fatal(e)
		}
		bound, _ := r.WithJobExecution(c.Execution)
		parser, _ := parsing.New(bound)
		if _, e = parser.ParseVersion(jobContext, scope); e != nil {
			t.Fatal(e)
		}
		if e = r.AdvanceJobPhase(jobContext, c.Execution); e != nil {
			t.Fatal(e)
		}
		builder, _ := service.NewDerivation(bound, p.DefaultSplitterConfig())
		if _, e = builder.BuildDerivedKnowledge(jobContext, scope); e != nil {
			t.Fatal(e)
		}
		fault(repo.WorkerTestFault{UnknownCommit: true})
		if e = r.CompleteDerivationJob(jobContext, c.Execution); e == nil {
			t.Fatal("unknown handoff returned success")
		}
		job, e := r.GetJob(jobContext, scope)
		if e != nil || job.Phase != p.JobPhaseIndex {
			t.Fatal(job, e)
		}
		if _, e = r.ClaimJob(jobContext, p.DefaultJobPolicy()); !errors.Is(e, repo.ErrNoJob) {
			t.Fatal(e)
		}
	})
}
func TestRealFiveFileWorkerIntegration(t *testing.T) {
	r, _, _ := repo.NewWorkerTestRepository(t)
	names := []string{"api/handler/interview/mianshi/engine.go", "api/handler/interview/mianshi/types.go", "chatApp/agent_service/fact/verification_route.go", "internal/service/interviewpersistence/service.go", "internal/service/knowledge/indexing/retrieval_sdk.go"}
	inputs := map[string][]byte{}
	for _, name := range names {
		raw, e := os.ReadFile(filepath.Join("../../..", name))
		if e != nil {
			t.Fatal(e)
		}
		inputs[name] = raw
	}
	scope, _, _ := zipUpload(t, r, inputs)
	before := workerState(t, r, scope)
	w, _ := worker.New(r, worker.DefaultConfig())
	result, e := w.RunOnce(jobContext)
	if e != nil || result.Outcome != "index_pending" {
		t.Fatal(result, e)
	}
	after := workerState(t, r, scope)
	version, files, e := r.ReadFrozenSnapshot(jobContext, scope)
	if e != nil {
		t.Fatal(e)
	}
	parsed, _, e := parsing.Analyze(jobContext, scope.VersionID, *version.ManifestHash, files)
	if e != nil {
		t.Fatal(e)
	}
	encoded, _ := json.MarshalIndent(parsed, "", "  ")
	sum := sha256.Sum256(encoded)
	digest := hex.EncodeToString(sum[:])
	if digest != "3ec610aca5f44f4828d6e6a32b384c8e51c6e1f69c7b50df70f77ea0e29754d3" {
		t.Fatal("parse baseline drift", digest)
	}
	chunks, e := r.ListChunks(jobContext, scope)
	if e != nil {
		t.Fatal(e)
	}
	var covered uint64
	for _, c := range chunks {
		_, raw, e := r.ReadChunkSource(jobContext, scope, c.ChunkID)
		if e != nil || p.HashBytes(raw) != c.ContentHash || c.IndexState != p.IndexPending {
			t.Fatal("source/index state", e)
		}
		covered += uint64(len(raw))
	}
	occ, e := r.ListOccurrences(jobContext, scope)
	if e != nil {
		t.Fatal(e)
	}
	candidateTarget := 0
	for _, o := range occ {
		if o.Resolution == p.Candidate && o.TargetSymbolID != nil {
			candidateTarget++
		}
	}
	if parsed.Stats.Symbols != 95 || parsed.Stats.References != 507 || len(occ) != 507 || candidateTarget != 245 || len(chunks) != 20 || covered != 42270 || version.Status != p.Processing || version.EmbeddingProfile != nil {
		t.Fatal("baseline or status changed")
	}
	project, e := r.GetProject(jobContext, scope.OwnerID, scope.ProjectID)
	if e != nil || project.ActiveVersionID != nil {
		t.Fatal("published prematurely")
	}
	job, e := r.GetJob(jobContext, scope)
	if e != nil || job.Attempts != 1 || job.Status != p.JobPending || job.Phase != p.JobPhaseIndex || job.LeaseToken != nil || job.LeaseUntil != nil {
		t.Fatal("handoff state", e)
	}
	workerEvidence(t, "real-five-file-worker.json", map[string]any{"before": before, "after": after, "result": result, "parse_stats": parsed.Stats, "parse_json_sha256": digest, "occurrences": len(occ), "candidate_with_target": candidateTarget, "chunks": len(chunks), "covered_bytes": covered, "readback_passed": len(chunks), "embedding_profile": version.EmbeddingProfile, "active_version_id": project.ActiveVersionID})
	t.Logf("real Worker symbols=%d references=%d occurrences=%d candidate_target=%d chunks=%d covered=%d readback=20/20 job=%s/%s attempts=%d version=%s parse_sha=%s", parsed.Stats.Symbols, parsed.Stats.References, len(occ), candidateTarget, len(chunks), covered, job.Status, job.Phase, job.Attempts, version.Status, digest)
}
