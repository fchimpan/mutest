package mutest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCoverageCLI(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":        "module example.com/coverage\n\ngo 1.21\n",
		"lib.go":        "package coverage\nfunc Hit(n int) bool { return n > 10 }\nfunc Miss(n int) bool { return n < 4 }\nfunc Unused(n int) bool { return n >= 3 }\nfunc Equal(n int) bool { return n == 3 }\n",
		"lib_test.go":   "package coverage\nimport \"testing\"\nfunc TestHit(t *testing.T) { Hit(10); Miss(1) }\n",
		"notest/lib.go": "package notest\nfunc Value(n int) bool { return n > 2 }\n",
	})
	chdir(t, dir)
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"-cover", "-json", "-v", "./..."}, &out, &errOut); err != nil {
		t.Fatalf("%v: %s", err, errOut.String())
	}
	var report struct {
		Total    int      `json:"total"`
		Covered  int      `json:"covered"`
		Coverage *float64 `json:"boundary_coverage"`
		Results  []struct {
			Original string `json:"original"`
			Boundary struct {
				Status string `json:"status"`
			} `json:"boundary"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid single JSON report: %v: %s", err, out.String())
	}
	if report.Total != 4 || report.Covered != 1 || report.Coverage == nil || *report.Coverage != 25 {
		t.Fatalf("unexpected report: %s", out.String())
	}
	statuses := map[string]int{}
	for _, result := range report.Results {
		statuses[result.Boundary.Status]++
		if result.Original == "==" {
			t.Fatal("equality included")
		}
	}
	for _, status := range []string{"covered", "boundary_miss", "uncovered", "no_tests"} {
		if statuses[status] != 1 {
			t.Errorf("%s: %s", status, out.String())
		}
	}
}

func TestCoverageCLIInvalidFlags(t *testing.T) {
	for _, flag := range []string{"-dry-run", "-threshold=0"} {
		var out, errOut bytes.Buffer
		if err := Run(context.Background(), []string{"-cover", flag}, &out, &errOut); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: got %v", flag, err)
		}
	}
}

func TestCoverageCLIEmpty(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module example.com/empty\n\ngo 1.21\n", "lib.go": "package empty\nfunc Add(a, b int) int { return a+b }\n"})
	chdir(t, dir)
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"-cover", "-json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"boundary_coverage":null`) || !strings.Contains(out.String(), `"results":[]`) {
		t.Fatal(out.String())
	}
}
