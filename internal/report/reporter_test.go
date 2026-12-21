package report

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/fchimpan/offby/internal/linter"
	"io"
	"strings"
	"testing"
	"time"
)

func TestReporter_InfoAlwaysUsesStderr(t *testing.T) {
	for _, cfg := range []Options{
		{},
		{Format: FormatLint},
		{JSON: true},
		{Format: FormatGitHub},
	} {
		var stdout, stderr bytes.Buffer
		rep := NewReporter(cfg, &stdout, &stderr, "/")
		fmt.Fprint(rep.Info(), "progress")
		if stdout.Len() != 0 || stderr.String() != "progress" {
			t.Errorf("format=%q: expected Info() on stderr only, got stdout=%q stderr=%q",
				cfg.EffectiveFormat(), stdout.String(), stderr.String())
		}
	}
}

func TestReporter_DryRun_LintEmpty(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{}, &stdout, &stderr, "/")
	rep.DryRun(nil)
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout, got: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "no checks found") {
		t.Errorf("expected 'no checks found' on stderr, got: %q", stderr.String())
	}
}

func TestReporter_DryRun_LintWithPoints(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{}, &stdout, &stderr, "/")
	rep.DryRun([]linter.CheckPoint{{File: "/foo.go", Line: 5, Column: 7, Desc: "> to >="}})
	if stdout.String() != "foo.go:5:7: > to >=\n" {
		t.Errorf("unexpected dry-run stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "discovered 1 checks (dry run)") {
		t.Errorf("expected dry-run count on stderr, got: %q", stderr.String())
	}
}

func TestReporter_DryRun_JSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{JSON: true}, &stdout, &stderr, "/")
	rep.DryRun([]linter.CheckPoint{{File: "/foo.go", Line: 1, Column: 1, Desc: "test"}})
	out := stdout.String()
	if !strings.HasPrefix(strings.TrimSpace(out), "[") {
		t.Errorf("expected JSON array, got: %q", out)
	}
	if !strings.Contains(out, "foo.go") {
		t.Errorf("expected file name in JSON, got: %q", out)
	}
}

func TestReporter_NoChecks_Lint(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{}, &stdout, &stderr, "/")
	rep.NoChecks()
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout, got: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "no checks found") {
		t.Errorf("expected 'no checks found' on stderr, got: %q", stderr.String())
	}
}

func TestReporter_NoChecks_JSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{JSON: true}, &stdout, &stderr, "/")
	rep.NoChecks()
	out := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(out, "{") || !strings.Contains(out, `"total":0`) {
		t.Errorf("expected JSON summary with total:0, got: %q", out)
	}
}

func TestReporter_ProgressFunc_NonVerboseReturnsNil(t *testing.T) {
	for _, cfg := range []Options{
		{},
		{JSON: true},
		{Format: FormatGitHub},
	} {
		var stdout, stderr bytes.Buffer
		rep := NewReporter(cfg, &stdout, &stderr, "/")
		if rep.ProgressFunc() != nil {
			t.Errorf("format=%q non-verbose: ProgressFunc() should return nil", cfg.EffectiveFormat())
		}
	}
}

func TestReporter_ProgressFunc_JSONVerboseStreams(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{JSON: true, Verbose: true}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	if pf == nil {
		t.Fatal("JSON verbose: ProgressFunc() should not be nil")
	}
	pf(linter.Result{
		Point:    linter.CheckPoint{File: "/foo.go", Line: 1, Column: 1, Desc: "test"},
		Passed:   true,
		Duration: time.Millisecond,
	}, 1, 1)
	out := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(out, "{") || !strings.Contains(out, `"status":"passed"`) {
		t.Errorf("expected JSON result with killed status, got: %q", out)
	}
}

func TestReporter_ProgressFunc_LintVerboseStreamsStatusesAndOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{Verbose: true}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	if pf == nil {
		t.Fatal("lint verbose: ProgressFunc() should not be nil")
	}

	pf(linter.Result{
		Point:  linter.CheckPoint{File: "/foo.go", Line: 5, Column: 3, Desc: ">= to >"},
		Reason: linter.ReasonBoundaryMiss,
		Hint:   "boundary age == 18 was never tested (saw age = 10, 25)",
	}, 1, 3)
	pf(linter.Result{
		Point:  linter.CheckPoint{File: "/foo.go", Line: 7, Column: 3, Desc: "> to >="},
		Passed: true,
		Output: "first line\nsecond line",
	}, 2, 3)
	pf(linter.Result{
		Point: linter.CheckPoint{File: "/foo.go", Line: 8, Column: 3, Desc: "== to !="},
		Err:   errors.New("exec error"),
	}, 3, 3)

	want := "" +
		"FAIL foo.go:5:3: [boundary-miss] >= to > (0.00s)\n" +
		"        Hint: boundary age == 18 was never tested (saw age = 10, 25)\n" +
		"PASS foo.go:7:3: > to >= (0.00s)\n" +
		"        first line\n" +
		"        second line\n" +
		"ERROR foo.go:8:3: [error] == to != (0.00s)\n" +
		"        Error: exec error\n"
	if stdout.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", stdout.String(), want)
	}
}

