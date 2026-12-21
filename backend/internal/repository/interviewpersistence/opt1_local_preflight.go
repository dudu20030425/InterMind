package interviewpersistence

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"ai-eino-interview-agent/internal/config"
	driver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	mysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

var ErrOpt1LocalPreflight = errors.New("Opt1 core requires a verified isolated local MySQL database and schema")

func validOpt1LocalDSN(dsn *driver.Config) bool {
	if !config.Global.Optimization02.Enabled || config.Global.Optimization02.Local == nil || dsn == nil {
		return false
	}
	expected, err := driver.ParseDSN(config.Global.Database.DSN)
	if err != nil || expected == nil || expected.Net != "tcp" {
		return false
	}
	if dsn.Net != "tcp" || dsn.Addr != expected.Addr || dsn.DBName != expected.DBName || dsn.User != expected.User {
		return false
	}
	if dsn.DBName != config.Global.Optimization02.Local.Schema || !strings.HasPrefix(dsn.User, "opt123_") {
		return false
	}
	host, portText, splitErr := net.SplitHostPort(dsn.Addr)
	ip := net.ParseIP(host)
	port, parseErr := strconv.Atoi(portText)
	return splitErr == nil && parseErr == nil && ip != nil && ip.IsLoopback() && port >= 20000 && port <= 65535
}

// NewVerifiedLocalOpt1 binds only the application's actual, isolated DB pool.
// It never migrates and never returns a repository on partial evidence.
func NewVerifiedLocalOpt1(ctx context.Context, db *gorm.DB, expectedServerID string) (*MySQL, error) {
	serverID, err := uuid.Parse(expectedServerID)
	if err != nil || serverID == uuid.Nil || ctx == nil || db == nil {
		return nil, ErrOpt1LocalPreflight
	}
	d, ok := db.Dialector.(*mysql.Dialector)
	if !ok || d.Config == nil || !validOpt1LocalDSN(d.DSNConfig) {
		return nil, ErrOpt1LocalPreflight
	}
	r, err := New(db, 5*time.Second)
	if err != nil {
		return nil, ErrOpt1LocalPreflight
	}
	err = r.transaction(ctx, true, func(tx *gorm.DB) error {
		var schema, actualID, currentUser string
		if err := tx.Raw("SELECT DATABASE(), @@server_uuid, CURRENT_USER()").Row().Scan(&schema, &actualID, &currentUser); err != nil {
			return err
		}
		if schema != config.Global.Optimization02.Local.Schema ||
			!strings.EqualFold(actualID, serverID.String()) ||
			!strings.HasPrefix(currentUser, "opt123_") {
			return ErrOpt1LocalPreflight
		}
		for _, table := range reportFeatureTables {
			if err := probeReportTable(tx, table); err != nil {
				return err
			}
		}
		if err := requireCompletedReportMigration(tx); err != nil {
			return err
		}
		var key string
		err := tx.Raw("SELECT COALESCE(GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX), '') FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='interview_dialogues' AND index_name='uq_dialogue_question' AND non_unique=0").Row().Scan(&key)
		if err != nil || key != "report_id,question_index" {
			return ErrOpt1LocalPreflight
		}
		return nil
	})
	if err != nil {
		return nil, ErrOpt1LocalPreflight
	}
	return r, nil
}
