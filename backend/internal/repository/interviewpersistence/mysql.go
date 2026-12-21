package interviewpersistence

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	p "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	"ai-eino-interview-agent/chatApp/contract/interviewstate"
	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type MySQL struct {
	db      *gorm.DB
	timeout time.Duration
}

var _ Repository = (*MySQL)(nil)

func New(db *gorm.DB, timeout time.Duration) (*MySQL, error) {
	if db == nil || db.Error != nil || db.ConnPool == nil || db.Dialector == nil || db.Dialector.Name() != "mysql" || timeout <= 0 || timeout > 30*time.Second {
		return nil, ErrInvalid
	}
	// Session-local silence prevents new payloads/credentials appearing in the
	// application's existing Info SQL logger. No global configuration is changed.
	return &MySQL{db: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent), SkipDefaultTransaction: true}), timeout: timeout}, nil
}
func (r *MySQL) transaction(ctx context.Context, readOnly bool, fn func(*gorm.DB) error) error {
	if r == nil || r.db == nil || ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	finished := false
	started := false
	err := r.db.WithContext(bounded).Transaction(func(tx *gorm.DB) error {
		started = true
		err := fn(tx)
		finished = err == nil
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: readOnly})
	if err == nil {
		return nil
	}
	if finished && !readOnly {
		return storageError{cause: err, unknown: true}
	}
	// Caller/domain sentinels and context identities survive unchanged. SQL
	// errors are already wrapped at each query boundary without exposing text.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if boundedErr := bounded.Err(); boundedErr != nil {
		return boundedErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if !started || finished {
		return databaseError(err)
	}
	return err
}
func owned(db *gorm.DB, k OwnerKey) *gorm.DB {
	return db.Where("user_id = ? AND session_id = ? AND report_id = ?", k.UserID, k.SessionID, k.ReportID)
}
func parent(tx *gorm.DB, k OwnerKey, lock bool) error {
	var row struct{ ID uint64 }
	q := tx.Table("interview_record").Select("id").Where("id = ? AND user_id = ?", k.ReportID, k.UserID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrOwnership
	}
	if err != nil {
		return databaseError(err)
	}
	return nil
}
func rootRow(tx *gorm.DB, k OwnerKey, lock bool) (model.InterviewStateSession, error) {
	var root model.InterviewStateSession
	q := owned(tx, k)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return root, ErrNotFound
	}
	if err != nil {
		return root, databaseError(err)
	}
	return root, nil
}

type working struct {
	root    model.InterviewStateSession
	journal commandJournal
	loaded  LoadedSession
}

