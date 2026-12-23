package gocamel

import (
	"encoding/json"
	"maps"
	"math"
)

// Message represents a message flowing through a Camel route.
// It carries a body of any type and a set of string-keyed headers.
type Message struct {
	Body    any            // Body carries the message payload.
	Headers map[string]any // Headers carry metadata as key-value pairs.
}

func NewMessage() *Message {
	return &Message{
		Headers: make(map[string]any),
	}
}

func (m *Message) SetBody(body any) {
	m.Body = body
}

func (m *Message) GetBody() any {
	return m.Body
}

func (m *Message) GetBodyAsString() (string, bool) {
	if m.Body == nil {
		return "", false
	}
	if str, ok := m.Body.(string); ok {
		return str, true
	}
	return "", false
}

func valueAsInt(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		if v < math.MinInt || v > math.MaxInt {
			return 0, false
		}
		return int(v), true
	case int32:
		return int(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return int(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return valueAsInt(i)
		}
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return valueAsInt(f)
	default:
		return 0, false
	}
}

func valueAsInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case int32:
		return int64(v), true
	case int16:
		return int64(v), true
	case int8:
		return int64(v), true
	case uint:
		if uint64(v) > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case uint64:
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint8:
		return int64(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < float64(math.MinInt64) || v >= 9223372036854775808.0 {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		i, err := v.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func (m *Message) GetBodyAsInt() (int, bool) {
	if m.Body == nil {
		return 0, false
	}
	return valueAsInt(m.Body)
}

func (m *Message) GetBodyAsBool() (bool, bool) {
	if m.Body == nil {
		return false, false
	}
	if b, ok := m.Body.(bool); ok {
		return b, true
	}
	return false, false
}

func (m *Message) SetHeader(key string, value any) {
	m.Headers[key] = value
}

func (m *Message) GetHeader(key string) (any, bool) {
	value, exists := m.Headers[key]
	return value, exists
}

func (m *Message) GetHeaderAsString(key string) (string, bool) {
	if value, exists := m.Headers[key]; exists {
		if str, ok := value.(string); ok {
			return str, true
		}
	}
	return "", false
}

func (m *Message) GetHeaderAsInt(key string) (int, bool) {
	if value, exists := m.Headers[key]; exists {
		return valueAsInt(value)
	}
	return 0, false
}

func (m *Message) GetHeaderAsBool(key string) (bool, bool) {
	if value, exists := m.Headers[key]; exists {
		if b, ok := value.(bool); ok {
			return b, true
		}
	}
	return false, false
}

func (m *Message) GetHeaders() map[string]any {
	out := make(map[string]any, len(m.Headers))
	maps.Copy(out, m.Headers)
	return out
}

func (m *Message) SetHeaders(headers map[string]any) {
	for key, value := range headers {
		m.Headers[key] = value
	}
}

func (m *Message) RemoveHeader(key string) {
	delete(m.Headers, key)
}

// RemoveHeaders removes headers matching the provided pattern,
// except those matching any of the provided exclusion patterns.
// The pattern supports the Apache Camel wildcard '*' (e.g. 'Camel*').
func (m *Message) RemoveHeaders(pattern string, excludePatterns ...string) {
	m.removeHeadersWith(compileWildcardPattern(pattern), compileWildcardPatterns(excludePatterns))
}

func (m *Message) removeHeadersWith(mainPattern wildcardPattern, excludePatterns []wildcardPattern) {
	for key := range m.Headers {
		if matchesWildcardWithExcludes(key, mainPattern, excludePatterns) {
			delete(m.Headers, key)
		}
	}
}

func (m *Message) HasHeader(key string) bool {
	_, exists := m.Headers[key]
	return exists
}

func (m *Message) ClearHeaders() {
	m.Headers = make(map[string]any)
}

func (m *Message) Copy() *Message {
	cloned := NewMessage()
	cloned.Body = m.Body
	maps.Copy(cloned.Headers, m.Headers)

	return cloned
}

// DeepCopy returns a copy of the message whose body and header values are
// recursively duplicated for the common mutable container types ([]byte,
// []any, map[string]any, []string). Values of other types are shared by
// reference — treat them as immutable when the copy crosses a goroutine
// boundary (WireTap, parallel Multicast).
func (m *Message) DeepCopy() *Message {
	cloned := NewMessage()
	cloned.Body = deepCopyValue(m.Body)
	for k, v := range m.Headers {
		cloned.Headers[k] = deepCopyValue(v)
	}
	return cloned
}

// deepCopyValue duplicates the common mutable container types used in message
// bodies and headers. Scalars are returned as-is; unknown structs, pointers and
// container types are shared by reference.
func deepCopyValue(v any) any {
	switch val := v.(type) {
	case []byte:
		if val == nil {
			return []byte(nil)
		}
		cp := make([]byte, len(val))
		copy(cp, val)
		return cp
	case []int:
		return cloneSlice(val)
	case []int32:
		return cloneSlice(val)
	case []int64:
		return cloneSlice(val)
	case []uint:
		return cloneSlice(val)
	case []float32:
		return cloneSlice(val)
	case []float64:
		return cloneSlice(val)
	case []bool:
		return cloneSlice(val)
	case []any:
		if val == nil {
			return []any(nil)
		}
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = deepCopyValue(item)
		}
		return cp
	case map[string]any:
		if val == nil {
			return map[string]any(nil)
		}
		cp := make(map[string]any, len(val))
		for k, item := range val {
			cp[k] = deepCopyValue(item)
		}
		return cp
	case map[string]int:
		return maps.Clone(val)
	case map[string]int64:
		return maps.Clone(val)
	case map[string]float64:
		return maps.Clone(val)
	case map[string]bool:
		return maps.Clone(val)
	case [][]byte:
		if val == nil {
			return [][]byte(nil)
		}
		cp := make([][]byte, len(val))
		for i, b := range val {
			if b != nil {
				bCopy := make([]byte, len(b))
				copy(bCopy, b)
				cp[i] = bCopy
			}
		}
		return cp
	case []map[string]any:
		if val == nil {
			return []map[string]any(nil)
		}
		cp := make([]map[string]any, len(val))
		for i, item := range val {
			if item != nil {
				cp[i] = deepCopyValue(item).(map[string]any)
			}
		}
		return cp
	case map[string]string:
		if val == nil {
			return map[string]string(nil)
		}
		cp := make(map[string]string, len(val))
		maps.Copy(cp, val)
		return cp
	case []map[string]string:
		if val == nil {
			return []map[string]string(nil)
		}
		cp := make([]map[string]string, len(val))
		for i, item := range val {
			if item != nil {
				itemCopy := make(map[string]string, len(item))
				maps.Copy(itemCopy, item)
				cp[i] = itemCopy
			}
		}
		return cp
	case []string:
		return cloneSlice(val)
	case []MessageHistoryEntry:
		return cloneSlice(val)
	case [][]string:
		if val == nil {
			return [][]string(nil)
		}
		cp := make([][]string, len(val))
		for i, row := range val {
			if row != nil {
				rowCopy := make([]string, len(row))
				copy(rowCopy, row)
				cp[i] = rowCopy
			}
		}
		return cp
	case map[string][]byte:
		if val == nil {
			return map[string][]byte(nil)
		}
		cp := make(map[string][]byte, len(val))
		for k, b := range val {
			if b != nil {
				bCopy := make([]byte, len(b))
				copy(bCopy, b)
				cp[k] = bCopy
			}
		}
		return cp
	default:
		return v
	}
}

// cloneSlice returns a nil slice for a nil input and an independent copy
// otherwise (including a non-nil, empty slice).
func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	cp := make([]T, len(s))
	copy(cp, s)
	return cp
}
