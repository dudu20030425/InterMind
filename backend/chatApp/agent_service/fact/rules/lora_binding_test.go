package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	rules "ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const loraSymbolPrefix = "标准LoRA单层(positive-integers;layout=BA)的"

func loraNumberPrefix(di, do, r string) string {
	return fmt.Sprintf("标准LoRA单层(d_in=%s;d_out=%s;r=%s;layout=BA)的", di, do, r)
}
func loraFixture(t *testing.T, answer string) fv.VerificationRouteRequest {
	t.Helper()
	_, req, _ := fixture(t)
	c := &req.Extraction.Entries[0].Claim
	c.ClaimText, c.Formula, c.ClaimType = answer, "", intervieweval.ClaimTypeFormula
	c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "LoRA"}
	if err := rules.RebindForTest(answer, &req); err != nil {
		t.Fatal(err)
	}
	return req
}

type loraCase struct {
	name, answer string
	coverage     fv.RuleCoverage
	relation     rules.Relation
}

func loraObserve(t *testing.T, tc loraCase, mutate func(*fv.VerificationRouteRequest), blocked bool) rules.RuleResult {
	t.Helper()
	req := loraFixture(t, tc.answer)
	if mutate != nil {
		mutate(&req)
		if e := rules.RebindForTest(tc.answer, &req); e != nil {
			t.Fatal(e)
		}
	}
	before := encoded(t, req)
	r := rules.NewRegistry()
	checks := []rules.ApplicabilityResult{}
	for _, id := range []string{"LORA-SYM", "LORA-NUM"} {
		b, e := rules.BindLoRA(tc.answer, req, req.Extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: id, RuleVersion: "v1"})
		if e != nil {
			t.Fatal(e)
		}
		c, e := r.CheckApplicability(context.Background(), tc.answer, req, b)
		if e != nil {
			t.Fatal(e)
		}
		checks = append(checks, c)
	}
	full := 0
	selected := 0
	for i, c := range checks {
		if c.Applicability.Coverage != fv.CoverageNone {
			full++
			selected = i
		}
	}
	if tc.coverage == fv.CoverageNone && full != 0 || tc.coverage != fv.CoverageNone && full != 1 {
		t.Fatal("false/duplicate coverage", tc, checks)
	}
	if !bytes.Equal(before, encoded(t, req)) {
		t.Fatal("source changed during applicability")
	}
	view, e := r.Catalog(tc.answer, req, checks)
	if e != nil {
		t.Fatal(e)
	}
	req.Context.Rules = view
	plan, e := fact.PlanVerification(context.Background(), tc.answer, req)
	if e != nil || plan.Validate(tc.answer, req) != nil {
		t.Fatal("real planner", e)
	}
	pc := plan.Claims[0]
	wantMethods := []fv.VerificationMethod{fv.MethodRAG}
	wantCalls := 0
	if tc.coverage == fv.CoverageFull {
		wantMethods = []fv.VerificationMethod{fv.MethodRule}
		wantCalls = 1
	}
	if tc.coverage == fv.CoveragePartial {
		wantMethods = []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}
		wantCalls = 1
	}
	if req.Extraction.Entries[0].Claim.SpeechAct != fv.Assertion || req.Extraction.Entries[0].Claim.PublicCheckability != fv.PublicTechnical {
		wantMethods = []fv.VerificationMethod{}
		wantCalls = 0
	}
	if blocked {
		if pc.Disposition != fv.RouteBlocked || pc.Demand.RuleCalls != 0 {
			t.Fatal("independent frozen gate", pc)
		}
	} else if !reflect.DeepEqual(pc.RequiredMethods, wantMethods) || pc.Demand.RuleCalls != wantCalls || len(pc.Rules) != wantCalls {
		t.Fatal("route/budget", tc.name, pc, wantMethods)
	}
	var result rules.RuleResult
	for i, c := range checks {
		v, e := r.Verify(context.Background(), tc.answer, req, c)
		if e != nil || v.Validate(tc.answer, req, r) != nil {
			t.Fatal("real Verify", e, v)
		}
		if i == selected {
			result = v
		}
		if c.Applicability.Coverage != fv.CoverageNone {
			if c.Applicability.Status != fv.RuleApplicable || c.Applicability.Coverage != tc.coverage || v.Relation != tc.relation || v.ExecutionStatus != rules.Succeeded || v.Value == nil || v.Value.Kind != rules.Expression || v.ExpectedForm == "" {
				t.Fatal("capability/Verify mismatch", tc, v)
			}
		} else if v.ExecutionStatus != rules.NotRun || v.Relation != rules.None {
			t.Fatal("ineligible executed", v)
		}
	}
	req.Context.Rules = fv.RuleCatalogView{SnapshotID: "synthetic-empty-rules/v1", Checks: []fv.RuleApplicability{}}
	if !bytes.Equal(before, encoded(t, req)) {
		t.Fatal("caller mutated")
	}
	t.Logf("LORA_CASE %s", encoded(t, struct {
		Name, Answer     string
		ExpectedCoverage fv.RuleCoverage
		ExpectedRelation rules.Relation
		Checks           []rules.ApplicabilityResult
		Plan             fv.RoutePlan
		Result           rules.RuleResult
	}{t.Name(), tc.answer, tc.coverage, tc.relation, checks, plan, result}))
	return result
}
func loraCases(t *testing.T, cases []loraCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { loraObserve(t, tc, nil, false) })
	}
}
func loraFull(name, answer string, equal bool) loraCase {
	rel := rules.Refutes
	if equal {
		rel = rules.Supports
	}
	return loraCase{name, answer, fv.CoverageFull, rel}
}
func loraNone(name, answer string) loraCase {
	return loraCase{name, answer, fv.CoverageNone, rules.None}
}

