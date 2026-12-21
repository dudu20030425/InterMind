package fact

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

var explicitEnglishCondition = regexp.MustCompile(`(?i)\b(?:if|provided that|assuming)\b`)

// simplifyProjectAtomicDraft is the bounded server-side selection for a
// ProjectGrounded turn. The model already receives the same focus, but the
// server still enforces the limit and removes non-verifiable or duplicate
// rows. It never invents, rewrites or merges model claims.
func simplifyProjectAtomicDraft(
	draft DraftAssessmentV2,
	focus *AtomicExtractionFocus,
) DraftAssessmentV2 {
	if focus == nil || !focus.ProjectGrounded {
		draft.Claims = append([]DraftClaimV2(nil), draft.Claims...)
		return draft
	}
	originalCount := len(draft.Claims)
	expandedClaims := expandProjectAtomicDraftClaims(draft.Claims, focus)
	limit := projectAtomicClaimLimit(focus)
	type rankedClaim struct {
		claim     DraftClaimV2
		index     int
		score     int
		topical   int
		textRunes int
	}
	primary := make([]rankedClaim, 0, len(expandedClaims))
	fallbackPublic := make([]rankedClaim, 0, len(expandedClaims))
	seen := map[string]bool{}
	for index, claim := range expandedClaims {
		if !projectAtomicClaimSelectable(claim) {
			continue
		}
		claim = normalizeProjectAtomicDraftClaim(claim, focus)
		target := &primary
		if claim.VerificationScope == "public" {
			target = &fallbackPublic
		}
		key := normalizedAtomicClaimText(claim)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		score, topical := scoreProjectAtomicClaim(claim, focus)
		*target = append(*target, rankedClaim{
			claim: claim, index: index, score: score, topical: topical,
			textRunes: len([]rune(strings.TrimSpace(claim.Claim))),
		})
	}
	ranked := primary
	if len(ranked) == 0 {
		ranked = fallbackPublic
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].topical != ranked[j].topical {
			return ranked[i].topical > ranked[j].topical
		}
		if focus.CorrectionFocused && ranked[i].textRunes != ranked[j].textRunes {
			// A correction should be one complete proposition. For otherwise
			// equal relevance, prefer the claim that preserves more of the
			// correction instead of a micro-fragment.
			return ranked[i].textRunes > ranked[j].textRunes
		}
		return ranked[i].index < ranked[j].index
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	kept := make([]DraftClaimV2, 0, len(ranked))
	for _, item := range ranked {
		kept = append(kept, item.claim)
	}
	draft.Claims = kept
	switch {
	case len(kept) == 0:
		draft.CoverageStatus = "no_checkable_claims"
		draft.CoverageReason = "项目事实简化后没有可核验的私有或混合技术断言。"
	case originalCount > len(kept) || draft.CoverageStatus != "declared_complete":
		draft.CoverageStatus = "declared_incomplete"
		draft.CoverageReason = "项目事实核验仅保留最关键的 Claim，其余陈述不要求逐条核验。"
	}
	return draft
}

func normalizeProjectAtomicDraftClaim(claim DraftClaimV2, focus *AtomicExtractionFocus) DraftClaimV2 {
	claim = recoverExplicitProjectBranchConditions(claim, focus)
	preserveExplicit := focus != nil && focus.ProjectGrounded &&
		explicitProjectBranchConditionPresent(claim)
	if claim.ConditionStatus == "expressed" && len(claim.ConditionTexts) > 0 {
		allCoreContent := true
		for _, condition := range claim.ConditionTexts {
			if focus != nil && focus.Targeted {
				if !targetedConditionBelongsClaim(condition, claim.Relation, claim.Object, claim.FormulaText) {
					allCoreContent = false
					break
				}
			} else {
				normalized := normalizedAtomicField(condition)
				coreText := normalizedAtomicField(strings.Join([]string{claim.Object, claim.FormulaText}, " "))
				if normalized == "" || !strings.Contains(coreText, normalized) {
					allCoreContent = false
					break
				}
			}
		}
		if allCoreContent && !preserveExplicit {
			claim.ConditionStatus = "not_expressed"
			claim.ConditionTexts = []string{}
		}
	}
	if claim.VersionStatus == "expressed" && !atomicConcreteVersion(claim.VersionText) {
		claim.VersionStatus = "not_expressed"
		claim.VersionText = ""
	}
	switch claim.VerificationScope {
	case "private":
		claim.EvidenceDomains = []string{"private_project"}
	case "mixed":
		claim.EvidenceDomains = []string{"public_technical", "private_project"}
	case "public":
		claim.EvidenceDomains = []string{"public_technical"}
	}
	if claim.VerificationScope == "private" || claim.VerificationScope == "mixed" {
		// Preliminary output is never final or routing authority. The strict
		// contract reserves provisional verdicts for public technical claims;
		// reconcile occasional model drift before structural conversion.
		claim.PreliminaryVerdict = "unknown"
		claim.PreliminarySeverity = "none"
		claim.Correction = ""
		if strings.TrimSpace(claim.Reason) == "" {
			claim.Reason = "项目事实等待可信源码核验。"
		}
	}
	return claim
}

