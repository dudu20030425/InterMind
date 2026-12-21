package factverification

import (
	"reflect"
	"strings"
	"testing"
)

func TestRoutingRuleDescriptions(t *testing.T) {
	r, p := routingFixture(t, 1)
	routingAddRule(t, &r, &p, 0, CoverageFull)
	base := r.Context.Rules.Checks[0]
	for _, tc := range []struct {
		name   string
		mutate func(*RuleApplicability)
		bad    bool
	}{
		{"full", func(*RuleApplicability) {}, false},
		{"partial", func(c *RuleApplicability) { c.Coverage = CoveragePartial }, false},
		{"unchecked", func(c *RuleApplicability) {
			c.Status = RuleNotChecked
			c.Prerequisites = PrerequisitesNotChecked
			c.Coverage = CoverageNone
			c.CheckRef = ""
		}, false},
		{"not_applicable", func(c *RuleApplicability) {
			c.Status = RuleNotApplicable
			c.Prerequisites = PrerequisitesNotSatisfied
			c.Coverage = CoverageNone
		}, false},
		{"ambiguous", func(c *RuleApplicability) {
			c.Status = RuleAmbiguous
			c.Prerequisites = PrerequisitesAmbiguous
			c.Coverage = CoveragePartial
		}, false},
		{"check_failed", func(c *RuleApplicability) {
			c.Status = RuleNotChecked
			c.Prerequisites = PrerequisitesNotChecked
			c.Coverage = CoverageNone
			c.CheckError = RuleCheckFailed
		}, false},
		{"failed_masquerades_not_applicable", func(c *RuleApplicability) {
			c.Status = RuleNotApplicable
			c.Coverage = CoverageNone
			c.CheckError = RuleCheckFailed
		}, true},
		{"missing_id", func(c *RuleApplicability) { c.Rule.RuleID = "" }, true},
		{"missing_version", func(c *RuleApplicability) { c.Rule.RuleVersion = "" }, true},
		{"invalid_claim", func(c *RuleApplicability) { c.ClaimID = "claim_forged" }, true},
		{"unchecked_prerequisites", func(c *RuleApplicability) { c.Prerequisites = PrerequisitesNotChecked }, true},
		{"ambiguous_prerequisites", func(c *RuleApplicability) { c.Prerequisites = PrerequisitesAmbiguous }, true},
		{"no_coverage_applicable", func(c *RuleApplicability) { c.Coverage = CoverageNone }, true},
		{"invalid_coverage", func(c *RuleApplicability) { c.Coverage = "" }, true},
		{"invalid_status", func(c *RuleApplicability) { c.Status = "" }, true},
		{"invalid_check_error", func(c *RuleApplicability) { c.CheckError = "" }, true},
		{"missing_check_ref", func(c *RuleApplicability) { c.CheckRef = "" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.mutate(&c)
			if err := c.Validate(); (err != nil) != tc.bad {
				t.Fatal(c, err)
			}
		})
	}
	for _, status := range []KnowledgeAvailabilityStatus{KnowledgeNotChecked, KnowledgeAvailable, KnowledgeUnavailable, KnowledgeCheckFailed} {
		k := PublicKnowledgeAvailability{Status: status, SnapshotRef: "synthetic-check/v1"}
		if status == KnowledgeNotChecked {
			k.SnapshotRef = ""
		}
		if err := k.Validate(); err != nil {
			t.Fatal(status, err)
		}
	}
	if err := (PublicKnowledgeAvailability{}).Validate(); err == nil {
		t.Fatal("zero knowledge interpreted as available")
	}
	if err := (PublicKnowledgeAvailability{Status: KnowledgeAvailable}).Validate(); err == nil {
		t.Fatal("missing availability provenance")
	}
}

