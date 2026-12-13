package runner

import (
	"fmt"
	"go/token"
	"strings"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
)

// SurvivorReason classifies why a surviving mutant was not killed by tests.
type SurvivorReason string

const (
	// ReasonNoTests indicates the target package has no *_test.go files.
	ReasonNoTests SurvivorReason = "no_tests"
	// ReasonUncovered indicates no test executed the comparison during baseline.
	ReasonUncovered SurvivorReason = "uncovered"
	// ReasonBoundaryMiss indicates an ordered comparison was executed during
	// baseline, but the equality boundary (a == b) was never exercised.
	ReasonBoundaryMiss SurvivorReason = "boundary_miss"
	// ReasonWeakAssertion indicates the mutated comparison's boolean result
	// actually flipped at runtime, yet every test still passed (missing
	// assertion or equivalent mutant).
	ReasonWeakAssertion SurvivorReason = "weak_assertion"
)

func isOrderedToken(tok token.Token) bool {
	switch tok {
	case token.GTR, token.GEQ, token.LSS, token.LEQ:
		return true
	default:
		return false
	}
}

func cleanOperandExpr(s, fallback string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return fallback
	}
	const maxRunes = 32
	runes := []rune(s)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-3]) + "..."
	}
	return s
}

func sameLiteralValue(expr, formatted string) bool {
	if expr == formatted {
		return true
	}
	// Avoid redundant "18.0 (18)" when a float literal has a trailing ".0".
	if strings.HasSuffix(expr, ".0") && strings.TrimSuffix(expr, ".0") == formatted {
		return true
	}
	return false
}

func formatBoundaryMissHint(pt mutator.MutationPoint, hit engine.BaselineHit) string {
	lhs := cleanOperandExpr(pt.LHSExpr, "LHS")
	rhs := cleanOperandExpr(pt.RHSExpr, "RHS")

	bVal := hit.LTB
	if bVal == "" {
		bVal = hit.GTB
	}
	aVal := hit.LTA
	if aVal == "" {
		aVal = hit.GTA
	}

	// Fixed RHS anchor (e.g. `age >= 18` or `v < lo` where `lo` stayed constant).
	if !hit.VaryRHS && bVal != "" && (hit.VaryLHS || sameLiteralValue(rhs, bVal)) {
		rhsTarget := rhs
		if !sameLiteralValue(rhs, bVal) {
			rhsTarget = fmt.Sprintf("%s (%s)", rhs, bVal)
		}
		var vals []string
		if hit.SawLT && hit.LTA != "" {
			vals = append(vals, hit.LTA)
		}
		if hit.SawGT && hit.GTA != "" && (len(vals) == 0 || vals[0] != hit.GTA) {
			vals = append(vals, hit.GTA)
		}
		if len(vals) > 0 {
			return fmt.Sprintf("boundary %s == %s was never tested (saw %s = %s)", lhs, rhsTarget, lhs, strings.Join(vals, ", "))
		}
		return fmt.Sprintf("boundary %s == %s was never tested", lhs, rhsTarget)
	}

	// Fixed LHS anchor / Yoda comparison (e.g. `18 <= age` or `minLimit < n`).
	if !hit.VaryLHS && aVal != "" && (hit.VaryRHS || sameLiteralValue(lhs, aVal)) {
		lhsTarget := lhs
		if !sameLiteralValue(lhs, aVal) {
			lhsTarget = fmt.Sprintf("%s (%s)", lhs, aVal)
		}
		var vals []string
		// When a > b (SawGT), b is below a; when a < b (SawLT), b is above a.
		// Emitting GTB before LTB lists observed RHS values in ascending order.
		if hit.SawGT && hit.GTB != "" {
			vals = append(vals, hit.GTB)
		}
		if hit.SawLT && hit.LTB != "" && (len(vals) == 0 || vals[0] != hit.LTB) {
			vals = append(vals, hit.LTB)
		}
		if len(vals) > 0 {
			return fmt.Sprintf("boundary %s == %s was never tested (saw %s = %s)", lhsTarget, rhs, rhs, strings.Join(vals, ", "))
		}
		return fmt.Sprintf("boundary %s == %s was never tested", lhsTarget, rhs)
	}

	// Both operands varied (or single call with two non-literal expressions).
	var pairs []string
	if hit.SawLT && hit.LTA != "" && hit.LTB != "" {
		pairs = append(pairs, fmt.Sprintf("(%s, %s)", hit.LTA, hit.LTB))
	}
	if hit.SawGT && hit.GTA != "" && hit.GTB != "" {
		pairs = append(pairs, fmt.Sprintf("(%s, %s)", hit.GTA, hit.GTB))
	}
	if len(pairs) > 0 {
		return fmt.Sprintf("boundary %s == %s was never tested (saw %s)", lhs, rhs, strings.Join(pairs, ", "))
	}

	return fmt.Sprintf("boundary %s == %s was never tested", lhs, rhs)
}

func formatWeakAssertionHint(pt mutator.MutationPoint) string {
	if isOrderedToken(pt.Original) {
		lhs := cleanOperandExpr(pt.LHSExpr, "LHS")
		rhs := cleanOperandExpr(pt.RHSExpr, "RHS")
		return fmt.Sprintf("boundary %s == %s was executed, but all tests still passed (missing assertion or equivalent mutant)", lhs, rhs)
	}
	return "comparison result flipped at runtime, but all tests still passed (missing assertion or equivalent mutant)"
}
