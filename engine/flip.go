package engine

import (
	"strconv"
	"strings"
)

// MaxFlipRecords is the maximum number of distinct flip records retained per mutant.
const MaxFlipRecords = 8

// FlipRecord captures a runtime site where an active mutation flipped a
// comparison's boolean outcome during a mutant test run.
type FlipRecord struct {
	Test     string // Go test function name (e.g. "TestProcessOrder"), empty if outside a Test* frame
	File     string // source file path of the test call site
	Line     int    // 1-based line number in File
	Original bool   // unmutated comparison result
	Mutated  bool   // mutated comparison result (!Original)
	Value    string // formatted boundary operand value (ordered comparisons only)
}

type flipKey struct {
	test string
	file string
	line int
	orig bool
	val  string
}

// ParseFlipRecords decodes an append-only flip trace file written by
// mutest_runtime.go. Each line has the tab-separated format:
//
//	<test>\t<file>\t<line>\t<orig:0|1>\t<val>
//
// Malformed lines are skipped. Duplicate entries are deduplicated while
// preserving first-seen order, capped at MaxFlipRecords.
func ParseFlipRecords(data []byte) []FlipRecord {
	if len(data) == 0 {
		return nil
	}
	seen := make(map[flipKey]bool)
	var out []FlipRecord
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
		out = append(out, FlipRecord{
			Test:     key.test,
			File:     key.file,
			Line:     key.line,
			Original: orig,
			Mutated:  !orig,
			Value:    key.val,
		})
		if len(out) >= MaxFlipRecords {
			break
		}
	}
	return out
}
