package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm/clause"
	"reflect"
	"unicode/utf8"
)

var ErrIntegrity = errors.New("project snapshot or parsing integrity mismatch")

// verifyFrozen omits mutable parse status from the Stage2.2 manifest protocol.
func verifyFrozen(v p.ProjectVersion, files []p.ProjectFile) error {
	if v.ManifestHash == nil || v.FilterProfile == nil {
		return ErrIntegrity
	}
	copies := append([]p.ProjectFile(nil), files...)
	for i := range copies {
		copies[i].FileID = 0
		copies[i].VersionID = 0
	}
	snapshot, e := p.SealSnapshot(copies, *v.FilterProfile)
	var upload p.SnapshotStats
	if json.Unmarshal(v.Counts, &upload) != nil || !reflect.DeepEqual(upload, snapshot.SnapshotStats) {
		return ErrIntegrity
	}
	if e != nil || snapshot.ManifestHash != *v.ManifestHash {
		return ErrIntegrity
	}
	return nil
}
func (r *MySQL) ReadFrozenSnapshot(ctx context.Context, s p.Scope) (p.ProjectVersion, []p.ProjectFile, error) {
	v, e := r.GetVersion(ctx, s)
	if e != nil {
		return p.ProjectVersion{}, nil, e
	}
	if v.Status != p.Pending && v.Status != p.Processing {
		return p.ProjectVersion{}, nil, ErrImmutable
	}
	files, e := r.ListFiles(ctx, s)
	if e != nil {
		return p.ProjectVersion{}, nil, e
	}
	if e = verifyFrozen(v, files); e != nil {
		return p.ProjectVersion{}, nil, e
	}
	return v, files, nil
}

type savedParsing struct {
	ResultHash p.Hash
	Stats      p.ParseStats
}

