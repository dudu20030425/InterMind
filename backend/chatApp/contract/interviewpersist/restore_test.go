package interviewpersist

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

type recoveryFixture struct {
	snapshot SnapshotDTO
	events   []EventDTO
	sources  SourceData
	state    interviewstate.State
}

func recovery(t *testing.T, outcome interviewstate.Kind) recoveryFixture {
	t.Helper()
	scope := scopeFixture()
	s := SourceData{Dialogues: []DialogueSource{}, Runs: []AssessmentDTO{}, CanonicalRuns: []CanonicalRun{}}
	for i := int32(1); i <= 3; i++ {
		s.Dialogues = append(s.Dialogues, DialogueSource{Scope: scope, ID: uint64(i), QuestionIndex: i, Question: "测试问题", Answer: "原始主张"})
	}
	for i := int32(1); i <= 3; i++ {
		ref, e := Reference(s.Dialogues[i-1])
		ref = require(t, ref, e)
		in := InputDTO{SchemaVersion: SchemaV1, Domain: "Python", Difficulty: "高级", Current: ref, History: []DialogueRef{}}
		for j := int32(1); j < i; j++ {
			r, e := Reference(s.Dialogues[j-1])
			in.History = append(in.History, require(t, r, e))
		}
		verdict := intervieweval.VerdictIncorrect
		if i == 2 {
			switch outcome {
			case interviewstate.Corrected:
				verdict = intervieweval.VerdictCorrect
			case interviewstate.Unconfirmed:
				verdict = intervieweval.VerdictUnknown
			}
		}
		fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{claimFixture("原始主张", verdict)}}
		if i == 3 {
			fact = intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}
		}
		p := parallelFixture(true, true, fact)
		p.QuestionIndex = i
		if i == 2 && outcome == interviewstate.VerificationFailed {
			p.Fact.Status = "failed"
			p.Fact.Value = nil
			p.Fact.Err = errors.New("failure")
		}
		budget := strategy.Budget{MaxFollowUps: 1, RemainingQuestions: int(3 - i)}
		if i == 2 {
			budget.FollowUpsUsed = 1
		}
		raw, e := ResolveInput(scope, in, s)
		raw = require(t, raw, e)
		d, e := strategy.Route(context.Background(), strategy.Request{Input: raw, Assessment: p, Budget: budget})
		d = require(t, d, e)
		r := interviewworkflow.Result{Assessment: p, Decision: d}
		if i < 3 {
			r.Question = &interviewnext.Question{QuestionText: "生成问题"}
		}
		a, e := FromWorkflow(scope, uint64(i)*10, "original", in, uint64(i), budget, r, s)
		a = require(t, a, e)
		s.Runs = append(s.Runs, a)
		pin, err := Pin(a)
		s.CanonicalRuns = append(s.CanonicalRuns, require(t, pin, err))
	}
	state, e := interviewstate.New(scope.SessionID, 3, 1)
	state = require(t, state, e)
	events := []EventDTO{}
	apply := func(e interviewstate.Event, source *FactSource) {
		t.Helper()
		seq := uint64(len(events) + 1)
		dto, err := FromEvent(scope, seq, seq, e, source, s)
		dto = require(t, dto, err)
		events = append(events, dto)
		state, err = interviewstate.Apply(state, e)
		if err != nil {
			t.Fatal(err)
		}
	}
	base := func(id string, k interviewstate.Kind, q int32) interviewstate.Event {
		return interviewstate.Event{ID: id, SessionID: scope.SessionID, TopicID: "Topic-A", Kind: k, QuestionIndex: q, Reason: "调用方显式依据"}
	}
	first := base("publish-1", interviewstate.QuestionPublished, 1)
	first.Strategy = strategy.NewTopic
	apply(first, nil)
	discover := base("discover", interviewstate.Discover, 1)
	discover.Fact = &s.Runs[0].Fact.Value.Claims[0]
	discover.Answer = s.Dialogues[0].Answer
	apply(discover, &FactSource{RunID: 10, FactIndex: 0})
	id := interviewstate.ErrorID(scope.SessionID, 1, 0)
	second := base("publish-2", interviewstate.QuestionPublished, 2)
	second.Strategy = strategy.Corrective
	second.TargetErrorID = id
	apply(second, nil)
	feedback := base("feedback", outcome, 2)
	feedback.TargetErrorID = id
	var source *FactSource
	if outcome != interviewstate.VerificationFailed {
		feedback.Fact = &s.Runs[1].Fact.Value.Claims[0]
		feedback.Answer = s.Dialogues[1].Answer
		source = &FactSource{RunID: 20, FactIndex: 0}
	}
	apply(feedback, source)
	third := base("publish-3", interviewstate.QuestionPublished, 3)
	third.TopicID = "Topic-B"
	third.Strategy = strategy.NewTopic
	apply(third, nil)
	end := base("end", interviewstate.InterviewEnded, 3)
	end.TopicID = "Topic-B"
	apply(end, nil)
	bindings := []ErrorSource{{ErrorID: id, Source: FactSource{RunID: 10, FactIndex: 0}}}
	snapshot, e := FromState(scope, 8, state, events, bindings, s)
	snapshot = require(t, snapshot, e)
	return recoveryFixture{snapshot, events, s, state}
}

