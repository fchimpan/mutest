package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/fchimpan/offby/internal/linter"
	"github.com/fchimpan/offby/internal/report"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRun_WithTestProject(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		Verbose:  true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	out := stdout.String()

	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound, got %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
	}
	if !strings.Contains(stderr.String(), "offby: ") || !strings.Contains(stderr.String(), "checks (") {
		t.Errorf("stderr should contain linter summary, got: %s", stderr.String())
	}
	if !strings.Contains(out, "PASS ") && !strings.Contains(out, "FAIL ") {
		t.Errorf("verbose output should contain PASS or FAIL markers, got: %s", out)
	}
}

func TestRun_NoChecks(t *testing.T) {
	tmpDir := t.TempDir()

	for name, content := range map[string]string{
		"go.mod":        "module example.com/empty\n\ngo 1.21\n",
		"empty.go":      "package empty\n\nfunc Add(a, b int) int { return a + b }\n",
		"empty_test.go": "package empty\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1,2) != 3 { t.Fail() } }\n",
	} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when no checks found, got: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "no checks found") {
		t.Errorf("expected 'no checks found' on stderr, got: %s", stderr.String())
	}
}

func TestRun_InvalidPattern(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./nonexistent_package_xyz"},
		Workers:  1,
		Timeout:  10 * time.Second,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	requireIs(t, err, ErrDiscovery)
}

func TestRun_NonVerbose(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		Verbose:  false,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	out := stdout.String()

	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound, got %v", err)
	}
	if !strings.Contains(out, "calc.go:") || !strings.Contains(out, "not caught") {
		t.Errorf("default lint output should contain file:line:col findings, got: %s", out)
	}
	if strings.Contains(out, "PASS ") {
		t.Errorf("non-verbose lint output must not emit PASS lines, got: %s", out)
	}
	if !strings.Contains(stderr.String(), "checks (") {
		t.Errorf("stderr should contain summary line, got: %s", stderr.String())
	}
}

func TestRun_Verbose_ShowsTestOutput(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		Verbose:  true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	out := stdout.String()

	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound, got %v", err)
	}
	if !strings.Contains(out, "PASS ") && !strings.Contains(out, "FAIL ") {
		t.Error("verbose output should contain PASS or FAIL markers")
	}
	if !strings.Contains(out, "        ") {
		t.Error("verbose output should contain indented test output lines")
	}
}

func TestValidateConfig_InvalidWorkers(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  0,
		Timeout:  10 * time.Second,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	requireIs(t, err, ErrInvalidConfig)
	if !strings.Contains(err.Error(), "-workers must be > 0") {
		t.Errorf("expected workers validation error, got: %v", err)
	}
}

func TestValidateConfig_InvalidTimeout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  0,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	requireIs(t, err, ErrInvalidConfig)
	if !strings.Contains(err.Error(), "-timeout must be > 0") {
		t.Errorf("expected timeout validation error, got: %v", err)
	}
}

func TestRun_DryRun_Text(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
		DryRun:   true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	out := stdout.String()

	if err != nil {
		t.Errorf("expected nil error, got %v", err)
	}
	if !strings.Contains(stderr.String(), "dry run") {
		t.Errorf("stderr should mention dry run, got: %s", stderr.String())
	}
	if !strings.Contains(out, "calc.go:") {
		t.Errorf("dry-run stdout should list file:line:col checks, got: %s", out)
	}
}

func TestRun_DryRun_JSON(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
		DryRun:   true,
		JSON:     true,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}

	var points []report.JSONCheckPoint
	if err := json.Unmarshal(stdout.Bytes(), &points); err != nil {
		t.Fatalf("invalid JSON output: %v\nraw: %s", err, stdout.String())
	}

	if len(points) == 0 {
		t.Error("expected at least one mutation point")
	}
	for i, p := range points {
		if p.File == "" {
			t.Errorf("point[%d].file is empty", i)
		}
		if p.Original == "" || p.Replacement == "" {
			t.Errorf("point[%d] missing original/mutated operator", i)
		}
	}
}

