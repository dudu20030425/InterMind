package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBundleTampering(t *testing.T) {
	base := mustBuild(t, sampleInput())
	for _, tt := range []struct {
		name string
		edit func(*DocumentBundle)
		kind error
	}{
		{"document_id", func(b *DocumentBundle) { b.Document.DocumentID = domain.DocumentID(emptyDigest) }, ErrIdentity},
		{"version_id", func(b *DocumentBundle) { b.Document.VersionID = domain.VersionID(emptyDigest) }, ErrIdentity},
		{"document_hash", func(b *DocumentBundle) { b.Document.ContentHash = domain.ContentHash(emptyDigest) }, ErrIdentity},
		{"chunk_id", func(b *DocumentBundle) { b.Chunks[0].ChunkID = domain.ChunkID(emptyDigest) }, ErrIdentity},
		{"chunk_hash", func(b *DocumentBundle) { b.Chunks[0].ContentHash = domain.ContentHash(emptyDigest) }, ErrIdentity},
		{"source_id", func(b *DocumentBundle) { b.Source.SourceID = "other" }, ErrBundle},
		{"bound_source_id", func(b *DocumentBundle) { b.Source.SourceID = "other"; b.Document.SourceID = "other" }, ErrIdentity},
		{"source_scope", func(b *DocumentBundle) { b.Source.Scope.KnowledgeBaseID = "other" }, ErrBundle},
		{"bound_scope", func(b *DocumentBundle) { b.Source.Scope.KnowledgeBaseID = "other"; b.Document.Scope = b.Source.Scope }, ErrIdentity},
		{"revision", func(b *DocumentBundle) { b.Document.Revision = "snapshot-2" }, ErrIdentity},
		{"content", func(b *DocumentBundle) { b.Chunks[0].Content = "PRIVATE_MARKER" }, ErrChunk},
		{"location", func(b *DocumentBundle) { b.Chunks[0].Locator.StartByte++ }, ErrChunk},
		{"section", func(b *DocumentBundle) { b.Chunks[0].Locator.Section = "PRIVATE_MARKER" }, ErrChunk},
		{"index", func(b *DocumentBundle) { b.Chunks[0].ChunkIndex = 1 }, ErrChunk},
		{"splitter", func(b *DocumentBundle) { b.SplitterVersion = "other" }, ErrChunk},
		{"chunk_splitter", func(b *DocumentBundle) { b.Chunks[0].SplitterVersion = "other" }, ErrChunk},
		{"missing", func(b *DocumentBundle) { b.Chunks = b.Chunks[:3] }, ErrChunk},
		{"nil", func(b *DocumentBundle) { b.Chunks = nil }, ErrChunk},
		{"empty", func(b *DocumentBundle) { b.Chunks = []domain.Chunk{} }, ErrChunk},
		{"extra", func(b *DocumentBundle) { b.Chunks = append(b.Chunks, b.Chunks[0]) }, ErrChunk},
		{"duplicate", func(b *DocumentBundle) { b.Chunks[1] = b.Chunks[0] }, ErrChunk},
		{"reordered", func(b *DocumentBundle) { b.Chunks[0], b.Chunks[1] = b.Chunks[1], b.Chunks[0] }, ErrChunk},
		{"chunk_document", func(b *DocumentBundle) { b.Chunks[0].DocumentID = domain.DocumentID(emptyDigest) }, ErrChunk},
		{"chunk_version", func(b *DocumentBundle) { b.Chunks[0].VersionID = domain.VersionID(emptyDigest) }, ErrChunk},
		{"chunk_scope", func(b *DocumentBundle) { b.Chunks[0].Scope.KnowledgeBaseID = "other" }, ErrChunk},
		{"unnormalized_crlf", func(b *DocumentBundle) { b.NormalizedText = strings.ReplaceAll(b.NormalizedText, "\n", "\r\n") }, ErrBundle},
		{"unnormalized_bom", func(b *DocumentBundle) { b.NormalizedText = "\ufeff" + b.NormalizedText }, ErrBundle},
		{"bad_utf8", func(b *DocumentBundle) { b.NormalizedText = string([]byte{0xff}) }, ErrBundle},
		{"text_changed", func(b *DocumentBundle) { b.NormalizedText += " " }, ErrIdentity},
		{"bad_format", func(b *DocumentBundle) { b.Format = "other" }, ErrBundle},
		{"bad_options", func(b *DocumentBundle) { b.Options.MaxBytes = 0 }, ErrBundle},
		{"bad_source", func(b *DocumentBundle) { b.Source.Authority = "PRIVATE_MARKER" }, ErrBundle},
		{"bad_doc", func(b *DocumentBundle) { b.Document.Revision = "main" }, ErrBundle},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := clone(base)
			tt.edit(&b)
			before := clone(b)
			err := ValidateBundle(b)
			if !errors.Is(err, ErrBundle) || !errors.Is(err, tt.kind) {
				t.Fatalf("wrong error: %v", err)
			}
			if !reflect.DeepEqual(b, before) || strings.Contains(err.Error(), "PRIVATE_MARKER") {
				t.Fatal("validator mutated input or leaked content")
			}
		})
	}
}

