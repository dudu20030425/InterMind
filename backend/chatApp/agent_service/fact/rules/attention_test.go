package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	rules "ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

const genericLayout = "(Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=none)"

func attentionFixture(t *testing.T, answer, id string) (fv.VerificationRouteRequest, rules.BindingRequest) {
	t.Helper()
	_, req, _ := fixture(t)
	c := &req.Extraction.Entries[0].Claim
	c.ClaimText, c.Formula, c.ClaimType = answer, "", intervieweval.ClaimTypeFormula
	c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
	req.Context.Topic.Topic = fv.TrustedText{Status: fv.Confirmed, Text: "Attention"}
	req.Context.Topic.Variant = fv.TrustedText{Status: fv.Unconfirmed}
	return req, bindAttentionFixture(t, answer, &req, id)
}
func bindAttentionFixture(t *testing.T, answer string, req *fv.VerificationRouteRequest, id string) rules.BindingRequest {
	t.Helper()
	if err := rules.RebindForTest(answer, req); err != nil {
		t.Fatal(err)
	}
	b, err := rules.BindAttention(answer, *req, req.Extraction.Entries[0].Claim.ClaimID, fv.RuleReference{RuleID: id, RuleVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func attentionRun(t *testing.T, answer, id string, status fv.RuleApplicabilityStatus, relation rules.Relation) rules.RuleResult {
	t.Helper()
	req, b := attentionFixture(t, answer, id)
	r := rules.NewRegistry()
	return attentionRunBound(t, r, answer, req, b, status, relation)
}
func attentionRunBound(t *testing.T, r *rules.Registry, answer string, req fv.VerificationRouteRequest, b rules.BindingRequest, status fv.RuleApplicabilityStatus, relation rules.Relation) rules.RuleResult {
	t.Helper()
	before := encoded(t, req)
	canonical, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.CheckApplicability(context.Background(), answer, req, b)
	if err != nil {
		t.Fatal(err)
	}
	if c.Applicability.Status != status {
		t.Fatalf("status got=%s want=%s input=%s", c.Applicability.Status, status, encoded(t, c))
	}
	view, err := r.Catalog(answer, req, []rules.ApplicabilityResult{c})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Checks) != 1 || view.Checks[0].CheckRef != c.Applicability.CheckRef || view.Validate() != nil {
		t.Fatal("catalog identity")
	}
	req.Context.Rules = view // The same exact check is now in planning metadata.
	result, err := r.Verify(context.Background(), answer, req, c)
	if err != nil {
		t.Fatal(err)
	}
	if result.Relation != relation || result.Validate(answer, req, r) != nil {
		t.Fatalf("result got=%s want=%s: %s", result.Relation, relation, encoded(t, result))
	}
	if status != fv.RuleApplicable && result.ExecutionStatus != rules.NotRun {
		t.Fatal("ineligible rule executed")
	}
	if status == fv.RuleApplicable && result.ExecutionStatus != rules.Succeeded {
		t.Fatal("eligible rule not executed")
	}
	if (relation == rules.Refutes || relation == rules.Supports) && (result.Value == nil || len(result.Derivation) == 0 || result.ExpectedForm == "") {
		t.Fatal("missing mathematical basis")
	}
	if status != fv.RuleApplicable && (len(c.Input.Coverage.Covered) > 0 || c.Input.Coverage.Coverage != fv.CoverageNone) {
		t.Fatal("invalid covered diagnostics")
	}
	after, err := fv.CanonicalEncode(answer, req.Extraction)
	if err != nil || !bytes.Equal(canonical, after) {
		t.Fatal("extraction changed")
	}
	req.Context.Rules = fv.RuleCatalogView{SnapshotID: "synthetic-empty-rules/v1", Checks: []fv.RuleApplicability{}}
	if !bytes.Equal(before, encoded(t, req)) {
		t.Fatal("caller source changed")
	}
	t.Logf("ATT_CASE %s", encoded(t, struct {
		Name, Answer string
		Binding      rules.BindingRequest
		Result       rules.RuleResult
	}{t.Name(), answer, b, result}))
	return result
}

func TestAttentionRegistryAndGolden(t *testing.T) {
	r := rules.AttentionOnlyRegistryForLoRATest()
	list := r.List()
	if len(list) != 2 || list[0].Rule != (fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}) || list[1].Rule != (fv.RuleReference{RuleID: "ATT-SDP-NUM", RuleVersion: "v1"}) {
		t.Fatal(list)
	}
	for _, s := range list {
		if s.Validate() != nil || s.ReviewedProvenance.TestOnly {
			t.Fatal(s)
		}
		for _, version := range []string{"latest", "v2"} {
			if _, ok := r.Lookup(fv.RuleReference{RuleID: s.Rule.RuleID, RuleVersion: version}); ok {
				t.Fatal("version fallback")
			}
		}
	}
	for _, id := range []string{"LORA-COUNT", "VEC-COS", "IR-METRICS", "SAM-TEMP", "SAM-TOPK", "synthetic-statement"} {
		if _, ok := r.Lookup(fv.RuleReference{RuleID: id, RuleVersion: "v1"}); ok {
			t.Fatal("unexpected production rule", id)
		}
	}
	payload, err := json.Marshal(struct {
		SchemaVersion string           `json:"schema_version"`
		Rules         []rules.RuleSpec `json:"rules"`
	}{"fact-rule-catalog/v1", list})
	if err != nil {
		t.Fatal(err)
	}
	// Frozen after independent Python hashlib recomputation of this exact payload.
	const golden = "rule_catalog_dacd01ecdf042d1e3fd1dba812db40a8dd2bc5655a0d7dc29afc807401810a42"
	if r.SnapshotID() != golden {
		t.Fatal("Attention catalog Golden changed", r.SnapshotID())
	}
	t.Logf("ATT_CATALOG_PAYLOAD %s", payload)
	t.Logf("ATT_CATALOG_ID %s", r.SnapshotID())
	list[0].InputSchema[0].Name = "changed"
	list[1].Preconditions[0].Description = "changed"
	if reflect.DeepEqual(list, r.List()) {
		t.Fatal("mutable registry ownership")
	}
	if rules.EmptyRegistryForTest().SnapshotID() != "rule_catalog_a492b76e63b43f53205fa92bb1b424bf2a6105588ace53336ef200fd4d593a65" {
		t.Fatal("old empty Golden changed")
	}
}

func TestAttentionSymbolicScaling(t *testing.T) {
	for _, tc := range []struct {
		role, candidate string
		relation        rules.Relation
	}{
		{"分母", "sqrt(d_k)", rules.Supports}, {"分母", "d_k^(1/2)", rules.Supports}, {"分母", "√d_k", rules.Supports}, {"分母", "d_k", rules.Refutes}, {"分母", "d_k^2", rules.Refutes}, {"分母", "1/sqrt(d_k)", rules.Refutes},
		{"乘法缩放因子", "1/sqrt(d_k)", rules.Supports}, {"乘法缩放因子", "d_k^(-1/2)", rules.Supports}, {"乘法缩放因子", "sqrt(d_k)", rules.Refutes}, {"乘法缩放因子", "1/d_k", rules.Refutes}, {"乘法缩放因子", "1/d_k^2", rules.Refutes}, {"分母", "mystery(d_k)", rules.None},
	} {
		t.Run(tc.role+"="+tc.candidate, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			r := attentionRun(t, "标准Attention的一般"+map[string]string{"分母": "缩放分母", "乘法缩放因子": "乘法缩放因子"}[tc.role]+"为"+tc.candidate+"。", "ATT-SDP", status, tc.relation)
			if tc.relation == rules.Refutes && !strings.Contains(strings.Join(r.Derivation, " "), "d_k=4") {
				t.Fatal("missing universal counterexample")
			}
		})
	}
	for i, answer := range []string{"标准Scaled Dot-Product Attention的分母为sqrt(d_k)。", "标准缩放点积注意力的分母为d_k。", "For standard scaled dot-product attention, the denominator is sqrt(d_k).", "For standard scaled dot-product attention, the multiplicative scale is d_k^(-1/2)."} {
		t.Run(fmt.Sprintf("language_%d", i), func(t *testing.T) {
			relation := rules.Supports
			if i == 1 {
				relation = rules.Refutes
			}
			attentionRun(t, answer, "ATT-SDP", fv.RuleApplicable, relation)
		})
	}
}

