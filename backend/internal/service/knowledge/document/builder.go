package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"errors"
	"fmt"
)

// Build invokes the real splitter and returns only a complete validated bundle.
// Source.Validate is structural; pending/revoked/unknown sources may be built.
func Build(input BuildInput) (DocumentBundle, error) {
	var zero DocumentBundle
	if err := inputLimits(input); err != nil {
		return zero, fmt.Errorf("%w: %w", ErrInput, err)
	}
	// Use the existing domain validator for revision/applicability policy, with
	// correctly shaped placeholders only during validation, never as output IDs.
	d := domain.DocumentVersion{
		Scope: input.Source.Scope, SourceID: input.Source.SourceID,
		DocumentID: domain.DocumentID(emptyDigest), VersionID: domain.VersionID(emptyDigest),
		ContentHash: domain.ContentHash(emptyDigest), Revision: input.Revision,
		TechnicalApplicability: input.TechnicalApplicability,
	}
	if input.Source.Validate() != nil || d.Validate() != nil || !validConfig(input.Format, input.Options) {
		return zero, ErrInput
	}
	r, err := chunking.Split(input.Text, input.Format, input.Options)
	if err != nil {
		return zero, splitFailure(err)
	}
	d.DocumentID, err = documentID(d.Scope, d.SourceID)
	if err != nil {
		return zero, err
	}
	d.ContentHash = contentHash(r.NormalizedText)
	d.VersionID, err = versionID(d.DocumentID, d.Revision, d.ContentHash)
	if err != nil {
		return zero, err
	}
	// Copy the only mutable field in document/source metadata without JSON IO.
	if input.TechnicalApplicability.Versions != nil {
		d.TechnicalApplicability.Versions = append([]string{}, input.TechnicalApplicability.Versions...)
	}
	b := DocumentBundle{
		Source: input.Source, Document: d, NormalizedText: r.NormalizedText,
		Format: input.Format, Options: input.Options, SplitterVersion: r.SplitterVersion,
		Chunks: make([]domain.Chunk, len(r.Segments)),
	}
	for i, s := range r.Segments {
		hash := contentHash(s.Content)
		id, err := chunkID(d.VersionID, r.SplitterVersion, int64(s.Index), hash)
		if err != nil {
			return zero, err
		}
		b.Chunks[i] = domain.Chunk{
			Scope: d.Scope, DocumentID: d.DocumentID, VersionID: d.VersionID,
			ChunkID: id, ChunkIndex: int64(s.Index), SplitterVersion: r.SplitterVersion,
			Content: s.Content, ContentHash: hash,
			Locator: domain.Locator{StartByte: s.StartByte, EndByte: s.EndByte, Section: s.Section},
		}
	}
	// Reuse the actual Split result. Public validation instead rebuilds it.
	if err := validateAgainst(b, r); err != nil {
		return zero, fmt.Errorf("%w: %w", ErrBundle, err)
	}
	return b, nil
}

const emptyDigest = "0000000000000000000000000000000000000000000000000000000000000000"

func validConfig(f chunking.Format, o chunking.Options) bool {
	return (f == chunking.Markdown || f == chunking.PlainText) && o.Validate() == nil
}

func splitFailure(err error) error {
	if errors.Is(err, chunking.ErrResourceLimit) {
		return fmt.Errorf("%w: %w", ErrSplit, ErrResourceLimit)
	}
	// The reviewed splitter emits static categories and positions, never text.
	return fmt.Errorf("%w: %w", ErrSplit, err)
}
