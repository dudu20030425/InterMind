package project_test

import (
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	service "ai-eino-interview-agent/internal/service/project"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestZIPServiceActualRepository(t *testing.T) {
	r := repo.NewOfflineRepositoryForTest(t)
	s, e := service.New(r, service.DefaultLimits())
	if e != nil {
		t.Fatal(e)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	raw := []byte("\xef\xbb\xbfpackage main\r\n// 中文\n")
	f, e := w.Create("src/main.go")
	if e != nil {
		t.Fatal(e)
	}
	f.Write(raw)
	f, e = w.Create(".env")
	if e != nil {
		t.Fatal(e)
	}
	f.Write([]byte("not to persist"))
	w.Close()
	key := "cross-layer"
	request := p.SubmitRequest{OwnerID: 7, Name: "demo", RequestKey: &key, ExternalModelConsent: true}
	result, e := s.SubmitZIP(context.Background(), request, bytes.NewReader(b.Bytes()), int64(b.Len()))
	if e != nil {
		t.Fatal(e)
	}
	scope := p.Scope{OwnerID: 7, ProjectID: result.ProjectID, VersionID: result.VersionID}
	files, e := r.ListFiles(context.Background(), scope)
	if e != nil {
		t.Fatal(e)
	}
	if len(files) != 2 || result.IncludedCount != 1 || result.ExcludedCount != 1 || result.Reused {
		t.Fatal(result)
	}
	for _, f := range files {
		if f.Disposition == p.Included && !bytes.Equal(raw, f.RawContent) {
			t.Fatal("end-to-end bytes")
		}
		if f.Disposition == p.Excluded && (f.RawContent != nil || f.ContentHash != nil) {
			t.Fatal("excluded body persisted")
		}
	}
	version, e := r.GetVersion(context.Background(), scope)
	if e != nil || !version.ExternalModelConsent || version.ManifestHash == nil {
		t.Fatal(version, e)
	}
	replay, e := s.SubmitZIP(context.Background(), request, bytes.NewReader(b.Bytes()), int64(b.Len()))
	if e != nil || !replay.Reused || replay.VersionID != result.VersionID {
		t.Fatal(replay, e)
	}
	_, e = s.SubmitZIP(context.Background(), request, bytes.NewReader(nil), 0)
	if !errors.Is(e, service.ErrZIP) {
		t.Fatal(e)
	}
	if projects, e := r.ListProjects(context.Background(), 7); e != nil || len(projects) != 1 {
		t.Fatal("invalid ZIP touched database", e)
	}
	t.Logf("actual Service + MySQL repository + offline SQL Driver: included=%d excluded=%d bytes=%d manifest=%s raw_roundtrip=true", result.IncludedCount, result.ExcludedCount, result.IncludedBytes, result.ManifestHash)
}
