# Changelog

All notable changes to this project are documented in this file.

## [Unreleased]

## [v1.4.0] - 2026-12-29

Feature release bringing full EIP coverage to the YAML Route DSL (`aggregate`, `circuitBreaker`, `claimCheck`, `loadBalance`, `resequence`, `saga`, route-level `onException`, `split` by `xpath`, and `rss` data format), adding five built-in core `AggregationStrategy` implementations, and introducing a persistent NATS JetStream KeyValue `AggregationRepository` (`NATSKVAggregationRepository`) in `components/nats`. No breaking change. Every component, DSL and observability module at v1.4.0 requires core v1.4.0.

### Added

- **Core built-in aggregation strategies & helpers**: added `GroupedBodyAggregationStrategy` (`NewGroupedBodyAggregationStrategy`), `GroupedMessageAggregationStrategy` (`NewGroupedMessageAggregationStrategy`), `UseLatestAggregationStrategy` (`NewUseLatestAggregationStrategy`), `UseOriginalAggregationStrategy` (`NewUseOriginalAggregationStrategy`), and `StringConcatAggregationStrategy` (`NewStringConcatAggregationStrategy`); exported `ErrorPattern(pattern)` for substring/wildcard matching in `OnException`; exported lossless `MarshalExchangeData` and `UnmarshalExchangeData` helpers shared across persistent repositories.
- **YAML DSL full EIP coverage (`dsl/yaml`)**: added `aggregate` (with built-in strategy names `groupedBody`, `groupedMessage`, `useLatest`, `useOriginal`, `stringConcat`, custom bean override, `completionSize`, `completionTimeout`, `completionPredicate`, `aggregationRepository`, and optional nested `steps`), `circuitBreaker` (with `onFallback`), `claimCheck` (shared default in-memory repository), `loadBalance` (`roundRobin`, `random`, `custom`), `resequence`, `saga` (`actions` with `compensation`), route-level `onException`, `split` by `xpath`, and `rss` data format in `marshal`/`unmarshal`, all projected cleanly in `ParseGraph` / `RouteSpec.FlowGraph()`.
- **NATS JetStream KV aggregation repository (`components/nats`)**: added `NATSKVAggregationRepository` (`NewNATSKVAggregationRepository`, `NewNATSKVAggregationRepositoryFromJetStream`) implementing `gocamel.AggregationRepository` and `gocamel.ListableAggregationRepository` with reversible base64url key encoding, prefix isolation, lossless binary/header/property serialization, and automatic completion-timeout recovery across restarts/failover.

## [v1.3.0] - 2026-12-28

Feature release adding NATS JetStream support (durable Pull consumers, explicit/automatic acknowledgements, deduplication and DLQ), YAML DSL placeholders, secret resolution, dry-run validation and route graph export, core global interceptors and route lifecycle state events, and migrating `components/smb` to the maintained `cloudsoda/go-smb2` fork. No breaking change. Every component, DSL and observability module at v1.3.0 requires core v1.3.0.

### Added

- **Core global interceptors (`CamelContext.AddGlobalInterceptor`)**: registers context-wide `RouteInterceptor` wrappers applied outermost (in registration order, before route-level `Route.Intercept` interceptors) to every route on `Build()` and `Start()`, including YAML-loaded and hot-reloaded routes.
- **Core route lifecycle state events (`CamelContext.OnRouteStateChange`, `Route.State`)**: observes `RouteState` transitions (`starting`, `started`, `stopping`, `stopped`, `failed`) via `RouteStateEvent` with an idempotent unsubscribe function; notifications run outside internal lifecycle locks with panic recovery.
- **NATS JetStream (`components/nats`)**: full JetStream support via `nats-js:` (or `nats:?jetstream=true`) built on `nats.go/jetstream`, including opaque wildcard URIs (`nats-js:orders.>`), durable Pull consumers (`stream`, `durable`, `queueGroup`, `deliverPolicy`, `maxDeliver`, `ackWait`, `maxAckPending`, `prefetch`), synchronous publishes with `PubAck` (`publishTimeout`), `msgIdHeader` -> `Nats-Msg-Id` deduplication, `ackPolicy=auto` (UnitOfWork `Synchronization` with `Ack`/`DoubleAck`, `NakWithDelay` via `nakDelay`, and automatic DLQ routing via `dlqSubject`/`dlqStream` with `X-DLQ-*` diagnostic headers), and `ackPolicy=manual` via `nats.GetJetStreamAck(exchange)` (`JetStreamAck`).
- **NATS connection & header improvements (`components/nats`)**: Core NATS `queueGroup` competing consumers, `token` auth option (masked in `URI()` and logs), `SetDefaultServers`, `SetDefaultConn(*nats.Conn)` for externally managed shared connections, `SetDialOptions(...nats.Option)` for TLS/NKey/JWT, exact outbound header casing preservation, `forwardHeaders` allowlist, graceful stop flushing in-flight exchanges and final JetStream acknowledgements, and `CamelNATS*` JetStream metadata headers.
- **YAML DSL placeholders & secrets (`dsl/yaml`)**: typed `{{prop:<key>}}`, `{{prop:<key>:<default>}}`, and `{{secret:<key>}}` placeholders via `WithPropertyResolver` (`PropertyResolver`, `MapPropertyResolver`, `PropertyResolverFunc`) and `WithSecretResolver` (`SecretResolver`, `MapSecretResolver`, `SecretResolverFunc`). Go template expressions (`{{.Name}}`) are left untouched; inline defaults are forbidden on secrets.
- **YAML DSL dry-run validation & graph export (`dsl/yaml`)**: `ParseAndValidate`, `ParseGraph`, and `ParseGraphFromFile` (with `WithValidationContext`, `WithAllowedSchemes`, `WithRequirePlaceholders`) validate routes without mutating a `CamelContext` and return a JSON-serializable `*yamldsl.Graph` (`Routes`, `Properties`, `Secrets`, `EndpointSchemes`, `ReferencedBeans`) plus `RouteSpec.FlowGraph()` for flat node/edge UI rendering.
- **Examples**: added `examples/nats-jetstream-yaml` demonstrating NATS JetStream, YAML DSL placeholders/secrets, and graph export with an embedded NATS server test suite.

### Changed

- **`smb` (`components/smb`)**: migrated the SMB2 client library from `github.com/hirochachacha/go-smb2` to the maintained fork `github.com/cloudsoda/go-smb2`.
- **Documentation site**: updated the Hugo Relearn theme to 9.7.1, added a GoCamel favicon, and repaired French security documentation links.

### Security

- **YAML DSL secrets (`dsl/yaml`)**: resolved secret values are scrubbed from all returned errors, escaped according to URI position to prevent parameter injection, never passed through the Simple Language parser (preventing `${...}` injection), excluded from exported `Graph` structures (alongside masked URI credentials), and rejected in `log` and predicate steps (`filter`, `choice.when`, `validate`).
- **NATS headers (`components/nats`)**: outbound messages strip `Camel*`, sensitive credential headers (`Authorization`, `Cookie`, `Proxy-Authorization`, `Set-Cookie`, `WWW-Authenticate`), and reserved NATS protocol headers, and reject CR/LF/NUL control characters; inbound `Camel*` headers are stripped.

## [v1.2.0] - 2026-12-23

Correctness release following a full code review: messages lost without an error, payloads altered on the way, and a few inputs able to stop a process or keep a CPU busy. Several points listed under Changed are visible in existing routes. Every component, DSL and observability module at v1.2.0 requires core v1.2.0 (the modules use the new `FormatValue`, `PayloadBytes`, `ValidateFileOptions` and `SimpleTemplate.EvaluateValue`).

### Changed

- **Unsupported bodies are errors**: a map, a slice or a struct sent to `file`, `ftp`, `sftp`, `smb`, `kafka`, `nats`, `stomp`, `redis`, `grpc`, `mail`, `telegram`, `webex`, `net`, `exec` (stdin) or an AI component used to be sent as its Go representation (`map[id:1]`) or as an empty payload. Marshal it first. Readers, numbers, booleans, errors and `fmt.Stringer` values are accepted everywhere.
- **`kafka` acknowledgements**: the producer waits for all the in-sync replicas (new `acks` option: `all` by default, `one`, `none`). It did not wait for any acknowledgement, so a message that was never stored was reported as sent.
- **`kafka` consumer**: creating a consumer without `groupId` nor `partition` is an error. It silently read partition 0 only.
- **`CamelFileName` with `recursive=true` (`file`, `ftp`, `sftp`, `smb`)**: the header is the path relative to the endpoint directory (`sub/a.txt`), as in Apache Camel, instead of the base name: files with the same name in two directories overwrote each other at the destination. Use `${file:onlyname}` for the former value.
- **`move` and `moveFailed` with `recursive=true` (`ftp`, `sftp`, `smb`)**: the subdirectory of the file is kept under the target directory (`/done/sub/a.txt` instead of `/done/a.txt`), for the same reason.
- **`fileExist` and `readLock`**: an unknown value is an error, and the case is ignored. A typo, or `fileExist=append` in lower case, used to overwrite the file.
- **Idempotent consumer**: an exchange whose key is empty or has a missing placeholder fails. All of them shared one key, so every message but the first was dropped as a duplicate.
- **Large JSON integers**: integers beyond 2^53 are decoded as `json.Number` instead of a rounded `float64`.
- **HTTP**: the values of a repeated request header are joined with `, ` (`; ` for `Cookie`) instead of being cut to the first one, and the default client honours `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` and uses HTTP/2 when the server supports it.
- **`pop3` sessions**: the consumer opens a session for each poll by default (`disconnect=true`), because a POP3 session does not see the messages that arrive after it was opened.
- **`webex`**: `ignoreEmptyMessages` no longer drops the messages that have files and no text.

### Added

- **`gocamel.FormatValue` and `gocamel.PayloadBytes`**: the text form of a header or body value, and the bytes to send for a body, for custom components.
- **`gocamel.ValidateFileOptions`**: checks the `fileExist` and `readLock` options of a file-based endpoint.
- **`SimpleTemplate.EvaluateValue`**: the value of a single placeholder, not converted to text.
- **`timer`**: `period` and `delay` accept Go durations (`5s`) besides milliseconds.
- **`sql-stored`**: a `[]any` or scalar slice body gives positional `IN` parameters.
- **YAML DSL**: `split` with `simple: "${body}"` gives one exchange per element of a list.

### Security

- **YAML route files**: an alias placed inside its own anchor ended the process with a stack overflow, and nested aliases could exhaust the memory. Both are now errors.
- **XPath and XSD**: comparing two node-sets and checking a long number took quadratic time, so a small document could keep a CPU busy. Both are linear. The same applies to documents with many CDATA sections.

### Fixed

