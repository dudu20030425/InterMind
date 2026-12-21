package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func e2eStoredRows(h *e2eHarness) []StoredRecord {
	h.sdk.mu.Lock()
	defer h.sdk.mu.Unlock()
	rows := make([]StoredRecord, 0, len(h.sdk.rows[h.manifest.Collection]))
	for _, r := range h.sdk.rows[h.manifest.Collection] {
		rows = append(rows, cloneStored(r))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ChunkID < rows[j].ChunkID })
	return rows
}
func e2eAssertEvidence(t *testing.T, result EvidenceSelectionResult, bs []document.DocumentBundle) {
	t.Helper()
	for _, e := range result.Result.Evidence {
		found := false
		for _, b := range bs {
			for _, c := range b.Chunks {
				if c.ChunkID == e.Chunk.ChunkID {
					found = true
					if !reflect.DeepEqual(e.Source, b.Source) || !reflect.DeepEqual(e.Document, b.Document) || !reflect.DeepEqual(e.Chunk, c) {
						t.Fatal("evidence not pinned to built source/document/chunk")
					}
					loc := e.Chunk.Locator
					if b.NormalizedText[loc.StartByte:loc.EndByte] != e.Chunk.Content || e.Chunk.ContentHash != domain.ContentHash(digestBytes([]byte(e.Chunk.Content))) {
						t.Fatal("locator/hash not exact normalized original")
					}
				}
			}
		}
		if !found {
			t.Fatal("unknown chunk returned")
		}
	}
}

func TestKnowledgeE2EPublicFullChain(t *testing.T) {
	bs := e2ePublicBundles(t)
	h := newE2EHarness(t, newE2EStore(), NewMemoryImportRepository(), "e2e-public-v1", "e2e_database", "e2e_public_v1", bs)
	if len(e2eStoredRows(h)) != 0 {
		t.Fatal("not empty at start")
	}
	// Register leaves the real tasks Pending. No fixture can set Verified or
	// Published: only real Import, VerifyGeneration and Publish transitions do.
	for _, a := range h.manifest.Documents {
		id, err := ImportID(h.manifest, a)
		if err != nil {
			t.Fatal(err)
		}
		s, err := h.repo.Task(context.Background(), id)
		if err != nil || s.Status != Pending || s.Plan != nil {
			t.Fatal("non-pending initial task", err)
		}
	}
	out, err := h.selector.Select(context.Background(), h.principal(), h.request(e2eQueryX, 3))
	zeroSelection(t, out, err, access.ErrBackendFailure)
	if h.embedding.queryCalls.Load() != 0 || h.sdk.searches.Load() != 0 {
		t.Fatal("unpublished generation queried")
	}
	h.importAll(t)
	if h.embedding.documentCalls.Load() != 2 || h.sdk.upserts.Load() != 2 || h.sdk.snapshots.Load() != 2 || len(e2eStoredRows(h)) != 3 {
		t.Fatal("unexpected import batching/counts")
	}
	out, err = h.selector.Select(context.Background(), h.principal(), h.request(e2eQueryX, 3))
	zeroSelection(t, out, err, access.ErrBackendFailure)
	h.counts(t, "after_import_before_publish")
	h.publish(t)
	result := h.selectOK(t, h.selector, e2eQueryX, 3)
	if result.Summary != (EvidenceSelectionSummary{"e2e-offline-v1", .5, 3, 2, 1, EvidenceAccepted}) {
		t.Fatal("A/B/C summary", result.Summary)
	}
	e2eAssertEvidence(t, result, bs)
	if *result.Result.Evidence[0].Score != 1 || *result.Result.Evidence[1].Score != float64(float32(.6)) {
		t.Fatal("cosine scores not native float32 widened exactly")
	}
	if result.Result.Evidence[0].Chunk.ChunkID != bs[0].Chunks[0].ChunkID || result.Result.Evidence[1].Chunk.ChunkID != bs[0].Chunks[1].ChunkID {
		t.Fatal("expected A and B")
	}
	if h.sdk.upserts.Load() != 2 || h.sdk.snapshots.Load() != 4 || h.sdk.searches.Load() != 1 || h.embedding.queryCalls.Load() != 1 {
		t.Fatal("normal full-chain call counts")
	}
	h.counts(t, "first_success")
	e2eJSON(t, "E2E_DOCUMENTS", bs)
	e2eJSON(t, "E2E_WRITTEN_RECORDS", e2eStoredRows(h))
	e2eJSON(t, "E2E_RESULT_PUBLIC", result)
	for _, r := range e2eStoredRows(h) {
		score, err := e2eCosine([]float32{1, 0, 0}, r.Vector)
		if err != nil {
			t.Fatal(err)
		}
		expectedVector, expectedScore := []float32{0, 1, 0}, float64(0)
		if r.ChunkID == bs[0].Chunks[0].ChunkID {
			expectedVector, expectedScore = []float32{1, 0, 0}, 1
		}
		if r.ChunkID == bs[0].Chunks[1].ChunkID {
			expectedVector, expectedScore = []float32{3, 4, 0}, .6
		}
		if !reflect.DeepEqual(r.Vector, expectedVector) || score != expectedScore {
			t.Fatal("written vector or independently expected cosine differs")
		}
		t.Logf("COSINE chunk=%s vector=%v query=[1 0 0] float64=%0.17g sdk_float32=%0.17g", r.ChunkID, r.Vector, score, float32(score))
	}
	top := h.selectOK(t, h.selector, e2eQueryX, 1)
	if top.Summary.RawCount != 1 || top.Summary.KeptCount != 1 || top.Result.Evidence[0].Chunk.ChunkID != bs[0].Chunks[0].ChunkID {
		t.Fatal("TopK not honored")
	}
	noMatch := h.selectOK(t, h.selector, e2eQueryZ, 3)
	if noMatch.Summary != (EvidenceSelectionSummary{"e2e-offline-v1", .5, 3, 0, 3, EvidenceBelowThreshold}) || noMatch.Result.Status != domain.RetrievalNoMatch {
		t.Fatal("orthogonal query should be below_threshold")
	}
	e2eJSON(t, "E2E_RESULT_ORTHOGONAL", noMatch)
	h.counts(t, "after_topk_and_orthogonal")
	// Unknown text is an explicit failure, not a silently manufactured vector.
	out, err = h.selector.Select(context.Background(), h.principal(), h.request("unregistered exact query", 3))
	zeroSelection(t, out, err, access.ErrBackendFailure)
}

