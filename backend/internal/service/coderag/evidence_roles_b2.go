package coderag

import (
	d "ai-eino-interview-agent/internal/domain/coderag"
	"context"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

func (s evidenceSyntax) branches(ctx context.Context, fn *ast.FuncDecl, symbol uint64, emit func(d.EvidenceRoleAnchor)) {
	var stack []ast.Node
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ctx.Err() != nil {
			return false
		}
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch stmt := n.(type) {
		case *ast.IfStmt:
			closure, body := s.enclosingClosure(stack, fn.Body)
			emit(d.EvidenceRoleAnchor{Role: d.Condition, Span: s.span(stmt.If, stmt.Body.Lbrace+1), SymbolID: symbol, Rule: "go_if_header", Closure: closure})
			guarded := nonnilGuard(stmt)
			if guarded == nil {
				break
			}
			branch := s.span(stmt.If, stmt.Body.Rbrace+1)
			if closure == (d.EvidenceClosure{}) {
				rule, ret := s.guardedReturn(fn.Type, stmt, guarded)
				if ret != nil {
					anchor := d.EvidenceRoleAnchor{Role: d.Exception, Span: branch, SymbolID: symbol, Rule: rule}
					if rule != "go_nonnil_error_return" {
						anchor.ActionSpan = s.span(ret.Pos(), ret.End())
					}
					emit(anchor)
				}
			}
			if s.isErrorObject(guarded.Obj) {
				for _, action := range failureStates(body, stmt) {
					span := s.span(action.statement.Pos(), action.statement.End())
					emit(d.EvidenceRoleAnchor{Role: d.Exception, Span: s.span(action.initial.Pos(), s.stateConsumptionEnd(action.consumer)),
						SymbolID: symbol, Rule: "go_nonnil_error_failure_state", Closure: closure, ActionSpan: span})
				}
			}
		case *ast.ForStmt:
			if stmt.Cond != nil {
				closure, _ := s.enclosingClosure(stack, fn.Body)
				emit(d.EvidenceRoleAnchor{Role: d.Condition, Span: s.span(stmt.For, stmt.Body.Lbrace+1), SymbolID: symbol, Rule: "go_for_condition", Closure: closure})
			}
		case *ast.SwitchStmt:
			if stmt.Tag != nil {
				closure, _ := s.enclosingClosure(stack, fn.Body)
				emit(d.EvidenceRoleAnchor{Role: d.Condition, Span: s.span(stmt.Switch, stmt.Body.Lbrace+1), SymbolID: symbol, Rule: "go_switch_header", Closure: closure})
			}
		}
		return true
	})
}

func (s evidenceSyntax) enclosingClosure(stack []ast.Node, body *ast.BlockStmt) (d.EvidenceClosure, *ast.BlockStmt) {
	for i := len(stack) - 2; i >= 0; i-- {
		literal, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		result := d.EvidenceClosure{Span: s.span(literal.Pos(), literal.End()), Use: "value"}
		// Only the call that directly contains the literal can associate it.
		j := i - 1
		for j >= 0 {
			if _, paren := stack[j].(*ast.ParenExpr); !paren {
				break
			}
			j--
		}
		if j < 0 {
			return result, literal.Body
		}
		call, ok := stack[j].(*ast.CallExpr)
		if !ok {
			return result, literal.Body
		}
		result.Use = "call_argument"
		if ast.Unparen(call.Fun) == literal {
			result.Use = "direct_call"
		}
		if j > 0 {
			switch stack[j-1].(type) {
			case *ast.DeferStmt:
				result.Use = "defer_" + result.Use
			case *ast.GoStmt:
				result.Use = "go_" + result.Use
			}
		}
		result.CallSpan = s.span(call.Pos(), call.End())
		return result, literal.Body
	}
	return d.EvidenceClosure{}, body
}

func nonnilGuard(stmt *ast.IfStmt) *ast.Ident {
	check, ok := ast.Unparen(stmt.Cond).(*ast.BinaryExpr)
	if !ok || check.Op != token.NEQ {
		return nil
	}
	left, lok := ast.Unparen(check.X).(*ast.Ident)
	right, rok := ast.Unparen(check.Y).(*ast.Ident)
	if !lok || !rok {
		return nil
	}
	if left.Name == "nil" {
		left, right = right, left
	}
	if right.Name != "nil" || right.Obj != nil || left.Obj == nil {
		return nil
	}
	return left
}

func (s evidenceSyntax) guardedReturn(fn *ast.FuncType, stmt *ast.IfStmt, guarded *ast.Ident) (string, *ast.ReturnStmt) {
	if fn.Results == nil {
		return "", nil
	}
	guardChanged := false
	for _, child := range stmt.Body.List {
		ret, ok := child.(*ast.ReturnStmt)
		if !ok && !guardChanged {
			guardChanged = assignsObject(child, guarded.Obj)
		}
		if !ok || fn.Results.NumFields() != len(ret.Results) {
			continue
		}
		for i, expr := range ret.Results {
			if !errorResult(fn, i) {
				continue
			}
			if id, ok := ast.Unparen(expr).(*ast.Ident); ok && id.Obj == guarded.Obj {
				return "go_nonnil_error_return", ret
			}
			if !guardChanged && s.isErrorObject(guarded.Obj) && s.wrapsError(expr, guarded.Obj) {
				return "go_nonnil_wrapped_error_return", ret
			}
		}
	}
	return "", nil
}

