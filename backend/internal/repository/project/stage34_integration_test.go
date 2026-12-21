package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestStage34FixedHybridLifecycle(t *testing.T) {
	// Project inputs only; decode reference labels after all nineteen retrievals.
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
			Keywords []string
			Symbols  []d.SymbolHint
		} `json:"hints"`
	}
	side, e := os.ReadFile("../../../../docs/optimization02/stage3.3-query-hints.json")
	if e != nil || json.Unmarshal(side, &sidecar) != nil {
		t.Fatal(e)
	}
	r, scope, embedding, idx, b, snap, _, archive, sql := stage33Ready(t, inputs)
	if snap.Build().ManifestHash != corpus.Manifest {
		t.Fatal("manifest")
	}
	sdk, e := rag.NewFixtureSearchSDK(snap, idx)
	if e != nil {
		t.Fatal(e)
	}
	adapter, e := rag.NewFixtureAdapter(b, rag.BoundClient{Database: "private_test", Client: sdk}, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	backend := &stage32Backend{embedding: embedding}
	binding, e := rag.NewEmbeddingBinding(embedding.Spec(), 4096, 0, "", nil, backend)
	if e != nil {
		t.Fatal(e)
	}
	vector, _ := rag.NewVectorRetriever(binding, adapter, time.Second)
	keyword, _ := rag.NewKeywordRetriever(b, time.Second)
	symbol, _ := rag.NewSymbolRetriever(b, time.Second)
	hybrid, e := rag.NewHybridRetriever(vector, keyword, symbol, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	type observation struct {
		QueryID, Mode         string
		Request               d.CodeSearchRequest
		Result                rag.HybridResult
		SQLSelects            int
		AuthorityVerified     bool
		ReferenceObservations []any
	}
	observations := []observation{}
	run := func(q stage33Query, mode string, req d.CodeSearchRequest) {
		before := len(sql())
		calls := backend.calls
		out, e := hybrid.Retrieve(jobContext, snap, req)
		if e != nil {
			t.Fatal(q.ID, mode, e)
		}
		selects := 0
		for _, query := range sql()[before:] {
			if strings.HasPrefix(strings.ToUpper(query), "SELECT") {
				selects++
			}
		}
		if out.Status != d.Found || len(out.Seeds()) > req.Budget.Seeds || out.Metrics.EmbeddingCalls != 1 || out.Metrics.SearchCalls != 1 || backend.calls-calls != 1 {
			t.Fatal(q.ID, out.Metrics)
		}
		if out.Build != snap.Build() {
			t.Fatal("build")
		}
		for _, c := range out.Candidates {
			loc, source, e := r.ReadReadyChunkSource(jobContext, scope, c.ChunkID)
			if e != nil || loc != c.Location || !bytes.Equal(source, c.Source) || c.Scope != scope || c.BuildID != snap.Build().BuildID || c.ManifestHash != corpus.Manifest {
				t.Fatal("authority", c.ChunkID, e)
			}
			file, e := r.GetFile(jobContext, scope, loc.FileID)
			if e != nil || loc.StartLine != bytes.Count(file.RawContent[:loc.StartByte], []byte("\n"))+1 || loc.EndLine != bytes.Count(file.RawContent[:loc.EndByte-1], []byte("\n"))+1 {
				t.Fatal("line", e)
			}
		}
		observations = append(observations, observation{q.ID, mode, req, out, selects, true, nil})
	}
	for _, q := range corpus.Queries {
		run(q, "raw", q.request())
	}
	for _, q := range corpus.Queries {
		if hint, ok := sidecar.Hints[q.ID]; ok {
			req := q.request()
			req.Keywords = hint.Keywords
			req.Symbols = hint.Symbols
			run(q, "explicit_hints", req)
		}
	}
	if len(observations) != 19 || backend.calls != 19 {
		t.Fatal(len(observations), backend.calls)
	}
	// Old lane output is observed only after retrieval; no tuning against old ranks.
	baselineRaw, e := os.ReadFile("../../../../Optimization02-Stage3.3-fix-evidence/fixed-query-results.json")
	if e != nil {
		t.Fatal(e)
	}
	var baseline struct {
		Observations []struct {
			ID                   string `json:"query_id"`
			Mode, Channel, State string
			Terms                []rag.KeywordTerm `json:"actual_terms"`
			Hints                []d.SymbolHint    `json:"actual_hints"`
			Hits                 []map[string]any
		}
	}
	if e = json.Unmarshal(baselineRaw, &baseline); e != nil {
		t.Fatal(e)
	}
	comparisons := 0
	for _, o := range observations {
		for lane := 1; lane < 3; lane++ {
			report := o.Result.Lanes[lane]
			hits := []map[string]any{}
			for _, c := range o.Result.Candidates {
				rank, grade := 0, 0
				var score *float64
				var matches []d.SourceMatch
				if lane == 1 && c.Keyword != nil {
					rank = c.Keyword.Rank
					v := c.Keyword.Score
					score = &v
					matches = c.Keyword.Matches
				}
				if lane == 2 && c.Symbol != nil {
					rank = c.Symbol.Rank
					grade = c.Symbol.Grade
					matches = c.Symbol.Matches
				}
				if rank == 0 {
					continue
				}
				hits = append(hits, map[string]any{"chunk_id": c.ChunkID, "scope": c.Scope, "location": c.Location, "rank": rank, "keyword_score": score, "symbol_grade": grade, "matches": matches, "source_bytes": len(c.Source), "source_hash": p.HashBytes(c.Source), "authority_verified": true})
			}
			sort.Slice(hits, func(i, j int) bool { return hits[i]["rank"].(int) < hits[j]["rank"].(int) })
			found := false
			for _, old := range baseline.Observations {
				if old.ID != o.QueryID || old.Mode != o.Mode || old.Channel != report.Name {
					continue
				}
				found = true
				comparisons++
				if old.State != report.State {
					t.Fatal("state regression", o.QueryID, report.Name, old.State, report.State)
				}
				a, _ := json.Marshal(hits)
				var normalized []map[string]any
				_ = json.Unmarshal(a, &normalized)
				if !reflect.DeepEqual(normalized, old.Hits) {
					t.Fatal("lane regression", o.QueryID, report.Name, string(a))
				}
				if len(old.Terms) > 0 && !reflect.DeepEqual(old.Terms, report.Terms) || len(old.Hints) > 0 && !reflect.DeepEqual(old.Hints, report.Hints) {
					t.Fatal("analysis regression", o.QueryID, report.Name)
				}
			}
			if !found {
				t.Fatal("baseline missing")
			}
		}
	}
	if comparisons != 38 {
		t.Fatal(comparisons)
	}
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
	for n := range observations {
		o := &observations[n]
		wanted := map[string]bool{}
		for _, q := range reference.Queries {
			if q.ID == o.QueryID {
				for _, group := range q.Groups {
					for _, id := range group {
						wanted[id] = true
					}
				}
			}
		}
		for _, ref := range reference.Evidence {
			if !wanted[ref.ID] {
				continue
			}
			spans := []p.ByteSpan{}
			single := false
			for _, c := range o.Result.Seeds() {
				if c.Location.Path == ref.Path && c.Location.StartByte < ref.End && ref.Start < c.Location.EndByte {
					spans = append(spans, c.Location.ByteSpan)
					single = single || c.Location.StartByte <= ref.Start && c.Location.EndByte >= ref.End
				}
			}
			sort.Slice(spans, func(i, j int) bool { return spans[i].StartByte < spans[j].StartByte })
			cursor := ref.Start
			covered := uint64(0)
			for _, sp := range spans {
				a, z := max(ref.Start, sp.StartByte, cursor), min(ref.End, sp.EndByte)
				if z > a {
					covered += z - a
					cursor = z
				}
			}
			o.ReferenceObservations = append(o.ReferenceObservations, map[string]any{"reference": ref.ID, "any_overlap": len(spans) > 0, "single_chunk_full": single, "union_full": covered == ref.End-ref.Start, "covered_bytes": covered, "reference_bytes": ref.End - ref.Start, "necessary_roles_sufficient": "NOT_EVALUATED"})
		}
	}
	evidence := map[string]any{"kind": "fixture_hybrid_engineering_observations_not_semantic_quality", "manifest_hash": corpus.Manifest, "corpus_hash": p.HashBytes(raw), "sidecar_hash": p.HashBytes(side), "archive_hash": p.HashBytes(archive), "query_count": 19, "lane_baseline_comparisons": comparisons, "baseline_hash": p.HashBytes(baselineRaw), "rrf_k": rag.RRFK, "weights": []int{1, 1, 1}, "observations": observations}
	result, e := json.MarshalIndent(evidence, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(evidenceOutputDir(t, "STAGE34_EVIDENCE_DIR"), "fixed-hybrid-results.json"), result, 0600); e != nil {
		t.Fatal(e)
	}
}
