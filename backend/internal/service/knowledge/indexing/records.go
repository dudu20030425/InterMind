package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"encoding/json"
	"fmt"
	"strconv"
)

// Metadata stores shared scope exactly once; PK/content/vector live in columns.
// No arbitrary Extra map can overwrite reserved provenance fields.
type storedScope struct {
	Type            domain.KnowledgeBaseType `json:"type"`
	KnowledgeBaseID string                   `json:"knowledge_base_id"`
	OwnerID         string                   `json:"owner_id"` // exact uint64 decimal
	ProjectID       string                   `json:"project_id"`
}

func storeScope(s domain.KnowledgeScope) storedScope {
	return storedScope{s.Type, s.KnowledgeBaseID, strconv.FormatUint(s.OwnerID, 10), s.ProjectID}
}

type sourceMetadata struct {
	SourceID       string                `json:"source_id"`
	Title          string                `json:"title"`
	URI            string                `json:"uri"`
	Authority      domain.Authority      `json:"authority"`
	ApprovalStatus domain.ApprovalStatus `json:"approval_status"`
}

type documentMetadata struct {
	DocumentID             domain.DocumentID             `json:"document_id"`
	VersionID              domain.VersionID              `json:"version_id"`
	Revision               string                        `json:"revision"`
	ContentHash            domain.ContentHash            `json:"content_hash"`
	TechnicalApplicability domain.TechnicalApplicability `json:"technical_applicability"`
}

type chunkMetadata struct {
	ChunkIndex      int64              `json:"chunk_index"`
	SplitterVersion string             `json:"splitter_version"`
	ContentHash     domain.ContentHash `json:"content_hash"`
	Locator         domain.Locator     `json:"locator"`
}

type recordMetadata struct {
	SchemaVersion int              `json:"schema_version"`
	Scope         storedScope      `json:"scope"`
	Source        sourceMetadata   `json:"source"`
	Document      documentMetadata `json:"document"`
	Chunk         chunkMetadata    `json:"chunk"`
	Embedding     EmbeddingProfile `json:"embedding"`
}

type record struct {
	ChunkID  domain.ChunkID
	Content  string
	Metadata []byte
	Vector   []float32
}

func prepareRecords(b document.DocumentBundle, cfg ImportConfig) ([]record, error) {
	vectorBytes := int64(len(b.Chunks)) * int64(cfg.Profile.Dimension) * 4
	if vectorBytes > MaxVectorBytes {
		return nil, ErrResourceLimit
	}
	records := make([]record, 0, len(b.Chunks))
	seen := make(map[domain.ChunkID]struct{}, len(b.Chunks))
	metadataBytes, total := 0, vectorBytes
	for i, c := range b.Chunks {
		if _, ok := seen[c.ChunkID]; ok {
			return nil, ErrDocument
		}
		seen[c.ChunkID] = struct{}{}
		s, d := b.Source, b.Document
		metadata := recordMetadata{
			SchemaVersion: 1, Scope: storeScope(c.Scope),
			Source:   sourceMetadata{s.SourceID, s.Title, s.URI, s.Authority, s.ApprovalStatus},
			Document: documentMetadata{d.DocumentID, d.VersionID, d.Revision, d.ContentHash, d.TechnicalApplicability},
			Chunk:    chunkMetadata{c.ChunkIndex, c.SplitterVersion, c.ContentHash, c.Locator}, Embedding: cfg.Profile,
		}
		bytes, err := json.Marshal(metadata)
		if err != nil {
			return nil, ErrDocument
		}
		metadataBytes += len(bytes)
		total += int64(len(bytes) + len(c.Content) + len(c.ChunkID))
		if len(bytes) > MaxMetadataBytes || metadataBytes > MaxAllMetadataBytes || total > MaxRecordBytes {
			return nil, fmt.Errorf("%w: metadata/record %d", ErrResourceLimit, i)
		}
		records = append(records, record{ChunkID: c.ChunkID, Content: c.Content, Metadata: bytes})
	}
	return records, nil
}
