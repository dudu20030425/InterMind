package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/api/handler/interview/mianshi"
	api "ai-eino-interview-agent/api/model/interviews"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewnext"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	service "ai-eino-interview-agent/internal/service/interviewpersistence"
	interviews "ai-eino-interview-agent/internal/service/interviews"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type engineRecords struct {
	interviews.InterviewManager
	calls  int
	status string
}

func (r *engineRecords) UpdateInterviewRecord(_ context.Context, v *api.InterviewRecordDTO) error {
	r.calls++
	r.status = v.Status
	return nil
}

type engineWriter func([]byte) (int, error)

func (w engineWriter) Write(b []byte) (int, error) { return w(b) }

type engineTransport func(context.Context, map[string]interface{}) (mianshi.DeliveryEvidence, error)

func (w engineTransport) SendQuestion(c context.Context, v map[string]interface{}) (mianshi.DeliveryEvidence, error) {
	return w(c, v)
}

type engineObserver func(context.Context, service.ObservationInput) (service.Observations, error)

func (o engineObserver) Observe(c context.Context, v service.ObservationInput) (service.Observations, error) {
	return o(c, v)
}

type enginePipeline struct {
	mode                     string
	assessments, generations int
	trace                    []string
	targets                  []*interviewworkflow.HistoricalTarget
	strategies               []strategy.Strategy
	beforeAssess             func(context.Context, intervieweval.AssessmentInput)
	beforeGenerate           func()
	cancel                   context.CancelFunc
}

func (w *enginePipeline) Assess(ctx context.Context, in intervieweval.AssessmentInput, b strategy.Budget) (feedback.ParallelAssessment, error) {
	w.assessments++
	w.trace = append(w.trace, fmt.Sprintf("assess:%d", in.QuestionIndex))
	if w.beforeAssess != nil {
		w.beforeAssess(ctx, in)
	}
	q := intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualitySufficient, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
	f := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{{Quote: "claim", Claim: "provisional technical claim", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: intervieweval.VerdictIncorrect, Severity: intervieweval.SeverityE2, Reason: "preliminary model judgement", Correction: "HIDDEN_CORRECTION"}}}
	mode := w.mode
	if in.QuestionIndex == 3 {
		mode = "correct"
	}
	if in.QuestionIndex == 1 && (mode == "unknown" || mode == "unlinked" || mode == "no_associated" || mode == "observer_failed" || mode == "target_fact_failed") {
		mode = "incorrect"
	}
	if mode == "no_associated" || mode == "observer_failed" {
		mode = "correct"
	}
	if mode == "target_fact_failed" {
		mode = "fact_failed"
	}
	if mode == "correct_second" {
		if in.QuestionIndex == 1 {
			mode = "incorrect"
		} else {
			mode = "correct"
		}
	}
	if mode == "none" || mode == "unlinked" || mode == "observer_failed" || mode == "deepening" {
		f.Status = intervieweval.FactStatusNoCheckableClaims
		f.Claims = []intervieweval.FactCheckResult{}
	}
	if mode == "correct" {
		f.Claims[0].Verdict = intervieweval.VerdictCorrect
		f.Claims[0].Severity = intervieweval.SeverityNone
	}
	if mode == "unknown" {
		f.Claims[0].Verdict = intervieweval.VerdictUnknown
		f.Claims[0].Severity = intervieweval.SeverityNone
	}
	if mode == "e3" {
		f.Claims[0].Severity = intervieweval.SeverityE3
	}
	if mode == "deepening" {
		q.Depth = intervieweval.QualityInsufficient
		q.Deficiencies = []string{"insufficient derivation"}
		q.FollowUpTopics = []string{"boundary conditions"}
	}
	a := feedback.ParallelAssessment{QuestionIndex: in.QuestionIndex, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &f}}
	if mode == "quality_failed" || mode == "both_failed" {
		a.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Failed, Err: errors.New("quality failure")}
	}
	if mode == "fact_failed" || mode == "both_failed" {
		a.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Failed, Err: errors.New("fact failure")}
	}
	if mode == "both_failed" {
		a.Err = feedback.ErrAllAssessmentsFailed
		return a, a.Err
	}
	if mode == "cancel" || mode == "deadline" {
		if mode == "cancel" && w.cancel != nil {
			w.cancel()
		}
		<-ctx.Done()
		a.Quality = feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Canceled, Err: ctx.Err()}
		a.Fact = feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Canceled, Err: ctx.Err()}
		a.Err = ctx.Err()
		return a, a.Err
	}
	return a, nil
}
func (w *enginePipeline) Generate(_ context.Context, r strategy.Request, d strategy.Decision, h *interviewworkflow.HistoricalTarget) (interviewnext.Question, error) {
	w.generations++
	w.trace = append(w.trace, fmt.Sprintf("generate:%d", r.Input.QuestionIndex))
	w.targets = append(w.targets, h)
	w.strategies = append(w.strategies, d.Strategy)
	if w.beforeGenerate != nil {
		w.beforeGenerate()
	}
	if w.mode == "mutate_generation" {
		if r.Assessment.Fact.Value != nil && len(r.Assessment.Fact.Value.Claims) > 0 {
			r.Assessment.Fact.Value.Claims[0].Correction = "MUTATED"
		}
		if len(r.Input.History) > 0 {
			r.Input.History[0].Answer = "MUTATED"
		}
	}
	if w.mode == "interviewer_failed" {
		return interviewnext.Question{}, errors.New("interviewer decode/model error")
	}
	return interviewnext.Question{QuestionText: fmt.Sprintf("question-%d", r.Input.QuestionIndex+1)}, nil
}

