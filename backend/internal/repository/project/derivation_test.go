package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func derivationFixture(t *testing.T) (*MySQL, *memoryDB, p.Scope, p.ParseResult, p.ParseReceipt, p.DerivedResult) {
	t.Helper()
	r, m, s, parsed := parseFixture(t)
	_, files, e := r.ReadFrozenSnapshot(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	for _, sp := range []p.ByteSpan{{StartByte: 3, EndByte: 6}, {StartByte: 6, EndByte: 9}} {
		parsed.References = append(parsed.References, p.StaticReference{FileID: files[0].FileID, SourceKey: parsed.Symbols[0].Key, TargetKey: parsed.Symbols[1].Key, TargetText: string(files[0].RawContent[sp.StartByte:sp.EndByte]), Kind: "symbol_reference", ByteSpan: sp, Resolution: p.Exact})
	}
	receipt, e := r.SaveParseResult(ctx, s, parsed)
	receipt = ok(t, receipt, e)
	_, files, e = r.ReadFrozenSnapshot(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(ctx, s)
	symbols = ok(t, symbols, e)
	occurrences, e := p.MapOccurrences(s, parsed, receipt)
	occurrences = ok(t, occurrences, e)
	cfg := p.DefaultSplitterConfig()
	chunks := []p.DerivedChunk{}
	for _, f := range files {
		h := *f.ContentHash
		span := p.ByteSpan{StartByte: 0, EndByte: f.ByteSize}
		chunks = append(chunks, p.DerivedChunk{Strategy: "line", Chunk: p.Chunk{ChunkID: p.ChunkIdentity(s, f.Path, span, h, cfg.Profile()), VersionID: s.VersionID, FileID: f.FileID, ByteSpan: span, ContentHash: h, SplitterVersion: cfg.Profile(), Indexable: true, EmbeddingInputHash: &h, IndexState: p.IndexPending}})
	}
	stats, e := p.MeasureDerived(s, files, symbols, occurrences, chunks, cfg)
	stats = ok(t, stats, e)
	navigation, e := p.BuildRepoMap(s, parsed.ManifestHash, parsed.Profile, cfg.Profile(), files, symbols, occurrences, chunks, stats)
	navigation = ok(t, navigation, e)
	result := p.DerivedResult{ManifestHash: parsed.ManifestHash, ParseHash: resultHash(parsed), ParserProfile: parsed.Profile, Config: cfg, SplitterProfile: cfg.Profile(), Occurrences: occurrences, Chunks: chunks, Stats: stats, RepoMap: navigation}
	return r, m, s, parsed, receipt, result
}
func TestDerivedPersistenceReplayAndProtection(t *testing.T) {
	r, m, s, parsed, receipt, result := derivationFixture(t)
	before := cloneTables(m.tables)
	start := len(m.queries)
	saved, e := r.SaveDerivedResult(ctx, s, parsed, receipt, result)
	saved = ok(t, saved, e)
	if saved.Reused {
		t.Fatal("first reused")
	}
	reads := 0
	for _, q := range m.queries[start:] {
		if strings.Contains(q, "FROM `opt2_project_files`") {
			reads++
		}
	}
	if reads != 1 {
		t.Fatal("per-record raw reads", reads)
	}
	for _, table := range []string{"opt2_project_files", "opt2_symbols", "opt2_import_jobs", "opt2_projects"} {
		if !reflect.DeepEqual(before[table], m.tables[table]) {
			t.Fatal("earlier data changed", table)
		}
	}
	var oldCounts, newCounts map[string]json.RawMessage
	json.Unmarshal([]byte(normalized(before["opt2_project_versions"][0]["counts"])), &oldCounts)
	json.Unmarshal([]byte(normalized(m.tables["opt2_project_versions"][0]["counts"])), &newCounts)
	for key, v := range oldCounts {
		if !reflect.DeepEqual(v, newCounts[key]) {
			t.Fatal("counts changed", key)
		}
	}
	for _, key := range []string{"manifest_hash", "parser_profile", "filter_profile", "external_model_consent", "status", "embedding_profile"} {
		if !reflect.DeepEqual(before["opt2_project_versions"][0][key], m.tables["opt2_project_versions"][0][key]) {
			t.Fatal(key)
		}
	}
	if len(m.tables["opt2_occurrences"]) != 2 || len(m.tables["opt2_chunks"]) != 2 {
		t.Fatal("missing data")
	}
	saved, e = r.SaveDerivedResult(ctx, s, parsed, receipt, result)
	saved = ok(t, saved, e)
	if !saved.Reused || len(m.tables["opt2_occurrences"]) != 2 {
		t.Fatal("duplicate rows")
	}
	loc, raw, e := r.ReadChunkSource(ctx, s, result.Chunks[0].Chunk.ChunkID)
	if e != nil || loc.StartLine != 1 || len(raw) == 0 {
		t.Fatal(loc, e)
	}
	if _, _, e = r.ReadReadyChunkSource(ctx, s, result.Chunks[0].Chunk.ChunkID); !errors.Is(e, ErrNotReady) {
		t.Fatal("pending evidence", e)
	}
	wrong := s
	wrong.OwnerID = 8
	if _, _, e = r.ReadChunkSource(ctx, wrong, result.Chunks[0].Chunk.ChunkID); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	result.SplitterProfile = "different"
	if _, e = r.SaveDerivedResult(ctx, s, parsed, receipt, result); e == nil {
		t.Fatal("bad profile accepted")
	}
}
func TestDerivedRejectsScopeReferencesAndPartialState(t *testing.T) {
	for _, kind := range []string{"owner", "project", "version", "target", "source", "key-map", "span", "chunk-hash", "chunk-parent", "parse-profile", "ready", "partial", "tampered-row"} {
		t.Run(kind, func(t *testing.T) {
			r, m, s, parsed, receipt, result := derivationFixture(t)
			switch kind {
			case "owner":
				s.OwnerID++
			case "project":
				s.ProjectID++
			case "version":
				s.VersionID++
			case "target":
				id := uint64(999)
				result.Occurrences[0].TargetSymbolID = &id
			case "source":
				id := uint64(999)
				result.Occurrences[0].SourceSymbolID = &id
			case "key-map":
				receipt.SymbolIDs[parsed.Symbols[0].Key] = 999
			case "span":
				result.Chunks[0].Chunk.EndByte++
			case "chunk-hash":
				result.Chunks[0].Chunk.ContentHash = p.HashBytes([]byte("bad"))
			case "chunk-parent":
				id := uint64(999)
				result.Chunks[0].Chunk.ParentSymbolID = &id
			case "parse-profile":
				m.tables["opt2_project_versions"][0]["parser_profile"] = nil
			case "ready":
				m.tables["opt2_project_versions"][0]["status"] = "READY"
			case "partial":
				m.tables["opt2_occurrences"] = []memoryRow{{"occurrence_id": int64(90), "version_id": s.VersionID}}
			case "tampered-row":
				if _, e := r.SaveDerivedResult(ctx, s, parsed, receipt, result); e != nil {
					t.Fatal(e)
				}
				m.tables["opt2_chunks"][0]["end_byte"] = int64(99)
			}
			before := cloneTables(m.tables)
			if _, e := r.SaveDerivedResult(ctx, s, parsed, receipt, result); e == nil {
				t.Fatal("invalid data accepted")
			}
			if !reflect.DeepEqual(before, m.tables) {
				t.Fatal("failure mutated tables")
			}
		})
	}
}
func TestDerivedAtomicFailures(t *testing.T) {
	for _, kind := range []string{"occurrence", "chunk", "marker", "unknown-commit"} {
		t.Run(kind, func(t *testing.T) {
			r, m, s, parsed, receipt, result := derivationFixture(t)
			before := cloneTables(m.tables)
			switch kind {
			case "occurrence":
				m.failSQL = "INSERT INTO `opt2_occurrences`"
				m.failAfter = 1
			case "chunk":
				m.failSQL = "INSERT INTO `opt2_chunks`"
				m.failAfter = 1
			case "marker":
				m.failSQL = "UPDATE `opt2_project_versions`"
			case "unknown-commit":
				m.loseCommit = true
			}
			if value, e := r.SaveDerivedResult(ctx, s, parsed, receipt, result); e == nil || value.Reused {
				t.Fatal("false success", value, e)
			}
			if kind != "unknown-commit" && !reflect.DeepEqual(before, m.tables) {
				t.Fatal("partial success")
			}
			if kind == "unknown-commit" {
				v, e := r.SaveDerivedResult(ctx, s, parsed, receipt, result)
				if e != nil || !v.Reused {
					t.Fatal("commit reconciliation", e)
				}
			}
		})
	}
}
