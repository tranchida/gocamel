+++
title = "Simple Language"
weight = 14
+++
## Overview

Simple Language is a dynamic expression language inspired by Apache Camel. It enables embedding expression placeholders
in strings for dynamic routing, message transformation, and conditional processing.

## Syntax

Expressions are enclosed in `${...}`:

```go
"Hello ${body}"                 // Message body
"Priority: ${header.priority}"  // Header value
"ID: ${exchangeProperty.id}"    // Exchange property
```

## Built-in Variables

| Variable                   | Description       | Example                             |
|----------------------------|-------------------|-------------------------------------|
| `${body}`                  | Message body      | `${body}`                           |
| `${header.name}`           | Header value      | `${header.Content-Type}`            |
| `${exchangeProperty.name}` | Exchange property | `${exchangeProperty.correlationId}` |

## Built-in Functions

| Function                        | Description                | Example                           |
|---------------------------------|----------------------------|-----------------------------------|
| `${date:now:format}`            | Current timestamp          | `${date:now:2006-01-02}`          |
| `${date:command+offset:format}` | Date with arithmetic       | `${date:now+24h:2006-01-02}`      |
| `${date:header.name:format}`    | Date from header           | `${date:header.birthDate:2006}`   |
| `${date:property.name:format}`  | Date from property         | `${date:property.expiry:RFC3339}` |
| `${date:file:format}`           | Last modified date of file | `${date:file:2006-01-02}`         |
| `${random(max)}`                | Random number              | `${random(100)}`                  |
| `${uuid}`                       | UUID generation            | `${uuid}`                         |

There is no `${env:...}` function. Components resolve environment variables through
`gocamel.GetConfigValue` (exact-name and scheme-prefixed lookups) — see
[Configuration](../configuration/).

**Arithmetic Offsets:**

- `s`: Seconds (e.g., `+30s`)
- `m`: Minutes (e.g., `-5m`)
- `h`: Hours (e.g., `+12h`)
- `d`: Days (e.g., `-7d`)

## JSONPath Language

GoCamel includes built-in support for JSONPath queries to navigate and extract data from JSON payloads without third-party dependencies.

| Function | Description | Example |
|---|---|---|
| `${jsonpath:$.path}` | Query exchange body JSON | `${jsonpath:$.user.name}` |
| `${jsonpath:$.store.book[0].title}` | Array index | `${jsonpath:$.store.book[0].title}` |
| `${jsonpath:$.store.book[*].author}` | Array wildcard | `${jsonpath:$.store.book[*].author}` |
| `${jsonpath:$..price}` | Recursive descent search | `${jsonpath:$..price}` |
| `${jsonpath:header.name:$.path}` | Query specific header JSON | `${jsonpath:header.Payload:$.id}` |

```go
builder.From("direct:orders").
    Choice().
        When("${jsonpath:$.order.total > 1000}").
            To("direct:high-value").
        Otherwise().
            To("direct:standard").
    EndChoice()
```

JSONPath supports quote-aware bracket selectors, negative slices, and `$..[...]` / `$..*` recursive descent, while guarding against cycles and combinatorial DoS (max depth `1000`, max results `100_000`, max node visits `1_000_000`).

## XPath Language