type engineFaults struct {
	repo.Repository
	evaluate, prepare, confirm     int
	unknown                        bool
	conflict                       bool
	confirmEntered, confirmRelease chan struct{}
}

func (r *engineFaults) CommitEvaluation(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.EvaluationCommand) (repo.CommitReceipt, error) {
	if r.conflict {
		return repo.CommitReceipt{}, repo.ErrVersionConflict
	}
	if r.evaluate > 0 {
		r.evaluate--
		return repo.CommitReceipt{}, repo.ErrStorage
	}
	a, e := r.Repository.CommitEvaluation(c, k, m, v)
	if e == nil && r.unknown {
		r.unknown = false
		return repo.CommitReceipt{}, repo.ErrCommitUnknown
	}
	return a, e
}
func (r *engineFaults) PrepareQuestion(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.PrepareQuestionCommand) (repo.CommitReceipt, error) {
	if !v.Initial && r.prepare > 0 {
		r.prepare--
		return repo.CommitReceipt{}, repo.ErrStorage
	}
	return r.Repository.PrepareQuestion(c, k, m, v)
}
func (r *engineFaults) ConfirmPublication(c context.Context, k repo.OwnerKey, m repo.CommandMeta, v repo.ConfirmationCommand) (repo.CommitReceipt, error) {
	if r.confirmEntered != nil {
		close(r.confirmEntered)
		r.confirmEntered = nil
		<-r.confirmRelease
	}
	if r.confirm > 0 {
		r.confirm--
		return repo.CommitReceipt{}, repo.ErrStorage
	}
	return r.Repository.ConfirmPublication(c, k, m, v)
}

type engineHarness struct {
	r                            *repo.MySQL
	store                        *repo.OfflineStore
	faults                       *engineFaults
	key                          repo.OwnerKey
	sm                           *mianshi.SessionManager
	s                            *mianshi.InterviewSession
	e                            *mianshi.InterviewEngine
	pipeline                     *enginePipeline
	records                      *engineRecords
	options                      mianshi.OptimizationOptions
	sends, saves, first, reports int
	transportStatus              repo.DeliveryStatus
	fast                         bool
	auto                         bool
	endAt                        int32
}

