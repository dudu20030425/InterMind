package indexing

import (
	"context"
	"io"
	"net"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-proto/go-api/v2/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v2/schemapb"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

// Deliberately only a source-interface check and a reproducer. A production
// VerificationBackend must not assert Complete on the false EOF shown below.
type stage452AQuerySDK interface {
	UsingDatabase(context.Context, string) error
	CreateCollection(context.Context, *entity.Schema, int32, ...client.CreateCollectionOption) error
	HasCollection(context.Context, string) (bool, error)
	DescribeCollection(context.Context, string) (*entity.Collection, error)
	CreateIndex(context.Context, string, string, entity.Index, bool, ...client.IndexOption) error
	DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error)
	GetIndexState(context.Context, string, string, ...client.IndexOption) (entity.IndexState, error)
	LoadCollection(context.Context, string, bool, ...client.LoadCollectionOption) error
	GetLoadState(context.Context, string, []string) (entity.LoadState, error)
	Flush(context.Context, string, bool, ...client.FlushOption) error
	Query(context.Context, string, []string, string, []string, ...client.SearchQueryOptionFunc) (client.ResultSet, error)
	QueryIterator(context.Context, *client.QueryIteratorOption) (*client.QueryIterator, error)
	Search(context.Context, string, []string, string, []string, []entity.Vector, string, entity.MetricType, int, entity.SearchParam, ...client.SearchQueryOptionFunc) ([]client.SearchResult, error)
}

var _ stage452AQuerySDK = (client.Client)(nil)

type stage452AMemoryServer struct {
	milvuspb.UnimplementedMilvusServiceServer
	mu        sync.Mutex
	schema    *entity.Schema
	rows      []record
	malformed bool
	requests  []*milvuspb.QueryRequest
}

func (s *stage452AMemoryServer) DescribeCollection(ctx context.Context, req *milvuspb.DescribeCollectionRequest) (*milvuspb.DescribeCollectionResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &milvuspb.DescribeCollectionResponse{Status: &commonpb.Status{}, CollectionID: 1, Schema: s.schema.ProtoMessage(), ConsistencyLevel: commonpb.ConsistencyLevel_Strong}, nil
}

func (s *stage452AMemoryServer) Query(ctx context.Context, req *milvuspb.QueryRequest) (*milvuspb.QueryResults, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	var ids, contents []string
	var metadata [][]byte
	var vectors [][]float32
	for _, r := range s.rows {
		ids = append(ids, string(r.ChunkID))
		contents = append(contents, r.Content)
		metadata = append(metadata, r.Metadata)
		vectors = append(vectors, r.Vector)
	}
	if req.GetExpr() != "" {
		if s.malformed {
			ids = nil // Invalid terminal response: only the PK column is empty.
		} else {
			ids, contents, metadata, vectors = nil, nil, nil, nil
		}
	}
	columns := []entity.Column{entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", contents), entity.NewColumnJSONBytes("metadata", metadata), entity.NewColumnFloatVector("vector", 3, vectors)}
	fields := make([]*schemapb.FieldData, len(columns))
	for i, col := range columns {
		fields[i] = col.FieldData()
	}
	return &milvuspb.QueryResults{Status: &commonpb.Status{}, FieldsData: fields}, nil
}

// All transport stays inside bufconn's memory buffer. No TCP listener, real
// Milvus, DNS lookup, Docker, credentials or external endpoint is used.
func stage452AClient(t *testing.T, malformed bool) (client.Client, *stage452AMemoryServer, context.Context) {
	t.Helper()
	bs := e2ePublicBundles(t)
	m := manifestFor(t, "stage452a-protocol", "stage452a_protocol", bs...)
	schema, err := ExpectedSchema(importConfig(m, m.Documents[0]))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := prepareRecords(bs[0], importConfig(m, m.Documents[0]))
	if err != nil || len(rows) != 2 {
		t.Fatal("synthetic document rows", err)
	}
	rows[0].Vector, rows[1].Vector = []float32{1, 0, 0}, []float32{0, 1, 0}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ChunkID < rows[j].ChunkID })
	mock := &stage452AMemoryServer{schema: schema, rows: rows, malformed: malformed}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	milvuspb.RegisterMilvusServiceServer(server, mock)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(func() { cancel(); server.Stop(); _ = listener.Close(); <-done })
	sdk, err := client.NewClient(ctx, client.Config{Address: "127.0.0.1:1", DBName: "stage452a_memory_only", DisableConn: true, DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) })}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sdk.Close() })
	return sdk, mock, ctx
}

