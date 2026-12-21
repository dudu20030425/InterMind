package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestUnifiedRetrievalPublicPrivateAndSDK(t *testing.T) {
	for _, private := range []bool{false, true} {
		t.Run(fmt.Sprint(private), func(t *testing.T) {
			h := newRetrievalHarness(t, private)
			request := h.request()
			ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), testContextKey{}, "retrieval"), time.Minute)
			defer cancel()
			e, err := NewEinoAdapter(einoFunc(func(c context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
				h.embeds.Add(1)
				if c.Value(testContextKey{}) != "retrieval" || len(texts) != 1 || texts[0] != request.Query {
					t.Fatal("query changed/context lost")
				}
				want, _ := ctx.Deadline()
				got, ok := c.Deadline()
				if !ok || want != got {
					t.Fatal("deadline changed")
				}
				return validVectors(1), nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			h.backend.model.Backend = e
			h.sdk.searchFn = func(_ context.Context, c searchCall) ([]client.SearchResult, error) {
				if c.collection != h.manifest.Collection || c.collection == h.registration.Collection || len(c.partitions) != 0 || c.expr != "" || c.vectorField != "vector" || c.metric != entity.COSINE || c.topK != 3 || !reflect.DeepEqual(c.fields, []string{"id", "content", "metadata"}) || len(c.vectors) != 1 {
					t.Fatal("wrong SDK search binding")
				}
				v, ok := c.vectors[0].(entity.FloatVector)
				if !ok || !reflect.DeepEqual([]float32(v), []float32{1, .5, -.25}) {
					t.Fatal("wrong SDK vector")
				}
				if _, ok := c.params.(*entity.IndexHNSWSearchParam); !ok || c.params.Params()["ef"] != 64 {
					t.Fatal("wrong HNSW parameter")
				}
				options := client.SearchQueryOption{}
				for _, apply := range c.options {
					apply(&options)
				}
				if options.ConsistencyLevel != entity.ClStrong {
					t.Fatal("strong read not requested")
				}
				h.sdk.mu.Lock()
				rows := append([]StoredRecord(nil), h.sdk.rows[c.collection][:3]...)
				h.sdk.mu.Unlock()
				return []client.SearchResult{searchResult(rows, []float32{-.5, 0, 0})}, nil
			}
			result, err := h.service.Retrieve(ctx, h.principal(), request)
			if err != nil || result.Status != domain.RetrievalMatched || len(result.Evidence) != 3 || result.ValidateFor(request) != nil {
				t.Fatal("unified retrieval failed", err)
			}
			if h.embeds.Load() != 1 || h.sdk.searches.Load() != 1 || h.read.taskCalls.Load() != 1 || h.approvals.Load() != 2 {
				t.Fatal("one query embed/search and one plan per document expected")
			}
			if *result.Evidence[0].Score != 0 || *result.Evidence[1].Score != 0 || *result.Evidence[2].Score != -.5 || result.Evidence[0].Chunk.ChunkID > result.Evidence[1].Chunk.ChunkID {
				t.Fatal("zero/negative score or tie ordering changed")
			}
			if private && result.Evidence[0].Source.Scope.OwnerID != ^uint64(0) {
				t.Fatal("owner precision lost")
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			t.Log("RETRIEVAL_EXAMPLE=" + string(data))
		})
	}
}

func TestRetrievalPermissionGatesBeforeBackend(t *testing.T) {
	for _, name := range []string{"invalid_principal", "owner", "project", "knowledge_base", "unregistered", "disabled", "invalid_query", "invalid_topk", "invalid_scope"} {
		t.Run(name, func(t *testing.T) {
			h := newRetrievalHarness(t, true)
			p, req := h.principal(), h.request()
			service := h.service
			kind := error(access.ErrAccessDenied)
			switch name {
			case "invalid_principal":
				p.UserID = 0
				kind = access.ErrUnauthenticated
			case "owner":
				p.UserID--
			case "project":
				req.Scope.ProjectID = "other-project"
			case "knowledge_base", "unregistered":
				req.Scope.KnowledgeBaseID = "other-kb"
			case "disabled":
				reg := h.registration
				reg.Enabled = false
				var err error
				service, err = access.NewService([]access.Registration{reg}, []domain.SourceRecord{h.bundle.Source}, h.backend)
				if err != nil {
					t.Fatal(err)
				}
			case "invalid_query":
				req.Query = " "
				kind = access.ErrInvalidRequest
			case "invalid_topk":
				req.TopK = 21
				kind = access.ErrInvalidRequest
			case "invalid_scope":
				req.Scope.OwnerID = 0
				kind = access.ErrInvalidRequest
			}
			out, err := service.Retrieve(context.Background(), p, req)
			zeroRetrieval(t, out, err, kind)
			if h.read.activeCalls.Load() != 0 || h.read.generationCalls.Load() != 0 || h.read.taskCalls.Load() != 0 || h.embeds.Load() != 0 || h.sdk.searches.Load() != 0 {
				t.Fatal("unauthorized request reached backend")
			}
		})
	}
	h := newRetrievalHarness(t, false)
	service, err := access.NewService([]access.Registration{h.registration}, nil, h.backend)
	if err != nil {
		t.Fatal(err)
	}
	out, err := service.Retrieve(context.Background(), h.principal(), h.request())
	zeroRetrieval(t, out, err, access.ErrSourceUnavailable)
	if h.sdk.searches.Load() != 1 {
		t.Fatal("source registry test did not exercise real retrieval output")
	}
}

func TestRetrievalRouteProfileAndActiveGates(t *testing.T) {
	for _, name := range []string{"static_collection", "static_database", "no_active", "zero_active_version", "positive_active_version", "publication_error", "publication_version", "publication_digest", "receipt_corruption", "active_read_error", "generation_read_error", "staging", "ready", "writer", "manifest_hash", "wrong_database", "wrong_scope", "empty_proof", "summary", "model", "model_revision", "dimension", "manifest_model", "manifest_revision", "manifest_dimension", "input_policy"} {
		t.Run(name, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			route := h.backend.route
			kind := error(ErrActiveGeneration)
			switch name {
			case "model":
				h.backend.model.Profile.Model = "other-model"
			case "model_revision":
				h.backend.model.Profile.ModelRevision = "weights-2"
			case "dimension":
				h.backend.model.Profile.Dimension = 4
			case "positive_active_version":
				h.read.activeFn = func(c context.Context, s domain.KnowledgeScope) (ActiveGeneration, error) {
					a, err := h.repo.Active(c, s)
					a.Version++
					return a, err
				}
			case "publication_error":
				h.read.publicationFn = func(context.Context, string) (RetrievalPublication, error) {
					return RetrievalPublication{}, errors.New("PRIVATE_MARKER publication read")
				}
				kind = ErrRetrievalRepository
			case "publication_version", "publication_digest":
				h.read.publicationFn = func(c context.Context, id string) (RetrievalPublication, error) {
					p, err := h.repo.Publication(c, id)
					if name == "publication_version" {
						p.Receipt.Active.Version++
					} else {
						p.ManifestDigest = strings.Repeat("0", 64)
					}
					return p, err
				}
			case "receipt_corruption":
				h.repo.mu.Lock()
				h.repo.generations[h.manifest.GenerationID].receipt.Active.Version++
				h.repo.mu.Unlock()
				kind = ErrRetrievalRepository
			case "static_collection":
				route.Collection = "arbitrary"
				kind = ErrRetrievalRequest
			case "static_database":
				route.Database = "default"
				kind = ErrRetrievalRequest
			case "no_active":
				h.read.activeFn = func(context.Context, domain.KnowledgeScope) (ActiveGeneration, error) { return ActiveGeneration{}, nil }
				kind = ErrNoActiveGeneration
			case "zero_active_version":
				h.read.activeFn = func(context.Context, domain.KnowledgeScope) (ActiveGeneration, error) {
					return ActiveGeneration{h.manifest.GenerationID, 0}, nil
				}
			case "active_read_error":
				h.read.activeFn = func(context.Context, domain.KnowledgeScope) (ActiveGeneration, error) {
					return ActiveGeneration{}, errors.New("PRIVATE_MARKER credentials")
				}
				kind = ErrRetrievalRepository
			case "generation_read_error":
				h.read.generationFn = func(context.Context, string) (GenerationState, error) {
					return GenerationState{}, errors.New("PRIVATE_MARKER")
				}
				kind = ErrRetrievalRepository
			default:
				h.read.generationFn = func(c context.Context, id string) (GenerationState, error) {
					g, err := h.repo.Generation(c, id)
					if err != nil {
						return g, err
					}
					switch name {
					case "staging":
						g.Status = Staging
					case "ready":
						g.Status = Ready
					case "writer":
						g.Writer = "writer"
					case "manifest_hash":
						g.ManifestDigest = strings.Repeat("0", 64)
					case "wrong_database":
						g.Manifest.Database = "other_db"
						g.ManifestDigest = digestJSON(g.Manifest)
					case "wrong_scope":
						g.Manifest.Scope.KnowledgeBaseID = "other"
						for i := range g.Manifest.Documents {
							g.Manifest.Documents[i].Source.Scope = g.Manifest.Scope
							g.Manifest.Documents[i].Document.Scope = g.Manifest.Scope
						}
						g.ManifestDigest = digestJSON(g.Manifest)
					case "empty_proof":
						g.Proof = ""
					case "summary":
						g.Imports[0].Status = Pending
					case "manifest_model":
						g.Manifest.Profile.Model = "other-model"
						g.ManifestDigest = digestJSON(g.Manifest)
					case "manifest_revision":
						g.Manifest.Profile.ModelRevision = "weights-2"
						g.ManifestDigest = digestJSON(g.Manifest)
					case "manifest_dimension":
						g.Manifest.Profile.Dimension = 4
						g.ManifestDigest = digestJSON(g.Manifest)
					case "input_policy":
						g.Manifest.Profile.InputPolicy = "prefix-policy"
						g.ManifestDigest = digestJSON(g.Manifest)
					}
					return g, nil
				}
			}
			if name == "model" || name == "model_revision" || name == "dimension" {
				kind = ErrQueryProfile
			}
			out, err := h.backend.Retrieve(context.Background(), route, h.request().Query, 3)
			zeroRetrieval(t, out, err, kind)
			if h.embeds.Load() != 0 || h.sdk.searches.Load() != 0 {
				t.Fatal("invalid route/profile entered embedding/search")
			}
		})
	}
}

