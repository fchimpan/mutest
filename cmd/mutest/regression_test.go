package mutest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mutest "github.com/fchimpan/mutest/cmd/mutest"
	"github.com/fchimpan/mutest/output"
)

func TestRegressionMutationSemantics(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		test   string
		total  int
		killed int
	}{
		{
			name:   "defined bool",
			src:    "type Flag bool\nfunc F(n int) Flag { return n > 0 }",
			test:   `if F(0) {t.Fatal("boundary")}`,
			total:  1,
			killed: 1,
		},
		{
			name:  "constant precision unequal skipped",
			src:   "func F() bool {return 9007199254740992.0 < 9007199254740993.0}",
			test:  `if !F() {t.Fatal("precision")}`,
			total: 0,
		},
		{
			name:   "constant precision boundary",
			src:    "func F() bool {return 9007199254740992.0+1 <= 9007199254740993.0}",
			test:   `if !F() {t.Fatal("precision boundary")}`,
			total:  1,
			killed: 1,
		},
		{
			name:  "large constant unequal skipped",
			src:   "func F() bool {return 1<<100 > 0}",
			test:  `if !F() {t.Fatal("overflow")}`,
			total: 0,
		},
		{
			name:   "constant boundary",
			src:    "func F() bool {return 1<<100 <= 1<<100}",
			test:   `if !F() {t.Fatal("boundary")}`,
			total:  1,
			killed: 1,
		},
		{
			name:   "len boundary",
			src:    "func F(s []int) bool {return len(s)>0}",
			test:   `if F(nil) {t.Fatal("empty")}`,
			total:  1,
			killed: 1,
		},
		{
			name:   "fallback",
			src:    `func F(err error) string {if err!=nil {return "fallback"};return "ok"}`,
			test:   `if F(nil)!="ok" {t.Fail()}`,
			total:  1,
			killed: 1,
		},
		{
			name:   "success branch",
			src:    `func F(err error) string {if err==nil {return "ok"};return "bad"}`,
			test:   `if F(nil)!="ok" {t.Fail()}`,
			total:  1,
			killed: 1,
		},
		{
			name: "direct propagation",
			src:  "func F(err error) error {if err!=nil {return err};return nil}",
			test: `if F(nil)!=nil {t.Fail()}`,
		},
		{
			name: "wrapped propagation",
			src: `import "fmt"
func F(err error) error {if err!=nil {return fmt.Errorf("wrap: %w",err)};return nil}`,
			test: `if F(nil)!=nil {t.Fail()}`,
		},
		{
			name: "return side effects",
			src: `var Calls int
func record()int{Calls++;return 0}
func F(err error)(int,error) {if err!=nil {return record(),err};return 0,nil}`,
			test:   `_,_=F(nil);if Calls!=0 {t.Fail()}`,
			total:  1,
			killed: 1,
		},
		{
			name:   "typed non error",
			src:    "func F(err *int) int {if err!=nil {return 1};return 0}",
			test:   `if F(nil)!=0 {t.Fail()}`,
			total:  1,
			killed: 1,
		},
		{
			name: "operand side effects",
			src: `var Calls int
func next() int {Calls++;return Calls}
func F() bool {return next()<next()}`,
			test:  `Calls=0;if !F() || Calls!=2 {t.Fatal("evaluated twice")}`,
			total: 1,
		},
		{
			name: "cgo",
			src: `/* typedef int number; */
import "C"
func F(n int) bool {return n>0}`,
			test:   "if F(0) {t.Fail()}",
			total:  1,
			killed: 1,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "cgo" {
				if os.Getenv("CGO_ENABLED") == "0" {
					t.Skip("cgo disabled")
				}
				if _, err := exec.LookPath("cc"); err != nil {
					t.Skip("C compiler unavailable")
				}
			}
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"go.mod":      "module regression\n\ngo 1.24.0\n",
				"lib.go":      "package regression\n" + tt.src + "\n",
				"lib_test.go": "package regression\nimport \"testing\"\nfunc TestF(t *testing.T){" + tt.test + "}\n",
			})
			chdir(t, dir)
			var out, diag bytes.Buffer
			err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag)
			if err != nil && !errors.Is(err, mutest.ErrTestsFailed) {
				t.Fatalf("%v\n%s", err, diag.String())
			}
			var s output.JSONSummary
			if err := json.Unmarshal(out.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
			if s.Total != tt.total || s.Killed != tt.killed || s.Errors != 0 || s.Canceled != 0 {
				t.Fatalf("got %+v", s)
			}
		})
	}
}

