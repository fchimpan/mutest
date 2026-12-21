package linter

import (
	"strconv"
	"strings"
)

// MaxFlipRecords is the maximum number of distinct flip records retained per check.
const MaxFlipRecords = 8

// Flip captures a runtime call site where an active check flipped a
// comparison's boolean outcome during a test run.
type Flip struct {
	Test     string `json:"test,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Original bool   `json:"original"`
	Flipped  bool   `json:"flipped"`
	Value    string `json:"value,omitempty"`
}

type flipKey struct {
	test string
	file string
	line int
	orig bool
	val  string
}

// ParseFlipRecords decodes an append-only flip trace file written by
// offby_runtime.go. Each line has the tab-separated format:
//
//	<test>\t<file>\t<line>\t<orig:0|1>\t<val>
func ParseFlipRecords(data []byte) []Flip {
	if len(data) == 0 {
		return nil
	}
	seen := make(map[flipKey]bool)
	var out []Flip
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) != 5 {
			continue
		}
		lineNum, err := strconv.Atoi(parts[2])
		if err != nil || lineNum < 0 {
			continue
		}
		var orig bool
		switch parts[3] {
		case "1":
			orig = true
		case "0":
			orig = false
		default:
			continue
		}
		key := flipKey{
			test: parts[0],
			file: parts[1],
			line: lineNum,
			orig: orig,
			val:  parts[4],
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Flip{
			Test:     key.test,
			File:     key.file,
			Line:     key.line,
			Original: orig,
			Flipped:  !orig,
			Value:    key.val,
		})
		if len(out) >= MaxFlipRecords {
			break
		}
	}
	return out
}