func TestDeterministicResplitGate(t *testing.T) {
	in := sampleInput()
	in.Text, in.Format, in.Options = "aaaa\nbbbb\ncccc\ndddd\neeee\nffff\n", chunking.PlainText, chunking.Options{TargetBytes: 10, MaxBytes: 20}
	b := mustBuild(t, in)
	if len(b.Chunks) != 3 {
		t.Fatal("expected three ordinary chunks")
	}
	// Same count, exact coverage, legal boundaries, all hashes/IDs recomputed.
	// Only the deterministic boundary differs: [0,10),[10,20) -> [0,5),[5,20).
	ranges := [][2]int64{{0, 5}, {5, 20}, {20, 30}}
	r := chunking.SplitResult{NormalizedText: b.NormalizedText, SplitterVersion: b.SplitterVersion}
	for i, span := range ranges {
		c := &b.Chunks[i]
		c.Content = b.NormalizedText[span[0]:span[1]]
		c.Locator.StartByte, c.Locator.EndByte = span[0], span[1]
		c.ContentHash = contentHash(c.Content)
		var err error
		c.ChunkID, err = chunkID(c.VersionID, c.SplitterVersion, c.ChunkIndex, c.ContentHash)
		if err != nil || c.ValidateFor(b.Document) != nil {
			t.Fatal("attack must have valid domain bindings and derived IDs")
		}
		r.Segments = append(r.Segments, chunking.Segment{Index: i, Content: c.Content, StartByte: span[0], EndByte: span[1]})
	}
	if err := chunking.ValidateResult(r, in.Format, in.Options); err != nil {
		t.Fatal("attack must pass existing integrity validator", err)
	}
	if err := ValidateBundle(b); !errors.Is(err, ErrChunk) {
		t.Fatalf("deterministic resplit gate did not reject legal alternate boundaries: %v", err)
	}
	t.Log("RESPLIT_GATE: domain validators + recalculated identities + chunking.ValidateResult PASS; ValidateBundle rejects altered boundaries")
}

