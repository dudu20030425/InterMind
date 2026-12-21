package coderag

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	topic "ai-eino-interview-agent/internal/domain/projecttopic"
)

// TopicNavigationOptions is trusted application configuration, not model input.
// SourceBytes and StructureBytes are byte budgets; neither is a token count.
type TopicNavigationOptions struct {
	MaxCandidateFiles int
	MaxCandidates     int
	MaxReferences     int
	MaxSourceBytes    int
	MaxStructureBytes int
}

func DefaultTopicNavigationOptions() TopicNavigationOptions {
	return TopicNavigationOptions{
		MaxCandidateFiles: 32,
		MaxCandidates:     120,
		MaxReferences:     18,
		MaxSourceBytes:    32 * 1024,
		MaxStructureBytes: 32 * 1024,
	}
}

func (o TopicNavigationOptions) Validate() error {
	if o.MaxCandidateFiles < 1 || o.MaxCandidateFiles > 128 || o.MaxCandidates < 1 || o.MaxCandidates > 512 || o.MaxReferences < 1 || o.MaxReferences > 64 || o.MaxSourceBytes < 1 || o.MaxSourceBytes > 256*1024 || o.MaxStructureBytes < 1 || o.MaxStructureBytes > 256*1024 {
		return d.ErrRequest
	}
	return nil
}

type rankedFile struct {
	file  p.ProjectFile
	score int
}

// NavigateTopics builds a bounded, deterministic navigation view from the
// already persisted and integrity-checked Stage2 structure. It never parses,
// chunks, indexes or republishes source.
func (s Snapshot) NavigateTopics(ctx context.Context, opts TopicNavigationOptions) (topic.Navigation, error) {
	var out topic.Navigation
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if opts.Validate() != nil || s.boundary == nil {
		return out, d.ErrRequest
	}
	reader, ok := s.boundary.repository.(sourceReader)
	if !ok {
		return out, d.ErrRequest
	}
	metrics := SourceMetrics{RepositoryReads: map[string]int{}}
	reads := &sourceReads{Repository: s.boundary.repository, sourceReader: reader, metrics: &metrics}
	boundary := *s.boundary
	boundary.repository = reads
	s.boundary = &boundary
	if err := s.recheck(ctx); err != nil {
		return out, err
	}
	data, err := loadSource(ctx, s, reads, true)
	if err != nil {
		return out, err
	}
	out.Scope = s.build.Scope
	out.Build = s.build
	out.Original.Files = len(data.byFile)
	out.Original.Symbols = len(data.symbols)
	out.Original.Occurrences = len(data.occurrences)
	out.Original.Chunks = len(data.chunks)
	for _, file := range data.byFile {
		out.Original.SourceBytes += file.ByteSize
	}

	candidateFiles, excludedFiles := selectCandidateFiles(data, opts)
	refs, refsByFile, excludedRefs := selectTopicReferences(s.build.Scope, data, candidateFiles, opts)
	out.References = refs
	out.ExcludedCandidates += excludedFiles + excludedRefs
	candidates, excluded := buildTopicCandidates(s.build.Scope, data, candidateFiles, refsByFile, opts)
	out.Candidates = candidates
	out.ExcludedCandidates += excluded
	encoded, err := json.Marshal(out.Candidates)
	if err != nil {
		return topic.Navigation{}, d.ErrExecution
	}
	out.StructureBytes = len(encoded)
	if out.StructureBytes > opts.MaxStructureBytes {
		return topic.Navigation{}, d.ErrExecution
	}
	if err := s.recheck(ctx); err != nil {
		return topic.Navigation{}, err
	}
	return out, nil
}

func selectCandidateFiles(data sourceData, opts TopicNavigationOptions) ([]p.ProjectFile, int) {
	files := make([]p.ProjectFile, 0, len(data.byFile))
	for _, file := range data.byFile {
		files = append(files, file)
	}
	scores := topicFileScores(data)
	sort.Slice(files, func(i, j int) bool {
		a, b := scores[files[i].FileID], scores[files[j].FileID]
		if a != b {
			return a > b
		}
		return files[i].Path < files[j].Path
	})
	ordered := make([]p.ProjectFile, 0, len(files))
	seen := map[uint64]bool{}
	for _, file := range files {
		_, kind := topic.ClassifySource(file)
		if (kind == topic.Documentation || kind == topic.Dependency) && !seen[file.FileID] {
			ordered = append(ordered, file)
			seen[file.FileID] = true
		}
	}
	for _, file := range files {
		if !seen[file.FileID] {
			ordered = append(ordered, file)
			seen[file.FileID] = true
		}
	}
	excluded := 0
	if len(ordered) > opts.MaxCandidateFiles {
		excluded = len(ordered) - opts.MaxCandidateFiles
		ordered = ordered[:opts.MaxCandidateFiles]
	}
	return ordered, excluded
}

