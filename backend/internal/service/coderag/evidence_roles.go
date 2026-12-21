package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	p "ai-eino-interview-agent/internal/domain/project"
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const exactCallRole = "exact_static_call_expression"

type evidenceSyntax struct {
	functions      map[uint64]*ast.FuncDecl
	types          map[uint64]*ast.TypeSpec
	calls          map[p.ByteSpan]p.ByteSpan
	testingAliases map[string]bool
	imports        map[string]string
	file           *token.File
	raw            []byte
	values         map[uint64]*ast.ValueSpec
}

func (s evidenceSyntax) span(start, end token.Pos) p.ByteSpan {
	return p.ByteSpan{StartByte: uint64(s.file.Offset(start)), EndByte: uint64(s.file.Offset(end))}
}

func readEvidenceSyntax(ctx context.Context, file p.ProjectFile) (evidenceSyntax, error) {
	fs := token.NewFileSet()
	tree, err := parser.ParseFile(fs, file.Path, file.RawContent, 0)
	if err != nil {
		return evidenceSyntax{}, d.ErrIntegrity
	}
	s := evidenceSyntax{
		functions: map[uint64]*ast.FuncDecl{}, types: map[uint64]*ast.TypeSpec{}, calls: map[p.ByteSpan]p.ByteSpan{},
		testingAliases: map[string]bool{}, imports: map[string]string{}, file: fs.File(tree.Pos()), raw: file.RawContent,
		values: map[uint64]*ast.ValueSpec{},
	}
	for _, imp := range tree.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err == nil && (path == "fmt" || path == "errors") {
			alias := path
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			if alias != "_" && alias != "." {
				s.imports[alias] = path
			}
		}
		if imp.Path.Value == "\"testing\"" {
			alias := "testing"
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			s.testingAliases[alias] = true
		}
	}
	ast.Inspect(tree, func(node ast.Node) bool {
		if ctx.Err() != nil {
			return false
		}
		switch n := node.(type) {
		case *ast.FuncDecl:
			s.functions[s.span(n.Pos(), n.End()).StartByte] = n
		case *ast.TypeSpec:
			s.types[s.span(n.Pos(), n.End()).StartByte] = n
		case *ast.ValueSpec:
			for _, name := range n.Names {
				s.values[uint64(s.file.Offset(name.Pos()))] = n
			}
		case *ast.CallExpr:
			s.calls[s.span(n.Fun.Pos(), n.Fun.End())] = s.span(n.Pos(), n.End())
		}
		return true
	})
	return s, ctx.Err()
}

