package fact

import (
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"sync/atomic"
)

// Count only calls that cross the injected boundaries; Select can stop before
// either boundary. These are logical calls, not provider HTTP/billing counts.
type pipelineEmbedding struct {
	indexing.EmbeddingBackend
	calls *atomic.Int32
}

func (m *pipelineEmbedding) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	m.calls.Add(1)
	return m.EmbeddingBackend.Embed(ctx, texts)
}

type pipelineSearch struct {
	indexing.SearchSDKClient
	calls *atomic.Int32
}

func (m *pipelineSearch) Search(ctx context.Context, col string, partitions []string, expr string, fields []string, vectors []entity.Vector, field string, metric entity.MetricType, k int, param entity.SearchParam, opts ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	m.calls.Add(1)
	return m.SearchSDKClient.Search(ctx, col, partitions, expr, fields, vectors, field, metric, k, param, opts...)
}

// Per-round counters remain readable when the parallel runner returns on cancel
// before a cooperative worker publishes its final result. No result is promoted.
type PipelineCounters struct{ Atomic, Evidence, Rule, Select, Batch, Embedding, Search atomic.Int32 }

func (c *PipelineCounters) Snapshot(out *PipelineResult) {
	out.AtomicGenerate = int(c.Atomic.Load())
	out.EvidenceGenerate = int(c.Evidence.Load())
	out.Rule = int(c.Rule.Load())
	out.Select = int(c.Select.Load())
	out.EvidenceBatch = int(c.Batch.Load())
	out.Embedding = int(c.Embedding.Load())
	out.Search = int(c.Search.Load())
}
