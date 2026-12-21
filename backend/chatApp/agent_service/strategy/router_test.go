package strategy

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// Compile-time assignability proves the router does not create another protocol.
var _ interviewnext.Strategy = Corrective

func fixture() Request {
	q := intervieweval.QualityAssessment{
		Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient,
		Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualityNotApplicable,
		Innovation: intervieweval.QualityNotApplicable,
		Strengths:  []string{"说明了前提"}, Deficiencies: []string{}, FollowUpTopics: []string{},
	}
	f := intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}}
	return Request{
		Input: intervieweval.AssessmentInput{QuestionIndex: 2, Question: "解释技术条件", Answer: "甲；乙；丙；丁", Domain: "Python", Difficulty: "medium",
			History: []intervieweval.DialogueTurn{{QuestionIndex: 1, Question: "背景？", Answer: "历史内容"}}},
		Assessment: feedback.ParallelAssessment{QuestionIndex: 2,
			Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q},
			Fact:    feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &f}},
		Budget: Budget{MaxFollowUps: DefaultMaxFollowUps, RemainingQuestions: 5},
	}
}

func claim(verdict intervieweval.Verdict, severity intervieweval.Severity, quote string) intervieweval.FactCheckResult {
	return intervieweval.FactCheckResult{Quote: quote, Claim: quote, ClaimType: intervieweval.ClaimTypePrinciple,
		Verdict: verdict, Severity: severity, Reason: "测试预设判断理由或无法确认的原因", Correction: "测试修正及适用条件"}
}

func facts(r *Request, claims ...intervieweval.FactCheckResult) {
	r.Assessment.Fact.Value.Status = intervieweval.FactStatusCompleted
	r.Assessment.Fact.Value.Claims = claims
}

func soft(r *Request) { r.Assessment.Quality.Value.Depth = intervieweval.QualityInsufficient }
func failQuality(r *Request) {
	r.Assessment.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Failed, Err: errors.New("quality execution failure")}
}
func failFact(r *Request) {
	r.Assessment.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("fact execution failure")}
}

func clone(r Request) Request {
	if r.Input.History != nil {
		r.Input.History = append([]intervieweval.DialogueTurn{}, r.Input.History...)
	}
	if r.Assessment.Quality.Value != nil {
		q := *r.Assessment.Quality.Value
		if q.Strengths != nil {
			q.Strengths = append([]string{}, q.Strengths...)
		}
		if q.Deficiencies != nil {
			q.Deficiencies = append([]string{}, q.Deficiencies...)
		}
		if q.FollowUpTopics != nil {
			q.FollowUpTopics = append([]string{}, q.FollowUpTopics...)
		}
		r.Assessment.Quality.Value = &q
	}
	if r.Assessment.Fact.Value != nil {
		f := *r.Assessment.Fact.Value
		if f.Claims != nil {
			f.Claims = append([]intervieweval.FactCheckResult{}, f.Claims...)
		}
		r.Assessment.Fact.Value = &f
	}
	return r
}

