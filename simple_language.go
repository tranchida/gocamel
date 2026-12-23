package gocamel

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// The Simple Language implementation is split across this package:
//   simple_language.go              — types, regex globals, templates
//   simple_language_parser.go       — quote/paren-aware lexer + recursive-descent AST evaluator
//   simple_language_eval.go         — evaluateVariable entry point + chained-method helpers
//   simple_language_access.go       — bracket / dot / null-safe property access
//   simple_language_strings.go      — applyStringFunction (chained string verbs)
//   simple_language_compare.go      — toBool, checkType, containsValue, compareValues
//   simple_language_math.go         — toFloat64 + math.* numeric functions
//   simple_language_functions.go    — file:, date:, base64: function verbs
//   simple_language_processors.go   — SimpleSetBodyProcessor and friends

// SimpleLanguage represents the Simple Language expression evaluator
type SimpleLanguage struct{}

// Expression defines the interface for evaluating expressions
type Expression interface {
	Evaluate(exchange *Exchange) (interface{}, error)
	EvaluateAsString(exchange *Exchange) (string, error)
}

// ExpressionFunc is a function type that implements Expression
type ExpressionFunc func(*Exchange) (interface{}, error)

// Evaluate implements the Expression interface
func (f ExpressionFunc) Evaluate(exchange *Exchange) (interface{}, error) {
	return f(exchange)
}

// EvaluateAsString implements the Expression interface
func (f ExpressionFunc) EvaluateAsString(exchange *Exchange) (string, error) {
	result, err := f(exchange)
	if err != nil {
		return "", err
	}
	return FormatValue(result), nil
}

// SimpleTemplate is a compiled simple language expression template
type SimpleTemplate struct {
	expression string
	isLiteral  bool
	parts      []templatePart
	// predicate is the single-expression form used by EvaluateAsBool when
	// operators sit between placeholders ("${a} == 'x'"); empty otherwise.
	predicate    string
	predicateErr error // why the template cannot be used as a predicate
}

type templatePart struct {
	isVariable bool
	content    string
}

// Compiled Simple Language regex patterns.
//
// All patterns are MustCompile'd at package init time so a malformed pattern
// fails loudly at startup rather than at the first matching message.
// Because Go's init runs whenever the package is loaded, simply running
// `go test ./...` (or `go vet`/`go build`) is enough to detect a malformed
// pattern introduced by a PR — no dedicated regex test is needed.
var (
	// Null-safe dot notation: body?.field or header?.name
	nullSafeDotNotationRegex = regexp.MustCompile(`^(body|header|exchangeProperty)\?\.([a-zA-Z0-9_\-]+)(.*)$`)

	// Property access after body: body.property (for maps and structs)
	bodyPropertyRegex = regexp.MustCompile(`^body\.([a-zA-Z0-9_\-]+)(.*)$`)

	// Index access for numeric indices
	numericIndexRegex = regexp.MustCompile(`^(\d+)$`)

	// Index access for last keyword
	lastIndexRegex = regexp.MustCompile(`^last(-(\d+))?$`)
)

// ParseSimpleExpression parses a simple expression string into an Expression
func ParseSimpleExpression(expression string) (Expression, error) {
	template, err := ParseSimpleTemplate(expression)
	if err != nil {
		return nil, err
	}
	return template, nil
}

// simpleTemplateCache caches parsed templates keyed by expression text.
//
// Expressions normally come from trusted route configuration (a small, fixed
// set), but nothing stops an application from interpolating per-message text
// through the Simple language. An unbounded sync.Map would then leak one entry
// per distinct expression for the lifetime of the process. simpleCacheSize
// bounds the cache; once the cap is reached, new expressions are parsed on
// every call (the common trusted-config case keeps hitting the cache, since
// its entries were inserted first).
var simpleTemplateCache sync.Map

// MaxSimpleTemplateCacheEntries caps how many parsed Simple templates are
// memoised. 0 disables the cache entirely. Lower it for long-running processes
// that feed unbounded dynamic expressions through the Simple language; raise
// it for applications with a very large but static set of route expressions.
var MaxSimpleTemplateCacheEntries = 10_000

