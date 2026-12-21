package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	"ai-eino-interview-agent/chatApp/contract/intervieweval"
)

func syntheticSpec() RuleSpec {
	return RuleSpec{Rule: fv.RuleReference{RuleID: "synthetic-statement", RuleVersion: "v1"}, PolicyVersion: RulePolicyV1, TopicIDs: []string{"synthetic"}, SemanticSignature: "synthetic.literal.statement", Form: "symbolic",
		InputSchema: []ParameterSpec{{"candidate", Expression, "dimensionless"}, {"enabled", Condition, "dimensionless"}}, Preconditions: []PreconditionSpec{{"format", "exact finite synthetic fixture syntax"}, {"enabled", "explicit associated condition"}}, Units: []string{"dimensionless"}, ArithmeticMode: "controlled_symbolic",
		OutputSchema: OutputSpec{"synthetic.statement", Expression, fv.CoverageFull}, CostBound: CostBound{2, 8, 32}, ReviewedProvenance: ReviewedProvenance{"synthetic-review", "v1", true}}
}

// Exported ONLY from _test.go for the external integration test. No arbitrary
// specs/functions are accepted, and no such constructor exists in production.
func SyntheticRegistryForTest(mode string) (*Registry, error) {
	s := syntheticSpec()
	switch mode {
	case "full", "partial", "failed", "panic", "missing", "ambiguous", "partial_cap_violation", "v2":
	default:
		return nil, fmt.Errorf("unknown test mode")
	}
	if mode == "v2" {
		s.Rule.RuleVersion = "v2"
	}
	if mode == "partial" || mode == "partial_cap_violation" {
		s.OutputSchema.MaxCoverage = fv.CoveragePartial
	}
	return newRegistry([]registration{{s, func(ctx context.Context, d checkData) (checkOutcome, error) {
		if mode == "failed" {
			return checkOutcome{}, fmt.Errorf("synthetic checker failure")
		}
		if mode == "panic" {
			panic("synthetic checker panic")
		}
		out := checkOutcome{Preconditions: []CheckedPrecondition{{"format", fv.PrerequisitesNotSatisfied, "answer", "not a finite synthetic sentence"}, {"enabled", fv.PrerequisitesNotChecked, "", "not checked"}}, Coverage: emptyCoverage()}
		if len(d.QuoteUnits) != 1 {
			return out, nil
		}
		quote := d.QuoteUnits[0]
		valid := false
		for _, q := range []string{"SYNTH candidate=wrong; enabled=true", "SYNTH candidate=right; enabled=true", "SYNTH candidate=wrong; enabled=false", "SYNTH candidate=wrong; enabled=unknown", "SYNTH candidate=wrong; enabled=from_topic"} {
			valid = valid || q == quote
		}
		if !valid {
			return out, nil
		}
		out.Preconditions[0] = CheckedPrecondition{"format", fv.PrerequisitesSatisfied, "answer", "exact synthetic sentence recognized"}
		var candidate, enabled InputBinding
		for _, b := range d.Bindings {
			if b.Name == "candidate" {
				candidate = b
			}
			if b.Name == "enabled" {
				enabled = b
			}
		}
		out.SemanticsBound = candidate.Position == "candidate_expression" && candidate.Value.Text == candidate.Raw && strings.Contains(quote, "candidate="+candidate.Raw+";") && enabled.Position == "condition"
		status, ref, reason := fv.PrerequisitesAmbiguous, "", "condition is not semantically associated"
		if enabled.Source == AnswerQuote {
			ref = "answer"
			if enabled.Raw == "true" && enabled.Value.Condition {
				status, reason = fv.PrerequisitesSatisfied, "explicit true condition"
			}
			if enabled.Raw == "false" && !enabled.Value.Condition {
				status, reason = fv.PrerequisitesNotSatisfied, "explicit false condition"
			}
		} else if enabled.Source == TrustedPrerequisite && quote == "SYNTH candidate=wrong; enabled=from_topic" && enabled.Raw == "condition=enabled" && enabled.Value.Condition {
			status, ref, reason = fv.PrerequisitesSatisfied, enabled.SourceRef, "exact related synthetic premise"
		}
		out.Preconditions[1] = CheckedPrecondition{"enabled", status, ref, reason}
		if mode == "ambiguous" {
			out.Preconditions[1].Status = fv.PrerequisitesAmbiguous
		}
		if mode == "missing" {
			out.Preconditions = out.Preconditions[:1]
		}
		if out.SemanticsBound && status == fv.PrerequisitesSatisfied {
			out.Coverage = CoverageDescription{fv.CoverageFull, []string{"synthetic statement"}, []string{}, []string{}}
			if mode == "partial" {
				out.Coverage = CoverageDescription{fv.CoveragePartial, []string{"synthetic substatement"}, []string{"remaining statement scope"}, []string{}}
			}
		}
		return out, nil
	}, func(context.Context, RuleInput) (verification, error) {
		return verification{relation: Insufficient, reason: "synthetic_only", derivation: []string{}}, nil
	}}}, true)
}