func selectTopicReferences(scope p.Scope, data sourceData, files []p.ProjectFile, opts TopicNavigationOptions) ([]topic.NavigationReference, map[uint64][]string, int) {
	type scoredChunk struct {
		file  p.ProjectFile
		chunk sourceChunk
		score int
	}
	byFile := map[uint64][]scoredChunk{}
	excluded := 0
	for _, chunk := range data.chunks {
		score := 1
		if chunk.chunk.ParentSymbolID != nil {
			score += 4
		}
		if isEntryPath(chunk.file.Path) {
			score += 4
		}
		if isTestPath(chunk.file.Path) {
			score -= 2
		}
		if len(chunk.raw) > 0 && len(chunk.raw) <= opts.MaxSourceBytes {
			byFile[chunk.file.FileID] = append(byFile[chunk.file.FileID], scoredChunk{chunk.file, chunk, score})
		} else {
			excluded++
		}
	}
	for id := range byFile {
		sort.SliceStable(byFile[id], func(i, j int) bool {
			a, b := byFile[id][i], byFile[id][j]
			if a.score != b.score {
				return a.score > b.score
			}
			if a.chunk.chunk.StartByte != b.chunk.chunk.StartByte {
				return a.chunk.chunk.StartByte < b.chunk.chunk.StartByte
			}
			return a.chunk.chunk.ChunkID < b.chunk.chunk.ChunkID
		})
	}

	out := []topic.NavigationReference{}
	refsByFile := map[uint64][]string{}
	remaining := opts.MaxSourceBytes
	for _, file := range files {
		if len(out) >= opts.MaxReferences {
			excluded += len(byFile[file.FileID])
			continue
		}
		limit := 2
		_, kind := topic.ClassifySource(file)
		if kind == topic.Documentation || kind == topic.Dependency {
			limit = 1
		}
		used := 0
		for _, candidate := range byFile[file.FileID] {
			if used >= limit || len(out) >= opts.MaxReferences {
				excluded++
				continue
			}
			if len(candidate.chunk.raw) > remaining {
				excluded++
				continue
			}
			loc, raw, err := p.LocateChunk(candidate.file, candidate.chunk.chunk)
			if err != nil {
				excluded++
				continue
			}
			refID := fmt.Sprintf("R%02d", len(out)+1)
			status, kind := topicSourceClass(candidate.file)
			ref := topic.NavigationReference{
				RefID: refID,
				SourceRef: topic.SourceRef{
					EvidenceID: d.SourceEvidenceID(scope, loc),
					ChunkID:    candidate.chunk.chunk.ChunkID,
					Status:     status,
					Kind:       kind,
					Location:   loc,
				},
				Content: string(raw),
			}
			out = append(out, ref)
			refsByFile[file.FileID] = append(refsByFile[file.FileID], refID)
			remaining -= len(raw)
			used++
		}
	}
	return out, refsByFile, excluded
}

