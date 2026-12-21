package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"testing"
	"time"

	fv "ai-eino-interview-agent/chatApp/contract/factverification"
)

func actualAttentionCheck(t *testing.T, r *Registry) (string, fv.VerificationRouteRequest, ApplicabilityResult) {
	t.Helper()
	_, req, _, err := SourceFixtureForTest()
	if err != nil {
		t.Fatal(err)
	}
	answer := "标准Attention的分母为d_k。"
	c := &req.Extraction.Entries[0].Claim
	c.ClaimText = answer
	c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
	if err = RebindForTest(answer, &req); err != nil {
		t.Fatal(err)
	}
	b, err := BindAttention(answer, req, c.ClaimID, attentionSpec(false).Rule)
	if err != nil {
		t.Fatal(err)
	}
	checked, err := r.CheckApplicability(context.Background(), answer, req, b)
	if err != nil || checked.Applicability.Status != fv.RuleApplicable {
		t.Fatal(err, checked)
	}
	view, err := r.Catalog(answer, req, []ApplicabilityResult{checked})
	if err != nil {
		t.Fatal(err)
	}
	req.Context.Rules = view
	return answer, req, checked
}

func TestAttentionRegistrationRequiresBothFunctions(t *testing.T) {
	for _, mode := range []string{"check_only", "verify_only", "neither", "synthetic_no_verify"} {
		t.Run(mode, func(t *testing.T) {
			entries := attentionRegistrations()[:1]
			testOnly := false
			switch mode {
			case "check_only":
				entries[0].verify = nil
			case "verify_only":
				entries[0].check = nil
			case "neither":
				entries[0].verify = nil
				entries[0].check = nil
			case "synthetic_no_verify":
				r, err := SyntheticRegistryForTest("full")
				if err != nil {
					t.Fatal(err)
				}
				entries = []registration{r.entries[syntheticSpec().Rule]}
				entries[0].verify = nil
				testOnly = true
			}
			if _, err := newRegistry(entries, testOnly); err == nil {
				t.Fatal("incomplete executable rule registered")
			}
		})
	}
	r, err := SyntheticRegistryForTest("full")
	if err != nil {
		t.Fatal(err)
	}
	if r.SnapshotID() != "rule_catalog_246f3205ae0e5854ca972b85d0fdf136690d311104a0160430b66c7db2a4f35c" {
		t.Fatal("historical synthetic descriptor Golden changed", r.SnapshotID())
	}
	if _, ok := r.Lookup(attentionSpec(false).Rule); ok {
		t.Fatal("production mixed into synthetic fixture")
	}
}

func TestAttentionVerifyAuthorityAndCancellation(t *testing.T) {
	r := NewRegistry()
	answer, req, checked := actualAttentionCheck(t, r)
	for _, mode := range []string{"unsealed", "json_reconstruction", "registry", "version", "check_ref", "binding", "coverage", "hash", "nil_context"} {
		t.Run(mode, func(t *testing.T) {
			c := checked.Clone()
			rr := r
			request := req
			ctx := context.Background()
			switch mode {
			case "unsealed":
				c.seal = nil
			case "json_reconstruction":
				b, _ := json.Marshal(c)
				var decoded ApplicabilityResult
				if err := json.Unmarshal(b, &decoded); err != nil {
					t.Fatal(err)
				}
				c = decoded
			case "registry":
				rr = NewRegistry()
			case "version":
				c.Input.Rule.RuleVersion = "v2"
			case "check_ref":
				c.Applicability.CheckRef = "forged"
			case "binding":
				c.Input.Bindings[0].Value.Text = "sqrt(d_k)"
			case "coverage":
				c.Input.Coverage.Coverage = fv.CoveragePartial
			case "hash":
				request.ExtractionContentHash = "wrong"
			case "nil_context":
				ctx = nil
			}
			v, err := rr.Verify(ctx, answer, request, c)
			if err == nil || !reflect.DeepEqual(v, RuleResult{}) {
				t.Fatal("forged authority produced a result", err, v)
			}
		})
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	deadline, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		status ExecutionStatus
		err    error
	}{{"canceled", canceled, Canceled, context.Canceled}, {"deadline", deadline, Deadline, context.DeadlineExceeded}} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := r.Verify(tc.ctx, answer, req, checked)
			if !errors.Is(err, tc.err) || v.ExecutionStatus != tc.status || v.Relation != None || v.Value != nil || len(v.Derivation) != 0 || v.ExpectedForm != "" || v.Validate(answer, req, r) != nil {
				t.Fatal(err, v)
			}
		})
	}
	good, err := r.Verify(context.Background(), answer, req, checked)
	if err != nil {
		t.Fatal(err)
	}
	copy := good.Clone()
	copy.Value.Text = "changed"
	copy.Derivation[0] = "changed"
	copy.Check.Input.Bindings[0].Raw = "changed"
	if good.Validate(answer, req, r) != nil || reflect.DeepEqual(good, copy) {
		t.Fatal("result ownership")
	}
	var nilRegistry *Registry
	if _, err := nilRegistry.Verify(context.Background(), answer, req, checked); err == nil {
		t.Fatal("nil registry")
	}
}

