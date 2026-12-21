package report

import (
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/fchimpan/offby/internal/linter"
)

// JSONCheckPoint is the JSON wire format for a discovered check point.
type JSONCheckPoint struct {
	File        string `json:"file"`
	Package     string `json:"package"`
	Line        int    `json:"line"`
	Column      int    `json:"column"`
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
	Desc        string `json:"desc"`
	Source      string `json:"source,omitempty"`
}

// JSONResult is the JSON wire format for a single check verification result.
type JSONResult struct {
	Status      string           `json:"status"`
	Rule        string           `json:"rule,omitempty"`
	Hint        string           `json:"hint,omitempty"`
	File        string           `json:"file"`
	Package     string           `json:"package"`
	Line        int              `json:"line"`
	Column      int              `json:"column"`
	Original    string           `json:"original"`
	Replacement string           `json:"replacement"`
	Desc        string           `json:"desc"`
	Source      string           `json:"source,omitempty"`
	Duration    string           `json:"duration"`
	TimedOut    bool             `json:"timed_out,omitempty"`
	Canceled    bool             `json:"canceled,omitempty"`
	Error       string           `json:"error,omitempty"`
	Boundary    *linter.Boundary `json:"boundary,omitempty"`
	Flips       []linter.Flip    `json:"flips,omitempty"`
}

// JSONSummary is the JSON wire format for the aggregate run summary.
type JSONSummary struct {
	Total        int          `json:"total"`
	Passed       int          `json:"passed"`
	TimedOut     int          `json:"timed_out"`
	Gaps         int          `json:"gaps"`
	Errors       int          `json:"errors"`
	Canceled     int          `json:"canceled"`
	VerifiedRate float64      `json:"verified_rate"`
	Duration     string       `json:"duration"`
	Results      []JSONResult `json:"results"`
}

// ToJSONResult converts a linter.Result into the JSON wire format.
func ToJSONResult(r linter.Result, rpc *RelPathCache) JSONResult {
	status := "gap"
	if r.Canceled {
		status = "canceled"
	} else if r.Err != nil {
		status = "error"
	} else if r.TimedOut {
		status = "timeout"
	} else if r.Passed {
		status = "passed"
	}
	jr := JSONResult{
		Boundary:    r.Boundary,
		Status:      status,
		File:        rpc.Get(r.Point.File),
		Package:     r.Point.Package,
		Line:        r.Point.Line,
		Column:      r.Point.Column,
		Original:    r.Point.Original.String(),
		Replacement: r.Point.Replacement.String(),
		Desc:        r.Point.Desc,
		Source:      strings.TrimSpace(r.Point.SourceLine),
		Duration:    r.Duration.Round(time.Millisecond).String(),
		TimedOut:    r.TimedOut,
		Canceled:    r.Canceled,
	}
	if r.Err != nil {
		jr.Error = r.Err.Error()
	} else if status == "gap" {
		jr.Rule = RuleID(r.Reason)
		jr.Hint = r.Hint
		for _, f := range r.Flips {
			if f.File != "" {
				f.File = rpc.Get(f.File)
			}
			jr.Flips = append(jr.Flips, f)
		}
	}
	return jr
}

// WriteJSONSummary writes the aggregate JSON summary to w.
func WriteJSONSummary(w io.Writer, s *linter.Summary, rpc *RelPathCache, includeResults bool) {
	var results []JSONResult
	if includeResults {
		results = make([]JSONResult, len(s.Results))
		for i, r := range s.Results {
			results[i] = ToJSONResult(r, rpc)
		}
	}

	summary := JSONSummary{
		Total:        s.Total,
		Passed:       s.Passed,
		TimedOut:     s.TimedOut,
		Gaps:         s.Gaps,
		Errors:       s.Errors,
		Canceled:     s.Canceled,
		VerifiedRate: RoundedVerifiedRate(s),
		Duration:     s.Duration.Round(time.Millisecond).String(),
		Results:      results,
	}
	enc := NewJSONEncoder(w)
	enc.Encode(summary)
}

// DryRunJSON writes discovered check points as a JSON array to w.
func DryRunJSON(w io.Writer, points []linter.CheckPoint, rpc *RelPathCache) {
	pts := make([]JSONCheckPoint, len(points))
	for i, p := range points {
		pts[i] = JSONCheckPoint{
			File:        rpc.Get(p.File),
			Package:     p.Package,
			Line:        p.Line,
			Column:      p.Column,
			Original:    p.Original.String(),
			Replacement: p.Replacement.String(),
			Desc:        p.Desc,
			Source:      strings.TrimSpace(p.SourceLine),
		}
	}
	enc := NewJSONEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(pts)
}

// NewJSONEncoder returns an encoder configured with HTML escaping disabled.
func NewJSONEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}
