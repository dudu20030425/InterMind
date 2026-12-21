package evaluation

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func corpusFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	base := filepath.Join("..", "..", "..", "..", "..", "docs", "optimization01", "knowledge", "public", "v1")
	out := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS(base), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(os.DirFS(base), path)
		if err != nil {
			return err
		}
		out[path] = &fstest.MapFile{Data: b}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func editJSON(t *testing.T, files fstest.MapFS, name string, edit func(map[string]any)) {
	t.Helper()
	var v map[string]any
	if json.Unmarshal(files[name].Data, &v) != nil {
		t.Fatal("fixture JSON")
	}
	edit(v)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	files[name] = &fstest.MapFile{Data: b}
}
func rawCase(v map[string]any, i int) map[string]any { return v["cases"].([]any)[i].(map[string]any) }

func TestPublicCorpusReadOnlyCompatibilityAndLabels(t *testing.T) {
	c, err := LoadCorpus(corpusFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	a := c.Audit()
	if a.Documents != 8 || a.Chunks != 67 || a.PendingDocuments != 8 || a.CalibrationCases != 16 || a.HoldoutCases != 16 || a.LabeledPositiveCases != 24 || a.InsufficientEvidenceCases != 8 || a.CompleteSemanticJudgmentCases != 0 {
		t.Fatal(a)
	}
	d := c.Datasets()
	if !d.PendingSources {
		t.Fatal("pending lost")
	}
	for _, cs := range [][]Case{d.Calibration, d.Holdout} {
		for _, row := range cs {
			if row.Complete {
				t.Fatal("exhaustive labels invented")
			}
			if row.FactJudgment == "insufficient_evidence" && len(row.Judgments) != 0 {
				t.Fatal("absence labels invented")
			}
		}
	}
	d.Calibration[0].CaseID = "changed"
	if c.Datasets().Calibration[0].CaseID == "changed" {
		t.Fatal("archive state aliased")
	}
	raw, _ := json.MarshalIndent(a, "", "  ")
	t.Log("PUBLIC_CORPUS_AUDIT=" + string(raw))
	t.Log("Only archive parsing/Build/ValidateBundle and identity comparison ran; no 32-query retrieval experiment, approval, import, model/API or database call")
}

func TestCorpusRejectsInvalidReferencesAndSplits(t *testing.T) {
	for _, name := range []string{"duplicate_in_split", "duplicate_across_splits", "wrong_split", "unknown_source", "unknown_section", "unlisted_document", "hash_mismatch", "compatibility_identity", "pending_changed"} {
		t.Run(name, func(t *testing.T) {
			files := corpusFiles(t)
			switch name {
			case "duplicate_in_split":
				editJSON(t, files, "evaluation/calibration.json", func(v map[string]any) { rawCase(v, 1)["case_id"] = rawCase(v, 0)["case_id"] })
			case "duplicate_across_splits":
				var c map[string]any
				_ = json.Unmarshal(files["evaluation/calibration.json"].Data, &c)
				id := rawCase(c, 0)["case_id"]
				editJSON(t, files, "evaluation/holdout.json", func(v map[string]any) { rawCase(v, 0)["case_id"] = id })
			case "wrong_split":
				editJSON(t, files, "evaluation/calibration.json", func(v map[string]any) { v["split"] = "holdout" })
			case "unknown_source":
				editJSON(t, files, "evaluation/calibration.json", func(v map[string]any) {
					rawCase(v, 0)["expected_sources"].([]any)[0].(map[string]any)["source_id"] = "unknown"
				})
			case "unknown_section":
				editJSON(t, files, "evaluation/calibration.json", func(v map[string]any) {
					rawCase(v, 0)["expected_sources"].([]any)[0].(map[string]any)["sections"] = []string{"nonexistent section"}
				})
			case "unlisted_document":
				editJSON(t, files, "manifest.json", func(v map[string]any) {
					v["documents"].([]any)[0].(map[string]any)["markdown_path"] = "evaluation/calibration.json"
				})
			case "hash_mismatch":
				files["documents/lora.md"] = &fstest.MapFile{Data: []byte("changed")}
			case "compatibility_identity":
				editJSON(t, files, "compatibility/check_results.json", func(v map[string]any) {
					v["bundles"].([]any)[0].(map[string]any)["document"].(map[string]any)["version_id"] = "changed"
				})
			case "pending_changed":
				editJSON(t, files, "manifest.json", func(v map[string]any) {
					v["documents"].([]any)[0].(map[string]any)["source"].(map[string]any)["approval_status"] = "approved"
				})
			}
			if _, err := LoadCorpus(files); err == nil {
				t.Fatal("bad archive accepted")
			}
		})
	}
}

func TestIncompleteLabelsRemainUnknown(t *testing.T) {
	files := corpusFiles(t)
	editJSON(t, files, "evaluation/calibration.json", func(v map[string]any) {
		c := rawCase(v, 0)
		delete(c, "expected_sources")
		delete(c, "sufficient_relevant_evidence")
		delete(c, "expected_fact_judgment")
	})
	c, err := LoadCorpus(files)
	if err != nil {
		t.Fatal(err)
	}
	row := c.Datasets().Calibration[0]
	if row.Complete || row.SufficientEvidence != nil || len(row.Judgments) != 0 {
		t.Fatal("unknown labels were inferred", row)
	}
	if c.Audit().LabeledPositiveCases != 23 {
		t.Fatal("positive coverage audit")
	}
}
