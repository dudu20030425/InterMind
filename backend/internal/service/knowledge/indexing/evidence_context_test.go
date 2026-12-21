package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestEvidenceContextPropagationAndCancellation(t *testing.T) {
	for _, stage := range []string{"success", "before", "repository", "embedding", "search", "final_active", "expired", "backend_deadline", "backend_canceled"} {
		t.Run(stage, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			base := context.WithValue(context.Background(), testContextKey{}, "selection-value")
			deadline := time.Now().Add(time.Hour)
			if stage == "expired" {
				deadline = time.Now().Add(-time.Hour)
			}
			ctx, cancel := context.WithDeadline(base, deadline)
			defer cancel()
			check := func(c context.Context) {
				t.Helper()
				d, ok := c.Deadline()
				if c != ctx || c.Value(testContextKey{}) != "selection-value" || !ok || !d.Equal(deadline) {
					t.Error("context/value/deadline not passed through")
				}
			}
			c := evidenceConfig(h, .5)
			c.Model.Backend = embedFunc(func(c context.Context, texts []string) ([][]float64, error) {
				check(c)
				h.embeds.Add(1)
				if !reflect.DeepEqual(texts, []string{h.request().Query}) {
					t.Error("query rewritten")
				}
				if stage == "embedding" {
					cancel()
				}
				return validVectors(1), nil
			})
			h.read.activeFn = func(c context.Context, scope domain.KnowledgeScope) (ActiveGeneration, error) {
				check(c)
				a, err := h.repo.Active(c, scope)
				if stage == "repository" || (stage == "final_active" && h.read.activeCalls.Load() == 2) {
					cancel()
				}
				return a, err
			}
			h.sdk.searchFn = func(c context.Context, call searchCall) ([]client.SearchResult, error) {
				check(c)
				if call.topK != h.request().TopK || call.collection != h.manifest.Collection || call.metric != entity.COSINE {
					t.Error("search parameters changed")
				}
				switch stage {
				case "search":
					cancel()
				case "backend_deadline":
					return nil, fmt.Errorf("PRIVATE_MARKER: %w", context.DeadlineExceeded)
				case "backend_canceled":
					return nil, fmt.Errorf("PRIVATE_MARKER: %w", context.Canceled)
				}
				return []client.SearchResult{searchResult(h.sdk.rows[call.collection][:1], []float32{.5})}, nil
			}
			s := evidenceSelector(t, h, c)
			if stage == "before" {
				cancel()
			}
			out, err := s.Select(ctx, h.principal(), h.request())
			if stage == "success" {
				if err != nil || out.Summary.Reason != EvidenceAccepted || h.embeds.Load() != 1 || h.sdk.searches.Load() != 1 {
					t.Fatal("composition failed", err)
				}
				t.Log("COMPOSITION: Principal -> actual Knowledge Service -> ActiveGeneration/frozen records -> raw query Embedding -> native SDK Search -> SourceRegistry -> selection; embedding=1 search=1; original context/deadline/value/TopK retained")
				return
			}
			want := context.Canceled
			if stage == "expired" || stage == "backend_deadline" {
				want = context.DeadlineExceeded
			}
			zeroSelection(t, out, err, want)
		})
	}
}

// Cancel a real underlying context on a specified local checkpoint. This is
// deterministic, with no scheduler/timing assumption about the short filter.
type evidenceCheckpointContext struct {
	context.Context
	cancel    context.CancelFunc
	calls, at int
}

func (c *evidenceCheckpointContext) Err() error {
	c.calls++
	if c.calls == c.at {
		c.cancel()
	}
	return c.Context.Err()
}

func TestEvidenceFilterCancellationCheckpoints(t *testing.T) {
	h := newRetrievalHarness(t, false)
	evidenceScores(h, []float32{.5})
	raw, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	if err != nil {
		t.Fatal(err)
	}
	s := evidenceSelector(t, h, evidenceConfig(h, .5))
	for at := 1; at <= 3; at++ {
		ctx, cancel := context.WithCancel(context.Background())
		c := &evidenceCheckpointContext{Context: ctx, cancel: cancel, at: at}
		out, err := selectValidatedEvidence(c, raw, h.request(), s.policy)
		cancel()
		zeroSelection(t, out, err, context.Canceled)
		if c.calls != at {
			t.Fatal("missed pre-filter/loop/final checkpoint")
		}
	}
}

