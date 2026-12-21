package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func prepared(t *testing.T) p.Snapshot {
	t.Helper()
	a := fileValue(p.Scope{}, "a.go")
	b := fileValue(p.Scope{}, "b.go")
	s, e := p.SealSnapshot([]p.ProjectFile{b, a}, "zip-filter-v1:test")
	return ok(t, s, e)
}
func submit(t *testing.T, r *MySQL, req p.SubmitRequest, s p.Snapshot) p.SubmitResult {
	t.Helper()
	v, e := r.SubmitSnapshot(ctx, req, s)
	return ok(t, v, e)
}
func TestSubmissionIdempotencyAndFreeze(t *testing.T) {
	r, m := setup(t)
	s := prepared(t)
	key := "first"
	req := p.SubmitRequest{OwnerID: 7, Name: "project", RequestKey: &key}
	result := submit(t, r, req, s)
	if result.Reused || result.VersionNo != 1 || result.VersionStatus != p.Pending || result.JobStatus != p.JobPending || result.ManifestHash != s.ManifestHash {
		t.Fatal(result)
	}
	scope := p.Scope{OwnerID: 7, ProjectID: result.ProjectID, VersionID: result.VersionID}
	v, e := r.GetVersion(ctx, scope)
	v = ok(t, v, e)
	if v.ManifestHash == nil || *v.ManifestHash != s.ManifestHash || v.ExternalModelConsent || v.FilterProfile == nil {
		t.Fatal(v)
	}
	files, e := r.ListFiles(ctx, scope)
	files = ok(t, files, e)
	if len(files) != 2 || !reflect.DeepEqual(files[0].RawContent, s.Files[0].RawContent) {
		t.Fatal("raw readback")
	}
	if _, e = r.SaveFile(ctx, scope, fileValue(scope, "late.go")); !errors.Is(e, ErrImmutable) {
		t.Fatal("freeze", e)
	}
	_, e = r.GetReadyVersion(ctx, scope)
	if !errors.Is(e, ErrNotReady) {
		t.Fatal(e)
	}
	symbol := p.Symbol{VersionID: scope.VersionID, FileID: files[0].FileID, Kind: "function", ShortName: "A", QualifiedName: "p.A", ByteSpan: p.ByteSpan{StartByte: 3, EndByte: 9}}
	if _, e = r.SaveSymbol(ctx, scope, symbol); e != nil {
		t.Fatal("frozen derived write", e)
	}
	repeated := submit(t, r, req, s)
	if !repeated.Reused || repeated.ProjectID != result.ProjectID || repeated.VersionID != result.VersionID || len(m.tables["opt2_projects"]) != 1 || len(m.tables["opt2_project_versions"]) != 1 {
		t.Fatal("creation replay", repeated)
	}
	req.ExternalModelConsent = true
	if _, e = r.SubmitSnapshot(ctx, req, s); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	req.ExternalModelConsent = false
	req2 := p.SubmitRequest{OwnerID: 7, ProjectID: result.ProjectID}
	if _, e = r.SubmitSnapshot(ctx, req2, s); !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	other := req
	other.OwnerID = 8
	if v := submit(t, r, other, s); v.ProjectID == result.ProjectID {
		t.Fatal("owner scope")
	}
	wrong := req2
	wrong.OwnerID = 8
	if _, e = r.SubmitSnapshot(ctx, wrong, s); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	// State/tombstones are fixtures only; no Worker/publication API is introduced.
	m.tables["opt2_project_versions"][0]["status"] = "READY"
	m.tables["opt2_projects"][0]["active_version_id"] = result.VersionID
	nextKey := "version-2"
	req2.RequestKey = &nextKey
	req2.ExternalModelConsent = true
	next := submit(t, r, req2, s)
	if next.VersionNo != 2 || next.ProjectID != result.ProjectID {
		t.Fatal(next)
	}
	repeated = submit(t, r, req2, s)
	if !repeated.Reused || repeated.VersionID != next.VersionID {
		t.Fatal("pending replay must precede busy")
	}
	req2.ExternalModelConsent = false
	if _, e = r.SubmitSnapshot(ctx, req2, s); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	project, e := r.GetProject(ctx, 7, result.ProjectID)
	project = ok(t, project, e)
	if project.ActiveVersionID == nil || *project.ActiveVersionID != result.VersionID {
		t.Fatal("active changed")
	}
	now := time.Now()
	for _, row := range m.tables["opt2_project_versions"] {
		if normalized(row["version_id"]) == normalized(next.VersionID) {
			row["deleted_at"] = now
			row["status"] = "FAILED"
		}
	}
	if _, e = r.SubmitSnapshot(ctx, p.SubmitRequest{OwnerID: 7, ProjectID: result.ProjectID, RequestKey: &nextKey, ExternalModelConsent: true}, s); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted replay", e)
	}
	third := submit(t, r, p.SubmitRequest{OwnerID: 7, ProjectID: result.ProjectID}, s)
	if third.VersionNo != 3 {
		t.Fatal("number reused", third)
	}
	m.tables["opt2_projects"][0]["deleted_at"] = now
	if _, e = r.SubmitSnapshot(ctx, req, s); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted creation replay", e)
	}
	foundProjectLock, foundVersionLock := false, false
	for _, q := range m.queries {
		if strings.Contains(q, "FROM `opt2_projects`") && strings.Contains(q, "FOR UPDATE") {
			foundProjectLock = true
		}
		if strings.Contains(q, "FROM `opt2_project_versions`") && strings.Contains(q, "FOR UPDATE") {
			if !foundProjectLock {
				t.Fatal("lock order")
			}
			foundVersionLock = true
		}
	}
	if !foundProjectLock || !foundVersionLock {
		t.Fatal("missing locking reads")
	}
}
func TestSubmissionAtomicFailures(t *testing.T) {
	for _, target := range []string{"files", "manifest", "job"} {
		for _, existing := range []bool{false, true} {
			t.Run(target+map[bool]string{false: "_new", true: "_existing"}[existing], func(t *testing.T) {
				r, m := setup(t)
				s := prepared(t)
				req := p.SubmitRequest{OwnerID: 7, Name: "new"}
				if existing {
					old := submit(t, r, req, s)
					m.tables["opt2_project_versions"][0]["status"] = "READY"
					req.ProjectID = old.ProjectID
					req.Name = ""
				}
				before := cloneTables(m.tables)
				switch target {
				case "files":
					m.failSQL = "INSERT INTO `opt2_project_files`"
					m.failAfter = 1
				case "manifest":
					m.failSQL = "UPDATE `opt2_project_versions`"
				case "job":
					m.failSQL = "INSERT INTO `opt2_import_jobs`"
				}
				if _, e := r.SubmitSnapshot(ctx, req, s); e == nil {
					t.Fatal("injected failure swallowed")
				}
				if !reflect.DeepEqual(m.tables, before) {
					t.Fatal("partial submission", target)
				}
			})
		}
	}
}
func TestSubmissionDuplicateRecoveryAndUnknownCommit(t *testing.T) {
	r, m := setup(t)
	s := prepared(t)
	key := "request"
	req := p.SubmitRequest{OwnerID: 7, Name: "demo", RequestKey: &key}
	first := submit(t, r, req, s)
	// Simulate the absent precheck followed by another committed winner's unique
	// INSERT conflict. This is not a concurrent InnoDB execution test.
	m.hideCreationOnce = true
	replay := submit(t, r, req, s)
	if !replay.Reused || replay.ProjectID != first.ProjectID || len(m.tables["opt2_projects"]) != 1 {
		t.Fatal(replay)
	}
	req.ExternalModelConsent = true
	m.hideCreationOnce = true
	if _, e := r.SubmitSnapshot(ctx, req, s); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	req.ExternalModelConsent = false
	another := "unknown"
	req.RequestKey = &another
	m.loseCommit = true
	if v, e := r.SubmitSnapshot(ctx, req, s); e == nil || v.ProjectID != 0 {
		t.Fatal("unknown commit returned success", v, e)
	}
	replay = submit(t, r, req, s)
	if !replay.Reused {
		t.Fatal("cannot recover committed request")
	}
	req.RequestKey = nil
	a := submit(t, r, req, s)
	b := submit(t, r, req, s)
	if a.ProjectID == b.ProjectID || a.Reused || b.Reused {
		t.Fatal("no-key semantics")
	}
}
