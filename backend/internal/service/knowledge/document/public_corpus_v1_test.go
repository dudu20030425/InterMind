package document_test

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// This test is an offline consumer of the eight pending corpus documents.
// It never constructs an indexing service, approval, generation or client.
func TestPublicCorpusV1Compatibility(t *testing.T) {
	base := filepath.Join("..", "..", "..", "..", "..", "docs", "optimization01", "knowledge", "public", "v1")
	var manifest struct {
		Status          string   `json:"status"`
		IngestAllowlist []string `json:"ingest_allowlist"`
		Documents       []struct {
			document.BuildInput
			MarkdownPath         string   `json:"markdown_path"`
			RawSHA256            string   `json:"raw_sha256"`
			SemanticUnitSections []string `json:"semantic_unit_sections"`
		} `json:"documents"`
	}
	data, err := os.ReadFile(filepath.Join(base, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Status != "pending" || len(manifest.Documents) != 8 || len(manifest.IngestAllowlist) != 8 {
		t.Fatal("expected exactly eight pending candidates")
	}
	seen := map[string]bool{}
	for i, entry := range manifest.Documents {
		t.Run(entry.Source.SourceID, func(t *testing.T) {
			if seen[entry.Source.SourceID] {
				t.Fatal("duplicate source identity")
			}
			seen[entry.Source.SourceID] = true
			if manifest.IngestAllowlist[i] != entry.MarkdownPath || !strings.HasPrefix(entry.MarkdownPath, "documents/") || strings.Contains(entry.MarkdownPath, "..") {
				t.Fatal("document must be in the explicit ingestion allowlist")
			}
			if entry.Source.Scope != (domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "optimization01-public-tech"}) || entry.Source.Authority != domain.AuthorityCuratedSecondary || entry.Source.ApprovalStatus != domain.ApprovalPending || entry.Revision != "corpus-v1-rev1" {
				t.Fatal("unexpected scope, authority, approval or revision")
			}
			if entry.Source.Validate() != nil || entry.Source.ValidateForEvidence() == nil {
				t.Fatal("pending source must be structurally valid but ineligible for evidence")
			}
			if entry.Format != chunking.Markdown || entry.Options != (chunking.Options{TargetBytes: 1024, MaxBytes: 4096}) {
				t.Fatal("unexpected compatibility parameters")
			}
			isGo := strings.Contains(entry.MarkdownPath, "/go_")
			if isGo {
				if entry.TechnicalApplicability.Status != domain.ApplicabilityKnown || !reflect.DeepEqual(entry.TechnicalApplicability.Versions, []string{"Go 1.24.10 (language Go 1.24)"}) {
					t.Fatal("Go applicability must match the verified tag")
				}
			} else if entry.TechnicalApplicability.Status != domain.ApplicabilityUnknown || len(entry.TechnicalApplicability.Versions) != 0 {
				t.Fatal("unverified software applicability must remain unknown")
			}
			text, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(entry.MarkdownPath)))
			if err != nil {
				t.Fatal(err)
			}
			if !utf8.Valid(text) || corpusHash(text) != entry.RawSHA256 {
				t.Fatal("UTF-8/archive hash mismatch")
			}
			in := entry.BuildInput
			in.Text = string(text)
			split, err := chunking.Split(in.Text, in.Format, in.Options)
			if err != nil {
				t.Fatal(err)
			}
			if split.NormalizedText != in.Text {
				t.Fatal("archive must already be normalized")
			}
			bundle, err := document.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := document.ValidateBundle(bundle); err != nil {
				t.Fatal(err)
			}
			again, err := document.Build(in)
			if err != nil || !reflect.DeepEqual(bundle, again) {
				t.Fatal("non-deterministic bundle")
			}
			if bundle.Source.ApprovalStatus != domain.ApprovalPending || bundle.Source.ValidateForEvidence() == nil {
				t.Fatal("building must not grant evidence eligibility")
			}
			if string(bundle.Document.DocumentID) != corpusID("document-v1", "public_technical", "optimization01-public-tech", "0", "", entry.Source.SourceID) || string(bundle.Document.ContentHash) != corpusHash(text) || string(bundle.Document.VersionID) != corpusID("version-v1", string(bundle.Document.DocumentID), entry.Revision, corpusHash(text)) {
				t.Fatal("identity does not match the declared v1 protocol")
			}
			if len(split.Segments) != len(bundle.Chunks) {
				t.Fatal("split/build chunk count mismatch")
			}
			for j, c := range bundle.Chunks {
				s := split.Segments[j]
				if len(c.Content) > 4096 || c.ValidateFor(bundle.Document) != nil || c.Content != s.Content || c.Content != bundle.NormalizedText[c.Locator.StartByte:c.Locator.EndByte] || c.Locator.Section != s.Section {
					t.Fatal("invalid chunk content, length, hash, binding or locator")
				}
				if string(c.ChunkID) != corpusID("chunk-v1", string(bundle.Document.VersionID), bundle.SplitterVersion, strconv.Itoa(j), corpusHash([]byte(c.Content))) {
					t.Fatal("chunk identity protocol mismatch")
				}
				if strings.Count(c.Content, "\n$$\n")%2 != 0 || strings.Count(c.Content, "```")%2 != 0 {
					t.Fatal("split math/code delimiter pair")
				}
			}
			// Whole technical sections, not just formula delimiters, must survive
			// in one chunk, retaining definitions, assumptions and corrections.
			for _, heading := range entry.SemanticUnitSections {
				marker := "## " + heading + "\n\n"
				start := strings.Index(in.Text, marker)
				if start < 0 {
					t.Fatalf("missing semantic unit %s", heading)
				}
				end := strings.Index(in.Text[start+len(marker):], "\n## ")
				unit := in.Text[start:]
				if end >= 0 {
					unit = in.Text[start : start+len(marker)+end]
				}
				unit = strings.TrimSpace(unit)
				found := 0
				for _, c := range bundle.Chunks {
					if strings.Contains(c.Content, unit) {
						found++
					}
				}
				if found != 1 {
					t.Fatalf("semantic unit %q was split or duplicated", heading)
				}
			}
			encoded, err := json.Marshal(bundle)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("PUBLIC_CORPUS_BUNDLE=%s", encoded)
			t.Logf("SUMMARY source=%s bytes=%d chunks=%d complete_units=%d pending_evidence_rejected=true", entry.Source.SourceID, len(text), len(bundle.Chunks), len(entry.SemanticUnitSections))
		})
	}
}

func corpusHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Corpus identity fields have no controls or HTML characters, so ordinary
// compact JSON equals CanonicalEncode-v1 for these independently checked IDs.
func corpusID(fields ...string) string { b, _ := json.Marshal(fields); return corpusHash(b) }
