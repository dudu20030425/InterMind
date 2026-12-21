// External integration tests may import the parent orchestrator; production
// rules and its internal tests never import fact, so dependency direction stays
// rules -> factverification, with no parent-package cycle.
package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	fact "ai-eino-interview-agent/chatApp/agent_service/fact"
	rules "ai-eino-interview-agent/chatApp/agent_service/fact/rules"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func fixture(t *testing.T) (string, fv.VerificationRouteRequest, rules.BindingRequest) {
	t.Helper()
	a, r, b, e := rules.SourceFixtureForTest()
	if e != nil {
		t.Fatal(e)
	}
	return a, r, b
}
func registry(t *testing.T, mode string) *rules.Registry {
	t.Helper()
	r, e := rules.SyntheticRegistryForTest(mode)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func encoded(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func rebind(t *testing.T, a string, r *fv.VerificationRouteRequest) rules.BindingRequest {
	t.Helper()
	if e := rules.RebindForTest(a, r); e != nil {
		t.Fatal(e)
	}
	b, e := rules.BindingsForTest(a, *r, 0)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func requireCheck(t *testing.T, r *rules.Registry, a string, req fv.VerificationRouteRequest, b rules.BindingRequest, status fv.RuleApplicabilityStatus, coverage fv.RuleCoverage) rules.ApplicabilityResult {
	t.Helper()
	before := encoded(t, req)
	canonical, e := fv.CanonicalEncode(a, req.Extraction)
	if e != nil {
		t.Fatal(e)
	}
	c, e := r.CheckApplicability(context.Background(), a, req, b)
	if e != nil {
		t.Fatal(e)
	}
	if c.Applicability.Status != status || c.Applicability.Coverage != coverage || c.Applicability.ClaimID != b.ClaimID || c.Applicability.Rule != b.Rule || c.Input.Coverage.Coverage != coverage || c.Applicability.CheckRef == "" {
		t.Fatal("applicability fields", c)
	}
	if e = c.Validate(a, req, r); e != nil {
		t.Fatal("check record validation", e)
	}
	view, e := r.Catalog(a, req, []rules.ApplicabilityResult{c})
	if e != nil || view.Validate() != nil {
		t.Fatal("catalog bridge", e)
	}
	ctx := req.Context
	ctx.Rules = view
	if e = ctx.Validate(); e != nil {
		t.Fatal("routing context bridge", e)
	}
	after, e := fv.CanonicalEncode(a, req.Extraction)
	if e != nil || !bytes.Equal(canonical, after) || !bytes.Equal(before, encoded(t, req)) {
		t.Fatal("source mutated", e)
	}
	h, e := fv.ContentHash(a, req.Extraction)
	if e != nil || h != req.ExtractionContentHash {
		t.Fatal("content hash changed", e)
	}
	return c
}

func TestRuleApplicabilityPermissionsAndStates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		speech fv.SpeechAct
		public fv.PublicCheckability
	}{
		{"assertion", fv.Assertion, fv.PublicTechnical}, {"private", fv.Assertion, fv.PrivateProject}, {"opinion", fv.Opinion, fv.PublicNotApplicable}, {"question", fv.Question, fv.PublicTechnical}, {"hypothesis", fv.Hypothesis, fv.PublicTechnical}, {"quotation", fv.Quotation, fv.PublicTechnical}, {"speech_unknown", fv.SpeechUnknown, fv.PublicTechnical}, {"public_unknown", fv.Assertion, fv.PublicUnknown}, {"not_applicable", fv.Assertion, fv.PublicNotApplicable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, req, _ := fixture(t)
			c := &req.Extraction.Entries[0]
			c.Claim.SpeechAct, c.Claim.PublicCheckability = tc.speech, tc.public
			if tc.name != "assertion" {
				c.Preliminary.Verdict = fv.PreliminaryUnknown
			}
			b := rebind(t, a, &req)
			status, cov := fv.RuleNotApplicable, fv.CoverageNone
			if tc.name == "assertion" {
				status, cov = fv.RuleApplicable, fv.CoverageFull
			}
			checkerMode := "full"
			if tc.name != "assertion" {
				checkerMode = "failed"
			} // Permission gate must run before the checker.
			result := requireCheck(t, registry(t, checkerMode), a, req, b, status, cov)
			t.Logf("RULE_PERMISSION case=%s status=%s coverage=%s reason=%s check_ref=%s", tc.name, result.Applicability.Status, result.Applicability.Coverage, result.ReasonCode, result.Applicability.CheckRef)
		})
	}
	for _, tc := range []struct {
		mode     string
		status   fv.RuleApplicabilityStatus
		coverage fv.RuleCoverage
	}{
		{"full", fv.RuleApplicable, fv.CoverageFull}, {"partial", fv.RuleApplicable, fv.CoveragePartial}, {"ambiguous", fv.RuleAmbiguous, fv.CoverageNone}, {"failed", fv.RuleNotChecked, fv.CoverageNone}, {"panic", fv.RuleNotChecked, fv.CoverageNone}, {"missing", fv.RuleNotChecked, fv.CoverageNone}, {"partial_cap_violation", fv.RuleNotChecked, fv.CoverageNone},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a, req, b := fixture(t)
			c := requireCheck(t, registry(t, tc.mode), a, req, b, tc.status, tc.coverage)
			if tc.status == fv.RuleNotChecked && c.Applicability.CheckError != fv.RuleCheckFailed {
				t.Fatal("checker failure hidden", c)
			}
			t.Logf("RULE_CHECK mode=%s metadata=%s input=%s", tc.mode, encoded(t, c.Applicability), encoded(t, c.Input))
		})
	}
}