func TestRetrievalEmbeddingVectorFailures(t *testing.T) {
	for _, name := range []string{"count_zero", "count_two", "dimension", "zero", "underflow", "nan", "inf", "overflow", "error", "partial_error"} {
		t.Run(name, func(t *testing.T) {
			h := newRetrievalHarness(t, false)
			kind := error(ErrVector)
			if name == "error" || name == "partial_error" {
				kind = ErrEmbedding
			}
			h.backend.model.Backend = embedFunc(func(_ context.Context, ts []string) ([][]float64, error) {
				h.embeds.Add(1)
				v := validVectors(1)
				switch name {
				case "count_zero":
					return nil, nil
				case "count_two":
					return validVectors(2), nil
				case "dimension":
					v[0] = []float64{1}
				case "zero":
					v[0] = []float64{0, 0, 0}
				case "underflow":
					v[0] = []float64{math.SmallestNonzeroFloat64, 0, 0}
				case "nan":
					v[0][0] = math.NaN()
				case "inf":
					v[0][0] = math.Inf(1)
				case "overflow":
					v[0][0] = math.MaxFloat64
				case "error":
					return nil, errors.New("PRIVATE_MARKER query")
				case "partial_error":
					return v, errors.New("PRIVATE_MARKER")
				}
				return v, nil
			})
			out, err := h.backend.Retrieve(context.Background(), h.backend.route, h.request().Query, 3)
			zeroRetrieval(t, out, err, kind)
			if h.embeds.Load() != 1 || h.sdk.searches.Load() != 0 {
				t.Fatal("illegal vector reached search")
			}
		})
	}
}