func TestLoRAT01T02SymbolicAndQuantifiers(t *testing.T) {
	cs := []loraCase{}
	for i, f := range []string{"r*(d_in+d_out)", "r*d_in+r*d_out", "d_out*r+d_in*r", "(d_in+d_out)*r", "r*d_in*d_out", "r*d_in", "r*d_out", "d_in*d_out", "2*r*d_in", "0"} {
		cs = append(cs, loraFull(fmt.Sprint(i), loraSymbolPrefix+"A/B总参数量一般为"+f+"。", i < 4))
	}
	cs = append(cs, loraNone("unknown_quantifier", loraSymbolPrefix+"A/B总参数量为2*r*d_in。"), loraFull("A", loraSymbolPrefix+"A参数量一般为r*d_in。", true), loraFull("B", loraSymbolPrefix+"B参数量一般为d_out*r。", true), loraFull("base", loraSymbolPrefix+"原始权重矩阵参数量一般为d_in*d_out。", true))
	loraCases(t, cs)
	t.Run("trusted_square", func(t *testing.T) {
		loraObserve(t, loraFull("", "题目给定的LoRA层L1的A/B总参数量一般为2*r*d_in。", true), func(req *fv.VerificationRouteRequest) {
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"LORA layer=L1; standard; positive-integers;layout=BA;square=true"}}
		}, false)
	})
}