- **Predicates**: `!${a}`, `not ${a}`, `${a} and ${b}` and `${a} or ${b}` were evaluated as strings, which are always true, in `Filter`, `When` and `Validate`.
- **Simple, JSONPath, `Interpolate`**: a `[]byte` value was rendered as a list of integers and a JSON number in scientific notation (`1.2345678e+07`).
- **JSON, XML, CSV**: a UTF-8 byte order mark at the start of a payload is ignored.
- **XSD**: recursive types and groups compile whatever the order of the declarations, chameleon and circular includes resolve, `xs:boolean` schema attributes accept `1` and `0`, element defaults are applied, `\w` and `\d` follow Unicode, and range facets work on gregorian types and durations.
- **Aggregator**: a repository error during a timeout completion is retried instead of abandoning the group. The SQL repository restores `[]byte` bodies, headers and properties (rows already stored stay readable).
- **Circuit breaker**: a half-open probe that ends with `ErrStopRouting` (a filter, a buffering aggregator) closes the circuit, which otherwise stayed open for good.
- **`Stop()`** in a branch of a multicast or a splitter no longer stops the parent route.
- **`exec`**: on Unix, `timeout` also kills the processes started by the command. `Send` waited for them.
- **`sql`**: `WITH ... INSERT/UPDATE/DELETE` gives the number of affected rows.
- **Configuration**: the `USERNAME` variable that Windows always defines no longer replaces the `username` option.
- **`file`**: the initial scan honours `readLock=changed` instead of consuming files that are still being written, the files of a directory moved into the watched tree are consumed, and `file:dir` URIs name a directory.
- **`ftp`, `sftp`, `smb`**: `Stop()` lets the current file finish. Its connection was closed before the file was deleted, moved or unlocked, so the file was consumed again. A cancelled `Send` no longer hangs on a silent server, and the FTP producer creates the missing directories.
- **`stomp`, `nats`**: the producer reconnects once its connection is closed, instead of failing until the route is restarted.
- **`mail` (SMTP)**: non-ASCII subjects and display names are encoded (RFC 2047).
- **`mail` (IMAP, POP3)**: a message with several text parts keeps all of them instead of the last one, and attachments with the same name are numbered instead of overwriting each other. With `fetchSize`, messages that always fail no longer keep the others from being processed, and in IDLE mode the messages beyond `fetchSize` no longer wait for the next notification.
- **`mail` (POP3)**: each message is processed once. Without `delete=true`, every poll processed the whole mailbox again. The unique IDs (`UIDL`) are kept in memory.
- **`grpc`**: the producer no longer forwards the HTTP headers that describe a connection, nor the headers that are not valid metadata (unless `forwardHeaders` lists them): a request received by an `http` consumer could not be sent to a gRPC server.
- **`ollama`**: the `system` option also applies to the `chat` mode.
- **YAML DSL**: `split` with `tokenize` gave no part at all for a `[]byte` body, which is what the file and network consumers produce.

## [v1.1.0] - 2026-12-20

Feature release: stdlib-only XPath 1.0 and XML Schema (XSD) validation in the core, a declarative YAML route DSL (new `dsl/yaml` module), the new Cisco Webex component (`components/webex`), and a fix for Simple predicates with operators between placeholders. No breaking change. Every component, DSL and observability module at v1.1.0 requires core v1.1.0 (`dsl/yaml` uses the new `RouteBuilder.Within`).

### Added

- **XPath 1.0 (core, stdlib-only)**: `gocamel.XPath(expr, opts...)` / `CompileXPath` / `EvaluateXPath` implement `Expression` and the new `Predicate` interface (all axes except `namespace::`, predicates, operators, core function library plus `ends-with`/`upper-case`/`lower-case`, `$var` resolved from headers then properties, namespace prefixes via `XPathNamespace`, result types via `XPathResult`, header source via `XPathHeader`). Usable in `Filter(...)`, `Validate(...)`, `Choice().WhenPredicate(...)` / `WhenXPath(...)`, `SplitXPath(...)` (self-contained XML fragments) and the Simple Language (`${xpath:...}`). Parsing and evaluation are bounded by `MaxXMLDepth`, `MaxXMLNodes`, `MaxXPathExpressionLength` and `MaxXPathNodeVisits`.
- **XML Schema validation (core, stdlib-only)**: `ParseXSDSchema`, `LoadXSDSchema` (local `xs:include`/`xs:import` confined to the schema directory), `LoadXSDSchemaFS` (`embed.FS`), `XSDSchema.Validate`, the `ValidateXSD` / `ValidateXSDSchema` DSL steps and the default `validator:` component (`headerName` option, `NewValidatorComponentFS`). Failures return `*XSDValidationError` with line/path/message issues, matching `ErrSchemaValidation` and `ErrValidationFailed`. `io.Reader` bodies read by XPath or the validator are cached as `[]byte` so later processors still see the payload.
- **`Filter`, `Validate` and `Choice`** accept any `gocamel.Predicate` (`PredicateFunc` adapter).
- **YAML route DSL (`dsl/yaml`)**: new independent module `github.com/tranchida/gocamel/dsl/yaml` (package `yamldsl`) that loads routes from YAML files in a subset of the Apache Camel YAML DSL syntax (`route`/`from` entries, `parameters`, `simple`/`constant` expressions in the three Camel forms). 33 steps are mapped onto the fluent `RouteBuilder` DSL, including nested `choice`, `filter`, `split` (`tokenize`/`simple`), `loop`, `multicast`, `pipeline` and `doTry`/`doCatch`/`doFinally` blocks, routing EIPs, flow control, `marshal`/`unmarshal` (json, xml, csv, zip, tarGz) and a route-level `deadLetterChannel` error handler. Processors, aggregation strategies and idempotent repositories are referenced by registry name. Unknown steps and keys are rejected with the YAML line and column, loading is atomic, and inputs are capped at 16 MiB.
- **`RouteBuilder.Within`**: fills any `ProcessorContainer` (`Pipeline`, `Splitter`, `LoopProcessor`, `Multicast`, ...) with the full fluent DSL through a child builder that shares the route's lifecycle and error accumulation. It is the building block behind the YAML DSL nested blocks.
- **`webex`**: independent `components/webex` module for Cisco Webex bots without webhooks or public URLs. The consumer connects outbound via Mercury WebSocket (`github.com/3rg0n/webex-message-handler/go`, with U2C region discovery, WDM registration, KMS/JWE decryption, self-message filtering, optional `allowedDomains`/`allowedEmails` access control, and bounded concurrency); the producer sends Markdown or plain-text messages via `POST /v1/messages` with automatic regional room and thread (`parentId`) ID resolution through paginated `GET /rooms`, a bounded in-memory cache, same-origin `Link` pagination validation, disabled redirects, token redaction, and opt-in `allowHeaderOverride`.

### Fixed

- **Simple predicates with operators between placeholders**: `Filter`, Choice `When` and `Validate` evaluated a template such as `${header.type} == 'order'` (the Apache Camel form, already shown in the docs) as the string `order == 'order'`, which is truthy whatever the value, so every exchange matched. Such templates are now compiled to one typed Simple expression (`(header.type) == 'order'`), including `&&`/`||`, `contains`, `in`, ... and comparisons between placeholders. Malformed predicates (e.g. `${header.a} == `) and placeholders inside quoted literals in a predicate are reported at build time. Templates without operators between placeholders keep their string semantics. New `SimpleTemplate.PredicateError()`.

## [v1.0.0] - 2026-11-23

First stable release following a full codebase security, concurrency, and correctness audit across the core routing engine, Simple Language, JSONPath, DataFormats, all 17 optional components, and observability modules. Includes Ollama Cloud support, CVE dependency upgrades, and breaking or visible hardening changes listed under Changed and Security. Every component and observability module at v1.0.0 requires core v1.0.0.

### Added

- **`ollama`**: Ollama Cloud support. When the `OLLAMA_API_KEY` environment variable is set, the producer authenticates with a Bearer token, so `host=https://ollama.com` works without an `ollama signin` setup. The key is read from the environment only, never from the URI, and is sent only to `ollama.com` and its subdomains, over HTTPS. Other hosts, such as a local or LAN server, use the standard client and never receive it, so a key exported for the `ollama` CLI does not affect them.

### Changed

- **`sql-stored` parameters (breaking)**: unordered `map[string]any` bodies are now rejected for stored procedure calls (pass an ordered `[]gocamel.StoredProcedureParam` slice instead), and `ParamDirectionOut` / `ParamDirectionInOut` parameters return an error rather than being bound silently as plain `IN` values without output retrieval.
- **`sql` & `sql-stored` options (breaking)**: SQL endpoint options (`query`, `procedure`, `dataSourceRef`, `outputType`, `batch`, `transacted`, `noop`, `allowHeaderOverride`) are now read strictly from URI query parameters, ignoring environment variables so `GetConfigValue` env lookups cannot override queries or enable `allowHeaderOverride`.
- **Empty-result `In.Body` clearing (`sql`, `mongodb`, `redis`)**: when `sql` (`outputType=SelectOne`), `mongodb` (`operation=findOne` on `mongo.ErrNoDocuments`, also setting `CamelMongoDbResultTotal=0`), or `redis` (`command=GET` on `redis.Nil`) yields no result, both `In.Body` and `Out.Body` are cleared to `nil` so downstream steps and `GetResponse()` do not retain the input query, filter, or key.
- **`grpc` consumer TLS & response semantics (breaking)**: `GRPCConsumer` now enforces TLS 1.2+ and rejects `insecure=false` unless both `certFile` and `keyFile` are set (and rejects `certFile`/`keyFile` when `insecure=true`); certificate paths are validated with `IsSafePath`. `GRPCConsumer` reads the response via `exchange.GetResponse()`, accepts only `CamelGrpcStatusCode > 0` for errors, and sanitizes internal error details. `GRPCProducer` now honors the endpoint `timeout` and filters `Camel*` headers.
- **`direct` lifecycle**: `DirectProducer.Send` now requires the target `DirectConsumer` to be started (`Start()`), and `DirectConsumer.Start`/`Stop` transitions are serialized.
- **`http` redirects & gzip handling**: `NewHTTPComponent` installs a default `CheckRedirect` policy that refuses HTTPS→HTTP downgrade redirects and strips sensitive credential headers (`Authorization`, `Cookie`, `Cookie2`, `Proxy-Authorization`, `X-Api-Key`, `Api-Key`, `X-Auth-Token`) on cross-origin redirects; customize or restore via `HTTPComponent.SetCheckRedirect`. The producer drops outbound `Accept-Encoding` headers so `http.Transport` manages gzip negotiation and transparent decompression cleanly.
- **Archive entry paths (`zip`, `tar.gz`)**: `UnmarshalZip` and `UnmarshalTarGz` reject entry names starting with `/` or `\` (along with null bytes, control characters, UNC paths, and `..` traversal) instead of stripping leading slashes.
- **`template` encoding & path confinement**: non-UTF-8 `encoding` URI values fail fast at endpoint creation (only UTF-8 is supported), and `CamelTemplatePath` header overrides are confined to the endpoint template directory via `ValidatePathInDir`.
- **AI components (`anthropic`, `openai`, `ollama`, `jev`)**: all four producers reject `nil` bodies and hostless/opaque `baseURL` values, refuse 3xx redirects that could leak credentials, and bound HTTP response bodies to `DefaultMaxBodySize` (32 MiB). `anthropic` disables SDK environment auto-loading (`option.WithoutEnvironmentDefaults()`), reads `ANTHROPIC_API_KEY` as fallback, validates and applies `temperature` in `[0.0, 1.0]` (including `AnthropicTemperature`), and guards nil responses. `openai` reads `OPENAI_API_KEY` as fallback. `ollama` supports `ollama://mode` path URIs, validates `think` values, and caps cloud error snippets to 512 bytes.
- **`mail` polling & size defaults**: fixed `DefaultPollDelay` from `60µs` (`time.Duration(60000)`) to `60s` (`60000 * time.Millisecond`), rejected non-positive poll/timeout overrides back to defaults, and bounded `maxMessageSize` to `DefaultMaxBodySize` (32 MiB) when unset or `<= 0`.
- **`file` producer directory requirement**: when the endpoint path is a directory, the `CamelFileName` header is required and confined inside the endpoint directory.
- **Bounded in-memory repositories**: `MemoryIdempotentRepository` defaults to `DefaultMemoryIdempotentRepositorySize` (`100_000` entries) and `MemoryClaimCheckRepository` defaults to `DefaultMemoryClaimCheckRepositorySize` (`10_000` entries, generating UUID keys), with `NewMemoryIdempotentRepositoryWithCapacity` and `NewMemoryClaimCheckRepositoryWithCapacity` for custom bounds.
- **`cron` `repeatCount=0` & `deleteJob=false`**: `trigger.repeatCount=0` returns immediately without scheduling; `deleteJob=false` retains the job entry on `Stop()`; unspaced `TZ=`/`CRON_TZ=` prefixes are rejected upfront instead of panicking inside `robfig/cron`.

