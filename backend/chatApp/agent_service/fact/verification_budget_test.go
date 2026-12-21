package fact

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Only artificial trusted metadata and model-shaped drafts; no real execution.
func verificationBudgetFixture(t *testing.T, kinds ...string) (string, fv.VerificationRouteRequest) {
	t.Helper()
	d := neutralRiskDraft("没有可核验内容。")
	d.Claims = []DraftClaim{}
	answer := ""
	for i, kind := range kinds {
		quote := fmt.Sprintf("预算事实%d。", i)
		answer += quote
		c := neutralRiskDraft(quote).Claims[0]
		switch kind {
		case "private":
			c.PublicCheckability, c.PreliminaryVerdict = "private_project", "unknown"
		case "conditions":
			c.ConditionStatus = "unknown"
		case "excluded":
			c.SpeechAct, c.PublicCheckability, c.PreliminaryVerdict = "opinion", "not_applicable", "unknown"
		}
		d.Claims = append(d.Claims, c)
	}
	if len(kinds) == 0 {
		answer, d.CoverageStatus = "没有可核验内容。", "no_checkable_claims"
	}
	req := verificationRiskFixture(t, answer, d)
	verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
	for i, kind := range kinds {
		switch kind {
		case "rule", "conflict":
			verificationRouteRule(&req, i, fmt.Sprintf("synthetic-budget-rule-%d", i), fv.CoverageFull)
		case "combo":
			verificationRouteRule(&req, i, fmt.Sprintf("synthetic-budget-rule-%d", i), fv.CoveragePartial)
		}
		if kind == "conflict" {
			req.Context.Conflicts = append(req.Context.Conflicts, fv.TrustedConflict{ClaimID: req.Extraction.Entries[i].Claim.ClaimID, SourceRef: "synthetic-budget-conflict/v1"})
		}
	}
	return answer, req
}

func verificationBudgetCharge(req *fv.VerificationRouteRequest, index, rules, selects, followups int) {
	req.Context.Budget.Facts = append(req.Context.Budget.Facts, fv.FactBudgetCharge{ClaimID: req.Extraction.Entries[index].Claim.ClaimID, RuleCalls: rules, SelectCalls: selects, FollowupSelects: followups})
}

func verificationBudgetOneFact(b *fv.PolicyBudget) {
	b.MaxFurtherFacts, b.MaxRuleCalls, b.MaxSelectCalls, b.MaxClaimsPerBatch = 1, 1, 2, 1
}

func verificationBudgetNoSelect(b *fv.PolicyBudget) {
	b.MaxSelectCalls, b.MaxSelectsPerClaim, b.MaxFollowupSelects, b.ConcurrentSelects = 0, 0, 0, 0
	b.MaxEvidenceBatches, b.MaxLLMCalls, b.ConcurrentEvidenceBatches = 0, 1, 0
}

func verificationBudgetTotals(p fv.RoutePlan) fv.BudgetDemand {
	total := fv.BudgetDemand{}
	for _, c := range p.Claims {
		total.FactUnits += c.Demand.FactUnits
		total.RuleCalls += c.Demand.RuleCalls
		total.SelectCalls += c.Demand.SelectCalls
		total.FollowupSelects += c.Demand.FollowupSelects
	}
	return total
}

