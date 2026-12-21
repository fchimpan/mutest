package main

import (
	"fmt"
	"testing"

	"github.com/fchimpan/offby/internal/cli"
)

func TestExitCodes(t *testing.T) {
	for _, tt := range []struct {
		err  error
		code int
	}{
		{nil, 0},
		{cli.ErrGapsFound, 1},
		{cli.ErrBaseline, 1},
		{cli.ErrInterrupted, 1},
		{cli.ErrDiscovery, 2},
		{cli.ErrBuild, 2},
		{fmt.Errorf("wrapped: %w", cli.ErrDiscovery), 2},
	} {
		if got := cli.ExitCode(tt.err); got != tt.code {
			t.Errorf("%v: %d want %d", tt.err, got, tt.code)
		}
	}
}