func newEngineHarness(t *testing.T, mode string, total int32) *engineHarness {
	t.Helper()
	r, store, key := repo.NewOfflineRepository(t)
	sm := mianshi.NewSessionManager()
	s := sm.CreateSession(uint(key.UserID), key.ReportID, 0, false, "", "专项面试", "Python", "advanced")
	key.SessionID = s.SessionID
	x := &engineHarness{r: r, store: store, key: key, sm: sm, s: s, pipeline: &enginePipeline{mode: mode}, records: &engineRecords{}, transportStatus: repo.Written, fast: true, auto: true}
	x.faults = &engineFaults{Repository: r}
	x.options = mianshi.OptimizationOptions{Enabled: true, Repository: x.faults, Pipeline: x.pipeline, TotalQuestions: total, TerminalTimeout: time.Second, ModelTimeout: time.Second}
	x.options.GenerateInitial = func(context.Context, string) (string, error) {
		x.first++
		if x.pipeline.assessments != 0 {
			t.Error("first question evaluated nonexistent answer")
		}
		return "question-1", nil
	}
	x.options.SaveDialogue = func(ctx context.Context, d *model.InterviewDialogue) error {
		if ctx.Err() != nil {
			t.Error("QA save inherited cancellation")
		}
		x.saves++
		x.pipeline.trace = append(x.pipeline.trace, fmt.Sprintf("save:%d", *d.QuestionIndex))
		store.SaveAnswer(key, *d.QuestionIndex, d.Question, d.Answer)
		return nil
	}
	x.options.DispatchReports = func(ctx context.Context, _ uint, _ uint64) error {
		if _, err := x.r.LoadReadyBundle(ctx, x.key); err != nil {
			t.Error("MQ before ready", err)
		}
		x.reports++
		return nil
	}
	x.options.Observer = engineObserver(func(_ context.Context, in service.ObservationInput) (service.Observations, error) {
		x.pipeline.trace = append(x.pipeline.trace, fmt.Sprintf("observe:%d", in.Question.QuestionIndex))
		o := service.Observations{Corrections: []service.Observation{}, NewFactIndices: []int{}}
		if in.PublishedTarget == "" {
			return o, nil
		}
		if x.pipeline.mode == "observer_failed" {
			return o, errors.New("private observer response")
		}
		kind := interviewstate.StillIncorrect
		if in.Question.QuestionIndex == 3 {
			kind = interviewstate.Corrected
		} else if x.pipeline.mode == "correct_second" {
			kind = interviewstate.Corrected
		} else if x.pipeline.mode == "partial" {
			kind = interviewstate.PartlyCorrected
		} else if x.pipeline.mode == "unknown" {
			kind = interviewstate.Unconfirmed
		} else if x.pipeline.mode == "fact_failed" || x.pipeline.mode == "target_fact_failed" {
			kind = interviewstate.VerificationFailed
		}
		if x.pipeline.mode == "unlinked" || x.pipeline.mode == "no_associated" {
			return o, nil
		}
		var i *int
		if kind != interviewstate.VerificationFailed {
			index := 0
			i = &index
		}
		o.Corrections = []service.Observation{{EventID: fmt.Sprintf("explicit-q%d", in.Question.QuestionIndex), TargetErrorID: in.PublishedTarget, Question: in.Question, Kind: kind, FactIndex: i, Reason: "explicit test-only semantic association"}}
		return o, nil
	})
	x.options.Transport = engineTransport(func(_ context.Context, v map[string]interface{}) (mianshi.DeliveryEvidence, error) {
		x.sends++
		index := int32(v["index"].(int))
		if x.fast && x.auto {
			x.submit(t, index)
		}
		if x.transportStatus != repo.Written {
			return mianshi.DeliveryEvidence{Status: x.transportStatus}, io.ErrClosedPipe
		}
		return mianshi.DeliveryEvidence{Status: repo.Written, Reference: "offline-explicit-transport-evidence"}, nil
	})
	x.pipeline.beforeAssess = func(_ context.Context, in intervieweval.AssessmentInput) {
		if x.saves != int(in.QuestionIndex) {
			t.Error("evaluation before canonical QA save")
		}
		l, err := r.LoadOwned(context.Background(), key)
		if err != nil || l.State.Published != in.QuestionIndex {
			t.Error("evaluation before publication confirmation", err)
		}
	}
	return x
}
func (x *engineHarness) submit(t *testing.T, index int32) {
	t.Helper()
	if err := x.sm.SubmitAnswer(x.s.SessionID, index+1, "wrong"); !errors.Is(err, mianshi.ErrQuestionMismatch) {
		t.Error("wrong index accepted", err)
	}
	if err := x.sm.SubmitAnswer(x.s.SessionID, index, "claim with conditions"); err != nil {
		t.Error(err)
	}
	if err := x.sm.SubmitAnswer(x.s.SessionID, index, "duplicate"); err == nil {
		t.Error("duplicate answer accepted")
	}
	if x.endAt == index {
		x.s.BeginEnd()
	}
}
func (x *engineHarness) build(t *testing.T) {
	t.Helper()
	w := engineWriter(func(b []byte) (int, error) {
		if x.auto && !x.fast && strings.Contains(string(b), "event: ready_for_answer\n") {
			x.submit(t, x.s.CurrentQuestion())
		}
		return len(b), nil
	})
	x.e = mianshi.NewInterviewEngineWithOptimization(x.sm, x.records, w, x.options)
}
func (x *engineHarness) run(t *testing.T) {
	t.Helper()
	x.build(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x.s.SetCancel(cancel)
	x.pipeline.cancel = cancel
	x.e.RunInterviewLoop(ctx, x.s)
}
func (x *engineHarness) load(t *testing.T) repo.LoadedSession {
	t.Helper()
	v, e := x.r.LoadOwned(context.Background(), x.key)
	return ok(t, v, e)
}

func TestEngineRealPersistenceHistoricalOrdering(t *testing.T) {
	for _, mode := range []string{"incorrect", "e3", "partial", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			x := newEngineHarness(t, mode, 3)
			x.run(t)
			status, count, _, err := x.s.Snapshot()
			if err != nil || status != "completed" || count != 3 {
				t.Fatal(status, count, err)
			}
			l := x.load(t)
			id := interviewstate.ErrorID(x.key.SessionID, 1, 0)
			if len(l.State.Errors) != 1 || l.State.Errors[id].Status != interviewstate.Resolved || l.State.Errors[id].FirstQuestion != 1 || l.Snapshot.ErrorSources[0].Source.RunID != 1 {
				t.Fatal("historical identity/source changed")
			}
			if x.pipeline.assessments != 3 || x.pipeline.generations != 2 || x.first != 1 || x.sends != 3 || x.reports != 1 {
				t.Fatal("role/first/last call counts incorrect")
			}
			if x.pipeline.strategies[0] != strategy.Corrective || (mode == "unknown" && x.pipeline.strategies[1] != strategy.Clarification) {
				t.Fatal("incorrect automatic strategy", x.pipeline.strategies)
			}
			h := x.pipeline.targets[1]
			if h == nil || h.ErrorID != id || h.AssociationEventID != "explicit-q2" || h.CurrentAttemptID != "engine:attempt:2" {
				t.Fatal("historical identity absent during generation")
			}
			b, e := json.Marshal(h)
			b = ok(t, b, e)
			if strings.Contains(string(b), "HIDDEN_CORRECTION") {
				t.Fatal("reference answer leaked")
			}
			want := []string{"save:1", "assess:1", "observe:1", "generate:1", "save:2", "assess:2", "observe:2", "generate:2", "save:3", "assess:3", "observe:3"}
			if !reflect.DeepEqual(x.pipeline.trace, want) {
				t.Fatal(x.pipeline.trace)
			}
			if _, e := x.e.LoadOptimizationReady(context.Background(), x.s); e != nil {
				t.Fatal(e)
			}
			x.e.RunInterviewLoop(context.Background(), x.s)
			if x.sends != 3 || x.records.calls != 1 {
				t.Fatal("second execution owner ran")
			}
			if e := x.sm.SubmitAnswer(x.s.SessionID, 3, "late"); !errors.Is(e, mianshi.ErrSessionEnding) {
				t.Fatal("post-end answer accepted")
			}
			t.Logf("trace=%v historical=%s proof=%s last_eval=true", x.pipeline.trace, h.ErrorID, h.AssociationEventID)
		})
	}
}

