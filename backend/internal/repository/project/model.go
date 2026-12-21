package project

import (
	"encoding/hex"
	"time"

	p "ai-eino-interview-agent/internal/domain/project"
)

func rawHash(h p.Hash) []byte { b, _ := hex.DecodeString(string(h)); return b }
func hashPtr(h *p.Hash) []byte {
	if h == nil {
		return nil
	}
	return rawHash(*h)
}
func decodedHash(b []byte) p.Hash { return p.Hash(hex.EncodeToString(b)) }
func decodedPtr(b []byte) *p.Hash {
	if b == nil {
		return nil
	}
	h := decodedHash(b)
	return &h
}

type projectRow struct {
	CreationRequestKey *string    `gorm:"column:creation_request_key;type:varbinary(128)"`
	ProjectID          uint64     `gorm:"column:project_id;type:bigint unsigned;primaryKey;autoIncrement"`
	OwnerID            uint64     `gorm:"column:owner_id;type:bigint unsigned"`
	Name               string     `gorm:"column:name;type:varchar(255)"`
	ActiveVersionID    *uint64    `gorm:"column:active_version_id;type:bigint unsigned"`
	CreatedAt          time.Time  `gorm:"column:created_at;type:datetime(3)"`
	UpdatedAt          time.Time  `gorm:"column:updated_at;type:datetime(3)"`
	DeletedAt          *time.Time `gorm:"column:deleted_at;type:datetime(3)"`
}

func (projectRow) TableName() string { return "opt2_projects" }
func encodeProject(v p.Project) projectRow {
	return projectRow{
		CreationRequestKey: v.CreationRequestKey,
		ProjectID:          v.ProjectID,
		OwnerID:            v.OwnerID,
		Name:               v.Name,
		ActiveVersionID:    v.ActiveVersionID,
		CreatedAt:          v.CreatedAt,
		UpdatedAt:          v.UpdatedAt,
		DeletedAt:          v.DeletedAt,
	}
}
func (v projectRow) domain() p.Project {
	return p.Project{
		CreationRequestKey: v.CreationRequestKey,
		ProjectID:          v.ProjectID,
		OwnerID:            v.OwnerID,
		Name:               v.Name,
		ActiveVersionID:    v.ActiveVersionID,
		CreatedAt:          v.CreatedAt,
		UpdatedAt:          v.UpdatedAt,
		DeletedAt:          v.DeletedAt,
	}
}

type projectVersionRow struct {
	ExternalModelConsent bool            `gorm:"column:external_model_consent;type:tinyint(1)"`
	FilterProfile        *string         `gorm:"column:filter_profile;type:varchar(255)"`
	VersionID            uint64          `gorm:"column:version_id;type:bigint unsigned;primaryKey;autoIncrement"`
	ProjectID            uint64          `gorm:"column:project_id;type:bigint unsigned"`
	VersionNo            uint64          `gorm:"column:version_no;type:bigint unsigned"`
	ManifestHash         []byte          `gorm:"column:manifest_hash;type:binary(32)"`
	ParserProfile        *string         `gorm:"column:parser_profile;type:varchar(255)"`
	SplitterProfile      *string         `gorm:"column:splitter_profile;type:varchar(255)"`
	EmbeddingProfile     *string         `gorm:"column:embedding_profile;type:varchar(255)"`
	Status               p.VersionStatus `gorm:"column:status;type:varchar(16)"`
	Counts               []byte          `gorm:"column:counts;type:json"`
	Diagnostics          []byte          `gorm:"column:diagnostics;type:json"`
	CreatedAt            time.Time       `gorm:"column:created_at;type:datetime(3)"`
	ReadyAt              *time.Time      `gorm:"column:ready_at;type:datetime(3)"`
	DeletedAt            *time.Time      `gorm:"column:deleted_at;type:datetime(3)"`
}

