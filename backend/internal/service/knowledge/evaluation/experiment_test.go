package evaluation

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	access "ai-eino-interview-agent/internal/service/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/chunking"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type contextKey struct{}
type manualModel struct {
	vectors map[string][]float64
	calls   [][]string
}

func (m *manualModel) EmbedStrings(ctx context.Context, texts []string, opts ...embedding.Option) ([][]float64, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if ctx.Value(contextKey{}) != "unchanged" || len(opts) != 0 {
		return nil, errors.New("context changed or model override")
	}
	m.calls = append(m.calls, append([]string(nil), texts...))
	out := make([][]float64, len(texts))
	for i, text := range texts {
		v, ok := m.vectors[text]
		if !ok {
			return nil, errors.New("unexpected text preprocessing or label leakage")
		}
		out[i] = append([]float64(nil), v...)
	}
	return out, nil
}

type manualApproval struct {
	approved map[domain.VersionID]indexing.DocumentApproval
}

func (a *manualApproval) Check(ctx context.Context, d indexing.DocumentApproval) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !reflect.DeepEqual(a.approved[d.Document.VersionID], d) {
		return indexing.ErrAuthorization
	}
	return nil
}

// Test-only storage preserves actual SDK columns written by ManagedService.
// Search computes COSINE from the same rows; all provenance validation and
// thresholding remains in the production RetrievalAdapter/EvidenceSelector.
type manualMilvus struct {
	cfg        indexing.ImportConfig
	rows       map[domain.ChunkID]indexing.StoredRecord
	searches   int
	upserts    int
	corruptLow bool
}

func (m *manualMilvus) DescribeCollection(ctx context.Context, name string) (*entity.Collection, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if name != m.cfg.Collection {
		return nil, indexing.ErrSchema
	}
	s, err := indexing.ExpectedSchema(m.cfg)
	return &entity.Collection{Name: name, Schema: s}, err
}
func (m *manualMilvus) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	i, err := entity.NewIndexHNSW(entity.COSINE, 16, 100)
	return []entity.Index{i}, err
}
func (m *manualMilvus) Insert(context.Context, string, string, ...entity.Column) (entity.Column, error) {
	return nil, indexing.ErrWrite
}
func (m *manualMilvus) Upsert(ctx context.Context, collection, partition string, cols ...entity.Column) (entity.Column, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if collection != m.cfg.Collection || partition != "" || len(cols) != 4 {
		return nil, indexing.ErrWrite
	}
	m.upserts++
	var ids []string
	for i := 0; i < cols[0].Len(); i++ {
		id, err := cols[0].GetAsString(i)
		if err != nil {
			return nil, err
		}
		content, err := cols[1].GetAsString(i)
		if err != nil {
			return nil, err
		}
		md, err := cols[2].(*entity.ColumnJSONBytes).ValueByIdx(i)
		if err != nil {
			return nil, err
		}
		v, err := cols[3].(*entity.ColumnFloatVector).Get(i)
		if err != nil {
			return nil, err
		}
		m.rows[domain.ChunkID(id)] = indexing.StoredRecord{ChunkID: domain.ChunkID(id), Content: content, Metadata: append([]byte(nil), md...), Vector: append([]float32(nil), v.([]float32)...)}
		ids = append(ids, id)
	}
	return entity.NewColumnVarChar("id", ids), nil
}
func (m *manualMilvus) Snapshot(ctx context.Context, target indexing.VerificationTarget) (indexing.StorageSnapshot, error) {
	if ctx.Err() != nil {
		return indexing.StorageSnapshot{}, ctx.Err()
	}
	if target.Database != m.cfg.Database || target.Collection != m.cfg.Collection {
		return indexing.StorageSnapshot{}, indexing.ErrVerification
	}
	r := []indexing.StoredRecord{}
	for _, v := range m.rows {
		v.Metadata = append([]byte(nil), v.Metadata...)
		v.Vector = append([]float32(nil), v.Vector...)
		r = append(r, v)
	}
	return indexing.StorageSnapshot{Database: target.Database, Collection: target.Collection, Complete: true, Records: r}, nil
}
func (m *manualMilvus) Search(ctx context.Context, collection string, partitions []string, expr string, fields []string, vectors []entity.Vector, field string, metric entity.MetricType, k int, p entity.SearchParam, opts ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	m.searches++
	o := client.SearchQueryOption{}
	for _, opt := range opts {
		opt(&o)
	}
	if collection != m.cfg.Collection || len(partitions) != 0 || expr != "" || field != "vector" || metric != entity.COSINE || len(vectors) != 1 || o.ConsistencyLevel != entity.ClStrong || !reflect.DeepEqual(fields, []string{"id", "content", "metadata"}) {
		return nil, errors.New("uncontrolled query")
	}
	q := []float32(vectors[0].(entity.FloatVector))
	type hit struct {
		row   indexing.StoredRecord
		score float32
	}
	var hits []hit
	for _, r := range m.rows {
		var dot, a, b float64
		for i, x := range r.Vector {
			dot += float64(x) * float64(q[i])
			a += float64(x) * float64(x)
			b += float64(q[i]) * float64(q[i])
		}
		hits = append(hits, hit{r, float32(dot / math.Sqrt(a*b))})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].row.ChunkID < hits[j].row.ChunkID
	})
	hits = hits[:min(k, len(hits))]
	ids, contents, scores := []string{}, []string{}, []float32{}
	md := [][]byte{}
	for _, h := range hits {
		ids = append(ids, string(h.row.ChunkID))
		contents = append(contents, h.row.Content)
		raw := append([]byte(nil), h.row.Metadata...)
		if m.corruptLow && h.score == 0 {
			raw = []byte("{")
		}
		md = append(md, raw)
		scores = append(scores, h.score)
	}
	return []client.SearchResult{{ResultCount: len(hits), IDs: entity.NewColumnVarChar("id", append([]string(nil), ids...)), Fields: client.ResultSet{entity.NewColumnVarChar("id", ids), entity.NewColumnVarChar("content", contents), entity.NewColumnJSONBytes("metadata", md)}, Scores: scores}}, nil
}

