// Package rules defines bounded rule contracts and trusted applicability checks.
// Production registration is empty in Stage5.4.1; no mathematical verifier runs.
package rules

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

const (
	RulePolicyV1      = "fact-rule-policy/v1"
	MaxRules          = 16
	MaxParameters     = 16
	MaxPreconditions  = 8
	MaxVectorElements = 128
	MaxTextBytes      = 1024
	MaxSteps          = 100000
)

type ValueKind string

const (
	Integer    ValueKind = "integer"
	Expression ValueKind = "expression"
	Number     ValueKind = "finite_number"
	Vector     ValueKind = "finite_vector"
	Condition  ValueKind = "condition"
)

// A tagged bounded union, never map[string]any or executable expression text.
type Value struct {
	Kind      ValueKind
	Integer   int64
	Text      string
	Number    float64
	Vector    []float64
	Condition bool
}

type ParameterSpec struct {
	Name string
	Kind ValueKind
	Unit string
}
type PreconditionSpec struct{ ID, Description string }
type OutputSpec struct {
	Proposition string
	ValueKind   ValueKind
	MaxCoverage fv.RuleCoverage
}
type CostBound struct{ MaxBindings, MaxVectorElements, MaxSteps int }
type ReviewedProvenance struct {
	SourceRef, Version string
	TestOnly           bool
}
type RuleSpec struct {
	Rule               fv.RuleReference
	PolicyVersion      string
	TopicIDs           []string
	SemanticSignature  string
	Form               string // Exactly symbolic or numeric; not inferred from the topic.
	InputSchema        []ParameterSpec
	Preconditions      []PreconditionSpec
	Units              []string
	ArithmeticMode     string // bounded_integer, controlled_symbolic, bounded_finite.
	OutputSchema       OutputSpec
	CostBound          CostBound
	ReviewedProvenance ReviewedProvenance
}

type BindingSource string

const (
	AnswerQuote          BindingSource = "answer_quote"
	TrustedPrerequisite  BindingSource = "trusted_prerequisite"
	UnconfirmedCandidate BindingSource = "unconfirmed_candidate"
)

// Values proposed here are untrusted even when their bytes have a valid source.
// Rule-specific code must verify interpretation, position and semantic relevance.
type InputBinding struct {
	Name, ClaimID                string
	Value                        Value
	Unit, Position               string
	Source                       BindingSource
	Span                         fv.QuoteSpan
	SourceRef, ContextSnapshotID string
	ContextIndex                 int // -1 except for a trusted prerequisite index.
	Raw                          string
}

type BindingRequest struct {
	InputRef                       fv.InputRef
	ExtractionContentHash, ClaimID string
	Rule                           fv.RuleReference
	SemanticSignature, Form        string
	Bindings                       []InputBinding
}

type CheckedPrecondition struct {
	PreconditionID    string
	Status            fv.PrerequisiteStatus
	SourceRef, Reason string
}
type CoverageDescription struct {
	Coverage                    fv.RuleCoverage
	Covered, Uncovered, Missing []string
}

// Checked parameters are retained with their original sources. SemanticsBound
// is produced only by trusted code, never accepted from BindingRequest.
type RuleInput struct {
	InputRef                                                  fv.InputRef
	ExtractionContentHash, ClaimID                            string
	Rule                                                      fv.RuleReference
	PolicyVersion, CatalogSnapshotID, SemanticSignature, Form string
	TrustedContext                                            fv.TrustedTopicContext
	Bindings                                                  []InputBinding
	CheckedPreconditions                                      []CheckedPrecondition
	SemanticsBound                                            bool
	Coverage                                                  CoverageDescription
	TestOnly                                                  bool
}

type ExecutionStatus string
type Relation string

const (
	NotRun       ExecutionStatus = "not_run"
	Succeeded    ExecutionStatus = "succeeded"
	Failed       ExecutionStatus = "failed"
	Canceled     ExecutionStatus = "canceled"
	Deadline     ExecutionStatus = "deadline"
	Supports     Relation        = "supports"
	Refutes      Relation        = "refutes"
	Insufficient Relation        = "insufficient"
	None         Relation        = "none"
)

// Method-only result. No final FactVerdict, Severity or lifecycle fields exist.
type RuleResult struct {
	Method                   fv.VerificationMethod
	ExecutionStatus          ExecutionStatus
	Check                    ApplicabilityResult
	Relation                 Relation
	Derivation               []string
	ReasonCode, ExpectedForm string
	Value                    *Value
	ErrorCode                string // none, execution_failed, canceled, deadline_exceeded.
}

