package stage56

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeStage56Fix2JSON(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("STAGE56_FIX2_EVIDENCE_DIR")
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

func TestStage56Fix2ReferenceSetsRemainSeparated(t *testing.T) {
	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "scope", AllowedFollowUps: []string{"NEW_TOPIC"},
		ReferenceClaims: []GoldClaim{fixGold("fixed", "fixed error", ScopePublic, VerdictIncorrect)},
	}}}
	report := Evaluate(dataset, []Prediction{{
		CaseID: "scope", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{
			{Quote: "fixed error", ClaimText: "fixed error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
			{Quote: "extra error", ClaimText: "extra error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
		},
	}}, []AdditionalClaimReview{{
		CaseID: "scope", Quote: "extra error", ClaimText: "extra error",
		Scope: ScopePublic, Verdict: VerdictIncorrect, Confirmed: true,
	}})

	if report.Overall.ErrorRecall.Numerator != 1 || report.Overall.ErrorRecall.Denominator != 1 {
		t.Errorf("fixed recall mixed in ExtraTP: %+v", report.Overall.ErrorRecall)
	}
	if report.Overall.ErrorF1.Value == nil || *report.Overall.ErrorF1.Value > 1 {
		t.Errorf("fixed F1 mixed in ExtraTP: %+v", report.Overall.ErrorF1)
	}
	if report.Overall.ConfirmedExtraTP != 1 {
		t.Errorf("ExtraTP=%d want 1", report.Overall.ConfirmedExtraTP)
	}
	if report.Overall.AllResolvedErrorPrecision.Numerator != 2 ||
		report.Overall.AllResolvedErrorPrecision.Denominator != 2 {
		t.Errorf("all-resolved precision=%+v want 2/2", report.Overall.AllResolvedErrorPrecision)
	}

	fake := Evaluate(dataset, []Prediction{{
		CaseID: "scope", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{
			{Quote: "fixed error", ClaimText: "fixed error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
			{Quote: "fake error", ClaimText: "fake error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
		},
	}}, []AdditionalClaimReview{{
		CaseID: "scope", Quote: "fake error", ClaimText: "fake error",
		Scope: ScopePublic, Verdict: VerdictCorrect, Confirmed: true,
	}})
	if fake.Overall.AllResolvedErrorPrecision.Numerator != 1 ||
		fake.Overall.AllResolvedErrorPrecision.Denominator != 2 {
		t.Errorf("confirmed fake accusation did not affect all-resolved precision: %+v",
			fake.Overall.AllResolvedErrorPrecision)
	}

	pending := Evaluate(dataset, []Prediction{{
		CaseID: "scope", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{
			{Quote: "fixed error", ClaimText: "fixed error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
			{Quote: "pending error", ClaimText: "pending error", Domains: []string{"public_technical"}, Verdict: VerdictIncorrect},
		},
	}})
	if pending.Overall.AllResolvedErrorPrecision.Pending != 1 ||
		pending.Overall.AllResolvedErrorPrecision.Complete {
		t.Errorf("pending accusation not exposed: %+v", pending.Overall.AllResolvedErrorPrecision)
	}

	missed := Evaluate(dataset, []Prediction{{
		CaseID: "scope", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
	}})
	if missed.Overall.ErrorRecall.Numerator != 0 || missed.Overall.ErrorRecall.Denominator != 1 ||
		missed.Overall.ErrorF1.Numerator != 0 || missed.Overall.ErrorF1.Denominator != 1 {
		t.Errorf("fixed missed error not FN: recall=%+v f1=%+v",
			missed.Overall.ErrorRecall, missed.Overall.ErrorF1)
	}

	writeStage56Fix2JSON(t, "fix2-a-reference-sets.json", map[string]any{
		"extra_true":        report.Overall,
		"confirmed_fake":    fake.Overall,
		"pending":           pending.Overall,
		"pending_details":   pending.PendingAccusations,
		"missed_fixed":      missed.Overall,
		"reference_metrics": "fixed Gold only",
		"all_resolved":      "fixed Gold plus independently confirmed extras",
	})
}

func TestStage56Fix2FollowUpRequiresAcceptedExecution(t *testing.T) {
	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "status", AllowedFollowUps: []string{"STOP"},
		ReferenceClaims: []GoldClaim{fixGold("current", "claim", ScopePublic, VerdictCorrect)},
	}}}
	followUpResults := map[string]Ratio{}
	for _, status := range []ExecutionStatus{ExecutionFailed, ExecutionCanceled, ExecutionMissing} {
		t.Run(string(status), func(t *testing.T) {
			report := Evaluate(dataset, []Prediction{{
				CaseID: "status", Execution: status, FollowUpStatus: "STOP",
			}})
			if report.FollowUpAppropriateness.Numerator != 0 ||
				report.FollowUpAppropriateness.Denominator != 1 {
				t.Errorf("%s residual STOP scored: %+v", status, report.FollowUpAppropriateness)
			}
			followUpResults[string(status)] = report.FollowUpAppropriateness
		})
	}

	success := Evaluate(dataset, []Prediction{{
		CaseID: "status", Execution: ExecutionOK, FollowUpStatus: "STOP",
	}})
	if success.FollowUpAppropriateness.Numerator != 1 ||
		success.FollowUpAppropriateness.Denominator != 1 {
		t.Errorf("successful STOP rejected: %+v", success.FollowUpAppropriateness)
	}
	followUpResults["ok_stop"] = success.FollowUpAppropriateness

	missingStatus := Evaluate(dataset, []Prediction{{
		CaseID: "status", Execution: ExecutionOK,
	}})
	if missingStatus.FollowUpAppropriateness.Numerator != 0 ||
		missingStatus.FollowUpAppropriateness.Denominator != 1 ||
		missingStatus.MissingFollowUps != 1 {
		t.Errorf("successful execution with missing strategy=%+v", missingStatus.FollowUpAppropriateness)
	}
	followUpResults["ok_missing_status"] = missingStatus.FollowUpAppropriateness

	writeStage56Fix2JSON(t, "fix2-b-followup.json", map[string]any{
		"ratios":                   followUpResults,
		"execution_gated_followup": 3,
		"missing_status_count":     missingStatus.MissingFollowUps,
	})
}

func TestStage56Fix2HistoryRequiresCurrentClaimIdentity(t *testing.T) {
	dataset := Dataset{Cases: []EvaluationCase{{
		CaseID: "history", AllowedFollowUps: []string{"NEW_TOPIC"},
		ReferenceClaims: []GoldClaim{fixGold("current", "correct claim", ScopePublic, VerdictCorrect)},
		History: []HistoryState{{
			PriorErrorID: "B", PriorErrorObligation: "attention denominator",
			Status: "unresolved", ReferenceRelation: "corrected",
		}},
	}}}
	historyResults := map[string]Ratio{}
	for _, tc := range []struct {
		name        string
		status      ExecutionStatus
		claimID     string
		wantCorrect int
	}{
		{"ok_invented", ExecutionOK, "invented", 0},
		{"ok_bound", ExecutionOK, "current", 1},
		{"failed_bound", ExecutionFailed, "current", 0},
		{"canceled_bound", ExecutionCanceled, "current", 0},
		{"missing_bound", ExecutionMissing, "current", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := Evaluate(dataset, []Prediction{{
				CaseID: "history", Execution: tc.status, FollowUpStatus: "NEW_TOPIC",
				HistoricalAssociations: []HistoricalAssociationPrediction{{
					ClaimID: tc.claimID, ErrorID: "B", Obligation: "attention denominator",
					Relation: "corrected", Status: "confirmed",
				}},
				Claims: []ClaimPrediction{{
					ClaimID: "current", Quote: "correct claim", ClaimText: "correct claim",
					Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
				}},
			}})
			if report.Overall.HistoricalCorrectionAccuracy.Numerator != tc.wantCorrect ||
				report.Overall.HistoricalCorrectionAccuracy.Denominator != 1 {
				t.Errorf("%s history=%+v want %d/1",
					tc.name, report.Overall.HistoricalCorrectionAccuracy, tc.wantCorrect)
			}
			historyResults[tc.name] = report.Overall.HistoricalCorrectionAccuracy
		})
	}
	writeStage56Fix2JSON(t, "fix2-c-history.json", historyResults)
}

