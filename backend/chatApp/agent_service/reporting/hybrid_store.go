package reporting

import (
	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	"bytes"
	"context"
	"encoding/json"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

func (s *GormStore) publishHybrid(ctx context.Context, c HybridContext, write func(*gorm.DB) error) error {
	if s.mode != repo.ReportsMixed {
		return repo.ErrReportDeployment
	}
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return s.db.WithContext(bounded).Transaction(func(tx *gorm.DB) error {
		var parent model.InterviewRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", c.Base.Scope.ReportID, c.Base.Scope.UserID).Take(&parent).Error; err != nil {
			return ErrStorage
		}
		read, err := repo.ReadReportSnapshot(tx, c.Base.Scope.UserID, c.Base.Scope.ReportID)
		if err != nil {
			return err
		}
		current, err := BuildHybridContext(read)
		if err != nil {
			return err
		}
		left, _ := json.Marshal(current)
		right, _ := json.Marshal(c)
		if hybridContextHash(current) != hybridContextHash(c) || !bytes.Equal(left, right) {
			return ErrCacheConflict
		}
		return write(tx)
	})
}
func (s *GormStore) PublishHybridSummary(ctx context.Context, c HybridContext, doc *model.InterviewEvaluation) (out *model.InterviewEvaluation, err error) {
	if candidate, e := cachedHybridSummary([]*model.InterviewEvaluation{doc}, c); e != nil || candidate == nil {
		return nil, ErrInvalid
	}
	err = s.publishHybrid(ctx, c, func(tx *gorm.DB) error {
		rows, e := summaryRows(tx, doc.UserID, doc.ReportID)
		if e != nil {
			return e
		}
		winner, e := cachedHybridSummary(rows, c)
		if e != nil {
			return e
		}
		if winner != nil {
			out = winner
			return nil
		}
		if len(rows) > 0 {
			doc.ID = rows[0].ID
			r := tx.Model(&model.InterviewEvaluation{}).Where("id = ? AND user_id = ? AND report_id = ?", doc.ID, doc.UserID, doc.ReportID).Select("comment", "score", "dimensions").Updates(doc)
			if r.Error != nil || r.RowsAffected != 1 {
				return ErrStorage
			}
		} else if e = tx.Create(doc).Error; e != nil {
			return ErrStorage
		}
		fresh, e := summaryRows(tx, doc.UserID, doc.ReportID)
		if e != nil {
			return e
		}
		out, e = cachedHybridSummary(fresh, c)
		return e
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *GormStore) PublishHybridAnswers(ctx context.Context, c HybridContext, doc *model.AnswerReport) (out *model.AnswerReport, err error) {
	if candidate, e := cachedHybridAnswers([]*model.AnswerReport{doc}, c); e != nil || candidate == nil {
		return nil, ErrInvalid
	}
	err = s.publishHybrid(ctx, c, func(tx *gorm.DB) error {
		rows, e := answerRows(tx, doc.UserID, doc.ReportID)
		if e != nil {
			return e
		}
		winner, e := cachedHybridAnswers(rows, c)
		if e != nil {
			return e
		}
		if winner != nil {
			out = winner
			return nil
		}
		if len(rows) > 0 {
			doc.ID = rows[0].ID
			r := tx.Model(&model.AnswerReport{}).Where("id = ? AND user_id = ? AND report_id = ?", doc.ID, doc.UserID, doc.ReportID).Select("records").Updates(doc)
			if r.Error != nil || r.RowsAffected != 1 {
				return ErrStorage
			}
		} else if e = tx.Create(doc).Error; e != nil {
			return ErrStorage
		}
		fresh, e := answerRows(tx, doc.UserID, doc.ReportID)
		if e != nil {
			return e
		}
		out, e = cachedHybridAnswers(fresh, c)
		return e
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
