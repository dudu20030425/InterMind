package indexing

import (
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestConfigurationAndNilDependencies(t *testing.T) {
	b := artificialBundle(t)
	for _, tt := range []struct {
		name string
		edit func(*ImportConfig)
	}{
		{"model", func(c *ImportConfig) { c.Profile.Model = "" }},
		{"revision", func(c *ImportConfig) { c.Profile.ModelRevision = "latest" }},
		{"branch", func(c *ImportConfig) { c.Profile.ModelRevision = "refs/heads/main" }},
		{"dimension_zero", func(c *ImportConfig) { c.Profile.Dimension = 0 }},
		{"dimension_limit", func(c *ImportConfig) { c.Profile.Dimension = MaxDimension + 1 }},
		{"metric", func(c *ImportConfig) { c.Profile.Metric = "L2" }},
		{"input_policy", func(c *ImportConfig) { c.Profile.InputPolicy = "guess" }},
		{"batch_limit", func(c *ImportConfig) { c.BatchSize = MaxBatchSize + 1 }},
		{"batch_negative", func(c *ImportConfig) { c.BatchSize = -1 }},
		{"unregistered_target", func(c *ImportConfig) { c.Collection = "" }},
		{"expr_collection", func(c *ImportConfig) { c.Collection = "collection;other" }},
		{"database", func(c *ImportConfig) { c.Database = "" }},
		{"pending", func(c *ImportConfig) { c.Source.ApprovalStatus = "pending" }},
		{"version", func(c *ImportConfig) { c.ApprovedDocument.VersionID = "" }},
		{"scope", func(c *ImportConfig) { c.Scope.KnowledgeBaseID = "other" }},
		{"splitter", func(c *ImportConfig) { c.SplitterVersion = "" }},
		{"versions_capacity", func(c *ImportConfig) {
			c.ApprovedDocument.TechnicalApplicability.Versions = make([]string, document.MaxApplicableVersions+1)
		}},
		{"metadata_capacity", func(c *ImportConfig) { c.Source.Title = strings.Repeat("x", document.MaxMetadataBytes+1) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := configFor(b)
			tt.edit(&c)
			m := sdkFor(t, configFor(b))
			s, err := NewService(c, embedFunc(func(context.Context, []string) ([][]float64, error) {
				t.Fatal("embedding in constructor")
				return nil, nil
			}), BoundClient{c.Database, m})
			if s != nil {
				t.Fatal("bad config accepted")
			}
			expectError(t, err, ErrConfig)
			if m.reads.Load() != 0 || m.writes.Load() != 0 {
				t.Fatal("constructor IO")
			}
		})
	}
	c := configFor(b)
	m := sdkFor(t, c)
	e := embedFunc(func(_ context.Context, ts []string) ([][]float64, error) { return validVectors(len(ts)), nil })
	var typedSDK *mockSDK
	for _, bc := range []BoundClient{{c.Database, nil}, {c.Database, typedSDK}, {"wrong_db", m}} {
		s, err := NewService(c, e, bc)
		if s != nil {
			t.Fatal("bad binding")
		}
		expectError(t, err, ErrConfig)
	}
	for _, e := range []EmbeddingBackend{nil, embedFunc(nil), (*EinoAdapter)(nil)} {
		s, err := NewService(c, e, BoundClient{c.Database, m})
		if s != nil {
			t.Fatal("nil backend")
		}
		expectError(t, err, ErrConfig)
	}
	for _, e := range []embedding.Embedder{nil, einoFunc(nil)} {
		a, err := NewEinoAdapter(e)
		if a != nil {
			t.Fatal("nil Eino accepted")
		}
		expectError(t, err, ErrConfig)
	}
	var nilService *Service
	_, err := nilService.Index(context.Background(), b)
	expectError(t, err, ErrConfig)
	c.BatchSize = 0
	s, err := NewService(c, e, BoundClient{c.Database, m})
	if err != nil || s.config.BatchSize != 32 {
		t.Fatal("default batch")
	}
}

func TestSchemaGatesBeforeEmbedding(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*entity.Collection)
	}{
		{"collection", func(c *entity.Collection) { c.Name = "other" }},
		{"nil_schema", func(c *entity.Collection) { c.Schema = nil }},
		{"auto_id", func(c *entity.Collection) { c.Schema.AutoID = true }},
		{"pk_auto_id", func(c *entity.Collection) { c.Schema.Fields[0].AutoID = true }},
		{"pk_type", func(c *entity.Collection) { c.Schema.Fields[0].DataType = entity.FieldTypeInt64 }},
		{"not_primary", func(c *entity.Collection) { c.Schema.Fields[0].PrimaryKey = false }},
		{"id_length", func(c *entity.Collection) { c.Schema.Fields[0].TypeParams[entity.TypeParamMaxLength] = "255" }},
		{"content_length", func(c *entity.Collection) { c.Schema.Fields[1].TypeParams[entity.TypeParamMaxLength] = "1024" }},
		{"vector_type", func(c *entity.Collection) { c.Schema.Fields[3].DataType = entity.FieldTypeBinaryVector }},
		{"dimension", func(c *entity.Collection) { c.Schema.Fields[3].TypeParams[entity.TypeParamDim] = "2" }},
		{"dynamic", func(c *entity.Collection) { c.Schema.EnableDynamicField = true }},
		{"partition_key", func(c *entity.Collection) { c.Schema.Fields[0].IsPartitionKey = true }},
		{"duplicate_field", func(c *entity.Collection) { c.Schema.Fields[1] = c.Schema.Fields[0] }},
		{"missing_field", func(c *entity.Collection) { c.Schema.Fields = c.Schema.Fields[:3] }},
		{"model_manifest", func(c *entity.Collection) {
			c.Schema.Description = strings.Replace(c.Schema.Description, "weights-1", "weights-2", 1)
		}},
		{"database_manifest", func(c *entity.Collection) {
			c.Schema.Description = strings.Replace(c.Schema.Description, "offline_knowledge", "other_db", 1)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := artificialBundle(t)
			c := configFor(b)
			m := sdkFor(t, c)
			orig := m.describe
			m.describe = func(ctx context.Context, n string) (*entity.Collection, error) {
				r, err := orig(ctx, n)
				if err != nil {
					return nil, err
				}
				tt.edit(r)
				return r, nil
			}
			calls := 0
			e := embedFunc(func(context.Context, []string) ([][]float64, error) { calls++; return nil, nil })
			_, err := newTestService(t, c, e, m).Index(context.Background(), b)
			expectError(t, err, ErrSchema)
			if calls != 0 || m.writes.Load() != 0 {
				t.Fatal("schema failure called provider")
			}
		})
	}
	for _, name := range []string{"metric", "index_type", "missing_index", "describe_error", "index_error", "nil_collection"} {
		t.Run(name, func(t *testing.T) {
			b := artificialBundle(t)
			c := configFor(b)
			m := sdkFor(t, c)
			switch name {
			case "metric":
				m.index = func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
					return []entity.Index{entity.NewGenericIndex("idx", entity.HNSW, map[string]string{"metric_type": "L2"})}, nil
				}
			case "index_type":
				m.index = func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
					return []entity.Index{entity.NewGenericIndex("idx", entity.Flat, map[string]string{"metric_type": "COSINE"})}, nil
				}
			case "missing_index":
				m.index = func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) { return nil, nil }
			case "describe_error":
				m.describe = func(context.Context, string) (*entity.Collection, error) {
					return nil, errors.New("PRIVATE_MARKER DSN")
				}
			case "index_error":
				m.index = func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
					return nil, errors.New("PRIVATE_MARKER")
				}
			case "nil_collection":
				m.describe = func(context.Context, string) (*entity.Collection, error) { return nil, nil }
			}
			_, err := newTestService(t, c, embedFunc(func(context.Context, []string) ([][]float64, error) {
				t.Error("embedding after bad schema")
				return nil, nil
			}), m).Index(context.Background(), b)
			expectError(t, err, ErrSchema)
			if m.writes.Load() != 0 {
				t.Fatal("bad schema write")
			}
		})
	}
}

