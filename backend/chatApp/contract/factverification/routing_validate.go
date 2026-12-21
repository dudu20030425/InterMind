package factverification

import (
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
)

// Identifiers are bounded ASCII tokens, not executable expressions or paths.
// Slash is allowed only in version/snapshot tokens, never in a QueryPlanKey.
func routingToken(s string, slash bool) error {
	if len(s) == 0 || len(s) > MaxIdentifierBytes {
		return fmt.Errorf("routing: invalid identifier length")
	}
	for i, c := range []byte(s) {
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !alnum && (i == 0 || (c != '_' && c != '-' && c != '.' && !(slash && c == '/'))) {
			return fmt.Errorf("routing: invalid identifier")
		}
	}
	return nil
}
func routingClaimID(s string) error {
	if len(s) != 70 || !strings.HasPrefix(s, "claim_") || strings.ToLower(s) != s {
		return fmt.Errorf("routing: invalid claim_id")
	}
	_, err := hex.DecodeString(s[6:])
	if err != nil {
		return fmt.Errorf("routing: invalid claim_id")
	}
	return nil
}
func methodRank(m VerificationMethod) int {
	switch m {
	case MethodPreliminary:
		return 1
	case MethodRule:
		return 2
	case MethodRAG:
		return 3
	}
	return 0
}
func riskRank(r RiskFlag) int {
	switch r {
	case RiskCoreDefinition:
		return 1
	case RiskCoreFormula:
		return 2
	case RiskKeyPrinciple:
		return 3
	case RiskComplexity:
		return 4
	case RiskAPIBehavior:
		return 5
	case RiskVersionSensitive:
		return 6
	case RiskConditionsAmbiguous:
		return 7
	case RiskNegationAmbiguous:
		return 8
	case RiskComparisonAmbiguous:
		return 9
	case RiskAbsoluteQuantifier:
		return 10
	case RiskLLMIncorrect:
		return 11
	case RiskLLMUnknown:
		return 12
	case RiskCategoryUnknown:
		return 13
	case RiskMethodConflict:
		return 14
	}
	return 0
}
func (r RiskAssessment) Validate(entry ExtractionEntry, conflictRef string) error {
	switch r.EffectiveCriticality {
	case Core, Secondary, CriticalityUnknown:
	default:
		return fmt.Errorf("routing risk: invalid effective criticality")
	}
	original := entry.Claim.Criticality
	switch original {
	case Core, Secondary, CriticalityUnknown:
	default:
		return fmt.Errorf("routing risk: invalid original criticality")
	}
	if original != r.EffectiveCriticality {
		if original == Core || r.EffectiveCriticality != Core {
			return fmt.Errorf("routing risk: only upgrades to core are permitted")
		}
		if err := text(r.UpgradeReason, true, MaxTextBytes); err != nil {
			return fmt.Errorf("routing upgrade_reason: %w", err)
		}
	} else if r.UpgradeReason != "" {
		return fmt.Errorf("routing risk: unchanged criticality cannot claim upgrade")
	}
	if r.Flags == nil || len(r.Flags) > 14 {
		return fmt.Errorf("routing risk: missing or oversized flags")
	}
	last := 0
	conflict := false
	for _, flag := range r.Flags {
		rank := riskRank(flag)
		if rank <= last {
			return fmt.Errorf("routing risk: invalid, duplicate or unordered flags")
		}
		last = rank
		if flag == RiskLLMIncorrect && entry.Preliminary.Verdict != ProvisionalIncorrect {
			return fmt.Errorf("routing risk: incorrect flag contradicts preliminary")
		}
		if flag == RiskLLMUnknown && entry.Preliminary.Verdict != PreliminaryUnknown {
			return fmt.Errorf("routing risk: unknown flag contradicts preliminary")
		}
		conflict = conflict || flag == RiskMethodConflict
	}
	if conflict {
		if err := routingToken(r.ConflictRef, true); err != nil {
			return err
		}
		if conflictRef == "" || r.ConflictRef != conflictRef {
			return fmt.Errorf("routing risk: trusted conflict reference required")
		}
	} else if r.ConflictRef != "" {
		return fmt.Errorf("routing risk: unexpected conflict reference")
	}
	return nil
}
func (t TrustedText) Validate() error {
	switch t.Status {
	case Confirmed:
		return text(t.Text, true, MaxTextBytes)
	case Unconfirmed:
		if t.Text == "" {
			return nil
		}
	}
	return fmt.Errorf("routing trusted text: invalid confirmation/value")
}
func (t TrustedTopicContext) Validate() error {
	if err := routingToken(t.SnapshotID, true); err != nil {
		return err
	}
	if err := routingToken(t.SourceRef, true); err != nil {
		return err
	}
	for _, value := range []TrustedText{t.Topic, t.Variant, t.Version} {
		if err := value.Validate(); err != nil {
			return err
		}
	}
	if t.Prerequisites.Texts == nil || len(t.Prerequisites.Texts) > MaxConditions {
		return fmt.Errorf("routing prerequisites: missing or oversized collection")
	}
	switch t.Prerequisites.Status {
	case Confirmed:
	case Unconfirmed:
		if len(t.Prerequisites.Texts) != 0 {
			return fmt.Errorf("routing prerequisites: unconfirmed text forbidden")
		}
	default:
		return fmt.Errorf("routing prerequisites: invalid confirmation")
	}
	seen := map[string]bool{}
	for _, value := range t.Prerequisites.Texts {
		if err := text(value, true, MaxTextBytes); err != nil {
			return err
		}
		if seen[value] {
			return fmt.Errorf("routing prerequisites: duplicate")
		}
		seen[value] = true
	}
	return nil
}
func (r RuleReference) Validate() error {
	if err := routingToken(r.RuleID, false); err != nil {
		return err
	}
	return routingToken(r.RuleVersion, true)
}
func (r RuleApplicability) Validate() error {
	if err := r.Rule.Validate(); err != nil {
		return err
	}
	if err := routingClaimID(r.ClaimID); err != nil {
		return err
	}
	if r.Coverage != CoverageNone && r.Coverage != CoveragePartial && r.Coverage != CoverageFull {
		return fmt.Errorf("routing rule: invalid coverage")
	}
	if r.CheckError != RuleCheckOK && r.CheckError != RuleCheckFailed {
		return fmt.Errorf("routing rule: invalid check error")
	}
	if r.Status == RuleNotChecked {
		if r.Prerequisites != PrerequisitesNotChecked || r.Coverage != CoverageNone {
			return fmt.Errorf("routing rule: unchecked cannot assert coverage or prerequisites")
		}
		if r.CheckError == RuleCheckFailed {
			return routingToken(r.CheckRef, true)
		}
		if r.CheckRef != "" {
			return fmt.Errorf("routing rule: unchecked cannot assert check reference")
		}
		return nil
	}
	if r.CheckError != RuleCheckOK {
		return fmt.Errorf("routing rule: failed check cannot assert applicability")
	}
	if err := routingToken(r.CheckRef, true); err != nil {
		return err
	}
	switch r.Status {
	case RuleApplicable:
		if r.Prerequisites != PrerequisitesSatisfied || r.Coverage == CoverageNone {
			return fmt.Errorf("routing rule: applicability requires checked prerequisites and coverage")
		}
	case RuleNotApplicable:
		if r.Coverage != CoverageNone || (r.Prerequisites != PrerequisitesSatisfied && r.Prerequisites != PrerequisitesNotSatisfied) {
			return fmt.Errorf("routing rule: inconsistent non-applicability")
		}
	case RuleAmbiguous:
		if r.Prerequisites != PrerequisitesAmbiguous || r.Coverage == CoverageFull {
			return fmt.Errorf("routing rule: ambiguous cannot claim full coverage")
		}
	default:
		return fmt.Errorf("routing rule: invalid applicability")
	}
	return nil
}
func (r RuleCatalogView) Validate() error {
	if err := routingToken(r.SnapshotID, true); err != nil {
		return err
	}
	if r.Checks == nil || len(r.Checks) > MaxRoutingRuleChecks {
		return fmt.Errorf("routing catalog: missing or oversized checks")
	}
	seen := map[struct{ claim, id, version string }]bool{}
	versions := map[string]string{}
	for _, check := range r.Checks {
		if err := check.Validate(); err != nil {
			return err
		}
		key := struct{ claim, id, version string }{check.ClaimID, check.Rule.RuleID, check.Rule.RuleVersion}
		if seen[key] {
			return fmt.Errorf("routing catalog: duplicate check")
		}
		seen[key] = true
		if version, ok := versions[check.Rule.RuleID]; ok && version != check.Rule.RuleVersion {
			return fmt.Errorf("routing catalog: mixed rule versions")
		}
		versions[check.Rule.RuleID] = check.Rule.RuleVersion
	}
	return nil
}
func (k PublicKnowledgeAvailability) Validate() error {
	switch k.Status {
	case KnowledgeNotChecked:
		if k.SnapshotRef != "" {
			return fmt.Errorf("routing knowledge: unchecked reference forbidden")
		}
		return nil
	case KnowledgeAvailable, KnowledgeUnavailable, KnowledgeCheckFailed:
		return routingToken(k.SnapshotRef, true)
	default:
		return fmt.Errorf("routing knowledge: invalid availability")
	}
}