// recoverExplicitProjectBranchConditions retains clear branch guards from the
// exact candidate wording when a fixed-project extraction omitted the
// structured Condition fields. It never invents text and deliberately rejects
// runtime/configuration uncertainty, which must stay conditions_missing.
func recoverExplicitProjectBranchConditions(
	claim DraftClaimV2,
	focus *AtomicExtractionFocus,
) DraftClaimV2 {
	if focus == nil || !focus.ProjectGrounded ||
		claim.VerificationScope != "private" && claim.VerificationScope != "mixed" ||
		claim.ConditionStatus == "unknown" ||
		claim.ConditionStatus == "expressed" && len(claim.ConditionTexts) > 0 {
		return claim
	}
	texts := make([]string, 0, len(claim.Quotes)+1)
	for _, quote := range claim.Quotes {
		texts = append(texts, quote.Quote)
	}
	texts = append(texts, claim.Claim)
	recovered := explicitProjectConditionClauses(texts, claim)
	if len(recovered) == 0 {
		return claim
	}
	claim.ConditionStatus = "expressed"
	claim.ConditionTexts = recovered
	return claim
}

func explicitProjectBranchConditionPresent(claim DraftClaimV2) bool {
	texts := []string{claim.Claim}
	for _, quote := range claim.Quotes {
		texts = append(texts, quote.Quote)
	}
	return len(explicitProjectConditionClauses(texts, claim)) > 0
}

func explicitProjectConditionClauses(
	texts []string,
	claim DraftClaimV2,
) []string {
	out := make([]string, 0, fv.MaxConditions)
	seen := map[string]bool{}
	for _, text := range texts {
		found := false
		for _, condition := range explicitConditionClauses(text) {
			key := normalizedAtomicField(condition)
			if key == "" || seen[key] ||
				explicitConditionUnclear(condition) ||
				!explicitConditionBelongsToClaim(condition, claim) {
				continue
			}
			seen[key] = true
			out = append(out, condition)
			found = true
			if len(out) == fv.MaxConditions {
				return out
			}
		}
		// Prefer the original Quote; only fall back to Claim wording when the
		// higher-fidelity source did not yield a valid explicit condition.
		if found {
			return out
		}
	}
	return out
}

