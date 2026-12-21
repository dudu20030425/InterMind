package indexing

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestManagedWriteAheadFaultRecovery(t *testing.T) {
	for _, scenario := range []string{"plan_save_before", "plan_save_response_lost", "intent_before", "intent_response_lost", "upsert_not_applied", "upsert_applied_error", "ack_journal_before", "ack_journal_response_lost", "later_batch", "snapshot_failure"} {
		t.Run(scenario, func(t *testing.T) {
			h := newManagedHarness(t)
			once := true
			h.fault.before = func(c TaskChange) error {
				if once && (scenario == "plan_save_before" && c.Kind == SavePlan || scenario == "intent_before" && c.Kind == SetIntent || scenario == "ack_journal_before" && c.Kind == SetAcknowledged) {
					once = false
					return errors.New("PRIVATE_MARKER journal")
				}
				return nil
			}
			h.fault.after = func(c TaskChange) error {
				if once && (scenario == "plan_save_response_lost" && c.Kind == SavePlan || scenario == "intent_response_lost" && c.Kind == SetIntent || scenario == "ack_journal_response_lost" && c.Kind == SetAcknowledged) {
					once = false
					return errors.New("PRIVATE_MARKER response lost")
				}
				return nil
			}
			h.sdk.before = func(_ context.Context, n int, rows []StoredRecord) error {
				state, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, b := range state.Batches {
					if state.Plan.Records[b.Start].ChunkID == rows[0].ChunkID {
						found = b.Status == WriteIntent
					}
				}
				if !found || state.PlanDigest == "" {
					t.Fatal("Upsert before frozen plan and write intent")
				}
				if once && (scenario == "upsert_not_applied" || scenario == "later_batch" && n == 2) {
					once = false
					return errors.New("PRIVATE_MARKER network before effect")
				}
				return nil
			}
			h.sdk.after = func(context.Context, int, []StoredRecord) error {
				if once && scenario == "upsert_applied_error" {
					once = false
					return errors.New("PRIVATE_MARKER response after effect")
				}
				return nil
			}
			if scenario == "snapshot_failure" {
				h.svc.verify = verifyFunc(func(context.Context, VerificationTarget) (StorageSnapshot, error) {
					return StorageSnapshot{}, errors.New("PRIVATE_MARKER verifier")
				})
			}
			out, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
			lost := scenario == "plan_save_response_lost" || scenario == "intent_response_lost" || scenario == "ack_journal_response_lost"
			if lost {
				if err != nil || out.State.Status != Verified {
					t.Fatal("committed response loss was not resolved", err)
				}
				return
			}
			if err == nil {
				t.Fatal("fault did not fail")
			}
			if errors.Is(err, context.Canceled) {
				t.Fatal("unexpected cancellation")
			}
			if out.State.Running || !out.StateKnown {
				t.Fatal("quiescent failure should retain authoritative state", err)
			}
			if _, err := h.svc.VerifyGeneration(context.Background(), h.manifest.GenerationID); err == nil {
				t.Fatal("incomplete generation became ready")
			}
			t.Logf("FAULT %s status=%s batches=%+v upserts=%d vectors=%d localSDK=%v", scenario, out.State.Status, out.State.Batches, h.sdk.upserts.Load(), h.embedCalls.Load(), out.SDKConfirmedBatches)
			if scenario == "plan_save_before" {
				if out.State.Plan != nil || h.sdk.upserts.Load() != 0 {
					t.Fatal("unfrozen plan reached writer")
				}
				h.importOK(t)
				return
			}
			if scenario == "intent_before" && h.sdk.upserts.Load() != 0 {
				t.Fatal("write intent failure still wrote")
			}
			if scenario == "ack_journal_before" && (len(out.SDKConfirmedBatches) != 1 || out.State.Batches[0].Status != WriteIntent) {
				t.Fatal("lost local SDK acknowledgement")
			}
			oldPlan := clonePlan(out.State.Plan)
			oldEmbeddings := h.embedCalls.Load()
			h.svc = h.service(t) // New service, same stateful repository and storage.
			beforeWrites := h.sdk.upserts.Load()
			denied, deniedErr := h.svc.Recover(context.Background(), out.State.ImportID, false)
			if deniedErr == nil {
				if scenario != "snapshot_failure" {
					t.Fatal("missing rows recovered without explicit replay", scenario)
				}
			} else if !errors.Is(deniedErr, ErrRecoveryRequired) {
				t.Fatal("wrong no-replay result", deniedErr)
			}
			if h.sdk.upserts.Load() != beforeWrites {
				t.Fatal("no-replay recovery wrote")
			}
			_ = denied
			result, recoverErr := h.svc.Recover(context.Background(), out.State.ImportID, true)
			if recoverErr != nil || result.State.Status != Verified {
				t.Fatal("explicit recovery failed", recoverErr)
			}
			if h.embedCalls.Load() != oldEmbeddings || !reflect.DeepEqual(result.State.Plan, oldPlan) {
				t.Fatal("recovery regenerated or changed the plan")
			}
			for _, batch := range h.sdk.captured {
				for _, r := range batch {
					found := false
					for _, want := range oldPlan.Records {
						if want.ChunkID == r.ChunkID {
							found = true
							if !recordEqual(r, want) {
								t.Fatal("replayed different frozen bytes/vector")
							}
						}
					}
					if !found {
						t.Fatal("unknown replayed key")
					}
				}
			}
		})
	}
}

