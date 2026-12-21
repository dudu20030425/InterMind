package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"time"
)

const (
	maxEvidencePerSeed      = 2
	maxParentBytes          = 6 * 1024
	unknownTokenSourceBytes = 12 * 1024
)

// UnknownTokenSourceLimit exposes the frozen Stage3 UNKNOWN-tokenizer source
// byte policy to callers that assemble evidence across independent sources.
func UnknownTokenSourceLimit() int { return unknownTokenSourceBytes }

// EvidenceOptions is trusted internal configuration. CountTokens must count the
// supplied JSON with the intended tokenizer or return an error.
type EvidenceOptions struct {
	TokenLimit  int
	CountTokens func(context.Context, []byte) (int, error)
	Trace       bool
}

type EvidenceMetrics struct {
	Structure                                                           SourceMetrics
	FinalRepositoryReads                                                map[string]int
	Seeds, ScannedSymbols, ScannedOccurrences                           int
	Forward, Reverse, Expanded, ParentReads                             int
	Redundant, BudgetFiltered, Final, SourceBytes, EffectiveSourceLimit int
	ExpansionTime, SelectionTime, FinalCheckTime, TotalTime             time.Duration
	PerSeedLimited, GlobalExpansionLimited, TokenCountCalls             int
	Degradation                                                         []string
}

type EvidenceDecision struct {
	EvidenceID, Reason, RelatedEvidenceID string
}

type EvidenceTrace struct {
	HybridCandidates []d.HybridCandidate
	Candidates       []d.CodeEvidence
	Decisions        []EvidenceDecision
}

type EvidenceResult struct {
	d.CodeEvidenceBundle
	Lanes         [3]HybridLane
	HybridMetrics HybridMetrics
	Metrics       EvidenceMetrics
	Trace         *EvidenceTrace
}

var ErrTokenBudget = errors.New("strict evidence token budget cannot be certified")

// RetrieveEvidence owns the Hybrid result and both stages share one total deadline.
func (h *HybridRetriever) RetrieveEvidence(parent context.Context, s Snapshot, q d.CodeSearchRequest, opts EvidenceOptions) (out EvidenceResult, err error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, h.timeout)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			out.CodeEvidenceBundle = d.CodeEvidenceBundle{}
			out.Trace = nil
			out.Metrics.Final, out.Metrics.SourceBytes = 0, 0
		}
		out.Metrics.TotalTime = time.Since(start)
	}()
	if opts.TokenLimit < 0 {
		return out, d.ErrRequest
	}
	if opts.TokenLimit > 0 && opts.CountTokens == nil {
		return out, ErrTokenBudget
	}
	hybrid, err := h.Retrieve(ctx, s, q)
	out.Lanes, out.HybridMetrics = hybrid.Lanes, hybrid.Metrics
	if err != nil {
		return out, err
	}
	out.EvidencePayload = d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Objective: q.Objective, Claim: q.Claim, Snapshot: hybrid.Build}
	out.Status, out.Skipped = hybrid.Status, hybrid.Skipped
	out.Tokens = d.EvidenceTokens{State: d.TokensUnknown, Limit: opts.TokenLimit}
	out.Metrics.Degradation = append([]string(nil), hybrid.Metrics.Degradation...)
	if opts.Trace {
		out.Trace = &EvidenceTrace{HybridCandidates: hybrid.Candidates}
	}

	seeds := hybrid.Seeds()
	out.Metrics.Seeds = len(seeds)
	var candidates []*evidenceCandidate
	var targets []d.EvidenceTarget
	if len(seeds) > 0 {
		phase := time.Now()
		out.Metrics.Structure = SourceMetrics{LogicalCalls: 1, RepositoryReads: map[string]int{}}
		source := sourceRetriever{boundary: h.boundary}
		prepared, reads, loadErr := source.prepare(ctx, s, q, &out.Metrics.Structure)
		if loadErr != nil {
			return out, loadErr // A failing snapshot gate is never a soft failure.
		}
		if reads.version.FilterProfile == nil {
			return out, d.ErrIntegrity
		}
		out.FilterProfile = *reads.version.FilterProfile
		readStart := time.Now()
		data, loadErr := loadSource(ctx, prepared, reads, true)
		out.Metrics.Structure.ReadTime = time.Since(readStart)
		out.Metrics.Structure.TotalTime = time.Since(phase)
		switch {
		case loadErr == nil:
			candidates, targets, err = assembleCandidates(ctx, s.build.Scope, data, seeds, q, &out.Metrics)
			if err != nil {
				return out, err
			}
		case ctx.Err() == nil && (recoverable(loadErr) || errors.Is(loadErr, p.ErrDerivedLimit)):
			out.Metrics.Degradation = append(out.Metrics.Degradation, "structure:"+vectorReason(loadErr))
			candidates = seedCandidates(seeds)
		default:
			return out, loadErr
		}
		out.Metrics.ExpansionTime = time.Since(phase)
	}
	if targets == nil {
		targets = makeTargets(q, nil, nil)
	}
	phase := time.Now()
	err = out.selectEvidence(ctx, q, opts, candidates, targets)
	out.Metrics.SelectionTime = time.Since(phase)
	if err != nil {
		return out, err
	}

	phase = time.Now()
	out.Metrics.FinalRepositoryReads = map[string]int{}
	gate := *h.boundary
	gate.repository = &hybridReads{Repository: gate.repository, counts: out.Metrics.FinalRepositoryReads}
	s.boundary = &gate
	err = s.recheck(ctx)
	out.Metrics.FinalCheckTime = time.Since(phase)
	return out, err
}

type evidenceCandidate struct {
	evidence d.CodeEvidence
	related  map[uint64]bool
	targets  map[uint64]bool
}

func seedCandidates(seeds []d.HybridCandidate) []*evidenceCandidate {
	out := make([]*evidenceCandidate, 0, len(seeds))
	for _, s := range seeds {
		vote := d.EvidenceSeed{
			ChunkID: s.ChunkID, Location: s.Location, Vector: s.Vector, Keyword: s.Keyword, Symbol: s.Symbol,
			Contributions: s.Contributions, RRFScore: s.RRFScore, RRFNumerator: s.RRFNumerator, RRFDenominator: s.RRFDenominator,
			RRFRank: s.RRFRank, SeedRank: s.SeedRank, ExactTarget: s.ExactTarget, SelectionReason: s.SelectionReason,
		}
		out = append(out, &evidenceCandidate{evidence: d.CodeEvidence{
			EvidenceID: d.SourceEvidenceID(s.Scope, s.Location), Location: s.Location, Source: string(s.Source),
			ChunkID: s.ChunkID, Origins: []d.EvidenceOrigin{d.SeedSource}, Seeds: []d.EvidenceSeed{vote},
		}, related: map[uint64]bool{}, targets: map[uint64]bool{}})
	}
	return out
}

func covers(outer, inner p.ByteSpan) bool {
	return outer.StartByte <= inner.StartByte && inner.EndByte <= outer.EndByte
}

func sameFileContains(a, b d.CodeEvidence) bool {
	return a.Location.FileID == b.Location.FileID && covers(a.Location.ByteSpan, b.Location.ByteSpan)
}

func idOf(id *uint64) uint64 {
	if id == nil {
		return 0
	}
	return *id
}
