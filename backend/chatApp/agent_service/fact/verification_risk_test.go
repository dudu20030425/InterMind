package fact

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func neutralRiskDraft(quote string) DraftAssessment {
	d := simpleDraft(quote)
	c := &d.Claims[0]
	c.Claim = "候选事实"
	c.ClaimType = "other"
	c.ImportanceHint = "secondary"
	c.PreliminaryVerdict = "provisional_correct"
	return d
}
func verificationRiskFixture(t *testing.T, answer string, d DraftAssessment) fv.VerificationRouteRequest {
	t.Helper()
	in := atomicTestInput()
	in.Answer = answer
	e, err := ConvertAtomicDraft(in, atomicTestRef(t, answer), d)
	if err != nil {
		t.Fatal(err)
	}
	h, err := fv.ContentHash(answer, e)
	if err != nil {
		t.Fatal(err)
	}
	policy := fv.DefaultRoutingPolicy()
	return fv.VerificationRouteRequest{SchemaVersion: fv.RoutingSchemaV1, Extraction: e, ExtractionContentHash: h, Context: fv.RoutingContext{
		Policy: policy, Topic: fv.TrustedTopicContext{SnapshotID: "synthetic-risk-topic/v1", SourceRef: "synthetic-server-metadata", Topic: fv.TrustedText{Status: fv.Unconfirmed}, Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}},
		Rules: fv.RuleCatalogView{SnapshotID: "synthetic-risk-catalog/v1", Checks: []fv.RuleApplicability{}}, Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeNotChecked}, Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: policy.Budget.TotalMS - policy.Budget.ExtractionMS}, Conflicts: []fv.TrustedConflict{},
	}}
}
func hasVerificationRisk(r fv.RiskAssessment, flag fv.RiskFlag) bool {
	for _, f := range r.Flags {
		if f == flag {
			return true
		}
	}
	return false
}
func oneVerificationRisk(t *testing.T, answer string, req fv.VerificationRouteRequest) fv.RiskAssessment {
	t.Helper()
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil || len(risks) != 1 {
		t.Fatal("risk assessment", risks, err)
	}
	return risks[0]
}
func requireVerificationRisk(t *testing.T, got fv.RiskAssessment, flags []fv.RiskFlag, effective fv.Criticality, reason string) {
	t.Helper()
	if !reflect.DeepEqual(got.Flags, flags) || got.EffectiveCriticality != effective || got.UpgradeReason != reason {
		t.Fatalf("got %+v want flags=%v effective=%s reason=%q", got, flags, effective, reason)
	}
}

func TestVerificationRiskStructuredClassification(t *testing.T) {
	for _, kind := range []intervieweval.ClaimType{intervieweval.ClaimTypeDefinition, intervieweval.ClaimTypeFormula, intervieweval.ClaimTypePrinciple, intervieweval.ClaimTypeComplexity, intervieweval.ClaimTypeAPIBehavior, intervieweval.ClaimTypeOther} {
		for _, importance := range []fv.Criticality{fv.Core, fv.Secondary, fv.CriticalityUnknown} {
			t.Run(string(kind)+"_"+string(importance), func(t *testing.T) {
				answer := "当前候选描述"
				d := neutralRiskDraft(answer)
				d.Claims[0].ClaimType = string(kind)
				d.Claims[0].ImportanceHint = string(importance)
				req := verificationRiskFixture(t, answer, d)
				want := []fv.RiskFlag{}
				switch kind {
				case intervieweval.ClaimTypeDefinition:
					want = append(want, fv.RiskCoreDefinition)
				case intervieweval.ClaimTypeFormula:
					want = append(want, fv.RiskCoreFormula)
				case intervieweval.ClaimTypePrinciple:
					want = append(want, fv.RiskKeyPrinciple)
				case intervieweval.ClaimTypeComplexity:
					want = append(want, fv.RiskComplexity)
				case intervieweval.ClaimTypeAPIBehavior:
					want = append(want, fv.RiskAPIBehavior, fv.RiskVersionSensitive)
				case intervieweval.ClaimTypeOther:
					want = append(want, fv.RiskCategoryUnknown)
				}
				effective := importance
				reason := ""
				if kind != intervieweval.ClaimTypeOther && importance != fv.Core {
					effective = fv.Core
					reason = "conservative_upgrade:" + string(want[0])
				}
				before, _ := fv.CanonicalEncode(answer, req.Extraction)
				risk := oneVerificationRisk(t, answer, req)
				requireVerificationRisk(t, risk, want, effective, reason)
				after, _ := fv.CanonicalEncode(answer, req.Extraction)
				if !bytes.Equal(before, after) || req.Extraction.Entries[0].Claim.Criticality != importance || req.Extraction.Entries[0].Preliminary.Severity != fv.SeverityNone || req.Extraction.Entries[0].Preliminary.Verdict != fv.ProvisionalCorrect {
					t.Fatal("source classification or preliminary judgment changed")
				}
			})
		}
	}
}

