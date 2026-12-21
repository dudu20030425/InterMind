package rules

import (
	"context"
	"encoding/json"
	"math/big"
	"reflect"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Internal test package bridge; never compiled into production.
func AttentionLoRARegistryForVectorTest() *Registry {
	r, err := newRegistry(append(attentionRegistrations(), loraRegistrations()...), false)
	if err != nil {
		panic(err)
	}
	return r
}

type VectorMathCaseForTest struct {
	ID, A, B, C string
	Eligible    bool
	Relation    Relation
}

func VectorMathCasesForTest() []VectorMathCaseForTest {
	cs := []VectorMathCaseForTest{
		{"T01_parallel", "[1,0]", "[1,0]", "1", true, Supports},
		{"T01_antiparallel", "[1,0]", "[-1,0]", "-1", true, Supports},
		{"T01_orthogonal", "[1,0]", "[0,1]", "0", true, Supports},
		{"T01_scaled", "[1,2]", "[2,4]", "1", true, Supports},
		{"T01_negative_scaled", "[1,2]", "[-2,-4]", "-1", true, Supports},
		{"T01_four_fifths", "[1,2]", "[2,1]", "0.8", true, Supports},
		{"T01_orthogonal_mixed", "[3,4]", "[4,-3]", "0", true, Supports},
		{"T01_irrational", "[1,0]", "[1,1]", "0.7071067812", true, Supports},
		{"T02_one_positive", "[7]", "[3]", "1", true, Supports},
		{"T02_one_negative", "[-7]", "[3]", "-1", true, Supports},
		{"T02_mixed", "[1,-2,3]", "[-4,5,6]", "0", true, Refutes},
		{"T02_wrong_sign", "[1,2]", "[2,1]", "-0.8", true, Refutes},
		{"T03_decimal", "[0.1,0.2]", "[0.2,0.1]", ".8", true, Supports},
		{"T03_scientific", "[+1.0e2,2E2]", "[2e-2,1.e-2]", "8e-1", true, Supports},
		{"T04_large", "[1e200,1e200]", "[1e200,-1e200]", "0", true, Supports},
		{"T04_small", "[1e-200,1e-200]", "[1e-200,1e-200]", "1", true, Supports},
		{"T04_scale_gap", "[1e300,1e300]", "[1e-300,1e-300]", "1", true, Supports},
		{"T04_positive_limit", "[1e300]", "[1e300]", "1", true, Supports},
		{"T04_negative_limit", "[1e-300]", "[-1e-300]", "-1", true, Supports},
		{"T04_mixed_scale", "[1e300,1e-300]", "[1e-300,1e300]", "0", true, Supports},
		{"T04_max_mantissa_exponent", "[12345678901234567890123456789012e300]", "[12345678901234567890123456789012e300]", "1", true, Supports},
		{"T05_cancellation", "[1e200,1,1e200]", "[1e200,1,-1e200]", "0", true, Supports},
		{"T05_near_parallel", "[1,1e-12]", "[1,0]", "1", true, Supports},
		{"T05_near_antiparallel", "[1,1e-12]", "[-1,0]", "-1", true, Supports},
		{"T05_near_orthogonal", "[1,0]", "[1e-12,1]", "1e-12", true, Supports},
		{"T05_near_orthogonal_wrong", "[1,0]", "[1e-12,1]", "1e-6", true, Refutes},
		{"T06_zero_upper_tie", "[1,0]", "[0,1]", "1e-9", true, Supports},
		{"T06_zero_lower_tie", "[1,0]", "[0,1]", "-1e-9", true, Supports},
		{"T06_zero_just_outside", "[1,0]", "[0,1]", "1.0000000000000000000001e-9", true, Refutes},
		{"T06_zero_just_inside", "[1,0]", "[0,1]", "0.9999999999999999999999e-9", true, Supports},
		{"T06_positive_tie", "[1,2]", "[2,1]", "0.800000001", true, Supports},
		{"T06_positive_lower_tie", "[1,2]", "[2,1]", "0.799999999", true, Supports},
		{"T06_positive_just_outside", "[1,2]", "[2,1]", "0.80000000100000000000000000001", true, Refutes},
		{"T06_negative_tie", "[1,2]", "[-2,-1]", "-0.800000001", true, Supports},
		{"T06_negative_lower_tie", "[1,2]", "[-2,-1]", "-0.799999999", true, Supports},
		{"T06_negative_just_outside", "[1,2]", "[-2,-1]", "-0.80000000100000000000000000001", true, Refutes},
		{"T06_one_tie", "[1]", "[1]", "0.999999999", true, Supports},
		{"T06_minus_one_tie", "[1]", "[-1]", "-0.999999999", true, Supports},
		{"T06_irrational_inside", "[1,0]", "[1,1]", "0.7071067821865475244", true, Supports},
		{"T06_irrational_outside", "[1,0]", "[1,1]", "0.7071067821865475245", true, Refutes},
		{"T06_negative_irrational_inside", "[-1,0]", "[1,1]", "-0.7071067821865475244", true, Supports},
		{"T06_negative_irrational_outside", "[-1,0]", "[1,1]", "-0.7071067821865475245", true, Refutes},
		{"T06_outside_range_near_one", "[1]", "[1]", "1.0000000001", true, Refutes},
		{"T06_outside_range_near_minus_one", "[1]", "[-1]", "-1.0000000001", true, Refutes},
		{"T06_huge_candidate", "[1,2]", "[2,1]", "1e300", true, Refutes},
		{"T07_empty", "[]", "[1]", "1", false, None},
		{"T07_dimension", "[1,2]", "[1]", "1", false, None},
		{"T07_zero_a", "[0,0]", "[1,2]", "0", false, None},
		{"T07_zero_b", "[1,2]", "[0,0]", "0", false, None},
		{"T07_both_zero", "[-0,0.0]", "[0e200,0]", "0", false, None},
		{"T07_nan", "[NaN,1]", "[1,1]", "0", false, None},
		{"T07_inf", "[Inf,1]", "[1,1]", "0", false, None},
		{"T07_candidate_nan", "[1]", "[1]", "NaN", false, None},
		{"T07_candidate_inf", "[1]", "[1]", "Inf", false, None},
		{"T07_internal_space", "[1 2]", "[12]", "1", false, None},
		{"T07_separated_sign", "[- 1]", "[-1]", "1", false, None},
		{"T07_internal_exponent_space", "[1e 2]", "[100]", "1", false, None},
		{"T07_double_comma", "[1,,2]", "[1,2]", "1", false, None},
		{"T07_fraction", "[1/2]", "[1]", "1", false, None},
		{"T07_ellipsis", "[1,...]", "[1,2]", "1", false, None},
		{"T08_exponent_upper", "[1e301]", "[1]", "1", false, None},
		{"T08_exponent_lower", "[1e-301]", "[1]", "1", false, None},
		{"T08_exponent_digits", "[1e0000]", "[1]", "1", false, None},
		{"T08_significant_limit", "[12345678901234567890123456789012]", "[1]", "1", true, Supports},
		{"T08_significant_over", "[123456789012345678901234567890123]", "[1]", "1", false, None},
	}
	vec := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("1,", n), ",") + "]" }
	cs = append(cs, VectorMathCaseForTest{"T08_dim64", vec(64), vec(64), "1", true, Supports}, VectorMathCaseForTest{"T08_dim65", vec(65), vec(65), "1", false, None},
		VectorMathCaseForTest{"T08_token48", "[" + strings.Repeat("0", 47) + "1]", "[1]", "1", true, Supports}, VectorMathCaseForTest{"T08_token49", "[" + strings.Repeat("0", 48) + "1]", "[1]", "1", false, None},
		VectorMathCaseForTest{"T08_statement_bytes", "[" + strings.Repeat(" ", 1000) + "1]", "[1]", "1", false, None})
	tiny := "[0." + strings.Repeat("0", 40) + "1e-300]"
	cs = append(cs, VectorMathCaseForTest{"T04_min_token_magnitude", tiny, tiny, "1", true, Supports})
	return cs
}
func VectorAnswerForTest(c VectorMathCaseForTest) string {
	return "向量a=" + c.A + "，向量b=" + c.B + "，余弦相似度为" + c.C + "。"
}

