package interviewpersistence

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func TestOwnershipContextAndMalformedWorkflow(t *testing.T) {
	for _, fault := range []string{"user", "session", "question", "source", "publication_owner"} {
		t.Run(fault, func(t *testing.T) {
			s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
			r := request(k, 1)
			switch fault {
			case "user":
				r.Owner.UserID++
			case "session":
				r.Owner.SessionID = "other"
			case "question":
				r.QuestionIndex = 2
			case "source":
				m.loadHook = func(l *repo.LoadedSession) { l.Sources.Dialogues[0].Scope.UserID++ }
			case "publication_owner":
				m.loadHook = func(l *repo.LoadedSession) { l.Publications[0].UserID++ }
			}
			if _, e := s.Start(context.Background(), r); e == nil || w.calls != 0 {
				t.Fatal("invalid source/owner reached workflow")
			}
		})
	}
	s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
	before := len(m.trace)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := s.Start(ctx, request(k, 1)); !errors.Is(e, context.Canceled) || len(m.trace) != before || w.calls != 0 {
		t.Fatal("canceled start performed work")
	}
	for _, fault := range []string{"question_index", "stop_with_question", "no_terminal", "mismatched_error", "invalid_utf8"} {
		t.Run(fault, func(t *testing.T) {
			s, m, w, k := fixture(t, 1, 2, "correct", nil)
			w.run = func(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
				out, e := workflowOutput(ctx, in, b, "correct")
				switch fault {
				case "question_index":
					out.Assessment.QuestionIndex++
				case "stop_with_question":
					out.Question = &interviewnext.Question{QuestionText: "must not accompany stop"}
				case "no_terminal":
					out.Decision = strategy.Decision{}
				case "mismatched_error":
					return out, errors.New("method failed without matching Result.Err")
				case "invalid_utf8":
					out.Assessment.Quality.Value.Strengths = []string{string([]byte{0xff})}
				}
				return out, e
			}
			if _, e := s.Start(context.Background(), request(k, 1)); !errors.Is(e, ErrInvalid) || len(m.evaluations) != 0 {
				t.Fatal("malformed workflow output accepted", e)
			}
		})
	}
}

func TestCancellationAfterWorkflowRequiresExplicitSaveContext(t *testing.T) {
	s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
	ctx, cancel := context.WithCancel(context.Background())
	w.run = func(_ context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
		r, e := workflowOutput(context.Background(), in, b, "incorrect")
		cancel()
		return r, e
	}
	op, e := s.Start(ctx, request(k, 1))
	op = must(t, op, e)
	if _, e = s.Resume(ctx, k, op); !errors.Is(e, context.Canceled) || len(m.evaluations) != 0 {
		t.Fatal("canceled DB context was ignored")
	}
	r, e := s.Resume(context.Background(), k, op)
	if !errors.Is(e, context.Canceled) || r.EvaluationReceipt == nil || r.Draft != nil || m.evaluations[0].Adopt || w.calls != 1 {
		t.Fatal("late cancellation became generated success")
	}
}

func TestOutputOwnershipAndRestartBoundary(t *testing.T) {
	s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
	m.failures["prepare"] = []injectedFailure{{err: repo.ErrStorage}}
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	r, e := s.Resume(context.Background(), k, op)
	if !errors.Is(e, repo.ErrStorage) {
		t.Fatal(e)
	}
	r.Assessment.Fact.Value.Claims[0].Reason = "caller mutation"
	r.Draft.QuestionText = "caller mutation"
	*r.EvaluationReceipt.RunID = 999
	r, e = s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	if r.Draft.QuestionText == "caller mutation" || r.Assessment.Fact.Value.Claims[0].Reason == "caller mutation" || *r.EvaluationReceipt.RunID == 999 {
		t.Fatal("caller mutated frozen retry plan")
	}
	if _, e = s.Start(context.Background(), request(k, 1)); !errors.Is(e, ErrRecoveryRequired) || w.calls != 1 {
		t.Fatal("restart with fixed attempt reran model")
	}
	foreign := k
	foreign.UserID++
	if _, e = s.Resume(context.Background(), foreign, op); e == nil {
		t.Fatal("foreign owner reused retry handle")
	}
	other, e := New(m, w, nil)
	other = must(t, other, e)
	if _, e = other.Resume(context.Background(), k, op); e == nil {
		t.Fatal("new service claimed process-local handle")
	}
}

