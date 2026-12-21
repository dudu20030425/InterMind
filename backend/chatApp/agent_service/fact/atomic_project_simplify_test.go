package fact

import (
	"context"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func simplifyTestClaim(text, scope, importance string) DraftClaimV2 {
	return DraftClaimV2{
		Quotes: []DraftQuote{{Quote: text, Occurrence: "1"}},
		Claim:  text, ClaimType: "principle", Subject: "ImportText",
		Relation: "行为为", Object: "空字符串处理", Quantifier: "",
		Negation: "affirmed", ConditionStatus: "not_expressed", ConditionTexts: []string{},
		VersionStatus: "not_expressed", VersionText: "", ComparisonText: "", FormulaText: "",
		SpeechAct: "assertion", VerificationScope: scope,
		EvidenceDomains: []string{"private_project"}, ImportanceHint: importance,
		PreliminaryVerdict: "unknown", PreliminarySeverity: "none",
		Reason: "待源码核验", Correction: "",
	}
}

func TestSimplifyProjectAtomicDraftCapsAtFourAndDropsNonCheckable(t *testing.T) {
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "模型返回超过项目题上限",
		Claims: []DraftClaimV2{
			simplifyTestClaim("ImportText 不拒绝空字符串并进入 SplitMarkdown", "private", "core"),
			simplifyTestClaim("ImportText 使用默认导入选项", "private", "core"),
			simplifyTestClaim("ImportText 会做固定版本空字符串检查", "mixed", "core"),
			simplifyTestClaim("ImportText 的返回值包含 ImportResult", "private", "core"),
			simplifyTestClaim("ImportText 的标题提取属于工程建议", "private", "secondary"),
			simplifyTestClaim("ImportText 不拒绝空字符串并进入 SplitMarkdown", "private", "core"),
		},
	}
	nonAssertion := simplifyTestClaim("可以引入消息队列优化", "non_assertion", "secondary")
	nonAssertion.SpeechAct = "hypothesis"
	notApplicable := simplifyTestClaim("线上命中率达到99%", "not_applicable", "secondary")
	public := simplifyTestClaim("Go channel 的基础语义", "public", "core")
	draft.Claims = append([]DraftClaimV2{nonAssertion, notApplicable, public}, draft.Claims...)
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true, MaxClaims: MaxProjectAtomicClaims,
		FocusTarget: "ImportText 空字符串入口检查与 SplitMarkdown",
		AssessmentPoints: []AtomicFocusPoint{
			{Description: "准确说明 ImportText 对空字符串 content 的入口检查与返回值", Kind: "project_fact", Importance: "required"},
		},
	}
	got := simplifyProjectAtomicDraft(draft, focus)
	if len(got.Claims) != MaxProjectAtomicClaims || got.CoverageStatus != "declared_incomplete" {
		t.Fatalf("claims=%d coverage=%s", len(got.Claims), got.CoverageStatus)
	}
	for _, claim := range got.Claims {
		if claim.VerificationScope != "private" && claim.VerificationScope != "mixed" ||
			claim.SpeechAct != "assertion" {
			t.Fatalf("non-checkable claim retained: %+v", claim)
		}
	}
	if got.Claims[0].Claim != "ImportText 不拒绝空字符串并进入 SplitMarkdown" {
		t.Fatalf("target claim not prioritized: %+v", got.Claims[0])
	}
	seen := map[string]bool{}
	for _, claim := range got.Claims {
		key := normalizedAtomicClaimText(claim)
		if seen[key] {
			t.Fatalf("duplicate claim retained: %+v", claim)
		}
		seen[key] = true
	}
}

func TestSimplifyProjectAtomicDraftCorrectionKeepsOneCompositeClaim(t *testing.T) {
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete", CoverageReason: "纠错回答",
		Claims: []DraftClaimV2{
			simplifyTestClaim("ImportText 在入口检查 content == \"\"", "private", "core"),
			simplifyTestClaim("ImportText 对空字符串在入口直接返回错误且不会进入 SplitMarkdown", "private", "core"),
			simplifyTestClaim("ImportText 后续才进行语义分块", "private", "secondary"),
		},
	}
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true, Targeted: true, CorrectionFocused: true,
		FocusTarget: "ImportText 对空字符串的直接拒绝及不进入 SplitMarkdown",
		MaxClaims:   1,
	}
	got := simplifyProjectAtomicDraft(draft, focus)
	if len(got.Claims) != 1 || got.CoverageStatus != "declared_incomplete" {
		t.Fatalf("claims=%d coverage=%s", len(got.Claims), got.CoverageStatus)
	}
	if got.Claims[0].Claim != "ImportText 对空字符串在入口直接返回错误且不会进入 SplitMarkdown" {
		t.Fatalf("did not retain the complete correction: %+v", got.Claims[0])
	}
}

