package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"context"
	"encoding/json"
	"slices"
)

type evidencePick struct {
	candidate *evidenceCandidate
	value     d.CodeEvidence
}

func (out *EvidenceResult) selectEvidence(ctx context.Context, q d.CodeSearchRequest, opts EvidenceOptions, candidates []*evidenceCandidate, targets []d.EvidenceTarget) error {
	limit := q.Budget.SourceBytes
	if opts.TokenLimit == 0 {
		limit = min(limit, unknownTokenSourceBytes)
	}
	out.Metrics.EffectiveSourceLimit = limit
	var picked []evidencePick
	remaining := slices.Clone(candidates)
	filtered := map[*evidenceCandidate]string{}
	values := make(map[*evidenceCandidate]d.CodeEvidence, len(candidates))
	for _, c := range candidates {
		if out.Trace != nil {
			out.Trace.Candidates = append(out.Trace.Candidates, c.evidence)
		}
		values[c] = selectionValue(c, candidates)
	}
	for len(remaining) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		current := coverage(q, picked, targets, nil)
		observed := observedRoles(picked)
		best, bestScore := -1, selectionScore{}
		var bestPicks []evidencePick
		for i, c := range remaining {
			if c == nil {
				continue
			}
			if prior := containingPick(picked, c.evidence); prior != "" {
				out.recordDecision(c, "contained", prior)
				out.Metrics.Redundant++
				remaining[i] = nil
				continue
			}
			value := values[c]
			score := scoreEvidence(q, c, value, current, observed)
			if !eligible(c, score) {
				continue
			}

			trial := make([]evidencePick, 0, len(picked)+1)
			for _, prior := range picked {
				if sameFileContains(value, prior.value) {
					value = combineEvidence(value, prior.value)
				} else {
					trial = append(trial, prior)
				}
			}
			value.SelectionReason = score.reason()
			trial = append(trial, evidencePick{c, value})
			reason := ""
			switch {
			case len(trial) > q.Budget.Final:
				reason = "final_segment_limit"
			case sourceBytes(trial) > limit:
				reason = "source_byte_limit"
			case opts.TokenLimit > 0:
				out.Metrics.TokenCountCalls++
				n, err := countEvidence(ctx, opts, out.payload(q, trial, targets, nil))
				if err != nil {
					return err
				}
				if n > opts.TokenLimit {
					reason = "token_limit"
				}
			}
			if reason != "" {
				filtered[c] = reason
				continue
			}
			delete(filtered, c)
			if best < 0 || score.better(bestScore) {
				best, bestScore, bestPicks = i, score, trial
			}
		}
		if best < 0 {
			break
		}
		chosen := remaining[best]
		for _, prior := range picked {
			if sameFileContains(chosen.evidence, prior.value) {
				out.recordDecision(prior.candidate, "replaced_by_containing_interval", chosen.evidence.EvidenceID)
				out.Metrics.Redundant++
			}
		}
		out.recordDecision(chosen, bestScore.reason(), "")
		picked, remaining[best] = bestPicks, nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		gaps := append([]string(nil), out.Metrics.Degradation...)
		budgetGap := false
		current := coverage(q, picked, targets, nil)
		for _, c := range candidates {
			if _, dropped := filtered[c]; dropped && containingPick(picked, c.evidence) == "" {
				score := scoreEvidence(q, c, values[c], current, nil)
				keySeed := score.direct && slices.ContainsFunc(c.evidence.Seeds, func(seed d.EvidenceSeed) bool {
					return seed.ChunkID == c.evidence.ChunkID && (seed.RRFRank == 1 || seed.ExactTarget)
				})
				budgetGap = budgetGap || score.required > 0 || score.targets > 0 || keySeed
			}
		}
		if budgetGap || len(candidates) > 0 && len(picked) == 0 {
			gaps = append(gaps, "final_evidence_budget")
		}
		if out.Metrics.Seeds == 0 && out.Status == d.Found {
			gaps = append(gaps, "no_selected_seeds")
		}
		out.EvidencePayload = out.payload(q, picked, targets, gaps)
		if opts.TokenLimit == 0 {
			break
		}
		out.Metrics.TokenCountCalls++
		n, err := countEvidence(ctx, opts, out.EvidencePayload)
		if err != nil {
			return err
		}
		if n <= opts.TokenLimit {
			out.Tokens.State, out.Tokens.Count = d.TokensCounted, n
			break
		}
		if len(picked) == 0 {
			out.Tokens.State, out.Tokens.Count = d.TokensRestricted, n
			out.Coverage.Gaps = append(out.Coverage.Gaps, "token_limit_below_empty_payload")
			out.Metrics.TokenCountCalls++
			measured, err := countEvidence(ctx, opts, out.EvidencePayload)
			if err != nil {
				return err
			}
			out.Tokens.Count = measured
			break
		}
		last := picked[len(picked)-1]
		filtered[last.candidate] = "token_limit_with_final_metadata"
		picked = picked[:len(picked)-1]
	}
	for _, c := range candidates {
		if containingPick(picked, c.evidence) != "" {
			continue
		}
		if reason := filtered[c]; reason != "" {
			out.Metrics.BudgetFiltered++
			out.recordDecision(c, reason, "")
		} else {
			out.recordDecision(c, "no_additional_task_evidence", "")
		}
	}
	out.Metrics.Final, out.Metrics.SourceBytes = len(picked), sourceBytes(picked)
	if out.Status != d.NoMatch && !out.Skipped {
		if out.Status == d.Partial || len(out.Evidence) == 0 || len(out.Coverage.Gaps) != 0 {
			out.Status = d.Partial
		} else {
			out.Status = d.Found
		}
	}
	return ctx.Err()
}

