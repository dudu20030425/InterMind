package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Test-only corruption at storage boundaries, never an application mutation API.
func Stage31CorruptForTest(t *testing.T, r *MySQL, s p.Scope, mode string) {
	t.Helper()
	ctx := context.Background()
	v, err := r.GetVersion(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	var m p.IndexingMarker
	json.Unmarshal(v.Counts, &all)
	json.Unmarshal(all["Indexing"], &m)
	updates := map[string]any{}
	switch mode {
	case "unpublished":
		m.PublishedBuildID = ""
	case "wrong_build":
		m.PublishedBuildID = p.HashBytes([]byte("wrong"))
	case "manifest_build":
		m.Manifest.Build.BuildID = p.HashBytes([]byte("wrong"))
	case "manifest_hash":
		updates["manifest_hash"] = rawHash(p.HashBytes([]byte("wrong")))
	case "profile":
		updates["embedding_profile"] = "wrong"
	case "target":
		m.Current.Target.Name = "wrong"
		m.Manifest.Build = m.Current
	case "not_ready":
		updates["status"] = p.Processing
	case "deleted":
		updates["deleted_at"] = time.Now().UTC()
	case "job":
		if err := r.db.WithContext(ctx).Model(&importJobRow{}).Where("version_id = ?", s.VersionID).Update("status", p.JobFailed).Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	all["Indexing"], _ = json.Marshal(m)
	raw, _ := json.Marshal(all)
	updates["counts"] = string(raw)
	if err := r.db.WithContext(ctx).Model(&projectVersionRow{}).Where("version_id = ?", s.VersionID).Updates(updates).Error; err != nil {
		t.Fatal(err)
	}
}
