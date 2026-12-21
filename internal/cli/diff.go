package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/fchimpan/offby/internal/linter"
	"github.com/fchimpan/offby/internal/process"
)

var hunkRe = regexp.MustCompile(`@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// ChangedLines maps absolute file paths to sets of changed line numbers.
type ChangedLines map[string]map[int]bool

// FilterChangedPoints returns only the CheckPoints whose (File, Line)
// falls within the changed lines.
func FilterChangedPoints(points []linter.CheckPoint, cl ChangedLines) []linter.CheckPoint {
	if cl == nil {
		return points
	}
	var realCL ChangedLines
	resolved := make(map[string]string)
	var filtered []linter.CheckPoint
	for _, p := range points {
		if lines, ok := cl[p.File]; ok {
			if lines == nil || lines[p.Line] {
				filtered = append(filtered, p)
			}
			continue
		}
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

// ParseGitDiff returns the changed lines in Go source files relative to baseRef.
//
//offby:skip
func ParseGitDiff(baseRef string) (ChangedLines, error) {
	return ParseGitDiffContext(context.Background(), baseRef)
}

// ParseGitDiffContext resolves the merge-base of baseRef and HEAD and diffs it
// against the working tree, including staged, unstaged, and untracked .go files.
func ParseGitDiffContext(ctx context.Context, baseRef string) (ChangedLines, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := repoRootContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("git repo root: %w", err)
	}

	mbOut, err := process.Command(ctx, "git", "merge-base", "--", baseRef, "HEAD").Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git merge-base %s HEAD failed: %s", baseRef, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("git merge-base: %w", err)
	}
	mb := strings.TrimSpace(string(mbOut))

	cmd := process.Command(ctx,
		"git", "-c", "core.quotepath=off", "diff", "--unified=0", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "--no-relative", "--no-ext-diff", "--no-textconv",
		mb, "--", "*.go",
	)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git diff failed: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("git diff: %w", err)
	}

	cl := parseDiffOutput(out, root)
	if err := addUntrackedFiles(ctx, cl, root); err != nil {
		return nil, err
	}
	return cl, ctx.Err()
}

func addUntrackedFiles(ctx context.Context, cl ChangedLines, root string) error {
	cmd := process.Command(ctx,
		"git", "-c", "core.quotepath=off", "ls-files",
		"-z", "--others", "--exclude-standard", "--full-name", "--", "*.go",
	)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("git ls-files failed: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return fmt.Errorf("git ls-files: %w", err)
	}
	for line := range strings.SplitSeq(string(out), "\x00") {
		if line == "" {
			continue
		}
		cl[filepath.Join(root, line)] = nil
	}
	return nil
}

func repoRoot() (string, error) { return repoRootContext(context.Background()) }

func repoRootContext(ctx context.Context) (string, error) {
	out, err := process.Command(ctx, "git", "rev-parse", "--show-cdup").Output()
	if err != nil {
		return "", fmt.Errorf("not a git repository")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("getwd: %w", err)
	}
	candidate := filepath.Join(cwd, strings.TrimSpace(string(out)))
	if topOut, topErr := process.Command(ctx, "git", "rev-parse", "--show-toplevel").Output(); topErr == nil {
		if topReal, err := filepath.EvalSymlinks(strings.TrimSpace(string(topOut))); err == nil {
			if candReal, err := filepath.EvalSymlinks(candidate); err != nil || candReal != topReal {
				return topReal, nil
			}
		}
	}
	return candidate, nil
}

func parseDiffOutput(output []byte, root string) ChangedLines {
	cl := make(ChangedLines)
	var currentFile string

	for line := range strings.SplitSeq(string(output), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if p, ok := strings.CutPrefix(line, "+++ "); ok {
			p = strings.TrimSuffix(p, "\t")
			if strings.HasPrefix(p, "\"") {
				if decoded, err := strconv.Unquote(p); err == nil {
					p = decoded
				}
			}
			if p == "/dev/null" {
				currentFile = ""
			} else {
				currentFile = filepath.Join(root, strings.TrimPrefix(p, "b/"))
			}
			continue
		}

		if !strings.HasPrefix(line, "@@") || currentFile == "" {
			continue
		}

		matches := hunkRe.FindStringSubmatch(line)
		if matches == nil {
			continue
		}

		start, err := strconv.Atoi(matches[1])
		if err != nil {
			continue
		}

		count := 1
		if matches[2] != "" {
			count, err = strconv.Atoi(matches[2])
			if err != nil {
				continue
			}
		}

		if count == 0 {
			continue
		}

		if cl[currentFile] == nil {
			cl[currentFile] = make(map[int]bool)
		}
		for i := start; i < start+count; i++ {
			cl[currentFile][i] = true
		}
	}

	return cl
}
