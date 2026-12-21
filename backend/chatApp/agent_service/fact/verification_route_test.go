package fact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// All rules, versions, conflicts and knowledge checks are synthetic trusted
// metadata fixtures. No registered rule, published KB or service is involved.
func verificationRouteFixture(t *testing.T, answer string, change func(*DraftClaim)) fv.VerificationRouteRequest {
	t.Helper()
	d := neutralRiskDraft(answer)
	if change != nil {
		change(&d.Claims[0])
	}
	r := verificationRiskFixture(t, answer, d)
	r.Context.Knowledge = fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "synthetic-route-availability/v1"}
	return r
}

func verificationRouteRule(r *fv.VerificationRouteRequest, index int, id string, coverage fv.RuleCoverage) fv.RuleReference {
	ref := fv.RuleReference{RuleID: id, RuleVersion: "v1"}
	r.Context.Rules.Checks = append(r.Context.Rules.Checks, fv.RuleApplicability{Rule: ref, ClaimID: r.Extraction.Entries[index].Claim.ClaimID,
		Status: fv.RuleApplicable, Prerequisites: fv.PrerequisitesSatisfied, Coverage: coverage, CheckError: fv.RuleCheckOK, CheckRef: "synthetic-rule-check/v1"})
	return ref
}

func verificationRouteKnowledge(r *fv.VerificationRouteRequest, status fv.KnowledgeAvailabilityStatus) {
	r.Context.Knowledge = fv.PublicKnowledgeAvailability{Status: status}
	if status != fv.KnowledgeNotChecked {
		r.Context.Knowledge.SnapshotRef = "synthetic-route-availability/v1"
	}
}

func verificationRouteJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type verificationRouteWant struct {
	eligible, excluded bool
	reason             fv.RoutingReasonCode
	methods            []fv.VerificationMethod
	rules              []fv.RuleReference
	coverage           fv.RuleCoverage
	clarify            fv.ClarificationCode
}

func requireVerificationRoute(t *testing.T, answer string, req fv.VerificationRouteRequest, want verificationRouteWant) verificationRouteCandidate {
	t.Helper()
	before := verificationRouteJSON(t, req)
	got, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil || len(got) != 1 {
		t.Fatal("candidate selection", got, err)
	}
	// The candidate must retain precisely the recomputed frozen risk result,
	// including every flag on excluded or blocked claims.
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil {
		t.Fatal(err)
	}
	if want.methods == nil {
		want.methods = []fv.VerificationMethod{}
	}
	if want.rules == nil {
		want.rules = []fv.RuleReference{}
	}
	if want.coverage == "" {
		want.coverage = fv.CoverageNone
	}
	if want.clarify == "" {
		want.clarify = fv.ClarifyNone
	}
	priority := fv.MaxClaims - 1
	if want.eligible {
		priority = 0
	}
	expected := verificationRouteCandidate{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, Ordinal: 0, Risk: risks[0], Eligible: want.eligible, Excluded: want.excluded,
		Reason: want.reason, RequiredMethods: want.methods, OptionalMethods: []fv.VerificationMethod{}, Rules: want.rules, RuleCoverage: want.coverage,
		Clarification: want.clarify, Priority: priority, Knowledge: req.Context.Knowledge}
	for _, method := range want.methods {
		if method == fv.MethodRAG {
			expected.QueryPlanKey = "public_technical_fact_v1"
		}
	}
	if !reflect.DeepEqual(got[0], expected) {
		t.Fatalf("got %+v\nwant %+v", got[0], expected)
	}
	if !bytes.Equal(before, verificationRouteJSON(t, req)) {
		t.Fatal("selection mutated extraction, preliminary judgment, coverage or context")
	}
	return got[0]
}

func TestVerificationRouteScopePrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, speech, public string
		want                 verificationRouteWant
	}{
		{"opinion", "opinion", "not_applicable", verificationRouteWant{excluded: true, reason: fv.ReasonNonAssertion}},
		{"question_private", "question", "private_project", verificationRouteWant{excluded: true, reason: fv.ReasonNonAssertion}},
		{"hypothesis", "hypothesis", "public_technical", verificationRouteWant{excluded: true, reason: fv.ReasonNonAssertion}},
		{"quotation", "quotation", "public_technical", verificationRouteWant{excluded: true, reason: fv.ReasonNonAssertion}},
		{"private_core", "assertion", "private_project", verificationRouteWant{reason: fv.ReasonProjectEvidence, clarify: fv.ClarifyProjectEvidence}},
		{"speech_unknown_private", "unknown", "private_project", verificationRouteWant{reason: fv.ReasonProjectEvidence, clarify: fv.ClarifyProjectEvidence}},
		{"speech_unknown", "unknown", "public_technical", verificationRouteWant{reason: fv.ReasonUnsupportedTopic, clarify: fv.ClarifyTopic}},
		{"public_unknown", "assertion", "unknown", verificationRouteWant{reason: fv.ReasonUnsupportedTopic, clarify: fv.ClarifyTopic}},
		{"assertion_not_applicable", "assertion", "not_applicable", verificationRouteWant{reason: fv.ReasonUnsupportedTopic, clarify: fv.ClarifyTopic}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "所有 Attention 的分母是 sqrt(d_k)，条件未知"
			req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
				c.SpeechAct, c.PublicCheckability, c.ImportanceHint = tc.speech, tc.public, "core"
				c.PreliminaryVerdict = "unknown"
			})
			verificationRouteRule(&req, 0, "synthetic-full", fv.CoverageFull)
			req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
			got := requireVerificationRoute(t, answer, req, tc.want)
			if !verificationHasRisk(got.Risk, fv.RiskCoreFormula) || !verificationHasRisk(got.Risk, fv.RiskMethodConflict) {
				t.Fatal("scope branch discarded descriptive risks", got)
			}
		})
	}
}

func TestVerificationRouteAmbiguityPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, premise string
		condition     bool
		negation      bool
		comparison    bool
		clarify       fv.ClarificationCode
	}{
		{"all", "", true, true, true, fv.ClarifyConditions},
		{"negation_comparison_version", "", false, true, true, fv.ClarifyNegation},
		{"comparison_version", "", false, false, true, fv.ClarifyComparison},
		{"version", "", false, false, false, fv.ClarifyVersion},
		{"unrelated_premise", "d_k = 64", true, false, false, fv.ClarifyConditions},
		{"partial_premise", "配置A已启用", true, false, false, fv.ClarifyConditions},
		{"apparently_matching_premise", "配置A与配置B同时启用", true, false, false, fv.ClarifyConditions},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "Attention 使用 Softmax"
			if tc.premise != "" {
				answer = "如果配置A与配置B同时启用，Attention 使用 Softmax"
			}
			req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
				c.ClaimType = "api_behavior" // Adds version risk, without a candidate version.
				if tc.condition && tc.premise == "" {
					c.ConditionStatus = "unknown"
				}
				if tc.negation {
					c.Negation = "unknown"
				}
				if tc.comparison {
					c.ComparisonText = "对象未知"
				}
			})
			req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
			if tc.premise != "" {
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{tc.premise}}
			}
			verificationRouteRule(&req, 0, "synthetic-full", fv.CoverageFull)
			req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
			reason := fv.ReasonConditionsMissing
			if tc.clarify == fv.ClarifyVersion {
				reason = fv.ReasonVersionAmbiguous
			}
			requireVerificationRoute(t, answer, req, verificationRouteWant{reason: reason, clarify: tc.clarify})
		})
	}
}

func TestVerificationRouteVersionScope(t *testing.T) {
	for _, tc := range []struct {
		name, candidate, topic, variant, trusted string
		ambiguous                                bool
	}{
		{"missing", "", "", "", "", true},
		{"raw_version_without_structure", "", "", "", "", true},
		{"trusted_does_not_fill_missing", "", "Go", "", "Go 1.24", true},
		{"expressed_unconfirmed", "Go 1.24", "", "", "", false},
		{"exact_related", "Go 1.24", "Go", "", "Go 1.24", false},
		{"different_related", "Go 1.24", "Go", "", "Go 1.23", true},
		{"alias_not_assumed", "1.24", "Go", "", "Go 1.24", true},
		{"case_not_assumed", "go 1.24", "Go", "", "Go 1.24", true},
		{"unrelated_topic", "Go 1.24", "LoRA", "", "LoRA v2", false},
		{"unbound_global_version", "Go 1.24", "", "", "Go 1.23", false},
		{"related_variant", "Go 1.24", "人工主题", "Go context", "Go 1.23", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "Go channel关闭后接收不会阻塞"
			if tc.name == "raw_version_without_structure" {
				answer = "Go 1.24 channel关闭后接收不会阻塞"
			}
			req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
				if tc.candidate != "" {
					c.VersionStatus, c.VersionText = "expressed", tc.candidate
				}
			})
			if tc.topic != "" {
				req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: tc.topic}
			}
			if tc.variant != "" {
				req.Context.Topic.Variant = fv.TrustedText{Status: fv.Confirmed, Text: tc.variant}
			}
			if tc.trusted != "" {
				req.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: tc.trusted}
			}
			want := verificationRouteWant{eligible: true, reason: fv.ReasonExternalEvidence, methods: []fv.VerificationMethod{fv.MethodRAG}}
			if tc.ambiguous {
				want = verificationRouteWant{reason: fv.ReasonVersionAmbiguous, clarify: fv.ClarifyVersion}
			}
			requireVerificationRoute(t, answer, req, want)
		})
	}
}

