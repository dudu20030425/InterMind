package indexing

import (
	"context"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

// SDKClient is a strict subset of the actual pinned SDK client.Client API.
// No create/drop/load/UsingDatabase operation is reachable through this adapter.
type SDKClient interface {
	DescribeCollection(context.Context, string) (*entity.Collection, error)
	DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error)
	Insert(context.Context, string, string, ...entity.Column) (entity.Column, error)
}

var _ SDKClient = (client.Client)(nil)

// BoundClient is an assertion by trusted initialization: Client was created
// with client.Config.DBName=Database and is dedicated to that database. SDK 2.4.2
// exposes no current database getter; this assertion cannot be remotely proved
// here. Do not share it with code calling UsingDatabase or mutate its config.
type BoundClient struct {
	Database string
	Client   SDKClient
}

type milvusAdapter struct {
	client SDKClient
	config ImportConfig
}

func (a milvusAdapter) checkSchema(ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	want, err := ExpectedSchema(a.config)
	if err != nil {
		return err
	}
	collection, err := a.client.DescribeCollection(ctx, a.config.Collection)
	if err != nil {
		return safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if !matchesSchema(collection, want) {
		return ErrSchema
	}
	indexes, err := a.client.DescribeIndex(ctx, a.config.Collection, "vector")
	if err != nil {
		return safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	// v1 requires an existing HNSW/COSINE index; it never constructs one remotely.
	if len(indexes) != 1 || nilValue(indexes[0]) || indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
		return ErrSchema
	}
	return nil
}

func sdkColumns(records []record, dimension int) []entity.Column {
	ids, contents := make([]string, len(records)), make([]string, len(records))
	metadata, vectors := make([][]byte, len(records)), make([][]float32, len(records))
	for i, r := range records {
		ids[i], contents[i] = string(r.ChunkID), r.Content
		metadata[i] = append([]byte(nil), r.Metadata...)
		vectors[i] = append([]float32(nil), r.Vector...)
	}
	return []entity.Column{
		entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", contents),
		entity.NewColumnJSONBytes("metadata", metadata), entity.NewColumnFloatVector("vector", dimension, vectors),
	}
}

func validAck(ack entity.Column, records []record) bool {
	if nilValue(ack) || ack.Type() != entity.FieldTypeVarChar || ack.Name() != "id" || ack.Len() != len(records) {
		return false
	}
	for i, r := range records {
		id, err := ack.GetAsString(i)
		if err != nil || id != string(r.ChunkID) {
			return false
		}
	}
	return true
}

func (a milvusAdapter) write(ctx context.Context, records []record) (Result, error) {
	result := Result{TotalRecords: len(records)}
	for start := 0; start < len(records); start += a.config.BatchSize {
		result.Batches = append(result.Batches, BatchResult{start, min(start+a.config.BatchSize, len(records)), NotAttempted})
	}
	for i := range result.Batches {
		if err := contextError(ctx); err != nil {
			return result, err
		}
		b := &result.Batches[i]
		batch := records[b.Start:b.End]
		columns := sdkColumns(batch, a.config.Profile.Dimension)
		if err := contextError(ctx); err != nil {
			return result, err
		}
		// Once entered, any error/bad ack may have produced side effects.
		b.Status = Uncertain
		ack, err := a.client.Insert(ctx, a.config.Collection, "", columns...)
		if err != nil {
			return result, safeError(ErrWrite, err, ctx)
		}
		if !validAck(ack, batch) {
			return result, safeError(ErrWrite, nil, ctx)
		}
		b.Status = Confirmed
		// Keep a valid acknowledgement even if cancellation occurred in flight,
		// but propagate cancellation and stop. Success cannot mask ctx failure.
		if err := contextError(ctx); err != nil {
			return result, err
		}
	}
	return result, nil
}
