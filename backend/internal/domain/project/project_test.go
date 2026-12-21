package project

import (
	"bytes"
	"testing"
)

func TestByteSpansAndRawBytes(t *testing.T) {
	raw := []byte("\xef\xbb\xbf中文\r\nline\n")
	for _, s := range []ByteSpan{{0, uint64(len(raw))}, {3, 9}, {9, 11}, {uint64(len(raw)), uint64(len(raw))}} {
		got, e := s.Slice(raw)
		if e != nil || !bytes.Equal(got, raw[s.StartByte:s.EndByte]) {
			t.Fatal(s, e)
		}
	}
	for _, s := range []ByteSpan{{4, 3}, {0, uint64(len(raw) + 1)}, {^uint64(0), ^uint64(0)}} {
		if _, e := s.Slice(raw); e == nil {
			t.Fatal(s)
		}
	}
	h := HashBytes(raw)
	f := ProjectFile{VersionID: 1, Path: "中文/A.go", PathHash: HashBytes([]byte("中文/A.go")), RawContent: raw, ByteSize: uint64(len(raw)), ContentHash: &h, Disposition: Included, ParseStatus: ParsePending}
	if e := f.Validate(); e != nil {
		t.Fatal(e)
	}
	if h == HashBytes(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))) || h == HashBytes(raw[3:]) {
		t.Fatal("normalization lost bytes")
	}
	f.ByteSize--
	if f.Validate() == nil {
		t.Fatal("wrong size")
	}
	f.ByteSize++
	other := HashBytes([]byte("x"))
	f.ContentHash = &other
	if f.Validate() == nil {
		t.Fatal("wrong hash")
	}
}
func TestNullableContractsAndIdentity(t *testing.T) {
	a := Locator{VersionID: 1, FileID: 2}
	b := a
	b.VersionID = 2
	if a == b {
		t.Fatal("version identity")
	}
	if (Project{}).ActiveVersionID != nil || (ImportJob{}).LeaseToken != nil || (ImportJob{}).LeaseUntil != nil || (Symbol{}).ParentSymbolID != nil || (Occurrence{}).TargetSymbolID != nil || (Chunk{}).EmbeddingInputHash != nil {
		t.Fatal("missing fields must be nil")
	}
	if Pending != "PENDING" || Processing != "PROCESSING" || Ready != "READY" || Failed != "FAILED" || Candidate == Exact || Unresolved == Exact {
		t.Fatal("states")
	}
	reason := "sensitive"
	f := ProjectFile{VersionID: 1, Path: ".env", PathHash: HashBytes([]byte(".env")), Disposition: Excluded, ExclusionReason: &reason, ParseStatus: ParseSkipped}
	if f.Validate() != nil {
		t.Fatal("excluded metadata")
	}
	f.RawContent = []byte{}
	if f.Validate() == nil {
		t.Fatal("excluded must not save body")
	}
	c := Chunk{ContentHash: HashBytes([]byte("raw"))}
	input := HashBytes([]byte("path + raw"))
	c.EmbeddingInputHash = &input
	if c.ContentHash == *c.EmbeddingInputHash {
		t.Fatal("hash roles")
	}
}
