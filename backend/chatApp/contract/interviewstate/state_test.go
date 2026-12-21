package interviewstate

import (
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func fact() *intervieweval.FactCheckResult {
	return &intervieweval.FactCheckResult{Quote: "原始技术主张", Claim: "标准化主张", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2, Reason: "调用方提供的模型初步核验", Correction: "测试修正及条件"}
}
func evt(s State, id string, k Kind) Event {
	return Event{ID: id, SessionID: s.SessionID, TopicID: s.CurrentTopic, Kind: k, QuestionIndex: s.Published, Reason: "调用方显式事件依据"}
}
func must(t *testing.T, s State, e Event) State {
	t.Helper()
	before := clone(s)
	eventBefore := copyEvent(e)
	out, err := Apply(s, e)
	if err != nil {
		t.Fatalf("%s: %v", e.ID, err)
	}
	if !reflect.DeepEqual(s, before) || !reflect.DeepEqual(e, eventBefore) {
		t.Fatal("input state/event mutated")
	}
	return out
}
func rejected(t *testing.T, s State, e Event) {
	t.Helper()
	before := clone(s)
	if _, err := Apply(s, e); err == nil {
		t.Fatalf("accepted invalid event %+v", e)
	}
	if !reflect.DeepEqual(s, before) {
		t.Fatal("failed transition mutated input")
	}
}
func publish(t *testing.T, s State, id, topic, target string, strategyID strategy.Strategy) State {
	e := evt(s, id, QuestionPublished)
	e.QuestionIndex++
	e.TopicID, e.TargetErrorID, e.Strategy = topic, target, strategyID
	return must(t, s, e)
}
func fixture(t *testing.T, total int32, limit int) (State, string) {
	t.Helper()
	s, err := New("session", total, limit)
	if err != nil {
		t.Fatal(err)
	}
	s = publish(t, s, "initial", "topic-A", "", strategy.NewTopic)
	e := evt(s, "discovery", Discover)
	e.Fact, e.Answer, e.FactIndex = fact(), fact().Quote, 0
	s = must(t, s, e)
	return s, ErrorID(s.SessionID, 1, 0)
}

func TestCorrectionOutcomeTable(t *testing.T) {
	for _, tc := range []struct {
		kind   Kind
		status Status
	}{{Corrected, Resolved}, {PartlyCorrected, Partial}, {StillIncorrect, Unresolved}, {Unconfirmed, Challenged}, {VerificationFailed, Challenged}} {
		t.Run(string(tc.kind), func(t *testing.T) {
			s, id := fixture(t, 20, 2)
			s = publish(t, s, "followup", "topic-A", id, strategy.Corrective)
			e := evt(s, "assessment", tc.kind)
			e.TargetErrorID = id
			s = must(t, s, e)
			r := s.Errors[id]
			if r.Status != tc.status || r.FollowUps != 1 || r.Latest.Kind != tc.kind || r.Latest.Reason != e.Reason || r.Original.Verdict != intervieweval.VerdictIncorrect {
				t.Fatalf("wrong outcome: %+v", r)
			}
			if len(s.Errors) != 1 {
				t.Fatal("uncertainty/failure created a new error")
			}
			t.Logf("TRANSITION kind=%s state=%s observation=%s actual_followups=%d", tc.kind, r.Status, r.Latest.Kind, r.FollowUps)
		})
	}
}

func TestUserEndedSessionRejectsLateCorrectionResolution(t *testing.T) {
	s, id := fixture(t, 20, 2)
	s = publish(t, s, "followup", "topic-A", id, strategy.Corrective)
	end := evt(s, "user-ended", InterviewEnded)
	s = must(t, s, end)
	if !s.Ended || s.Errors[id].Status != Challenged {
		t.Fatalf("user end state=%+v", s)
	}
	late := evt(s, "late-corrected", Corrected)
	late.TargetErrorID = id
	late.Fact = fact()
	late.Fact.Verdict = intervieweval.VerdictCorrect
	late.Fact.Severity = intervieweval.SeverityNone
	late.Fact.Correction = ""
	late.Answer = late.Fact.Quote
	rejected(t, s, late)
	if s.Errors[id].Status == Resolved {
		t.Fatal("late correction resolved error after user end")
	}
}

func TestPlanningFailureAndIdempotency(t *testing.T) {
	s, id := fixture(t, 20, 2)
	for _, kind := range []Kind{QuestionPlanned, GenerationFailed} {
		e := evt(s, string(kind), kind)
		e.QuestionIndex++
		e.Strategy = strategy.Corrective
		e.TargetErrorID = id
		s = must(t, s, e)
		if s.Published != 1 || s.Errors[id].FollowUps != 0 || s.Errors[id].Status != Detected {
			t.Fatal("unissued question consumed state")
		}
	}
	e := evt(s, "published-once", QuestionPublished)
	e.QuestionIndex++
	e.Strategy = strategy.Corrective
	e.TargetErrorID = id
	s = must(t, s, e)
	before := clone(s)
	s = must(t, s, e)
	if !reflect.DeepEqual(s, before) {
		t.Fatal("duplicate publication changed counters/history")
	}
	correct := evt(s, "corrected", Corrected)
	correct.TargetErrorID = id
	s = must(t, s, correct)
	end := evt(s, "end", InterviewEnded)
	s = must(t, s, end)
	before = clone(s)
	s = must(t, s, e)
	if !reflect.DeepEqual(s, before) {
		t.Fatal("late replay overwrote newer resolved/end state")
	}
	conflict := e
	conflict.Reason = "different payload"
	rejected(t, s, conflict)
	if s.Published != 2 || s.Errors[id].FollowUps != 1 || s.Errors[id].Status != Resolved {
		t.Fatal("idempotent replay lost state")
	}
}

func TestBudgetTopicSwitchAndFinalEvaluation(t *testing.T) {
	s, id := fixture(t, 3, 1)
	s = publish(t, s, "challenge", "topic-A", id, strategy.Corrective)
	r := s.Errors[id]
	if r.Status != Challenged || !r.Stopped() || r.StopReasons[0] != TopicBudgetExhausted {
		t.Fatal("exhaustion lost lifecycle/stop reason")
	}
	b, err := s.Budget()
	if err != nil || b.FollowUpsUsed != 1 || b.MaxFollowUps != 1 || b.RemainingQuestions != 1 {
		t.Fatalf("budget %+v / %v", b, err)
	}
	stop := evt(s, "budget", BudgetExhausted)
	s = must(t, s, stop)
	e := evt(s, "over-limit", QuestionPublished)
	e.QuestionIndex++
	e.Strategy = strategy.Deepening
	rejected(t, s, e)
	s = publish(t, s, "topic-switch", "topic-B", "", strategy.NewTopic)
	b, err = s.Budget()
	if err != nil || b.FollowUpsUsed != 0 || b.RemainingQuestions != 0 || len(s.Errors) != 1 || s.Errors[id].Status != Challenged {
		t.Fatal("switch lost old errors or mixed budgets")
	}
	// The last published answer can still discover errors with no remaining slots.
	d := evt(s, "last-answer", Discover)
	d.Fact, d.Answer, d.FactIndex = fact(), fact().Quote, 1
	s = must(t, s, d)
	lastID := ErrorID(s.SessionID, 3, 1)
	if s.Errors[lastID].Status != Detected {
		t.Fatal("last answer evaluation discarded")
	}
	next := evt(s, "no-more", QuestionPublished)
	next.QuestionIndex++
	next.Strategy, next.TopicID = strategy.NewTopic, "topic-C"
	rejected(t, s, next)
	end := evt(s, "end", InterviewEnded)
	s = must(t, s, end)
	if !s.Ended || s.Errors[id].Status != Challenged || s.Errors[lastID].Status != Detected || len(s.Errors[id].StopReasons) != 2 {
		t.Fatal("end resolved/lost historical errors")
	}
	b, _ = s.Budget()
	if b.RemainingQuestions != 0 {
		t.Fatal("ended session exposes slots")
	}
	late := evt(s, "late-assessment", Unconfirmed)
	late.TargetErrorID = lastID
	rejected(t, s, late)
	// Budget stopped prevents more publications, but not the final linked evaluation.
	s, id = fixture(t, 2, 1)
	s = publish(t, s, "last-followup", "topic-A", id, strategy.Corrective)
	resolved := evt(s, "last-correction", Corrected)
	resolved.TargetErrorID = id
	s = must(t, s, resolved)
	if s.Errors[id].Status != Resolved || !s.Errors[id].Stopped() {
		t.Fatal("final correction lost budget stop history")
	}
}

func TestAllFollowupStrategiesAndConfiguration(t *testing.T) {
	for _, st := range []strategy.Strategy{strategy.Corrective, strategy.Clarification, strategy.Deepening} {
		s, id := fixture(t, 20, 2)
		target := ""
		if st == strategy.Corrective {
			target = id
		}
		s = publish(t, s, "follow", "topic-A", target, st)
		b, _ := s.Budget()
		if b.FollowUpsUsed != 1 || b.RemainingQuestions != 18 {
			t.Fatalf("strategy %s budget %+v", st, b)
		}
	}
	for _, limit := range []int{0, 2, 100} {
		s, err := New("s", 20, limit)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := s.Budget()
		if b.MaxFollowUps != limit || b.RemainingQuestions != 20 {
			t.Fatal("hardcoded limit")
		}
	}
	if _, err := New("", 20, 2); err == nil {
		t.Fatal("blank session")
	}
	if _, err := New("s", -1, 2); err == nil {
		t.Fatal("negative total")
	}
	if _, err := New("s", 20, -1); err == nil {
		t.Fatal("negative followups")
	}
}

func TestInvalidTransitionsAndAssociation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Event)
	}{
		{"wrong_session", func(e *Event) { e.SessionID = "other" }},
		{"wrong_topic", func(e *Event) { e.TopicID = "other" }},
		{"wrong_target", func(e *Event) { e.TargetErrorID = "other" }},
		{"missing_reason", func(e *Event) { e.Reason = "" }},
		{"unknown_kind", func(e *Event) { e.Kind = "automatic_correct_label" }},
		{"unpublished_question", func(e *Event) { e.QuestionIndex = 3 }},
		{"not_linked_question", func(e *Event) { e.QuestionIndex = 1 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, id := fixture(t, 20, 2)
			s = publish(t, s, "follow", "topic-A", id, strategy.Corrective)
			e := evt(s, "outcome", Corrected)
			e.TargetErrorID = id
			tc.change(&e)
			rejected(t, s, e)
		})
	}
	s, id := fixture(t, 20, 2)
	e := evt(s, "premature-resolution", Corrected)
	e.TargetErrorID = id
	rejected(t, s, e)
	e = evt(s, "invalid-discovery", Discover)
	e.Fact, e.Answer = fact(), fact().Quote
	e.Fact.Verdict, e.Fact.Severity = intervieweval.VerdictUnknown, intervieweval.SeverityNone
	rejected(t, s, e)
	e = evt(s, "wrong-ID", Discover)
	e.Fact, e.Answer = fact(), fact().Quote
	e.FactIndex = 1
	e.TargetErrorID = id
	rejected(t, s, e)
	e = evt(s, "premature-budget", BudgetExhausted)
	rejected(t, s, e)
	s = publish(t, s, "challenge", "topic-A", id, strategy.Corrective)
	e = evt(s, "unknown-is-not-resolved", Corrected)
	e.TargetErrorID = id
	e.Fact = fact()
	e.Fact.Verdict, e.Fact.Severity = intervieweval.VerdictUnknown, intervieweval.SeverityNone
	e.Answer = e.Fact.Quote
	rejected(t, s, e)
	e.Kind = VerificationFailed
	rejected(t, s, e)
	e = evt(s, "unconfirmed", Unconfirmed)
	e.TargetErrorID = id
	s = must(t, s, e)
	s = publish(t, s, "clarify-again", "topic-A", id, strategy.Clarification)
	old := evt(s, "stale-old-question", Corrected)
	old.QuestionIndex = 2
	old.TargetErrorID = id
	rejected(t, s, old)
	e = evt(s, "partial", PartlyCorrected)
	e.TargetErrorID = id
	s = must(t, s, e)
	e = evt(s, "resolved", Corrected)
	e.TargetErrorID = id
	s = must(t, s, e)
	e = evt(s, "regress-resolved", StillIncorrect)
	e.TargetErrorID = id
	rejected(t, s, e)
}

