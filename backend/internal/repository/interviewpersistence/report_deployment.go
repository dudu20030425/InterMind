package interviewpersistence

import (
	"context"
	"errors"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// LegacyOnly is an operator attestation about this database's ENTIRE history,
// not the current Engine feature switch. Once migrated, use Mixed permanently.
type ReportDeploymentMode string

const (
	ReportsMixed      ReportDeploymentMode = "mixed"
	ReportsLegacyOnly ReportDeploymentMode = "legacy_only"
)

var ErrReportDeployment = errors.New("report deployment mode conflicts with database evidence")

var reportFeatureTables = [...]string{"interview_state_sessions", "interview_assessment_runs", "interview_state_events", "interview_question_publications"}

func probeReportTable(tx *gorm.DB, table string) error {
	rows, err := tx.Raw("SELECT 1 FROM `" + table + "` LIMIT 0").Rows()
	if err != nil {
		return err
	}
	return rows.Close()
}

// The existing Up migration's final atomic statement adds these three FKs.
// Four table names alone do not prove that this last DDL step completed.
func requireCompletedReportMigration(tx *gorm.DB) error {
	var count int64
	err := tx.Raw("SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() AND table_name='interview_question_publications' AND referenced_table_name='interview_assessment_runs' AND delete_rule='RESTRICT' AND constraint_name IN ('fk_publication_source','fk_publication_canonical','fk_publication_terminal')").Row().Scan(&count)
	if err != nil {
		return databaseError(err)
	}
	if count != 3 {
		return ErrReportDeployment
	}
	return nil
}

func ParseReportDeploymentMode(s string) (ReportDeploymentMode, error) {
	switch ReportDeploymentMode(s) {
	case ReportsMixed, ReportsLegacyOnly:
		return ReportDeploymentMode(s), nil
	default:
		return "", ErrInvalid
	}
}

// ResolveLegacyReport does NOT recover from a failed mixed read. It is a
// separate explicit, attested deployment path. Every read rechecks conflicts.
func (r *MySQL) ResolveLegacyReport(ctx context.Context, user, report uint64) (ReportRead, error) {
	out := ReportRead{EventSources: []ReportEventSource{}}
	if user == 0 || report == 0 {
		return out, ErrInvalid
	}
	err := r.transaction(ctx, true, func(tx *gorm.DB) error {
		if err := parent(tx, OwnerKey{UserID: user, ReportID: report}, false); err != nil {
			return err
		}
		for _, table := range reportFeatureTables {
			// A direct probe distinguishes absent table 1146 from denied permission
			// 1142. information_schema visibility alone cannot prove absence.
			err := probeReportTable(tx, table)
			if err == nil {
				return ErrReportDeployment
			}
			var sqlError *driver.MySQLError
			if !errors.As(err, &sqlError) || sqlError.Number != 1146 {
				return databaseError(err)
			}
		}
		// Search the whole original cache, including deleted rows: another
		// user's structured record also invalidates the legacy-only attestation.
		for _, item := range []struct{ table, column string }{{"interview_evaluation", "dimensions"}, {"answer_report", "records"}} {
			var found bool
			query := "SELECT EXISTS(SELECT 1 FROM `" + item.table + "` WHERE COALESCE(JSON_CONTAINS_PATH(`" + item.column + "`, 'one', '$[*].optimization01'),0)=1)"
			if err := tx.Raw(query).Row().Scan(&found); err != nil {
				return databaseError(err)
			}
			if found {
				return ErrReportDeployment
			}
		}
		out.Legacy = true
		return nil
	})
	return out, err
}
