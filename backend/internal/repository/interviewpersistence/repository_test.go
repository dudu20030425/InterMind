package interviewpersistence

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"gorm.io/gorm"
)

var testContext = context.Background()

func requireOK[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func create(t *testing.T, r *MySQL, k OwnerKey, total int32) CommitReceipt {
	t.Helper()
	v, e := r.CreateOwnedForReport(testContext, k, CreateCommand{CommandID: "create", TotalLimit: total, FollowUpLimit: 2})
	return requireOK(t, v, e)
}
func current(t *testing.T, r *MySQL, k OwnerKey) LoadedSession {
	t.Helper()
	l, e := r.LoadOwned(testContext, k)
	return requireOK(t, l, e)
}
func meta(t *testing.T, r *MySQL, k OwnerKey, id string) CommandMeta {
	t.Helper()
	return CommandMeta{ID: id, ExpectedVersion: current(t, r, k).Snapshot.Version}
}
func initial(t *testing.T, r *MySQL, k OwnerKey) {
	t.Helper()
	create(t, r, k, 2)
	v, e := r.PrepareQuestion(testContext, k, meta(t, r, k, "prepare-1"), PrepareQuestionCommand{QuestionIndex: 1, QuestionText: "first question", TopicID: "Topic-A", Strategy: strategy.NewTopic, Initial: true})
	requireOK(t, v, e)
	issue(t, r, k, 1)
}
func issue(t *testing.T, r *MySQL, k OwnerKey, index int32) {
	t.Helper()
	prefix := "send-1"
	eventID := "published-1"
	if index == 2 {
		prefix = "send-2"
		eventID = "published-2"
	}
	v, e := r.RecordDelivery(testContext, k, meta(t, r, k, prefix), DeliveryCommand{QuestionIndex: index, AttemptID: prefix, Status: Sending})
	requireOK(t, v, e)
	v, e = r.RecordDelivery(testContext, k, meta(t, r, k, prefix+"-written"), DeliveryCommand{QuestionIndex: index, AttemptID: prefix, Status: Written})
	requireOK(t, v, e)
	v, e = r.ConfirmPublication(testContext, k, meta(t, r, k, prefix+"-confirm"), ConfirmationCommand{QuestionIndex: index, EventID: eventID, AttemptID: prefix, Basis: "server_write_accepted", Reference: "server-write-only", Reason: "caller publication confirmation"})
	requireOK(t, v, e)
}
func answer(m *memoryDB, k OwnerKey, index int32, question, answer string) {
	m.tables["interview_dialogues"] = append(m.tables["interview_dialogues"], memoryRow{"id": int64(index), "user_id": int64(k.UserID), "report_id": int64(k.ReportID), "question_index": int64(index), "question": question, "answer": answer})
}
func quality() intervieweval.QualityAssessment {
	return intervieweval.QualityAssessment{Completeness: intervieweval.QualitySufficient, Depth: intervieweval.QualitySufficient, Reasoning: intervieweval.QualitySufficient, Engineering: intervieweval.QualitySufficient, Innovation: intervieweval.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
}
func claim(v intervieweval.Verdict) intervieweval.FactCheckResult {
	f := intervieweval.FactCheckResult{Quote: "claim", Claim: "provisional technical claim", ClaimType: intervieweval.ClaimTypePrinciple, Verdict: v, Severity: intervieweval.SeverityNone, Reason: "provisional LLM assessment"}
	if v == intervieweval.VerdictIncorrect {
		f.Severity = intervieweval.SeverityE2
		f.Correction = "correction"
	}
	return f
}
func evaluation(t *testing.T, l LoadedSession, k OwnerKey, verdict intervieweval.Verdict, next string) EvaluationCommand {
	t.Helper()
	var d p.DialogueSource
	for _, source := range l.Sources.Dialogues {
		if source.QuestionIndex == l.State.Published {
			d = source
		}
	}
	ref, e := p.Reference(d)
	ref = requireOK(t, ref, e)
	input := p.InputDTO{SchemaVersion: 1, Domain: "Python", Difficulty: "advanced", Current: ref, History: []p.DialogueRef{}}
	for _, source := range l.Sources.Dialogues {
		if source.QuestionIndex < d.QuestionIndex {
			ref, e := p.Reference(source)
			input.History = append(input.History, requireOK(t, ref, e))
		}
	}
	q := quality()
	f := intervieweval.FactAssessment{Status: intervieweval.FactStatusCompleted, Claims: []intervieweval.FactCheckResult{claim(verdict)}}
	parallel := feedback.ParallelAssessment{QuestionIndex: d.QuestionIndex, Quality: feedback.RoleResult[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: feedback.RoleResult[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &f}}
	budget, e := l.State.Budget()
	budget = requireOK(t, budget, e)
	raw, e := p.ResolveInput(k, input, l.Sources)
	raw = requireOK(t, raw, e)
	decision, e := strategy.Route(testContext, strategy.Request{Input: raw, Assessment: parallel, Budget: budget})
	decision = requireOK(t, decision, e)
	a := AssessmentPayload{SchemaVersion: 1, AttemptID: "original", Input: input, Quality: p.RoleDTO[intervieweval.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: p.RoleDTO[intervieweval.FactAssessment]{Status: feedback.Succeeded, Value: &f}, Status: p.FullSuccess, WorkflowStatus: p.Stopped, Decision: &p.DecisionDTO{BaseVersion: l.Snapshot.Version, Budget: budget, Decision: decision}, SelectedFactIndex: decision.FactIndex}
	if next != "" {
		h, e := p.TextHash(next)
		h = requireOK(t, h, e)
		a.GeneratedQuestionHash = &h
		a.WorkflowStatus = p.Generated
	}
	return EvaluationCommand{Assessment: a, UseForReport: true, Adopt: true, Events: []EventPayload{}}
}
func discover(c *EvaluationCommand, id string) {
	index := 0
	f := c.Assessment.Fact.Value.Claims[0]
	ref := c.Assessment.Input.Current
	c.Events = append(c.Events, EventPayload{ID: id, TopicID: "Topic-A", Kind: interviewstate.Discover, QuestionIndex: ref.QuestionIndex, Fact: &f, AnswerRef: &ref, SourceRun: &RunRef{Current: true}, SourceFactIndex: &index, Reason: "explicit provisional discovery"})
}

func TestCompleteLifecycleAndReady(t *testing.T) {
	r, m, k := setup(t)
	initial(t, r, k)
	before := current(t, r, k)
	if before.State.Published != 1 {
		t.Fatal("publication missing")
	}
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	cmd := evaluation(t, l, k, intervieweval.VerdictIncorrect, "second question")
	discover(&cmd, "discover")
	meta := CommandMeta{ID: "assessment-1", ExpectedVersion: l.Snapshot.Version}
	receipt, e := r.CommitEvaluation(testContext, k, meta, cmd)
	receipt = requireOK(t, receipt, e)
	if receipt.RunID == nil || *receipt.RunID == 0 {
		t.Fatal("missing actual run allocation")
	}
	retry, e := r.CommitEvaluation(testContext, k, meta, cmd)
	retry = requireOK(t, retry, e)
	mustEqual(t, retry, receipt)
	l = current(t, r, k)
	if len(l.Sources.CanonicalRuns) != 1 || l.Publications[0].QuestionDraft != nil {
		t.Fatal("source binding/draft clearing failed")
	}
	id := interviewstate.ErrorID(k.SessionID, 1, 0)
	v, e := r.PrepareQuestion(testContext, k, CommandMeta{ID: "prepare-2", ExpectedVersion: l.Snapshot.Version}, PrepareQuestionCommand{QuestionIndex: 2, QuestionText: "second question", TopicID: "Topic-A", Strategy: strategy.Corrective, TargetErrorID: id, SourceRunID: receipt.RunID})
	requireOK(t, v, e)
	if current(t, r, k).State.Published != 1 {
		t.Fatal("generation consumed budget")
	}
	issue(t, r, k, 2)
	answer(m, k, 2, "second question", "claim corrected")
	l = current(t, r, k)
	cmd2 := evaluation(t, l, k, intervieweval.VerdictCorrect, "")
	f := cmd2.Assessment.Fact.Value.Claims[0]
	ref := cmd2.Assessment.Input.Current
	index := 0
	cmd2.Events = []EventPayload{{ID: "corrected", Kind: interviewstate.Corrected, TopicID: "Topic-A", QuestionIndex: 2, TargetErrorID: id, Fact: &f, AnswerRef: &ref, SourceRun: &RunRef{Current: true}, SourceFactIndex: &index, Reason: "explicit linked outcome"}}
	v, e = r.CommitEvaluation(testContext, k, CommandMeta{ID: "assessment-2", ExpectedVersion: l.Snapshot.Version}, cmd2)
	requireOK(t, v, e)
	if _, e = r.LoadReadyBundle(testContext, k); !errors.Is(e, ErrNotReady) {
		t.Fatal("premature ready")
	}
	l = current(t, r, k)
	final := FinalizeCommand{EndEventID: "end", Reason: "last answer assessed", Unanswered: []int32{}}
	finalMeta := CommandMeta{ID: "finalize", ExpectedVersion: l.Snapshot.Version}
	done, e := r.Finalize(testContext, k, finalMeta, final)
	done = requireOK(t, done, e)
	bundle, e := r.LoadReadyBundle(testContext, k)
	bundle = requireOK(t, bundle, e)
	if len(bundle.TerminalAssessments) != 2 || bundle.Session.State.Errors[id].Status != interviewstate.Resolved || !bundle.Session.State.Ended || bundle.Version != done.Version {
		t.Fatal("invalid ready bundle")
	}
	old, e := r.CommitEvaluation(testContext, k, meta, cmd)
	old = requireOK(t, old, e)
	mustEqual(t, old, receipt)
	if len(m.tables["interview_assessment_runs"]) != 2 {
		t.Fatal("retry allocated another committed run")
	}
	_, e = r.PrepareQuestion(testContext, k, CommandMeta{ID: "prepare-1", ExpectedVersion: 0}, PrepareQuestionCommand{QuestionIndex: 1, QuestionText: "first question", TopicID: "Topic-A", Strategy: strategy.NewTopic, Initial: true})
	if e != nil {
		t.Fatal("prepare retry could not resolve canonical question after draft clearing", e)
	}
	if strings.Contains(string(m.tables["interview_state_sessions"][0]["commands_json"].([]byte)), "first question") {
		t.Fatal("permanent command journal duplicated raw question")
	}
	t.Logf("runs=%d events=%d ready_version=%d receipt_run_id=%d", len(bundle.Session.Sources.Runs), len(bundle.Session.Events), bundle.Version, *receipt.RunID)
}

func TestCreateOwnershipCASAndContext(t *testing.T) {
	r, m, k := setup(t)
	first := create(t, r, k, 2)
	same := create(t, r, k, 2)
	mustEqual(t, first, same)
	_, e := r.CreateOwnedForReport(testContext, k, CreateCommand{CommandID: "create", TotalLimit: 3, FollowUpLimit: 2})
	if !errors.Is(e, ErrIdempotencyConflict) {
		t.Fatal(e)
	}
	foreign := k
	foreign.UserID++
	if _, e = r.LoadOwned(testContext, foreign); !errors.Is(e, ErrOwnership) {
		t.Fatal(e)
	}
	foreign = k
	foreign.SessionID = "session-a"
	if _, e = r.LoadOwned(testContext, foreign); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	_, e = r.PrepareQuestion(testContext, k, CommandMeta{ID: "stale", ExpectedVersion: 99}, PrepareQuestionCommand{Initial: true, QuestionIndex: 1, QuestionText: "q", TopicID: "topic", Strategy: strategy.NewTopic})
	if !errors.Is(e, ErrVersionConflict) {
		t.Fatal(e)
	}
	count := m.begins
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, e = r.LoadOwned(ctx, k); !errors.Is(e, context.Canceled) || m.begins != count {
		t.Fatal("cancellation did not preflight")
	}
	m.blockSQL = "FROM `interview_record`"
	ctx, cancel = context.WithTimeout(testContext, 10*time.Millisecond)
	defer cancel()
	if _, e = r.LoadOwned(ctx, k); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("deadline not propagated")
	}
	m.blockSQL = ""
	if len(m.options) == 0 || m.options[0].ReadOnly {
		t.Fatal("create must be a write transaction")
	}
}

func TestRollbackCASAndUnknownCommit(t *testing.T) {
	for _, kind := range []string{"insert_event_failure", "root_update_failure", "cas_zero", "lost_commit_response"} {
		t.Run(kind, func(t *testing.T) {
			r, m, k := setup(t)
			initial(t, r, k)
			answer(m, k, 1, "first question", "claim")
			l := current(t, r, k)
			cmd := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
			discover(&cmd, "discovery")
			metadata := CommandMeta{ID: "atomic", ExpectedVersion: l.Snapshot.Version}
			before := cloneTables(m.tables)
			switch kind {
			case "insert_event_failure":
				m.failSQL = "INSERT INTO `interview_state_events`"
			case "root_update_failure":
				m.failSQL = "UPDATE `interview_state_sessions`"
			case "cas_zero":
				m.casZero = true
			case "lost_commit_response":
				m.loseCommit = true
			}
			_, e := r.CommitEvaluation(testContext, k, metadata, cmd)
			if e == nil {
				t.Fatal("expected injected failure")
			}
			if kind == "lost_commit_response" {
				if !errors.Is(e, ErrCommitUnknown) {
					t.Fatal(e)
				}
				id := m.next["interview_assessment_runs"]
				receipt, e := r.CommitEvaluation(testContext, k, metadata, cmd)
				receipt = requireOK(t, receipt, e)
				if receipt.RunID == nil || *receipt.RunID != uint64(id) || m.next["interview_assessment_runs"] != id {
					t.Fatal("retry reassigned committed RunID")
				}
			} else {
				if !reflect.DeepEqual(before, m.tables) || m.rollbacks == 0 {
					t.Fatal("transaction left partial writes")
				}
				if kind == "cas_zero" && !errors.Is(e, ErrVersionConflict) {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestBatchIdentityAndCanonicalFreeze(t *testing.T) {
	r, m, k := setup(t)
	initial(t, r, k)
	answer(m, k, 1, "first question", "claim")
	l := current(t, r, k)
	cmd := evaluation(t, l, k, intervieweval.VerdictIncorrect, "next")
	discover(&cmd, "error-origin")
	v, e := r.CommitEvaluation(testContext, k, CommandMeta{ID: "adopt", ExpectedVersion: l.Snapshot.Version}, cmd)
	receipt := requireOK(t, v, e)
	for i, id := range []string{"plan-a", "plan-b"} {
		l = current(t, r, k)
		events := EventsCommand{Events: []EventPayload{{ID: id, TopicID: "Topic-A", Kind: interviewstate.QuestionPlanned, QuestionIndex: 2, Strategy: strategy.Corrective, TargetErrorID: interviewstate.ErrorID(k.SessionID, 1, 0), Reason: "planning only"}}}
		v, e = r.CommitEvents(testContext, k, CommandMeta{ID: id, ExpectedVersion: l.Snapshot.Version}, events)
		requireOK(t, v, e)
		if i == 0 {
			v, e = r.CommitEvents(testContext, k, CommandMeta{ID: id, ExpectedVersion: l.Snapshot.Version}, events)
			requireOK(t, v, e)
		}
	}
	l = current(t, r, k)
	mixed := EventsCommand{Events: []EventPayload{}}
	for _, id := range []string{"plan-a", "plan-b"} {
		mixed.Events = append(mixed.Events, EventPayload{ID: id, TopicID: "Topic-A", Kind: interviewstate.QuestionPlanned, QuestionIndex: 2, Strategy: strategy.Corrective, TargetErrorID: interviewstate.ErrorID(k.SessionID, 1, 0), Reason: "planning only"})
	}
	if _, e = r.CommitEvents(testContext, k, CommandMeta{ID: "mixed", ExpectedVersion: l.Snapshot.Version}, mixed); !errors.Is(e, ErrIdempotencyConflict) {
		t.Fatal(e)
	}
	cmd.Assessment.AttemptID = "second-attempt"
	cmd.Adopt = false
	cmd.UseForReport = false
	cmd.Events = []EventPayload{}
	cmd.Assessment.Decision.BaseVersion = l.Snapshot.Version
	v, e = r.CommitEvaluation(testContext, k, CommandMeta{ID: "audit", ExpectedVersion: l.Snapshot.Version}, cmd)
	requireOK(t, v, e)
	l = current(t, r, k)
	if *l.Publications[0].CanonicalRunID != *receipt.RunID {
		t.Fatal("re-evaluation replaced canonical source")
	}
	cmd.Assessment.AttemptID = "third"
	cmd.UseForReport = true
	cmd.Adopt = true
	cmd.Assessment.Decision.BaseVersion = l.Snapshot.Version
	if _, e = r.CommitEvaluation(testContext, k, CommandMeta{ID: "replace", ExpectedVersion: l.Snapshot.Version}, cmd); e == nil {
		t.Fatal("canonical replacement accepted")
	}
}

func TestDeliveryFailureAndConfirmationIdempotency(t *testing.T) {
	for _, status := range []DeliveryStatus{SendFailed, Uncertain} {
		t.Run(string(status), func(t *testing.T) {
			r, m, k := setup(t)
			create(t, r, k, 2)
			v, e := r.PrepareQuestion(testContext, k, meta(t, r, k, "prepare"), PrepareQuestionCommand{Initial: true, QuestionIndex: 1, QuestionText: "q", TopicID: "topic", Strategy: strategy.NewTopic})
			requireOK(t, v, e)
			v, e = r.RecordDelivery(testContext, k, meta(t, r, k, "sending"), DeliveryCommand{QuestionIndex: 1, AttemptID: "attempt", Status: Sending})
			requireOK(t, v, e)
			v, e = r.RecordDelivery(testContext, k, meta(t, r, k, "failed"), DeliveryCommand{QuestionIndex: 1, AttemptID: "attempt", Status: status, Error: p.CaptureError(errors.New("secret DSN"), p.StageWorkflow)})
			requireOK(t, v, e)
			l := current(t, r, k)
			if l.State.Published != 0 || len(m.tables["interview_state_events"]) != 0 {
				t.Fatal("failed send consumed budget")
			}
			if _, e = r.RecordDelivery(testContext, k, meta(t, r, k, "overwrite"), DeliveryCommand{QuestionIndex: 1, AttemptID: "second-attempt", Status: Sending}); e == nil {
				t.Fatal("undefined second attempt accepted")
			}
			_, e = r.Finalize(testContext, k, meta(t, r, k, "finish"), FinalizeCommand{EndEventID: "end", Reason: "end", Unanswered: []int32{}, AbandonPrepared: true})
			if status == Uncertain && !errors.Is(e, ErrPublicationUncertain) {
				t.Fatal(e)
			}
			if status == SendFailed && e != nil {
				t.Fatal(e)
			}
		})
	}
	r, _, k := setup(t)
	initial(t, r, k)
	l := current(t, r, k)
	c := ConfirmationCommand{QuestionIndex: 1, EventID: "published-1", AttemptID: "send-1", Basis: "server_write_accepted", Reference: "server-write-only", Reason: "caller publication confirmation"}
	receipt, e := r.ConfirmPublication(testContext, k, CommandMeta{ID: "send-1-confirm", ExpectedVersion: 3}, c)
	requireOK(t, receipt, e)
	if current(t, r, k).State.Published != l.State.Published {
		t.Fatal("confirmation retry double-counted")
	}
	c.Reference = "different"
	if _, e = r.ConfirmPublication(testContext, k, CommandMeta{ID: "send-1-confirm", ExpectedVersion: 3}, c); !errors.Is(e, ErrIdempotencyConflict) {
		t.Fatal(e)
	}
}

func TestLockOrderSQL(t *testing.T) {
	r, m, k := setup(t)
	create(t, r, k, 2)
	m.queries = nil
	v, e := r.PrepareQuestion(testContext, k, CommandMeta{ID: "prepare"}, PrepareQuestionCommand{Initial: true, QuestionIndex: 1, QuestionText: "q", TopicID: "topic", Strategy: strategy.NewTopic})
	requireOK(t, v, e)
	if len(m.queries) < 2 || !strings.Contains(m.queries[0], "interview_record") || !strings.Contains(m.queries[0], "FOR UPDATE") || !strings.Contains(m.queries[1], "interview_state_sessions") || !strings.Contains(m.queries[1], "FOR UPDATE") {
		t.Fatal("lock SQL order differs")
	}
	t.Log("SQL order: owned interview_record FOR UPDATE -> owned state root FOR UPDATE -> children -> version CAS")
}

func TestNativeTransactionPanicRollsBack(t *testing.T) {
	r, m, k := setup(t)
	before := cloneTables(m.tables)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("native transaction swallowed panic")
			}
		}()
		_ = r.transaction(testContext, false, func(tx *gorm.DB) error {
			if err := tx.Table("interview_record").Where("id = ?", k.ReportID).Update("user_id", uint64(99)).Error; err != nil {
				t.Fatal(err)
			}
			panic("test panic")
		})
	}()
	if !reflect.DeepEqual(before, m.tables) || m.rollbacks != 1 {
		t.Fatal("panic did not roll back")
	}
}

func TestOrderedMultiEventBatchIdentity(t *testing.T) {
	r, _, k := setup(t)
	initial(t, r, k)
	l := current(t, r, k)
	c := EventsCommand{Events: []EventPayload{
		{ID: "batch-plan", TopicID: "Topic-B", Kind: interviewstate.QuestionPlanned, QuestionIndex: 2, Strategy: strategy.NewTopic, Reason: "planning only"},
		{ID: "batch-generation-failed", TopicID: "Topic-B", Kind: interviewstate.GenerationFailed, QuestionIndex: 2, Strategy: strategy.NewTopic, Reason: "no question actually published"},
	}}
	m := CommandMeta{ID: "ordered-batch", ExpectedVersion: l.Snapshot.Version}
	v, e := r.CommitEvents(testContext, k, m, c)
	receipt := requireOK(t, v, e)
	v, e = r.CommitEvents(testContext, k, m, c)
	mustEqual(t, requireOK(t, v, e), receipt)
	after := current(t, r, k)
	if after.State.Published != 1 || receipt.FirstEventSeq == nil || receipt.LastEventSeq == nil || *receipt.LastEventSeq-*receipt.FirstEventSeq != 1 {
		t.Fatal("batch changed budget or lost contiguous order")
	}
	first, last := after.Events[*receipt.FirstEventSeq-1], after.Events[*receipt.LastEventSeq-1]
	if first.EventID != c.Events[0].ID || last.EventID != c.Events[1].ID || first.AppliedVersion != last.AppliedVersion {
		t.Fatal("batch order/version changed")
	}
	c.Events[0], c.Events[1] = c.Events[1], c.Events[0]
	if _, e = r.CommitEvents(testContext, k, m, c); !errors.Is(e, ErrIdempotencyConflict) {
		t.Fatal("same batch identity with reordered payload accepted", e)
	}
}