func TestRoutingInvalidPlans(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*VerificationRouteRequest, *RoutePlan)
	}{
		{"schema", func(_ *VerificationRouteRequest, p *RoutePlan) { p.SchemaVersion = "bad" }},
		{"owner", func(_ *VerificationRouteRequest, p *RoutePlan) { p.InputRef.Owner.UserID++ }},
		{"attempt", func(_ *VerificationRouteRequest, p *RoutePlan) { p.InputRef.AttemptID = "foreign" }},
		{"answer_hash", func(_ *VerificationRouteRequest, p *RoutePlan) { p.InputRef.AnswerHash = strings.Repeat("0", 64) }},
		{"content_hash", func(_ *VerificationRouteRequest, p *RoutePlan) { p.ExtractionContentHash = strings.Repeat("0", 64) }},
		{"claim_id", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"ordinal", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Ordinal = 1 }},
		{"negative_priority", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Priority = -1 }},
		{"large_priority", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Priority = MaxClaims }},
		{"missing", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims = p.Claims[:1] }},
		{"nil", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims = nil }},
		{"duplicate", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[1] = p.Claims[0] }},
		{"reordered", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0], p.Claims[1] = p.Claims[1], p.Claims[0] }},
		{"coverage", func(_ *VerificationRouteRequest, p *RoutePlan) { p.ExtractionCoverage.Status = DeclaredIncomplete }},
		{"policy_same_version_different_params", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Context.Policy.Budget.TotalMS = 10000 }},
		{"required_nil", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].RequiredMethods = nil }},
		{"optional_nil", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].OptionalMethods = nil }},
		{"unknown_method", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].RequiredMethods = []VerificationMethod{"clarification"}
		}},
		{"duplicate_method", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].RequiredMethods = []VerificationMethod{MethodPreliminary, MethodPreliminary}
		}},
		{"method_intersection", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].OptionalMethods = []VerificationMethod{MethodPreliminary}
		}},
		{"method_order", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].RequiredMethods = []VerificationMethod{MethodRAG, MethodRule}
		}},
		{"no_method_planned", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].RequiredMethods = []VerificationMethod{} }},
		{"rules_nil", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Rules = nil }},
		{"unchecked_rule", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].RequiredMethods = []VerificationMethod{MethodRule}
		}},
		{"rogue_coverage", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].RuleCoverage = CoverageFull }},
		{"query_without_rag", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].QueryPlanKey = "synthetic-template" }},
		{"invalid_disposition", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Disposition = "verified" }},
		{"invalid_reason", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Reason = "final_incorrect" }},
		{"invalid_clarification", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Clarification = "" }},
		{"false_exclusion", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].Disposition = RouteExcluded
			p.Claims[0].Reason = ReasonNonAssertion
			p.Claims[0].RequiredMethods = []VerificationMethod{}
		}},
		{"blocked_execution", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Disposition = RouteBlocked }},
		{"deferred_wrong_reason", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Disposition = RouteDeferred }},
		{"false_fact_charge", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Demand.FactUnits = 1 }},
		{"negative_demand", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Demand.SelectCalls = -1 }},
		{"unknown_risk", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Risk.Flags = []RiskFlag{"bad"} }},
		{"risk_nil", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Risk.Flags = nil }},
		{"duplicate_risk", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].Risk.Flags = []RiskFlag{RiskCoreFormula, RiskCoreFormula}
		}},
		{"risk_order", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].Risk.Flags = []RiskFlag{RiskVersionSensitive, RiskCoreFormula}
		}},
		{"incorrect_flag_without_incorrect", func(_ *VerificationRouteRequest, p *RoutePlan) { p.Claims[0].Risk.Flags = []RiskFlag{RiskLLMIncorrect} }},
		{"conflict_without_trusted_source", func(_ *VerificationRouteRequest, p *RoutePlan) {
			p.Claims[0].Risk.Flags = []RiskFlag{RiskMethodConflict}
			p.Claims[0].Risk.ConflictRef = "fabricated"
		}},
		{"nil_batches", func(_ *VerificationRouteRequest, p *RoutePlan) { p.EvidenceBatches = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := routingFixture(t, 2)
			tc.mutate(&r, &p)
			before := routingClone(t, p)
			if err := p.Validate(routingAnswer, r); err == nil {
				t.Fatal("invalid plan accepted")
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatal("invalid plan was repaired/mutated")
			}
		})
	}
}

