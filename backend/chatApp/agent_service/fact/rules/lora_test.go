package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Only linked into tests; the historical test still exercises real registrations
// and the real constructor, with its original assertions and Golden unchanged.
func AttentionOnlyRegistryForLoRATest() *Registry {
	r, err := newRegistry(attentionRegistrations(), false)
	if err != nil {
		panic(err)
	}
	return r
}

const loraGeneric = "标准LoRA单层(positive-integers;layout=BA)的"

func loraNumeric(di, do, r string) string {
	return fmt.Sprintf("标准LoRA单层(d_in=%s;d_out=%s;r=%s;layout=BA)的", di, do, r)
}

func TestLoRAPolynomialProofAndBounds(t *testing.T) {
	want, _ := parseLoRAPoly("r*(d_in+d_out)")
	for _, s := range []string{"r*(d_in+d_out)", "r*d_in+r*d_out", "d_out*r+d_in*r", "(d_in+d_out)*r", "((r*d_out)+(d_in*r))", "0+r*(d_in+d_out)"} {
		t.Run("equivalent_"+s, func(t *testing.T) {
			p, ok := parseLoRAPoly(s)
			if !ok || loraCanonical(p, false) != loraCanonical(want, false) {
				t.Fatal(s)
			}
		})
	}
	for _, s := range []string{"r*d_in*d_out", "r*d_in", "r*d_out", "d_in*d_out", "2*r*d_in"} {
		t.Run("nonidentity_"+s, func(t *testing.T) {
			p, ok := parseLoRAPoly(s)
			if !ok || loraCanonical(p, false) == loraCanonical(want, false) {
				t.Fatal(s)
			}
		})
	}
	square, _ := parseLoRAPoly("2*r*d_in")
	if loraCanonical(square, true) != loraCanonical(want, true) {
		t.Fatal("square quotient ring")
	}
	for _, s := range []string{"", "mystery(r)", "r/(d_in+d_out)", "r**d_in", "r(d_in+d_out)", "r-d_in", "r^2", "r\n*d_in", "(r", "r)", "r+", "-1", "01", "1.0", "r*d", "α", strings.Repeat("(", 14) + "r" + strings.Repeat(")", 14), strings.Repeat("r*", 9) + "r", strings.Repeat("1", 385), "r+" + strings.Repeat("1", 383)} {
		t.Run("unsupported_"+s, func(t *testing.T) {
			if _, ok := parseLoRAPoly(s); ok {
				t.Fatal("unbounded/unknown accepted", s)
			}
		})
	}
	tooManyTerms := strings.TrimSuffix(strings.Repeat("(r+d_in+d_out+1)*", 4), "*")
	if _, ok := parseLoRAPoly(tooManyTerms); ok {
		t.Fatal("expanded term bound")
	}
}

func TestLoRAExactIntegersAndOperandOwnership(t *testing.T) {
	for _, tc := range []struct{ name, di, do, r, a, b, total, base string }{
		{"standard", "4096", "4096", "8", "32768", "32768", "65536", "16777216"},
		{"rectangle", "3", "5", "2", "6", "10", "16", "15"},
		{"rank_one", "3", "5", "1", "3", "5", "8", "15"},
		{"equal", "2", "2", "1", "2", "2", "4", "4"},
		{"overcomplete", "2", "3", "9", "18", "27", "45", "6"},
		{"float_boundary", "9007199254740993", "2", "1", "9007199254740993", "2", "9007199254740995", "18014398509481986"},
		{"int64_boundary", "9223372036854775808", "3", "2", "18446744073709551616", "6", "18446744073709551622", "27670116110564327424"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := [3]*big.Int{}
			for i, s := range []string{tc.di, tc.do, tc.r} {
				d[i], _ = loraInteger(s, 128, true)
			}
			before := []string{d[0].String(), d[1].String(), d[2].String()}
			a, b, n, w := loraCounts(d, false)
			actual := []string{a.String(), b.String(), n.String(), w.String()}
			if !reflect.DeepEqual(actual, []string{tc.a, tc.b, tc.total, tc.base}) {
				t.Fatal(actual)
			}
			as, bs, _, _ := loraCounts(d, true)
			if as.Cmp(b) != 0 || bs.Cmp(a) != 0 {
				t.Fatal("swapped roles")
			}
			poly, _ := parseLoRAPoly("r*(d_in+d_out)")
			if loraEvaluate(poly, d).Cmp(n) != 0 {
				t.Fatal("exact polynomial")
			}
			if !reflect.DeepEqual(before, []string{d[0].String(), d[1].String(), d[2].String()}) {
				t.Fatal("operands mutated")
			}
			for _, v := range poly {
				if v.Cmp(big.NewInt(1)) != 0 {
					t.Fatal("coefficient mutated")
				}
			}
		})
	}
	for _, s := range []string{"0", "-1", "1.5", "01", "+1", "1e3", strings.Repeat("9", 129)} {
		t.Run("invalid_"+s, func(t *testing.T) {
			if _, ok := loraInteger(s, 128, true); ok {
				t.Fatal("invalid dimension", s)
			}
		})
	}
}

