package gocamel

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// This file lets a predicate keep its operators outside the placeholders, as
// in Apache Camel: "${header.type} == 'order'" or
// "${header.amount} > 100 && ${header.vip} == true".
//
// Such a template used to be evaluated as a string ("order == 'order'"),
// which is truthy whatever the header value, so Filter, Choice and Validate
// silently accepted every exchange. Predicate templates are now compiled to a
// single Simple expression in which every placeholder becomes a parenthesized
// sub-expression: "(header.type) == 'order'". Values keep their type, so
// numeric comparisons stay numeric.

// buildPredicate returns the single-expression form of a template whose text
// between placeholders contains a comparison or logical operator. It returns
// an empty string for any other template (plain text, a lone placeholder, a
// literal), which keeps its string semantics. err is set when the template
// is a predicate that cannot be compiled.
func buildPredicate(parts []templatePart, isLiteral bool) (string, error) {
	if isLiteral || len(parts) < 2 {
		return "", nil
	}

	var sb strings.Builder
	// placeholders records the [start, end) ranges of the placeholders in the
	// combined expression, to tell their tokens from the surrounding text.
	var placeholders [][2]int
	var inSingle, inDouble, quotedPlaceholder bool
	for _, part := range parts {
		if part.isVariable {
			if inSingle || inDouble {
				quotedPlaceholder = true
			}
			start := sb.Len()
			sb.WriteByte('(')
			sb.WriteString(part.content)
			sb.WriteByte(')')
			placeholders = append(placeholders, [2]int{start, sb.Len()})
			continue
		}
		s := part.content
		for i := 0; i < len(s); i++ {
			switch c := s[i]; {
			case c == '\\' && (inSingle || inDouble):
				i++
			case c == '\'' && !inDouble:
				inSingle = !inSingle
			case c == '"' && !inSingle:
				inDouble = !inDouble
			}
		}
		sb.WriteString(s)
	}
	combined := sb.String()

	tokens, err := tokenizeSimpleExpr(combined)
	if err != nil {
		// Not an expression (e.g. free text with an apostrophe): keep the
		// string semantics.
		return "", nil
	}
	if !hasOperatorOutside(tokens, placeholders) {
		return "", nil
	}
	if quotedPlaceholder {
		return "", fmt.Errorf("simple predicate %q: a ${...} placeholder inside a quoted literal is not supported, compare placeholders directly (e.g. ${header.a} == ${header.b})", partsSource(parts))
	}

	p := &simpleParser{expr: combined, tokens: tokens}
	if _, err := p.parseExpr(); err != nil {
		return "", fmt.Errorf("simple predicate %q: %w", partsSource(parts), err)
	}
	if tok := p.peek(); tok.kind != tokEOF {
		return "", fmt.Errorf("simple predicate %q: unexpected token %q", partsSource(parts), tok.raw)
	}
	return combined, nil
}

// hasOperatorOutside reports whether a comparison, logical or predicate
// keyword operator appears outside the placeholder ranges. The word operators
// are matched whatever their case: the parser only knows the lowercase forms,
// so "${a} AND ${b}" is reported as malformed instead of being evaluated as a
// (truthy) string.
func hasOperatorOutside(tokens []simpleToken, placeholders [][2]int) bool {
	for _, tok := range tokens {
		inside := false
		for _, r := range placeholders {
			if tok.start >= r[0] && tok.start < r[1] {
				inside = true
				break
			}
		}
		if inside {
			continue
		}
		switch tok.kind {
		case tokEq, tokNe, tokGt, tokGe, tokLt, tokLe, tokAnd, tokOr, tokNot:
			return true
		case tokIdent:
			if isPredicateKeyword(tok.text) {
				return true
			}
			switch strings.ToLower(tok.text) {
			case "and", "or", "not":
				return true
			}
		}
	}
	return false
}

// partsSource rebuilds the original template text for error messages.
func partsSource(parts []templatePart) string {
	var sb strings.Builder
	for _, part := range parts {
		if part.isVariable {
			sb.WriteString("${")
			sb.WriteString(part.content)
			sb.WriteByte('}')
		} else {
			sb.WriteString(part.content)
		}
	}
	return sb.String()
}

// PredicateError reports why the template cannot be used as a predicate, or
// nil. Filter, Choice and Validate call it at build time so a malformed
// predicate such as "${header.a} == " fails early.
func (t *SimpleTemplate) PredicateError() error {
	if t == nil {
		return fmt.Errorf("simple template is nil")
	}
	return t.predicateErr
}

// resultAsBool converts an evaluated Simple value to a boolean.
func resultAsBool(result any) bool {
	switch v := result.(type) {
	case bool:
		return v
	case []byte:
		return resultAsBool(string(v))
	case json.Number:
		return resultAsBool(string(v))
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		switch s {
		case "true", "1", "yes":
			return true
		case "false", "0", "no", "":
			return false
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return n != 0
		}
		// Non-numeric, non-boolean strings are considered truthy.
		return s != "<nil>"
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return result != nil
}