type experimentHarness struct {
	cfg      indexing.EvidenceSelectorConfig
	repo     *indexing.MemoryImportRepository
	sdk      *manualMilvus
	approval *manualApproval
	data     DatasetPair
	model    *manualModel
	ctx      context.Context
}

func newExperimentHarness(t *testing.T) *experimentHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), contextKey{}, "unchanged"), 15*time.Second)
	t.Cleanup(cancel)
	scope := domain.KnowledgeScope{Type: domain.PublicTechnical, KnowledgeBaseID: "synthetic-grid"}
	profile := indexing.EmbeddingProfile{Model: "synthetic-embedding", ModelRevision: "manual-weights-v1", Dimension: 3, Metric: domain.MetricCOSINE, InputPolicy: indexing.ExactChunkContentV1}
	model := &manualModel{vectors: map[string][]float64{}}
	adapter, err := indexing.NewEinoAdapter(model)
	if err != nil {
		t.Fatal(err)
	}
	query := "  人工 Calibration 查询  \n"
	holdQuery := "独立人工 Holdout 查询"
	model.vectors[query] = []float64{1, 0, 0}
	model.vectors[holdQuery] = []float64{1, 0, 0}
	vs := [][]float64{{1, 0, 0}, {4, 3, 0}, {3, 4, 0}, {2, math.Sqrt(21), 0}, {1, math.Sqrt(24), 0}, {0, 1, 0}}
	manifest := indexing.GenerationManifest{Scope: scope, GenerationID: "manual-evaluation-v1", Database: "manual_db", Collection: "manual_collection", Profile: profile, BatchSize: 32}
	var bundles []document.DocumentBundle
	var sources []domain.SourceRecord
	data := DatasetPair{Versions: map[string]domain.VersionID{}}
	judgments := map[string]bool{}
	approval := &manualApproval{approved: map[domain.VersionID]indexing.DocumentApproval{}}
	for i, id := range []string{"A", "B", "C", "D", "E", "F"} {
		b, err := document.Build(document.BuildInput{Source: domain.SourceRecord{SourceID: id, Scope: scope, Title: "人工离线 " + id, URI: "urn:synthetic:grid:" + id, Authority: domain.AuthorityCuratedSecondary, ApprovalStatus: domain.ApprovalApproved}, Revision: "manual-doc-v1", TechnicalApplicability: domain.TechnicalApplicability{Status: domain.ApplicabilityUnknown}, Text: "# " + id + "\n独立人工测试内容，非公共知识库资料。\n", Format: chunking.Markdown, Options: chunking.Options{TargetBytes: 1024, MaxBytes: 4096}})
		if err != nil || len(b.Chunks) != 1 {
			t.Fatal("fixture Build", err)
		}
		a := indexing.DocumentApproval{Source: b.Source, Document: b.Document, SplitterVersion: b.SplitterVersion, ChunkIDs: []domain.ChunkID{b.Chunks[0].ChunkID}}
		approval.approved[b.Document.VersionID] = a
		manifest.Documents = append(manifest.Documents, a)
		manifest.RequiredDocuments = append(manifest.RequiredDocuments, b.Document.DocumentID)
		bundles = append(bundles, b)
		sources = append(sources, b.Source)
		data.Catalog = append(data.Catalog, id)
		data.Versions[id] = b.Document.VersionID
		judgments[id] = id == "A" || id == "C"
		model.vectors[b.Chunks[0].Content] = vs[i]
	}
	data.Calibration = []Case{{CaseID: "cal-manual", Query: query, Judgments: judgments, Complete: true}}
	data.Holdout = []Case{{CaseID: "hold-manual", Query: holdQuery, Judgments: judgments, Complete: true}}
	sdk := &manualMilvus{cfg: indexing.ImportConfig{Scope: scope, Database: manifest.Database, Collection: manifest.Collection, Profile: profile, Source: bundles[0].Source, ApprovedDocument: bundles[0].Document, SplitterVersion: bundles[0].SplitterVersion, BatchSize: 32}, rows: map[domain.ChunkID]indexing.StoredRecord{}}
	repo := indexing.NewMemoryImportRepository()
	svc, err := indexing.NewManagedService(repo, adapter, indexing.BoundUpsertClient{Database: manifest.Database, Client: sdk}, sdk, approval)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterGeneration(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	for _, b := range bundles {
		if r, err := svc.Import(ctx, manifest.GenerationID, b); err != nil || r.State.Status != indexing.Verified {
			t.Fatal("fixture import", err)
		}
	}
	g, err := svc.VerifyGeneration(ctx, manifest.GenerationID)
	if err != nil {
		t.Fatal(err)
	}
	active, err := svc.ActiveGeneration(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, indexing.PublishRequest{GenerationID: g.Manifest.GenerationID, ExpectedVersion: g.Version, ExpectedActive: active, Proof: g.Proof}); err != nil {
		t.Fatal(err)
	}
	minScore := .5
	cfg := indexing.EvidenceSelectorConfig{Retrieval: indexing.RetrievalConfig{Registration: access.Registration{Scope: scope, Enabled: true, Database: manifest.Database, Collection: "trusted_static_binding"}}, Model: indexing.QueryEmbeddingBinding{Profile: profile, QueryPolicy: indexing.RawQueryV1, Backend: adapter}, Sources: sources, Policy: indexing.EvidencePolicy{Version: "offline-grid-v1", Profile: profile, QueryPolicy: indexing.RawQueryV1, MinScore: &minScore}}
	return &experimentHarness{cfg: cfg, repo: repo, sdk: sdk, approval: approval, data: data, model: model, ctx: ctx}
}
func (h *experimentHarness) experiment(t *testing.T, p access.Principal, repo indexing.RetrievalRepository) *Experiment {
	t.Helper()
	if repo == nil {
		repo = h.repo
	}
	e, err := NewExperiment(h.cfg, repo, indexing.BoundSearchClient{Database: h.sdk.cfg.Database, Client: h.sdk}, h.approval, p, h.data)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRealSelectorGridAndHoldoutIsolation(t *testing.T) {
	h := newExperimentHarness(t)
	e := h.experiment(t, access.Principal{UserID: 7}, nil)
	if _, err := e.Holdout(h.ctx); err != ErrPhase {
		t.Fatal("holdout before freeze")
	}
	if e.Freeze(Point{3, .6}) != ErrPhase {
		t.Fatal("freeze before calibration")
	}
	boundary := float64(float32(.6))
	grid := append(DefaultGrid(), Point{3, boundary}, Point{3, math.Nextafter(boundary, math.Inf(1))})
	cal, err := e.Calibrate(h.ctx, grid)
	if err != nil || len(cal.Runs) != 20 {
		t.Fatal("calibrate", err)
	}
	for i, p := range grid {
		row := cal.Runs[i].Rows[0]
		if !cal.Runs[i].ExecutionComplete || row.CaseID != "cal-manual" {
			t.Fatal("calibration split/error")
		}
		if p.MinScore == .2 {
			want := min(p.TopK, 6)
			if *row.RawCount != want {
				t.Fatal("TopK not applied", p, row)
			}
		}
		if p.TopK == 3 && p.MinScore == boundary && *row.KeptCount != 3 {
			t.Fatal("inclusive threshold boundary")
		}
		if p.TopK == 3 && p.MinScore == math.Nextafter(boundary, math.Inf(1)) && *row.KeptCount != 2 {
			t.Fatal("threshold was rounded")
		}
	}
	if h.sdk.searches != 20 {
		t.Fatal("holdout leaked into grid")
	}
	if _, err := e.Calibrate(h.ctx, grid); err != ErrPhase {
		t.Fatal("recalibration allowed")
	}
	chosen := Point{3, .6}
	if err := e.Freeze(chosen); err != nil {
		t.Fatal(err)
	}
	if e.Freeze(Point{5, .5}) != ErrPhase {
		t.Fatal("changed frozen point")
	}
	hold, err := e.Holdout(h.ctx)
	if err != nil || hold.Run.Rows[0].CaseID != "hold-manual" || hold.Run.Config.Point != chosen || hold.Identity != cal.Identity {
		t.Fatal("independent holdout", err)
	}
	if _, err := e.Holdout(h.ctx); err != ErrPhase {
		t.Fatal("holdout consumed twice")
	}
	if _, err := e.Calibrate(h.ctx, grid); err != ErrPhase {
		t.Fatal("tuned after viewing holdout")
	}
	if h.sdk.searches != 21 || h.sdk.upserts != 6 || len(h.model.calls) != 27 {
		t.Fatal("call counts", h.sdk.searches, h.sdk.upserts, len(h.model.calls))
	}
	for i, call := range h.model.calls[6:] {
		want := h.data.Calibration[0].Query
		if i == 20 {
			want = h.data.Holdout[0].Query
		}
		if !reflect.DeepEqual(call, []string{want}) {
			t.Fatal("raw query altered or labels sent", call)
		}
	}
	for _, r := range cal.Runs {
		p := r.Config.Point
		if p.TopK == 3 && p.MinScore == .6 || p.MinScore == .2 {
			raw, _ := json.Marshal(r)
			t.Log("GRID_POINT=" + string(raw))
		}
	}
	raw, _ := json.Marshal(hold)
	t.Log("FROZEN_HOLDOUT=" + string(raw))
	t.Log("MOCK_COUNTS: 6 synthetic documents imported using same EinoAdapter; 20 calibration Search/Embedding calls, 1 frozen holdout call; exact raw query and Context preserved; no public 32-query experiment, no production threshold chosen")
}

func TestExperimentKeepsPermissionAndIntegrityGates(t *testing.T) {
	for _, name := range []string{"unauthenticated", "corrupt_low_score"} {
		t.Run(name, func(t *testing.T) {
			h := newExperimentHarness(t)
			p := access.Principal{UserID: 7}
			if name == "unauthenticated" {
				p.UserID = 0
			} else {
				h.sdk.corruptLow = true
			}
			e := h.experiment(t, p, nil)
			r, err := e.Calibrate(h.ctx, []Point{{10, .8}})
			if err != nil {
				t.Fatal(err)
			}
			run := r.Runs[0]
			requireMetric(t, run.Metrics.ExecutionErrors, 1, 1, 1)
			if run.ExecutionComplete || run.Rows[0].State != "execution_error" || len(run.Rows[0].Evidence) != 0 || e.Freeze(Point{10, .8}) != ErrPhase {
				t.Fatal("gate bypass")
			}
			want := 1
			if name == "unauthenticated" {
				want = 0
			}
			if h.sdk.searches != want {
				t.Fatal("permission gate search count", h.sdk.searches)
			}
			t.Logf("GATE %s: execution_error=true normal_no_match=false searches=%d; failed point cannot be frozen", name, h.sdk.searches)
		})
	}
}

type changingRepo struct {
	indexing.RetrievalRepository
	changed bool
}

func (r *changingRepo) Active(ctx context.Context, s domain.KnowledgeScope) (indexing.ActiveGeneration, error) {
	a, err := r.RetrievalRepository.Active(ctx, s)
	if r.changed {
		a.Version++
	}
	return a, err
}

func TestGenerationFreezeAndDatasetValidation(t *testing.T) {
	h := newExperimentHarness(t)
	repo := &changingRepo{RetrievalRepository: h.repo}
	e := h.experiment(t, access.Principal{UserID: 7}, repo)
	if _, err := e.Calibrate(h.ctx, []Point{{3, .5}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Freeze(Point{3, .5}); err != nil {
		t.Fatal(err)
	}
	repo.changed = true
	hold, err := e.Holdout(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	requireMetric(t, hold.Run.Metrics.ExecutionErrors, 1, 1, 1)
	if h.sdk.searches != 1 {
		t.Fatal("changed generation queried")
	}
	for _, name := range []string{"pending", "duplicate_id", "cross_split_query", "incomplete_claimed_complete", "unknown_source", "invalid_topk", "invalid_score", "duplicate_grid", "profile_mismatch"} {
		t.Run(name, func(t *testing.T) {
			data := freezeData(h.data)
			cfg := h.cfg
			switch name {
			case "pending":
				data.PendingSources = true
			case "duplicate_id":
				data.Holdout[0].CaseID = data.Calibration[0].CaseID
			case "cross_split_query":
				data.Holdout[0].Query = data.Calibration[0].Query
			case "incomplete_claimed_complete":
				delete(data.Calibration[0].Judgments, "F")
			case "unknown_source":
				data.Calibration[0].Judgments["unknown"] = true
			case "profile_mismatch":
				cfg.Model.Profile.ModelRevision = "other-fixed"
			}
			x, err := NewExperiment(cfg, h.repo, indexing.BoundSearchClient{Database: h.sdk.cfg.Database, Client: h.sdk}, h.approval, access.Principal{UserID: 7}, data)
			if name == "invalid_topk" || name == "invalid_score" || name == "duplicate_grid" {
				if err != nil {
					t.Fatal(err)
				}
				grid := []Point{{3, .5}}
				if name == "invalid_topk" {
					grid[0].TopK = 21
				}
				if name == "invalid_score" {
					grid[0].MinScore = math.NaN()
				}
				if name == "duplicate_grid" {
					grid = append(grid, grid[0])
				}
				if _, err := x.Calibrate(h.ctx, grid); err == nil {
					t.Fatal("bad grid accepted")
				}
			} else if err == nil {
				t.Fatal("bad dataset/model accepted")
			}
		})
	}
}
