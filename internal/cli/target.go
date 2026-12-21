package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fchimpan/offby/internal/linter"
)

// FileTarget restricts verification to a single non-test .go file, optionally
// bounded to an inclusive 1-based line range [StartLine, EndLine].
type FileTarget struct {
	File      string
	StartLine int
	EndLine   int
}

// TargetSpec holds the package patterns for `go list` together with optional
// file/line filters parsed from positional CLI arguments.
type TargetSpec struct {
	PackagePatterns []string
	FileTargets     []FileTarget
	fileOnlyDirs    map[string]bool
}

// HasFileTargets reports whether at least one file or file:line selector was given.
func (s TargetSpec) HasFileTargets() bool {
	return len(s.FileTargets) > 0
}

// ParseTargets splits positional CLI arguments into `go list` package patterns
// and pinpoint file / file:line / file:start-end filters resolved against baseDir.
func ParseTargets(patterns []string, baseDir string) (TargetSpec, error) {
	if len(patterns) == 0 {
		return TargetSpec{PackagePatterns: []string{"./..."}}, nil
	}

	var pkgPatterns []string
	seenPattern := make(map[string]bool)
	explicitDirs := make(map[string]bool)
	fileDirs := make(map[string]bool)
	var fileTargets []FileTarget

	addPattern := func(p string) {
		if !seenPattern[p] {
			seenPattern[p] = true
			pkgPatterns = append(pkgPatterns, p)
		}
	}

	for _, raw := range patterns {
		filePart, rangePart, isFile := splitGoFileArg(raw)
		if !isFile {
			addPattern(raw)
			if dir, ok := localPatternDir(raw, baseDir); ok {
				explicitDirs[canonicalDir(dir)] = true
			}
			continue
		}

		if strings.HasSuffix(filePart, "_test.go") {
			return TargetSpec{}, fmt.Errorf("target %q is a test file; specify a non-test .go file or package", raw)
		}

		startLine, endLine, err := parseLineSelector(rangePart, raw)
		if err != nil {
			return TargetSpec{}, err
		}

		absFile := filePart
		if !filepath.IsAbs(absFile) {
			absFile = filepath.Join(baseDir, absFile)
		}
		absFile = filepath.Clean(absFile)

		info, err := os.Stat(absFile)
		if err != nil {
			return TargetSpec{}, fmt.Errorf("target %q: %w", raw, err)
		}
		if info.IsDir() {
			return TargetSpec{}, fmt.Errorf("target %q is a directory, not a .go file", raw)
		}

		dir := filepath.Dir(absFile)
		fileDirs[canonicalDir(dir)] = true
		addPattern(dirToPackagePattern(dir, baseDir))
		fileTargets = append(fileTargets, FileTarget{
			File:      absFile,
			StartLine: startLine,
			EndLine:   endLine,
		})
	}

	fileOnlyDirs := make(map[string]bool, len(fileDirs))
	for d := range fileDirs {
		if !explicitDirs[d] {
			fileOnlyDirs[d] = true
		}
	}

	return TargetSpec{
		PackagePatterns: pkgPatterns,
		FileTargets:     fileTargets,
		fileOnlyDirs:    fileOnlyDirs,
	}, nil
}

// FilterPoints narrows discovered check points to those matching s.
func (s TargetSpec) FilterPoints(points []linter.CheckPoint) []linter.CheckPoint {
	if len(s.FileTargets) == 0 {
		return points
	}

	type lineSpan struct {
		start int
		end   int
	}
	byFile := make(map[string][]lineSpan, len(s.FileTargets))
	for _, ft := range s.FileTargets {
		span := lineSpan{start: ft.StartLine, end: ft.EndLine}
		byFile[ft.File] = append(byFile[ft.File], span)
		if realFile, err := filepath.EvalSymlinks(ft.File); err == nil { //offby:skip
			if realFile != ft.File {
				byFile[realFile] = append(byFile[realFile], span)
			}
		}
	}

	hasExplicitPkg := len(s.PackagePatterns) > len(s.fileOnlyDirs)
	resolvedFile := make(map[string]string)

	matchesSpans := func(spans []lineSpan, line int) bool {
		for _, sp := range spans {
			if sp.start == 0 || (line >= sp.start && line <= sp.end) {
				return true
			}
		}
		return false
	}

	var out []linter.CheckPoint
	for _, p := range points {
		clean := filepath.Clean(p.File)
		if hasExplicitPkg && !s.fileOnlyDirs[canonicalDir(filepath.Dir(clean))] {
			out = append(out, p)
			continue
		}
		if spans, ok := byFile[clean]; ok {
			if matchesSpans(spans, p.Line) {
				out = append(out, p)
			}
			continue
		}
		rp, cached := resolvedFile[clean]
		if !cached {
			if eval, err := filepath.EvalSymlinks(clean); err == nil {
				rp = eval
			}
			resolvedFile[clean] = rp
		}
		if rp != "" {
			if spans, ok := byFile[rp]; ok && matchesSpans(spans, p.Line) {
				out = append(out, p)
			}
		}
	}
	return out
}

func splitGoFileArg(arg string) (filePart, rangePart string, isFile bool) {
	if strings.HasSuffix(arg, ".go") {
		return arg, "", true
	}
	idx := strings.LastIndexByte(arg, ':')
	if idx > len(".go") && strings.HasSuffix(arg[:idx], ".go") {
		return arg[:idx], arg[idx+1:], true
	}
	return "", "", false
}

func parseLineSelector(rangePart, raw string) (start, end int, err error) {
	if rangePart == "" {
		if strings.HasSuffix(raw, ":") {
			return 0, 0, fmt.Errorf("invalid line selector in %q: missing line number after ':'", raw)
		}
		return 0, 0, nil
	}
	if before, after, hasDash := strings.Cut(rangePart, "-"); hasDash {
		if before == "" || after == "" {
			return 0, 0, fmt.Errorf("invalid line range in %q: expected file.go:start-end", raw)
		}
		s, err1 := strconv.Atoi(before)
		e, err2 := strconv.Atoi(after)
		if err1 != nil || err2 != nil || s < 1 || e < 1 {
			return 0, 0, fmt.Errorf("invalid line range in %q: line numbers must be positive integers", raw)
		}
		if s > e {
			return 0, 0, fmt.Errorf("invalid line range in %q: start line %d > end line %d", raw, s, e)
		}
		return s, e, nil
	}
	line, convErr := strconv.Atoi(rangePart)
	if convErr != nil || line < 1 {
		return 0, 0, fmt.Errorf("invalid line selector in %q: line number must be a positive integer", raw)
	}
	return line, line, nil
}

func dirToPackagePattern(absDir, baseDir string) string {
	rel, err := filepath.Rel(baseDir, absDir)
	if err != nil {
		return absDir
	}
	slash := filepath.ToSlash(rel)
	if slash == "." {
		return "."
	}
	if strings.HasPrefix(slash, "../") || slash == ".." {
		return slash
	}
	return "./" + slash
}

func localPatternDir(pattern, baseDir string) (string, bool) {
	if strings.Contains(pattern, "...") {
		return "", false
	}
	if pattern == "." || strings.HasPrefix(pattern, "./") || strings.HasPrefix(pattern, "../") ||
		strings.HasPrefix(pattern, `.\`) || strings.HasPrefix(pattern, `..\`) {
		return filepath.Clean(filepath.Join(baseDir, pattern)), true
	}
	return "", false
}

func canonicalDir(dir string) string {
	clean := filepath.Clean(dir)
	if eval, err := filepath.EvalSymlinks(clean); err == nil { //offby:skip
		return eval
	}
	return clean
}
