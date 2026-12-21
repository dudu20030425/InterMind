package interviewpersistence_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

// Typed mirrors preserve the actual command journal's canonical field order
// and integer precision while deliberately corrupting a test store. Rehashing
// proves that Load audits provenance, rather than relying on the hash alone.
type journalWire struct {
	SchemaVersion uint16       `json:"schema_version"`
	Commands      []recordWire `json:"commands"`
}
type recordWire struct {
	ID      string             `json:"command_id"`
	Kind    string             `json:"kind"`
	Request string             `json:"request"`
	Receipt repo.CommitReceipt `json:"receipt"`
}
type requestWire struct {
	SchemaVersion   uint16          `json:"schema_version"`
	Scope           repo.OwnerKey   `json:"scope"`
	ExpectedVersion uint64          `json:"expected_version"`
	Kind            string          `json:"kind"`
	Body            json.RawMessage `json:"body"`
}

func journal(t *testing.T, x *combined) journalWire {
	t.Helper()
	var j journalWire
	if err := json.Unmarshal(x.store.Rows("interview_state_sessions")[0]["commands_json"].([]byte), &j); err != nil {
		t.Fatal(err)
	}
	return j
}
func changeJournal(t *testing.T, x *combined, f func(*journalWire)) {
	t.Helper()
	j := journal(t, x)
	f(&j)
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	x.store.SetValue("interview_state_sessions", 0, "commands_json", b)
	x.store.SetValue("interview_state_sessions", 0, "commands_hash", hex.EncodeToString(sum[:]))
}
func evaluation(t *testing.T, x *combined, id string) (repo.CommandMeta, repo.EvaluationCommand) {
	t.Helper()
	for _, c := range journal(t, x).Commands {
		if c.ID == id {
			var r requestWire
			var e repo.EvaluationCommand
			if err := json.Unmarshal([]byte(c.Request), &r); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(r.Body, &e); err != nil {
				t.Fatal(err)
			}
			return repo.CommandMeta{ID: id, ExpectedVersion: r.ExpectedVersion}, e
		}
	}
	t.Fatal("evaluation command missing")
	return repo.CommandMeta{}, repo.EvaluationCommand{}
}
func pendingHistorical(t *testing.T) (*combined, *svc.Operation, svc.Result, repo.CommandMeta, repo.PrepareQuestionCommand) {
	t.Helper()
	x := newCombined(t, 4, 2)
	x.second(t)
	x.o.kind = interviewstate.StillIncorrect
	op, err := x.s.Start(context.Background(), x.request(2))
	op = ok(t, op, err)
	x.store.FailNextSQL("INSERT INTO `interview_question_publications`")
	result, err := x.s.Resume(context.Background(), x.k, op)
	if !errors.Is(err, repo.ErrStorage) || result.EvaluationReceipt == nil || result.PrepareReceipt != nil || result.Draft == nil || result.Draft.Prepared {
		t.Fatalf("expected evaluation committed / preparation failed: %v", err)
	}
	d := result.Draft
	c := repo.PrepareQuestionCommand{QuestionIndex: d.QuestionIndex, QuestionText: d.QuestionText, TopicID: d.TopicID, Strategy: d.Strategy, TargetErrorID: d.TargetErrorID, SourceRunID: result.EvaluationReceipt.RunID, AssociationEventID: d.AssociationEventID}
	m := repo.CommandMeta{ID: "prepare-2", ExpectedVersion: result.EvaluationReceipt.Version}
	return x, op, result, m, c
}

