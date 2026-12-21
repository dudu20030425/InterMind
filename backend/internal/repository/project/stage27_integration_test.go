package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	upload "ai-eino-interview-agent/internal/service/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func stage27Evidence(t *testing.T, name string, value any) {
	t.Helper()
	writeJSONEvidence(t, evidenceOutputDir(t, "STAGE27_EVIDENCE_DIR"), name, value)
}
func stage27Archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, e := w.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = entry.Write(files[name]); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func stage27SQL(queries []string) map[string]int {
	out := map[string]int{}
	for _, q := range queries {
		f := strings.Fields(q)
		if len(f) > 0 {
			out[f[0]]++
		}
	}
	return out
}

type stage27InputAudit struct {
	base     *index.FixtureEmbedding
	expected map[string][]byte
	seen     map[string]int
	hashes   map[string]p.Hash
}

func (a *stage27InputAudit) Spec() p.EmbeddingSpec { return a.base.Spec() }
func (a *stage27InputAudit) Embed(ctx context.Context, in []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	for _, x := range in {
		raw, ok := a.expected[x.ChunkID]
		if !ok || !bytes.Equal(raw, []byte(x.Text)) || p.HashBytes(raw) != x.InputHash {
			return nil, p.ErrIndexIntegrity
		}
		a.seen[x.ChunkID]++
		a.hashes[x.ChunkID] = x.InputHash
	}
	return a.base.Embed(ctx, in)
}