var simpleCacheSize atomic.Int64

var (
	simpleRegexCache     sync.Map
	simpleRegexCacheSize atomic.Int64
)

func compileSimpleRegex(pattern string) (*regexp.Regexp, error) {
	if len(pattern) > MaxSimpleInputBytes {
		return nil, fmt.Errorf("regex pattern length %d exceeds MaxSimpleInputBytes (%d)", len(pattern), MaxSimpleInputBytes)
	}
	maxEntries := MaxSimpleTemplateCacheEntries
	if maxEntries > 0 {
		if cached, ok := simpleRegexCache.Load(pattern); ok {
			return cached.(*regexp.Regexp), nil
		}
	}

	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regex pattern: %w", err)
	}

	if maxEntries > 0 {
		for {
			cur := simpleRegexCacheSize.Load()
			if cur >= int64(maxEntries) {
				break
			}
			if simpleRegexCacheSize.CompareAndSwap(cur, cur+1) {
				actual, loaded := simpleRegexCache.LoadOrStore(pattern, re)
				if loaded {
					simpleRegexCacheSize.Add(-1)
					return actual.(*regexp.Regexp), nil
				}
				break
			}
		}
	}
	return re, nil
}

func cacheSimpleTemplate(expression string, template *SimpleTemplate) {
	if MaxSimpleTemplateCacheEntries <= 0 {
		return // cache disabled
	}
	if simpleCacheSize.Load() >= int64(MaxSimpleTemplateCacheEntries) {
		// At capacity: parsing is cheap and idempotent, so simply skip the
		// insert rather than implementing eviction over sync.Map. Trusted
		// config (inserted first) stays cached; dynamic overflow pays a
		// re-parse per call instead of growing without bound.
		return
	}
	if _, loaded := simpleTemplateCache.LoadOrStore(expression, template); !loaded {
		simpleCacheSize.Add(1)
	}
}

// ParseSimpleTemplate parses a simple expression template.
//
// SECURITY: expressions larger than MaxSimpleInputBytes are rejected.
// This caps the cost of regex evaluation by the dozens of compiled patterns
// used by the simple language and prevents denial-of-service through
// crafted templates.
func ParseSimpleTemplate(expression string) (*SimpleTemplate, error) {
	if len(expression) > MaxSimpleInputBytes {
		return nil, fmt.Errorf("simple template exceeds MaxSimpleInputBytes (%d > %d)", len(expression), MaxSimpleInputBytes)
	}

	// Try reading from cache
	if val, ok := simpleTemplateCache.Load(expression); ok {
		return val.(*SimpleTemplate), nil
	}

	parts, isLiteral, err := splitSimpleTemplateParts(expression)
	if err != nil {
		return nil, err
	}

	template := &SimpleTemplate{
		expression: expression,
		isLiteral:  isLiteral,
		parts:      parts,
	}
	template.predicate, template.predicateErr = buildPredicate(parts, isLiteral)

	cacheSimpleTemplate(expression, template)
	return template, nil
}

func splitSimpleTemplateParts(expression string) ([]templatePart, bool, error) {
	var parts []templatePart
	hasPlaceholder := false
	n := len(expression)
	lastIndex := 0

	for i := 0; i < n; {
		if i+1 < n && expression[i] == '$' && expression[i+1] == '{' {
			hasPlaceholder = true
			if i > lastIndex {
				parts = append(parts, templatePart{
					isVariable: false,
					content:    expression[lastIndex:i],
				})
			}

			innerStart := i + 2
			closeIdx, err := findSimplePlaceholderEnd(expression, innerStart)
			if err != nil {
				return nil, false, err
			}

			inner := strings.TrimSpace(expression[innerStart:closeIdx])
			if inner == "" {
				return nil, false, fmt.Errorf("malformed simple template: unclosed or empty ${...} placeholder")
			}

			parts = append(parts, templatePart{
				isVariable: true,
				content:    inner,
			})
			i = closeIdx + 1
			lastIndex = i
			continue
		}
		i++
	}

	if !hasPlaceholder {
		return []templatePart{{isVariable: false, content: expression}}, true, nil
	}

	if lastIndex < n {
		parts = append(parts, templatePart{
			isVariable: false,
			content:    expression[lastIndex:],
		})
	}
	return parts, false, nil
}

