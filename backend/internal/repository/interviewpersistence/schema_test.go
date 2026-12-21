package interviewpersistence

import (
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"ai-eino-interview-agent/internal/model"
	"gorm.io/gorm/schema"
)

func TestModelsMatchExplicitMigration(t *testing.T) {
	data, err := os.ReadFile("../../../deploy/migrations/20261128_optimization01_state_v1.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	models := []any{&model.InterviewStateSession{}, &model.InterviewQuestionPublication{}, &model.InterviewAssessmentRun{}, &model.InterviewStateEvent{}}
	for _, v := range models {
		s, err := schema.Parse(v, &sync.Map{}, schema.NamingStrategy{})
		if err != nil {
			t.Fatal(err)
		}
		t.Run(s.Table, func(t *testing.T) {
			re := regexp.MustCompile("(?s)CREATE TABLE `" + s.Table + "` \\((.*?)\\) ENGINE=InnoDB")
			parts := re.FindStringSubmatch(sql)
			if len(parts) != 2 {
				t.Fatal("missing explicit table")
			}
			body := parts[1]
			fields := map[string]string{}
			for _, line := range strings.Split(body, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "`") {
					end := strings.Index(line[1:], "`") + 1
					fields[line[1:end]] = line[end+1:]
				}
			}
			if len(fields) != len(s.DBNames) {
				t.Fatal("model/DDL column count differs")
			}
			for _, field := range s.Fields {
				line, ok := fields[field.DBName]
				if !ok {
					t.Fatalf("missing field %s", field.DBName)
				}
				typ := strings.ToUpper(field.TagSettings["TYPE"])
				if !strings.HasPrefix(strings.TrimSpace(line), typ+" ") {
					t.Fatalf("type mismatch %s", field.DBName)
				}
				if (field.NotNull || field.PrimaryKey) != strings.Contains(line, "NOT NULL") {
					t.Fatalf("null mismatch %s", field.DBName)
				}
				if field.AutoIncrement != strings.Contains(line, "AUTO_INCREMENT") {
					t.Fatalf("auto increment mismatch %s", field.DBName)
				}
			}
			for _, index := range s.ParseIndexes() {
				items := []string{}
				for _, f := range index.Fields {
					items = append(items, "`"+f.Field.DBName+"`")
				}
				expected := "KEY `" + index.Name + "` (" + strings.Join(items, ", ") + ")"
				if index.Class == "UNIQUE" {
					expected = "UNIQUE " + expected
				}
				if !strings.Contains(body, expected) {
					t.Fatalf("index differs: %s", expected)
				}
			}
			if !strings.Contains(body, "PRIMARY KEY (`"+s.PrimaryFields[0].DBName+"`)") {
				t.Fatal("primary key mismatch")
			}
		})
	}
	if strings.Count(sql, "CREATE TABLE") != 4 || strings.Contains(sql, "ON DELETE CASCADE") {
		t.Fatal("migration scope/delete policy")
	}
	if !strings.Contains(sql, "REFERENCES `interview_record` (`id`)") || !strings.Contains(sql, "REFERENCES `interview_dialogues` (`id`)") {
		t.Fatal("legacy source associations missing")
	}
	down, err := os.ReadFile("../../../deploy/migrations/20261128_optimization01_state_v1.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	sequence := []string{"DROP TABLE `interview_state_events`", "DROP FOREIGN KEY `fk_publication_canonical`", "DROP TABLE `interview_assessment_runs`", "DROP TABLE `interview_question_publications`", "DROP TABLE `interview_state_sessions`"}
	pos := -1
	for _, s := range sequence {
		next := strings.Index(string(down), s)
		if next <= pos {
			t.Fatal("rollback FK order")
		}
		pos = next
	}
}