func TestEngineFailureAndRetryBoundaries(t *testing.T) {
	for _, name := range []string{"evaluate_retry", "prepare_retry", "unknown_commit", "evaluate_failed", "prepare_failed", "version_conflict", "interviewer_failed", "both_failed", "cancel", "deadline", "quality_failed", "fact_failed", "none", "deepening"} {
		t.Run(name, func(t *testing.T) {
			mode := "none"
			if name == "interviewer_failed" || name == "both_failed" || name == "cancel" || name == "deadline" || name == "quality_failed" || name == "fact_failed" || name == "deepening" {
				mode = name
			}
			x := newEngineHarness(t, mode, 2)
			switch name {
			case "evaluate_retry":
				x.faults.evaluate = 1
			case "prepare_retry":
				x.faults.prepare = 1
			case "unknown_commit":
				x.faults.unknown = true
			case "evaluate_failed":
				x.faults.evaluate = 2
			case "prepare_failed":
				x.faults.prepare = 2
			case "version_conflict":
				x.faults.conflict = true
			case "deadline":
				x.options.ModelTimeout = time.Millisecond
			}
			x.run(t)
			_, count, _, err := x.s.Snapshot()
			failed := name == "evaluate_failed" || name == "prepare_failed" || name == "version_conflict" || name == "interviewer_failed" || name == "both_failed" || name == "cancel" || name == "deadline"
			if (err != nil) != failed {
				t.Fatal("failure classification", err)
			}
			if x.saves != int(count) || count < 1 || x.pipeline.assessments != int(count) {
				t.Fatal("lost QA or reran assessment")
			}
			l := x.load(t)
			if name == "evaluate_failed" || name == "version_conflict" {
				if len(l.Sources.Dialogues) != 1 || len(l.Sources.Runs) != 0 || x.reports != 0 {
					t.Fatal("raw answer lost or false ready")
				}
			}
			if name == "deepening" && x.pipeline.strategies[0] != strategy.Deepening {
				t.Fatal("quality insufficiency not routed")
			}
			if name == "prepare_failed" {
				if len(l.Sources.Runs) != 1 || x.pipeline.generations != 1 {
					t.Fatal("evaluation lost or model rerun")
				}
			}
			if name == "both_failed" || name == "cancel" || name == "deadline" {
				if len(l.Sources.Runs) != 1 || l.Sources.Runs[0].Fact.Value != nil || x.pipeline.generations != 0 {
					t.Fatal("failed assessment became valid fact")
				}
			}
		})
	}
}