func requireVerificationBudgetPlan(t *testing.T, answer string, req fv.VerificationRouteRequest) fv.RoutePlan {
	t.Helper()
	before := verificationRouteJSON(t, req)
	canonical, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil {
		t.Fatal("invalid fixture", err)
	}
	p, err := PlanVerification(context.Background(), answer, req)
	if err != nil {
		t.Fatal("planning", err)
	}
	if err := p.Validate(answer, req); err != nil {
		t.Fatal("actual generated plan failed frozen validator", err)
	}
	if !bytes.Equal(before, verificationRouteJSON(t, req)) || !reflect.DeepEqual(p.Context, req.Context) || p.ExtractionCoverage != req.Extraction.Coverage || p.InputRef != req.Extraction.InputRef || p.ExtractionContentHash != req.ExtractionContentHash {
		t.Fatal("source, budget snapshot or context changed")
	}
	after, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil || !bytes.Equal(canonical, after) {
		t.Fatal("canonical source changed", err)
	}
	hash, err := fv.ContentHash(answer, req.Extraction)
	if err != nil || hash != req.ExtractionContentHash {
		t.Fatal("content hash changed", err)
	}
	charged := map[string]bool{}
	for _, c := range req.Context.Budget.Facts {
		charged[c.ClaimID] = true
	}
	var rag []int
	for i, item := range p.Claims {
		c := candidates[i]
		if item.ClaimID != c.ClaimID || item.Ordinal != c.Ordinal || item.Priority != c.Priority || !reflect.DeepEqual(item.Risk, c.Risk) || item.RequiredMethods == nil || item.OptionalMethods == nil || item.Rules == nil || item.Demand.FollowupSelects != 0 {
			t.Fatal("candidate identity, priority, risk or protocol slices lost", item, c)
		}
		switch item.Disposition {
		case fv.RoutePlanned:
			if !c.Eligible || !reflect.DeepEqual(item.RequiredMethods, c.RequiredMethods) || !reflect.DeepEqual(item.OptionalMethods, c.OptionalMethods) || !reflect.DeepEqual(item.Rules, c.Rules) || item.RuleCoverage != c.RuleCoverage || item.QueryPlanKey != c.QueryPlanKey || item.Reason != c.Reason || item.Clarification != c.Clarification {
				t.Fatal("required methods were downgraded or candidate fields changed", item, c)
			}
			want := fv.BudgetDemand{FactUnits: 1}
			if charged[item.ClaimID] {
				want.FactUnits = 0
			}
			for _, method := range c.RequiredMethods {
				switch method {
				case fv.MethodRule:
					want.RuleCalls = 1
				case fv.MethodRAG:
					want.SelectCalls = 1
				default:
					t.Fatal("unexpected preliminary-only method")
				}
			}
			if item.Demand != want {
				t.Fatal("wrong exact new demand", item.Demand, want)
			}
			if want.SelectCalls == 1 {
				rag = append(rag, i)
			}
		case fv.RouteDeferred:
			if !c.Eligible || item.Reason != fv.ReasonBudgetExhausted || item.Clarification != fv.ClarifyNone {
				t.Fatal("semantic block rewritten as budget deferral", item)
			}
		case fv.RouteBlocked:
			if c.Eligible || c.Excluded || item.Reason != c.Reason || item.Clarification != c.Clarification {
				t.Fatal("blocked classification lost", item)
			}
		case fv.RouteExcluded:
			if !c.Excluded || item.Reason != fv.ReasonNonAssertion || item.Clarification != fv.ClarifyNone {
				t.Fatal("exclusion lost", item)
			}
		default:
			t.Fatal("unexpected disposition", item)
		}
		if item.Disposition != fv.RoutePlanned && (len(item.RequiredMethods)+len(item.OptionalMethods)+len(item.Rules) != 0 || item.RuleCoverage != fv.CoverageNone || item.QueryPlanKey != "" || item.Demand != (fv.BudgetDemand{})) {
			t.Fatal("unallocated item contains execution fields", item)
		}
	}
	sort.Slice(rag, func(i, j int) bool { return p.Claims[rag[i]].Priority < p.Claims[rag[j]].Priority })
	wantIDs := []string{}
	for _, i := range rag {
		wantIDs = append(wantIDs, p.Claims[i].ClaimID)
	}
	actualIDs, seen := []string{}, map[string]bool{}
	for i, batch := range p.EvidenceBatches {
		if batch.BatchID != fmt.Sprintf("evidence_batch_%d", req.Context.Budget.ChargedEvidenceBatches+i+1) || batch.ClaimIDs == nil || len(batch.ClaimIDs) == 0 || len(batch.ClaimIDs) > req.Context.Policy.Budget.MaxClaimsPerBatch {
			t.Fatal("batch identity or size", batch)
		}
		for _, id := range batch.ClaimIDs {
			if seen[id] {
				t.Fatal("RAG claim repeated across batches", id)
			}
			seen[id] = true
			actualIDs = append(actualIDs, id)
		}
	}
	if !reflect.DeepEqual(actualIDs, wantIDs) {
		t.Fatal("batch members/order do not exactly match allocated RAG claims", actualIDs, wantIDs)
	}
	return p
}

func requireVerificationBudgetDispositions(t *testing.T, p fv.RoutePlan, want ...fv.RouteDisposition) {
	t.Helper()
	actual := make([]fv.RouteDisposition, len(p.Claims))
	for i := range p.Claims {
		actual[i] = p.Claims[i].Disposition
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatal("dispositions", actual, want)
	}
}

