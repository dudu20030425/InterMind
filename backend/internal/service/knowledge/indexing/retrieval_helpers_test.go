package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type retrievalReadRepo struct {
	RetrievalRepository
	activeCalls, generationCalls, taskCalls atomic.Int32
	activeFn                                func(context.Context, domain.KnowledgeScope) (ActiveGeneration, error)
	generationFn                            func(context.Context, string) (GenerationState, error)
	taskFn                                  func(context.Context, string) (ImportState, error)
	publicationFn                           func(context.Context, string) (RetrievalPublication, error)
}

func (r *retrievalReadRepo) Active(ctx context.Context, s domain.KnowledgeScope) (ActiveGeneration, error) {
	r.activeCalls.Add(1)
	if r.activeFn != nil {
		return r.activeFn(ctx, s)
	}
	return r.RetrievalRepository.Active(ctx, s)
}
func (r *retrievalReadRepo) Generation(ctx context.Context, id string) (GenerationState, error) {
	r.generationCalls.Add(1)
	if r.generationFn != nil {
		return r.generationFn(ctx, id)
	}
	return r.RetrievalRepository.Generation(ctx, id)
}
func (r *retrievalReadRepo) Task(ctx context.Context, id string) (ImportState, error) {
	r.taskCalls.Add(1)
	if r.taskFn != nil {
		return r.taskFn(ctx, id)
	}
	return r.RetrievalRepository.Task(ctx, id)
}

func (r *retrievalReadRepo) Publication(ctx context.Context, id string) (RetrievalPublication, error) {
	if r.publicationFn != nil {
		return r.publicationFn(ctx, id)
	}
	return r.RetrievalRepository.Publication(ctx, id)
}

type searchCall struct {
	collection  string
	partitions  []string
	expr        string
	fields      []string
	vectors     []entity.Vector
	vectorField string
	metric      entity.MetricType
	topK        int
	params      entity.SearchParam
	options     []client.SearchQueryOptionFunc
}
type retrievalSDK struct {
	mu                           sync.Mutex
	configs                      map[string]ImportConfig
	rows                         map[string][]StoredRecord
	describes, indexes, searches atomic.Int32
	searchFn                     func(context.Context, searchCall) ([]client.SearchResult, error)
	describeFn                   func(context.Context, string) (*entity.Collection, error)
	indexFn                      func(context.Context, string, string) ([]entity.Index, error)
}

func (s *retrievalSDK) DescribeCollection(ctx context.Context, name string) (*entity.Collection, error) {
	s.describes.Add(1)
	if s.describeFn != nil {
		return s.describeFn(ctx, name)
	}
	s.mu.Lock()
	cfg, ok := s.configs[name]
	s.mu.Unlock()
	if !ok {
		return nil, ErrSchema
	}
	schema, err := ExpectedSchema(cfg)
	return &entity.Collection{Name: name, Schema: schema}, err
}
func (s *retrievalSDK) DescribeIndex(ctx context.Context, name, field string, _ ...client.IndexOption) ([]entity.Index, error) {
	s.indexes.Add(1)
	if s.indexFn != nil {
		return s.indexFn(ctx, name, field)
	}
	i, err := entity.NewIndexHNSW(entity.COSINE, 16, 128)
	return []entity.Index{i}, err
}
func (s *retrievalSDK) Search(ctx context.Context, collection string, partitions []string, expr string, fields []string, vectors []entity.Vector, vectorField string, metric entity.MetricType, topK int, p entity.SearchParam, opts ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	s.searches.Add(1)
	call := searchCall{collection, partitions, expr, fields, vectors, vectorField, metric, topK, p, opts}
	if s.searchFn != nil {
		return s.searchFn(ctx, call)
	}
	s.mu.Lock()
	rows := append([]StoredRecord(nil), s.rows[collection]...)
	s.mu.Unlock()
	n := min(topK, len(rows))
	scores := make([]float32, n)
	for i := range scores {
		scores[i] = float32(n-i) / float32(n+1)
	}
	return []client.SearchResult{searchResult(rows[:n], scores)}, nil
}

