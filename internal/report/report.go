// Package report formats offby diagnostics and summaries (lint, JSON, and GitHub Actions).
package report

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fchimpan/offby/internal/linter"
)

// Format controls how offby renders diagnostics and summaries.
type Format string

const (
	FormatLint   Format = "lint"
	FormatJSON   Format = "json"
	FormatGitHub Format = "github"
)

// Options configures Reporter behavior.
type Options struct {
	Format    Format
	JSON      bool // shorthand alias for Format == FormatJSON
	Verbose   bool
	Cover     bool
	Threshold float64
}

// EffectiveFormat resolves the active output format, treating an empty Format
// as FormatJSON when JSON is set and FormatLint otherwise.
func (o Options) EffectiveFormat() Format {
	if o.Format != "" {
		return o.Format
	}
	if o.JSON {
		return FormatJSON
	}
	return FormatLint
}

// RelPathCache caches relative path resolution from a fixed base directory.
type RelPathCache struct {
	base  string
	cache map[string]string
}

// NewRelPathCache returns a cache resolving paths relative to base.
func NewRelPathCache(base string) *RelPathCache {
	return &RelPathCache{base: base, cache: make(map[string]string)}
}

// Get returns path relative to base, falling back to path on error.
func (c *RelPathCache) Get(path string) string {
	if rel, ok := c.cache[path]; ok {
		return rel
	}
	rel, err := filepath.Rel(c.base, path)
	if err != nil {
		rel = path
	}
	c.cache[path] = rel
	return rel
}

// RuleID returns the canonical hyphenated linter rule ID for a gap reason.
func RuleID(reason linter.GapReason) string {
	switch reason {
	case linter.ReasonBoundaryMiss:
		return "boundary-miss"
	case linter.ReasonWeakAssertion:
		return "weak-assertion"
	case linter.ReasonUncovered:
		return "uncovered"
	case linter.ReasonNoTests:
		return "no-tests"
	default:
		return ""
	}
}

// CoverageRuleID maps a baseline boundary status key to its canonical hyphenated rule ID.
func CoverageRuleID(status string) string {
	switch status {
	case "boundary_miss":
		return "boundary-miss"
	case "uncovered":
		return "uncovered"
	case "no_tests":
		return "no-tests"
	default:
		return status
	}
}

// FormatFindingMessage formats the diagnostic message body (after `file:line:col: `)
// for a single test gap or infrastructure error.
func FormatFindingMessage(r linter.Result) string {
	if r.Err != nil {
		return fmt.Sprintf("[error] %s check failed: %v", r.Point.Desc, r.Err)
	}
	var b strings.Builder
	if rule := RuleID(r.Reason); rule != "" {
		b.WriteByte('[')
		b.WriteString(rule)
		b.WriteString("] ")
	}
	b.WriteString(r.Point.Desc)
	b.WriteString(" not caught")
	if r.Hint != "" {
		b.WriteString(": ")
		b.WriteString(r.Hint)
	}
	return b.String()
}

// WriteLintDiagnostics writes one `file:line:col: [rule] ...` line per gap or
// check error to w. Passed, timed-out (detected), and canceled checks emit nothing.
func WriteLintDiagnostics(w io.Writer, s *linter.Summary, rpc *RelPathCache) {
	for _, r := range s.Results {
		if r.Canceled || r.Passed || r.TimedOut {
			continue
		}
		fmt.Fprintf(w, "%s:%d:%d: %s\n",
			rpc.Get(r.Point.File), r.Point.Line, r.Point.Column, FormatFindingMessage(r))
	}
}

// WriteLintSummaryLine writes a concise 1-line completion summary to stderr.
func WriteLintSummaryLine(w io.Writer, s *linter.Summary) {
	passed := s.Passed + s.TimedOut
	dur := s.Duration.Round(time.Millisecond)
	if s.Gaps == 0 && s.Errors == 0 && s.Canceled == 0 {
		fmt.Fprintf(w, "offby: %d checks passed (0 gaps) in %s\n", s.Total, dur)
		return
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("%d passed", passed), fmt.Sprintf("%d gaps", s.Gaps))
	if s.Errors > 0 {
		parts = append(parts, fmt.Sprintf("%d errors", s.Errors))
	}
	if s.Canceled > 0 {
		parts = append(parts, fmt.Sprintf("%d canceled", s.Canceled))
	}
	parts = append(parts, fmt.Sprintf("%.1f%% verified", CalcVerifiedRate(s)))
	fmt.Fprintf(w, "offby: %d checks (%s) in %s\n", s.Total, strings.Join(parts, ", "), dur)
}

