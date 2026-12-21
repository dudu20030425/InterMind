package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"gorm.io/gorm/clause"
	"reflect"
	"sort"
)

type savedDerivation struct {
	ResultHash, ParseHash, RepoMapHash p.Hash
	RepoMapProfile                     string
	Stats                              p.DerivationStats
}

func resultHash(value any) p.Hash { b, _ := json.Marshal(value); return p.HashBytes(b) }
func checkParsed(row projectVersionRow, files []p.ProjectFile, stored []symbolRow, parsed p.ParseResult, receipt p.ParseReceipt) ([]p.Symbol, error) {
	var counts map[string]json.RawMessage
	var prior savedParsing
	if json.Unmarshal(row.Counts, &counts) != nil || json.Unmarshal(counts["Parsing"], &prior) != nil || row.ParserProfile == nil || *row.ParserProfile != parsed.Profile || prior.ResultHash != resultHash(parsed) || !reflect.DeepEqual(prior.Stats, parsed.Stats) || row.ManifestHash == nil || p.Hash(decodedHash(row.ManifestHash)) != parsed.ManifestHash {
		return nil, ErrIntegrity
	}
	var diagnostics []p.ParseDiagnostic
	if json.Unmarshal(row.Diagnostics, &diagnostics) != nil || !reflect.DeepEqual(diagnostics, parsed.Diagnostics) {
		return nil, ErrIntegrity
	}
	byFile := map[uint64]p.ProjectFile{}
	for _, f := range files {
		byFile[f.FileID] = f
	}
	if len(parsed.Files) != len(files) {
		return nil, ErrIntegrity
	}
	seenFiles := map[uint64]bool{}
	for _, f := range parsed.Files {
		actual, ok := byFile[f.FileID]
		if !ok || seenFiles[f.FileID] || f.Status != actual.ParseStatus {
			return nil, ErrIntegrity
		}
		seenFiles[f.FileID] = true
	}
	if len(stored) != len(parsed.Symbols) || len(receipt.SymbolIDs) != len(parsed.Symbols) {
		return nil, ErrIntegrity
	}
	byID := map[uint64]p.Symbol{}
	for _, sym := range stored {
		byID[sym.SymbolID] = sym.domain()
	}
	out := make([]p.Symbol, 0, len(parsed.Symbols))
	used := map[uint64]bool{}
	for _, ps := range parsed.Symbols {
		id := receipt.SymbolIDs[ps.Key]
		actual, ok := byID[id]
		if !ok || id == 0 || used[id] {
			return nil, ErrIntegrity
		}
		used[id] = true
		expected := ps.Symbol
		expected.SymbolID = id
		if ps.ParentKey != "" {
			parent := receipt.SymbolIDs[ps.ParentKey]
			if parent == 0 {
				return nil, ErrIntegrity
			}
			expected.ParentSymbolID = &parent
		}
		if !reflect.DeepEqual(expected, actual) {
			return nil, ErrIntegrity
		}
		out = append(out, actual)
	}
	return out, nil
}
func (r *MySQL) SaveDerivedResult(ctx context.Context, s p.Scope, parsed p.ParseResult, parseReceipt p.ParseReceipt, result p.DerivedResult) (p.DerivedReceipt, error) {
	if r.inTx || !s.Valid() || result.Config.Validate() != nil || result.SplitterProfile != result.Config.Profile() || result.ParserProfile != parsed.Profile || result.ManifestHash != parsed.ManifestHash || result.ParseHash != resultHash(parsed) {
		return p.DerivedReceipt{}, ErrInvalid
	}
	var receipt p.DerivedReceipt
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
		var fileRows []projectFileRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("file_id ASC").Find(&fileRows).Error; e != nil {
			return e
		}
		files := make([]p.ProjectFile, 0, len(fileRows))
		for _, f := range fileRows {
			v := f.domain()
			if v.Validate() != nil {
				return ErrIntegrity
			}
			files = append(files, v)
		}
		if e := verifyFrozen(row.domain(), files); e != nil {
			return e
		}
		var symbolRows []symbolRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Find(&symbolRows).Error; e != nil {
			return e
		}
		symbols, e := checkParsed(row, files, symbolRows, parsed, parseReceipt)
		if e != nil {
			return e
		}
		mapped, e := p.MapOccurrences(s, parsed, parseReceipt)
		if e != nil || !reflect.DeepEqual(mapped, result.Occurrences) {
			return ErrIntegrity
		}
		stats, e := p.MeasureDerived(s, files, symbols, result.Occurrences, result.Chunks, result.Config)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(stats, result.Stats) {
			return ErrIntegrity
		}
		if result.RepoMap.Profile != p.RepoMapProfile || result.RepoMap.Scope != s || result.RepoMap.ManifestHash != result.ManifestHash || result.RepoMap.ParserProfile != parsed.Profile || result.RepoMap.SplitterProfile != result.SplitterProfile || !reflect.DeepEqual(result.RepoMap.Coverage, stats) {
			return ErrIntegrity
		}
		digest := resultHash(result)
		var counts map[string]json.RawMessage
		if json.Unmarshal(row.Counts, &counts) != nil {
			return ErrIntegrity
		}
		var occurrenceRows []occurrenceRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Find(&occurrenceRows).Error; e != nil {
			return e
		}
		var chunkRows []chunkRow
		if e := tx.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Find(&chunkRows).Error; e != nil {
			return e
		}
		if row.SplitterProfile != nil {
			if *row.SplitterProfile != result.SplitterProfile {
				return ErrConflict
			}
			var prior savedDerivation
			if json.Unmarshal(counts["Derivation"], &prior) != nil || prior.ResultHash != digest || prior.ParseHash != result.ParseHash || prior.RepoMapHash != result.RepoMap.Digest() || prior.RepoMapProfile != p.RepoMapProfile || !reflect.DeepEqual(prior.Stats, stats) || len(occurrenceRows) != len(result.Occurrences) || len(chunkRows) != len(result.Chunks) {
				return ErrIntegrity
			}
			occurrences := make([]p.Occurrence, 0, len(occurrenceRows))
			for _, o := range occurrenceRows {
				occurrences = append(occurrences, o.domain())
			}
			if !reflect.DeepEqual(p.CanonicalOccurrences(occurrences), result.Occurrences) {
				return ErrIntegrity
			}
			byID := map[string]p.Chunk{}
			for _, c := range chunkRows {
				byID[c.ChunkID] = c.domain()
			}
			for _, dc := range result.Chunks {
				if !reflect.DeepEqual(byID[dc.Chunk.ChunkID], dc.Chunk) {
					return ErrIntegrity
				}
			}
			receipt.Reused = true
			return nil
		}
		if len(occurrenceRows) != 0 || len(chunkRows) != 0 || len(counts["Derivation"]) != 0 {
			return ErrIntegrity
		}
		for _, o := range result.Occurrences {
			if o.OccurrenceID != 0 {
				return ErrInvalid
			}
			v := encodeOccurrence(o)
			if e := tx.db.WithContext(ctx).Create(&v).Error; e != nil {
				return e
			}
		}
		for _, c := range result.Chunks {
			v := encodeChunk(c.Chunk)
			if e := tx.db.WithContext(ctx).Create(&v).Error; e != nil {
				return e
			}
		}
		marker, e := json.Marshal(savedDerivation{ResultHash: digest, ParseHash: result.ParseHash, RepoMapHash: result.RepoMap.Digest(), RepoMapProfile: p.RepoMapProfile, Stats: stats})
		if e != nil {
			return e
		}
		counts["Derivation"] = marker
		encoded, e := json.Marshal(counts)
		if e != nil {
			return e
		}
		update := tx.db.WithContext(ctx).Model(&projectVersionRow{}).Where("project_id = ? AND version_id = ?", s.ProjectID, s.VersionID).Updates(map[string]any{"splitter_profile": result.SplitterProfile, "counts": string(encoded)})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrIntegrity
		}
		return nil
	})
	if e != nil {
		return p.DerivedReceipt{}, e
	}
	return receipt, nil
}