func TestEvidenceActiveSwitchRejectsWholeSelection(t *testing.T) {
	h := newRetrievalHarness(t, false)
	s := evidenceSelector(t, h, evidenceConfig(h, .75))
	rows := append([]StoredRecord(nil), h.sdk.rows[h.manifest.Collection][:1]...)
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h.sdk.searchFn = func(c context.Context, _ searchCall) ([]client.SearchResult, error) {
		close(entered)
		select {
		case <-release:
			return []client.SearchResult{searchResult(rows, []float32{-.5})}, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	type outcome struct {
		out EvidenceSelectionResult
		err error
	}
	done := make(chan outcome, 1)
	go func() { out, err := s.Select(ctx, h.principal(), h.request()); done <- outcome{out, err} }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("search barrier", ctx.Err())
	}
	b := rebuild(t, h.bundle, "snapshot-2", h.bundle.Options)
	m := manifestFor(t, "retrieval-gen-2", "retrieval_generation_two", b)
	h.publishFixture(t, m, b)
	close(release)
	select {
	case o := <-done:
		zeroSelection(t, o.out, o.err, access.ErrBackendFailure)
	case <-ctx.Done():
		t.Fatal("selection stuck", ctx.Err())
	}
	if h.embeds.Load() != 1 || h.sdk.searches.Load() != 1 {
		t.Fatal("unexpected retry")
	}
	// A distinct request may use the newly published fixture, but the failed
	// request never fabricates a no_match based on its low-scoring stale row.
	h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
		return []client.SearchResult{searchResult(h.sdk.rows[c.collection][:1], []float32{.75})}, nil
	}
	next, err := s.Select(context.Background(), h.principal(), h.request())
	if err != nil || next.Result.Evidence[0].Document.VersionID != b.Document.VersionID {
		t.Fatal("new active not selected", err)
	}
	t.Log("ACTIVE_SWITCH: low-score old candidate rejected before filtering; no retry; separate next request uses new published generation")
}

func TestEvidenceConcurrentIndependentRequests(t *testing.T) {
	h := newRetrievalHarness(t, true)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := evidenceConfig(h, .5)
	c.Model.Backend = embedFunc(func(c context.Context, _ []string) ([][]float64, error) {
		h.embeds.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return validVectors(1), nil
		case <-c.Done():
			return nil, c.Err()
		}
	})
	s := evidenceSelector(t, h, c)
	type outcome struct {
		out EvidenceSelectionResult
		err error
	}
	done := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() { out, err := s.Select(ctx, h.principal(), h.request()); done <- outcome{out, err} }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("independent requests did not both reach embedding", ctx.Err())
		}
	}
	close(release)
	results := make([]EvidenceSelectionResult, 0, 2)
	for i := 0; i < 2; i++ {
		select {
		case o := <-done:
			if o.err != nil {
				t.Fatal(o.err)
			}
			results = append(results, o.out)
		case <-ctx.Done():
			t.Fatal("request stuck", ctx.Err())
		}
	}
	if !reflect.DeepEqual(results[0], results[1]) || h.embeds.Load() != 2 || h.sdk.searches.Load() != 2 {
		t.Fatal("independent request/call counts wrong")
	}
	a, b := results[0].Result.Evidence, results[1].Result.Evidence
	if &a[0] == &b[0] || a[0].Score == b[0].Score || &a[0].Document.TechnicalApplicability.Versions[0] == &b[0].Document.TechnicalApplicability.Versions[0] {
		t.Fatal("cross-request alias")
	}
	*a[0].Score = -1
	a[0].Document.TechnicalApplicability.Versions[0] = "mutated"
	a[0].Chunk.Content = "mutated"
	if *b[0].Score < .5 || b[0].Document.TechnicalApplicability.Versions[0] == "mutated" || b[0].Chunk.Content == "mutated" {
		t.Fatal("cross-request mutation")
	}
	t.Log("CHANNEL_BARRIER: both independent requests entered embedding before release; embedding=2 search=2; evidence slices, Score pointers and Versions slices isolated")
}
