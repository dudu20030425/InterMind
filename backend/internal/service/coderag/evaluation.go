package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"math"
)

// Gold IDs refer to independently annotated source spans, not model rankings.
// Groups are alternative sufficient sets. Roles describe source evidence only.
type EvaluationGold struct {
	Groups   [][]string
	Roles    map[string][]d.EvidenceRole
	Required []d.EvidenceRole
}
type RankedEvidence struct {
	ID               string
	ReadbackVerified bool
}
type Evaluation struct {
	NoGold                                                                               bool
	Returned, RelevantReturned, Verified                                                 int
	Recall, Precision, ReciprocalRank, BestGroupCoverage, RoleCoverage, ReadbackAccuracy *float64
}

func ratio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// Precision@K divides by K (missing ranks are nonrelevant); Recall@K uses the
// union of all acceptable spans. BestGroupCoverage separately measures the best
// alternative required set. RR is the first relevant rank. MRR is the mean RR
// over gold-bearing successful queries only; no-gold/errors are separate strata.
func Evaluate(g EvaluationGold, ranked []RankedEvidence, k int) (Evaluation, error) {
	out := Evaluation{}
	if k < 1 {
		return out, d.ErrRequest
	}
	relevant := map[string]bool{}
	for _, group := range g.Groups {
		if len(group) == 0 {
			return out, d.ErrRequest
		}
		seen := map[string]bool{}
		for _, id := range group {
			if id == "" || seen[id] {
				return out, d.ErrRequest
			}
			seen[id] = true
			relevant[id] = true
		}
	}
	hits := map[string]bool{}
	roles := map[d.EvidenceRole]bool{}
	rr := 0.0
	for i, r := range ranked[:min(k, len(ranked))] {
		if r.ID == "" || hits[r.ID] {
			return Evaluation{}, d.ErrRequest
		}
		hits[r.ID] = true
		out.Returned++
		if r.ReadbackVerified {
			out.Verified++
		}
		if relevant[r.ID] {
			out.RelevantReturned++
			if rr == 0 {
				rr = 1 / float64(i+1)
			}
			for _, role := range g.Roles[r.ID] {
				roles[role] = true
			}
		}
	}
	out.ReadbackAccuracy = ratio(out.Verified, out.Returned)
	if len(relevant) == 0 {
		out.NoGold = true
		return out, nil
	}
	out.Precision = ratio(out.RelevantReturned, k)
	out.Recall = ratio(out.RelevantReturned, len(relevant))
	out.ReciprocalRank = &rr
	best := 0.0
	for _, group := range g.Groups {
		n := 0
		for _, id := range group {
			if hits[id] {
				n++
			}
		}
		best = math.Max(best, float64(n)/float64(len(group)))
	}
	out.BestGroupCoverage = &best
	found := 0
	seenRoles := map[d.EvidenceRole]bool{}
	for _, role := range g.Required {
		if seenRoles[role] {
			return Evaluation{}, d.ErrRequest
		}
		seenRoles[role] = true
		if roles[role] {
			found++
		}
	}
	out.RoleCoverage = ratio(found, len(g.Required))
	return out, nil
}