func buildTopicCandidates(scope p.Scope, data sourceData, files []p.ProjectFile, refsByFile map[uint64][]string, opts TopicNavigationOptions) ([]topic.Candidate, int) {
	symbolsByFile := map[uint64][]p.Symbol{}
	for _, symbol := range data.symbols {
		symbolsByFile[symbol.FileID] = append(symbolsByFile[symbol.FileID], symbol)
	}
	out := []topic.Candidate{}
	excluded := 0
	add := func(candidate topic.Candidate) {
		if len(out) >= opts.MaxCandidates {
			excluded++
			return
		}
		dataBytes, _ := json.Marshal(append(out, candidate))
		if len(dataBytes) > opts.MaxStructureBytes {
			excluded++
			return
		}
		out = append(out, candidate)
	}
	modules := map[string]bool{}
	for _, file := range files {
		modules[path.Dir(file.Path)] = true
	}
	names := make([]string, 0, len(modules))
	for name := range modules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		add(topic.Candidate{CandidateID: navigationCandidateID(scope, topic.CandidateModule, name, "", ""), Kind: topic.CandidateModule, Module: name, Path: name, ReferenceIDs: []string{}})
	}
	for _, file := range files {
		refIDs := refsByFile[file.FileID]
		add(topic.Candidate{CandidateID: navigationCandidateID(scope, topic.CandidateFile, file.Path, "", ""), Kind: topic.CandidateFile, Module: path.Dir(file.Path), Path: file.Path, Relation: fmt.Sprintf("language=%s;parse=%s;symbols=%d", file.Language, file.ParseStatus, countSymbols(symbolsByFile[file.FileID])), ReferenceIDs: refIDs})
		symbols := append([]p.Symbol(nil), symbolsByFile[file.FileID]...)
		sort.SliceStable(symbols, func(i, j int) bool {
			a, b := topicSymbolScore(symbols[i]), topicSymbolScore(symbols[j])
			if a != b {
				return a > b
			}
			if symbols[i].StartByte != symbols[j].StartByte {
				return symbols[i].StartByte < symbols[j].StartByte
			}
			return symbols[i].SymbolID < symbols[j].SymbolID
		})
		used := 0
		for _, symbol := range symbols {
			if symbol.Kind == "package" || symbol.Kind == "import" {
				continue
			}
			if used >= 4 {
				excluded++
				continue
			}
			kind := topic.CandidateFunction
			switch symbol.Kind {
			case "interface":
				kind = topic.CandidateInterface
			case "struct", "type":
				kind = topic.CandidateType
			case "function", "method":
				if isEntrySymbol(symbol) {
					kind = topic.CandidateEntryPoint
				}
			}
			if isExceptionSymbol(symbol) {
				kind = topic.CandidateException
			}
			add(topic.Candidate{
				CandidateID: navigationCandidateID(scope, kind, file.Path, symbol.QualifiedName, fmt.Sprintf("%d:%d", symbol.StartByte, symbol.EndByte)),
				Kind:        kind, Module: path.Dir(file.Path), Path: file.Path,
				QualifiedName: symbol.QualifiedName, Signature: symbol.Signature,
				Relation:     fmt.Sprintf("package=%s;receiver=%s;kind=%s", packageFromQualified(symbol.QualifiedName), symbol.Receiver, symbol.Kind),
				ReferenceIDs: refIDs,
			})
			used++
		}
		for _, symbol := range symbols {
			if symbol.Kind != "import" || used >= 7 {
				continue
			}
			add(topic.Candidate{
				CandidateID: navigationCandidateID(scope, topic.CandidateDependency, file.Path, symbol.QualifiedName, "import"),
				Kind:        topic.CandidateDependency, Module: path.Dir(file.Path), Path: file.Path,
				Declaration: symbol.Signature, Relation: "stored import declaration; declares availability, not use",
				ReferenceIDs: []string{},
			})
			used++
		}
	}
	symbolByID := map[uint64]p.Symbol{}
	for _, symbol := range data.symbols {
		symbolByID[symbol.SymbolID] = symbol
	}
	relationsPerFile := map[uint64]int{}
	for _, occurrence := range data.occurrences {
		if occurrence.TargetSymbolID == nil || relationsPerFile[occurrence.FileID] >= 2 || len(refsByFile[occurrence.FileID]) == 0 {
			continue
		}
		target, ok := symbolByID[*occurrence.TargetSymbolID]
		if !ok {
			continue
		}
		sourceName := ""
		if occurrence.SourceSymbolID != nil {
			sourceName = symbolByID[*occurrence.SourceSymbolID].ShortName
		}
		add(topic.Candidate{
			CandidateID: navigationCandidateID(scope, topic.CandidateRelation, data.byFile[occurrence.FileID].Path, target.QualifiedName, fmt.Sprintf("%d:%d", occurrence.StartByte, occurrence.EndByte)),
			Kind:        topic.CandidateRelation, Module: path.Dir(data.byFile[occurrence.FileID].Path),
			Path: data.byFile[occurrence.FileID].Path, QualifiedName: target.QualifiedName,
			Declaration:  occurrence.TargetText,
			Relation:     fmt.Sprintf("%s -> %s (%s, occurrence)", sourceName, target.ShortName, occurrence.Resolution),
			ReferenceIDs: refsByFile[occurrence.FileID],
		})
		relationsPerFile[occurrence.FileID]++
	}
	// go.mod is intentionally represented as declaration candidates only. A
	// dependency is not promoted to observed merely because it occurs there.
	for _, file := range files {
		_, kind := topic.ClassifySource(file)
		if kind != topic.Dependency {
			continue
		}
		for _, line := range dependencyLines(file.RawContent, 12) {
			add(topic.Candidate{
				CandidateID: navigationCandidateID(scope, topic.CandidateDependency, file.Path, line, "declared"),
				Kind:        topic.CandidateDependency, Module: path.Dir(file.Path), Path: file.Path,
				Declaration: line, Relation: "dependency declaration; not proof of use",
				ReferenceIDs: refsByFile[file.FileID],
			})
		}
	}
	return out, excluded
}