func selectionValue(c *evidenceCandidate, candidates []*evidenceCandidate) d.CodeEvidence {
	// Containing intervals inherit witnesses and votes scoped to each child.
	value := c.evidence
	for _, child := range candidates {
		if child != c && (slices.Contains(child.evidence.Origins, d.SeedSource) || len(child.evidence.Roles)+len(child.evidence.Targets) > 0) && sameFileContains(value, child.evidence) {
			value = combineEvidence(value, child.evidence)
		}
	}
	return value
}

func (out *EvidenceResult) recordDecision(c *evidenceCandidate, reason, relatedID string) {
	if out.Trace != nil {
		out.Trace.Decisions = append(out.Trace.Decisions, EvidenceDecision{c.evidence.EvidenceID, reason, relatedID})
	}
}

func countEvidence(ctx context.Context, opts EvidenceOptions, payload d.EvidencePayload) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	serialized, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	n, err := opts.CountTokens(ctx, serialized)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil || n <= 0 {
		return 0, ErrTokenBudget
	}
	return n, nil
}

func sourceBytes(picked []evidencePick) int {
	n := 0
	for _, pick := range picked {
		n += len(pick.value.Source)
	}
	return n
}

func containingPick(picked []evidencePick, e d.CodeEvidence) string {
	for _, pick := range picked {
		if sameFileContains(pick.value, e) {
			return pick.value.EvidenceID
		}
	}
	return ""
}

func combineEvidence(outer, inner d.CodeEvidence) d.CodeEvidence {
	outer.Seeds = slices.Clone(outer.Seeds)
	for _, seed := range inner.Seeds {
		outer.Seeds = appendSeed(outer.Seeds, seed)
	}
	outer.Targets = slices.Clone(outer.Targets)
	for _, target := range inner.Targets {
		if !slices.Contains(outer.Targets, target) {
			outer.Targets = append(outer.Targets, target)
		}
	}
	outer.Roles = slices.Clone(outer.Roles)
	for _, role := range inner.Roles {
		if !slices.Contains(outer.Roles, role) {
			outer.Roles = append(outer.Roles, role)
		}
	}
	outer.Relations = slices.Clone(outer.Relations)
	for _, rel := range inner.Relations {
		exists := slices.ContainsFunc(outer.Relations, func(other d.EvidenceRelation) bool {
			return other.Direction == rel.Direction && other.SeedChunkID == rel.SeedChunkID &&
				other.AnchorSymbolID == rel.AnchorSymbolID && other.Occurrence.OccurrenceID == rel.Occurrence.OccurrenceID
		})
		if !exists {
			outer.Relations = append(outer.Relations, rel)
		}
	}
	outer.Parents = slices.Clone(outer.Parents)
	for _, parent := range inner.Parents {
		if !slices.Contains(outer.Parents, parent) {
			outer.Parents = append(outer.Parents, parent)
		}
	}
	return outer
}

type selectionScore struct {
	targets, required, purpose, rank, width int
	direct, exact                           bool
	id                                      string
}

func scoreEvidence(q d.CodeSearchRequest, c *evidenceCandidate, value d.CodeEvidence, have d.EvidenceCoverage, observed []d.EvidenceRole) selectionScore {
	e := c.evidence
	score := selectionScore{rank: 1 << 30, width: len(e.Source), id: e.EvidenceID, direct: slices.Contains(e.Origins, d.SeedSource)}
	for _, t := range have.Targets {
		if c.targets[t.SymbolID] && len(t.EvidenceIDs) == 0 {
			score.targets++
		}
	}
	for _, seed := range e.Seeds {
		score.rank = min(score.rank, seed.RRFRank)
	}
	for _, rel := range e.Relations {
		score.exact = score.exact || rel.Occurrence.Resolution == "exact"
	}
	for _, role := range have.MissingRoles {
		if slices.ContainsFunc(value.Roles, func(anchor d.EvidenceRoleAnchor) bool {
			if anchor.Role != role {
				return false
			}
			applies, _ := effectiveRole(value, anchor, have.Targets)
			return applies
		}) {
			score.required++
		}
	}
	var seen []d.EvidenceRole
	for _, r := range e.Roles {
		if slices.Contains(seen, r.Role) || slices.Contains(observed, r.Role) || !containsRole(e, r) {
			continue
		}
		seen = append(seen, r.Role)
		if q.Purpose == d.Question && (r.Role == d.Implementation || r.Role == d.Definition || r.Role == d.Condition) ||
			q.Purpose == d.Verification && (r.Role == d.Exception || r.Role == d.Condition || r.Role == d.Test || r.Role == d.Call || r.Role == d.Configuration) {
			score.purpose++
		}
	}
	return score
}