// The historical empty-catalog fixture remains isolated from production.
func EmptyRegistryForTest() *Registry {
	r, err := newRegistry([]registration{}, false)
	if err != nil {
		panic(err)
	}
	return r
}

func SourceFixtureForTest() (string, fv.VerificationRouteRequest, BindingRequest, error) {
	answer := "SYNTH candidate=wrong; enabled=true"
	ah, err := fv.AnswerHash(answer)
	if err != nil {
		return "", fv.VerificationRouteRequest{}, BindingRequest{}, err
	}
	ref := fv.InputRef{Owner: fv.OwnerScope{UserID: 1, ReportID: 2, SessionID: "synthetic-rule-session"}, AttemptID: "synthetic-rule-attempt", QuestionIndex: 1, DialogueID: 3, AnswerHash: ah}
	c := fv.AtomicClaim{Ordinal: 0, InputRef: ref, QuoteSpans: []fv.QuoteSpan{{Start: 0, End: len(answer)}}, LegacyQuote: answer, ClaimText: "synthetic fixture statement", ClaimType: intervieweval.ClaimTypeOther, Negation: fv.Affirmed,
		Conditions: fv.Conditions{Status: fv.NotExpressed, Texts: []string{}}, VersionContext: fv.VersionContext{Status: fv.NotExpressed}, SpeechAct: fv.Assertion, PublicCheckability: fv.PublicTechnical, Criticality: fv.Secondary, ExtractionVersion: "synthetic-extractor/v1"}
	e := fv.ExtractionEnvelope{SchemaVersion: fv.SchemaV1, InputRef: ref, ExtractionVersion: c.ExtractionVersion, Coverage: fv.ExtractionCoverage{Status: fv.DeclaredComplete, Reason: "synthetic fixture only"}, Entries: []fv.ExtractionEntry{{Claim: c, Preliminary: fv.PreliminaryLLM{Verdict: fv.ProvisionalCorrect, Severity: fv.SeverityNone, Reason: "synthetic preliminary"}}}}
	r := fv.VerificationRouteRequest{SchemaVersion: fv.RoutingSchemaV1, Extraction: e, Context: fv.RoutingContext{Policy: fv.DefaultRoutingPolicy(), Topic: fv.TrustedTopicContext{SnapshotID: "synthetic-topic/v1", SourceRef: "synthetic-topic-source", Topic: fv.TrustedText{Status: fv.Confirmed, Text: "Synthetic"}, Variant: fv.TrustedText{Status: fv.Unconfirmed}, Version: fv.TrustedText{Status: fv.Unconfirmed}, Prerequisites: fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}},
		Rules: fv.RuleCatalogView{SnapshotID: "synthetic-empty-rules/v1", Checks: []fv.RuleApplicability{}}, Knowledge: fv.PublicKnowledgeAvailability{Status: fv.KnowledgeAvailable, SnapshotRef: "synthetic-availability/v1"}, Budget: fv.BudgetSnapshot{Facts: []fv.FactBudgetCharge{}, ChargedExtractionCalls: 1, ChargedLLMCalls: 1, RemainingMS: 8000}, Conflicts: []fv.TrustedConflict{}}}
	if err = RebindForTest(answer, &r); err != nil {
		return "", r, BindingRequest{}, err
	}
	b, err := BindingsForTest(answer, r, 0)
	return answer, r, b, err
}

func RebindForTest(answer string, r *fv.VerificationRouteRequest) error {
	h, err := fv.AnswerHash(answer)
	if err != nil {
		return err
	}
	r.Extraction.InputRef.AnswerHash = h
	for i := range r.Extraction.Entries {
		c := &r.Extraction.Entries[i].Claim
		c.Ordinal = i
		c.InputRef = r.Extraction.InputRef
		c.LegacyQuote = answer[c.QuoteSpans[0].Start:c.QuoteSpans[len(c.QuoteSpans)-1].End]
		id, e := fv.GenerateClaimID(answer, *c)
		if e != nil {
			return e
		}
		c.ClaimID = id
	}
	r.ExtractionContentHash, err = fv.ContentHash(answer, r.Extraction)
	return err
}

