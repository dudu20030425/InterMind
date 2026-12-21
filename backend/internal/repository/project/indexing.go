package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"time"
)

func readIndexing(v projectVersionRow) (map[string]json.RawMessage, p.IndexingMarker, error) {
	var all map[string]json.RawMessage
	var m p.IndexingMarker
	if len(v.Counts) == 0 {
		all = map[string]json.RawMessage{}
	} else if json.Unmarshal(v.Counts, &all) != nil || all == nil {
		return nil, m, ErrIntegrity
	}
	if raw := all["Indexing"]; len(raw) > 0 && json.Unmarshal(raw, &m) != nil {
		return nil, m, ErrIntegrity
	}
	return all, m, nil
}
func sourceBuild(s p.Scope, v projectVersionRow, spec p.EmbeddingSpec, target p.IndexTarget) (p.IndexBuild, error) {
	parsed, e := parseMarker(v)
	var all map[string]json.RawMessage
	var derived savedDerivation
	if e != nil || v.ManifestHash == nil || v.SplitterProfile == nil || json.Unmarshal(v.Counts, &all) != nil || json.Unmarshal(all["Derivation"], &derived) != nil || !derived.ResultHash.Valid() || derived.ParseHash != parsed.ResultHash || !derived.RepoMapHash.Valid() {
		return p.IndexBuild{}, ErrIntegrity
	}
	return p.IndexBuild{Scope: s, ManifestHash: decodedHash(v.ManifestHash), ParseHash: parsed.ResultHash, DerivationHash: derived.ResultHash, ParserProfile: *v.ParserProfile, SplitterProfile: *v.SplitterProfile, Embedding: spec, Target: target}, nil
}
func (r *MySQL) saveIndexing(ctx context.Context, v projectVersionRow, m p.IndexingMarker) error {
	all, _, e := readIndexing(v)
	if e != nil {
		return e
	}
	all["Indexing"], e = json.Marshal(m)
	if e != nil {
		return e
	}
	raw, _ := json.Marshal(all)
	q := r.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", v.ProjectID, v.VersionID).Update("counts", string(raw))
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return ErrIntegrity
	}
	return nil
}

// INDEX has its own credential validation. The PARSE/CHUNK validLease is unchanged.
func validIndexLease(j importJobRow, e p.IndexExecution, now time.Time) bool {
	return e.Valid() && j.JobID == e.JobID && j.OwnerID == e.Scope.OwnerID && j.ProjectID == e.Scope.ProjectID && j.VersionID == e.Scope.VersionID && j.Status == p.JobRunning && j.Phase == p.JobPhaseIndex && j.LeaseToken != nil && *j.LeaseToken == e.LeaseToken && j.LeaseUntil != nil && j.LeaseUntil.After(now)
}
func (r *MySQL) ClaimIndexJob(ctx context.Context, policy p.JobPolicy, spec p.EmbeddingSpec, target p.IndexTarget) (p.IndexClaim, error) {
	return r.claimIndexJob(ctx, policy, spec, target, nil)
}

func (r *MySQL) ClaimLocalProductionIndexJob(ctx context.Context, policy p.JobPolicy, spec p.EmbeddingSpec, index *privateindex.LocalProduction) (p.IndexClaim, error) {
	if err := index.CheckUse(index.Target(), spec, true); err != nil {
		return p.IndexClaim{}, err
	}
	return r.claimIndexJob(ctx, policy, spec, index.Target(), index)
}

