package project

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	p "ai-eino-interview-agent/internal/domain/project"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var (
	ErrInvalid   = p.ErrInvalid
	ErrNotFound  = gorm.ErrRecordNotFound // same result for absent and unauthorized
	ErrNotReady  = errors.New("project version is not ready")
	ErrImmutable = errors.New("project snapshot is not writable")
)

type MySQL struct {
	db        *gorm.DB
	inTx      bool
	execution *p.JobExecution
	fences    map[uint64]p.JobExecution
}

// New requires a parseTime=true, loc=UTC MySQL connection. For externally
// injected Conn pools, the caller is responsible for the same driver settings.
func New(db *gorm.DB) (*MySQL, error) {
	if db == nil || db.Error != nil || db.ConnPool == nil || db.Dialector == nil || db.Dialector.Name() != "mysql" || db.DryRun {
		return nil, ErrInvalid
	}
	if d, ok := db.Dialector.(*mysql.Dialector); ok && d.DSNConfig != nil {
		if !d.DSNConfig.ParseTime || d.DSNConfig.Loc != time.UTC {
			return nil, ErrInvalid
		}
	}
	// Session-local silence protects raw source, request keys and private metadata.
	return &MySQL{db: db.Session(&gorm.Session{Logger: logger.Discard})}, nil
}

