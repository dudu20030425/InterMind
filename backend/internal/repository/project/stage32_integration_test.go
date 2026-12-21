package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type stage32Backend struct {
	embedding *index.FixtureEmbedding
	calls     int
	last      []float32
}

func (b *stage32Backend) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	b.calls++
	out, e := b.embedding.EmbedTexts(ctx, texts)
	if e == nil {
		b.last = make([]float32, len(out[0]))
		for i, x := range out[0] {
			b.last[i] = float32(x)
		}
	}
	return out, e
}

type vectorCorpus struct {
	SnapshotID string `json:"snapshot_id"`
	Manifest   p.Hash `json:"manifest_hash"`
	Sources    []struct {
		Path string `json:"path"`
		SHA  p.Hash `json:"sha256"`
	} `json:"source_files"`
	Evidence []struct {
		ID, Path    string
		FileHash    p.Hash `json:"file_hash"`
		Start, End  uint64
		ContentHash p.Hash `json:"content_hash"`
		StartByte   uint64 `json:"start_byte"`
		EndByte     uint64 `json:"end_byte"`
	} `json:"evidence"`
	Queries []struct {
		ID               string    `json:"query_id"`
		Purpose          d.Purpose `json:"purpose"`
		Query            string    `json:"semantic_query"`
		Objective, Claim string
		Required         []d.EvidenceRole `json:"required_evidence"`
		Groups           [][]string       `json:"acceptable_evidence_groups"`
		Manifest         p.Hash           `json:"manifest_hash"`
	} `json:"queries"`
}