func TestStableIdentityAndOwnership(t *testing.T) {
	s, id := fixture(t, 20, 2)
	if id != ErrorID("session", 1, 0) || id == ErrorID("session", 2, 0) || id == ErrorID("other", 1, 0) {
		t.Fatal("unstable identity")
	}
	e := evt(s, "follow", QuestionPublished)
	e.QuestionIndex++
	e.Strategy, e.TargetErrorID = strategy.Corrective, id
	out := must(t, s, e)
	record := out.Errors[id]
	record.History[0].Reason = "caller mutation"
	record.Latest.Fact.Quote = "caller mutation"
	out.Errors[id] = record
	stored := out.Events["discovery"]
	stored.Fact.Quote = "ledger mutation"
	out.Events["discovery"] = stored
	if s.Errors[id].History[0].Reason == "caller mutation" || s.Errors[id].Latest.Fact.Quote == "caller mutation" || s.Events["discovery"].Fact.Quote == "ledger mutation" {
		t.Fatal("states share mutable history/facts")
	}
	if s.Errors[id].Original.Quote != "原始技术主张" {
		t.Fatal("original fact changed")
	}
	forged := clone(s)
	topic := forged.Topics["topic-A"]
	topic.FollowUpsUsed = 1
	forged.Topics["topic-A"] = topic
	if _, err := forged.Budget(); err == nil {
		t.Fatal("inconsistent external state accepted")
	}
}

