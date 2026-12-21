package rules

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

// Mathematical basis: the standard definition in the supplied Stage5.1 §7.2
// and Stage5.4.2A §§8,11,12; not an invented human approval or RAG approval.
func attentionSpec(numeric bool) RuleSpec {
	s := RuleSpec{Rule: fv.RuleReference{RuleID: "ATT-SDP", RuleVersion: "v1"}, PolicyVersion: RulePolicyV1, TopicIDs: []string{"attention"}, SemanticSignature: "attention.standard_sdp.symbolic", Form: "symbolic",
		InputSchema:   []ParameterSpec{{"statement", Expression, "dimensionless"}, {"candidate", Expression, "dimensionless"}, {"scope", Expression, "dimensionless"}},
		Preconditions: []PreconditionSpec{{"source_semantics", "one full original statement; faithful ClaimText and exact parameter roles"}, {"standard_variant", "explicit standard scaled dot-product attention or exact associated question premise"}, {"dimensions", "positive compatible Q/K/V dimensions or bounded positive numeric d_k"}, {"normalization", "scaling-law domain or explicit none/valid mask with visible keys"}},
		Units:         []string{"dimensionless"}, ArithmeticMode: "controlled_symbolic", OutputSchema: OutputSpec{"attention.standard_sdp.relation", Expression, fv.CoverageFull}, CostBound: CostBound{3, 1, 4096}, ReviewedProvenance: ReviewedProvenance{"attention-definition", "stage5.4.2A-v1", false}}
	if numeric {
		s.Rule.RuleID, s.SemanticSignature, s.Form = "ATT-SDP-NUM", "attention.standard_sdp.numeric_scale", "numeric"
		s.InputSchema = append(s.InputSchema, ParameterSpec{"dk", Integer, "dimensionless"})
		s.ArithmeticMode, s.OutputSchema.ValueKind, s.CostBound.MaxBindings = "bounded_finite", Number, 4
	}
	return s
}

func attentionRegistrations() []registration {
	out := []registration{}
	for _, numeric := range []bool{false, true} {
		out = append(out, registration{spec: attentionSpec(numeric), check: func(ctx context.Context, d checkData) (checkOutcome, error) {
			if err := ctx.Err(); err != nil {
				return checkOutcome{}, err
			}
			return checkAttention(numeric, d), nil
		}, verify: func(ctx context.Context, in RuleInput) (verification, error) {
			if err := ctx.Err(); err != nil {
				return verification{}, err
			}
			raw := ""
			for _, b := range in.Bindings {
				if b.Name == "statement" {
					raw = b.Raw
				}
			}
			p := parseAttention(raw, in.TrustedContext)
			if !p.parsed || p.numeric != numeric {
				return verification{}, fmt.Errorf("attention verify: checked grammar invariant")
			}
			if numeric {
				return verifyAttentionNumber(p), nil
			}
			return verifyAttentionSymbol(p), nil
		}})
	}
	return out
}

func insufficientAttention(reason string) verification {
	return verification{relation: Insufficient, reason: "unsupported_math_relation", derivation: []string{reason}}
}
func decisiveAttention(equal bool, expected string, value Value, derivation ...string) verification {
	relation, reason := Refutes, "mathematical_counterexample"
	if equal {
		relation, reason = Supports, "mathematical_equivalence"
	}
	return verification{relation, derivation, reason, expected, &value}
}

// Recognize only finite documented aliases. The integers are exponents of dk
// multiplied by two, not arbitrary expression evaluation.
func scaleExponent(s string) (int, bool) {
	switch s {
	case "sqrt(d_k)", "d_k^(1/2)", "√d_k":
		return 1, true
	case "d_k":
		return 2, true
	case "d_k^2":
		return 4, true
	case "1/sqrt(d_k)", "d_k^(-1/2)":
		return -1, true
	case "1/d_k":
		return -2, true
	case "1/d_k^2":
		return -4, true
	case "1":
		return 0, true
	}
	return 0, false
}

type attentionFormula uint8

const (
	formulaUnknown attentionFormula = iota
	formulaStandard
	formulaInnerScale
	formulaOuterScale
	formulaOutputSoftmax
	formulaUntransposedK
	formulaTransposedV
	attentionExpectedFormula = "softmax(QK^T/sqrt(d_k),axis=key)V"
)