func TestRoutingInvalidSourcesAndMetadata(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*VerificationRouteRequest)
	}{
		{"schema", func(r *VerificationRouteRequest) { r.SchemaVersion = "" }},
		{"source_hash", func(r *VerificationRouteRequest) { r.ExtractionContentHash = "" }},
		{"answer_hash", func(r *VerificationRouteRequest) { r.Extraction.InputRef.AnswerHash = strings.Repeat("0", 64) }},
		{"model_claim_tampering", func(r *VerificationRouteRequest) { r.Extraction.Entries[0].Preliminary.Reason = "changed" }},
		{"policy_version", func(r *VerificationRouteRequest) { r.Context.Policy.Version = "unknown/v1" }},
		{"source_ref", func(r *VerificationRouteRequest) { r.Context.Topic.SourceRef = "" }},
		{"snapshot_id", func(r *VerificationRouteRequest) { r.Context.Topic.SnapshotID = "" }},
		{"candidate_as_trusted", func(r *VerificationRouteRequest) { r.Context.Topic.Variant.Text = "LLM候选标准" }},
		{"confirmation", func(r *VerificationRouteRequest) { r.Context.Topic.Topic.Status = "" }},
		{"utf8", func(r *VerificationRouteRequest) { r.Context.Topic.Topic.Text = string([]byte{0xff}) }},
		{"text_capacity", func(r *VerificationRouteRequest) { r.Context.Topic.Topic.Text = strings.Repeat("a", MaxTextBytes+1) }},
		{"id_capacity", func(r *VerificationRouteRequest) {
			r.Context.Topic.SnapshotID = strings.Repeat("a", MaxIdentifierBytes+1)
		}},
		{"prerequisites_nil", func(r *VerificationRouteRequest) { r.Context.Topic.Prerequisites.Texts = nil }},
		{"prerequisites_unconfirmed", func(r *VerificationRouteRequest) { r.Context.Topic.Prerequisites.Texts = []string{"claimed"} }},
		{"prerequisites_duplicate", func(r *VerificationRouteRequest) {
			r.Context.Topic.Prerequisites = TrustedPrerequisites{Confirmed, []string{"x", "x"}}
		}},
		{"prerequisites_capacity", func(r *VerificationRouteRequest) {
			r.Context.Topic.Prerequisites = TrustedPrerequisites{Confirmed, make([]string, MaxConditions+1)}
		}},
		{"catalog_nil", func(r *VerificationRouteRequest) { r.Context.Rules.Checks = nil }},
		{"catalog_capacity", func(r *VerificationRouteRequest) {
			r.Context.Rules.Checks = make([]RuleApplicability, MaxRoutingRuleChecks+1)
		}},
		{"foreign_charge", func(r *VerificationRouteRequest) {
			r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: "claim_" + strings.Repeat("0", 64)}}
		}},
		{"conflicts_nil", func(r *VerificationRouteRequest) { r.Context.Conflicts = nil }},
		{"foreign_conflict", func(r *VerificationRouteRequest) {
			r.Context.Conflicts = []TrustedConflict{{"claim_" + strings.Repeat("0", 64), "synthetic-check"}}
		}},
		{"knowledge_zero", func(r *VerificationRouteRequest) { r.Context.Knowledge = PublicKnowledgeAvailability{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := routingFixture(t, 1)
			tc.mutate(&r)
			if err := r.Validate(routingAnswer); err == nil {
				t.Fatal("invalid routing source accepted")
			}
		})
	}
	r, p := routingFixture(t, 1)
	if err := p.Validate(routingAnswer+"changed", r); err == nil {
		t.Fatal("changed raw answer accepted")
	}
	routingAddRule(t, &r, &p, 0, CoverageFull)
	r.Context.Rules.Checks[0].ClaimID = "claim_" + strings.Repeat("0", 64)
	if err := r.Validate(routingAnswer); err == nil {
		t.Fatal("foreign rule accepted")
	}
}

func TestRoutingRuleRAGCombinationFailures(t *testing.T) {
	for _, name := range []string{"partial_as_full", "not_applicable", "not_checked", "ambiguous", "private", "non_assertion", "knowledge_unavailable", "missing_query", "executable_query", "unbound_rule", "missing_batch", "foreign_batch", "duplicate_batch_claim", "duplicate_batch_id", "too_many_batches", "false_budget_deferral", "no_time", "per_claim_rule", "per_claim_select"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 1)
			routingAddRule(t, &r, &p, 0, CoveragePartial)
			routingAddRAG(&p, 0)
			routingBatch(&p, "batch-1", 0)
			switch name {
			case "partial_as_full":
				p.Claims[0].RuleCoverage = CoverageFull
			case "not_applicable":
				r.Context.Rules.Checks[0].Status = RuleNotApplicable
				r.Context.Rules.Checks[0].Prerequisites = PrerequisitesNotSatisfied
				r.Context.Rules.Checks[0].Coverage = CoverageNone
				p.Context = routingClone(t, r.Context)
			case "not_checked":
				c := &r.Context.Rules.Checks[0]
				c.Status = RuleNotChecked
				c.Prerequisites = PrerequisitesNotChecked
				c.Coverage = CoverageNone
				c.CheckRef = ""
				p.Context = routingClone(t, r.Context)
			case "ambiguous":
				r.Context.Rules.Checks[0].Status = RuleAmbiguous
				r.Context.Rules.Checks[0].Prerequisites = PrerequisitesAmbiguous
				p.Context = routingClone(t, r.Context)
			case "private", "non_assertion":
				r2, _ := routingFixture(t, 1)
				if name == "private" {
					r2.Extraction.Entries[0].Claim.PublicCheckability = PrivateProject
				} else {
					r2.Extraction.Entries[0].Claim.SpeechAct = Opinion
				}
				routingRebind(t, &r2)
				r = r2
				p = routingPlan(t, r)
				routingAddRAG(&p, 0)
				routingBatch(&p, "batch-1", 0)
			case "knowledge_unavailable":
				r.Context.Knowledge.Status = KnowledgeUnavailable
				p.Context = routingClone(t, r.Context)
			case "missing_query":
				p.Claims[0].QueryPlanKey = ""
			case "executable_query":
				p.Claims[0].QueryPlanKey = "collection/path where x > 1"
			case "unbound_rule":
				p.Claims[0].Rules[0].RuleVersion = "v2"
			case "missing_batch":
				p.EvidenceBatches = []EvidenceBatchDemand{}
			case "foreign_batch":
				p.EvidenceBatches[0].ClaimIDs = []string{"claim_" + strings.Repeat("0", 64)}
			case "duplicate_batch_claim":
				p.EvidenceBatches[0].ClaimIDs = append(p.EvidenceBatches[0].ClaimIDs, p.Claims[0].ClaimID)
			case "duplicate_batch_id":
				routingBatch(&p, "batch-1", 0)
			case "too_many_batches":
				routingBatch(&p, "batch-2", 0)
				routingBatch(&p, "batch-3", 0)
			case "false_budget_deferral":
				p.Claims[0].Disposition = RouteDeferred
				p.Claims[0].Reason = ReasonBudgetExhausted
			case "no_time":
				r.Context.Budget.RemainingMS = 0
				p.Context = routingClone(t, r.Context)
			case "per_claim_rule":
				p.Claims[0].Demand.RuleCalls = 2
			case "per_claim_select":
				p.Claims[0].Demand.SelectCalls = 3
			}
			if err := p.Validate(routingAnswer, r); err == nil {
				t.Fatal("invalid method combination accepted")
			}
		})
	}
}

