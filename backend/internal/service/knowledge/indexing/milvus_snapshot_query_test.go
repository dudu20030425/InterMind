package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-proto/go-api/v2/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v2/schemapb"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// A stateful protobuf service, not a call-number-scripted DTO mock. Query
// interprets the requested fields, validated expressions and actual limits.
// When attached to an e2eSDK it reads exactly the map written by SDK Upsert
// and searched by the existing exact-COSINE Mock.
type r1MilvusServer struct {
	milvuspb.UnimplementedMilvusServiceServer
	mu         sync.Mutex
	cfg        ImportConfig
	schema     *entity.Schema
	exists     bool
	indexes    []entity.Index
	indexState commonpb.IndexState
	loadState  commonpb.LoadState
	rows       []StoredRecord
	shared     *e2eSDK
	queries    []*milvuspb.QueryRequest
	steps      []string
	flushes    int
	fault      func(*milvuspb.QueryRequest, *milvuspb.QueryResults)
	queryError func(*milvuspb.QueryRequest) error
	hook       func(context.Context, string) error
	loadStatus *commonpb.Status
}

func newR1Server(t *testing.T, n int) *r1MilvusServer {
	t.Helper()
	bs := e2ePublicBundles(t)
	m := manifestFor(t, "r1-offline", "r1_collection", bs...)
	cfg := importConfig(m, m.Documents[0])
	schema, err := ExpectedSchema(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := prepareRecords(bs[0], cfg)
	if err != nil {
		t.Fatal(err)
	}
	idx, _ := entity.NewIndexHNSW(entity.COSINE, 16, 100)
	s := &r1MilvusServer{cfg: cfg, schema: schema, exists: true, indexes: []entity.Index{idx}, indexState: commonpb.IndexState_Finished, loadState: commonpb.LoadState_LoadStateLoaded}
	for i := 0; i < n; i++ {
		var md recordMetadata
		_ = json.Unmarshal(rs[0].Metadata, &md)
		md.Document.DocumentID = domain.DocumentID(fmt.Sprintf("%064x", 10000+i/4096))
		raw, _ := json.Marshal(md)
		r := StoredRecord{ChunkID: domain.ChunkID(fmt.Sprintf("%064x", i+1)), Content: rs[0].Content, Metadata: raw, Vector: []float32{1, 0, 0}}
		s.rows = append(s.rows, r)
	}
	return s
}

func (s *r1MilvusServer) enter(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("mock requires finite RPC deadline")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("dbname")) != 1 || md.Get("dbname")[0] != s.cfg.Database {
		return errors.New("mock database binding mismatch")
	}
	s.mu.Lock()
	s.steps = append(s.steps, op)
	hook := s.hook
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, op)
	}
	return ctx.Err()
}