func (r *MySQL) claimIndexJob(ctx context.Context, policy p.JobPolicy, spec p.EmbeddingSpec, target p.IndexTarget, local *privateindex.LocalProduction) (p.IndexClaim, error) {
	if r.inTx || policy.Validate() != nil || spec.Validate() != nil || !target.Valid() {
		return p.IndexClaim{}, ErrInvalid
	}
	if !target.Fixture && local == nil {
		return p.IndexClaim{}, p.ErrProductionIndexDisabled
	}
	after := uint64(0)
	for {
		var candidates []importJobRow
		q := r.db.WithContext(ctx).Where("phase = 'INDEX' AND ((status = 'PENDING' AND (next_run_at IS NULL OR next_run_at <= UTC_TIMESTAMP(3))) OR (status = 'RUNNING' AND (lease_until IS NULL OR lease_until <= UTC_TIMESTAMP(3))))").Where("job_id > ?", after).Order("job_id ASC").Limit(64).Find(&candidates)
		if q.Error != nil {
			return p.IndexClaim{}, q.Error
		}
		if len(candidates) == 0 {
			return p.IndexClaim{}, ErrNoJob
		}
		for _, c := range candidates {
			after = c.JobID
			var out p.IndexClaim
			e := r.Transaction(ctx, func(tx *MySQL) error {
				s := p.Scope{OwnerID: c.OwnerID, ProjectID: c.ProjectID, VersionID: c.VersionID}
				v, j, e := tx.lockJob(ctx, s, c.JobID)
				if e != nil {
					return e
				}
				if v.Status != p.Processing || j.Phase != p.JobPhaseIndex {
					return ErrNoJob
				}
				now, e := tx.jobNow(ctx)
				if e != nil {
					return e
				}
				eligible := j.Status == p.JobPending && (j.NextRunAt == nil || !j.NextRunAt.After(now)) || j.Status == p.JobRunning && (j.LeaseUntil == nil || !j.LeaseUntil.After(now))
				if !eligible {
					return ErrNoJob
				}
				if local == nil {
					e = p.CheckEmbeddingUse(spec, v.ExternalModelConsent)
				} else {
					e = local.CheckUse(target, spec, v.ExternalModelConsent)
				}
				if local != nil && errors.Is(e, p.ErrEmbeddingConsent) {
					return tx.terminalJob(ctx, v, j, now, "embedding_consent_required")
				}
				if e != nil {
					return e
				}
				_, m, e := readIndexing(v)
				if e != nil {
					return e
				}
				if m.Attempts >= policy.MaxAttempts {
					return tx.terminalJob(ctx, v, j, now, "index_attempts_exhausted")
				}
				b, e := sourceBuild(s, v, spec, target)
				if e != nil {
					return e
				}
				if m.Attempts > 0 {
					prior := m.Current
					prior.BuildID = ""
					if !reflect.DeepEqual(prior, b) {
						return ErrConflict
					}
				}
				var token [32]byte
				if _, e = rand.Read(token[:]); e != nil {
					return e
				}
				lease := hex.EncodeToString(token[:])
				until := now.Add(policy.LeaseDuration).Truncate(time.Millisecond)
				execution := p.JobExecution{JobID: j.JobID, Scope: s, LeaseToken: lease}
				b.BuildID = p.NewBuildID(execution)
				m.Attempts++
				m.Current = b
				m.Manifest = nil
				m.PublishedBuildID = ""
				if e = tx.saveIndexing(ctx, v, m); e != nil {
					return e
				}
				if e = tx.updateJob(ctx, j, map[string]any{"status": p.JobRunning, "lease_token": lease, "lease_until": until, "next_run_at": nil, "last_error": nil, "updated_at": now}); e != nil {
					return e
				}
				end, e := tx.jobNow(ctx)
				if e != nil {
					return e
				}
				if !until.After(end) {
					return ErrLeaseLost
				}
				out = p.IndexClaim{Execution: p.IndexExecution{JobExecution: execution, BuildID: b.BuildID}, Build: b, IndexAttempts: m.Attempts}
				return nil
			})
			if errors.Is(e, ErrNoJob) || errors.Is(e, ErrNotFound) {
				continue
			}
			if e != nil {
				return p.IndexClaim{}, e
			}
			if out.Execution.Valid() {
				return out, nil
			}
		}
	}
}
func (r *MySQL) withIndexLease(ctx context.Context, e p.IndexExecution, fn func(*MySQL, projectVersionRow, importJobRow, p.IndexingMarker) error) error {
	if r.inTx || !e.Valid() {
		return ErrInvalid
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		v, j, err := tx.lockJob(ctx, e.Scope, e.JobID)
		if err != nil {
			return err
		}
		now, err := tx.jobNow(ctx)
		if err != nil {
			return err
		}
		if v.Status != p.Processing || !validIndexLease(j, e, now) {
			return ErrLeaseLost
		}
		_, m, err := readIndexing(v)
		if err != nil {
			return err
		}
		if m.Current.BuildID != e.BuildID {
			return ErrLeaseLost
		}
		expected, err := sourceBuild(e.Scope, v, m.Current.Embedding, m.Current.Target)
		if err != nil {
			return err
		}
		expected.BuildID = e.BuildID
		if !reflect.DeepEqual(expected, m.Current) {
			return ErrIntegrity
		}
		if err = fn(tx, v, j, m); err != nil {
			return err
		}
		// Project/Version/Job locks remain held, even after a lease-clearing mutation.
		now, err = tx.jobNow(ctx)
		if err != nil {
			return err
		}
		if !j.LeaseUntil.After(now) {
			return ErrLeaseLost
		}
		return nil
	})
}
func (r *MySQL) HeartbeatIndexJob(ctx context.Context, e p.IndexExecution, policy p.JobPolicy) error {
	if policy.Validate() != nil {
		return ErrInvalid
	}
	return r.withIndexLease(ctx, e, func(tx *MySQL, _ projectVersionRow, j importJobRow, _ p.IndexingMarker) error {
		now, err := tx.jobNow(ctx)
		if err != nil {
			return err
		}
		if !validIndexLease(j, e, now) {
			return ErrLeaseLost
		}
		until := now.Add(policy.LeaseDuration).Truncate(time.Millisecond)
		if !until.After(*j.LeaseUntil) {
			return nil
		}
		return tx.updateJob(ctx, j, map[string]any{"lease_until": until, "updated_at": now})
	})
}
func (r *MySQL) FailIndexJob(ctx context.Context, e p.IndexExecution, policy p.JobPolicy, failure p.JobFailure) error {
	if policy.Validate() != nil || !failure.Valid() {
		return ErrInvalid
	}
	return r.withIndexLease(ctx, e, func(tx *MySQL, v projectVersionRow, j importJobRow, m p.IndexingMarker) error {
		now, err := tx.jobNow(ctx)
		if err != nil {
			return err
		}
		if !validIndexLease(j, e, now) {
			return ErrLeaseLost
		}
		if failure != p.FailureTemporary || m.Attempts >= policy.MaxAttempts {
			return tx.terminalJob(ctx, v, j, now, string(failure))
		}
		delay := policy.FirstRetryDelay
		if m.Attempts >= 2 {
			delay = policy.SecondRetryDelay
		}
		return tx.updateJob(ctx, j, map[string]any{"status": p.JobPending, "lease_token": nil, "lease_until": nil, "next_run_at": now.Add(delay).Truncate(time.Millisecond), "last_error": string(failure), "updated_at": now})
	})
}

