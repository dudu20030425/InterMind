package stage56

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func fixGold(id, quote string, scope ClaimScope, verdict Verdict) GoldClaim {
	return GoldClaim{
		ClaimID: id, Quote: quote, ClaimText: quote, Scope: scope,
		ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: verdict,
	}
}

func writeStage56FixJSON(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("STAGE56_EVIDENCE_DIR")
	if dir == "" {
		return
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStage56FixClaimMatchingAndPendingAccusations(t *testing.T) {
	empty := Dataset{Cases: []EvaluationCase{{
		CaseID: "empty", AllowedFollowUps: []string{"NEW_TOPIC"},
		ReferenceClaims: []GoldClaim{fixGold("gold", "actual quote", ScopePublic, VerdictCorrect)},
	}}}
	emptyReport := Evaluate(empty, []Prediction{{
		CaseID: "empty", Execution: "ok", FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{{Verdict: VerdictCorrect}},
	}})
	if emptyReport.Overall.ClaimRecall.Numerator != 0 {
		t.Fatalf("empty prediction matched: %+v", emptyReport.Overall.ClaimRecall)
	}

	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "compete", AllowedFollowUps: []string{"CORRECTIVE"},
		ReferenceClaims: []GoldClaim{
			fixGold("long", "alpha beta", ScopePublic, VerdictIncorrect),
			fixGold("short", "alpha", ScopePublic, VerdictCorrect),
		},
	}}}
	report := Evaluate(dataset, []Prediction{{
		CaseID: "compete", Execution: "ok", FollowUpStatus: "CORRECTIVE",
		Claims: []ClaimPrediction{
			{Quote: "alpha", ClaimText: "alpha", Domains: []string{"public_technical"}, Verdict: VerdictCorrect},
			{Quote: "alpha beta extra", ClaimText: "alpha beta extra", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
			{Quote: "fabricated error", ClaimText: "fabricated error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
		},
	}})
	if report.Overall.ClaimRecall.Numerator != 2 {
		t.Fatalf("exact match did not win claim allocation: %+v", report.Overall.ClaimRecall)
	}
	pending := reflect.ValueOf(report.Overall).FieldByName("PendingAccusations")
	if !pending.IsValid() || pending.Int() == 0 {
		t.Fatal("unmatched incorrect prediction is not visible as pending")
	}
	if report.Overall.AllResolvedErrorPrecision.Complete {
		t.Fatal("resolved precision claimed complete while extra accusation is pending")
	}
	confirmed := Evaluate(dataset, []Prediction{{
		CaseID: "compete", Execution: "ok", FollowUpStatus: "CORRECTIVE",
		Claims: []ClaimPrediction{
			{Quote: "alpha", ClaimText: "alpha", Domains: []string{"public_technical"}, Verdict: VerdictCorrect},
			{Quote: "alpha beta extra", ClaimText: "alpha beta extra", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
			{Quote: "fabricated error", ClaimText: "fabricated error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
		},
	}}, []AdditionalClaimReview{{
		CaseID: "compete", Quote: "fabricated error", ClaimText: "fabricated error",
		Scope: ScopePublic, Verdict: VerdictCorrect, Confirmed: true, Reviewer: "fixture-review",
	}})
	if confirmed.Overall.AllResolvedErrorPrecision.Numerator != 1 || confirmed.Overall.AllResolvedErrorPrecision.Denominator != 2 ||
		!confirmed.Overall.AllResolvedErrorPrecision.Complete {
		t.Fatalf("confirmed extra accusation did not become FP: %+v", confirmed.Overall.AllResolvedErrorPrecision)
	}
	writeStage56FixJSON(t, "fix-a-matching.json", map[string]any{
		"empty_prediction_claim_recall":  emptyReport.Overall.ClaimRecall,
		"exact_competition_claim_recall": report.Overall.ClaimRecall,
		"pending_report":                 report.Overall.AllResolvedErrorPrecision,
		"pending_accusations":            report.PendingAccusations,
		"confirmed_extra_precision":      confirmed.Overall.AllResolvedErrorPrecision,
	})
}

func TestStage56FixExecutionAndFollowUpApplicability(t *testing.T) {
	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "failed", AllowedFollowUps: []string{"STOP"},
		ReferenceClaims: []GoldClaim{fixGold("gold", "claim", ScopePublic, VerdictCorrect)},
	}}}
	report := Evaluate(dataset, []Prediction{{
		CaseID: "failed", Execution: "failed", Claims: []ClaimPrediction{{
			Quote: "claim", ClaimText: "claim", Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
		}},
	}})
	if report.Overall.EndToEndVerdictAccuracy.Numerator != 0 {
		t.Fatalf("failed prediction residual claim scored: %+v", report.Overall.EndToEndVerdictAccuracy)
	}
	if report.FollowUpAppropriateness.Numerator != 0 || report.FollowUpAppropriateness.Denominator != 1 ||
		report.ExecutionGatedFollowUps != 1 {
		t.Fatalf("missing follow-up inferred STOP: %+v", report.FollowUpAppropriateness)
	}

	canceled := Evaluate(dataset, []Prediction{{
		CaseID: "failed", Execution: "canceled", FollowUpStatus: "STOP",
		Claims: []ClaimPrediction{{Quote: "claim", ClaimText: "claim", Domains: []string{"public_technical"}, Verdict: VerdictCorrect}},
	}})
	if canceled.Overall.EndToEndVerdictAccuracy.Numerator != 0 {
		t.Fatalf("canceled prediction residual claim scored: %+v", canceled.Overall.EndToEndVerdictAccuracy)
	}
	explicitStop := Evaluate(dataset, []Prediction{{
		CaseID: "failed", Execution: "ok", FollowUpStatus: "STOP",
		Claims: []ClaimPrediction{{Quote: "claim", ClaimText: "claim", Domains: []string{"public_technical"}, Verdict: VerdictCorrect}},
	}})
	if explicitStop.FollowUpAppropriateness.Numerator != 1 || explicitStop.FollowUpAppropriateness.Denominator != 1 {
		t.Fatalf("explicit STOP rejected: %+v", explicitStop.FollowUpAppropriateness)
	}

	runner := PlainRAGRunner{
		Retrieve: func(context.Context, string, ClaimScope) ([]SourceContext, error) { return nil, nil },
		Judge:    fixtureRAGJudge{},
	}
	out := runner.Run(context.Background(), EvaluationCase{CaseID: "b", Question: "q", CandidateAnswer: "a"})
	if out.FollowUpStatus != "" || out.FollowUpCapability != FollowUpUnsupported {
		t.Fatalf("plain rag fabricated STOP: %+v", out)
	}
	bReport := Evaluate(Dataset{Cases: []EvaluationCase{{
		CaseID: "b", AllowedFollowUps: []string{"STOP"},
	}}}, []Prediction{out})
	if bReport.FollowUpAppropriateness.Denominator != 0 || bReport.UnsupportedFollowUps != 1 ||
		bReport.FollowUpAppropriateness.Status != "N/A" {
		t.Fatalf("unsupported follow-up was scored: %+v", bReport)
	}
	writeStage56FixJSON(t, "fix-b-execution-followup.json", map[string]any{
		"failed": report, "canceled": canceled, "explicit_stop": explicitStop,
		"plain_rag_follow_up": out.FollowUpCapability, "plain_rag_metric": bReport.FollowUpAppropriateness,
	})
}

