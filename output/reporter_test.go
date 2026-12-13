package output

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fchimpan/mutest/config"
	"github.com/fchimpan/mutest/mutator"
	"github.com/fchimpan/mutest/runner"
)

func TestReporter_Info(t *testing.T) {
	var stdout, stderr bytes.Buffer

	textRep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	fmt.Fprint(textRep.Info(), "text")
	if stdout.String() != "text" || stderr.Len() != 0 {
		t.Error("text mode: Info() should return stdout")
	}

	jsonRep := NewReporter(config.Config{JSON: true}, &stdout, &stderr, "/")
	fmt.Fprint(jsonRep.Info(), "json")
	if stderr.String() != "json" || stdout.String() != "text" {
		t.Error("json mode: Info() should return stderr")
	}
}

func TestReporter_DryRun_TextEmpty(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	rep.DryRun(nil)
	if !strings.Contains(stdout.String(), "no mutation points found") {
		t.Errorf("expected 'no mutation points found', got: %q", stdout.String())
	}
}

func TestReporter_DryRun_TextWithPoints(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	rep.DryRun([]mutator.MutationPoint{{File: "/foo.go", Line: 1, Column: 1, Desc: "test"}})
	out := stdout.String()
	if strings.Contains(out, "no mutation points found") {
		t.Errorf("with points, should not say 'no mutation points found'; got: %q", out)
	}
	if !strings.Contains(out, "discovered 1 mutation points (dry run)") {
		t.Errorf("expected dry run header, got: %q", out)
	}
}

func TestReporter_DryRun_JSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{JSON: true}, &stdout, &stderr, "/")
	rep.DryRun([]mutator.MutationPoint{{File: "/foo.go", Line: 1, Column: 1, Desc: "test"}})
	out := stdout.String()
	if !strings.HasPrefix(strings.TrimSpace(out), "[") {
		t.Errorf("expected JSON array, got: %q", out)
	}
	if !strings.Contains(out, "foo.go") {
		t.Errorf("expected file name in JSON, got: %q", out)
	}
}

func TestReporter_NoMutationPoints_Text(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	rep.NoMutationPoints()
	if !strings.Contains(stdout.String(), "no mutation points found") {
		t.Errorf("expected 'no mutation points found', got: %q", stdout.String())
	}
}

func TestReporter_NoMutationPoints_JSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{JSON: true}, &stdout, &stderr, "/")
	rep.NoMutationPoints()
	out := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(out, "{") {
		t.Errorf("expected JSON object, got: %q", out)
	}
	if !strings.Contains(out, `"total":0`) {
		t.Errorf("expected total:0 in JSON, got: %q", out)
	}
}

func TestReporter_ProgressFunc_JSONNonVerboseReturnsNil(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{JSON: true, Verbose: false}, &stdout, &stderr, "/")
	if rep.ProgressFunc() != nil {
		t.Error("JSON non-verbose: ProgressFunc() should return nil")
	}
}

func TestReporter_ProgressFunc_JSONVerboseStreams(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{JSON: true, Verbose: true}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	if pf == nil {
		t.Fatal("JSON verbose: ProgressFunc() should not be nil")
	}
	pf(runner.Result{
		Point:    mutator.MutationPoint{File: "/foo.go", Line: 1, Column: 1, Desc: "test"},
		Killed:   true,
		Duration: time.Millisecond,
	}, 1, 1)
	out := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(out, "{") || !strings.Contains(out, `"status":"killed"`) {
		t.Errorf("expected JSON result with killed status, got: %q", out)
	}
}

func TestReporter_ProgressFunc_TextEmitsStatus(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	pf(runner.Result{
		Point:    mutator.MutationPoint{File: "/foo.go", Line: 1, Column: 1, Desc: "test"},
		Killed:   true,
		Duration: time.Millisecond,
	}, 1, 1)
	if !strings.Contains(stdout.String(), "--- KILLED:") {
		t.Errorf("expected '--- KILLED:' marker, got: %q", stdout.String())
	}
}

func TestReporter_ProgressFunc_TextEmitsSurvivorBadgeAndHintOnlyOnSurvived(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()

	pf(runner.Result{
		Point:  mutator.MutationPoint{File: "/foo.go", Line: 5, Column: 3, Desc: ">= to >"},
		Reason: runner.ReasonBoundaryMiss,
		Hint:   "boundary age == 18 was never tested (saw age = 10, 25)",
	}, 1, 4)
	// Survived without reason/hint omits trailing tag and Hint line.
	pf(runner.Result{
		Point: mutator.MutationPoint{File: "/foo.go", Line: 6, Column: 3, Desc: "< to <="},
	}, 2, 4)
	// Non-survived results (killed / errored) must never emit survivor tags or hints.
	pf(runner.Result{
		Point:  mutator.MutationPoint{File: "/foo.go", Line: 7, Column: 3, Desc: "> to >="},
		Killed: true,
		Reason: runner.ReasonBoundaryMiss,
		Hint:   "should not print",
	}, 3, 4)
	pf(runner.Result{
		Point:  mutator.MutationPoint{File: "/foo.go", Line: 8, Column: 3, Desc: "== to !="},
		Err:    errors.New("exec error"),
		Reason: runner.ReasonBoundaryMiss,
		Hint:   "should not print",
	}, 4, 4)

	want := "--- SURVIVED: foo.go:5:3  >= to > (0.00s) [boundary not tested]\n" +
		"        Hint: boundary age == 18 was never tested (saw age = 10, 25)\n" +
		"--- SURVIVED: foo.go:6:3  < to <= (0.00s)\n" +
		"--- KILLED: foo.go:7:3  > to >= (0.00s)\n" +
		"--- ERROR: foo.go:8:3  == to != (0.00s)\n"
	if stdout.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", stdout.String(), want)
	}
}

