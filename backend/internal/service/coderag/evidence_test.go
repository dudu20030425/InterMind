package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	repo "ai-eino-interview-agent/internal/repository/project"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStage35AuthorityAndStates(t *testing.T) {
	for _, mode := range []string{"found", "soft_structure", "soft_hybrid", "all_failed", "no_match", "skipped", "byte_budget",
		"foreign_boundary", "foreign_version", "foreign_build", "foreign_manifest", "corrupt_source", "corrupt_span", "canceled",
		"total_deadline", "deleted_in_final_gate", "manifest_in_final_gate"} {
		t.Run(mode, func(t *testing.T) {
			f, h, s, q, _ := hybridSetup(t)
			q.Symbols = nil
			q.Budget.KeywordHits, q.Budget.SymbolHits = 0, 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var wantErr error
			want, evidenceCount := d.Found, 1
			opts := EvidenceOptions{Trace: true}
			switch mode {
			case "soft_structure":
				f.listError = errors.New("offline source read failure")
				want = d.Partial
			case "soft_hybrid":
				q.Budget.KeywordHits = 1
				h.lanes[1] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult {
					return laneResult{err: d.ErrExecution}
				}
				want = d.Partial
			case "all_failed":
				h.lanes[0] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult {
					return laneResult{err: d.ErrExecution}
				}
				wantErr = d.ErrExecution
			case "no_match":
				h.lanes[0] = func(context.Context, Snapshot, d.CodeSearchRequest) laneResult {
					return laneResult{vector: VectorResult{Candidates: Candidates{Status: d.NoMatch}}}
				}
				want, evidenceCount = d.NoMatch, 0
			case "skipped":
				q.Budget.VectorHits = 0
				want, evidenceCount = "", 0
			case "byte_budget":
				q.Budget.SourceBytes = 1
				want, evidenceCount = d.Partial, 0
			case "foreign_boundary":
				other := *s.boundary
				other.owner++
				s.boundary = &other
				wantErr = d.ErrAuthorization
			case "foreign_version":
				s.build.Scope.VersionID++
				wantErr = d.ErrAuthorization
			case "foreign_build":
				s.build.BuildID = p.HashBytes([]byte("foreign build"))
				wantErr = d.ErrIntegrity
			case "foreign_manifest":
				s.build.ManifestHash = p.HashBytes([]byte("foreign manifest"))
				wantErr = d.ErrIntegrity
			case "corrupt_source":
				f.mutate = func(file *p.ProjectFile, _ *p.Chunk) { file.RawContent = []byte("package altered\n") }
				wantErr = d.ErrIntegrity
			case "corrupt_span":
				f.symbols[0].EndByte = f.file.ByteSize + 1
				wantErr = d.ErrIntegrity
			case "canceled":
				f.afterFiles = cancel
				wantErr = context.Canceled
			case "total_deadline":
				h.timeout = 150 * time.Millisecond
				entered := make(chan struct{})
				initial := h.lanes[0]
				h.lanes[0] = func(ctx context.Context, s Snapshot, q d.CodeSearchRequest) laneResult {
					<-entered
					return initial(ctx, s, q)
				}
				// Complete Hybrid late in its supplied deadline, then verify the
				// counter sees the same remaining deadline and is canceled.
				start := time.Now()
				go func() { time.Sleep(55 * time.Millisecond); close(entered) }()
				opts.TokenLimit = 10000
				opts.CountTokens = func(ctx context.Context, _ []byte) (int, error) {
					deadline, _ := ctx.Deadline()
					if deadline.Sub(start) > h.timeout+25*time.Millisecond {
						t.Error("deadline renewed", deadline.Sub(start))
					}
					<-ctx.Done()
					return 0, ctx.Err()
				}
				wantErr = context.DeadlineExceeded
			case "deleted_in_final_gate":
				f.afterFiles = func() { f.err = repo.ErrNotFound }
				wantErr = d.ErrAuthorization
			case "manifest_in_final_gate":
				f.afterFiles = func() {
					f.version.ManifestHash = new(p.Hash)
					*f.version.ManifestHash = p.HashBytes([]byte("changed manifest"))
				}
				wantErr = d.ErrIntegrity
			}
			out, err := h.RetrieveEvidence(ctx, s, q, opts)
			if wantErr != nil {
				if !errors.Is(err, wantErr) || len(out.Evidence) > 0 || out.Trace != nil || out.Status != "" {
					t.Fatal(err, out.Status, len(out.Evidence))
				}
				return
			}
			if err != nil || out.Status != want || len(out.Evidence) != evidenceCount || out.Skipped != (mode == "skipped") {
				t.Fatal(err, out.Status, out.Skipped, len(out.Evidence))
			}
			if mode == "byte_budget" && !slices.Contains(out.Coverage.Gaps, "final_evidence_budget") {
				t.Fatal(out.Coverage)
			}
			if (mode == "soft_structure" || mode == "soft_hybrid") && len(out.Metrics.Degradation) == 0 {
				t.Fatal(out.Metrics)
			}
		})
	}
}

