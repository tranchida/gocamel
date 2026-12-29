package yamldsl

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tranchida/gocamel"
)

func TestLoad_CircuitBreakerWithFallback(t *testing.T) {
	ctx := newContext(t)
	var fail atomic.Bool
	fail.Store(true)
	ctx.GetComponentRegistry().Bind("flaky", gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		if fail.Load() {
			return errors.New("upstream down")
		}
		ex.GetIn().SetBody("ok-upstream")
		return nil
	}))

	load(t, ctx, `
- route:
    id: cb-route
    from:
      uri: direct:cb
      steps:
        - circuitBreaker:
            failureThreshold: 2
            successThreshold: 1
            openTimeout: 60ms
            steps:
              - process:
                  ref: flaky
            onFallback:
              steps:
                - setBody:
                    constant: "fallback-body"
        - to: mock:cb-out
`)

	// First two failures open the circuit and divert to fallback.
	for i := 0; i < 3; i++ {
		_, err := send(t, ctx, "direct:cb", "req", nil)
		require.NoError(t, err)
	}
	out := mock(t, ctx, "cb-out")
	require.Equal(t, 3, out.MessageCount())
	assert.Equal(t, "fallback-body", out.Body(0))
	assert.Equal(t, "fallback-body", out.Body(2))

	// Wait for openTimeout -> half-open probe succeeds and closes circuit.
	fail.Store(false)
	time.Sleep(80 * time.Millisecond)

	_, err := send(t, ctx, "direct:cb", "req", nil)
	require.NoError(t, err)
	require.Equal(t, 4, out.MessageCount())
	assert.Equal(t, "ok-upstream", out.Body(3))
}

func TestLoad_ClaimCheckPushGetPopDiscard(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: cc-route
    from:
      uri: direct:cc
      steps:
        - claimCheck:
            operation: Push
            key: "doc-${header.id}"
        - setBody:
            constant: "temporary-body"
        - claimCheck:
            operation: Get
            key: "doc-${header.id}"
        - to: mock:after-get
        - setBody:
            constant: "wiped-again"
        - claimCheck:
            operation: Pop
            key: "doc-${header.id}"
        - to: mock:after-pop
- route:
    id: cc-discard
    from:
      uri: direct:cc-discard
      steps:
        - claimCheck:
            operation: Push
        - claimCheck:
            operation: Discard
        - claimCheck:
            operation: Get
`)

	_, err := send(t, ctx, "direct:cc", "original-secret-payload", map[string]any{"id": "42"})
	require.NoError(t, err)
	assert.Equal(t, "original-secret-payload", mock(t, ctx, "after-get").Body(0))
	assert.Equal(t, "original-secret-payload", mock(t, ctx, "after-pop").Body(0))

	// After Discard, Get must fail with "data not found".
	_, err = send(t, ctx, "direct:cc-discard", "temp", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "data not found")
}

type alwaysSecondLB struct{}

func (alwaysSecondLB) Select(procs []gocamel.Processor) gocamel.Processor {
	if len(procs) > 1 {
		return procs[1]
	}
	return procs[0]
}

func TestLoad_LoadBalanceRoundRobinRandomAndCustom(t *testing.T) {
	ctx := newContext(t)
	ctx.GetComponentRegistry().Bind("secondOnly", alwaysSecondLB{})

	load(t, ctx, `
- route:
    id: lb-rr
    from:
      uri: direct:rr
      steps:
        - loadBalance:
            roundRobin: {}
            steps:
              - to: mock:rr1
              - to: mock:rr2
- route:
    id: lb-rand
    from:
      uri: direct:rand
      steps:
        - loadBalance:
            random: {}
            steps:
              - to: mock:rand1
              - to: mock:rand2
- route:
    id: lb-custom
    from:
      uri: direct:custom
      steps:
        - loadBalance:
            custom: secondOnly
            steps:
              - to: mock:c1
              - to: mock:c2
`)

	for i := 0; i < 4; i++ {
		_, err := send(t, ctx, "direct:rr", "m", nil)
		require.NoError(t, err)
	}
	assert.Equal(t, 2, mock(t, ctx, "rr1").MessageCount())
	assert.Equal(t, 2, mock(t, ctx, "rr2").MessageCount())

	for i := 0; i < 5; i++ {
		_, err := send(t, ctx, "direct:rand", "m", nil)
		require.NoError(t, err)
	}
	assert.Equal(t, 5, mock(t, ctx, "rand1").MessageCount()+mock(t, ctx, "rand2").MessageCount())

	for i := 0; i < 3; i++ {
		_, err := send(t, ctx, "direct:custom", "m", nil)
		require.NoError(t, err)
	}
	assert.Equal(t, 0, mock(t, ctx, "c1").MessageCount())
	assert.Equal(t, 3, mock(t, ctx, "c2").MessageCount())
}

func TestLoad_Resequence(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: reseq-route
    from:
      uri: direct:reseq
      steps:
        - resequence:
            simple: "${header.seq}"
            startSequence: 1
            timeout: 200ms
            capacity: 100
            steps:
              - to: mock:ordered
`)

	// Send out of order: 3, 1, 2
	_, err := send(t, ctx, "direct:reseq", "third", map[string]any{"seq": 3})
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:reseq", "first", map[string]any{"seq": 1})
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:reseq", "second", map[string]any{"seq": 2})
	require.NoError(t, err)

	out := mock(t, ctx, "ordered")
	require.Eventually(t, func() bool {
		return out.MessageCount() == 3
	}, 2*time.Second, 15*time.Millisecond)

	assert.Equal(t, "first", out.Body(0))
	assert.Equal(t, "second", out.Body(1))
	assert.Equal(t, "third", out.Body(2))
}