func TestRegressionDiscoveryErrorsAndPositions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		src     string
		wantErr bool
	}{
		{
			name:    "syntax error",
			src:     "package p\nfunc F(n int) bool {return n > }",
			wantErr: true,
		},
		{
			name: "physical lines",
			src:  "package p\n//line input.go:1000\nfunc F(n int) bool {\n//mutest:skip\nreturn n > 0\n}",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := t.TempDir()
			writeFiles(t, d, map[string]string{
				"go.mod": "module p\ngo 1.24.0\n",
				"lib.go": tt.src,
			})
			chdir(t, d)
			var out bytes.Buffer
			err := mutest.Run(context.Background(), []string{"-dry-run", "-json", "./..."}, &out, io.Discard)
			if tt.wantErr {
				if !errors.Is(err, mutest.ErrDiscovery) {
					t.Fatalf("got %v", err)
				}
			} else if err != nil || strings.TrimSpace(out.String()) != "[]" {
				t.Fatalf("%v %s", err, &out)
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("disk full") }
func TestRunPropagatesOutputFailure(t *testing.T) {
	d := t.TempDir()
	writeFiles(t, d, map[string]string{
		"go.mod": "module p\ngo 1.24.0\n",
		"lib.go": "package p\n",
	})
	chdir(t, d)
	err := mutest.Run(context.Background(), []string{"-dry-run", "-json"}, failingWriter{}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("got %v", err)
	}
}
func TestRunCanceledBeforeDiscovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := mutest.Run(ctx, []string{"-dry-run"}, io.Discard, io.Discard)
	if !errors.Is(err, mutest.ErrInterrupted) {
		t.Fatalf("got %v", err)
	}
	if strings.Count(err.Error(), mutest.ErrInterrupted.Error()) != 1 {
		t.Fatalf("duplicated interruption diagnostic: %v", err)
	}
}

func TestRunSerializesSharedPackageFixtures(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module fixture\ngo 1.24.0\n",
		"lib.go": `package fixture
 func A(n int) bool {return n>0}
 func B(n int) bool {return n<0}
 `,
		"lib_test.go": `package fixture
 import("os";"testing";"time")
 func TestSharedFixture(t *testing.T) {
  f,err:=os.OpenFile("fixture.lock",os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
  if err!=nil {t.Fatal(err)}
  f.Close()
  defer os.Remove("fixture.lock")
  time.Sleep(100*time.Millisecond)
 }
 `,
	})
	chdir(t, dir)
	var out, diag bytes.Buffer
	err := mutest.Run(context.Background(), []string{"-json", "-workers", "2", "./..."}, &out, &diag)
	if !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("%v: %s", err, &diag)
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 2 || s.Survived != 2 || s.Killed != 0 {
		t.Fatalf("false detection from fixture conflict: %+v", s)
	}
}

