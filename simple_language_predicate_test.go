package gocamel

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func predicateExchange() *Exchange {
	ex := NewExchange(context.Background())
	ex.In.SetBody("hello world")
	ex.In.SetHeader("type", "order")
	ex.In.SetHeader("amount", 150)
	ex.In.SetHeader("limit", "100")
	ex.In.SetHeader("vip", true)
	ex.In.SetHeader("other", "order")
	return ex
}

func TestSimplePredicate_OperatorsOutsidePlaceholders(t *testing.T) {
	cases := []struct {
		expr string
		want bool
	}{
		{"${header.type} == 'order'", true},
		{"${header.type} == 'invoice'", false},
		{"${header.type} != 'invoice'", true},
		{"${header.amount} > 100", true},
		{"${header.amount} > 1000", false},
		{"${header.amount} >= ${header.limit}", true},
		{"${header.amount} < ${header.limit}", false},
		{"${header.type} == ${header.other}", true},
		{"${header.vip} == true", true},
		{"${header.amount} > 100 && ${header.type} == 'order'", true},
		{"${header.amount} > 1000 || ${header.type} == 'order'", true},
		{"${header.amount} > 1000 || ${header.type} == 'x'", false},
		{"(${header.amount} > 100) && ${header.vip} == true", true},
		{"${body} contains 'world'", true},
		{"${body} startsWith 'bye'", false},
		{"${header.type} in 'order,invoice'", true},
		{"${header.missing} == null", true},
		{"${body.length()} > 5", true},
		// Operators inside the placeholder keep working.
		{"${header.type == 'order'}", true},
		{"${header.type == 'invoice'}", false},
		// No operator between placeholders: string semantics are unchanged.
		{"${header.vip}", true},
		{"true", true},
		{"false", false},
	}
	ex := predicateExchange()
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			tmpl, err := ParseSimpleTemplate(tc.expr)
			require.NoError(t, err)
			require.NoError(t, tmpl.PredicateError())
			got, err := tmpl.EvaluateAsBool(ex)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSimplePredicate_StringTemplatesUnchanged(t *testing.T) {
	ex := predicateExchange()
	for expr, want := range map[string]string{
		"Order ${header.type} of ${header.amount}": "Order order of 150",
		"${header.type} == 'order'":                "order == 'order'",
		"it's ${header.type}":                      "it's order",
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err)
		got, err := tmpl.EvaluateAsString(ex)
		require.NoError(t, err)
		assert.Equal(t, want, got, expr)
	}
}

func TestSimplePredicate_InvalidPredicates(t *testing.T) {
	for _, expr := range []string{
		"${header.type} == ",
		"${header.type} == '${header.other}'",
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, "string templates still parse: %s", expr)
		assert.Error(t, tmpl.PredicateError(), expr)
		_, err = tmpl.EvaluateAsBool(predicateExchange())
		assert.Error(t, err, expr)
	}
}

func TestSimplePredicate_FilterChoiceValidateUseIt(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())
	ctx.AddComponent("mock", NewMockComponent())

	_, err := ctx.CreateRouteBuilder().
		From("direct:filter").
		Filter("${header.type} == 'order'").
		To("mock:filtered").
		Build()
	require.NoError(t, err)
	_, err = ctx.CreateRouteBuilder().
		From("direct:choice").
		Choice().
		When("${header.amount} > 100").To("mock:big").
		Otherwise().To("mock:small").
		EndChoice().
		Build()
	require.NoError(t, err)
	_, err = ctx.CreateRouteBuilder().
		From("direct:validate").
		Validate("${header.type} == 'order'").
		To("mock:valid").
		Build()
	require.NoError(t, err)
	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	send := func(uri string, headers map[string]any) error {
		ep, err := ctx.CreateEndpoint(uri)
		require.NoError(t, err)
		prod, err := ep.CreateProducer()
		require.NoError(t, err)
		require.NoError(t, prod.Start(context.Background()))
		defer func() { _ = prod.Stop() }()
		ex := NewExchange(context.Background())
		ex.In.SetBody("x")
		for k, v := range headers {
			ex.In.SetHeader(k, v)
		}
		return prod.Send(ex)
	}

	_ = send("direct:filter", map[string]any{"type": "order"})
	_ = send("direct:filter", map[string]any{"type": "invoice"})
	require.NoError(t, send("direct:choice", map[string]any{"amount": 500}))
	require.NoError(t, send("direct:choice", map[string]any{"amount": 5}))
	require.NoError(t, send("direct:validate", map[string]any{"type": "order"}))
	assert.ErrorIs(t, send("direct:validate", map[string]any{"type": "invoice"}), ErrValidationFailed)

	count := func(name string) int {
		m, err := ctx.GetMockEndpoint(name)
		require.NoError(t, err)
		return m.MessageCount()
	}
	assert.Equal(t, 1, count("filtered"))
	assert.Equal(t, 1, count("big"))
	assert.Equal(t, 1, count("small"))
	assert.Equal(t, 1, count("valid"))
}

func TestSimplePredicate_InvalidPredicateFailsAtBuild(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())

	_, err := ctx.CreateRouteBuilder().From("direct:a").Filter("${header.type} == ").Build()
	assert.Error(t, err)
	_, err = ctx.CreateRouteBuilder().From("direct:b").Choice().When("${header.a} > ").To("direct:x").EndChoice().Build()
	assert.Error(t, err)
	_, err = ctx.CreateRouteBuilder().From("direct:c").Validate("${header.a} == ").Build()
	assert.Error(t, err)
}

func TestSimplePredicate_LogicalOperatorsBetweenPlaceholders(t *testing.T) {
	ex := NewExchange(context.Background())
	ex.In.SetHeader("t", true)
	ex.In.SetHeader("f", false)
	ex.In.SetHeader("type", "order")

	for expr, want := range map[string]bool{
		"!${header.t}":                               false,
		"!${header.f}":                               true,
		"not ${header.t}":                            false,
		"not ${header.f}":                            true,
		"not ${header.type} == 'order'":              false,
		"not ${header.type} == 'invoice'":            true,
		"${header.t} and ${header.f}":                false,
		"${header.t} and ${header.t}":                true,
		"${header.f} or ${header.f}":                 false,
		"${header.f} or ${header.t}":                 true,
		"${header.t} and not ${header.f}":            true,
		"${header.t} && !${header.t}":                false,
		"${header.type not contains 'x'}":            true,
		"${header.type} not contains 'ord'":          false,
		"${header.t} and ${header.type} == 'order'":  true,
		"${header.f} or ${header.type} == 'invoice'": false,
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, expr)
		require.NoError(t, tmpl.PredicateError(), expr)
		got, err := tmpl.EvaluateAsBool(ex)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}

	// The same words keep their string semantics outside of a predicate.
	tmpl, err := ParseSimpleTemplate("${header.type} and not ${header.t}!")
	require.NoError(t, err)
	text, err := tmpl.EvaluateAsString(ex)
	require.NoError(t, err)
	assert.Equal(t, "order and not true!", text)
}

func TestSimplePredicate_UppercaseWordOperatorFailsAtBuild(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())
	for _, expr := range []string{"${header.a} AND ${header.b}", "NOT ${header.a}", "${header.a} or"} {
		_, err := ctx.CreateRouteBuilder().From("direct:a").Filter(expr).Build()
		assert.Error(t, err, expr)
	}
}
