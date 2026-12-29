# Scaffolding a New GoCamel Component

Procedure for creating a new optional component module under `components/<name>/`. Component names are lowercase.

## 1. Module Setup

- Create `components/<name>/` with its own `go.mod`:
  - `module github.com/tranchida/gocamel/components/<name>`
  - `go 1.27.0`
  - Require `github.com/tranchida/gocamel` at the same version used by sibling components (check e.g. `components/redis/go.mod` or `components/jev/go.mod`).
  - Require `github.com/stretchr/testify`.
- Copy `LICENSE` from a sibling component.
- **Never** add the external library to the root `go.mod`.

## 2. Workspace Registration

- Add `./components/<name>` to `go.work` in alphabetical order.
- Run `go mod tidy` inside `components/<name>/`.

## 3. Code (`<name>_component.go`)

Implement the 4-pillar contract, modeled on `components/redis/redis_component.go`:

- **Component**: `CreateEndpoint(uri string)` parses the URI with `gocamel.ParseURI` and reads parameters using `gocamel.GetConfig*` helpers.
- **Endpoint**: Implements `URI()`, `CreateProducer()`, and `CreateConsumer(processor)`. Guard shared client/connection closure with `sync.Once`.
- **Producer**: Implements `Start(ctx)`, `Stop()`, and `Process(exchange)`. Populate `In`/`Out` messages and define header constants with the `Camel<Name>*` prefix.
- **Consumer**: Starts a background goroutine that respects `ctx.Done()`, calls `gocamel.ProcessSafely(c.processor, exchange)`, and waits on a `sync.WaitGroup` in `Stop()`.
- Wrap errors with `%w` and context; validate any header- or URI-derived paths with `gocamel.ValidatePath*` / `gocamel.IsSafePath`.

## 4. Tests (`<name>_component_test.go`)

- Use `github.com/stretchr/testify` (`require` for setup preconditions, `assert` for outcomes).
- Prefer in-memory fakes or temporary directories over external live services.
- Use `assert.Eventually` or a timeout `select` instead of arbitrary `time.Sleep`.
- Clean up resources with `t.Cleanup`.

## 5. Bilingual Documentation & Changelog

- Document the new component in both languages:
  - `README.md` and `README.fr.md`
  - `site/src/content/docs/en/` and `site/src/content/docs/fr/`
- Add an entry to `CHANGELOG.md` under the unreleased section.

## 6. Verification & Commit

- Run:
  ```bash
  ./check.sh components/<name>
  ```
- Also review the new code against [checklists.md](./checklists.md).
- All code, comments, and error messages must be in English.
- If asked to commit, use Conventional Commits: `feat(<name>): ...`.
