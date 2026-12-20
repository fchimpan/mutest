package mutest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mutest "github.com/fchimpan/mutest/cmd/mutest"
	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
	"github.com/fchimpan/mutest/output"
	"github.com/fchimpan/mutest/runner"
)

func TestBoundaryDiagnostics_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "notest"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/bdiag\ngo 1.21\n",
		"lib.go": `package bdiag

// Role has a String() method with its own ordered comparison; runtime value
// formatting must never invoke user String() methods (which would recurse).
type Role int

func (r Role) String() string {
	if r >= 100 {
		return "super"
	}
	return "user"
}

func IsAdult(age int) bool {
	return age >= 18
}

func HasRole(r Role) bool {
	return r > 2
}

func CheckTag(tag string) bool {
	return tag > "年齢\"'閾値"
}

func CheckLongStr(s string) bool {
	return s < "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
}

func CheckFloat(x float64) bool {
	return x > 0.0
}

func WeakOrder(n int) bool {
	return n >= 5
}

func WeakEquality(s string) bool {
	return s == "admin"
}

func Uncovered(n uint) bool {
	return n < 10
}

func GenericCmp[T ~int | ~string](a, b T) bool {
	return a < b
}

func LoopClosest(limit int) int {
	sum := 0
	// Stops before limit-1 so i == limit is never hit, refining closest < to 19.
	for i := 0; i < 20; i++ {
		if i < limit {
			sum += i
		}
	}
	return sum
}
`,
		"notest/notest.go": `package notest

func Untested(n int) bool { return n > 0 }
`,
		"lib_test.go": `package bdiag

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestAllScenarios(t *testing.T) {
	// Sleep so that if boundary_miss mutants spawned processes, duration would be >= 200ms each.
	time.Sleep(200 * time.Millisecond)

	// Role.String() boundary killed (99 vs 100), while HasRole misses r == 2 (sees 1, 5).
	if Role(100).String() != "super" || Role(99).String() != "user" {
		t.Fatal("role string")
	}
	if !HasRole(5) || HasRole(1) {
		t.Fatal("has role")
	}

	// IsAdult misses age == 18 (sees 10, 25).
	if !IsAdult(25) || IsAdult(10) {
		t.Fatal("is adult")
	}

	// UTF-8 + quotes string comparison misses exact boundary.
	_ = CheckTag("abc")
	_ = CheckLongStr("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")

	// NaN-only float comparison: a == b is false, must survive via boundary_miss.
	if CheckFloat(math.NaN()) {
		t.Fatal("nan")
	}

	// WeakOrder exercises n == 5, and WeakEquality exercises s == "admin",
	// but neither asserts the return value -> weak_assertion.
	_ = WeakOrder(5)
	_ = WeakEquality("admin")

	// GenericCmp exercised concurrently with both int and string types without hitting a == b.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(2)
		go func(v int) {
			defer wg.Done()
			_ = GenericCmp(v, 100)
		}(g)
		go func() {
			defer wg.Done()
			_ = GenericCmp("a", "z")
		}()
	}
	wg.Wait()

	// Tight loop (> 8 writes cap) where i < limit (limit = 25) refines closest sample.
	if LoopClosest(25) == 0 {
		t.Fatal("loop")
	}
}
`,
	})
	// Ensure nested directory exists for notest/notest.go.
	chdir(t, dir)

	var textOut, textErr bytes.Buffer
	err := mutest.Run(context.Background(), []string{"-workers", "2", "./..."}, &textOut, &textErr)
	if !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("expected ErrTestsFailed, got %v\nstderr=%s", err, textErr.String())
	}
	report := textOut.String()
	for _, wantSub := range []string{
		"[boundary not tested]",
		"Hint: boundary age == 18 was never tested (saw age = 10, 25)",
		"Hint: boundary r == 2 was never tested (saw r = 1, 5)",
		"[weak assertion or equivalent]",
		"Hint: boundary n == 5 was hit in TestAllScenarios (lib_test.go:",
		"Hint: flipped in TestAllScenarios (lib_test.go:",
		"[uncovered]",
		"[no test files]",
	} {
		if !strings.Contains(report, wantSub) {
			t.Errorf("text report missing %q:\n%s", wantSub, report)
		}
	}

	var jsonOut, jsonErr bytes.Buffer
	_ = mutest.Run(context.Background(), []string{"-json", "-workers", "2", "./..."}, &jsonOut, &jsonErr)
	var s output.JSONSummary
	if err := json.Unmarshal(jsonOut.Bytes(), &s); err != nil {
		t.Fatalf("unmarshal JSON: %v\nraw=%s", err, jsonOut.String())
	}

	byLineReason := make(map[string]output.JSONResult)
	for _, r := range s.Results {
		byLineReason[r.Source] = r
	}

	// Verify 0s zero-subprocess shortcut on boundary_miss mutants!
	adultRes := byLineReason["return age >= 18"]
	if adultRes.Status != "survived" || adultRes.Reason != "boundary_miss" || adultRes.Duration != "0s" {
		t.Errorf("IsAdult expected survived/boundary_miss in 0s, got %+v", adultRes)
	}

	nanRes := byLineReason["return x > 0.0"]
	if nanRes.Status != "survived" || nanRes.Reason != "boundary_miss" || nanRes.Duration != "0s" {
		t.Errorf("CheckFloat(NaN) expected survived/boundary_miss in 0s, got %+v", nanRes)
	}

	weakOrd := byLineReason["return n >= 5"]
	if weakOrd.Status != "survived" || weakOrd.Reason != "weak_assertion" {
		t.Errorf("WeakOrder expected survived/weak_assertion, got %+v", weakOrd)
	}
	if len(weakOrd.Flips) == 0 || weakOrd.Flips[0].Test != "TestAllScenarios" || weakOrd.Flips[0].File != "lib_test.go" || weakOrd.Flips[0].Value != "5" {
		t.Errorf("WeakOrder expected flip attribution, got %+v", weakOrd.Flips)
	}

	weakEq := byLineReason[`return s == "admin"`]
	if weakEq.Status != "survived" || weakEq.Reason != "weak_assertion" {
		t.Errorf("WeakEquality expected survived/weak_assertion, got %+v", weakEq)
	}
	if len(weakEq.Flips) == 0 || weakEq.Flips[0].Test != "TestAllScenarios" || weakEq.Flips[0].File != "lib_test.go" {
		t.Errorf("WeakEquality expected flip attribution, got %+v", weakEq.Flips)
	}

	uncov := byLineReason["return n < 10"]
	if uncov.Status != "survived" || uncov.Reason != "uncovered" || uncov.Duration != "0s" {
		t.Errorf("Uncovered expected survived/uncovered in 0s, got %+v", uncov)
	}

	// Role.String() mutant must be killed without recursion!
	roleKilled := byLineReason["if r >= 100 {"]
	if roleKilled.Status != "killed" || roleKilled.Reason != "" || roleKilled.Hint != "" {
		t.Errorf("Role.String() expected killed with empty reason/hint, got %+v", roleKilled)
	}
}