func TestRun_DryRun_NoMutations(t *testing.T) {
	tmpDir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":        "module example.com/empty\n\ngo 1.21\n",
		"empty.go":      "package empty\n\nfunc Add(a, b int) int { return a + b }\n",
		"empty_test.go": "package empty\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1,2) != 3 { t.Fail() } }\n",
	} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
		DryRun:   true,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when no checks found, got: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "no checks found") {
		t.Errorf("expected 'no checks found' on stderr, got: %s", stderr.String())
	}
}

func TestRun_DryRun_JSON_NoMutations(t *testing.T) {
	tmpDir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":        "module example.com/empty\n\ngo 1.21\n",
		"empty.go":      "package empty\n\nfunc Add(a, b int) int { return a + b }\n",
		"empty_test.go": "package empty\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1,2) != 3 { t.Fail() } }\n",
	} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
		DryRun:   true,
		JSON:     true,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}

	var points []report.JSONCheckPoint
	if err := json.Unmarshal(stdout.Bytes(), &points); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, stdout.String())
	}
	if len(points) != 0 {
		t.Errorf("expected empty array, got %d points", len(points))
	}
}

func TestRun_JSON_Summary(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		JSON:     true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound, got %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	var summary report.JSONSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, stdout.String())
	}

	if summary.Total == 0 {
		t.Error("expected total > 0")
	}
	if summary.Passed == 0 {
		t.Error("expected at least one killed mutant")
	}
	if summary.Gaps == 0 {
		t.Error("expected at least one survived mutant")
	}
	if len(summary.Results) != summary.Total {
		t.Errorf("results length %d != total %d", len(summary.Results), summary.Total)
	}
	if summary.VerifiedRate <= 0 || summary.VerifiedRate >= 100 {
		t.Errorf("unexpected kill rate: %f", summary.VerifiedRate)
	}

	if strings.Contains(stdout.String(), "offby:") {
		t.Error("JSON stdout should not contain informational messages")
	}
}

func TestRun_JSON_Verbose_NDJSON(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		JSON:     true,
		Verbose:  true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound, got %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 NDJSON lines, got %d: %s", len(lines), stdout.String())
	}

	for i, line := range lines[:len(lines)-1] {
		var result report.JSONResult
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			t.Errorf("line %d: invalid JSON: %v\nraw: %s", i, err, line)
			continue
		}
		if result.Status == "" {
			t.Errorf("line %d: missing status", i)
		}
	}

	var summary report.JSONSummary
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &summary); err != nil {
		t.Fatalf("last line not a valid summary: %v\nraw: %s", err, lines[len(lines)-1])
	}
	if summary.Total == 0 {
		t.Error("summary total should be > 0")
	}
	if len(summary.Results) != 0 {
		t.Error("verbose JSON summary should not duplicate results")
	}
}

func TestRun_JSON_NoMutations(t *testing.T) {
	tmpDir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":        "module example.com/empty\n\ngo 1.21\n",
		"empty.go":      "package empty\n\nfunc Add(a, b int) int { return a + b }\n",
		"empty_test.go": "package empty\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1,2) != 3 { t.Fail() } }\n",
	} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  10 * time.Second,
		JSON:     true,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}

	var summary report.JSONSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, stdout.String())
	}
	if summary.Total != 0 {
		t.Errorf("expected total 0, got %d", summary.Total)
	}
}

func TestRun_Threshold_Met(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns:  []string{"./..."},
		Workers:   2,
		Timeout:   30 * time.Second,
		Threshold: 20.0,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error (threshold met), got %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
}

func TestRun_Threshold_NotMet(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns:  []string{"./..."},
		Workers:   2,
		Timeout:   30 * time.Second,
		Threshold: 90.0,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound (threshold not met), got %v", err)
	}
}

