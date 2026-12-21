package interviewpersistence_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

func offlinePending(t *testing.T, status repo.DeliveryStatus) (*combined, repo.CommandMeta, repo.DeliveryCommand) {
	t.Helper()
	r, store, k := repo.NewOfflineRepository(t)
	w, o := &workflowStub{mode: "correct"}, &observerStub{}
	s, e := svc.New(r, w, o)
	s = ok(t, s, e)
	x := &combined{r: r, store: store, s: s, w: w, o: o, k: k}
	_, e = s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: 1, FollowUpLimit: 2})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, "question-1", "Topic-A")
	if e != nil {
		t.Fatal(e)
	}
	m := repo.CommandMeta{ID: "sending", ExpectedVersion: x.load(t).Snapshot.Version}
	c := repo.DeliveryCommand{QuestionIndex: 1, AttemptID: "attempt", Status: repo.Sending}
	if status != repo.Prepared {
		v, e := r.RecordDelivery(context.Background(), k, m, c)
		v = ok(t, v, e)
		if status != repo.Sending {
			var cause error
			if status != repo.Written {
				cause = errors.New("Mock uncertain/failure")
			}
			_, e = s.RecordDeliveryResult(context.Background(), k, repo.CommandMeta{ID: "result", ExpectedVersion: v.Version}, 1, "attempt", status, cause)
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	store.SaveAnswer(k, 1, "question-1", "claim with conditions")
	return x, m, c
}
func TestPendingRecoveryFencesAndConfirmation(t *testing.T) {
	for _, status := range []repo.DeliveryStatus{repo.Sending, repo.Written, repo.Uncertain} {
		t.Run(string(status), func(t *testing.T) {
			x, m, c := offlinePending(t, status)
			l := x.load(t)
			if len(l.PendingDialogues) != 1 || len(l.Sources.Dialogues) != 0 || l.State.Published != 0 || l.PendingDialogues[0].PrepareCommandID != "initial" || l.PendingDialogues[0].DeliveryStatus != status {
				t.Fatal("pending source not separated")
			}
			calls := x.w.calls
			if _, e := x.s.Start(context.Background(), x.request(1)); !errors.Is(e, repo.ErrPublicationUncertain) || x.w.calls != calls {
				t.Fatal("pending reached Workflow", e)
			}
			if _, e := x.r.LoadReadyBundle(context.Background(), x.k); !errors.Is(e, repo.ErrPublicationUncertain) {
				t.Fatal("pending became ready", e)
			}
			if _, e := x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "end", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "ended", Reason: "stop", Unanswered: []int32{}}); !errors.Is(e, repo.ErrPublicationUncertain) {
				t.Fatal(e)
			}
			if _, e := x.r.RecordDelivery(context.Background(), x.k, m, c); e != nil {
				t.Fatal("healthy historical sending retry rejected", e)
			}
			if _, e := x.r.CreateOwnedForReport(context.Background(), x.k, repo.CreateCommand{CommandID: "create", TotalLimit: 1, FollowUpLimit: 2}); e != nil {
				t.Fatal("healthy create retry with pending rejected", e)
			}
			cm := repo.CommandMeta{ID: "confirm", ExpectedVersion: l.Snapshot.Version}
			command := repo.ConfirmationCommand{QuestionIndex: 1, AttemptID: "attempt", EventID: "published", Basis: "server_write_accepted", Reference: "Mock actual written attempt", Reason: "explicit confirm"}
			v, e := x.r.ConfirmPublication(context.Background(), x.k, cm, command)
			if status != repo.Written {
				if !errors.Is(e, repo.ErrPublicationUncertain) {
					t.Fatal("untrusted send confirmed", e)
				}
				return
			}
			v = ok(t, v, e)
			again, e := x.r.ConfirmPublication(context.Background(), x.k, cm, command)
			again = ok(t, again, e)
			if !reflect.DeepEqual(v, again) {
				t.Fatal("duplicate confirm changed receipt")
			}
			after := x.load(t)
			if len(after.PendingDialogues) != 0 || len(after.Sources.Dialogues) != 1 || after.Sources.Dialogues[0].ID != l.PendingDialogues[0].Dialogue.ID || after.State.Published != 1 {
				t.Fatal("original source not promoted once")
			}
			x.assess(t, 1)
		})
	}
}
func TestPendingRejectsUnsentAndCorruptOrigin(t *testing.T) {
	for _, status := range []repo.DeliveryStatus{repo.Prepared, repo.SendFailed} {
		t.Run(string(status), func(t *testing.T) {
			x, _, _ := offlinePending(t, status)
			if _, e := x.r.LoadOwned(context.Background(), x.k); !errors.Is(e, repo.ErrCorruptState) {
				t.Fatal("unsent/failed answer accepted", e)
			}
		})
	}
	x, _, _ := offlinePending(t, repo.Written)
	x.store.SetValue("interview_dialogues", 0, "question", "wrong question")
	if _, e := x.r.LoadOwned(context.Background(), x.k); !errors.Is(e, repo.ErrCorruptState) {
		t.Fatal("pending question hash mismatch accepted", e)
	}
}
