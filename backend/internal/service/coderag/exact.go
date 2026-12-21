package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	index "ai-eino-interview-agent/internal/service/project/indexing"
	"context"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"math"
	"reflect"
	"sort"
)

// FixtureSearchSDK reads the SAME FixtureIndex used for publication. It has no
// independent record map or preset hit IDs, ANN or network client.
type FixtureSearchSDK struct {
	snapshot Snapshot
	index    *index.FixtureIndex
}

func NewFixtureSearchSDK(s Snapshot, i *index.FixtureIndex) (*FixtureSearchSDK, error) {
	if s.boundary == nil || i == nil || i.Target() != s.build.Target || !s.build.Embedding.Fixture || s.build.Embedding.External {
		return nil, d.ErrRequest
	}
	return &FixtureSearchSDK{s, i}, nil
}

var _ SearchSDK = (*FixtureSearchSDK)(nil)

func (f *FixtureSearchSDK) DescribeCollection(ctx context.Context, c string) (*entity.Collection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := f.snapshot.boundary.registration
	if c != r.Collection {
		return nil, d.ErrIntegrity
	}
	s, err := PrivateSchema(r)
	return &entity.Collection{Name: c, Schema: s}, err
}
func (f *FixtureSearchSDK) DescribeIndex(ctx context.Context, c, field string, _ ...client.IndexOption) ([]entity.Index, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c != f.snapshot.boundary.registration.Collection || field != "vector" {
		return nil, d.ErrIntegrity
	}
	i, _ := entity.NewIndexHNSW(entity.COSINE, 8, 64)
	return []entity.Index{i}, nil // compatibility metadata only; search below is exact
}
func (f *FixtureSearchSDK) Search(ctx context.Context, c string, part []string, expr string, fields []string, vectors []entity.Vector, field string, metric entity.MetricType, k int, _ entity.SearchParam, _ ...client.SearchQueryOptionFunc) ([]client.SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c != f.snapshot.boundary.registration.Collection || len(part) != 0 || expr != filter(f.snapshot.build) || !reflect.DeepEqual(fields, outputFields) || len(vectors) != 1 || field != "vector" || metric != entity.COSINE || k < 1 || k > 12 {
		return nil, d.ErrRequest
	}
	q, ok := vectors[0].(entity.FloatVector)
	if !ok || !p.ValidVector(q, f.snapshot.build.Embedding.Dimension) {
		return nil, d.ErrIntegrity
	}
	// Inspect already filters stored Build.Scope/BuildID/Target BEFORE ranking.
	// Payload corruption within that build is a hard failure, never a scope filter.
	records, err := f.index.Inspect(ctx, f.snapshot.build)
	if err != nil {
		return nil, err
	}
	ranked, err := rankExact(ctx, f.snapshot.build, q, records, k)
	if err != nil {
		return nil, err
	}
	rows := make([]p.VectorRecord, len(ranked))
	scores := make([]float32, len(ranked))
	for i, r := range ranked {
		rows[i] = r.record
		scores[i] = float32(r.score)
	}
	return []client.SearchResult{searchResult(rows, scores)}, nil
}

type rankedVector struct {
	record p.VectorRecord
	score  float64
}

func rankExact(ctx context.Context, b p.IndexBuild, q []float32, records []p.VectorRecord, k int) ([]rankedVector, error) {
	if !p.ValidVector(q, b.Embedding.Dimension) || k < 1 || k > 12 {
		return nil, d.ErrRequest
	}
	out := make([]rankedVector, 0, len(records))
	seen := map[string]bool{}
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validRecord(b, r) || !r.Visible || seen[r.VectorID] {
			return nil, d.ErrIntegrity
		}
		seen[r.VectorID] = true
		score, err := cosine(q, r.Vector)
		if err != nil {
			return nil, err
		}
		out = append(out, rankedVector{r, score})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].record.VectorID < out[j].record.VectorID
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out[:min(k, len(out))], nil
}
func cosine(a, b []float32) (float64, error) {
	if !p.ValidVector(a, len(a)) || !p.ValidVector(b, len(a)) {
		return 0, d.ErrIntegrity
	}
	var dot, aa, bb float64
	for i, x := range a {
		y := float64(b[i])
		z := float64(x)
		dot += z * y
		aa += z * z
		bb += y * y
	}
	value := dot / (math.Sqrt(aa) * math.Sqrt(bb))
	// Valid finite float32 inputs with <=4096 terms cannot overflow float64.
	// Cauchy-Schwarz bounds exact cosine; clamp only roundoff of valid vectors.
	return math.Max(-1, math.Min(1, value)), nil
}
