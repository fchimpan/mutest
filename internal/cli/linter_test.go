package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinpointFileAndLineTargets_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/pinpoint\ngo 1.21\n",
		// helper.go is in the same package and called by calc.go, proving that
		// targeting calc.go or calc.go:line still compiles the full package!
		"calc/helper.go": `package calc

func minAdultAge() int { return 18 }

func UntestedInSibling(x int) bool {
	return x > 100
}
`,
		"calc/calc.go": `package calc

func GapLine(n int) bool {
	return n >= 10
}

func VerifiedLine(age int) bool {
	return age >= minAdultAge()
}
`,
		"calc/calc_test.go": `package calc

import "testing"

func TestCalc(t *testing.T) {
	// GapLine misses boundary 10 (only tests 5 and 20).
	if GapLine(5) || !GapLine(20) {
		t.Fatal("GapLine")
	}
	// VerifiedLine tests exact boundary 18 and 17 -> passes!
	if VerifiedLine(17) || !VerifiedLine(18) {
		t.Fatal("VerifiedLine")
	}
}
`,
	})
	chdir(t, dir)

	t.Run("pinpoint verified single line exits 0 with empty stdout", func(t *testing.T) {
		var out, errOut bytes.Buffer
		err := Run(context.Background(), []string{"calc/calc.go:8"}, &out, &errOut)
		if err != nil {
			t.Fatalf("expected exit 0 on verified line 8, got %v\nstdout=%s\nstderr=%s", err, out.String(), errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("expected empty stdout on passing pinpoint check, got: %q", out.String())
		}
		if !strings.Contains(errOut.String(), "1 checks passed (0 gaps)") {
			t.Errorf("unexpected stderr summary: %q", errOut.String())
		}
	})

	t.Run("pinpoint gap line reports only that line and ignores sibling file", func(t *testing.T) {
		var out, errOut bytes.Buffer
		err := Run(context.Background(), []string{"calc/calc.go:3-5"}, &out, &errOut)
		if !errors.Is(err, ErrGapsFound) {
			t.Fatalf("expected ErrGapsFound on line 4 gap, got %v", err)
		}
		if strings.Contains(out.String(), "helper.go") {
			t.Errorf("must not include sibling file helper.go when targeting calc.go:3-5:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "calc/calc.go:4:") || !strings.Contains(out.String(), "[boundary-miss]") {
			t.Errorf("expected calc/calc.go:4: [boundary-miss], got:\n%s", out.String())
		}
	})

	t.Run("pinpoint whole file checks calc.go without sibling helper.go", func(t *testing.T) {
		var out, errOut bytes.Buffer
		err := Run(context.Background(), []string{"calc/calc.go"}, &out, &errOut)
		if !errors.Is(err, ErrGapsFound) {
			t.Fatalf("expected ErrGapsFound, got %v", err)
		}
		if strings.Contains(out.String(), "helper.go") {
			t.Errorf("unexpected helper.go finding:\n%s", out.String())
		}
		if !strings.Contains(errOut.String(), "2 checks (1 passed, 1 gaps") {
			t.Errorf("expected 2 checks in calc.go, got stderr:\n%s", errOut.String())
		}
	})

	t.Run("pinpoint boundary coverage mode works on single file", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if err := Run(context.Background(), []string{"-cover", "calc/calc.go"}, &out, &errOut); err != nil {
			t.Fatalf("unexpected -cover error: %v", err)
		}
		if strings.Contains(out.String(), "helper.go") {
			t.Errorf("unexpected helper.go in file-targeted -cover:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "Boundary coverage: 50.0% (1/2)") {
			t.Errorf("expected 50.0%% (1/2) boundary coverage, got:\n%s", out.String())
		}
	})

	t.Run("targeting test file returns ErrInvalidConfig", func(t *testing.T) {
		var out, errOut bytes.Buffer
		err := Run(context.Background(), []string{"calc/calc_test.go"}, &out, &errOut)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for *_test.go target, got %v", err)
		}
	})

	t.Run("-format github emits workflow annotations and writes GITHUB_STEP_SUMMARY", func(t *testing.T) {
		summaryPath := filepath.Join(t.TempDir(), "summary.md")
		t.Setenv("GITHUB_STEP_SUMMARY", summaryPath)

		var out, errOut bytes.Buffer
		err := Run(context.Background(), []string{"-format", "github", "calc/calc.go"}, &out, &errOut)
		if !errors.Is(err, ErrGapsFound) {
			t.Fatalf("expected ErrGapsFound, got %v", err)
		}
		if !strings.HasPrefix(out.String(), "::error file=calc/calc.go,line=4,") {
			t.Errorf("expected GitHub ::error annotation, got:\n%s", out.String())
		}
		md, readErr := os.ReadFile(summaryPath)
		if readErr != nil {
			t.Fatalf("read summary: %v", readErr)
		}
		if !strings.Contains(string(md), "`calc/calc.go:4:") {
			t.Errorf("step summary missing finding row:\n%s", string(md))
		}
	})
}
