# AGENTS.md

This file provides guidance to AI coding agents (Codex, Gemini / Antigravity, Cursor, Claude Code, Copilot) working in this repository.

## Positioning & Design Philosophy

`offby` is a **Test Linter & Boundary Verifier for Go** that catches the off-by-one boundary gaps and weak assertions `go test -cover` misses. It prioritizes **signal-to-noise ratio and linter-grade speed** over exhaustive fault injection, targeting strictly ordered comparisons (`>`, `>=`, `<`, `<=`) and equality checks (`==`, `!=`). Do not propose adding noisy checks (arithmetic operators, arbitrary statement deletion, etc.) unless explicitly requested.

Key principles:
- **Test Linter UX** — `file:line:col: [rule]` diagnostics on `stdout`, progress/summary on `stderr`, pinpoint `file.go[:line[-end]]` targets, and `-format github` for zero-config PR annotations
- **Linter-grade speed** — single test-binary build per package (runtime switching via `OFFBY_ID`), 0-subprocess instant diagnosis for `uncovered` and `boundary-miss`, runs in seconds
- **High signal** — automatically skips generated files, unequal compile-time constants, equivalent clamps/min-max, and idiomatic `if err != nil { return err }`; every finding should represent an actionable test gap
- **Non-destructive & zero dependencies** — instruments via Go's `-overlay` flag using only the Go standard library; source files are never modified

## Commands

```bash
go test ./... -race                               # Run all tests in parallel
go test ./internal/linter -run TestDiscover -race # Run a single test
go vet ./...                                      # Lint
go fix ./...                                      # Modernize code
go build -o offby ./cmd/offby                     # Build binary
```

## Architecture

Pipeline: **`cmd/offby` -> `internal/cli` -> `internal/linter` -> `internal/report`**

- **`cmd/offby/`** — Thin binary entry point (`main.go`): signal handling (`SIGINT`/`SIGTERM`) and exit codes.
- **`internal/cli/`** — CLI flag parsing (`run.go`, `config.go`), pinpoint `file.go[:line[-end]]` target selectors (`target.go`), git merge-base diff filter (`diff.go`), and end-to-end CLI integration tests.
- **`internal/linter/`** — Core verification engine:
  - `rule.go`, `equality.go`, `clamp.go` — Ordered comparison (`<`, `<=`, `>`, `>=`) and equality (`==`, `!=`) check discovery, equivalent clamp/min-max pruning, and `if err != nil { return err }` skipping.
  - `engine.go`, `instrument.go` — Package resolution (`go list -json`), `//offby:skip` handling, single-compile AST `-overlay` instrumentation (`offby_runtime.go`), and parallel `go test -c -overlay` binary building.
  - `baseline.go`, `flip.go`, `runner.go`, `diagnosis.go` — Baseline value telemetry, 0-subprocess `[uncovered]` and `[boundary-miss]` diagnosis, runtime boolean flip stack attribution, dynamic timeouts, and in-process infinite-loop detection.
- **`internal/report/`** — Formatters for `lint` (default `file:line:col: [rule]`), `json` / NDJSON, and `github` (workflow annotations + `$GITHUB_STEP_SUMMARY`).
- **`internal/process/`** — Cross-platform process-group cancellation and bounded output tail buffers.
- **`skills/offby/SKILL.md`** — Portable Agent Skill teaching AI coding assistants to verify boundary and assertion coverage with `offby`.

## Code Style

- Prefer table-driven tests
- Prefer real implementations over mocks where practical
- Run `go fix ./...` to keep code modernized