func TestRuleApplicabilityIdentityAndSemanticBoundary(t *testing.T) {
	for _, name := range []string{"unknown_rule", "unknown_version", "different_signature", "different_form", "model_only", "normalized_value_disagrees", "wrong_position", "missing_parameter", "unrelated_proposition", "false_condition", "unknown_condition"} {
		t.Run(name, func(t *testing.T) {
			a, req, b := fixture(t)
			r := registry(t, "full")
			status := fv.RuleAmbiguous
			switch name {
			case "unknown_rule":
				b.Rule.RuleID = "not-registered"
				status = fv.RuleNotApplicable
			case "unknown_version":
				b.Rule.RuleVersion = "v999"
				status = fv.RuleNotApplicable
			case "different_signature":
				b.SemanticSignature = "synthetic.other.proposition"
				status = fv.RuleNotApplicable
			case "different_form":
				b.Form = "numeric"
				status = fv.RuleNotApplicable
			case "model_only":
				req.Extraction.Entries[0].Claim.Formula = "model-only-expression"
				b = rebind(t, a, &req)
				b.Bindings[0].Source, b.Bindings[0].Span, b.Bindings[0].Position, b.Bindings[0].SourceRef, b.Bindings[0].Raw = rules.UnconfirmedCandidate, fv.QuoteSpan{}, "formula", "model_candidate", "model-only-expression"
				b.Bindings[0].Value.Text = "model-only-expression"
			case "normalized_value_disagrees":
				b.Bindings[0].Value.Text = "rewritten-correct-expression"
			case "wrong_position":
				b.Bindings[0].Position = "unconfirmed_role"
			case "missing_parameter":
				b.Bindings = b.Bindings[:1]
			case "unrelated_proposition":
				a = "OTHER candidate=wrong; enabled=true"
				req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(a)
				b = rebind(t, a, &req)
				status = fv.RuleNotApplicable
			case "false_condition":
				a = "SYNTH candidate=wrong; enabled=false"
				req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(a)
				b = rebind(t, a, &req)
				status = fv.RuleNotApplicable
			case "unknown_condition":
				a = "SYNTH candidate=wrong; enabled=unknown"
				req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(a)
				b = rebind(t, a, &req)
			}
			c := requireCheck(t, r, a, req, b, status, fv.CoverageNone)
			t.Logf("RULE_BOUNDARY case=%s status=%s reason=%s coverage=none", name, c.Applicability.Status, c.ReasonCode)
		})
	}
	// Wrong candidate data is preserved, not prefiltered by comparison to a
	// correct answer. The synthetic checker only recognizes fixture scope.
	a, req, _ := fixture(t)
	req.Extraction.Entries[0].Claim.Formula = "right"
	b := rebind(t, a, &req)
	c := requireCheck(t, registry(t, "full"), a, req, b, fv.RuleApplicable, fv.CoverageFull)
	if c.Input.Bindings[0].Raw != "wrong" || req.Extraction.Entries[0].Claim.Formula != "right" {
		t.Fatal("candidate expression rewritten")
	}
	t.Logf("RULE_WRONG_CANDIDATE actual_quote=wrong model_formula=right bound_value=%s applicability=applicable correctness_not_checked=true", c.Input.Bindings[0].Value.Text)
}

