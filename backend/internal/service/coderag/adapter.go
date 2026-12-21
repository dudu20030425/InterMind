package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	"context"
	"errors"
	"fmt"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"math"
	"strconv"
	"time"
)

type SearchSDK interface {
	DescribeCollection(context.Context, string) (*entity.Collection, error)
	DescribeIndex(context.Context, string, string, ...client.IndexOption) ([]entity.Index, error)
	Search(context.Context, string, []string, string, []string, []entity.Vector, string, entity.MetricType, int, entity.SearchParam, ...client.SearchQueryOptionFunc) ([]client.SearchResult, error)
}

var _ SearchSDK = (client.Client)(nil)

type BoundClient struct {
	Database string
	Client   SearchSDK
}
type Adapter struct {
	boundary *Boundary
	sdk      SearchSDK
	timeout  time.Duration
}

// NewFixtureAdapter accepts only the explicit offline boundary. Production
// construction remains unavailable until real capability validation is approved.
func NewFixtureAdapter(b *Boundary, c BoundClient, timeout time.Duration) (*Adapter, error) {
	if b == nil || b.production != nil || !b.registration.Target.Fixture || c.Client == nil || c.Database != b.registration.Database || timeout <= 0 || timeout > time.Minute {
		return nil, d.ErrRequest
	}
	return &Adapter{b, c.Client, timeout}, nil
}

func NewLocalProductionAdapter(b *Boundary, timeout time.Duration) (*Adapter, error) {
	if b == nil || b.production == nil || timeout <= 0 || timeout > time.Minute {
		return nil, d.ErrRequest
	}
	if err := b.production.CheckUse(b.registration.Target, b.registration.Embedding, true); err != nil {
		return nil, err
	}
	return &Adapter{boundary: b, timeout: timeout}, nil
}

var outputFields = []string{"id", "chunk_id", "owner_id", "project_id", "project_version_id", "build_id", "manifest_hash", "embedding_input_hash", "embedding_profile"}

type Candidate struct {
	VectorID, ChunkID string
	Location          p.SourceLocation
	Source            []byte
	Score             float32 // COSINE similarity, never confidence in a claim.
}
type Candidates struct {
	Status d.Status
	Hits   []Candidate
}

func filter(b p.IndexBuild) string {
	return fmt.Sprintf(`owner_id == "%s" && project_id == "%s" && project_version_id == "%s" && build_id == "%s"`, strconv.FormatUint(b.Scope.OwnerID, 10), strconv.FormatUint(b.Scope.ProjectID, 10), strconv.FormatUint(b.Scope.VersionID, 10), b.BuildID)
}

// SearchVector is the raw, verified vector-lane foundation, not CodeSearchRequest
// execution or final evidence assembly. Caller supplies an already-generated
// vector. No query embedding, retries or reranking are performed here.
func (a *Adapter) SearchVector(ctx context.Context, s Snapshot, vector []float32, topK int) (Candidates, error) {
	return a.searchVector(ctx, s, vector, topK, nil)
}

