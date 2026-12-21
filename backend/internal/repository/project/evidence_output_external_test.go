package project_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func evidenceOutputDir(t *testing.T, envName string) string {
	t.Helper()
	dir := t.TempDir()
	if configured := os.Getenv(envName); configured != "" {
		dir = configured
		if !filepath.IsAbs(dir) {
			dir = filepath.Join("../../../../", dir)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeJSONEvidence(t *testing.T, dir, name string, value any) {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeEvidenceBytes(t, dir, name, raw)
}

func writeEvidenceBytes(t *testing.T, dir, name string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
}