func (s *r1MilvusServer) DescribeCollection(ctx context.Context, r *milvuspb.DescribeCollectionRequest) (*milvuspb.DescribeCollectionResponse, error) {
	if err := s.enter(ctx, "DescribeCollection"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &milvuspb.DescribeCollectionResponse{Status: &commonpb.Status{}, CollectionID: 1, Schema: s.schema.ProtoMessage(), ConsistencyLevel: commonpb.ConsistencyLevel_Bounded}, nil
}
func (s *r1MilvusServer) HasCollection(ctx context.Context, r *milvuspb.HasCollectionRequest) (*milvuspb.BoolResponse, error) {
	if err := s.enter(ctx, "HasCollection"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &milvuspb.BoolResponse{Status: &commonpb.Status{}, Value: s.exists}, nil
}
func (s *r1MilvusServer) CreateCollection(ctx context.Context, r *milvuspb.CreateCollectionRequest) (*commonpb.Status, error) {
	if err := s.enter(ctx, "CreateCollection"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exists {
		return nil, errors.New("mock refuses overwrite")
	}
	var schema schemapb.CollectionSchema
	if err := proto.Unmarshal(r.GetSchema(), &schema); err != nil {
		return nil, err
	}
	s.schema = entity.NewSchema().ReadProto(&schema)
	s.exists = true
	return &commonpb.Status{}, nil
}
func (s *r1MilvusServer) DescribeIndex(ctx context.Context, r *milvuspb.DescribeIndexRequest) (*milvuspb.DescribeIndexResponse, error) {
	if err := s.enter(ctx, "DescribeIndex"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.indexes) == 0 {
		return &milvuspb.DescribeIndexResponse{Status: &commonpb.Status{ErrorCode: commonpb.ErrorCode_IndexNotExist}}, nil
	}
	var ds []*milvuspb.IndexDescription
	for _, idx := range s.indexes {
		ds = append(ds, &milvuspb.IndexDescription{IndexName: "vector_index", FieldName: "vector", Params: entity.MapKvPairs(idx.Params()), State: s.indexState})
	}
	return &milvuspb.DescribeIndexResponse{Status: &commonpb.Status{}, IndexDescriptions: ds}, nil
}
func (s *r1MilvusServer) CreateIndex(ctx context.Context, r *milvuspb.CreateIndexRequest) (*commonpb.Status, error) {
	if err := s.enter(ctx, "CreateIndex"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := entity.KvPairsMap(r.GetExtraParams())
	s.indexes = []entity.Index{entity.NewGenericIndex("vector_index", entity.IndexType(p["index_type"]), p)}
	return &commonpb.Status{}, nil
}
func (s *r1MilvusServer) GetIndexState(ctx context.Context, r *milvuspb.GetIndexStateRequest) (*milvuspb.GetIndexStateResponse, error) {
	if err := s.enter(ctx, "GetIndexState"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &milvuspb.GetIndexStateResponse{Status: &commonpb.Status{}, State: s.indexState}, nil
}
func (s *r1MilvusServer) LoadCollection(ctx context.Context, r *milvuspb.LoadCollectionRequest) (*commonpb.Status, error) {
	if err := s.enter(ctx, "LoadCollection"); err != nil {
		return nil, err
	}
	return &commonpb.Status{}, nil
}
func (s *r1MilvusServer) GetLoadState(ctx context.Context, r *milvuspb.GetLoadStateRequest) (*milvuspb.GetLoadStateResponse, error) {
	if err := s.enter(ctx, "GetLoadState"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.loadStatus
	if status == nil {
		status = &commonpb.Status{}
	}
	return &milvuspb.GetLoadStateResponse{Status: status, State: s.loadState}, nil
}
func (s *r1MilvusServer) Flush(ctx context.Context, r *milvuspb.FlushRequest) (*milvuspb.FlushResponse, error) {
	if err := s.enter(ctx, "Flush"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushes++
	return &milvuspb.FlushResponse{Status: &commonpb.Status{}, CollSegIDs: map[string]*schemapb.LongArray{s.cfg.Collection: {Data: []int64{1}}}, CollFlushTs: map[string]uint64{s.cfg.Collection: 100}}, nil
}
func (s *r1MilvusServer) GetFlushState(ctx context.Context, r *milvuspb.GetFlushStateRequest) (*milvuspb.GetFlushStateResponse, error) {
	if err := s.enter(ctx, "GetFlushState"); err != nil {
		return nil, err
	}
	return &milvuspb.GetFlushStateResponse{Status: &commonpb.Status{}, Flushed: true}, nil
}

func (s *r1MilvusServer) readRows() []StoredRecord {
	if s.shared != nil {
		s.shared.mu.Lock()
		defer s.shared.mu.Unlock()
		out := []StoredRecord{}
		for _, r := range s.shared.rows[s.cfg.Collection] {
			out = append(out, cloneStored(r))
		}
		return out
	}
	out := make([]StoredRecord, len(s.rows))
	for i, r := range s.rows {
		out[i] = cloneStored(r)
	}
	return out
}
func (s *r1MilvusServer) Query(ctx context.Context, q *milvuspb.QueryRequest) (*milvuspb.QueryResults, error) {
	if err := s.enter(ctx, "Query"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queryError != nil {
		if err := s.queryError(q); err != nil {
			return nil, err
		}
	}
	if q.GetCollectionName() != s.cfg.Collection || len(q.GetPartitionNames()) != 0 || q.GetGuaranteeTimestamp() != client.StrongTimestamp {
		return nil, errors.New("mock rejects route or non-Strong query")
	}
	params := entity.KvPairsMap(q.GetQueryParams())
	if _, ok := params["offset"]; ok {
		return nil, errors.New("offset forbidden")
	}
	if _, ok := params["iterator"]; ok {
		return nil, errors.New("iterator forbidden")
	}
	s.queries = append(s.queries, proto.Clone(q).(*milvuspb.QueryRequest))
	rows := s.readRows()
	sort.Slice(rows, func(i, j int) bool { return rows[i].ChunkID < rows[j].ChunkID })
	var cols []entity.Column
	if reflect.DeepEqual(q.GetOutputFields(), []string{"count(*)"}) {
		if q.GetExpr() != "" || len(q.GetQueryParams()) != 0 {
			return nil, errors.New("invalid count request")
		}
		cols = []entity.Column{entity.NewColumnInt64("count(*)", []int64{int64(len(rows))})}
	} else {
		limit, err := strconv.Atoi(params["limit"])
		if err != nil || limit < 1 {
			return nil, errors.New("query needs limit")
		}
		if reflect.DeepEqual(q.GetOutputFields(), []string{"id"}) {
			if q.GetExpr() != "" || limit != 8193 {
				return nil, errors.New("invalid whole PK query")
			}
		} else {
			if !reflect.DeepEqual(q.GetOutputFields(), []string{"id", "content", "metadata", "vector"}) || !strings.HasPrefix(q.GetExpr(), "id in ") {
				return nil, errors.New("invalid batch request")
			}
			var ids []string
			if json.Unmarshal([]byte(strings.TrimPrefix(q.GetExpr(), "id in ")), &ids) != nil || len(ids) == 0 || len(ids) > 64 || limit != len(ids)+1 {
				return nil, errors.New("invalid batch size/limit")
			}
			set := map[string]bool{}
			for _, id := range ids {
				if !digestID(id) {
					return nil, errors.New("unvalidated expression")
				}
				set[id] = true
			}
			filtered := rows[:0]
			for _, r := range rows {
				if set[string(r.ChunkID)] {
					filtered = append(filtered, r)
				}
			}
			rows = filtered
		}
		if len(rows) > limit {
			rows = rows[:limit]
		}
		// Always return in reverse order to disprove order assumptions.
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
		var ids, contents []string
		var md [][]byte
		var vec [][]float32
		for _, r := range rows {
			ids = append(ids, string(r.ChunkID))
			contents = append(contents, r.Content)
			md = append(md, r.Metadata)
			vec = append(vec, r.Vector)
		}
		cols = []entity.Column{entity.NewColumnVarChar("id", ids)}
		if len(q.GetOutputFields()) == 4 {
			cols = append(cols, entity.NewColumnVarChar("content", contents), entity.NewColumnJSONBytes("metadata", md), entity.NewColumnFloatVector("vector", s.cfg.Profile.Dimension, vec))
		}
	}
	response := &milvuspb.QueryResults{Status: &commonpb.Status{}}
	for _, col := range cols {
		response.FieldsData = append(response.FieldsData, col.FieldData())
	}
	if s.fault != nil {
		s.fault(q, response)
	}
	return response, nil
}

func r1DialConfig(t *testing.T, s *r1MilvusServer) (context.Context, client.Config) {
	t.Helper()
	listener := bufconn.Listen(4 << 20)
	server := grpc.NewServer()
	milvuspb.RegisterMilvusServiceServer(server, s)
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(func() { cancel(); server.Stop(); _ = listener.Close(); <-done })
	return ctx, client.Config{Address: "127.0.0.1:1", DBName: s.cfg.Database, DisableConn: true, DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) })}}
}
func r1Backend(t *testing.T, s *r1MilvusServer) (*MilvusVerificationBackend, context.Context) {
	t.Helper()
	ctx, cfg := r1DialConfig(t, s)
	c, err := NewMilvusSnapshotClient(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	b, err := NewMilvusVerificationBackend(s.cfg, c)
	if err != nil {
		t.Fatal(err)
	}
	return b, ctx
}
func r1Target(s *r1MilvusServer) VerificationTarget {
	return VerificationTarget{Scope: s.cfg.Scope, Database: s.cfg.Database, Collection: s.cfg.Collection, Profile: s.cfg.Profile}
}

func TestMilvusR1VectorRemainderPublicGuard(t *testing.T) {
	s := newR1Server(t, 2)
	s.fault = func(q *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
		if len(q.GetOutputFields()) == 4 {
			v := r.FieldsData[3].GetVectors().GetFloatVector()
			v.Data = append(v.Data, float32(math.NaN()))
		}
	}
	ctx, cfg := r1DialConfig(t, s)
	bare, err := client.NewClient(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bare.Close() })
	ids := []string{string(s.rows[0].ChunkID), string(s.rows[1].ChunkID)}
	rs, err := bare.Query(ctx, s.cfg.Collection, nil, snapshotExpr(ids), []string{"id", "content", "metadata", "vector"}, client.WithLimit(3), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil || len(rs) != 4 || rs[3].Len() != 2 || rs[3].(*entity.ColumnFloatVector).Dim() != 3 {
		t.Fatal("SDK truncation not reproduced", err)
	}
	for _, v := range rs[3].(*entity.ColumnFloatVector).Data() {
		if len(v) != 3 || math.IsNaN(float64(v[0])) {
			t.Fatal("unexpected visible tail")
		}
	}
	t.Log("REPRODUCED: raw vector flat length=7, dim=3, trailing NaN; bare SDK Query returns two finite dimension-3 vectors without error; post-conversion count/ID/length gates alone cannot see the discarded float")
	b, ctx := r1Backend(t, s)
	snap, err := b.Snapshot(ctx, r1Target(s))
	if err == nil || !reflect.DeepEqual(snap, StorageSnapshot{}) {
		t.Fatal("public response guard failed", err)
	}
	t.Logf("GUARD REJECTED before FieldDataColumn: snapshot=%+v error=%v", snap, err)
}

func TestMilvusR1CompleteQueryProtocol(t *testing.T) {
	for _, n := range []int{0, 1, 64, 65, 137, 8192} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			s := newR1Server(t, n)
			b, ctx := r1Backend(t, s)
			snap, err := b.Snapshot(ctx, r1Target(s))
			if err != nil || !snap.Complete || len(snap.Records) != n {
				t.Fatal("snapshot", err, len(snap.Records))
			}
			if s.flushes != 1 || len(s.queries) != 3+(n+63)/64 {
				t.Fatal("counts", s.flushes, len(s.queries))
			}
			if s.steps[0] != "Flush" {
				t.Fatal("flush must precede reads")
			}
			flushed := false
			for _, step := range s.steps {
				if step == "GetFlushState" {
					flushed = true
				}
				if step == "Query" {
					if !flushed {
						t.Fatal("async flush used")
					}
					break
				}
			}
			for i, r := range snap.Records {
				if i > 0 && snap.Records[i-1].ChunkID >= r.ChunkID {
					t.Fatal("not deterministic")
				}
				if !reflect.DeepEqual(r, s.rows[i]) {
					t.Fatal("record changed")
				}
			}
			if n > 0 {
				snap.Records[0].Metadata[0] = 'x'
				snap.Records[0].Vector[0] = 99
				again, err := b.Snapshot(ctx, r1Target(s))
				if err != nil || !reflect.DeepEqual(again.Records[0], s.rows[0]) {
					t.Fatal("ownership", err)
				}
			}
			t.Logf("PROTOCOL n=%d first_snapshot_queries=%d flush=1 Strong=explicit id_limit=8193 max_batch=64 shuffled_response=accepted empty_PK_column=required", n, 3+(n+63)/64)
			if n == 1 {
				for _, q := range s.queries[:4] {
					t.Logf("WIRE expr=%q fields=%v guarantee=%d params=%v", q.GetExpr(), q.GetOutputFields(), q.GetGuaranteeTimestamp(), q.GetQueryParams())
				}
			}
		})
	}
}
