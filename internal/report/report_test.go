package report

import (
	"bytes"
	"errors"
	"github.com/fchimpan/offby/internal/linter"
	"go/token"
	"testing"
	"time"
)

func TestWriteLintDiagnostics_AllPassedEmitsNothing(t *testing.T) {
	var out, errBuf bytes.Buffer
	summary := &linter.Summary{
		Total:    3,
		Passed:   2,
		TimedOut: 1,
		Gaps:     0,
		Duration: 420 * time.Millisecond,
		Results: []linter.Result{
			{Point: linter.CheckPoint{File: "/base/a.go", Line: 1, Column: 1, Desc: "> to >="}, Passed: true},
			{Point: linter.CheckPoint{File: "/base/a.go", Line: 2, Column: 1, Desc: "== to !="}, Passed: true},
			{Point: linter.CheckPoint{File: "/base/a.go", Line: 3, Column: 1, Desc: "< to <="}, TimedOut: true},
		},
	}

	rpc := NewRelPathCache("/base")
	WriteLintDiagnostics(&out, summary, rpc)
	WriteLintSummaryLine(&errBuf, summary)

	if out.Len() != 0 {
		t.Errorf("expected empty stdout when all checks pass, got: %q", out.String())
	}
	wantSummary := "offby: 3 checks passed (0 gaps) in 420ms\n"
	if errBuf.String() != wantSummary {
		t.Errorf("summary = %q, want %q", errBuf.String(), wantSummary)
	}
}

func TestWriteLintDiagnostics_GapsErrorsAndCanceled(t *testing.T) {
	var out, errBuf bytes.Buffer
	summary := &linter.Summary{
		Total:    5,
		Passed:   1,
		Gaps:     2,
		Errors:   1,
		Canceled: 1,
		Duration: 633 * time.Millisecond,
		Results: []linter.Result{
			{
				Point:  linter.CheckPoint{File: "/base/age.go", Line: 5, Column: 12, Desc: ">= to >"},
				Reason: linter.ReasonBoundaryMiss,
				Hint:   "boundary age == 18 was never tested (saw age = 10, 25)",
			},
			{
				Point:  linter.CheckPoint{File: "/base/auth.go", Line: 18, Column: 7, Desc: "== to !="},
				Reason: linter.ReasonWeakAssertion,
				Hint:   "flipped in TestCheckAccess (auth_test.go:24, true -> false)",
			},
			{
				Point:  linter.CheckPoint{File: "/base/ok.go", Line: 10, Column: 3, Desc: "> to >="},
				Passed: true,
			},
			{
				Point: linter.CheckPoint{File: "/base/err.go", Line: 8, Column: 4, Desc: "< to <="},
				Err:   errors.New("exec failed"),
			},
			{
				Point:    linter.CheckPoint{File: "/base/cancel.go", Line: 9, Column: 4, Desc: "< to <="},
				Canceled: true,
			},
		},
	}

	rpc := NewRelPathCache("/base")
	WriteLintDiagnostics(&out, summary, rpc)
	WriteLintSummaryLine(&errBuf, summary)

	wantOut := "" +
		"age.go:5:12: [boundary-miss] >= to > not caught: boundary age == 18 was never tested (saw age = 10, 25)\n" +
		"auth.go:18:7: [weak-assertion] == to != not caught: flipped in TestCheckAccess (auth_test.go:24, true -> false)\n" +
		"err.go:8:4: [error] < to <= check failed: exec failed\n"
	if out.String() != wantOut {
		t.Errorf("diagnostics:\ngot:\n%s\nwant:\n%s", out.String(), wantOut)
	}

	wantSummary := "offby: 5 checks (1 passed, 2 gaps, 1 errors, 1 canceled, 33.3% verified) in 633ms\n"
	if errBuf.String() != wantSummary {
		t.Errorf("summary = %q, want %q", errBuf.String(), wantSummary)
	}
}