// Transaction binds all callback operations to the actual tx. Return errors from
// the callback to roll back. Commit errors, including unknown outcomes, propagate.
func (r *MySQL) Transaction(ctx context.Context, fn func(*MySQL) error) error {
	if fn == nil {
		return ErrInvalid
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if r.inTx {
		return fn(r)
	}
	return r.db.WithContext(ctx).Transaction(func(dbtx *gorm.DB) error {
		tx := &MySQL{db: dbtx, inTx: true, execution: r.execution, fences: map[uint64]p.JobExecution{}}
		if err := fn(tx); err != nil {
			return err
		}
		return tx.validateFences(ctx)
	})
}
func validText(s string, n int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= n
}
func (r *MySQL) CreateProject(ctx context.Context, owner uint64, name string) (p.Project, error) {
	if owner == 0 || !validText(name, 255) {
		return p.Project{}, ErrInvalid
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	v := projectRow{OwnerID: owner, Name: name, CreatedAt: now, UpdatedAt: now}
	e := r.db.WithContext(ctx).Create(&v).Error
	if e != nil {
		return p.Project{}, e
	}
	return v.domain(), nil
}
func (r *MySQL) GetProject(ctx context.Context, owner, id uint64) (p.Project, error) {
	if owner == 0 || id == 0 {
		return p.Project{}, ErrInvalid
	}
	var v projectRow
	e := r.db.WithContext(ctx).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", owner, id).Take(&v).Error
	return v.domain(), e
}
func (r *MySQL) ListProjects(ctx context.Context, owner uint64) ([]p.Project, error) {
	if owner == 0 {
		return nil, ErrInvalid
	}
	var rows []projectRow
	e := r.db.WithContext(ctx).Where("owner_id = ? AND deleted_at IS NULL", owner).Order("project_id ASC").Find(&rows).Error
	out := make([]p.Project, 0, len(rows))
	for _, v := range rows {
		out = append(out, v.domain())
	}
	return out, e
}

// Version numbers are supplied by the caller. The unique (project_id,version_no)
// key arbitrates conflicts. Automatic allocation under a project lock is deferred.
func (r *MySQL) CreateVersion(ctx context.Context, owner, project, no uint64) (p.ProjectVersion, error) {
	if no == 0 {
		return p.ProjectVersion{}, ErrInvalid
	}
	var out p.ProjectVersion
	e := r.Transaction(ctx, func(tx *MySQL) error {
		var parent projectRow
		if e := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", owner, project).Take(&parent).Error; e != nil {
			return e
		}
		v := projectVersionRow{ProjectID: project, VersionNo: no, Status: p.Pending, CreatedAt: time.Now().UTC().Truncate(time.Millisecond)}
		if e := tx.db.WithContext(ctx).Create(&v).Error; e != nil {
			return e
		}
		out = v.domain()
		return nil
	})
	if e != nil {
		return p.ProjectVersion{}, e
	}
	return out, nil
}
func (r *MySQL) GetVersion(ctx context.Context, s p.Scope) (p.ProjectVersion, error) {
	if !s.Valid() {
		return p.ProjectVersion{}, ErrInvalid
	}
	if _, e := r.GetProject(ctx, s.OwnerID, s.ProjectID); e != nil {
		return p.ProjectVersion{}, e
	}
	var v projectVersionRow
	e := r.db.WithContext(ctx).Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", s.ProjectID, s.VersionID).Take(&v).Error
	return v.domain(), e
}
func (r *MySQL) GetReadyVersion(ctx context.Context, s p.Scope) (p.ProjectVersion, error) {
	v, e := r.GetVersion(ctx, s)
	if e != nil {
		return p.ProjectVersion{}, e
	}
	if v.Status != p.Ready {
		return p.ProjectVersion{}, ErrNotReady
	}
	return v, nil
}
func (r *MySQL) ListVersions(ctx context.Context, owner, project uint64) ([]p.ProjectVersion, error) {
	if _, e := r.GetProject(ctx, owner, project); e != nil {
		return nil, e
	}
	var rows []projectVersionRow
	e := r.db.WithContext(ctx).Where("project_id = ? AND deleted_at IS NULL", project).Order("version_no ASC").Find(&rows).Error
	out := make([]p.ProjectVersion, 0, len(rows))
	for _, v := range rows {
		out = append(out, v.domain())
	}
	return out, e
}

// writable serializes with future publication/deletion operations that must lock
// the same project then version. There is no generic update/Save/upsert API.
func (r *MySQL) writable(ctx context.Context, s p.Scope) error {
	if !s.Valid() {
		return ErrInvalid
	}
	var project projectRow
	db := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"})
	if e := db.Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", s.OwnerID, s.ProjectID).Take(&project).Error; e != nil {
		return e
	}
	var v projectVersionRow
	if e := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", s.ProjectID, s.VersionID).Take(&v).Error; e != nil {
		return e
	}
	if v.Status != p.Pending && v.Status != p.Processing {
		return ErrImmutable
	}
	return r.checkJobWrite(ctx, s, v)
}
func (r *MySQL) SaveFile(ctx context.Context, s p.Scope, v p.ProjectFile) (p.ProjectFile, error) {
	if validateFile(s, v) != nil {
		return p.ProjectFile{}, ErrInvalid
	}
	row := encodeProjectFile(v)
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if e := tx.sourceWritable(ctx, s); e != nil {
			return e
		}
		return tx.db.WithContext(ctx).Create(&row).Error
	})
	if e != nil {
		return p.ProjectFile{}, e
	}
	return row.domain(), nil
}

// Management reads allow non-READY snapshots; these are not evidence APIs.
func (r *MySQL) GetFile(ctx context.Context, s p.Scope, id uint64) (p.ProjectFile, error) {
	if id == 0 {
		return p.ProjectFile{}, ErrInvalid
	}
	if _, e := r.GetVersion(ctx, s); e != nil {
		return p.ProjectFile{}, e
	}
	return r.file(ctx, s.VersionID, id)
}
func (r *MySQL) file(ctx context.Context, version, id uint64) (p.ProjectFile, error) {
	var row projectFileRow
	e := r.db.WithContext(ctx).Where("version_id = ? AND file_id = ?", version, id).Take(&row).Error
	if e != nil {
		return p.ProjectFile{}, e
	}
	v := row.domain()
	if e = v.Validate(); e != nil {
		return p.ProjectFile{}, e
	}
	return v, nil
}

