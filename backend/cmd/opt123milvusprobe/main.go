package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"ai-eino-interview-agent/internal/config"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type secrets struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

func main() {
	cfg, err := config.LoadConfig(`D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\opt123-candidate\backend\config.yaml`)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config_error")
		os.Exit(1)
	}
	set := cfg.Optimization02.Local
	raw, err := os.ReadFile(`D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\runtime\secrets\opt123-secrets.json`)
	if err != nil {
		fmt.Fprintln(os.Stderr, "secret_read_error")
		os.Exit(1)
	}
	var sec secrets
	if err := json.Unmarshal(raw, &sec); err != nil {
		fmt.Fprintln(os.Stderr, "secret_decode_error")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := client.NewClient(ctx, client.Config{
		Address:  set.MilvusAddress,
		DBName:   set.MilvusDB,
		Username: set.MilvusUser,
		Password: sec.MilvusAppPassword,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect_error")
		os.Exit(1)
	}
	defer c.Close()
	collection, err := c.DescribeCollection(ctx, set.Collection)
	if err != nil {
		fmt.Fprintln(os.Stderr, "describe_error")
		os.Exit(1)
	}
	for _, field := range collection.Schema.Fields {
		fmt.Printf("FIELD name=%s type=%s params=%v\n", field.Name, field.DataType, field.TypeParams)
	}
	indexes, err := c.DescribeIndex(ctx, set.Collection, "vector")
	if err == nil {
		for _, index := range indexes {
			fmt.Printf("INDEX type=%s params=%v\n", index.IndexType(), index.Params())
		}
	}
	state, err := c.GetLoadState(ctx, set.Collection, nil)
	if err != nil {
		fmt.Println("LOAD_STATE_ERROR", err.Error())
	} else {
		fmt.Printf("LOAD_STATE %v\n", state)
	}
	expressions := []string{
		`id == ""`,
		`owner_id == "6"`,
		`project_id == "1"`,
		`project_version_id == "1"`,
		`build_id == "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`,
		`owner_id == "6" AND project_id == "1"`,
		`owner_id == "6" && project_id == "1"`,
		`owner_id == "6" and project_id == "1"`,
		`owner_id == "6" AND project_id == "1" AND project_version_id == "1"`,
		`owner_id == "6" AND project_id == "1" AND project_version_id == "1" AND build_id == "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`,
	}
	for _, expression := range expressions {
		rows, queryErr := c.Query(ctx, set.Collection, nil, expression, []string{"id"},
			client.WithLimit(1), client.WithSearchQueryConsistencyLevel(entity.ClStrong))
		if queryErr != nil {
			fmt.Printf("QUERY_FAIL expr=%q error=%q\n", expression, queryErr.Error())
		} else {
			fmt.Printf("QUERY_OK expr=%q rows=%d\n", expression, len(rows))
		}
	}
}
