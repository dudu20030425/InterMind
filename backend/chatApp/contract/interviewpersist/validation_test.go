package interviewpersist

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
)

func TestUnknownDecisionAndConstructorOwnership(t *testing.T) {
	scope, in, sources := fixtureInput(t)
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{claimFixture("原始主张", intervieweval.VerdictUnknown)}}
	p := parallelFixture(true, true, fact)
	p.Quality.Value.Deficiencies = []string{"可深入方向"}
	raw, err := ResolveInput(scope, in, sources)
	raw = require(t, raw, err)
	budget := strategy.Budget{MaxFollowUps: 2, RemainingQuestions: 3}
	d, err := strategy.Route(context.Background(), strategy.Request{Input: raw, Assessment: p, Budget: budget})
	d = require(t, d, err)
	r := interviewworkflow.Result{Assessment: p, Decision: d, Question: &interviewnext.Question{QuestionText: "请说明适用版本"}}
	a, err := FromWorkflow(scope, 10, "unknown", in, 7, budget, r, sources)
	a = require(t, a, err)
	if a.Decision.Decision.Strategy != strategy.Clarification || a.SelectedFactIndex == nil || *a.SelectedFactIndex != 0 {
		t.Fatal("unknown clarification target lost")
	}
	*p.Quality.Value = qualityFixture()
	p.Fact.Value.Claims[0].Reason = "caller mutation"
	*d.FactIndex = 99
	if a.Fact.Value.Claims[0].Reason == "caller mutation" || *a.SelectedFactIndex != 0 || len(a.Quality.Value.Deficiencies) != 1 {
		t.Fatal("constructor retained input aliases")
	}
	a.SelectedFactIndex = new(int)
	*a.SelectedFactIndex = 99
	if ValidateAssessment(a, sources) == nil {
		t.Fatal("selected index mismatch accepted")
	}
}

func TestAdditionalProtocolRejections(t *testing.T) {
	a, _ := assessmentFixture(t)
	b, err := Marshal(a)
	b = require(t, b, err)
	raw := string(b)
	cases := map[string]string{
		"missing_role_value": strings.Replace(raw, `"value":`, `"lost_value":`, 1),
		"null_quality_list":  strings.Replace(raw, `"strengths":[]`, `"strengths":null`, 1),
		"null_claims":        strings.Replace(raw, `"claims":[]`, `"claims":null`, 1),
		"nested_unknown":     strings.Replace(raw, `"completeness":`, `"unexpected":true,"completeness":`, 1),
		"nested_duplicate":   strings.Replace(raw, `"completeness":`, `"completeness":"sufficient","completeness":`, 1),
		"nested_missing":     strings.Replace(raw, `"completeness":"sufficient",`, "", 1),
		"nil_success":        strings.Replace(raw, `"value":{"completeness":`, `"value":null,"unused":{"completeness":`, 1),
		"null_scalar":        strings.Replace(raw, `"run_id":18446744073709551615`, `"run_id":null`, 1),
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			if _, e := Decode[AssessmentDTO]([]byte(v)); e == nil {
				t.Fatal("accepted invalid nested protocol")
			}
		})
	}
	bad := a
	bad.Input.History = nil
	if _, err := Marshal(bad); err == nil {
		t.Fatal("nil array accepted")
	}
	bad = a
	bad.Scope.SessionID = string([]byte{0xff})
	if _, err := Marshal(bad); err == nil {
		t.Fatal("invalid UTF-8 was repaired")
	}
}

