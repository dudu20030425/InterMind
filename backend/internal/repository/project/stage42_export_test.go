package project

import (
	ip "ai-eino-interview-agent/chatApp/contract/interviewpersist"
)

type stage42SessionRow struct {
	UserID    uint64 `gorm:"column:user_id"`
	ReportID  uint64 `gorm:"column:report_id"`
	SessionID string `gorm:"column:session_id"`
}

func (stage42SessionRow) TableName() string { return "interview_state_sessions" }

// Stage42SeedSessionForTest creates only the FK/authority tuple in the offline
// SQL test double. It does not stand in for real Opt1 session state.
func (r *MySQL) Stage42SeedSessionForTest(scope ip.Scope) error {
	row := stage42SessionRow{UserID: scope.UserID, ReportID: scope.ReportID, SessionID: scope.SessionID}
	return r.db.Table("interview_state_sessions").Create(&row).Error
}
