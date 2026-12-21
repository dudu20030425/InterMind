package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"strings"
	"time"
)

// Lane summaries contain telemetry and query analysis, never another source copy.
type HybridLane struct {
	Name             string
	Enabled, Started bool
	State, Reason    string
	Vector           *VectorMetrics
	Source           *SourceMetrics
	RepositoryReads  map[string]int
	Terms            []KeywordTerm
	Hints            []d.SymbolHint
}
type HybridMetrics struct {
	LogicalCalls, EmbeddingCalls, SearchCalls int
	BeforeDedup, AfterDedup, SeedCount        int
	RepositoryReads                           map[string]int
	FusionTime, TotalTime                     time.Duration
	Degradation                               []string
}
type HybridResult struct {
	Status  d.Status
	Skipped bool
	Build   p.IndexBuild
	// Candidates owns the union once. Nonzero SeedRank selects the final seeds.
	Candidates []d.HybridCandidate
	Lanes      [3]HybridLane
	Metrics    HybridMetrics
}

// Seeds returns selected candidates in SeedRank order, sharing immutable source bytes.
func (r HybridResult) Seeds() []d.HybridCandidate {
	out := []d.HybridCandidate{}
	for _, c := range r.Candidates {
		if c.SeedRank > 0 {
			out = append(out, c)
		}
	}
	return out
}

type laneResult struct {
	index  int
	vector VectorResult
	source SourceResult
	reads  map[string]int
	err    error
}
type HybridRetriever struct {
	boundary *Boundary
	timeout  time.Duration
	lanes    [3]func(context.Context, Snapshot, d.CodeSearchRequest) laneResult
}

