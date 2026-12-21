//go:build integration

package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func ciSQLJournal(t *testing.T, x *ciHarness) journalWire {
	t.Helper()
	var row model.InterviewStateSession
	if e := x.db.Where("session_id=?", x.k.SessionID).Take(&row).Error; e != nil {
		t.Fatal(e)
	}
	var j journalWire
	if e := json.Unmarshal(row.CommandsJSON, &j); e != nil {
		t.Fatal(e)
	}
	return j
}
func ciReplay(t *testing.T, x *ciHarness, record recordWire) (repo.CommitReceipt, error) {
	t.Helper()
	var request requestWire
	if e := json.Unmarshal([]byte(record.Request), &request); e != nil {
		t.Fatal(e)
	}
	m := repo.CommandMeta{ID: record.ID, ExpectedVersion: request.ExpectedVersion}
	ctx := context.Background()
	decode := func(v any) {
		if e := json.Unmarshal(request.Body, v); e != nil {
			t.Fatal(e)
		}
	}
	switch record.Kind {
	case "create":
		var v repo.CreateCommand
		decode(&v)
		return x.r.CreateOwnedForReport(ctx, x.k, v)
	case "evaluation":
		var v repo.EvaluationCommand
		decode(&v)
		return x.r.CommitEvaluation(ctx, x.k, m, v)
	case "events":
		var v repo.EventsCommand
		decode(&v)
		return x.r.CommitEvents(ctx, x.k, m, v)
	case "prepare":
		var v repo.PrepareQuestionCommand
		decode(&v)
		// Stable requests store a question HASH; reconstruct only from the same
		// immutable original answer or retained draft, never new model text.
		var d model.InterviewDialogue
		if e := x.db.Where("report_id=? AND question_index=?", x.k.ReportID, v.QuestionIndex).Take(&d).Error; e == nil {
			v.QuestionText = d.Question
		} else {
			var q model.InterviewQuestionPublication
			if e := x.db.Where("session_id=? AND question_index=?", x.k.SessionID, v.QuestionIndex).Take(&q).Error; e != nil || q.QuestionDraft == nil {
				t.Fatal("original preparation text missing", e)
			}
			v.QuestionText = *q.QuestionDraft
		}
		return x.r.PrepareQuestion(ctx, x.k, m, v)
	case "delivery":
		var v repo.DeliveryCommand
		decode(&v)
		return x.r.RecordDelivery(ctx, x.k, m, v)
	case "confirm":
		var v repo.ConfirmationCommand
		decode(&v)
		return x.r.ConfirmPublication(ctx, x.k, m, v)
	case "finalize":
		var v repo.FinalizeCommand
		decode(&v)
		return x.r.Finalize(ctx, x.k, m, v)
	default:
		t.Fatal("unrecognized command kind", record.Kind)
	}
	return repo.CommitReceipt{}, repo.ErrInvalid
}
func ciClosedCommands(t *testing.T) (*ciHarness, journalWire) {
	t.Helper()
	x := ciHarnessNew(t, 1, 0)
	x.assess(t, 1)
	l := x.load(t)
	_, e := x.r.CommitEvents(context.Background(), x.k, repo.CommandMeta{ID: "budget-observation", ExpectedVersion: l.Snapshot.Version}, repo.EventsCommand{Events: []repo.EventPayload{{ID: "budget-observation-event", TopicID: l.State.CurrentTopic, Kind: interviewstate.BudgetExhausted, QuestionIndex: 1, Reason: "explicit exhausted budget observation"}}})
	if e != nil {
		t.Fatal(e)
	}
	x.finish(t)
	return x, ciSQLJournal(t, x)
}
func TestCIMySQLAllCommandRetryAudit(t *testing.T) {
	for _, damage := range []string{"healthy_closed", "answer", "snapshot", "event", "run", "rehash_cross_scope_source"} {
		t.Run(damage, func(t *testing.T) {
			x, j := ciClosedCommands(t)
			version := x.load(t).Snapshot.Version
			runs, events := ciCount(t, x.db, "interview_assessment_runs"), ciCount(t, x.db, "interview_state_events")
			switch damage {
			case "answer":
				ciSQL(t, x.db, "UPDATE interview_dialogues SET answer='tampered original answer' WHERE report_id=?", x.k.ReportID)
			case "snapshot":
				ciSQL(t, x.db, "UPDATE interview_state_sessions SET snapshot_hash=? WHERE session_id=?", "bad-hash", x.k.SessionID)
			case "event":
				ciSQL(t, x.db, "UPDATE interview_state_events SET payload_json=JSON_SET(payload_json,'$.reason','tampered event') WHERE session_id=?", x.k.SessionID)
			case "run":
				ciSQL(t, x.db, "UPDATE interview_assessment_runs SET content_hash=? WHERE session_id=?", "bad-hash", x.k.SessionID)
			case "rehash_cross_scope_source":
				y := ciHarnessAt(t, x.database, 1, 2)
				y.assess(t, 1)
				other := y.load(t).Sources.Runs[0].RunID
				var row model.InterviewStateEvent
				if e := x.db.Where("session_id=? AND source_run_id IS NOT NULL", x.k.SessionID).Take(&row).Error; e != nil {
					t.Fatal(e)
				}
				e, e2 := p.Decode[p.EventDTO](row.PayloadJSON)
				e = ok(t, e, e2)
				e.Source.RunID = other
				b, e2 := p.Marshal(e)
				b = ok(t, b, e2)
				h, e2 := p.Hash(e)
				h = ok(t, h, e2)
				ciSQL(t, x.db, "UPDATE interview_state_events SET payload_json=?,content_hash=?,source_run_id=? WHERE id=?", b, h, other, row.ID)
			}
			kinds := map[string]bool{}
			for _, command := range j.Commands {
				receipt, err := ciReplay(t, x, command)
				kinds[command.Kind] = true
				if damage == "healthy_closed" {
					if err != nil || !reflect.DeepEqual(receipt, command.Receipt) {
						t.Fatalf("healthy historical %s rejected: %v", command.Kind, err)
					}
				} else if !errors.Is(err, repo.ErrCorruptState) {
					t.Fatalf("corrupt %s replay returned %v", command.Kind, err)
				}
			}
			for _, kind := range []string{"create", "evaluation", "events", "prepare", "delivery", "confirm", "finalize"} {
				if !kinds[kind] {
					t.Fatal("missing command coverage", kind)
				}
			}
			if damage == "healthy_closed" {
				l := x.load(t)
				if l.Snapshot.Version != version || ciCount(t, x.db, "interview_assessment_runs") != runs || ciCount(t, x.db, "interview_state_events") != events {
					t.Fatal("historical replay had side effects")
				}
			}
			if _, e := x.r.CreateOwnedForReport(context.Background(), x.k, repo.CreateCommand{CommandID: "create", TotalLimit: 2, FollowUpLimit: 0}); !errors.Is(e, repo.ErrIdempotencyConflict) {
				t.Fatal("same identity different payload lost conflict semantics", e)
			}
		})
	}
}
func TestCIMySQLAssociationProofAndReplay(t *testing.T) {
	x := ciHarnessNew(t, 3, 2)
	x.secondReal(t)
	x.o.kind = interviewstate.StillIncorrect
	v := x.assess(t, 2)
	if v.Draft.AssociationEventID == nil {
		t.Fatal("historical proof missing")
	}
	m := repo.CommandMeta{ID: "prepare-2", ExpectedVersion: v.EvaluationReceipt.Version}
	c := repo.PrepareQuestionCommand{QuestionIndex: v.Draft.QuestionIndex, QuestionText: v.Draft.QuestionText, TopicID: v.Draft.TopicID, Strategy: v.Draft.Strategy, TargetErrorID: v.Draft.TargetErrorID, SourceRunID: v.EvaluationReceipt.RunID, AssociationEventID: v.Draft.AssociationEventID}
	got, e := x.r.PrepareQuestion(context.Background(), x.k, m, c)
	got = ok(t, got, e)
	if !reflect.DeepEqual(got, *v.PrepareReceipt) {
		t.Fatal("exact proof replay changed receipt")
	}
	other := "changed-proof"
	c.AssociationEventID = &other
	if _, e = x.r.PrepareQuestion(context.Background(), x.k, m, c); !errors.Is(e, repo.ErrIdempotencyConflict) {
		t.Fatal("changed AssociationEventID reused command identity", e)
	}
	var row model.InterviewStateEvent
	if e = x.db.Where("session_id=? AND event_id=?", x.k.SessionID, *v.Draft.AssociationEventID).Take(&row).Error; e != nil {
		t.Fatal(e)
	}
	event, e := p.Decode[p.EventDTO](row.PayloadJSON)
	event = ok(t, event, e)
	event.Source.FactIndex = 999
	// The DTO is structurally valid; rehashing cannot grant a nonexistent fact.
	b, e := p.Marshal(event)
	b = ok(t, b, e)
	h, e := p.Hash(event)
	h = ok(t, h, e)
	ciSQL(t, x.db, "UPDATE interview_state_events SET payload_json=?,content_hash=?,source_fact_index=999 WHERE id=?", b, h, row.ID)
	c.AssociationEventID = v.Draft.AssociationEventID
	if _, e = x.r.PrepareQuestion(context.Background(), x.k, m, c); !errors.Is(e, repo.ErrCorruptState) {
		t.Fatal("rehash proof corruption bypassed full prepare retry audit", e)
	}
}
