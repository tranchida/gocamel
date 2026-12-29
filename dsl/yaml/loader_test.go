package yamldsl

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tranchida/gocamel"
)

func newContext(t *testing.T) *gocamel.CamelContext {
	t.Helper()
	ctx := gocamel.NewCamelContext()
	ctx.AddComponent("direct", gocamel.NewDirectComponent())
	ctx.AddComponent("mock", gocamel.NewMockComponent())
	return ctx
}

func load(t *testing.T, ctx *gocamel.CamelContext, src string) []*gocamel.Route {
	t.Helper()
	routes, err := LoadRoutesFromBytes(ctx, []byte(src))
	require.NoError(t, err)
	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })
	return routes
}

func send(t *testing.T, ctx *gocamel.CamelContext, uri string, body any, headers map[string]any) (*gocamel.Exchange, error) {
	t.Helper()
	ep, err := ctx.CreateEndpoint(uri)
	require.NoError(t, err)
	prod, err := ep.CreateProducer()
	require.NoError(t, err)
	require.NoError(t, prod.Start(context.Background()))
	defer func() { _ = prod.Stop() }()
	ex := gocamel.NewExchange(context.Background())
	ex.In.SetBody(body)
	for k, v := range headers {
		ex.In.SetHeader(k, v)
	}
	return ex, prod.Send(ex)
}

func mock(t *testing.T, ctx *gocamel.CamelContext, name string) *gocamel.MockEndpoint {
	t.Helper()
	m, err := ctx.GetMockEndpoint(name)
	require.NoError(t, err)
	return m
}

func bodies(m *gocamel.MockEndpoint) []any {
	out := make([]any, m.MessageCount())
	for i := range out {
		out[i] = m.Body(i)
	}
	return out
}

func TestLoad_RouteAndShorthand(t *testing.T) {
	ctx := newContext(t)
	routes := load(t, ctx, `
- route:
    id: greet
    description: Greets the caller
    from:
      uri: direct:greet
      steps:
        - setBody:
            simple: "Hello ${body}"
        - setHeader:
            name: lang
            constant: en
        - to: mock:out
- from:
    uri: direct:short
    steps:
      - setBody:
          constant: short
      - to:
          uri: mock:short
`)
	require.Len(t, routes, 2)
	assert.Equal(t, "greet", routes[0].ID)

	_, err := send(t, ctx, "direct:greet", "World", nil)
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:short", "x", nil)
	require.NoError(t, err)

	out := mock(t, ctx, "out")
	assert.Equal(t, []any{"Hello World"}, bodies(out))
	lang, _ := out.Header(0, "lang")
	assert.Equal(t, "en", lang)
	assert.Equal(t, []any{"short"}, bodies(mock(t, ctx, "short")))
}

func TestLoad_ExpressionForms(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - setHeader:
          name: h1
          simple:
            expression: "${body}-1"
      - setHeader:
          name: h2
          expression:
            simple: "${body}-2"
      - setHeader:
          name: h3
          expression:
            constant:
              expression: three
      - setProperty:
          name: p
          simple: "${header.h1}"
      - setBody:
          simple: "${exchangeProperty.p}|${header.h2}|${header.h3}"
      - to: mock:out
`)
	_, err := send(t, ctx, "direct:a", "x", nil)
	require.NoError(t, err)
	assert.Equal(t, []any{"x-1|x-2|three"}, bodies(mock(t, ctx, "out")))
}

func TestLoad_FilterWithStepsContinuesRoute(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - filter:
          simple: "${header.type == 'order'}"
          steps:
            - to: mock:orders
      - to: mock:all
`)
	for _, typ := range []string{"order", "other", "order"} {
		_, err := send(t, ctx, "direct:a", typ, map[string]any{"type": typ})
		require.NoError(t, err)
	}
	assert.Equal(t, 2, mock(t, ctx, "orders").MessageCount())
	assert.Equal(t, 3, mock(t, ctx, "all").MessageCount())
}