### Security

- **Dependency upgrades**: upgraded `google.golang.org/grpc` to `v1.85.0`, `golang.org/x/crypto` to `v0.59.0`, `github.com/pkg/sftp` to `v1.13.12`, `go.opentelemetry.io/otel` (and sub-modules) to `v1.47.0`, and `github.com/nats-io/nats-server/v2` to `v2.15.3` (`nats.go` `v1.55.0`).
- **URI credential redaction**: unified 18 sensitive query keys across `RedactURI` and `GetConfigValue` (`password`, `pass`, `passwd`, `secret`, `token`, `passcode`, `apikey`, `api_key`, `apitoken`, `authorizationtoken`, `accesstoken`, `access_token`, `accesskey`, `access_key`, `clientsecret`, `client_secret`, `privatekey`, `private_key`), guarded `?`/`#` authority boundaries and `;`-prefixed secrets in `RedactURI`, redacted `servers` credentials in `nats`, validated bot token syntax and redacted tokens in `telegram` errors, and applied `RedactURI` across Core, EIP, and component errors and logs.
- **Dynamic URI injection & SSRF**: `RecipientList`, `RoutingSlip`, `DynamicRouter`, and `PollEnrich` evaluate URIs per candidate via `SimpleTemplate.EvaluateURI` with position-aware escaping (`uriValueEscaper`), and `InterpolateURI` guards scheme/authority boundaries against SSRF and option injection.
- **Path & SQL validation (`security.go`)**: added `ConfineFileName`, hardened `ValidateRemotePath` against CR/LF and traversal, fixed `ValidatePathInDir` symlink checks on non-existent targets, and isolated 4 lexical SQL dialects (single-quote, double-quote, backtick, dollar-quoting, comments) in `validateSQLQuery`.
- **`exec` confinement**: confined `CamelExecCommandWorkingDir` and `outFile` against traversal and symlinks, enforced relative path checks, and ensured clean process cancellation.
- **Archive & DataFormat hardening**: added ZipCrypto CRC verification (`zipcrypt.go`) and WinZip AES pre-decrypt MAC verification (`verifySectionMAC`); rejected trailing tokens/data in `JSONDataFormat`, `XMLDataFormat`, and `RSSDataFormat`; fixed `CSVDataFormat` custom record separators and embedded nil struct pointer lookups.
- **Simple Language & JSONPath**: replaced the Simple expression evaluation cascade with a recursive-descent parser (`simple_language_parser.go`), closing swallowed operators, `!` precedence bugs, and reflection/slice panics; eliminated float/string comparison juggling (`==`/`!=`), switched `file:length` / `file:size` to `int64`, made rune-indexing/padding string functions (`capitalize`, `padstart`, `padend`, `substring`) UTF-8 rune-aware (while `size`/`length` returns byte length on strings), used a quote-aware `${...}` scanner, and enforced an atomic cap on the compiled regex cache. Hardened JSONPath with quote-aware bracket parsing, negative slices, `$..[...]`/`$..*`, cycle detection, and depth (`1000`), result (`100_000`), and node-visit (`1_000_000`) DoS bounds.
- **Transport & storage security**: blocked 19 reserved STOMP protocol headers and `\x00` framing bytes; blocked CR/LF command injection in FTP; skipped symlinks during `file` and `smb` traversal and closed `file` symlink TOCTOU (`O_NOFOLLOW` on Unix) and OOM bypasses; made `MatchFileName` fail closed on malformed patterns.

### Fixed

- **Core engine, DSL & lifecycle**: eliminated `MessageHistory` data race, orphaned routes on `RemoveRoute` (with refcounting) and `ManagementServer` races, reversed `stopResources` teardown order, added recursive `Route.Validate()`, isolated `Exchange.Done` panics, and eliminated `lazyProducer` lock contention; made `RouteBuilder.Build()` fail-closed and detach failed routes, replaced embedded `*RouteBuilder` on `SplitDefinition`/`MulticastDefinition`/`PipelineDefinition`/`LoopDefinition` with explicit forwarding methods, validated nil DSL inputs, and propagated dynamic route IDs to `Log*` processors.
- **EIPs & Observability**: detached `Saga` compensation context from cancelled exchange contexts and propagated `Out`; fixed `DeadLetterChannel` synchronization leaks and `IsDeadLettered` handling; fixed `OnException` and `DoTry`/`DoCatch`/`DoFinally` `Out` reset and error handling; added `Validator` and an ABA generation counter to `CircuitBreaker`; required positive `delay` in `ParsePollingOptions`; fixed `WireTap` cancellation and concurrency bounding; resolved `Aggregator` and `Resequencer` lifecycle/concurrency races; restored `Exchange.Context` across `ErrStopRouting` in `observability/otel`; fixed concurrent collector registration in `observability/prometheus`.
- **Stdlib components (`seda`, `chan`, `net`, `timer`, `http`, `sql`, `template`)**: eliminated shutdown deadlocks and queue-drain races in `seda`, `chan`, `net`, and `timer`; fixed TCP buffer aliasing in `net`; bounded `HTTPConsumer.Stop()` and added `60s` response write deadlines (`httpWriteTimeout`); added `defer tx.Rollback()`, post-commit `Out` updates, and lexical `returnsRows` classification in `sql`/`sql-stored`; fixed `template` cache concurrency races and precompilation.
- **Storage, messaging, mail, database & scheduling components**:
  - **`file`**: fixed `readLock=rename` busy-loop, cleaned `seen` tracking on removal, and fixed startup/directory edge cases.
  - **`ftp`**: added handshake deadlines and active socket tracking, native `APPE` append, and IPv6 default port handling.
  - **`sftp`**: propagated `file.Close()` errors, used atomic `O_EXCL`/`O_APPEND`, used `Rename` for `readLock=rename` and `PosixRename`→`Rename` fallback, and enforced POSIX paths.
  - **`smb`**: enforced POSIX path handling on Unix, propagated `file.Close()` errors, skipped symlinks, and used atomic `O_EXCL`/`O_APPEND`.
  - **`stomp`**: dedicated consumer connection with shutdown-safe ACK flushing and `username`/`password` + URI userinfo fallback.
  - **`kafka`**: shutdown-safe offset commits, `&kafka.Hash{}` balancer, partition bounds validation, and URI redaction.
  - **`nats`**: lock-free context-aware `connectNATS` preserving auto-reconnect and detaching startup `ctx` after connect completes.
  - **`redis`**: binary-safe `[]byte` handling in `SET`/`PUBLISH` and glob-escaped `Clear` rejecting empty prefixes.
  - **`mail`**: switched POP3 to `RetrRaw`/MIME parsing with `LIST` size limits and `QUIT` after `DELE`; switched IMAP to `BODY.PEEK[]`, stream-bounded fetch, and `UIDExpunge`; added non-UTF-8 MIME charset decoding (`go-message/charset`) and `Content-Disposition` filename sanitization; enforced strict `net/mail` ESMTP address validation and avoided duplicate retries when `QUIT` fails after `250 OK`.
  - **`mongodb`**: `CamelMongoDbCriteria` takes precedence over `body["filter"]`; added `bson.Marshal` empty-filter check, `bson.M`/`[]bson.M`/`bson.D` sort support, and strict `allowHeaderOverride` boolean parsing.
  - **`cron`**: tracked owning `*cron.Cron` scheduler per entry, stopped idle schedulers cleanly, and fixed `EntryID` and lifecycle races.
  - **`telegram`**: replaced `GetUpdatesChan` with an explicit `ctx`-aware `GetUpdates` loop, bounded the HTTP client to `75s`, and guarded nil `Update.Message.Chat`.
- **Tooling & Examples**: hardened `check.sh` and `lint.sh`; fixed `examples/template`, `examples/simple`, `examples/mail`, and `examples/http-consumer`.

## [v0.20.0] - 2026-11-16

Code review release: several HTTP routes can share one port, and nine findings are fixed in the core routing engine and the `file` component. The fixes that change a visible behaviour are listed under Changed, the others under Fixed. Every component and observability module at v0.20.0 requires core v0.20.0.

### Changed

- **`http` consumer**: consumers of one `HTTPComponent` whose URIs share a `host:port` now share a single listener and are told apart by their path, so several routes can be exposed on the same port (`From("http://0.0.0.0:8080/orders")` and `From("http://0.0.0.0:8080/health")`). The port is released when the last of them stops, and a path already served on the port is rejected at `Start`. The consumer middleware now wraps each consumer's handler: it no longer runs for a path no consumer serves (which answers 404).
- **`CamelContext.Start`**: routes consuming from `direct:` are started first, then the others, each group in declaration order, so a consumer that routes an exchange as soon as it starts finds the `direct:` routes it calls already running.
- **`file` consumer**: a relative `move` / `moveFailed` directory is resolved next to the consumed file (`move=.done` sends `/data/in/a.txt` to `/data/in/.done/a.txt`) instead of against the working directory of the process. Files lying in those directories are never consumed again, including with `recursive=true`.
- **`file` consumer**: the files already present in the directory are consumed by the consumer goroutine instead of from `Start()`, so a backlog no longer blocks the route and the context from starting.
- **`ParseURI`**: the error no longer quotes the raw URI nor the offending fragment; it reports the redacted URI and the kind of failure (`invalid URI "ftp://user:xxxxx@host/dir": invalid percent-encoding`).

### Fixed

- **`http` consumer**: a `Content-Type` the route sets to the value the request carried was dropped as an echoed inbound header, so a JSON API answering a JSON request replied `text/plain`. `Content-Type` is now exempt from the echo filter; a route that does not set it returns the request's.
- **`Loop`**: the Stop EIP inside a loop was swallowed and the processors after the loop still ran. `Stop()` now ends routing of the exchange; any other stop signal (`Filter`, `Sample`...) still only ends the loop.
- **`Resequencer`**: buffered exchanges kept the context of the request that brought them and were delivered downstream with a cancelled context once that request was over. They are now delivered under the route's lifecycle context.
- **`Resequencer`**: the downstream failure of a buffered exchange was returned to whichever exchange triggered the delivery, failing (and redelivering) the wrong message. Only an exchange's own failure is returned to it; the others are logged.
- **Idempotent Consumer**: the key of a failed exchange was rolled back with the exchange context, often already cancelled, so a context-aware repository (Redis) kept the key and the redelivered message was dropped as a duplicate. The rollback now ignores the cancellation and is bounded to 30s.
- **Security**: `RedactURI` returned a URI it could not parse unchanged, credentials included (a password holding a stray `%`). Such URIs are now masked textually.

## [v0.19.1] - 2026-11-09

Patch release fixing consumer lifecycle races, unbounded network shutdown, and queue-drain ownership. Every component and observability module at v0.19.1 requires core v0.19.1.

### Fixed

