package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func hybridSetup(t *testing.T) (*sourceFixture, *HybridRetriever, Snapshot, d.CodeSearchRequest, [3]laneResult) {
	t.Helper()
	f, b, s := setupSource(t)
	k, _ := NewKeywordRetriever(b, time.Second)
	sy, _ := NewSymbolRetriever(b, time.Second)
	h, e := NewHybridRetriever(&VectorRetriever{adapter: &Adapter{boundary: b}}, k, sy, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	q := vectorRequest()
	q.Keywords = []string{"sample"}
	q.Symbols = []d.SymbolHint{{QualifiedName: f.symbols[0].QualifiedName}}
	kw, e := k.Retrieve(context.Background(), s, q)
	if e != nil {
		t.Fatal(e)
	}
	sm, e := sy.Retrieve(context.Background(), s, q)
	if e != nil {
		t.Fatal(e)
	}
	vr := VectorResult{Candidates: Candidates{Status: d.Found, Hits: []Candidate{{ChunkID: f.chunk.ChunkID, VectorID: p.VectorIdentity(s.build.BuildID, f.chunk.ChunkID), Location: kw.Candidates[0].Location, Source: kw.Candidates[0].Source, Score: .5}}}, Metrics: VectorMetrics{LogicalCalls: 1, EmbeddingCalls: 1, SearchCalls: 1}}
	vals := [3]laneResult{{vector: vr}, {source: kw}, {source: sm}}
	for i := range vals {
		v := vals[i]
		h.lanes[i] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult { return v }
	}
	return f, h, s, q, vals
}
func TestStage34ConcurrentBarrier(t *testing.T) {
	_, h, s, q, vals := hybridSetup(t)
	entered := make(chan int, 3)
	release := make(chan struct{})
	var finished atomic.Int32
	parent, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	for i := range vals {
		i := i
		h.lanes[i] = func(ctx context.Context, snap Snapshot, req d.CodeSearchRequest) laneResult {
			if snap != s || !reflect.DeepEqual(req, q) {
				return laneResult{err: d.ErrIntegrity}
			}
			deadline, _ := ctx.Deadline()
			limit, _ := parent.Deadline()
			if deadline.After(limit) {
				return laneResult{err: d.ErrIntegrity}
			}
			entered <- i
			select {
			case <-release:
			case <-ctx.Done():
				return laneResult{err: ctx.Err()}
			}
			finished.Add(1)
			return vals[i]
		}
	}
	done := make(chan HybridResult, 1)
	errs := make(chan error, 1)
	go func() { out, e := h.Retrieve(parent, s, q); done <- out; errs <- e }()
	for i := 0; i < 3; i++ {
		select {
		case <-entered:
		case <-parent.Done():
			t.Fatal("lanes did not overlap")
		}
	}
	close(release)
	out := <-done
	e := <-errs
	if e != nil || out.Status != d.Found || len(out.Candidates) != 1 || len(out.Seeds()) != 1 || finished.Load() != 3 || out.Metrics.BeforeDedup != 3 || out.Metrics.AfterDedup != 1 || !out.Candidates[0].ExactTarget {
		t.Fatal(out, e)
	}
	if out.Metrics.EmbeddingCalls != 1 || out.Metrics.SearchCalls != 1 || out.Metrics.RepositoryReads["GetReadyVersion"] != 2 {
		t.Fatal(out.Metrics)
	}
}
func TestStage34StatesAndFailures(t *testing.T) {
	for _, mode := range []string{"partial", "partial_empty", "all_failed", "all_disabled", "no_intent", "one_lane", "vector_only", "symbol_only", "no_match", "seed_zero", "cancel", "total_timeout", "lane_timeout", "hard_auth", "hard_integrity", "hard_request", "bad_scope", "bad_version", "bad_build", "bad_rank", "duplicate", "source_conflict", "hash_corrupt", "deleted_final", "manifest_final"} {
		t.Run(mode, func(t *testing.T) {
			f, h, s, q, vals := hybridSetup(t)
			var calls atomic.Int32
			empty := func(i int) laneResult {
				v := laneResult{source: SourceResult{Status: d.NoMatch}}
				if i == 0 {
					v = laneResult{vector: VectorResult{Candidates: Candidates{Status: d.NoMatch}}}
				}
				return v
			}
			if mode == "all_disabled" {
				q.Budget.VectorHits = 0
				q.Budget.KeywordHits = 0
				q.Budget.SymbolHits = 0
			}
			if mode == "no_intent" {
				q.SemanticQuery = "the and"
				q.Keywords = nil
				q.Symbols = nil
				q.Budget.VectorHits = 0
			}
			if mode == "one_lane" {
				q.Budget.VectorHits = 0
				q.Budget.SymbolHits = 0
			}
			if mode == "vector_only" {
				q.Budget.KeywordHits = 0
				q.Budget.SymbolHits = 0
			}
			if mode == "symbol_only" {
				q.Budget.VectorHits = 0
				q.Budget.KeywordHits = 0
			}
			if mode == "seed_zero" {
				q.Budget.Seeds = 0
			}
			if mode == "total_timeout" {
				h.timeout = time.Millisecond
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" {
				cancel()
			}
			for i := range vals {
				i := i
				h.lanes[i] = func(lctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
					calls.Add(1)
					v := vals[i]
					switch mode {
					case "all_disabled", "no_intent":
						return laneResult{err: d.ErrIntegrity}
					case "partial", "partial_empty", "lane_timeout":
						if i == 0 {
							e := error(d.ErrExecution)
							if mode == "lane_timeout" {
								e = context.DeadlineExceeded
							}
							return laneResult{err: e}
						}
						if mode == "partial_empty" {
							return empty(i)
						}
					case "no_match":
						return empty(i)
					case "all_failed":
						return laneResult{err: d.ErrExecution}
					case "total_timeout":
						<-lctx.Done()
						return laneResult{err: lctx.Err()}
					case "hard_auth", "hard_integrity", "hard_request":
						if i == 0 {
							e := d.ErrAuthorization
							if mode == "hard_integrity" {
								e = d.ErrIntegrity
							}
							if mode == "hard_request" {
								e = d.ErrRequest
							}
							return laneResult{err: e}
						}
						<-lctx.Done()
						return laneResult{err: lctx.Err()}
					case "bad_scope":
						if i == 1 {
							v.source.Candidates[0].Scope.OwnerID++
						}
					case "bad_version":
						if i == 1 {
							v.source.Candidates[0].Location.VersionID++
						}
					case "bad_build":
						if i == 0 {
							v.vector.Candidates.Hits[0].VectorID = "different_build"
						}
					case "bad_rank":
						if i == 1 {
							v.source.Candidates[0].ChannelRank = 2
						}
					case "duplicate":
						if i == 1 {
							v.source.Candidates = append(v.source.Candidates, v.source.Candidates[0])
						}
					case "source_conflict":
						if i == 1 {
							v.source.Candidates[0].Location.EndLine++
						}
					case "hash_corrupt":
						if i == 0 {
							v.vector.Candidates.Hits[0].Source = []byte("changed")
						}
					}
					return v
				}
			}
			// Mutate publication only after every worker completes, avoiding shared test races.
			if mode == "deleted_final" || mode == "manifest_final" {
				q.Budget.KeywordHits = 0
				q.Budget.SymbolHits = 0
				h.lanes[0] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult {
					if mode == "deleted_final" {
						f.err = repo.ErrNotFound
					} else {
						f.build.ManifestHash = p.HashBytes([]byte("new"))
					}
					return vals[0]
				}
			}
			out, e := h.Retrieve(ctx, s, q)
			switch mode {
			case "partial", "partial_empty", "lane_timeout":
				if e != nil || out.Status != d.Partial {
					t.Fatal(out, e)
				}
				if mode == "partial_empty" && len(out.Candidates) != 0 {
					t.Fatal(out)
				}
			case "all_disabled", "no_intent":
				if e != nil || !out.Skipped || calls.Load() != 0 {
					t.Fatal(out, e, calls.Load())
				}
			case "no_match":
				if e != nil || out.Status != d.NoMatch || len(out.Seeds()) != 0 {
					t.Fatal(out, e)
				}
			case "one_lane", "vector_only", "symbol_only", "seed_zero":
				if e != nil || out.Status != d.Found {
					t.Fatal(out, e)
				}
				if mode == "seed_zero" && len(out.Seeds()) != 0 {
					t.Fatal(out)
				}
			default:
				if e == nil || out.Status != "" || len(out.Candidates) > 0 || len(out.Seeds()) > 0 {
					t.Fatal(out, e)
				}
				if mode == "cancel" && !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
				if mode == "total_timeout" && !errors.Is(e, context.DeadlineExceeded) {
					t.Fatal(e)
				}
			}
		})
	}
}
func TestStage34ExactDefinition(t *testing.T) {
	f, _, s, q, vals := hybridSetup(t)
	c := vals[2].source.Candidates[0]
	for _, tc := range []struct {
		name    string
		hint    d.SymbolHint
		matches []d.SourceMatch
		want    bool
	}{
		{"qualified", q.Symbols[0], c.Matches, true},
		{"short_only", d.SymbolHint{ShortName: "sample"}, c.Matches, false},
		{"wrong_file", d.SymbolHint{QualifiedName: f.symbols[0].QualifiedName, File: "other.go"}, c.Matches, false},
		{"wrong_receiver", d.SymbolHint{QualifiedName: f.symbols[0].QualifiedName, Receiver: "R"}, c.Matches, false},
		{"unresolved", q.Symbols[0], []d.SourceMatch{{Kind: "direct_unresolved", Term: f.symbols[0].QualifiedName}}, false},
		{"reference", q.Symbols[0], []d.SourceMatch{{Kind: "direct_exact", Term: f.symbols[0].QualifiedName, SymbolID: 1}}, false},
		{"other_definition", q.Symbols[0], []d.SourceMatch{{Kind: "definition_overlap", Term: "other", SymbolID: 1}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q.Symbols = []d.SymbolHint{tc.hint}
			c.Matches = tc.matches
			if exactDefinition(s, c, q) != tc.want {
				t.Fatal(tc)
			}
		})
	}
}

func TestStage34EarlyConflictCancellation(t *testing.T) {
	_, h, s, q, vals := hybridSetup(t)
	ready := make(chan struct{})
	canceled := make(chan struct{})
	h.lanes[2] = func(ctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
		close(ready)
		<-ctx.Done()
		close(canceled)
		return laneResult{err: ctx.Err()}
	}
	for i := 0; i < 2; i++ {
		i := i
		h.lanes[i] = func(ctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
			<-ready
			v := vals[i]
			if i == 1 {
				v.source.Candidates[0].Location.EndLine++
			}
			return v
		}
	}
	out, e := h.Retrieve(context.Background(), s, q)
	if !errors.Is(e, d.ErrIntegrity) || len(out.Candidates) != 0 {
		t.Fatal(out, e)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("sibling not drained")
	}
}
func TestStage34GateAndRequest(t *testing.T) {
	for _, mode := range []string{"scope", "project", "version", "build", "manifest", "request", "boundary"} {
		t.Run(mode, func(t *testing.T) {
			_, h, s, q, _ := hybridSetup(t)
			var calls atomic.Int32
			for i := range h.lanes {
				h.lanes[i] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult { calls.Add(1); return laneResult{} }
			}
			switch mode {
			case "scope":
				s.build.Scope.OwnerID--
			case "project":
				s.build.Scope.ProjectID++
			case "version":
				s.build.Scope.VersionID++
			case "build":
				s.build.BuildID = p.HashBytes([]byte("x"))
			case "manifest":
				s.build.ManifestHash = p.HashBytes([]byte("x"))
			case "request":
				q.Budget.Seeds = 9
			case "boundary":
				s.boundary = &Boundary{}
			}
			out, e := h.Retrieve(context.Background(), s, q)
			if e == nil || len(out.Candidates) != 0 || calls.Load() != 0 {
				t.Fatal(out, e, calls.Load())
			}
		})
	}
}
func TestStage34CompletionOrder(t *testing.T) {
	_, h, s, q, vals := hybridSetup(t)
	var reference []d.HybridCandidate
	for _, order := range [][3]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}} {
		entered := make(chan int, 3)
		release := [3]chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
		left := make(chan int, 3)
		for i := range vals {
			i := i
			h.lanes[i] = func(ctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
				entered <- i
				select {
				case <-release[i]:
				case <-ctx.Done():
					return laneResult{err: ctx.Err()}
				}
				left <- i
				return vals[i]
			}
		}
		done := make(chan HybridResult, 1)
		errs := make(chan error, 1)
		go func() { o, e := h.Retrieve(context.Background(), s, q); done <- o; errs <- e }()
		for i := 0; i < 3; i++ {
			<-entered
		}
		for _, i := range order {
			close(release[i])
			<-left
		}
		out := <-done
		e := <-errs
		if e != nil {
			t.Fatal(e)
		}
		if reference == nil {
			reference = out.Candidates
		} else if !reflect.DeepEqual(reference, out.Candidates) {
			t.Fatal("completion order affected ranks")
		}
	}
}