func eligible(c *evidenceCandidate, score selectionScore) bool {
	return score.direct || score.targets > 0 || score.required > 0 || score.purpose > 0 &&
		(score.exact || slices.Contains(c.evidence.Origins, d.ParentSource))
}

func (a selectionScore) better(b selectionScore) bool {
	switch {
	case a.targets != b.targets:
		return a.targets > b.targets
	case a.required != b.required:
		return a.required > b.required
	case a.purpose != b.purpose:
		return a.purpose > b.purpose
	case a.direct != b.direct:
		return a.direct
	case a.exact != b.exact:
		return a.exact
	case a.rank != b.rank:
		return a.rank < b.rank
	case a.width != b.width:
		return a.width < b.width
	default:
		return a.id < b.id
	}
}

func (a selectionScore) reason() string {
	switch {
	case a.targets > 0:
		return "explicit_target"
	case a.required > 0:
		return "uncovered_required_role"
	case a.purpose > 0:
		return "purpose_role"
	case a.direct:
		return "original_rrf_seed"
	default:
		return "static_relation"
	}
}

func (out EvidenceResult) payload(q d.CodeSearchRequest, picked []evidencePick, targets []d.EvidenceTarget, gaps []string) d.EvidencePayload {
	payload := out.EvidencePayload
	payload.Evidence = make([]d.CodeEvidence, 0, len(picked))
	for _, pick := range picked {
		payload.Evidence = append(payload.Evidence, pick.value)
	}
	payload.Coverage = coverage(q, picked, targets, gaps)
	return payload
}

func observedRoles(picked []evidencePick) []d.EvidenceRole {
	var roles []d.EvidenceRole
	for _, pick := range picked {
		for _, role := range pick.value.Roles {
			if !slices.Contains(roles, role.Role) && containsRole(pick.value, role) {
				roles = append(roles, role.Role)
			}
		}
	}
	return roles
}

func coverage(q d.CodeSearchRequest, picked []evidencePick, targets []d.EvidenceTarget, gaps []string) d.EvidenceCoverage {
	c := d.EvidenceCoverage{ByRole: map[d.EvidenceRole][]string{}, Targets: slices.Clone(targets), Gaps: gaps}
	for _, role := range q.RequiredEvidence {
		if !slices.Contains(c.RequiredRoles, role) {
			c.RequiredRoles = append(c.RequiredRoles, role)
		}
	}
	for _, pick := range picked {
		value := pick.value
		for _, role := range value.Roles {
			applies, bound := effectiveRole(value, role, targets)
			if !applies {
				continue
			}
			if !slices.Contains(c.ByRole[role.Role], value.EvidenceID) {
				c.ByRole[role.Role] = append(c.ByRole[role.Role], value.EvidenceID)
			}
			if !slices.Contains(c.FoundRoles, role.Role) {
				c.FoundRoles = append(c.FoundRoles, role.Role)
			}
			for i := range c.Targets {
				target := &c.Targets[i]
				if slices.Contains(bound, target.SymbolID) {
					if target.ByRole == nil {
						target.ByRole = map[d.EvidenceRole][]string{}
					}
					if !slices.Contains(target.ByRole[role.Role], value.EvidenceID) {
						target.ByRole[role.Role] = append(target.ByRole[role.Role], value.EvidenceID)
					}
				}
			}
		}
		for i := range c.Targets {
			target := &c.Targets[i]
			if target.SymbolID != 0 && slices.ContainsFunc(value.Targets, func(a d.EvidenceTargetAnchor) bool {
				return a.SymbolID == target.SymbolID && a.Span.StartByte < a.Span.EndByte && covers(value.Location.ByteSpan, a.Span)
			}) {
				target.EvidenceIDs = append(target.EvidenceIDs, value.EvidenceID)
				target.State = "covered"
			}
		}
	}
	for _, role := range c.RequiredRoles {
		if len(c.ByRole[role]) == 0 {
			c.MissingRoles = append(c.MissingRoles, role)
		}
	}
	if len(c.MissingRoles) > 0 {
		c.Gaps = append(c.Gaps, "required_roles")
	}
	for _, target := range c.Targets {
		if len(target.EvidenceIDs) == 0 {
			c.Gaps = append(c.Gaps, "explicit_targets")
			break
		}
	}
	return c
}
