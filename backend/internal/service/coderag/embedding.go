package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	public "ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

const RawQueryV1 = "raw-query-v1"

// MaxTokens=0/Tokenizer="" means unknown, not unlimited verified capability.
type QuerySpec struct {
	Document                     p.EmbeddingSpec
	DocumentProfile, InputPolicy string
	MaxInputBytes, MaxTokens     int
	Tokenizer                    string
}
type CountTokens func(context.Context, string) (int, error)

// EmbeddingBinding is trusted composition: the backend must actually implement
// this exact provider/model/revision. Neither requests nor callers of Retrieve
// can replace its profile. Matching dimensions alone never authorizes use.
type EmbeddingBinding struct {
	spec    QuerySpec
	backend public.EmbeddingBackend
	count   CountTokens
	local   *localembedding.LocalOllama
}

func NewEmbeddingBinding(doc p.EmbeddingSpec, maxBytes, maxTokens int, tokenizer string, count CountTokens, backend public.EmbeddingBackend) (*EmbeddingBinding, error) {
	if doc.Validate() != nil || backend == nil || maxBytes < 1 || maxBytes > 4096 || maxTokens < 0 || (maxTokens == 0) != (tokenizer == "") || (maxTokens > 0 && count == nil) || (maxTokens == 0 && count != nil) {
		return nil, d.ErrRequest
	}
	if doc.Revision != strings.TrimSpace(doc.Revision) || strings.HasPrefix(strings.ToLower(doc.Revision), "refs/heads/") {
		return nil, d.ErrRequest
	}
	// Reject moving aliases that the older document contract did not exclude.
	switch strings.ToLower(doc.Revision) {
	case "current", "head", "main", "master", "stable", "nightly", "default", "trunk":
		return nil, d.ErrRequest
	}
	return &EmbeddingBinding{spec: QuerySpec{doc, doc.Profile(), RawQueryV1, maxBytes, maxTokens, tokenizer}, backend: backend, count: count}, nil
}

type localTextEmbedding struct{ *localembedding.LocalOllama }

func (e localTextEmbedding) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	return e.EmbedTexts(ctx, texts)
}

func NewLocalQueryEmbedding(boundary *Boundary, model *localembedding.LocalOllama, maxBytes, maxTokens int, tokenizer string, count CountTokens) (*EmbeddingBinding, error) {
	if boundary == nil || boundary.production == nil || boundary.registration.Embedding != model.Spec() ||
		maxBytes > model.Spec().MaxInputBytes {
		return nil, p.ErrProductionIndexDisabled
	}
	if err := boundary.production.CheckUse(boundary.registration.Target, model.Spec(), true); err != nil {
		return nil, err
	}
	b, err := NewEmbeddingBinding(model.Spec(), maxBytes, maxTokens, tokenizer, count, localTextEmbedding{model})
	if err != nil {
		return nil, err
	}
	b.local = model
	return b, nil
}

func (b *EmbeddingBinding) Spec() QuerySpec { return b.spec }

// DocumentEmbedder reuses the Stage2 logical contract; its gate remains closed
// for real providers regardless of consent. No publication capability is issued.
func (b *EmbeddingBinding) DocumentEmbedder(consent bool) p.Embedder {
	return documentEmbedding{b, consent}
}

type documentEmbedding struct {
	binding *EmbeddingBinding
	consent bool
}

func (b documentEmbedding) Spec() p.EmbeddingSpec { return b.binding.spec.Document }
func (b documentEmbedding) Embed(ctx context.Context, in []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	return b.binding.EmbedDocuments(ctx, in, b.consent)
}
func (b *EmbeddingBinding) checkSnapshot(s Snapshot) error {
	if s.boundary == nil {
		return d.ErrAuthorization
	}
	if s.build.Embedding != b.spec.Document || s.build.Embedding.Profile() != b.spec.DocumentProfile || b.spec.InputPolicy != RawQueryV1 {
		return d.ErrIntegrity
	}
	return nil
}
func (b *EmbeddingBinding) validateQuery(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" || len(text) > b.spec.MaxInputBytes {
		return d.ErrRequest
	}
	if b.count != nil {
		n, err := b.count(ctx, text)
		if err != nil {
			return embeddingError(ctx, err)
		}
		if n < 0 || n > b.spec.MaxTokens {
			return d.ErrRequest
		}
	}
	return ctx.Err()
}

