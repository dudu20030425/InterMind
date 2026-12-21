package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestRetrievalCancellationAllStages(t *testing.T) {
	for _, stage := range []string{"before", "active", "generation", "publication", "approval", "schema", "index", "embedding", "search", "task", "candidate_approval", "final_active"} {
		t.Run(stage, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch stage {
			case "publication":
				h.read.publicationFn = func(c context.Context, id string) (RetrievalPublication, error) {
					p, err := h.repo.Publication(c, id)
					cancel()
					return p, err
				}
			case "before":
				cancel()
			case "active", "final_active":
				h.read.activeFn = func(c context.Context, s domain.KnowledgeScope) (ActiveGeneration, error) {
					a, err := h.repo.Active(c, s)
					if stage == "active" || h.read.activeCalls.Load() == 2 {
						cancel()
					}
					return a, err
				}
			case "generation":
				h.read.generationFn = func(c context.Context, id string) (GenerationState, error) {
					g, err := h.repo.Generation(c, id)
					cancel()
					return g, err
				}
			case "approval", "candidate_approval":
				h.backend.approval = approvalFunc(func(context.Context, DocumentApproval) error {
					n := h.approvals.Add(1)
					if stage == "approval" || n == 2 {
						cancel()
					}
					return nil
				})
			case "schema":
				h.sdk.describeFn = func(context.Context, string) (*entity.Collection, error) {
					s, err := ExpectedSchema(importConfig(h.manifest, h.manifest.Documents[0]))
					cancel()
					return &entity.Collection{Name: h.manifest.Collection, Schema: s}, err
				}
			case "index":
				h.sdk.indexFn = func(context.Context, string, string) ([]entity.Index, error) {
					i, err := entity.NewIndexHNSW(entity.COSINE, 16, 128)
					cancel()
					return []entity.Index{i}, err
				}
			case "embedding":
				h.backend.model.Backend = embedFunc(func(context.Context, []string) ([][]float64, error) {
					h.embeds.Add(1)
					cancel()
					return validVectors(1), nil
				})
			case "search":
				h.sdk.searchFn = func(context.Context, searchCall) ([]client.SearchResult, error) {
					cancel()
					return []client.SearchResult{searchResult(h.sdk.rows[h.manifest.Collection][:1], []float32{0})}, nil
				}
			case "task":
				h.read.taskFn = func(c context.Context, id string) (ImportState, error) {
					s, err := h.repo.Task(c, id)
					cancel()
					return s, err
				}
			}
			out, err := h.backend.Retrieve(ctx, h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, context.Canceled)
		})
	}
	h := newRetrievalHarness(t, false)
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	out, err := h.backend.Retrieve(expired, h.backend.route, h.request().Query, 3)
	zeroRetrieval(t, out, err, context.DeadlineExceeded)
	var typedNil *nilContext
	for _, c := range []context.Context{nil, typedNil} {
		out, err := h.backend.Retrieve(c, h.backend.route, h.request().Query, 3)
		zeroRetrieval(t, out, err, ErrConfig)
	}
	for _, stage := range []string{"repository", "embedding", "search"} {
		t.Run("timeout_"+stage, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			e := fmt.Errorf("PRIVATE_MARKER: %w", context.DeadlineExceeded)
			switch stage {
			case "repository":
				h.read.activeFn = func(context.Context, domain.KnowledgeScope) (ActiveGeneration, error) { return ActiveGeneration{}, e }
			case "embedding":
				h.backend.model.Backend = embedFunc(func(context.Context, []string) ([][]float64, error) { return nil, e })
			case "search":
				h.sdk.searchFn = func(context.Context, searchCall) ([]client.SearchResult, error) { return nil, e }
			}
			out, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
			zeroRetrieval(t, out, err, context.DeadlineExceeded)
		})
	}
}

