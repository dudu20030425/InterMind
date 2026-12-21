package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	public "ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"errors"
	"strings"
	"time"
)

type VectorMetrics struct {
	LogicalCalls, EmbeddingCalls, SearchCalls, Candidates int
	EmbeddingTime, SearchTime, TotalTime                  time.Duration
	Reason                                                string
}
type VectorResult struct {
	Candidates Candidates
	Skipped    bool
	Metrics    VectorMetrics
}
type VectorRetriever struct {
	embedding *EmbeddingBinding
	adapter   *Adapter
	timeout   time.Duration
}

func NewVectorRetriever(e *EmbeddingBinding, a *Adapter, timeout time.Duration) (*VectorRetriever, error) {
	if e == nil || a == nil || timeout <= 0 || timeout > time.Minute {
		return nil, d.ErrRequest
	}
	return &VectorRetriever{e, a, timeout}, nil
}

// Retrieve shares one total deadline across query embedding, search and readback.
// Counts are backend Embed entries and SDK Search entries, not provider-internal
// RPC retries or schema/index/DB calls. There are no automatic retries here.
func (v *VectorRetriever) Retrieve(ctx context.Context, s Snapshot, r d.CodeSearchRequest) (out VectorResult, err error) {
	start := time.Now()
	out.Metrics.LogicalCalls = 1
	defer func() {
		out.Metrics.TotalTime = time.Since(start)
		if err != nil {
			out.Candidates = Candidates{}
			out.Metrics.Candidates = 0
			out.Metrics.Reason = vectorReason(err)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return
	}
	if err = r.Validate(); err != nil {
		return
	}
	if s.boundary != v.adapter.boundary {
		err = d.ErrAuthorization
		return
	}
	if err = s.recheck(ctx); err != nil {
		return
	}
	if r.Budget.VectorHits == 0 {
		out.Skipped = true
		out.Metrics.Reason = "vector_disabled"
		return
	}
	if strings.TrimSpace(r.SemanticQuery) == "" {
		out.Skipped = true
		out.Metrics.Reason = "no_semantic_query"
		return
	}
	if err = v.embedding.checkSnapshot(s); err != nil {
		return
	}
	// EmbedQuery does the final current-snapshot gate before entering backend.
	// The call count is incremented at embedOne through a per-call copy wrapper.
	binding := *v.embedding
	binding.backend = embeddingCounter{binding.backend, &out.Metrics.EmbeddingCalls}
	phase := time.Now()
	vector, e := binding.EmbedQuery(ctx, s, r.SemanticQuery)
	out.Metrics.EmbeddingTime = time.Since(phase)
	if e != nil {
		err = e
		return
	}
	phase = time.Now()
	out.Candidates, err = v.adapter.searchVector(ctx, s, vector, r.Budget.VectorHits, func() { out.Metrics.SearchCalls++ })
	out.Metrics.SearchTime = time.Since(phase)
	if err == nil {
		out.Metrics.Candidates = len(out.Candidates.Hits)
		out.Metrics.Reason = string(out.Candidates.Status)
	}
	return
}
func vectorReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, d.ErrAuthorization):
		return "authorization"
	case errors.Is(err, d.ErrIntegrity):
		return "integrity"
	case errors.Is(err, d.ErrRequest):
		return "request"
	default:
		return "execution"
	}
}

type embeddingCounter struct {
	public.EmbeddingBackend
	calls *int
}

func (c embeddingCounter) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	*c.calls++
	return c.EmbeddingBackend.Embed(ctx, texts)
}