// WriteVerboseCheck writes a single per-check verbose entry (`offby -v`).
func WriteVerboseCheck(w io.Writer, res linter.Result, rpc *RelPathCache) {
	isGap := !res.Passed && !res.TimedOut && !res.Canceled && res.Err == nil
	rulePrefix := ""
	if isGap {
		if rule := RuleID(res.Reason); rule != "" {
			rulePrefix = "[" + rule + "] "
		}
	} else if res.Err != nil && !res.Canceled {
		rulePrefix = "[error] "
	}
	fmt.Fprintf(w, "%s %s:%d:%d: %s%s (%.2fs)\n",
		statusOf(res), rpc.Get(res.Point.File), res.Point.Line, res.Point.Column,
		rulePrefix, res.Point.Desc, res.Duration.Seconds())

	if isGap {
		code, caret := FormatSourceSnippet(res.Point.SourceLine, res.Point.Column, len(res.Point.Original.String()))
		if code != "" {
			fmt.Fprintf(w, "        %s\n", code)
			if caret != "" {
				fmt.Fprintf(w, "        %s\n", caret)
			}
		}
		if res.Hint != "" {
			fmt.Fprintf(w, "        Hint: %s\n", res.Hint)
		}
	} else if res.Err != nil && !res.Canceled {
		fmt.Fprintf(w, "        Error: %v\n", res.Err)
	}

	if res.Output != "" {
		for line := range strings.SplitSeq(strings.TrimRight(res.Output, "\n"), "\n") {
			fmt.Fprintf(w, "        %s\n", line)
		}
	}
}

// FormatSourceSnippet returns a leading-whitespace-trimmed code line (with
// internal tabs expanded to 4 spaces) and an aligned caret line pointing at
// 1-based byte column col.
func FormatSourceSnippet(rawLine string, col, opLen int) (string, string) {
	trimmed := strings.TrimLeft(rawLine, " \t")
	if trimmed == "" {
		return "", ""
	}
	leadBytes := len(rawLine) - len(trimmed)
	display := strings.ReplaceAll(trimmed, "\t", "    ")
	byteIdx := col - 1 - leadBytes
	if byteIdx < 0 || byteIdx >= len(trimmed) {
		return display, ""
	}
	padCols := 0
	for _, r := range trimmed[:byteIdx] {
		if r == '\t' {
			padCols += 4
		} else {
			padCols++
		}
	}
	caret := strings.Repeat(" ", padCols) + strings.Repeat("^", max(1, opLen))
	return display, caret
}

// DryRunText writes discovered checks in `file:line:col: desc` linter form.
func DryRunText(w io.Writer, points []linter.CheckPoint, rpc *RelPathCache) {
	for _, p := range points {
		fmt.Fprintf(w, "%s:%d:%d: %s\n", rpc.Get(p.File), p.Line, p.Column, p.Desc)
	}
}

// CalcVerifiedRate returns the percentage of testable checks that were verified.
func CalcVerifiedRate(s *linter.Summary) float64 {
	verified := s.Passed + s.TimedOut
	testable := s.Total - s.Errors - s.Canceled
	if testable > 0 {
		return float64(verified) / float64(testable) * 100
	}
	return 0
}

// RoundedVerifiedRate rounds CalcVerifiedRate to 1 decimal place for display.
func RoundedVerifiedRate(s *linter.Summary) float64 {
	return math.Round(CalcVerifiedRate(s)*10) / 10
}

// Reporter encapsulates mode-dependent output (lint, JSON, or GitHub Actions).
type Reporter struct {
	opts   Options
	stdout io.Writer
	stderr io.Writer
	rpc    *RelPathCache
	errors *writeErrors
}

// NewReporter builds a Reporter for opts resolving file paths relative to baseDir.
func NewReporter(opts Options, stdout, stderr io.Writer, baseDir string) *Reporter {
	errs := &writeErrors{}
	return &Reporter{
		opts:   opts,
		stdout: &checkedWriter{w: stdout, errors: errs},
		stderr: &checkedWriter{w: stderr, errors: errs},
		rpc:    NewRelPathCache(baseDir),
		errors: errs,
	}
}

// Info returns stderr, keeping stdout strictly reserved for findings/data.
func (r *Reporter) Info() io.Writer {
	return r.stderr
}

// DryRun emits discovered checks without running tests.
func (r *Reporter) DryRun(points []linter.CheckPoint) {
	if r.opts.EffectiveFormat() == FormatJSON {
		DryRunJSON(r.stdout, points, r.rpc)
		return
	}
	if len(points) == 0 {
		fmt.Fprintln(r.stderr, "offby: no checks found")
		return
	}
	fmt.Fprintf(r.stderr, "offby: discovered %d checks (dry run)\n", len(points))
	DryRunText(r.stdout, points, r.rpc)
}

// NoChecks emits the "0 checks found" output when there are no checks to verify.
func (r *Reporter) NoChecks() {
	switch r.opts.EffectiveFormat() {
	case FormatJSON:
		WriteJSONSummary(r.stdout, &linter.Summary{}, r.rpc, true)
	case FormatGitHub:
		fmt.Fprintln(r.stderr, "offby: no checks found")
		r.recordError(AppendGitHubStepSummary(os.Getenv("GITHUB_STEP_SUMMARY"), &linter.Summary{}, r.rpc))
	default:
		fmt.Fprintln(r.stderr, "offby: no checks found")
	}
}

