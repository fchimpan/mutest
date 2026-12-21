package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/fchimpan/offby/internal/linter"
	"testing"
	"time"
)

func TestWriteJSONSummary(t *testing.T) {
	var buf bytes.Buffer
	summary := &linter.Summary{
		Total:    4,
		Passed:   3,
		Gaps:     1,
		Errors:   0,
		Duration: 1234 * time.Millisecond,
	}

	WriteJSONSummary(&buf, summary, NewRelPathCache("/base"), true)

	var js JSONSummary
	if err := json.Unmarshal(buf.Bytes(), &js); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if js.Total != 4 {
		t.Errorf("expected total 4, got %d", js.Total)
	}
	if js.VerifiedRate != 75.0 {
		t.Errorf("expected kill rate 75.0, got %f", js.VerifiedRate)
	}
	if js.Duration != "1.234s" {
		t.Errorf("expected duration '1.234s', got %s", js.Duration)
	}
}

func TestToJSONResult(t *testing.T) {
	rpc := NewRelPathCache("/work")

	t.Run("killed", func(t *testing.T) {
		r := linter.Result{
			Point:    linter.CheckPoint{File: "/work/foo.go", Package: "foo", Line: 10, Column: 5},
			Passed:   true,
			Duration: 123 * time.Millisecond,
		}
		jr := ToJSONResult(r, rpc)
		if jr.Status != "passed" {
			t.Errorf("expected status killed, got %s", jr.Status)
		}
		if jr.File != "foo.go" {
			t.Errorf("expected relative path foo.go, got %s", jr.File)
		}
		if jr.Error != "" {
			t.Error("killed result should have no error")
		}
	})

	t.Run("survived", func(t *testing.T) {
		r := linter.Result{
			Point:    linter.CheckPoint{File: "/work/bar.go"},
			Passed:   false,
			Duration: 50 * time.Millisecond,
			Reason:   linter.ReasonBoundaryMiss,
			Hint:     "boundary age == 18 was never tested (saw age = 10, 25)",
		}
		jr := ToJSONResult(r, rpc)
		if jr.Status != "gap" {
			t.Errorf("expected status survived, got %s", jr.Status)
		}
		if jr.Rule != "boundary-miss" || jr.Hint == "" {
			t.Errorf("expected reason and hint on survived JSONResult, got %+v", jr)
		}
	})

	t.Run("error", func(t *testing.T) {
		r := linter.Result{
			Point:    linter.CheckPoint{File: "/work/baz.go"},
			Err:      fmt.Errorf("prepare failed"),
			Duration: 1 * time.Millisecond,
		}
		jr := ToJSONResult(r, rpc)
		if jr.Status != "error" {
			t.Errorf("expected status error, got %s", jr.Status)
		}
		if jr.Error != "prepare failed" {
			t.Errorf("expected error message, got %s", jr.Error)
		}
	})

	t.Run("timed_out", func(t *testing.T) {
		r := linter.Result{
			Point:    linter.CheckPoint{File: "/work/timeout.go"},
			Passed:   false,
			TimedOut: true,
			Duration: 30 * time.Second,
		}
		jr := ToJSONResult(r, rpc)
		if jr.Status != "timeout" {
			t.Errorf("expected status timeout, got %s", jr.Status)
		}
		if !jr.TimedOut {
			t.Error("expected timed_out to be true")
		}
	})

	t.Run("canceled", func(t *testing.T) {
		r := linter.Result{
			Point:    linter.CheckPoint{File: "/work/canceled.go"},
			Canceled: true,
			Duration: 2 * time.Millisecond,
		}
		jr := ToJSONResult(r, rpc)
		if jr.Status != "canceled" {
			t.Errorf("expected status canceled, got %s", jr.Status)
		}
		if !jr.Canceled {
			t.Error("expected canceled to be true")
		}
	})
}

func TestWriteJSONSummary_Canceled(t *testing.T) {
	var buf bytes.Buffer
	summary := &linter.Summary{
		Total:    3,
		Passed:   1,
		Canceled: 2,
		Duration: time.Second,
	}

	WriteJSONSummary(&buf, summary, NewRelPathCache("/base"), true)

	var js JSONSummary
	if err := json.Unmarshal(buf.Bytes(), &js); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if js.Canceled != 2 {
		t.Errorf("expected canceled 2, got %d", js.Canceled)
	}
}

func TestJSONResultBoundary(t *testing.T) {
	rpc := NewRelPathCache("/work")
	result := linter.Result{Boundary: &linter.Boundary{Status: "boundary_miss", Hint: "hint", LHS: "x", RHS: "y", Less: &linter.OperandPair{LHS: "1", RHS: "2"}}}
	b, err := json.Marshal(ToJSONResult(result, rpc))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	boundary, ok := decoded["boundary"].(map[string]any)
	if !ok || boundary["status"] != "boundary_miss" || boundary["hint"] != "hint" {
		t.Fatalf("boundary: %s", b)
	}
	less, ok := boundary["less"].(map[string]any)
	if !ok || less["lhs"] != "1" || less["rhs"] != "2" {
		t.Fatalf("sample: %s", b)
	}
	b, err = json.Marshal(ToJSONResult(linter.Result{}, rpc))
	if err != nil {
		t.Fatal(err)
	}
	decoded = nil
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["boundary"]; ok {
		t.Fatalf("unexpected boundary: %s", b)
	}
}

func TestJSONResultFlips(t *testing.T) {
	rpc := NewRelPathCache("/work")
	result := linter.Result{
		Point:  linter.CheckPoint{File: "/work/order.go"},
		Reason: linter.ReasonWeakAssertion,
		Hint:   "flipped in TestProcessOrder (order_test.go:12, true -> false), yet all tests still passed (missing assertion or equivalent condition)",
		Flips: []linter.Flip{
			{Test: "TestProcessOrder", File: "/work/order_test.go", Line: 12, Original: true, Flipped: false},
		},
	}
	b, err := json.Marshal(ToJSONResult(result, rpc))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	flips, ok := decoded["flips"].([]any)
	if !ok || len(flips) != 1 {
		t.Fatalf("flips: %s", b)
	}
	first, ok := flips[0].(map[string]any)
	if !ok || first["test"] != "TestProcessOrder" || first["file"] != "order_test.go" || first["line"] != float64(12) || first["original"] != true || first["flipped"] != false {
		t.Fatalf("unexpected flip entry: %s", b)
	}

	// Killed result must omit flips even if populated.
	killed := result
	killed.Passed = true
	b, err = json.Marshal(ToJSONResult(killed, rpc))
	if err != nil {
		t.Fatal(err)
	}
	decoded = nil
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["flips"]; ok {
		t.Fatalf("killed result should omit flips: %s", b)
	}
}