func (x evidenceStructure) identifyRoles(ctx context.Context, candidates []*evidenceCandidate, explicit map[uint64]bool, required []d.EvidenceRole) error {
	parsed := map[uint64]evidenceSyntax{}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		file := x.byFile[c.evidence.Location.FileID]
		if !strings.EqualFold(file.Language, "go") || file.ParseStatus != p.ParseParsed || len(c.related) == 0 {
			continue
		}
		s, ok := parsed[file.FileID]
		if !ok {
			var err error
			s, err = readEvidenceSyntax(ctx, file)
			if err != nil {
				return err
			}
			parsed[file.FileID] = s
		}
		loc := c.evidence.Location.ByteSpan
		add := func(role d.EvidenceRole, span p.ByteSpan, symbol, occ uint64, rule string) {
			if covers(loc, span) {
				c.evidence.Roles = append(c.evidence.Roles, d.EvidenceRoleAnchor{Role: role, Span: span, SymbolID: symbol, OccurrenceID: occ, Rule: rule})
			}
		}
		for _, sym := range x.definitions[file.FileID] {
			if !c.related[sym.SymbolID] || !overlap(loc, sym.ByteSpan) {
				continue
			}
			targetSpan := sym.ByteSpan
			switch sym.Kind {
			case "function", "method":
				fn := s.functions[sym.StartByte]
				if fn == nil || fn.Name.Name != sym.ShortName || s.span(fn.Pos(), fn.End()) != sym.ByteSpan {
					return d.ErrIntegrity
				}
				add(d.Definition, sym.ByteSpan, sym.SymbolID, 0, "complete_go_declaration")
				if fn.Body != nil {
					add(d.Implementation, sym.ByteSpan, sym.SymbolID, 0, "go_declaration_with_body")
					if strings.HasSuffix(file.Path, "_test.go") && s.isTest(fn) && x.specialRelated(c, sym.SymbolID, explicit) {
						add(d.Test, sym.ByteSpan, sym.SymbolID, 0, "go_testing_t_declaration")
					}
					s.branches(ctx, fn, sym.SymbolID, func(anchor d.EvidenceRoleAnchor) {
						if containsRole(c.evidence, anchor) {
							c.evidence.Roles = append(c.evidence.Roles, anchor)
						}
					})
				}
			case "struct", "interface", "type":
				ts := s.types[sym.StartByte]
				if ts == nil || ts.Name.Name != sym.ShortName || s.span(ts.Pos(), ts.End()) != sym.ByteSpan {
					return d.ErrIntegrity
				}
				add(d.Definition, sym.ByteSpan, sym.SymbolID, 0, "complete_go_declaration")
				if x.specialRelated(c, sym.SymbolID, explicit) {
					s.configFields(ts, sym.SymbolID, add)
				}
			case "constant", "variable":
				v := s.values[sym.StartByte]
				if v == nil {
					return d.ErrIntegrity
				}
				end := v.End()
				if len(v.Values) > 0 {
					if literal, ok := v.Values[len(v.Values)-1].(*ast.BasicLit); ok {
						end = s.literalEnd(literal)
					}
				}
				targetSpan = s.span(v.Pos(), end)
				add(d.Definition, targetSpan, sym.SymbolID, 0, "complete_go_value_spec")
			case "interface_method":
				add(d.Definition, sym.ByteSpan, sym.SymbolID, 0, "persisted_interface_method")
			}
			if explicit[sym.SymbolID] && covers(loc, targetSpan) {
				c.targets[sym.SymbolID] = true
				c.evidence.Targets = append(c.evidence.Targets, d.EvidenceTargetAnchor{SymbolID: sym.SymbolID, Span: targetSpan})
			}
		}
		for _, o := range x.occurrencesByFile[file.FileID] {
			if err := ctx.Err(); err != nil {
				return err
			}
			target := idOf(o.TargetSymbolID)
			if o.Resolution != p.Exact || target == 0 || (!c.related[idOf(o.SourceSymbolID)] && !c.related[target] && !explicit[target]) || !covers(loc, o.ByteSpan) {
				continue
			}
			// Target coverage can be a statically bound reference. A Call role
			// requires the actual invocation expression and its resolution.
			if explicit[target] && !slices.Contains(required, d.Definition) && !slices.Contains(required, d.Implementation) {
				c.targets[target] = true
				c.evidence.Targets = append(c.evidence.Targets, d.EvidenceTargetAnchor{SymbolID: target, OccurrenceID: o.OccurrenceID, Span: o.ByteSpan})
			}
			if o.Kind == "call" {
				call, exists := s.calls[o.ByteSpan]
				if !exists {
					return d.ErrIntegrity
				}
				if covers(loc, call) {
					c.evidence.Roles = append(c.evidence.Roles, d.EvidenceRoleAnchor{
						Role: d.Call, Span: call, SymbolID: target, OccurrenceID: o.OccurrenceID,
						Rule: exactCallRole, CallSourceSymbolID: idOf(o.SourceSymbolID),
					})
				}
			}
		}
	}
	return ctx.Err()
}

// effectiveRole uses authoritative source anchors for both selection and coverage.
// A query without explicit targets retains the original structural interpretation.
func effectiveRole(e d.CodeEvidence, role d.EvidenceRoleAnchor, targets []d.EvidenceTarget) (bool, []uint64) {
	if !containsRole(e, role) {
		return false, nil
	}
	var bound []uint64
	for _, target := range targets {
		if target.SymbolID != 0 && !slices.Contains(bound, target.SymbolID) && roleBindsTarget(e, role, target.SymbolID) {
			bound = append(bound, target.SymbolID)
		}
	}
	return len(targets) == 0 || len(bound) > 0, bound
}

