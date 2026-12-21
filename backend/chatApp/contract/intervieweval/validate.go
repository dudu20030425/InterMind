package intervieweval

import (
	"fmt"
	"strings"
)

func requiredText(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s: must not be blank", field)
	}
	return nil
}

func (t DialogueTurn) Validate() error {
	if t.QuestionIndex <= 0 {
		return fmt.Errorf("question_index: must be positive")
	}
	if err := requiredText("question", t.Question); err != nil {
		return err
	}
	return requiredText("answer", t.Answer)
}

func (in AssessmentInput) Validate() error {
	if err := (DialogueTurn{in.QuestionIndex, in.Question, in.Answer}).Validate(); err != nil {
		return err
	}
	if err := requiredText("domain", in.Domain); err != nil {
		return err
	}
	if err := requiredText("difficulty", in.Difficulty); err != nil {
		return err
	}
	for i, turn := range in.History {
		if err := turn.Validate(); err != nil {
			return fmt.Errorf("history[%d]: %w", i, err)
		}
	}
	return nil
}

func (q QualityAssessment) Validate() error {
	for _, dimension := range []struct {
		name  string
		level QualityLevel
	}{
		{"completeness", q.Completeness},
		{"depth", q.Depth},
		{"reasoning", q.Reasoning},
		{"engineering", q.Engineering},
		{"innovation", q.Innovation},
	} {
		switch dimension.level {
		case QualitySufficient, QualityInsufficient, QualityNotApplicable:
		default:
			return fmt.Errorf("%s: invalid quality level %q", dimension.name, dimension.level)
		}
	}
	// Empty lists are valid; populated lists must contain meaningful text.
	for _, list := range []struct {
		name   string
		values []string
	}{
		{"strengths", q.Strengths},
		{"deficiencies", q.Deficiencies},
		{"follow_up_topics", q.FollowUpTopics},
	} {
		for i, value := range list.values {
			if err := requiredText(fmt.Sprintf("%s[%d]", list.name, i), value); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate checks the quote against the current answer without normalization.
// It validates consistency, not whether the verdict or explanation is true.
func (r FactCheckResult) Validate(answer string) error {
	if err := requiredText("quote", r.Quote); err != nil {
		return err
	}
	if !strings.Contains(answer, r.Quote) {
		return fmt.Errorf("quote: must occur verbatim in the current answer")
	}
	if err := requiredText("claim", r.Claim); err != nil {
		return err
	}
	switch r.ClaimType {
	case ClaimTypeDefinition, ClaimTypeFormula, ClaimTypePrinciple,
		ClaimTypeComplexity, ClaimTypeAPIBehavior, ClaimTypeOther:
	default:
		return fmt.Errorf("claim_type: invalid value %q", r.ClaimType)
	}
	switch r.Verdict {
	case VerdictCorrect, VerdictUnknown:
		if r.Severity != SeverityNone {
			return fmt.Errorf("severity: %s requires none", r.Verdict)
		}
	case VerdictIncorrect:
		switch r.Severity {
		case SeverityE1, SeverityE2, SeverityE3:
		default:
			return fmt.Errorf("severity: incorrect requires E1, E2 or E3")
		}
		if err := requiredText("correction", r.Correction); err != nil {
			return err
		}
	default:
		return fmt.Errorf("verdict: invalid value %q", r.Verdict)
	}
	// All verdicts require a reason, including why an unknown claim cannot be judged.
	return requiredText("reason", r.Reason)
}

func (f FactAssessment) Validate(answer string) error {
	switch f.Status {
	case FactStatusCompleted:
		if len(f.Claims) == 0 {
			return fmt.Errorf("claims: completed requires at least one claim")
		}
	case FactStatusNoCheckableClaims:
		if len(f.Claims) != 0 {
			return fmt.Errorf("claims: no_checkable_claims requires an empty list")
		}
	default:
		return fmt.Errorf("status: invalid value %q", f.Status)
	}
	for i, claim := range f.Claims {
		if err := claim.Validate(answer); err != nil {
			return fmt.Errorf("claims[%d]: %w", i, err)
		}
	}
	return nil
}

func (a AnswerAssessment) Validate(in AssessmentInput) error {
	if err := in.Validate(); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if a.QuestionIndex != in.QuestionIndex {
		return fmt.Errorf("question_index: got %d, want %d", a.QuestionIndex, in.QuestionIndex)
	}
	if err := a.Quality.Validate(); err != nil {
		return fmt.Errorf("quality: %w", err)
	}
	if err := a.Fact.Validate(in.Answer); err != nil {
		return fmt.Errorf("fact: %w", err)
	}
	return nil
}
