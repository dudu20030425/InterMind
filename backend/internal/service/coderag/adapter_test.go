package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"context"
	"errors"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

type readFixture struct {
	build      p.IndexBuild
	version    p.ProjectVersion
	chunk      p.Chunk
	loc        p.SourceLocation
	raw        []byte
	err        error
	production int
}

func (f *readFixture) GetReadyVersion(ctx context.Context, s p.Scope) (p.ProjectVersion, error) {
	if ctx.Err() != nil {
		return p.ProjectVersion{}, ctx.Err()
	}
	if f.err != nil {
		return p.ProjectVersion{}, f.err
	}
	if s != f.build.Scope {
		return p.ProjectVersion{}, repo.ErrNotFound
	}
	return f.version, nil
}
func (f *readFixture) ResolveFixtureIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	_, e := f.GetReadyVersion(ctx, s)
	return f.build, e
}
func (f *readFixture) ResolveProductionIndex(context.Context, p.Scope) (p.IndexBuild, error) {
	f.production++
	return p.IndexBuild{}, p.ErrProductionIndexDisabled
}
func (f *readFixture) GetChunk(context.Context, p.Scope, string) (p.Chunk, error) {
	return f.chunk, nil
}
func (f *readFixture) ReadReadyChunkSource(context.Context, p.Scope, string) (p.SourceLocation, []byte, error) {
	return f.loc, f.raw, nil
}

type spySDK struct {
	registration     Registration
	result           []client.SearchResult
	err              error
	hook             func(context.Context)
	collection, expr string
	fields           []string
	vectors          []entity.Vector
	topK, calls      int
	badSchema        bool
}