type IndexSnapshot struct {
	Build   p.IndexBuild
	Files   []p.ProjectFile
	Chunks  []p.Chunk
	consent bool
}

func (r *MySQL) ReadIndexSnapshot(ctx context.Context, e p.IndexExecution) (IndexSnapshot, error) {
	var out IndexSnapshot
	err := r.withIndexLease(ctx, e, func(tx *MySQL, v projectVersionRow, _ importJobRow, m p.IndexingMarker) error {
		var files []projectFileRow
		var chunks []chunkRow
		if err := tx.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Order("file_id ASC").Find(&files).Error; err != nil {
			return err
		}
		out = IndexSnapshot{Build: m.Current, Files: []p.ProjectFile{}, Chunks: []p.Chunk{}, consent: v.ExternalModelConsent}
		byFile := map[uint64]p.ProjectFile{}
		for _, f := range files {
			file := f.domain()
			out.Files = append(out.Files, file)
			byFile[file.FileID] = file
		}
		if err := verifyFrozen(v.domain(), out.Files); err != nil {
			return err
		}
		var all map[string]json.RawMessage
		var derived savedDerivation
		parsed, err := parseMarker(v)
		if err != nil {
			return err
		}
		json.Unmarshal(v.Counts, &all)
		if json.Unmarshal(all["Derivation"], &derived) != nil {
			return ErrIntegrity
		}
		for _, check := range []struct {
			model any
			n     int
		}{{&symbolRow{}, parsed.Stats.Symbols}, {&occurrenceRow{}, derived.Stats.Occurrences}} {
			var n int64
			if err := tx.db.WithContext(ctx).Model(check.model).Where("version_id = ?", v.VersionID).Count(&n).Error; err != nil {
				return err
			}
			if n != int64(check.n) {
				return ErrIntegrity
			}
		}
		if err := tx.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Order("chunk_id ASC").Find(&chunks).Error; err != nil {
			return err
		}
		if len(chunks) != derived.Stats.Chunks {
			return ErrIntegrity
		}
		for _, row := range chunks {
			c := row.domain()
			f := byFile[c.FileID]
			_, raw, err := p.LocateChunk(f, c)
			if err != nil || c.SplitterVersion != m.Current.SplitterProfile || c.ChunkID != p.ChunkIdentity(e.Scope, f.Path, c.ByteSpan, c.ContentHash, c.SplitterVersion) || c.Indexable != p.Meaningful(raw) {
				return ErrIntegrity
			}
			if c.Indexable && (c.IndexState != p.IndexPending || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != p.HashBytes(raw)) {
				return ErrIntegrity
			}
			if !c.Indexable && c.IndexState != p.IndexSkipped {
				return ErrIntegrity
			}
			out.Chunks = append(out.Chunks, c)
		}
		return nil
	})
	if err != nil {
		return IndexSnapshot{}, err
	}
	return out, nil
}

