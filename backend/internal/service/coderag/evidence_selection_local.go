package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"cmp"
	"context"
	"slices"
	"time"
)

const (
	localMaxCandidates = 24
	localMaxSegments   = 8
	localMaxRounds     = 2
	localTrialLimit    = localMaxRounds * localMaxCandidates * (localMaxSegments + 1)
)

type localSelectionTrace struct {
	Initial, Final           []string
	InitialValue, FinalValue localSelectionValue
	InitialBytes, FinalBytes int
	ExtraTokenCounts         int
	Duration                 time.Duration
	Stop                     string
	GreedyDecisions          []EvidenceDecision
	Trials, Accepted         []localSelectionDecision
	FinalDiscarded           map[string]string
}

type localSelectionDecision struct {
	Round         int
	Added, Reason string
	Removed       []string
	Contained     int
	Value         localSelectionValue
}

type localSelectionValue struct {
	Targets, BoundRoles, RequiredRoles, TaskUnits, Complete, Bytes, Segments int
}

type localRoleKey struct {
	File, Symbol, Caller, Occurrence uint64
	Role                             d.EvidenceRole
	Span                             p.ByteSpan
}

type localBoundRole struct {
	Symbol uint64
	Role   d.EvidenceRole
}

type localFacts struct {
	targets   map[int]bool
	bound     map[localBoundRole]bool
	required  map[d.EvidenceRole]bool
	protected map[localRoleKey]bool
	primary   map[string]bool
	units     map[localRoleKey]bool
	complete  map[localRoleKey]bool
	value     localSelectionValue
}