func TestLoad_FilterWithoutStepsStopsRoute(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - filter:
          simple: "${header.type == 'order'}"
      - to: mock:out
`)
	for _, typ := range []string{"order", "other"} {
		_, _ = send(t, ctx, "direct:a", typ, map[string]any{"type": typ})
	}
	assert.Equal(t, []any{"order"}, bodies(mock(t, ctx, "out")))
}

func TestLoad_Choice(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - choice:
          when:
            - simple: "${body == 'a'}"
              steps:
                - to: mock:a
            - simple: "${body == 'b'}"
              steps:
                - setBody:
                    constant: B
                - to: mock:b
          otherwise:
            steps:
              - to: mock:other
      - to: mock:all
`)
	for _, body := range []string{"a", "b", "c"} {
		_, err := send(t, ctx, "direct:a", body, nil)
		require.NoError(t, err)
	}
	assert.Equal(t, []any{"a"}, bodies(mock(t, ctx, "a")))
	assert.Equal(t, []any{"B"}, bodies(mock(t, ctx, "b")))
	assert.Equal(t, []any{"c"}, bodies(mock(t, ctx, "other")))
	assert.Equal(t, 3, mock(t, ctx, "all").MessageCount())
}

func TestLoad_NestedChoiceInsideSplit(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - split:
          tokenize: ","
          steps:
            - choice:
                when:
                  - simple: "${body startsWith 'x'}"
                    steps:
                      - to: mock:x
                otherwise:
                  steps:
                    - to: mock:rest
`)
	_, err := send(t, ctx, "direct:a", "x1,y1,x2", nil)
	require.NoError(t, err)
	assert.Equal(t, []any{"x1", "x2"}, bodies(mock(t, ctx, "x")))
	assert.Equal(t, []any{"y1"}, bodies(mock(t, ctx, "rest")))
}

func TestLoad_SplitSimpleExpression(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - split:
          simple: "${header.items}"
          tokenize:
            token: ";"
          steps:
            - to: mock:part
`)
	_, err := send(t, ctx, "direct:a", "ignored", map[string]any{"items": "a;b;c"})
	require.NoError(t, err)
	assert.Equal(t, []any{"a", "b", "c"}, bodies(mock(t, ctx, "part")))
}

// A []byte body, what every file or network consumer produces, was split into
// nothing: the message was lost without an error.
func TestLoad_SplitBodyTypes(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:tokenize
    steps:
      - split:
          tokenize: ","
          steps:
            - to: mock:part
- from:
    uri: direct:simple
    steps:
      - split:
          simple: "${body}"
          steps:
            - to: mock:item
`)
	part := mock(t, ctx, "part")
	for _, body := range []any{[]byte("a,b"), "a,b", strings.NewReader("a,b")} {
		part.Reset()
		_, err := send(t, ctx, "direct:tokenize", body, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{"a", "b"}, bodies(part), "%T", body)
	}
	part.Reset()
	for _, body := range []any{"", nil} {
		_, err := send(t, ctx, "direct:tokenize", body, nil)
		require.NoError(t, err)
	}
	_, err := send(t, ctx, "direct:tokenize", map[string]any{"a": 1}, nil)
	assert.ErrorContains(t, err, "unsupported body type")
	assert.Zero(t, part.MessageCount())

	_, err = send(t, ctx, "direct:simple", []any{1, "two"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []any{1, "two"}, bodies(mock(t, ctx, "item")), "the elements of a list keep their type")
}

func TestLoad_Aliases(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps: &shared
      - to: mock:shared
- from:
    uri: direct:b
    steps: *shared
`)
	_, err := send(t, ctx, "direct:b", "x", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "shared").MessageCount())
}

// These documents ended the process with a stack overflow or filled the memory.
func TestLoad_RejectsRecursiveAliases(t *testing.T) {
	bomb := "- from:\n    uri: direct:a\n    steps: &l0\n      - to: mock:x\n"
	for i := 1; i < 12; i++ {
		alias := fmt.Sprintf("*l%d", i-1)
		bomb += fmt.Sprintf("- from:\n    uri: direct:a%d\n    steps: &l%d\n", i, i) +
			strings.Repeat("      - pipeline: {steps: "+alias+"}\n", 10)
	}
	for name, tc := range map[string]struct{ src, want string }{
		"steps":    {"- from:\n    uri: direct:a\n    steps: &s\n      - filter:\n          simple: \"${body}\"\n          steps: *s", "line 6, column 18: alias *s refers to a node that contains it"},
		"itself":   {"- &a [*a]", "alias *a refers to"},
		"expanded": {bomb, "too large"},
	} {
		ctx := gocamel.NewCamelContext()
		_, err := LoadRoutes(ctx, strings.NewReader(tc.src))
		assert.ErrorContains(t, err, tc.want, name)
		assert.Empty(t, ctx.GetRoutes(), name)
	}
}