func TestBoundaryDiagnostics_Go120ModuleFullRunAndNegativeZeroFloat(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/go120full\ngo 1.20\n",
		"lib.go": `package go120full

func StrictlyPositiveFloat(x float64) bool {
	return x > 0.0
}

func UncheckedMin(u uint64) bool {
	return u >= 10
}
`,
		"lib_test.go": `package go120full

import (
	"math"
	"testing"
)

func TestFloatNegativeZeroKillsBoundary(t *testing.T) {
	// -0.0 == +0.0 is true in IEEE-754! Baseline MUST record BoundaryHit=true
	// when x = -0.0 so the > to >= mutant is NOT skipped and gets killed!
	negZero := math.Copysign(0, -1)
	if StrictlyPositiveFloat(negZero) || !StrictlyPositiveFloat(1.5) {
		t.Fatal("negative zero boundary failed")
	}
	// Exercise uint64 without boundary 10 (sees 5, 20).
	if UncheckedMin(5) || !UncheckedMin(20) {
		t.Fatal("uint64 failed")
	}
}
`,
	})
	chdir(t, dir)

	var out, diag bytes.Buffer
	err := mutest.Run(context.Background(), []string{"-json", "-workers", "1", "./..."}, &out, &diag)
	if !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("expected ErrTestsFailed (1 killed, 1 boundary_miss), got err=%v\nstdout=%s\nstderr=%s", err, out.String(), diag.String())
	}
	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Total != 2 || s.Killed != 1 || s.Survived != 1 {
		t.Fatalf("expected total=2 killed=1 survived=1 under go 1.20, got %+v", s)
	}
	for _, r := range s.Results {
		if r.Source == "return x > 0.0" && r.Status != "killed" {
			t.Errorf("-0.0 == +0.0 boundary must not be skipped and must be killed, got %+v", r)
		}
		if r.Source == "return u >= 10" && (r.Reason != "boundary_miss" || !strings.Contains(r.Hint, "saw u = 5, 20")) {
			t.Errorf("uint64 boundary_miss hint mismatch: %+v", r)
		}
	}
}

