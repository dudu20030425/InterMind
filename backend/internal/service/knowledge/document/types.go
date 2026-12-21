// Package document builds bounded, reproducible document artifacts in memory.
// Internal consistency is neither source authentication nor indexing permission.
package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
)

const (
	MaxIdentityFieldBytes = 1024
	MaxMetadataBytes      = 4096
	MaxApplicableVersions = 64
	MaxVersionLabelBytes  = 256
	MaxSplitterBytes      = 1024
	MaxCanonicalFields    = 16
	MaxCanonicalBytes     = 65536
)

type artifactError string

func (e artifactError) Error() string { return string(e) }

const (
	ErrInput         artifactError = "document: invalid build input"
	ErrCanonical     artifactError = "document: invalid canonical input"
	ErrSplit         artifactError = "document: splitting failed"
	ErrBundle        artifactError = "document: invalid bundle"
	ErrIdentity      artifactError = "document: hash or derived identity mismatch"
	ErrChunk         artifactError = "document: chunk differs from deterministic split"
	ErrResourceLimit artifactError = "document: resource limit exceeded"
)

// BuildInput deliberately excludes externally supplied identities and segments.
type BuildInput struct {
	Source                 domain.SourceRecord           `json:"source"`
	Revision               string                        `json:"revision"`
	TechnicalApplicability domain.TechnicalApplicability `json:"technical_applicability"`
	Text                   string                        `json:"text"`
	Format                 chunking.Format               `json:"format"`
	Options                chunking.Options              `json:"options"`
}

// DocumentBundle retains the full normalized text; locators refer to its bytes,
// not to upload bytes. It contains declarations, not authenticated approvals.
type DocumentBundle struct {
	Source          domain.SourceRecord    `json:"source"`
	Document        domain.DocumentVersion `json:"document"`
	NormalizedText  string                 `json:"normalized_text"`
	Format          chunking.Format        `json:"format"`
	Options         chunking.Options       `json:"options"`
	SplitterVersion string                 `json:"splitter_version"`
	Chunks          []domain.Chunk         `json:"chunks"`
}
