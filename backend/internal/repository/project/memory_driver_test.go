package project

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
	loseCommit                 bool
	failAfter                  int
	hideCreationOnce           bool
	now                        time.Time
	advanceOnSQL               string
	advanceBy                  time.Duration
	observeCommit              func(memoryTables)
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
	if c.m.observeCommit != nil {
		c.m.observeCommit(c.data)
	}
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

func sameUint(value driver.Value, want uint64) bool {
	var got uint64
	fmt.Sscan(normalized(value), &got)
	return got == want
}

func selectAliases(q string) []string {
	head := q[len("SELECT "):strings.Index(q, " FROM ")]
	columns := []string{}
	for _, expression := range strings.Split(head, ",") {
		upper := strings.ToUpper(expression)
		if i := strings.LastIndex(upper, " AS "); i >= 0 {
			expression = expression[i+4:]
		}
		columns = append(columns, strings.Trim(strings.TrimSpace(expression), "`"))
	}
	return columns
}

// The management detail path intentionally uses one joined statement. This
// test driver composes that row from its three modeled tables; it still does
// not model MySQL isolation or locking.
func (c *memoryConn) versionJobQuery(q string, args []driver.Value) *memoryRows {
	if len(args) < 8 {
		return &memoryRows{columns: selectAliases(q)}
	}
	var owner, project, version, jobOwner, jobProject, jobVersion uint64
	fmt.Sscan(normalized(args[1]), &owner)
	fmt.Sscan(normalized(args[2]), &project)
	fmt.Sscan(normalized(args[3]), &project)
	fmt.Sscan(normalized(args[4]), &version)
	fmt.Sscan(normalized(args[5]), &jobOwner)
	fmt.Sscan(normalized(args[6]), &jobProject)
	fmt.Sscan(normalized(args[7]), &jobVersion)
	rows := c.rows()
	var projectRowValue, versionRowValue, jobRowValue memoryRow
	for _, row := range rows["opt2_projects"] {
		if sameUint(row["owner_id"], owner) && sameUint(row["project_id"], project) && row["deleted_at"] == nil {
			projectRowValue = row
			break
		}
	}
	if projectRowValue == nil {
		return &memoryRows{columns: selectAliases(q)}
	}
	for _, row := range rows["opt2_project_versions"] {
		if sameUint(row["project_id"], project) && sameUint(row["version_id"], version) && row["deleted_at"] == nil {
			versionRowValue = row
			break
		}
	}
	if versionRowValue == nil {
		return &memoryRows{columns: selectAliases(q)}
	}
	for _, row := range rows["opt2_import_jobs"] {
		if sameUint(row["owner_id"], jobOwner) && sameUint(row["project_id"], jobProject) && sameUint(row["version_id"], jobVersion) {
			jobRowValue = row
			break
		}
	}
	if jobRowValue == nil {
		return &memoryRows{columns: selectAliases(q)}
	}
	joined := memoryRow{}
	for key, value := range versionRowValue {
		joined["v_"+key] = value
	}
	for key, value := range jobRowValue {
		joined["j_"+key] = value
	}
	columns := selectAliases(q)
	values := []driver.Value{}
	for _, column := range columns {
		values = append(values, joined[column])
	}
	return &memoryRows{columns: columns, values: [][]driver.Value{values}}
}
func where(q string, args []driver.Value) func(memoryRow) bool {
	i := strings.Index(q, " WHERE ")
	if i < 0 {
		return func(memoryRow) bool { return true }
	}
	part := q[i+7:]
	clauses := equalRE.FindAllStringSubmatch(part, -1)
	return func(r memoryRow) bool {
		if strings.Contains(part, "manifest_hash IS NULL") && r["manifest_hash"] != nil {
			return false
		}
		if strings.Contains(part, "deleted_at IS NULL") && r["deleted_at"] != nil {
			return false
		}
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
	if c.m.advanceOnSQL != "" && strings.Contains(q, c.m.advanceOnSQL) {
		c.m.now = c.m.now.Add(c.m.advanceBy)
		c.m.advanceOnSQL = ""
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.m.blockSQL != "" && strings.Contains(q, c.m.blockSQL) {
		<-ctx.Done()
		return ctx.Err()
	}
	if c.m.failSQL != "" && strings.Contains(q, c.m.failSQL) {
		if c.m.failAfter > 0 {
			c.m.failAfter--
			return nil
		}
		c.m.failSQL = ""
		return errors.New("injected database failure")
	}
	return nil
}

type memoryResult struct{ id, count int64 }

func (r memoryResult) LastInsertId() (int64, error) { return r.id, nil }
func (r memoryResult) RowsAffected() (int64, error) { return r.count, nil }

// These constraints are simulated, not proof that MySQL enforces the DDL.
func uniqueKey(table string) [][]string {
	switch table {
	case "opt2_projects":
		return [][]string{{"owner_id", "creation_request_key"}}
	case "opt2_project_versions":
		return [][]string{{"project_id", "version_no"}}
	case "opt2_project_files":
		return [][]string{{"version_id", "path_hash"}}
	case "opt2_symbols":
		return [][]string{{"version_id", "file_id", "start_byte", "end_byte", "kind"}}
	case "opt2_chunks":
		return [][]string{{"chunk_id"}, {"version_id", "file_id", "ordinal"}}
	case "opt2_import_jobs":
		return [][]string{{"version_id"}, {"owner_id", "project_id", "request_key"}}
	case "opt2_project_topics":
		return [][]string{{"project_id", "version_id", "topic_profile", "topic_id"}}
	case "opt2_interview_plans":
		return [][]string{{"user_id", "session_id", "report_id"}, {"report_id"}}
	case "opt2_question_bases":
		return [][]string{{"session_id", "question_index"}}
	case "interview_question_publications":
		return [][]string{{"session_id", "question_index"}}
	}
	return nil
}
func primary(table string) string {
	return map[string]string{
		"opt2_projects": "project_id", "opt2_project_versions": "version_id",
		"opt2_project_files": "file_id", "opt2_symbols": "symbol_id",
		"opt2_occurrences": "occurrence_id", "opt2_import_jobs": "job_id",
		"opt2_chunks": "chunk_id", "opt2_project_topics": "topic_id",
		"opt2_interview_plans": "plan_id", "opt2_question_bases": "basis_id",
		"interview_question_publications": "id", "interview_state_sessions": "id",
		"interview_assessment_runs": "id", "interview_state_events": "id",
		"interview_verification_details": "id", "interview_dialogues": "id",
		"interview_record": "id",
	}[table]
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
		if table != "opt2_chunks" {
			if v, exists := r[primary(table)]; !exists || normalized(v) == "0" {
				c.m.next[table]++
				id = c.m.next[table]
				r[primary(table)] = id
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
		start := strings.Index(q, " SET ") + 5
		end := strings.Index(q, " WHERE ")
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
	if strings.HasPrefix(q, "DELETE FROM ") {
		predicate := where(q, args)
		kept := []memoryRow{}
		var count int64
		for _, row := range c.rows()[table] {
			if predicate(row) {
				count++
			} else {
				kept = append(kept, row)
			}
		}
		c.rows()[table] = kept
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
	if c.m.hideCreationOnce && strings.Contains(q, "creation_request_key = ?") {
		c.m.hideCreationOnce = false
		return &memoryRows{columns: []string{"project_id"}}, nil
	}
	if strings.Contains(q, "UTC_TIMESTAMP(3)") && !strings.Contains(q, " FROM ") {
		now := c.m.now
		if now.IsZero() {
			now = time.Now().UTC().Truncate(time.Millisecond)
		}
		return &memoryRows{columns: []string{"now"}, values: [][]driver.Value{{now}}}, nil
	}
	if strings.Contains(q, "FROM `opt2_projects` AS p") && strings.Contains(q, "JOIN `opt2_import_jobs` AS j") {
		return c.versionJobQuery(q, namedValues(values)), nil
	}
	table := tableOf(q)
	args := namedValues(values)
	predicate := where(q, args)
	if strings.Contains(q, "phase IN ('PENDING','PARSE','CHUNK')") || strings.Contains(q, "phase = 'INDEX'") {
		predicate = func(row memoryRow) bool {
			var cursor, id uint64
			if len(args) > 0 {
				fmt.Sscan(normalized(args[0]), &cursor)
			}
			fmt.Sscan(normalized(row["job_id"]), &id)
			if id <= cursor {
				return false
			}
			phase := normalized(row["phase"])
			if strings.Contains(q, "phase = 'INDEX'") && phase != "INDEX" || !strings.Contains(q, "phase = 'INDEX'") && phase != "PENDING" && phase != "PARSE" && phase != "CHUNK" {
				return false
			}
			now := c.m.now
			if now.IsZero() {
				now = time.Now().UTC()
			}
			if normalized(row["status"]) == "PENDING" {
				if row["next_run_at"] == nil {
					return true
				}
				v, ok := row["next_run_at"].(time.Time)
				return ok && !v.After(now)
			}
			if normalized(row["status"]) == "RUNNING" {
				if row["lease_until"] == nil {
					return true
				}
				v, ok := row["lease_until"].(time.Time)
				return ok && !v.After(now)
			}
			return false
		}
	}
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
	if strings.Contains(q, " LIMIT ") && len(args) > 0 {
		var limit int
		fmt.Sscan(normalized(args[len(args)-1]), &limit)
		if limit > 0 && len(selected) > limit {
			selected = selected[:limit]
		}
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
func setup(t *testing.T) (*MySQL, *memoryDB) {
	t.Helper()
	m := &memoryDB{tables: memoryTables{}, next: map[string]int64{}}
	db := sql.OpenDB(memoryConnector{m})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	g, e := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if e != nil {
		t.Fatal(e)
	}
	r, e := New(g)
	if e != nil {
		t.Fatal(e)
	}
	stage55RegisterMemory(r, m)
	return r, m
}
