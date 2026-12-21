package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"slices"
	"sort"
)

type evidenceSpan struct {
	file uint64
	p.ByteSpan
}

func spanOf(e d.CodeEvidence) evidenceSpan {
	return evidenceSpan{e.Location.FileID, e.Location.ByteSpan}
}

type evidenceStructure struct {
	sourceData
	symbolsByID                           map[uint64]p.Symbol
	definitions                           map[uint64][]p.Symbol
	incoming, outgoing, occurrencesByFile map[uint64][]p.Occurrence
	chunksByFile                          map[uint64][]sourceChunk
	chunkBySpan                           map[evidenceSpan]sourceChunk
	lines                                 map[uint64]p.LineIndex
}

func indexEvidenceStructure(ctx context.Context, data sourceData, m *EvidenceMetrics) (evidenceStructure, error) {
	x := evidenceStructure{sourceData: data, symbolsByID: map[uint64]p.Symbol{}, definitions: map[uint64][]p.Symbol{},
		incoming: map[uint64][]p.Occurrence{}, outgoing: map[uint64][]p.Occurrence{}, occurrencesByFile: map[uint64][]p.Occurrence{},
		chunksByFile: map[uint64][]sourceChunk{}, chunkBySpan: map[evidenceSpan]sourceChunk{}, lines: map[uint64]p.LineIndex{}}
	for _, c := range data.chunks {
		x.chunksByFile[c.chunk.FileID] = append(x.chunksByFile[c.chunk.FileID], c)
		x.chunkBySpan[evidenceSpan{c.chunk.FileID, c.chunk.ByteSpan}] = c
	}
	for _, sym := range data.symbols {
		if err := ctx.Err(); err != nil {
			return x, err
		}
		m.ScannedSymbols++
		x.symbolsByID[sym.SymbolID] = sym
		x.definitions[sym.FileID] = append(x.definitions[sym.FileID], sym)
	}
	for _, o := range data.occurrences {
		if err := ctx.Err(); err != nil {
			return x, err
		}
		m.ScannedOccurrences++
		if o.SourceSymbolID != nil && !covers(x.symbolsByID[*o.SourceSymbolID].ByteSpan, o.ByteSpan) {
			return x, d.ErrIntegrity
		}
		x.occurrencesByFile[o.FileID] = append(x.occurrencesByFile[o.FileID], o)
		to, from := idOf(o.TargetSymbolID), idOf(o.SourceSymbolID)
		if to != 0 && from != to && o.Resolution != p.Unresolved {
			x.incoming[to] = append(x.incoming[to], o)
			x.outgoing[from] = append(x.outgoing[from], o)
		}
	}
	return x, ctx.Err()
}

func (x evidenceStructure) locate(span evidenceSpan) (p.SourceLocation, []byte, error) {
	file := x.byFile[span.file]
	index, ok := x.lines[span.file]
	if !ok {
		index = p.NewLineIndex(file.RawContent)
		x.lines[span.file] = index
	}
	return index.LocateVerifiedSpan(file, span.ByteSpan)
}

func makeTargets(q d.CodeSearchRequest, symbols []p.Symbol, files map[uint64]p.ProjectFile) []d.EvidenceTarget {
	var targets []d.EvidenceTarget
	for _, hint := range q.Symbols {
		target := d.EvidenceTarget{Hint: hint, State: "not_identified"}
		for _, sym := range symbols {
			if symbolGrade(sym, files[sym.FileID], hint) == 0 {
				continue
			}
			if target.SymbolID != 0 {
				target.SymbolID, target.State = 0, "ambiguous"
				break
			}
			target.SymbolID, target.State = sym.SymbolID, "not_covered"
		}
		targets = append(targets, target)
	}
	return targets
}

