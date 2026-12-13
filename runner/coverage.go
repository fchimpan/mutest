package runner

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
)

type CoverageResult struct {
	Point    mutator.MutationPoint
	Boundary *Boundary
}

type CoverageSummary struct {
	Total   int
	Covered int
	Results []CoverageResult
}

// CollectCoverage derives boundary coverage from the baseline, without running mutants.
func CollectCoverage(pkgs map[string]*engine.InstrumentedPackage) (*CoverageSummary, error) {
	s := &CoverageSummary{Results: []CoverageResult{}}
	for _, pkg := range pkgs {
		for _, pt := range pkg.Mutations {
			b := BoundaryFor(pkg, pt)
			if b == nil {
				return nil, fmt.Errorf("invalid boundary telemetry for %s:%d:%d", pt.File, pt.Line, pt.Column)
			}
			s.Results = append(s.Results, CoverageResult{Point: pt, Boundary: b})
			if b.Status == "covered" {
				s.Covered++
			}
		}
	}
	slices.SortFunc(s.Results, func(x, y CoverageResult) int {
		a, b := x.Point, y.Point
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column), cmp.Compare(a.ImportPath, b.ImportPath))
	})
	s.Total = len(s.Results)
	return s, nil
}
