package output

import (
	"fmt"
	"strings"

	"github.com/fchimpan/mutest/runner"
)

type coverageResult struct {
	File     string           `json:"file"`
	Package  string           `json:"package"`
	Line     int              `json:"line"`
	Column   int              `json:"column"`
	Original string           `json:"original"`
	Source   string           `json:"source"`
	Boundary *runner.Boundary `json:"boundary"`
}

type coverageReport struct {
	Total            int              `json:"total"`
	Covered          int              `json:"covered"`
	BoundaryCoverage *float64         `json:"boundary_coverage"`
	Results          []coverageResult `json:"results"`
}

// Coverage reports baseline boundary coverage; JSON is always a single object.
func (r *Reporter) Coverage(s *runner.CoverageSummary) {
	if r.cfg.JSON {
		report := coverageReport{Total: s.Total, Covered: s.Covered, Results: make([]coverageResult, 0, len(s.Results))}
		if s.Total > 0 {
			v := 100 * float64(s.Covered) / float64(s.Total)
			report.BoundaryCoverage = &v
		}
		for _, result := range s.Results {
			p := result.Point
			report.Results = append(report.Results, coverageResult{
				File: r.rpc.Get(p.File), Package: p.Package, Line: p.Line, Column: p.Column,
				Original: p.Original.String(), Source: strings.TrimSpace(p.SourceLine), Boundary: result.Boundary,
			})
		}
		NewJSONEncoder(r.stdout).Encode(report)
		return
	}
	for _, result := range s.Results {
		if result.Boundary.Status == "covered" {
			continue
		}
		p := result.Point
		fmt.Fprintf(r.stdout, "%s:%d:%d: %s", r.rpc.Get(p.File), p.Line, p.Column, result.Boundary.Status)
		if result.Boundary.Hint != "" {
			fmt.Fprintf(r.stdout, ": %s", result.Boundary.Hint)
		}
		fmt.Fprintln(r.stdout)
	}
	if s.Total == 0 {
		fmt.Fprintln(r.stdout, "Boundary coverage: n/a (0/0)")
		return
	}
	fmt.Fprintf(r.stdout, "Boundary coverage: %.1f%% (%d/%d)\n", 100*float64(s.Covered)/float64(s.Total), s.Covered, s.Total)
}
