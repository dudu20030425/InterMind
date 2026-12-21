// Package indexing is a trusted server-side import component. It exposes no
// HTTP/tool entry point, read-principal write authorization or publication API.
package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
)

const (
	ExactChunkContentV1 = "exact-chunk-content-v1"
	DefaultBatchSize    = 32
	MaxBatchSize        = 64
	MaxDimension        = 4096
	MaxVectorBytes      = 32 << 20 // owned float32 vectors per document
	MaxMetadataBytes    = 32768    // actual serialized bytes per record
	MaxAllMetadataBytes = 16 << 20
	MaxRecordBytes      = 48 << 20 // vectors + metadata + content + primary keys
)

type indexError string

func (e indexError) Error() string { return string(e) }

const (
	ErrConfig        indexError = "indexing: invalid trusted configuration or dependency"
	ErrAuthorization indexError = "indexing: source or version not approved for this target"
	ErrDocument      indexError = "indexing: invalid document bundle"
	ErrEmbedding     indexError = "indexing: embedding failed"
	ErrVector        indexError = "indexing: invalid vector output"
	ErrSchema        indexError = "indexing: incompatible collection or index schema"
	ErrWrite         indexError = "indexing: write failed or acknowledgement invalid"
	ErrResourceLimit indexError = "indexing: resource limit exceeded"
)

type EmbeddingBackend interface {
	// Results follow input order; the provider must not mutate data during handoff.
	Embed(ctx context.Context, texts []string) ([][]float64, error)
}

type EmbeddingProfile struct {
	Model         string        `json:"model"`
	ModelRevision string        `json:"model_revision"`
	Dimension     int           `json:"dimension"`
	Metric        domain.Metric `json:"metric"`
	InputPolicy   string        `json:"input_policy"`
}

// ImportConfig is supplied only at trusted initialization, never decoded from
// an end-user request. Approval fixes full source/version/applicability/splitter.
// This static configuration is not an approval system or proof of authenticity.
type ImportConfig struct {
	Scope            domain.KnowledgeScope
	Database         string
	Collection       string
	Profile          EmbeddingProfile
	Source           domain.SourceRecord
	ApprovedDocument domain.DocumentVersion
	SplitterVersion  string
	BatchSize        int // zero selects DefaultBatchSize
}

type BatchStatus string

const (
	NotAttempted BatchStatus = "not_attempted"
	Confirmed    BatchStatus = "confirmed"
	Uncertain    BatchStatus = "uncertain"
)

type BatchResult struct {
	Start  int         `json:"start"` // inclusive record index
	End    int         `json:"end"`   // exclusive record index
	Status BatchStatus `json:"status"`
}

// Confirmation means the SDK returned exactly the expected primary keys. It is
// not a flush/durability guarantee, a publication decision or a rollback claim.
type Result struct {
	TotalRecords int           `json:"total_records"`
	Batches      []BatchResult `json:"batches"`
}

func (r Result) AllConfirmed() bool {
	if r.TotalRecords <= 0 || len(r.Batches) == 0 {
		return false
	}
	end := 0
	for _, b := range r.Batches {
		if b.Status != Confirmed || b.Start != end || b.End <= b.Start || b.End > r.TotalRecords {
			return false
		}
		end = b.End
	}
	return end == r.TotalRecords
}
