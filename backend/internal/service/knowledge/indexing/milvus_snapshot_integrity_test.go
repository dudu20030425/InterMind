package indexing

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-proto/go-api/v2/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v2/schemapb"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func r1Field(r *milvuspb.QueryResults, name string) *schemapb.FieldData {
	for _, f := range r.FieldsData {
		if f.GetFieldName() == name {
			return f
		}
	}
	return nil
}
func r1BadSnapshot(t *testing.T, snap StorageSnapshot, err error) {
	t.Helper()
	if err == nil || !reflect.DeepEqual(snap, StorageSnapshot{}) {
		t.Fatal("partial/success snapshot on failure", snap.Complete, len(snap.Records), err)
	}
	for _, secret := range []string{"password", "private://", "secret-content"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatal("raw external error leaked", err)
		}
	}
}

func TestMilvusR1MalformedResponses(t *testing.T) {
	cases := []struct {
		name, phase string
		mutate      func(*milvuspb.QueryResults)
	}{
		{"count_missing", "count", func(r *milvuspb.QueryResults) { r.FieldsData = nil }},
		{"count_duplicate", "count", func(r *milvuspb.QueryResults) { r.FieldsData = append(r.FieldsData, r.FieldsData[0]) }},
		{"count_name", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].FieldName = "count" }},
		{"count_type", "count", func(r *milvuspb.QueryResults) {
			r.FieldsData = []*schemapb.FieldData{entity.NewColumnInt32("count(*)", []int32{2}).FieldData()}
		}},
		{"count_negative", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].GetScalars().GetLongData().Data = []int64{-1} }},
		{"count_empty", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].GetScalars().GetLongData().Data = nil }},
		{"count_multiple", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].GetScalars().GetLongData().Data = []int64{2, 2} }},
		{"count_over_capacity", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].GetScalars().GetLongData().Data = []int64{8193} }},
		{"count_pk_mismatch", "count", func(r *milvuspb.QueryResults) { r.FieldsData[0].GetScalars().GetLongData().Data = []int64{3} }},
		{"status_nil", "count", func(r *milvuspb.QueryResults) { r.Status = nil }},
		{"status_failed", "count", func(r *milvuspb.QueryResults) {
			r.Status = &commonpb.Status{ErrorCode: commonpb.ErrorCode_UnexpectedError, Reason: "password private:// secret-content"}
		}},
		{"status_numeric_failed", "count", func(r *milvuspb.QueryResults) { r.Status = &commonpb.Status{Code: 99, Reason: "password"} }},
		{"pk_missing", "ids", func(r *milvuspb.QueryResults) { r.FieldsData = nil }},
		{"pk_type", "ids", func(r *milvuspb.QueryResults) {
			r.FieldsData = []*schemapb.FieldData{entity.NewColumnInt64("id", []int64{1, 2}).FieldData()}
		}},
		{"pk_truncated", "ids", func(r *milvuspb.QueryResults) { f := r.FieldsData[0].GetScalars().GetStringData(); f.Data = f.Data[:1] }},
		{"pk_duplicate", "ids", func(r *milvuspb.QueryResults) {
			f := r.FieldsData[0].GetScalars().GetStringData()
			f.Data[1] = f.Data[0]
		}},
		{"pk_illegal", "ids", func(r *milvuspb.QueryResults) {
			r.FieldsData[0].GetScalars().GetStringData().Data[0] = strings.Repeat("A", 64)
		}},
		{"pk_over_capacity", "ids", func(r *milvuspb.QueryResults) {
			r.FieldsData[0].GetScalars().GetStringData().Data = make([]string, 8193)
		}},
		{"batch_missing_field", "batch", func(r *milvuspb.QueryResults) { r.FieldsData = r.FieldsData[:3] }},
		{"batch_duplicate_field", "batch", func(r *milvuspb.QueryResults) { r.FieldsData[1] = r.FieldsData[0] }},
		{"batch_wrong_type", "batch", func(r *milvuspb.QueryResults) {
			r.FieldsData[1] = entity.NewColumnInt64("content", []int64{1, 2}).FieldData()
		}},
		{"batch_nil_field", "batch", func(r *milvuspb.QueryResults) { r.FieldsData[0] = nil }},
		{"batch_original_0_2_2_2", "batch", func(r *milvuspb.QueryResults) { r1Field(r, "id").GetScalars().GetStringData().Data = nil }},
		{"batch_other_length_mismatch", "batch", func(r *milvuspb.QueryResults) {
			f := r1Field(r, "content").GetScalars().GetStringData()
			f.Data = f.Data[:1]
		}},
		{"batch_missing_rows", "batch", func(r *milvuspb.QueryResults) {
			r.FieldsData[0] = entity.NewColumnVarChar("id", nil).FieldData()
			r.FieldsData[1] = entity.NewColumnVarChar("content", nil).FieldData()
			r.FieldsData[2] = entity.NewColumnJSONBytes("metadata", nil).FieldData()
			r.FieldsData[3] = entity.NewColumnFloatVector("vector", 3, nil).FieldData()
		}},
		{"batch_unknown_key", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "id").GetScalars().GetStringData().Data[0] = strings.Repeat("f", 64)
		}},
		{"batch_duplicate_key", "batch", func(r *milvuspb.QueryResults) {
			f := r1Field(r, "id").GetScalars().GetStringData()
			f.Data[1] = f.Data[0]
		}},
		{"batch_extra_row", "batch", func(r *milvuspb.QueryResults) {
			for _, f := range r.FieldsData {
				switch f.FieldName {
				case "id", "content":
					a := f.GetScalars().GetStringData()
					a.Data = append(a.Data, a.Data[0])
				case "metadata":
					a := f.GetScalars().GetJsonData()
					a.Data = append(a.Data, a.Data[0])
				case "vector":
					a := f.GetVectors().GetFloatVector()
					a.Data = append(a.Data, a.Data[:3]...)
				}
			}
		}},
		{"content_empty", "batch", func(r *milvuspb.QueryResults) { r1Field(r, "content").GetScalars().GetStringData().Data[0] = " " }},
		{"content_capacity", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "content").GetScalars().GetStringData().Data[0] = strings.Repeat("x", 4097)
		}},
		{"metadata_invalid_json", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "metadata").GetScalars().GetJsonData().Data[0] = []byte("{")
		}},
		{"metadata_unknown_field", "batch", func(r *milvuspb.QueryResults) {
			a := r1Field(r, "metadata").GetScalars().GetJsonData()
			a.Data[0] = append([]byte(`{"extra":1,`), a.Data[0][1:]...)
		}},
		{"metadata_duplicate_key", "batch", func(r *milvuspb.QueryResults) {
			a := r1Field(r, "metadata").GetScalars().GetJsonData()
			a.Data[0] = append([]byte(`{"schema_version":1,`), a.Data[0][1:]...)
		}},
		{"metadata_capacity", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "metadata").GetScalars().GetJsonData().Data[0] = make([]byte, MaxMetadataBytes+1)
		}},
		{"metadata_dynamic", "batch", func(r *milvuspb.QueryResults) { r1Field(r, "metadata").IsDynamic = true }},
		{"vector_dimension", "batch", func(r *milvuspb.QueryResults) {
			v := r1Field(r, "vector").GetVectors()
			v.Dim = 2
			v.GetFloatVector().Data = v.GetFloatVector().Data[:4]
		}},
		{"vector_zero_dimension", "batch", func(r *milvuspb.QueryResults) { r1Field(r, "vector").GetVectors().Dim = 0 }},
		{"vector_remainder", "batch", func(r *milvuspb.QueryResults) {
			v := r1Field(r, "vector").GetVectors().GetFloatVector()
			v.Data = append(v.Data, 42)
		}},
		{"vector_nan", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "vector").GetVectors().GetFloatVector().Data[0] = float32(math.NaN())
		}},
		{"vector_inf", "batch", func(r *milvuspb.QueryResults) {
			r1Field(r, "vector").GetVectors().GetFloatVector().Data[0] = float32(math.Inf(1))
		}},
		{"vector_zero", "batch", func(r *milvuspb.QueryResults) {
			v := r1Field(r, "vector").GetVectors().GetFloatVector()
			v.Data[0], v.Data[1], v.Data[2] = 0, 0, 0
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newR1Server(t, 2)
			s.fault = func(q *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
				phase := "batch"
				if len(q.OutputFields) == 1 {
					phase = "ids"
					if q.OutputFields[0] == "count(*)" {
						phase = "count"
					}
				}
				if phase == tc.phase {
					tc.mutate(r)
				}
			}
			b, ctx := r1Backend(t, s)
			snap, err := b.Snapshot(ctx, r1Target(s))
			r1BadSnapshot(t, snap, err)
			if tc.name == "batch_original_0_2_2_2" {
				t.Logf("ORIGINAL ANOMALY REJECTED: Complete=false records=0 error=%v; QueryIterator is not in new SDK interface", err)
			}
		})
	}
}