// One finite classification for capability and execution. It recognizes the
// implemented branch, not whether the candidate is mathematically correct.
func classifyAttentionFormula(p attentionStatement) attentionFormula {
	switch p.candidate {
	case "softmax(QK^T/sqrt(d_k))V", "softmax(QK^T/sqrt(d_k))*V", "softmax(QK^T/d_k^(1/2))V", "softmax(QK^T/√d_k)V", attentionExpectedFormula:
		return formulaStandard
	case "softmax(QK^T/d_k)V", "softmax(QK^T/d_k^2)V":
		return formulaInnerScale
	case "softmax(QK^T)V/sqrt(d_k)":
		return formulaOuterScale
	case "softmax(QK^T/sqrt(d_k)V)":
		return formulaOutputSoftmax
	case "softmax(QK/sqrt(d_k))V":
		if p.layout.q[1] == "dk" || p.layout.q[1] != p.layout.k[0] {
			return formulaUntransposedK
		}
	case "softmax(QK^T/sqrt(d_k))V^T":
		if p.layout.k[0] == "nk" || p.layout.k[0] != p.layout.v[1] {
			return formulaTransposedV
		}
	}
	return formulaUnknown
}

func parseAttentionShape(p attentionStatement) (string, string, bool) {
	parts := strings.Split(p.candidate, "×")
	if len(parts) != 2 {
		return "", "", false
	}
	resolve := func(x string) string {
		switch x {
		case "nq":
			return p.layout.q[0]
		case "nk":
			return p.layout.k[0]
		case "dk":
			return p.layout.q[1]
		case "dv":
			return p.layout.v[1]
		}
		n, err := strconv.ParseInt(x, 10, 64)
		if err == nil && n > 0 && n <= MaxAttentionDimension {
			return strconv.FormatInt(n, 10)
		}
		return ""
	}
	a, b := resolve(parts[0]), resolve(parts[1])
	return a, b, a != "" && b != ""
}

func classifyAttentionAxis(p attentionStatement) string {
	switch p.candidate {
	case "key", "逐行":
		return "key"
	case "query", "逐列":
		if p.layout.q[0] != "1" || p.layout.k[0] != "1" {
			return "query"
		}
	}
	return ""
}

// Capability performs finite syntax/role/branch checks only. No standard
// answer comparison, mathematical proof, verifier call or model verdict here.
func attentionCapability(p attentionStatement) (bool, string) {
	if p.numeric {
		if p.role != "denominator" && p.role != "scale" {
			return false, "unsupported numeric parameter role"
		}
		if p.mode != "exact" && (p.mode != "rounded" || p.digits < 0 || p.digits > 8) {
			return false, "numeric approximation lacks supported precision"
		}
		_, ok := candidateRational(p)
		return ok, "unsupported finite numeric representation"
	}
	if p.mode != "exact" {
		return false, "symbolic approximation or rounding is not implemented"
	}
	switch p.role {
	case "denominator", "scale":
		_, ok := scaleExponent(p.candidate)
		return ok, "unsupported symbolic scaling expression"
	case "formula":
		return classifyAttentionFormula(p) != formulaUnknown, "formula or concrete transpose layout lacks an implemented proof branch"
	case "scores_shape", "output_shape":
		_, _, ok := parseAttentionShape(p)
		return ok, "unsupported shape expression or symbol"
	case "softmax_axis":
		return classifyAttentionAxis(p) != "", "unsupported or degenerate normalization direction"
	}
	return false, "unsupported Attention proposition role"
}