func TestSimplifyProjectAtomicDraftSplitsMixedPolarityCompoundClaim(t *testing.T) {
	compound := simplifyTestClaim(
		"ImportText 入口检查文本大小是否超过 MaxSize，并且不直接拒绝空字符串，而是将空字符串继续交给 SplitMarkdown 处理",
		"private", "core",
	)
	compound.Subject = "ImportText 入口"
	compound.Relation = "检查 MaxSize 大小限制，同时不直接拒绝空字符串并继续交给 SplitMarkdown"
	compound.Object = "MaxSize、空字符串、SplitMarkdown"
	compound.Negation = "negated"
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "模型将两个独立谓词合成一条",
		Claims:         []DraftClaimV2{compound},
	}
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true, MaxClaims: MaxProjectAtomicClaims,
		FocusTarget: "ImportText 空字符串入口检查与 SplitMarkdown",
	}
	got := simplifyProjectAtomicDraft(draft, focus)
	if len(got.Claims) != 2 {
		t.Fatalf("compound claim was not split into two independent claims: %+v", got.Claims)
	}
	byText := map[string]DraftClaimV2{}
	for _, claim := range got.Claims {
		byText[claim.Claim] = claim
	}
	maxSize, ok := byText["ImportText 入口检查文本大小是否超过 MaxSize"]
	if !ok || maxSize.Negation != "affirmed" || maxSize.Object != "" {
		t.Fatalf("MaxSize subclaim fields are inconsistent: %+v", maxSize)
	}
	emptyString, ok := byText["ImportText 入口 不直接拒绝空字符串，而是将空字符串继续交给 SplitMarkdown 处理"]
	if !ok || emptyString.Negation != "negated" || emptyString.Relation == "" {
		t.Fatalf("empty-string subclaim fields are inconsistent: %+v", emptyString)
	}
	if len(emptyString.Quotes) != 1 || emptyString.Quotes[0] != compound.Quotes[0] {
		t.Fatalf("split subclaim no longer points to the original answer quote: %+v", emptyString.Quotes)
	}
}

func TestSimplifyProjectAtomicDraftDoesNotSplitCorrectionOrConditionalClaim(t *testing.T) {
	correction := simplifyTestClaim(
		"ImportText 在入口直接拒绝空字符串，并且不会进入 SplitMarkdown",
		"private", "core",
	)
	correction.Subject = "ImportText"
	correction.Negation = "affirmed"
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		Claims:         []DraftClaimV2{correction},
	}
	got := simplifyProjectAtomicDraft(draft, &AtomicExtractionFocus{
		ProjectGrounded: true, Targeted: true, CorrectionFocused: true, MaxClaims: 1,
		FocusTarget: "ImportText 对空字符串的直接拒绝及不进入 SplitMarkdown",
	})
	if len(got.Claims) != 1 || got.Claims[0].Claim != correction.Claim {
		t.Fatalf("correction claim was rewritten after focused simplification: %+v", got.Claims)
	}

	conditional := simplifyTestClaim(
		"当 feature enabled 时读取缓存，并且写入结果",
		"private", "core",
	)
	conditional.Subject = "系统"
	conditional.ConditionStatus = "expressed"
	conditional.ConditionTexts = []string{"feature enabled"}
	draft.Claims = []DraftClaimV2{conditional}
	got = simplifyProjectAtomicDraft(draft, &AtomicExtractionFocus{
		ProjectGrounded: true, MaxClaims: MaxProjectAtomicClaims,
	})
	if len(got.Claims) != 1 || got.Claims[0].Claim != conditional.Claim {
		t.Fatalf("conditional compound claim was unsafely split: %+v", got.Claims)
	}

	inlineCondition := simplifyTestClaim(
		"ImportText 在 content 为空字符串时直接拒绝，并且不会进入 SplitMarkdown",
		"private", "core",
	)
	inlineCondition.Subject = "ImportText"
	inlineCondition.Negation = "affirmed"
	inlineCondition.ConditionStatus = "not_expressed"
	inlineCondition.ConditionTexts = []string{}
	draft.Claims = []DraftClaimV2{inlineCondition}
	got = simplifyProjectAtomicDraft(draft, &AtomicExtractionFocus{
		ProjectGrounded: true, MaxClaims: MaxProjectAtomicClaims,
		FocusTarget: "ImportText 对空字符串的直接拒绝及不进入 SplitMarkdown",
	})
	if len(got.Claims) != 1 || got.Claims[0].Claim != inlineCondition.Claim {
		t.Fatalf("inline conditional behavior chain was unsafely split: %+v", got.Claims)
	}
}

