package project

import (
	"context"
	"testing"
	"time"
)

// Test-only access to existing SQL Driver telemetry and its existing clock.
// No alternate business Repository or production API is introduced.
func NewStage27TestRepository(t *testing.T) (*MySQL, func(time.Time), func() []string) {
	r, m := setup(t)
	jobClock(m)
	return r, func(now time.Time) { m.now = now.UTC().Truncate(time.Millisecond) }, func() []string { return append([]string(nil), m.queries...) }
}

func Stage27DeletedStateForTest(t *testing.T, r *MySQL, owner, project uint64) map[string]any {
	t.Helper()
	ctx := context.Background()
	versions, err := r.cleanupRows(ctx, owner, project, false)
	if err != nil {
		t.Fatal(err)
	}
	var parent projectRow
	if err = r.db.WithContext(ctx).Where("owner_id = ? AND project_id = ?", owner, project).Take(&parent).Error; err != nil {
		t.Fatal(err)
	}
	if parent.DeletedAt == nil || parent.ActiveVersionID != nil {
		t.Fatal("logical deletion did not revoke active version")
	}
	var jobs []importJobRow
	if err = r.db.WithContext(ctx).Where("owner_id = ? AND project_id = ?", owner, project).Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.LeaseToken != nil || j.LeaseUntil != nil || j.NextRunAt != nil || j.Status == "RUNNING" || j.Status == "PENDING" {
			t.Fatal("deleted task still executable")
		}
	}
	for _, v := range versions {
		if v.DeletedAt == nil {
			t.Fatal("undeleted child version")
		}
	}
	return map[string]any{"owner_id": owner, "project_id": project, "project_deleted": true, "active_version_id": parent.ActiveVersionID, "deleted_versions": len(versions), "jobs": len(jobs), "valid_job_leases": 0}
}
