package rules

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Limits are checked before expansion. Text integers deliberately use the
// existing Expression union arm: neither bindings nor results pass via float64.
const (
	MaxLoRADimensionDigits = 128
	MaxLoRAExpressionBytes = 384
	maxLoRANodes           = 96
	maxLoRADepth           = 12
	maxLoRATerms           = 32
	maxLoRAWork            = 8192
)

func loraSpec(numeric bool) RuleSpec {
	s := RuleSpec{Rule: fv.RuleReference{RuleID: "LORA-SYM", RuleVersion: "v1"}, PolicyVersion: RulePolicyV1,
		TopicIDs: []string{"lora"}, SemanticSignature: "lora.single_linear.symbolic", Form: "symbolic",
		InputSchema:   []ParameterSpec{{"statement", Expression, "dimensionless"}, {"candidate", Expression, "dimensionless"}, {"model", Expression, "dimensionless"}},
		Preconditions: []PreconditionSpec{{"source_semantics", "faithful whole original and role bindings"}, {"single_standard_layer", "explicit standard single-layer definition; associated trusted scope when needed"}, {"capability", "bounded parser and decisive mathematical derivation"}},
		Units:         []string{"dimensionless"}, ArithmeticMode: "controlled_symbolic", OutputSchema: OutputSpec{"lora.single_linear.relation", Expression, fv.CoverageFull},
		CostBound: CostBound{3, 1, 32768}, ReviewedProvenance: ReviewedProvenance{"lora-standard-definition", "stage5.4.2B-v1", false}}
	if numeric {
		s.Rule.RuleID, s.SemanticSignature, s.Form, s.ArithmeticMode = "LORA-NUM", "lora.single_linear.numeric", "numeric", "bounded_integer"
	}
	return s
}

func loraRegistrations() []registration {
	entries := []registration{}
	for _, numeric := range []bool{false, true} {
		entries = append(entries, registration{loraSpec(numeric), func(ctx context.Context, d checkData) (checkOutcome, error) {
			if err := ctx.Err(); err != nil {
				return checkOutcome{}, err
			}
			return checkLoRA(numeric, d), nil
		}, func(ctx context.Context, in RuleInput) (verification, error) {
			if err := ctx.Err(); err != nil {
				return verification{}, err
			}
			raw := ""
			for _, b := range in.Bindings {
				if b.Name == "statement" {
					raw = b.Raw
				}
			}
			_, v, ok := loraCapability(raw, in.TrustedContext, numeric)
			if !ok {
				return verification{}, fmt.Errorf("lora: checked capability invariant")
			}
			return v, nil
		}})
	}
	return entries
}

// A finite polynomial ring Z[d_in,d_out,r]. Equal canonical coefficients prove
// identity (including distributivity); unequal polynomials are not identical on
// the infinite positive integer domain. No finite sampling proves an identity.
type loraPower [3]uint8
type loraPoly map[loraPower]*big.Int
type loraParser struct {
	s                string
	pos, nodes, work int
	bad              bool
}

func loraInteger(s string, maxDigits int, positive bool) (*big.Int, bool) {
	if len(s) == 0 || len(s) > maxDigits || len(s) > 1 && s[0] == '0' {
		return nil, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return nil, false
		}
	}
	n, ok := new(big.Int).SetString(s, 10)
	return n, ok && (!positive || n.Sign() > 0)
}

func parseLoRAPoly(s string) (loraPoly, bool) {
	if len(s) == 0 || len(s) > MaxLoRAExpressionBytes {
		return nil, false
	}
	// Only ASCII spaces are insignificant; newlines and other language are not.
	p := &loraParser{s: strings.ReplaceAll(s, " ", "")}
	v := p.sum(0)
	return v, !p.bad && p.pos == len(p.s) && len(v) > 0
}

