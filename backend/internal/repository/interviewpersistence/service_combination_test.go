package interviewpersistence_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
)

type workflowStub struct {
	mode  string
	calls int
}

func (w *workflowStub) Run(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
	w.calls++
	q := intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualitySufficient, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
	f := intervieweval.FactCheckResult{Quote: "claim", Claim: "explicit provisional claim", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2, Reason: "provisional knowledge only", Correction: "test correction"}
	if w.mode == "correct" {
		f.Verdict = intervieweval.VerdictCorrect
		f.Severity = intervieweval.SeverityNone
	}
	if w.mode == "unknown" {
		f.Verdict = intervieweval.VerdictUnknown
		f.Severity = intervieweval.SeverityNone
	}
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{f}}
	if w.mode == "no_claims" {
		fact.Status = intervieweval.FactStatusNoCheckableClaims
		fact.Claims = []intervieweval.FactCheckResult{}
	}
	a := feedback.ParallelAssessment{QuestionIndex: in.QuestionIndex, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact}}
	if w.mode == "fact_failed" {
		a.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("test verification failure")}
	}
	if w.mode == "quality_failed" {
		a.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Failed, Err: errors.New("test quality failure")}
	}
	d, err := strategy.Route(ctx, strategy.Request{Input: in, Assessment: a, Budget: b})
	out := interviewworkflow.Result{Assessment: a, Decision: d, Err: err}
	if err == nil && d.Status == strategy.Generate {
		out.Question = &interviewnext.Question{QuestionText: fmt.Sprintf("question-%d", in.QuestionIndex+1)}
	}
	return out, err
}

type observerStub struct {
	kind      interviewstate.Kind
	failure   bool
	unrelated bool
}

func (o *observerStub) Observe(_ context.Context, in svc.ObservationInput) (svc.Observations, error) {
	result := svc.Observations{Corrections: []svc.Observation{}, NewFactIndices: []int{}}
	if in.PublishedTarget == "" {
		return result, nil
	}
	if o.failure {
		return result, errors.New("private associator response")
	}
	if o.unrelated {
		result.NewFactIndices = []int{0}
		return result, nil
	}
	if o.kind == "" {
		return result, nil
	}
	var index *int
	if o.kind != interviewstate.VerificationFailed {
		i := 0
		index = &i
	}
	result.Corrections = []svc.Observation{{EventID: fmt.Sprintf("association-q%d", in.Question.QuestionIndex), TargetErrorID: in.PublishedTarget, Question: in.Question, Kind: o.kind, FactIndex: index, Reason: "explicit current-to-history association"}}
	return result, nil
}

type combined struct {
	r     *repo.MySQL
	store *repo.OfflineStore
	s     *svc.Service
	w     *workflowStub
	o     *observerStub
	k     repo.OwnerKey
}

func ok[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func newCombined(t *testing.T, total int32, limit int) *combined {
	t.Helper()
	r, store, k := repo.NewOfflineRepository(t)
	w := &workflowStub{mode: "incorrect"}
	o := &observerStub{}
	s, err := svc.New(r, w, o)
	s = ok(t, s, err)
	x := &combined{r, store, s, w, o, k}
	v, e := s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: total, FollowUpLimit: limit})
	ok(t, v, e)
	v, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, "question-1", "Topic-A")
	ok(t, v, e)
	x.publish(t, 1)
	store.SaveAnswer(k, 1, "question-1", "claim with conditions")
	return x
}
func (x *combined) load(t *testing.T) repo.LoadedSession {
	t.Helper()
	v, e := x.r.LoadOwned(context.Background(), x.k)
	return ok(t, v, e)
}
func (x *combined) request(index int32) svc.Request {
	return svc.Request{Owner: x.k, QuestionIndex: index, Identity: svc.Identity{OperationID: fmt.Sprintf("op-%d", index), AttemptID: fmt.Sprintf("attempt-%d", index), EvaluationCommandID: fmt.Sprintf("evaluate-%d", index), PrepareCommandID: fmt.Sprintf("prepare-%d", index)}, Domain: "Python", Difficulty: "advanced", NextTopicID: fmt.Sprintf("new-topic-%d", index)}
}
func (x *combined) assess(t *testing.T, index int32) svc.Result {
	t.Helper()
	op, e := x.s.Start(context.Background(), x.request(index))
	op = ok(t, op, e)
	v, e := x.s.Resume(context.Background(), x.k, op)
	return ok(t, v, e)
}
func (x *combined) publish(t *testing.T, index int32) {
	t.Helper()
	base := x.load(t).Snapshot.Version
	name := fmt.Sprintf("send-%d", index)
	a, e := x.s.RecordSending(context.Background(), x.k, repo.CommandMeta{ID: name, ExpectedVersion: base}, index, name)
	a = ok(t, a, e)
	b, e := x.s.RecordDeliveryResult(context.Background(), x.k, repo.CommandMeta{ID: name + "-written", ExpectedVersion: a.Receipt.Version}, index, name, repo.Written, nil)
	b = ok(t, b, e)
	v, e := x.s.ConfirmPublication(context.Background(), x.k, repo.CommandMeta{ID: name + "-confirm", ExpectedVersion: b.Receipt.Version}, repo.ConfirmationCommand{QuestionIndex: index, AttemptID: name, EventID: name + "-published", Basis: "server_write_accepted", Reference: "offline confirmation only", Reason: "explicit publication confirmation"})
	ok(t, v, e)
}
func (x *combined) second(t *testing.T) {
	t.Helper()
	first := x.assess(t, 1)
	if !first.Draft.Prepared {
		t.Fatal("first challenge not prepared")
	}
	x.publish(t, 2)
	x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, "claim with conditions")
}