// selectEvidenceLocally is the opt-in experiment at the verified selection
// boundary. RetrieveEvidence continues to call selectEvidence directly.
func (out *EvidenceResult) selectEvidenceLocally(ctx context.Context, q d.CodeSearchRequest, opts EvidenceOptions, candidates []*evidenceCandidate, targets []d.EvidenceTarget) (trace localSelectionTrace, err error) {
	searchStatus := out.Status
	pool := slices.Clone(candidates)
	slices.SortFunc(pool, func(a, b *evidenceCandidate) int { return cmp.Compare(a.evidence.EvidenceID, b.evidence.EvidenceID) })
	if err = out.selectEvidence(ctx, q, opts, pool, targets); err != nil {
		return trace, err
	}
	if out.Trace != nil {
		trace.GreedyDecisions = slices.Clone(out.Trace.Decisions)
	}
	started := time.Now()
	initialTokenCalls := out.Metrics.TokenCountCalls
	defer func() {
		trace.Duration = time.Since(started)
		trace.ExtraTokenCounts = out.Metrics.TokenCountCalls - initialTokenCalls
	}()
	byID := make(map[string]*evidenceCandidate, len(pool))
	for _, c := range pool {
		byID[c.evidence.EvidenceID] = c
	}
	picked := make([]evidencePick, 0, len(out.Evidence))
	for _, e := range out.Evidence {
		picked = append(picked, evidencePick{byID[e.EvidenceID], e})
	}
	trace.Initial, trace.Final = localIDs(picked), localIDs(picked)
	trace.InitialBytes, trace.FinalBytes = sourceBytes(picked), sourceBytes(picked)
	if len(pool) > localMaxCandidates || q.Budget.Final > localMaxSegments {
		trace.Stop = "pool_limit"
		return trace, ctx.Err()
	}

	have := coverage(q, nil, targets, nil)
	values := make([]evidencePick, 0, len(pool))
	prepared := make([]evidencePick, 0, len(pool))
	var catalog []localRoleKey
	completeTask := slices.Contains(q.RequiredEvidence, d.Implementation) || slices.Contains(q.RequiredEvidence, d.Definition) ||
		q.Purpose == d.Question && len(q.RequiredEvidence) == 0
	for _, c := range pool {
		if err := ctx.Err(); err != nil {
			return trace, err
		}
		value := selectionValue(c, pool)
		prepared = append(prepared, evidencePick{c, value})
		value.SelectionReason = "local_set_improvement"
		if eligible(c, scoreEvidence(q, c, value, have, nil)) || localSeedParent(value) {
			values = append(values, evidencePick{c, value})
		}
		if completeTask {
			for _, a := range value.Roles {
				if a.Role == d.Implementation && a.SymbolID != 0 && localTaskAnchor(q, targets, value, a) {
					key := localAnchorKey(value, a)
					if !slices.Contains(catalog, key) {
						catalog = append(catalog, key)
					}
				}
			}
		}
	}

	current := localFactsFor(q, targets, picked, catalog)
	trace.InitialValue, trace.FinalValue = current.value, current.value
	trace.Stop = "round_limit"
	for round := 1; round <= localMaxRounds; round++ {
		var best []evidencePick
		var bestPayload d.EvidencePayload
		var bestDecision localSelectionDecision
		var bestRank selectionScore
		bestFacts := current
		bestTokenCount := 0
		for _, item := range values {
			if containingPick(picked, item.value) != "" {
				continue
			}
			for drop := -1; drop < len(picked); drop++ {
				if err := ctx.Err(); err != nil {
					return trace, err
				}
				// The containment-only trial already removes these segments.
				if drop >= 0 && sameFileContains(item.value, picked[drop].value) {
					continue
				}
				trial, removed, contained := localInsert(picked, item, drop)
				decision := localSelectionDecision{Round: round, Added: item.value.EvidenceID, Removed: removed, Contained: contained}
				decision.Reason = localStaticLimit(q, out.Metrics.EffectiveSourceLimit, trial)
				if decision.Reason == "" {
					facts := localFactsFor(q, targets, trial, catalog)
					decision.Value = facts.value
					rank := localPriority(q, item)
					switch {
					case !facts.retains(current):
						decision.Reason = "protected_evidence_loss"
					case localCompare(facts.value, current.value) <= 0:
						decision.Reason = "no_strict_improvement"
					case !localCarriesTask(q, targets, trial[len(trial)-1].value, catalog):
						decision.Reason = "no_task_evidence"
					case localCompare(facts.value, bestFacts.value) < 0 ||
						localCompare(facts.value, bestFacts.value) == 0 && !rank.better(bestRank):
						decision.Reason = "lower_priority_trial"
					default:
						payload, tokenCount, reason, err := out.localPayload(ctx, q, opts, trial, prepared, targets)
						if err != nil {
							return trace, err
						}
						decision.Reason = reason
						if reason == "" {
							decision.Reason = "feasible_improvement"
							best, bestFacts, bestRank = trial, facts, rank
							bestPayload, bestTokenCount, bestDecision = payload, tokenCount, decision
						}
					}
				}
				trace.Trials = append(trace.Trials, decision)
			}
		}
		if best == nil {
			trace.Stop = "no_improvement"
			break
		}
		bestDecision.Reason = "accepted_replacement"
		if len(bestDecision.Removed) == 0 {
			bestDecision.Reason = "accepted_addition"
		}
		trace.Accepted = append(trace.Accepted, bestDecision)
		picked, current = best, bestFacts
		out.EvidencePayload = bestPayload
		if opts.TokenLimit > 0 {
			out.Tokens.State, out.Tokens.Count = d.TokensCounted, bestTokenCount
		}
	}
	if len(trace.Accepted) > 0 {
		out.Metrics.Final, out.Metrics.SourceBytes = len(picked), sourceBytes(picked)
		out.Status = searchStatus
		if out.Status != d.NoMatch && !out.Skipped && (out.Status == d.Partial || len(picked) == 0 || len(out.Coverage.Gaps) > 0) {
			out.Status = d.Partial
		}
	}
	trace.Final, trace.FinalBytes, trace.FinalValue = localIDs(picked), sourceBytes(picked), current.value
	trace.FinalDiscarded = make(map[string]string)
	if len(trace.Accepted) > 0 && out.Trace != nil {
		out.Trace.Decisions = nil
		for _, pick := range picked {
			out.recordDecision(pick.candidate, "final_selected", "")
		}
	}
	for _, c := range pool {
		id := c.evidence.EvidenceID
		if slices.Contains(trace.Final, id) {
			continue
		}
		switch container := containingPick(picked, c.evidence); {
		case container != "":
			trace.FinalDiscarded[id] = "contained_by:" + container
		case slices.ContainsFunc(trace.Accepted, func(x localSelectionDecision) bool { return slices.Contains(x.Removed, id) }):
			trace.FinalDiscarded[id] = "removed_by_accepted_trial"
		default:
			trace.FinalDiscarded[id] = "outside_final_set"
		}
		if len(trace.Accepted) > 0 {
			out.recordDecision(c, "final_discarded", "")
		}
	}
	return trace, ctx.Err()
}

// Only tie-break between otherwise equally valuable trials.
func localPriority(q d.CodeSearchRequest, pick evidencePick) selectionScore {
	score := scoreEvidence(q, pick.candidate, pick.value, d.EvidenceCoverage{}, nil)
	return selectionScore{direct: score.direct, exact: score.exact, rank: score.rank, id: score.id}
}

