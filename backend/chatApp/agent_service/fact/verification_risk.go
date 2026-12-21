package fact

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

// Fixed lexical detectors, not expression parsers or mathematical validators.
// Compiled regexps are shared read-only; each invocation owns its results.
var (
	verificationMathCall = regexp.MustCompile(`\b(?:sqrt|dot|norm)\s*\([^\r\n)]{1,80}\)`)
	verificationBigO     = regexp.MustCompile(`\bo\s*\(\s*(?:1|n|m|v|e|log|sqrt)\b[^\r\n)]{0,80}\)`)
	verificationVersion  = regexp.MustCompile(`\b(?:go|python|redis|java|jdk)\s+v?[0-9]+(?:\.[0-9]+){1,2}\b|\bv[0-9]+(?:\.[0-9]+){1,2}\b`)
)

// AssessVerificationRisks validates the complete source once, then returns one
// owned assessment per original Ordinal. Results belong only to this request;
// future routing must recompute/use them in the same trusted request snapshot.
// It does not select methods, reserve budgets or establish factual correctness.
// Callers must not mutate input collections concurrently with this pure read.
func AssessVerificationRisks(answer string, req fv.VerificationRouteRequest) ([]fv.RiskAssessment, error) {
	if err := req.Validate(answer); err != nil {
		return nil, fmt.Errorf("verification risk input: %w", err)
	}
	results := make([]fv.RiskAssessment, 0, len(req.Extraction.Entries))
	for i, entry := range req.Extraction.Entries {
		conflictRef := ""
		for _, conflict := range req.Context.Conflicts {
			if conflict.ClaimID == entry.Claim.ClaimID {
				conflictRef = conflict.SourceRef
			}
		}
		risk := assessVerificationRisk(answer, entry, req.Context.Topic, conflictRef)
		if err := risk.Validate(entry, conflictRef); err != nil {
			return nil, fmt.Errorf("verification risk output[%d]: %w", i, err)
		}
		results = append(results, risk)
	}
	return results, nil
}