func TestWriteAcknowledgementsAndPartialEffects(t *testing.T) {
	for _, name := range []string{"sdk_error", "error_with_ack", "nil_ack", "short_ack", "wrong_id", "wrong_type", "wrong_name", "typed_nil_ack"} {
		t.Run(name, func(t *testing.T) {
			b := artificialBundle(t)
			cfg := configFor(b)
			m := sdkFor(t, cfg)
			eCalls := 0
			e := embedFunc(func(_ context.Context, ts []string) ([][]float64, error) {
				eCalls++
				if m.writes.Load() != 0 {
					t.Fatal("early write")
				}
				return validVectors(len(ts)), nil
			})
			m.insert = func(_ context.Context, _ string, _ string, cols ...entity.Column) (entity.Column, error) {
				if eCalls != 3 {
					t.Fatal("incomplete embedding")
				}
				if m.writes.Load() == 1 {
					return ackFor(cols), nil
				}
				ack := ackFor(cols)
				switch name {
				case "sdk_error":
					return nil, errors.New("PRIVATE_MARKER endpoint")
				case "error_with_ack":
					return ack, errors.New("PRIVATE_MARKER")
				case "nil_ack":
					return nil, nil
				case "short_ack":
					return ack.Slice(0, 1), nil
				case "wrong_id":
					return entity.NewColumnVarChar("id", []string{"wrong", "wrong"}), nil
				case "wrong_type":
					return entity.NewColumnInt64("id", []int64{1, 2}), nil
				case "wrong_name":
					return entity.NewColumnVarChar("other", []string{"a", "b"}), nil
				default:
					var p *entity.ColumnVarChar
					return p, nil
				}
			}
			r, err := newTestService(t, cfg, e, m).Index(context.Background(), b)
			expectError(t, err, ErrWrite)
			if r.AllConfirmed() || r.TotalRecords != 5 || len(r.Batches) != 3 || m.writes.Load() != 2 || r.Batches[0].Status != Confirmed || r.Batches[1].Status != Uncertain || r.Batches[2].Status != NotAttempted {
				t.Fatal("lost partial/uncertain status", r)
			}
			t.Logf("%s status=%+v", name, r.Batches)
		})
	}
}

