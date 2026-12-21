package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"unicode/utf8"
)

var ErrDerivedLimit = errors.New("derived chunk capacity exceeded")

type SplitterConfig struct{ TargetMinBytes, TargetMaxBytes, MaxChunkBytes, MaxIndexableChunks, MaxTotalChunks, Overlap int }

func DefaultSplitterConfig() SplitterConfig { return SplitterConfig{2048, 3072, 4096, 8192, 16384, 0} }
func (c SplitterConfig) Validate() error {
	if c.TargetMinBytes <= 0 || c.TargetMaxBytes < c.TargetMinBytes || c.MaxChunkBytes < c.TargetMaxBytes || c.MaxChunkBytes > 4096 || c.MaxChunkBytes < 4 || c.MaxIndexableChunks <= 0 || c.MaxTotalChunks < c.MaxIndexableChunks || c.Overlap != 0 {
		return ErrInvalid
	}
	return nil
}
func (c SplitterConfig) Profile() string {
	b, _ := json.Marshal(c)
	return "go-decl-stmt-text-v1:raw-input-v1:" + string(HashBytes(b))
}
func ChunkIdentity(s Scope, path string, span ByteSpan, h Hash, profile string) string {
	b, _ := json.Marshal(struct {
		Protocol                      string
		OwnerID, ProjectID, VersionID uint64
		Path                          string
		Start, End                    uint64
		ContentHash                   Hash
		Profile                       string
	}{"source-chunk-v1", s.OwnerID, s.ProjectID, s.VersionID, path, span.StartByte, span.EndByte, h, profile})
	return string(HashBytes(b))
}

type SourceLocation struct {
	Locator
	StartLine, EndLine int
}
type LineIndex struct{ starts []uint64 }

func NewLineIndex(raw []byte) LineIndex {
	starts := []uint64{0}
	for i, b := range raw {
		if b == '\n' {
			starts = append(starts, uint64(i+1))
		}
	}
	return LineIndex{starts}
}
func (i LineIndex) line(at uint64) int {
	return sort.Search(len(i.starts), func(n int) bool { return i.starts[n] > at })
}
func LocateChunk(f ProjectFile, c Chunk) (SourceLocation, []byte, error) {
	if f.Validate() != nil {
		return SourceLocation{}, nil, ErrInvalid
	}
	return locateVerifiedChunk(f, c, NewLineIndex(f.RawContent))
}

// Caller has verified the file once; the per-chunk check still validates the
// exact span/hash. RepoMap reuses a local line index for each immutable file.
func locateVerifiedChunk(f ProjectFile, c Chunk, index LineIndex) (SourceLocation, []byte, error) {
	if c.VersionID != f.VersionID || c.FileID != f.FileID {
		return SourceLocation{}, nil, ErrInvalid
	}
	loc, raw, err := index.LocateVerifiedSpan(f, c.ByteSpan)
	if err != nil || loc.ContentHash != c.ContentHash {
		return SourceLocation{}, nil, ErrInvalid
	}
	return loc, append([]byte(nil), raw...), nil
}

// LocateVerifiedSpan uses an index built from f.RawContent after the caller
// validates the file. The returned source is a read-only view of that file.
func (i LineIndex) LocateVerifiedSpan(f ProjectFile, span ByteSpan) (SourceLocation, []byte, error) {
	if f.Disposition != Included || f.ContentHash == nil || !span.Valid(uint64(len(f.RawContent))) || span.StartByte == span.EndByte {
		return SourceLocation{}, nil, ErrInvalid
	}
	raw := f.RawContent[span.StartByte:span.EndByte]
	if !utf8.Valid(raw) {
		return SourceLocation{}, nil, ErrInvalid
	}
	return SourceLocation{Locator: Locator{VersionID: f.VersionID, FileID: f.FileID, Path: f.Path, FileHash: *f.ContentHash, ByteSpan: span, ContentHash: HashBytes(raw)}, StartLine: i.line(span.StartByte), EndLine: i.line(span.EndByte - 1)}, raw, nil
}
func Meaningful(raw []byte) bool {
	return len(bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))) > 0
}

