package indexing

import (
	"context"

	"github.com/cloudwego/eino/components/embedding"
)

// EinoAdapter wraps an injected EmbedStrings implementation. It creates no
// client, reads no configuration or keys, and owns no provider lifetime.
type EinoAdapter struct{ embedder embedding.Embedder }

var _ EmbeddingBackend = (*EinoAdapter)(nil)

func NewEinoAdapter(e embedding.Embedder) (*EinoAdapter, error) {
	if nilValue(e) {
		return nil, ErrConfig
	}
	return &EinoAdapter{embedder: e}, nil
}

func (a *EinoAdapter) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if a == nil || nilValue(a.embedder) || len(texts) == 0 || len(texts) > MaxBatchSize {
		return nil, ErrConfig
	}
	for _, text := range texts {
		if !validText(text, 4096) {
			return nil, ErrDocument
		}
	}
	vectors, err := a.embedder.EmbedStrings(ctx, append([]string(nil), texts...))
	if err != nil {
		return nil, safeError(ErrEmbedding, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if len(vectors) != len(texts) {
		return nil, ErrVector
	}
	for _, v := range vectors {
		if len(v) == 0 || len(v) > MaxDimension {
			return nil, ErrVector
		}
	}
	copyVectors := make([][]float64, len(vectors))
	for i, v := range vectors {
		copyVectors[i] = append([]float64(nil), v...)
	}
	return copyVectors, nil
}