func TestRoutingPolicyAndBudgetBoundaries(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	for _, tc := range []struct {
		name   string
		change func(*PolicyBudget)
	}{
		{"negative", func(b *PolicyBudget) { b.MaxFurtherFacts = -1 }},
		{"fact_cap", func(b *PolicyBudget) { b.MaxFurtherFacts = 7 }},
		{"select_cap", func(b *PolicyBudget) { b.MaxSelectCalls = 5 }},
		{"followup_cap", func(b *PolicyBudget) { b.MaxFollowupSelects = 3 }},
		{"followups_in_select", func(b *PolicyBudget) {
			b.MaxSelectCalls = 1
			b.MaxSelectsPerClaim = 1
			b.MaxEvidenceBatches = 1
			b.MaxLLMCalls = 2
			b.ConcurrentSelects = 1
		}},
		{"rules_per_claim", func(b *PolicyBudget) { b.MaxRulesPerClaim = 2 }},
		{"selects_per_claim", func(b *PolicyBudget) { b.MaxSelectsPerClaim = 3 }},
		{"batch_cap", func(b *PolicyBudget) { b.MaxEvidenceBatches = 3 }},
		{"batch_size", func(b *PolicyBudget) { b.MaxClaimsPerBatch = 4 }},
		{"llm_relation", func(b *PolicyBudget) { b.MaxLLMCalls = 2 }},
		{"extraction_twice", func(b *PolicyBudget) { b.MaxExtractionCalls = 2 }},
		{"total_time", func(b *PolicyBudget) { b.TotalMS = 0 }},
		{"stage_time", func(b *PolicyBudget) { b.SelectMS = -1 }},
		{"stage_beyond_total", func(b *PolicyBudget) { b.TotalMS = 1000 }},
		{"concurrency", func(b *PolicyBudget) { b.ConcurrentSelects = 3 }},
		{"zero_concurrency", func(b *PolicyBudget) { b.ConcurrentEvidenceBatches = 0 }},
		{"overflow_counts", func(b *PolicyBudget) { b.MaxFurtherFacts = maxInt; b.MaxRulesPerClaim = maxInt; b.MaxLLMCalls = maxInt }},
		{"overflow_time", func(b *PolicyBudget) { b.TotalMS = maxInt }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := DefaultRoutingPolicy()
			tc.change(&p.Budget)
			if err := p.Validate(); err == nil {
				t.Fatal("invalid policy accepted")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*BudgetSnapshot)
	}{
		{"negative_calls", func(s *BudgetSnapshot) { s.Facts[0].RuleCalls = -1 }},
		{"over_rule", func(s *BudgetSnapshot) { s.Facts[0].RuleCalls = 2 }},
		{"over_select", func(s *BudgetSnapshot) { s.Facts[0].SelectCalls = 3 }},
		{"followup_without_initial", func(s *BudgetSnapshot) { s.Facts[0].SelectCalls = 1; s.Facts[0].FollowupSelects = 1 }},
		{"duplicate_fact", func(s *BudgetSnapshot) { s.Facts = append(s.Facts, s.Facts[0]) }},
		{"zero_extraction", func(s *BudgetSnapshot) { s.ChargedExtractionCalls = 0 }},
		{"llm_mismatch", func(s *BudgetSnapshot) { s.ChargedLLMCalls = 2 }},
		{"over_batches", func(s *BudgetSnapshot) { s.ChargedEvidenceBatches = 3 }},
		{"negative_time", func(s *BudgetSnapshot) { s.RemainingMS = -1 }},
		{"overflow", func(s *BudgetSnapshot) { s.Facts[0].SelectCalls = maxInt }},
	} {
		t.Run("snapshot_"+tc.name, func(t *testing.T) {
			r, _ := routingFixture(t, 1)
			s := r.Context.Budget
			s.Facts = []FactBudgetCharge{{ClaimID: r.Extraction.Entries[0].Claim.ClaimID}}
			tc.change(&s)
			if err := s.Validate(r.Context.Policy); err == nil {
				t.Fatal("invalid snapshot accepted")
			}
		})
	}
	// All exhausted resources are valid state; deferral is not an execution error.
	r, p := routingFixture(t, 6)
	s := &r.Context.Budget
	s.ChargedEvidenceBatches = 2
	s.ChargedLLMCalls = 3
	s.RemainingMS = 0
	for i, e := range r.Extraction.Entries {
		charge := FactBudgetCharge{ClaimID: e.Claim.ClaimID, RuleCalls: 1}
		if i < 2 {
			charge.SelectCalls = 2
			charge.FollowupSelects = 1
		}
		s.Facts = append(s.Facts, charge)
		p.Claims[i].Disposition = RouteDeferred
		p.Claims[i].Reason = ReasonBudgetExhausted
	}
	p.Context = routingClone(t, r.Context)
	requireRoutingValid(t, r, p)
}

func TestRoutingRoundBudgetAndBatches(t *testing.T) {
	r, p := routingFixture(t, 3)
	for i := 0; i < 3; i++ {
		routingAddRAG(&p, i)
	}
	routingBatch(&p, "one-batch", 0, 1, 2)
	requireRoutingValid(t, r, p)
	if len(p.EvidenceBatches) != 1 || r.Context.Budget.ChargedLLMCalls != 1 {
		t.Fatal("three facts incorrectly cost three new LLM calls")
	}
	// A charged first Select plus a pending followup: reuse the fact unit once,
	// but charge the followup as a real additional Select attempt.
	r, p = routingFixture(t, 1)
	r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: p.Claims[0].ClaimID, SelectCalls: 1}}
	p.Context = routingClone(t, r.Context)
	routingAddRAG(&p, 0)
	p.Claims[0].Demand.FactUnits = 0
	p.Claims[0].Demand.FollowupSelects = 1
	routingBatch(&p, "followup-batch", 0)
	requireRoutingValid(t, r, p)
	p.Claims[0].Demand.FactUnits = 1
	if err := p.Validate(routingAnswer, r); err == nil {
		t.Fatal("charged fact counted twice")
	}
	for _, name := range []string{"seven_facts", "five_selects", "batch_four_facts", "three_batches", "spent_llm", "spent_selects"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 4)
			switch name {
			case "seven_facts":
				r, p = routingFixture(t, 7)
				for i := 0; i < 6; i++ {
					routingAddRule(t, &r, &p, i, CoverageFull)
				}
				routingAddRAG(&p, 6)
				routingBatch(&p, "batch-1", 6)
			case "five_selects":
				for i := 0; i < 3; i++ {
					routingAddRAG(&p, i)
				}
				p.Claims[0].Demand.SelectCalls = 2
				p.Claims[0].Demand.FollowupSelects = 1
				p.Claims[1].Demand.SelectCalls = 2
				p.Claims[1].Demand.FollowupSelects = 1
				routingBatch(&p, "batch-1", 0, 1, 2)
			case "batch_four_facts":
				for i := 0; i < 4; i++ {
					routingAddRAG(&p, i)
				}
				routingBatch(&p, "batch-1", 0, 1, 2, 3)
			case "three_batches":
				routingAddRAG(&p, 0)
				routingBatch(&p, "batch-1", 0)
				routingBatch(&p, "batch-2", 0)
				routingBatch(&p, "batch-3", 0)
			case "spent_llm":
				r.Context.Budget.ChargedEvidenceBatches = 2
				r.Context.Budget.ChargedLLMCalls = 3
				p.Context = routingClone(t, r.Context)
				routingAddRAG(&p, 0)
				routingBatch(&p, "batch-1", 0)
			case "spent_selects":
				for i := 0; i < 2; i++ {
					r.Context.Budget.Facts = append(r.Context.Budget.Facts, FactBudgetCharge{ClaimID: p.Claims[i].ClaimID, SelectCalls: 2, FollowupSelects: 1})
				}
				p.Context = routingClone(t, r.Context)
				routingAddRAG(&p, 2)
				routingBatch(&p, "batch-1", 2)
			}
			if err := p.Validate(routingAnswer, r); err == nil {
				t.Fatal("round budget exceeded")
			}
		})
	}
}