func logVerificationBudgetCase(t *testing.T, name, answer string, req fv.VerificationRouteRequest, p fv.RoutePlan, deferred map[int]string) {
	t.Helper()
	candidates, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	order := []int{}
	for i, c := range candidates {
		if c.Eligible {
			order = append(order, i)
		}
	}
	sort.Slice(order, func(i, j int) bool { return candidates[order[i]].Priority < candidates[order[j]].Priority })
	total := verificationBudgetTotals(p)
	b := req.Context.Policy.Budget
	left := map[string]int{"facts": b.MaxFurtherFacts - len(req.Context.Budget.Facts) - total.FactUnits, "rules": b.MaxRuleCalls - total.RuleCalls, "selects": b.MaxSelectCalls - total.SelectCalls,
		"followups": b.MaxFollowupSelects - total.FollowupSelects, "batches": b.MaxEvidenceBatches - req.Context.Budget.ChargedEvidenceBatches - len(p.EvidenceBatches), "llm": b.MaxLLMCalls - req.Context.Budget.ChargedLLMCalls - len(p.EvidenceBatches)}
	for _, f := range req.Context.Budget.Facts {
		left["rules"] -= f.RuleCalls
		left["selects"] -= f.SelectCalls
		left["followups"] -= f.FollowupSelects
	}
	actualDeferred := map[int]string{}
	for i, c := range p.Claims {
		if c.Disposition == fv.RouteDeferred {
			actualDeferred[i] = deferred[i]
			if actualDeferred[i] == "" {
				actualDeferred[i] = "resource or method eligibility restriction described by this case"
			}
		}
	}
	t.Logf("BUDGET_CASE name=%s input=%s candidate_order=%v plan=%s new_total=%s new_batches=%d new_llm=%d remaining=%s deferred_detail=%s Validate=PASS (synthetic metadata; logical plan only)", name, verificationRouteJSON(t, req), order, verificationRouteJSON(t, p), verificationRouteJSON(t, total), len(p.EvidenceBatches), len(p.EvidenceBatches), verificationRouteJSON(t, left), verificationRouteJSON(t, actualDeferred))
}

func TestVerificationBudgetBasicPlans(t *testing.T) {
	for _, kind := range []string{"rule", "rag", "combo", "conflict", "partial_without_knowledge", "private", "conditions", "knowledge_unavailable", "excluded"} {
		t.Run(kind, func(t *testing.T) {
			fixtureKind := kind
			if kind == "partial_without_knowledge" {
				fixtureKind = "combo"
			}
			answer, req := verificationBudgetFixture(t, fixtureKind)
			if kind == "partial_without_knowledge" || kind == "knowledge_unavailable" {
				verificationRouteKnowledge(&req, fv.KnowledgeUnavailable)
			}
			p := requireVerificationBudgetPlan(t, answer, req)
			want := fv.RoutePlanned
			if kind == "private" || kind == "conditions" || kind == "knowledge_unavailable" {
				want = fv.RouteBlocked
			} else if kind == "excluded" {
				want = fv.RouteExcluded
			}
			requireVerificationBudgetDispositions(t, p, want)
		})
	}
}

// Reconstruct the exact frozen 5.3.3A fixture without modifying its test source.
func verificationBudgetMixedFixture(t *testing.T) (string, fv.VerificationRouteRequest) {
	t.Helper()
	d := neutralRiskDraft("人工事实0。")
	d.Claims, d.CoverageStatus = []DraftClaim{}, "declared_incomplete"
	answer := ""
	for i := 0; i < fv.MaxClaims; i++ {
		quote := fmt.Sprintf("人工事实%d。", i)
		answer += quote
		c := neutralRiskDraft(quote).Claims[0]
		switch i {
		case 1, 2, 10:
			c.ClaimType, c.PreliminaryVerdict, c.PreliminarySeverity, c.Correction = "formula", "provisional_incorrect", "E3", "人工修正"
			if i == 1 {
				c.PreliminarySeverity = "E1"
			}
		case 3:
			c.ClaimType = "definition"
		case 4:
			c.ClaimType, c.PreliminaryVerdict = "principle", "unknown"
		case 5:
			c.ImportanceHint = "unknown"
		case 7:
			c.PublicCheckability, c.PreliminaryVerdict = "private_project", "unknown"
		case 8:
			c.ConditionStatus = "unknown"
		case 9:
			c.SpeechAct, c.PublicCheckability, c.PreliminaryVerdict = "opinion", "not_applicable", "unknown"
		case 11:
			c.ImportanceHint = "core"
		}
		d.Claims = append(d.Claims, c)
	}
	req := verificationRiskFixture(t, answer, d)
	verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
	verificationRouteRule(&req, 6, "synthetic-secondary-rule", fv.CoverageFull)
	return answer, req
}