- **Consumer lifecycle**: serialized concurrent `Start()`/`Stop()` transitions for the HTTP, net, management, Redis, Telegram and file consumers, so a `Stop()` racing a `Start()` can no longer be lost and leave a listener, watcher or subscription running.
- **`file`**: removed the one-shot `sync.Once` from `FileConsumer.Stop()` so a consumer can be restarted and stopped again without deadlocking.
- **Network shutdown**: force-close the active FTP/SFTP/SMB/POP3 transport before waiting for the poll goroutine, so a stalled network read can no longer block `Stop()` (and therefore route/context shutdown) indefinitely. SFTP/SMB now track the connection used by the current poll, including `disconnect=true` mode, and SFTP bounds the SSH/SFTP handshake with `connectTimeout`.
- **`seda`/`chan`**: track in-flight `Send()` calls and wait for them before the final queue drain. A producer can no longer drain messages belonging to another concurrent producer or to a restarted consumer.
- **Deep copy**: extended `deepCopyValue` with primitive numeric/bool slices, `[][]byte` and primitive-string-keyed maps.
- **`observability/otel`**: documented why the previous exchange context is intentionally not restored on `ErrStopRouting` (the exchange may be parked and read from another goroutine).
- **`management`**: documented that `CamelContext.Stop()` stops registered management servers and that they are not restarted automatically by `CamelContext.Start()`.

## [v0.19.0] - 2026-10-31

Concurrency, goroutine lifecycle, and shutdown resilience release across the core routing engine, components, and OpenTelemetry interceptor. Every component and observability module at v0.19.0 requires core v0.19.0.

### Fixed

- **Core Concurrency & Lifecycle**:
  - `DirectConsumer`, `WireTap` & `lazyProducer`: tracked in-flight exchanges in `DirectConsumer` so `Stop()` waits for active deliveries before tearing down downstream processors and producers; synchronized `WireTap` `WaitGroup` access under `RWMutex` with `stopped` state and `CompleteExchange` invocation; prevented `lazyProducer` from recreating and leaking producers after `Route.Stop()`.
  - `Seda` & `Chan`: closed the `Send()` vs `Stop()` race window so exchanges enqueued concurrently with shutdown are drained rather than stranded; replaced the boolean `polling` guard with an active poll reference counter so concurrent `PollEnrich` callers can poll the same `seda:` or `chan:` endpoint simultaneously.
  - Deep Copying & Memory Isolation: extended `deepCopyValue` (`Exchange.Copy` / `Message.DeepCopy`) to clone `[]map[string]any` (SQL), `map[string]string`, `[]map[string]string`, `[][]string` (CSV), and `map[string][]byte` (Zip/TarGz); added `Exchange.deepCopyWithoutInBody()` so parallel `Splitter` avoids $O(N^2)$ body cloning; applied deep copying in `MemoryClaimCheckRepository` and `SagaState.clone()`.
  - `TimerConsumer`, `NetConsumer`, `HTTPConsumer` & `ManagementServer`: added `stopping` lifecycle guards under mutex to prevent `Start()`/`Stop()` overlap during `WaitGroup.Wait()`, replaced one-shot `sync.Once` teardown in `HTTPConsumer` and `ManagementServer` to support clean restarts, closed TCP/UDP listeners via `context.AfterFunc` on context cancellation, and stopped `ManagementServer` first during `CamelContext.GracefulStop()` while blocking route starts during shutdown.
  - EIPs (`Aggregator`, `Resequencer`, `DeadLetterChannel`, `ContentEnricher`, `CircuitBreaker`): prevented `Aggregator.timeoutWG` reuse races when `Stop()` runs without configured timeouts, tracked synchronous and asynchronous `Resequencer.deliver()` executions in `timeoutWG`, invoked `CompleteExchange` on timed-out/resequenced/enriched exchanges, cleaned up `DeadLetterChannel.synchronized` entries on retry exhaustion/cancellation, and scoped `CircuitBreaker` state transitions to the state observed at call start.

- **Components & Observability**:
  - `telegram`: guarded `TelegramConsumer.Start`/`Stop` with a mutex and per-start `sync.Once` on `StopReceivingUpdates()` (fixing a double-`Stop()` panic), drained buffered updates on exit to prevent `tgbotapi` goroutine leaks, and rejected `TelegramProducer.Send()` after `Stop()`.
  - `mail`: removed mutex locks held across blocking IMAP/POP3 network I/O, honored `ctx` during connection establishment, enforced socket deadlines and forced connection close during `Stop()` to unblock stalled `idle.Wait()` / `Logout().Wait()` calls, and prevented `runWithIdle` from falling back to polling during shutdown.
  - `cron`: synchronized `CronComponent.scheduler` access across `Start()`/`Stop()`, waited for running jobs outside `CronComponent.mu`, and ensured `CronConsumer.Stop()` always cancels its startup context and waits on `startWG` even when `pauseJob=true`.
  - `kafka`: delayed `reader.Close()` in `KafkaConsumer.Stop()` until after `wg.Wait()` and committed in-flight processed offsets using a bounded `context.WithoutCancel(ctx)` timeout; added reference counting (`writerUsers`) to `KafkaEndpoint.writer` and closed the writer outside the endpoint mutex.
  - `redis`: verified `Ping(ctx)` in `RedisProducer.Start()` before publishing `p.connection`, and replaced one-shot `stopOnce` on `RedisConsumer` with mutex-protected `started`/`stopping` state.
  - `grpc`: bounded `GracefulStop()` with the endpoint timeout (falling back to `server.Stop()`), observed `ctx.Done()` in `GRPCConsumer.Start()`, and synchronized access to `server` and `listener`.
  - `file`, `ftp`, `sftp` & `smb`: cancelled the `WaitForStable` context on `FileConsumer.Stop()`, checked `ctx.Err()` across directory walks and file loops in `doPoll`, synchronized consumer `Start()`/`Stop()`, prevented `FTPProducer`/`SFTPProducer`/`SMBProducer` from dialing and leaking persistent connections after `Stop()`, and enforced a deadline on SMB handshakes.
  - `nats` & `stomp`: held the `stopping` state across `wg.Wait()` and `closeConn()` in `Stop()`, used `MustDisconnect()` in STOMP to avoid deadlocks on broken connections, bounded permanent STOMP ACK retry loops, and verified `p.started` in `Producer.Send()`.
  - `mongodb`, `ollama`, `openai`, `anthropic` & `jev`: synchronized producer lifecycle state under `sync.RWMutex`, returned an error instead of nil-pointer panicking when `MongoDBProducer.Send()` is called before `Start()`, and reset producer state on `Stop()`.
  - `observability/otel`: avoided mutating `exchange.Context` after `next(exchange)` returns `ErrStopRouting`, preventing data races when exchanges are parked asynchronously by an `Aggregator`.
  - `security`: allowed `ValidatePathInDir` when the base directory does not exist yet.

## [v0.18.0] - 2026-10-16

Release introducing the TypeSafe Jev decision component and global security, concurrency, and reliability remediations across the core engine, components, and observability modules. Every component and observability module at v0.18.0 requires core v0.18.0.

### Added

- **Jev component** (`components/jev`, `jev:decisions`, producer only, no third-party dependency): calls the TypeSafe Jev decision model through the OpenRouter Decisions API (`/api/alpha/decisions`). The exchange body is the state to judge, the `questions` URI option (JSON, `noul`/`choice`/`score`) is passed to the API as-is, and the typed answers come back as a `map[string]jev.Answer` in the Out body. Options: `apiKey` (falls back to `OPENROUTER_API_KEY`, masked by `RedactURI`), `model` (default `typesafe/jev-1.13`), `baseURL`, `timeout`, `allowHeaderOverride` (gates the `JevQuestions` and `JevModel` headers). Responses are size-bounded and API errors carry a truncated body.

### Changed

- **Security & Cryptography**:
  - `ZipDataFormat` / WinZip AES: enforced strict HMAC-SHA1 verification and premature EOF checks on Deflate and Store streams (`aesDeflateReadCloser` / `aesStoreReadCloser`), closing authentication bypass vulnerabilities on truncated archives.
  - Remote File & Storage (`file`, `ftp`, `sftp`, `smb`): path traversal validation on `move` and `moveFailed` parameters using `ValidatePath` and `ValidateRemotePath`; symlinks are now skipped during SFTP recursive directory polling; `URI()` redacts sensitive credentials.
  - Dynamic Routing (`RecipientList`, `RoutingSlip`, `DynamicRouter`): removed vulnerable double interpolation after Simple Language evaluation to prevent URI parameter injection.
  - Resource Protection & Bounded Streams: enforced `DefaultMaxBodySize` on `bodyToBytes`, `normalizeJSONSource`, `CSVDataFormat`, and remote file producers (`FTPProducer`, `SFTPProducer`, `SMBProducer`), preventing DoS memory exhaustion on unbounded readers.
  - Simple Language: precompiled package-level regular expressions, bounded `padstart` / `padend` and regex evaluation lengths against `MaxSimpleInputBytes`.
  - Component Secrets: added `passcode` to default sensitive URI keys for automatic redaction in STOMP endpoints.

- **Concurrency & Lifecycle**:
  - Remote File: implemented exclusive connection leasing (`connCh`) in `SFTPProducer` and `SMBProducer` to prevent data races and premature disconnects during concurrent sends and stops.
  - Messaging (`grpc`, `nats`, `stomp`): added reference counting (`connUsers`) to shared endpoint connections, ensuring connections stay open while active producers or consumers use them.
  - Redis: cleaned up subscriptions and released connections on `RedisConsumer.Start` subscription errors.
  - Mail: encoded quoted-printable bodies safely via `mime/quotedprintable.Writer`, bounded MIME body part sizes, and enforced connection dial timeouts for IMAP and POP3 consumers.
  - EIPs: implemented deep copying in `MemoryAggregationRepository` and `Resequencer` to prevent data races on concurrent aggregation branches; synchronized `ValidateProcessor.Process` predicate template access.
  - DSL Error Handling: preserved the first build error in `RouteBuilder` and `ChoiceBuilder`.
  - Net: validated `bufferSize` bounds in `NetComponent.CreateEndpoint`.
  - SQL: added typed slice unpacking for positional query parameters (`CamelSqlParameters`).

- **Observability**:
  - OpenTelemetry (`observability/otel`): added `TracingWith(tp)` for custom `TracerProvider`, restored previous `Exchange.Context` on route exit, and set span error status `codes.Error` on route failure.

## [v0.17.0] - 2026-10-11

Release that moves the repository from GitLab to GitHub and changes the Go module path (**breaking** for importers), and adds the `Sample` EIP. Every component and observability module at v0.17.0 requires core v0.17.0.

### Changed

- **Repository moved from GitLab to GitHub**: the Go module path is now `github.com/tranchida/gocamel` (and `github.com/tranchida/gocamel/components/<name>`, `.../observability/<name>`). Update your imports and `go.mod`. Releases up to v0.16.0 were published under `gitlab.com/tranchida/gocamel` and keep that path; v0.17.0 is the first release under the new path.

### Removed

- **GitLab CI pipeline** (`.gitlab-ci.yml`): the `go`, `coverage` and `lint` jobs are gone. Run the checks locally before merging with the new `./check.sh` (`go build`, `go vet` and `go test -race` on every module in parallel, around 30 s; `--lint` adds `./lint.sh`, which runs `staticcheck` and `gosec` installed from the pinned `.tools/lint` module). A versioned `pre-push` hook (`.githooks/pre-push`) runs `./check.sh` before every push; enable it once per clone with `git config core.hooksPath .githooks`, skip it with `git push --no-verify`.

### Added

- **Sample EIP** (`Sample(period)`, `SampleEvery(n)`): lets only a sample of the exchanges through and drops the others silently with `ErrStopRouting`, regardless of their content. `Sample` keeps the first exchange of each period, `SampleEvery` one exchange out of `n` (the first one passes). Unlike `Throttle`, which delays exchanges, `Sample` discards them. No background goroutine: a mutex guards the timestamp or counter. A non-positive period or count is reported by `Route.Validate()`, and `Process` returns an error rather than passing everything.

## [v0.16.0] - 2026-10-05

Feature release adding the `mock` component and route advice (`Route.AdviceWith`) for testing routes, `OnException` route-level per-error-type handlers, and the persistent Saga (`SagaRepository`, per-step timeout, opt-in crash recovery). No breaking change.

