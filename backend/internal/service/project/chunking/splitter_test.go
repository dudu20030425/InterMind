package chunking

import (
	p "ai-eino-interview-agent/internal/domain/project"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

func fixture(t *testing.T, values map[string]string) ([]p.ProjectFile, []p.Symbol) {
	t.Helper()
	names := []string{}
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	files := []p.ProjectFile{}
	for i, name := range names {
		raw := []byte(values[name])
		h := p.HashBytes(raw)
		files = append(files, p.ProjectFile{FileID: uint64(i + 1), VersionID: 7, Path: name, PathHash: p.HashBytes([]byte(name)), RawContent: raw, ContentHash: &h, ByteSize: uint64(len(raw)), Disposition: p.Included, ParseStatus: p.ParsePending})
	}
	r, _, e := parsing.Analyze(context.Background(), 7, p.HashBytes([]byte("fixture")), files)
	if e != nil {
		t.Fatal(e)
	}
	status := map[uint64]p.ParseStatus{}
	for _, f := range r.Files {
		status[f.FileID] = f.Status
	}
	for i := range files {
		files[i].ParseStatus = status[files[i].FileID]
	}
	symbols := []p.Symbol{}
	for i, ps := range r.Symbols {
		v := ps.Symbol
		v.SymbolID = uint64(i + 1)
		symbols = append(symbols, v)
	}
	return files, symbols
}
func assertCoverage(t *testing.T, files []p.ProjectFile, chunks []p.DerivedChunk, cfg p.SplitterConfig) {
	t.Helper()
	for _, f := range files {
		var joined []byte
		ordinal := uint64(0)
		for _, dc := range chunks {
			c := dc.Chunk
			if c.FileID != f.FileID {
				continue
			}
			raw := f.RawContent[c.StartByte:c.EndByte]
			if c.StartByte != uint64(len(joined)) || c.Ordinal != ordinal || len(raw) > cfg.MaxChunkBytes || !utf8.Valid(raw) || c.ContentHash != p.HashBytes(raw) {
				t.Fatal("invalid chunk", c)
			}
			joined = append(joined, raw...)
			ordinal++
		}
		if !bytes.Equal(joined, f.RawContent) {
			t.Fatal("source lost", f.Path)
		}
	}
}
func TestGoDeclarationsStatementsAndRawImport(t *testing.T) {
	ordinary := "func Ordinary(){\n" + strings.Repeat("// 普通函数保持完整\n", 80) + "}\n"
	long := "func Long(){\n" + strings.Repeat("println(\"中文😀 statement\")\n", 400) + "}\n"
	raw := "\xef\xbb\xbf// header\r\npackage p\r\nimport `foo\rbar`\r\n// comments\nconst (A=1;B=2)\nvar x,y=1,2\ntype T struct{ N int }\ntype I interface{F()}\nfunc AFunc(){}\nfunc BFunc(){}\n" + ordinary + long + "// tail\n"
	files, symbols := fixture(t, map[string]string{"a.go": raw})
	scope := p.Scope{OwnerID: 1, ProjectID: 2, VersionID: 7}
	cfg := p.DefaultSplitterConfig()
	chunks, timing, e := Split(context.Background(), scope, files, symbols, cfg)
	if e != nil {
		t.Fatal(e)
	}
	assertCoverage(t, files, chunks, cfg)
	ordinaryStart := uint64(bytes.Index([]byte(raw), []byte("func Ordinary")))
	ordinaryEnd := ordinaryStart + uint64(len(strings.TrimSuffix(ordinary, "\n")))
	contained := false
	parents := 0
	statementChunks := 0
	for _, dc := range chunks {
		c := dc.Chunk
		if c.StartByte <= ordinaryStart && c.EndByte >= ordinaryEnd {
			contained = true
		}
		if c.ParentSymbolID != nil {
			for _, sym := range symbols {
				if sym.SymbolID == *c.ParentSymbolID {
					if c.StartByte < sym.StartByte || c.EndByte > sym.EndByte {
						t.Fatal("false parent")
					}
					if sym.ShortName == "Long" {
						parents++
					}
				}
			}
		}
		if dc.Strategy == "statement" {
			statementChunks++
		}
		importStart := uint64(bytes.Index([]byte(raw), []byte("`foo\rbar`")))
		importEnd := importStart + uint64(len("`foo\rbar`"))
		if c.EndByte > importStart && c.EndByte < importEnd {
			t.Fatal("raw import physically split")
		}
	}
	if !contained || parents < 2 || statementChunks < 2 {
		t.Fatal("structure lost", contained, parents, statementChunks)
	}
	stats, e := p.MeasureDerived(scope, files, symbols, nil, chunks, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("Go chunks=%+v AST=%v split=%v long_parent_chunks=%d", stats, timing.AST, timing.Split, parents)
}
func TestTextUTF8CoverageIdentityAndLimits(t *testing.T) {
	files, symbols := fixture(t, map[string]string{"a.py": "# 中文\r\n" + strings.Repeat("print('ok')\r\n", 500), "b.js": strings.Repeat("😀中文", 2000), "c.md": "# Short\n", "d.sql": "SELECT 1;", "empty.txt": "", "white.txt": strings.Repeat(" \r\n", 3000), "bad.go": "package p\nfunc () F() {}", "long.go": "package p\nvar Long=`" + strings.Repeat("中😀\r", 2000) + "`"})
	cfg := p.DefaultSplitterConfig()
	scope := p.Scope{OwnerID: 1, ProjectID: 2, VersionID: 7}
	chunks, _, e := Split(context.Background(), scope, files, symbols, cfg)
	if e != nil {
		t.Fatal(e)
	}
	assertCoverage(t, files, chunks, cfg)
	stats, e := p.MeasureDerived(scope, files, symbols, nil, chunks, cfg)
	if e != nil {
		t.Fatal(e)
	}
	if stats.NonIndexable == 0 || stats.Strategies["utf8"] == 0 {
		t.Fatal(stats)
	}
	for _, dc := range chunks {
		for _, f := range files {
			if f.FileID == dc.Chunk.FileID {
				if f.Path == "empty.txt" {
					t.Fatal("zero chunk")
				}
				if f.Path == "white.txt" && dc.Chunk.Indexable {
					t.Fatal("white embedding")
				}
				if f.ParseStatus == p.ParseFallback && dc.Chunk.ParentSymbolID != nil {
					t.Fatal("fallback fake structure")
				}
			}
		}
	}
	reversed := append([]p.ProjectFile(nil), files...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	again, _, e := Split(context.Background(), scope, reversed, symbols, cfg)
	if e != nil {
		t.Fatal(e)
	}
	a, _ := json.Marshal(chunks)
	b, _ := json.Marshal(again)
	if !bytes.Equal(a, b) {
		t.Fatal("input order identity")
	}
	small := cfg
	small.MaxIndexableChunks = 1
	if partial, _, e := Split(context.Background(), scope, files, symbols, small); !errors.Is(e, p.ErrDerivedLimit) || partial != nil {
		t.Fatal("limit partial success", e)
	}
	small = cfg
	small.MaxTotalChunks = 1
	small.MaxIndexableChunks = 1
	if partial, _, e := Split(context.Background(), scope, files, symbols, small); !errors.Is(e, p.ErrDerivedLimit) || partial != nil {
		t.Fatal(e)
	}
}
