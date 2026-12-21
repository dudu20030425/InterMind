package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"gorm.io/gorm/clause"
)

// trustedOwner must come from authenticated server context, as for SubmitSnapshot.
// A body-supplied owner ID is not an authorization mechanism.
func (r *MySQL) DeleteProject(ctx context.Context, trustedOwner, projectID uint64) error {
	if trustedOwner == 0 || projectID == 0 || r.inTx {
		return ErrInvalid
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		var parent projectRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ?", trustedOwner, projectID).Take(&parent).Error; err != nil {
			return err
		}
		if parent.DeletedAt != nil {
			return nil
		}
		var versions []projectVersionRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ?", projectID).Order("version_id ASC").Find(&versions).Error; err != nil {
			return err
		}
		var jobs []importJobRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ?", trustedOwner, projectID).Order("job_id ASC").Find(&jobs).Error; err != nil {
			return err
		}
		now, err := tx.jobNow(ctx)
		if err != nil {
			return err
		}
		for _, v := range versions {
			all, m, err := readIndexing(v)
			if err != nil {
				return err
			}
			cleanup := p.CleanupMarker{Rescannable: true, Targets: []p.IndexTarget{}}
			if m.Current.Target.Valid() {
				cleanup.Targets = append(cleanup.Targets, m.Current.Target)
			}
			all["Cleanup"], _ = json.Marshal(cleanup)
			encoded, _ := json.Marshal(all)
			q := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", projectID, v.VersionID).Updates(map[string]any{"deleted_at": now, "counts": string(encoded)})
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected != 1 {
				return ErrIntegrity
			}
		}
		for _, j := range jobs {
			status := j.Status
			if status != p.JobSucceeded {
				status = p.JobFailed
			}
			if err = tx.updateJob(ctx, j, map[string]any{"status": status, "lease_token": nil, "lease_until": nil, "next_run_at": nil, "last_error": "project_deleted", "updated_at": now}); err != nil {
				return err
			}
		}
		q := tx.db.WithContext(ctx).Model(&projectRow{}).Where("owner_id = ? AND project_id = ?", trustedOwner, projectID).Updates(map[string]any{"deleted_at": now, "active_version_id": nil, "updated_at": now})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrIntegrity
		}
		return nil
	})
}

