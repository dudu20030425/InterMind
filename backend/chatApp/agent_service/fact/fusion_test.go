package fact

import (
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"reflect"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func TestFusionDecisions(t *testing.T) {
	cases := []struct {
		name, rule, rag string
		coverage        fv.RuleCoverage
		want            ie.Verdict
		status          fv.FinalizationStatus
	}{
		{"full_support", "supports", "", fv.CoverageFull, ie.VerdictCorrect, fv.Finalized},
		{"full_refute", "refutes", "", fv.CoverageFull, ie.VerdictIncorrect, fv.Finalized},
		{"rag_support", "", "supports", fv.CoverageNone, ie.VerdictCorrect, fv.Finalized},
		{"rag_refute", "", "refutes", fv.CoverageNone, ie.VerdictIncorrect, fv.Finalized},
		{"full_insufficient", "supports", "insufficient", fv.CoverageFull, ie.VerdictCorrect, fv.Finalized},
		{"refute_insufficient", "refutes", "insufficient", fv.CoverageFull, ie.VerdictIncorrect, fv.Finalized},
		{"conflict", "supports", "refutes", fv.CoverageFull, ie.VerdictUnknown, fv.Finalized},
		{"reverse_conflict", "refutes", "supports", fv.CoverageFull, ie.VerdictUnknown, fv.Finalized},
		{"partial", "supports", "insufficient", fv.CoveragePartial, ie.VerdictUnknown, fv.Finalized},
		{"partial_rag_support", "supports", "supports", fv.CoveragePartial, ie.VerdictCorrect, fv.Finalized},
		{"partial_rag_refute", "supports", "refutes", fv.CoveragePartial, ie.VerdictIncorrect, fv.Finalized},
		{"unknown_partial_refute", "refutes", "insufficient", fv.CoveragePartial, ie.VerdictUnknown, fv.Finalized},
		{"insufficient", "", "insufficient", fv.CoverageNone, ie.VerdictUnknown, fv.Finalized},
		{"evidence_conflict", "supports", "conflict", fv.CoverageFull, ie.VerdictUnknown, fv.Finalized},
		{"required_failed", "supports", "failed", fv.CoverageFull, ie.VerdictUnknown, fv.FinalizationFailed},
		{"required_canceled", "refutes", "canceled", fv.CoverageFull, ie.VerdictUnknown, fv.FinalizationCanceled},
		{"pending", "supports", "not_run", fv.CoverageFull, ie.VerdictUnknown, fv.Pending},
		{"llm_only", "", "", fv.CoverageNone, ie.VerdictUnknown, fv.Finalized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := fv.ExtractionEntry{Claim: fv.AtomicClaim{ClaimType: ie.ClaimTypeFormula}, Preliminary: fv.PreliminaryLLM{Verdict: fv.ProvisionalIncorrect, Correction: "untrusted"}}
			route := fv.ClaimRoutePlan{Disposition: fv.RoutePlanned, Reason: fv.ReasonExternalEvidence, Risk: fv.RiskAssessment{EffectiveCriticality: fv.Core}}
			methods := []fv.MethodResult{}
			for _, x := range []struct {
				method   fv.VerificationMethod
				rel      string
				coverage fv.RuleCoverage
			}{{fv.MethodRule, tc.rule, tc.coverage}, {fv.MethodRAG, tc.rag, fv.CoverageFull}} {
				if x.rel == "" {
					continue
				}
				m := fv.MethodResult{Method: x.method, Relation: x.rel, Coverage: x.coverage, Applicability: fv.RuleApplicable, ExecutionStatus: "succeeded", Reason: "verified", ExpectedForm: "trusted correction"}
				if x.rel == "failed" || x.rel == "canceled" || x.rel == "not_run" {
					m.ExecutionStatus = x.rel
					m.Relation = "none"
				}
				methods = append(methods, m)
			}
			got := decideFusion(entry, route, methods, nil, fv.TrustedTopicContext{})
			if got.FinalVerdict != tc.want || got.FinalizationStatus != tc.status {
				t.Fatalf("%+v", got)
			}
			if got.FinalVerdict == ie.VerdictUnknown && (got.Severity != ie.SeverityNone || got.Correction != "") {
				t.Fatal(got)
			}
		})
	}
	for _, disposition := range []fv.RouteDisposition{fv.RouteDeferred, fv.RouteBlocked, fv.RouteExcluded} {
		c := decideFusion(fv.ExtractionEntry{}, fv.ClaimRoutePlan{Disposition: disposition}, nil, nil, fv.TrustedTopicContext{})
		if c.FinalVerdict != ie.VerdictUnknown || c.FinalizationStatus == fv.Finalized {
			t.Fatal(c)
		}
	}
}

