package linter

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

var equalitySwapTable = map[token.Token]token.Token{
	token.EQL: token.NEQ, // == -> !=
	token.NEQ: token.EQL, // != -> ==
}

// EqualityRule targets equality comparison operators (==, !=).
type EqualityRule struct {
	// SkipErrPropagation skips simple error propagation patterns
	// (e.g., if err != nil { return err }) when true.
	SkipErrPropagation bool
}

func (r *EqualityRule) Name() string { return "comparison-equality" }

func (r *EqualityRule) Discover(fset *token.FileSet, file *ast.File, filePath, pkg string) []CheckPoint {
	return r.DiscoverTyped(fset, file, filePath, pkg, nil)
}

func (r *EqualityRule) DiscoverTyped(fset *token.FileSet, file *ast.File, filePath, pkg string, info *types.Info) []CheckPoint {
	var errSkip map[*ast.BinaryExpr]bool
	if r.SkipErrPropagation {
		errSkip = buildErrPropagationSet(file, info)
	}

	var points []CheckPoint
	nodeID := 0
	ast.Inspect(file, func(n ast.Node) bool {
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		if repl, exists := equalitySwapTable[bin.Op]; exists {
			if errSkip[bin] {
				nodeID++
				return true
			}
			pos := fset.PositionFor(bin.OpPos, false)
			points = append(points, CheckPoint{
				File:        filePath,
				Package:     pkg,
				Line:        pos.Line,
				Column:      pos.Column,
				Original:    bin.Op,
				Replacement: repl,
				NodeID:      nodeID,
				Desc:        bin.Op.String() + " to " + repl.String(),
			})
		}
		nodeID++
		return true
	})
	return points
}

func (r *EqualityRule) Apply(file *ast.File, point CheckPoint) {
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
			bin.Op = point.Replacement
			done = true
		}
		nodeID++
		return true
	})
}

func buildErrPropagationSet(file *ast.File, info *types.Info) map[*ast.BinaryExpr]bool {
	skip := make(map[*ast.BinaryExpr]bool)
	var walk func(n ast.Node, fnType *ast.FuncType, fnBody *ast.BlockStmt)
	walk = func(n ast.Node, fnType *ast.FuncType, fnBody *ast.BlockStmt) {
		if n == nil {
			return
		}
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Body != nil {
				walk(node.Body, node.Type, node.Body)
			}
			return
		case *ast.FuncLit:
			walk(node.Body, node.Type, node.Body)
			return
		case *ast.IfStmt:
			if bin := simpleErrPropagationBin(node, fnType, fnBody, info); bin != nil {
				skip[bin] = true
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			switch child.(type) {
			case *ast.FuncDecl, *ast.FuncLit, *ast.IfStmt:
				walk(child, fnType, fnBody)
				return false
			}
			return true
		})
	}
	walk(file, nil, nil)
	return skip
}

var errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

func simpleErrPropagationBin(ifStmt *ast.IfStmt, fnType *ast.FuncType, fnBody *ast.BlockStmt, info *types.Info) *ast.BinaryExpr {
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
		if isCleanNamedErrReturn(id, fnType, fnBody, info) {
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

func isCleanNamedErrReturn(id *ast.Ident, fnType *ast.FuncType, fnBody *ast.BlockStmt, info *types.Info) bool {
	if info == nil || fnType == nil || fnType.Results == nil || fnBody == nil {
		return false
	}
	target := info.ObjectOf(id)
	matched := false
	otherResults := make(map[types.Object]bool)
	for _, field := range fnType.Results.List {
		for _, name := range field.Names {
			obj := info.Defs[name]
			if obj == target {
				matched = true
			} else if obj != nil {
				otherResults[obj] = true
			}
		}
	}
	if !matched {
		return false
	}
	if len(otherResults) == 0 {
		return true
	}
	used := false
	ast.Inspect(fnBody, func(n ast.Node) bool {
		if used || n == nil {
			return false
		}
		if ident, ok := n.(*ast.Ident); ok && otherResults[info.ObjectOf(ident)] {
			used = true
			return false
		}
		return true
	})
	return !used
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
	if err != nil || strings.Count(strings.ReplaceAll(format, "%%", ""), "%w") != 1 {
		return false
	}
	wrapped := false
	for _, arg := range call.Args[1:] {
		if same(arg) {
			wrapped = true
			continue
		}
		if info != nil {
			if typ := info.TypeOf(arg); typ != nil && types.Implements(typ, errorIface) {
				return false
			}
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
		if info != nil {
			if id, ok := ast.Unparen(e.X).(*ast.Ident); ok {
				if _, isPkg := info.ObjectOf(id).(*types.PkgName); isPkg {
					return true
				}
			}
			xt := info.TypeOf(e.X)
			if xt == nil {
				return false
			}
			if _, isStruct := xt.Underlying().(*types.Struct); !isStruct {
				return false
			}
		}
		return isPureFormatArg(e.X, info)
	}
	return false
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && ident.Name == "nil"
}
