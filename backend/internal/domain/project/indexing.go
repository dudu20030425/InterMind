package project

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	ErrIndexIntegrity          = errors.New("private index integrity invalid")
	ErrIndexTemporary          = errors.New("private index operation unconfirmed")
	ErrEmbeddingConsent        = errors.New("external embedding consent required")
	ErrProductionIndexDisabled = errors.New("production private index capability not verified")
	ErrEmptyIndex              = errors.New("no indexable source content")
)

// These contracts describe logical private records, not a validated Milvus schema.
type EmbeddingSpec struct {
	Adapter, Model, Revision, InputPolicy                  string
	Dimension, MaxInputBytes, MaxBatchItems, MaxBatchBytes int
	Fixture, External                                      bool
}

func (s EmbeddingSpec) Validate() error {
	if s.Adapter == "" || s.Model == "" || s.Revision == "" || strings.EqualFold(s.Revision, "latest") || s.InputPolicy != "raw-input-v1" || s.Dimension < 1 || s.Dimension > 4096 || s.MaxInputBytes < 1 || s.MaxBatchItems < 1 || s.MaxBatchItems > 64 || s.MaxBatchBytes < s.MaxInputBytes {
		return ErrInvalid
	}
	return nil
}
func indexHash(v any) Hash              { b, _ := json.Marshal(v); return HashBytes(b) }
func (s EmbeddingSpec) Profile() string { return "private-raw-input-v1:" + string(indexHash(s)) }
func CheckEmbeddingUse(s EmbeddingSpec, consent bool) error {
	if s.Validate() != nil {
		return ErrInvalid
	}
	if s.External && !consent {
		return ErrEmbeddingConsent
	}
	if !s.Fixture || s.External {
		return ErrProductionIndexDisabled
	}
	return nil
}

type EmbeddingInput struct {
	ChunkID   string
	InputHash Hash
	Text      string
}
type EmbeddingOutput struct {
	ChunkID   string
	InputHash Hash
	Vector    []float32
}
type Embedder interface {
	Spec() EmbeddingSpec
	Embed(context.Context, []EmbeddingInput) ([]EmbeddingOutput, error)
}
type IndexTarget struct {
	Name    string
	Fixture bool
}

func (t IndexTarget) Valid() bool {
	return t.Name != "" && len(t.Name) <= 128 && !strings.ContainsAny(t.Name, "\x00\r\n")
}

type IndexBuild struct {
	Scope                                            Scope
	BuildID, ManifestHash, ParseHash, DerivationHash Hash
	ParserProfile, SplitterProfile                   string
	Embedding                                        EmbeddingSpec
	Target                                           IndexTarget
}
type IndexExecution struct {
	JobExecution
	BuildID Hash
}

func (e IndexExecution) Valid() bool { return e.JobExecution.Valid() && e.BuildID.Valid() }

type IndexClaim struct {
	Execution     IndexExecution
	Build         IndexBuild
	IndexAttempts uint32
}

func NewBuildID(e JobExecution) Hash {
	return indexHash(struct {
		Protocol  string
		Execution JobExecution
	}{"private-index-build-v1", e})
}
func VectorIdentity(build Hash, chunk string) string {
	return string(indexHash(struct {
		Protocol string
		Build    Hash
		Chunk    string
	}{"private-vector-v1", build, chunk}))
}

type VectorRecord struct {
	VectorID, ChunkID, OwnerID, ProjectID, VersionID string
	BuildID, ManifestHash, EmbeddingInputHash        Hash
	EmbeddingProfile                                 string
	Vector                                           []float32
	Visible                                          bool
}
type IndexAdapter interface {
	Target() IndexTarget
	Upsert(context.Context, IndexBuild, []VectorRecord) error
	Inspect(context.Context, IndexBuild) ([]VectorRecord, error)
	// Delete all builds, including unknown/failed/partial builds, for this owner/project.
	DeleteProject(context.Context, uint64, uint64) error
}

func ValidVector(v []float32, dimension int) bool {
	if len(v) != dimension {
		return false
	}
	nonzero := false
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return false
		}
		nonzero = nonzero || x != 0
	}
	return nonzero
}

type IndexEntry struct {
	VectorID, ChunkID string
	InputHash         Hash
}
type IndexManifest struct {
	Build    IndexBuild
	Expected int
	SetHash  Hash
}

func NewIndexManifest(b IndexBuild, chunks []Chunk) (IndexManifest, []IndexEntry, error) {
	entries := []IndexEntry{}
	seen := map[string]bool{}
	for _, c := range chunks {
		if !c.Indexable {
			continue
		}
		if seen[c.ChunkID] || c.VersionID != b.Scope.VersionID || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != c.ContentHash {
			return IndexManifest{}, nil, ErrIndexIntegrity
		}
		seen[c.ChunkID] = true
		entries = append(entries, IndexEntry{VectorIdentity(b.BuildID, c.ChunkID), c.ChunkID, *c.EmbeddingInputHash})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].VectorID < entries[j].VectorID })
	if len(entries) == 0 {
		return IndexManifest{}, nil, ErrEmptyIndex
	}
	return IndexManifest{b, len(entries), indexHash(entries)}, entries, nil
}
func VerifyIndexRecords(m IndexManifest, entries []IndexEntry, records []VectorRecord) error {
	if len(records) != m.Expected || m.Expected != len(entries) || indexHash(entries) != m.SetHash {
		return ErrIndexIntegrity
	}
	expected := map[string]IndexEntry{}
	for _, e := range entries {
		expected[e.VectorID] = e
	}
	b := m.Build
	for _, r := range records {
		e, ok := expected[r.VectorID]
		if !ok || r.ChunkID != e.ChunkID || r.BuildID != b.BuildID || r.ManifestHash != b.ManifestHash || r.OwnerID != strconv.FormatUint(b.Scope.OwnerID, 10) || r.ProjectID != strconv.FormatUint(b.Scope.ProjectID, 10) || r.VersionID != strconv.FormatUint(b.Scope.VersionID, 10) || r.EmbeddingInputHash != e.InputHash || r.EmbeddingProfile != b.Embedding.Profile() || !r.Visible || !ValidVector(r.Vector, b.Embedding.Dimension) {
			return ErrIndexIntegrity
		}
		delete(expected, r.VectorID)
	}
	if len(expected) != 0 {
		return ErrIndexIntegrity
	}
	return nil
}

type IndexingMarker struct {
	Attempts         uint32
	Current          IndexBuild
	PublishedBuildID Hash
	Manifest         *IndexManifest
}
type CleanupMarker struct {
	Targets      []IndexTarget
	Rescannable  bool
	MySQLCleaned bool
	Passes       uint32
	LastError    string
}
type CleanupPlan struct {
	OwnerID, ProjectID uint64
	Targets            []IndexTarget
}
