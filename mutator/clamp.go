package mutator

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// clampComparisons returns ordered comparisons that are provably equivalent
// at equality:
//  1. Local integer value clamps (`if x < y { x = y }`) where y is a constant,
//     variable, or built-in len/cap of a variable.
//  2. Local slice/string upper-bound truncations (`if len(s) > n { s = s[:n] }`)
//     using a 2-index slice starting at 0.
//  3. Direct integer Min/Max returns (`if a > b { return a }; return b`, or
//     `if a > b { return a } else { return b }`).
//
// Floats (signed zero), 3-index slices (cap changes), map writes, globals, and
// calls with side effects are excluded.
func clampComparisons(file *ast.File, info *types.Info) map[*ast.BinaryExpr]bool {
	skip := make(map[*ast.BinaryExpr]bool)
	if info == nil {
		return skip
	}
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
			if bin := assignmentClampBin(node, info); bin != nil {
				skip[bin] = true
			} else if bin := ifElseMinMaxBin(node, fnType, info); bin != nil {
				skip[bin] = true
			}
		case *ast.BlockStmt:
			for i := 0; i+1 < len(node.List); i++ {
				ifStmt, ok := node.List[i].(*ast.IfStmt)
				if !ok || ifStmt.Else != nil {
					continue
				}
				nextRet, ok := node.List[i+1].(*ast.ReturnStmt)
				if !ok {
					continue
				}
				if bin := minMaxReturnBin(ifStmt, nextRet, fnType, info); bin != nil {
					skip[bin] = true
				}
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			switch child.(type) {
			case *ast.FuncDecl, *ast.FuncLit, *ast.IfStmt, *ast.BlockStmt:
				walk(child, fnType)
				return false
			}
			return true
		})
	}
	walk(file, nil)
	return skip
}

func orderedCond(stmt *ast.IfStmt) *ast.BinaryExpr {
	bin, ok := ast.Unparen(stmt.Cond).(*ast.BinaryExpr)
	if !ok {
		return nil
	}
	if _, ok := swapTable[bin.Op]; !ok {
		return nil
	}
	return bin
}

func localVar(expr ast.Expr, info *types.Info) *types.Var {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return nil
	}
	obj, ok := info.ObjectOf(id).(*types.Var)
	if !ok || obj.Pkg() == nil || obj.Parent() == obj.Pkg().Scope() {
		return nil
	}
	return obj
}

func isIntegerType(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Info()&types.IsInteger != 0
}

func assignmentClampBin(stmt *ast.IfStmt, info *types.Info) *ast.BinaryExpr {
	if stmt.Else != nil || len(stmt.Body.List) != 1 {
		return nil
	}
	bin := orderedCond(stmt)
	if bin == nil {
		return nil
	}
	assign, ok := stmt.Body.List[0].(*ast.AssignStmt)
	if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return nil
	}
	dest := localVar(assign.Lhs[0], info)
	if dest == nil {
		return nil
	}
	rhs := assign.Rhs[0]
	if isIntegerType(dest.Type()) {
		for _, pair := range [][2]ast.Expr{{bin.X, bin.Y}, {bin.Y, bin.X}} {
			id, ok := ast.Unparen(pair[0]).(*ast.Ident)
			if !ok || info.ObjectOf(id) != dest {
				continue
			}
			if samePureIntValue(pair[1], rhs, info) {
				return bin
			}
		}
	}
	if isSliceTruncationClamp(bin, dest, rhs, info) {
		return bin
	}
	return nil
}