func TestMilvus452AQueryIteratorNormalProtocol(t *testing.T) {
	sdk, mock, ctx := stage452AClient(t, false)
	fields := []string{"id", "content", "metadata", "vector"}
	it, err := sdk.QueryIterator(ctx, client.NewQueryIteratorOption(mock.schema.CollectionName).WithOutputFields(fields...).WithBatchSize(2))
	if err != nil {
		t.Fatal(err)
	}
	page, err := it.Next(ctx)
	if err != nil || len(page) != 4 || page.Len() != 2 {
		t.Fatal("normal first page", err)
	}
	for _, c := range page {
		if c.Len() != 2 {
			t.Fatal("normal column length")
		}
	}
	if _, err := it.Next(ctx); err != io.EOF {
		t.Fatal("expected SDK's normal end", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.requests) != 2 {
		t.Fatal("expected initial query and exhaustion query")
	}
	for _, req := range mock.requests {
		if req.GetCollectionName() != mock.schema.CollectionName || len(req.GetPartitionNames()) != 0 || !reflect.DeepEqual(req.GetOutputFields(), fields) || req.GetGuaranteeTimestamp() != client.StrongTimestamp {
			t.Fatal("unexpected query routing, outputs or consistency")
		}
		t.Logf("SDK_QUERY collection=%s expr=%q guarantee_timestamp=%d params=%v", req.GetCollectionName(), req.GetExpr(), req.GetGuaranteeTimestamp(), req.GetQueryParams())
	}
	t.Log("NORMAL: real SDK returns two real ResultSet rows, then io.EOF; Strong inherited from described Collection")
}

func TestMilvus452AQueryIteratorFalseEOFReproduction(t *testing.T) {
	sdk, mock, ctx := stage452AClient(t, true)
	fields := []string{"id", "content", "metadata", "vector"}
	// Confirm the actual public Query parser accepts the inconsistent response.
	page, err := sdk.Query(ctx, mock.schema.CollectionName, nil, `id > ""`, fields, client.WithLimit(2), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil || len(page) != 4 {
		t.Fatal("SDK did not reproduce accepted malformed page", err)
	}
	lens := []int{page[0].Len(), page[1].Len(), page[2].Len(), page[3].Len()}
	if !reflect.DeepEqual(lens, []int{0, 2, 2, 2}) {
		t.Fatal("unexpected malformed response lengths", lens)
	}
	it, err := sdk.QueryIterator(ctx, client.NewQueryIteratorOption(mock.schema.CollectionName).WithOutputFields(fields...).WithBatchSize(2))
	if err != nil {
		t.Fatal("SDK rejected malformed page during iterator creation", err)
	}
	page, err = it.Next(ctx)
	if err != nil || len(page) != 4 || page.Len() != 2 {
		t.Fatal("expected valid first page before malformed terminal page", err)
	}
	for _, column := range page {
		if column.Len() != 2 {
			t.Fatal("first page must have consistent column lengths")
		}
	}
	page, err = it.Next(ctx)
	if err != io.EOF || page != nil {
		t.Fatal("expected false EOF hidden before consumer validation", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.requests) != 3 {
		t.Fatal("expected direct Query + iterator initialization + terminal query")
	}
	t.Logf("REPRODUCED BLOCKER: valid first page has 2 rows; direct Query accepted terminal column lengths=%v; real QueryIterator.Next returned result=nil, err=io.EOF; %d total in-memory Query RPCs", lens, len(mock.requests))
	t.Log("PASS means the SDK limitation was reproduced; it is NOT acceptance of a VerificationBackend or Complete=true")
}
