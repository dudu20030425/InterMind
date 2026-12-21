package main

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"ai-eino-interview-agent/internal/perfdiag"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	"ai-eino-interview-agent/internal/service/project/application"
	mysql "github.com/go-sql-driver/mysql"
)

type localProjectStartup struct {
	schema, ollama string
	registration   privateindex.Registration
	connection     privateindex.LocalConnection
	batch          int
}

func loopbackPort(address string) int {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	n, parse := strconv.Atoi(port)
	if err != nil || parse != nil || n < 1 || n > 65535 || ip == nil || !ip.IsLoopback() {
		return 0
	}
	return n
}

// preflight runs before the usual MySQL initialization (which auto-migrates
// base tables). No incomplete production configuration may touch shared DBs.
func preflightLocalProjects(cfg *config.Config, milvusPassword string) (*localProjectStartup, error) {
	if !cfg.Optimization02.Enabled {
		return nil, nil
	}
	set := cfg.Optimization02.Local

	if set == nil || cfg.Host != "127.0.0.1" || cfg.Port < 20000 || cfg.Port > 65535 ||
		!projectrepo.IsLocalSchemaName(set.Schema) || milvusPassword == "" || !strings.HasPrefix(set.MilvusDB, "opt123_") ||
		!strings.HasPrefix(set.MilvusUser, "opt123_") || set.BatchSize < 1 || set.BatchSize > 16 {
		return nil, p.ErrProductionIndexDisabled
	}
	dsn, err := mysql.ParseDSN(cfg.Database.DSN)
	redisPort := loopbackPort(cfg.Redis.Addr)
	if err != nil || dsn.Net != "tcp" || loopbackPort(dsn.Addr) < 20000 || dsn.DBName != set.Schema ||
		!strings.HasPrefix(dsn.User, "opt123_") || dsn.Passwd == "" || !dsn.ParseTime || dsn.Loc != time.UTC ||
		redisPort < 20000 || cfg.Redis.Password == "" || cfg.Redis.DB != 0 {
		return nil, p.ErrProductionIndexDisabled
	}
	ports := []int{cfg.Port, loopbackPort(dsn.Addr), redisPort, loopbackPort(set.MilvusAddress), loopbackPort(set.OllamaAddress)}
	seen := map[int]bool{}
	for _, port := range ports {
		if port == 0 || seen[port] {
			return nil, p.ErrProductionIndexDisabled
		}
		seen[port] = true
	}
	reg := privateindex.Registration{
		Target: p.IndexTarget{Name: set.Target}, Database: set.MilvusDB, Collection: set.Collection,
		Embedding: p.EmbeddingSpec{Adapter: localembedding.Adapter, Model: set.Model, Revision: set.Digest, InputPolicy: "raw-input-v1",
			Dimension: set.Dimension, MaxInputBytes: set.MaxInputBytes, MaxBatchItems: set.BatchSize, MaxBatchBytes: set.MaxBatchBytes, External: true},
	}
	if !reg.Valid() || !p.Hash(set.Digest).Valid() || reg.Embedding.MaxBatchBytes > 1<<20 {
		return nil, p.ErrProductionIndexDisabled
	}
	return &localProjectStartup{schema: set.Schema, ollama: set.OllamaAddress, registration: reg,
		connection: privateindex.LocalConnection{Address: set.MilvusAddress, Username: set.MilvusUser, Password: milvusPassword, Timeout: perfdiag.MilvusOperationTimeout},
		batch:      set.BatchSize}, nil
}

func readLocalProjectStartup(cfg *config.Config) (*localProjectStartup, error) {
	return preflightLocalProjects(cfg, os.Getenv("OPT123_PRIVATE_MILVUS_PASSWORD"))
}

func (s *localProjectStartup) open(ctx context.Context, repository *projectrepo.MySQL) (*application.Runtime, *privateindex.LocalProduction, *localembedding.LocalOllama, error) {
	if err := repository.VerifyLocalSchema(ctx, s.schema); err != nil {
		return nil, nil, nil, err
	}
	index, err := privateindex.OpenLocalProduction(ctx, s.registration, s.connection, s.batch)
	if err != nil {
		return nil, nil, nil, err
	}
	model, err := localembedding.Open(ctx, s.ollama, s.registration.Embedding, perfdiag.OllamaTimeout)
	if err != nil {
		_ = index.Close()
		return nil, nil, nil, err
	}
	cfg := application.DefaultConfig()
	cfg.IndexWorker.BatchSize = s.batch
	rt, err := application.NewProduction(ctx, application.ProductionDependencies{Repository: repository, Index: index, Embedding: model, Schema: s.schema, Config: cfg})
	if err != nil {
		_ = index.Close()
		return nil, nil, nil, err
	}
	return rt, index, model, nil
}