func containsRole(e d.CodeEvidence, role d.EvidenceRoleAnchor) bool {
	if len(e.Source) == 0 || role.Span.StartByte >= role.Span.EndByte || !covers(e.Location.ByteSpan, role.Span) {
		return false
	}
	if role.ActionSpan != (p.ByteSpan{}) &&
		(role.ActionSpan.StartByte >= role.ActionSpan.EndByte || !covers(role.Span, role.ActionSpan)) {
		return false
	}
	closure := role.Closure
	return closure == (d.EvidenceClosure{}) || covers(e.Location.ByteSpan, closure.Span) && covers(closure.Span, role.Span) &&
		(closure.CallSpan == (p.ByteSpan{}) || covers(e.Location.ByteSpan, closure.CallSpan) && covers(closure.CallSpan, closure.Span))
}

func isExactCall(role d.EvidenceRoleAnchor) bool {
	return role.Role == d.Call && role.Rule == exactCallRole && role.OccurrenceID != 0 && role.SymbolID != 0
}

func roleBindsTarget(e d.CodeEvidence, role d.EvidenceRoleAnchor, target uint64) bool {
	if role.Role == d.Call {
		return isExactCall(role) && (role.SymbolID == target || role.CallSourceSymbolID == target)
	}
	if role.SymbolID == target {
		return true
	}
	switch role.Role {
	case d.Test:
		return slices.ContainsFunc(e.Roles, func(call d.EvidenceRoleAnchor) bool {
			return isExactCall(call) && call.CallSourceSymbolID == role.SymbolID && call.SymbolID == target &&
				containsRole(e, call) && covers(role.Span, call.Span)
		})
	case d.Configuration:
		return slices.ContainsFunc(e.Relations, func(relation d.EvidenceRelation) bool {
			o := relation.Occurrence
			return o.Resolution == p.Exact && o.Kind == "type_reference" &&
				idOf(o.SourceSymbolID) == target && idOf(o.TargetSymbolID) == role.SymbolID
		})
	}
	return false
}

func (x evidenceStructure) specialRelated(c *evidenceCandidate, symbol uint64, explicit map[uint64]bool) bool {
	if explicit[symbol] {
		return true
	}
	for _, r := range c.evidence.Relations {
		if r.Occurrence.Resolution == p.Exact &&
			(idOf(r.Occurrence.SourceSymbolID) == symbol || idOf(r.Occurrence.TargetSymbolID) == symbol) {
			return true
		}
	}
	for _, o := range x.outgoing[symbol] {
		if o.Resolution == p.Exact && o.Kind == "call" && explicit[idOf(o.TargetSymbolID)] && covers(c.evidence.Location.ByteSpan, o.ByteSpan) {
			return true
		}
	}
	return false
}

type roleAdder func(d.EvidenceRole, p.ByteSpan, uint64, uint64, string)

func (s evidenceSyntax) isTest(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Type.Results != nil || !strings.HasPrefix(fn.Name.Name, "Test") ||
		fn.Type.Params.NumFields() != 1 || len(fn.Body.List) == 0 {
		return false
	}
	if r, _ := utf8.DecodeRuneInString(strings.TrimPrefix(fn.Name.Name, "Test")); unicode.IsLower(r) {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := ptr.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "T" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && s.testingAliases[pkg.Name]
}

// Go's AST drops CR bytes from raw literal values. Use the physical end.
func (s evidenceSyntax) literalEnd(literal *ast.BasicLit) token.Pos {
	if literal.Kind == token.STRING && literal.Value[0] == 0x60 {
		start := s.file.Offset(literal.Pos())
		if end := bytes.IndexByte(s.raw[start+1:], 0x60); end >= 0 {
			return literal.Pos() + token.Pos(end+2)
		}
	}
	return literal.End()
}

func (s evidenceSyntax) configFields(ts *ast.TypeSpec, symbol uint64, add roleAdder) {
	st, ok := ts.Type.(*ast.StructType)
	if !ok {
		return
	}
	for _, field := range st.Fields.List {
		if field.Tag == nil {
			continue
		}
		value, err := strconv.Unquote(field.Tag.Value)
		if err != nil {
			continue
		}
		tag := reflect.StructTag(value)
		for _, key := range []string{"env", "envconfig", "mapstructure"} {
			if v := tag.Get(key); v != "" && v != "-" {
				add(d.Configuration, s.span(field.Pos(), s.literalEnd(field.Tag)), symbol, 0, "go_configuration_binding_tag")
				break
			}
		}
	}
}