func stage27Sample(t *testing.T, inputs map[string][]byte) map[string]any {
	t.Helper()
	r, _, queries := repo.NewStage27TestRepository(t)
	q0 := len(queries())
	totalStart := time.Now()
	uploadStart := time.Now()
	s, _, archive := zipUpload(t, r, inputs)
	uploadTime := time.Since(uploadStart)
	v, e := r.GetVersion(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	project, e := r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	if v.Status != p.Pending || v.ExternalModelConsent || project.ActiveVersionID != nil {
		t.Fatal("upload falsely published or consent changed")
	}
	parseStart := time.Now()
	runParseWorker(t, r)
	parseTime := time.Since(parseStart)
	v, files, e := r.ReadFrozenSnapshot(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e := r.ListChunks(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	byFile := map[uint64]p.ProjectFile{}
	included, excluded := map[string]string{}, map[string]string{}
	fileHashes := map[string]p.Hash{}
	sourceBytes := 0
	for _, f := range files {
		byFile[f.FileID] = f
		if f.Disposition == p.Included {
			if !bytes.Equal(f.RawContent, inputs[f.Path]) {
				t.Fatal("source bytes changed", f.Path)
			}
			included[f.Path] = string(f.ParseStatus)
			fileHashes[f.Path] = *f.ContentHash
			sourceBytes += len(f.RawContent)
		} else {
			if f.RawContent != nil {
				t.Fatal("excluded body stored")
			}
			excluded[f.Path] = *f.ExclusionReason
		}
	}
	audit := &stage27InputAudit{base: index.NewFixtureEmbedding(8), expected: map[string][]byte{}, seen: map[string]int{}, hashes: map[string]p.Hash{}}
	for _, c := range chunks {
		if !c.Indexable {
			continue
		}
		_, raw, e := p.LocateChunk(byFile[c.FileID], c)
		if e != nil {
			t.Fatal(e)
		}
		audit.expected[c.ChunkID] = raw
	}
	store := index.NewFixtureIndex("fixture-private-v1")
	worker, e := index.New(r, audit, store, index.DefaultConfig())
	if e != nil {
		t.Fatal(e)
	}
	indexStart := time.Now()
	result, e := worker.RunOnce(jobContext)
	indexTime := time.Since(indexStart)
	totalTime := time.Since(totalStart)
	if e != nil || result.Outcome != "fixture_ready" {
		t.Fatal(result, e)
	}
	workerSQL := stage27SQL(queries()[q0:])
	verifyStart := time.Now()
	ready, e := r.GetReadyVersion(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	project, e = r.GetProject(jobContext, s.OwnerID, s.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	job, e := r.GetJob(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e = r.ListChunks(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	groups := map[uint64][]p.Chunk{}
	lengths := []int{}
	covered, indexable := 0, 0
	for _, c := range chunks {
		groups[c.FileID] = append(groups[c.FileID], c)
		_, raw, e := r.ReadReadyChunkSource(jobContext, s, c.ChunkID)
		if e != nil || p.HashBytes(raw) != c.ContentHash {
			t.Fatal("source locator readback", e)
		}
		covered += len(raw)
		lengths = append(lengths, len(raw))
		if c.Indexable {
			indexable++
			if c.IndexState != p.Indexed || audit.seen[c.ChunkID] != 1 {
				t.Fatal("embedding count/index state")
			}
		} else if c.IndexState != p.IndexSkipped || audit.seen[c.ChunkID] != 0 {
			t.Fatal("blank embedded")
		}
	}
	for _, f := range files {
		part := groups[f.FileID]
		sort.Slice(part, func(i, j int) bool { return part[i].StartByte < part[j].StartByte })
		var at uint64
		var reconstructed []byte
		for _, c := range part {
			if c.StartByte != at {
				t.Fatal("gap/overlap")
			}
			at = c.EndByte
			reconstructed = append(reconstructed, f.RawContent[c.StartByte:c.EndByte]...)
		}
		if f.Disposition == p.Included {
			if at != f.ByteSize || !bytes.Equal(reconstructed, f.RawContent) {
				t.Fatal("source coverage lost")
			}
		} else if len(part) > 0 {
			t.Fatal("excluded file chunked")
		}
	}
	copies := append([]p.ProjectFile(nil), files...)
	for i := range copies {
		copies[i].FileID = 0
		copies[i].VersionID = 0
	}
	sealed, e := p.SealSnapshot(copies, *ready.FilterProfile)
	if e != nil || sealed.ManifestHash != *ready.ManifestHash {
		t.Fatal("frozen manifest mismatch", e)
	}
	parsed, _, e := parsing.Analyze(jobContext, s.VersionID, *ready.ManifestHash, files)
	if e != nil {
		t.Fatal(e)
	}
	parsedJSON, _ := json.MarshalIndent(parsed, "", "  ")
	occ, e := r.ListOccurrences(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	symbolIDs := map[uint64]bool{}
	for _, x := range symbols {
		if x.VersionID != s.VersionID {
			t.Fatal("symbol scope")
		}
		symbolIDs[x.SymbolID] = true
	}
	for _, x := range occ {
		if x.VersionID != s.VersionID || x.SourceSymbolID != nil && !symbolIDs[*x.SourceSymbolID] || x.TargetSymbolID != nil && !symbolIDs[*x.TargetSymbolID] {
			t.Fatal("occurrence scope")
		}
	}
	marker := indexMarker(t, r, s)
	build, e := r.ResolveFixtureIndex(jobContext, s)
	if e != nil || build.BuildID != marker.PublishedBuildID {
		t.Fatal("published build", e)
	}
	records, e := store.Inspect(jobContext, build)
	if e != nil {
		t.Fatal(e)
	}
	manifest, entries, e := p.NewIndexManifest(build, chunks)
	if e != nil || p.VerifyIndexRecords(manifest, entries, records) != nil || marker.Manifest == nil || !reflect.DeepEqual(manifest, *marker.Manifest) {
		t.Fatal("index set mismatch", e)
	}
	if _, e = r.ResolveProductionIndex(jobContext, s); !errors.Is(e, p.ErrProductionIndexDisabled) {
		t.Fatal("fixture enabled production", e)
	}
	if job.Status != p.JobSucceeded || job.Attempts != 1 || marker.Attempts != 1 || job.LeaseToken != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != s.VersionID || ready.ExternalModelConsent || covered != sourceBytes || len(records) != indexable || audit.base.Stats().Inputs != indexable {
		t.Fatal("final state mismatch")
	}
	sort.Ints(lengths)
	median := float64(lengths[len(lengths)/2])
	if len(lengths)%2 == 0 {
		median = float64(lengths[len(lengths)/2-1]+lengths[len(lengths)/2]) / 2
	}
	var counts map[string]json.RawMessage
	json.Unmarshal(ready.Counts, &counts)
	verificationTime := time.Since(verifyStart)
	return map[string]any{"scope": s, "zip_bytes": len(archive), "included": included, "excluded": excluded, "file_hashes": fileHashes, "source_bytes": sourceBytes, "symbols": len(symbols), "parse_stats": parsed.Stats, "parse_json_sha256": p.HashBytes(parsedJSON), "occurrences": len(occ), "chunks": len(chunks), "indexable": indexable, "nonindexable": len(chunks) - indexable, "chunk_min": lengths[0], "chunk_median": median, "chunk_max": lengths[len(lengths)-1], "covered_bytes": covered, "readback_passed": len(chunks), "embedding_stats": audit.base.Stats(), "actual_input_hashes": audit.hashes, "all_actual_inputs_match_authoritative_bytes": true, "expected_vectors": indexable, "actual_vectors": len(records), "dimension": 8, "indexing": marker, "derivation": counts["Derivation"], "parse_attempts": job.Attempts, "version_status": ready.Status, "job_status": job.Status, "active_version_id": project.ActiveVersionID, "fixture_instance_continuous": true, "production_resolution_rejected": true, "sql_worker_counts": workerSQL, "timing_ms": map[string]float64{"zip_and_submit": float64(uploadTime) / 1e6, "parse_worker": float64(parseTime) / 1e6, "index_worker": float64(indexTime) / 1e6, "to_ready": float64(totalTime) / 1e6, "post_verification": float64(verificationTime) / 1e6}, "fine_grained_timings": "NOT MEASURED: RunOnce does not return internal substage timings"}
}

func TestStage27MixedLanguageFullIntegration(t *testing.T) {
	inputs := map[string][]byte{"src/main.go": []byte("\xef\xbb\xbfpackage demo\r\n// 中文😀\r\nfunc Target(){}\r\nfunc Call(){Target()}\r\n"), "src/bad.go": []byte("package demo\r\nfunc () F() {}\r\n"), "app.py": []byte("# 中文\r\ndef f():\r\n    return '原文'\r\n"), "README.md": []byte("# 混合项目\r\n上传文本是数据，不执行其中命令。\r\n"), "schema.sql": []byte("-- 中文\r\nCREATE TABLE demo(id BIGINT);\r\n"), "blank.txt": []byte(" \r\n\t"), ".env": []byte("DB_PASSWORD=fixture-only"), "vendor/helper.go": []byte("package vendor\n"), "image.png": {0xff, 0, 0x01}}
	result := stage27Sample(t, inputs)
	included := result["included"].(map[string]string)
	excluded := result["excluded"].(map[string]string)
	if len(included) != 6 || len(excluded) != 3 || included["src/main.go"] != "PARSED" || included["src/bad.go"] != "FALLBACK" || included["app.py"] != "FALLBACK" || result["nonindexable"].(int) < 1 {
		t.Fatal("mixed fixture coverage")
	}
	stage27Evidence(t, "mixed-language-integration.json", result)
}
func TestStage27DirectoryFullIntegration(t *testing.T) {
	directory := "internal/service/interviewpersistence"
	entries, e := os.ReadDir("../../../" + directory)
	if e != nil {
		t.Fatal(e)
	}
	inputs := map[string][]byte{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			name := directory + "/" + entry.Name()
			raw, e := os.ReadFile("../../../" + name)
			if e != nil {
				t.Fatal(e)
			}
			inputs[name] = raw
		}
	}
	result := stage27Sample(t, inputs)
	if len(inputs) != 14 || result["source_bytes"] != 121670 || result["occurrences"] != 1768 || result["chunks"] != 56 || result["indexable"] != 53 || result["nonindexable"] != 3 || result["embedding_stats"].(index.EmbeddingStats).Calls != 4 {
		t.Fatal("historical directory baseline changed")
	}
	stage27Evidence(t, "directory-scale-integration.json", result)
}

func stage27Proof(t *testing.T, r *repo.MySQL, s p.Scope) p.Hash {
	t.Helper()
	v, e := r.GetVersion(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	files, e := r.ListFiles(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	symbols, e := r.ListSymbols(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	occ, e := r.ListOccurrences(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	chunks, e := r.ListChunks(jobContext, s)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal([]any{v, files, symbols, occ, chunks})
	return p.HashBytes(raw)
}
func stage27ExpectMissing(t *testing.T, e error) {
	t.Helper()
	if !errors.Is(e, repo.ErrNotFound) {
		t.Fatal("cross-scope or deleted resource accessible", e)
	}
}
func TestStage27ContinuousProjectLifecycleAndIsolation(t *testing.T) {
	r, clock, _ := repo.NewStage27TestRepository(t)
	e := index.NewFixtureEmbedding(8)
	store := index.NewFixtureIndex("fixture-private-v1")
	w := newIndexWorker(t, r, e, store)
	inputs := map[string][]byte{"src/a.go": []byte("package demo\r\nfunc Target(){}\r\n"), "src/b.go": []byte("package demo\r\nfunc Call(){Target()}\r\n"), "README.md": []byte("# V1 中文"), "blank.txt": []byte(" \r\n")}
	s1, request, archive := zipUpload(t, r, inputs)
	svc, _ := upload.New(r, upload.DefaultLimits())
	v, e1 := r.GetVersion(jobContext, s1)
	if e1 != nil || v.Status != p.Pending {
		t.Fatal("upload not accepted", e1)
	}
	project, e1 := r.GetProject(jobContext, s1.OwnerID, s1.ProjectID)
	if e1 != nil || project.ActiveVersionID != nil {
		t.Fatal("upload prematurely active")
	}
	if _, err := r.ResolveFixtureIndex(jobContext, s1); !errors.Is(err, repo.ErrNotReady) {
		t.Fatal("pending fixture resolved", err)
	}
	acceptedProof := stage27Proof(t, r, s1)
	initialProjects, err := r.ListProjects(jobContext, s1.OwnerID)
	if err != nil || len(initialProjects) != 1 {
		t.Fatal("initial project count", err)
	}
	replay, err := svc.SubmitZIP(jobContext, request, bytes.NewReader(archive), int64(len(archive)))
	if err != nil || !replay.Reused || replay.ProjectID != s1.ProjectID || replay.VersionID != s1.VersionID {
		t.Fatal("upload idempotency", err)
	}
	if stage27Proof(t, r, s1) != acceptedProof {
		t.Fatal("duplicate upload changed snapshot")
	}
	changed := map[string][]byte{}
	for path, raw := range inputs {
		changed[path] = raw
	}
	changed["README.md"] = []byte("# different fingerprint")
	conflictArchive := stage27Archive(t, changed)
	if _, err = svc.SubmitZIP(jobContext, request, bytes.NewReader(conflictArchive), int64(len(conflictArchive))); !errors.Is(err, repo.ErrConflict) {
		t.Fatal("conflicting upload accepted", err)
	}
	if stage27Proof(t, r, s1) != acceptedProof {
		t.Fatal("conflict overwrote source")
	}
	projects, err := r.ListProjects(jobContext, s1.OwnerID)
	if err != nil || len(projects) != 1 {
		t.Fatal("duplicate project")
	}
	versions, err := r.ListVersions(jobContext, s1.OwnerID, s1.ProjectID)
	if err != nil || len(versions) != 1 {
		t.Fatal("duplicate version/job identity")
	}
	runParseWorker(t, r)
	if _, err = w.RunOnce(jobContext); err != nil {
		t.Fatal(err)
	}
	v1Proof := stage27Proof(t, r, s1)
	b1, err := r.ResolveFixtureIndex(jobContext, s1)
	if err != nil {
		t.Fatal(err)
	}
	chunks1, _ := r.ListChunks(jobContext, s1)
	files1, _ := r.ListFiles(jobContext, s1)
	symbols1, _ := r.ListSymbols(jobContext, s1)
	stateRecords := []any{map[string]any{"stage": "V1-ready", "scope": s1, "proof": v1Proof, "build": b1.BuildID, "state": workerState(t, r, s1)}}
	key2 := "stage27-v2"
	request.ProjectID = s1.ProjectID
	request.Name = ""
	request.RequestKey = &key2
	changed["src/a.go"] = []byte("package demo\r\nfunc Target(){println(\"V2\")}\r\n")
	s2 := submitNext(t, r, request, stage27Archive(t, changed))
	runParseWorker(t, r)
	if project, err = r.GetProject(jobContext, s1.OwnerID, s1.ProjectID); err != nil || project.ActiveVersionID == nil || *project.ActiveVersionID != s1.VersionID {
		t.Fatal("V2 replaced active too early")
	}
	if _, err = r.ResolveFixtureIndex(jobContext, s2); !errors.Is(err, repo.ErrNotReady) {
		t.Fatal(err)
	}
	store.SetFault("partial", "", false)
	out, err := w.RunOnce(jobContext)
	if err == nil || out.Outcome != "retry" {
		t.Fatal("partial build not retried", out, err)
	}
	partial := indexMarker(t, r, s2).Current
	partialRows, _ := store.Inspect(jobContext, partial)
	if len(partialRows) != 1 {
		t.Fatal("partial build not exercised")
	}
	job2, _ := r.GetJob(jobContext, s2)
	clock(*job2.NextRunAt)
	// Recreate the Worker, retaining the same external fixture storage instance.
	w = newIndexWorker(t, r, e, store)
	store.SetFault("", "wrong-id", false)
	out, err = w.RunOnce(jobContext)
	if !errors.Is(err, p.ErrIndexIntegrity) || out.Outcome != "failed" {
		t.Fatal("V2 deterministic failure", out, err)
	}
	if _, resolveErr := r.ResolveFixtureIndex(jobContext, s2); !errors.Is(resolveErr, repo.ErrNotReady) {
		t.Fatal("failed/unpublished build resolved", resolveErr)
	}
	failed := indexMarker(t, r, s2).Current
	failedRows, _ := store.Inspect(jobContext, failed)
	if len(failedRows) <= 1 {
		t.Fatal("failed full build not retained")
	}
	store.SetFault("", "", false)
	v2, _ := r.GetVersion(jobContext, s2)
	project, _ = r.GetProject(jobContext, s1.OwnerID, s1.ProjectID)
	if v2.Status != p.Failed || project.ActiveVersionID == nil || *project.ActiveVersionID != s1.VersionID || stage27Proof(t, r, s1) != v1Proof {
		t.Fatal("failed V2 harmed V1")
	}
	stateRecords = append(stateRecords, map[string]any{"stage": "V2-failed", "scope": s2, "partial_build": partial.BuildID, "partial_vectors": len(partialRows), "failed_build": failed.BuildID, "failed_vectors": len(failedRows), "state": workerState(t, r, s2)})
	key3 := "stage27-v3"
	request.RequestKey = &key3
	changed["src/a.go"] = []byte("package demo\r\nfunc Target(){println(\"V3\")}\r\n")
	s3 := submitNext(t, r, request, stage27Archive(t, changed))
	runParseWorker(t, r)
	if _, err = w.RunOnce(jobContext); err != nil {
		t.Fatal(err)
	}
	b3, err := r.ResolveFixtureIndex(jobContext, s3)
	if err != nil {
		t.Fatal(err)
	}
	project, _ = r.GetProject(jobContext, s1.OwnerID, s1.ProjectID)
	v2, _ = r.GetVersion(jobContext, s2)
	if project.ActiveVersionID == nil || *project.ActiveVersionID != s3.VersionID || v2.Status != p.Failed || stage27Proof(t, r, s1) != v1Proof || b3.BuildID == b1.BuildID {
		t.Fatal("V3 version isolation")
	}
	if _, _, err = r.ReadReadyChunkSource(jobContext, s1, chunks1[0].ChunkID); err != nil {
		t.Fatal("old fixed source lost", err)
	}
	currentRows, _ := store.Inspect(jobContext, b3)
	oldRows, _ := store.Inspect(jobContext, b1)
	ids := map[string]bool{}
	for _, x := range oldRows {
		ids[x.VectorID] = true
	}
	for _, x := range currentRows {
		if ids[x.VectorID] || x.VersionID != strconv.FormatUint(s3.VersionID, 10) {
			t.Fatal("vector version mixed")
		}
	}
	chunks3, _ := r.ListChunks(jobContext, s3)
	for _, pair := range []struct {
		build  p.IndexBuild
		chunks []p.Chunk
		rows   []p.VectorRecord
	}{{b1, chunks1, oldRows}, {b3, chunks3, currentRows}} {
		manifest, entries, err := p.NewIndexManifest(pair.build, pair.chunks)
		if err != nil || p.VerifyIndexRecords(manifest, entries, pair.rows) != nil {
			t.Fatal("lifecycle vector scope metadata", err)
		}
	}
	ids = map[string]bool{}
	for _, c := range chunks1 {
		ids[c.ChunkID] = true
	}
	for _, c := range chunks3 {
		if ids[c.ChunkID] {
			t.Fatal("chunk versions collided")
		}
	}
	for _, wrong := range []p.Scope{{OwnerID: 8, ProjectID: s1.ProjectID, VersionID: s1.VersionID}, {OwnerID: 7, ProjectID: s1.ProjectID, VersionID: s3.VersionID}} {
		if wrong.OwnerID != s1.OwnerID {
			_, err = r.GetVersion(jobContext, wrong)
			stage27ExpectMissing(t, err)
			stage27ExpectMissing(t, r.DeleteProject(jobContext, wrong.OwnerID, wrong.ProjectID))
		} else {
			_, err = r.GetFile(jobContext, wrong, files1[0].FileID)
			stage27ExpectMissing(t, err)
			_, err = r.GetSymbol(jobContext, wrong, symbols1[0].SymbolID)
			stage27ExpectMissing(t, err)
			_, _, err = r.ReadChunkSource(jobContext, wrong, chunks1[0].ChunkID)
			stage27ExpectMissing(t, err)
		}
	}
	var otherScopes []p.Scope
	for _, owner := range []uint64{7, 8} {
		s := submitNext(t, r, p.SubmitRequest{OwnerID: owner, Name: "unrelated"}, archive)
		runParseWorker(t, r)
		if _, err = w.RunOnce(jobContext); err != nil {
			t.Fatal(err)
		}
		otherScopes = append(otherScopes, s)
	}
	for _, other := range otherScopes {
		wrong := s1
		wrong.ProjectID = other.ProjectID
		_, err = r.GetVersion(jobContext, wrong)
		stage27ExpectMissing(t, err)
	}
	proofs := map[p.Scope]p.Hash{}
	for _, other := range otherScopes {
		proofs[other] = stage27Proof(t, r, other)
	}
	for _, s := range []p.Scope{s1, s2, s3} {
		if _, err = r.ResolveProductionIndex(jobContext, s); err == nil {
			t.Fatal("fixture/failed version production-enabled")
		}
	}
	stateRecords = append(stateRecords, map[string]any{"stage": "V3-ready", "scope": s3, "build": b3.BuildID, "state": workerState(t, r, s3), "v1_immutable_proof_preserved": stage27Proof(t, r, s1) == v1Proof})
	if err = r.DeleteProject(jobContext, s1.OwnerID, s1.ProjectID); err != nil {
		t.Fatal(err)
	}
	deleted := repo.Stage27DeletedStateForTest(t, r, s1.OwnerID, s1.ProjectID)
	_, err = r.GetProject(jobContext, s1.OwnerID, s1.ProjectID)
	stage27ExpectMissing(t, err)
	for _, s := range []p.Scope{s1, s2, s3} {
		_, err = r.GetVersion(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ListFiles(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ListSymbols(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ListOccurrences(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ListChunks(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ResolveFixtureIndex(jobContext, s)
		stage27ExpectMissing(t, err)
		_, err = r.ResolveProductionIndex(jobContext, s)
		stage27ExpectMissing(t, err)
	}
	_, _, err = r.ReadReadyChunkSource(jobContext, s1, chunks1[0].ChunkID)
	stage27ExpectMissing(t, err)
	cleaner := index.Cleaner{Repository: r, Indexes: map[p.IndexTarget]p.IndexAdapter{store.Target(): store}}
	if err = cleaner.RunProject(jobContext, s1.OwnerID, s1.ProjectID); err != nil {
		t.Fatal(err)
	}
	if err = cleaner.RunProject(jobContext, s1.OwnerID, s1.ProjectID); err != nil {
		t.Fatal("repeat cleanup", err)
	}
	for _, b := range []p.IndexBuild{b1, partial, failed, b3} {
		rows, err := store.Inspect(jobContext, b)
		if err != nil || len(rows) != 0 {
			t.Fatal("build not cleaned", b.BuildID, err)
		}
	}
	audit := repo.IndexDeletionAuditForTest(t, r, s1.OwnerID, s1.ProjectID)
	for _, n := range audit["physical_rows"].(map[string]int64) {
		if n != 0 {
			t.Fatal("physical source remains")
		}
	}
	for _, other := range otherScopes {
		if proofs[other] != stage27Proof(t, r, other) {
			t.Fatal("unrelated project changed")
		}
		build, err := r.ResolveFixtureIndex(jobContext, other)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := store.Inspect(jobContext, build)
		if err != nil || len(rows) == 0 {
			t.Fatal("unrelated vectors deleted")
		}
	}
	stage27Evidence(t, "project-lifecycle-results.json", map[string]any{"states": stateRecords, "logical_deletion": deleted, "physical_cleanup": audit, "cleaned_builds": []p.Hash{b1.BuildID, partial.BuildID, failed.BuildID, b3.BuildID}, "same_fixture_instance": true, "worker_recreated_same_storage": true, "upload_replay_same_identity": true, "conflict_preserved_original": true, "other_scopes": otherScopes, "unrelated_projects_preserved": true})
	stage27Evidence(t, "scope-isolation-results.json", map[string]any{"owner_isolation": true, "same_owner_other_project": true, "wrong_project_version_rejected": true, "wrong_version_file_symbol_chunk_rejected": true, "published_only_builds": []p.Hash{b1.BuildID, b3.BuildID}, "unpublished_builds_rejected": []p.Hash{partial.BuildID, failed.BuildID}, "deletion_isolated": true, "test": "TestStage27ContinuousProjectLifecycleAndIsolation"})
}
