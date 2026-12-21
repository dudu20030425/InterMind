package project_test

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	rag "ai-eino-interview-agent/internal/service/coderag"
	"slices"
	"strings"
	"testing"
)

func stage35SymbolQuery(names ...string) d.CodeSearchRequest {
	q := d.CodeSearchRequest{QueryID: "structure", Purpose: d.Question, Objective: "Trace the requested source", Budget: d.DefaultSearchBudget()}
	q.Budget.KeywordHits, q.Budget.VectorHits = 0, 0
	for _, name := range names {
		q.Symbols = append(q.Symbols, d.SymbolHint{ShortName: name})
	}
	return q
}

func TestStage35OneHopAndResolution(t *testing.T) {
	inputs := map[string][]byte{
		"target.go":             []byte("package sample\nfunc Target() int { return Leaf() }\n"),
		"leaf.go":               []byte("package sample\nfunc Leaf() int { return 1 }\n"),
		"peer.go":               []byte("package sample\nfunc Peer() int { return Leaf() }\n"),
		"caller.go":             []byte("package sample\nfunc Caller() int { return Target() }\n"),
		"far.go":                []byte("package sample\nfunc Far() int { return Caller() }\n"),
		"cycle_a.go":            []byte("package sample\nfunc CycleA(){ CycleB(); CycleA() }\n"),
		"cycle_b.go":            []byte("package sample\nfunc CycleB(){ CycleA() }\n"),
		"receiver_x.go":         []byte("package sample\ntype X struct{}\nfunc (X) Same(){ _ = \"receiver fixture context\"; Target() }\n"),
		"receiver_y.go":         []byte("package sample\ntype Y struct{}\nfunc (Y) Same(){ Peer() }\n"),
		"uncertain/navigate.go": []byte("package uncertain\nfunc Navigate(){ Known(); var _ = missing; println(1) }\n"),
		"uncertain/known.go":    []byte("package uncertain\nfunc Known() {}\n"),
		"plain.py":              []byte("def Target():\n    return Leaf()\n"),
	}
	r, scope, embedding, idx, b, snap, _, _, _ := stage33Ready(t, inputs)
	h, _ := stage35Hybrid(t, embedding, idx, b, snap)
	run := func(q d.CodeSearchRequest) rag.EvidenceResult {
		t.Helper()
		out, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
		if e != nil {
			t.Fatal(e)
		}
		verifyStage35Authority(t, r, scope, out)
		return out
	}
	find := func(out rag.EvidenceResult, path string, direction d.EvidenceOrigin, resolution p.Resolution) []d.EvidenceRelation {
		t.Helper()
		var results []d.EvidenceRelation
		for _, c := range out.Trace.Candidates {
			if c.Location.Path != path {
				continue
			}
			for _, rel := range c.Relations {
				if rel.Direction == direction && rel.Occurrence.Resolution == resolution {
					results = append(results, rel)
				}
			}
		}
		return results
	}
	q := stage35SymbolQuery("Target")
	q.Budget.Seeds = 1
	q.RequiredEvidence = []d.EvidenceRole{d.Implementation}
	out := run(q)
	if len(find(out, "leaf.go", d.ForwardSource, p.Exact)) == 0 || len(find(out, "caller.go", d.ReverseSource, p.Exact)) == 0 || out.Metrics.Expanded != 2 {
		t.Fatalf("expected both direct directions under the two-per-seed cap: %+v", out.Metrics)
	}
	for _, c := range out.Trace.Candidates {
		if c.Location.Path == "far.go" || c.Location.Path == "peer.go" {
			t.Fatal("second hop", c.Location.Path)
		}
	}
	q.Budget.Expanded = 1
	out = run(q)
	if out.Metrics.Expanded != 1 || len(out.Trace.Candidates) != 2 {
		t.Fatal(out.Metrics)
	}
	q = stage35SymbolQuery("Target", "Peer")
	q.Budget.Seeds = 2
	q.RequiredEvidence = []d.EvidenceRole{d.Implementation}
	out = run(q)
	leaf := find(out, "leaf.go", d.ForwardSource, p.Exact)
	if len(leaf) != 2 || leaf[0].SeedChunkID == leaf[1].SeedChunkID {
		t.Fatalf("missing shared provenance: %+v", leaf)
	}
	if len(out.Trace.Candidates) > out.Metrics.Seeds+2*q.Budget.Seeds {
		t.Fatal(out.Metrics)
	}
	q = stage35SymbolQuery("CycleA")
	q.Budget.Seeds = 1
	out = run(q)
	if out.Metrics.Expanded != 1 || len(out.Trace.Candidates) != 2 {
		t.Fatal("cycle repeated candidate", out.Metrics)
	}
	for _, c := range out.Trace.Candidates {
		for _, rel := range c.Relations {
			if rel.Occurrence.SourceSymbolID != nil && rel.Occurrence.TargetSymbolID != nil &&
				*rel.Occurrence.SourceSymbolID == *rel.Occurrence.TargetSymbolID {
				t.Fatal("self reference expanded")
			}
		}
	}
	q = stage35SymbolQuery("Same")
	q.Symbols[0].Receiver = "X"
	out = run(q)
	for _, c := range out.Trace.Candidates {
		if c.Location.Path == "receiver_y.go" || c.Location.Path == "peer.go" {
			t.Fatal("receiver crossed", c.Location)
		}
	}
	q = stage35SymbolQuery("Navigate")
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	out = run(q)
	if len(find(out, "uncertain/known.go", d.ForwardSource, p.Candidate)) == 0 ||
		out.Status != d.Partial || !slices.Contains(out.Coverage.MissingRoles, d.Call) {
		t.Fatal(out.Status, out.Coverage, out.Metrics)
	}
	occ, e := r.ListOccurrences(jobContext, scope)
	if e != nil {
		t.Fatal(e)
	}
	unresolved := false
	for _, o := range occ {
		unresolved = unresolved || o.TargetText == "println" && o.Resolution == p.Unresolved
	}
	if !unresolved {
		t.Fatal("fixture missing unresolved occurrence")
	}
	for _, c := range out.Trace.Candidates {
		for _, rel := range c.Relations {
			if rel.Occurrence.Resolution == p.Unresolved {
				t.Fatal("unresolved target bound", rel)
			}
		}
	}
	q = stage35SymbolQuery()
	q.SemanticQuery = "plain text"
	q.Keywords = []string{"def Target"}
	q.Budget.KeywordHits = 4
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	out = run(q)
	pythonFound := false
	for _, c := range out.Trace.Candidates {
		if c.Location.Path != "plain.py" {
			continue
		}
		pythonFound = true
		if len(c.Roles)+len(c.Relations)+len(c.Parents) > 0 {
			t.Fatal("fallback invented structure")
		}
	}
	if !pythonFound {
		t.Fatal("fallback fixture was not exercised")
	}
}

