package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	upload "ai-eino-interview-agent/internal/service/project"
	parsing "ai-eino-interview-agent/internal/service/project/parsing"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func zipUpload(t *testing.T, r *repo.MySQL, files map[string][]byte) (p.Scope, p.SubmitRequest, []byte) {
	t.Helper()
	var buffer bytes.Buffer
	w := zip.NewWriter(&buffer)
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return names[i] < names[j] })
	for _, name := range names {
		entry, e := w.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = entry.Write(files[name]); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	key := "parse-upload"
	request := p.SubmitRequest{OwnerID: 7, Name: "parse-demo", RequestKey: &key}
	service, e := upload.New(r, upload.DefaultLimits())
	if e != nil {
		t.Fatal(e)
	}
	result, e := service.SubmitZIP(context.Background(), request, bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if e != nil {
		t.Fatal(e)
	}
	return p.Scope{OwnerID: 7, ProjectID: result.ProjectID, VersionID: result.VersionID}, request, buffer.Bytes()
}
func TestZIPToFrozenParseAndSymbolReadback(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	files := map[string][]byte{"src/a.go": []byte("\xef\xbb\xbfpackage demo\r\n// 中文😀\r\n//line fake.go:500\r\nfunc A(){B()}"), "src/b.go": []byte("package demo\ntype Runner interface{Run()}\nfunc B(){}"), "other.py": []byte("def f(): pass"), "broken.go": []byte("package demo\nfunc Bad( {"), ".env": []byte("never persist")}
	scope, request, archive := zipUpload(t, r, files)
	service, e := parsing.New(r)
	if e != nil {
		t.Fatal(e)
	}
	out, e := service.ParseVersion(context.Background(), scope)
	if e != nil {
		t.Fatal(e)
	}
	if out.Result.Stats.SyntaxFallback != 1 || out.Result.Stats.TextFallback != 1 || out.Result.Stats.ExcludedFiles != 1 {
		t.Fatal(out.Result.Stats)
	}
	byKey := map[string]p.ParsedSymbol{}
	for _, s := range out.Result.Symbols {
		byKey[s.Key] = s
		id := out.Receipt.SymbolIDs[s.Key]
		stored, e := r.GetSymbol(context.Background(), scope, id)
		if e != nil {
			t.Fatal(e)
		}
		file, e := r.GetFile(context.Background(), scope, stored.FileID)
		if e != nil {
			t.Fatal(e)
		}
		raw := file.RawContent[stored.StartByte:stored.EndByte]
		if !bytes.Contains(raw, []byte(stored.ShortName)) {
			t.Fatal("bad persisted location")
		}
		if stored.Kind == "function" && stored.ShortName == "A" {
			expected := bytes.Index(files[file.Path], []byte("func A"))
			if stored.StartByte != uint64(expected) || string(raw) != "func A(){B()}" {
				t.Fatal("byte offset")
			}
		}
	}
	found := false
	for _, ref := range out.Result.References {
		if ref.Kind == "call" && ref.TargetText == "B" {
			target := byKey[ref.TargetKey]
			if ref.Resolution != p.Exact || target.Symbol.ShortName != "B" || !strings.Contains(target.Symbol.QualifiedName, "src") {
				t.Fatal("wrong cross-file binding", ref)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("no B call")
	}
	again, e := service.ParseVersion(context.Background(), scope)
	if e != nil || !again.Receipt.Reused || !reflect.DeepEqual(out.Result, again.Result) {
		t.Fatal("parse replay", e)
	}
	uploader, _ := upload.New(r, upload.DefaultLimits())
	replay, e := uploader.SubmitZIP(context.Background(), request, bytes.NewReader(archive), int64(len(archive)))
	if e != nil || !replay.Reused || replay.IncludedCount != 4 || replay.ExcludedCount != 1 {
		t.Fatal("upload replay changed", replay, e)
	}
	version, e := r.GetVersion(context.Background(), scope)
	if e != nil || version.Status != p.Pending || version.ExternalModelConsent {
		t.Fatal(version, e)
	}
	job, e := r.GetJob(context.Background(), scope)
	if e != nil || job.Status != p.JobPending {
		t.Fatal(job, e)
	}
	t.Logf("ZIP-to-parse files=5 stats=%+v read=%v ast=%v symbols=%v types=%v persist=%v symbols_readback=%d", out.Result.Stats, out.Timings.Read, out.Timings.AST, out.Timings.Symbols, out.Timings.Types, out.Timings.Persist, len(out.Result.Symbols))
}
func TestRealFiveFileParsePersistence(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	names := []string{"api/handler/interview/mianshi/engine.go", "api/handler/interview/mianshi/types.go", "chatApp/agent_service/fact/verification_route.go", "internal/service/interviewpersistence/service.go", "internal/service/knowledge/indexing/retrieval_sdk.go"}
	files := map[string][]byte{}
	for _, name := range names {
		b, e := os.ReadFile(filepath.Join("../../..", name))
		if e != nil {
			t.Fatal(e)
		}
		files[name] = b
	}
	scope, _, _ := zipUpload(t, r, files)
	service, _ := parsing.New(r)
	out, e := service.ParseVersion(context.Background(), scope)
	if e != nil {
		t.Fatal(e)
	}
	started := time.Now()
	for _, ps := range out.Result.Symbols {
		stored, e := r.GetSymbol(context.Background(), scope, out.Receipt.SymbolIDs[ps.Key])
		if e != nil {
			t.Fatal(e)
		}
		f, e := r.GetFile(context.Background(), scope, stored.FileID)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Contains(files[f.Path][stored.StartByte:stored.EndByte], []byte(stored.ShortName)) && stored.Kind != "import" {
			t.Fatal("real raw mismatch")
		}
	}
	readback := time.Since(started)
	if len(out.Result.Symbols) != 95 {
		t.Fatal("unexpected classification", out.Result.Stats)
	}
	t.Logf("real persisted stats=%+v read=%v ast=%v symbols=%v types=%v persist=%v readback=%v verified_symbols=%d", out.Result.Stats, out.Timings.Read, out.Timings.AST, out.Timings.Symbols, out.Timings.Types, out.Timings.Persist, readback, len(out.Result.Symbols))
	data, e := json.MarshalIndent(out.Result, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(evidenceOutputDir(t, "STAGE23_EVIDENCE_DIR"), "real-analysis.json"), data, 0600); e != nil {
		t.Fatal(e)
	}
}