func TestPublicationReceiptsAreNotNetworkPermits(t *testing.T) {
	for _, status := range []repo.DeliveryStatus{repo.SendFailed, repo.Uncertain} {
		t.Run(string(status), func(t *testing.T) {
			k := repo.OwnerKey{UserID: 7, ReportID: 11, SessionID: "Session-A"}
			m := newMock(k)
			w := &mockWorkflow{}
			s, e := New(m, w, nil)
			s = must(t, s, e)
			v, e := s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: 2, FollowUpLimit: 2})
			must(t, v, e)
			v, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial"}, "question", "topic")
			v = must(t, v, e)
			meta := repo.CommandMeta{ID: "sending", ExpectedVersion: v.Version}
			first, e := s.RecordSending(context.Background(), k, meta, 1, "attempt")
			first = must(t, first, e)
			second, e := s.RecordSending(context.Background(), k, meta, 1, "attempt")
			second = must(t, second, e)
			if first.NetworkSendPermitted || second.NetworkSendPermitted || !reflect.DeepEqual(first, second) {
				t.Fatal("Sending replay granted new permission")
			}
			_, e = s.RecordDeliveryResult(context.Background(), k, repo.CommandMeta{ID: "outcome", ExpectedVersion: first.Receipt.Version}, 1, "attempt", status, errors.New("unsafe raw provider response"))
			if e != nil {
				t.Fatal(e)
			}
			if m.loaded.State.Published != 0 {
				t.Fatal("send failure/uncertainty consumed budget")
			}
			if status == repo.Uncertain {
				_, e = s.ConfirmPublication(context.Background(), k, repo.CommandMeta{ID: "confirm", ExpectedVersion: m.loaded.Snapshot.Version}, repo.ConfirmationCommand{QuestionIndex: 1, AttemptID: "attempt", EventID: "pub", Basis: "server_write_accepted", Reference: "opaque", Reason: "explicit"})
				if !errors.Is(e, repo.ErrPublicationUncertain) {
					t.Fatal(e)
				}
				_, e = s.Finalize(context.Background(), k, repo.CommandMeta{ID: "finish", ExpectedVersion: m.loaded.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end", Reason: "end", Unanswered: []int32{}})
				if !errors.Is(e, repo.ErrPublicationUncertain) {
					t.Fatal(e)
				}
			}
		})
	}
	s, m, _, k := fixture(t, 1, 2, "correct", nil)
	confirmation := repo.ConfirmationCommand{QuestionIndex: 1, AttemptID: "delivery-1", EventID: "delivery-1-published", Basis: "server_write_accepted", Reference: "write accepted only", Reason: "explicit publication confirmation"}
	before := m.loaded.State.Published
	v, e := s.ConfirmPublication(context.Background(), k, repo.CommandMeta{ID: "delivery-1-confirm", ExpectedVersion: 3}, confirmation)
	must(t, v, e)
	if m.loaded.State.Published != before {
		t.Fatal("confirmation replay consumed budget twice")
	}
}