func TestAtomicExtractionFocusTargetedValidation(t *testing.T) {
	invalid := AtomicExtractionFocus{
		ProjectGrounded: true, Targeted: true, CorrectionFocused: true, MaxClaims: 1,
	}
	if err := invalid.Validate(); err == nil {
		t.Fatal("targeted focus without focus_target was accepted")
	}
	tooMany := AtomicExtractionFocus{
		ProjectGrounded: true, Targeted: true, FocusTarget: "目标", MaxClaims: MaxProjectAtomicClaims + 1,
	}
	if err := tooMany.Validate(); err == nil {
		t.Fatal("focus above project claim cap was accepted")
	}
}

func TestNormalizeProjectAtomicDraftClaimKeepsIdentityFieldsStable(t *testing.T) {
	claim := simplifyTestClaim(
		"ImportText 在 content == \"\" 时直接返回错误而不进入 SplitMarkdown",
		"private", "core",
	)
	claim.Relation = "对空字符串的处理结果"
	claim.Object = "content == \"\" 条件成立时返回 nil 与错误，不进入 SplitMarkdown"
	claim.ConditionStatus = "expressed"
	claim.ConditionTexts = []string{"content == \"\""}
	claim.VersionStatus = "expressed"
	claim.VersionText = "当前项目版本"
	claim.EvidenceDomains = []string{"public_technical"}
	claim.PreliminaryVerdict = "provisional_incorrect"
	claim.PreliminarySeverity = "E2"
	claim.Correction = "preliminary drift"
	got := normalizeProjectAtomicDraftClaim(claim, &AtomicExtractionFocus{Targeted: true})
	if got.ConditionStatus != "not_expressed" || len(got.ConditionTexts) != 0 ||
		got.VersionStatus != "not_expressed" || got.VersionText != "" ||
		len(got.EvidenceDomains) != 1 || got.EvidenceDomains[0] != "private_project" ||
		got.PreliminaryVerdict != "unknown" || got.PreliminarySeverity != "none" || got.Correction != "" {
		t.Fatalf("core object/current-project noise was not normalized: %+v", got)
	}

	synonym := simplifyTestClaim(
		"当前项目中，当 content 为空字符串时 ImportText 直接返回错误且不进入 SplitMarkdown",
		"private", "core",
	)
	synonym.Relation = "对空字符串 content 在入口直接返回错误且不进入 SplitMarkdown"
	synonym.Object = "nil 和错误"
	synonym.ConditionStatus = "expressed"
	synonym.ConditionTexts = []string{"content == \"\""}
	got = normalizeProjectAtomicDraftClaim(synonym, &AtomicExtractionFocus{Targeted: true})
	if got.ConditionStatus != "not_expressed" || len(got.ConditionTexts) != 0 {
		t.Fatalf("targeted synonym condition was not normalized: %+v", got)
	}

	external := simplifyTestClaim(
		"仅当 opts 为 nil 时，ImportText 使用默认导入选项",
		"private", "core",
	)
	external.Relation = "使用默认导入选项"
	external.Object = "默认导入选项"
	external.ConditionStatus = "expressed"
	external.ConditionTexts = []string{"opts 为 nil"}
	external.VersionStatus = "expressed"
	external.VersionText = "v5"
	got = normalizeProjectAtomicDraftClaim(external, nil)
	if got.ConditionStatus != "expressed" || len(got.ConditionTexts) != 1 ||
		got.VersionStatus != "expressed" || got.VersionText != "v5" {
		t.Fatalf("real condition/version was erased: %+v", got)
	}

	external.ConditionTexts = []string{"cache enabled"}
	external.Relation = "当 cache enabled 时使用默认缓存"
	got = normalizeProjectAtomicDraftClaim(external, &AtomicExtractionFocus{Targeted: true})
	if got.ConditionStatus != "expressed" || len(got.ConditionTexts) != 1 {
		t.Fatalf("external targeted precondition was erased: %+v", got)
	}
}

