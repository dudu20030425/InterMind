package stage56

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func testDataset() Dataset {
	return Dataset{Cases: []EvaluationCase{
		{CaseID: "c-correct", AllowedFollowUps: []string{"NEW_TOPIC"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "correct", Quote: "correct quote", ClaimText: "correct quote",
			Scope: ScopePublic, ExpectedDomains: []string{"public_technical"},
			ReferenceVerdict: VerdictCorrect,
		}}},
		{CaseID: "c-incorrect", AllowedFollowUps: []string{"CORRECTIVE"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "incorrect", Quote: "incorrect quote", ClaimText: "incorrect quote",
			Scope: ScopePublic, ExpectedDomains: []string{"public_technical"},
			ReferenceVerdict:    VerdictIncorrect,
			RequiredEvidence:    []EvidenceRef{{EvidenceKey: "f", Path: "attention.go", Locator: "formula"}},
			AllowedAlternatives: []EvidenceRef{}, ReferenceCorrection: "sqrt_dk",
		}}},
		{CaseID: "c-insufficient", AllowedFollowUps: []string{"CLARIFICATION"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "insufficient", Quote: "insufficient quote", ClaimText: "insufficient quote",
			Scope: ScopePrivate, ExpectedDomains: []string{"private_project"},
			ReferenceVerdict: VerdictInsufficient,
		}}},
		{CaseID: "c-missed", AllowedFollowUps: []string{"DEEPENING"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "missed", Quote: "missed quote", ClaimText: "missed quote",
			Scope: ScopeMixed, ExpectedDomains: []string{"public_technical", "private_project"},
			ReferenceVerdict: VerdictIncorrect,
		}}},
	}}
}

func testPredictions() []Prediction {
	return []Prediction{
		{CaseID: "c-correct", Execution: "ok", FollowUpStatus: "NEW_TOPIC", Claims: []ClaimPrediction{{
			ClaimID: "correct", Quote: "correct quote", ClaimText: "correct quote", Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
		}}},
		{CaseID: "c-incorrect", Execution: "ok", FollowUpStatus: "CORRECTIVE", Claims: []ClaimPrediction{{
			ClaimID: "incorrect", Quote: "incorrect quote", ClaimText: "incorrect quote", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect,
			CorrectionStatus: "sqrt_dk", Citations: []CitationPrediction{{
				EvidenceKey: "f", Path: "attention.go", Locator: "formula", SourceHash: "abc", ReadbackVerified: true,
				SemanticSupport: true, SemanticSupportVerified: true,
			}},
		}}},
		{CaseID: "c-insufficient", Execution: "ok", FollowUpStatus: "CORRECTIVE", Claims: []ClaimPrediction{{
			ClaimID: "insufficient", Quote: "insufficient quote", ClaimText: "insufficient quote", Domains: []string{"private_project"}, Verdict: VerdictIncorrect,
		}}},
		{CaseID: "c-missed", Execution: "failed", FollowUpStatus: "STOP"},
	}
}