func TestLoRAT03T04ExactNumericAndLimits(t *testing.T) {
	cs := []loraCase{loraFull("numeric_expression", loraNumberPrefix("4096", "4096", "8")+"A/B总参数量为r*d_in+r*d_out。", true)}
	for _, d := range []struct{ di, do, r, total, compare string }{{"4096", "4096", "8", "65536", "<"}, {"3", "5", "1", "8", "<"}, {"2", "2", "1", "4", "="}, {"2", "3", "9", "45", ">"}, {"9007199254740993", "2", "1", "9007199254740995", "<"}, {"9223372036854775808", "3", "2", "18446744073709551622", "<"}} {
		prefix := loraNumberPrefix(d.di, d.do, d.r)
		cs = append(cs, loraFull(d.di+"_count", prefix+"A/B总参数量为"+d.total+"。", true), loraFull(d.di+"_compare", prefix+"A/B与原始权重参数量比较为"+d.compare+"。", true), loraFull(d.di+"_wrong", prefix+"A/B总参数量为1。", false))
	}
	for _, s := range []string{"0", "-1", "1.5", "01", "+1", "1e3", strings.Repeat("9", 129)} {
		cs = append(cs, loraNone("invalid_dimension_"+s, loraNumberPrefix(s, "3", "2")+"A/B总参数量为10。"))
	}
	for _, s := range []string{"-1", "1.5", "01", "1e3", strings.Repeat("9", 385)} {
		cs = append(cs, loraNone("invalid_count_"+s, loraNumberPrefix("3", "5", "2")+"A/B总参数量为"+s+"。"))
	}
	cs = append(cs, loraFull("standard_A", loraNumberPrefix("4096", "4096", "8")+"A参数量为32768。", true), loraFull("standard_B", loraNumberPrefix("4096", "4096", "8")+"B参数量为32768。", true), loraFull("standard_base", loraNumberPrefix("4096", "4096", "8")+"原始权重矩阵参数量为16777216。", true), loraFull("A_is_not_total", loraNumberPrefix("4096", "4096", "8")+"A/B总参数量为32768。", false))
	loraCases(t, cs)
}

func TestLoRAT05MatrixRolesAndSpecialShapes(t *testing.T) {
	cs := []loraCase{}
	for _, x := range []struct {
		role, c string
		right   bool
	}{{"W形状", "d_out×d_in", true}, {"A形状", "r×d_in", true}, {"B形状", "d_out×r", true}, {"BA形状", "d_out×d_in", true}, {"BA形状", "r×r", false}, {"未缩放更新乘积", "BA", true}, {"未缩放更新乘积", "AB", false}} {
		cs = append(cs, loraFull(x.role+x.c, loraSymbolPrefix+x.role+"一般为"+x.c+"。", x.right))
	}
	for _, layout := range []string{"BA", "AB"} {
		prefix := strings.Replace(loraSymbolPrefix, "layout=BA", "layout="+layout, 1)
		a, b := "r×d_in", "d_out×r"
		if layout == "AB" {
			a, b = b, a
		}
		cs = append(cs, loraFull(layout+"_A", prefix+"A形状一般为"+a+"。", true), loraFull(layout+"_B", prefix+"B形状一般为"+b+"。", true), loraFull(layout+"_product", prefix+"未缩放更新乘积一般为"+layout+"。", true))
	}
	for _, op := range []string{"AB", "BA"} {
		cs = append(cs, loraFull("square_shape_"+op, loraNumberPrefix("2", "2", "2")+op+"形状为2×2。", true))
	}
	cs = append(cs, loraNone("generic_reverse_undetermined", loraSymbolPrefix+"AB形状一般为不可乘。"), loraNone("generic_reverse_shape", loraSymbolPrefix+"AB形状一般为d_out×d_in。"), loraNone("unknown_shape_role", loraNumberPrefix("2", "3", "8")+"weird形状为不可乘。"))
	cs = append(cs, loraFull("square_no_commutativity", loraNumberPrefix("2", "2", "2")+"未缩放更新乘积一般为AB。", false), loraFull("scalar_commutes", loraNumberPrefix("1", "1", "1")+"未缩放更新乘积一般为AB。", true), loraFull("rect_AB_impossible", loraNumberPrefix("3", "5", "2")+"AB形状为不可乘。", true), loraNone("transpose", loraSymbolPrefix+"未缩放更新乘积一般为B^T*A^T。"), loraNone("ambiguous_layout", "标准LoRA单层(positive-integers;layout=unknown)的A/B总参数量一般为r*(d_in+d_out)。"))
	loraCases(t, cs)
}

