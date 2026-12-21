package fact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func verificationTasksOf(r VerificationReservation, kind VerificationTaskKind) []VerificationTask {
	result := []VerificationTask{}
	for _, task := range r.Tasks {
		if task.Kind == kind {
			result = append(result, task)
		}
	}
	return result
}

func verificationAwaitSignal(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal("channel barrier timed out")
	}
}

func verificationAwaitError(t *testing.T, c <-chan error) error {
	t.Helper()
	select {
	case err := <-c:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not exit")
		return nil
	}
}

type verificationHeldTask struct {
	stop func()
	done chan error
	ctx  context.Context
}

func verificationHoldTask(t *testing.T, l *VerificationBudgetLedger, r VerificationReservation, task VerificationTask, ctx context.Context) verificationHeldTask {
	t.Helper()
	started, release := make(chan struct{}), make(chan struct{})
	seen := make(chan context.Context, 1)
	done := make(chan error, 1)
	var once sync.Once
	stop := func() { once.Do(func() { close(release) }) }
	t.Cleanup(stop)
	go func() {
		done <- l.RunReserved(ctx, r.ID, task.ID, func(exec context.Context) error {
			// Reenter a read method to prove the callback does not hold the ledger mutex.
			l.Snapshot()
			seen <- exec
			close(started)
			<-release
			return nil
		})
	}()
	verificationAwaitSignal(t, started)
	return verificationHeldTask{stop, done, <-seen}
}

func verificationTaskState(t *testing.T, l *VerificationBudgetLedger, r VerificationReservation, task VerificationTask, want VerificationTaskState) {
	t.Helper()
	view, err := l.Task(r.ID, task.ID)
	if err != nil || view.State != want {
		t.Fatal("live task state", view, err, want)
	}
}

type verificationReentrantError struct {
	ledger *VerificationBudgetLedger
	target error
}

func (e *verificationReentrantError) Error() string { return "mock reentrant error" }
func (e *verificationReentrantError) Is(target error) bool {
	e.ledger.Snapshot()
	return target == e.target
}

func TestVerificationExecutionOnceAndIdentity(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rule")
	l, _ := verificationTestLedger(t, answer, req)
	p := verificationTestProposal(t, l)
	r := verificationTestReserve(t, l, "once", p)
	task := r.Tasks[0]
	start := make(chan struct{})
	out := make(chan error, 8)
	var calls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out <- l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { calls.Add(1); return nil })
		}()
	}
	close(start)
	wg.Wait()
	close(out)
	success, rejected := 0, 0
	for err := range out {
		if err == nil {
			success++
		} else if errors.Is(err, ErrVerificationTask) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || rejected != 7 || calls.Load() != 1 {
		t.Fatal("duplicate execution", success, rejected, calls.Load())
	}
	verificationTaskState(t, l, r, task, VerificationSucceeded)
	replay, err := l.Reserve(context.Background(), "once", p)
	if err != nil || !reflect.DeepEqual(replay, r) {
		t.Fatal("replay changed receipt", err)
	}
	if err = l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { calls.Add(1); return nil }); !errors.Is(err, ErrVerificationTask) || calls.Load() != 1 {
		t.Fatal("replay re-armed execution", err)
	}
	other, _ := verificationTestLedger(t, answer, req)
	otherR := verificationTestReserve(t, other, "other", verificationTestProposal(t, other))
	for _, tc := range []struct {
		name     string
		ledger   *VerificationBudgetLedger
		rid, tid string
	}{
		{"unreserved", l, r.ID, "unknown-task"}, {"wrong_reservation", l, "wrong-reservation", task.ID}, {"cross_ledger", other, r.ID, task.ID}, {"foreign_task", l, otherR.ID, otherR.Tasks[0].ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.ledger.RunReserved(context.Background(), tc.rid, tc.tid, func(context.Context) error { calls.Add(1); return nil }); !errors.Is(err, ErrVerificationTask) {
				t.Fatal(err)
			}
			if _, err := tc.ledger.Task(tc.rid, tc.tid); !errors.Is(err, ErrVerificationTask) {
				t.Fatal("foreign task query accepted", err)
			}
		})
	}
	verificationLedgerInvariant(t, l)
	verificationLedgerInvariant(t, other)
	t.Logf("EXECUTION_ONCE callbacks=%d successful_claims=%d duplicate_rejections=%d replay_rearms=false state=succeeded", calls.Load(), success, rejected)
}