func TestFusionRealRules(t *testing.T) {
	cases := []struct {
		name, answer, id, precision string
		want                        ie.Verdict
	}{
		{"formula_wrong", "标准Attention的分母为d_k。", "ATT-SDP", "", ie.VerdictIncorrect},
		{"formula_correct", "标准Attention的分母为sqrt(d_k)。", "ATT-SDP", "", ie.VerdictCorrect},
		{"approximate", "cosine(a=[1,0],b=[1,1])=0.7071。", "VEC-COS", "", ie.VerdictUnknown},
		{"round4", "cosine(a=[1,0],b=[1,1])=0.7071。", "VEC-COS", "round_decimal_places=4", ie.VerdictCorrect},
		{"strict", "cosine(a=[1,0],b=[1,1])=0.7071。", "VEC-COS", "absolute_tolerance=1e-9", ie.VerdictIncorrect},
		{"wrong_number", "cosine(a=[1,0],b=[1,1])=0.5。", "VEC-COS", "", ie.VerdictIncorrect},
		{"out_of_range", "cosine(a=[1,0],b=[1,1])=1.5。", "VEC-COS", "", ie.VerdictIncorrect},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newExecutorFixture(t, tc.answer, tc.id, 1, func(req *fv.VerificationRouteRequest) {
				if tc.precision != "" {
					ref := req.Extraction.InputRef
					req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{fmt.Sprintf("VEC-COS precision question=%d; dialogue=%d; %s", ref.QuestionIndex, ref.DialogueID, tc.precision)}}
				}
			})
			x, l := executorReady(t, f)
			p := verificationTestProposal(t, l)
			r := verificationTestReserve(t, l, "fusion-rule", p)
			for _, task := range r.Tasks {
				if task.Kind != VerificationRuleTask {
					t.Fatal("unexpected required RAG", p.Plan)
				}
				if _, err := x.Execute(context.Background(), "fusion-rule", task.ID); err != nil {
					t.Fatal(err)
				}
			}
			before, rev := l.Snapshot()
			e, err := Finalize(l, "fusion-rule", x, nil)
			if err != nil || e.Claims[0].FinalVerdict != tc.want {
				t.Fatalf("%+v %v", e.Claims, err)
			}
			if _, err = ProjectLegacy(e, tc.answer); err != nil {
				t.Fatal(err)
			}
			again, err := Finalize(l, "fusion-rule", x, nil)
			if err != nil || !reflect.DeepEqual(e.Claims, again.Claims) {
				t.Fatal("non deterministic")
			}
			replay, err := x.Execute(context.Background(), "fusion-rule", r.Tasks[0].ID)
			if err == nil || replay.State != VerificationSucceeded || replay.Result != nil {
				t.Fatal(replay, err)
			}
			again, err = Finalize(l, "fusion-rule", x, nil)
			if err != nil || !reflect.DeepEqual(e.Claims, again.Claims) {
				t.Fatal("nil replay overwrote publication")
			}
			e.Claims[0].AtomicClaim.QuoteSpans[0].Start = 999
			again, _ = Finalize(l, "fusion-rule", x, nil)
			if again.Claims[0].AtomicClaim.QuoteSpans[0].Start == 999 {
				t.Fatal("borrowed ledger source")
			}
			executorSameBudget(t, l, before, rev)
			t.Logf("REAL_RULE verdict=%s rule_calls=%d fusion_delta=0", tc.want, executorRuleCalls(before))
		})
	}
}

