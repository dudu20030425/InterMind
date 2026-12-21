package indexing

import (
	"context"
	"errors"
	"time"

	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

const InitialMilvusSearchEF = 64

// Progress is truthful after partial remote success. Ready is set only after
// the final schema/index/load checks. No delete, overwrite or repair is exposed.
// Created flags record successful acknowledgements only: false cannot prove
// that a failed RPC had no remote side effects. An error always keeps Ready false.
type MilvusCollectionProgress struct {
	CollectionCreated bool
	IndexCreated      bool
	Ready             bool
}

type MilvusCollection struct{ backend *MilvusVerificationBackend }

func NewMilvusCollection(cfg ImportConfig, c *MilvusSnapshotClient) (*MilvusCollection, error) {
	b, err := NewMilvusVerificationBackend(cfg, c)
	if err != nil {
		return nil, err
	}
	return &MilvusCollection{backend: b}, nil
}

func (p *MilvusCollection) Ensure(ctx context.Context) (MilvusCollectionProgress, error) {
	var progress MilvusCollectionProgress
	if err := snapshotContext(ctx); err != nil {
		return progress, err
	}
	if p == nil || p.backend == nil || p.backend.client == nil || nilValue(p.backend.client.sdk) {
		return progress, ErrConfig
	}
	b := p.backend
	sdk := b.client.sdk
	cfg := b.config
	want, err := ExpectedSchema(cfg)
	if err != nil {
		return progress, err
	}
	exists, err := sdk.HasCollection(ctx, cfg.Collection)
	if err != nil {
		return progress, safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return progress, err
	}
	if !exists {
		err = sdk.CreateCollection(ctx, want, entity.DefaultShardNumber)
		if err != nil {
			return progress, safeError(ErrSchema, err, ctx)
		}
		progress.CollectionCreated = true
		if err := contextError(ctx); err != nil {
			return progress, err
		}
	}
	got, err := sdk.DescribeCollection(ctx, cfg.Collection)
	if err != nil {
		return progress, safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return progress, err
	}
	if !matchesSchema(got, want) {
		return progress, ErrSchema
	}
	indexes, err := sdk.DescribeIndex(ctx, cfg.Collection, "vector")
	if err != nil && !errors.Is(err, errMilvusIndexAbsent) {
		return progress, safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return progress, err
	}
	// Absence must be a successful empty description or a raw IndexNotExist
	// status preserved by the guard. Unknown
	// errors, including ambiguous server responses, never authorize creation.
	if len(indexes) == 0 {
		idx, err := entity.NewIndexHNSW(entity.COSINE, 16, 100)
		if err != nil {
			return progress, ErrConfig
		}
		if err := sdk.CreateIndex(ctx, cfg.Collection, "vector", idx, true); err != nil {
			return progress, safeError(ErrSchema, err, ctx)
		}
		progress.IndexCreated = true
		if err := contextError(ctx); err != nil {
			return progress, err
		}
	}
	if err := (milvusAdapter{client: sdk, config: cfg}).checkSchema(ctx); err != nil {
		return progress, err
	}
	// Status polling does not retry errors. Each RPC and each wait uses the
	// caller's finite deadline; asynchronous creation is never called ready.
	for {
		if err := contextError(ctx); err != nil {
			return progress, err
		}
		state, err := sdk.GetIndexState(ctx, cfg.Collection, "vector")
		if err != nil {
			return progress, safeError(ErrSchema, err, ctx)
		}
		if err := contextError(ctx); err != nil {
			return progress, err
		}
		if state == entity.IndexState(commonpb.IndexState_Finished) {
			break
		}
		if state != entity.IndexState(commonpb.IndexState_InProgress) && state != entity.IndexState(commonpb.IndexState_Unissued) {
			return progress, ErrSchema
		}
		if err := waitMilvusState(ctx); err != nil {
			return progress, err
		}
	}
	if err := (milvusAdapter{client: sdk, config: cfg}).checkSchema(ctx); err != nil {
		return progress, err
	}
	if err := sdk.LoadCollection(ctx, cfg.Collection, true); err != nil {
		return progress, safeError(ErrSchema, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return progress, err
	}
	for {
		state, err := sdk.GetLoadState(ctx, cfg.Collection, nil)
		if err != nil {
			return progress, safeError(ErrSchema, err, ctx)
		}
		if err := contextError(ctx); err != nil {
			return progress, err
		}
		if state == entity.LoadStateLoaded {
			break
		}
		if state != entity.LoadStateLoading && state != entity.LoadStateNotLoad {
			return progress, ErrNotReady
		}
		if err := waitMilvusState(ctx); err != nil {
			return progress, err
		}
	}
	if err := (milvusAdapter{client: sdk, config: cfg}).checkSchema(ctx); err != nil {
		return progress, err
	}
	if err := contextError(ctx); err != nil {
		return progress, err
	}
	progress.Ready = true
	return progress, nil
}

func waitMilvusState(ctx context.Context) error {
	timer := time.NewTimer(25 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return contextError(ctx)
	}
}