func TestVerificationExecutionFailureNoRefund(t *testing.T) {
	for _, name := range []string{"error", "rule_error", "rule_panic", "error_is_reentrant", "panic", "panic_nil", "cancel_during", "late_select", "late_batch", "batch_panic", "ledger_late"} {
		t.Run(name, func(t *testing.T) {
			fixture := "rag"
			if name == "rule_error" || name == "rule_panic" {
				fixture = "rule"
			}
			answer, req := verificationBudgetFixture(t, fixture)
			l, clock := verificationTestLedger(t, answer, req)
			r := verificationTestReserve(t, l, "failure", verificationTestProposal(t, l))
			task := r.Tasks[0]
			if name == "late_batch" || name == "batch_panic" {
				if err := l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { return nil }); err != nil {
					t.Fatal(err)
				}
				task = verificationTasksOf(r, VerificationEvidenceTask)[0]
			}
			before, rev := l.Snapshot()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls atomic.Int32
			failure := errors.New("mock failure")
			err := l.RunReserved(ctx, r.ID, task.ID, func(context.Context) error {
				calls.Add(1)
				switch name {
				case "error", "rule_error":
					return failure
				case "error_is_reentrant":
					return &verificationReentrantError{ledger: l, target: failure}
				case "panic", "batch_panic", "rule_panic":
					panic("mock panic")
				case "panic_nil":
					panic(nil)
				case "cancel_during":
					cancel()
				case "late_select":
					clock.advance(time.Duration(req.Context.Policy.Budget.SelectMS)*time.Millisecond + time.Millisecond)
				case "late_batch":
					clock.advance(time.Duration(req.Context.Policy.Budget.EvidenceBatchMS)*time.Millisecond + time.Millisecond)
				case "ledger_late":
					clock.advance(time.Duration(req.Context.Budget.RemainingMS)*time.Millisecond + time.Millisecond)
				}
				return nil
			})
			wantErr, wantState := failure, VerificationFailed
			switch name {
			case "panic", "panic_nil", "batch_panic", "rule_panic":
				wantErr = ErrVerificationPanic
			case "cancel_during":
				wantErr, wantState = context.Canceled, VerificationCanceled
			case "late_select", "late_batch", "ledger_late":
				wantErr, wantState = context.DeadlineExceeded, VerificationCanceled
			}
			if !errors.Is(err, wantErr) || calls.Load() != 1 {
				t.Fatal("failure/late result classified as success", err, calls.Load())
			}
			verificationTaskState(t, l, r, task, wantState)
			after, newRev := l.Snapshot()
			if !verificationSameCharges(before, after) || rev != newRev {
				t.Fatal("failure refunded or revised charges", before, after)
			}
			if err := l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { calls.Add(1); return nil }); !errors.Is(err, ErrVerificationTask) || calls.Load() != 1 {
				t.Fatal("failed task retried", err)
			}
			verificationLedgerInvariant(t, l)
			t.Logf("EXECUTION_FAILURE case=%s error=%v state=%s callbacks=%d charges_unchanged=true revision=%d", name, err, wantState, calls.Load(), newRev)
		})
	}
}

