package parsing

import (
	p "ai-eino-interview-agent/internal/domain/project"
	"context"
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"sort"
)

type closedImporter struct{}

func (closedImporter) Import(string) (*types.Package, error) {
	return nil, errors.New("dependency unavailable in snapshot-only analysis")
}
func baseExpr(e ast.Expr) ast.Expr {
	switch n := e.(type) {
	case *ast.ParenExpr:
		return baseExpr(n.X)
	case *ast.IndexExpr:
		return baseExpr(n.X)
	case *ast.IndexListExpr:
		return baseExpr(n.X)
	}
	return e
}
func analyzeTypes(ctx context.Context, fs *token.FileSet, units []*unit, badDirs map[string]bool, result *p.ParseResult) error {
	groups := map[string][]*unit{}
	for _, u := range units {
		groups[u.pkg] = append(groups[u.pkg], u)
	}
	names := make([]string, 0, len(groups))
	for k := range groups {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		if e := ctx.Err(); e != nil {
			return e
		}
		group := groups[name]
		asts := []*ast.File{}
		safe := true
		for _, u := range group {
			asts = append(asts, u.ast)
			if u.unsafe || badDirs[path.Dir(u.file.Path)] {
				safe = false
			}
		}
		info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Types: map[ast.Expr]types.TypeAndValue{}}
		errorsCount := 0
		cfg := types.Config{Importer: closedImporter{}, GoVersion: "go1.24", Sizes: types.SizesFor("gc", "amd64"), Error: func(err error) {
			errorsCount++
			if te, ok := err.(types.Error); ok {
				position := fs.PositionFor(te.Pos, false)
				for _, u := range group {
					if u.file.Path == position.Filename {
						result.Diagnostics = append(result.Diagnostics, p.ParseDiagnostic{FileID: u.file.FileID, Offset: position.Offset, Category: "type_error"})
						break
					}
				}
			}
		}}
		_, err := cfg.Check(name, fs, asts, info)
		complete := err == nil && errorsCount == 0 && safe
		if complete {
			result.Stats.TypesComplete++
		} else if len(info.Defs) > 0 {
			result.Stats.TypesPartial++
		} else {
			result.Stats.TypesIncomplete++
		}
		if !safe {
			for _, u := range group {
				result.Diagnostics = append(result.Diagnostics, p.ParseDiagnostic{FileID: u.file.FileID, Category: "build_context_uncertain"})
			}
		}
		objects := map[types.Object]string{}
		for _, u := range group {
			for id, key := range u.symbols {
				if obj := info.Defs[id]; obj != nil {
					objects[obj] = key
				}
			}
		}
		for _, u := range group {
			callIdentifiers := map[*ast.Ident]bool{}
			source := func(sp p.ByteSpan) string {
				key := ""
				var width uint64 = ^uint64(0)
				for _, s := range result.Symbols {
					if s.Symbol.FileID == u.file.FileID && (s.Symbol.Kind == "function" || s.Symbol.Kind == "method") && s.Symbol.StartByte <= sp.StartByte && s.Symbol.EndByte >= sp.EndByte && s.Symbol.EndByte-s.Symbol.StartByte < width {
						key = s.Key
						width = s.Symbol.EndByte - s.Symbol.StartByte
					}
				}
				return key
			}
			makeRef := func(node ast.Node, obj types.Object, kind string) (p.StaticReference, error) {
				sp, e := span(fs, u.file, node.Pos(), node.End())
				if e != nil {
					return p.StaticReference{}, e
				}
				ref := p.StaticReference{FileID: u.file.FileID, SourceKey: source(sp), TargetText: string(u.file.RawContent[sp.StartByte:sp.EndByte]), Kind: kind, ByteSpan: sp, Resolution: p.Unresolved}
				if key := objects[obj]; key != "" {
					ref.TargetKey = key
					ref.Resolution = p.Candidate
					if complete && kind != "indirect_call" {
						ref.Resolution = p.Exact
					}
				} else if obj == nil && kind == "call" {
					ref.Resolution = p.Candidate
				}
				return ref, nil
			}
			var failure error
			ast.Inspect(u.ast, func(node ast.Node) bool {
				if failure != nil {
					return false
				}
				if c, ok := node.(*ast.CallExpr); ok {
					expr := baseExpr(c.Fun)
					var obj types.Object
					switch n := expr.(type) {
					case *ast.Ident:
						obj = info.Uses[n]
						callIdentifiers[n] = true
					case *ast.SelectorExpr:
						obj = info.Uses[n.Sel]
						if sel := info.Selections[n]; sel != nil {
							obj = sel.Obj()
						}
						callIdentifiers[n.Sel] = true
					}
					kind := "call"
					if info.Types[c.Fun].IsType() {
						kind = "conversion"
					} else if _, ok := obj.(*types.Builtin); ok {
						kind = "builtin"
					} else if obj != nil {
						if _, ok := obj.(*types.Func); !ok {
							kind = "indirect_call"
						}
					}
					ref, e := makeRef(c.Fun, obj, kind)
					if e != nil {
						failure = e
						return false
					}
					result.References = append(result.References, ref)
				}
				return true
			})
			if failure != nil {
				return failure
			}
			// Ident references to actual project-level type/variable/constant/function
			// symbols; local variables/implicit/external objects are not fabricated IDs.
			ast.Inspect(u.ast, func(node ast.Node) bool {
				if failure != nil {
					return false
				}
				id, ok := node.(*ast.Ident)
				if !ok || callIdentifiers[id] {
					return true
				}
				obj := info.Uses[id]
				if objects[obj] == "" {
					return true
				}
				kind := "symbol_reference"
				if _, ok := obj.(*types.TypeName); ok {
					kind = "type_reference"
				}
				ref, e := makeRef(id, obj, kind)
				if e != nil {
					failure = e
					return false
				}
				result.References = append(result.References, ref)
				return true
			})
			if failure != nil {
				return failure
			}
		}
	}
	// Group traversal is deterministic; normalize references into file/byte order.
	sort.SliceStable(result.References, func(i, j int) bool {
		a, b := result.References[i], result.References[j]
		if a.FileID != b.FileID {
			return a.FileID < b.FileID
		}
		if a.StartByte != b.StartByte {
			return a.StartByte < b.StartByte
		}
		return a.Kind < b.Kind
	})
	return ctx.Err()
}
