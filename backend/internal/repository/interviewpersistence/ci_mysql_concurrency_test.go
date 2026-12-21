//go:build integration

package interviewpersistence_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

// Freeze the real Service's unallocated command without running a transaction.
// Both racing calls below then invoke the ACTUAL Repository on distinct pools.
type ciCapture struct {
	repo.Repository
	m repo.CommandMeta
	c repo.EvaluationCommand
}

func (r *ciCapture) CommitEvaluation(_ context.Context, _ repo.OwnerKey, m repo.CommandMeta, c repo.EvaluationCommand) (repo.CommitReceipt, error) {
	r.m = m
	r.c = c
	return repo.CommitReceipt{}, repo.ErrStorage
}
func ciFrozen(t *testing.T, x *ciHarness) (repo.CommandMeta, repo.EvaluationCommand) {
	t.Helper()
	r := &ciCapture{Repository: x.r}
	s, e := svc.New(r, x.w, x.o)
	s = ok(t, s, e)
	op, e := s.Start(context.Background(), x.request(1))
	op = ok(t, op, e)
	_, e = s.Resume(context.Background(), x.k, op)
	if !errors.Is(e, repo.ErrStorage) {
		t.Fatal("command freeze failed", e)
	}
	return r.m, r.c
}

func TestCIMySQLConcurrency(t *testing.T) {
	for _, mode := range []string{"different_commands", "same_command", "conflicting_payload"} {
		t.Run(mode, func(t *testing.T) {
			x := ciHarnessNew(t, 2, 2)
			m, c := ciFrozen(t, x)
			db2 := x.database.reopen(t)
			r2, e := repo.New(db2, 15*time.Second)
			r2 = ok(t, r2, e)
			m2, c2 := m, c
			if mode == "different_commands" {
				m2.ID += "-other"
			}
			if mode == "conflicting_payload" {
				c2.Assessment.AttemptID += "-other"
			}
			ready, start := make(chan struct{}, 2), make(chan struct{})
			type result struct {
				v repo.CommitReceipt
				e error
			}
			out := make(chan result, 2)
			for _, task := range []struct {
				r *repo.MySQL
				m repo.CommandMeta
				c repo.EvaluationCommand
			}{{x.r, m, c}, {r2, m2, c2}} {
				go func(task struct {
					r *repo.MySQL
					m repo.CommandMeta
					c repo.EvaluationCommand
				}) {
					ready <- struct{}{}
					<-start
					v, e := task.r.CommitEvaluation(context.Background(), x.k, task.m, task.c)
					out <- result{v, e}
				}(task)
			}
			<-ready
			<-ready
			close(start)
			a, b := <-out, <-out
			if mode == "same_command" {
				if a.e != nil || b.e != nil || !reflect.DeepEqual(a.v, b.v) {
					t.Fatalf("same command not one receipt: %+v %+v", a, b)
				}
			} else {
				success := 0
				for _, v := range []result{a, b} {
					if v.e == nil {
						success++
					} else {
						want := repo.ErrVersionConflict
						if mode == "conflicting_payload" {
							want = repo.ErrIdempotencyConflict
						}
						if !errors.Is(v.e, want) {
							t.Fatalf("unexpected concurrent error %v", v.e)
						}
					}
				}
				if success != 1 {
					t.Fatal("expected exactly one commit")
				}
			}
			l := x.load(t)
			if len(l.Sources.Runs) != 1 || l.State.Published != 1 || l.State.Topics["Topic-A"].FollowUpsUsed != 0 || l.Sources.Runs[0].RunID == 0 {
				t.Fatal("duplicate run/event/budget")
			}
			_, e = x.r.CommitEvaluation(context.Background(), x.k, repo.CommandMeta{ID: "stale", ExpectedVersion: m.ExpectedVersion}, c)
			if !errors.Is(e, repo.ErrVersionConflict) {
				t.Fatal("stale CAS accepted", e)
			}
			pin := l.Snapshot.CanonicalRuns
			c.Assessment.AttemptID = "replacing-terminal"
			c.Assessment.Decision.BaseVersion = l.Snapshot.Version
			_, e = x.r.CommitEvaluation(context.Background(), x.k, repo.CommandMeta{ID: "replace", ExpectedVersion: l.Snapshot.Version}, c)
			if e == nil {
				t.Fatal("terminal overwritten")
			}
			if !reflect.DeepEqual(pin, x.load(t).Snapshot.CanonicalRuns) {
				t.Fatal("source pin changed")
			}
			t.Logf("PASS %s using independent sql.DB pools; auto RunID=%d", mode, l.Sources.Runs[0].RunID)
		})
	}
}