func TestLoad_LoopConstantAndSimple(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:const
    steps:
      - loop:
          constant: 3
          steps:
            - to: mock:c
- from:
    uri: direct:simple
    steps:
      - loop:
          simple: "${header.n}"
          steps:
            - to: mock:s
`)
	_, err := send(t, ctx, "direct:const", "x", nil)
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:simple", "x", map[string]any{"n": 2})
	require.NoError(t, err)
	assert.Equal(t, 3, mock(t, ctx, "c").MessageCount())
	assert.Equal(t, 2, mock(t, ctx, "s").MessageCount())
}

func TestLoad_MulticastAndPipeline(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - multicast:
          parallelProcessing: true
          steps:
            - to: mock:m1
            - pipeline:
                steps:
                  - setBody:
                      simple: "${body}!"
                  - to: mock:m2
`)
	_, err := send(t, ctx, "direct:a", "hi", nil)
	require.NoError(t, err)
	assert.Equal(t, []any{"hi"}, bodies(mock(t, ctx, "m1")))
	assert.Equal(t, []any{"hi!"}, bodies(mock(t, ctx, "m2")))
}

type failingProcessor struct{}

func (failingProcessor) Process(*gocamel.Exchange) error { return errors.New("boom: invalid order") }

func TestLoad_DoTryCatchFinally(t *testing.T) {
	ctx := newContext(t)
	ctx.GetComponentRegistry().Bind("fail", failingProcessor{})
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - doTry:
          steps:
            - process:
                ref: fail
            - to: mock:never
          doCatch:
            - exception: [ "timeout" ]
              steps:
                - to: mock:timeout
            - exception: "invalid order"
              steps:
                - setBody:
                    simple: "caught"
                - to: mock:caught
          doFinally:
            steps:
              - to: mock:finally
      - to: mock:after
`)
	_, err := send(t, ctx, "direct:a", "x", nil)
	require.NoError(t, err)
	assert.Equal(t, 0, mock(t, ctx, "never").MessageCount())
	assert.Equal(t, 0, mock(t, ctx, "timeout").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "caught").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "finally").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "after").MessageCount())
}

func TestLoad_DataFormatsAndHeaders(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - unmarshal:
          json: {}
      - setBody:
          simple: "${body['name']}"
      - removeHeader: secret
      - removeHeaders:
          pattern: "tmp*"
          excludePattern: tmpKeep
      - log: "name=${body}"
      - to: mock:out
`)
	_, err := send(t, ctx, "direct:a", `{"name":"gopher"}`, map[string]any{
		"secret": "s", "tmpA": 1, "tmpKeep": 2,
	})
	require.NoError(t, err)
	out := mock(t, ctx, "out")
	require.Equal(t, 1, out.MessageCount())
	assert.Equal(t, "gopher", out.Body(0))
	_, hasSecret := out.Header(0, "secret")
	_, hasTmpA := out.Header(0, "tmpA")
	_, hasTmpKeep := out.Header(0, "tmpKeep")
	assert.False(t, hasSecret)
	assert.False(t, hasTmpA)
	assert.True(t, hasTmpKeep)
}

