package parsing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const Profile = "go-ast-types-v1:go1.24-amd64:dir-package:no-imports:conservative-build:text-v1"

type Timings struct{ Read, AST, Symbols, Types, Persist, Readback time.Duration }
type unit struct {
	file    p.ProjectFile
	ast     *ast.File
	pkg     string
	symbols map[*ast.Ident]string
	unsafe  bool
}

func span(fs *token.FileSet, f p.ProjectFile, start, end token.Pos) (p.ByteSpan, error) {
	if !start.IsValid() || !end.IsValid() {
		return p.ByteSpan{}, p.ErrInvalid
	}
	tf := fs.File(start)
	if tf == nil || tf.Name() != f.Path || fs.File(end) != tf {
		return p.ByteSpan{}, p.ErrInvalid
	}
	s, e := tf.Offset(start), tf.Offset(end)
	if s < 0 || e <= s || e > len(f.RawContent) || !utf8.Valid(f.RawContent[s:e]) {
		return p.ByteSpan{}, p.ErrInvalid
	}
	return p.ByteSpan{StartByte: uint64(s), EndByte: uint64(e)}, nil
}
func display(fs *token.FileSet, n ast.Node) string {
	var b bytes.Buffer
	if n == nil {
		return ""
	}
	_ = printer.Fprint(&b, fs, n)
	return b.String()
}

// Module labels are hints from the nearest simple module directive, never an
// importer route. Ambiguous/complex go.mod syntax falls back to an explicit local
// directory/package identity; replace directives are never interpreted.
func moduleIdentity(files []p.ProjectFile, dir, pkg string) string {
	var nearest *p.ProjectFile
	for i := range files {
		f := &files[i]
		base := path.Dir(f.Path)
		if f.Disposition != p.Included || path.Base(f.Path) != "go.mod" || base != "." && dir != base && !strings.HasPrefix(dir, base+"/") {
			continue
		}
		if nearest == nil || len(base) > len(path.Dir(nearest.Path)) {
			nearest = f
		}
	}
	local := "local:" + dir + ":" + pkg
	if nearest == nil {
		return local
	}
	text := string(nearest.RawContent)
	if strings.Contains(text, "/*") {
		return local
	}
	module := ""
	directives := 0
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "module" {
			continue
		}
		directives++
		if len(fields) < 2 || len(fields) > 2 && !strings.HasPrefix(fields[2], "//") {
			return local
		}
		module = fields[1]
		if strings.HasPrefix(module, "\"") {
			v, e := strconv.Unquote(module)
			if e != nil {
				return local
			}
			module = v
		}
	}
	if directives != 1 || module == "" || strings.ContainsAny(module, "\\:@ \t") || strings.HasPrefix(module, "/") || path.Clean(module) != module {
		return local
	}
	for _, part := range strings.Split(module, "/") {
		if part == "." || part == ".." {
			return local
		}
	}
	base := path.Dir(nearest.Path)
	rel := dir
	if base != "." {
		rel = strings.TrimPrefix(strings.TrimPrefix(dir, base), "/")
	}
	if rel == "." {
		rel = ""
	}
	return "module:" + module + "/" + rel + "|" + local
}
func buildUncertain(f p.ProjectFile) bool {
	if bytes.Contains(f.RawContent, []byte("//go:build")) || bytes.Contains(f.RawContent, []byte("// +build")) {
		return true
	}
	base := strings.TrimSuffix(path.Base(f.Path), ".go")
	if strings.HasPrefix(base, "_") || strings.HasPrefix(base, ".") {
		return true
	}
	if strings.HasSuffix(base, "_test") {
		return true
	}
	for _, part := range strings.Split(base, "_") {
		switch part {
		case "linux", "windows", "darwin", "dragonfly", "illumos", "freebsd", "openbsd", "netbsd", "android", "ios", "aix", "solaris", "plan9", "js", "wasip1", "amd64", "386", "arm", "arm64", "ppc64", "ppc64le", "riscv64", "s390x", "wasm", "mips", "mipsle", "mips64", "mips64le", "loong64":
			return true
		}
	}
	return false
}