func TestLoRAInternalRegistrationAndCapability(t *testing.T) {
	r := NewRegistry()
	for _, s := range r.List() {
		e := r.entries[s.Rule]
		if e.check == nil || e.verify == nil || s.Validate() != nil || s.ReviewedProvenance.TestOnly {
			t.Fatal(s)
		}
	}
	for _, numeric := range []bool{false, true} {
		reg := loraRegistrations()[0]
		if numeric {
			reg = loraRegistrations()[1]
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, e := reg.check(ctx, checkData{}); e == nil {
			t.Fatal("check cancellation")
		}
		if _, e := reg.verify(ctx, RuleInput{}); e == nil {
			t.Fatal("verify cancellation")
		}
		if _, e := reg.verify(context.Background(), RuleInput{}); e == nil {
			t.Fatal("unchecked invariant")
		}
	}
}

// Stable, actual Go mathematical observations consumed by the independent
// Python standard-library audit. These go through the same shared capability
// used by the Registry; the external tests additionally exercise trusted seals.
func TestLoRAIndependentMathObservations(t *testing.T) {
	for _, d := range [][3]string{{"4096", "4096", "8"}, {"3", "5", "1"}, {"2", "2", "1"}, {"2", "3", "9"}, {"9007199254740993", "2", "1"}, {"9223372036854775808", "3", "2"}, {"123456789012345678901234567890", "987654321098765432109876543210", "8"}} {
		for _, layout := range []string{"BA", "AB"} {
			prefix := strings.Replace(loraNumeric(d[0], d[1], d[2]), "layout=BA", "layout="+layout, 1)
			for _, role := range []string{"A参数量", "B参数量", "A/B总参数量", "原始权重矩阵参数量", "A/B与原始权重参数量比较", "W形状", "A形状", "B形状", "AB形状", "BA形状", "秩断言", "合并权重关系"} {
				candidate := "0"
				general := "为"
				switch role {
				case "A/B与原始权重参数量比较":
					candidate = "="
				case "W形状", "A形状", "B形状", "AB形状", "BA形状":
					candidate = "1×1"
				case "秩断言":
					candidate = "rank(" + layout + ")<=0"
					general = "一般为"
				case "合并权重关系":
					candidate = "W'=W+(alpha/r)*" + layout
					general = "一般为"
				}
				answer := prefix + role + general + candidate + "。"
				p, v, ok := loraCapability(answer, fv.TrustedTopicContext{}, true)
				if !ok {
					t.Fatal(answer)
				}
				row := struct {
					ID, Answer, Layout, Role, DI, DO, R, Expected string
					Relation                                      Relation
				}{strings.Join(d[:], "_") + "_" + layout + "_" + role, answer, layout, role, d[0], d[1], d[2], v.expected, v.relation}
				if !p.valid {
					t.Fatal(answer)
				}
				b, _ := json.Marshal(row)
				t.Logf("LORA_MATH %s", b)
			}
		}
	}
}