func TestStage35ParentReadbackAndRoles(t *testing.T) {
	medium := "func Medium(err error) error {\r\n" + strings.Repeat("\t_ = \"数据😀12345678901234567890123456\"\r\n", 104) +
		"\tif err != nil { return err }\r\n\treturn nil\r\n}"
	long := "func VeryLong(err error) error {\n" + strings.Repeat("\t_ = \"12345678901234567890123456789012\"\n", 210) +
		"\tif err != nil { return err }\n\treturn nil\n}"
	inputs := map[string][]byte{
		"medium.go":           []byte("package sample\r\n" + medium + "\r\n"),
		"long.go":             []byte("package sample\n" + long + "\n"),
		"config.go":           []byte("package sample\ntype Config struct { Address string " + string(rune(96)) + "env:\"API_ADDRESS\"" + string(rune(96)) + " }\n"),
		"checks/real_test.go": []byte("package checks\nimport \"testing\"\nfunc TestReal(t *testing.T){ t.Helper() }\n"),
	}
	r, scope, embedding, idx, b, snap, _, _, _ := stage33Ready(t, inputs)
	h, _ := stage35Hybrid(t, embedding, idx, b, snap)
	run := func(name string, role d.EvidenceRole, limit int) rag.EvidenceResult {
		t.Helper()
		q := stage35SymbolQuery(name)
		q.RequiredEvidence = []d.EvidenceRole{role}
		q.Budget.Final, q.Budget.SourceBytes = 1, limit
		out, e := h.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
		if e != nil {
			t.Fatal(e)
		}
		verifyStage35Authority(t, r, scope, out)
		return out
	}
	out := run("Medium", d.Implementation, 8192)
	if out.Status != d.Found || len(out.Evidence) != 1 {
		t.Fatal(out.Status, out.Coverage)
	}
	ev := out.Evidence[0]
	if ev.Source != medium || ev.ChunkID != "" || len(ev.Parents) == 0 || len(ev.Seeds) < 2 ||
		!slices.Contains(out.Coverage.FoundRoles, d.Exception) || !slices.Contains(out.Coverage.FoundRoles, d.Condition) {
		t.Fatal("expected complete UTF-8 multi-chunk parent and the guarded error", ev.Location, ev.Parents, out.Coverage, len(ev.Seeds))
	}
	shorter := run("Medium", d.Implementation, 4096)
	if shorter.Status != d.Partial || len(shorter.Evidence) != 1 || shorter.Evidence[0].ChunkID == "" || shorter.Evidence[0].EvidenceID == ev.EvidenceID ||
		slices.Contains(shorter.Coverage.FoundRoles, d.Implementation) {
		t.Fatal("expected the authoritative chunk within the smaller budget", shorter.Status, shorter.Coverage)
	}
	out = run("VeryLong", d.Implementation, 8192)
	if out.Status != d.Partial || len(out.Evidence) != 1 || out.Evidence[0].ChunkID == "" || slices.Contains(out.Coverage.FoundRoles, d.Implementation) {
		t.Fatal(out.Status, out.Coverage)
	}
	out = run("Config", d.Configuration, 8192)
	if out.Status != d.Found || !slices.Contains(out.Coverage.FoundRoles, d.Configuration) {
		t.Fatal(out.Status, out.Coverage)
	}
	out = run("TestReal", d.Test, 8192)
	if out.Status != d.Found || !slices.Contains(out.Coverage.FoundRoles, d.Test) {
		t.Fatal(out.Status, out.Coverage)
	}
}