func TestPhase1Regressions(t *testing.T) {
	t.Run("B1_TestMain_Clearenv_DoesNotDisableMutants", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"go.mod": "module example.com/clearenv\ngo 1.24.0\n",
			"lib.go": "package clearenv\nfunc Threshold(n int) bool { return n > 10 }\n",
			"lib_test.go": `package clearenv
import (
	"os"
	"testing"
)
func TestMain(m *testing.M) {
	os.Clearenv()
	os.Exit(m.Run())
}
func TestThreshold(t *testing.T) {
	if !Threshold(11) || Threshold(10) {
		t.Fatal("boundary")
	}
}
`,
		})
		chdir(t, dir)
		var out, diag bytes.Buffer
		if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
			t.Fatalf("expected all mutants killed even with os.Clearenv() in TestMain, got err=%v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
		}
	})

	t.Run("B2_PackageLevelDeclsMatchingRuntimeImports", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"go.mod": "module example.com/importcollide\ngo 1.24.0\n",
			"lib.go": `package importcollide
var (
	os      = 1
	strconv = "ok"
	sync    = true
)
func Positive(n int) bool { return n > 0 && sync && os == 1 && strconv == "ok" }
`,
			"lib_test.go": `package importcollide
import "testing"
func TestPositive(t *testing.T) {
	if !Positive(1) || Positive(0) {
		t.Fatal("boundary")
	}
}
`,
		})
		chdir(t, dir)
		var out, diag bytes.Buffer
		err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag)
		if errors.Is(err, mutest.ErrBuild) {
			t.Fatalf("runtime imports collided with package declarations: %v\n%s", err, diag.String())
		}
		if err != nil && !errors.Is(err, mutest.ErrTestsFailed) {
			t.Fatalf("unexpected error: %v\n%s", err, diag.String())
		}
	})

	t.Run("B3_ShadowedFalseIdentifier", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			decl string
		}{
			{"bool_shadow", "false := true; _ = false"},
			{"int_shadow", "false := 42; _ = false"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeFiles(t, dir, map[string]string{
					"go.mod": "module example.com/shadowfalse\ngo 1.24.0\n",
					"lib.go": "package shadowfalse\nfunc Positive(n int) bool { " + tc.decl + "; return n > 0 }\n",
					"lib_test.go": `package shadowfalse
import "testing"
func TestPositive(t *testing.T) {
	if !Positive(1) || Positive(0) {
		t.Fatal("boundary")
	}
}
`,
				})
				chdir(t, dir)
				var out, diag bytes.Buffer
				if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
					t.Fatalf("shadowed false broke instrumentation: %v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
				}
			})
		}
	})

	t.Run("B4_PlatformSizeofUnequalConstantSkipped", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"go.mod":      "module example.com/plat\ngo 1.24.0\n",
			"lib.go":      "package plat\nimport \"unsafe\"\nfunc Is64Bit() bool { return unsafe.Sizeof(uintptr(0)) > 4 }\n",
			"lib_test.go": "package plat\nimport \"testing\"\nfunc TestIs64Bit(t *testing.T) { _ = Is64Bit() }\n",
		})
		chdir(t, dir)
		var out, diag bytes.Buffer
		if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
			t.Fatalf("unequal constant comparison produced unkillable survivor: %v\nstdout=%s", err, out.String())
		}
	})

	t.Run("B5_GeneratedFilesSkipped", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"go.mod":         "module example.com/gen\ngo 1.24.0\n",
			"kind_string.go": "// Code generated by \"stringer -type=Kind\"; DO NOT EDIT.\n\npackage gen\ntype Kind int\nfunc (i Kind) String() string {\n\tif i < 0 || i >= 3 { return \"?\" }\n\treturn \"ok\"\n}\n",
			"handwritten.go": "package gen\nfunc Valid(k Kind) bool { return k > 0 }\n",
			"gen_test.go":    "package gen\nimport \"testing\"\nfunc TestValid(t *testing.T) { if !Valid(1) || Valid(0) { t.Fail() } }\n",
		})
		chdir(t, dir)
		var out, diag bytes.Buffer
		if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
			t.Fatalf("generated file mutations were not skipped: %v\nstdout=%s", err, out.String())
		}
		var s output.JSONSummary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		if s.Total != 1 || s.Killed != 1 {
			t.Fatalf("expected only handwritten.go mutation (total=1, killed=1), got %+v", s)
		}
	})

	t.Run("B8_GOPATH_AdHocDirectory_FullRun", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("GO111MODULE", "off")
		t.Setenv("GOWORK", "off")
		writeFiles(t, dir, map[string]string{
			"lib.go":      "package adhoc\nfunc Positive(n int) bool { return n > 0 }\n",
			"lib_test.go": "package adhoc\nimport \"testing\"\nfunc TestPositive(t *testing.T) { if !Positive(1) || Positive(0) { t.Fail() } }\n",
		})
		chdir(t, dir)
		var out, diag bytes.Buffer
		if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "."}, &out, &diag); err != nil {
			t.Fatalf("GOPATH ad-hoc full run failed: %v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
		}
	})
}

