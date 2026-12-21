package stage56

import (
	"os"
	"path/filepath"
	"testing"
)

func readStage56(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../../../docs/optimization02", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestStage56FixedDatasetCoverage(t *testing.T) {
	dataset, err := DecodeDataset(readStage56(t, "stage5.6-evaluation-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Cases) != 21 {
		t.Fatalf("cases=%d", len(dataset.Cases))
	}
	scopes := map[ClaimScope]int{}
	verdicts := map[Verdict]int{}
	for _, item := range dataset.Cases {
		for _, claim := range item.ReferenceClaims {
			scopes[claim.Scope]++
			verdicts[claim.ReferenceVerdict]++
		}
	}
	if scopes[ScopePublic] == 0 || scopes[ScopePrivate] == 0 || scopes[ScopeMixed] == 0 ||
		verdicts[VerdictCorrect] == 0 || verdicts[VerdictIncorrect] == 0 ||
		verdicts[VerdictInsufficient] == 0 || verdicts[VerdictConflict] == 0 ||
		verdicts[VerdictUnknown] == 0 || verdicts[VerdictNotVerified] == 0 {
		t.Fatalf("coverage scopes=%+v verdicts=%+v", scopes, verdicts)
	}
	for _, item := range dataset.Cases {
		if item.LabelStatus == "" {
			t.Fatalf("unlabeled case %s", item.CaseID)
		}
	}
}

func TestStage56ComparisonProtocol(t *testing.T) {
	config, err := DecodeComparison(readStage56(t, "stage5.6-comparison-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Groups) != 3 || len(config.EvaluationLayers) != 3 {
		t.Fatalf("comparison=%+v", config)
	}
	status := map[string]string{}
	for _, group := range config.Groups {
		status[group.ID] = group.OfflineStatus
	}
	if status["A"] != "AVAILABLE_PUBLIC_ONLY" ||
		status["B"] != "BLOCKED_EXTERNAL_MODEL_AND_RETRIEVAL" ||
		status["C"] != "AVAILABLE_FIXTURE_CLOSURE" {
		t.Fatalf("status=%+v", status)
	}
}
