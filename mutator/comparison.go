package mutator

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// swapTable defines boundary value mutations for comparison operators.
var swapTable = map[token.Token]token.Token{
	token.GTR: token.GEQ, // >  -> >=
	token.GEQ: token.GTR, // >= -> >
	token.LSS: token.LEQ, // <  -> <=
	token.LEQ: token.LSS, // <= -> <
}

// ComparisonMutator targets boundary value comparison operators.
type ComparisonMutator struct{}

func (m *ComparisonMutator) Name() string { return "comparison-boundary" }

func (m *ComparisonMutator) Discover(fset *token.FileSet, file *ast.File, filePath, pkg string) []MutationPoint {
	return m.DiscoverTyped(fset, file, filePath, pkg, nil)
}

func (m *ComparisonMutator) DiscoverTyped(fset *token.FileSet, file *ast.File, filePath, pkg string, info *types.Info) []MutationPoint {
	skip := clampComparisons(file, info)
	var points []MutationPoint
	nodeID := 0
	ast.Inspect(file, func(n ast.Node) bool {
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		if mutated, exists := swapTable[bin.Op]; exists {
			if skip[bin] || isUnequalConstantComparison(bin, info) {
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
				Constant: info != nil && info.Types[bin].Value != nil,
				Desc:     bin.Op.String() + " to " + mutated.String(),
			})
		}
		nodeID++
		return true
	})
	return points
}

func (m *ComparisonMutator) Apply(file *ast.File, point MutationPoint) {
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

// isUnequalConstantComparison reports whether bin is a compile-time constant
// ordered comparison whose operands are unequal (e.g. `unsafe.Sizeof(p) > 4`
// or `1<<100 > 0`). Swapping `>` <-> `>=` or `<` <-> `<=` only changes the
// result at equality, so unequal constant operands always evaluate to the
// exact same constant boolean and would produce an unkillable equivalent mutant.
func isUnequalConstantComparison(bin *ast.BinaryExpr, info *types.Info) bool {
	if info == nil || info.Types[bin].Value == nil {
		return false
	}
	vx, vy := info.Types[bin.X].Value, info.Types[bin.Y].Value
	if vx == nil || vy == nil || vx.Kind() == constant.Unknown || vy.Kind() == constant.Unknown {
		return false
	}
	return constant.Compare(vx, token.NEQ, vy)
}
