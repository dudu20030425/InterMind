package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

var offlineMemory = sync.Map{}

// Test-only bridge for the external cross-layer test; no production test API.
func NewOfflineRepositoryForTest(t *testing.T) *MySQL {
	r, m := setup(t)
	offlineMemory.Store(r, m)
	return r
}

func QueryCountForTest(r *MySQL, part string) int {
	value, ok := offlineMemory.Load(r)
	if !ok {
		return -1
	}
	count := 0
	for _, query := range value.(*memoryDB).queries {
		if strings.Contains(query, part) {
			count++
		}
	}
	return count
}

func Stage61BMarkVersionReadyForTest(r *MySQL, scope p.Scope) error {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return r.Transaction(context.Background(), func(tx *MySQL) error {
		if err := tx.db.Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", scope.ProjectID, scope.VersionID).Updates(map[string]any{"status": p.Ready, "ready_at": now}).Error; err != nil {
			return err
		}
		if err := tx.db.Model(&importJobRow{}).Where("owner_id = ? AND project_id = ? AND version_id = ?", scope.OwnerID, scope.ProjectID, scope.VersionID).Updates(map[string]any{"status": p.JobSucceeded, "phase": p.JobPhaseIndex, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.db.Model(&projectRow{}).Where("owner_id = ? AND project_id = ?", scope.OwnerID, scope.ProjectID).Update("active_version_id", scope.VersionID).Error
	})
}