func TestLoRAT06RankQuantifiers(t *testing.T) {
	cs := []loraCase{
		loraFull("Chinese_equal", loraSymbolPrefix+"秩断言一般为rank(BA)一定等于r。", false),
		loraFull("Chinese_greater", loraSymbolPrefix+"秩断言一般为rank(BA)一定大于r。", false),
		loraFull("Unicode_bound", loraSymbolPrefix+"秩断言一般为rank(BA)≤r。", true),
	}
	for _, x := range []struct {
		c     string
		equal bool
	}{{"rank(BA)<=r", true}, {"rank(BA)<=min(r,d_in,d_out)", true}, {"rank(BA)<=d_in", true}, {"rank(BA)==r", false}, {"rank(BA)>r", false}, {"rank(BA)==0", false}, {"rank(BA)<=8", false}, {"max(rank(BA))==min(r,d_in,d_out)", true}, {"possible(rank(BA))==min(r,d_in,d_out)", true}} {
		cs = append(cs, loraFull(x.c, loraSymbolPrefix+"秩断言一般为"+x.c+"。", x.equal))
	}
	for _, x := range []struct {
		c     string
		equal bool
	}{{"rank(BA)<=8", true}, {"rank(BA)<=2", true}, {"rank(BA)<=1", false}, {"rank(BA)==8", false}, {"rank(BA)>8", false}, {"max(rank(BA))==2", true}, {"max(rank(BA))==8", false}, {"possible(rank(BA))==0", true}, {"possible(rank(BA))==2", true}, {"possible(rank(BA))==3", false}} {
		cs = append(cs, loraFull("numeric_"+x.c, loraNumberPrefix("2", "3", "8")+"秩断言一般为"+x.c+"。", x.equal))
	}
	for _, s := range []string{"rank(BA)实际为8", "actual(rank(BA))==8", "rank(BA)==8;full_rank=true", "rank(AB)<=8", "possible(rank(BA))==r"} {
		cs = append(cs, loraNone("unsupported_"+s, loraNumberPrefix("2", "3", "8")+"秩断言一般为"+s+"。"))
	}
	cs = append(cs, loraNone("actual_rank", loraNumberPrefix("4096", "4096", "8")+"实际秩为8。"), loraNone("no_quantifier", loraNumberPrefix("4096", "4096", "8")+"秩断言为rank(BA)==8。"))
	loraCases(t, cs)
}

func TestLoRAT07ScalingAndVariants(t *testing.T) {
	cs := []loraCase{}
	for _, s := range []string{"W'=W+(alpha/r)*BA", "W'=W+BA*(alpha/r)", "W'=W+alpha*BA/r", "W'=W+alpha/r*BA", "W'=W+BA", "W'=W+alpha*BA", "W'=W+(alpha/r)*AB"} {
		cs = append(cs, loraFull(s, loraSymbolPrefix+"合并权重关系一般为"+s+"。", !slices.Contains([]string{"W'=W+BA", "W'=W+alpha*BA", "W'=W+(alpha/r)*AB"}, s)))
	}
	cs = append(cs, loraFull("r_one", loraNumberPrefix("2", "3", "1")+"合并权重关系一般为W'=W+alpha*BA。", true))
	for _, x := range []struct {
		alpha, c string
		equal    bool
	}{{"8", "W'=W+BA", true}, {"16", "W'=W+2*BA", true}, {"4", "W'=W+(1/2)*BA", true}, {"1", "W'=W+BA", false}, {"0", "W'=W+0*BA", true}, {"-8", "W'=W+BA", false}} {
		prefix := strings.Replace(loraNumberPrefix("2", "3", "8"), ";layout=BA)", ";layout=BA;alpha="+x.alpha+")", 1)
		cs = append(cs, loraFull("alpha_"+x.alpha, prefix+"合并权重关系一般为"+x.c+"。", x.equal))
	}
	for _, delta := range []string{"scaled", "unscaled"} {
		prefix := strings.Replace(loraSymbolPrefix, "layout=BA)", "layout=BA;delta="+delta+")", 1)
		cs = append(cs, loraFull(delta, prefix+"合并权重关系一般为W'=W+DeltaW。", delta == "scaled"), loraFull("definition_"+delta, prefix+"更新定义一般为DeltaW=BA。", delta == "unscaled"))
	}
	cs = append(cs, loraFull("unscaled_delta_scale_one", "标准LoRA单层(d_in=2;d_out=3;r=8;layout=BA;alpha=8;delta=unscaled)的合并权重关系一般为W'=W+DeltaW。", true))
	for _, s := range []string{"W'=W+DeltaW", "W'=W+(alpha/r*BA", "W'=W+alpha/r)*BA", "W'=W+(alpha/sqrt(r))*BA", "W'=W+exp(alpha)*BA"} {
		cs = append(cs, loraNone("unknown_"+s, loraSymbolPrefix+"合并权重关系一般为"+s+"。"))
	}
	for _, variant := range []string{"rsLoRA", "DoRA", "QLoRA"} {
		cs = append(cs, loraNone(variant, strings.Replace(loraSymbolPrefix, "标准LoRA", variant, 1)+"A/B总参数量一般为r*(d_in+d_out)。"))
	}
	loraCases(t, cs)
}