func TestManagedCancellationAndExplicitQuiescence(t *testing.T) {
	h := newManagedHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan ManagedResult, 1)
	errs := make(chan error, 1)
	h.sdk.before = func(_ context.Context, n int, _ []StoredRecord) error {
		if n == 1 {
			close(entered)
			<-release
		}
		return nil
	} // ignores ctx until explicit release
	go func() { out, err := h.svc.Import(ctx, h.manifest.GenerationID, h.bundle); done <- out; errs <- err }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not enter")
	}
	cancel()
	id := taskID(t, h.manifest)
	_, err := h.service(t).Recover(context.Background(), id, true)
	expectError(t, err, ErrBusy)
	if h.sdk.upserts.Load() != 1 {
		t.Fatal("timeout caused takeover")
	}
	close(release)
	var out ManagedResult
	select {
	case out = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("call did not return")
	}
	err = <-errs
	expectError(t, err, context.Canceled)
	if len(out.SDKConfirmedBatches) != 1 || !out.State.Running {
		t.Fatal("cancellation erased active/ack state")
	}
	_, err = h.svc.Recover(context.Background(), id, true)
	expectError(t, err, ErrBusy)
	_, err = h.svc.ConfirmStopped(context.Background(), id, out.AttemptID, out.State.Executor+1)
	expectError(t, err, ErrCAS)
	if _, err = h.service(t).ConfirmStopped(context.Background(), id, out.AttemptID, out.State.Executor); err != nil {
		t.Fatal(err)
	}
	recovered, err := h.service(t).Recover(context.Background(), id, true)
	if err != nil || recovered.State.Status != Verified {
		t.Fatal(err)
	}
	if h.embedCalls.Load() != 3 {
		t.Fatal("recovery called embedding")
	}
	t.Log("CANCELLATION: active writer retained after deadline/cancel; no takeover; explicit post-return stopped assertion then identical-plan recovery")
}

func TestManagedRepositoryUnknownAndPlanCorruption(t *testing.T) {
	h := newManagedHarness(t)
	once := true
	h.fault.after = func(c TaskChange) error {
		if once && c.Kind == SetIntent {
			once = false
			h.fault.readTaskFailures = 1
			return errors.New("PRIVATE_MARKER committed response loss")
		}
		return nil
	}
	out, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	expectError(t, err, ErrJournal)
	if out.StateKnown || h.sdk.upserts.Load() != 0 {
		t.Fatal("unreadable write intention still performed Upsert")
	}
	actual, err := h.repo.Task(context.Background(), out.State.ImportID)
	if err != nil {
		t.Fatal(err)
	}
	if !actual.Running || actual.Batches[0].Status != WriteIntent {
		t.Fatal("authoritative committed intention lost")
	}
	if _, err := h.svc.ConfirmStopped(context.Background(), actual.ImportID, actual.AttemptID, actual.Executor); err != nil {
		t.Fatal(err)
	}
	h.fault.readTaskFailures = 1
	_, err = h.service(t).Recover(context.Background(), actual.ImportID, true)
	expectError(t, err, ErrJournal)
	if h.sdk.upserts.Load() != 0 {
		t.Fatal("failed recovery read wrote")
	}
	if _, err := h.service(t).Recover(context.Background(), actual.ImportID, true); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"vector", "digest", "recomputed_digest", "manifest"} {
		t.Run(mode, func(t *testing.T) {
			h := newManagedHarness(t)
			o := h.importOK(t)
			h.repo.mu.Lock()
			task := h.repo.tasks[o.State.ImportID]
			switch mode {
			case "vector":
				task.Plan.Records[0].Vector[0] += 1
			case "digest":
				task.Plan.Digest = "bad"
			case "recomputed_digest":
				task.Plan.Records[0].Vector[0] += 1
				d, e := planDigest(task.Plan)
				if e != nil {
					t.Fatal(e)
				}
				task.Plan.Digest = d
			case "manifest":
				h.repo.generations[h.manifest.GenerationID].state.Manifest.Profile.ModelRevision = "other-version"
			}
			h.repo.tasks[o.State.ImportID] = task
			h.repo.mu.Unlock()
			_, err := h.service(t).Recover(context.Background(), o.State.ImportID, true)
			expectError(t, err, ErrPlan)
			if h.sdk.upserts.Load() != 3 || h.embedCalls.Load() != 3 {
				t.Fatal("corruption reached side effects")
			}
		})
	}
}