// Query text is passed verbatim; no ChunkID, prompt, prefix, rewrite or logging.
func (b *EmbeddingBinding) EmbedQuery(ctx context.Context, s Snapshot, text string) ([]float32, error) {
	if err := s.recheck(ctx); err != nil {
		return nil, err
	}
	if err := b.checkSnapshot(s); err != nil {
		return nil, err
	}
	// Current fixture resolver already rejects all external/production models.
	if s.boundary.production == nil {
		if b.local != nil {
			return nil, p.ErrProductionIndexDisabled
		}
		if err := p.CheckEmbeddingUse(b.spec.Document, false); err != nil {
			return nil, err
		}
	} else if b.local == nil || b.local.Spec() != s.build.Embedding {
		return nil, errors.Join(d.ErrAuthorization, p.ErrProductionIndexDisabled)
	}
	if err := b.validateQuery(ctx, text); err != nil {
		return nil, err
	}
	return b.embedOne(ctx, text)
}
func (b *EmbeddingBinding) embedOne(ctx context.Context, text string) ([]float32, error) {
	vectors, err := b.backend.Embed(ctx, []string{text})
	if err != nil {
		if ctx.Err() == nil && b.local != nil {
			if errors.Is(err, p.ErrIndexIntegrity) {
				return nil, d.ErrIntegrity
			}
			if errors.Is(err, p.ErrProductionIndexDisabled) {
				return nil, errors.Join(d.ErrAuthorization, err)
			}
			if errors.Is(err, p.ErrDerivedLimit) {
				return nil, d.ErrRequest
			}
		}
		return nil, embeddingError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(vectors) != 1 {
		return nil, d.ErrIntegrity
	}
	return vector32(vectors[0], b.spec.Document.Dimension)
}

// EmbedDocuments prepares the existing Stage2 input/output mapping; real specs
// remain gated even with consent=true. No worker or publication change is made.
func (b *EmbeddingBinding) EmbedDocuments(ctx context.Context, in []p.EmbeddingInput, consent bool) ([]p.EmbeddingOutput, error) {
	if err := p.CheckEmbeddingUse(b.spec.Document, consent); err != nil {
		return nil, err
	}
	return b.mapDocuments(ctx, in)
}
func (b *EmbeddingBinding) mapDocuments(ctx context.Context, in []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec := b.spec.Document
	if len(in) == 0 || len(in) > spec.MaxBatchItems {
		return nil, d.ErrRequest
	}
	texts := make([]string, len(in))
	total := 0
	seen := map[string]bool{}
	for i, x := range in {
		total += len(x.Text)
		if !p.Hash(x.ChunkID).Valid() || seen[x.ChunkID] || !utf8.ValidString(x.Text) || strings.TrimSpace(x.Text) == "" || len(x.Text) > spec.MaxInputBytes || p.HashBytes([]byte(x.Text)) != x.InputHash {
			return nil, d.ErrRequest
		}
		seen[x.ChunkID] = true
		texts[i] = x.Text
	}
	if total > spec.MaxBatchBytes {
		return nil, d.ErrRequest
	}
	vectors, err := b.backend.Embed(ctx, texts)
	if err != nil {
		return nil, embeddingError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(vectors) != len(in) {
		return nil, d.ErrIntegrity
	}
	out := make([]p.EmbeddingOutput, len(in))
	for i, v := range vectors {
		vec, e := vector32(v, spec.Dimension)
		if e != nil {
			return nil, e
		}
		out[i] = p.EmbeddingOutput{ChunkID: in[i].ChunkID, InputHash: in[i].InputHash, Vector: vec}
	}
	return out, nil
}
func vector32(v []float64, dimension int) ([]float32, error) {
	if len(v) != dimension {
		return nil, d.ErrIntegrity
	}
	out := make([]float32, len(v))
	for i, x := range v {
		f := float32(x)
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsInf(float64(f), 0) {
			return nil, d.ErrIntegrity
		}
		out[i] = f
	}
	if !p.ValidVector(out, dimension) {
		return nil, d.ErrIntegrity
	}
	return out, nil
}
func embeddingError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return d.ErrExecution
}
