package rules

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

const (
	MaxCosineDimension         = 64
	MaxCosineTokenBytes        = 48
	MaxCosineSignificantDigits = 32
	MaxCosineExponent          = 300
	MaxCosineRatBits           = 16384
	CosineAbsoluteTolerance    = "1e-9"
	cosineDisplayPrecision     = 256
	cosineDisplayPlaces        = 40
)

func vectorSpec() RuleSpec {
	return RuleSpec{Rule: fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}, PolicyVersion: RulePolicyV1,
		TopicIDs: []string{"cosine"}, SemanticSignature: "vector.cosine.numeric_abs1e9", Form: "numeric",
		InputSchema:   []ParameterSpec{{"statement", Expression, "dimensionless"}, {"a", Expression, "dimensionless"}, {"b", Expression, "dimensionless"}, {"candidate", Expression, "dimensionless"}},
		Preconditions: []PreconditionSpec{{"source_semantics", "faithful whole original, explicit cosine metric and exact vector roles"}, {"domain", "equal nonempty dimensions; finite decimals; both vectors nonzero"}, {"capability", "bounded exact tolerance decision and certified reference display"}},
		Units:         []string{"dimensionless"}, ArithmeticMode: "bounded_finite", OutputSchema: OutputSpec{"vector.cosine.similarity", Expression, fv.CoverageFull},
		CostBound: CostBound{4, MaxCosineDimension, 4096}, ReviewedProvenance: ReviewedProvenance{"cosine-definition-abs1e9", "stage5.4.2C-v1", false}}
}

func vectorRegistrations() []registration {
	return []registration{{vectorSpec(), func(ctx context.Context, d checkData) (checkOutcome, error) {
		if err := ctx.Err(); err != nil {
			return checkOutcome{}, err
		}
		return checkVector(d), nil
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
		_, v, ok := vectorCapability(raw, in.TrustedContext, in.InputRef)
		if !ok {
			return verification{}, fmt.Errorf("vector: checked capability invariant")
		}
		return v, nil
	}}}
}

var vectorDecimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]{1,3})?$`)

// Trim only token boundaries. Never delete internal spaces: [1 2] is not [12].
// Check lexical/exponent bounds before constructing powers or parsing integers.
func vectorNumber(raw string) (*big.Rat, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > MaxCosineTokenBytes || !vectorDecimal.MatchString(s) {
		return nil, false
	}
	exponent := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		n, err := strconv.Atoi(s[i+1:])
		if err != nil || n < -MaxCosineExponent || n > MaxCosineExponent {
			return nil, false
		}
		exponent = n
		s = s[:i]
	}
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	frac := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		frac = len(s) - i - 1
		s = s[:i] + s[i+1:]
	}
	significant := strings.TrimLeft(s, "0")
	if len(significant) > MaxCosineSignificantDigits {
		return nil, false
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return nil, false
	}
	if negative {
		n.Neg(n)
	}
	scale := exponent - frac
	power := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(absVectorInt(scale))), nil)
	if scale >= 0 {
		return new(big.Rat).SetInt(n.Mul(n, power)), true
	}
	return new(big.Rat).SetFrac(n, power), true
}
func absVectorInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func vectorRatBound(q *big.Rat) bool {
	return q.Num().BitLen() <= MaxCosineRatBits && q.Denom().BitLen() <= MaxCosineRatBits
}

func vectorRationalProof(name string, q *big.Rat) string {
	s := q.RatString()
	if len(s) <= 512 {
		return name + "=" + s
	}
	return fmt.Sprintf("%s exact rational: sign=%d; numerator_bits=%d; denominator_bits=%d; rational_sha256=%x", name, q.Sign(), q.Num().BitLen(), q.Denom().BitLen(), sha256.Sum256([]byte(s)))
}

func parseCosineVector(raw string) ([]*big.Rat, bool) {
	if len(raw) < 3 || len(raw) > MaxTextBytes || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return nil, false
	}
	parts := strings.Split(raw[1:len(raw)-1], ",")
	if len(parts) < 1 || len(parts) > MaxCosineDimension {
		return nil, false
	}
	out := make([]*big.Rat, 0, len(parts))
	for _, s := range parts {
		n, ok := vectorNumber(s)
		if !ok {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// All receivers are owned temporaries. Rational dot products preserve exact
// cancellation across extreme scales; neither squares nor norms use float64.
func cosineProducts(a, b []*big.Rat) (d, q *big.Rat, ok bool) {
	if len(a) == 0 || len(a) != len(b) || len(a) > MaxCosineDimension {
		return nil, nil, false
	}
	d, na, nb := new(big.Rat), new(big.Rat), new(big.Rat)
	for i := range a {
		if a[i] == nil || b[i] == nil || !vectorRatBound(a[i]) || !vectorRatBound(b[i]) {
			return nil, nil, false
		}
		d.Add(d, new(big.Rat).Mul(a[i], b[i]))
		na.Add(na, new(big.Rat).Mul(a[i], a[i]))
		nb.Add(nb, new(big.Rat).Mul(b[i], b[i]))
		if !vectorRatBound(d) || !vectorRatBound(na) || !vectorRatBound(nb) {
			return nil, nil, false
		}
	}
	if na.Sign() == 0 || nb.Sign() == 0 {
		return nil, nil, false
	}
	q = new(big.Rat).Mul(na, nb)
	return d, q, vectorRatBound(q)
}

// Return sign(D/sqrt(Q)-t), Q>0. Equal signs can be squared; for two
// negatives the ordering reverses. Inclusive tolerance ties remain exact.
func compareCosine(d, q, t *big.Rat) (int, bool) {
	if q.Sign() <= 0 {
		return 0, false
	}
	sd, st := d.Sign(), t.Sign()
	if sd != st {
		if sd < st {
			return -1, true
		}
		return 1, true
	}
	if sd == 0 {
		return 0, true
	}
	left := new(big.Rat).Mul(d, d)
	right := new(big.Rat).Mul(t, t)
	right.Mul(right, q)
	if !vectorRatBound(left) || !vectorRatBound(right) {
		return 0, false
	}
	return sd * left.Cmp(right), true
}

// Display precision never decides Supports/Refutes. The generated decimal is
// certified against the exact algebraic value with an absolute 1e-39 bracket;
// no clipping to [-1,1], unbounded precision escalation, or assumed float error.
func cosineReference(d, q *big.Rat) (string, bool) {
	root := new(big.Float).SetPrec(cosineDisplayPrecision).SetMode(big.ToNearestEven).SetRat(q)
	root.Sqrt(root)
	value := new(big.Float).SetPrec(cosineDisplayPrecision).SetMode(big.ToNearestEven).SetRat(d)
	value.Quo(value, root)
	s := value.Text('f', cosineDisplayPlaces)
	ref, ok := new(big.Rat).SetString(s)
	if !ok {
		return "", false
	}
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(39), nil)
	err := new(big.Rat).SetFrac(big.NewInt(1), den)
	lo, lok := compareCosine(d, q, new(big.Rat).Sub(ref, err))
	hi, hok := compareCosine(d, q, new(big.Rat).Add(ref, err))
	return s, lok && hok && lo >= 0 && hi <= 0
}

// One semantic parser and one exact mathematical path for both eligibility and
// verification. Wrong finite candidates remain eligible, including out of range.
func vectorCapability(raw string, topic fv.TrustedTopicContext, ref fv.InputRef) (vectorStatement, verification, bool) {
	p := parseVectorStatement(raw, topic, ref)
	if !p.valid {
		return p, verification{}, false
	}
	a, aok := parseCosineVector(p.a)
	b, bok := parseCosineVector(p.b)
	c, cok := vectorNumber(p.candidate)
	if !aok || !bok || !cok {
		return p, verification{}, false
	}
	d, q, ok := cosineProducts(a, b)
	if !ok {
		return p, verification{}, false
	}
	reference, ok := cosineReference(d, q)
	if !ok {
		return p, verification{}, false
	}
	tol := big.NewRat(1, 1000000000)
	lo, lok := compareCosine(d, q, new(big.Rat).Sub(c, tol))
	hi, hok := compareCosine(d, q, new(big.Rat).Add(c, tol))
	if !lok || !hok {
		return p, verification{}, false
	}
	inRange := c.Cmp(big.NewRat(-1, 1)) >= 0 && c.Cmp(big.NewRat(1, 1)) <= 0
	relation, reason := Refutes, "outside_cosine_tolerance"
	if inRange && lo >= 0 && hi <= 0 {
		relation, reason = Supports, "within_cosine_tolerance"
	}
	if !inRange {
		reason = "outside_cosine_range"
	}
	v := verification{relation: relation, reason: reason, expected: reference, value: &Value{Kind: Expression, Text: reference}, derivation: []string{
		"cosine=D/sqrt(Q); " + vectorRationalProof("D", d), vectorRationalProof("Q", q),
		"candidate=" + c.RatString() + "; policy absolute_tolerance=1e-9 inclusive; candidate must lie in [-1,1]",
		fmt.Sprintf("exact sign comparisons s-(c-tol)=%d; s-(c+tol)=%d", lo, hi),
		"reference is cosine similarity, 40 decimal places from 256-bit arithmetic; exact certified absolute display error <=1e-39; display does not decide relation",
	}}
	// Exact fractions can be longer than generic Derivation text capacity even
	// while the arithmetic is bounded. Never claim Full with an invalid payload.
	for _, line := range v.derivation {
		if !text(line, true) {
			return p, verification{}, false
		}
	}
	return p, v, true
}