func (x evidenceStructure) anchors(seed d.HybridCandidate, c p.Chunk, explicit map[uint64]bool, hints []d.SymbolHint) []uint64 {
	matched := map[uint64]bool{}
	if seed.Symbol != nil {
		for _, match := range seed.Symbol.Matches {
			if match.Kind == "definition_overlap" && x.symbolsByID[match.SymbolID].QualifiedName == match.Term {
				matched[match.SymbolID] = true
			}
		}
	}
	type anchor struct {
		id       uint64
		priority int
		width    uint64
	}
	var options []anchor
	for _, sym := range x.definitions[c.FileID] {
		if sym.Kind == "import" || sym.Kind == "package" || !overlap(sym.ByteSpan, c.ByteSpan) {
			continue
		}
		priority := 0
		if sym.SymbolID == idOf(c.ParentSymbolID) {
			priority = 2
		}
		for _, hint := range hints {
			if symbolGrade(sym, x.byFile[sym.FileID], hint) >= 2 {
				priority = max(priority, 3)
			}
		}
		if matched[sym.SymbolID] {
			priority = 4
		}
		if explicit[sym.SymbolID] {
			priority = 5
		}
		if priority == 0 && sym.Kind != "function" && sym.Kind != "method" {
			continue
		}
		width := min(sym.EndByte, c.EndByte) - max(sym.StartByte, c.StartByte)
		options = append(options, anchor{sym.SymbolID, priority, width})
	}
	sort.Slice(options, func(i, j int) bool {
		a, b := options[i], options[j]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		if a.width != b.width {
			return a.width > b.width
		}
		return a.id < b.id
	})
	var ids []uint64
	for _, a := range options {
		if len(ids) == 2 || len(ids) > 0 && a.priority < 4 {
			break
		}
		ids = append(ids, a.id)
	}
	return ids
}

func (x evidenceStructure) sourceSpan(file uint64, span p.ByteSpan, definition bool) evidenceSpan {
	if definition && span.EndByte-span.StartByte <= maxParentBytes {
		return evidenceSpan{file, span}
	}
	chunks := x.chunksByFile[file]
	i := sort.Search(len(chunks), func(i int) bool { return chunks[i].chunk.EndByte > span.StartByte })
	if i < len(chunks) {
		c := chunks[i].chunk
		if c.StartByte <= span.StartByte && (definition || covers(c.ByteSpan, span)) {
			return evidenceSpan{file, c.ByteSpan}
		}
	}
	// A reference can straddle chunk boundaries. The persisted reference still
	// identifies a continuous span. Long definitions require an actual chunk.
	if definition {
		return evidenceSpan{}
	}
	return evidenceSpan{file, span}
}

type expansionProposal struct {
	span                               evidenceSpan
	parents                            []d.EvidenceParent
	relations                          []d.EvidenceRelation
	explicit, exact, preferred, parent bool
}

