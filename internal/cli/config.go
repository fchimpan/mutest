package cli

import (
	"fmt"
	"math"
	"time"

	"github.com/fchimpan/offby/internal/report"
)

// Config holds the parsed CLI flags that drive the offby test linter pipeline.
type Config struct {
	Patterns           []string
	Workers            int
	Timeout            time.Duration
	AutoTimeout        bool
	Verbose            bool
	Run                string
	Tags               string
	Short              bool
	Format             report.Format
	JSON               bool // shorthand alias for Format == report.FormatJSON
	DryRun             bool
	Cover              bool
	ThresholdExplicit  bool
	Threshold          float64
	SkipErrPropagation bool
	Diff               string
}

// ReportOptions projects Config onto report.Options.
func (c Config) ReportOptions() report.Options {
	return report.Options{
		Format:    c.Format,
		JSON:      c.JSON,
		Verbose:   c.Verbose,
		Cover:     c.Cover,
		Threshold: c.Threshold,
	}
}

// EffectiveFormat resolves the active output format.
func (c Config) EffectiveFormat() report.Format {
	return c.ReportOptions().EffectiveFormat()
}

// ValidateConfig returns an error if any field has an invalid value.
func ValidateConfig(c Config) error {
	switch c.Format {
	case "", report.FormatLint, report.FormatJSON, report.FormatGitHub:
	default:
		return fmt.Errorf("-format must be one of: lint, json, github (got %q)", c.Format)
	}
	if c.JSON && c.Format != "" && c.Format != report.FormatJSON {
		return fmt.Errorf("-json cannot be combined with -format %s", c.Format)
	}
	if c.Cover && c.DryRun {
		return fmt.Errorf("-cover cannot be combined with -dry-run")
	}
	if c.Cover && (c.ThresholdExplicit || c.Threshold != 0) {
		return fmt.Errorf("-cover cannot be combined with -threshold")
	}
	if c.Workers <= 0 {
		return fmt.Errorf("-workers must be > 0, got %d", c.Workers)
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("-timeout must be > 0, got %s", c.Timeout)
	}
	if math.IsNaN(c.Threshold) || math.IsInf(c.Threshold, 0) || c.Threshold < 0 || c.Threshold > 100 {
		return fmt.Errorf("-threshold must be between 0 and 100, got %.1f", c.Threshold)
	}
	return nil
}
