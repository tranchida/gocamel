package yamldsl

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tranchida/gocamel"
)

func TestLoad_Aggregate_GroupedBodyDefaultAndCompletionSize(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: agg-size
    from:
      uri: direct:in
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.orderId}"
            completionSize: 2
        - marshal:
            json: {}
        - to: mock:out
`)

	_, err := send(t, ctx, "direct:in", "item-A1", map[string]any{"orderId": "A"})
	require.NoError(t, err)
	_, err = send(t, ctx, "direct:in", "item-B1", map[string]any{"orderId": "B"})
	require.NoError(t, err)
	assert.Equal(t, 0, mock(t, ctx, "out").MessageCount())

	_, err = send(t, ctx, "direct:in", "item-A2", map[string]any{"orderId": "A"})
	require.NoError(t, err)
	out := mock(t, ctx, "out")
	require.Equal(t, 1, out.MessageCount())
	assert.JSONEq(t, `["item-A1","item-A2"]`, out.Body(0).(string))

	_, err = send(t, ctx, "direct:in", "item-B2", map[string]any{"orderId": "B"})
	require.NoError(t, err)
	require.Equal(t, 2, out.MessageCount())
	assert.JSONEq(t, `["item-B1","item-B2"]`, out.Body(1).(string))
}

func TestLoad_Aggregate_GroupedMessageAndNestedSteps(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: scan-correlate
    from:
      uri: direct:scan
      steps:
        - aggregate:
            correlationExpression: "${header.X-Scan-Key}"
            completionSize: 2
            aggregationStrategy: groupedMessage
            steps:
              - marshal:
                  json: {}
              - setHeader:
                  name: X-Scan-Status
                  constant: COMBINED
              - to: mock:combined
`)

	// Arrival order 1: XML then PDF
	_, err := send(t, ctx, "direct:scan", "<doc>A</doc>", map[string]any{
		"X-Scan-Key":  "doc-1",
		"X-Scan-Type": "xml",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, mock(t, ctx, "combined").MessageCount())

	_, err = send(t, ctx, "direct:scan", "JVBERi0x", map[string]any{
		"X-Scan-Key":  "doc-1",
		"X-Scan-Type": "pdf",
	})
	require.NoError(t, err)

	out := mock(t, ctx, "combined")
	require.Equal(t, 1, out.MessageCount())

	var items []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out.Body(0).(string)), &items))
	require.Len(t, items, 2)
	assert.Equal(t, "<doc>A</doc>", items[0]["body"])
	assert.Equal(t, "xml", items[0]["headers"].(map[string]any)["X-Scan-Type"])
	assert.Equal(t, "JVBERi0x", items[1]["body"])
	assert.Equal(t, "pdf", items[1]["headers"].(map[string]any)["X-Scan-Type"])
}

func TestLoad_Aggregate_CompletionTimeout(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: agg-timeout
    from:
      uri: direct:timeout
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.group}"
            completionSize: 5
            completionTimeout: 80ms
            aggregationStrategy: groupedBody
            steps:
              - marshal:
                  json: {}
              - to: mock:timed-out
`)

	_, err := send(t, ctx, "direct:timeout", "only-one", map[string]any{"group": "g1"})
	require.NoError(t, err)
	assert.Equal(t, 0, mock(t, ctx, "timed-out").MessageCount())

	require.Eventually(t, func() bool {
		return mock(t, ctx, "timed-out").MessageCount() == 1
	}, 2*time.Second, 20*time.Millisecond)
	assert.JSONEq(t, `["only-one"]`, mock(t, ctx, "timed-out").Body(0).(string))
}

func TestLoad_Aggregate_CompletionPredicate(t *testing.T) {
	ctx := newContext(t)
	load(t, ctx, `
- route:
    id: agg-pred
    from:
      uri: direct:pred
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.batch}"
            completionPredicate:
              simple: "${exchangeProperty.CamelAggregatorSize} >= 2"
            aggregationStrategy: stringConcat
        - to: mock:done
`)

	_, err := send(t, ctx, "direct:pred", "hello-", map[string]any{"batch": "b1"})
	require.NoError(t, err)
	assert.Equal(t, 0, mock(t, ctx, "done").MessageCount())

	_, err = send(t, ctx, "direct:pred", "world", map[string]any{"batch": "b1"})
	require.NoError(t, err)
	require.Equal(t, 1, mock(t, ctx, "done").MessageCount())
	assert.Equal(t, "hello-world", mock(t, ctx, "done").Body(0))
}

func TestLoad_Aggregate_BuiltinStrategiesCustomBeanAndRepo(t *testing.T) {
	ctx := newContext(t)
	customRepo := gocamel.NewMemoryAggregationRepository()
	ctx.GetComponentRegistry().Bind("myRepo", customRepo)
	ctx.GetComponentRegistry().Bind("concat", concatStrategy{})
	// Override built-in name via registry bean to ensure registry takes precedence.
	ctx.GetComponentRegistry().Bind("stringConcat", concatStrategy{})

	load(t, ctx, `
