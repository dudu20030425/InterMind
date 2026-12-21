package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func jobClock(m *memoryDB) time.Time {
	m.now = time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	return m.now
}
func claim(t *testing.T, r *MySQL, policy p.JobPolicy) p.ClaimedJob {
	t.Helper()
	c, e := r.ClaimJob(ctx, policy)
	return ok(t, c, e)
}
func jobState(t *testing.T, r *MySQL, s p.Scope) map[string]any {
	t.Helper()
	job, e := r.GetJob(ctx, s)
	job = ok(t, job, e)
	v, e := r.GetVersion(ctx, s)
	v = ok(t, v, e)
	token := ""
	if job.LeaseToken != nil {
		token = string(p.HashBytes([]byte(*job.LeaseToken)))
	}
	return map[string]any{"job_id": job.JobID, "scope": s, "status": job.Status, "phase": job.Phase, "attempts": job.Attempts, "token_fingerprint": token, "lease_until": job.LeaseUntil, "next_run_at": job.NextRunAt, "last_error": job.LastError, "version_status": v.Status}
}
func writeJobEvidence(t *testing.T, name string, value any) {
	t.Helper()
	b, e := json.MarshalIndent(value, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	if configured := os.Getenv("STAGE25_JOB_EVIDENCE_DIR"); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
		t.Fatal(e)
	}
}
func TestAtomicClaimHeartbeatAndTakeover(t *testing.T) {
	r, m, s, _ := parseFixture(t)
	base := jobClock(m)
	policy := p.DefaultJobPolicy()
	start := len(m.queries)
	a := claim(t, r, policy)
	first := jobState(t, r, s)
	if a.Job.Status != p.JobRunning || a.Job.Phase != p.JobPhaseParse || a.Job.Attempts != 1 || !a.Execution.Valid() || a.Job.LeaseUntil == nil || !a.Job.LeaseUntil.Equal(base.Add(policy.LeaseDuration)) {
		t.Fatal("claim state")
	}
	if _, e := r.ClaimJob(ctx, policy); !errors.Is(e, ErrNoJob) {
		t.Fatal("two valid owners", e)
	}
	m.now = base.Add(10 * time.Second)
	if e := r.HeartbeatJob(ctx, a.Execution, policy); e != nil {
		t.Fatal(e)
	}
	renewed := jobState(t, r, s)
	job, e := r.GetJob(ctx, s)
	job = ok(t, job, e)
	if job.Attempts != 1 || !job.LeaseUntil.Equal(m.now.Add(policy.LeaseDuration)) {
		t.Fatal(job)
	}
	wrong := a.Execution
	wrong.LeaseToken = string(p.HashBytes([]byte("wrong")))
	if e = r.AdvanceJobPhase(ctx, wrong); !errors.Is(e, ErrLeaseLost) {
		t.Fatal(e)
	}
	m.now = *job.LeaseUntil
	if e = r.HeartbeatJob(ctx, a.Execution, policy); !errors.Is(e, ErrLeaseLost) {
		t.Fatal("expired token renewed", e)
	}
	b := claim(t, r, policy)
	before := cloneTables(m.tables)
	if a.Execution.LeaseToken == b.Execution.LeaseToken || b.Job.Attempts != 2 {
		t.Fatal("takeover")
	}
	if e = r.FailJob(ctx, a.Execution, policy, p.FailureTemporary); !errors.Is(e, ErrLeaseLost) {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(before, m.tables) {
		t.Fatal("old failure changed B")
	}
	locks := []string{}
	for _, q := range m.queries[start:] {
		if strings.Contains(q, "FOR UPDATE") {
			locks = append(locks, tableOf(q))
		}
	}
	if len(locks) < 3 || locks[0] != "opt2_projects" || locks[1] != "opt2_project_versions" || locks[2] != "opt2_import_jobs" {
		t.Fatal("lock order", locks)
	}
	writeJobEvidence(t, "claim-heartbeat-results.json", map[string]any{"first": first, "renewed": renewed, "takeover": jobState(t, r, s), "token_changed": true, "old_failure_rejected": true, "lock_order": locks[:3], "sql": m.queries[start:]})
}
func TestRetryBudgetAndExpiredFinalAttempt(t *testing.T) {
	policy := p.DefaultJobPolicy()
	records := []any{}
	for _, mode := range []string{"retry-failures", "last-worker-crash", "deterministic"} {
		t.Run(mode, func(t *testing.T) {
			r, m, s, _ := parseFixture(t)
			jobClock(m)
			for attempt := uint32(1); attempt <= policy.MaxAttempts; attempt++ {
				c := claim(t, r, policy)
				if c.Job.Attempts != attempt {
					t.Fatal("attempt count")
				}
				if mode == "deterministic" {
					if e := r.FailJob(ctx, c.Execution, policy, p.FailureIntegrity); e != nil {
						t.Fatal(e)
					}
					break
				}
				if mode == "last-worker-crash" && attempt == policy.MaxAttempts {
					m.now = *c.Job.LeaseUntil
					if _, e := r.ClaimJob(ctx, policy); !errors.Is(e, ErrNoJob) {
						t.Fatal(e)
					}
					break
				}
				if e := r.FailJob(ctx, c.Execution, policy, p.FailureTemporary); e != nil {
					t.Fatal(e)
				}
				job, e := r.GetJob(ctx, s)
				job = ok(t, job, e)
				if attempt < policy.MaxAttempts {
					delay := policy.FirstRetryDelay
					if attempt == 2 {
						delay = policy.SecondRetryDelay
					}
					if job.NextRunAt == nil || !job.NextRunAt.Equal(m.now.Add(delay)) || job.LeaseToken != nil || job.LeaseUntil != nil {
						t.Fatal("retry state")
					}
					if _, e = r.ClaimJob(ctx, policy); !errors.Is(e, ErrNoJob) {
						t.Fatal("early retry", e)
					}
					m.now = *job.NextRunAt
				}
			}
			job, e := r.GetJob(ctx, s)
			job = ok(t, job, e)
			version, e := r.GetVersion(ctx, s)
			version = ok(t, version, e)
			if job.Status != p.JobFailed || version.Status != p.Failed || job.LeaseToken != nil {
				t.Fatal("nonterminal exhausted job", job)
			}
			if mode == "deterministic" && job.Attempts != 1 {
				t.Fatal("wasted deterministic retries")
			}
			records = append(records, map[string]any{"scenario": mode, "final": jobState(t, r, s)})
		})
	}
	writeJobEvidence(t, "retry-budget-results.json", records)
}
func TestActualParseAndDerivedFencing(t *testing.T) {
	policy := p.DefaultJobPolicy()
	t.Run("parse-and-low-level", func(t *testing.T) {
		r, m, s, result := parseFixture(t)
		jobClock(m)
		a := claim(t, r, policy)
		boundA, e := r.WithJobExecution(a.Execution)
		boundA = ok(t, boundA, e)
		m.now = *a.Job.LeaseUntil
		b := claim(t, r, policy)
		before := cloneTables(m.tables)
		if _, e = r.SaveParseResult(ctx, s, result); !errors.Is(e, ErrLeaseRequired) {
			t.Fatal("uncredentialed parse bypass", e)
		}
		if _, e = boundA.SaveParseResult(ctx, s, result); !errors.Is(e, ErrLeaseLost) {
			t.Fatal("stale parse wrote", e)
		}
		if _, e = boundA.SaveSymbol(ctx, s, result.Symbols[0].Symbol); !errors.Is(e, ErrLeaseLost) {
			t.Fatal("stale low-level wrote", e)
		}
		if !reflect.DeepEqual(before, m.tables) {
			t.Fatal("stale parse changed data")
		}
		boundB, e := r.WithJobExecution(b.Execution)
		boundB = ok(t, boundB, e)
		if _, e = boundB.SaveParseResult(ctx, s, result); e != nil {
			t.Fatal(e)
		}
	})
	t.Run("derived", func(t *testing.T) {
		r, m, s, parsed, receipt, result := derivationFixture(t)
		jobClock(m)
		a := claim(t, r, policy)
		if e := r.AdvanceJobPhase(ctx, a.Execution); e != nil {
			t.Fatal(e)
		}
		boundA, e := r.WithJobExecution(a.Execution)
		boundA = ok(t, boundA, e)
		m.now = *a.Job.LeaseUntil
		b := claim(t, r, policy)
		before := cloneTables(m.tables)
		if _, e = r.SaveDerivedResult(ctx, s, parsed, receipt, result); !errors.Is(e, ErrLeaseRequired) {
			t.Fatal("uncredentialed derived bypass", e)
		}
		if _, e = boundA.SaveDerivedResult(ctx, s, parsed, receipt, result); !errors.Is(e, ErrLeaseLost) {
			t.Fatal("stale derived wrote", e)
		}
		if _, e = boundA.SaveOccurrence(ctx, s, result.Occurrences[0]); !errors.Is(e, ErrLeaseLost) {
			t.Fatal("stale occurrence wrote", e)
		}
		if _, e = boundA.SaveChunk(ctx, s, result.Chunks[0].Chunk); !errors.Is(e, ErrLeaseLost) {
			t.Fatal("stale chunk wrote", e)
		}
		if !reflect.DeepEqual(before, m.tables) {
			t.Fatal("stale derived changed data")
		}
		boundB, e := r.WithJobExecution(b.Execution)
		boundB = ok(t, boundB, e)
		if _, e = boundB.SaveDerivedResult(ctx, s, parsed, receipt, result); e != nil {
			t.Fatal(e)
		}
		if e = r.CompleteDerivationJob(ctx, b.Execution); e != nil {
			t.Fatal(e)
		}
		job, e := r.GetJob(ctx, s)
		job = ok(t, job, e)
		if job.Phase != p.JobPhaseIndex || job.Status != p.JobPending || job.LeaseToken != nil || job.Attempts != 2 {
			t.Fatal("bad handoff")
		}
		if _, e = r.ClaimJob(ctx, policy); !errors.Is(e, ErrNoJob) {
			t.Fatal("INDEX re-claimed", e)
		}
		writeJobEvidence(t, "stale-worker-results.json", map[string]any{"parse_write_rejected": true, "derived_write_rejected": true, "low_level_write_rejected": true, "token_changed": a.Execution.LeaseToken != b.Execution.LeaseToken, "final": jobState(t, r, s)})
	})
}
func TestClaimUnknownCommitAndEndOfTransactionExpiry(t *testing.T) {
	policy := p.DefaultJobPolicy()
	t.Run("claim-rollback", func(t *testing.T) {
		r, m, _, _ := parseFixture(t)
		jobClock(m)
		before := cloneTables(m.tables)
		m.failSQL = "UPDATE `opt2_project_versions`"
		if value, e := r.ClaimJob(ctx, policy); e == nil || value.Execution.Valid() {
			t.Fatal("claim false success")
		}
		if !reflect.DeepEqual(before, m.tables) {
			t.Fatal("claim partially committed")
		}
	})
	t.Run("unknown-claim", func(t *testing.T) {
		r, m, s, _ := parseFixture(t)
		jobClock(m)
		m.loseCommit = true
		if value, e := r.ClaimJob(ctx, policy); e == nil || value.Execution.Valid() {
			t.Fatal("unknown claim returned authority")
		}
		if _, e := r.ClaimJob(ctx, policy); !errors.Is(e, ErrNoJob) {
			t.Fatal(e)
		}
		job, e := r.GetJob(ctx, s)
		job = ok(t, job, e)
		if job.Attempts != 1 {
			t.Fatal("blind claim duplicated attempt")
		}
		m.now = *job.LeaseUntil
		if c := claim(t, r, policy); c.Job.Attempts != 2 {
			t.Fatal("expired recovery")
		}
	})
	t.Run("write-crosses-expiry", func(t *testing.T) {
		r, m, s, result := parseFixture(t)
		jobClock(m)
		c := claim(t, r, policy)
		bound, e := r.WithJobExecution(c.Execution)
		bound = ok(t, bound, e)
		before := cloneTables(m.tables)
		m.advanceOnSQL = "INSERT INTO `opt2_symbols`"
		m.advanceBy = policy.LeaseDuration
		if value, e := bound.SaveParseResult(ctx, s, result); !errors.Is(e, ErrLeaseLost) || value.SymbolIDs != nil {
			t.Fatal("late transaction commit", e)
		}
		if !reflect.DeepEqual(before, m.tables) {
			t.Fatal("expired tx retained symbols/marker")
		}
	})
}
