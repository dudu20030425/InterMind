package fact

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

const (
	VerificationRouteRequestSchemaV2  = "fact-verification-route-request/v2"
	VerificationRouteCandidatesSchema = "fact-verification-route-candidates/v2"
)

type VerificationCandidateDisposition string

const (
	VerificationCandidateEligible      VerificationCandidateDisposition = "eligible"
	VerificationCandidateExcluded      VerificationCandidateDisposition = "excluded"
	VerificationCandidateBlocked       VerificationCandidateDisposition = "blocked"
	VerificationCandidateClarification VerificationCandidateDisposition = "clarification"
)

type VerificationRouteRequestV2 struct {
	SchemaVersion  string                             `json:"schema_version"`
	Extraction     fv.ExtractionEnvelope              `json:"extraction"`
	Requirements   fv.VerificationRequirementEnvelope `json:"requirements"`
	Context        fv.RoutingContext                  `json:"context"`
	PrivateProject fv.PrivateProjectAvailability      `json:"private_project"`
}

// ClaimVerificationCandidateV2 is intentionally separate from ClaimRoutePlan.
// It has no budget demand, reservation, task identity, final verdict or
// execution permit, so MethodCodeRAG cannot enter the unchanged V1 planner.
type ClaimVerificationCandidateV2 struct {
	ClaimID         string                           `json:"claim_id"`
	Ordinal         int                              `json:"ordinal"`
	Priority        int                              `json:"priority"`
	Risk            fv.RiskAssessment                `json:"risk"`
	Scope           fv.ClaimScope                    `json:"scope"`
	Disposition     VerificationCandidateDisposition `json:"disposition"`
	Reason          fv.RoutingReasonCode             `json:"reason"`
	RequiredDomains []fv.EvidenceDomain              `json:"required_domains"`
	MissingDomains  []fv.EvidenceDomain              `json:"missing_domains"`
	RequiredMethods []fv.VerificationMethod          `json:"required_methods"`
	Rules           []fv.RuleReference               `json:"rules"`
	RuleCoverage    fv.RuleCoverage                  `json:"rule_coverage"` // Public rule coverage only; never private implementation coverage.
	QueryPlanKey    string                           `json:"query_plan_key"`
	Clarification   fv.ClarificationCode             `json:"clarification"`
	PlanComplete    bool                             `json:"plan_complete"` // Candidate methods exist for every required domain; not evidence or verdict completeness.
}

type VerificationRouteCandidatesV2 struct {
	SchemaVersion          string                         `json:"schema_version"`
	InputRef               fv.InputRef                    `json:"input_ref"`
	ExtractionContentHash  string                         `json:"extraction_content_hash"`
	RequirementContentHash string                         `json:"requirement_content_hash"`
	Candidates             []ClaimVerificationCandidateV2 `json:"candidates"`
}