### Added

- **Mock component** (`mock:name`, stdlib, registered by default): a producer-only endpoint that records a deep-copied snapshot of every exchange sent to it, for asserting route output in tests. `CamelContext.GetMockEndpoint("mock:out")` returns the `*MockEndpoint` (`MessageCount`, `Message(i)`, `Body(i)`, `Header(i, name)`, `ExpectedMessageCount(n)` — at least `n` —, `Wait(timeout)`, `Reset`).
- **Route advice**: `Route.AdviceWith(map[string]string)` substitutes static `To()` endpoint URIs (including multicast, Choice, LoadBalancer and Saga branches) between `Build()` and `Start()`, so a test can swap real endpoints for mocks without rebuilding the route. It returns an error once the route is started; unknown URIs are ignored. `ToD` and other dynamic sends are not substituted.

  ```go
  route, _ := ctx.CreateRouteBuilder().From("direct:in").To("kafka:orders").Build()
  _ = route.AdviceWith(map[string]string{"kafka:orders": "mock:orders"})
  mock, _ := ctx.GetMockEndpoint("mock:orders")
  mock.ExpectedMessageCount(1)
  _ = ctx.Start()
  // ... send to direct:in ...
  if err := mock.Wait(time.Second); err != nil { t.Fatal(err) }
  ```

- **OnException**: `RouteBuilder.OnException(targets...)` declares route-scoped error handlers selected by error type, like Apache Camel's `onException`. Error values match with `errors.Is`; non-nil pointers to error or interface types (`ErrorType[*MyError]()`, `new(*MyError)`) match with `errors.As`. The first matching clause in declaration order wins and replaces the route's `ErrorHandler` for that error: the failed step is redelivered (`MaximumRedeliveries`, `RedeliveryDelay`, exponential `BackOffMultiplier` capped by `MaximumRedeliveryDelay`), then the clause's processors run (`Process`, `ProcessFunc`, `To`, `SetBody`, `SetHeader`, `Log`). `Handled(true)` stops routing without returning an error to the sender; `Continued(true)` resumes with the next step. Unmatched errors and already dead-lettered exchanges keep the existing `ErrorHandler`/`DeadLetterChannel` behaviour. A missing or invalid target fails `Build()`. Context-scoped clauses and `OnWhen` are not supported yet.

  ```go
  ctx.CreateRouteBuilder().
      OnException(gocamel.ErrorType[*ValidationError]()).
          Handled(true).
          To("direct:invalid").
      End().
      OnException(io.ErrUnexpectedEOF).
          MaximumRedeliveries(3).
          RedeliveryDelay(100 * time.Millisecond).
      End().
      From("direct:in").
      To("http://backend/api")
  ```

- **Persistent Saga**: the Saga EIP checkpoints its state to a `SagaRepository` (`Save`/`Load`/`ListIncomplete`/`Remove`) after each completed step and each compensation, keyed by the `CamelSagaId` header (a UUID is generated when absent). `MemorySagaRepository` is the default; `SQLSagaRepository` (root module, `database/sql` only, table `gocamel_sagas`, `InitDB` creates it) survives a process crash. New `SagaDefinition` options: `Repository(repo)`, `Timeout(d)` (bounds each action and compensation; an action exceeding it fails with `ErrSagaStepTimeout` and the completed steps are compensated) and `RecoverIncomplete(true)` (opt-in: at `CamelContext.Start`, incomplete sagas are compensated last step first; when off they are only logged as warnings). `SagaProcessor.Recover(ctx, camelCtx)` runs a recovery on demand. A failed compensation stays in the repository for the next recovery. Compensation on recovery is at-least-once: compensations must be idempotent.
  **Only compensations declared by URI (`Action(actionURI, compensationURI)`) are recoverable after a restart**: a Go function cannot be persisted, so an `ActionFunc` compensation found at recovery is reported as `ErrSagaCompensationNotRecoverable` (logged, never skipped silently) and kept in the repository for manual handling.

### Fixed

- **Saga**: `ActionFunc(action, nil)` no longer registers a nil function as a compensation (which panicked, recovered, when the step had to be compensated); a nil compensation now means the step has nothing to undo.

### Notes

- Published components and observability modules now require core v0.16.0.

## [v0.15.0] - 2026-10-05

Security and resilience release with the fixes from a dual-model code review: NATS and STOMP consumers survive broker errors, mail and STOMP enforce network timeouts, the file consumer, `exec` and MongoDB `find` bound their memory, the Anthropic and Ollama header overrides now require `allowHeaderOverride=true` (**breaking**, see Security), and a Choice data race, Kafka commit retries, SMTP retry classification and the SFTP move are fixed. New options: STOMP `connectTimeout`, file `maxSeenEntries`, exec `maxOutputSize` and MongoDB `maxResults`.

### Security

- **Anthropic and Ollama header overrides (breaking)**: the `AnthropicSystem`, `AnthropicModel`, `AnthropicMaxTokens` and `AnthropicTemperature` headers, and the `OllamaModel` and `OllamaSystem` headers, are now ignored unless the endpoint sets the new `allowHeaderOverride=true` option, like every other component. On a route fed by untrusted input they let a sender replace the system prompt (prompt injection) or pick the model and token budget (cost). **Migration**: add `allowHeaderOverride=true` to the endpoint URI to restore the old behaviour, only where headers cannot be influenced by untrusted input.

### Fixed

- **Choice data race**: a `When` expression that failed to parse was parsed again by every `Process` call, which wrote the shared clause without synchronization when the re-parse succeeded (e.g. after raising `MaxSimpleInputBytes`). The expression is now parsed once in `When()`; `Process` and `Validate` return the stored parse error.
- **File consumer memory**: the map of ingested files used to skip duplicate events grew for the consumer's lifetime. It is now capped by the new `maxSeenEntries` option (default 100000, `0` = unlimited); the oldest entries are evicted first, so a long-evicted file that is touched again may be re-ingested.
- **Exec output memory**: stdout and stderr were buffered without limit, so a command printing gigabytes exhausted memory. Each is now capped by the new `maxOutputSize` option (default 32 MiB like HTTP bodies, `0` = unlimited); the excess is discarded and the new `CamelExecOutputTruncated` header is `true`.
- **MongoDB find memory**: a `find` without a limit loaded the whole collection into memory. It now returns at most `maxResults` documents (new option, default 10000, `0` = unlimited); when truncated it logs a warning and sets the new `CamelMongoDbResultsTruncated` header to `true`. Raise `maxResults` or page with `CamelMongoDbLimit`/`CamelMongoDbSkip` if you relied on larger results.
- **NATS consumer resilience**: any `NextMsg` error other than a timeout ended the consumer goroutine while the route still appeared started. The consumer now logs the error, waits with a bounded, context-aware exponential backoff, reconnects when the shared connection is closed and resubscribes when the subscription is invalid; it only exits when its context is cancelled.
- **STOMP connect timeout and reconnection**: the broker was dialled without a timeout while `Start` held the endpoint lock, so a blackholed broker hung `Start`, `Stop` and the whole `CamelContext` shutdown. The new `connectTimeout` option (default 30 s) covers the TCP connect and the TLS and STOMP handshakes, and dialling aborts when its context ends. The consumer no longer stops on a read error or broker `ERROR` frame: it re-dials and resubscribes with a bounded exponential backoff (100 ms up to 5 s). An ack failing on a closed connection is no longer retried forever; the broker redelivers the message after the reconnection.
- **Mail network timeouts**: the SMTPS and default SMTP paths had no network timeout, and the `requireStartTLS` path read the greeting and `EHLO` reply before setting its deadline, so a stalled server blocked the route forever. All paths now dial with the endpoint's `connectionTimeout` (bound to the exchange context) and refresh a deadline before every protocol phase. The retry backoff waits on the exchange context instead of `time.Sleep` and returns as soon as the context ends.
- **SMTP retry classification**: retryability was decided by words such as `invalid` or `auth` in the error text, so a transient `421`/`454` was never retried while a `550` was retried pointlessly. The SMTP reply code now decides (`5xx` permanent, `4xx` transient, network errors transient); keyword matching remains only for client-side errors without a code.
- **Kafka commit backoff**: a persistently failing offset commit was retried every 100 ms forever, flooding the logs. Commit retries now use a context-aware exponential backoff (100 ms doubling, capped at 5 s, unlimited attempts) that restarts after a successful commit.
- **SFTP move**: `moveSFTPFile` treated any `MkdirAll` error containing `exist` as an existing directory, which also matched `file does not exist`, and attempted the rename anyway. Any `MkdirAll` error now aborts the move.

### Notes

- Published components and observability modules now require core v0.15.0.

## [v0.14.2] - 2026-10-03

Release fix for the v0.14.0 and v0.14.1 module tags. No code change in the core.

### Fixed

- **Module tags**: the `components/*` and `observability/*` tags `v0.14.0` and `v0.14.1` were created before the release commit, so their `go.mod` still required core v0.13.1. Without a direct requirement on core v0.14.0 or later, the Kafka, STOMP and gRPC components failed to build (`undefined: gocamel.ConsumerRedeliveryPolicy`, `IsCamelHeader`...). The v0.14.2 modules require core v0.14.0, and their `go.sum` holds its published checksums.
- The Kafka, STOMP and gRPC modules retract v0.14.0 and v0.14.1.

### Notes

- Use v0.14.2 for the core and every component and observability module. Core v0.14.1 and v0.14.2 have the same code as v0.14.0; only the CHANGELOG, READMEs and documentation differ.

## [v0.14.1] - 2026-10-03

Tagged on the same commit as v0.14.0 by mistake, with the same module tag problem: use v0.14.2.

## [v0.14.0] - 2026-10-03

Security and reliability release with the fixes from the 2026-09 and 2026-10 security and code reviews. Some defaults changed: see the Changed sections before upgrading.

### Changed (2026-10 review)

- **`direct:` and `ErrStopRouting`**: a Filter, an incomplete Aggregator, a Resequencer or a handled dead letter in a route called through `direct:` now only ends that route; the caller carries on and `DirectProducer.Send` returns `nil` (Apache Camel semantics). The `Stop()` EIP still ends the whole exchange: it sets the new `CamelRouteStop` property and `Send` returns `ErrStopRouting`. Tests that used `direct:` as a harness and asserted `ErrStopRouting` must now assert success.
- **Kafka/STOMP poison messages**: a message whose route keeps failing is now given up on after 10 redeliveries (`maxRedeliveries`, about 80 s with the default backoff): it is logged at error level and committed/acknowledged instead of blocking the partition or subscription forever. Use a `DeadLetterChannel` to keep such messages, or `maxRedeliveries=-1` to restore the retry-forever behaviour.
- **Parallel Split/RecipientList**: at most `DefaultMaxConcurrency` (10) branches run at a time, configurable with `MaxConcurrency(n)` / `SetMaxConcurrency(n)`. They used to start one goroutine per element (a million for a million-line file). A parallel Multicast is unchanged.

### Security (2026-10 review)

- **Inbound `Camel*` headers**: the Kafka, STOMP and gRPC consumers drop inbound headers named `Camel*` (case-insensitive), like the HTTP consumer already did: whoever could write to a topic or destination could set `CamelFileName`, `CamelHttpMethod`, or `CamelExecCommand*`/`CamelSqlQuery` on endpoints using `allowHeaderOverride`. The check is exported as `IsCamelHeader`.
- **Exec header override**: a `CamelExecCommandExecutable` header may only select the endpoint's executable or a bare command name listed in the new `allowedExecutables` option; any other bare name (`sh`, `python3`...) used to be accepted, which with header arguments meant arbitrary command execution.
- **SQL stacked-statement check**: a query is now rejected if it stacks statements whether or not `\'` escapes a quote. `SELECT 'a\'; DROP TABLE t; --'` passed as one MySQL statement although SQLite and PostgreSQL run two; escape quotes with `''`.
- **ManagementServer**: `Start` returns bind errors and new `Addr()` reports the bound address; it now rejects unknown `Host` headers (DNS rebinding, see `SetAllowedHosts`) and cross-origin browser POSTs (CSRF), supports an optional bearer token (`SetAuthToken`), refuses to start a route while the context is stopped (`409`) and no longer returns internal error details.

