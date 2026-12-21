---
name: offby
description: Lint Go test suites for off-by-one boundary misses and weak assertions using `offby`. Use this skill after writing or modifying Go code or tests, before opening a PR, or when asked to verify boundary conditions and assertions that `go test -cover` misses.
---

# Go Test Linter & Boundary Verifier (`offby`)

Line coverage (`go test -cover`) only proves a line executed — it passes even when off-by-one boundaries (`>` vs `>=`) are untested or assertions ignore the result. `offby` lints Go test suites against comparison boundaries (`>`, `>=`, `<`, `<=`) and equality checks (`==`, `!=`) in a single package build and prints runtime value hints.

## Install (if `offby` is not on `PATH`)

```bash
go install github.com/fchimpan/offby/cmd/offby@latest
```

## Workflow for Coding Agents

### 1. Lint only what you changed

After writing or updating Go code or `*_test.go` files, run `offby` scoped to your diff or edited file:

```bash
# Uncommitted & branch edits relative to HEAD or main
offby -diff HEAD ./...

# Single edited file
offby path/to/file.go
```

`stdout` emits one `file:line:col: [rule] ...` diagnostic per test gap and exits `0` with empty `stdout` when every check passes.

### 2. Act on each lint rule

| Rule | Meaning | Action |
|---|---|---|
| `[boundary-miss]` | Ordered comparison ran, never hit `a == b` | Add a test case exercising the exact boundary value reported in `(saw ...)` |
| `[weak-assertion]` | Comparison flipped (`true -> false` or `false -> true`) in the named `TestXxx (file_test.go:line)`, yet tests still passed | Strengthen the assertion in that test, **or** add `//offby:skip` if both outcomes are genuinely equivalent by design |
| `[uncovered]` | No test executed the comparison | Add a test reaching that branch |
| `[no-tests]` | Package has no `*_test.go` files | Create unit tests for the package |

### 3. Pinpoint re-verify in milliseconds

After adding or strengthening a test case, re-verify the exact line or range instead of re-running the whole repository:

```bash
offby path/to/file.go:42
offby path/to/file.go:35-50
```

## Guardrails

- **Never write tautological tests just to silence an equivalent check.** If changing `>` to `>=` or `==` to `!=` produces identical observable behavior for every valid input (e.g. an idempotent fast-path cache check), annotate the line or block with `//offby:skip` and a brief comment explaining why.
- Use `offby -cover ./...` for an instant `1x go test` boundary-coverage audit when exploring an unfamiliar codebase.
