<div align="center">

# GoCamel

**Enterprise Integration Framework for Go**

[![Release](https://img.shields.io/badge/version-v1.4.0-blue)](https://github.com/tranchida/gocamel/releases/tag/v1.4.0)
[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go)](https://golang.org/)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

🌐 **Language / Langue**: 🇺🇸 English | [**🇫🇷 Français**](./README.fr.md)

</div>

---

GoCamel is an enterprise integration library inspired by [Apache Camel](https://camel.apache.org/), written in Go. It
provides a powerful DSL for creating integration routes to connect different systems and services.

## ✨ Features

- 🔀 **Route & Endpoint Architecture** - Fluent DSL for building integration flows
- 🧾 **YAML Route DSL** - Declarative routes in YAML (Apache Camel YAML DSL syntax), optional `dsl/yaml` module
- 📬 **Message Management** - Body and headers with typed accessors (`GetBodyAsString`, `GetHeaderAsInt`, etc.)
- 🔄 **Camel Context** - Lifecycle management for routes and components
- 📦 **Registry & Beans** - Register and lookup custom processors and beans by name
- ⚙️ **Processors** - Custom logic implementation with `Processor` interface and `ProcessRef`
- ⚖️ **Transactional Routes** - Unit of Work pattern for reliable message processing
- 🧩 **Enterprise Integration Patterns** - Split, Aggregate, Multicast, Choice, Filter, Recipient List, Routing Slip, Wire Tap,
  Stop, ToD, Loop, Saga (persistent state, per-step timeout, opt-in crash recovery), Transform, Enrich, PollEnrich,
  Validate, Message History
- 🚑 **Error Handling** - Route `ErrorHandler`, Dead Letter Channel, Do-Try-Catch and `OnException` per-error-type
  handlers (`errors.Is`/`errors.As` matching, redelivery with backoff, `Handled`/`Continued`)
- 📝 **Simple Language & JSONPath** - Dynamic expressions (`${body}`, `${header.name}`, `${jsonpath:$.path}`, functions)
- 🧭 **XPath 1.0 & XML Schema (XSD)** - Stdlib-only XPath predicates for Choice/Filter/Split/Validate (`${xpath:...}`) and XSD validation (`ValidateXSD`, `validator:` component)
- 🔌 **Multiple Components** - HTTP, File, FTP, SFTP, SMB, Mail, SQL, Telegram, OpenAI, Cron, Redis, NATS, Go Channel (chan), TCP/UDP (net), etc.
- 🛠️ **REST Management API** - JMX-like monitoring and control
- 🔒 **Security Utilities** - Path traversal protection, SQL injection prevention, input sanitization

## 📦 Installation

Release **v1.4.0** adds NATS JetStream support (durable Pull consumers, explicit/automatic acknowledgements, deduplication and DLQ), YAML DSL placeholders, secret resolution, dry-run validation and graph export, core global interceptors and route lifecycle state events, and migrates `components/smb` to `cloudsoda/go-smb2`. See the [CHANGELOG](CHANGELOG.md) and the [v1.4.0 release notes](site/src/content/docs/en/releases/v1.4.0.md). Releases up to v0.16.0 remain available under the old `gitlab.com/tranchida/gocamel` path.

Go **1.27.0 or later** is required for the core, components and examples. The workspace and `.go-version` default to Go 1.27.0.

The core module (routing engine, EIPs, Simple Language and all stdlib-only
components: direct, seda, chan, timer, http, exec, template, sql, sql-stored, net, mock, validator, plus XPath and XSD) has **zero
external runtime dependencies** and builds without CGO (tests use the pure-Go
`modernc.org/sqlite` driver):

```bash
go get github.com/tranchida/gocamel@v1.4.0
```

Components that rely on third-party libraries live in their own Go modules —
you only pull the dependencies of what you actually use:

```bash
go get github.com/tranchida/gocamel/components/kafka@v1.4.0     # segmentio/kafka-go
go get github.com/tranchida/gocamel/components/grpc@v1.4.0      # google.golang.org/grpc
go get github.com/tranchida/gocamel/components/redis@v1.4.0    # go-redis
go get github.com/tranchida/gocamel/components/nats@v1.4.0     # nats.go
go get github.com/tranchida/gocamel/components/mongodb@v1.4.0  # mongo-driver
go get github.com/tranchida/gocamel/components/mail@v1.4.0     # SMTP/IMAP/POP3
go get github.com/tranchida/gocamel/components/ftp@v1.4.0
go get github.com/tranchida/gocamel/components/sftp@v1.4.0
go get github.com/tranchida/gocamel/components/smb@v1.4.0
go get github.com/tranchida/gocamel/components/telegram@v1.4.0
go get github.com/tranchida/gocamel/components/webex@v1.4.0     # Cisco Webex (Mercury WebSocket + REST)
go get github.com/tranchida/gocamel/components/openai@v1.4.0
go get github.com/tranchida/gocamel/components/anthropic@v1.4.0
go get github.com/tranchida/gocamel/components/ollama@v1.4.0
go get github.com/tranchida/gocamel/components/jev@v1.4.0       # Jev (OpenRouter Decisions API)
go get github.com/tranchida/gocamel/components/cron@v1.4.0     # robfig/cron
go get github.com/tranchida/gocamel/components/file@v1.4.0     # fsnotify watcher
go get github.com/tranchida/gocamel/components/stomp@v1.4.0    # go-stomp (ActiveMQ/JMS)
go get github.com/tranchida/gocamel/dsl/yaml@v1.4.0          # YAML route DSL (go.yaml.in/yaml/v3)
go get github.com/tranchida/gocamel/observability/prometheus@v1.4.0
go get github.com/tranchida/gocamel/observability/otel@v1.4.0
```

```go
import (
	"github.com/tranchida/gocamel"
	"github.com/tranchida/gocamel/components/redis"
)

ctx := gocamel.NewCamelContext()
ctx.AddComponent("redis", redis.NewRedisComponent())
```

Metrics and tracing are route interceptors provided by the observability
modules:

```go
import (
	gocamelotel "github.com/tranchida/gocamel/observability/otel"
	gocamelprom "github.com/tranchida/gocamel/observability/prometheus"
)

ctx.CreateRouteBuilder().
	From("timer:tick?period=5000").
	Intercept(gocamelprom.Metrics()).
	Intercept(gocamelotel.Tracing()).
	...
```

## 🚀 Quick Start

```go
package main

import (
	"log"

	"github.com/tranchida/gocamel"
)

func main() {
	context := gocamel.NewCamelContext()

	// timer period and delay are integer milliseconds (default 1000)
	route, err := context.CreateRouteBuilder().
		From("timer:tick?period=5000").
		SetBody("Hello World").
		LogSimple("${body}").
		To("direct:output").
		Build()
	if err != nil {
		log.Fatal(err)
	}

	context.AddRoute(route)
	context.Start()
	select {}
}
```

## 🧾 YAML Route DSL

Routes can also be declared in YAML with the optional `dsl/yaml` module, using a
syntax modelled on the Apache Camel YAML DSL. Each YAML step is mapped onto the
fluent `RouteBuilder` DSL, so a YAML route behaves exactly like its Go equivalent.

```yaml
# routes.yaml
- route:
    id: orders
    from:
      uri: direct:orders
      steps:
        - unmarshal:
            json: {}
        - choice:
            when:
              - simple: "${body['priority'] == 'high'}"
                steps:
                  - to: direct:express
            otherwise:
              steps:
                - log: "standard order ${body['id']}"
                - to: direct:standard
```

```go
import yamldsl "github.com/tranchida/gocamel/dsl/yaml"

ctx := gocamel.NewCamelContext()
ctx.AddComponent("direct", gocamel.NewDirectComponent())
if _, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml"); err != nil {
	log.Fatal(err) // e.g. yaml dsl: line 12, column 19: unknown step "tooo" ...
}
ctx.Start()
```

Errors point at the YAML line and column (as `*yamldsl.ParseError`), and loading is
all-or-nothing. Pass `yamldsl.WithPropertyResolver` / `yamldsl.WithSecretResolver`
to resolve `{{prop:...}}` and `{{secret:...}}` placeholders without exposing secrets
in logs, errors, or URIs, and call `yamldsl.ParseAndValidate` / `yamldsl.ParseGraph`
for dry-run validation and read-only route graph export (`RouteSpec.FlowGraph()`).
See the [YAML DSL page](site/src/content/docs/en/yaml-dsl.md) for the full reference.

## 📝 Simple Language Examples

```go
// Dynamic expressions
builder.From("direct:start").
SimpleSetBody("Hello ${body} at ${date:now}").
SimpleSetHeader("X-Request-ID", "${uuid}").
To("direct:output")

// Content-based routing
builder.From("direct:start").
Choice().
When("${header.priority == 'high'}").
To("direct:urgent").
When("${body['count'] > 100}").
To("direct:large-batch").
Otherwise().
To("direct:normal").
EndChoice()
```

## 🔌 Available Components

| Component      | Description                   |
|----------------|-------------------------------|
| **HTTP**       | HTTP server and client        |
| **Net**        | Raw TCP/UDP sockets           |
| **Kafka**      | Apache Kafka messaging        |
| **STOMP**      | ActiveMQ/JMS messaging over STOMP |
| **gRPC**       | gRPC client and server        |
| **File**       | Local file system operations  |
| **FTP/SFTP**   | File transfer via FTP/SSH     |
| **SMB**        | Windows/Samba shares          |
| **Direct**     | In-memory synchronous routing |
| **SEDA**       | In-memory asynchronous queue  |
| **NATS**       | Asynchronous event messaging (Core NATS `nats:` and JetStream `nats-js:` / `jetstream=true` with durable Pull consumers, `PubAck`, `Nats-Msg-Id` deduplication, retries, and DLQ) |
| **Redis**      | Commands & Pub/Sub messaging  |
| **Go Channel** | Native Go channel integration |
| **Timer/Cron** | Scheduled triggers            |
| **Telegram**   | Bot integration               |
| **Webex**      | Cisco Webex bot integration (Mercury WebSocket + REST) |
| **OpenAI**     | ChatGPT/GPT-4 & OpenAI-compatible providers (OpenRouter, Groq, ...) |
| **Anthropic**  | Claude Messages API (native)  |
| **Ollama**     | Local LLMs and Ollama Cloud (chat/generate/embed, native API) |
| **Jev**        | Typed decisions (yes/no, choice, score) via OpenRouter |
| **Mail**       | SMTP/IMAP/POP3 email          |
| **SQL**        | Database queries              |
| **SQL-Stored** | Stored procedure calls (`[]StoredProcedureParam`, `IN` parameters) |
| **MongoDB**    | MongoDB CRUD operations       |
| **Template**   | Go template processing        |
| **Exec**       | System command execution      |
| **Mock**       | Test endpoint recording exchanges, with expectations and `Route.AdviceWith` endpoint substitution |
| **Validator**  | XML Schema (XSD) validation of the body or a header (`validator:schemas/order.xsd`) |

## 🧾 Data Formats

| Data Format | Description                                                        |
|-------------|--------------------------------------------------------------------|
| **JSON**    | Marshal/unmarshal JSON with `MarshalJson()` / `UnmarshalJson()` or `Marshal(NewJSONDataFormat(...))` |
| **XML**     | Marshal/unmarshal XML with `MarshalXml()` / `UnmarshalXml()` or `Marshal(NewXMLDataFormat(...))` |
| **CSV**     | Marshal/unmarshal CSV with `MarshalCSV()` / `UnmarshalCSV()` or `Marshal(NewCSVDataFormat(...))` |
| **RSS**     | Marshal/unmarshal RSS XML with `Marshal(NewRSSDataFormat())` and `Unmarshal(NewRSSDataFormat())` |
| **ZIP**     | Marshal/unmarshal ZIP archives with `MarshalZip()` / `UnmarshalZip()` — supports password-protected archives (WinZip AES-256 read/write, legacy ZipCrypto read) |
| **Tar.gz**  | Marshal/unmarshal gzipped tar archives with `MarshalTarGz()` / `UnmarshalTarGz()` |

ZIP and tar.gz unmarshalling is hardened against zip bombs (per-entry size
limit, `ZipMaxEntrySize` / `TarGzMaxEntrySize`) and zip-slip/tar-slip path
traversal. A single-entry archive unmarshals to the raw file content; a
multi-entry archive unmarshals to `map[string][]byte`. While marshalling, a
single `[]byte`/`string` body becomes one entry (named after the
`CamelFileName` header when present), and `map[string][]byte` or `ZipFiles` /
`TarGzFiles` become multiple entries.

## 🧭 XPath & XML Schema (XSD)

The core ships a stdlib-only XPath 1.0 engine and XSD 1.0 validator (no CGO, no libxml2).

```go
ns := gocamel.XPathNamespace("o", "urn:orders")

builder.From("direct:orders").
    ValidateXSD("schemas/order.xsd").                    // or To("validator:schemas/order.xsd")
    Filter(gocamel.XPath("/o:order[o:total > 0]", ns)).  // any gocamel.Predicate
    Choice().
        WhenXPath("/o:order[@priority='high']", ns).To("direct:urgent").
        When("${xpath:count(//item) > 10}").To("direct:bulk").
        Otherwise().To("direct:standard").
    EndChoice().
    SplitXPath("/o:order/o:item", ns).                   // one XML fragment per item
        To("direct:item").
    End()
```

- **XPath**: all XPath 1.0 axes (except `namespace::`), predicates, operators and core functions (plus `ends-with`, `upper-case`, `lower-case`); `$name` variables resolve to headers then exchange properties; result types via `XPathResult(...)`; `XPathHeader(name)` evaluates a header. Bounded by `MaxXMLDepth`, `MaxXMLNodes`, `MaxXPathNodeVisits`.
- **XSD**: elements, complex/simple types, sequence/choice/all, groups, extension/restriction, wildcards, substitution groups, nillable, fixed, all built-in datatypes and facets, local `xs:include`/`xs:import` (confined to the schema directory, or an `fs.FS` such as `embed.FS` with `LoadXSDSchemaFS`). Failures return `*XSDValidationError` (line, path, message per issue) matching `ErrSchemaValidation` and `ErrValidationFailed`. Not supported: identity constraints (`xs:key`/`xs:unique`/`xs:keyref`), `xs:redefine`, `xsi:type`.

## 🔒 Security

GoCamel includes built-in security utilities to protect against common vulnerabilities:

### Security Features

- **Path Traversal Protection** - Prevents directory traversal and archive slip attacks (`ConfineFileName`, `ValidatePathInDir`, `ValidateRemotePath`, rejecting leading `/` and `\` archive entries)
- **SQL Injection Prevention** - The query is trusted configuration and is never interpolated with message data; dynamic values are bound as positional parameters. Multi-dialect lexical scanning rejects stacked statements while supporting quotes, backticks, dollar-quoting and comments
- **Input Sanitization** - Removes null bytes and control characters from user input
- **Path Validation** - Ensures file paths stay within allowed directories, resolving symlinks (`O_NOFOLLOW` / `EvalSymlinks`) so a link inside the base directory cannot escape it
- **No Credential Reflection** - The HTTP consumer never echoes inbound request headers (`Cookie`, `Authorization`, ...) back in its response
- **Redirect & Credential Isolation** - `HTTPComponent` blocks HTTPS→HTTP downgrade redirects and strips auth headers on cross-origin redirects by default (`SetCheckRedirect`); AI components refuse auth-leaking 3xx redirects; `RedactURI` unifies 18 sensitive URI keys across logs and errors
- **Bounded Body Reads** - HTTP, AI, archive, mail and file bodies are size-limited (`DefaultMaxBodySize`, 32 MiB by default) to prevent memory exhaustion
- **Panic Containment** - A panicking processor fails its exchange rather than the whole process
- **Escaped Dynamic URIs** - `ToD`, `PollEnrich`, `RecipientList`, `RoutingSlip` and `DynamicRouter` evaluate templates with position-aware escaping (`InterpolateURI` / `EvaluateURI`), blocking endpoint option injection and authority SSRF
- **Header Isolation** - Internal `Camel*` headers never cross HTTP, gRPC, Kafka or STOMP boundaries, reserved STOMP protocol headers and `\x00` bytes are blocked, a client's `Authorization`/`Cookie` are not relayed to an upstream unless opted in, and response headers such as `Set-Cookie` are not replayed to the next HTTP call
- **Bounded Resources** - The shared producer cache (1000), `MemoryIdempotentRepository` (`100_000`), `MemoryClaimCheckRepository` (`10_000`), TCP consumer connections (`maxConnections=1024`), JSONPath traversal limits and parallel Split/RecipientList/WireTap branches (`MaxConcurrency`, 10) are bounded by default
- **Exec Allowlist & Confinement** - A `CamelExecCommandExecutable` header may only select the URI executable or one listed in `allowedExecutables`, and `workingDir` / `outFile` are confined against traversal and symlinks
- **Protected Management API** - DNS rebinding and CSRF protection, optional bearer token (`SetAuthToken`)

### Security Utilities (`security.go`)

```go
// Validate a file path
err := gocamel.ValidatePath("/data/file.txt")
if err != nil {
// Path contains traversal patterns or null bytes
}

// Ensure path is within specific directory
err = gocamel.ValidatePathInDir("/data/output.txt", "/data")

// Check if path is safe
isSafe := gocamel.IsSafePath("/data/file.txt", false)

// Sanitize user input
sanitized := gocamel.SanitizeInput(userInput)
```

### Best Practices

- Always validate file paths from user input
- Use `ValidatePathInDir()` when working with uploads or file operations
- Never execute unsanitized external commands
- Use parameter binding for SQL queries instead of string concatenation
- Put a middleware on the HTTP consumer (`SetMiddleware`) before exposing it to an untrusted network — it ships with no authentication

## ⚠️ Upgrade Notes

Two defaults changed for security and Apache Camel alignment. Both are
opt-out if the previous behaviour is required.

**The `CamelSqlQuery` header no longer overrides the configured statement.**
The header replaced the SQL statement wholesale, so any component mapping
external metadata onto headers could hand a caller full control of the query.
It is now ignored unless the endpoint opts in:

```go
// Before: the header silently replaced the statement
builder.To("sql://appdb?query=SELECT+1")

// After: opt in explicitly, and only with trusted headers
builder.To("sql://appdb?allowHeaderOverride=true&query=SELECT+1")
```

**The HTTP producer treats a response status ≥ 300 as an error**, matching
Apache Camel. The error wraps `gocamel.ErrHTTPStatus`; the body and
`CamelHttpResponseCode` are still available on `Out`:

```go
// Restore the previous permissive behaviour
http := gocamel.NewHTTPComponent()
http.SetThrowExceptionOnFailure(false)
```

**MongoDB `update` rejects an empty filter**, including a missing `"filter"`
key and an empty document (`{}` / `bson.M{}`). Like `remove`, that would
mass-update every document in the collection. It is rejected unless the
endpoint opts in:

```go
// Opt in explicitly to allow updating the whole collection
builder.To("mongodb://myconn?collection=items&operation=update&allowUpdateAll=true")
```

Two further behaviour changes are unlikely to need action: splitting a
`[]byte` body now yields a single part instead of one exchange per byte, and
the HTTP consumer no longer echoes unchanged inbound request headers in its
response.

**v1.2.0 release changes.** Messages that were lost or altered without an error now fail or arrive intact. These points may need action:

- **Bodies:** a map, a slice or a struct sent to a file, messaging, mail, gRPC, network or AI component is an error instead of being sent as its Go representation. Marshal it first (`MarshalJson()`).
- **`kafka`:** the producer waits for all the in-sync replicas (`acks=one` or `acks=none` to relax it), and a consumer needs `groupId` or `partition`.
- **`file`, `ftp`, `sftp`, `smb`:** with `recursive=true`, `CamelFileName` holds the relative path (`sub/a.txt`; `${file:onlyname}` gives the base name), and the remote `move`/`moveFailed` keep the subdirectory. An unknown `fileExist` or `readLock` value is an error.
- **Idempotent consumer:** a message without a key fails instead of being dropped as a duplicate.
- **JSON:** integers beyond 2^53 are decoded as `json.Number` instead of a rounded `float64`.
- **`http`:** the values of a repeated request header are joined with `, `, and the default client uses the proxy environment variables.

**v1.0.0 release changes.** These security, concurrency, and semantic fixes introduce breaking or visible behaviour changes:

- **`sql-stored` parameters:** unordered `map[string]any` bodies are rejected (pass `[]gocamel.StoredProcedureParam` in deterministic positional order), and `ParamDirectionOut` / `ParamDirectionInOut` parameters return an error instead of being bound silently as plain `IN` values.
- **`sql` and `sql-stored` URI options:** endpoint options (`query`, `procedure`, `allowHeaderOverride`, etc.) are read strictly from URI query parameters, ignoring environment variables.
- **Empty-result `In.Body` clearing (`sql`, `mongodb`, `redis`):** `sql` (`outputType=SelectOne` with 0 rows), `mongodb` (`operation=findOne` on `mongo.ErrNoDocuments`, setting `CamelMongoDbResultTotal=0`), and `redis` (`command=GET` on `redis.Nil`) clear both `In.Body` and `Out.Body` to `nil` so downstream steps and `GetResponse()` do not retain the query, filter, or key.
- **`grpc` consumer TLS & status:** `GRPCConsumer` enforces TLS 1.2+ and rejects `insecure=false` unless both `certFile` and `keyFile` are configured; it reads `exchange.GetResponse()`, requires `CamelGrpcStatusCode > 0` for errors, and sanitizes internal error details. `GRPCProducer` honors `timeout` and filters `Camel*` headers.
- **`direct` consumer lifecycle:** `DirectProducer.Send` requires the target `DirectConsumer` to be started (`Start()`).
- **`http` redirects & gzip:** `NewHTTPComponent` blocks HTTPS→HTTP downgrade redirects and strips credential headers on cross-origin redirects by default (`SetCheckRedirect`); the producer drops outbound `Accept-Encoding` so `http.Transport` handles gzip transparently.
- **Archive unmarshaling (`zip`, `tar.gz`):** rejects entry names starting with `/` or `\` instead of stripping leading slashes; enforces ZipCrypto CRC and WinZip AES pre-decrypt MAC verification.
- **`template` encoding & overrides:** non-UTF-8 `encoding` URI values fail fast at endpoint creation, and `CamelTemplatePath` overrides are confined to the endpoint template directory.
- **AI components (`anthropic`, `openai`, `ollama`, `jev`):** reject `nil` bodies and hostless/opaque `baseURL`s, refuse 3xx redirects, and cap responses at 32 MiB. `anthropic` disables SDK environment auto-loading (`WithoutEnvironmentDefaults()`), reads `ANTHROPIC_API_KEY`, and validates `temperature` in `[0, 1]`; `openai` reads `OPENAI_API_KEY`.
- **`mail` polling & fetch:** `DefaultPollDelay` is fixed from `60µs` to `60s`, `maxMessageSize` defaults to 32 MiB when `<= 0`, IMAP uses `BODY.PEEK[]` and `UIDExpunge`, and POP3 uses `RetrRaw`/MIME with `LIST` size limits and `QUIT` after `DELE`.
- **`file` directory writes:** `CamelFileName` is required when the producer URI points to a directory.
- **In-memory repositories:** `MemoryIdempotentRepository` (`100_000`) and `MemoryClaimCheckRepository` (`10_000`, UUID keys) are bounded by default.
- **`cron`:** `trigger.repeatCount=0` returns immediately without scheduling; `deleteJob=false` retains the job entry on `Stop()`; unspaced `TZ=`/`CRON_TZ=` prefixes are rejected.
- **Simple Language & JSONPath:** recursive-descent Simple parser removes string-vs-float `==`/`!=` type juggling and uses `int64` for `file:length`; JSONPath enforces cycle, depth (`1000`), result (`100_000`), and node-visit (`1_000_000`) bounds.

**Earlier security review fixes (since v0.14.0).** These changes also affect route behaviour:

- `ToD` escapes interpolated values by position (query-escaped in the query
  string; `?` and `#` escaped in the path). A template that relied on a header
  to inject raw query text must now build the whole URI in one placeholder
  (`ToD("${header.uri}")`), which is inserted as-is and must be trusted.
- The HTTP consumer drops inbound `Camel*` request headers and never emits
  `Camel*` headers in its response; the producer never sends them upstream.
- The HTTP producer no longer relays a client's unchanged `Authorization` or
  `Cookie` to the upstream. Restore it for a pass-through proxy with
  `SetForwardInboundCredentials(true)`.
- The HTTP producer rejects body types other than `[]byte`, `string`,
  `io.Reader` and `nil` (they used to be sent as an empty body). Repeated
  response headers are stored as `[]string`.
- The template `json` function now outputs real JSON for every value (a map
  used to render as `map[k:v]`) and escapes `<`, `>` and `&`.
- SEDA and chan consumers process exchanges under their own context and finish
  the queued exchanges on `Stop` (bounded by `shutdownTimeout`, default 30 s).
- The shared producer cache holds at most 1000 producers
  (`SetProducerCacheSize`), and the TCP consumer at most 1024 connections
  (`maxConnections`).
- An `ErrorHandler` returning `nil` retries the failed step; the retries are
  now bounded (`MaxErrorHandlerRetries`). `DeadLetterHandled(true)` makes a
  dead-lettered exchange count as handled.

## 📚 Documentation

- [**Live Documentation Website**](https://gocamel.tranchida.cloud/)
- [Examples](examples/)
- [Architecture](https://gocamel.tranchida.cloud/en/architecture/)
- [API Reference](https://gocamel.tranchida.cloud/en/reference/)

## 🤝 Contributing

Contributions are welcome! Please see [GitHub Issues](https://github.com/tranchida/gocamel/issues).

## ✍️ Author

**Giampaolo Tranchida** - [giampaolo@tranchida.ch](mailto:giampaolo@tranchida.ch)

## 📄 License

Apache License, Version 2.0 - see [LICENSE](LICENSE) file for details.

---

<div align="center">
  <sub>Built with ❤️ by [Giampaolo Tranchida](mailto:giampaolo@tranchida.ch) and the GoCamel team</sub>
</div>

## Routing and delivery guarantees

Route steps consume the preceding step’s output, including headers; removed headers stay removed. Read the final combined message with `exchange.GetResponse()`. Parallel Split, Multicast and RecipientList branches complete their own callbacks, and their aggregation runs in input order with panic recovery.

`PollEnrich` receives one message without draining or stopping its queue. It supports `seda`, `chan` and custom endpoints implementing `PollingEndpoint`; other endpoints return an error. Kafka and STOMP retry failed processing (exponential backoff, bounded by `maxRedeliveries`) and Kafka retries commits before fetching another record; a message sent to a `DeadLetterChannel` is committed instead of redelivered. After `maxRedeliveries` (default 10) a permanently failing message is logged and committed; use a `DeadLetterChannel` to keep it.

See the [routing concepts](site/src/content/docs/en/concepts.md), [EIP contracts](site/src/content/docs/en/eip.md) and [component lifecycle notes](site/src/content/docs/en/components.md) for details.