func TestVerificationBudgetDefaultTwelveFacts(t *testing.T) {
	answer, req := verificationBudgetMixedFixture(t)
	p := requireVerificationBudgetPlan(t, answer, req)
	requireVerificationBudgetDispositions(t, p, fv.RoutePlanned, fv.RoutePlanned, fv.RoutePlanned, fv.RouteDeferred, fv.RouteDeferred, fv.RouteDeferred, fv.RoutePlanned, fv.RouteBlocked, fv.RouteBlocked, fv.RouteExcluded, fv.RoutePlanned, fv.RouteDeferred)
	if verificationBudgetTotals(p) != (fv.BudgetDemand{FactUnits: 5, RuleCalls: 1, SelectCalls: 4}) || len(p.EvidenceBatches) != 2 || p.ExtractionCoverage.Status != fv.DeclaredIncomplete {
		t.Fatal("default total budget", p)
	}
	for i, ordinals := range [][]int{{0, 2, 10}, {1}} {
		ids := []string{}
		for _, ordinal := range ordinals {
			ids = append(ids, req.Extraction.Entries[ordinal].Claim.ClaimID)
		}
		if !reflect.DeepEqual(p.EvidenceBatches[i].ClaimIDs, ids) {
			t.Fatal("default batch order", p.EvidenceBatches)
		}
	}
	logVerificationBudgetCase(t, "default_twelve", answer, req, p, map[int]string{4: "Select pool exhausted", 3: "Select pool exhausted", 11: "Select pool exhausted", 5: "Select pool exhausted"})
}

func TestVerificationBudgetIndependentPools(t *testing.T) {
	for _, name := range []string{"facts_exhausted", "rule_pool_zero", "rule_pool_exhausted", "select_pool_exhausted", "batches_llm_exhausted", "all_external_zero", "rule_per_claim_zero", "select_per_claim_zero", "batch_channel_closed", "select_per_claim_one"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "combo", "rule")
			want := []fv.RouteDisposition{fv.RouteDeferred, fv.RoutePlanned}
			b := &req.Context.Policy.Budget
			switch name {
			case "facts_exhausted":
				answer, req = verificationBudgetFixture(t, "rule", "rag")
				b = &req.Context.Policy.Budget
				verificationBudgetOneFact(b)
				verificationBudgetCharge(&req, 1, 0, 0, 0)
			case "rule_pool_zero":
				answer, req = verificationBudgetFixture(t, "combo", "rag")
				req.Context.Policy.Budget.MaxRuleCalls = 0
			case "rule_pool_exhausted":
				answer, req = verificationBudgetFixture(t, "combo", "rag", "rule")
				req.Context.Policy.Budget.MaxRuleCalls = 1
				verificationBudgetCharge(&req, 2, 1, 0, 0)
				want = append(want, fv.RouteDeferred)
			case "select_pool_exhausted":
				answer, req = verificationBudgetFixture(t, "combo", "rule", "rag")
				b = &req.Context.Policy.Budget
				b.MaxSelectCalls, b.MaxFollowupSelects = 2, 1
				verificationBudgetCharge(&req, 2, 0, 2, 1)
				want = append(want, fv.RouteDeferred)
			case "batches_llm_exhausted":
				req.Context.Budget.ChargedEvidenceBatches, req.Context.Budget.ChargedLLMCalls = 2, 3
			case "all_external_zero":
				answer, req = verificationBudgetFixture(t, "rag", "rule", "private", "excluded")
				b = &req.Context.Policy.Budget
				verificationBudgetNoSelect(b)
				b.MaxFurtherFacts, b.MaxRuleCalls, b.MaxRulesPerClaim, b.MaxClaimsPerBatch = 0, 0, 0, 0
				want = []fv.RouteDisposition{fv.RouteDeferred, fv.RouteDeferred, fv.RouteBlocked, fv.RouteExcluded}
			case "rule_per_claim_zero":
				answer, req = verificationBudgetFixture(t, "combo", "rag")
				req.Context.Policy.Budget.MaxRuleCalls, req.Context.Policy.Budget.MaxRulesPerClaim = 0, 0
			case "select_per_claim_zero":
				verificationBudgetNoSelect(b)
			case "batch_channel_closed":
				b.MaxEvidenceBatches, b.MaxLLMCalls, b.ConcurrentEvidenceBatches = 0, 1, 0
			case "select_per_claim_one":
				answer, req = verificationBudgetFixture(t, "rag", "rag", "rag", "rag")
				req.Context.Policy.Budget.MaxSelectsPerClaim, req.Context.Policy.Budget.MaxFollowupSelects = 1, 0
				want = []fv.RouteDisposition{fv.RoutePlanned, fv.RoutePlanned, fv.RoutePlanned, fv.RoutePlanned}
			}
			p := requireVerificationBudgetPlan(t, answer, req)
			requireVerificationBudgetDispositions(t, p, want...)
			if name == "facts_exhausted" && p.Claims[1].Demand.FactUnits != 0 {
				t.Fatal("already counted fact charged twice")
			}
			logVerificationBudgetCase(t, name, answer, req, p, map[int]string{0: "see named resource restriction; complete RequiredMethods cannot be funded"})
		})
	}
}

