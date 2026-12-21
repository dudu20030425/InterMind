package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

const (
	e2eMarkdownAB      = "# 人工测试：定义 A\n这些定义仅为离线夹具，不来自外部权威来源。示例函数保持整数值。\n\n```go\nfunc keep(v int) int { return v }\n```\n\n# 人工测试：条件 B\n适用条件：固定其他维度，仅讨论下面人工公式。\n\n$$\nf(x) = 3x + 4\n$$\n"
	e2eMarkdownC       = "# 人工测试：方向 C\n本资料仅为人工离线夹具；适用条件为非零向量。\n\n$$\ncos(u,v) = (u dot v) / (norm(u) norm(v))\n$$\n"
	e2eMarkdownProject = "# 人工项目资料\n这是虚构项目，不包含真实项目源码。仅在项目演示配置启用时执行示例。\n\n```text\nmode = synthetic-demo\n```\n"
	e2eQueryX          = "  人工查询：方向 X  \n"
	e2eQueryZ          = "人工查询：方向 Z"
)

// Exact strings only. The real EinoAdapter invokes this injected Embedder; no
// default vector, query rewrite, SDK score fixture or semantic model is used.
type e2eEmbedding struct {
	mu                        sync.Mutex
	vectors                   map[string][]float64
	queries                   map[string]bool
	calls                     [][]string
	documentCalls, queryCalls atomic.Int32
}

func newE2EEmbedding() *e2eEmbedding {
	return &e2eEmbedding{vectors: map[string][]float64{e2eQueryX: {1, 0, 0}, e2eQueryZ: {0, 0, 1}}, queries: map[string]bool{e2eQueryX: true, e2eQueryZ: true}}
}
func (e *e2eEmbedding) add(t *testing.T, text string, vector []float64) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if old, ok := e.vectors[text]; ok && !reflect.DeepEqual(old, vector) {
		t.Fatal("same exact text assigned conflicting vectors")
	}
	e.vectors[text] = append([]float64(nil), vector...)
}
func (e *e2eEmbedding) EmbedStrings(ctx context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, append([]string(nil), texts...))
	if len(texts) == 1 && e.queries[texts[0]] {
		e.queryCalls.Add(1)
	} else {
		e.documentCalls.Add(1)
	}
	out := make([][]float64, len(texts))
	for i, text := range texts {
		v, ok := e.vectors[text]
		if !ok {
			return nil, errors.New("unregistered synthetic embedding text")
		}
		out[i] = append([]float64(nil), v...)
	}
	return out, nil
}

// A database-bound client owns one original statefulMilvus. Collection schemas
// can be installed empty, but rows enter ONLY via its real SDK Upsert method.
// Snapshot and Search read that same map; neither reads the Repository/Plan.
type e2eSDK struct {
	*statefulMilvus
	database            string
	searches, snapshots atomic.Int32
	callMu              sync.Mutex
	collections         []string
	searchFault         func([]StoredRecord, []float32) ([]StoredRecord, []float32, error)
}

var _ UpsertSDKClient = (*e2eSDK)(nil)
var _ SearchSDKClient = (*e2eSDK)(nil)
var _ VerificationBackend = (*e2eSDK)(nil)

type e2eStore struct {
	clients map[string]*e2eSDK
	// Shared trusted approval instance: publishing a new fixed revision must
	// not replace the original selector's backend or its SourceRegistry.
	approvals *e2eApprovals
}