func errorResult(fn *ast.FuncType, slot int) bool {
	if fn.Results == nil {
		return false
	}
	for _, result := range fn.Results.List {
		n := max(1, len(result.Names))
		if slot < n {
			return builtinError(result.Type)
		}
		slot -= n
	}
	return false
}

func builtinError(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "error" && id.Obj == nil
}

func (s evidenceSyntax) standardCall(call *ast.CallExpr, pkg, name string) bool {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := ast.Unparen(sel.X).(*ast.Ident)
	return ok && id.Obj == nil && s.imports[id.Name] == pkg
}

func (s evidenceSyntax) wrapsError(expr ast.Expr, guarded *ast.Object) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || !s.standardCall(call, "fmt", "Errorf") || len(call.Args) < 2 || call.Ellipsis.IsValid() {
		return false
	}
	format, ok := stringLiteral(call.Args[0])
	if !ok {
		return false
	}
	operand, wrapped := 1, false
	// Accept simple sequential verbs and %% only. Indexed, star-width and
	// dynamic formats need a richer argument map and yield no anchor.
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i == len(format) {
			return false
		}
		verb := format[i]
		if verb == '%' {
			continue
		}
		if operand >= len(call.Args) || !strings.ContainsRune("vTtbcdoOxXUeEfFgGspqw", rune(verb)) {
			return false
		}
		if verb == 'w' {
			id, ok := ast.Unparen(call.Args[operand]).(*ast.Ident)
			if !ok || id.Obj != guarded {
				return false
			}
			wrapped = true
		}
		operand++
	}
	return wrapped && operand == len(call.Args)
}

func stringLiteral(expr ast.Expr) (string, bool) {
	literal, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(literal.Value)
	return text, err == nil
}

// Only explicit local types, statically readable local signatures and standard
// errors.Join establish a guarded error. The snapshot may omit other files.
func (s evidenceSyntax) isErrorObject(obj *ast.Object) bool {
	switch decl := obj.Decl.(type) {
	case *ast.Field:
		return builtinError(decl.Type)
	case *ast.ValueSpec:
		if decl.Type != nil {
			return builtinError(decl.Type)
		}
		for i, name := range decl.Names {
			if name.Obj == obj {
				return s.errorValue(i, len(decl.Names), decl.Values)
			}
		}
	case *ast.AssignStmt:
		for i, expr := range decl.Lhs {
			if id, ok := expr.(*ast.Ident); ok && id.Obj == obj {
				return s.errorValue(i, len(decl.Lhs), decl.Rhs)
			}
		}
	}
	return false
}

func (s evidenceSyntax) errorValue(slot, bindings int, values []ast.Expr) bool {
	if slot < 0 || len(values) == 0 {
		return false
	}
	result := slot
	if bindings == len(values) {
		values, result = values[slot:slot+1], 0
	}
	if len(values) != 1 {
		return false
	}
	call, ok := ast.Unparen(values[0]).(*ast.CallExpr)
	if !ok {
		return false
	}
	if result == 0 && (s.standardCall(call, "errors", "Join") || s.standardCall(call, "errors", "New") || s.standardCall(call, "fmt", "Errorf")) {
		return true
	}
	switch callee := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		if callee.Obj != nil {
			switch decl := callee.Obj.Decl.(type) {
			case *ast.FuncDecl:
				return errorResult(decl.Type, result)
			case *ast.Field:
				if fn, ok := decl.Type.(*ast.FuncType); ok {
					return errorResult(fn, result)
				}
			}
		}
	case *ast.SelectorExpr:
		if fn := localFunctionField(callee); fn != nil {
			return errorResult(fn, result)
		}
	}
	return false
}

func localFunctionField(sel *ast.SelectorExpr) *ast.FuncType {
	receiver, ok := ast.Unparen(sel.X).(*ast.Ident)
	if !ok || receiver.Obj == nil {
		return nil
	}
	field, ok := receiver.Obj.Decl.(*ast.Field)
	if !ok {
		return nil
	}
	typ := field.Type
	if ptr, ok := typ.(*ast.StarExpr); ok {
		typ = ptr.X
	}
	id, ok := typ.(*ast.Ident)
	if !ok || id.Obj == nil {
		return nil
	}
	spec, ok := id.Obj.Decl.(*ast.TypeSpec)
	if !ok {
		return nil
	}
	st, ok := spec.Type.(*ast.StructType)
	if !ok {
		return nil
	}
	for _, field := range st.Fields.List {
		if fn, ok := field.Type.(*ast.FuncType); ok && slices.ContainsFunc(field.Names, func(name *ast.Ident) bool { return name.Name == sel.Sel.Name }) {
			return fn
		}
	}
	return nil
}

