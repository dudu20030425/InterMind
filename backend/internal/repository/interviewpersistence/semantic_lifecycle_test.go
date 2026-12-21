package interviewpersistence_test

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/interviewworkflow"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"reflect"
	"strings"
	"testing"
	"time"
)

type semanticWorkflow struct {
	t         *testing.T
	x         *combined
	envelopes map[string]fact.VerificationEnvelope
	version   uint64
}

func (w *semanticWorkflow) Run(ctx context.Context, in ie.AssessmentInput, b strategy.Budget) (interviewworkflow.Result, error) {
	l := w.x.load(w.t)
	w.version = l.Snapshot.Version
	var dialogue p.DialogueSource
	for _, d := range l.Sources.Dialogues {
		if d.QuestionIndex == in.QuestionIndex {
			dialogue = d
		}
	}
	hash, _ := fv.AnswerHash(in.Answer)
	attempt := fmt.Sprintf("attempt-%d", in.QuestionIndex)
	e := verifiedFixture(w.t, in, fv.InputRef{Owner: fv.OwnerScope{UserID: w.x.k.UserID, ReportID: w.x.k.ReportID, SessionID: w.x.k.SessionID}, AttemptID: attempt, QuestionIndex: in.QuestionIndex, DialogueID: dialogue.ID, AnswerHash: hash})
	w.envelopes[attempt] = e
	f, err := fact.ProjectLegacy(e, in.Answer)
	if err != nil {
		return interviewworkflow.Result{}, err
	}
	q := ie.QualityAssessment{Completeness: ie.QualitySufficient, Depth: ie.QualitySufficient, Reasoning: ie.QualitySufficient, Engineering: ie.QualitySufficient, Innovation: ie.QualityNotApplicable, Strengths: []string{}, Deficiencies: []string{}, FollowUpTopics: []string{}}
	assessment := feedback.ParallelAssessment{QuestionIndex: in.QuestionIndex, Quality: feedback.RoleResult[ie.QualityAssessment]{Status: feedback.Succeeded, Value: &q}, Fact: feedback.RoleResult[ie.FactAssessment]{Status: feedback.Succeeded, Value: f}}
	d, err := strategy.Route(ctx, strategy.Request{Input: in, Assessment: assessment, Budget: b})
	out := interviewworkflow.Result{Assessment: assessment, Decision: d, Err: err}
	if err == nil && d.Status == strategy.Generate {
		resolver := (&semanticObserver{w: w}).resolver()
		_, history, loadErr := resolver.Load(ctx, w.x.k, w.version)
		if loadErr != nil {
			w.t.Fatal(loadErr)
		}
		plan, matchErr := (a.Matcher{}).Match(ctx, a.Current{Envelope: e, Answer: in.Answer, TopicID: l.State.CurrentTopic}, history, time.Second)
		if matchErr != nil {
			w.t.Fatal(matchErr)
		}
		focus, focusErr := a.BuildContext(a.Current{Envelope: e, Answer: in.Answer, TopicID: l.State.CurrentTopic}, plan, d)
		if focusErr != nil {
			w.t.Fatal(focusErr)
		}
		m := &semanticQuestionModel{text: fmt.Sprintf("question-%d", in.QuestionIndex+1)}
		interviewer, constructErr := interviewworkflow.NewPythonInterviewer(ctx, m)
		if constructErr != nil {
			w.t.Fatal(constructErr)
		}
		question, generateErr := interviewer.GenerateVerified(ctx, strategy.Request{Input: in, Assessment: assessment, Budget: b}, d, focus)
		if generateErr != nil {
			w.t.Fatal(generateErr)
		}
		if m.calls != 1 || strings.Contains(m.input, `"correction"`) {
			w.t.Fatal("question context/call mismatch")
		}
		if d.Strategy == strategy.Corrective && !strings.Contains(m.input, `"decision_basis":"rule_refuted"`) {
			w.t.Fatal("missing verified math context")
		}
		out.Question = &question
	}
	return out, err
}

type semanticObserver struct {
	w    *semanticWorkflow
	last svc.SemanticResult
}

