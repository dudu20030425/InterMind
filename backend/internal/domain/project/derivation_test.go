package project

import (
	"bytes"
	"testing"
)

func TestLocatorPhysicalLinesAndIdentity(t *testing.T) {
	raw := []byte("\xef\xbb\xbf中文😀\r\n//line fake.go:700\n末尾")
	hash := HashBytes(raw)
	f := ProjectFile{VersionID: 7, FileID: 8, Path: "src/字.go", PathHash: HashBytes([]byte("src/字.go")), ByteSize: uint64(len(raw)), ContentHash: &hash, RawContent: raw, Disposition: Included, ParseStatus: ParseParsed}
	firstLF := bytes.IndexByte(raw, '\n')
	lastStart := bytes.LastIndexByte(raw, '\n') + 1
	for _, tc := range []struct {
		start, end  uint64
		first, last int
	}{{0, uint64(firstLF + 1), 1, 1}, {uint64(firstLF + 1), uint64(lastStart), 2, 2}, {uint64(lastStart), uint64(len(raw)), 3, 3}, {3, uint64(len(raw)), 1, 3}} {
		chunk := Chunk{VersionID: 7, FileID: 8, ByteSpan: ByteSpan{tc.start, tc.end}, ContentHash: HashBytes(raw[tc.start:tc.end])}
		loc, got, e := LocateChunk(f, chunk)
		if e != nil || !bytes.Equal(got, raw[tc.start:tc.end]) || loc.StartLine != tc.first || loc.EndLine != tc.last || loc.Path != f.Path || loc.FileHash != hash {
			t.Fatal(loc, e)
		}
	}
	chunk := Chunk{VersionID: 7, FileID: 8, ByteSpan: ByteSpan{0, uint64(len(raw))}, ContentHash: hash}
	for _, change := range []func(*Chunk){func(c *Chunk) { c.VersionID++ }, func(c *Chunk) { c.FileID++ }, func(c *Chunk) { c.ContentHash = HashBytes([]byte("bad")) }, func(c *Chunk) { c.EndByte++ }, func(c *Chunk) { c.StartByte = 4 }, func(c *Chunk) { c.EndByte = 0 }} {
		bad := chunk
		change(&bad)
		if _, _, e := LocateChunk(f, bad); e == nil {
			t.Fatal("invalid locator accepted")
		}
	}
	scope := Scope{OwnerID: 1, ProjectID: 2, VersionID: 7}
	baseline := ChunkIdentity(scope, f.Path, chunk.ByteSpan, hash, "v1")
	for _, s := range []Scope{{2, 2, 7}, {1, 3, 7}, {1, 2, 8}} {
		if ChunkIdentity(s, f.Path, chunk.ByteSpan, hash, "v1") == baseline {
			t.Fatal("scope identity")
		}
	}
	if ChunkIdentity(scope, f.Path, ByteSpan{3, chunk.EndByte}, hash, "v1") == baseline || ChunkIdentity(scope, f.Path, chunk.ByteSpan, HashBytes([]byte("other")), "v1") == baseline || ChunkIdentity(scope, f.Path, chunk.ByteSpan, hash, "v2") == baseline {
		t.Fatal("identity inputs")
	}
}