func testEvidenceCandidate(file uint64, start uint64, text string, role d.EvidenceRole, rank int) *evidenceCandidate {
	span := p.ByteSpan{StartByte: start, EndByte: start + uint64(len(text))}
	loc := p.SourceLocation{Locator: p.Locator{VersionID: 1, FileID: file, Path: "sample.go", FileHash: p.HashBytes([]byte("file")), ByteSpan: span, ContentHash: p.HashBytes([]byte(text))}}
	ev := d.CodeEvidence{Location: loc, Source: text, EvidenceID: d.SourceEvidenceID(p.Scope{OwnerID: 1, ProjectID: 1, VersionID: 1}, loc),
		Seeds: []d.EvidenceSeed{{ChunkID: string(p.HashBytes([]byte(text))), RRFRank: rank}}, Origins: []d.EvidenceOrigin{d.SeedSource}}
	ev.ChunkID = ev.Seeds[0].ChunkID
	if role != "" {
		ev.Roles = []d.EvidenceRoleAnchor{{Role: role, Span: span, Rule: "synthetic_selection_fixture"}}
	}
	return &evidenceCandidate{evidence: ev}
}

func TestStage35SelectionAndTokenEnvelope(t *testing.T) {
	q := vectorRequest()
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	q.Budget.Final = 1
	q.Budget.SourceBytes = 8
	top := testEvidenceCandidate(1, 0, "12345678", d.Implementation, 1)
	short := testEvidenceCandidate(2, 0, "call", d.Call, 8)
	run := func(candidates []*evidenceCandidate, opts EvidenceOptions) (EvidenceResult, error) {
		out := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{EvidencePayload: d.EvidencePayload{QueryID: q.QueryID, Purpose: q.Purpose, Claim: q.Claim},
			Status: d.Found, Tokens: d.EvidenceTokens{State: d.TokensUnknown, Limit: opts.TokenLimit}}, Metrics: EvidenceMetrics{Seeds: len(candidates)}}
		err := out.selectEvidence(context.Background(), q, opts, candidates, nil)
		return out, err
	}
	out, e := run([]*evidenceCandidate{top, short}, EvidenceOptions{})
	if e != nil || len(out.Evidence) != 1 || out.Evidence[0].EvidenceID != short.evidence.EvidenceID || slices.Contains(out.Coverage.FoundRoles, d.Implementation) ||
		len(out.Coverage.ByRole[d.Call]) != 1 || out.Tokens.State != d.TokensUnknown {
		t.Fatal(e, out)
	}
	q.RequiredEvidence = nil
	q.Budget.SourceBytes = 7
	out, e = run([]*evidenceCandidate{top}, EvidenceOptions{})
	if e != nil || out.Status != d.Partial || len(out.Evidence) != 0 {
		t.Fatal(e, out.Status)
	}
	q.Budget.SourceBytes = 8
	out, e = run([]*evidenceCandidate{top}, EvidenceOptions{})
	if e != nil || out.Metrics.SourceBytes != 8 {
		t.Fatal(e, out.Metrics)
	}
	counter := func(_ context.Context, serialized []byte) (int, error) {
		if !bytes.Contains(serialized, []byte("\"Coverage\"")) || !bytes.Contains(serialized, []byte("\"Snapshot\"")) {
			t.Fatal("missing evidence metadata")
		}
		return (len(serialized) + 3) / 4, nil // Deterministic test counter, not a tokenizer.
	}
	raw, _ := json.Marshal(out.EvidencePayload)
	exact, _ := counter(context.Background(), raw)
	out, e = run([]*evidenceCandidate{top}, EvidenceOptions{TokenLimit: exact, CountTokens: counter})
	if e != nil || out.Tokens.State != d.TokensCounted || out.Tokens.Count != exact || len(out.Evidence) != 1 {
		t.Fatal(e, out.Tokens)
	}
	out, e = run([]*evidenceCandidate{top}, EvidenceOptions{TokenLimit: exact - 1, CountTokens: counter})
	if e != nil || len(out.Evidence) != 0 || out.Status != d.Partial {
		t.Fatal(e, out.Status, out.Tokens)
	}
	out, e = run([]*evidenceCandidate{top}, EvidenceOptions{TokenLimit: 1, CountTokens: counter})
	if e != nil || out.Tokens.State != d.TokensRestricted || len(out.Evidence) != 0 {
		t.Fatal(e, out.Tokens)
	}
	_, h, s, req, _ := hybridSetup(t)
	_, e = h.RetrieveEvidence(context.Background(), s, req, EvidenceOptions{TokenLimit: 10})
	if !errors.Is(e, ErrTokenBudget) {
		t.Fatal(e)
	}
	_, e = run([]*evidenceCandidate{top}, EvidenceOptions{TokenLimit: 10000, CountTokens: func(context.Context, []byte) (int, error) { return 0, nil }})
	if !errors.Is(e, ErrTokenBudget) {
		t.Fatal(e)
	}

	// The same bounded choice privileges concrete bodies for questions and
	// error paths for verification, even if the original claim is negative.
	q.Purpose = d.Question
	q.Budget.SourceBytes = 2048
	large := testEvidenceCandidate(4, 0, strings.Repeat("a", 1024), d.Implementation, 1)
	provisional, e := run([]*evidenceCandidate{short}, EvidenceOptions{})
	if e != nil {
		t.Fatal(e)
	}
	provisional.Coverage.Gaps = []string{"final_evidence_budget"}
	raw, _ = json.Marshal(provisional.EvidencePayload)
	shortLimit, _ := counter(context.Background(), raw)
	out, e = run([]*evidenceCandidate{large, short}, EvidenceOptions{TokenLimit: shortLimit, CountTokens: counter})
	if e != nil || out.Tokens.State != d.TokensCounted || out.Tokens.Count != shortLimit || len(out.Evidence) != 1 ||
		out.Evidence[0].EvidenceID != short.evidence.EvidenceID || out.Metrics.BudgetFiltered != 1 {
		t.Fatal(e, out.Tokens, out.Metrics)
	}
	q.Budget.SourceBytes = 32
	exception := testEvidenceCandidate(3, 0, "err", d.Exception, 9)
	out, e = run([]*evidenceCandidate{top, exception}, EvidenceOptions{})
	if e != nil || len(out.Evidence) != 1 || out.Evidence[0].EvidenceID != top.evidence.EvidenceID {
		t.Fatal(e, out)
	}
	q.Purpose = d.Verification
	q.Claim = "Never returns an error."
	out, e = run([]*evidenceCandidate{top, exception}, EvidenceOptions{})
	if e != nil || len(out.Evidence) != 1 || out.Evidence[0].EvidenceID != exception.evidence.EvidenceID || out.Claim != q.Claim {
		t.Fatal(e, out)
	}
}