func TestPhase2EquivalentAndErrorPropagationSkips(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/phase2\ngo 1.24.0\n",
		"lib.go": `package phase2

import "fmt"

type Config struct{ Limit int }

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func Truncate(s string, maxLen int) string {
	if maxLen < 1 {
		maxLen = 1
	}
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}

func Load(path string, read func(string) (int, error)) (cfg Config, err error) {
	n, readErr := read(path)
	if readErr != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, readErr)
	}
	if err = validate(n); err != nil {
		return
	}
	return Config{Limit: n}, nil
}

func validate(n int) error {
	if n <= 0 {
		return fmt.Errorf("invalid limit %d", n)
	}
	return nil
}
`,
		"lib_test.go": `package phase2

import "testing"

func TestValidateBoundary(t *testing.T) {
	if validate(0) == nil || validate(1) != nil {
		t.Fatal("validate boundary failed")
	}
}
`,
	})
	chdir(t, dir)
	var out, diag bytes.Buffer
	if err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
		t.Fatalf("expected only validate boundary mutant (killed), got err=%v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 1 || s.Killed != 1 {
		t.Fatalf("expected total=1 killed=1, got %+v", s)
	}
}

func TestPhase3_UnreachedMutantsSkipExecution(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/hitmap\ngo 1.24.0\n",
		"lib.go": `package hitmap

func Reached(n int) bool   { return n > 0 }
func DeadOrder(n int) bool { return n < 10 }
func DeadEq(n int) bool    { return n == 42 }
func DeadConst() bool      { return 1<<100 <= 1<<100 }
`,
		"lib_test.go": `package hitmap

import (
	"testing"
	"time"
)

func TestReached(t *testing.T) {
	time.Sleep(250 * time.Millisecond)
	if !Reached(1) || Reached(0) {
		t.Fatal("boundary")
	}
}
`,
	})
	chdir(t, dir)

	var out, diag bytes.Buffer
	err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag)
	if !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("expected ErrTestsFailed for unreached survivors, got %v\nstderr=%s", err, diag.String())
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 4 || s.Killed != 1 || s.Survived != 3 {
		t.Fatalf("unexpected summary: %+v", s)
	}
	survivedZeroDur := 0
	for _, r := range s.Results {
		if r.Status == "survived" && r.Duration == "0s" {
			survivedZeroDur++
		}
	}
	if survivedZeroDur != 3 {
		t.Fatalf("expected all 3 unreached mutants to be skipped in 0s without spawning test binary, got results=%+v", s.Results)
	}
}

func TestPhase3_AutoDynamicTimeoutAndExplicitOverride(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/autotimeout\ngo 1.24.0\n",
		"lib.go": `package autotimeout

func Countdown(n int) int {
	steps := 0
	for n > 0 {
		if n > 0 {
			n--
			steps++
		}
	}
	return steps
}
`,
		"lib_test.go": `package autotimeout

import "testing"

func TestCountdown(t *testing.T) {
	if got := Countdown(3); got != 3 {
		t.Fatalf("got %d, want 3", got)
	}
}
`,
	})
	chdir(t, dir)

	t.Run("default_cli_uses_dynamic_timeout_well_below_30s", func(t *testing.T) {
		// Mutating `n > 0` to `n >= 0` creates an infinite loop (`n` oscillates 0 -> -1 -> ...).
		// With default CLI flags (no explicit -timeout), dynamic timeout calibrated from the
		// fast (<50ms) baseline must terminate the hang in ~2s instead of waiting 30s.
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()

		var out, diag bytes.Buffer
		err := mutest.Run(ctx, []string{"-json", "-workers", "1", "-run", "TestCountdown", "./..."}, &out, &diag)
		if err != nil && !errors.Is(err, mutest.ErrTestsFailed) {
			t.Fatalf("expected dynamic timeout to finish within 6s without context cancellation, got err=%v\nstderr=%s", err, diag.String())
		}
		var s output.JSONSummary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		if s.TimedOut == 0 {
			t.Fatalf("expected infinite-loop mutant to be classified TimedOut, got %+v", s)
		}
	})

	t.Run("explicit_timeout_flag_is_respected", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		var out, diag bytes.Buffer
		err := mutest.Run(ctx, []string{"-json", "-workers", "1", "-timeout", "300ms", "./..."}, &out, &diag)
		if err != nil && !errors.Is(err, mutest.ErrTestsFailed) {
			t.Fatalf("unexpected error: %v", err)
		}
		var s output.JSONSummary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		if s.TimedOut == 0 {
			t.Fatalf("expected explicit 300ms timeout to trigger TimedOut, got %+v", s)
		}
	})
}