// TestZeroSubprocessShortcut_OracleEquivalenceAndHelperSubprocess proves that
// the zero-subprocess baseline shortcut produces 100% identical Killed /
// Survived / TimedOut outcomes as a full-subprocess oracle (where every mutant
// spawns an isolated test binary), including when tests re-exec os.Args[0] via
// the standard Go TestHelperProcess pattern.
func TestZeroSubprocessShortcut_OracleEquivalenceAndHelperSubprocess(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/oracle\ngo 1.21\n",
		"lib.go": `package oracle

func ParentBoundary(n int) bool {
	return n >= 10
}

func ChildOnlyBoundary(code int) bool {
	return code > 0
}

func BoundaryMissInt(age int) bool {
	return age >= 18
}

func BoundaryMissNaN(x float64) bool {
	return x < 1.0
}

func WeakOrdered(n int) bool {
	return n <= 5
}

func WeakEq(s string) bool {
	return s == "token"
}

func KilledEq(s string) bool {
	return s != "forbidden"
}

func ConstBoundary() bool {
	return 1<<100 <= 1<<100
}

func NestedSideBySide(a, b, c, d int) bool {
	return (a > b) == (c < d)
}

func UnreachedOrder(n int) bool {
	return n > 99
}

func UnreachedEq(n int) bool {
	return n == 99
}
`,
		"lib_test.go": `package oracle

import (
	"math"
	"os"
	"os/exec"
	"testing"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	// Call ParentBoundary with a < b (5 < 10): must NOT erase the parent
	// process's BoundaryHit (10 == 10) in baseline.hits!
	_ = ParentBoundary(5)
	// Exercise ChildOnlyBoundary's exact boundary (0 == 0) ONLY in child!
	if ChildOnlyBoundary(0) || !ChildOnlyBoundary(1) {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestSuite(t *testing.T) {
	// 1. Parent exercises exact boundary 10 == 10 BEFORE spawning child os.Args[0].
	if !ParentBoundary(10) || ParentBoundary(9) {
		t.Fatal("ParentBoundary")
	}

	// 2. Spawn TestHelperProcess subprocess inheriting os.Environ() (MUTEST_HIT_FILE & MUTEST_ID).
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper subprocess failed: %v\n%s", err, out)
	}

	// 3. Boundary misses (must survive in both shortcut mode and full oracle).
	if !BoundaryMissInt(25) || BoundaryMissInt(12) {
		t.Fatal("BoundaryMissInt")
	}
	if BoundaryMissNaN(math.NaN()) {
		t.Fatal("BoundaryMissNaN")
	}

	// 4. Weak assertions (reached boundary / flipped equality, unasserted).
	_ = WeakOrdered(5)
	_ = WeakEq("token")

	// 5. Killed equality, constant boundary, and nested comparisons.
	if !KilledEq("ok") || KilledEq("forbidden") {
		t.Fatal("KilledEq")
	}
	if !ConstBoundary() {
		t.Fatal("ConstBoundary")
	}
	if !NestedSideBySide(5, 3, 1, 2) || NestedSideBySide(3, 3, 1, 2) || NestedSideBySide(5, 3, 2, 2) {
		t.Fatal("NestedSideBySide")
	}
}
`,
	})
	chdir(t, dir)

	eng := engine.New([]string{"./..."}, &mutator.ComparisonMutator{}, &mutator.EqualityMutator{SkipErrPropagation: true})
	points, err := eng.DiscoverAll()
	if err != nil {
		t.Fatalf("DiscoverAll: %v", err)
	}
	pkgs, err := eng.InstrumentAll(points)
	if err != nil {
		t.Fatalf("InstrumentAll: %v", err)
	}
	t.Cleanup(func() { engine.CleanupInstrumented(pkgs) })

	if err := eng.BuildTestBinaries(context.Background(), pkgs, 1); err != nil {
		t.Fatalf("BuildTestBinaries: %v", err)
	}

	runCfg := runner.Config{Workers: 1, Timeout: 15 * time.Second, AutoTimeout: true}
	if err := runner.VerifyBaseline(context.Background(), pkgs, runCfg); err != nil {
		t.Fatalf("VerifyBaseline: %v", err)
	}

	// Mode A: Fast zero-subprocess shortcut enabled.
	fastSummary := runner.RunInstrumented(context.Background(), pkgs, runCfg, nil)

	// Verify that zero-subprocess shortcut actually triggered for boundary_miss & uncovered,
	// AND did NOT falsely skip ParentBoundary or ChildOnlyBoundary!
	skippedCount := 0
	for _, r := range fastSummary.Results {
		if r.Reason == runner.ReasonBoundaryMiss || r.Reason == runner.ReasonUncovered {
			skippedCount++
			if r.Duration != 0 {
				t.Errorf("expected 0s duration on skipped mutant %s (%s), got %s", r.Point.SourceLine, r.Reason, r.Duration)
			}
		}
		if strings.Contains(r.Point.SourceLine, "n >= 10") && !r.Killed {
			t.Errorf("DETECTION REGRESSION: ParentBoundary was wiped by child TestHelperProcess and survived!")
		}
		if strings.Contains(r.Point.SourceLine, "code > 0") && !r.Killed {
			t.Errorf("DETECTION REGRESSION: ChildOnlyBoundary inside TestHelperProcess was not recorded and survived!")
		}
	}
	if skippedCount != 4 {
		t.Errorf("expected 4 mutants skipped with 0 subprocesses (2 boundary_miss + 2 uncovered), got %d", skippedCount)
	}

	// Mode B: Full-subprocess oracle (clear Reached & Baseline so EVERY mutant runs in a real subprocess).
	for _, pkg := range pkgs {
		pkg.Reached = nil
		pkg.Baseline = nil
	}
	oracleSummary := runner.RunInstrumented(context.Background(), pkgs, runCfg, nil)

	if len(fastSummary.Results) != len(oracleSummary.Results) {
		t.Fatalf("result count mismatch: fast=%d oracle=%d", len(fastSummary.Results), len(oracleSummary.Results))
	}
	for i := range fastSummary.Results {
		f := fastSummary.Results[i]
		o := oracleSummary.Results[i]
		if f.Killed != o.Killed || f.TimedOut != o.TimedOut || (f.Err != nil) != (o.Err != nil) {
			t.Errorf("mutant #%d (%s | %s) diverged from full-subprocess oracle:\n  fast:   killed=%v timeout=%v err=%v reason=%s\n  oracle: killed=%v timeout=%v err=%v",
				i+1, strings.TrimSpace(f.Point.SourceLine), f.Point.Desc,
				f.Killed, f.TimedOut, f.Err, f.Reason,
				o.Killed, o.TimedOut, o.Err)
		}
	}
}