func TestVerificationRouteRulesKnowledgeAndConflicts(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		for _, coverage := range []fv.RuleCoverage{fv.CoverageNone, fv.CoveragePartial, fv.CoverageFull} {
			for _, knowledge := range []fv.KnowledgeAvailabilityStatus{fv.KnowledgeAvailable, fv.KnowledgeNotChecked, fv.KnowledgeUnavailable, fv.KnowledgeCheckFailed} {
				t.Run(fmt.Sprintf("conflict_%t/%s/%s", conflict, coverage, knowledge), func(t *testing.T) {
					answer := "公共技术候选描述"
					req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
						c.PreliminaryVerdict, c.PreliminarySeverity, c.Correction = "provisional_incorrect", "E1", "人工修正"
					})
					verificationRouteKnowledge(&req, knowledge)
					want := verificationRouteWant{}
					if coverage != fv.CoverageNone {
						want.rules = []fv.RuleReference{verificationRouteRule(&req, 0, "synthetic-rule", coverage)}
						want.eligible, want.coverage = true, coverage
						want.methods = []fv.VerificationMethod{fv.MethodRule}
						want.reason = fv.ReasonRuleApplicable
						if coverage == fv.CoveragePartial {
							want.reason = fv.ReasonRulePartial
						}
						if knowledge == fv.KnowledgeAvailable && (coverage == fv.CoveragePartial || conflict) {
							want.methods = append(want.methods, fv.MethodRAG)
						}
					} else if knowledge == fv.KnowledgeAvailable {
						want.eligible, want.reason, want.methods = true, fv.ReasonExternalEvidence, []fv.VerificationMethod{fv.MethodRAG}
					} else {
						want.reason = fv.ReasonKnowledgeUnavailable
						if knowledge == fv.KnowledgeNotChecked {
							want.reason = fv.ReasonKnowledgeNotChecked
						}
					}
					if conflict {
						req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
						want.reason = fv.ReasonConflict
						if !want.eligible {
							want.clarify = fv.ClarifyConflict
							want.coverage = fv.CoverageNone
						}
					}
					got := requireVerificationRoute(t, answer, req, want)
					if conflict != (got.Risk.ConflictRef == "synthetic-conflict/v1") || (!conflict && got.Risk.ConflictRef != "") {
						t.Fatal("LLM incorrect fabricated conflict or trusted conflict lost", got)
					}
				})
			}
		}
	}
}

func TestVerificationRouteRuleSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coverage []fv.RuleCoverage
		ids      []string
		selected string
		want     fv.RuleCoverage
	}{
		{"full_before_partial", []fv.RuleCoverage{fv.CoveragePartial, fv.CoverageFull}, []string{"a-partial", "z-full"}, "z-full", fv.CoverageFull},
		{"two_full", []fv.RuleCoverage{fv.CoverageFull, fv.CoverageFull}, []string{"z-full", "a-full"}, "a-full", fv.CoverageFull},
		{"two_partial", []fv.RuleCoverage{fv.CoveragePartial, fv.CoveragePartial}, []string{"z-partial", "a-partial"}, "a-partial", fv.CoveragePartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "普通描述"
			req := verificationRouteFixture(t, answer, nil)
			for i, id := range tc.ids {
				verificationRouteRule(&req, 0, id, tc.coverage[i])
			}
			want := verificationRouteWant{eligible: true, reason: fv.ReasonRuleApplicable, methods: []fv.VerificationMethod{fv.MethodRule}, rules: []fv.RuleReference{{RuleID: tc.selected, RuleVersion: "v1"}}, coverage: tc.want}
			if tc.want == fv.CoveragePartial {
				want.reason, want.methods = fv.ReasonRulePartial, []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}
			}
			before := verificationRouteJSON(t, req.Context.Rules)
			first := requireVerificationRoute(t, answer, req, want)
			if !bytes.Equal(before, verificationRouteJSON(t, req.Context.Rules)) {
				t.Fatal("catalog sorted in place")
			}
			req.Context.Rules.Checks[0], req.Context.Rules.Checks[1] = req.Context.Rules.Checks[1], req.Context.Rules.Checks[0]
			second := requireVerificationRoute(t, answer, req, want)
			if !reflect.DeepEqual(first, second) {
				t.Fatal("rule input order affects choice")
			}
		})
	}
	for _, state := range []string{"not_checked", "not_applicable", "ambiguous", "check_failed"} {
		t.Run(state, func(t *testing.T) {
			answer := "普通描述"
			req := verificationRouteFixture(t, answer, nil)
			verificationRouteRule(&req, 0, "synthetic-ineligible", fv.CoverageFull)
			check := &req.Context.Rules.Checks[0]
			check.Coverage = fv.CoverageNone
			switch state {
			case "not_checked", "check_failed":
				check.Status, check.Prerequisites, check.CheckRef = fv.RuleNotChecked, fv.PrerequisitesNotChecked, ""
				if state == "check_failed" {
					check.CheckError, check.CheckRef = fv.RuleCheckFailed, "synthetic-failed-check/v1"
				}
			case "not_applicable":
				check.Status, check.Prerequisites = fv.RuleNotApplicable, fv.PrerequisitesNotSatisfied
			case "ambiguous":
				check.Status, check.Prerequisites, check.Coverage = fv.RuleAmbiguous, fv.PrerequisitesAmbiguous, fv.CoveragePartial
			}
			requireVerificationRoute(t, answer, req, verificationRouteWant{eligible: true, reason: fv.ReasonExternalEvidence, methods: []fv.VerificationMethod{fv.MethodRAG}})
		})
	}
	// Different versions of the same RuleID are forbidden by the frozen catalog
	// validator. Do not fabricate a valid mixed-version request for a tie-break.
	answer := "普通描述"
	req := verificationRouteFixture(t, answer, nil)
	verificationRouteRule(&req, 0, "same-rule", fv.CoverageFull)
	verificationRouteRule(&req, 0, "same-rule", fv.CoveragePartial)
	req.Context.Rules.Checks[1].Rule.RuleVersion = "v2"
	if got, err := selectVerificationRoutes(context.Background(), answer, req); err == nil || got != nil {
		t.Fatal("mixed rule versions accepted", got, err)
	}
}

