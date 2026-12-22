package gocamel

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func exchangeWithBody(body any) *Exchange {
	ex := NewExchange(context.Background())
	ex.GetIn().SetBody(body)
	return ex
}

func TestFormatValue(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{"text", "text"},
		{[]byte("World"), "World"},
		{json.RawMessage(`{"a":1}`), `{"a":1}`},
		{float64(12345678), "12345678"},
		{float64(1234567.5), "1234567.5"},
		{float32(0.1), "0.1"},
		{0.000001, "0.000001"},
		{1e300, "1e+300"},
		{1e-9, "1e-09"},
		{0.0, "0"},
		{math.Inf(1), "+Inf"},
		{math.NaN(), "NaN"},
		{42, "42"},
		{json.Number("9007199254740993"), "9007199254740993"},
		{nil, "<nil>"},
		{true, "true"},
	} {
		assert.Equal(t, tc.want, FormatValue(tc.value), "%T(%v)", tc.value, tc.value)
	}
}

func TestSimple_ByteBodyIsRenderedAsText(t *testing.T) {
	ex := exchangeWithBody([]byte("World"))
	ex.GetIn().SetHeader("id", []byte("abc"))

	for expr, want := range map[string]string{
		"Hello ${body}!":                 "Hello World!",
		"${body.uppercase()}":            "WORLD",
		"${body.substring(0, 2)}":        "Wo",
		"${body.replace('World', body)}": "World",
		"${header.id}-1":                 "abc-1",
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, expr)
		got, err := tmpl.EvaluateAsString(ex)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}

	for _, expr := range []string{
		"${body} == 'World'",
		"${body} contains 'orl'",
		"${body} in 'Hello,World'",
		"${body} != 'other'",
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, expr)
		got, err := tmpl.EvaluateAsBool(ex)
		require.NoError(t, err, expr)
		assert.True(t, got, expr)
	}

	assert.Equal(t, "Hello World!", Interpolate("Hello ${body}!", ex))
	assert.Equal(t, "http://host/World/abc", InterpolateURI("http://host/${body}/${header.id}", ex))
}

func TestSimple_JSONNumbersHaveNoExponent(t *testing.T) {
	payload := []byte(`{"id":12345678,"big":9007199254740993,"price":1234567.5}`)
	body, err := NewJSONDataFormat().Unmarshal(nil, payload)
	require.NoError(t, err)
	assert.Equal(t, float64(12345678), body.(map[string]any)["id"], "usual numbers stay float64")

	ex := exchangeWithBody(body)
	for expr, want := range map[string]string{
		"/orders/${body.id}":    "/orders/12345678",
		"/orders/${body['id']}": "/orders/12345678",
		"${body.big}":           "9007199254740993",
		"${body.price}":         "1234567.5",
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, expr)
		got, err := tmpl.EvaluateAsString(ex)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}

	for path, want := range map[string]string{"$.id": "12345678", "$.big": "9007199254740993", "$.price": "1234567.5"} {
		got, err := JsonPath(path).EvaluateAsString(exchangeWithBody(payload))
		require.NoError(t, err, path)
		assert.Equal(t, want, got, path)
	}

	for expr, want := range map[string]bool{
		"${body.big} == 9007199254740993":   true,
		"${body.big} > 10":                  true,
		"${body.big} == '9007199254740992'": false,
		"${body.big} == '9007199254740993'": true,
	} {
		tmpl, err := ParseSimpleTemplate(expr)
		require.NoError(t, err, expr)
		got, err := tmpl.EvaluateAsBool(ex)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}

	// The exact integer survives a round trip.
	out, err := NewJSONDataFormat().Marshal(nil, body)
	require.NoError(t, err)
	assert.JSONEq(t, string(payload), out.(string))
	assert.Contains(t, out, "9007199254740993")
}

func TestJSON_RejectsMalformedDocuments(t *testing.T) {
	for _, doc := range []string{`{"a":1} x`, `{"a":1}{"b":2}`, `{"a":`, `{"a":1e999}`} {
		_, err := NewJSONDataFormat().Unmarshal(nil, doc)
		assert.Error(t, err, doc)
		_, err = EvaluateJSONPath("$.a", doc)
		assert.Error(t, err, doc)
	}
}

func TestUTF8BOMIsIgnored(t *testing.T) {
	const bom = "\ufeff"

	v, err := NewJSONDataFormat().Unmarshal(nil, []byte(bom+`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": float64(1)}, v)

	v, err = EvaluateJSONPath("$.a", bom+`{"a":1}`)
	require.NoError(t, err)
	assert.Equal(t, float64(1), v)

	v, err = EvaluateJSONPath("$.a", strings.NewReader(bom+`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, float64(1), v)

	s, err := XPath("/a/b").EvaluateAsString(exchangeWithBody(bom + `<?xml version="1.0"?><a><b>1</b></a>`))
	require.NoError(t, err)
	assert.Equal(t, "1", s)

	for _, body := range []any{bom + "id,name\n1,x", []byte(bom + "id,name\n1,x"), strings.NewReader(bom + "id,name\n1,x")} {
		rows, err := NewCSVDataFormat(CSVUseMaps(true)).Unmarshal(nil, body)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "1", rows.([]map[string]string)[0]["id"])
	}
}

type namedString string

func TestPayloadBytes(t *testing.T) {
	var nilReader *strings.Reader
	for _, tc := range []struct {
		body any
		want []byte
	}{
		{nil, nil},
		{nilReader, nil},
		{[]byte("raw"), []byte("raw")},
		{"text", []byte("text")},
		{namedString("named"), []byte("named")},
		{json.RawMessage("{}"), []byte("{}")},
		{strings.NewReader("stream"), []byte("stream")},
		{42, []byte("42")},
		{float64(12345678), []byte("12345678")},
		{true, []byte("true")},
		{errors.New("failure"), []byte("failure")},
		{1500 * time.Millisecond, []byte("1.5s")},
	} {
		got, err := PayloadBytes(tc.body)
		require.NoError(t, err, "%T", tc.body)
		assert.Equal(t, tc.want, got, "%T", tc.body)
	}
	for _, body := range []any{map[string]any{"a": 1}, []string{"a"}, []any{1}, struct{ A int }{1}, &struct{ A int }{1}} {
		_, err := PayloadBytes(body)
		assert.ErrorContains(t, err, "unsupported body type", "%T", body)
	}
}
