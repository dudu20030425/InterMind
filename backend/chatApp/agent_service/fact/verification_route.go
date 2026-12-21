package fact

import (
	"context"
	"fmt"
	"sort"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// An internal, unbudgeted candidate, not a ClaimRoutePlan or execution permit.
// Eligible competes for later allocation; Excluded retains explicit nonassertions.
// Both false means blocked. No Demand, batches, reservation or verdict exists.
type verificationRouteCandidate struct {
	ClaimID         string
	Ordinal         int
	Risk            fv.RiskAssessment
	Eligible        bool
	Excluded        bool
	Reason          fv.RoutingReasonCode
	RequiredMethods []fv.VerificationMethod
	OptionalMethods []fv.VerificationMethod
	Rules           []fv.RuleReference
	RuleCoverage    fv.RuleCoverage
	QueryPlanKey    string
	Clarification   fv.ClarificationCode
	Priority        int // Smaller is earlier; blocked/excluded use MaxClaims-1.
	Knowledge       fv.PublicKnowledgeAvailability
}

const verificationQueryPlanKey = "public_technical_fact_v1"

// selectVerificationRoutes recomputes source-bound risks, applies the first
// matching decision row, then ranks eligible indices without reordering claims.
// Callers must not mutate input concurrently. Owned output slices may be changed
// by the caller; there is no result cache, budget allocation or external IO.
func selectVerificationRoutes(ctx context.Context, answer string, req fv.VerificationRouteRequest) ([]verificationRouteCandidate, error) {
	if ctx == nil {
		return nil, fmt.Errorf("verification route: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil {
		return nil, fmt.Errorf("verification route input: %w", err)
	}
	result := make([]verificationRouteCandidate, 0, len(req.Extraction.Entries))
	indices := make([]int, 0, len(req.Extraction.Entries))
	for i, entry := range req.Extraction.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := chooseVerificationRoute(answer, entry, risks[i], req.Context)
		result = append(result, candidate)
		if candidate.Eligible {
			indices = append(indices, i)
		}
	}
	sort.Slice(indices, func(i, j int) bool {
		a := verificationPriorityKey(result[indices[i]], req.Extraction.Entries[indices[i]])
		b := verificationPriorityKey(result[indices[j]], req.Extraction.Entries[indices[j]])
		for k := range a {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	})
	for priority, index := range indices {
		result[index].Priority = priority
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func chooseVerificationRoute(answer string, entry fv.ExtractionEntry, risk fv.RiskAssessment, routing fv.RoutingContext) verificationRouteCandidate {
	c := entry.Claim
	r := verificationRouteCandidate{ClaimID: c.ClaimID, Ordinal: c.Ordinal, Risk: risk,
		Reason: fv.ReasonUnsupportedTopic, RequiredMethods: []fv.VerificationMethod{}, OptionalMethods: []fv.VerificationMethod{},
		Rules: []fv.RuleReference{}, RuleCoverage: fv.CoverageNone, Clarification: fv.ClarifyTopic, Priority: fv.MaxClaims - 1, Knowledge: routing.Knowledge}
	// Rows 1-3: scope takes precedence over technical risks and trusted methods.
	switch c.SpeechAct {
	case fv.Opinion, fv.Question, fv.Hypothesis, fv.Quotation:
		r.Excluded, r.Reason, r.Clarification = true, fv.ReasonNonAssertion, fv.ClarifyNone
		return r
	}
	if c.PublicCheckability == fv.PrivateProject {
		r.Reason, r.Clarification = fv.ReasonProjectEvidence, fv.ClarifyProjectEvidence
		return r
	}
	if c.SpeechAct != fv.Assertion || c.PublicCheckability != fv.PublicTechnical {
		// Includes assertion + not_applicable: retain the classification mismatch,
		// rather than inferring nonassertion or public verification permission.
		return r
	}
	// Row 4: ambiguity cannot be overridden by rules or unrelated premises.
	for _, ambiguity := range []struct {
		flag    fv.RiskFlag
		clarify fv.ClarificationCode
	}{
		{fv.RiskConditionsAmbiguous, fv.ClarifyConditions},
		{fv.RiskNegationAmbiguous, fv.ClarifyNegation},
		{fv.RiskComparisonAmbiguous, fv.ClarifyComparison},
	} {
		if verificationHasRisk(risk, ambiguity.flag) {
			r.Reason, r.Clarification = fv.ReasonConditionsMissing, ambiguity.clarify
			return r
		}
	}
	if verificationHasRisk(risk, fv.RiskVersionSensitive) && verificationVersionAmbiguous(answer, c, routing.Topic) {
		r.Reason, r.Clarification = fv.ReasonVersionAmbiguous, fv.ClarifyVersion
		return r
	}
	rule, hasRule := selectVerificationRule(c.ClaimID, routing.Rules)
	rag := routing.Knowledge.Status == fv.KnowledgeAvailable
	// Row 5: retain trusted conflict even if just one recheck path is available.
	conflict := verificationHasRisk(risk, fv.RiskMethodConflict)
	if conflict && !hasRule && !rag {
		r.Reason, r.Clarification = fv.ReasonConflict, fv.ClarifyConflict
		return r
	}
	if hasRule { // Rows 5-7: one full rule before any partial rule.
		r.Eligible, r.Clarification = true, fv.ClarifyNone
		r.RequiredMethods = append(r.RequiredMethods, fv.MethodRule)
		r.Rules = append(r.Rules, rule.Rule)
		r.RuleCoverage = rule.Coverage
		r.Reason = fv.ReasonRuleApplicable
		if rule.Coverage == fv.CoveragePartial {
			r.Reason = fv.ReasonRulePartial
		}
		if rag && (conflict || rule.Coverage == fv.CoveragePartial) {
			r.RequiredMethods = append(r.RequiredMethods, fv.MethodRAG)
			r.QueryPlanKey = verificationQueryPlanKey
		}
		if conflict {
			r.Reason = fv.ReasonConflict
		}
		return r
	}
	// Rows 5/8: all six current ClaimTypes warn; no automatic LLM-only route.
	if conflict || verificationNeedsEvidence(risk) {
		if rag {
			r.Eligible, r.Clarification = true, fv.ClarifyNone
			r.RequiredMethods = append(r.RequiredMethods, fv.MethodRAG)
			r.QueryPlanKey, r.Reason = verificationQueryPlanKey, fv.ReasonExternalEvidence
			if conflict {
				r.Reason = fv.ReasonConflict
			}
		} else {
			r.Reason, r.Clarification = fv.ReasonKnowledgeUnavailable, fv.ClarifyNone
			if routing.Knowledge.Status == fv.KnowledgeNotChecked {
				r.Reason = fv.ReasonKnowledgeNotChecked
			}
		}
	}
	// Row 9 is a defensive fallback; absent flags are never a low-risk permit.
	return r
}

func selectVerificationRule(claimID string, catalog fv.RuleCatalogView) (fv.RuleApplicability, bool) {
	var best fv.RuleApplicability
	found := false
	for _, check := range catalog.Checks {
		if check.ClaimID != claimID || check.Status != fv.RuleApplicable || check.Prerequisites != fv.PrerequisitesSatisfied || check.CheckError != fv.RuleCheckOK || (check.Coverage != fv.CoverageFull && check.Coverage != fv.CoveragePartial) {
			continue
		}
		better := !found || (check.Coverage == fv.CoverageFull && best.Coverage != fv.CoverageFull)
		if found && check.Coverage == best.Coverage {
			better = check.Rule.RuleID < best.Rule.RuleID || (check.Rule.RuleID == best.Rule.RuleID && check.Rule.RuleVersion < best.Rule.RuleVersion)
		}
		if better {
			best, found = check, true
		}
	}
	return best, found
}

func verificationVersionAmbiguous(answer string, c fv.AtomicClaim, topic fv.TrustedTopicContext) bool {
	if c.VersionContext.Status != fv.Expressed {
		return true
	}
	// Reuse the frozen finite family detector; never spread a round-wide version
	// to unrelated claims. Equality is byte-exact, not a version alias resolver.
	pieces := []string{riskFeatureText(c.ClaimText), riskFeatureText(c.Candidates.Subject), riskFeatureText(c.Candidates.Relation), riskFeatureText(c.Candidates.Object)}
	for _, span := range c.QuoteSpans {
		pieces = append(pieces, riskFeatureText(answer[span.Start:span.End]))
	}
	var trusted uint8
	for _, text := range []fv.TrustedText{topic.Topic, topic.Variant} {
		if text.Status == fv.Confirmed {
			trusted |= riskTopicMask([]string{riskFeatureText(text.Text)})
		}
	}
	return topic.Version.Status == fv.Confirmed && riskTopicMask(pieces)&trusted != 0 && c.VersionContext.Text != topic.Version.Text
}

func verificationHasRisk(r fv.RiskAssessment, flag fv.RiskFlag) bool {
	for _, f := range r.Flags {
		if f == flag {
			return true
		}
	}
	return false
}

func verificationNeedsEvidence(r fv.RiskAssessment) bool {
	for _, f := range r.Flags {
		switch f {
		case fv.RiskCoreDefinition, fv.RiskCoreFormula, fv.RiskKeyPrinciple, fv.RiskComplexity, fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskAbsoluteQuantifier, fv.RiskLLMIncorrect, fv.RiskLLMUnknown, fv.RiskCategoryUnknown:
			return true
		}
	}
	return false
}

// Discrete lexicographic ranks, not a weighted risk score. Method choice and
// budget state do not enter this key; Ordinal breaks the final tie.
func verificationPriorityKey(r verificationRouteCandidate, entry fv.ExtractionEntry) [6]int {
	key := [6]int{1, 2, 2, 0, 3, r.Ordinal}
	if verificationHasRisk(r.Risk, fv.RiskMethodConflict) {
		key[0] = 0
	}
	switch r.Risk.EffectiveCriticality {
	case fv.Core:
		key[1] = 0
	case fv.CriticalityUnknown:
		key[1] = 1
	}
	switch entry.Preliminary.Verdict {
	case fv.ProvisionalIncorrect:
		key[2] = 0
		switch entry.Preliminary.Severity {
		case fv.SeverityE2:
			key[3] = 1
		case fv.SeverityE1:
			key[3] = 2
		}
	case fv.PreliminaryUnknown:
		key[2] = 1
	}
	for _, flag := range r.Risk.Flags {
		rank := 3
		switch flag {
		case fv.RiskCoreDefinition, fv.RiskCoreFormula:
			rank = 0
		case fv.RiskKeyPrinciple, fv.RiskComplexity, fv.RiskAPIBehavior, fv.RiskVersionSensitive:
			rank = 1
		case fv.RiskAbsoluteQuantifier:
			rank = 2
		}
		if rank < key[4] {
			key[4] = rank
		}
	}
	return key
}
