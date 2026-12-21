package reporting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	rc "ai-eino-interview-agent/chatApp/contract/interviewreport"
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type GormStore struct {
	db         *gorm.DB
	repository *repo.MySQL
	mode       repo.ReportDeploymentMode
}

func NewGormStore(db *gorm.DB) (*GormStore, error) {
	return NewGormStoreWithMode(db, repo.ReportsMixed)
}
func NewGormStoreWithMode(db *gorm.DB, mode repo.ReportDeploymentMode) (*GormStore, error) {
	if _, err := repo.ParseReportDeploymentMode(string(mode)); err != nil {
		return nil, err
	}
	r, err := repo.New(db, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return &GormStore{db: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent), SkipDefaultTransaction: true}), repository: r, mode: mode}, nil
}
func (s *GormStore) Read(ctx context.Context, u uint, r uint64) (repo.ReportRead, error) {
	if s.mode == repo.ReportsLegacyOnly {
		return s.repository.ResolveLegacyReport(ctx, uint64(u), r)
	}
	return s.repository.ResolveReport(ctx, uint64(u), r)
}
func summaryRows(tx *gorm.DB, u uint, r uint64) ([]*model.InterviewEvaluation, error) {
	out := []*model.InterviewEvaluation{}
	if err := tx.Where("user_id = ? AND report_id = ? AND deleted = ?", u, r, 0).Order("id ASC").Find(&out).Error; err != nil {
		return nil, ErrStorage
	}
	return out, nil
}
func answerRows(tx *gorm.DB, u uint, r uint64) ([]*model.AnswerReport, error) {
	out := []*model.AnswerReport{}
	if err := tx.Where("user_id = ? AND report_id = ? AND deleted = ?", u, r, 0).Order("id ASC").Find(&out).Error; err != nil {
		return nil, ErrStorage
	}
	return out, nil
}
func (s *GormStore) SummaryRows(ctx context.Context, u uint, r uint64) ([]*model.InterviewEvaluation, error) {
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return summaryRows(s.db.WithContext(c), u, r)
}
func (s *GormStore) AnswerRows(ctx context.Context, u uint, r uint64) ([]*model.AnswerReport, error) {
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return answerRows(s.db.WithContext(c), u, r)
}

// Models run before this transaction. A parent-row lock serializes publication
// by report across processes; the loser reads and returns the committed winner.
// The full source is re-read/audited inside the same transaction before saving.
func (s *GormStore) publish(ctx context.Context, c rc.Context, write func(*gorm.DB) error) error {
	if s.mode != repo.ReportsMixed {
		return repo.ErrReportDeployment
	}
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := s.db.WithContext(bounded).Transaction(func(tx *gorm.DB) error {
		var parent model.InterviewRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", c.Scope.ReportID, c.Scope.UserID).Take(&parent).Error; err != nil {
			return ErrStorage
		}
		read, err := repo.ReadReportSnapshot(tx, c.Scope.UserID, c.Scope.ReportID)
		if err != nil {
			return err
		}
		if read.Legacy {
			return ErrCacheConflict
		}
		current, err := BuildContext(read)
		if err != nil {
			return err
		}
		h, err := contextHash(current)
		if err != nil {
			return err
		}
		expected, _ := contextHash(c)
		if h != expected {
			return ErrCacheConflict
		}
		// Hash equality is supplemented by complete typed canonical payload equality.
		a, _ := json.Marshal(c)
		b, _ := json.Marshal(current)
		if !bytes.Equal(a, b) {
			return ErrCacheConflict
		}
		return write(tx)
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrCacheConflict) || errors.Is(err, repo.ErrNotReady) || errors.Is(err, repo.ErrCorruptState) {
			return err
		}
		return ErrStorage
	}
	return nil
}
func (s *GormStore) PublishSummary(ctx context.Context, c rc.Context, doc *model.InterviewEvaluation) (out *model.InterviewEvaluation, err error) {
	candidate, validation := cachedSummary([]*model.InterviewEvaluation{doc}, c)
	if validation != nil || candidate == nil {
		return nil, ErrInvalid
	}
	err = s.publish(ctx, c, func(tx *gorm.DB) error {
		rows, err := summaryRows(tx, doc.UserID, doc.ReportID)
		if err != nil {
			return err
		}
		winner, err := cachedSummary(rows, c)
		if err != nil {
			return err
		}
		if winner != nil {
			out = winner
			return nil
		}
		if len(rows) > 0 {
			doc.ID = rows[0].ID
			result := tx.Model(&model.InterviewEvaluation{}).Where("id = ? AND user_id = ? AND report_id = ?", doc.ID, doc.UserID, doc.ReportID).Select("comment", "score", "dimensions").Updates(doc)
			if result.Error != nil || result.RowsAffected != 1 {
				return ErrStorage
			}
		} else if err = tx.Create(doc).Error; err != nil {
			return ErrStorage
		}
		fresh, err := summaryRows(tx, doc.UserID, doc.ReportID)
		if err != nil {
			return err
		}
		out, err = cachedSummary(fresh, c)
		if err != nil {
			return err
		}
		if out == nil {
			return ErrStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *GormStore) PublishAnswers(ctx context.Context, c rc.Context, doc *model.AnswerReport) (out *model.AnswerReport, err error) {
	candidate, validation := cachedAnswers([]*model.AnswerReport{doc}, c)
	if validation != nil || candidate == nil {
		return nil, ErrInvalid
	}
	err = s.publish(ctx, c, func(tx *gorm.DB) error {
		rows, err := answerRows(tx, doc.UserID, doc.ReportID)
		if err != nil {
			return err
		}
		winner, err := cachedAnswers(rows, c)
		if err != nil {
			return err
		}
		if winner != nil {
			out = winner
			return nil
		}
		if len(rows) > 0 {
			doc.ID = rows[0].ID
			result := tx.Model(&model.AnswerReport{}).Where("id = ? AND user_id = ? AND report_id = ?", doc.ID, doc.UserID, doc.ReportID).Select("records").Updates(doc)
			if result.Error != nil || result.RowsAffected != 1 {
				return ErrStorage
			}
		} else if err = tx.Create(doc).Error; err != nil {
			return ErrStorage
		}
		fresh, err := answerRows(tx, doc.UserID, doc.ReportID)
		if err != nil {
			return err
		}
		out, err = cachedAnswers(fresh, c)
		if err != nil {
			return err
		}
		if out == nil {
			return ErrStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