func TestVerificationExecutionSlotsAndDependencies(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag", "rag", "rag", "rag")
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "slots", verificationTestProposal(t, l))
	selects, batches := verificationTasksOf(r, VerificationSelectTask), verificationTasksOf(r, VerificationEvidenceTask)
	var forbidden atomic.Int32
	if err := l.RunReserved(context.Background(), r.ID, batches[0].ID, func(context.Context) error { forbidden.Add(1); return nil }); !errors.Is(err, ErrVerificationDependency) {
		t.Fatal("analysis started before selects", err)
	}
	a := verificationHoldTask(t, l, r, selects[0], context.Background())
	b := verificationHoldTask(t, l, r, selects[1], context.Background())
	if err := l.RunReserved(context.Background(), r.ID, selects[2].ID, func(context.Context) error { forbidden.Add(1); return nil }); !errors.Is(err, ErrVerificationBusy) {
		t.Fatal("third Select started", err)
	}
	verificationTaskState(t, l, r, selects[2], VerificationReserved)
	verificationLedgerInvariant(t, l)
	a.stop()
	if err := verificationAwaitError(t, a.done); err != nil {
		t.Fatal(err)
	}
	for _, task := range selects[2:] {
		if err := l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { return nil }); err != nil {
			t.Fatal("slot retry lost permission", err)
		}
	}
	if err := l.RunReserved(context.Background(), r.ID, batches[0].ID, func(context.Context) error { forbidden.Add(1); return nil }); !errors.Is(err, ErrVerificationDependency) {
		t.Fatal("unfinished second select ignored", err)
	}
	b.stop()
	if err := verificationAwaitError(t, b.done); err != nil {
		t.Fatal(err)
	}
	analysis := verificationHoldTask(t, l, r, batches[0], context.Background())
	if err := l.RunReserved(context.Background(), r.ID, batches[1].ID, func(context.Context) error { forbidden.Add(1); return nil }); !errors.Is(err, ErrVerificationBusy) {
		t.Fatal("second analysis started", err)
	}
	verificationTaskState(t, l, r, batches[1], VerificationReserved)
	analysis.stop()
	if err := verificationAwaitError(t, analysis.done); err != nil {
		t.Fatal(err)
	}
	if err := l.RunReserved(context.Background(), r.ID, batches[1].ID, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if forbidden.Load() != 0 {
		t.Fatal("rejected callback actually ran", forbidden.Load())
	}
	verificationLedgerInvariant(t, l)
	for _, task := range r.Tasks {
		verificationTaskState(t, l, r, task, VerificationSucceeded)
	}
	t.Log("EXECUTION_SLOTS select_running_peak=2 evidence_running_peak=1 rejected_callbacks=0 busy_tasks_remained_reserved=true final_slots=0 all_select_dependencies_terminal=true")
}

func TestVerificationExecutionNoncooperativeSlotRetention(t *testing.T) {
	for _, name := range []string{"caller_cancel", "stage_expiry"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rag", "rag", "rag", "rag")
			l, clock := verificationTestLedger(t, answer, req)
			r := verificationTestReserve(t, l, "held", verificationTestProposal(t, l))
			tasks := verificationTasksOf(r, VerificationSelectTask)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := verificationHoldTask(t, l, r, tasks[0], ctx)
			b := verificationHoldTask(t, l, r, tasks[1], context.Background())
			before, rev := l.Snapshot()
			if name == "caller_cancel" {
				cancel()
				if !errors.Is(a.ctx.Err(), context.Canceled) {
					t.Fatal("callback did not get cancellation")
				}
			} else {
				clock.advance(time.Duration(req.Context.Policy.Budget.SelectMS)*time.Millisecond + time.Millisecond)
				d, _ := a.ctx.Deadline()
				if clock.now().Before(d) {
					t.Fatal("test clock did not cross phase deadline")
				}
			}
			verificationTaskState(t, l, r, tasks[0], VerificationRunning)
			var calls atomic.Int32
			if err := l.RunReserved(context.Background(), r.ID, tasks[2].ID, func(context.Context) error { calls.Add(1); return nil }); !errors.Is(err, ErrVerificationBusy) || calls.Load() != 0 {
				t.Fatal("slot released while callback still running", err)
			}
			verificationTaskState(t, l, r, tasks[2], VerificationReserved)
			a.stop()
			err := verificationAwaitError(t, a.done)
			want := context.Canceled
			if name == "stage_expiry" {
				want = context.DeadlineExceeded
			}
			if !errors.Is(err, want) {
				t.Fatal("late success accepted", err)
			}
			if err := l.RunReserved(context.Background(), r.ID, tasks[2].ID, func(context.Context) error { calls.Add(1); return nil }); err != nil || calls.Load() != 1 {
				t.Fatal("retained permit not usable after actual exit", err)
			}
			b.stop()
			secondErr := verificationAwaitError(t, b.done)
			if name == "stage_expiry" && !errors.Is(secondErr, context.DeadlineExceeded) || name == "caller_cancel" && secondErr != nil {
				t.Fatal(secondErr)
			}
			after, newRev := l.Snapshot()
			if !verificationSameCharges(before, after) || rev != newRev {
				t.Fatal("cancel/timeout refunded")
			}
			verificationLedgerInvariant(t, l)
			t.Logf("EXECUTION_HELD case=%s before_exit_state=running third_task=busy after_exit_error=%v third_callback_count=%d slots_final=0 charges_unchanged=true revision=%d", name, err, calls.Load(), newRev)
		})
	}
}