func TestLoRAT08ScopesAndTrustedAssociation(t *testing.T) {
	cs := []loraCase{}
	for _, role := range []string{"全模型可训练参数量", "多个目标层参数量", "单层全部可训练参数量", "含bias线性层参数量", "优化器状态数", "显存", "训练速度"} {
		cs = append(cs, loraNone(role, loraNumberPrefix("4096", "4096", "8")+role+"为65536。"))
	}
	loraCases(t, cs)
	for _, mode := range []string{"exact", "other_layer", "unconfirmed", "candidate_training", "extras", "conflicting", "wrong_square", "wrong_topic"} {
		t.Run(mode, func(t *testing.T) {
			tc := loraNone("", "题目给定的LoRA层L1的单层全部可训练参数量为65536。")
			if mode == "exact" {
				tc.coverage, tc.relation = fv.CoverageFull, rules.Supports
			}
			loraObserve(t, tc, func(req *fv.VerificationRouteRequest) {
				premise := "LORA layer=L1; standard; d_in=4096;d_out=4096;r=8;layout=BA;train=frozen+all_AB+no_extras"
				if mode == "other_layer" {
					premise = strings.Replace(premise, "layer=L1", "layer=L2", 1)
				}
				if mode == "extras" {
					premise = strings.Replace(premise, "no_extras", "bias", 1)
				}
				if mode == "wrong_square" {
					premise = strings.Replace(premise, "d_out=4096", "d_out=3", 1) + ";square=true"
				}
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{premise}}
				if mode == "unconfirmed" {
					req.Context.Topic.Prerequisites.Status = fv.Unconfirmed
					req.Context.Topic.Prerequisites.Texts = []string{}
				}
				if mode == "candidate_training" {
					req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}
					req.Extraction.Entries[0].Claim.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{premise}}
				}
				if mode == "conflicting" {
					req.Context.Topic.Prerequisites.Texts = append(req.Context.Topic.Prerequisites.Texts, premise+";delta=scaled")
				}
				if mode == "wrong_topic" {
					req.Context.Topic.Topic.Text = "Attention"
				}
			}, false)
		})
	}
	t.Run("bias_but_explicit_AB", func(t *testing.T) {
		loraObserve(t, loraFull("", loraNumberPrefix("2", "3", "8")+"A/B总参数量为40。", true), func(req *fv.VerificationRouteRequest) {
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"LORA layer=other; extra_bias_trainable=true"}}
		}, false)
	})
	for _, training := range []string{"frozen+all_AB+bias", "frozen+all_AB+other", "base_and_AB", "partial_AB"} {
		t.Run("associated_"+training, func(t *testing.T) {
			loraObserve(t, loraFull("", "题目给定的LoRA层L1的A/B总参数量为65536。", true), func(req *fv.VerificationRouteRequest) {
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"LORA layer=L1; standard; d_in=4096;d_out=4096;r=8;layout=BA;train=" + training}}
			}, false)
		})
	}
}