func TestAttentionFullFormula(t *testing.T) {
	for _, tc := range []struct {
		formula  string
		relation rules.Relation
	}{
		{"softmax(QK^T/sqrt(d_k))V", rules.Supports}, {"softmax(QK^T/sqrt(d_k))*V", rules.Supports}, {"softmax(QK^T/d_k^(1/2))V", rules.Supports}, {"softmax(QK^T/√d_k)V", rules.Supports}, {"softmax(QK^T/sqrt(d_k),axis=key)V", rules.Supports},
		{"softmax(QK^T/d_k)V", rules.Refutes}, {"softmax(QK^T/d_k^2)V", rules.Refutes}, {"softmax(QK^T)V/sqrt(d_k)", rules.Refutes}, {"softmax(QK^T/sqrt(d_k)V)", rules.Refutes}, {"softmax(QK/sqrt(d_k))V", rules.Refutes}, {"softmax(QK^T/sqrt(d_k))V^T", rules.Refutes}, {"softmax(Q)K^TV", rules.None},
	} {
		t.Run(tc.formula, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			attentionRun(t, "标准Attention"+genericLayout+"的公式为"+tc.formula+"。", "ATT-SDP", status, tc.relation)
		})
	}
	for _, tc := range []struct {
		layout, formula string
		relation        rules.Relation
	}{
		{"Q:2×1;K:3×1;V:3×5;positive;mask=none", "softmax(QK^T/d_k)V", rules.Supports},
		{"Q:2×4;K:1×4;V:1×5;positive;mask=none", "softmax(QK^T/d_k)V", rules.Supports},
		{"Q:2×4;K:3×4;V:3×5;positive;mask=none", "softmax(QK^T/d_k)V", rules.Refutes},
		{"Q:2×4;K:3×4;V:3×5;positive;mask=none", "softmax(QK/sqrt(d_k))V", rules.Refutes},
		{"Q:2×4;K:4×4;V:4×5;positive;mask=none", "softmax(QK/sqrt(d_k))V", rules.None},
		{"Q:2×4;K:3×4;V:3×3;positive;mask=none", "softmax(QK^T/sqrt(d_k))V^T", rules.None},
	} {
		t.Run(tc.layout+tc.formula, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			attentionRun(t, "标准Attention("+tc.layout+")的公式为"+tc.formula+"。", "ATT-SDP", status, tc.relation)
		})
	}
}