func TestStage35ContainsButKeepsPartialOverlap(t *testing.T) {
	q := vectorRequest()
	q.RequiredEvidence = []d.EvidenceRole{d.Implementation, d.Exception}
	parent := testEvidenceCandidate(1, 0, "..........", d.Implementation, 1)
	parent.evidence.Origins = []d.EvidenceOrigin{d.ParentSource}
	child := testEvidenceCandidate(1, 3, "...", d.Exception, 2)
	overlap := testEvidenceCandidate(1, 8, "......", d.Call, 3)
	out := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found}}
	err := out.selectEvidence(context.Background(), q, EvidenceOptions{}, []*evidenceCandidate{parent, child, overlap}, nil)
	if err != nil || len(out.Evidence) != 2 || !slices.Contains(out.Coverage.FoundRoles, d.Exception) || out.Metrics.SourceBytes != 16 {
		t.Fatal(err, out.Evidence, out.Coverage)
	}
	for _, ev := range out.Evidence {
		if ev.EvidenceID == child.evidence.EvidenceID {
			t.Fatal("contained child redundant")
		}
		if ev.EvidenceID == parent.evidence.EvidenceID && len(ev.Seeds) != 2 {
			t.Fatal("seed votes lost", ev.Seeds)
		}
	}
}

func TestStage35FixRoleSelectionAndBudget(t *testing.T) {
	q := vectorRequest()
	q.Purpose, q.Claim = d.Verification, "Inspect the target's call"
	q.Symbols = []d.SymbolHint{{ShortName: "A"}}
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	targets := []d.EvidenceTarget{{Hint: q.Symbols[0], SymbolID: 1, State: "not_covered"}}
	a := testEvidenceCandidate(1, 0, "func A(){}", d.Definition, 1)
	a.evidence.Roles[0].SymbolID = 1
	a.evidence.Targets = []d.EvidenceTargetAnchor{{SymbolID: 1, Span: a.evidence.Location.ByteSpan}}
	a.targets = map[uint64]bool{1: true}
	unrelated := testEvidenceCandidate(2, 0, "C()", d.Call, 2)
	unrelated.evidence.Roles[0] = d.EvidenceRoleAnchor{Role: d.Call, Span: unrelated.evidence.Location.ByteSpan, SymbolID: 3,
		CallSourceSymbolID: 2, OccurrenceID: 4, Rule: exactCallRole}
	related := testEvidenceCandidate(3, 0, "_ = 1; A()", d.Call, 3)
	related.evidence.Roles[0] = d.EvidenceRoleAnchor{Role: d.Call, Span: p.ByteSpan{StartByte: 7, EndByte: 10}, SymbolID: 1,
		CallSourceSymbolID: 2, OccurrenceID: 5, Rule: exactCallRole}
	run := func(t *testing.T, candidates ...*evidenceCandidate) EvidenceResult {
		t.Helper()
		out := EvidenceResult{CodeEvidenceBundle: d.CodeEvidenceBundle{Status: d.Found}, Metrics: EvidenceMetrics{Seeds: len(candidates)}, Trace: &EvidenceTrace{}}
		if err := out.selectEvidence(context.Background(), q, EvidenceOptions{}, candidates, targets); err != nil {
			t.Fatal(err)
		}
		return out
	}
	q.Budget.Final = 2
	out := run(t, a, unrelated, related)
	if out.Status != d.Found || len(out.Evidence) != 2 || out.Evidence[1].EvidenceID != related.evidence.EvidenceID ||
		out.Evidence[1].SelectionReason != "uncovered_required_role" || len(out.Coverage.Targets[0].ByRole[d.Call]) != 1 {
		t.Fatal("exact related call must outrank earlier unrelated call", out.Status, out.Coverage, out.Trace.Decisions)
	}
	q.Budget.SourceBytes = len(a.evidence.Source) + len(unrelated.evidence.Source)
	q.PriorEvidenceIDs = []string{related.evidence.EvidenceID}
	out = run(t, a, unrelated, related)
	if out.Status != d.Partial || len(out.Evidence) != 2 || out.Evidence[1].EvidenceID != unrelated.evidence.EvidenceID ||
		out.Evidence[1].SelectionReason == "uncovered_required_role" || !slices.Contains(out.Coverage.MissingRoles, d.Call) ||
		!slices.Contains(out.Coverage.Gaps, "final_evidence_budget") {
		t.Fatal("budget-filtered related call cannot count", out.Status, out.Coverage, out.Trace.Decisions)
	}
	q.Budget.SourceBytes = len(a.evidence.Source)
	out = run(t, a, unrelated)
	if out.Status != d.Partial || !slices.Contains(out.Coverage.MissingRoles, d.Call) || slices.Contains(out.Coverage.Gaps, "final_evidence_budget") {
		t.Fatal("dropping an unrelated call cannot create a required-role budget gap", out.Status, out.Coverage, out.Trace.Decisions)
	}
}