func TestVerificationRiskRawFeaturesAndTopics(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		flags        []fv.RiskFlag
	}{
		{"attention_denominator_other", "Attention 的分母是 d_k", []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}},
		{"attention_math", "Attention 使用 QK^T/sqrt(d_k)", []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}},
		{"attention_mixed_case", "这个aTtEnTiOn使用sOfTmAx归一化权重", []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskCategoryUnknown}},
		{"lora_parameters", "LOW-RANK ADAPTATION 的参数量为 r(d_in+d_out)", []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}},
		{"lora_training", "LoRA freezes base weights and trains low-rank matrices", []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskCategoryUnknown}},
		{"vector_cosine", "余弦相似度是点积除以范数乘积", []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}},
		{"vector_l2", "L2 distance equals the Euclidean norm", []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}},
		{"vector_normalization", "向量归一化保持方向", []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskCategoryUnknown}},
		{"go_channel", "Go channel关闭后接收不会阻塞", []fv.RiskFlag{fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskCategoryUnknown}},
		{"go_context", "context.WithCancel 会传播取消", []fv.RiskFlag{fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskCategoryUnknown}},
		{"go_absolute_api", "Go channel关闭后总是不会阻塞", []fv.RiskFlag{fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskAbsoluteQuantifier, fv.RiskCategoryUnknown}},
		{"big_o", "扫描算法复杂度是 O(n log n)", []fv.RiskFlag{fv.RiskComplexity, fv.RiskCategoryUnknown}},
		{"definition", "互斥锁定义为一种同步机制", []fv.RiskFlag{fv.RiskCoreDefinition, fv.RiskCategoryUnknown}},
		{"principle", "该模块工作原理是消息传递", []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskCategoryUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := neutralRiskDraft(tc.answer)
			req := verificationRiskFixture(t, tc.answer, d)
			risk := oneVerificationRisk(t, tc.answer, req)
			requireVerificationRisk(t, risk, tc.flags, fv.Core, "conservative_upgrade:"+string(tc.flags[0]))
			t.Logf("EXAMPLE name=%s quote=%q claim_type=other formula=empty original=secondary flags=%v effective=%s reason=%s", tc.name, tc.answer, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
		})
	}
	// Structured candidates can warn independently of raw lexical recognition;
	// they remain model candidates rather than trusted semantic proof.
	answer := "算法描述"
	d := neutralRiskDraft(answer)
	d.Claims[0].FormulaText = "x+y"
	risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
	requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskCategoryUnknown}, fv.Core, "conservative_upgrade:core_formula")
	d = neutralRiskDraft(answer)
	d.Claims[0].Claim = "Go channel关闭会影响接收"
	risk = oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
	if !hasVerificationRisk(risk, fv.RiskAPIBehavior) || risk.EffectiveCriticality != fv.Core {
		t.Fatal("candidate technical feature ignored", risk)
	}
}

func TestVerificationRiskSpanIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		quotes       []DraftQuote
	}{
		{"legacy_gap", "片段甲 Attention 使用 Softmax 片段乙", []DraftQuote{{"片段甲", "1"}, {"片段乙", "1"}}},
		{"word_split", "At省略内容tention 使用 Softmax", []DraftQuote{{"At", "1"}, {"tention 使用 Softmax", "1"}}},
		{"formula_split", "O省略内容(n)", []DraftQuote{{"O", "1"}, {"(n)", "1"}}},
		{"quantifier_split", "al省略内容l", []DraftQuote{{"al", "1"}, {"l", "2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := neutralRiskDraft(tc.quotes[0].Quote)
			d.Claims[0].Quotes = tc.quotes
			req := verificationRiskFixture(t, tc.answer, d)
			risk := oneVerificationRisk(t, tc.answer, req)
			requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskCategoryUnknown}, fv.Secondary, "")
		})
	}
	answer := "Attention 使用 Softmax。项目响应时间为50 ms。"
	d := neutralRiskDraft("Attention 使用 Softmax")
	other := neutralRiskDraft("项目响应时间为50 ms").Claims[0]
	other.PublicCheckability = "private_project"
	other.PreliminaryVerdict = "unknown"
	d.Claims = append(d.Claims, other)
	req := verificationRiskFixture(t, answer, d)
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
	req.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "人工v2背景"}
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil || len(risks) != 2 {
		t.Fatal(risks, err)
	}
	if !hasVerificationRisk(risks[0], fv.RiskKeyPrinciple) || !hasVerificationRisk(risks[0], fv.RiskVersionSensitive) {
		t.Fatal("related background ignored", risks)
	}
	requireVerificationRisk(t, risks[1], []fv.RiskFlag{fv.RiskLLMUnknown, fv.RiskCategoryUnknown}, fv.Secondary, "")
	// Complete markers in separate spans may co-occur; partial words may not join.
	answer = "Attention 在这里作为主语。它使用 Softmax。"
	d = neutralRiskDraft("Attention")
	d.Claims[0].Quotes = []DraftQuote{{"Attention", "1"}, {"使用 Softmax", "1"}}
	risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
	if !hasVerificationRisk(risk, fv.RiskKeyPrinciple) {
		t.Fatal("complete multi-span markers lost", risk)
	}
}

func TestVerificationRiskConditionsVersionAndSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		modify       func(*DraftClaim)
		want         []fv.RiskFlag
	}{
		{"conditions_expressed", "如果 n>0，则执行步骤", func(c *DraftClaim) { c.ConditionStatus = "expressed"; c.ConditionTexts = []string{"n>0"} }, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"conditions_unknown", "普通描述", func(c *DraftClaim) { c.ConditionStatus = "unknown" }, []fv.RiskFlag{fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown}},
		{"no_special_condition", "普通描述", func(*DraftClaim) {}, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"dependent_missing", "如果配置启用，则执行步骤", func(*DraftClaim) {}, []fv.RiskFlag{fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown}},
		{"explicit_unknown_config", "行为取决于配置未知", func(c *DraftClaim) { c.ConditionStatus = "expressed"; c.ConditionTexts = []string{"配置未知"} }, []fv.RiskFlag{fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown}},
		{"explicit_version", "Go 1.24 的接口说明", func(*DraftClaim) {}, []fv.RiskFlag{fv.RiskVersionSensitive, fv.RiskCategoryUnknown}},
		{"candidate_version", "普通描述", func(c *DraftClaim) { c.VersionStatus = "expressed"; c.VersionText = "Go 1.24" }, []fv.RiskFlag{fv.RiskVersionSensitive, fv.RiskCategoryUnknown}},
		{"unknown_version_only", "普通描述", func(c *DraftClaim) { c.VersionStatus = "unknown" }, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"explicit_negation", "这不是那个情况", func(c *DraftClaim) { c.Negation = "negated" }, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"unknown_negation", "普通描述", func(c *DraftClaim) { c.Negation = "unknown" }, []fv.RiskFlag{fv.RiskNegationAmbiguous, fv.RiskCategoryUnknown}},
		{"comparison_clear", "算法A比算法B更快", func(c *DraftClaim) {
			c.ComparisonText = "算法A相对于算法B的响应时间"
			c.Subject = "算法A"
			c.Object = "算法B"
		}, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"comparison_missing", "该算法更快", func(*DraftClaim) {}, []fv.RiskFlag{fv.RiskComparisonAmbiguous, fv.RiskCategoryUnknown}},
		{"comparison_blank_objects", "该算法更快", func(c *DraftClaim) { c.ComparisonText = "与其他算法相比"; c.Subject = " "; c.Object = "\t" }, []fv.RiskFlag{fv.RiskComparisonAmbiguous, fv.RiskCategoryUnknown}},
		{"blank_optional_fields", "普通描述", func(c *DraftClaim) { c.FormulaText = " \t"; c.ComparisonText = "\n " }, []fv.RiskFlag{fv.RiskCategoryUnknown}},
		{"comparison_conditions_unknown", "算法A比算法B更快", func(c *DraftClaim) {
			c.ComparisonText = "算法A相对于算法B"
			c.Subject = "算法A"
			c.Object = "算法B"
			c.ConditionStatus = "unknown"
		}, []fv.RiskFlag{fv.RiskConditionsAmbiguous, fv.RiskComparisonAmbiguous, fv.RiskCategoryUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := neutralRiskDraft(tc.answer)
			tc.modify(&d.Claims[0])
			risk := oneVerificationRisk(t, tc.answer, verificationRiskFixture(t, tc.answer, d))
			effective := fv.Secondary
			reason := ""
			if hasVerificationRisk(risk, fv.RiskVersionSensitive) {
				effective = fv.Core
				reason = "conservative_upgrade:version_sensitive"
			}
			requireVerificationRisk(t, risk, tc.want, effective, reason)
		})
	}
	answer := "如果配置启用，Attention 使用 Softmax"
	d := neutralRiskDraft(answer)
	req := verificationRiskFixture(t, answer, d)
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
	req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"题干已确认配置启用"}}
	before, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	risk := oneVerificationRisk(t, answer, req)
	// Intentional R1 expectation change: a superficially matching premise is
	// not semantically bound to this claim's unexpressed structured conditions.
	requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown}, fv.Core, "conservative_upgrade:key_principle")
	after, err := json.Marshal(req)
	if err != nil || !bytes.Equal(before, after) || req.Extraction.Entries[0].Claim.Conditions.Status != fv.NotExpressed {
		t.Fatal("source conditions or trusted premises changed", err)
	}
	if len(req.Context.Rules.Checks) != 0 {
		t.Fatal("risk analysis fabricated rule applicability")
	}
	t.Logf("R1_ADJUSTED historical_matching_premise flags=%v effective=%s reason=%s; source/context unchanged, no rule applicability", risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
}