func TestEinoAdapterIsolationAndFailures(t *testing.T) {
	provider := validVectors(1)
	a, err := NewEinoAdapter(einoFunc(func(_ context.Context, ts []string, _ ...embedding.Option) ([][]float64, error) {
		ts[0] = "changed slice"
		return provider, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{"  exact text  \n"}
	out, err := a.Embed(context.Background(), texts)
	if err != nil || texts[0] != "  exact text  \n" {
		t.Fatal("text ownership")
	}
	provider[0][0] = 99
	if out[0][0] != 1 {
		t.Fatal("vector handoff shares provider storage")
	}
	for _, name := range []string{"count", "dimension_capacity", "partial_error", "canceled", "nil_adapter", "empty", "large_batch", "large_text", "nil_context"} {
		t.Run(name, func(t *testing.T) {
			var adapter *EinoAdapter
			ctx := context.Background()
			ts := []string{"text"}
			kind := error(ErrVector)
			adapter, err = NewEinoAdapter(einoFunc(func(context.Context, []string, ...embedding.Option) ([][]float64, error) {
				switch name {
				case "count":
					return nil, nil
				case "dimension_capacity":
					return [][]float64{make([]float64, MaxDimension+1)}, nil
				case "partial_error":
					return validVectors(1), errors.New("PRIVATE_MARKER")
				case "canceled":
					return nil, context.Canceled
				}
				return validVectors(1), nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "partial_error":
				kind = ErrEmbedding
			case "canceled":
				kind = context.Canceled
			case "nil_adapter":
				adapter = nil
				kind = ErrConfig
			case "empty":
				ts = nil
				kind = ErrConfig
			case "large_batch":
				ts = make([]string, MaxBatchSize+1)
				kind = ErrConfig
			case "large_text":
				ts = []string{strings.Repeat("x", 4097)}
				kind = ErrDocument
			case "nil_context":
				ctx = nil
				kind = ErrConfig
			}
			r, err := adapter.Embed(ctx, ts)
			expectError(t, err, kind)
			if r != nil {
				t.Fatal("partial Eino output")
			}
		})
	}
}

func TestSDKColumnsOwnMutableData(t *testing.T) {
	b := artificialBundle(t)
	cfg := configFor(b)
	rs, err := prepareRecords(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rs {
		rs[i].Vector = []float32{1, 2, 3}
	}
	cols := sdkColumns(rs[:2], 3)
	cols[0].(*entity.ColumnVarChar).Data()[0] = "changed"
	cols[2].(*entity.ColumnJSONBytes).FieldData().GetScalars().GetJsonData().Data[0][0] = '!'
	cols[3].(*entity.ColumnFloatVector).Data()[0][0] = 99
	if rs[0].ChunkID != b.Chunks[0].ChunkID || rs[0].Metadata[0] != '{' || !reflect.DeepEqual(rs[0].Vector, []float32{1, 2, 3}) {
		t.Fatal("SDK columns share private plan data")
	}
}
