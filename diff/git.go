package diff

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/fchimpan/mutest/internal/process"
)

var hunkRe = regexp.MustCompile(`@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// ParseGitDiff returns the changed lines in Go source files relative to
// baseRef. It resolves the merge-base of baseRef and HEAD and diffs it
// against the working tree, so staged and unstaged edits are included and
// line numbers match the on-disk sources that mutation discovery parses.
// Untracked (but not ignored) .go files are reported as whole-file changes
// using the nil line set convention described on ChangedLines.
//
//mutest:skip
func ParseGitDiff(baseRef string) (ChangedLines, error) {
	return ParseGitDiffContext(context.Background(), baseRef)
}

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

	// Diffing a single commit (no second revision) compares it against the
	// working tree, which is what mutation discovery parses. core.quotepath=off
	// makes git print non-ASCII paths verbatim instead of quoting and escaping
	// them (see parseDiffOutput).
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

// addUntrackedFiles marks every untracked (but not ignored) Go file as a
// whole-file change in cl, using the nil line set convention described on
// ChangedLines. git diff does not report untracked files, so without this
// step brand-new files would silently escape diff mode.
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

// repoRoot returns the absolute path of the git repository root as seen from
// this process's working directory. It is derived from `git rev-parse
// --show-cdup` (a relative path) joined onto os.Getwd rather than taken from
// `--show-toplevel`, because the latter reports the physical path while
// os.Getwd and the Go toolchain (the source of MutationPoint file paths)
// report the logical, symlink-preserving one. The two views differ e.g. under
// the macOS temp dir (/var -> /private/var), and ChangedLines keys must match
// the Go toolchain's view for FilterPoints to work.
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
	// If cwd is a symlink directly to a subdirectory inside a repository
	// (e.g. ln -s /repo/sub /tmp/link_sub), lexical filepath.Join escapes to
	// /tmp rather than /repo. Verify candidate resolves to the real top-level
	// root, falling back to the physical root when it does not.
	if topOut, topErr := process.Command(ctx, "git", "rev-parse", "--show-toplevel").Output(); topErr == nil {
		if topReal, err := filepath.EvalSymlinks(strings.TrimSpace(string(topOut))); err == nil {
			if candReal, err := filepath.EvalSymlinks(candidate); err != nil || candReal != topReal {
				return topReal, nil
			}
		}
	}
	return candidate, nil
}

// parseDiffOutput parses unified diff output (with --unified=0) and returns
// ChangedLines with absolute file paths. Files are identified from the
// "+++ b/<path>" header, which names the post-image path even for renames;
// "+++ /dev/null" (a deletion) resets the current file so stray hunk lines
// are never attributed to a stale path.
//
// The output must come from git run with -c core.quotepath=off so that
// non-ASCII paths appear verbatim. Quoted paths with escaped quotes or
// control characters are decoded before resolving their absolute paths.
func parseDiffOutput(output []byte, root string) ChangedLines {
	cl := make(ChangedLines)
	var currentFile string

	for line := range strings.SplitSeq(string(output), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if p, ok := strings.CutPrefix(line, "+++ "); ok {
			// git appends a TAB after header paths that contain spaces
			// (GNU diff convention).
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

		// count == 0 means pure deletion at this position; no new lines to track.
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
