package factverification

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// All topic, rule and availability references below are synthetic metadata.
// No production rule registration, published generation or evidence is created.
const routingAnswer = "人工技术事实：Attention、LoRA、向量相似度与Go版本。"

func routingClone[T any](t *testing.T, value T) T {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
func routingRebind(t *testing.T, r *VerificationRouteRequest) {
	t.Helper()
	for i := range r.Extraction.Entries {
		id, err := GenerateClaimID(routingAnswer, r.Extraction.Entries[i].Claim)
		if err != nil {
			t.Fatal(err)
		}
		r.Extraction.Entries[i].Claim.ClaimID = id
	}
	h, err := ContentHash(routingAnswer, r.Extraction)
	if err != nil {
		t.Fatal(err)
	}
	r.ExtractionContentHash = h
}
func routingPlan(t *testing.T, r VerificationRouteRequest) RoutePlan {
	t.Helper()
	p := RoutePlan{SchemaVersion: RoutingSchemaV1, InputRef: r.Extraction.InputRef, ExtractionContentHash: r.ExtractionContentHash, ExtractionCoverage: r.Extraction.Coverage, Context: routingClone(t, r.Context), Claims: []ClaimRoutePlan{}, EvidenceBatches: []EvidenceBatchDemand{}}
	for _, e := range r.Extraction.Entries {
		p.Claims = append(p.Claims, ClaimRoutePlan{ClaimID: e.Claim.ClaimID, Ordinal: e.Claim.Ordinal, Priority: 0, Risk: RiskAssessment{EffectiveCriticality: e.Claim.Criticality, Flags: []RiskFlag{}}, Disposition: RoutePlanned, Reason: ReasonPreliminaryOnly, RequiredMethods: []VerificationMethod{MethodPreliminary}, OptionalMethods: []VerificationMethod{}, Rules: []RuleReference{}, RuleCoverage: CoverageNone, Clarification: ClarifyNone})
	}
	return p
}
func routingFixture(t *testing.T, n int) (VerificationRouteRequest, RoutePlan) {
	t.Helper()
	e := fixture(t, routingAnswer)
	base := e.Entries[0]
	e.Entries = []ExtractionEntry{}
	for i := 0; i < n; i++ {
		entry := routingClone(t, base)
		entry.Claim.Ordinal = i
		entry.Claim.ClaimText = fmt.Sprintf("人工候选事实%d", i)
		e.Entries = append(e.Entries, entry)
	}
	if n == 0 {
		e.Coverage.Status = NoCheckableClaims
	}
	r := VerificationRouteRequest{SchemaVersion: RoutingSchemaV1, Extraction: e, Context: RoutingContext{
		Policy: DefaultRoutingPolicy(), Topic: TrustedTopicContext{SnapshotID: "synthetic-topic/v1", SourceRef: "synthetic-server-meta", Topic: TrustedText{Confirmed, "人工技术主题"}, Variant: TrustedText{Unconfirmed, ""}, Version: TrustedText{Unconfirmed, ""}, Prerequisites: TrustedPrerequisites{Unconfirmed, []string{}}},
		Rules: RuleCatalogView{SnapshotID: "synthetic-catalog/v1", Checks: []RuleApplicability{}}, Knowledge: PublicKnowledgeAvailability{KnowledgeAvailable, "synthetic-availability/v1"}, Budget: BudgetSnapshot{Facts: []FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000}, Conflicts: []TrustedConflict{},
	}}
	routingRebind(t, &r)
	return r, routingPlan(t, r)
}
func routingAddRule(t *testing.T, r *VerificationRouteRequest, p *RoutePlan, index int, coverage RuleCoverage) {
	t.Helper()
	item := &p.Claims[index]
	ref := RuleReference{fmt.Sprintf("synthetic-rule-%d", index), "v1"}
	r.Context.Rules.Checks = append(r.Context.Rules.Checks, RuleApplicability{Rule: ref, ClaimID: item.ClaimID, Status: RuleApplicable, Prerequisites: PrerequisitesSatisfied, Coverage: coverage, CheckError: RuleCheckOK, CheckRef: "synthetic-check/v1"})
	p.Context = routingClone(t, r.Context)
	item.RequiredMethods = []VerificationMethod{MethodRule}
	item.Rules = []RuleReference{ref}
	item.RuleCoverage = coverage
	item.Reason = ReasonRuleApplicable
	if coverage == CoveragePartial {
		item.Reason = ReasonRulePartial
	}
	item.Demand = BudgetDemand{FactUnits: 1, RuleCalls: 1}
}
func routingAddRAG(p *RoutePlan, index int) {
	item := &p.Claims[index]
	if item.Demand.RuleCalls == 0 {
		item.RequiredMethods = []VerificationMethod{MethodRAG}
		item.Reason = ReasonExternalEvidence
	} else {
		item.RequiredMethods = append(item.RequiredMethods, MethodRAG)
	}
	item.QueryPlanKey = "synthetic-template-v1"
	item.Demand.FactUnits = 1
	item.Demand.SelectCalls = 1
}
func routingBatch(p *RoutePlan, id string, indexes ...int) {
	b := EvidenceBatchDemand{BatchID: id, ClaimIDs: []string{}}
	for _, i := range indexes {
		b.ClaimIDs = append(b.ClaimIDs, p.Claims[i].ClaimID)
	}
	p.EvidenceBatches = append(p.EvidenceBatches, b)
}
func requireRoutingValid(t *testing.T, r VerificationRouteRequest, p RoutePlan) {
	t.Helper()
	if err := r.Validate(routingAnswer); err != nil {
		t.Fatal("request", err)
	}
	if err := p.Validate(routingAnswer, r); err != nil {
		t.Fatal("plan", err)
	}
}

func TestRoutingFrozenProtocol(t *testing.T) {
	if RoutingSchemaV1 != "fact-verification-route/v1" || RoutingPolicyV1 != "fact-verification-routing/v1" || RoutingSchemaV1 == SchemaV1 || RoutingPolicyV1 == RoutingSchemaV1 {
		t.Fatal("version domains changed")
	}
	groups := []struct{ got, want string }{
		{string(MethodPreliminary) + "," + string(MethodRule) + "," + string(MethodRAG), "llm_preliminary,rule,rag"},
		{string(RoutePlanned) + "," + string(RouteExcluded) + "," + string(RouteBlocked) + "," + string(RouteDeferred), "planned,excluded,blocked,deferred"},
		{string(RuleNotChecked) + "," + string(RuleApplicable) + "," + string(RuleNotApplicable) + "," + string(RuleAmbiguous), "not_checked,applicable,not_applicable,ambiguous"},
		{string(CoverageNone) + "," + string(CoveragePartial) + "," + string(CoverageFull), "none,partial,full"},
		{string(PrerequisitesNotChecked) + "," + string(PrerequisitesSatisfied) + "," + string(PrerequisitesNotSatisfied) + "," + string(PrerequisitesAmbiguous), "not_checked,satisfied,not_satisfied,ambiguous"},
		{string(KnowledgeNotChecked) + "," + string(KnowledgeAvailable) + "," + string(KnowledgeUnavailable) + "," + string(KnowledgeCheckFailed), "not_checked,available,unavailable,check_failed"},
		{string(RuleCheckOK) + "," + string(RuleCheckFailed), "none,check_failed"},
		{string(Unconfirmed) + "," + string(Confirmed), "unconfirmed,confirmed"},
		{string(ClarifyNone) + "," + string(ClarifyConditions) + "," + string(ClarifyVersion) + "," + string(ClarifyNegation) + "," + string(ClarifyComparison) + "," + string(ClarifyProjectEvidence) + "," + string(ClarifyTopic) + "," + string(ClarifyConflict), "none,conditions,version,negation,comparison,project_evidence,topic,conflict"},
		{string(ReasonNonAssertion) + "," + string(ReasonProjectEvidence) + "," + string(ReasonConditionsMissing) + "," + string(ReasonVersionAmbiguous) + "," + string(ReasonRuleApplicable) + "," + string(ReasonRulePartial) + "," + string(ReasonExternalEvidence) + "," + string(ReasonKnowledgeUnavailable) + "," + string(ReasonKnowledgeNotChecked) + "," + string(ReasonPreliminaryOnly) + "," + string(ReasonConflict) + "," + string(ReasonUnsupportedTopic) + "," + string(ReasonBudgetExhausted), "non_assertion,project_evidence_unavailable,conditions_missing,version_ambiguous,rule_applicable,rule_partial_coverage,external_evidence_required,knowledge_unavailable,knowledge_not_checked,low_risk_preliminary_only,conflict,unsupported_topic,budget_exhausted"},
	}
	for _, g := range groups {
		if g.got != g.want {
			t.Errorf("frozen values %q want %q", g.got, g.want)
		}
	}
	flags := []RiskFlag{RiskCoreDefinition, RiskCoreFormula, RiskKeyPrinciple, RiskComplexity, RiskAPIBehavior, RiskVersionSensitive, RiskConditionsAmbiguous, RiskNegationAmbiguous, RiskComparisonAmbiguous, RiskAbsoluteQuantifier, RiskLLMIncorrect, RiskLLMUnknown, RiskCategoryUnknown, RiskMethodConflict}
	want := strings.Split("core_definition,core_formula,key_principle,complexity,api_behavior,version_sensitive,conditions_ambiguous,negation_ambiguous,comparison_ambiguous,absolute_quantifier,llm_incorrect,llm_unknown,category_unknown,method_conflict", ",")
	for i, f := range flags {
		if string(f) != want[i] || riskRank(f) != i+1 {
			t.Fatal("risk value/order", i, f)
		}
	}
	for i, m := range []VerificationMethod{MethodPreliminary, MethodRule, MethodRAG} {
		if methodRank(m) != i+1 {
			t.Fatal("method order")
		}
	}
	// There is no route codec/hash: this freezes ordinary fixed-struct JSON only.
	const policyJSON = `{"version":"fact-verification-routing/latency-240s-v1","budget":{"max_further_facts":6,"max_rule_calls":6,"max_rules_per_claim":1,"max_select_calls":4,"max_followup_selects":2,"max_selects_per_claim":2,"max_llm_calls":3,"max_extraction_calls":1,"max_evidence_batches":2,"max_claims_per_batch":3,"total_ms":240000,"extraction_ms":120000,"select_ms":60000,"evidence_batch_ms":90000,"concurrent_selects":2,"concurrent_evidence_batches":1}}`
	b, err := json.Marshal(DefaultRoutingPolicy())
	if err != nil || string(b) != policyJSON {
		t.Fatal("policy JSON", string(b), err)
	}
	if err := DefaultRoutingPolicy().Validate(); err != nil {
		t.Fatal(err)
	}
	legacy := DefaultRoutingPolicy()
	legacy.Version = LatencyRoutingPolicyV1
	legacy.Budget.TotalMS = 240000
	legacy.Budget.ExtractionMS = 120000
	if err := legacy.Validate(); err == nil {
		t.Fatal("legacy policy accepted expanded extraction budget")
	}
	legacy.Budget.TotalMS = 180000
	legacy.Budget.ExtractionMS = 60000
	if err := legacy.Validate(); err != nil {
		t.Fatalf("legacy policy rejected after restoring its bounds: %v", err)
	}
}

func TestRoutingImportanceAndSourceUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name                string
		original, effective Criticality
		reason              string
		bad                 bool
	}{
		{"core", Core, Core, "", false}, {"secondary", Secondary, Secondary, "", false}, {"secondary_upgrade", Secondary, Core, "人工可信规则命中", false}, {"unknown_upgrade", CriticalityUnknown, Core, "人工关键主题标记", false},
		{"core_downgrade", Core, Secondary, "", true}, {"core_unknown", Core, CriticalityUnknown, "", true}, {"missing_upgrade_reason", Secondary, Core, "", true}, {"false_upgrade", Core, Core, "伪升级", true}, {"unknown_enum", Core, "bad", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := routingFixture(t, 1)
			r.Extraction.Entries[0].Claim.Criticality = tc.original
			routingRebind(t, &r)
			p := routingPlan(t, r)
			p.Claims[0].Risk.EffectiveCriticality = tc.effective
			p.Claims[0].Risk.UpgradeReason = tc.reason
			before, _ := CanonicalEncode(routingAnswer, r.Extraction)
			id := r.Extraction.Entries[0].Claim.ClaimID
			hash := r.ExtractionContentHash
			err := p.Validate(routingAnswer, r)
			if (err != nil) != tc.bad {
				t.Fatal("importance", err)
			}
			after, _ := CanonicalEncode(routingAnswer, r.Extraction)
			actual, _ := ContentHash(routingAnswer, r.Extraction)
			if !bytes.Equal(before, after) || id != r.Extraction.Entries[0].Claim.ClaimID || actual != hash || r.Extraction.Entries[0].Preliminary.Severity != SeverityNone {
				t.Fatal("source/severity changed")
			}
		})
	}
}

