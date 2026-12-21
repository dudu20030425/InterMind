package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
)

// Stage41SetVersionCountsForTest injects a corrupt marker only in the offline
// SQL test double; it is not a production mutation API.
func (r *MySQL) Stage41SetVersionCountsForTest(scope p.Scope, counts []byte) error {
	result := r.db.Model(&projectVersionRow{}).
		Where("project_id = ? AND version_id = ?", scope.ProjectID, scope.VersionID).
		Update("counts", string(counts))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrIntegrity
	}
	return nil
}