func TestAttentionShapeAndAxis(t *testing.T) {
	for _, tc := range []struct {
		role, value string
		relation    rules.Relation
	}{
		{"scores维度", "nq×nk", rules.Supports}, {"scores维度", "nq×dk", rules.Refutes}, {"输出维度", "nq×dv", rules.Supports}, {"输出维度", "nq×dk", rules.Refutes}, {"输出维度", "nq×5", rules.Refutes}, {"输出维度", "nk×dv", rules.Refutes}, {"输出维度", "weird", rules.None},
		{"Softmax方向", "key", rules.Supports}, {"Softmax方向", "query", rules.Refutes}, {"Softmax方向", "逐行", rules.Supports}, {"Softmax方向", "逐列", rules.Refutes}, {"Softmax方向", "row", rules.None}, {"Softmax方向", "column", rules.None}, {"Softmax方向", "axis=-1", rules.None},
	} {
		t.Run(tc.role+tc.value, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			attentionRun(t, "标准Attention"+genericLayout+"的"+tc.role+"为"+tc.value+"。", "ATT-SDP", status, tc.relation)
		})
	}
	for _, tc := range []struct {
		layout, role, value string
		relation            rules.Relation
	}{
		{"Q:2×4;K:3×4;V:3×4;positive;mask=none", "输出维度", "nq×dk", rules.Supports},
		{"Q:2×4;K:3×4;V:3×5;positive;mask=none", "输出维度", "nq×dk", rules.Refutes},
		{"Q:2×4;K:3×4;V:3×5;positive;mask=none", "输出维度", "2×5", rules.Supports},
		{"Q:1×4;K:1×4;V:1×5;positive;mask=none", "Softmax方向", "query", rules.None},
		{"Q:2×4;K:2×4;V:2×5;positive;mask=none", "Softmax方向", "query", rules.Refutes},
		{"Q:2×4;K:3×4;V:3×5;positive;mask=none", "Softmax方向", "query", rules.Refutes},
	} {
		t.Run(tc.layout+tc.role, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			v := attentionRun(t, "标准Attention("+tc.layout+")的"+tc.role+"为"+tc.value+"。", "ATT-SDP", status, tc.relation)
			t.Logf("ATT_SHAPE_JSON %s", encoded(t, struct {
				Layout, Role, Candidate string
				Relation                rules.Relation
				Value                   *rules.Value
				ExecutionStatus         rules.ExecutionStatus
			}{tc.layout, tc.role, tc.value, v.Relation, v.Value, v.ExecutionStatus}))
		})
	}
}

func TestAttentionLayoutPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		layout string
		status fv.RuleApplicabilityStatus
	}{
		{"Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=valid", fv.RuleApplicable},
		{"Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=all_masked", fv.RuleNotApplicable},
		{"Q:nq×dk;K:nk×dk;V:nk×dv;positive;mask=unknown", fv.RuleAmbiguous},
		{"Q:2×4;K:3×5;V:3×6;positive;mask=none", fv.RuleNotApplicable},
		{"Q:2×4;K:3×4;V:2×6;positive;mask=none", fv.RuleNotApplicable},
		{"Q:0×4;K:3×4;V:3×6;positive;mask=none", fv.RuleNotApplicable},
		{"Q:-2×4;K:3×4;V:3×6;positive;mask=none", fv.RuleNotApplicable},
		{"Q:2×4;K:3×4;V:3×6;mask=none", fv.RuleNotApplicable},
	} {
		t.Run(tc.layout, func(t *testing.T) {
			relation := rules.None
			if tc.status == fv.RuleApplicable {
				relation = rules.Supports
			}
			v := attentionRun(t, "标准Attention("+tc.layout+")的输出维度为nq×dv。", "ATT-SDP", tc.status, relation)
			if tc.status != fv.RuleApplicable && len(v.Check.Input.Coverage.Missing) == 0 {
				t.Fatal("negative diagnostics discarded")
			}
		})
	}
	attentionRun(t, "标准Attention的公式为softmax(QK^T/d_k)V。", "ATT-SDP", fv.RuleAmbiguous, rules.None)
	attentionRun(t, "标准Attention(Q:2×1;K:3×1;V:3×5;positive;mask=none)的分母为d_k。", "ATT-SDP", fv.RuleAmbiguous, rules.None)
}

