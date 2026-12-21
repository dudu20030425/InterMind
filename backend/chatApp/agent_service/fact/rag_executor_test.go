package fact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	verifier "ai-eino-interview-agent/chatApp/agent/fact_verifier"
	fv "ai-eino-interview-agent/chatApp/contract/factverification"
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"github.com/cloudwego/eino/components/embedding"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

// All storage rows enter through real ManagedService.Import -> Upsert. Only
// external Embedding/Milvus/model boundaries are mocked, never the Selector.
type ragSDK struct {
	mu       sync.Mutex
	configs  map[string]indexing.ImportConfig
	rows     map[string]map[domain.ChunkID]indexing.StoredRecord
	searches atomic.Int32
	mode     map[int]string
	hook     func(context.Context) error
}

func (s *ragSDK) DescribeCollection(_ context.Context, col string) (*entity.Collection, error) {
	s.mu.Lock()
	cfg, ok := s.configs[col]
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("unknown collection")
	}
	sh, err := indexing.ExpectedSchema(cfg)
	return &entity.Collection{Name: col, Schema: sh}, err
}
func (s *ragSDK) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	i, e := entity.NewIndexHNSW(entity.COSINE, 16, 128)
	return []entity.Index{i}, e
}
func (s *ragSDK) Insert(context.Context, string, string, ...entity.Column) (entity.Column, error) {
	return nil, errors.New("legacy insert forbidden")
}
func (s *ragSDK) Upsert(_ context.Context, col, partition string, cols ...entity.Column) (entity.Column, error) {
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
func (s *ragSDK) Snapshot(_ context.Context, v indexing.VerificationTarget) (indexing.StorageSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := indexing.StorageSnapshot{Database: v.Database, Collection: v.Collection, Complete: true}
	for _, r := range s.rows[v.Collection] {
		out.Records = append(out.Records, r)
	}
	slices.SortFunc(out.Records, func(a, b indexing.StoredRecord) int { return strings.Compare(string(a.ChunkID), string(b.ChunkID)) })
	return out, nil
}
func (s *ragSDK) Search(ctx context.Context, col string, _ []string, _ string, _ []string, vs []entity.Vector, _ string, _ entity.MetricType, k int, _ entity.SearchParam, _ ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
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

type ragEmbedding struct{ queries atomic.Int32 }

func (m *ragEmbedding) EmbedStrings(_ context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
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

type ragApprovals struct {
	mu      sync.Mutex
	records map[domain.VersionID]indexing.DocumentApproval
	revoked bool
}

func (a *ragApprovals) Check(_ context.Context, d indexing.DocumentApproval) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked || !reflect.DeepEqual(a.records[d.Document.VersionID], d) {
		return errors.New("approval unavailable")
	}
	return nil
}

type ragModel struct {
	calls, streams, tools atomic.Int32
	mu                    sync.Mutex
	inputs                []ragModelInput
	relation              string
	fault                 string
	hook                  func(context.Context) error
}

func (m *ragModel) Generate(ctx context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	var in ragModelInput
	if len(msgs) != 2 || msgs[0].Content != verifier.EvidenceVerificationInstruction {
		return nil, errors.New("model protocol")
	}
	if e := json.Unmarshal([]byte(msgs[1].Content), &in); e != nil {
		return nil, e
	}
	m.mu.Lock()
	m.inputs = append(m.inputs, in)
	m.mu.Unlock()
	if m.hook != nil {
		if e := m.hook(ctx); e != nil {
			return nil, e
		}
	}
	if m.fault == "model" {
		return nil, errors.New("synthetic model error")
	}
	d := verifier.EvidenceBatchDraft{Results: []verifier.EvidenceClaimDraft{}}
	for _, c := range in.Claims {
		rel := m.relation
		if rel == "" {
			rel = "supports"
		}
		r := verifier.EvidenceClaimDraft{ClaimID: c.ClaimID, Relation: rel, Reason: "离线人工模型输出，仅验证执行协议", Citations: []verifier.EvidenceCitationDraft{}}
		if rel != "insufficient" {
			n := 1
			if rel == "conflict" {
				n = 2
			}
			for _, e := range c.Evidence[:min(n, len(c.Evidence))] {
				q := e.Chunk.Content
				if len(q) > 1800 {
					q = q[:1800]
				}
				r.Citations = append(r.Citations, verifier.EvidenceCitationDraft{CitationID: e.CitationID, Quote: q})
			}
		}
		switch m.fault {
		case "citation":
			r.Citations[0].CitationID = "forged"
		case "quote":
			r.Citations[0].Quote = "不存在的引用"
		case "claim":
			r.ClaimID = "unknown"
		case "cross":
			r.Citations[0].CitationID = in.Claims[(len(d.Results)+1)%len(in.Claims)].Evidence[0].CitationID
		}
		d.Results = append(d.Results, r)
	}
	b, _ := json.Marshal(d)
	return schema.AssistantMessage(string(b), nil), nil
}
func (m *ragModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.streams.Add(1)
	return nil, errors.New("stream forbidden")
}
func (m *ragModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.tools.Add(1)
	return nil, errors.New("tools forbidden")
}

type ragHarness struct {
	repo      *indexing.MemoryImportRepository
	sdk       *ragSDK
	embedding *ragEmbedding
	approval  *ragApprovals
	service   *indexing.ManagedService
	adapter   *indexing.EinoAdapter
	manifest  indexing.GenerationManifest
	bundles   []document.DocumentBundle
}

func newRAGHarness(t *testing.T, large bool) *ragHarness {
	t.Helper()
	h := &ragHarness{repo: indexing.NewMemoryImportRepository(), sdk: &ragSDK{configs: map[string]indexing.ImportConfig{}, rows: map[string]map[domain.ChunkID]indexing.StoredRecord{}, mode: map[int]string{}}, embedding: &ragEmbedding{}, approval: &ragApprovals{records: map[domain.VersionID]indexing.DocumentApproval{}}}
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
func (h *ragHarness) publish(t *testing.T, id string) {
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
func (h *ragHarness) config(l *VerificationBudgetLedger, m *ragModel, k int) RAGExecutorConfig {
	sources := []domain.SourceRecord{}
	for _, b := range h.bundles {
		sources = append(sources, b.Source)
	}
	score := .5
	return RAGExecutorConfig{Principal: access.Principal{UserID: l.req.Extraction.InputRef.Owner.UserID}, TopK: k, Repository: h.repo, Search: indexing.BoundSearchClient{Database: "offline", Client: h.sdk}, Approval: h.approval, Model: m, Selector: indexing.EvidenceSelectorConfig{Retrieval: indexing.RetrievalConfig{Registration: access.Registration{Scope: h.manifest.Scope, Enabled: true, Database: "offline", Collection: "static_unused"}}, Model: indexing.QueryEmbeddingBinding{Profile: h.manifest.Profile, QueryPolicy: indexing.RawQueryV1, Backend: h.adapter}, Sources: sources, Policy: indexing.EvidencePolicy{Version: "stage55-explicit-offline-v1", Profile: h.manifest.Profile, QueryPolicy: indexing.RawQueryV1, MinScore: &score}}}
}
func ragRequest(t *testing.T, texts ...string) (string, fv.VerificationRouteRequest) {
	t.Helper()
	answer := strings.Join(texts, "\n")
	d := neutralRiskDraft(texts[0])
	d.Claims = nil
	for _, s := range texts {
		c := neutralRiskDraft(s).Claims[0]
		c.Claim = s
		c.ClaimType = "principle"
		d.Claims = append(d.Claims, c)
	}
	req := verificationRiskFixture(t, answer, d)
	verificationRouteKnowledge(&req, fv.KnowledgeAvailable)
	executorRefresh(t, answer, &req)
	return answer, req
}

type ragRun struct {
	x        *RAGExecutor
	l        *VerificationBudgetLedger
	r        VerificationReservation
	selects  []VerificationTask
	batches  []VerificationTask
	reserved fv.BudgetSnapshot
	rev      uint64
}

func ragReady(t *testing.T, h *ragHarness, m *ragModel, k int, texts ...string) ragRun {
	t.Helper()
	answer, req := ragRequest(t, texts...)
	l, err := NewVerificationBudgetLedger(context.Background(), answer, req)
	if err != nil {
		t.Fatal(err)
	}
	return ragReadyLedger(t, h, m, k, l)
}
func ragReadyLedger(t *testing.T, h *ragHarness, m *ragModel, k int, l *VerificationBudgetLedger) ragRun {
	t.Helper()
	before, rev := l.Snapshot()
	p := verificationTestProposal(t, l)
	after, rev2 := l.Snapshot()
	if !verificationSameCharges(before, after) || rev != rev2 {
		t.Fatal("Prepare charged")
	}
	r := verificationTestReserve(t, l, "rag-request", p)
	x, err := NewRAGExecutor(context.Background(), l, h.config(l, m, k))
	if err != nil {
		t.Fatal(err)
	}
	out := ragRun{x: x, l: l, r: r}
	for _, task := range r.Tasks {
		switch task.Kind {
		case VerificationSelectTask:
			out.selects = append(out.selects, task)
		case VerificationEvidenceTask:
			out.batches = append(out.batches, task)
		}
	}
	if len(out.selects) == 0 || len(out.batches) == 0 {
		t.Fatalf("missing RAG plan: %+v", p.Plan)
	}
	out.reserved, out.rev = l.Snapshot()
	if out.reserved.ChargedEvidenceBatches != before.ChargedEvidenceBatches+len(out.batches) || out.reserved.ChargedLLMCalls != before.ChargedLLMCalls+len(out.batches) {
		t.Fatal("Reserve batch charges", out.reserved)
	}
	for _, task := range out.selects {
		found := false
		for _, f := range out.reserved.Facts {
			if f.ClaimID == task.ClaimID && f.SelectCalls == 1 {
				found = true
			}
		}
		if !found {
			t.Fatal("Reserve Select charge", task)
		}
	}
	return out
}
func (r ragRun) selectAll(t *testing.T) {
	t.Helper()
	for _, task := range r.selects {
		out, err := r.x.ExecuteSelect(context.Background(), "rag-request", task.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("SELECT claim=%s reason=%s query=%s query_ns=%d select_ns=%d", out.ClaimID, out.Reason, out.Query.Text, out.QueryNS, out.SelectNS)
	}
}

func TestRAGRealPipeline(t *testing.T) {
	for _, rel := range []string{"supports", "refutes", "insufficient", "conflict"} {
		t.Run(rel, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{relation: rel}
			texts := []string{"Go 使用 goroutine。", "Redis 的键可以配置过期时间。", "HTTP 缓存遵循新鲜度控制。"}
			k := 1
			switch rel {
			case "refutes":
				texts = []string{"Go 没有 goroutine。", "Redis 所有键永久存在。", "HTTP 没有缓存新鲜度控制。"}
			case "insufficient":
				texts = []string{"Go 本次服务延迟为1毫秒。", "Redis 本次实例内存为1GB。", "HTTP 本次客户端命中率为99%。"}
			case "conflict":
				texts = []string{"Redis 所有键永久存在。"}
				k = 4
			}
			r := ragReady(t, h, m, k, texts...)
			r.selectAll(t)
			out, err := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
			if err != nil || out.State != VerificationSucceeded || len(out.Results) != len(r.selects) {
				t.Fatalf("batch %+v %v", out, err)
			}
			for _, c := range out.Results {
				if c.Relation != rel {
					t.Fatal(c)
				}
				for _, cite := range c.Citations {
					ev := cite.Citation.Evidence
					if ev.Chunk.Content[cite.ChunkStartByte:cite.ChunkEndByte] != cite.Quote || cite.Citation.ClaimID != c.ClaimID || cite.DocumentLocator.EndByte-cite.DocumentLocator.StartByte != int64(len(cite.Quote)) {
						t.Fatal("quote binding")
					}
				}
			}
			if m.calls.Load() != 1 || m.streams.Load() != 0 || m.tools.Load() != 0 || int(h.sdk.searches.Load()) != len(r.selects) || int(h.embedding.queries.Load()) != len(r.selects) {
				t.Fatal("external calls mismatch")
			}
			executorSameBudget(t, r.l, r.reserved, r.rev)
			if _, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID); e == nil {
				t.Fatal("duplicate batch")
			}
			if _, e := r.x.ExecuteSelect(context.Background(), "rag-request", r.selects[0].ID); e == nil {
				t.Fatal("duplicate select")
			}
			if m.calls.Load() != 1 {
				t.Fatal("duplicate generated")
			}
			t.Logf("COST reserved=%+v embedding=%d search=%d generate=%d bytes=%d batch_ns=%d results=%+v", r.reserved, h.embedding.queries.Load(), h.sdk.searches.Load(), m.calls.Load(), out.PackageBytes, out.ExecutionNS, out.Results)
		})
	}
}

func TestRAGEmptyAndFailures(t *testing.T) {
	for _, mode := range []string{"empty", "low", "error", "model", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			h := newRAGHarness(t, false)
			m := &ragModel{}
			texts := []string{"Go 使用 goroutine。"}
			switch mode {
			case "model":
				m.fault = "model"
			case "mixed":
				texts = append(texts, "Redis 键具有过期时间。", "HTTP 缓存可过期。")
				h.sdk.mode[1] = "empty"
				h.sdk.mode[2] = "error"
			default:
				h.sdk.mode[0] = mode
			}
			r := ragReady(t, h, m, 4, texts...)
			failed := 0
			for _, task := range r.selects {
				out, e := r.x.ExecuteSelect(context.Background(), "rag-request", task.ID)
				if e != nil {
					failed++
					if out.Payload != nil {
						t.Fatal("failed payload")
					}
				}
			}
			out, e := r.x.ExecuteBatch(context.Background(), "rag-request", r.batches[0].ID)
			if mode == "model" {
				if e == nil || len(out.Results) != 0 || out.State != VerificationFailed {
					t.Fatal(out, e)
				}
			} else {
				if e != nil || len(out.Results) != len(texts) {
					t.Fatal(out, e)
				}
				if mode == "mixed" {
					if failed != 1 || out.Results[0].Relation != "supports" || out.Results[1].Relation != "insufficient" || out.Results[2].Relation != "" || out.Results[2].State != VerificationFailed || len(m.inputs[0].Claims) != 1 {
						t.Fatal("mixed results", out)
					}
				} else if mode == "error" {
					if failed != 1 || out.Results[0].Relation != "" {
						t.Fatal(out)
					}
				} else {
					reason := "no_match"
					if mode == "low" {
						reason = "low_relevance"
					}
					if out.Results[0].Relation != "insufficient" || out.Results[0].Reason != reason {
						t.Fatal(out)
					}
				}
			}
			want := int32(0)
			if mode == "model" || mode == "mixed" {
				want = 1
			}
			if m.calls.Load() != want {
				t.Fatal("empty should not generate")
			}
			executorSameBudget(t, r.l, r.reserved, r.rev)
			t.Logf("FAILURE_DIAGNOSTICS mode=%s selects_failed=%d generate=%d output=%+v error=%v", mode, failed, m.calls.Load(), out, e)
		})
	}
}
