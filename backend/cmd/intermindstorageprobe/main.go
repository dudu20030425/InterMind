package main

import (
	"ai-eino-interview-agent/internal/config"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type secretFile struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

type result struct {
	Database        string   `json:"database"`
	Collection      string   `json:"collection"`
	Loaded          bool     `json:"loaded"`
	OwnerID         uint64   `json:"owner_id"`
	ProjectID       uint64   `json:"project_id"`
	ProjectVersion  uint64   `json:"project_version_id"`
	VectorRows      int      `json:"vector_rows"`
	ChunkIDs        []string `json:"chunk_ids"`
	AnonymousDenied bool     `json:"anonymous_denied"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "intermind_storage_probe_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "", "InterMind backend config.yaml")
	secretPath := flag.String("secrets", "", "InterMind runtime secrets JSON")
	owner := flag.Uint64("owner", 0, "owner user id")
	project := flag.Uint64("project", 0, "project id")
	version := flag.Uint64("version", 0, "project version id")
	flag.Parse()
	if *configPath == "" || *secretPath == "" || *owner == 0 || *project == 0 || *version == 0 {
		return errors.New("required flags: --config --secrets --owner --project --version")
	}

	cfg, err := config.LoadConfig(*configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	cfg.ExpandEnv()
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		return errors.New("optimization02 local config is disabled")
	}
	raw, err := os.ReadFile(*secretPath)
	if err != nil {
		return fmt.Errorf("read secrets: %w", err)
	}
	var secrets secretFile
	if err := json.Unmarshal(raw, &secrets); err != nil || secrets.MilvusAppPassword == "" {
		return errors.New("InterMind Milvus app credential unavailable")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := client.NewClient(ctx, client.Config{
		Address: set.MilvusAddress, DBName: set.MilvusDB,
		Username: set.MilvusUser, Password: secrets.MilvusAppPassword,
	})
	if err != nil {
		return fmt.Errorf("connect Milvus: %w", err)
	}
	defer c.Close()

	state, err := c.GetLoadState(ctx, set.Collection, nil)
	if err != nil {
		return fmt.Errorf("read load state: %w", err)
	}
	expr := fmt.Sprintf("owner_id == %q && project_id == %q && project_version_id == %q",
		fmt.Sprint(*owner), fmt.Sprint(*project), fmt.Sprint(*version))
	columns, err := c.Query(ctx, set.Collection, nil, expr,
		[]string{"chunk_id"}, client.WithLimit(8193),
		client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return fmt.Errorf("query scoped vectors: %w", err)
	}

	chunkIDs := []string{}
	var chunkColumn entity.Column
	columnNames := make([]string, 0, len(columns))
	for _, column := range columns {
		if column == nil {
			continue
		}
		columnNames = append(columnNames, column.Name())
		if column.Name() == "chunk_id" {
			chunkColumn = column
		}
	}
	if chunkColumn != nil {
		for i := 0; i < chunkColumn.Len(); i++ {
			value, valueErr := chunkColumn.GetAsString(i)
			if valueErr != nil {
				return fmt.Errorf("decode chunk id: %w", valueErr)
			}
			chunkIDs = append(chunkIDs, value)
		}
	} else if len(chunkIDs) == 0 && len(columns) != 0 {
		return fmt.Errorf("unexpected Milvus query columns: %v", columnNames)
	}
	if len(chunkIDs) == 0 {
		return errors.New("no vectors found for the isolated InterMind project version")
	}

	anonymousDenied := false
	if anon, anonErr := client.NewClient(ctx, client.Config{
		Address: set.MilvusAddress, DBName: set.MilvusDB,
	}); anonErr != nil {
		anonymousDenied = true
	} else {
		defer anon.Close()
		_, queryErr := anon.Query(ctx, set.Collection, nil, expr,
			[]string{"chunk_id"}, client.WithLimit(1),
			client.WithSearchQueryConsistencyLevel(entity.ClStrong))
		anonymousDenied = queryErr != nil
	}
	if !anonymousDenied {
		return errors.New("anonymous Milvus access was not denied")
	}

	out := result{
		Database: set.MilvusDB, Collection: set.Collection,
		Loaded:  state == entity.LoadStateLoaded,
		OwnerID: *owner, ProjectID: *project, ProjectVersion: *version,
		VectorRows: len(chunkIDs), ChunkIDs: chunkIDs,
		AnonymousDenied: anonymousDenied,
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(encoded))
	return nil
}
