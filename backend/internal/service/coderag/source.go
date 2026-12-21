package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	upload "ai-eino-interview-agent/internal/service/project"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type sourceReader interface {
	ListFiles(context.Context, p.Scope) ([]p.ProjectFile, error)
	ListChunks(context.Context, p.Scope) ([]p.Chunk, error)
	ListSymbols(context.Context, p.Scope) ([]p.Symbol, error)
	ListOccurrences(context.Context, p.Scope) ([]p.Occurrence, error)
}
type SourceMetrics struct {
	LogicalCalls int
	// Explicit repository method entries only, excluding their nested SQL/reads.
	RepositoryReads                                                         map[string]int
	ScannedChunks, ScannedSymbols, ScannedOccurrences, Candidates, Returned int
	LoadedBytes, ScannedBytes                                               int
	ReadTime, ScanTime, TotalTime                                           time.Duration
	Reason                                                                  string
}
type SourceResult struct {
	Status     d.Status
	Skipped    bool
	Candidates []d.SourceCandidate
	Terms      []KeywordTerm
	Hints      []d.SymbolHint
	Metrics    SourceMetrics
}
type sourceRetriever struct {
	boundary *Boundary
	timeout  time.Duration
}

func newSourceRetriever(b *Boundary, t time.Duration) (sourceRetriever, error) {
	if b == nil || t <= 0 || t > time.Minute {
		return sourceRetriever{}, d.ErrRequest
	}
	return sourceRetriever{b, t}, nil
}

type sourceReads struct {
	Repository
	sourceReader
	metrics *SourceMetrics
	version p.ProjectVersion
}

func (r *sourceReads) GetReadyVersion(ctx context.Context, s p.Scope) (p.ProjectVersion, error) {
	r.metrics.RepositoryReads["GetReadyVersion"]++
	v, e := r.Repository.GetReadyVersion(ctx, s)
	r.version = v
	return v, e
}
func (r *sourceReads) ResolveFixtureIndex(ctx context.Context, s p.Scope) (p.IndexBuild, error) {
	r.metrics.RepositoryReads["ResolveFixtureIndex"]++
	return r.Repository.ResolveFixtureIndex(ctx, s)
}
func (r *sourceReads) files(ctx context.Context, s p.Scope) ([]p.ProjectFile, error) {
	r.metrics.RepositoryReads["ListFiles"]++
	return r.sourceReader.ListFiles(ctx, s)
}
func (r *sourceReads) chunks(ctx context.Context, s p.Scope) ([]p.Chunk, error) {
	r.metrics.RepositoryReads["ListChunks"]++
	return r.sourceReader.ListChunks(ctx, s)
}
func (r *sourceReads) symbols(ctx context.Context, s p.Scope) ([]p.Symbol, error) {
	r.metrics.RepositoryReads["ListSymbols"]++
	return r.sourceReader.ListSymbols(ctx, s)
}
func (r *sourceReads) occurrences(ctx context.Context, s p.Scope) ([]p.Occurrence, error) {
	r.metrics.RepositoryReads["ListOccurrences"]++
	return r.sourceReader.ListOccurrences(ctx, s)
}
func (r sourceRetriever) prepare(ctx context.Context, s Snapshot, q d.CodeSearchRequest, m *SourceMetrics) (Snapshot, *sourceReads, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, nil, err
	}
	if err := q.Validate(); err != nil {
		return Snapshot{}, nil, err
	}
	if s.boundary != r.boundary {
		return Snapshot{}, nil, d.ErrAuthorization
	}
	reader, ok := s.boundary.repository.(sourceReader)
	if !ok {
		return Snapshot{}, nil, d.ErrRequest
	}
	reads := &sourceReads{Repository: s.boundary.repository, sourceReader: reader, metrics: m}
	b := *s.boundary
	b.repository = reads
	s.boundary = &b
	if err := s.recheck(ctx); err != nil {
		return Snapshot{}, nil, err
	}
	return s, reads, nil
}

type sourceChunk struct {
	chunk p.Chunk
	file  p.ProjectFile
	raw   []byte
}
type sourceData struct {
	chunks      []sourceChunk
	byFile      map[uint64]p.ProjectFile
	symbols     []p.Symbol
	occurrences []p.Occurrence
}

