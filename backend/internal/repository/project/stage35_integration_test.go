package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

func stage35Hybrid(t *testing.T, embedding *index.FixtureEmbedding, idx *index.FixtureIndex, b *rag.Boundary, snap rag.Snapshot) (*rag.HybridRetriever, *stage32Backend) {
	t.Helper()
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
	v, _ := rag.NewVectorRetriever(binding, adapter, time.Second)
	k, _ := rag.NewKeywordRetriever(b, time.Second)
	s, _ := rag.NewSymbolRetriever(b, time.Second)
	h, e := rag.NewHybridRetriever(v, k, s, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	return h, backend
}

func verifyStage35Authority(t *testing.T, r *repo.MySQL, scope p.Scope, out rag.EvidenceResult) {
	t.Helper()
	for _, ev := range out.Evidence {
		loc := ev.Location
		file, e := r.GetFile(jobContext, scope, loc.FileID)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := loc.ByteSpan.Slice(file.RawContent)
		if e != nil || loc.StartByte == loc.EndByte || loc.VersionID != scope.VersionID || file.Path != loc.Path ||
			loc.FileHash != p.HashBytes(file.RawContent) || loc.ContentHash != p.HashBytes(raw) || string(raw) != ev.Source ||
			loc.StartLine != bytes.Count(file.RawContent[:loc.StartByte], []byte("\n"))+1 ||
			loc.EndLine != bytes.Count(file.RawContent[:loc.EndByte-1], []byte("\n"))+1 {
			t.Fatalf("authority mismatch: %+v (%v)", loc, e)
		}
		identity, _ := json.Marshal(struct {
			Protocol string
			Scope    p.Scope
			Locator  p.Locator
		}{"code-evidence-v1", scope, loc.Locator})
		if ev.EvidenceID != string(p.HashBytes(identity)) {
			t.Fatal("evidence identity", ev.EvidenceID)
		}
		if ev.ChunkID != "" {
			oldLoc, oldRaw, e := r.ReadReadyChunkSource(jobContext, scope, ev.ChunkID)
			if e != nil || oldLoc != loc || !bytes.Equal(oldRaw, raw) {
				t.Fatal("actual chunk", e)
			}
		}
		for _, a := range ev.Roles {
			if a.Span.StartByte < loc.StartByte || a.Span.EndByte > loc.EndByte || a.Span.StartByte >= a.Span.EndByte {
				t.Fatal("role outside evidence", a, loc)
			}
		}
	}
}

type stage35Reference struct {
	ID, Path string
	Start    uint64 `json:"start_byte"`
	End      uint64 `json:"end_byte"`
}

type stage35Coverage struct {
	AnyOverlap, SingleFull, UnionFull bool
	CoveredBytes                      uint64
}

func stage35CoverageAt(ref stage35Reference, locations []p.SourceLocation) stage35Coverage {
	c := stage35Coverage{}
	sort.Slice(locations, func(i, j int) bool { return locations[i].StartByte < locations[j].StartByte })
	cursor := ref.Start
	for _, loc := range locations {
		if loc.Path != ref.Path || loc.StartByte >= ref.End || ref.Start >= loc.EndByte {
			continue
		}
		c.AnyOverlap = true
		c.SingleFull = c.SingleFull || loc.StartByte <= ref.Start && loc.EndByte >= ref.End
		a, z := max(ref.Start, loc.StartByte, cursor), min(ref.End, loc.EndByte)
		if z > a {
			c.CoveredBytes += z - a
			cursor = z
		}
	}
	c.UnionFull = c.CoveredBytes == ref.End-ref.Start
	return c
}

func TestStage35FixedEvidenceLifecycle(t *testing.T) {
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
	h, backend := stage35Hybrid(t, embedding, idx, b, snap)
	type observation struct {
		QueryID, Mode                      string
		Request                            d.CodeSearchRequest
		Result                             rag.EvidenceResult
		SQLSelects, SeedBytes              int
		AuthorityVerified, HybridUnchanged bool
		References                         []map[string]any
	}
	var observations []observation
	run := func(q stage33Query, mode string, req d.CodeSearchRequest) {
		before, calls := len(sql()), backend.calls
		out, e := h.RetrieveEvidence(jobContext, snap, req, rag.EvidenceOptions{Trace: true})
		if e != nil {
			t.Fatal(q.ID, mode, e)
		}
		selects := 0
		for _, query := range sql()[before:] {
			if strings.HasPrefix(strings.ToUpper(query), "SELECT") {
				selects++
			}
		}
		if out.Status != d.Found && out.Status != d.Partial || out.Snapshot != snap.Build() || out.Claim != req.Claim ||
			out.QueryID != req.QueryID || out.Purpose != req.Purpose || out.Metrics.Final > req.Budget.Final ||
			out.Metrics.SourceBytes > req.Budget.SourceBytes || out.Tokens.State != d.TokensUnknown ||
			out.HybridMetrics.EmbeddingCalls != 1 || out.HybridMetrics.SearchCalls != 1 || backend.calls-calls != 1 {
			t.Fatal(q.ID, out.Status, out.Metrics, out.Tokens)
		}
		if n := out.Metrics.Structure.RepositoryReads; n["ListFiles"] != 1 || n["ListChunks"] != 1 || n["ListSymbols"] != 1 || n["ListOccurrences"] != 1 {
			t.Fatal("not one structure batch", n)
		}
		verifyStage35Authority(t, r, scope, out)
		seedBytes, finalBytes := 0, 0
		for _, c := range out.Trace.HybridCandidates {
			if c.SeedRank != 0 {
				seedBytes += len(c.Source)
			}
		}
		for _, c := range out.Evidence {
			finalBytes += len(c.Source)
		}
		if finalBytes != out.Metrics.SourceBytes {
			t.Fatal("byte budget accounting")
		}
		observations = append(observations, observation{QueryID: q.ID, Mode: mode, Request: req, Result: out, SQLSelects: selects, SeedBytes: seedBytes, AuthorityVerified: true})
	}
	for _, q := range corpus.Queries {
		run(q, "raw", q.request())
	}
	for _, q := range corpus.Queries {
		if hint, exists := sidecar.Hints[q.ID]; exists {
			req := q.request()
			req.Keywords, req.Symbols = hint.Keywords, hint.Symbols
			run(q, "explicit_hints", req)
		}
	}
	if len(observations) != 19 || backend.calls != 19 {
		t.Fatal(len(observations), backend.calls)
	}

	// Gold and previous results are decoded only after executing all requests.
	baselineFile := "../../../../Optimization02-Stage3.4-evidence/fixed-hybrid-results.json"
	// Stage3.4's own lifecycle regression can regenerate its output in this
	// isolated copy, so the immutable baseline is supplied separately.
	if path := os.Getenv("STAGE35_BASELINE"); path != "" {
		baselineFile = path
	}
	baselineRaw, e := os.ReadFile(baselineFile)
	if e != nil {
		t.Fatal(e)
	}
	var baseline struct {
		Observations []struct {
			QueryID, Mode string
			Result        rag.HybridResult
		}
	}
	if e = json.Unmarshal(baselineRaw, &baseline); e != nil {
		t.Fatal(e)
	}
	var gold struct {
		Evidence []stage35Reference
		Queries  []struct {
			ID     string     `json:"query_id"`
			Groups [][]string `json:"acceptable_evidence_groups"`
		}
	}
	if e = json.Unmarshal(raw, &gold); e != nil {
		t.Fatal(e)
	}
	if len(baseline.Observations) != 19 || len(gold.Evidence) != 13 {
		t.Fatal("historical inputs")
	}
	for i := range observations {
		o, old := &observations[i], baseline.Observations[i]
		if o.QueryID != old.QueryID || o.Mode != old.Mode || !sameStage35Hybrid(o.Result.Trace.HybridCandidates, old.Result.Candidates, o.Result.Snapshot, old.Result.Build) {
			t.Fatalf("Hybrid candidate or rank changed for %s/%s", o.QueryID, o.Mode)
		}
		for j, lane := range o.Result.Lanes {
			past := old.Result.Lanes[j]
			if lane.Name != past.Name || lane.State != past.State || !reflect.DeepEqual(lane.Terms, past.Terms) || !reflect.DeepEqual(lane.Hints, past.Hints) {
				t.Fatal("lane analysis changed", o.QueryID, o.Mode, j)
			}
		}
		o.HybridUnchanged = true
		var seeds, final []p.SourceLocation
		for _, seed := range old.Result.Seeds() {
			seeds = append(seeds, seed.Location)
		}
		for _, ev := range o.Result.Evidence {
			final = append(final, ev.Location)
		}
		wanted := map[string]bool{}
		for _, q := range gold.Queries {
			if q.ID == o.QueryID {
				for _, group := range q.Groups {
					for _, id := range group {
						wanted[id] = true
					}
				}
			}
		}
		for _, ref := range gold.Evidence {
			if wanted[ref.ID] {
				o.References = append(o.References, map[string]any{"reference": ref, "stage34Seeds": stage35CoverageAt(ref, seeds),
					"stage35Final": stage35CoverageAt(ref, final), "semanticSufficiency": "NOT_EVALUATED"})
			}
		}
	}
	path := os.Getenv("STAGE35_FIXED_OUT")
	if path == "" {
		path = filepath.Join(t.TempDir(), "fixed-evidence-results.json")
	}
	result, e := json.MarshalIndent(map[string]any{"manifest_hash": corpus.Manifest, "corpus_hash": p.HashBytes(raw), "sidecar_hash": p.HashBytes(side),
		"archive_hash": p.HashBytes(archive), "baseline_hash": p.HashBytes(baselineRaw), "query_count": len(observations),
		"kind": "offline_engineering_comparison", "observations": observations}, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, result, 0600); e != nil {
		t.Fatal(e)
	}
}

func sameStage35Hybrid(current, previous []d.HybridCandidate, currentBuild, previousBuild p.IndexBuild) bool {
	if len(current) != len(previous) {
		return false
	}
	savedBuildID := previousBuild.BuildID
	previousBuild.BuildID = currentBuild.BuildID
	if currentBuild != previousBuild {
		return false
	}
	for i, a := range current {
		b := previous[i]
		if a.BuildID != currentBuild.BuildID || b.BuildID != savedBuildID || (a.Vector == nil) != (b.Vector == nil) {
			return false
		}
		if a.Vector != nil {
			if a.Vector.VectorID != p.VectorIdentity(a.BuildID, a.ChunkID) || b.Vector.VectorID != p.VectorIdentity(b.BuildID, b.ChunkID) {
				return false
			}
			normalized := *b.Vector
			normalized.VectorID = a.Vector.VectorID
			b.Vector = &normalized
		}
		b.BuildID = a.BuildID
		if !reflect.DeepEqual(a, b) {
			return false
		}
	}
	return true
}

func TestStage35BoundRelationshipsOnReadySource(t *testing.T) {
	goSource := "package sample\nfunc Leaf() int { return 1 }\nfunc Target() int { return Leaf() }\n" +
		"func Caller() int { return Target() }\nfunc Far() int { return Caller() }\n"
	inputs := map[string][]byte{"go.mod": []byte("module sample\n\ngo 1.24\n"), "logic.go": []byte(goSource),
		"text.py": []byte("def pretend():\n    return Target()\n")}
	r, scope, embedding, idx, b, snap, request, archive, _ := stage33Ready(t, inputs)
	h, _ := stage35Hybrid(t, embedding, idx, b, snap)
	q := d.CodeSearchRequest{QueryID: "reverse", Purpose: d.Verification, Claim: "Caller never calls Target.",
		RequiredEvidence: []d.EvidenceRole{d.Call}, Symbols: []d.SymbolHint{{ShortName: "Target"}}, Budget: d.DefaultSearchBudget()}
	q.Budget.VectorHits, q.Budget.KeywordHits = 0, 0
	out, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
	if e != nil {
		t.Fatal(e)
	}
	verifyStage35Authority(t, r, scope, out)
	if out.Claim != q.Claim || out.Status != d.Found || !slices.Contains(out.Coverage.FoundRoles, d.Call) {
		t.Fatal(out.Status, out.Coverage)
	}
	occ, e := r.ListOccurrences(jobContext, scope)
	if e != nil {
		t.Fatal(e)
	}
	exact := false
	for _, o := range occ {
		exact = exact || o.TargetText == "Target" && o.Resolution == p.Exact
	}
	if !exact {
		t.Fatal("fixture failed to resolve Target")
	}
	for _, ev := range out.Evidence {
		if strings.HasSuffix(ev.Location.Path, ".py") && (len(ev.Relations) > 0 || len(ev.Roles) > 0) {
			t.Fatal("invented Python structure")
		}
	}
	q.Budget.Expanded = 0
	noExpand, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
	if e != nil || noExpand.Metrics.Expanded != 0 || noExpand.Metrics.ParentReads != 0 || len(noExpand.Trace.Candidates) != noExpand.Metrics.Seeds {
		t.Fatal(e, noExpand.Metrics)
	}
	key := "stage35-v2"
	request.RequestKey = &key
	request.ProjectID = scope.ProjectID
	request.Name = ""
	submitNext(t, r, request, archive)
	runParseWorker(t, r)
	if _, e = newIndexWorker(t, r, embedding, idx).RunOnce(jobContext); e != nil {
		t.Fatal(e)
	}
	pinned, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{})
	if e != nil || pinned.Snapshot != snap.Build() {
		t.Fatal("lost pinned version", e)
	}
	if e = r.DeleteProject(jobContext, scope.OwnerID, scope.ProjectID); e != nil {
		t.Fatal(e)
	}
	deleted, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
	if !errors.Is(e, d.ErrAuthorization) || len(deleted.Evidence) != 0 || deleted.Trace != nil {
		t.Fatal("deleted evidence", e)
	}
}
