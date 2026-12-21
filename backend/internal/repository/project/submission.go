package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"errors"
	mysqlerr "github.com/go-sql-driver/mysql"

	"gorm.io/gorm/clause"
	"math"
	"time"
)

var (
	ErrConflict = errors.New("request key has a different fingerprint")
	ErrBusy     = errors.New("project has an unfinished import")
)

// SubmitSnapshot owns the entire transaction. Calling from an existing outer
// transaction is rejected: success must mean this submission's commit succeeded.
func (r *MySQL) SubmitSnapshot(ctx context.Context, request p.SubmitRequest, snapshot p.Snapshot) (p.SubmitResult, error) {
	if r.inTx {
		return p.SubmitResult{}, ErrInvalid
	}
	if e := request.Validate(); e != nil {
		return p.SubmitResult{}, e
	}
	sealed, e := p.SealSnapshot(snapshot.Files, snapshot.FilterProfile)
	if e != nil || sealed.ManifestHash != snapshot.ManifestHash {
		return p.SubmitResult{}, ErrInvalid
	}
	snapshot = sealed
	fingerprint := request.Fingerprint(snapshot)
	var out p.SubmitResult
	projectInsertDuplicate := false
	e = r.Transaction(ctx, func(tx *MySQL) error {
		var project projectRow
		if request.ProjectID == 0 {
			if request.RequestKey != nil {
				err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND creation_request_key = ?", request.OwnerID, *request.RequestKey).Take(&project).Error
				if err == nil {
					var err error
					out, err = tx.replayCreation(ctx, project, fingerprint)
					return err
				}
				if !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			now := time.Now().UTC().Truncate(time.Millisecond)
			project = projectRow{OwnerID: request.OwnerID, Name: request.Name, CreationRequestKey: request.RequestKey, CreatedAt: now, UpdatedAt: now}
			if err := tx.db.WithContext(ctx).Create(&project).Error; err != nil {
				var de *mysqlerr.MySQLError
				projectInsertDuplicate = errors.As(err, &de) && de.Number == 1062
				return err
			}
		} else {
			if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", request.OwnerID, request.ProjectID).Take(&project).Error; err != nil {
				return err
			}
			if request.RequestKey != nil {
				var job importJobRow
				err := tx.db.WithContext(ctx).Where("owner_id = ? AND project_id = ? AND request_key = ?", request.OwnerID, project.ProjectID, *request.RequestKey).Take(&job).Error
				if err == nil {
					var err error
					out, err = tx.replayJob(ctx, project, job, fingerprint)
					return err
				}
				if !errors.Is(err, ErrNotFound) {
					return err
				}
			}
		}
		// Lock the project first, then read all historical versions (including deleted)
		// with a current locking read. Retaining tombstones prevents number reuse.
		var history []projectVersionRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ?", project.ProjectID).Order("version_no ASC").Find(&history).Error; err != nil {
			return err
		}
		var max uint64
		for _, v := range history {
			if v.Status == p.Pending || v.Status == p.Processing {
				return ErrBusy
			}
			if v.VersionNo > max {
				max = v.VersionNo
			}
		}
		if max == math.MaxUint64 {
			return ErrInvalid
		}
		profile := snapshot.FilterProfile
		version := projectVersionRow{ProjectID: project.ProjectID, VersionNo: max + 1, Status: p.Pending, ExternalModelConsent: request.ExternalModelConsent, FilterProfile: &profile, CreatedAt: time.Now().UTC().Truncate(time.Millisecond)}
		if err := tx.db.WithContext(ctx).Create(&version).Error; err != nil {
			return err
		}
		scope := p.Scope{OwnerID: request.OwnerID, ProjectID: project.ProjectID, VersionID: version.VersionID}
		if err := tx.saveSnapshotFiles(ctx, scope, snapshot.Files); err != nil {
			return err
		}
		stats, err := json.Marshal(snapshot.SnapshotStats)
		if err != nil {
			return err
		}
		// Newly inserted version is private to this transaction; conditional freeze
		// prevents a second freeze and there is no public manifest update operation.
		update := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ? AND manifest_hash IS NULL", scope.ProjectID, scope.VersionID).Updates(map[string]any{"manifest_hash": rawHash(snapshot.ManifestHash), "counts": string(stats)})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrImmutable
		}
		job, err := tx.CreateJob(ctx, scope, request.RequestKey, fingerprint)
		if err != nil {
			return err
		}
		out = p.SubmitResult{ProjectID: project.ProjectID, VersionID: version.VersionID, VersionNo: version.VersionNo, JobID: job.JobID, VersionStatus: p.Pending, JobStatus: p.JobPending, ManifestHash: snapshot.ManifestHash, SnapshotStats: snapshot.SnapshotStats}
		return nil
	})
	if e != nil {
		// Only a known project INSERT duplicate is reconciled after rollback. Never
		// retry an unknown commit outcome or unrelated database error.
		if projectInsertDuplicate && request.RequestKey != nil {
			var project projectRow
			queryErr := r.db.WithContext(ctx).Where("owner_id = ? AND creation_request_key = ?", request.OwnerID, *request.RequestKey).Take(&project).Error
			if queryErr != nil {
				return p.SubmitResult{}, queryErr
			}
			var result p.SubmitResult
			queryErr = r.Transaction(ctx, func(tx *MySQL) error {
				if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ?", request.OwnerID, project.ProjectID).Take(&project).Error; err != nil {
					return err
				}
				var err error
				result, err = tx.replayCreation(ctx, project, fingerprint)
				return err
			})
			if queryErr != nil {
				return p.SubmitResult{}, queryErr
			}
			return result, nil
		}
		return p.SubmitResult{}, e
	}
	return out, nil
}

