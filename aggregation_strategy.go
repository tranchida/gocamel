package gocamel

import "strings"

// AggregationStrategy defines the strategy for aggregating multiple messages (Exchanges) into one.
type AggregationStrategy interface {
	// Aggregate merges the old exchange with the new one.
	// If oldExchange is nil, it means this is the first exchange for this aggregation key.
	// Returns the merged exchange (often oldExchange after modification, or newExchange on first call).
	Aggregate(oldExchange *Exchange, newExchange *Exchange) *Exchange
}

// GroupedBodyAggregationStrategy collects the In message body of every aggregated
// exchange into a []any slice stored on the resulting exchange's In body.
type GroupedBodyAggregationStrategy struct{}

// NewGroupedBodyAggregationStrategy returns an AggregationStrategy that collects
// incoming message bodies into a []any slice.
func NewGroupedBodyAggregationStrategy() *GroupedBodyAggregationStrategy {
	return &GroupedBodyAggregationStrategy{}
}

// Aggregate appends newExchange's In body to the accumulated []any list.
func (s *GroupedBodyAggregationStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if newExchange == nil {
		return oldExchange
	}
	var newBody any
	if newExchange.GetIn() != nil {
		newBody = deepCopyValue(newExchange.GetIn().GetBody())
	}
	if oldExchange == nil {
		out := newExchange.DeepCopy()
		out.GetIn().SetBody([]any{newBody})
		return out
	}

	var list []any
	if oldExchange.GetIn() != nil {
		if existing, ok := oldExchange.GetIn().GetBody().([]any); ok {
			list = make([]any, len(existing)+1)
			copy(list, existing)
			list[len(existing)] = newBody
		} else {
			list = []any{deepCopyValue(oldExchange.GetIn().GetBody()), newBody}
		}
	} else {
		list = []any{newBody}
	}
	oldExchange.GetIn().SetBody(list)
	return oldExchange
}

// GroupedMessageAggregationStrategy collects each aggregated message as a
// map[string]any{"body": ..., "headers": map[string]any{...}} inside a []any
// slice stored on the resulting exchange's In body. Because every element uses
// standard Go container types, the result is both DeepCopy-safe and directly
// JSON-serializable.
type GroupedMessageAggregationStrategy struct{}

// NewGroupedMessageAggregationStrategy returns an AggregationStrategy that
// collects both the body and headers of every incoming message into a []any slice.
func NewGroupedMessageAggregationStrategy() *GroupedMessageAggregationStrategy {
	return &GroupedMessageAggregationStrategy{}
}

func messageSnapshot(ex *Exchange) map[string]any {
	if ex == nil || ex.GetIn() == nil {
		return map[string]any{
			"body":    nil,
			"headers": map[string]any{},
		}
	}
	in := ex.GetIn()
	srcHeaders := in.GetHeaders()
	headers := make(map[string]any, len(srcHeaders))
	for k, v := range srcHeaders {
		headers[k] = deepCopyValue(v)
	}
	return map[string]any{
		"body":    deepCopyValue(in.GetBody()),
		"headers": headers,
	}
}

// Aggregate appends a snapshot of newExchange's In body and headers to the
// accumulated []any list.
func (s *GroupedMessageAggregationStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if newExchange == nil {
		return oldExchange
	}
	entry := messageSnapshot(newExchange)
	if oldExchange == nil {
		out := newExchange.DeepCopy()
		out.GetIn().SetBody([]any{entry})
		return out
	}

	var list []any
	if oldExchange.GetIn() != nil {
		if existing, ok := oldExchange.GetIn().GetBody().([]any); ok {
			list = make([]any, len(existing)+1)
			copy(list, existing)
			list[len(existing)] = entry
		} else {
			list = []any{messageSnapshot(oldExchange), entry}
		}
	} else {
		list = []any{entry}
	}
	oldExchange.GetIn().SetBody(list)
	return oldExchange
}

// UseLatestAggregationStrategy always keeps the most recently arrived exchange.
type UseLatestAggregationStrategy struct{}

// NewUseLatestAggregationStrategy returns an AggregationStrategy that replaces
// the accumulated exchange with the latest one.
func NewUseLatestAggregationStrategy() *UseLatestAggregationStrategy {
	return &UseLatestAggregationStrategy{}
}

// Aggregate returns newExchange when non-nil, otherwise oldExchange.
func (s *UseLatestAggregationStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if newExchange == nil {
		return oldExchange
	}
	return newExchange
}

// UseOriginalAggregationStrategy keeps the first (original) exchange of a group
// and ignores subsequent updates.
type UseOriginalAggregationStrategy struct{}

// NewUseOriginalAggregationStrategy returns an AggregationStrategy that keeps
// the first exchange of each correlation group.
func NewUseOriginalAggregationStrategy() *UseOriginalAggregationStrategy {
	return &UseOriginalAggregationStrategy{}
}

// Aggregate returns oldExchange when non-nil, otherwise newExchange.
func (s *UseOriginalAggregationStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if oldExchange != nil {
		return oldExchange
	}
	return newExchange
}

// StringConcatAggregationStrategy concatenates incoming message bodies as
// strings separated by Separator.
type StringConcatAggregationStrategy struct {
	Separator string
}

// NewStringConcatAggregationStrategy returns an AggregationStrategy that joins
// stringified message bodies with separator.
func NewStringConcatAggregationStrategy(separator string) *StringConcatAggregationStrategy {
	return &StringConcatAggregationStrategy{Separator: separator}
}

// Aggregate appends newExchange's body as a string to oldExchange's body.
func (s *StringConcatAggregationStrategy) Aggregate(oldExchange, newExchange *Exchange) *Exchange {
	if newExchange == nil {
		return oldExchange
	}
	newText, _ := newExchange.GetBodyAsString()
	if oldExchange == nil {
		out := newExchange.DeepCopy()
		out.GetIn().SetBody(newText)
		return out
	}
	oldText, _ := oldExchange.GetBodyAsString()
	var sb strings.Builder
	sb.Grow(len(oldText) + len(s.Separator) + len(newText))
	sb.WriteString(oldText)
	sb.WriteString(s.Separator)
	sb.WriteString(newText)
	oldExchange.GetIn().SetBody(sb.String())
	return oldExchange
}
