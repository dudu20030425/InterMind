package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"ai-eino-interview-agent/internal/service/knowledge/document"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
)

const (
	MaxGenerationDocuments = 16
	MaxGenerationChunks    = 8192
	MaxGenerationPlanBytes = 128 << 20
	MaxManagedGenerations  = 64
	MaxRepositoryPlanBytes = 256 << 20
)

const (
	ErrConflict         indexError = "indexing: immutable registration conflict"
	ErrCAS              indexError = "indexing: stale state version"
	ErrBusy             indexError = "indexing: writer still active"
	ErrRecoveryRequired indexError = "indexing: explicit recovery required"
	ErrJournal          indexError = "indexing: repository operation failed or outcome unknown"
	ErrPlan             indexError = "indexing: invalid frozen plan or journal"
	ErrVerification     indexError = "indexing: storage verification incomplete or inconsistent"
	ErrPublished        indexError = "indexing: generation sealed against writes"
	ErrNotReady         indexError = "indexing: generation not ready for publication"
)

type DocumentApproval struct {
	Source          domain.SourceRecord    `json:"source"`
	Document        domain.DocumentVersion `json:"document"`
	SplitterVersion string                 `json:"splitter_version"`
	ChunkIDs        []domain.ChunkID       `json:"chunk_ids"`
}

// RequiredDocuments is the separately approved complete inventory for this
// snapshot, not a list inferred from whichever documents happened to arrive.
// It and the manifest must both come from trusted server-side initialization.
type GenerationManifest struct {
	Scope             domain.KnowledgeScope `json:"scope"`
	GenerationID      string                `json:"generation_id"`
	Database          string                `json:"database"`
	Collection        string                `json:"collection"`
	Profile           EmbeddingProfile      `json:"profile"`
	BatchSize         int                   `json:"batch_size"`
	RequiredDocuments []domain.DocumentID   `json:"required_documents"`
	Documents         []DocumentApproval    `json:"documents"`
}

func importConfig(m GenerationManifest, a DocumentApproval) ImportConfig {
	return ImportConfig{Scope: m.Scope, Database: m.Database, Collection: m.Collection, Profile: m.Profile, Source: a.Source, ApprovedDocument: a.Document, SplitterVersion: a.SplitterVersion, BatchSize: m.BatchSize}
}

func digestBytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func digestJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return digestBytes(b)
} // bounded protocol values; empty is never a valid digest

func digestID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func cloneApproval(a DocumentApproval) DocumentApproval {
	if a.Document.TechnicalApplicability.Versions != nil {
		a.Document.TechnicalApplicability.Versions = append([]string{}, a.Document.TechnicalApplicability.Versions...)
	}
	a.ChunkIDs = append([]domain.ChunkID(nil), a.ChunkIDs...)
	return a
}

func normalizeManifest(m GenerationManifest) (GenerationManifest, error) {
	if len(m.Scope.KnowledgeBaseID) > document.MaxIdentityFieldBytes || len(m.Scope.ProjectID) > document.MaxIdentityFieldBytes || len(m.Scope.Type) > 64 {
		return GenerationManifest{}, ErrResourceLimit
	}
	if !validText(m.GenerationID, 128) || m.Scope.Validate() != nil || !physicalName(m.Database) || !physicalName(m.Collection) || m.Profile.Validate() != nil || len(m.Documents) == 0 || len(m.Documents) > MaxGenerationDocuments || len(m.RequiredDocuments) != len(m.Documents) {
		return GenerationManifest{}, ErrConfig
	}
	if m.BatchSize == 0 {
		m.BatchSize = DefaultBatchSize
	}
	if m.BatchSize < 1 || m.BatchSize > MaxBatchSize {
		return GenerationManifest{}, ErrConfig
	}
	for _, id := range m.RequiredDocuments {
		if !digestID(string(id)) {
			return GenerationManifest{}, ErrConfig
		}
	}
	m.RequiredDocuments = append([]domain.DocumentID(nil), m.RequiredDocuments...)
	m.Documents = append([]DocumentApproval(nil), m.Documents...)
	sort.Slice(m.RequiredDocuments, func(i, j int) bool { return m.RequiredDocuments[i] < m.RequiredDocuments[j] })
	seenChunks := map[domain.ChunkID]bool{}
	count := 0
	for i, a := range m.Documents {
		if !validConfig(importConfig(m, a)) || len(a.ChunkIDs) == 0 || len(a.ChunkIDs) > 4096 {
			return GenerationManifest{}, ErrConfig
		}
		count += len(a.ChunkIDs)
		if count > MaxGenerationChunks {
			return GenerationManifest{}, ErrResourceLimit
		}
		for _, id := range a.ChunkIDs {
			if !digestID(string(id)) {
				return GenerationManifest{}, ErrConfig
			}
		}
		a = cloneApproval(a)
		sort.Slice(a.ChunkIDs, func(i, j int) bool { return a.ChunkIDs[i] < a.ChunkIDs[j] })
		for _, id := range a.ChunkIDs {
			if !digestID(string(id)) || seenChunks[id] {
				return GenerationManifest{}, ErrConflict
			}
			seenChunks[id] = true
		}
		m.Documents[i] = a
	}
	sort.Slice(m.Documents, func(i, j int) bool { return m.Documents[i].Document.DocumentID < m.Documents[j].Document.DocumentID })
	for i, a := range m.Documents {
		if m.RequiredDocuments[i] != a.Document.DocumentID || i > 0 && m.RequiredDocuments[i] == m.RequiredDocuments[i-1] {
			return GenerationManifest{}, ErrConflict
		}
	}
	return m, nil
}

func approvalFor(m GenerationManifest, id domain.DocumentID) (DocumentApproval, bool) {
	for _, a := range m.Documents {
		if a.Document.DocumentID == id {
			return a, true
		}
	}
	return DocumentApproval{}, false
}

// ImportID-v1: document identity already binds the complete Scope. No time or
// random token participates; decimal dimension is canonical base ten.
func ImportID(m GenerationManifest, a DocumentApproval) (string, error) {
	if !validConfig(importConfig(m, a)) || !validText(m.GenerationID, 128) {
		return "", ErrConfig
	}
	b, err := document.CanonicalEncode([]string{"import-v1", m.GenerationID, m.Database, m.Collection, string(a.Document.DocumentID), string(a.Document.VersionID), a.SplitterVersion, m.Profile.Model, m.Profile.ModelRevision, strconv.Itoa(m.Profile.Dimension), string(m.Profile.Metric), m.Profile.InputPolicy})
	if err != nil {
		return "", ErrConfig
	}
	return digestBytes(b), nil
}
