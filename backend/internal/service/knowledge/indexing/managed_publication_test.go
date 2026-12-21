package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestManagedConcurrentOwnershipAndIndependentGeneration(t *testing.T) {
	h := newManagedHarness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	e := h.svc.embed
	h.svc.embed = embedFunc(func(ctx context.Context, ts []string) ([][]float64, error) {
		select {
		case <-entered:
		default:
			close(entered)
			<-release
		}
		return e.Embed(ctx, ts)
	})
	go func() { _, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle); done <- err }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("not entered")
	}
	_, err := h.service(t).Import(context.Background(), h.manifest.GenerationID, h.bundle)
	expectError(t, err, ErrBusy)
	_, err = h.svc.VerifyGeneration(context.Background(), h.manifest.GenerationID)
	expectError(t, err, ErrBusy)
	g2 := manifestFor(t, "generation-independent", "generation_independent", h.bundle)
	h.sdk.add(g2)
	if _, err := h.service(t).RegisterGeneration(context.Background(), g2); err != nil {
		t.Fatal(err)
	}
	other, err := h.service(t).Import(context.Background(), g2.GenerationID, h.bundle)
	if err != nil || other.State.Status != Verified {
		t.Fatal("independent generation blocked", err)
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not finish")
	}
	if h.sdk.upserts.Load() != 6 {
		t.Fatal("duplicate concurrent writer")
	}
	t.Log("CHANNEL_BARRIER: same ImportID has one executor; different generation completed while first remained blocked")
}

func TestGenerationStorageVerificationRejectsCorruption(t *testing.T) {
	for _, mode := range []string{"missing", "extra", "duplicate", "vector", "metadata", "scope", "version", "model", "null", "unknown_key", "duplicate_key", "incomplete", "wrong_database"} {
		t.Run(mode, func(t *testing.T) {
			h := newManagedHarness(t)
			h.importOK(t)
			h.sdk.snapshotHook = func(s *StorageSnapshot) {
				switch mode {
				case "missing":
					s.Records = s.Records[1:]
				case "extra":
					r := cloneStored(s.Records[0])
					r.ChunkID = domain.ChunkID(strings.Repeat("f", 64))
					s.Records = append(s.Records, r)
				case "duplicate":
					s.Records = append(s.Records, s.Records[0])
				case "vector":
					s.Records[0].Vector[0] += 1
				case "null":
					s.Records[0].Metadata = []byte("null")
				case "incomplete":
					s.Complete = false
				case "wrong_database":
					s.Database = "other_db"
				default:
					var md map[string]any
					if json.Unmarshal(s.Records[0].Metadata, &md) != nil {
						t.Fatal("fixture")
					}
					switch mode {
					case "metadata":
						md["source"].(map[string]any)["title"] = "changed"
					case "scope":
						md["scope"].(map[string]any)["owner_id"] = "7"
					case "version":
						md["document"].(map[string]any)["version_id"] = strings.Repeat("f", 64)
					case "model":
						md["embedding"].(map[string]any)["model_revision"] = "changed"
					case "unknown_key":
						md["extra"] = true
					case "duplicate_key":
						s.Records[0].Metadata = append([]byte(`{"schema_version":1,`), s.Records[0].Metadata[1:]...)
						return
					}
					b, err := json.Marshal(md)
					if err != nil {
						t.Fatal(err)
					}
					s.Records[0].Metadata = b
				}
			}
			_, err := h.svc.VerifyGeneration(context.Background(), h.manifest.GenerationID)
			expectError(t, err, ErrVerification)
			a, err := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope)
			if err != nil || a.GenerationID != "" {
				t.Fatal("corrupt storage became active")
			}
		})
	}
	h := newManagedHarness(t)
	h.importOK(t)
	h.sdk.snapshotHook = func(s *StorageSnapshot) {
		for i := range s.Records {
			var md map[string]json.RawMessage
			if json.Unmarshal(s.Records[i].Metadata, &md) != nil {
				t.Fatal("fixture")
			}
			keys := []string{"embedding", "chunk", "document", "source", "scope", "schema_version"}
			b := []byte{'{'}
			for n, k := range keys {
				if n > 0 {
					b = append(b, ',')
				}
				key, _ := json.Marshal(k)
				b = append(b, key...)
				b = append(b, ':')
				b = append(b, md[k]...)
			}
			s.Records[i].Metadata = append(b, '}')
		}
	}
	if _, err := h.svc.VerifyGeneration(context.Background(), h.manifest.GenerationID); err != nil {
		t.Fatal("JSON key order affected semantic verification", err)
	}
}

