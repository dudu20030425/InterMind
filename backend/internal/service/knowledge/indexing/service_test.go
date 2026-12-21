package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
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
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

func TestApprovedImportEinoAndSDK(t *testing.T) {
	b := artificialBundle(t)
	before := cloneBundle(b)
	cfg := configFor(b)
	m := sdkFor(t, cfg)
	var inputs []string
	e, err := NewEinoAdapter(einoFunc(func(ctx context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
		if ctx.Value(testContextKey{}) != "carried" {
			t.Error("context value lost")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("deadline lost")
		}
		inputs = append(inputs, texts...)
		return validVectors(len(texts)), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	var converted []recordMetadata
	var sizes []int
	m.insert = func(_ context.Context, name, partition string, cols ...entity.Column) (entity.Column, error) {
		if name != cfg.Collection || partition != "" || len(cols) != 4 {
			t.Fatal("SDK target/column mismatch")
		}
		ids, ok := cols[0].(*entity.ColumnVarChar)
		if !ok {
			t.Fatal("not SDK VarChar")
		}
		content, ok := cols[1].(*entity.ColumnVarChar)
		if !ok {
			t.Fatal("not SDK content")
		}
		metadata, ok := cols[2].(*entity.ColumnJSONBytes)
		if !ok || metadata.FieldData().GetIsDynamic() {
			t.Fatal("not explicit SDK JSON")
		}
		vectors, ok := cols[3].(*entity.ColumnFloatVector)
		if !ok || vectors.Dim() != 3 || len(vectors.FieldData().GetVectors().GetFloatVector().Data) != ids.Len()*3 {
			t.Fatal("wrong SDK vector")
		}
		sizes = append(sizes, ids.Len())
		for i := 0; i < ids.Len(); i++ {
			index := len(converted)
			if ids.Data()[i] != string(b.Chunks[index].ChunkID) || content.Data()[i] != b.Chunks[index].Content {
				t.Fatal("ID/content order changed")
			}
			data, err := metadata.ValueByIdx(i)
			if err != nil {
				t.Fatal(err)
			}
			var md recordMetadata
			if err := json.Unmarshal(data, &md); err != nil {
				t.Fatal(err)
			}
			c := b.Chunks[index]
			want := recordMetadata{1, storeScope(c.Scope), sourceMetadata{b.Source.SourceID, b.Source.Title, b.Source.URI, b.Source.Authority, b.Source.ApprovalStatus},
				documentMetadata{b.Document.DocumentID, b.Document.VersionID, b.Document.Revision, b.Document.ContentHash, b.Document.TechnicalApplicability},
				chunkMetadata{c.ChunkIndex, c.SplitterVersion, c.ContentHash, c.Locator}, cfg.Profile}
			if !reflect.DeepEqual(md, want) || !reflect.DeepEqual(vectors.Data()[i], []float32{1, 0.5, -0.25}) {
				t.Fatal("lossy metadata/vector conversion")
			}
			var keys map[string]json.RawMessage
			if json.Unmarshal(data, &keys) != nil || len(keys) != 6 {
				t.Fatal("reserved fields")
			}
			if index == 0 {
				t.Log("INDEX_RECORD_METADATA=" + string(data))
				t.Logf("INDEX_RECORD_COLUMNS id=%s content=%q vector=%v", ids.Data()[i], content.Data()[i], vectors.Data()[i])
			}
			converted = append(converted, md)
		}
		return ackFor(cols), nil
	}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), testContextKey{}, "carried"), time.Minute)
	defer cancel()
	result, err := newTestService(t, cfg, e, m).Index(ctx, b)
	if err != nil || !result.AllConfirmed() || !reflect.DeepEqual(sizes, []int{2, 2, 1}) || !reflect.DeepEqual(b, before) {
		t.Fatal("import failed or mutated bundle", err)
	}
	for i, c := range b.Chunks {
		if inputs[i] != c.Content {
			t.Fatal("embedding text changed")
		}
	}
	if len(inputs) != 5 || m.writes.Load() != 3 || m.reads.Load() != 2 {
		t.Fatal("wrong execution counts")
	}
	t.Logf("BATCHES=%+v; all embedding completed before 3 acknowledged SDK batches", result.Batches)
}

