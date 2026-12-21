package knowledge

import (
	"math"
	"strings"
	"testing"
)

func TestDocumentVersion(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*DocumentVersion)
		valid  bool
	}{
		{"valid", func(*DocumentVersion) {}, true},
		{"known_applicability", func(d *DocumentVersion) {
			d.TechnicalApplicability = TechnicalApplicability{ApplicabilityKnown, []string{"Go 1.24 / API v1"}}
		}, true},
		{"scope", func(d *DocumentVersion) { d.Scope.Type = "invalid" }, false},
		{"source_id", func(d *DocumentVersion) { d.SourceID = " " }, false},
		{"document_id", func(d *DocumentVersion) { d.DocumentID = "bad" }, false},
		{"version_id", func(d *DocumentVersion) { d.VersionID = "" }, false},
		{"hash_upper", func(d *DocumentVersion) { d.ContentHash = ContentHash(strings.Repeat("A", 64)) }, false},
		{"hash_non_hex", func(d *DocumentVersion) { d.ContentHash = ContentHash(strings.Repeat("g", 64)) }, false},
		{"hash_length", func(d *DocumentVersion) { d.ContentHash = ContentHash(strings.Repeat("a", 63)) }, false},
		{"hash_encoding", func(d *DocumentVersion) { d.ContentHash = ContentHash(strings.Repeat("a", 63) + "\xff") }, false},
		{"revision_empty", func(d *DocumentVersion) { d.Revision = "" }, false},
		{"revision_trim", func(d *DocumentVersion) { d.Revision = " rev-1 " }, false},
		{"revision_utf8", func(d *DocumentVersion) { d.Revision = "\xff" }, false},
		{"applicability_missing", func(d *DocumentVersion) { d.TechnicalApplicability = TechnicalApplicability{} }, false},
		{"unknown_with_versions", func(d *DocumentVersion) { d.TechnicalApplicability.Versions = []string{"Go1"} }, false},
		{"known_without_versions", func(d *DocumentVersion) { d.TechnicalApplicability.Status = ApplicabilityKnown }, false},
		{"known_blank", func(d *DocumentVersion) {
			d.TechnicalApplicability = TechnicalApplicability{ApplicabilityKnown, []string{" "}}
		}, false},
		{"known_utf8", func(d *DocumentVersion) {
			d.TechnicalApplicability = TechnicalApplicability{ApplicabilityKnown, []string{"\xff"}}
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := fixture().Document
			tt.mutate(&d)
			if err := d.Validate(); (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
		})
	}
	for _, revision := range []string{"latest", "CURRENT", "HEAD", "main", "master", "stable", "nightly", "default", "trunk", "refs/heads/release"} {
		t.Run("floating_"+revision, func(t *testing.T) {
			d := fixture().Document
			d.Revision = revision
			if d.Validate() == nil {
				t.Fatal("floating revision accepted")
			}
		})
	}
}

func TestChunk(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*Chunk)
		valid  bool
	}{
		{"chinese_bytes", func(*Chunk) {}, true},
		{"exact_whitespace", func(c *Chunk) {
			c.Content = "  原文\r\n"
			c.ContentHash = hash(c.Content)
			c.Locator.EndByte = c.Locator.StartByte + int64(len(c.Content))
		}, true},
		{"high_offset", func(c *Chunk) {
			c.Locator.EndByte = math.MaxInt64
			c.Locator.StartByte = math.MaxInt64 - int64(len(c.Content))
		}, true},
		{"negative_index", func(c *Chunk) { c.ChunkIndex = -1 }, false},
		{"missing_splitter", func(c *Chunk) { c.SplitterVersion = " " }, false},
		{"content_empty", func(c *Chunk) { c.Content = "" }, false},
		{"content_blank", func(c *Chunk) { c.Content = " \n" }, false},
		{"content_utf8", func(c *Chunk) { c.Content = "\xff" }, false},
		{"hash_mismatch", func(c *Chunk) { c.ContentHash = hash("other") }, false},
		{"chunk_id", func(c *Chunk) { c.ChunkID = "ID" }, false},
		{"version_id", func(c *Chunk) { c.VersionID = "" }, false},
		{"document_id", func(c *Chunk) { c.DocumentID = "" }, false},
		{"scope", func(c *Chunk) { c.Scope.Type = "" }, false},
		{"hash_format", func(c *Chunk) { c.ContentHash = "HASH" }, false},
		{"negative_start", func(c *Chunk) { c.Locator.StartByte = -1 }, false},
		{"reversed", func(c *Chunk) { c.Locator.EndByte = c.Locator.StartByte - 1 }, false},
		{"empty_range", func(c *Chunk) { c.Locator.EndByte = c.Locator.StartByte }, false},
		{"runes_not_bytes", func(c *Chunk) { c.Locator.EndByte = c.Locator.StartByte + int64(len([]rune(c.Content))) }, false},
		{"section_utf8", func(c *Chunk) { c.Locator.Section = "\xff" }, false},
		{"section_blank", func(c *Chunk) { c.Locator.Section = " " }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := fixture()
			tt.mutate(&e.Chunk)
			before := e.Chunk
			if err := e.Chunk.ValidateFor(e.Document); (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
			if e.Chunk != before {
				t.Fatal("chunk mutated")
			}
		})
	}
}

func TestChunkBindingAndOverlap(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*Chunk)
	}{
		{"scope", func(c *Chunk) { c.Scope.KnowledgeBaseID = "other" }},
		{"document", func(c *Chunk) { c.DocumentID = DocumentID(strings.Repeat("b", 64)) }},
		{"version", func(c *Chunk) { c.VersionID = VersionID(strings.Repeat("c", 64)) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := fixture()
			tt.mutate(&e.Chunk)
			if e.Chunk.ValidateFor(e.Document) == nil {
				t.Fatal("binding mismatch accepted")
			}
		})
	}
	e := fixture()
	other := e.Chunk
	other.ChunkIndex = 1
	other.ChunkID = ChunkID(strings.Repeat("b", 64))
	other.Content = "文片段后"
	other.ContentHash = hash(other.Content)
	other.Locator.StartByte = 6
	other.Locator.EndByte = 18
	if e.Chunk.ValidateFor(e.Document) != nil || other.ValidateFor(e.Document) != nil {
		t.Fatal("overlap rejected")
	}
	otherEvidence := e
	otherEvidence.Chunk = other
	result := RetrievalResult{RetrievalMatched, []Evidence{e, otherEvidence}}
	if err := result.ValidateFor(RetrievalRequest{"q", publicScope(), 2}); err != nil {
		t.Fatal("multiple overlapping evidence rejected", err)
	}
	// With no full original document, these declarations deliberately do NOT
	// prove content occurs at either offset or that the IDs were derived.
}
