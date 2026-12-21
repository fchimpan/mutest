# offby

[![CI](https://github.com/fchimpan/offby/actions/workflows/ci.yml/badge.svg)](https://github.com/fchimpan/offby/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/fchimpan/offby)](https://goreportcard.com/report/github.com/fchimpan/offby)
[![Go Version](https://img.shields.io/badge/Go-%3E%3D1.24-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**100% line coverage lies. `offby` is a fast Go test linter & boundary verifier that catches the off-by-one and assertion gaps `go test -cover` misses — in seconds.**

Suppose `IsAdult` returns `age >= 18`. Tests for ages `10` and `25` reach **100% statement coverage** in `go test -cover` — yet both tests still pass if `>=` silently becomes `>`.

```console
$ offby .
adult.go:4:13: [boundary-miss] >= to > not caught: boundary age == 18 was never tested (saw age = 10, 25)
```

Add `IsAdult(18)` to your test and re-verify that exact line in milliseconds:

```console
$ offby adult.go:4
offby: 1 checks passed (0 gaps) in 9ms
```

---

## Why `offby`?

`go test -cover` only checks whether a line *executed*, not whether its boundary values or return values were *verified*. `offby` works like **`go vet` / `golangci-lint` for your test suite**:

- **Linter-fast (single compile)** — Compiles one instrumented test binary per package. Unreached checks (`[uncovered]`) and ordered comparisons whose `a == b` boundary was never exercised (`[boundary-miss]`) are diagnosed **instantly from a single baseline pass without spawning extra test processes**.
- **Runtime value hints, not guesswork** — Reports the exact boundary value missing (`boundary age == 18 was never tested (saw age = 10, 25)`) or the exact test and line where a condition flipped yet passed (`flipped in TestCheckAccess (auth_test.go:24, true -> false)`).
- **Pinpoint `file.go:line` targets** — Lint an entire repo (`./...`), only changed lines (`-diff origin/main`), a single file (`calc.go`), or one line (`calc.go:18`).
- **High signal, zero config** — Targets only comparison boundaries (`>`, `>=`, `<`, `<=`) and equality checks (`==`, `!=`). Automatically skips generated code, constant checks, equivalent clamps/min-max (`if x < y { x = y }`), and idiomatic error propagation (`if err != nil { return err }`).
- **Built for PRs & AI coding agents** — Native GitHub Actions annotations + `$GITHUB_STEP_SUMMARY` (`-format github`), JSON/NDJSON (`-format json`), and a ready-to-use Agent Skill ([`skills/offby/SKILL.md`](skills/offby/SKILL.md)).
- **Non-destructive & zero dependencies** — Uses Go's `-overlay` flag and standard library only; your source files are never modified.

---

## Installation

```bash
go install github.com/fchimpan/offby/cmd/offby@latest
```

Pre-built binaries for Linux, macOS, and Windows are available on the [Releases](https://github.com/fchimpan/offby/releases) page.

> **Target module requirement:** The module being linted must declare `go 1.20` or later in `go.mod` (required by `offby`'s generated generic comparison helpers).

---

## 3-Step Adoption

### 1. Audit boundary coverage in `1× go test` time (non-blocking)

Run `-cover` on any Go codebase today. It executes each package's test suite **once**, reports every ordered comparison whose `a == b` boundary was missed, and exits `0`:

```console
$ offby -cover ./...
adult.go:4:13: [boundary-miss] boundary age == 18 was never tested (saw age = 10, 25)
handler.go:44:9: [boundary-miss] boundary retries == maxRetries (3) was never tested (saw retries = 0, 2)
Boundary coverage: 75.0% (6/8)
```

### 2. Gate new & changed code in Pull Requests

Enforce zero boundary or assertion gaps on lines touched in a PR — without failing on untouched legacy files:

```yaml
# .github/workflows/offby.yml
name: Test Linter
on: [pull_request]
jobs:
  offby:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v5
        with:
          go-version: stable
      - run: go install github.com/fchimpan/offby/cmd/offby@latest
      - run: offby -diff origin/${{ github.base_ref }} -format github ./...
```

`-format github` places inline annotations directly on the PR diff and writes a Markdown summary table to `$GITHUB_STEP_SUMMARY` — no tokens or third-party actions required.

### 3. Guardrail AI-written tests (Codex, Gemini / Antigravity, Cursor, Claude Code)

AI coding agents routinely hit 95%+ line coverage while missing off-by-one boundaries and assertions. Install the bundled [`skills/offby/SKILL.md`](skills/offby/SKILL.md) skill or add one line to your `AGENTS.md`:

```bash
# Install skill (e.g. ~/.agents/skills/offby or ~/.claude/skills/offby)
mkdir -p ~/.agents/skills/offby && curl -fsSL https://raw.githubusercontent.com/fchimpan/offby/main/skills/offby/SKILL.md -o ~/.agents/skills/offby/SKILL.md
```

```markdown
<!-- Add to AGENTS.md -->
After editing Go code or tests, run `offby -diff HEAD ./...` and fix any `[boundary-miss]` or `[weak-assertion]` findings (re-verify single lines with `offby file.go:line`).
```

---

## Quick Start

```bash
# Lint all packages (prints file:line:col findings to stdout; exits 1 if gaps exist)
offby ./...

# Pinpoint a single file, line, or line range while iterating
offby pkg/calc/calc.go
offby pkg/calc/calc.go:18
offby pkg/calc/calc.go:10-25

# Audit boundary coverage only (single baseline pass, exits 0)
offby -cover ./...

# Lint only lines changed relative to main
offby -diff origin/main ./...

# Verbose mode: show PASS/FAIL for every check, source snippet with ^ caret, and go test output
offby -v ./pkg/calc

# Only run tests matching a regexp
offby -run TestCheckAccess ./pkg/auth

# Preview discovered checks without running tests
offby -dry-run ./...

# JSON output (add -v for streaming NDJSON)
offby -format json ./...
```

---

## Lint Rules & Diagnostics

`offby` verifies two high-signal operator families and classifies every gap automatically using runtime baseline telemetry:

| Operator Family | Verification Check | When behavior changes |
|---|---|---|
| `>`, `>=`, `<`, `<=` | Add or remove `=` | At the exact boundary `a == b` |
| `==`, `!=` | Swap `==` and `!=` | Every time the comparison executes |

### Diagnostic Rules

| Rule Tag | What happened | How to fix |
|---|---|---|
| `[boundary-miss]` | Ordered comparison ran, but `a == b` was never exercised | Add a boundary test case with the exact value shown in the hint |
| `[weak-assertion]` | The comparison's boolean outcome flipped at runtime, yet all tests passed | Assert the affected return value / side effect in the named `TestXxx (file_test.go:line)`, or add `//offby:skip` if equivalent |
| `[uncovered]` | No test executed this comparison | Add a test covering this code path |
| `[no-tests]` | Package has no `*_test.go` files | Add unit tests for the package |

### Example Output

**Default (`-format lint`)** — `stdout` contains only clickable `file:line:col:` findings (empty when clean); `stderr` reports progress and a 1-line summary:

```console
$ offby ./...
calc.go:5:12: [boundary-miss] >= to > not caught: boundary age == 18 was never tested (saw age = 10, 25)
calc.go:18:7: [weak-assertion] == to != not caught: flipped in TestCheckAccess (calc_test.go:24, true -> false), yet all tests still passed (missing assertion or equivalent condition)
calc.go:24:9: [uncovered] < to <= not caught: no test executed this comparison
offby: 4 checks (1 passed, 3 gaps, 25.0% verified) in 633ms
```

**Verbose (`offby -v`)** — inspects every check (`PASS`, `FAIL`, `TIMEOUT`, `ERROR`), code snippet, caret, and captured `go test` output:

```console
$ offby -v ./pkg/calc
FAIL calc.go:5:12: [boundary-miss] >= to > (0.00s)
        return age >= 18
                   ^^
        Hint: boundary age == 18 was never tested (saw age = 10, 25)
PASS calc.go:13:11: > to >= (0.63s)
        --- FAIL: TestMaxBoundary (0.00s)
            calc_test.go:19: expected limit error at 100
```

---

## Suppressing Equivalent Checks (`//offby:skip`)

Some comparisons produce identical observable behavior at equality (for example, an idempotent fast-path check). Use `//offby:skip` without adding any dependencies:

```go
// Function-level skip
//offby:skip
func legacyCompare(a, b int) bool {
    return a > b
}

// Block-level skip (skips the entire if / for / switch / select / closure block)
if err != nil { //offby:skip
    if errors.Is(err, context.Canceled) {
        return nil, ErrCanceled
    }
    return nil, fmt.Errorf("fetch: %w", err)
}

// Line-level skip (inline or standalone comment immediately above a line/block)
if a > b { //offby:skip
    return 1
}
```

### Automatically Skipped Noise

`offby` skips known false-positive patterns out of the box:

| Pattern | Example | Why skipped |
|---|---|---|
| Generated files | `// Code generated ... DO NOT EDIT.` | Not hand-maintained (`ast.IsGenerated`) |
| Unequal compile-time constants | `unsafe.Sizeof(uintptr(0)) > 4` | `>` and `>=` evaluate to the identical constant boolean |
| Equivalent local clamps / truncation / min-max | `if x < y { x = y }`, `if len(s) > n { s = s[:n] }`, `if a > b { return a }; return b` | Both branches yield the identical value at equality with no side effects |
| Simple error propagation | `if err != nil { return T{}, fmt.Errorf("...: %w", err) }` | Idiomatic propagation; compound checks (`err != nil && !retry`) and success checks (`err == nil`) are still verified (disable via `-skip-err-propagation=false`) |

---

## CLI Reference

```text
offby [flags] [packages | file.go[:line[-end]] ...]
```

Positional arguments default to `./...` and accept Go package patterns (`./...`, `./pkg/calc`) as well as pinpoint `.go` file, single-line (`calc.go:18`), and line-range (`calc.go:10-25`) targets.

| Flag | Default | Description |
|---|---|---|
| `-cover` | `false` | Report boundary coverage and stop after the baseline pass (exits `0`) |
| `-diff` | | Only lint lines changed relative to this git ref (e.g. `origin/main`, `HEAD`) |
| `-format` | `lint` | Output format: `lint`, `json`, or `github` |
| `-json` | `false` | Shorthand for `-format json` (add `-v` for streaming NDJSON) |
| `-v` | `false` | Show every check (`PASS`/`FAIL`/`TIMEOUT`), code snippet, and `go test` output |
| `-dry-run` | `false` | List discovered checks without running tests |
| `-run` | | Regexp forwarded to `go test -run` |
| `-tags` | | Comma-separated build tags forwarded to `go list` and `go test` |
| `-short` | `false` | Forward `-test.short` to test binaries |
| `-workers` | `NumCPU` | Max concurrent package builds / test processes |
| `-timeout` | `30s` | Per-check timeout ceiling (auto-scaled from baseline duration unless explicitly set) |
| `-threshold` | `0` | Minimum verified % (`0`–`100`); `0` means any gap exits `1` |
| `-skip-err-propagation` | `true` | Skip idiomatic `if err != nil { return err }` propagation |
| `-version` | | Print version and exit |

### Exit Codes

| Code | Meaning |
|---|---|
| `0` | All selected checks passed (or met `-threshold`), `-cover` completed, `-dry-run` completed, or `0` eligible checks found |
| `1` | Unverified test gaps found (below `-threshold`), check execution error, broken baseline test suite, or interrupted run |
| `2` | Invalid configuration / target selector or project parse/build error |

### JSON Output (`-format json` / `-json`)

- `offby -format json` — Single summary object (`total`, `passed`, `timed_out`, `gaps`, `errors`, `canceled`, `verified_rate`, `duration`, `results`) where each result reports `status` (`passed`, `gap`, `timeout`, `error`, `canceled`), `rule` (`boundary-miss`, `weak-assertion`, `uncovered`, `no-tests`), `boundary` operand samples, and `flips` test call sites (`test`, `file`, `line`, `original`, `flipped`, `value`).
- `offby -format json -v` — Streaming NDJSON (one result line per check, followed by final summary).
- `offby -cover -format json` — Single boundary coverage object (`total`, `covered`, `boundary_coverage`, `results`).
- `offby -dry-run -format json` — Array of discovered check locations (`file`, `package`, `line`, `column`, `original`, `replacement`, `desc`, `source`).

---

## How It Works

1. **Discover & Filter** — Parses non-test `.go` files via `go/parser` & `go/types`, filters by pinpoint `file.go[:line[-end]]` targets, `-diff` changed lines, `//offby:skip`, and built-in equivalence rules.
2. **Single-Compile Overlay Instrumentation** — Embeds all selected checks for a package into one temporary `-overlay` runtime switched at runtime via `OFFBY_ID` (single-compile runtime condition switching, avoiding per-check recompilation) and builds **one** test binary per package. Source files on disk are untouched.
3. **Baseline Telemetry Pass** — Runs each test binary once unmodified (`OFFBY_ID=0`), recording reachability, per-site execution bounds, whether ordered comparisons hit `a == b`, and closest `<` / `>` operand values. Fails fast if the unmodified test suite is broken.
4. **Zero-Process & Runtime Verification** — Immediately flags `[uncovered]` and `[boundary-miss]` checks in `0s` without spawning subprocesses (mathematically exact across all Go ordered types, including `NaN` and `±0.0`). Remaining checks execute the pre-built binary with `OFFBY_ID=N`, capturing exact test call-stack flip traces for `[weak-assertion]` diagnostics and aborting runaway infinite loops in milliseconds.

---

## License

MIT