func stage32Corpus(t *testing.T) (vectorCorpus, map[string][]byte) {
	t.Helper()
	raw, e := os.ReadFile("../../../../docs/optimization02/stage3.2-vector-queries.json")
	if e != nil {
		t.Fatal(e)
	}
	var corpus vectorCorpus
	if e = json.Unmarshal(raw, &corpus); e != nil {
		t.Fatal(e)
	}
	files := map[string][]byte{}
	for _, s := range corpus.Sources {
		raw, e := os.ReadFile(filepath.Join("../../..", filepath.FromSlash(s.Path)))
		if e != nil || p.HashBytes(raw) != s.SHA {
			t.Fatal("frozen source changed", s.Path, e)
		}
		files[s.Path] = raw
	}
	for _, g := range corpus.Evidence {
		raw := files[g.Path]
		if p.HashBytes(raw) != g.FileHash || g.StartByte >= g.EndByte || g.EndByte > uint64(len(raw)) || p.HashBytes(raw[g.StartByte:g.EndByte]) != g.ContentHash {
			t.Fatal("invalid gold locator", g.ID)
		}
	}
	ids := map[string]bool{}
	for _, g := range corpus.Evidence {
		ids[g.ID] = true
	}
	for _, q := range corpus.Queries {
		r := d.CodeSearchRequest{QueryID: q.ID, Purpose: q.Purpose, SemanticQuery: q.Query, Objective: q.Objective, Claim: q.Claim, RequiredEvidence: q.Required, Budget: d.DefaultSearchBudget()}
		if r.Validate() != nil || q.Manifest != corpus.Manifest {
			t.Fatal("query contract", q.ID)
		}
		for _, group := range q.Groups {
			for _, id := range group {
				if !ids[id] {
					t.Fatal("unknown gold", id)
				}
			}
		}
	}
	if len(corpus.Queries) != 14 {
		t.Fatal("fixed query count")
	}
	return corpus, files
}
func TestStage32VectorEndToEnd(t *testing.T) {
	corpus, inputs := stage32Corpus(t)
	r, _, _ := repo.NewWorkerTestRepository(t)
	s, request, archive := zipUpload(t, r, inputs)
	runParseWorker(t, r)
	embedding := index.NewFixtureEmbedding(8)
	idx := index.NewFixtureIndex("stage32-exact")
	worker := newIndexWorker(t, r, embedding, idx)
	published, e := worker.RunOnce(jobContext)
	if e != nil || published.Outcome != "fixture_ready" {
		t.Fatal(published, e)
	}
	registration := rag.Registration{Target: idx.Target(), Embedding: embedding.Spec(), Database: "private_test", Collection: "private_code_stage32"}
	boundary, e := rag.NewFixtureBoundary(r, s.OwnerID, registration)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := boundary.PrepareFixture(jobContext, s.ProjectID, s.VersionID)
	if e != nil || snap.Build().ManifestHash != corpus.Manifest {
		t.Fatal("frozen manifest", snap.Build().ManifestHash, corpus.Manifest, e)
	}
	sdk, e := rag.NewFixtureSearchSDK(snap, idx)
	if e != nil {
		t.Fatal(e)
	}
	adapter, e := rag.NewFixtureAdapter(boundary, rag.BoundClient{Database: registration.Database, Client: sdk}, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	backend := &stage32Backend{embedding: embedding}
	binding, e := rag.NewEmbeddingBinding(embedding.Spec(), 4096, 0, "", nil, backend)
	if e != nil {
		t.Fatal(e)
	}
	vector, e := rag.NewVectorRetriever(binding, adapter, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	q := corpus.Queries[2]
	req := d.CodeSearchRequest{QueryID: q.ID, Purpose: q.Purpose, SemanticQuery: q.Query, Objective: q.Objective, RequiredEvidence: q.Required, Budget: d.DefaultSearchBudget()}
	req.Budget.VectorHits = 1
	baseline, e := vector.Retrieve(jobContext, snap, req)
	if e != nil || baseline.Candidates.Status != d.Found || baseline.Metrics.EmbeddingCalls != 1 || baseline.Metrics.SearchCalls != 1 || backend.calls != 1 {
		t.Fatal(baseline, e)
	}
	if baseline.Candidates.Hits[0].Score >= 1 {
		t.Fatal("interference requires strictly higher score than legal baseline")
	}
	// These records have cosine=1, above the actual legal Top1. Each has a
	// different STORED scope/build. Inspect must exclude them BEFORE ranking.
	for _, kind := range []string{"owner", "project", "version", "unpublished_build"} {
		b := snap.Build()
		switch kind {
		case "owner":
			b.Scope.OwnerID++
		case "project":
			b.Scope.ProjectID++
		case "version":
			b.Scope.VersionID++
		case "unpublished_build":
			b.BuildID = p.HashBytes([]byte("unpublished"))
		}
		chunk := string(p.HashBytes([]byte(kind)))
		record := p.VectorRecord{VectorID: p.VectorIdentity(b.BuildID, chunk), ChunkID: chunk, OwnerID: strconv.FormatUint(b.Scope.OwnerID, 10), ProjectID: strconv.FormatUint(b.Scope.ProjectID, 10), VersionID: strconv.FormatUint(b.Scope.VersionID, 10), BuildID: b.BuildID, ManifestHash: b.ManifestHash, EmbeddingInputHash: p.HashBytes([]byte(kind)), EmbeddingProfile: b.Embedding.Profile(), Vector: append([]float32(nil), backend.last...), Visible: true}
		if e = idx.Upsert(jobContext, b, []p.VectorRecord{record}); e != nil {
			t.Fatal(e)
		}
	}
	after, e := vector.Retrieve(jobContext, snap, req)
	if e != nil || after.Candidates.Hits[0].VectorID != baseline.Candidates.Hits[0].VectorID || after.Metrics.EmbeddingCalls != 1 || after.Metrics.SearchCalls != 1 || backend.calls != 2 {
		t.Fatal(after, e)
	}
	hit := after.Candidates.Hits[0]
	loc, source, e := r.ReadReadyChunkSource(jobContext, s, hit.ChunkID)
	if e != nil || loc != hit.Location || string(source) != string(hit.Source) {
		t.Fatal("authority mismatch", e)
	}
	// Existing fixed V1 stays retrievable after V2 publication, same index instance.
	key := "stage32-v2"
	request.ProjectID = s.ProjectID
	request.Name = ""
	request.RequestKey = &key
	s2 := submitNext(t, r, request, archive)
	runParseWorker(t, r)
	if _, e = worker.RunOnce(jobContext); e != nil {
		t.Fatal(e)
	}
	parent, e := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if e != nil || parent.ActiveVersionID == nil || *parent.ActiveVersionID != s2.VersionID {
		t.Fatal(parent, e)
	}
	fixed, e := vector.Retrieve(jobContext, snap, req)
	if e != nil || fixed.Candidates.Hits[0].VectorID != hit.VectorID {
		t.Fatal(fixed, e)
	}
	disabled := req
	disabled.Budget.VectorHits = 0
	before := backend.calls
	skipped, e := vector.Retrieve(jobContext, snap, disabled)
	if e != nil || !skipped.Skipped || skipped.Candidates.Status != "" || backend.calls != before || skipped.Metrics.SearchCalls != 0 {
		t.Fatal(skipped, e)
	}
	idx.SetFault("", "wrong-id", false)
	bad, e := vector.Retrieve(jobContext, snap, req)
	if !errors.Is(e, d.ErrIntegrity) || len(bad.Candidates.Hits) != 0 {
		t.Fatal(bad, e)
	}
	idx.SetFault("", "", false)
	if _, e = boundary.PrepareProduction(jobContext, s.ProjectID, s.VersionID); !errors.Is(e, p.ErrProductionIndexDisabled) {
		t.Fatal(e)
	}
	if e = r.DeleteProject(jobContext, s.OwnerID, s.ProjectID); e != nil {
		t.Fatal(e)
	}
	before = backend.calls
	deleted, e := vector.Retrieve(jobContext, snap, req)
	if !errors.Is(e, d.ErrAuthorization) || len(deleted.Candidates.Hits) != 0 || backend.calls != before {
		t.Fatal(deleted, e)
	}
	proof := map[string]any{"kind": "synthetic_flow_baseline_not_semantic_quality", "snapshot_id": corpus.SnapshotID, "manifest_hash": corpus.Manifest, "source_files": len(inputs), "queries": len(corpus.Queries), "gold_spans_verified": len(corpus.Evidence), "v1": s, "v2": s2, "published": published, "baseline_metrics": baseline.Metrics, "interference_metrics": after.Metrics, "fixed_v1_metrics": fixed.Metrics, "skipped_metrics": skipped.Metrics, "integrity_failure_metrics": bad.Metrics, "deleted_metrics": deleted.Metrics, "legal_top1_vector_id": hit.VectorID, "legal_top1_score": hit.Score, "interference_cosine": 1, "higher_similarity_out_of_scope_records": 4, "authority_hash": p.HashBytes(source), "same_fixture_index_instance": true, "production_gate": "closed"}
	raw, e := json.MarshalIndent(proof, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(evidenceOutputDir(t, "STAGE32_EVIDENCE_DIR"), "vector-end-to-end.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	t.Logf("full fixture chain: files=%d chunks=%d gold=%d queries=%d legalTop1=%.9f foreignCosine=1 embed/search=%d/%d same index=true fixedV1=true", len(inputs), published.Inputs, len(corpus.Evidence), len(corpus.Queries), hit.Score, after.Metrics.EmbeddingCalls, after.Metrics.SearchCalls)
	if math.IsNaN(float64(hit.Score)) {
		t.Fatal("score")
	}
}
