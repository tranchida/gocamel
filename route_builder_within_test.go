package gocamel

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouteBuilder_Within_FillsNestedContainer(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())
	ctx.AddComponent("mock", NewMockComponent())

	vip := NewPipeline()
	choice := NewChoiceProcessor().When("${header.vip == 'yes'}", vip)

	_, err := ctx.CreateRouteBuilder().
		From("direct:start").
		Process(choice).
		Within(vip, func(sub *RouteBuilder) {
			sub.SetHeader("priority", "high").To("mock:vip")
		}).
		To("mock:all").
		Build()
	require.NoError(t, err)
	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	send := func(vipFlag string) {
		ep, err := ctx.CreateEndpoint("direct:start")
		require.NoError(t, err)
		prod, err := ep.CreateProducer()
		require.NoError(t, err)
		require.NoError(t, prod.Start(context.Background()))
		defer func() { _ = prod.Stop() }()
		ex := NewExchange(context.Background())
		ex.In.SetBody("x")
		ex.In.SetHeader("vip", vipFlag)
		require.NoError(t, prod.Send(ex))
	}
	send("yes")
	send("no")

	vipMock, err := ctx.GetMockEndpoint("mock:vip")
	require.NoError(t, err)
	allMock, err := ctx.GetMockEndpoint("mock:all")
	require.NoError(t, err)
	assert.Equal(t, 1, vipMock.MessageCount())
	assert.Equal(t, 2, allMock.MessageCount())
	h, ok := vipMock.Header(0, "priority")
	assert.True(t, ok)
	assert.Equal(t, "high", h)
}

func TestRouteBuilder_Within_AdoptsChildError(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())

	p := NewPipeline()
	_, err := ctx.CreateRouteBuilder().
		From("direct:start").
		Process(p).
		Within(p, func(sub *RouteBuilder) {
			sub.SimpleSetBody("${unclosed")
		}).
		Build()
	assert.Error(t, err)
}

func TestRouteBuilder_Within_RejectsNilArguments(t *testing.T) {
	ctx := NewCamelContext()
	ctx.AddComponent("direct", NewDirectComponent())

	_, err := ctx.CreateRouteBuilder().From("direct:a").Within(nil, func(*RouteBuilder) {}).Build()
	assert.ErrorContains(t, err, "container must not be nil")

	_, err = ctx.CreateRouteBuilder().From("direct:b").Within(NewPipeline(), nil).Build()
	assert.ErrorContains(t, err, "function must not be nil")
}
