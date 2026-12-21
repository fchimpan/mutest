package report

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/fchimpan/offby/internal/linter"
)

// WriteGitHubAnnotations emits GitHub Actions workflow commands (`::error` or
// `::warning`) for each test gap or execution error.
func WriteGitHubAnnotations(w io.Writer, s *linter.Summary, rpc *RelPathCache, threshold float64) {
	gapLevel := "error"
	if threshold > 0 && s.Errors == 0 && CalcVerifiedRate(s) >= threshold {
		gapLevel = "warning"
	}
	for _, r := range s.Results {
		if r.Canceled || r.Passed || r.TimedOut {
			continue
		}
		file := toSlash(rpc.Get(r.Point.File))
		level := gapLevel
		title := "offby"
		var msg string
		if r.Err != nil {
			level = "error"
			title = "offby [error]"
			msg = fmt.Sprintf("%s check failed: %v", r.Point.Desc, r.Err)
		} else {
			if rule := RuleID(r.Reason); rule != "" {
				title = "offby [" + rule + "]"
			}
			msg = r.Point.Desc + " not caught"
			if r.Hint != "" {
				msg += ": " + r.Hint
			}
		}
		writeGitHubCommand(w, level, file, r.Point.Line, r.Point.Column, title, msg)
	}
}

// WriteGitHubCoverageAnnotations emits `::warning` workflow commands for missed
// boundaries during `-cover -format github`.
func WriteGitHubCoverageAnnotations(w io.Writer, s *linter.CoverageSummary, rpc *RelPathCache) {
	for _, res := range s.Results {
		if res.Boundary == nil || res.Boundary.Status == "covered" {
			continue
		}
		p := res.Point
		rule := CoverageRuleID(res.Boundary.Status)
		title := "offby [" + rule + "]"
		msg := rule
		if res.Boundary.Hint != "" {
			msg = res.Boundary.Hint
		}
		writeGitHubCommand(w, "warning", toSlash(rpc.Get(p.File)), p.Line, p.Column, title, msg)
	}
}

// AppendGitHubStepSummary appends a Markdown summary table to summaryPath when non-empty.
func AppendGitHubStepSummary(summaryPath string, s *linter.Summary, rpc *RelPathCache) error {
	if summaryPath == "" {
		return nil
	}
	f, err := os.OpenFile(summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	return WriteGitHubStepSummary(f, s, rpc)
}

// WriteGitHubStepSummary renders the Markdown summary for `$GITHUB_STEP_SUMMARY`.
func WriteGitHubStepSummary(w io.Writer, s *linter.Summary, rpc *RelPathCache) error {
	var b strings.Builder
	b.WriteString("### offby — Test Linter & Boundary Report\n\n")
	if s.Total == 0 {
		b.WriteString("No eligible boundary or equality checks found.\n")
		_, err := io.WriteString(w, b.String())
		return err
	}

	passed := s.Passed + s.TimedOut
	fmt.Fprintf(&b, "**Verified:** %d/%d (%.1f%%) · **Gaps:** %d", passed, s.Total, CalcVerifiedRate(s), s.Gaps)
	if s.Errors > 0 {
		fmt.Fprintf(&b, " · **Errors:** %d", s.Errors)
	}
	fmt.Fprintf(&b, " · **Duration:** %s\n\n", s.Duration.Round(time.Millisecond))

	var gaps []linter.Result
	for _, r := range s.Results {
		if !r.Canceled && !r.Passed && !r.TimedOut {
			gaps = append(gaps, r)
		}
	}
	if len(gaps) == 0 {
		fmt.Fprintf(&b, "All %d boundary and equality checks passed.\n", s.Total)
		_, err := io.WriteString(w, b.String())
		return err
	}

	b.WriteString("| Location | Rule | Check | Diagnostic |\n")
	b.WriteString("|---|---|---|---|\n")
	for _, r := range gaps {
		loc := fmt.Sprintf("`%s:%d:%d`", escapeMD(toSlash(rpc.Get(r.Point.File))), r.Point.Line, r.Point.Column)
		rule := RuleID(r.Reason)
		if r.Err != nil {
			rule = "error"
		}
		ruleCell := ""
		if rule != "" {
			ruleCell = "`" + rule + "`"
		}
		check := "`" + escapeMD(r.Point.Desc) + "`"
		diag := r.Hint
		if r.Err != nil {
			diag = r.Err.Error()
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", loc, ruleCell, check, escapeMD(diag))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// AppendGitHubCoverageStepSummary appends a Markdown boundary coverage summary
// to summaryPath when non-empty.
func AppendGitHubCoverageStepSummary(summaryPath string, s *linter.CoverageSummary, rpc *RelPathCache) error {
	if summaryPath == "" {
		return nil
	}
	f, err := os.OpenFile(summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	var b strings.Builder
	b.WriteString("### offby — Boundary Coverage\n\n")
	if s.Total == 0 {
		b.WriteString("Boundary coverage: **n/a** (0/0)\n")
		_, err := io.WriteString(f, b.String())
		return err
	}
	fmt.Fprintf(&b, "**Boundary coverage:** %.1f%% (%d/%d)\n\n",
		100*float64(s.Covered)/float64(s.Total), s.Covered, s.Total)

	var misses []linter.CoverageResult
	for _, r := range s.Results {
		if r.Boundary != nil && r.Boundary.Status != "covered" {
			misses = append(misses, r)
		}
	}
	if len(misses) > 0 {
		b.WriteString("| Location | Rule | Diagnostic |\n")
		b.WriteString("|---|---|---|\n")
		for _, r := range misses {
			p := r.Point
			loc := fmt.Sprintf("`%s:%d:%d`", escapeMD(toSlash(rpc.Get(p.File))), p.Line, p.Column)
			rule := "`" + CoverageRuleID(r.Boundary.Status) + "`"
			fmt.Fprintf(&b, "| %s | %s | %s |\n", loc, rule, escapeMD(r.Boundary.Hint))
		}
	}
	_, err = io.WriteString(f, b.String())
	return err
}

func writeGitHubCommand(w io.Writer, level, file string, line, col int, title, msg string) {
	fmt.Fprintf(w, "::%s file=%s,line=%d,col=%d,title=%s::%s\n",
		level, escapeGHProp(file), line, col, escapeGHProp(title), escapeGHData(msg))
}

func escapeGHProp(s string) string {
	r := strings.NewReplacer(
		"%", "%25",
		"\r", "%0D",
		"\n", "%0A",
		":", "%3A",
		",", "%2C",
	)
	return r.Replace(s)
}

func escapeGHData(s string) string {
	r := strings.NewReplacer(
		"%", "%25",
		"\r", "%0D",
		"\n", "%0A",
	)
	return r.Replace(s)
}

func escapeMD(s string) string {
	r := strings.NewReplacer(
		"|", `\|`,
		"\r", "",
		"\n", " ",
	)
	return r.Replace(s)
}

func toSlash(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}
