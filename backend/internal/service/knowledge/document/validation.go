package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"fmt"
)

func bounded(s string, max int) error {
	if len(s) > max {
		return ErrResourceLimit
	}
	return nil
}

func scopeLimits(s domain.KnowledgeScope) error {
	if len(s.Type) > 64 || len(s.KnowledgeBaseID) > MaxIdentityFieldBytes || len(s.ProjectID) > MaxIdentityFieldBytes {
		return ErrResourceLimit
	}
	return nil
}

func metadataLimits(s domain.SourceRecord, revision string, a domain.TechnicalApplicability) error {
	if err := scopeLimits(s.Scope); err != nil {
		return err
	}
	if len(s.SourceID) > MaxIdentityFieldBytes || len(s.Title) > MaxMetadataBytes || len(s.URI) > MaxMetadataBytes ||
		len(s.Authority) > 64 || len(s.ApprovalStatus) > 64 || len(revision) > MaxIdentityFieldBytes ||
		len(a.Status) > 64 || len(a.Versions) > MaxApplicableVersions {
		return ErrResourceLimit
	}
	for _, v := range a.Versions {
		if err := bounded(v, MaxVersionLabelBytes); err != nil {
			return err
		}
	}
	return nil
}

func inputLimits(in BuildInput) error {
	if len(in.Text) > chunking.MaxDocumentBytes || len(in.Format) > 64 {
		return ErrResourceLimit
	}
	return metadataLimits(in.Source, in.Revision, in.TechnicalApplicability)
}

// Check all external sizes before domain validation, copying or resplitting.
func bundleLimits(b DocumentBundle) error {
	if err := inputLimits(BuildInput{Source: b.Source, Revision: b.Document.Revision,
		TechnicalApplicability: b.Document.TechnicalApplicability, Text: b.NormalizedText, Format: b.Format}); err != nil {
		return err
	}
	if err := scopeLimits(b.Document.Scope); err != nil {
		return err
	}
	if len(b.Document.SourceID) > MaxIdentityFieldBytes || len(b.Document.DocumentID) > 64 ||
		len(b.Document.VersionID) > 64 || len(b.Document.ContentHash) > 64 ||
		len(b.SplitterVersion) > MaxSplitterBytes || len(b.Chunks) > chunking.MaxSegments {
		return ErrResourceLimit
	}
	total := 0
	for _, c := range b.Chunks {
		if err := scopeLimits(c.Scope); err != nil {
			return err
		}
		if len(c.Content) > 4096 || len(c.Locator.Section) > chunking.MaxSectionBytes ||
			len(c.SplitterVersion) > MaxSplitterBytes || len(c.DocumentID) > 64 ||
			len(c.VersionID) > 64 || len(c.ChunkID) > 64 || len(c.ContentHash) > 64 {
			return ErrResourceLimit
		}
		total += len(c.Content)
		if total > chunking.MaxDocumentBytes {
			return ErrResourceLimit
		}
	}
	return nil
}

// ValidateBundle independently reruns the fixed splitter. It authenticates no
// external origin, revision, approval or technical claim, even if every ID fits.
func ValidateBundle(b DocumentBundle) error {
	if err := bundleLimits(b); err != nil {
		return fmt.Errorf("%w: %w", ErrBundle, err)
	}
	if !validConfig(b.Format, b.Options) || b.Source.Validate() != nil || b.Document.Validate() != nil {
		return ErrBundle
	}
	r, err := chunking.Split(b.NormalizedText, b.Format, b.Options)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBundle, splitFailure(err))
	}
	if err := validateAgainst(b, r); err != nil {
		return fmt.Errorf("%w: %w", ErrBundle, err)
	}
	return nil
}

func validateAgainst(b DocumentBundle, r chunking.SplitResult) error {
	if b.Source.Validate() != nil || b.Document.Validate() != nil ||
		b.Source.Scope != b.Document.Scope || b.Source.SourceID != b.Document.SourceID ||
		b.NormalizedText != r.NormalizedText {
		return ErrBundle
	}
	d := b.Document
	id, err := documentID(d.Scope, d.SourceID)
	if err != nil {
		return err
	}
	version, err := versionID(id, d.Revision, contentHash(b.NormalizedText))
	if err != nil {
		return err
	}
	if d.DocumentID != id || d.ContentHash != contentHash(b.NormalizedText) || d.VersionID != version {
		return ErrIdentity
	}
	if b.SplitterVersion != r.SplitterVersion || len(b.Chunks) != len(r.Segments) {
		return ErrChunk
	}
	seen := make(map[domain.ChunkID]struct{}, len(b.Chunks))
	for i, c := range b.Chunks {
		s := r.Segments[i]
		if c.ChunkIndex != int64(s.Index) || c.Content != s.Content || c.SplitterVersion != r.SplitterVersion ||
			c.Locator != (domain.Locator{StartByte: s.StartByte, EndByte: s.EndByte, Section: s.Section}) {
			return fmt.Errorf("%w: index %d", ErrChunk, i)
		}
		hash := contentHash(c.Content)
		id, err := chunkID(d.VersionID, r.SplitterVersion, c.ChunkIndex, hash)
		if err != nil {
			return err
		}
		if c.ContentHash != hash || c.ChunkID != id {
			return fmt.Errorf("%w: chunk index %d", ErrIdentity, i)
		}
		if _, ok := seen[c.ChunkID]; ok {
			return ErrChunk
		}
		seen[c.ChunkID] = struct{}{}
		if c.ValidateFor(d) != nil {
			return fmt.Errorf("%w: domain binding at index %d", ErrChunk, i)
		}
	}
	return nil
}