func TestVerificationRouteNoAutomaticPreliminaryOnly(t *testing.T) {
	for _, kind := range []string{"definition", "formula", "principle", "complexity", "api_behavior", "other"} {
		for _, criticality := range []string{"core", "unknown", "secondary"} {
			for _, verdict := range []string{"provisional_incorrect", "unknown", "provisional_correct"} {
				for _, knowledge := range []fv.KnowledgeAvailabilityStatus{fv.KnowledgeAvailable, fv.KnowledgeUnavailable} {
					t.Run(kind+"/"+criticality+"/"+verdict+"/"+string(knowledge), func(t *testing.T) {
						answer := "普通描述"
						req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
							c.ClaimType, c.ImportanceHint, c.PreliminaryVerdict = kind, criticality, verdict
							if kind == "api_behavior" {
								c.VersionStatus, c.VersionText = "expressed", "人工限定版本"
							}
							if verdict == "provisional_incorrect" {
								c.PreliminarySeverity, c.Correction = "E1", "人工修正"
							}
						})
						verificationRouteKnowledge(&req, knowledge)
						req.Context.Budget.RemainingMS = 0
						want := verificationRouteWant{reason: fv.ReasonKnowledgeUnavailable}
						if knowledge == fv.KnowledgeAvailable {
							want.eligible, want.reason, want.methods = true, fv.ReasonExternalEvidence, []fv.VerificationMethod{fv.MethodRAG}
						}
						got := requireVerificationRoute(t, answer, req, want)
						if got.Reason == fv.ReasonPreliminaryOnly || len(got.OptionalMethods) != 0 {
							t.Fatal("LLM-only opened", got)
						}
					})
				}
			}
		}
	}
}

func TestVerificationRouteTwelveClaimPriorities(t *testing.T) {
	d := neutralRiskDraft("人工事实0。")
	d.Claims = nil
	d.CoverageStatus = "declared_incomplete"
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
	before := verificationRouteJSON(t, req)
	got, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil || len(got) != 12 {
		t.Fatal(got, err)
	}
	wantOrder := []int{0, 2, 10, 1, 4, 3, 11, 5, 6}
	priorities := map[int]int{}
	for priority, ordinal := range wantOrder {
		priorities[ordinal] = priority
	}
	var actual []int
	for i, candidate := range got {
		wantPriority := fv.MaxClaims - 1
		if p, ok := priorities[i]; ok {
			wantPriority = p
			if !candidate.Eligible {
				t.Fatal("eligible fact blocked", i, candidate)
			}
			actual = append(actual, i)
		} else if candidate.Eligible {
			t.Fatal("blocked/excluded entered competition", i, candidate)
		}
		if candidate.Ordinal != i || candidate.ClaimID != req.Extraction.Entries[i].Claim.ClaimID || candidate.Priority != wantPriority || candidate.Priority < 0 || candidate.Priority >= fv.MaxClaims {
			t.Fatal("priority/source order", i, candidate, wantPriority)
		}
	}
	sort.Slice(actual, func(i, j int) bool { return got[actual[i]].Priority < got[actual[j]].Priority })
	if !reflect.DeepEqual(actual, wantOrder) || !bytes.Equal(before, verificationRouteJSON(t, req)) || got[6].RequiredMethods[0] != fv.MethodRule || got[7].Reason != fv.ReasonProjectEvidence || got[8].Clarification != fv.ClarifyConditions || !got[9].Excluded {
		t.Fatal("mixed order, methods, scope or source changed", actual, got)
	}
	if len(actual) <= req.Context.Policy.Budget.MaxFurtherFacts {
		t.Fatal("fixture did not demonstrate unbudgeted eligibility")
	}
	t.Logf("ROUTE_MIXED input=%s candidates=%s eligible_order=%v; nine candidates exceed the six-fact budget without allocating or dropping claims", before, verificationRouteJSON(t, got), actual)
}