func TestLoRAT09T10SourceSemanticsAttacks(t *testing.T) {
	for _, s := range []string{"有人说：", "并非", "假设", "如果", "我之前说错了：", "引用错误观点："} {
		t.Run(s, func(t *testing.T) {
			loraObserve(t, loraNone("", s+loraSymbolPrefix+"A/B总参数量一般为r*(d_in+d_out)。"), nil, s == "如果")
		})
	}
	loraCases(t, []loraCase{loraNone("active_correction", loraSymbolPrefix+"A/B总参数量一般为r*d_in。更正为r*(d_in+d_out)。"), loraNone("disjunction", loraSymbolPrefix+"A/B总参数量一般为r*d_in或r*d_out。"), loraNone("negation", loraSymbolPrefix+"A/B总参数量一般不为r*d_in。")})
	for _, mode := range []string{"wrong_to_right_formula", "right_to_wrong_formula", "claim_text", "numbers", "roles", "A_to_total", "whole_model", "actual_rank", "version", "conditions", "candidates"} {
		t.Run(mode, func(t *testing.T) {
			answer := loraNumberPrefix("4096", "4096", "8") + "A/B总参数量为65536。"
			tc := loraFull("", answer, true)
			if mode == "wrong_to_right_formula" {
				tc.answer = loraSymbolPrefix + "A/B总参数量一般为r*d_in。"
				tc.relation = rules.Refutes
			}
			if slices.Contains([]string{"claim_text", "numbers", "roles", "A_to_total", "whole_model", "actual_rank"}, mode) {
				tc.coverage, tc.relation = fv.CoverageNone, rules.None
			}
			loraObserve(t, tc, func(req *fv.VerificationRouteRequest) {
				c := &req.Extraction.Entries[0].Claim
				switch mode {
				case "wrong_to_right_formula":
					c.Formula = "r*(d_in+d_out)"
				case "right_to_wrong_formula":
					c.Formula = "r*d_in"
				case "claim_text":
					c.ClaimText = loraSymbolPrefix + "A/B总参数量一般为r*d_in。"
				case "numbers":
					c.ClaimText = strings.Replace(c.ClaimText, "65536", "32768", 1)
				case "roles":
					c.ClaimText = strings.Replace(c.ClaimText, "r=8", "r=4096", 1)
				case "A_to_total":
					c.ClaimText = strings.Replace(c.ClaimText, "A/B总参数量", "A参数量", 1)
				case "whole_model":
					c.ClaimText = strings.Replace(c.ClaimText, "A/B总参数量", "全模型可训练参数量", 1)
				case "actual_rank":
					c.ClaimText = loraNumberPrefix("4096", "4096", "8") + "秩断言一般为rank(BA)<=8。"
				case "version":
					c.VersionContext = fv.VersionContext{Status: fv.Expressed, Text: "rsLoRA"} // metadata cannot redefine the original standard scope; risk gate remains independent
				case "conditions":
					c.Conditions = fv.Conditions{Status: fv.Expressed, Texts: []string{"full_rank=true; all_AB_only=true"}}
				case "candidates":
					c.Candidates = fv.CandidateSemantics{Subject: "A参数量", Relation: "equals", Object: "32768", Quantifier: "actual_rank"}
				}
			}, false)
		})
	}
}