func (projectVersionRow) TableName() string { return "opt2_project_versions" }
func encodeProjectVersion(v p.ProjectVersion) projectVersionRow {
	return projectVersionRow{
		ExternalModelConsent: v.ExternalModelConsent, FilterProfile: v.FilterProfile,
		VersionID:        v.VersionID,
		ProjectID:        v.ProjectID,
		VersionNo:        v.VersionNo,
		ManifestHash:     hashPtr(v.ManifestHash),
		ParserProfile:    v.ParserProfile,
		SplitterProfile:  v.SplitterProfile,
		EmbeddingProfile: v.EmbeddingProfile,
		Status:           v.Status,
		Counts:           v.Counts,
		Diagnostics:      v.Diagnostics,
		CreatedAt:        v.CreatedAt,
		ReadyAt:          v.ReadyAt,
		DeletedAt:        v.DeletedAt,
	}
}
func (v projectVersionRow) domain() p.ProjectVersion {
	return p.ProjectVersion{
		ExternalModelConsent: v.ExternalModelConsent, FilterProfile: v.FilterProfile,
		VersionID:        v.VersionID,
		ProjectID:        v.ProjectID,
		VersionNo:        v.VersionNo,
		ManifestHash:     decodedPtr(v.ManifestHash),
		ParserProfile:    v.ParserProfile,
		SplitterProfile:  v.SplitterProfile,
		EmbeddingProfile: v.EmbeddingProfile,
		Status:           v.Status,
		Counts:           v.Counts,
		Diagnostics:      v.Diagnostics,
		CreatedAt:        v.CreatedAt,
		ReadyAt:          v.ReadyAt,
		DeletedAt:        v.DeletedAt,
	}
}

type projectFileRow struct {
	FileID          uint64        `gorm:"column:file_id;type:bigint unsigned;primaryKey;autoIncrement"`
	VersionID       uint64        `gorm:"column:version_id;type:bigint unsigned"`
	Path            string        `gorm:"column:path;type:varbinary(512)"`
	PathHash        []byte        `gorm:"column:path_hash;type:binary(32)"`
	Language        string        `gorm:"column:language;type:varchar(32)"`
	ByteSize        uint64        `gorm:"column:byte_size;type:bigint unsigned"`
	ContentHash     []byte        `gorm:"column:content_hash;type:binary(32)"`
	RawContent      []byte        `gorm:"column:raw_content;type:mediumblob"`
	Disposition     p.Disposition `gorm:"column:disposition;type:varchar(16)"`
	ExclusionReason *string       `gorm:"column:exclusion_reason;type:varchar(255)"`
	ParseStatus     p.ParseStatus `gorm:"column:parse_status;type:varchar(16)"`
}

func (projectFileRow) TableName() string { return "opt2_project_files" }
func encodeProjectFile(v p.ProjectFile) projectFileRow {
	return projectFileRow{
		FileID:          v.FileID,
		VersionID:       v.VersionID,
		Path:            v.Path,
		PathHash:        rawHash(v.PathHash),
		Language:        v.Language,
		ByteSize:        v.ByteSize,
		ContentHash:     hashPtr(v.ContentHash),
		RawContent:      v.RawContent,
		Disposition:     v.Disposition,
		ExclusionReason: v.ExclusionReason,
		ParseStatus:     v.ParseStatus,
	}
}
func (v projectFileRow) domain() p.ProjectFile {
	return p.ProjectFile{
		FileID:          v.FileID,
		VersionID:       v.VersionID,
		Path:            v.Path,
		PathHash:        decodedHash(v.PathHash),
		Language:        v.Language,
		ByteSize:        v.ByteSize,
		ContentHash:     decodedPtr(v.ContentHash),
		RawContent:      v.RawContent,
		Disposition:     v.Disposition,
		ExclusionReason: v.ExclusionReason,
		ParseStatus:     v.ParseStatus,
	}
}

type symbolRow struct {
	SymbolID          uint64  `gorm:"column:symbol_id;type:bigint unsigned;primaryKey;autoIncrement"`
	VersionID         uint64  `gorm:"column:version_id;type:bigint unsigned"`
	FileID            uint64  `gorm:"column:file_id;type:bigint unsigned"`
	Kind              string  `gorm:"column:kind;type:varchar(32)"`
	ShortName         string  `gorm:"column:short_name;type:varchar(255)"`
	QualifiedName     string  `gorm:"column:qualified_name;type:text"`
	Signature         string  `gorm:"column:signature;type:text"`
	Receiver          string  `gorm:"column:receiver;type:text"`
	ParentSymbolID    *uint64 `gorm:"column:parent_symbol_id;type:bigint unsigned"`
	StartByte         uint64  `gorm:"column:start_byte;type:bigint unsigned"`
	EndByte           uint64  `gorm:"column:end_byte;type:bigint unsigned"`
	QualifiedNameHash []byte  `gorm:"column:qualified_name_hash;type:binary(32)"`
}