func TestHistoricalProofRejectionAndExactRetry(t *testing.T) {
	for _, name := range []string{"missing", "wrong_event", "discover_event", "wrong_run", "wrong_topic", "wrong_strategy", "wrong_owner", "wrong_session", "wrong_report", "stale_version"} {
		t.Run(name, func(t *testing.T) {
			x, _, _, m, c := pendingHistorical(t)
			before := x.load(t)
			owner := x.k
			switch name {
			case "missing":
				c.AssociationEventID = nil
			case "wrong_event":
				v := "not-committed"
				c.AssociationEventID = &v
			case "discover_event":
				for _, e := range before.Events {
					if e.Kind == interviewstate.Discover {
						v := e.EventID
						c.AssociationEventID = &v
					}
				}
			case "wrong_run":
				v := before.Snapshot.ErrorSources[0].Source.RunID
				c.SourceRunID = &v
			case "wrong_topic":
				c.TopicID = "different-topic"
			case "wrong_strategy":
				c.Strategy = strategy.Clarification
			case "wrong_owner":
				owner.UserID++
			case "wrong_session":
				owner.SessionID += "-other"
			case "wrong_report":
				owner.ReportID++
			case "stale_version":
				m.ExpectedVersion--
			}
			if _, err := x.r.PrepareQuestion(context.Background(), owner, m, c); err == nil {
				t.Fatal("invalid historical proof accepted")
			}
			if !reflect.DeepEqual(before, x.load(t)) {
				t.Fatal("rejected proof changed state")
			}
		})
	}
	x, op, _, m, c := pendingHistorical(t)
	count := x.w.calls
	result, err := x.s.Resume(context.Background(), x.k, op)
	result = ok(t, result, err)
	if x.w.calls != count || !result.Draft.Prepared {
		t.Fatal("preparation retry reran workflow")
	}
	retry, err := x.r.PrepareQuestion(context.Background(), x.k, m, c)
	retry = ok(t, retry, err)
	if !reflect.DeepEqual(retry, *result.PrepareReceipt) {
		t.Fatal("exact retry did not return original receipt")
	}
	v := "changed-association"
	c.AssociationEventID = &v
	if _, err := x.r.PrepareQuestion(context.Background(), x.k, m, c); !errors.Is(err, repo.ErrIdempotencyConflict) {
		t.Fatalf("changed proof did not conflict: %v", err)
	}
}

func TestHistoricalEvaluationRollbackAndCommitUnknown(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback", true: "commit_unknown"}[unknown], func(t *testing.T) {
			x := newCombined(t, 4, 2)
			x.second(t)
			x.o.kind = interviewstate.StillIncorrect
			op, err := x.s.Start(context.Background(), x.request(2))
			op = ok(t, op, err)
			before := x.load(t)
			calls := x.w.calls
			if unknown {
				x.store.LoseNextCommit()
			} else {
				x.store.FailNextSQL("UPDATE `interview_state_sessions`")
			}
			_, err = x.s.Resume(context.Background(), x.k, op)
			want := repo.ErrStorage
			if unknown {
				want = repo.ErrCommitUnknown
			}
			if !errors.Is(err, want) {
				t.Fatalf("want %v got %v", want, err)
			}
			if !unknown && !reflect.DeepEqual(before, x.load(t)) {
				t.Fatal("rollback retained run/event/budget changes")
			}
			v, err := x.s.Resume(context.Background(), x.k, op)
			v = ok(t, v, err)
			if !v.Draft.Prepared || x.w.calls != calls || len(x.load(t).Sources.Runs) != 2 || x.load(t).State.Topics["Topic-A"].FollowUpsUsed != 1 {
				t.Fatal("retry duplicated model call/run/budget")
			}
		})
	}
}

