package runner

import (
	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
)

// OperandPair holds formatted operand values observed in a baseline run.
type OperandPair struct {
	LHS string `json:"lhs"`
	RHS string `json:"rhs"`
}

// Boundary describes baseline coverage of an ordered comparison's equality boundary.
type Boundary struct {
	Status  string       `json:"status"`
	Hint    string       `json:"hint,omitempty"`
	LHS     string       `json:"lhs,omitempty"`
	RHS     string       `json:"rhs,omitempty"`
	Less    *OperandPair `json:"less,omitempty"`
	Greater *OperandPair `json:"greater,omitempty"`
}

// BoundaryFor returns boundary coverage when baseline telemetry supports it.
func BoundaryFor(pkg *engine.InstrumentedPackage, pt mutator.MutationPoint) *Boundary {
	if pkg == nil || !isOrderedToken(pt.Original) {
		return nil
	}
	b := &Boundary{LHS: pt.LHSExpr, RHS: pt.RHSExpr}
	if pkg.NoTests {
		b.Status = "no_tests"
		return b
	}
	if pkg.Reached == nil {
		return nil
	}
	if !pkg.Reached[pt.MutestID] {
		b.Status = "uncovered"
		return b
	}
	hit, ok := pkg.Baseline[pt.MutestID]
	if !ok || !hit.Reached {
		return nil
	}
	if hit.BoundaryHit {
		b.Status = "covered"
		return b
	}
	if hit.SawLT && hit.LTA != "" && hit.LTB != "" {
		b.Less = &OperandPair{LHS: hit.LTA, RHS: hit.LTB}
	}
	if hit.SawGT && hit.GTA != "" && hit.GTB != "" {
		b.Greater = &OperandPair{LHS: hit.GTA, RHS: hit.GTB}
	}
	b.Status = string(ReasonBoundaryMiss)
	b.Hint = formatBoundaryMissHint(pt, hit)
	return b
}