### Fixed (2026-10 review)

- **Kafka/STOMP redelivery**: failed messages are redelivered with an exponential backoff (new `redeliveryDelay`, `maxRedeliveryDelay` options) instead of every 100 ms, and the new `maxRedeliveries` option bounds the redeliveries of a poison message. A message dead-lettered by a `DeadLetterChannel` is committed/acknowledged instead of redelivered, which dead-lettered a duplicate every 100 ms. New `ConsumerRedeliveryPolicy`, `IsDeadLettered` and `CamelDeadLettered`.
- **Net textline framing**: the producer terminates its request with `\n` and reads its reply up to the next `\n`, and the consumer terminates its replies with `\n`. A producer and a consumer with default options used to wait for each other until the timeout.
- **Route.Stop**: stoppable processors nested in a container (a WireTap or Resequencer inside a Choice, Split, Multicast, CircuitBreaker...) are now stopped, before the route's producers.
- **Resequencer.Stop** waits for a timeout delivery already in progress and arms no timer afterwards, so it no longer reaches stopped producers (recreating and leaking them).
- **Aggregator timeouts after a restart**: when a route starts, groups already held by the repository get their completion timeout back (new `ListableAggregationRepository`, implemented by the memory and SQL repositories). A group pending across a route restart or, with `SQLAggregationRepository`, a process restart never expired.
- **HTTP chained calls**: the producer no longer sends response-only headers (`Set-Cookie`, `Server`, `WWW-Authenticate`, `Status-Code`...) left on the message by a previous HTTP call, which leaked one service's session cookie to another.
- **Kafka fetch errors**: the consumer only stops on `io.EOF` (reader closed) and retries other errors; any error mentioning `closed` or `EOF` used to end the consumer goroutine while the route still appeared started.
- **ProducerCache**: a producer created while the context was stopping is no longer cached after the restart (it was started with the cancelled context).

### Security

- **ToD option injection**: `ToD` now resolves templates with the new `InterpolateURI`, which escapes exchange values by position (query-escaped in the query string, `?`/`#` escaped in the path). A header such as `x&allowHeaderOverride=true` could previously enable header overrides on an `exec:` or `sql:` endpoint and lead to command execution. Whole-URI placeholders (`ToD("${header.uri}")`) are still inserted verbatim and must be trusted.
- **HTTP header isolation**: the consumer no longer emits internal `Camel*` headers in responses (`CamelHttpQuery` leaked query-string secrets, `CamelFileName` internal paths) and drops inbound `Camel*` request headers; the producer never sends `Camel*` headers upstream.
- **HTTP credential relay**: the producer no longer forwards a client's unchanged `Authorization`/`Cookie` received by the HTTP consumer. New `HTTPComponent.SetForwardInboundCredentials(true)` opt-in for pass-through proxies.
- **Template `json` XSS**: the function now uses `encoding/json` (HTML-safe escaping); non-string values used to be rendered raw into HTML.
- **Bounded producer cache**: the shared `ProducerCache` is an LRU bounded by `DefaultProducerCacheSize` (1000), configurable with `CamelContext.SetProducerCacheSize`. In-use and pinned (`GetProducer`) producers are never evicted.
- **TCP consumer**: new `maxConnections` option (default 1024), and a transient `Accept` error (e.g. `EMFILE`) no longer stops the consumer permanently.

### Fixed

- **SEDA/chan context**: consumers process exchanges under their own context instead of the sender's (already cancelled when an HTTP request enqueued the message and returned).
- **SEDA/chan shutdown**: `Stop` finishes the queued exchanges, bounded by the new `shutdownTimeout` option (default 30 s), instead of discarding them. SEDA warns when a queue is referenced again with different options.
- **HTTP producer body**: `io.Reader` bodies are sent; unsupported body types return an error instead of an empty request. Repeated response headers (`Set-Cookie`) are kept as `[]string`, and the consumer emits `[]string` headers as repeated headers.
- **Dynamic Router**: each step's reply now becomes the input of the next step (it was discarded).
- **ErrorHandler contract**: documented that `nil` means "retry the step"; retries are bounded by `MaxErrorHandlerRetries` (error wraps `ErrTooManyRetries`). New `DeadLetterHandled(true)` option.
- **File producer**: `Override`/`Fail`/`Ignore` writes go through a hidden temporary file published by rename/hard link, so consumers never read a partial file; `Close` errors are reported.
- **Template cache**: compiled templates are keyed by path and delimiters.
- ToD, RecipientList, RoutingSlip, DynamicRouter and WireTap reset `Out` consistently after propagating it; `ProducerCache.Stop` joins errors with `errors.Join`.

### Documentation

- `ValidatePath`, `ValidateRemotePath` and `IsSafePath` document that absolute paths are accepted (use `ValidatePathInDir` / `ConfineFileName` for header-derived paths).
- The Management API page now lists the real endpoints (`/api/context`, `/api/routes`, `/api/routes/{id}/start|stop`).

### Notes

- Published components and observability modules now require core **v0.14.0** (the Kafka, STOMP and gRPC components use APIs added in this release). Their `v0.14.0` tags still required core v0.13.1: use **v0.14.2**.

## [v0.13.1] - 2026-09-12

Patch release for ZIP/tar.gz integrity and archive limits.

### Fixed

- **WinZip AES reader**: HMAC is computed over the bytes actually read (`p[:n]`) and verified when the payload is consumed, including `io.EOF` and empty entries (AE-2 has no CRC).
- **ZIP/tar marshal**: reject absolute entry names (`/etc/passwd`, Windows volumes), matching unmarshal zip-slip rules.
- **ZIP/tar unmarshal**: cap the number of entries (default 4096) and the total decompressed size (default 1 GiB) in addition to the existing 512 MiB per-entry limit.

### Notes

- Published components and observability modules now require core **v0.13.1**.

## [v0.13.0] - 2026-09-05

Feature release adding archive data formats and the STOMP/ActiveMQ component.

### Added

- **STOMP component** (`components/stomp`, new module): produce and consume messages with any STOMP 1.0/1.1/1.2 compliant broker (ActiveMQ, ActiveMQ Artemis, RabbitMQ, Apollo) via the `go-stomp` client.
  - URI-based destinations (`stomp://queue/orders?host=localhost:61613`), consumer ack modes `auto`/`client`/`client-individual` with retry-before-ack semantics, `forwardHeaders` allowlist and `allowHeaderOverride` opt-in for dynamic destinations.
  - SSL/TLS support: `ssl=true` with `sslCAFile`, `sslCertFile`/`sslKeyFile` (mutual TLS), `sslServerName` and a warned `sslInsecureSkipVerify` opt-in; TLS options validated at endpoint creation with traversal-safe paths.
  - Sensitive credential headers (`Authorization`, `Cookie`, ...) are never forwarded to the broker.
  - Tests run in-process against the embedded go-stomp server over plain TCP, TLS and mutual TLS, all passing with `-race`.
- **ZIP data format** (stdlib only): `MarshalZip`/`UnmarshalZip` DSL methods. Marshal writes standard deflate archives or WinZip AE-2 AES-256 encrypted entries (`ZipPassword`); Unmarshal reads plain, ZipCrypto (legacy `zip -P`) and WinZip AES archives. Single-entry archives unmarshal to raw content, multi-entry to `map[string][]byte`.
- **tar.gz data format** (stdlib only): `MarshalTarGz`/`UnmarshalTarGz` DSL methods with configurable gzip level and the same body conventions as ZIP.
- Security for both data formats: zip-slip/tar-slip entry names rejected on marshal and unmarshal, per-entry decompression size limits (512 MiB default) against zip bombs, constant-time password checks.

### Notes

- Published components and observability modules now require core **v0.13.0**.

## [v0.12.2] - 2026-09-05

Patch release for the Go 1.27 toolchain and lint configuration.

### Fixed

- Updated Staticcheck to 2026.2.1 and gosec to v2.29.0, both compatible with Go 1.27.
- Removed the MongoDB test's deprecation diagnostic while preserving its no-I/O regression scenario.
- Applied gofmt to all previously unformatted Go files.

### Notes

- This release contains no new runtime API or behavior changes compared with v0.12.1.

## [v0.12.0] - 2026-09-05

Reliability release addressing 18 code-review findings across routing, message delivery, concurrency and component lifecycle.

### Changed

- **Go 1.27.0** is the minimum and default version for all modules, examples and CI.
- Published components and observability modules now require core **v0.12.0**.
- **PollEnrich** requires `PollingEndpoint`, supported by `seda`, `chan` and custom implementations. It receives at most one message without draining or stopping the queue. Unsupported endpoints fail before consuming; zero timeout is non-blocking.
- **Kafka** retries failed processing before fetching another record, and retries failed commits without reprocessing successful records. Permanently failing deliveries block the consumer until handled or stopped.
- Parallel **Split, Multicast and RecipientList** aggregate serially in input order after all workers finish.

### Fixed

- Propagate pending output body and headers between route and nested pipeline steps, resetting `Out` so removed headers cannot reappear. `GetResponse()` combines the final input with pending output.
- Complete branch callbacks on success and failure, preserving idempotency rollback; recover aggregation strategy panics as `ErrProcessorPanic`.
- Copy mutable split parts before parallel processing and protect message-history cache reads.
- Release lifecycle locks before starting/stopping consumers, allowing status queries from processors without deadlocks.
- **Kafka:** resolve topics per message to avoid conflicting writer/message topic configuration; prevent cumulative commits from acknowledging failed deliveries.
- **MongoDB:** retain the input document's `_id` when `save` fails, preserving retry identity.
- **FTP:** reserve the connection exclusively for complete transfers and coordinate closure with concurrent sends.
- **Mail:** react to IMAP IDLE mailbox notifications, search existing messages and re-enter IDLE after processing.
- **Cron:** prevent new executions and join active jobs on stop or pause.
- **Net:** interrupt established connections on exchange cancellation and bound writes with the configured timeout.
- **Redis:** release consumer registrations on stop, recreate clients on restart and preserve clients still owned by other producers/consumers.
- **File:** preserve trailing-slash directory intent for destinations that do not yet exist.
- **Resequence:** keep the DSL usable after an invalid expression, reporting errors at build time.
- **Prometheus:** reuse compatible collectors when multiple routes independently register metrics.

### Validation

- Added 23 regression tests, including local protocol simulations and parallel branch cases.
- Build, vet and race-detector tests cover all 19 workspace modules; external production services are not required.

## [v0.11.0] - 2026-09-03

Hardening, robustness, and performance improvements across core EIPs and components following an in-depth code audit.

### Fixed

