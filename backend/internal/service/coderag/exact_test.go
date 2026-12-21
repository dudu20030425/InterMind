package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"context"
	"errors"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"math"
	"testing"
)

func mathRecord(b p.IndexBuild, label string, v []float32) p.VectorRecord {
	chunk := string(p.HashBytes([]byte(label)))
	return p.VectorRecord{VectorID: p.VectorIdentity(b.BuildID, chunk), ChunkID: chunk, OwnerID: "18446744073709551615", ProjectID: "2", VersionID: "3", BuildID: b.BuildID, ManifestHash: b.ManifestHash, EmbeddingInputHash: p.HashBytes([]byte(label)), EmbeddingProfile: b.Embedding.Profile(), Vector: v, Visible: true}
}
func TestExactCosineMathAndTopK(t *testing.T) {
	_, _, snap, _, _, _ := setup(t)
	b := snap.build
	data := []struct {
		label string
		v     []float32
		score float64
	}{{"same", []float32{3, 0, 0, 0}, 1}, {"tie", []float32{9, 0, 0, 0}, 1}, {"positive", []float32{3, 4, 0, 0}, 0.6}, {"zero", []float32{0, 2, 0, 0}, 0}, {"negative", []float32{-3, 4, 0, 0}, -0.6}, {"opposite", []float32{-2, 0, 0, 0}, -1}}
	records := []p.VectorRecord{}
	expected := map[string]float64{}
	for _, x := range data {
		r := mathRecord(b, x.label, x.v)
		records = append(records, r)
		expected[r.VectorID] = x.score
	}
	ranked, e := rankExact(context.Background(), b, []float32{2, 0, 0, 0}, records, 12)
	if e != nil || len(ranked) != 6 {
		t.Fatal(ranked, e)
	}
	for i, r := range ranked {
		if math.Abs(r.score-expected[r.record.VectorID]) > 1e-12 {
			t.Fatal(r)
		}
		if i > 0 && (ranked[i-1].score < r.score || ranked[i-1].score == r.score && ranked[i-1].record.VectorID > r.record.VectorID) {
			t.Fatal("sort")
		}
	}
	top, e := rankExact(context.Background(), b, []float32{2, 0, 0, 0}, records, 2)
	if e != nil || len(top) != 2 || top[0].record.VectorID != ranked[0].record.VectorID || top[1].record.VectorID != ranked[1].record.VectorID {
		t.Fatal(top, e)
	}
	// Non-axis vectors can round slightly beyond +/-1 in float64; valid bounds stay valid.
	for _, v := range [][]float32{{1, 2, 3, 4}, {math.MaxFloat32, 1, 0, 0}, {math.SmallestNonzeroFloat32, 0, 0, 0}} {
		score, e := cosine(v, v)
		if e != nil || math.Abs(score-1) > 1e-12 {
			t.Fatal(score, e)
		}
	}
	t.Logf("actual scores sorted: %v", []float64{ranked[0].score, ranked[1].score, ranked[2].score, ranked[3].score, ranked[4].score, ranked[5].score})
	for _, v := range [][]float32{{0, 0, 0, 0}, {1, 2}, {float32(math.NaN()), 0, 0, 0}, {float32(math.Inf(1)), 0, 0, 0}} {
		if _, e := cosine([]float32{1, 0, 0, 0}, v); !errors.Is(e, d.ErrIntegrity) {
			t.Fatal(v, e)
		}
	}
}
func TestFixtureInspectFiltersBeforeExactTopK(t *testing.T) {
	_, _, snap, _, _, _ := setup(t)
	b := snap.build
	idx := index.NewFixtureIndex(b.Target.Name)
	legal := mathRecord(b, "legal", []float32{1, 1, 0, 0})
	if e := idx.Upsert(context.Background(), b, []p.VectorRecord{legal}); e != nil {
		t.Fatal(e)
	}
	for _, field := range []string{"owner", "project", "version", "build"} {
		wrong := b
		switch field {
		case "owner":
			wrong.Scope.OwnerID--
		case "project":
			wrong.Scope.ProjectID++
		case "version":
			wrong.Scope.VersionID++
		case "build":
			wrong.BuildID = p.HashBytes([]byte("unpublished"))
		}
		r := mathRecord(wrong, field, []float32{1, 0, 0, 0})
		if e := idx.Upsert(context.Background(), wrong, []p.VectorRecord{r}); e != nil {
			t.Fatal(e)
		}
	}
	sdk, e := NewFixtureSearchSDK(snap, idx)
	if e != nil {
		t.Fatal(e)
	}
	param, _ := entity.NewIndexHNSWSearchParam(64)
	out, e := sdk.Search(context.Background(), snap.boundary.registration.Collection, nil, filter(b), outputFields, []entity.Vector{entity.FloatVector{1, 0, 0, 0}}, "vector", entity.COSINE, 1, param, client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if e != nil || len(out) != 1 || out[0].ResultCount != 1 {
		t.Fatal(out, e)
	}
	id, _ := out[0].IDs.GetAsString(0)
	if id != legal.VectorID || math.Abs(float64(out[0].Scores[0])-1/math.Sqrt(2)) > 1e-6 {
		t.Fatal(id, out[0].Scores)
	}
	inspected, e := idx.Inspect(context.Background(), b)
	if e != nil || len(inspected) != 1 {
		t.Fatal(inspected, e)
	}
	// Same stored build with corrupt payload must fail; not silently drop bad rows.
	legal.OwnerID = "9"
	idx.Upsert(context.Background(), b, []p.VectorRecord{legal})
	if _, e = sdk.Search(context.Background(), snap.boundary.registration.Collection, nil, filter(b), outputFields, []entity.Vector{entity.FloatVector{1, 0, 0, 0}}, "vector", entity.COSINE, 1, param); !errors.Is(e, d.ErrIntegrity) {
		t.Fatal(e)
	}
	idx.DeleteProject(context.Background(), b.Scope.OwnerID, b.Scope.ProjectID)
	if rows, e := idx.Inspect(context.Background(), b); e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	empty := index.NewFixtureIndex(b.Target.Name)
	sdk, _ = NewFixtureSearchSDK(snap, empty)
	out, e = sdk.Search(context.Background(), snap.boundary.registration.Collection, nil, filter(b), outputFields, []entity.Vector{entity.FloatVector{1, 0, 0, 0}}, "vector", entity.COSINE, 1, param)
	if e != nil || out[0].ResultCount != 0 {
		t.Fatal(out, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = sdk.Search(ctx, "", nil, "", nil, nil, "", entity.COSINE, 1, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
