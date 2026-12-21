// Package cli implements the offby command-line interface.
package cli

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

	"github.com/fchimpan/offby/internal/linter"
	"github.com/fchimpan/offby/internal/report"
)

var (
	ErrGapsFound       = errors.New("test linter found gaps")
	ErrInvalidConfig   = errors.New("invalid config")
	ErrDiscovery       = errors.New("error discovering checks")
	ErrDiff            = errors.New("diff parse error")
	ErrInstrumentation = errors.New("instrumentation error")
	ErrBuild           = errors.New("build error")
	ErrBaseline        = errors.New("baseline test run failed (tests fail unmodified)")
	ErrInterrupted     = errors.New("interrupted")
)

// Set via ldflags at build time; resolveVersion falls back to debug.ReadBuildInfo for go install.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// ExitCode maps a Run error to the process exit status (0, 1, or 2).
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrGapsFound) || errors.Is(err, ErrBaseline) || errors.Is(err, ErrInterrupted) {
		return 1
	}
	return 2
}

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

// Run parses CLI arguments and executes the offby test linter pipeline.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("offby", flag.ContinueOnError)
	fs.SetOutput(stderr)

	showVersion := fs.Bool("version", false, "print version and exit")
	workers := fs.Int("workers", runtime.NumCPU(), "max parallel package builds / test processes")
	timeout := fs.Duration("timeout", 30*time.Second, "per-check test timeout ceiling")
	verbose := fs.Bool("v", false, "show every check result, code snippet, and test output")
	runFlag := fs.String("run", "", "regexp to pass to go test -run")
	tagsFlag := fs.String("tags", "", "comma-separated build tags to pass to go list and go test")
	shortFlag := fs.Bool("short", false, "pass -test.short to test binaries")
	formatFlag := fs.String("format", "", "output format: lint, json, github (default: lint)")
	jsonOutput := fs.Bool("json", false, "shorthand for -format json")
	cover := fs.Bool("cover", false, "report boundary coverage and stop after baseline")
	dryRun := fs.Bool("dry-run", false, "list discovered checks without running tests")
	threshold := fs.Float64("threshold", 0, "minimum verified percentage (0-100); exit 1 if below (0 = any gap fails)")
	skipErrPropagation := fs.Bool("skip-err-propagation", true, "skip simple error propagation patterns (if err != nil { return err })")
	diffBase := fs.String("diff", "", "only lint lines changed relative to this git ref (e.g., origin/main)")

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
			_, err := fmt.Fprintf(stdout, "offby %s (commit: %s, built: %s)\n", v, c, d)
			return err
		}
		_, err := fmt.Fprintf(stdout, "offby %s\n", v)
		return err
	}

	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	cfg := Config{
		Patterns:           patterns,
		Workers:            *workers,
		Timeout:            *timeout,
		AutoTimeout:        !timeoutExplicit,
		Verbose:            *verbose,
		Run:                *runFlag,
		Tags:               *tagsFlag,
		Short:              *shortFlag,
		Format:             report.Format(*formatFlag),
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

func baselineErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	return fmt.Errorf("%w: %w", ErrBaseline, err)
}

func run(ctx context.Context, cfg Config, stdout, stderr io.Writer) (retErr error) {
	defer func() {
		if ctx.Err() != nil && !errors.Is(retErr, ErrInterrupted) {
			retErr = errors.Join(retErr, ErrInterrupted)
		}
	}()
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	if err := ValidateConfig(cfg); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get current working directory: %w", err)
	}

	targets, err := ParseTargets(cfg.Patterns, cwd)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	rules := []linter.Rule{&linter.ComparisonRule{}}
	if !cfg.Cover {
		rules = append(rules, &linter.EqualityRule{SkipErrPropagation: cfg.SkipErrPropagation})
	}
	eng := linter.NewEngine(targets.PackagePatterns, rules...)
	eng.SetBuildTags(cfg.Tags)

	points, err := eng.DiscoverAllContext(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDiscovery, err)
	}

	if targets.HasFileTargets() {
		points = targets.FilterPoints(points)
	}

	rep := report.NewReporter(cfg.ReportOptions(), stdout, stderr, cwd)
	defer func() {
		if err := rep.Err(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("write output: %w", err))
		}
	}()

	if cfg.Diff != "" { //offby:skip
		cl, err := ParseGitDiffContext(ctx, cfg.Diff)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrDiff, err)
		}
		before := len(points)
		points = FilterChangedPoints(points, cl)
		fmt.Fprintf(rep.Info(), "offby: diff mode: filtered to %d of %d checks (changed vs %s)\n", len(points), before, cfg.Diff)
	}

	if cfg.DryRun {
		rep.DryRun(points)
		return nil
	}

	if len(points) == 0 {
		if cfg.Cover {
			rep.Coverage(&linter.CoverageSummary{})
			return nil
		}
		rep.NoChecks()
		return nil
	}

	fmt.Fprintf(rep.Info(), "offby: discovered %d checks\n", len(points))
	fmt.Fprintf(rep.Info(), "offby: instrumenting packages...\n")

	pkgs, err := eng.InstrumentAll(points)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInstrumentation, err)
	}
	defer linter.CleanupInstrumented(pkgs)

	fmt.Fprintf(rep.Info(), "offby: building test binaries...\n")
	if err := eng.BuildTestBinaries(ctx, pkgs, cfg.Workers); err != nil {
		return fmt.Errorf("%w: %w", ErrBuild, err)
	}

	for _, pkg := range pkgs {
		if pkg.NoTests {
			if cfg.Cover {
				fmt.Fprintf(rep.Info(), "offby: package %s has no test files\n", pkg.ImportPath)
			} else {
				fmt.Fprintf(rep.Info(), "offby: package %s has no test files (%d checks unverified)\n", pkg.ImportPath, len(pkg.Checks))
			}
		}
	}

	runCfg := linter.RunnerConfig{
		Workers:     cfg.Workers,
		Timeout:     cfg.Timeout,
		AutoTimeout: cfg.AutoTimeout,
		Run:         cfg.Run,
		Short:       cfg.Short,
	}

	fmt.Fprintf(rep.Info(), "offby: verifying baseline (tests must pass unmodified)...\n")
	if err := linter.VerifyBaseline(ctx, pkgs, runCfg); err != nil {
		return baselineErr(ctx, err)
	}

	if cfg.Cover {
		summary, err := linter.CollectCoverage(pkgs)
		if err != nil {
			return err
		}
		rep.Coverage(summary)
		return nil
	}

	fmt.Fprintf(rep.Info(), "offby: running checks with %d workers, %s timeout ceiling\n", cfg.Workers, cfg.Timeout)

	summary := linter.RunInstrumented(ctx, pkgs, runCfg, rep.ProgressFunc())

	rep.Summary(summary)

	if ctx.Err() != nil {
		fmt.Fprintf(rep.Info(), "offby: interrupted; %d checks were not run\n", summary.Canceled)
		return ErrInterrupted
	}

	return evaluateSummary(summary, cfg.Threshold)
}

func evaluateSummary(summary *linter.Summary, threshold float64) error {
	if summary.Canceled > 0 {
		return ErrInterrupted
	}
	if threshold > 0 {
		if summary.Errors > 0 {
			return ErrGapsFound
		}
		if report.CalcVerifiedRate(summary) < threshold {
			return ErrGapsFound
		}
		return nil
	}
	if summary.Gaps > 0 || summary.Errors > 0 {
		return ErrGapsFound
	}
	return nil
}
