package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func localFixture(id string, file, start, end uint64, rank int, roles ...d.EvidenceRoleAnchor) *evidenceCandidate {
	source := strings.Repeat("x", int(end-start))
	loc := p.SourceLocation{Locator: p.Locator{FileID: file, ByteSpan: p.ByteSpan{StartByte: start, EndByte: end}, ContentHash: p.HashBytes([]byte(source))}}
	e := d.CodeEvidence{EvidenceID: id, Location: loc, Source: source, Roles: roles}
	if rank != 0 {
		e.ChunkID = id
		e.Origins = []d.EvidenceOrigin{d.SeedSource}
		e.Seeds = []d.EvidenceSeed{{ChunkID: id, Location: loc, RRFRank: rank}}
	}
	return &evidenceCandidate{evidence: e}
}

func localRole(role d.EvidenceRole, symbol, start, end uint64) d.EvidenceRoleAnchor {
	return d.EvidenceRoleAnchor{Role: role, SymbolID: symbol, Span: p.ByteSpan{StartByte: start, EndByte: end}}
}

func localIDsOf(out EvidenceResult) []string {
	ids := make([]string, 0, len(out.Evidence))
	for _, e := range out.Evidence {
		ids = append(ids, e.EvidenceID)
	}
	return ids
}

func localQuestion(limit int) d.CodeSearchRequest {
	q := d.CodeSearchRequest{QueryID: "independent", Purpose: d.Question, Objective: "explain how the two processing steps work", Budget: d.DefaultSearchBudget()}
	q.Budget.SourceBytes = limit
	return q
}

func localTrap() []*evidenceCandidate {
	first := localFixture("first", 1, 0, 10, 1, localRole(d.Implementation, 10, 0, 10))
	context := localFixture("long-context", 2, 0, 50, 2)
	second := localFixture("second", 3, 0, 30, 3, localRole(d.Implementation, 30, 0, 30))
	unrelated := localFixture("unrelated", 4, 0, 5, 0, localRole(d.Implementation, 40, 0, 5))
	unrelated.evidence.Relations = []d.EvidenceRelation{{AnchorSymbolID: 10, Occurrence: p.Occurrence{Resolution: p.Candidate}}}
	return []*evidenceCandidate{first, context, second, unrelated}
}

func localParentFixture(critical bool) []*evidenceCandidate {
	first := localFixture("entry", 2, 0, 15, 1, localRole(d.Implementation, 20, 0, 15))
	left := localFixture("left", 1, 10, 30, 2, localRole(d.Condition, 10, 11, 15))
	right := localFixture("right", 1, 45, 65, 3, localRole(d.Exception, 10, 47, 58))
	right.evidence.Relations = []d.EvidenceRelation{{AnchorSymbolID: 10, Occurrence: p.Occurrence{OccurrenceID: 7, Resolution: p.Candidate}}}
	carry := localFixture("other", 3, 0, 30, 4)
	if critical {
		carry.evidence.Roles = []d.EvidenceRoleAnchor{localRole(d.Exception, 30, 5, 24), localRole(d.Test, 30, 0, 30)}
	}
	parent := localFixture("parent", 1, 0, 75, 0, localRole(d.Implementation, 10, 0, 75))
	parent.evidence.Origins = []d.EvidenceOrigin{d.ParentSource}
	parent.evidence.Parents = []d.EvidenceParent{{SeedChunkID: "left", SymbolID: 10}, {SeedChunkID: "right", SymbolID: 10}}
	parent.evidence.Seeds = []d.EvidenceSeed{left.evidence.Seeds[0], right.evidence.Seeds[0]}
	return []*evidenceCandidate{first, left, right, carry, parent}
}

