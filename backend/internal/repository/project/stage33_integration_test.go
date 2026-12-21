package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

type stage33Query struct {
	ID               string    `json:"query_id"`
	Purpose          d.Purpose `json:"purpose"`
	Query            string    `json:"semantic_query"`
	Objective, Claim string
	Required         []d.EvidenceRole `json:"required_evidence"`
}

func (q stage33Query) request() d.CodeSearchRequest {
	return d.CodeSearchRequest{QueryID: q.ID, Purpose: q.Purpose, SemanticQuery: q.Query, Objective: q.Objective, Claim: q.Claim, RequiredEvidence: q.Required, Budget: d.DefaultSearchBudget()}
}
func stage33Ready(t *testing.T, inputs map[string][]byte) (*repo.MySQL, p.Scope, *index.FixtureEmbedding, *index.FixtureIndex, *rag.Boundary, rag.Snapshot, p.SubmitRequest, []byte, func() []string) {
	t.Helper()
	r, _, sql := repo.NewStage27TestRepository(t)
	s, request, archive := zipUpload(t, r, inputs)
	runParseWorker(t, r)
	embedding := index.NewFixtureEmbedding(8)
	idx := index.NewFixtureIndex("stage33")
	if _, e := newIndexWorker(t, r, embedding, idx).RunOnce(jobContext); e != nil {
		t.Fatal(e)
	}
	b, e := rag.NewFixtureBoundary(r, s.OwnerID, rag.Registration{Target: idx.Target(), Embedding: embedding.Spec(), Database: "private_test", Collection: "private_code_stage33"})
	if e != nil {
		t.Fatal(e)
	}
	snap, e := b.PrepareFixture(jobContext, s.ProjectID, s.VersionID)
	if e != nil {
		t.Fatal(e)
	}
	return r, s, embedding, idx, b, snap, request, archive, sql
}
func stage33Save(t *testing.T, name string, data any) {
	t.Helper()
	writeJSONEvidence(t, evidenceOutputDir(t, "STAGE33_EVIDENCE_DIR"), name, data)
}
func TestStage33FixedQueriesAndLifecycle(t *testing.T) {
	// Retrieval inputs deliberately project only source/request fields. Gold is
	// decoded in a separate phase AFTER all channel executions below.
	raw, e := os.ReadFile("../../../../docs/optimization02/stage3.2-vector-queries.json")
	if e != nil {
		t.Fatal(e)
	}
	var corpus struct {
		Manifest p.Hash `json:"manifest_hash"`
		Sources  []struct {
			Path string
			Hash p.Hash `json:"sha256"`
		} `json:"source_files"`
		Queries []stage33Query `json:"queries"`
	}
	if e = json.Unmarshal(raw, &corpus); e != nil {
		t.Fatal(e)
	}
	inputs := map[string][]byte{}
	for _, f := range corpus.Sources {
		content, e := os.ReadFile(filepath.Join("../../..", filepath.FromSlash(f.Path)))
		if e != nil || p.HashBytes(content) != f.Hash {
			t.Fatal(f.Path, e)
		}
		inputs[f.Path] = content
	}
	var sidecar struct {
		Hints map[string]struct {
			Keywords []string       `json:"keywords"`
			Symbols  []d.SymbolHint `json:"symbols"`
		} `json:"hints"`
	}
	supplement, e := os.ReadFile("../../../../docs/optimization02/stage3.3-query-hints.json")
	if e != nil || json.Unmarshal(supplement, &sidecar) != nil {
		t.Fatal(e)
	}
	r, s, embedding, idx, b, snap, request, archive, sql := stage33Ready(t, inputs)
	if snap.Build().ManifestHash != corpus.Manifest {
		t.Fatal("frozen manifest changed")
	}
	keyword, _ := rag.NewKeywordRetriever(b, time.Second)
	symbol, _ := rag.NewSymbolRetriever(b, time.Second)
	stats := embedding.Stats()
	type observation struct {
		QueryID, Mode, Channel string
		Request                d.CodeSearchRequest
		Result                 rag.SourceResult
		SQLSelects             int
		Coverage               any
	}
	observations := []observation{}
	run := func(q stage33Query, mode string, req d.CodeSearchRequest) {
		for _, channel := range []string{"keyword", "symbol"} {
			before := len(sql())
			var result rag.SourceResult
			var e error
			if channel == "keyword" {
				result, e = keyword.Retrieve(jobContext, snap, req)
			} else {
				result, e = symbol.Retrieve(jobContext, snap, req)
			}
			queries := sql()[before:]
			selects := 0
			for _, s := range queries {
				if strings.HasPrefix(strings.ToUpper(s), "SELECT") {
					selects++
				}
			}
			if e != nil {
				t.Fatal(q.ID, mode, channel, e)
			}
			if !result.Skipped {
				for _, method := range []string{"ListFiles", "ListChunks"} {
					if result.Metrics.RepositoryReads[method] != 1 {
						t.Fatal("not batch", result.Metrics)
					}
				}
				if channel == "symbol" && (result.Metrics.RepositoryReads["ListSymbols"] != 1 || result.Metrics.RepositoryReads["ListOccurrences"] != 1) {
					t.Fatal(result.Metrics)
				}
			}
			for i, c := range result.Candidates {
				loc, source, e := r.ReadReadyChunkSource(jobContext, s, c.ChunkID)
				if e != nil || string(source) != string(c.Source) || loc != c.Location || c.Scope != s || c.ChannelRank != i+1 || c.Channel != channel {
					t.Fatal("authority/rank", c, e)
				}
				file, e := r.GetFile(jobContext, s, c.Location.FileID)
				if e != nil || loc.StartLine != bytes.Count(file.RawContent[:loc.StartByte], []byte("\n"))+1 || loc.EndLine != bytes.Count(file.RawContent[:loc.EndByte-1], []byte("\n"))+1 {
					t.Fatal("physical line", loc, e)
				}
			}
			observations = append(observations, observation{q.ID, mode, channel, req, result, selects, nil})
		}
	}
	for _, q := range corpus.Queries {
		run(q, "raw", q.request())
	}
	for _, q := range corpus.Queries {
		if h, ok := sidecar.Hints[q.ID]; ok {
			req := q.request()
			req.Keywords = h.Keywords
			req.Symbols = h.Symbols
			run(q, "explicit_hints", req)
		}
	}
	if len(corpus.Queries) != 14 || embedding.Stats() != stats {
		t.Fatal("queries or unexpected embedding", embedding.Stats(), stats)
	}
	// Only now load reference spans, for observation rather than query selection.
	var reference struct {
		Evidence []struct {
			ID, Path string
			Start    uint64 `json:"start_byte"`
			End      uint64 `json:"end_byte"`
		} `json:"evidence"`
		Queries []struct {
			ID     string     `json:"query_id"`
			Groups [][]string `json:"acceptable_evidence_groups"`
		} `json:"queries"`
	}
	if e = json.Unmarshal(raw, &reference); e != nil {
		t.Fatal(e)
	}
	rows := []any{}
	counts := map[string]map[string]int{}
	for _, o := range observations {
		groups := [][]string{}
		for _, q := range reference.Queries {
			if q.ID == o.QueryID {
				groups = q.Groups
			}
		}
		wanted := map[string]bool{}
		for _, g := range groups {
			for _, id := range g {
				wanted[id] = true
			}
		}
		coverage := []any{}
		for _, g := range reference.Evidence {
			if !wanted[g.ID] {
				continue
			}
			spans := []p.ByteSpan{}
			single := false
			for _, c := range o.Result.Candidates {
				if c.Location.Path == g.Path && c.Location.StartByte < g.End && g.Start < c.Location.EndByte {
					spans = append(spans, c.Location.ByteSpan)
					single = single || c.Location.StartByte <= g.Start && c.Location.EndByte >= g.End
				}
			}
			sort.Slice(spans, func(i, j int) bool { return spans[i].StartByte < spans[j].StartByte })
			cursor := g.Start
			covered := uint64(0)
			for _, sp := range spans {
				a, z := max(g.Start, sp.StartByte), min(g.End, sp.EndByte)
				a = max(a, cursor)
				if z > a {
					covered += z - a
					cursor = z
				}
			}
			coverage = append(coverage, map[string]any{"reference": g.ID, "any_overlap": len(spans) > 0, "single_chunk_full": single, "union_full": covered == g.End-g.Start, "covered_bytes": covered, "reference_bytes": g.End - g.Start, "necessary_roles_sufficient": "NOT_EVALUATED"})
		}
		hits := []any{}
		for _, c := range o.Result.Candidates {
			hits = append(hits, map[string]any{"chunk_id": c.ChunkID, "scope": c.Scope, "location": c.Location, "rank": c.ChannelRank, "keyword_score": c.KeywordScore, "symbol_grade": c.SymbolGrade, "matches": c.Matches, "source_bytes": len(c.Source), "source_hash": p.HashBytes(c.Source), "authority_verified": true})
		}
		state := string(o.Result.Status)
		if o.Result.Skipped {
			state = "skipped"
		}
		key := o.Mode + "/" + o.Channel
		if counts[key] == nil {
			counts[key] = map[string]int{}
		}
		counts[key][state]++
		rows = append(rows, map[string]any{"query_id": o.QueryID, "mode": o.Mode, "channel": o.Channel, "request": o.Request, "actual_terms": o.Result.Terms, "actual_hints": o.Result.Hints, "state": state, "metrics": o.Result.Metrics, "sql_selects_observed": o.SQLSelects, "hits": hits, "reference_observations": coverage})
	}
	stage33Save(t, "fixed-query-results.json", map[string]any{"kind": "offline_keyword_symbol_functional_observations_not_mixed_retrieval_benchmark", "manifest_hash": corpus.Manifest, "raw_query_count": 14, "counts": counts, "observations": rows, "original_corpus_hash": p.HashBytes(raw), "no_embedding_calls": embedding.Stats() == stats})
	// Targeted source assertions independent of the fixed-query reference labels.
	req := corpus.Queries[0].request()
	req.Symbols = []d.SymbolHint{{ShortName: "CreateSession"}}
	short, e := symbol.Retrieve(jobContext, snap, req)
	if e != nil {
		t.Fatal(e)
	}
	receivers := map[uint64]bool{}
	for _, c := range short.Candidates {
		for _, m := range c.Matches {
			receivers[m.SymbolID] = true
		}
	}
	if len(receivers) != 2 {
		t.Fatal("short-name ambiguity lost", short)
	}
	for _, receiver := range []string{"*SessionManager", "*Service"} {
		req.Symbols = []d.SymbolHint{{ShortName: "CreateSession", Receiver: receiver}}
		out, e := symbol.Retrieve(jobContext, snap, req)
		if e != nil || len(out.Candidates) == 0 {
			t.Fatal(receiver, out, e)
		}
		for _, c := range out.Candidates {
			for _, m := range c.Matches {
				sym, e := r.GetSymbol(jobContext, s, m.SymbolID)
				if e != nil || sym.Receiver != receiver {
					t.Fatal("receiver mismatch", sym, e)
				}
			}
		}
	}
	symbols, e := r.ListSymbols(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	for _, target := range symbols {
		if target.ShortName != "saveAnswer" || target.Receiver != "*InterviewEngine" {
			continue
		}
		req.Symbols = []d.SymbolHint{{QualifiedName: target.QualifiedName}}
		req.RequiredEvidence = []d.EvidenceRole{d.Definition, d.Call}
		out, e := symbol.Retrieve(jobContext, snap, req)
		if e != nil || len(out.Candidates) == 0 {
			t.Fatal(out, e)
		}
		definition, relation := false, false
		for _, c := range out.Candidates {
			for _, m := range c.Matches {
				if m.SymbolID != target.SymbolID {
					t.Fatal("wrong qualified match")
				}
				definition = definition || m.Kind == "definition_overlap"
				if m.Occurrence != nil {
					relation = true
					if m.Occurrence.TargetSymbolID == nil || *m.Occurrence.TargetSymbolID != target.SymbolID {
						t.Fatal(m)
					}
				}
			}
		}
		if !definition || !relation {
			t.Fatal("missing definition/direct occurrence", out)
		}
	}
	req = corpus.Queries[0].request()
	req.Keywords = []string{"saveAnswer"}
	initial, e := keyword.Retrieve(jobContext, snap, req)
	if e != nil {
		t.Fatal(e)
	}
	again, e := keyword.Retrieve(jobContext, snap, req)
	if e != nil || !reflect.DeepEqual(initial.Candidates, again.Candidates) {
		t.Fatal("unstable ranking", e)
	}
	topRequest := req
	topRequest.Keywords = []string{"context"}
	all, e := keyword.Retrieve(jobContext, snap, topRequest)
	if e != nil || len(all.Candidates) < 2 {
		t.Fatal("expected multiple exact lexical locations", all, e)
	}
	topRequest.Budget.KeywordHits = 1
	top, e := keyword.Retrieve(jobContext, snap, topRequest)
	if e != nil || len(top.Candidates) != 1 || !reflect.DeepEqual(top.Candidates[0], all.Candidates[0]) {
		t.Fatal("TopK prefix", top, e)
	}
	req.Budget.KeywordHits = 0
	disabled, e := keyword.Retrieve(jobContext, snap, req)
	if e != nil || !disabled.Skipped || disabled.Metrics.RepositoryReads["ListFiles"] != 0 {
		t.Fatal(disabled, e)
	}
	req.Budget.SymbolHits = 0
	disabled, e = symbol.Retrieve(jobContext, snap, req)
	if e != nil || !disabled.Skipped || disabled.Metrics.RepositoryReads["ListSymbols"] != 0 {
		t.Fatal(disabled, e)
	}
	for _, bad := range []p.Scope{{OwnerID: s.OwnerID + 1, ProjectID: s.ProjectID, VersionID: s.VersionID}, {OwnerID: s.OwnerID, ProjectID: s.ProjectID + 1, VersionID: s.VersionID}, {OwnerID: s.OwnerID, ProjectID: s.ProjectID, VersionID: s.VersionID + 999}} {
		if _, e = b.PrepareFixture(jobContext, bad.ProjectID, bad.VersionID); bad.OwnerID == s.OwnerID && !errors.Is(e, d.ErrAuthorization) {
			t.Fatal(bad, e)
		}
		if bad.OwnerID != s.OwnerID {
			other, e := rag.NewFixtureBoundary(r, bad.OwnerID, rag.Registration{Target: idx.Target(), Embedding: embedding.Spec(), Database: "private_test", Collection: "private_code_stage33"})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = other.PrepareFixture(jobContext, s.ProjectID, s.VersionID); !errors.Is(e, d.ErrAuthorization) {
				t.Fatal(e)
			}
		}
	}
	key := "stage33-v2"
	request.ProjectID = s.ProjectID
	request.Name = ""
	request.RequestKey = &key
	s2 := submitNext(t, r, request, archive)
	runParseWorker(t, r)
	if _, e = newIndexWorker(t, r, embedding, idx).RunOnce(jobContext); e != nil {
		t.Fatal(e)
	}
	req = corpus.Queries[0].request()
	req.Keywords = []string{"saveAnswer"}
	fixed, e := keyword.Retrieve(jobContext, snap, req)
	if e != nil || !reflect.DeepEqual(initial.Candidates, fixed.Candidates) {
		t.Fatal("fixed V1 changed", s2, e)
	}
	symbolRequest := corpus.Queries[0].request()
	symbolRequest.Symbols = []d.SymbolHint{{ShortName: "CreateSession"}}
	fixedSymbol, e := symbol.Retrieve(jobContext, snap, symbolRequest)
	if e != nil || !reflect.DeepEqual(short.Candidates, fixedSymbol.Candidates) {
		t.Fatal("fixed symbol V1 changed", e)
	}
	if e = r.DeleteProject(jobContext, s.OwnerID, s.ProjectID); e != nil {
		t.Fatal(e)
	}
	for _, retrieve := range []func(context.Context, rag.Snapshot, d.CodeSearchRequest) (rag.SourceResult, error){keyword.Retrieve, symbol.Retrieve} {
		out, e := retrieve(jobContext, snap, req)
		if !errors.Is(e, d.ErrAuthorization) || len(out.Candidates) != 0 {
			t.Fatal(out, e)
		}
	}
	t.Logf("fixed queries=14 raw channel calls=28 optional hint queries=%d; results=%v; batch reads verified; no embedding calls", len(sidecar.Hints), counts)
}
func TestStage33LongSymbolsFallbackAndCorruption(t *testing.T) {
	inputs := map[string][]byte{"a.go": []byte("package p\nfunc Long(){\n" + strings.Repeat("println(\"中文😀\")\n", 400) + "}\nfunc Target(){}\nfunc Caller(){ Target() }\n"), "b.py": []byte("def python_only():\n    return '保存答案'\n")}
	r, s, _, _, b, snap, _, _, _ := stage33Ready(t, inputs)
	symbol, _ := rag.NewSymbolRetriever(b, time.Second)
	keyword, _ := rag.NewKeywordRetriever(b, time.Second)
	q := d.CodeSearchRequest{QueryID: "long", Purpose: d.Question, Objective: "inspect definitions", SemanticQuery: "Long", Symbols: []d.SymbolHint{{ShortName: "Long"}}, Budget: d.DefaultSearchBudget()}
	out, e := symbol.Retrieve(jobContext, snap, q)
	if e != nil || len(out.Candidates) != 2 {
		t.Fatal("long symbol chunk cap", out, e)
	}
	q.Symbols = []d.SymbolHint{{ShortName: "python_only"}}
	out, e = symbol.Retrieve(jobContext, snap, q)
	if e != nil || out.Status != d.NoMatch {
		t.Fatal("Python invented structure", out, e)
	}
	q.Keywords = []string{"python_only"}
	out, e = keyword.Retrieve(jobContext, snap, q)
	if e != nil || out.Status != d.Found {
		t.Fatal(out, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, e = keyword.Retrieve(ctx, snap, q); !errors.Is(e, context.Canceled) || len(out.Candidates) != 0 {
		t.Fatal(out, e)
	}
	repo.Stage31CorruptForTest(t, r, s, "not_ready")
	if out, e = symbol.Retrieve(jobContext, snap, q); !errors.Is(e, d.ErrAuthorization) || len(out.Candidates) != 0 {
		t.Fatal(out, e)
	}
	for _, mode := range []string{"file_hash", "chunk_id", "symbol_file", "occurrence_target"} {
		t.Run(mode, func(t *testing.T) {
			r, s, _, _, b, snap, _, _, _ := stage33Ready(t, map[string][]byte{"a.go": []byte("package p\nfunc Target(){}\nfunc Caller(){Target()}\n")})
			repo.Stage33CorruptForTest(t, r, s, mode)
			retriever, _ := rag.NewSymbolRetriever(b, time.Second)
			q.Symbols = []d.SymbolHint{{ShortName: "Target"}}
			out, e := retriever.Retrieve(jobContext, snap, q)
			if !errors.Is(e, d.ErrIntegrity) || len(out.Candidates) != 0 || out.Status != "" {
				t.Fatal(out, e)
			}
		})
	}
}