func TestRealRepositoryServiceHistoricalChain(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		kind       interviewstate.Kind
		status     interviewstate.Status
		strategy   strategy.Strategy
	}{
		{"still_incorrect", "incorrect", interviewstate.StillIncorrect, interviewstate.Unresolved, strategy.Corrective},
		{"partial", "incorrect", interviewstate.PartlyCorrected, interviewstate.Partial, strategy.Corrective},
		{"unknown", "unknown", interviewstate.Unconfirmed, interviewstate.Challenged, strategy.Clarification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newCombined(t, 3, 2)
			x.second(t)
			id := interviewstate.ErrorID(x.k.SessionID, 1, 0)
			original := x.load(t).State.Errors[id].Original
			origin := x.load(t).Snapshot.ErrorSources[0]
			x.w.mode = tc.mode
			x.o.kind = tc.kind
			before := x.load(t)
			result := x.assess(t, 2)
			if result.Draft == nil || !result.Draft.Prepared || result.Draft.TargetErrorID != id || result.Draft.AssociationEventID == nil || *result.Draft.AssociationEventID != "association-q2" || result.Decision.Decision.Strategy != tc.strategy {
				t.Fatal("historical target was not prepared")
			}
			loaded := x.load(t)
			if len(loaded.State.Errors) != 1 || loaded.State.Errors[id].Status != tc.status || loaded.State.Published != before.State.Published || loaded.State.Topics["Topic-A"].FollowUpsUsed != 1 {
				t.Fatal("evaluation/prepare changed identity or consumed budget")
			}
			// A new Repository instance must recover proof from persisted commands,
			// not from the Service operation or a caller-supplied snapshot.
			reopened := repo.ReopenOfflineRepository(t, x.r)
			recovered, e := reopened.LoadOwned(context.Background(), x.k)
			recovered = ok(t, recovered, e)
			if len(recovered.State.Events) == 0 {
				t.Fatal("ledger missing")
			}
			x.publish(t, 3)
			x.store.SaveAnswer(x.k, 3, result.Draft.QuestionText, "claim corrected")
			x.w.mode = "correct"
			x.o.kind = interviewstate.Corrected
			last := x.assess(t, 3)
			if last.Draft != nil || last.Decision.Decision.Status != strategy.Stop {
				t.Fatal("last question did not stop")
			}
			loaded = x.load(t)
			record := loaded.State.Errors[id]
			if len(loaded.State.Errors) != 1 || record.Status != interviewstate.Resolved || record.FirstQuestion != 1 || record.FirstFactIndex != 0 || !reflect.DeepEqual(record.Original, original) || loaded.Snapshot.ErrorSources[0] != origin || record.FollowUps != 2 {
				t.Fatal("origin/identity changed across rounds")
			}
			finish, e := x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "end", ExpectedVersion: loaded.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end-event", Reason: "last correction persisted", Unanswered: []int32{}})
			finish = ok(t, finish, e)
			if finish.Bundle.Session.State.Errors[id].Status != interviewstate.Resolved {
				t.Fatal("report readiness lost correction")
			}
			t.Logf("Q1 detected -> Q2 %s -> Q3 resolved; errors=1 followups=2 origin_run=%d proof=association-q2", tc.status, origin.Source.RunID)
		})
	}
}

func TestRealRepositoryServiceNoFactObservations(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		failure    bool
		reason     repo.UnconfirmedReason
	}{
		{"no_checkable", "no_claims", false, repo.NoCheckableClaims},
		{"no_associated", "correct", false, repo.NoAssociatedFact},
		{"associator_failed", "correct", true, repo.AssociationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newCombined(t, 3, 2)
			x.second(t)
			x.w.mode = tc.mode
			x.o.failure = tc.failure
			op, e := x.s.Start(context.Background(), x.request(2))
			op = ok(t, op, e)
			result, e := x.s.Resume(context.Background(), x.k, op)
			if tc.failure {
				if e == nil || result.AssociationError == nil {
					t.Fatal("associator failure hidden")
				}
			} else if e != nil {
				t.Fatal(e)
			}
			loaded := x.load(t)
			id := interviewstate.ErrorID(x.k.SessionID, 1, 0)
			record := loaded.State.Errors[id]
			if len(loaded.State.Errors) != 1 || record.Status != interviewstate.Challenged || record.Latest.Kind != interviewstate.Unconfirmed || record.Latest.Fact != nil {
				t.Fatal("absence of association fabricated verdict/correction")
			}
			found := false
			for _, event := range loaded.Events {
				if event.EventID == record.Latest.EventID {
					found = true
					if event.Fact != nil || event.Source != nil || event.AnswerRef != nil {
						t.Fatal("EventDTO invented unknown fact")
					}
				}
			}
			if !found {
				t.Fatal("observation not persisted")
			}
			rows := x.store.Rows("interview_state_sessions")
			if len(rows) != 1 {
				t.Fatal("root missing")
			}
			journal := string(rows[0]["commands_json"].([]byte))
			if !strings.Contains(journal, string(tc.reason)) {
				t.Fatal("typed no-fact provenance missing from journal")
			}
			if tc.reason == repo.AssociationFailed && strings.Contains(journal, "private associator") {
				t.Fatal("raw associator error leaked")
			}
			t.Logf("reason=%s state=%s fact=nil restored=true", tc.reason, record.Status)
		})
	}
}