func TestVerificationExecutionTighteningAndInstanceScope(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag", "rag")
	req.Context.Policy.Budget.ConcurrentSelects = 1
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "limit-one", verificationTestProposal(t, l))
	tasks := verificationTasksOf(r, VerificationSelectTask)
	hold := verificationHoldTask(t, l, r, tasks[0], context.Background())
	if err := l.RunReserved(context.Background(), r.ID, tasks[1].ID, func(context.Context) error { return nil }); !errors.Is(err, ErrVerificationBusy) {
		t.Fatal("tightened limit ignored", err)
	}
	other, _ := verificationTestLedger(t, answer, req)
	otherR := verificationTestReserve(t, other, "independent", verificationTestProposal(t, other))
	otherTask := verificationTasksOf(otherR, VerificationSelectTask)[0]
	if err := other.RunReserved(context.Background(), otherR.ID, otherTask.ID, func(context.Context) error { return nil }); err != nil {
		t.Fatal("ledger used a global execution slot", err)
	}
	hold.stop()
	if err := verificationAwaitError(t, hold.done); err != nil {
		t.Fatal(err)
	}
	if err := l.RunReserved(context.Background(), r.ID, tasks[1].ID, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	verificationLedgerInvariant(t, l)
	verificationLedgerInvariant(t, other)
	t.Log("EXECUTION_SCOPE ConcurrentSelects=1 respected; two ledger instances of the same fixture remain independent, requiring authoritative Attempt lifecycle integration")
}

