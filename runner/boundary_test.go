package runner

import (
	"go/token"
	"testing"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
)

func TestBoundaryFor(t *testing.T) {
	pt := mutator.MutationPoint{MutestID: 1, Original: token.LSS, LHSExpr: "x", RHSExpr: "limit"}
	hit := engine.BaselineHit{Reached: true, SawLT: true, LTA: "1", LTB: "2", SawGT: true, GTA: "3", GTB: "2"}
	cases := []struct {
		name   string
		pkg    *engine.InstrumentedPackage
		status string
	}{
		{"nil package", nil, ""},
		{"no tests", &engine.InstrumentedPackage{NoTests: true}, "no_tests"},
		{"invalid telemetry", &engine.InstrumentedPackage{}, ""},
		{"uncovered", &engine.InstrumentedPackage{Reached: map[int]bool{}}, "uncovered"},
		{"legacy reached", &engine.InstrumentedPackage{Reached: map[int]bool{1: true}}, ""},
		{"miss", &engine.InstrumentedPackage{Reached: map[int]bool{1: true}, Baseline: map[int]engine.BaselineHit{1: hit}}, "boundary_miss"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BoundaryFor(tc.pkg, pt)
			if tc.status == "" {
				if got != nil {
					t.Fatalf("got %+v", got)
				}
				return
			}
			if got == nil || got.Status != tc.status || got.LHS != "x" || got.RHS != "limit" {
				t.Fatalf("got %+v", got)
			}
			if tc.status == "boundary_miss" && (got.Hint == "" || got.Less == nil || got.Less.LHS != "1" || got.Greater == nil || got.Greater.LHS != "3") {
				t.Fatalf("got %+v", got)
			}
		})
	}
	hit.BoundaryHit = true
	got := BoundaryFor(&engine.InstrumentedPackage{Reached: map[int]bool{1: true}, Baseline: map[int]engine.BaselineHit{1: hit}}, pt)
	if got == nil || got.Status != "covered" || got.Less != nil || got.Greater != nil || got.Hint != "" {
		t.Fatalf("covered: %+v", got)
	}
	pt.Original = token.EQL
	if got := BoundaryFor(&engine.InstrumentedPackage{NoTests: true}, pt); got != nil {
		t.Fatalf("equality: %+v", got)
	}
}

func TestCoverageRejectsMissingTelemetry(t *testing.T) {
	pkg := &engine.InstrumentedPackage{Mutations: []mutator.MutationPoint{{Original: token.GTR}}}
	if _, err := CollectCoverage(map[string]*engine.InstrumentedPackage{"p": pkg}); err == nil {
		t.Fatal("missing telemetry reported as valid coverage")
	}
}

func TestCoverageCountsAndOrdersSites(t *testing.T) {
	pkg := &engine.InstrumentedPackage{
		Mutations: []mutator.MutationPoint{
			{Original: token.GTR, MutestID: 1, File: "a.go", Line: 9},
			{Original: token.LEQ, MutestID: 2, File: "a.go", Line: 3},
			{Original: token.GEQ, MutestID: 3, File: "a.go", Line: 2},
		},
		Reached: map[int]bool{1: true, 2: true},
		Baseline: map[int]engine.BaselineHit{
			1: {Reached: true, BoundaryHit: true},
			2: {Reached: true},
		},
	}
	s, err := CollectCoverage(map[string]*engine.InstrumentedPackage{"p": pkg})
	if err != nil {
		t.Fatal(err)
	}
	if s.Total != 3 || s.Covered != 1 || len(s.Results) != 3 {
		t.Fatalf("unexpected coverage: %+v", s)
	}
	for i, want := range []string{"uncovered", "boundary_miss", "covered"} {
		if got := s.Results[i].Boundary.Status; got != want {
			t.Errorf("site %d: got %q, want %q", i, got, want)
		}
	}
}