// These are scoped management reads, including PENDING. Evidence reads must use
// the explicitly READY-gated path below; there is no Code RAG integration here.
func (r *MySQL) ListSymbols(ctx context.Context, s p.Scope) ([]p.Symbol, error) {
	if _, e := r.GetVersion(ctx, s); e != nil {
		return nil, e
	}
	var rows []symbolRow
	e := r.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("symbol_id ASC").Find(&rows).Error
	out := make([]p.Symbol, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.domain())
	}
	return out, e
}
func (r *MySQL) ListOccurrences(ctx context.Context, s p.Scope) ([]p.Occurrence, error) {
	if _, e := r.GetVersion(ctx, s); e != nil {
		return nil, e
	}
	var rows []occurrenceRow
	e := r.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("occurrence_id ASC").Find(&rows).Error
	out := make([]p.Occurrence, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.domain())
	}
	return out, e
}
func (r *MySQL) ListChunks(ctx context.Context, s p.Scope) ([]p.Chunk, error) {
	if _, e := r.GetVersion(ctx, s); e != nil {
		return nil, e
	}
	var rows []chunkRow
	e := r.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Find(&rows).Error
	out := make([]p.Chunk, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.domain())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FileID != out[j].FileID {
			return out[i].FileID < out[j].FileID
		}
		return out[i].Ordinal < out[j].Ordinal
	})
	return out, e
}
func (r *MySQL) ReadChunkSource(ctx context.Context, s p.Scope, id string) (p.SourceLocation, []byte, error) {
	c, e := r.GetChunk(ctx, s, id)
	if e != nil {
		return p.SourceLocation{}, nil, e
	}
	f, e := r.GetFile(ctx, s, c.FileID)
	if e != nil {
		return p.SourceLocation{}, nil, e
	}
	return p.LocateChunk(f, c)
}
func (r *MySQL) ReadReadyChunkSource(ctx context.Context, s p.Scope, id string) (p.SourceLocation, []byte, error) {
	if _, e := r.GetReadyVersion(ctx, s); e != nil {
		return p.SourceLocation{}, nil, e
	}
	return r.ReadChunkSource(ctx, s, id)
}