func TestReporter_Summary_LintAndJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{}, &stdout, &stderr, "/")
	rep.Summary(&linter.Summary{
		Total:  2,
		Passed: 1,
		Gaps:   1,
		Results: []linter.Result{
			{Point: linter.CheckPoint{File: "/a.go", Line: 1, Column: 2, Desc: "> to >="}, Passed: true},
			{Point: linter.CheckPoint{File: "/a.go", Line: 5, Column: 9, Desc: "< to <="}, Reason: linter.ReasonUncovered, Hint: "no test executed this comparison"},
		},
	})
	if stdout.String() != "a.go:5:9: [uncovered] < to <= not caught: no test executed this comparison\n" {
		t.Errorf("unexpected lint stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "offby: 2 checks (1 passed, 1 gaps, 50.0% verified)") {
		t.Errorf("unexpected lint stderr summary: %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	jsonRep := NewReporter(Options{JSON: true}, &stdout, &stderr, "/")
	jsonRep.Summary(&linter.Summary{Total: 3, Passed: 3})
	if !strings.HasPrefix(strings.TrimSpace(stdout.String()), "{") {
		t.Errorf("expected JSON object, got: %q", stdout.String())
	}
}

func TestStatusOf(t *testing.T) {
	tests := []struct {
		name string
		res  linter.Result
		want string
	}{
		{"error", linter.Result{Err: fmt.Errorf("boom")}, "ERROR"},
		{"timeout", linter.Result{TimedOut: true}, "TIMEOUT"},
		{"survived", linter.Result{}, "FAIL"},
		{"killed", linter.Result{Passed: true}, "PASS"},
		{"canceled", linter.Result{Canceled: true}, "CANCELED"},
		{"err takes precedence over timeout", linter.Result{Err: fmt.Errorf("x"), TimedOut: true}, "ERROR"},
		{"timeout takes precedence over killed", linter.Result{TimedOut: true, Passed: true}, "TIMEOUT"},
		{"canceled takes precedence over err", linter.Result{Canceled: true, Err: fmt.Errorf("x")}, "CANCELED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := statusOf(tt.res); got != tt.want {
				t.Errorf("statusOf() = %q, want %q", got, tt.want)
			}
		})
	}
}

type failingOutput struct {
	err   error
	short bool
	calls int
}

func (w *failingOutput) Write(p []byte) (int, error) {
	w.calls++
	if w.short {
		return len(p) - 1, w.err
	}
	return len(p), w.err
}

func TestReporterRetainsFirstWriteFailure(t *testing.T) {
	diskErr := errors.New("disk full")
	for _, tt := range []struct {
		name     string
		short    bool
		writeErr error
		want     error
	}{
		{
			name:  "short write",
			short: true,
			want:  io.ErrShortWrite,
		},
		{
			name:     "partial failure",
			short:    true,
			writeErr: diskErr,
			want:     diskErr,
		},
		{
			name:     "full length failure",
			writeErr: diskErr,
			want:     diskErr,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writer := &failingOutput{err: tt.writeErr, short: tt.short}
			rep := NewReporter(Options{JSON: true}, writer, io.Discard, "/")
			rep.NoChecks()
			if !errors.Is(rep.Err(), tt.want) {
				t.Fatalf("lost output failure: %v", rep.Err())
			}
			rep.NoChecks()
			if writer.calls != 1 || !errors.Is(rep.Err(), tt.want) {
				t.Fatalf("failure was not retained: calls=%d err=%v", writer.calls, rep.Err())
			}
		})
	}
}

func TestCoverageLint(t *testing.T) {
	var buf bytes.Buffer
	rep := NewReporter(Options{}, &buf, io.Discard, "/work")
	rep.Coverage(&linter.CoverageSummary{})
	if got := buf.String(); got != "Boundary coverage: n/a (0/0)\n" {
		t.Fatal(got)
	}
	buf.Reset()
	rep.Coverage(&linter.CoverageSummary{Total: 3, Covered: 1, Results: []linter.CoverageResult{
		{Point: linter.CheckPoint{File: "/work/a.go", Line: 1}, Boundary: &linter.Boundary{Status: "covered"}},
		{Point: linter.CheckPoint{File: "/work/a.go", Line: 2, Column: 3}, Boundary: &linter.Boundary{Status: "boundary_miss", Hint: "try 18"}},
		{Point: linter.CheckPoint{File: "/work/a.go", Line: 4, Column: 5}, Boundary: &linter.Boundary{Status: "uncovered"}},
	}})
	want := "a.go:2:3: [boundary-miss] try 18\na.go:4:5: [uncovered]\nBoundary coverage: 33.3% (1/3)\n"
	if got := buf.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCoverageJSONEmpty(t *testing.T) {
	var buf bytes.Buffer
	rep := NewReporter(Options{JSON: true}, &buf, io.Discard, "/work")
	rep.Coverage(&linter.CoverageSummary{})
	if got := buf.String(); !strings.Contains(got, `"boundary_coverage":null`) || !strings.Contains(got, `"results":[]`) {
		t.Fatal(got)
	}
}
