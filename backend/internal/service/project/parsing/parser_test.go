package parsing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func makeFiles(src map[string]string) []p.ProjectFile {
	names := []string{}
	for name := range src {
		names = append(names, name)
	}
	sortStrings(names)
	files := []p.ProjectFile{}
	for i, name := range names {
		raw := []byte(src[name])
		h := p.HashBytes(raw)
		files = append(files, p.ProjectFile{FileID: uint64(i + 1), VersionID: 7, Path: name, PathHash: p.HashBytes([]byte(name)), RawContent: raw, ContentHash: &h, ByteSize: uint64(len(raw)), Disposition: p.Included, ParseStatus: p.ParsePending})
	}
	return files
}
func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}
func analyze(t *testing.T, files []p.ProjectFile) p.ParseResult {
	t.Helper()
	r, _, e := Analyze(context.Background(), 7, p.HashBytes([]byte("fixture")), files)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func source(files []p.ProjectFile, id uint64) []byte {
	for _, f := range files {
		if f.FileID == id {
			return f.RawContent
		}
	}
	return nil
}
func TestSymbolsAndControlledBindings(t *testing.T) {
	files := makeFiles(map[string]string{
		"go.mod": "module example.test/project\ngo 1.24\n",
		"a/a.go": "\xef\xbb\xbfpackage demo\r\n// 中文😀\r\n//line virtual.go:999\nimport (\"missing.example/pkg\")\ntype Alias = int\nconst C,D=1,2\nvar X,Y=1,2\nfunc Generic[T any](x T) T { return x }\nfunc External(){pkg.Call()}\n",
		"clean/a.go": `package demo
 type A struct{}
 type B struct{}
 type Runner interface{Run()}
 func(A) Run(){}
 func(B) Run(){}
 func Call(r Runner){ Target(); A{}.Run(); B{}.Run(); r.Run(); Generic[int](1); _=int(1); _=len("x") }
 func Generic[T any](x T) T{return x}
 var F = Target
 func Indirect(){F()}
 `,
		"clean/b.go": "package demo\nfunc Target() {}", "b/b.go": "package demo\nfunc Target() {}",
	})
	r := analyze(t, files)
	expectedRaw := map[string]string{
		"a/a.go|package|demo|": "demo", "a/a.go|import|\"missing.example/pkg\"|": "\"missing.example/pkg\"",
		"a/a.go|type|Alias|": "Alias = int", "a/a.go|constant|C|": "C", "a/a.go|constant|D|": "D", "a/a.go|variable|X|": "X", "a/a.go|variable|Y|": "Y",
		"a/a.go|function|Generic|": "func Generic[T any](x T) T { return x }", "a/a.go|function|External|": "func External(){pkg.Call()}",
		"clean/a.go|package|demo|": "demo", "clean/a.go|struct|A|": "A struct{}", "clean/a.go|struct|B|": "B struct{}", "clean/a.go|interface|Runner|": "Runner interface{Run()}",
		"clean/a.go|interface_method|Run|Runner": "Run()", "clean/a.go|method|Run|A": "func(A) Run(){}", "clean/a.go|method|Run|B": "func(B) Run(){}",
		"clean/a.go|function|Call|":    `func Call(r Runner){ Target(); A{}.Run(); B{}.Run(); r.Run(); Generic[int](1); _=int(1); _=len("x") }`,
		"clean/a.go|function|Generic|": "func Generic[T any](x T) T{return x}", "clean/a.go|variable|F|": "F", "clean/a.go|function|Indirect|": "func Indirect(){F()}",
		"clean/b.go|package|demo|": "demo", "clean/b.go|function|Target|": "func Target() {}", "b/b.go|package|demo|": "demo", "b/b.go|function|Target|": "func Target() {}",
	}
	paths := map[uint64]string{}
	for _, f := range files {
		paths[f.FileID] = f.Path
	}
	if len(r.Symbols) != len(expectedRaw) {
		t.Fatal("manual symbol count", len(r.Symbols), len(expectedRaw))
	}
	for _, ps := range r.Symbols {
		symbol := ps.Symbol
		key := paths[symbol.FileID] + "|" + symbol.Kind + "|" + symbol.ShortName + "|" + symbol.Receiver
		want, ok := expectedRaw[key]
		if !ok || string(source(files, symbol.FileID)[symbol.StartByte:symbol.EndByte]) != want {
			t.Fatal("independent declaration span", key, want)
		}
	}
	externalFound := false
	for _, ref := range r.References {
		if ref.TargetText == "pkg.Call" {
			externalFound = true
			if ref.Resolution == p.Exact || ref.TargetKey != "" {
				t.Fatal("external dependency bound as project evidence")
			}
		}
	}
	if !externalFound {
		t.Fatal("missing external reference")
	}
	byKey := map[string]p.Symbol{}
	counts := map[string]int{}
	for _, ps := range r.Symbols {
		byKey[ps.Key] = ps.Symbol
		counts[ps.Symbol.Kind]++
	}
	for _, kind := range []string{"package", "import", "type", "constant", "variable", "function", "struct", "interface", "method", "interface_method"} {
		if counts[kind] == 0 {
			t.Fatal("missing", kind)
		}
	}
	for _, ps := range r.Symbols {
		s := ps.Symbol
		raw := source(files, s.FileID)[s.StartByte:s.EndByte]
		if len(raw) == 0 || !bytes.Contains(raw, []byte(s.ShortName)) && s.Kind != "import" {
			t.Fatal("wrong source span", s, string(raw))
		}
		if s.ShortName == "C" || s.ShortName == "D" || s.ShortName == "X" || s.ShortName == "Y" {
			if string(raw) != s.ShortName {
				t.Fatal("multi-name span", s)
			}
		}
		if s.ShortName == "Run" && s.Kind == "interface_method" {
			parent := byKey[ps.ParentKey]
			if parent.Kind != "interface" || parent.ShortName != "Runner" {
				t.Fatal("interface parent")
			}
		}
		if s.ShortName == "Generic" && !strings.Contains(s.Signature, "[T any]") {
			t.Fatal("generic signature", s.Signature)
		}
	}
	targetKeys := map[string]string{}
	for key, s := range byKey {
		if s.ShortName == "Target" {
			targetKeys[s.QualifiedName] = key
		}
	}
	if len(targetKeys) != 2 {
		t.Fatal("same package-name directories merged")
	}
	expected := map[string]string{"Target": "Target", "A{}.Run": "A", "B{}.Run": "B", "r.Run": "Runner", "Generic[int]": "Generic"}
	found := map[string]bool{}
	for _, ref := range r.References {
		raw := source(files, ref.FileID)[ref.StartByte:ref.EndByte]
		if string(raw) != ref.TargetText {
			t.Fatal("reference bytes")
		}
		if want, ok := expected[ref.TargetText]; ok && ref.Kind == "call" {
			if ref.Resolution != p.Exact {
				t.Fatal("not statically bound", ref)
			}
			target := byKey[ref.TargetKey]
			if want == "A" || want == "B" || want == "Runner" {
				if target.Receiver != want {
					t.Fatal("wrong dispatch target", ref, target)
				}
			} else if target.ShortName != want {
				t.Fatal("wrong exact", ref, target)
			}
			found[ref.TargetText] = true
		}
		if ref.Kind == "indirect_call" && ref.Resolution == p.Exact {
			t.Fatal("runtime function value claimed exact")
		}
		if ref.Kind == "builtin" || ref.Kind == "conversion" {
			if ref.Kind == "builtin" && ref.TargetKey != "" {
				t.Fatal("builtin project target")
			}
		}
	}
	if len(found) != len(expected) {
		t.Fatal("missing bindings", found)
	}
	if r.Stats.TypesComplete != 2 || r.Stats.TypesPartial != 1 {
		t.Fatal("type groups", r.Stats)
	}
	again := analyze(t, files)
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(again)
	if !bytes.Equal(a, b) {
		t.Fatal("nondeterministic results")
	}
	t.Logf("fixture stats=%+v", r.Stats)
}
func TestBuildUncertaintyFallbackAndPhysicalBytes(t *testing.T) {
	files := makeFiles(map[string]string{"ok/a.go": "\xef\xbb\xbfpackage demo\r\n// 中文😀\r\n//line fake.go:900\r\nfunc A(){B()}\r\nfunc B(){}", "other-platform/a_illumos.go": "package demo\nfunc A(){B()}\nfunc B(){}", "ignored/_file.go": "package demo\nfunc A(){B()}\nfunc B(){}", "build/a_linux.go": "package demo\nfunc A(){B()}\nfunc B(){}", "tag/a.go": "//go:build custom\n\npackage demo\nfunc A(){B()}\nfunc B(){}", "tests/a_test.go": "package demo_test\nfunc A(){B()}\nfunc B(){}", "broken/a.go": "package bad\nfunc Broken( {", "broken/b.go": "package bad\nfunc A(){B()}\nfunc B(){}", "other.py": "def f(): pass", "other.js": "function f() {}", "README.md": "# project"})
	excluded := p.ProjectFile{FileID: 99, VersionID: 7, Path: ".env", PathHash: p.HashBytes([]byte(".env")), Disposition: p.Excluded, ParseStatus: p.ParseSkipped}
	reason := "sensitive_path"
	excluded.ExclusionReason = &reason
	files = append(files, excluded)
	r := analyze(t, files)
	if r.Stats.SyntaxFallback != 1 || r.Stats.TextFallback != 3 || r.Stats.ExcludedFiles != 1 {
		t.Fatal(r.Stats)
	}
	for _, ps := range r.Symbols {
		var name string
		for _, f := range files {
			if f.FileID == ps.Symbol.FileID {
				name = f.Path
			}
		}
		if name == "broken/a.go" || name == "other.py" || name == ".env" {
			t.Fatal("fallback generated symbols")
		}
		if name == "ok/a.go" {
			raw := source(files, ps.Symbol.FileID)
			if ps.Symbol.ShortName == "A" {
				expected := bytes.Index(raw, []byte("func A"))
				if ps.Symbol.StartByte != uint64(expected) || string(raw[ps.Symbol.StartByte:ps.Symbol.EndByte]) != "func A(){B()}" {
					t.Fatal("physical offset", ps)
				}
			}
		}
	}
	for _, ref := range r.References {
		if ref.TargetText != "B" || ref.Kind != "call" {
			continue
		}
		var name string
		for _, f := range files {
			if f.FileID == ref.FileID {
				name = f.Path
			}
		}
		if name == "ok/a.go" {
			if ref.Resolution != p.Exact {
				t.Fatal(ref)
			}
		} else if ref.Resolution == p.Exact {
			t.Fatal("unsafe build exact", name, ref)
		}
	}
	files[0].RawContent[0] ^= 1
	if _, _, e := Analyze(context.Background(), 7, p.HashBytes([]byte("x")), files); e == nil {
		t.Fatal("corruption treated as fallback")
	}
}
func TestRealSourceAnalysis(t *testing.T) {
	names := []string{"api/handler/interview/mianshi/engine.go", "api/handler/interview/mianshi/types.go", "chatApp/agent_service/fact/verification_route.go", "internal/service/interviewpersistence/service.go", "internal/service/knowledge/indexing/retrieval_sdk.go"}
	started := time.Now()
	inputs := map[string]string{}
	hashes := map[string]p.Hash{}
	for _, name := range names {
		b, e := os.ReadFile(filepath.Join("../../../../", name))
		if e != nil {
			t.Fatal(e)
		}
		inputs[name] = string(b)
		hashes[name] = p.HashBytes(b)
	}
	readDuration := time.Since(started)
	files := makeFiles(inputs)
	r, timing, e := Analyze(context.Background(), 7, p.HashBytes([]byte("real-fixture")), files)
	if e != nil {
		t.Fatal(e)
	}
	started = time.Now()
	for _, ps := range r.Symbols {
		s := ps.Symbol
		raw := source(files, s.FileID)
		if s.EndByte > uint64(len(raw)) || s.StartByte >= s.EndByte {
			t.Fatal("bad span")
		}
		span := raw[s.StartByte:s.EndByte]
		if s.Kind != "import" && !bytes.Contains(span, []byte(s.ShortName)) {
			t.Fatal("wrong symbol bytes", s)
		}
	}
	readback := time.Since(started)
	calls := 0
	for _, ref := range r.References {
		if ref.Kind == "call" || ref.Kind == "builtin" || ref.Kind == "conversion" || ref.Kind == "indirect_call" {
			calls++
		}
	}
	t.Logf("real hashes=%v stats=%+v ast_call_expressions=%d read=%v ast=%v symbols=%v types=%v readback=%v", hashes, r.Stats, calls, readDuration, timing.AST, timing.Symbols, timing.Types, readback)
	if r.Stats.ASTFiles != 5 || r.Stats.SyntaxFallback != 0 {
		t.Fatal(r.Stats)
	}
}

func TestEmptyReceiverFileFallback(t *testing.T) {
	bad := "package p\nfunc () F() {}\n"
	fs := token.NewFileSet()
	tree, err := parser.ParseFile(fs, "a_bad.go", []byte(bad), parser.ParseComments|parser.AllErrors)
	if err != nil {
		t.Fatal(err)
	}
	decl := tree.Decls[0].(*ast.FuncDecl)
	t.Logf("toolchain=%s ParseFile_error=%v receiver_fields=%d", runtime.Version(), err, len(decl.Recv.List))
	files := makeFiles(map[string]string{"a_bad.go": bad, "b_good.go": "package p\nfunc A(){B()}\nfunc B(){}"})
	originals := map[uint64][]byte{}
	for _, f := range files {
		originals[f.FileID] = append([]byte(nil), f.RawContent...)
	}
	result := analyze(t, files)
	if result.Stats.SyntaxFallback != 1 || result.Stats.ASTFiles != 1 {
		t.Fatal(result.Stats)
	}
	badID := files[0].FileID
	goodID := files[1].FileID
	if result.Files[0].FileID != badID || result.Files[0].Status != p.ParseFallback || result.Files[1].Status != p.ParseParsed {
		t.Fatal(result.Files)
	}
	goodSymbols := 0
	for _, s := range result.Symbols {
		if s.Symbol.FileID == badID {
			t.Fatal("partial bad-file symbol retained")
		}
		if s.Symbol.FileID == goodID {
			goodSymbols++
		}
	}
	if goodSymbols != 3 {
		t.Fatal("valid sibling not parsed", goodSymbols)
	}
	found := false
	for _, ref := range result.References {
		if ref.FileID == badID {
			t.Fatal("bad-file reference retained")
		}
		if ref.Kind == "call" && ref.TargetText == "B" {
			found = true
			if ref.Resolution == p.Exact {
				t.Fatal("invalid sibling did not downgrade binding")
			}
		}
	}
	if !found {
		t.Fatal("valid sibling call missing")
	}
	diagnosed := false
	for _, d := range result.Diagnostics {
		if d.FileID == badID && d.Category == "go_syntax_fallback" {
			diagnosed = true
		}
	}
	if !diagnosed {
		t.Fatal("no fallback diagnostic")
	}
	for _, f := range files {
		if !bytes.Equal(f.RawContent, originals[f.FileID]) {
			t.Fatal("raw bytes changed")
		}
	}
}

func TestRawImportCRPhysicalSpan(t *testing.T) {
	raw := []byte("package p\r\nimport `foo\rbar`\r\n")
	fs := token.NewFileSet()
	tree, err := parser.ParseFile(fs, "raw.go", raw, parser.ParseComments|parser.AllErrors)
	if err != nil {
		t.Fatal(err)
	}
	spec := tree.Imports[0]
	tf := fs.File(spec.Pos())
	start, end := tf.Offset(spec.Pos()), tf.Offset(spec.End())
	t.Logf("toolchain=%s raw_hex=%x AST_value=%q AST_span=[%d,%d) AST_readback=%q", runtime.Version(), raw, spec.Path.Value, start, end, raw[start:end])
	files := makeFiles(map[string]string{"raw.go": string(raw)})
	result := analyze(t, files)
	found := false
	want := []byte("`foo\rbar`")
	for _, s := range result.Symbols {
		if s.Symbol.Kind == "import" {
			found = true
			got := files[0].RawContent[s.Symbol.StartByte:s.Symbol.EndByte]
			if !bytes.Equal(got, want) {
				t.Fatalf("physical import bytes=%q want=%q", got, want)
			}
			if s.Symbol.StartByte != uint64(bytes.Index(raw, want)) {
				t.Fatal("wrong import start")
			}
		}
	}
	if !found {
		t.Fatal("no import symbol")
	}
	if !bytes.Equal(files[0].RawContent, raw) {
		t.Fatal("original CR changed")
	}
}