- route:
    id: agg-latest
    from:
      uri: direct:latest
      steps:
        - aggregate:
            correlationExpression:
              constant: "all"
            completionSize: 2
            aggregationStrategy: useLatest
        - to: mock:latest
- route:
    id: agg-original
    from:
      uri: direct:original
      steps:
        - aggregate:
            correlationExpression:
              constant: "all"
            completionSize: 2
            aggregationStrategy: useOriginal
        - to: mock:original
- route:
    id: agg-custom-override
    from:
      uri: direct:custom
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.k}"
            completionSize: 2
            aggregationStrategy: stringConcat
            aggregationRepository: myRepo
        - to: mock:custom
`)

	for _, body := range []string{"first", "second"} {
		_, err := send(t, ctx, "direct:latest", body, nil)
		require.NoError(t, err)
		_, err = send(t, ctx, "direct:original", body, nil)
		require.NoError(t, err)
		_, err = send(t, ctx, "direct:custom", body, map[string]any{"k": "k1"})
		require.NoError(t, err)
	}

	assert.Equal(t, "second", mock(t, ctx, "latest").Body(0))
	assert.Equal(t, "first", mock(t, ctx, "original").Body(0))
	// Custom bean concatStrategy joins with "+".
	assert.Equal(t, "first+second", mock(t, ctx, "custom").Body(0))
}

func TestLoad_Aggregate_ValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "missing correlationExpression",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          completionSize: 2
`,
			want: `requires a "correlationExpression"`,
		},
		{
			name: "missing completion condition",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          correlationExpression:
            simple: "${header.k}"
`,
			want: "at least one completion condition",
		},
		{
			name: "non-positive completionSize",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          correlationExpression:
            simple: "${header.k}"
          completionSize: 0
`,
			want: "completionSize must be positive",
		},
		{
			name: "non-positive completionTimeout",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          correlationExpression:
            simple: "${header.k}"
          completionTimeout: 0ms
`,
			want: "completionTimeout must be positive",
		},
		{
			name: "unknown aggregationStrategy",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          correlationExpression:
            simple: "${header.k}"
          completionSize: 2
          aggregationStrategy: unknownStrat
`,
			want: `aggregationStrategy "unknownStrat" not found`,
		},
		{
			name: "unknown aggregationRepository",
			yaml: `
- from:
    uri: direct:a
    steps:
      - aggregate:
          correlationExpression:
            simple: "${header.k}"
          completionSize: 2
          aggregationRepository: missingRepo
`,
			want: `aggregationRepository "missingRepo" not found`,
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

func TestParseGraph_Aggregate(t *testing.T) {
	ctx := gocamel.NewCamelContext()
	ctx.AddComponent("direct", gocamel.NewDirectComponent())
	ctx.AddComponent("mock", gocamel.NewMockComponent())

	// Built-in strategy ("groupedMessage") passes WithValidationContext without
	// being registered in the CamelContext registry, and supports {{prop:...}}.
	graph, err := ParseAndValidate([]byte(`
- route:
    id: agg-route
    from:
      uri: direct:in
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.key}"
            completionSize: "{{prop:agg.size:2}}"
            completionTimeout: "{{prop:agg.timeout:30s}}"
            aggregationStrategy: groupedMessage
            steps:
              - to: mock:inside
        - to: mock:after
`), WithValidationContext(ctx))
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)
	assert.Empty(t, graph.ReferencedBeans)
	assert.Equal(t, []string{"agg.size", "agg.timeout"}, graph.Properties)

	aggStep := graph.Routes[0].Steps[0]
	assert.Equal(t, "aggregate", aggStep.Kind)
	assert.Equal(t, "groupedMessage", aggStep.Ref)
	assert.Equal(t, "2", aggStep.Attributes["completionSize"])
	assert.Equal(t, "30s", aggStep.Attributes["completionTimeout"])
	require.Len(t, aggStep.Steps, 1)

	fg := graph.Routes[0].FlowGraph()
	assert.True(t, hasFlowEdge(fg, "agg-route/from", "agg-route/step-0"))
	assert.True(t, hasFlowEdge(fg, "agg-route/step-0", "agg-route/step-0/step-0"))
	assert.True(t, hasFlowEdge(fg, "agg-route/step-0/step-0", "agg-route/step-1"))
}

func hasFlowEdge(fg *FlowGraph, from, to string) bool {
	for _, e := range fg.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	return false
}
