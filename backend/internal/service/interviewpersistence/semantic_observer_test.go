package interviewpersistence

import (
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	a "ai-eino-interview-agent/chatApp/agent_service/fact/association"
	"ai-eino-interview-agent/chatApp/agent_service/feedback"
	"ai-eino-interview-agent/chatApp/agent_service/strategy"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"testing"
	"time"
)

// Contract fixtures exercise adaptation of existing lifecycle data. Independent
// mathematical truth is tested separately through the real repository chain.
func semanticEnvelope(t *testing.T, k repo.OwnerKey, a repo.AssessmentPayload, answer string) fact.VerificationEnvelope {
	t.Helper()
	hash, _ := fv.AnswerHash(answer)
	ref := fv.InputRef{Owner: fv.OwnerScope{UserID: k.UserID, ReportID: k.ReportID, SessionID: k.SessionID}, AttemptID: a.AttemptID, QuestionIndex: a.Input.Current.QuestionIndex, DialogueID: a.Input.Current.DialogueID, AnswerHash: hash}
	extraction := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: "semantic-fixture/v1", Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "contract fixture"}, Entries: []fv.ExtractionEntry{}}
	e := fact.VerificationEnvelope{SchemaVersion: fv.FusionV1, InputRef: ref, ExtractionVersion: extraction.ExtractionVersion, ExtractionStatus: "succeeded", Coverage: extraction.Coverage, Claims: []fv.ClaimVerification{}, Plan: fv.RoutePlan{InputRef: ref, ExtractionCoverage: extraction.Coverage, Claims: []fv.ClaimRoutePlan{}}}
	for i, f := range a.Fact.Value.Claims {
		span, err := fv.LocateQuote(answer, f.Quote, 1)
		if err != nil {
			t.Fatal(err)
		}
		c := fv.AtomicClaim{Ordinal: i, InputRef: ref, QuoteSpans: []fv.QuoteSpan{span}, LegacyQuote: f.Quote, ClaimText: f.Claim, ClaimType: f.ClaimType, Negation: fv.Affirmed, Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}}, VersionContext: fv.VersionContext{Status: fv.NotExpressed}, SpeechAct: fv.Assertion, PublicCheckability: fv.PublicTechnical, Criticality: fv.Core, ExtractionVersion: extraction.ExtractionVersion}
		c.ClaimID, err = fv.GenerateClaimID(answer, c)
		if err != nil {
			t.Fatal(err)
		}
		pre := fv.PreliminaryLLM{Verdict: fv.PreliminaryUnknown, Severity: fv.SeverityNone, Reason: "fixture"}
		extraction.Entries = append(extraction.Entries, fv.ExtractionEntry{Claim: c, Preliminary: pre})
		e.Claims = append(e.Claims, fv.ClaimVerification{AtomicClaim: c, PreliminaryLLM: pre, FinalVerdict: f.Verdict, FinalizationStatus: fv.Finalized, Severity: f.Severity, Reason: f.Reason, Correction: f.Correction, DecisionBasis: "rag_refuted"})
		e.Plan.Claims = append(e.Plan.Claims, fv.ClaimRoutePlan{ClaimID: c.ClaimID, Ordinal: i})
	}
	if len(e.Claims) == 0 {
		extraction.Coverage.Status = fv.NoCheckableClaims
		e.Coverage = extraction.Coverage
		e.Plan.ExtractionCoverage = extraction.Coverage
	}
	var err error
	e.ExtractionContentHash, err = fv.ContentHash(answer, extraction)
	if err != nil {
		t.Fatal(err)
	}
	e.Plan.ExtractionContentHash = e.ExtractionContentHash
	if err = e.Validate(answer); err != nil {
		t.Fatal(err)
	}
	return e
}

type semanticModel struct {
	model.ToolCallingChatModel
	relation string
	calls    int
	bad      bool
}

func (m *semanticModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	var data struct {
		Pairs []struct {
			ClaimID      string `json:"claim_id"`
			ErrorID      string `json:"error_id"`
			OldQuote     string `json:"old_quote"`
			CurrentQuote string `json:"current_quote"`
		} `json:"pairs"`
	}
	if err := json.Unmarshal([]byte(in[1].Content), &data); err != nil {
		return nil, err
	}
	d := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
	for _, p := range data.Pairs {
		row := verifier.AssociationRow{ClaimID: p.ClaimID, ErrorID: p.ErrorID, Relation: m.relation, OldQuote: p.OldQuote, CurrentQuote: p.CurrentQuote, Covered: []string{p.OldQuote}, Missing: []string{}, Reason: "explicit semantic fixture"}
		if m.relation == "partly_corrected" {
			row.Covered = []string{p.OldQuote[:1]}
			row.Missing = []string{p.OldQuote[1:]}
		}
		if m.bad {
			row.ErrorID = "unknown-error"
		}
		d.Results = append(d.Results, row)
	}
	b, _ := json.Marshal(d)
	return schema.AssistantMessage(string(b), nil), nil
}

