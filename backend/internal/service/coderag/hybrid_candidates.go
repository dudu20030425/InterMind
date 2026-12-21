package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

func validHybridSource(s Snapshot, id string, loc p.SourceLocation, raw []byte) bool {
	return id != "" && loc.VersionID == s.build.Scope.VersionID && loc.FileID > 0 && loc.Path != "" && loc.FileHash.Valid() && loc.StartByte < loc.EndByte && loc.EndByte-loc.StartByte == uint64(len(raw)) && len(raw) <= 4096 && utf8.Valid(raw) && loc.StartLine > 0 && loc.EndLine >= loc.StartLine && loc.ContentHash == p.HashBytes(raw) && id == p.ChunkIdentity(s.build.Scope, loc.Path, loc.ByteSpan, loc.ContentHash, s.build.SplitterProfile)
}
func hasDefinition(matches []d.SourceMatch) bool {
	for _, m := range matches {
		if m.Kind == "definition_overlap" {
			return true
		}
	}
	return false
}
func validateLane(s Snapshot, q d.CodeSearchRequest, i int, r laneResult) error {
	seen := map[string]bool{}
	if i == 0 {
		hits := r.vector.Candidates.Hits
		if len(hits) > q.Budget.VectorHits || !validLaneStatus(r.vector.Candidates.Status, r.vector.Skipped, len(hits)) {
			return d.ErrIntegrity
		}
		for n, c := range hits {
			if seen[c.ChunkID] || !validHybridSource(s, c.ChunkID, c.Location, c.Source) || c.VectorID != p.VectorIdentity(s.build.BuildID, c.ChunkID) || math.IsNaN(float64(c.Score)) || math.IsInf(float64(c.Score), 0) || c.Score < -1 || c.Score > 1 || n > 0 && hits[n-1].Score < c.Score {
				return d.ErrIntegrity
			}
			seen[c.ChunkID] = true
		}
		return nil
	}
	hits := r.source.Candidates
	maxHits := q.Budget.KeywordHits
	channel := "keyword"
	if i == 2 {
		maxHits = q.Budget.SymbolHits
		channel = "symbol"
	}
	if len(hits) > maxHits || !validLaneStatus(r.source.Status, r.source.Skipped, len(hits)) {
		return d.ErrIntegrity
	}
	for n, c := range hits {
		if seen[c.ChunkID] || c.Scope != s.build.Scope || c.Channel != channel || c.ChannelRank != n+1 || !validHybridSource(s, c.ChunkID, c.Location, c.Source) {
			return d.ErrIntegrity
		}
		seen[c.ChunkID] = true
		if i == 1 {
			if c.KeywordScore == nil || math.IsNaN(*c.KeywordScore) || math.IsInf(*c.KeywordScore, 0) || *c.KeywordScore <= 0 {
				return d.ErrIntegrity
			}
			if n > 0 {
				prev := hits[n-1]
				if *prev.KeywordScore < *c.KeywordScore || *prev.KeywordScore == *c.KeywordScore && prev.ChunkID >= c.ChunkID {
					return d.ErrIntegrity
				}
			}
		} else {
			if c.SymbolGrade < 1 || c.SymbolGrade > 4 {
				return d.ErrIntegrity
			}
			if n > 0 {
				prev := hits[n-1]
				pd, cd := hasDefinition(prev.Matches), hasDefinition(c.Matches)
				if prev.SymbolGrade < c.SymbolGrade || prev.SymbolGrade == c.SymbolGrade && (!pd && cd || pd == cd && prev.ChunkID >= c.ChunkID) {
					return d.ErrIntegrity
				}
			}
		}
	}
	return nil
}
func validLaneStatus(status d.Status, skipped bool, n int) bool {
	if skipped {
		return status == "" && n == 0
	}
	return n == 0 && status == d.NoMatch || n > 0 && status == d.Found
}

// Only a persisted definition_overlap reason can reserve a seed. Reconstruct the
// canonical qualified identity to reuse symbolGrade's complete hint constraints.
// A grade accumulated from another definition/reference never qualifies this one.
func exactDefinition(s Snapshot, c d.SourceCandidate, q d.CodeSearchRequest) bool {
	for _, m := range c.Matches {
		if m.Kind != "definition_overlap" || m.SymbolID == 0 || m.Occurrence != nil {
			continue
		}
		parts := strings.Split(m.Term, "|")
		n := len(parts)
		if n < 6 {
			continue
		}
		start, e := strconv.ParseUint(parts[n-1], 10, 64)
		if e != nil {
			continue
		}
		sym := p.Symbol{VersionID: s.build.Scope.VersionID, QualifiedName: m.Term, Receiver: parts[n-4], Kind: parts[n-3], ShortName: parts[n-2], ByteSpan: p.ByteSpan{StartByte: start}}
		if _, ok := symbolPackage(sym); !ok {
			continue
		}
		for _, h := range q.Symbols {
			if h.QualifiedName != "" && symbolGrade(sym, p.ProjectFile{Path: c.Location.Path}, h) == 4 {
				return true
			}
		}
	}
	return false
}
func mergeLanes(s Snapshot, q d.CodeSearchRequest, results [3]laneResult, lanes [3]HybridLane, metrics *HybridMetrics) ([]d.HybridCandidate, error) {
	out := []d.HybridCandidate{}
	byID := map[string]int{}
	add := func(id string, loc p.SourceLocation, raw []byte) (int, error) {
		metrics.BeforeDedup++
		if n, ok := byID[id]; ok {
			if out[n].Location != loc || !bytes.Equal(out[n].Source, raw) {
				return 0, d.ErrIntegrity
			}
			return n, nil
		}
		byID[id] = len(out)
		out = append(out, d.HybridCandidate{ChunkID: id, Scope: s.build.Scope, BuildID: s.build.BuildID, ManifestHash: s.build.ManifestHash, Location: loc, Source: raw})
		return len(out) - 1, nil
	}
	for i, r := range results {
		if !lanes[i].Started || r.err != nil {
			continue
		}
		if i == 0 {
			for rank, c := range r.vector.Candidates.Hits {
				n, e := add(c.ChunkID, c.Location, c.Source)
				if e != nil {
					return nil, e
				}
				out[n].Vector = &d.VectorVote{Rank: rank + 1, VectorID: c.VectorID, Cosine: c.Score}
			}
			continue
		}
		for _, c := range r.source.Candidates {
			n, e := add(c.ChunkID, c.Location, c.Source)
			if e != nil {
				return nil, e
			}
			if i == 1 {
				out[n].Keyword = &d.KeywordVote{Rank: c.ChannelRank, Score: *c.KeywordScore, Matches: c.Matches}
			} else {
				out[n].Symbol = &d.SymbolVote{Rank: c.ChannelRank, Grade: c.SymbolGrade, Matches: c.Matches}
				out[n].ExactTarget = exactDefinition(s, c, q)
			}
		}
	}
	metrics.AfterDedup = len(out)
	return out, nil
}
