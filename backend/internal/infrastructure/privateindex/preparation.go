package privateindex

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"fmt"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
	"strconv"
)

func ValidRecord(b p.IndexBuild, r p.VectorRecord) bool {
	return r.OwnerID == strconv.FormatUint(b.Scope.OwnerID, 10) && r.ProjectID == strconv.FormatUint(b.Scope.ProjectID, 10) && r.VersionID == strconv.FormatUint(b.Scope.VersionID, 10) && r.BuildID == b.BuildID && r.ManifestHash == b.ManifestHash && p.Hash(r.ChunkID).Valid() && r.VectorID == p.VectorIdentity(b.BuildID, r.ChunkID) && r.EmbeddingInputHash.Valid() && r.EmbeddingProfile == b.Embedding.Profile() && p.ValidVector(r.Vector, b.Embedding.Dimension)
}
func recordValues(r p.VectorRecord) []string {
	return []string{r.VectorID, r.ChunkID, r.OwnerID, r.ProjectID, r.VersionID, string(r.BuildID), string(r.ManifestHash), string(r.EmbeddingInputHash), r.EmbeddingProfile}
}
func Columns(records []p.VectorRecord, dimension int, includeVector bool) client.ResultSet {
	columns := client.ResultSet{}
	values := make([][]string, len(outputFields))
	for i := range values {
		values[i] = make([]string, len(records))
	}
	vectors := make([][]float32, len(records))
	for i, r := range records {
		for j, v := range recordValues(r) {
			values[j][i] = v
		}
		vectors[i] = append([]float32(nil), r.Vector...)
	}
	for i, name := range outputFields {
		columns = append(columns, entity.NewColumnVarChar(name, values[i]))
	}
	if includeVector {
		columns = append(columns, entity.NewColumnFloatVector("vector", dimension, vectors))
	}
	return columns
}

type SDK interface {
	DescribeCollection(context.Context, string) (*entity.Collection, error)
	Upsert(context.Context, string, string, ...entity.Column) (entity.Column, error)
	Query(context.Context, string, []string, string, []string, ...client.SearchQueryOptionFunc) (client.ResultSet, error)
	Delete(context.Context, string, string, string) error
}

var _ SDK = (client.Client)(nil)

// MilvusPreparation maps the private protocol through an injected SDK only.
// It has no dial/provision/load method, capability receipt or production wiring.
// Deliberately NOT an IndexAdapter: PublishFixtureIndex must never publish a
// real SDK-backed index. A separately reviewed real publisher is still needed.
type MilvusPreparation struct {
	registration Registration
	sdk          SDK
	batch        int
}

func NewMilvusPreparation(r Registration, database string, sdk SDK, batch int) (*MilvusPreparation, error) {
	if !r.Valid() || database != r.Database || sdk == nil || batch < 1 || batch > 64 {
		return nil, d.ErrRequest
	}
	return &MilvusPreparation{r, sdk, batch}, nil
}
func (m *MilvusPreparation) check(ctx context.Context, b p.IndexBuild) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.Target != m.registration.Target || b.Embedding != m.registration.Embedding || !b.Scope.Valid() || !b.BuildID.Valid() || !b.ManifestHash.Valid() {
		return d.ErrIntegrity
	}
	want, _ := PrivateSchema(m.registration)
	got, err := m.sdk.DescribeCollection(ctx, m.registration.Collection)
	if err != nil {
		return backendError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !CompatibleSchema(got, want) {
		return d.ErrIntegrity
	}
	return nil
}

type WriteProgress struct{ BatchesAttempted, BatchesAcknowledged, RecordsAcknowledged int }

