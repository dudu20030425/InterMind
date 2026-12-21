package project

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
)

const RepoMapProfile = "repo-map-v1:declared-navigation"

type RepoFile struct {
	FileID          uint64
	Path, Language  string
	ByteSize        uint64
	ParseStatus     ParseStatus
	Disposition     Disposition
	ExclusionReason *string
	Symbols, Chunks int
}
type RepoPackage struct {
	Identity string
	Files    []uint64
}
type RepoImport struct {
	FileID, SymbolID    uint64
	Declaration, Status string
}
type RepoChunk struct {
	ChunkID        string
	FileID         uint64
	ParentSymbolID *uint64
	ByteSpan
	StartLine, EndLine int
	Indexable          bool
}
type RepoMap struct {
	Profile                        string
	Scope                          Scope
	ManifestHash                   Hash
	ParserProfile, SplitterProfile string
	Directories                    []string
	Files                          []RepoFile
	Packages                       []RepoPackage
	Imports                        []RepoImport
	Symbols                        []Symbol
	Relations                      []Occurrence // IDs normalized: logical relations, not DB insertion order
	Chunks                         []RepoChunk
	Coverage                       DerivationStats
}

func BuildRepoMap(scope Scope, manifest Hash, parserProfile, splitterProfile string, files []ProjectFile, symbols []Symbol, occurrences []Occurrence, chunks []DerivedChunk, stats DerivationStats) (RepoMap, error) {
	if !scope.Valid() || !manifest.Valid() || parserProfile == "" || splitterProfile == "" {
		return RepoMap{}, ErrInvalid
	}
	m := RepoMap{Profile: RepoMapProfile, Scope: scope, ManifestHash: manifest, ParserProfile: parserProfile, SplitterProfile: splitterProfile, Coverage: stats}
	ordered := append([]ProjectFile(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })
	filePaths := map[uint64]string{}
	byFile := map[uint64]ProjectFile{}
	indexes := map[uint64]LineIndex{}
	dirs := map[string]bool{}
	packageFiles := map[string][]uint64{}
	for _, f := range ordered {
		if f.Validate() != nil || f.VersionID != scope.VersionID {
			return RepoMap{}, ErrInvalid
		}
		indexes[f.FileID] = NewLineIndex(f.RawContent)
		filePaths[f.FileID] = f.Path
		byFile[f.FileID] = f
		for d := path.Dir(f.Path); ; d = path.Dir(d) {
			dirs[d] = true
			if d == "." {
				break
			}
		}
	}
	for d := range dirs {
		m.Directories = append(m.Directories, d)
	}
	sort.Strings(m.Directories)
	m.Symbols = append([]Symbol(nil), symbols...)
	sort.Slice(m.Symbols, func(i, j int) bool {
		a, b := m.Symbols[i], m.Symbols[j]
		if a.FileID != b.FileID {
			return filePaths[a.FileID] < filePaths[b.FileID]
		}
		if a.StartByte != b.StartByte {
			return a.StartByte < b.StartByte
		}
		return a.Kind < b.Kind
	})
	symbolCount := map[uint64]int{}
	chunkCount := map[uint64]int{}
	for _, s := range m.Symbols {
		if s.VersionID != scope.VersionID {
			return RepoMap{}, ErrInvalid
		}
		if _, ok := byFile[s.FileID]; !ok {
			return RepoMap{}, ErrInvalid
		}
		symbolCount[s.FileID]++
		if s.Kind == "package" {
			identity := strings.TrimPrefix(s.QualifiedName, fmt.Sprintf("v%d|", scope.VersionID))
			if at := strings.LastIndex(identity, "||package|"); at >= 0 {
				identity = identity[:at]
			}
			packageFiles[identity] = append(packageFiles[identity], s.FileID)
		}
		if s.Kind == "import" {
			m.Imports = append(m.Imports, RepoImport{FileID: s.FileID, SymbolID: s.SymbolID, Declaration: s.Signature, Status: "declared_only"})
		}
	}
	for identity, ids := range packageFiles {
		sort.Slice(ids, func(i, j int) bool { return filePaths[ids[i]] < filePaths[ids[j]] })
		m.Packages = append(m.Packages, RepoPackage{identity, ids})
	}
	sort.Slice(m.Packages, func(i, j int) bool { return m.Packages[i].Identity < m.Packages[j].Identity })
	orderedChunks := append([]DerivedChunk(nil), chunks...)
	sort.Slice(orderedChunks, func(i, j int) bool {
		a, b := orderedChunks[i].Chunk, orderedChunks[j].Chunk
		if a.FileID != b.FileID {
			return filePaths[a.FileID] < filePaths[b.FileID]
		}
		return a.Ordinal < b.Ordinal
	})
	for _, dc := range orderedChunks {
		c := dc.Chunk
		loc, _, e := locateVerifiedChunk(byFile[c.FileID], c, indexes[c.FileID])
		if e != nil {
			return RepoMap{}, e
		}
		m.Chunks = append(m.Chunks, RepoChunk{ChunkID: c.ChunkID, FileID: c.FileID, ParentSymbolID: c.ParentSymbolID, ByteSpan: c.ByteSpan, StartLine: loc.StartLine, EndLine: loc.EndLine, Indexable: c.Indexable})
		chunkCount[c.FileID]++
	}
	for _, f := range ordered {
		m.Files = append(m.Files, RepoFile{FileID: f.FileID, Path: f.Path, Language: f.Language, ByteSize: f.ByteSize, ParseStatus: f.ParseStatus, Disposition: f.Disposition, ExclusionReason: f.ExclusionReason, Symbols: symbolCount[f.FileID], Chunks: chunkCount[f.FileID]})
	}
	m.Relations = CanonicalOccurrences(occurrences)
	return m, nil
}
func (m RepoMap) Digest() Hash { b, _ := json.Marshal(m); return HashBytes(b) }