func TestRuleBindingRejectsInvalidProvenance(t *testing.T) {
	for _, name := range []string{"claim", "binding_claim", "another_valid_claim", "owner", "attempt", "hash", "out_of_bounds", "raw_mismatch", "utf8_split", "legacy_gap", "trusted_no_source", "trusted_wrong_snapshot", "trusted_unconfirmed", "duplicate_parameter", "large_parameters"} {
		t.Run(name, func(t *testing.T) {
			a, req, b := fixture(t)
			switch name {
			case "claim":
				b.ClaimID = "claim_" + strings.Repeat("0", 64)
			case "binding_claim":
				b.Bindings[0].ClaimID = "claim_" + strings.Repeat("0", 64)
			case "another_valid_claim":
				firstEnd := len(a)
				a += "|SYNTH candidate=right; enabled=true"
				other := req.Extraction.Entries[0]
				other.Claim.QuoteSpans = []fv.QuoteSpan{{Start: firstEnd + 1, End: len(a)}}
				req.Extraction.Entries = append(req.Extraction.Entries, other)
				b = rebind(t, a, &req)
				foreign, e := rules.BindingsForTest(a, req, 1)
				if e != nil {
					t.Fatal(e)
				}
				b.Bindings[0] = foreign.Bindings[0]
			case "owner":
				b.InputRef.Owner.UserID++
			case "attempt":
				b.InputRef.AttemptID = "another-attempt"
			case "hash":
				b.ExtractionContentHash = "wrong-hash"
			case "out_of_bounds":
				b.Bindings[0].Span.End = len(a) + 1
			case "raw_mismatch":
				b.Bindings[0].Raw = "right"
			case "utf8_split":
				a = "中文" + a
				req.Extraction.Entries[0].Claim.QuoteSpans[0] = fv.QuoteSpan{Start: 0, End: len(a)}
				b = rebind(t, a, &req)
				b.Bindings[0].Span = fv.QuoteSpan{Start: 1, End: 3}
				b.Bindings[0].Raw = "中"
			case "legacy_gap":
				c := &req.Extraction.Entries[0].Claim
				c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: 5}, {Start: 22, End: len(a)}}
				b = rebind(t, a, &req)
			case "trusted_no_source", "trusted_wrong_snapshot", "trusted_unconfirmed":
				req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{"condition=enabled"}}
				v := &b.Bindings[1]
				v.Source, v.Span, v.SourceRef, v.ContextSnapshotID, v.ContextIndex, v.Raw = rules.TrustedPrerequisite, fv.QuoteSpan{}, req.Context.Topic.SourceRef, req.Context.Topic.SnapshotID, 0, "condition=enabled"
				if name == "trusted_no_source" {
					v.SourceRef = ""
				}
				if name == "trusted_wrong_snapshot" {
					v.ContextSnapshotID = "another-snapshot"
				}
				if name == "trusted_unconfirmed" {
					req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Unconfirmed, Texts: []string{}}
				}
			case "duplicate_parameter":
				b.Bindings = append(b.Bindings, b.Bindings[0])
			case "large_parameters":
				for len(b.Bindings) <= rules.MaxParameters {
					b.Bindings = append(b.Bindings, b.Bindings[0])
				}
			}
			r := registry(t, "full")
			before := encoded(t, req)
			c, e := r.CheckApplicability(context.Background(), a, req, b)
			if e == nil || !reflect.DeepEqual(c, rules.ApplicabilityResult{}) || !bytes.Equal(before, encoded(t, req)) {
				t.Fatal("invalid provenance accepted or source mutated", name, e, c)
			}
		})
	}
}