type DerivedChunk struct {
	Chunk    Chunk
	Strategy string
}
type RelationStats struct{ Exact, Candidate, CandidateTarget, CandidateNoTarget, Unresolved, WithSource, WithSourceTarget, CrossFileTarget int }
type DerivationStats struct {
	Occurrences                                     int
	Relations                                       RelationStats
	Chunks, Indexable, NonIndexable                 int
	MinBytes, MaxBytes                              int
	MedianBytes                                     float64
	Below2048, From2048To3072, Above3072, OverLimit int
	Strategies                                      map[string]int
	SourceBytes, CoveredBytes, IndexableBytes       uint64
	FileCount, NonemptyFiles, CoveredFiles          int
}
type DerivedResult struct {
	ManifestHash, ParseHash Hash
	ParserProfile           string
	Config                  SplitterConfig
	SplitterProfile         string
	Occurrences             []Occurrence
	Chunks                  []DerivedChunk
	Stats                   DerivationStats
	RepoMap                 RepoMap
}
type DerivedReceipt struct{ Reused bool }

func OccurrenceIdentity(o Occurrence) string {
	o.OccurrenceID = 0
	b, _ := json.Marshal(o)
	return string(HashBytes(b))
}
func CanonicalOccurrences(in []Occurrence) []Occurrence {
	out := append([]Occurrence(nil), in...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.FileID != b.FileID {
			return a.FileID < b.FileID
		}
		if a.StartByte != b.StartByte {
			return a.StartByte < b.StartByte
		}
		return OccurrenceIdentity(a) < OccurrenceIdentity(b)
	})
	unique := out[:0]
	seen := map[string]bool{}
	for _, o := range out {
		key := OccurrenceIdentity(o)
		if !seen[key] {
			o.OccurrenceID = 0
			unique = append(unique, o)
			seen[key] = true
		}
	}
	return unique
}
func MapOccurrences(s Scope, r ParseResult, receipt ParseReceipt) ([]Occurrence, error) {
	if !s.Valid() {
		return nil, ErrInvalid
	}
	out := make([]Occurrence, 0, len(r.References))
	for _, ref := range r.References {
		o := Occurrence{VersionID: s.VersionID, FileID: ref.FileID, TargetText: ref.TargetText, Kind: ref.Kind, ByteSpan: ref.ByteSpan, Resolution: ref.Resolution}
		if ref.SourceKey != "" {
			id := receipt.SymbolIDs[ref.SourceKey]
			if id == 0 {
				return nil, ErrInvalid
			}
			o.SourceSymbolID = &id
		}
		if ref.TargetKey != "" {
			id := receipt.SymbolIDs[ref.TargetKey]
			if id == 0 {
				return nil, ErrInvalid
			}
			o.TargetSymbolID = &id
		}
		switch o.Resolution {
		case Exact:
			if o.TargetSymbolID == nil {
				return nil, ErrInvalid
			}
		case Candidate:
		case Unresolved:
			if o.TargetSymbolID != nil {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
		out = append(out, o)
	}
	return CanonicalOccurrences(out), nil
}

// MeasureDerived verifies continuous full-file coverage, ordinals, byte/hash
// identity, initial input policy and strict optional parent containment.
func MeasureDerived(s Scope, files []ProjectFile, symbols []Symbol, occurrences []Occurrence, chunks []DerivedChunk, cfg SplitterConfig) (DerivationStats, error) {
	st := DerivationStats{Strategies: map[string]int{}, FileCount: len(files), Occurrences: len(occurrences)}
	if !s.Valid() || cfg.Validate() != nil {
		return st, ErrInvalid
	}
	byFile := map[uint64]ProjectFile{}
	bySymbol := map[uint64]Symbol{}
	for _, f := range files {
		if f.Validate() != nil || f.VersionID != s.VersionID {
			return st, ErrInvalid
		}
		byFile[f.FileID] = f
		if f.Disposition == Included {
			st.SourceBytes += f.ByteSize
			if f.ByteSize > 0 {
				st.NonemptyFiles++
			}
		}
	}
	for _, sym := range symbols {
		if sym.VersionID != s.VersionID {
			return st, ErrInvalid
		}
		bySymbol[sym.SymbolID] = sym
	}
	for _, o := range occurrences {
		f, ok := byFile[o.FileID]
		if !ok || o.VersionID != s.VersionID || f.Disposition != Included || !o.ByteSpan.Valid(f.ByteSize) || o.StartByte == o.EndByte || string(f.RawContent[o.StartByte:o.EndByte]) != o.TargetText {
			return st, ErrInvalid
		}
		if o.SourceSymbolID != nil {
			src, ok := bySymbol[*o.SourceSymbolID]
			if !ok || src.FileID != o.FileID {
				return st, ErrInvalid
			}
			st.Relations.WithSource++
		}
		if o.TargetSymbolID != nil {
			target, ok := bySymbol[*o.TargetSymbolID]
			if !ok {
				return st, ErrInvalid
			}
			if target.FileID != o.FileID {
				st.Relations.CrossFileTarget++
			}
			if o.SourceSymbolID != nil {
				st.Relations.WithSourceTarget++
			}
		}
		switch o.Resolution {
		case Exact:
			if o.TargetSymbolID == nil {
				return st, ErrInvalid
			}
			st.Relations.Exact++
		case Candidate:
			st.Relations.Candidate++
			if o.TargetSymbolID == nil {
				st.Relations.CandidateNoTarget++
			} else {
				st.Relations.CandidateTarget++
			}
		case Unresolved:
			if o.TargetSymbolID != nil {
				return st, ErrInvalid
			}
			st.Relations.Unresolved++
		default:
			return st, ErrInvalid
		}
	}
	grouped := map[uint64][]DerivedChunk{}
	lengths := []int{}
	ids := map[string]bool{}
	for _, dc := range chunks {
		c := dc.Chunk
		f, ok := byFile[c.FileID]
		if !ok || f.Disposition != Included || c.VersionID != s.VersionID || !c.ByteSpan.Valid(f.ByteSize) || c.StartByte == c.EndByte {
			return st, ErrInvalid
		}
		raw := f.RawContent[c.StartByte:c.EndByte]
		h := HashBytes(raw)
		if len(raw) > cfg.MaxChunkBytes || !utf8.Valid(raw) || c.ContentHash != h || c.SplitterVersion != cfg.Profile() || c.ChunkID != ChunkIdentity(s, f.Path, c.ByteSpan, h, cfg.Profile()) || ids[c.ChunkID] {
			return st, ErrInvalid
		}
		ids[c.ChunkID] = true
		if c.Indexable != Meaningful(raw) {
			return st, ErrInvalid
		}
		if c.Indexable {
			if c.IndexState != IndexPending || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != h {
				return st, ErrInvalid
			}
			st.Indexable++
			st.IndexableBytes += uint64(len(raw))
		} else {
			if c.IndexState != IndexSkipped || c.EmbeddingInputHash != nil {
				return st, ErrInvalid
			}
			st.NonIndexable++
		}
		if c.ParentSymbolID != nil {
			parent, ok := bySymbol[*c.ParentSymbolID]
			if !ok || parent.FileID != c.FileID || parent.StartByte > c.StartByte || parent.EndByte < c.EndByte {
				return st, ErrInvalid
			}
		}
		switch dc.Strategy {
		case "declaration", "statement", "line", "utf8":
		default:
			return st, ErrInvalid
		}
		st.Strategies[dc.Strategy]++
		grouped[c.FileID] = append(grouped[c.FileID], dc)
		lengths = append(lengths, len(raw))
		st.CoveredBytes += uint64(len(raw))
		if len(raw) < 2048 {
			st.Below2048++
		} else if len(raw) <= 3072 {
			st.From2048To3072++
		} else {
			st.Above3072++
		}
	}
	st.Chunks = len(chunks)
	if st.Indexable > cfg.MaxIndexableChunks || st.Chunks > cfg.MaxTotalChunks {
		return st, ErrDerivedLimit
	}
	for _, f := range files {
		list := grouped[f.FileID]
		sort.Slice(list, func(i, j int) bool { return list[i].Chunk.StartByte < list[j].Chunk.StartByte })
		var end uint64
		for i, dc := range list {
			c := dc.Chunk
			if c.Ordinal != uint64(i) || c.StartByte != end {
				return st, ErrInvalid
			}
			end = c.EndByte
		}
		if f.Disposition == Included && end != f.ByteSize {
			return st, ErrInvalid
		}
		if f.Disposition == Excluded && len(list) != 0 {
			return st, ErrInvalid
		}
		if end > 0 {
			st.CoveredFiles++
		}
	}
	if len(lengths) > 0 {
		sort.Ints(lengths)
		st.MinBytes = lengths[0]
		st.MedianBytes = float64(lengths[len(lengths)/2])
		if len(lengths)%2 == 0 {
			st.MedianBytes = (float64(lengths[len(lengths)/2-1]) + float64(lengths[len(lengths)/2])) / 2
		}
		st.MaxBytes = lengths[len(lengths)-1]
	}
	return st, nil
}