func BindingsForTest(answer string, r fv.VerificationRouteRequest, index int) (BindingRequest, error) {
	c := r.Extraction.Entries[index].Claim
	start := c.QuoteSpans[0].Start
	section := answer[start:]
	ci := strings.Index(section, "candidate=")
	ei := strings.Index(section, "; enabled=")
	if ci < 0 || ei < 0 {
		return BindingRequest{}, fmt.Errorf("bad fixture")
	}
	cs, ce := start+ci+len("candidate="), start+ei
	es := start + ei + len("; enabled=")
	end := c.QuoteSpans[len(c.QuoteSpans)-1].End
	b := BindingRequest{InputRef: r.Extraction.InputRef, ExtractionContentHash: r.ExtractionContentHash, ClaimID: c.ClaimID, Rule: syntheticSpec().Rule, SemanticSignature: syntheticSpec().SemanticSignature, Form: "symbolic", Bindings: []InputBinding{
		{Name: "candidate", ClaimID: c.ClaimID, Value: Value{Kind: Expression, Text: answer[cs:ce]}, Unit: "dimensionless", Position: "candidate_expression", Source: AnswerQuote, Span: fv.QuoteSpan{Start: cs, End: ce}, SourceRef: "answer", ContextIndex: -1, Raw: answer[cs:ce]},
		{Name: "enabled", ClaimID: c.ClaimID, Value: Value{Kind: Condition, Condition: answer[es:end] == "true"}, Unit: "dimensionless", Position: "condition", Source: AnswerQuote, Span: fv.QuoteSpan{Start: es, End: end}, SourceRef: "answer", ContextIndex: -1, Raw: answer[es:end]},
	}}
	return b, nil
}

func TestRuleRegistryGoldenAndProductionEmpty(t *testing.T) {
	r := EmptyRegistryForTest()
	if len(r.List()) != 0 {
		t.Fatal("unfinished math rules registered")
	}
	b, _ := json.Marshal(struct {
		SchemaVersion string     `json:"schema_version"`
		Rules         []RuleSpec `json:"rules"`
	}{"fact-rule-catalog/v1", []RuleSpec{}})
	const golden = "rule_catalog_a492b76e63b43f53205fa92bb1b424bf2a6105588ace53336ef200fd4d593a65"
	if r.SnapshotID() != golden {
		t.Fatalf("catalog Golden domain=%q bytes=%q actual=%s expected=%s", "fact-rule-catalog/v1\x00", b, r.SnapshotID(), golden)
	}
	for _, id := range []string{"ATT-SDP", "LORA-COUNT", "VEC-COS"} {
		if _, ok := r.Lookup(fv.RuleReference{RuleID: id, RuleVersion: "v1"}); ok {
			t.Fatal("unimplemented production rule exists", id)
		}
	}
	t.Logf("RULE_GOLDEN domain=%q bytes=%q snapshot=%s production_rules=0", "fact-rule-catalog/v1\x00", b, r.SnapshotID())
}

func TestRuleRegistryRegistrationAndOwnership(t *testing.T) {
	r, err := SyntheticRegistryForTest("full")
	if err != nil {
		t.Fatal(err)
	}
	ref := syntheticSpec().Rule
	s, ok := r.Lookup(ref)
	if !ok {
		t.Fatal("exact rule missing")
	}
	for _, bad := range []fv.RuleReference{{RuleID: "unknown", RuleVersion: "v1"}, {RuleID: ref.RuleID, RuleVersion: "v2"}, {RuleID: ref.RuleID, RuleVersion: "latest"}} {
		if _, ok := r.Lookup(bad); ok {
			t.Fatal("inexact lookup succeeded", bad)
		}
	}
	s.TopicIDs[0], s.InputSchema[0].Name, s.Preconditions[0].ID, s.Units[0] = "changed", "changed", "changed", "changed"
	again, _ := r.Lookup(ref)
	if !reflect.DeepEqual(again, syntheticSpec()) {
		t.Fatal("Lookup leaked slices")
	}
	e := r.entries[ref]
	for _, name := range []string{"duplicate", "different_content", "mixed_version", "unimplemented", "wrong_scope"} {
		t.Run(name, func(t *testing.T) {
			items := []registration{e, e}
			items[1].spec = cloneSpec(e.spec)
			switch name {
			case "different_content":
				items[1].spec.OutputSchema.Proposition = "different"
			case "mixed_version":
				items[1].spec.Rule.RuleVersion = "v2"
			case "unimplemented":
				items = items[:1]
				items[0].check = nil
			case "wrong_scope":
				items = items[:1]
				items[0].spec.ReviewedProvenance.TestOnly = false
			}
			if _, err := newRegistry(items, true); err == nil {
				t.Fatal("registration accepted", name)
			}
		})
	}
	z := e
	z.spec = cloneSpec(e.spec)
	z.spec.Rule.RuleID = "z-synthetic"
	a, err := newRegistry([]registration{z, e}, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := newRegistry([]registration{e, z}, true)
	if err != nil || a.SnapshotID() != b.SnapshotID() {
		t.Fatal("catalog input order changed identity", err)
	}
	list := a.List()
	list[0].Preconditions[0].Description = "changed"
	if reflect.DeepEqual(list, a.List()) {
		t.Fatal("List leaked state")
	}
	var wg sync.WaitGroup
	errs := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				s, ok := r.Lookup(ref)
				if !ok || !reflect.DeepEqual(s, syntheticSpec()) {
					errs <- true
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for range errs {
		t.Fatal("concurrent lookup changed")
	}
	t.Logf("RULE_REGISTRY synthetic_registered=%s snapshot=%s exact_version_only=true immutable=true", ref.RuleID, r.SnapshotID())
}