func TestNoFactSourceValidationAndIdentity(t *testing.T) {
	x := newCombined(t, 4, 2)
	x.second(t)
	x.w.mode = "no_claims"
	x.assess(t, 2)
	m, command := evaluation(t, x, "evaluate-2")
	var item repo.EventPayload
	for _, e := range command.Events {
		if e.Kind == interviewstate.Unconfirmed {
			item = e
		}
	}
	if item.ObservationRun == nil {
		t.Fatal("observation not found")
	}
	exact, err := x.r.CommitEvaluation(context.Background(), x.k, m, command)
	exact = ok(t, exact, err)
	command.Events[0].ObservationRun = &repo.RunRef{RunID: *exact.RunID}
	if _, err = x.r.CommitEvaluation(context.Background(), x.k, m, command); !errors.Is(err, repo.ErrIdempotencyConflict) {
		t.Fatalf("changed observation payload accepted: %v", err)
	}
	for _, name := range []string{"old_run", "bad_ref", "wrong_topic", "wrong_target", "invalid_reason", "verifier_failure", "corrected_without_fact"} {
		t.Run(name, func(t *testing.T) {
			b, err := json.Marshal(item)
			b = ok(t, b, err)
			var v repo.EventPayload
			if err = json.Unmarshal(b, &v); err != nil {
				t.Fatal(err)
			}
			v.ID = "reject-" + name
			v.ObservationRun = &repo.RunRef{RunID: *exact.RunID}
			switch name {
			case "old_run":
				v.ObservationRun.RunID = x.load(t).Snapshot.ErrorSources[0].Source.RunID
			case "bad_ref":
				v.ObservationQuestion.DialogueID++
			case "wrong_topic":
				v.TopicID = "other"
			case "wrong_target":
				v.TargetErrorID = "other"
			case "invalid_reason":
				v.UnconfirmedReason = repo.NoAssociatedFact
			case "verifier_failure":
				v.FailureRun = v.ObservationRun
			case "corrected_without_fact":
				v.Kind = interviewstate.Corrected
			}
			before := x.load(t)
			_, err = x.r.CommitEvents(context.Background(), x.k, repo.CommandMeta{ID: v.ID, ExpectedVersion: before.Snapshot.Version}, repo.EventsCommand{Events: []repo.EventPayload{v}})
			if err == nil || !reflect.DeepEqual(before, x.load(t)) {
				t.Fatal("invalid source accepted or changed state")
			}
		})
	}
}

func TestSourceAuditRejectsRehashedTampering(t *testing.T) {
	for _, name := range []string{"observation_run", "observation_ref", "observation_reason", "association_proof", "fact_index", "old_protocol", "old_request_protocol"} {
		t.Run(name, func(t *testing.T) {
			x := newCombined(t, 4, 2)
			x.second(t)
			if name == "association_proof" || name == "fact_index" {
				x.o.kind = interviewstate.StillIncorrect
			} else {
				x.w.mode = "no_claims"
			}
			x.assess(t, 2)
			changeJournal(t, x, func(j *journalWire) {
				if name == "old_protocol" {
					j.SchemaVersion = 1
					return
				}
				for i := range j.Commands {
					c := &j.Commands[i]
					if name == "association_proof" && c.ID != "prepare-2" || name != "association_proof" && c.ID != "evaluate-2" {
						continue
					}
					var r requestWire
					if err := json.Unmarshal([]byte(c.Request), &r); err != nil {
						t.Fatal(err)
					}
					if name == "old_request_protocol" {
						r.SchemaVersion = 1
					} else if name == "association_proof" {
						// Raw object preserves uint64 fields as JSON number bytes.
						var body map[string]json.RawMessage
						if err := json.Unmarshal(r.Body, &body); err != nil {
							t.Fatal(err)
						}
						body["association_event_id"] = json.RawMessage(`"not-committed"`)
						r.Body, _ = json.Marshal(body)
					} else {
						var e repo.EvaluationCommand
						if err := json.Unmarshal(r.Body, &e); err != nil {
							t.Fatal(err)
						}
						for k := range e.Events {
							v := &e.Events[k]
							switch name {
							case "observation_run":
								v.ObservationRun = &repo.RunRef{RunID: 1}
							case "observation_ref":
								v.ObservationQuestion.DialogueID++
							case "observation_reason":
								v.UnconfirmedReason = repo.NoAssociatedFact
							case "fact_index":
								index := 99
								v.SourceFactIndex = &index
							}
						}
						r.Body, _ = json.Marshal(e)
					}
					b, err := json.Marshal(r)
					if err != nil {
						t.Fatal(err)
					}
					c.Request = string(b)
				}
			})
			_, err := repo.ReopenOfflineRepository(t, x.r).LoadOwned(context.Background(), x.k)
			if err == nil {
				t.Fatal("rehashed tampering passed recovery audit")
			}
			if (name == "old_protocol" || name == "old_request_protocol") && !errors.Is(err, repo.ErrUnsupportedProtocol) {
				t.Fatalf("old protocol not explicitly rejected: %v", err)
			}
		})
	}
}