func TestStage56Fix2ContainmentRequiresUniqueCorrespondence(t *testing.T) {
	left := fixGold("alpha-beta", "alpha beta", ScopePublic, VerdictCorrect)
	right := fixGold("alpha-gamma", "alpha gamma", ScopePublic, VerdictCorrect)
	prediction := []Prediction{{
		CaseID: "ambiguous", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{{
			Quote: "alpha", ClaimText: "alpha",
			Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
		}},
	}}
	ambiguousResults := map[string]Ratio{}
	for name, claims := range map[string][]GoldClaim{
		"left_first":  {left, right},
		"right_first": {right, left},
	} {
		t.Run(name, func(t *testing.T) {
			report := Evaluate(Dataset{Cases: []EvaluationCase{{
				CaseID: "ambiguous", AllowedFollowUps: []string{"NEW_TOPIC"},
				ReferenceClaims: claims,
			}}}, prediction)
			if report.Overall.ClaimRecall.Numerator != 0 {
				t.Errorf("ambiguous containment matched by order: %+v", report.Overall.ClaimRecall)
			}
			ambiguousResults[name] = report.Overall.ClaimRecall
		})
	}

	unique := Evaluate(Dataset{Cases: []EvaluationCase{{
		CaseID: "unique", AllowedFollowUps: []string{"NEW_TOPIC"},
		ReferenceClaims: []GoldClaim{fixGold("unique", "alpha beta", ScopePublic, VerdictCorrect)},
	}}}, []Prediction{{
		CaseID: "unique", Execution: ExecutionOK, FollowUpStatus: "NEW_TOPIC",
		Claims: []ClaimPrediction{{
			Quote: "alpha", ClaimText: "alpha",
			Domains: []string{"public_technical"}, Verdict: VerdictCorrect,
		}},
	}})
	if unique.Overall.ClaimRecall.Numerator != 1 || unique.Overall.ClaimRecall.Denominator != 1 {
		t.Errorf("unique containment rejected: %+v", unique.Overall.ClaimRecall)
	}
	writeStage56Fix2JSON(t, "fix2-d-matching.json", map[string]any{
		"ambiguous": ambiguousResults,
		"unique":    unique.Overall.ClaimRecall,
	})
}