func explicitConditionClauses(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	segments := strings.FieldsFunc(text, func(r rune) bool {
		return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, 2)
	for _, segment := range segments {
		condition := explicitChineseConditionPrefix(segment)
		if condition != "" {
			out = append(out, condition)
		}
		if short := explicitShortChineseCondition(segment); short != "" &&
			normalizedAtomicField(short) != normalizedAtomicField(condition) {
			out = append(out, short)
		}
		if condition == "" && len(out) == 0 {
			if loc := explicitEnglishCondition.FindStringIndex(segment); loc != nil {
				if english := trimExplicitCondition(segment[loc[0]:]); english != "" {
					out = append(out, english)
				}
			}
		}
	}
	return out
}

func explicitChineseConditionPrefix(segment string) string {
	start := -1
	for _, marker := range []string{"如果", "若", "仅当"} {
		if index := strings.Index(segment, marker); index >= 0 &&
			(start < 0 || index < start) {
			start = index
		}
	}
	if start < 0 {
		return ""
	}
	return trimExplicitCondition(segment[start:])
}

func explicitShortChineseCondition(segment string) string {
	for _, marker := range []string{"只有", "只要", "仅"} {
		index := strings.Index(segment, marker)
		if index < 0 {
			continue
		}
		if marker == "仅" && index > 0 {
			prefix := []rune(strings.TrimSpace(segment[:index]))
			if len(prefix) > 0 && prefix[len(prefix)-1] == '不' {
				continue
			}
		}
		tail := segment[index:]
		end := strings.Index(tail, "时")
		if end < 0 {
			continue
		}
		value := strings.TrimSpace(tail[:end+len("时")])
		if len([]rune(value)) >= 3 {
			return value
		}
	}
	return ""
}

func trimExplicitCondition(value string) string {
	value = strings.TrimSpace(value)
	cut := len(value)
	for _, marker := range []string{"，", ",", "；", ";", "。", "\n", "\r", "则", " then "} {
		if index := strings.Index(strings.ToLower(value), marker); index >= 0 && index < cut {
			cut = index
		}
	}
	value = strings.TrimSpace(value[:cut])
	value = strings.Trim(value, " \t\r\n，,；;。:：")
	if len([]rune(value)) < 3 || strings.TrimSpace(value) == "" {
		return ""
	}
	return value
}

func explicitConditionUnclear(condition string) bool {
	lower := strings.ToLower(condition)
	for _, marker := range []string{
		"可能", "也许", "大概", "取决于", "依赖配置", "依赖于配置",
		"某些条件", "条件不明", "条件未知", "配置不明", "配置未知",
		"不确定", "不明确", "未知", "配置", "开关", "环境", "运行时",
		"线上", "生产", "unspecified", "unknown", "depending", "maybe",
		"unclear", "ambiguous", "config", "enabled", "disabled", "flag",
		"setting", "runtime", "environment", "production",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func explicitConditionBelongsToClaim(condition string, claim DraftClaimV2) bool {
	claimText := strings.ToLower(strings.TrimSpace(strings.Join([]string{
		claim.Claim, claim.Subject, claim.Relation, claim.Object, claim.FormulaText,
	}, " ")))
	if claimText == "" {
		return false
	}
	if normalized := normalizedAtomicField(condition); normalized != "" &&
		strings.Contains(claimText, normalized) {
		return true
	}
	conditionIDs, conditionGrams := atomicFocusFeatures(strings.ToLower(condition))
	claimIDs, claimGrams := atomicFocusFeatures(claimText)
	if len(conditionIDs) > 0 {
		for identifier := range conditionIDs {
			if _, ok := claimIDs[identifier]; ok {
				return true
			}
		}
		return false
	}
	shared := 0
	for gram := range conditionGrams {
		if _, ok := claimGrams[gram]; ok {
			shared++
		}
	}
	return shared >= 2
}

// targetedConditionBelongsClaim recognizes the common model fluctuation where
// a tested input/step is written once in relation/object and again in
// condition_texts with slightly different wording. True external configuration
// and branch preconditions are retained.
func targetedConditionBelongsClaim(condition, relation, object, formula string) bool {
	normalizedCondition := normalizedAtomicField(condition)
	if normalizedCondition == "" {
		return false
	}
	for _, external := range []string{
		"启用", "开启", "配置", "开关", "模式", "分支", "环境", "假设",
		"enabled", "disabled", "config", "mode", "branch", "environment", "feature", "flag",
	} {
		if strings.Contains(normalizedCondition, external) {
			return false
		}
	}
	coreText := strings.Join([]string{relation, object, formula}, " ")
	if strings.Contains(normalizedAtomicField(coreText), normalizedCondition) {
		return true
	}
	conditionIDs, conditionGrams := atomicFocusFeatures(condition)
	coreIDs, coreGrams := atomicFocusFeatures(coreText)
	sharedIDs, sharedGrams := 0, 0
	for value := range conditionIDs {
		if _, ok := coreIDs[value]; ok {
			sharedIDs++
		}
	}
	for value := range conditionGrams {
		if _, ok := coreGrams[value]; ok {
			sharedGrams++
		}
	}
	if len(conditionIDs) > 0 && sharedIDs > 0 {
		return true
	}
	return sharedGrams >= 2 || len(conditionGrams) > 0 && sharedGrams*2 >= len(conditionGrams)
}

func normalizedAtomicField(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(value))), " ")
}

func atomicConcreteVersion(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	if lower == "" {
		return false
	}
	for _, r := range lower {
		if unicode.IsDigit(r) {
			return true
		}
	}
	for _, marker := range []string{" main", " master", " release/", " release-", " branch/"} {
		if strings.Contains(" "+lower+" ", marker) {
			return true
		}
	}
	return false
}

func projectAtomicClaimLimit(focus *AtomicExtractionFocus) int {
	if focus == nil || !focus.ProjectGrounded {
		return 0
	}
	if focus.CorrectionFocused {
		return 1
	}
	limit := focus.MaxClaims
	if limit == 0 {
		limit = MaxProjectAtomicClaims
	}
	if focus.Targeted && limit > MaxTargetedAtomicClaims {
		limit = MaxTargetedAtomicClaims
	}
	if limit > MaxProjectAtomicClaims {
		limit = MaxProjectAtomicClaims
	}
	if limit < 1 {
		limit = 1
	}
	return limit
}

