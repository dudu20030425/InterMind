package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"
)

type zipEntry struct {
	name, body string
	mode       fs.FileMode
}

func zipFixture(t *testing.T, entries []zipEntry, method uint16) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: method}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func read(t *testing.T, b []byte, l Limits) p.Snapshot {
	t.Helper()
	s, e := ReadZIP(context.Background(), bytes.NewReader(b), int64(len(b)), l)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestFilteringRawAndManifest(t *testing.T) {
	raw := "\xef\xbb\xbfpackage 项目\r\n// password token secret\n"
	entries := []zipEntry{{"backend/main.go", raw, 0}, {"backend/main_test.go", "package main", 0}, {"README.md", "# project", 0}, {"go.mod", "module test", 0}, {"deploy/init.sql", "SELECT 1;", 0}, {"config.yaml", "port: 8080", 0}, {".git/config", "unread", 0}, {"node_modules/example.js", "unread", 0}, {".env", "unread", 0}, {"private.pem", "unread", 0}, {"image.png", "unread", 0}, {"bad.py", string([]byte{0xff, 0xfe}), 0}, {"空.go", "", 0}, {"é.go", "var A = 1", 0}, {"e\u0301.go", "var B = 2", 0}, {"Code/A.go", "x", 0}, {"Code/a.go", "y", 0}, {"bundle.zip", "unread", 0}, {"config.json", "{\"key\":\"AKIA1234567890123456\"}", 0}, {"binary.go", "x\x00y", 0}, {"private.txt", "-----BEGIN PRIVATE KEY-----", 0}}
	b := zipFixture(t, entries, zip.Deflate)
	s := read(t, b, DefaultLimits())
	if s.IncludedCount != 11 || s.ExcludedCount != 10 {
		t.Fatal(s.SnapshotStats)
	}
	var saved p.ProjectFile
	for _, f := range s.Files {
		if f.Path == "backend/main.go" {
			saved = f
		}
		if f.Disposition == p.Excluded && (f.RawContent != nil || f.ContentHash != nil || f.ParseStatus != p.ParseSkipped) {
			t.Fatal("excluded data retained")
		}
		if f.Path == "空.go" && f.RawContent == nil {
			t.Fatal("empty bytes")
		}
	}
	if !bytes.Equal(saved.RawContent, []byte(raw)) || saved.ByteSize != uint64(len(raw)) || *saved.ContentHash != p.HashBytes([]byte(raw)) {
		t.Fatal("raw changed")
	}
	reverse := append([]zipEntry(nil), entries...)
	for i, j := 0, len(reverse)-1; i < j; i, j = i+1, j-1 {
		reverse[i], reverse[j] = reverse[j], reverse[i]
	}
	other := read(t, zipFixture(t, reverse, zip.Store), DefaultLimits())
	if s.ManifestHash != other.ManifestHash {
		t.Fatal("ZIP packaging identity")
	}
	reverse[0].body = "public text"
	changed := read(t, zipFixture(t, reverse, zip.Store), DefaultLimits())
	if s.ManifestHash == changed.ManifestHash {
		t.Fatal("exclusion changed")
	}
	entries[0].body += " "
	changed = read(t, zipFixture(t, entries, zip.Store), DefaultLimits())
	if s.ManifestHash == changed.ManifestHash {
		t.Fatal("byte change")
	}
	req := p.SubmitRequest{OwnerID: 7, Name: "demo"}
	if req.Fingerprint(s) != req.Fingerprint(other) {
		t.Fatal("fingerprint packaging")
	}
	fp := req.Fingerprint(s)
	req.ExternalModelConsent = true
	if req.Fingerprint(s) == fp {
		t.Fatal("consent not bound")
	}
	req.ExternalModelConsent = false
	req.OwnerID = 8
	if req.Fingerprint(s) == fp {
		t.Fatal("owner not bound")
	}
	t.Logf("fixture entries=%d included=%d excluded=%d bytes=%d reasons=%v manifest=%s raw_roundtrip=true", len(entries), s.IncludedCount, s.ExcludedCount, s.IncludedBytes, s.ExclusionSummary, s.ManifestHash)
}
func TestPathsAndModes(t *testing.T) {
	cases := [][]zipEntry{
		{{"../a.go", "x", 0}}, {{"a/../b.go", "x", 0}}, {{"/a.go", "x", 0}}, {{"C:\\a.go", "x", 0}}, {{"\\\\server\\a.go", "x", 0}}, {{"a\x00.go", "x", 0}}, {{"\xff.go", "x", 0}},
		{{"a/./b.go", "x", 0}, {"a\\b.go", "y", 0}}, {{"a", "x", 0}, {"a/b.go", "y", 0}}, {{"a/", "", fs.ModeDir | 0755}, {"a", "x", 0}}, {{"link.go", "host file", fs.ModeSymlink | 0777}}, {{"pipe.go", "", fs.ModeNamedPipe | 0600}},
	}
	for i, entries := range cases {
		b := zipFixture(t, entries, zip.Store)
		if _, e := ReadZIP(context.Background(), bytes.NewReader(b), int64(len(b)), DefaultLimits()); !errors.Is(e, ErrPath) {
			t.Fatalf("case %d: %v", i, e)
		}
	}
	b := zipFixture(t, []zipEntry{{"root/", "", fs.ModeDir | 0755}, {"root\\src\\a.go", "source", 0}, {"business/node_modules_notes/a.go", "source", 0}}, zip.Store)
	s := read(t, b, DefaultLimits())
	if s.IncludedCount != 2 || s.Files[0].Path != "business/node_modules_notes/a.go" || s.Files[1].Path != "root/src/a.go" {
		t.Fatal(s)
	}
	for _, limits := range []Limits{func() Limits { l := DefaultLimits(); l.MaxPathDepth = 1; return l }(), func() Limits { l := DefaultLimits(); l.MaxPathBytes = 4; return l }()} {
		if _, e := ReadZIP(context.Background(), bytes.NewReader(b), int64(len(b)), limits); !errors.Is(e, ErrPath) {
			t.Fatal(e)
		}
	}
}
func TestLimitsAndReadFailures(t *testing.T) {
	b := zipFixture(t, []zipEntry{{"a.go", "1234", 0}, {"b.go", "5678", 0}}, zip.Deflate)
	for _, change := range []func(*Limits){func(l *Limits) { l.MaxZIPBytes = 1 }, func(l *Limits) { l.MaxEntries = 1 }, func(l *Limits) { l.MaxExpandedBytes = 7 }, func(l *Limits) { l.MaxIncludedFiles = 1 }, func(l *Limits) { l.MaxSourceBytes = 7 }} {
		l := DefaultLimits()
		change(&l)
		if _, e := ReadZIP(context.Background(), bytes.NewReader(b), int64(len(b)), l); !errors.Is(e, ErrLimit) {
			t.Fatal(e)
		}
	}
	l := DefaultLimits()
	l.MaxFileBytes = 3
	small := zipFixture(t, []zipEntry{{"large.go", "1234", 0}, {"ok.go", "ok", 0}}, zip.Store)
	s := read(t, small, l)
	if s.IncludedCount != 1 || s.ExclusionSummary[ReasonTooLarge] != 1 {
		t.Fatal(s)
	}
	for _, entries := range [][]zipEntry{nil, {{".env", "secret", 0}}, {{"a.go", "\xef\xbb\xbf \r\n", 0}}, {{"a.go", "", 0}}} {
		b := zipFixture(t, entries, zip.Store)
		if _, e := ReadZIP(context.Background(), bytes.NewReader(b), int64(len(b)), DefaultLimits()); !errors.Is(e, ErrEmpty) {
			t.Fatal(e)
		}
	}
	if _, e := ReadZIP(context.Background(), bytes.NewReader([]byte("broken")), 6, DefaultLimits()); !errors.Is(e, ErrZIP) {
		t.Fatal(e)
	}
	if _, e := ReadZIP(context.Background(), failedReader{}, int64(len(b)), DefaultLimits()); !errors.Is(e, ErrZIP) {
		t.Fatal(e)
	}
	corrupt := zipFixture(t, []zipEntry{{"a.go", "unique-body", 0}}, zip.Store)
	at := bytes.Index(corrupt, []byte("unique-body"))
	corrupt[at] ^= 1
	if _, e := ReadZIP(context.Background(), bytes.NewReader(corrupt), int64(len(corrupt)), DefaultLimits()); !errors.Is(e, ErrZIP) {
		t.Fatal("CRC", e)
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "a.go", Method: 99}
	if _, e := w.CreateRaw(h); e != nil {
		t.Fatal(e)
	}
	w.Close()
	if _, e := ReadZIP(context.Background(), bytes.NewReader(buf.Bytes()), int64(buf.Len()), DefaultLimits()); !errors.Is(e, ErrZIP) {
		t.Fatal("compression", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := ReadZIP(ctx, bytes.NewReader(b), int64(len(b)), DefaultLimits()); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

type failedReader struct{}

func (failedReader) ReadAt([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestRealSourceZIP(t *testing.T) {
	paths := []string{"internal/domain/knowledge/scope.go", "internal/domain/knowledge/scope_test.go", "deploy/init.sql", "../README.md"}
	entries := []zipEntry{}
	var total int
	originals := map[string][]byte{}
	for _, p := range paths {
		b, e := os.ReadFile("../../../" + p)
		if e != nil {
			t.Fatal(e)
		}
		name := p
		if p == "../README.md" {
			name = "README.md"
		}
		entries = append(entries, zipEntry{name, string(b), 0})
		originals[name] = b
		total += len(b)
	}
	s := read(t, zipFixture(t, entries, zip.Deflate), DefaultLimits())
	if s.IncludedCount != len(paths) || s.ExcludedCount != 0 || s.IncludedBytes != uint64(total) {
		t.Fatal(s.SnapshotStats)
	}
	for _, f := range s.Files {
		if !bytes.Equal(originals[f.Path], f.RawContent) {
			t.Fatal("real source bytes changed")
		}
	}
	t.Logf("real-source entries=%d included=%d excluded=%d bytes=%d reasons=%v manifest=%s raw_roundtrip=true", len(entries), s.IncludedCount, s.ExcludedCount, s.IncludedBytes, s.ExclusionSummary, s.ManifestHash)
}
