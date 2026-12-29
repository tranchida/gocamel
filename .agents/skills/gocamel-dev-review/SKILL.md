---
name: gocamel-dev-review
description: >-
  Use this skill when developing, scaffolding a new component, refactoring, or
  reviewing GoCamel code across the core module, components/*, observability/*,
  or dsl/yaml. Enforces GoCamel concurrency, security, stdlib-only root
  dependency, testify testing, error handling, and multi-module go.work
  verification standards.
---

# GoCamel Development & Review

Workflow for implementing, scaffolding components, or reviewing changes in GoCamel. Pair with the repo-root `AGENTS.md` and keep detailed rules in [checklists.md](./references/checklists.md).

## When to Use

- Implementing or modifying routes, EIPs, `RouteBuilder` DSL methods, consumers, producers, or `security.go`
- Scaffolding a new optional component module under `components/<name>/` (see [new-component.md](./references/new-component.md))
- Reviewing a `git diff`, staged changes, or PR for correctness, concurrency, or security issues
- Verifying multi-module changes across `go.work`

## Workflow

### 1. Locate & Scope Changes

- If `.codegraph/` exists, use `codegraph_explore` to inspect affected symbols, call paths, and blast radius before editing or reviewing.
- Identify every affected Go module in `go.work` (`.`, `components/<name>`, `observability/<name>`, `dsl/yaml`, `examples`).
- For reviews, inspect `git status`, `git diff`, and `git diff --staged`, then read surrounding context for each changed file.

### 2. Apply GoCamel Standards

Review or write changes against the three core areas in [checklists.md](./references/checklists.md):

1. **Concurrency & Panic Safety** — `ProcessSafely` in background goroutines, `exchange.Copy()` / `CopyWithoutProperties()` across concurrent branches, mutex documentation & short critical sections, `sync.Once` client teardown, `ctx.Done()` + `sync.WaitGroup` shutdown.
2. **Security & Module Isolation** — `ValidatePath*` / `IsSafePath` for header- or URI-derived paths, SQL `?` parameter binding & `allowHeaderOverride=true` gate, `SanitizeInput`, HTTP header isolation & bounded bodies (32 MiB default), `exec` safety, and zero new third-party dependencies in root `go.mod` (only `github.com/stretchr/testify` and `modernc.org/sqlite`).
3. **DSL, Errors & Tests** — `RouteBuilder` never panics (accumulates into `rb.errors`), `Validate()` checks, `%w` wrapping and `errors.Is` for sentinel errors (`ErrStopRouting`, `ErrProcessorPanic`, `ErrHTTPStatus`), `testify` (`require` for setup, `assert` for outcomes), `assert.Eventually` or timeout `select` instead of `time.Sleep`, and `t.Cleanup`.

If user-facing behavior changes, ensure bilingual documentation stays in sync across `README.md`, `README.fr.md`, `site/src/content/docs/en/`, and `site/src/content/docs/fr/`.

### 3. Verify

Run targeted checks for every modified module (avoid running unrelated modules unless core interfaces changed):

```bash
# Single or selected modules (build, vet, test -race)
./check.sh . components/<name>

# Full workspace check when core interfaces or go.mod/go.work change
./check.sh

# Include staticcheck & gosec (uses pinned tools via ./lint.sh)
./check.sh --lint
```

If a check fails, fix all reported errors before re-running.

### 4. Review Output Format

When reviewing code (without modifying files), report findings ordered by severity (`CRITICAL`, `HIGH`, `MEDIUM`, `LOW`):

- **`file:line`** — concise summary of the issue
- **Scenario** — the race interleaving, exploit path, or failure mode
- **Fix** — concrete, minimal change

If no issues are found, state that plainly and note which modules/checks were run.