func (s *spySDK) DescribeCollection(context.Context, string) (*entity.Collection, error) {
	schema, _ := PrivateSchema(s.registration)
	if s.badSchema {
		schema.EnableDynamicField = true
	}
	return &entity.Collection{Name: s.registration.Collection, Schema: schema}, nil
}
func (s *spySDK) DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error) {
	i, _ := entity.NewIndexHNSW(entity.COSINE, 8, 64)
	return []entity.Index{i}, nil
}
func (s *spySDK) Search(ctx context.Context, c string, part []string, expr string, fields []string, v []entity.Vector, field string, metric entity.MetricType, k int, param entity.SearchParam, opts ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	s.calls++
	s.collection = c
	s.expr = expr
	s.fields = fields
	s.vectors = v
	s.topK = k
	if part != nil || field != "vector" || metric != entity.COSINE || len(opts) != 1 {
		return nil, errors.New("bad SDK parameters")
	}
	if s.hook != nil {
		s.hook(ctx)
	}
	return s.result, s.err
}
func setup(t *testing.T) (*readFixture, *Boundary, Snapshot, *spySDK, *Adapter, p.VectorRecord) {
	t.Helper()
	spec := index.NewFixtureEmbedding(4).Spec()
	scope := p.Scope{OwnerID: math.MaxUint64, ProjectID: 2, VersionID: 3}
	hash := p.HashBytes([]byte("manifest"))
	profile := spec.Profile()
	build := p.IndexBuild{Scope: scope, BuildID: p.HashBytes([]byte("published")), ManifestHash: hash, Embedding: spec, Target: p.IndexTarget{Name: "fixture", Fixture: true}, SplitterProfile: "split-v1"}
	raw := []byte("package sample\r\n")
	content := p.HashBytes(raw)
	span := p.ByteSpan{EndByte: uint64(len(raw))}
	chunkID := p.ChunkIdentity(scope, "a.go", span, content, build.SplitterProfile)
	f := &readFixture{build: build, version: p.ProjectVersion{VersionID: 3, ProjectID: 2, Status: p.Ready, ManifestHash: &hash, EmbeddingProfile: &profile}, chunk: p.Chunk{ChunkID: chunkID, VersionID: 3, FileID: 4, ByteSpan: span, ContentHash: content, EmbeddingInputHash: &content, Indexable: true, IndexState: p.Indexed, SplitterVersion: build.SplitterProfile}, raw: raw, loc: p.SourceLocation{Locator: p.Locator{VersionID: 3, FileID: 4, Path: "a.go", ByteSpan: span, ContentHash: content}, StartLine: 1, EndLine: 1}}
	registration := Registration{Target: build.Target, Embedding: spec, Database: "private_test", Collection: "private_code_fixture"}
	b, e := NewFixtureBoundary(f, scope.OwnerID, registration)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := b.PrepareFixture(context.Background(), 2, 3)
	if e != nil {
		t.Fatal(e)
	}
	record := p.VectorRecord{VectorID: p.VectorIdentity(build.BuildID, chunkID), ChunkID: chunkID, OwnerID: "18446744073709551615", ProjectID: "2", VersionID: "3", BuildID: build.BuildID, ManifestHash: hash, EmbeddingInputHash: content, EmbeddingProfile: profile}
	spy := &spySDK{registration: registration}
	spy.result = rows(record)
	adapter, e := NewFixtureAdapter(b, BoundClient{registration.Database, spy}, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	return f, b, snap, spy, adapter, record
}
func rows(r p.VectorRecord) []client.SearchResult {
	values := []string{r.VectorID, r.ChunkID, r.OwnerID, r.ProjectID, r.VersionID, string(r.BuildID), string(r.ManifestHash), string(r.EmbeddingInputHash), r.EmbeddingProfile}
	fields := client.ResultSet{}
	for i, k := range outputFields {
		fields = append(fields, entity.NewColumnVarChar(k, []string{values[i]}))
	}
	return []client.SearchResult{{ResultCount: 1, IDs: entity.NewColumnVarChar("id", []string{r.VectorID}), Fields: fields, Scores: []float32{0.8}}}
}
func TestSDKSearchAndVerifiedSource(t *testing.T) {
	f, _, snap, spy, a, _ := setup(t)
	v := []float32{1, 0, 0, 0}
	out, e := a.SearchVector(context.Background(), snap, v, 12)
	if e != nil || out.Status != d.Found || len(out.Hits) != 1 || string(out.Hits[0].Source) != string(f.raw) {
		t.Fatal(out, e)
	}
	want := `owner_id == "18446744073709551615" && project_id == "2" && project_version_id == "3" && build_id == "` + string(f.build.BuildID) + `"`
	if spy.expr != want || spy.collection != "private_code_fixture" || spy.topK != 12 || !reflect.DeepEqual(spy.fields, outputFields) || len(spy.vectors) != 1 || !reflect.DeepEqual(spy.vectors[0], entity.FloatVector(v)) {
		t.Fatal("SDK call mismatch", spy)
	}
	t.Logf("SDK Search collection=%s expr=%s dimension=4 topK=%d fields=%v", spy.collection, spy.expr, spy.topK, spy.fields)
	if f.version.ExternalModelConsent {
		t.Fatal("fixture should allow consent=false")
	}
}
func TestRejectForeignAndCorruptHits(t *testing.T) {
	mutations := map[string]func(*p.VectorRecord){"owner": func(r *p.VectorRecord) { r.OwnerID = "1" }, "project": func(r *p.VectorRecord) { r.ProjectID = "4" }, "version": func(r *p.VectorRecord) { r.VersionID = "5" }, "unpublished_build": func(r *p.VectorRecord) { r.BuildID = p.HashBytes([]byte("unpublished")) }, "vector_id": func(r *p.VectorRecord) { r.VectorID = string(p.HashBytes([]byte("wrong"))) }, "chunk_id": func(r *p.VectorRecord) { r.ChunkID = string(p.HashBytes([]byte("wrong"))) }, "manifest": func(r *p.VectorRecord) { r.ManifestHash = p.HashBytes([]byte("wrong")) }, "profile": func(r *p.VectorRecord) { r.EmbeddingProfile = "wrong" }, "input_hash": func(r *p.VectorRecord) { r.EmbeddingInputHash = p.HashBytes([]byte("wrong")) }, "noncanonical_owner": func(r *p.VectorRecord) { r.OwnerID = "018446744073709551615" }}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			_, _, snap, spy, a, r := setup(t)
			mutate(&r)
			spy.result = rows(r)
			out, e := a.SearchVector(context.Background(), snap, []float32{1, 0, 0, 0}, 12)
			if !errors.Is(e, d.ErrIntegrity) || out.Status != "" || len(out.Hits) != 0 {
				t.Fatal(out, e)
			}
		})
	}
	for _, name := range []string{"source", "chunk", "chunk_hash", "location", "deleted_during_search"} {
		t.Run(name, func(t *testing.T) {
			f, _, snap, spy, a, _ := setup(t)
			switch name {
			case "source":
				f.raw = []byte("corrupt")
			case "chunk":
				f.chunk.ChunkID = "wrong"
			case "chunk_hash":
				f.chunk.ContentHash = p.HashBytes([]byte("wrong"))
			case "location":
				f.loc.Path = "other.go"
			case "deleted_during_search":
				spy.hook = func(context.Context) { f.err = repo.ErrNotFound }
			}
			out, e := a.SearchVector(context.Background(), snap, []float32{1, 0, 0, 0}, 12)
			if e == nil || out.Status != "" || len(out.Hits) != 0 {
				t.Fatal(out, e)
			}
		})
	}
}
func TestSnapshotRegistrationAndGates(t *testing.T) {
	for _, field := range []string{"manifest", "profile", "target", "embedding", "build", "scope", "not_ready", "deleted"} {
		t.Run(field, func(t *testing.T) {
			f, b, _, _, _, _ := setup(t)
			switch field {
			case "manifest":
				h := p.HashBytes([]byte("wrong"))
				f.version.ManifestHash = &h
			case "profile":
				s := "wrong"
				f.version.EmbeddingProfile = &s
			case "target":
				f.build.Target.Name = "other"
			case "embedding":
				f.build.Embedding.Dimension++
			case "build":
				f.build.BuildID = ""
			case "scope":
				f.build.Scope.ProjectID++
			case "not_ready":
				f.version.Status = p.Processing
			case "deleted":
				now := time.Now()
				f.version.DeletedAt = &now
			}
			if _, e := b.PrepareFixture(context.Background(), 2, 3); e == nil {
				t.Fatal("accepted corrupt snapshot")
			}
		})
	}
	f, b, _, _, _, _ := setup(t)
	for _, ids := range [][2]uint64{{9, 3}, {2, 9}} {
		if _, e := b.PrepareFixture(context.Background(), ids[0], ids[1]); !errors.Is(e, d.ErrAuthorization) {
			t.Fatal(e)
		}
	}
	if _, e := b.PrepareProduction(context.Background(), 2, 3); !errors.Is(e, p.ErrProductionIndexDisabled) || f.production != 1 {
		t.Fatal(e)
	}
	r := b.registration
	r.Embedding.External = true
	if _, e := NewFixtureBoundary(f, 1, r); !errors.Is(e, p.ErrEmbeddingConsent) {
		t.Fatal(e)
	}
	if _, e := NewFixtureBoundary(f, 0, b.registration); !errors.Is(e, d.ErrAuthorization) {
		t.Fatal(e)
	}
}
func TestEmptyFailureCancellationAndShape(t *testing.T) {
	for _, mode := range []string{"empty", "sdk_failure", "result_failure", "cancel", "timeout", "bad_shape", "bad_schema", "bad_vector", "bad_topk"} {
		t.Run(mode, func(t *testing.T) {
			_, _, snap, spy, a, _ := setup(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			vector := []float32{1, 0, 0, 0}
			k := 12
			switch mode {
			case "empty":
				spy.result = []client.SearchResult{{}}
			case "sdk_failure":
				spy.err = errors.New("remote failure")
			case "result_failure":
				spy.result[0].Err = errors.New("query failure")
			case "cancel":
				spy.hook = func(context.Context) { cancel() }
			case "timeout":
				spy.hook = func(ctx context.Context) { <-ctx.Done() }
				a.timeout = time.Millisecond
			case "bad_shape":
				spy.result[0].ResultCount = 2
			case "bad_schema":
				spy.badSchema = true
			case "bad_vector":
				vector = vector[:3]
			case "bad_topk":
				k = 13
			}
			out, e := a.SearchVector(ctx, snap, vector, k)
			if mode == "empty" {
				if e != nil || out.Status != d.NoMatch {
					t.Fatal(out, e)
				}
				return
			}
			if e == nil || out.Status != "" {
				t.Fatal(out, e)
			}
			if mode == "cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if mode == "timeout" && !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal(e)
			}
			if strings.HasPrefix(mode, "bad_") && (mode == "bad_vector" || mode == "bad_topk") && spy.calls != 0 {
				t.Fatal("invalid request reached SDK")
			}
		})
	}
}
func TestPrivateSchemaCompatibility(t *testing.T) {
	_, b, _, _, _, _ := setup(t)
	want, e := PrivateSchema(b.registration)
	if e != nil || len(want.Fields) != 10 || len(b.registration.Embedding.Profile()) != 85 {
		t.Fatal(want, e)
	}
	for _, field := range []string{"valid", "dynamic", "dimension", "owner_length", "primary", "description", "duplicate"} {
		t.Run(field, func(t *testing.T) {
			s, _ := PrivateSchema(b.registration)
			switch field {
			case "dynamic":
				s.EnableDynamicField = true
			case "dimension":
				s.Fields[9].TypeParams["dim"] = "8"
			case "owner_length":
				s.Fields[2].TypeParams["max_length"] = "19"
			case "primary":
				s.Fields[0].AutoID = true
			case "description":
				s.Description = "wrong"
			case "duplicate":
				s.Fields[1] = s.Fields[0]
			}
			if CompatibleSchema(&entity.Collection{Name: b.registration.Collection, Schema: s}, want) != (field == "valid") {
				t.Fatal("schema compatibility", field)
			}
		})
	}
}
