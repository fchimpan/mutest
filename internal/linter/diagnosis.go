package linter

import (
	"fmt"
	"go/token"
	"path/filepath"
	"strings"
)

// GapReason classifies why a test gap was reported for a comparison.
type GapReason string

const (
	// ReasonNoTests indicates the target package has no *_test.go files.
	ReasonNoTests GapReason = "no_tests"
	// ReasonUncovered indicates no test executed the comparison during baseline.
	ReasonUncovered GapReason = "uncovered"
	// ReasonBoundaryMiss indicates an ordered comparison was executed during
	// baseline, but the equality boundary (a == b) was never exercised.
	ReasonBoundaryMiss GapReason = "boundary_miss"
	// ReasonWeakAssertion indicates the comparison's boolean result flipped at
	// runtime, yet every test still passed (missing assertion or equivalent condition).
	ReasonWeakAssertion GapReason = "weak_assertion"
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
	if strings.HasSuffix(expr, ".0") && strings.TrimSuffix(expr, ".0") == formatted {
		return true
	}
	return false
}

func formatBoundaryMissHint(pt CheckPoint, hit BaselineHit) string {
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

	if !hit.VaryLHS && aVal != "" && (hit.VaryRHS || sameLiteralValue(lhs, aVal)) {
		lhsTarget := lhs
		if !sameLiteralValue(lhs, aVal) {
			lhsTarget = fmt.Sprintf("%s (%s)", lhs, aVal)
		}
		var vals []string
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

const maxHintFlipSites = 3

func formatWeakAssertionHint(pt CheckPoint, flips []Flip) string {
	const suffix = ", yet all tests still passed (missing assertion or equivalent condition)"
	if isOrderedToken(pt.Original) {
		lhs := cleanOperandExpr(pt.LHSExpr, "LHS")
		rhs := cleanOperandExpr(pt.RHSExpr, "RHS")
		if len(flips) == 0 {
			return fmt.Sprintf("boundary %s == %s was executed, but all tests still passed (missing assertion or equivalent condition)", lhs, rhs)
		}
		sharedVal, includePerFlipVal := classifyBoundaryFlipValues(lhs, rhs, flips)
		target := fmt.Sprintf("%s == %s", lhs, rhs)
		if sharedVal != "" {
			target = fmt.Sprintf("%s (%s)", target, sharedVal)
		}
		sites, hasNamed := formatFlipSites(flips, includePerFlipVal)
		if hasNamed {
			return fmt.Sprintf("boundary %s was hit in %s%s", target, sites, suffix)
		}
		return fmt.Sprintf("boundary %s was hit (%s)%s", target, sites, suffix)
	}
	if len(flips) == 0 {
		return "comparison result flipped at runtime, but all tests still passed (missing assertion or equivalent condition)"
	}
	sites, hasNamed := formatFlipSites(flips, false)
	if hasNamed {
		return fmt.Sprintf("flipped in %s%s", sites, suffix)
	}
	return fmt.Sprintf("comparison result flipped (%s)%s", sites, suffix)
}

func classifyBoundaryFlipValues(lhs, rhs string, flips []Flip) (sharedVal string, perFlip bool) {
	var unique []string
	for _, f := range flips {
		if f.Value == "" {
			continue
		}
		found := false
		for _, u := range unique {
			if u == f.Value {
				found = true
				break
			}
		}
		if !found {
			unique = append(unique, f.Value)
		}
	}
	switch len(unique) {
	case 0:
		return "", false
	case 1:
		v := unique[0]
		if !sameLiteralValue(lhs, v) && !sameLiteralValue(rhs, v) {
			return v, false
		}
		return "", false
	default:
		return "", true
	}
}

func formatFlipSites(flips []Flip, includeVal bool) (string, bool) {
	limit := min(len(flips), maxHintFlipSites)
	parts := make([]string, 0, limit)
	hasNamed := false
	for _, f := range flips[:limit] {
		dir := fmt.Sprintf("%t -> %t", f.Original, f.Flipped)
		loc := ""
		if f.File != "" && f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line)
		}
		var detailParts []string
		if f.Test != "" && loc != "" {
			detailParts = append(detailParts, loc)
		}
		if includeVal && f.Value != "" {
			detailParts = append(detailParts, f.Value)
		}
		detailParts = append(detailParts, dir)
		details := strings.Join(detailParts, ", ")

		switch {
		case f.Test != "":
			hasNamed = true
			parts = append(parts, fmt.Sprintf("%s (%s)", f.Test, details))
		case loc != "":
			hasNamed = true
			parts = append(parts, fmt.Sprintf("%s (%s)", loc, details))
		default:
			parts = append(parts, details)
		}
	}
	out := strings.Join(parts, ", ")
	if extra := len(flips) - limit; extra > 0 {
		out += fmt.Sprintf(" (+%d more)", extra)
	}
	return out, hasNamed
}