func TestStage35FixRoleAnchors(t *testing.T) {
	for _, role := range []d.EvidenceRole{d.Definition, d.Implementation, d.Condition, d.Exception, d.Configuration, d.Test} {
		t.Run(string(role), func(t *testing.T) {
			candidate := testEvidenceCandidate(1, 0, "source", role, 1)
			evidence := candidate.evidence
			anchor := evidence.Roles[0]
			anchor.SymbolID = 2
			if applies, _ := effectiveRole(evidence, anchor, []d.EvidenceTarget{{SymbolID: 1}}); applies {
				t.Fatal("unrelated owner credited", role)
			}
			if applies, ids := effectiveRole(evidence, anchor, []d.EvidenceTarget{{SymbolID: 2}}); !applies || !slices.Equal(ids, []uint64{2}) {
				t.Fatal("target owner rejected", role, ids)
			}
			anchor.Span.EndByte++
			if applies, _ := effectiveRole(evidence, anchor, []d.EvidenceTarget{{SymbolID: 2}}); applies {
				t.Fatal("out-of-range source anchor credited", role)
			}
		})
	}
	config := testEvidenceCandidate(1, 0, "tagged config", d.Configuration, 1).evidence
	config.Roles[0].SymbolID = 2
	target, configID := uint64(1), uint64(2)
	config.Relations = []d.EvidenceRelation{{Occurrence: p.Occurrence{OccurrenceID: 3, Kind: "type_reference", SourceSymbolID: &target, TargetSymbolID: &configID}}}
	for _, resolution := range []p.Resolution{p.Exact, p.Candidate, p.Unresolved} {
		config.Relations[0].Occurrence.Resolution = resolution
		if applies, _ := effectiveRole(config, config.Roles[0], []d.EvidenceTarget{{SymbolID: target}}); applies != (resolution == p.Exact) {
			t.Fatal("wrong resolution for configuration relation", resolution)
		}
	}
	check := testEvidenceCandidate(2, 0, "func TestA() { A() }", d.Test, 1).evidence
	check.Roles[0].SymbolID = 2
	check.Roles = append(check.Roles, d.EvidenceRoleAnchor{
		Role: d.Call, Span: p.ByteSpan{StartByte: 15, EndByte: 18}, SymbolID: 1,
		CallSourceSymbolID: 2, OccurrenceID: 4, Rule: exactCallRole,
	})
	if applies, _ := effectiveRole(check, check.Roles[0], []d.EvidenceTarget{{SymbolID: 1}}); !applies {
		t.Fatal("test's exact in-source call must connect its Test role to A")
	}
	check.Roles[1].Rule = "candidate"
	if applies, _ := effectiveRole(check, check.Roles[0], []d.EvidenceTarget{{SymbolID: 1}}); applies {
		t.Fatal("an unconfirmed call cannot connect Test to A")
	}
}