func loadSource(ctx context.Context, s Snapshot, r *sourceReads, structure bool) (sourceData, error) {
	out := sourceData{byFile: map[uint64]p.ProjectFile{}}
	scope := s.build.Scope
	files, err := r.files(ctx, scope)
	if err != nil {
		return out, readError(err)
	}
	limits := upload.DefaultLimits()
	if len(files) > limits.MaxEntries {
		return out, p.ErrDerivedLimit
	}
	sealedFiles := make([]p.ProjectFile, 0, len(files))
	for _, f := range files {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		r.metrics.LoadedBytes += len(f.RawContent)
		if int64(r.metrics.LoadedBytes) > limits.MaxSourceBytes {
			return out, p.ErrDerivedLimit
		}
		if f.VersionID != scope.VersionID || f.FileID == 0 || out.byFile[f.FileID].FileID != 0 || f.Validate() != nil {
			return out, d.ErrIntegrity
		}
		out.byFile[f.FileID] = f
		f.FileID = 0
		f.VersionID = 0
		sealedFiles = append(sealedFiles, f)
	}
	// Reuse the original canonical manifest, including disposition/path identity.
	if r.version.FilterProfile == nil {
		return out, d.ErrIntegrity
	}
	sealed, err := p.SealSnapshot(sealedFiles, *r.version.FilterProfile)
	if err != nil || sealed.ManifestHash != s.build.ManifestHash {
		return out, d.ErrIntegrity
	}
	chunks, err := r.chunks(ctx, scope)
	if err != nil {
		return out, readError(err)
	}
	cfg := p.DefaultSplitterConfig()
	if len(chunks) > cfg.MaxTotalChunks {
		return out, p.ErrDerivedLimit
	}
	seen := map[string]bool{}
	indexable := 0
	ends := map[uint64]uint64{}
	ordinals := map[uint64]uint64{}
	sort.Slice(chunks, func(i, j int) bool {
		if chunks[i].FileID != chunks[j].FileID {
			return chunks[i].FileID < chunks[j].FileID
		}
		return chunks[i].StartByte < chunks[j].StartByte
	})
	for _, c := range chunks {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		f, ok := out.byFile[c.FileID]
		if !ok || f.Disposition != p.Included || c.VersionID != scope.VersionID || seen[c.ChunkID] || c.StartByte == c.EndByte || !c.ByteSpan.Valid(f.ByteSize) || c.EndByte-c.StartByte > uint64(cfg.MaxChunkBytes) || c.SplitterVersion != s.build.SplitterProfile {
			return out, d.ErrIntegrity
		}
		if c.StartByte != ends[c.FileID] || c.Ordinal != ordinals[c.FileID] {
			return out, d.ErrIntegrity
		}
		ends[c.FileID] = c.EndByte
		ordinals[c.FileID]++
		raw := f.RawContent[c.StartByte:c.EndByte]
		if !utf8.Valid(raw) || p.HashBytes(raw) != c.ContentHash || c.ChunkID != p.ChunkIdentity(scope, f.Path, c.ByteSpan, c.ContentHash, c.SplitterVersion) || c.Indexable != p.Meaningful(raw) {
			return out, d.ErrIntegrity
		}
		seen[c.ChunkID] = true
		if c.Indexable {
			indexable++
			if c.IndexState != p.Indexed || c.EmbeddingInputHash == nil || *c.EmbeddingInputHash != c.ContentHash {
				return out, d.ErrIntegrity
			}
			out.chunks = append(out.chunks, sourceChunk{c, f, raw})
		} else if c.IndexState != p.IndexSkipped || c.EmbeddingInputHash != nil {
			return out, d.ErrIntegrity
		}
	}
	if indexable > cfg.MaxIndexableChunks {
		return out, p.ErrDerivedLimit
	}
	for _, f := range files {
		if f.Disposition == p.Included && ends[f.FileID] != f.ByteSize {
			return out, d.ErrIntegrity
		}
	}
	var markers struct {
		Indexing   p.IndexingMarker
		Parsing    *struct{ Stats struct{ Symbols int } }
		Derivation *struct{ Stats p.DerivationStats }
	}
	if json.Unmarshal(r.version.Counts, &markers) != nil || markers.Indexing.Manifest == nil || markers.Derivation == nil {
		return out, d.ErrIntegrity
	}
	manifest, _, e := p.NewIndexManifest(s.build, chunks)
	if e != nil || !reflect.DeepEqual(manifest, *markers.Indexing.Manifest) || markers.Derivation.Stats.Chunks != len(chunks) || markers.Derivation.Stats.FileCount != len(files) {
		return out, d.ErrIntegrity
	}
	if structure {
		out.symbols, err = r.symbols(ctx, scope)
		if err != nil {
			return out, readError(err)
		}
		out.occurrences, err = r.occurrences(ctx, scope)
		if err != nil {
			return out, readError(err)
		}
		// Explicit P0 memory/scan ceilings; fail instead of truncating complete TopK.
		if len(out.symbols) > 100000 || len(out.occurrences) > 200000 {
			return out, p.ErrDerivedLimit
		}
		if markers.Parsing == nil || markers.Parsing.Stats.Symbols != len(out.symbols) || markers.Derivation.Stats.Occurrences != len(out.occurrences) {
			return out, d.ErrIntegrity
		}
		if err = out.validateStructure(ctx, scope); err != nil {
			return out, err
		}
	}
	sort.Slice(out.chunks, func(i, j int) bool {
		a, b := out.chunks[i].chunk, out.chunks[j].chunk
		if a.FileID != b.FileID {
			return a.FileID < b.FileID
		}
		if a.StartByte != b.StartByte {
			return a.StartByte < b.StartByte
		}
		return a.ChunkID < b.ChunkID
	})
	return out, ctx.Err()
}