func TestBundleResourcePreflight(t *testing.T) {
	base := mustBuild(t, sampleInput())
	for _, tt := range []struct {
		name string
		edit func(*DocumentBundle)
	}{
		{"text", func(b *DocumentBundle) { b.NormalizedText = strings.Repeat("x", chunking.MaxDocumentBytes+1) }},
		{"chunks", func(b *DocumentBundle) { b.Chunks = make([]domain.Chunk, chunking.MaxSegments+1) }},
		{"chunk_size", func(b *DocumentBundle) { b.Chunks[0].Content = strings.Repeat("x", 4097) }},
		{"chunk_aggregate", func(b *DocumentBundle) {
			c := b.Chunks[0]
			c.Content = strings.Repeat("x", 4096)
			b.Chunks = make([]domain.Chunk, 257)
			for i := range b.Chunks {
				b.Chunks[i] = c
			}
		}},
		{"section", func(b *DocumentBundle) { b.Chunks[0].Locator.Section = strings.Repeat("x", chunking.MaxSectionBytes+1) }},
		{"metadata", func(b *DocumentBundle) { b.Source.URI = strings.Repeat("x", MaxMetadataBytes+1) }},
		{"versions", func(b *DocumentBundle) {
			b.Document.TechnicalApplicability.Versions = make([]string, MaxApplicableVersions+1)
		}},
		{"doc_scope", func(b *DocumentBundle) { b.Document.Scope.ProjectID = strings.Repeat("x", MaxIdentityFieldBytes+1) }},
		{"chunk_scope", func(b *DocumentBundle) { b.Chunks[0].Scope.ProjectID = strings.Repeat("x", MaxIdentityFieldBytes+1) }},
		{"doc_source", func(b *DocumentBundle) { b.Document.SourceID = strings.Repeat("x", MaxIdentityFieldBytes+1) }},
		{"doc_id", func(b *DocumentBundle) { b.Document.DocumentID = domain.DocumentID(strings.Repeat("x", 65)) }},
		{"chunk_id", func(b *DocumentBundle) { b.Chunks[0].ChunkID = domain.ChunkID(strings.Repeat("x", 65)) }},
		{"splitter", func(b *DocumentBundle) { b.SplitterVersion = strings.Repeat("x", MaxSplitterBytes+1) }},
		{"chunk_splitter", func(b *DocumentBundle) { b.Chunks[0].SplitterVersion = strings.Repeat("x", MaxSplitterBytes+1) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := clone(base)
			tt.edit(&b)
			if !errors.Is(ValidateBundle(b), ErrResourceLimit) {
				t.Fatal("resource preflight failed")
			}
		})
	}
}

func TestOwnershipAndDeterminism(t *testing.T) {
	in := sampleInput()
	in.TechnicalApplicability = domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"Go 1.24"}}
	a := mustBuild(t, in)
	want := clone(a)
	for i := 0; i < 5; i++ {
		b := mustBuild(t, in)
		if !reflect.DeepEqual(want, b) {
			t.Fatal("build is nondeterministic")
		}
		b.Chunks[0].Content = "mutated"
		b.Document.TechnicalApplicability.Versions[0] = "mutated"
	}
	in.TechnicalApplicability.Versions[0] = "changed input"
	if !reflect.DeepEqual(a, want) {
		t.Fatal("input or another result shares mutable data")
	}
	if err := ValidateBundle(a); err != nil || !reflect.DeepEqual(a, want) {
		t.Fatal("validator mutates a valid bundle")
	}
	for _, v := range [][]string{nil, {}} {
		in := sampleInput()
		in.TechnicalApplicability.Versions = v
		b := mustBuild(t, in)
		if (v == nil) != (b.Document.TechnicalApplicability.Versions == nil) {
			t.Fatal("nil/empty metadata ownership semantics lost")
		}
	}
}

func TestMetadataExactLimits(t *testing.T) {
	in := sampleInput()
	in.Source.SourceID = strings.Repeat("s", MaxIdentityFieldBytes)
	in.Source.Scope.KnowledgeBaseID = strings.Repeat("k", MaxIdentityFieldBytes)
	in.Source.Title, in.Source.URI = strings.Repeat("t", MaxMetadataBytes), strings.Repeat("u", MaxMetadataBytes)
	in.Revision = strings.Repeat("r", MaxIdentityFieldBytes)
	in.TechnicalApplicability = domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: make([]string, MaxApplicableVersions)}
	for i := range in.TechnicalApplicability.Versions {
		in.TechnicalApplicability.Versions[i] = strings.Repeat("v", MaxVersionLabelBytes)
	}
	mustBuild(t, in)
}

func TestDocumentAndChunkCountExactLimits(t *testing.T) {
	in := sampleInput()
	in.Format, in.Options = chunking.PlainText, chunking.Options{TargetBytes: 256, MaxBytes: 256}
	in.Text = strings.Repeat(strings.Repeat("x", 255)+"\n", chunking.MaxSegments)
	b := mustBuild(t, in)
	if len(b.NormalizedText) != chunking.MaxDocumentBytes || len(b.Chunks) != chunking.MaxSegments {
		t.Fatal("exact document/chunk limits not accepted")
	}
	if err := ValidateBundle(DocumentBundle{}); !errors.Is(err, ErrBundle) {
		t.Fatal("zero bundle accepted")
	}
}
