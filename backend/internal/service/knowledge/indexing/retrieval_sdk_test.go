package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestRetrievalSDKResultValidation(t *testing.T) {
	for _, name := range []string{"groups_zero", "groups_two", "sdk_error", "group_error", "count_negative", "count_large", "pk_missing", "pk_typed_nil", "pk_name", "pk_type", "pk_length", "field_pk_mismatch", "scores_missing", "score_nan", "score_inf", "score_range", "nil_field", "typed_nil_field", "duplicate_field", "missing_field", "unknown_field", "content_type", "content_length", "content_utf8", "metadata_type", "dynamic_metadata", "duplicate_pk", "bad_pk", "group_by"} {
		t.Run(name, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			kind := error(ErrSearchResult)
			h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
				rows := h.sdk.rows[c.collection][:2]
				g := searchResult(rows, []float32{0, -.25})
				switch name {
				case "groups_zero":
					return nil, nil
				case "groups_two":
					return []client.SearchResult{g, g}, nil
				case "sdk_error":
					return []client.SearchResult{g}, errors.New("PRIVATE_MARKER endpoint")
				case "group_error":
					g.Err = errors.New("PRIVATE_MARKER group")
				case "count_negative":
					g.ResultCount = -1
				case "count_large":
					g.ResultCount = 4
				case "pk_missing":
					g.IDs = nil
				case "pk_typed_nil":
					var p *entity.ColumnVarChar
					g.IDs = p
				case "pk_name":
					g.IDs = entity.NewColumnVarChar("other", g.IDs.(*entity.ColumnVarChar).Data())
				case "pk_type":
					g.IDs = entity.NewColumnInt64("id", []int64{1, 2})
				case "pk_length":
					g.IDs = g.IDs.Slice(0, 1)
				case "field_pk_mismatch":
					g.Fields[0].(*entity.ColumnVarChar).Data()[0] = strings.Repeat("f", 64)
				case "scores_missing":
					g.Scores = g.Scores[:1]
				case "score_nan":
					g.Scores[0] = float32(math.NaN())
				case "score_inf":
					g.Scores[0] = float32(math.Inf(-1))
				case "score_range":
					g.Scores[0] = 1.01
				case "nil_field":
					g.Fields[1] = nil
				case "typed_nil_field":
					var p *entity.ColumnVarChar
					g.Fields[1] = p
				case "duplicate_field":
					g.Fields[1] = g.Fields[0]
				case "missing_field":
					g.Fields = g.Fields[:2]
				case "unknown_field":
					g.Fields[1] = entity.NewColumnVarChar("unexpected", []string{"a", "b"})
				case "content_type":
					g.Fields[1] = entity.NewColumnInt64("content", []int64{1, 2})
				case "content_length":
					g.Fields[1].(*entity.ColumnVarChar).Data()[0] = strings.Repeat("x", 4097)
				case "content_utf8":
					g.Fields[1].(*entity.ColumnVarChar).Data()[0] = string([]byte{0xff})
				case "metadata_type":
					g.Fields[2] = entity.NewColumnVarChar("metadata", []string{"{}", "{}"})
				case "dynamic_metadata":
					g.Fields[2].(*entity.ColumnJSONBytes).WithIsDynamic(true)
				case "duplicate_pk":
					ids := []string{string(rows[0].ChunkID), string(rows[0].ChunkID)}
					g.IDs = entity.NewColumnVarChar("id", ids)
					g.Fields[0] = entity.NewColumnVarChar("id", ids)
				case "bad_pk":
					ids := []string{"invalid", string(rows[1].ChunkID)}
					g.IDs = entity.NewColumnVarChar("id", ids)
					g.Fields[0] = entity.NewColumnVarChar("id", ids)
				case "group_by":
					g.GroupByValue = entity.NewColumnVarChar("group", []string{"a", "b"})
				}
				return []client.SearchResult{g}, nil
			}
			if name == "sdk_error" || name == "group_error" {
				kind = ErrSearch
			}
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, kind)
		})
	}
	h := newRetrievalHarness(t, false)
	h.sdk.searchFn = func(context.Context, searchCall) ([]client.SearchResult, error) {
		return []client.SearchResult{searchResult(nil, nil)}, nil
	}
	out, err := h.service.Retrieve(context.Background(), h.principal(), h.request())
	if err != nil || out.Status != "no_match" || len(out.Evidence) != 0 || h.read.activeCalls.Load() != 2 {
		t.Fatal("valid empty response not no_match", err)
	}
}

