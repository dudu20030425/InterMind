package interviewpersistence

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func failedPayload(t *testing.T, r *MySQL, m *memoryDB, k OwnerKey, kind string) EvaluationCommand {
	t.Helper()
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
	c.Assessment.Decision = nil
	c.Assessment.SelectedFactIndex = nil
	c.Assessment.GeneratedQuestionHash = nil
	c.Assessment.WorkflowStatus = p.NotRun
	qerr := p.CaptureError(errors.New("private API response token DSN"), p.StageQuality)
	ferr := p.CaptureError(errors.New("private response"), p.StageFact)
	switch kind {
	case "both_failed":
		c.Assessment.Quality = p.RoleDTO[intervieweval.QualityAssessment]{Status: feedback.Failed, Error: qerr}
		c.Assessment.Fact = p.RoleDTO[intervieweval.FactAssessment]{Status: feedback.Failed, Error: ferr}
		c.Assessment.Status = p.AssessmentFailed
		c.Assessment.Error = p.CaptureError(feedback.ErrAllAssessmentsFailed, p.StageAssessment)
	case "parent_canceled":
		c.Assessment.Status = p.AssessmentCanceled
		c.Assessment.Error = p.CaptureError(context.Canceled, p.StageAssessment)
	case "parent_deadline":
		c.Assessment.Status = p.AssessmentDeadline
		c.Assessment.Error = p.CaptureError(context.DeadlineExceeded, p.StageAssessment)
	case "quality_only":
		c.Assessment.Fact = p.RoleDTO[intervieweval.FactAssessment]{Status: feedback.Failed, Error: ferr}
		c.Assessment.Status = p.PartialSuccess
	case "fact_only":
		c.Assessment.Quality = p.RoleDTO[intervieweval.QualityAssessment]{Status: feedback.Failed, Error: qerr}
		c.Assessment.Status = p.PartialSuccess
	}
	return c
}
func TestFailedAuditAndPartialAdoption(t *testing.T) {
	for _, kind := range []string{"both_failed", "parent_canceled", "parent_deadline", "quality_only", "fact_only"} {
		t.Run(kind, func(t *testing.T) {
			r, m, k := setup(t)
			initial(t, r, k)
			c := failedPayload(t, r, m, k, kind)
			l := current(t, r, k)
			partial := kind == "quality_only" || kind == "fact_only"
			if !partial {
				before := cloneTables(m.tables)
				if _, err := r.CommitEvaluation(testContext, k, CommandMeta{ID: "invalid-adoption", ExpectedVersion: l.Snapshot.Version}, c); err == nil || !reflect.DeepEqual(before, m.tables) {
					t.Fatal("failed evaluation adopted or left partial rows")
				}
			}
			c.Adopt = partial
			v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "audit-or-adopt", ExpectedVersion: l.Snapshot.Version}, c)
			receipt := requireOK(t, v, e)
			l = current(t, r, k)
			if len(l.Sources.CanonicalRuns) != 0 && !partial {
				t.Fatal("failed audit became canonical")
			}
			if partial && len(l.Sources.CanonicalRuns) != 1 {
				t.Fatal("partial source lost")
			}
			if l.Publications[0].TerminalRunID == nil || *l.Publications[0].TerminalRunID != *receipt.RunID {
				t.Fatal("terminal audit source missing")
			}
			if kind == "quality_only" {
				f := claim(intervieweval.VerdictIncorrect)
				ref := c.Assessment.Input.Current
				index := 0
				_, e = r.CommitEvents(testContext, k, CommandMeta{ID: "false-fact", ExpectedVersion: l.Snapshot.Version}, EventsCommand{Events: []EventPayload{{ID: "invalid-fact", Kind: interviewstate.Discover, TopicID: "Topic-A", QuestionIndex: 1, Fact: &f, AnswerRef: &ref, SourceRun: &RunRef{RunID: *receipt.RunID}, SourceFactIndex: &index, Reason: "invalid missing role"}}})
				if e == nil {
					t.Fatal("failed fact role generated an error")
				}
			}
			if strings.Contains(string(m.tables["interview_assessment_runs"][0]["payload_json"].([]byte)), "private API") {
				t.Fatal("raw error leaked")
			}
			v, e = r.Finalize(testContext, k, meta(t, r, k, "end"), FinalizeCommand{EndEventID: "end", Reason: "retain explicit terminal assessment", Unanswered: []int32{}})
			requireOK(t, v, e)
			bundle, e := r.LoadReadyBundle(testContext, k)
			bundle = requireOK(t, bundle, e)
			if len(bundle.TerminalAssessments) != 1 || bundle.TerminalAssessments[0].Status != c.Assessment.Status {
				t.Fatal("ready bundle hid failures")
			}
		})
	}
}