func token(s string) bool {
	if len(s) == 0 || len(s) > fv.MaxIdentifierBytes {
		return false
	}
	for i, c := range []byte(s) {
		a := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !a && (i == 0 || c != '_' && c != '-' && c != '.') {
			return false
		}
	}
	return true
}
func sourceToken(s string) bool {
	return (fv.RuleReference{RuleID: "source", RuleVersion: s}).Validate() == nil
}
func text(s string, required bool) bool {
	return utf8.ValidString(s) && len(s) <= MaxTextBytes && (!required || strings.TrimSpace(s) != "")
}
func kind(k ValueKind) bool {
	return k == Integer || k == Expression || k == Number || k == Vector || k == Condition
}
func texts(xs []string, required bool, limit int) bool {
	if xs == nil || len(xs) > limit || required && len(xs) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, x := range xs {
		if !text(x, true) || seen[x] {
			return false
		}
		seen[x] = true
	}
	return true
}

func (v Value) Validate() error {
	if !kind(v.Kind) || !text(v.Text, false) || len(v.Vector) > MaxVectorElements || math.IsNaN(v.Number) || math.IsInf(v.Number, 0) {
		return fmt.Errorf("rule value: invalid kind or bound")
	}
	if v.Kind != Integer && v.Integer != 0 || v.Kind != Expression && v.Text != "" || v.Kind != Number && v.Number != 0 || v.Kind != Vector && len(v.Vector) != 0 || v.Kind != Condition && v.Condition {
		return fmt.Errorf("rule value: mixed tagged fields")
	}
	if v.Kind == Expression && !text(v.Text, true) || v.Kind == Vector && len(v.Vector) == 0 {
		return fmt.Errorf("rule value: missing bounded value")
	}
	for _, n := range v.Vector {
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return fmt.Errorf("rule value: nonfinite vector")
		}
	}
	return nil
}

func (s RuleSpec) Validate() error {
	if err := s.Rule.Validate(); err != nil {
		return err
	}
	if s.PolicyVersion != RulePolicyV1 || !token(s.SemanticSignature) || (s.Form != "symbolic" && s.Form != "numeric") || s.TopicIDs == nil || len(s.TopicIDs) == 0 || len(s.TopicIDs) > 8 || s.Units == nil || len(s.Units) == 0 || len(s.Units) > 8 {
		return fmt.Errorf("rule spec: missing identity/scope")
	}
	for _, list := range [][]string{s.TopicIDs, s.Units} {
		seen := map[string]bool{}
		for _, x := range list {
			if !token(x) || seen[x] {
				return fmt.Errorf("rule spec: invalid/duplicate token")
			}
			seen[x] = true
		}
	}
	if s.InputSchema == nil || len(s.InputSchema) == 0 || len(s.InputSchema) > MaxParameters || s.Preconditions == nil || len(s.Preconditions) == 0 || len(s.Preconditions) > MaxPreconditions {
		return fmt.Errorf("rule spec: schema bounds")
	}
	names := map[string]bool{}
	for _, p := range s.InputSchema {
		if !token(p.Name) || !kind(p.Kind) || !slices.Contains(s.Units, p.Unit) || names[p.Name] {
			return fmt.Errorf("rule spec: invalid/duplicate parameter")
		}
		names[p.Name] = true
	}
	names = map[string]bool{}
	for _, p := range s.Preconditions {
		if !token(p.ID) || !text(p.Description, true) || names[p.ID] {
			return fmt.Errorf("rule spec: invalid/duplicate precondition")
		}
		names[p.ID] = true
	}
	if s.ArithmeticMode != "bounded_integer" && s.ArithmeticMode != "controlled_symbolic" && s.ArithmeticMode != "bounded_finite" {
		return fmt.Errorf("rule spec: unsupported arithmetic")
	}
	if !token(s.OutputSchema.Proposition) || !kind(s.OutputSchema.ValueKind) || (s.OutputSchema.MaxCoverage != fv.CoverageFull && s.OutputSchema.MaxCoverage != fv.CoveragePartial) {
		return fmt.Errorf("rule spec: invalid output scope")
	}
	c := s.CostBound
	if c.MaxBindings < len(s.InputSchema) || c.MaxBindings > MaxParameters || c.MaxVectorElements < 1 || c.MaxVectorElements > MaxVectorElements || c.MaxSteps < 1 || c.MaxSteps > MaxSteps {
		return fmt.Errorf("rule spec: unbounded cost")
	}
	p := s.ReviewedProvenance
	if !token(p.SourceRef) || !token(p.Version) || p.TestOnly && !strings.HasPrefix(p.SourceRef, "synthetic") {
		return fmt.Errorf("rule spec: missing review provenance")
	}
	return nil
}

