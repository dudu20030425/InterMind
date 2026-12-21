package fact

import (
	"strings"
	"unicode/utf8"
)

// projectCompoundSeparators are deliberately limited to explicit clause
// boundaries. Enumeration commas and ordinary causal continuations are kept.
var projectCompoundSeparators = []string{
	"，并且",
	"，同时",
	"，而且",
	"，且",
	"；",
	", and ",
	";",
}

// expandProjectAtomicDraftClaims performs one bounded structural repair when a
// model ignores the single-predicate instruction. It never invents content:
// each piece remains backed by the model's original quote and statement.
func expandProjectAtomicDraftClaims(
	claims []DraftClaimV2,
	focus *AtomicExtractionFocus,
) []DraftClaimV2 {
	out := make([]DraftClaimV2, 0, len(claims))
	for _, claim := range claims {
		parts, ok := projectCompoundClaimParts(claim, focus)
		if !ok {
			out = append(out, claim)
			continue
		}
		out = append(out, buildProjectCompoundClaimParts(claim, parts)...)
	}
	return out
}

func projectCompoundClaimParts(
	claim DraftClaimV2,
	focus *AtomicExtractionFocus,
) ([]string, bool) {
	if focus == nil || !focus.ProjectGrounded || focus.CorrectionFocused ||
		claim.SpeechAct != "assertion" ||
		claim.ConditionStatus != "not_expressed" || len(claim.ConditionTexts) != 0 ||
		claim.VersionStatus != "not_expressed" || strings.TrimSpace(claim.VersionText) != "" ||
		strings.TrimSpace(claim.ComparisonText) != "" || strings.TrimSpace(claim.FormulaText) != "" ||
		strings.TrimSpace(claim.Subject) == "" {
		return nil, false
	}
	parts := splitProjectCompoundClaim(claim.Claim)
	if len(parts) < 2 || len(parts) > MaxProjectAtomicClaims {
		return nil, false
	}
	seen := map[string]bool{}
	for _, part := range parts {
		if utf8.RuneCountInString(part) < 8 {
			return nil, false
		}
		key := strings.Join(strings.Fields(strings.ToLower(part)), " ")
		if key == "" || seen[key] {
			return nil, false
		}
		seen[key] = true
	}
	if projectCompoundDropsCondition(parts) {
		return nil, false
	}
	return parts, true
}

// A condition that appears only in an earlier clause would silently attach to
// one split Claim and disappear from the next. In that shape the clauses form
// one conditional behavior chain, so the deterministic splitter keeps the
// model's original complete Claim.
func projectCompoundDropsCondition(parts []string) bool {
	conditionSeen := false
	for _, part := range parts {
		hasCondition := strings.Contains(part, "时") ||
			strings.Contains(part, "当") ||
			strings.Contains(part, "如果") ||
			strings.Contains(part, "若") ||
			strings.Contains(" "+strings.ToLower(part)+" ", " when ") ||
			strings.Contains(" "+strings.ToLower(part)+" ", " if ")
		if conditionSeen && !hasCondition {
			return true
		}
		if hasCondition {
			conditionSeen = true
		}
	}
	return false
}

func splitProjectCompoundClaim(text string) []string {
	rest := strings.TrimSpace(text)
	if rest == "" {
		return nil
	}
	parts := []string{}
	for {
		index, separator := nextProjectCompoundSeparator(rest)
		if index < 0 {
			break
		}
		left := trimProjectCompoundPart(rest[:index])
		right := strings.TrimSpace(rest[index+len(separator):])
		if left == "" || right == "" {
			return []string{strings.TrimSpace(text)}
		}
		parts = append(parts, left)
		rest = right
	}
	rest = trimProjectCompoundPart(rest)
	if rest == "" {
		return nil
	}
	parts = append(parts, rest)
	return parts
}

func nextProjectCompoundSeparator(text string) (int, string) {
	bestIndex, bestSeparator := -1, ""
	for _, separator := range projectCompoundSeparators {
		searchFrom := 0
		for {
			relative := strings.Index(text[searchFrom:], separator)
			if relative < 0 {
				break
			}
			index := searchFrom + relative
			if strings.Count(text[:index], "`")%2 == 1 {
				searchFrom = index + len(separator)
				continue
			}
			if bestIndex < 0 || index < bestIndex ||
				index == bestIndex && len(separator) > len(bestSeparator) {
				bestIndex, bestSeparator = index, separator
			}
			break
		}
	}
	return bestIndex, bestSeparator
}

func trimProjectCompoundPart(value string) string {
	return strings.TrimSpace(strings.Trim(value, " \t\r\n,，;；:："))
}

func buildProjectCompoundClaimParts(
	claim DraftClaimV2,
	parts []string,
) []DraftClaimV2 {
	subject := strings.TrimSpace(claim.Subject)
	negated := make([]bool, len(parts))
	negatedCount := 0
	for i, part := range parts {
		negated[i] = projectClauseHasNegation(part)
		if negated[i] {
			negatedCount++
		}
	}
	mixedPolarity := negatedCount > 0 && negatedCount < len(parts)
	out := make([]DraftClaimV2, 0, len(parts))
	for i, part := range parts {
		text := part
		if i > 0 && !strings.HasPrefix(text, subject) {
			text = subject + " " + text
		}
		relation := strings.TrimSpace(text)
		if strings.HasPrefix(relation, subject) {
			relation = strings.TrimSpace(strings.TrimPrefix(relation, subject))
		}
		relation = trimProjectCompoundPart(relation)
		if relation == "" {
			relation = part
		}
		item := claim
		item.Quotes = append([]DraftQuote(nil), claim.Quotes...)
		item.EvidenceDomains = append([]string(nil), claim.EvidenceDomains...)
		item.Claim = text
		item.Subject = subject
		item.Relation = relation
		item.Object = ""
		item.Quantifier = ""
		if mixedPolarity {
			if negated[i] {
				item.Negation = "negated"
			} else {
				item.Negation = "affirmed"
			}
		}
		item.ConditionStatus = "not_expressed"
		item.ConditionTexts = []string{}
		item.VersionStatus = "not_expressed"
		item.VersionText = ""
		item.ComparisonText = ""
		item.FormulaText = ""
		item.PreliminaryVerdict = "unknown"
		item.PreliminarySeverity = "none"
		item.Correction = ""
		if strings.TrimSpace(item.Reason) == "" {
			item.Reason = "project atomic compound split"
		}
		out = append(out, item)
	}
	return out
}

func projectClauseHasNegation(text string) bool {
	lower := strings.ToLower(text)
	for _, neutral := range []string{
		"是否", "不同", "不断", "不仅", "不过", "不管", "无论",
	} {
		lower = strings.ReplaceAll(lower, neutral, " ")
	}
	for _, marker := range []string{"不", "未", "没", "无", "非"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	for _, marker := range []string{
		" not ", " never ", " cannot ", " without ", " isn't ", " doesn't ", " did not ", " does not ",
	} {
		if strings.Contains(" "+lower+" ", marker) {
			return true
		}
	}
	return false
}