func (p PolicySnapshot) Validate() error {
	caps := DefaultRoutingPolicy().Budget
	switch p.Version {
	case RoutingPolicyV1, LatencyRoutingPolicyV1:
		caps.TotalMS = 180000
		caps.ExtractionMS = 60000
	case LatencyRoutingPolicyV2:
	default:
		return fmt.Errorf("routing policy: unsupported version")
	}
	return p.Budget.validateWithCaps(caps)
}
func (b PolicyBudget) Validate() error {
	return b.validateWithCaps(DefaultRoutingPolicy().Budget)
}
func (b PolicyBudget) validateWithCaps(caps PolicyBudget) error {
	for _, pair := range [][2]int{{b.MaxFurtherFacts, caps.MaxFurtherFacts}, {b.MaxRuleCalls, caps.MaxRuleCalls}, {b.MaxRulesPerClaim, caps.MaxRulesPerClaim}, {b.MaxSelectCalls, caps.MaxSelectCalls}, {b.MaxFollowupSelects, caps.MaxFollowupSelects}, {b.MaxSelectsPerClaim, caps.MaxSelectsPerClaim}, {b.MaxLLMCalls, caps.MaxLLMCalls}, {b.MaxExtractionCalls, 1}, {b.MaxEvidenceBatches, caps.MaxEvidenceBatches}, {b.MaxClaimsPerBatch, caps.MaxClaimsPerBatch}, {b.ConcurrentSelects, caps.ConcurrentSelects}, {b.ConcurrentEvidenceBatches, caps.ConcurrentEvidenceBatches}} {
		if pair[0] < 0 || pair[0] > pair[1] {
			return fmt.Errorf("routing policy: count out of range")
		}
	}
	// All operands are bounded above BEFORE any additions/multiplications.
	if b.MaxExtractionCalls != 1 || b.MaxLLMCalls != 1+b.MaxEvidenceBatches {
		return fmt.Errorf("routing policy: extraction/batch/LLM relationship")
	}
	if b.MaxRuleCalls > b.MaxFurtherFacts*b.MaxRulesPerClaim || b.MaxSelectCalls > b.MaxFurtherFacts*b.MaxSelectsPerClaim || b.MaxSelectsPerClaim > b.MaxSelectCalls || b.MaxFollowupSelects > b.MaxSelectCalls || (b.MaxSelectsPerClaim < 2 && b.MaxFollowupSelects != 0) {
		return fmt.Errorf("routing policy: per-fact/call relationship")
	}
	if b.MaxEvidenceBatches > b.MaxSelectCalls || (b.MaxEvidenceBatches > 0 && (b.MaxClaimsPerBatch == 0 || b.MaxClaimsPerBatch > b.MaxFurtherFacts)) {
		return fmt.Errorf("routing policy: batch capacity relationship")
	}
	if (b.MaxSelectCalls == 0 && b.ConcurrentSelects != 0) || (b.MaxSelectCalls > 0 && (b.ConcurrentSelects == 0 || b.ConcurrentSelects > b.MaxSelectCalls)) || (b.MaxEvidenceBatches == 0 && b.ConcurrentEvidenceBatches != 0) || (b.MaxEvidenceBatches > 0 && b.ConcurrentEvidenceBatches != 1) {
		return fmt.Errorf("routing policy: invalid concurrency")
	}
	for _, pair := range [][2]int{{b.TotalMS, caps.TotalMS}, {b.ExtractionMS, caps.ExtractionMS}, {b.SelectMS, caps.SelectMS}, {b.EvidenceBatchMS, caps.EvidenceBatchMS}} {
		if pair[0] <= 0 || pair[0] > pair[1] || pair[0] > b.TotalMS {
			return fmt.Errorf("routing policy: invalid millisecond limit")
		}
	}
	return nil
}
func validateRoutingCallBounds(rule, selects, followups int, b PolicyBudget) error {
	if rule < 0 || rule > b.MaxRulesPerClaim || selects < 0 || selects > b.MaxSelectsPerClaim || followups < 0 || followups > b.MaxFollowupSelects || followups > selects {
		return fmt.Errorf("routing budget: per-claim calls out of range")
	}
	return nil
}
func validateRoutingCalls(rule, selects, followups int, b PolicyBudget) error {
	if err := validateRoutingCallBounds(rule, selects, followups, b); err != nil {
		return err
	}
	if selects > 0 && selects-followups != 1 {
		return fmt.Errorf("routing budget: exactly one initial select required")
	}
	return nil
}
func (s BudgetSnapshot) Validate(policy PolicySnapshot) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	b := policy.Budget
	if s.Facts == nil || len(s.Facts) > b.MaxFurtherFacts || s.ChargedExtractionCalls != 1 || s.ChargedEvidenceBatches < 0 || s.ChargedEvidenceBatches > b.MaxEvidenceBatches || s.ChargedLLMCalls < 1 || s.ChargedLLMCalls > b.MaxLLMCalls || s.ChargedLLMCalls != 1+s.ChargedEvidenceBatches || s.RemainingMS < 0 || s.RemainingMS > b.TotalMS {
		return fmt.Errorf("routing snapshot: invalid post-extraction budget")
	}
	seen := map[string]bool{}
	rules, selects, followups := 0, 0, 0
	for _, f := range s.Facts {
		if err := routingClaimID(f.ClaimID); err != nil {
			return err
		}
		if seen[f.ClaimID] {
			return fmt.Errorf("routing snapshot: duplicate charged fact")
		}
		seen[f.ClaimID] = true
		if err := validateRoutingCalls(f.RuleCalls, f.SelectCalls, f.FollowupSelects, b); err != nil {
			return err
		}
		rules += f.RuleCalls
		selects += f.SelectCalls
		followups += f.FollowupSelects
	}
	if rules > b.MaxRuleCalls || selects > b.MaxSelectCalls || followups > b.MaxFollowupSelects {
		return fmt.Errorf("routing snapshot: global calls exceeded")
	}
	return nil
}
func (d BudgetDemand) Validate(policy PolicySnapshot) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	if d.FactUnits < 0 || d.FactUnits > 1 {
		return fmt.Errorf("routing demand: fact_units must be zero or one")
	}
	// A pending demand can contain only a followup when the initial Select is
	// already charged. The item validator checks the combined history+demand.
	return validateRoutingCallBounds(d.RuleCalls, d.SelectCalls, d.FollowupSelects, policy.Budget)
}
func (c RoutingContext) Validate() error {
	if err := c.Policy.Validate(); err != nil {
		return err
	}
	if err := c.Topic.Validate(); err != nil {
		return err
	}
	if err := c.Rules.Validate(); err != nil {
		return err
	}
	if err := c.Knowledge.Validate(); err != nil {
		return err
	}
	if err := c.Budget.Validate(c.Policy); err != nil {
		return err
	}
	if c.Conflicts == nil || len(c.Conflicts) > MaxClaims {
		return fmt.Errorf("routing context: missing or oversized conflicts")
	}
	seen := map[string]bool{}
	for _, f := range c.Conflicts {
		if err := routingClaimID(f.ClaimID); err != nil {
			return err
		}
		if err := routingToken(f.SourceRef, true); err != nil {
			return err
		}
		if seen[f.ClaimID] {
			return fmt.Errorf("routing context: duplicate conflict")
		}
		seen[f.ClaimID] = true
	}
	return nil
}
func (r VerificationRouteRequest) Validate(answer string) error {
	if r.SchemaVersion != RoutingSchemaV1 {
		return fmt.Errorf("routing request: unsupported schema")
	}
	h, err := ContentHash(answer, r.Extraction)
	if err != nil {
		return fmt.Errorf("routing extraction: %w", err)
	}
	if r.ExtractionContentHash != h {
		return fmt.Errorf("routing extraction: content hash mismatch")
	}
	if err := r.Context.Validate(); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, e := range r.Extraction.Entries {
		ids[e.Claim.ClaimID] = true
	}
	for _, check := range r.Context.Rules.Checks {
		if !ids[check.ClaimID] {
			return fmt.Errorf("routing rule: foreign claim")
		}
	}
	for _, f := range r.Context.Budget.Facts {
		if !ids[f.ClaimID] {
			return fmt.Errorf("routing budget: foreign claim")
		}
	}
	for _, f := range r.Context.Conflicts {
		if !ids[f.ClaimID] {
			return fmt.Errorf("routing conflict: foreign claim")
		}
	}
	return nil
}

