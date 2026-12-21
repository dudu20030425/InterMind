package indexing

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type r1ChangeRepository struct {
	ImportRepository
	change func(context.Context, TaskChange) (ImportState, error)
}

func (r *r1ChangeRepository) Change(ctx context.Context, c TaskChange) (ImportState, error) {
	return r.change(ctx, c)
}

func TestR1AttemptGenerationAndValidation(t *testing.T) {
	a, err := newAttemptID()
	if err != nil || !digestID(a) {
		t.Fatal("invalid random attempt", err)
	}
	b, err := newAttemptID()
	if err != nil || !digestID(b) || a == b {
		t.Fatal("independent attempt identity reused", err)
	}
	for _, kind := range []ChangeKind{Acquire, AcquireRecovery} {
		for _, mode := range []string{"error", "empty", "short", "uppercase", "nonhex"} {
			t.Run(string(kind)+"/"+mode, func(t *testing.T) {
				h := newManagedHarness(t)
				if kind == AcquireRecovery {
					r1SeedRecovery(t, h)
				}
				id := taskID(t, h.manifest)
				before, err := h.repo.Task(context.Background(), id)
				if err != nil {
					t.Fatal(err)
				}
				h.svc.newAttempt = func() (string, error) {
					switch mode {
					case "error":
						return strings.Repeat("a", 64), errors.New("PRIVATE_MARKER entropy")
					case "empty":
						return "", nil
					case "short":
						return "a", nil
					case "uppercase":
						return strings.Repeat("A", 64), nil
					default:
						return strings.Repeat("x", 64), nil
					}
				}
				var out ManagedResult
				if kind == Acquire {
					out, err = h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
				} else {
					out, err = h.svc.Recover(context.Background(), id, true)
				}
				expectError(t, err, ErrAttemptID)
				after, readErr := h.repo.Task(context.Background(), id)
				if readErr != nil || !reflect.DeepEqual(before, after) || out.ExecutionToken != 0 || out.AttemptID != "" || h.embedCalls.Load() != 0 || h.sdk.upserts.Load() != 0 {
					t.Fatal("invalid entropy reached ownership/backends", readErr)
				}
			})
		}
	}
	h := newManagedHarness(t)
	pending, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("z", 64)} {
		c := TaskChange{Kind: Acquire, ImportID: pending.ImportID, ExpectedVersion: pending.Version, AttemptID: id}
		_, err := h.repo.Change(context.Background(), c)
		expectError(t, err, ErrAttemptID)
	}
}

func TestR1AcquireReceiptLossBelongsToThisAttempt(t *testing.T) {
	for _, kind := range []ChangeKind{Acquire, AcquireRecovery} {
		t.Run(string(kind), func(t *testing.T) {
			h := newManagedHarness(t)
			if kind == AcquireRecovery {
				r1SeedRecovery(t, h)
			}
			var command TaskChange
			acquisitions := 0
			h.fault.after = func(c TaskChange) error {
				if c.Kind == kind {
					acquisitions++
					command = c
					return errors.New("PRIVATE_MARKER committed receipt lost")
				}
				return nil
			}
			var out ManagedResult
			var err error
			if kind == Acquire {
				out, err = h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
			} else {
				out, err = h.svc.Recover(context.Background(), taskID(t, h.manifest), true)
			}
			if err != nil || out.State.Status != Verified || !ownsExecution(out) || out.AttemptID != command.AttemptID || acquisitions != 1 {
				t.Fatal("own exact acquisition was not recovered", err)
			}
			wantEmbeds := int32(3)
			if kind == AcquireRecovery {
				wantEmbeds = 0
			}
			if h.embedCalls.Load() != wantEmbeds || h.sdk.upserts.Load() != 3 {
				t.Fatal("lost receipt duplicated execution")
			}
			embeds, writes := h.embedCalls.Load(), h.sdk.upserts.Load()
			again, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
			if err != nil || again.State.Status != Verified || again.ExecutionToken != 0 || again.AttemptID != "" || acquisitions != 1 || h.embedCalls.Load() != embeds || h.sdk.upserts.Load() != writes {
				t.Fatal("completed task retry acquired/executed again", err)
			}
			t.Logf("OWN_RECEIPT kind=%s attempt=%s executor=%d acquisitions=%d embeds=%d upserts=%d final=%s", kind, out.AttemptID, out.ExecutionToken, acquisitions, h.embedCalls.Load(), h.sdk.upserts.Load(), out.State.Status)
		})
	}
}

