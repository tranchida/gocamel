package gocamel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// This file holds the conversions shared by the expression languages and the
// data formats: rendering a value as text and decoding JSON without losing
// integer precision.

// FormatValue renders a value as text for the Simple language, JSONPath and
// Interpolate. It differs from fmt's %v on the two types message payloads are
// made of: a []byte (the body set by the http, file, ftp or net consumers) is
// rendered as its text rather than as a list of integers, and a float (any
// number decoded from JSON) without scientific notation, so an id such as
// 12345678 does not become "1.2345678e+07".
func FormatValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case json.RawMessage:
		return string(v)
	case float64:
		return formatFloat(v, 64)
	case float32:
		return formatFloat(float64(v), 32)
	}
	return fmt.Sprintf("%v", value)
}

// PayloadBytes converts a message body to the bytes a component sends over the
// wire: text and binary bodies as they are, an io.Reader read up to
// DefaultMaxBodySize, and scalars, errors and fmt.Stringer values as their
// text. nil gives no bytes. Any other type (map, slice, struct) is an error:
// its Go representation ("map[id:1]") is meaningless to the receiver, so the
// route has to marshal it first, with MarshalJson for instance.
func PayloadBytes(body any) ([]byte, error) {
	if isNilValue(body) {
		return nil, nil
	}
	switch v := body.(type) {
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	case json.RawMessage:
		return v, nil
	case io.Reader:
		return ReadLimited(v, DefaultMaxBodySize)
	case error:
		return []byte(v.Error()), nil
	case fmt.Stringer:
		return []byte(v.String()), nil
	}
	switch reflect.ValueOf(body).Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return []byte(FormatValue(body)), nil
	}
	return nil, fmt.Errorf("unsupported body type %T; marshal it to []byte or string first", body)
}

// formatFloat uses the plain decimal notation for the usual magnitudes and
// keeps the exponent for the extreme ones, like encoding/json does.
func formatFloat(f float64, bitSize int) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Sprintf("%v", f)
	}
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		return strconv.FormatFloat(f, 'g', -1, bitSize)
	}
	return strconv.FormatFloat(f, 'f', -1, bitSize)
}

// utf8BOM is the byte order mark many Windows tools (Excel, .NET) write at the
// start of UTF-8 files. It is not part of the document.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// trimUTF8BOM removes a leading UTF-8 byte order mark.
func trimUTF8BOM(data []byte) []byte {
	return bytes.TrimPrefix(data, utf8BOM)
}

// maxExactFloatInt is the largest integer up to which every integer has an
// exact float64 representation (2^53).
const maxExactFloatInt = 1 << 53

// decodeJSON decodes a single JSON document into generic Go values. Numbers
// are float64, as with json.Unmarshal, except integers beyond 2^53: float64
// would silently round them (9007199254740993 becomes ...992), so they are
// returned as json.Number. A leading UTF-8 byte order mark is ignored.
func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(trimUTF8BOM(data)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	if err := ensureNoTrailingJSONTokens(decoder); err != nil {
		return nil, err
	}
	return exactJSONNumbers(value)
}

// exactJSONNumbers converts in place the json.Number values of a decoded
// document to float64, except the integers float64 cannot represent exactly.
func exactJSONNumbers(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		if !strings.ContainsAny(string(v), ".eE") {
			n, err := strconv.ParseInt(string(v), 10, 64)
			if err != nil || n > maxExactFloatInt || n < -maxExactFloatInt {
				return v, nil
			}
		}
		f, err := v.Float64()
		if err != nil {
			return nil, fmt.Errorf("number %s is out of range: %w", v, err)
		}
		return f, nil
	case map[string]any:
		for key, item := range v {
			converted, err := exactJSONNumbers(item)
			if err != nil {
				return nil, err
			}
			v[key] = converted
		}
	case []any:
		for i, item := range v {
			converted, err := exactJSONNumbers(item)
			if err != nil {
				return nil, err
			}
			v[i] = converted
		}
	}
	return value, nil
}