func TestVerificationRoutePriorityTiers(t *testing.T) {
	for _, name := range []string{"formula_over_principle", "principle_over_quantifier", "quantifier_over_category", "definition_formula_tie", "risk_count_not_score", "incorrect_over_unknown", "E2_over_E1", "E3_over_E2", "unknown_over_secondary"} {
		t.Run(name, func(t *testing.T) {
			answer := "事实甲。事实乙。"
			d := neutralRiskDraft("事实甲")
			d.Claims = append(d.Claims, neutralRiskDraft("事实乙").Claims[0])
			for i := range d.Claims {
				d.Claims[i].ImportanceHint = "core"
			}
			a, b := &d.Claims[0], &d.Claims[1]
			first := 1
			switch name {
			case "formula_over_principle":
				a.ClaimType, b.ClaimType = "principle", "formula"
			case "principle_over_quantifier":
				a.Quantifier, b.ClaimType = "every", "principle"
			case "quantifier_over_category":
				b.Quantifier = "every"
			case "definition_formula_tie":
				a.ClaimType, b.ClaimType, first = "definition", "formula", 0
			case "risk_count_not_score":
				a.ClaimType, b.ClaimType, b.Quantifier, first = "formula", "formula", "every", 0
			case "incorrect_over_unknown":
				a.PreliminaryVerdict = "unknown"
				b.PreliminaryVerdict, b.PreliminarySeverity, b.Correction = "provisional_incorrect", "E1", "人工修正"
			case "E2_over_E1":
				a.PreliminaryVerdict, a.PreliminarySeverity, a.Correction = "provisional_incorrect", "E1", "人工修正"
				b.PreliminaryVerdict, b.PreliminarySeverity, b.Correction = "provisional_incorrect", "E2", "人工修正"
			case "E3_over_E2":
				a.PreliminaryVerdict, a.PreliminarySeverity, a.Correction = "provisional_incorrect", "E2", "人工修正"
				b.PreliminaryVerdict, b.PreliminarySeverity, b.Correction = "provisional_incorrect", "E3", "人工修正"
			case "unknown_over_secondary":
				a.ImportanceHint, b.ImportanceHint = "secondary", "unknown"
			}
			req := verificationRiskFixture(t, answer, d)
			verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
			got, err := selectVerificationRoutes(context.Background(), answer, req)
			if err != nil || len(got) != 2 || !got[0].Eligible || !got[1].Eligible || got[first].Priority != 0 || got[1-first].Priority != 1 {
				t.Fatal("priority tier", got, err)
			}
		})
	}
}

// Deterministic cancellation at specific Err checks; no sleeps or racing input.
type verificationRouteCancelContext struct {
	context.Context
	calls, cancelAt int
}

