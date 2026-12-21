package model

import "time"

// These four models are deliberately NOT registered with startup AutoMigrate.
// Explicit migrations own constraints; repositories must validate JSON projections.
type InterviewStateSession struct {
	SessionID            string    `gorm:"column:session_id;type:varbinary(128);primaryKey;uniqueIndex:uq_state_scope,priority:2"`
	UserID               uint64    `gorm:"column:user_id;type:bigint unsigned;not null;uniqueIndex:uq_state_scope,priority:1;index:idx_state_user_phase,priority:1"`
	ReportID             uint64    `gorm:"column:report_id;type:bigint unsigned;not null;uniqueIndex:uq_state_report;uniqueIndex:uq_state_scope,priority:3"`
	Version              uint64    `gorm:"column:version;type:bigint unsigned;not null"`
	LastEventSeq         uint64    `gorm:"column:last_event_seq;type:bigint unsigned;not null"`
	SchemaVersion        uint16    `gorm:"column:schema_version;type:smallint unsigned;not null"`
	Phase                string    `gorm:"column:phase;type:varchar(32);not null;index:idx_state_user_phase,priority:2"`
	TotalLimit           int32     `gorm:"column:total_limit;type:int;not null"`
	PublishedCount       int32     `gorm:"column:published_count;type:int;not null"`
	DefaultFollowUpLimit int       `gorm:"column:default_follow_up_limit;type:bigint;not null"`
	CurrentTopicID       string    `gorm:"column:current_topic_id;type:varbinary(256);not null"`
	Ended                bool      `gorm:"column:ended;type:tinyint(1);not null"`
	SnapshotJSON         []byte    `gorm:"column:snapshot_json;type:json;not null"`
	SnapshotHash         string    `gorm:"column:snapshot_hash;type:char(64);not null"`
	LedgerHash           string    `gorm:"column:ledger_hash;type:char(64);not null"`
	CommandsJSON         []byte    `gorm:"column:commands_json;type:json;not null"`
	CommandsHash         string    `gorm:"column:commands_hash;type:char(64);not null"`
	ReadyVersion         *uint64   `gorm:"column:ready_version;type:bigint unsigned"`
	CreatedAt            time.Time `gorm:"column:created_at;type:datetime(3);not null;autoCreateTime:false"`
	UpdatedAt            time.Time `gorm:"column:updated_at;type:datetime(3);not null;autoUpdateTime:false;index:idx_state_user_phase,priority:3"`
}

func (InterviewStateSession) TableName() string { return "interview_state_sessions" }

type InterviewAssessmentRun struct {
	ID                    uint64    `gorm:"column:id;type:bigint unsigned;primaryKey;autoIncrement"`
	UserID                uint64    `gorm:"column:user_id;type:bigint unsigned;not null;index:idx_run_question,priority:1"`
	SessionID             string    `gorm:"column:session_id;type:varbinary(128);not null;uniqueIndex:uq_run_attempt,priority:1;index:idx_run_question,priority:2"`
	ReportID              uint64    `gorm:"column:report_id;type:bigint unsigned;not null"`
	QuestionIndex         int32     `gorm:"column:question_index;type:int;not null;uniqueIndex:uq_run_attempt,priority:2;index:idx_run_question,priority:3"`
	DialogueID            uint64    `gorm:"column:dialogue_id;type:bigint unsigned;not null"`
	AttemptID             string    `gorm:"column:attempt_id;type:varbinary(128);not null;uniqueIndex:uq_run_attempt,priority:3"`
	Complete              bool      `gorm:"column:complete;type:tinyint(1);not null"`
	SchemaVersion         uint16    `gorm:"column:schema_version;type:smallint unsigned;not null"`
	QualityStatus         string    `gorm:"column:quality_status;type:varchar(24);not null"`
	FactStatus            string    `gorm:"column:fact_status;type:varchar(24);not null"`
	AssessmentStatus      string    `gorm:"column:assessment_status;type:varchar(32);not null"`
	WorkflowStatus        string    `gorm:"column:workflow_status;type:varchar(32);not null"`
	SelectedFactIndex     *int      `gorm:"column:selected_fact_index;type:bigint"`
	DecisionBaseVersion   *uint64   `gorm:"column:decision_base_version;type:bigint unsigned"`
	GeneratedQuestionHash *string   `gorm:"column:generated_question_hash;type:char(64)"`
	PayloadJSON           []byte    `gorm:"column:payload_json;type:json"`
	ContentHash           *string   `gorm:"column:content_hash;type:char(64)"`
	AppliedVersion        uint64    `gorm:"column:applied_version;type:bigint unsigned;not null"`
	RecordedAt            time.Time `gorm:"column:recorded_at;type:datetime(3);not null"`
}

func (InterviewAssessmentRun) TableName() string { return "interview_assessment_runs" }

