package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type searchRow struct {
	id       domain.ChunkID
	content  string
	metadata []byte
	score    float64
	parsed   recordMetadata
}

func parseSearchRows(groups []client.SearchResult, topK int) ([]searchRow, error) {
	if len(groups) != 1 {
		return nil, ErrSearchResult
	}
	g := groups[0]
	if g.Err != nil {
		return nil, ErrSearch
	}
	n := g.ResultCount
	if n < 0 || n > topK || len(g.Scores) != n || nilValue(g.IDs) || g.IDs.Name() != "id" || g.IDs.Type() != entity.FieldTypeVarChar || g.IDs.Len() != n || len(g.Fields) != 3 || !nilValue(g.GroupByValue) {
		return nil, ErrSearchResult
	}
	cols := map[string]entity.Column{}
	for _, c := range g.Fields {
		if nilValue(c) || c.Len() != n {
			return nil, ErrSearchResult
		}
		if _, ok := cols[c.Name()]; ok {
			return nil, ErrSearchResult
		}
		cols[c.Name()] = c
	}
	if nilValue(cols["id"]) || nilValue(cols["content"]) || nilValue(cols["metadata"]) || cols["id"].Type() != entity.FieldTypeVarChar || cols["content"].Type() != entity.FieldTypeVarChar || cols["metadata"].Type() != entity.FieldTypeJSON {
		return nil, ErrSearchResult
	}
	md, ok := cols["metadata"].(*entity.ColumnJSONBytes)
	if !ok || md.IsDynamic() {
		return nil, ErrSearchResult
	}
	rows := make([]searchRow, 0, n)
	seen := map[domain.ChunkID]bool{}
	for i := 0; i < n; i++ {
		id, err := g.IDs.GetAsString(i)
		if err != nil || !digestID(id) {
			return nil, ErrSearchResult
		}
		fieldID, err := cols["id"].GetAsString(i)
		if err != nil || id != fieldID {
			return nil, ErrSearchResult
		}
		content, err := cols["content"].GetAsString(i)
		if err != nil || !validText(content, 4096) {
			return nil, ErrSearchResult
		}
		metadata, err := md.ValueByIdx(i)
		if err != nil {
			return nil, ErrSearchResult
		}
		parsed, err := parseRetrievalMetadata(metadata)
		if err != nil {
			return nil, err
		}
		score := float64(g.Scores[i])
		if math.IsNaN(score) || math.IsInf(score, 0) || score < -1 || score > 1 || seen[domain.ChunkID(id)] {
			return nil, ErrSearchResult
		}
		seen[domain.ChunkID(id)] = true
		rows = append(rows, searchRow{domain.ChunkID(id), content, metadata, score, parsed})
	}
	return rows, nil
}

func parseRetrievalMetadata(raw []byte) (recordMetadata, error) {
	var zero recordMetadata
	if _, err := metadataTree(raw); err != nil {
		return zero, ErrSearchResult
	}
	var md recordMetadata
	if json.Unmarshal(raw, &md) != nil || md.SchemaVersion != 1 {
		return zero, ErrSearchResult
	}
	owner, err := strconv.ParseUint(md.Scope.OwnerID, 10, 64)
	if err != nil || strconv.FormatUint(owner, 10) != md.Scope.OwnerID {
		return zero, ErrSearchResult
	}
	canonical, err := json.Marshal(md)
	if err != nil || !metadataEqual(raw, canonical) {
		return zero, ErrSearchResult
	}
	return md, nil
}

type retrievalPlan struct {
	approval DocumentApproval
	records  map[domain.ChunkID]StoredRecord
}

func (r *RetrievalAdapter) readPlan(ctx context.Context, g GenerationState, a DocumentApproval) (retrievalPlan, int64, error) {
	if err := contextError(ctx); err != nil {
		return retrievalPlan{}, 0, err
	}
	id, err := ImportID(g.Manifest, a)
	if err != nil {
		return retrievalPlan{}, 0, ErrRetrievedRecord
	}
	t, err := r.repo.Task(ctx, id)
	if err != nil {
		return retrievalPlan{}, 0, safeError(ErrRetrievalRepository, err, ctx)
	}
	if err := contextError(ctx); err != nil {
		return retrievalPlan{}, 0, err
	}
	if t.ImportID != id || t.GenerationID != g.Manifest.GenerationID || t.DocumentID != a.Document.DocumentID || t.Status != Verified || t.Running || t.Recovery || t.Version == 0 || t.Executor == 0 || !digestID(t.AttemptID) || t.Plan == nil || !digestID(t.PlanDigest) || t.PlanDigest != t.Plan.Digest {
		return retrievalPlan{}, 0, ErrRetrievedRecord
	}
	matched := false
	for _, s := range g.Imports {
		if s.ImportID == id && s.Version == t.Version {
			matched = true
		}
	}
	if !matched {
		return retrievalPlan{}, 0, ErrRetrievedRecord
	}
	size, err := planSize(t.Plan)
	if err != nil || validatePlan(t.Plan, g.Manifest, a) != nil || len(t.Batches) != len(t.Plan.Batches) {
		return retrievalPlan{}, 0, ErrRetrievedRecord
	}
	for i, b := range t.Batches {
		if b.Start != t.Plan.Batches[i].Start || b.End != t.Plan.Batches[i].End || b.Status != StorageVerified {
			return retrievalPlan{}, 0, ErrRetrievedRecord
		}
	}
	p := retrievalPlan{a, make(map[domain.ChunkID]StoredRecord, len(t.Plan.Records))}
	for _, row := range t.Plan.Records {
		p.records[row.ChunkID] = row
	}
	return p, size, nil
}

