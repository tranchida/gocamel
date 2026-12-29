+++
title = "YAML DSL"
weight = 15
+++
## Overview

The optional `github.com/tranchida/gocamel/dsl/yaml` module (package `yamldsl`) loads routes from YAML files. Its
syntax is a subset of the [Apache Camel YAML DSL](https://camel.apache.org/components/next/others/yaml-dsl.html), so
existing Camel knowledge carries over. Every YAML step is translated into a call on the fluent `RouteBuilder` DSL: a
YAML route and its Go equivalent build the same processors and behave identically.

The module lives outside the core, which stays free of third-party dependencies. It depends on `go.yaml.in/yaml/v3`.

```bash
go get github.com/tranchida/gocamel/dsl/yaml@latest
```

## Loading routes

```go
import (
	"github.com/tranchida/gocamel"
	yamldsl "github.com/tranchida/gocamel/dsl/yaml"
)

ctx := gocamel.NewCamelContext()
ctx.AddComponent("direct", gocamel.NewDirectComponent())
ctx.GetComponentRegistry().Bind("audit", myAuditProcessor) // beans referenced by name

routes, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml")
if err != nil {
	log.Fatal(err)
}
_ = routes
ctx.Start()
```

`LoadRoutes(ctx, io.Reader)` and `LoadRoutesFromBytes(ctx, []byte)` are also available.

- **Atomic**: if one route is invalid, none of the routes of the input is added to the context.
- **Precise errors**: every error carries the YAML line and column, e.g.
  `yaml dsl: line 8, column 23: to requires a non-empty "uri"`. Unknown steps and unknown keys are rejected.
- **Several documents**: a file may contain several YAML documents separated by `---`.
- **Trusted configuration**: a route file can use any registered component (`exec`, `sql`, `file`, ...). Never load
  route files from untrusted sources. Inputs are limited to `MaxDocumentSize` (16 MiB).
  An alias that refers to a node containing it, or aliases that expand to more than a million nodes, are rejected.

## Route structure

```yaml
- route:
    id: orders                 # optional route ID
    description: Order intake  # optional
    messageHistory: true       # optional, EnableMessageHistory()
    errorHandler:              # optional, DeadLetterChannel()
      deadLetterChannel:
        deadLetterUri: direct:dlq
        handled: true
        redeliveryPolicy:
          maximumRedeliveries: 3
          redeliveryDelay: 500   # ms, or a Go duration such as 500ms
          backOffMultiplier: 2
    from:
      uri: timer:tick
      parameters:              # appended to the URI query string
        period: 5000
      steps:
        - to: direct:next

# Shorthand without route settings
- from:
    uri: direct:next
    steps:
      - log: "${body}"
```

## Expressions

Steps that take an expression accept the `simple` and `constant` languages, in the three Camel forms:

```yaml
- setBody:
    simple: "Hello ${header.name}"
- setBody:
    simple:
      expression: "Hello ${header.name}"
- setBody:
    expression:
      constant: "Hello"
```

Durations are either milliseconds (`500`, as in Camel) or Go durations (`500ms`, `2s`).

## Supported steps

| Step | Fluent equivalent | Example |
|------|-------------------|---------|
| `to` / `toD` | `To` / `ToD` | `to: direct:a` or `to: {uri: http://host, parameters: {timeout: 5s}}` |
| `wireTap` | `WireTap` | `wireTap: direct:audit` |
| `enrich` / `pollEnrich` | `Enrich` / `PollEnrich` | `enrich: {uri: direct:lookup, aggregationStrategy: merge}` |
| `setBody` / `transform` | `SimpleSetBody`, `SetBody` / `TransformSimple` | `setBody: {simple: "${body}"}` |
| `setHeader` / `setProperty` | `SimpleSetHeader`, `SetHeader` / `SetProperty(Func)` | `setHeader: {name: h, constant: v}` |
| `removeHeader(s)` / `removeProperty(ies)` | `RemoveHeader(s)` / `RemoveProperty(ies)` | `removeHeaders: {pattern: "tmp*", excludePattern: tmpKeep}` |
| `log` | `LogSimple` | `log: "Received ${body}"` |
| `process` | `ProcessRef` | `process: {ref: myProcessor}` |
| `stop` | `Stop` | `stop: {}` |
| `filter` | `Filter` / Choice | see below |
| `choice` | `Choice` | `when` list + optional `otherwise` |
| `split` | `Split` / `SplitXPath` | `tokenize`, `xpath`, `simple`, `parallelProcessing`, `maxConcurrency`, `aggregationStrategy`. `simple: "${body}"` alone gives one exchange per element of a list |
| `aggregate` | `Aggregate` | `correlationExpression`, `completionSize`, `completionTimeout`, `completionPredicate`, `aggregationStrategy` (default: `groupedBody`), `aggregationRepository` (default: in-memory), optional `steps` |
| `resequence` | `Resequence` | `simple`, `startSequence`, `timeout`, `capacity`, `steps` |
| `loop` | `Loop` / `LoopSimple` | `loop: {constant: 3, steps: [...]}` |
| `multicast` | `Multicast` | each step is a branch; `parallelProcessing`, `aggregationStrategy` |
| `loadBalance` | `LoadBalance` | `roundRobin`, `random`, or `custom` / `strategy` + `steps` |
| `pipeline` | `Pipeline` | groups steps, e.g. a multi-step multicast branch |
| `doTry` | `DoTry` | `doCatch` (with `exception`) and `doFinally` |
| `circuitBreaker` | `CircuitBreaker` | `failureThreshold`, `successThreshold`, `openTimeout`, `steps`, optional `onFallback.steps` |
| `claimCheck` | `ClaimCheck` | `operation` (`Push`, `Pop`, `Get`, `Discard`), optional `key` and `repository` |
| `saga` | `Saga` | `timeout`, `recoverIncomplete`, optional `repository`, `actions` (`action` + optional `compensation`) |
| `recipientList` / `routingSlip` / `dynamicRouter` | same names | `routingSlip: {simple: "${header.slip}"}` |
| `delay` | `Delay` / `DelayFunc` | `delay: 500` or `delay: {simple: "${header.wait}"}` |
| `throttle` | `Throttle` | `throttle: {constant: 10, timePeriodMillis: 1000}` |
| `sample` | `Sample` / `SampleEvery` | `sample: {samplePeriod: 1000}` or `{messageFrequency: 10}` |
| `validate` | `Validate` | `validate: {simple: "${body != ''}"}` |
| `idempotentConsumer` | `IdempotentConsumer` | `{simple: "${header.id}", idempotentRepository: repo}` |
| `marshal` / `unmarshal` | `MarshalJson`, `UnmarshalCSV`, ... | `json`, `xml`, `csv`, `zip`, `tarGz`, `rss` |

`yamldsl.SupportedSteps()` returns the list at runtime.

### Filter

With nested `steps`, `filter` follows Apache Camel: only the nested steps are skipped for non-matching exchanges and
the route continues. Without `steps`, it maps to the fluent `Filter`: non-matching exchanges stop.

```yaml
- filter:
    simple: "${header.type == 'order'}"
    steps:
      - to: direct:orders
- to: direct:all   # receives every exchange
```

### Choice, split and nested blocks

Blocks nest freely:

```yaml
- split:
    tokenize: "\n"
    parallelProcessing: true
    steps:
      - choice:
          when:
            - simple: "${body startsWith 'ERR'}"
              steps:
                - to: direct:errors
          otherwise:
            steps:
              - to: direct:lines
```

### Do-Try-Catch

GoCamel errors carry no class names: a `doCatch` `exception` entry matches when the error message contains it.
A `doCatch` without `exception` catches every error.

```yaml
- doTry:
    steps:
      - to: http://inventory/api
    doCatch:
      - exception: [ "timeout", "connection refused" ]
        steps:
          - to: direct:retryLater
    doFinally:
      steps:
        - log: "inventory call done"
```

### Aggregate & built-in strategies

`aggregate` correlates incoming exchanges in memory (or via a persistent `aggregationRepository` such as `NATSKVAggregationRepository` or `SQLAggregationRepository`) and supports built-in `aggregationStrategy` names (`groupedBody`, `groupedMessage`, `useLatest`, `useOriginal`, `stringConcat`) as well as custom registry beans (which take precedence):

```yaml
- route:
    id: correlate-scans
    onException:
      - exception: [ "timeout" ]
        maximumRedeliveries: 2
        redeliveryDelay: 250ms
        handled: true
        steps:
          - to: direct:errors
    from:
      uri: direct:scans
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.X-Scan-Key}"
            completionSize: 2
            completionTimeout: 5m
            aggregationStrategy: groupedMessage
            steps:
              - marshal:
                  json: {}
              - to: direct:combined
```

## Beans and Go-only objects

Processors, custom strategies, and persistent repositories are Go values. Bind them in the context registry and
reference them by name:

| Key | Expected type | Resolved |
|-----|---------------|----------|
| `process.ref` | `gocamel.Processor` | at runtime (like `ProcessRef`) |
| `aggregationStrategy` | `gocamel.AggregationStrategy` | at load time (built-ins: `groupedBody`, `groupedMessage`, `useLatest`, `useOriginal`, `stringConcat`) |
| `aggregationRepository` | `gocamel.AggregationRepository` | at load time (default: in-memory) |
| `claimCheck.repository` | `gocamel.ClaimCheckRepository` | at load time (default: shared in-memory) |
| `loadBalance.custom` | `gocamel.LoadBalancerStrategy` | at load time (built-ins: `roundRobin`, `random`) |
| `saga.repository` | `gocamel.SagaRepository` | at load time (default: in-memory) |
| `idempotentRepository` | `gocamel.IdempotentRepository` | at load time (default: in-memory) |

## Placeholders & secrets

Routes can reference external configuration and encrypted secrets via typed placeholders:

- `{{prop:<key>}}` and `{{prop:<key>:<default>}}` — resolved via `PropertyResolver` (`WithPropertyResolver`).
- `{{secret:<key>}}` — resolved via `SecretResolver` (`WithSecretResolver`). Inline defaults are forbidden on secrets.
- Go template expressions such as `{{.Name}}` are left untouched.

```go
routes, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml",
	yamldsl.WithPropertyResolver(yamldsl.MapPropertyResolver{"nats.url": "nats://127.0.0.1:4222"}),
	yamldsl.WithSecretResolver(myVaultResolver),
)
```

Resolved secret values are scrubbed from all returned errors, escaped according to URI position to prevent parameter
injection, never passed through the Simple Language parser (preventing `${...}` injection), and rejected in `log` and
predicate steps (`filter`, `choice.when`, `validate`).

## Dry-run validation & graph export

Use `ParseAndValidate([]byte, ...Option)`, `ParseGraph(io.Reader, ...Option)`, or `ParseGraphFromFile(path, ...Option)`
to validate YAML routes without mutating a `CamelContext` and obtain a JSON-serializable `*yamldsl.Graph`:

```go
graph, err := yamldsl.ParseAndValidate(yamlBytes,
	yamldsl.WithValidationContext(ctx),          // optional: verify registered components & beans
	yamldsl.WithAllowedSchemes("nats-js", "http"), // optional: enforce allowed connector policy
)
if err != nil {
	var pe *yamldsl.ParseError
	if errors.As(err, &pe) {
		fmt.Printf("error at %d:%d: %s\n", pe.Line, pe.Column, pe.Message)
	}
}
flow := graph.Routes[0].FlowGraph() // flat nodes & edges for SVG / Mermaid rendering
```

The exported `Graph` lists all referenced `Properties`, `Secrets`, `EndpointSchemes`, and `ReferencedBeans`. Hardcoded
URI credentials are masked and resolved secret values are never included in the graph.

## Not supported

Top-level `beans`, `routeConfiguration`, `routeTemplate`, `rest`, `intercept` and top-level `onException` entries are
rejected with an explicit error: declare `errorHandler` and `onException` inside each `route:` or configure them in Go.
Expression languages other than `simple` and `constant` (except `split.xpath`) are not available; use Simple functions
such as `${jsonpath:...}` or `${xpath:...}` instead.

## Building blocks

The module relies on `RouteBuilder.Within(container, func(*RouteBuilder))`, a core method that fills any processor
container (`Pipeline`, `Splitter`, `LoopProcessor`, `Multicast`, ...) with the full fluent DSL while sharing the route's
lifecycle and error accumulation. Other declarative front-ends can use it the same way.
