package interviewpersistence

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
)

func goodQuality() intervieweval.QualityAssessment {
	return intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualitySufficient, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
}
func testFact(v intervieweval.Verdict) intervieweval.FactCheckResult {
	f := intervieweval.FactCheckResult{Quote: "claim", Claim: "provisional claim", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: v, Severity: intervieweval.SeverityNone, Reason: "not authoritative"}
	if v == intervieweval.VerdictIncorrect {
		f.Severity = intervieweval.SeverityE2
		f.Correction = "test correction"
	}
	return f
}
func workflowOutput(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget, mode string) (interviewworkflow.Result, error) {
	q := goodQuality()
	fact := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{testFact(intervieweval.VerdictIncorrect)}}
	switch mode {
	case "correct":
		fact.Claims[0] = testFact(intervieweval.VerdictCorrect)
	case "unknown":
		fact.Claims[0] = testFact(intervieweval.VerdictUnknown)
	case "none":
		fact.Status = intervieweval.FactStatusNoCheckableClaims
		fact.Claims = []intervieweval.FactCheckResult{}
	case "soft":
		fact.Claims[0] = testFact(intervieweval.VerdictCorrect)
		q.Depth = intervieweval.QualityInsufficient
		q.Deficiencies = []string{"depth"}
		q.FollowUpTopics = []string{"boundaries"}
	}
	parallel := feedback.ParallelAssessment{QuestionIndex: in.QuestionIndex, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &fact}}
	if mode == "fact_only" || mode == "both_failed" {
		parallel.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Failed, Err: errors.New("private model error")}
	}
	if mode == "quality_only" || mode == "both_failed" {
		parallel.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("private API data")}
	}
	if mode == "both_failed" {
		parallel.Err = errors.Join(feedback.ErrAllAssessmentsFailed, parallel.Quality.Err, parallel.Fact.Err)
	}
	if mode == "canceled" {
		parallel.Err = context.Canceled
	}
	if mode == "deadline" {
		parallel.Err = context.DeadlineExceeded
	}
	out := interviewworkflow.Result{Assessment: parallel, Err: parallel.Err}
	if out.Err != nil {
		return out, out.Err
	}
	d, err := strategy.Route(ctx, strategy.Request{Input: in, Assessment: parallel, Budget: b})
	if err != nil {
		out.Err = err
		return out, err
	}
	out.Decision = d
	if d.Status == strategy.Generate {
		if mode == "interviewer_failure" {
			out.Err = errors.New("private completion response")
			return out, out.Err
		}
		out.Question = &interviewnext.Question{QuestionText: fmt.Sprintf("next-%d", in.QuestionIndex+1)}
	}
	return out, nil
}
func fixture(t *testing.T, total int32, limit int, mode string, observer Observer) (*Service, *mockRepository, *mockWorkflow, repo.OwnerKey) {
	t.Helper()
	k := repo.OwnerKey{UserID: 7, ReportID: 11, SessionID: "Session-A"}
	m := newMock(k)
	w := &mockWorkflow{trace: &m.trace, run: func(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
		return workflowOutput(ctx, in, b, mode)
	}}
	s, err := New(m, w, observer)
	s = must(t, s, err)
	v, e := s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: total, FollowUpLimit: limit})
	must(t, v, e)
	v, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, "initial question", "Topic-A")
	must(t, v, e)
	publish(t, s, m, k, 1)
	addAnswer(m, k, 1, "initial question")
	return s, m, w, k
}
func addAnswer(m *mockRepository, k repo.OwnerKey, index int32, question string) {
	m.loaded.Sources.Dialogues = append(m.loaded.Sources.Dialogues, p.DialogueSource{Scope: k, ID: uint64(index), QuestionIndex: index, Question: question, Answer: "claim with conditions"})
}
func publish(t *testing.T, s *Service, m *mockRepository, k repo.OwnerKey, index int32) {
	t.Helper()
	id := fmt.Sprintf("delivery-%d", index)
	meta := repo.CommandMeta{ID: id, ExpectedVersion: m.loaded.Snapshot.Version}
	r, e := s.RecordSending(context.Background(), k, meta, index, id)
	r = must(t, r, e)
	if r.NetworkSendPermitted {
		t.Fatal("storage receipt granted network permission")
	}
	r, e = s.RecordDeliveryResult(context.Background(), k, repo.CommandMeta{ID: id + "-written", ExpectedVersion: r.Receipt.Version}, index, id, repo.Written, nil)
	r = must(t, r, e)
	v, e := s.ConfirmPublication(context.Background(), k, repo.CommandMeta{ID: id + "-confirm", ExpectedVersion: r.Receipt.Version}, repo.ConfirmationCommand{QuestionIndex: index, EventID: id + "-published", AttemptID: id, Basis: "server_write_accepted", Reference: "write accepted only", Reason: "explicit publication confirmation"})
	must(t, v, e)
}
func request(k repo.OwnerKey, index int32) Request {
	return Request{Owner: k, QuestionIndex: index, Identity: Identity{OperationID: fmt.Sprintf("op-%d", index), AttemptID: fmt.Sprintf("attempt-%d", index), EvaluationCommandID: fmt.Sprintf("evaluate-%d", index), PrepareCommandID: fmt.Sprintf("prepare-%d", index)}, Domain: "Python", Difficulty: "advanced", NextTopicID: fmt.Sprintf("Topic-%d-new", index)}
}

