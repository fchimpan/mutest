// Package mutest implements the mutest CLI entry point.
package mutest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/fchimpan/mutest/config"
	"github.com/fchimpan/mutest/diff"
	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
	"github.com/fchimpan/mutest/output"
	"github.com/fchimpan/mutest/runner"
)

var (
	ErrTestsFailed     = errors.New("mutation tests failed")
	ErrInvalidConfig   = errors.New("invalid config")
	ErrDiscovery       = errors.New("error discovering mutations")
	ErrDiff            = errors.New("diff parse error")
	ErrInstrumentation = errors.New("instrumentation error")
	ErrBuild           = errors.New("build error")
	ErrBaseline        = errors.New("baseline test run failed (tests fail without mutations)")
	ErrInterrupted     = errors.New("interrupted")
)

// Set via ldflags at build time; resolveVersion falls back to debug.ReadBuildInfo for go install.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func resolveVersion() (v, c, d string) {
	v, c, d = version, commit, date
	if v != "dev" {
		return
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		v = info.Main.Version
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) > 7 {
				c = s.Value[:7]
			} else {
				c = s.Value
			}
		case "vcs.time":
			d = s.Value
		}
	}
	return
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mutest", flag.ContinueOnError)
	fs.SetOutput(stderr)

	showVersion := fs.Bool("version", false, "print version and exit")
	workers := fs.Int("workers", runtime.NumCPU(), "max parallel test processes")
	timeout := fs.Duration("timeout", 30*time.Second, "per-mutant test timeout")
	verbose := fs.Bool("v", false, "show test output for each mutant")
	runFlag := fs.String("run", "", "regexp to pass to go test -run")
	tagsFlag := fs.String("tags", "", "comma-separated build tags to pass to go list and go test")
	shortFlag := fs.Bool("short", false, "pass -test.short to test binaries")
	jsonOutput := fs.Bool("json", false, "emit results as JSON")
	cover := fs.Bool("cover", false, "report boundary coverage without testing mutants")
	dryRun := fs.Bool("dry-run", false, "discover mutations without running tests")
	threshold := fs.Float64("threshold", 0, "minimum kill rate percentage (0-100); exit 1 if below (0 = any survived mutant fails)")
	skipErrPropagation := fs.Bool("skip-err-propagation", true, "skip simple error propagation patterns (if err != nil { return err })")
	diffBase := fs.String("diff", "", "only mutate lines changed relative to this git ref (e.g., origin/main)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	timeoutExplicit := false
	thresholdExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "threshold" {
			thresholdExplicit = true
		}
		if f.Name == "timeout" {
			timeoutExplicit = true
		}
	})

	if *showVersion {
		v, c, d := resolveVersion()
		if c != "none" {
			_, err := fmt.Fprintf(stdout, "mutest %s (commit: %s, built: %s)\n", v, c, d)
			return err
		} else {
			_, err := fmt.Fprintf(stdout, "mutest %s\n", v)
			return err
		}
	}

	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	cfg := config.Config{
		Patterns:           patterns,
		Workers:            *workers,
		Timeout:            *timeout,
		AutoTimeout:        !timeoutExplicit,
		Verbose:            *verbose,
		Run:                *runFlag,
		Tags:               *tagsFlag,
		Short:              *shortFlag,
		JSON:               *jsonOutput,
		DryRun:             *dryRun,
		Cover:              *cover,
		ThresholdExplicit:  thresholdExplicit,
		Threshold:          *threshold,
		SkipErrPropagation: *skipErrPropagation,
		Diff:               *diffBase,
	}

	return run(ctx, cfg, stdout, stderr)
}

// baselineErr classifies a VerifyBaseline failure. A failure observed after
// the run context was canceled (e.g. SIGINT while the baseline was running)
// is an interruption, not a broken test suite, and must not be reported as
// ErrBaseline.
func baselineErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	return fmt.Errorf("%w: %w", ErrBaseline, err)
}

