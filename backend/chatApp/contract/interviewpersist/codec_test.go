package interviewpersist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func require[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func scopeFixture() Scope {
	return Scope{UserID: math.MaxUint64, ReportID: 9007199254740993, SessionID: "Session-A"}
}
func qualityFixture() intervieweval.QualityAssessment {
	return intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualitySufficient, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
}
func claimFixture(quote string, v intervieweval.Verdict) intervieweval.FactCheckResult {
	c := intervieweval.FactCheckResult{Quote: quote, Claim: "调用方标准化技术主张", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: v, Severity: intervieweval.SeverityNone, Reason: "模型初步判断，非外部证据"}
	if v == intervieweval.VerdictIncorrect {
		c.Severity = intervieweval.SeverityE2
		c.Correction = "测试修正内容"
	}
	return c
}
func fixtureInput(t *testing.T) (Scope, InputDTO, SourceData) {
	t.Helper()
	scope := scopeFixture()
	d := DialogueSource{Scope: scope, ID: math.MaxUint64, QuestionIndex: 1, Question: "解释原理？", Answer: "原始主张包含括号 { } 和引号 \"x\"。"}
	r, e := Reference(d)
	r = require(t, r, e)
	return scope, InputDTO{SchemaVersion: SchemaV1, Domain: "Python", Difficulty: "高级", Current: r, History: []DialogueRef{}}, SourceData{Dialogues: []DialogueSource{d}, Runs: []AssessmentDTO{}, CanonicalRuns: []CanonicalRun{}}
}
func parallelFixture(q, f bool, fact intervieweval.FactAssessment) feedback.ParallelAssessment {
	p := feedback.ParallelAssessment{QuestionIndex: 1, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Failed, Err: errors.New("secret-api-token")}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("DSN=password")}}
	if q {
		v := qualityFixture()
		p.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &v}
	}
	if f {
		p.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact}
	}
	if !q && !f {
		p.Err = errors.Join(feedback.ErrAllAssessmentsFailed, p.Quality.Err, p.Fact.Err)
	}
	return p
}
func assessmentFixture(t *testing.T) (AssessmentDTO, SourceData) {
	t.Helper()
	scope, in, s := fixtureInput(t)
	p := parallelFixture(true, true, intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}})
	a, e := FromParallel(scope, math.MaxUint64, "Attempt-A", in, p, s)
	return require(t, a, e), s
}
func TestAssessmentMapping(t *testing.T) {
	for _, tc := range []struct {
		name   string
		q, f   bool
		cancel error
		status AssessmentStatus
	}{
		{"full", true, true, nil, FullSuccess}, {"quality_only", true, false, nil, PartialSuccess}, {"fact_only", false, true, nil, PartialSuccess}, {"both_failed", false, false, nil, AssessmentFailed}, {"parent_canceled_retains_values", true, true, context.Canceled, AssessmentCanceled}, {"parent_deadline", true, false, context.DeadlineExceeded, AssessmentDeadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, in, s := fixtureInput(t)
			p := parallelFixture(tc.q, tc.f, intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}})
			if tc.cancel != nil {
				p.Err = tc.cancel
			}
			a, e := FromParallel(scope, 10, "attempt", in, p, s)
			a = require(t, a, e)
			if a.Status != tc.status {
				t.Fatalf("status %s", a.Status)
			}
			out, e := ToParallel(a, s)
			out = require(t, out, e)
			if out.Quality.Success() != tc.q || out.Fact.Success() != tc.f {
				t.Fatal("role success changed")
			}
			if tc.cancel != nil && !errors.Is(out.Err, tc.cancel) {
				t.Fatal("lost parent context")
			}
			if !tc.q && !tc.f && !errors.Is(out.Err, feedback.ErrAllAssessmentsFailed) {
				t.Fatal("lost aggregate error")
			}
			if out.Err != nil && out.BothSucceeded() {
				t.Fatal("false full success")
			}
			b, e := Marshal(a)
			b = require(t, b, e)
			if bytes.Contains(b, []byte("secret-api")) || bytes.Contains(b, []byte("password")) {
				t.Fatal("raw error persisted")
			}
			t.Logf("status=%s quality=%s fact=%s", a.Status, a.Quality.Status, a.Fact.Status)
		})
	}
}
func TestUnknownNotFailure(t *testing.T) {
	scope, in, s := fixtureInput(t)
	f := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{claimFixture("原始主张", intervieweval.VerdictUnknown)}}
	p := parallelFixture(false, true, f)
	a, e := FromParallel(scope, 10, "unknown", in, p, s)
	a = require(t, a, e)
	if a.Fact.Error != nil || a.Fact.Value.Claims[0].Verdict != intervieweval.VerdictUnknown || a.Status != PartialSuccess {
		t.Fatal("unknown treated as failed")
	}
}

