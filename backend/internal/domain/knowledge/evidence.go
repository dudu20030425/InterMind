package knowledge

import (
	"fmt"
	"math"
)

type Metric string

const MetricCOSINE Metric = "COSINE"

// Evidence is a structurally eligible candidate, not authenticated external
// evidence or a completed fact verdict. Score is retrieval similarity, never
// the probability of factual correctness. A pointer distinguishes absence/zero.
type Evidence struct {
	Source            SourceRecord    `json:"source_record"`
	Document          DocumentVersion `json:"document_version"`
	Chunk             Chunk           `json:"chunk"`
	EmbeddingModel    string          `json:"embedding_model"`
	EmbeddingRevision string          `json:"embedding_revision"`
	Metric            Metric          `json:"metric"`
	Score             *float64        `json:"score"`
}

func (e Evidence) Validate() error {
	if err := e.Source.ValidateForEvidence(); err != nil {
		return fmt.Errorf("source_record: %w", err)
	}
	if err := e.Chunk.ValidateFor(e.Document); err != nil {
		return fmt.Errorf("chunk: %w", err)
	}
	if !e.Source.Scope.Equal(e.Document.Scope) || e.Source.SourceID != e.Document.SourceID {
		return fmt.Errorf("document_version: scope/source_id must match source_record")
	}
	if err := text("embedding_model", e.EmbeddingModel); err != nil {
		return err
	}
	if err := text("embedding_revision", e.EmbeddingRevision); err != nil {
		return err
	}
	if e.Metric != MetricCOSINE {
		return fmt.Errorf("metric: only COSINE is supported")
	}
	if e.Score == nil {
		return fmt.Errorf("score: required, including when zero")
	}
	if math.IsNaN(*e.Score) || math.IsInf(*e.Score, 0) || *e.Score < -1 || *e.Score > 1 {
		return fmt.Errorf("score: requires a finite COSINE value in [-1,1]")
	}
	return nil
}
