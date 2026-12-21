package fact

import (
	"context"
	"sync/atomic"

	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type ragCountedEmbedding struct {
	indexing.EmbeddingBackend
	calls *atomic.Int32
}

func (m *ragCountedEmbedding) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	m.calls.Add(1)
	return m.EmbeddingBackend.Embed(ctx, texts)
}

type ragCountedSearch struct {
	indexing.SearchSDKClient
	calls *atomic.Int32
}

func (m *ragCountedSearch) Search(
	ctx context.Context,
	collection string,
	partitions []string,
	expr string,
	fields []string,
	vectors []entity.Vector,
	field string,
	metric entity.MetricType,
	k int,
	param entity.SearchParam,
	opts ...client.SearchQueryOptionFunc,
) ([]client.SearchResult, error) {
	m.calls.Add(1)
	return m.SearchSDKClient.Search(ctx, collection, partitions, expr, fields, vectors, field, metric, k, param, opts...)
}