func TestEnginePublicationEvidenceAndBudget(t *testing.T) {
	for _, name := range []string{"send_failed", "uncertain", "confirm_retry", "confirm_failed", "no_transport"} {
		t.Run(name, func(t *testing.T) {
			x := newEngineHarness(t, "none", 1)
			if name == "send_failed" {
				x.transportStatus = repo.SendFailed
				x.fast = false
			}
			if name == "uncertain" {
				x.transportStatus = repo.Uncertain
			}
			if name == "confirm_retry" {
				x.faults.confirm = 1
			}
			if name == "confirm_failed" {
				x.faults.confirm = 2
			}
			if name == "no_transport" {
				x.options.Transport = nil
			}
			x.run(t)
			_, _, _, err := x.s.Snapshot()
			if (err == nil) != (name == "confirm_retry") {
				t.Fatal(name, err)
			}
			if name == "no_transport" {
				if x.first != 0 || x.sends != 0 {
					t.Fatal("unsupported initialization fell back")
				}
				return
			}
			if name == "uncertain" || name == "confirm_failed" {
				if !errors.Is(err, mianshi.ErrUnconfirmedAnswerSaved) || x.saves != 1 || x.pipeline.assessments != 0 || x.sends != 1 {
					t.Fatal("unconfirmed accepted answer was lost or falsely evaluated", err)
				}
				pending, loadErr := x.r.LoadOwned(context.Background(), x.key)
				if loadErr != nil || len(pending.PendingDialogues) != 1 || len(pending.Sources.Dialogues) != 0 {
					t.Fatal("saved unconfirmed answer not recovered separately", loadErr)
				}
				if _, readyErr := x.r.LoadReadyBundle(context.Background(), x.key); !errors.Is(readyErr, repo.ErrPublicationUncertain) {
					t.Fatal("pending answer bypassed Ready gate", readyErr)
				}
				rows := x.store.Rows("interview_state_sessions")
				if rows[0]["published_count"] != int64(0) || rows[0]["ready_version"] != nil {
					t.Fatal("unconfirmed publication consumed budget or became ready")
				}
				return
			}
			l := x.load(t)
			if name != "confirm_retry" && l.State.Published != 0 {
				t.Fatal("unconfirmed publication consumed budget")
			}
			if x.sends != 1 {
				t.Fatal("network send repeated on DB retry")
			}
			if name == "uncertain" || name == "confirm_failed" {
				if x.saves != 1 || l.ReadyVersion != nil || x.pipeline.assessments != 0 {
					t.Fatal("fast answer lost or evaluated before confirmation")
				}
			}
		})
	}
}