func (c CoverageDescription) Validate() error {
	if !texts(c.Covered, false, MaxPreconditions) || !texts(c.Uncovered, false, MaxPreconditions) || !texts(c.Missing, false, MaxPreconditions) {
		return fmt.Errorf("rule coverage: invalid explanation")
	}
	for _, proposition := range c.Covered {
		if slices.Contains(c.Uncovered, proposition) {
			return fmt.Errorf("rule coverage: contradictory scope")
		}
	}
	switch c.Coverage {
	case fv.CoverageNone:
		if len(c.Covered) != 0 {
			return fmt.Errorf("rule coverage: none cannot claim covered propositions")
		}
	case fv.CoverageFull:
		if len(c.Covered) == 0 || len(c.Uncovered)+len(c.Missing) != 0 {
			return fmt.Errorf("rule coverage: full has gaps")
		}
	case fv.CoveragePartial:
		if len(c.Covered) == 0 || len(c.Uncovered) == 0 {
			return fmt.Errorf("rule coverage: partial needs both scopes")
		}
	default:
		return fmt.Errorf("rule coverage: invalid level")
	}
	return nil
}

func (r RuleResult) Validate(answer string, req fv.VerificationRouteRequest, registry *Registry) error {
	if err := r.Check.Validate(answer, req, registry); err != nil {
		return err
	}
	spec, ok := registry.Lookup(r.Check.Input.Rule)
	if !ok {
		return fmt.Errorf("rule result: unsupported rule version")
	}
	if r.Method != fv.MethodRule || !token(r.ReasonCode) || !text(r.ExpectedForm, false) || !texts(r.Derivation, false, 16) {
		return fmt.Errorf("rule result: invalid method/content")
	}
	if r.Value != nil {
		if err := r.Value.Validate(); err != nil {
			return err
		}
		if r.Value.Kind != spec.OutputSchema.ValueKind {
			return fmt.Errorf("rule result: output kind mismatch")
		}
	}
	app := r.Check.Applicability
	switch r.ExecutionStatus {
	case NotRun:
		if r.Relation != None || r.ErrorCode != "none" || r.Value != nil || len(r.Derivation) != 0 || r.ExpectedForm != "" {
			return fmt.Errorf("rule result: unrun proof")
		}
	case Succeeded:
		if app.Status != fv.RuleApplicable || app.CheckError != fv.RuleCheckOK || r.ErrorCode != "none" {
			return fmt.Errorf("rule result: success requires applicability")
		}
		switch r.Relation {
		case Supports, Refutes:
			if len(r.Derivation) == 0 || r.Value == nil || r.Relation == Refutes && !text(r.ExpectedForm, true) {
				return fmt.Errorf("rule result: missing decisive basis")
			}
		case Insufficient:
			if r.Value != nil || r.ExpectedForm != "" {
				return fmt.Errorf("rule result: insufficient cannot publish a computed value")
			}
		default:
			return fmt.Errorf("rule result: invalid success relation")
		}
	case Failed, Canceled, Deadline:
		want := map[ExecutionStatus]string{Failed: "execution_failed", Canceled: "canceled", Deadline: "deadline_exceeded"}[r.ExecutionStatus]
		if r.Relation != None || r.ErrorCode != want || r.Value != nil || len(r.Derivation) != 0 || r.ExpectedForm != "" {
			return fmt.Errorf("rule result: failure cannot claim proof")
		}
	default:
		return fmt.Errorf("rule result: invalid execution status")
	}
	return nil
}

func cloneSpec(s RuleSpec) RuleSpec {
	s.TopicIDs = slices.Clone(s.TopicIDs)
	s.Units = slices.Clone(s.Units)
	s.InputSchema = slices.Clone(s.InputSchema)
	s.Preconditions = slices.Clone(s.Preconditions)
	return s
}
func cloneBindings(bs []InputBinding) []InputBinding {
	bs = slices.Clone(bs)
	for i := range bs {
		bs[i].Value.Vector = slices.Clone(bs[i].Value.Vector)
	}
	return bs
}
func cloneCoverage(c CoverageDescription) CoverageDescription {
	c.Covered = slices.Clone(c.Covered)
	c.Uncovered = slices.Clone(c.Uncovered)
	c.Missing = slices.Clone(c.Missing)
	return c
}

func (r RuleResult) Clone() RuleResult {
	r.Check = r.Check.Clone()
	r.Derivation = slices.Clone(r.Derivation)
	if r.Value != nil {
		v := *r.Value
		v.Vector = slices.Clone(v.Vector)
		r.Value = &v
	}
	return r
}
