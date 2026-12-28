package yamldsl

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAndValidate_GraphMetadataAndRedaction(t *testing.T) {
	yamlSrc := `
- route:
    id: orders-sync
    description: Sync orders from JetStream to ERP
    messageHistory: true
    errorHandler:
      deadLetterChannel:
        deadLetterUri: "nats-js:siroq.dlq.orders?servers={{prop:nats.url}}&token={{secret:nats.token}}"
        handled: true
        redeliveryPolicy:
          maximumRedeliveries: "{{prop:retry.max:3}}"
          redeliveryDelay: "{{prop:retry.delay:250ms}}"
          backOffMultiplier: 2
    from:
      uri: "nats-js:siroq.msg.orders.>"
      parameters:
        servers: "{{prop:nats.url}}"
        token: "{{secret:nats.token}}"
        stream: SIROQ_MSG
        durable: orders-worker
      steps:
        - wireTap: "direct:audit?password=hardcoded-raw-pass"
        - process:
            ref: enrichOrder
        - setHeader:
            name: Authorization
            constant: "Bearer {{secret:erp.api_token}}"
        - choice:
            when:
              - simple: "${header.priority == 'high'}"
                steps:
                  - to: "http://user:raw-inline-pass@erp.internal/express?apiKey={{secret:erp.api_token}}"
            otherwise:
              steps:
                - split:
                    tokenize: ","
                    aggregationStrategy: mergeLines
                    steps:
                      - to: "http://{{prop:erp.host}}/standard"
        - doTry:
            steps:
              - marshal:
                  json:
                    prettyPrint: true
              - toD: "nats-js:siroq.msg.done.${header.tenant}"
            doCatch:
              - exception: timeout
                steps:
                  - log: "timed out"
            doFinally:
              steps:
                - removeHeader: X-Tmp
`

	// Dry-run WITHOUT resolvers: placeholders are accepted, syntax-checked, and collected.
	graph, err := ParseAndValidate([]byte(yamlSrc),
		WithSecretResolver(MapSecretResolver{
			"nats.token":    "REAL_NATS_SECRET",
			"erp.api_token": "REAL_ERP_SECRET",
		}),
	)
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)

	assert.Equal(t, []string{"erp.host", "nats.url", "retry.delay", "retry.max"}, graph.Properties)
	assert.Equal(t, []string{"erp.api_token", "nats.token"}, graph.Secrets)
	assert.Equal(t, []string{"direct", "http", "nats-js"}, graph.EndpointSchemes)
	assert.Equal(t, []BeanRef{
		{Name: "mergeLines", Kind: "aggregationStrategy"},
		{Name: "enrichOrder", Kind: "process"},
	}, graph.ReferencedBeans)

	route := graph.Routes[0]
	assert.Equal(t, "orders-sync", route.ID)
	assert.Equal(t, "Sync orders from JetStream to ERP", route.Description)
	assert.True(t, route.MessageHistory)
	assert.Equal(t, "nats-js", route.From.Scheme)
	assert.Equal(t, "{{secret:nats.token}}", route.From.Parameters["token"])
	assert.Equal(t, "{{prop:nats.url}}", route.From.Parameters["servers"])

	require.NotNil(t, route.ErrorHandler)
	assert.Equal(t, "deadLetterChannel", route.ErrorHandler.Kind)
	assert.Equal(t, "nats-js", route.ErrorHandler.DeadLetterScheme)
	assert.True(t, route.ErrorHandler.Handled)
	require.NotNil(t, route.ErrorHandler.MaxRedeliveries)
	assert.Equal(t, 3, *route.ErrorHandler.MaxRedeliveries)
	assert.Equal(t, "250ms", route.ErrorHandler.RedeliveryDelay)

	// Serialize the entire Graph to JSON and verify ZERO secrets leaked (neither resolved nor hardcoded).
	jsonBytes, err := json.Marshal(graph)
	require.NoError(t, err)
	jsonStr := string(jsonBytes)
	assert.NotContains(t, jsonStr, "REAL_NATS_SECRET")
	assert.NotContains(t, jsonStr, "REAL_ERP_SECRET")
	assert.NotContains(t, jsonStr, "hardcoded-raw-pass")
	assert.NotContains(t, jsonStr, "raw-inline-pass")

	// Project to FlowGraph for read-only SVG / Mermaid rendering.
	fg := route.FlowGraph()
	assert.Equal(t, "orders-sync", fg.RouteID)
	assert.NotEmpty(t, fg.Nodes)
	assert.NotEmpty(t, fg.Edges)

	// Verify expected node kinds and edge kinds are present.
	nodeKinds := make(map[string]int)
	for _, n := range fg.Nodes {
		nodeKinds[n.Kind]++
		assert.NotEmpty(t, n.ID)
		assert.NotEmpty(t, n.Label)
	}
	assert.Equal(t, 1, nodeKinds["from"])
	assert.Equal(t, 1, nodeKinds["errorHandler"])
	assert.Equal(t, 1, nodeKinds["wireTap"])
	assert.Equal(t, 1, nodeKinds["choice"])
	assert.Equal(t, 1, nodeKinds["when"])
	assert.Equal(t, 1, nodeKinds["otherwise"])
	assert.Equal(t, 1, nodeKinds["doTry"])
	assert.Equal(t, 1, nodeKinds["doCatch"])
	assert.Equal(t, 1, nodeKinds["doFinally"])

	edgeKinds := make(map[string]int)
	for _, e := range fg.Edges {
		edgeKinds[e.Kind]++
	}
	assert.Greater(t, edgeKinds["next"], 0)
	assert.Greater(t, edgeKinds["branch"], 0)
	assert.Greater(t, edgeKinds["wireTap"], 0)
	assert.Greater(t, edgeKinds["error"], 0)
}