func TestVerificationBudgetCombinationAllOrNothing(t *testing.T) {
	for _, name := range []string{"select_short_then_rule", "rule_short_then_rag", "batch_short_then_rule", "all_fit"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "combo", "rule", "rag")
			want := []fv.RouteDisposition{fv.RouteDeferred, fv.RoutePlanned, fv.RouteDeferred}
			total := fv.BudgetDemand{FactUnits: 1, RuleCalls: 1}
			switch name {
			case "select_short_then_rule":
				req.Context.Policy.Budget.MaxSelectCalls, req.Context.Policy.Budget.MaxFollowupSelects = 2, 1
				verificationBudgetCharge(&req, 2, 0, 2, 1)
			case "rule_short_then_rag":
				answer, req = verificationBudgetFixture(t, "combo", "rag")
				req.Context.Policy.Budget.MaxRuleCalls = 0
				want = []fv.RouteDisposition{fv.RouteDeferred, fv.RoutePlanned}
				total = fv.BudgetDemand{FactUnits: 1, SelectCalls: 1}
			case "batch_short_then_rule":
				req.Context.Policy.Budget.MaxEvidenceBatches, req.Context.Policy.Budget.MaxLLMCalls, req.Context.Policy.Budget.ConcurrentEvidenceBatches = 0, 1, 0
			case "all_fit":
				want = []fv.RouteDisposition{fv.RoutePlanned, fv.RoutePlanned, fv.RoutePlanned}
				total = fv.BudgetDemand{FactUnits: 3, RuleCalls: 2, SelectCalls: 2}
			}
			p := requireVerificationBudgetPlan(t, answer, req)
			requireVerificationBudgetDispositions(t, p, want...)
			if verificationBudgetTotals(p) != total {
				t.Fatal("partial allocation leaked local resources", verificationBudgetTotals(p), total)
			}
			logVerificationBudgetCase(t, name, answer, req, p, map[int]string{0: "whole combination deferred when any required pool or batch is unavailable; no deduction"})
		})
	}
}

func TestVerificationBudgetBatchCapacity(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		rags, perBatch, max, charged int
		wantPlanned, wantBatches     int
	}{
		{"zero_rag", 0, 3, 2, 0, 0, 0},
		{"one_rag", 1, 3, 2, 0, 1, 1},
		{"three_rag", 3, 3, 2, 0, 3, 1},
		{"four_rag", 4, 3, 2, 0, 4, 2},
		{"one_per_batch", 4, 1, 2, 0, 2, 2},
		{"two_per_batch", 4, 2, 2, 0, 4, 2},
		{"one_new_batch_only", 4, 3, 1, 0, 3, 1},
		{"one_historical_batch", 4, 3, 2, 1, 3, 1},
		{"historical_batches_full", 1, 3, 2, 2, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kinds := make([]string, tc.rags)
			for i := range kinds {
				kinds[i] = "rag"
			}
			if tc.rags == 0 {
				kinds = []string{"rule"}
			}
			answer, req := verificationBudgetFixture(t, kinds...)
			b := &req.Context.Policy.Budget
			b.MaxClaimsPerBatch, b.MaxEvidenceBatches, b.MaxLLMCalls = tc.perBatch, tc.max, 1+tc.max
			req.Context.Budget.ChargedEvidenceBatches, req.Context.Budget.ChargedLLMCalls = tc.charged, 1+tc.charged
			p := requireVerificationBudgetPlan(t, answer, req)
			if verificationBudgetTotals(p).SelectCalls != tc.wantPlanned || len(p.EvidenceBatches) != tc.wantBatches {
				t.Fatal("batch/LLM capacity", p)
			}
			for i, claim := range p.Claims {
				want := fv.RoutePlanned
				if tc.rags > 0 && i >= tc.wantPlanned {
					want = fv.RouteDeferred
				}
				if claim.Disposition != want {
					t.Fatal("capacity did not participate in per-candidate allocation", i, claim)
				}
			}
			logVerificationBudgetCase(t, tc.name, answer, req, p, map[int]string{tc.wantPlanned: "no further new evidence-batch position; LLM and batch slots are protocol-coupled"})
		})
	}
}

