package indexing

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type testContextKey struct{}
type nilContext struct{ context.Context }

func TestContextBeforeExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	var typedNil *nilContext
	for _, tt := range []struct {
		name string
		ctx  context.Context
		kind error
	}{{"canceled", ctx, context.Canceled}, {"deadline", expired, context.DeadlineExceeded}, {"nil", nil, ErrConfig}, {"typed_nil", typedNil, ErrConfig}} {
		t.Run(tt.name, func(t *testing.T) {
			b := artificialBundle(t)
			cfg := configFor(b)
			m := sdkFor(t, cfg)
			s := newTestService(t, cfg, embedFunc(func(context.Context, []string) ([][]float64, error) {
				t.Error("embedding after cancellation")
				return nil, nil
			}), m)
			r, err := s.Index(tt.ctx, b)
			expectError(t, err, tt.kind)
			if m.reads.Load() != 0 || m.writes.Load() != 0 || !reflect.DeepEqual(r, Result{}) {
				t.Fatal("canceled request had IO")
			}
		})
	}
}

func TestCancellationDuringEmbeddingWithBarrier(t *testing.T) {
	b := artificialBundle(t)
	cfg := configFor(b)
	m := sdkFor(t, cfg)
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), testContextKey{}, "parent"), time.Minute)
	defer cancel()
	entered := make(chan struct{})
	done := make(chan error, 1)
	e := embedFunc(func(modelCtx context.Context, ts []string) ([][]float64, error) {
		if modelCtx.Value(testContextKey{}) != "parent" {
			t.Error("value lost")
		}
		want, _ := ctx.Deadline()
		got, ok := modelCtx.Deadline()
		if !ok || !want.Equal(got) {
			t.Error("deadline changed")
		}
		close(entered)
		<-modelCtx.Done()
		return validVectors(len(ts)), nil // deliberately ignores cancellation outcome
	})
	s := newTestService(t, cfg, e, m)
	go func() {
		r, err := s.Index(ctx, b)
		if !reflect.DeepEqual(r, Result{}) {
			done <- errors.New("partial plan returned")
			return
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("embedding did not enter")
	}
	cancel()
	select {
	case err := <-done:
		expectError(t, err, context.Canceled)
	case <-time.After(10 * time.Second):
		t.Fatal("cancellation failed to return")
	}
	if m.writes.Load() != 0 {
		t.Fatal("ignored cancellation led to write")
	}
}

func TestCancellationAtSchemaAndWrite(t *testing.T) {
	for _, stage := range []string{"schema", "write_ack", "write_error", "write_missing_ack"} {
		t.Run(stage, func(t *testing.T) {
			b := artificialBundle(t)
			cfg := configFor(b)
			m := sdkFor(t, cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if stage == "schema" {
				orig := m.describe
				m.describe = func(ctx context.Context, name string) (*entity.Collection, error) {
					r, err := orig(ctx, name)
					cancel()
					return r, err
				}
			}
			m.insert = func(_ context.Context, _ string, _ string, cols ...entity.Column) (entity.Column, error) {
				cancel()
				switch stage {
				case "write_error":
					return nil, errors.New("PRIVATE_MARKER")
				case "write_missing_ack":
					return nil, nil
				}
				return ackFor(cols), nil
			}
			r, err := newTestService(t, cfg, embedFunc(func(_ context.Context, ts []string) ([][]float64, error) { return validVectors(len(ts)), nil }), m).Index(ctx, b)
			expectError(t, err, context.Canceled)
			if stage == "schema" {
				if m.writes.Load() != 0 || !reflect.DeepEqual(r, Result{}) {
					t.Fatal("schema cancellation did not stop")
				}
				return
			}
			want := Uncertain
			if stage == "write_ack" {
				want = Confirmed
			}
			if len(r.Batches) != 3 || r.Batches[0].Status != want || r.Batches[1].Status != NotAttempted || r.Batches[2].Status != NotAttempted || r.AllConfirmed() || m.writes.Load() != 1 {
				t.Fatal("canceled write lost side-effect status", r)
			}
		})
	}
}

func TestConcurrentRequestsAndFrozenConfiguration(t *testing.T) {
	b := artificialBundle(t)
	cfg := configFor(b)
	cfg.BatchSize = 64
	m := sdkFor(t, cfg)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	// Shared provider rows are read-only, while each Index must own its float32
	// conversion and SDK column buffers. Neither request receives a public plan.
	shared := validVectors(5)
	e := embedFunc(func(ctx context.Context, ts []string) ([][]float64, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return shared, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	var mu sync.Mutex
	var vectors []*float32
	m.insert = func(_ context.Context, _ string, _ string, cols ...entity.Column) (entity.Column, error) {
		v := cols[3].(*entity.ColumnFloatVector).Data()[0]
		mu.Lock()
		defer mu.Unlock()
		if v[0] != 1 {
			t.Error("shared vector contaminated independent call")
		}
		vectors = append(vectors, &v[0])
		v[0] = 999
		return ackFor(cols), nil
	}
	s := newTestService(t, cfg, e, m)
	// Mutating the initialization argument must not rewrite the frozen approval.
	cfg.ApprovedDocument.TechnicalApplicability.Versions[0] = "changed outside"
	b.Document.TechnicalApplicability.Versions = []string{"Go 1.24"}
	before := cloneBundle(b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		r   Result
		err error
	}
	done := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() { r, err := s.Index(ctx, b); done <- outcome{r, err} }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("both requests did not reach embedding barrier")
		}
	}
	close(release)
	results := make([]Result, 0, 2)
	for i := 0; i < 2; i++ {
		select {
		case o := <-done:
			if o.err != nil || !o.r.AllConfirmed() {
				t.Fatal(o.err)
			}
			results = append(results, o.r)
		case <-time.After(10 * time.Second):
			t.Fatal("request failed to return")
		}
	}
	if !reflect.DeepEqual(b, before) || m.writes.Load() != 2 || len(vectors) != 2 || vectors[0] == vectors[1] || shared[0][0] != 1 {
		t.Fatal("concurrent ownership violated")
	}
	results[0].Batches[0].Status = Uncertain
	if !results[1].AllConfirmed() {
		t.Fatal("result slices shared")
	}
	t.Log("CONCURRENT_BARRIER: two Index requests entered embedding before release; independent SDK vector buffers and result slices")
}
