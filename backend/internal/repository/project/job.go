package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"gorm.io/gorm/clause"
	"sort"
	"time"
)

var (
	ErrNoJob         = errors.New("no eligible import job")
	ErrLeaseLost     = errors.New("import job lease is no longer valid")
	ErrLeaseRequired = errors.New("import job execution credential required")
)

func (r *MySQL) WithJobExecution(execution p.JobExecution) (*MySQL, error) {
	if r.inTx || !execution.Valid() {
		return nil, ErrInvalid
	}
	copy := *r
	copy.execution = &execution
	return &copy, nil
}

// SQL clock is shared by all instances. DSN parseTime/UTC is already required by
// New; no host clock or process-local mutex decides ownership.
func (r *MySQL) jobNow(ctx context.Context) (time.Time, error) {
	var stamp struct{ Now time.Time }
	e := r.db.WithContext(ctx).Raw("SELECT UTC_TIMESTAMP(3) AS now").Scan(&stamp).Error
	if e != nil {
		return time.Time{}, e
	}
	if stamp.Now.IsZero() {
		return time.Time{}, ErrIntegrity
	}
	return stamp.Now.UTC().Truncate(time.Millisecond), nil
}
func jobPhaseOwned(phase string) bool     { return phase == p.JobPhaseParse || phase == p.JobPhaseChunk }
func jobPhaseCandidate(phase string) bool { return phase == p.JobPhasePending || jobPhaseOwned(phase) }
func validLease(job importJobRow, execution p.JobExecution, now time.Time) bool {
	return job.JobID == execution.JobID && job.OwnerID == execution.Scope.OwnerID && job.ProjectID == execution.Scope.ProjectID && job.VersionID == execution.Scope.VersionID && job.Status == p.JobRunning && jobPhaseOwned(job.Phase) && job.LeaseToken != nil && *job.LeaseToken == execution.LeaseToken && job.LeaseUntil != nil && job.LeaseUntil.After(now)
}

// Caller already holds Project -> Version locks. This always adds Job last.
// Without a credential only the untouched, never-claimed offline build path is
// allowed. Retrying/handoff jobs cannot bypass fencing by dropping credentials.
func (r *MySQL) checkJobWrite(ctx context.Context, s p.Scope, version projectVersionRow) error {
	var job importJobRow
	e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND version_id = ?", s.OwnerID, s.ProjectID, s.VersionID).Take(&job).Error
	if r.execution == nil {
		if errors.Is(e, ErrNotFound) {
			return nil
		}
		if e != nil {
			return e
		}
		if job.Attempts != 0 || job.Status != p.JobPending || job.Phase != p.JobPhasePending || job.LeaseToken != nil || job.LeaseUntil != nil {
			return ErrLeaseRequired
		}
		return nil
	}
	if e != nil {
		return e
	}
	if r.execution.Scope != s || version.Status != p.Processing || version.ManifestHash == nil {
		return ErrLeaseLost
	}
	now, e := r.jobNow(ctx)
	if e != nil {
		return e
	}
	if !validLease(job, *r.execution, now) {
		return ErrLeaseLost
	}
	if r.fences == nil {
		return ErrInvalid
	}
	r.fences[job.JobID] = *r.execution
	return nil
}