func TestLoad_SagaSuccessAndCompensation(t *testing.T) {
	ctx := newContext(t)
	var failPayment atomic.Bool
	ctx.GetComponentRegistry().Bind("payment", gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		if failPayment.Load() {
			return errors.New("card declined")
		}
		return nil
	}))

	load(t, ctx, `
- route:
    id: saga-main
    from:
      uri: direct:order
      steps:
        - saga:
            timeout: 2s
            recoverIncomplete: false
            actions:
              - action: direct:reserve
                compensation: mock:release
              - action: direct:charge
                compensation: mock:refund
        - to: mock:saga-done
- from:
    uri: direct:reserve
    steps:
      - to: mock:reserved
- from:
    uri: direct:charge
    steps:
      - process:
          ref: payment
      - to: mock:charged
`)

	// Happy path
	_, err := send(t, ctx, "direct:order", "order-1", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "reserved").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "charged").MessageCount())
	assert.Equal(t, 0, mock(t, ctx, "release").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "saga-done").MessageCount())

	// Payment failure -> reserve is compensated
	failPayment.Store(true)
	_, err = send(t, ctx, "direct:order", "order-2", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "card declined")
	assert.Equal(t, 2, mock(t, ctx, "reserved").MessageCount())
	assert.Equal(t, 1, mock(t, ctx, "release").MessageCount())
	assert.Equal(t, 0, mock(t, ctx, "refund").MessageCount())
}

func TestLoad_RouteOnExceptionRedeliveryHandledAndContinued(t *testing.T) {
	ctx := newContext(t)
	var attempts atomic.Int32
	ctx.GetComponentRegistry().Bind("flakyOp", gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		attempts.Add(1)
		return errors.New("upstream timeout occurred")
	}))

	load(t, ctx, `
- route:
    id: oe-handled
    onException:
      - exception:
          - "timeout"
        maximumRedeliveries: 2
        redeliveryDelay: 10ms
        backOffMultiplier: 1
        handled: true
        steps:
          - setBody:
              constant: "handled-ok"
          - to: mock:oe-recovered
    from:
      uri: direct:oe-handled
      steps:
        - process:
            ref: flakyOp
        - to: mock:oe-after
- route:
    id: oe-continued
    onException:
      - exception: "timeout"
        continued: true
        steps:
          - setBody:
              constant: "continued-body"
    from:
      uri: direct:oe-continued
      steps:
        - process:
            ref: flakyOp
        - to: mock:oe-cont-after
`)

	_, err := send(t, ctx, "direct:oe-handled", "in", nil)
	require.NoError(t, err)
	// 1 initial attempt + 2 redeliveries = 3 calls
	assert.Equal(t, int32(3), attempts.Load())
	assert.Equal(t, 1, mock(t, ctx, "oe-recovered").MessageCount())
	assert.Equal(t, "handled-ok", mock(t, ctx, "oe-recovered").Body(0))
	assert.Equal(t, 0, mock(t, ctx, "oe-after").MessageCount())

	_, err = send(t, ctx, "direct:oe-continued", "in", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, mock(t, ctx, "oe-cont-after").MessageCount())
	assert.Equal(t, "continued-body", mock(t, ctx, "oe-cont-after").Body(0))
}

