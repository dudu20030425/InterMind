//go:build integration

package interviewpersistence_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-eino-interview-agent/internal/model"
)

func TestCIMySQLMigration(t *testing.T) {
	for _, origin := range []string{"models", "original_deploy_sql"} {
		t.Run(origin, func(t *testing.T) {
			d := ciDB(t, false)
			if origin == "original_deploy_sql" {
				ciSQL(t, d.db, "DROP TABLE interview_dialogues")
				ciSQL(t, d.db, "DROP TABLE interview_record")
				b, e := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "init.sql"))
				if e != nil {
					t.Fatal(e)
				}
				for _, name := range []string{"interview_record", "interview_dialogues"} {
					start := strings.Index(string(b), "CREATE TABLE `"+name+"`")
					if start < 0 {
						t.Fatal("original parent DDL missing")
					}
					ddl := strings.SplitN(string(b)[start:], ";", 2)[0]
					ciSQL(t, d.db, ddl)
				}
			}
			ciCheckMigration(t, d, origin)
		})
	}
}
func ciCheckMigration(t *testing.T, d *ciDatabase, origin string) {
	db := d.db
	k := ciParent(t, db, 0)
	for i := 0; i < 2; i++ {
		v := model.InterviewDialogue{UserID: uint(k.UserID), ReportID: k.ReportID, Question: "legacy NULL index", Answer: "synthetic legacy"}
		if e := db.Create(&v).Error; e != nil {
			t.Fatal(e)
		}
	}
	var environment struct {
		Version, Mode, Isolation, Charset, Collation string
		Packet                                       uint64
	}
	if e := db.Raw("SELECT VERSION() AS version, @@sql_mode AS mode, @@transaction_isolation AS isolation, @@character_set_database AS charset, @@collation_database AS collation, @@max_allowed_packet AS packet").Scan(&environment).Error; e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(environment.Version, "8.0.") {
		t.Fatalf("expected real MySQL 8.0 series, got %s", environment.Version)
	}
	b, _ := json.Marshal(environment)
	t.Logf("MYSQL_ENV %s", b)
	ciMigrate(t, db, "up")
	tables := []string{"interview_state_sessions", "interview_assessment_runs", "interview_state_events", "interview_question_publications"}
	for _, name := range append([]string{"interview_record", "interview_dialogues"}, tables...) {
		var r struct{ TableName, Engine, TableCollation string }
		query := "SELECT TABLE_NAME AS table_name, ENGINE AS engine, TABLE_COLLATION AS table_collation FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?"
		rows, e := db.Raw(query, name).Rows()
		if e != nil {
			t.Fatal(e)
		}
		actual, e := rows.Columns()
		_ = rows.Close()
		if e != nil || strings.Join(actual, ",") != "table_name,engine,table_collation" {
			t.Fatal("unexpected metadata columns", actual, e)
		}
		result := db.Raw(query, name).Scan(&r)
		if result.Error != nil || result.RowsAffected != 1 || r.TableName != name {
			t.Fatalf("metadata rows=%d value=%+v err=%v", result.RowsAffected, r, result.Error)
		}
		collation := "utf8mb4_bin"
		if origin == "original_deploy_sql" && (name == "interview_record" || name == "interview_dialogues") {
			collation = "utf8mb4_0900_ai_ci"
		}
		if r.Engine != "InnoDB" || r.TableCollation != collation {
			t.Fatalf("table storage mismatch origin=%s %+v", origin, r)
		}
		var ddl struct {
			Table       string `gorm:"column:Table"`
			CreateTable string `gorm:"column:Create Table"`
		}
		if e := db.Raw("SHOW CREATE TABLE `" + name + "`").Scan(&ddl).Error; e != nil {
			t.Fatal(e)
		}
		if ddl.CreateTable == "" {
			t.Fatal("empty DDL metadata")
		}
		t.Logf("DDL %s\n%s", name, ddl.CreateTable)
	}
	var columns []struct{ TableName, ColumnName, ColumnType, IsNullable string }
	result := db.Raw("SELECT TABLE_NAME AS table_name,COLUMN_NAME AS column_name,COLUMN_TYPE AS column_type,IS_NULLABLE AS is_nullable FROM information_schema.columns WHERE table_schema=DATABASE() ORDER BY table_name,ordinal_position").Scan(&columns)
	if result.Error != nil || result.RowsAffected == 0 {
		t.Fatal("missing column metadata", result.Error)
	}
	columnMap := map[string]string{}
	for _, c := range columns {
		columnMap[c.TableName+"."+c.ColumnName] = c.ColumnType + "/" + c.IsNullable
		if (c.TableName == "interview_record" || c.TableName == "interview_dialogues") && c.ColumnName == "id" && c.ColumnType != "bigint unsigned" {
			t.Fatalf("real parent id incompatible: %+v", c)
		}
	}
	for key, want := range map[string]string{"interview_record.id": "bigint unsigned/NO", "interview_dialogues.id": "bigint unsigned/NO", "interview_dialogues.question_index": "int/YES", "interview_state_sessions.session_id": "varbinary(128)/NO", "interview_state_sessions.version": "bigint unsigned/NO", "interview_state_sessions.snapshot_json": "json/NO", "interview_state_sessions.ready_version": "bigint unsigned/YES", "interview_assessment_runs.id": "bigint unsigned/NO", "interview_state_events.event_seq": "bigint unsigned/NO", "interview_question_publications.source_run_id": "bigint unsigned/YES"} {
		if columnMap[key] != want {
			t.Errorf("column %s: got %s want %s", key, columnMap[key], want)
		}
	}
	var indexes []struct {
		TableName, IndexName, ColumnName string
		NonUnique, SeqInIndex            int
	}
	result = db.Raw("SELECT TABLE_NAME AS table_name,INDEX_NAME AS index_name,COLUMN_NAME AS column_name,NON_UNIQUE AS non_unique,SEQ_IN_INDEX AS seq_in_index FROM information_schema.statistics WHERE table_schema=DATABASE() ORDER BY table_name,index_name,seq_in_index").Scan(&indexes)
	if result.Error != nil || result.RowsAffected == 0 {
		t.Fatal("missing index metadata", result.Error)
	}
	unique := map[string][]string{}
	for _, v := range indexes {
		if v.NonUnique == 0 {
			key := v.TableName + "." + v.IndexName
			unique[key] = append(unique[key], v.ColumnName)
		}
	}
	for key, want := range map[string]string{"interview_dialogues.uq_dialogue_question": "report_id,question_index", "interview_state_sessions.uq_state_scope": "user_id,session_id,report_id", "interview_state_sessions.uq_state_report": "report_id", "interview_assessment_runs.uq_run_attempt": "session_id,question_index,attempt_id", "interview_state_events.uq_event_id": "session_id,event_id", "interview_state_events.uq_event_seq": "session_id,event_seq", "interview_question_publications.uq_publication_question": "session_id,question_index"} {
		if strings.Join(unique[key], ",") != want {
			t.Errorf("unique index %s: %v", key, unique[key])
		}
	}
	var constraints []struct{ Name, DeleteRule, TableName string }
	result = db.Raw("SELECT CONSTRAINT_NAME AS name,DELETE_RULE AS delete_rule,TABLE_NAME AS table_name FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() ORDER BY constraint_name").Scan(&constraints)
	if result.Error != nil || len(constraints) != 10 {
		t.Fatal("foreign key metadata mismatch", len(constraints), result.Error)
	}
	for _, v := range constraints {
		if v.DeleteRule != "RESTRICT" {
			t.Error("unexpected delete rule", v)
		}
	}
	metadata, _ := json.Marshal(struct {
		Origin      string
		Columns     any
		Indexes     any
		Constraints any
	}{origin, columns, indexes, constraints})
	t.Logf("SCHEMA_METADATA %s", metadata)
	if ciCount(t, db, "interview_record") != 1 || ciCount(t, db, "interview_dialogues") != 2 {
		t.Fatal("migration changed legacy data")
	}
	// Actual unique index: NULL history allowed above, non-NULL duplicate rejected.
	i := int32(1)
	v := model.InterviewDialogue{UserID: 7, ReportID: k.ReportID, QuestionIndex: &i, Question: "q", Answer: "a"}
	if e := db.Create(&v).Error; e != nil {
		t.Fatal(e)
	}
	v.ID = 0
	if e := db.Create(&v).Error; ciErrorCode(e) != 1062 {
		t.Fatalf("legacy unique index not enforced: %v", e)
	}
	// The production Repository explicitly supplies these timestamps; its Model
	// disables automatic assignment. Constraint-only rows must do the same.
	now := time.Now().UTC()
	root := model.InterviewStateSession{SessionID: k.SessionID, UserID: k.UserID, ReportID: k.ReportID, SchemaVersion: 1, Phase: "active", SnapshotJSON: []byte("{}"), CommandsJSON: []byte("{}"), CreatedAt: now, UpdatedAt: now}
	if e := db.Create(&root).Error; e != nil {
		t.Fatal(e)
	}
	root.SessionID += "-duplicate"
	if e := db.Create(&root).Error; ciErrorCode(e) != 1062 {
		t.Fatalf("report uniqueness not enforced: %v", e)
	}
	root.ReportID += 99999
	if e := db.Create(&root).Error; ciErrorCode(e) != 1452 {
		t.Fatalf("parent FK not enforced: %v", e)
	}
	if e := db.Exec("DELETE FROM interview_record WHERE id=?", k.ReportID).Error; ciErrorCode(e) != 1451 {
		t.Fatalf("RESTRICT not enforced: %v", e)
	}
	q := model.InterviewQuestionPublication{UserID: k.UserID, SessionID: k.SessionID, ReportID: k.ReportID, SchemaVersion: 1, QuestionIndex: 1, TopicID: "test", Strategy: "NEW_TOPIC", DeliveryStatus: "prepared", QuestionHash: strings.Repeat("0", 64)}
	if e := db.Create(&q).Error; e != nil {
		t.Fatal(e)
	}
	q.ID = 0
	if e := db.Create(&q).Error; ciErrorCode(e) != 1062 {
		t.Fatal("publication unique not enforced", e)
	}
	q.UserID++
	q.QuestionIndex = 2
	if e := db.Create(&q).Error; ciErrorCode(e) != 1452 {
		t.Fatal("compound scope FK not enforced", e)
	}
	if e := db.Exec("DELETE FROM interview_state_sessions WHERE session_id=?", k.SessionID).Error; ciErrorCode(e) != 1451 {
		t.Fatal("scope RESTRICT not enforced", e)
	}
	ciMigrate(t, db, "down")
	for _, name := range tables {
		if db.Migrator().HasTable(name) {
			t.Fatalf("Down left %s", name)
		}
	}
	if ciCount(t, db, "interview_record") != 1 || ciCount(t, db, "interview_dialogues") != 3 {
		t.Fatal("Down damaged old data")
	}
	ciMigrate(t, db, "up")
	t.Log("PASS Up / Down / Up; legacy NULL+unique/FK/RESTRICT preserved")
}