func (r *MySQL) mutate(ctx context.Context, k OwnerKey, m CommandMeta, kind string, body any, fn func(*gorm.DB, *working, *CommitReceipt) error) (CommitReceipt, error) {
	var receipt CommitReceipt
	request, err := requestJSON(k, m, kind, body)
	if err != nil {
		return receipt, wrapPersistenceStage(err, "precondition", "command_encode")
	}
	err = r.transaction(ctx, false, func(tx *gorm.DB) error {
		if err := parent(tx, k, true); err != nil {
			return err
		}
		root, err := rootRow(tx, k, true)
		if err != nil {
			return err
		}
		journal, err := decodeJournal(root.CommandsJSON, root.CommandsHash, root.Version)
		if err != nil {
			return err
		}
		old, found, err := duplicate(journal, m.ID, kind, request)
		if err != nil {
			return err
		}
		if found {
			// Historical success is valid only while ALL current persisted sources
			// remain auditable, including a legitimate pending answer. No replay/CAS.
			if _, err := load(tx, k, root); err != nil {
				return err
			}
			if kind == "prepare" {
				c, ok := body.(PrepareQuestionCommand)
				if !ok {
					return ErrInvalid
				}
				if err := checkPrepareRetry(tx, k, c); err != nil {
					return err
				}
			}
			receipt = old
			return nil
		}
		if root.Phase != "active" || root.ReadyVersion != nil {
			return ErrClosed
		}
		if root.Version != m.ExpectedVersion || root.Version == math.MaxUint64 {
			return ErrVersionConflict
		}
		loaded, err := load(tx, k, root)
		if err != nil {
			return err
		}
		if len(loaded.PendingDialogues) > 0 && kind != "delivery" && kind != "confirm" {
			return ErrPublicationUncertain
		}
		w := working{root: root, journal: journal, loaded: loaded}
		receipt = CommitReceipt{CommandID: m.ID, Version: root.Version + 1}
		if err = fn(tx, &w, &receipt); err != nil {
			return wrapPersistenceStage(err, "transaction", transactionFailureCode(err))
		}
		if uint64(len(w.loaded.Events)) > root.LastEventSeq {
			first := root.LastEventSeq + 1
			last := uint64(len(w.loaded.Events))
			receipt.FirstEventSeq = &first
			receipt.LastEventSeq = &last
		}
		snapshot, err := p.FromState(k, receipt.Version, w.loaded.State, w.loaded.Events, w.loaded.Snapshot.ErrorSources, w.loaded.Sources)
		if err != nil {
			return ErrCorruptState
		}
		w.loaded.Snapshot = snapshot
		if kind == "evaluation_hybrid" {
			w.journal.SchemaVersion = 3
		}
		w.journal.Commands = append(w.journal.Commands, commandRecord{ID: m.ID, Kind: kind, Request: request, Receipt: receipt})
		if err = writeRoot(tx, &w, m.ExpectedVersion); err != nil {
			return err
		}
		// Re-read our writes and run the exact public recovery checks before COMMIT.
		fresh, err := rootRow(tx, k, false)
		if err != nil {
			return err
		}
		_, err = load(tx, k, fresh)
		return err
	})
	if err != nil {
		return CommitReceipt{}, wrapPersistenceStage(err, "transaction", transactionFailureCode(err))
	}
	return receipt, nil
}
func writeRoot(tx *gorm.DB, w *working, expected uint64) error {
	s := w.loaded.Snapshot
	b, err := p.Marshal(s)
	if err != nil {
		return ErrCorruptState
	}
	h, err := p.Hash(s)
	if err != nil {
		return ErrCorruptState
	}
	j, jh, err := encodeJournal(w.journal)
	if err != nil {
		return err
	}
	updates := map[string]any{"version": s.Version, "last_event_seq": s.LastEventSeq, "schema_version": s.SchemaVersion, "phase": w.root.Phase, "total_limit": s.TotalLimit, "published_count": s.Published, "default_follow_up_limit": s.DefaultFollowUpLimit, "current_topic_id": s.CurrentTopic, "ended": s.Ended, "snapshot_json": b, "snapshot_hash": h, "ledger_hash": s.LedgerHash, "commands_json": j, "commands_hash": jh, "ready_version": w.root.ReadyVersion, "updated_at": time.Now().UTC()}
	q := owned(tx.Model(&model.InterviewStateSession{}), s.Scope).Where("version = ?", expected).Updates(updates)
	if q.Error != nil {
		return databaseError(q.Error)
	}
	if q.RowsAffected != 1 {
		return ErrVersionConflict
	}
	return nil
}
func (r *MySQL) CreateOwnedForReport(ctx context.Context, k OwnerKey, c CreateCommand) (CommitReceipt, error) {
	var zero CommitReceipt
	c, err := freeze(c)
	if err != nil || validateOwner(k) != nil || validateProjectBinding(k, c.Project) != nil || !validID(c.CommandID, 256) || c.TotalLimit < 0 || c.FollowUpLimit < 0 {
		return zero, ErrInvalid
	}
	m := CommandMeta{ID: c.CommandID}
	request, err := requestJSON(k, m, "create", c)
	if err != nil {
		return zero, err
	}
	receipt := CommitReceipt{CommandID: c.CommandID, Version: 0}
	err = r.transaction(ctx, false, func(tx *gorm.DB) error {
		if err := parent(tx, k, true); err != nil {
			return err
		}
		root, err := rootRow(tx, k, true)
		if err == nil {
			j, e := decodeJournal(root.CommandsJSON, root.CommandsHash, root.Version)
			if e != nil {
				return e
			}
			old, found, e := duplicate(j, c.CommandID, "create", request)
			if e != nil {
				return e
			}
			if !found {
				return ErrIdempotencyConflict
			}
			if _, e = load(tx, k, root); e != nil {
				return e
			}
			receipt = old
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		// No implicit import/reconstruction of legacy sessions with existing answers.
		var count int64
		if err = tx.Table("interview_dialogues").Where("user_id = ? AND report_id = ?", k.UserID, k.ReportID).Count(&count).Error; err != nil {
			return databaseError(err)
		}
		if count != 0 {
			return invalid("legacy answers require explicit migration")
		}
		state, err := interviewstate.New(k.SessionID, c.TotalLimit, c.FollowUpLimit)
		if err != nil {
			return ErrInvalid
		}
		snapshot, err := p.FromState(k, 0, state, []p.EventDTO{}, nil, p.SourceData{})
		if err != nil {
			return ErrInvalid
		}
		b, err := p.Marshal(snapshot)
		if err != nil {
			return err
		}
		h, _ := p.Hash(snapshot)
		journal := commandJournal{SchemaVersion: CommandSchemaVersion, Commands: []commandRecord{{ID: c.CommandID, Kind: "create", Request: request, Receipt: receipt}}}
		j, jh, err := encodeJournal(journal)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		root = model.InterviewStateSession{SessionID: k.SessionID, UserID: k.UserID, ReportID: k.ReportID, SchemaVersion: 1, Phase: "active", TotalLimit: c.TotalLimit, DefaultFollowUpLimit: c.FollowUpLimit, SnapshotJSON: b, SnapshotHash: h, LedgerHash: snapshot.LedgerHash, CommandsJSON: j, CommandsHash: jh, CreatedAt: now, UpdatedAt: now}
		if err = tx.Create(&root).Error; err != nil {
			return databaseError(err)
		}
		_, err = load(tx, k, root)
		return err
	})
	if err != nil {
		return zero, err
	}
	return receipt, nil
}
func (r *MySQL) LoadOwned(ctx context.Context, k OwnerKey) (LoadedSession, error) {
	var out LoadedSession
	if validateOwner(k) != nil {
		return out, ErrInvalid
	}
	err := r.transaction(ctx, true, func(tx *gorm.DB) error {
		if err := parent(tx, k, false); err != nil {
			return err
		}
		root, err := rootRow(tx, k, false)
		if err != nil {
			return err
		}
		out, err = load(tx, k, root)
		return err
	})
	if err != nil {
		return LoadedSession{}, err
	}
	return out, nil
}
