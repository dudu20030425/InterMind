package rules

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func TestRuleSpecBounds(t *testing.T) {
	if err := syntheticSpec().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"empty_id", "bad_version", "signature", "topics_nil", "topics_duplicate", "topics_large", "parameter_duplicate", "parameter_nil", "precondition_duplicate", "precondition_missing", "review_missing", "review_url", "unit_unknown", "unsupported_mode", "unbounded_steps", "unbounded_vector", "binding_cost", "long_text", "invalid_utf8", "output_none", "policy"} {
		t.Run(name, func(t *testing.T) {
			s := syntheticSpec()
			switch name {
			case "empty_id":
				s.Rule.RuleID = ""
			case "bad_version":
				s.Rule.RuleVersion = "https://bad.example"
			case "signature":
				s.SemanticSignature = ""
			case "topics_nil":
				s.TopicIDs = nil
			case "topics_duplicate":
				s.TopicIDs = append(s.TopicIDs, s.TopicIDs[0])
			case "topics_large":
				for i := 0; i < 8; i++ {
					s.TopicIDs = append(s.TopicIDs, fmt.Sprintf("topic%d", i))
				}
			case "parameter_duplicate":
				s.InputSchema = append(s.InputSchema, s.InputSchema[0])
			case "parameter_nil":
				s.InputSchema = nil
			case "precondition_duplicate":
				s.Preconditions = append(s.Preconditions, s.Preconditions[0])
			case "precondition_missing":
				s.Preconditions = []PreconditionSpec{}
			case "review_missing":
				s.ReviewedProvenance.SourceRef = ""
			case "review_url":
				s.ReviewedProvenance.SourceRef = "https://review.invalid"
			case "unit_unknown":
				s.InputSchema[0].Unit = "unknown"
			case "unsupported_mode":
				s.ArithmeticMode = "eval"
			case "unbounded_steps":
				s.CostBound.MaxSteps = 0
			case "unbounded_vector":
				s.CostBound.MaxVectorElements = MaxVectorElements + 1
			case "binding_cost":
				s.CostBound.MaxBindings = 1
			case "long_text":
				s.Preconditions[0].Description = strings.Repeat("a", MaxTextBytes+1)
			case "invalid_utf8":
				s.Preconditions[0].Description = string([]byte{0xff})
			case "output_none":
				s.OutputSchema.MaxCoverage = fv.CoverageNone
			case "policy":
				s.PolicyVersion = "unreviewed"
			}
			if err := s.Validate(); err == nil {
				t.Fatal("invalid specification accepted", name)
			}
		})
	}
}

func TestRuleValueTaggedBounds(t *testing.T) {
	for _, v := range []Value{{Kind: Integer, Integer: math.MaxInt64}, {Kind: Expression, Text: "literal only"}, {Kind: Number, Number: 1.25}, {Kind: Vector, Vector: []float64{0, 1}}, {Kind: Condition, Condition: false}} {
		if err := v.Validate(); err != nil {
			t.Fatal("valid tagged value", v, err)
		}
	}
	for i, v := range []Value{{Kind: "code"}, {Kind: Integer, Text: "mixed"}, {Kind: Expression}, {Kind: Number, Number: math.NaN()}, {Kind: Number, Number: math.Inf(1)}, {Kind: Vector, Vector: []float64{}}, {Kind: Vector, Vector: make([]float64, MaxVectorElements+1)}, {Kind: Vector, Vector: []float64{math.Inf(-1)}}, {Kind: Expression, Text: strings.Repeat("a", MaxTextBytes+1)}, {Kind: Expression, Text: string([]byte{0xff})}} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if err := v.Validate(); err == nil {
				t.Fatal("invalid value accepted", v)
			}
		})
	}
}

func TestRuleCoverageProtocol(t *testing.T) {
	for _, c := range []CoverageDescription{emptyCoverage(), {fv.CoveragePartial, []string{"checked"}, []string{"unchecked"}, []string{}}, {fv.CoverageFull, []string{"whole statement"}, []string{}, []string{}}} {
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []CoverageDescription{
		{fv.CoverageNone, []string{"claimed proof"}, []string{}, []string{}},
		{fv.CoveragePartial, []string{"same statement"}, []string{"same statement"}, []string{}},
		{fv.CoveragePartial, []string{"checked"}, []string{}, []string{}},
		{fv.CoverageFull, []string{"checked"}, []string{"unchecked"}, []string{}},
		{fv.CoverageFull, []string{"checked"}, []string{}, []string{"missing prerequisite"}},
		{fv.CoverageFull, []string{}, []string{}, []string{}},
		{fv.CoverageNone, nil, []string{}, []string{}},
		{fv.RuleCoverage("unsupported"), []string{}, []string{}, []string{}},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if c.Validate() == nil {
				t.Fatal("invalid coverage accepted", c)
			}
		})
	}
}