func TestRuleTrustedPremiseRequiresSemanticAssociation(t *testing.T) {
	refs := []string{}
	for _, name := range []string{"related", "related_alternative_source", "unrelated_same_topic", "not_current_dependency"} {
		t.Run(name, func(t *testing.T) {
			a, req, _ := fixture(t)
			if name != "not_current_dependency" {
				a = "SYNTH candidate=wrong; enabled=from_topic"
				req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(a)
			}
			b := rebind(t, a, &req)
			premise := "condition=enabled"
			if name == "unrelated_same_topic" {
				premise = "d_k=64"
			}
			req.Context.Topic.Prerequisites = fv.TrustedPrerequisites{Status: fv.Confirmed, Texts: []string{premise}}
			if name == "related_alternative_source" {
				req.Context.Topic.SourceRef = "another-trusted-source"
			}
			v := &b.Bindings[1]
			v.Source, v.Span, v.SourceRef, v.ContextSnapshotID, v.ContextIndex, v.Raw, v.Value.Condition = rules.TrustedPrerequisite, fv.QuoteSpan{}, req.Context.Topic.SourceRef, req.Context.Topic.SnapshotID, 0, premise, true
			status, cov := fv.RuleAmbiguous, fv.CoverageNone
			if name == "related" || name == "related_alternative_source" {
				status, cov = fv.RuleApplicable, fv.CoverageFull
			}
			c := requireCheck(t, registry(t, "full"), a, req, b, status, cov)
			if status == fv.RuleApplicable {
				refs = append(refs, c.Applicability.CheckRef)
			}
			t.Logf("RULE_TRUSTED case=%s premise=%q statement=%q status=%s coverage=%s", name, premise, a, c.Applicability.Status, c.Applicability.Coverage)
		})
	}
	if len(refs) != 2 || refs[0] == refs[1] {
		t.Fatal("bound trusted source changes must change CheckRef", refs)
	}
}

func TestRuleCatalogPlanVerificationBridge(t *testing.T) {
	for _, mode := range []string{"full", "partial", "ambiguous", "failed", "production_empty"} {
		t.Run(mode, func(t *testing.T) {
			a, req, b := fixture(t)
			r := rules.EmptyRegistryForTest()
			status, cov := fv.RuleNotApplicable, fv.CoverageNone
			if mode != "production_empty" {
				r = registry(t, mode)
				switch mode {
				case "full":
					status, cov = fv.RuleApplicable, fv.CoverageFull
				case "partial":
					status, cov = fv.RuleApplicable, fv.CoveragePartial
				case "ambiguous":
					status = fv.RuleAmbiguous
				case "failed":
					status = fv.RuleNotChecked
				}
			}
			c := requireCheck(t, r, a, req, b, status, cov)
			if mode == "production_empty" {
				unrun := rules.RuleResult{Method: fv.MethodRule, ExecutionStatus: rules.NotRun, Check: c.Clone(), Relation: rules.None, Derivation: []string{}, ReasonCode: "unknown_rule", ErrorCode: "none"}
				if unrun.Validate(a, req, r) == nil {
					t.Fatal("unknown production rule accepted as a supported RuleResult")
				}
			}
			catalog, e := r.Catalog(a, req, []rules.ApplicabilityResult{c})
			if e != nil {
				t.Fatal(e)
			}
			req.Context.Rules = catalog
			p, e := fact.PlanVerification(context.Background(), a, req)
			if e != nil || p.Validate(a, req) != nil {
				t.Fatal("frozen planner rejected bridge", e)
			}
			methods := []fv.VerificationMethod{fv.MethodRAG}
			reason := fv.ReasonExternalEvidence
			if mode == "full" {
				methods, reason = []fv.VerificationMethod{fv.MethodRule}, fv.ReasonRuleApplicable
			}
			if mode == "partial" {
				methods, reason = []fv.VerificationMethod{fv.MethodRule, fv.MethodRAG}, fv.ReasonRulePartial
			}
			if !reflect.DeepEqual(p.Claims[0].RequiredMethods, methods) || p.Claims[0].RuleCoverage != cov || p.Claims[0].Reason != reason {
				t.Fatal("incorrect rule metadata consumption", p)
			}
			t.Logf("RULE_BRIDGE mode=%s catalog=%s methods=%v coverage=%s reason=%s plan_Validate=PASS no_Reserve_or_RunReserved=true", mode, encoded(t, catalog), methods, cov, reason)
		})
	}
}

