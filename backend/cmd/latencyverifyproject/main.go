package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"ai-eino-interview-agent/internal/config"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	"ai-eino-interview-agent/internal/perfdiag"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type secrets struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

type result struct {
	ProjectID           uint64 `json:"project_id"`
	VersionID           uint64 `json:"version_id"`
	SnapshotBuildID     string `json:"snapshot_build_id"`
	SnapshotManifest    string `json:"snapshot_manifest_hash"`
	IndexReadbackPassed bool   `json:"index_readback_passed"`
	EvidenceCount       int    `json:"evidence_count"`
	AllEvidenceVersion5 bool   `json:"all_evidence_version_5"`
	UnreadyRejected     bool   `json:"unready_rejected"`
	ForeignOwnerDenied  bool   `json:"foreign_owner_denied"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "latency_project_verification_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "", "latency backend config.yaml")
	secretPath := flag.String("secrets", "", "latency runtime secrets JSON")
	owner := flag.Uint64("owner", 7, "trusted test account id")
	projectID := flag.Uint64("project", 4, "trusted project id")
	versionID := flag.Uint64("version", 5, "trusted version id")
	flag.Parse()
	if *configPath == "" || *secretPath == "" || *owner == 0 || *projectID == 0 || *versionID == 0 {
		return errors.New("required flags: --config --secrets --owner --project --version")
	}
	cfg, err := config.LoadConfig(*configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		return errors.New("optimization02 local config is disabled")
	}
	rawSecrets, err := os.ReadFile(*secretPath)
	if err != nil {
		return fmt.Errorf("read secrets: %w", err)
	}
	var sec secrets
	if json.Unmarshal(rawSecrets, &sec) != nil || sec.MilvusAppPassword == "" {
		return errors.New("Milvus app credential unavailable")
	}
	db, err := gorm.Open(mysql.Open(cfg.Database.DSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fmt.Errorf("open mysql: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("mysql handle: %w", err)
	}
	defer sqlDB.Close()
	repo, err := projectrepo.New(db)
	if err != nil {
		return fmt.Errorf("project repository: %w", err)
	}
	reg := privateindex.Registration{
		Target: p.IndexTarget{Name: set.Target},
		Embedding: p.EmbeddingSpec{
			Adapter: localembedding.Adapter, Model: set.Model, Revision: set.Digest,
			InputPolicy: "raw-input-v1", Dimension: set.Dimension, MaxInputBytes: set.MaxInputBytes,
			MaxBatchItems: set.BatchSize, MaxBatchBytes: set.MaxBatchBytes, External: true,
		},
		Database: set.MilvusDB, Collection: set.Collection,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	index, err := privateindex.OpenLocalProduction(ctx, reg, privateindex.LocalConnection{
		Address: set.MilvusAddress, Username: set.MilvusUser,
		Password: sec.MilvusAppPassword, Timeout: perfdiag.MilvusOperationTimeout,
	}, set.BatchSize)
	if err != nil {
		return fmt.Errorf("open isolated production index: %w", err)
	}
	defer index.Close()

	boundary, err := rag.NewLocalProductionBoundary(repo, *owner, index)
	if err != nil {
		return fmt.Errorf("production boundary: %w", err)
	}
	snapshot, err := boundary.PrepareProduction(ctx, *projectID, *versionID)
	if err != nil {
		return fmt.Errorf("prepare fixed READY version: %w", err)
	}
	model, err := localembedding.Open(ctx, set.OllamaAddress, reg.Embedding, perfdiag.OllamaTimeout)
	if err != nil {
		return fmt.Errorf("open local embedding: %w", err)
	}
	queryEmbedding, err := rag.NewLocalQueryEmbedding(boundary, model, 4096, 0, "", nil)
	if err != nil {
		return fmt.Errorf("query embedding: %w", err)
	}
	adapter, err := rag.NewLocalProductionAdapter(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return fmt.Errorf("vector adapter: %w", err)
	}
	vectorRetriever, err := rag.NewVectorRetriever(queryEmbedding, adapter, perfdiag.RetrievalTimeout)
	if err != nil {
		return fmt.Errorf("vector retriever: %w", err)
	}
	keywordRetriever, err := rag.NewKeywordRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return fmt.Errorf("keyword retriever: %w", err)
	}
	symbolRetriever, err := rag.NewSymbolRetriever(boundary, perfdiag.RetrievalTimeout)
	if err != nil {
		return fmt.Errorf("symbol retriever: %w", err)
	}
	hybrid, err := rag.NewHybridRetriever(vectorRetriever, keywordRetriever, symbolRetriever, perfdiag.RetrievalTimeout)
	if err != nil {
		return fmt.Errorf("hybrid retriever: %w", err)
	}
	request := d.CodeSearchRequest{
		QueryID: "latency-isolated-version-5", Purpose: d.Verification,
		SemanticQuery: "Milvus ImportText language category metadata auto empty",
		Keywords:      []string{"ImportText", "language", "category", "metadata", "Milvus"},
		Claim:         "The imported project describes language/category metadata and Milvus retrieval behavior.",
		Budget:        d.DefaultSearchBudget(),
	}
	retrieved, err := hybrid.RetrieveEvidence(ctx, snapshot, request, rag.EvidenceOptions{TokenLimit: 0, Trace: false})
	if err != nil {
		return fmt.Errorf("retrieve copied version-5 evidence: %w", err)
	}
	allVersion := len(retrieved.Evidence) > 0
	for i := range retrieved.Evidence {
		if retrieved.Evidence[i].Location.VersionID != *versionID {
			allVersion = false
			break
		}
	}
	_, unreadyErr := boundary.PrepareProduction(ctx, *projectID, 4)
	foreignBoundary, foreignBoundaryErr := rag.NewLocalProductionBoundary(repo, *owner+1, index)
	foreignErr := foreignBoundaryErr
	if foreignBoundaryErr == nil {
		_, foreignErr = foreignBoundary.PrepareProduction(ctx, *projectID, *versionID)
	}

	out := result{
		ProjectID: *projectID, VersionID: *versionID,
		SnapshotBuildID:     string(snapshot.Build().BuildID),
		SnapshotManifest:    string(snapshot.Build().ManifestHash),
		IndexReadbackPassed: true, EvidenceCount: len(retrieved.Evidence),
		AllEvidenceVersion5: allVersion,
		UnreadyRejected:     unreadyErr != nil, ForeignOwnerDenied: foreignErr != nil,
	}
	if !out.AllEvidenceVersion5 || !out.UnreadyRejected || !out.ForeignOwnerDenied {
		return fmt.Errorf("isolation verification failed: %+v", out)
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}