func assessVerificationRisk(answer string, entry fv.ExtractionEntry, topic fv.TrustedTopicContext, conflictRef string) fv.RiskAssessment {
	c := entry.Claim
	flags := make(map[fv.RiskFlag]bool, 14)
	switch c.ClaimType {
	case intervieweval.ClaimTypeDefinition:
		flags[fv.RiskCoreDefinition] = true
	case intervieweval.ClaimTypeFormula:
		flags[fv.RiskCoreFormula] = true
	case intervieweval.ClaimTypePrinciple:
		flags[fv.RiskKeyPrinciple] = true
	case intervieweval.ClaimTypeComplexity:
		flags[fv.RiskComplexity] = true
	case intervieweval.ClaimTypeAPIBehavior:
		flags[fv.RiskAPIBehavior] = true
		flags[fv.RiskVersionSensitive] = true
	case intervieweval.ClaimTypeOther:
		flags[fv.RiskCategoryUnknown] = true
	}
	if strings.TrimSpace(c.Formula) != "" {
		flags[fv.RiskCoreFormula] = true
	}
	if c.SpeechAct == fv.SpeechUnknown || c.PublicCheckability == fv.PublicUnknown {
		flags[fv.RiskCategoryUnknown] = true
	}
	// Keep every span and candidate field as a distinct feature unit. Co-occurring
	// complete markers may inform topic risk; partial words/formulas never join.
	pieces := []string{riskFeatureText(c.ClaimText), riskFeatureText(c.Candidates.Subject), riskFeatureText(c.Candidates.Relation), riskFeatureText(c.Candidates.Object)}
	quotes := make([]string, 0, len(c.QuoteSpans))
	for _, span := range c.QuoteSpans {
		quotes = append(quotes, riskFeatureText(answer[span.Start:span.End]))
	}
	pieces = append(pieces, quotes...)
	has := func(phrases ...string) bool { return riskHasAny(pieces, phrases...) }
	for _, piece := range pieces {
		if verificationMathCall.MatchString(piece) {
			flags[fv.RiskCoreFormula] = true
		}
		if verificationBigO.MatchString(piece) {
			flags[fv.RiskComplexity] = true
		}
		if verificationVersion.MatchString(piece) {
			flags[fv.RiskVersionSensitive] = true
		}
	}
	if has("定义为", "定义是", "指的是", "is defined as", "definition is") {
		flags[fv.RiskCoreDefinition] = true
	}
	if has("工作原理是", "工作机制是", "原理是", "原理为", "works by", "mechanism is") {
		flags[fv.RiskKeyPrinciple] = true
	}
	if has("版本", "向后兼容", "version", "backward compatible") || c.VersionContext.Status == fv.Expressed {
		flags[fv.RiskVersionSensitive] = true
	}

	// A name alone is insufficient. Family markers must co-occur with a limited
	// core mechanism/relationship cue. This never confirms a standard/variant.
	ownTopics := riskTopicMask(pieces)
	trustedTopics := uint8(0)
	if topic.Topic.Status == fv.Confirmed {
		trustedTopics |= riskTopicMask([]string{riskFeatureText(topic.Topic.Text)})
	}
	if topic.Variant.Status == fv.Confirmed {
		trustedTopics |= riskTopicMask([]string{riskFeatureText(topic.Variant.Text)})
	}
	relation := has("是", "为", "等于", "使用", "需要", "计算", "除以", "保持", "归一化", "is", "uses", "use", "requires", "computes", "equals", "divided", "normalizes", "preserves")
	if ownTopics&1 != 0 && relation {
		if has("缩放因子", "缩放分母", "分母", "scaling factor", "scale factor", "qk") {
			flags[fv.RiskCoreFormula] = true
		}
		if has("softmax", "归一化", "normalizes") {
			flags[fv.RiskKeyPrinciple] = true
		}
	}
	if ownTopics&2 != 0 {
		if relation && has("参数量", "parameter count", "parameters") {
			flags[fv.RiskCoreFormula] = true
		}
		if has("训练", "冻结", "train", "trains", "training", "freeze", "freezes", "frozen") && has("权重", "矩阵", "低秩", "weights", "matrices", "rank") {
			flags[fv.RiskKeyPrinciple] = true
		}
	}
	if ownTopics&4 != 0 && relation {
		if has("cosine similarity", "余弦相似度", "向量点积", "l2距离", "l2 distance") {
			flags[fv.RiskCoreFormula] = true
		}
		if has("向量归一化", "normalizes", "保持", "preserves") {
			flags[fv.RiskKeyPrinciple] = true
		}
	}
	apiSubject := has("channel", "context")
	qualifiedAPI := has("context.withcancel", "context.withtimeout", "context.withdeadline", "context.deadline")
	apiBehavior := has("阻塞", "关闭", "取消", "发送", "接收", "超时", "block", "blocks", "blocking", "close", "closes", "closed", "cancel", "cancels", "canceled", "cancelled", "cancellation", "send", "sends", "receive", "receives", "deadline")
	if qualifiedAPI || (apiSubject && apiBehavior && (has("go", "golang") || trustedTopics&8 != 0)) || (has("api") && apiBehavior) {
		flags[fv.RiskAPIBehavior] = true
		flags[fv.RiskVersionSensitive] = true
	}
	// Trusted context contributes only when this claim has its own related
	// family and technical signals. A topic/version cannot contaminate all claims.
	related := ownTopics&trustedTopics != 0
	technical := flags[fv.RiskCoreDefinition] || flags[fv.RiskCoreFormula] || flags[fv.RiskKeyPrinciple] || flags[fv.RiskComplexity] || flags[fv.RiskAPIBehavior]
	if related && technical && topic.Version.Status == fv.Confirmed {
		flags[fv.RiskVersionSensitive] = true
	}
	unclearCondition := has("条件不明", "条件未知", "配置不明", "配置未知", "某些条件", "unspecified conditions", "unknown configuration", "depending on configuration")
	conditional := has("如果", "仅当", "取决于", "依赖配置", "依赖于配置", "if", "provided that", "assuming", "depends on")
	// Trusted prerequisites do not prove coverage of this claim's dependencies.
	// Expressed conditions likewise do not establish rule applicability.
	if c.Conditions.Status == fv.ContextUnknown || unclearCondition || (conditional && c.Conditions.Status != fv.Expressed) {
		flags[fv.RiskConditionsAmbiguous] = true
	}
	if c.Negation == fv.NegationUnknown {
		flags[fv.RiskNegationAmbiguous] = true
	}
	comparisonText := strings.TrimSpace(c.Comparison)
	comparison := comparisonText != "" || has("更快", "更慢", "更高", "更低", "优于", "劣于", "better than", "faster than", "slower than", "greater than", "less than", "compared with", "compared to")
	comparisonKnown := comparisonText != "" && strings.TrimSpace(c.Candidates.Subject) != "" && strings.TrimSpace(c.Candidates.Object) != "" && c.Conditions.Status != fv.ContextUnknown && !riskHasAny([]string{riskFeatureText(comparisonText)}, "未知", "不明", "未明确", "unspecified", "unknown")
	if comparison && !comparisonKnown {
		flags[fv.RiskComparisonAmbiguous] = true
	}
	for _, piece := range append(quotes, riskFeatureText(c.Candidates.Quantifier)) {
		if riskAbsoluteQuantifier(piece) {
			flags[fv.RiskAbsoluteQuantifier] = true
		}
	}
	switch entry.Preliminary.Verdict {
	case fv.ProvisionalIncorrect:
		flags[fv.RiskLLMIncorrect] = true
	case fv.PreliminaryUnknown:
		flags[fv.RiskLLMUnknown] = true
	}
	if conflictRef != "" {
		flags[fv.RiskMethodConflict] = true
	}
	order := [...]fv.RiskFlag{fv.RiskCoreDefinition, fv.RiskCoreFormula, fv.RiskKeyPrinciple, fv.RiskComplexity, fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskConditionsAmbiguous, fv.RiskNegationAmbiguous, fv.RiskComparisonAmbiguous, fv.RiskAbsoluteQuantifier, fv.RiskLLMIncorrect, fv.RiskLLMUnknown, fv.RiskCategoryUnknown, fv.RiskMethodConflict}
	risk := fv.RiskAssessment{EffectiveCriticality: c.Criticality, Flags: make([]fv.RiskFlag, 0, len(order)), ConflictRef: conflictRef}
	for _, flag := range order {
		if !flags[flag] {
			continue
		}
		risk.Flags = append(risk.Flags, flag)
		promotes := flag == fv.RiskCoreDefinition || flag == fv.RiskCoreFormula || flag == fv.RiskKeyPrinciple || flag == fv.RiskComplexity || flag == fv.RiskAPIBehavior || flag == fv.RiskVersionSensitive || flag == fv.RiskAbsoluteQuantifier
		if promotes && risk.EffectiveCriticality != fv.Core && c.SpeechAct == fv.Assertion && c.PublicCheckability == fv.PublicTechnical {
			risk.EffectiveCriticality = fv.Core
			risk.UpgradeReason = "conservative_upgrade:" + string(flag)
		}
	}
	return risk
}