func TestProgressionAndExplicitEvidence(t *testing.T) {
	s, id := fixture(t, 20, 2)
	s = publish(t, s, "first-challenge", "topic-A", id, strategy.Corrective)
	partial := evt(s, "partly-fixed", PartlyCorrected)
	partial.TargetErrorID = id
	s = must(t, s, partial)
	s = publish(t, s, "second-challenge", "topic-A", id, strategy.Corrective)
	if s.Errors[id].FollowUps != 2 || !s.Errors[id].Stopped() {
		t.Fatal("second actual follow-up count/stop incorrect")
	}
	unknown := evt(s, "unknown", Unconfirmed)
	unknown.TargetErrorID = id
	unknown.Fact = fact()
	unknown.Fact.Verdict, unknown.Fact.Severity = intervieweval.VerdictUnknown, intervieweval.SeverityNone
	unknown.Answer = unknown.Fact.Quote
	s = must(t, s, unknown)
	failed := evt(s, "verification-failed", VerificationFailed)
	failed.TargetErrorID = id
	failed.Reason = "核验执行失败，不得推断纠正情况"
	s = must(t, s, failed)
	if s.Errors[id].Status != Challenged || s.Errors[id].Latest.Kind != VerificationFailed || s.Errors[id].Latest.Fact != nil {
		t.Fatal("failure/unknown confused with unresolved fact")
	}
	correct := evt(s, "explicitly-corrected", Corrected)
	correct.TargetErrorID = id
	correct.Fact = fact()
	correct.Fact.Verdict, correct.Fact.Severity = intervieweval.VerdictCorrect, intervieweval.SeverityNone
	correct.Answer = correct.Fact.Quote
	s = must(t, s, correct)
	if s.Errors[id].Status != Resolved {
		t.Fatal("explicit associated correction not recorded")
	}
	// A correct label without the explicit associated target cannot resolve it.
	missing := correct
	missing.ID = "missing-target"
	missing.TargetErrorID = ""
	rejected(t, s, missing)
	before := clone(s)
	same, err := Apply(s, correct)
	if err != nil || !reflect.DeepEqual(before, same) {
		t.Fatal("evaluation replay added a transition")
	}
}