func TestVerificationBudgetChargedMethods(t *testing.T) {
	for _, tc := range []struct {
		name, kind             string
		rules, selects, follow int
		planned                bool
		want                   fv.BudgetDemand
	}{
		{"rule_already_charged", "rule", 1, 0, 0, false, fv.BudgetDemand{}},
		{"different_rule_id_not_retry", "rule", 1, 0, 0, false, fv.BudgetDemand{}},
		{"initial_select_not_followup_permit", "rag", 0, 1, 0, false, fv.BudgetDemand{}},
		{"select_and_followup_already_charged", "rag", 0, 2, 1, false, fv.BudgetDemand{}},
		{"new_rag_after_rule", "rag", 1, 0, 0, true, fv.BudgetDemand{SelectCalls: 1}},
		{"new_rule_after_select", "rule", 0, 1, 0, true, fv.BudgetDemand{RuleCalls: 1}},
		{"combo_after_rule", "combo", 1, 0, 0, false, fv.BudgetDemand{}},
		{"combo_after_select", "combo", 0, 1, 0, false, fv.BudgetDemand{}},
		{"combo_after_both", "combo", 1, 1, 0, false, fv.BudgetDemand{}},
		{"fact_cap_full_new_rag", "rag", 1, 0, 0, true, fv.BudgetDemand{SelectCalls: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, tc.kind)
			verificationBudgetCharge(&req, 0, tc.rules, tc.selects, tc.follow)
			if tc.name == "different_rule_id_not_retry" {
				req.Context.Rules.Checks[0].Rule.RuleID = "synthetic-new-rule-id"
			}
			if tc.name == "fact_cap_full_new_rag" {
				verificationBudgetOneFact(&req.Context.Policy.Budget)
			}
			p := requireVerificationBudgetPlan(t, answer, req)
			want := fv.RouteDeferred
			if tc.planned {
				want = fv.RoutePlanned
			}
			requireVerificationBudgetDispositions(t, p, want)
			if p.Claims[0].Demand != tc.want {
				t.Fatal("charged method repeated or fact charged twice", p.Claims[0].Demand, tc.want)
			}
			logVerificationBudgetCase(t, tc.name, answer, req, p, map[int]string{0: "if deferred: a required method is already charged; history cannot establish success or retry/followup authority"})
		})
	}
	// Followups are included in SelectCalls, not an additional total Select cost.
	answer, req := verificationBudgetFixture(t, "rag", "rag", "rag")
	verificationBudgetCharge(&req, 0, 0, 2, 1)
	p := requireVerificationBudgetPlan(t, answer, req)
	requireVerificationBudgetDispositions(t, p, fv.RouteDeferred, fv.RoutePlanned, fv.RoutePlanned)
	if verificationBudgetTotals(p) != (fv.BudgetDemand{FactUnits: 2, SelectCalls: 2}) {
		t.Fatal("historical followup was double-counted", p)
	}
}

func TestVerificationBudgetTimeAndContext(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "rag")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	probe := &verificationRouteCancelContext{Context: context.Background(), cancelAt: 1000}
	if _, err := PlanVerification(probe, answer, req); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{"nil", nil, nil}, {"canceled", canceled, context.Canceled}, {"expired", expired, context.DeadlineExceeded},
		{"allocation_loop", &verificationRouteCancelContext{Context: context.Background(), cancelAt: probe.calls - 3}, context.Canceled},
		{"batch_construction", &verificationRouteCancelContext{Context: context.Background(), cancelAt: probe.calls - 2}, context.Canceled},
		{"final_return", &verificationRouteCancelContext{Context: context.Background(), cancelAt: probe.calls}, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := PlanVerification(tc.ctx, answer, req)
			if err == nil || !reflect.DeepEqual(p, fv.RoutePlan{}) || (tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatal("context failure returned partial/nonzero plan", p, err)
			}
		})
	}
	for _, ms := range []int{0, 1} {
		t.Run(fmt.Sprintf("remaining_%d", ms), func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rag", "rule", "conditions", "private", "excluded")
			req.Context.Budget.RemainingMS = ms
			p := requireVerificationBudgetPlan(t, answer, req)
			want := fv.RoutePlanned
			if ms == 0 {
				want = fv.RouteDeferred
			}
			requireVerificationBudgetDispositions(t, p, want, want, fv.RouteBlocked, fv.RouteBlocked, fv.RouteExcluded)
			logVerificationBudgetCase(t, fmt.Sprintf("remaining_ms_%d", ms), answer, req, p, map[int]string{0: "only zero snapshot time requires deferral; positive time is no completion guarantee"})
		})
	}
}

