package indexing

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"context"
)

type GenerationStatus string

const (
	Staging   GenerationStatus = "staging"
	Ready     GenerationStatus = "ready"
	Published GenerationStatus = "published"
)

type ImportStatus string

const (
	Pending          ImportStatus = "pending"
	Executing        ImportStatus = "executing"
	RecoveryRequired ImportStatus = "recovery_required"
	Verified         ImportStatus = "verified"
)

type JournalStatus string

const (
	JournalPending  JournalStatus = "not_attempted"
	WriteIntent     JournalStatus = "write_intent"
	WriteUnknown    JournalStatus = "uncertain"
	SDKAcknowledged JournalStatus = "sdk_acknowledged"
	StorageVerified JournalStatus = "storage_verified"
)

type StoredRecord struct {
	ChunkID  domain.ChunkID `json:"chunk_id"`
	Content  string         `json:"content"`
	Metadata []byte         `json:"metadata"`
	Vector   []float32      `json:"vector"`
}
type JournalBatch struct {
	Start  int           `json:"start"`
	End    int           `json:"end"`
	Status JournalStatus `json:"status"`
}
type FrozenPlan struct {
	SchemaVersion  int            `json:"schema_version"`
	ImportID       string         `json:"import_id"`
	GenerationID   string         `json:"generation_id"`
	ManifestDigest string         `json:"manifest_digest"`
	Records        []StoredRecord `json:"records"`
	Batches        []JournalBatch `json:"batches"`
	Digest         string         `json:"digest"`
}
type ImportState struct {
	ImportID     string
	GenerationID string
	DocumentID   domain.DocumentID
	Version      uint64
	Status       ImportStatus
	Executor     uint64
	AttemptID    string // successful acquisition attempt bound to Executor
	Running      bool
	Recovery     bool
	Plan         *FrozenPlan
	PlanDigest   string // pinned once; recomputing a damaged plan's Digest is insufficient
	Batches      []JournalBatch
	LastCommand  string
}
type ImportSummary struct {
	ImportID string
	Status   ImportStatus
	Running  bool
	Version  uint64
}
type GenerationState struct {
	Manifest       GenerationManifest
	ManifestDigest string
	Version        uint64
	Status         GenerationStatus
	Writer         string
	Proof          string
	Imports        []ImportSummary
}
type ActiveGeneration struct {
	GenerationID string
	Version      uint64
}
type PublishRequest struct {
	GenerationID    string
	ExpectedVersion uint64
	ExpectedActive  ActiveGeneration
	Proof           string
}
type PublishReceipt struct {
	GenerationID      string
	Active            ActiveGeneration
	GenerationVersion uint64
}

type ChangeKind string

const (
	Acquire          ChangeKind = "acquire"
	AcquireRecovery  ChangeKind = "acquire_recovery"
	SavePlan         ChangeKind = "save_plan"
	SetIntent        ChangeKind = "set_intent"
	SetUnknown       ChangeKind = "set_unknown"
	SetAcknowledged  ChangeKind = "set_acknowledged"
	SetBatchVerified ChangeKind = "set_batch_verified"
	VerifyImport     ChangeKind = "verify_import"
	ReleaseWriter    ChangeKind = "release_writer"
)

type TaskChange struct {
	Kind            ChangeKind
	ImportID        string
	ExpectedVersion uint64
	Executor        uint64
	AttemptID       string // 32 random bytes encoded as 64 lowercase hex characters
	Batch           int
	Plan            *FrozenPlan
	Proof           string
}

// Each mutation is atomic and CAS-checked. Implementations must copy all mutable
// values at the boundary; read-modify-unconditional-save is not this contract.
type ImportRepository interface {
	Register(context.Context, GenerationManifest) (GenerationState, error)
	Generation(context.Context, string) (GenerationState, error)
	Task(context.Context, string) (ImportState, error)
	Change(context.Context, TaskChange) (ImportState, error)
	Seal(context.Context, string, uint64, string) (GenerationState, error)
	Publish(context.Context, PublishRequest) (PublishReceipt, error)
	Active(context.Context, domain.KnowledgeScope) (ActiveGeneration, error)
}

type VerificationTarget struct {
	Scope      domain.KnowledgeScope
	Database   string
	Collection string
	Profile    EmbeddingProfile
}
type StorageSnapshot struct {
	Database   string
	Collection string
	Complete   bool
	Records    []StoredRecord
}

// Snapshot must cover the ENTIRE collection with a consistent read, including
// unexpected/duplicate rows. Complete is an explicit trusted backend assertion,
// not a substitute for implementing real flush/consistency/full enumeration.
type VerificationBackend interface {
	Snapshot(context.Context, VerificationTarget) (StorageSnapshot, error)
}

// ApprovalBackend rechecks current trusted eligibility and the full declaration;
// immutable journal approval alone cannot detect an external revocation.
type ApprovalBackend interface {
	Check(context.Context, DocumentApproval) error
}
type ManagedResult struct {
	State               ImportState
	StateKnown          bool
	ExecutionToken      uint64 // fixed ownership acquired by THIS operation
	AttemptID           string // THIS call's attempt, even when acquisition is unknown
	SDKConfirmedBatches []int
}

const ErrAttemptID indexError = "indexing: unable to establish execution attempt identity"
