//go:build integration

package interviewpersistence_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

// Normative acceptance assertions intentionally FAIL when a known production
// blocker reproduces. Never convert expected defects into a green acceptance.
func TestCIKnownP0MigrationGate(t *testing.T) {
	d := ciDB(t, false)
	k := ciParent(t, d.db, 0)
	m := &ciReportModel{}
	entry, calls := ciLegacyEntryMode(t, d, m, repo.ReportsLegacyOnly)
	_, before := entry.Summary(context.Background(), 7, k.ReportID)
	if before != nil || calls.Load() != 1 {
		t.Fatal("attested legacy-only deployment cannot serve unmigrated old report", before)
	}
	if _, e := entry.Answers(context.Background(), 7, k.ReportID); e != nil || calls.Load() != 2 {
		t.Fatal("legacy-only answer report rejected", e)
	}
	mixed, mixedCalls := ciLegacyEntry(t, d, m)
	if _, e := mixed.Summary(context.Background(), 7, k.ReportID); e == nil || mixedCalls.Load() != 0 {
		t.Fatal("mixed missing tables silently downgraded")
	}
	ciMigrate(t, d.db, "up")
	if _, e := entry.Summary(context.Background(), 7, k.ReportID); !errors.Is(e, repo.ErrReportDeployment) {
		t.Fatal("migrated deployment accepted legacy-only mode", e)
	}
	_, after := mixed.Summary(context.Background(), 7, k.ReportID)
	if after != nil || mixedCalls.Load() != 1 {
		t.Fatal("migrated no-root legacy path failed", after)
	}
	t.Log("PASS original no-table legacy input now works only under explicit never-structured attestation; mixed/after-migration conflict stays blocked")
}

func TestCIKnownP0UnconfirmedAnswer(t *testing.T) {
	d := ciDB(t, true)
	k := ciParent(t, d.db, 0)
	r, e := repo.New(d.db, 15*time.Second)
	r = ok(t, r, e)
	_, e = r.CreateOwnedForReport(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: 2, FollowUpLimit: 2})
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.PrepareQuestion(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, repo.PrepareQuestionCommand{QuestionIndex: 1, QuestionText: "question-1", TopicID: "Topic-A", Strategy: "NEW_TOPIC", Initial: true})
	p = ok(t, p, e)
	s, e := r.RecordDelivery(context.Background(), k, repo.CommandMeta{ID: "sending", ExpectedVersion: p.Version}, repo.DeliveryCommand{QuestionIndex: 1, AttemptID: "delivery", Status: repo.Sending})
	s = ok(t, s, e)
	w, e := r.RecordDelivery(context.Background(), k, repo.CommandMeta{ID: "written", ExpectedVersion: s.Version}, repo.DeliveryCommand{QuestionIndex: 1, AttemptID: "delivery", Status: repo.Written})
	w = ok(t, w, e)
	i := int32(1)
	answer := model.InterviewDialogue{UserID: 7, ReportID: k.ReportID, QuestionIndex: &i, Question: "question-1", Answer: "claim received before confirmation"}
	if e = d.db.Create(&answer).Error; e != nil {
		t.Fatal(e)
	}
	l, loadErr := r.LoadOwned(context.Background(), k)
	_, endErr := r.Finalize(context.Background(), k, repo.CommandMeta{ID: "end", ExpectedVersion: w.Version}, repo.FinalizeCommand{EndEventID: "ended", Reason: "explicit test end", Unanswered: []int32{}})
	_, readyErr := r.LoadReadyBundle(context.Background(), k)
	var row model.InterviewStateSession
	if e = d.db.Where("session_id=?", k.SessionID).Take(&row).Error; e != nil {
		t.Fatal(e)
	}
	if ciCount(t, d.db, "interview_dialogues") != 1 || row.PublishedCount != 0 || row.LastEventSeq != 0 {
		t.Fatal("answer lost or budget consumed without confirmation")
	}
	t.Logf("P0-2 raw answer retained=1 published=0 events=0 Load=%v Finalize=%v Ready=%v; mock server write is not client receipt/io.Pipe proof", loadErr, endErr, readyErr)
	if loadErr != nil || len(l.PendingDialogues) != 1 || l.PendingDialogues[0].Dialogue.ID != answer.ID || len(l.Sources.Dialogues) != 0 || !errors.Is(endErr, repo.ErrPublicationUncertain) || !errors.Is(readyErr, repo.ErrPublicationUncertain) {
		t.Fatal("pending recovery or readiness fence invalid", loadErr, endErr, readyErr)
	}
	cm := repo.CommandMeta{ID: "confirm", ExpectedVersion: w.Version}
	command := repo.ConfirmationCommand{QuestionIndex: 1, AttemptID: "delivery", EventID: "published", Basis: "server_write_accepted", Reference: "Mock original written evidence", Reason: "explicit confirmation"}
	confirmed, e := r.ConfirmPublication(context.Background(), k, cm, command)
	confirmed = ok(t, confirmed, e)
	again, e := r.ConfirmPublication(context.Background(), k, cm, command)
	again = ok(t, again, e)
	if !reflect.DeepEqual(confirmed, again) {
		t.Fatal("repeat confirm changed receipt")
	}
	l, e = r.LoadOwned(context.Background(), k)
	l = ok(t, l, e)
	if len(l.PendingDialogues) != 0 || len(l.Sources.Dialogues) != 1 || l.Sources.Dialogues[0].ID != answer.ID || l.State.Published != 1 {
		t.Fatal("confirmed original answer not promoted exactly once")
	}
	wf, observer := &workflowStub{mode: "correct"}, &observerStub{}
	service, e := svc.New(r, wf, observer)
	service = ok(t, service, e)
	x := &ciHarness{combined: &combined{r: r, s: service, w: wf, o: observer, k: k}, database: d, db: d.db}
	x.assess(t, 1)
	x.finish(t)
}

func TestCIKnownP0DuplicateAudit(t *testing.T) {
	x := ciHarnessNew(t, 2, 2)
	v := x.assess(t, 1)
	m, c := ciCommand(t, x, "evaluate-1")
	ciSQL(t, x.db, "UPDATE interview_dialogues SET answer='tampered source after commit' WHERE report_id=?", x.k.ReportID)
	_, loadErr := x.r.LoadOwned(context.Background(), x.k)
	if !errors.Is(loadErr, repo.ErrCorruptState) {
		t.Fatalf("source corruption not detected by Load: %v", loadErr)
	}
	receipt, retryErr := x.r.CommitEvaluation(context.Background(), x.k, m, c)
	t.Logf("P0-3 Load=%v exact-retry err=%v returned_run=%v original_run=%v; production mysql.go mutate duplicate branch precedes load", loadErr, retryErr, receipt.RunID, v.EvaluationReceipt.RunID)
	if !errors.Is(retryErr, repo.ErrCorruptState) || receipt.RunID != nil {
		t.Error("duplicate command returned success before complete source audit", retryErr)
	}
}