func TestPhase4_SurvivorReportIncludesSourceSnippetAndCaret(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/snippet\ngo 1.24.0\n",
		"lib.go": `package snippet

func IsAdult(age int) bool {
	return age >= 18
}
`,
		"lib_test.go": `package snippet

import "testing"

func TestIsAdult(t *testing.T) {
	if !IsAdult(25) || IsAdult(10) {
		t.Fatal("wrong")
	}
}
`,
	})
	chdir(t, dir)

	var textOut, diag bytes.Buffer
	err := mutest.Run(context.Background(), []string{"-workers", "1", "./..."}, &textOut, &diag)
	if !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("expected ErrTestsFailed, got %v", err)
	}
	gotText := textOut.String()
	if !strings.Contains(gotText, "      return age >= 18\n                 ^^\n") {
		t.Fatalf("expected aligned source snippet and caret in text report, got:\n%s", gotText)
	}

	var jsonOut bytes.Buffer
	_ = mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &jsonOut, &diag)
	var raw struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Results) != 1 || raw.Results[0]["source"] != "return age >= 18" {
		t.Fatalf("expected trimmed source snippet in JSON result, got: %+v", raw.Results)
	}
}

func TestPhase4_BuildTagsFlag(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":     "module example.com/tagmod\ngo 1.24.0\n",
		"default.go": "package tagmod\n",
		"tagged.go": `//go:build integration

package tagmod

func IntegrationThreshold(n int) bool { return n > 10 }
`,
		"tagged_test.go": `//go:build integration

package tagmod

import "testing"

func TestIntegrationThreshold(t *testing.T) {
	if !IntegrationThreshold(11) || IntegrationThreshold(10) {
		t.Fatal("boundary")
	}
}
`,
	})
	chdir(t, dir)

	var out, diag bytes.Buffer
	if err := mutest.Run(context.Background(), []string{"-tags", "integration", "-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
		t.Fatalf("expected -tags integration run to succeed and kill mutant, got err=%v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 1 || s.Killed != 1 {
		t.Fatalf("expected total=1 killed=1 under -tags integration, got %+v", s)
	}
}

func TestPhase4_ShortFlag(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/shortmod\ngo 1.24.0\n",
		"lib.go": "package shortmod\n\nfunc Positive(n int) bool { return n > 0 }\n",
		"lib_test.go": `package shortmod

import "testing"

func TestPositive(t *testing.T) {
	if !Positive(1) || Positive(0) {
		t.Fatal("boundary")
	}
}

func TestSlowMustBeSkippedInShortMode(t *testing.T) {
	if !testing.Short() {
		t.Fatal("expected -test.short to be forwarded to baseline and mutant runs")
	}
}
`,
	})
	chdir(t, dir)

	var out, diag bytes.Buffer
	if err := mutest.Run(context.Background(), []string{"-short", "-json", "-workers", "1", "./..."}, &out, &diag); err != nil {
		t.Fatalf("expected -short run to pass baseline and kill mutant, got err=%v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 1 || s.Killed != 1 {
		t.Fatalf("expected total=1 killed=1 under -short, got %+v", s)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
}