func (x evidenceStructure) proposals(ctx context.Context, seed d.HybridCandidate, anchorIDs []uint64, q d.CodeSearchRequest, explicit map[uint64]bool) ([]*expansionProposal, error) {
	proposals := map[evidenceSpan]*expansionProposal{}
	seedSpan := evidenceSpan{seed.Location.FileID, seed.Location.ByteSpan}
	get := func(span evidenceSpan) *expansionProposal {
		if span.file == 0 {
			return nil
		}
		if proposals[span] == nil {
			proposals[span] = &expansionProposal{span: span}
		}
		return proposals[span]
	}
	wantCall := slices.Contains(q.RequiredEvidence, d.Call)
	wantImplementation := slices.Contains(q.RequiredEvidence, d.Implementation)
	wantDefinition := slices.Contains(q.RequiredEvidence, d.Definition)
	type relationKey struct {
		direction                    d.EvidenceOrigin
		anchor, file, source, target uint64
		span                         p.ByteSpan
		kind                         string
		resolution                   p.Resolution
	}
	seen := map[relationKey]bool{}
	add := func(direction d.EvidenceOrigin, anchor uint64, o p.Occurrence) {
		target, source := idOf(o.TargetSymbolID), idOf(o.SourceSymbolID)
		if target == 0 || target == source || o.Resolution == p.Unresolved {
			return
		}
		key := relationKey{direction, anchor, o.FileID, source, target, o.ByteSpan, o.Kind, o.Resolution}
		if seen[key] {
			return
		}
		seen[key] = true
		var span evidenceSpan
		preferForward := false
		if direction == d.ForwardSource {
			sym := x.symbolsByID[target]
			concrete := sym.Kind == "function" || sym.Kind == "method"
			preferForward = wantDefinition || concrete && (wantImplementation || q.Purpose == d.Question)
			span = x.sourceSpan(sym.FileID, sym.ByteSpan, true)
		} else {
			span = x.sourceSpan(o.FileID, o.ByteSpan, false)
			if caller := x.symbolsByID[source]; caller.SymbolID != 0 &&
				caller.EndByte-caller.StartByte <= uint64(min(maxParentBytes, q.Budget.SourceBytes)) {
				span = evidenceSpan{caller.FileID, caller.ByteSpan}
			}
		}
		if span.file == seedSpan.file && covers(seedSpan.ByteSpan, span.ByteSpan) {
			span = seedSpan
		}
		proposal := get(span)
		if proposal == nil {
			return
		}
		exact := o.Resolution == p.Exact
		proposal.explicit = proposal.explicit || exact && explicit[target] && (direction == d.ForwardSource || o.Kind == "call" && (wantCall || q.Purpose == d.Verification))
		proposal.exact = proposal.exact || exact
		proposal.preferred = proposal.preferred || exact && (direction == d.ReverseSource && o.Kind == "call" && (wantCall || q.Purpose == d.Verification) ||
			preferForward)
		proposal.relations = append(proposal.relations, d.EvidenceRelation{Direction: direction, SeedChunkID: seed.ChunkID, AnchorSymbolID: anchor, Occurrence: o})
	}
	for _, id := range anchorIDs {
		sym := x.symbolsByID[id]
		if sym.EndByte-sym.StartByte <= uint64(min(maxParentBytes, q.Budget.SourceBytes)) && overlap(sym.ByteSpan, seedSpan.ByteSpan) && !covers(seedSpan.ByteSpan, sym.ByteSpan) {
			if proposal := get(evidenceSpan{sym.FileID, sym.ByteSpan}); proposal != nil {
				proposal.parent, proposal.exact = true, true
				proposal.explicit = proposal.explicit || explicit[id]
				proposal.preferred = proposal.preferred || wantImplementation || wantDefinition || q.Purpose == d.Question
				proposal.parents = append(proposal.parents, d.EvidenceParent{SeedChunkID: seed.ChunkID, SymbolID: id})
			}
		}
		for _, o := range x.outgoing[id] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			add(d.ForwardSource, id, o)
		}
		for _, o := range x.incoming[id] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			add(d.ReverseSource, id, o)
		}
	}
	matchedOccurrences := map[uint64]bool{}
	if seed.Symbol != nil {
		for _, match := range seed.Symbol.Matches {
			if match.Occurrence != nil {
				matchedOccurrences[match.Occurrence.OccurrenceID] = true
			}
		}
	}
	// In a multi-declaration chunk, consider occurrences in the chosen
	// functions and reference matches that directly identify the target.
	for _, o := range x.occurrencesByFile[seedSpan.file] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		source := idOf(o.SourceSymbolID)
		if overlap(o.ByteSpan, seedSpan.ByteSpan) && (len(anchorIDs) == 0 || source == 0 || slices.Contains(anchorIDs, source) || matchedOccurrences[o.OccurrenceID] || explicit[idOf(o.TargetSymbolID)]) {
			add(d.ForwardSource, idOf(o.SourceSymbolID), o)
		}
	}
	ranked := make([]*expansionProposal, 0, len(proposals))
	for _, proposal := range proposals {
		ranked = append(ranked, proposal)
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.explicit != b.explicit {
			return a.explicit
		}
		if a.exact != b.exact {
			return a.exact
		}
		if a.preferred != b.preferred {
			return a.preferred
		}
		if a.parent != b.parent {
			return a.parent
		}
		aw, bw := a.span.EndByte-a.span.StartByte, b.span.EndByte-b.span.StartByte
		if aw != bw {
			return aw < bw
		}
		if a.span.file != b.span.file {
			return a.span.file < b.span.file
		}
		return a.span.StartByte < b.span.StartByte
	})
	return ranked, ctx.Err()
}

