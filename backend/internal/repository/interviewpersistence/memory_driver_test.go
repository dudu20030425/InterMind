package interviewpersistence

// This deliberately small database/sql driver is a TEST DOUBLE, not MySQL.
// It records real GORM SQL and models transaction boundaries/rollback for the
// repository tests. It does not implement InnoDB locks, DDL, FK or isolation.
import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	mysqlerr "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type memoryRow map[string]driver.Value
type memoryTables map[string][]memoryRow
type memoryDB struct {
	tables                     memoryTables
	next                       map[string]int64
	queries                    []string
	begins, commits, rollbacks int
	options                    []driver.TxOptions
	failSQL, blockSQL          string
	casZero, loseCommit        bool
}
type memoryConnector struct{ m *memoryDB }

func (c memoryConnector) Connect(context.Context) (driver.Conn, error) {
	return &memoryConn{m: c.m}, nil
}
func (c memoryConnector) Driver() driver.Driver { return memoryDriver{} }

type memoryDriver struct{}

func (memoryDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("test connector required")
}

type memoryConn struct {
	m      *memoryDB
	data   memoryTables
	active bool
}

func (c *memoryConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepared statements not supported by test double")
}
func (c *memoryConn) Close() error { return nil }
func (c *memoryConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *memoryConn) CheckNamedValue(v *driver.NamedValue) error {
	if n, ok := v.Value.(uint64); ok {
		v.Value = fmt.Sprint(n)
		return nil
	}
	return driver.ErrSkip
}
func cloneTables(in memoryTables) memoryTables {
	out := memoryTables{}
	for table, rows := range in {
		for _, r := range rows {
			copy := memoryRow{}
			for k, v := range r {
				if b, ok := v.([]byte); ok && b != nil {
					v = append([]byte{}, b...)
				}
				copy[k] = v
			}
			out[table] = append(out[table], copy)
		}
	}
	return out
}
func (c *memoryConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.active {
		return nil, errors.New("nested test transaction")
	}
	c.data = cloneTables(c.m.tables)
	c.active = true
	c.m.begins++
	c.m.options = append(c.m.options, o)
	return c, nil
}
func (c *memoryConn) Commit() error {
	c.m.commits++
	c.m.tables = c.data
	c.active = false
	if c.m.loseCommit {
		c.m.loseCommit = false
		return errors.New("simulated lost commit response")
	}
	return nil
}
func (c *memoryConn) Rollback() error { c.m.rollbacks++; c.active = false; c.data = nil; return nil }
func (c *memoryConn) rows() memoryTables {
	if c.active {
		return c.data
	}
	return c.m.tables
}

var tableRE = regexp.MustCompile("(?i)(?:FROM|INTO|UPDATE) `([^`]+)`")
var quotedRE = regexp.MustCompile("`([^`]+)`")
var equalRE = regexp.MustCompile("(?:`[a-z_]+`\\.)?`?([a-z_]+)`? = \\?")

func tableOf(q string) string {
	m := tableRE.FindStringSubmatch(q)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}
func namedValues(v []driver.NamedValue) []driver.Value {
	out := []driver.Value{}
	for _, x := range v {
		value := x.Value
		if b, ok := value.([]byte); ok && b == nil {
			value = nil
		}
		out = append(out, value)
	}
	return out
}
func normalized(v driver.Value) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "1"
		}
		return "0"
	}
	return fmt.Sprint(v)
}
func where(q string, args []driver.Value) func(memoryRow) bool {
	i := strings.Index(q, " WHERE ")
	if i < 0 {
		return func(memoryRow) bool { return true }
	}
	part := q[i+7:]
	clauses := equalRE.FindAllStringSubmatch(part, -1)
	return func(r memoryRow) bool {
		for j, match := range clauses {
			if j >= len(args) || normalized(r[match[1]]) != normalized(args[j]) {
				return false
			}
		}
		return true
	}
}
func (c *memoryConn) check(ctx context.Context, q string) error {
	c.m.queries = append(c.m.queries, q)
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.m.blockSQL != "" && strings.Contains(q, c.m.blockSQL) {
		<-ctx.Done()
		return ctx.Err()
	}
	if c.m.failSQL != "" && strings.Contains(q, c.m.failSQL) {
		c.m.failSQL = ""
		return errors.New("injected database failure")
	}
	return nil
}

type memoryResult struct{ id, count int64 }

