package association

import (
	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	ie "ai-eino-interview-agent/chatApp/contract/intervieweval"
	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	st "ai-eino-interview-agent/chatApp/contract/interviewstate"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"strings"
	"testing"
	"time"
)

func currentFixture(t *testing.T, text string, q int32) Current {
	in := ie.AssessmentInput{QuestionIndex: q, Question: "Explain Attention", Answer: text, Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{}}
	hash, _ := fv.AnswerHash(text)
	ref := fv.InputRef{Owner: fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "semantic-session"}, AttemptID: fmt.Sprintf("attempt-%d", q), QuestionIndex: q, DialogueID: uint64(q), AnswerHash: hash}
	return Current{Envelope: verifiedFixture(t, in, ref), Answer: text, TopicID: "Attention"}
}
func historyFixture(t *testing.T) HistorySnapshot {
	old := currentFixture(t, "标准Attention的分母为d_k。", 1)
	legacy, err := fact.ProjectLegacy(old.Envelope, old.Answer)
	if err != nil {
		t.Fatal(err)
	}
	record := st.ErrorRecord{ID: st.ErrorID("semantic-session", 1, 0), SessionID: "semantic-session", TopicID: "Attention", FirstQuestion: 1, FirstFactIndex: 0, Original: legacy.Claims[0], Status: st.Detected}
	return HistorySnapshot{Owner: p.Scope{UserID: 1, ReportID: 2, SessionID: "semantic-session"}, Version: 10, TopicID: "Attention", PublishedTarget: record.ID, Errors: []HistoryErrorSource{{Record: record, Source: p.FactSource{RunID: 100, FactIndex: 0}, Question: "Explain Attention", Answer: old.Answer, TopicID: "Attention", EvidenceStatus: "independently_verified", Verification: &old.Envelope}}}
}
func TestAssociationDeterministic(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       Relation
	}{
		{"same", "标准Attention的分母为d_k。", Same},
		{"paraphrase", "标准缩放点积注意力的分母为d_k。", Paraphrase},
		{"corrected", "标准Attention的分母为sqrt(d_k)。", Corrected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := historyFixture(t)
			cur := currentFixture(t, tc.text, 2)
			m := &associationModel{relation: "unconfirmed"}
			plan, err := (Matcher{Model: m}).Match(context.Background(), cur, h, time.Second)
			if err != nil || plan.Proposals[0].Relation != tc.want || m.calls != 0 || plan.GenerateCalls != 0 {
				t.Fatalf("%+v %v calls=%d", plan, err, m.calls)
			}
			h.Errors[0].Record.Status = st.Resolved
			if tc.want != Corrected {
				again, err := (Matcher{}).Match(context.Background(), cur, h, time.Second)
				if err != nil || again.Proposals[0].Relation != Recurrence || len(again.DiscoverFactIndices) != 1 {
					t.Fatal(again, err)
				}
			}
		})
	}
}

type associationModel struct {
	model.ToolCallingChatModel
	calls           int
	relation, fault string
}

