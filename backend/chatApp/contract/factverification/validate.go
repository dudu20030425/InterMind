package factverification

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func text(s string, required bool, limit int) error {
	if !utf8.ValidString(s) || len(s) > limit || (required && strings.TrimSpace(s) == "") {
		return fmt.Errorf("invalid, missing or oversized UTF-8 text (limit %d bytes)", limit)
	}
	return nil
}
func validateAnswer(answer string) error { return text(answer, true, MaxAnswerBytes) }

func (r InputRef) Validate(answer string) error {
	if r.Owner.UserID == 0 || r.Owner.ReportID == 0 || r.DialogueID == 0 || r.QuestionIndex <= 0 {
		return fmt.Errorf("input_ref: positive owner, dialogue and question identifiers required")
	}
	if err := text(r.Owner.SessionID, true, MaxIdentifierBytes); err != nil {
		return fmt.Errorf("session_id: %w", err)
	}
	if err := text(r.AttemptID, true, MaxIdentifierBytes); err != nil {
		return fmt.Errorf("attempt_id: %w", err)
	}
	h, err := AnswerHash(answer)
	if err != nil {
		return err
	}
	if r.AnswerHash != h {
		return fmt.Errorf("input_ref: answer_hash mismatch")
	}
	return nil
}

// LocateQuote counts overlapping matches left-to-right, one-based, at UTF-8
// rune boundaries. No normalization, trimming, or case folding is performed.
func LocateQuote(answer, quote string, occurrence int) (QuoteSpan, error) {
	if err := validateAnswer(answer); err != nil {
		return QuoteSpan{}, err
	}
	if err := text(quote, true, MaxAnswerBytes); err != nil {
		return QuoteSpan{}, fmt.Errorf("quote: %w", err)
	}
	if occurrence <= 0 {
		return QuoteSpan{}, fmt.Errorf("quote occurrence must be positive")
	}
	count := 0
	for start := range answer {
		if strings.HasPrefix(answer[start:], quote) {
			count++
			if count == occurrence {
				return QuoteSpan{start, start + len(quote)}, nil
			}
		}
	}
	return QuoteSpan{}, fmt.Errorf("quote occurrence %d not found", occurrence)
}
func (s QuoteSpan) Validate(answer, quote string) error {
	if err := validateAnswer(answer); err != nil {
		return err
	}
	if err := text(quote, true, MaxAnswerBytes); err != nil {
		return err
	}
	if err := spanBounds(answer, s); err != nil {
		return err
	}
	if answer[s.Start:s.End] != quote {
		return fmt.Errorf("quote span does not match exact quote")
	}
	return nil
}
func spanBounds(answer string, s QuoteSpan) error {
	if s.Start < 0 || s.Start >= s.End || s.End > len(answer) {
		return fmt.Errorf("quote span out of bounds")
	}
	if !utf8.RuneStart(answer[s.Start]) || (s.End < len(answer) && !utf8.RuneStart(answer[s.End])) {
		return fmt.Errorf("quote span splits UTF-8 rune")
	}
	return nil
}

// ValidateQuoteSpans rejects unsorted, duplicate and overlapping spans within
// one claim. Adjacent spans are allowed. LegacyQuote must equal the exact
// contiguous envelope, including intervening bytes, of the first to last span.
func ValidateQuoteSpans(answer string, spans []QuoteSpan, legacyQuote string) error {
	if err := validateAnswer(answer); err != nil {
		return err
	}
	if len(spans) == 0 || len(spans) > MaxSpans {
		return fmt.Errorf("quote_spans: expected 1..%d", MaxSpans)
	}
	for i, s := range spans {
		if err := spanBounds(answer, s); err != nil {
			return err
		}
		if strings.TrimSpace(answer[s.Start:s.End]) == "" {
			return fmt.Errorf("empty quote fragment")
		}
		if i > 0 && spans[i-1].End > s.Start {
			return fmt.Errorf("quote_spans: unsorted, duplicate or overlapping")
		}
	}
	return (QuoteSpan{spans[0].Start, spans[len(spans)-1].End}).Validate(answer, legacyQuote)
}
func validContext(status ContextStatus, hasText bool) bool {
	return (status == Expressed && hasText) || ((status == NotExpressed || status == ContextUnknown) && !hasText)
}

