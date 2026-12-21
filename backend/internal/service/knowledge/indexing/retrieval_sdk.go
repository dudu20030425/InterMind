package indexing

import (
	"context"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type SearchSDKClient interface {
	DescribeCollection(context.Context, string) (*entity.Collection, error)
	DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error)
	Search(context.Context, string, []string, string, []string, []entity.Vector, string, entity.MetricType, int, entity.SearchParam, ...client.SearchQueryOptionFunc) ([]client.SearchResult, error)
}

var _ SearchSDKClient = (client.Client)(nil)

// The dedicated client must already use client.Config.DBName=Database and must
// not be shared with callers of UsingDatabase. SDK has no database getter.
type BoundSearchClient struct {
	Database string
	Client   SearchSDKClient
}

// Reuse the real schema specification and comparator without adding a dummy
// Insert method to satisfy the old write-capable SDKClient interface.
func (r *RetrievalAdapter) checkReadSchema(ctx context.Context, g GenerationState) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	want, err := ExpectedSchema(importConfig(g.Manifest, g.Manifest.Documents[0]))
	if err != nil {
		return ErrSchema
	}
	got, err := r.bound.Client.DescribeCollection(ctx, g.Manifest.Collection)
	if err != nil {
		return safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if !matchesSchema(got, want) {
		return ErrSchema
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	indexes, err := r.bound.Client.DescribeIndex(ctx, g.Manifest.Collection, "vector")
	if err != nil {
		return safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if len(indexes) != 1 || nilValue(indexes[0]) || indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
		return ErrSchema
	}
	return nil
}

func (r *RetrievalAdapter) search(ctx context.Context, g GenerationState, v []float32, topK int) ([]client.SearchResult, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	param, err := entity.NewIndexHNSWSearchParam(r.ef)
	if err != nil {
		return nil, ErrConfig
	}
	result, err := r.bound.Client.Search(ctx, g.Manifest.Collection, nil, "", []string{"id", "content", "metadata"}, []entity.Vector{entity.FloatVector(append([]float32(nil), v...))}, "vector", entity.COSINE, topK, param, client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return nil, safeError(ErrSearch, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
