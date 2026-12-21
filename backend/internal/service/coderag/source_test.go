package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

type sourceFixture struct {
	*readFixture
	file        p.ProjectFile
	symbols     []p.Symbol
	occurrences []p.Occurrence
	mutate      func(*p.ProjectFile, *p.Chunk)
	afterFiles  func()
	listError   error
}

func (f *sourceFixture) ListFiles(context.Context, p.Scope) ([]p.ProjectFile, error) {
	if f.afterFiles != nil {
		f.afterFiles()
	}
	file := f.file
	chunk := f.chunk
	if f.mutate != nil {
		f.mutate(&file, &chunk)
	}
	return []p.ProjectFile{file}, f.listError
}
func (f *sourceFixture) ListChunks(context.Context, p.Scope) ([]p.Chunk, error) {
	file := f.file
	chunk := f.chunk
	if f.mutate != nil {
		f.mutate(&file, &chunk)
	}
	return []p.Chunk{chunk}, nil
}
func (f *sourceFixture) ListSymbols(context.Context, p.Scope) ([]p.Symbol, error) {
	return f.symbols, nil
}
func (f *sourceFixture) ListOccurrences(context.Context, p.Scope) ([]p.Occurrence, error) {
	return f.occurrences, nil
}
func setupSource(t *testing.T) (*sourceFixture, *Boundary, Snapshot) {
	t.Helper()
	f, b, _, _, _, _ := setup(t)
	hash := p.HashBytes(f.raw)
	file := p.ProjectFile{Path: "a.go", PathHash: p.HashBytes([]byte("a.go")), Language: "go", ByteSize: uint64(len(f.raw)), ContentHash: &hash, RawContent: f.raw, Disposition: p.Included, ParseStatus: p.ParseParsed}
	sealed, e := p.SealSnapshot([]p.ProjectFile{file}, "fixture-filter")
	if e != nil {
		t.Fatal(e)
	}
	file.FileID = 4
	file.VersionID = 3
	f.build.ManifestHash = sealed.ManifestHash
	f.version.ManifestHash = &sealed.ManifestHash
	profile := "fixture-filter"
	f.version.FilterProfile = &profile
	sf := &sourceFixture{readFixture: f, file: file}
	sym := p.Symbol{SymbolID: 1, VersionID: 3, FileID: 4, Kind: "package", ShortName: "sample", ByteSpan: p.ByteSpan{StartByte: 8, EndByte: 14}}
	sym.QualifiedName = fmt.Sprintf("v3|local:.:sample||package|sample|8")
	sf.symbols = []p.Symbol{sym}
	id := uint64(1)
	sf.occurrences = []p.Occurrence{{OccurrenceID: 1, VersionID: 3, FileID: 4, SourceSymbolID: &id, TargetSymbolID: &id, TargetText: "sample", Kind: "reference", Resolution: p.Exact, ByteSpan: sym.ByteSpan}}
	manifest, _, e := p.NewIndexManifest(f.build, []p.Chunk{f.chunk})
	if e != nil {
		t.Fatal(e)
	}
	f.version.Counts, _ = json.Marshal(map[string]any{"Indexing": p.IndexingMarker{Manifest: &manifest}, "Parsing": map[string]any{"Stats": map[string]int{"Symbols": 1}}, "Derivation": map[string]any{"Stats": p.DerivationStats{Chunks: 1, Indexable: 1, FileCount: 1, Occurrences: 1}}})
	b.repository = sf
	s, e := b.PrepareFixture(context.Background(), 2, 3)
	if e != nil {
		t.Fatal(e)
	}
	return sf, b, s
}
func TestSourceReadBatchingStatesAndFailures(t *testing.T) {
	for _, mode := range []string{"found", "no_match", "disabled", "no_terms", "canceled", "deadline", "execution", "deleted_at_end", "cancel_during_read"} {
		t.Run(mode, func(t *testing.T) {
			f, b, s := setupSource(t)
			retriever, _ := NewKeywordRetriever(b, time.Second)
			q := vectorRequest()
			q.Keywords = []string{"sample"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "no_match":
				q.Keywords = []string{"missingToken"}
			case "disabled":
				q.Budget.KeywordHits = 0
			case "no_terms":
				q.Keywords = []string{"the"}
			case "canceled":
				cancel()
			case "deadline":
				var c context.CancelFunc
				ctx, c = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer c()
			case "execution":
				f.listError = errors.New("private cause")
			case "deleted_at_end":
				f.afterFiles = func() { f.err = repo.ErrNotFound }
			case "cancel_during_read":
				f.afterFiles = cancel
			}
			out, e := retriever.Retrieve(ctx, s, q)
			if mode == "deleted_at_end" && !errors.Is(e, d.ErrAuthorization) {
				t.Fatal(out, e)
			}
			if mode == "cancel_during_read" && !errors.Is(e, context.Canceled) {
				t.Fatal(out, e)
			}
			switch mode {
			case "found":
				if e != nil || out.Status != d.Found || len(out.Candidates) != 1 || out.Metrics.RepositoryReads["ListFiles"] != 1 || out.Metrics.RepositoryReads["ListChunks"] != 1 || out.Metrics.RepositoryReads["GetReadyVersion"] != 2 || out.Metrics.RepositoryReads["ListSymbols"] != 0 {
					t.Fatal(out, e)
				}
			case "no_match":
				if e != nil || out.Status != d.NoMatch {
					t.Fatal(out, e)
				}
			case "disabled", "no_terms":
				if e != nil || !out.Skipped || out.Status != "" || out.Metrics.RepositoryReads["ListFiles"] != 0 {
					t.Fatal(out, e)
				}
			default:
				if e == nil || out.Status != "" || len(out.Candidates) > 0 {
					t.Fatal(out, e)
				}
			}
		})
	}
}
func TestSourceIdentityIntegrity(t *testing.T) {
	for _, mode := range []string{"file", "chunk_id", "version", "span", "content", "input_hash", "symbol", "occurrence", "resolution"} {
		t.Run(mode, func(t *testing.T) {
			f, b, s := setupSource(t)
			switch mode {
			case "file":
				f.mutate = func(file *p.ProjectFile, _ *p.Chunk) { file.FileID = 99 }
			case "chunk_id":
				f.chunk.ChunkID = string(p.HashBytes([]byte("wrong")))
			case "version":
				f.chunk.VersionID++
			case "span":
				f.chunk.EndByte++
			case "content":
				f.chunk.ContentHash = p.HashBytes([]byte("wrong"))
			case "input_hash":
				h := p.HashBytes([]byte("wrong"))
				f.chunk.EmbeddingInputHash = &h
			case "symbol":
				f.symbols[0].QualifiedName = "wrong"
			case "occurrence":
				f.occurrences[0].TargetText = "wrong"
			case "resolution":
				f.occurrences[0].Resolution = p.Unresolved
			}
			retriever, _ := NewSymbolRetriever(b, time.Second)
			q := vectorRequest()
			q.Symbols = []d.SymbolHint{{ShortName: "sample"}}
			out, e := retriever.Retrieve(context.Background(), s, q)
			if !errors.Is(e, d.ErrIntegrity) || len(out.Candidates) > 0 || out.Status != "" {
				t.Fatal(mode, out, e)
			}
		})
	}
}
func TestSymbolGradesAndDirectRelations(t *testing.T) {
	f, b, s := setupSource(t)
	sym := f.symbols[0]
	file := f.file
	if symbolGrade(sym, file, d.SymbolHint{QualifiedName: sym.QualifiedName}) != 4 || symbolGrade(sym, file, d.SymbolHint{ShortName: "sample", File: "a.go"}) != 2 || symbolGrade(sym, file, d.SymbolHint{ShortName: "sample", Package: "sample"}) != 2 || symbolGrade(sym, file, d.SymbolHint{ShortName: "Sample"}) != 0 || symbolGrade(sym, file, d.SymbolHint{QualifiedName: sym.QualifiedName, Receiver: "wrong"}) != 0 {
		t.Fatal("match priority/case")
	}
	if overlap(p.ByteSpan{StartByte: 1, EndByte: 2}, p.ByteSpan{StartByte: 2, EndByte: 3}) {
		t.Fatal("half-open boundary")
	}
	retriever, _ := NewSymbolRetriever(b, time.Second)
	q := vectorRequest()
	q.Symbols = []d.SymbolHint{{ShortName: "sample"}}
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	for _, resolution := range []p.Resolution{p.Exact, p.Candidate, p.Unresolved} {
		f.occurrences[0].Resolution = resolution
		if resolution == p.Unresolved {
			f.occurrences[0].TargetSymbolID = nil
		}
		out, e := retriever.Retrieve(context.Background(), s, q)
		if e != nil || out.Status != d.Found || len(out.Candidates) != 1 {
			t.Fatal(out, e)
		}
		relation := false
		for _, reason := range out.Candidates[0].Matches {
			if reason.Occurrence != nil {
				relation = true
				if reason.Occurrence.Resolution != resolution {
					t.Fatal(reason)
				}
			}
		}
		if relation != (resolution != p.Unresolved) {
			t.Fatal(resolution, out)
		}
	}
	q.Symbols = nil
	q.SemanticQuery = "如何解释这个机制"
	out, e := retriever.Retrieve(context.Background(), s, q)
	if e != nil || !out.Skipped || out.Metrics.RepositoryReads["ListSymbols"] != 0 {
		t.Fatal(out, e)
	}
}
