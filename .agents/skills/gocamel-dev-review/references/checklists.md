# GoCamel Review & Development Checklists

Detailed rules to check when writing or reviewing GoCamel changes. Keep every finding tied to a concrete `file:line` and failure scenario.

## 1. Concurrency & Panic Safety

- **Panic containment**: Any processor invoked from a library-owned background goroutine (consumers, SEDA workers, async Multicast, parallel Splitter, WireTap, Timer) must run via `ProcessSafely(processor, exchange)`, never a direct `processor.Process(exchange)`.
- **Exchange cloning**: Before handing an `*Exchange` to concurrent goroutines/branches, clone it with `exchange.Copy()` or `exchange.CopyWithoutProperties()`. Flag any shared mutable exchange.
- **Mutex discipline**:
  - Document which struct fields each `sync.Mutex` / `sync.RWMutex` guards.
  - Keep critical sections minimal.
  - Never perform blocking I/O or call external processors while holding a lock.
- **Idempotent teardown**: When a client or connection is shared between a Producer and Consumer, guard closing with `sync.Once`.
- **Goroutine lifecycle**:
  - Every loop and channel `select` respects `ctx.Done()`.
  - `Stop()` cancels the context and waits on a `sync.WaitGroup`.
  - No goroutine can block indefinitely on a channel send or receive during shutdown.

## 2. Security & Hardening

- **Path traversal**: Validate any path, directory, or file name derived from headers (e.g. `CamelFileName`) or URI parameters with `gocamel.ValidatePath`, `gocamel.ValidatePathInDir`, `gocamel.ValidateRemotePath`, or `gocamel.IsSafePath`. Reject `..`, embedded `\x00`, and symlink escapes.
- **SQL injection**: Dynamic query values must use `?` placeholders. `CamelSqlQuery` header override must remain disabled unless the endpoint explicitly sets `allowHeaderOverride=true`.
- **Input sanitization**: External strings passed to filesystems or headers go through `gocamel.SanitizeInput`.
- **HTTP safety**:
  - Consumer must never echo inbound security headers (`Cookie`, `Authorization`, etc.) into outbound responses.
  - Request and response bodies remain size-bounded (default 32 MiB).
- **Exec safety**: Never concatenate unvalidated header or body content into shell commands.
- **Dependency isolation**:
  - Root `go.mod` must remain stdlib-only (allowed exceptions: `github.com/stretchr/testify`, `modernc.org/sqlite`).
  - Optional components requiring external libraries must live in `components/<name>/` with their own `go.mod` and a matching entry in `go.work`.

## 3. Core API, Errors & DSL

- **No DSL panics**: Chainable methods on `*RouteBuilder` return `*RouteBuilder` and accumulate invalid arguments or malformed expressions into `rb.errors` instead of panicking.
- **Validation**: Processors needing config validation implement `Validator` so `Route.Validate()` catches misconfigurations via `errors.Join`.
- **Error handling**:
  - Wrap errors with context using `%w`.
  - Check sentinel errors (`ErrStopRouting`, `ErrProcessorPanic`, `ErrHTTPStatus`) with `errors.Is`.
  - Do not silently swallow errors that route error handlers (`ErrorHandler`, `DeadLetterChannel`, `OnException`) need to see.
- **Header naming**: Well-known headers and properties use `Camel*` constants.
- **Language**: All code, comments, logs, error messages, and commit messages in English; Conventional Commits (`feat:`, `fix:`, `fix(security):`, `docs:`, `test:`, `refactor:`, `perf:`, `chore:`).

## 4. Testing Standards

- Use `github.com/stretchr/testify`: `require.*` for setup preconditions, `assert.*` for outcome assertions.
- Keep core tests in-memory (`direct`, `seda`, `chan`, `timer`, `httptest.Server`, `net.Pipe`); use in-memory fakes or temp dirs in component tests where possible.
- Replace arbitrary `time.Sleep` waits with `assert.Eventually` or channel `select` with `time.After`.
- Clean up contexts, servers, and temp files with `t.Cleanup` or `defer`.
- Every modified module must pass `go build ./...`, `go vet ./...`, and `go test -race ./...`.