func TestEngineFastAnswerConfirmationBarrier(t *testing.T) {
	x := newEngineHarness(t, "none", 1)
	x.fast = false
	x.auto = false
	entered, release := make(chan struct{}), make(chan struct{})
	x.faults.confirmEntered = entered
	x.faults.confirmRelease = release
	x.build(t)
	done := make(chan struct{})
	go func() { defer close(done); x.e.RunInterviewLoop(context.Background(), x.s) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation not reached")
	}
	x.submit(t, 1)
	if x.saves != 0 || x.pipeline.assessments != 0 || x.load(t).State.Published != 0 {
		t.Fatal("pending answer processed before confirm")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("engine did not finish")
	}
	if x.saves != 1 || x.pipeline.assessments != 1 || x.load(t).State.Published != 1 {
		t.Fatal("fast answer silently lost")
	}
}

func TestEngineEarlyEndPreservesLastAcceptedEvaluation(t *testing.T) {
	x := newEngineHarness(t, "none", 20)
	x.endAt = 1
	x.run(t)
	_, count, _, err := x.s.Snapshot()
	if err != nil || count != 1 || x.pipeline.assessments != 1 {
		t.Fatal(count, err)
	}
	l := x.load(t)
	if !l.State.Ended || len(l.Sources.Runs) != 1 || l.ReadyVersion == nil || x.sends != 1 {
		t.Fatal("accepted final answer not terminal before end")
	}
}

func TestEngineNoFactAndResolvedTarget(t *testing.T) {
	for _, mode := range []string{"unlinked", "no_associated", "observer_failed", "target_fact_failed", "correct_second"} {
		t.Run(mode, func(t *testing.T) {
			x := newEngineHarness(t, mode, 3)
			x.run(t)
			l := x.load(t)
			id := interviewstate.ErrorID(x.key.SessionID, 1, 0)
			record := l.State.Errors[id]
			if len(l.State.Errors) != 1 {
				t.Fatal("duplicate historical identity")
			}
			if mode == "correct_second" {
				if record.Status != interviewstate.Resolved || x.pipeline.targets[1] != nil {
					t.Fatal("resolved error still targeted")
				}
				return
			}
			if record.Status == interviewstate.Resolved || record.Latest.Fact != nil {
				t.Fatal("absence of association invented a correction")
			}
			want := interviewstate.Unconfirmed
			if mode == "target_fact_failed" {
				want = interviewstate.VerificationFailed
			}
			if record.Latest.Kind != want {
				t.Fatal(record.Latest.Kind)
			}
			root := x.store.Rows("interview_state_sessions")[0]
			text := string(root["commands_json"].([]byte))
			if mode == "unlinked" && !strings.Contains(text, string(repo.NoCheckableClaims)) || mode == "no_associated" && !strings.Contains(text, string(repo.NoAssociatedFact)) || mode == "observer_failed" && !strings.Contains(text, string(repo.AssociationFailed)) {
				t.Fatal("missing nil-Fact provenance")
			}
			if strings.Contains(text, "private observer response") {
				t.Fatal("raw association error persisted")
			}
		})
	}
}

func TestEngineTwentiethAnswerStillEvaluated(t *testing.T) {
	x := newEngineHarness(t, "none", 20)
	// Full source auditing is deliberately expensive under -race at round 20.
	// This is a completion test; cancellation/deadline behavior has dedicated tests.
	x.options.ModelTimeout = 30 * time.Second
	x.options.TerminalTimeout = 30 * time.Second
	x.run(t)
	_, count, _, err := x.s.Snapshot()
	if err != nil || count != 20 || x.pipeline.assessments != 20 || x.pipeline.generations != 19 || x.sends != 20 {
		t.Fatal(count, x.pipeline.assessments, x.pipeline.generations, err)
	}
	l := x.load(t)
	if len(l.Sources.Runs) != 20 || l.Sources.Runs[19].WorkflowStatus != "stopped" || l.ReadyVersion == nil {
		t.Fatal("last question missing terminal stop")
	}
}