func TestStage36B1Independent(t *testing.T) {
	trap := localTrap()
	qBound := localQuestion(65)
	qBound.Purpose, qBound.Claim = d.Verification, "the two functions both cover the guarded behavior"
	qBound.RequiredEvidence = []d.EvidenceRole{d.Implementation, d.Condition, d.Call}
	a := localFixture("a", 1, 0, 20, 1, localRole(d.Implementation, 101, 0, 20), localRole(d.Condition, 101, 2, 7))
	b := localFixture("b", 2, 0, 40, 2, localRole(d.Implementation, 202, 0, 40), localRole(d.Exception, 202, 30, 39))
	notB := localFixture("other-a", 3, 0, 10, 3, localRole(d.Condition, 101, 2, 7), localRole(d.Call, 202, 3, 5))
	notB.evidence.Relations = []d.EvidenceRelation{{AnchorSymbolID: 101, Occurrence: p.Occurrence{OccurrenceID: 3, Resolution: p.Candidate}}}
	notB.evidence.Targets = []d.EvidenceTargetAnchor{{SymbolID: 101, Span: p.ByteSpan{StartByte: 0, EndByte: 1}}}
	a.evidence.Targets = []d.EvidenceTargetAnchor{{SymbolID: 101, Span: p.ByteSpan{StartByte: 0, EndByte: 1}}}
	b.evidence.Targets = []d.EvidenceTargetAnchor{{SymbolID: 202, Span: p.ByteSpan{StartByte: 0, EndByte: 1}}}
	targets := []d.EvidenceTarget{{SymbolID: 101}, {SymbolID: 202}}

	narrow := localQuestion(100)
	narrow.RequiredEvidence = []d.EvidenceRole{d.Condition}
	narrowPool := localParentFixture(false)
	wide := localQuestion(100)
	coverageOnly := localQuestion(60)
	coverageOnly.Budget.Final = 1
	late := localTrap()
	cases := []struct {
		name, goal  string
		q           d.CodeSearchRequest
		pool        []*evidenceCandidate
		targets     []d.EvidenceTarget
		before      []string
		after       []string
		bytes       int
		parentCount int
	}{
		{"D1-D4", "Trade a wide context-only seed for a second distinct implementation and exclude an unrelated candidate relation", localQuestion(60), trap, nil, []string{"first", "long-context"}, []string{"first", "second"}, 40, 0},
		{"D2", "Atomically replace two contained fragments with their real parent and retain two original votes", wide, localParentFixture(false), nil, []string{"entry", "left", "right", "other"}, []string{"entry", "parent"}, 90, 2},
		{"D3", "Reject the same wide parent when it would remove a distinct error and test witness", wide, localParentFixture(true), nil, []string{"entry", "left", "right", "other"}, []string{"entry", "left", "right", "other"}, 85, 0},
		{"D5", "Keep both explicit targets and target roles, and leave a candidate-only call ineffective", qBound, []*evidenceCandidate{a, b, notB}, targets, []string{"a", "b"}, []string{"a", "b"}, 60, 0},
		{"D6-narrow", "Keep the local condition for a narrow request", narrow, narrowPool, nil, []string{"left", "entry", "right", "other"}, []string{"left", "entry", "right", "other"}, 85, 0},
		{"D6-segments", "Preserve the primary seed within one segment", coverageOnly, late, nil, []string{"first"}, []string{"first"}, 10, 0},
		{"D6-small", "Report the budget gap with no fitting segment", localQuestion(1), late, nil, []string{}, []string{}, 0, 0},
	}
	var records []map[string]any
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			baseline := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found, Tokens: d.EvidenceTokens{State: d.TokensUnknown}}, Metrics: EvidenceMetrics{Seeds: 3}}
			enhanced := baseline
			if err := baseline.selectEvidence(ctx, tc.q, EvidenceOptions{}, tc.pool, tc.targets); err != nil {
				t.Fatal(err)
			}
			trace, err := enhanced.selectEvidenceLocally(ctx, tc.q, EvidenceOptions{}, tc.pool, tc.targets)
			if err != nil || !slices.Equal(localIDsOf(baseline), tc.before) || !slices.Equal(localIDsOf(enhanced), tc.after) || enhanced.Metrics.SourceBytes != tc.bytes {
				t.Fatalf("baseline=%v enhanced=%v bytes=%v err=%v", localIDsOf(baseline), localIDsOf(enhanced), enhanced.Metrics.SourceBytes, err)
			}
			if len(trace.Trials) > localTrialLimit || trace.InitialValue.TaskUnits > trace.FinalValue.TaskUnits || enhanced.Tokens.State != d.TokensUnknown {
				t.Fatalf("invalid bounds, value or token state: %+v", trace)
			}
			if tc.parentCount > 0 {
				parent := enhanced.Evidence[1]
				if trace.Accepted[0].Contained != tc.parentCount || len(enhanced.Coverage.ByRole[d.Condition]) != 1 ||
					!slices.Equal(enhanced.Coverage.ByRole[d.Exception], []string{"parent"}) ||
					len(parent.Seeds) != 2 || parent.Seeds[0].ChunkID != "left" || parent.Seeds[1].ChunkID != "right" ||
					slices.Contains(parent.Origins, d.SeedSource) || parent.ChunkID != "" ||
					len(parent.Relations) != 1 || parent.Relations[0].Occurrence.Resolution != p.Candidate {
					t.Fatal(parent, trace, enhanced.Coverage)
				}
			}
			if tc.name == "D5" && (enhanced.Status != d.Partial || !slices.Equal(enhanced.Coverage.MissingRoles, []d.EvidenceRole{d.Call}) ||
				len(enhanced.Coverage.Targets[0].ByRole[d.Condition]) != 1 || len(enhanced.Coverage.Targets[1].ByRole[d.Condition]) != 0) {
				t.Fatal(enhanced.Coverage)
			}
			if tc.name == "D5" && !slices.ContainsFunc(trace.Trials, func(trial localSelectionDecision) bool {
				return trial.Added == "other-a" && slices.Contains(trial.Removed, "b") && trial.Reason == "protected_evidence_loss"
			}) {
				t.Fatal("expected attempted loss of a distinct target to be rejected", trace.Trials)
			}
			reverse := slices.Clone(tc.pool)
			slices.Reverse(reverse)
			permuted := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found, Tokens: d.EvidenceTokens{State: d.TokensUnknown}}, Metrics: EvidenceMetrics{Seeds: 3}}
			other, err := permuted.selectEvidenceLocally(ctx, tc.q, EvidenceOptions{}, reverse, tc.targets)
			if err != nil || !reflect.DeepEqual(enhanced.CodeEvidenceBundle, permuted.CodeEvidenceBundle) || !reflect.DeepEqual(trace.Trials, other.Trials) {
				t.Fatal("input order changed the bundle or trial order", err)
			}
			records = append(records, map[string]any{"case": tc.name, "purpose": tc.goal, "status": "PASS", "request": tc.q, "candidates": fixtureValues(tc.pool), "target_inputs": tc.targets,
				"expected_baseline": tc.before, "expected_enhanced": tc.after, "expected_source_bytes": tc.bytes, "baseline": baseline.CodeEvidenceBundle, "enhanced": enhanced.CodeEvidenceBundle, "trace": trace, "reversed_input_identical": true})
		})
	}

	t.Run("D6-token-context", func(t *testing.T) {
		ctx := context.Background()
		q := localQuestion(60)
		out := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found}}
		counter := func(_ context.Context, payload []byte) (int, error) { return len(payload), nil }
		opts := EvidenceOptions{TokenLimit: 10000, CountTokens: counter}
		trace, err := out.selectEvidenceLocally(ctx, q, opts, trap, nil)
		wire, marshalErr := json.Marshal(out.EvidencePayload)
		if err != nil || marshalErr != nil || !slices.Equal(localIDsOf(out), []string{"first", "second"}) ||
			out.Tokens.State != d.TokensCounted || out.Tokens.Count != len(wire) || trace.ExtraTokenCounts == 0 {
			t.Fatal(err, marshalErr, out.Tokens, trace)
		}
		constrained := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found}}
		opts.CountTokens = func(_ context.Context, payload []byte) (int, error) {
			if bytes.Contains(payload, []byte("local_set_improvement")) {
				return 10001, nil
			}
			return len(payload), nil
		}
		rejected, err := constrained.selectEvidenceLocally(ctx, q, opts, trap, nil)
		if err != nil || len(rejected.Accepted) != 0 || !slices.Equal(localIDsOf(constrained), []string{"first", "long-context"}) ||
			!slices.ContainsFunc(rejected.Trials, func(x localSelectionDecision) bool { return x.Reason == "token_limit" }) {
			t.Fatal(err, rejected, localIDsOf(constrained))
		}
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		opts.CountTokens = func(_ context.Context, payload []byte) (int, error) {
			if bytes.Contains(payload, []byte("local_set_improvement")) {
				cancel()
			}
			return len(payload), nil
		}
		_, err = (&EvidenceResult{}).selectEvidenceLocally(cancelCtx, q, opts, trap, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatal("cancellation during enhancement", err)
		}
		opts.CountTokens = func(_ context.Context, payload []byte) (int, error) {
			if bytes.Contains(payload, []byte("local_set_improvement")) {
				return 0, errors.New("test tokenizer failed")
			}
			return len(payload), nil
		}
		_, err = (&EvidenceResult{}).selectEvidenceLocally(ctx, q, opts, trap, nil)
		if !errors.Is(err, ErrTokenBudget) {
			t.Fatal("tokenizer failure during enhancement", err)
		}
		records = append(records, map[string]any{"case": "D6-token-context", "status": "PASS", "counter": "fixture serialized byte length; deliberately rejects trials in the constrained case", "accepted": trace, "rejected": rejected,
			"counted_final": out.Tokens, "cancelled_inside_trial": true, "tokenizer_failure": "ErrTokenBudget"})
	})
	if path := os.Getenv("STAGE36B1_INDEPENDENT"); path != "" && !t.Failed() {
		data, err := json.MarshalIndent(records, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureValues(pool []*evidenceCandidate) []d.CodeEvidence {
	values := make([]d.CodeEvidence, 0, len(pool))
	for _, c := range pool {
		values = append(values, c.evidence)
	}
	return values
}