func assembleCandidates(ctx context.Context, scope p.Scope, data sourceData, seeds []d.HybridCandidate, q d.CodeSearchRequest, m *EvidenceMetrics) ([]*evidenceCandidate, []d.EvidenceTarget, error) {
	x, err := indexEvidenceStructure(ctx, data, m)
	if err != nil {
		return nil, nil, err
	}
	targets := makeTargets(q, data.symbols, data.byFile)
	explicit := map[uint64]bool{}
	for _, target := range targets {
		if target.SymbolID != 0 {
			explicit[target.SymbolID] = true
		}
	}
	out := seedCandidates(seeds)
	bySpan := map[evidenceSpan]*evidenceCandidate{}
	hints := symbolHints(q)
	seedAnchors := make([][]uint64, len(seeds))
	for i, seed := range seeds {
		c := out[i]
		span := spanOf(c.evidence)
		chunk := x.chunkBySpan[span]
		loc, raw, err := x.locate(span)
		if err != nil || chunk.chunk.ChunkID != seed.ChunkID || loc != seed.Location || !bytes.Equal(raw, seed.Source) {
			return nil, nil, d.ErrIntegrity
		}
		bySpan[span] = c
		seedAnchors[i] = x.anchors(seed, chunk.chunk, explicit, hints)
		for _, id := range seedAnchors[i] {
			c.related[id] = true
		}
	}
	expanded := 0
	for i, seed := range seeds {
		if q.Budget.Expanded == 0 {
			break
		}
		proposals, err := x.proposals(ctx, seed, seedAnchors[i], q, explicit)
		if err != nil {
			return nil, nil, err
		}
		assigned := 0
		for _, proposal := range proposals {
			span := proposal.span
			c := bySpan[span]
			initialSeed := c != nil && slices.Contains(c.evidence.Origins, d.SeedSource)
			if !initialSeed && assigned == maxEvidencePerSeed {
				m.PerSeedLimited++
				continue
			}
			if c == nil && expanded == q.Budget.Expanded {
				m.GlobalExpansionLimited++
				continue
			}
			if c == nil {
				loc, raw, err := x.locate(span)
				if err != nil {
					return nil, nil, d.ErrIntegrity
				}
				c = &evidenceCandidate{evidence: d.CodeEvidence{EvidenceID: d.SourceEvidenceID(scope, loc), Location: loc, Source: string(raw),
					ChunkID: x.chunkBySpan[span].chunk.ChunkID}, related: map[uint64]bool{}, targets: map[uint64]bool{}}
				bySpan[span] = c
				out = append(out, c)
				expanded++
			}
			if !initialSeed {
				assigned++
			}
			// Persist provenance separately from structural roles and direct votes.
			c.evidence.Seeds = appendSeed(c.evidence.Seeds, out[i].evidence.Seeds[0])
			for _, parent := range proposal.parents {
				c.evidence.Origins = addOrigin(c.evidence.Origins, d.ParentSource)
				c.evidence.Parents = append(c.evidence.Parents, parent)
				c.related[parent.SymbolID] = true
			}
			for _, rel := range proposal.relations {
				c.evidence.Origins = addOrigin(c.evidence.Origins, rel.Direction)
				c.evidence.Relations = append(c.evidence.Relations, rel)
				if rel.Direction == d.ForwardSource {
					m.Forward++
					if rel.Occurrence.Resolution == p.Exact {
						c.related[idOf(rel.Occurrence.TargetSymbolID)] = true
					}
				} else {
					m.Reverse++
					if rel.Occurrence.Resolution == p.Exact {
						c.related[idOf(rel.Occurrence.SourceSymbolID)] = true
						c.related[idOf(rel.Occurrence.TargetSymbolID)] = true
					}
				}
			}
		}
	}
	for _, c := range out {
		if len(c.evidence.Parents) > 0 {
			m.ParentReads++
		}
	}
	m.Expanded = expanded
	err = x.identifyRoles(ctx, out, explicit, q.RequiredEvidence)
	return out, targets, err
}

func addOrigin(origins []d.EvidenceOrigin, origin d.EvidenceOrigin) []d.EvidenceOrigin {
	if slices.Contains(origins, origin) {
		return origins
	}
	return append(origins, origin)
}

func appendSeed(seeds []d.EvidenceSeed, seed d.EvidenceSeed) []d.EvidenceSeed {
	for _, s := range seeds {
		if s.ChunkID == seed.ChunkID {
			return seeds
		}
	}
	return append(seeds, seed)
}