func TestCIMySQLRollbackAndRetry(t *testing.T) {
	x := ciHarnessNew(t, 3, 2)
	m, c := ciFrozen(t, x)
	before := x.load(t)
	runs, events := ciCount(t, x.db, "interview_assessment_runs"), ciCount(t, x.db, "interview_state_events")
	ciSQL(t, x.db, "CREATE TRIGGER ci_fail_root BEFORE UPDATE ON interview_state_sessions FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ci controlled rollback'")
	_, e := x.r.CommitEvaluation(context.Background(), x.k, m, c)
	if !errors.Is(e, repo.ErrStorage) {
		t.Fatal("expected real SQL transaction failure", e)
	}
	if !reflect.DeepEqual(before, x.load(t)) || ciCount(t, x.db, "interview_assessment_runs") != runs || ciCount(t, x.db, "interview_state_events") != events {
		t.Fatal("InnoDB rollback left partial writes")
	}
	ciSQL(t, x.db, "DROP TRIGGER ci_fail_root")
	receipt, e := x.r.CommitEvaluation(context.Background(), x.k, m, c)
	receipt = ok(t, receipt, e)
	t.Logf("real INSERT auto RunID=%d (rollback gaps permitted)", *receipt.RunID)
	// Prepare failure AFTER committed evaluation: exact operation resumes only prepare.
	y := ciHarnessNew(t, 2, 2)
	op, e := y.s.Start(context.Background(), y.request(1))
	op = ok(t, op, e)
	calls := y.w.calls
	ciSQL(t, y.db, "CREATE TRIGGER ci_fail_prepare BEFORE INSERT ON interview_question_publications FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ci prepare rollback'")
	v, e := y.s.Resume(context.Background(), y.k, op)
	if !errors.Is(e, repo.ErrStorage) || v.EvaluationReceipt == nil || v.PrepareReceipt != nil {
		t.Fatal("expected committed evaluation / failed prepare", e)
	}
	ciSQL(t, y.db, "DROP TRIGGER ci_fail_prepare")
	v, e = y.s.Resume(context.Background(), y.k, op)
	v = ok(t, v, e)
	if !v.Draft.Prepared || y.w.calls != calls || len(y.load(t).Sources.Runs) != 1 {
		t.Fatal("prepare retry reran workflow/evaluation")
	}
	// B: real commit, application hides receipt. This is NOT C: network COMMIT loss.
	z := ciHarnessNew(t, 2, 2)
	fault := &engineFaults{Repository: z.r, unknown: true}
	s, e := svc.New(fault, z.w, z.o)
	s = ok(t, s, e)
	op, e = s.Start(context.Background(), z.request(1))
	op = ok(t, op, e)
	calls = z.w.calls
	_, e = s.Resume(context.Background(), z.k, op)
	if !errors.Is(e, repo.ErrCommitUnknown) {
		t.Fatal(e)
	}
	saved := z.load(t).Sources.Runs[0].RunID
	v, e = s.Resume(context.Background(), z.k, op)
	v = ok(t, v, e)
	if *v.EvaluationReceipt.RunID != saved || z.w.calls != calls {
		t.Fatal("receipt-loss retry duplicated run/model")
	}
	t.Log("PASS A real InnoDB transaction + B application receipt loss; C real network COMMIT uncertainty NOT RUN")
}