type InterviewStateEvent struct {
	ID              uint64  `gorm:"column:id;type:bigint unsigned;primaryKey;autoIncrement"`
	UserID          uint64  `gorm:"column:user_id;type:bigint unsigned;not null"`
	SessionID       string  `gorm:"column:session_id;type:varbinary(128);not null;uniqueIndex:uq_event_id,priority:1;uniqueIndex:uq_event_seq,priority:1;index:idx_event_target,priority:1"`
	ReportID        uint64  `gorm:"column:report_id;type:bigint unsigned;not null"`
	EventID         string  `gorm:"column:event_id;type:varbinary(256);not null;uniqueIndex:uq_event_id,priority:2"`
	EventSeq        uint64  `gorm:"column:event_seq;type:bigint unsigned;not null;uniqueIndex:uq_event_seq,priority:2"`
	AppliedVersion  uint64  `gorm:"column:applied_version;type:bigint unsigned;not null"`
	SchemaVersion   uint16  `gorm:"column:schema_version;type:smallint unsigned;not null"`
	Kind            string  `gorm:"column:kind;type:varchar(32);not null"`
	QuestionIndex   int32   `gorm:"column:question_index;type:int;not null"`
	TopicID         string  `gorm:"column:topic_id;type:varbinary(256);not null"`
	TargetErrorID   string  `gorm:"column:target_error_id;type:varbinary(256);not null;index:idx_event_target,priority:2"`
	SourceRunID     *uint64 `gorm:"column:source_run_id;type:bigint unsigned"`
	SourceFactIndex *int    `gorm:"column:source_fact_index;type:bigint"`
	PayloadJSON     []byte  `gorm:"column:payload_json;type:json;not null"`
	ContentHash     string  `gorm:"column:content_hash;type:char(64);not null"`
}

func (InterviewStateEvent) TableName() string { return "interview_state_events" }

type InterviewQuestionPublication struct {
	ID                   uint64  `gorm:"column:id;type:bigint unsigned;primaryKey;autoIncrement"`
	UserID               uint64  `gorm:"column:user_id;type:bigint unsigned;not null"`
	SessionID            string  `gorm:"column:session_id;type:varbinary(128);not null;uniqueIndex:uq_publication_question,priority:1;uniqueIndex:uq_publication_event,priority:1"`
	ReportID             uint64  `gorm:"column:report_id;type:bigint unsigned;not null"`
	SchemaVersion        uint16  `gorm:"column:schema_version;type:smallint unsigned;not null"`
	QuestionIndex        int32   `gorm:"column:question_index;type:int;not null;uniqueIndex:uq_publication_question,priority:2"`
	TopicID              string  `gorm:"column:topic_id;type:varbinary(256);not null"`
	Strategy             string  `gorm:"column:strategy;type:varchar(32);not null"`
	TargetErrorID        string  `gorm:"column:target_error_id;type:varbinary(256);not null"`
	Initial              bool    `gorm:"column:initial;type:tinyint(1);not null"`
	SourceRunID          *uint64 `gorm:"column:source_run_id;type:bigint unsigned"`
	CanonicalRunID       *uint64 `gorm:"column:canonical_run_id;type:bigint unsigned"`
	CanonicalAttemptID   *string `gorm:"column:canonical_attempt_id;type:varbinary(128)"`
	CanonicalContentHash *string `gorm:"column:canonical_content_hash;type:char(64)"`
	TerminalRunID        *uint64 `gorm:"column:terminal_run_id;type:bigint unsigned"`
	TerminalAttemptID    *string `gorm:"column:terminal_attempt_id;type:varbinary(128)"`
	TerminalContentHash  *string `gorm:"column:terminal_content_hash;type:char(64)"`
	BaseVersion          uint64  `gorm:"column:base_version;type:bigint unsigned;not null"`
	QuestionHash         string  `gorm:"column:question_hash;type:char(64);not null"`
	QuestionDraft        *string `gorm:"column:question_draft;type:text"`
	DialogueID           *uint64 `gorm:"column:dialogue_id;type:bigint unsigned;uniqueIndex:uq_publication_dialogue"`
	DeliveryStatus       string  `gorm:"column:delivery_status;type:varchar(24);not null"`
	DeliveryAttemptID    *string `gorm:"column:delivery_attempt_id;type:varbinary(128)"`
	DeliveryErrorJSON    []byte  `gorm:"column:delivery_error_json;type:json"`
	ConfirmationBasis    *string `gorm:"column:confirmation_basis;type:varchar(32)"`
	ConfirmationRef      *string `gorm:"column:confirmation_ref;type:varbinary(256)"`
	PublishedEventID     *string `gorm:"column:published_event_id;type:varbinary(256);uniqueIndex:uq_publication_event,priority:2"`
}

func (InterviewQuestionPublication) TableName() string { return "interview_question_publications" }