func TestStage35FixUnrelatedCall(t *testing.T) {
	inputs := map[string][]byte{
		"a.go": []byte("package sample\nfunc A() {}\n"),
		"b.go": []byte("package sample\nfunc B() { _ = \"bindingwitness\"; C() }\n"),
		"c.go": []byte("package sample\nfunc C() {}\n"),
	}
	r, scope, embedding, idx, boundary, snap, _, _, _ := stage33Ready(t, inputs)
	hybrid, _ := stage35Hybrid(t, embedding, idx, boundary, snap)
	symbols, err := r.ListSymbols(jobContext, scope)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]uint64{}
	for _, sym := range symbols {
		ids[sym.ShortName] = sym.SymbolID
	}
	if ids["A"] == 0 || ids["B"] == 0 || ids["C"] == 0 {
		t.Fatal("missing persisted symbols", ids)
	}
	occurrences, err := r.ListOccurrences(jobContext, scope)
	if err != nil {
		t.Fatal(err)
	}
	var callID uint64
	for _, occ := range occurrences {
		if occ.Kind != "call" {
			continue
		}
		if occ.SourceSymbolID != nil && *occ.SourceSymbolID == ids["A"] || occ.TargetSymbolID != nil && *occ.TargetSymbolID == ids["A"] {
			t.Fatal("unexpected call involving A", occ)
		}
		if occ.Resolution == p.Exact && occ.SourceSymbolID != nil && *occ.SourceSymbolID == ids["B"] &&
			occ.TargetSymbolID != nil && *occ.TargetSymbolID == ids["C"] {
			callID = occ.OccurrenceID
		}
	}
	if callID == 0 {
		t.Fatal("missing persisted exact B to C call")
	}
	q := stage35SymbolQuery("A")
	q.Purpose, q.Claim = d.Verification, "B calls A"
	q.Keywords = []string{"bindingwitness"}
	q.Budget.KeywordHits = 4
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	out, err := hybrid.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
	if err != nil {
		t.Fatal(err)
	}
	verifyStage35Authority(t, r, scope, out)
	var definition, observedCandidate, observedFinal bool
	for _, c := range out.Trace.Candidates {
		for _, role := range c.Roles {
			definition = definition || c.Location.Path == "a.go" && role.Role == d.Definition && role.SymbolID == ids["A"]
			observedCandidate = observedCandidate || c.Location.Path == "b.go" && role.Role == d.Call && role.OccurrenceID == callID
		}
	}
	for _, c := range out.Evidence {
		for _, role := range c.Roles {
			observedFinal = observedFinal || c.Location.Path == "b.go" && role.Role == d.Call && role.OccurrenceID == callID
		}
	}
	if !definition || !observedCandidate || !observedFinal {
		t.Fatal("A definition and exact B to C observation must reach the candidate pool and B must remain observable", definition, observedCandidate, observedFinal)
	}
	t.Logf("A=%d B=%d C=%d exact B->C occurrence=%d candidate A=%t candidate and final B=%t status=%s coverage=%+v", ids["A"], ids["B"], ids["C"], callID, definition, observedFinal, out.Status, out.Coverage)
	if out.Claim != q.Claim || len(out.Coverage.Targets) != 1 || out.Coverage.Targets[0].SymbolID != ids["A"] || out.Coverage.Targets[0].State != "covered" {
		t.Fatal("expected the original claim and located target A", out.Claim, out.Coverage.Targets)
	}
	if out.Status != d.Partial || !slices.Contains(out.Coverage.MissingRoles, d.Call) || !slices.Contains(out.Coverage.Gaps, "required_roles") {
		t.Fatal("unrelated exact B to C call must leave target A's required call missing", out.Status, out.Coverage)
	}
}