`${xpath:...}` evaluates an XPath 1.0 expression against the XML body (stdlib-only engine, see [EIP](../eip/#xpath-and-xml-schema)).
An unquoted expression ends at the first space outside brackets and parentheses, so comparisons can follow it inside the
same `${...}`; quote the expression (`'...'` or `"..."`) to use spaces inside it.

| Function | Description | Example |
|---|---|---|
| `${xpath:/path}` | Query the XML body | `${xpath:/order/customer}` |
| `${xpath:'expr with spaces'}` | Quoted expression | `${xpath:'count(//item[@qty > 1])'}` |
| `${xpath:header.name:/path}` | Query the XML held in a header | `${xpath:header.Payload:/order/@id}` |

```go
builder.From("direct:orders").
    Choice().
        When("${xpath:/order/total > 1000}").
            To("direct:high-value").
        Otherwise().
            To("direct:standard").
    EndChoice()
```

A node-set returns the string-value of its node (one node), a `[]string` (several) or `nil` (none); numbers are
`float64`. Variables (`$name`) resolve to headers, then exchange properties. Use `gocamel.XPath(...)` with
`XPathNamespace(prefix, uri)` for namespaced documents.

---

## File Language

The File Language is an extension of the Simple Language dedicated to file-related operations. It provides functions to
extract parts of the filename, path, size, etc.

| Function                 | Description                                               | Example                               |
|--------------------------|-----------------------------------------------------------|---------------------------------------|
| `${file:name}`           | The name of the file (including path)                     | `data/reports/monthly.json`           |
| `${file:name.noext}`     | The name of the file but without the extension            | `data/reports/monthly`                |
| `${file:name.ext}`       | The file extension                                        | `json`                                |
| `${file:ext}`            | Alias for `${file:name.ext}`                              | `json`                                |
| `${file:onlyname}`       | The name of the file (without path)                       | `monthly.json`                        |
| `${file:onlyname.noext}` | The name of the file (without path) and without extension | `monthly`                             |
| `${file:path}`           | The full path of the file                                 | `/abs/path/data/reports/monthly.json` |
| `${file:size}`           | The length (size) of the file                             | `1234`                                |
| `${file:modified}`       | The last modified date of the file (RFC3339 format)       | `2023-05-10T10:00:00Z`                |

## Comparison Operators

| Operator | Description      | Example                  |
|----------|------------------|--------------------------|
| `==`     | Equal            | `${body} == 'active'`    |
| `!=`     | Not equal        | `${body} != 'inactive'`  |
| `>`      | Greater than     | `${header.count} > 10`   |
| `>=`     | Greater or equal | `${header.count} >= 10`  |
| `<`      | Less than        | `${header.count} < 100`  |
| `<=`     | Less or equal    | `${header.count} <= 100` |
| `&&`, `and` | Logical AND   | `a > 5 && b == 'x'`      |
| `||`, `or`  | Logical OR    | `a > 5 || b == 'y'`      |
| `!`, `not`  | Logical NOT   | `${!header.disabled}`    |

In predicates (Filter, Choice `When`, Validate), operators can sit inside a placeholder (`${header.count > 10}`) or,
as in Apache Camel, between placeholders (`${header.count} > 10`, `${header.a} == ${header.b}`, `not ${header.a}`, `${header.a} and ${header.b}`). Both forms compare
typed values. A placeholder inside a quoted literal (`${header.a} == '${header.b}'`) is rejected at build time:
compare the placeholders directly.

Simple Language uses a recursive-descent parser with a quote-aware `${...}` scanner. Comparisons use exact numeric/type semantics (no string-to-float type juggling on `==`/`!=`), and `file:size` / `file:length` preserve `int64` precision.

A `[]byte` value is rendered and compared as text, and a number decoded from JSON without scientific notation: `12345678`, not `1.2345678e+07`. JSON integers beyond 2^53 are decoded as `json.Number`, so that long identifiers keep their exact value.

## Null-safe Navigation

```go
${body?.field?.subfield}       // Safe access
```

## Bracket Notation

```go
${body['key']}                 // Map access
${body[0]}                     // Array index
${body['user']['name']}        // Nested access
```

## Usage Examples

### In Choice EIP

```go
builder.From("direct:input").
    Choice().
        When("${header.priority} == 'high'").
            To("direct:urgent").
        When("${header.count} > 100").
            To("direct:large-batch").
        Otherwise().
            To("direct:normal").
    EndChoice()
```

### In Headers and Body

```go
builder.From("direct:start").
    SimpleSetHeader("X-Request-ID", "${uuid}").
    SimpleSetBody("Processed at ${date:now} for user ${header.username}").
    To("direct:output")
```

### In Logging

```go
builder.From("direct:start").
    LogSimple("Processing order ${header.orderId} with value ${body?.total}")
```

### In ToD (Dynamic URI)

```go
builder.From("direct:start").
    SetHeader("filename", "report.txt").
    ToD("file://output/${header.filename}")
```

## Complex Expressions

### Null-safe Chain

```go
"User name: ${body?.user?.profile?.name}"
```

### Combined Conditions

```go
builder.From("direct:start").
    Choice().
        When("${header.type} == 'A' && ${body.status} == 'active'").
            To("direct:processA").
        When("${header.priority} > 5 || ${random(10)} > 7").
            To("direct:random-priority").
    EndChoice()
```

## Date Formatting

```go
${date:now:yyyy-MM-dd HH:mm:ss}
${date:now:ISO8601}
```

## Complete Reference

### String Functions

Chained on any expression (`${body.trim().uppercase()}`); indexing and padding functions (`substring`, `capitalize`, `padstart`, `padend`) operate on UTF-8 runes:

```go
${body.uppercase()}        // or ${body.upper()}
${body.lowercase()}        // or ${body.lower()}
${header.name.trim()}
${body.substring(0, 5)}
${body.size()}             // or ${body.length()}: byte length of string, or element count of slice, array or map
```

### Math Functions

Mathematical operations using the `math(...)` function. Supports basic operators (+, -, *, /, %) and parentheses.

| Function                   | Description        | Example |
|----------------------------|--------------------|---------|
| `${math(body * 2)}`        | Multiply body by 2 | `20`    |
| `${math(header.val + 10)}` | Add 10 to header   | `15`    |
| `${math((body + 2) * 3)}`  | Complex expression | `36`    |

### Numeric Functions

Numeric utilities for rounding and transformations. Can be used standalone or inside `math()`.

| Function                                    | Description              | Example                |
|---------------------------------------------|--------------------------|------------------------|
| `${round(val)}`                             | Round to nearest integer | `${round(5.6)}` -> `6` |
| `${floor(val)}`                             | Round down               | `${floor(5.6)}` -> `5` |
| `${ceil(val)}`                              | Round up                 | `${ceil(5.1)}` -> `6`  |
| `${abs(val)}`                               | Absolute value           | `${abs(-10)}` -> `10`  |
| `${sqrt(val)}`                              | Square root              | `${sqrt(16)}` -> `4`   |
| `${sin(val)}`, `${cos(val)}`, `${tan(val)}` | Trigonometric functions  | `${sin(0)}` -> `0`     |

---

## Base64 Functions

Encoding and decoding of data using Base64.

| Function                  | Description               | Example                        |
|---------------------------|---------------------------|--------------------------------|
| `${base64:encode:target}` | Encode target to Base64   | `${base64:encode:body}`        |
| `${base64:decode:target}` | Decode target from Base64 | `${base64:decode:header.auth}` |

---

## Input Size Limit

`gocamel.MaxSimpleInputBytes` is a package-level variable (default **1 MiB**)
that bounds the cost of the dozens of compiled regex patterns the Simple
Language uses. It guards against ReDoS-style denial of service from
attacker-controlled bodies or headers:

- `ParseSimpleTemplate` rejects expressions larger than the limit and returns
  an error.
- `gocamel.Interpolate` returns the input unchanged when it exceeds the
  limit, with a `WARN` log.

If your routes legitimately interpolate large templates, raise the value
deliberately at startup:

```go
import "github.com/tranchida/gocamel"

func init() {
    gocamel.MaxSimpleInputBytes = 8 << 20 // 8 MiB
}
```