func (m *associationModel) Generate(ctx context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls++
	if m.fault == "timeout" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if m.fault == "error" {
		return nil, fmt.Errorf("synthetic model failure")
	}
	var in struct {
		Pairs []modelPair `json:"pairs"`
	}
	if len(msgs) != 2 || msgs[0].Content != verifier.AssociationInstruction {
		return nil, fmt.Errorf("instruction mismatch")
	}
	if err := json.Unmarshal([]byte(msgs[1].Content), &in); err != nil {
		return nil, err
	}
	d := verifier.AssociationDraft{Results: []verifier.AssociationRow{}}
	for _, p := range in.Pairs {
		row := verifier.AssociationRow{ClaimID: p.ClaimID, ErrorID: p.ErrorID, Relation: m.relation, OldQuote: p.OldQuote, CurrentQuote: p.CurrentQuote, Covered: []string{p.OldQuote}, Missing: []string{}, Reason: "synthetic semantic proposal"}
		if m.relation == string(Partly) {
			parts := strings.SplitN(p.OldQuote, "的", 2)
			row.Covered = []string{parts[0]}
			row.Missing = []string{parts[1]}
		}
		if m.fault == "id" {
			row.ErrorID = "foreign"
		}
		if m.fault == "quote" {
			row.CurrentQuote = "not in answer"
		}
		d.Results = append(d.Results, row)
	}
	data, _ := json.Marshal(d)
	return schema.AssistantMessage(string(data), nil), nil
}
func TestAssociationSemanticAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name, relation, fault string
		want                  Relation
	}{
		{"semantic_paraphrase", string(Paraphrase), "", Paraphrase}, {"partial", string(Partly), "", Partly}, {"independent", string(Independent), "", Independent}, {"unconfirmed", string(Unconfirmed), "", Unconfirmed}, {"foreign", string(Same), "id", Unconfirmed}, {"bad_quote", string(Same), "quote", Unconfirmed}, {"failure", string(Same), "error", Unconfirmed}, {"timeout", string(Same), "timeout", Unconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := historyFixture(t)
			cur := currentFixture(t, "标准Attention的分母为d_k。", 2)
			h.Errors[0].Record.Original.Claim = "历史复合命题"
			h.Errors[0].Verification.RuleResults = nil
			m := &associationModel{relation: tc.relation, fault: tc.fault}
			plan, err := (Matcher{Model: m}).Match(context.Background(), cur, h, 30*time.Millisecond)
			if err != nil || plan.Proposals[0].Relation != tc.want || m.calls != 1 || plan.GenerateCalls != 1 {
				t.Fatalf("%+v %v calls=%d", plan, err, m.calls)
			}
			if cur.Envelope.Claims[0].FinalVerdict != ie.VerdictIncorrect {
				t.Fatal("association changed verdict")
			}
		})
	}
}
func TestAssociationBoundsAndAmbiguity(t *testing.T) {
	h := historyFixture(t)
	cur := currentFixture(t, "标准Attention的分母为d_k。", 2)
	h.Errors[0].Record.Original.Claim = "different"
	h.Errors[0].Verification.RuleResults = nil
	for i := 1; i < 10; i++ {
		copy := h.Errors[0]
		copy.Record.ID = fmt.Sprintf("history-%d", i)
		h.Errors = append(h.Errors, copy)
	}
	m := &associationModel{relation: string(Paraphrase)}
	plan, err := (Matcher{Model: m}).Match(context.Background(), cur, h, time.Second)
	if err != nil || plan.CandidateCount != 8 || plan.PairCount > 12 || m.calls != 1 || len(plan.DeferredFactIndices) != 1 {
		t.Fatal(plan, err)
	}
	h.Errors = h.Errors[:2]
	plan, err = (Matcher{Model: &associationModel{relation: string(Paraphrase)}}).Match(context.Background(), cur, h, time.Second)
	if err != nil || plan.Proposals[0].Reason != "multiple_history_candidates" {
		t.Fatal(plan, err)
	}
	h.Owner.UserID++
	if _, err = (Matcher{}).Match(context.Background(), cur, h, time.Second); err == nil {
		t.Fatal("foreign history accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = (Matcher{}).Match(ctx, cur, historyFixture(t), time.Second); err == nil {
		t.Fatal("cancel ignored")
	}
}
func verifiedFixture(t *testing.T, in ie.AssessmentInput, ref fv.InputRef, claimCount ...int) fact.VerificationEnvelope {
	t.Helper()
	ctx := context.Background()
	draft := fact.DraftAssessment{CoverageStatus: "declared_complete", CoverageReason: "test source", Claims: []fact.DraftClaim{{Quotes: []fact.DraftQuote{{Quote: in.Answer, Occurrence: "1"}}, Claim: in.Answer, ClaimType: "formula", Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{}, VersionStatus: "not_expressed", SpeechAct: "assertion", PublicCheckability: "public_technical", ImportanceHint: "core", PreliminaryVerdict: "unknown", PreliminarySeverity: "none", Reason: "pending verification"}}}
	if len(claimCount) > 0 {
		for len(draft.Claims) < claimCount[0] {
			draft.Claims = append(draft.Claims, draft.Claims[0])
		}
	}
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
	checks := []rules.ApplicabilityResult{}
	for _, entry := range extraction.Entries {
		binding, err := rules.BindAttention(in.Answer, req, entry.Claim.ClaimID, fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"})
		if err != nil {
			t.Fatal(err)
		}
		check, err := registry.CheckApplicability(ctx, in.Answer, req, binding)
		if err != nil {
			t.Fatal(err)
		}
		checks = append(checks, check)
	}
	req.Context.Rules, err = registry.Catalog(in.Answer, req, checks)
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
	executor, err := fact.NewRuleExecutor(registry, ledger, checks)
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

func TestAssociationScopeAndPairBudget(t *testing.T) {
	h := historyFixture(t)
	c := currentFixture(t, "标准Attention的分母为d_k。", 2)
	atom := c.Envelope.Claims[0]
	for _, change := range []func(*fv.AtomicClaim){func(x *fv.AtomicClaim) { x.Negation = fv.Negated }, func(x *fv.AtomicClaim) {
		x.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "other-version"}
	}, func(x *fv.AtomicClaim) {
		x.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"other condition"}}
	}, func(x *fv.AtomicClaim) { x.Candidates.Quantifier = "all" }} {
		copy := atom
		change(&copy.AtomicClaim)
		if compatible(h.Errors[0], copy) {
			t.Fatal("incompatible scope accepted")
		}
	}
	// Multiple validated source entries consume at most twelve total pairs.
	ex := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: c.Envelope.InputRef, ExtractionVersion: c.Envelope.ExtractionVersion, Coverage: c.Envelope.Coverage, Entries: []fv.ExtractionEntry{}}
	for i := 0; i < 3; i++ {
		entry := fv.ExtractionEntry{Claim: atom.AtomicClaim, Preliminary: atom.PreliminaryLLM}
		entry.Claim.Ordinal = i
		entry.Claim.ClaimID, _ = fv.GenerateClaimID(c.Answer, entry.Claim)
		ex.Entries = append(ex.Entries, entry)
	}
	c.Envelope.Claims = nil
	c.Envelope.Plan.Claims = nil
	c.Envelope.RuleResults = nil
	for _, entry := range ex.Entries {
		copy := atom
		copy.AtomicClaim = entry.Claim
		c.Envelope.Claims = append(c.Envelope.Claims, copy)
		c.Envelope.Plan.Claims = append(c.Envelope.Plan.Claims, fv.ClaimRoutePlan{ClaimID: entry.Claim.ClaimID, Ordinal: entry.Claim.Ordinal})
	}
	c.Envelope.ExtractionContentHash, _ = fv.ContentHash(c.Answer, ex)
	c.Envelope.Plan.ExtractionContentHash = c.Envelope.ExtractionContentHash
	h.Errors[0].Record.Original.Claim = "different historical wording"
	h.Errors[0].Verification.RuleResults = nil
	for i := 1; i < 8; i++ {
		copy := h.Errors[0]
		copy.Record.ID = fmt.Sprintf("candidate-%d", i)
		h.Errors = append(h.Errors, copy)
	}
	m := &associationModel{relation: string(Independent)}
	plan, err := (Matcher{Model: m}).Match(context.Background(), c, h, time.Second)
	if err != nil || plan.PairCount != 12 || m.calls != 1 || plan.GenerateCalls != 1 || len(plan.DeferredFactIndices) == 0 {
		t.Fatal(plan, err)
	}
	t.Logf("BOUNDS candidates=%d pairs=%d Generate=%d deferred=%v", plan.CandidateCount, plan.PairCount, plan.GenerateCalls, plan.DeferredFactIndices)
}
func TestSemanticIndependentSameTopicRule(t *testing.T) {
	h := historyFixture(t)
	cur := currentFixture(t, "标准Attention(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)的Softmax方向为query。", 2)
	plan, err := (Matcher{}).Match(context.Background(), cur, h, time.Second)
	if err != nil || plan.Proposals[0].Relation != Independent || len(plan.DiscoverFactIndices) != 1 || plan.Proposals[0].ErrorID != "" {
		t.Fatal(plan, err)
	}
}
func TestAssociationConflictingCurrentRelations(t *testing.T) {
	h := historyFixture(t)
	cur := currentFixture(t, "标准Attention的分母为d_k。", 2)
	original := cur.Envelope.Claims[0]
	extraction := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: cur.Envelope.InputRef, ExtractionVersion: cur.Envelope.ExtractionVersion, Coverage: cur.Envelope.Coverage, Entries: []fv.ExtractionEntry{}}
	cur.Envelope.Claims = nil
	cur.Envelope.Plan.Claims = nil
	cur.Envelope.RuleResults = nil
	for i := 0; i < 2; i++ {
		c := original
		c.AtomicClaim.Ordinal = i
		if i == 1 {
			c.AtomicClaim.ClaimText = "current independently corrected content"
			c.FinalVerdict = ie.VerdictCorrect
			c.Severity = ie.SeverityNone
			c.Correction = ""
		}
		c.AtomicClaim.ClaimID, _ = fv.GenerateClaimID(cur.Answer, c.AtomicClaim)
		extraction.Entries = append(extraction.Entries, fv.ExtractionEntry{Claim: c.AtomicClaim, Preliminary: c.PreliminaryLLM})
		cur.Envelope.Claims = append(cur.Envelope.Claims, c)
		cur.Envelope.Plan.Claims = append(cur.Envelope.Plan.Claims, fv.ClaimRoutePlan{ClaimID: c.AtomicClaim.ClaimID, Ordinal: i})
	}
	cur.Envelope.ExtractionContentHash, _ = fv.ContentHash(cur.Answer, extraction)
	cur.Envelope.Plan.ExtractionContentHash = cur.Envelope.ExtractionContentHash
	m := &associationModel{relation: string(Corrected)}
	plan, err := (Matcher{Model: m}).Match(context.Background(), cur, h, time.Second)
	if err != nil || len(plan.Proposals) != 2 || plan.Proposals[0].Relation != Unconfirmed || plan.Proposals[1].Relation != Unconfirmed || len(plan.DeferredFactIndices) != 1 {
		t.Fatal(plan, err)
	}
	if cur.Envelope.Claims[0].FinalVerdict != ie.VerdictIncorrect || cur.Envelope.Claims[1].FinalVerdict != ie.VerdictCorrect {
		t.Fatal("changed verified facts")
	}
}
func TestAssociationTrustedVersionMismatch(t *testing.T) {
	h := historyFixture(t)
	cur := currentFixture(t, "标准Attention的分母为d_k。", 2)
	h.Errors[0].Verification.Plan.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "version-A"}
	cur.Envelope.Plan.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "version-B"}
	m := &associationModel{relation: string(Same)}
	plan, err := (Matcher{Model: m}).Match(context.Background(), cur, h, time.Second)
	if err != nil || plan.Proposals[0].Relation == Same || plan.Proposals[0].Relation == Paraphrase || m.calls != 0 {
		t.Fatal(plan, err)
	}
}
func TestAssociationPublishedTargetAfterRecurrence(t *testing.T) {
	for _, mode := range []string{"resolved_predecessor", "candidate_limit", "candidate_limit_single_match", "pair_limit", "active_competitor", "omitted_active_competitor", "unknown", "failed", "target_not_challenged", "incompatible_target"} {
		t.Run(mode, func(t *testing.T) {
			h := historyFixture(t)
			target := h.Errors[0]
			target.Record.ID = "current-target"
			target.Record.Status = st.Challenged
			target.Record.LastQuestion = 2
			predecessor := h.Errors[0]
			predecessor.Record.Status = st.Resolved
			h.Errors = []HistoryErrorSource{predecessor, target}
			h.PublishedTarget = target.Record.ID
			cur := currentFixture(t, "标准Attention的分母为sqrt(d_k)。", 2)
			if mode == "candidate_limit" || mode == "candidate_limit_single_match" || mode == "pair_limit" || mode == "omitted_active_competitor" {
				count := 10
				if mode == "pair_limit" {
					count = 8
				}
				for len(h.Errors) < count {
					old := predecessor
					old.Record.ID = fmt.Sprintf("resolved-%02d", len(h.Errors))
					h.Errors = append(h.Errors, old)
				}
			}
			if mode == "candidate_limit_single_match" {
				for i := range h.Errors {
					if h.Errors[i].Record.ID != target.Record.ID {
						h.Errors[i].Verification = nil
						h.Errors[i].EvidenceStatus = "legacy_unavailable"
					}
				}
			}
			if mode == "active_competitor" {
				h.Errors[0].Record.Status = st.Unresolved
			}
			if mode == "omitted_active_competitor" {
				for i := range h.Errors {
					if h.Errors[i].Record.ID != target.Record.ID {
						h.Errors[i].Record.Status = st.Unresolved
					}
				}
			} // unresolved competitors must remain uncertain even with truncation
			if mode == "unknown" || mode == "failed" {
				cur.Envelope.Claims[0].FinalVerdict = ie.VerdictUnknown
				if mode == "failed" {
					cur.Envelope.Claims[0].FinalizationStatus = fv.FinalizationFailed
				}
			}
			if mode == "target_not_challenged" {
				h.Errors[1].Record.Status = st.Resolved
			}
			if mode == "incompatible_target" {
				targetDetail := *target.Verification
				targetDetail.Claims = append([]fv.ClaimVerification{}, targetDetail.Claims...)
				targetDetail.Claims[0].AtomicClaim.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "other-version"}
				h.Errors[1].Verification = &targetDetail
			}
			if mode == "pair_limit" {
				in := ie.AssessmentInput{QuestionIndex: 2, Question: "Explain Attention", Answer: cur.Answer, Domain: "Python", Difficulty: "advanced", History: []ie.DialogueTurn{}}
				cur.Envelope = verifiedFixture(t, in, cur.Envelope.InputRef, 2)
			}

			plan, err := (Matcher{}).Match(context.Background(), cur, h, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			shouldMatch := mode == "resolved_predecessor" || mode == "candidate_limit" || mode == "candidate_limit_single_match" || mode == "pair_limit"
			for _, proposal := range plan.Proposals {
				if shouldMatch {
					if proposal.Relation != Corrected || proposal.ErrorID != target.Record.ID || proposal.Status != "confirmed" {
						t.Fatal(plan)
					}
				} else if proposal.Relation == Corrected && proposal.Status == "confirmed" && (mode != "incompatible_target" || proposal.ErrorID == target.Record.ID) {
					t.Fatal("unsafe target promotion", plan)
				}
			}
			if plan.PairCount > 12 || plan.CandidateCount > 8 || plan.GenerateCalls != 0 {
				t.Fatal("budget changed", plan)
			}
			if mode == "pair_limit" && plan.PairCount != 12 {
				t.Fatal("pair truncation not reached", plan)
			}
			t.Logf("R1_TARGET mode=%s candidates=%d pairs=%d Generate=%d proposals=%+v", mode, plan.CandidateCount, plan.PairCount, plan.GenerateCalls, plan.Proposals)
		})
	}
}