func TestStage35FixExactCallTargets(t *testing.T) {
	inputs := map[string][]byte{
		"a.go": []byte("package sample\nfunc A() { C() }\n"),
		"b.go": []byte("package sample\nfunc B() { _ = \"bindingwitness\"; A() }\n"),
		"c.go": []byte("package sample\nfunc C() {}\n"),
		"x.go": []byte("package sample\ntype X struct{}\nfunc (X) Same() {}\n"),
		"y.go": []byte("package sample\ntype Y struct{}\nfunc (Y) Same() { _ = \"receiverwitness\"; C() }\n"),
	}
	r, scope, embedding, idx, boundary, snap, _, _, _ := stage33Ready(t, inputs)
	hybrid, _ := stage35Hybrid(t, embedding, idx, boundary, snap)
	occurrences, err := r.ListOccurrences(jobContext, scope)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uint64]p.Occurrence{}
	for _, occ := range occurrences {
		byID[occ.OccurrenceID] = occ
	}
	for _, tc := range []struct {
		name, keyword, receiver string
		targets                 []string
		want                    d.Status
		states, paths           []string
	}{
		{"caller_endpoint", "", "", []string{"A"}, d.Found, []string{"covered"}, []string{"a.go"}},
		{"callee_endpoint", "", "", []string{"A"}, d.Found, []string{"covered"}, []string{"b.go"}},
		{"different_receiver", "receiverwitness", "X", []string{"Same"}, d.Partial, []string{"covered"}, nil},
		{"multiple_targets", "", "", []string{"A", "X"}, d.Found, []string{"covered", "covered"}, []string{"a.go", "b.go"}},
		{"unknown_target", "bindingwitness", "", []string{"Missing"}, d.Partial, []string{"not_identified"}, nil},
		{"ambiguous_target", "receiverwitness", "", []string{"Same"}, d.Partial, []string{"ambiguous"}, nil},
		{"natural_language", "bindingwitness", "", nil, d.Found, nil, []string{"b.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := stage35SymbolQuery(tc.targets...)
			q.Purpose, q.Claim = d.Verification, "Inspect calls in the selected source"
			q.RequiredEvidence = []d.EvidenceRole{d.Call}
			if tc.receiver != "" {
				q.Symbols[0].Receiver = tc.receiver
			}
			if tc.keyword != "" {
				q.Keywords, q.Budget.KeywordHits = []string{tc.keyword}, 4
			}
			out, err := hybrid.RetrieveEvidence(jobContext, snap, q, rag.EvidenceOptions{Trace: true})
			if err != nil {
				t.Fatal(err)
			}
			verifyStage35Authority(t, r, scope, out)
			if out.Status != tc.want || len(out.Coverage.Targets) != len(tc.states) ||
				slices.Contains(out.Coverage.MissingRoles, d.Call) != (tc.want == d.Partial) {
				t.Fatal(out.Status, out.Coverage)
			}
			for i, state := range tc.states {
				target := out.Coverage.Targets[i]
				if target.State != state || (len(target.ByRole[d.Call]) > 0) != (i == 0 && tc.want == d.Found) {
					t.Fatal("wrong target or call binding", target)
				}
			}
			var witnessed []string
			for _, ev := range out.Evidence {
				for _, role := range ev.Roles {
					if role.Role != d.Call {
						continue
					}
					occ := byID[role.OccurrenceID]
					if occ.Resolution != p.Exact || occ.SourceSymbolID == nil || occ.TargetSymbolID == nil ||
						role.CallSourceSymbolID != *occ.SourceSymbolID || role.SymbolID != *occ.TargetSymbolID {
						t.Fatal("call anchor differs from exact persisted occurrence", role, occ)
					}
					if slices.Contains(out.Coverage.ByRole[d.Call], ev.EvidenceID) {
						witnessed = append(witnessed, ev.Location.Path)
					}
				}
			}
			for _, path := range tc.paths {
				if !slices.Contains(witnessed, path) {
					t.Fatal("missing effective caller or callee witness", path, witnessed, out.Coverage)
				}
			}
			if tc.keyword != "" && len(tc.paths) == 0 && !slices.ContainsFunc(out.Trace.Candidates, func(ev d.CodeEvidence) bool {
				return strings.Contains(ev.Source, tc.keyword) && slices.ContainsFunc(ev.Roles, func(role d.EvidenceRoleAnchor) bool { return role.Role == d.Call })
			}) {
				t.Fatal("unrelated call must be observed in the candidate pool")
			}
		})
	}
}
