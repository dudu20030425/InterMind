package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

var codeHint = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+\b|\b[A-Za-z_][a-zA-Z0-9_]*[a-z][A-Z][A-Za-z0-9_]*\b`)

func symbolHints(q d.CodeSearchRequest) []d.SymbolHint {
	if len(q.Symbols) > 0 {
		return append([]d.SymbolHint(nil), q.Symbols...)
	}
	out := []d.SymbolHint{}
	seen := map[string]bool{}
	for _, text := range codeHint.FindAllString(q.SemanticQuery, -1) {
		if seen[text] {
			continue
		}
		seen[text] = true
		pieces := strings.Split(text, ".")
		hint := d.SymbolHint{ShortName: pieces[len(pieces)-1]}
		if len(pieces) > 1 {
			hint.Receiver = strings.Join(pieces[:len(pieces)-1], ".")
		}
		out = append(out, hint)
		if len(out) == 17 {
			break
		}
	}
	return out
}
func symbolGrade(sym p.Symbol, file p.ProjectFile, h d.SymbolHint) int {
	if h.QualifiedName != "" && sym.QualifiedName != h.QualifiedName {
		return 0
	}
	if h.ShortName != "" && sym.ShortName != h.ShortName {
		return 0
	}
	if h.Receiver != "" && sym.Receiver != h.Receiver {
		return 0
	}
	pkg, _ := symbolPackage(sym)
	if h.Package != "" && pkg != h.Package && !strings.HasSuffix(pkg, ":"+h.Package) {
		return 0
	}
	if h.File != "" && file.Path != h.File && !strings.HasSuffix(file.Path, "/"+h.File) {
		return 0
	}
	if h.QualifiedName != "" {
		return 4
	}
	if h.Receiver != "" {
		return 3
	}
	if h.Package != "" || h.File != "" {
		return 2
	}
	return 1
}
func overlap(a, b p.ByteSpan) bool { return a.StartByte < b.EndByte && b.StartByte < a.EndByte }

type SymbolRetriever struct{ sourceRetriever }

func NewSymbolRetriever(b *Boundary, timeout time.Duration) (*SymbolRetriever, error) {
	base, e := newSourceRetriever(b, timeout)
	if e != nil {
		return nil, e
	}
	return &SymbolRetriever{base}, nil
}
func (r *SymbolRetriever) Retrieve(ctx context.Context, s Snapshot, q d.CodeSearchRequest) (out SourceResult, err error) {
	start := time.Now()
	out.Metrics = SourceMetrics{LogicalCalls: 1, RepositoryReads: map[string]int{}}
	defer func() { finishSource(&out, err, start) }()
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	s, reads, e := r.prepare(ctx, s, q, &out.Metrics)
	if e != nil {
		err = e
		return
	}
	if q.Budget.SymbolHits == 0 {
		out.Skipped = true
		out.Metrics.Reason = "symbol_disabled"
		return
	}
	out.Hints = symbolHints(q)
	if len(out.Hints) > 16 {
		err = d.ErrRequest
		return
	}
	if len(out.Hints) == 0 {
		out.Skipped = true
		out.Metrics.Reason = "no_symbol_hints"
		return
	}
	phase := time.Now()
	data, e := loadSource(ctx, s, reads, true)
	out.Metrics.ReadTime = time.Since(phase)
	if e != nil {
		err = e
		return
	}
	phase = time.Now()
	type hit struct {
		c                 sourceChunk
		grade, definition int
		matches           []d.SourceMatch
	}
	byChunk := map[string]*hit{}
	matched := map[uint64]int{}
	add := func(c sourceChunk, grade, definition int, reason d.SourceMatch) {
		h := byChunk[c.chunk.ChunkID]
		if h == nil {
			h = &hit{c: c}
			byChunk[c.chunk.ChunkID] = h
		}
		h.grade = max(h.grade, grade)
		h.definition = max(h.definition, definition)
		h.matches = append(h.matches, reason)
	}
	byFile := map[uint64][]sourceChunk{}
	for _, c := range data.chunks {
		byFile[c.chunk.FileID] = append(byFile[c.chunk.FileID], c)
		out.Metrics.ScannedChunks++
		out.Metrics.ScannedBytes += len(c.raw)
	}
	for _, sym := range data.symbols {
		if err = ctx.Err(); err != nil {
			return
		}
		out.Metrics.ScannedSymbols++
		grade := 0
		for _, h := range out.Hints {
			grade = max(grade, symbolGrade(sym, data.byFile[sym.FileID], h))
		}
		if grade == 0 {
			continue
		}
		matched[sym.SymbolID] = grade
		count := 0
		for _, c := range byFile[sym.FileID] {
			if !overlap(c.chunk.ByteSpan, sym.ByteSpan) {
				continue
			}
			add(c, grade, 1, d.SourceMatch{Kind: "definition_overlap", Term: sym.QualifiedName, SymbolID: sym.SymbolID})
			count++
			if count == 2 {
				break
			}
		}
	}
	references := false
	for _, role := range q.RequiredEvidence {
		references = references || role == d.Call
	}
	for _, word := range []string{"调用", "引用", "reference", "call site"} {
		references = references || strings.Contains(q.SemanticQuery, word)
	}
	if references {
		for _, o := range data.occurrences {
			if err = ctx.Err(); err != nil {
				return
			}
			out.Metrics.ScannedOccurrences++
			if o.TargetSymbolID == nil {
				continue
			}
			grade := matched[*o.TargetSymbolID]
			if grade == 0 {
				continue
			}
			for _, c := range byFile[o.FileID] {
				if overlap(c.chunk.ByteSpan, o.ByteSpan) {
					copy := o
					add(c, grade, 0, d.SourceMatch{Kind: "direct_" + string(o.Resolution), Term: o.TargetText, SymbolID: *o.TargetSymbolID, Occurrence: &copy})
				}
			}
		}
	}
	hits := []*hit{}
	for _, h := range byChunk {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.grade != b.grade {
			return a.grade > b.grade
		}
		if a.definition != b.definition {
			return a.definition > b.definition
		}
		return a.c.chunk.ChunkID < b.c.chunk.ChunkID
	})
	out.Metrics.Candidates = len(hits)
	for _, h := range hits[:min(len(hits), q.Budget.SymbolHits)] {
		candidate, e := sourceCandidate(s, h.c, "symbol")
		if e != nil {
			err = e
			return
		}
		candidate.SymbolGrade = h.grade
		candidate.ChannelRank = len(out.Candidates) + 1
		sort.Slice(h.matches, func(i, j int) bool {
			a, b := h.matches[i], h.matches[j]
			return fmt.Sprint(a.SymbolID, a.Kind, a.Term) < fmt.Sprint(b.SymbolID, b.Kind, b.Term)
		})
		candidate.Matches = h.matches
		out.Candidates = append(out.Candidates, candidate)
	}
	out.Metrics.ScanTime = time.Since(phase)
	err = s.recheck(ctx)
	return
}