// Stage2 encodes v<version>|package-identity|receiver|kind|name|physical-start.
// Parse known prefix/suffix; do not invent a conventional Go qualified name.
func symbolPackage(s p.Symbol) (string, bool) {
	prefix := fmt.Sprintf("v%d|", s.VersionID)
	suffix := fmt.Sprintf("|%s|%s|%s|%d", s.Receiver, s.Kind, s.ShortName, s.StartByte)
	if !strings.HasPrefix(s.QualifiedName, prefix) || !strings.HasSuffix(s.QualifiedName, suffix) {
		return "", false
	}
	pkg := strings.TrimSuffix(strings.TrimPrefix(s.QualifiedName, prefix), suffix)
	return pkg, pkg != ""
}
func (s sourceData) validateStructure(ctx context.Context, scope p.Scope) error {
	byID := map[uint64]p.Symbol{}
	for _, sym := range s.symbols {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, ok := s.byFile[sym.FileID]
		_, qualified := symbolPackage(sym)
		if !ok || f.ParseStatus != p.ParseParsed || sym.SymbolID == 0 || byID[sym.SymbolID].SymbolID != 0 || sym.VersionID != scope.VersionID || sym.StartByte == sym.EndByte || !sym.ByteSpan.Valid(f.ByteSize) || !utf8.Valid(f.RawContent[sym.StartByte:sym.EndByte]) || !qualified {
			return d.ErrIntegrity
		}
		byID[sym.SymbolID] = sym
	}
	for _, sym := range s.symbols {
		if sym.ParentSymbolID != nil {
			parent, ok := byID[*sym.ParentSymbolID]
			if !ok || parent.SymbolID == sym.SymbolID || parent.FileID != sym.FileID || parent.StartByte > sym.StartByte || parent.EndByte < sym.EndByte {
				return d.ErrIntegrity
			}
		}
	}
	for _, c := range s.chunks {
		if c.chunk.ParentSymbolID != nil {
			parent, ok := byID[*c.chunk.ParentSymbolID]
			if !ok || parent.FileID != c.chunk.FileID || parent.StartByte > c.chunk.StartByte || parent.EndByte < c.chunk.EndByte {
				return d.ErrIntegrity
			}
		}
	}
	seen := map[uint64]bool{}
	for _, o := range s.occurrences {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, ok := s.byFile[o.FileID]
		if !ok || f.ParseStatus != p.ParseParsed || o.OccurrenceID == 0 || seen[o.OccurrenceID] || o.VersionID != scope.VersionID || o.StartByte == o.EndByte || !o.ByteSpan.Valid(f.ByteSize) || string(f.RawContent[o.StartByte:o.EndByte]) != o.TargetText || o.Kind == "" {
			return d.ErrIntegrity
		}
		seen[o.OccurrenceID] = true
		if o.SourceSymbolID != nil {
			sym, ok := byID[*o.SourceSymbolID]
			if !ok || sym.FileID != o.FileID {
				return d.ErrIntegrity
			}
		}
		if o.TargetSymbolID != nil {
			if _, ok := byID[*o.TargetSymbolID]; !ok {
				return d.ErrIntegrity
			}
		}
		switch o.Resolution {
		case p.Exact:
			if o.TargetSymbolID == nil {
				return d.ErrIntegrity
			}
		case p.Candidate:
		case p.Unresolved:
			if o.TargetSymbolID != nil {
				return d.ErrIntegrity
			}
		default:
			return d.ErrIntegrity
		}
	}
	return nil
}
func sourceCandidate(s Snapshot, c sourceChunk, channel string) (d.SourceCandidate, error) {
	loc, raw, err := p.LocateChunk(c.file, c.chunk)
	if err != nil {
		return d.SourceCandidate{}, d.ErrIntegrity
	}
	return d.SourceCandidate{ChunkID: c.chunk.ChunkID, Scope: s.build.Scope, Location: loc, Source: raw, Channel: channel}, nil
}
func finishSource(out *SourceResult, err error, start time.Time) {
	out.Metrics.TotalTime = time.Since(start)
	if err != nil {
		out.Candidates = nil
		out.Status = ""
		out.Metrics.Returned = 0
		out.Metrics.Reason = vectorReason(err)
	} else if !out.Skipped {
		out.Status = d.NoMatch
		if len(out.Candidates) > 0 {
			out.Status = d.Found
		}
		out.Metrics.Returned = len(out.Candidates)
		out.Metrics.Reason = string(out.Status)
	}
}