func NewHybridRetriever(v *VectorRetriever, k *KeywordRetriever, s *SymbolRetriever, total time.Duration) (*HybridRetriever, error) {
	if v == nil || k == nil || s == nil || v.adapter == nil || k.boundary != s.boundary || k.boundary != v.adapter.boundary || total <= 0 || total > time.Minute {
		return nil, d.ErrRequest
	}
	h := &HybridRetriever{boundary: k.boundary, timeout: total}
	h.lanes[0] = func(ctx context.Context, snap Snapshot, q d.CodeSearchRequest) laneResult {
		reads := &hybridReads{Repository: h.boundary.repository, counts: map[string]int{}}
		b := *h.boundary
		b.repository = reads
		a := *v.adapter
		a.boundary = &b
		copyV := *v
		copyV.adapter = &a
		snap.boundary = &b
		out, e := copyV.Retrieve(ctx, snap, q)
		return laneResult{vector: out, reads: reads.counts, err: e}
	}
	h.lanes[1] = func(ctx context.Context, snap Snapshot, q d.CodeSearchRequest) laneResult {
		out, e := k.Retrieve(ctx, snap, q)
		return laneResult{source: out, reads: out.Metrics.RepositoryReads, err: e}
	}
	h.lanes[2] = func(ctx context.Context, snap Snapshot, q d.CodeSearchRequest) laneResult {
		out, e := s.Retrieve(ctx, snap, q)
		return laneResult{source: out, reads: out.Metrics.RepositoryReads, err: e}
	}
	return h, nil
}
func recoverable(err error) bool {
	return errors.Is(err, d.ErrExecution) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (h *HybridRetriever) Retrieve(parent context.Context, s Snapshot, q d.CodeSearchRequest) (out HybridResult, err error) {
	start := time.Now()
	out.Metrics = HybridMetrics{LogicalCalls: 1, RepositoryReads: map[string]int{}}
	defer func() {
		out.Metrics.TotalTime = time.Since(start)
		if err != nil {
			out.Status = ""
			out.Skipped = false
			out.Candidates = nil
			out.Metrics.SeedCount = 0
		}
	}()
	ctx, cancel := context.WithTimeout(parent, h.timeout)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return
	}
	if err = q.Validate(); err != nil {
		return
	}
	if s.boundary != h.boundary {
		err = d.ErrAuthorization
		return
	}
	out.Build = s.build
	// Counts only explicit method entries made by the orchestration gates.
	reads := &hybridReads{Repository: h.boundary.repository, counts: out.Metrics.RepositoryReads}
	gateBoundary := *h.boundary
	gateBoundary.repository = reads
	gate := s
	gate.boundary = &gateBoundary
	if err = gate.recheck(ctx); err != nil {
		return
	}
	budgets := [3]int{q.Budget.VectorHits, q.Budget.KeywordHits, q.Budget.SymbolHits}
	terms, hints := keywordTerms(q), symbolHints(q)
	intent := [3]bool{strings.TrimSpace(q.SemanticQuery) != "", len(terms) > 0, len(hints) > 0}
	if budgets[1] > 0 && len(terms) > 64 || budgets[2] > 0 && len(hints) > 16 {
		err = d.ErrRequest
		return
	}
	names := [3]string{"vector", "keyword", "symbol"}
	noIntent := [3]string{"no_semantic_query", "no_keyword_terms", "no_symbol_hints"}
	results := [3]laneResult{}
	ch := make(chan laneResult, 3)
	workers, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	started := 0
	for i := range names {
		out.Lanes[i] = HybridLane{Name: names[i], Enabled: budgets[i] > 0, State: "skipped", Reason: names[i] + "_disabled"}
		if budgets[i] == 0 {
			continue
		}
		if !intent[i] {
			out.Lanes[i].Reason = noIntent[i]
			continue
		}
		out.Lanes[i].Started = true
		started++
		go func(i int) {
			r := h.lanes[i](workers, s, q)
			r.index = i
			if r.err == nil {
				r.err = validateLane(s, q, i, r)
			}
			ch <- r
		}(i)
	}
	// All started workers are drained, including after a hard failure. Dependencies
	// must honor context; real SQL, embedding and search APIs receive this context.
	received := [3]HybridLane{}
	for n := 0; n < started; n++ {
		r := <-ch
		results[r.index] = r
		received[r.index].Started = true
		if r.err == nil {
			// Detect a cross-lane conflict as soon as both witnesses arrive, so an
			// unrelated in-flight lane can be canceled without waiting for its timeout.
			if _, conflict := mergeLanes(s, q, results, received, &HybridMetrics{}); conflict != nil {
				r.err = conflict
				results[r.index] = r
			}
		}
		if r.err != nil && !recoverable(r.err) {
			cancelWorkers()
		}
	}
	successes, failures := 0, 0
	for i, l := range out.Lanes {
		if !l.Started {
			continue
		}
		r := results[i]
		out.Lanes[i].RepositoryReads = r.reads
		if i == 0 {
			out.Lanes[i].Vector = &r.vector.Metrics
			out.Metrics.EmbeddingCalls += r.vector.Metrics.EmbeddingCalls
			out.Metrics.SearchCalls += r.vector.Metrics.SearchCalls
		} else {
			out.Lanes[i].Source = &r.source.Metrics
			out.Lanes[i].Terms = r.source.Terms
			out.Lanes[i].Hints = r.source.Hints
		}
		if r.err != nil {
			out.Lanes[i].State = "failed"
			out.Lanes[i].Reason = vectorReason(r.err)
			failures++
			out.Metrics.Degradation = append(out.Metrics.Degradation, l.Name+":"+vectorReason(r.err))
			if !recoverable(r.err) && err == nil {
				err = r.err
			}
			continue
		}
		skipped := r.source.Skipped
		if i == 0 {
			skipped = r.vector.Skipped
		}
		if skipped {
			out.Lanes[i].State = "skipped"
			out.Lanes[i].Reason = "retriever_skipped"
			continue
		}
		successes++
		status := r.source.Status
		if i == 0 {
			status = r.vector.Candidates.Status
		}
		out.Lanes[i].State = string(status)
		out.Lanes[i].Reason = string(status)
	}
	if err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	if started > 0 && successes == 0 && failures > 0 {
		err = d.ErrExecution
		return
	}
	phase := time.Now()
	var union []d.HybridCandidate
	union, err = mergeLanes(s, q, results, out.Lanes, &out.Metrics)
	if err != nil {
		return
	}
	out.Candidates, err = RankRRF(union)
	if err != nil {
		return
	}
	var seeds []d.HybridCandidate
	seeds, err = SelectSeeds(out.Candidates, q.Budget.Seeds)
	if err != nil {
		return
	}
	for _, seed := range seeds {
		out.Candidates[seed.RRFRank-1] = seed
	}
	out.Metrics.SeedCount = len(seeds)
	out.Metrics.FusionTime = time.Since(phase)
	if err = gate.recheck(ctx); err != nil {
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	switch {
	case failures > 0:
		out.Status = d.Partial
	case successes == 0:
		out.Skipped = true
	case len(out.Candidates) == 0:
		out.Status = d.NoMatch
	default:
		out.Status = d.Found
	}
	return
}

// Per-call, single-worker counters. No cross-request or shared map writes.
type hybridReads struct {
	Repository
	counts map[string]int
}

func (r *hybridReads) GetReadyVersion(ctx context.Context, s p.Scope) (p.ProjectVersion, error) {
	r.counts["GetReadyVersion"]++
	return r.Repository.GetReadyVersion(ctx, s)
}
func (r *hybridReads) ResolveFixtureIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	r.counts["ResolveFixtureIndex"]++
	return r.Repository.ResolveFixtureIndex(ctx, s)
}
func (r *hybridReads) GetChunk(ctx context.Context, s p.Scope, id string) (p.Chunk, error) {
	r.counts["GetChunk"]++
	return r.Repository.GetChunk(ctx, s, id)
}
func (r *hybridReads) ReadReadyChunkSource(ctx context.Context, s p.Scope, id string) (p.SourceLocation, []byte, error) {
	r.counts["ReadReadyChunkSource"]++
	return r.Repository.ReadReadyChunkSource(ctx, s, id)
}