func TestRoutingEmptyAndIncomplete(t *testing.T) {
	for _, status := range []CoverageStatus{NoCheckableClaims, DeclaredIncomplete} {
		r, p := routingFixture(t, 0)
		r.Extraction.Coverage.Status = status
		routingRebind(t, &r)
		p = routingPlan(t, r)
		requireRoutingValid(t, r, p)
		if p.Claims == nil || len(p.Claims) != 0 || p.ExtractionCoverage.Status != status {
			t.Fatal("zero-fact plan semantics")
		}
	}
	r, p := routingFixture(t, 2)
	r.Extraction.Coverage.Status = DeclaredIncomplete
	routingRebind(t, &r)
	p = routingPlan(t, r)
	requireRoutingValid(t, r, p)
	if p.ExtractionCoverage.Status != DeclaredIncomplete {
		t.Fatal("partial extraction became complete")
	}
}

func TestRoutingMetadataSetAndZeroInvariants(t *testing.T) {
	for _, name := range []string{"duplicate_rule", "mixed_rule_version", "duplicate_conflict", "conflict_bad_ref", "optional_duplicate", "knowledge_unchecked_reference", "empty_confirmed_text", "invalid_prerequisite_status", "upgrade_utf8", "upgrade_capacity"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 1)
			routingAddRule(t, &r, &p, 0, CoverageFull)
			switch name {
			case "duplicate_rule":
				r.Context.Rules.Checks = append(r.Context.Rules.Checks, r.Context.Rules.Checks[0])
				p.Context = routingClone(t, r.Context)
			case "mixed_rule_version":
				other := r.Context.Rules.Checks[0]
				other.Rule.RuleVersion = "v2"
				r.Context.Rules.Checks = append(r.Context.Rules.Checks, other)
				p.Context = routingClone(t, r.Context)
			case "duplicate_conflict":
				r.Context.Conflicts = []TrustedConflict{{p.Claims[0].ClaimID, "synthetic-proof"}, {p.Claims[0].ClaimID, "synthetic-proof"}}
				p.Context = routingClone(t, r.Context)
			case "conflict_bad_ref":
				r.Context.Conflicts = []TrustedConflict{{p.Claims[0].ClaimID, "not a token"}}
				p.Context = routingClone(t, r.Context)
			case "optional_duplicate":
				p.Claims[0].OptionalMethods = []VerificationMethod{MethodRAG, MethodRAG}
			case "knowledge_unchecked_reference":
				r.Context.Knowledge.Status = KnowledgeNotChecked
				p.Context = routingClone(t, r.Context)
			case "empty_confirmed_text":
				r.Context.Topic.Topic.Text = ""
				p.Context = routingClone(t, r.Context)
			case "invalid_prerequisite_status":
				r.Context.Topic.Prerequisites.Status = ""
				p.Context = routingClone(t, r.Context)
			case "upgrade_utf8", "upgrade_capacity":
				r2, _ := routingFixture(t, 1)
				r2.Extraction.Entries[0].Claim.Criticality = Secondary
				routingRebind(t, &r2)
				r = r2
				p = routingPlan(t, r)
				p.Claims[0].Risk.EffectiveCriticality = Core
				p.Claims[0].Risk.UpgradeReason = string([]byte{0xff})
				if name == "upgrade_capacity" {
					p.Claims[0].Risk.UpgradeReason = strings.Repeat("a", MaxTextBytes+1)
				}
			}
			if err := p.Validate(routingAnswer, r); err == nil {
				t.Fatal("invalid metadata/collection accepted")
			}
		})
	}
	r, p := routingFixture(t, 1)
	r.Context.Topic.Prerequisites = TrustedPrerequisites{Confirmed, []string{}}
	p.Context = routingClone(t, r.Context)
	requireRoutingValid(t, r, p)
	// Tightening all external-method budgets to zero is a legitimate policy,
	// not an unspecified default and not a request to refund extraction.
	policy := DefaultRoutingPolicy()
	b := &policy.Budget
	b.MaxFurtherFacts = 0
	b.MaxRuleCalls = 0
	b.MaxSelectCalls = 0
	b.MaxFollowupSelects = 0
	b.MaxSelectsPerClaim = 0
	b.MaxEvidenceBatches = 0
	b.MaxLLMCalls = 1
	b.ConcurrentSelects = 0
	b.ConcurrentEvidenceBatches = 0
	if err := policy.Validate(); err != nil {
		t.Fatal("zero external budget", err)
	}
	r.Context.Policy = policy
	r.Context.Budget.RemainingMS = 0
	p = routingPlan(t, r)
	requireRoutingValid(t, r, p)
	if err := (RoutePlan{}).Validate(routingAnswer, r); err == nil {
		t.Fatal("zero plan accepted")
	}
	if err := (VerificationRouteRequest{}).Validate(routingAnswer); err == nil {
		t.Fatal("zero request accepted")
	}
}

