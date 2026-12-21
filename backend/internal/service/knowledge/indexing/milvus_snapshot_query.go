package indexing

import (
	"context"
	"encoding/json"
	"sort"

	grpc_retry "github.com/grpc-ecosystem/go-grpc-middleware/retry"
	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-proto/go-api/v2/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v2/schemapb"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MilvusSnapshotSDK is a subset of the pinned SDK, not another storage DTO.
// Insert is inherited solely to reuse the existing schema checker.
type MilvusSnapshotSDK interface {
	SDKClient
	Close() error
	HasCollection(context.Context, string) (bool, error)
	CreateCollection(context.Context, *entity.Schema, int32, ...client.CreateCollectionOption) error
	CreateIndex(context.Context, string, string, entity.Index, bool, ...client.IndexOption) error
	GetIndexState(context.Context, string, string, ...client.IndexOption) (entity.IndexState, error)
	LoadCollection(context.Context, string, bool, ...client.LoadCollectionOption) error
	GetLoadState(context.Context, string, []string) (entity.LoadState, error)
	Flush(context.Context, string, bool, ...client.FlushOption) error
	Query(context.Context, string, []string, string, []string, ...client.SearchQueryOptionFunc) (client.ResultSet, error)
}

var _ MilvusSnapshotSDK = (client.Client)(nil)

const errMilvusIndexAbsent indexError = "indexing: index explicitly absent"

// MilvusSnapshotClient owns a dedicated fixed-DB client. It never exposes the
// underlying SDK, UsingDatabase, raw Query, partitions or caller expressions.
// Trusted DialOptions must not mutate replies after the response guard.
type MilvusSnapshotClient struct {
	database string
	sdk      MilvusSnapshotSDK
}

// NewMilvusSnapshotClient is trusted initialization; only tests call it during
// this stage, using bufconn. The public gRPC interceptor sees raw FieldData
// before SDK v2.4.2 can silently discard a FloatVector remainder.
func NewMilvusSnapshotClient(ctx context.Context, cfg client.Config) (*MilvusSnapshotClient, error) {
	if err := snapshotContext(ctx); err != nil {
		return nil, err
	}
	if !physicalName(cfg.DBName) {
		return nil, ErrConfig
	}
	options := cfg.DialOptions
	if options == nil {
		options = client.DefaultGrpcOpts
	}
	cfg.DialOptions = append(append([]grpc.DialOption{}, options...), grpc.WithDisableRetry(), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(4<<20)), grpc.WithChainUnaryInterceptor(snapshotResponseGuard))
	// The SDK installs retry interceptors unconditionally. Public per-call
	// Disable below and a private zero rate-limit policy prevent RPC replay.
	cfg.RetryRateLimit = &client.RetryRateLimitOption{}
	sdk, err := client.NewClient(ctx, cfg)
	if err != nil {
		return nil, snapshotRPCError(ErrConfig, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		_ = sdk.Close()
		return nil, err
	}
	return &MilvusSnapshotClient{database: cfg.DBName, sdk: sdk}, nil
}

func (c *MilvusSnapshotClient) Close() error {
	if c == nil || nilValue(c.sdk) {
		return ErrConfig
	}
	if c.sdk.Close() != nil {
		return ErrConfig
	}
	return nil
}

func snapshotContext(ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		return ErrConfig
	}
	return nil
}

// A remote gRPC deadline may arrive before the local context timer fires.
// Normalize its public status code before the existing safeError helper can
// discard that identity. No remote message or arbitrary cause is retained.
func snapshotRPCError(kind error, raw error, ctx context.Context) error {
	switch status.Code(raw) {
	case codes.Canceled:
		return safeError(kind, context.Canceled, ctx)
	case codes.DeadlineExceeded:
		return safeError(kind, context.DeadlineExceeded, ctx)
	default:
		return safeError(kind, raw, ctx)
	}
}