func TestVerificationBudgetInvalidSourcesAndSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fv.VerificationRouteRequest)
	}{
		{"answer_hash", func(r *fv.VerificationRouteRequest) {
			r.Extraction.InputRef.AnswerHash = "sha256:" + strings.Repeat("0", 64)
		}},
		{"content_hash", func(r *fv.VerificationRouteRequest) { r.ExtractionContentHash = "sha256:" + strings.Repeat("0", 64) }},
		{"claim_id", func(r *fv.VerificationRouteRequest) {
			r.Extraction.Entries[0].Claim.ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"span", func(r *fv.VerificationRouteRequest) { r.Extraction.Entries[0].Claim.QuoteSpans[0].End = 100000 }},
		{"foreign_rule", func(r *fv.VerificationRouteRequest) {
			r.Context.Rules.Checks[0].ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"foreign_conflict", func(r *fv.VerificationRouteRequest) {
			r.Context.Conflicts = []fv.TrustedConflict{{ClaimID: "claim_" + strings.Repeat("0", 64), SourceRef: "synthetic/v1"}}
		}},
		{"bad_rule_ref", func(r *fv.VerificationRouteRequest) { r.Context.Rules.Checks[0].CheckRef = "not a trusted ref" }},
		{"policy_version", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Version = "unsupported/v1" }},
		{"snapshot_over_limit", func(r *fv.VerificationRouteRequest) {
			r.Context.Budget.RemainingMS = fv.DefaultRoutingPolicy().Budget.TotalMS + 1
		}},
		{"invalid_duplicate_initials", func(r *fv.VerificationRouteRequest) { verificationBudgetCharge(r, 0, 0, 2, 0) }},
		{"charged_llm_mismatch", func(r *fv.VerificationRouteRequest) { r.Context.Budget.ChargedLLMCalls = 2 }},
		{"policy_llm_mismatch", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Budget.MaxLLMCalls = 2 }},
		{"invalid_select_channel_only", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Budget.ConcurrentSelects = 0 }},
		{"invalid_batch_channel_only", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Budget.ConcurrentEvidenceBatches = 0 }},
		{"invalid_zero_stage_time", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Budget.SelectMS = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rule")
			tc.mutate(&req)
			p, err := PlanVerification(context.Background(), answer, req)
			if err == nil || !reflect.DeepEqual(p, fv.RoutePlan{}) {
				t.Fatal("invalid source/snapshot was repaired or returned a plan", p, err)
			}
		})
	}
	answer, req := verificationBudgetFixture(t, "rag")
	if p, err := PlanVerification(context.Background(), answer+"changed", req); err == nil || !reflect.DeepEqual(p, fv.RoutePlan{}) {
		t.Fatal("tampered raw answer accepted", p, err)
	}
}

func TestVerificationBudgetEmptyPlan(t *testing.T) {
	for _, coverage := range []fv.CoverageStatus{fv.NoCheckableClaims, fv.DeclaredIncomplete} {
		t.Run(string(coverage), func(t *testing.T) {
			answer, req := verificationBudgetFixture(t)
			req.Extraction.Coverage.Status = coverage
			h, err := fv.ContentHash(answer, req.Extraction)
			if err != nil {
				t.Fatal(err)
			}
			req.ExtractionContentHash = h
			p := requireVerificationBudgetPlan(t, answer, req)
			if p.Claims == nil || p.EvidenceBatches == nil || len(p.Claims)+len(p.EvidenceBatches) != 0 || p.ExtractionCoverage.Status != coverage {
				t.Fatal("empty plan protocol", p)
			}
			logVerificationBudgetCase(t, "empty_"+string(coverage), answer, req, p, map[int]string{})
		})
	}
}