func TestR1ForeignAttemptCannotBeAdopted(t *testing.T) {
	for _, mode := range []string{"generic_error", "cas_error", "busy_error", "forged_command_stamp", "success_foreign"} {
		t.Run(mode, func(t *testing.T) {
			h := newManagedHarness(t)
			aID, bID := strings.Repeat("a", 64), strings.Repeat("b", 64)
			r := &r1ChangeRepository{ImportRepository: h.repo}
			r.change = func(ctx context.Context, c TaskChange) (ImportState, error) {
				if c.Kind != Acquire {
					return h.repo.Change(ctx, c)
				}
				winning := c
				winning.AttemptID = aID
				state, err := h.repo.Change(ctx, winning)
				if err != nil {
					return state, err
				}
				if mode == "forged_command_stamp" {
					h.repo.mu.Lock()
					current := h.repo.tasks[c.ImportID]
					current.LastCommand = changeID(c)
					h.repo.tasks[c.ImportID] = current
					h.repo.mu.Unlock()
				}
				if mode == "success_foreign" {
					return state, nil
				}
				if mode == "cas_error" {
					return ImportState{}, ErrCAS
				}
				if mode == "busy_error" {
					return ImportState{}, ErrBusy
				}
				return ImportState{}, errors.New("PRIVATE_MARKER lost other response")
			}
			s, err := NewManagedService(r, h.svc.embed, h.svc.bound, h.svc.verify, h.svc.approval)
			if err != nil {
				t.Fatal(err)
			}
			s.newAttempt = func() (string, error) { return bID, nil }
			out, err := s.Import(context.Background(), h.manifest.GenerationID, h.bundle)
			if err == nil || out.ExecutionToken != 0 || out.AttemptID != bID || out.State.AttemptID != aID || h.embedCalls.Load() != 0 || h.sdk.upserts.Load() != 0 {
				t.Fatal("foreign owner was adopted", err)
			}
			if _, err := s.fail(context.Background(), out, ErrJournal); err == nil {
				t.Fatal("expected failure")
			}
			if _, err := s.ConfirmStopped(context.Background(), out.State.ImportID, bID, out.State.Executor); !errors.Is(err, ErrCAS) {
				t.Fatal("foreign attempt released through ConfirmStopped", err)
			}
			current, err := h.repo.Task(context.Background(), out.State.ImportID)
			if err != nil || !current.Running || current.AttemptID != aID || current.Executor != out.State.Executor {
				t.Fatal("loser released winning execution", err)
			}
			t.Logf("FOREIGN_REJECT mode=%s own=%s state=%s owned-token=%d winner-token=%d embeds=0 upserts=0 running=%v", mode, out.AttemptID, out.State.AttemptID, out.ExecutionToken, current.Executor, current.Running)
		})
	}
}

