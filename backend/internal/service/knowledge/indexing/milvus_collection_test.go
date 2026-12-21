package indexing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/milvus-io/milvus-proto/go-api/v2/commonpb"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func r1Ensure(t *testing.T, s *r1MilvusServer) (*MilvusCollection, context.Context) {
	t.Helper()
	b, ctx := r1Backend(t, s)
	p, err := NewMilvusCollection(s.cfg, b.client)
	if err != nil {
		t.Fatal(err)
	}
	return p, ctx
}
func r1StepCount(s *r1MilvusServer, op string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, step := range s.steps {
		if step == op {
			n++
		}
	}
	return n
}

func TestMilvusR1CollectionReady(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		name := "existing"
		if fresh {
			name = "new"
		}
		t.Run(name, func(t *testing.T) {
			s := newR1Server(t, 0)
			if fresh {
				s.exists = false
				s.indexes = nil
			}
			p, ctx := r1Ensure(t, s)
			progress, err := p.Ensure(ctx)
			if err != nil || !progress.Ready || progress.CollectionCreated != fresh || progress.IndexCreated != fresh {
				t.Fatal(progress, err)
			}
			if r1StepCount(s, "CreateCollection") != map[bool]int{true: 1, false: 0}[fresh] || r1StepCount(s, "CreateIndex") != map[bool]int{true: 1, false: 0}[fresh] {
				t.Fatal("unexpected creation")
			}
			if fresh {
				params := s.indexes[0].Params()
				if s.indexes[0].IndexType() != entity.HNSW || params["metric_type"] != "COSINE" || !strings.Contains(params["params"], "100") || !strings.Contains(params["params"], "16") {
					t.Fatal("initial HNSW params", params)
				}
			}
			want, _ := ExpectedSchema(s.cfg)
			if !matchesSchema(&entity.Collection{Name: s.cfg.Collection, Schema: s.schema}, want) {
				t.Fatal("created schema changed protocol")
			}
			if InitialMilvusSearchEF != 64 {
				t.Fatal("initial search parameter")
			}
			before := r1StepCount(s, "CreateCollection") + r1StepCount(s, "CreateIndex")
			again, err := p.Ensure(ctx)
			if err != nil || !again.Ready || again.CollectionCreated || again.IndexCreated || before != r1StepCount(s, "CreateCollection")+r1StepCount(s, "CreateIndex") {
				t.Fatal("idempotent ensure", again, err)
			}
			t.Logf("COLLECTION fresh=%v result=%+v HNSW=%v SearchEF=%d no_drop_interface=true", fresh, progress, s.indexes[0].Params(), InitialMilvusSearchEF)
		})
	}
}

func TestMilvusR1CollectionFailures(t *testing.T) {
	for _, which := range []string{"schema", "dimension", "dynamic", "index_type", "index_metric", "multiple_indexes", "HasCollection", "DescribeCollection", "DescribeIndex", "CreateCollection", "CreateIndex", "GetIndexState", "LoadCollection", "GetLoadState", "index_failed", "index_timeout", "load_timeout", "context_cancelled", "no_deadline"} {
		t.Run(which, func(t *testing.T) {
			s := newR1Server(t, 0)
			switch which {
			case "schema":
				s.schema.Description = "unowned"
			case "dimension":
				s.schema.Fields[3].TypeParams["dim"] = "4"
			case "dynamic":
				s.schema.EnableDynamicField = true
			case "index_type":
				s.indexes = []entity.Index{entity.NewGenericIndex("bad", entity.Flat, map[string]string{"index_type": "FLAT", "metric_type": "COSINE"})}
			case "index_metric":
				s.indexes = []entity.Index{entity.NewGenericIndex("bad", entity.HNSW, map[string]string{"index_type": "HNSW", "metric_type": "L2"})}
			case "multiple_indexes":
				s.indexes = append(s.indexes, s.indexes[0])
			case "CreateCollection":
				s.exists = false
				s.indexes = nil
			case "CreateIndex":
				s.exists = false
				s.indexes = nil
			case "index_failed":
				s.indexState = commonpb.IndexState_Failed
			case "index_timeout":
				s.indexState = commonpb.IndexState_InProgress
			case "load_timeout":
				s.loadState = commonpb.LoadState_LoadStateLoading
			}
			if which == "HasCollection" || which == "DescribeCollection" || which == "DescribeIndex" || which == "CreateCollection" || which == "CreateIndex" || which == "GetIndexState" || which == "LoadCollection" || which == "GetLoadState" {
				s.hook = func(_ context.Context, op string) error {
					if op == which {
						return errors.New("private:// password secret-content")
					}
					return nil
				}
			}
			p, base := r1Ensure(t, s)
			ctx := base
			var expected error
			if which == "index_timeout" || which == "load_timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(base, 90*time.Millisecond)
				defer cancel()
				expected = context.DeadlineExceeded
			}
			if which == "context_cancelled" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(base)
				cancel()
				expected = context.Canceled
			}
			if which == "no_deadline" {
				ctx = context.Background()
			}
			progress, err := p.Ensure(ctx)
			if err == nil || progress.Ready {
				t.Fatal("failed init marked ready", progress, err)
			}
			for _, secret := range []string{"password", "private://", "secret-content"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("leak", err)
				}
			}
			if expected != nil && !errors.Is(err, expected) {
				t.Fatal("context identity", err)
			}
			if which == "CreateIndex" && !progress.CollectionCreated {
				t.Fatal("partial success not retained", progress)
			}
			if which == "schema" || which == "dimension" || which == "dynamic" || which == "index_type" || which == "index_metric" || which == "multiple_indexes" {
				if r1StepCount(s, "CreateCollection") != 0 || r1StepCount(s, "CreateIndex") != 0 || r1StepCount(s, "LoadCollection") != 0 {
					t.Fatal("incompatible resource modified")
				}
			}
		})
	}
}