func TestRetrievalActiveSwitchAndHistoricalRejection(t *testing.T) {
	h := newRetrievalHarness(t, false)
	first, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	if err != nil {
		t.Fatal(err)
	}
	secondBundle := rebuild(t, h.bundle, "snapshot-2", h.bundle.Options)
	second := manifestFor(t, "retrieval-gen-2", "retrieval_generation_two", secondBundle)
	entered := make(chan struct{})
	release := make(chan struct{})
	type outcome struct {
		out domain.RetrievalResult
		err error
	}
	done := make(chan outcome, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.sdk.searchFn = func(c context.Context, call searchCall) ([]client.SearchResult, error) {
		if call.collection != h.manifest.Collection {
			t.Error("searched wrong initial active")
		}
		rows := h.sdk.rows[call.collection][:1]
		close(entered)
		select {
		case <-release:
			return []client.SearchResult{searchResult(rows, []float32{.5})}, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	go func() {
		out, err := h.backend.Retrieve(ctx, h.backend.route, h.request().Query, 3)
		done <- outcome{out, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("search did not reach barrier")
	}
	h.publishFixture(t, second, secondBundle)
	close(release)
	select {
	case result := <-done:
		zeroRetrieval(t, result.out, result.err, ErrGenerationChanged)
	case <-time.After(10 * time.Second):
		t.Fatal("search did not finish")
	}
	h.sdk.searchFn = func(_ context.Context, call searchCall) ([]client.SearchResult, error) {
		if call.collection != second.Collection || call.collection == h.registration.Collection {
			t.Fatal("new active not used")
		}
		return []client.SearchResult{searchResult(h.sdk.rows[call.collection][:1], []float32{.5})}, nil
	}
	next, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	if err != nil || next.Evidence[0].Document.VersionID != secondBundle.Document.VersionID || next.Evidence[0].Document.VersionID == first.Evidence[0].Document.VersionID {
		t.Fatal("new generation routing failed", err)
	}
	h.sdk.searchFn = func(_ context.Context, call searchCall) ([]client.SearchResult, error) {
		if call.collection != second.Collection {
			t.Error("searched historical collection")
		}
		return []client.SearchResult{searchResult(h.sdk.rows[h.manifest.Collection][:1], []float32{.5})}, nil
	}
	out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
	zeroRetrieval(t, out, err, ErrRetrievedRecord)
	t.Log("ACTIVE_SWITCH_CHANNEL: fixed old generation during request; post-search pointer change rejected; next request uses new collection; historical candidate rejected")
}

func TestRetrievalConcurrentOwnershipAndErrorPrivacy(t *testing.T) {
	h := newRetrievalHarness(t, false)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.backend.model.Backend = embedFunc(func(c context.Context, ts []string) ([][]float64, error) {
		h.embeds.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return validVectors(1), nil
		case <-c.Done():
			return nil, c.Err()
		}
	})
	type outcome struct {
		out domain.RetrievalResult
		err error
	}
	done := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() { out, err := h.service.Retrieve(ctx, h.principal(), h.request()); done <- outcome{out, err} }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("independent retrieval did not enter barrier")
		}
	}
	close(release)
	results := []domain.RetrievalResult{}
	for i := 0; i < 2; i++ {
		select {
		case o := <-done:
			if o.err != nil {
				t.Fatal(o.err)
			}
			results = append(results, o.out)
		case <-time.After(10 * time.Second):
			t.Fatal("retrieval did not return")
		}
	}
	if h.embeds.Load() != 2 || h.sdk.searches.Load() != 2 || h.read.taskCalls.Load() != 2 || !reflect.DeepEqual(sortedIDs(results[0].Evidence), sortedIDs(results[1].Evidence)) {
		t.Fatal("request-local plan cache/concurrency mismatch")
	}
	*results[0].Evidence[0].Score = 99
	results[0].Evidence[0].Document.TechnicalApplicability.Versions[0] = "changed"
	if *results[1].Evidence[0].Score == 99 || results[1].Evidence[0].Document.TechnicalApplicability.Versions[0] == "changed" {
		t.Fatal("retrieval output ownership shared")
	}
	task, err := h.repo.Task(context.Background(), taskID(t, h.manifest))
	if err != nil || task.Plan.Records[0].Metadata[0] != '{' {
		t.Fatal("result mutation damaged trusted state")
	}
	h.sdk.searchFn = func(context.Context, searchCall) ([]client.SearchResult, error) {
		return nil, errors.New("PRIVATE_MARKER secret query and connection")
	}
	out, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	zeroRetrieval(t, out, err, access.ErrBackendFailure)
	t.Log("CONCURRENT_RETRIEVAL_CHANNEL: two requests entered query embedding before release; independent scores/versions and per-request plan reads")
}