func TestRetrievalSchemaAndConfiguration(t *testing.T) {
	for _, mode := range []string{"schema_type", "schema_error", "schema_manifest", "metric", "index_error"} {
		t.Run(mode, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			if mode == "metric" || mode == "index_error" {
				h.sdk.indexFn = func(context.Context, string, string) ([]entity.Index, error) {
					if mode == "index_error" {
						return nil, errors.New("PRIVATE_MARKER")
					}
					return []entity.Index{entity.NewGenericIndex("idx", entity.HNSW, map[string]string{"metric_type": "L2"})}, nil
				}
			} else {
				h.sdk.describeFn = func(context.Context, string) (*entity.Collection, error) {
					if mode == "schema_error" {
						return nil, errors.New("PRIVATE_MARKER")
					}
					schema, err := ExpectedSchema(importConfig(h.manifest, h.manifest.Documents[0]))
					if err != nil {
						return nil, err
					}
					if mode == "schema_type" {
						schema.Fields[3].DataType = entity.FieldTypeBinaryVector
					} else {
						schema.Description = "old-schema"
					}
					return &entity.Collection{Name: h.manifest.Collection, Schema: schema}, nil
				}
			}
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, ErrSchema)
			if h.embeds.Load() != 0 || h.sdk.searches.Load() != 0 {
				t.Fatal("schema failure reached model/search")
			}
		})
	}
	h := newRetrievalHarness(t, false)
	for _, mode := range []string{"nil_repo", "typed_nil_repo", "nil_model", "typed_nil_model", "nil_sdk", "typed_nil_sdk", "nil_approval", "database", "disabled", "ef_large", "ef_negative", "profile", "document_input_policy", "query_policy"} {
		t.Run(mode, func(t *testing.T) {
			cfg := RetrievalConfig{Registration: h.registration}
			var repo RetrievalRepository = h.read
			q := QueryEmbeddingBinding{h.profile, RawQueryV1, h.backend.model.Backend}
			bc := BoundSearchClient{h.manifest.Database, h.sdk}
			a := h.backend.approval
			switch mode {
			case "document_input_policy":
				q.Profile.InputPolicy = "prefix-document"
			case "nil_repo":
				repo = nil
			case "typed_nil_repo":
				repo = (*retrievalReadRepo)(nil)
			case "nil_model":
				q.Backend = nil
			case "typed_nil_model":
				q.Backend = embedFunc(nil)
			case "nil_sdk":
				bc.Client = nil
			case "typed_nil_sdk":
				bc.Client = (*retrievalSDK)(nil)
			case "nil_approval":
				a = approvalFunc(nil)
			case "database":
				bc.Database = "default"
			case "disabled":
				cfg.Registration.Enabled = false
			case "ef_large":
				cfg.EF = MaxSearchEF + 1
			case "ef_negative":
				cfg.EF = -1
			case "profile":
				q.Profile.Model = ""
			case "query_policy":
				q.QueryPolicy = "prefix-query"
			}
			backend, err := NewRetrievalBackend(cfg, repo, q, bc, a)
			if backend != nil {
				t.Fatal("bad config accepted")
			}
			expectError(t, err, ErrConfig)
		})
	}
	h.backend.ef = 2
	out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
	zeroRetrieval(t, out, err, ErrRetrievalRequest)
	if !reflect.DeepEqual(out, domain.RetrievalResult{}) {
		t.Fatal("nonzero result")
	}
}