func (c *verificationRouteCancelContext) Err() error {
	c.calls++
	if c.calls >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

func TestVerificationRouteContextAndInvalidSource(t *testing.T) {
	answer := "普通描述"
	req := verificationRouteFixture(t, answer, nil)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{"nil", nil, nil}, {"canceled", canceled, context.Canceled}, {"expired", expired, context.DeadlineExceeded},
		{"loop_check", &verificationRouteCancelContext{Context: context.Background(), cancelAt: 2}, context.Canceled},
		{"return_check", &verificationRouteCancelContext{Context: context.Background(), cancelAt: 3}, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectVerificationRoutes(tc.ctx, answer, req)
			if err == nil || got != nil || (tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatal("context failure returned candidates or wrong error", got, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*fv.VerificationRouteRequest)
	}{
		{"answer_hash", func(r *fv.VerificationRouteRequest) {
			r.Extraction.InputRef.AnswerHash = "sha256:" + strings.Repeat("0", 64)
		}},
		{"content_hash", func(r *fv.VerificationRouteRequest) { r.ExtractionContentHash = "sha256:" + strings.Repeat("0", 64) }},
		{"span", func(r *fv.VerificationRouteRequest) {
			r.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(answer) + 1
		}},
		{"claim_id", func(r *fv.VerificationRouteRequest) {
			r.Extraction.Entries[0].Claim.ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"policy", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Version = "unsupported/v1" }},
		{"tampered_extraction", func(r *fv.VerificationRouteRequest) { r.Extraction.Entries[0].Preliminary.Reason = "tampered" }},
		{"foreign_rule", func(r *fv.VerificationRouteRequest) {
			verificationRouteRule(r, 0, "synthetic-rule", fv.CoverageFull)
			r.Context.Rules.Checks[0].ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"foreign_conflict", func(r *fv.VerificationRouteRequest) {
			r.Context.Conflicts = []fv.TrustedConflict{{ClaimID: "claim_" + strings.Repeat("0", 64), SourceRef: "synthetic-conflict/v1"}}
		}},
		{"bad_rule_ref", func(r *fv.VerificationRouteRequest) {
			verificationRouteRule(r, 0, "untrusted rule", fv.CoverageFull)
		}},
		{"bad_check_ref", func(r *fv.VerificationRouteRequest) {
			verificationRouteRule(r, 0, "synthetic-rule", fv.CoverageFull)
			r.Context.Rules.Checks[0].CheckRef = "untrusted check"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := verificationRouteFixture(t, answer, nil)
			tc.mutate(&r)
			if got, err := selectVerificationRoutes(context.Background(), answer, r); err == nil || got != nil {
				t.Fatal("invalid source returned candidates", got, err)
			}
		})
	}
	if got, err := selectVerificationRoutes(context.Background(), answer+"changed", req); err == nil || got != nil {
		t.Fatal("changed raw answer accepted", got, err)
	}
}

func TestVerificationRouteOwnershipAndStageBoundary(t *testing.T) {
	answer := "事实甲。事实乙。"
	d := neutralRiskDraft("事实甲")
	d.Claims = append(d.Claims, neutralRiskDraft("事实乙").Claims[0])
	d.CoverageStatus = "declared_incomplete"
	req := verificationRiskFixture(t, answer, d)
	verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
	ref := verificationRouteRule(&req, 1, "synthetic-partial", fv.CoveragePartial)
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[1].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
	req.Context.Budget.Facts = []fv.FactBudgetCharge{{ClaimID: req.Extraction.Entries[1].Claim.ClaimID, RuleCalls: 1, SelectCalls: 2, FollowupSelects: 1}}
	req.Context.Budget.RemainingMS = 0
	before := verificationRouteJSON(t, req)
	canonical, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil {
		t.Fatal(err)
	}
	got, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil || len(got) != 2 || len(got[0].Rules) != 0 || got[0].Reason != fv.ReasonExternalEvidence || got[0].Risk.ConflictRef != "" || got[1].Risk.ConflictRef != "synthetic-conflict/v1" || !reflect.DeepEqual(got[1].Rules, []fv.RuleReference{ref}) || !reflect.DeepEqual(got[1].RequiredMethods, []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}) {
		t.Fatal("rule/conflict leaked or charged execution was inferred", got, err)
	}
	expected := verificationRouteJSON(t, got)
	for i := 0; i < 3; i++ {
		again, err := selectVerificationRoutes(context.Background(), answer, req)
		if err != nil || !bytes.Equal(expected, verificationRouteJSON(t, again)) {
			t.Fatal("nondeterministic candidates", err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan []verificationRouteCandidate, 6)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := selectVerificationRoutes(context.Background(), answer, req)
			results <- r
			errs <- e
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
	for r := range results {
		if !bytes.Equal(expected, verificationRouteJSON(t, r)) {
			t.Fatal("concurrent read mismatch")
		}
	}
	got[1].Risk.Flags[0] = fv.RiskCoreFormula
	got[1].RequiredMethods[0] = fv.MethodPreliminary
	got[1].Rules[0].RuleID = "mutated"
	got[1].OptionalMethods = append(got[1].OptionalMethods, fv.MethodPreliminary)
	if got[0].Risk.Flags[0] != fv.RiskCategoryUnknown || got[0].RequiredMethods[0] != fv.MethodRAG || len(got[0].OptionalMethods) != 0 {
		t.Fatal("mutable output slices shared across candidates")
	}
	again, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil || !bytes.Equal(expected, verificationRouteJSON(t, again)) || !bytes.Equal(before, verificationRouteJSON(t, req)) {
		t.Fatal("output mutation reached input or next call", err)
	}
	canonicalAfter, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil || !bytes.Equal(canonical, canonicalAfter) {
		t.Fatal("canonical bytes changed", err)
	}
	hash, err := fv.ContentHash(answer, req.Extraction)
	if err != nil || hash != req.ExtractionContentHash || req.Extraction.Coverage.Status != fv.DeclaredIncomplete {
		t.Fatal("source hash or coverage changed", err)
	}
	// Slices for two rule candidates must also be independent of each other.
	verificationRouteRule(&req, 0, "synthetic-first-partial", fv.CoveragePartial)
	pair, err := selectVerificationRoutes(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	pair[0].Rules[0].RuleID = "mutated-again"
	pair[0].RequiredMethods[0] = fv.MethodPreliminary
	if pair[1].Rules[0] != ref || pair[1].RequiredMethods[0] != fv.MethodRule {
		t.Fatal("rules or methods shared between outputs")
	}
	// Candidate shape cannot be accidentally assigned as a formal plan. Even
	// manually copying its methods into a zero-demand item fails frozen validation.
	formal := fv.ClaimRoutePlan{ClaimID: again[1].ClaimID, Ordinal: 1, Priority: again[1].Priority, Risk: again[1].Risk, Disposition: fv.RoutePlanned,
		Reason: again[1].Reason, RequiredMethods: again[1].RequiredMethods, OptionalMethods: again[1].OptionalMethods, Rules: again[1].Rules,
		RuleCoverage: again[1].RuleCoverage, QueryPlanKey: again[1].QueryPlanKey, Clarification: fv.ClarifyNone}
	if err := formal.Validate(req.Extraction.Entries[1], req.Context); err == nil {
		t.Fatal("unbudgeted candidate accepted as a formal plan")
	}
	for _, field := range []string{"Demand", "EvidenceBatches", "Disposition", "FinalVerdict"} {
		if _, exists := reflect.TypeOf(again[0]).FieldByName(field); exists {
			t.Fatal("candidate contains formal execution/result field", field)
		}
	}
}

func TestVerificationRouteEmptyAndBlockedContractMapping(t *testing.T) {
	answer := "普通描述"
	for _, coverage := range []string{"no_checkable_claims", "declared_incomplete"} {
		t.Run(coverage, func(t *testing.T) {
			d := neutralRiskDraft(answer)
			d.Claims, d.CoverageStatus = []DraftClaim{}, coverage
			req := verificationRiskFixture(t, answer, d)
			got, err := selectVerificationRoutes(context.Background(), answer, req)
			if err != nil || got == nil || len(got) != 0 || string(req.Extraction.Coverage.Status) != coverage {
				t.Fatal("empty extraction semantics", got, err)
			}
			ctx := &verificationRouteCancelContext{Context: context.Background(), cancelAt: 2}
			if got, err := selectVerificationRoutes(ctx, answer, req); !errors.Is(err, context.Canceled) || got != nil {
				t.Fatal("empty extraction skipped final cancellation check", got, err)
			}
		})
	}
	for _, scope := range []string{"private", "opinion", "unknown", "not_applicable"} {
		t.Run(scope, func(t *testing.T) {
			req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
				c.PreliminaryVerdict = "unknown"
				switch scope {
				case "private":
					c.PublicCheckability = "private_project"
				case "opinion":
					c.SpeechAct, c.PublicCheckability = "opinion", "not_applicable"
				case "unknown":
					c.PublicCheckability = "unknown"
				case "not_applicable":
					c.PublicCheckability = "not_applicable"
				}
			})
			got, err := selectVerificationRoutes(context.Background(), answer, req)
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			c := got[0]
			p := fv.ClaimRoutePlan{ClaimID: c.ClaimID, Ordinal: c.Ordinal, Priority: c.Priority, Risk: c.Risk, Disposition: fv.RouteBlocked,
				Reason: c.Reason, RequiredMethods: c.RequiredMethods, OptionalMethods: c.OptionalMethods, Rules: c.Rules, RuleCoverage: c.RuleCoverage, Clarification: c.Clarification}
			if c.Excluded {
				p.Disposition = fv.RouteExcluded
			}
			if c.Eligible || p.Validate(req.Extraction.Entries[0], req.Context) != nil {
				t.Fatal("blocked/excluded reason incompatible with existing contract", p)
			}
		})
	}
}

func TestVerificationRouteExamples(t *testing.T) {
	for _, name := range []string{"attention_full", "lora_partial", "vector_full_without_knowledge", "go_version_expressed", "go_version_ambiguous", "private_performance", "conditions_missing", "conflict_recheck", "other_rag", "public_unknown"} {
		t.Run(name, func(t *testing.T) {
			answer := map[string]string{
				"attention_full": "Attention 的分母是 d_k", "lora_partial": "LoRA 参数量为 r(d_in+d_out)", "vector_full_without_knowledge": "余弦相似度是点积除以范数乘积",
				"go_version_expressed": "Go channel关闭后接收不会阻塞", "go_version_ambiguous": "Go channel关闭后接收不会阻塞", "private_performance": "我们Go服务响应时间为50 ms",
				"conditions_missing": "如果配置启用，Attention 使用 Softmax", "conflict_recheck": "Attention 的分母是 d_k", "other_rag": "FluxWidget通过隐式算子提升性能", "public_unknown": "Attention 的分母是 d_k",
			}[name]
			req := verificationRouteFixture(t, answer, func(c *DraftClaim) {
				if name == "go_version_expressed" {
					c.VersionStatus, c.VersionText = "expressed", "Go 1.24"
				}
				if name == "private_performance" {
					c.PublicCheckability, c.PreliminaryVerdict = "private_project", "unknown"
				}
				if name == "public_unknown" {
					c.PublicCheckability, c.PreliminaryVerdict = "unknown", "unknown"
				}
			})
			want := verificationRouteWant{eligible: true, reason: fv.ReasonExternalEvidence, methods: []fv.VerificationMethod{fv.MethodRAG}}
			switch name {
			case "attention_full", "vector_full_without_knowledge", "conflict_recheck":
				ref := verificationRouteRule(&req, 0, "synthetic-"+name, fv.CoverageFull)
				want.reason, want.methods, want.rules, want.coverage = fv.ReasonRuleApplicable, []fv.VerificationMethod{fv.MethodRule}, []fv.RuleReference{ref}, fv.CoverageFull
				if name == "vector_full_without_knowledge" {
					verificationRouteKnowledge(&req, fv.KnowledgeUnavailable)
				}
				if name == "conflict_recheck" {
					req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-conflict/v1"}}
					want.reason, want.methods = fv.ReasonConflict, []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}
				}
			case "lora_partial":
				ref := verificationRouteRule(&req, 0, "synthetic-lora-partial", fv.CoveragePartial)
				want.reason, want.methods, want.rules, want.coverage = fv.ReasonRulePartial, []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}, []fv.RuleReference{ref}, fv.CoveragePartial
			case "go_version_ambiguous":
				want = verificationRouteWant{reason: fv.ReasonVersionAmbiguous, clarify: fv.ClarifyVersion}
			case "private_performance":
				want = verificationRouteWant{reason: fv.ReasonProjectEvidence, clarify: fv.ClarifyProjectEvidence}
			case "conditions_missing":
				req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"d_k = 64"}}
				verificationRouteRule(&req, 0, "synthetic-full", fv.CoverageFull)
				want = verificationRouteWant{reason: fv.ReasonConditionsMissing, clarify: fv.ClarifyConditions}
			case "public_unknown":
				want = verificationRouteWant{reason: fv.ReasonUnsupportedTopic, clarify: fv.ClarifyTopic}
			}
			got := requireVerificationRoute(t, answer, req, want)
			t.Logf("ROUTE_EXAMPLE name=%s input=%s candidate=%s (synthetic trusted metadata; no execution)", name, verificationRouteJSON(t, req), verificationRouteJSON(t, got))
		})
	}
}