func (p *loraParser) sum(depth int) loraPoly {
	v := p.product(depth)
	for !p.bad && p.pos < len(p.s) && p.s[p.pos] == '+' {
		p.pos++
		v = p.combine(v, p.product(depth), false)
	}
	return v
}
func (p *loraParser) product(depth int) loraPoly {
	v := p.atom(depth)
	for !p.bad && p.pos < len(p.s) && p.s[p.pos] == '*' {
		p.pos++
		v = p.combine(v, p.atom(depth), true)
	}
	return v
}
func (p *loraParser) atom(depth int) loraPoly {
	p.nodes++
	if depth > maxLoRADepth || p.nodes > maxLoRANodes || p.pos >= len(p.s) {
		p.bad = true
		return nil
	}
	if p.s[p.pos] == '(' {
		p.pos++
		v := p.sum(depth + 1)
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			p.bad = true
			return nil
		}
		p.pos++
		return v
	}
	for i, name := range []string{"d_in", "d_out", "r"} {
		if strings.HasPrefix(p.s[p.pos:], name) {
			p.pos += len(name)
			key := loraPower{}
			key[i] = 1
			return loraPoly{key: big.NewInt(1)}
		}
	}
	start := p.pos
	for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
		p.pos++
	}
	n, ok := loraInteger(p.s[start:p.pos], MaxLoRAExpressionBytes, false)
	if !ok {
		p.bad = true
		return nil
	}
	return loraPoly{loraPower{}: n}
}
func (p *loraParser) combine(a, b loraPoly, mul bool) loraPoly {
	c := loraPoly{}
	put := func(k loraPower, v *big.Int) {
		p.work++
		if p.work > maxLoRAWork || int(k[0])+int(k[1])+int(k[2]) > 8 {
			p.bad = true
			return
		}
		if c[k] == nil {
			c[k] = new(big.Int)
		}
		c[k].Add(c[k], v)
		if len(c) > maxLoRATerms {
			p.bad = true
		}
	}
	for k, v := range a {
		if p.bad {
			break
		}
		if !mul {
			put(k, v)
			continue
		}
		for l, w := range b {
			put(loraPower{k[0] + l[0], k[1] + l[1], k[2] + l[2]}, new(big.Int).Mul(v, w))
			if p.bad {
				break
			}
		}
	}
	if !mul {
		for k, v := range b {
			put(k, v)
		}
	}
	return c
}
func loraCanonical(p loraPoly, square bool) string {
	q := loraPoly{}
	for k, v := range p {
		if square {
			k[0] += k[1]
			k[1] = 0
		}
		if q[k] == nil {
			q[k] = new(big.Int)
		}
		q[k].Add(q[k], v)
	}
	terms := []string{}
	for k, v := range q {
		if v.Sign() != 0 {
			terms = append(terms, fmt.Sprintf("%d,%d,%d:%s", k[0], k[1], k[2], v.String()))
		}
	}
	sort.Strings(terms)
	return strings.Join(terms, ";")
}
func loraEvaluate(p loraPoly, dims [3]*big.Int) *big.Int {
	result := new(big.Int)
	for key, c := range p {
		term := new(big.Int).Set(c)
		for i, power := range key {
			term.Mul(term, new(big.Int).Exp(dims[i], big.NewInt(int64(power)), nil))
		}
		result.Add(result, term)
	}
	return result
}
func loraCounts(d [3]*big.Int, swapped bool) (a, b, total, base *big.Int) {
	a = new(big.Int).Mul(d[2], d[0])
	b = new(big.Int).Mul(d[1], d[2])
	if swapped {
		a, b = b, a
	}
	return a, b, new(big.Int).Add(a, b), new(big.Int).Mul(d[0], d[1])
}

func loraDecision(equal bool, expected string, proof ...string) verification {
	relation, reason := Refutes, "mathematical_counterexample"
	if equal {
		relation, reason = Supports, "mathematical_equivalence"
	}
	return verification{relation, proof, reason, expected, &Value{Kind: Expression, Text: expected}}
}

// Shared by checker and verifier. Eligibility depends on understanding the
// proposition and its quantifiers, never on the candidate being correct.
func loraCapability(raw string, topic fv.TrustedTopicContext, numeric bool) (loraStatement, verification, bool) {
	p := parseLoRA(raw, topic)
	if !p.valid || p.numeric != numeric {
		return p, verification{}, false
	}
	v, ok := verifyLoRAMath(p)
	return p, v, ok
}

