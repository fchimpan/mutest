package mutator

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// equalitySwapTable defines equality mutations.
var equalitySwapTable = map[token.Token]token.Token{
	token.EQL: token.NEQ, // == -> !=
	token.NEQ: token.EQL, // != -> ==
}

// EqualityMutator targets equality comparison operators.
type EqualityMutator struct {
	// SkipErrPropagation skips simple error propagation patterns
	// (e.g., if err != nil { return err }) when true.
	SkipErrPropagation bool
}

func (m *EqualityMutator) Name() string { return "comparison-equality" }

func (m *EqualityMutator) Discover(fset *token.FileSet, file *ast.File, filePath, pkg string) []MutationPoint {
	return m.DiscoverTyped(fset, file, filePath, pkg, nil)
}

func (m *EqualityMutator) DiscoverTyped(fset *token.FileSet, file *ast.File, filePath, pkg string, info *types.Info) []MutationPoint {
	var errSkip map[*ast.BinaryExpr]bool
	if m.SkipErrPropagation {
		errSkip = buildErrPropagationSet(file, info)
	}

	var points []MutationPoint
	nodeID := 0
	ast.Inspect(file, func(n ast.Node) bool {
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		if mutated, exists := equalitySwapTable[bin.Op]; exists {
			if errSkip[bin] {
				nodeID++
				return true
			}
			pos := fset.PositionFor(bin.OpPos, false)
			points = append(points, MutationPoint{
				File:     filePath,
				Package:  pkg,
				Line:     pos.Line,
				Column:   pos.Column,
				Original: bin.Op,
				Mutated:  mutated,
				NodeID:   nodeID,
				Desc:     bin.Op.String() + " to " + mutated.String(),
			})
		}
		nodeID++
		return true
	})
	return points
}

func (m *EqualityMutator) Apply(file *ast.File, point MutationPoint) {
	done := false
	nodeID := 0
	ast.Inspect(file, func(n ast.Node) bool {
		if done {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		if nodeID == point.NodeID {
			bin.Op = point.Mutated
			done = true
		}
		nodeID++
		return true
	})
}

// buildErrPropagationSet pre-walks the AST and returns a set of *ast.BinaryExpr
// pointers that represent simple error propagation patterns (e.g., if err != nil { return err }).
// These are skipped by default because they generate noise in mutation testing.
func buildErrPropagationSet(file *ast.File, info *types.Info) map[*ast.BinaryExpr]bool {
	skip := make(map[*ast.BinaryExpr]bool)
	var walk func(n ast.Node, fnType *ast.FuncType)
	walk = func(n ast.Node, fnType *ast.FuncType) {
		if n == nil {
			return
		}
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Body != nil {
				walk(node.Body, node.Type)
			}
			return
		case *ast.FuncLit:
			walk(node.Body, node.Type)
			return
		case *ast.IfStmt:
			if bin := simpleErrPropagationBin(node, fnType, info); bin != nil {
				skip[bin] = true
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			switch child.(type) {
			case *ast.FuncDecl, *ast.FuncLit, *ast.IfStmt:
				walk(child, fnType)
				return false
			}
			return true
		})
	}
	walk(file, nil)
	return skip
}

var errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

// simpleErrPropagationBin returns the condition BinaryExpr if the IfStmt is a
// simple error propagation: no else branch, and body contains a single ReturnStmt
// propagating the checked error (directly, via fmt.Errorf+%w, or via a naked
// return of a named error result) alongside zero/constant other return values.
func simpleErrPropagationBin(ifStmt *ast.IfStmt, fnType *ast.FuncType, info *types.Info) *ast.BinaryExpr {
	if ifStmt.Else != nil || len(ifStmt.Body.List) != 1 {
		return nil
	}
	bin, ok := ast.Unparen(ifStmt.Cond).(*ast.BinaryExpr)
	if !ok || bin.Op != token.NEQ {
		return nil
	}
	id := errNilIdent(bin, info)
	if id == nil {
		return nil
	}
	ret, ok := ifStmt.Body.List[0].(*ast.ReturnStmt)
	if !ok {
		return nil
	}
	if len(ret.Results) == 0 {
		if isNamedFuncResult(id, fnType, info) {
			return bin
		}
		return nil
	}
	same := func(expr ast.Expr) bool {
		other, ok := ast.Unparen(expr).(*ast.Ident)
		if !ok || other.Name != id.Name {
			return false
		}
		return info == nil || info.ObjectOf(other) == info.ObjectOf(id)
	}
	propagates := false
	for _, expr := range ret.Results {
		if same(expr) {
			propagates = true
			continue
		}
		if isFmtErrorfWrap(expr, same, info) {
			propagates = true
			continue
		}
		if isZeroOrConstResult(expr, info) {
			continue
		}
		return nil
	}
	if !propagates {
		return nil
	}
	return bin
}

func errNilIdent(bin *ast.BinaryExpr, info *types.Info) *ast.Ident {
	for _, pair := range [][2]ast.Expr{{bin.X, bin.Y}, {bin.Y, bin.X}} {
		if info != nil {
			if !info.Types[pair[1]].IsNil() {
				continue
			}
			id, ok := ast.Unparen(pair[0]).(*ast.Ident)
			if !ok {
				continue
			}
			typ := info.TypeOf(id)
			if typ != nil && types.Implements(typ, errorIface) {
				return id
			}
		} else if isNilIdent(pair[1]) {
			id, ok := ast.Unparen(pair[0]).(*ast.Ident)
			if ok && id.Name == "err" {
				return id
			}
		}
	}
	return nil
}

func isNamedFuncResult(id *ast.Ident, fnType *ast.FuncType, info *types.Info) bool {
	if info == nil || fnType == nil || fnType.Results == nil {
		return false
	}
	target := info.ObjectOf(id)
	for _, field := range fnType.Results.List {
		for _, name := range field.Names {
			if info.Defs[name] == target {
				return true
			}
		}
	}
	return false
}

func isZeroOrConstResult(expr ast.Expr, info *types.Info) bool {
	if lit, ok := ast.Unparen(expr).(*ast.CompositeLit); ok && len(lit.Elts) == 0 {
		return true
	}
	if info != nil {
		tv := info.Types[expr]
		return tv.Value != nil || tv.IsNil()
	}
	_, isLit := ast.Unparen(expr).(*ast.BasicLit)
	return isLit || isNilIdent(expr)
}

func isFmtErrorfWrap(expr ast.Expr, same func(ast.Expr) bool, info *types.Info) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || call.Ellipsis.IsValid() || len(call.Args) < 2 {
		return false
	}
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Errorf" {
		return false
	}
	if info != nil {
		obj := info.ObjectOf(sel.Sel)
		if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "fmt" {
			return false
		}
	} else {
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "fmt" {
			return false
		}
	}
	lit, ok := ast.Unparen(call.Args[0]).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	format, err := strconv.Unquote(lit.Value)
	if err != nil || !strings.Contains(strings.ReplaceAll(format, "%%", ""), "%w") {
		return false
	}
	wrapped := false
	for _, arg := range call.Args[1:] {
		if same(arg) {
			wrapped = true
			continue
		}
		if !isPureFormatArg(arg, info) {
			return false
		}
	}
	return wrapped
}

func isPureFormatArg(expr ast.Expr, info *types.Info) bool {
	expr = ast.Unparen(expr)
	if info != nil && info.Types[expr].Value != nil {
		return true
	}
	switch e := expr.(type) {
	case *ast.BasicLit, *ast.Ident:
		return true
	case *ast.SelectorExpr:
		return isPureFormatArg(e.X, info)
	}
	return false
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && ident.Name == "nil"
}