func TestZeroLimitsAndEventPayloads(t *testing.T) {
	s, err := New("zero", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	e := evt(s, "cannot-publish", QuestionPublished)
	e.QuestionIndex = 1
	e.Strategy, e.TopicID = strategy.NewTopic, "topic"
	rejected(t, s, e)
	s, id := fixture(t, 20, 0)
	if !s.Errors[id].Stopped() || s.Errors[id].Status != Detected {
		t.Fatal("zero follow-up limit not tracked")
	}
	e = evt(s, "cannot-follow", QuestionPublished)
	e.QuestionIndex++
	e.Strategy, e.TargetErrorID = strategy.Corrective, id
	rejected(t, s, e)
	e = evt(s, "bad-budget-target", BudgetExhausted)
	e.TargetErrorID = "unrelated"
	rejected(t, s, e)
	e = evt(s, "bad-end-target", InterviewEnded)
	e.TargetErrorID = id
	rejected(t, s, e)
	e = evt(s, "bad-end-fact", InterviewEnded)
	e.Fact = fact()
	rejected(t, s, e)
	end := evt(s, "ended", InterviewEnded)
	s = must(t, s, end)
	before := clone(s)
	s = must(t, s, end)
	if !reflect.DeepEqual(before, s) {
		t.Fatal("end replay changed history")
	}
	row := s.Errors[id]
	row.StopReasons[0] = SessionEnded
	s.Errors[id] = row
	if before.Errors[id].StopReasons[0] != TopicBudgetExhausted {
		t.Fatal("stop reason slice aliases prior state")
	}
}
