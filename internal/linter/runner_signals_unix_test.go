//go:build unix

package linter

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExternalSignalIsAnError(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "test.sh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nkill -KILL $$\n"), 0755); err != nil {
		t.Fatal(err)
	}
	result := runSingleCheck(context.Background(), &InstrumentedPackage{BinaryPath: bin}, Result{}, RunnerConfig{Timeout: time.Second})
	if result.Err == nil || result.Passed || result.Canceled || result.TimedOut {
		t.Fatalf("external signal misclassified: %+v", result)
	}
}
