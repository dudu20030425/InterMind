package fact

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func atomicEvidenceDomains(values []string) []fv.EvidenceDomain {
	domains := make([]fv.EvidenceDomain, 0, len(values))
	for _, value := range values {
		domains = append(domains, fv.EvidenceDomain(value))
	}
	return domains
}

func atomicDraftClaimV2ToLegacy(claim DraftClaimV2, scope fv.ClaimScope) DraftClaim {
	return DraftClaim{
		Quotes:              append([]DraftQuote{}, claim.Quotes...),
		Claim:               claim.Claim,
		ClaimType:           claim.ClaimType,
		Subject:             claim.Subject,
		Relation:            claim.Relation,
		Object:              claim.Object,
		Quantifier:          claim.Quantifier,
		Negation:            claim.Negation,
		ConditionStatus:     claim.ConditionStatus,
		ConditionTexts:      append([]string{}, claim.ConditionTexts...),
		VersionStatus:       claim.VersionStatus,
		VersionText:         claim.VersionText,
		ComparisonText:      claim.ComparisonText,
		FormulaText:         claim.FormulaText,
		SpeechAct:           claim.SpeechAct,
		PublicCheckability:  publicCheckabilityForScope(scope),
		ImportanceHint:      claim.ImportanceHint,
		PreliminaryVerdict:  claim.PreliminaryVerdict,
		PreliminarySeverity: claim.PreliminarySeverity,
		Reason:              claim.Reason,
		Correction:          claim.Correction,
	}
}

// validateAtomicDraftV2ClaimShape validates every non-quote field before quote
// isolation. A malformed Claim envelope must still reject the whole batch even
// when that Claim also carries an invalid quote.
func validateAtomicDraftV2ClaimShape(
	input intervieweval.AssessmentInput,
	ref fv.InputRef,
	index int,
	claim DraftClaimV2,
	scope fv.ClaimScope,
	domains []fv.EvidenceDomain,
) error {
	dummy, err := atomicStructuralValidationQuote(input.Answer)
	if err != nil {
		return err
	}
	legacyClaim := atomicDraftClaimV2ToLegacy(claim, scope)
	legacyClaim.Quotes = []DraftQuote{dummy}
	extraction, err := ConvertAtomicDraft(input, ref, DraftAssessment{
		CoverageStatus: string(fv.DeclaredIncomplete),
		CoverageReason: "structural validation only",
		Claims:         []DraftClaim{legacyClaim},
	})
	if err != nil {
		return fmt.Errorf("atomic v2 claims[%d] structure: %w", index, err)
	}
	extraction.ExtractionVersion = fact_verifier.AtomicExtractionVersionV2
	extraction.Entries[0].Claim.ExtractionVersion = fact_verifier.AtomicExtractionVersionV2
	if _, err := fv.NewVerificationRequirementEnvelope(
		input.Answer,
		extraction,
		[]fv.ClaimRequirementDraft{{Scope: scope, EvidenceDomains: domains}},
	); err != nil {
		return fmt.Errorf("atomic v2 claims[%d] structure: %w", index, err)
	}
	return nil
}

func atomicStructuralValidationQuote(answer string) (DraftQuote, error) {
	for _, r := range answer {
		if unicode.IsSpace(r) {
			continue
		}
		quote := string(r)
		if _, err := fv.LocateQuote(answer, quote, 1); err == nil {
			return DraftQuote{Quote: quote, Occurrence: "1"}, nil
		}
	}
	return DraftQuote{}, fmt.Errorf("atomic quote validation: no non-whitespace quote in answer")
}

// normalizeAtomicDraftClaimQuotes preserves exact provenance and resolves only
// duplicate or overlapping intervals. Every original DraftQuote is first
// located verbatim in the candidate answer; any failed Quote rejects only its
// owning Claim at the caller.
func normalizeAtomicDraftClaimQuotes(answer string, quotes []DraftQuote) ([]DraftQuote, bool) {
	if len(quotes) == 0 || len(quotes) > fv.MaxSpans {
		return nil, false
	}
	spans := make([]fv.QuoteSpan, 0, len(quotes))
	for _, quote := range quotes {
		occurrence, err := atomicOccurrence(quote.Occurrence)
		if err != nil {
			return nil, false
		}
		span, err := fv.LocateQuote(answer, quote.Quote, occurrence)
		if err != nil {
			return nil, false
		}
		spans = append(spans, span)
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].End > spans[j].End
	})
	merged := make([]fv.QuoteSpan, 0, len(spans))
	for _, span := range spans {
		if len(merged) == 0 {
			merged = append(merged, span)
			continue
		}
		last := &merged[len(merged)-1]
		if span.Start == last.Start && span.End == last.End {
			continue
		}
		if span.Start < last.End {
			if span.End > last.End {
				last.End = span.End
			}
			continue
		}
		merged = append(merged, span)
	}
	normalized := make([]DraftQuote, 0, len(merged))
	for _, span := range merged {
		quote := answer[span.Start:span.End]
		occurrence, err := atomicQuoteOccurrenceAt(answer, quote, span)
		if err != nil {
			return nil, false
		}
		normalized = append(normalized, DraftQuote{
			Quote:      quote,
			Occurrence: strconv.Itoa(occurrence),
		})
	}
	return normalized, true
}

// atomicQuoteOccurrenceAt returns the exact one-based occurrence that
// fv.LocateQuote will resolve back to target. It counts overlapping matches in
// the same left-to-right order as the contract implementation.
func atomicQuoteOccurrenceAt(answer, quote string, target fv.QuoteSpan) (int, error) {
	if err := target.Validate(answer, quote); err != nil {
		return 0, err
	}
	count := 0
	for start := range answer {
		if start > target.Start {
			break
		}
		if strings.HasPrefix(answer[start:], quote) {
			count++
			if start == target.Start {
				if start+len(quote) != target.End {
					return 0, fmt.Errorf("atomic quote span mismatch")
				}
				return count, nil
			}
		}
	}
	return 0, fmt.Errorf("atomic quote occurrence not found")
}