// TestCrossPackageEnvironmentIsolation verifies that when package A's test
// invokes an instrumented test binary of package B (inheriting os.Environ()),
// MUTEST_PKG and MUTEST_HIT_PKG prevent package B from:
//  1. Polluting package A's baseline.hits (which would hide uncovered mutants), or
//  2. Activating package A's MUTEST_ID inside package B (which would fail B and
//     cause a false-positive KILLED on a surviving mutant in package A).
func TestCrossPackageEnvironmentIsolation(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"parent", "child"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/iso\ngo 1.21\n",
		"child/child.go": `package child

// MutestID 1 in child: well-tested boundary that FAILS if MUTEST_ID=1 activates in child!
func ChildStrict(n int) bool { return n > 0 }

// MutestID 2 in child: executed by child's test, which must NOT mark parent's MutestID 2 as reached!
func ChildSecond(n int) bool { return n >= 5 }
`,
		"child/child_test.go": `package child

import "testing"

func TestChild(t *testing.T) {
	if !ChildStrict(1) || ChildStrict(0) {
		t.Fatal("ChildStrict failed")
	}
	if !ChildSecond(5) || ChildSecond(4) {
		t.Fatal("ChildSecond failed")
	}
}
`,
		"parent/parent.go": `package parent

// MutestID 1 in parent: weak assertion (survives unless child falsely fails under inherited MUTEST_ID=1!).
func ParentWeak(s string) bool { return s == "noop" }

// MutestID 2 in parent: dead unreached function (must stay uncovered even though child reaches its own MutestID 2!).
func ParentDead(n int) bool { return n > 100 }
`,
		"parent/parent_test.go": `package parent

import (
	"os"
	"os/exec"
	"testing"
)

func TestParentInvokesChildBinary(t *testing.T) {
	_ = ParentWeak("noop")
	childBin := os.Getenv("TEST_CHILD_INSTRUMENTED_BIN")
	if childBin == "" {
		t.Fatal("missing TEST_CHILD_INSTRUMENTED_BIN")
	}
	cmd := exec.Command(childBin)
	cmd.Env = os.Environ() // inherits parent's MUTEST_ID / MUTEST_HIT_FILE!
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child binary failed (false positive leak!): %v\n%s", err, out)
	}
}
`,
	})
	chdir(t, dir)

	eng := engine.New([]string{"./..."}, &mutator.ComparisonMutator{}, &mutator.EqualityMutator{SkipErrPropagation: true})
	points, err := eng.DiscoverAll()
	if err != nil {
		t.Fatalf("DiscoverAll: %v", err)
	}
	pkgs, err := eng.InstrumentAll(points)
	if err != nil {
		t.Fatalf("InstrumentAll: %v", err)
	}
	t.Cleanup(func() { engine.CleanupInstrumented(pkgs) })

	if err := eng.BuildTestBinaries(context.Background(), pkgs, 2); err != nil {
		t.Fatalf("BuildTestBinaries: %v", err)
	}

	childPkg := pkgs["example.com/iso/child"]
	parentPkg := pkgs["example.com/iso/parent"]
	if childPkg == nil || parentPkg == nil {
		t.Fatalf("missing packages: %+v", pkgs)
	}
	t.Setenv("TEST_CHILD_INSTRUMENTED_BIN", childPkg.BinaryPath)

	onlyParent := map[string]*engine.InstrumentedPackage{parentPkg.ImportPath: parentPkg}
	runCfg := runner.Config{Workers: 1, Timeout: 15 * time.Second, AutoTimeout: true}
	if err := runner.VerifyBaseline(context.Background(), onlyParent, runCfg); err != nil {
		t.Fatalf("VerifyBaseline on parent: %v", err)
	}

	summary := runner.RunInstrumented(context.Background(), onlyParent, runCfg, nil)
	if summary.Total != 2 || summary.Killed != 0 || summary.Survived != 2 {
		t.Fatalf("expected parent total=2 killed=0 survived=2 (zero false positives from child!), got %+v", summary)
	}
	byFunc := make(map[string]runner.Result)
	for _, r := range summary.Results {
		if strings.Contains(r.Point.SourceLine, "ParentWeak") {
			byFunc["ParentWeak"] = r
		} else if strings.Contains(r.Point.SourceLine, "ParentDead") {
			byFunc["ParentDead"] = r
		}
	}
	if r := byFunc["ParentWeak"]; r.Reason != runner.ReasonWeakAssertion {
		t.Errorf("ParentWeak expected ReasonWeakAssertion (survived without false KILLED), got %+v", r)
	}
	if r := byFunc["ParentDead"]; r.Reason != runner.ReasonUncovered || r.Duration != 0 {
		t.Errorf("ParentDead expected ReasonUncovered in 0s (not polluted by child's baseline hits), got %+v", r)
	}
}