func TestAttentionNumericExactAndRounded(t *testing.T) {
	for _, dk := range []int64{1, 4, 16, 64, 256} {
		for _, role := range []string{"分母", "乘法缩放因子"} {
			for _, wrong := range []bool{false, true} {
				name := fmt.Sprintf("dk%d_%s_wrong%v", dk, role, wrong)
				t.Run(name, func(t *testing.T) {
					value := math.Sqrt(float64(dk))
					if role == "乘法缩放因子" {
						value = 1 / value
					}
					if wrong {
						value += 1
					}
					candidate := fmt.Sprintf("%g", value)
					answer := fmt.Sprintf("标准Attention中，d_k=%d，%s为%s。", dk, role, candidate)
					relation := rules.Supports
					if wrong {
						relation = rules.Refutes
					}
					v := attentionRun(t, answer, "ATT-SDP-NUM", fv.RuleApplicable, relation)
					t.Logf("ATT_MATH_JSON %s", encoded(t, struct {
						DK                    int64
						Role, Mode, Candidate string
						Digits                int
						Value                 *rules.Value
						Relation              rules.Relation
						ExecutionStatus       rules.ExecutionStatus
					}{dk, role, "exact", candidate, -1, v.Value, v.Relation, v.ExecutionStatus}))
				})
			}
		}
	}
	for _, tc := range []struct {
		dk, candidate, role, operator string
		relation                      rules.Relation
		mode                          string
		digits                        int
	}{
		{"2", "1.41421356", "分母", "为", rules.Refutes, "exact", -1},
		{"2", "1.41421356", "分母", "约为", rules.None, "approximate", -1},
		{"2", "1.41421356", "分母", "保留8位小数为", rules.Supports, "rounded", 8},
		{"2", "1.41421357", "分母", "保留8位小数为", rules.Refutes, "rounded", 8},
		{"2", "0.70710678", "乘法缩放因子", "保留8位小数为", rules.Supports, "rounded", 8},
		{"2", "1.41", "分母", "保留2位小数为", rules.Supports, "rounded", 2},
		{"64", "8.000000000000001", "分母", "为", rules.Refutes, "exact", -1},
		{"64", "0.12500000000000001", "乘法缩放因子", "为", rules.Refutes, "exact", -1},
		{"1", "d_k", "分母", "为", rules.Supports, "exact", -1},
		{"4", "d_k", "分母", "为", rules.Refutes, "exact", -1},
		{"1", "d_k", "乘法缩放因子", "为", rules.Supports, "exact", -1},
		{"64", "0.125", "分母", "为", rules.Refutes, "exact", -1},
		{"64", "8", "乘法缩放因子", "为", rules.Refutes, "exact", -1},
		{"64", "-8", "分母", "为", rules.Refutes, "exact", -1},
		{"64", "0", "分母", "为", rules.Refutes, "exact", -1},
		{"67108864", "8192", "分母", "为", rules.Supports, "exact", -1},
	} {
		t.Run(tc.dk+tc.role+tc.operator+tc.candidate, func(t *testing.T) {
			status := fv.RuleApplicable
			if tc.relation == rules.None {
				status = fv.RuleAmbiguous
			}
			v := attentionRun(t, "标准Attention中，d_k="+tc.dk+"，"+tc.role+tc.operator+tc.candidate+"。", "ATT-SDP-NUM", status, tc.relation)
			dk := int64(0)
			fmt.Sscan(tc.dk, &dk)
			t.Logf("ATT_MATH_JSON %s", encoded(t, struct {
				DK                    int64
				Role, Mode, Candidate string
				Digits                int
				Value                 *rules.Value
				Relation              rules.Relation
				ExecutionStatus       rules.ExecutionStatus
			}{dk, tc.role, tc.mode, tc.candidate, tc.digits, v.Value, v.Relation, v.ExecutionStatus}))
		})
	}
	attentionRun(t, "For standard scaled dot-product attention, d_k=64, the denominator is 8.", "ATT-SDP-NUM", fv.RuleApplicable, rules.Supports)
	attentionRun(t, "For standard scaled dot-product attention, d_k=2, the denominator rounded to 8 decimal places is 1.41421356.", "ATT-SDP-NUM", fv.RuleApplicable, rules.Supports)
}

func TestAttentionNumericInvalidInputs(t *testing.T) {
	for _, dk := range []string{"0", "-1", "1.5", "67108865", "9007199254740993", "9223372036854775808", "NaN", "Inf", "abc", "+4", "04"} {
		t.Run("dk_"+dk, func(t *testing.T) {
			attentionRun(t, "标准Attention中，d_k="+dk+"，分母为2。", "ATT-SDP-NUM", fv.RuleNotApplicable, rules.None)
		})
	}
	for _, value := range []string{"NaN", "Inf", "-Inf", "1abc", "8%", "8m", "1e999", strings.Repeat("9", 65)} {
		t.Run("value_"+value, func(t *testing.T) {
			attentionRun(t, "标准Attention中，d_k=64，分母为"+value+"。", "ATT-SDP-NUM", fv.RuleAmbiguous, rules.None)
		})
	}
	attentionRun(t, "标准Attention(Q:2×4;K:3×4;V:3×5;positive;mask=none)中，d_k=64，分母为8。", "ATT-SDP-NUM", fv.RuleAmbiguous, rules.None)
	attentionRun(t, "标准Attention中，d_k=2，分母保留9位小数为1.414213562。", "ATT-SDP-NUM", fv.RuleAmbiguous, rules.None)
}