func TestParseAndValidate_WithValidationContextAndAllowedSchemes(t *testing.T) {
	ctx := newContext(t)
	ctx.GetComponentRegistry().Bind("concat", concatStrategy{})

	validYAML := `
- route:
    id: dryrun-ok
    from:
      uri: direct:in
      steps:
        - enrich:
            uri: direct:lookup
            aggregationStrategy: concat
        - to: mock:out
`

	// Valid against ctx without mutating ctx.
	graph, err := ParseAndValidate([]byte(validYAML),
		WithValidationContext(ctx),
		WithAllowedSchemes("direct", "mock"),
	)
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)
	assert.Empty(t, ctx.GetRoutes(), "dry-run must never add routes to CamelContext")

	// Disallowed scheme rejected.
	_, err = ParseAndValidate([]byte(`
- from:
    uri: direct:in
    steps:
      - to: exec:echo
`), WithAllowedSchemes("direct", "mock"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `endpoint scheme "exec" is not allowed`)

	// Unknown component rejected when WithValidationContext is used.
	_, err = ParseAndValidate([]byte(`
- from:
    uri: direct:in
    steps:
      - to: nonexistent:queue
`), WithValidationContext(ctx))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown component "nonexistent"`)

	// Missing bean rejected when WithValidationContext is used.
	_, err = ParseAndValidate([]byte(`
- from:
    uri: direct:in
    steps:
      - enrich:
          uri: direct:lookup
          aggregationStrategy: missingBean
`), WithValidationContext(ctx))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `aggregationStrategy "missingBean" not found`)

	// Strict placeholder check in dry-run fails when placeholder is missing.
	_, err = ParseAndValidate([]byte(`
- from:
    uri: "direct:{{prop:in.name}}"
    steps: []
`), WithRequirePlaceholders(true))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unresolved property placeholder "in.name"`)

	// Invalid default value type caught even during dry-run!
	_, err = ParseAndValidate([]byte(`
- from:
    uri: direct:in
    steps:
      - delay: "{{prop:wait:not-a-duration}}"
`))
	require.Error(t, err)
	var pe *ParseError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, 5, pe.Line)
}

func TestParseGraphFromFile(t *testing.T) {
	graph, err := ParseGraphFromFile(filepath.Join("testdata", "orders.yaml"))
	require.NoError(t, err)
	require.Len(t, graph.Routes, 1)
	assert.Equal(t, "orders", graph.Routes[0].ID)
	assert.Equal(t, []string{"direct"}, graph.EndpointSchemes)
}

func TestParseGraph_NilReaderAndAllStepsFlowGraph(t *testing.T) {
	_, err := ParseGraph(nil)
	assert.ErrorContains(t, err, "reader must not be nil")

	graph, err := ParseAndValidate([]byte(`
- route:
    id: full-eip
    from:
      uri: direct:start
      steps:
        - filter:
            simple: "${body != ''}"
            steps:
              - log: "non-empty"
        - multicast:
            parallelProcessing: true
            steps:
              - to: mock:a
              - pipeline:
                  steps:
                    - delay: 10ms
                    - to: mock:b
        - loop:
            constant: 2
            steps:
              - throttle: 5
              - sample: 1s
        - validate:
            simple: "${body != ''}"
        - idempotentConsumer:
            simple: "${header.id}"
        - stop: {}
        - to: mock:unreachable
`))
	require.NoError(t, err)
	fg := graph.Routes[0].FlowGraph()
	// "mock:unreachable" after stop should have 0 incoming edges.
	var unreachableID string
	for _, n := range fg.Nodes {
		if n.URI == "mock:unreachable" {
			unreachableID = n.ID
		}
	}
	require.NotEmpty(t, unreachableID)
	for _, e := range fg.Edges {
		assert.NotEqual(t, unreachableID, e.To, "step after stop must have no incoming flow edge")
	}
}