func TestRoutingMethodCombinationsAndFutureFixtures(t *testing.T) {
	for _, name := range []string{"llm_only", "rule_only", "rag_only", "rule_and_rag", "required_optional", "attention", "lora", "vector", "go_version", "private_project", "non_assertion", "conditions", "version_ambiguous", "knowledge_unavailable", "budget_deferred", "conflict"} {
		t.Run(name, func(t *testing.T) {
			r, p := routingFixture(t, 1)
			// Hand-authored semantics only: no formula is evaluated or verified.
			switch name {
			case "attention":
				r.Extraction.Entries[0].Claim.ClaimText = "标准Attention的缩放分母为sqrt(d_k)"
				r.Extraction.Entries[0].Claim.Formula = "sqrt(d_k)"
			case "lora":
				r.Extraction.Entries[0].Claim.ClaimText = "LoRA两个低秩矩阵的参数量为r(d_in+d_out)"
				r.Extraction.Entries[0].Claim.Formula = "r(d_in+d_out)"
			case "vector":
				r.Extraction.Entries[0].Claim.ClaimText = "向量余弦相似度为点积除以范数乘积"
				r.Extraction.Entries[0].Claim.Formula = "dot(a,b)/(norm(a)*norm(b))"
			}
			if name == "attention" || name == "lora" || name == "vector" {
				routingRebind(t, &r)
				p = routingPlan(t, r)
			}
			switch name {
			case "rule_only", "attention", "lora", "vector":
				routingAddRule(t, &r, &p, 0, CoverageFull)
				p.Claims[0].Risk.Flags = []RiskFlag{RiskCoreFormula}
			case "rag_only", "go_version":
				routingAddRAG(&p, 0)
				routingBatch(&p, "batch-1", 0)
				if name == "go_version" {
					p.Claims[0].Risk.Flags = []RiskFlag{RiskAPIBehavior, RiskVersionSensitive}
					r.Context.Topic.Version = TrustedText{Confirmed, "Go 1.24"}
					p.Context = routingClone(t, r.Context)
				}
			case "rule_and_rag", "required_optional":
				routingAddRule(t, &r, &p, 0, CoveragePartial)
				routingAddRAG(&p, 0)
				routingBatch(&p, "batch-1", 0)
				if name == "required_optional" {
					p.Claims[0].RequiredMethods = []VerificationMethod{MethodRule}
					p.Claims[0].OptionalMethods = []VerificationMethod{MethodRAG}
				}
			case "private_project":
				r.Extraction.Entries[0].Claim.PublicCheckability = PrivateProject
				routingRebind(t, &r)
				p = routingPlan(t, r)
				p.Claims[0].Disposition = RouteBlocked
				p.Claims[0].Reason = ReasonProjectEvidence
				p.Claims[0].Clarification = ClarifyProjectEvidence
			case "non_assertion":
				r.Extraction.Entries[0].Claim.SpeechAct = Opinion
				routingRebind(t, &r)
				p = routingPlan(t, r)
				p.Claims[0].Disposition = RouteExcluded
				p.Claims[0].Reason = ReasonNonAssertion
				p.Claims[0].RequiredMethods = []VerificationMethod{}
			case "conditions":
				p.Claims[0].Disposition = RouteBlocked
				p.Claims[0].Reason = ReasonConditionsMissing
				p.Claims[0].Clarification = ClarifyConditions
				p.Claims[0].Risk.Flags = []RiskFlag{RiskConditionsAmbiguous}
			case "version_ambiguous":
				p.Claims[0].Disposition = RouteBlocked
				p.Claims[0].Reason = ReasonVersionAmbiguous
				p.Claims[0].Clarification = ClarifyVersion
			case "knowledge_unavailable":
				r.Context.Knowledge.Status = KnowledgeUnavailable
				p.Context = routingClone(t, r.Context)
				p.Claims[0].Disposition = RouteBlocked
				p.Claims[0].Reason = ReasonKnowledgeUnavailable
			case "budget_deferred":
				r.Context.Budget.RemainingMS = 0
				p.Context = routingClone(t, r.Context)
				p.Claims[0].Disposition = RouteDeferred
				p.Claims[0].Reason = ReasonBudgetExhausted
			case "conflict":
				r.Context.Conflicts = []TrustedConflict{{p.Claims[0].ClaimID, "synthetic-recheck/v1"}}
				p.Context = routingClone(t, r.Context)
				p.Claims[0].Risk.Flags = []RiskFlag{RiskMethodConflict}
				p.Claims[0].Risk.ConflictRef = "synthetic-recheck/v1"
				p.Claims[0].Disposition = RouteBlocked
				p.Claims[0].Reason = ReasonConflict
				p.Claims[0].Clarification = ClarifyConflict
			}
			requireRoutingValid(t, r, p)
			if name == "rule_and_rag" && p.Claims[0].Demand.FactUnits != 1 {
				t.Fatal("two methods charged two facts")
			}
		})
	}
}

