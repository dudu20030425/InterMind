package project

import (
	"context"
	"encoding/json"
	"testing"
)

// Physical storage audit for deletion integration tests, never shipped in the
// application. Normal management/source reads still deny deleted projects.
func IndexDeletionAuditForTest(t *testing.T, r *MySQL, owner, project uint64) map[string]any {
	t.Helper()
	ctx := context.Background()
	versions, err := r.cleanupRows(ctx, owner, project, false)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, v := range versions {
		var all map[string]json.RawMessage
		if json.Unmarshal(v.Counts, &all) != nil || len(all) != 1 || all["Cleanup"] == nil || v.ManifestHash != nil || v.ParserProfile != nil || v.SplitterProfile != nil || v.EmbeddingProfile != nil || len(v.Diagnostics) != 0 {
			t.Fatal("private metadata left in tombstone")
		}
		for _, model := range []any{&projectFileRow{}, &symbolRow{}, &occurrenceRow{}, &chunkRow{}, &importJobRow{}} {
			var n int64
			if err := r.db.WithContext(ctx).Model(model).Where("version_id = ?", v.VersionID).Count(&n).Error; err != nil {
				t.Fatal(err)
			}
			key := ""
			switch model.(type) {
			case *projectFileRow:
				key = "files"
			case *symbolRow:
				key = "symbols"
			case *occurrenceRow:
				key = "occurrences"
			case *chunkRow:
				key = "chunks"
			case *importJobRow:
				key = "jobs"
			}
			counts[key] += n
		}
	}
	raw, err := json.Marshal(versions)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"physical_rows": counts, "tombstones_json": string(raw)}
}
