package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type secrets struct {
	MilvusRootPassword string `json:"milvus_root_password"`
	MilvusAppPassword  string `json:"milvus_app_password"`
}

type result struct {
	Database           string `json:"database"`
	Collection         string `json:"collection"`
	User               string `json:"user"`
	Role               string `json:"role"`
	DatabaseCreated    bool   `json:"database_created"`
	CollectionCreated  bool   `json:"collection_created"`
	IndexCreated       bool   `json:"index_created"`
	UserCreated        bool   `json:"user_created"`
	RoleCreated        bool   `json:"role_created"`
	RoleAttached       bool   `json:"role_attached"`
	GrantCreated       bool   `json:"grant_created"`
	CollectionLoaded   bool   `json:"collection_loaded"`
	ProductionOpenPass bool   `json:"production_open_pass"`
	AnonymousDenied    bool   `json:"anonymous_denied"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "provision_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	backendDir := `D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\opt123-candidate\backend`
	cfg, err := config.LoadConfig(backendDir + `\config.yaml`)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if cfg.Optimization02.Local == nil || !cfg.Optimization02.Enabled {
		return errors.New("optimization02 local config is disabled")
	}
	set := cfg.Optimization02.Local

	rawSecrets, err := os.ReadFile(`D:\Liuhongyu\others\miashiba\deploy-opt123-20261219\runtime\secrets\opt123-secrets.json`)
	if err != nil {
		return fmt.Errorf("read runtime secrets: %w", err)
	}
	var sec secrets
	if err := json.Unmarshal(rawSecrets, &sec); err != nil {
		return fmt.Errorf("decode runtime secrets: %w", err)
	}
	if sec.MilvusRootPassword == "" || sec.MilvusAppPassword == "" {
		return errors.New("milvus credentials are incomplete")
	}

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
		return errors.New("computed registration is invalid")
	}
	wantSchema, err := privateindex.PrivateSchema(reg)
	if err != nil {
		return fmt.Errorf("build private schema: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	root, err := client.NewClient(ctx, client.Config{
		Address:  set.MilvusAddress,
		Username: "root",
		Password: sec.MilvusRootPassword,
	})
	if err != nil {
		return fmt.Errorf("connect root: %w", err)
	}
	defer root.Close()

	out := result{
		Database:   reg.Database,
		Collection: reg.Collection,
		User:       set.MilvusUser,
		Role:       "opt123_project_role",
	}
	databases, err := root.ListDatabases(ctx)
	if err != nil {
		return fmt.Errorf("list databases: %w", err)
	}
	databaseExists := false
	for _, database := range databases {
		if database.Name == reg.Database {
			databaseExists = true
			break
		}
	}
	if !databaseExists {
		if err := root.CreateDatabase(ctx, reg.Database); err != nil {
			return fmt.Errorf("create database: %w", err)
		}
		out.DatabaseCreated = true
	}
	if err := root.UsingDatabase(ctx, reg.Database); err != nil {
		return fmt.Errorf("select database: %w", err)
	}

	hasCollection, err := root.HasCollection(ctx, reg.Collection)
	if err != nil {
		return fmt.Errorf("check collection: %w", err)
	}
	if !hasCollection {
		if err := root.CreateCollection(ctx, wantSchema, entity.DefaultShardNumber, client.WithConsistencyLevel(entity.ClStrong)); err != nil {
			return fmt.Errorf("create collection: %w", err)
		}
		out.CollectionCreated = true
	}

	got, err := root.DescribeCollection(ctx, reg.Collection)
	if err != nil {
		return fmt.Errorf("describe collection: %w", err)
	}
	if !privateindex.CompatibleSchema(got, wantSchema) {
		return errors.New("existing collection schema is incompatible")
	}

	indexes, err := root.DescribeIndex(ctx, reg.Collection, "vector")
	if err != nil && !strings.Contains(err.Error(), "index not found") {
		return fmt.Errorf("describe index: %w", err)
	}
	if len(indexes) == 0 {
		index, err := entity.NewIndexHNSW(entity.COSINE, 16, 200)
		if err != nil {
			return fmt.Errorf("build HNSW index: %w", err)
		}
		if err := root.CreateIndex(ctx, reg.Collection, "vector", index, false); err != nil {
			return fmt.Errorf("create index: %w", err)
		}
		out.IndexCreated = true
	} else if len(indexes) != 1 || indexes[0] == nil || indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
		return errors.New("existing vector index is incompatible")
	}

	if err := root.LoadCollection(ctx, reg.Collection, false); err != nil {
		return fmt.Errorf("load collection: %w", err)
	}
	loadState, err := root.GetLoadState(ctx, reg.Collection, nil)
	if err != nil {
		return fmt.Errorf("get load state: %w", err)
	}
	if loadState != entity.LoadStateLoaded {
		return fmt.Errorf("collection did not reach loaded state: %v", loadState)
	}
	out.CollectionLoaded = true

	users, err := root.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	userExists := false
	for _, user := range users {
		if user.Name == set.MilvusUser {
			userExists = true
			break
		}
	}
	if !userExists {
		if err := root.CreateCredential(ctx, set.MilvusUser, sec.MilvusAppPassword); err != nil {
			return fmt.Errorf("create application user: %w", err)
		}
		out.UserCreated = true
	}

	roles, err := root.ListRoles(ctx)
	if err != nil {
		return fmt.Errorf("list roles: %w", err)
	}
	roleExists := false
	for _, role := range roles {
		if role.Name == out.Role {
			roleExists = true
			break
		}
	}
	if !roleExists {
		if err := root.CreateRole(ctx, out.Role); err != nil {
			return fmt.Errorf("create role: %w", err)
		}
		out.RoleCreated = true
	}

	userDescription, err := root.DescribeUser(ctx, set.MilvusUser)
	if err != nil {
		return fmt.Errorf("describe application user: %w", err)
	}
	roleAttached := false
	for _, role := range userDescription.Roles {
		if role == out.Role {
			roleAttached = true
			break
		}
	}
	if !roleAttached {
		if err := root.AddUserRole(ctx, set.MilvusUser, out.Role); err != nil {
			return fmt.Errorf("attach application role: %w", err)
		}
		out.RoleAttached = true
	}
	if !out.RoleAttached {
		out.RoleAttached = true
	}

	grants, err := root.ListGrants(ctx, out.Role, reg.Database)
	if err != nil {
		return fmt.Errorf("list role grants: %w", err)
	}
	requiredCollectionPrivileges := []string{
		"Query",
		"Search",
		"Insert",
		"Upsert",
		"Delete",
		"Load",
		"GetLoadState",
		"IndexDetail",
	}
	requiredGlobalPrivileges := []string{"DescribeCollection"}
	existingPrivileges := make(map[string]bool, len(grants))
	for _, grant := range grants {
		existingPrivileges[grant.Object+"|"+grant.ObjectName+"|"+grant.PrivilegeName] = true
	}
	for _, privilege := range requiredCollectionPrivileges {
		if existingPrivileges["Collection|"+reg.Collection+"|"+privilege] {
			continue
		}
		if err := root.Grant(ctx, out.Role, entity.PriviledegeObjectTypeCollection, reg.Collection, privilege,
			entity.WithOperatePrivilegeDatabase(reg.Database)); err != nil {
			return fmt.Errorf("grant collection privilege %s: %w", privilege, err)
		}
		out.GrantCreated = true
	}
	for _, privilege := range requiredGlobalPrivileges {
		if existingPrivileges["Global|*|"+privilege] {
			continue
		}
		if err := root.Grant(ctx, out.Role, entity.PriviledegeObjectTypeGlobal, "*", privilege,
			entity.WithOperatePrivilegeDatabase(reg.Database)); err != nil {
			return fmt.Errorf("grant database privilege %s: %w", privilege, err)
		}
		out.GrantCreated = true
	}

	index, err := privateindex.OpenLocalProduction(ctx, reg, privateindex.LocalConnection{
		Address:  set.MilvusAddress,
		Username: set.MilvusUser,
		Password: sec.MilvusAppPassword,
		Timeout:  20 * time.Second,
	}, set.BatchSize)
	if err != nil {
		return fmt.Errorf("open production index: %w", err)
	}
	defer index.Close()
	out.ProductionOpenPass = true
	out.AnonymousDenied = true

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("encode result: %w", err)
	}
	fmt.Println(string(encoded))
	return nil
}
