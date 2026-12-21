package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
)

type secrets struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "not_ready")
		os.Exit(1)
	}
	fmt.Println("READY project_index=true local_embedding=true")
}

func run() error {
	root := `D:\Liuhongyu\others\miashiba\deploy-opt123-20261219`
	cfg, err := config.LoadConfig(root + `\opt123-candidate\backend\config.yaml`)
	if err != nil || cfg.Optimization02.Local == nil || !cfg.Optimization02.Enabled {
		return fmt.Errorf("configuration unavailable")
	}
	var sec secrets
	raw, err := os.ReadFile(root + `\runtime\secrets\opt123-secrets.json`)
	if err != nil || json.Unmarshal(raw, &sec) != nil || sec.MilvusAppPassword == "" {
		return fmt.Errorf("runtime credentials unavailable")
	}
	set := cfg.Optimization02.Local
	reg := privateindex.Registration{
		Target: p.IndexTarget{Name: set.Target},
		Embedding: p.EmbeddingSpec{
			Adapter:       localembedding.Adapter,
			Model:         set.Model,
			Revision:      set.Digest,
			InputPolicy:   "raw-input-v1",
			Dimension:     set.Dimension,
			MaxInputBytes: set.MaxInputBytes,
			MaxBatchItems: set.BatchSize,
			MaxBatchBytes: set.MaxBatchBytes,
			External:      true,
		},
		Database:   set.MilvusDB,
		Collection: set.Collection,
	}
	if !reg.Valid() {
		return fmt.Errorf("registration invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	index, err := privateindex.OpenLocalProduction(ctx, reg, privateindex.LocalConnection{
		Address:  set.MilvusAddress,
		Username: set.MilvusUser,
		Password: sec.MilvusAppPassword,
		Timeout:  8 * time.Second,
	}, set.BatchSize)
	if err != nil {
		return err
	}
	defer index.Close()
	_, err = localembedding.Open(ctx, set.OllamaAddress, reg.Embedding, 8*time.Second)
	if err != nil {
		return err
	}
	return nil
}