func findSimplePlaceholderEnd(expr string, start int) (int, error) {
	braceDepth := 1
	inSingle := false
	inDouble := false
	n := len(expr)

	for i := start; i < n; i++ {
		ch := expr[i]
		if inSingle {
			if ch == '\\' && i+1 < n {
				i++
				continue
			}
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < n {
				i++
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}

		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '{':
			braceDepth++
		case '}':
			braceDepth--
			if braceDepth == 0 {
				return i, nil
			}
		}
	}

	return -1, fmt.Errorf("malformed simple template: unclosed or empty ${...} placeholder")
}

// Evaluate evaluates the template and returns the result
func (t *SimpleTemplate) Evaluate(exchange *Exchange) (interface{}, error) {
	if t.isLiteral {
		return t.parts[0].content, nil
	}

	// Build result from parts
	var result strings.Builder
	for _, part := range t.parts {
		if part.isVariable {
			value, err := evaluateVariable(part.content, exchange)
			if err != nil {
				return nil, err
			}
			result.WriteString(FormatValue(value))
		} else {
			result.WriteString(part.content)
		}
	}

	return result.String(), nil
}

// EvaluateValue evaluates the template like Evaluate, except that a template
// made of a single placeholder, such as "${body}", returns the value itself
// (a slice, a map...) instead of its text.
func (t *SimpleTemplate) EvaluateValue(exchange *Exchange) (any, error) {
	if len(t.parts) == 1 && t.parts[0].isVariable {
		return evaluateVariable(t.parts[0].content, exchange)
	}
	return t.Evaluate(exchange)
}

// EvaluateAsString evaluates the template and returns a string
func (t *SimpleTemplate) EvaluateAsString(exchange *Exchange) (string, error) {
	result, err := t.Evaluate(exchange)
	if err != nil {
		return "", err
	}
	return FormatValue(result), nil
}

// evaluateAsKey evaluates the template as a message key: a placeholder without
// a value is an error instead of being rendered as "<nil>".
func (t *SimpleTemplate) evaluateAsKey(exchange *Exchange) (string, error) {
	if t.isLiteral {
		return t.EvaluateAsString(exchange)
	}
	var sb strings.Builder
	for _, part := range t.parts {
		if !part.isVariable {
			sb.WriteString(part.content)
			continue
		}
		value, err := evaluateVariable(part.content, exchange)
		if err != nil {
			return "", err
		}
		if value == nil {
			return "", fmt.Errorf("simple expression ${%s} has no value", part.content)
		}
		sb.WriteString(FormatValue(value))
	}
	return sb.String(), nil
}

// EvaluateURI evaluates the template as an endpoint URI. Each placeholder is
// evaluated with the full Simple language, and the resulting value is escaped
// for its position in the URI (see uriValueEscaper), so an exchange value
// cannot inject endpoint options such as "?bufferSize=...". Nil placeholder
// values are formatted as "". Evaluation errors are returned to the caller.
func (t *SimpleTemplate) EvaluateURI(exchange *Exchange) (string, error) {
	return t.evaluateURI(exchange, false)
}

func (t *SimpleTemplate) evaluateURI(exchange *Exchange, escapeCommas bool) (string, error) {
	if t.isLiteral {
		if len(t.parts) == 0 {
			return "", nil
		}
		return t.parts[0].content, nil
	}

	var sb strings.Builder
	escaper := uriValueEscaper{escapeCommas: escapeCommas}
	for _, part := range t.parts {
		if !part.isVariable {
			sb.WriteString(part.content)
			escaper.observeLiteral(part.content)
			continue
		}
		value, err := evaluateVariable(part.content, exchange)
		if err != nil {
			return "", fmt.Errorf("simple expression ${%s}: %w", part.content, err)
		}
		strVal := ""
		if value != nil {
			strVal = FormatValue(value)
		}
		sb.WriteString(escaper.escape(strVal))
	}
	return sb.String(), nil
}

