package fact

import (
	"fmt"
	"strconv"

	"ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func atomicOccurrence(s string) (int, error) {
	if len(s) == 0 || s[0] < '1' || s[0] > '9' {
		return 0, fmt.Errorf("occurrence: canonical positive decimal required")
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("occurrence: canonical positive decimal required")
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("occurrence: integer overflow")
	}
	return n, nil
}

// ConvertAtomicDraft is a pure, all-or-error conversion, not an Agent execution.
// ref must be supplied by a trusted server caller. Structural validation cannot
// prove database ownership/authorization or bind question/history persistence.
// The returned envelope owns all its slices; callers must not mutate arguments
// concurrently with conversion. Direct DTO callers must obey nonnil collections.
func ConvertAtomicDraft(input intervieweval.AssessmentInput, ref fv.InputRef, draft DraftAssessment) (fv.ExtractionEnvelope, error) {
	var zero fv.ExtractionEnvelope
	if err := validateAtomicConversionBinding(input, ref); err != nil {
		return zero, err
	}
	if draft.Claims == nil || len(draft.Claims) > fv.MaxClaims {
		return zero, fmt.Errorf("atomic draft claims: missing collection or capacity exceeded")
	}
	e := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: fact_verifier.AtomicExtractionVersion, Coverage: fv.ExtractionCoverage{Status: fv.CoverageStatus(draft.CoverageStatus), Reason: draft.CoverageReason}, Entries: make([]fv.ExtractionEntry, 0, len(draft.Claims)), ModelDeclaredProfile: ""}
	for i, d := range draft.Claims {
		if len(d.Quotes) == 0 || len(d.Quotes) > fv.MaxSpans {
			return zero, fmt.Errorf("atomic claims[%d].quotes: expected 1..%d", i, fv.MaxSpans)
		}
		if d.ConditionTexts == nil || len(d.ConditionTexts) > fv.MaxConditions {
			return zero, fmt.Errorf("atomic claims[%d].condition_texts: missing collection or capacity exceeded", i)
		}
		spans := make([]fv.QuoteSpan, 0, len(d.Quotes))
		for j, q := range d.Quotes {
			n, err := atomicOccurrence(q.Occurrence)
			if err != nil {
				return zero, fmt.Errorf("atomic claims[%d].quotes[%d]: %w", i, j, err)
			}
			s, err := fv.LocateQuote(input.Answer, q.Quote, n)
			if err != nil {
				return zero, fmt.Errorf("atomic claims[%d].quotes[%d]: %w", i, j, err)
			}
			// Each span is proven in bounds before slicing; keep supplied order.
			if j > 0 && spans[j-1].End > s.Start {
				return zero, fmt.Errorf("atomic claims[%d].quotes[%d]: unsorted, duplicate or overlapping", i, j)
			}
			spans = append(spans, s)
		}
		legacy := input.Answer[spans[0].Start:spans[len(spans)-1].End]
		if err := fv.ValidateQuoteSpans(input.Answer, spans, legacy); err != nil {
			return zero, fmt.Errorf("atomic claims[%d].quotes: %w", i, err)
		}
		c := fv.AtomicClaim{Ordinal: i, InputRef: ref, QuoteSpans: spans, LegacyQuote: legacy, ClaimText: d.Claim, ClaimType: intervieweval.ClaimType(d.ClaimType), Candidates: fv.CandidateSemantics{Subject: d.Subject, Relation: d.Relation, Object: d.Object, Quantifier: d.Quantifier}, Negation: fv.Negation(d.Negation), Conditions: fv.Conditions{Status: fv.ContextStatus(d.ConditionStatus), Texts: append([]string{}, d.ConditionTexts...)}, VersionContext: fv.VersionContext{Status: fv.ContextStatus(d.VersionStatus), Text: d.VersionText}, Comparison: d.ComparisonText, Formula: d.FormulaText, SpeechAct: fv.SpeechAct(d.SpeechAct), PublicCheckability: fv.PublicCheckability(d.PublicCheckability), Criticality: fv.Criticality(d.ImportanceHint), ExtractionVersion: fact_verifier.AtomicExtractionVersion, ModelDeclaredProfile: ""}
		id, err := fv.GenerateClaimID(input.Answer, c)
		if err != nil {
			return zero, fmt.Errorf("atomic claims[%d]: %w", i, err)
		}
		c.ClaimID = id
		p := fv.PreliminaryLLM{Verdict: fv.PreliminaryVerdict(d.PreliminaryVerdict), Severity: fv.PreliminarySeverity(d.PreliminarySeverity), Reason: d.Reason, Correction: d.Correction}
		e.Entries = append(e.Entries, fv.ExtractionEntry{Claim: c, Preliminary: p})
	}
	if err := e.Validate(input.Answer); err != nil {
		return zero, fmt.Errorf("atomic envelope: %w", err)
	}
	if _, err := fv.CanonicalEncode(input.Answer, e); err != nil {
		return zero, fmt.Errorf("atomic canonical: %w", err)
	}
	return e, nil
}

