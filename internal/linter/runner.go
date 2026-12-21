package linter

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fchimpan/offby/internal/process"
)

// Result captures the outcome of verifying one check point.
type Result struct {
	Point    CheckPoint
	Passed   bool
	Duration time.Duration
	Output   string
	TimedOut bool
	Canceled bool
	Err      error
	Reason   GapReason // why the check failed (empty when passed, timed out, canceled, or errored)
	Hint     string    // actionable diagnostic explaining how to close the gap
	Boundary *Boundary // baseline coverage of the equality boundary, when available
	Flips    []Flip    // runtime flip sites captured when a weak-assertion gap occurred
}

// Summary aggregates all check verification results.
type Summary struct {
	Total    int
	Passed   int
	TimedOut int
	Gaps     int
	Errors   int
	Canceled int
	Duration time.Duration
	Results  []Result
}

// RunnerConfig controls test binary execution behavior.
type RunnerConfig struct {
	Workers     int
	Timeout     time.Duration
	AutoTimeout bool   // scale per-package timeout from VerifyBaseline duration, capped by Timeout
	Run         string // -run regex passed to go test
	Short       bool   // pass -test.short to test binaries
}

// ProgressFunc is called after each check completes. It may be nil.
type ProgressFunc func(result Result, done, total int)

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
func BoundaryFor(pkg *InstrumentedPackage, pt CheckPoint) *Boundary {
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
	if !pkg.Reached[pt.CheckID] {
		b.Status = "uncovered"
		return b
	}
	hit, ok := pkg.Baseline[pt.CheckID]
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

// CoverageResult holds baseline boundary coverage for one ordered comparison.
type CoverageResult struct {
	Point    CheckPoint
	Boundary *Boundary
}

// CoverageSummary aggregates boundary coverage across selected packages.
type CoverageSummary struct {
	Total   int
	Covered int
	Results []CoverageResult
}

// CollectCoverage derives boundary coverage from the baseline without running checks.
func CollectCoverage(pkgs map[string]*InstrumentedPackage) (*CoverageSummary, error) {
	s := &CoverageSummary{Results: []CoverageResult{}}
	for _, pkg := range pkgs {
		for _, pt := range pkg.Checks {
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

// RunInstrumented verifies all checks using pre-built test binaries.
func RunInstrumented(ctx context.Context, pkgs map[string]*InstrumentedPackage, cfg RunnerConfig, progress ProgressFunc) *Summary {
	type job struct {
		pkg    *InstrumentedPackage
		offset int
	}
	var keys []string
	for key := range pkgs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var jobs []job
	total := 0
	for _, key := range keys {
		p := pkgs[key]
		jobs = append(jobs, job{p, total})
		total += len(p.Checks)
	}
	start := time.Now()
	results := make([]Result, total)
	reported := make([]bool, total)
	for _, j := range jobs {
		for i, pt := range j.pkg.Checks {
			results[j.offset+i] = Result{Point: pt, Canceled: true, Boundary: BoundaryFor(j.pkg, pt)}
		}
	}
	sem := make(chan struct{}, max(1, cfg.Workers))
	var mu sync.Mutex
	done := 0
	report := func(idx int, r Result) {
		mu.Lock()
		defer mu.Unlock()
		reported[idx] = true
		done++
		if progress != nil {
			progress(r, done, total)
		}
	}
	var wg sync.WaitGroup
launch:
	for _, j := range jobs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break launch
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			for i := range j.pkg.Checks {
				if ctx.Err() != nil {
					return
				}
				idx := j.offset + i
				r := runSingleCheck(ctx, j.pkg, results[idx], cfg)
				results[idx] = r
				report(idx, r)
			}
		}()
	}
	wg.Wait()
	for i, r := range results {
		if !reported[i] {
			report(i, r)
		}
	}

	summary := &Summary{
		Total:    total,
		Duration: time.Since(start),
		Results:  results,
	}
	for _, r := range results {
		switch {
		case r.Canceled:
			summary.Canceled++
		case r.Err != nil:
			summary.Errors++
		case r.TimedOut:
			summary.TimedOut++
		case r.Passed:
			summary.Passed++
		default:
			summary.Gaps++
		}
	}
	return summary
}

const (
	testTimeoutBackstop   = 5 * time.Second
	minAutoTimeout        = 2 * time.Second
	autoTimeoutMultiplier = 5
	autoTimeoutPadding    = time.Second
)

func effectiveTimeout(pkg *InstrumentedPackage, cfg RunnerConfig) time.Duration {
	if !cfg.AutoTimeout || pkg.BaselineDuration <= 0 {
		return cfg.Timeout
	}
	scaled := max(minAutoTimeout, time.Duration(autoTimeoutMultiplier)*pkg.BaselineDuration+autoTimeoutPadding)
	return min(scaled, cfg.Timeout)
}

func testArgs(cfg RunnerConfig) []string {
	return testArgsWithTimeout(cfg.Timeout, cfg.Run, cfg.Short)
}

func testArgsWithTimeout(timeout time.Duration, run string, short bool) []string {
	args := []string{"-test.failfast", "-test.count=1", fmt.Sprintf("-test.timeout=%s", timeout+testTimeoutBackstop)}
	if short {
		args = append(args, "-test.short")
	}
	if run != "" {
		args = append(args, "-test.run", run)
	}
	return args
}

func parseHitBitmap(data []byte) map[int]bool {
	reached, _ := ParseBaselineHits(data)
	return reached
}

// VerifyBaseline runs each package's test binary once unmodified and returns an
// error if any package's tests fail.
func VerifyBaseline(ctx context.Context, pkgs map[string]*InstrumentedPackage, cfg RunnerConfig) error {
	sem := make(chan struct{}, max(1, cfg.Workers))
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup

launch:
	for _, pkg := range pkgs {
		if pkg.NoTests {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break launch
		}
		wg.Add(1)
		go func(p *InstrumentedPackage) {
			defer wg.Done()
			defer func() { <-sem }()

			var hitPath string
			if p.TempDir != "" {
				hitPath = filepath.Join(p.TempDir, "baseline.hits")
			}

			baseStart := time.Now()
			testCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
			defer cancel()

			cmd := process.Command(testCtx, p.BinaryPath, testArgs(cfg)...)
			cmd.Dir = p.Dir
			cmd.Env = append(os.Environ(),
				"OFFBY_ID=0",
				"OFFBY_PKG="+p.ImportPath,
				"OFFBY_HIT_FILE="+hitPath,
				"OFFBY_HIT_PKG="+p.ImportPath,
				"OFFBY_LOOP_BOUND=0",
				"OFFBY_PKG_LOOP_BOUND=0",
				"OFFBY_LOOP_FILE=",
				"OFFBY_FLIP_FILE=",
			)
			output, err := process.CombinedOutput(cmd, 64<<10)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("package %s: baseline tests failed: %w\n%s", p.ImportPath, err, trimBaselineOutput(output))
				}
				mu.Unlock()
				return
			}
			p.BaselineDuration = time.Since(baseStart)
			if hitPath != "" {
				if hitData, rerr := os.ReadFile(hitPath); rerr == nil {
					p.Reached, p.Baseline = ParseBaselineHits(hitData)
				}
				_ = os.Remove(hitPath)
			}
		}(pkg)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func trimBaselineOutput(out []byte) string {
	const maxLen = 2000
	s := strings.TrimRight(string(out), "\n")
	if len(s) > maxLen {
		s = "...(truncated)...\n" + s[len(s)-maxLen:]
	}
	return s
}

func runSingleCheck(ctx context.Context, pkg *InstrumentedPackage, r Result, cfg RunnerConfig) Result {
	pt := r.Point
	if ctx.Err() != nil {
		r.Canceled = true
		return r
	}
	r.Canceled = false
	if pkg.NoTests {
		r.Output = "package has no test files"
		r.Reason = ReasonNoTests
		r.Hint = r.Output
		return r
	}
	if pkg.Reached != nil && !pkg.Reached[pt.CheckID] {
		r.Output = "comparison not reached during baseline"
		r.Reason = ReasonUncovered
		r.Hint = "no test executed this comparison"
		return r
	}
	if b := r.Boundary; b != nil && b.Status == string(ReasonBoundaryMiss) {
		r.Output = "boundary a == b not reached during baseline"
		r.Reason = ReasonBoundaryMiss
		r.Hint = b.Hint
		return r
	}

	start := time.Now()

	timeout := effectiveTimeout(pkg, cfg)
	testCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := process.Command(testCtx, pkg.BinaryPath, testArgsWithTimeout(timeout, cfg.Run, cfg.Short)...)
	cmd.Dir = pkg.Dir
	var loopPath, flipPath string
	var loopBound, pkgLoopBound uint64
	if pkg.TempDir != "" {
		flipPath = filepath.Join(pkg.TempDir, fmt.Sprintf("flip.%d", pt.CheckID))
		_ = os.Remove(flipPath)
	}
	if pkg.Baseline != nil && pkg.TempDir != "" {
		if hit, ok := pkg.Baseline[pt.CheckID]; ok && hit.CallBound > 0 {
			loopBound = hit.CallBound
			pkgLoopBound = packageCallBound(pkg.Baseline)
			loopPath = filepath.Join(pkg.TempDir, fmt.Sprintf("loop.%d", pt.CheckID))
			_ = os.Remove(loopPath)
		}
	}
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("OFFBY_ID=%d", pt.CheckID),
		"OFFBY_PKG="+pkg.ImportPath,
		"OFFBY_HIT_FILE=",
		"OFFBY_HIT_PKG=",
		fmt.Sprintf("OFFBY_LOOP_BOUND=%d", loopBound),
		fmt.Sprintf("OFFBY_PKG_LOOP_BOUND=%d", pkgLoopBound),
		"OFFBY_LOOP_FILE="+loopPath,
		"OFFBY_FLIP_FILE="+flipPath,
	)
	output, err := process.CombinedOutput(cmd, 64<<10)

	loopDetected := false
	if loopPath != "" {
		if _, serr := os.Stat(loopPath); serr == nil {
			loopDetected = true
		}
		_ = os.Remove(loopPath)
	}
	var flips []Flip
	if flipPath != "" {
		if err == nil && ctx.Err() == nil && !loopDetected {
			if flipData, ferr := os.ReadFile(flipPath); ferr == nil {
				flips = ParseFlipRecords(flipData)
			}
		}
		_ = os.Remove(flipPath)
	}

	canceled := ctx.Err() != nil
	timedOut := !canceled && (loopDetected || errors.Is(testCtx.Err(), context.DeadlineExceeded))

	r.Duration = time.Since(start)
	r.Output = string(output)
	r.TimedOut = timedOut
	r.Canceled = canceled
	if loopDetected && !canceled {
		if r.Output == "" {
			r.Output = "offby: infinite loop detected"
		} else {
			r.Output += "\noffby: infinite loop detected"
		}
	}
	var exitErr *exec.ExitError
	switch {
	case canceled:
	case timedOut:
	case err == nil:
		r.Flips = flips
		if pkg.Baseline != nil {
			r.Reason = ReasonWeakAssertion
			r.Hint = formatWeakAssertionHint(pt, flips)
		}
	case errors.As(err, &exitErr):
		if !exitErr.ProcessState.Exited() {
			r.Err = err
		} else {
			r.Passed = true
		}
	default:
		r.Err = err
	}
	return r
}

const maxPackageCallBound uint64 = 1 << 50

func packageCallBound(baseline map[int]BaselineHit) uint64 {
	var total uint64
	for _, h := range baseline {
		if h.CallBound >= maxPackageCallBound || total >= maxPackageCallBound-h.CallBound { //offby:skip
			return maxPackageCallBound
		}
		total += h.CallBound
	}
	return total
}
