package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"reflect"
	"testing"
)

type productionEmbeddingBackend struct {
	texts  []string
	vector []float64
}

func (b *productionEmbeddingBackend) Embed(_ context.Context, texts []string) ([][]float64, error) {
	b.texts = append([]string(nil), texts...)
	out := make([][]float64, len(texts))
	for i := range out {
		out[i] = append([]float64(nil), b.vector...)
	}
	return out, nil
}

func productionConfig() ProductionConfig {
	return ProductionConfig{
		Adapter:        "production-private-v1",
		Model:          "fixed-embedding-model",
		Revision:       "2026-12-01",
		Target:         "production-private-target",
		Database:       "private_prod",
		Collection:     "private_code_prod",
		Dimension:      4,
		MaxInputBytes:  4096,
		MaxBatchItems:  8,
		MaxBatchBytes:  8 * 4096,
		MaxQueryBytes:  4096,
		MaxQueryTokens: 0,
		BatchSize:      2,
	}
}

func TestStage61CProductionBindingMapsExistingContractsWithoutActivating(t *testing.T) {
	config := productionConfig()
	registration := Registration{
		Target:     p.IndexTarget{Name: config.Target},
		Embedding:  config.embeddingSpec(),
		Database:   config.Database,
		Collection: config.Collection,
	}
	sdk := &indexSDKMock{registration: registration, query: privateColumns(nil, config.Dimension, true)}
	backend := &productionEmbeddingBackend{vector: []float64{1, 0, 0, 0}}
	prepared, err := PrepareProduction(config, ProductionDependencies{SDK: sdk, Embedding: backend})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Registration != registration || prepared.Query.Spec().Document != registration.Embedding ||
		prepared.Registration.Target.Fixture || prepared.Registration.Embedding.Fixture || !prepared.Registration.Embedding.External {
		t.Fatalf("prepared registration=%+v query=%+v", prepared.Registration, prepared.Query.Spec())
	}
	inputs := []p.EmbeddingInput{{
		ChunkID:   string(p.HashBytes([]byte("chunk"))),
		InputHash: p.HashBytes([]byte("private source")),
		Text:      "private source",
	}}
	vectors, err := prepared.Query.mapDocuments(context.Background(), inputs)
	if err != nil || len(vectors) != 1 || !reflect.DeepEqual(backend.texts, []string{"private source"}) ||
		!reflect.DeepEqual(vectors[0].Vector, []float32{1, 0, 0, 0}) {
		t.Fatalf("vectors=%+v backend=%+v err=%v", vectors, backend.texts, err)
	}
	if _, err = prepared.Documents.Embed(context.Background(), inputs); !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("document gate=%v", err)
	}
	build := p.IndexBuild{
		Scope:        p.Scope{OwnerID: 7, ProjectID: 8, VersionID: 9},
		BuildID:      p.HashBytes([]byte("build")),
		ManifestHash: p.HashBytes([]byte("manifest")),
		Embedding:    registration.Embedding,
		Target:       registration.Target,
	}
	records, err := prepared.Milvus.ReadBuild(context.Background(), build)
	if err != nil || len(records) != 0 || sdk.collection != registration.Collection ||
		sdk.expr != filter(build) || len(sdk.queryFields) != len(outputFields)+1 {
		t.Fatalf("milvus records=%+v collection=%q expr=%q fields=%v err=%v", records, sdk.collection, sdk.expr, sdk.queryFields, err)
	}
	if _, ok := any(prepared.Milvus).(p.IndexAdapter); ok {
		t.Fatal("prepared Milvus code became a production index adapter")
	}
	if err = prepared.ProductionAvailable(true); !errors.Is(err, p.ErrProductionIndexDisabled) {
		t.Fatalf("production gate=%v", err)
	}
}

func TestStage61CProductionBindingRejectsMovingOrIncompleteConfiguration(t *testing.T) {
	for _, change := range []func(*ProductionConfig){
		func(c *ProductionConfig) { c.Revision = "latest" },
		func(c *ProductionConfig) { c.Model = " whitespace" },
		func(c *ProductionConfig) { c.Target = "" },
		func(c *ProductionConfig) { c.Collection = "public_collection" },
		func(c *ProductionConfig) { c.Dimension = 0 },
		func(c *ProductionConfig) { c.BatchSize = 65 },
		func(c *ProductionConfig) { c.Tokenizer = "tokenizer" },
	} {
		config := productionConfig()
		change(&config)
		if prepared, err := PrepareProduction(config, ProductionDependencies{
			SDK:       &indexSDKMock{},
			Embedding: &productionEmbeddingBackend{},
		}); prepared != nil || !errors.Is(err, d.ErrRequest) {
			t.Fatalf("config=%+v prepared=%v err=%v", config, prepared, err)
		}
	}
}