func TestCIMySQLDDLPartialFailure(t *testing.T) {
	d := ciDB(t, false)
	db := d.db
	ciSQL(t, db, "DROP TABLE interview_dialogues")
	stmts := ciMigration(t, "up")
	ciSQL(t, db, stmts[0])
	if e := db.Exec(stmts[1]).Error; e == nil {
		t.Fatal("missing real parent should fail DDL")
	}
	if !db.Migrator().HasTable("interview_state_sessions") || db.Migrator().HasTable("interview_question_publications") {
		t.Fatal("unexpected partial DDL state")
	}
	if e := db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin").AutoMigrate(&model.InterviewDialogue{}); e != nil {
		t.Fatal(e)
	}
	for _, s := range stmts[1:] {
		ciSQL(t, db, s)
	}
	ciMigrate(t, db, "down")
	ciMigrate(t, db, "up")
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	ciSQL(t, tx, "CREATE TABLE ci_ddl_marker(id INT PRIMARY KEY) ENGINE=InnoDB")
	_ = tx.Rollback().Error
	if !db.Migrator().HasTable("ci_ddl_marker") {
		t.Fatal("expected MySQL DDL implicit commit")
	}
	t.Log("PASS partial DDL retained first table; restored actual parent then resumed remaining statements; DDL survives ROLLBACK")
}