func TestDegradedBothRolesPersistWithoutFabricatedValues(t *testing.T) {
	scope, in, sources := fixtureInput(t)
	p := parallelFixture(false, false, intervieweval.FactAssessment{})
	p.Err = nil
	p.Degraded = true
	a, err := FromParallel(scope, 10, "degraded", in, p, sources)
	if err != nil || a.Status != AssessmentDegraded || a.Error != nil ||
		a.Quality.Value != nil || a.Fact.Value != nil || a.Quality.Error == nil || a.Fact.Error == nil {
		t.Fatalf("degraded assessment=%+v err=%v", a, err)
	}
	out, err := ToParallel(a, sources)
	if err != nil || !out.Degraded || out.Quality.Success() || out.Fact.Success() {
		t.Fatalf("degraded roundtrip=%+v err=%v", out, err)
	}
}

func TestRoleTimeoutIsNotParentCancellation(t *testing.T) {
	scope, in, sources := fixtureInput(t)
	p := parallelFixture(false, false, intervieweval.FactAssessment{})
	p.Quality.Err = context.DeadlineExceeded
	p.Err = errors.Join(feedback.ErrAllAssessmentsFailed, p.Quality.Err, p.Fact.Err)
	a, err := FromParallel(scope, 10, "role-timeout", in, p, sources)
	a = require(t, a, err)
	if a.Status != AssessmentFailed || a.Error.Code != AllAssessmentsFailed {
		t.Fatal("role deadline incorrectly became parent deadline")
	}
}
func TestWorkflowMappingAndHistoricalBudget(t *testing.T) {
	scope, in, s := fixtureInput(t)
	p := parallelFixture(true, true, intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}})
	raw, e := ResolveInput(scope, in, s)
	raw = require(t, raw, e)
	for _, tc := range []struct {
		name      string
		remaining int
		failure   error
		want      WorkflowStatus
	}{
		{"stop", 0, nil, Stopped}, {"generated", 5, nil, Generated}, {"interviewer_error", 5, errors.New("raw secret"), InterviewerFailed}, {"canceled", 5, context.Canceled, WorkflowCanceled}, {"deadline", 5, context.DeadlineExceeded, WorkflowDeadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := strategy.Budget{MaxFollowUps: 2, RemainingQuestions: tc.remaining}
			d, e := strategy.Route(context.Background(), strategy.Request{Input: raw, Assessment: p, Budget: b})
			d = require(t, d, e)
			r := interviewworkflow.Result{Assessment: p, Decision: d, Err: tc.failure}
			if tc.want == Generated {
				r.Question = &interviewnext.Question{QuestionText: "下一题"}
			}
			a, e := FromWorkflow(scope, 10, "attempt", in, math.MaxUint64, b, r, s)
			a = require(t, a, e)
			if a.WorkflowStatus != tc.want || a.Decision.BaseVersion != math.MaxUint64 || a.Decision.Budget != b {
				t.Fatal("lost historical decision context")
			}
			changed := a
			dd := *a.Decision
			changed.Decision = &dd
			dd.Budget.RemainingQuestions = 0
			if tc.remaining > 0 && ValidateAssessment(changed, s) == nil {
				t.Fatal("changed historical budget accepted")
			}
		})
	}
}

type cyclicError struct{}

func (cyclicError) Error() string   { panic("must not call Error") }
func (c cyclicError) Unwrap() error { return c }
func TestSafeErrors(t *testing.T) {
	for _, sentinel := range []error{context.Canceled, context.DeadlineExceeded, feedback.ErrAllAssessmentsFailed} {
		d := CaptureError(fmt.Errorf("API secret: %w", sentinel), StageFact)
		e, bad := RestoreError(d)
		if bad != nil || !errors.Is(e, sentinel) {
			t.Fatal("lost known identity")
		}
		if strings.Contains(d.SafeMessage, "API") {
			t.Fatal("leaked error")
		}
	}
	d := CaptureError(errors.New("sk-secret DSN stack"), StageFact)
	if d.Code != ExecutionFailed || d.SafeMessage != "Execution failed" {
		t.Fatal("unknown error guessed")
	}
	c := CaptureError(cyclicError{}, StageFact)
	if validateError(c) != nil {
		t.Fatal("cyclic chain was not bounded")
	}
	wide := make([]error, 100)
	for i := range wide {
		wide[i] = context.Canceled
	}
	d = CaptureError(errors.Join(wide...), StageAssessment)
	if validateError(d) != nil {
		t.Fatal("wide chain was not bounded")
	}
	d.SafeMessage = "sk-secret"
	if _, err := RestoreError(d); err == nil {
		t.Fatal("unsafe supplied message accepted")
	}
}

