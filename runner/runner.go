package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/internal/process"
	"github.com/fchimpan/mutest/mutator"
)

// Result captures the outcome of testing one mutant.
type Result struct {
	Point    mutator.MutationPoint
	Killed   bool
	Duration time.Duration
	Output   string
	TimedOut bool
	Canceled bool
	Err      error
	Reason   SurvivorReason // why the mutant survived (empty when killed, timed out, canceled, or errored)
	Hint     string         // actionable hint explaining how to kill a surviving mutant
	Boundary *Boundary      // baseline coverage of the equality boundary, when available
	Flips    []Flip         // runtime flip sites captured when a weak_assertion mutant survived
}

// Summary aggregates all results.
type Summary struct {
	Total    int
	Killed   int
	TimedOut int
	Survived int
	Errors   int
	Canceled int
	Duration time.Duration
	Results  []Result
}

// Config controls runner behavior.
type Config struct {
	Workers     int
	Timeout     time.Duration
	AutoTimeout bool   // scale per-package timeout from VerifyBaseline duration, capped by Timeout
	Run         string // -run regex passed to go test
	Short       bool   // pass -test.short to test binaries
}

// ProgressFunc is called after each mutant is tested. It may be nil.
type ProgressFunc func(result Result, done, total int)

// RunInstrumented tests all mutants using pre-built test binaries.
// Each mutation is activated via MUTEST_ID env var, avoiding per-mutation compilation.
func RunInstrumented(ctx context.Context, pkgs map[string]*engine.InstrumentedPackage, cfg Config, progress ProgressFunc) *Summary {
	// Tests within a package share their working directory and fixtures.
	// Run that package serially; parallelize only independent packages.
	type job struct {
		pkg    *engine.InstrumentedPackage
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
		total += len(p.Mutations)
	}
	start := time.Now()
	results := make([]Result, total)
	reported := make([]bool, total)
	for _, j := range jobs {
		for i, pt := range j.pkg.Mutations {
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
			for i := range j.pkg.Mutations {
				if ctx.Err() != nil {
					return
				}
				idx := j.offset + i
				r := testMutantRuntime(ctx, j.pkg, results[idx], cfg)
				results[idx] = r
				report(idx, r)
			}
		}()
	}
	wg.Wait()
	// NDJSON consumers also need the identities of mutants never launched.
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
		case r.Killed:
			summary.Killed++
		default:
			summary.Survived++
		}
	}
	return summary
}

// testTimeoutBackstop is added to cfg.Timeout to derive the in-binary
// `-test.timeout`. The context passed to exec.CommandContext (bounded by the
// unpadded cfg.Timeout) is the primary timeout mechanism; the binary-internal
// timeout is only a backstop against a runner-level failure to cancel it. The
// two must never share the same value: if the in-binary timeout fired first,
// it would panic the test binary — an *exec.ExitError indistinguishable from
// a genuine test failure — and the runner's classifier (F1) would misreport
// a TimedOut mutant as KILLED. Padding by a fixed margin makes the context
// deadline always win, so classification is deterministic.
const (
	testTimeoutBackstop   = 5 * time.Second
	minAutoTimeout        = 2 * time.Second
	autoTimeoutMultiplier = 5
	autoTimeoutPadding    = time.Second
)

// effectiveTimeout returns the per-mutant timeout for pkg. When AutoTimeout is
// enabled and VerifyBaseline recorded a positive BaselineDuration, it scales
// the timeout to max(2s, 5*BaselineDuration + 1s), capped by cfg.Timeout.
func effectiveTimeout(pkg *engine.InstrumentedPackage, cfg Config) time.Duration {
	if !cfg.AutoTimeout || pkg.BaselineDuration <= 0 {
		return cfg.Timeout
	}
	scaled := max(minAutoTimeout, time.Duration(autoTimeoutMultiplier)*pkg.BaselineDuration+autoTimeoutPadding)
	return min(scaled, cfg.Timeout)
}

