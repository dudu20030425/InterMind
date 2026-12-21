package project

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type interviewPlanRow struct {
	PlanID           uint64    `gorm:"column:plan_id;type:bigint unsigned;primaryKey;autoIncrement"`
	UserID           uint64    `gorm:"column:user_id;type:bigint unsigned"`
	ReportID         uint64    `gorm:"column:report_id;type:bigint unsigned"`
	SessionID        string    `gorm:"column:session_id;type:varbinary(128)"`
	ProjectID        uint64    `gorm:"column:project_id;type:bigint unsigned"`
	ProjectVersionID uint64    `gorm:"column:project_version_id;type:bigint unsigned"`
	TopicProfile     string    `gorm:"column:topic_profile;type:varchar(128)"`
	TopicsHash       []byte    `gorm:"column:topics_hash;type:binary(32)"`
	PlanProfile      string    `gorm:"column:plan_profile;type:varchar(128)"`
	Revision         uint64    `gorm:"column:revision;type:bigint unsigned"`
	PlanHash         []byte    `gorm:"column:plan_hash;type:binary(32)"`
	PlanJSON         []byte    `gorm:"column:plan_json;type:json"`
	CreatedAt        time.Time `gorm:"column:created_at;type:datetime(3)"`
	UpdatedAt        time.Time `gorm:"column:updated_at;type:datetime(3)"`
}

func (interviewPlanRow) TableName() string { return "opt2_interview_plans" }

type interviewPlanSessionRow struct {
	UserID    uint64 `gorm:"column:user_id"`
	ReportID  uint64 `gorm:"column:report_id"`
	SessionID string `gorm:"column:session_id"`
}

func (interviewPlanSessionRow) TableName() string { return "interview_state_sessions" }

func encodeInterviewPlan(value plan.TopicPlan) (interviewPlanRow, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return interviewPlanRow{}, err
	}
	return interviewPlanRow{
		UserID: value.Scope.UserID, ReportID: value.Scope.ReportID, SessionID: value.Scope.SessionID,
		ProjectID: value.ProjectID, ProjectVersionID: value.ProjectVersionID,
		TopicProfile: value.TopicProfile, TopicsHash: rawHash(value.TopicsHash),
		PlanProfile: value.PlanProfile, Revision: value.Revision, PlanHash: rawHash(value.PlanHash),
		PlanJSON: data, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}

func decodeInterviewPlan(row interviewPlanRow) (plan.TopicPlan, error) {
	var out plan.TopicPlan
	if json.Unmarshal(row.PlanJSON, &out) != nil || out.Validate() != nil {
		return plan.TopicPlan{}, ErrIntegrity
	}
	if out.Scope.UserID != row.UserID || out.Scope.ReportID != row.ReportID || out.Scope.SessionID != row.SessionID || out.ProjectID != row.ProjectID || out.ProjectVersionID != row.ProjectVersionID || out.TopicProfile != row.TopicProfile || string(rawHash(out.TopicsHash)) != string(row.TopicsHash) || out.PlanProfile != row.PlanProfile || out.Revision != row.Revision || string(rawHash(out.PlanHash)) != string(row.PlanHash) {
		return plan.TopicPlan{}, ErrIntegrity
	}
	return out, nil
}

func (r *MySQL) CreateInterviewPlan(ctx context.Context, value plan.TopicPlan) (plan.TopicPlan, bool, error) {
	if r.inTx || value.Revision != 1 || value.Validate() != nil {
		return plan.TopicPlan{}, false, ErrInvalid
	}
	row, err := encodeInterviewPlan(value)
	if err != nil {
		return plan.TopicPlan{}, false, ErrInvalid
	}
	var saved plan.TopicPlan
	reused := false
	err = r.Transaction(ctx, func(tx *MySQL) error {
		if err := tx.checkInterviewPlanBinding(ctx, value); err != nil {
			return err
		}
		if err := tx.validatePlanDefinition(ctx, value); err != nil {
			return err
		}
		var existing interviewPlanRow
		e := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND session_id = ? AND report_id = ?", value.Scope.UserID, value.Scope.SessionID, value.Scope.ReportID).
			Take(&existing).Error
		if e == nil {
			current, decodeErr := decodeInterviewPlan(existing)
			if decodeErr != nil || plan.PlanDefinitionHash(current) != plan.PlanDefinitionHash(value) {
				return ErrConflict
			}
			saved, reused = current, true
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if err := tx.db.WithContext(ctx).Create(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrConflict
			}
			return err
		}
		saved = value
		return nil
	})
	if err != nil {
		return plan.TopicPlan{}, false, err
	}
	return saved, reused, nil
}