func TestOrderedRecoveryAndIdempotency(t *testing.T) {
	for _, kind := range []interviewstate.Kind{interviewstate.Corrected, interviewstate.PartlyCorrected, interviewstate.StillIncorrect, interviewstate.Unconfirmed, interviewstate.VerificationFailed} {
		t.Run(string(kind), func(t *testing.T) {
			f := recovery(t, kind)
			before := cloneFixture(t, f)
			out, e := Restore(f.snapshot, f.events, f.sources)
			out = require(t, out, e)
			if !reflect.DeepEqual(out, f.state) {
				t.Fatal("replay did not restore full state")
			}
			published, e := eventValue(f.events[2], f.sources)
			published = require(t, published, e)
			again, e := interviewstate.Apply(out, published)
			again = require(t, again, e)
			if !reflect.DeepEqual(out, again) || again.Published != 3 || len(again.Events) != 6 {
				t.Fatal("replay consumed budget twice")
			}
			id := interviewstate.ErrorID(f.snapshot.Scope.SessionID, 1, 0)
			r := out.Errors[id]
			if r.FollowUps != 1 || len(r.StopReasons) != 2 || r.History[2].Kind != interviewstate.BudgetExhausted || r.History[2].EventID != "publish-2" {
				t.Fatal("derived history or stop reasons lost")
			}
			out.Events["discover"].Fact.Claim = "output mutation"
			r = out.Errors[id]
			r.History[0].Reason = "owned"
			out.Errors[id] = r
			if !reflect.DeepEqual(f, before) {
				t.Fatal("restore mutated or aliased input")
			}
			t.Logf("events=%d published=%d error_status=%s stops=%v", len(again.Events), again.Published, again.Errors[id].Status, again.Errors[id].StopReasons)
		})
	}
}
func cloneFixture(t *testing.T, f recoveryFixture) recoveryFixture {
	t.Helper()
	b, e := Marshal(f.snapshot)
	snapshot, e := Decode[SnapshotDTO](require(t, b, e))
	snapshot = require(t, snapshot, e)
	events := []EventDTO{}
	for _, v := range f.events {
		b, e := Marshal(v)
		v, e = Decode[EventDTO](require(t, b, e))
		events = append(events, require(t, v, e))
	}
	sources := SourceData{Dialogues: append([]DialogueSource{}, f.sources.Dialogues...), Runs: []AssessmentDTO{}, CanonicalRuns: append([]CanonicalRun{}, f.sources.CanonicalRuns...)}
	for _, v := range f.sources.Runs {
		b, e := Marshal(v)
		v, e = Decode[AssessmentDTO](require(t, b, e))
		sources.Runs = append(sources.Runs, require(t, v, e))
	}
	state, e := Restore(snapshot, events, sources)
	state = require(t, state, e)
	return recoveryFixture{snapshot, events, sources, state}
}
func TestRejectCorruptRecovery(t *testing.T) {
	cases := map[string]func(*recoveryFixture){
		"audit_only_event_id_changed": func(f *recoveryFixture) { f.events[0].EventID = "renamed" },
		"audit_only_reason_changed":   func(f *recoveryFixture) { f.events[0].Reason = "altered" },
		"missing_event":               func(f *recoveryFixture) { f.events = f.events[:len(f.events)-1] },
		"wrong_sequence":              func(f *recoveryFixture) { f.events[0], f.events[1] = f.events[1], f.events[0] },
		"sequence_gap":                func(f *recoveryFixture) { f.events[1].EventSeq = 3 },
		"duplicate_id":                func(f *recoveryFixture) { f.events[1].EventID = f.events[0].EventID },
		"unknown_event_schema":        func(f *recoveryFixture) { f.events[1].SchemaVersion = 2 },
		"foreign_user":                func(f *recoveryFixture) { f.events[1].Scope.UserID = 1 },
		"foreign_session":             func(f *recoveryFixture) { f.events[1].Scope.SessionID = "other" },
		"foreign_report":              func(f *recoveryFixture) { f.sources.Dialogues[0].Scope.ReportID = 1 },
		"source_answer_changed":       func(f *recoveryFixture) { f.sources.Dialogues[0].Answer += " changed" },
		"source_question_changed":     func(f *recoveryFixture) { f.sources.Dialogues[0].Question += " changed" },
		"source_index":                func(f *recoveryFixture) { f.events[1].Source.FactIndex = 99 },
		"source_run":                  func(f *recoveryFixture) { f.events[1].Source.RunID = 20 },
		"fact_content_changed":        func(f *recoveryFixture) { f.events[1].Fact.Claim = "different" },
		"binding_changed":             func(f *recoveryFixture) { f.snapshot.ErrorSources[0].Source.RunID = 20 },
		"latest_changed":              func(f *recoveryFixture) { f.snapshot.Errors[0].Latest.Reason = "corrupt" },
		"history_changed":             func(f *recoveryFixture) { f.snapshot.Errors[0].History[1].Reason = "corrupt" },
		"history_from_changed":        func(f *recoveryFixture) { f.snapshot.Errors[0].History[1].From = "resolved" },
		"stop_reason_changed":         func(f *recoveryFixture) { f.snapshot.Errors[0].StopReasons = f.snapshot.Errors[0].StopReasons[:1] },
		"budget_changed":              func(f *recoveryFixture) { f.snapshot.Budget.RemainingQuestions = 1 },
		"future_version":              func(f *recoveryFixture) { f.events[0].AppliedVersion = 99 },
		"old_commit_version":          func(f *recoveryFixture) { f.events[3].AppliedVersion = 1 },
		"unknown_snapshot_schema":     func(f *recoveryFixture) { f.snapshot.SchemaVersion = 2 },
		"missing_canonical":           func(f *recoveryFixture) { f.snapshot.CanonicalRuns = f.snapshot.CanonicalRuns[:2] },
		"duplicate_canonical": func(f *recoveryFixture) {
			f.sources.CanonicalRuns = append(f.sources.CanonicalRuns, f.sources.CanonicalRuns[0])
		},
		"future_decision_base": func(f *recoveryFixture) { f.sources.Runs[0].Decision.BaseVersion = 99 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := recovery(t, interviewstate.Corrected)
			mutate(&f)
			// For structural/source checks, update the untrusted digest so that
			// rejection must come from replay/association validation itself.
			if name != "audit_only_event_id_changed" && name != "audit_only_reason_changed" {
				if digest, err := ledgerDigest(f.events); err == nil {
					f.snapshot.LedgerHash = digest
				}
			}
			if _, e := Restore(f.snapshot, f.events, f.sources); e == nil {
				t.Fatal("accepted corrupt state")
			}
		})
	}
}