func TestRoutingPriorityAndPartialResults(t *testing.T) {
	e1 := claim(intervieweval.VerdictIncorrect, intervieweval.SeverityE1, "甲")
	e2 := claim(intervieweval.VerdictIncorrect, intervieweval.SeverityE2, "乙")
	e3 := claim(intervieweval.VerdictIncorrect, intervieweval.SeverityE3, "丙")
	u := claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "丁")
	c := claim(intervieweval.VerdictCorrect, intervieweval.SeverityNone, "甲")
	tests := []struct {
		name     string
		change   func(*Request)
		strategy Strategy
		code     ReasonCode
		index    int
		degraded bool
	}{
		{"no_checkable_claims", func(*Request) {}, NewTopic, NoPriorityIssue, -1, false},
		{"correct_only", func(r *Request) { facts(r, c) }, NewTopic, NoPriorityIssue, -1, false},
		{"E1", func(r *Request) { facts(r, e1) }, NewTopic, MinorFactOnly, -1, false},
		{"E2", func(r *Request) { facts(r, e2) }, Corrective, CoreFactE2, 0, false},
		{"E3", func(r *Request) { facts(r, e3) }, Corrective, CriticalFactE3, 0, false},
		{"E3_over_E2", func(r *Request) { facts(r, e2, e3) }, Corrective, CriticalFactE3, 1, false},
		{"core_over_soft", func(r *Request) { soft(r); facts(r, e2) }, Corrective, CoreFactE2, 0, false},
		{"core_over_unknown", func(r *Request) { facts(r, u, e2) }, Corrective, CoreFactE2, 1, false},
		{"E3_stable_first", func(r *Request) { facts(r, e2, e3, e3) }, Corrective, CriticalFactE3, 1, false},
		{"E2_stable_first", func(r *Request) { facts(r, e1, e2, e2) }, Corrective, CoreFactE2, 1, false},
		{"unknown", func(r *Request) { facts(r, u) }, Clarification, UncertainFact, 0, false},
		{"unknown_stable_first", func(r *Request) { facts(r, c, u, u) }, Clarification, UncertainFact, 1, false},
		{"unknown_over_soft", func(r *Request) { soft(r); facts(r, u) }, Clarification, UncertainFact, 0, false},
		{"soft_only", soft, Deepening, QualityInsufficient, -1, false},
		{"soft_over_E1", func(r *Request) { soft(r); facts(r, e1) }, Deepening, QualityInsufficient, -1, false},
		{"not_applicable", func(r *Request) {
			q := r.Assessment.Quality.Value
			q.Completeness, q.Depth, q.Reasoning = intervieweval.QualityNotApplicable, intervieweval.QualityNotApplicable, intervieweval.QualityNotApplicable
		}, NewTopic, NoPriorityIssue, -1, false},
		{"fact_failed_soft", func(r *Request) { failFact(r); soft(r) }, Deepening, QualityInsufficient, -1, true},
		{"fact_failed_good_quality", failFact, NewTopic, NoPriorityIssue, -1, true},
		{"quality_failed_E3", func(r *Request) { facts(r, e3); failQuality(r) }, Corrective, CriticalFactE3, 0, true},
		{"quality_failed_unknown", func(r *Request) { facts(r, u); failQuality(r) }, Clarification, UncertainFact, 0, true},
		{"quality_failed_no_claims", failQuality, NewTopic, NoPriorityIssue, -1, true},
		{"budget_over_E3", func(r *Request) { facts(r, e3); r.Budget.FollowUpsUsed = 2 }, NewTopic, FollowUpsExhausted, -1, false},
		{"zero_max_disables_followups", func(r *Request) { soft(r); r.Budget.MaxFollowUps = 0 }, NewTopic, FollowUpsExhausted, -1, false},
		{"explicit_large_max", func(r *Request) { soft(r); r.Budget.MaxFollowUps = 100; r.Budget.FollowUpsUsed = 99 }, Deepening, QualityInsufficient, -1, false},
		{"independent_role_timeout", func(r *Request) { failFact(r); r.Assessment.Fact.Err = context.DeadlineExceeded }, NewTopic, NoPriorityIssue, -1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := fixture()
			tt.change(&r)
			before := clone(r)
			var first Decision
			for i := 0; i < 10; i++ {
				d, err := Route(context.Background(), r)
				if err != nil || d.Status != Generate || !d.CanGenerate || d.Strategy != tt.strategy || d.ReasonCode != tt.code || d.Degraded != tt.degraded || d.Reason == "" {
					t.Fatalf("unexpected decision: %+v / %v", d, err)
				}
				if (tt.index < 0 && d.FactIndex != nil) || (tt.index >= 0 && (d.FactIndex == nil || *d.FactIndex != tt.index)) {
					t.Fatalf("incorrect selected fact: %+v", d)
				}
				if i == 0 {
					first = d
				} else if !reflect.DeepEqual(first, d) {
					t.Fatal("non-deterministic decision")
				}
			}
			if !reflect.DeepEqual(before, r) {
				t.Fatal("router mutated input, budget or assessment")
			}
			t.Logf("DECISION strategy=%s reason=%s degraded=%v fact_index=%d repeat=10", first.Strategy, first.ReasonCode, first.Degraded, tt.index)
		})
	}
}

