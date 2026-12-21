package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestManagedCapacityAndObsoleteExecutor(t *testing.T) {
	for _, kind := range []string{"task_generation_bytes", "repository_bytes", "generation_count", "manifest_chunks"} {
		t.Run(kind, func(t *testing.T) {
			h := newManagedHarness(t)
			switch kind {
			case "task_generation_bytes", "repository_bytes":
				h.repo.mu.Lock()
				if kind == "repository_bytes" {
					h.repo.planBytes = MaxRepositoryPlanBytes
				} else {
					h.repo.generationBytes[h.manifest.GenerationID] = MaxGenerationPlanBytes
				}
				h.repo.mu.Unlock()
				out, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
				expectError(t, err, ErrResourceLimit)
				if h.sdk.upserts.Load() != 0 || out.State.Plan != nil {
					t.Fatal("capacity rejection performed write")
				}
			case "generation_count":
				for i := 1; i < MaxManagedGenerations; i++ {
					m := copyManifest(h.manifest)
					m.GenerationID = fmt.Sprintf("cap-%d", i)
					m.Collection = fmt.Sprintf("cap_%d", i)
					if _, err := h.repo.Register(context.Background(), m); err != nil {
						t.Fatal(err)
					}
				}
				m := copyManifest(h.manifest)
				m.GenerationID = "cap-overflow"
				m.Collection = "cap_overflow"
				_, err := h.repo.Register(context.Background(), m)
				expectError(t, err, ErrResourceLimit)
			case "manifest_chunks":
				m := copyManifest(h.manifest)
				m.GenerationID = "capacity"
				m.Collection = "capacity"
				m.Documents = nil
				m.RequiredDocuments = nil
				for d := 0; d < 3; d++ {
					a := cloneApproval(h.manifest.Documents[0])
					a.Document.DocumentID = domain.DocumentID(fmt.Sprintf("%064x", d+1))
					a.ChunkIDs = nil
					for i := 0; i < 3000; i++ {
						a.ChunkIDs = append(a.ChunkIDs, domain.ChunkID(fmt.Sprintf("%064x", d*3000+i+1)))
					}
					m.Documents = append(m.Documents, a)
					m.RequiredDocuments = append(m.RequiredDocuments, a.Document.DocumentID)
				}
				_, err := h.repo.Register(context.Background(), m)
				expectError(t, err, ErrResourceLimit)
			}
		})
	}
	h := newManagedHarness(t)
	id := taskID(t, h.manifest)
	pending, err := h.repo.Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.repo.Change(context.Background(), r1Command(pending, Acquire, strings.Repeat("a", 64)))
	if err != nil {
		t.Fatal(err)
	}
	released, err := h.repo.Change(context.Background(), taskChange(first, ReleaseWriter))
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.repo.Change(context.Background(), r1Command(released, Acquire, strings.Repeat("b", 64)))
	if err != nil {
		t.Fatal(err)
	}
	stale := ManagedResult{State: second, StateKnown: true, ExecutionToken: first.Executor, AttemptID: first.AttemptID}
	_, err = h.svc.fail(context.Background(), stale, ErrCAS)
	expectError(t, err, ErrCAS)
	current, err := h.repo.Task(context.Background(), id)
	if err != nil || !current.Running || current.Executor != second.Executor {
		t.Fatal("obsolete operation released the new executor")
	}
}

func TestManagedContextPropagationApprovalAndReplaysAudit(t *testing.T) {
	h := newManagedHarness(t)
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), testContextKey{}, "managed"), time.Minute)
	defer cancel()
	check := func(c context.Context) {
		if c.Value(testContextKey{}) != "managed" {
			t.Error("value lost")
		}
		want, _ := ctx.Deadline()
		got, ok := c.Deadline()
		if !ok || want != got {
			t.Error("deadline lost")
		}
	}
	provider := h.svc.embed
	h.svc.embed = embedFunc(func(c context.Context, ts []string) ([][]float64, error) { check(c); return provider.Embed(c, ts) })
	h.svc.approval = approvalFunc(func(c context.Context, a DocumentApproval) error { check(c); return nil })
	h.sdk.before = func(c context.Context, _ int, _ []StoredRecord) error { check(c); return nil }
	h.svc.verify = verifyFunc(func(c context.Context, target VerificationTarget) (StorageSnapshot, error) {
		check(c)
		return h.sdk.Snapshot(c, target)
	})
	out, err := h.svc.Import(ctx, h.manifest.GenerationID, h.bundle)
	if err != nil || out.State.Status != Verified {
		t.Fatal(err)
	}
	g, err := h.svc.VerifyGeneration(ctx, h.manifest.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	p := PublishRequest{h.manifest.GenerationID, g.Version, ActiveGeneration{}, g.Proof}
	if _, err := h.svc.Publish(ctx, p); err != nil {
		t.Fatal(err)
	}
	// Idempotent repository paths must audit before returning an old receipt.
	h.repo.mu.Lock()
	task := h.repo.tasks[out.State.ImportID]
	task.Plan.Records[0].Vector[0] += 1
	h.repo.tasks[out.State.ImportID] = task
	h.repo.mu.Unlock()
	_, err = h.repo.Publish(context.Background(), p)
	expectError(t, err, ErrPlan)
	_, err = h.repo.Seal(context.Background(), p.GenerationID, g.Version, g.Proof)
	expectError(t, err, ErrPlan)
	h = newManagedHarness(t)
	once := true
	h.sdk.before = func(context.Context, int, []StoredRecord) error {
		if once {
			once = false
			return errors.New("PRIVATE_MARKER")
		}
		return nil
	}
	o, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	if err == nil {
		t.Fatal("expected interrupted import")
	}
	writes := h.sdk.upserts.Load()
	h.svc.approval = approvalFunc(func(context.Context, DocumentApproval) error { return errors.New("PRIVATE_MARKER approval revoked") })
	_, err = h.svc.Recover(context.Background(), o.State.ImportID, true)
	expectError(t, err, ErrAuthorization)
	if h.sdk.upserts.Load() != writes {
		t.Fatal("revoked task recovered")
	}
	_, err = h.svc.VerifyGeneration(context.Background(), h.manifest.GenerationID)
	expectError(t, err, ErrAuthorization)
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	_, err = h.svc.Recover(expired, o.State.ImportID, true)
	expectError(t, err, context.DeadlineExceeded)
}