func verifyAttentionSymbol(p attentionStatement) verification {
	if p.mode != "exact" {
		return insufficientAttention("symbolic approximation/rounding is outside this finite rule")
	}
	expr := func(s string) Value { return Value{Kind: Expression, Text: s} }
	switch p.role {
	case "denominator", "scale":
		e, ok := scaleExponent(p.candidate)
		if !ok {
			return insufficientAttention("unrecognized expression; no general equivalence claim")
		}
		want, expected := 1, "sqrt(d_k)"
		if p.role == "scale" {
			want, expected = -1, "1/sqrt(d_k)"
		}
		equal := e == want
		proof := "standard scores=QK^T/sqrt(d_k); d_k is positive Q/K feature dimension"
		if equal {
			return decisiveAttention(true, expected, expr(expected), proof, "finite alias denotes the same exponent and the same parameter role")
		}
		// Positive d_k=4 witnesses nonidentity for every supported wrong exponent.
		return decisiveAttention(false, expected, expr(expected), proof, fmt.Sprintf("general-law counterexample d_k=4: candidate=%g, expected=%g", math.Pow(4, float64(e)/2), math.Pow(4, float64(want)/2)), "one valid counterexample disproves universal equivalence; some instances such as d_k=1 still coincide")
	case "scores_shape", "output_shape":
		a, b, ok := parseAttentionShape(p)
		if !ok {
			return insufficientAttention("unsupported shape symbols")
		}
		expectedA, expectedB := p.layout.q[0], p.layout.k[0]
		if p.role == "output_shape" {
			expectedB = p.layout.v[1]
		}
		expected := expectedA + "×" + expectedB
		equal := a == expectedA && b == expectedB
		proof := []string{"Q(nq×dk) K^T(dk×nk) gives scores/weights(nq×nk); weights times V(nk×dv) gives output(nq×dv)", "under the declared layout: expected=" + expected + ", candidate=" + a + "×" + b}
		if !equal && p.layout.q[0] == "nq" {
			// Distinct symbolic variables are not inequalities: exhibit a valid
			// concrete assignment, including numeric constants in candidate shapes.
			values := map[string]int64{"nq": 2, "nk": 3, "dk": 4, "dv": 5}
			eval := func(x string) int64 {
				if n, ok := values[x]; ok {
					return n
				}
				n, _ := strconv.ParseInt(x, 10, 64)
				return n
			}
			if eval(a) == eval(expectedA) && eval(b) == eval(expectedB) {
				values = map[string]int64{"nq": 7, "nk": 11, "dk": 13, "dv": 17}
			}
			if eval(a) == eval(expectedA) && eval(b) == eval(expectedB) {
				return insufficientAttention("no bounded shape counterexample established")
			}
			proof = append(proof, fmt.Sprintf("general shape counterexample nq=%d,nk=%d,dk=%d,dv=%d: candidate %d×%d vs expected %d×%d", values["nq"], values["nk"], values["dk"], values["dv"], eval(a), eval(b), eval(expectedA), eval(expectedB)))
		}
		return decisiveAttention(equal, expected, expr(expected), proof...)
	case "softmax_axis":
		switch classifyAttentionAxis(p) {
		case "key":
			return decisiveAttention(true, "key", expr("key"), "scores rows are queries and columns are keys; each query's visible keys sum to 1")
		case "query":
			proof := "general witness nq=3,nk=2,dk=1, Q=K=0: key weights=1/2; query weights=1/3"
			if p.layout.q[0] != "nq" {
				proof = "concrete unequal nq/nk: Q=K=0 yields key weights 1/nk vs query weights 1/nq"
				if p.layout.q[0] == p.layout.k[0] {
					proof = "concrete equal nq=nk>1: set first query/key feature to 0, all other first features to 1, remaining features to 0; first row and first column normalizers differ from those of later rows/columns, so cross entries differ"
				}
			}
			return decisiveAttention(false, "key", expr("key"), "key-axis normalization is per query; query-axis normalization instead constrains each key's column", proof)
		default:
			return insufficientAttention("unsupported direction or degenerate concrete layout")
		}
	case "formula":
		return verifyAttentionFormula(p)
	}
	return insufficientAttention("unsupported Attention proposition")
}