func TestServiceMultiRoundAndReady(t *testing.T) {
	observer := observerFunc(func(_ context.Context, v ObservationInput) (Observations, error) {
		out := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
		if v.PublishedTarget != "" {
			index := 0
			out.Corrections = append(out.Corrections, Observation{EventID: "explicit-corrected", TargetErrorID: v.PublishedTarget, Question: v.Question, Kind: interviewstate.Corrected, FactIndex: &index, Reason: "caller explicitly links corrected current fact"})
		}
		return out, nil
	})
	s, m, w, k := fixture(t, 2, 2, "incorrect", observer)
	m.trace = nil
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	if len(m.evaluations) != 0 || m.loaded.State.Published != 1 {
		t.Fatal("Start persisted or published")
	}
	r, e := s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	if !reflect.DeepEqual(m.trace, []string{"load", "workflow", "evaluate", "prepare"}) {
		t.Fatalf("call order %v", m.trace)
	}
	if r.Draft == nil || !r.Draft.Prepared || r.Draft.TargetErrorID != interviewstate.ErrorID(k.SessionID, 1, 0) || r.EvaluationReceipt.RunID == nil {
		t.Fatal("corrective target or real run receipt lost")
	}
	if m.loaded.State.Published != 1 {
		t.Fatal("evaluation/preparation consumed budget")
	}
	publish(t, s, m, k, 2)
	addAnswer(m, k, 2, r.Draft.QuestionText)
	w.run = func(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
		return workflowOutput(ctx, in, b, "correct")
	}
	op, e = s.Start(context.Background(), request(k, 2))
	op = must(t, op, e)
	r, e = s.Resume(context.Background(), k, op)
	r = must(t, r, e)
	id := interviewstate.ErrorID(k.SessionID, 1, 0)
	if r.Draft != nil || r.Decision.Decision.Status != strategy.Stop || m.loaded.State.Errors[id].Status != interviewstate.Resolved {
		t.Fatal("last answer correction or stop lost")
	}
	if len(w.inputs) != 2 || len(w.inputs[1].History) != 1 || w.inputs[1].History[0].Answer != "claim with conditions" || w.budgets[1].RemainingQuestions != 0 {
		t.Fatal("canonical history/budget incorrect")
	}
	end, e := s.Finalize(context.Background(), k, repo.CommandMeta{ID: "finalize", ExpectedVersion: m.loaded.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end", Reason: "final answer assessed", Unanswered: []int32{}})
	end = must(t, end, e)
	if end.Bundle == nil || !end.Bundle.Session.State.Ended || end.Bundle.Session.State.Errors[id].Status != interviewstate.Resolved {
		t.Fatal("ready bundle incorrect")
	}
	t.Logf("workflow_calls=%d real_mock_run_ids=%d,%d final_question=%d events=%d", w.calls, m.loaded.Sources.Runs[0].RunID, m.loaded.Sources.Runs[1].RunID, m.loaded.State.Published, len(m.loaded.Events))
}

func TestFailureAndPartialMapping(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		status       p.AssessmentStatus
		adopt, draft bool
	}{
		{"quality_only", p.PartialSuccess, true, true}, {"fact_only", p.PartialSuccess, true, true}, {"both_failed", p.AssessmentFailed, false, false}, {"canceled", p.AssessmentCanceled, false, false}, {"deadline", p.AssessmentDeadline, false, false}, {"interviewer_failure", p.FullSuccess, true, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s, m, w, k := fixture(t, 2, 2, tc.mode, nil)
			op, e := s.Start(context.Background(), request(k, 1))
			op = must(t, op, e)
			r, e := s.Resume(context.Background(), k, op)
			if tc.adopt && tc.mode != "interviewer_failure" && e != nil {
				t.Fatal(e)
			}
			if !tc.adopt && e == nil {
				t.Fatal("failed execution became success")
			}
			if tc.mode == "interviewer_failure" && e == nil {
				t.Fatal("interviewer error hidden")
			}
			if r.Assessment.Status != tc.status || m.evaluations[0].Adopt != tc.adopt || (r.Draft != nil) != tc.draft || r.EvaluationReceipt == nil || w.calls != 1 {
				t.Fatal("incorrect mapping")
			}
			if tc.mode == "quality_only" && len(m.evaluations[0].Events) != 0 {
				t.Fatal("missing fact role invented error")
			}
			if tc.mode == "fact_only" && r.Draft.TargetErrorID == "" {
				t.Fatal("fact-only corrective target lost")
			}
			if m.loaded.State.Published != 1 {
				t.Fatal("failure/preparation consumed question count")
			}
		})
	}
}