func validateMethodSets(required, optional []VerificationMethod) (bool, bool, bool, error) {
	if required == nil || optional == nil || len(required) > 3 || len(optional) > 3 {
		return false, false, false, fmt.Errorf("routing methods: missing or oversized collection")
	}
	seen := map[VerificationMethod]bool{}
	for _, set := range [][]VerificationMethod{required, optional} {
		last := 0
		for _, m := range set {
			rank := methodRank(m)
			if rank <= last || seen[m] {
				return false, false, false, fmt.Errorf("routing methods: invalid, duplicate, unordered or intersecting")
			}
			last = rank
			seen[m] = true
		}
	}
	return seen[MethodPreliminary], seen[MethodRule], seen[MethodRAG], nil
}

// Validate checks a supplied item against the exact source entry and context.
// It does not infer risks or decide which methods a fact SHOULD receive.
func (p ClaimRoutePlan) Validate(entry ExtractionEntry, ctx RoutingContext) error {
	if err := ctx.Validate(); err != nil {
		return err
	}
	if err := routingClaimID(p.ClaimID); err != nil {
		return err
	}
	if err := entry.Preliminary.Validate(entry.Claim.SpeechAct, entry.Claim.PublicCheckability); err != nil {
		return fmt.Errorf("routing preliminary: %w", err)
	}
	if p.ClaimID != entry.Claim.ClaimID || p.Ordinal != entry.Claim.Ordinal || p.Ordinal < 0 || p.Ordinal >= MaxClaims || p.Priority < 0 || p.Priority >= MaxClaims {
		return fmt.Errorf("routing item: identity, ordinal or priority mismatch")
	}
	conflictRef := ""
	for _, f := range ctx.Conflicts {
		if f.ClaimID == p.ClaimID {
			conflictRef = f.SourceRef
		}
	}
	if err := p.Risk.Validate(entry, conflictRef); err != nil {
		return err
	}
	llm, rule, rag, err := validateMethodSets(p.RequiredMethods, p.OptionalMethods)
	if err != nil {
		return err
	}
	if p.Rules == nil || len(p.Rules) > ctx.Policy.Budget.MaxRulesPerClaim {
		return fmt.Errorf("routing item: missing or oversized rule references")
	}
	if p.RuleCoverage != CoverageNone && p.RuleCoverage != CoveragePartial && p.RuleCoverage != CoverageFull {
		return fmt.Errorf("routing item: invalid rule coverage")
	}
	if rule {
		if len(p.Rules) == 0 {
			return fmt.Errorf("routing item: rule method requires checked rule")
		}
		for _, ref := range p.Rules {
			found := false
			for _, check := range ctx.Rules.Checks {
				if check.ClaimID == p.ClaimID && check.Rule == ref && check.Status == RuleApplicable && check.CheckError == RuleCheckOK && check.Coverage == p.RuleCoverage {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("routing item: rule applicability/coverage mismatch")
			}
		}
	} else if len(p.Rules) != 0 || p.RuleCoverage != CoverageNone {
		return fmt.Errorf("routing item: coverage without rule method")
	}
	if rag {
		if ctx.Knowledge.Status != KnowledgeAvailable {
			return fmt.Errorf("routing item: public knowledge unavailable")
		}
		if err := routingToken(p.QueryPlanKey, false); err != nil {
			return fmt.Errorf("routing query_plan_key: %w", err)
		}
	} else if p.QueryPlanKey != "" {
		return fmt.Errorf("routing item: query key without RAG")
	}
	if (rule || rag) && (entry.Claim.SpeechAct != Assertion || entry.Claim.PublicCheckability != PublicTechnical) {
		return fmt.Errorf("routing item: external public methods require a public assertion")
	}
	if err := p.Demand.Validate(ctx.Policy); err != nil {
		return err
	}
	switch p.Clarification {
	case ClarifyNone, ClarifyConditions, ClarifyVersion, ClarifyNegation, ClarifyComparison, ClarifyProjectEvidence, ClarifyTopic, ClarifyConflict:
	default:
		return fmt.Errorf("routing item: invalid clarification")
	}
	switch p.Disposition {
	case RoutePlanned:
		if !llm && !rule && !rag {
			return fmt.Errorf("routing item: planned requires a method")
		}
		if p.Clarification != ClarifyNone {
			return fmt.Errorf("routing item: planned cannot claim clarification disposition")
		}
		switch p.Reason {
		case ReasonRuleApplicable:
			if !rule || p.RuleCoverage != CoverageFull {
				return fmt.Errorf("routing item: full rule reason requires full coverage")
			}
		case ReasonRulePartial:
			if !rule || p.RuleCoverage != CoveragePartial {
				return fmt.Errorf("routing item: partial rule reason requires partial coverage")
			}
		case ReasonExternalEvidence:
			if !rag {
				return fmt.Errorf("routing item: external evidence reason requires RAG")
			}
		case ReasonPreliminaryOnly:
			if !llm || rule || rag {
				return fmt.Errorf("routing item: preliminary-only reason/method mismatch")
			}
		case ReasonConflict:
			if conflictRef == "" || p.Risk.ConflictRef != conflictRef || (!rule && !rag) {
				return fmt.Errorf("routing item: conflict requires trusted reference and further methods")
			}
		default:
			return fmt.Errorf("routing item: invalid planned reason")
		}
	case RouteExcluded:
		if p.Reason != ReasonNonAssertion || (entry.Claim.SpeechAct == Assertion && entry.Claim.PublicCheckability != PublicNotApplicable) || len(p.RequiredMethods)+len(p.OptionalMethods) != 0 || p.Clarification != ClarifyNone {
			return fmt.Errorf("routing item: invalid exclusion")
		}
	case RouteBlocked:
		if rule || rag {
			return fmt.Errorf("routing item: blocked cannot schedule external methods")
		}
		switch p.Reason {
		case ReasonProjectEvidence:
			if entry.Claim.PublicCheckability != PrivateProject || p.Clarification != ClarifyProjectEvidence {
				return fmt.Errorf("routing item: project clarification mismatch")
			}
		case ReasonConditionsMissing:
			if p.Clarification != ClarifyConditions && p.Clarification != ClarifyNegation && p.Clarification != ClarifyComparison {
				return fmt.Errorf("routing item: conditions clarification mismatch")
			}
		case ReasonVersionAmbiguous:
			if p.Clarification != ClarifyVersion {
				return fmt.Errorf("routing item: version clarification mismatch")
			}
		case ReasonUnsupportedTopic:
			if p.Clarification != ClarifyTopic {
				return fmt.Errorf("routing item: topic clarification mismatch")
			}
		case ReasonKnowledgeUnavailable:
			if (ctx.Knowledge.Status != KnowledgeUnavailable && ctx.Knowledge.Status != KnowledgeCheckFailed) || p.Clarification != ClarifyNone {
				return fmt.Errorf("routing item: knowledge unavailable reason mismatch")
			}
		case ReasonKnowledgeNotChecked:
			if ctx.Knowledge.Status != KnowledgeNotChecked || p.Clarification != ClarifyNone {
				return fmt.Errorf("routing item: knowledge not-checked reason mismatch")
			}
		case ReasonConflict:
			if conflictRef == "" || p.Risk.ConflictRef != conflictRef || p.Clarification != ClarifyConflict {
				return fmt.Errorf("routing item: conflict clarification mismatch")
			}
		default:
			return fmt.Errorf("routing item: invalid blocked reason")
		}
	case RouteDeferred:
		if p.Reason != ReasonBudgetExhausted || rule || rag || p.Clarification != ClarifyNone {
			return fmt.Errorf("routing item: invalid budget deferral")
		}
	default:
		return fmt.Errorf("routing item: invalid disposition")
	}
	if rule != (p.Demand.RuleCalls > 0) || rag != (p.Demand.SelectCalls > 0) {
		return fmt.Errorf("routing item: methods and demand mismatch")
	}
	charged := false
	for _, f := range ctx.Budget.Facts {
		if f.ClaimID == p.ClaimID {
			charged = true
			if err := validateRoutingCalls(f.RuleCalls+p.Demand.RuleCalls, f.SelectCalls+p.Demand.SelectCalls, f.FollowupSelects+p.Demand.FollowupSelects, ctx.Policy.Budget); err != nil {
				return err
			}
		}
	}
	if !charged {
		if err := validateRoutingCalls(p.Demand.RuleCalls, p.Demand.SelectCalls, p.Demand.FollowupSelects, ctx.Policy.Budget); err != nil {
			return err
		}
	}
	wantFact := 0
	if (rule || rag) && !charged {
		wantFact = 1
	}
	if p.Demand.FactUnits != wantFact {
		return fmt.Errorf("routing item: distinct fact demand mismatch")
	}
	if (rule || rag) && ctx.Budget.RemainingMS == 0 {
		return fmt.Errorf("routing item: no time for external verification")
	}
	return nil
}

func (p RoutePlan) Validate(answer string, r VerificationRouteRequest) error {
	if err := r.Validate(answer); err != nil {
		return err
	}
	if p.SchemaVersion != RoutingSchemaV1 || p.InputRef != r.Extraction.InputRef || p.ExtractionContentHash != r.ExtractionContentHash || p.ExtractionCoverage != r.Extraction.Coverage || !reflect.DeepEqual(p.Context, r.Context) {
		return fmt.Errorf("routing plan: source, coverage or trusted snapshot mismatch")
	}
	if p.Claims == nil || len(p.Claims) != len(r.Extraction.Entries) {
		return fmt.Errorf("routing plan: incomplete claim records")
	}
	b := r.Context.Policy.Budget
	facts, rules, selects, followups := len(r.Context.Budget.Facts), 0, 0, 0
	for _, f := range r.Context.Budget.Facts {
		rules += f.RuleCalls
		selects += f.SelectCalls
		followups += f.FollowupSelects
	}
	ragIDs := map[string]bool{}
	for i, item := range p.Claims {
		if err := item.Validate(r.Extraction.Entries[i], r.Context); err != nil {
			return fmt.Errorf("routing claims[%d]: %w", i, err)
		}
		facts += item.Demand.FactUnits
		rules += item.Demand.RuleCalls
		selects += item.Demand.SelectCalls
		followups += item.Demand.FollowupSelects
		if item.Demand.SelectCalls > 0 {
			ragIDs[item.ClaimID] = false
		}
	}
	if facts > b.MaxFurtherFacts || rules > b.MaxRuleCalls || selects > b.MaxSelectCalls || followups > b.MaxFollowupSelects {
		return fmt.Errorf("routing plan: remaining global budget exceeded")
	}
	if p.EvidenceBatches == nil || len(p.EvidenceBatches) > b.MaxEvidenceBatches-r.Context.Budget.ChargedEvidenceBatches || len(p.EvidenceBatches) > b.MaxLLMCalls-r.Context.Budget.ChargedLLMCalls {
		return fmt.Errorf("routing plan: batch/LLM demand exceeds remaining budget")
	}
	batchIDs := map[string]bool{}
	for _, batch := range p.EvidenceBatches {
		if err := routingToken(batch.BatchID, false); err != nil {
			return err
		}
		if batchIDs[batch.BatchID] {
			return fmt.Errorf("routing plan: duplicate batch id")
		}
		batchIDs[batch.BatchID] = true
		if batch.ClaimIDs == nil || len(batch.ClaimIDs) == 0 || len(batch.ClaimIDs) > b.MaxClaimsPerBatch {
			return fmt.Errorf("routing plan: invalid batch size")
		}
		seen := map[string]bool{}
		for _, id := range batch.ClaimIDs {
			if _, ok := ragIDs[id]; !ok || seen[id] {
				return fmt.Errorf("routing plan: batch contains foreign, duplicate or non-RAG claim")
			}
			seen[id] = true
			ragIDs[id] = true
		}
	}
	for _, covered := range ragIDs {
		if !covered {
			return fmt.Errorf("routing plan: RAG claim missing evidence batch")
		}
	}
	return nil
}