func searchResult(rows []StoredRecord, scores []float32) client.SearchResult {
	ids, contents := make([]string, len(rows)), make([]string, len(rows))
	metadata := make([][]byte, len(rows))
	for i, r := range rows {
		ids[i] = string(r.ChunkID)
		contents[i] = r.Content
		metadata[i] = append([]byte(nil), r.Metadata...)
	}
	return client.SearchResult{ResultCount: len(rows), IDs: entity.NewColumnVarChar("id", append([]string(nil), ids...)), Fields: client.ResultSet{entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", contents), entity.NewColumnJSONBytes("metadata", metadata)}, Scores: append([]float32(nil), scores...)}
}

type retrievalHarness struct {
	repo              *MemoryImportRepository
	read              *retrievalReadRepo
	sdk               *retrievalSDK
	bundle            document.DocumentBundle
	manifest          GenerationManifest
	registration      access.Registration
	profile           EmbeddingProfile
	backend           *RetrievalAdapter
	service           *access.Service
	embeds, approvals atomic.Int32
}

// Human-authored published fixture: prepopulate valid frozen records and use
// real Repository state transitions. No source import/Embedding/Upsert workflow
// is executed; end-to-end import→publish→retrieve remains Stage4.4.3 work.
func (h *retrievalHarness) publishFixture(t *testing.T, m GenerationManifest, b document.DocumentBundle) {
	t.Helper()
	ctx := context.Background()
	g, err := h.repo.Register(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	m = g.Manifest
	a := m.Documents[0]
	id, err := ImportID(m, a)
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.repo.Task(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := newAttemptID()
	if err != nil {
		t.Fatal(err)
	}
	s, err = h.repo.Change(ctx, TaskChange{Kind: Acquire, ImportID: id, ExpectedVersion: s.Version, AttemptID: attempt})
	if err != nil {
		t.Fatal(err)
	}
	rs, err := prepareRecords(b, importConfig(m, a))
	if err != nil {
		t.Fatal(err)
	}
	for i := range rs {
		rs[i].Vector = []float32{1, 0.5, -0.25}
	}
	p, err := freezeRecords(rs, m, id)
	if err != nil {
		t.Fatal(err)
	}
	c := taskChange(s, SavePlan)
	c.Plan = p
	s, err = h.repo.Change(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	c = taskChange(s, VerifyImport)
	c.Proof = s.PlanDigest
	s, err = h.repo.Change(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	g, err = h.repo.Generation(ctx, m.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := generationProof(g, []ImportState{s})
	if err != nil {
		t.Fatal(err)
	}
	g, err = h.repo.Seal(ctx, m.GenerationID, g.Version, proof)
	if err != nil {
		t.Fatal(err)
	}
	current, err := h.repo.Active(ctx, m.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.repo.Publish(ctx, PublishRequest{m.GenerationID, g.Version, current, proof}); err != nil {
		t.Fatal(err)
	}
	h.sdk.mu.Lock()
	h.sdk.configs[m.Collection] = importConfig(m, a)
	h.sdk.rows[m.Collection] = append([]StoredRecord(nil), p.Records...)
	h.sdk.mu.Unlock()
}

func newRetrievalHarness(t *testing.T, private bool) *retrievalHarness {
	t.Helper()
	b := artificialBundle(t)
	if private {
		in := buildInput(b)
		in.Source.Scope = domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "private", OwnerID: ^uint64(0), ProjectID: "Project-A"}
		in.Source.Authority = domain.AuthorityProjectInternal
		var err error
		b, err = document.Build(in)
		if err != nil {
			t.Fatal(err)
		}
	}
	return retrievalHarnessForBundle(t, b)
}
func retrievalHarnessForBundle(t *testing.T, b document.DocumentBundle) *retrievalHarness {
	t.Helper()
	h := &retrievalHarness{repo: NewMemoryImportRepository(), bundle: b, sdk: &retrievalSDK{configs: map[string]ImportConfig{}, rows: map[string][]StoredRecord{}}}
	h.read = &retrievalReadRepo{RetrievalRepository: h.repo}
	h.manifest = manifestFor(t, "retrieval-gen-1", "retrieval_generation_one", b)
	h.profile = h.manifest.Profile
	h.publishFixture(t, h.manifest, b)
	h.registration = access.Registration{Scope: b.Source.Scope, Enabled: true, Database: h.manifest.Database, Collection: "static_binding_only"}
	h.assemble(t)
	return h
}
func (h *retrievalHarness) assemble(t *testing.T) {
	t.Helper()
	e := embedFunc(func(context.Context, []string) ([][]float64, error) { h.embeds.Add(1); return validVectors(1), nil })
	a := approvalFunc(func(context.Context, DocumentApproval) error { h.approvals.Add(1); return nil })
	b, err := NewRetrievalBackend(RetrievalConfig{Registration: h.registration}, h.read, QueryEmbeddingBinding{h.profile, RawQueryV1, e}, BoundSearchClient{h.registration.Database, h.sdk}, a)
	if err != nil {
		t.Fatal(err)
	}
	h.backend = b
	h.service, err = access.NewService([]access.Registration{h.registration}, []domain.SourceRecord{h.bundle.Source}, b)
	if err != nil {
		t.Fatal(err)
	}
}
func (h *retrievalHarness) principal() access.Principal {
	if h.registration.Scope.Type == domain.PrivateProject {
		return access.Principal{UserID: h.registration.Scope.OwnerID}
	}
	return access.Principal{UserID: 7}
}
func (h *retrievalHarness) request() domain.RetrievalRequest {
	return domain.RetrievalRequest{Query: "  人工查询  \n", Scope: h.registration.Scope, TopK: 3}
}
func zeroRetrieval(t *testing.T, out domain.RetrievalResult, err, kind error) {
	t.Helper()
	expectError(t, err, kind)
	if out.Status != "" || out.Evidence != nil {
		t.Fatal("error returned nonzero retrieval result")
	}
}
func sortedIDs(e []domain.Evidence) []domain.ChunkID {
	ids := make([]domain.ChunkID, len(e))
	for i, v := range e {
		ids[i] = v.Chunk.ChunkID
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