// ProgressFunc returns a per-check streaming callback when -v is active.
func (r *Reporter) ProgressFunc() linter.ProgressFunc {
	if !r.opts.Verbose {
		return nil
	}
	switch r.opts.EffectiveFormat() {
	case FormatJSON:
		enc := NewJSONEncoder(r.stdout)
		return func(res linter.Result, done, total int) {
			enc.Encode(ToJSONResult(res, r.rpc))
		}
	case FormatGitHub:
		return nil
	default:
		return func(res linter.Result, done, total int) {
			WriteVerboseCheck(r.stdout, res, r.rpc)
		}
	}
}

// Summary emits post-run findings and summary output.
func (r *Reporter) Summary(s *linter.Summary) {
	switch r.opts.EffectiveFormat() {
	case FormatJSON:
		WriteJSONSummary(r.stdout, s, r.rpc, !r.opts.Verbose)
	case FormatGitHub:
		WriteGitHubAnnotations(r.stdout, s, r.rpc, r.opts.Threshold)
		WriteLintSummaryLine(r.stderr, s)
		r.recordError(AppendGitHubStepSummary(os.Getenv("GITHUB_STEP_SUMMARY"), s, r.rpc))
	default:
		if !r.opts.Verbose {
			WriteLintDiagnostics(r.stdout, s, r.rpc)
		}
		WriteLintSummaryLine(r.stderr, s)
	}
}

type coverageJSONResult struct {
	File     string           `json:"file"`
	Package  string           `json:"package"`
	Line     int              `json:"line"`
	Column   int              `json:"column"`
	Original string           `json:"original"`
	Source   string           `json:"source"`
	Boundary *linter.Boundary `json:"boundary"`
}

type coverageJSONReport struct {
	Total            int                  `json:"total"`
	Covered          int                  `json:"covered"`
	BoundaryCoverage *float64             `json:"boundary_coverage"`
	Results          []coverageJSONResult `json:"results"`
}

// Coverage reports baseline boundary coverage.
func (r *Reporter) Coverage(s *linter.CoverageSummary) {
	switch r.opts.EffectiveFormat() {
	case FormatJSON:
		report := coverageJSONReport{Total: s.Total, Covered: s.Covered, Results: make([]coverageJSONResult, 0, len(s.Results))}
		if s.Total > 0 {
			v := 100 * float64(s.Covered) / float64(s.Total)
			report.BoundaryCoverage = &v
		}
		for _, result := range s.Results {
			p := result.Point
			report.Results = append(report.Results, coverageJSONResult{
				File: r.rpc.Get(p.File), Package: p.Package, Line: p.Line, Column: p.Column,
				Original: p.Original.String(), Source: strings.TrimSpace(p.SourceLine), Boundary: result.Boundary,
			})
		}
		NewJSONEncoder(r.stdout).Encode(report)
		return

	case FormatGitHub:
		WriteGitHubCoverageAnnotations(r.stdout, s, r.rpc)
		if s.Total == 0 {
			fmt.Fprintln(r.stderr, "Boundary coverage: n/a (0/0)")
		} else {
			fmt.Fprintf(r.stderr, "Boundary coverage: %.1f%% (%d/%d)\n", 100*float64(s.Covered)/float64(s.Total), s.Covered, s.Total)
		}
		r.recordError(AppendGitHubCoverageStepSummary(os.Getenv("GITHUB_STEP_SUMMARY"), s, r.rpc))
		return
	}

	for _, result := range s.Results {
		if result.Boundary.Status == "covered" {
			continue
		}
		p := result.Point
		rule := CoverageRuleID(result.Boundary.Status)
		fmt.Fprintf(r.stdout, "%s:%d:%d: [%s]", r.rpc.Get(p.File), p.Line, p.Column, rule)
		if result.Boundary.Hint != "" {
			fmt.Fprintf(r.stdout, " %s", result.Boundary.Hint)
		}
		fmt.Fprintln(r.stdout)
	}
	if s.Total == 0 {
		fmt.Fprintln(r.stdout, "Boundary coverage: n/a (0/0)")
		return
	}
	fmt.Fprintf(r.stdout, "Boundary coverage: %.1f%% (%d/%d)\n", 100*float64(s.Covered)/float64(s.Total), s.Covered, s.Total)
}

func statusOf(r linter.Result) string {
	switch {
	case r.Canceled:
		return "CANCELED"
	case r.Err != nil:
		return "ERROR"
	case r.TimedOut:
		return "TIMEOUT"
	case !r.Passed:
		return "FAIL"
	default:
		return "PASS"
	}
}

func (r *Reporter) recordError(err error) {
	if err == nil {
		return
	}
	r.errors.mu.Lock()
	defer r.errors.mu.Unlock()
	if r.errors.err == nil {
		r.errors.err = err
	}
}

// Err returns the first output write failure.
func (r *Reporter) Err() error {
	r.errors.mu.Lock()
	defer r.errors.mu.Unlock()
	return r.errors.err
}

type writeErrors struct {
	mu  sync.Mutex
	err error
}

type checkedWriter struct {
	w      io.Writer
	errors *writeErrors
}

func (w *checkedWriter) Write(p []byte) (int, error) {
	w.errors.mu.Lock()
	defer w.errors.mu.Unlock()
	if w.errors.err != nil {
		return 0, w.errors.err
	}
	n, err := w.w.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.errors.err = err
	}
	return n, err
}