func (r *MySQL) GetInterviewPlan(ctx context.Context, scope ip.Scope) (plan.TopicPlan, error) {
	if !validInterviewPlanScope(scope) {
		return plan.TopicPlan{}, ErrInvalid
	}
	var row interviewPlanRow
	if err := r.db.WithContext(ctx).Where("user_id = ? AND session_id = ? AND report_id = ?", scope.UserID, scope.SessionID, scope.ReportID).Take(&row).Error; err != nil {
		return plan.TopicPlan{}, err
	}
	value, err := decodeInterviewPlan(row)
	if err != nil {
		return plan.TopicPlan{}, err
	}
	if err = r.checkInterviewPlanBinding(ctx, value); err != nil {
		return plan.TopicPlan{}, err
	}
	if err = r.validatePlanDefinition(ctx, value); err != nil {
		return plan.TopicPlan{}, err
	}
	return value, nil
}

func (r *MySQL) UpdateInterviewPlan(ctx context.Context, value plan.TopicPlan, expectedRevision uint64) error {
	if r.inTx || expectedRevision == 0 || value.Revision != expectedRevision+1 || value.Validate() != nil {
		return ErrInvalid
	}
	row, err := encodeInterviewPlan(value)
	if err != nil {
		return ErrInvalid
	}
	return r.Transaction(ctx, func(tx *MySQL) error {
		if err := tx.checkInterviewPlanBinding(ctx, value); err != nil {
			return err
		}
		var existing interviewPlanRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND session_id = ? AND report_id = ?", value.Scope.UserID, value.Scope.SessionID, value.Scope.ReportID).
			Take(&existing).Error; err != nil {
			return err
		}
		current, err := decodeInterviewPlan(existing)
		if err != nil || existing.Revision != expectedRevision || plan.ValidateTransition(current, value) != nil {
			return ErrConflict
		}
		if err := tx.validatePlanDefinition(ctx, value); err != nil {
			return err
		}
		result := tx.db.WithContext(ctx).Model(&interviewPlanRow{}).
			Where("plan_id = ? AND revision = ?", existing.PlanID, expectedRevision).
			Updates(map[string]any{
				"revision": value.Revision, "plan_hash": rawHash(value.PlanHash),
				"plan_json": row.PlanJSON, "updated_at": value.UpdatedAt,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	})
}

func (tx *MySQL) checkInterviewPlanBinding(ctx context.Context, value plan.TopicPlan) error {
	var session interviewPlanSessionRow
	if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("user_id", "report_id", "session_id").
		Where("user_id = ? AND session_id = ? AND report_id = ?", value.Scope.UserID, value.Scope.SessionID, value.Scope.ReportID).
		Take(&session).Error; err != nil {
		return err
	}
	var project projectRow
	if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", value.Scope.UserID, value.ProjectID).
		Take(&project).Error; err != nil {
		return err
	}
	var version projectVersionRow
	if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", value.ProjectID, value.ProjectVersionID).
		Take(&version).Error; err != nil {
		return err
	}
	if version.Status != p.Ready {
		return ErrNotReady
	}
	return nil
}

func (tx *MySQL) validatePlanDefinition(ctx context.Context, value plan.TopicPlan) error {
	set, err := tx.GetTopicSet(ctx, p.Scope{OwnerID: value.Scope.UserID, ProjectID: value.ProjectID, VersionID: value.ProjectVersionID}, value.TopicProfile)
	if err != nil {
		return ErrIntegrity
	}
	if set.TopicsHash != value.TopicsHash || set.Profile.ID() != value.TopicProfile {
		return ErrIntegrity
	}
	rebuilt, err := plan.Build(plan.BuildInput{
		Scope: value.Scope, ProjectID: value.ProjectID, ProjectVersionID: value.ProjectVersionID,
		TopicProfile: value.TopicProfile, TopicsHash: value.TopicsHash,
		InterviewType: value.InterviewType, Difficulty: value.Difficulty, ResumeID: value.ResumeID,
		Targets: value.Targets, Topics: set, Now: value.CreatedAt, Campus: value.Campus,
	})
	if err != nil || plan.PlanDefinitionHash(rebuilt) != plan.PlanDefinitionHash(value) {
		return ErrIntegrity
	}
	return nil
}

func validInterviewPlanScope(scope ip.Scope) bool {
	return scope.UserID > 0 && scope.ReportID > 0 && len(scope.SessionID) > 0 && len(scope.SessionID) <= 128
}
