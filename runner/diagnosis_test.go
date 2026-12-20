package runner

import (
	"context"
	"go/token"
	"strings"
	"testing"
	"time"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
)

func TestCleanOperandExprAndSameLiteralValue(t *testing.T) {
	if got := cleanOperandExpr("  \t\n ", "LHS"); got != "LHS" {
		t.Errorf("blank expr: got %q, want LHS", got)
	}
	if got := cleanOperandExpr("  a +\n\tb  ", "LHS"); got != "a + b" {
		t.Errorf("multi-whitespace expr: got %q, want 'a + b'", got)
	}
	exact32 := strings.Repeat("x", 32)
	if got := cleanOperandExpr(exact32, "LHS"); got != exact32 {
		t.Errorf("exact 32 runes must not truncate: got %q", got)
	}
	over33 := strings.Repeat("y", 33)
	wantTrunc := strings.Repeat("y", 29) + "..."
	if got := cleanOperandExpr(over33, "LHS"); got != wantTrunc {
		t.Errorf("33 runes must truncate to 32 chars: got %q, want %q", got, wantTrunc)
	}

	if !sameLiteralValue("18", "18") {
		t.Error("exact match should be true")
	}
	if !sameLiteralValue("18.0", "18") {
		t.Error(".0 float literal matching integer formatting should be true")
	}
	if sameLiteralValue("18.0", "19") {
		t.Error("mismatched .0 float literal should be false")
	}
	if sameLiteralValue("maxRetries", "18") {
		t.Error("identifier vs literal should be false")
	}
}