- **core (`ContentEnricher`)** — reuse started producers via `CamelContext.GetProducer(uri)` from the shared producer cache instead of creating, starting, and tearing down an endpoint and producer on every single exchange.
- **core (`TryProcessor`)** — exclude `ErrStopRouting` from catch clause pattern matching so that routing control signals (filters, stops) are not misclassified as caught exceptions; wrap try and catch execution in `safeProcess` to catch panics gracefully and ensure `DoFinally` always runs via deferred cleanup.
- **core (`DynamicRouter`, `RoutingSlip`, `RecipientList`)** — route debug logs through `LogDebug` instead of direct `slog.Debug` calls to honor custom loggers configured via `SetLogger`.
- **core (`RoundRobinStrategy`)** — change counter to `uint64` with `atomic.AddUint64` to prevent integer overflow and eliminate gosec G115 security warning.
- **components/openai** — enforce strict validation for `baseURL` requiring an absolute HTTP/HTTPS URL to align with Anthropic and Ollama component security standards.
- **components/sftp** — translate all remaining French error and log messages to English per project naming standards.

### Notes

- Fully backward-compatible; recommended upgrade for all users.

## [v0.10.1] - 2026-09-02

Packaging fix: the LICENSE files shipped in v0.10.0 were four words away from
the canonical Apache-2.0 text, so pkg.go.dev's license scanner
(`google/licensecheck`) matched only 6.4% of the file, classified every module
as `License: UNKNOWN` and hid the documentation behind license restrictions.

### Fixed

- **packaging** — every `LICENSE` (root and all nested modules) now contains
  the canonical Apache-2.0 text verbatim; the appendix keeps the copyright
  attribution. All files verify at 100% coverage with `google/licensecheck`.
- pkg.go.dev displays the Apache-2.0 badge and renders the package
  documentation again.

### Notes

- No API or behavioural changes; safe upgrade from v0.10.0.

## [v0.10.0] - 2026-08-31

Metadata and packaging release: per-module license files for pkg.go.dev
license detection, and a refreshed workspace checksum file.

### Fixed

- **packaging** — a copy of the Apache-2.0 `LICENSE` now ships inside every
  published module (`components/*`, `observability/*`). Each nested module is
  distributed as its own module zip, so the root LICENSE was never included
  and pkg.go.dev showed the submodules without a detected license.
- `go.work.sum` refreshed (`go work sync` leftover from the v0.8.0 module
  additions).

### Notes

- No API or behavioural changes; safe upgrade from v0.9.0.

## [v0.9.0] - 2026-08-29

Follow-up hardening after v0.8.0: context restart, nested DSL errors, HTTP
consumer headers, and remaining path/filter holes.

### Security

- **mongodb** — `update` now rejects empty filters as documents too (`{}`,
  empty `bson.M` / `bson.D`), not only a missing `"filter"` key.
  `allowUpdateAll=true` remains the opt-in for a mass update.
- **ftp / sftp / smb** — `CamelFileName` is joined with `JoinRemotePath`:
  absolute names and `..` traversal are rejected (SMB no longer uses
  `filepath.Join`, which discarded the share path for an absolute header).
- **file** — the consumer skips symbolic links and refuses files larger than
  32 MiB (`DefaultMaxBodySize`). Producer opens use `O_NOFOLLOW` on Unix.

### Fixed

- **CamelContext** — `Stop` / `GracefulStop` install a fresh root context, so
  `Start()` after `Stop()` works. `ProducerCache` refuses `Get` while stopping.
  `RemoveRoute` takes `startLock` so it cannot race `Start`.
- **HTTP consumer** — sets `CamelHttpMethod`, `CamelHttpPath`, `CamelHttpQuery`
  and `CamelHttpUrl`. A `From(http).To(http)` proxy forwards the inbound method
  instead of always POSTing. `https://` consumers are rejected (plaintext
  listen only; terminate TLS in front). In-flight handlers are joined on Stop.
- **DSL** — nested `Split` / `Loop` / `Multicast` / `Pipeline` / `DoTry`
  construction errors are copied to the parent at `End()`. `Choice.EndChoice()`
  attaches to the current container so Choice inside Split runs per part.
  Nested `RecipientList` with an unsupported expression type fails at `Build`.
- **Circuit breaker** — `ErrStopRouting` is not counted as a failure.
- **Saga** — actions run through `ProcessSafely`; `ErrStopRouting` does not
  trigger compensation.
- **Aggregator** — at least one completion condition (size, timeout, or
  predicate) is required.
- **PollEnrich** — Simple URI parse/eval errors are returned instead of
  falling through with the unresolved template.
- **net** — `wg.Add` for accepted connections happens under the mutex.
- **cron** — the simple-trigger goroutine is joined on `Stop`.
- **openai / anthropic** — HTTP client timeout is 60 seconds.

### Notes

- `Start()` after `Stop()` is supported. `https` remains producer-only for
  the HTTP component.

## [v0.8.0] - 2026-08-29

Code review hardening release: empty-filter MongoDB updates require opt-in,
orphan cron jobs and shared-connection double closes are fixed, and the
prometheus interceptor gained an injectable registry.

### Security

- **mongodb** — `update` with an empty (missing) filter is now rejected by
  default, matching the existing `remove` behaviour. A mass `UpdateMany` over
  the whole collection requires the new `allowUpdateAll=true` endpoint option.
- **file producer** — writes using `CamelFileName` are confined to the endpoint
  directory (`ValidatePathInDir`). Absolute names and `../` traversal are rejected.
- **timer / HTTP consumers** — route panics are recovered via `ProcessSafely` so
  they fail the exchange instead of the process (timer) or skipping the error handler (HTTP).

### Fixed

- **cron** — `Stop()` racing the delayed job registration could leave a job
  registered on the shared component scheduler that fires forever with no
  owner left to remove it. `Stop()` now joins the registration goroutine and
  a `stopped` flag (decided under the same mutex) wins the race.
- **nats** — the producer and consumer of one endpoint share the connection;
  each `Stop()` closed it under the other's feet (use-after-close). The close
  is now centralised in `closeConn()`.
- **ftp** — the producer no longer `ChangeDir`s before `Stor`. With a
  persistent connection (`disconnect=false`), the stateful `ChangeDir` made a
  relative path resolve against the *previous* file's directory, silently
  writing to the wrong remote directory. `Stor` now receives the full path.
- **ftp / sftp / smb** — in `fileExist=Append` mode, a partial read of the
  existing remote file aborted silently and the truncated content was
  re-uploaded (data corruption). A read error now fails the send.
- **mail (POP3)** — the `disconnect=false` option was dead code: the consumer
  disconnected after each poll unconditionally. It now keeps the connection
  between polls like the IMAP consumer, unless `disconnect=true`.
- **kafka** — consumer group commit errors were swallowed silently; a failed
  commit is now logged with topic/partition/offset so the coming redelivery is
  diagnosable.
- **observability** — the Prometheus and OpenTelemetry interceptors classified
  a *wrapped* `ErrStopRouting` as a failure (counter inflation, spurious span
  error events). Both now use `errors.Is`, matching the core.
- All error messages and logs in `sftp`, `smb`, `openai` and `mail` are now in
  English, per the repository language policy.
- `SimpleSetBody` / `SimpleSetHeader` now attach to the current EIP container
  (Split, Loop, …) instead of always the top-level route.
- `RouteBuilder.Build()` surfaces `From()` endpoint resolution errors.
- `TimerConsumer.Stop()` waits for the firing goroutine to exit.
- `CamelContext.Start()` is rejected while a timed-out `GracefulStop` is still tearing down.
- CI runs `go test -race` on every module.
- `exec` / `template` path checks use component-walking traversal detection
  (filenames like `report..v2` are accepted). Template header overrides are
  confined to the endpoint directory. Exec `outFile` is validated before read.
- `RemoveRoute` / `RemoveRouteByID` / `RemoveAllRoutes` stop the route and
  release its ID. They now return `error`.
- SEDA / chan `Stop` unblocks producers waiting on a full queue and drains
  leftover exchanges.
- `Route.Validate()` aggregates errors with `errors.Join`.
- Circuit breaker: idle failure window (OpenTimeout) resets the count;
  fallback panics are recovered.
- Resequencer buffer is bounded (default 10000); downstream drain uses
  ProcessSafely.
- Loop EIP rejects iteration counts above `MaxLoopIterations` (default 1e6).
- Logger is swapped atomically; template/log/otel use `exchange.ID` instead
  of the pointer address. `CamelTemplateLocale` added (typo alias kept).
- Direct producer recovers panics. Duplicate route IDs are logged.
- Dead-letter exponential backoff is capped at 24h. Error wrapping uses `%w`.
- `GetHeaders` / `GetProperties` return copies. `Route.SetID` updates `usedRouteIDs`.
- Stdlib components (`direct`, `timer`, `http`, `seda`, …) are registered by default.
- Split supports `ParallelProcessing`. Throttle is a token bucket.
- Resequencer delivers without holding the buffer mutex (re-entrant enqueue).
- File consumer scans existing files on start and watches `Write` as well as `Create`.

### Components

- **New `ollama` component** — native integration with a local Ollama
  server via the official `github.com/ollama/ollama/api` client. Dedicated
  module `gitlab.com/tranchida/gocamel/components/ollama`. Three modes
  selected by URI path:
  - `ollama:chat` — multi-turn chat (`/api/chat`)
  - `ollama:generate` — one-shot generation (`/api/generate`)
  - `ollama:embed` — embeddings (`/api/embed`)
  Supports `keepAlive`, `think` (reasoning effort), `format` (structured
  output) options, and per-message override headers (`OllamaModel`,
  `OllamaSystem`). Response headers expose token counts and timing.
  Producer only; model lifecycle operations (Pull/List/Delete) are out
  of scope.
- **New `anthropic` component** — native integration with the Anthropic
  Messages API (Claude). Dedicated module
  `gitlab.com/tranchida/gocamel/components/anthropic` built on the official
  `anthropic-sdk-go`. Supports a separate `system` parameter, per-message
  override headers (`AnthropicSystem`, `AnthropicModel`, `AnthropicMaxTokens`,
  `AnthropicTemperature`), response headers for token usage and stop reason,
  and an optional `baseURL` (validated `http(s)`) for proxies. Producer only.
