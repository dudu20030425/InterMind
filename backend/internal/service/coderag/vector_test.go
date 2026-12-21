package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"errors"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"testing"
	"time"
)

func vectorRequest() d.CodeSearchRequest {
	return d.CodeSearchRequest{QueryID: "q", Purpose: d.Question, Objective: "inspect source", SemanticQuery: "context cancellation", Budget: d.DefaultSearchBudget()}
}

func TestVectorSharedDeadline(t *testing.T) {
	_, _, snap, spy, a, _ := setup(t)
	var embeddingDeadline, searchDeadline time.Time
	b := binding(t, snap.build.Embedding, func(ctx context.Context, _ []string) ([][]float64, error) {
		embeddingDeadline, _ = ctx.Deadline()
		return [][]float64{{1, 0, 0, 0}}, nil
	})
	spy.hook = func(ctx context.Context) { searchDeadline, _ = ctx.Deadline(); <-ctx.Done() }
	v, e := NewVectorRetriever(b, a, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	out, e := v.Retrieve(context.Background(), snap, vectorRequest())
	if !errors.Is(e, context.DeadlineExceeded) || embeddingDeadline.IsZero() || searchDeadline.After(embeddingDeadline) || out.Metrics.EmbeddingCalls != 1 || out.Metrics.SearchCalls != 1 || out.Candidates.Status != "" {
		t.Fatal(out, e, embeddingDeadline, searchDeadline)
	}
}
func TestVectorRetrievalCountsSkippingAndErrors(t *testing.T) {
	for _, mode := range []string{"found", "empty", "disabled", "keywords_only", "bad_profile", "embedding_failure", "search_failure", "integrity", "cancel", "timeout", "deleted_after_embedding"} {
		t.Run(mode, func(t *testing.T) {
			f, _, snap, spy, a, _ := setup(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			providerCalls := 0
			spec := snap.build.Embedding
			if mode == "bad_profile" {
				spec.Revision = "2"
			}
			b := binding(t, spec, func(ctx context.Context, _ []string) ([][]float64, error) {
				providerCalls++
				switch mode {
				case "embedding_failure":
					return nil, errors.New("failure")
				case "cancel":
					cancel()
				case "timeout":
					<-ctx.Done()
					return nil, ctx.Err()
				case "deleted_after_embedding":
					f.err = repo.ErrNotFound
				}
				return [][]float64{{1, 0, 0, 0}}, nil
			})
			v, e := NewVectorRetriever(b, a, time.Second)
			if e != nil {
				t.Fatal(e)
			}
			r := vectorRequest()
			switch mode {
			case "empty":
				spy.result = []client.SearchResult{{}}
			case "disabled":
				r.Budget.VectorHits = 0
			case "keywords_only":
				r.SemanticQuery = ""
				r.Keywords = []string{"context"}
			case "search_failure":
				spy.err = errors.New("failure")
			case "integrity":
				f.raw = []byte("wrong")
			case "timeout":
				v.timeout = 2 * time.Millisecond
			}
			out, e := v.Retrieve(ctx, snap, r)
			if out.Metrics.LogicalCalls != 1 || out.Metrics.EmbeddingCalls != providerCalls || out.Metrics.SearchCalls != spy.calls || out.Metrics.TotalTime < 0 {
				t.Fatal(out.Metrics, providerCalls, spy.calls)
			}
			switch mode {
			case "found":
				if e != nil || out.Candidates.Status != d.Found || providerCalls != 1 || spy.calls != 1 {
					t.Fatal(out, e)
				}
			case "empty":
				if e != nil || out.Candidates.Status != d.NoMatch || providerCalls != 1 {
					t.Fatal(out, e)
				}
			case "disabled", "keywords_only":
				if e != nil || !out.Skipped || out.Candidates.Status != "" || providerCalls != 0 || spy.calls != 0 {
					t.Fatal(out, e)
				}
			default:
				if e == nil || out.Candidates.Status != "" || len(out.Candidates.Hits) > 0 {
					t.Fatal(out, e)
				}
			}
			if mode == "bad_profile" && providerCalls != 0 {
				t.Fatal("profile mismatch reached backend")
			}
			if mode == "cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if mode == "timeout" && !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal(e)
			}
		})
	}
}