func TestImportAuthorizationGates(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*document.DocumentBundle)
		kind error
	}{
		{"scope", func(b *document.DocumentBundle) { b.Source.Scope.KnowledgeBaseID = "other" }, ErrDocument},
		{"pending", func(b *document.DocumentBundle) { b.Source.ApprovalStatus = domain.ApprovalPending }, ErrAuthorization},
		{"revoked", func(b *document.DocumentBundle) { b.Source.ApprovalStatus = domain.ApprovalRevoked }, ErrAuthorization},
		{"unknown_authority", func(b *document.DocumentBundle) { b.Source.Authority = domain.AuthorityUnknown }, ErrAuthorization},
		{"forged_source", func(b *document.DocumentBundle) { b.Source.URI = "urn:PRIVATE_MARKER" }, ErrAuthorization},
		{"applicability_same_id", func(b *document.DocumentBundle) { b.Document.TechnicalApplicability.Versions = []string{"Go 99"} }, ErrAuthorization},
		{"invalid_chunk", func(b *document.DocumentBundle) { b.Chunks[0].Content = "PRIVATE_MARKER" }, ErrDocument},
		{"duplicate_chunk", func(b *document.DocumentBundle) { b.Chunks[1] = b.Chunks[0] }, ErrDocument},
		{"unapproved_revision", func(b *document.DocumentBundle) { *b = rebuild(t, *b, "snapshot-2", b.Options) }, ErrAuthorization},
		{"splitter_generation", func(b *document.DocumentBundle) {
			*b = rebuild(t, *b, b.Document.Revision, chunking.Options{TargetBytes: 2, MaxBytes: 128})
		}, ErrAuthorization},
		{"different_scope", func(b *document.DocumentBundle) {
			src := b.Source
			src.Scope.KnowledgeBaseID = "other"
			in := buildInput(*b)
			in.Source = src
			var err error
			*b, err = document.Build(in)
			if err != nil {
				t.Fatal(err)
			}
		}, ErrAuthorization},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := artificialBundle(t)
			cfg := configFor(b)
			m := sdkFor(t, cfg)
			calls := 0
			e := embedFunc(func(context.Context, []string) ([][]float64, error) { calls++; return nil, nil })
			s := newTestService(t, cfg, e, m)
			tt.edit(&b)
			r, err := s.Index(context.Background(), b)
			expectError(t, err, tt.kind)
			if calls != 0 || m.writes.Load() != 0 || m.reads.Load() != 0 || !reflect.DeepEqual(r, Result{}) {
				t.Fatal("failed gate performed IO or returned partial plan")
			}
		})
	}
}