func run(ctx context.Context, cfg config.Config, stdout, stderr io.Writer) (retErr error) {
	defer func() {
		if ctx.Err() != nil && !errors.Is(retErr, ErrInterrupted) {
			retErr = errors.Join(retErr, ErrInterrupted)
		}
	}()
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	if err := config.Validate(cfg); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	mutators := []mutator.Mutator{&mutator.ComparisonMutator{}}
	if !cfg.Cover {
		mutators = append(mutators, &mutator.EqualityMutator{SkipErrPropagation: cfg.SkipErrPropagation})
	}
	eng := engine.New(cfg.Patterns, mutators...)
	eng.SetBuildTags(cfg.Tags)

	points, err := eng.DiscoverAllContext(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDiscovery, err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get current working directory: %w", err)
	}
	rep := output.NewReporter(cfg, stdout, stderr, cwd)
	defer func() {
		if err := rep.Err(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("write output: %w", err))
		}
	}()

	if cfg.Diff != "" { //mutest:skip
		cl, err := diff.ParseGitDiffContext(ctx, cfg.Diff)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrDiff, err)
		}
		before := len(points)
		points = diff.FilterPoints(points, cl)
		fmt.Fprintf(rep.Info(), "mutest: diff mode: filtered to %d of %d mutation points (changed vs %s)\n", len(points), before, cfg.Diff)
	}

	if cfg.DryRun {
		rep.DryRun(points)
		return nil
	}

	if len(points) == 0 {
		if cfg.Cover {
			rep.Coverage(&runner.CoverageSummary{})
			return nil
		}
		rep.NoMutationPoints()
		return nil
	}

	fmt.Fprintf(rep.Info(), "mutest: discovered %d mutation points\n", len(points))
	fmt.Fprintf(rep.Info(), "mutest: instrumenting packages...\n")

	pkgs, err := eng.InstrumentAll(points)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInstrumentation, err)
	}
	defer engine.CleanupInstrumented(pkgs)

	fmt.Fprintf(rep.Info(), "mutest: building test binaries...\n")
	if err := eng.BuildTestBinaries(ctx, pkgs, cfg.Workers); err != nil {
		return fmt.Errorf("%w: %w", ErrBuild, err)
	}

	// Packages with no test files (F3) build no binary; all their mutants
	// survive. Surface this so the survived count is not mysterious.
	for _, pkg := range pkgs {
		if pkg.NoTests {
			if cfg.Cover {
				fmt.Fprintf(rep.Info(), "mutest: package %s has no test files\n", pkg.ImportPath)
			} else {
				fmt.Fprintf(rep.Info(), "mutest: package %s has no test files (%d mutants will survive)\n", pkg.ImportPath, len(pkg.Mutations))
			}
		}
	}

	runCfg := runner.Config{
		Workers:     cfg.Workers,
		Timeout:     cfg.Timeout,
		AutoTimeout: cfg.AutoTimeout,
		Run:         cfg.Run,
		Short:       cfg.Short,
	}

	// Baseline (F4): tests must pass with no mutation active, otherwise every
	// mutant would be a false KILLED. Abort before running any mutant.
	fmt.Fprintf(rep.Info(), "mutest: verifying baseline (tests must pass without mutations)...\n")
	if err := runner.VerifyBaseline(ctx, pkgs, runCfg); err != nil {
		return baselineErr(ctx, err)
	}

	if cfg.Cover {
		summary, err := runner.CollectCoverage(pkgs)
		if err != nil {
			return err
		}
		rep.Coverage(summary)
		return nil
	}

	fmt.Fprintf(rep.Info(), "mutest: testing with %d workers, %s timeout per mutant\n\n", cfg.Workers, cfg.Timeout)

	summary := runner.RunInstrumented(ctx, pkgs, runCfg, rep.ProgressFunc())

	rep.Summary(summary)

	// Interruption (F5): if the run was canceled (e.g. SIGINT), do not judge
	// success on partial results — that would fake a passing CI job.
	if ctx.Err() != nil {
		fmt.Fprintf(rep.Info(), "mutest: interrupted; %d mutants were not tested\n", summary.Canceled)
		return ErrInterrupted
	}

	return evaluateSummary(summary, cfg.Threshold)
}

func evaluateSummary(summary *runner.Summary, threshold float64) error {
	if summary.Canceled > 0 {
		return ErrInterrupted
	}
	if threshold > 0 {
		// Errors mean mutants could not be tested; never silently pass them.
		if summary.Errors > 0 {
			return ErrTestsFailed
		}
		if output.CalcKillRate(summary) < threshold {
			return ErrTestsFailed
		}
		return nil
	}
	if summary.Survived > 0 || summary.Errors > 0 {
		return ErrTestsFailed
	}
	return nil
}