func (o *semanticObserver) resolver() svc.SourceResolver {
	return svc.SourceResolver{Repository: o.w.x.r, Details: func(ctx context.Context, src p.FactSource) (*fact.VerificationEnvelope, error) {
		l, err := o.w.x.r.LoadOwned(ctx, o.w.x.k)
		if err != nil {
			return nil, err
		}
		for _, run := range l.Sources.Runs {
			if run.RunID == src.RunID {
				e, ok := o.w.envelopes[run.AttemptID]
				if ok {
					return &e, nil
				}
			}
		}
		return nil, nil
	}}
}
func (o *semanticObserver) Observe(ctx context.Context, in svc.ObservationInput) (svc.Observations, error) {
	adapter := svc.SemanticObserver{Resolver: o.resolver(), Matcher: a.Matcher{}, Version: o.w.version, Remaining: time.Second}
	result, err := adapter.Build(ctx, in, o.w.envelopes[in.Assessment.AttemptID])
	o.last = result
	return result.Observations, err
}

func TestSemanticRealRepositoryLifecycle(t *testing.T) {
	for _, mode := range []string{"corrected", "still_incorrect"} {
		t.Run(mode, func(t *testing.T) {
			x := newCombined(t, 4, 2)
			w := &semanticWorkflow{t: t, x: x, envelopes: map[string]fact.VerificationEnvelope{}}
			observer := &semanticObserver{w: w}
			var err error
			x.s, err = svc.New(x.r, w, observer)
			if err != nil {
				t.Fatal(err)
			}
			x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
			first := x.assess(t, 1)
			id := st.ErrorID(x.k.SessionID, 1, 0)
			origin := x.load(t).Snapshot.ErrorSources[0]
			record := x.load(t).State.Errors[id]
			if record.Status != st.Detected || record.FollowUps != 0 || first.Decision.Decision.Strategy != strategy.Corrective {
				t.Fatal(record, first.Decision)
			}
			x.publish(t, 2)
			if x.load(t).State.Errors[id].FollowUps != 1 {
				t.Fatal("publish budget not consumed")
			}
			answer := "标准Attention的分母为sqrt(d_k)。"
			want := st.Resolved
			if mode == "still_incorrect" {
				answer = "标准缩放点积注意力的分母为d_k。"
				want = st.Unresolved
			}
			x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, answer)
			before := x.load(t)
			second := x.assess(t, 2)
			after := x.load(t)
			current := after.State.Errors[id]
			if len(after.State.Errors) != 1 || current.Status != want || current.FollowUps != 1 || current.FirstFactIndex != 0 || current.FirstQuestion != 1 || !reflect.DeepEqual(current.Original, record.Original) || after.Snapshot.ErrorSources[0] != origin {
				t.Fatalf("identity/source/state/budget: %+v", current)
			}
			if observer.last.Plan.GenerateCalls != 0 || observer.last.Plan.Proposals[0].ErrorID != id {
				t.Fatal(observer.last.Plan)
			}
			reopened := repo.ReopenOfflineRepository(t, x.r)
			restored, err := reopened.LoadOwned(context.Background(), x.k)
			if err != nil || !reflect.DeepEqual(restored.State, after.State) {
				t.Fatal("restore mismatch", err)
			}
			if before.State.Topics["Topic-A"].FollowUpsUsed != after.State.Topics["Topic-A"].FollowUpsUsed {
				t.Fatal("evaluation consumed budget")
			}
			t.Logf("REAL_MATH_LIFECYCLE id=%s original_run=%d fact_index=%d relation=%s state=%s followups=%d Generate=%d strategy=%s", id, origin.Source.RunID, origin.Source.FactIndex, observer.last.Plan.Proposals[0].Relation, current.Status, current.FollowUps, observer.last.Plan.GenerateCalls, second.Decision.Decision.Strategy)
			// SourceResolver checks exact owned version; missing details stay legacy.
			resolver := observer.resolver()
			if _, _, err = resolver.Load(context.Background(), x.k, after.Snapshot.Version-1); err == nil {
				t.Fatal("stale history accepted")
			}
			foreign := x.k
			foreign.UserID++
			if _, _, err = resolver.Load(context.Background(), foreign, after.Snapshot.Version); err == nil {
				t.Fatal("foreign owner accepted")
			}
			_, legacy, err := (svc.SourceResolver{Repository: x.r}).Load(context.Background(), x.k, after.Snapshot.Version)
			if err != nil || legacy.Errors[0].EvidenceStatus != "legacy_unavailable" {
				t.Fatal(legacy, err)
			}
			if mode == "corrected" {
				saved := after.State.Errors[id]
				x.publish(t, 3)
				x.store.SaveAnswer(x.k, 3, second.Draft.QuestionText, "标准Attention的分母为d_k。")
				third := x.assess(t, 3)
				recurring := x.load(t)
				newID := st.ErrorID(x.k.SessionID, 3, 0)
				if len(recurring.State.Errors) != 2 || !reflect.DeepEqual(recurring.State.Errors[id], saved) || recurring.State.Errors[newID].Status != st.Detected || observer.last.Plan.Proposals[0].Relation != a.Recurrence {
					t.Fatal("recurrence rewrote history", observer.last.Plan, recurring.State.Errors)
				}
				t.Logf("REAL_RECURRENCE original=%s status=resolved new=%s question=3 FactIndex=0", id, newID)

				secondOrigin := p.ErrorSource{}
				for _, source := range recurring.Snapshot.ErrorSources {
					if source.ErrorID == newID {
						secondOrigin = source
					}
				}
				secondOriginal := recurring.State.Errors[newID].Original
				t.Logf("R1_Q3 E1=%s E2=%s E1_source=%+v E2_source=%+v budget=%+v", recurring.State.Errors[id].Status, recurring.State.Errors[newID].Status, origin, secondOrigin, recurring.State.Topics[recurring.State.CurrentTopic])
				x.publish(t, 4)
				published := x.load(t)
				target := published.State.Questions[4].TargetErrorID
				if target != newID || published.State.Errors[newID].Status != st.Challenged || published.State.Errors[newID].FollowUps != 1 || published.State.Topics[published.State.CurrentTopic].FollowUpsUsed != 1 {
					t.Fatal("Q4 publication/target/budget", published.State)
				}
				t.Logf("R1_Q4_PUBLISHED target=%s E1=%s E2=%s followups=%d", target, published.State.Errors[id].Status, published.State.Errors[newID].Status, published.State.Errors[newID].FollowUps)
				x.store.SaveAnswer(x.k, 4, third.Draft.QuestionText, "标准Attention的分母为sqrt(d_k)。")
				x.assess(t, 4)
				final := x.load(t)
				currentEnvelope := w.envelopes["attempt-4"]
				t.Logf("R1_Q4_RESULT verdict=%s Plan=%+v E1=%s E2=%s errors=%d budget=%+v", currentEnvelope.Claims[0].FinalVerdict, observer.last.Plan, final.State.Errors[id].Status, final.State.Errors[newID].Status, len(final.State.Errors), final.State.Topics[final.State.CurrentTopic])
				q4Events := []p.EventDTO{}
				for _, event := range final.Events {
					if event.QuestionIndex == 4 && event.Kind != st.QuestionPublished {
						q4Events = append(q4Events, event)
					}
				}
				t.Logf("R1_Q4_EVENTS %+v", q4Events)
				if currentEnvelope.Claims[0].FinalVerdict != ie.VerdictCorrect || observer.last.Plan.Proposals[0].Relation != a.Corrected || observer.last.Plan.Proposals[0].ErrorID != newID || observer.last.Plan.GenerateCalls != 0 || final.State.Errors[newID].Status != st.Resolved {
					t.Fatal("recurring error was not corrected on its published target")
				}
				if len(final.State.Errors) != 2 || !reflect.DeepEqual(final.State.Errors[id], saved) || !reflect.DeepEqual(final.State.Errors[newID].Original, secondOriginal) || final.State.Errors[newID].FirstQuestion != 3 || final.State.Errors[newID].FirstFactIndex != 0 || final.State.Errors[newID].FollowUps != 1 || final.State.Topics[final.State.CurrentTopic].FollowUpsUsed != 1 {
					t.Fatal("Q4 changed immutable history/source or spent extra budget")
				}
				for _, source := range final.Snapshot.ErrorSources {
					if source.ErrorID == newID && source != secondOrigin {
						t.Fatal("E2 source changed")
					}
				}
				if len(q4Events) != 1 || q4Events[0].Kind != st.Corrected || q4Events[0].TargetErrorID != newID {
					t.Fatal("Q4 corrected event did not target E2", q4Events)
				}
				reopened := repo.ReopenOfflineRepository(t, x.r)
				restored, err := reopened.LoadOwned(context.Background(), x.k)
				if err != nil || !reflect.DeepEqual(restored.State, final.State) || !reflect.DeepEqual(restored.Snapshot.ErrorSources, final.Snapshot.ErrorSources) {
					t.Fatal("Q4 restore mismatch", err)
				}
				after = final
			}
			// Repeated owned reads preserve the already committed event history.

			rowCount := len(after.Events)
			again, err := x.r.LoadOwned(context.Background(), x.k)
			if err != nil || len(again.Events) != rowCount {
				t.Fatal("read changed events")
			}
		})
	}
}
func verifiedFixture(t *testing.T, in ie.AssessmentInput, ref fv.InputRef) fact.VerificationEnvelope {
	t.Helper()
	ctx := context.Background()
	draft := fact.DraftAssessment{CoverageStatus: "declared_complete", CoverageReason: "test source", Claims: []fact.DraftClaim{{Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}}, Claim: in.Answer, ClaimType: "formula", Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{}, VersionStatus: "not_expressed", SpeechAct: "assertion", PublicCheckability: "public_technical", ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none", Reason: "pending verification"}}}
	extraction, err := fact.ConvertAtomicDraft(in, ref, draft)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := fv.ContentHash(in.Answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	req := fv.VerificationRouteRequest{SchemaVersion: fv.RoutingSchemaV1, Extraction: extraction, ExtractionContentHash: hash, Context: fv.RoutingContext{Policy: fv.DefaultRoutingPolicy(), Topic: fv.TrustedTopicContext{SnapshotID: "fixture-topic-v1", SourceRef: "fixture-question", Topic: fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}, Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}}, Rules: fv.RuleCatalogView{SnapshotID: "fixture-empty", Checks: []fv.RuleApplicability{}}, Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeNotChecked}, Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000}, Conflicts: []fv.TrustedConflict{}}}
	registry := rules.NewRegistry()
	binding, err := rules.BindAttention(in.Answer, req, extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	check, err := registry.CheckApplicability(ctx, in.Answer, req, binding)
	if err != nil {
		t.Fatal(err)
	}
	req.Context.Rules, err = registry.Catalog(in.Answer, req, []rules.ApplicabilityResult{check})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := fact.NewVerificationBudgetLedger(ctx, in.Answer, req)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := ledger.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ledger.Reserve(ctx, "fixture-request", proposal)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := fact.NewRuleExecutor(registry, ledger, []rules.ApplicabilityResult{check})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range receipt.Tasks {
		if task.Kind != fact.VerificationRuleTask {
			t.Fatal("unexpected non-rule task")
		}
		if _, err = executor.Execute(ctx, "fixture-request", task.ID); err != nil {
			t.Fatal(err)
		}
	}
	result, err := fact.Finalize(ledger, "fixture-request", executor, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSemanticRealNonTargetRepeatAndCorrection(t *testing.T) {
	for _, mode := range []string{"repeat", "spontaneous_correction"} {
		t.Run(mode, func(t *testing.T) {
			x := newCombined(t, 3, 0)
			w := &semanticWorkflow{t: t, x: x, envelopes: map[string]fact.VerificationEnvelope{}}
			observer := &semanticObserver{w: w}
			var err error
			x.s, err = svc.New(x.r, w, observer)
			if err != nil {
				t.Fatal(err)
			}
			x.store.SetValue("interview_dialogues", 0, "answer", "标准Attention的分母为d_k。")
			first := x.assess(t, 1)
			id := st.ErrorID(x.k.SessionID, 1, 0)
			before := x.load(t).State.Errors[id]
			if first.Decision.Decision.Strategy != strategy.NewTopic {
				t.Fatal(first.Decision)
			}
			x.publish(t, 2)
			if x.load(t).State.Questions[2].TargetErrorID != "" {
				t.Fatal("non-target fixture published target")
			}
			answer := "标准Attention的分母为d_k。"
			want := a.Same
			if mode == "spontaneous_correction" {
				answer = "标准Attention的分母为sqrt(d_k)。"
				want = a.Corrected
			}
			x.store.SaveAnswer(x.k, 2, first.Draft.QuestionText, answer)
			x.assess(t, 2)
			after := x.load(t)
			if observer.last.Plan.Proposals[0].Relation != want || observer.last.Plan.GenerateCalls != 0 || len(after.State.Errors) != 1 || after.State.Errors[id].Status != before.Status || after.State.Errors[id].FollowUps != 0 {
				t.Fatal(observer.last.Plan, after.State.Errors)
			}
			t.Logf("REAL_NON_TARGET relation=%s ErrorID=%s errors=1 original_status=%s followups=0", want, id, after.State.Errors[id].Status)
		})
	}
}

type semanticQuestionModel struct {
	model.ToolCallingChatModel
	text, input string
	calls       int
}

func (m *semanticQuestionModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	m.input = in[1].Content
	b, _ := json.Marshal(map[string]string{"question_text": m.text})
	return schema.AssistantMessage(string(b), nil), nil
}