func TestMilvusR1FinalCountAndLateBatch(t *testing.T) {
	t.Run("final_count_changed", func(t *testing.T) {
		s := newR1Server(t, 2)
		batchRead := false
		s.fault = func(q *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
			if len(q.OutputFields) == 4 {
				batchRead = true
			}
			if q.OutputFields[0] == "count(*)" && batchRead {
				r.FieldsData[0].GetScalars().GetLongData().Data[0]++
			}
		}
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
		if len(s.queries) != 4 {
			t.Fatal("did not reach final gate")
		}
	})
	t.Run("second_batch_query_failed", func(t *testing.T) {
		s := newR1Server(t, 65)
		s.queryError = func(q *milvuspb.QueryRequest) error {
			if len(q.OutputFields) == 4 {
				var ids []string
				_ = json.Unmarshal([]byte(strings.TrimPrefix(q.Expr, "id in ")), &ids)
				if len(ids) == 1 {
					return errors.New("password private:// secret-content")
				}
			}
			return nil
		}
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
	})
	t.Run("other_batch_key", func(t *testing.T) {
		s := newR1Server(t, 65)
		s.fault = func(q *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
			if len(q.OutputFields) == 4 && len(r1Field(r, "id").GetScalars().GetStringData().Data) == 64 {
				r1Field(r, "id").GetScalars().GetStringData().Data[0] = string(s.rows[64].ChunkID)
			}
		}
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
	})
	t.Run("empty_collection_missing_PK_column", func(t *testing.T) {
		s := newR1Server(t, 0)
		s.fault = func(q *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
			if q.OutputFields[0] == "id" {
				r.FieldsData = nil
			}
		}
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
	})
}