func (symbolRow) TableName() string { return "opt2_symbols" }
func encodeSymbol(v p.Symbol) symbolRow {
	return symbolRow{
		SymbolID:          v.SymbolID,
		VersionID:         v.VersionID,
		FileID:            v.FileID,
		Kind:              v.Kind,
		ShortName:         v.ShortName,
		QualifiedName:     v.QualifiedName,
		Signature:         v.Signature,
		Receiver:          v.Receiver,
		ParentSymbolID:    v.ParentSymbolID,
		StartByte:         v.StartByte,
		EndByte:           v.EndByte,
		QualifiedNameHash: rawHash(p.HashBytes([]byte(v.QualifiedName))),
	}
}
func (v symbolRow) domain() p.Symbol {
	return p.Symbol{
		SymbolID:       v.SymbolID,
		VersionID:      v.VersionID,
		FileID:         v.FileID,
		Kind:           v.Kind,
		ShortName:      v.ShortName,
		QualifiedName:  v.QualifiedName,
		Signature:      v.Signature,
		Receiver:       v.Receiver,
		ParentSymbolID: v.ParentSymbolID,
		ByteSpan:       p.ByteSpan{StartByte: v.StartByte, EndByte: v.EndByte},
	}
}

type occurrenceRow struct {
	OccurrenceID   uint64       `gorm:"column:occurrence_id;type:bigint unsigned;primaryKey;autoIncrement"`
	VersionID      uint64       `gorm:"column:version_id;type:bigint unsigned"`
	FileID         uint64       `gorm:"column:file_id;type:bigint unsigned"`
	SourceSymbolID *uint64      `gorm:"column:source_symbol_id;type:bigint unsigned"`
	TargetSymbolID *uint64      `gorm:"column:target_symbol_id;type:bigint unsigned"`
	TargetText     string       `gorm:"column:target_text;type:text"`
	Kind           string       `gorm:"column:kind;type:varchar(32)"`
	StartByte      uint64       `gorm:"column:start_byte;type:bigint unsigned"`
	EndByte        uint64       `gorm:"column:end_byte;type:bigint unsigned"`
	Resolution     p.Resolution `gorm:"column:resolution;type:varchar(16)"`
}

func (occurrenceRow) TableName() string { return "opt2_occurrences" }
func encodeOccurrence(v p.Occurrence) occurrenceRow {
	return occurrenceRow{
		OccurrenceID:   v.OccurrenceID,
		VersionID:      v.VersionID,
		FileID:         v.FileID,
		SourceSymbolID: v.SourceSymbolID,
		TargetSymbolID: v.TargetSymbolID,
		TargetText:     v.TargetText,
		Kind:           v.Kind,
		StartByte:      v.StartByte,
		EndByte:        v.EndByte,
		Resolution:     v.Resolution,
	}
}
func (v occurrenceRow) domain() p.Occurrence {
	return p.Occurrence{
		OccurrenceID:   v.OccurrenceID,
		VersionID:      v.VersionID,
		FileID:         v.FileID,
		SourceSymbolID: v.SourceSymbolID,
		TargetSymbolID: v.TargetSymbolID,
		TargetText:     v.TargetText,
		Kind:           v.Kind,
		Resolution:     v.Resolution,
		ByteSpan:       p.ByteSpan{StartByte: v.StartByte, EndByte: v.EndByte},
	}
}

type chunkRow struct {
	ChunkID            string       `gorm:"column:chunk_id;type:char(64) character set ascii collate ascii_bin;primaryKey"`
	VersionID          uint64       `gorm:"column:version_id;type:bigint unsigned"`
	FileID             uint64       `gorm:"column:file_id;type:bigint unsigned"`
	ParentSymbolID     *uint64      `gorm:"column:parent_symbol_id;type:bigint unsigned"`
	Ordinal            uint64       `gorm:"column:ordinal;type:bigint unsigned"`
	StartByte          uint64       `gorm:"column:start_byte;type:bigint unsigned"`
	EndByte            uint64       `gorm:"column:end_byte;type:bigint unsigned"`
	ContentHash        []byte       `gorm:"column:content_hash;type:binary(32)"`
	SplitterVersion    string       `gorm:"column:splitter_version;type:varchar(255)"`
	Indexable          bool         `gorm:"column:indexable;type:tinyint(1)"`
	EmbeddingInputHash []byte       `gorm:"column:embedding_input_hash;type:binary(32)"`
	IndexState         p.IndexState `gorm:"column:index_state;type:varchar(16)"`
}

