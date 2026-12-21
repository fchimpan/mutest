package report

import (
	"bytes"
	"github.com/fchimpan/offby/internal/linter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReporter_GitHubFormat_AnnotationsAndStepSummary(t *testing.T) {
	summaryFile := filepath.Join(t.TempDir(), "step_summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summaryFile)

	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{Format: FormatGitHub}, &stdout, &stderr, "/repo")

	s := &linter.Summary{
		Total:    3,
		Passed:   1,
		Gaps:     2,
		Duration: 250 * time.Millisecond,
		Results: []linter.Result{
			{
				Point:  linter.CheckPoint{File: "/repo/pkg/calc.go", Line: 5, Column: 12, Desc: ">= to >"},
				Passed: true,
			},
			{
				Point:  linter.CheckPoint{File: "/repo/pkg/calc.go", Line: 14, Column: 9, Desc: "< to <="},
				Reason: linter.ReasonBoundaryMiss,
				Hint:   "boundary retries == 3 was never tested (saw 0, 2)",
			},
			{
				Point:  linter.CheckPoint{File: "/repo/pkg/a,b:c%1.go", Line: 20, Column: 4, Desc: "== to !="},
				Reason: linter.ReasonWeakAssertion,
				Hint:   "line1\n100% | pipe",
			},
		},
	}

	rep.Summary(s)
	if err := rep.Err(); err != nil {
		t.Fatalf("unexpected reporter error: %v", err)
	}

	wantOut := "" +
		"::error file=pkg/calc.go,line=14,col=9,title=offby [boundary-miss]::< to <= not caught: boundary retries == 3 was never tested (saw 0, 2)\n" +
		"::error file=pkg/a%2Cb%3Ac%251.go,line=20,col=4,title=offby [weak-assertion]::== to != not caught: line1%0A100%25 | pipe\n"
	if stdout.String() != wantOut {
		t.Errorf("github annotations:\ngot:\n%s\nwant:\n%s", stdout.String(), wantOut)
	}
	if !strings.Contains(stderr.String(), "offby: 3 checks (1 passed, 2 gaps, 33.3% verified) in 250ms") {
		t.Errorf("unexpected stderr summary: %q", stderr.String())
	}

	mdBytes, err := os.ReadFile(summaryFile)
	if err != nil {
		t.Fatalf("read step summary: %v", err)
	}
	md := string(mdBytes)
	if strings.Contains(md, "**Errors:**") {
		t.Errorf("must omit Errors counter when Errors == 0:\n%s", md)
	}
	for _, wantSub := range []string{
		"### offby — Test Linter & Boundary Report",
		"**Verified:** 1/3 (33.3%) · **Gaps:** 2",
		"| `pkg/calc.go:14:9` | `boundary-miss` | `< to <=` | boundary retries == 3 was never tested (saw 0, 2) |",
		`100% \| pipe`,
	} {
		if !strings.Contains(md, wantSub) {
			t.Errorf("step summary missing %q:\n%s", wantSub, md)
		}
	}
}

func TestReporter_GitHubFormat_ThresholdMetUsesWarning(t *testing.T) {
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{Format: FormatGitHub, Threshold: 50}, &stdout, &stderr, "/repo")
	rep.Summary(&linter.Summary{
		Total:  2,
		Passed: 1,
		Gaps:   1,
		Results: []linter.Result{
			{Point: linter.CheckPoint{File: "/repo/a.go", Line: 1, Column: 1, Desc: "> to >="}, Passed: true},
			{Point: linter.CheckPoint{File: "/repo/a.go", Line: 2, Column: 1, Desc: "< to <="}, Reason: linter.ReasonUncovered},
		},
	})
	if !strings.HasPrefix(stdout.String(), "::warning ") {
		t.Errorf("expected ::warning when threshold is met, got: %q", stdout.String())
	}
}

func TestReporter_GitHubFormat_Coverage(t *testing.T) {
	summaryFile := filepath.Join(t.TempDir(), "cov_summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summaryFile)

	var stdout, stderr bytes.Buffer
	rep := NewReporter(Options{Format: FormatGitHub, Cover: true}, &stdout, &stderr, "/repo")
	rep.Coverage(&linter.CoverageSummary{
		Total:   2,
		Covered: 1,
		Results: []linter.CoverageResult{
			{Point: linter.CheckPoint{File: "/repo/a.go", Line: 3, Column: 9}, Boundary: &linter.Boundary{Status: "covered"}},
			{Point: linter.CheckPoint{File: "/repo/a.go", Line: 8, Column: 11}, Boundary: &linter.Boundary{Status: "boundary_miss", Hint: "boundary x == 0 was never tested"}},
		},
	})
	if got := stdout.String(); got != "::warning file=a.go,line=8,col=11,title=offby [boundary-miss]::boundary x == 0 was never tested\n" {
		t.Errorf("unexpected coverage github stdout: %q", got)
	}
	mdBytes, err := os.ReadFile(summaryFile)
	if err != nil {
		t.Fatal(err)
	}
	covMD := string(mdBytes)
	if !strings.Contains(covMD, "**Boundary coverage:** 50.0% (1/2)") || !strings.Contains(covMD, "| `a.go:8:11` | `boundary-miss` | boundary x == 0 was never tested |") {
		t.Errorf("unexpected coverage step summary:\n%s", covMD)
	}
	if strings.Contains(covMD, "a.go:3:9") {
		t.Errorf("covered point must not appear in misses table:\n%s", covMD)
	}

	// 100% covered summary omits misses table completely.
	fullCovFile := filepath.Join(t.TempDir(), "full_cov.md")
	t.Setenv("GITHUB_STEP_SUMMARY", fullCovFile)
	rep.Coverage(&linter.CoverageSummary{
		Total:   1,
		Covered: 1,
		Results: []linter.CoverageResult{
			{Point: linter.CheckPoint{File: "/repo/a.go", Line: 3, Column: 9}, Boundary: &linter.Boundary{Status: "covered"}},
		},
	})
	fullBytes, err := os.ReadFile(fullCovFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fullBytes), "| Location |") {
		t.Errorf("100%% covered summary must omit table:\n%s", string(fullBytes))
	}

	// Empty coverage summary writes n/a to stderr and step summary.
	emptyCovFile := filepath.Join(t.TempDir(), "empty_cov.md")
	t.Setenv("GITHUB_STEP_SUMMARY", emptyCovFile)
	stderr.Reset()
	rep.Coverage(&linter.CoverageSummary{})
	if stderr.String() != "Boundary coverage: n/a (0/0)\n" {
		t.Errorf("unexpected empty coverage stderr: %q", stderr.String())
	}

	// Unwritable GITHUB_STEP_SUMMARY records first error without overwriting it.
	badDirPath := t.TempDir() // directory, so OpenFile(..., O_WRONLY) fails
	t.Setenv("GITHUB_STEP_SUMMARY", badDirPath)
	errRep := NewReporter(Options{Format: FormatGitHub}, &stdout, &stderr, "/repo")
	errRep.NoChecks()
	firstErr := errRep.Err()
	if firstErr == nil {
		t.Fatal("expected error when GITHUB_STEP_SUMMARY points to a directory")
	}
	t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(t.TempDir(), "nonexistent_parent", "summary.md"))
	errRep.Summary(&linter.Summary{Total: 1, Passed: 1})
	if errRep.Err() != firstErr {
		t.Fatalf("expected first error %v to be retained, got %v", firstErr, errRep.Err())
	}
}