func TestVerificationRiskQuantifiersAndCounterexamples(t *testing.T) {
	for _, word := range []string{"总是", "永远", "一定", "任何", "所有", "从不", "绝不", "always", "never", "all", "every", "must", "only"} {
		t.Run(word, func(t *testing.T) {
			answer := word + " 请求完成"
			d := neutralRiskDraft(answer)
			risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
			requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskAbsoluteQuantifier, fv.RiskCategoryUnknown}, fv.Core, "conservative_upgrade:absolute_quantifier")
		})
	}
	answer := "并非所有情况都成立"
	d := neutralRiskDraft(answer)
	d.Claims[0].Negation = "negated"
	req := verificationRiskFixture(t, answer, d)
	risk := oneVerificationRisk(t, answer, req)
	if !hasVerificationRisk(risk, fv.RiskAbsoluteQuantifier) || req.Extraction.Entries[0].Claim.Negation != fv.Negated || req.Extraction.Entries[0].Claim.LegacyQuote != answer {
		t.Fatal("negated quantifier rewritten", risk)
	}
	d = neutralRiskDraft("普通描述")
	d.Claims[0].Quantifier = "every"
	risk = oneVerificationRisk(t, "普通描述", verificationRiskFixture(t, "普通描述", d))
	if !hasVerificationRisk(risk, fv.RiskAbsoluteQuantifier) {
		t.Fatal("candidate quantifier ignored")
	}
	for _, answer := range []string{"编号 123，值 x=2", "INFO code=200 elapsed=50ms", `C:\Go\channel\close.go`, `/tmp/context/close.log`, `C:/cache/sqrt(value)`, `https://example.test/attention/softmax`, "项目响应时间为50 ms", "allocation overall small lonely mustang contextual inattention flora", "所有权归属已确认", "Attention", "LoRA", "Cosine Similarity", "Go channel context", "unfamiliar FluxWidget provides acceleration"} {
		t.Run(answer, func(t *testing.T) {
			d := neutralRiskDraft(answer)
			risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
			requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskCategoryUnknown}, fv.Secondary, "")
		})
	}
}

func TestVerificationRiskPreliminaryAndTrustedConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, severity, correction string
		flag                                fv.RiskFlag
	}{
		{"correct", "provisional_correct", "none", "", ""},
		{"incorrect_E3", "provisional_incorrect", "E3", "人工修正；此处写冲突不构成可信证据", fv.RiskLLMIncorrect},
		{"unknown", "unknown", "none", "", fv.RiskLLMUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "普通描述"
			d := neutralRiskDraft(answer)
			c := &d.Claims[0]
			c.PreliminaryVerdict = tc.verdict
			c.PreliminarySeverity = tc.severity
			c.Correction = tc.correction
			c.Reason = "模型声称存在冲突和矛盾"
			req := verificationRiskFixture(t, answer, d)
			risk := oneVerificationRisk(t, answer, req)
			want := []fv.RiskFlag{}
			if tc.flag != "" {
				want = append(want, tc.flag)
			}
			want = append(want, fv.RiskCategoryUnknown)
			requireVerificationRisk(t, risk, want, fv.Secondary, "")
			if risk.ConflictRef != "" || hasVerificationRisk(risk, fv.RiskMethodConflict) || string(req.Extraction.Entries[0].Preliminary.Severity) != tc.severity || string(req.Extraction.Entries[0].Preliminary.Verdict) != tc.verdict {
				t.Fatal("preliminary/conflict distinction changed", risk)
			}
		})
	}
	answer := "普通描述"
	d := neutralRiskDraft(answer)
	d.Claims[0].ClaimType = "formula"
	d.Claims[0].PreliminaryVerdict = "provisional_incorrect"
	d.Claims[0].PreliminarySeverity = "E1"
	d.Claims[0].Correction = "人工修正"
	req := verificationRiskFixture(t, answer, d)
	risk := oneVerificationRisk(t, answer, req)
	requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskCoreFormula, fv.RiskLLMIncorrect}, fv.Core, "conservative_upgrade:core_formula")
	if req.Extraction.Entries[0].Preliminary.Severity != fv.SeverityE1 {
		t.Fatal("importance overwrote severity")
	}
	d = neutralRiskDraft(answer)
	d.Claims = append(d.Claims, d.Claims[0])
	req = verificationRiskFixture(t, answer, d)
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[1].Claim.ClaimID, SourceRef: "synthetic-recheck/v1"}}
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil {
		t.Fatal(err)
	}
	if risks[0].ConflictRef != "" || hasVerificationRisk(risks[0], fv.RiskMethodConflict) || risks[1].ConflictRef != "synthetic-recheck/v1" || !hasVerificationRisk(risks[1], fv.RiskMethodConflict) {
		t.Fatal("trusted conflict leaked/missing", risks)
	}
	t.Logf("EXAMPLE trusted_conflict source=%s flags=%v effective=%s reason=%q", risks[1].ConflictRef, risks[1].Flags, risks[1].EffectiveCriticality, risks[1].UpgradeReason)
}