func TestRejectedInputsAndRestorationCorruption(t *testing.T) {
	for _, kind := range []string{"snapshot", "projection", "source_answer", "event_order", "canonical_hash", "role_projection", "journal"} {
		t.Run(kind, func(t *testing.T) {
			r, m, k := setup(t)
			initial(t, r, k)
			answer(m, k, 1, "first question", "claim")
			l := current(t, r, k)
			c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
			discover(&c, "discovery")
			v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "evaluate", ExpectedVersion: l.Snapshot.Version}, c)
			requireOK(t, v, e)
			switch kind {
			case "snapshot":
				m.tables["interview_state_sessions"][0]["snapshot_json"] = []byte(`{}`)
			case "projection":
				m.tables["interview_state_sessions"][0]["published_count"] = int64(0)
			case "source_answer":
				m.tables["interview_dialogues"][0]["answer"] = "changed"
			case "event_order":
				m.tables["interview_state_events"][1]["event_seq"] = int64(7)
			case "canonical_hash":
				m.tables["interview_question_publications"][0]["canonical_content_hash"] = strings.Repeat("0", 64)
			case "role_projection":
				m.tables["interview_assessment_runs"][0]["quality_status"] = "failed"
			case "journal":
				m.tables["interview_state_sessions"][0]["commands_json"] = []byte(`{}`)
			}
			if _, e = r.LoadOwned(testContext, k); !errors.Is(e, ErrCorruptState) {
				t.Fatal("corrupt source accepted", e)
			}
		})
	}
}

func TestInvalidEvaluationAndQuestionGates(t *testing.T) {
	for _, kind := range []string{"bad_input_hash", "wrong_fact", "unknown_discovery", "stop_with_question", "decision_from_failed", "wrong_fact_index", "wrong_base", "late_version"} {
		t.Run(kind, func(t *testing.T) {
			r, m, k := setup(t)
			initial(t, r, k)
			answer(m, k, 1, "first question", "claim")
			l := current(t, r, k)
			c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
			discover(&c, "discovery")
			metadata := CommandMeta{ID: "invalid", ExpectedVersion: l.Snapshot.Version}
			switch kind {
			case "bad_input_hash":
				c.Assessment.Input.Current.AnswerHash = strings.Repeat("0", 64)
			case "wrong_fact":
				c.Events[0].Fact.Claim = "not the saved claim"
			case "unknown_discovery":
				c.Events[0].Fact.Verdict = intervieweval.VerdictUnknown
				c.Events[0].Fact.Severity = intervieweval.SeverityNone
			case "stop_with_question":
				c.Assessment.WorkflowStatus = p.Stopped
			case "decision_from_failed":
				c.Assessment.Status = p.AssessmentCanceled
				c.Assessment.Error = p.CaptureError(context.Canceled, p.StageAssessment)
			case "wrong_fact_index":
				*c.Events[0].SourceFactIndex = 5
				c.Events[0].FactIndex = 5
			case "wrong_base":
				c.Assessment.Decision.BaseVersion++
			case "late_version":
				metadata.ExpectedVersion--
			}
			before := cloneTables(m.tables)
			if _, err := r.CommitEvaluation(testContext, k, metadata, c); err == nil || !reflect.DeepEqual(before, m.tables) {
				t.Fatal("invalid command committed")
			}
		})
	}
	r, m, k := setup(t)
	initial(t, r, k)
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
	discover(&c, "discovery")
	v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "assess", ExpectedVersion: l.Snapshot.Version}, c)
	receipt := requireOK(t, v, e)
	_, e = r.PrepareQuestion(testContext, k, meta(t, r, k, "wrong-question"), PrepareQuestionCommand{QuestionIndex: 2, QuestionText: "not generated text", TopicID: "Topic-A", Strategy: strategy.Corrective, SourceRunID: receipt.RunID, TargetErrorID: interviewstate.ErrorID(k.SessionID, 1, 0)})
	if e == nil {
		t.Fatal("mismatched generated hash accepted")
	}
}

