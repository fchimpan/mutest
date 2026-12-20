package engine

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseFlipRecords(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got := ParseFlipRecords(nil); got != nil {
			t.Errorf("expected nil, got %+v", got)
		}
	})

	t.Run("parses_and_deduplicates", func(t *testing.T) {
		raw := strings.Join([]string{
			"TestProcessOrder\t/repo/order_test.go\t12\t1\t",
			"TestProcessOrder\t/repo/order_test.go\t12\t1\t", // duplicate
			"TestRetry\t/repo/retry_test.go\t22\t0\t3",
			"malformed line without tabs",
			"TestBadLine\t/repo/a_test.go\tnotanint\t1\t",
			"TestBadOrig\t/repo/a_test.go\t5\t2\t",
			"\t\t0\t0\t18", // anonymous caller
		}, "\n") + "\n"

		got := ParseFlipRecords([]byte(raw))
		if len(got) != 3 {
			t.Fatalf("expected 3 records, got %d: %+v", len(got), got)
		}

		if got[0] != (FlipRecord{
			Test: "TestProcessOrder", File: "/repo/order_test.go", Line: 12,
			Original: true, Mutated: false, Value: "",
		}) {
			t.Errorf("record[0] = %+v", got[0])
		}
		if got[1] != (FlipRecord{
			Test: "TestRetry", File: "/repo/retry_test.go", Line: 22,
			Original: false, Mutated: true, Value: "3",
		}) {
			t.Errorf("record[1] = %+v", got[1])
		}
		if got[2] != (FlipRecord{
			Test: "", File: "", Line: 0,
			Original: false, Mutated: true, Value: "18",
		}) {
			t.Errorf("record[2] = %+v", got[2])
		}
	})

	t.Run("caps_at_max", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= MaxFlipRecords+5; i++ {
			fmt.Fprintf(&sb, "Test%d\t/repo/a_test.go\t%d\t1\t\n", i, i)
		}
		got := ParseFlipRecords([]byte(sb.String()))
		if len(got) != MaxFlipRecords {
			t.Fatalf("expected %d records, got %d", MaxFlipRecords, len(got))
		}
		if got[0].Test != "Test1" || got[MaxFlipRecords-1].Test != fmt.Sprintf("Test%d", MaxFlipRecords) {
			t.Errorf("unexpected order/cap: first=%+v last=%+v", got[0], got[len(got)-1])
		}
	})
}