func TestVerificationBudgetOwnershipAndDeterminism(t *testing.T) {
	answer, req := verificationBudgetFixture(t, "combo", "combo", "combo", "combo")
	req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"人工前提"}}
	verificationBudgetCharge(&req, 3, 0, 0, 0)
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic/v1"}}
	before := verificationRouteJSON(t, req)
	p := requireVerificationBudgetPlan(t, answer, req)
	expected := verificationRouteJSON(t, p)
	for i := 0; i < 3; i++ {
		again := requireVerificationBudgetPlan(t, answer, req)
		if !bytes.Equal(expected, verificationRouteJSON(t, again)) {
			t.Fatal("nondeterministic plan")
		}
	}
	var wg sync.WaitGroup
	results := make(chan fv.RoutePlan, 6)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := PlanVerification(context.Background(), answer, req)
			results <- result
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for result := range results {
		if !bytes.Equal(expected, verificationRouteJSON(t, result)) {
			t.Fatal("concurrent read mismatch")
		}
	}
	p.Context.Topic.Prerequisites.Texts[0] = "mutated"
	p.Context.Rules.Checks[0].Rule.RuleID = "mutated"
	p.Context.Budget.Facts[0].RuleCalls = 1
	p.Context.Conflicts[0].SourceRef = "mutated"
	p.Claims[0].Risk.Flags[0] = fv.RiskCoreFormula
	p.Claims[0].RequiredMethods[0] = fv.MethodPreliminary
	p.Claims[0].OptionalMethods = append(p.Claims[0].OptionalMethods, fv.MethodPreliminary)
	p.Claims[0].Rules[0].RuleID = "mutated"
	p.EvidenceBatches[0].ClaimIDs[0] = "mutated"
	if p.Claims[1].Risk.Flags[0] != fv.RiskCategoryUnknown || p.Claims[1].RequiredMethods[0] != fv.MethodRule || len(p.Claims[1].OptionalMethods) != 0 || p.Claims[1].Rules[0].RuleID == "mutated" || p.EvidenceBatches[1].ClaimIDs[0] == "mutated" {
		t.Fatal("collections shared between claims or batches")
	}
	p.Claims[0].ClaimID = "mutated"
	p.EvidenceBatches[0].BatchID = "mutated"
	if !bytes.Equal(before, verificationRouteJSON(t, req)) {
		t.Fatal("returned plan aliases original context or snapshot")
	}
	again := requireVerificationBudgetPlan(t, answer, req)
	if !bytes.Equal(expected, verificationRouteJSON(t, again)) {
		t.Fatal("prior result mutation affected next plan")
	}
}

func TestVerificationBudgetPlanTamperingRejected(t *testing.T) {
	for _, name := range []string{"demand", "delete_batch", "source_hash", "context", "duplicate_initial", "duplicate_batch_member"} {
		t.Run(name, func(t *testing.T) {
			answer, req := verificationBudgetFixture(t, "rag", "rag")
			p := requireVerificationBudgetPlan(t, answer, req)
			switch name {
			case "demand":
				p.Claims[0].Demand.FactUnits = 0
			case "delete_batch":
				p.EvidenceBatches = []fv.EvidenceBatchDemand{}
			case "source_hash":
				p.ExtractionContentHash = "tampered"
			case "context":
				p.Context.Budget.RemainingMS--
			case "duplicate_initial":
				p.Claims[0].Demand.SelectCalls = 2 // (2,0) is not a legal cumulative state.
			case "duplicate_batch_member":
				p.EvidenceBatches[0].ClaimIDs = append(p.EvidenceBatches[0].ClaimIDs, p.Claims[0].ClaimID)
			}
			if err := p.Validate(answer, req); err == nil {
				t.Fatal("frozen validation accepted tampered actual plan", name, p)
			}
		})
	}
}

func TestVerificationBudgetRejectUnsupportedFutureMethods(t *testing.T) {
	// Only private-helper guards: the public entry point accepts no candidates.
	for _, tc := range []struct {
		name               string
		required, optional []fv.VerificationMethod
	}{
		{"optional", []fv.VerificationMethod{fv.MethodRule}, []fv.VerificationMethod{fv.MethodRAG}},
		{"preliminary", []fv.VerificationMethod{fv.MethodPreliminary}, nil},
		{"duplicate_rule", []fv.VerificationMethod{fv.MethodRule, fv.MethodRule}, nil},
		{"duplicate_rag", []fv.VerificationMethod{fv.MethodRAG, fv.MethodRAG}, nil},
		{"no_required", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := verificationRouteCandidate{RequiredMethods: slices.Clone(tc.required), OptionalMethods: slices.Clone(tc.optional)}
			if _, canAdd, err := verificationNewMethodDemand(c, fv.FactBudgetCharge{}, false, fv.DefaultRoutingPolicy().Budget); err == nil || canAdd {
				t.Fatal("unsupported methods silently changed", tc.name, canAdd, err)
			}
		})
	}
}