func TestFinalizeLastAnswerGateAndUnanswered(t *testing.T) {
	r, m, k := setup(t)
	initial(t, r, k)
	answer(m, k, 1, "first question", "claim")
	_, e := r.Finalize(testContext, k, meta(t, r, k, "premature"), FinalizeCommand{EndEventID: "end", Reason: "premature", Unanswered: []int32{}})
	if !errors.Is(e, ErrNotReady) {
		t.Fatal("last answer bypassed assessment gate", e)
	}
	r, _, k = setup(t)
	initial(t, r, k)
	_, e = r.Finalize(testContext, k, meta(t, r, k, "missing-ack"), FinalizeCommand{EndEventID: "end", Reason: "end", Unanswered: []int32{}})
	if e == nil {
		t.Fatal("unanswered silently treated as assessed")
	}
	v, e := r.Finalize(testContext, k, meta(t, r, k, "explicit-ack"), FinalizeCommand{EndEventID: "end", Reason: "explicit unanswered", Unanswered: []int32{1}})
	requireOK(t, v, e)
	b, e := r.LoadReadyBundle(testContext, k)
	b = requireOK(t, b, e)
	mustEqual(t, b.Unanswered, []int32{1})
	if len(b.TerminalAssessments) != 0 {
		t.Fatal("unanswered fabricated an assessment")
	}
}

func TestJSONAuthorityAndProjectionRoundTrip(t *testing.T) {
	r, m, k := setup(t)
	initial(t, r, k)
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
	discover(&c, "discover")
	v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "assessment", ExpectedVersion: l.Snapshot.Version}, c)
	requireOK(t, v, e)
	// MySQL normalizes JSON object key order; DTO decoding/hash must not rely
	// on stored JSON byte order. RawMessage avoids any float64 ID conversion.
	for _, table := range []string{"interview_state_sessions", "interview_assessment_runs", "interview_state_events"} {
		for _, row := range m.tables[table] {
			col := "payload_json"
			if table == "interview_state_sessions" {
				col = "snapshot_json"
			}
			var object map[string]json.RawMessage
			if json.Unmarshal(row[col].([]byte), &object) != nil {
				t.Fatal("fixture JSON")
			}
			raw, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			row[col] = raw
		}
	}
	l = current(t, r, k)
	if l.Snapshot.CanonicalRuns[0] != l.Sources.CanonicalRuns[0] || l.Sources.Runs[0].Decision.BaseVersion != 4 || l.Sources.Runs[0].GeneratedQuestionHash == nil {
		t.Fatal("necessary DTO fields lost")
	}
}

func TestGenerationFailureNeverPublishes(t *testing.T) {
	r, m, k := setup(t)
	initial(t, r, k)
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	c := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
	c.Assessment.WorkflowStatus = p.InterviewerFailed
	c.Assessment.GeneratedQuestionHash = nil
	c.Assessment.WorkflowError = p.CaptureError(errors.New("private response"), p.StageInterviewer)
	v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "generation-failed", ExpectedVersion: l.Snapshot.Version}, c)
	receipt := requireOK(t, v, e)
	after := current(t, r, k)
	beforeBudget, e := l.State.Budget()
	beforeBudget = requireOK(t, beforeBudget, e)
	afterBudget, e := after.State.Budget()
	afterBudget = requireOK(t, afterBudget, e)
	if beforeBudget != afterBudget {
		t.Fatal("generation failure consumed a budget")
	}
	if after.State.Published != 1 || len(after.Publications) != 1 {
		t.Fatal("generation failure published a question")
	}
	_, e = r.PrepareQuestion(testContext, k, meta(t, r, k, "false-draft"), PrepareQuestionCommand{QuestionIndex: 2, QuestionText: "next", TopicID: "Topic-A", Strategy: strategy.Corrective, SourceRunID: receipt.RunID, TargetErrorID: interviewstate.ErrorID(k.SessionID, 1, 0)})
	if e == nil {
		t.Fatal("failed generation became a prepared question")
	}
}