func TestVerificationExecutionDeadlineContexts(t *testing.T) {
	for _, kind := range []VerificationTaskKind{VerificationRuleTask, VerificationSelectTask, VerificationEvidenceTask} {
		t.Run(string(kind), func(t *testing.T) {
			fixture := "rag"
			if kind == VerificationRuleTask {
				fixture = "rule"
			}
			answer, req := verificationBudgetFixture(t, fixture)
			l, clock := verificationTestLedger(t, answer, req)
			r := verificationTestReserve(t, l, "deadline", verificationTestProposal(t, l))
			if kind == VerificationEvidenceTask {
				task := verificationTasksOf(r, VerificationSelectTask)[0]
				if err := l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			task := verificationTasksOf(r, kind)[0]
			expected := l.deadline
			if kind == VerificationSelectTask {
				expected = clock.now().Add(time.Duration(req.Context.Policy.Budget.SelectMS) * time.Millisecond)
			}
			if kind == VerificationEvidenceTask {
				expected = clock.now().Add(time.Duration(req.Context.Policy.Budget.EvidenceBatchMS) * time.Millisecond)
			}
			if err := l.RunReserved(context.Background(), r.ID, task.ID, func(ctx context.Context) error {
				d, ok := ctx.Deadline()
				if !ok || !d.Equal(expected) {
					return fmt.Errorf("wrong stage deadline %v want %v", d, expected)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	answer, req := verificationBudgetFixture(t, "rag")
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "caller-deadline", verificationTestProposal(t, l))
	task := verificationTasksOf(r, VerificationSelectTask)[0]
	caller, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Second))
	defer cancel()
	expected, _ := caller.Deadline()
	if err := l.RunReserved(caller, r.ID, task.ID, func(ctx context.Context) error {
		d, _ := ctx.Deadline()
		if !d.Equal(expected) {
			return errors.New("caller deadline not selected")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVerificationExecutionContextAndParentLifetime(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rule")
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "ctx", verificationTestProposal(t, l))
	task := r.Tasks[0]
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for _, ctx := range []context.Context{nil, canceled, expired} {
		if err := l.RunReserved(ctx, r.ID, task.ID, func(context.Context) error { t.Error("invalid-context callback ran"); return nil }); err == nil {
			t.Fatal("invalid ctx accepted")
		}
		verificationTaskState(t, l, r, task, VerificationReserved)
	}
	if err := l.RunReserved(context.Background(), r.ID, task.ID, nil); !errors.Is(err, ErrVerificationBinding) {
		t.Fatal("nil callback accepted", err)
	}
	for _, ctx := range []context.Context{nil, canceled, expired} {
		if ledger, err := NewVerificationBudgetLedger(ctx, answer, req); err == nil || ledger != nil {
			t.Fatal("invalid constructor ctx accepted", err)
		}
	}
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	parentLedger, err := NewVerificationBudgetLedger(parent, answer, req)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parentLedger.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := parentLedger.Reserve(context.Background(), "parent", p)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- parentLedger.RunReserved(context.Background(), receipt.ID, receipt.Tasks[0].ID, func(ctx context.Context) error { close(started); <-ctx.Done(); return nil })
	}()
	verificationAwaitSignal(t, started)
	parentCancel()
	if err := verificationAwaitError(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal("trusted parent cancellation not delivered", err)
	}
	verificationTaskState(t, parentLedger, receipt, receipt.Tasks[0], VerificationCanceled)
	verificationLedgerInvariant(t, parentLedger)
}

func TestVerificationExecutionGoexitCleanup(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag")
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "goexit", verificationTestProposal(t, l))
	task := verificationTasksOf(r, VerificationSelectTask)[0]
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error { runtime.Goexit(); return nil })
	}()
	verificationAwaitSignal(t, done)
	verificationTaskState(t, l, r, task, VerificationFailed)
	verificationLedgerInvariant(t, l)
}

func TestVerificationExecutionTerminalDependenciesAndViews(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag", "rag")
	l, _ := verificationTestLedger(t, answer, req)
	r := verificationTestReserve(t, l, "views", verificationTestProposal(t, l))
	selects, batch := verificationTasksOf(r, VerificationSelectTask), verificationTasksOf(r, VerificationEvidenceTask)[0]
	if err := l.RunReserved(context.Background(), r.ID, selects[0].ID, func(context.Context) error { return errors.New("mock search failure") }); err == nil {
		t.Fatal("mock failure lost")
	}
	if err := l.RunReserved(context.Background(), r.ID, selects[1].ID, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	view, err := l.Task(r.ID, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	view.ClaimIDs[0], view.DependsOn[0], view.Kind = "changed", "changed", VerificationRuleTask
	again, err := l.Task(r.ID, batch.ID)
	if err != nil || again.ClaimIDs[0] != batch.ClaimIDs[0] || again.Kind != VerificationEvidenceTask || again.DependsOn[0] != batch.DependsOn[0] {
		t.Fatal("task view aliases authority", err)
	}
	// Terminal failure is not successful evidence. This layer only enforces the
	// minimum dependency barrier; Stage5.5 decides whether analysis should run.
	if err := l.RunReserved(context.Background(), r.ID, batch.ID, func(context.Context) error { return nil }); err != nil {
		t.Fatal("terminal prerequisite barrier", err)
	}
	verificationLedgerInvariant(t, l)
}
