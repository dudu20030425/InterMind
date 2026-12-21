package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"ai-eino-interview-agent/internal/config"
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"ai-eino-interview-agent/internal/infrastructure/localembedding"
	"ai-eino-interview-agent/internal/infrastructure/privateindex"
	projectrepo "ai-eino-interview-agent/internal/repository/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type secrets struct {
	MilvusAppPassword string `json:"milvus_app_password"`
}

type account struct {
	UserID uint64 `json:"user_id"`
}

type acceptance struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	Status    string `json:"version_status"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "verification_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	root := `D:\Liuhongyu\others\miashiba\deploy-opt123-20261219`
	cfg, err := config.LoadConfig(root + `\opt123-candidate\backend\config.yaml`)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		return fmt.Errorf("optimization02 local config is disabled")
	}
	var sec secrets
	if err := readJSON(root+`\runtime\secrets\opt123-secrets.json`, &sec); err != nil {
		return err
	}
	var accountData account
	if err := readJSON(root+`\runtime\secrets\opt123-test-account.json`, &accountData); err != nil {
		return err
	}
	var accepted acceptance
	if err := readJSON(root+`\runtime\diagnostics\opt2-acceptance.json`, &accepted); err != nil {
		return err
	}
	projectID, err := parseID(accepted.ProjectID)
	if err != nil {
		return fmt.Errorf("project id: %w", err)
	}
	versionID, err := parseID(accepted.VersionID)
	if err != nil {
		return fmt.Errorf("version id: %w", err)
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
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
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
	model, err := localembedding.Open(ctx, set.OllamaAddress, reg.Embedding, 20*time.Second)
	if err != nil {
		return fmt.Errorf("open local embedding: %w", err)
	}
	boundary, err := rag.NewLocalProductionBoundary(repo, accountData.UserID, index)
	if err != nil {
		return fmt.Errorf("production boundary: %w", err)
	}
	snapshot, err := boundary.PrepareProduction(ctx, projectID, versionID)
	if err != nil {
		return fmt.Errorf("prepare ready version: %w", err)
	}

	project, err := repo.GetProject(ctx, accountData.UserID, projectID)
	if err != nil {
		return fmt.Errorf("read project active version: %w", err)
	}
	if project.ActiveVersionID == nil || *project.ActiveVersionID != versionID {
		return fmt.Errorf("active version does not match READY version")
	}

	queryEmbedding, err := rag.NewLocalQueryEmbedding(boundary, model, 4096, 0, "", nil)
	if err != nil {
		return fmt.Errorf("query embedding binding: %w", err)
	}
	adapter, err := rag.NewLocalProductionAdapter(boundary, 10*time.Second)
	if err != nil {
		return fmt.Errorf("vector adapter: %w", err)
	}
	vectorRetriever, err := rag.NewVectorRetriever(queryEmbedding, adapter, 10*time.Second)
	if err != nil {
		return fmt.Errorf("vector retriever: %w", err)
	}
	keywordRetriever, err := rag.NewKeywordRetriever(boundary, 10*time.Second)
	if err != nil {
		return fmt.Errorf("keyword retriever: %w", err)
	}
	symbolRetriever, err := rag.NewSymbolRetriever(boundary, 10*time.Second)
	if err != nil {
		return fmt.Errorf("symbol retriever: %w", err)
	}
	hybrid, err := rag.NewHybridRetriever(vectorRetriever, keywordRetriever, symbolRetriever, 30*time.Second)
	if err != nil {
		return fmt.Errorf("hybrid retriever: %w", err)
	}

	request := d.CodeSearchRequest{
		QueryID:       "opt123-real-project-evidence-1",
		Purpose:       d.Verification,
		SemanticQuery: "message deduplication stale version handling bounded retries in order processing",
		Keywords:      []string{"dedup", "stale", "retry", "bounded", "order"},
		Claim:         "The order processing implementation deduplicates messages, rejects stale versions, and uses bounded retries.",
		RequiredEvidence: []d.EvidenceRole{
			d.Implementation,
			d.Condition,
		},
		Budget: d.DefaultSearchBudget(),
	}
	result, err := hybrid.RetrieveEvidence(ctx, snapshot, request, rag.EvidenceOptions{TokenLimit: 0, Trace: false})
	if err != nil {
		return fmt.Errorf("retrieve project evidence: %w", err)
	}
	paths := make([]string, 0)
	seen := map[string]bool{}
	allEvidenceVersionMatched := len(result.Evidence) > 0
	for _, evidence := range result.Evidence {
		if evidence.Location.VersionID != versionID {
			allEvidenceVersionMatched = false
		}
		if evidence.Location.Path != "" && !seen[evidence.Location.Path] {
			seen[evidence.Location.Path] = true
			paths = append(paths, evidence.Location.Path)
		}
	}
	sort.Strings(paths)

	negativeRequest := d.CodeSearchRequest{
		QueryID:       "opt123-real-project-evidence-negative-1",
		Purpose:       d.Verification,
		SemanticQuery: "Kubernetes workload deployment pods services replicas and manifests",
		Keywords:      []string{"kubernetes", "kubectl", "deployment", "pod"},
		Claim:         "Kubernetes workload deployment configuration in this project.",
		Budget:        d.DefaultSearchBudget(),
	}
	negativeResult, err := hybrid.RetrieveEvidence(ctx, snapshot, negativeRequest, rag.EvidenceOptions{TokenLimit: 0, Trace: false})
	if err != nil {
		return fmt.Errorf("retrieve negative evidence: %w", err)
	}
	negativePaths := make([]string, 0)
	negativeSeen := map[string]bool{}
	for _, evidence := range negativeResult.Evidence {
		if evidence.Location.Path != "" && !negativeSeen[evidence.Location.Path] {
			negativeSeen[evidence.Location.Path] = true
			negativePaths = append(negativePaths, evidence.Location.Path)
		}
	}
	sort.Strings(negativePaths)

	_, unreadyErr := boundary.PrepareProduction(ctx, projectID, 1)
	_, foreignErr := rag.NewLocalProductionBoundary(repo, accountData.UserID+1, index)
	foreignSnapshotBoundary, foreignBoundaryErr := rag.NewLocalProductionBoundary(repo, accountData.UserID+1, index)
	foreignDenied := foreignErr != nil
	if foreignBoundaryErr == nil {
		_, prepareErr := foreignSnapshotBoundary.PrepareProduction(ctx, projectID, versionID)
		foreignDenied = prepareErr != nil
	}

	fmt.Printf("READY_VERSION project_id=%d version_id=%d active_version_matches=true\n", projectID, versionID)
	fmt.Printf("FAILED_VERSION_DENIED %t\n", unreadyErr != nil)
	fmt.Printf("FOREIGN_OWNER_DENIED %t\n", foreignDenied)
	fmt.Printf("PROJECT_RETRIEVAL status=%s evidence_count=%d paths=%s\n",
		result.Status, len(result.Evidence), strings.Join(paths, ","))
	fmt.Printf("PROJECT_RETRIEVAL_LANES vector=%s keyword=%s symbol=%s embedding_calls=%d search_calls=%d evidence_version_matches=%t\n",
		result.Lanes[0].State, result.Lanes[1].State, result.Lanes[2].State,
		result.HybridMetrics.EmbeddingCalls, result.HybridMetrics.SearchCalls, allEvidenceVersionMatched)
	fmt.Printf("KUBERNETES_RETRIEVAL status=%s evidence_count=%d paths=%s\n",
		negativeResult.Status, len(negativeResult.Evidence), strings.Join(negativePaths, ","))
	if result.Status != d.Found || !seen["queue/order.go"] {
		return fmt.Errorf("expected queue/order.go project evidence was not returned")
	}
	return nil
}

func readJSON(path string, target any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func parseID(raw string) (uint64, error) {
	var value uint64
	if _, err := fmt.Sscan(raw, &value); err != nil || value == 0 {
		return 0, fmt.Errorf("invalid identifier")
	}
	return value, nil
}
