package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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

type sourceSecrets struct {
	MilvusRootPassword string `json:"milvus_root_password"`
}

type targetSecrets struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

type result struct {
	Database          string `json:"database"`
	Collection        string `json:"collection"`
	User              string `json:"user"`
	Role              string `json:"role"`
	DatabaseCreated   bool   `json:"database_created"`
	CollectionCreated bool   `json:"collection_created"`
	IndexCreated      bool   `json:"index_created"`
	UserCreated       bool   `json:"user_created"`
	RoleCreated       bool   `json:"role_created"`
	RoleAttached      bool   `json:"role_attached"`
	GrantsCreated     bool   `json:"grants_created"`
	CollectionLoaded  bool   `json:"collection_loaded"`
	ReadyCheckPassed  bool   `json:"ready_check_passed"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "intermind_milvus_provision_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "", "InterMind backend config.yaml")
	rootSecretPath := flag.String("root-secrets", "", "Milvus administrator secrets JSON (read-only)")
	appSecretPath := flag.String("app-secrets", "", "InterMind application secrets JSON")
	roleName := flag.String("role", "intermind_private_role", "isolated Milvus role")
	flag.Parse()
	if strings.TrimSpace(*configPath) == "" || strings.TrimSpace(*rootSecretPath) == "" ||
		strings.TrimSpace(*appSecretPath) == "" || strings.TrimSpace(*roleName) == "" {
		return errors.New("required flags: --config --root-secrets --app-secrets")
	}

	cfg, err := config.LoadConfig(*configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	set := cfg.Optimization02.Local
	if cfg.Optimization02.Enabled == false || set == nil {
		return errors.New("optimization02 local configuration is disabled")
	}
	rootRaw, err := os.ReadFile(*rootSecretPath)
	if err != nil {
		return fmt.Errorf("read administrator secrets: %w", err)
	}
	var rootSec sourceSecrets
	if err := json.Unmarshal(rootRaw, &rootSec); err != nil || rootSec.MilvusRootPassword == "" {
		return errors.New("Milvus administrator credential unavailable")
	}
	appRaw, err := os.ReadFile(*appSecretPath)
	if err != nil {
		return fmt.Errorf("read application secrets: %w", err)
	}
	var appSec targetSecrets
	if err := json.Unmarshal(appRaw, &appSec); err != nil || appSec.MilvusAppPassword == "" {
		return errors.New("Milvus application credential unavailable")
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
	if !reg.Valid() || strings.EqualFold(reg.Database, "default") {
		return errors.New("computed target registration is invalid")
	}
	wantSchema, err := privateindex.PrivateSchema(reg)
	if err != nil {
		return fmt.Errorf("build target schema: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root, err := client.NewClient(ctx, client.Config{
		Address:  set.MilvusAddress,
		Username: "root",
		Password: rootSec.MilvusRootPassword,
	})
	if err != nil {
		return fmt.Errorf("connect Milvus root: %w", err)
	}
	defer root.Close()

	out := result{
		Database: reg.Database, Collection: reg.Collection,
		User: set.MilvusUser, Role: *roleName,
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
			return fmt.Errorf("create isolated database: %w", err)
		}
		out.DatabaseCreated = true
	}
	if err := root.UsingDatabase(ctx, reg.Database); err != nil {
		return fmt.Errorf("select isolated database: %w", err)
	}

	hasCollection, err := root.HasCollection(ctx, reg.Collection)
	if err != nil {
		return fmt.Errorf("check isolated collection: %w", err)
	}
	if !hasCollection {
		if err := root.CreateCollection(ctx, wantSchema, entity.DefaultShardNumber, client.WithConsistencyLevel(entity.ClStrong)); err != nil {
			return fmt.Errorf("create isolated collection: %w", err)
		}
		out.CollectionCreated = true
	}
	got, err := root.DescribeCollection(ctx, reg.Collection)
	if err != nil {
		return fmt.Errorf("describe isolated collection: %w", err)
	}
	if !privateindex.CompatibleSchema(got, wantSchema) {
		return errors.New("existing isolated collection schema is incompatible")
	}
	indexes, err := root.DescribeIndex(ctx, reg.Collection, "vector")
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "index not found") {
		return fmt.Errorf("describe isolated index: %w", err)
	}
	if len(indexes) == 0 {
		index, err := entity.NewIndexHNSW(entity.COSINE, 16, 200)
		if err != nil {
			return fmt.Errorf("build HNSW index: %w", err)
		}
		if err := root.CreateIndex(ctx, reg.Collection, "vector", index, false); err != nil {
			return fmt.Errorf("create isolated index: %w", err)
		}
		out.IndexCreated = true
	} else if len(indexes) != 1 || indexes[0] == nil ||
		indexes[0].IndexType() != entity.HNSW || indexes[0].Params()["metric_type"] != "COSINE" {
		return errors.New("existing isolated index is incompatible")
	}
	if err := root.LoadCollection(ctx, reg.Collection, false); err != nil {
		return fmt.Errorf("load isolated collection: %w", err)
	}
	loadState, err := root.GetLoadState(ctx, reg.Collection, nil)
	if err != nil || loadState != entity.LoadStateLoaded {
		return fmt.Errorf("isolated collection did not reach loaded state: %v", loadState)
	}
	out.CollectionLoaded = true

	users, err := root.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("list Milvus users: %w", err)
	}
	userExists := false
	for _, user := range users {
		if user.Name == set.MilvusUser {
			userExists = true
			break
		}
	}
	if !userExists {
		if err := root.CreateCredential(ctx, set.MilvusUser, appSec.MilvusAppPassword); err != nil {
			return fmt.Errorf("create isolated app user: %w", err)
		}
		out.UserCreated = true
	}
	roles, err := root.ListRoles(ctx)
	if err != nil {
		return fmt.Errorf("list Milvus roles: %w", err)
	}
	roleExists := false
	for _, role := range roles {
		if role.Name == *roleName {
			roleExists = true
			break
		}
	}
	if !roleExists {
		if err := root.CreateRole(ctx, *roleName); err != nil {
			return fmt.Errorf("create isolated role: %w", err)
		}
		out.RoleCreated = true
	}
	desc, err := root.DescribeUser(ctx, set.MilvusUser)
	if err != nil {
		return fmt.Errorf("describe isolated user: %w", err)
	}
	attached := false
	for _, role := range desc.Roles {
		if role == *roleName {
			attached = true
			break
		}
	}
	if !attached {
		if err := root.AddUserRole(ctx, set.MilvusUser, *roleName); err != nil {
			return fmt.Errorf("attach isolated role: %w", err)
		}
		out.RoleAttached = true
	}

	grants, err := root.ListGrants(ctx, *roleName, reg.Database)
	if err != nil {
		return fmt.Errorf("list isolated grants: %w", err)
	}
	have := map[string]bool{}
	for _, grant := range grants {
		have[grant.Object+"|"+grant.ObjectName+"|"+grant.PrivilegeName] = true
	}
	for _, privilege := range []string{
		"Query", "Search", "Insert", "Upsert", "Delete", "Load", "GetLoadState", "IndexDetail",
	} {
		if have["Collection|"+reg.Collection+"|"+privilege] {
			continue
		}
		if err := root.Grant(ctx, *roleName, entity.PriviledegeObjectTypeCollection, reg.Collection, privilege,
			entity.WithOperatePrivilegeDatabase(reg.Database)); err != nil {
			return fmt.Errorf("grant isolated collection privilege %s: %w", privilege, err)
		}
		out.GrantsCreated = true
	}
	if !have["Global|*|DescribeCollection"] {
		if err := root.Grant(ctx, *roleName, entity.PriviledegeObjectTypeGlobal, "*", "DescribeCollection",
			entity.WithOperatePrivilegeDatabase(reg.Database)); err != nil {
			return fmt.Errorf("grant isolated describe privilege: %w", err)
		}
		out.GrantsCreated = true
	}

	index, err := privateindex.OpenLocalProduction(ctx, reg, privateindex.LocalConnection{
		Address: set.MilvusAddress, Username: set.MilvusUser,
		Password: appSec.MilvusAppPassword, Timeout: 30 * time.Second,
	}, set.BatchSize)
	if err != nil {
		return fmt.Errorf("verify isolated production index: %w", err)
	}
	defer index.Close()
	out.ReadyCheckPassed = true

	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}