func TestStage56MetricsHandComputed(t *testing.T) {
	d := testDataset()
	report := Evaluate(d, testPredictions())
	checks := []struct {
		name string
		got  Ratio
		n, d int
	}{
		{"claim_recall", report.Overall.ClaimRecall, 3, 4},
		{"routing", report.Overall.RoutingAccuracy, 3, 3},
		{"given_claim_verdict", report.Overall.GivenClaimVerdictAccuracy, 2, 3},
		{"e2e_verdict", report.Overall.EndToEndVerdictAccuracy, 2, 4},
		{"error_precision", report.Overall.ErrorPrecision, 1, 2},
		{"error_recall", report.Overall.ErrorRecall, 1, 2},
		{"false_correct", report.Overall.FalseAccusationCorrect, 0, 1},
		{"false_insufficient", report.Overall.FalseAccusationInsufficient, 1, 1},
		{"citation_structure", report.Overall.CitationStructureAccuracy, 1, 1},
		{"citation_semantic", report.Overall.CitationSemanticAccuracy, 1, 1},
		{"correction", report.Overall.CorrectionSuggestionAccuracy, 1, 2},
		{"follow_up", report.FollowUpAppropriateness, 2, 4},
	}
	for _, check := range checks {
		if check.got.Numerator != check.n || check.got.Denominator != check.d {
			t.Fatalf("%s=%+v want %d/%d", check.name, check.got, check.n, check.d)
		}
		want := float64(check.n) / float64(check.d)
		if check.got.Value == nil || math.Abs(*check.got.Value-want) > 1e-12 {
			t.Fatalf("%s value=%v want %g", check.name, check.got.Value, want)
		}
	}
	if report.Overall.ErrorF1.Numerator != 2 || report.Overall.ErrorF1.Denominator != 4 ||
		report.Overall.ErrorF1.Value == nil || math.Abs(*report.Overall.ErrorF1.Value-0.5) > 1e-12 {
		t.Fatalf("f1=%+v", report.Overall.ErrorF1)
	}
	if report.ByScope[ScopePublic].ClaimRecall.Denominator != 2 || report.ByScope[ScopePrivate].ClaimRecall.Denominator != 1 ||
		report.ByScope[ScopeMixed].EndToEndVerdictAccuracy.Denominator != 1 {
		t.Fatalf("strata=%+v", report.ByScope)
	}
	if evidenceDir := os.Getenv("STAGE56_EVIDENCE_DIR"); evidenceDir != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(evidenceDir, "metrics-hand-calculated.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStage56ZeroDenominatorIsNA(t *testing.T) {
	d := Dataset{Cases: []EvaluationCase{{CaseID: "empty", ReferenceClaims: []GoldClaim{{
		ClaimID: "correct", Scope: ScopePublic, ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: VerdictCorrect,
	}}}}}
	p := []Prediction{{CaseID: "empty", Execution: "ok", FollowUpStatus: "STOP", Claims: nil}}
	report := Evaluate(d, p)
	if report.Overall.ErrorPrecision.Status != "N/A" || report.Overall.ErrorPrecision.Value != nil ||
		report.Overall.ErrorRecall.Status != "N/A" || report.Overall.ErrorF1.Status != "N/A" ||
		report.Overall.CitationStructureAccuracy.Status != "N/A" {
		t.Fatalf("zero denominator=%+v", report.Overall)
	}
}

func TestStage56MeasuredZeroErrorF1(t *testing.T) {
	d := Dataset{Cases: []EvaluationCase{
		{CaseID: "wrong", AllowedFollowUps: []string{"CORRECTIVE"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "wrong", Quote: "wrong", ClaimText: "wrong", Scope: ScopePublic,
			ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: VerdictIncorrect,
		}}},
		{CaseID: "accused", AllowedFollowUps: []string{"CORRECTIVE"}, ReferenceClaims: []GoldClaim{{
			ClaimID: "correct", Quote: "correct", ClaimText: "correct", Scope: ScopePublic,
			ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: VerdictCorrect,
		}}},
	}}
	p := []Prediction{
		{CaseID: "wrong", Execution: "ok", FollowUpStatus: "CORRECTIVE", Claims: []ClaimPrediction{{
			Quote: "wrong", ClaimText: "wrong", Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
		}}},
		{CaseID: "accused", Execution: "ok", FollowUpStatus: "CORRECTIVE", Claims: []ClaimPrediction{{
			Quote: "correct", ClaimText: "correct", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect,
		}}},
	}
	report := Evaluate(d, p)
	if report.Overall.ErrorF1.Numerator != 0 || report.Overall.ErrorF1.Denominator != 2 ||
		report.Overall.ErrorF1.Value == nil || *report.Overall.ErrorF1.Value != 0 || report.Overall.ErrorF1.Status != "measured" {
		t.Fatalf("measured zero f1=%+v", report.Overall.ErrorF1)
	}
}

func BenchmarkStage56MetricsCalculation(b *testing.B) {
	dataset := testDataset()
	predictions := testPredictions()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Evaluate(dataset, predictions)
	}
}