func TestRoutingSerializationAndOwnership(t *testing.T) {
	r, p := routingFixture(t, 1)
	routingAddRule(t, &r, &p, 0, CoverageFull)
	before, _ := json.Marshal(r)
	first, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		requireRoutingValid(t, r, p)
		next, _ := json.Marshal(p)
		if !bytes.Equal(first, next) {
			t.Fatal("non-deterministic struct encoding")
		}
	}
	after, _ := json.Marshal(r)
	if !bytes.Equal(before, after) {
		t.Fatal("validation mutated request")
	}
	first[0] = 'x'
	again, _ := json.Marshal(p)
	if again[0] != '{' {
		t.Fatal("serialization buffer shares state")
	}
	p.Context.Rules.Checks[0].Rule.RuleVersion = "changed"
	if r.Context.Rules.Checks[0].Rule.RuleVersion != "v1" {
		t.Fatal("test fixture did not own snapshot copies")
	}
	if err := p.Validate(routingAnswer, r); err == nil {
		t.Fatal("changed metadata accepted")
	}
	// Fixed structs have no final verdict, dynamic execution or physical routing
	// payload. Validators use maps internally only for bounded set membership.
	var inspect func(reflect.Type)
	inspect = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Struct:
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if f.Tag.Get("json") == "" || strings.Contains(f.Tag.Get("json"), ",") {
					t.Fatal("JSON field", f.Name)
				}
				if f.Name == "FinalVerdict" || f.Name == "Collection" || f.Name == "TopK" || f.Name == "MinScore" {
					t.Fatal("out-of-scope field", f.Name)
				}
				inspect(f.Type)
			}
		case reflect.Slice:
			inspect(typ.Elem())
		case reflect.Map, reflect.Interface, reflect.Pointer, reflect.Float64, reflect.Float32:
			t.Fatal("non-fixed protocol type", typ)
		}
	}
	inspect(reflect.TypeOf(RoutePlan{}))
	inspect(reflect.TypeOf(VerificationRouteRequest{}))
}