func topicFileScores(data sourceData) map[uint64]int {
	scores := map[uint64]int{}
	for id, file := range data.byFile {
		score := len(file.RawContent) / (8 * 1024)
		if file.ParseStatus == p.ParseParsed {
			score += 8
		}
		if isEntryPath(file.Path) {
			score += 20
		}
		if _, kind := topic.ClassifySource(file); kind == topic.Documentation || kind == topic.Dependency {
			score += 12
		}
		if isTestPath(file.Path) {
			score -= 8
		}
		for _, word := range []string{"agent", "handler", "service", "server", "engine", "repository", "worker", "rag", "retrieval", "persistence", "concurrency", "session"} {
			if strings.Contains(strings.ToLower(file.Path), word) {
				score += 4
			}
		}
		scores[id] = score
	}
	for _, symbol := range data.symbols {
		if symbol.Kind == "package" {
			continue
		}
		scores[symbol.FileID]++
		if isExceptionSymbol(symbol) {
			scores[symbol.FileID] += 3
		}
	}
	return scores
}

func topicSymbolScore(symbol p.Symbol) int {
	score := 0
	switch symbol.Kind {
	case "interface":
		score += 15
	case "struct":
		score += 10
	case "type":
		score += 8
	case "function":
		score += 7
	case "method":
		score += 6
	case "interface_method":
		score += 5
	case "constant", "variable":
		score += 1
	}
	if isExported(symbol.ShortName) {
		score += 5
	}
	if isExceptionSymbol(symbol) {
		score += 8
	}
	if isEntrySymbol(symbol) {
		score += 12
	}
	return score
}

func isEntrySymbol(symbol p.Symbol) bool {
	name := strings.ToLower(symbol.ShortName)
	if name == "main" || name == "run" || name == "start" || name == "serve" {
		return true
	}
	for _, word := range []string{"handle", "start", "run", "serve", "open", "close", "submit", "execute", "generate"} {
		if strings.HasPrefix(name, word) {
			return true
		}
	}
	return false
}

func isExceptionSymbol(symbol p.Symbol) bool {
	name := strings.ToLower(symbol.ShortName + " " + symbol.Signature)
	for _, word := range []string{"error", "err", "fail", "retry", "rollback", "recover", "panic", "close", "cancel", "timeout"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

func isExported(name string) bool {
	for _, r := range name {
		return r >= 'A' && r <= 'Z'
	}
	return false
}

func isEntryPath(value string) bool {
	base := strings.ToLower(path.Base(value))
	return base == "main.go" || base == "server.go" || base == "engine.go" || strings.Contains(base, "service") || strings.Contains(base, "handler")
}

func isTestPath(value string) bool {
	return strings.HasSuffix(strings.ToLower(value), "_test.go") || strings.Contains(strings.ToLower(value), "/testdata/")
}

func topicSourceClass(file p.ProjectFile) (topic.SourceStatus, topic.SourceKind) {
	return topic.ClassifySource(file)
}

func navigationCandidateID(scope p.Scope, kind topic.CandidateKind, file, qualified, span string) string {
	data, _ := json.Marshal(struct {
		Protocol              string
		Scope                 p.Scope
		Kind                  topic.CandidateKind
		File, Qualified, Span string
	}{topic.NavigationProtocol, scope, kind, file, qualified, span})
	return string(p.HashBytes(data))
}

func packageFromQualified(value string) string {
	parts := strings.Split(value, "|")
	if len(parts) > 1 {
		return parts[1]
	}
	return ""
}

func dependencyLines(raw []byte, max int) []string {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	out := []string{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "require ") || strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "\"") && strings.Contains(line, " v") {
			out = append(out, line)
			if len(out) == max {
				break
			}
		}
	}
	return out
}

func countSymbols(values []p.Symbol) int {
	count := 0
	for _, value := range values {
		if value.Kind != "package" && value.Kind != "import" {
			count++
		}
	}
	return count
}