func validateAtomicConversionBinding(input intervieweval.AssessmentInput, ref fv.InputRef) error {
	if _, err := BuildAtomicExtractionInput(input); err != nil {
		return err
	}
	if err := ref.Validate(input.Answer); err != nil {
		return fmt.Errorf("atomic input_ref: %w", err)
	}
	if ref.QuestionIndex != input.QuestionIndex {
		return fmt.Errorf("atomic input_ref: question_index mismatch")
	}
	return nil
}

type ClassifiedAtomicExtraction struct {
	Extraction   fv.ExtractionEnvelope
	Requirements fv.VerificationRequirementEnvelope
}

// ConvertAtomicDraftV2 first produces the unchanged V1 AtomicClaim shape, then
// binds V2 scope classifications to generated ClaimIDs. The model cannot supply
// a claim identity, project identity, snapshot or authorization result.
func ConvertAtomicDraftV2(input intervieweval.AssessmentInput, ref fv.InputRef, draft DraftAssessmentV2) (ClassifiedAtomicExtraction, error) {
	result, _, err := convertAtomicDraftV2Partial(input, ref, draft)
	return result, err
}

func convertAtomicDraftV2Partial(
	input intervieweval.AssessmentInput,
	ref fv.InputRef,
	draft DraftAssessmentV2,
) (ClassifiedAtomicExtraction, int, error) {
	var zero ClassifiedAtomicExtraction
	if draft.Claims == nil || len(draft.Claims) > fv.MaxClaims {
		return zero, 0, fmt.Errorf("atomic v2 draft claims: missing collection or capacity exceeded")
	}
	if err := validateAtomicConversionBinding(input, ref); err != nil {
		return zero, 0, err
	}
	coverage := fv.ExtractionCoverage{
		Status: fv.CoverageStatus(draft.CoverageStatus),
		Reason: draft.CoverageReason,
	}
	if err := coverage.Validate(len(draft.Claims)); err != nil {
		return zero, 0, fmt.Errorf("atomic v2 coverage: %w", err)
	}
	legacy := DraftAssessment{
		CoverageStatus: draft.CoverageStatus,
		CoverageReason: draft.CoverageReason,
		Claims:         make([]DraftClaim, 0, len(draft.Claims)),
	}
	classifications := make([]fv.ClaimRequirementDraft, 0, len(draft.Claims))
	rejected := 0
	for i, claim := range draft.Claims {
		scope := fv.ClaimScope(claim.VerificationScope)
		if !scope.Valid() {
			return zero, rejected, fmt.Errorf("atomic v2 claims[%d]: invalid verification_scope", i)
		}
		domains := atomicEvidenceDomains(claim.EvidenceDomains)
		for _, domain := range domains {
			if !domain.Valid() {
				return zero, rejected, fmt.Errorf("atomic v2 claims[%d]: invalid evidence domain", i)
			}
		}
		if err := validateAtomicDraftV2ClaimShape(input, ref, i, claim, scope, domains); err != nil {
			return zero, rejected, err
		}
		quotes, ok := normalizeAtomicDraftClaimQuotes(input.Answer, claim.Quotes)
		if !ok {
			rejected++
			continue
		}
		legacyClaim := atomicDraftClaimV2ToLegacy(claim, scope)
		legacyClaim.Quotes = quotes
		legacy.Claims = append(legacy.Claims, legacyClaim)
		classifications = append(classifications, fv.ClaimRequirementDraft{Scope: scope, EvidenceDomains: domains})
	}
	if len(draft.Claims) > 0 && len(legacy.Claims) == 0 {
		return zero, rejected, fmt.Errorf("atomic v2 claims.quotes: no quote-valid claims remain")
	}
	if rejected > 0 {
		legacy.CoverageStatus = string(fv.DeclaredIncomplete)
		legacy.CoverageReason = "one or more Claims failed quote provenance validation; remaining Claims were independently validated"
	}
	extraction, err := ConvertAtomicDraft(input, ref, legacy)
	if err != nil {
		return zero, rejected, err
	}
	extraction.ExtractionVersion = fact_verifier.AtomicExtractionVersionV2
	for i := range extraction.Entries {
		extraction.Entries[i].Claim.ExtractionVersion = fact_verifier.AtomicExtractionVersionV2
	}
	if err := extraction.Validate(input.Answer); err != nil {
		return zero, rejected, fmt.Errorf("atomic v2 extraction: %w", err)
	}
	requirements, err := fv.NewVerificationRequirementEnvelope(input.Answer, extraction, classifications)
	if err != nil {
		return zero, rejected, err
	}
	return ClassifiedAtomicExtraction{Extraction: extraction, Requirements: requirements}, rejected, nil
}

func publicCheckabilityForScope(scope fv.ClaimScope) string {
	switch scope {
	case fv.ClaimScopePublic:
		return string(fv.PublicTechnical)
	case fv.ClaimScopePrivate:
		return string(fv.PrivateProject)
	case fv.ClaimScopeNonAssertion, fv.ClaimScopeNotApplicable:
		return string(fv.PublicNotApplicable)
	default:
		return string(fv.PublicUnknown)
	}
}
