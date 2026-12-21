package interviewpersistence

import "gorm.io/gorm"

// Test bridge only; the driver and production connection remain unchanged.
func OfflineReportDB(r *MySQL) *gorm.DB { return r.db }