func (r memoryResult) LastInsertId() (int64, error) { return r.id, nil }
func (r memoryResult) RowsAffected() (int64, error) { return r.count, nil }
func uniqueKey(table string) [][]string {
	switch table {
	case "interview_state_sessions":
		return [][]string{{"session_id"}, {"report_id"}}
	case "interview_verification_details":
		return [][]string{{"run_id"}}
	case "interview_assessment_runs":
		return [][]string{{"session_id", "question_index", "attempt_id"}}
	case "interview_state_events":
		return [][]string{{"session_id", "event_id"}, {"session_id", "event_seq"}}
	case "interview_question_publications":
		return [][]string{{"session_id", "question_index"}, {"dialogue_id"}, {"session_id", "published_event_id"}}
	}
	return nil
}
func (c *memoryConn) ExecContext(ctx context.Context, q string, values []driver.NamedValue) (driver.Result, error) {
	if err := c.check(ctx, q); err != nil {
		return nil, err
	}
	args := namedValues(values)
	table := tableOf(q)
	if table == "" {
		return nil, fmt.Errorf("unsupported test SQL")
	}
	if strings.HasPrefix(q, "INSERT INTO ") {
		start := strings.Index(q, "(")
		end := strings.Index(q, ")")
		columns := quotedRE.FindAllStringSubmatch(q[start:end], -1)
		r := memoryRow{}
		for i, col := range columns {
			r[col[1]] = args[i]
		}
		var id int64
		if table != "interview_state_sessions" {
			if v, exists := r["id"]; !exists || normalized(v) == "0" {
				c.m.next[table]++
				id = c.m.next[table]
				r["id"] = id
			}
		}
		for _, key := range uniqueKey(table) {
			for _, old := range c.rows()[table] {
				same := true
				for _, col := range key {
					if r[col] == nil || old[col] == nil || normalized(r[col]) != normalized(old[col]) {
						same = false
					}
				}
				if same {
					return nil, &mysqlerr.MySQLError{Number: 1062, Message: "offline duplicate"}
				}
			}
		}
		c.rows()[table] = append(c.rows()[table], r)
		return memoryResult{id: id, count: 1}, nil
	}
	if strings.HasPrefix(q, "UPDATE ") {
		if c.m.casZero && table == "interview_state_sessions" {
			c.m.casZero = false
			return memoryResult{}, nil
		}
		start := strings.Index(q, " SET ") + 5
		end := strings.Index(q, " WHERE ")
		if end < 0 {
			end = len(q)
		}
		columns := quotedRE.FindAllStringSubmatch(q[start:end], -1)
		predicate := where(q, args[len(columns):])
		var count int64
		for _, r := range c.rows()[table] {
			if predicate(r) {
				for i, col := range columns {
					r[col[1]] = args[i]
				}
				count++
			}
		}
		return memoryResult{count: count}, nil
	}
	return nil, fmt.Errorf("unsupported test mutation")
}

type memoryRows struct {
	columns []string
	values  [][]driver.Value
	index   int
}

func (r *memoryRows) Columns() []string { return r.columns }
func (r *memoryRows) Close() error      { return nil }
func (r *memoryRows) Next(dest []driver.Value) error {
	if r.index == len(r.values) {
		return io.EOF
	}
	copy(dest, r.values[r.index])
	r.index++
	return nil
}
func (c *memoryConn) QueryContext(ctx context.Context, q string, values []driver.NamedValue) (driver.Rows, error) {
	if err := c.check(ctx, q); err != nil {
		return nil, err
	}
	// The implicit fixture schema models the completed checked-in migration.
	// No claim about actual MySQL metadata follows from this offline branch.
	if strings.Contains(q, "information_schema.referential_constraints") && strings.Contains(q, "fk_publication_source") {
		return &memoryRows{columns: []string{"count(*)"}, values: [][]driver.Value{{int64(3)}}}, nil
	}
	table := tableOf(q)
	args := namedValues(values)
	predicate := where(q, args)
	selected := []memoryRow{}
	for _, r := range c.rows()[table] {
		if predicate(r) {
			selected = append(selected, r)
		}
	}
	if strings.Contains(strings.ToLower(q), "count(*)") {
		return &memoryRows{columns: []string{"count(*)"}, values: [][]driver.Value{{int64(len(selected))}}}, nil
	}
	if i := strings.Index(q, " ORDER BY "); i >= 0 {
		field := strings.Fields(q[i+10:])[0]
		field = strings.Trim(field, "`")
		sort.SliceStable(selected, func(i, j int) bool {
			var a, b uint64
			fmt.Sscan(normalized(selected[i][field]), &a)
			fmt.Sscan(normalized(selected[j][field]), &b)
			return a < b
		})
	}
	if strings.Contains(q, " LIMIT ") && len(selected) > 1 {
		selected = selected[:1]
	}
	columns := []string{}
	head := q[len("SELECT "):strings.Index(q, " FROM ")]
	if head == "*" {
		if len(selected) > 0 {
			for col := range selected[0] {
				columns = append(columns, col)
			}
			sort.Strings(columns)
		}
	} else {
		for _, col := range strings.Split(head, ",") {
			columns = append(columns, strings.Trim(strings.TrimSpace(col), "`"))
		}
	}
	rows := &memoryRows{columns: columns}
	for _, r := range selected {
		v := []driver.Value{}
		for _, col := range columns {
			v = append(v, r[col])
		}
		rows.values = append(rows.values, v)
	}
	return rows, nil
}
func setup(t *testing.T) (*MySQL, *memoryDB, OwnerKey) {
	t.Helper()
	m := &memoryDB{tables: memoryTables{}, next: map[string]int64{}}
	k := OwnerKey{UserID: 7, ReportID: 11, SessionID: "Session-A"}
	m.tables["interview_record"] = []memoryRow{{"id": int64(k.ReportID), "user_id": int64(k.UserID)}}
	db := sql.OpenDB(memoryConnector{m})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	g, err := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(g, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return r, m, k
}
func mustEqual(t *testing.T, a, b any) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("values differ: %#v / %#v", a, b)
	}
}