func TestVerificationRiskPermissionsAndUncertainty(t *testing.T) {
	for _, tc := range []struct{ name, speech, public, importance string }{
		{"private", "assertion", "private_project", "secondary"},
		{"opinion", "opinion", "not_applicable", "secondary"},
		{"question", "question", "public_technical", "secondary"},
		{"hypothesis", "hypothesis", "public_technical", "secondary"},
		{"quotation", "quotation", "public_technical", "secondary"},
		{"speech_unknown", "unknown", "public_technical", "unknown"},
		{"public_unknown", "assertion", "unknown", "unknown"},
		{"public_not_applicable", "assertion", "not_applicable", "secondary"},
		{"private_original_core", "assertion", "private_project", "core"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "所有 Attention 的分母是 sqrt(d_k)"
			d := neutralRiskDraft(answer)
			c := &d.Claims[0]
			c.SpeechAct = tc.speech
			c.PublicCheckability = tc.public
			c.ImportanceHint = tc.importance
			c.PreliminaryVerdict = "unknown"
			req := verificationRiskFixture(t, answer, d)
			before, _ := json.Marshal(req)
			risk := oneVerificationRisk(t, answer, req)
			if risk.EffectiveCriticality != fv.Criticality(tc.importance) || risk.UpgradeReason != "" || !hasVerificationRisk(risk, fv.RiskCoreFormula) || !hasVerificationRisk(risk, fv.RiskAbsoluteQuantifier) {
				t.Fatal("non-public/non-assertive automatic upgrade", risk)
			}
			after, _ := json.Marshal(req)
			if !bytes.Equal(before, after) || string(req.Extraction.Entries[0].Claim.SpeechAct) != tc.speech || string(req.Extraction.Entries[0].Claim.PublicCheckability) != tc.public {
				t.Fatal("scope changed")
			}
			t.Logf("EXAMPLE permission=%s quote=%q flags=%v effective=%s reason=%q", tc.name, answer, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
		})
	}
	answer := "我们Go服务平均响应时间为50 ms"
	d := neutralRiskDraft(answer)
	d.Claims[0].PublicCheckability = "private_project"
	d.Claims[0].PreliminaryVerdict = "unknown"
	risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, d))
	requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskLLMUnknown, fv.RiskCategoryUnknown}, fv.Secondary, "")
	t.Logf("EXAMPLE private_metric quote=%q flags=%v effective=%s reason=%q", answer, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
}

func TestVerificationRiskSourceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fv.VerificationRouteRequest)
	}{
		{"answer_hash", func(r *fv.VerificationRouteRequest) { r.Extraction.InputRef.AnswerHash = strings.Repeat("0", 64) }},
		{"content_hash", func(r *fv.VerificationRouteRequest) { r.ExtractionContentHash = strings.Repeat("0", 64) }},
		{"foreign_claim", func(r *fv.VerificationRouteRequest) {
			r.Extraction.Entries[0].Claim.ClaimID = "claim_" + strings.Repeat("0", 64)
		}},
		{"invalid_span", func(r *fv.VerificationRouteRequest) { r.Extraction.Entries[0].Claim.QuoteSpans[0].Start = 1 }},
		{"policy_version", func(r *fv.VerificationRouteRequest) { r.Context.Policy.Version = "unrecognized/v1" }},
		{"foreign_conflict", func(r *fv.VerificationRouteRequest) {
			r.Context.Conflicts = []fv.TrustedConflict{{ClaimID: "claim_" + strings.Repeat("0", 64), SourceRef: "synthetic-check"}}
		}},
		{"invalid_conflict_ref", func(r *fv.VerificationRouteRequest) {
			r.Context.Conflicts = []fv.TrustedConflict{{ClaimID: r.Extraction.Entries[0].Claim.ClaimID, SourceRef: "not a reference"}}
		}},
		{"tampered_preliminary", func(r *fv.VerificationRouteRequest) { r.Extraction.Entries[0].Preliminary.Reason = "changed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "中文事实"
			req := verificationRiskFixture(t, answer, neutralRiskDraft(answer))
			tc.mutate(&req)
			results, err := AssessVerificationRisks(answer, req)
			if err == nil || results != nil {
				t.Fatal("invalid source returned partial/usable risks", results, err)
			}
		})
	}
	answer := "普通描述"
	req := verificationRiskFixture(t, answer, neutralRiskDraft(answer))
	if results, err := AssessVerificationRisks(answer+"changed", req); err == nil || results != nil {
		t.Fatal("modified answer accepted")
	}
}

