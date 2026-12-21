//go:build integration

package interviewpersistence_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

func TestCIMySQLHistoricalLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		kind       interviewstate.Kind
		status     interviewstate.Status
		strategy   strategy.Strategy
	}{
		{"incorrect", "incorrect", interviewstate.StillIncorrect, interviewstate.Unresolved, strategy.Corrective},
		{"partial", "incorrect", interviewstate.PartlyCorrected, interviewstate.Partial, strategy.Corrective},
		{"unknown", "unknown", interviewstate.Unconfirmed, interviewstate.Challenged, strategy.Clarification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := ciHarnessNew(t, 3, 2)
			x.secondReal(t)
			id := interviewstate.ErrorID(x.k.SessionID, 1, 0)
			before := x.load(t)
			origin := before.Snapshot.ErrorSources[0]
			original := before.State.Errors[id].Original
			x.w.mode = tc.mode
			x.o.kind = tc.kind
			v := x.assess(t, 2)
			l := x.load(t)
			if v.Draft == nil || !v.Draft.Prepared || v.Draft.TargetErrorID != id || v.Draft.AssociationEventID == nil || v.Draft.Strategy != tc.strategy || l.State.Errors[id].Status != tc.status {
				t.Fatal("historical association/strategy lost")
			}
			if l.State.Topics["Topic-A"].FollowUpsUsed != 1 || l.State.Published != 2 {
				t.Fatal("prepare consumed budget")
			}
			x.publish(t, 3)
			x.save(t, 3, v.Draft.QuestionText)
			x.w.mode = "correct"
			x.o.kind = interviewstate.Corrected
			last := x.assess(t, 3)
			if last.Draft != nil || last.Decision.Decision.Status != strategy.Stop {
				t.Fatal("last answer did not stop")
			}
			b := x.finish(t)
			r, e := repo.New(x.database.reopen(t), 15*time.Second)
			r = ok(t, r, e)
			b2, e := r.LoadReadyBundle(context.Background(), x.k)
			b2 = ok(t, b2, e)
			record := b2.Session.State.Errors[id]
			if len(b2.Session.State.Errors) != 1 || record.Status != interviewstate.Resolved || record.FollowUps != 2 || !reflect.DeepEqual(record.Original, original) || b2.Session.Snapshot.ErrorSources[0] != origin || b.Version != b2.Version || len(b2.TerminalAssessments) != 3 {
				t.Fatal("state/source pin changed across real DB reload")
			}
			// Replaying a full command uses the exact old ExpectedVersion and receipt.
			m, c := ciCommand(t, x, "evaluate-2")
			retry, e := r.CommitEvaluation(context.Background(), x.k, m, c)
			retry = ok(t, retry, e)
			if !reflect.DeepEqual(retry, *v.EvaluationReceipt) {
				t.Fatal("exact historical retry changed receipt")
			}
			c.Events[0].ObservationRun = &repo.RunRef{RunID: *retry.RunID}
			if _, e = r.CommitEvaluation(context.Background(), x.k, m, c); !errors.Is(e, repo.ErrIdempotencyConflict) {
				t.Fatalf("changed full payload accepted: %v", e)
			}
			for _, k := range []repo.OwnerKey{{UserID: 8, ReportID: x.k.ReportID, SessionID: x.k.SessionID}, {UserID: 7, ReportID: x.k.ReportID, SessionID: x.k.SessionID + "-wrong"}} {
				if _, e = r.LoadOwned(context.Background(), k); e == nil {
					t.Fatal("cross owner/session read accepted")
				}
			}
			t.Logf("PASS Q1 detected -> Q2 %s -> Q3 resolved; first_run=%d stable_errors=1 followups=2 ready=%d", tc.status, origin.Source.RunID, b.Version)
		})
	}
}

func TestCIMySQLNoFactProvenance(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		failure    bool
		reason     repo.UnconfirmedReason
	}{
		{"no_checkable", "no_claims", false, repo.NoCheckableClaims}, {"no_associated", "correct", false, repo.NoAssociatedFact}, {"associator_failed", "correct", true, repo.AssociationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := ciHarnessNew(t, 2, 2)
			x.secondReal(t)
			x.w.mode = tc.mode
			x.o.failure = tc.failure
			op, e := x.s.Start(context.Background(), x.request(2))
			op = ok(t, op, e)
			v, e := x.s.Resume(context.Background(), x.k, op)
			if tc.failure {
				if e == nil || v.AssociationError == nil {
					t.Fatal("association failure hidden")
				}
			} else if e != nil {
				t.Fatal(e)
			}
			l := x.load(t)
			record := l.State.Errors[interviewstate.ErrorID(x.k.SessionID, 1, 0)]
			if record.Status != interviewstate.Challenged || record.Latest.Kind != interviewstate.Unconfirmed || record.Latest.Fact != nil {
				t.Fatal("no fact became a verdict/resolution")
			}
			m, c := ciCommand(t, x, "evaluate-2")
			modified := false
			for i := range c.Events {
				if c.Events[i].ObservationRun != nil {
					c.Events[i].ObservationRun = &repo.RunRef{RunID: *v.EvaluationReceipt.RunID}
					modified = true
				}
			}
			if !modified {
				t.Fatal("command-side observation source missing")
			}
			if _, e = x.r.CommitEvaluation(context.Background(), x.k, m, c); !errors.Is(e, repo.ErrIdempotencyConflict) {
				t.Fatal("changed ObservationRun accepted", e)
			}
			x.finish(t)
			r, e := repo.New(x.database.reopen(t), 15*time.Second)
			r = ok(t, r, e)
			read, e := r.ResolveReport(context.Background(), 7, x.k.ReportID)
			read = ok(t, read, e)
			found := false
			for _, s := range read.EventSources {
				if s.Reason == tc.reason && s.RunID == *v.EvaluationReceipt.RunID && s.Question != nil {
					found = true
				}
			}
			if !found {
				t.Fatal("nil-Fact provenance not restored from real journal")
			}
		})
	}
}

