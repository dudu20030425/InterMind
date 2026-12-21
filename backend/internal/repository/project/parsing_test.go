package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func parseFixture(t *testing.T) (*MySQL, *memoryDB, p.Scope, p.ParseResult) {
	t.Helper()
	r, m := setup(t)
	snapshot := prepared(t)
	submitted := submit(t, r, p.SubmitRequest{OwnerID: 7, Name: "parse"}, snapshot)
	scope := p.Scope{OwnerID: 7, ProjectID: submitted.ProjectID, VersionID: submitted.VersionID}
	_, files, e := r.ReadFrozenSnapshot(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	result := p.ParseResult{ManifestHash: snapshot.ManifestHash, Profile: "fixture-parser-v1", Stats: p.ParseStats{Symbols: 2, SymbolKinds: map[string]int{"interface": 1, "interface_method": 1}}}
	for _, f := range files {
		result.Files = append(result.Files, p.ParsedFile{FileID: f.FileID, Status: p.ParseParsed})
	}
	parent := p.ParsedSymbol{Key: string(p.HashBytes([]byte("parent"))), Symbol: p.Symbol{VersionID: scope.VersionID, FileID: files[0].FileID, Kind: "interface", ShortName: "Parent", QualifiedName: "fixture.Parent", ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 9}}}
	child := p.ParsedSymbol{Key: string(p.HashBytes([]byte("child"))), ParentKey: parent.Key, Symbol: p.Symbol{VersionID: scope.VersionID, FileID: files[0].FileID, Kind: "interface_method", ShortName: "Child", QualifiedName: "fixture.Parent.Child", ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 6}}}
	result.Symbols = []p.ParsedSymbol{parent, child}
	return r, m, scope, result
}
func TestParsePersistenceFreezeReplayAndCounts(t *testing.T) {
	r, m, s, result := parseFixture(t)
	v, e := r.GetVersion(ctx, s)
	v = ok(t, v, e)
	var before map[string]json.RawMessage
	json.Unmarshal(v.Counts, &before)
	oldFiles := cloneTables(m.tables)["opt2_project_files"]
	oldManifest := append([]byte(nil), m.tables["opt2_project_versions"][0]["manifest_hash"].([]byte)...)
	queryStart := len(m.queries)
	receipt, e := r.SaveParseResult(ctx, s, result)
	receipt = ok(t, receipt, e)
	if receipt.Reused || len(receipt.SymbolIDs) != 2 {
		t.Fatal(receipt)
	}
	fullFileQueries := 0
	for _, q := range m.queries[queryStart:] {
		if strings.Contains(q, "FROM `opt2_project_files`") {
			fullFileQueries++
		}
	}
	if fullFileQueries != 1 {
		t.Fatal("repeated raw reads", fullFileQueries)
	}
	parentID := receipt.SymbolIDs[result.Symbols[0].Key]
	childID := receipt.SymbolIDs[result.Symbols[1].Key]
	child, e := r.GetSymbol(ctx, s, childID)
	child = ok(t, child, e)
	if child.ParentSymbolID == nil || *child.ParentSymbolID != parentID {
		t.Fatal(child)
	}
	v, e = r.GetVersion(ctx, s)
	v = ok(t, v, e)
	if v.ParserProfile == nil || *v.ParserProfile != result.Profile || v.Status != p.Pending {
		t.Fatal(v)
	}
	var after map[string]json.RawMessage
	json.Unmarshal(v.Counts, &after)
	for k, b := range before {
		if !reflect.DeepEqual(b, after[k]) {
			t.Fatal("upload stats overwritten", k)
		}
	}
	if len(after["Parsing"]) == 0 {
		t.Fatal("no parse stats")
	}
	for i, f := range m.tables["opt2_project_files"] {
		if normalized(f["parse_status"]) != "PARSED" {
			t.Fatal("status")
		}
		for _, key := range []string{"raw_content", "path", "path_hash", "content_hash", "byte_size"} {
			if !reflect.DeepEqual(f[key], oldFiles[i][key]) {
				t.Fatal("source modified", key)
			}
		}
	}
	if !reflect.DeepEqual(m.tables["opt2_project_versions"][0]["manifest_hash"], oldManifest) {
		t.Fatal("manifest changed")
	}
	replay, e := r.SaveParseResult(ctx, s, result)
	replay = ok(t, replay, e)
	if !replay.Reused || !reflect.DeepEqual(replay.SymbolIDs, receipt.SymbolIDs) || len(m.tables["opt2_symbols"]) != 2 {
		t.Fatal("duplicate parse")
	}
	result.Profile = "different-profile"
	if _, e = r.SaveParseResult(ctx, s, result); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if _, _, e = r.ReadFrozenSnapshot(ctx, s); e != nil {
		t.Fatal("mutable parse state broke manifest", e)
	}
}
func TestParseScopeIntegrityAndPartialRecords(t *testing.T) {
	for _, target := range []string{"owner", "project", "file", "version", "unfrozen", "ready", "failed", "raw", "manifest", "existing", "counts", "parent"} {
		t.Run(target, func(t *testing.T) {
			r, m, s, result := parseFixture(t)
			switch target {
			case "owner":
				s.OwnerID = 8
			case "project":
				s.ProjectID++
			case "file":
				result.Symbols[0].Symbol.FileID = 99
			case "version":
				result.Symbols[0].Symbol.VersionID++
			case "unfrozen":
				m.tables["opt2_project_versions"][0]["manifest_hash"] = nil
			case "ready":
				m.tables["opt2_project_versions"][0]["status"] = "READY"
			case "failed":
				m.tables["opt2_project_versions"][0]["status"] = "FAILED"
			case "raw":
				m.tables["opt2_project_files"][0]["raw_content"] = []byte("corrupt")
			case "manifest":
				result.ManifestHash = p.HashBytes([]byte("wrong"))
			case "existing":
				m.tables["opt2_symbols"] = []memoryRow{{"symbol_id": int64(99), "version_id": s.VersionID}}
			case "counts":
				m.tables["opt2_project_versions"][0]["counts"] = "{}"
			case "parent":
				result.Symbols[1].ParentKey = string(p.HashBytes([]byte("missing")))
			}
			before := cloneTables(m.tables)
			if _, e := r.SaveParseResult(ctx, s, result); e == nil {
				t.Fatal("invalid parse accepted")
			}
			if !reflect.DeepEqual(before, m.tables) {
				t.Fatal("failure wrote records")
			}
		})
	}
}
func TestParseTransactionFailures(t *testing.T) {
	for _, target := range []string{"symbol", "file-status", "version-stats", "commit"} {
		t.Run(target, func(t *testing.T) {
			r, m, s, result := parseFixture(t)
			before := cloneTables(m.tables)
			switch target {
			case "symbol":
				m.failSQL = "INSERT INTO `opt2_symbols`"
				m.failAfter = 1
			case "file-status":
				m.failSQL = "UPDATE `opt2_project_files`"
			case "version-stats":
				m.failSQL = "UPDATE `opt2_project_versions`"
			case "commit":
				m.loseCommit = true
			}
			if receipt, e := r.SaveParseResult(ctx, s, result); e == nil || receipt.SymbolIDs != nil {
				t.Fatal("failed parse returned success", receipt, e)
			}
			if target != "commit" && !reflect.DeepEqual(before, m.tables) {
				t.Fatal("partial parse survived")
			}
		})
	}
}