func TestRuleIDAndRuleID(t *testing.T) {
	cases := []struct {
		reason linter.GapReason
		want   string
	}{
		{linter.ReasonBoundaryMiss, "boundary-miss"},
		{linter.ReasonWeakAssertion, "weak-assertion"},
		{linter.ReasonUncovered, "uncovered"},
		{linter.ReasonNoTests, "no-tests"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := RuleID(tc.reason); got != tc.want {
			t.Errorf("RuleID(%q) = %q, want %q", tc.reason, got, tc.want)
		}
		if got := RuleID(tc.reason); got != tc.want {
			t.Errorf("RuleID(%q) = %q, want %q", tc.reason, got, tc.want)
		}
	}
}

func TestRoundedVerifiedRate(t *testing.T) {
	tests := []struct {
		name    string
		summary *linter.Summary
		want    float64
	}{
		{"exact percentage is unaffected", &linter.Summary{Total: 4, Passed: 3}, 75.0},
		{"79.96 rounds up to 80.0", &linter.Summary{Total: 2500, Passed: 1999}, 80.0},
		{"79.94 rounds down to 79.9", &linter.Summary{Total: 5000, Passed: 3997}, 79.9},
		{"all survived is 0.0", &linter.Summary{Total: 3, Gaps: 3}, 0.0},
		{"empty summary is 0.0", &linter.Summary{}, 0.0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RoundedVerifiedRate(tt.summary); got != tt.want {
				t.Errorf("RoundedVerifiedRate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCalcVerifiedRate(t *testing.T) {
	tests := []struct {
		name    string
		summary *linter.Summary
		want    float64
	}{
		{"all killed", &linter.Summary{Total: 3, Passed: 3}, 100.0},
		{"none killed", &linter.Summary{Total: 3, Gaps: 3}, 0.0},
		{"with errors", &linter.Summary{Total: 5, Passed: 2, Gaps: 1, Errors: 2}, float64(2) / float64(3) * 100},
		{"all errors", &linter.Summary{Total: 2, Errors: 2}, 0.0},
		{"empty", &linter.Summary{}, 0.0},
		{"with timeout", &linter.Summary{Total: 5, Passed: 2, TimedOut: 1, Gaps: 2}, float64(3) / float64(5) * 100},
		{"timeout and errors", &linter.Summary{Total: 6, Passed: 2, TimedOut: 1, Gaps: 1, Errors: 2}, float64(3) / float64(4) * 100},
		{"all timeout", &linter.Summary{Total: 3, TimedOut: 3}, 100.0},
		{"with canceled", &linter.Summary{Total: 5, Passed: 2, Canceled: 1, Gaps: 2}, float64(2) / float64(4) * 100},
		{"canceled and errors", &linter.Summary{Total: 6, Passed: 2, Canceled: 1, Errors: 1, Gaps: 2}, float64(2) / float64(4) * 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalcVerifiedRate(tt.summary)
			if got != tt.want {
				t.Errorf("CalcVerifiedRate() = %f, want %f", got, tt.want)
			}
		})
	}
}

func TestFormatSourceSnippetAndVerboseCheck(t *testing.T) {
	if code, caret := FormatSourceSnippet("   \t  ", 1, 1); code != "" || caret != "" {
		t.Errorf("blank line: got (%q, %q), want empty", code, caret)
	}
	if code, caret := FormatSourceSnippet("\treturn a > b", 1, 1); code != "return a > b" || caret != "" {
		t.Errorf("leading-col out of range: got (%q, %q)", code, caret)
	}
	if code, caret := FormatSourceSnippet("x>", 3, 1); code != "x>" || caret != "" {
		t.Errorf("exact past-end col=3: got (%q, %q)", code, caret)
	}
	if code, caret := FormatSourceSnippet("\treturn a > b", 99, 1); code != "return a > b" || caret != "" {
		t.Errorf("trailing-col out of range: got (%q, %q)", code, caret)
	}
	if code, caret := FormatSourceSnippet("x>", 2, 1); code != "x>" || caret != " ^" {
		t.Errorf("last-byte column: got (%q, %q)", code, caret)
	}
	if code, caret := FormatSourceSnippet("\t>b", 2, 1); code != ">b" || caret != "^" {
		t.Errorf("first-byte column: got (%q, %q)", code, caret)
	}
	if code, caret := FormatSourceSnippet("\tif \"年齢\"\t== s {", len("\tif \"年齢\"\t")+1, 2); code != "if \"年齢\"    == s {" || caret != "           ^^" {
		t.Errorf("internal tab + UTF-8 alignment: got (%q, %q)", code, caret)
	}

	var buf bytes.Buffer
	WriteVerboseCheck(&buf, linter.Result{
		Point: linter.CheckPoint{
			File:       "/base/age.go",
			Line:       4,
			Column:     13,
			Original:   token.GEQ,
			Desc:       ">= to >",
			SourceLine: "\treturn age >= 18",
		},
		Reason: linter.ReasonBoundaryMiss,
		Hint:   "boundary age == 18 was never tested (saw age = 10, 25)",
	}, NewRelPathCache("/base"))

	want := "" +
		"FAIL age.go:4:13: [boundary-miss] >= to > (0.00s)\n" +
		"        return age >= 18\n" +
		"                   ^^\n" +
		"        Hint: boundary age == 18 was never tested (saw age = 10, 25)\n"
	if buf.String() != want {
		t.Errorf("WriteVerboseCheck:\ngot:\n%s\nwant:\n%s", buf.String(), want)
	}
}