func rowIdentity(file, start, end uint64, kind string) string {
	return fmt.Sprintf("%d:%d:%d:%s", file, start, end, kind)
}
func (r *MySQL) SaveParseResult(ctx context.Context, s p.Scope, result p.ParseResult) (p.ParseReceipt, error) {
	if r.inTx || !s.Valid() || !result.ManifestHash.Valid() || !validText(result.Profile, 255) {
		return p.ParseReceipt{}, ErrInvalid
	}
	var receipt p.ParseReceipt
	e := r.Transaction(ctx, func(tx *MySQL) error {
		var parent projectRow
		if e := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", s.OwnerID, s.ProjectID).Take(&parent).Error; e != nil {
			return e
		}
		var row projectVersionRow
		if e := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", s.ProjectID, s.VersionID).Take(&row).Error; e != nil {
			return e
		}
		if row.Status != p.Pending && row.Status != p.Processing {
			return ErrImmutable
		}
		if row.ManifestHash == nil || decodedHash(row.ManifestHash) != result.ManifestHash {
			return ErrIntegrity
		}
		if e := tx.checkJobWrite(ctx, s, row); e != nil {
			return e
		}
		// One full file read/hash verification per version per commit, not per symbol.
		var fileRows []projectFileRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("file_id ASC").Find(&fileRows).Error; e != nil {
			return e
		}
		files := make([]p.ProjectFile, 0, len(fileRows))
		byFile := map[uint64]p.ProjectFile{}
		for _, f := range fileRows {
			v := f.domain()
			if v.Validate() != nil {
				return ErrIntegrity
			}
			files = append(files, v)
			byFile[v.FileID] = v
		}
		if e := verifyFrozen(row.domain(), files); e != nil {
			return e
		}
		statuses := map[uint64]p.ParseStatus{}
		for _, f := range result.Files {
			original, ok := byFile[f.FileID]
			if !ok || statuses[f.FileID] != "" {
				return ErrInvalid
			}
			switch f.Status {
			case p.ParseParsed, p.ParseFallback:
				if original.Disposition != p.Included {
					return ErrInvalid
				}
			case p.ParseSkipped:
				if original.Disposition != p.Excluded {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
			statuses[f.FileID] = f.Status
		}
		if len(statuses) != len(files) {
			return ErrInvalid
		}
		symbols := map[string]p.ParsedSymbol{}
		identities := map[string]bool{}
		for _, ps := range result.Symbols {
			v := ps.Symbol
			f, ok := byFile[v.FileID]
			identity := rowIdentity(v.FileID, v.StartByte, v.EndByte, v.Kind)
			if !ok || statuses[v.FileID] != p.ParseParsed || v.SymbolID != 0 || v.VersionID != s.VersionID || v.ParentSymbolID != nil || !v.ByteSpan.Valid(f.ByteSize) || v.StartByte == v.EndByte || !utf8.Valid(f.RawContent[v.StartByte:v.EndByte]) || !validText(v.Kind, 32) || !validText(v.ShortName, 255) || !validText(v.QualifiedName, 16383) || !utf8.ValidString(v.Signature) || !utf8.ValidString(v.Receiver) || !p.Hash(ps.Key).Valid() || identities[identity] {
				return ErrInvalid
			}
			if _, exists := symbols[ps.Key]; exists {
				return ErrInvalid
			}
			symbols[ps.Key] = ps
			identities[identity] = true
		}
		for _, ps := range result.Symbols {
			if ps.ParentKey != "" {
				parent, ok := symbols[ps.ParentKey]
				if !ok || parent.Symbol.FileID != ps.Symbol.FileID || parent.Symbol.StartByte > ps.Symbol.StartByte || parent.Symbol.EndByte < ps.Symbol.EndByte {
					return ErrInvalid
				}
			}
		}
		for _, ref := range result.References {
			f, ok := byFile[ref.FileID]
			if !ok || statuses[ref.FileID] != p.ParseParsed || !ref.ByteSpan.Valid(f.ByteSize) || ref.StartByte == ref.EndByte || string(f.RawContent[ref.StartByte:ref.EndByte]) != ref.TargetText {
				return ErrInvalid
			}
			if ref.SourceKey != "" {
				src, ok := symbols[ref.SourceKey]
				if !ok || src.Symbol.FileID != ref.FileID {
					return ErrInvalid
				}
			}
			if ref.TargetKey != "" {
				if _, ok := symbols[ref.TargetKey]; !ok {
					return ErrInvalid
				}
			}
			switch ref.Resolution {
			case p.Exact:
				if ref.TargetKey == "" {
					return ErrInvalid
				}
			case p.Candidate:
			case p.Unresolved:
				if ref.TargetKey != "" {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
		for _, d := range result.Diagnostics {
			f, ok := byFile[d.FileID]
			if !ok || d.Offset < 0 || uint64(d.Offset) > f.ByteSize {
				return ErrInvalid
			}
			switch d.Category {
			case "go_syntax_fallback", "type_error", "build_context_uncertain":
			default:
				return ErrInvalid
			}
		}
		encoded, e := json.Marshal(result)
		if e != nil {
			return e
		}
		digest := p.HashBytes(encoded)
		var counts map[string]json.RawMessage
		if json.Unmarshal(row.Counts, &counts) != nil || counts == nil {
			return ErrIntegrity
		}
		// Validate upload fields without replacing them. The Stage2.2 replay still
		// unmarshals its original root fields and ignores this new Parsing member.
		for _, key := range []string{"IncludedCount", "ExcludedCount", "IncludedBytes", "ExclusionSummary"} {
			if _, ok := counts[key]; !ok {
				return ErrIntegrity
			}
		}
		var existing []symbolRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Find(&existing).Error; e != nil {
			return e
		}
		ids := map[string]uint64{}
		if row.ParserProfile != nil {
			if *row.ParserProfile != result.Profile {
				return ErrConflict
			}
			var prior savedParsing
			var diagnostics []p.ParseDiagnostic
			if json.Unmarshal(row.Diagnostics, &diagnostics) != nil || !reflect.DeepEqual(diagnostics, result.Diagnostics) {
				return ErrIntegrity
			}
			if json.Unmarshal(counts["Parsing"], &prior) != nil || prior.ResultHash != digest || !reflect.DeepEqual(prior.Stats, result.Stats) || len(existing) != len(symbols) {
				return ErrIntegrity
			}
			indexed := map[string]symbolRow{}
			for _, v := range existing {
				indexed[rowIdentity(v.FileID, v.StartByte, v.EndByte, v.Kind)] = v
			}
			for key, ps := range symbols {
				v, ok := indexed[rowIdentity(ps.Symbol.FileID, ps.Symbol.StartByte, ps.Symbol.EndByte, ps.Symbol.Kind)]
				if !ok {
					return ErrIntegrity
				}
				ids[key] = v.SymbolID
			}
			for key, ps := range symbols {
				expected := ps.Symbol
				expected.SymbolID = ids[key]
				if ps.ParentKey != "" {
					id := ids[ps.ParentKey]
					expected.ParentSymbolID = &id
				}
				actual := indexed[rowIdentity(expected.FileID, expected.StartByte, expected.EndByte, expected.Kind)].domain()
				if !reflect.DeepEqual(expected, actual) {
					return ErrIntegrity
				}
			}
			for id, status := range statuses {
				if byFile[id].ParseStatus != status {
					return ErrIntegrity
				}
			}
			receipt = p.ParseReceipt{SymbolIDs: ids, Reused: true}
			return nil
		}
		if len(existing) != 0 || len(counts["Parsing"]) != 0 {
			return ErrIntegrity
		}
		for _, f := range files {
			if f.Disposition == p.Included && f.ParseStatus != p.ParsePending {
				return ErrIntegrity
			}
		}
		// Parser emits parents before children. Reject cycles or unordered parents,
		// rather than deleting/replacing partial data or fabricating parent IDs.
		for _, ps := range result.Symbols {
			v := ps.Symbol
			if ps.ParentKey != "" {
				id, ok := ids[ps.ParentKey]
				if !ok {
					return ErrInvalid
				}
				v.ParentSymbolID = &id
			}
			vrow := encodeSymbol(v)
			if e := tx.db.WithContext(ctx).Create(&vrow).Error; e != nil {
				return e
			}
			ids[ps.Key] = vrow.SymbolID
		}
		for _, f := range result.Files {
			if byFile[f.FileID].ParseStatus == f.Status {
				continue
			}
			update := tx.db.WithContext(ctx).Model(&projectFileRow{}).Where("version_id = ? AND file_id = ?", s.VersionID, f.FileID).Update("parse_status", f.Status)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrIntegrity
			}
		}
		parseJSON, e := json.Marshal(savedParsing{ResultHash: digest, Stats: result.Stats})
		if e != nil {
			return e
		}
		counts["Parsing"] = parseJSON
		countsJSON, e := json.Marshal(counts)
		if e != nil {
			return e
		}
		diagnostics, e := json.Marshal(result.Diagnostics)
		if e != nil {
			return e
		}
		update := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", s.ProjectID, s.VersionID).Updates(map[string]any{"parser_profile": result.Profile, "counts": string(countsJSON), "diagnostics": string(diagnostics)})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrIntegrity
		}
		receipt = p.ParseReceipt{SymbolIDs: ids}
		return nil
	})
	if e != nil {
		return p.ParseReceipt{}, e
	}
	return receipt, nil
}

// No Occurrence or Chunk writes occur here. The caller may deterministically
// recompute references and resolve their local keys using the committed receipt.