func newE2EStore() *e2eStore {
	return &e2eStore{clients: map[string]*e2eSDK{}, approvals: &e2eApprovals{records: map[domain.VersionID]DocumentApproval{}}}
}
func (s *e2eStore) bind(t *testing.T, db string) *e2eSDK {
	t.Helper()
	if c := s.clients[db]; c != nil {
		return c
	}
	c := &e2eSDK{statefulMilvus: newStateful(t), database: db}
	s.clients[db] = c
	return c
}
func (s *e2eSDK) Snapshot(ctx context.Context, v VerificationTarget) (StorageSnapshot, error) {
	s.snapshots.Add(1)
	if err := ctx.Err(); err != nil {
		return StorageSnapshot{}, err
	}
	if v.Database != s.database {
		return StorageSnapshot{}, ErrConfig
	}
	s.mu.Lock()
	_, ok := s.schemas[v.Collection]
	s.mu.Unlock()
	if !ok {
		return StorageSnapshot{}, ErrSchema
	}
	return s.statefulMilvus.Snapshot(ctx, v)
}
func e2eCosine(a, b []float32) (float64, error) {
	if len(a) == 0 || len(a) != len(b) {
		return 0, ErrVector
	}
	dot, aa, bb := float64(0), float64(0), float64(0)
	for i, x := range a {
		u, v := float64(x), float64(b[i])
		dot += u * v
		aa += u * u
		bb += v * v
	}
	if aa == 0 || bb == 0 {
		return 0, ErrVector
	}
	return dot / (math.Sqrt(aa) * math.Sqrt(bb)), nil
}
func (s *e2eSDK) Search(ctx context.Context, col string, partitions []string, expr string, fields []string, vectors []entity.Vector, vectorField string, metric entity.MetricType, topK int, _ entity.SearchParam, _ ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	s.searches.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(partitions) != 0 || expr != "" || !reflect.DeepEqual(fields, []string{"id", "content", "metadata"}) || len(vectors) != 1 || vectorField != "vector" || metric != entity.COSINE || topK < 1 {
		return nil, ErrConfig
	}
	q, ok := vectors[0].(entity.FloatVector)
	if !ok {
		return nil, ErrVector
	}
	s.callMu.Lock()
	s.collections = append(s.collections, col)
	s.callMu.Unlock()
	s.mu.Lock()
	_, exists := s.schemas[col]
	rows := make([]StoredRecord, 0, len(s.rows[col]))
	for _, r := range s.rows[col] {
		rows = append(rows, cloneStored(r))
	}
	s.mu.Unlock()
	if !exists {
		return nil, ErrSchema
	}
	type hit struct {
		row   StoredRecord
		score float32
	}
	hits := make([]hit, 0, len(rows))
	for _, r := range rows {
		score, err := e2eCosine(q, r.Vector)
		if err != nil {
			return nil, err
		}
		// The SDK-visible score determines tie order, including float64
		// similarities that become equal when converted to float32.
		hits = append(hits, hit{r, float32(score)})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].row.ChunkID < hits[j].row.ChunkID
	})
	n := min(topK, len(hits))
	rows = make([]StoredRecord, n)
	scores := make([]float32, n)
	for i := 0; i < n; i++ {
		rows[i] = cloneStored(hits[i].row)
		scores[i] = hits[i].score
	}
	if s.searchFault != nil {
		var err error
		rows, scores, err = s.searchFault(rows, scores)
		if err != nil {
			return nil, err
		}
	}
	return []client.SearchResult{searchResult(rows, scores)}, nil
}

type e2eApprovals struct {
	records map[domain.VersionID]DocumentApproval
	revoked atomic.Bool
	calls   atomic.Int32
}

func (a *e2eApprovals) Check(ctx context.Context, d DocumentApproval) error {
	a.calls.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.revoked.Load() || !reflect.DeepEqual(a.records[d.Document.VersionID], d) {
		return ErrAuthorization
	}
	return nil
}

func e2eBuild(t *testing.T, scope domain.KnowledgeScope, id, revision, text string) document.DocumentBundle {
	t.Helper()
	authority := domain.AuthorityCuratedSecondary
	if scope.Type == domain.PrivateProject {
		authority = domain.AuthorityProjectInternal
	}
	in := document.BuildInput{Source: domain.SourceRecord{Scope: scope, SourceID: id, Title: "人工测试资料 " + id, URI: "urn:synthetic:e2e:" + id, Authority: authority, ApprovalStatus: domain.ApprovalApproved}, Revision: revision, TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityKnown, Versions: []string{"synthetic-fixture-v1"}}, Text: text, Format: chunking.Markdown, Options: chunking.Options{TargetBytes: 1024, MaxBytes: 4096}}
	split, err := chunking.Split(text, in.Format, in.Options)
	if err != nil {
		t.Fatal(err)
	}
	b, err := document.Build(in)
	if err != nil || document.ValidateBundle(b) != nil {
		t.Fatal("document build", err)
	}
	if b.NormalizedText != split.NormalizedText || len(b.Chunks) != len(split.Segments) {
		t.Fatal("Build/Split mismatch")
	}
	for i, c := range b.Chunks {
		if c.Content != split.Segments[i].Content {
			t.Fatal("chunk content differs from Split")
		}
	}
	return b
}

func e2ePublicBundles(t *testing.T) []document.DocumentBundle {
	t.Helper()
	scope := domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "e2e-public"}
	bs := []document.DocumentBundle{e2eBuild(t, scope, "synthetic-definitions", "fixture-1", e2eMarkdownAB), e2eBuild(t, scope, "synthetic-conditions", "fixture-1", e2eMarkdownC)}
	if len(bs[0].Chunks) != 2 || len(bs[1].Chunks) != 1 {
		t.Fatal("expected exactly A/B/C fixture chunks")
	}
	return bs
}

type e2eRetrievalRepository struct {
	*retrievalReadRepo
	publicationCalls atomic.Int32
}

func (r *e2eRetrievalRepository) Publication(ctx context.Context, id string) (RetrievalPublication, error) {
	r.publicationCalls.Add(1)
	return r.retrievalReadRepo.Publication(ctx, id)
}

type e2eHarness struct {
	repo      *MemoryImportRepository
	read      *e2eRetrievalRepository
	sdk       *e2eSDK
	embedding *e2eEmbedding
	adapter   *EinoAdapter
	approval  *e2eApprovals
	service   *ManagedService
	selector  *EvidenceSelector
	manifest  GenerationManifest
	bundles   []document.DocumentBundle
}