func TestSemanticNonTargetDiscoverySelection(t *testing.T) {
	for _, mode := range []string{"repeat", "spontaneous_correction", "independent", "uncertain", "association_failed"} {
		t.Run(mode, func(t *testing.T) {
			_, m, _, k := fixture(t, 3, 2, "incorrect", nil)
			l := m.loaded
			input, refs, err := inputFor(l, request(k, 1))
			if err != nil {
				t.Fatal(err)
			}
			output, err := workflowOutput(context.Background(), input, func() strategy.Budget { b, _ := l.State.Budget(); return b }(), "incorrect")
			if err != nil {
				t.Fatal(err)
			}
			payload, _, err := adapt(context.Background(), input, refs, "semantic-attempt", l.Snapshot.Version, func() strategy.Budget { b, _ := l.State.Budget(); return b }(), output, nil)
			if err != nil {
				t.Fatal(err)
			}
			idx := 0
			obs := Observations{Corrections: []Observation{}, NewFactIndices: []int{}}
			switch mode {
			case "independent":
				obs.Discovery = &DiscoverySelection{Allowed: []int{0}}
			case "repeat":
				obs.Discovery = &DiscoverySelection{Repeated: []int{0}}
			default:
				obs.Discovery = &DiscoverySelection{Deferred: []int{0}}
			}
			cmd, _, _, err := eventsFor(request(k, 1), l, payload, obs, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			discovers := 0
			for _, event := range cmd.Events {
				if event.Kind == st.Discover {
					discovers++
				}
			}
			if mode == "independent" && discovers != 1 || mode != "independent" && discovers != 0 {
				t.Fatal(mode, cmd.Events, idx)
			}
			// The old default no-target behavior still discovers the current incorrect fact.
			legacy, _, _, err := eventsFor(request(k, 1), l, payload, Observations{}, nil, nil)
			if err != nil || len(legacy.Events) != 1 || legacy.Events[0].Kind != st.Discover {
				t.Fatal(legacy, err)
			}
		})
	}
}

func TestSemanticTargetEventMapping(t *testing.T) {
	for _, tc := range []struct {
		relation, mode string
		kind           st.Kind
		want           st.Status
	}{
		{"corrected", "correct", st.Corrected, st.Resolved}, {"partly_corrected", "incorrect", st.PartlyCorrected, st.Partial}, {"same_error", "incorrect", st.StillIncorrect, st.Unresolved}, {"unconfirmed", "unknown", st.Unconfirmed, st.Challenged},
	} {
		t.Run(tc.relation, func(t *testing.T) {
			s, m, w, k := followup(t, tc.mode, 2, nil)
			_ = s
			_ = w
			l := m.loaded
			in, refs, err := inputFor(l, request(k, 2))
			if err != nil {
				t.Fatal(err)
			}
			budget, _ := l.State.Budget()
			output, err := workflowOutput(context.Background(), in, budget, tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			payload, _, err := adapt(context.Background(), in, refs, "semantic-current", l.Snapshot.Version, budget, output, nil)
			if err != nil {
				t.Fatal(err)
			}
			current := semanticEnvelope(t, k, payload, in.Answer)
			// Recover a historical detail fixture equal to the immutable canonical fact.
			originalRun := l.Sources.Runs[0]
			historical := semanticEnvelope(t, k, repo.AssessmentPayload{AttemptID: originalRun.AttemptID, Input: originalRun.Input, Fact: originalRun.Fact}, l.Sources.Dialogues[0].Answer)
			// Avoid exact identity for model partial/complete path; real math deterministic
			// correction is exercised by TestSemanticRealRepositoryLifecycle.
			if tc.relation != "same_error" && tc.relation != "unconfirmed" {
				current.Claims[0].AtomicClaim.ClaimText = "claim current semantic variant"
				ex := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: current.InputRef, ExtractionVersion: current.ExtractionVersion, Coverage: current.Coverage, Entries: []fv.ExtractionEntry{{Claim: current.Claims[0].AtomicClaim, Preliminary: current.Claims[0].PreliminaryLLM}}}
				ex.Entries[0].Claim.ClaimID, _ = fv.GenerateClaimID(in.Answer, ex.Entries[0].Claim)
				current.Claims[0].AtomicClaim = ex.Entries[0].Claim
				current.Plan.Claims[0].ClaimID = ex.Entries[0].Claim.ClaimID
				current.ExtractionContentHash, _ = fv.ContentHash(in.Answer, ex)
				current.Plan.ExtractionContentHash = current.ExtractionContentHash
				payload.Fact.Value.Claims[0].Claim = ex.Entries[0].Claim.ClaimText
			}
			model := &semanticModel{relation: tc.relation}
			o := SemanticObserver{Resolver: SourceResolver{Repository: m, Details: func(context.Context, p.FactSource) (*fact.VerificationEnvelope, error) { return &historical, nil }}, Matcher: a.Matcher{Model: model}, Version: l.Snapshot.Version, Remaining: time.Second}
			command, _, result, err := o.BuildEvents(context.Background(), request(k, 2), payload, current, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(command.Events) != 1 || command.Events[0].Kind != tc.kind || result.Plan.Proposals[0].Relation != a.Relation(tc.relation) {
				t.Fatalf("%+v %+v", command.Events, result.Plan)
			}
			next := l.State
			for _, event := range command.Events {
				e := st.Event{ID: event.ID, SessionID: k.SessionID, TopicID: event.TopicID, Kind: event.Kind, QuestionIndex: event.QuestionIndex, TargetErrorID: event.TargetErrorID, Fact: event.Fact, Answer: in.Answer, Reason: event.Reason}
				next, err = st.Apply(next, e)
				if err != nil {
					t.Fatal(err)
				}
			}
			id := l.State.Questions[2].TargetErrorID
			if next.Errors[id].Status != tc.want || next.Errors[id].FollowUps != l.State.Errors[id].FollowUps {
				t.Fatal(next.Errors[id])
			}
			t.Logf("SEMANTIC_EVENT relation=%s kind=%s state=%s Generate=%d", tc.relation, tc.kind, tc.want, model.calls)
		})
	}
}

func TestSemanticFailureDiagnosticsAndPartialEnvelope(t *testing.T) {
	for _, mode := range []string{"association_failed", "partial_verification", "wrong_source"} {
		t.Run(mode, func(t *testing.T) {
			_, m, _, k := followup(t, "incorrect", 2, nil)
			l := m.loaded
			in, refs, err := inputFor(l, request(k, 2))
			if err != nil {
				t.Fatal(err)
			}
			budget, _ := l.State.Budget()
			output, err := workflowOutput(context.Background(), in, budget, "incorrect")
			if err != nil {
				t.Fatal(err)
			}
			payload, _, err := adapt(context.Background(), in, refs, "semantic-failure", l.Snapshot.Version, budget, output, nil)
			if err != nil {
				t.Fatal(err)
			}
			originalRun := l.Sources.Runs[0]
			historical := semanticEnvelope(t, k, repo.AssessmentPayload{AttemptID: originalRun.AttemptID, Input: originalRun.Input, Fact: originalRun.Fact}, l.Sources.Dialogues[0].Answer)
			payload.Fact.Value.Claims[0].Claim = "current semantic variant"
			if mode == "partial_verification" {
				payload.Fact.Value.Claims = append(payload.Fact.Value.Claims, payload.Fact.Value.Claims[0])
			}
			current := semanticEnvelope(t, k, payload, in.Answer)
			model := &semanticModel{relation: "same_error", bad: true}
			if mode == "partial_verification" {
				current.Claims[1].FinalVerdict = "unknown"
				current.Claims[1].Severity = "none"
				current.Claims[1].Correction = ""
				current.Claims[1].FinalizationStatus = fv.FinalizationFailed
				current.Claims[1].OperationalErrors = []string{"retrieval_failed"}
				payload.Fact = p.RoleDTO[ie.FactAssessment]{Status: feedback.Failed, Error: p.CaptureError(fmt.Errorf("retrieval failure"), p.StageWorkflow)}
				payload.Status = p.PartialSuccess
			}
			if mode == "wrong_source" {
				m.loaded.Snapshot.ErrorSources[0].Source.FactIndex = 99
			}
			adapter := SemanticObserver{Resolver: SourceResolver{Repository: m, Details: func(context.Context, p.FactSource) (*fact.VerificationEnvelope, error) { return &historical, nil }}, Matcher: a.Matcher{Model: model}, Version: l.Snapshot.Version, Remaining: time.Second}
			command, _, result, err := adapter.BuildEvents(context.Background(), request(k, 2), payload, current, nil)
			if mode == "wrong_source" {
				if err == nil {
					t.Fatal("corrupt source accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "association_failed" {
				if result.AssociationError == nil || len(command.Events) != 1 || command.Events[0].UnconfirmedReason != repo.AssociationFailed || command.Events[0].Kind != st.Unconfirmed || current.Claims[0].FinalVerdict != "incorrect" {
					t.Fatal(command.Events, result)
				}
			} else {
				if len(result.Plan.Proposals) != 2 || current.Claims[0].FinalVerdict != "incorrect" || len(command.Events) != 1 || command.Events[0].Kind != st.VerificationFailed {
					t.Fatal(command.Events, result.Plan)
				}
				if legacy, err := fact.ProjectLegacy(current, in.Answer); err == nil || legacy != nil {
					t.Fatal("partial failure hidden")
				}
			}
		})
	}
}
