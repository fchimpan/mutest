package cli

import (
	"github.com/fchimpan/offby/internal/report"
	"math"
	"strings"
	"testing"
	"time"
)

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Fatalf("ExitCode(nil) = %d, want 0", got)
	}
	for _, err := range []error{ErrGapsFound, ErrBaseline, ErrInterrupted} {
		if got := ExitCode(err); got != 1 {
			t.Fatalf("ExitCode(%v) = %d, want 1", err, got)
		}
	}
	if got := ExitCode(ErrInvalidConfig); got != 2 {
		t.Fatalf("ExitCode(ErrInvalidConfig) = %d, want 2", got)
	}
}

func TestRejectNonFiniteThreshold(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if ValidateConfig(Config{Workers: 1, Timeout: time.Second, Threshold: v}) == nil {
			t.Fatalf("accepted %v", v)
		}
	}
}

func TestThresholdBoundaries(t *testing.T) {
	for _, tt := range []struct {
		threshold float64
		valid     bool
	}{
		{
			threshold: 0,
			valid:     true,
		},
		{
			threshold: 100,
			valid:     true,
		},
		{
			threshold: math.Nextafter(0, -1),
		},
		{
			threshold: math.Nextafter(100, 101),
		},
	} {
		err := ValidateConfig(Config{Workers: 1, Timeout: time.Second, Threshold: tt.threshold})
		if (err == nil) != tt.valid {
			t.Errorf("threshold %v: %v", tt.threshold, err)
		}
	}
}

func TestCoverWithThreshold(t *testing.T) {
	if err := ValidateConfig(Config{Workers: 1, Timeout: 1, Cover: true, Threshold: 80}); err == nil {
		t.Fatal("accepted a kill threshold in coverage mode")
	}
	if err := ValidateConfig(Config{Workers: 0, Timeout: time.Second}); err == nil {
		t.Fatal("accepted 0 workers")
	}
	if err := ValidateConfig(Config{Workers: 1, Timeout: 0}); err == nil {
		t.Fatal("accepted 0 timeout")
	}
}

func TestFormatValidationAndEffectiveFormat(t *testing.T) {
	for _, tt := range []struct {
		name      string
		cfg       Config
		wantFmt   report.Format
		wantValid bool
		errSub    string
	}{
		{
			name:      "default empty resolves to lint",
			cfg:       Config{Workers: 1, Timeout: time.Second},
			wantFmt:   report.FormatLint,
			wantValid: true,
		},
		{
			name:      "-json shorthand resolves to json",
			cfg:       Config{Workers: 1, Timeout: time.Second, JSON: true},
			wantFmt:   report.FormatJSON,
			wantValid: true,
		},
		{
			name:      "explicit -format lint",
			cfg:       Config{Workers: 1, Timeout: time.Second, Format: report.FormatLint},
			wantFmt:   report.FormatLint,
			wantValid: true,
		},
		{
			name:      "explicit -format github",
			cfg:       Config{Workers: 1, Timeout: time.Second, Format: report.FormatGitHub},
			wantFmt:   report.FormatGitHub,
			wantValid: true,
		},
		{
			name:      "-json with -format json is valid",
			cfg:       Config{Workers: 1, Timeout: time.Second, JSON: true, Format: report.FormatJSON},
			wantFmt:   report.FormatJSON,
			wantValid: true,
		},
		{
			name:    "-json conflicts with -format lint",
			cfg:     Config{Workers: 1, Timeout: time.Second, JSON: true, Format: report.FormatLint},
			wantFmt: report.FormatLint,
			errSub:  "-json cannot be combined with -format lint",
		},
		{
			name:    "-json conflicts with -format github",
			cfg:     Config{Workers: 1, Timeout: time.Second, JSON: true, Format: report.FormatGitHub},
			wantFmt: report.FormatGitHub,
			errSub:  "-json cannot be combined with -format github",
		},
		{
			name:    "unknown format rejected",
			cfg:     Config{Workers: 1, Timeout: time.Second, Format: "xml"},
			wantFmt: "xml",
			errSub:  "-format must be one of: lint, json, github",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.EffectiveFormat(); got != tt.wantFmt {
				t.Errorf("EffectiveFormat() = %q, want %q", got, tt.wantFmt)
			}
			err := ValidateConfig(tt.cfg)
			if tt.wantValid && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
			if !tt.wantValid {
				if err == nil || !strings.Contains(err.Error(), tt.errSub) {
					t.Fatalf("expected error containing %q, got %v", tt.errSub, err)
				}
			}
		})
	}
}