// One row per INSERT bounds packets to one file plus metadata. Parent locks and
// ownership are checked once, rather than once per file; no unbounded multi-row SQL.
func (r *MySQL) saveSnapshotFiles(ctx context.Context, s p.Scope, files []p.ProjectFile) error {
	if !r.inTx {
		return ErrInvalid
	}
	if e := r.sourceWritable(ctx, s); e != nil {
		return e
	}
	for _, f := range files {
		f.VersionID = s.VersionID
		if e := validateFile(s, f); e != nil {
			return e
		}
		row := encodeProjectFile(f)
		if e := r.db.WithContext(ctx).Create(&row).Error; e != nil {
			return e
		}
	}
	return nil
}
func (r *MySQL) replayCreation(ctx context.Context, project projectRow, fingerprint p.Hash) (p.SubmitResult, error) {
	if project.DeletedAt != nil {
		return p.SubmitResult{}, ErrNotFound
	}
	var version projectVersionRow
	if e := r.db.WithContext(ctx).Where("project_id = ? AND version_no = ? AND deleted_at IS NULL", project.ProjectID, 1).Take(&version).Error; e != nil {
		return p.SubmitResult{}, e
	}
	var job importJobRow
	if e := r.db.WithContext(ctx).Where("owner_id = ? AND project_id = ? AND version_id = ?", project.OwnerID, project.ProjectID, version.VersionID).Take(&job).Error; e != nil {
		return p.SubmitResult{}, e
	}
	return r.replayJob(ctx, project, job, fingerprint)
}
func (r *MySQL) replayJob(ctx context.Context, project projectRow, job importJobRow, fingerprint p.Hash) (p.SubmitResult, error) {
	if project.DeletedAt != nil {
		return p.SubmitResult{}, ErrNotFound
	}
	if decodedHash(job.RequestFingerprint) != fingerprint {
		return p.SubmitResult{}, ErrConflict
	}
	version, e := r.GetVersion(ctx, p.Scope{OwnerID: project.OwnerID, ProjectID: project.ProjectID, VersionID: job.VersionID})
	if e != nil {
		return p.SubmitResult{}, e
	}
	if version.ManifestHash == nil {
		return p.SubmitResult{}, ErrInvalid
	}
	var stats p.SnapshotStats
	if e = json.Unmarshal(version.Counts, &stats); e != nil {
		return p.SubmitResult{}, ErrInvalid
	}
	return p.SubmitResult{ProjectID: project.ProjectID, VersionID: version.VersionID, VersionNo: version.VersionNo, JobID: job.JobID, VersionStatus: version.Status, JobStatus: job.Status, ManifestHash: *version.ManifestHash, SnapshotStats: stats, Reused: true}, nil
}
