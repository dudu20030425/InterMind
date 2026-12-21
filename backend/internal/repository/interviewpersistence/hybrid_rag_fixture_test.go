package interviewpersistence_test

import (
	"ai-eino-interview-agent/chatApp/agent_service/fact"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

// All storage rows enter through real ManagedService.Import -> Upsert. Only
// external Embedding/Milvus/model boundaries are mocked, never the Selector.
type hybridSDK struct {
	mu       sync.Mutex
	configs  map[string]indexing.ImportConfig
	rows     map[string]map[domain.ChunkID]indexing.StoredRecord
	searches atomic.Int32
	mode     map[int]string
	hook     func(context.Context) error
}

func (s *hybridSDK) DescribeCollection(_ context.Context, col string) (*entity.Collection, error) {
	s.mu.Lock()
	cfg, ok := s.configs[col]
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("unknown collection")
	}
	sh, err := indexing.ExpectedSchema(cfg)
	return &entity.Collection{Name: col, Schema: sh}, err
}
func (s *hybridSDK) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	i, e := entity.NewIndexHNSW(entity.COSINE, 16, 128)
	return []entity.Index{i}, e
}
func (s *hybridSDK) Insert(context.Context, string, string, ...entity.Column) (entity.Column, error) {
	return nil, errors.New("legacy insert forbidden")
}
func (s *hybridSDK) Upsert(_ context.Context, col, partition string, cols ...entity.Column) (entity.Column, error) {
	if partition != "" {
		return nil, errors.New("partition")
	}
	ids := cols[0].(*entity.ColumnVarChar).Data()
	texts := cols[1].(*entity.ColumnVarChar).Data()
	meta := cols[2].(*entity.ColumnJSONBytes)
	vectors := cols[3].(*entity.ColumnFloatVector).Data()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, id := range ids {
		b, err := meta.ValueByIdx(i)
		if err != nil {
			return nil, err
		}
		s.rows[col][domain.ChunkID(id)] = indexing.StoredRecord{ChunkID: domain.ChunkID(id), Content: texts[i], Metadata: slices.Clone(b), Vector: slices.Clone(vectors[i])}
	}
	return entity.NewColumnVarChar("id", slices.Clone(ids)), nil
}
func (s *hybridSDK) Snapshot(_ context.Context, v indexing.VerificationTarget) (indexing.StorageSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := indexing.StorageSnapshot{Database: v.Database, Collection: v.Collection, Complete: true}
	for _, r := range s.rows[v.Collection] {
		out.Records = append(out.Records, r)
	}
	slices.SortFunc(out.Records, func(a, b indexing.StoredRecord) int { return strings.Compare(string(a.ChunkID), string(b.ChunkID)) })
	return out, nil
}
func (s *hybridSDK) Search(ctx context.Context, col string, _ []string, _ string, _ []string, vs []entity.Vector, _ string, _ entity.MetricType, k int, _ entity.SearchParam, _ ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	s.searches.Add(1)
	v := []float32(vs[0].(entity.FloatVector))
	topic := 0
	for i := range v {
		if v[i] > v[topic] {
			topic = i
		}
	}
	if s.hook != nil {
		if e := s.hook(ctx); e != nil {
			return nil, e
		}
	}
	switch s.mode[topic] {
	case "error":
		return nil, errors.New("synthetic SDK failure")
	}
	type scored struct {
		r     indexing.StoredRecord
		score float32
	}
	items := []scored{}
	s.mu.Lock()
	for _, r := range s.rows[col] {
		var dot, a, b float64
		for i, x := range v {
			dot += float64(x * r.Vector[i])
			a += float64(x * x)
			b += float64(r.Vector[i] * r.Vector[i])
		}
		score := float32(dot / math.Sqrt(a*b))
		if s.mode[topic] == "low" {
			score = .1
		}
		items = append(items, scored{r, score})
	}
	s.mu.Unlock()
	if s.mode[topic] == "empty" {
		items = nil
	}
	slices.SortFunc(items, func(a, b scored) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return strings.Compare(string(a.r.ChunkID), string(b.r.ChunkID))
	})
	if len(items) > k {
		items = items[:k]
	}
	ids := []string{}
	texts := []string{}
	meta := [][]byte{}
	scores := []float32{}
	for _, x := range items {
		ids = append(ids, string(x.r.ChunkID))
		texts = append(texts, x.r.Content)
		meta = append(meta, x.r.Metadata)
		scores = append(scores, x.score)
	}
	return []client.SearchResult{{ResultCount: len(items), IDs: entity.NewColumnVarChar("id", ids), Fields: client.ResultSet{entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", texts), entity.NewColumnJSONBytes("metadata", meta)}, Scores: scores}}, nil
}

type hybridEmbedding struct{ queries atomic.Int32 }

func (m *hybridEmbedding) EmbedStrings(_ context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
	out := [][]float64{}
	for _, s := range texts {
		if strings.Contains(s, "技术定义、公式") {
			m.queries.Add(1)
		}
		v := []float64{1, 0, 0}
		if strings.Contains(s, "Redis") {
			v = []float64{0, 1, 0}
		}
		if strings.Contains(s, "HTTP") {
			v = []float64{0, 0, 1}
		}
		if strings.Contains(s, "Redis conflicting fixture") {
			v = []float64{0, .8, .6}
		}
		out = append(out, v)
	}
	return out, nil
}

type hybridApprovals struct {
	mu      sync.Mutex
	records map[domain.VersionID]indexing.DocumentApproval
	revoked bool
}

func (a *hybridApprovals) Check(_ context.Context, d indexing.DocumentApproval) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked || !reflect.DeepEqual(a.records[d.Document.VersionID], d) {
		return errors.New("approval unavailable")
	}
	return nil
}

type hybridRAGHarness struct {
	repo      *indexing.MemoryImportRepository
	sdk       *hybridSDK
	embedding *hybridEmbedding
	approval  *hybridApprovals
	service   *indexing.ManagedService
	adapter   *indexing.EinoAdapter
	manifest  indexing.GenerationManifest
	bundles   []document.DocumentBundle
}

func newHybridRAG(t *testing.T, large bool) *hybridRAGHarness {
	t.Helper()
	h := &hybridRAGHarness{repo: indexing.NewMemoryImportRepository(), sdk: &hybridSDK{configs: map[string]indexing.ImportConfig{}, rows: map[string]map[domain.ChunkID]indexing.StoredRecord{}, mode: map[int]string{}}, embedding: &hybridEmbedding{}, approval: &hybridApprovals{records: map[domain.VersionID]indexing.DocumentApproval{}}}
	scope := domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "stage55-synthetic"}
	texts := []string{"# Go\nGo 的 goroutine 是并发执行单元；标准 Attention 的分母为 sqrt(d_k)。", "# Redis\nRedis 的过期时间控制键的失效；并非所有键永久存在。", "# HTTP\nHTTP 缓存的新鲜度可通过 Cache-Control max-age 控制。", "# Redis conflicting fixture\nRedis 的本人工冲突样例声称全部键永不失效。"}
	if large {
		for i := range texts {
			texts[i] += strings.Repeat("人工上下文保持完整。", 100)
		}
	}
	for i, text := range texts {
		src := domain.SourceRecord{Scope: scope, SourceID: fmt.Sprintf("synthetic-%d", i), Title: fmt.Sprintf("人工批准离线文档%d", i), URI: fmt.Sprintf("urn:stage55:synthetic:%d", i), Authority: domain.AuthorityCuratedSecondary, ApprovalStatus: domain.ApprovalApproved}
		b, err := document.Build(document.BuildInput{Source: src, Revision: "fixture-v1", TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"fixture-v1"}}, Text: text, Format: chunking.Markdown, Options: chunking.Options{TargetBytes: 4096, MaxBytes: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		h.bundles = append(h.bundles, b)
	}
	var err error
	h.adapter, err = indexing.NewEinoAdapter(h.embedding)
	if err != nil {
		t.Fatal(err)
	}
	h.service, err = indexing.NewManagedService(h.repo, h.adapter, indexing.BoundUpsertClient{Database: "offline", Client: h.sdk}, h.sdk, h.approval)
	if err != nil {
		t.Fatal(err)
	}
	h.publish(t, "stage55-generation-1")
	return h
}
func (h *hybridRAGHarness) publish(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	m := indexing.GenerationManifest{Scope: h.bundles[0].Source.Scope, GenerationID: id, Database: "offline", Collection: strings.ReplaceAll(id, "-", "_"), Profile: indexing.EmbeddingProfile{Model: "artificial-embedding", ModelRevision: "fixture-v1", Dimension: 3, Metric: domain.MetricCOSINE, InputPolicy: indexing.ExactChunkContentV1}, BatchSize: 2}
	for _, b := range h.bundles {
		a := indexing.DocumentApproval{Source: b.Source, Document: b.Document, SplitterVersion: b.SplitterVersion, ChunkIDs: []domain.ChunkID{}}
		for _, c := range b.Chunks {
			a.ChunkIDs = append(a.ChunkIDs, c.ChunkID)
		}
		slices.Sort(a.ChunkIDs)
		h.approval.records[a.Document.VersionID] = a
		m.Documents = append(m.Documents, a)
		m.RequiredDocuments = append(m.RequiredDocuments, b.Document.DocumentID)
	}
	g, err := h.service.RegisterGeneration(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	m = g.Manifest
	a := m.Documents[0]
	h.sdk.mu.Lock()
	h.sdk.configs[m.Collection] = indexing.ImportConfig{Scope: m.Scope, Database: m.Database, Collection: m.Collection, Profile: m.Profile, Source: a.Source, ApprovedDocument: a.Document, SplitterVersion: a.SplitterVersion, BatchSize: m.BatchSize}
	h.sdk.rows[m.Collection] = map[domain.ChunkID]indexing.StoredRecord{}
	h.sdk.mu.Unlock()
	h.approval.mu.Lock()
	for _, d := range m.Documents {
		h.approval.records[d.Document.VersionID] = d
	}
	h.approval.mu.Unlock()
	for _, b := range h.bundles {
		o, e := h.service.Import(ctx, id, b)
		if e != nil || o.State.Status != indexing.Verified {
			t.Fatalf("real import: %v %s", e, o.State.Status)
		}
	}
	g, err = h.service.VerifyGeneration(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	active, err := h.service.ActiveGeneration(ctx, m.Scope)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.service.Publish(ctx, indexing.PublishRequest{GenerationID: id, ExpectedVersion: g.Version, ExpectedActive: active, Proof: g.Proof})
	if err != nil {
		t.Fatal(err)
	}
	h.manifest = m
	t.Logf("REAL_IMPORT_PUBLISH generation=%s active=%+v documents=%d", id, receipt.Active, len(m.Documents))
}
func (h *hybridRAGHarness) config(owner uint64, m *hybridModel, k int) fact.RAGExecutorConfig {
	sources := []domain.SourceRecord{}
	for _, b := range h.bundles {
		sources = append(sources, b.Source)
	}
	score := .5
	return fact.RAGExecutorConfig{Principal: access.Principal{UserID: owner}, TopK: k, Repository: h.repo, Search: indexing.BoundSearchClient{Database: "offline", Client: h.sdk}, Approval: h.approval, Model: m, Selector: indexing.EvidenceSelectorConfig{Retrieval: indexing.RetrievalConfig{Registration: access.Registration{Scope: h.manifest.Scope, Enabled: true, Database: "offline", Collection: "static_unused"}}, Model: indexing.QueryEmbeddingBinding{Profile: h.manifest.Profile, QueryPolicy: indexing.RawQueryV1, Backend: h.adapter}, Sources: sources, Policy: indexing.EvidencePolicy{Version: "stage55-explicit-offline-v1", Profile: h.manifest.Profile, QueryPolicy: indexing.RawQueryV1, MinScore: &score}}}
}