// onSearch counts SDK Search entries, excluding schema checks and DB reads.
func (a *Adapter) searchVector(ctx context.Context, s Snapshot, vector []float32, topK int, onSearch func()) (Candidates, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Candidates{}, err
	}
	if s.boundary != a.boundary {
		return Candidates{}, d.ErrAuthorization
	}
	if !p.ValidVector(vector, s.build.Embedding.Dimension) || topK < 1 || topK > d.DefaultSearchBudget().VectorHits {
		return Candidates{}, d.ErrRequest
	}
	if err := s.recheck(ctx); err != nil {
		return Candidates{}, err
	}
	var results []client.SearchResult
	var err error
	if a.boundary.production == nil {
		r := a.boundary.registration
		want, _ := PrivateSchema(r)
		collection, err := a.sdk.DescribeCollection(ctx, r.Collection)
		if err != nil {
			return Candidates{}, sdkError(ctx, err)
		}
		if !CompatibleSchema(collection, want) {
			return Candidates{}, d.ErrIntegrity
		}
		indexes, err := a.sdk.DescribeIndex(ctx, r.Collection, "vector")
		if err != nil {
			return Candidates{}, sdkError(ctx, err)
		}
		if len(indexes) != 1 || indexes[0] == nil || indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
			return Candidates{}, d.ErrIntegrity
		}
		if err = ctx.Err(); err != nil {
			return Candidates{}, err
		}
		param, _ := entity.NewIndexHNSWSearchParam(64)
		if onSearch != nil {
			onSearch()
		}
		results, err = a.sdk.Search(ctx, r.Collection, nil, filter(s.build), append([]string(nil), outputFields...), []entity.Vector{entity.FloatVector(append([]float32(nil), vector...))}, "vector", entity.COSINE, topK, param, client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	} else {
		if onSearch != nil {
			onSearch()
		}
		results, err = a.boundary.production.SearchBuild(ctx, s.build, vector, topK)
	}
	if err != nil {
		return Candidates{}, sdkError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return Candidates{}, err
	}
	if len(results) != 1 {
		return Candidates{}, d.ErrIntegrity
	}
	result := results[0]
	if result.Err != nil {
		return Candidates{}, d.ErrExecution
	}
	if result.ResultCount < 0 || result.ResultCount > topK || len(result.Scores) != result.ResultCount {
		return Candidates{}, d.ErrIntegrity
	}
	if result.ResultCount > 0 && (result.IDs == nil || result.IDs.Type() != entity.FieldTypeVarChar || result.IDs.Len() != result.ResultCount) {
		return Candidates{}, d.ErrIntegrity
	}
	hits := make([]Candidate, 0, result.ResultCount)
	seen := map[string]bool{}
	for i := 0; i < result.ResultCount; i++ {
		values := map[string]string{}
		for _, field := range outputFields {
			column := result.Fields.GetColumn(field)
			if column == nil || column.Type() != entity.FieldTypeVarChar || column.Len() != result.ResultCount {
				return Candidates{}, d.ErrIntegrity
			}
			value, e := column.GetAsString(i)
			if e != nil {
				return Candidates{}, d.ErrIntegrity
			}
			values[field] = value
		}
		id, e := result.IDs.GetAsString(i)
		if e != nil || id != values["id"] || seen[id] {
			return Candidates{}, d.ErrIntegrity
		}
		seen[id] = true
		record := p.VectorRecord{VectorID: id, ChunkID: values["chunk_id"], OwnerID: values["owner_id"], ProjectID: values["project_id"], VersionID: values["project_version_id"], BuildID: p.Hash(values["build_id"]), ManifestHash: p.Hash(values["manifest_hash"]), EmbeddingInputHash: p.Hash(values["embedding_input_hash"]), EmbeddingProfile: values["embedding_profile"]}
		score := result.Scores[i]
		if math.IsNaN(float64(score)) || math.IsInf(float64(score), 0) || score < -1 || score > 1 {
			return Candidates{}, d.ErrIntegrity
		}
		hit, e := s.verify(ctx, record)
		if e != nil {
			return Candidates{}, e
		}
		hit.Score = score
		hits = append(hits, hit)
	}
	if err = s.recheck(ctx); err != nil {
		return Candidates{}, err
	}
	status := d.Found
	if len(hits) == 0 {
		status = d.NoMatch
	}
	return Candidates{status, hits}, nil
}
func sdkError(ctx context.Context, raw error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(raw, p.ErrIndexIntegrity) {
		return d.ErrIntegrity
	}
	if errors.Is(raw, p.ErrProductionIndexDisabled) {
		return errors.Join(d.ErrAuthorization, p.ErrProductionIndexDisabled)
	}
	for _, kind := range []error{context.Canceled, context.DeadlineExceeded, d.ErrIntegrity, d.ErrRequest} {
		if errors.Is(raw, kind) {
			return kind
		}
	}
	return d.ErrExecution
}
func (s Snapshot) verify(ctx context.Context, r p.VectorRecord) (Candidate, error) {
	b := s.build
	if r.OwnerID != strconv.FormatUint(b.Scope.OwnerID, 10) || r.ProjectID != strconv.FormatUint(b.Scope.ProjectID, 10) || r.VersionID != strconv.FormatUint(b.Scope.VersionID, 10) || r.BuildID != b.BuildID || !p.Hash(r.ChunkID).Valid() || r.VectorID != p.VectorIdentity(b.BuildID, r.ChunkID) || r.ManifestHash != b.ManifestHash || r.EmbeddingProfile != b.Embedding.Profile() || !r.EmbeddingInputHash.Valid() {
		return Candidate{}, d.ErrIntegrity
	}
	c, err := s.boundary.repository.GetChunk(ctx, b.Scope, r.ChunkID)
	if err != nil {
		return Candidate{}, hitReadError(err)
	}
	loc, raw, err := s.boundary.repository.ReadReadyChunkSource(ctx, b.Scope, r.ChunkID)
	if err != nil {
		return Candidate{}, hitReadError(err)
	}
	if c.ChunkID != r.ChunkID || c.VersionID != b.Scope.VersionID || !c.Indexable || c.IndexState != p.Indexed || c.SplitterVersion != b.SplitterProfile || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != r.EmbeddingInputHash || c.ContentHash != r.EmbeddingInputHash || p.HashBytes(raw) != c.ContentHash || loc.VersionID != b.Scope.VersionID || loc.FileID != c.FileID || loc.ByteSpan != c.ByteSpan || loc.ContentHash != c.ContentHash || c.ChunkID != p.ChunkIdentity(b.Scope, loc.Path, c.ByteSpan, c.ContentHash, c.SplitterVersion) {
		return Candidate{}, d.ErrIntegrity
	}
	return Candidate{VectorID: r.VectorID, ChunkID: r.ChunkID, Location: loc, Source: append([]byte(nil), raw...)}, nil
}
func hitReadError(err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		return d.ErrIntegrity
	}
	return readError(err)
}
