package gocamel

import (
	"fmt"
	"io"
	"maps"
	"strings"
)

// Predicate is a boolean condition evaluated against an exchange. It is
// accepted by Filter, Validate and Choice().WhenPredicate. XPathExpression
// implements it with XPath boolean() semantics.
type Predicate interface {
	Matches(exchange *Exchange) (bool, error)
}

// PredicateFunc adapts a function to the Predicate interface.
type PredicateFunc func(*Exchange) (bool, error)

// Matches implements Predicate.
func (f PredicateFunc) Matches(exchange *Exchange) (bool, error) { return f(exchange) }

// XPathResultType selects how Evaluate converts an XPath result.
type XPathResultType int

const (
	// XPathResultAuto returns strings, numbers (float64) and booleans as is.
	// A node-set becomes nil when empty, the string-value of its node when it
	// holds one node, and a []string of string-values otherwise.
	XPathResultAuto XPathResultType = iota
	// XPathResultString converts the result with the XPath string() function.
	XPathResultString
	// XPathResultNumber converts the result with the XPath number() function (float64).
	XPathResultNumber
	// XPathResultBoolean converts the result with the XPath boolean() function.
	XPathResultBoolean
	// XPathResultNodes returns the string-value of every selected node ([]string).
	XPathResultNodes
	// XPathResultXML returns every selected node serialized as XML ([]string).
	// Element fragments carry the namespace declarations in scope.
	XPathResultXML
)

// XPathOption configures an XPathExpression.
type XPathOption func(*XPathExpression)

// XPathNamespace binds a prefix usable in the expression to a namespace URI.
// XPath 1.0 has no default namespace: elements in a namespace must always be
// selected through a prefix.
func XPathNamespace(prefix, uri string) XPathOption {
	return func(e *XPathExpression) {
		if e.namespaces == nil {
			e.namespaces = map[string]string{}
		}
		e.namespaces[prefix] = uri
	}
}

// XPathNamespaces binds several prefixes at once.
func XPathNamespaces(namespaces map[string]string) XPathOption {
	return func(e *XPathExpression) {
		if e.namespaces == nil {
			e.namespaces = map[string]string{}
		}
		maps.Copy(e.namespaces, namespaces)
	}
}

// XPathResult sets the result type returned by Evaluate.
func XPathResult(t XPathResultType) XPathOption {
	return func(e *XPathExpression) { e.resultType = t }
}

// XPathHeader evaluates the expression against the XML held in the given
// header instead of the message body.
func XPathHeader(name string) XPathOption {
	return func(e *XPathExpression) { e.headerName = name }
}

// XPathExpression is a compiled XPath 1.0 expression evaluated against the
// XML payload of an exchange (body by default). It implements Expression and
// Predicate, and is safe for concurrent use.
//
// Variables ($name) resolve to the message header of that name, then to the
// exchange property of that name.
//
// Supported: all XPath 1.0 axes except namespace::, abbreviations (//, ., ..,
// @, *), predicates, operators and the core function library (except id()),
// plus the convenience functions ends-with(), upper-case() and lower-case().
type XPathExpression struct {
	expr       string
	namespaces map[string]string
	resultType XPathResultType
	headerName string
	compiled   xpExpr
	err        error
}

// XPath compiles an XPath expression. A compilation error does not panic: it
// is reported by Validate (route build time) and by every evaluation.
//
// Example:
//
//	gocamel.XPath("/order[@priority='high']")
//	gocamel.XPath("count(//o:item)", gocamel.XPathNamespace("o", "urn:orders"))
func XPath(expr string, opts ...XPathOption) *XPathExpression {
	e := &XPathExpression{expr: expr}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	e.compiled, e.err = parseXPath(expr, e.namespaces)
	if e.err != nil {
		e.err = fmt.Errorf("invalid xpath %q: %w", expr, e.err)
	}
	return e
}

// CompileXPath is like XPath but returns the compilation error directly.
func CompileXPath(expr string, opts ...XPathOption) (*XPathExpression, error) {
	e := XPath(expr, opts...)
	if e.err != nil {
		return nil, e.err
	}
	return e, nil
}

// String returns the source expression.
func (e *XPathExpression) String() string {
	if e == nil {
		return "<nil>"
	}
	return e.expr
}

// Validate implements Validator; it reports compilation errors.
func (e *XPathExpression) Validate() error {
	if e == nil {
		return fmt.Errorf("xpath: nil expression")
	}
	return e.err
}

// evaluateRaw evaluates the expression and returns the raw XPath value.
func (e *XPathExpression) evaluateRaw(exchange *Exchange) (any, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	if exchange == nil {
		return nil, fmt.Errorf("xpath: nil exchange")
	}
	var source any
	if e.headerName != "" {
		v, ok := exchange.GetIn().GetHeader(e.headerName)
		if !ok {
			return nil, fmt.Errorf("xpath: header %q not found", e.headerName)
		}
		source = v
	} else {
		source, err := cacheStreamBody(exchange.GetIn())
		if err != nil {
			return nil, fmt.Errorf("xpath: %w", err)
		}
		return e.evaluateSource(source, exchangeXPathVariables(exchange))
	}
	return e.evaluateSource(source, exchangeXPathVariables(exchange))
}

func (e *XPathExpression) evaluateSource(source any, vars func(string) (any, bool)) (any, error) {
	data, err := xmlSourceBytes(source)
	if err != nil {
		return nil, fmt.Errorf("xpath: %w", err)
	}
	doc, err := parseXMLDocument(data)
	if err != nil {
		return nil, fmt.Errorf("xpath: %w", err)
	}
	env := &xpEnv{vars: vars}
	return env.eval(e.compiled, xpContext{node: doc, pos: 1, size: 1})
}

