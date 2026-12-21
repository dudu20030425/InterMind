package indexing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Shared deterministic document/query space; SHA256 has no semantic meaning.
func fixtureTextVector(spec p.EmbeddingSpec, text string) []float32 {
	seed, _ := json.Marshal([]string{spec.Profile(), text})
	hash := p.HashBytes(seed)
	v := make([]float32, spec.Dimension)
	for i := range v {
		v[i] = float32(hash[i%len(hash)]) / 128
	}
	return v
}

// EmbedTexts is an EmbeddingBackend-compatible injection point without ChunkIDs.
// Document Stats continue to count document inputs only.
func (f *FixtureEmbedding) EmbedTexts(ctx context.Context, texts []string) ([][]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec := f.Spec()
	total := 0
	if len(texts) == 0 || len(texts) > spec.MaxBatchItems {
		return nil, p.ErrInvalid
	}
	for _, text := range texts {
		total += len(text)
		if !utf8.ValidString(text) || strings.TrimSpace(text) == "" || len(text) > spec.MaxInputBytes {
			return nil, p.ErrInvalid
		}
	}
	if total > spec.MaxBatchBytes {
		return nil, p.ErrInvalid
	}
	out := make([][]float64, len(texts))
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := fixtureTextVector(spec, text)
		out[i] = make([]float64, len(v))
		for j, x := range v {
			out[i][j] = float64(x)
		}
	}
	return out, nil
}
