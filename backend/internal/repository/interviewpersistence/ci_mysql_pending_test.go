//go:build integration

package interviewpersistence_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

func ciPending(t *testing.T, second bool, status repo.DeliveryStatus) (*ciHarness, int32, repo.CommandMeta, repo.DeliveryCommand) {
	t.Helper()
	d := ciDB(t, true)
	k := ciParent(t, d.db, 0)
	r, e := repo.New(d.db, 15*time.Second)
	r = ok(t, r, e)
	w, o := &workflowStub{mode: "incorrect"}, &observerStub{}
	s, e := svc.New(r, w, o)
	s = ok(t, s, e)
	x := &ciHarness{combined: &combined{r: r, s: s, w: w, o: o, k: k}, database: d, db: d.db}
	total := int32(1)
	if second {
		total = 2
	}
	_, e = s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: total, FollowUpLimit: 2})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, "question-1", "Topic-A")
	if e != nil {
		t.Fatal(e)
	}
	index, text := int32(1), "question-1"
	if second {
		x.publish(t, 1)
		x.save(t, 1, text)
		v := x.assess(t, 1)
		index = 2
		text = v.Draft.QuestionText
	}
	m := repo.CommandMeta{ID: fmt.Sprintf("pending-send-%d", index), ExpectedVersion: x.load(t).Snapshot.Version}
	c := repo.DeliveryCommand{QuestionIndex: index, AttemptID: "pending-attempt", Status: repo.Sending}
	if status != repo.Prepared {
		v, e := x.r.RecordDelivery(context.Background(), k, m, c)
		v = ok(t, v, e)
		if status != repo.Sending {
			var cause error
			if status != repo.Written {
				cause = errors.New("Mock uncertain/failure")
			}
			_, e = s.RecordDeliveryResult(context.Background(), k, repo.CommandMeta{ID: "pending-result", ExpectedVersion: v.Version}, index, c.AttemptID, status, cause)
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	x.save(t, index, text)
	return x, index, m, c
}
func ciConfirmPending(t *testing.T, x *ciHarness, index int32) (repo.CommandMeta, repo.ConfirmationCommand) {
	t.Helper()
	return repo.CommandMeta{ID: "pending-confirm", ExpectedVersion: x.load(t).Snapshot.Version}, repo.ConfirmationCommand{QuestionIndex: index, AttemptID: "pending-attempt", EventID: "pending-published", Basis: "server_write_accepted", Reference: "Mock original Written evidence", Reason: "explicit existing protocol confirmation"}
}
func TestCIMySQLPendingRecovery(t *testing.T) {
	for _, second := range []bool{false, true} {
		for _, status := range []repo.DeliveryStatus{repo.Sending, repo.Written, repo.Uncertain} {
			t.Run(fmt.Sprintf("second=%t/%s", second, status), func(t *testing.T) {
				x, index, sm, sc := ciPending(t, second, status)
				r2, e := repo.New(x.database.reopen(t), 15*time.Second)
				r2 = ok(t, r2, e)
				l, e := r2.LoadOwned(context.Background(), x.k)
				l = ok(t, l, e)
				if len(l.PendingDialogues) != 1 || len(l.Sources.Dialogues) != int(index-1) || l.State.Published != index-1 || l.PendingDialogues[0].Dialogue.Scope != x.k || l.PendingDialogues[0].DeliveryStatus != status || l.PendingDialogues[0].PrepareCommandID == "" {
					t.Fatal("invalid pending provenance")
				}
				original := l.PendingDialogues[0].Dialogue
				calls := x.w.calls
				if _, e = x.s.Start(context.Background(), x.request(index)); !errors.Is(e, repo.ErrPublicationUncertain) || x.w.calls != calls {
					t.Fatal("pending reached model", e)
				}
				if _, e = x.r.LoadReadyBundle(context.Background(), x.k); !errors.Is(e, repo.ErrPublicationUncertain) {
					t.Fatal("pending report ready", e)
				}
				if _, e = x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "premature-end", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "early-ended", Reason: "pending cannot disappear", Unanswered: []int32{}}); !errors.Is(e, repo.ErrPublicationUncertain) {
					t.Fatal("pending finalized", e)
				}
				if _, e = x.r.RecordDelivery(context.Background(), x.k, sm, sc); e != nil {
					t.Fatal("healthy old sending replay rejected", e)
				}
				if _, e = x.r.CreateOwnedForReport(context.Background(), x.k, repo.CreateCommand{CommandID: "create", TotalLimit: index, FollowUpLimit: 2}); e != nil {
					t.Fatal("healthy create replay with pending rejected", e)
				}
				cm, cc := ciConfirmPending(t, x, index)
				if status == repo.Written && second {
					ciSQL(t, x.db, "CREATE TRIGGER cib_confirm_failure BEFORE UPDATE ON interview_state_sessions FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='CI-B confirm rollback'")
					if _, err := r2.ConfirmPublication(context.Background(), x.k, cm, cc); !errors.Is(err, repo.ErrStorage) {
						t.Fatal("expected controlled real confirm rollback", err)
					}
					ciSQL(t, x.db, "DROP TRIGGER cib_confirm_failure")
					recovered := x.load(t)
					if len(recovered.PendingDialogues) != 1 || recovered.Snapshot.Version != l.Snapshot.Version || recovered.State.Published != index-1 {
						t.Fatal("failed confirmation changed pending or budget")
					}
				}
				v, e := r2.ConfirmPublication(context.Background(), x.k, cm, cc)
				if status != repo.Written {
					if !errors.Is(e, repo.ErrPublicationUncertain) {
						t.Fatal("untrusted publication confirmed", e)
					}
					if ciCount(t, x.db, "interview_dialogues") != int64(index) {
						t.Fatal("raw answer lost")
					}
					if status == repo.Uncertain {
						if _, err := x.s.RecordDeliveryResult(context.Background(), x.k, repo.CommandMeta{ID: "cannot-rewrite-uncertain", ExpectedVersion: l.Snapshot.Version}, index, "pending-attempt", repo.Written, nil); !errors.Is(err, repo.ErrPublicationUncertain) {
							t.Fatal("uncertain window rewritten", err)
						}
						return
					}
					// A caller's NEW explicit Written result for the same actual
					// Sending attempt is required; no automatic success is inferred.
					_, err := x.s.RecordDeliveryResult(context.Background(), x.k, repo.CommandMeta{ID: "explicit-written", ExpectedVersion: l.Snapshot.Version}, index, "pending-attempt", repo.Written, nil)
					if err != nil {
						t.Fatal(err)
					}
					cm, cc = ciConfirmPending(t, x, index)
					v, e = r2.ConfirmPublication(context.Background(), x.k, cm, cc)
				}
				v = ok(t, v, e)
				again, e := x.r.ConfirmPublication(context.Background(), x.k, cm, cc)
				again = ok(t, again, e)
				if !reflect.DeepEqual(v, again) {
					t.Fatal("duplicate confirmation changed receipt")
				}
				after := x.load(t)
				if len(after.PendingDialogues) != 0 || len(after.Sources.Dialogues) != int(index) || after.Sources.Dialogues[index-1] != original || after.State.Published != index {
					t.Fatal("confirmation lost original answer")
				}
				if second && after.State.Topics["Topic-A"].FollowUpsUsed != 1 {
					t.Fatal("followup not consumed exactly once")
				}
				x.w.mode = "correct"
				if second {
					x.o.kind = interviewstate.Corrected
				}
				x.assess(t, index)
				x.finish(t)
			})
		}
	}
}
func TestCIMySQLPendingInvalidSources(t *testing.T) {
	for _, name := range []string{"prepared", "send_failed", "wrong_index", "wrong_question", "wrong_session", "wrong_user", "canonical_pin", "illegal_run"} {
		t.Run(name, func(t *testing.T) {
			status := repo.Written
			if name == "prepared" {
				status = repo.Prepared
			}
			if name == "send_failed" {
				status = repo.SendFailed
			}
			x, index, _, _ := ciPending(t, true, status)
			owner := x.k
			switch name {
			case "wrong_index":
				ciSQL(t, x.db, "UPDATE interview_dialogues SET question_index=? WHERE report_id=? AND question_index=?", index+1, x.k.ReportID, index)
			case "wrong_question":
				ciSQL(t, x.db, "UPDATE interview_dialogues SET question='unrelated question' WHERE report_id=? AND question_index=?", x.k.ReportID, index)
			case "wrong_session":
				owner.SessionID += "-wrong"
			case "wrong_user":
				owner.UserID++
			case "canonical_pin":
				l := x.load(t)
				pin := l.Snapshot.CanonicalRuns[0]
				ciSQL(t, x.db, "UPDATE interview_question_publications SET canonical_run_id=?,canonical_attempt_id=?,canonical_content_hash=? WHERE session_id=? AND question_index=?", pin.RunID, pin.AttemptID, pin.ContentHash, x.k.SessionID, index)
			case "illegal_run":
				l := x.load(t)
				v := model.InterviewAssessmentRun{UserID: x.k.UserID, SessionID: x.k.SessionID, ReportID: x.k.ReportID, QuestionIndex: index, DialogueID: l.PendingDialogues[0].Dialogue.ID, AttemptID: "forged-incomplete", SchemaVersion: 1, AppliedVersion: l.Snapshot.Version, RecordedAt: time.Now().UTC()}
				if e := x.db.Create(&v).Error; e != nil {
					t.Fatal(e)
				}
			}
			if _, e := x.r.LoadOwned(context.Background(), owner); e == nil {
				t.Fatal("invalid pending source accepted")
			}
		})
	}
}
func TestCIMySQLPendingConfirmRace(t *testing.T) {
	x, index, _, _ := ciPending(t, true, repo.Written)
	before := x.load(t)
	m, c := ciConfirmPending(t, x, index)
	r2, e := repo.New(x.database.reopen(t), 15*time.Second)
	r2 = ok(t, r2, e)
	ready, start := make(chan struct{}, 2), make(chan struct{})
	done := make(chan error, 2)
	go func() {
		ready <- struct{}{}
		<-start
		_, e := x.r.ConfirmPublication(context.Background(), x.k, m, c)
		done <- e
	}()
	go func() {
		ready <- struct{}{}
		<-start
		l, e := r2.LoadOwned(context.Background(), x.k)
		if e == nil {
			switch l.State.Published {
			case index - 1:
				if len(l.PendingDialogues) != 1 || l.State.Topics["Topic-A"].FollowUpsUsed != 0 {
					e = errors.New("mixed old snapshot")
				}
			case index:
				if len(l.PendingDialogues) != 0 || l.State.Topics["Topic-A"].FollowUpsUsed != 1 {
					e = errors.New("mixed new snapshot")
				}
			default:
				e = errors.New("invalid publication count")
			}
		}
		done <- e
	}()
	<-ready
	<-ready
	close(start)
	for i := 0; i < 2; i++ {
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("confirm/read race blocked")
		}
	}
	v, e := r2.ConfirmPublication(context.Background(), x.k, m, c)
	v = ok(t, v, e)
	after := x.load(t)
	if after.State.Published != index || after.State.Topics["Topic-A"].FollowUpsUsed != 1 || v.Version != before.Snapshot.Version+1 || len(after.PendingDialogues) != 0 {
		t.Fatal("confirmation race duplicated side effects")
	}
	t.Log("PASS independent MySQL pools observe consistent pending-before or confirmed-after; repeat confirmation consumes budget once")
}
