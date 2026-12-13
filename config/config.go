// Package config defines the parsed CLI configuration for mutest.
package config

import (
	"fmt"
	"math"
	"time"
)

// Config holds the parsed CLI flags that drive the mutation testing pipeline.
type Config struct {
	Patterns           []string
	Workers            int
	Timeout            time.Duration
	AutoTimeout        bool
	Verbose            bool
	Run                string
	Tags               string
	Short              bool
	JSON               bool
	DryRun             bool
	Cover              bool
	ThresholdExplicit  bool
	Threshold          float64
	SkipErrPropagation bool
	Diff               string
}

// Validate returns an error if any field has an invalid value.
func Validate(c Config) error {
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