func projectAtomicClaimSelectable(claim DraftClaimV2) bool {
	if strings.TrimSpace(claim.Claim) == "" || claim.SpeechAct != "assertion" {
		return false
	}
	switch claim.VerificationScope {
	case "private", "mixed", "public":
	default:
		return false
	}
	if len(claim.Quotes) == 0 {
		return false
	}
	return true
}

func normalizedAtomicClaimText(claim DraftClaimV2) string {
	parts := []string{claim.Claim, claim.Subject, claim.Relation, claim.Object}
	normalized := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.Join(strings.Fields(strings.ToLower(part)), " "); value != "" {
			normalized = append(normalized, value)
		}
	}
	return strings.Join(normalized, "\x00")
}

func scoreProjectAtomicClaim(claim DraftClaimV2, focus *AtomicExtractionFocus) (int, int) {
	claimIDs, claimGrams := atomicFocusFeatures(strings.Join([]string{
		claim.Claim, claim.Subject, claim.Relation, claim.Object,
	}, " "))
	texts := []string{focus.FocusTarget, focus.Objective, focus.TargetName}
	if !focus.CorrectionFocused {
		for _, point := range focus.AssessmentPoints {
			texts = append(texts, point.Description, point.EvaluationCriteria)
		}
	}
	topical, strong := 0, 0
	for _, text := range texts {
		if strings.TrimSpace(text) == "" {
			continue
		}
		focusIDs, focusGrams := atomicFocusFeatures(text)
		pointStrong, pointTopical := 0, 0
		for value := range claimIDs {
			if _, ok := focusIDs[value]; ok {
				pointStrong++
			}
		}
		for value := range claimGrams {
			if _, ok := focusGrams[value]; ok {
				pointTopical++
			}
		}
		if pointStrong*5+pointTopical > strong*5+topical {
			strong, topical = pointStrong, pointTopical
		}
	}
	score := strong*20 + topical*2
	if focus.CorrectionFocused {
		return score, strong*10 + topical
	}
	if claim.ImportanceHint == "core" {
		score += 80
	}
	if claim.VerificationScope == "private" {
		score += 20
	}
	switch claim.ClaimType {
	case "definition", "formula", "principle", "complexity", "api_behavior":
		score += 15
	}
	if claim.PreliminaryVerdict == "provisional_incorrect" {
		score += 60
	}
	return score, strong*10 + topical
}

func atomicFocusFeatures(text string) (map[string]struct{}, map[string]struct{}) {
	identifiers := map[string]struct{}{}
	token := []rune{}
	flush := func() {
		if len(token) >= 3 {
			value := string(token)
			if _, stop := atomicFeatureStopWords[strings.ToLower(value)]; !stop {
				identifiers[value] = struct{}{}
			}
		}
		token = token[:0]
	}
	for _, r := range text {
		if r == '_' || unicode.IsDigit(r) || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			token = append(token, r)
			continue
		}
		flush()
	}
	flush()
	grams := map[string]struct{}{}
	han := []rune{}
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			value := string(han[i : i+2])
			if _, stop := atomicFeatureStopBigrams[value]; !stop {
				grams[value] = struct{}{}
			}
		}
		han = han[:0]
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			han = append(han, r)
			continue
		}
		flushHan()
	}
	flushHan()
	return identifiers, grams
}

var atomicFeatureStopWords = map[string]struct{}{
	"and": {}, "the": {}, "for": {}, "with": {}, "true": {}, "false": {},
	"nil": {}, "json": {}, "string": {}, "return": {}, "error": {}, "userid": {},
}

var atomicFeatureStopBigrams = map[string]struct{}{
	"当前": {}, "项目": {}, "使用": {}, "说明": {}, "准确": {}, "回答": {},
	"能够": {}, "可以": {}, "以及": {}, "包括": {}, "分别": {}, "对应": {},
	"实现": {}, "源码": {}, "代码": {}, "系统": {}, "内容": {}, "问题": {},
	"结果": {}, "行为": {}, "职责": {}, "智能": {}, "能体": {}, "主要": {},
	"不同": {}, "相关": {}, "依赖": {}, "基于": {}, "需要": {}, "支持": {},
	"调用": {}, "创建": {}, "进行": {}, "处理": {}, "逻辑": {}, "条件": {},
	"约束": {}, "实际": {}, "验证": {}, "覆盖": {}, "不得": {}, "是否": {},
}