func isSliceTruncationClamp(bin *ast.BinaryExpr, dest *types.Var, rhs ast.Expr, info *types.Info) bool {
	sliceExpr, ok := ast.Unparen(rhs).(*ast.SliceExpr)
	if !ok || sliceExpr.Slice3 || sliceExpr.High == nil {
		return false
	}
	if sliceExpr.Low != nil {
		lowVal := info.Types[sliceExpr.Low].Value
		if lowVal == nil || !constant.Compare(lowVal, token.EQL, constant.MakeInt64(0)) {
			return false
		}
	}
	baseID, ok := ast.Unparen(sliceExpr.X).(*ast.Ident)
	if !ok || info.ObjectOf(baseID) != dest {
		return false
	}
	// Upper-bound truncation: `len(s) > n` / `len(s) >= n` or `n < len(s)` / `n <= len(s)`.
	if fn, arg := builtinLenOrCapVar(bin.X, info); fn == "len" && arg == dest && (bin.Op == token.GTR || bin.Op == token.GEQ) {
		return samePureIntValue(bin.Y, sliceExpr.High, info)
	}
	if fn, arg := builtinLenOrCapVar(bin.Y, info); fn == "len" && arg == dest && (bin.Op == token.LSS || bin.Op == token.LEQ) {
		return samePureIntValue(bin.X, sliceExpr.High, info)
	}
	return false
}

func ifElseMinMaxBin(stmt *ast.IfStmt, fnType *ast.FuncType, info *types.Info) *ast.BinaryExpr {
	elseBlock, ok := stmt.Else.(*ast.BlockStmt)
	if !ok || len(elseBlock.List) != 1 {
		return nil
	}
	elseRet, ok := elseBlock.List[0].(*ast.ReturnStmt)
	if !ok {
		return nil
	}
	return minMaxReturnBin(stmt, elseRet, fnType, info)
}

func minMaxReturnBin(stmt *ast.IfStmt, elseRet *ast.ReturnStmt, fnType *ast.FuncType, info *types.Info) *ast.BinaryExpr {
	if len(stmt.Body.List) != 1 {
		return nil
	}
	bin := orderedCond(stmt)
	if bin == nil {
		return nil
	}
	thenRet, ok := stmt.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(thenRet.Results) != 1 || len(elseRet.Results) != 1 {
		return nil
	}
	if !isIntegerType(info.TypeOf(bin.X)) {
		return nil
	}
	r1, r2 := thenRet.Results[0], elseRet.Results[0]
	// When the enclosing function returns an interface (e.g. `any`), returning
	// an untyped constant (`0` -> `int(0)`) vs a defined integer (`Score(0)`)
	// boxes distinct dynamic types (`int(0) != Score(0)`).
	if !isIntegerType(info.TypeOf(fnType.Results.List[0].Type)) &&
		!types.Identical(types.Default(info.TypeOf(r1)), types.Default(info.TypeOf(r2))) {
		return nil
	}
	if (samePureIntValue(bin.X, r1, info) && samePureIntValue(bin.Y, r2, info)) ||
		(samePureIntValue(bin.X, r2, info) && samePureIntValue(bin.Y, r1, info)) {
		return bin
	}
	return nil
}

func samePureIntValue(a, b ast.Expr, info *types.Info) bool {
	va, vb := info.Types[a].Value, info.Types[b].Value
	if va != nil && vb != nil {
		return constant.Compare(va, token.EQL, vb)
	}
	ia, okA := ast.Unparen(a).(*ast.Ident)
	ib, okB := ast.Unparen(b).(*ast.Ident)
	if okA && okB {
		return info.ObjectOf(ia) == info.ObjectOf(ib)
	}
	fnA, argA := builtinLenOrCapVar(a, info)
	fnB, argB := builtinLenOrCapVar(b, info)
	return argA != nil && fnA == fnB && argA == argB
}

func builtinLenOrCapVar(expr ast.Expr, info *types.Info) (string, types.Object) {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return "", nil
	}
	fun, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return "", nil
	}
	builtin, ok := info.ObjectOf(fun).(*types.Builtin)
	if !ok || (builtin.Name() != "len" && builtin.Name() != "cap") {
		return "", nil
	}
	arg, ok := ast.Unparen(call.Args[0]).(*ast.Ident)
	if !ok {
		return "", nil
	}
	return builtin.Name(), info.ObjectOf(arg)
}