func TestVerificationRouteUnsupportedGuard(t *testing.T) {
	answer := "普通描述"
	req := verificationRouteFixture(t, answer, nil)
	entry := req.Extraction.Entries[0]
	// Row 9 cannot currently be reached through the validated entry point: each
	// of six ClaimTypes emits a flag. Exercise only the private defensive guard
	// with an absent-detection sentinel; never present it as a real risk result.
	sentinel := fv.RiskAssessment{EffectiveCriticality: fv.Secondary, Flags: []fv.RiskFlag{}}
	guard := chooseVerificationRoute(answer, entry, sentinel, req.Context)
	want := verificationRouteCandidate{ClaimID: entry.Claim.ClaimID, Ordinal: entry.Claim.Ordinal, Risk: sentinel,
		Reason: fv.ReasonUnsupportedTopic, RequiredMethods: []fv.VerificationMethod{}, OptionalMethods: []fv.VerificationMethod{}, Rules: []fv.RuleReference{},
		RuleCoverage: fv.CoverageNone, Clarification: fv.ClarifyTopic, Priority: fv.MaxClaims - 1, Knowledge: req.Context.Knowledge}
	if !reflect.DeepEqual(guard, want) {
		t.Fatal("missing detection opened an execution path", guard)
	}
	// The entry point takes no risk argument and recomputes category_unknown,
	// retaining this explicit public assertion as a RAG candidate instead.
	got := requireVerificationRoute(t, answer, req, verificationRouteWant{eligible: true, reason: fv.ReasonExternalEvidence, methods: []fv.VerificationMethod{fv.MethodRAG}})
	if !reflect.DeepEqual(got.Risk.Flags, []fv.RiskFlag{fv.RiskCategoryUnknown}) {
		t.Fatal("entry point failed to recompute risks", got)
	}
}