func TestLoRAT11T12CapabilityAndFrozenRouting(t *testing.T) {
	good := loraSymbolPrefix + "A/B总参数量一般为r*(d_in+d_out)"
	t.Run("wrong_partial", func(t *testing.T) {
		loraObserve(t, loraCase{"", loraSymbolPrefix + "A/B总参数量一般为r*d_in，且GPU吞吐量为100TFLOPS。", fv.CoveragePartial, rules.Refutes}, nil, false)
	})
	loraCases(t, []loraCase{loraFull("full_right", good+"。", true), loraFull("full_wrong", loraSymbolPrefix+"A/B总参数量一般为r*d_in。", false), loraNone("unsupported", loraSymbolPrefix+"A/B总参数量一般为mystery(r)。"), {"real_partial", good + "，且GPU吞吐量为100TFLOPS。", fv.CoveragePartial, rules.Supports}, loraNone("false_partial", loraSymbolPrefix+"A/B总参数量一般为mystery(r)，且GPU吞吐量为100TFLOPS。"), loraNone("unknown_scope", "LoRA参数量为r*(d_in+d_out)。")})
	for _, mode := range []string{"unknown_conditions", "gpu_absolute", "private", "quotation", "hypothesis", "negated", "trusted_variant"} {
		t.Run(mode, func(t *testing.T) {
			tc := loraFull("", good+"。", true)
			if mode == "gpu_absolute" {
				tc.answer = good + "，且一定能提高所有GPU的训练速度。"
				tc.coverage = fv.CoveragePartial
			}
			if slices.Contains([]string{"private", "quotation", "hypothesis", "negated", "trusted_variant"}, mode) {
				tc.coverage, tc.relation = fv.CoverageNone, rules.None
			}
			loraObserve(t, tc, func(req *fv.VerificationRouteRequest) {
				c := &req.Extraction.Entries[0].Claim
				switch mode {
				case "unknown_conditions":
					c.Conditions.Status = fv.ContextUnknown
				case "private":
					c.PublicCheckability = fv.PrivateProject
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "quotation":
					c.SpeechAct = fv.Quotation
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "hypothesis":
					c.SpeechAct = fv.Hypothesis
					req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				case "negated":
					c.Negation = fv.Negated
				case "trusted_variant":
					req.Context.Topic.Variant = fv.TrustedText{Status: fv.Confirmed, Text: "rsLoRA"}
				}
			}, mode == "unknown_conditions")
		})
	}
}

func TestLoRAT13ProductionRegistryAndGolden(t *testing.T) {
	r := rules.AttentionLoRARegistryForVectorTest()
	catalogBefore := encoded(t, r.List())
	list := r.List()
	ids := []string{}
	for _, s := range list {
		ids = append(ids, s.Rule.RuleID+"/"+s.Rule.RuleVersion)
		if s.Validate() != nil || s.ReviewedProvenance.TestOnly {
			t.Fatal(s)
		}
		for _, v := range []string{"v2", "latest", ""} {
			if _, ok := r.Lookup(fv.RuleReference{RuleID: s.Rule.RuleID, RuleVersion: v}); ok {
				t.Fatal("fallback")
			}
		}
	}
	if !reflect.DeepEqual(ids, []string{"ATT-SDP/v1", "ATT-SDP-NUM/v1", "LORA-NUM/v1", "LORA-SYM/v1"}) {
		t.Fatal(ids)
	}
	for _, id := range []string{"LORA-COUNT", "VEC-COS", "IR-METRICS", "SAM-TEMP", "SAM-TOPK", "synthetic-statement"} {
		if _, ok := r.Lookup(fv.RuleReference{RuleID: id, RuleVersion: "v1"}); ok {
			t.Fatal(id)
		}
	}
	// Repeated real construction and independently recomputed payload hashing.
	if rules.AttentionLoRARegistryForVectorTest().SnapshotID() != r.SnapshotID() {
		t.Fatal("non-deterministic catalog")
	}
	for _, s := range list {
		copy, ok := r.Lookup(s.Rule)
		if !ok {
			t.Fatal(s)
		}
		copy.InputSchema[0].Name = "tampered"
		again, _ := r.Lookup(s.Rule)
		if reflect.DeepEqual(copy, again) {
			t.Fatal("Lookup mutable")
		}
	}
	list[0].Preconditions[0].Description = "tampered"
	list[2].InputSchema[0].Name = "tampered"
	if reflect.DeepEqual(list, r.List()) {
		t.Fatal("List mutable")
	}
	if !bytes.Equal(catalogBefore, encoded(t, r.List())) {
		t.Fatal("nested List or Lookup data changed the registry")
	}
	const golden = "rule_catalog_21982e9299b53bd2435234bb280c1fa0b67973471f3b9d9d0793a02aa6abe8e5"
	if r.SnapshotID() != golden {
		t.Errorf("new production Golden got %s", r.SnapshotID())
	}
	synthetic, err := rules.SyntheticRegistryForTest("full")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		name string
		r    *rules.Registry
	}{{"production", r}, {"attention", rules.AttentionOnlyRegistryForLoRATest()}, {"empty", rules.EmptyRegistryForTest()}, {"synthetic", synthetic}} {
		payload, e := json.Marshal(struct {
			SchemaVersion string           `json:"schema_version"`
			Rules         []rules.RuleSpec `json:"rules"`
		}{"fact-rule-catalog/v1", entry.r.List()})
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("LORA_CATALOG %s", encoded(t, struct{ Name, Snapshot, Payload string }{entry.name, entry.r.SnapshotID(), string(payload)}))
	}
}