func TestStage56FixHistoricalCorrectionMetricExists(t *testing.T) {
	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "history", AllowedFollowUps: []string{"NEW_TOPIC"},
		ReferenceClaims: []GoldClaim{fixGold("current", "correct claim", ScopePublic, VerdictCorrect)},
		History: []HistoryState{{
			PriorErrorID: "B", PriorErrorObligation: "attention denominator",
			Status: "unresolved", ReferenceRelation: "corrected",
		}},
	}}}
	correct := []HistoricalAssociationPrediction{{
		ClaimID: "current", ErrorID: "B", Obligation: "attention denominator",
		Relation: "corrected", Status: "confirmed",
	}}
	historyResults := map[string]any{}
	for _, tc := range []struct {
		name        string
		association []HistoricalAssociationPrediction
		want        int
	}{
		{"correct_target", correct, 1},
		{"wrong_target", []HistoricalAssociationPrediction{{
			ClaimID: "current", ErrorID: "A", Obligation: "attention denominator",
			Relation: "corrected", Status: "confirmed",
		}}, 0},
		{"missing_relation", nil, 0},
	} {
		report := Evaluate(dataset, []Prediction{{
			CaseID: "history", Execution: "ok", FollowUpStatus: "NEW_TOPIC",
			HistoricalAssociations: tc.association,
			Claims: []ClaimPrediction{{
				ClaimID: "current", Quote: "correct claim", ClaimText: "correct claim",
				Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
			}},
		}})
		if report.Overall.HistoricalCorrectionAccuracy.Numerator != tc.want ||
			report.Overall.HistoricalCorrectionAccuracy.Denominator != 1 {
			t.Fatalf("%s history=%+v", tc.name, report.Overall.HistoricalCorrectionAccuracy)
		}
		historyResults[tc.name] = report.Overall.HistoricalCorrectionAccuracy
	}

	suggestionDataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "suggestion", AllowedFollowUps: []string{"CORRECTIVE"},
		ReferenceClaims: []GoldClaim{{
			ClaimID: "wrong", Quote: "wrong", ClaimText: "wrong", Scope: ScopePublic,
			ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: VerdictIncorrect,
			ReferenceCorrection: "sqrt_dk",
		}},
		History: []HistoryState{{
			PriorErrorID: "", PriorErrorObligation: "", Status: "published",
			ReferenceRelation: "basis_reuse",
		}},
	}}}
	suggestion := Evaluate(suggestionDataset, []Prediction{{
		CaseID: "suggestion", Execution: "ok", FollowUpStatus: "CORRECTIVE",
		Claims: []ClaimPrediction{{
			Quote: "wrong", ClaimText: "wrong", Domains: []string{"public_technical"},
			Verdict: VerdictIncorrect, CorrectionStatus: "sqrt_dk",
		}},
	}})
	if suggestion.Overall.CorrectionSuggestionAccuracy.Numerator != 1 ||
		suggestion.Overall.CorrectionSuggestionAccuracy.Denominator != 1 ||
		suggestion.Overall.HistoricalCorrectionAccuracy.Denominator != 0 {
		t.Fatalf("suggestion/history metrics mixed: %+v/%+v",
			suggestion.Overall.CorrectionSuggestionAccuracy, suggestion.Overall.HistoricalCorrectionAccuracy)
	}
	writeStage56FixJSON(t, "fix-c-historical-correction.json", map[string]any{
		"history":                         historyResults,
		"suggestion_accuracy":             suggestion.Overall.CorrectionSuggestionAccuracy,
		"basis_reuse_history_denominator": suggestion.Overall.HistoricalCorrectionAccuracy.Denominator,
	})
}

