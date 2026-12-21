package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"context"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type approvalFunc func(context.Context, DocumentApproval) error

func (f approvalFunc) Check(ctx context.Context, a DocumentApproval) error { return f(ctx, a) }

type verifyFunc func(context.Context, VerificationTarget) (StorageSnapshot, error)

func (f verifyFunc) Snapshot(ctx context.Context, v VerificationTarget) (StorageSnapshot, error) {
	return f(ctx, v)
}

type statefulMilvus struct {
	*mockSDK
	mu           sync.Mutex
	schemas      map[string]ImportConfig
	rows         map[string]map[domain.ChunkID]StoredRecord
	upserts      atomic.Int32
	captured     [][]StoredRecord
	before       func(context.Context, int, []StoredRecord) error
	after        func(context.Context, int, []StoredRecord) error
	snapshotHook func(*StorageSnapshot)
}

func newStateful(t *testing.T) *statefulMilvus {
	t.Helper()
	m := &statefulMilvus{schemas: map[string]ImportConfig{}, rows: map[string]map[domain.ChunkID]StoredRecord{}}
	m.mockSDK = &mockSDK{
		describe: func(_ context.Context, name string) (*entity.Collection, error) {
			m.mu.Lock()
			cfg, ok := m.schemas[name]
			m.mu.Unlock()
			if !ok {
				return nil, ErrSchema
			}
			s, err := ExpectedSchema(cfg)
			return &entity.Collection{Name: name, Schema: s}, err
		},
		index: func(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
			i, err := entity.NewIndexHNSW(entity.COSINE, 16, 128)
			return []entity.Index{i}, err
		},
		insert: func(context.Context, string, string, ...entity.Column) (entity.Column, error) {
			t.Error("managed path used legacy Insert")
			return nil, ErrWrite
		},
	}
	return m
}
func (m *statefulMilvus) add(g GenerationManifest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schemas[g.Collection] = importConfig(g, g.Documents[0])
	if m.rows[g.Collection] == nil {
		m.rows[g.Collection] = map[domain.ChunkID]StoredRecord{}
	}
}
func (m *statefulMilvus) Upsert(ctx context.Context, name, partition string, cols ...entity.Column) (entity.Column, error) {
	n := int(m.upserts.Add(1))
	if partition != "" {
		return nil, ErrConfig
	}
	ids := cols[0].(*entity.ColumnVarChar).Data()
	contents := cols[1].(*entity.ColumnVarChar).Data()
	metadata := cols[2].(*entity.ColumnJSONBytes)
	vectors := cols[3].(*entity.ColumnFloatVector).Data()
	rs := make([]StoredRecord, len(ids))
	for i, id := range ids {
		b, err := metadata.ValueByIdx(i)
		if err != nil {
			return nil, err
		}
		rs[i] = cloneStored(StoredRecord{domain.ChunkID(id), contents[i], b, vectors[i]})
	}
	m.mu.Lock()
	m.captured = append(m.captured, rs)
	m.mu.Unlock()
	if m.before != nil {
		if err := m.before(ctx, n, rs); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	if m.rows[name] == nil {
		m.mu.Unlock()
		return nil, ErrConfig
	}
	for _, r := range rs {
		m.rows[name][r.ChunkID] = cloneStored(r)
	}
	m.mu.Unlock()
	if m.after != nil {
		if err := m.after(ctx, n, rs); err != nil {
			return nil, err
		}
	}
	return entity.NewColumnVarChar("id", append([]string(nil), ids...)), nil
}
func (m *statefulMilvus) Snapshot(_ context.Context, v VerificationTarget) (StorageSnapshot, error) {
	m.mu.Lock()
	s := StorageSnapshot{Database: v.Database, Collection: v.Collection, Complete: true}
	for _, r := range m.rows[v.Collection] {
		s.Records = append(s.Records, cloneStored(r))
	}
	m.mu.Unlock()
	sort.Slice(s.Records, func(i, j int) bool { return s.Records[i].ChunkID < s.Records[j].ChunkID })
	if m.snapshotHook != nil {
		m.snapshotHook(&s)
	}
	return s, nil
}

type faultRepository struct {
	ImportRepository
	before                 func(TaskChange) error
	after                  func(TaskChange) error
	readTaskFailures       int
	readGenerationFailures int
	losePublish            bool
	failPublish            bool
}

func (r *faultRepository) Change(ctx context.Context, c TaskChange) (ImportState, error) {
	if r.before != nil {
		if err := r.before(c); err != nil {
			return ImportState{}, err
		}
	}
	s, err := r.ImportRepository.Change(ctx, c)
	if err == nil && r.after != nil {
		if e := r.after(c); e != nil {
			return ImportState{}, e
		}
	}
	return s, err
}
func (r *faultRepository) Task(ctx context.Context, id string) (ImportState, error) {
	if r.readTaskFailures > 0 {
		r.readTaskFailures--
		return ImportState{}, errors.New("PRIVATE_MARKER repository read")
	}
	return r.ImportRepository.Task(ctx, id)
}
func (r *faultRepository) Generation(ctx context.Context, id string) (GenerationState, error) {
	if r.readGenerationFailures > 0 {
		r.readGenerationFailures--
		return GenerationState{}, errors.New("PRIVATE_MARKER generation read")
	}
	return r.ImportRepository.Generation(ctx, id)
}
func (r *faultRepository) Publish(ctx context.Context, p PublishRequest) (PublishReceipt, error) {
	if r.failPublish {
		r.failPublish = false
		return PublishReceipt{}, errors.New("PRIVATE_MARKER before publish")
	}
	v, err := r.ImportRepository.Publish(ctx, p)
	if err == nil && r.losePublish {
		r.losePublish = false
		return PublishReceipt{}, errors.New("PRIVATE_MARKER lost receipt")
	}
	return v, err
}

func manifestFor(t *testing.T, id, collection string, bs ...document.DocumentBundle) GenerationManifest {
	t.Helper()
	m := GenerationManifest{Scope: bs[0].Source.Scope, GenerationID: id, Database: "offline_knowledge", Collection: collection, Profile: configFor(bs[0]).Profile, BatchSize: 2}
	for _, b := range bs {
		a := DocumentApproval{Source: b.Source, Document: b.Document, SplitterVersion: b.SplitterVersion}
		for _, c := range b.Chunks {
			a.ChunkIDs = append(a.ChunkIDs, c.ChunkID)
		}
		m.Documents = append(m.Documents, a)
		m.RequiredDocuments = append(m.RequiredDocuments, b.Document.DocumentID)
	}
	n, err := normalizeManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

type managedHarness struct {
	repo       *MemoryImportRepository
	fault      *faultRepository
	sdk        *statefulMilvus
	svc        *ManagedService
	embedCalls atomic.Int32
	manifest   GenerationManifest
	bundle     document.DocumentBundle
}

func newManagedHarness(t *testing.T) *managedHarness {
	t.Helper()
	h := &managedHarness{repo: NewMemoryImportRepository(), sdk: newStateful(t), bundle: artificialBundle(t)}
	h.fault = &faultRepository{ImportRepository: h.repo}
	h.manifest = manifestFor(t, "generation-1", "generation_one", h.bundle)
	h.sdk.add(h.manifest)
	h.svc = h.service(t)
	if _, err := h.svc.RegisterGeneration(context.Background(), h.manifest); err != nil {
		t.Fatal(err)
	}
	return h
}
func (h *managedHarness) service(t *testing.T) *ManagedService {
	t.Helper()
	e := embedFunc(func(_ context.Context, ts []string) ([][]float64, error) {
		n := h.embedCalls.Add(1)
		v := validVectors(len(ts))
		for i := range v {
			v[i][0] = float64(n)
		}
		return v, nil
	})
	s, err := NewManagedService(h.fault, e, BoundUpsertClient{"offline_knowledge", h.sdk}, h.sdk, approvalFunc(func(context.Context, DocumentApproval) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func (h *managedHarness) importOK(t *testing.T) ManagedResult {
	t.Helper()
	o, err := h.svc.Import(context.Background(), h.manifest.GenerationID, h.bundle)
	if err != nil || !o.StateKnown || o.State.Status != Verified {
		t.Fatal("import failed", err, o.State.Status)
	}
	return o
}
func (h *managedHarness) publishOK(t *testing.T, id string, active ActiveGeneration) PublishRequest {
	t.Helper()
	g, err := h.svc.VerifyGeneration(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	p := PublishRequest{id, g.Version, active, g.Proof}
	if _, err := h.svc.Publish(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}
func taskID(t *testing.T, m GenerationManifest) string {
	t.Helper()
	id, err := ImportID(m, m.Documents[0])
	if err != nil {
		t.Fatal(err)
	}
	return id
}