func localInsert(picked []evidencePick, item evidencePick, drop int) ([]evidencePick, []string, int) {
	trial := make([]evidencePick, 0, len(picked)+1)
	var removed []string
	contained := 0
	for i, prior := range picked {
		if sameFileContains(item.value, prior.value) {
			item.value = combineEvidence(item.value, prior.value)
			contained++
		} else if i != drop {
			trial = append(trial, prior)
			continue
		}
		removed = append(removed, prior.value.EvidenceID)
	}
	return append(trial, item), removed, contained
}

func localStaticLimit(q d.CodeSearchRequest, limit int, trial []evidencePick) string {
	switch {
	case len(trial) > q.Budget.Final:
		return "final_segment_limit"
	case sourceBytes(trial) > limit:
		return "source_byte_limit"
	}
	return ""
}

func (out *EvidenceResult) localPayload(ctx context.Context, q d.CodeSearchRequest, opts EvidenceOptions, picked []evidencePick, prepared []evidencePick, targets []d.EvidenceTarget) (d.EvidencePayload, int, string, error) {
	gaps := slices.Clone(out.Metrics.Degradation)
	current := coverage(q, picked, targets, nil)
	for _, item := range prepared {
		c, value := item.candidate, item.value
		if containingPick(picked, c.evidence) != "" {
			continue
		}
		score := scoreEvidence(q, c, value, current, nil)
		keySeed := score.direct && slices.ContainsFunc(c.evidence.Seeds, func(s d.EvidenceSeed) bool {
			return s.ChunkID == c.evidence.ChunkID && localPrimary(s)
		})
		if !keySeed && score.targets == 0 && score.required == 0 {
			continue
		}
		value.SelectionReason = score.reason()
		trial, _, _ := localInsert(picked, evidencePick{c, value}, -1)
		blocked := localStaticLimit(q, out.Metrics.EffectiveSourceLimit, trial) != ""
		if !blocked && opts.TokenLimit > 0 {
			out.Metrics.TokenCountCalls++
			n, err := countEvidence(ctx, opts, out.payload(q, trial, targets, nil))
			if err != nil {
				return d.EvidencePayload{}, 0, "", err
			}
			blocked = n > opts.TokenLimit
		}
		if blocked {
			gaps = append(gaps, "final_evidence_budget")
			break
		}
	}
	payload := out.payload(q, picked, targets, gaps)
	if opts.TokenLimit == 0 {
		return payload, 0, "", ctx.Err()
	}
	out.Metrics.TokenCountCalls++
	n, err := countEvidence(ctx, opts, payload)
	if n > opts.TokenLimit {
		return payload, n, "token_limit", err
	}
	return payload, n, "", err
}

func localFactsFor(q d.CodeSearchRequest, targets []d.EvidenceTarget, picks []evidencePick, catalog []localRoleKey) localFacts {
	c := coverage(q, picks, targets, nil)
	f := localFacts{
		targets: map[int]bool{}, bound: map[localBoundRole]bool{}, required: map[d.EvidenceRole]bool{},
		protected: map[localRoleKey]bool{}, primary: map[string]bool{}, units: map[localRoleKey]bool{}, complete: map[localRoleKey]bool{},
	}
	for i, target := range c.Targets {
		if len(target.EvidenceIDs) > 0 {
			f.targets[i] = true
		}
		for role := range target.ByRole {
			f.bound[localBoundRole{target.SymbolID, role}] = true
		}
	}
	for _, role := range c.RequiredRoles {
		if len(c.ByRole[role]) > 0 {
			f.required[role] = true
		}
	}
	for _, pick := range picks {
		e := pick.value
		for _, s := range e.Seeds {
			if localPrimary(s) && localContainsSeed(e, s) {
				f.primary[s.ChunkID] = true
			}
		}
		for _, a := range e.Roles {
			key := localAnchorKey(e, a)
			if localProtected(e, a) {
				f.protected[key] = true
			}
			if localTaskAnchor(q, targets, e, a) {
				if a.Role == d.Implementation || a.Role == d.Definition {
					key.Span = p.ByteSpan{}
				}
				f.units[key] = true
			}
		}
	}
	for _, key := range catalog {
		end := key.Span.StartByte
		for end < key.Span.EndByte {
			next := end
			for _, pick := range picks {
				loc := pick.value.Location
				if loc.FileID == key.File && loc.StartByte <= end {
					next = max(next, loc.EndByte)
				}
			}
			if next == end {
				break
			}
			end = next
		}
		if end >= key.Span.EndByte {
			f.complete[key] = true
		}
	}
	f.value = localSelectionValue{len(f.targets), len(f.bound), len(f.required), len(f.units), len(f.complete), sourceBytes(picks), len(picks)}
	return f
}

