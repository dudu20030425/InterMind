package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type embedFunc func(context.Context, []string) ([][]float64, error)

func (f embedFunc) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	return f(ctx, texts)
}

type einoFunc func(context.Context, []string, ...embedding.Option) ([][]float64, error)

func (f einoFunc) EmbedStrings(ctx context.Context, texts []string, opts ...embedding.Option) ([][]float64, error) {
	return f(ctx, texts, opts...)
}

type mockSDK struct {
	describe      func(context.Context, string) (*entity.Collection, error)
	index         func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error)
	insert        func(context.Context, string, string, ...entity.Column) (entity.Column, error)
	reads, writes atomic.Int32
}

func (m *mockSDK) DescribeCollection(ctx context.Context, name string) (*entity.Collection, error) {
	m.reads.Add(1)
	return m.describe(ctx, name)
}
func (m *mockSDK) DescribeIndex(ctx context.Context, name, field string, opts ...client.IndexOption) ([]entity.Index, error) {
	m.reads.Add(1)
	return m.index(ctx, name, field, opts...)
}
func (m *mockSDK) Insert(ctx context.Context, name, partition string, columns ...entity.Column) (entity.Column, error) {
	m.writes.Add(1)
	return m.insert(ctx, name, partition, columns...)
}

func artificialBundle(t *testing.T) document.DocumentBundle {
	t.Helper()
	b, err := document.Build(document.BuildInput{
		Source: domain.SourceRecord{
			Scope:    domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "tech"},
			SourceID: "synthetic-spec", Title: "人工离线样例", URI: "urn:synthetic:spec",
			Authority: domain.AuthorityOfficial, ApprovalStatus: domain.ApprovalApproved,
		},
		Revision: "snapshot-1", TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"Go 1.24"}},
		Text:   "  第一段  \n\n  第二段  \n\n  第三段  \n\n  第四段  \n\n  第五段  \n",
		Format: chunking.PlainText, Options: chunking.Options{TargetBytes: 1, MaxBytes: 128},
	})
	if err != nil || len(b.Chunks) != 5 {
		t.Fatal("invalid test fixture", err)
	}
	return b
}

func configFor(b document.DocumentBundle) ImportConfig {
	return ImportConfig{
		Scope: b.Source.Scope, Source: b.Source, ApprovedDocument: b.Document, SplitterVersion: b.SplitterVersion,
		Database: "offline_knowledge", Collection: "offline_vectors_v1", BatchSize: 2,
		Profile: EmbeddingProfile{Model: "synthetic-embedding", ModelRevision: "weights-1", Dimension: 3, Metric: domain.MetricCOSINE, InputPolicy: ExactChunkContentV1},
	}
}

func validVectors(n int) [][]float64 {
	vs := make([][]float64, n)
	for i := range vs {
		vs[i] = []float64{1, 0.5, -0.25}
	}
	return vs
}

func ackFor(columns []entity.Column) entity.Column {
	ids := columns[0].(*entity.ColumnVarChar).Data()
	return entity.NewColumnVarChar("id", append([]string(nil), ids...))
}

func sdkFor(t *testing.T, cfg ImportConfig) *mockSDK {
	t.Helper()
	return &mockSDK{
		describe: func(_ context.Context, name string) (*entity.Collection, error) {
			if name != cfg.Collection {
				t.Error("wrong collection")
			}
			s, err := ExpectedSchema(cfg)
			if err != nil {
				return nil, err
			}
			// Round-trip through actual SDK protobuf schema, as a server response.
			return &entity.Collection{Name: name, Schema: entity.NewSchema().ReadProto(s.ProtoMessage())}, nil
		},
		index: func(_ context.Context, name, field string, _ ...client.IndexOption) ([]entity.Index, error) {
			if name != cfg.Collection || field != "vector" {
				t.Error("wrong index target")
			}
			idx, err := entity.NewIndexHNSW(entity.COSINE, 16, 128)
			return []entity.Index{idx}, err
		},
		insert: func(_ context.Context, name, partition string, cols ...entity.Column) (entity.Column, error) {
			if name != cfg.Collection || partition != "" {
				t.Error("wrong write target/partition")
			}
			return ackFor(cols), nil
		},
	}
}

func newTestService(t *testing.T, cfg ImportConfig, e EmbeddingBackend, m *mockSDK) *Service {
	t.Helper()
	s, err := NewService(cfg, e, BoundClient{Database: cfg.Database, Client: m})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func expectError(t *testing.T, err, kind error) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("want %v, got %v", kind, err)
	}
	if strings.Contains(err.Error(), "PRIVATE_MARKER") {
		t.Fatal("error leaked provider data")
	}
}

func cloneBundle(b document.DocumentBundle) document.DocumentBundle {
	b.Chunks = append([]domain.Chunk(nil), b.Chunks...)
	if b.Document.TechnicalApplicability.Versions != nil {
		b.Document.TechnicalApplicability.Versions = append([]string{}, b.Document.TechnicalApplicability.Versions...)
	}
	return b
}