func TestStage56FixPlainRAGRejectsUnknownCitation(t *testing.T) {
	runner := PlainRAGRunner{
		Retrieve: func(context.Context, string, ClaimScope) ([]SourceContext, error) {
			return []SourceContext{{
				EvidenceKey: "known", Path: "real.go", Locator: "real", SourceHash: "real-hash", ReadbackVerified: true,
			}}, nil
		},
		Judge: unknownCitationJudge{},
	}
	out := runner.Run(context.Background(), EvaluationCase{CaseID: "citation", Question: "q", CandidateAnswer: "a"})
	if len(out.Claims) != 1 || len(out.Claims[0].Citations) != 2 {
		t.Fatalf("citations=%+v", out)
	}
	fake := out.Claims[0].Citations[1]
	if fake.Path != "" || fake.Locator != "" || fake.SourceHash != "" || fake.ReadbackVerified {
		t.Fatalf("unknown citation trusted model fields: %+v", fake)
	}
	citationDataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "citation", AllowedFollowUps: []string{"STOP"},
		ReferenceClaims: []GoldClaim{{
			ClaimID: "claim", Quote: "claim", ClaimText: "claim", Scope: ScopePublic,
			ExpectedDomains: []string{"public_technical"}, ReferenceVerdict: VerdictCorrect,
			RequiredEvidence: []EvidenceRef{
				{EvidenceKey: "known", Path: "real.go", Locator: "real"},
				{EvidenceKey: "missing", Path: "fake.go", Locator: "fake"},
			},
			AllowedAlternatives: []EvidenceRef{},
		}},
	}}}
	report := Evaluate(citationDataset, []Prediction{out})
	if report.Overall.CitationStructureAccuracy.Numerator != 1 ||
		report.Overall.CitationStructureAccuracy.Denominator != 2 {
		t.Fatalf("unknown citation counted valid: %+v", report.Overall.CitationStructureAccuracy)
	}

	noReadbackRunner := PlainRAGRunner{
		Retrieve: func(context.Context, string, ClaimScope) ([]SourceContext, error) {
			return []SourceContext{{EvidenceKey: "known", Path: "real.go", Locator: "real", SourceHash: "hash"}}, nil
		},
		Judge: fixtureRAGJudge{},
	}
	noReadback := noReadbackRunner.Run(context.Background(), EvaluationCase{CaseID: "readback", Question: "q", CandidateAnswer: "a"})
	if noReadback.Claims[0].Citations[0].ReadbackVerified {
		t.Fatal("model claim promoted unverified readback")
	}
	writeStage56FixJSON(t, "fix-d-citations.json", map[string]any{
		"unknown_citation":          fake,
		"structure_accuracy":        report.Overall.CitationStructureAccuracy,
		"known_unreadable_citation": noReadback.Claims[0].Citations[0],
	})
}

type unknownCitationJudge struct{}

func (unknownCitationJudge) Judge(context.Context, DirectRAGInput) ([]ClaimPrediction, error) {
	return []ClaimPrediction{{
		Quote: "claim", ClaimText: "claim", Verdict: VerdictCorrect,
		Citations: []CitationPrediction{
			{EvidenceKey: "known", SemanticSupport: true},
			{EvidenceKey: "missing", Path: "fake.go", Locator: "fake", SourceHash: "fake-hash", ReadbackVerified: true, SemanticSupport: true},
		},
	}}, nil
}