type ciFailureWorkflow struct {
	base *workflowStub
	mode string
}

func (w *ciFailureWorkflow) Run(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
	v, e := w.base.Run(ctx, in, b)
	if w.mode == "both_failed" || w.mode == "cancel" || w.mode == "deadline" {
		err := feedback.ErrAllAssessmentsFailed
		status := feedback.Failed
		if w.mode == "cancel" {
			err = context.Canceled
			status = feedback.Canceled
		}
		if w.mode == "deadline" {
			err = context.DeadlineExceeded
			status = feedback.Canceled
		}
		v.Assessment.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: status, Err: err}
		v.Assessment.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: status, Err: err}
		v.Assessment.Err = err
		v.Decision = strategy.Decision{}
		v.Question = nil
		v.Err = err
		return v, err
	}
	if w.mode == "interviewer_failed" && e == nil && v.Question != nil {
		e = errors.New("controlled Mock interviewer failure")
		v.Question = nil
		v.Err = e
	}
	return v, e
}
func TestCIMySQLAssessmentFailures(t *testing.T) {
	for _, mode := range []string{"quality_failed", "fact_failed", "both_failed", "cancel", "deadline", "interviewer_failed"} {
		t.Run(mode, func(t *testing.T) {
			total := int32(1)
			if mode == "interviewer_failed" {
				total = 2
			}
			x := ciHarnessNew(t, total, 2)
			if mode == "quality_failed" || mode == "fact_failed" {
				x.w.mode = mode
			}
			flow := &ciFailureWorkflow{x.w, mode}
			s, e := svc.New(x.r, flow, x.o)
			x.s = ok(t, s, e)
			op, e := x.s.Start(context.Background(), x.request(1))
			op = ok(t, op, e)
			result, e := x.s.Resume(context.Background(), x.k, op)
			if result.EvaluationReceipt == nil {
				t.Fatal("terminal evaluation lost", e)
			}
			l := x.load(t)
			if len(l.Sources.Runs) != 1 {
				t.Fatal("missing actual run")
			}
			a := l.Sources.Runs[0]
			if mode == "quality_failed" || mode == "fact_failed" {
				if a.Status != p.PartialSuccess {
					t.Fatal("partial semantics lost")
				}
			}
			if mode == "both_failed" || mode == "cancel" || mode == "deadline" {
				if a.Quality.Value != nil || a.Fact.Value != nil || result.Draft != nil {
					t.Fatal("failure fabricated success")
				}
			}
			if mode == "interviewer_failed" && (a.WorkflowStatus != p.InterviewerFailed || result.Draft != nil) {
				t.Fatal("interviewer failure not explicit")
			}
			x.finish(t)
		})
	}
}

func TestCIMySQLRecoveryTamper(t *testing.T) {
	for _, kind := range []string{"answer", "snapshot", "event", "source", "protocol1", "protocol_unknown", "protocol_missing"} {
		t.Run(kind, func(t *testing.T) {
			x := ciHarnessNew(t, 1, 2)
			x.assess(t, 1)
			switch kind {
			case "answer":
				ciSQL(t, x.db, "UPDATE interview_dialogues SET answer='changed canonical answer' WHERE report_id=?", x.k.ReportID)
			case "snapshot":
				ciSQL(t, x.db, "UPDATE interview_state_sessions SET snapshot_json=JSON_SET(snapshot_json,'$.published',9) WHERE session_id=?", x.k.SessionID)
			case "event":
				ciSQL(t, x.db, "UPDATE interview_state_events SET event_seq=event_seq+100 WHERE session_id=?", x.k.SessionID)
			case "source":
				ciSQL(t, x.db, "UPDATE interview_question_publications SET base_version=999 WHERE session_id=?", x.k.SessionID)
			case "protocol1":
				ciSQL(t, x.db, "UPDATE interview_state_sessions SET commands_json=JSON_SET(commands_json,'$.schema_version',1) WHERE session_id=?", x.k.SessionID)
			case "protocol_unknown":
				ciSQL(t, x.db, "UPDATE interview_state_sessions SET commands_json=JSON_SET(commands_json,'$.schema_version',99) WHERE session_id=?", x.k.SessionID)
			case "protocol_missing":
				ciSQL(t, x.db, "UPDATE interview_state_sessions SET commands_json=JSON_REMOVE(commands_json,'$.schema_version') WHERE session_id=?", x.k.SessionID)
			}
			r, e := repo.New(x.database.reopen(t), 15*time.Second)
			r = ok(t, r, e)
			_, e = r.LoadOwned(context.Background(), x.k)
			if e == nil {
				t.Fatal("corruption accepted")
			}
			t.Logf("rejection %s: %v", kind, e)
		})
	}
}