func verifyLoRAMath(p loraStatement) (verification, bool) {
	counts := map[string]string{"A参数量": "r*d_in", "B参数量": "d_out*r", "A/B总参数量": "r*(d_in+d_out)", "原始权重矩阵参数量": "d_in*d_out", "单层全部可训练参数量": "r*(d_in+d_out)"}
	if p.swapped {
		counts["A参数量"], counts["B参数量"] = counts["B参数量"], counts["A参数量"]
	}
	if expected, exists := counts[p.role]; exists {
		if p.role == "单层全部可训练参数量" && !p.trainOnlyAB {
			return verification{}, false
		}
		if !p.numeric && !p.general {
			return verification{}, false
		}
		candidate, ok := parseLoRAPoly(p.candidate)
		if !ok {
			return verification{}, false
		}
		want, _ := parseLoRAPoly(expected)
		if p.numeric {
			e, w := loraEvaluate(candidate, p.dims), loraEvaluate(want, p.dims)
			return loraDecision(e.Cmp(w) == 0, w.String(), "exact integer matrix-element count; all operands copied", "scope="+p.role), true
		}
		return loraDecision(loraCanonical(candidate, p.square) == loraCanonical(want, p.square), expected,
			"coefficient identity in Z[d_in,d_out,r]; nonzero difference cannot vanish on every positive integer tuple", fmt.Sprintf("trusted square substitution=%t; scope=%s", p.square, p.role)), true
	}
	if p.role == "A/B与原始权重参数量比较" {
		if !p.numeric {
			return verification{}, false
		}
		if p.candidate != "<" && p.candidate != "=" && p.candidate != ">" {
			return verification{}, false
		}
		_, _, total, base := loraCounts(p.dims, p.swapped)
		want := "="
		if total.Cmp(base) < 0 {
			want = "<"
		}
		if total.Cmp(base) > 0 {
			want = ">"
		}
		return loraDecision(p.candidate == want, want, "N_AB="+total.String()+"; N_base="+base.String()+"; exact comparison"), true
	}
	if strings.HasSuffix(p.role, "形状") {
		return verifyLoRAShape(p)
	}
	product := "BA"
	if p.swapped {
		product = "AB"
	}
	if p.role == "未缩放更新乘积" {
		if !p.general || p.candidate != "BA" && p.candidate != "AB" {
			return verification{}, false
		}
		equal := p.candidate == product || loraScalar(p)
		return loraDecision(equal, product, "matrix roles determine output-to-r times r-to-input; a reversed product is not an identity, even for square matrices (E11 E12 != E12 E11); scalar exception checked"), true
	}
	if p.role == "秩断言" {
		return verifyLoRARank(p, product)
	}
	if p.role == "合并权重关系" || p.role == "更新定义" {
		return verifyLoRAScaling(p, product)
	}
	return verification{}, false
}

func loraScalar(p loraStatement) bool {
	return p.numeric && p.dims[0].Cmp(big.NewInt(1)) == 0 && p.dims[1].Cmp(big.NewInt(1)) == 0 && p.dims[2].Cmp(big.NewInt(1)) == 0
}
func loraDimension(p loraStatement, name string) string {
	if p.numeric {
		for i, n := range []string{"d_in", "d_out", "r"} {
			if n == name {
				return p.dims[i].String()
			}
		}
	}
	if p.square && name == "d_out" {
		return "d_in"
	}
	return name
}
func verifyLoRAShape(p loraStatement) (verification, bool) {
	switch p.role {
	case "W形状", "A形状", "B形状", "AB形状", "BA形状":
	default:
		return verification{}, false
	}
	shape := map[string][2]string{"W形状": {"d_out", "d_in"}, "A形状": {"r", "d_in"}, "B形状": {"d_out", "r"}}
	if p.swapped {
		shape["A形状"], shape["B形状"] = shape["B形状"], shape["A形状"]
	}
	for _, op := range []string{"AB", "BA"} {
		a, b := shape[string(op[0])+"形状"], shape[string(op[1])+"形状"]
		if loraDimension(p, a[1]) == loraDimension(p, b[0]) {
			shape[op+"形状"] = [2]string{a[0], b[1]}
		}
	}
	want, exists := shape[p.role]
	// Different unconstrained symbols are not a proof of inequality: the
	// reversed product can become legal when d_in=d_out. Require a numeric
	// definition or an associated equality premise before classifying its shape.
	if !exists && !p.numeric {
		return verification{}, false
	}
	expected := "不可乘"
	if exists {
		expected = loraDimension(p, want[0]) + "×" + loraDimension(p, want[1])
	}
	if p.candidate != "不可乘" {
		parts := strings.Split(p.candidate, "×")
		if len(parts) != 2 {
			return verification{}, false
		}
		for _, s := range parts {
			if p.numeric {
				if _, ok := loraInteger(s, MaxLoRADimensionDigits, true); !ok {
					return verification{}, false
				}
			} else if s != "d_in" && s != "d_out" && s != "r" {
				return verification{}, false
			}
		}
	}
	// Under square constraints only input/output symbols, not r, are identified.
	candidate := p.candidate
	if p.square && !p.numeric {
		candidate = strings.ReplaceAll(candidate, "d_out", "d_in")
		expected = strings.ReplaceAll(expected, "d_out", "d_in")
	}
	return loraDecision(candidate == expected, expected, "row-column compatibility from actual A/B roles; result shape does not establish update semantics"), true
}