func TestKnowledgeE2EPrivateIsolation(t *testing.T) {
	store, repo := newE2EStore(), NewMemoryImportRepository()
	public := newE2EHarness(t, store, repo, "isolation-public", "e2e_database", "public_isolation", e2ePublicBundles(t))
	public.importAll(t)
	public.publish(t)
	scope := domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "private-e2e", OwnerID: 99, ProjectID: "Project-A"}
	privateBundles := []document.DocumentBundle{e2eBuild(t, scope, "synthetic-definitions", "fixture-1", e2eMarkdownAB), e2eBuild(t, scope, "synthetic-project", "fixture-1", e2eMarkdownProject)}
	private := newE2EHarness(t, store, repo, "isolation-private", "e2e_database", "private_isolation", privateBundles)
	private.importAll(t)
	private.publish(t)
	if public.sdk != private.sdk {
		t.Fatal("public/private not sharing real mock infrastructure")
	}
	pb, pr := public.bundles[0], private.bundles[0]
	if pb.Source.SourceID != pr.Source.SourceID || pb.NormalizedText != pr.NormalizedText || pb.Document.ContentHash != pr.Document.ContentHash || pb.Document.DocumentID == pr.Document.DocumentID || pb.Document.VersionID == pr.Document.VersionID || pb.Chunks[0].ChunkID == pr.Chunks[0].ChunkID {
		t.Fatal("Scope did not isolate identities")
	}
	po := public.selectOK(t, public.selector, e2eQueryX, 3)
	pro := private.selectOK(t, private.selector, e2eQueryX, 3)
	e2eAssertEvidence(t, po, public.bundles)
	e2eAssertEvidence(t, pro, private.bundles)
	for _, e := range po.Result.Evidence {
		if e.Source.Scope != public.manifest.Scope {
			t.Fatal("private leaked into public")
		}
	}
	for _, e := range pro.Result.Evidence {
		if e.Source.Scope != scope {
			t.Fatal("public leaked into private")
		}
	}
	for _, mode := range []string{"other_owner", "other_project", "other_scope_owner"} {
		t.Run(mode, func(t *testing.T) {
			q := private.request(e2eQueryX, 3)
			p := private.principal()
			if mode == "other_owner" {
				p.UserID++
			} else if mode == "other_project" {
				q.Scope.ProjectID = "Project-B"
			} else {
				q.Scope.OwnerID++
			}
			before := []int32{private.read.activeCalls.Load(), private.read.generationCalls.Load(), private.read.taskCalls.Load(), private.read.publicationCalls.Load(), private.embedding.queryCalls.Load(), private.sdk.searches.Load()}
			out, err := private.selector.Select(context.Background(), p, q)
			zeroSelection(t, out, err, access.ErrAccessDenied)
			after := []int32{private.read.activeCalls.Load(), private.read.generationCalls.Load(), private.read.taskCalls.Load(), private.read.publicationCalls.Load(), private.embedding.queryCalls.Load(), private.sdk.searches.Load()}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("unauthorized request reached Repository/Embedding/Search")
			}
			t.Log("UNAUTHORIZED_DELTAS: repository=0 embedding=0 search=0")
		})
	}
	e2eJSON(t, "E2E_RESULT_PRIVATE", pro)
}

