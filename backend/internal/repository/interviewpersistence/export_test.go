package interviewpersistence

// Test-only bridge for external Service + real Repository composition tests.
// It reuses the existing database/sql test driver; no production API is added.
import (
	"database/sql/driver"
	"testing"
)

type OfflineStore struct{ memory *memoryDB }

func NewOfflineRepository(t *testing.T) (*MySQL, *OfflineStore, OwnerKey) {
	r, m, k := setup(t)
	return r, &OfflineStore{memory: m}, k
}
func ReopenOfflineRepository(t *testing.T, previous *MySQL) *MySQL {
	t.Helper()
	r, err := New(previous.db, previous.timeout)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func (s *OfflineStore) SaveAnswer(k OwnerKey, index int32, question, text string) {
	answer(s.memory, k, index, question, text)
}
func (s *OfflineStore) FailNextSQL(fragment string) { s.memory.failSQL = fragment }
func (s *OfflineStore) LoseNextCommit()             { s.memory.loseCommit = true }
func (s *OfflineStore) Rows(table string) []map[string]driver.Value {
	copy := cloneTables(s.memory.tables)
	out := []map[string]driver.Value{}
	for _, row := range copy[table] {
		out = append(out, map[string]driver.Value(row))
	}
	return out
}
func (s *OfflineStore) SetValue(table string, row int, column string, value driver.Value) {
	s.memory.tables[table][row][column] = value
}