// ListFiles returns immutable management snapshots, including original bytes.
func (r *MySQL) ListFiles(ctx context.Context, s p.Scope) ([]p.ProjectFile, error) {
	if _, e := r.GetVersion(ctx, s); e != nil {
		return nil, e
	}
	var rows []projectFileRow
	e := r.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Order("file_id ASC").Find(&rows).Error
	out := make([]p.ProjectFile, 0, len(rows))
	for _, v := range rows {
		file := v.domain()
		if err := file.Validate(); err != nil {
			return nil, err
		}
		out = append(out, file)
	}
	return out, e
}
func (r *MySQL) spanFile(ctx context.Context, s p.Scope, file uint64, span p.ByteSpan) (p.ProjectFile, error) {
	f, e := r.file(ctx, s.VersionID, file)
	if e != nil {
		return f, e
	}
	if f.Disposition != p.Included || !span.Valid(f.ByteSize) {
		return f, ErrInvalid
	}
	return f, nil
}
func (r *MySQL) symbolRef(ctx context.Context, s p.Scope, id *uint64, file uint64) error {
	if id == nil {
		return nil
	}
	if *id == 0 {
		return ErrInvalid
	}
	var row symbolRow
	if e := r.db.WithContext(ctx).Where("version_id = ? AND symbol_id = ?", s.VersionID, *id).Take(&row).Error; e != nil {
		return e
	}
	if file != 0 && row.FileID != file {
		return ErrInvalid
	}
	return nil
}
func (r *MySQL) SaveSymbol(ctx context.Context, s p.Scope, v p.Symbol) (p.Symbol, error) {
	if v.SymbolID != 0 || v.VersionID != s.VersionID || v.FileID == 0 || !validText(v.Kind, 32) || !validText(v.ShortName, 255) || !validText(v.QualifiedName, 16383) || !utf8.ValidString(v.Signature) || !utf8.ValidString(v.Receiver) {
		return p.Symbol{}, ErrInvalid
	}
	row := encodeSymbol(v)
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if e := tx.writable(ctx, s); e != nil {
			return e
		}
		if _, e := tx.spanFile(ctx, s, v.FileID, v.ByteSpan); e != nil {
			return e
		}
		if e := tx.symbolRef(ctx, s, v.ParentSymbolID, 0); e != nil {
			return e
		}
		return tx.db.WithContext(ctx).Create(&row).Error
	})
	if e != nil {
		return p.Symbol{}, e
	}
	return row.domain(), nil
}
func (r *MySQL) GetSymbol(ctx context.Context, s p.Scope, id uint64) (p.Symbol, error) {
	if id == 0 {
		return p.Symbol{}, ErrInvalid
	}
	if _, e := r.GetVersion(ctx, s); e != nil {
		return p.Symbol{}, e
	}
	var row symbolRow
	e := r.db.WithContext(ctx).Where("version_id = ? AND symbol_id = ?", s.VersionID, id).Take(&row).Error
	return row.domain(), e
}
func (r *MySQL) SaveOccurrence(ctx context.Context, s p.Scope, v p.Occurrence) (p.Occurrence, error) {
	if v.OccurrenceID != 0 || v.VersionID != s.VersionID || v.FileID == 0 || !validText(v.Kind, 32) || !utf8.ValidString(v.TargetText) {
		return p.Occurrence{}, ErrInvalid
	}
	switch v.Resolution {
	case p.Exact:
		if v.TargetSymbolID == nil {
			return p.Occurrence{}, ErrInvalid
		}
	case p.Candidate:
	case p.Unresolved:
		if v.TargetSymbolID != nil {
			return p.Occurrence{}, ErrInvalid
		}
	default:
		return p.Occurrence{}, ErrInvalid
	}
	row := encodeOccurrence(v)
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if e := tx.writable(ctx, s); e != nil {
			return e
		}
		if _, e := tx.spanFile(ctx, s, v.FileID, v.ByteSpan); e != nil {
			return e
		}
		if e := tx.symbolRef(ctx, s, v.SourceSymbolID, v.FileID); e != nil {
			return e
		}
		if e := tx.symbolRef(ctx, s, v.TargetSymbolID, 0); e != nil {
			return e
		}
		return tx.db.WithContext(ctx).Create(&row).Error
	})
	if e != nil {
		return p.Occurrence{}, e
	}
	return row.domain(), nil
}
func (r *MySQL) GetOccurrence(ctx context.Context, s p.Scope, id uint64) (p.Occurrence, error) {
	if id == 0 {
		return p.Occurrence{}, ErrInvalid
	}
	if _, e := r.GetVersion(ctx, s); e != nil {
		return p.Occurrence{}, e
	}
	var row occurrenceRow
	e := r.db.WithContext(ctx).Where("version_id = ? AND occurrence_id = ?", s.VersionID, id).Take(&row).Error
	return row.domain(), e
}
func (r *MySQL) SaveChunk(ctx context.Context, s p.Scope, v p.Chunk) (p.Chunk, error) {
	if !p.Hash(v.ChunkID).Valid() || v.VersionID != s.VersionID || v.FileID == 0 || !v.ContentHash.Valid() || !validText(v.SplitterVersion, 255) || v.StartByte == v.EndByte || (v.EmbeddingInputHash != nil && !v.EmbeddingInputHash.Valid()) {
		return p.Chunk{}, ErrInvalid
	}
	// Initial insertion only; marking indexed requires the future index workflow.
	if v.Indexable && v.IndexState != p.IndexPending || !v.Indexable && v.IndexState != p.IndexSkipped {
		return p.Chunk{}, ErrInvalid
	}
	row := encodeChunk(v)
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if e := tx.writable(ctx, s); e != nil {
			return e
		}
		f, e := tx.spanFile(ctx, s, v.FileID, v.ByteSpan)
		if e != nil {
			return e
		}
		if p.HashBytes(f.RawContent[v.StartByte:v.EndByte]) != v.ContentHash {
			return ErrInvalid
		}
		if e := tx.symbolRef(ctx, s, v.ParentSymbolID, v.FileID); e != nil {
			return e
		}
		return tx.db.WithContext(ctx).Create(&row).Error
	})
	if e != nil {
		return p.Chunk{}, e
	}
	return row.domain(), nil
}
func (r *MySQL) GetChunk(ctx context.Context, s p.Scope, id string) (p.Chunk, error) {
	if !p.Hash(id).Valid() {
		return p.Chunk{}, ErrInvalid
	}
	if _, e := r.GetVersion(ctx, s); e != nil {
		return p.Chunk{}, e
	}
	var row chunkRow
	e := r.db.WithContext(ctx).Where("version_id = ? AND chunk_id = ?", s.VersionID, id).Take(&row).Error
	return row.domain(), e
}