func TestFullSnapshotPublicationCASHistoryAndResponseLoss(t *testing.T) {
	h := newManagedHarness(t)
	h.importOK(t)
	p1 := h.publishOK(t, h.manifest.GenerationID, ActiveGeneration{})
	active1, _ := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope)
	in := buildInput(h.bundle)
	in.Source.SourceID = "synthetic-second"
	second, err := document.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	m2 := manifestFor(t, "generation-2", "generation_two", h.bundle, second)
	h.sdk.add(m2)
	if _, err := h.svc.RegisterGeneration(context.Background(), m2); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Import(context.Background(), m2.GenerationID, h.bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyGeneration(context.Background(), m2.GenerationID); !errors.Is(err, ErrNotReady) {
		t.Fatal("partial snapshot ready", err)
	}
	if a, _ := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope); a != active1 {
		t.Fatal("partial generation displaced old active")
	}
	if _, err := h.svc.Import(context.Background(), m2.GenerationID, second); err != nil {
		t.Fatal(err)
	}
	g2, err := h.svc.VerifyGeneration(context.Background(), m2.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	p2 := PublishRequest{m2.GenerationID, g2.Version, active1, g2.Proof}
	h.fault.failPublish = true
	if _, err := h.svc.Publish(context.Background(), p2); err == nil {
		t.Fatal("failed publication was silently retried")
	}
	if a, _ := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope); a != active1 {
		t.Fatal("failed publication changed old active")
	}
	h.fault.losePublish = true
	receipt2, err := h.svc.Publish(context.Background(), p2)
	if err != nil || receipt2.Active.Version != 2 {
		t.Fatal("lost committed publication response not recovered", err)
	}
	if again, err := h.svc.Publish(context.Background(), p2); err != nil || again != receipt2 {
		t.Fatal("repeat publication receipt", err)
	}
	m3 := manifestFor(t, "generation-3", "generation_three", h.bundle, second)
	h.sdk.add(m3)
	if _, err := h.svc.RegisterGeneration(context.Background(), m3); err != nil {
		t.Fatal(err)
	}
	for _, b := range []document.DocumentBundle{h.bundle, second} {
		if _, err := h.svc.Import(context.Background(), m3.GenerationID, b); err != nil {
			t.Fatal(err)
		}
	}
	g3, err := h.svc.VerifyGeneration(context.Background(), m3.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	stale := PublishRequest{m3.GenerationID, g3.Version, active1, g3.Proof}
	_, err = h.svc.Publish(context.Background(), stale)
	expectError(t, err, ErrCAS)
	if a, _ := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope); a != receipt2.Active {
		t.Fatal("stale CAS overwrote active")
	}
	p3 := stale
	p3.ExpectedActive = receipt2.Active
	if _, err := h.svc.Publish(context.Background(), p3); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Publish(context.Background(), p1); err != nil {
		t.Fatal("exact historical publication", err)
	}
	if a, _ := h.svc.ActiveGeneration(context.Background(), h.manifest.Scope); a.GenerationID != m3.GenerationID {
		t.Fatal("old repeat reactivated old collection")
	}
	h.sdk.mu.Lock()
	oldRows := len(h.sdk.rows[h.manifest.Collection])
	h.sdk.mu.Unlock()
	if oldRows != 5 {
		t.Fatal("history collection deleted")
	}
	t.Logf("PUBLISH_CAS: active %s -> %s -> %s; failed/stale publication retained old active; historical repeat did not reactivate", h.manifest.GenerationID, m2.GenerationID, m3.GenerationID)
}

func TestManagedNilContextAndCurrentApproval(t *testing.T) {
	h := newManagedHarness(t)
	_, err := NewManagedService((*MemoryImportRepository)(nil), h.svc.embed, h.svc.bound, h.sdk, h.svc.approval)
	expectError(t, err, ErrConfig)
	_, err = NewManagedService(h.repo, h.svc.embed, BoundUpsertClient{"offline_knowledge", (*statefulMilvus)(nil)}, h.sdk, h.svc.approval)
	expectError(t, err, ErrConfig)
	_, err = NewManagedService(h.repo, h.svc.embed, h.svc.bound, verifyFunc(nil), h.svc.approval)
	expectError(t, err, ErrConfig)
	_, err = NewManagedService(h.repo, h.svc.embed, h.svc.bound, h.sdk, approvalFunc(nil))
	expectError(t, err, ErrConfig)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = h.svc.Import(ctx, h.manifest.GenerationID, h.bundle)
	expectError(t, err, context.Canceled)
	_, err = h.svc.Import(nil, h.manifest.GenerationID, h.bundle)
	expectError(t, err, ErrConfig)
	h.svc.approval = approvalFunc(func(context.Context, DocumentApproval) error { return errors.New("PRIVATE_MARKER revoked") })
	_, err = h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	expectError(t, err, ErrAuthorization)
	if h.embedCalls.Load() != 0 || h.sdk.upserts.Load() != 0 {
		t.Fatal("revocation gate performed IO")
	}
}