// No exported fields or public boolean constructor: only an actual adapter
// read/verification can produce this receipt in the trusted repository module.
type VerifiedFixtureIndex struct {
	manifest  p.IndexManifest
	chunkHash p.Hash
	valid     bool
}

func (r *MySQL) VerifyFixtureIndex(ctx context.Context, e p.IndexExecution, index p.IndexAdapter) (VerifiedFixtureIndex, error) {
	if index == nil || !index.Target().Fixture {
		return VerifiedFixtureIndex{}, p.ErrProductionIndexDisabled
	}
	snapshot, err := r.ReadIndexSnapshot(ctx, e)
	if err != nil {
		return VerifiedFixtureIndex{}, err
	}
	if snapshot.Build.Target != index.Target() {
		return VerifiedFixtureIndex{}, ErrConflict
	}
	manifest, entries, err := p.NewIndexManifest(snapshot.Build, snapshot.Chunks)
	if err != nil {
		return VerifiedFixtureIndex{}, err
	}
	records, err := index.Inspect(ctx, snapshot.Build)
	if err != nil {
		return VerifiedFixtureIndex{}, p.ErrIndexTemporary
	}
	if err = p.VerifyIndexRecords(manifest, entries, records); err != nil {
		return VerifiedFixtureIndex{}, err
	}
	return VerifiedFixtureIndex{manifest: manifest, chunkHash: resultHash(snapshot.Chunks), valid: true}, nil
}
func (r *MySQL) PublishFixtureIndex(ctx context.Context, e p.IndexExecution, verified VerifiedFixtureIndex) error {
	if !verified.valid || !verified.manifest.Build.Target.Fixture || !verified.manifest.Build.Embedding.Fixture || verified.manifest.Build.Embedding.External {
		return p.ErrProductionIndexDisabled
	}
	return r.publishVerifiedIndex(ctx, e, verified.manifest, verified.chunkHash, nil)
}