func buildInput(b document.DocumentBundle) document.BuildInput {
	return document.BuildInput{Source: b.Source, Revision: b.Document.Revision, TechnicalApplicability: b.Document.TechnicalApplicability, Text: b.NormalizedText, Format: b.Format, Options: b.Options}
}
func rebuild(t *testing.T, b document.DocumentBundle, revision string, options chunking.Options) document.DocumentBundle {
	t.Helper()
	in := buildInput(b)
	in.Revision = revision
	in.Options = options
	r, err := document.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReadAccessIsNotImportApproval(t *testing.T) {
	b := artificialBundle(t)
	cfg := configFor(b)
	reg, err := access.NewRegistry([]access.Registration{{Scope: cfg.Scope, Enabled: true, Database: cfg.Database, Collection: cfg.Collection}})
	if err != nil {
		t.Fatal(err)
	}
	router, err := access.NewRouter(reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(access.Principal{UserID: 77}, cfg.Scope); err != nil {
		t.Fatal("public read should be legal", err)
	}
	cfg.Source.ApprovalStatus = domain.ApprovalPending
	m := sdkFor(t, configFor(b))
	s, err := NewService(cfg, embedFunc(func(context.Context, []string) ([][]float64, error) {
		t.Fatal("read permission must not permit embedding")
		return nil, nil
	}), BoundClient{cfg.Database, m})
	if s != nil || !errors.Is(err, ErrConfig) || m.reads.Load() != 0 || m.writes.Load() != 0 {
		t.Fatal("public read became write approval")
	}
}

func TestEmbeddingFailuresNeverWrite(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func([][]float64) ([][]float64, error)
		kind   error
	}{
		{"count", func(v [][]float64) ([][]float64, error) { return v[:1], nil }, ErrVector},
		{"dimension", func(v [][]float64) ([][]float64, error) { v[0] = []float64{1}; return v, nil }, ErrVector},
		{"nan", func(v [][]float64) ([][]float64, error) { v[0][0] = math.NaN(); return v, nil }, ErrVector},
		{"inf", func(v [][]float64) ([][]float64, error) { v[0][0] = math.Inf(1); return v, nil }, ErrVector},
		{"float32_overflow", func(v [][]float64) ([][]float64, error) { v[0][0] = math.MaxFloat64; return v, nil }, ErrVector},
		{"zero", func(v [][]float64) ([][]float64, error) { v[0] = []float64{0, 0, 0}; return v, nil }, ErrVector},
		{"underflow_zero", func(v [][]float64) ([][]float64, error) {
			v[0] = []float64{math.SmallestNonzeroFloat64, 0, 0}
			return v, nil
		}, ErrVector},
		{"provider_error", func(v [][]float64) ([][]float64, error) { return nil, errors.New("PRIVATE_MARKER token") }, ErrEmbedding},
		{"partial_with_error", func(v [][]float64) ([][]float64, error) { return v, errors.New("PRIVATE_MARKER") }, ErrEmbedding},
		{"known_timeout", func(v [][]float64) ([][]float64, error) {
			return nil, fmt.Errorf("PRIVATE_MARKER: %w", context.DeadlineExceeded)
		}, context.DeadlineExceeded},
	} {
		for _, badBatch := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/batch_%d", tt.name, badBatch), func(t *testing.T) {
				b := artificialBundle(t)
				cfg := configFor(b)
				m := sdkFor(t, cfg)
				calls := 0
				e := embedFunc(func(_ context.Context, texts []string) ([][]float64, error) {
					calls++
					if m.writes.Load() != 0 {
						t.Error("early write")
					}
					v := validVectors(len(texts))
					if calls == badBatch {
						return tt.change(v)
					}
					return v, nil
				})
				r, err := newTestService(t, cfg, e, m).Index(context.Background(), b)
				expectError(t, err, tt.kind)
				if m.writes.Load() != 0 || calls != badBatch || !reflect.DeepEqual(r, Result{}) {
					t.Fatal("partial embedding escaped preparation")
				}
			})
		}
	}
}

func TestPrivateOwnerPrecisionAndInputUnchanged(t *testing.T) {
	b := artificialBundle(t)
	in := buildInput(b)
	in.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "private", OwnerID: math.MaxUint64, ProjectID: "Project-A"}
	in.Source.Authority = domain.AuthorityProjectInternal
	var err error
	b, err = document.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	cfg := configFor(b)
	m := sdkFor(t, cfg)
	m.insert = func(_ context.Context, _ string, _ string, cols ...entity.Column) (entity.Column, error) {
		data, err := cols[2].(*entity.ColumnJSONBytes).ValueByIdx(0)
		if err != nil {
			t.Fatal(err)
		}
		var md recordMetadata
		if json.Unmarshal(data, &md) != nil || md.Scope.OwnerID != "18446744073709551615" {
			t.Fatal("owner precision lost")
		}
		if strings.Count(string(data), "18446744073709551615") != 1 {
			t.Fatal("scope duplicated or imprecise")
		}
		return ackFor(cols), nil
	}
	result, err := newTestService(t, cfg, embedFunc(func(_ context.Context, ts []string) ([][]float64, error) { return validVectors(len(ts)), nil }), m).Index(context.Background(), b)
	if err != nil || !result.AllConfirmed() {
		t.Fatal(err)
	}
}