func TestSimplifyProjectAtomicDraftRecoversReport77Q6BranchCondition(t *testing.T) {
	const (
		quote = "如果 saveEvaluationToDatabase 返回错误，服务记录日志后执行 return nil, err；仅成功时执行 return records, nil。"
		claim = "GenerateRecordEvaluation 在 saveEvaluationToDatabase 返回错误时记录日志后执行 return nil, err，仅保存成功时执行 return records, nil，因此数据库写入失败不会返回 records 与 nil 错误"
	)
	draft := DraftAssessmentV2{
		CoverageStatus: "declared_complete",
		CoverageReason: "Report 77 Q6 纠错回答",
		Claims: []DraftClaimV2{{
			Quotes: []DraftQuote{{Quote: quote, Occurrence: "1"}},
			Claim:  claim, ClaimType: "api_behavior",
			Subject:         "GenerateRecordEvaluation",
			Relation:        "在 saveEvaluationToDatabase 返回错误时记录日志并返回错误，仅保存成功时返回 records 与 nil",
			Object:          "saveEvaluationToDatabase 失败后的返回控制流",
			Negation:        "affirmed",
			ConditionStatus: "not_expressed", ConditionTexts: []string{},
			VersionStatus: "not_expressed", ComparisonText: "保存失败分支与保存成功分支的返回行为对比",
			SpeechAct: "assertion", VerificationScope: "private",
			EvidenceDomains: []string{"private_project"},
			ImportanceHint:  "core", PreliminaryVerdict: "unknown",
			PreliminarySeverity: "none", Reason: "待源码核验",
		}},
	}
	focus := &AtomicExtractionFocus{
		ProjectGrounded: true, Targeted: true, CorrectionFocused: true,
		MaxClaims: 1, FocusTarget: "saveEvaluationToDatabase 失败后的返回控制流",
	}
	got := simplifyProjectAtomicDraft(draft, focus)
	if len(got.Claims) != 1 || got.Claims[0].ConditionStatus != "expressed" ||
		len(got.Claims[0].ConditionTexts) == 0 {
		t.Fatalf("explicit Q6 branch condition was not recovered: %+v", got.Claims)
	}
	found, foundSuccessOnly := false, false
	for _, condition := range got.Claims[0].ConditionTexts {
		if strings.Contains(condition, "saveEvaluationToDatabase 返回错误") {
			found = true
		}
		if condition == "仅成功时" {
			foundSuccessOnly = true
		}
	}
	if !found || !foundSuccessOnly {
		t.Fatalf("recovered conditions do not contain the explicit branch: %+v", got.Claims[0].ConditionTexts)
	}

	in := stage51Input()
	in.Answer = quote
	classified, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), got)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := SelectVerificationRoutesV2(
		context.Background(), in.Answer,
		stage51RouteRequest(classified, fv.ProjectAvailable),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates.Candidates) != 1 ||
		candidates.Candidates[0].Disposition != VerificationCandidateEligible ||
		len(candidates.Candidates[0].RequiredMethods) != 1 ||
		candidates.Candidates[0].RequiredMethods[0] != fv.MethodCodeRAG {
		t.Fatalf("Q6 explicit condition did not reach CodeRAG: %+v", candidates.Candidates)
	}
}

func TestSimplifyProjectAtomicDraftDoesNotRecoverAmbiguousOrUnknownConditions(t *testing.T) {
	for _, tc := range []struct {
		name, quote, status string
	}{
		{"runtime_config_unknown", "如果配置未知，GenerateRecordEvaluation 返回错误。", "not_expressed"},
		{"runtime_environment_missing", "如果生产环境启用开关，GenerateRecordEvaluation 返回错误。", "not_expressed"},
		{"model_marked_unknown", "如果 saveEvaluationToDatabase 返回错误，GenerateRecordEvaluation 返回错误。", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claim := simplifyTestClaim(tc.quote, "private", "core")
			claim.Claim = "GenerateRecordEvaluation 在条件成立时返回错误"
			claim.Subject = "GenerateRecordEvaluation"
			claim.Relation = "返回错误"
			claim.Object = "错误返回"
			claim.ConditionStatus = tc.status
			claim.ConditionTexts = []string{}
			draft := DraftAssessmentV2{
				CoverageStatus: "declared_complete", CoverageReason: "ambiguous condition fixture",
				Claims: []DraftClaimV2{claim},
			}
			focus := &AtomicExtractionFocus{
				ProjectGrounded: true, Targeted: true, CorrectionFocused: true,
				MaxClaims: 1, FocusTarget: "条件成立时返回错误",
			}
			got := simplifyProjectAtomicDraft(draft, focus)
			if len(got.Claims) != 1 ||
				got.Claims[0].ConditionStatus == "expressed" &&
					len(got.Claims[0].ConditionTexts) > 0 {
				t.Fatalf("ambiguous/unknown condition was invented: %+v", got.Claims)
			}
			in := stage51Input()
			in.Answer = tc.quote
			classified, err := ConvertAtomicDraftV2(in, atomicTestRef(t, in.Answer), got)
			if err != nil {
				t.Fatal(err)
			}
			candidates, err := SelectVerificationRoutesV2(
				context.Background(), in.Answer,
				stage51RouteRequest(classified, fv.ProjectAvailable),
			)
			if err != nil {
				t.Fatal(err)
			}
			if len(candidates.Candidates) != 1 ||
				candidates.Candidates[0].Disposition == VerificationCandidateEligible ||
				candidates.Candidates[0].Reason != fv.ReasonConditionsMissing {
				t.Fatalf("ambiguous/unknown condition was allowed into CodeRAG: %+v", candidates.Candidates)
			}
		})
	}
}