// Regression tests for Stage5.3.1-R1. Only cumulative states have exactly one
// initial Select; a pending demand may consist entirely of a followup.
func TestRoutingR1DuplicateInitialReproduction(t *testing.T) {
	t.Run("snapshot_two_initials", func(t *testing.T) {
		r, _ := routingFixture(t, 1)
		r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: r.Extraction.Entries[0].Claim.ClaimID, SelectCalls: 2}}
		if err := r.Context.Budget.Validate(r.Context.Policy); err == nil {
			t.Fatal("BUG reproduced: BudgetSnapshot accepted selects=2 followups=0")
		}
	})
	for _, name := range []string{"existing_initial_plus_new_initial", "no_followup_budget_bypass", "first_plan_two_initials"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 1)
			if name == "existing_initial_plus_new_initial" {
				r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: p.Claims[0].ClaimID, SelectCalls: 1}}
			}
			if name == "no_followup_budget_bypass" {
				r.Context.Policy.Budget.MaxFollowupSelects = 0
			}
			p.Context = routingClone(t, r.Context)
			routingAddRAG(&p, 0)
			routingBatch(&p, "r1-repro-batch", 0)
			if name == "existing_initial_plus_new_initial" {
				p.Claims[0].Demand.FactUnits = 0
			} else {
				p.Claims[0].Demand.SelectCalls = 2
			}
			if err := r.Validate(routingAnswer); err != nil {
				t.Fatal("invalid reproduction source", err)
			}
			if err := p.Validate(routingAnswer, r); err == nil {
				t.Fatalf("BUG reproduced: %s accepted cumulative selects=2 followups=0 (followup cap=%d)", name, r.Context.Policy.Budget.MaxFollowupSelects)
			}
		})
	}
}