func verifyAttentionFormula(p attentionStatement) verification {
	const expected = attentionExpectedFormula
	value := Value{Kind: Expression, Text: expected}
	proof := "declared Q(nq×dk), K(nk×dk), V(nk×dv): scores=QK^T/sqrt(d_k), key-normalized weights, output=weights V"
	switch classifyAttentionFormula(p) {
	case formulaStandard:
		return decisiveAttention(true, expected, value, proof, "finite standard formula alias; omitted axis uses the declared row-layout key normalization")
	case formulaInnerScale:
		if p.layout.q[1] == "1" {
			return decisiveAttention(true, expected, value, proof, "this concrete layout has d_k=1: candidate and standard denominator both equal 1; no universal formula equivalence inferred")
		}
		if p.layout.k[0] == "1" {
			return decisiveAttention(true, expected, value, proof, "this concrete layout has one key: key softmax is always [1], so finite score scaling does not affect weights; no general equivalence inferred")
		}
		return decisiveAttention(false, expected, value, proof, "for general layout take d_k=4, Q=[2,0,0,0], K rows [1,0,0,0],[-1,0,0,0], V=[1,0]^T; scaled logits differ and two-key softmax is strictly monotone in their difference", "for a concrete d_k>1 the same construction extends to that feature width; unequal scaling is not a softmax-invariant additive constant")
	case formulaOuterScale:
		if p.layout.q[1] == "1" {
			return decisiveAttention(true, expected, value, proof, "concrete d_k=1; moving a factor of 1 changes nothing")
		}
		return decisiveAttention(false, expected, value, proof, "take Q=K=0 and every entry of V=1: correct output entries=1, candidate output entries=1/sqrt(d_k)", "choose d_k=4 for a general counterexample; for a concrete d_k>1 these values differ")
	case formulaOutputSoftmax:
		return decisiveAttention(false, expected, value, proof, "take V=0: the standard output is 0; softmax applied after multiplication produces positive normalized entries 1/dv")
	case formulaUntransposedK:
		if p.layout.q[1] == "dk" {
			return decisiveAttention(false, expected, value, proof, "valid general counterexample nq=2,nk=3,dk=4,dv=5: Q(2×4) cannot multiply untransposed K(3×4)")
		}
		return decisiveAttention(false, expected, value, proof, "under the explicit concrete row layout, Q columns do not match untransposed K rows")
	case formulaTransposedV:
		return decisiveAttention(false, expected, value, proof, "V^T has dv×nk, incompatible with nq×nk weights when nk differs from dv; generic witness nk=3,dv=5")
	}
	return insufficientAttention("formula outside finite supported operator/scale/transpose grammar")
}

func candidateRational(p attentionStatement) (*big.Rat, bool) {
	if p.candidate == "d_k" {
		return new(big.Rat).SetInt64(p.dk), true
	}
	if len(p.candidate) > 64 || !decimalPattern.MatchString(p.candidate) {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(p.candidate)
	return r, ok
}

// Exact positive rational rounding of sqrt(A/B), half away from zero.
// There is no floating tolerance or ambiguous near-half branch.
func roundedRoot(a, b *big.Int, digits int) *big.Rat {
	ten := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	scaled := new(big.Int).Mul(a, new(big.Int).Mul(ten, ten))
	floor := new(big.Int).Sqrt(new(big.Int).Quo(scaled, b))
	threshold := new(big.Int).Add(new(big.Int).Mul(big.NewInt(2), floor), big.NewInt(1))
	threshold.Mul(threshold, threshold).Mul(threshold, b)
	if new(big.Int).Mul(big.NewInt(4), scaled).Cmp(threshold) >= 0 {
		floor.Add(floor, big.NewInt(1))
	}
	return new(big.Rat).SetFrac(floor, ten)
}

func verifyAttentionNumber(p attentionStatement) verification {
	if p.mode == "approximate" {
		return insufficientAttention("approximation has no declared precision; no tolerance is inferred")
	}
	candidate, ok := candidateRational(p)
	if !ok {
		return insufficientAttention("unsupported finite numeric representation")
	}
	expected := math.Sqrt(float64(p.dk))
	a, b := big.NewInt(p.dk), big.NewInt(1)
	expectedForm := "sqrt(d_k)"
	if p.role == "scale" {
		expected = 1 / expected
		a, b = b, a
		expectedForm = "1/sqrt(d_k)"
	}
	if p.role != "denominator" && p.role != "scale" {
		return insufficientAttention("numeric rule is limited to denominator or multiplicative scale")
	}
	var equal bool
	proof := []string{fmt.Sprintf("d_k=%d is this statement's positive Q/K feature dimension", p.dk), fmt.Sprintf("%s = %.17g (float64 display only)", expectedForm, expected)}
	if p.mode == "rounded" {
		rounded := roundedRoot(a, b, p.digits)
		equal = candidate.Cmp(rounded) == 0
		proof = append(proof, fmt.Sprintf("exact integer/rational square-root rounding to %d decimals, half away from zero: %s; candidate=%s", p.digits, rounded.RatString(), candidate.RatString()))
	} else {
		square := new(big.Rat).Mul(candidate, candidate)
		equal = candidate.Sign() >= 0 && square.Cmp(new(big.Rat).SetFrac(a, b)) == 0
		proof = append(proof, fmt.Sprintf("exact positive-root equality: candidate=%s; candidate^2=%s; expected^2=%s/%s; no floating tolerance", candidate.RatString(), square.RatString(), a.String(), b.String()))
	}
	proof = append(proof, "conclusion is limited to this numeric instance and declared parameter role")
	return decisiveAttention(equal, expectedForm, Value{Kind: Number, Number: expected}, proof...)
}