func TestEngineEndWithUnansweredQuestion(t *testing.T) {
	x := newEngineHarness(t, "none", 20)
	x.fast = false
	x.auto = false
	x.build(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x.s.SetCancel(cancel)
	// A transport may report success and the user may end without an answer.
	x.options.Transport = engineTransport(func(context.Context, map[string]interface{}) (mianshi.DeliveryEvidence, error) {
		x.s.BeginEnd()
		return mianshi.DeliveryEvidence{Status: repo.Written, Reference: "explicit-test-write"}, nil
	})
	x.e = mianshi.NewInterviewEngineWithOptimization(x.sm, x.records, io.Discard, x.options)
	x.e.RunInterviewLoop(ctx, x.s)
	status, count, _, err := x.s.Snapshot()
	if err != nil || status != "cancelled" || count != 0 || x.pipeline.assessments != 0 {
		t.Fatal(status, count, err)
	}
	b, err := x.e.LoadOptimizationReady(context.Background(), x.s)
	b = ok(t, b, err)
	if !reflect.DeepEqual(b.Unanswered, []int32{1}) {
		t.Fatal(b.Unanswered)
	}
}

func TestEngineDisconnectStillSavesAndEvaluatesBufferedAnswer(t *testing.T) {
	x := newEngineHarness(t, "none", 1)
	x.e = mianshi.NewInterviewEngineWithOptimization(x.sm, x.records, engineWriter(func(b []byte) (int, error) {
		if strings.Contains(string(b), "event: ready_for_answer\n") {
			return 0, io.ErrClosedPipe
		}
		return len(b), nil
	}), x.options)
	x.e.RunInterviewLoop(context.Background(), x.s)
	_, count, _, err := x.s.Snapshot()
	if err == nil || count != 1 || x.pipeline.assessments != 1 || x.saves != 1 {
		t.Fatal("disconnect lost accepted QA/evaluation", count, err)
	}
	if x.load(t).ReadyVersion == nil || x.reports != 0 {
		t.Fatal("invalid final gate or report dispatch")
	}
}

func TestEngineOwnershipAndInvalidSourceRemainBlocked(t *testing.T) {
	for _, name := range []string{"owner", "question", "source"} {
		t.Run(name, func(t *testing.T) {
			x := newEngineHarness(t, "incorrect", 2)
			if name == "owner" {
				x.s.UserID++
			}
			if name == "question" {
				save := x.options.SaveDialogue
				x.options.SaveDialogue = func(ctx context.Context, d *model.InterviewDialogue) error {
					i := int32(2)
					d.QuestionIndex = &i
					return save(ctx, d)
				}
			}
			if name == "source" {
				x.pipeline.beforeGenerate = func() { x.store.SetValue("interview_dialogues", 0, "answer", "tampered answer") }
			}
			x.run(t)
			_, _, _, err := x.s.Snapshot()
			if err == nil || x.reports != 0 {
				t.Fatal("invalid owned/source state accepted")
			}
			if name == "owner" && x.pipeline.assessments != 0 {
				t.Fatal("models called before owner validation")
			}
		})
	}
}

func TestEngineTopicBudgetDoesNotRetargetSkippedError(t *testing.T) {
	x := newEngineHarness(t, "incorrect", 3)
	limit := 1
	x.options.MaxFollowUps = &limit
	x.run(t)
	_, _, _, err := x.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	l := x.load(t)
	id := interviewstate.ErrorID(x.key.SessionID, 1, 0)
	if x.pipeline.strategies[1] != strategy.NewTopic || x.pipeline.targets[1] != nil || l.State.Errors[id].Status == interviewstate.Resolved || l.State.Errors[id].FollowUps != 1 || l.State.Topics["topic:1"].FollowUpsUsed != 1 {
		t.Fatal("budget override, lost error, or false correction")
	}
}

var _ service.Pipeline = (*enginePipeline)(nil)

func TestEngineRawSaveFailureIsNotUnansweredReady(t *testing.T) {
	x := newEngineHarness(t, "none", 1)
	x.options.SaveDialogue = func(context.Context, *model.InterviewDialogue) error { return errors.New("DAO write failed") }
	x.run(t)
	_, count, _, err := x.s.Snapshot()
	if !errors.Is(err, mianshi.ErrRawAnswerNotSaved) || count != 0 || x.pipeline.assessments != 0 || x.reports != 0 {
		t.Fatal("raw save failure hidden", count, err)
	}
	if x.load(t).ReadyVersion != nil {
		t.Fatal("received but unsaved answer falsely recorded as unanswered/ready")
	}
}

func TestEngineUnassociatedCurrentErrorBlocksBeforeGeneration(t *testing.T) {
	x := newEngineHarness(t, "incorrect", 3)
	x.options.Observer = nil
	x.run(t)
	_, count, _, err := x.s.Snapshot()
	if !errors.Is(err, service.ErrAssociationUnavailable) || count != 2 || x.pipeline.generations != 1 || x.sends != 2 {
		t.Fatal("unassociated history was passed to generation", count, err)
	}
	l := x.load(t)
	id := interviewstate.ErrorID(x.key.SessionID, 1, 0)
	if len(l.State.Errors) != 1 || l.State.Errors[id].Latest.Kind != interviewstate.Unconfirmed || l.State.Errors[id].Latest.Fact != nil || l.State.Errors[id].Status == interviewstate.Resolved {
		t.Fatal("unassociated fact fabricated identity or correction")
	}
}

func TestEngineGenerationDoesNotOwnCanonicalEvaluation(t *testing.T) {
	x := newEngineHarness(t, "mutate_generation", 3)
	x.run(t)
	_, _, _, err := x.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	l := x.load(t)
	for _, run := range l.Sources.Runs {
		if run.Fact.Value != nil && run.Fact.Value.Claims[0].Correction != "HIDDEN_CORRECTION" {
			t.Fatal("generator mutated canonical evaluation")
		}
	}
	for _, dialogue := range l.Sources.Dialogues {
		if strings.Contains(dialogue.Answer, "MUTATED") {
			t.Fatal("generator mutated canonical dialogue")
		}
	}
}

type engineADKModel struct {
	role     int
	text     string
	entered  chan int
	release  <-chan struct{}
	messages chan []*schema.Message
}

func (m *engineADKModel) Generate(ctx context.Context, messages []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	if m.role < 2 {
		select {
		case m.entered <- m.role:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-m.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		m.messages <- messages
	}
	return schema.AssistantMessage(m.text, nil), nil
}
func (m *engineADKModel) Stream(context.Context, []*schema.Message, ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("unexpected streaming")
}
func (m *engineADKModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return nil, errors.New("unexpected tools")
}

func TestEngineWithRealWorkflowAgentsAndParallelBarrier(t *testing.T) {
	x := newEngineHarness(t, "incorrect", 2)
	entered, release := make(chan int, 4), make(chan struct{})
	messages := make(chan []*schema.Message, 1)
	quality := `{"completeness":"sufficient","depth":"sufficient","reasoning":"sufficient","engineering":"not_applicable","innovation":"not_applicable","strengths":[],"deficiencies":[],"follow_up_topics":[]}`
	facts := `{"status":"completed","claims":[{"quote":"claim","claim":"provisional technical claim","claim_type":"principle","verdict":"incorrect","severity":"E2","reason":"preliminary model judgement","correction":"HIDDEN_CORRECTION"}]}`
	w, err := interviewworkflow.NewService(context.Background(), &engineADKModel{role: 0, text: quality, entered: entered, release: release}, &engineADKModel{role: 1, text: facts, entered: entered, release: release}, &engineADKModel{role: 2, text: `{"question_text":"question-2"}`, messages: messages})
	if err != nil {
		t.Fatal(err)
	}
	x.options.Pipeline = w
	x.build(t)
	done := make(chan struct{})
	go func() { defer close(done); x.e.RunInterviewLoop(context.Background(), x.s) }()
	seen := map[int]bool{}
	for i := 0; i < 2; i++ {
		select {
		case role := <-entered:
			seen[role] = true
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("both evaluator models did not enter before release")
		}
	}
	if len(seen) != 2 {
		close(release)
		t.Fatal("same role entered twice")
	}
	if x.saves != 1 {
		t.Error("ADK evaluation preceded raw answer save")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("actual workflow/engine did not finish")
	}
	_, count, _, err := x.s.Snapshot()
	if err != nil || count != 2 || x.first != 1 || x.sends != 2 {
		t.Fatal(count, err)
	}
	msg := <-messages
	if len(msg) != 2 || msg[0].Role != schema.System || !strings.Contains(msg[0].Content, "Python") || !strings.Contains(msg[1].Content, `"strategy":"CORRECTIVE"`) || strings.Contains(msg[1].Content, "HIDDEN_CORRECTION") {
		t.Fatal("actual Python Agent context incorrect")
	}
	if x.load(t).ReadyVersion == nil {
		t.Fatal("actual ADK chain bypassed finalize")
	}
	t.Log("actual Engine -> Persistence Service -> Workflow -> parallel Quality/Fact ADK agents -> explicit Observer -> Route -> Python ADK agent -> real Repository test driver; barrier=both entered before release")
}