func TestKnowledgeE2ERepeatImport(t *testing.T) {
	h := newE2EHarness(t, newE2EStore(), NewMemoryImportRepository(), "repeat-v1", "e2e_database", "repeat_v1", e2ePublicBundles(t))
	h.importAll(t)
	h.publish(t)
	before := h.selectOK(t, h.selector, e2eQueryX, 3)
	stored := e2eStoredRows(h)
	calls, writes := h.embedding.documentCalls.Load(), h.sdk.upserts.Load()
	for _, b := range h.bundles {
		a, _ := approvalFor(h.manifest, b.Document.DocumentID)
		id, err := ImportID(h.manifest, a)
		if err != nil {
			t.Fatal(err)
		}
		old, err := h.repo.Task(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		out, err := h.service.Import(context.Background(), h.manifest.GenerationID, b)
		if err != nil || out.State.ImportID != id || !reflect.DeepEqual(old, out.State) {
			t.Fatal("repeat changed completed import", err)
		}
	}
	after := h.selectOK(t, h.selector, e2eQueryX, 3)
	if h.embedding.documentCalls.Load() != calls || h.sdk.upserts.Load() != writes || !reflect.DeepEqual(stored, e2eStoredRows(h)) || !reflect.DeepEqual(before, after) {
		t.Fatal("repeat embedded/wrote/duplicated/changed evidence")
	}
	h.counts(t, "repeat_completed_import_no_new_embedding_or_upsert")
}

func TestKnowledgeE2EAppliedWriteLostReceiptRecovery(t *testing.T) {
	h := newE2EHarness(t, newE2EStore(), NewMemoryImportRepository(), "recover-v1", "e2e_database", "recover_v1", e2ePublicBundles(t))
	h.sdk.after = func(_ context.Context, n int, _ []StoredRecord) error {
		if n == 1 {
			return errors.New("PRIVATE_MARKER applied write response lost")
		}
		return nil
	}
	failed, err := h.service.Import(context.Background(), h.manifest.GenerationID, h.bundles[0])
	expectError(t, err, ErrWrite)
	if !failed.StateKnown || failed.State.Status != RecoveryRequired || failed.State.Running || len(e2eStoredRows(h)) != 2 || failed.State.Batches[0].Status != WriteUnknown {
		t.Fatal("wrong real recovery journal", failed.State.Status, failed.State.Batches)
	}
	plan := clonePlan(failed.State.Plan)
	embedCalls := h.embedding.documentCalls.Load()
	writes := h.sdk.upserts.Load()
	t.Logf("LOST_RECEIPT state=%s running=%v batches=%v rows=%d plan=%s", failed.State.Status, failed.State.Running, failed.State.Batches, len(e2eStoredRows(h)), failed.State.PlanDigest)
	if _, err = h.service.VerifyGeneration(context.Background(), h.manifest.GenerationID); err == nil {
		t.Fatal("incomplete generation sealed")
	}
	if _, err = h.service.Publish(context.Background(), PublishRequest{GenerationID: h.manifest.GenerationID}); err == nil {
		t.Fatal("incomplete generation published")
	}
	out, err := h.selector.Select(context.Background(), h.principal(), h.request(e2eQueryX, 3))
	zeroSelection(t, out, err, access.ErrBackendFailure)
	// Import has synchronously returned, and fail released only its own writer.
	// No ConfirmStopped assertion is needed; Recover verifies repository quiescence.
	recovered, err := h.service.Recover(context.Background(), failed.State.ImportID, false)
	if err != nil || recovered.State.Status != Verified || recovered.State.Executor == failed.State.Executor || recovered.AttemptID == failed.AttemptID || !reflect.DeepEqual(plan, recovered.State.Plan) {
		t.Fatal("recovery did not reuse frozen plan", err)
	}
	if h.embedding.documentCalls.Load() != embedCalls || h.sdk.upserts.Load() != writes {
		t.Fatal("already stored rows caused replay/embedding")
	}
	if _, err = h.service.Import(context.Background(), h.manifest.GenerationID, h.bundles[1]); err != nil {
		t.Fatal(err)
	}
	h.publish(t)
	result := h.selectOK(t, h.selector, e2eQueryX, 3)
	if len(e2eStoredRows(h)) != 3 || result.Summary.KeptCount != 2 {
		t.Fatal("recovered storage incomplete or duplicated")
	}
	e2eAssertEvidence(t, result, h.bundles)
	t.Logf("RECOVERED state=%s batches=%v old_executor=%d new_executor=%d new_attempt=%v", recovered.State.Status, recovered.State.Batches, failed.State.Executor, recovered.State.Executor, recovered.AttemptID != failed.AttemptID)
	h.counts(t, "recover_verify_seal_publish_select")
	e2eJSON(t, "E2E_RESULT_RECOVERED", result)
}

func TestKnowledgeE2EVersionUpdate(t *testing.T) {
	store, repo := newE2EStore(), NewMemoryImportRepository()
	old := newE2EHarness(t, store, repo, "version-one", "e2e_database", "version_one", e2ePublicBundles(t))
	old.importAll(t)
	oldPublish := old.publish(t)
	before := old.selectOK(t, old.selector, e2eQueryX, 3)
	updated := e2eBuild(t, old.manifest.Scope, "synthetic-definitions", "fixture-2", strings.Replace(e2eMarkdownAB, "保持整数值", "保持整数值；第二版增加适用条件", 1))
	if updated.Source != old.bundles[0].Source || updated.Document.DocumentID != old.bundles[0].Document.DocumentID || updated.Document.VersionID == old.bundles[0].Document.VersionID {
		t.Fatal("invalid version update fixture")
	}
	bs := []document.DocumentBundle{updated, old.bundles[1]}
	next := newE2EHarness(t, store, repo, "version-two", "e2e_database", "version_two", bs)
	staging := old.selectOK(t, old.selector, e2eQueryX, 3)
	if !reflect.DeepEqual(staging, before) {
		t.Fatal("Staging replaced Active")
	}
	next.importAll(t)
	sealed, err := next.service.VerifyGeneration(context.Background(), next.manifest.GenerationID)
	if err != nil || sealed.Status != Ready {
		t.Fatal(err)
	}
	ready := old.selectOK(t, old.selector, e2eQueryX, 3)
	if !reflect.DeepEqual(ready, before) {
		t.Fatal("Ready but unpublished replaced Active")
	}
	if !reflect.DeepEqual(next.bundles[1], old.bundles[1]) {
		t.Fatal("unchanged document identities not stable")
	}
	old.sdk.callMu.Lock()
	beforePublishSearches := len(old.sdk.collections)
	old.sdk.callMu.Unlock()
	for _, col := range old.sdk.collections[:beforePublishSearches] {
		if col != old.manifest.Collection {
			t.Fatal("unpublished collection searched")
		}
	}
	nextPublish := PublishRequest{sealed.Manifest.GenerationID, sealed.Version, oldPublishExpectedActive(t, old), sealed.Proof}
	if _, err = next.service.Publish(context.Background(), nextPublish); err != nil {
		t.Fatal(err)
	}
	// The ORIGINAL selector resolves the new Active; its fixed SourceRegistry
	// still matches because SourceRecord did not change.
	after := old.selectOK(t, old.selector, e2eQueryX, 3)
	e2eAssertEvidence(t, after, bs)
	if after.Result.Evidence[0].Document.VersionID != updated.Document.VersionID || after.Result.Evidence[0].Chunk.ChunkID == before.Result.Evidence[0].Chunk.ChunkID || after.Result.Evidence[0].Chunk.Content == before.Result.Evidence[0].Chunk.Content {
		t.Fatal("new version/content not returned")
	}
	if len(e2eStoredRows(old)) != 3 || len(e2eStoredRows(next)) != 3 {
		t.Fatal("historical/new collection unexpectedly removed")
	}
	last := old.sdk.collections[len(old.sdk.collections)-1]
	if last != next.manifest.Collection {
		t.Fatal("old collection searched after publish")
	}
	// Repeating the historical exact Publish command recovers its receipt only;
	// it must not reactivate that generation.
	if _, err = old.service.Publish(context.Background(), oldPublish); err != nil {
		t.Fatal("historical receipt retry", err)
	}
	active := oldPublishExpectedActive(t, old)
	if active.GenerationID != next.manifest.GenerationID {
		t.Fatal("historical publish reactivated old generation")
	}
	stillNew := old.selectOK(t, old.selector, e2eQueryX, 3)
	if !reflect.DeepEqual(stillNew, after) {
		t.Fatal("old retry altered evidence")
	}
	stale := cloneStored(e2eStoredRows(old)[0])
	// Select the explicitly UPDATED old chunk, rather than the unchanged doc.
	for _, r := range e2eStoredRows(old) {
		if r.ChunkID == old.bundles[0].Chunks[0].ChunkID {
			stale = cloneStored(r)
		}
	}
	old.sdk.searchFault = func(rows []StoredRecord, scores []float32) ([]StoredRecord, []float32, error) {
		rows[len(rows)-1] = stale
		return rows, scores, nil
	}
	out, err := old.selector.Select(context.Background(), old.principal(), old.request(e2eQueryX, 3))
	zeroSelection(t, out, err, access.ErrBackendFailure)
	t.Log("VERSION_CAS: Staging/Ready use old Active; original selector follows new Publish; unchanged document IDs stable; history retained but not searched; stale low-score row rejected; historical exact Publish did not reactivate")
	e2eJSON(t, "E2E_RESULT_UPDATED", after)
	old.counts(t, "old_selector_after_active_update")
	next.counts(t, "new_snapshot_fully_imported")
}
func oldPublishExpectedActive(t *testing.T, h *e2eHarness) ActiveGeneration {
	t.Helper()
	a, err := h.service.ActiveGeneration(context.Background(), h.manifest.Scope)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestKnowledgeE2EDamagedSearchNeverBecomesNoMatch(t *testing.T) {
	for _, mode := range []string{"low_content", "low_metadata", "revoked", "search_error"} {
		t.Run(mode, func(t *testing.T) {
			h := newE2EHarness(t, newE2EStore(), NewMemoryImportRepository(), "damage-v1", "e2e_database", "damage_v1", e2ePublicBundles(t))
			h.importAll(t)
			h.publish(t)
			baseline := e2eStoredRows(h)
			if mode == "revoked" {
				h.approval.revoked.Store(true)
			} else {
				h.sdk.searchFault = func(rows []StoredRecord, scores []float32) ([]StoredRecord, []float32, error) {
					if mode == "search_error" {
						return nil, nil, errors.New("PRIVATE_MARKER mock search DSN/query")
					}
					i := len(rows) - 1
					if scores[i] != 0 {
						t.Fatal("corruption target was not computed low-score C")
					}
					if mode == "low_content" {
						rows[i].Content = "PRIVATE_MARKER corrupted low-score content"
					} else {
						var md recordMetadata
						if err := json.Unmarshal(rows[i].Metadata, &md); err != nil {
							t.Fatal(err)
						}
						md.Source.Title = "PRIVATE_MARKER forged source"
						var err error
						rows[i].Metadata, err = json.Marshal(md)
						if err != nil {
							t.Fatal(err)
						}
					}
					return rows, scores, nil
				}
			}
			out, err := h.selector.Select(context.Background(), h.principal(), h.request(e2eQueryX, 3))
			zeroSelection(t, out, err, access.ErrBackendFailure)
			if !reflect.DeepEqual(baseline, e2eStoredRows(h)) {
				t.Fatal("response corruption modified stored records")
			}
			h.counts(t, "refused_"+mode)
		})
	}
}

func TestKnowledgeE2EMockOwnershipAndDatabaseIsolation(t *testing.T) {
	store := newE2EStore()
	a := newE2EHarness(t, store, NewMemoryImportRepository(), "database-a", "database_a", "same_collection", e2ePublicBundles(t))
	b := newE2EHarness(t, store, NewMemoryImportRepository(), "database-b", "database_b", "same_collection", e2ePublicBundles(t))
	if a.sdk == b.sdk {
		t.Fatal("database binding shared mutable maps")
	}
	a.importAll(t)
	a.publish(t)
	if len(e2eStoredRows(a)) != 3 || len(e2eStoredRows(b)) != 0 {
		t.Fatal("Upsert crossed database")
	}
	b.importAll(t)
	b.publish(t)
	baseline := e2eStoredRows(a)
	snap, err := a.sdk.Snapshot(context.Background(), VerificationTarget{a.manifest.Scope, a.manifest.Database, a.manifest.Collection, a.manifest.Profile})
	if err != nil {
		t.Fatal(err)
	}
	snap.Records[0].Vector[0] = 999
	snap.Records[0].Metadata[0] = '!'
	snap.Records[0].Content = "mutated"
	if !reflect.DeepEqual(baseline, e2eStoredRows(a)) {
		t.Fatal("Snapshot aliases storage")
	}
	groups, err := a.sdk.Search(context.Background(), a.manifest.Collection, nil, "", []string{"id", "content", "metadata"}, []entity.Vector{entity.FloatVector{1, 0, 0}}, "vector", entity.COSINE, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups[0].Fields[1].(*entity.ColumnVarChar).Data()[0] = "mutated"
	md, err := groups[0].Fields[2].(*entity.ColumnJSONBytes).ValueByIdx(0)
	if err != nil {
		t.Fatal(err)
	}
	md[0] = '!'
	groups[0].Scores[0] = -1
	if !reflect.DeepEqual(baseline, e2eStoredRows(a)) || !reflect.DeepEqual(baseline, e2eStoredRows(b)) {
		t.Fatal("SDK response aliases or crosses database storage")
	}
	// A Z-direction query ties all stored rows at zero. Check native SDK
	// response order directly so the later adapter sort cannot hide a Mock bug.
	ties, err := a.sdk.Search(context.Background(), a.manifest.Collection, nil, "", []string{"id", "content", "metadata"}, []entity.Vector{entity.FloatVector{0, 0, 1}}, "vector", entity.COSINE, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range baseline {
		id, err := ties[0].IDs.GetAsString(i)
		if err != nil || id != string(r.ChunkID) || ties[0].Scores[i] != 0 {
			t.Fatal("native SDK same-score order not ChunkID ascending", err)
		}
	}
	if _, err = a.sdk.Snapshot(context.Background(), VerificationTarget{Database: "database_b", Collection: a.manifest.Collection}); !errors.Is(err, ErrConfig) {
		t.Fatal("cross-database snapshot allowed")
	}
	// SDK Upsert batches were independently copied into storage. Mutating the
	// captured wire input cannot change records used by verification or Search.
	a.sdk.captured[0][0].Vector[0] = 123
	a.sdk.captured[0][0].Metadata[0] = '!'
	if !reflect.DeepEqual(baseline, e2eStoredRows(a)) {
		t.Fatal("Upsert retained alias to captured columns")
	}
	t.Log("MOCK_OWNERSHIP: separate DB maps even for identical Collection/PK; Upsert, Snapshot and native SDK response arrays independently owned")
}