func TestAttentionActualPlannerBridge(t *testing.T) {
	for _, mode := range []string{"full", "partial", "gpu_comparison_gate", "ambiguous_condition_gate", "unmatched", "private", "two_catalog_entries"} {
		t.Run(mode, func(t *testing.T) {
			answer := "标准Attention的分母为d_k。"
			if mode == "partial" {
				answer = "标准Attention的分母为sqrt(d_k)，且GPU吞吐量为100TFLOPS。"
			}
			if mode == "gpu_comparison_gate" {
				answer = "标准Attention的分母为sqrt(d_k)，因此在所有GPU上速度都更快。"
			}
			if mode == "unmatched" {
				answer = "Attention的分母为d_k。"
			}
			req, b := attentionFixture(t, answer, "ATT-SDP")
			if mode == "ambiguous_condition_gate" {
				req.Extraction.Entries[0].Claim.Conditions.Status = fv.ContextUnknown
				b = bindAttentionFixture(t, answer, &req, "ATT-SDP")
			}
			if mode == "private" {
				req.Extraction.Entries[0].Claim.PublicCheckability = fv.PrivateProject
				req.Extraction.Entries[0].Preliminary.Verdict = fv.PreliminaryUnknown
				b = bindAttentionFixture(t, answer, &req, "ATT-SDP")
			}
			r := rules.NewRegistry()
			c, err := r.CheckApplicability(context.Background(), answer, req, b)
			if err != nil {
				t.Fatal(err)
			}
			checks := []rules.ApplicabilityResult{c}
			if mode == "two_catalog_entries" {
				b2, err := rules.BindAttention(answer, req, b.ClaimID, fv.RuleReference{RuleID: "ATT-SDP-NUM", RuleVersion: "v1"})
				if err != nil {
					t.Fatal(err)
				}
				c2, err := r.CheckApplicability(context.Background(), answer, req, b2)
				if err != nil {
					t.Fatal(err)
				}
				if c2.Applicability.Status == fv.RuleApplicable {
					t.Fatal("symbolic sent to numeric rule")
				}
				checks = append(checks, c2)
			}
			view, err := r.Catalog(answer, req, checks)
			if err != nil {
				t.Fatal(err)
			}
			req.Context.Rules = view
			before := encoded(t, req.Extraction)
			hash := req.ExtractionContentHash
			plan, err := fact.PlanVerification(context.Background(), answer, req)
			if err != nil || plan.Validate(answer, req) != nil {
				t.Fatal(err)
			}
			p := plan.Claims[0]
			switch mode {
			case "full", "two_catalog_entries":
				if !reflect.DeepEqual(p.RequiredMethods, []fv.VerificationMethod{fv.MethodRule}) || p.Demand.RuleCalls != 1 || len(p.Rules) != 1 {
					t.Fatal(p)
				}
			case "partial":
				if !reflect.DeepEqual(p.RequiredMethods, []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}) || p.Demand.RuleCalls != 1 || p.RuleCoverage != fv.CoveragePartial {
					t.Fatal(p)
				}
			case "gpu_comparison_gate", "ambiguous_condition_gate":
				if c.Applicability.Status != fv.RuleApplicable || p.Disposition != fv.RouteBlocked || p.Reason != fv.ReasonConditionsMissing || p.Demand.RuleCalls != 0 {
					t.Fatal(c, p)
				}
			case "unmatched", "private":
				if slices.Contains(p.RequiredMethods, fv.MethodRule) || p.Demand.RuleCalls != 0 {
					t.Fatal(p)
				}
			}
			if !bytes.Equal(before, encoded(t, req.Extraction)) || hash != req.ExtractionContentHash || p.ClaimID != b.ClaimID {
				t.Fatal("source or identity changed")
			}
			t.Logf("ATT_PLAN_JSON %s", encoded(t, struct {
				Mode, Answer string
				Check        rules.ApplicabilityResult
				Plan         fv.RoutePlan
			}{mode, answer, c, plan}))
		})
	}
}
