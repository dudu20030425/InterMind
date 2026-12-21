package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"testing"
)

// Storage corruption fixture only; the normal retrieval path uses the original
// production repository/SQL driver. No application mutation API is introduced.
func Stage33CorruptForTest(t *testing.T, r *MySQL, s p.Scope, mode string) {
	t.Helper()
	var e error
	switch mode {
	case "file_hash":
		var rows []projectFileRow
		e = r.db.Where("version_id = ?", s.VersionID).Find(&rows).Error
		if e == nil {
			e = r.db.Model(&projectFileRow{}).Where("file_id = ?", rows[0].FileID).Update("content_hash", rawHash(p.HashBytes([]byte("wrong")))).Error
		}
	case "chunk_id":
		var rows []chunkRow
		e = r.db.Where("version_id = ?", s.VersionID).Find(&rows).Error
		if e == nil {
			e = r.db.Model(&chunkRow{}).Where("chunk_id = ?", rows[0].ChunkID).Update("chunk_id", string(p.HashBytes([]byte("wrong")))).Error
		}
	case "symbol_file":
		var rows []symbolRow
		e = r.db.Where("version_id = ?", s.VersionID).Find(&rows).Error
		if e == nil {
			e = r.db.Model(&symbolRow{}).Where("symbol_id = ?", rows[0].SymbolID).Update("file_id", 999999).Error
		}
	case "occurrence_target":
		var rows []occurrenceRow
		e = r.db.Where("version_id = ?", s.VersionID).Find(&rows).Error
		if e == nil {
			e = r.db.Model(&occurrenceRow{}).Where("occurrence_id = ?", rows[0].OccurrenceID).Update("target_symbol_id", 999999).Error
		}
	default:
		t.Fatal("unknown corruption", mode)
	}
	if e != nil {
		t.Fatal(e)
	}
}