// These cleanup paths require a deletion tombstone and never relax public reads.
func (r *MySQL) cleanupRows(ctx context.Context, owner, project uint64, lock bool) ([]projectVersionRow, error) {
	if owner == 0 || project == 0 {
		return nil, ErrInvalid
	}
	var parent projectRow
	q := r.db.WithContext(ctx)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Where("owner_id = ? AND project_id = ?", owner, project).Take(&parent).Error; err != nil {
		return nil, err
	}
	if parent.DeletedAt == nil {
		return nil, ErrInvalid
	}
	var versions []projectVersionRow
	q = r.db.WithContext(ctx)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Where("project_id = ?", project).Order("version_id ASC").Find(&versions).Error; err != nil {
		return nil, err
	}
	return versions, nil
}
func cleanupMarker(v projectVersionRow) (p.CleanupMarker, error) {
	var all map[string]json.RawMessage
	var m p.CleanupMarker
	if v.DeletedAt == nil || json.Unmarshal(v.Counts, &all) != nil || json.Unmarshal(all["Cleanup"], &m) != nil || !m.Rescannable {
		return m, ErrIntegrity
	}
	return m, nil
}
func (r *MySQL) ReadCleanupPlan(ctx context.Context, owner, project uint64) (p.CleanupPlan, error) {
	rows, err := r.cleanupRows(ctx, owner, project, false)
	if err != nil {
		return p.CleanupPlan{}, err
	}
	plan := p.CleanupPlan{OwnerID: owner, ProjectID: project, Targets: []p.IndexTarget{}}
	seen := map[p.IndexTarget]bool{}
	for _, v := range rows {
		m, err := cleanupMarker(v)
		if err != nil {
			return p.CleanupPlan{}, err
		}
		for _, target := range m.Targets {
			if !target.Valid() {
				return p.CleanupPlan{}, ErrIntegrity
			}
			if !seen[target] {
				seen[target] = true
				plan.Targets = append(plan.Targets, target)
			}
		}
	}
	return plan, nil
}
func (r *MySQL) CleanupProjectMySQL(ctx context.Context, owner, project uint64, externalSucceeded bool) error {
	if r.inTx {
		return ErrInvalid
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		rows, err := tx.cleanupRows(ctx, owner, project, true)
		if err != nil {
			return err
		}
		var jobs []importJobRow
		if err = tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ?", owner, project).Find(&jobs).Error; err != nil {
			return err
		}
		for _, v := range rows {
			m, err := cleanupMarker(v)
			if err != nil {
				return err
			}
			if !externalSucceeded {
				all := map[string]json.RawMessage{}
				json.Unmarshal(v.Counts, &all)
				m.LastError = "index_cleanup_unconfirmed"
				all["Cleanup"], _ = json.Marshal(m)
				raw, _ := json.Marshal(all)
				if err = tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", project, v.VersionID).Update("counts", string(raw)).Error; err != nil {
					return err
				}
				continue
			}
			// FK order: references/chunks, null self-parent edges, symbols, source files,
			// jobs. Versions and Project remain as minimal rescannable tombstones.
			for _, model := range []any{&occurrenceRow{}, &chunkRow{}} {
				if err = tx.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Delete(model).Error; err != nil {
					return err
				}
			}
			if err = tx.db.WithContext(ctx).Model(&symbolRow{}).Where("version_id = ?", v.VersionID).Update("parent_symbol_id", nil).Error; err != nil {
				return err
			}
			for _, model := range []any{&symbolRow{}, &projectFileRow{}, &importJobRow{}} {
				if err = tx.db.WithContext(ctx).Where("version_id = ?", v.VersionID).Delete(model).Error; err != nil {
					return err
				}
			}
			m.Passes++
			m.MySQLCleaned = true
			m.LastError = ""
			raw, _ := json.Marshal(map[string]any{"Cleanup": m})
			q := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", project, v.VersionID).Updates(map[string]any{"counts": string(raw), "diagnostics": nil, "manifest_hash": nil, "parser_profile": nil, "splitter_profile": nil, "embedding_profile": nil, "filter_profile": nil, "ready_at": nil, "external_model_consent": false, "status": p.Failed})
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected != 1 {
				return ErrIntegrity
			}
		}
		if externalSucceeded {
			if err = tx.db.WithContext(ctx).Model(&projectRow{}).Where("owner_id = ? AND project_id = ?", owner, project).Updates(map[string]any{"name": "deleted", "creation_request_key": nil}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// CleanupScope is internal discovery only; each pass must re-check the owner's
// tombstone and registered index before deletion. Keep previously cleaned
// tombstones eligible so a late remote write is not orphaned.
type CleanupScope struct{ OwnerID, ProjectID uint64 }

func (r *MySQL) ListCleanupTombstones(ctx context.Context, after, through uint64, limit int) ([]CleanupScope, error) {
	if r == nil || r.db == nil || r.inTx || ctx == nil || limit < 1 || limit > 64 {
		return nil, ErrInvalid
	}
	var scopes []CleanupScope
	err := r.db.WithContext(ctx).Model(&projectRow{}).Select("owner_id", "project_id").
		Where("deleted_at IS NOT NULL AND project_id > ? AND project_id <= ?", after, through).
		Order("project_id ASC").Limit(limit).Find(&scopes).Error
	return scopes, err
}

func (r *MySQL) CleanupHighWater(ctx context.Context) (uint64, error) {
	if r == nil || r.db == nil || r.inTx || ctx == nil {
		return 0, ErrInvalid
	}
	var end uint64
	err := r.db.WithContext(ctx).Model(&projectRow{}).Select("COALESCE(MAX(project_id), 0)").Where("deleted_at IS NOT NULL").Scan(&end).Error
	return end, err
}