// SelectVerificationRoutesV2 reuses V1 risk detection, public Rule/RAG choice
// and lexicographic priority. It only adds private CodeRAG candidates and
// mixed-domain completeness bookkeeping. No candidate is budget-allocated.
func SelectVerificationRoutesV2(ctx context.Context, answer string, req VerificationRouteRequestV2) (VerificationRouteCandidatesV2, error) {
	var zero VerificationRouteCandidatesV2
	if ctx == nil {
		return zero, fmt.Errorf("verification route v2: nil context")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if req.SchemaVersion != VerificationRouteRequestSchemaV2 {
		return zero, fmt.Errorf("verification route v2: unsupported request schema")
	}
	if err := req.Requirements.Validate(answer, req.Extraction); err != nil {
		return zero, err
	}
	if err := req.PrivateProject.Validate(); err != nil {
		return zero, fmt.Errorf("verification route v2: %w", err)
	}
	v1req := fv.VerificationRouteRequest{
		SchemaVersion:         fv.RoutingSchemaV1,
		Extraction:            req.Extraction,
		ExtractionContentHash: req.Requirements.ExtractionContentHash,
		Context:               req.Context,
	}
	risks, err := AssessVerificationRisks(answer, v1req)
	if err != nil {
		return zero, fmt.Errorf("verification route v2 input: %w", err)
	}
	out := VerificationRouteCandidatesV2{
		SchemaVersion:          VerificationRouteCandidatesSchema,
		InputRef:               req.Extraction.InputRef,
		ExtractionContentHash:  req.Requirements.ExtractionContentHash,
		RequirementContentHash: req.Requirements.ContentHash,
		Candidates:             make([]ClaimVerificationCandidateV2, 0, len(req.Extraction.Entries)),
	}
	eligible := make([]int, 0, len(req.Extraction.Entries))
	for i, entry := range req.Extraction.Entries {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		requirement := req.Requirements.Requirements[i]
		candidate := chooseVerificationCandidateV2(answer, entry, requirement, risks[i], req.Context, req.PrivateProject)
		out.Candidates = append(out.Candidates, candidate)
		if candidate.Disposition == VerificationCandidateEligible {
			eligible = append(eligible, i)
		}
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		a, z := out.Candidates[eligible[i]], out.Candidates[eligible[j]]
		ak := verificationPriorityKey(verificationRouteCandidate{
			Ordinal: a.Ordinal, Risk: a.Risk, RequiredMethods: a.RequiredMethods,
		}, req.Extraction.Entries[a.Ordinal])
		zk := verificationPriorityKey(verificationRouteCandidate{
			Ordinal: z.Ordinal, Risk: z.Risk, RequiredMethods: z.RequiredMethods,
		}, req.Extraction.Entries[z.Ordinal])
		for k := range ak {
			if ak[k] != zk[k] {
				return ak[k] < zk[k]
			}
		}
		return false
	})
	for priority, index := range eligible {
		out.Candidates[index].Priority = priority
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := out.Validate(answer, req); err != nil {
		return zero, fmt.Errorf("verification route v2 output: %w", err)
	}
	return out, nil
}

func chooseVerificationCandidateV2(answer string, entry fv.ExtractionEntry, requirement fv.ClaimVerificationRequirement, risk fv.RiskAssessment, routing fv.RoutingContext, project fv.PrivateProjectAvailability) ClaimVerificationCandidateV2 {
	c := entry.Claim
	out := ClaimVerificationCandidateV2{
		ClaimID: c.ClaimID, Ordinal: c.Ordinal, Priority: fv.MaxClaims - 1, Risk: risk,
		Scope: requirement.Scope, Disposition: VerificationCandidateBlocked,
		Reason: fv.ReasonUnsupportedTopic, RequiredDomains: slices.Clone(requirement.EvidenceDomains),
		MissingDomains: []fv.EvidenceDomain{}, RequiredMethods: []fv.VerificationMethod{},
		Rules: []fv.RuleReference{}, RuleCoverage: fv.CoverageNone, Clarification: fv.ClarifyTopic,
	}
	if requirement.Scope == fv.ClaimScopeNonAssertion {
		out.Disposition, out.Reason, out.Clarification = VerificationCandidateExcluded, fv.ReasonNonAssertion, fv.ClarifyNone
		return out
	}
	if requirement.Scope == fv.ClaimScopeNotApplicable {
		out.Disposition, out.Reason, out.Clarification = VerificationCandidateExcluded, fv.ReasonNotCheckable, fv.ClarifyNone
		return out
	}
	if reason, clarification, found := verificationCandidateAmbiguity(answer, c, risk, routing.Topic); found {
		// A private claim on an available project is already bound to one
		// immutable READY snapshot. That server-side binding resolves which
		// project implementation version CodeRAG must inspect. It also resolves
		// a model-side polarity/labeling ambiguity when the Claim itself states
		// the decisive condition or negation: the fixed source, not the label,
		// must decide whether the Claim is supported or refuted.
		//
		// This is deliberately narrow. Unknown or vague conditions, missing
		// comparisons, public/mixed claims and unavailable projects remain
		// blocked. A fixed version alone never suppresses these checks.
		fixedProjectVersion := reason == fv.ReasonVersionAmbiguous &&
			requirement.Scope == fv.ClaimScopePrivate &&
			project.Status == fv.ProjectAvailable
		privateClaimResolvedBySource := requirement.Scope == fv.ClaimScopePrivate &&
			project.Status == fv.ProjectAvailable &&
			privateProjectAmbiguityResolvedByClaim(answer, c, risk, routing.Topic)
		if !fixedProjectVersion && !privateClaimResolvedBySource {
			out.Disposition, out.Reason, out.Clarification = VerificationCandidateClarification, reason, clarification
			return out
		}
	}
	switch requirement.Scope {
	case fv.ClaimScopePublic:
		old := chooseVerificationRoute(answer, entry, risk, routing)
		return convertPublicCandidate(old, requirement)
	case fv.ClaimScopePrivate:
		if project.Status != fv.ProjectAvailable {
			out.Reason, out.Clarification = fv.ReasonProjectEvidence, fv.ClarifyProjectEvidence
			out.MissingDomains = []fv.EvidenceDomain{fv.EvidenceDomainPrivate}
			return out
		}
		out.Disposition, out.Reason, out.Clarification = VerificationCandidateEligible, fv.ReasonPrivateEvidence, fv.ClarifyNone
		out.RequiredMethods = []fv.VerificationMethod{fv.MethodCodeRAG}
		out.PlanComplete = true
		return out
	case fv.ClaimScopeMixed:
		publicEntry := entry
		publicEntry.Claim.PublicCheckability = fv.PublicTechnical
		public := chooseVerificationRoute(answer, publicEntry, risk, routing)
		if public.Eligible {
			out.RequiredMethods = append(out.RequiredMethods, public.RequiredMethods...)
			out.Rules = append(out.Rules, public.Rules...)
			out.RuleCoverage = public.RuleCoverage
			out.QueryPlanKey = public.QueryPlanKey
			out.Reason = public.Reason
		} else {
			out.MissingDomains = append(out.MissingDomains, fv.EvidenceDomainPublic)
		}
		if project.Status == fv.ProjectAvailable {
			out.RequiredMethods = append(out.RequiredMethods, fv.MethodCodeRAG)
		} else {
			out.MissingDomains = append(out.MissingDomains, fv.EvidenceDomainPrivate)
		}
		out.MissingDomains = orderedDomains(out.MissingDomains)
		if len(out.MissingDomains) == 0 && public.Eligible {
			out.Disposition, out.Clarification, out.PlanComplete = VerificationCandidateEligible, fv.ClarifyNone, true
			if out.Reason == "" {
				out.Reason = fv.ReasonMixedEvidenceMissing
			}
			return out
		}
		out.Disposition, out.Reason = VerificationCandidateBlocked, fv.ReasonMixedEvidenceMissing
		if len(out.MissingDomains) == 1 && out.MissingDomains[0] == fv.EvidenceDomainPrivate {
			out.Clarification, out.Reason = fv.ClarifyProjectEvidence, fv.ReasonProjectEvidence
		} else {
			out.Clarification = public.Clarification
			if out.Clarification == "" || out.Clarification == fv.ClarifyNone {
				out.Clarification = fv.ClarifyTopic
			}
		}
		return out
	default:
		out.Disposition, out.Reason, out.Clarification = VerificationCandidateClarification, fv.ReasonEvidenceScopeUnknown, fv.ClarifyTopic
		return out
	}
}

func verificationCandidateAmbiguity(answer string, c fv.AtomicClaim, risk fv.RiskAssessment, topic fv.TrustedTopicContext) (fv.RoutingReasonCode, fv.ClarificationCode, bool) {
	for _, ambiguity := range []struct {
		flag    fv.RiskFlag
		clarify fv.ClarificationCode
	}{
		{fv.RiskConditionsAmbiguous, fv.ClarifyConditions},
		{fv.RiskNegationAmbiguous, fv.ClarifyNegation},
		{fv.RiskComparisonAmbiguous, fv.ClarifyComparison},
	} {
		if verificationHasRisk(risk, ambiguity.flag) {
			return fv.ReasonConditionsMissing, ambiguity.clarify, true
		}
	}
	if verificationHasRisk(risk, fv.RiskVersionSensitive) && verificationVersionAmbiguous(answer, c, topic) {
		return fv.ReasonVersionAmbiguous, fv.ClarifyVersion, true
	}
	return "", fv.ClarifyNone, false
}

// privateProjectAmbiguityResolvedByClaim permits CodeRAG to resolve only those
// ambiguity flags whose decisive semantic content is already explicit in the
// private Claim or the trusted topic prerequisites. It never resolves
// comparison ambiguity from a bare fixed project binding.
func privateProjectAmbiguityResolvedByClaim(answer string, c fv.AtomicClaim, risk fv.RiskAssessment, topic fv.TrustedTopicContext) bool {
	conditions := verificationHasRisk(risk, fv.RiskConditionsAmbiguous)
	negation := verificationHasRisk(risk, fv.RiskNegationAmbiguous)
	if verificationHasRisk(risk, fv.RiskComparisonAmbiguous) || (!conditions && !negation) {
		return false
	}
	text := privateClaimAmbiguityText(answer, c)
	if text == "" || claimContainsAmbiguityWords(text) {
		return false
	}
	if conditions && !privateConditionsExplicit(c, text, topic) {
		return false
	}
	if negation && !privateNegationExplicit(c, text) {
		return false
	}
	return true
}

func privateConditionsExplicit(c fv.AtomicClaim, text string, topic fv.TrustedTopicContext) bool {
	if c.Conditions.Status == fv.Expressed && len(c.Conditions.Texts) > 0 {
		for _, condition := range c.Conditions.Texts {
			normalized := strings.ToLower(strings.TrimSpace(condition))
			if normalized == "" || claimContainsAmbiguityWords(normalized) {
				return false
			}
		}
		return true
	}
	if topic.Prerequisites.Status != fv.Confirmed || topic.Topic.Status != fv.Confirmed ||
		strings.TrimSpace(topic.SnapshotID) == "" || strings.TrimSpace(topic.SourceRef) == "" {
		return false
	}
	// Confirmed [] explicitly means that the trusted topic has no prerequisites.
	if len(topic.Prerequisites.Texts) == 0 {
		return true
	}
	if c.Conditions.Status != fv.Expressed || len(c.Conditions.Texts) == 0 {
		return false
	}
	claimConditions := strings.ToLower(strings.Join(c.Conditions.Texts, " "))
	for _, prerequisite := range topic.Prerequisites.Texts {
		expected := strings.ToLower(strings.TrimSpace(prerequisite))
		if expected == "" || !(strings.Contains(text, expected) || strings.Contains(claimConditions, expected)) {
			return false
		}
	}
	return true
}

func privateNegationExplicit(c fv.AtomicClaim, text string) bool {
	if strings.TrimSpace(c.Candidates.Subject) == "" && strings.TrimSpace(c.Candidates.Object) == "" {
		return false
	}
	return containsExplicitNegation(text)
}

func privateClaimAmbiguityText(answer string, c fv.AtomicClaim) string {
	parts := []string{
		c.ClaimText,
		c.Candidates.Subject,
		c.Candidates.Relation,
		c.Candidates.Object,
		c.Formula,
	}
	for _, span := range c.QuoteSpans {
		if span.Start >= 0 && span.End > span.Start && span.End <= len(answer) {
			parts = append(parts, answer[span.Start:span.End])
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func claimContainsAmbiguityWords(text string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range []string{
		"条件不明", "条件未知", "配置不明", "配置未知", "某些条件", "取决于配置",
		"不明确", "不确定", "无法判断", "可能不", "是否不", "unspecified",
		"unknown configuration", "depending on configuration", "unclear", "ambiguous",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func containsExplicitNegation(text string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "不") {
		for _, ambiguous := range []string{
			"不确定", "不明确", "不明", "不了解", "不一定", "是否不", "可能不",
		} {
			if strings.Contains(lower, ambiguous) {
				return false
			}
		}
		return true
	}
	for _, marker := range []string{
		" does not ", " doesn't ", " do not ", " don't ", " will not ", " won't ",
		" cannot ", " can't ", " never ", " is not ", " are not ", " no ",
	} {
		if strings.Contains(" "+lower+" ", marker) {
			return true
		}
	}
	return false
}

func convertPublicCandidate(old verificationRouteCandidate, requirement fv.ClaimVerificationRequirement) ClaimVerificationCandidateV2 {
	out := ClaimVerificationCandidateV2{
		ClaimID: old.ClaimID, Ordinal: old.Ordinal, Priority: old.Priority, Risk: old.Risk,
		Scope: requirement.Scope, Disposition: VerificationCandidateBlocked,
		Reason: old.Reason, RequiredDomains: slices.Clone(requirement.EvidenceDomains),
		MissingDomains: []fv.EvidenceDomain{}, RequiredMethods: slices.Clone(old.RequiredMethods),
		Rules: slices.Clone(old.Rules), RuleCoverage: old.RuleCoverage,
		QueryPlanKey: old.QueryPlanKey, Clarification: old.Clarification,
	}
	if old.Excluded {
		out.Disposition = VerificationCandidateExcluded
	}
	if old.Eligible {
		out.Disposition, out.PlanComplete = VerificationCandidateEligible, true
	}
	if !old.Eligible && !old.Excluded && len(out.RequiredMethods) != 0 {
		out.RequiredMethods = []fv.VerificationMethod{}
	}
	return out
}

func orderedDomains(domains []fv.EvidenceDomain) []fv.EvidenceDomain {
	out := make([]fv.EvidenceDomain, 0, 2)
	for _, domain := range []fv.EvidenceDomain{fv.EvidenceDomainPublic, fv.EvidenceDomainPrivate} {
		if slices.Contains(domains, domain) {
			out = append(out, domain)
		}
	}
	return out
}

func (r VerificationRouteCandidatesV2) Validate(answer string, req VerificationRouteRequestV2) error {
	if err := req.Requirements.Validate(answer, req.Extraction); err != nil {
		return err
	}
	if r.SchemaVersion != VerificationRouteCandidatesSchema ||
		r.InputRef != req.Extraction.InputRef ||
		r.ExtractionContentHash != req.Requirements.ExtractionContentHash ||
		r.RequirementContentHash != req.Requirements.ContentHash ||
		r.Candidates == nil || len(r.Candidates) != len(req.Extraction.Entries) {
		return fmt.Errorf("verification route v2: package binding mismatch")
	}
	eligibleCount := 0
	eligiblePriorities := map[int]bool{}
	for i, candidate := range r.Candidates {
		entry := req.Extraction.Entries[i]
		requirement := req.Requirements.Requirements[i]
		if candidate.ClaimID != entry.Claim.ClaimID || candidate.Ordinal != i || candidate.Scope != requirement.Scope ||
			!slices.Equal(candidate.RequiredDomains, requirement.EvidenceDomains) ||
			candidate.RequiredDomains == nil || candidate.MissingDomains == nil || candidate.RequiredMethods == nil ||
			candidate.Rules == nil {
			return fmt.Errorf("verification route v2 candidates[%d]: source binding mismatch", i)
		}
		if err := candidate.Risk.Validate(entry, candidate.Risk.ConflictRef); err != nil {
			return fmt.Errorf("verification route v2 candidates[%d]: %w", i, err)
		}
		switch candidate.Disposition {
		case VerificationCandidateEligible:
			eligiblePriorities[candidate.Priority] = true
			eligibleCount++
			if !candidate.PlanComplete || len(candidate.MissingDomains) != 0 || len(candidate.RequiredMethods) == 0 {
				return fmt.Errorf("verification route v2 candidates[%d]: incomplete eligible candidate", i)
			}
		case VerificationCandidateExcluded, VerificationCandidateBlocked, VerificationCandidateClarification:
			if candidate.PlanComplete {
				return fmt.Errorf("verification route v2 candidates[%d]: non-eligible plan marked complete", i)
			}
		default:
			return fmt.Errorf("verification route v2 candidates[%d]: invalid disposition", i)
		}
		seenDomains := map[fv.EvidenceDomain]bool{}
		for _, domain := range candidate.MissingDomains {
			if !slices.Contains(candidate.RequiredDomains, domain) || seenDomains[domain] {
				return fmt.Errorf("verification route v2 candidates[%d]: invalid missing domain", i)
			}
			seenDomains[domain] = true
		}
		seenMethods := map[fv.VerificationMethod]bool{}
		for _, method := range candidate.RequiredMethods {
			if seenMethods[method] {
				return fmt.Errorf("verification route v2 candidates[%d]: duplicate method", i)
			}
			seenMethods[method] = true
			switch method {
			case fv.MethodRule, fv.MethodRAG:
			case fv.MethodCodeRAG:
				if candidate.Scope != fv.ClaimScopePrivate && candidate.Scope != fv.ClaimScopeMixed {
					return fmt.Errorf("verification route v2 candidates[%d]: public CodeRAG", i)
				}
				if req.PrivateProject.Status != fv.ProjectAvailable {
					return fmt.Errorf("verification route v2 candidates[%d]: CodeRAG without available project", i)
				}
			default:
				return fmt.Errorf("verification route v2 candidates[%d]: unsupported method", i)
			}
		}
	}
	if len(eligiblePriorities) != eligibleCount {
		return fmt.Errorf("verification route v2: duplicate eligible priority")
	}
	for priority := 0; priority < eligibleCount; priority++ {
		if !eligiblePriorities[priority] {
			return fmt.Errorf("verification route v2: priorities are not contiguous")
		}
	}
	return nil
}