type failureState struct {
	initial, statement *ast.AssignStmt
	consumer           ast.Stmt
}

func failureStates(body *ast.BlockStmt, stmt *ast.IfStmt) []failureState {
	// Only direct assignments establish a straight-line overwrite in this branch.
	lastWrite := map[*ast.Object]*ast.AssignStmt{}
	for _, child := range stmt.Body.List {
		if assignment, ok := child.(*ast.AssignStmt); ok {
			for _, expr := range assignment.Lhs {
				if id, ok := ast.Unparen(expr).(*ast.Ident); ok && id.Obj != nil {
					lastWrite[id.Obj] = assignment
				}
			}
		}
	}
	var actions []failureState
	for _, child := range stmt.Body.List {
		action, ok := child.(*ast.AssignStmt)
		if !ok || action.Tok != token.ASSIGN || len(action.Lhs) != 1 || len(action.Rhs) != 1 {
			continue
		}
		next, ok := stringLiteral(action.Rhs[0])
		if !ok || (next != "failed" && next != "failure" && next != "error") {
			continue
		}
		dst, ok := ast.Unparen(action.Lhs[0]).(*ast.Ident)
		if !ok || dst.Obj == nil || lastWrite[dst.Obj] != action {
			continue
		}
		initial, ok := dst.Obj.Decl.(*ast.AssignStmt)
		if !ok || initial.Tok != token.DEFINE || len(initial.Lhs) != 1 || len(initial.Rhs) != 1 ||
			initial.Pos() < body.Pos() || initial.End() > stmt.Pos() {
			continue
		}
		prior, ok := stringLiteral(initial.Rhs[0])
		if !ok || (prior != "ok" && prior != "success" && prior != "succeeded" && prior != "completed" && prior != "passed") {
			continue
		}
		if consumer := stateConsumed(body, stmt, dst.Obj); consumer != nil {
			actions = append(actions, failureState{initial: initial, statement: action, consumer: consumer})
		}
	}
	return actions
}

// Require a subsequent use of the state in a return, call argument or store.
// An unused temporary matching the literal pair provides no state evidence.
func stateConsumed(body *ast.BlockStmt, branch *ast.IfStmt, state *ast.Object) ast.Stmt {
	for _, statement := range body.List {
		if statement.Pos() < branch.End() {
			continue
		}
		switch stmt := statement.(type) {
		case *ast.ReturnStmt:
			if slices.ContainsFunc(stmt.Results, func(expr ast.Expr) bool { return refersTo(expr, state) }) {
				return stmt
			}
			return nil
		case *ast.AssignStmt:
			if slices.ContainsFunc(stmt.Lhs, func(expr ast.Expr) bool { return refersTo(expr, state) }) {
				return nil
			}
			for i, value := range stmt.Rhs {
				if callUses(value, state) {
					return stmt
				}
				if i < len(stmt.Lhs) && refersTo(value, state) {
					if _, ok := ast.Unparen(stmt.Lhs[i]).(*ast.SelectorExpr); ok {
						return stmt
					}
				}
			}
		case *ast.ExprStmt:
			if callUses(stmt.X, state) {
				return stmt
			}
		}
	}
	return nil
}

// A statement ending in a CR-containing raw literal can have a short AST End.
// Only nodes that share the statement's end can affect its physical boundary.
func (s evidenceSyntax) stateConsumptionEnd(statement ast.Stmt) token.Pos {
	end := statement.End()
	physicalEnd := end
	ast.Inspect(statement, func(node ast.Node) bool {
		if node == nil || node.End() != end {
			return false
		}
		if literal, ok := node.(*ast.BasicLit); ok {
			physicalEnd = s.literalEnd(literal)
		}
		return true
	})
	return physicalEnd
}

func refersTo(expr ast.Expr, object *ast.Object) bool {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && id.Obj == object
}

func callUses(expr ast.Expr, object *ast.Object) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok {
		return false
	}
	used := false
	for _, arg := range call.Args {
		ast.Inspect(arg, func(n ast.Node) bool {
			if _, closure := n.(*ast.FuncLit); closure {
				return false
			}
			if id, ok := n.(*ast.Ident); ok && id.Obj == object {
				used = true
			}
			return !used
		})
		if used {
			return true
		}
	}
	return false
}

func assignsObject(node ast.Node, obj *ast.Object) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			found = slices.ContainsFunc(stmt.Lhs, func(expr ast.Expr) bool { return refersTo(expr, obj) })
		case *ast.RangeStmt:
			found = stmt.Tok == token.ASSIGN && (refersTo(stmt.Key, obj) || refersTo(stmt.Value, obj))
		}
		return !found
	})
	return found
}