func TestStage34InFlightParentCancellation(t *testing.T) {
	_, h, s, q, _ := hybridSetup(t)
	entered := make(chan int, 3)
	var ended atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := range h.lanes {
		i := i
		h.lanes[i] = func(ctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
			entered <- i
			<-ctx.Done()
			ended.Add(1)
			return laneResult{err: ctx.Err()}
		}
	}
	done := make(chan HybridResult, 1)
	errs := make(chan error, 1)
	go func() { out, e := h.Retrieve(ctx, s, q); done <- out; errs <- e }()
	for i := 0; i < 3; i++ {
		<-entered
	}
	cancel()
	out := <-done
	e := <-errs
	if !errors.Is(e, context.Canceled) || ended.Load() != 3 || len(out.Candidates) != 0 {
		t.Fatal(out, e, ended.Load())
	}
}
func TestStage34ActualLaneTimeout(t *testing.T) {
	_, h, s, q, _ := hybridSetup(t)
	h.lanes[0] = func(ctx context.Context, _ Snapshot, _ d.CodeSearchRequest) laneResult {
		child, cancel := context.WithTimeout(ctx, time.Millisecond)
		defer cancel()
		<-child.Done()
		return laneResult{err: child.Err()}
	}
	out, e := h.Retrieve(context.Background(), s, q)
	if e != nil || out.Status != d.Partial || len(out.Seeds()) != 1 || out.Lanes[0].Reason != "deadline" {
		t.Fatal(out, e)
	}
}