func TestCIMySQLLockWait(t *testing.T) {
	x := ciHarnessNew(t, 2, 2)
	m, c := ciFrozen(t, x)
	db2 := x.database.reopen(t)
	r2, e := repo.New(db2, 15*time.Second)
	r2 = ok(t, r2, e)
	tx := x.db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	ciSQL(t, tx, "SELECT id FROM interview_record WHERE id=? FOR UPDATE", x.k.ReportID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() { close(entered); _, e := r2.CommitEvaluation(ctx, x.k, m, c); done <- e }()
	<-entered
	// Verify a REAL InnoDB wait edge, rather than timing inference or a mutex.
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var n int64
		if e := x.db.Raw("SELECT COUNT(*) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON w.REQUESTING_ENGINE_LOCK_ID=l.ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME='interview_record'").Scan(&n).Error; e != nil {
			t.Fatal(e)
		}
		if n > 0 {
			break
		}
		select {
		case e := <-done:
			t.Fatalf("lock request completed before wait edge: %v", e)
		case <-deadline.C:
			t.Fatal("no real parent lock wait observed")
		case <-tick.C:
		}
	}
	// Different owned session advances while the first parent remains locked.
	y := ciHarnessAt(t, x.database, 1, 2)
	y.assess(t, 1)
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("cancellation identity lost: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("context did not interrupt lock wait")
	}
	_ = tx.Rollback().Error
	_, e = r2.CommitEvaluation(context.Background(), x.k, m, c)
	if e != nil {
		t.Fatal("lock release failed", e)
	}
	// Driver 1205 lock timeout on a separate, pinned connection/transaction.
	tx1, tx2 := x.db.Begin(), db2.Begin()
	defer tx1.Rollback()
	defer tx2.Rollback()
	ciSQL(t, tx1, "SELECT id FROM interview_record WHERE id=? FOR UPDATE", x.k.ReportID)
	ciSQL(t, tx2, "SET SESSION innodb_lock_wait_timeout=1")
	e = tx2.Exec("SELECT id FROM interview_record WHERE id=? FOR UPDATE", x.k.ReportID).Error
	if ciErrorCode(e) != 1205 {
		t.Fatalf("expected real lock-wait 1205: %v", e)
	}
	t.Log("PASS parent row wait edge / independent session / context cancel / release / MySQL1205")
}

func TestCIMySQLDeadlock(t *testing.T) {
	d := ciDB(t, true)
	a, b := ciParent(t, d.db, 0), ciParent(t, d.db, 0)
	db2 := d.reopen(t)
	tx1, tx2 := d.db.Begin(), db2.Begin()
	defer tx1.Rollback()
	defer tx2.Rollback()
	ciSQL(t, tx1, "SELECT id FROM interview_record WHERE id=? FOR UPDATE", a.ReportID)
	ciSQL(t, tx2, "SELECT id FROM interview_record WHERE id=? FOR UPDATE", b.ReportID)
	var wg sync.WaitGroup
	wg.Add(2)
	start := make(chan struct{})
	out := make(chan error, 2)
	go func() {
		wg.Done()
		<-start
		e := tx1.Exec("SELECT id FROM interview_record WHERE id=? FOR UPDATE", b.ReportID).Error
		_ = tx1.Rollback().Error
		out <- e
	}()
	go func() {
		wg.Done()
		<-start
		e := tx2.Exec("SELECT id FROM interview_record WHERE id=? FOR UPDATE", a.ReportID).Error
		_ = tx2.Rollback().Error
		out <- e
	}()
	wg.Wait()
	close(start)
	codes := []uint16{}
	for i := 0; i < 2; i++ {
		select {
		case e := <-out:
			codes = append(codes, ciErrorCode(e))
		case <-time.After(10 * time.Second):
			t.Fatal("deadlock detector did not release")
		}
	}
	if !((codes[0] == 1213 && codes[1] == 0) || (codes[1] == 1213 && codes[0] == 0)) {
		t.Fatalf("expected one 1213 victim: %v", codes)
	}
	t.Logf("PASS actual deadlock victim codes=%v; production wrapper separately exercised by lock/rollback tests; no automatic retry added", codes)
}