// TestRun_Threshold_ExactBoundary_Passes covers F11's comparison operator: a
// kill rate exactly equal to -threshold must PASS. -threshold is documented
// as a *minimum* acceptable rate ("exit 1 if below"), so equality must not
// fail. This also pins `<` against `<=`: with a mutated `<=`, a rate exactly
// at the threshold would wrongly fail.
func TestRun_Threshold_ExactBoundary_Passes(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod": "module example.com/boundary\n\ngo 1.21\n",
		"lib.go": "package boundary\n\nfunc Threshold(n int) bool { return n > 10 }\n",
		"lib_test.go": `package boundary

import "testing"

func TestThreshold(t *testing.T) {
	// Full boundary coverage: the single mutant is killed, so the kill rate
	// is exactly 100%.
	if !Threshold(11) || Threshold(10) {
		t.Fatal("wrong")
	}
}
`,
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns:  []string{"./..."},
		Workers:   1,
		Timeout:   30 * time.Second,
		Threshold: 100.0, // exactly matches the 100% kill rate produced above
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error when kill rate exactly equals threshold, got %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
}

func TestEvaluateSummaryUsesExactRate(t *testing.T) {
	s := &linter.Summary{Total: 2001, Passed: 2000, Gaps: 1}
	if !errors.Is(evaluateSummary(s, 100), ErrGapsFound) {
		t.Fatal("survivor passed threshold 100")
	}
	if evaluateSummary(s, 99.9) != nil {
		t.Fatal("valid threshold rejected")
	}
}

func TestRun_Threshold_Zero_DefaultBehavior(t *testing.T) {
	chdir(t, "../../testdata/project")

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns:  []string{"./..."},
		Workers:   2,
		Timeout:   30 * time.Second,
		Threshold: 0,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if !errors.Is(err, ErrGapsFound) {
		t.Errorf("expected ErrGapsFound (default: survived > 0), got %v", err)
	}
}

func TestValidateConfig_InvalidThreshold(t *testing.T) {
	tests := []struct {
		name      string
		threshold float64
	}{
		{"negative", -1},
		{"over 100", 101},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cfg := Config{
				Patterns:  []string{"./..."},
				Workers:   1,
				Timeout:   10 * time.Second,
				Threshold: tt.threshold,
			}
			err := run(context.Background(), cfg, &stdout, &stderr)
			requireIs(t, err, ErrInvalidConfig)
			if !strings.Contains(err.Error(), "-threshold") {
				t.Errorf("expected threshold validation error, got: %v", err)
			}
		})
	}
}

// TestRun_CwdRelativeToPackageDir covers F2: the test binary must run with the
// package source directory as its cwd, so testdata relative reads succeed. The
// boundary (10 vs 11) is intentionally untested, so the > -> >= mutant survives.
// Before the fix, the binary ran in the module root, the fixture read failed,
// and the mutant was a false KILLED.
func TestRun_CwdRelativeToPackageDir(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod":        "module example.com/cwdmod\n\ngo 1.21\n",
		"cwdpkg/lib.go": "package cwdpkg\n\nfunc Threshold(n int) bool { return n > 10 }\n",
		"cwdpkg/lib_test.go": `package cwdpkg

import (
	"os"
	"testing"
)

func TestThreshold(t *testing.T) {
	if _, err := os.ReadFile("testdata/fixture.txt"); err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// Boundary (10 vs 11) intentionally untested: > -> >= must SURVIVE.
	if !Threshold(20) || Threshold(0) {
		t.Fatal("wrong")
	}
}
`,
		"cwdpkg/testdata/fixture.txt": "fixture\n",
	})

	chdir(t, tmpDir) // module root, NOT the package dir

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./cwdpkg"},
		Workers:  1,
		Timeout:  30 * time.Second,
		JSON:     true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if !errors.Is(err, ErrGapsFound) {
		t.Fatalf("expected ErrGapsFound (survived mutant), got %v\nstderr: %s", err, stderr.String())
	}

	var summary report.JSONSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON: %v\nstdout: %s", err, stdout.String())
	}
	if summary.Gaps != 1 {
		t.Errorf("expected 1 survived mutant, got %d (killed=%d)", summary.Gaps, summary.Passed)
	}
	if summary.Passed != 0 {
		t.Errorf("expected 0 killed, got %d", summary.Passed)
	}
}