func TestAttentionVerifierFailureAndLateResult(t *testing.T) {
	// Private fault injection only: these callbacks never enter NewRegistry.
	for _, mode := range []string{"error", "panic", "deadline_error", "canceled_error", "late_cancel", "invalid_payload"} {
		t.Run(mode, func(t *testing.T) {
			entries := attentionRegistrations()[:1]
			real := entries[0].verify
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entries[0].verify = func(ctx context.Context, in RuleInput) (verification, error) {
				switch mode {
				case "error":
					return verification{}, fmt.Errorf("injected operation failure")
				case "panic":
					panic("injected verifier panic")
				case "deadline_error":
					return verification{}, context.DeadlineExceeded
				case "canceled_error":
					return verification{}, context.Canceled
				case "late_cancel":
					p, err := real(ctx, in)
					cancel()
					return p, err
				case "invalid_payload":
					return verification{relation: Refutes, reason: "missing_proof", derivation: []string{}}, nil
				}
				panic("unreachable")
			}
			r, err := newRegistry(entries, false)
			if err != nil {
				t.Fatal(err)
			}
			answer, req, checked := actualAttentionCheck(t, r)
			v, err := r.Verify(ctx, answer, req, checked)
			want := Failed
			if mode == "deadline_error" {
				want = Deadline
			}
			if mode == "canceled_error" || mode == "late_cancel" {
				want = Canceled
			}
			if err == nil || v.ExecutionStatus != want || v.Relation != None || v.Value != nil || len(v.Derivation) != 0 || v.ExpectedForm != "" || v.Validate(answer, req, r) != nil {
				t.Fatal("execution failure promoted", err, v)
			}
			t.Logf("ATT_VERIFY_FAILURE mode=%s status=%s relation=%s value_nil=%v expected_empty=%v error=%v", mode, v.ExecutionStatus, v.Relation, v.Value == nil, v.ExpectedForm == "", err)
		})
	}
}

func TestAttentionCheckerSourcesAndDiagnosticRetention(t *testing.T) {
	for _, mode := range []string{"invented_source", "unbound_topic_source", "none_diagnostics", "nonapplicable_covered", "checker_error", "checker_panic"} {
		t.Run(mode, func(t *testing.T) {
			entries := attentionRegistrations()[:1]
			real := entries[0].check
			entries[0].check = func(ctx context.Context, d checkData) (checkOutcome, error) {
				if mode == "checker_error" {
					return checkOutcome{}, fmt.Errorf("injected checker failure")
				}
				if mode == "checker_panic" {
					panic("injected checker panic")
				}
				o, err := real(ctx, d)
				if err != nil {
					return o, err
				}
				switch mode {
				case "invented_source":
					o.Preconditions[0].SourceRef = "looks-valid-but-invented"
				case "unbound_topic_source":
					o.Preconditions[0].SourceRef = d.Topic.SourceRef
				case "none_diagnostics":
					o.Coverage = CoverageDescription{fv.CoverageNone, []string{}, []string{"uncovered statement"}, []string{"missing prerequisite"}}
					o.Preconditions[2].Status = fv.PrerequisitesAmbiguous
				case "nonapplicable_covered":
					o.Preconditions[2].Status = fv.PrerequisitesNotSatisfied
					o.Coverage = CoverageDescription{fv.CoveragePartial, []string{"not proven"}, []string{"uncovered statement"}, []string{"missing prerequisite"}}
				}
				return o, nil
			}
			r, err := newRegistry(entries, false)
			if err != nil {
				t.Fatal(err)
			}
			_, req, _, err := SourceFixtureForTest()
			if err != nil {
				t.Fatal(err)
			}
			answer := "标准Attention的分母为d_k。"
			c := &req.Extraction.Entries[0].Claim
			c.ClaimText = answer
			c.QuoteSpans = []fv.QuoteSpan{{Start: 0, End: len(answer)}}
			if err = RebindForTest(answer, &req); err != nil {
				t.Fatal(err)
			}
			b, err := BindAttention(answer, req, c.ClaimID, entries[0].spec.Rule)
			if err != nil {
				t.Fatal(err)
			}
			checked, err := r.CheckApplicability(context.Background(), answer, req, b)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "none_diagnostics" || mode == "nonapplicable_covered" {
				want := fv.RuleAmbiguous
				if mode == "nonapplicable_covered" {
					want = fv.RuleNotApplicable
				}
				if checked.Applicability.Status != want || len(checked.Input.Coverage.Covered) != 0 || !reflect.DeepEqual(checked.Input.Coverage.Uncovered, []string{"uncovered statement"}) || !reflect.DeepEqual(checked.Input.Coverage.Missing, []string{"missing prerequisite"}) {
					t.Fatal(checked)
				}
			} else if checked.Applicability.Status != fv.RuleNotChecked || checked.Applicability.CheckError != fv.RuleCheckFailed {
				t.Fatal("checker error hidden", checked)
			}
			v, err := r.Verify(context.Background(), answer, req, checked)
			if err != nil || v.ExecutionStatus != NotRun || v.Relation != None {
				t.Fatal(err, v)
			}
			t.Logf("ATT_CHECKER_BOUNDARY mode=%s status=%s check_error=%s coverage=%+v", mode, checked.Applicability.Status, checked.Applicability.CheckError, checked.Input.Coverage)
		})
	}
}

func TestAttentionBoundedRounding(t *testing.T) {
	for _, tc := range []struct {
		a, b   int64
		digits int
		want   string
	}{{2, 1, 8, "35355339/25000000"}, {1, 2, 8, "35355339/50000000"}, {1, 4, 0, "1"}, {1, 16, 0, "0"}, {9, 4, 0, "2"}, {1, 4, 1, "1/2"}, {25, 4, 0, "3"}, {0, 1, 8, "0"}} {
		t.Run(fmt.Sprintf("%d_%d_%d", tc.a, tc.b, tc.digits), func(t *testing.T) {
			// Directly inspect the bounded integer rounding primitive; actual rule
			// cases above independently exercise it with source-bound positive d_k.
			got := roundedRoot(big.NewInt(tc.a), big.NewInt(tc.b), tc.digits).RatString()
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