func (r *MySQL) publishVerifiedIndex(ctx context.Context, e p.IndexExecution, verified p.IndexManifest, chunkHash p.Hash, local *privateindex.LocalProduction) error {
	return r.withIndexLease(ctx, e, func(tx *MySQL, v projectVersionRow, j importJobRow, m p.IndexingMarker) error {
		if !reflect.DeepEqual(m.Current, verified.Build) {
			return ErrIntegrity
		}
		var rows []chunkRow
		if err := tx.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Order("chunk_id ASC").Find(&rows).Error; err != nil {
			return err
		}
		chunks := make([]p.Chunk, 0, len(rows))
		for _, row := range rows {
			chunks = append(chunks, row.domain())
		}
		if local != nil {
			if err := local.CheckUse(m.Current.Target, m.Current.Embedding, v.ExternalModelConsent); err != nil {
				return err
			}
			if err := tx.verifyProductionIndexSource(ctx, v, m.Current, chunks, p.IndexPending); err != nil {
				return err
			}
		}
		manifest, _, err := p.NewIndexManifest(m.Current, chunks)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(manifest, verified) || resultHash(chunks) != chunkHash {
			return ErrIntegrity
		}
		for _, c := range chunks {
			if !c.Indexable {
				if c.IndexState != p.IndexSkipped {
					return ErrIntegrity
				}
				continue
			}
			if c.IndexState != p.IndexPending {
				return ErrIntegrity
			}
			q := tx.db.WithContext(ctx).Model(&chunkRow{}).Where("version_id = ? AND chunk_id = ? AND index_state = ?", v.VersionID, c.ChunkID, p.IndexPending).Update("index_state", p.Indexed)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected != 1 {
				return ErrIntegrity
			}
		}
		now, err := tx.jobNow(ctx)
		if err != nil {
			return err
		}
		if !validIndexLease(j, e, now) {
			return ErrLeaseLost
		}
		m.PublishedBuildID = e.BuildID
		m.Manifest = &manifest
		if err = tx.saveIndexing(ctx, v, m); err != nil {
			return err
		}
		q := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ? AND status = ?", v.ProjectID, v.VersionID, p.Processing).Updates(map[string]any{"status": p.Ready, "ready_at": now, "embedding_profile": m.Current.Embedding.Profile()})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrIntegrity
		}
		if err = tx.updateJob(ctx, j, map[string]any{"status": p.JobSucceeded, "lease_token": nil, "lease_until": nil, "next_run_at": nil, "last_error": nil, "updated_at": now}); err != nil {
			return err
		}
		q = tx.db.WithContext(ctx).Model(&projectRow{}).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", e.Scope.OwnerID, e.Scope.ProjectID).Updates(map[string]any{"active_version_id": v.VersionID, "updated_at": now})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrIntegrity
		}
		return nil
	})
}

// Scope is provided by an authenticated internal caller. No production private
// adapter has been capability-verified in Stage2.6, so even READY fixtures fail.
func (r *MySQL) ResolveProductionIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	if _, err := r.resolvePublishedIndex(ctx, s); err != nil {
		return p.IndexBuild{}, err
	}
	return p.IndexBuild{}, p.ErrProductionIndexDisabled
}

// Explicit offline audit path. This does not authorize production retrieval.
func (r *MySQL) ResolveFixtureIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	b, err := r.resolvePublishedIndex(ctx, s)
	if err != nil {
		return p.IndexBuild{}, err
	}
	if !b.Target.Fixture || !b.Embedding.Fixture || b.Embedding.External {
		return p.IndexBuild{}, p.ErrProductionIndexDisabled
	}
	return b, nil
}
func (r *MySQL) resolvePublishedIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	v, err := r.GetReadyVersion(ctx, s)
	if err != nil {
		return p.IndexBuild{}, err
	}
	_, m, err := readIndexing(encodeProjectVersion(v))
	if err != nil {
		return p.IndexBuild{}, err
	}
	if !m.PublishedBuildID.Valid() || m.Manifest == nil || m.Manifest.Expected < 1 || m.Current.Scope != s || m.Current.BuildID != m.PublishedBuildID || !reflect.DeepEqual(m.Current, m.Manifest.Build) || v.EmbeddingProfile == nil || *v.EmbeddingProfile != m.Current.Embedding.Profile() {
		return p.IndexBuild{}, ErrIntegrity
	}
	job, err := r.GetJob(ctx, s)
	if err != nil {
		return p.IndexBuild{}, err
	}
	if job.Status != p.JobSucceeded || job.Phase != p.JobPhaseIndex {
		return p.IndexBuild{}, ErrIntegrity
	}
	return m.Current, nil
}
