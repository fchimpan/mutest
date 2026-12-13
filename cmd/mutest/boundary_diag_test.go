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

	mutest "github.com/fchimpan/mutest/cmd/mutest"
	"github.com/fchimpan/mutest/output"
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
		"Hint: boundary n == 5 was executed, but all tests still passed",
		"Hint: comparison result flipped at runtime, but all tests still passed",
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

	weakEq := byLineReason[`return s == "admin"`]
	if weakEq.Status != "survived" || weakEq.Reason != "weak_assertion" {
		t.Errorf("WeakEquality expected survived/weak_assertion, got %+v", weakEq)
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
