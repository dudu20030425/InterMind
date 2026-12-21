package stage46

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func readStage46(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../../../docs/optimization02", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestStage46BlindTemplateAndFreezeManifest(t *testing.T) {
	var blind struct {
		Status        string   `json:"status"`
		VisibleFields []string `json:"visible_fields"`
		HiddenFields  []string `json:"hidden_fields"`
		Items         []any    `json:"items"`
	}
	if err := json.Unmarshal(readStage46(t, "stage4.6-blind-review-template.json"), &blind); err != nil {
		t.Fatal(err)
	}
	if len(blind.Items) != 0 || len(blind.HiddenFields) == 0 {
		t.Fatalf("blind template=%+v", blind)
	}
	for _, visible := range blind.VisibleFields {
		if visible == "group" || visible == "retrieval_method" || visible == "assessment_points" {
			t.Fatalf("blind field leaks metadata: %s", visible)
		}
	}
	var freeze struct {
		Files []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(readStage46(t, "stage4.6-freeze-manifest.json"), &freeze); err != nil {
		t.Fatal(err)
	}
	if len(freeze.Files) < 7 {
		t.Fatal("freeze manifest incomplete")
	}
	for _, item := range freeze.Files {
		raw, err := os.ReadFile(filepath.Join("../../../..", item.Path))
		if err != nil {
			t.Fatal(err)
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(raw))
		if hash != item.SHA256 {
			t.Fatalf("frozen hash drift: %s", item.Path)
		}
	}
}

func TestStage46DatasetAndComparisonAreFrozenAndComplete(t *testing.T) {
	dataset, err := DecodeDataset(readStage46(t, "stage4.6-evaluation-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range dataset.SourceSnapshot.Files {
		if _, err := os.Stat(filepath.Join("../../../..", path)); err != nil {
			t.Fatalf("reference source unavailable: %s: %v", path, err)
		}
	}
	config, err := DecodeComparisonConfig(readStage46(t, "stage4.6-comparison-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Cases) != 30 || config.CaseCount != 30 || config.NormalGenerationOpportunities != 120 {
		t.Fatalf("dataset/config counts: %d/%d/%d", len(dataset.Cases), config.CaseCount, config.NormalGenerationOpportunities)
	}
}

func TestStage46MetricsUseFrozenDenominatorsAndNA(t *testing.T) {
	stats := CohortStats{
		GroupID: "C", NormalOpportunities: 30, ValidGenerated: 28, ValidPublished: 25,
		GenerationFailures: 2, Rewrites: 3, Degraded: 4, ProjectOpportunities: 28,
		GenericProjectQuestions: 7, TrivialCodeMemoryQuestions: 2,
	}
	metrics := Calculate(stats)
	if metrics.ValidPublicationRate.Denominator != 30 || metrics.TDR.Denominator != 25 ||
		metrics.GQR.Denominator != 28 || metrics.GenerationFailureRate.Percent == nil {
		t.Fatalf("metrics=%+v", metrics)
	}
	empty := Calculate(CohortStats{GroupID: "A"})
	for _, ratio := range []Ratio{empty.ValidPublicationRate, empty.TDR, empty.GQR} {
		if ratio.Status != "N/A" || ratio.Percent != nil {
			t.Fatalf("zero denominator=%+v", ratio)
		}
	}
}
