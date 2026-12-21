package linter

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// CheckPoint describes a single boundary or equality verification site in source code.
type CheckPoint struct {
	File        string      // absolute path to the original .go file
	Package     string      // package name containing the file
	ImportPath  string      // Go import path of the package
	Line        int         // 1-based line number
	Column      int         // 1-based column number
	Original    token.Token // original operator, e.g. token.GTR
	Replacement token.Token // alternative operator tested at runtime, e.g. token.GEQ
	NodeID      int         // index identifying the BinaryExpr in AST walk order
	Desc        string      // human-readable check description, e.g. "> to >="
	RuleName    string      // name of the rule that discovered this point
	Constant    bool        // comparison has a compile-time constant value
	CheckID     int         // runtime check ID (1-based, per-package), assigned during instrumentation
	SourceLine  string      // raw physical source line containing the comparison
	LHSExpr     string      // original source expression of the left-hand operand
	RHSExpr     string      // original source expression of the right-hand operand
}

// Rule discovers comparison or equality check points in Go ASTs.
type Rule interface {
	Name() string
	Discover(fset *token.FileSet, file *ast.File, filePath string, pkg string) []CheckPoint
	Apply(file *ast.File, point CheckPoint)
}

var boundarySwapTable = map[token.Token]token.Token{
	token.GTR: token.GEQ, // >  -> >=
	token.GEQ: token.GTR, // >= -> >
	token.LSS: token.LEQ, // <  -> <=
	token.LEQ: token.LSS, // <= -> <
}

// ComparisonRule targets ordered boundary comparison operators (<, <=, >, >=).
type ComparisonRule struct{}

func (r *ComparisonRule) Name() string { return "comparison-boundary" }

func (r *ComparisonRule) Discover(fset *token.FileSet, file *ast.File, filePath, pkg string) []CheckPoint {
	return r.DiscoverTyped(fset, file, filePath, pkg, nil)
}

func (r *ComparisonRule) DiscoverTyped(fset *token.FileSet, file *ast.File, filePath, pkg string, info *types.Info) []CheckPoint {
	skip := clampComparisons(file, info)
	var points []CheckPoint
	nodeID := 0
	ast.Inspect(file, func(n ast.Node) bool {
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		if repl, exists := boundarySwapTable[bin.Op]; exists {
			if skip[bin] || isUnequalConstantComparison(bin, info) {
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
				Constant:    info != nil && info.Types[bin].Value != nil,
				Desc:        bin.Op.String() + " to " + repl.String(),
			})
		}
		nodeID++
		return true
	})
	return points
}

func (r *ComparisonRule) Apply(file *ast.File, point CheckPoint) {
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