func verifyLoRARank(p loraStatement, product string) (verification, bool) {
	if !p.general {
		return verification{}, false
	}
	stem := "rank(" + product + ")"
	c := strings.ReplaceAll(p.candidate, " ", "")
	c = strings.NewReplacer("≤", "<=", "一定等于", "==", "一定大于", ">").Replace(c)
	if strings.HasPrefix(c, "rank(") && !strings.HasPrefix(c, stem) {
		return verification{}, false
	}
	var bound *big.Int
	if p.numeric {
		bound = new(big.Int).Set(p.dims[0])
		for _, d := range p.dims[1:] {
			if d.Cmp(bound) < 0 {
				bound.Set(d)
			}
		}
	}
	if strings.HasPrefix(c, stem+"<=") {
		rhs := strings.TrimPrefix(c, stem+"<=")
		if rhs == "min(r,d_in,d_out)" {
			return loraDecision(true, rhs, "rank(XY)<=min(inner,rows,columns) for arbitrary real matrices"), true
		}
		for _, name := range []string{"d_in", "d_out", "r"} {
			if rhs == name {
				return loraDecision(true, "min(r,d_in,d_out)", "rank of a product cannot exceed either factor dimension"), true
			}
		}
		n, ok := loraInteger(rhs, MaxLoRAExpressionBytes, false)
		if !ok {
			return verification{}, false
		}
		if p.numeric {
			return loraDecision(n.Cmp(bound) >= 0, bound.String(), "maximum attainable rank=min(r,d_in,d_out); padded identity factors attain it"), true
		}
		return loraDecision(false, "min(r,d_in,d_out)", "a fixed bound fails for square padded identity factors with dimensions and r equal to bound+1"), true
	}
	for _, op := range []string{"==", ">"} {
		if strings.HasPrefix(c, stem+op) {
			rhs := strings.TrimPrefix(c, stem+op)
			n, ok := loraInteger(rhs, MaxLoRAExpressionBytes, false)
			if rhs == "r" {
				n = big.NewInt(1)
				ok = true
			}
			if !ok {
				return verification{}, false
			}
			// A=0 is a strict counterexample to every >nonnegative or
			// ==positive universal assertion. ==0 also fails: rank 1 is attainable.
			return loraDecision(false, "0<=rank("+product+")<=min(r,d_in,d_out)", "zero factor gives rank 0; padded rank-one factors give rank 1; no full-rank premise is assumed; rhs="+n.String()), true
		}
	}
	if strings.HasPrefix(c, "max("+stem+")==") || strings.HasPrefix(c, "possible("+stem+")==") {
		maximum := strings.HasPrefix(c, "max(")
		rhs := strings.SplitN(c, "==", 2)[1]
		if rhs == "min(r,d_in,d_out)" {
			return loraDecision(true, rhs, "padded identity factors attain min(r,d_in,d_out)"), true
		}
		if !p.numeric {
			return verification{}, false
		}
		n, ok := loraInteger(rhs, MaxLoRAExpressionBytes, false)
		if !ok {
			return verification{}, false
		}
		equal := n.Cmp(bound) <= 0
		if maximum {
			equal = n.Cmp(bound) == 0
		}
		return loraDecision(equal, bound.String(), "every integer rank from 0 to min(r,d_in,d_out) is attained by padded diagonal factors"), true
	}
	return verification{}, false
}