func TestCanonicalCannotBeReplaced(t *testing.T) {
	f := recovery(t, interviewstate.Corrected)
	original := f.sources.Runs[0]
	b, e := Marshal(original)
	replacement, e := Decode[AssessmentDTO](require(t, b, e))
	replacement = require(t, replacement, e)
	replacement.RunID = 11
	replacement.AttemptID = "reevaluation"
	f.sources.Runs = append(f.sources.Runs, replacement)
	// Even a semantically identical new attempt must not replace the pinned run.
	f.events[1].Source.RunID = 11
	f.snapshot.ErrorSources[0].Source.RunID = 11
	if _, e = Restore(f.snapshot, f.events, f.sources); e == nil {
		t.Fatal("reassessment replaced stable error origin")
	}
}
func TestSnapshotHashOrdering(t *testing.T) {
	f := recovery(t, interviewstate.Corrected)
	before := cloneFixture(t, f)
	h, e := Hash(f.snapshot)
	h = require(t, h, e)
	x := before.snapshot
	x.Topics[0], x.Topics[1] = x.Topics[1], x.Topics[0]
	x.Questions[0], x.Questions[1] = x.Questions[1], x.Questions[0]
	x.CanonicalRuns[0], x.CanonicalRuns[1] = x.CanonicalRuns[1], x.CanonicalRuns[0]
	h2, e := Hash(x)
	h2 = require(t, h2, e)
	if h != h2 {
		t.Fatal("unordered registry changed canonical hash")
	}
	x.Errors[0].History[0], x.Errors[0].History[1] = x.Errors[0].History[1], x.Errors[0].History[0]
	h3, e := Hash(x)
	h3 = require(t, h3, e)
	if h3 == h {
		t.Fatal("history order ignored by hash")
	}
	if f.snapshot.Errors[0].History[0].Kind != interviewstate.Discover {
		t.Fatal("hash mutated original history")
	}
}
func TestEmptyAndEventSourceRules(t *testing.T) {
	scope := scopeFixture()
	s, e := interviewstate.New(scope.SessionID, 20, 2)
	s = require(t, s, e)
	x, e := FromState(scope, 0, s, []EventDTO{}, nil, SourceData{})
	x = require(t, x, e)
	out, e := Restore(x, []EventDTO{}, SourceData{})
	out = require(t, out, e)
	if out.Topics == nil || out.Events == nil || x.Errors == nil {
		t.Fatal("empty registries became nil")
	}
	f := recovery(t, interviewstate.Unconfirmed)
	unknown := f.events[3]
	unknown.Kind = interviewstate.Discover
	unknown.FactIndex = 0
	if _, err := Marshal(unknown); err == nil {
		t.Fatal("unknown became incorrect discovery")
	}
	event, e := eventValue(f.events[1], f.sources)
	event = require(t, event, e)
	event.Answer = "原始" // a substring is not the canonical answer
	if _, err := FromEvent(scope, 2, 2, event, f.events[1].Source, f.sources); err == nil {
		t.Fatal("partial answer accepted")
	}
	event, e = eventValue(f.events[1], f.sources)
	event = require(t, event, e)
	source := *f.events[1].Source
	dto, e := FromEvent(scope, 2, 2, event, &source, f.sources)
	dto = require(t, dto, e)
	event.Fact.Claim = "caller mutation"
	source.RunID = 999
	if dto.Fact.Claim == event.Fact.Claim || dto.Source.RunID == 999 {
		t.Fatal("event constructor retained aliases")
	}
}
