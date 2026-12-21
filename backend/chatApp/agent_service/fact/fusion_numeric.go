package fact

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var fusionDecimal = regexp.MustCompile(`^[+-]?[0-9]+\.([0-9]{1,12})$`)

// Precision is a server-confirmed current-question prerequisite, never an LLM
// condition or reason. Supported directives: round_decimal_places=0..8 and
// absolute_tolerance=1e-9. Unknown directives conservatively suppress refutation.
func numericBusinessRelation(r rules.RuleResult, topic fv.TrustedTopicContext) string {
	if r.Check.Input.Rule != (fv.RuleReference{RuleID: "VEC-COS", RuleVersion: "v1"}) || r.Relation != rules.Refutes || r.ReasonCode == "outside_cosine_range" {
		return string(r.Relation)
	}
	raw := ""
	for _, b := range r.Check.Input.Bindings {
		if b.Name == "candidate" && b.Source == rules.AnswerQuote {
			raw = b.Raw
		}
	}
	candidate, ok := new(big.Rat).SetString(raw)
	if !ok {
		return "insufficient"
	}
	expected, ok := new(big.Rat).SetString(r.ExpectedForm)
	if !ok {
		return "insufficient"
	}
	digits := -1
	strict := false
	directives := 0
	prefix := fmt.Sprintf("VEC-COS precision question=%d; dialogue=%d; ", r.Check.Input.InputRef.QuestionIndex, r.Check.Input.InputRef.DialogueID)
	if topic.Prerequisites.Status == fv.Confirmed {
		for _, p := range topic.Prerequisites.Texts {
			if !strings.HasPrefix(p, prefix) {
				continue
			}
			directives++
			tail := strings.TrimPrefix(p, prefix)
			if tail == "absolute_tolerance=1e-9" {
				strict = true
			} else if strings.HasPrefix(tail, "round_decimal_places=") {
				n, e := strconv.Atoi(strings.TrimPrefix(tail, "round_decimal_places="))
				if e != nil || n < 0 || n > 8 {
					return "insufficient"
				}
				digits = n
			} else {
				return "insufficient"
			}
		}
	}
	if directives > 1 {
		return "insufficient"
	}
	if strict {
		return "refutes"
	}
	explicit := digits >= 0
	if !explicit {
		m := fusionDecimal.FindStringSubmatch(raw)
		if m == nil {
			return "refutes"
		}
		digits = len(m[1])
	}
	// Exact rational rounding of the certified display. Reject the tiny display
	// uncertainty band around half-way boundaries rather than decide from floats.
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	scaled := new(big.Rat).Mul(expected, new(big.Rat).SetInt(scale))
	abs := new(big.Rat).Abs(scaled)
	n, rem := new(big.Int), new(big.Int)
	n.QuoRem(abs.Num(), abs.Denom(), rem)
	twice := new(big.Int).Lsh(new(big.Int).Set(rem), 1)
	gap := new(big.Int).Abs(new(big.Int).Sub(twice, abs.Denom()))
	boundaryDistance := new(big.Rat).SetFrac(gap, new(big.Int).Lsh(new(big.Int).Set(abs.Denom()), 1))
	errorBand := new(big.Rat).SetFrac(scale, new(big.Int).Exp(big.NewInt(10), big.NewInt(39), nil))
	if boundaryDistance.Cmp(errorBand) <= 0 {
		return "insufficient"
	}
	if twice.Cmp(abs.Denom()) >= 0 {
		n.Add(n, big.NewInt(1))
	}
	if scaled.Sign() < 0 {
		n.Neg(n)
	}
	rounded := new(big.Rat).SetFrac(n, scale)
	if rounded.Cmp(candidate) == 0 {
		if explicit {
			return "supports"
		}
		return "insufficient"
	}
	return "refutes"
}
