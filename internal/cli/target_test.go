package cli

import (
	"github.com/fchimpan/offby/internal/linter"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSplitGoFileArg(t *testing.T) {
	tests := []struct {
		arg       string
		wantFile  string
		wantRange string
		wantIs    bool
	}{
		{"./...", "", "", false},
		{"./pkg/calc", "", "", false},
		{"github.com/example/pkg", "", "", false},
		{"calc.go", "calc.go", "", true},
		{"./pkg/calc.go", "./pkg/calc.go", "", true},
		{"calc.go:18", "calc.go", "18", true},
		{"pkg/calc.go:10-25", "pkg/calc.go", "10-25", true},
		{"calc.go:", "calc.go", "", true},
		{`C:\work\calc.go`, `C:\work\calc.go`, "", true},
		{`C:\work\calc.go:42`, `C:\work\calc.go`, "42", true},
		{".go:18", "", "", false},
		{"a.go:1", "a.go", "1", true},
		{`C:\work\calc.go:10-20`, `C:\work\calc.go`, "10-20", true},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			f, r, ok := splitGoFileArg(tt.arg)
			if ok != tt.wantIs || f != tt.wantFile || r != tt.wantRange {
				t.Errorf("splitGoFileArg(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tt.arg, f, r, ok, tt.wantFile, tt.wantRange, tt.wantIs)
			}
		})
	}
}

func TestParseTargetsAndFilterPoints(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "pkg", "calc")
	otherDir := filepath.Join(dir, "pkg", "auth")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	rootFile := filepath.Join(dir, "root.go")
	calcFile := filepath.Join(subDir, "calc.go")
	siblingFile := filepath.Join(subDir, "helper.go")
	testFile := filepath.Join(subDir, "calc_test.go")
	authFile := filepath.Join(otherDir, "auth.go")
	for _, f := range []string{rootFile, calcFile, siblingFile, testFile, authFile} {
		if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("default empty patterns uses ./...", func(t *testing.T) {
		spec, err := ParseTargets(nil, dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(spec.PackagePatterns, []string{"./..."}) || spec.HasFileTargets() {
			t.Fatalf("unexpected spec: %+v", spec)
		}
	})

	t.Run("single file and line range resolve package dir and filter points", func(t *testing.T) {
		spec, err := ParseTargets([]string{"root.go:5", "pkg/calc/calc.go:10-20"}, dir)
		if err != nil {
			t.Fatal(err)
		}
		wantPatterns := []string{".", "./pkg/calc"}
		if !reflect.DeepEqual(spec.PackagePatterns, wantPatterns) {
			t.Fatalf("PackagePatterns = %v, want %v", spec.PackagePatterns, wantPatterns)
		}

		pts := []linter.CheckPoint{
			{File: rootFile, Line: 4},
			{File: rootFile, Line: 5},
			{File: calcFile, Line: 9},
			{File: calcFile, Line: 10},
			{File: calcFile, Line: 15},
			{File: calcFile, Line: 20},
			{File: calcFile, Line: 21},
			{File: siblingFile, Line: 12},
		}
		got := spec.FilterPoints(pts)
		var gotLines []int
		for _, p := range got {
			gotLines = append(gotLines, p.Line)
		}
		wantLines := []int{5, 10, 15, 20}
		if !reflect.DeepEqual(gotLines, wantLines) {
			t.Fatalf("filtered lines = %v, want %v", gotLines, wantLines)
		}
	})

	t.Run("whole file target includes all lines in that file only", func(t *testing.T) {
		spec, err := ParseTargets([]string{"pkg/calc/calc.go"}, dir)
		if err != nil {
			t.Fatal(err)
		}
		pts := []linter.CheckPoint{
			{File: calcFile, Line: 1},
			{File: calcFile, Line: 99},
			{File: siblingFile, Line: 3},
			{File: authFile, Line: 3},
		}
		got := spec.FilterPoints(pts)
		if len(got) != 2 || got[0].Line != 1 || got[1].Line != 99 {
			t.Fatalf("unexpected filtered points: %+v", got)
		}
	})

	t.Run("boundary line 1 single and equal range plus dot explicit pattern and symlinks", func(t *testing.T) {
		spec, err := ParseTargets([]string{".", "root.go:1", "pkg/calc/calc.go:1", "pkg/auth/auth.go:1-1"}, dir)
		if err != nil {
			t.Fatal(err)
		}
		pts := []linter.CheckPoint{
			{File: rootFile, Line: 50},
			{File: calcFile, Line: 1},
			{File: calcFile, Line: 2},
			{File: authFile, Line: 1},
			{File: authFile, Line: 2},
		}
		got := spec.FilterPoints(pts)
		if len(got) != 3 {
			t.Fatalf("expected 3 points (root:50 via '.' + calc:1 + auth:1), got %+v", got)
		}

		// Verify symlinked point paths match physical target paths.
		linkDir := filepath.Join(t.TempDir(), "linked_calc")
		if err := os.Symlink(subDir, linkDir); err == nil {
			onlyCalc, err := ParseTargets([]string{"pkg/calc/calc.go:1"}, dir)
			if err != nil {
				t.Fatal(err)
			}
			symPts := []linter.CheckPoint{
				{File: filepath.Join(linkDir, "calc.go"), Line: 1},
				{File: filepath.Join(linkDir, "calc.go"), Line: 2},
			}
			symGot := onlyCalc.FilterPoints(symPts)
			if len(symGot) != 1 || symGot[0].Line != 1 {
				t.Fatalf("symlink filter mismatch: %+v", symGot)
			}
		}
	})

	t.Run("mixed package pattern and file target keeps explicit package and filters file package", func(t *testing.T) {
		spec, err := ParseTargets([]string{"./pkg/auth", "pkg/calc/calc.go:42"}, dir)
		if err != nil {
			t.Fatal(err)
		}
		pts := []linter.CheckPoint{
			{File: authFile, Line: 7},
			{File: calcFile, Line: 10},
			{File: calcFile, Line: 42},
			{File: siblingFile, Line: 10},
		}
		got := spec.FilterPoints(pts)
		if len(got) != 2 || got[0].File != authFile || got[1].Line != 42 {
			t.Fatalf("unexpected mixed filter result: %+v", got)
		}
	})

	t.Run("error cases", func(t *testing.T) {
		badArgs := []struct {
			arg    string
			errSub string
		}{
			{"pkg/calc/calc_test.go", "is a test file"},
			{"pkg/calc/calc_test.go:10", "is a test file"},
			{"pkg/calc/missing.go", "missing.go"},
			{"pkg/calc/calc.go:", "missing line number"},
			{"pkg/calc/calc.go:0", "positive integer"},
			{"pkg/calc/calc.go:-5", "expected file.go:start-end"},
			{"pkg/calc/calc.go:abc", "positive integer"},
			{"pkg/calc/calc.go:20-10", "start line 20 > end line 10"},
			{"pkg/calc/calc.go:10-", "expected file.go:start-end"},
		}
		for _, tc := range badArgs {
			if _, err := ParseTargets([]string{tc.arg}, dir); err == nil || !strings.Contains(err.Error(), tc.errSub) {
				t.Errorf("ParseTargets(%q): expected error containing %q, got %v", tc.arg, tc.errSub, err)
			}
		}
	})
}
