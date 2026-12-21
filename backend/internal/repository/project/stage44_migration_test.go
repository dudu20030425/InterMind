package project

import (
	"os"
	"strings"
	"testing"
)

func TestStage44QuestionBasisMigrationContract(t *testing.T) {
	up, err := os.ReadFile("../../../deploy/migrations/optimization02_question_bases_v1.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile("../../../deploy/migrations/optimization02_question_bases_v1.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(up)
	for _, required := range []string{
		"CREATE TABLE opt2_question_bases",
		"UNIQUE KEY uq_question_basis_question (session_id, question_index)",
		"REFERENCES interview_state_sessions",
		"REFERENCES opt2_project_versions",
		"basis_json JSON NOT NULL",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("migration missing %q", required)
		}
	}
	if !strings.Contains(string(down), "DROP TABLE opt2_question_bases") {
		t.Fatal("down migration does not drop the Stage4.4 table")
	}
	if strings.Contains(text, "assessment_point") {
		t.Fatal("Stage4.4 must not add a separate assessment point table")
	}
}