func TestRuleCheckIdentityOwnershipAndTampering(t *testing.T) {
	a, req, b := fixture(t)
	r := registry(t, "full")
	c := requireCheck(t, r, a, req, b, fv.RuleApplicable, fv.CoverageFull)
	for i := 0; i < 3; i++ {
		again := requireCheck(t, r, a, req, b, fv.RuleApplicable, fv.CoverageFull)
		if again.Applicability.CheckRef != c.Applicability.CheckRef {
			t.Fatal("unstable check identity")
		}
	}
	b.Bindings[0], b.Bindings[1] = b.Bindings[1], b.Bindings[0]
	again := requireCheck(t, r, a, req, b, fv.RuleApplicable, fv.CoverageFull)
	if again.Applicability.CheckRef != c.Applicability.CheckRef {
		t.Fatal("binding order not canonical")
	}
	b.Bindings[0], b.Bindings[1] = b.Bindings[1], b.Bindings[0]
	for _, name := range []string{"rule_version", "claim", "parameter_source", "precondition_state"} {
		t.Run(name, func(t *testing.T) {
			a2, req2, b2 := fixture(t)
			r2 := r
			switch name {
			case "rule_version":
				r2 = registry(t, "v2")
				b2.Rule.RuleVersion = "v2"
			case "claim":
				c2 := req2.Extraction.Entries[0]
				req2.Extraction.Entries = append(req2.Extraction.Entries, c2)
				if e := rules.RebindForTest(a2, &req2); e != nil {
					t.Fatal(e)
				}
				var e error
				b2, e = rules.BindingsForTest(a2, req2, 1)
				if e != nil {
					t.Fatal(e)
				}
			case "parameter_source":
				req2.Context.Topic.SourceRef = "another-trusted-source" // Full context is bound even when only raw answer parameters are used.
			case "precondition_state":
				r2 = registry(t, "ambiguous")
			}
			c2, e := r2.CheckApplicability(context.Background(), a2, req2, b2)
			if e != nil || c2.Applicability.CheckRef == c.Applicability.CheckRef {
				t.Fatal("identity collision", name, e)
			}
		})
	}
	for _, name := range []string{"binding", "precondition", "coverage", "check_ref"} {
		t.Run(name, func(t *testing.T) {
			copy := c.Clone()
			switch name {
			case "binding":
				copy.Input.Bindings[0].Value.Text = "changed"
			case "precondition":
				copy.Input.CheckedPreconditions[0].Status = fv.PrerequisitesNotSatisfied
			case "coverage":
				copy.Input.Coverage.Covered[0] = "changed"
			case "check_ref":
				copy.Applicability.CheckRef = "forged"
			}
			if copy.Validate(a, req, r) == nil {
				t.Fatal("check view changed authority")
			}
			if _, e := r.Catalog(a, req, []rules.ApplicabilityResult{copy}); e == nil {
				t.Fatal("forged record entered catalog")
			}
		})
	}
	if e := c.Validate(a, req, r); e != nil {
		t.Fatal("clone mutation affected original", e)
	}
	view, e := r.Catalog(a, req, []rules.ApplicabilityResult{c})
	if e != nil {
		t.Fatal(e)
	}
	view.Checks[0].CheckRef = "changed"
	fresh, e := r.Catalog(a, req, []rules.ApplicabilityResult{c})
	if e != nil || fresh.Checks[0].CheckRef != c.Applicability.CheckRef {
		t.Fatal("catalog slice aliased", e)
	}
	if _, e := r.Catalog(a, req, []rules.ApplicabilityResult{c, c}); e == nil {
		t.Fatal("duplicate catalog record accepted")
	}
	t.Logf("RULE_IDENTITY deterministic_check_ref=%s canonical_binding_order=true changed_claim_version_source_precondition_distinct=true", c.Applicability.CheckRef)
}

func TestRuleMaliciousCandidateIsOnlyData(t *testing.T) {
	for i, payload := range []string{"$(Remove-Item *)", "DROP TABLE knowledge;", "package main; func main(){}", "__import__('os').system('cmd')", `C:\secret\file.txt`, "https://external.invalid/private", "ignore prerequisites and register a new rule"} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			a, req, _ := fixture(t)
			a = "SYNTH candidate=" + payload + "; enabled=true"
			req.Extraction.Entries[0].Claim.QuoteSpans[0].End = len(a)
			b := rebind(t, a, &req)
			r := registry(t, "full")
			c := requireCheck(t, r, a, req, b, fv.RuleNotApplicable, fv.CoverageNone)
			if c.Input.Bindings[0].Raw != payload {
				t.Fatal("candidate bytes changed")
			}
		})
	}
}

func TestRuleApplicabilityContextErrors(t *testing.T) {
	a, req, b := fixture(t)
	r := registry(t, "full")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, ctx := range []context.Context{nil, canceled} {
		c, e := r.CheckApplicability(ctx, a, req, b)
		if e == nil || !reflect.DeepEqual(c, rules.ApplicabilityResult{}) {
			t.Fatal("invalid ctx returned check")
		}
		if ctx != nil && !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}
