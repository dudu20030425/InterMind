package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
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
	MilvusAppPassword string `json:"milvus_app_password"`
}

type endpoint struct {
	address, username, password, database, collection string
	embedding                                         p.EmbeddingSpec
	target                                            p.IndexTarget
}

type summary struct {
	SourceDatabase       string `json:"source_database"`
	SourceCollection     string `json:"source_collection"`
	TargetDatabase       string `json:"target_database,omitempty"`
	TargetCollection     string `json:"target_collection,omitempty"`
	BuildID              string `json:"build_id"`
	ManifestHash         string `json:"manifest_hash"`
	SourceTotalRows      int    `json:"source_total_rows"`
	SourceTotalIDHash    string `json:"source_total_id_sha256"`
	SourceSelectedRows   int    `json:"source_selected_rows"`
	SourceSelectedIDHash string `json:"source_selected_id_sha256"`
	TargetRows           int    `json:"target_rows,omitempty"`
	TargetIDHash         string `json:"target_id_sha256,omitempty"`
	UpsertAcks           int    `json:"upsert_acks,omitempty"`
	MatchesSource        bool   `json:"matches_source"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "latency_index_copy_failed:", err)
		os.Exit(1)
	}
}

func run() error {
	sourceConfig := flag.String("source-config", "", "original backend config.yaml (read-only)")
	sourceSecret := flag.String("source-secret", "", "original runtime secrets JSON (read-only)")
	targetConfig := flag.String("target-config", "", "latency backend config.yaml")
	targetSecret := flag.String("target-secret", "", "latency runtime secrets JSON")
	inspectOnly := flag.Bool("inspect-source-only", false, "read source index metadata only")
	owner := flag.Uint64("owner", 0, "trusted owner id")
	project := flag.Uint64("project", 0, "trusted project id")
	version := flag.Uint64("version", 0, "trusted project version id")
	buildID := flag.String("build-id", "", "published build id")
	manifestHash := flag.String("manifest-hash", "", "published manifest hash")
	flag.Parse()
	if strings.TrimSpace(*sourceConfig) == "" || strings.TrimSpace(*sourceSecret) == "" ||
		*owner == 0 || *project == 0 || *version == 0 || !p.Hash(*buildID).Valid() ||
		!p.Hash(*manifestHash).Valid() {
		return errors.New("required valid flags: --source-config --source-secret --owner --project --version --build-id --manifest-hash")
	}
	source, err := loadEndpoint(*sourceConfig, *sourceSecret)
	if err != nil {
		return fmt.Errorf("source endpoint: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sourceClient, err := client.NewClient(ctx, client.Config{
		Address: source.address, DBName: source.database,
		Username: source.username, Password: source.password,
	})
	if err != nil {
		return fmt.Errorf("connect source Milvus: %w", err)
	}
	defer sourceClient.Close()

	total, totalHash, err := collectionIDSummary(ctx, sourceClient, source.collection, `id != ""`)
	if err != nil {
		return fmt.Errorf("summarize original collection: %w", err)
	}
	filter := scopedFilter(*owner, *project, *version, *buildID)
	records, selectedHash, err := readBuild(ctx, sourceClient, source, filter, *owner, *project, *version, *buildID, *manifestHash)
	if err != nil {
		return fmt.Errorf("read source build: %w", err)
	}
	if len(records) == 0 {
		return errors.New("source build has zero rows")
	}
	out := summary{
		SourceDatabase: source.database, SourceCollection: source.collection,
		BuildID: strings.ToLower(*buildID), ManifestHash: strings.ToLower(*manifestHash),
		SourceTotalRows: total, SourceTotalIDHash: totalHash,
		SourceSelectedRows: len(records), SourceSelectedIDHash: selectedHash,
	}
	if *inspectOnly {
		return printSummary(out)
	}
	if strings.TrimSpace(*targetConfig) == "" || strings.TrimSpace(*targetSecret) == "" {
		return errors.New("target flags are required unless --inspect-source-only is set")
	}
	target, err := loadEndpoint(*targetConfig, *targetSecret)
	if err != nil {
		return fmt.Errorf("target endpoint: %w", err)
	}
	if source.database == target.database && source.collection == target.collection {
		return errors.New("source and target Milvus namespaces must be distinct")
	}
	out.TargetDatabase, out.TargetCollection = target.database, target.collection
	targetClient, err := client.NewClient(ctx, client.Config{
		Address: target.address, DBName: target.database,
		Username: target.username, Password: target.password,
	})
	if err != nil {
		return fmt.Errorf("connect target Milvus: %w", err)
	}
	defer targetClient.Close()

	const batchSize = 64
	for start := 0; start < len(records); start += batchSize {
		end := start + batchSize
		if end > len(records) {
			end = len(records)
		}
		batch := records[start:end]
		ack, err := targetClient.Upsert(ctx, target.collection, "", privateindex.Columns(batch, target.embedding.Dimension, true)...)
		if err != nil {
			return fmt.Errorf("upsert target batch %d: %w", start/batchSize+1, err)
		}
		if ack == nil || ack.Name() != "id" || ack.Type() != entity.FieldTypeVarChar || ack.Len() != len(batch) {
			return fmt.Errorf("target batch %d returned invalid ack", start/batchSize+1)
		}
		for i := range batch {
			id, e := ack.GetAsString(i)
			if e != nil || id != batch[i].VectorID {
				return fmt.Errorf("target batch %d ack id mismatch", start/batchSize+1)
			}
		}
		out.UpsertAcks += ack.Len()
	}

	targetRows, targetHash, err := collectionIDSummary(ctx, targetClient, target.collection, `id != ""`)
	if err != nil {
		return fmt.Errorf("summarize target collection: %w", err)
	}
	out.TargetRows, out.TargetIDHash = targetRows, targetHash
	out.MatchesSource = targetRows == len(records) && targetHash == selectedHash
	if !out.MatchesSource {
		return errors.New("target collection does not exactly match copied source build")
	}
	return printSummary(out)
}

func loadEndpoint(configPath, secretPath string) (endpoint, error) {
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return endpoint{}, err
	}
	set := cfg.Optimization02.Local
	if set == nil || !cfg.Optimization02.Enabled {
		return endpoint{}, errors.New("optimization02 local config unavailable")
	}
	raw, err := os.ReadFile(secretPath)
	if err != nil {
		return endpoint{}, err
	}
	var sec secrets
	if err := json.Unmarshal(raw, &sec); err != nil || sec.MilvusAppPassword == "" {
		return endpoint{}, errors.New("Milvus app credential unavailable")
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
	if !reg.Valid() {
		return endpoint{}, errors.New("invalid Milvus endpoint registration")
	}
	return endpoint{
		address: set.MilvusAddress, username: set.MilvusUser, password: sec.MilvusAppPassword,
		database: set.MilvusDB, collection: set.Collection, embedding: reg.Embedding, target: reg.Target,
	}, nil
}

func scopedFilter(owner, project, version uint64, buildID string) string {
	return fmt.Sprintf(`owner_id == "%d" && project_id == "%d" && project_version_id == "%d" && build_id == "%s"`,
		owner, project, version, strings.ToLower(buildID))
}

func collectionIDSummary(ctx context.Context, c client.Client, collection, filter string) (int, string, error) {
	cols, err := c.Query(ctx, collection, nil, filter, []string{"id"}, client.WithLimit(16384),
		client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return 0, "", err
	}
	if len(cols) != 1 || cols[0] == nil || cols[0].Name() != "id" || cols[0].Type() != entity.FieldTypeVarChar {
		return 0, "", errors.New("unexpected id query result")
	}
	ids := make([]string, cols[0].Len())
	for i := range ids {
		id, err := cols[0].GetAsString(i)
		if err != nil || !p.Hash(id).Valid() {
			return 0, "", errors.New("invalid id in Milvus result")
		}
		ids[i] = id
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
	}
	return len(ids), hex.EncodeToString(h.Sum(nil)), nil
}

func readBuild(
	ctx context.Context,
	c client.Client,
	src endpoint,
	filter string,
	owner, project, version uint64,
	buildID, manifestHash string,
) ([]p.VectorRecord, string, error) {
	fields := []string{
		"id", "chunk_id", "owner_id", "project_id", "project_version_id",
		"build_id", "manifest_hash", "embedding_input_hash", "embedding_profile", "vector",
	}
	cols, err := c.Query(ctx, src.collection, nil, filter, fields, client.WithLimit(8193),
		client.WithSearchQueryConsistencyLevel(entity.ClStrong))
	if err != nil {
		return nil, "", err
	}
	if len(cols) == 0 {
		return []p.VectorRecord{}, emptyEventHash(), nil
	}
	if len(cols) != len(fields) {
		return nil, "", errors.New("unexpected source column count")
	}
	byName := map[string]entity.Column{}
	n := -1
	for _, col := range cols {
		if col == nil || byName[col.Name()] != nil {
			return nil, "", errors.New("invalid or duplicate source column")
		}
		byName[col.Name()] = col
		if n < 0 {
			n = col.Len()
		}
		if col.Len() != n {
			return nil, "", errors.New("source column length mismatch")
		}
	}
	vectors, ok := byName["vector"].(*entity.ColumnFloatVector)
	if !ok || vectors.Dim() != src.embedding.Dimension {
		return nil, "", errors.New("source vector column dimension mismatch")
	}
	expected := p.IndexBuild{
		Scope:        p.Scope{OwnerID: owner, ProjectID: project, VersionID: version},
		BuildID:      p.Hash(buildID),
		ManifestHash: p.Hash(manifestHash),
		Embedding:    src.embedding,
		Target:       src.target,
	}
	records := make([]p.VectorRecord, 0, n)
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		values := map[string]string{}
		for name := range byName {
			if name == "vector" {
				continue
			}
			value, e := byName[name].GetAsString(i)
			if e != nil {
				return nil, "", fmt.Errorf("read source metadata column %s", name)
			}
			values[name] = value
		}
		rec := p.VectorRecord{
			VectorID: values["id"], ChunkID: values["chunk_id"],
			OwnerID: values["owner_id"], ProjectID: values["project_id"], VersionID: values["project_version_id"],
			BuildID: p.Hash(values["build_id"]), ManifestHash: p.Hash(values["manifest_hash"]),
			EmbeddingInputHash: p.Hash(values["embedding_input_hash"]), EmbeddingProfile: values["embedding_profile"],
			Vector: append([]float32(nil), vectors.Data()[i]...), Visible: true,
		}
		if !privateindex.ValidRecord(expected, rec) ||
			strconv.FormatUint(owner, 10) != rec.OwnerID ||
			strconv.FormatUint(project, 10) != rec.ProjectID ||
			strconv.FormatUint(version, 10) != rec.VersionID {
			return nil, "", fmt.Errorf("source record %d failed immutable binding", i)
		}
		records = append(records, rec)
		ids = append(ids, rec.VectorID)
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
	}
	return records, hex.EncodeToString(h.Sum(nil)), nil
}

func emptyEventHash() string {
	sum := sha256.Sum256(nil)
	return hex.EncodeToString(sum[:])
}

func printSummary(out summary) error {
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}