// TestRun_NoTestFiles covers F3: a package with no test files cannot have a
// perfect score. Its mutants must SURVIVE and the run must fail. Before the
// fix, the missing test binary made every mutant a false KILLED / Score 100%.
func TestRun_NoTestFiles(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod":        "module example.com/notestmod\n\ngo 1.21\n",
		"notest/lib.go": "package notest\n\nfunc IsPositive(n int) bool { return n > 0 }\n",
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./notest"},
		Workers:  1,
		Timeout:  30 * time.Second,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	out := stdout.String()

	requireIs(t, err, ErrGapsFound)
	if !strings.Contains(stderr.String(), "has no test files") {
		t.Errorf("expected 'has no test files' notice on stderr, got: %s", stderr.String())
	}
	if !strings.Contains(out, "[no-tests]") {
		t.Errorf("expected [no-tests] finding on stdout, got: %s", out)
	}
}

// TestRun_BaselineFailure covers F4: if tests fail without any mutation, the
// run must abort with ErrBaseline and never run mutants. Before the fix, the
// always-failing test made every mutant a false KILLED / Score 100% / exit 0.
func TestRun_BaselineFailure(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod":         "module example.com/failmod\n\ngo 1.21\n",
		"failing/lib.go": "package failing\n\nfunc Positive(n int) bool { return n > 0 }\n",
		"failing/lib_test.go": `package failing

import "testing"

func TestAlwaysFails(t *testing.T) {
	t.Fatal("this test is broken and fails regardless of mutations")
}
`,
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./failing"},
		Workers:  1,
		Timeout:  30 * time.Second,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	requireIs(t, err, ErrBaseline)

	out := stdout.String()
	if out != "" {
		t.Errorf("baseline failure must leave stdout empty, got: %s", out)
	}
}

// TestBaselineErr covers the classification of linter.VerifyBaseline failures: a
// genuine failure is ErrBaseline, but a failure observed after the run
// context was canceled (e.g. SIGINT during the baseline run) must be
// reported as ErrInterrupted — the user's tests are not actually broken.
func TestBaselineErr(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name    string
		ctx     context.Context
		err     error
		want    error
		notWant error
	}{
		{
			name:    "genuine failure is ErrBaseline",
			ctx:     context.Background(),
			err:     errors.New("package p: baseline tests failed"),
			want:    ErrBaseline,
			notWant: ErrInterrupted,
		},
		{
			name:    "canceled ctx is ErrInterrupted",
			ctx:     canceledCtx,
			err:     errors.New("signal: killed"),
			want:    ErrInterrupted,
			notWant: ErrBaseline,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := baselineErr(tt.ctx, tt.err)
			requireIs(t, got, tt.want)
			if errors.Is(got, tt.notWant) {
				t.Errorf("baselineErr() = %v, must not match %v", got, tt.notWant)
			}
		})
	}
}

// TestRun_AllKilled_ReturnsNil asserts the success path of the default mode:
// when every mutant is killed (Survived == 0 and Errors == 0), run() must
// return nil. This pins the exact `> 0` boundaries of the exit condition and
// that a package with tests is never misflagged as having none.
func TestRun_AllKilled_ReturnsNil(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod": "module example.com/allkilled\n\ngo 1.21\n",
		"lib.go": "package allkilled\n\nfunc Threshold(n int) bool { return n > 10 }\n",
		"lib_test.go": `package allkilled

import "testing"

func TestThreshold(t *testing.T) {
	// Full boundary coverage: 11 vs 10 kills the > to >= mutant.
	if !Threshold(11) || Threshold(10) {
		t.Fatal("wrong")
	}
}
`,
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  30 * time.Second,
		JSON:     true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if err != nil {
		t.Fatalf("expected nil error when all mutants are killed, got %v\nstderr: %s", err, stderr.String())
	}

	var summary report.JSONSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON: %v\nstdout: %s", err, stdout.String())
	}
	if summary.Total != 1 || summary.Passed != 1 {
		t.Errorf("expected total=1 killed=1, got total=%d killed=%d", summary.Total, summary.Passed)
	}
	if summary.Gaps != 0 || summary.Errors != 0 {
		t.Errorf("expected survived=0 errors=0, got survived=%d errors=%d", summary.Gaps, summary.Errors)
	}
}