func TestLoad_IdempotentConsumerAndSampling(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - idempotentConsumer:
          simple: "${header.id}"
      - to: mock:unique
- from:
    uri: direct:b
    steps:
      - sample:
          messageFrequency: 2
      - to: mock:sampled
`)
	for _, id := range []string{"1", "2", "1"} {
		_, _ = send(t, ctx, "direct:a", id, map[string]any{"id": id})
	}
	for i := 0; i < 4; i++ {
		_, _ = send(t, ctx, "direct:b", i, nil)
	}
	assert.Equal(t, 2, mock(t, ctx, "unique").MessageCount())
	assert.Equal(t, 2, mock(t, ctx, "sampled").MessageCount())
}

func TestLoad_RecipientListRoutingSlipAndToD(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:rl
    steps:
      - recipientList:
          constant: "mock:r1,mock:r2"
- from:
    uri: direct:slip
    steps:
      - routingSlip:
          simple: "${header.slip}"
- from:
    uri: direct:dyn
    steps:
      - toD: "mock:${header.target}"
`)
	_, err := send(t, ctx, "direct:rl", "x", nil)
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:slip", "y", map[string]any{"slip": "mock:s1,mock:s2"})
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:dyn", "z", map[string]any{"target": "d1"})
	require.NoError(t, err)
	for _, name := range []string{"r1", "r2", "s1", "s2", "d1"} {
		assert.Equal(t, 1, mock(t, ctx, name).MessageCount(), name)
	}
}

func TestLoad_ValidateAndStop(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - validate:
          simple: "${body != ''}"
      - to: mock:valid
- from:
    uri: direct:b
    steps:
      - stop: {}
      - to: mock:never
`)
	_, err := send(t, ctx, "direct:a", "", nil)
	assert.ErrorIs(t, err, gocamel.ErrValidationFailed)
	_, err = send(t, ctx, "direct:a", "ok", nil)
	require.NoError(t, err)
	_, _ = send(t, ctx, "direct:b", "x", nil)
	assert.Equal(t, 1, mock(t, ctx, "valid").MessageCount())
	assert.Equal(t, 0, mock(t, ctx, "never").MessageCount())
}

func TestLoad_DeadLetterChannel(t *testing.T) {
	ctx := newContext(t)
	var calls atomic.Int32
	ctx.GetComponentRegistry().Bind("flaky", gocamel.ProcessorFunc(func(*gocamel.Exchange) error {
		calls.Add(1)
		return errors.New("downstream unavailable")
	}))
	load(t, ctx, `
- route:
    errorHandler:
      deadLetterChannel:
        deadLetterUri: mock:dlq
        handled: true
        redeliveryPolicy:
          maximumRedeliveries: 2
          redeliveryDelay: 1ms
    from:
      uri: direct:a
      steps:
        - process:
            ref: flaky
`)
	_, _ = send(t, ctx, "direct:a", "x", nil)
	assert.Equal(t, 1, mock(t, ctx, "dlq").MessageCount())
	assert.Equal(t, int32(3), calls.Load())
}

func TestLoad_DelayThrottleWireTap(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - delay: 1
      - delay:
          constant: 1ms
      - delay:
          simple: "${header.wait}"
      - throttle:
          constant: 100
          timePeriodMillis: 1000
      - wireTap: mock:tap
      - to: mock:out
`)
	_, err := send(t, ctx, "direct:a", "x", map[string]any{"wait": "2ms"})
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "out").MessageCount())
	assert.Eventually(t, func() bool { return mock(t, ctx, "tap").MessageCount() == 1 }, time.Second, 5*time.Millisecond)
}

func TestLoad_FromParameters(t *testing.T) {
	ctx := newContext(t)
	ctx.AddComponent("timer", gocamel.NewTimerComponent())
	load(t, ctx, `
- from:
    uri: timer:tick
    parameters:
      period: 10
      repeatCount: 2
    steps:
      - to: mock:ticks
`)
	assert.Eventually(t, func() bool { return mock(t, ctx, "ticks").MessageCount() == 2 }, 2*time.Second, 5*time.Millisecond)
}

func TestLoad_MultipleDocumentsAndFile(t *testing.T) {
	ctx := newContext(t)
	routes, err := LoadRoutesFromFile(ctx, filepath.Join("testdata", "routes.yaml"))
	require.NoError(t, err)
	assert.Len(t, routes, 2)
}