// Recheck after writes and before commit; the same Project/Version/Job locks are
// held throughout, so a new claimant cannot acquire ownership before this commit.
func (r *MySQL) validateFences(ctx context.Context) error {
	ids := make([]uint64, 0, len(r.fences))
	for id := range r.fences {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		execution := r.fences[id]
		var job importJobRow
		if e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("job_id = ?", id).Take(&job).Error; e != nil {
			return e
		}
		now, e := r.jobNow(ctx)
		if e != nil {
			return e
		}
		if !validLease(job, execution, now) {
			return ErrLeaseLost
		}
	}
	return nil
}
func (r *MySQL) lockJob(ctx context.Context, s p.Scope, id uint64) (projectVersionRow, importJobRow, error) {
	var project projectRow
	var version projectVersionRow
	var job importJobRow
	if !s.Valid() || id == 0 {
		return version, job, ErrInvalid
	}
	if e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", s.OwnerID, s.ProjectID).Take(&project).Error; e != nil {
		return version, job, e
	}
	if e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", s.ProjectID, s.VersionID).Take(&version).Error; e != nil {
		return version, job, e
	}
	if e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND version_id = ? AND job_id = ?", s.OwnerID, s.ProjectID, s.VersionID, id).Take(&job).Error; e != nil {
		return version, job, e
	}
	return version, job, nil
}
func (r *MySQL) updateJob(ctx context.Context, job importJobRow, values map[string]any) error {
	query := r.db.WithContext(ctx).Model(&importJobRow{}).Where("job_id = ? AND status = ?", job.JobID, job.Status)
	if job.LeaseToken != nil {
		query = query.Where("lease_token = ?", *job.LeaseToken)
	}
	result := query.Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrLeaseLost
	}
	return nil
}
func (r *MySQL) setVersion(ctx context.Context, version projectVersionRow, status p.VersionStatus) error {
	if version.Status == status {
		return nil
	}
	q := r.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ? AND status = ?", version.ProjectID, version.VersionID, version.Status).Update("status", status)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return ErrIntegrity
	}
	return nil
}
func (r *MySQL) terminalJob(ctx context.Context, version projectVersionRow, job importJobRow, now time.Time, code string) error {
	if e := r.updateJob(ctx, job, map[string]any{"status": p.JobFailed, "lease_token": nil, "lease_until": nil, "next_run_at": nil, "last_error": code, "updated_at": now}); e != nil {
		return e
	}
	return r.setVersion(ctx, version, p.Failed)
}
func (r *MySQL) ClaimJob(ctx context.Context, policy p.JobPolicy) (p.ClaimedJob, error) {
	if r.inTx || policy.Validate() != nil {
		return p.ClaimedJob{}, ErrInvalid
	}
	after := uint64(0)
	for {
		var candidates []importJobRow
		// Discovery is deliberately non-locking/non-authoritative. Recheck all facts
		// after Project -> Version -> Job locks, including terminal expiry cleanup.
		discovery := r.db.WithContext(ctx).Where("phase IN ('PENDING','PARSE','CHUNK') AND ((status = 'PENDING' AND (next_run_at IS NULL OR next_run_at <= UTC_TIMESTAMP(3))) OR (status = 'RUNNING' AND (lease_until IS NULL OR lease_until <= UTC_TIMESTAMP(3))))").Where("job_id > ?", after).Order("job_id ASC").Limit(64).Find(&candidates)
		if discovery.Error != nil {
			return p.ClaimedJob{}, discovery.Error
		}
		if len(candidates) == 0 {
			return p.ClaimedJob{}, ErrNoJob
		}
		for _, candidate := range candidates {
			after = candidate.JobID
			var out p.ClaimedJob
			e := r.Transaction(ctx, func(tx *MySQL) error {
				s := p.Scope{OwnerID: candidate.OwnerID, ProjectID: candidate.ProjectID, VersionID: candidate.VersionID}
				version, job, e := tx.lockJob(ctx, s, candidate.JobID)
				if e != nil {
					return e
				}
				if (version.Status != p.Pending && version.Status != p.Processing) || version.ManifestHash == nil || !jobPhaseCandidate(job.Phase) {
					return ErrNoJob
				}
				now, e := tx.jobNow(ctx)
				if e != nil {
					return e
				}
				eligible := job.Status == p.JobPending && (job.NextRunAt == nil || !job.NextRunAt.After(now)) || job.Status == p.JobRunning && (job.LeaseUntil == nil || !job.LeaseUntil.After(now))
				if !eligible {
					return ErrNoJob
				}
				if job.Status == p.JobRunning && (job.LeaseToken == nil || job.LeaseUntil == nil || !jobPhaseOwned(job.Phase)) {
					return tx.terminalJob(ctx, version, job, now, "invalid_running_lease")
				}
				if job.Attempts >= policy.MaxAttempts {
					return tx.terminalJob(ctx, version, job, now, "attempts_exhausted")
				}
				if job.Status == p.JobPending && (job.LeaseToken != nil || job.LeaseUntil != nil) {
					return ErrIntegrity
				}
				var token [32]byte
				if _, e = rand.Read(token[:]); e != nil {
					return e
				}
				leaseToken := hex.EncodeToString(token[:])
				until := now.Add(policy.LeaseDuration).Truncate(time.Millisecond)
				phase := job.Phase
				if phase == p.JobPhasePending {
					phase = p.JobPhaseParse
				}
				if e = tx.updateJob(ctx, job, map[string]any{"status": p.JobRunning, "phase": phase, "attempts": job.Attempts + 1, "next_run_at": nil, "lease_token": leaseToken, "lease_until": until, "last_error": nil, "updated_at": now}); e != nil {
					return e
				}
				if e = tx.setVersion(ctx, version, p.Processing); e != nil {
					return e
				}
				job.Status = p.JobRunning
				job.Phase = phase
				job.Attempts++
				job.NextRunAt = nil
				job.LeaseToken = &leaseToken
				job.LeaseUntil = &until
				job.LastError = nil
				job.UpdatedAt = now
				execution := p.JobExecution{JobID: job.JobID, Scope: s, LeaseToken: leaseToken}
				tx.fences[job.JobID] = execution
				out = p.ClaimedJob{Job: job.domain(), Execution: execution}
				return nil
			})
			if e != nil {
				if errors.Is(e, ErrNoJob) || errors.Is(e, ErrNotFound) {
					continue
				}
				return p.ClaimedJob{}, e
			}
			if out.Execution.Valid() {
				return out, nil
			}
		}
	}
}