func TestVerificationRiskOrderDeterminismAndOwnership(t *testing.T) {
	answer := "所有 Attention 定义为一个模型，分母是 sqrt(d_k)，工作原理是 Softmax；Go channel must关闭；复杂度为 O(n^2)；版本 Go 1.24；该算法更快，条件未知。"
	d := neutralRiskDraft(answer)
	c := &d.Claims[0]
	c.Negation = "unknown"
	c.ConditionStatus = "unknown"
	c.PreliminaryVerdict = "provisional_incorrect"
	c.PreliminarySeverity = "E1"
	c.Correction = "人工修正"
	req := verificationRiskFixture(t, answer, d)
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-multi-risk/v1"}}
	want := []fv.RiskFlag{fv.RiskCoreDefinition, fv.RiskCoreFormula, fv.RiskKeyPrinciple, fv.RiskComplexity, fv.RiskAPIBehavior, fv.RiskVersionSensitive, fv.RiskConditionsAmbiguous, fv.RiskNegationAmbiguous, fv.RiskComparisonAmbiguous, fv.RiskAbsoluteQuantifier, fv.RiskLLMIncorrect, fv.RiskCategoryUnknown, fv.RiskMethodConflict}
	before, _ := json.Marshal(req)
	sourceBefore, _ := fv.CanonicalEncode(answer, req.Extraction)
	expected, err := AssessVerificationRisks(answer, req)
	if err != nil {
		t.Fatal(err)
	}
	requireVerificationRisk(t, expected[0], want, fv.Core, "conservative_upgrade:core_definition")
	for i := 0; i < 3; i++ {
		again, err := AssessVerificationRisks(answer, req)
		if err != nil || !reflect.DeepEqual(again, expected) {
			t.Fatal("nondeterministic result", err)
		}
	}
	var wg sync.WaitGroup
	out := make(chan []fv.RiskAssessment, 6)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); r, err := AssessVerificationRisks(answer, req); out <- r; errs <- err }()
	}
	wg.Wait()
	close(out)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for r := range out {
		if !reflect.DeepEqual(r, expected) {
			t.Fatal("concurrent read mismatch")
		}
	}
	after, _ := json.Marshal(req)
	sourceAfter, _ := fv.CanonicalEncode(answer, req.Extraction)
	hash, err := fv.ContentHash(answer, req.Extraction)
	if err != nil || !bytes.Equal(before, after) || !bytes.Equal(sourceBefore, sourceAfter) || hash != req.ExtractionContentHash {
		t.Fatal("source/context mutated", err)
	}
	expected[0].Flags[0] = fv.RiskMethodConflict
	again, err := AssessVerificationRisks(answer, req)
	if err != nil || again[0].Flags[0] != fv.RiskCoreDefinition {
		t.Fatal("risk flags shared across invocations", err)
	}
}

func TestVerificationRiskEmptyMaximumAndIncomplete(t *testing.T) {
	answer := "普通描述"
	for _, coverage := range []string{"no_checkable_claims", "declared_incomplete"} {
		d := neutralRiskDraft(answer)
		d.Claims = []DraftClaim{}
		d.CoverageStatus = coverage
		req := verificationRiskFixture(t, answer, d)
		results, err := AssessVerificationRisks(answer, req)
		if err != nil || results == nil || len(results) != 0 {
			t.Fatal("empty result semantics", results, err)
		}
	}
	d := neutralRiskDraft(answer)
	d.CoverageStatus = "declared_incomplete"
	base := d.Claims[0]
	for len(d.Claims) < fv.MaxClaims {
		d.Claims = append(d.Claims, base)
	}
	req := verificationRiskFixture(t, answer, d)
	before, _ := json.Marshal(req)
	risks, err := AssessVerificationRisks(answer, req)
	if err != nil || len(risks) != fv.MaxClaims {
		t.Fatal("max claims lost", len(risks), err)
	}
	risks[0].Flags[0] = fv.RiskMethodConflict
	for i := 1; i < len(risks); i++ {
		if risks[i].Flags[0] != fv.RiskCategoryUnknown {
			t.Fatal("flags shared between claims")
		}
	}
	after, _ := json.Marshal(req)
	if !bytes.Equal(before, after) || req.Extraction.Coverage.Status != fv.DeclaredIncomplete {
		t.Fatal("incomplete source changed")
	}
}

func TestVerificationRiskDocumentedBlindSpots(t *testing.T) {
	for _, answer := range []string{"该设计的步骤数随输入规模成平方增长", "F = m a", "FluxWidget通过隐式算子提升性能"} {
		d := neutralRiskDraft(answer)
		req := verificationRiskFixture(t, answer, d)
		risk := oneVerificationRisk(t, answer, req)
		requireVerificationRisk(t, risk, []fv.RiskFlag{fv.RiskCategoryUnknown}, fv.Secondary, "")
		t.Logf("BLIND_SPOT quote=%q flags=%v effective=%s: no supported lexical/structured marker; not a low-risk or correctness proof", answer, risk.Flags, risk.EffectiveCriticality)
	}
	// Lexical 'only' does not establish quantifier scope in this compound. Keep
	// this observed false-positive boundary explicit rather than claiming NLP.
	answer := "a read-only file"
	risk := oneVerificationRisk(t, answer, verificationRiskFixture(t, answer, neutralRiskDraft(answer)))
	if !hasVerificationRisk(risk, fv.RiskAbsoluteQuantifier) {
		t.Fatal("documented lexical boundary changed; update limitation and fixture")
	}
	t.Logf("LEXICAL_LIMIT quote=%q flags=%v: compound 'read-only' can overflag absolute scope; no factual error is concluded", answer, risk.Flags)
}

func TestVerificationRiskR1UnboundPremisesRegression(t *testing.T) {
	for _, tc := range []struct {
		name, answer, premise string
	}{
		{"unrelated_premise", "如果配置启用，Attention就不需要Softmax。", "d_k = 64"},
		{"partial_premise", "如果配置A与配置B同时启用，Attention就不需要Softmax。", "配置A已启用"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := verificationRiskFixture(t, tc.answer, neutralRiskDraft(tc.answer))
			req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{tc.premise}}
			if req.Extraction.Entries[0].Claim.Conditions.Status != fv.NotExpressed {
				t.Fatal("regression requires unexpressed structured conditions")
			}
			risk := oneVerificationRisk(t, tc.answer, req)
			want := []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown}
			t.Logf("R1_REPRO name=%s answer=%q topic=Attention premise=%q conditions=%s actual=%v expected=%v", tc.name, tc.answer, tc.premise, req.Extraction.Entries[0].Claim.Conditions.Status, risk.Flags, want)
			requireVerificationRisk(t, risk, want, fv.Core, "conservative_upgrade:key_principle")
		})
	}
}