func TestInvalidResultsAndBudgets(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Request)
	}{
		{"overall_error_with_values", func(r *Request) { r.Assessment.Err = context.Canceled }},
		{"both_failed", func(r *Request) { failQuality(r); failFact(r) }},
		{"zero_assessment", func(r *Request) { r.Assessment = feedback.ParallelAssessment{} }},
		{"wrong_index", func(r *Request) { r.Assessment.QuestionIndex++ }},
		{"invalid_input", func(r *Request) { r.Input.Answer = "" }},
		{"quality_missing_value", func(r *Request) { r.Assessment.Quality.Value = nil }},
		{"fact_missing_value", func(r *Request) { r.Assessment.Fact.Value = nil }},
		{"success_with_error", func(r *Request) { r.Assessment.Quality.Err = errors.New("failure") }},
		{"failed_with_value", func(r *Request) {
			r.Assessment.Fact.Status = feedback.Failed
			r.Assessment.Fact.Err = errors.New("failure")
		}},
		{"failed_without_error", func(r *Request) { failFact(r); r.Assessment.Fact.Err = nil }},
		{"not_started", func(r *Request) { r.Assessment.Quality.Status = feedback.NotStarted }},
		{"canceled_role", func(r *Request) {
			failFact(r)
			r.Assessment.Fact.Status = feedback.Canceled
			r.Assessment.Fact.Err = context.Canceled
		}},
		{"unknown_status", func(r *Request) { r.Assessment.Quality.Status = "running" }},
		{"zero_quality", func(r *Request) { *r.Assessment.Quality.Value = intervieweval.QualityAssessment{} }},
		{"zero_fact", func(r *Request) { *r.Assessment.Fact.Value = intervieweval.FactAssessment{} }},
		{"invalid_fact_quote", func(r *Request) {
			facts(r, claim(intervieweval.VerdictUnknown, intervieweval.SeverityNone, "历史内容"))
		}},
		{"invalid_severity", func(r *Request) { facts(r, claim(intervieweval.VerdictCorrect, intervieweval.SeverityE3, "甲")) }},
		{"negative_used", func(r *Request) { r.Budget.FollowUpsUsed = -1 }},
		{"negative_max", func(r *Request) { r.Budget.MaxFollowUps = -1 }},
		{"negative_remaining", func(r *Request) { r.Budget.RemainingQuestions = -1 }},
		{"used_above_max", func(r *Request) { r.Budget.FollowUpsUsed = 3 }},
		{"zero_remaining_does_not_hide_failure", func(r *Request) { r.Budget.RemainingQuestions = 0; failQuality(r); failFact(r) }},
		{"zero_remaining_does_not_hide_invalid_budget", func(r *Request) { r.Budget.RemainingQuestions = 0; r.Budget.FollowUpsUsed = -1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := fixture()
			tt.change(&r)
			before := clone(r)
			d, err := Route(context.Background(), r)
			if err == nil || !reflect.DeepEqual(d, Decision{}) {
				t.Fatalf("unexpected (%+v, %v)", d, err)
			}
			if !reflect.DeepEqual(r, before) {
				t.Fatal("input ownership changed")
			}
			if tt.name == "both_failed" && !errors.Is(err, feedback.ErrAllAssessmentsFailed) {
				t.Fatal("lost aggregate failure sentinel")
			}
			if tt.name == "overall_error_with_values" && !errors.Is(err, context.Canceled) {
				t.Fatal("lost parent execution error")
			}
		})
	}
}

func TestDegradedBothFailureUsesSafeNewTopicFallback(t *testing.T) {
	r := fixture()
	failQuality(&r)
	failFact(&r)
	r.Assessment.Err = nil
	r.Assessment.Degraded = true
	d, err := Route(context.Background(), r)
	if err != nil || d.Status != Generate || !d.CanGenerate || d.Strategy != NewTopic ||
		d.ReasonCode != NoPriorityIssue || !d.Degraded || d.FactIndex != nil {
		t.Fatalf("degraded fallback decision=%+v err=%v", d, err)
	}
}

func TestStopAndParentCancellation(t *testing.T) {
	for _, partial := range []bool{false, true} {
		r := fixture()
		if partial {
			failFact(&r)
		}
		r.Budget.RemainingQuestions = 0
		r.Budget.FollowUpsUsed = r.Budget.MaxFollowUps
		before := clone(r)
		d, err := Route(context.Background(), r)
		if err != nil || d.Status != Stop || d.CanGenerate || d.Strategy != "" || d.FactIndex != nil || d.ReasonCode != QuestionsExhausted || d.Degraded != partial {
			t.Fatalf("stop decision: %+v / %v", d, err)
		}
		if !reflect.DeepEqual(r, before) {
			t.Fatal("completed assessment was discarded or changed")
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if d, err := Route(ctx, r); !errors.Is(err, context.Canceled) || !reflect.DeepEqual(d, Decision{}) {
			t.Fatalf("canceled parent: %+v / %v", d, err)
		}
	}
}

func TestEveryQualityDimensionAndExpiredDeadline(t *testing.T) {
	for _, name := range []string{"Completeness", "Depth", "Reasoning", "Engineering", "Innovation"} {
		t.Run(name, func(t *testing.T) {
			r := fixture()
			reflect.ValueOf(r.Assessment.Quality.Value).Elem().FieldByName(name).SetString(string(intervieweval.QualityInsufficient))
			d, err := Route(context.Background(), r)
			if err != nil || d.Strategy != Deepening {
				t.Fatalf("%s: %+v / %v", name, d, err)
			}
		})
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	if d, err := Route(ctx, fixture()); !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(d, Decision{}) {
		t.Fatalf("expired parent deadline: %+v / %v", d, err)
	}
}