func TestFusionRuleRAGPartial(t *testing.T) {
	for _, tc := range []struct {
		answer, rel string
		want        ie.Verdict
	}{
		{"标准Attention的分母为sqrt(d_k)，且GPU吞吐量为100TFLOPS。", "insufficient", ie.VerdictUnknown},
		{"标准Attention的分母为d_k，且GPU吞吐量为100TFLOPS。", "insufficient", ie.VerdictIncorrect},
		{"标准Attention的分母为d_k，且GPU吞吐量为100TFLOPS。", "supports", ie.VerdictUnknown},
	} {
		t.Run(tc.answer+tc.rel, func(t *testing.T) {
			f := newExecutorFixture(t, tc.answer, "ATT-SDP", 1, nil)
			x, l := executorReady(t, f)
			h := newRAGHarness(t, false)
			m := &ragModel{relation: tc.rel}
			r := ragReadyLedger(t, h, m, 1, l)
			for _, task := range r.r.Tasks {
				if task.Kind == VerificationRuleTask {
					if _, err := x.Execute(context.Background(), "rag-request", task.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			r.selectAll(t)
			if _, err := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID); err != nil {
				t.Fatal(err)
			}
			before, rev := l.Snapshot()
			calls, emb, search := m.calls.Load(), h.embedding.queries.Load(), h.sdk.searches.Load()
			e, err := Finalize(l, "rag-request", x, r.x)
			if err != nil || e.Claims[0].FinalVerdict != tc.want {
				t.Fatalf("%+v %v", e.Claims, err)
			}
			if _, err = ProjectLegacy(e, tc.answer); err != nil {
				t.Fatal(err)
			}
			if _, err = Fuse(l, "rag-request", e.Claims[0].AtomicClaim.ClaimID, x, r.x); err != nil {
				t.Fatal(err)
			}
			executorSameBudget(t, l, before, rev)
			if calls != m.calls.Load() || emb != h.embedding.queries.Load() || search != h.sdk.searches.Load() {
				t.Fatal("extra execution")
			}
			t.Logf("FUSION_COST rule=%d select=%d evidence_batch=%d LLM=%d embedding=%d search=%d; delta all=0", executorRuleCalls(before), len(r.selects), len(r.batches), calls, emb, search)
		})
	}
}

func TestFusionRAGMembersAndBindings(t *testing.T) {
	for _, mode := range []string{"mixed", "failed", "cross", "generation", "task", "unpublished"} {
		t.Run(mode, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{}
			r := ragReady(t, h, m, 1, "Go 使用 goroutine。", "Redis 所有键永久存在。", "HTTP 缓存命中率99%。")
			h.sdk.mode[2] = "empty"
			if mode == "failed" {
				h.sdk.mode[2] = "error"
			}
			for _, task := range r.selects {
				_, err := r.x.ExecuteSelect(context.Background(), "rag-request", task.ID)
				if err != nil && mode != "failed" {
					t.Fatal(err)
				}
			}
			// Change the existing external mock per member; production RAG/Ledger remain real.
			// First member supports, second refutes, third is server-side insufficient/failed.
			m.relation = "refutes"
			// ragModel uses one relation per call, so produce member-specific draft through
			// a wrapper around the same existing mock protocol.
			r.x.model = &fusionMemberModel{ragModel: m}
			b, err := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if b.State != VerificationSucceeded {
				t.Fatal(b)
			}
			if mode == "cross" {
				v := r.x.published[b.TaskID]
				v.Results[0].Citations[0].Citation.ClaimID = v.Results[1].ClaimID
				r.x.published[b.TaskID] = v
			}
			if mode == "generation" {
				v := r.x.published[b.TaskID]
				v.Results[0].Citations[0].Citation.Snapshot.ActiveVersion++
				r.x.published[b.TaskID] = v
			}
			if mode == "task" {
				v := r.x.published[b.TaskID]
				v.TaskID = "foreign"
				r.x.published[b.TaskID] = v
			}
			if mode == "unpublished" {
				delete(r.x.published, b.TaskID)
			}
			before, rev := r.l.Snapshot()
			e, err := Finalize(r.l, "rag-request", nil, r.x)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "mixed" || mode == "failed" {
				if e.Claims[0].FinalVerdict != ie.VerdictCorrect || e.Claims[1].FinalVerdict != ie.VerdictIncorrect || e.Claims[2].FinalVerdict != ie.VerdictUnknown {
					t.Fatalf("%+v", e.Claims)
				}
			} else if e.Claims[0].FinalVerdict != ie.VerdictUnknown {
				t.Fatal(e.Claims[0])
			}
			legacy, err := ProjectLegacy(e, r.l.answer)
			if mode == "mixed" {
				if err != nil || legacy == nil {
					t.Fatal(err)
				}
			} else if err == nil || legacy != nil {
				t.Fatal("failure hidden")
			}
			executorSameBudget(t, r.l, before, rev)
			t.Logf("batch=%s members=%s/%s/%s", b.State, e.Claims[0].FinalizationStatus, e.Claims[1].FinalizationStatus, e.Claims[2].FinalizationStatus)
		})
	}
}

type fusionMemberModel struct{ *ragModel }

func (m *fusionMemberModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	msg, err := m.ragModel.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	var d verifier.EvidenceBatchDraft
	if err = json.Unmarshal([]byte(msg.Content), &d); err != nil {
		return nil, err
	}
	if len(d.Results) > 0 {
		d.Results[0].Relation = "supports"
	}
	data, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return schema.AssistantMessage(string(data), nil), nil
}

func TestFusionActualTaskWithoutPayload(t *testing.T) {
	for _, mode := range []string{"succeeded_nil", "canceled", "rule_binding"} {
		t.Run(mode, func(t *testing.T) {
			f := newExecutorFixture(t, "标准Attention的分母为d_k。", "ATT-SDP", 1, nil)
			x, l := executorReady(t, f)
			p := verificationTestProposal(t, l)
			r := verificationTestReserve(t, l, "missing", p)
			task := r.Tasks[0]
			if mode == "rule_binding" {
				if _, err := x.Execute(context.Background(), "missing", task.ID); err != nil {
					t.Fatal(err)
				}
				v := x.published[task.ID]
				v.ClaimID = "foreign"
				x.published[task.ID] = v
			} else {
				err := l.RunReserved(context.Background(), r.ID, task.ID, func(context.Context) error {
					if mode == "canceled" {
						return context.Canceled
					}
					return nil
				})
				if mode == "succeeded_nil" && err != nil {
					t.Fatal(err)
				}
			}
			e, err := Finalize(l, "missing", x, nil)
			if err != nil {
				t.Fatal(err)
			}
			if e.Claims[0].FinalVerdict != ie.VerdictUnknown || e.Claims[0].FinalizationStatus == fv.Finalized {
				t.Fatal(e.Claims[0])
			}
			if legacy, err := ProjectLegacy(e, f.answer); err == nil || legacy != nil {
				t.Fatal("unpublished task accepted")
			}
		})
	}
}