func TestLoad_SplitXPathAndRSSDataFormat(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: split-xpath
    from:
      uri: direct:xml
      steps:
        - split:
            xpath: "/orders/order"
            steps:
              - to: mock:order
- route:
    id: rss-roundtrip
    from:
      uri: direct:rss
      steps:
        - unmarshal:
            rss: {}
        - marshal:
            rss: {}
        - to: mock:rss-out
`)

	xmlDoc := `<orders><order id="1">A</order><order id="2">B</order></orders>`
	_, err := send(t, ctx, "direct:xml", xmlDoc, nil)
	require.NoError(t, err)
	out := mock(t, ctx, "order")
	require.Equal(t, 2, out.MessageCount())
	assert.Contains(t, out.Body(0).(string), `id="1"`)
	assert.Contains(t, out.Body(1).(string), `id="2"`)

	rssDoc := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>GoCamel News</title>
    <item><title>YAML EIPs</title></item>
  </channel>
</rss>`
	_, err = send(t, ctx, "direct:rss", rssDoc, nil)
	require.NoError(t, err)
	rssOut := mock(t, ctx, "rss-out")
	require.Equal(t, 1, rssOut.MessageCount())
	assert.Contains(t, rssOut.Body(0).(string), "<title>GoCamel News</title>")
	assert.Contains(t, rssOut.Body(0).(string), "<title>YAML EIPs</title>")
}

func TestParseGraph_NewEIPStepsAndValidation(t *testing.T) {
	ctx := gocamel.NewCamelContext()
	ctx.AddComponent("direct", gocamel.NewDirectComponent())
	ctx.AddComponent("mock", gocamel.NewMockComponent())

	graph, err := ParseAndValidate([]byte(`
- route:
    id: full-new-eips
    onException:
      - exception: "boom"
        handled: true
        steps:
          - to: mock:err
    from:
      uri: direct:start
      steps:
        - claimCheck:
            operation: Push
            key: "k1"
        - circuitBreaker:
            failureThreshold: "{{prop:cb.fail:3}}"
            openTimeout: "{{prop:cb.open:5s}}"
            steps:
              - loadBalance:
                  roundRobin: {}
                  steps:
                    - to: mock:b1
                    - to: mock:b2
            onFallback:
              steps:
                - to: mock:fb
        - resequence:
            simple: "${header.seq}"
            startSequence: 1
            timeout: 1s
            steps:
              - to: mock:seq
        - saga:
            timeout: 5s
            actions:
              - action: direct:a1
                compensation: direct:c1
        - split:
            xpath: "/root/item"
            steps:
              - to: mock:item
        - unmarshal:
            rss: {}
`), WithValidationContext(ctx))
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)
	assert.Equal(t, []string{"cb.fail", "cb.open"}, graph.Properties)
	require.Len(t, graph.Routes[0].OnExceptions, 1)

	fg := graph.Routes[0].FlowGraph()
	assert.True(t, hasFlowEdge(fg, "full-new-eips/from", "full-new-eips/onException-0"))
	assert.True(t, hasFlowEdge(fg, "full-new-eips/step-1", "full-new-eips/step-1/onFallback"))
	assert.True(t, hasFlowEdge(fg, "full-new-eips/step-3/action-0", "full-new-eips/step-3/compensation-0"))

	// Verify SupportedSteps includes every new step.
	steps := SupportedSteps()
	for _, want := range []string{"aggregate", "circuitBreaker", "claimCheck", "loadBalance", "resequence", "saga"} {
		assert.Contains(t, steps, want)
	}
}

func TestLoad_NewEIPValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "circuitBreaker missing steps",
			yaml: `- from: { uri: direct:a, steps: [{ circuitBreaker: { failureThreshold: 2 } }] }`,
			want: `requires at least one step`,
		},
		{
			name: "claimCheck invalid operation",
			yaml: `- from: { uri: direct:a, steps: [{ claimCheck: { operation: Invalid } }] }`,
			want: `operation must be Push, Pop, Get, or Discard`,
		},
		{
			name: "loadBalance conflicting strategies",
			yaml: `- from: { uri: direct:a, steps: [{ loadBalance: { roundRobin: {}, random: {}, steps: [{ to: mock:a }] } }] }`,
			want: `declares several strategies`,
		},
		{
			name: "resequence non-simple expression",
			yaml: `- from: { uri: direct:a, steps: [{ resequence: { constant: "1", steps: [{ to: mock:a }] } }] }`,
			want: `only supports the simple language`,
		},
		{
			name: "saga missing actions",
			yaml: `- from: { uri: direct:a, steps: [{ saga: { timeout: 1s } }] }`,
			want: `requires at least one entry under "actions"`,
		},
		{
			name: "split xpath combined with tokenize",
			yaml: `- from: { uri: direct:a, steps: [{ split: { xpath: "/a", tokenize: ",", steps: [{ to: mock:a }] } }] }`,
			want: `xpath cannot be combined`,
		},
		{
			name: "split invalid xpath",
			yaml: `- from: { uri: direct:a, steps: [{ split: { xpath: "///[", steps: [{ to: mock:a }] } }] }`,
			want: `invalid xpath expression`,
		},
		{
			name: "route onException empty list",
			yaml: `- route: { onException: [], from: { uri: direct:a, steps: [] } }`,
			want: `onException must be a non-empty list`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newContext(t)
			_, err := LoadRoutesFromBytes(ctx, []byte(tc.yaml))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
