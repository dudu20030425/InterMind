package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	public "ai-eino-interview-agent/internal/service/knowledge/indexing"
	"context"
	"strings"
)

// ProductionConfig is trusted startup configuration, never request data. It
// fixes the embedding identity, resource limits and dedicated private target.
type ProductionConfig struct {
	Adapter, Model, Revision      string
	Target, Database, Collection  string
	Dimension                     int
	MaxInputBytes                 int
	MaxBatchItems, MaxBatchBytes  int
	MaxQueryBytes, MaxQueryTokens int
	Tokenizer                     string
	BatchSize                     int
}

func (c ProductionConfig) embeddingSpec() p.EmbeddingSpec {
	return p.EmbeddingSpec{
		Adapter:       c.Adapter,
		Model:         c.Model,
		Revision:      c.Revision,
		InputPolicy:   "raw-input-v1",
		Dimension:     c.Dimension,
		MaxInputBytes: c.MaxInputBytes,
		MaxBatchItems: c.MaxBatchItems,
		MaxBatchBytes: c.MaxBatchBytes,
		Fixture:       false,
		External:      true,
	}
}

func (c ProductionConfig) valid() bool {
	if c.Adapter == "" || c.Model == "" || c.Revision == "" ||
		c.Adapter != strings.TrimSpace(c.Adapter) || c.Model != strings.TrimSpace(c.Model) || c.Revision != strings.TrimSpace(c.Revision) {
		return false
	}
	if c.MaxQueryBytes < 1 || c.MaxQueryBytes > 4096 || c.MaxQueryTokens < 0 || (c.MaxQueryTokens == 0) != (c.Tokenizer == "") {
		return false
	}
	if c.BatchSize < 1 || c.BatchSize > 64 {
		return false
	}
	registration := Registration{
		Target:     p.IndexTarget{Name: c.Target, Fixture: false},
		Embedding:  c.embeddingSpec(),
		Database:   c.Database,
		Collection: c.Collection,
	}
	return registration.Valid() && !registration.Target.Fixture && !registration.Embedding.Fixture && registration.Embedding.External
}

type ProductionDependencies struct {
	SDK       PrivateIndexSDK
	Embedding public.EmbeddingBackend
	Count     CountTokens
}

// OpenLocalIndex uses the same fixed registration as embedding preparation.
// It proves Milvus capability only; this is not an embedding or runtime receipt.
func (c ProductionConfig) OpenLocalIndex(ctx context.Context, conn privateindex.LocalConnection) (*privateindex.LocalProduction, error) {
	if !c.valid() {
		return nil, d.ErrRequest
	}
	r := Registration{Target: p.IndexTarget{Name: c.Target}, Embedding: c.embeddingSpec(), Database: c.Database, Collection: c.Collection}
	return privateindex.OpenLocalProduction(ctx, r, conn, c.BatchSize)
}

// ProductionPrepared binds the existing embedding and Milvus preparation code
// to one fixed private registration. It is deliberately not an IndexAdapter:
// verify, publish and resolve remain closed until real deployment validation.
type ProductionPrepared struct {
	Registration Registration
	Query        *EmbeddingBinding
	Documents    p.Embedder
	Milvus       *MilvusPreparation
}

func PrepareProduction(config ProductionConfig, dependencies ProductionDependencies) (*ProductionPrepared, error) {
	if !config.valid() || dependencies.SDK == nil || dependencies.Embedding == nil {
		return nil, d.ErrRequest
	}
	registration := Registration{
		Target:     p.IndexTarget{Name: config.Target, Fixture: false},
		Embedding:  config.embeddingSpec(),
		Database:   config.Database,
		Collection: config.Collection,
	}
	if _, err := PrivateSchema(registration); err != nil {
		return nil, err
	}
	binding, err := NewEmbeddingBinding(
		registration.Embedding,
		config.MaxQueryBytes,
		config.MaxQueryTokens,
		config.Tokenizer,
		dependencies.Count,
		dependencies.Embedding,
	)
	if err != nil {
		return nil, err
	}
	milvus, err := NewMilvusPreparation(
		registration,
		registration.Database,
		dependencies.SDK,
		config.BatchSize,
	)
	if err != nil {
		return nil, err
	}
	return &ProductionPrepared{
		Registration: registration,
		Query:        binding,
		Documents:    binding.DocumentEmbedder(true),
		Milvus:       milvus,
	}, nil
}

// ProductionAvailable intentionally remains closed. Consent and successful
// fake-SDK mapping are not capability receipts.
func (prepared *ProductionPrepared) ProductionAvailable(consent bool) error {
	if prepared == nil {
		return d.ErrRequest
	}
	return p.CheckEmbeddingUse(prepared.Registration.Embedding, consent)
}
