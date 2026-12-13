package diff

import (
	"path/filepath"

	"github.com/fchimpan/mutest/mutator"
)

// ChangedLines maps absolute file paths to sets of changed line numbers.
// A nil line set means the whole file is considered changed (used for
// untracked files, where every line is new); a non-nil set restricts
// matches to exactly those lines.
type ChangedLines map[string]map[int]bool

// FilterPoints returns only the MutationPoints whose (File, Line)
// falls within the changed lines. If cl is nil, all points are returned
// unchanged. A file mapped to a nil line set matches all of its points
// (whole-file change).
func FilterPoints(points []mutator.MutationPoint, cl ChangedLines) []mutator.MutationPoint {
	if cl == nil {
		return points
	}
	var realCL ChangedLines
	resolved := make(map[string]string)
	var filtered []mutator.MutationPoint
	for _, p := range points {
		if lines, ok := cl[p.File]; ok {
			if lines == nil || lines[p.Line] {
				filtered = append(filtered, p)
			}
			continue
		}
		// Fallback when MutationPoint.File uses a symlinked subdirectory path
		// while ChangedLines keys use the physical repository root.
		if realCL == nil {
			realCL = make(ChangedLines, len(cl))
			for k, v := range cl {
				if rk, err := filepath.EvalSymlinks(k); err == nil {
					realCL[rk] = v
				}
			}
		}
		rp, cached := resolved[p.File]
		if !cached {
			if eval, err := filepath.EvalSymlinks(p.File); err == nil {
				rp = eval
			}
			resolved[p.File] = rp
		}
		if rp != "" {
			if lines, ok := realCL[rp]; ok && (lines == nil || lines[p.Line]) {
				filtered = append(filtered, p)
			}
		}
	}
	return filtered
}