func TestStage35FixParentPreservesCallBinding(t *testing.T) {
	child := testEvidenceCandidate(1, 4, "A()", d.Call, 2).evidence
	child.Roles[0] = d.EvidenceRoleAnchor{Role: d.Call, Span: child.Location.ByteSpan, SymbolID: 9,
		CallSourceSymbolID: 5, OccurrenceID: 7, Rule: exactCallRole}
	child.Targets = []d.EvidenceTargetAnchor{{SymbolID: 9, OccurrenceID: 7, Span: child.Location.ByteSpan}}
	child.Relations = []d.EvidenceRelation{{Direction: d.ReverseSource, SeedChunkID: child.ChunkID,
		AnchorSymbolID: 9, Occurrence: p.Occurrence{OccurrenceID: 7, Resolution: p.Exact}}}
	child.Seeds[0].Location = child.Location
	child.Seeds[0].RRFNumerator, child.Seeds[0].RRFDenominator = 1, 62
	parent := testEvidenceCandidate(1, 0, "    A()\n", "", 1).evidence
	parent.Origins, parent.Seeds, parent.ChunkID = []d.EvidenceOrigin{d.ParentSource}, nil, ""
	parent.Parents = []d.EvidenceParent{{SymbolID: 5, SeedChunkID: child.ChunkID}}
	merged := combineEvidence(parent, child)
	q := vectorRequest()
	q.RequiredEvidence = []d.EvidenceRole{d.Call}
	c := coverage(q, []evidencePick{{value: merged}}, []d.EvidenceTarget{{SymbolID: 9}}, nil)
	if !slices.Equal(c.Targets[0].ByRole[d.Call], []string{parent.EvidenceID}) || c.Targets[0].State != "covered" || len(c.MissingRoles) != 0 ||
		!slices.Equal(merged.Roles, child.Roles) || !slices.Equal(merged.Targets, child.Targets) || !slices.Equal(merged.Relations, child.Relations) ||
		!slices.Equal(merged.Seeds, child.Seeds) || !slices.Equal(merged.Parents, parent.Parents) || merged.ChunkID != "" ||
		!slices.Equal(merged.Origins, []d.EvidenceOrigin{d.ParentSource}) {
		t.Fatal("parent must keep the child witness and its own origin", merged, c)
	}
}