func newE2EHarness(t *testing.T, store *e2eStore, repo *MemoryImportRepository, id, db, col string, bs []document.DocumentBundle) *e2eHarness {
	t.Helper()
	h := &e2eHarness{repo: repo, sdk: store.bind(t, db), embedding: newE2EEmbedding(), approval: store.approvals, bundles: bs}
	h.read = &e2eRetrievalRepository{retrievalReadRepo: &retrievalReadRepo{RetrievalRepository: repo}}
	h.manifest = manifestFor(t, id, col, bs...)
	h.manifest.Database = db
	var err error
	h.manifest, err = normalizeManifest(h.manifest)
	if err != nil {
		t.Fatal(err)
	}
	h.sdk.add(h.manifest) // schema + EMPTY collection only, never plan records
	h.sdk.mu.Lock()
	empty := len(h.sdk.rows[col]) == 0
	h.sdk.mu.Unlock()
	if !empty {
		t.Fatal("fixture collection not empty")
	}
	for _, a := range h.manifest.Documents {
		h.approval.records[a.Document.VersionID] = cloneApproval(a)
	}
	for _, b := range bs {
		for _, c := range b.Chunks {
			v := []float64{0, 1, 0}
			if b.Source.SourceID == "synthetic-definitions" {
				v = []float64{1, 0, 0}
				if c.ChunkIndex == 1 {
					v = []float64{3, 4, 0}
				}
			}
			if b.Source.SourceID == "synthetic-project" {
				v = []float64{1, 0, 0}
			}
			h.embedding.add(t, c.Content, v)
		}
	}
	h.adapter, err = NewEinoAdapter(h.embedding)
	if err != nil {
		t.Fatal(err)
	}
	h.service, err = NewManagedService(repo, h.adapter, BoundUpsertClient{db, h.sdk}, h.sdk, h.approval)
	if err != nil {
		t.Fatal(err)
	}
	registration := access.Registration{Scope: h.manifest.Scope, Enabled: true, Database: db, Collection: "static_binding_only"}
	sources := make([]domain.SourceRecord, len(bs))
	for i, b := range bs {
		sources[i] = b.Source
	}
	minScore := .5
	h.selector, err = NewEvidenceSelector(EvidenceSelectorConfig{Retrieval: RetrievalConfig{Registration: registration}, Model: QueryEmbeddingBinding{h.manifest.Profile, RawQueryV1, h.adapter}, Sources: sources, Policy: EvidencePolicy{Version: "e2e-offline-v1", Profile: h.manifest.Profile, QueryPolicy: RawQueryV1, MinScore: &minScore}}, h.read, BoundSearchClient{db, h.sdk}, h.approval)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.service.RegisterGeneration(context.Background(), h.manifest); err != nil {
		t.Fatal(err)
	}
	return h
}
func (h *e2eHarness) principal() access.Principal {
	if h.manifest.Scope.Type == domain.PrivateProject {
		return access.Principal{UserID: h.manifest.Scope.OwnerID}
	}
	return access.Principal{UserID: 7}
}
func (h *e2eHarness) request(query string, topK int) domain.RetrievalRequest {
	return domain.RetrievalRequest{Scope: h.manifest.Scope, Query: query, TopK: topK}
}
func (h *e2eHarness) importAll(t *testing.T) {
	t.Helper()
	for _, b := range h.bundles {
		out, err := h.service.Import(context.Background(), h.manifest.GenerationID, b)
		if err != nil || out.State.Status != Verified || out.State.Running || !out.StateKnown {
			t.Fatal("real import", err, out.State.Status)
		}
		t.Logf("IMPORT id=%s status=%s batches=%v executor=%d", out.State.ImportID, out.State.Status, out.State.Batches, out.State.Executor)
	}
}
func (h *e2eHarness) publish(t *testing.T) PublishRequest {
	t.Helper()
	ctx := context.Background()
	g, err := h.service.VerifyGeneration(ctx, h.manifest.GenerationID)
	if err != nil || g.Status != Ready {
		t.Fatal("seal", err, g.Status)
	}
	a, err := h.service.ActiveGeneration(ctx, h.manifest.Scope)
	if err != nil {
		t.Fatal(err)
	}
	p := PublishRequest{g.Manifest.GenerationID, g.Version, a, g.Proof}
	receipt, err := h.service.Publish(ctx, p)
	if err != nil {
		t.Fatal("publish", err)
	}
	t.Logf("PUBLISH status=published active=%+v generation_version=%d", receipt.Active, receipt.GenerationVersion)
	return p
}
func (h *e2eHarness) selectOK(t *testing.T, selector *EvidenceSelector, query string, topK int) EvidenceSelectionResult {
	t.Helper()
	out, err := selector.Select(context.Background(), h.principal(), h.request(query, topK))
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func e2eJSON(t *testing.T, label string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(label + "=" + string(raw))
}
func (h *e2eHarness) counts(t *testing.T, label string) {
	t.Helper()
	t.Logf("COUNTS %s document_embedding=%d query_embedding=%d upsert=%d storage_snapshot=%d search=%d", label, h.embedding.documentCalls.Load(), h.embedding.queryCalls.Load(), h.sdk.upserts.Load(), h.sdk.snapshots.Load(), h.sdk.searches.Load())
}