// Analyze accepts already verified frozen records, but also validates their bytes.
// It never reads host files, executes input or loads dependencies/build caches.
func Analyze(ctx context.Context, version uint64, manifest p.Hash, files []p.ProjectFile) (p.ParseResult, Timings, error) {
	result := p.ParseResult{ManifestHash: manifest, Profile: Profile, Stats: p.ParseStats{SymbolKinds: map[string]int{}}}
	var timing Timings
	if version == 0 || !manifest.Valid() {
		return result, timing, p.ErrInvalid
	}
	ordered := append([]p.ProjectFile(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })
	fs := token.NewFileSet()
	units := []*unit{}
	badDirs := map[string]bool{}
	for _, f := range ordered {
		if e := ctx.Err(); e != nil {
			return p.ParseResult{}, timing, e
		}
		if f.VersionID != version || f.Validate() != nil {
			return p.ParseResult{}, timing, p.ErrInvalid
		}
		if f.Disposition == p.Excluded {
			result.Stats.ExcludedFiles++
			result.Files = append(result.Files, p.ParsedFile{FileID: f.FileID, Status: p.ParseSkipped})
			continue
		}
		result.Stats.IncludedFiles++
		if !strings.HasSuffix(f.Path, ".go") {
			result.Stats.TextFallback++
			result.Files = append(result.Files, p.ParsedFile{FileID: f.FileID, Status: p.ParseFallback})
			continue
		}
		result.Stats.GoFiles++
		started := time.Now()
		a, e := parser.ParseFile(fs, f.Path, f.RawContent, parser.ParseComments|parser.AllErrors)
		timing.AST += time.Since(started)
		// ParseFile accepts an empty receiver list. Reject it before retaining
		// any structure from this file or passing it to go/types.
		if e == nil {
			for _, decl := range a.Decls {
				if d, ok := decl.(*ast.FuncDecl); ok && d.Recv != nil && len(d.Recv.List) == 0 {
					e = scanner.ErrorList{&scanner.Error{Pos: fs.PositionFor(d.Recv.Pos(), false), Msg: "empty receiver"}}
					break
				}
			}
		}
		if e != nil {
			result.Stats.SyntaxFallback++
			badDirs[path.Dir(f.Path)] = true
			result.Files = append(result.Files, p.ParsedFile{FileID: f.FileID, Status: p.ParseFallback})
			offset := 0
			if list, ok := e.(scanner.ErrorList); ok && len(list) > 0 {
				offset = list[0].Pos.Offset
			}
			result.Diagnostics = append(result.Diagnostics, p.ParseDiagnostic{FileID: f.FileID, Offset: offset, Category: "go_syntax_fallback"})
			continue
		}
		result.Stats.ASTFiles++
		result.Files = append(result.Files, p.ParsedFile{FileID: f.FileID, Status: p.ParseParsed})
		u := &unit{file: f, ast: a, pkg: moduleIdentity(ordered, path.Dir(f.Path), a.Name.Name), symbols: map[*ast.Ident]string{}, unsafe: buildUncertain(f)}
		units = append(units, u)
	}
	started := time.Now()
	for _, u := range units {
		add := func(node ast.Node, id *ast.Ident, name, receiver, kind, signature, parent string) (string, error) {
			end := node.End()
			// BasicLit.Value drops CR bytes from raw strings, so ImportSpec.End
			// may precede the physical closing backtick. Scan the immutable
			// literal bytes instead; aliases remain part of the symbol span.
			if spec, ok := node.(*ast.ImportSpec); ok {
				tf := fs.File(spec.Path.Pos())
				if tf == nil || tf.Name() != u.file.Path {
					return "", p.ErrInvalid
				}
				start := tf.Offset(spec.Path.Pos())
				if start >= len(u.file.RawContent) {
					return "", p.ErrInvalid
				}
				if u.file.RawContent[start] == '`' {
					closing := bytes.IndexByte(u.file.RawContent[start+1:], '`')
					if closing < 0 {
						return "", p.ErrInvalid
					}
					end = tf.Pos(start + closing + 2)
				}
			}
			sp, e := span(fs, u.file, node.Pos(), end)
			if e != nil {
				return "", e
			}
			identity, _ := json.Marshal([]any{"symbol-v1", manifest, u.file.Path, sp.StartByte, sp.EndByte, kind})
			key := string(p.HashBytes(identity))
			qualified := fmt.Sprintf("v%d|%s|%s|%s|%s|%d", version, u.pkg, receiver, kind, name, sp.StartByte)
			result.Symbols = append(result.Symbols, p.ParsedSymbol{Key: key, ParentKey: parent, Symbol: p.Symbol{VersionID: version, FileID: u.file.FileID, Kind: kind, ShortName: name, QualifiedName: qualified, Receiver: receiver, Signature: signature, ByteSpan: sp}})
			result.Stats.SymbolKinds[kind]++
			if id != nil {
				u.symbols[id] = key
			}
			return key, nil
		}
		if _, e := add(u.ast.Name, u.ast.Name, u.ast.Name.Name, "", "package", u.ast.Name.Name, ""); e != nil {
			return p.ParseResult{}, timing, e
		}
		for _, decl := range u.ast.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				receiver, kind := "", "function"
				if d.Recv != nil {
					receiver = display(fs, d.Recv.List[0].Type)
					kind = "method"
				}
				signature := d.Name.Name + strings.TrimPrefix(display(fs, d.Type), "func")
				if _, e := add(d, d.Name, d.Name.Name, receiver, kind, signature, ""); e != nil {
					return p.ParseResult{}, timing, e
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.ImportSpec:
						name := s.Path.Value
						if s.Name != nil {
							name = s.Name.Name + " " + name
						}
						if _, e := add(s, s.Name, name, "", "import", display(fs, s), ""); e != nil {
							return p.ParseResult{}, timing, e
						}
					case *ast.TypeSpec:
						kind := "type"
						switch s.Type.(type) {
						case *ast.StructType:
							kind = "struct"
						case *ast.InterfaceType:
							kind = "interface"
						}
						key, e := add(s, s.Name, s.Name.Name, "", kind, display(fs, s), "")
						if e != nil {
							return p.ParseResult{}, timing, e
						}
						if it, ok := s.Type.(*ast.InterfaceType); ok {
							for _, field := range it.Methods.List {
								if _, ok := field.Type.(*ast.FuncType); !ok {
									continue
								}
								for _, name := range field.Names {
									sig := name.Name + strings.TrimPrefix(display(fs, field.Type), "func")
									if _, e := add(field, name, name.Name, s.Name.Name, "interface_method", sig, key); e != nil {
										return p.ParseResult{}, timing, e
									}
								}
							}
						}
					case *ast.ValueSpec:
						kind := "variable"
						if d.Tok == token.CONST {
							kind = "constant"
						}
						for _, name := range s.Names {
							if _, e := add(name, name, name.Name, "", kind, display(fs, s), ""); e != nil {
								return p.ParseResult{}, timing, e
							}
						}
					}
				}
			}
		}
	}
	timing.Symbols = time.Since(started)
	result.Stats.Symbols = len(result.Symbols)
	started = time.Now()
	if e := analyzeTypes(ctx, fs, units, badDirs, &result); e != nil {
		return p.ParseResult{}, timing, e
	}
	timing.Types = time.Since(started)
	result.Stats.References = len(result.References)
	for _, ref := range result.References {
		switch ref.Resolution {
		case p.Exact:
			result.Stats.Exact++
		case p.Candidate:
			result.Stats.Candidate++
		case p.Unresolved:
			result.Stats.Unresolved++
		}
	}
	return result, timing, nil
}