func TestMilvusR1SnapshotContextAndRoute(t *testing.T) {
	for _, op := range []string{"Flush", "DescribeCollection", "DescribeIndex", "GetLoadState", "Query"} {
		t.Run(op+"_error", func(t *testing.T) {
			s := newR1Server(t, 1)
			s.hook = func(ctx context.Context, name string) error {
				if name == op {
					return errors.New("private:// password secret-content")
				}
				return nil
			}
			b, ctx := r1Backend(t, s)
			snap, err := b.Snapshot(ctx, r1Target(s))
			r1BadSnapshot(t, snap, err)
		})
	}
	t.Run("load_not_ready", func(t *testing.T) {
		s := newR1Server(t, 1)
		s.loadState = commonpb.LoadState_LoadStateLoading
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
	})
	t.Run("load_status_error_not_ignored", func(t *testing.T) {
		s := newR1Server(t, 1)
		s.loadStatus = &commonpb.Status{ErrorCode: commonpb.ErrorCode_UnexpectedError}
		b, ctx := r1Backend(t, s)
		snap, err := b.Snapshot(ctx, r1Target(s))
		r1BadSnapshot(t, snap, err)
	})
	for _, mode := range []string{"database", "collection", "scope", "profile", "no_deadline", "nil", "cancelled", "cancel_during_query", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			s := newR1Server(t, 1)
			b, base := r1Backend(t, s)
			ctx := base
			target := r1Target(s)
			var expected error
			switch mode {
			case "database":
				target.Database = "foreign"
			case "collection":
				target.Collection = "foreign"
			case "scope":
				target.Scope.KnowledgeBaseID = "foreign"
			case "profile":
				target.Profile.ModelRevision = "other-fixed"
			case "no_deadline":
				ctx = context.Background()
			case "nil":
				ctx = nil
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(base)
				cancel()
				expected = context.Canceled
			case "cancel_during_query":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(base)
				defer cancel()
				s.hook = func(_ context.Context, op string) error {
					if op == "Query" {
						cancel()
					}
					return nil
				}
				expected = context.Canceled
			case "timeout":
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(base, 100*time.Millisecond)
				defer cancel()
				s.hook = func(c context.Context, op string) error {
					if op == "Query" {
						<-c.Done()
						return c.Err()
					}
					return nil
				}
				expected = context.DeadlineExceeded
			}
			snap, err := b.Snapshot(ctx, target)
			r1BadSnapshot(t, snap, err)
			if expected != nil && !errors.Is(err, expected) {
				t.Fatal("context identity lost", err)
			}
			if mode == "database" || mode == "collection" || mode == "scope" || mode == "profile" || mode == "no_deadline" || mode == "nil" || mode == "cancelled" {
				if len(s.steps) != 0 {
					t.Fatal("invalid target/context performed IO")
				}
			}
		})
	}
}