func TestAssociationAndPinnedContent(t *testing.T) {
	f := recovery(t, interviewstate.Corrected)
	for _, field := range []string{"attempt", "budget", "fact", "reference"} {
		t.Run(field, func(t *testing.T) {
			g := cloneFixture(t, f)
			switch field {
			case "attempt":
				g.sources.Runs[0].AttemptID = "same-id-different-attempt"
			case "budget":
				g.sources.Runs[0].Decision.Budget.MaxFollowUps = 9
			case "fact":
				g.sources.Runs[0].Fact.Value.Claims[0].Reason = "changed"
			case "reference":
				g.sources.Runs[0].Input.Current.DialogueID = 2
			}
			if _, err := Restore(g.snapshot, g.events, g.sources); err == nil {
				t.Fatal("pinned content replacement accepted")
			}
		})
	}
	e := f.events[1]
	source := *e.Source
	e.Source = &source
	e.Source.FactIndex = 99
	e.FactIndex = 99
	if _, err := eventValue(e, f.sources); err == nil {
		t.Fatal("out-of-range fact index accepted")
	}
	in := f.sources.Runs[2].Input
	in.History = append([]DialogueRef{}, in.History...)
	in.History[0].AnswerHash = strings.Repeat("0", 64)
	if _, err := ResolveInput(f.snapshot.Scope, in, f.sources); err == nil {
		t.Fatal("history source hash mismatch accepted")
	}
	state := f.state
	state.Events = map[string]interviewstate.Event{}
	for k, v := range f.state.Events {
		state.Events[k] = v
	}
	event := state.Events["end"]
	delete(state.Events, "end")
	state.Events["other-key"] = event
	if _, err := FromState(f.snapshot.Scope, 8, state, f.events, f.snapshot.ErrorSources, f.sources); err == nil {
		t.Fatal("event map key/ID mismatch accepted")
	}
}

func TestPreflightAndPhaseFailures(t *testing.T) {
	scope, in, s := fixtureInput(t)
	p := feedback.ParallelAssessment{QuestionIndex: 1, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.NotStarted, Err: errors.New("preflight secret")}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.NotStarted, Err: errors.New("preflight secret")}, Err: errors.New("preflight secret")}
	a, err := FromParallel(scope, 10, "preflight", in, p, s)
	a = require(t, a, err)
	if a.Status != PreflightFailed {
		t.Fatal("preflight became success")
	}
	r := interviewworkflow.Result{Assessment: p, Err: p.Err}
	a, err = FromWorkflow(scope, 10, "preflight", in, 0, strategy.Budget{}, r, s)
	a = require(t, a, err)
	if a.WorkflowStatus != WorkflowAssessmentFailed {
		t.Fatal("phase failure lost")
	}
	r.Assessment = parallelFixture(true, true, intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}})
	a, err = FromWorkflow(scope, 10, "route-failure", in, 0, strategy.Budget{}, r, s)
	a = require(t, a, err)
	if a.WorkflowStatus != RoutingFailed {
		t.Fatal("routing failure became stop")
	}
	// Enum validation is also enforced for typed inputs, not only decoded JSON.
	a.WorkflowStatus = "unrecognized"
	if _, err := Marshal(a); err == nil {
		t.Fatal("typed invalid workflow enum accepted")
	}
}

func TestNoOriginalAnswerInDocuments(t *testing.T) {
	scope, in, s := fixtureInput(t)
	p := parallelFixture(true, true, intervieweval.FactAssessment{Status: intervieweval.FactStatusNoCheckableClaims, Claims: []intervieweval.FactCheckResult{}})
	a, err := FromParallel(scope, 10, "attempt", in, p, s)
	a = require(t, a, err)
	b, err := Marshal(a)
	b = require(t, b, err)
	var object map[string]any
	if err := json.Unmarshal(b, &object); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), s.Dialogues[0].Answer) || strings.Contains(string(b), `"answer":`) || strings.Contains(string(b), `"question":`) {
		t.Fatal("raw QA duplicated")
	}
	x, err := ResolveInput(scope, a.Input, s)
	x = require(t, x, err)
	x.History = append(x.History, intervieweval.DialogueTurn{})
	if !reflect.DeepEqual(a.Input.History, []DialogueRef{}) {
		t.Fatal("resolved output aliases stored references")
	}
}
