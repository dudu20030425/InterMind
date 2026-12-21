package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

type DocumentID string
type VersionID string
type ChunkID string
type ContentHash string
type ApplicabilityStatus string

const (
	ApplicabilityKnown   ApplicabilityStatus = "known"
	ApplicabilityUnknown ApplicabilityStatus = "unknown"
)

// ID protocol v1 (specified here, NOT generated or recomputed by this package):
// CanonicalEncode is UTF-8 encoding of a compact JSON array of strings in the
// exact order below, with no BOM, whitespace or newline. JSON escapes only
// quotation marks, backslashes and U+0000..U+001F; controls use lowercase \u00xx.
// Other Unicode, HTML characters and '/' are literal UTF-8. No Unicode, case,
// whitespace or newline normalization is performed. Unsigned OwnerID and
// nonnegative ChunkIndex use base-10 strings, no sign or leading zeros (zero=0).
// Each resulting digest is lowercase hexadecimal SHA-256 of those bytes.
//
// DocumentID: ["document-v1", Scope.Type, Scope.KnowledgeBaseID,
//
//	decimal(Scope.OwnerID), Scope.ProjectID, SourceID]
//
// VersionID:  ["version-v1", DocumentID, Revision, ContentHash]
// ChunkID:    ["chunk-v1", VersionID, SplitterVersion, decimal(ChunkIndex),
//
//	ChunkContentHash]
//
// SourceID must be at logical-document granularity. Normalized document text
// will be defined in Stage 4.3.1; this package never invents that text. Validate
// checks ID format and bindings, not derivation or global uniqueness.
type DocumentVersion struct {
	Scope                  KnowledgeScope         `json:"scope"`
	SourceID               string                 `json:"source_id"`
	DocumentID             DocumentID             `json:"document_id"`
	VersionID              VersionID              `json:"version_id"`
	Revision               string                 `json:"revision"`
	ContentHash            ContentHash            `json:"content_hash"`
	TechnicalApplicability TechnicalApplicability `json:"technical_applicability"`
}

// Unknown is explicit and requires no versions; known requires at least one
// meaningful version description. These declarations are not authenticated.
type TechnicalApplicability struct {
	Status   ApplicabilityStatus `json:"status"`
	Versions []string            `json:"versions"`
}

func digest(field, value string) error {
	if len(value) != 64 {
		return fmt.Errorf("%s: requires 64 lowercase hexadecimal SHA-256 characters", field)
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return fmt.Errorf("%s: requires lowercase hexadecimal SHA-256", field)
		}
	}
	return nil
}

func (a TechnicalApplicability) Validate() error {
	switch a.Status {
	case ApplicabilityUnknown:
		if len(a.Versions) != 0 {
			return fmt.Errorf("versions: unknown applicability requires an empty list")
		}
	case ApplicabilityKnown:
		if len(a.Versions) == 0 {
			return fmt.Errorf("versions: known applicability requires version information")
		}
		for i, v := range a.Versions {
			if err := text("version", v); err != nil {
				return fmt.Errorf("versions[%d]: %w", i, err)
			}
		}
	default:
		return fmt.Errorf("status: unsupported applicability status")
	}
	return nil
}

func (d DocumentVersion) Validate() error {
	if err := d.Scope.Validate(); err != nil {
		return fmt.Errorf("scope: %w", err)
	}
	if err := text("source_id", d.SourceID); err != nil {
		return err
	}
	for _, f := range []struct{ name, value string }{
		{"document_id", string(d.DocumentID)}, {"version_id", string(d.VersionID)}, {"content_hash", string(d.ContentHash)},
	} {
		if err := digest(f.name, f.value); err != nil {
			return err
		}
	}
	if err := text("revision", d.Revision); err != nil {
		return err
	}
	if strings.TrimSpace(d.Revision) != d.Revision {
		return fmt.Errorf("revision: surrounding whitespace is not a fixed revision")
	}
	// Reject known floating aliases; this cannot prove a declared revision exists
	// or is immutable. Registry verification belongs to the later source service.
	switch strings.ToLower(d.Revision) {
	case "latest", "current", "head", "main", "master", "stable", "nightly", "default", "trunk":
		return fmt.Errorf("revision: floating aliases are not fixed revisions")
	}
	if strings.HasPrefix(strings.ToLower(d.Revision), "refs/heads/") {
		return fmt.Errorf("revision: branch references are not fixed revisions")
	}
	if err := d.TechnicalApplicability.Validate(); err != nil {
		return fmt.Errorf("technical_applicability: %w", err)
	}
	return nil
}

// Locator is a half-open byte range in the fixed document text. Section is an
// optional human-readable heading; it does not change Content or its offsets.
type Locator struct {
	StartByte int64  `json:"start_byte"`
	EndByte   int64  `json:"end_byte"`
	Section   string `json:"section"`
}

type Chunk struct {
	Scope           KnowledgeScope `json:"scope"`
	DocumentID      DocumentID     `json:"document_id"`
	VersionID       VersionID      `json:"version_id"`
	ChunkID         ChunkID        `json:"chunk_id"`
	ChunkIndex      int64          `json:"chunk_index"`
	SplitterVersion string         `json:"splitter_version"`
	Content         string         `json:"content"`
	ContentHash     ContentHash    `json:"content_hash"`
	Locator         Locator        `json:"locator"`
}

func (c Chunk) Validate() error {
	if err := c.Scope.Validate(); err != nil {
		return fmt.Errorf("scope: %w", err)
	}
	for _, f := range []struct{ name, value string }{
		{"document_id", string(c.DocumentID)}, {"version_id", string(c.VersionID)},
		{"chunk_id", string(c.ChunkID)}, {"content_hash", string(c.ContentHash)},
	} {
		if err := digest(f.name, f.value); err != nil {
			return err
		}
	}
	if c.ChunkIndex < 0 {
		return fmt.Errorf("chunk_index: must be nonnegative")
	}
	if err := text("splitter_version", c.SplitterVersion); err != nil {
		return err
	}
	if err := text("content", c.Content); err != nil {
		return err
	}
	h := sha256.Sum256([]byte(c.Content))
	if string(c.ContentHash) != hex.EncodeToString(h[:]) {
		return fmt.Errorf("content_hash: does not match content bytes")
	}
	if c.Locator.StartByte < 0 || c.Locator.EndByte <= c.Locator.StartByte ||
		c.Locator.EndByte-c.Locator.StartByte != int64(len(c.Content)) {
		return fmt.Errorf("locator: requires a nonnegative half-open range matching content byte length")
	}
	if c.Locator.Section != "" && (!utf8.ValidString(c.Locator.Section) || strings.TrimSpace(c.Locator.Section) == "") {
		return fmt.Errorf("locator.section: requires UTF-8 text when present")
	}
	return nil
}

// ValidateFor checks declared binding, without fetching the full document or
// proving that Content actually occurs at Locator. Overlap is allowed.
func (c Chunk) ValidateFor(d DocumentVersion) error {
	if err := d.Validate(); err != nil {
		return fmt.Errorf("document_version: %w", err)
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if !c.Scope.Equal(d.Scope) || c.DocumentID != d.DocumentID || c.VersionID != d.VersionID {
		return fmt.Errorf("chunk: scope/document_id/version_id must match document_version")
	}
	return nil
}