func TestTerminalFailureFallbackIsModelFreeAndFinalizes(t *testing.T) {
	s, m, w, k := fixture(t, 2, 2, "deadline", nil)
	w.run = func(context.Context, intervieweval.AssessmentInput, strategy.Budget) (interviewworkflow.Result, error) {
		t.Fatal("terminal failure fallback invoked the workflow")
		return interviewworkflow.Result{}, nil
	}

	req := request(k, 1)
	req.TerminalFailure = context.DeadlineExceeded
	op, err := s.Start(context.Background(), req)
	op = must(t, op, err)
	if w.calls != 0 {
		t.Fatalf("workflow calls=%d, want 0", w.calls)
	}

	result, err := s.Resume(context.Background(), k, op)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resume error=%v, want deadline", err)
	}
	if result.EvaluationReceipt == nil || result.EvaluationReceipt.RunID == nil ||
		result.Draft != nil || result.Assessment.Status != p.AssessmentDeadline ||
		result.Assessment.Quality.Status != feedback.NotStarted ||
		result.Assessment.Fact.Status != feedback.NotStarted {
		t.Fatalf("terminal fallback result=%+v", result)
	}
	if len(m.loaded.Sources.Runs) != 1 ||
		m.loaded.Publications[0].TerminalRunID == nil ||
		*m.loaded.Publications[0].TerminalRunID != *result.EvaluationReceipt.RunID {
		t.Fatalf("terminal run was not pinned: runs=%d publication=%+v",
			len(m.loaded.Sources.Runs), m.loaded.Publications[0])
	}

	version := m.loaded.Snapshot.Version
	end, err := s.Finalize(
		context.Background(),
		k,
		repo.CommandMeta{ID: "finish-terminal", ExpectedVersion: version},
		repo.FinalizeCommand{EndEventID: "end-terminal", Reason: "terminal failure closed", Unanswered: []int32{}, AbandonPrepared: true},
	)
	end = must(t, end, err)
	if end.Bundle == nil || !end.Bundle.Session.State.Ended {
		t.Fatal("terminal failure session did not close")
	}
	events := len(m.loaded.Events)

	if repeated, err := s.Start(context.Background(), req); !errors.Is(err, ErrRecoveryRequired) || repeated != nil {
		t.Fatalf("repeated terminal start op=%v err=%v", repeated, err)
	}
	replayed, err := s.Finalize(
		context.Background(),
		k,
		repo.CommandMeta{ID: "finish-terminal", ExpectedVersion: version},
		repo.FinalizeCommand{EndEventID: "end-terminal", Reason: "terminal failure closed", Unanswered: []int32{}, AbandonPrepared: true},
	)
	replayed = must(t, replayed, err)
	if replayed.Receipt == nil || replayed.Receipt.Version != end.Receipt.Version ||
		len(m.loaded.Sources.Runs) != 1 || len(m.loaded.Events) != events || w.calls != 0 {
		t.Fatalf("repeated finish was not idempotent: runs=%d events=%d workflow=%d",
			len(m.loaded.Sources.Runs), len(m.loaded.Events), w.calls)
	}
}