// TestRun_GoVersionTooOld covers F9: a target module whose go directive is
// below 1.20 must fail fast with a clear diagnostic before instrumentation
// or build, instead of surfacing a confusing compiler error deep inside
// mutest's generated helpers.
func TestRun_GoVersionTooOld(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod": "module example.com/go119\n\ngo 1.19\n",
		"pkg/lib.go": `package pkg

import "io"

func IsEOF(err error) bool { return err == io.EOF }
`,
		"pkg/lib_test.go": `package pkg

import (
	"io"
	"testing"
)

func TestIsEOF(t *testing.T) {
	if !IsEOF(io.EOF) || IsEOF(nil) {
		t.Fatal("wrong")
	}
}
`,
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./pkg"},
		Workers:  1,
		Timeout:  30 * time.Second,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	requireIs(t, err, ErrDiscovery)
	if errors.Is(err, ErrBuild) {
		t.Fatalf("expected a preflight go-version error, not a build error: %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "go directive") {
		t.Errorf("expected error to mention 'go directive', got: %v", msg)
	}
	if !strings.Contains(msg, "1.20") {
		t.Errorf("expected error to mention the minimum version '1.20', got: %v", msg)
	}
}

// TestRun_GoVersionOK_Regression covers F9's regression requirement: modules
// at or above the 1.20 minimum must be completely unaffected by the new
// preflight check (no false rejections).
func TestRun_GoVersionOK_Regression(t *testing.T) {
	for _, goVersion := range []string{"1.20", "1.21", "1.24"} {
		t.Run("go "+goVersion, func(t *testing.T) {
			tmpDir := t.TempDir()
			writeFiles(t, tmpDir, map[string]string{
				"go.mod": "module example.com/vercheck\n\ngo " + goVersion + "\n",
				"lib.go": "package vercheck\n\nfunc Threshold(n int) bool { return n > 10 }\n",
				"lib_test.go": `package vercheck

import "testing"

func TestThreshold(t *testing.T) {
	if !Threshold(11) || Threshold(10) {
		t.Fatal("wrong")
	}
}
`,
			})

			chdir(t, tmpDir)

			var stdout, stderr bytes.Buffer
			cfg := Config{
				Patterns: []string{"./..."},
				Workers:  1,
				Timeout:  30 * time.Second,
				DryRun:   true,
			}

			if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
				t.Fatalf("expected nil error for go %s (>= 1.20 minimum), got %v\nstderr: %s", goVersion, err, stderr.String())
			}
			if !strings.Contains(stdout.String(), "lib.go:3:") {
				t.Errorf("expected dry-run output listing lib.go:3:, got: %s", stdout.String())
			}
		})
	}
}

func TestRun_EqualityRule_Discovered(t *testing.T) {
	tmpDir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":     "module example.com/eq\n\ngo 1.21\n",
		"eq.go":      "package eq\n\nfunc Equal(a, b int) bool { return a == b }\n",
		"eq_test.go": "package eq\n\nimport \"testing\"\n\nfunc TestEqual(t *testing.T) { if !Equal(3,3) { t.Fail() }; if Equal(3,4) { t.Fail() } }\n",
	} {
		if err := os.WriteFile(filepath.Join(tmpDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  1,
		Timeout:  30 * time.Second,
		DryRun:   true,
		JSON:     true,
	}

	if err := run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Errorf("expected nil error, got %v", err)
	}

	var points []report.JSONCheckPoint
	if err := json.Unmarshal(stdout.Bytes(), &points); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, stdout.String())
	}
	if len(points) != 1 {
		t.Fatalf("expected 1 equality mutation point, got %d", len(points))
	}
	if points[0].Original != "==" || points[0].Replacement != "!=" {
		t.Errorf("expected == to != mutation, got %s to %s", points[0].Original, points[0].Replacement)
	}
}