// CreateJob constructs the initial state; callers cannot inject leases or status.
// No key means no cross-request idempotency. Fingerprint hashes the future
// canonical request representation, not merely the archive bytes (Stage2.2).
func (r *MySQL) CreateJob(ctx context.Context, s p.Scope, key *string, fingerprint p.Hash) (p.ImportJob, error) {
	if !fingerprint.Valid() || (key != nil && (!validText(*key, 128) || len(*key) > 128)) {
		return p.ImportJob{}, ErrInvalid
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	row := encodeImportJob(p.ImportJob{OwnerID: s.OwnerID, ProjectID: s.ProjectID, VersionID: s.VersionID, RequestKey: key, RequestFingerprint: fingerprint, Status: p.JobPending, Phase: "PENDING", CreatedAt: now, UpdatedAt: now})
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if e := tx.writable(ctx, s); e != nil {
			return e
		}
		return tx.db.WithContext(ctx).Create(&row).Error
	})
	if e != nil {
		return p.ImportJob{}, e
	}
	return row.domain(), nil
}
func (r *MySQL) GetJob(ctx context.Context, s p.Scope) (p.ImportJob, error) {
	if _, e := r.GetVersion(ctx, s); e != nil {
		return p.ImportJob{}, e
	}
	var row importJobRow
	e := r.db.WithContext(ctx).Where("owner_id = ? AND project_id = ? AND version_id = ?", s.OwnerID, s.ProjectID, s.VersionID).Take(&row).Error
	return row.domain(), e
}