// validateContent excludes ClaimID, allowing server-side generation from a
// fully validated claim. Public Validate always recomputes and checks the ID.
func (c AtomicClaim) validateContent(answer string) error {
	if err := c.InputRef.Validate(answer); err != nil {
		return err
	}
	if c.Ordinal < 0 || c.Ordinal >= MaxClaims {
		return fmt.Errorf("ordinal out of range")
	}
	if err := ValidateQuoteSpans(answer, c.QuoteSpans, c.LegacyQuote); err != nil {
		return err
	}
	if err := text(c.ClaimText, true, MaxTextBytes); err != nil {
		return fmt.Errorf("claim_text: %w", err)
	}
	if err := text(c.ExtractionVersion, true, MaxIdentifierBytes); err != nil {
		return err
	}
	if err := text(c.ModelDeclaredProfile, false, MaxIdentifierBytes); err != nil {
		return err
	}
	for _, s := range []string{c.Candidates.Subject, c.Candidates.Relation, c.Candidates.Object, c.Candidates.Quantifier, c.Comparison, c.Formula, c.VersionContext.Text} {
		if err := text(s, false, MaxTextBytes); err != nil {
			return err
		}
	}
	switch c.ClaimType {
	case intervieweval.ClaimTypeDefinition, intervieweval.ClaimTypeFormula, intervieweval.ClaimTypePrinciple, intervieweval.ClaimTypeComplexity, intervieweval.ClaimTypeAPIBehavior, intervieweval.ClaimTypeOther:
	default:
		return fmt.Errorf("invalid claim_type")
	}
	switch c.SpeechAct {
	case Assertion, Opinion, Question, Hypothesis, Quotation, SpeechUnknown:
	default:
		return fmt.Errorf("invalid speech_act")
	}
	switch c.PublicCheckability {
	case PublicTechnical, PrivateProject, PublicNotApplicable, PublicUnknown:
	default:
		return fmt.Errorf("invalid public_checkability")
	}
	switch c.Criticality {
	case Core, Secondary, CriticalityUnknown:
	default:
		return fmt.Errorf("invalid criticality")
	}
	switch c.Negation {
	case Affirmed, Negated, NegationUnknown:
	default:
		return fmt.Errorf("invalid negation")
	}
	if c.Conditions.Texts == nil || len(c.Conditions.Texts) > MaxConditions || !validContext(c.Conditions.Status, len(c.Conditions.Texts) > 0) {
		return fmt.Errorf("inconsistent conditions")
	}
	for _, s := range c.Conditions.Texts {
		if err := text(s, true, MaxTextBytes); err != nil {
			return err
		}
	}
	if !validContext(c.VersionContext.Status, c.VersionContext.Text != "") {
		return fmt.Errorf("inconsistent version_context")
	}
	if c.VersionContext.Status == Expressed {
		return text(c.VersionContext.Text, true, MaxTextBytes)
	}
	return nil
}
func (c AtomicClaim) Validate(answer string) error {
	id, err := GenerateClaimID(answer, c)
	if err != nil {
		return err
	}
	if c.ClaimID != id {
		return fmt.Errorf("claim_id mismatch")
	}
	return nil
}

// Validate enforces provisional consistency. Without a public assertion this
// first-stage contract permits only unknown/none; project evidence is future work.
func (p PreliminaryLLM) Validate(speech SpeechAct, checkability PublicCheckability) error {
	switch speech {
	case Assertion, Opinion, Question, Hypothesis, Quotation, SpeechUnknown:
	default:
		return fmt.Errorf("invalid speech_act")
	}
	switch checkability {
	case PublicTechnical, PrivateProject, PublicNotApplicable, PublicUnknown:
	default:
		return fmt.Errorf("invalid public_checkability")
	}
	if err := text(p.Reason, true, MaxTextBytes); err != nil {
		return err
	}
	if err := text(p.Correction, false, MaxTextBytes); err != nil {
		return err
	}
	if (speech != Assertion || checkability != PublicTechnical) && p.Verdict != PreliminaryUnknown {
		return fmt.Errorf("non-public or non-assertive candidate requires unknown")
	}
	switch p.Verdict {
	case ProvisionalCorrect, PreliminaryUnknown:
		if p.Severity != SeverityNone || p.Correction != "" {
			return fmt.Errorf("correct/unknown requires none and empty correction")
		}
	case ProvisionalIncorrect:
		switch p.Severity {
		case SeverityE1, SeverityE2, SeverityE3:
		default:
			return fmt.Errorf("incorrect requires E1/E2/E3")
		}
		return text(p.Correction, true, MaxTextBytes)
	default:
		return fmt.Errorf("invalid preliminary verdict")
	}
	return nil
}
func (c ExtractionCoverage) Validate(candidateCount int) error {
	if candidateCount < 0 || candidateCount > MaxClaims {
		return fmt.Errorf("candidate count out of range")
	}
	if err := text(c.Reason, true, MaxTextBytes); err != nil {
		return err
	}
	switch c.Status {
	case DeclaredComplete, UncertainCandidates:
		if candidateCount == 0 {
			return fmt.Errorf("coverage requires candidates")
		}
	case NoCheckableClaims:
		if candidateCount != 0 {
			return fmt.Errorf("no_checkable_claims requires empty entries")
		}
	case DeclaredIncomplete:
	default:
		return fmt.Errorf("invalid coverage status")
	}
	return nil
}
func (e ExtractionEnvelope) Validate(answer string) error {
	if e.SchemaVersion != SchemaV1 {
		return fmt.Errorf("unsupported extraction schema")
	}
	if err := e.InputRef.Validate(answer); err != nil {
		return err
	}
	if err := text(e.ExtractionVersion, true, MaxIdentifierBytes); err != nil {
		return err
	}
	if err := text(e.ModelDeclaredProfile, false, MaxIdentifierBytes); err != nil {
		return err
	}
	if e.Entries == nil {
		return fmt.Errorf("entries must be [] rather than nil")
	}
	if err := e.Coverage.Validate(len(e.Entries)); err != nil {
		return err
	}
	uncertain := false
	for i, entry := range e.Entries {
		c := entry.Claim
		if c.Ordinal != i || c.InputRef != e.InputRef || c.ExtractionVersion != e.ExtractionVersion || c.ModelDeclaredProfile != e.ModelDeclaredProfile {
			return fmt.Errorf("entries[%d]: inconsistent binding, version, profile or ordinal", i)
		}
		if err := c.Validate(answer); err != nil {
			return fmt.Errorf("entries[%d]: %w", i, err)
		}
		if err := entry.Preliminary.Validate(c.SpeechAct, c.PublicCheckability); err != nil {
			return fmt.Errorf("entries[%d]: %w", i, err)
		}
		uncertain = uncertain || c.SpeechAct == SpeechUnknown || c.PublicCheckability == PublicUnknown || c.Criticality == CriticalityUnknown || c.ClaimType == intervieweval.ClaimTypeOther || entry.Preliminary.Verdict == PreliminaryUnknown
	}
	if e.Coverage.Status == UncertainCandidates && !uncertain {
		return fmt.Errorf("uncertain_candidates requires an uncertain candidate")
	}
	return nil
}