func TestPersistenceRetryUsesFrozenOperation(t *testing.T) {
	for _, step := range []string{"evaluate", "prepare"} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_after_%v", step, after), func(t *testing.T) {
				s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
				injected := repo.ErrStorage
				if after {
					injected = repo.ErrCommitUnknown
				}
				m.failures[step] = []injectedFailure{{err: injected, after: after}}
				op, e := s.Start(context.Background(), request(k, 1))
				op = must(t, op, e)
				first, e := s.Resume(context.Background(), k, op)
				if !errors.Is(e, injected) {
					t.Fatal(e)
				}
				if step == "prepare" && first.EvaluationReceipt == nil {
					t.Fatal("successful evaluation receipt discarded")
				}
				result, e := s.Resume(context.Background(), k, op)
				result = must(t, result, e)
				if w.calls != 1 || !result.Draft.Prepared || len(m.loaded.Sources.Runs) != 1 {
					t.Fatal("retry reran model or duplicated committed assessment")
				}
				if step == "prepare" && len(m.evaluations) != 1 {
					t.Fatal("prepare retry resubmitted evaluation")
				}
				if step == "evaluate" {
					if !reflect.DeepEqual(m.evaluations[0], m.evaluations[1]) || m.evalMetas[0] != m.evalMetas[1] {
						t.Fatal("evaluation retry changed body/version")
					}
				}
				if step == "prepare" {
					if !reflect.DeepEqual(m.prepares[len(m.prepares)-2], m.prepares[len(m.prepares)-1]) || m.prepareMetas[len(m.prepareMetas)-2] != m.prepareMetas[len(m.prepareMetas)-1] {
						t.Fatal("prepare retry changed body/version")
					}
				}
				_, e = s.Resume(context.Background(), k, op)
				if e != nil || w.calls != 1 {
					t.Fatal("completed resume failed")
				}
			})
		}
	}
}

func TestVersionConflictNeverRebases(t *testing.T) {
	s, m, w, k := fixture(t, 2, 2, "incorrect", nil)
	m.failures["evaluate"] = []injectedFailure{{err: repo.ErrVersionConflict}}
	op, e := s.Start(context.Background(), request(k, 1))
	op = must(t, op, e)
	for i := 0; i < 2; i++ {
		r, e := s.Resume(context.Background(), k, op)
		if !errors.Is(e, repo.ErrVersionConflict) || !r.VersionBlocked {
			t.Fatal(e)
		}
	}
	if w.calls != 1 || len(m.evaluations) != 1 {
		t.Fatal("version-conflicted operation was retried or remodeled")
	}
}