// Normalization is local to feature matching; no source field is changed.
// Rooted paths/URLs are masked with a blocker, not removed. A lone /sqrt(x)
// token is left ambiguous as a possible mathematical divisor; rooted tokens
// with multiple separators, a scheme/drive or ./ prefix remain paths.
func riskFeatureText(s string) string {
	parts := strings.Fields(strings.ToLower(s))
	for i, part := range parts {
		p := strings.Trim(part, "\"'`，。;,")
		rooted := strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") || strings.Contains(p, "://") || (len(p) > 2 && p[1] == ':' && (p[2] == '/' || p[2] == '\\'))
		clearPath := !strings.ContainsAny(p, "()") || strings.Count(p, "/")+strings.Count(p, `\`) > 1 || strings.Contains(p, ":") || strings.HasPrefix(p, ".")
		if rooted && clearPath {
			parts[i] = "[path]"
		}
	}
	return strings.Join(parts, " ")
}
func riskWordRune(r rune) bool {
	return r == '_' || unicode.IsDigit(r) || (unicode.IsLetter(r) && !unicode.Is(unicode.Han, r))
}
func riskContainsPhrase(s, phrase string) bool {
	for offset := 0; offset < len(s); {
		i := strings.Index(s[offset:], phrase)
		if i < 0 {
			return false
		}
		i += offset
		end := i + len(phrase)
		left, right := true, true
		if phrase[0] < 128 && i > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:i])
			left = !riskWordRune(r)
		}
		if phrase[len(phrase)-1] < 128 && end < len(s) {
			r, _ := utf8.DecodeRuneInString(s[end:])
			right = !riskWordRune(r)
		}
		if left && right {
			return true
		}
		offset = i + 1
	}
	return false
}
func riskHasAny(pieces []string, phrases ...string) bool {
	for _, piece := range pieces {
		for _, phrase := range phrases {
			if riskContainsPhrase(piece, phrase) {
				return true
			}
		}
	}
	return false
}

// Family bits are internal feature bookkeeping, not new domain enums.
func riskTopicMask(pieces []string) uint8 {
	var mask uint8
	if riskHasAny(pieces, "attention") {
		mask |= 1
	}
	if riskHasAny(pieces, "lora", "low-rank adaptation", "low rank adaptation", "低秩适配") {
		mask |= 2
	}
	if riskHasAny(pieces, "cosine similarity", "余弦相似度", "向量相似度", "向量点积", "l2距离", "l2 distance", "向量归一化") {
		mask |= 4
	}
	if riskHasAny(pieces, "go", "golang", "channel", "context") {
		mask |= 8
	}
	return mask
}
func riskAbsoluteQuantifier(s string) bool {
	// 所有权/所有制 are nouns, not universal quantifiers.
	s = strings.ReplaceAll(strings.ReplaceAll(s, "所有权", "[ownership]"), "所有制", "[ownership]")
	return riskHasAny([]string{s}, "总是", "永远", "一定", "任何", "所有", "从不", "绝不", "always", "never", "all", "every", "must", "only")
}
