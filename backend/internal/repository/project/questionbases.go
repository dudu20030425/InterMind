package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
	plan "ai-eino-interview-agent/internal/domain/interviewplan"
	p "ai-eino-interview-agent/internal/domain/project"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxQuestionBasisBytes = 1 << 20

type questionBasisRow struct {
	BasisID           uint64    `gorm:"column:basis_id;type:bigint unsigned;primaryKey;autoIncrement"`
	UserID            uint64    `gorm:"column:user_id;type:bigint unsigned"`
	ReportID          uint64    `gorm:"column:report_id;type:bigint unsigned"`
	SessionID         string    `gorm:"column:session_id;type:varbinary(128)"`
	QuestionIndex     int32     `gorm:"column:question_index;type:int"`
	Profile           string    `gorm:"column:profile;type:varchar(128)"`
	BasisStatus       string    `gorm:"column:basis_status;type:varchar(16)"`
	QuestionHash      string    `gorm:"column:question_hash;type:char(64)"`
	ProjectID         uint64    `gorm:"column:project_id;type:bigint unsigned"`
	ProjectVersionID  uint64    `gorm:"column:project_version_id;type:bigint unsigned"`
	SnapshotBuildID   []byte    `gorm:"column:snapshot_build_id;type:binary(32)"`
	SnapshotManifest  []byte    `gorm:"column:snapshot_manifest_hash;type:binary(32)"`
	TopicPlanRevision uint64    `gorm:"column:topic_plan_revision;type:bigint unsigned"`
	TopicPlanHash     []byte    `gorm:"column:topic_plan_hash;type:binary(32)"`
	Strategy          string    `gorm:"column:strategy;type:varchar(32)"`
	SourceIntent      string    `gorm:"column:source_intent;type:varchar(32)"`
	SourceStatus      string    `gorm:"column:source_status;type:varchar(32)"`
	SourceMode        string    `gorm:"column:source_mode;type:varchar(32)"`
	FallbackReason    string    `gorm:"column:fallback_reason;type:varchar(256)"`
	FallbackCandidate string    `gorm:"column:fallback_candidate;type:varchar(256)"`
	BasisHash         []byte    `gorm:"column:basis_hash;type:binary(32)"`
	BasisJSON         []byte    `gorm:"column:basis_json;type:json"`
	CreatedAt         time.Time `gorm:"column:created_at;type:datetime(3)"`
}

func (questionBasisRow) TableName() string { return "opt2_question_bases" }

type questionBasisPublicationRow struct {
	ID                uint64  `gorm:"column:id"`
	UserID            uint64  `gorm:"column:user_id"`
	ReportID          uint64  `gorm:"column:report_id"`
	SessionID         string  `gorm:"column:session_id"`
	QuestionIndex     int32   `gorm:"column:question_index"`
	QuestionHash      string  `gorm:"column:question_hash"`
	QuestionDraft     *string `gorm:"column:question_draft"`
	DeliveryStatus    string  `gorm:"column:delivery_status"`
	DeliveryAttemptID *string `gorm:"column:delivery_attempt_id"`
	ConfirmationBasis *string `gorm:"column:confirmation_basis"`
	ConfirmationRef   *string `gorm:"column:confirmation_ref"`
	PublishedEventID  *string `gorm:"column:published_event_id"`
	DialogueID        *uint64 `gorm:"column:dialogue_id"`
}

func (questionBasisPublicationRow) TableName() string {
	return "interview_question_publications"
}

func encodeQuestionBasis(value plan.QuestionBasis) (questionBasisRow, error) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxQuestionBasisBytes {
		return questionBasisRow{}, ErrInvalid
	}
	return questionBasisRow{
		UserID: value.Scope.UserID, ReportID: value.Scope.ReportID, SessionID: value.Scope.SessionID,
		QuestionIndex: value.QuestionIndex, Profile: value.Profile, BasisStatus: value.BasisStatus,
		QuestionHash: string(value.QuestionHash), ProjectID: value.ProjectID, ProjectVersionID: value.ProjectVersionID,
		SnapshotBuildID: rawHash(value.SnapshotBuildID), SnapshotManifest: rawHash(value.SnapshotManifest),
		TopicPlanRevision: value.TopicPlanRevision, TopicPlanHash: rawHash(value.TopicPlanHash),
		Strategy: string(value.Strategy), SourceIntent: string(value.SourceIntent),
		SourceStatus: string(value.SourceStatus), SourceMode: string(value.SourceMode),
		FallbackReason: value.FallbackReason, FallbackCandidate: value.FallbackCandidate,
		BasisHash: rawHash(value.BasisHash), BasisJSON: data, CreatedAt: value.CreatedAt,
	}, nil
}

