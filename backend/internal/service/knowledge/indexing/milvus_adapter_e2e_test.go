package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
)

func TestMilvusR1ManagedFullChainAndUnknownRecord(t *testing.T) {
	bs := e2ePublicBundles(t)
	h := newE2EHarness(t, newE2EStore(), NewMemoryImportRepository(), "r1-composed", "r1_database", "r1_generation", bs)
	s := newR1Server(t, 0)
	s.cfg = importConfig(h.manifest, h.manifest.Documents[0])
	s.schema, _ = ExpectedSchema(s.cfg)
	s.shared = h.sdk
	b, ctx := r1Backend(t, s)
	var err error
	h.service, err = NewManagedService(h.repo, h.adapter, BoundUpsertClient{h.manifest.Database, h.sdk}, b, h.approval)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewMilvusCollection(s.cfg, b.client)
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := p.Ensure(ctx); err != nil || !ready.Ready {
		t.Fatal("collection preparation", ready, err)
	}
	for _, bundle := range bs {
		out, err := h.service.Import(ctx, h.manifest.GenerationID, bundle)
		if err != nil || out.State.Status != Verified || !out.StateKnown {
			t.Fatal("managed import", err, out.State.Status)
		}
	}
	if h.sdk.upserts.Load() != 2 || h.sdk.snapshots.Load() != 0 || s.flushes != 2 || len(s.queries) != 8 {
		t.Fatal("new verifier was not used for both imports")
	}
	g, err := h.repo.Generation(ctx, h.manifest.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := h.service.allTasks(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	// A/B/C are expected. D is a real extra map entry, not a fabricated query
	// response. The new verifier must enumerate D before compareStorage rejects.
	rows := e2eStoredRows(h)
	extra := cloneStored(rows[0])
	extra.ChunkID = domain.ChunkID(strings.Repeat("f", 64))
	h.sdk.mu.Lock()
	h.sdk.rows[h.manifest.Collection][extra.ChunkID] = extra
	h.sdk.mu.Unlock()
	snap, err := b.Snapshot(ctx, r1Target(s))
	if err != nil || !snap.Complete || len(snap.Records) != 4 {
		t.Fatal("unknown record was hidden", err)
	}
	found := false
	for _, r := range snap.Records {
		found = found || r.ChunkID == extra.ChunkID
	}
	if !found {
		t.Fatal("D missing")
	}
	if _, err := compareStorage(snap, g, tasks, true); !errors.Is(err, ErrVerification) {
		t.Fatal("unknown D was accepted", err)
	}
	t.Logf("UNKNOWN D: expected=3 actual_snapshot=4 Complete=true D=%s; existing compareStorage rejected generation", extra.ChunkID)
	h.sdk.mu.Lock()
	delete(h.sdk.rows[h.manifest.Collection], extra.ChunkID)
	h.sdk.mu.Unlock()
	for _, which := range []string{"content", "metadata"} {
		original := cloneStored(rows[0])
		changed := cloneStored(original)
		if which == "content" {
			changed.Content = "valid but tampered text"
		} else {
			var md recordMetadata
			_ = json.Unmarshal(changed.Metadata, &md)
			md.Source.Title = "valid but tampered title"
			changed.Metadata, _ = json.Marshal(md)
		}
		h.sdk.mu.Lock()
		h.sdk.rows[h.manifest.Collection][changed.ChunkID] = changed
		h.sdk.mu.Unlock()
		read, err := b.Snapshot(ctx, r1Target(s))
		if err != nil || !read.Complete {
			t.Fatal("legal read should be compared with plan", which, err)
		}
		if _, err := compareStorage(read, g, tasks, true); !errors.Is(err, ErrVerification) {
			t.Fatal("tampering not rejected by original comparator", which, err)
		}
		h.sdk.mu.Lock()
		h.sdk.rows[h.manifest.Collection][original.ChunkID] = original
		h.sdk.mu.Unlock()
	}
	sealed, err := h.service.VerifyGeneration(ctx, h.manifest.GenerationID)
	if err != nil || sealed.Status != Ready {
		t.Fatal("verify generation", err, sealed.Status)
	}
	active, err := h.service.ActiveGeneration(ctx, h.manifest.Scope)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.service.Publish(ctx, PublishRequest{GenerationID: sealed.Manifest.GenerationID, ExpectedVersion: sealed.Version, ExpectedActive: active, Proof: sealed.Proof})
	if err != nil {
		t.Fatal("publish", err)
	}
	result, err := h.selector.Select(ctx, h.principal(), h.request(e2eQueryX, 3))
	if err != nil {
		t.Fatal("select", err)
	}
	e2eAssertEvidence(t, result, bs)
	if result.Summary.RawCount != 3 || result.Summary.KeptCount != 2 || result.Summary.BelowThresholdCount != 1 || len(result.Result.Evidence) != 2 {
		t.Fatal("evidence summary", result.Summary)
	}
	if *result.Result.Evidence[0].Score != 1 || *result.Result.Evidence[1].Score != float64(float32(.6)) {
		t.Fatal("manual cosine")
	}
	if s.flushes != 7 || len(s.queries) != 28 || h.sdk.upserts.Load() != 2 || h.sdk.searches.Load() != 1 || h.sdk.snapshots.Load() != 0 {
		t.Fatal("combined call counts", s.flushes, len(s.queries), h.sdk.upserts.Load(), h.sdk.searches.Load())
	}
	if !reflect.DeepEqual(e2eStoredRows(h), rows) {
		t.Fatal("storage was not restored")
	}
	t.Logf("COMPOSED COUNTS: new_verifier_flushes=%d Query=%d Upsert=%d Search=%d old_mock_snapshot=%d records=3 doc_embedding=%d query_embedding=%d", s.flushes, len(s.queries), h.sdk.upserts.Load(), h.sdk.searches.Load(), h.sdk.snapshots.Load(), h.embedding.documentCalls.Load(), h.embedding.queryCalls.Load())
	t.Log("MANUAL VECTORS: A=[1,0,0] B=[3,4,0] C=[0,1,0]; query=[1,0,0]; exact cosine=1,0.6,0; SDK float32 scores widened to 1,0.6000000238418579,0; offline threshold=0.5")
	e2eJSON(t, "R1_PUBLISH_RECEIPT", receipt)
	e2eJSON(t, "R1_EVIDENCE", result)
}

func TestMilvusR1TrustedConstruction(t *testing.T) {
	s := newR1Server(t, 0)
	b, ctx := r1Backend(t, s)
	for _, which := range []string{"database", "profile", "source_pending", "nil_client"} {
		t.Run(which, func(t *testing.T) {
			cfg := s.cfg
			c := b.client
			switch which {
			case "database":
				cfg.Database = "other"
			case "profile":
				cfg.Profile.Dimension = 0
			case "source_pending":
				cfg.Source.ApprovalStatus = domain.ApprovalPending
			case "nil_client":
				c = nil
			}
			if _, err := NewMilvusVerificationBackend(cfg, c); err == nil {
				t.Fatal("invalid trusted binding accepted")
			}
		})
	}
	for _, which := range []string{"nil_context", "no_deadline", "bad_database", "cancelled"} {
		t.Run("factory_"+which, func(t *testing.T) {
			callCtx := ctx
			cfg := client.Config{DBName: s.cfg.Database}
			switch which {
			case "nil_context":
				callCtx = nil
			case "no_deadline":
				callCtx = context.Background()
			case "bad_database":
				cfg.DBName = "bad/database"
			case "cancelled":
				var cancel context.CancelFunc
				callCtx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if _, err := NewMilvusSnapshotClient(callCtx, cfg); err == nil {
				t.Fatal("factory invalid input accepted")
			}
		})
	}
}