func TestLoad_Errors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"not a list", "route: {}", "line 1, column 1: a route file must be a list"},
		{"empty", "", "no route defined"},
		{"unknown entry", "- foo: {}", `unknown route entry "foo"`},
		{"beans unsupported", "- beans: []", `"beans" is not supported`},
		{"missing from", "- route:\n    id: x", `route requires a "from"`},
		{"scalar from", "- from: direct:a", `from must be a mapping`},
		{"unknown step", "- from:\n    uri: direct:a\n    steps:\n      - bogus: x", `line 4, column 9: unknown step "bogus"`},
		{"unknown key", "- from:\n    uri: direct:a\n    steps:\n      - setBody:\n          simple: x\n          foo: y", `line 6, column 11: unknown key "foo" in setBody`},
		{"two expressions", "- from:\n    uri: direct:a\n    steps:\n      - setBody:\n          simple: x\n          constant: y", `several expressions`},
		{"no expression", "- from:\n    uri: direct:a\n    steps:\n      - setBody: {}", `setBody requires an expression`},
		{"bad simple", "- from:\n    uri: direct:a\n    steps:\n      - setBody:\n          simple: \"${unclosed\"", `line 5, column 19: setBody: invalid simple expression`},
		{"missing header name", "- from:\n    uri: direct:a\n    steps:\n      - setHeader:\n          constant: x", `setHeader requires a non-empty "name"`},
		{"constant filter", "- from:\n    uri: direct:a\n    steps:\n      - filter:\n          constant: \"true\"", `filter only supports the simple language`},
		{"empty choice", "- from:\n    uri: direct:a\n    steps:\n      - choice: {}", `non-empty "when"`},
		{"split without expression", "- from:\n    uri: direct:a\n    steps:\n      - split:\n          steps: []", `split requires`},
		{"bad loop", "- from:\n    uri: direct:a\n    steps:\n      - loop:\n          constant: many", `loop constant must be a non-negative integer`},
		{"bad delay", "- from:\n    uri: direct:a\n    steps:\n      - delay: soon", `delay must be milliseconds or a Go duration`},
		{"bad bool", "- from:\n    uri: direct:a\n    steps:\n      - multicast:\n          parallelProcessing: maybe", `"parallelProcessing" must be a boolean`},
		{"missing bean", "- from:\n    uri: direct:a\n    steps:\n      - split:\n          tokenize: \",\"\n          aggregationStrategy: nope", `aggregationStrategy "nope" not found`},
		{"two data formats", "- from:\n    uri: direct:a\n    steps:\n      - marshal:\n          json: {}\n          xml: {}", `exactly one data format`},
		{"duplicate key", "- from:\n    uri: direct:a\n    uri: direct:b", `duplicate key "uri"`},
		{"invalid yaml", "- from: [", `invalid YAML`},
		{"unknown component", "- from:\n    uri: nope:a\n    steps: []", `invalid route "nope:a"`},
		{"nested error line", "- from:\n    uri: direct:a\n    steps:\n      - choice:\n          when:\n            - simple: \"${body}\"\n              steps:\n                - to: {}", `line 8, column 23: to requires a non-empty "uri"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newContext(t)
			routes, err := LoadRoutesFromBytes(ctx, []byte(tc.src))
			require.Error(t, err)
			assert.Nil(t, routes)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, ctx.GetRoutes(), "no route must be left in the context")
		})
	}
}

func TestLoad_AtomicOnLaterFailure(t *testing.T) {
	ctx := newContext(t)
	_, err := LoadRoutesFromBytes(ctx, []byte(`
- from:
    uri: direct:ok
    steps:
      - to: mock:ok
- from:
    uri: direct:broken
    steps:
      - nope: {}
`))
	require.Error(t, err)
	assert.Empty(t, ctx.GetRoutes())
}

func TestLoad_SizeLimitAndNilArguments(t *testing.T) {
	_, err := LoadRoutes(nil, strings.NewReader("- from: {}"))
	assert.ErrorContains(t, err, "CamelContext must not be nil")
	_, err = LoadRoutes(gocamel.NewCamelContext(), nil)
	assert.ErrorContains(t, err, "reader must not be nil")

	big := strings.NewReader(strings.Repeat("#", MaxDocumentSize+1))
	_, err = LoadRoutes(gocamel.NewCamelContext(), big)
	assert.ErrorContains(t, err, "exceeds")
}

func TestSupportedSteps(t *testing.T) {
	steps := SupportedSteps()
	assert.Contains(t, steps, "aggregate")
	assert.Contains(t, steps, "choice")
	assert.Contains(t, steps, "to")
	assert.IsIncreasing(t, steps)
}

func TestLoad_ReadmeExample(t *testing.T) {
	ctx := newContext(t)
	_, err := LoadRoutesFromFile(ctx, filepath.Join("testdata", "orders.yaml"))
	require.NoError(t, err)
	load(t, ctx, `
- from:
    uri: direct:express
    steps:
      - to: mock:express
- from:
    uri: direct:standard
    steps:
      - to: mock:standard
`)
	_, err = send(t, ctx, "direct:orders", `{"id":"1","priority":"high"}`, nil)
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:orders", `{"id":"2","priority":"low"}`, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "express").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "standard").MessageCount())
}

type concatStrategy struct{}

func (concatStrategy) Aggregate(oldEx, newEx *gocamel.Exchange) *gocamel.Exchange {
	if oldEx == nil {
		return newEx
	}
	a, _ := oldEx.GetBodyAsString()
	b, _ := newEx.GetBodyAsString()
	oldEx.In.SetBody(a + "+" + b)
	return oldEx
}

func TestLoad_EnrichTransformAndMore(t *testing.T) {
	ctx := newContext(t)
	ctx.GetComponentRegistry().Bind("concat", concatStrategy{})
	load(t, ctx, `
- route:
    messageHistory: true
    from:
      uri: direct:a
      steps:
        - setProperty:
            name: keep
            constant: "yes"
        - removeProperty: keep
        - enrich:
            uri: direct:lookup
            aggregationStrategy: concat
        - transform:
            simple: "${body}!"
        - to:
            uri: mock:out
            parameters:
              ignored: "a b"
- from:
    uri: direct:lookup
    steps:
      - transform:
          constant: extra
- from:
    uri: direct:lines
    steps:
      - split:
          tokenize: "\n"
          parallelProcessing: true
          maxConcurrency: 2
          steps:
            - choice:
                when:
                  - simple: "${body startsWith 'ERR'}"
                    steps:
                      - to: mock:errors
                otherwise:
                  steps:
                    - to: mock:lines
`)
	ex, err := send(t, ctx, "direct:a", "base", nil)
	require.NoError(t, err)
	assert.Equal(t, []any{"base+extra!"}, bodies(mock(t, ctx, "out")))
	_, hasKeep := ex.GetProperty("keep")
	assert.False(t, hasKeep)

	_, err = send(t, ctx, "direct:lines", "ok 1\nERR 2\nok 3", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "errors").MessageCount())
	assert.Equal(t, 2, mock(t, ctx, "lines").MessageCount())
}

func TestLoad_MarshalCSVAndPollEnrich(t *testing.T) {
	ctx := newContext(t)
	ctx.AddComponent("seda", gocamel.NewSedaComponent())
	load(t, ctx, `
- from:
    uri: direct:csv
    steps:
      - unmarshal:
          csv:
            delimiter: ";"
      - marshal:
          json: {}
      - to: mock:json
- from:
    uri: direct:poll
    steps:
      - pollEnrich:
          uri: seda:inbox
          timeout: 50ms
      - to: mock:polled
`)
	_, err := send(t, ctx, "direct:csv", "a;b\nc;d\n", nil)
	require.NoError(t, err)
	out := mock(t, ctx, "json")
	require.Equal(t, 1, out.MessageCount())
	assert.JSONEq(t, `[["a","b"],["c","d"]]`, fmt.Sprint(out.Body(0)))

	_, err = send(t, ctx, "direct:poll", "x", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "polled").MessageCount())
}

func TestLoad_CamelStylePredicates(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- from:
    uri: direct:a
    steps:
      - choice:
          when:
            - simple: "${header.amount} > 100 && ${header.type} == 'order'"
              steps:
                - to: mock:big
          otherwise:
            steps:
              - to: mock:other
`)
	_, err := send(t, ctx, "direct:a", "x", map[string]any{"amount": 500, "type": "order"})
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:a", "x", map[string]any{"amount": 50, "type": "order"})
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "big").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "other").MessageCount())
}