func TestR1UnknownAcquireRetainsAttemptWithoutSideEffects(t *testing.T) {
	for _, kind := range []ChangeKind{Acquire, AcquireRecovery} {
		for _, mode := range []string{"canceled_error", "canceled_success", "read_failure"} {
			t.Run(string(kind)+"/"+mode, func(t *testing.T) {
				h := newManagedHarness(t)
				if kind == AcquireRecovery {
					r1SeedRecovery(t, h)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var acquisition TaskChange
				r := &r1ChangeRepository{ImportRepository: h.fault}
				r.change = func(c context.Context, cmd TaskChange) (ImportState, error) {
					state, err := h.repo.Change(c, cmd)
					if err != nil || cmd.Kind != kind {
						return state, err
					}
					acquisition = cmd
					if mode == "read_failure" {
						h.fault.readTaskFailures = 1
						return ImportState{}, errors.New("PRIVATE_MARKER no receipt")
					}
					cancel()
					if mode == "canceled_success" {
						return state, nil
					}
					return ImportState{}, errors.New("PRIVATE_MARKER canceled response")
				}
				s, err := NewManagedService(r, h.svc.embed, h.svc.bound, h.svc.verify, h.svc.approval)
				if err != nil {
					t.Fatal(err)
				}
				var out ManagedResult
				if kind == Acquire {
					out, err = s.Import(ctx, h.manifest.GenerationID, h.bundle)
				} else {
					out, err = s.Recover(ctx, taskID(t, h.manifest), true)
				}
				if mode == "read_failure" {
					expectError(t, err, ErrJournal)
				} else {
					expectError(t, err, context.Canceled)
				}
				if !digestID(out.AttemptID) || out.AttemptID != acquisition.AttemptID || h.embedCalls.Load() != 0 || h.sdk.upserts.Load() != 0 {
					t.Fatal("unknown acquisition discarded attempt or executed backend")
				}
				if mode != "canceled_success" && (out.StateKnown || out.ExecutionToken != 0) {
					t.Fatal("unknown response claimed execution")
				}
				actual, err := h.repo.Task(context.Background(), acquisition.ImportID)
				if err != nil || !actual.Running || actual.AttemptID != out.AttemptID {
					t.Fatal("committed acquisition not recoverable", err)
				}
				if mode == "canceled_success" && (!out.StateKnown || out.ExecutionToken != actual.Executor) {
					t.Fatal("positive matching receipt was lost")
				}
				if _, err := s.ConfirmStopped(context.Background(), actual.ImportID, out.AttemptID, actual.Executor); err != nil {
					t.Fatal(err)
				}
				stopped, err := h.repo.Task(context.Background(), actual.ImportID)
				if err != nil || stopped.Running {
					t.Fatal("explicit stopped confirmation failed", err)
				}
				t.Logf("UNKNOWN_ACQUIRE kind=%s mode=%s attempt=%s owned=%d actual=%d state-known=%v embeds=0 upserts=0 stopped=%v", kind, mode, out.AttemptID, out.ExecutionToken, actual.Executor, out.StateKnown, !stopped.Running)
			})
		}
	}
}

func TestR1ExactRepositoryReplayAndMutationBinding(t *testing.T) {
	h := newManagedHarness(t)
	pending, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	command := r1Command(pending, Acquire, a)
	first, err := h.repo.Change(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := h.repo.Change(context.Background(), command)
	if err != nil || !reflect.DeepEqual(first, duplicate) {
		t.Fatal("exact same attempt replay not idempotent", err)
	}
	foreign := command
	foreign.AttemptID = b
	if changeID(foreign) == changeID(command) {
		t.Fatal("AttemptID absent from command identity")
	}
	for _, kind := range []ChangeKind{ReleaseWriter, SavePlan, SetIntent, VerifyImport} {
		c := taskChange(first, kind)
		c.AttemptID = b
		_, err := h.repo.Change(context.Background(), c)
		expectError(t, err, ErrBusy)
	}
	current, err := h.repo.Task(context.Background(), first.ImportID)
	if err != nil || !reflect.DeepEqual(first, current) {
		t.Fatal("foreign commands modified task", err)
	}
	released, err := h.repo.Change(context.Background(), taskChange(first, ReleaseWriter))
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.repo.Change(context.Background(), r1Command(released, Acquire, a))
	expectError(t, err, ErrConflict)
	second, err := h.repo.Change(context.Background(), r1Command(released, Acquire, b))
	if err != nil || second.Executor == first.Executor || second.AttemptID != b {
		t.Fatal("new attempt did not obtain new executor", err)
	}
	_, err = h.repo.Change(context.Background(), taskChange(first, ReleaseWriter))
	expectError(t, err, ErrBusy)
	current, err = h.repo.Task(context.Background(), first.ImportID)
	if err != nil || !current.Running || current.AttemptID != b || current.Executor != second.Executor {
		t.Fatal("old release affected new owner", err)
	}
}