func (chunkRow) TableName() string { return "opt2_chunks" }
func encodeChunk(v p.Chunk) chunkRow {
	return chunkRow{
		ChunkID:            v.ChunkID,
		VersionID:          v.VersionID,
		FileID:             v.FileID,
		ParentSymbolID:     v.ParentSymbolID,
		Ordinal:            v.Ordinal,
		StartByte:          v.StartByte,
		EndByte:            v.EndByte,
		ContentHash:        rawHash(v.ContentHash),
		SplitterVersion:    v.SplitterVersion,
		Indexable:          v.Indexable,
		EmbeddingInputHash: hashPtr(v.EmbeddingInputHash),
		IndexState:         v.IndexState,
	}
}
func (v chunkRow) domain() p.Chunk {
	return p.Chunk{
		ChunkID:            v.ChunkID,
		VersionID:          v.VersionID,
		FileID:             v.FileID,
		ParentSymbolID:     v.ParentSymbolID,
		Ordinal:            v.Ordinal,
		ContentHash:        decodedHash(v.ContentHash),
		SplitterVersion:    v.SplitterVersion,
		Indexable:          v.Indexable,
		EmbeddingInputHash: decodedPtr(v.EmbeddingInputHash),
		IndexState:         v.IndexState,
		ByteSpan:           p.ByteSpan{StartByte: v.StartByte, EndByte: v.EndByte},
	}
}

type importJobRow struct {
	JobID              uint64      `gorm:"column:job_id;type:bigint unsigned;primaryKey;autoIncrement"`
	VersionID          uint64      `gorm:"column:version_id;type:bigint unsigned"`
	ProjectID          uint64      `gorm:"column:project_id;type:bigint unsigned"`
	OwnerID            uint64      `gorm:"column:owner_id;type:bigint unsigned"`
	RequestKey         *string     `gorm:"column:request_key;type:varbinary(128)"`
	RequestFingerprint []byte      `gorm:"column:request_fingerprint;type:binary(32)"`
	Status             p.JobStatus `gorm:"column:status;type:varchar(16)"`
	Phase              string      `gorm:"column:phase;type:varchar(32)"`
	Attempts           uint32      `gorm:"column:attempts;type:int unsigned"`
	NextRunAt          *time.Time  `gorm:"column:next_run_at;type:datetime(3)"`
	LeaseToken         *string     `gorm:"column:lease_token;type:varbinary(128)"`
	LeaseUntil         *time.Time  `gorm:"column:lease_until;type:datetime(3)"`
	LastError          *string     `gorm:"column:last_error;type:text"`
	CreatedAt          time.Time   `gorm:"column:created_at;type:datetime(3)"`
	UpdatedAt          time.Time   `gorm:"column:updated_at;type:datetime(3)"`
}

func (importJobRow) TableName() string { return "opt2_import_jobs" }
func encodeImportJob(v p.ImportJob) importJobRow {
	return importJobRow{
		JobID:              v.JobID,
		VersionID:          v.VersionID,
		ProjectID:          v.ProjectID,
		OwnerID:            v.OwnerID,
		RequestKey:         v.RequestKey,
		RequestFingerprint: rawHash(v.RequestFingerprint),
		Status:             v.Status,
		Phase:              v.Phase,
		Attempts:           v.Attempts,
		NextRunAt:          v.NextRunAt,
		LeaseToken:         v.LeaseToken,
		LeaseUntil:         v.LeaseUntil,
		LastError:          v.LastError,
		CreatedAt:          v.CreatedAt,
		UpdatedAt:          v.UpdatedAt,
	}
}
func (v importJobRow) domain() p.ImportJob {
	return p.ImportJob{
		JobID:              v.JobID,
		VersionID:          v.VersionID,
		ProjectID:          v.ProjectID,
		OwnerID:            v.OwnerID,
		RequestKey:         v.RequestKey,
		RequestFingerprint: decodedHash(v.RequestFingerprint),
		Status:             v.Status,
		Phase:              v.Phase,
		Attempts:           v.Attempts,
		NextRunAt:          v.NextRunAt,
		LeaseToken:         v.LeaseToken,
		LeaseUntil:         v.LeaseUntil,
		LastError:          v.LastError,
		CreatedAt:          v.CreatedAt,
		UpdatedAt:          v.UpdatedAt,
	}
}