func TestStrictCodec(t *testing.T) {
	a, _ := assessmentFixture(t)
	b, e := Marshal(a)
	b = require(t, b, e)
	text := string(b)
	cases := map[string]string{
		"unknown_version":   strings.Replace(text, `"schema_version":1`, `"schema_version":2`, 1),
		"missing_nullable":  strings.Replace(text, `"assessment_error":null,`, "", 1),
		"unknown_key":       strings.Replace(text, `"run_id":`, `"extra":1,"run_id":`, 1),
		"duplicate":         strings.Replace(text, `"run_id":`, `"run_id":1,"run_id":`, 1),
		"escaped_duplicate": strings.Replace(text, `"run_id":`, `"run_\u0069d":1,"run_id":`, 1),
		"wrong_case":        strings.Replace(text, `"run_id":`, `"Run_ID":`, 1),
		"null_array":        strings.Replace(text, `"history":[]`, `"history":null`, 1),
		"null_object":       strings.Replace(text, `"scope":{`, `"scope":null,"discard":{`, 1),
		"overflow":          strings.Replace(text, `"run_id":18446744073709551615`, `"run_id":18446744073709551616`, 1),
		"signed_uint":       strings.Replace(text, `"run_id":18446744073709551615`, `"run_id":-1`, 1),
		"fraction":          strings.Replace(text, `"question_index":1`, `"question_index":1.0`, 1),
		"int32_overflow":    strings.Replace(text, `"question_index":1`, `"question_index":2147483648`, 1),
		"wrong_type":        strings.Replace(text, `"run_id":18446744073709551615`, `"run_id":"10"`, 1),
		"bad_enum":          strings.Replace(text, `"assessment_status":"full_success"`, `"assessment_status":"wrong"`, 1),
		"zero_value":        `{}`, "trailing": text + ` {}`, "markdown": "```json\n" + text + "\n```",
		"surrogate":     strings.Replace(text, `"Attempt-A"`, `"\ud800"`, 1),
		"low_surrogate": strings.Replace(text, `"Attempt-A"`, `"\udc00"`, 1),
		"large_id":      strings.Replace(text, `"Attempt-A"`, `"`+strings.Repeat("x", 129)+`"`, 1),
		"invalid_utf8":  strings.Replace(text, `"Attempt-A"`, "\""+string([]byte{0xff})+"\"", 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode[AssessmentDTO]([]byte(raw)); err == nil {
				t.Fatal("accepted malformed DTO")
			}
		})
	}
	out, e := Decode[AssessmentDTO](b)
	out = require(t, out, e)
	if out.RunID != math.MaxUint64 || out.Scope.ReportID != 9007199254740993 || out.Decision != nil || out.Input.History == nil {
		t.Fatal("integer or nil fidelity lost")
	}
	for _, validID := range []string{`"braces { } and \\ and \""`, `"\ud83d\ude00"`} {
		raw := strings.Replace(text, `"Attempt-A"`, validID, 1)
		if _, err := Decode[AssessmentDTO]([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Decode[AssessmentDTO](bytes.Repeat([]byte(" "), MaxAssessmentBytes+1)); err == nil {
		t.Fatal("oversize document accepted")
	}
}

func TestCanonicalJSONAndOwnership(t *testing.T) {
	a, s := assessmentFixture(t)
	b, e := Marshal(a)
	b = require(t, b, e)
	var shuffled map[string]json.RawMessage
	if err := json.Unmarshal(b, &shuffled); err != nil {
		t.Fatal(err)
	}
	reordered, e := json.Marshal(shuffled)
	reordered = require(t, reordered, e)
	x, e := Decode[AssessmentDTO](reordered)
	x = require(t, x, e)
	h, e := Hash(a)
	h = require(t, h, e)
	h2, e := Hash(x)
	h2 = require(t, h2, e)
	if h != h2 {
		t.Fatal("JSON key order changed hash")
	}
	x.AttemptID = "attempt-a"
	same, e := Equal(a, x)
	same = require(t, same, e)
	if same {
		t.Fatal("case-sensitive ID normalized")
	}
	out, e := ToParallel(a, s)
	out = require(t, out, e)
	out.Quality.Value.Strengths = append(out.Quality.Value.Strengths, "owned output")
	if len(a.Quality.Value.Strengths) != 0 {
		t.Fatal("output aliases DTO")
	}
	if !reflect.DeepEqual(a.Input.History, []DialogueRef{}) {
		t.Fatal("empty history changed")
	}
	bad := a
	bad.Quality.Value = nil
	if _, err := Marshal(bad); err == nil {
		t.Fatal("zero result treated as success")
	}
}