func TestRoutingR1CumulativeSelectStates(t *testing.T) {
	for _, tc := range []struct {
		name               string
		selects, followups int
		valid              bool
	}{
		{"0_0", 0, 0, true}, {"0_1", 0, 1, false}, {"0_2", 0, 2, false},
		{"1_0", 1, 0, true}, {"1_1", 1, 1, false}, {"1_2", 1, 2, false},
		{"2_0", 2, 0, false}, {"2_1", 2, 1, true}, {"2_2", 2, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := routingFixture(t, 1)
			b := r.Context.Policy.Budget
			if err := validateRoutingCalls(0, tc.selects, tc.followups, b); (err == nil) != tc.valid {
				t.Fatalf("cumulative (%d,%d): %v; valid=%v", tc.selects, tc.followups, err, tc.valid)
			}
			r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: r.Extraction.Entries[0].Claim.ClaimID, SelectCalls: tc.selects, FollowupSelects: tc.followups}}
			if err := r.Context.Budget.Validate(r.Context.Policy); (err == nil) != tc.valid {
				t.Fatalf("snapshot (%d,%d): %v; valid=%v", tc.selects, tc.followups, err, tc.valid)
			}
		})
	}
	for _, tc := range []struct {
		name               string
		selects, followups int
		perClaim           int
		valid              bool
	}{
		{"no_followup_first", 1, 0, 2, true}, {"no_followup_two_initials", 2, 0, 2, false}, {"no_followup_pair", 2, 1, 2, false},
		{"one_select_first", 1, 0, 1, true}, {"one_select_pair", 2, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := routingFixture(t, 1)
			r.Context.Policy.Budget.MaxFollowupSelects = 0
			r.Context.Policy.Budget.MaxSelectsPerClaim = tc.perClaim
			if err := r.Context.Policy.Validate(); err != nil {
				t.Fatal("invalid tightened policy", err)
			}
			r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: r.Extraction.Entries[0].Claim.ClaimID, SelectCalls: tc.selects, FollowupSelects: tc.followups}}
			if err := r.Context.Budget.Validate(r.Context.Policy); (err == nil) != tc.valid {
				t.Fatal("tightened snapshot", err, tc.valid)
			}
		})
	}
}