- `openai` — new `baseURL` URI option lets the producer target any
  OpenAI-compatible endpoint (OpenRouter, Groq, Together, Mistral, vLLM, LM
  Studio, Ollama's OpenAI compatibility layer, ...). When unset, the SDK
  defaults to `https://api.openai.com/v1`.

### Observability

- **prometheus** — new `MetricsWith(reg prometheus.Registerer)` variant
  registers the metric families on a caller-supplied registry instead of the
  process-wide default, for embedders that own their registry and for test
  isolation. `Metrics()` keeps using the default registry.
- **Simple language** — the parse cache is bounded by the new
  `MaxSimpleTemplateCacheEntries` (default 10000). Applications feeding
  unbounded dynamic expressions through the Simple language no longer leak one
  cache entry per distinct expression; trusted route configuration (inserted
  first) keeps hitting the cache.

## [v0.7.0] - 2026-08-16

Security hardening release: header-override opt-in across all external
components, credential redaction in endpoint URIs, and outbound header
filtering for Kafka and gRPC.

### ⚠️ Breaking changes

All changes below are **secure-by-default behavioural changes**. Routes that
relied on the previous permissive behaviour must add `allowHeaderOverride=true`
to the endpoint URI to restore it. Only opt in when exchange headers can never
be influenced by untrusted input.

- `mongodb` — `CamelMongoDbDatabase`, `CamelMongoDbCollection`,
  `CamelMongoDbOperation` and `CamelMongoDbCriteria` headers are now honored
  only with `allowHeaderOverride=true`.
- `kafka` — `CamelKafkaTopic`, `CamelKafkaPartitionKey` and `CamelKafkaKey`
  headers are now honored only with `allowHeaderOverride=true`.
- `redis` — `CamelRedisCommand`, `CamelRedisKey` and `CamelRedisChannel`
  headers are now honored only with `allowHeaderOverride=true`.
- `nats` — `CamelNATSSubject` header is now honored only with
  `allowHeaderOverride=true`; overridden subjects containing spaces are
  rejected.
- `grpc` — `CamelGrpcMethod` header is now honored only with
  `allowHeaderOverride=true` and must match `Service/Method` form.
- `telegram` — `CamelTelegramChatId` header is now honored only with
  `allowHeaderOverride=true`.
- `mail` — `From`, `To`, `Cc`, `Bcc`, `Subject` and `Content-Type` exchange
  headers are now honored only with `allowHeaderOverride=true`; inbound
  IMAP/POP3 MIME headers are isolated under the `CamelMailHeader_` prefix to
  prevent header confusion with downstream producers.
- `cron` — invalid cron expressions and timezones now fail fast at
  `CreateEndpoint` instead of failing silently at schedule time.
- `grpc` — `insecure=false` now requires working TLS (previously it silently
  configured no transport credentials and broke at runtime).

### Core (`gitlab.com/tranchida/gocamel`)

- **New exported helper `RedactURI`** — masks userinfo passwords and sensitive
  query parameters (`password`, `token`, `apiKey`, `authorizationToken`, ...)
  with `xxxxx` so endpoint URIs can be logged or introspected safely.
- Removed the unused `sanitizer.pathTraversal` regex — traversal detection
  lives in `containsTraversal`.
- Added unit test coverage for `security.go` (path validation, symlink
  containment, SQL stacked-statement parser, input sanitization).

### Components

- `openai`, `telegram`, `mail` — `Endpoint.URI()` now returns a redacted URI
  via `RedactURI`; API keys, bot tokens and passwords no longer leak into
  logs, error messages or management introspection. Authentication still reads
  the original parsed URL.
- `kafka`, `grpc` — outbound header propagation (Kafka headers, gRPC metadata)
  now blocks sensitive headers by default (`Authorization`, `Cookie`,
  `Proxy-Authorization`, `Set-Cookie`, `WWW-Authenticate`, case-insensitive).
  New `forwardHeaders=a,b` URI option provides an explicit allowlist;
  sensitive headers remain blocked even when listed.
- `grpc` — the `insecure=false` branch now works: TLS 1.2+ with system root
  CAs and `ServerName` derived from the target. New `caCert` URI option loads
  a custom PEM CA (rejected in combination with `insecure=true`); certificate
  file errors now fail at `CreateEndpoint` instead of at runtime.
- `mail` — new `requireStartTLS` URI option refuses to send credentials to
  SMTP servers that do not announce STARTTLS, with connection deadlines
  against stalled servers.

## [v0.6.0] - 2026-08-15

JSONPath expressions, PollEnrich, and Validate EIPs.

### Core (`gitlab.com/tranchida/gocamel`)

- **JSONPath Expression** — Added pure-Go `EvaluateJSONPath`, `JsonPath(...)`, `JsonPathHeader(...)`, and Simple Language function `${jsonpath:...}` for query navigation across JSON bodies, headers, maps, and structs without third-party dependencies.
- **PollEnrich EIP** — Added `PollEnrich` and `PollEnrichWithTimeout` processors allowing on-demand polling consumption of messages from external endpoints with timeout and aggregation strategies.
- **Validate EIP** — Added `Validate` and `ValidateFunc` processors validating messages in-flight and failing with `ErrValidationFailed` when predicates evaluate to false.

## [v0.5.0] - 2026-08-15

New Kafka and gRPC components, alongside JSON and XML DataFormats.

### Core (`gitlab.com/tranchida/gocamel`)

- **JSON DataFormat** — Added `JSONDataFormat` (`MarshalJson`, `UnmarshalJson`), supporting pretty-printing, typed target unmarshalling (`JSONUnmarshalType`), generic map/slice unmarshalling, and `json.Number`.
- **XML DataFormat** — Added `XMLDataFormat` (`MarshalXml`, `UnmarshalXml`), supporting XML declaration headers, indentation, typed struct unmarshalling, and DoS mitigation rejecting recursive `<!DOCTYPE>` entity declarations.

### Components

- `kafka` (`gitlab.com/tranchida/gocamel/components/kafka`) — New Apache Kafka component using `segmentio/kafka-go`, supporting producers with dynamic partition key / topic headers, consumers with consumer groups / partition assignments, and header propagation.
- `grpc` (`gitlab.com/tranchida/gocamel/components/grpc`) — New gRPC component using `google.golang.org/grpc`, supporting client producers with status code / metadata mapping, and server consumers with dynamic RPC dispatch.

## [v0.4.0] - 2026-08-15

Read lock mechanism across file/remote file components and route builder enhancements.

### Core (`gitlab.com/tranchida/gocamel`)

- **Read lock support** — Added `ReadLockStrategy` (`none`, `changed`, `rename`, `markerFile`) and common polling options (`readLockTimeout`, `readLockCheckInterval` / `readLockInterval`, `readLockMinLength`, `readLockMinAge`, `readLockMarkerFile`).
- **New exported helper** — `WaitForStable` to poll file metadata until stable and satisfying minimum constraints.
- **Route builder** — Wire nested child processors correctly and standardize file headers.

### Components

- `file`, `ftp`, `sftp`, `smb` — Full support for `readLock` strategies (`changed`, `rename`, `markerFile`, `none`) with automatic lock management and synchronization cleanup.

## [v0.3.0] - 2026-08-13

Security hardening and bug fixes across the core and several components.

### Core (`gitlab.com/tranchida/gocamel`)

- **SQL injection fixes** — `sql-stored` now honours the
  `CamelSqlStoredProcedureName` header only with `allowHeaderOverride=true`
  (default false), no longer interpolates the procedure name, and validates it
  against a strict identifier pattern before splicing it into the `CALL`
  statement. `SQLAggregationRepository` validates its table name at
  construction.
- **HTTP** — added `ReadTimeout`/`IdleTimeout` (60 s) to the consumer server,
  a canonical-key reflection guard for response headers, and the opt-in
  `SetSkipAuthorizationHeaders` producer option (strips `Authorization`/`Cookie`).
- **Net** — new `readTimeout` consumer option (default 60 s) against slowloris.
- **Exec** — a header-supplied executable must be a bare command name (no path),
  closing arbitrary command execution via `allowHeaderOverride`.
- **EIP fixes** — Routing Slip and Load Balancer no longer leak producers;
  the circuit breaker recovers panics so the half-open state always resets;
  `ChanProducer` deep-copies exchanges (data race); nested aggregators (inside
  Split/Multicast/Choice/Loop) get their completion timeouts wired and stopped;
  the Resequencer gained a `Stop()` method; the Delayer no longer leaks timers.
- **Simple language** — `random(0)` no longer panics; `padstart`/`padend` are
  bounded by `MaxSimpleInputBytes`; map access no longer panics on non-string
  key types; logical `&&`/`||` splitting respects quoted literals; `%` uses
  `math.Mod` for floats.
- **New exported helpers** — `ReadLimited` and `ParseInt64Option`.
- **Nil-context safety** — route lazy producers, the Idempotent Consumer and
  the Claim Check all fall back to `context.Background()` instead of passing a
  nil context to producers/repositories.

### Components

- `mail` — CRLF-stripped SMTP headers (header injection fix); the IMAP consumer
  closes stale clients on reconnect and supports `maxMessageSize` (with an
  `RFC822Size` pre-check); POP3 supports `maxMessageSize`.
- `ftp`, `sftp`, `smb` — new `maxMessageSize` consumer option; `smb` producer
  now guards its persistent connection with a mutex.
- `redis` — the shared client is closed exactly once (`sync.Once`).
- `telegram` — `Stop()` calls `StopReceivingUpdates()` and waits for the
  polling goroutine.

### Notes

- The `sql-stored` `CamelSqlStoredProcedureName` header and the `exec`
  header-supplied executable changed behaviour: both now require opt-in and
  stricter validation.

## [v0.2.0] - 2026-08-03

First release. GoCamel is a lightweight Apache Camel-inspired integration
framework for Go, organized as a Go workspace of independent modules.

### Core (`gitlab.com/tranchida/gocamel`)

- Zero external runtime dependencies.
- Routing engine: routes, pipeline, multicast, recipient list, split,
  aggregate, choice, filter, loop, saga, transform, resequencer, circuit
  breaker, wiretap, claim check, idempotent consumer, throttler, dynamic
  router, routing slip, message history, load balancer (round-robin/random),
  try/catch error handling and the Stop EIP.
- Simple Language expression evaluator (property/header/body access,
  string functions, math, date, base64, random, uuid) with a ReDoS guard.
- Stdlib-only components: direct, seda, chan, timer, http, exec, template,
  sql (with SQL aggregation/claim-check/idempotent repositories).
- Security helpers (`ValidatePath`, `ValidatePathInDir`, `SanitizeInput`,
  `IsSafePath`) reused across components.
- gosec and staticcheck clean across the whole workspace.

### Components (`gitlab.com/tranchida/gocamel/components/<name>`)

- `cron` — scheduled jobs.
- `file` — filesystem producer/consumer with move/delete post-processing.
- `ftp` — FTP producer/consumer.
- `mail` — SMTP/SMTPS producer, IMAP/IMAPS and POP3/POP3S consumers.
- `mongodb` — MongoDB component.
- `nats` — NATS producer/consumer.
- `openai` — OpenAI integration.
- `redis` — Redis component.
- `sftp` — SFTP with strict host key checking by default.
- `smb` — SMB shares.
- `telegram` — Telegram bot integration.

### Observability

- `observability/otel` — OpenTelemetry tracing interceptor.
- `observability/prometheus` — Prometheus metrics interceptor.

### Notes

- The examples module always builds against the in-repo modules and is not
  a published library.
- Pre-v1: breaking API changes are allowed between minor versions.

[v0.19.0]: https://github.com/tranchida/gocamel/releases/tag/v0.19.0
[v0.18.0]: https://github.com/tranchida/gocamel/releases/tag/v0.18.0
[v0.17.0]: https://github.com/tranchida/gocamel/releases/tag/v0.17.0
[v0.16.0]: https://github.com/tranchida/gocamel/releases/tag/v0.16.0
[v0.15.0]: https://github.com/tranchida/gocamel/releases/tag/v0.15.0
[v0.14.2]: https://github.com/tranchida/gocamel/releases/tag/v0.14.2
[v0.14.0]: https://github.com/tranchida/gocamel/releases/tag/v0.14.0
[v0.13.1]: https://github.com/tranchida/gocamel/releases/tag/v0.13.1
[v0.13.0]: https://github.com/tranchida/gocamel/releases/tag/v0.13.0
[v0.12.2]: https://github.com/tranchida/gocamel/releases/tag/v0.12.2
[v0.12.0]: https://github.com/tranchida/gocamel/releases/tag/v0.12.0
[v0.11.0]: https://github.com/tranchida/gocamel/releases/tag/v0.11.0
[v0.10.1]: https://github.com/tranchida/gocamel/releases/tag/v0.10.1
[v0.10.0]: https://github.com/tranchida/gocamel/releases/tag/v0.10.0
[v0.9.0]: https://github.com/tranchida/gocamel/releases/tag/v0.9.0
[v0.8.0]: https://github.com/tranchida/gocamel/releases/tag/v0.8.0
[v0.7.0]: https://github.com/tranchida/gocamel/releases/tag/v0.7.0
[v0.6.0]: https://github.com/tranchida/gocamel/releases/tag/v0.6.0
[v0.5.0]: https://github.com/tranchida/gocamel/releases/tag/v0.5.0
[v0.4.0]: https://github.com/tranchida/gocamel/releases/tag/v0.4.0
[v0.3.0]: https://github.com/tranchida/gocamel/releases/tag/v0.3.0
[v0.2.0]: https://github.com/tranchida/gocamel/releases/tag/v0.2.0