// TestRun_MixedTypeEquality covers issue #39 end to end: equality operands
// may legally have different static types (e.g. any == error), which the
// old generic equality helper could not infer, aborting the whole package
// at the build stage. The baseline is load-bearing: it fails unless
// instrumentation preserves the original comparison's semantics exactly —
// SamePtr catches any-conversion (equal named/unnamed pointers would
// compare unequal via dynamic types) and Catch catches moving the operands
// into a function literal (recover() inside a nested function no longer
// stops the panic).
func TestRun_MixedTypeEquality(t *testing.T) {
	tmpDir := t.TempDir()
	writeFiles(t, tmpDir, map[string]string{
		"go.mod": "module example.com/mixedeq\n\ngo 1.21\n",
		"lib.go": `package mixedeq

import (
	"errors"
	"io"
	"os"
)

var ErrAbort error = errors.New("abort")

func IsAbort(r any) bool { return r == ErrAbort }

func IsStderr(w io.Writer) bool { return w == os.Stderr }

type Animal interface{ Sound() string }

type Dog interface {
	Animal
	Bark() string
}

func SameAnimal(d Dog, a Animal) bool { return d == a }

type IntPtr *int

func SamePtr(p IntPtr, q *int) bool { return p == q }

func Catch(sentinel any, f func()) (caught bool) {
	defer func() {
		if recover() == sentinel {
			caught = true
		}
	}()
	f()
	return
}
`,
		"lib_test.go": `package mixedeq

import (
	"os"
	"testing"
)

type dog struct{}

func (dog) Sound() string { return "woof" }
func (dog) Bark() string  { return "WOOF" }

type cat struct{}

func (cat) Sound() string { return "meow" }

func TestIsAbort(t *testing.T) {
	if IsAbort(42) || !IsAbort(ErrAbort) {
		t.Fatal("wrong")
	}
}

func TestIsStderr(t *testing.T) {
	if !IsStderr(os.Stderr) || IsStderr(os.Stdout) {
		t.Fatal("wrong")
	}
}

func TestSameAnimal(t *testing.T) {
	if !SameAnimal(dog{}, dog{}) || SameAnimal(dog{}, cat{}) {
		t.Fatal("wrong")
	}
}

func TestSamePtr(t *testing.T) {
	n, m := 0, 0
	if !SamePtr(&n, &n) || SamePtr(&n, &m) {
		t.Fatal("wrong")
	}
}

func TestCatch(t *testing.T) {
	if !Catch("boom", func() { panic("boom") }) || Catch("boom", func() {}) {
		t.Fatal("wrong")
	}
}
`,
	})

	chdir(t, tmpDir)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Patterns: []string{"./..."},
		Workers:  2,
		Timeout:  30 * time.Second,
		JSON:     true,
	}

	err := run(context.Background(), cfg, &stdout, &stderr)
	if err != nil {
		t.Fatalf("expected nil error (all mixed-type mutants killed), got %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	var summary report.JSONSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON: %v\nstdout: %s", err, stdout.String())
	}
	if summary.Total != 5 || summary.Passed != 5 {
		t.Errorf("expected total=5 killed=5, got total=%d killed=%d", summary.Total, summary.Passed)
	}
	if summary.Gaps != 0 || summary.Errors != 0 {
		t.Errorf("expected survived=0 errors=0, got survived=%d errors=%d", summary.Gaps, summary.Errors)
	}
}
