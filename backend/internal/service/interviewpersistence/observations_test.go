package interviewpersistence

import (
	"context"
	"errors"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func followup(t *testing.T, mode string, limit int, observer Observer) (*Service, *mockRepository, *mockWorkflow, repo.OwnerKey) {
	t.Helper()
	s, m, w, k := fixture(t, 3, limit, "incorrect", observer)
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	r, e := s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	publish(t, s, m, k, 2)
	addAnswer(m, k, 2, r.Draft.QuestionText)
	w.run = func(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
		return workflowOutput(ctx, in, b, mode)
	}
	return s, m, w, k
}
func explicitObserver(kind interviewstate.Kind) Observer {
	return observerFunc(func(_ context.Context, v ObservationInput) (Observations, error) {
		o := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		if v.PublishedTarget != "" {
			var index *int
			if kind != interviewstate.VerificationFailed {
				i := 0
				index = &i
			}
			o.Corrections = []Observation{{EventID: "cross-round-observation", TargetErrorID: v.PublishedTarget, Question: v.Question, Kind: kind, FactIndex: index, Reason: "caller-supplied explicit correction evidence"}}
		}
		return o, nil
	})
}

func TestExplicitCorrectionOutcomesAndHistoricalTargets(t *testing.T) {
	for _, tc := range []struct {
		kind            interviewstate.Kind
		mode            string
		status          interviewstate.Status
		historicalProof bool
	}{
		{interviewstate.Corrected, "correct", interviewstate.Resolved, false},
		{interviewstate.PartlyCorrected, "incorrect", interviewstate.Partial, true},
		{interviewstate.StillIncorrect, "incorrect", interviewstate.Unresolved, true},
		{interviewstate.Unconfirmed, "unknown", interviewstate.Challenged, true},
		{interviewstate.VerificationFailed, "quality_only", interviewstate.Challenged, false},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			s, m, _, k := followup(t, tc.mode, 2, explicitObserver(tc.kind))
			before := len(m.prepares)
			op, e := s.Start(context.Background(), request(k, 2))
			op = must(t, op, e)
			r, e := s.Resume(context.Background(), k, op)
			if e != nil {
				t.Fatal(e)
			}
			id := interviewstate.ErrorID(k.SessionID, 1, 0)
			record := m.loaded.State.Errors[id]
			if record.Status != tc.status || record.Latest.Kind != tc.kind || len(m.loaded.State.Errors) != 1 || r.EvaluationReceipt == nil {
				t.Fatal("explicit outcome lost or duplicate error created")
			}
			if tc.historicalProof && (len(m.prepares) != before+1 || !r.Draft.Prepared || r.Draft.TargetErrorID != id || r.Draft.AssociationEventID == nil || *r.Draft.AssociationEventID != "cross-round-observation") {
				t.Fatal("historical target proof was not propagated")
			}
			last := m.evaluations[len(m.evaluations)-1].Events[0]
			if last.TargetErrorID != id || last.QuestionIndex != 2 {
				t.Fatal("observation identity mismatch")
			}
			if tc.kind == interviewstate.VerificationFailed {
				if last.Fact != nil || last.FailureRun == nil || !last.FailureRun.Current {
					t.Fatal("execution failure became a fact verdict")
				}
			}
			t.Logf("outcome=%s status=%s historical_target_proof=%v", tc.kind, record.Status, tc.historicalProof)
		})
	}
}
func TestMissingAssociationNeverResolves(t *testing.T) {
	for _, mode := range []string{"correct", "none", "incorrect", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			s, m, _, k := followup(t, mode, 2, nil)
			op, e := s.Start(context.Background(), request(k, 2))
			op = must(t, op, e)
			r, e := s.Resume(context.Background(), k, op)
			if (mode == "incorrect" || mode == "unknown") && !errors.Is(e, ErrAssociationUnavailable) {
				t.Fatal("unclassified fact was used as new/untargeted follow-up", e)
			}
			if (mode == "correct" || mode == "none") && e != nil {
				t.Fatal(e)
			}
			id := interviewstate.ErrorID(k.SessionID, 1, 0)
			if m.loaded.State.Errors[id].Status != interviewstate.Challenged || len(m.loaded.State.Errors) != 1 {
				t.Fatal("correct/no-claims automatically resolved or reidentified old error")
			}
			if len(r.Linkages) == 0 || r.Linkages[0].Status != "not_linked" {
				t.Fatal("missing association was not reported")
			}
		})
	}
	s, m, _, k := followup(t, "none", 2, explicitObserver(interviewstate.Corrected))
	op, e := s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	r, e := s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	if r.Linkages[0].ReasonCode != string(repo.NoCheckableClaims) || m.loaded.State.Errors[interviewstate.ErrorID(k.SessionID, 1, 0)].Status != interviewstate.Challenged {
		t.Fatal("no checkable facts treated as correction")
	}
}

func TestExplicitUnrelatedFactAndTopicBudget(t *testing.T) {
	observer := observerFunc(func(_ context.Context, v ObservationInput) (Observations, error) {
		o := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		if v.PublishedTarget != "" {
			o.NewFactIndices = []int{0}
		}
		return o, nil
	})
	s, m, _, k := followup(t, "incorrect", 2, observer)
	op, e := s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	r, e := s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	if len(m.loaded.State.Errors) != 2 || r.Draft.TargetErrorID != interviewstate.ErrorID(k.SessionID, 2, 0) {
		t.Fatal("explicit new fact was not assigned its own stable identity")
	}
	s, m, _, k = followup(t, "incorrect", 1, explicitObserver(interviewstate.StillIncorrect))
	op, e = s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	r, e = s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	old := m.loaded.State.Errors[interviewstate.ErrorID(k.SessionID, 1, 0)]
	if r.Decision.Decision.Strategy != strategy.NewTopic || old.Status != interviewstate.Unresolved || !old.Stopped() || r.Draft.TargetErrorID != "" {
		t.Fatal("budget priority or stopped lifecycle changed")
	}
}

func TestInvalidObservationRejected(t *testing.T) {
	for _, fault := range []string{"target", "question", "index", "verdict", "duplicate", "source"} {
		t.Run(fault, func(t *testing.T) {
			observer := observerFunc(func(_ context.Context, v ObservationInput) (Observations, error) {
				out := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
				if v.PublishedTarget == "" {
					return out, nil
				}
				index := 0
				ob := Observation{EventID: "observation", TargetErrorID: v.PublishedTarget, Question: v.Question, Kind: interviewstate.Corrected, FactIndex: &index, Reason: "explicit"}
				switch fault {
				case "target":
					ob.TargetErrorID = "other-session-error"
				case "question":
					ob.Question.QuestionIndex = 1
				case "index":
					index = 99
				case "verdict":
					ob.Kind = interviewstate.StillIncorrect
				case "source":
					ob.Question.AnswerHash = "wrong"
				}
				out.Corrections = []Observation{ob}
				if fault == "duplicate" {
					out.Corrections = append(out.Corrections, ob)
				}
				return out, nil
			})
			s, m, _, k := followup(t, "correct", 2, observer)
			before := len(m.evaluations)
			if _, e := s.Start(context.Background(), request(k, 2)); !errors.Is(e, ErrInvalid) {
				t.Fatal(e)
			}
			if len(m.evaluations) != before {
				t.Fatal("invalid observation committed")
			}
		})
	}
}
