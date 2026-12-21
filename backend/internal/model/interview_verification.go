package model

// Immutable, optional Hybrid extension. Existing Stage3 tables are unchanged.
type InterviewVerificationDetail struct {
	RunID         uint64 `gorm:"primaryKey;autoIncrement:false"`
	UserID        uint64 `gorm:"not null;index:idx_verification_owner,priority:1"`
	ReportID      uint64 `gorm:"not null;index:idx_verification_owner,priority:2"`
	SessionID     string `gorm:"size:128;not null;index:idx_verification_owner,priority:3"`
	AttemptID     string `gorm:"size:128;not null"`
	SchemaVersion string `gorm:"size:64;not null"`
	PayloadJSON   []byte `gorm:"type:json;not null"`
	ContentHash   string `gorm:"size:64;not null"`
}

func (InterviewVerificationDetail) TableName() string { return "interview_verification_details" }
