# mutest

[![CI](https://github.com/fchimpan/mutest/actions/workflows/ci.yml/badge.svg)](https://github.com/fchimpan/mutest/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/fchimpan/mutest)](https://goreportcard.com/report/github.com/fchimpan/mutest)
[![Go Version](https://img.shields.io/badge/Go-%3E%3D1.24-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Would your Go tests catch a change from `>=` to `>`?**

Suppose `IsAdult` returns `age >= 18`. Tests for ages 10 and 25 exercise both outcomes and can reach 100% statement coverage. Both tests still pass if you drop the `=`.

```console
$ mutest -cover .
...
adult.go:4:13: boundary_miss: boundary age == 18 was never tested (saw age = 10, 25)
Boundary coverage: 0.0% (0/1)

$ mutest .
...
--- SURVIVED: adult.go:4:13  >= to > (0.00s) [boundary not tested]
        Hint: boundary age == 18 was never tested (saw age = 10, 25)
```

Add a test that expects `IsAdult(18)` to return `true`. Run `mutest -cover .` to check that the test reaches the boundary. Run `mutest .` to check that the test catches the change.

## How mutest checks your tests

mutest changes one comparison at a time in a test binary. It builds each package once and leaves your source files untouched.

| Original | Replacement | When the result changes |
|---|---|---|
| `>`, `>=`, `<`, `<=` | Add or remove `=` | The operands are equal |
| `==`, `!=` | Swap `==` and `!=` | Every time the comparison runs |

A change **survives** when the tests still pass. Check whether the missing case matters to callers. Some changes produce the same observable behavior for every input.

## Features

- [Boundary coverage](#boundary-coverage) with `-cover` reports which comparisons reached equality in a single baseline run per target package.
- **Fast** — One build per package, all mutants activated at runtime. Unreached comparisons and ordered comparisons whose `a == b` boundary was never hit during baseline are diagnosed immediately without spawning extra test processes
- **Actionable diagnostics** — Automatically classifies every surviving mutant (`[uncovered]`, `[boundary not tested]`, `[weak assertion or equivalent]`, `[no test files]`), reports concrete runtime operand hints (e.g., `boundary age == 18 was never tested (saw age = 10, 25)`), and attributes weak assertions to the exact test function, call site, and flip direction (`flipped in TestCheckAccess (calc_test.go:24, true -> false)`)
- **Parallel execution** — Worker pool bounded by CPU cores
- **`go test`-compatible** — `--- KILLED:` / `--- SURVIVED:` output; `-v`, `-run`, `-timeout` work as expected
- **`//mutest:skip`** — Exclude functions, blocks (`if`/`for`/`switch`/`select`/closures), or individual lines from mutation
- **`-diff`** — Only mutate lines changed relative to a git ref (e.g., `-diff origin/main`)
- **`-threshold`** — CI quality gate (e.g., `-threshold 80` fails if score < 80%)
- **`-json`** — Machine-readable output for CI pipelines (`-json -v` for NDJSON streaming)
- **`-dry-run`** — Preview mutations without running tests
- **Low noise** — Automatically skips generated files (`// Code generated ... DO NOT EDIT.`), unequal compile-time constant ordered comparisons, equivalent local clamps / integer min-max returns (`if x < y { x = y }`, `if len(s) > n { s = s[:n] }`, `if a > b { return a }; return b`), and simple error propagation (`if err != nil { return err }`)
- **Zero dependencies** — Go standard library only

---

## Installation

```bash
go install github.com/fchimpan/mutest@latest
```

Pre-built binaries for Linux, macOS, and Windows are available on the [Releases](https://github.com/fchimpan/mutest/releases) page.

### Requirements

The **target module** — the code you run mutest against — must declare `go 1.20` or later in its `go.mod`; mutest's generated comparison helpers use generics. mutest checks this before instrumenting anything and fails fast with a clear error if the module's `go` directive is too old, instead of an obscure compiler error. Modules with no reported Go version (e.g. GOPATH mode) are not checked.

---

## Quick Start

```bash
# Find missing boundary cases without running mutants
mutest -cover ./...

# Run against all packages (like go test ./...)
mutest ./...

# Target a specific package
mutest ./pkg/calc

# Show test output for each mutant (like go test -v)
mutest -v ./pkg/calc

# Only run tests matching a regex (like go test -run)
mutest -run TestBoundary ./...

# Tune parallelism and timeout
mutest -workers 4 -timeout 60s ./...

# Only mutate lines changed vs main (ideal for CI)
mutest -diff origin/main ./...

# CI quality gate: fail if kill rate is below 80%
mutest -threshold 80 ./...

# Preview mutations without running tests
mutest -dry-run ./...

# JSON output for CI pipelines
mutest -json ./...
```

---

## Boundary coverage

```bash
mutest -cover ./...
mutest -cover -diff origin/main ./...
mutest -cover -run TestIsAdult -json .
```

For each selected `<`, `<=`, `>`, or `>=` comparison, mutest records whether the two operands were ever equal. Each source location counts once, regardless of how many times it ran. The usual [skip rules](#skipped-mutations) apply. The denominator excludes `==` and `!=`.

| Status | What happened during the baseline |
|---|---|
| `covered` | The operands were equal at least once. |
| `boundary_miss` | The comparison ran, but the operands never matched. |
| `uncovered` | The comparison never ran. |
| `no_tests` | The package has no test files. |

Boundary coverage is `100 × covered / total` across all selected packages. All four statuses count toward the total. Text output lists misses and shows `n/a` when there are no eligible comparisons.

The command stops after the baseline. Missing boundaries alone leave the exit code at 0. A failed baseline still fails the command. Packages without eligible comparisons are skipped. You cannot combine `-cover` with `-dry-run` or `-threshold`.

## Example Output

```
$ mutest ./...
mutest: discovered 4 mutation points
mutest: testing with 10 workers, 30s timeout per mutant

--- SURVIVED: calc.go:5:12  >= to > (0.00s) [boundary not tested]
        Hint: boundary age == 18 was never tested (saw age = 10, 25)
--- SURVIVED: calc.go:18:7  == to != (0.21s) [weak assertion or equivalent]
        Hint: flipped in TestCheckAccess (calc_test.go:24, true -> false), yet all tests still passed (missing assertion or equivalent mutant)
--- SURVIVED: calc.go:24:9  < to <= (0.00s) [uncovered]
        Hint: no test executed this comparison
--- KILLED: calc.go:13:11  > to >= (0.63s)

===== Mutation Testing Summary =====
Total:     4
Killed:    1
Survived:  3
Score:     25.0%
Duration:  633ms

Survived mutants (test gaps):
  1. calc.go:5:12  >= to >  [boundary not tested]
      return age >= 18
                 ^^
      Hint: boundary age == 18 was never tested (saw age = 10, 25)
  2. calc.go:18:7  == to !=  [weak assertion or equivalent]
      if role == "admin" {
              ^^
      Hint: flipped in TestCheckAccess (calc_test.go:24, true -> false), yet all tests still passed (missing assertion or equivalent mutant)
  3. calc.go:24:9  < to <=  [uncovered]
      return score < 0
                   ^
      Hint: no test executed this comparison
```

### Reading the Results

| Status | What it means |
|--------|---------------|
| **KILLED** | The test process failed with the mutation active. Check for panics as well as assertion failures. |
| **TIMEOUT** | The mutation caused tests to hang — counted as detected |
| **SURVIVED** | The tests did not detect the change. Review the diagnosis before adding a test. |
| **ERROR** | Infrastructure failure, e.g. the test binary could not be run (not counted in the score) |
| **CANCELED** | The run was interrupted before this mutant was tested (not counted in the score) |

**Mutation Score** = (Killed + Timeout) / (Killed + Timeout + Survived). This score measures detection of the selected mutations.

> **Note:** Mutations that cause a panic (e.g., index out of bounds) are counted as **KILLED**. Go's exit code does not distinguish panics from test assertion failures, so mutest treats both as detected mutations.

### Survivor Diagnostics

Every surviving mutant is automatically classified using runtime telemetry recorded during the baseline pass:

| Tag / JSON `reason` | What happened | How to fix |
|---------------------|---------------|------------|
| `[boundary not tested]` (`boundary_miss`) | Ordered comparison (`>`, `>=`, `<`, `<=`) ran, but `a == b` was never exercised | Add a boundary test with the exact value shown in `Hint:` |
| `[weak assertion or equivalent]` (`weak_assertion`) | The comparison's boolean result actually flipped at runtime, yet all tests passed | Inspect the test(s) and flip direction listed in `Hint:` / JSON `flips` to assert the affected behavior, or add `//mutest:skip` if equivalent |
| `[uncovered]` (`uncovered`) | No test executed this comparison at all | Add a test covering this code path |
| `[no test files]` (`no_tests`) | Package has no `*_test.go` files | Add tests for the package |

### Fixing a Survived Mutant

When mutest reports a survivor like this:

```
  1. calc.go:5:12  > to >=  [boundary not tested]
      return age > 17
                 ^
      Hint: boundary age == 17 was never tested (saw age = 16, 20)
```

It means mutest swapped the operator and **no test exercised `age == 17`**:

```go
func IsAdult(age int) bool {
    return age > 17  // ← mutest changed this to >=, tests still passed
}
```

Add a test at the boundary:

```go
func TestIsAdult_Boundary(t *testing.T) {
    if IsAdult(17) {
        t.Fatal("17 is below the adult age threshold")
    }
}
```

Re-run mutest and that mutation point will now show `--- KILLED:`.
An equivalent mutation cannot be killed by adding tests: for example, changing
`>` to `>=` in an integer `Max(a, b)` that returns either operand produces the
same result when `a == b`. Review such sites and use `//mutest:skip` when appropriate.

### Exit Codes

| Code | Meaning |
|------|---------|
| `0` | Coverage report completed, dry run completed, no eligible points, or all mutants killed (or kill rate meets `-threshold`) |
| `1` | Surviving mutants detected, kill rate below `-threshold`, a mutant errored, the baseline failed (tests fail without any mutation), or the run was interrupted |
| `2` | Fatal error (e.g., project parse failure) |

---

## CLI Reference

```
mutest [flags] [packages]
```

Positional arguments are package patterns (default: `./...`), following the same conventions as `go test`.

| Flag | Default | Description |
|------|---------|-------------|
| `-v` | `false` | Show test output for each mutant |
| `-cover` | `false` | Report boundary coverage and stop after the baseline |
| `-json` | `false` | Emit JSON. In mutation mode, add `-v` for NDJSON. |
| `-diff` | | Only mutate lines changed relative to this git ref (e.g., `origin/main`) |
| `-dry-run` | `false` | Discover mutations without running tests |
| `-run` | | Regexp to pass to `go test -run` |
| `-tags` | | Comma-separated build tags to pass to `go list` and `go test` |
| `-short` | `false` | Pass `-test.short` to test binaries |
| `-workers` | `NumCPU` | Max concurrent package builds / test processes; mutants in one package run sequentially |
| `-timeout` | `30s` | Per-mutant test timeout ceiling (auto-scaled per package from baseline duration unless explicitly set) |
| `-threshold` | `0` | Minimum kill rate % (0-100); exit 1 if below. 0 = any survived fails |
| `-skip-err-propagation` | `true` | Skip simple error propagation patterns (`if err != nil { return err }`) |
| `-version` | | Print version and exit |

### JSON Output

With `-json`, mutest sends progress messages to stderr. Choose the stdout format that fits your workflow.

| Command | Output |
|---|---|
| `mutest -json` | A mutation summary with a `results` array |
| `mutest -json -v` | One JSON line per mutant, then a summary with `results: null` for a nonempty run |
| `mutest -cover -json` | One object with `total`, `covered`, `boundary_coverage`, and `results`, even with `-v` |
| `mutest -dry-run -json` | An array of discovered points without runtime observations |

In coverage mode, `boundary_coverage` is a percentage. An empty selection produces `{"total":0,"covered":0,"boundary_coverage":null,"results":[]}`.

Coverage results and ordered mutation results share a `boundary` object. In mutation mode, `status` describes the mutant, while `boundary.status` describes the baseline. A covered boundary can still survive if the test ignores the result. Mutation results omit `boundary` for equality operators and when the observation is unavailable.

For the age example, inspect the first comparison with `mutest -cover -json . | jq '.results[0].boundary'`.

```json
{
  "status": "boundary_miss",
  "hint": "boundary age == 18 was never tested (saw age = 10, 25)",
  "lhs": "age",
  "rhs": "18",
  "less": {"lhs": "10", "rhs": "18"},
  "greater": {"lhs": "25", "rhs": "18"}
}
```

The outer `lhs` and `rhs` are source expressions. For a missed boundary, `less` and `greater` each contain one available sample from that side of the comparison. Values are formatted strings and may be truncated. Review sample data before sharing reports.

When a `weak_assertion` mutant survives, mutation results also include a `flips` array (up to 8 deduplicated runtime flip sites) showing which test(s) observed the flipped outcome and still passed:

```json
{
  "test": "TestCheckAccess",
  "file": "calc_test.go",
  "line": 24,
  "original": true,
  "mutated": false
}
```

For ordered comparisons (`>`, `>=`, `<`, `<=`), each entry also includes `"value"` with the formatted boundary operand value. `flips` is omitted for killed, timed-out, canceled, or errored mutants.

### Diff Mode

The `-diff` flag restricts mutation testing to lines changed relative to a git ref. This makes mutest practical for CI — instead of setting a threshold over the entire codebase, you enforce that **new and changed code** is well-tested.

```bash
# Lines changed vs main branch
mutest -diff main ./...

# Remote main (safer in CI where local main may be stale)
mutest -diff origin/main ./...

# Last N commits
mutest -diff HEAD~3 ./...

# Specific commit or tag
mutest -diff v1.2.0 ./...
```

Internally, mutest resolves the merge-base of `<ref>` and `HEAD`, then runs `git diff --unified=0 <merge-base>` against the **working tree** to identify changed lines and filters mutation points to those locations. Comparing against the working tree means uncommitted edits (staged or unstaged) are included and line numbers match the sources on disk, so the filter stays accurate while you iterate locally. Untracked `.go` files are treated as fully changed. On a clean checkout (e.g. CI), the result is identical to a `<ref>...HEAD` merge-base diff.

```
$ mutest -diff origin/main ./...
mutest: diff mode: filtered to 5 of 42 mutation points (changed vs origin/main)
mutest: discovered 5 mutation points
mutest: testing with 10 workers, 30s timeout per mutant

--- KILLED: handler.go:25:11  > to >= (0.42s)
--- KILLED: handler.go:31:7  == to != (0.38s)
--- KILLED: handler.go:38:14  >= to > (0.40s)
--- KILLED: handler.go:52:10  != to == (0.39s)
--- SURVIVED: handler.go:44:9  < to <= (0.00s) [boundary not tested]
        Hint: boundary retries == maxRetries (3) was never tested (saw retries = 0, 2)

===== Mutation Testing Summary =====
Total:     5
Killed:    4
Survived:  1
Score:     80.0%
Duration:  423ms

Survived mutants (test gaps):
  1. handler.go:44:9  < to <=  [boundary not tested]
      if retries < maxRetries {
                 ^
      Hint: boundary retries == maxRetries (3) was never tested (saw retries = 0, 2)
```

Combine with `-threshold 100` to require detection of every selected mutation:

```bash
mutest -diff origin/main -threshold 100 ./...
```

If the diff contains no mutation targets (e.g., only comments or non-Go files were changed), mutest exits 0.

### Skip Directive

Use `//mutest:skip` comments to exclude specific functions or lines from mutation testing.

**Function-level skip** — add `//mutest:skip` as a doc comment to skip the entire function:

```go
//mutest:skip
func legacyCompare(a, b int) bool {
    return a > b // this mutation will be skipped
}
```

**Block-level skip** — add `//mutest:skip` as an inline comment on an `if`, `for`, `switch`, or `select` statement to skip the entire block:

```go
func fetch(url string) (*Response, error) {
    resp, err := http.Get(url)
    if err != nil { //mutest:skip
        if errors.Is(err, context.Canceled) {
            return nil, ErrCanceled
        }
        return nil, fmt.Errorf("fetch: %w", err)
    }
    return resp, nil
}
```

**Line-level skip** — add `//mutest:skip` as an inline comment on any other line to skip that line only:

```go
func compare(a, b int) int {
    if a > b { //mutest:skip
        return 1
    }
    if a < b { // this mutation will NOT be skipped
        return -1
    }
    return 0
}
```

**Standalone-line skip** — add `//mutest:skip` alone on its own line (nothing but whitespace before it) to skip the line that follows — or the entire block, if that following line begins one (`if`/`for`/`switch`/`select`):

```go
func compare(a, b int) int {
    //mutest:skip
    if a > b {
        return 1 // part of the skipped block
    }
    //mutest:skip
    result := a < b // this mutation will be skipped too
    return boolToInt(result)
}
```

> **Note:** When `//mutest:skip` is placed on a block statement (`if`/`for`/`switch`/`select`) or closure (`func(...) { ... }`), it skips the entire block including nested statements. At the end of any other line, it skips only that line. Placed alone on its own line (optionally followed by explanatory comment lines), it skips the first code line immediately following the comment group (the whole block, if that line opens one).

### Dry-Run Mode

The `-dry-run` flag lists discovered mutation points without executing tests. Useful for previewing scope or counting mutations.

```bash
$ mutest -dry-run ./...
mutest: discovered 4 mutation points (dry run)

  1. calc.go:5:7  > to >=
  2. calc.go:13:11  > to >=
  3. calc.go:18:7  < to <=
  4. calc.go:21:7  > to >=
```

Combine with `-json` for machine-readable output:

```bash
$ mutest -dry-run -json ./...
[
  {"file":"calc.go","package":"testproject","line":5,"column":7,"original":">","mutated":">=","desc":"> to >="},
  ...
]
```

---

## How It Works

1. **Parse** — `go/parser` builds an AST from every non-test `.go` file
2. **Discover** — Walk the AST to find `ast.BinaryExpr` with `>`, `>=`, `<`, `<=`, `==`, `!=` (respecting `//mutest:skip`)
3. **Instrument** — Replace each ordered comparison with a generic helper call (e.g., `a > b` → `_mutest_cmp_1(a, b)`) and each equality comparison with a bool-preserving flip helper (`a == b` → `(_mutest_eq(1, a == b) != (0 == 1))`; the original comparison stays verbatim in place because its operands may legally have different static types, e.g. `any == error`, or call `recover()` directly from a deferred function), then generate a runtime file that switches behavior based on `MUTEST_ID`
4. **Build** — Compile one test binary per package with all mutations embedded
5. **Verify baseline** — Run each test binary once with **no** mutation active, recording which mutation IDs were reached, per-site execution count bounds, whether ordered comparisons ever hit `a == b` (plus closest observed `<` and `>` operand samples), and how long the suite took. Baseline telemetry is scoped per package, merges monotonically across `os.Args[0]` helper subprocesses, and falls back to full execution if any write error occurs. If any package's tests fail without a mutation, mutest aborts (a broken or flaky suite would otherwise make every mutant a false KILLED)
6. **Test** — Mutants never reached during the baseline run (`uncovered`) and ordered comparisons whose `a == b` boundary was never hit (`boundary_miss` — mathematically guaranteed across all Go ordered types, including `NaN` and `±0.0`, to evaluate identically when `a != b`) are immediately reported `SURVIVED` without spawning a test process. Remaining mutants run the pre-built binary once per mutation with `MUTEST_ID=N`, in a worker pool that runs packages in parallel and mutants within a package sequentially to avoid shared fixture conflicts. When the active mutation flips a comparison's result, the runtime records up to 8 deduplicated call sites (test function, `*_test.go` file:line, flip direction, and boundary value for ordered comparisons) so surviving `weak_assertion` mutants report exactly which tests passed despite the flip. Runaway infinite loops (mutations whose execution count explodes far beyond the measured baseline bound while spinning) are detected in-process and aborted within milliseconds as `TIMEOUT` rather than waiting for the full timeout ceiling. Unless `-timeout` is explicitly passed, per-package timeouts scale automatically from the measured baseline duration (`max(2s, 5×baseline + 1s)`, capped at `30s`) as a backstop for blocking hangs. Each binary runs with its package directory as the working directory, so `testdata` relative paths resolve
7. **Judge** — `exit 0` = survived, `exit != 0` = killed (caught), timeout = detected (hung)

Thresholds use the unrounded kill rate. Captured build/test output retains at most the last 64 KiB per process, with a truncation marker when needed. Timeouts cancel the test process tree on Unix and Windows.

A package with **no test files** builds no binary; its mutants are reported as `SURVIVED` (no tests is the largest possible test gap). If the run is interrupted (e.g. `Ctrl+C`), untested mutants are reported as `CANCELED` and mutest exits non-zero rather than judging success on partial results.

This **runtime mutation selection** approach compiles each package only once regardless of how many mutations it contains. Traditional per-mutation compilation (`N mutations × compile`) is replaced with `P packages × compile + N mutations × run`, dramatically reducing overhead. **Original source files are never modified.**

### Skipped Mutations

mutest automatically skips mutations that are known to produce false positives:

| Pattern | Example | Why skipped |
|---------|---------|-------------|
| Generated file | `// Code generated ... DO NOT EDIT.` | Auto-generated files (`ast.IsGenerated`) are not hand-maintained or editable |
| Unequal constant ordered check | `unsafe.Sizeof(uintptr(0)) > 4` | At compile time `LHS != RHS`, so `>` and `>=` evaluate to the identical constant boolean |
| Local clamp / truncation / min-max | `if x < y { x = y }`, `if len(s) > n { s = s[:n] }`, `if a > b { return a }; return b` | At equality, both branches yield the identical integer value or 2-index slice/string; no `else` side effects |
| Simple error propagation | `if err != nil { return T{}, fmt.Errorf("...: %w", x, err) }` | Go's idiomatic error propagation (direct, `%w`-wrapped with pure args, or named-result naked `return`) — mutating these generates noise without meaningful test gaps |

Comparisons involving `len` or `cap`, including comparisons to zero, are tested: changing `len(s) > 0` to `len(s) >= 0` changes behavior for an empty slice. Clamp skipping excludes floats, map entries, globals, and expressions with side effects.

Only direct propagation of an error-typed value (or a `fmt.Errorf` wrapper) under `err != nil` is skipped. Success branches (`err == nil`) are tested. Complex error handling is **not** skipped — compound conditions (`err != nil && !timedOut`), fallback assignments, and multi-statement bodies represent real logic that should be tested.

To disable error propagation skipping and mutate all `err != nil` checks:

```bash
mutest -skip-err-propagation=false ./...
```

---

## License

MIT