// testArgs returns the go test flags shared by baseline and fixed-timeout runs.
func testArgs(cfg Config) []string {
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

// parseHitBitmap decodes reachability from a baseline hit file (v1 or v2).
// Returns nil when no valid sentinel header is present (e.g. non-instrumented stub binaries).
func parseHitBitmap(data []byte) map[int]bool {
	reached, _ := engine.ParseBaselineHits(data)
	return reached
}

// VerifyBaseline runs each package's test binary once WITHOUT any mutation
// activated and returns an error if any package's tests fail. This guards
// against the "all mutants killed because the tests were already broken"
// false 100% score. Packages without test files (NoTests) are skipped.
// Parallelism is bounded by cfg.Workers.
func VerifyBaseline(ctx context.Context, pkgs map[string]*engine.InstrumentedPackage, cfg Config) error {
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
		go func(p *engine.InstrumentedPackage) {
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
			// Neutralize any MUTEST_ID inherited from the caller's environment:
			// ID 0 activates no mutation (helper IDs are 1-based), and os/exec
			// keeps the last duplicate key, so this append always wins.
			cmd.Env = append(os.Environ(),
				"MUTEST_ID=0",
				"MUTEST_PKG="+p.ImportPath,
				"MUTEST_HIT_FILE="+hitPath,
				"MUTEST_HIT_PKG="+p.ImportPath,
				"MUTEST_LOOP_BOUND=0",
				"MUTEST_PKG_LOOP_BOUND=0",
				"MUTEST_LOOP_FILE=",
				"MUTEST_FLIP_FILE=",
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
					p.Reached, p.Baseline = engine.ParseBaselineHits(hitData)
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

// trimBaselineOutput trims a test binary's combined output to a readable tail
// so a huge failing log does not swamp the error message.
func trimBaselineOutput(out []byte) string {
	const max = 2000
	s := strings.TrimRight(string(out), "\n")
	if len(s) > max {
		s = "...(truncated)...\n" + s[len(s)-max:]
	}
	return s
}

func testMutantRuntime(ctx context.Context, pkg *engine.InstrumentedPackage, r Result, cfg Config) Result {
	pt := r.Point
	// A package with no test files has no binary to run; its mutants survive
	// (no tests is the largest possible test gap).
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
	if pkg.Reached != nil && !pkg.Reached[pt.MutestID] {
		r.Output = "mutant not reached during baseline"
		r.Reason = ReasonUncovered
		r.Hint = "no test executed this comparison"
		return r
	}
	// Mathematical shortcut for ordered comparisons (`>` <-> `>=`, `<` <-> `<=`):
	// across every Go ordered type (including IEEE-754 NaN and ±0.0), original and
	// mutated expressions differ ONLY when `a == b`. If baseline never exercised
	// `a == b`, the mutant is guaranteed to evaluate identically on every call and
	// survive without spawning a test process.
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
		flipPath = filepath.Join(pkg.TempDir, fmt.Sprintf("flip.%d", pt.MutestID))
		_ = os.Remove(flipPath)
	}
	if pkg.Baseline != nil && pkg.TempDir != "" {
		if hit, ok := pkg.Baseline[pt.MutestID]; ok && hit.CallBound > 0 {
			loopBound = hit.CallBound
			pkgLoopBound = packageCallBound(pkg.Baseline)
			loopPath = filepath.Join(pkg.TempDir, fmt.Sprintf("loop.%d", pt.MutestID))
			_ = os.Remove(loopPath)
		}
	}
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("MUTEST_ID=%d", pt.MutestID),
		"MUTEST_PKG="+pkg.ImportPath,
		"MUTEST_HIT_FILE=",
		"MUTEST_HIT_PKG=",
		fmt.Sprintf("MUTEST_LOOP_BOUND=%d", loopBound),
		fmt.Sprintf("MUTEST_PKG_LOOP_BOUND=%d", pkgLoopBound),
		"MUTEST_LOOP_FILE="+loopPath,
		"MUTEST_FLIP_FILE="+flipPath,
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
				recs := engine.ParseFlipRecords(flipData)
				if len(recs) > 0 {
					flips = make([]Flip, len(recs))
					for i, rec := range recs {
						flips[i] = Flip{
							Test:     rec.Test,
							File:     rec.File,
							Line:     rec.Line,
							Original: rec.Original,
							Mutated:  rec.Mutated,
							Value:    rec.Value,
						}
					}
				}
			}
		}
		_ = os.Remove(flipPath)
	}

	// Order matters: a canceled run and a timed-out run both kill the process
	// (yielding an *exec.ExitError), so they must be classified before the
	// ExitError case, otherwise they would be misreported as KILLED.
	canceled := ctx.Err() != nil // parent (e.g. SIGINT) cancellation, not the per-mutant timeout
	timedOut := !canceled && (loopDetected || errors.Is(testCtx.Err(), context.DeadlineExceeded))

	r.Duration = time.Since(start)
	r.Output = string(output)
	r.TimedOut = timedOut
	r.Canceled = canceled
	if loopDetected && !canceled {
		if r.Output == "" {
			r.Output = "mutest: infinite loop detected"
		} else {
			r.Output += "\nmutest: infinite loop detected"
		}
	}
	var exitErr *exec.ExitError
	switch {
	case canceled:
		// Canceled: not a real result; leave Killed=false.
	case timedOut:
		// Timed out: counted as detected upstream, but not KILLED here.
	case err == nil:
		// Tests passed with the mutation active: mutant survived.
		r.Flips = flips
		if pkg.Baseline != nil {
			r.Reason = ReasonWeakAssertion
			r.Hint = formatWeakAssertionHint(pt, flips)
		}
	case errors.As(err, &exitErr):
		if !exitErr.ProcessState.Exited() {
			r.Err = err
		} else {
			r.Killed = true
		} // External signals are not assertions.
	default:
		r.Err = err // fork failure, missing binary, etc.: ERROR, not KILLED
	}
	return r
}

const maxPackageCallBound uint64 = 1 << 50

// packageCallBound returns the saturated sum of baseline call bounds across all
// mutation sites in a package.
func packageCallBound(baseline map[int]engine.BaselineHit) uint64 {
	var total uint64
	for _, h := range baseline {
		// Equivalent saturation clamp at maxPackageCallBound (both > and >= yield maxPackageCallBound).
		if h.CallBound >= maxPackageCallBound || total >= maxPackageCallBound-h.CallBound { //mutest:skip
			return maxPackageCallBound
		}
		total += h.CallBound
	}
	return total
}
