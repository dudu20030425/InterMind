package project

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestStage61BFixValidZIPAtTwentyMiBBoundary(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	largeHeader := &zip.FileHeader{Name: "assets/data.bin", Method: zip.Store}
	large, err := writer.CreateHeader(largeHeader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := large.Write(make([]byte, (20<<20)-(64<<10))); err != nil {
		t.Fatal(err)
	}
	source := []byte("package demo\n\nfunc Stage61BFix() string { return \"real zip boundary\" }\n")
	entry, err := writer.Create("src/stage61b_fix.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(source); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if archive.Len() > 20<<20 || archive.Len() < 19<<20 {
		t.Fatalf("fixture ZIP bytes=%d is not a meaningful 20 MiB boundary", archive.Len())
	}

	snapshot, err := ReadZIP(context.Background(), bytes.NewReader(archive.Bytes()), int64(archive.Len()), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.ManifestHash.Valid() || snapshot.IncludedCount != 1 || snapshot.ExcludedCount != 1 {
		t.Fatalf("snapshot=%+v", snapshot.SnapshotStats)
	}
	foundSource := false
	for _, file := range snapshot.Files {
		if file.Path == "src/stage61b_fix.go" {
			foundSource = file.Disposition == p.Included && bytes.Equal(file.RawContent, source) &&
				file.ContentHash != nil && *file.ContentHash == p.HashBytes(source)
		}
	}
	if !foundSource {
		t.Fatalf("source file not parsed and hashed: %+v", snapshot.Files)
	}

	if _, err := ReadZIP(context.Background(), bytes.NewReader(make([]byte, (20<<20)+1)), (20<<20)+1, DefaultLimits()); !errors.Is(err, ErrLimit) {
		t.Fatalf("over-limit ZIP error=%v", err)
	}
}
