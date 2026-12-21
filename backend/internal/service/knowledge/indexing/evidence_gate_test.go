package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
)

func TestEvidenceLowScoreCannotBypassGates(t *testing.T) {
	for _, mode := range []string{"bad_metadata", "duplicate_metadata", "source", "scope", "content", "version", "nan", "inf", "out_of_range", "source_registry_missing", "source_registry_mismatch"} {
		t.Run(mode, func(t *testing.T) {
			h := newRetrievalHarness(t, true)
			c := evidenceConfig(h, .75)
			want := error(access.ErrBackendFailure)
			switch mode {
			case "source_registry_missing":
				c.Sources = nil
				want = access.ErrSourceUnavailable
			case "source_registry_mismatch":
				c.Sources[0].Title = "different trusted title"
				want = access.ErrSourceMismatch
			}
			s := evidenceSelector(t, h, c)
			h.sdk.searchFn = func(_ context.Context, call searchCall) ([]client.SearchResult, error) {
				row := cloneStored(h.sdk.rows[call.collection][0])
				score := float32(-.5) // all finite candidates would be rejected by .75
				var md recordMetadata
				if err := json.Unmarshal(row.Metadata, &md); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "source":
					md.Source.Title = "PRIVATE_MARKER"
				case "scope":
					md.Scope.ProjectID = "Other-Project"
				case "version":
					md.Document.Revision = "snapshot-99"
				case "nan":
					score = float32(math.NaN())
				case "inf":
					score = float32(math.Inf(-1))
				case "out_of_range":
					score = -2
				case "content":
					row.Content = "PRIVATE_MARKER forged content"
				}
				var err error
				row.Metadata, err = json.Marshal(md)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "bad_metadata" {
					row.Metadata = []byte(`{"PRIVATE_MARKER":`)
				}
				if mode == "duplicate_metadata" {
					row.Metadata = append([]byte(`{"schema_version":1,`), row.Metadata[1:]...)
				}
				return []client.SearchResult{searchResult([]StoredRecord{row}, []float32{score})}, nil
			}
			out, err := s.Select(context.Background(), h.principal(), h.request())
			zeroSelection(t, out, err, want)
			if h.embeds.Load() != 1 || h.sdk.searches.Load() != 1 {
				t.Fatal("expected complete real retrieval before rejection")
			}
			if mode == "source_registry_missing" || mode == "source_registry_mismatch" {
				if h.read.taskCalls.Load() != 1 {
					t.Fatal("frozen record was not verified before SourceRegistry")
				}
				t.Logf("REAL_SOURCE_REGISTRY_GATE: low score=-0.5 min=0.75 task_reads=%d embedding=1 search=1 err=%v; no successful summary", h.read.taskCalls.Load(), err)
			}
		})
	}
}

func TestEvidenceAuthorizationAndSafeErrors(t *testing.T) {
	for _, mode := range []string{"wrong_owner", "wrong_scope", "empty_query", "topk", "backend", "nil_selector", "empty_selector", "nil_context", "typed_nil_context"} {
		t.Run(mode, func(t *testing.T) {
			h := newRetrievalHarness(t, true)
			s := evidenceSelector(t, h, evidenceConfig(h, .5))
			p, req := h.principal(), h.request()
			ctx := context.Context(context.Background())
			want := error(access.ErrAccessDenied)
			switch mode {
			case "wrong_owner":
				p.UserID--
			case "wrong_scope":
				req.Scope.ProjectID = "other"
			case "empty_query":
				req.Query = ""
				want = access.ErrInvalidRequest
			case "topk":
				req.TopK = 21
				want = access.ErrInvalidRequest
			case "backend":
				want = access.ErrBackendFailure
				h.sdk.searchFn = func(context.Context, searchCall) ([]client.SearchResult, error) {
					return nil, errors.New("PRIVATE_MARKER query/project/DSN secret")
				}
			case "nil_selector":
				s = nil
				want = ErrConfig
			case "empty_selector":
				s = &EvidenceSelector{}
				want = ErrConfig
			case "nil_context":
				ctx = nil
				want = ErrConfig
			case "typed_nil_context":
				var n *nilContext
				ctx = n
				want = ErrConfig
			}
			out, err := s.Select(ctx, p, req)
			zeroSelection(t, out, err, want)
			if mode != "backend" && (h.embeds.Load() != 0 || h.sdk.searches.Load() != 0) {
				t.Fatal("invalid request invoked external boundary")
			}
		})
	}
}

func TestEvidenceWholeResultValidatedBeforeThreshold(t *testing.T) {
	h := newRetrievalHarness(t, false)
	s := evidenceSelector(t, h, evidenceConfig(h, .75))
	evidenceScores(h, []float32{-.5})
	for _, mode := range []string{"nil_score", "nan", "scope", "content_hash", "too_many", "status"} {
		t.Run(mode, func(t *testing.T) {
			raw, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "nil_score":
				raw.Evidence[0].Score = nil
			case "nan":
				*raw.Evidence[0].Score = math.NaN()
			case "scope":
				raw.Evidence[0].Source.Scope.KnowledgeBaseID = "other"
			case "content_hash":
				raw.Evidence[0].Chunk.ContentHash = "invalid"
			case "too_many":
				for len(raw.Evidence) <= h.request().TopK {
					raw.Evidence = append(raw.Evidence, raw.Evidence[0])
				}
			case "status":
				raw.Status = domain.RetrievalNoMatch
			}
			out, err := selectValidatedEvidence(context.Background(), raw, h.request(), s.policy)
			zeroSelection(t, out, err, ErrEvidenceSelection)
		})
	}
}