func decodeQuestionBasis(row questionBasisRow) (plan.QuestionBasis, error) {
	var out plan.QuestionBasis
	if json.Unmarshal(row.BasisJSON, &out) != nil || out.Validate() != nil ||
		out.Scope.UserID != row.UserID || out.Scope.ReportID != row.ReportID || out.Scope.SessionID != row.SessionID ||
		out.QuestionIndex != row.QuestionIndex || out.Profile != row.Profile || out.BasisStatus != row.BasisStatus ||
		string(out.QuestionHash) != row.QuestionHash || out.ProjectID != row.ProjectID || out.ProjectVersionID != row.ProjectVersionID ||
		string(rawHash(out.SnapshotBuildID)) != string(row.SnapshotBuildID) ||
		string(rawHash(out.SnapshotManifest)) != string(row.SnapshotManifest) ||
		out.TopicPlanRevision != row.TopicPlanRevision || string(rawHash(out.TopicPlanHash)) != string(row.TopicPlanHash) ||
		string(out.Strategy) != row.Strategy || string(out.SourceIntent) != row.SourceIntent ||
		string(out.SourceStatus) != row.SourceStatus || string(out.SourceMode) != row.SourceMode ||
		out.FallbackReason != row.FallbackReason || out.FallbackCandidate != row.FallbackCandidate ||
		string(rawHash(out.BasisHash)) != string(row.BasisHash) || !out.CreatedAt.Equal(row.CreatedAt) {
		return plan.QuestionBasis{}, ErrIntegrity
	}
	return out, nil
}

// SaveQuestionBasis stores a draft only. The unique session/question identity is
// idempotent for identical basis content and rejects conflicting content.
func (r *MySQL) SaveQuestionBasis(ctx context.Context, value plan.QuestionBasis) (plan.QuestionBasis, bool, error) {
	if r.inTx || value.Validate() != nil {
		return plan.QuestionBasis{}, false, ErrInvalid
	}
	row, err := encodeQuestionBasis(value)
	if err != nil {
		return plan.QuestionBasis{}, false, err
	}
	var saved plan.QuestionBasis
	reused := false
	err = r.Transaction(ctx, func(tx *MySQL) error {
		if err := tx.checkQuestionBasisBinding(ctx, value); err != nil {
			return err
		}
		current, err := tx.GetInterviewPlan(ctx, value.Scope)
		if err != nil {
			return err
		}
		if current.Scope != value.Scope || current.Revision != value.TopicPlanRevision || current.PlanHash != value.TopicPlanHash ||
			current.ProjectID != value.ProjectID || current.ProjectVersionID != value.ProjectVersionID {
			return ErrConflict
		}

		var existing questionBasisRow
		e := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("session_id = ? AND question_index = ?", value.Scope.SessionID, value.QuestionIndex).
			Take(&existing).Error
		if e == nil {
			currentBasis, decodeErr := decodeQuestionBasis(existing)
			if decodeErr != nil || currentBasis.Scope != value.Scope || currentBasis.BasisHash != value.BasisHash {
				return fmt.Errorf("%w: %w", ErrConflict, plan.ErrQuestionBasisConflict)
			}
			saved, reused = currentBasis, true
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if err := tx.db.WithContext(ctx).Create(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return fmt.Errorf("%w: %w", ErrConflict, plan.ErrQuestionBasisConflict)
			}
			return err
		}
		saved = value
		return nil
	})
	if err != nil {
		return plan.QuestionBasis{}, false, err
	}
	return saved, reused, nil
}

// GetQuestionBasis reads the historical draft by trusted scope and question
// index. A later TopicPlan revision does not invalidate an already bound basis.
func (r *MySQL) GetQuestionBasis(ctx context.Context, scope ip.Scope, questionIndex int32) (plan.QuestionBasis, error) {
	if !validInterviewPlanScope(scope) || questionIndex < 1 {
		return plan.QuestionBasis{}, ErrInvalid
	}
	var row questionBasisRow
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND session_id = ? AND report_id = ? AND question_index = ?", scope.UserID, scope.SessionID, scope.ReportID, questionIndex).
		Take(&row).Error; err != nil {
		return plan.QuestionBasis{}, err
	}
	value, err := decodeQuestionBasis(row)
	if err != nil {
		return plan.QuestionBasis{}, err
	}
	if err := r.checkQuestionBasisVersion(ctx, scope, value.ProjectID, value.ProjectVersionID); err != nil {
		return plan.QuestionBasis{}, err
	}
	return value, nil
}