func (r *RetrievalAdapter) convert(ctx context.Context, g GenerationState, groups []client.SearchResult, topK int) (domain.RetrievalResult, map[domain.DocumentID]bool, error) {
	var zero domain.RetrievalResult
	if len(groups) == 1 && groups[0].Err != nil {
		return zero, nil, safeError(ErrSearch, groups[0].Err, ctx)
	}
	rows, err := parseSearchRows(groups, topK)
	if err != nil {
		return zero, nil, err
	}
	used := map[domain.DocumentID]bool{}
	cache := map[domain.DocumentID]retrievalPlan{}
	var bytes int64
	result := domain.RetrievalResult{Status: domain.RetrievalNoMatch, Evidence: []domain.Evidence{}}
	for _, row := range rows {
		if err := contextError(ctx); err != nil {
			return zero, nil, err
		}
		md := row.parsed
		if md.Scope != storeScope(g.Manifest.Scope) || md.Embedding != g.Manifest.Profile {
			return zero, nil, ErrRetrievedRecord
		}
		a, ok := approvalFor(g.Manifest, md.Document.DocumentID)
		if !ok || md.Document.VersionID != a.Document.VersionID || md.Source.SourceID != a.Source.SourceID || md.Chunk.SplitterVersion != a.SplitterVersion {
			return zero, nil, ErrRetrievedRecord
		}
		member := false
		for _, id := range a.ChunkIDs {
			if id == row.id {
				member = true
				break
			}
		}
		if !member {
			return zero, nil, ErrRetrievedRecord
		}
		p, ok := cache[a.Document.DocumentID]
		if !ok {
			var size int64
			p, size, err = r.readPlan(ctx, g, a)
			if err != nil {
				return zero, nil, err
			}
			bytes += size
			if bytes > MaxGenerationPlanBytes {
				return zero, nil, ErrResourceLimit
			}
			cache[a.Document.DocumentID] = p
		}
		trusted, ok := p.records[row.id]
		if !ok || trusted.Content != row.content || !metadataEqual(trusted.Metadata, row.metadata) {
			return zero, nil, ErrRetrievedRecord
		}
		var tm recordMetadata
		if json.Unmarshal(trusted.Metadata, &tm) != nil {
			return zero, nil, ErrRetrievedRecord
		}
		doc := p.approval.Document
		if doc.TechnicalApplicability.Versions != nil {
			doc.TechnicalApplicability.Versions = append([]string{}, doc.TechnicalApplicability.Versions...)
		}
		chunk := domain.Chunk{Scope: g.Manifest.Scope, DocumentID: doc.DocumentID, VersionID: doc.VersionID, ChunkID: trusted.ChunkID, ChunkIndex: tm.Chunk.ChunkIndex, SplitterVersion: tm.Chunk.SplitterVersion, Content: trusted.Content, ContentHash: tm.Chunk.ContentHash, Locator: tm.Chunk.Locator}
		score := row.score
		e := domain.Evidence{Source: p.approval.Source, Document: doc, Chunk: chunk, EmbeddingModel: g.Manifest.Profile.Model, EmbeddingRevision: g.Manifest.Profile.ModelRevision, Metric: g.Manifest.Profile.Metric, Score: &score}
		if !utf8.ValidString(chunk.Content) || e.Validate() != nil {
			return zero, nil, ErrRetrievedRecord
		}
		result.Evidence = append(result.Evidence, e)
		used[doc.DocumentID] = true
	}
	if len(result.Evidence) > 0 {
		result.Status = domain.RetrievalMatched
	}
	if result.Validate() != nil {
		return zero, nil, ErrSearchResult
	}
	return result, used, nil
}
