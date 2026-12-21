package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"encoding/json"
	"go/ast"
	"slices"
	"strings"
	"testing"
)

const failureStateRule = "go_nonnil_error_failure_state"

const stateReturnFixture = `func target(err error) string {
 state := "completed"
 if err != nil {
  state = "failed"
 }
 return state
}`

func TestStage36B2FixFailureState(t *testing.T) {
	branchOverwrite := strings.Replace(stateReturnFixture, `state = "failed"`, "state = \"failed\"\n  state = \"completed\"", 1)
	for _, tc := range []struct {
		name, source, cut, consume, action string
		target                             uint64
		budget                             int
	}{
		{name: "complete_return", source: stateReturnFixture, consume: "return state", action: `state = "failed"`},
		{name: "complete_return_witness", source: stateReturnFixture, consume: "return state", action: `state = "failed"`},
		{name: "truncated_consumption", source: stateReturnFixture, cut: "\n return state"},
		{name: "truncated_inside_consumer", source: stateReturnFixture, cut: "ate\n}"},
		{name: "direct_branch_overwrite", source: branchOverwrite},
		{name: "parallel_branch_overwrite", source: strings.Replace(branchOverwrite, `state = "completed"`, `state, _ = "completed", 1`, 1)},
		{name: "post_branch_overwrite", source: strings.Replace(stateReturnFixture, "return state", "state = \"completed\"\n return state", 1)},
		{name: "final_failure", source: strings.Replace(branchOverwrite, `state = "completed"`, "state = \"completed\"\n  state = \"failure\"", 1), consume: "return state", action: `state = "failure"`},
		{name: "different_object", source: strings.Replace(stateReturnFixture, `state = "failed"`, `state = "failed"; err = nil`, 1), consume: "return state", action: `state = "failed"`},
		{name: "inner_shadow_preserves_outer", source: strings.Replace(stateReturnFixture, `state = "failed"`, `state = "failed"; { state := "ok"; state = "completed"; println(state) }`, 1), consume: "return state", action: `state = "failed"`},
		{name: "shadow_only", source: strings.Replace(stateReturnFixture, `state = "failed"`, `state := "ok"; state = "failed"; println(state)`, 1)},
		{name: "call_argument", source: `func target(err error) { state := "ok"; if err != nil { state = "failed" }; println(state) }`, consume: "println(state)", action: `state = "failed"`},
		{name: "call_in_assignment", source: `func target(err error) { state := "ok"; if err != nil { state = "failed" }; n := len(state); _ = n }`, consume: "n := len(state)", action: `state = "failed"`},
		{name: "field_store", source: `func target(err error) string { result := struct{ Status string }{}; state := "ok"; if err != nil { state = "failed" }; result.Status = state; return result.Status }`, consume: "result.Status = state", action: `state = "failed"`},
		{name: "closure", source: `func target(err error) { func() { state := "ok"; if err != nil { state = "failed" }; println(state) }() }`, consume: "println(state)", action: `state = "failed"`},
		{name: "different_target", source: stateReturnFixture, target: 2},
		{name: "budget_excludes_witness", source: stateReturnFixture, budget: 40},
		{name: "crlf_raw_literal_consumer", source: "func target(err error) (string, string) {\r\n state := \"ok\"\r\n if err != nil { state = \"failed\" }\r\n return state, `中文\r\n值`\r\n}", consume: "return state, `中文\r\n值`", action: `state = "failed"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, candidates, file := selectFailureFixture(t, tc.source, tc.cut, tc.target, tc.budget)
			type observation struct {
				Status               d.Status
				Coverage             d.EvidenceCoverage
				Candidates, Selected []d.CodeEvidence
			}
			raw, err := json.Marshal(observation{result.Status, result.Coverage, candidates, result.Evidence})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("OBSERVATION %s", raw)

			wantStatus := d.Partial
			if tc.consume != "" {
				wantStatus = d.Found
			}
			if len(result.Coverage.Targets) != 1 || result.Coverage.Targets[0].State != "covered" {
				t.Fatalf("fixture target was not covered: %+v", result.Coverage)
			}
			if tc.cut != "" && !slices.Contains(result.Coverage.FoundRoles, d.Condition) {
				t.Fatal("the selected cut must still contain a Condition")
			}
			if tc.budget > 0 && (!slices.Contains(result.Coverage.Gaps, "final_evidence_budget") || len(result.Evidence) != 1) {
				t.Fatal("expected only the target reference to fit the smaller budget", result.Coverage)
			}
			if result.Status != wantStatus || slices.Contains(result.Coverage.MissingRoles, d.Exception) != (wantStatus == d.Partial) {
				t.Fatalf("status = %s, want %s; coverage = %+v", result.Status, wantStatus, result.Coverage)
			}
			var actions []d.EvidenceRoleAnchor
			for _, evidence := range result.Evidence {
				for _, anchor := range evidence.Roles {
					if anchor.Rule != failureStateRule {
						continue
					}
					if effective, bound := effectiveRole(evidence, anchor, result.Coverage.Targets); effective {
						if !slices.Equal(bound, []uint64{1}) {
							t.Fatal(bound)
						}
						actions = append(actions, anchor)
					}
				}
			}
			if tc.consume == "" {
				if len(actions) != 0 {
					t.Fatal(actions)
				}
				return
			}
			if len(actions) != 1 {
				t.Fatal(actions)
			}
			if tc.name == "complete_return" {
				return
			}
			anchor := actions[0]
			witness, err := anchor.Span.Slice(file.RawContent)
			if err != nil || !strings.HasSuffix(string(witness), tc.consume) || !strings.HasPrefix(string(witness), "state := ") {
				t.Fatalf("unexpected witness %q at %+v: %v", witness, anchor.Span, err)
			}
			action, err := anchor.ActionSpan.Slice(file.RawContent)
			if err != nil || string(action) != tc.action {
				t.Fatalf("unexpected failure action %q: %v", action, err)
			}
			if tc.name == "closure" && (anchor.Closure.Use != "direct_call" || anchor.Closure.CallSpan == (p.ByteSpan{})) {
				t.Fatal(anchor.Closure)
			}
		})
	}
}

func selectFailureFixture(t *testing.T, targetSource, cut string, symbolID uint64, budget int) (EvidenceResult, []d.CodeEvidence, p.ProjectFile) {
	t.Helper()
	source := []byte("package fixture\n" + targetSource + "\nfunc caller() { target(nil) }\nfunc other() {}\n")
	hash := p.HashBytes(source)
	file := p.ProjectFile{Path: "failure.go", FileID: 1, VersionID: 1, Language: "go", ParseStatus: p.ParseParsed, Disposition: p.Included, ContentHash: &hash, RawContent: source}
	ctx := context.Background()
	syntax, err := readEvidenceSyntax(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]uint64{"target": 1, "other": 2, "caller": 3}
	var definitions []p.Symbol
	var occurrences []p.Occurrence
	for _, fn := range syntax.functions {
		id := ids[fn.Name.Name]
		definitions = append(definitions, p.Symbol{SymbolID: id, FileID: 1, ShortName: fn.Name.Name, Kind: "function", ByteSpan: syntax.span(fn.Pos(), fn.End())})
		if fn.Name.Name == "caller" {
			call := fn.Body.List[0].(*ast.ExprStmt).X.(*ast.CallExpr)
			targetID := ids["target"]
			occurrences = append(occurrences, p.Occurrence{OccurrenceID: 1, FileID: 1, VersionID: 1, SourceSymbolID: &id, TargetSymbolID: &targetID, TargetText: "target", Kind: "call", Resolution: p.Exact, ByteSpan: syntax.span(call.Fun.Pos(), call.Fun.End())})
		}
	}
	if symbolID == 0 {
		symbolID = 1
	}
	q := vectorRequest()
	q.RequiredEvidence = []d.EvidenceRole{d.Exception}
	q.Budget.Final, q.Budget.SourceBytes = 2, 12288
	if budget > 0 {
		q.Budget.SourceBytes = budget
	}
	targetName := "target"
	if symbolID == 2 {
		targetName = "other"
	}
	targets := []d.EvidenceTarget{{SymbolID: symbolID, Hint: d.SymbolHint{ShortName: targetName}}}
	scope := p.Scope{OwnerID: 1, ProjectID: 1, VersionID: 1}
	byFile := map[uint64]p.ProjectFile{1: file}
	index := p.NewLineIndex(source)
	var candidates []*evidenceCandidate
	for _, sym := range definitions {
		if sym.ShortName != "target" && (sym.ShortName == "other") != (symbolID == 2) {
			continue
		}
		span := sym.ByteSpan
		if sym.ShortName == "target" && cut != "" {
			end := strings.Index(targetSource, cut)
			start := strings.Index(targetSource, "state :=")
			if start < 0 || end <= start {
				t.Fatalf("invalid fixture cut %q", cut)
			}
			span.EndByte = span.StartByte + uint64(end)
			span.StartByte += uint64(start)
		}
		loc, raw, err := index.LocateVerifiedSpan(file, span)
		if err != nil {
			t.Fatal(err)
		}
		id := d.SourceEvidenceID(scope, loc)
		candidates = append(candidates, &evidenceCandidate{evidence: d.CodeEvidence{EvidenceID: id, Location: loc, Source: string(raw), ChunkID: id,
			Seeds: []d.EvidenceSeed{{ChunkID: id, Location: loc, RRFRank: len(candidates) + 1}}, Origins: []d.EvidenceOrigin{d.SeedSource}},
			related: map[uint64]bool{sym.SymbolID: true}, targets: map[uint64]bool{}})
	}
	x := evidenceStructure{sourceData: sourceData{byFile: byFile}, definitions: map[uint64][]p.Symbol{1: definitions}, occurrencesByFile: map[uint64][]p.Occurrence{1: occurrences}}
	if err := x.identifyRoles(ctx, candidates, map[uint64]bool{symbolID: true}, q.RequiredEvidence); err != nil {
		t.Fatal(err)
	}
	out := EvidenceResult{Metrics: EvidenceMetrics{Seeds: len(candidates)}}
	out.Status = d.Found
	if err := out.selectEvidence(ctx, q, EvidenceOptions{}, candidates, targets); err != nil {
		t.Fatal(err)
	}
	var observed []d.CodeEvidence
	for _, candidate := range candidates {
		observed = append(observed, candidate.evidence)
	}
	return out, observed, file
}