func TestFormatBoundaryMissHint(t *testing.T) {
	cases := []struct {
		name string
		pt   mutator.MutationPoint
		hit  engine.BaselineHit
		want string
	}{
		{
			name: "fixed_rhs_literal_both_sides",
			pt:   mutator.MutationPoint{Original: token.GEQ, LHSExpr: "age", RHSExpr: "18"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true, VaryLHS: true,
				LTA: "10", LTB: "18", GTA: "25", GTB: "18",
			},
			want: "boundary age == 18 was never tested (saw age = 10, 25)",
		},
		{
			name: "fixed_rhs_literal_single_side_lt",
			pt:   mutator.MutationPoint{Original: token.GTR, LHSExpr: "n", RHSExpr: "0"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true,
				LTA: "-1", LTB: "0",
			},
			want: "boundary n == 0 was never tested (saw n = -1)",
		},
		{
			name: "fixed_rhs_literal_single_side_gt",
			pt:   mutator.MutationPoint{Original: token.GTR, LHSExpr: "n", RHSExpr: "0"},
			hit: engine.BaselineHit{
				Reached: true, SawGT: true,
				GTA: "5", GTB: "0",
			},
			want: "boundary n == 0 was never tested (saw n = 5)",
		},
		{
			name: "fixed_rhs_duplicate_samples_deduped",
			pt:   mutator.MutationPoint{Original: token.GTR, LHSExpr: "n", RHSExpr: "0"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true,
				LTA: "5", LTB: "0", GTA: "5", GTB: "0",
			},
			want: "boundary n == 0 was never tested (saw n = 5)",
		},
		{
			name: "fixed_rhs_without_side_samples",
			pt:   mutator.MutationPoint{Original: token.GTR, LHSExpr: "n", RHSExpr: "0"},
			hit: engine.BaselineHit{
				Reached: true, VaryLHS: true,
				LTB: "0",
			},
			want: "boundary n == 0 was never tested",
		},
		{
			name: "fixed_rhs_variable_constant_runtime_val",
			pt:   mutator.MutationPoint{Original: token.LSS, LHSExpr: "v", RHSExpr: "lo"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true, VaryLHS: true,
				LTA: "-5", LTB: "1", GTA: "5", GTB: "1",
			},
			want: "boundary v == lo (1) was never tested (saw v = -5, 5)",
		},
		{
			name: "fixed_lhs_yoda_literal_ascending_rhs_order",
			pt:   mutator.MutationPoint{Original: token.LEQ, LHSExpr: "18", RHSExpr: "age"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true, VaryRHS: true,
				LTA: "18", LTB: "25", GTA: "18", GTB: "10",
			},
			want: "boundary 18 == age was never tested (saw age = 10, 25)",
		},
		{
			name: "fixed_lhs_yoda_duplicate_samples_deduped",
			pt:   mutator.MutationPoint{Original: token.LEQ, LHSExpr: "18", RHSExpr: "age"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true, VaryRHS: true,
				LTA: "18", LTB: "10", GTA: "18", GTB: "10",
			},
			want: "boundary 18 == age was never tested (saw age = 10)",
		},
		{
			name: "fixed_lhs_yoda_without_side_samples",
			pt:   mutator.MutationPoint{Original: token.LEQ, LHSExpr: "18", RHSExpr: "age"},
			hit: engine.BaselineHit{
				Reached: true, VaryRHS: true,
				LTA: "18",
			},
			want: "boundary 18 == age was never tested",
		},
		{
			name: "fixed_lhs_yoda_variable_constant_runtime_val",
			pt:   mutator.MutationPoint{Original: token.LSS, LHSExpr: "minLimit", RHSExpr: "count"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, VaryRHS: true,
				LTA: "0", LTB: "3",
			},
			want: "boundary minLimit (0) == count was never tested (saw count = 3)",
		},
		{
			name: "both_operands_varied",
			pt:   mutator.MutationPoint{Original: token.GEQ, LHSExpr: "balance", RHSExpr: "price"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true, SawGT: true, VaryLHS: true, VaryRHS: true,
				LTA: "20", LTB: "30", GTA: "100", GTB: "50",
			},
			want: "boundary balance == price was never tested (saw (20, 30), (100, 50))",
		},
		{
			name: "single_call_two_variables",
			pt:   mutator.MutationPoint{Original: token.LSS, LHSExpr: "a", RHSExpr: "b"},
			hit: engine.BaselineHit{
				Reached: true, SawLT: true,
				LTA: "5", LTB: "10",
			},
			want: "boundary a == b was never tested (saw (5, 10))",
		},
		{
			name: "nan_only_no_lt_or_gt_samples",
			pt:   mutator.MutationPoint{Original: token.GTR, LHSExpr: "x", RHSExpr: "0.0"},
			hit: engine.BaselineHit{
				Reached: true,
			},
			want: "boundary x == 0.0 was never tested",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatBoundaryMissHint(tc.pt, tc.hit); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatWeakAssertionHint(t *testing.T) {
	for _, op := range []token.Token{token.GTR, token.GEQ, token.LSS, token.LEQ} {
		got := formatWeakAssertionHint(mutator.MutationPoint{Original: op, LHSExpr: "a", RHSExpr: "b"}, nil)
		if !strings.Contains(got, "boundary a == b was executed") {
			t.Errorf("ordered op %s: got %q", op, got)
		}
	}
	for _, op := range []token.Token{token.EQL, token.NEQ} {
		got := formatWeakAssertionHint(mutator.MutationPoint{Original: op, LHSExpr: "a", RHSExpr: "b"}, nil)
		if !strings.Contains(got, "comparison result flipped at runtime") {
			t.Errorf("equality op %s: got %q", op, got)
		}
	}

	cases := []struct {
		name  string
		pt    mutator.MutationPoint
		flips []Flip
		want  string
	}{
		{
			name: "equality_single_named_test",
			pt:   mutator.MutationPoint{Original: token.EQL, LHSExpr: "role", RHSExpr: `"admin"`},
			flips: []Flip{
				{Test: "TestProcessOrder", File: "/repo/order_test.go", Line: 12, Original: true, Mutated: false},
			},
			want: "flipped in TestProcessOrder (order_test.go:12, true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "equality_multiple_and_capped",
			pt:   mutator.MutationPoint{Original: token.NEQ, LHSExpr: "a", RHSExpr: "b"},
			flips: []Flip{
				{Test: "TestA", File: "/repo/a_test.go", Line: 10, Original: true, Mutated: false},
				{Test: "TestB", File: "/repo/b_test.go", Line: 20, Original: false, Mutated: true},
				{Test: "TestC", File: "/repo/c_test.go", Line: 30, Original: true, Mutated: false},
				{Test: "TestD", File: "/repo/d_test.go", Line: 40, Original: false, Mutated: true},
			},
			want: "flipped in TestA (a_test.go:10, true -> false), TestB (b_test.go:20, false -> true), TestC (c_test.go:30, true -> false) (+1 more), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "ordered_literal_rhs_omits_redundant_value",
			pt:   mutator.MutationPoint{Original: token.GEQ, LHSExpr: "age", RHSExpr: "18"},
			flips: []Flip{
				{Test: "TestIsAdult", File: "/repo/calc_test.go", Line: 15, Original: true, Mutated: false, Value: "18"},
			},
			want: "boundary age == 18 was hit in TestIsAdult (calc_test.go:15, true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "ordered_variable_rhs_includes_shared_value",
			pt:   mutator.MutationPoint{Original: token.LSS, LHSExpr: "retries", RHSExpr: "maxRetries"},
			flips: []Flip{
				{Test: "TestRetry", File: "/repo/retry_test.go", Line: 22, Original: false, Mutated: true, Value: "3"},
			},
			want: "boundary retries == maxRetries (3) was hit in TestRetry (retry_test.go:22, false -> true), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "ordered_multiple_distinct_values_shown_per_site",
			pt:   mutator.MutationPoint{Original: token.GEQ, LHSExpr: "a", RHSExpr: "b"},
			flips: []Flip{
				{Test: "TestCmp", File: "/repo/cmp_test.go", Line: 10, Original: true, Mutated: false, Value: "3"},
				{Test: "TestCmp", File: "/repo/cmp_test.go", Line: 15, Original: true, Mutated: false, Value: "10"},
			},
			want: "boundary a == b was hit in TestCmp (cmp_test.go:10, 3, true -> false), TestCmp (cmp_test.go:15, 10, true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "equality_anonymous_caller",
			pt:   mutator.MutationPoint{Original: token.EQL, LHSExpr: "x", RHSExpr: "y"},
			flips: []Flip{
				{Original: true, Mutated: false},
			},
			want: "comparison result flipped (true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "equality_line_zero_omits_file_location",
			pt:   mutator.MutationPoint{Original: token.EQL, LHSExpr: "x", RHSExpr: "y"},
			flips: []Flip{
				{Test: "TestNoLine", File: "/repo/x_test.go", Line: 0, Original: true, Mutated: false},
			},
			want: "flipped in TestNoLine (true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "equality_file_location_without_test_name",
			pt:   mutator.MutationPoint{Original: token.EQL, LHSExpr: "x", RHSExpr: "y"},
			flips: []Flip{
				{File: "/repo/x_test.go", Line: 15, Original: false, Mutated: true},
			},
			want: "flipped in x_test.go:15 (false -> true), yet all tests still passed (missing assertion or equivalent mutant)",
		},
		{
			name: "ordered_constant_without_value_or_caller",
			pt:   mutator.MutationPoint{Original: token.LEQ, LHSExpr: "c", RHSExpr: "4"},
			flips: []Flip{
				{Original: true, Mutated: false},
			},
			want: "boundary c == 4 was hit (true -> false), yet all tests still passed (missing assertion or equivalent mutant)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatWeakAssertionHint(tc.pt, tc.flips); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestRunInstrumented_BoundaryShortcutAndReasons(t *testing.T) {
	t.Run("boundary_miss_skips_binary_even_when_stub_would_fail", func(t *testing.T) {
		t.Setenv("MUTEST_STUB", "fail") // if binary were spawned, mutant would be marked KILLED

		pkg := &engine.InstrumentedPackage{
			ImportPath: "example.com/shortcut",
			BinaryPath: stubBin,
			Reached:    map[int]bool{1: true, 2: true},
			Baseline: map[int]engine.BaselineHit{
				// ID 1: ordered comparison where a == b was NOT hit -> must skip binary and survive
				1: {Reached: true, BoundaryHit: false, SawLT: true, LTA: "10", LTB: "18"},
				// ID 2: ordered comparison where a == b WAS hit -> must run binary and be killed
				2: {Reached: true, BoundaryHit: true},
				// ID 3: omitted (unreached) -> must skip binary with ReasonUncovered
			},
			Mutations: []mutator.MutationPoint{
				{MutestID: 1, File: "/x/lib.go", Line: 1, Original: token.GEQ, Mutated: token.GTR, LHSExpr: "age", RHSExpr: "18"},
				{MutestID: 2, File: "/x/lib.go", Line: 2, Original: token.GTR, Mutated: token.GEQ, LHSExpr: "n", RHSExpr: "0"},
				{MutestID: 3, File: "/x/lib.go", Line: 3, Original: token.LSS, Mutated: token.LEQ, LHSExpr: "x", RHSExpr: "1"},
			},
		}

		s, _ := runPkgs(t, context.Background(), Config{Workers: 1, Timeout: 5 * time.Second}, pkg)
		if s.Total != 3 || s.Killed != 1 || s.Survived != 2 {
			t.Fatalf("unexpected summary: %+v", s)
		}
		if s.Results[0].Reason != ReasonBoundaryMiss || !strings.Contains(s.Results[0].Hint, "age == 18") {
			t.Errorf("ID 1 expected ReasonBoundaryMiss with hint, got reason=%q hint=%q", s.Results[0].Reason, s.Results[0].Hint)
		}
		if !s.Results[1].Killed || s.Results[1].Reason != "" {
			t.Errorf("ID 2 expected Killed with empty Reason, got %+v", s.Results[1])
		}
		if s.Results[2].Reason != ReasonUncovered {
			t.Errorf("ID 3 expected ReasonUncovered, got %q", s.Results[2].Reason)
		}
	})

	t.Run("equality_never_uses_boundary_shortcut_and_diagnoses_weak_assertion_on_pass", func(t *testing.T) {
		t.Setenv("MUTEST_STUB", "pass")

		pkg := &engine.InstrumentedPackage{
			ImportPath: "example.com/weak",
			BinaryPath: stubBin,
			Reached:    map[int]bool{1: true},
			Baseline: map[int]engine.BaselineHit{
				1: {Reached: true, BoundaryHit: false},
			},
			Mutations: []mutator.MutationPoint{
				{MutestID: 1, File: "/x/lib.go", Line: 1, Original: token.EQL, Mutated: token.NEQ, LHSExpr: "role", RHSExpr: `"admin"`},
			},
		}

		s, _ := runPkgs(t, context.Background(), Config{Workers: 1, Timeout: 5 * time.Second}, pkg)
		if s.Survived != 1 || s.Results[0].Reason != ReasonWeakAssertion {
			t.Fatalf("expected survived with ReasonWeakAssertion, got %+v", s.Results[0])
		}
	})
}

func TestPackageCallBoundSaturation(t *testing.T) {
	if got := packageCallBound(nil); got != 0 {
		t.Errorf("nil baseline: got %d, want 0", got)
	}
	if got := packageCallBound(map[int]engine.BaselineHit{
		1: {CallBound: 16},
		2: {CallBound: 32},
	}); got != 48 {
		t.Errorf("normal sum: got %d, want 48", got)
	}
	if got := packageCallBound(map[int]engine.BaselineHit{
		1: {CallBound: maxPackageCallBound},
		2: {CallBound: 1},
	}); got != maxPackageCallBound {
		t.Errorf("exact max element saturation: got %d, want %d", got, maxPackageCallBound)
	}
	if got := packageCallBound(map[int]engine.BaselineHit{
		1: {CallBound: maxPackageCallBound - 10},
		2: {CallBound: 10},
	}); got != maxPackageCallBound {
		t.Errorf("sum reaching exact max saturation: got %d, want %d", got, maxPackageCallBound)
	}
}

func TestRunInstrumented_LoopSentinelClassification(t *testing.T) {
	t.Run("sentinel_written_marks_timeout_with_and_without_output", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			logLine string
			wantOut string
		}{
			{"empty_output", "", "mutest: infinite loop detected"},
			{"non_empty_output", "partial log", "partial log\n\nmutest: infinite loop detected"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("MUTEST_STUB", "loop")
				t.Setenv("MUTEST_STUB_LOG", tc.logLine)
				pkg := &engine.InstrumentedPackage{
					ImportPath: "example.com/loopstub",
					BinaryPath: stubBin,
					TempDir:    t.TempDir(),
					Reached:    map[int]bool{1: true},
					Baseline: map[int]engine.BaselineHit{
						1: {Reached: true, BoundaryHit: true, CallBound: 16},
					},
					Mutations: []mutator.MutationPoint{
						{MutestID: 1, File: "/x/lib.go", Line: 1, Original: token.GTR, Mutated: token.GEQ},
					},
				}
				s, _ := runPkgs(t, context.Background(), Config{Workers: 1, Timeout: 5 * time.Second}, pkg)
				if s.TimedOut != 1 || !s.Results[0].TimedOut || s.Results[0].Killed {
					t.Fatalf("expected TimedOut=1, got %+v", s.Results[0])
				}
				if s.Results[0].Output != tc.wantOut {
					t.Errorf("Output = %q, want %q", s.Results[0].Output, tc.wantOut)
				}
			})
		}
	})

	t.Run("no_loop_sentinel_when_callbound_zero_or_tempdir_empty", func(t *testing.T) {
		t.Setenv("MUTEST_STUB", "loop")
		for _, tc := range []struct {
			name string
			pkg  *engine.InstrumentedPackage
		}{
			{
				name: "zero_call_bound",
				pkg: &engine.InstrumentedPackage{
					ImportPath: "example.com/zero",
					BinaryPath: stubBin,
					TempDir:    t.TempDir(),
					Reached:    map[int]bool{1: true},
					Baseline:   map[int]engine.BaselineHit{1: {Reached: true, BoundaryHit: true, CallBound: 0}},
					Mutations:  []mutator.MutationPoint{{MutestID: 1, File: "/x/lib.go", Line: 1, Original: token.GTR, Mutated: token.GEQ}},
				},
			},
			{
				name: "empty_temp_dir",
				pkg: &engine.InstrumentedPackage{
					ImportPath: "example.com/notmp",
					BinaryPath: stubBin,
					TempDir:    "",
					Reached:    map[int]bool{1: true},
					Baseline:   map[int]engine.BaselineHit{1: {Reached: true, BoundaryHit: true, CallBound: 16}},
					Mutations:  []mutator.MutationPoint{{MutestID: 1, File: "/x/lib.go", Line: 1, Original: token.GTR, Mutated: token.GEQ}},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, _ := runPkgs(t, context.Background(), Config{Workers: 1, Timeout: 5 * time.Second}, tc.pkg)
				if s.TimedOut != 0 || s.Survived != 1 {
					t.Fatalf("expected Survived=1 TimedOut=0, got %+v", s)
				}
			})
		}
	})
}