// BindQuestionBasisPublication verifies the existing confirmed publication row
// and the TopicPlan publication event before changing the basis identity.
func (r *MySQL) BindQuestionBasisPublication(ctx context.Context, scope ip.Scope, questionIndex int32, eventID string) (plan.QuestionBasis, error) {
	if r.inTx || !validInterviewPlanScope(scope) || questionIndex < 1 || !validText(eventID, 256) {
		return plan.QuestionBasis{}, ErrInvalid
	}
	var out plan.QuestionBasis
	err := r.Transaction(ctx, func(tx *MySQL) error {
		current, err := tx.GetQuestionBasis(ctx, scope, questionIndex)
		if err != nil {
			return err
		}
		var publication questionBasisPublicationRow
		if err := tx.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND session_id = ? AND report_id = ? AND question_index = ?",
				scope.UserID, scope.SessionID, scope.ReportID, questionIndex).
			Take(&publication).Error; err != nil {
			return err
		}
		if publication.DeliveryStatus != "confirmed" || publication.DeliveryAttemptID == nil ||
			publication.ConfirmationBasis == nil || (*publication.ConfirmationBasis != "server_write_accepted" && *publication.ConfirmationBasis != "client_ack") ||
			publication.ConfirmationRef == nil || publication.PublishedEventID == nil ||
			*publication.PublishedEventID != eventID || publication.QuestionDraft == nil ||
			*publication.QuestionDraft != current.QuestionText || publication.QuestionHash != string(current.QuestionHash) {
			return plan.ErrNotPublished
		}
		binding := plan.PublicationBinding{
			PublicationID: publication.ID, EventID: eventID, QuestionIndex: questionIndex,
			QuestionHash: current.QuestionHash, QuestionText: current.QuestionText,
			CoverageKey: current.QuestionPlan.CoverageKey,
		}
		if current.Publication != nil {
			if *current.Publication != binding {
				return plan.ErrQuestionBasisConflict
			}
			out = current
			return nil
		}
		if err := current.BindPublication(time.Now().UTC(), binding); err != nil {
			return err
		}
		data, err := json.Marshal(current)
		if err != nil || len(data) > maxQuestionBasisBytes {
			return ErrInvalid
		}
		result := tx.db.WithContext(ctx).Model(&questionBasisRow{}).
			Where("session_id = ? AND question_index = ?", scope.SessionID, questionIndex).
			Updates(map[string]any{"basis_json": data, "basis_hash": rawHash(current.BasisHash)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		out = current
		return nil
	})
	if err != nil {
		return plan.QuestionBasis{}, err
	}
	return out, nil
}

// CheckQuestionBasisPublication performs a read-only confirmation against the
// existing publication row. It never promotes a draft or changes publication
// state.
func (r *MySQL) CheckQuestionBasisPublication(ctx context.Context, scope ip.Scope, questionIndex int32, binding plan.PublicationBinding) error {
	if r.inTx || !validInterviewPlanScope(scope) || questionIndex < 1 {
		return ErrInvalid
	}
	var publication questionBasisPublicationRow
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND session_id = ? AND report_id = ? AND question_index = ?",
			scope.UserID, scope.SessionID, scope.ReportID, questionIndex).
		Take(&publication).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return plan.ErrNotPublished
	}
	if err != nil {
		return err
	}
	if publication.ID != binding.PublicationID || publication.QuestionIndex != binding.QuestionIndex ||
		publication.QuestionHash != string(binding.QuestionHash) ||
		publication.DeliveryStatus != "confirmed" || publication.DeliveryAttemptID == nil ||
		publication.ConfirmationBasis == nil ||
		(*publication.ConfirmationBasis != "server_write_accepted" && *publication.ConfirmationBasis != "client_ack") ||
		publication.ConfirmationRef == nil || publication.PublishedEventID == nil ||
		*publication.PublishedEventID != binding.EventID ||
		(publication.QuestionDraft == nil && publication.DialogueID == nil) {
		return plan.ErrNotPublished
	}
	if publication.QuestionDraft != nil {
		if *publication.QuestionDraft != binding.QuestionText {
			return plan.ErrNotPublished
		}
		return nil
	}
	// A terminal evaluation commit clears question_draft and binds the exact
	// persisted dialogue. Re-check that linked question text so historical
	// read-only verification remains exact without mutating the record.
	var dialogue struct {
		Question string `gorm:"column:question"`
	}
	err = r.db.WithContext(ctx).Table("interview_dialogues").
		Select("question").
		Where("id = ? AND user_id = ? AND report_id = ? AND question_index = ?",
			*publication.DialogueID, scope.UserID, scope.ReportID, questionIndex).
		Take(&dialogue).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && dialogue.Question != binding.QuestionText {
		return plan.ErrNotPublished
	}
	if err != nil {
		return err
	}
	return nil
}

func (tx *MySQL) checkQuestionBasisBinding(ctx context.Context, value plan.QuestionBasis) error {
	return tx.checkQuestionBasisVersion(ctx, value.Scope, value.ProjectID, value.ProjectVersionID)
}

func (tx *MySQL) checkQuestionBasisVersion(ctx context.Context, scope ip.Scope, projectID, versionID uint64) error {
	var session interviewPlanSessionRow
	if err := tx.db.WithContext(ctx).
		Select("user_id", "report_id", "session_id").
		Where("user_id = ? AND session_id = ? AND report_id = ?", scope.UserID, scope.SessionID, scope.ReportID).
		Take(&session).Error; err != nil {
		return err
	}
	var project projectRow
	if err := tx.db.WithContext(ctx).
		Where("owner_id = ? AND project_id = ? AND deleted_at IS NULL", scope.UserID, projectID).
		Take(&project).Error; err != nil {
		return err
	}
	var version projectVersionRow
	if err := tx.db.WithContext(ctx).
		Where("project_id = ? AND version_id = ? AND deleted_at IS NULL", projectID, versionID).
		Take(&version).Error; err != nil {
		return err
	}
	if version.Status != p.Ready {
		return ErrNotReady
	}
	return nil
}