const versionJobSelect = "v.external_model_consent AS v_external_model_consent, " +
	"v.filter_profile AS v_filter_profile, v.version_id AS v_version_id, " +
	"v.project_id AS v_project_id, v.version_no AS v_version_no, " +
	"v.manifest_hash AS v_manifest_hash, v.parser_profile AS v_parser_profile, " +
	"v.splitter_profile AS v_splitter_profile, v.embedding_profile AS v_embedding_profile, " +
	"v.status AS v_status, v.counts AS v_counts, v.diagnostics AS v_diagnostics, " +
	"v.created_at AS v_created_at, v.ready_at AS v_ready_at, v.deleted_at AS v_deleted_at, " +
	"j.job_id AS j_job_id, j.request_key AS j_request_key, " +
	"j.request_fingerprint AS j_request_fingerprint, j.status AS j_status, " +
	"j.phase AS j_phase, j.attempts AS j_attempts, j.next_run_at AS j_next_run_at, " +
	"j.lease_token AS j_lease_token, j.lease_until AS j_lease_until, " +
	"j.last_error AS j_last_error, j.created_at AS j_created_at, j.updated_at AS j_updated_at"

// GetVersionJob executes one authorized join. A statement-level read snapshot
// prevents a worker from producing a Version/Job combination from two moments.
// It intentionally takes no row locks because this is a management read.
func (r *MySQL) GetVersionJob(ctx context.Context, s p.Scope) (p.VersionJob, error) {
	if !s.Valid() {
		return p.VersionJob{}, ErrInvalid
	}
	var row versionJobReadRow
	err := r.db.WithContext(ctx).
		Table("`opt2_projects` AS p").
		Select(versionJobSelect).
		Joins("JOIN `opt2_project_versions` AS v ON v.project_id = p.project_id AND v.version_id = ?", s.VersionID).
		Joins("JOIN `opt2_import_jobs` AS j ON j.owner_id = p.owner_id AND j.project_id = v.project_id AND j.version_id = v.version_id").
		Where("p.owner_id = ? AND p.project_id = ? AND p.deleted_at IS NULL", s.OwnerID, s.ProjectID).
		Where("v.project_id = ? AND v.version_id = ? AND v.deleted_at IS NULL", s.ProjectID, s.VersionID).
		Where("j.owner_id = ? AND j.project_id = ? AND j.version_id = ?", s.OwnerID, s.ProjectID, s.VersionID).
		Take(&row).Error
	if err != nil {
		return p.VersionJob{}, err
	}
	return row.domain(s), nil
}

func validateFile(s p.Scope, v p.ProjectFile) error {
	if v.FileID != 0 || v.VersionID != s.VersionID || v.Validate() != nil || !utf8.ValidString(v.Language) || utf8.RuneCountInString(v.Language) > 32 || (v.ExclusionReason != nil && !validText(*v.ExclusionReason, 255)) {
		return ErrInvalid
	}
	return nil
}

// Only source writes consult the freeze marker. Derived writes remain legal.
func (r *MySQL) sourceWritable(ctx context.Context, s p.Scope) error {
	if e := r.writable(ctx, s); e != nil {
		return e
	}
	var v projectVersionRow
	if e := r.db.WithContext(ctx).Where("version_id = ?", s.VersionID).Take(&v).Error; e != nil {
		return e
	}
	if v.ManifestHash != nil {
		return ErrImmutable
	}
	return nil
}
