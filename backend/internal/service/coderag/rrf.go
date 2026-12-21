package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"sort"
)

const RRFK = 60
const RRFVectorWeight, RRFKeywordWeight, RRFSymbolWeight = 1, 1, 1

// RankRRF operates only on the verified union, without reads or new retrieval.
// Fixed V/K/S addition produces the display score. Exact integer fractions
// compare mathematical scores, so permuted equal ranks cannot drift by an ULP.
// At most three denominators <=72: comparison products fit comfortably in int64.
func RankRRF(in []d.HybridCandidate) ([]d.HybridCandidate, error) {
	if len(in) > 32 {
		return nil, d.ErrIntegrity
	}
	out := append([]d.HybridCandidate(nil), in...)
	seen := map[string]bool{}
	for i := range out {
		c := &out[i]
		if c.Scope != out[0].Scope || c.BuildID != out[0].BuildID || c.ManifestHash != out[0].ManifestHash {
			return nil, d.ErrIntegrity
		}
		if seen[c.ChunkID] {
			return nil, d.ErrIntegrity
		}
		seen[c.ChunkID] = true
		ranks := [3]int{}
		if c.Vector != nil {
			ranks[0] = c.Vector.Rank
		}
		if c.Keyword != nil {
			ranks[1] = c.Keyword.Rank
		}
		if c.Symbol != nil {
			ranks[2] = c.Symbol.Rank
		}
		c.Contributions = d.RRFContributions{}
		c.RRFScore, c.RRFNumerator, c.RRFDenominator = 0, 0, 1
		c.SeedRank, c.SelectionReason = 0, ""
		count := 0
		values := [3]float64{}
		for lane, rank := range ranks {
			if rank == 0 {
				if lane == 0 && c.Vector != nil || lane == 1 && c.Keyword != nil || lane == 2 && c.Symbol != nil {
					return nil, d.ErrIntegrity
				}
				continue
			}
			if rank < 1 || rank > [3]int{12, 12, 8}[lane] {
				return nil, d.ErrIntegrity
			}
			count++
			den := int64(RRFK + rank)
			weight := int64([3]int{RRFVectorWeight, RRFKeywordWeight, RRFSymbolWeight}[lane])
			values[lane] = float64(weight) / float64(den)
			c.RRFScore += values[lane]
			c.RRFNumerator = c.RRFNumerator*den + weight*c.RRFDenominator
			c.RRFDenominator *= den
		}
		if count == 0 {
			return nil, d.ErrIntegrity
		}
		c.Contributions = d.RRFContributions{Vector: values[0], Keyword: values[1], Symbol: values[2]}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		left, right := a.RRFNumerator*b.RRFDenominator, b.RRFNumerator*a.RRFDenominator
		if left != right {
			return left > right
		}
		if a.ExactTarget != b.ExactTarget {
			return a.ExactTarget
		}
		return a.ChunkID < b.ChunkID
	})
	for i := range out {
		out[i].RRFRank = i + 1
	}
	return out, nil
}

// SelectSeeds reserves at most min(2, budget) exact qualified definitions inside
// the budget. Returned order is still RRF order; scores/ranks are never rewritten.
func SelectSeeds(ranked []d.HybridCandidate, budget int) ([]d.HybridCandidate, error) {
	if budget < 0 || budget > d.DefaultSearchBudget().Seeds {
		return nil, d.ErrRequest
	}
	for i, c := range ranked {
		if c.RRFRank != i+1 {
			return nil, d.ErrIntegrity
		}
	}
	if budget == 0 {
		return nil, nil
	}
	protected := map[string]bool{}
	for _, c := range ranked {
		if c.ExactTarget && len(protected) < min(2, budget) {
			protected[c.ChunkID] = true
		}
	}
	selected := map[string]string{}
	for _, c := range ranked[:min(budget, len(ranked))] {
		selected[c.ChunkID] = "rrf_top_k"
	}
	for _, c := range ranked {
		if !protected[c.ChunkID] {
			continue
		}
		if _, ok := selected[c.ChunkID]; ok {
			selected[c.ChunkID] = "rrf_top_k_exact_target"
			continue
		}
		for i := min(budget, len(ranked)) - 1; i >= 0; i-- {
			victim := ranked[i].ChunkID
			if !protected[victim] {
				if _, ok := selected[victim]; ok {
					delete(selected, victim)
					break
				}
			}
		}
		selected[c.ChunkID] = "exact_qualified_definition_reserved"
	}
	out := []d.HybridCandidate{}
	for _, c := range ranked {
		if reason, ok := selected[c.ChunkID]; ok {
			c.SeedRank = len(out) + 1
			c.SelectionReason = reason
			out = append(out, c)
		}
	}
	return out, nil
}