// withLease holds all three locks and checks server time again just before the
// lifecycle mutation. It never runs parsing/chunking callbacks inside locks.
func (r *MySQL) withLease(ctx context.Context, execution p.JobExecution, fn func(*MySQL, projectVersionRow, importJobRow) error) error {
	if r.inTx || !execution.Valid() {
		return ErrInvalid
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		version, job, e := tx.lockJob(ctx, execution.Scope, execution.JobID)
		if e != nil {
			return e
		}
		now, e := tx.jobNow(ctx)
		if e != nil {
			return e
		}
		if version.Status != p.Processing || version.ManifestHash == nil || !validLease(job, execution, now) {
			return ErrLeaseLost
		}
		return fn(tx, version, job)
	})
}
func (r *MySQL) HeartbeatJob(ctx context.Context, execution p.JobExecution, policy p.JobPolicy) error {
	if policy.Validate() != nil {
		return ErrInvalid
	}
	return r.withLease(ctx, execution, func(tx *MySQL, _ projectVersionRow, job importJobRow) error {
		now, e := tx.jobNow(ctx)
		if e != nil {
			return e
		}
		if !validLease(job, execution, now) {
			return ErrLeaseLost
		}
		until := now.Add(policy.LeaseDuration).Truncate(time.Millisecond)
		if !until.After(*job.LeaseUntil) {
			return nil
		}
		return tx.updateJob(ctx, job, map[string]any{"lease_until": until, "updated_at": now})
	})
}
func parseMarker(version projectVersionRow) (savedParsing, error) {
	var counts map[string]json.RawMessage
	var parsing savedParsing
	if json.Unmarshal(version.Counts, &counts) != nil || json.Unmarshal(counts["Parsing"], &parsing) != nil || version.ParserProfile == nil || !parsing.ResultHash.Valid() {
		return parsing, ErrIntegrity
	}
	return parsing, nil
}
func (r *MySQL) AdvanceJobPhase(ctx context.Context, execution p.JobExecution) error {
	return r.withLease(ctx, execution, func(tx *MySQL, version projectVersionRow, job importJobRow) error {
		if _, e := parseMarker(version); e != nil {
			return e
		}
		if job.Phase == p.JobPhaseChunk {
			return nil
		}
		if job.Phase != p.JobPhaseParse {
			return ErrLeaseLost
		}
		now, e := tx.jobNow(ctx)
		if e != nil {
			return e
		}
		if !validLease(job, execution, now) {
			return ErrLeaseLost
		}
		return tx.updateJob(ctx, job, map[string]any{"phase": p.JobPhaseChunk, "updated_at": now})
	})
}
func (r *MySQL) FailJob(ctx context.Context, execution p.JobExecution, policy p.JobPolicy, failure p.JobFailure) error {
	if policy.Validate() != nil || !failure.Valid() {
		return ErrInvalid
	}
	return r.withLease(ctx, execution, func(tx *MySQL, version projectVersionRow, job importJobRow) error {
		now, e := tx.jobNow(ctx)
		if e != nil {
			return e
		}
		if !validLease(job, execution, now) {
			return ErrLeaseLost
		}
		if failure != p.FailureTemporary || job.Attempts >= policy.MaxAttempts {
			return tx.terminalJob(ctx, version, job, now, string(failure))
		}
		delay := policy.FirstRetryDelay
		if job.Attempts >= 2 {
			delay = policy.SecondRetryDelay
		}
		next := now.Add(delay).Truncate(time.Millisecond)
		return tx.updateJob(ctx, job, map[string]any{"status": p.JobPending, "next_run_at": next, "lease_token": nil, "lease_until": nil, "last_error": string(failure), "updated_at": now})
	})
}
func (r *MySQL) CompleteDerivationJob(ctx context.Context, execution p.JobExecution) error {
	return r.withLease(ctx, execution, func(tx *MySQL, version projectVersionRow, job importJobRow) error {
		if job.Phase != p.JobPhaseChunk {
			return ErrIntegrity
		}
		parsing, e := parseMarker(version)
		if e != nil {
			return e
		}
		var counts map[string]json.RawMessage
		var derivation savedDerivation
		if json.Unmarshal(version.Counts, &counts) != nil || json.Unmarshal(counts["Derivation"], &derivation) != nil || !derivation.ResultHash.Valid() || derivation.ParseHash != parsing.ResultHash || version.SplitterProfile == nil || !derivation.RepoMapHash.Valid() {
			return ErrIntegrity
		}
		for _, check := range []struct {
			model    any
			expected int
		}{{&symbolRow{}, parsing.Stats.Symbols}, {&occurrenceRow{}, derivation.Stats.Occurrences}, {&chunkRow{}, derivation.Stats.Chunks}} {
			var n int64
			if e := tx.db.WithContext(ctx).Model(check.model).Where("version_id = ?", version.VersionID).Count(&n).Error; e != nil {
				return e
			}
			if n != int64(check.expected) {
				return ErrIntegrity
			}
		}
		now, e := tx.jobNow(ctx)
		if e != nil {
			return e
		}
		if !validLease(job, execution, now) {
			return ErrLeaseLost
		}
		return tx.updateJob(ctx, job, map[string]any{"status": p.JobPending, "phase": p.JobPhaseIndex, "next_run_at": nil, "lease_token": nil, "lease_until": nil, "last_error": nil, "updated_at": now})
	})
}