func TestVerificationRiskR1ConditionMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, answer, premise string
		status                fv.ContextStatus
		ambiguous             bool
	}{
		{"unknown", "Attention普通描述", "", fv.ContextUnknown, true},
		{"unknown_with_premise", "Attention普通描述", "d_k = 64", fv.ContextUnknown, true},
		{"explicit_unknown", "Attention配置未知", "", fv.NotExpressed, true},
		{"explicit_unknown_with_premise", "Attention配置未知", "配置已确认", fv.NotExpressed, true},
		{"not_expressed_no_dependency", "Attention普通描述", "d_k = 64", fv.NotExpressed, false},
		{"not_expressed_dependency", "如果配置启用，Attention普通描述", "", fv.NotExpressed, true},
		{"unrelated_premise", "如果配置启用，Attention普通描述", "d_k = 64", fv.NotExpressed, true},
		{"partial_premise", "如果配置A与配置B同时启用，Attention普通描述", "配置A已启用", fv.NotExpressed, true},
		{"apparently_matching_premise", "如果配置启用，Attention普通描述", "配置启用", fv.NotExpressed, true},
		{"expressed_clear", "如果配置启用，Attention普通描述", "配置启用", fv.Expressed, false},
		{"expressed_but_unknown", "Attention配置未知", "配置已确认", fv.Expressed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := neutralRiskDraft(tc.answer)
			d.Claims[0].ConditionStatus = string(tc.status)
			if tc.status == fv.Expressed {
				d.Claims[0].ConditionTexts = []string{"配置启用"}
			}
			req := verificationRiskFixture(t, tc.answer, d)
			req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
			if tc.premise != "" {
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{tc.premise}}
			}
			before, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := fv.CanonicalEncode(tc.answer, req.Extraction)
			if err != nil {
				t.Fatal(err)
			}
			claimID, contentHash := req.Extraction.Entries[0].Claim.ClaimID, req.ExtractionContentHash
			want := []fv.RiskFlag{}
			if tc.ambiguous {
				want = append(want, fv.RiskConditionsAmbiguous)
			}
			want = append(want, fv.RiskCategoryUnknown)
			risk := oneVerificationRisk(t, tc.answer, req)
			requireVerificationRisk(t, risk, want, fv.Secondary, "")
			for i := 0; i < 3; i++ {
				if again := oneVerificationRisk(t, tc.answer, req); !reflect.DeepEqual(again, risk) {
					t.Fatal("condition result is nondeterministic", again, risk)
				}
			}
			after, err := json.Marshal(req)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("source or routing context changed", err)
			}
			canonicalAfter, err := fv.CanonicalEncode(tc.answer, req.Extraction)
			if err != nil || !bytes.Equal(canonical, canonicalAfter) {
				t.Fatal("canonical source changed", err)
			}
			hashAfter, err := fv.ContentHash(tc.answer, req.Extraction)
			if err != nil || hashAfter != contentHash || req.ExtractionContentHash != contentHash || req.Extraction.Entries[0].Claim.ClaimID != claimID {
				t.Fatal("source identity or hash changed", err)
			}
			t.Logf("R1_MATRIX name=%s answer=%q conditions=%s premise=%q ambiguous=%t flags=%v effective=%s reason=%q; repeat/source/ClaimID/hash/canonical/context checks passed", tc.name, tc.answer, tc.status, tc.premise, tc.ambiguous, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
		})
	}
}

func TestVerificationRiskR1TrustedContextCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, topic, answer string
		technical           fv.RiskFlag
	}{
		{"attention", "Attention", "如果配置启用，Attention 使用 Softmax", fv.RiskKeyPrinciple},
		{"lora", "LoRA", "如果配置启用，LoRA 冻结权重", fv.RiskKeyPrinciple},
		{"vector", "向量相似度", "如果配置启用，余弦相似度是向量点积", fv.RiskCoreFormula},
		{"go_api", "Go", "如果配置启用，channel关闭后接收不会阻塞", fv.RiskAPIBehavior},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := verificationRiskFixture(t, tc.answer, neutralRiskDraft(tc.answer))
			req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: tc.topic}
			req.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "synthetic-version/v1"}
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"无关的题干背景"}}
			req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-risk-r1/v1"}}
			risk := oneVerificationRisk(t, tc.answer, req)
			want := []fv.RiskFlag{tc.technical, fv.RiskVersionSensitive, fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown, fv.RiskMethodConflict}
			requireVerificationRisk(t, risk, want, fv.Core, "conservative_upgrade:"+string(tc.technical))
			if risk.ConflictRef != "synthetic-risk-r1/v1" || len(req.Context.Rules.Checks) != 0 {
				t.Fatal("trusted conflict or rule applicability changed", risk)
			}
			// Removing background premises must not change any risk, version
			// recognition, upgrade priority or trusted conflict binding.
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}
			if again := oneVerificationRisk(t, tc.answer, req); !reflect.DeepEqual(again, risk) {
				t.Fatal("unbound prerequisites still influence risks", again, risk)
			}
			t.Logf("R1_COMPAT topic=%q answer=%q flags=%v effective=%s reason=%s conflict=%s; removing premises leaves all risks unchanged", tc.topic, tc.answer, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason, risk.ConflictRef)
		})
	}
}