// cacheStreamBody replaces an io.Reader body by its bytes, so evaluating an
// expression does not consume the payload for the next processors.
func cacheStreamBody(m *Message) (any, error) {
	body := m.GetBody()
	r, ok := body.(io.Reader)
	if !ok {
		return body, nil
	}
	b, err := ReadLimited(r, DefaultMaxBodySize)
	if err != nil {
		return nil, err
	}
	m.SetBody(b)
	return b, nil
}

func exchangeXPathVariables(exchange *Exchange) func(string) (any, bool) {
	return func(name string) (any, bool) {
		if v, ok := exchange.GetIn().GetHeader(name); ok {
			return v, true
		}
		return exchange.GetProperty(name)
	}
}

// Evaluate implements Expression. The result is converted according to the
// configured XPathResultType.
func (e *XPathExpression) Evaluate(exchange *Exchange) (any, error) {
	v, err := e.evaluateRaw(exchange)
	if err != nil {
		return nil, err
	}
	return convertXPathResult(v, e.resultType), nil
}

// EvaluateAsString implements Expression using the XPath string() function.
func (e *XPathExpression) EvaluateAsString(exchange *Exchange) (string, error) {
	v, err := e.evaluateRaw(exchange)
	if err != nil {
		return "", err
	}
	return xpToString(v), nil
}

// Matches implements Predicate using the XPath boolean() function: a
// non-empty node-set, a non-empty string, a non-zero number or true matches.
func (e *XPathExpression) Matches(exchange *Exchange) (bool, error) {
	v, err := e.evaluateRaw(exchange)
	if err != nil {
		return false, err
	}
	return xpToBool(v), nil
}

// Split evaluates the expression and returns each selected node serialized
// as XML (elements) or as its string-value (other nodes), as a []string. Its
// signature matches RouteBuilder.Split:
//
//	Split(gocamel.XPath("//order/item").Split)
//
// Prefer RouteBuilder.SplitXPath, which reports compilation errors at build time.
func (e *XPathExpression) Split(exchange *Exchange) (any, error) {
	v, err := e.evaluateRaw(exchange)
	if err != nil {
		return nil, err
	}
	ns, ok := v.(xpNodeSet)
	if !ok {
		return nil, fmt.Errorf("xpath: split expression %q must select nodes", e.expr)
	}
	return convertXPathResult(ns, XPathResultXML), nil
}

// EvaluateXPath compiles and evaluates an XPath expression against an XML
// document given as string, []byte or io.Reader.
func EvaluateXPath(expr string, source any, opts ...XPathOption) (any, error) {
	e, err := CompileXPath(expr, opts...)
	if err != nil {
		return nil, err
	}
	v, err := e.evaluateSource(source, nil)
	if err != nil {
		return nil, err
	}
	return convertXPathResult(v, e.resultType), nil
}

func convertXPathResult(v any, t XPathResultType) any {
	switch t {
	case XPathResultString:
		return xpToString(v)
	case XPathResultNumber:
		return xpToNumber(v)
	case XPathResultBoolean:
		return xpToBool(v)
	case XPathResultNodes, XPathResultXML:
		ns, ok := v.(xpNodeSet)
		if !ok {
			return []string{xpToString(v)}
		}
		out := make([]string, len(ns))
		for i, n := range ns {
			if t == XPathResultXML {
				out[i] = serializeXMLNode(n)
			} else {
				out[i] = n.stringValue()
			}
		}
		return out
	}
	ns, ok := v.(xpNodeSet)
	if !ok {
		return v
	}
	switch len(ns) {
	case 0:
		return nil
	case 1:
		return ns[0].stringValue()
	}
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.stringValue()
	}
	return out
}

// SplitXPath begins a Split EIP block that emits one exchange per node
// selected by the XPath expression. Element nodes are emitted as
// self-contained XML fragments (string), other nodes as their string-value.
//
// Example:
//
//	From("direct:orders").
//	    SplitXPath("/orders/order").
//	        To("direct:order").
//	    End()
func (b *RouteBuilder) SplitXPath(expr string, opts ...XPathOption) *SplitDefinition {
	x := XPath(expr, opts...)
	if err := x.Validate(); err != nil {
		b.recordErr(fmt.Errorf("SplitXPath: %w", err))
	}
	return b.Split(x.Split)
}

// compileSimpleXPath compiles the parameter of a Simple Language
// ${xpath:...} call. Forms: ${xpath:/path}, ${xpath:'expression with spaces'}
// and ${xpath:header.Name:/path}.
func compileSimpleXPath(param string) (*XPathExpression, error) {
	var opts []XPathOption
	if rest, ok := strings.CutPrefix(param, "header."); ok {
		if name, expr, found := strings.Cut(rest, ":"); found && name != "" {
			opts = append(opts, XPathHeader(name))
			param = expr
		}
	}
	param = unquoteSimpleXPath(strings.TrimSpace(param))
	if param == "" {
		return nil, fmt.Errorf("xpath: empty expression")
	}
	return CompileXPath(param, opts...)
}

func unquoteSimpleXPath(s string) string {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		inner := s[1 : len(s)-1]
		q := string(s[0])
		inner = strings.ReplaceAll(inner, `\`+q, q)
		return strings.ReplaceAll(inner, `\\`, `\`)
	}
	return s
}