func TestReporter_ProgressFunc_TextVerboseWithOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{Verbose: true}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	pf(runner.Result{
		Point:    mutator.MutationPoint{File: "/foo.go", Line: 1, Column: 1, Desc: "test"},
		Killed:   true,
		Output:   "first line\nsecond line",
		Duration: time.Millisecond,
	}, 1, 1)
	out := stdout.String()
	if !strings.Contains(out, "        first line") {
		t.Errorf("expected indented 'first line', got: %q", out)
	}
	if !strings.Contains(out, "        second line") {
		t.Errorf("expected indented 'second line', got: %q", out)
	}
}

func TestReporter_ProgressFunc_TextVerboseEmptyOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{Verbose: true}, &stdout, &stderr, "/")
	pf := rep.ProgressFunc()
	pf(runner.Result{
		Point:    mutator.MutationPoint{File: "/foo.go", Line: 1, Column: 1, Desc: "test"},
		Killed:   true,
		Output:   "",
		Duration: time.Millisecond,
	}, 1, 1)
	for line := range strings.SplitSeq(stdout.String(), "\n") {
		if strings.HasPrefix(line, "        ") {
			t.Errorf("expected no indented output for empty Output, got line: %q", line)
		}
	}
}

func TestReporter_Summary_Text(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{}, &stdout, &stderr, "/")
	rep.Summary(&runner.Summary{Total: 3, Killed: 3})
	if !strings.Contains(stdout.String(), "Mutation Testing Summary") {
		t.Errorf("expected text summary header, got: %q", stdout.String())
	}
}

func TestReporter_Summary_JSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rep := NewReporter(config.Config{JSON: true}, &stdout, &stderr, "/")
	rep.Summary(&runner.Summary{Total: 3, Killed: 3})
	out := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(out, "{") {
		t.Errorf("expected JSON object, got: %q", out)
	}
}

func TestStatusOf(t *testing.T) {
	tests := []struct {
		name string
		res  runner.Result
		want string
	}{
		{"error", runner.Result{Err: fmt.Errorf("boom")}, "ERROR"},
		{"timeout", runner.Result{TimedOut: true}, "TIMEOUT"},
		{"survived", runner.Result{}, "SURVIVED"},
		{"killed", runner.Result{Killed: true}, "KILLED"},
		{"canceled", runner.Result{Canceled: true}, "CANCELED"},
		{"err takes precedence over timeout", runner.Result{Err: fmt.Errorf("x"), TimedOut: true}, "ERROR"},
		{"timeout takes precedence over killed", runner.Result{TimedOut: true, Killed: true}, "TIMEOUT"},
		{"canceled takes precedence over err", runner.Result{Canceled: true, Err: fmt.Errorf("x")}, "CANCELED"},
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
			rep := NewReporter(config.Config{JSON: true}, writer, io.Discard, "/")
			rep.NoMutationPoints()
			if !errors.Is(rep.Err(), tt.want) {
				t.Fatalf("lost output failure: %v", rep.Err())
			}
			rep.NoMutationPoints()
			if writer.calls != 1 || !errors.Is(rep.Err(), tt.want) {
				t.Fatalf("failure was not retained: calls=%d err=%v", writer.calls, rep.Err())
			}
		})
	}
}

func TestCoverageText(t *testing.T) {
	var buf bytes.Buffer
	rep := NewReporter(config.Config{}, &buf, io.Discard, "/work")
	rep.Coverage(&runner.CoverageSummary{})
	if got := buf.String(); got != "Boundary coverage: n/a (0/0)\n" {
		t.Fatal(got)
	}
	buf.Reset()
	rep.Coverage(&runner.CoverageSummary{Total: 3, Covered: 1, Results: []runner.CoverageResult{
		{Point: mutator.MutationPoint{File: "/work/a.go", Line: 1}, Boundary: &runner.Boundary{Status: "covered"}},
		{Point: mutator.MutationPoint{File: "/work/a.go", Line: 2, Column: 3}, Boundary: &runner.Boundary{Status: "boundary_miss", Hint: "try 18"}},
		{Point: mutator.MutationPoint{File: "/work/a.go", Line: 4, Column: 5}, Boundary: &runner.Boundary{Status: "uncovered"}},
	}})
	want := "a.go:2:3: boundary_miss: try 18\na.go:4:5: uncovered\nBoundary coverage: 33.3% (1/3)\n"
	if got := buf.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCoverageJSONEmpty(t *testing.T) {
	var buf bytes.Buffer
	rep := NewReporter(config.Config{JSON: true}, &buf, io.Discard, "/work")
	rep.Coverage(&runner.CoverageSummary{})
	if got := buf.String(); !strings.Contains(got, `"boundary_coverage":null`) || !strings.Contains(got, `"results":[]`) {
		t.Fatal(got)
	}
}