func TestVerificationRiskR1ConditionPermissionsAndImportance(t *testing.T) {
	for _, tc := range []struct{ name, speech, public, importance, verdict, severity string }{
		{"public_secondary", "assertion", "public_technical", "secondary", "provisional_correct", "none"},
		{"public_unknown_importance", "assertion", "public_technical", "unknown", "provisional_incorrect", "E1"},
		{"private", "assertion", "private_project", "secondary", "unknown", "none"},
		{"opinion", "opinion", "not_applicable", "secondary", "unknown", "none"},
		{"speech_unknown", "unknown", "public_technical", "unknown", "unknown", "none"},
		{"public_unknown", "assertion", "unknown", "unknown", "unknown", "none"},
		{"original_core", "assertion", "public_technical", "core", "provisional_correct", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := "如果配置启用，Attention普通描述"
			d := neutralRiskDraft(answer)
			c := &d.Claims[0]
			c.SpeechAct, c.PublicCheckability, c.ImportanceHint = tc.speech, tc.public, tc.importance
			c.PreliminaryVerdict, c.PreliminarySeverity = tc.verdict, tc.severity
			if tc.verdict == "provisional_incorrect" {
				c.Correction = "人工修正候选"
			}
			req := verificationRiskFixture(t, answer, d)
			req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"配置启用"}}
			before, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			want := []fv.RiskFlag{fv.RiskConditionsAmbiguous}
			if tc.verdict == "provisional_incorrect" {
				want = append(want, fv.RiskLLMIncorrect)
			} else if tc.verdict == "unknown" {
				want = append(want, fv.RiskLLMUnknown)
			}
			want = append(want, fv.RiskCategoryUnknown)
			risk := oneVerificationRisk(t, answer, req)
			requireVerificationRisk(t, risk, want, fv.Criticality(tc.importance), "")
			after, err := json.Marshal(req)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("conditions changed source importance, scope, severity or verdict", err)
			}
			t.Logf("R1_PERMISSION name=%s speech=%s public=%s importance=%s verdict=%s severity=%s flags=%v effective=%s reason=%q; original fields unchanged", tc.name, tc.speech, tc.public, tc.importance, tc.verdict, tc.severity, risk.Flags, risk.EffectiveCriticality, risk.UpgradeReason)
		})
	}
}

func TestVerificationRiskR1MultipleClaimIsolation(t *testing.T) {
	first := "如果配置A与配置B同时启用，Attention就不需要Softmax。"
	second := "项目响应时间为50 ms。"
	answer := first + second
	d := neutralRiskDraft(first)
	other := neutralRiskDraft(second).Claims[0]
	other.PublicCheckability, other.PreliminaryVerdict = "private_project", "unknown"
	d.Claims = append(d.Claims, other)
	req := verificationRiskFixture(t, answer, d)
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
	req.Context.Topic.Version = fv.TrustedText{Status: fv.Confirmed, Text: "synthetic-version/v1"}
	req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"配置A已启用"}}
	req.Context.Conflicts = []fv.TrustedConflict{{ClaimID: req.Extraction.Entries[0].Claim.ClaimID, SourceRef: "synthetic-risk-r1/v1"}}
	before, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	want := []fv.RiskFlag{fv.RiskKeyPrinciple, fv.RiskVersionSensitive, fv.RiskConditionsAmbiguous, fv.RiskCategoryUnknown, fv.RiskMethodConflict}
	for i := 0; i < 3; i++ {
		risks, err := AssessVerificationRisks(answer, req)
		if err != nil || len(risks) != 2 {
			t.Fatal("multiple claim risks", risks, err)
		}
		requireVerificationRisk(t, risks[0], want, fv.Core, "conservative_upgrade:key_principle")
		requireVerificationRisk(t, risks[1], []fv.RiskFlag{fv.RiskLLMUnknown, fv.RiskCategoryUnknown}, fv.Secondary, "")
		if risks[0].ConflictRef != "synthetic-risk-r1/v1" || risks[1].ConflictRef != "" {
			t.Fatal("conflict crossed claim boundary", risks)
		}
	}
	after, err := json.Marshal(req)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("multi-claim source/context changed", err)
	}
	t.Logf("R1_ISOLATION first_flags=%v second_flags=%v; three calls retain order, scope and conflict isolation without input changes", want, []fv.RiskFlag{fv.RiskLLMUnknown, fv.RiskCategoryUnknown})
}