func TestUnrelatedFactAndBudgetBoundary(t *testing.T) {
	for _, unrelated := range []bool{false, true} {
		x := newCombined(t, 4, 1)
		x.second(t)
		x.o.unrelated = unrelated
		if !unrelated {
			x.o.kind = interviewstate.StillIncorrect
		}
		v := x.assess(t, 2)
		l := x.load(t)
		want := 1
		if unrelated {
			want = 2
		}
		if len(l.State.Errors) != want || v.Draft.Strategy != strategy.NewTopic || v.Draft.TargetErrorID != "" || v.Draft.AssociationEventID != nil || l.State.Topics["Topic-A"].FollowUpsUsed != 1 {
			t.Fatal("budget exhaustion rediscovered old error or pursued skipped target")
		}
		x.publish(t, 3)
		if x.load(t).State.Topics[v.Draft.TopicID].FollowUpsUsed != 0 || len(x.load(t).State.Errors) != want {
			t.Fatal("topic change lost old error or miscounted budget")
		}
	}
}

func TestRealRepositoryOrdinaryClarificationAndPartialResults(t *testing.T) {
	for _, mode := range []string{"unknown", "quality_failed", "fact_failed"} {
		t.Run(mode, func(t *testing.T) {
			x := newCombined(t, 2, 2)
			x.w.mode = mode
			v := x.assess(t, 1)
			if !v.Draft.Prepared || v.Draft.AssociationEventID != nil {
				t.Fatal("normal preparation changed")
			}
			if mode == "unknown" && (v.Draft.Strategy != strategy.Clarification || v.Draft.TargetErrorID != "") {
				t.Fatal("ordinary clarification gained fabricated error target")
			}
			if mode != "unknown" && v.Assessment.Status != p.PartialSuccess {
				t.Fatal("partial result fabricated full success")
			}
			x.publish(t, 2)
			x.store.SaveAnswer(x.k, 2, v.Draft.QuestionText, "claim with conditions")
			x.w.mode = "correct"
			if v.Draft.TargetErrorID != "" {
				x.o.kind = interviewstate.Corrected
			}
			x.assess(t, 2)
			l := x.load(t)
			vEnd, err := x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "end", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end-event", Reason: "offline regression", Unanswered: []int32{}})
			vEnd = ok(t, vEnd, err)
			if len(vEnd.Bundle.TerminalAssessments) != 2 {
				t.Fatal("partial terminal assessment missing from ready bundle")
			}
		})
	}
}

func TestRealRepositoryMissingAssociationRemainsBlocked(t *testing.T) {
	for _, mode := range []string{"incorrect", "unknown", "fact_failed"} {
		t.Run(mode, func(t *testing.T) {
			x := newCombined(t, 3, 2)
			x.second(t)
			x.w.mode = mode
			if mode == "fact_failed" {
				x.o.kind = interviewstate.VerificationFailed
			}
			op, err := x.s.Start(context.Background(), x.request(2))
			op = ok(t, op, err)
			v, err := x.s.Resume(context.Background(), x.k, op)
			if mode != "fact_failed" && (!errors.Is(err, svc.ErrAssociationUnavailable) || v.PrepareReceipt != nil || v.Draft.Prepared) {
				t.Fatalf("unclassified fact allowed historical targeting: %v", err)
			}
			if mode == "fact_failed" && err != nil {
				t.Fatal(err)
			}
			l := x.load(t)
			id := interviewstate.ErrorID(x.k.SessionID, 1, 0)
			r := l.State.Errors[id]
			want := interviewstate.Unconfirmed
			if mode == "fact_failed" {
				want = interviewstate.VerificationFailed
			}
			if len(l.State.Errors) != 1 || r.Status != interviewstate.Challenged || r.Latest.Kind != want || r.Latest.Fact != nil {
				t.Fatal("unlinked result fabricated identity or resolved status")
			}
		})
	}
}