// versionJobReadRow is the projection for the management detail read. Every
// column comes from one joined statement so the returned version and job
// describe the same database snapshot.
type versionJobReadRow struct {
	ExternalModelConsent bool            `gorm:"column:v_external_model_consent"`
	FilterProfile        *string         `gorm:"column:v_filter_profile"`
	VersionID            uint64          `gorm:"column:v_version_id"`
	ProjectID            uint64          `gorm:"column:v_project_id"`
	VersionNo            uint64          `gorm:"column:v_version_no"`
	ManifestHash         []byte          `gorm:"column:v_manifest_hash"`
	ParserProfile        *string         `gorm:"column:v_parser_profile"`
	SplitterProfile      *string         `gorm:"column:v_splitter_profile"`
	EmbeddingProfile     *string         `gorm:"column:v_embedding_profile"`
	VersionStatus        p.VersionStatus `gorm:"column:v_status"`
	Counts               []byte          `gorm:"column:v_counts"`
	Diagnostics          []byte          `gorm:"column:v_diagnostics"`
	VersionCreatedAt     time.Time       `gorm:"column:v_created_at"`
	ReadyAt              *time.Time      `gorm:"column:v_ready_at"`
	VersionDeletedAt     *time.Time      `gorm:"column:v_deleted_at"`

	JobID              uint64      `gorm:"column:j_job_id"`
	RequestKey         *string     `gorm:"column:j_request_key"`
	RequestFingerprint []byte      `gorm:"column:j_request_fingerprint"`
	JobStatus          p.JobStatus `gorm:"column:j_status"`
	Phase              string      `gorm:"column:j_phase"`
	Attempts           uint32      `gorm:"column:j_attempts"`
	NextRunAt          *time.Time  `gorm:"column:j_next_run_at"`
	LeaseToken         *string     `gorm:"column:j_lease_token"`
	LeaseUntil         *time.Time  `gorm:"column:j_lease_until"`
	LastError          *string     `gorm:"column:j_last_error"`
	JobCreatedAt       time.Time   `gorm:"column:j_created_at"`
	JobUpdatedAt       time.Time   `gorm:"column:j_updated_at"`
}

func (v versionJobReadRow) domain(scope p.Scope) p.VersionJob {
	return p.VersionJob{
		Version: p.ProjectVersion{
			ExternalModelConsent: v.ExternalModelConsent,
			FilterProfile:        v.FilterProfile,
			VersionID:            v.VersionID,
			ProjectID:            v.ProjectID,
			VersionNo:            v.VersionNo,
			ManifestHash:         decodedPtr(v.ManifestHash),
			ParserProfile:        v.ParserProfile,
			SplitterProfile:      v.SplitterProfile,
			EmbeddingProfile:     v.EmbeddingProfile,
			Status:               v.VersionStatus,
			Counts:               v.Counts,
			Diagnostics:          v.Diagnostics,
			CreatedAt:            v.VersionCreatedAt,
			ReadyAt:              v.ReadyAt,
			DeletedAt:            v.VersionDeletedAt,
		},
		Job: p.ImportJob{
			OwnerID:            scope.OwnerID,
			ProjectID:          scope.ProjectID,
			VersionID:          scope.VersionID,
			JobID:              v.JobID,
			RequestKey:         v.RequestKey,
			RequestFingerprint: decodedHash(v.RequestFingerprint),
			Status:             v.JobStatus,
			Phase:              v.Phase,
			Attempts:           v.Attempts,
			NextRunAt:          v.NextRunAt,
			LeaseToken:         v.LeaseToken,
			LeaseUntil:         v.LeaseUntil,
			LastError:          v.LastError,
			CreatedAt:          v.JobCreatedAt,
			UpdatedAt:          v.JobUpdatedAt,
		},
	}
}
