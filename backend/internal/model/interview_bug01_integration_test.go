package model

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Opt-in only. Never reads application config or production environment files.
// Creates/drops exclusively a generated bug01_test_* database on the supplied server.
func TestBug01MySQL(t *testing.T) {
	dsn := os.Getenv("BUG01_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("no explicitly isolated MySQL test server supplied")
	}
	cfg, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	cfg.DBName = ""
	cfg.ParseTime = true
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = 5 * time.Second
	cfg.WriteTimeout = 5 * time.Second
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	initSQL, err := os.ReadFile(filepath.Join("..", "..", "deploy", "init.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"new_init", "legacy_init", "gorm"} {
		legacy := variant == "legacy_init"
		name := "bug01_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := admin.Exec("CREATE DATABASE `" + name + "`"); err != nil {
			t.Fatal(err)
		}
		defer admin.Exec("DROP DATABASE `" + name + "`")
		cfg.DBName = name
		db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := db.DB()
		defer raw.Close()
		if variant == "gorm" {
			if err := db.AutoMigrate(&InterviewRecord{}, &InterviewDialogue{}); err != nil {
				t.Fatal(err)
			}
		} else {
			for _, table := range []string{"interview_record", "interview_dialogues"} {
				text := string(initSQL)
				start := strings.Index(text, "CREATE TABLE `"+table+"`")
				ddl := strings.SplitN(text[start:], ";", 2)[0]
				if legacy && table == "interview_dialogues" {
					ddl = strings.ReplaceAll(ddl, "  `question_index` int DEFAULT NULL,\n", "")
					ddl = strings.ReplaceAll(ddl, "  UNIQUE KEY `uq_dialogue_question` (`report_id`,`question_index`),\n", "")
					ddl = strings.ReplaceAll(ddl, "NOT NULL DEFAULT 0 COMMENT", "NOT NULL COMMENT")
				}
				if err := db.Exec(ddl).Error; err != nil {
					t.Fatal(err)
				}
			}
		}
		if legacy {
			if err := db.Exec("INSERT INTO interview_dialogues (user_id,topic_id,parent_id,report_id,question,answer) VALUES (1,0,0,999,'old','old')").Error; err != nil {
				t.Fatal(err)
			}
			migration, err := os.ReadFile(filepath.Join("..", "..", "deploy", "migrations", "20261123_bug01.sql"))
			if err != nil {
				t.Fatal(err)
			}
			var statements string
			for _, line := range strings.Split(string(migration), "\n") {
				if !strings.HasPrefix(strings.TrimSpace(line), "--") {
					statements += line + "\n"
				}
			}
			for _, stmt := range strings.Split(statements, ";") {
				if strings.TrimSpace(stmt) != "" {
					if err := db.Exec(stmt).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if legacy {
			var historical InterviewDialogue
			if err := db.Where("report_id = 999").First(&historical).Error; err != nil || historical.QuestionIndex != nil || historical.Answer != "old" {
				t.Fatal("historical data changed", err)
			}
		}
		previous := getDB
		SetDBGetter(func() *gorm.DB { return db })
		func() {
			defer SetDBGetter(previous)
			record := &InterviewRecord{UserID: 1, Type: "test", Domain: "Go", Difficulty: "test"}
			id, err := InterviewRecordDao.CreateInterviewRecord(record)
			if err != nil {
				t.Fatal(err)
			}
			index := int32(1)
			answer := &InterviewDialogue{UserID: 1, ReportID: id, QuestionIndex: &index, Question: "q", Answer: "a"}
			if err := InterviewDialogueDao.CreateContext(context.Background(), answer); err != nil {
				t.Fatal(err)
			}
			answer.ID = 0
			if err := InterviewDialogueDao.CreateContext(context.Background(), answer); err != nil {
				t.Fatal(err)
			}
			answer.ID = 0
			answer.Answer = "conflict"
			if err := InterviewDialogueDao.CreateContext(context.Background(), answer); err == nil {
				t.Fatal("conflicting answer accepted")
			}
			rows, err := InterviewDialogueDao.GetInterviewDialoguesByUserIdAndRecordId(1, id)
			if err != nil || len(*rows) != 1 {
				t.Fatal("duplicate or missing dialogue", err)
			}
			if err := InterviewRecordDao.UpdateInterviewRecordContext(context.Background(), &InterviewRecord{ID: id, UserID: 1, Status: "completed"}); err != nil {
				t.Fatal(err)
			}
			if err := InterviewRecordDao.UpdateInterviewRecordContext(context.Background(), &InterviewRecord{ID: id, UserID: 2, Status: "completed"}); err == nil {
				t.Fatal("ownership/missing row ignored")
			}
		}()
	}
}