func TestFinalAnswerGateAndObserverFailure(t *testing.T) {
	s, m, _, k := fixture(t, 1, 2, "correct", nil)
	if _, e := s.Finalize(context.Background(), k, repo.CommandMeta{ID: "premature", ExpectedVersion: m.loaded.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end", Reason: "end", Unanswered: []int32{}}); !errors.Is(e, repo.ErrNotReady) {
		t.Fatal("last saved answer skipped terminal assessment", e)
	}
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	_, e = s.Resume(context.Background(), k, op)
	if e != nil {
		t.Fatal(e)
	}
	result, e := s.Finalize(context.Background(), k, repo.CommandMeta{ID: "finish", ExpectedVersion: m.loaded.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end", Reason: "end", Unanswered: []int32{}})
	result = must(t, result, e)
	if result.Bundle == nil || len(result.Bundle.TerminalAssessments) != 1 {
		t.Fatal("ready bundle missing")
	}
	b, e := s.LoadReadyBundle(context.Background(), k)
	b = must(t, b, e)
	if b.Version != result.Bundle.Version {
		t.Fatal("different ready version")
	}
	observer := observerFunc(func(_ context.Context, view ObservationInput) (Observations, error) {
		if view.PublishedTarget == "" {
			return Observations{}, nil
		}
		return Observations{}, errors.New("private observer failure")
	})
	s, m, _, k = followup(t, "unknown", 2, observer)
	op, e = s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	r, e := s.Resume(context.Background(), k, op)
	if !errors.Is(e, ErrAssociationUnavailable) || r.AssociationError == nil || r.AssociationError.Code != p.ExecutionFailed || r.EvaluationReceipt == nil {
		t.Fatal("observer failure discarded assessment or invented linkage")
	}
}

func TestPreflightAndUnknownErrorsRemainExplicit(t *testing.T) {
	for _, failure := range []error{errors.New("provider said timeout but has no stable type"), context.DeadlineExceeded} {
		s, m, w, k := fixture(t, 1, 2, "correct", nil)
		w.run = func(context.Context, intervieweval.AssessmentInput, strategy.Budget) (interviewworkflow.Result, error) {
			return interviewworkflow.Result{Err: failure}, failure
		}
		op, e := s.Start(context.Background(), request(k, 1))
		op = must(t, op, e)
		r, e := s.Resume(context.Background(), k, op)
		if e == nil || r.EvaluationReceipt == nil || m.evaluations[0].Adopt || r.Assessment.Quality.Value != nil {
			t.Fatal("preflight failure lost or fabricated success")
		}
		if failure == context.DeadlineExceeded {
			if r.Assessment.Status != p.AssessmentDeadline {
				t.Fatal("known deadline lost")
			}
		} else if r.Assessment.Status != p.PreflightFailed || r.Assessment.Error.Code != p.ExecutionFailed {
			t.Fatal("error text was guessed as deadline")
		}
	}
}

func TestPrepareConflictFreezesAfterEvaluationAndDependencies(t *testing.T) {
	var missing *mockWorkflow
	if _, e := New(nil, missing, nil); e == nil {
		t.Fatal("nil dependencies accepted")
	}
	s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
	m.failures["prepare"] = []injectedFailure{{err: repo.ErrVersionConflict}}
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	for n := 0; n < 2; n++ {
		r, e := s.Resume(context.Background(), k, op)
		if !errors.Is(e, repo.ErrVersionConflict) || r.EvaluationReceipt == nil || !r.VersionBlocked {
			t.Fatal("prepare conflict discarded assessment or rebased")
		}
	}
	if w.calls != 1 || len(m.evaluations) != 1 || len(m.prepareMetas) != 2 { // initial prepare plus one conflict
		t.Fatal("blocked prepare was called again")
	}
}

func TestWorkflowAndObserverInputsAreOwned(t *testing.T) {
	observer := observerFunc(func(_ context.Context, v ObservationInput) (Observations, error) {
		out := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		if v.PublishedTarget != "" {
			v.Assessment.Quality.Value.Depth = "observer mutation"
			index := 0
			out.Corrections = []Observation{{EventID: "owned-observation", TargetErrorID: v.PublishedTarget, Question: v.Question, Kind: interviewstate.Corrected, FactIndex: &index, Reason: "explicit corrected fact"}}
		}
		return out, nil
	})
	s, m, w, k := followup(t, "correct", 2, observer)
	before := cloned(m.loaded)
	w.run = func(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
		in.History[0].Answer = "workflow mutation"
		return workflowOutput(ctx, in, b, "correct")
	}
	op, e := s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	if !reflect.DeepEqual(before, m.loaded) {
		t.Fatal("Start mutated repository-owned state/source")
	}
	r, e := s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	if r.Assessment.Quality.Value.Depth != intervieweval.QualitySufficient || m.loaded.Sources.Dialogues[0].Answer != "claim with conditions" {
		t.Fatal("injected consumer mutated retained operation/input")
	}
}
