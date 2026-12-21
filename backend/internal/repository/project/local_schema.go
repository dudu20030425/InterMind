package project

import (
	"context"
	"regexp"

	p "ai-eino-interview-agent/internal/domain/project"
)

var localSchema = regexp.MustCompile("^interview_opt123_local_[a-z0-9_]{1,38}$")

const intermindSchema = "intermind"

func IsLocalSchemaName(name string) bool {
	return name == intermindSchema || localSchema.MatchString(name)
}

// VerifyLocalSchema requires a pre-provisioned, dedicated database and the
// project tables needed by these workers. This read does not migrate anything.
func (r *MySQL) VerifyLocalSchema(ctx context.Context, expected string) error {
	if ctx == nil || r == nil || r.db == nil || r.inTx || !IsLocalSchemaName(expected) {
		return p.ErrProductionIndexDisabled
	}
	db := r.db.WithContext(ctx)
	var actual string
	if err := db.Raw("SELECT DATABASE()").Scan(&actual).Error; err != nil || actual != expected {
		return p.ErrProductionIndexDisabled
	}
	var count int64
	tables := []string{"opt2_projects", "opt2_project_versions", "opt2_project_files", "opt2_symbols", "opt2_occurrences", "opt2_chunks", "opt2_import_jobs", "opt2_project_topics", "opt2_interview_plans", "opt2_question_bases", "interview_state_sessions", "interview_question_publications", "interview_assessment_runs", "interview_state_events"}
	if err := db.Table("information_schema.tables").Where("table_schema = DATABASE() AND table_type = 'BASE TABLE' AND table_name IN ?", tables).Count(&count).Error; err != nil || count != int64(len(tables)) {
		return p.ErrProductionIndexDisabled
	}
	return ctx.Err()
}
