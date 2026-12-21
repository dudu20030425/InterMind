//go:build integration

package interviewpersistence_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/internal/model"
	repo "ai-eino-interview-agent/internal/repository/interviewpersistence"
	svc "ai-eino-interview-agent/internal/service/interviewpersistence"
	driver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Never reads application configuration. Explicit tagged execution without a
// reachable isolated server FAILS; normal tests cannot enter this fixture.
type ciDatabase struct {
	db     *gorm.DB
	config driver.Config
}

func ciOpen(t *testing.T, c driver.Config) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(mysql.Open(c.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("isolated MySQL open failed (%T); DSN omitted", err)
	}
	raw, err := db.DB()
	if err != nil {
		t.Fatal("SQL pool unavailable")
	}
	raw.SetMaxOpenConns(8)
	raw.SetMaxIdleConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = raw.PingContext(ctx); err != nil {
		t.Fatalf("isolated MySQL ping failed (%T)", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return db
}

func ciDB(t *testing.T, migrate bool) *ciDatabase {
	t.Helper()
	raw := os.Getenv("OPTIMIZATION01_MYSQL_DSN")
	if raw == "" {
		t.Fatal("BLOCKED: integration requires explicit OPTIMIZATION01_MYSQL_DSN; no Skip")
	}
	c, err := driver.ParseDSN(raw)
	if err != nil {
		t.Fatal("invalid isolated test DSN; value omitted")
	}
	if c.Net != "tcp" || c.Addr != "127.0.0.1:3306" || c.DBName != "" || c.User != "ci_acceptance" || c.Passwd == "" {
		t.Fatal("refusing non-isolated CI connection contract")
	}
	c.ParseTime = true
	c.Timeout = 10 * time.Second
	c.ReadTimeout = 30 * time.Second
	c.WriteTimeout = 30 * time.Second
	admin := ciOpen(t, *c)
	name := "optimization01_ci_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ciSQL(t, admin, "CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
	// Cleanup is limited to the fixture's literal generated database, never a caller database.
	t.Cleanup(func() {
		if strings.HasPrefix(name, "optimization01_ci_") {
			if err := admin.Exec("DROP DATABASE `" + name + "`").Error; err != nil {
				t.Errorf("test database cleanup failed (%T)", err)
			}
		}
	})
	c.DBName = name
	db := ciOpen(t, *c)
	// Use ALL fields of the real legacy/report Models, not reduced parent tables.
	if err = db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin").AutoMigrate(&model.InterviewRecord{}, &model.InterviewDialogue{}, &model.InterviewEvaluation{}, &model.AnswerReport{}); err != nil {
		t.Fatalf("real parent Models AutoMigrate: %v", err)
	}
	x := &ciDatabase{db: db, config: *c}
	if migrate {
		ciMigrate(t, db, "up")
	}
	return x
}
func (x *ciDatabase) reopen(t *testing.T) *gorm.DB { return ciOpen(t, x.config) }
func ciSQL(t *testing.T, db *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := db.Exec(query, args...).Error; err != nil {
		t.Fatalf("test SQL failed (%T): %v", err, err)
	}
}
func ciMigration(t *testing.T, direction string) []string {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "migrations", "20261128_optimization01_state_v1."+direction+".sql"))
	if e != nil {
		t.Fatal(e)
	}
	var statements []string
	// These checked-in migrations use full-line -- comments and plain DDL.
	// Remove only those comments before splitting; their prose contains ';'.
	// SQL statements themselves and the original migration files stay unchanged.
	var sqlLines []string
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			sqlLines = append(sqlLines, line)
		}
	}
	for _, s := range strings.Split(strings.Join(sqlLines, "\n"), ";") {
		if strings.TrimSpace(s) != "" {
			statements = append(statements, s)
		}
	}
	return statements
}

func TestCIMigrationLoaderOffline(t *testing.T) {
	for _, direction := range []string{"up", "down"} {
		statements := ciMigration(t, direction)
		if len(statements) != 5 || strings.Contains(statements[0], "these statements") || strings.Contains(statements[0], "--") {
			t.Fatalf("invalid %s migration statement boundaries", direction)
		}
	}
}
func ciMigrate(t *testing.T, db *gorm.DB, direction string) {
	t.Helper()
	for i, s := range ciMigration(t, direction) {
		if e := db.Exec(s).Error; e != nil {
			t.Fatalf("migration %s statement %d: %v", direction, i, e)
		}
	}
}
func ciParent(t *testing.T, db *gorm.DB, id uint64) repo.OwnerKey {
	t.Helper()
	row := model.InterviewRecord{ID: id, UserID: 7, Type: "专项面试", Difficulty: "advanced", Domain: "Python", Status: "pending"}
	if e := db.Create(&row).Error; e != nil {
		t.Fatal(e)
	}
	return repo.OwnerKey{UserID: 7, ReportID: row.ID, SessionID: "CI-" + uuid.NewString()}
}