// Finite scaling forms: coefficient * role-correct product, no general matrix
// algebra. Coefficients are either rational constants or rational*alpha.
func verifyLoRAScaling(p loraStatement, product string) (verification, bool) {
	if !p.general {
		return verification{}, false
	}
	c := strings.ReplaceAll(p.candidate, " ", "")
	prefix := "W'=W+"
	if p.role == "更新定义" {
		prefix = "DeltaW="
		if p.delta == "" {
			return verification{}, false
		}
	}
	if !strings.HasPrefix(c, prefix) {
		return verification{}, false
	}
	c = strings.TrimPrefix(c, prefix)
	if c == "DeltaW" {
		if p.role != "合并权重关系" || p.delta == "" {
			return verification{}, false
		}
		if p.delta == "scaled" {
			return loraDecision(true, "W'=W+(alpha/r)*"+product, "DeltaW explicitly includes the standard scale"), true
		}
		// An unscaled DeltaW can coincide with the scaled one when alpha/r=1.
		// Use the same exact coefficient check as an explicit bare product.
		c = product
	}
	op := ""
	factor := ""
	for _, name := range []string{"AB", "BA"} {
		if c == name {
			op, factor = name, "1"
		}
		if strings.HasSuffix(c, "*"+name) {
			op, factor = name, strings.TrimSuffix(c, "*"+name)
		}
		if strings.HasPrefix(c, name+"*") {
			op, factor = name, strings.TrimPrefix(c, name+"*")
		}
		if c == "alpha*"+name+"/r" {
			op, factor = name, "alpha/r"
		}
	}
	if op == "" {
		return verification{}, false
	}
	if strings.HasPrefix(factor, "(") || strings.HasSuffix(factor, ")") {
		if !strings.HasPrefix(factor, "(") || !strings.HasSuffix(factor, ")") {
			return verification{}, false
		}
		factor = factor[1 : len(factor)-1]
	}
	wantFactor := "alpha/r"
	if p.role == "更新定义" && p.delta == "unscaled" {
		wantFactor = "1"
	}
	// With no concrete dimensions alpha and r are independent symbols. The
	// recognized list makes nonidentity counterexamples immediate (e.g. r=4).
	if !p.numeric {
		if factor != "1" && factor != "alpha" && factor != "alpha/r" && factor != "1/r" {
			return verification{}, false
		}
		return loraDecision(op == product && factor == wantFactor, prefix+"("+wantFactor+")*"+product, "standard scaling alpha/r; alpha,r arbitrary; independent matrix roles"), true
	}
	coefficient := func(s string) (*big.Rat, bool, bool) {
		q := new(big.Rat).SetInt64(1)
		hasAlpha := false
		switch s {
		case "alpha/r":
			hasAlpha = true
			q.SetFrac(big.NewInt(1), p.dims[2])
		case "alpha":
			hasAlpha = true
		case "1/r":
			q.SetFrac(big.NewInt(1), p.dims[2])
		default:
			parts := strings.Split(s, "/")
			if len(parts) > 2 {
				return nil, false, false
			}
			n, ok := loraInteger(parts[0], MaxLoRADimensionDigits, false)
			if !ok {
				return nil, false, false
			}
			q.SetInt(n)
			if len(parts) == 2 {
				d, ok := loraInteger(parts[1], MaxLoRADimensionDigits, true)
				if !ok {
					return nil, false, false
				}
				q.SetFrac(n, d)
			}
		}
		if hasAlpha && p.alpha != nil {
			q.Mul(q, new(big.Rat).SetInt(p.alpha))
			hasAlpha = false
		}
		return q, hasAlpha, true
	}
	a, aa, ok := coefficient(factor)
	if !ok {
		return verification{}, false
	}
	b, ba, _ := coefficient(wantFactor)
	equal := a.Cmp(b) == 0 && aa == ba || a.Sign() == 0 && b.Sign() == 0
	// With zero scaling either ordering contributes the zero matrix only when
	// both products are actually shape-compatible. Otherwise conservatively none.
	if op != product && !loraScalar(p) {
		if a.Sign() == 0 && b.Sign() == 0 {
			return verification{}, false
		}
		equal = false
	}
	return loraDecision(equal, prefix+"("+wantFactor+")*"+product, "exact rational scaling including concrete r/alpha coincidences; no floating point"), true
}