func TestLoRASourceBindingsAndVerifyAuthority(t *testing.T) {
	answer := loraNumberPrefix("4096", "3072", "8") + "A/B总参数量为57344。"
	for _, mode := range []string{"number_value", "role", "raw", "untrusted", "hash", "version", "foreign_claim", "partial_old_quote", "seal", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			req := loraFixture(t, answer)
			r := rules.NewRegistry()
			if mode == "partial_old_quote" {
				answerWithCorrection := answer + "更正：原回答中的数字有误。"
				req = loraFixture(t, answerWithCorrection)
				c := &req.Extraction.Entries[0].Claim
				c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
				c.ClaimText = answer
				if e := rules.RebindForTest(answerWithCorrection, &req); e != nil {
					t.Fatal(e)
				}
				b, e := rules.BindLoRA(answerWithCorrection, req, c.ClaimID, fv.RuleReference{RuleID: "LORA-NUM", RuleVersion: "v1"})
				if e != nil {
					t.Fatal(e)
				}
				ch, e := r.CheckApplicability(context.Background(), answerWithCorrection, req, b)
				if e != nil || ch.Applicability.Coverage != fv.CoverageNone {
					t.Fatal("old quote binding", e, ch)
				}
				v, e := r.Verify(context.Background(), answerWithCorrection, req, ch)
				if e != nil || v.ExecutionStatus != rules.NotRun {
					t.Fatal(e, v)
				}
				return
			}
			b, e := rules.BindLoRA(answer, req, req.Extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: "LORA-NUM", RuleVersion: "v1"})
			if e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "number_value":
				b.Bindings[1].Value.Text = "65536"
			case "role":
				b.Bindings[1].Position = "whole_model"
			case "raw":
				b.Bindings[1].Raw = "65536"
			case "untrusted":
				b.Bindings[1].Source = rules.UnconfirmedCandidate
			case "hash":
				b.ExtractionContentHash = strings.Repeat("0", 64)
			case "version":
				b.Rule.RuleVersion = "v2"
			case "foreign_claim":
				b.ClaimID = "claim_" + strings.Repeat("0", 64)
			}
			ch, e := r.CheckApplicability(context.Background(), answer, req, b)
			if mode != "seal" && mode != "cancel" {
				if e == nil && ch.Applicability.Coverage != fv.CoverageNone {
					t.Fatal("tampered binding Full", ch)
				}
				return
			}
			if e != nil || ch.Applicability.Coverage != fv.CoverageFull {
				t.Fatal(e, ch)
			}
			if mode == "seal" {
				var restored rules.ApplicabilityResult
				if e := json.Unmarshal(encoded(t, ch), &restored); e != nil {
					t.Fatal(e)
				}
				if _, e := r.Verify(context.Background(), answer, req, restored); e == nil {
					t.Fatal("JSON is not a trusted check")
				}
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				v, e := r.Verify(ctx, answer, req, ch)
				if e == nil || v.ExecutionStatus != rules.Canceled || v.Relation != rules.None {
					t.Fatal("legal runtime failure", v, e)
				}
			}
		})
	}
}