func snapshotResponseGuard(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	opts = append(opts, grpc_retry.Disable())
	if err := invoke(ctx, method, req, reply, cc, opts...); err != nil {
		return snapshotRPCError(ErrVerification, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	// Preserve explicit absence before SDK handleRespStatus erases its code.
	if r, ok := reply.(*milvuspb.DescribeIndexResponse); ok && r != nil && r.GetStatus().GetErrorCode() == commonpb.ErrorCode_IndexNotExist {
		if len(r.GetIndexDescriptions()) != 0 {
			return ErrSchema
		}
		return errMilvusIndexAbsent
	}
	// SDK GetLoadState ignores Status; validate concrete protocol status here.
	if r, ok := reply.(interface{ GetStatus() *commonpb.Status }); ok {
		if r.GetStatus() == nil || r.GetStatus().GetErrorCode() != commonpb.ErrorCode_Success || r.GetStatus().GetCode() != 0 {
			return ErrVerification
		}
	}
	q, ok := req.(*milvuspb.QueryRequest)
	if !ok {
		return nil
	}
	r, ok := reply.(*milvuspb.QueryResults)
	if !ok || r == nil || r.GetStatus() == nil {
		return ErrVerification
	}
	if r.GetStatus().GetErrorCode() != commonpb.ErrorCode_Success || r.GetStatus().GetCode() != 0 {
		return ErrVerification
	}
	return validateSnapshotWire(q.GetOutputFields(), r.GetFieldsData())
}

// Validate only this protocol's three query shapes, including empty columns.
// No repair, filtering, truncation or vector normalization is permitted.
func validateSnapshotWire(outputs []string, fields []*schemapb.FieldData) error {
	if len(outputs) != len(fields) || len(fields) == 0 {
		return ErrVerification
	}
	want := map[string]bool{}
	for _, name := range outputs {
		if want[name] {
			return ErrVerification
		}
		want[name] = true
	}
	rows := -1
	for _, fd := range fields {
		if fd == nil || !want[fd.GetFieldName()] || fd.GetIsDynamic() {
			return ErrVerification
		}
		delete(want, fd.GetFieldName())
		n := -1
		switch fd.GetFieldName() {
		case "count(*)":
			if len(fields) != 1 || fd.GetType() != schemapb.DataType_Int64 || fd.GetScalars().GetLongData() == nil {
				return ErrVerification
			}
			n = len(fd.GetScalars().GetLongData().GetData())
		case "id", "content":
			if fd.GetType() != schemapb.DataType_VarChar || fd.GetScalars().GetStringData() == nil {
				return ErrVerification
			}
			n = len(fd.GetScalars().GetStringData().GetData())
			for _, v := range fd.GetScalars().GetStringData().GetData() {
				if len(v) > 4096 {
					return ErrResourceLimit
				}
			}
		case "metadata":
			if fd.GetType() != schemapb.DataType_JSON || fd.GetScalars().GetJsonData() == nil {
				return ErrVerification
			}
			n = len(fd.GetScalars().GetJsonData().GetData())
			for _, v := range fd.GetScalars().GetJsonData().GetData() {
				if len(v) > MaxMetadataBytes {
					return ErrResourceLimit
				}
			}
		case "vector":
			v := fd.GetVectors()
			dim := v.GetDim()
			if fd.GetType() != schemapb.DataType_FloatVector || dim < 1 || dim > MaxDimension || v.GetFloatVector() == nil {
				return ErrVerification
			}
			flat := v.GetFloatVector().GetData()
			if int64(len(flat))%dim != 0 {
				return ErrVerification
			}
			n = len(flat) / int(dim)
		default:
			return ErrVerification
		}
		if n > MaxGenerationChunks || rows >= 0 && rows != n {
			return ErrVerification
		}
		rows = n
	}
	return nil
}

func (c *MilvusSnapshotClient) query(ctx context.Context, collection, expr string, outputs []string, limit int) (client.ResultSet, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	opts := []client.SearchQueryOptionFunc{client.WithSearchQueryConsistencyLevel(entity.ClStrong)}
	if limit > 0 {
		opts = append(opts, client.WithLimit(int64(limit)))
	}
	rs, err := c.sdk.Query(ctx, collection, nil, expr, outputs, opts...)
	if err != nil {
		return nil, safeError(ErrVerification, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	return rs, nil
}

func (c *MilvusSnapshotClient) count(ctx context.Context, collection string) (int, error) {
	rs, err := c.query(ctx, collection, "", []string{"count(*)"}, 0)
	if err != nil {
		return 0, err
	}
	if len(rs) != 1 || nilValue(rs[0]) || rs[0].Name() != "count(*)" || rs[0].Type() != entity.FieldTypeInt64 || rs[0].Len() != 1 {
		return 0, ErrVerification
	}
	v, err := rs[0].GetAsInt64(0)
	if err != nil || v < 0 {
		return 0, ErrVerification
	}
	if v > MaxGenerationChunks {
		return 0, ErrResourceLimit
	}
	return int(v), nil
}

func (c *MilvusSnapshotClient) ids(ctx context.Context, collection string, n int) ([]string, error) {
	rs, err := c.query(ctx, collection, "", []string{"id"}, MaxGenerationChunks+1)
	if err != nil {
		return nil, err
	}
	if len(rs) != 1 || nilValue(rs[0]) || rs[0].Name() != "id" || rs[0].Type() != entity.FieldTypeVarChar {
		return nil, ErrVerification
	}
	if rs[0].Len() > MaxGenerationChunks {
		return nil, ErrResourceLimit
	}
	if rs[0].Len() != n {
		return nil, ErrVerification
	}
	ids := make([]string, n)
	seen := map[string]bool{}
	for i := range ids {
		id, err := rs[0].GetAsString(i)
		if err != nil || !digestID(id) || seen[id] {
			return nil, ErrVerification
		}
		ids[i] = id
		seen[id] = true
	}
	sort.Strings(ids)
	return ids, contextError(ctx)
}

func snapshotExpr(ids []string) string { b, _ := json.Marshal(ids); return "id in " + string(b) }