func TestMilvusR1RealColumnsNilAndOwnership(t *testing.T) {
	s := newR1Server(t, 2)
	ids := []string{string(s.rows[0].ChunkID), string(s.rows[1].ChunkID)}
	columns := func() client.ResultSet {
		return client.ResultSet{entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", []string{s.rows[0].Content, s.rows[1].Content}), entity.NewColumnJSONBytes("metadata", [][]byte{s.rows[0].Metadata, s.rows[1].Metadata}), entity.NewColumnFloatVector("vector", 3, [][]float32{s.rows[0].Vector, s.rows[1].Vector})}
	}
	for _, name := range []string{"nil", "typed_nil_id", "typed_nil_json", "typed_nil_vector", "mismatched_lengths"} {
		t.Run(name, func(t *testing.T) {
			rs := columns()
			switch name {
			case "nil":
				rs[0] = nil
			case "typed_nil_id":
				var p *entity.ColumnVarChar
				rs[0] = p
			case "typed_nil_json":
				var p *entity.ColumnJSONBytes
				rs[2] = p
			case "typed_nil_vector":
				var p *entity.ColumnFloatVector
				rs[3] = p
			case "mismatched_lengths":
				rs[0] = entity.NewColumnVarChar("id", nil)
			}
			if _, err := parseSnapshotRows(rs, ids, 3); err == nil {
				t.Fatal("malformed columns accepted")
			}
		})
	}
	rs := columns()
	rows, err := parseSnapshotRows(rs, ids, 3)
	if err != nil {
		t.Fatal(err)
	}
	rows[0].Metadata[0] = 'x'
	rows[0].Vector[0] = 99
	if rs[2].(*entity.ColumnJSONBytes).Data()[0][0] == 'x' || rs[3].(*entity.ColumnFloatVector).Data()[0][0] == 99 {
		t.Fatal("SDK slices aliased")
	}
}

func TestMilvusR1AccumulatedResourceLimit(t *testing.T) {
	s := newR1Server(t, 600)
	for i := range s.rows {
		var md recordMetadata
		_ = json.Unmarshal(s.rows[i].Metadata, &md)
		md.Source.Title = strings.Repeat("t", 30000)
		raw, _ := json.Marshal(md)
		if len(raw) > MaxMetadataBytes {
			t.Fatal("fixture exceeds per-row bound")
		}
		s.rows[i].Metadata = raw
	}
	b, ctx := r1Backend(t, s)
	snap, err := b.Snapshot(ctx, r1Target(s))
	r1BadSnapshot(t, snap, err)
	if !errors.Is(err, ErrResourceLimit) {
		t.Fatal("expected aggregate metadata bound", err)
	}
	t.Log("BOUNDED: individual metadata fits 32768 bytes, cumulative same-document metadata exceeds 16 MiB; Snapshot rejected without partial records")
}

func TestMilvusR1NoAutomaticRPCRetry(t *testing.T) {
	for _, mode := range []string{"unavailable", "exhausted", "rate_limit"} {
		t.Run(mode, func(t *testing.T) {
			s := newR1Server(t, 1)
			if mode == "rate_limit" {
				s.fault = func(_ *milvuspb.QueryRequest, r *milvuspb.QueryResults) {
					r.Status = &commonpb.Status{ErrorCode: commonpb.ErrorCode_RateLimit}
				}
			} else {
				s.queryError = func(_ *milvuspb.QueryRequest) error {
					code := codes.Unavailable
					if mode == "exhausted" {
						code = codes.ResourceExhausted
					}
					return status.Error(code, "password private:// secret-content")
				}
			}
			b, ctx := r1Backend(t, s)
			snap, err := b.Snapshot(ctx, r1Target(s))
			r1BadSnapshot(t, snap, err)
			if r1StepCount(s, "Query") != 1 {
				t.Fatal("SDK replayed an RPC", r1StepCount(s, "Query"))
			}
		})
	}
}

func TestMilvusR1SynchronousFlushWaitBounded(t *testing.T) {
	s := newR1Server(t, 1)
	s.hook = func(_ context.Context, op string) error {
		if op == "GetFlushState" {
			return errors.New("password")
		}
		return nil
	}
	b, base := r1Backend(t, s)
	ctx, cancel := context.WithTimeout(base, 75*time.Millisecond)
	defer cancel()
	snap, err := b.Snapshot(ctx, r1Target(s))
	r1BadSnapshot(t, snap, err)
	if !errors.Is(err, context.DeadlineExceeded) || len(s.queries) != 0 {
		t.Fatal("SDK Flush wait escaped deadline or queried after failed flush", err)
	}
	t.Log("SDK synchronous Flush internally polls GetFlushState failures; finite caller deadline stops it and Snapshot stays empty; no adapter RPC retry")
}

func TestMilvusR1RemoteContextStatus(t *testing.T) {
	for _, code := range []codes.Code{codes.Canceled, codes.DeadlineExceeded} {
		t.Run(code.String(), func(t *testing.T) {
			s := newR1Server(t, 1)
			s.queryError = func(_ *milvuspb.QueryRequest) error { return status.Error(code, "password private:// secret-content") }
			b, ctx := r1Backend(t, s)
			snap, err := b.Snapshot(ctx, r1Target(s))
			r1BadSnapshot(t, snap, err)
			want := error(context.Canceled)
			if code == codes.DeadlineExceeded {
				want = context.DeadlineExceeded
			}
			if ctx.Err() != nil || !errors.Is(err, want) {
				t.Fatal("remote status must preserve identity even before local ctx.Err", ctx.Err(), err)
			}
			t.Logf("REMOTE CONTEXT: code=%v local_ctx_err=nil errors.Is(canonical)=%v redacted=true", code, errors.Is(err, want))
		})
	}
}