func (m *MilvusPreparation) UpsertBuild(ctx context.Context, b p.IndexBuild, records []p.VectorRecord) (progress WriteProgress, err error) {
	if len(records) == 0 || len(records) > 8192 {
		return progress, d.ErrRequest
	}
	if err = m.check(ctx, b); err != nil {
		return
	}
	seen := map[string]bool{}
	for _, r := range records {
		if !ValidRecord(b, r) || seen[r.VectorID] {
			return progress, d.ErrIntegrity
		}
		seen[r.VectorID] = true
	}
	for start := 0; start < len(records); start += m.batch {
		if err = ctx.Err(); err != nil {
			return
		}
		batch := records[start:min(start+m.batch, len(records))]
		progress.BatchesAttempted++
		ack, e := m.sdk.Upsert(ctx, m.registration.Collection, "", Columns(batch, b.Embedding.Dimension, true)...)
		if e != nil {
			return progress, errors.Join(p.ErrIndexTemporary, backendError(ctx, e))
		}
		if ack == nil || ack.Name() != "id" || ack.Type() != entity.FieldTypeVarChar || ack.Len() != len(batch) {
			return progress, p.ErrIndexTemporary
		}
		for i, r := range batch {
			id, e := ack.GetAsString(i)
			if e != nil || id != r.VectorID {
				return progress, p.ErrIndexTemporary
			}
		}
		progress.BatchesAcknowledged++
		progress.RecordsAcknowledged += len(batch)
		if err = ctx.Err(); err != nil {
			return
		}
	}
	return
}
func (m *MilvusPreparation) ReadBuild(ctx context.Context, b p.IndexBuild) ([]p.VectorRecord, error) {
	if err := m.check(ctx, b); err != nil {
		return nil, err
	}
	fields := append(append([]string(nil), outputFields...), "vector")
	columns, err := m.sdk.Query(ctx, m.registration.Collection, nil, filter(b), fields, client.WithLimit(8193), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return nil, backendError(ctx, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return []p.VectorRecord{}, nil
	}
	if len(columns) != len(fields) {
		return nil, d.ErrIntegrity
	}
	byName := map[string]entity.Column{}
	n := -1
	for _, c := range columns {
		if c == nil || byName[c.Name()] != nil {
			return nil, d.ErrIntegrity
		}
		byName[c.Name()] = c
		if n < 0 {
			n = c.Len()
		}
		if c.Len() != n {
			return nil, d.ErrIntegrity
		}
	}
	if n > 8192 {
		return nil, d.ErrIntegrity
	}
	for _, f := range fields {
		c := byName[f]
		if c == nil {
			return nil, d.ErrIntegrity
		}
		if f != "vector" && c.Type() != entity.FieldTypeVarChar {
			return nil, d.ErrIntegrity
		}
	}
	vectors, ok := byName["vector"].(*entity.ColumnFloatVector)
	if !ok || vectors.Dim() != b.Embedding.Dimension {
		return nil, d.ErrIntegrity
	}
	out := make([]p.VectorRecord, 0, n)
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		values := make([]string, len(outputFields))
		for j, name := range outputFields {
			v, e := byName[name].GetAsString(i)
			if e != nil {
				return nil, d.ErrIntegrity
			}
			values[j] = v
		}
		vector := vectors.Data()[i]
		r := p.VectorRecord{VectorID: values[0], ChunkID: values[1], OwnerID: values[2], ProjectID: values[3], VersionID: values[4], BuildID: p.Hash(values[5]), ManifestHash: p.Hash(values[6]), EmbeddingInputHash: p.Hash(values[7]), EmbeddingProfile: values[8], Vector: append([]float32(nil), vector...), Visible: true}
		if !ValidRecord(b, r) || seen[r.VectorID] {
			return nil, d.ErrIntegrity
		}
		seen[r.VectorID] = true
		out = append(out, r)
	}
	return out, nil
}

// Delete all builds for the trusted project. An ack is not permanent physical
// deletion; the existing rescannable cleanup plan remains the future authority.
func (m *MilvusPreparation) DeleteProject(ctx context.Context, owner, project uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if owner == 0 || project == 0 {
		return d.ErrRequest
	}
	want, _ := PrivateSchema(m.registration)
	got, err := m.sdk.DescribeCollection(ctx, m.registration.Collection)
	if err != nil {
		return backendError(ctx, err)
	}
	if !CompatibleSchema(got, want) {
		return d.ErrIntegrity
	}
	expr := fmt.Sprintf(`owner_id == "%s" && project_id == "%s"`, strconv.FormatUint(owner, 10), strconv.FormatUint(project, 10))
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = m.sdk.Delete(ctx, m.registration.Collection, "", expr); err != nil {
		return errors.Join(p.ErrIndexTemporary, backendError(ctx, err))
	}
	return ctx.Err()
}
