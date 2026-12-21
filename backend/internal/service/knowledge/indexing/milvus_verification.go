package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"sort"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

// A backend is fixed to one independently owned Generation Collection. Count
// equality is not an atomic snapshot and cannot detect equal-size concurrent
// replacements. No external writer may modify the collection during Snapshot.
type MilvusVerificationBackend struct {
	client *MilvusSnapshotClient
	config ImportConfig
}

var _ VerificationBackend = (*MilvusVerificationBackend)(nil)

func NewMilvusVerificationBackend(cfg ImportConfig, c *MilvusSnapshotClient) (*MilvusVerificationBackend, error) {
	if cfg.BatchSize == 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if !validConfig(cfg) || c == nil || nilValue(c.sdk) || c.database != cfg.Database {
		return nil, ErrConfig
	}
	cfg.ApprovedDocument.TechnicalApplicability.Versions = append([]string(nil), cfg.ApprovedDocument.TechnicalApplicability.Versions...)
	return &MilvusVerificationBackend{client: c, config: cfg}, nil
}

func (b *MilvusVerificationBackend) Snapshot(ctx context.Context, target VerificationTarget) (StorageSnapshot, error) {
	var zero StorageSnapshot
	if err := snapshotContext(ctx); err != nil {
		return zero, err
	}
	if b == nil || b.client == nil || nilValue(b.client.sdk) || target.Scope != b.config.Scope || target.Database != b.config.Database || target.Collection != b.config.Collection || target.Profile != b.config.Profile || target.Profile.Validate() != nil {
		return zero, ErrConfig
	}
	c := b.client
	if err := c.sdk.Flush(ctx, target.Collection, false); err != nil {
		return zero, safeError(ErrVerification, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	if err := (milvusAdapter{client: c.sdk, config: b.config}).checkSchema(ctx); err != nil {
		return zero, err
	}
	state, err := c.sdk.GetLoadState(ctx, target.Collection, nil)
	if err != nil {
		return zero, safeError(ErrVerification, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	if state != entity.LoadStateLoaded {
		return zero, ErrNotReady
	}
	n0, err := c.count(ctx, target.Collection)
	if err != nil {
		return zero, err
	}
	ids, err := c.ids(ctx, target.Collection, n0)
	if err != nil {
		return zero, err
	}
	rows := make([]StoredRecord, 0, n0)
	seen := map[string]bool{}
	budget := snapshotMemoryBudget{documents: map[string]snapshotDocumentBytes{}}
	for start := 0; start < len(ids); start += MaxBatchSize {
		batch := ids[start:min(start+MaxBatchSize, len(ids))]
		rs, err := c.query(ctx, target.Collection, snapshotExpr(batch), []string{"id", "content", "metadata", "vector"}, len(batch)+1)
		if err != nil {
			return zero, err
		}
		part, err := parseSnapshotRows(rs, batch, target.Profile.Dimension)
		if err != nil {
			return zero, err
		}
		for _, r := range part {
			id := string(r.ChunkID)
			if seen[id] {
				return zero, ErrVerification
			}
			seen[id] = true
			if err := budget.add(r); err != nil {
				return zero, err
			}
			rows = append(rows, r)
		}
	}
	n1, err := c.count(ctx, target.Collection)
	if err != nil {
		return zero, err
	}
	if n0 != n1 || len(rows) != n0 || len(seen) != len(ids) {
		return zero, ErrVerification
	}
	for _, id := range ids {
		if !seen[id] {
			return zero, ErrVerification
		}
	}
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ChunkID < rows[j].ChunkID })
	// parseSnapshotRows already made independent copies at the SDK handoff.
	// Return those owned records; do not duplicate an entire bounded snapshot
	// solely to repeat the same ownership boundary after sorting.
	if err := contextError(ctx); err != nil {
		return zero, err
	}
	return StorageSnapshot{Database: target.Database, Collection: target.Collection, Complete: true, Records: rows}, nil
}

type snapshotDocumentBytes struct{ metadata, vector, content, total int64 }
type snapshotMemoryBudget struct {
	total     int64
	documents map[string]snapshotDocumentBytes
}

// Reuse frozen-plan per-document limits and the generation payload limit.
// One bounded batch and a capped 4 MiB transport response are additional
// working storage. These payload bounds are not a claim about process RSS.
func (b *snapshotMemoryBudget) add(r StoredRecord) error {
	md, err := parseRetrievalMetadata(r.Metadata)
	if err != nil {
		return ErrVerification
	}
	id := string(md.Document.DocumentID)
	d := b.documents[id]
	d.metadata += int64(len(r.Metadata))
	d.vector += int64(len(r.Vector) * 4)
	d.content += int64(len(r.Content))
	size := int64(len(r.ChunkID) + len(r.Content) + len(r.Metadata) + len(r.Vector)*4)
	d.total += size
	b.total += size
	if _, ok := b.documents[id]; !ok && len(b.documents) >= MaxGenerationDocuments {
		return ErrResourceLimit
	}
	if d.metadata > MaxAllMetadataBytes || d.vector > MaxVectorBytes || d.content > 1<<20 || d.total > MaxRecordBytes || b.total > MaxGenerationPlanBytes {
		return ErrResourceLimit
	}
	b.documents[id] = d
	return nil
}

func parseSnapshotRows(rs client.ResultSet, ids []string, dimension int) ([]StoredRecord, error) {
	if len(rs) != 4 || len(ids) == 0 || len(ids) > MaxBatchSize {
		return nil, ErrVerification
	}
	cols := map[string]entity.Column{}
	for _, col := range rs {
		if nilValue(col) || col.Len() != len(ids) || cols[col.Name()] != nil {
			return nil, ErrVerification
		}
		cols[col.Name()] = col
	}
	for name, kind := range map[string]entity.FieldType{"id": entity.FieldTypeVarChar, "content": entity.FieldTypeVarChar, "metadata": entity.FieldTypeJSON, "vector": entity.FieldTypeFloatVector} {
		if nilValue(cols[name]) || cols[name].Type() != kind {
			return nil, ErrVerification
		}
	}
	md, ok := cols["metadata"].(*entity.ColumnJSONBytes)
	if !ok || md.IsDynamic() {
		return nil, ErrVerification
	}
	vec, ok := cols["vector"].(*entity.ColumnFloatVector)
	if !ok || vec.Dim() != dimension {
		return nil, ErrVerification
	}
	want := map[string]bool{}
	for _, id := range ids {
		if !digestID(id) || want[id] {
			return nil, ErrVerification
		}
		want[id] = true
	}
	rows := make([]StoredRecord, 0, len(ids))
	for i := range ids {
		id, err := cols["id"].GetAsString(i)
		if err != nil || !want[id] || !digestID(id) {
			return nil, ErrVerification
		}
		delete(want, id)
		content, err := cols["content"].GetAsString(i)
		if err != nil || !validText(content, 4096) {
			return nil, ErrVerification
		}
		raw, err := md.ValueByIdx(i)
		if err != nil {
			return nil, ErrVerification
		}
		if _, err := parseRetrievalMetadata(raw); err != nil {
			return nil, ErrVerification
		}
		v, err := vec.Get(i)
		if err != nil {
			return nil, ErrVerification
		}
		floats, ok := v.([]float32)
		if !ok {
			return nil, ErrVerification
		}
		doubles := make([]float64, len(floats))
		for j, x := range floats {
			doubles[j] = float64(x)
		}
		owned, err := vector32(doubles, dimension)
		if err != nil {
			return nil, ErrVerification
		}
		rows = append(rows, StoredRecord{ChunkID: domain.ChunkID(id), Content: content, Metadata: append([]byte(nil), raw...), Vector: owned})
	}
	if len(want) != 0 {
		return nil, ErrVerification
	}
	return rows, nil
}
