package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fchimpan/mutest/engine"
	"github.com/fchimpan/mutest/mutator"
	"github.com/fchimpan/mutest/runner"
)

func TestFlipAttribution_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/fliptest\n\ngo 1.24\n",
		"order.go": `package fliptest

type Order struct {
	Discount int
	Status   string
}

func ApplyDiscount(o *Order, role string) {
	if role == "admin" {
		o.Discount = 500
	}
	o.Status = "processed"
}

func IsAdult(age int) bool {
	return age >= 18
}

func CanRetry(retries, maxRetries int) bool {
	return retries < maxRetries
}

func StrictCheck(x int) bool {
	return x == 42
}

// TestConnection is intentionally named Test* in non-test code to verify
// flip attribution does not misattribute it as a Go test function.
func TestConnection(host string) bool {
	return host == "localhost"
}

func CatchSentinel(sentinel any, f func()) (caught bool) {
	defer func() {
		if recover() == sentinel {
			caught = true
		}
	}()
	f()
	return
}
`,
		"order_test.go": `package fliptest

import "testing"

func TestProcessOrder(t *testing.T) {
	t.Run("admin", func(t *testing.T) {
		o := &Order{}
		ApplyDiscount(o, "admin")
		if o.Status != "processed" {
			t.Fatal("expected processed")
		}
	})
}

func TestIsAdultWeak(t *testing.T) {
	_ = IsAdult(18)
}

func TestCanRetryWeak(t *testing.T) {
	_ = CanRetry(3, 3)
}

func TestStrictCheckKilled(t *testing.T) {
	if !StrictCheck(42) {
		t.Fatal("expected true for 42")
	}
}

func TestClientCallsProdTestFunc(t *testing.T) {
	_ = TestConnection("localhost")
}

func TestCatchSentinelKilled(t *testing.T) {
	if !CatchSentinel("boom", func() { panic("boom") }) {
		t.Fatal("expected sentinel panic to be caught")
	}
}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(dir)
	eng := engine.New([]string{"./..."}, &mutator.ComparisonMutator{}, &mutator.EqualityMutator{SkipErrPropagation: true})
	points, err := eng.DiscoverAll()
	if err != nil {
		t.Fatalf("DiscoverAll: %v", err)
	}
	pkgs, err := eng.InstrumentAll(points)
	if err != nil {
		t.Fatalf("InstrumentAll: %v", err)
	}
	defer engine.CleanupInstrumented(pkgs)

	ctx := context.Background()
	if err := eng.BuildTestBinaries(ctx, pkgs, 1); err != nil {
		t.Fatalf("BuildTestBinaries: %v", err)
	}
	cfg := runner.Config{Workers: 1, Timeout: 30 * time.Second, AutoTimeout: true}
	if err := runner.VerifyBaseline(ctx, pkgs, cfg); err != nil {
		t.Fatalf("VerifyBaseline: %v", err)
	}

	summary := runner.RunInstrumented(ctx, pkgs, cfg, nil)
	if summary.Total != 6 {
		t.Fatalf("expected 6 mutants, got %d", summary.Total)
	}

	bySource := make(map[string]runner.Result, len(summary.Results))
	for _, r := range summary.Results {
		bySource[strings.TrimSpace(r.Point.SourceLine)] = r
	}

	// 1. Equality weak assertion inside a subtest: attributed to TestProcessOrder with true -> false.
	eqRes, ok := bySource[`if role == "admin" {`]
	if !ok {
		t.Fatalf("missing equality mutant in results: %+v", bySource)
	}
	if eqRes.Killed || eqRes.Reason != runner.ReasonWeakAssertion {
		t.Fatalf("expected weak_assertion survivor for role == admin, got %+v", eqRes)
	}
	if len(eqRes.Flips) == 0 {
		t.Fatalf("expected flip records for role == admin, got none")
	}
	if f := eqRes.Flips[0]; f.Test != "TestProcessOrder" || filepath.Base(f.File) != "order_test.go" || f.Line <= 0 || !f.Original || f.Mutated {
		t.Errorf("unexpected equality flip record: %+v", f)
	}
	if !strings.Contains(eqRes.Hint, "flipped in TestProcessOrder (order_test.go:") || !strings.Contains(eqRes.Hint, "true -> false") {
		t.Errorf("unexpected equality hint: %q", eqRes.Hint)
	}

	// 2. Ordered literal weak assertion: attributed to TestIsAdultWeak with value "18".
	ordLit, ok := bySource[`return age >= 18`]
	if !ok {
		t.Fatalf("missing age >= 18 mutant")
	}
	if ordLit.Killed || ordLit.Reason != runner.ReasonWeakAssertion {
		t.Fatalf("expected weak_assertion survivor for age >= 18, got %+v", ordLit)
	}
	if len(ordLit.Flips) == 0 || ordLit.Flips[0].Test != "TestIsAdultWeak" || ordLit.Flips[0].Value != "18" || !ordLit.Flips[0].Original {
		t.Errorf("unexpected age >= 18 flips: %+v", ordLit.Flips)
	}
	if !strings.Contains(ordLit.Hint, "boundary age == 18 was hit in TestIsAdultWeak (order_test.go:") {
		t.Errorf("unexpected age >= 18 hint: %q", ordLit.Hint)
	}

	// 3. Ordered variable RHS weak assertion: attributed to TestCanRetryWeak with shared value "(3)".
	ordVar, ok := bySource[`return retries < maxRetries`]
	if !ok {
		t.Fatalf("missing retries < maxRetries mutant")
	}
	if ordVar.Killed || ordVar.Reason != runner.ReasonWeakAssertion {
		t.Fatalf("expected weak_assertion survivor for retries < maxRetries, got %+v", ordVar)
	}
	if len(ordVar.Flips) == 0 || ordVar.Flips[0].Test != "TestCanRetryWeak" || ordVar.Flips[0].Value != "3" || ordVar.Flips[0].Original {
		t.Errorf("unexpected retries < maxRetries flips: %+v", ordVar.Flips)
	}
	if !strings.Contains(ordVar.Hint, "boundary retries == maxRetries (3) was hit in TestCanRetryWeak (order_test.go:") || !strings.Contains(ordVar.Hint, "false -> true") {
		t.Errorf("unexpected retries < maxRetries hint: %q", ordVar.Hint)
	}

	// 4. Killed mutant must not attach flips.
	killedRes, ok := bySource[`return x == 42`]
	if !ok {
		t.Fatalf("missing x == 42 mutant")
	}
	if !killedRes.Killed {
		t.Fatalf("expected x == 42 to be killed, got %+v", killedRes)
	}
	if len(killedRes.Flips) != 0 {
		t.Errorf("expected no flips on killed mutant, got %+v", killedRes.Flips)
	}

	// 5. Production function named Test* in non-test file must not be misattributed as the test.
	prodTestRes, ok := bySource[`return host == "localhost"`]
	if !ok {
		t.Fatalf("missing host == localhost mutant")
	}
	if prodTestRes.Killed || prodTestRes.Reason != runner.ReasonWeakAssertion {
		t.Fatalf("expected weak_assertion survivor for host == localhost, got %+v", prodTestRes)
	}
	if len(prodTestRes.Flips) == 0 || prodTestRes.Flips[0].Test != "TestClientCallsProdTestFunc" || filepath.Base(prodTestRes.Flips[0].File) != "order_test.go" {
		t.Errorf("expected attribution to TestClientCallsProdTestFunc (not TestConnection), got %+v", prodTestRes.Flips)
	}

	// 6. recover() == sentinel must still recover panics in deferred frame and be killed.
	recoverRes, ok := bySource[`if recover() == sentinel {`]
	if !ok {
		t.Fatalf("missing recover() == sentinel mutant")
	}
	if !recoverRes.Killed {
		t.Fatalf("expected recover() == sentinel mutant to be killed, got %+v", recoverRes)
	}
}