// hasLiteralURIDelimiters reports whether any literal segment outside ${...}
// placeholders contains URI structure delimiters (':', '/', '?', '#').
func (t *SimpleTemplate) hasLiteralURIDelimiters() bool {
	for _, part := range t.parts {
		if !part.isVariable && strings.ContainsAny(part.content, ":/?#") {
			return true
		}
	}
	return false
}

// evaluateAsURIListString evaluates a whole-list delegation template (such as
// "${header.targets}") without URI-escaping, treating nil values as "".
func (t *SimpleTemplate) evaluateAsURIListString(exchange *Exchange) (string, error) {
	if t.isLiteral {
		if len(t.parts) == 0 {
			return "", nil
		}
		return t.parts[0].content, nil
	}

	var sb strings.Builder
	for _, part := range t.parts {
		if !part.isVariable {
			sb.WriteString(part.content)
			continue
		}
		value, err := evaluateVariable(part.content, exchange)
		if err != nil {
			return "", fmt.Errorf("simple expression ${%s}: %w", part.content, err)
		}
		if value != nil {
			sb.WriteString(FormatValue(value))
		}
	}
	return sb.String(), nil
}

// splitCommaOutsidePlaceholders splits the template on commas that appear in
// literal segments outside ${...} placeholders, returning one trimmed
// SimpleTemplate per non-empty item.
func (t *SimpleTemplate) splitCommaOutsidePlaceholders() []*SimpleTemplate {
	var items []*SimpleTemplate
	var current []templatePart

	flush := func() {
		parts := trimTemplateItemParts(current)
		current = nil
		if len(parts) == 0 {
			return
		}
		items = append(items, &SimpleTemplate{
			isLiteral: len(parts) == 1 && !parts[0].isVariable,
			parts:     parts,
		})
	}

	for _, part := range t.parts {
		if part.isVariable {
			current = append(current, part)
			continue
		}
		segs := strings.Split(part.content, ",")
		for i, seg := range segs {
			if i > 0 {
				flush()
			}
			if seg != "" {
				current = append(current, templatePart{isVariable: false, content: seg})
			}
		}
	}
	flush()
	return items
}

func trimTemplateItemParts(parts []templatePart) []templatePart {
	if len(parts) > 0 && !parts[0].isVariable {
		parts[0].content = strings.TrimLeftFunc(parts[0].content, unicode.IsSpace)
		if parts[0].content == "" {
			parts = parts[1:]
		}
	}
	if len(parts) > 0 && !parts[len(parts)-1].isVariable {
		last := len(parts) - 1
		parts[last].content = strings.TrimRightFunc(parts[last].content, unicode.IsSpace)
		if parts[last].content == "" {
			parts = parts[:last]
		}
	}
	return parts
}

// EvaluateAsInt evaluates the template and returns an integer
func (t *SimpleTemplate) EvaluateAsInt(exchange *Exchange) (int, bool) {
	result, err := t.Evaluate(exchange)
	if err != nil {
		return 0, false
	}

	switch v := result.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		if i, err := strconv.Atoi(v); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return int(f), true
		}
	}

	return 0, false
}

// EvaluateAsBool evaluates the template as a predicate. Operators may sit
// inside a placeholder ("${header.a == 'x'}") or, as in Apache Camel, between
// placeholders ("${header.a} == 'x'").
func (t *SimpleTemplate) EvaluateAsBool(exchange *Exchange) (bool, error) {
	if t.predicateErr != nil {
		return false, t.predicateErr
	}
	if t.predicate != "" {
		result, err := evaluateVariable(t.predicate, exchange)
		if err != nil {
			return false, err
		}
		return resultAsBool(result), nil
	}
	result, err := t.Evaluate(exchange)
	if err != nil {
		return false, err
	}
	return resultAsBool(result), nil
}

// generateUUID generates a simple UUID v4
func generateUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant is 10
	return fmt.Sprintf("%x-%x-%x-%x-%x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