func checkedFixture(t *testing.T, mode string) (string, fv.VerificationRouteRequest, *Registry, ApplicabilityResult) {
	t.Helper()
	answer, req, b, err := SourceFixtureForTest()
	if err != nil {
		t.Fatal(err)
	}
	registryMode := mode
	if mode == "not_applicable" {
		registryMode = "full"
		answer = "SYNTH candidate=wrong; enabled=false"
		req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(answer)
		if err = RebindForTest(answer, &req); err != nil {
			t.Fatal(err)
		}
		b, err = BindingsForTest(answer, req, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := SyntheticRegistryForTest(registryMode)
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.CheckApplicability(context.Background(), answer, req, b)
	if err != nil {
		t.Fatal(err)
	}
	return answer, req, r, c
}

func resultFixture(c ApplicabilityResult, status ExecutionStatus, relation Relation) RuleResult {
	r := RuleResult{Method: fv.MethodRule, ExecutionStatus: status, Check: c.Clone(), Relation: relation, Derivation: []string{}, ReasonCode: "synthetic_result", ErrorCode: "none"}
	if status == Failed {
		r.ErrorCode = "execution_failed"
	}
	if status == Canceled {
		r.ErrorCode = "canceled"
	}
	if status == Deadline {
		r.ErrorCode = "deadline_exceeded"
	}
	if relation == Supports || relation == Refutes {
		r.Derivation = []string{"synthetic method derivation; no real math executed"}
		r.Value = &Value{Kind: Expression, Text: "synthetic result"}
	}
	if relation == Refutes {
		r.ExpectedForm = "synthetic expected expression"
	}
	return r
}

func TestRuleResultStateMatrix(t *testing.T) {
	for _, mode := range []string{"full", "partial", "not_applicable", "ambiguous", "failed"} {
		answer, req, registry, c := checkedFixture(t, mode)
		for _, status := range []ExecutionStatus{NotRun, Succeeded, Failed, Canceled, Deadline} {
			for _, relation := range []Relation{None, Supports, Refutes, Insufficient} {
				t.Run(mode+"/"+string(status)+"/"+string(relation), func(t *testing.T) {
					r := resultFixture(c, status, relation)
					want := relation == None && status != Succeeded || status == Succeeded && c.Applicability.Status == fv.RuleApplicable && (relation == Supports || relation == Refutes || relation == Insufficient)
					err := r.Validate(answer, req, registry)
					if (err == nil) != want {
						t.Fatal("state matrix", want, err, r)
					}
				})
			}
		}
	}
}

func TestRuleResultRejectsMissingProofAndForgery(t *testing.T) {
	for _, name := range []string{"derivation", "refutation_basis", "unknown_version", "cross_claim", "wrong_hash", "partial_to_full", "method", "failure_value", "error_code", "unsealed"} {
		t.Run(name, func(t *testing.T) {
			mode := "full"
			if name == "partial_to_full" {
				mode = "partial"
			}
			answer, req, registry, c := checkedFixture(t, mode)
			r := resultFixture(c, Succeeded, Refutes)
			switch name {
			case "derivation":
				r.Derivation = []string{}
			case "refutation_basis":
				r.ExpectedForm = ""
			case "unknown_version":
				r.Check.Input.Rule.RuleVersion = "v999"
			case "cross_claim":
				r.Check.Input.ClaimID = "claim_" + strings.Repeat("0", 64)
			case "wrong_hash":
				r.Check.Input.ExtractionContentHash = "bad"
			case "partial_to_full":
				r.Check.Input.Coverage.Coverage, r.Check.Applicability.Coverage = fv.CoverageFull, fv.CoverageFull
				r.Check.Input.Coverage.Uncovered = []string{}
			case "method":
				r.Method = fv.MethodRAG
			case "failure_value":
				r.ExecutionStatus, r.Relation, r.ErrorCode = Failed, None, "execution_failed"
			case "error_code":
				r.ExecutionStatus, r.Relation, r.Value, r.Derivation, r.ExpectedForm, r.ErrorCode = Deadline, None, nil, []string{}, "", "none"
			case "unsealed":
				r.Check.seal = nil
			}
			if err := r.Validate(answer, req, registry); err == nil {
				t.Fatal("forged/missing basis accepted", name)
			}
		})
	}
	answer, req, registry, c := checkedFixture(t, "partial")
	result := resultFixture(c, Succeeded, Supports)
	copy := result.Clone()
	copy.Check.Input.Coverage.Covered[0] = "changed"
	copy.Derivation[0] = "changed"
	copy.Value.Text = "changed"
	if err := result.Validate(answer, req, registry); err != nil || reflect.DeepEqual(result, copy) {
		t.Fatal("result clone ownership", err)
	}
	for _, field := range []string{"FinalVerdict", "Severity", "LifecycleStatus"} {
		if _, exists := reflect.TypeOf(result).FieldByName(field); exists {
			t.Fatal("method result contains final fact state", field)
		}
	}
	t.Logf("RULE_RESULT partial_support_valid=true coverage=%s uncovered=%v failed_support_rejected=true final_verdict_fields=false", result.Check.Input.Coverage.Coverage, result.Check.Input.Coverage.Uncovered)
}