func localAnchorKey(e d.CodeEvidence, a d.EvidenceRoleAnchor) localRoleKey {
	return localRoleKey{e.Location.FileID, a.SymbolID, a.CallSourceSymbolID, a.OccurrenceID, a.Role, a.Span}
}

func localPrimary(s d.EvidenceSeed) bool { return s.RRFRank == 1 || s.ExactTarget }

func localContainsSeed(e d.CodeEvidence, s d.EvidenceSeed) bool {
	return s.ChunkID != "" && s.Location.FileID == e.Location.FileID && s.Location.StartByte < s.Location.EndByte && covers(e.Location.ByteSpan, s.Location.ByteSpan)
}

func localSeedParent(e d.CodeEvidence) bool {
	return slices.Contains(e.Origins, d.ParentSource) && slices.ContainsFunc(e.Parents, func(parent d.EvidenceParent) bool {
		return parent.SymbolID != 0 && slices.ContainsFunc(e.Seeds, func(s d.EvidenceSeed) bool {
			return parent.SeedChunkID == s.ChunkID && localContainsSeed(e, s)
		})
	})
}

func localProtected(e d.CodeEvidence, a d.EvidenceRoleAnchor) bool {
	return (a.Role == d.Condition || a.Role == d.Exception || a.Role == d.Test) && containsRole(e, a)
}

func localTaskAnchor(q d.CodeSearchRequest, targets []d.EvidenceTarget, e d.CodeEvidence, a d.EvidenceRoleAnchor) bool {
	applies, bound := effectiveRole(e, a, targets)
	if !applies || a.SymbolID == 0 || a.Role == d.Call && !isExactCall(a) {
		return false
	}
	relevantRole := slices.Contains(q.RequiredEvidence, a.Role) || a.Role == d.Condition || a.Role == d.Exception ||
		q.Purpose == d.Question && len(q.RequiredEvidence) == 0 && (a.Role == d.Implementation || a.Role == d.Definition) ||
		q.Purpose == d.Verification && (a.Role == d.Test || a.Role == d.Call || a.Role == d.Configuration)
	if !relevantRole {
		return false
	}
	return len(bound) > 0 || slices.ContainsFunc(e.Seeds, func(s d.EvidenceSeed) bool {
		return slices.Contains(e.Origins, d.SeedSource) && s.ChunkID == e.ChunkID && s.RRFRank > 0 && localContainsSeed(e, s)
	}) || localSeedParent(e) && slices.ContainsFunc(e.Parents, func(parent d.EvidenceParent) bool {
		return parent.SymbolID == a.SymbolID || parent.SymbolID == a.CallSourceSymbolID
	}) || slices.ContainsFunc(e.Relations, func(rel d.EvidenceRelation) bool {
		if rel.Occurrence.Resolution != p.Exact || rel.AnchorSymbolID == 0 {
			return false
		}
		return idOf(rel.Occurrence.SourceSymbolID) == a.SymbolID || idOf(rel.Occurrence.TargetSymbolID) == a.SymbolID
	})
}

func localCarriesTask(q d.CodeSearchRequest, targets []d.EvidenceTarget, e d.CodeEvidence, catalog []localRoleKey) bool {
	return len(e.Targets) > 0 || slices.ContainsFunc(e.Roles, func(a d.EvidenceRoleAnchor) bool {
		return localTaskAnchor(q, targets, e, a) || localProtected(e, a)
	}) || slices.ContainsFunc(catalog, func(key localRoleKey) bool {
		return key.File == e.Location.FileID && key.Span.StartByte < e.Location.EndByte && e.Location.StartByte < key.Span.EndByte
	})
}

func localSubset[K comparable](before, after map[K]bool) bool {
	for key := range before {
		if !after[key] {
			return false
		}
	}
	return true
}

func (f localFacts) retains(before localFacts) bool {
	return localSubset(before.targets, f.targets) && localSubset(before.bound, f.bound) && localSubset(before.required, f.required) &&
		localSubset(before.protected, f.protected) && localSubset(before.primary, f.primary) &&
		localSubset(before.units, f.units) && localSubset(before.complete, f.complete)
}

func localCompare(a, b localSelectionValue) int {
	return cmp.Or(cmp.Compare(a.Targets, b.Targets), cmp.Compare(a.BoundRoles, b.BoundRoles), cmp.Compare(a.RequiredRoles, b.RequiredRoles),
		cmp.Compare(a.TaskUnits, b.TaskUnits), cmp.Compare(a.Complete, b.Complete), cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(b.Segments, a.Segments))
}

func localIDs(picks []evidencePick) []string {
	ids := make([]string, 0, len(picks))
	for _, pick := range picks {
		ids = append(ids, pick.value.EvidenceID)
	}
	return ids
}
