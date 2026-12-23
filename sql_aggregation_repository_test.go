package gocamel

import (
	"context"
	"database/sql"
	"github.com/stretchr/testify/require"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	_ "modernc.org/sqlite"
)

func TestSQLAggregationRepository_AddGetRemove(t *testing.T) {
	// Create an in-memory SQLite database
	db, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	defer db.Close()

	opts := SQLAggregationOptions{
		TableName:      "test_aggregations",
		UseDollarParam: false,
	}
	repo := NewSQLAggregationRepository(db, opts)
	ctx := context.Background()

	err = repo.InitDB(ctx)
	assert.NoError(t, err)

	// 1. Get non-existent
	exchange, err := repo.Get(ctx, "key1")
	assert.NoError(t, err)
	assert.Nil(t, exchange)

	// 2. Add
	ex1 := NewExchange(ctx)
	ex1.GetIn().SetBody("Test Body")
	ex1.GetIn().SetHeader("Header1", "Value1")
	ex1.SetProperty("Prop1", "PropValue1")

	// Resetting time just to avoid unmarshal minor differences in formatting if they occur
	now := time.Now().Truncate(time.Second)
	ex1.Created = now
	ex1.Modified = now

	err = repo.Add(ctx, "key1", ex1)
	assert.NoError(t, err)

	// 3. Get existing
	exchange, err = repo.Get(ctx, "key1")
	assert.NoError(t, err)
	assert.NotNil(t, exchange)

	assert.Equal(t, "Test Body", exchange.GetIn().GetBody())

	header, exists := exchange.GetHeader("Header1")
	assert.True(t, exists)
	assert.Equal(t, "Value1", header)

	prop, exists := exchange.GetProperty("Prop1")
	assert.True(t, exists)
	assert.Equal(t, "PropValue1", prop)

	// 4. Update existing
	ex2 := NewExchange(ctx)
	ex2.GetIn().SetBody("Updated Body")
	err = repo.Add(ctx, "key1", ex2)
	assert.NoError(t, err)

	exchange, err = repo.Get(ctx, "key1")
	assert.NoError(t, err)
	assert.NotNil(t, exchange)
	assert.Equal(t, "Updated Body", exchange.GetIn().GetBody())

	// 5. Remove
	err = repo.Remove(ctx, "key1")
	assert.NoError(t, err)

	exchange, err = repo.Get(ctx, "key1")
	assert.NoError(t, err)
	assert.Nil(t, exchange)
}

func TestSQLAggregationRepository_PreservesBytesAndLargeIntegers(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	repo := NewSQLAggregationRepository(db, SQLAggregationOptions{TableName: "agg"})
	ctx := context.Background()
	require.NoError(t, repo.InitDB(ctx))

	payload := []byte{'a', 0x00, 0xff}
	ex := NewExchange(ctx)
	ex.GetIn().SetBody(payload)
	ex.GetIn().SetHeader("signature", []byte("sig"))
	ex.GetIn().SetHeader("text", "c2ln")
	ex.GetIn().SetHeader("id", int64(9007199254740993))
	ex.SetProperty("raw", []byte{1, 2})
	ex.SetProperty(CamelAggregatorSize, 2)
	require.NoError(t, repo.Add(ctx, "k", ex))

	got, err := repo.Get(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, payload, got.GetIn().GetBody())
	header, _ := got.GetIn().GetHeader("signature")
	assert.Equal(t, []byte("sig"), header)
	header, _ = got.GetIn().GetHeader("text")
	assert.Equal(t, "c2ln", header, "a string header is not decoded")
	id, ok := got.GetIn().GetHeaderAsInt("id")
	assert.True(t, ok)
	assert.Equal(t, 9007199254740993, id)
	raw, _ := got.GetProperty("raw")
	assert.Equal(t, []byte{1, 2}, raw)
	size, ok := got.GetPropertyAsInt(CamelAggregatorSize)
	assert.True(t, ok)
	assert.Equal(t, 2, size)

	// A []byte(nil) body is stored as null.
	ex.GetIn().SetBody([]byte(nil))
	require.NoError(t, repo.Add(ctx, "k", ex))
	got, err = repo.Get(ctx, "k")
	require.NoError(t, err)
	assert.Nil(t, got.GetIn().GetBody())

	// Rows written by earlier versions have no "binary" list.
	_, err = db.Exec(`REPLACE INTO agg (correlation_key, exchange_data) VALUES ('old', '{"body":"YWJj","headers":{"n":1},"properties":null}')`)
	require.NoError(t, err)
	got, err = repo.Get(ctx, "old")
	require.NoError(t, err)
	assert.Equal(t, "YWJj", got.GetIn().GetBody())
	n, _ := got.GetIn().GetHeader("n")
	assert.Equal(t, float64(1), n)
}