type ciHarness struct {
	*combined // reuse existing pure request/publish/load/assess helpers and Mock workflow/observer
	database  *ciDatabase
	db        *gorm.DB
	timings   map[string][]time.Duration
}

func ciHarnessAt(t *testing.T, d *ciDatabase, total int32, followups int) *ciHarness {
	t.Helper()
	k := ciParent(t, d.db, 0)
	r, e := repo.New(d.db, 15*time.Second)
	r = ok(t, r, e)
	w, o := &workflowStub{mode: "incorrect"}, &observerStub{}
	s, e := svc.New(r, w, o)
	s = ok(t, s, e)
	x := &ciHarness{combined: &combined{r: r, s: s, w: w, o: o, k: k}, database: d, db: d.db, timings: map[string][]time.Duration{}}
	_, e = s.CreateSession(context.Background(), k, repo.CreateCommand{CommandID: "create", TotalLimit: total, FollowUpLimit: followups})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.PrepareInitial(context.Background(), k, repo.CommandMeta{ID: "initial", ExpectedVersion: 0}, "question-1", "Topic-A")
	if e != nil {
		t.Fatal(e)
	}
	x.publish(t, 1)
	x.save(t, 1, "question-1")
	return x
}
func ciHarnessNew(t *testing.T, total int32, followups int) *ciHarness {
	return ciHarnessAt(t, ciDB(t, true), total, followups)
}
func (x *ciHarness) save(t *testing.T, index int32, question string) {
	t.Helper()
	d := model.InterviewDialogue{UserID: uint(x.k.UserID), ReportID: x.k.ReportID, QuestionIndex: &index, Question: question, Answer: "claim with conditions"}
	// Exactly the legacy table contract; do not change the application's global DAO connection.
	if e := x.db.Create(&d).Error; e != nil {
		t.Fatal(e)
	}
}
func (x *ciHarness) measure(name string, f func()) {
	start := time.Now()
	f()
	x.timings[name] = append(x.timings[name], time.Since(start))
}
func (x *ciHarness) secondReal(t *testing.T) svc.Result {
	t.Helper()
	v := x.assess(t, 1)
	if v.Draft == nil || !v.Draft.Prepared {
		t.Fatal("challenge missing")
	}
	x.publish(t, 2)
	x.save(t, 2, v.Draft.QuestionText)
	return v
}
func (x *ciHarness) finish(t *testing.T) repo.ReadyBundle {
	t.Helper()
	l := x.load(t)
	v, e := x.s.Finalize(context.Background(), x.k, repo.CommandMeta{ID: "end", ExpectedVersion: l.Snapshot.Version}, repo.FinalizeCommand{EndEventID: "end-event", Reason: "CI explicit end after terminal evaluation", Unanswered: []int32{}, AbandonPrepared: true})
	v = ok(t, v, e)
	return *v.Bundle
}
func ciCommand(t *testing.T, x *ciHarness, id string) (repo.CommandMeta, repo.EvaluationCommand) {
	t.Helper()
	var row model.InterviewStateSession
	if e := x.db.Where("session_id = ?", x.k.SessionID).Take(&row).Error; e != nil {
		t.Fatal(e)
	}
	var j journalWire
	if e := json.Unmarshal(row.CommandsJSON, &j); e != nil {
		t.Fatal(e)
	}
	for _, v := range j.Commands {
		if v.ID == id {
			var q requestWire
			var c repo.EvaluationCommand
			if e := json.Unmarshal([]byte(v.Request), &q); e != nil {
				t.Fatal(e)
			}
			if e := json.Unmarshal(q.Body, &c); e != nil {
				t.Fatal(e)
			}
			return repo.CommandMeta{ID: id, ExpectedVersion: q.ExpectedVersion}, c
		}
	}
	t.Fatal("command not found")
	return repo.CommandMeta{}, repo.EvaluationCommand{}
}
func ciCount(t *testing.T, db *gorm.DB, table string) int64 {
	t.Helper()
	var n int64
	if e := db.Table(table).Count(&n).Error; e != nil {
		t.Fatal(e)
	}
	return n
}
func ciErrorCode(err error) uint16 {
	var e *driver.MySQLError
	if errors.As(err, &e) {
		return e.Number
	}
	return 0
}