func TestRoutingR1IncrementalDemandMerge(t *testing.T) {
	for _, tc := range []struct {
		name                                           string
		oldSelect, oldFollowup, newSelect, newFollowup int
		valid                                          bool
	}{
		{"none_plus_first", 0, 0, 1, 0, true},
		{"none_plus_first_and_followup", 0, 0, 2, 1, true},
		{"none_plus_two_initials", 0, 0, 2, 0, false},
		{"none_plus_followup_only", 0, 0, 1, 1, false},
		{"first_plus_another_first", 1, 0, 1, 0, false},
		{"first_plus_followup", 1, 0, 1, 1, true},
		{"full_plus_first", 2, 1, 1, 0, false},
		{"full_plus_followup", 2, 1, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := routingFixture(t, 1)
			if tc.oldSelect > 0 {
				r.Context.Budget.Facts = []FactBudgetCharge{{ClaimID: p.Claims[0].ClaimID, SelectCalls: tc.oldSelect, FollowupSelects: tc.oldFollowup}}
			}
			p.Context = routingClone(t, r.Context)
			routingAddRAG(&p, 0)
			routingBatch(&p, "r1-merge-batch", 0)
			p.Claims[0].Demand.SelectCalls = tc.newSelect
			p.Claims[0].Demand.FollowupSelects = tc.newFollowup
			if tc.oldSelect > 0 {
				p.Claims[0].Demand.FactUnits = 0
			}
			// Every delta in this table is independently within numerical bounds.
			// Cumulative history, not Demand.Validate, rejects the invalid totals.
			if err := p.Claims[0].Demand.Validate(r.Context.Policy); err != nil {
				t.Fatal("standalone incremental demand was overconstrained", err)
			}
			if err := r.Validate(routingAnswer); err != nil {
				t.Fatal("invalid history fixture", err)
			}
			if err := p.Claims[0].Validate(r.Extraction.Entries[0], r.Context); (err == nil) != tc.valid {
				t.Fatal("item merge", err, tc.valid)
			}
			if err := p.Validate(routingAnswer, r); (err == nil) != tc.valid {
				t.Fatal("round merge", err, tc.valid)
			}
		})
	}
}

func TestRoutingR1RoundCompatibility(t *testing.T) {
	for _, name := range []string{"distinct_initials_one_batch", "two_first_followup_pairs", "rule_and_rag_one_fact", "select_total_five", "followup_total_three", "tightened_followup_total"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 3)
			if name == "rule_and_rag_one_fact" {
				r, p = routingFixture(t, 1)
				routingAddRule(t, &r, &p, 0, CoverageFull)
			}
			if name == "tightened_followup_total" {
				r.Context.Policy.Budget.MaxFollowupSelects = 1
				p.Context = routingClone(t, r.Context)
			}
			count := 3
			if name == "rule_and_rag_one_fact" {
				count = 1
			}
			if name == "two_first_followup_pairs" || name == "tightened_followup_total" {
				count = 2
			}
			indexes := []int{}
			for i := 0; i < count; i++ {
				routingAddRAG(&p, i)
				indexes = append(indexes, i)
				if name == "two_first_followup_pairs" || name == "tightened_followup_total" || name == "followup_total_three" || (name == "select_total_five" && i < 2) {
					p.Claims[i].Demand.SelectCalls = 2
					p.Claims[i].Demand.FollowupSelects = 1
				}
			}
			routingBatch(&p, "r1-shared-batch", indexes...)
			before, err := CanonicalEncode(routingAnswer, r.Extraction)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{}
			for _, entry := range r.Extraction.Entries {
				ids = append(ids, entry.Claim.ClaimID)
			}
			for i, item := range p.Claims {
				if err := item.Validate(r.Extraction.Entries[i], r.Context); err != nil {
					t.Fatal("expected legal per-fact cumulative counts", err)
				}
			}
			valid := name == "distinct_initials_one_batch" || name == "two_first_followup_pairs" || name == "rule_and_rag_one_fact"
			if err := p.Validate(routingAnswer, r); (err == nil) != valid {
				t.Fatal("round budget compatibility", err, valid)
			}
			if len(p.EvidenceBatches) != 1 || r.Context.Budget.ChargedLLMCalls != 1 {
				t.Fatal("batch model accounting changed")
			}
			if name == "rule_and_rag_one_fact" && p.Claims[0].Demand.FactUnits != 1 {
				t.Fatal("Rule+RAG charged two fact units")
			}
			if name == "two_first_followup_pairs" && (p.Claims[0].Demand.SelectCalls+p.Claims[1].Demand.SelectCalls != 4 || p.Claims[0].Demand.FollowupSelects+p.Claims[1].Demand.FollowupSelects != 2) {
				t.Fatal("followups no longer included in Select total")
			}
			after, err := CanonicalEncode(routingAnswer, r.Extraction)
			if err != nil || string(before) != string(after) {
				t.Fatal("source extraction changed", err)
			}
			hash, err := ContentHash(routingAnswer, r.Extraction)
			if err != nil || hash != r.ExtractionContentHash {
				t.Fatal("source content hash changed", err)
			}
			for i, entry := range r.Extraction.Entries {
				if ids[i] != entry.Claim.ClaimID {
					t.Fatal("source ClaimID changed")
				}
			}
		})
	}
}
