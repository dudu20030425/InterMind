package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type b2Observation struct {
	Name   string
	Source string
	Roles  []d.EvidenceRoleAnchor
}

func observeB2(t *testing.T, src, name string) d.CodeEvidence {
	t.Helper()
	file := p.ProjectFile{Path: "sample.go", Language: "go", ParseStatus: p.ParseParsed, FileID: 1, RawContent: []byte(src)}
	ctx := context.Background()
	syntax, err := readEvidenceSyntax(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range syntax.functions {
		if fn.Name.Name != name {
			continue
		}
		span := syntax.span(fn.Pos(), fn.End())
		raw, err := span.Slice(file.RawContent)
		if err != nil {
			t.Fatal(err)
		}
		c := testEvidenceCandidate(file.FileID, span.StartByte, string(raw), "", 1)
		c.related, c.targets = map[uint64]bool{1: true}, map[uint64]bool{}
		sym := p.Symbol{SymbolID: 1, FileID: 1, ShortName: name, Kind: "function", ByteSpan: span}
		x := evidenceStructure{sourceData: sourceData{byFile: map[uint64]p.ProjectFile{1: file}}, definitions: map[uint64][]p.Symbol{1: {sym}}}
		if err := x.identifyRoles(ctx, []*evidenceCandidate{c}, map[uint64]bool{1: true}, nil); err != nil {
			t.Fatal(err)
		}
		return c.evidence
	}
	t.Fatal("missing function", name)
	return d.CodeEvidence{}
}

func TestStage36B2Independent(t *testing.T) {
	const direct = "go_nonnil_error_return"
	const wrapped = "go_nonnil_wrapped_error_return"
	const state = "go_nonnil_error_failure_state"
	const standard = "package example\nimport \"fmt\"\nvar _ = fmt.Errorf\n"
	const wrapTarget = `func target(err, other error) error { if err != nil { %s }; return nil }`
	wrapCase := func(statement string) string { return standard + strings.Replace(wrapTarget, "%s", statement, 1) }
	var observations []b2Observation
	for _, tc := range []struct {
		name, src, exception, closure string
		conditions                    int
	}{
		{"direct", wrapCase(`return err`), direct, "", 1},
		{"wrapped", standard + `func persist() error { return nil }
func target() error { err := persist(); if err != nil { return fmt.Errorf("save failed: %w", err) }; return nil }`, wrapped, "", 1},
		{"fmt_alias_utf8", `package example
import f "fmt"
// 中文注释
func target(err error) (int,error) { if nil != err { return 0, f.Errorf("保存 %% %d: %w", 3, (err)) }; return 1,nil }`, wrapped, "", 1},
		{"function_field", standard + `type Store struct { write func() (int, error) }
func target(s *Store) error { _, err := s.write(); if err != nil { return fmt.Errorf("write: %w", err) }; return nil }`, wrapped, "", 1},
		{"shadowed_fmt", wrapCase(`fmt := struct{ Errorf func(string,...any) error }{}; return fmt.Errorf("%w", err)`), "", "", 1},
		{"different_import", `package example
import fmt "example.invalid/log"
func target(err error) error { if err != nil { return fmt.Errorf("%w", err) }; return nil }`, "", "", 1},
		{"other_error", wrapCase(`return fmt.Errorf("%w", other)`), "", "", 1},
		{"other_operand", wrapCase(`return fmt.Errorf("%v %w", err, other)`), "", "", 1},
		{"verb_v", wrapCase(`return fmt.Errorf("%v", err)`), "", "", 1},
		{"escaped_percent", wrapCase(`return fmt.Errorf("%%w", err)`), "", "", 1},
		{"format_dynamic", wrapCase(`format := "%w"; return fmt.Errorf(format,err)`), "", "", 1},
		{"format_indexed", wrapCase(`return fmt.Errorf("%[1]w",err)`), "", "", 1},
		{"construct_only", wrapCase(`_ = fmt.Errorf("%w", err)`), "", "", 1},
		{"reassigned_err", wrapCase(`err = other; return fmt.Errorf("%w", err)`), "", "", 1},
		{"shadowed_err", wrapCase(`err := other; return fmt.Errorf("%w", err)`), "", "", 1},
		{"plain_pointer", standard + `func target(err *int) error { if err != nil { return fmt.Errorf("%w",err) }; return nil }`, "", "", 1},
		{"wrong_error_slot", standard + `func target(err error) (any,error) { if err != nil { return fmt.Errorf("%w",err),nil }; return nil,nil }`, "", "", 1},
		{"nested_wrap_return", wrapCase(`_ = func() error { return fmt.Errorf("%w", err) }()`), "", "", 1},
		{"closure_return", standard + `func target(err error) error { _ = func() error { if err != nil { return err }; return nil }(); return nil }`, "", "direct_call", 1},
		{"closure_condition", `package example
import "sync"
var once sync.Once
func target(ready bool) { once.Do(func() { if ready { println("ready") } }) }`, "", "call_argument", 1},
		{"stored_closure", `package example
func target(ready bool) { f := func() { if ready { println("ready") } }; _ = f }`, "", "value", 1},
		{"defer_closure", `package example
func target(ready bool) { defer (func() { if ready { println("ready") } })() }`, "", "defer_direct_call", 1},
		{"go_closure", `package example
func target(ready bool) { go func() { if ready { println("ready") } }() }`, "", "go_direct_call", 1},
		{"failure_state", `package example
func target(err error) string { state := "completed"; if err != nil { state = "failed" }; return state }`, state, "", 1},
		{"closure_failure_state", `package example
import ex "errors"
func target(err error) { func() { result := ex.Join(err,nil); phase := "ok"; if result != nil { phase = "failure" }; println(phase) }() }`, state, "direct_call", 1},
		{"ordinary_assignment", `package example
func target(err error) int { retry := 0; if err != nil { retry = 5 }; return retry }`, "", "", 1},
		{"only_log", `package example
func target(err error) { if err != nil { println(err.Error()) } }`, "", "", 1},
		{"discarded_state", `package example
func target(err error) { state := "completed"; if err != nil { state = "failed" }; _ = state }`, "", "", 1},
		{"untagged_config_and_indirect_call", `package example
func target(callback func(int)) { const limit = 10; callback(limit) }`, "", "", 0},
		{"non_error_guard", `package example
func target(err *int) string { state := "completed"; if err != nil { state = "failed" }; return state }`, "", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := observeB2(t, tc.src, "target")
			observations = append(observations, b2Observation{tc.name, tc.src, ev.Roles})
			var exceptions []string
			conditions := 0
			for _, a := range ev.Roles {
				if !containsRole(ev, a) || a.SymbolID != 1 || a.OccurrenceID != 0 {
					t.Fatal(a, ev.Location)
				}
				raw, err := a.Span.Slice([]byte(tc.src))
				if err != nil || !strings.Contains(ev.Source, string(raw)) {
					t.Fatal(a, err)
				}
				if a.Role == d.Call || a.Role == d.Configuration {
					t.Fatal("syntax without trusted binding credited", a)
				}
				if a.Role == d.Exception {
					exceptions = append(exceptions, a.Rule)
					if a.Rule != direct && a.ActionSpan == (p.ByteSpan{}) {
						t.Fatal("missing action", a)
					}
				}
				if a.Role != d.Condition {
					continue
				}
				conditions++
				if a.Rule != "go_if_header" || !strings.HasPrefix(string(raw), "if ") {
					t.Fatal(a, string(raw))
				}
				if tc.closure == "" && a.Closure == (d.EvidenceClosure{}) {
					continue
				}
				if a.Closure == (d.EvidenceClosure{}) || a.Closure.Use != tc.closure || !covers(a.Closure.Span, a.Span) || (a.Closure.CallSpan == (p.ByteSpan{})) != (tc.closure == "value") {
					t.Fatal(a, tc.closure)
				}
			}
			var want []string
			if tc.exception != "" {
				want = []string{tc.exception}
			}
			if conditions != tc.conditions || !slices.Equal(exceptions, want) {
				t.Fatal(conditions, exceptions, ev.Roles)
			}
		})
	}
	if out := os.Getenv("STAGE36B2_INDEPENDENT"); out != "" {
		raw, err := json.MarshalIndent(observations, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStage36B2CoverageAndBudget(t *testing.T) {
	ctx := context.Background()
	ev := observeB2(t, `package example
func target(err error) { func() { state := "ok"; if err != nil { state = "failed" }; println(state) }() }`, "target")
	var exception d.EvidenceRoleAnchor
	for _, a := range ev.Roles {
		if a.Role == d.Exception {
			exception = a
		}
	}
	for _, tt := range []struct {
		name  string
		id    uint64
		found bool
	}{
		{"same_symbol", 1, true}, {"other_symbol", 2, false}, {"unresolved_hint", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := d.EvidenceTarget{SymbolID: tt.id}
			if found, _ := effectiveRole(ev, exception, []d.EvidenceTarget{target}); found != tt.found {
				t.Fatal(target, exception, found)
			}
		})
	}
	roundTrip, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var decoded d.CodeEvidence
	if err := json.Unmarshal(roundTrip, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := combineEvidence(ev, decoded); !slices.Equal(ev.Roles, got.Roles) {
		t.Fatal("merge duplicated equal role metadata", got.Roles)
	}
	if found, _ := effectiveRole(ev, exception, nil); !found {
		t.Fatal("targetless structural coverage", exception)
	}
	invalid := exception
	invalid.Closure = d.EvidenceClosure{Span: p.ByteSpan{StartByte: 0, EndByte: ev.Location.EndByte + 1}, Use: "value"}
	if found, _ := effectiveRole(ev, invalid, nil); found {
		t.Fatal("truncated closure context", invalid)
	}
	q := vectorRequest()
	q.RequiredEvidence = []d.EvidenceRole{d.Exception}
	q.Budget.VectorHits, q.Budget.Final, q.Budget.SourceBytes = 1, 1, 1
	c := &evidenceCandidate{evidence: ev, related: map[uint64]bool{1: true}, targets: map[uint64]bool{1: true}}
	out := EvidenceResult{}
	out.Status = d.Found
	if err := out.selectEvidence(ctx, q, EvidenceOptions{}, []*evidenceCandidate{c}, nil); err != nil || out.Status != d.Partial || len(out.Evidence) != 0 || !slices.Contains(out.Coverage.MissingRoles, d.Exception) {
		t.Fatal(err, out.Status, out.Coverage)
	}

	q.Budget.SourceBytes = 12288
	out = EvidenceResult{Metrics: EvidenceMetrics{Seeds: 1}}
	out.Status = d.Found
	ev.Seeds[0].Location = ev.Location
	var last []byte
	opts := EvidenceOptions{TokenLimit: 100000, CountTokens: func(_ context.Context, payload []byte) (int, error) {
		last = bytes.Clone(payload)
		return len(payload), nil // Deterministic synthetic counter exercises the exact serialized envelope.
	}}
	if err := out.selectEvidence(ctx, q, opts, []*evidenceCandidate{c}, nil); err != nil || out.Status != d.Found {
		t.Fatal(err, out.Status, out.Coverage)
	}
	final, err := json.Marshal(out.EvidencePayload)
	if err != nil || !bytes.Equal(last, final) || !bytes.Contains(final, []byte(`"Closure"`)) || !bytes.Contains(final, []byte(`"ActionSpan"`)) ||
		out.Tokens.State != d.TokensCounted || out.Tokens.Count != len(final) {
		t.Fatal(err, out.Tokens)
	}
}
