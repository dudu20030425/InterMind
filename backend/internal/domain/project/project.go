// Package project defines immutable source snapshot contracts. Scope is supplied
// by a trusted authenticated caller; constructing a Scope is not authentication.
package project

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid project data")

type Hash string

func HashBytes(b []byte) Hash { h := sha256.Sum256(b); return Hash(hex.EncodeToString(h[:])) }
func (h Hash) Valid() bool {
	b, e := hex.DecodeString(string(h))
	return e == nil && len(b) == 32 && string(h) == strings.ToLower(string(h))
}

type Scope struct{ OwnerID, ProjectID, VersionID uint64 }

func (s Scope) Valid() bool { return s.OwnerID > 0 && s.ProjectID > 0 && s.VersionID > 0 }

type ByteSpan struct{ StartByte, EndByte uint64 }

// Empty intervals are valid locations; chunks require nonempty intervals.
func (s ByteSpan) Valid(size uint64) bool { return s.StartByte <= s.EndByte && s.EndByte <= size }
func (s ByteSpan) Slice(raw []byte) ([]byte, error) {
	if !s.Valid(uint64(len(raw))) {
		return nil, ErrInvalid
	}
	return raw[s.StartByte:s.EndByte], nil
}

type Locator struct {
	VersionID, FileID uint64
	Path              string
	FileHash          Hash
	ByteSpan
	ContentHash Hash
}

type VersionStatus string

const (
	Pending    VersionStatus = "PENDING"
	Processing VersionStatus = "PROCESSING"
	Ready      VersionStatus = "READY"
	Failed     VersionStatus = "FAILED"
)

type Project struct {
	CreationRequestKey   *string
	ProjectID, OwnerID   uint64
	Name                 string
	ActiveVersionID      *uint64
	CreatedAt, UpdatedAt time.Time
	DeletedAt            *time.Time
}
type ProjectVersion struct {
	ExternalModelConsent                             bool
	FilterProfile                                    *string
	VersionID, ProjectID, VersionNo                  uint64
	ManifestHash                                     *Hash
	ParserProfile, SplitterProfile, EmbeddingProfile *string
	Status                                           VersionStatus
	Counts, Diagnostics                              []byte // nullable JSON; diagnostics must exclude private source/secrets
	CreatedAt                                        time.Time
	ReadyAt, DeletedAt                               *time.Time
}
type Disposition string

const (
	Included Disposition = "included"
	Excluded Disposition = "excluded"
)

type ParseStatus string

const (
	ParsePending  ParseStatus = "PENDING"
	ParseParsed   ParseStatus = "PARSED"
	ParseFallback ParseStatus = "FALLBACK"
	ParseSkipped  ParseStatus = "SKIPPED"
	ParseFailed   ParseStatus = "FAILED"
)

type ProjectFile struct {
	FileID, VersionID uint64
	Path              string // already canonical relative UTF-8 path; never normalized here
	PathHash          Hash
	Language          string
	ByteSize          uint64
	ContentHash       *Hash  // excluded metadata may be unknown
	RawContent        []byte // nil for excluded; included empty file is a nonnil empty slice
	Disposition       Disposition
	ExclusionReason   *string
	ParseStatus       ParseStatus
}

func (f ProjectFile) Validate() error {
	if f.VersionID == 0 || len(f.Path) == 0 || len(f.Path) > 512 || !utf8.ValidString(f.Path) || strings.ContainsAny(f.Path, "\\\x00") || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, ":") || f.PathHash != HashBytes([]byte(f.Path)) {
		return ErrInvalid
	}
	for _, p := range strings.Split(f.Path, "/") {
		if p == "" || p == "." || p == ".." {
			return ErrInvalid
		}
	}
	switch f.ParseStatus {
	case ParsePending, ParseParsed, ParseFallback, ParseSkipped, ParseFailed:
	default:
		return ErrInvalid
	}
	if f.ContentHash != nil && !f.ContentHash.Valid() {
		return ErrInvalid
	}
	switch f.Disposition {
	case Included:
		if f.RawContent == nil || !utf8.Valid(f.RawContent) || f.ByteSize != uint64(len(f.RawContent)) || f.ContentHash == nil || *f.ContentHash != HashBytes(f.RawContent) || f.ExclusionReason != nil {
			return ErrInvalid
		}
	case Excluded:
		if f.RawContent != nil || f.ExclusionReason == nil || strings.TrimSpace(*f.ExclusionReason) == "" || f.ParseStatus != ParseSkipped {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

type Symbol struct {
	SymbolID, VersionID, FileID                         uint64
	Kind, ShortName, QualifiedName, Signature, Receiver string
	ParentSymbolID                                      *uint64
	ByteSpan
}
type Resolution string

// Exact is a static binding, never proof of a runtime invocation.
const (
	Exact      Resolution = "exact"
	Candidate  Resolution = "candidate"
	Unresolved Resolution = "unresolved"
)

type Occurrence struct {
	OccurrenceID, VersionID, FileID uint64
	SourceSymbolID, TargetSymbolID  *uint64
	TargetText, Kind                string
	ByteSpan
	Resolution Resolution
}
type IndexState string

const (
	IndexPending IndexState = "PENDING"
	Indexed      IndexState = "INDEXED"
	IndexFailed  IndexState = "FAILED"
	IndexSkipped IndexState = "SKIPPED"
)

type Chunk struct {
	ChunkID           string // lower-case 64hex, versioned SHA-256 identity; derivation in Stage2.4
	VersionID, FileID uint64
	ParentSymbolID    *uint64
	Ordinal           uint64
	ByteSpan
	ContentHash        Hash // hash of exact original span bytes
	SplitterVersion    string
	Indexable          bool
	EmbeddingInputHash *Hash // future actual embedding input, not original content hash
	IndexState         IndexState
}
type JobStatus string

const (
	JobPending   JobStatus = "PENDING"
	JobRunning   JobStatus = "RUNNING"
	JobSucceeded JobStatus = "SUCCEEDED"
	JobFailed    JobStatus = "FAILED"
)

type ImportJob struct {
	JobID, VersionID, ProjectID, OwnerID uint64
	RequestKey                           *string // nil = no cross-request idempotency; scope: owner/project/key
	RequestFingerprint                   Hash
	Status                               JobStatus
	Phase                                string
	Attempts                             uint32
	NextRunAt                            *time.Time
	LeaseToken                           *string
	LeaseUntil                           *time.Time
	LastError                            *string // sanitized diagnostics only, never source/API keys
	CreatedAt, UpdatedAt                 time.Time
}
