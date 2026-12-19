package mutest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	mutest "github.com/fchimpan/mutest/cmd/mutest"
	"github.com/fchimpan/mutest/output"
)

// TestInfiniteLoopDetection_FastAbortAndNoFalsePositives verifies that:
//  1. Ordered infinite loops (`for n > 0` -> `for n >= 0`) terminate in << 1s even with -timeout 10s.
//  2. Equality infinite loops (`for err == nil` / `if done != 0 { break }`) terminate in << 1s.
//  3. Indirect downstream infinite loops (active mutant outside the loop sets step = 0) terminate in << 1s.
//  4. Finite slow-fallback paths (200k-element slice scan taking ~1ms) do NOT falsely trigger Timeout
//     and remain accurately classified as SURVIVED [weak_assertion].
func TestInfiniteLoopDetection_FastAbortAndNoFalsePositives(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/loopdet\ngo 1.21\n",
		"lib.go": `package loopdet

// OrderedLoop: mutating the outer n > 0 to n >= 0 leaves n stuck at 0 forever.
func OrderedLoop(n int) int {
	steps := 0
	for n > 0 {
		if n > 0 {
			n--
			steps++
		}
	}
	return steps
}

// EqualityLoop: mutating n == 0 to n != 0 prevents breaking when n reaches 0,
// while n > 0 stops decrementing n so n stays 0 forever.
func EqualityLoop(n int) int {
	steps := 0
	for {
		if n == 0 {
			break
		}
		if n > 0 {
			n--
			steps++
		}
	}
	return steps
}

// IndirectLoop: active mutant runs ONCE outside the loop; flipping normal == true
// sets step = 0 and makes the downstream loop spin infinitely on an inactive site.
func IndirectLoop(normal bool) int {
	step := 1
	if normal == false {
		step = 0
	}
	count := 0
	for pos := 0; pos < 10; pos += step {
		count++
	}
	return count
}

// FiniteSlowFallback: baseline breaks early at i == 10 (1 call to fastStop == true);
// mutating fastStop == true disables the early exit and scans 200,000 zeros in ~1ms,
// returning the exact same result (0). Must NOT falsely trigger infinite-loop detection!
func FiniteSlowFallback(data []int, fastStop bool) int {
	nonZero := 0
	for i := 0; i < len(data); i++ {
		if i == 10 && fastStop == true {
			break
		}
		if data[i] != 0 {
			nonZero++
		}
	}
	return nonZero
}
`,
		"lib_test.go": `package loopdet

import "testing"

func TestLoops(t *testing.T) {
	if OrderedLoop(3) != 3 {
		t.Fatal("OrderedLoop")
	}
	if EqualityLoop(0) != 0 {
		t.Fatal("EqualityLoop")
	}
	if IndirectLoop(true) != 10 {
		t.Fatal("IndirectLoop")
	}
	zeros := make([]int, 200000)
	if FiniteSlowFallback(zeros, true) != 0 {
		t.Fatal("FiniteSlowFallback")
	}
}
`,
	})
	chdir(t, dir)

	// Explicitly pass a long 10s timeout: if any of the 3 infinite loops waited
	// for the wall-clock timeout, this test would take >= 30s and exceed ctx!
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	start := time.Now()
	var out, diag bytes.Buffer
	err := mutest.Run(ctx, []string{"-json", "-workers", "1", "-timeout", "10s", "./..."}, &out, &diag)
	elapsed := time.Since(start)
	if err != nil && !errors.Is(err, mutest.ErrTestsFailed) {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, diag.String())
	}

	var s output.JSONSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("unmarshal JSON: %v\nraw=%s", err, out.String())
	}

	// All 3 infinite loops (OrderedLoop, EqualityLoop, IndirectLoop) must finish
	// well under the 10s timeout!
	if elapsed > 6*time.Second {
		t.Errorf("expected runtime infinite-loop detector to abort loops quickly (<< 10s each), took %s", elapsed)
	}

	bySource := make(map[string]output.JSONResult)
	for _, r := range s.Results {
		bySource[strings.TrimSpace(r.Source)+"|"+r.Desc] = r
	}

	for _, key := range []string{
		"for n > 0 {|> to >=",
		"if n == 0 {|== to !=",
		"if normal == false {|== to !=",
	} {
		r, ok := bySource[key]
		if !ok {
			t.Fatalf("missing expected mutant %q in results: %+v", key, s.Results)
		}
		if r.Status != "timeout" {
			t.Errorf("mutant %q: expected status=timeout (fast loop abort), got %+v", key, r)
		}
	}

	// Crucial false-positive guard: FiniteSlowFallback's `fastStop == true` scans 200k elements
	// (~1ms) and returns the same result; it MUST survive, never falsely timeout!
	slowKey := "if i == 10 && fastStop == true {|== to !="
	slowRes, ok := bySource[slowKey]
	if !ok {
		t.Fatalf("missing FiniteSlowFallback mutant %q", slowKey)
	}
	if slowRes.Status != "survived" || slowRes.Reason != "weak_assertion" {
		t.Errorf("FALSE POSITIVE: FiniteSlowFallback must survive as weak_assertion, got %+v", slowRes)
	}
}