func TestVectorT01T08Mathematics(t *testing.T) {
	for _, c := range VectorMathCasesForTest() {
		t.Run(c.ID, func(t *testing.T) {
			_, v, ok := vectorCapability(VectorAnswerForTest(c), fv.TrustedTopicContext{}, fv.InputRef{})
			if ok != c.Eligible || ok && v.relation != c.Relation {
				t.Fatal(c, ok, v)
			}
			ds, qs := "", ""
			if ok {
				a, _ := parseCosineVector(c.A)
				b, _ := parseCosineVector(c.B)
				d, q, good := cosineProducts(a, b)
				if !good {
					t.Fatal("domain invariant")
				}
				ds, qs = d.RatString(), q.RatString()
				if v.value == nil || v.value.Kind != Expression || v.value.Text != v.expected {
					t.Fatal("reference contract")
				}
			}
			row := struct {
				Case            VectorMathCaseForTest
				Eligible        bool
				Relation        Relation
				Reference, D, Q string
			}{c, ok, v.relation, v.expected, ds, qs}
			data, _ := json.Marshal(row)
			t.Logf("VEC_MATH %s", data)
		})
	}
}

func TestVectorMathematicalPropertiesAndOwnership(t *testing.T) {
	a, _ := parseCosineVector("[1,-2,3]")
	b, _ := parseCosineVector("[-4,5,6]")
	before := []string{}
	for _, v := range append(append([]*big.Rat{}, a...), b...) {
		before = append(before, v.RatString())
	}
	d, q, ok := cosineProducts(a, b)
	if !ok {
		t.Fatal("base")
	}
	bd, bq, ok := cosineProducts(b, a)
	if !ok || d.Cmp(bd) != 0 || q.Cmp(bq) != 0 {
		t.Fatal("symmetry")
	}
	baseRef, _ := cosineReference(d, q)
	for _, k := range []string{"2", "1e200", "1e-200", "-2", "-1e200", "-1e-200"} {
		t.Run(k, func(t *testing.T) {
			scale, _ := vectorNumber(k)
			scaled := []*big.Rat{}
			for _, v := range a {
				scaled = append(scaled, new(big.Rat).Mul(v, scale))
			}
			nd, nq, ok := cosineProducts(scaled, b)
			if !ok {
				t.Fatal("scaled")
			}
			left := new(big.Rat).Mul(new(big.Rat).Mul(nd, nd), q)
			right := new(big.Rat).Mul(new(big.Rat).Mul(d, d), nq)
			if left.Cmp(right) != 0 || nd.Sign() != d.Sign()*scale.Sign() {
				t.Fatal("exact scaling identity")
			}
			reference, ok := cosineReference(nd, nq)
			if !ok {
				t.Fatal("display")
			}
			want := baseRef
			if scale.Sign() < 0 {
				want = "-" + baseRef
			}
			if reference != want {
				t.Fatal(reference, want)
			}
			values := []string{}
			for _, v := range scaled {
				values = append(values, v.RatString())
			}
			data, _ := json.Marshal(struct {
				Scale           string
				A               []string
				B               []string
				Reference, D, Q string
			}{k, values, before[3:], reference, nd.RatString(), nq.RatString()})
			t.Logf("VEC_PROPERTY %s", data)
		})
	}
	after := []string{}
	for _, v := range append(append([]*big.Rat{}, a...), b...) {
		after = append(after, v.RatString())
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("operands mutated")
	}
	// A deliberately oversized intermediate is rejected; no panic or escalation.
	huge := new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), MaxCosineRatBits+1))
	if _, _, ok := cosineProducts([]*big.Rat{huge}, []*big.Rat{big.NewRat(1, 1)}); ok {
		t.Fatal("intermediate limit")
	}
}

func TestVectorRegistrationCompletenessAndCancellation(t *testing.T) {
	r := NewRegistry()
	for _, s := range r.List() {
		entry := r.entries[s.Rule]
		if s.Validate() != nil || entry.check == nil || entry.verify == nil || s.ReviewedProvenance.TestOnly {
			t.Fatal(s)
		}
	}
	for _, part := range []string{"check", "verify"} {
		entry := vectorRegistrations()[0]
		if part == "check" {
			entry.check = nil
		} else {
			entry.verify = nil
		}
		if _, e := newRegistry([]registration{entry}, false); e == nil {
			t.Fatal("incomplete registration")
		}
	}
	e := vectorRegistrations()[0]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.check(ctx, checkData{}); err == nil {
		t.Fatal("checker cancellation")
	}
	if _, err := e.verify(ctx, RuleInput{}); err == nil {
		t.Fatal("verifier cancellation")
	}
	if _, err := e.verify(context.Background(), RuleInput{}); err == nil {
		t.Fatal("unchecked capability invariant")
	}
}
