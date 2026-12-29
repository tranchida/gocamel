package gocamel

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupedBodyAggregationStrategy(t *testing.T) {
	strategy := NewGroupedBodyAggregationStrategy()

	ex1 := NewExchange(context.Background())
	ex1.GetIn().SetBody("first")
	ex2 := NewExchange(context.Background())
	ex2.GetIn().SetBody([]byte{1, 2, 3})

	agg := strategy.Aggregate(nil, ex1)
	require.NotNil(t, agg)
	assert.Equal(t, []any{"first"}, agg.GetIn().GetBody())

	agg = strategy.Aggregate(agg, ex2)
	list, ok := agg.GetIn().GetBody().([]any)
	require.True(t, ok)
	assert.Equal(t, []any{"first", []byte{1, 2, 3}}, list)

	// Mutating original byte slice must not affect the aggregated copy.
	ex2.GetIn().GetBody().([]byte)[0] = 99
	assert.Equal(t, byte(1), list[1].([]byte)[0])

	// Nil new exchange preserves old exchange.
	assert.Same(t, agg, strategy.Aggregate(agg, nil))
}

func TestGroupedMessageAggregationStrategy(t *testing.T) {
	strategy := NewGroupedMessageAggregationStrategy()

	ex1 := NewExchange(context.Background())
	ex1.GetIn().SetHeader("X-Type", "xml")
	ex1.GetIn().SetBody("<doc/>")

	ex2 := NewExchange(context.Background())
	ex2.GetIn().SetHeader("X-Type", "pdf")
	ex2.GetIn().SetBody("JVBERi0x")

	agg := strategy.Aggregate(nil, ex1)
	agg = strategy.Aggregate(agg, ex2)

	raw, err := json.Marshal(agg.GetIn().GetBody())
	require.NoError(t, err)

	var decoded []map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Len(t, decoded, 2)

	assert.Equal(t, "<doc/>", decoded[0]["body"])
	assert.Equal(t, "xml", decoded[0]["headers"].(map[string]any)["X-Type"])
	assert.Equal(t, "JVBERi0x", decoded[1]["body"])
	assert.Equal(t, "pdf", decoded[1]["headers"].(map[string]any)["X-Type"])
}

func TestUseLatestAndUseOriginalAggregationStrategies(t *testing.T) {
	ex1 := NewExchange(context.Background())
	ex1.GetIn().SetBody("first")
	ex2 := NewExchange(context.Background())
	ex2.GetIn().SetBody("second")

	latest := NewUseLatestAggregationStrategy()
	assert.Same(t, ex1, latest.Aggregate(nil, ex1))
	assert.Same(t, ex2, latest.Aggregate(ex1, ex2))
	assert.Same(t, ex1, latest.Aggregate(ex1, nil))

	orig := NewUseOriginalAggregationStrategy()
	assert.Same(t, ex1, orig.Aggregate(nil, ex1))
	assert.Same(t, ex1, orig.Aggregate(ex1, ex2))
	assert.Same(t, ex1, orig.Aggregate(ex1, nil))
}

func TestStringConcatAggregationStrategy(t *testing.T) {
	strategy := NewStringConcatAggregationStrategy(",")

	ex1 := NewExchange(context.Background())
	ex1.GetIn().SetBody("alpha")
	ex2 := NewExchange(context.Background())
	ex2.GetIn().SetBody("beta")

	agg := strategy.Aggregate(nil, ex1)
	agg = strategy.Aggregate(agg, ex2)

	body, ok := agg.GetBodyAsString()
	require.True(t, ok)
	assert.Equal(t, "alpha,beta", body)
}
