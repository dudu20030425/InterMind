package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"errors"
	mysqlerr "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm/schema"
	"math"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var ctx = context.Background()

func ok[T any](t *testing.T, v T, e error) T {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func project(t *testing.T, r *MySQL, owner uint64) p.Project {
	t.Helper()
	v, e := r.CreateProject(ctx, owner, "工程")
	return ok(t, v, e)
}
func version(t *testing.T, r *MySQL, owner, project, no uint64) p.Scope {
	t.Helper()
	v, e := r.CreateVersion(ctx, owner, project, no)
	v = ok(t, v, e)
	if v.Status != p.Pending || v.ManifestHash != nil || v.ReadyAt != nil || v.ParserProfile != nil {
		t.Fatal("initial version")
	}
	return p.Scope{OwnerID: owner, ProjectID: project, VersionID: v.VersionID}
}
func fileValue(s p.Scope, path string) p.ProjectFile {
	raw := []byte("\xef\xbb\xbf中文\r\nfunc A() {}\n")
	h := p.HashBytes(raw)
	return p.ProjectFile{VersionID: s.VersionID, Path: path, PathHash: p.HashBytes([]byte(path)), Language: "go", ByteSize: uint64(len(raw)), RawContent: raw, ContentHash: &h, Disposition: p.Included, ParseStatus: p.ParsePending}
}
func file(t *testing.T, r *MySQL, s p.Scope, path string) p.ProjectFile {
	t.Helper()
	v, e := r.SaveFile(ctx, s, fileValue(s, path))
	return ok(t, v, e)
}
func fixture(t *testing.T) (*MySQL, *memoryDB, p.Scope) {
	r, m := setup(t)
	pr := project(t, r, 7)
	return r, m, version(t, r, 7, pr.ProjectID, 1)
}
func missing(t *testing.T, e error) {
	t.Helper()
	if !errors.Is(e, ErrNotFound) {
		t.Fatalf("expected inaccessible, got %v", e)
	}
}
func TestOwnershipVersionsAndDeleted(t *testing.T) {
	r, m, s := fixture(t)
	a, e := r.GetProject(ctx, 7, s.ProjectID)
	a = ok(t, a, e)
	if a.OwnerID != 7 || a.ActiveVersionID != nil {
		t.Fatal(a)
	}
	_, e = r.GetProject(ctx, 8, s.ProjectID)
	missing(t, e)
	ls, e := r.ListProjects(ctx, 8)
	if e != nil || len(ls) != 0 {
		t.Fatal(ls, e)
	}
	ls, e = r.ListProjects(ctx, 7)
	if e != nil || len(ls) != 1 {
		t.Fatal(ls, e)
	}
	_, e = r.GetReadyVersion(ctx, s)
	if !errors.Is(e, ErrNotReady) {
		t.Fatal(e)
	}
	_, e = r.CreateVersion(ctx, 8, s.ProjectID, 2)
	missing(t, e)
	_, e = r.CreateVersion(ctx, 7, s.ProjectID, 1)
	if e == nil {
		t.Fatal("duplicate version number")
	}
	b := project(t, r, 7)
	wrong := s
	wrong.ProjectID = b.ProjectID
	_, e = r.GetVersion(ctx, wrong)
	missing(t, e)
	vs, e := r.ListVersions(ctx, 7, s.ProjectID)
	if e != nil || len(vs) != 1 {
		t.Fatal(vs, e)
	}
	now := time.Now()
	m.tables["opt2_projects"][0]["deleted_at"] = now
	_, e = r.GetProject(ctx, 7, s.ProjectID)
	missing(t, e)
	_, e = r.GetVersion(ctx, s)
	missing(t, e)
	ls, e = r.ListProjects(ctx, 7)
	if e != nil || len(ls) != 1 || ls[0].ProjectID != b.ProjectID {
		t.Fatal(ls, e)
	}
}
func TestRawSnapshotsAndIsolation(t *testing.T) {
	r, _, s := fixture(t)
	f := file(t, r, s, "中文/A.go")
	got, e := r.GetFile(ctx, s, f.FileID)
	got = ok(t, got, e)
	if !bytes.Equal(got.RawContent, f.RawContent) || got.Path != f.Path || got.ByteSize != uint64(len(f.RawContent)) || *got.ContentHash != *f.ContentHash {
		t.Fatal("roundtrip")
	}
	ls, e := r.ListFiles(ctx, s)
	if e != nil || len(ls) != 1 || !bytes.Equal(ls[0].RawContent, f.RawContent) || ls[0].FileID != f.FileID {
		t.Fatal(ls, e)
	}
	v2 := version(t, r, s.OwnerID, s.ProjectID, 2)
	_, e = r.GetFile(ctx, v2, f.FileID)
	missing(t, e)
	pr := project(t, r, 7)
	other := version(t, r, 7, pr.ProjectID, 1)
	_, e = r.GetFile(ctx, other, f.FileID)
	missing(t, e)
	wrong := s
	wrong.OwnerID = 8
	_, e = r.GetFile(ctx, wrong, f.FileID)
	missing(t, e)
	_, e = r.SaveFile(ctx, wrong, fileValue(wrong, "b.go"))
	missing(t, e)
	for _, mut := range []func(*p.ProjectFile){func(f *p.ProjectFile) { f.ByteSize++ }, func(f *p.ProjectFile) { h := p.HashBytes([]byte("bad")); f.ContentHash = &h }, func(f *p.ProjectFile) { f.PathHash = p.HashBytes([]byte("bad")) }, func(f *p.ProjectFile) { f.VersionID++ }} {
		bad := fileValue(s, "bad.go")
		mut(&bad)
		if _, e = r.SaveFile(ctx, s, bad); !errors.Is(e, ErrInvalid) {
			t.Fatal(e)
		}
	}
	duplicate := fileValue(s, f.Path)
	duplicate.RawContent = []byte("changed")
	duplicate.ByteSize = 7
	h := p.HashBytes(duplicate.RawContent)
	duplicate.ContentHash = &h
	if _, e = r.SaveFile(ctx, s, duplicate); e == nil {
		t.Fatal("duplicate path replaced snapshot")
	}
	got, e = r.GetFile(ctx, s, f.FileID)
	got = ok(t, got, e)
	if !bytes.Equal(got.RawContent, f.RawContent) {
		t.Fatal("overwritten")
	}
	file(t, r, s, "中文/a.go")
	file(t, r, s, "é.go")
	file(t, r, s, "e\u0301.go")
	empty := fileValue(s, "empty.go")
	empty.RawContent = []byte{}
	empty.ByteSize = 0
	h = p.HashBytes(empty.RawContent)
	empty.ContentHash = &h
	v, e := r.SaveFile(ctx, s, empty)
	v = ok(t, v, e)
	v, e = r.GetFile(ctx, s, v.FileID)
	v = ok(t, v, e)
	if v.RawContent == nil || len(v.RawContent) != 0 {
		t.Fatal("empty BLOB vs NULL")
	}
	reason := "sensitive filename"
	excluded := p.ProjectFile{VersionID: s.VersionID, Path: ".env", PathHash: p.HashBytes([]byte(".env")), Disposition: p.Excluded, ExclusionReason: &reason, ParseStatus: p.ParseSkipped}
	v, e = r.SaveFile(ctx, s, excluded)
	v = ok(t, v, e)
	v, e = r.GetFile(ctx, s, v.FileID)
	v = ok(t, v, e)
	if v.RawContent != nil || v.ContentHash != nil {
		t.Fatal("excluded body")
	}
}
func TestStructuredReferencesAndChunks(t *testing.T) {
	r, m, s := fixture(t)
	f := file(t, r, s, "a.go")
	s2 := version(t, r, 7, s.ProjectID, 2)
	f2 := file(t, r, s2, "a.go")
	sym := p.Symbol{VersionID: s.VersionID, FileID: f.FileID, Kind: "method", ShortName: "Run", QualifiedName: "pkg.(*A).Run", Receiver: "*A", ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 9}}
	a, e := r.SaveSymbol(ctx, s, sym)
	a = ok(t, a, e)
	b, e := r.GetSymbol(ctx, s, a.SymbolID)
	b = ok(t, b, e)
	if !reflect.DeepEqual(a, b) || b.ParentSymbolID != nil {
		t.Fatal(b)
	}
	foreign := sym
	foreign.VersionID = s2.VersionID
	foreign.FileID = f2.FileID
	c, e := r.SaveSymbol(ctx, s2, foreign)
	c = ok(t, c, e)
	sym.ParentSymbolID = &c.SymbolID
	sym.StartByte = 9
	if _, e = r.SaveSymbol(ctx, s, sym); e == nil {
		t.Fatal("cross-version parent")
	}
	sym.ParentSymbolID = nil
	sym.FileID = f2.FileID
	if _, e = r.SaveSymbol(ctx, s, sym); e == nil {
		t.Fatal("cross-version file")
	}
	sym.FileID = f.FileID
	sym.StartByte = 0
	sym.EndByte = uint64(len(f.RawContent) + 1)
	if _, e = r.SaveSymbol(ctx, s, sym); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	o := p.Occurrence{VersionID: s.VersionID, FileID: f.FileID, TargetText: "Run", Kind: "call", ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 9}, Resolution: p.Unresolved}
	saved, e := r.SaveOccurrence(ctx, s, o)
	saved = ok(t, saved, e)
	loaded, e := r.GetOccurrence(ctx, s, saved.OccurrenceID)
	loaded = ok(t, loaded, e)
	if loaded.SourceSymbolID != nil || loaded.TargetSymbolID != nil {
		t.Fatal(loaded)
	}
	o.Resolution = p.Candidate
	o.TargetSymbolID = &a.SymbolID
	o.SourceSymbolID = &a.SymbolID
	saved, e = r.SaveOccurrence(ctx, s, o)
	saved = ok(t, saved, e)
	if saved.Resolution != p.Candidate {
		t.Fatal(saved)
	}
	o.Resolution = p.Exact
	o.TargetSymbolID = &c.SymbolID
	if _, e = r.SaveOccurrence(ctx, s, o); e == nil {
		t.Fatal("cross-version target")
	}
	o.TargetSymbolID = nil
	if _, e = r.SaveOccurrence(ctx, s, o); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	ch := p.Chunk{ChunkID: string(p.HashBytes([]byte("fixture-version1-chunk"))), VersionID: s.VersionID, FileID: f.FileID, ParentSymbolID: &a.SymbolID, ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 9}, ContentHash: p.HashBytes(f.RawContent[3:9]), SplitterVersion: "fixture-v1", Indexable: true, IndexState: p.IndexPending}
	chunk, e := r.SaveChunk(ctx, s, ch)
	chunk = ok(t, chunk, e)
	read, e := r.GetChunk(ctx, s, ch.ChunkID)
	read = ok(t, read, e)
	if !reflect.DeepEqual(chunk, read) || read.EmbeddingInputHash != nil {
		t.Fatal(read)
	}
	_, e = r.GetChunk(ctx, s2, ch.ChunkID)
	missing(t, e)
	_, e = r.GetSymbol(ctx, s2, a.SymbolID)
	missing(t, e)
	_, e = r.GetOccurrence(ctx, s2, saved.OccurrenceID)
	missing(t, e)
	ch.ChunkID = string(p.HashBytes([]byte("second")))
	ch.Ordinal = 1
	ch.ParentSymbolID = &c.SymbolID
	if _, e = r.SaveChunk(ctx, s, ch); e == nil {
		t.Fatal("cross-version parent")
	}
	ch.ParentSymbolID = nil
	ch.ContentHash = p.HashBytes([]byte("wrong"))
	if _, e = r.SaveChunk(ctx, s, ch); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	// Internal fixture state only; there is no public READY mutation method.
	m.tables["opt2_project_versions"][0]["status"] = "READY"
	if _, e = r.GetReadyVersion(ctx, s); e != nil {
		t.Fatal(e)
	}
	if _, e = r.SaveFile(ctx, s, fileValue(s, "late.go")); !errors.Is(e, ErrImmutable) {
		t.Fatal(e)
	}
}
func TestInitialJobsIdempotencyScope(t *testing.T) {
	r, _, s := fixture(t)
	key := "request-1"
	finger := p.HashBytes([]byte("canonical request"))
	job, e := r.CreateJob(ctx, s, &key, finger)
	job = ok(t, job, e)
	if job.Status != p.JobPending || job.Phase != "PENDING" || job.Attempts != 0 || job.LeaseToken != nil || job.LeaseUntil != nil || job.NextRunAt != nil || job.LastError != nil || job.OwnerID != s.OwnerID || job.ProjectID != s.ProjectID {
		t.Fatal(job)
	}
	read, e := r.GetJob(ctx, s)
	read = ok(t, read, e)
	if !reflect.DeepEqual(read, job) {
		t.Fatal(read)
	}
	if _, e = r.CreateJob(ctx, s, nil, finger); e == nil {
		t.Fatal("one version one job")
	}
	s2 := version(t, r, 7, s.ProjectID, 2)
	if _, e = r.CreateJob(ctx, s2, &key, finger); e == nil {
		t.Fatal("same project key")
	}
	other := project(t, r, 7)
	s3 := version(t, r, 7, other.ProjectID, 1)
	if _, e = r.CreateJob(ctx, s3, &key, finger); e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateJob(ctx, s2, nil, finger); e != nil {
		t.Fatal(e)
	}
	s4 := version(t, r, 7, s.ProjectID, 3)
	if _, e = r.CreateJob(ctx, s4, nil, finger); e != nil {
		t.Fatal(e)
	}
	wrong := s
	wrong.OwnerID = 8
	_, e = r.GetJob(ctx, wrong)
	missing(t, e)
}
func TestTransactionsFailureContextAndUnsignedID(t *testing.T) {
	r, m, s := fixture(t)
	before := len(m.tables["opt2_projects"])
	boom := errors.New("callback failure")
	e := r.Transaction(ctx, func(tx *MySQL) error {
		if _, e := tx.CreateProject(ctx, 7, "rollback"); e != nil {
			return e
		}
		if _, e := tx.SaveFile(ctx, s, fileValue(s, "rollback.go")); e != nil {
			return e
		}
		return boom
	})
	if !errors.Is(e, boom) || len(m.tables["opt2_projects"]) != before || len(m.tables["opt2_project_files"]) != 0 || m.rollbacks == 0 {
		t.Fatal("rollback", e)
	}
	e = r.Transaction(ctx, func(tx *MySQL) error { _, e := tx.SaveFile(ctx, s, fileValue(s, "success.go")); return e })
	if e != nil || len(m.tables["opt2_project_files"]) != 1 {
		t.Fatal(e)
	}
	m.failSQL = "INSERT INTO `opt2_project_files`"
	if _, e = r.SaveFile(ctx, s, fileValue(s, "failure.go")); e == nil {
		t.Fatal("db failure swallowed")
	}
	m.loseCommit = true
	if _, e = r.SaveFile(ctx, s, fileValue(s, "unknown.go")); e == nil {
		t.Fatal("unknown commit success")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = r.GetFile(cancelCtx, s, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e = r.Transaction(cancelCtx, func(*MySQL) error { return nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	m.blockSQL = "SELECT"
	wait, c := context.WithTimeout(ctx, 10*time.Millisecond)
	defer c()
	if _, e = r.GetProject(wait, 7, s.ProjectID); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	m.blockSQL = ""
	high := uint64(math.MaxUint64)
	pr := project(t, r, high)
	read, e := r.GetProject(ctx, high, pr.ProjectID)
	read = ok(t, read, e)
	if read.OwnerID != high {
		t.Fatal("uint64 truncation")
	}
}
func TestMigrationAndGORMMapping(t *testing.T) {
	up, e := os.ReadFile("../../../deploy/migrations/optimization02_project_v1.up.sql")
	if e != nil {
		t.Fatal(e)
	}
	down, e := os.ReadFile("../../../deploy/migrations/optimization02_project_v1.down.sql")
	if e != nil {
		t.Fatal(e)
	}
	creates := regexp.MustCompile(`CREATE TABLE (opt2_\w+) \(`).FindAllStringSubmatch(string(up), -1)
	drops := regexp.MustCompile(`DROP TABLE (opt2_\w+);`).FindAllStringSubmatch(string(down), -1)
	models := []any{projectRow{}, projectVersionRow{}, projectFileRow{}, symbolRow{}, occurrenceRow{}, chunkRow{}, importJobRow{}}
	if len(creates) != 7 || len(drops) != 7 {
		t.Fatal("seven tables")
	}
	positions := map[string]int{}
	for i, v := range models {
		s, e := schema.Parse(v, &sync.Map{}, schema.NamingStrategy{})
		if e != nil {
			t.Fatal(e)
		}
		if s.Table != creates[i][1] || s.Table != drops[6-i][1] {
			t.Fatal("dependency order", s.Table)
		}
		positions[s.Table] = i
		start := strings.Index(string(up), "CREATE TABLE "+s.Table+" (")
		ddl := strings.SplitN(string(up)[start:], ";", 2)[0]
		for _, f := range s.Fields {
			if !strings.Contains(strings.ToLower(ddl), "\n  "+f.DBName+" "+f.TagSettings["TYPE"]) {
				t.Fatalf("mapping %s.%s", s.Table, f.DBName)
			}
		}
		if len(regexp.MustCompile(`(?m)^  [a-z_]+ (?:BIGINT|VARCHAR|VARBINARY|BINARY|DATETIME|JSON|TEXT|MEDIUMBLOB|CHAR|TINYINT|INT)`).FindAllString(ddl, -1)) != len(s.Fields) {
			t.Fatal("unmapped column", s.Table)
		}
		for _, ref := range regexp.MustCompile(`REFERENCES (opt2_\w+)`).FindAllStringSubmatch(ddl, -1) {
			if j, ok := positions[ref[1]]; !ok || j > i {
				t.Fatal("foreign key order")
			}
		}
	}
	for _, bad := range []string{"ALTER TABLE", "TRUNCATE", "CASCADE", "REFERENCES user"} {
		if strings.Contains(string(up), bad) {
			t.Fatal(bad)
		}
	}
	existing, e := os.ReadFile("../database.go")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(existing), "opt2_") {
		t.Fatal("default AutoMigrate")
	}
	if !strings.Contains(string(up), "UNIQUE KEY uq_job_request (owner_id, project_id, request_key)") || !strings.Contains(string(up), "UNIQUE KEY uq_file_path (version_id, path_hash)") {
		t.Fatal("unique scope")
	}
	for _, h := range []p.Hash{p.HashBytes([]byte("raw")), p.HashBytes([]byte{})} {
		if got := decodedHash(rawHash(h)); got != h || len(rawHash(h)) != 32 {
			t.Fatal("hash encoding")
		}
	}
	if hashPtr(nil) != nil || decodedPtr(nil) != nil {
		t.Fatal("NULL hashes")
	}
	v := encodeProjectVersion(p.ProjectVersion{Status: p.Pending})
	if v.ManifestHash != nil || v.Counts != nil || v.Diagnostics != nil {
		t.Fatal("missing metadata")
	}
}
func TestConnectionContract(t *testing.T) {
	if _, e := New(nil); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	r, _ := setup(t)
	d := r.db.Dialector.(*mysql.Dialector)
	d.DSNConfig = &mysqlerr.Config{ParseTime: true, Loc: time.FixedZone("local", 8*3600)}
	if _, e := New(r.db); !errors.Is(e, ErrInvalid) {
		t.Fatal("non-UTC connection accepted", e)
	}
	d.DSNConfig = &mysqlerr.Config{ParseTime: true, Loc: time.UTC}
	if _, e := New(r.db); e != nil {
		t.Fatal(e)
	}
}
