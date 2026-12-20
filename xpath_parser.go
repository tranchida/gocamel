package gocamel

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file implements the lexer and recursive-descent parser for the XPath
// 1.0 expression language (https://www.w3.org/TR/xpath-10/). The evaluator
// lives in xpath_eval.go and the public API in xpath.go.

// MaxXPathExpressionLength caps the length of an XPath expression, in bytes.
var MaxXPathExpressionLength = 64 * 1024

const maxXPathParseDepth = 256

type xpTokKind int

const (
	xpEOF        xpTokKind = iota
	xpName                 // QName (may contain a prefix)
	xpPrefixStar           // prefix:*
	xpStar                 // * used as name test
	xpLiteral
	xpNumber
	xpVariable
	xpLParen
	xpRParen
	xpLBracket
	xpRBracket
	xpDot
	xpDotDot
	xpAt
	xpComma
	xpColonColon
	xpOperator // and or mod div * / // | + - = != < <= > >=
)

type xpToken struct {
	kind xpTokKind
	text string
	pos  int
}

func (t xpToken) isOp(op string) bool { return t.kind == xpOperator && t.text == op }

func tokenizeXPath(expr string) ([]xpToken, error) {
	var toks []xpToken
	i := 0
	n := len(expr)

	// precedingAllowsOperator implements the XPath 1.0 lexical disambiguation
	// rule: '*' and NCNames are operators only when a preceding token exists
	// and is not one of @, ::, (, [, , or an operator.
	precedingAllowsOperator := func() bool {
		if len(toks) == 0 {
			return false
		}
		switch toks[len(toks)-1].kind {
		case xpAt, xpColonColon, xpLParen, xpLBracket, xpComma, xpOperator:
			return false
		}
		return true
	}

	for i < n {
		ch := expr[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			i++
		case ch == '(':
			toks = append(toks, xpToken{xpLParen, "(", i})
			i++
		case ch == ')':
			toks = append(toks, xpToken{xpRParen, ")", i})
			i++
		case ch == '[':
			toks = append(toks, xpToken{xpLBracket, "[", i})
			i++
		case ch == ']':
			toks = append(toks, xpToken{xpRBracket, "]", i})
			i++
		case ch == ',':
			toks = append(toks, xpToken{xpComma, ",", i})
			i++
		case ch == '@':
			toks = append(toks, xpToken{xpAt, "@", i})
			i++
		case ch == ':' && i+1 < n && expr[i+1] == ':':
			toks = append(toks, xpToken{xpColonColon, "::", i})
			i += 2
		case ch == '.' && i+1 < n && expr[i+1] == '.':
			toks = append(toks, xpToken{xpDotDot, "..", i})
			i += 2
		case ch == '.' && (i+1 >= n || expr[i+1] < '0' || expr[i+1] > '9'):
			toks = append(toks, xpToken{xpDot, ".", i})
			i++
		case (ch >= '0' && ch <= '9') || ch == '.':
			j := i
			for j < n && expr[j] >= '0' && expr[j] <= '9' {
				j++
			}
			if j < n && expr[j] == '.' {
				j++
				for j < n && expr[j] >= '0' && expr[j] <= '9' {
					j++
				}
			}
			toks = append(toks, xpToken{xpNumber, expr[i:j], i})
			i = j
		case ch == '"' || ch == '\'':
			end := strings.IndexByte(expr[i+1:], ch)
			if end < 0 {
				return nil, fmt.Errorf("xpath: unterminated string literal at position %d", i)
			}
			toks = append(toks, xpToken{xpLiteral, expr[i+1 : i+1+end], i})
			i += end + 2
		case ch == '$':
			name, j := scanXPathQName(expr, i+1)
			if name == "" {
				return nil, fmt.Errorf("xpath: invalid variable reference at position %d", i)
			}
			toks = append(toks, xpToken{xpVariable, name, i})
			i = j
		case ch == '/':
			if i+1 < n && expr[i+1] == '/' {
				toks = append(toks, xpToken{xpOperator, "//", i})
				i += 2
			} else {
				toks = append(toks, xpToken{xpOperator, "/", i})
				i++
			}
		case ch == '|' || ch == '+' || ch == '-' || ch == '=':
			toks = append(toks, xpToken{xpOperator, string(ch), i})
			i++
		case ch == '!':
			if i+1 < n && expr[i+1] == '=' {
				toks = append(toks, xpToken{xpOperator, "!=", i})
				i += 2
			} else {
				return nil, fmt.Errorf("xpath: unexpected '!' at position %d", i)
			}
		case ch == '<' || ch == '>':
			if i+1 < n && expr[i+1] == '=' {
				toks = append(toks, xpToken{xpOperator, expr[i : i+2], i})
				i += 2
			} else {
				toks = append(toks, xpToken{xpOperator, string(ch), i})
				i++
			}
		case ch == '*':
			if precedingAllowsOperator() {
				toks = append(toks, xpToken{xpOperator, "*", i})
			} else {
				toks = append(toks, xpToken{xpStar, "*", i})
			}
			i++
		default:
			r, _ := utf8.DecodeRuneInString(expr[i:])
			if !isXMLNameStart(r) {
				return nil, fmt.Errorf("xpath: unexpected character %q at position %d", r, i)
			}
			start := i
			local, j := scanXPathNCName(expr, i)
			// prefix:* or prefix:local (a single colon, not '::')
			if j+1 < n && expr[j] == ':' && expr[j+1] != ':' {
				if expr[j+1] == '*' {
					toks = append(toks, xpToken{xpPrefixStar, local, start})
					i = j + 2
					continue
				}
				r2, _ := utf8.DecodeRuneInString(expr[j+1:])
				if isXMLNameStart(r2) {
					l2, k := scanXPathNCName(expr, j+1)
					toks = append(toks, xpToken{xpName, local + ":" + l2, start})
					i = k
					continue
				}
			}
			if precedingAllowsOperator() && (local == "and" || local == "or" || local == "mod" || local == "div") {
				toks = append(toks, xpToken{xpOperator, local, start})
			} else {
				toks = append(toks, xpToken{xpName, local, start})
			}
			i = j
		}
	}
	toks = append(toks, xpToken{xpEOF, "", n})
	return toks, nil
}

func isXMLNameStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isXMLNameChar(r rune) bool {
	return r == '_' || r == '-' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || r == '\u00B7'
}

func scanXPathNCName(s string, i int) (string, int) {
	j := i
	for j < len(s) {
		r, size := utf8.DecodeRuneInString(s[j:])
		if j == i && !isXMLNameStart(r) {
			break
		}
		if !isXMLNameChar(r) {
			break
		}
		j += size
	}
	return s[i:j], j
}

func scanXPathQName(s string, i int) (string, int) {
	local, j := scanXPathNCName(s, i)
	if local == "" {
		return "", i
	}
	if j+1 < len(s) && s[j] == ':' && s[j+1] != ':' {
		l2, k := scanXPathNCName(s, j+1)
		if l2 != "" {
			return local + ":" + l2, k
		}
	}
	return local, j
}

// ---------- AST ----------

type xpExpr interface{}

type xpBinary struct {
	op          string
	left, right xpExpr
}

type xpNegate struct{ operand xpExpr }

type xpLiteralExpr struct{ val string }

type xpNumberExpr struct{ val float64 }

type xpVarRef struct{ name string }

type xpFuncCall struct {
	name string
	args []xpExpr
}

type xpFilter struct {
	primary xpExpr
	preds   []xpExpr
}

// xpPath is a location path, optionally rooted at a filter expression.
type xpPath struct {
	filter   xpExpr // nil for a plain location path
	absolute bool
	steps    []*xpStep
}

type xpAxis int

const (
	axisChild xpAxis = iota
	axisDescendant
	axisDescendantOrSelf
	axisSelf
	axisParent
	axisAncestor
	axisAncestorOrSelf
	axisAttribute
	axisFollowingSibling
	axisPrecedingSibling
	axisFollowing
	axisPreceding
	axisNamespace
)

var xpAxisNames = map[string]xpAxis{
	"child":              axisChild,
	"descendant":         axisDescendant,
	"descendant-or-self": axisDescendantOrSelf,
	"self":               axisSelf,
	"parent":             axisParent,
	"ancestor":           axisAncestor,
	"ancestor-or-self":   axisAncestorOrSelf,
	"attribute":          axisAttribute,
	"following-sibling":  axisFollowingSibling,
	"preceding-sibling":  axisPrecedingSibling,
	"following":          axisFollowing,
	"preceding":          axisPreceding,
	"namespace":          axisNamespace,
}

func (a xpAxis) reverse() bool {
	switch a {
	case axisParent, axisAncestor, axisAncestorOrSelf, axisPrecedingSibling, axisPreceding:
		return true
	}
	return false
}

type xpTestKind int

const (
	testName      xpTestKind = iota // ns:local or local
	testAnyName                     // *
	testNSAnyName                   // prefix:*
	testNode                        // node()
	testText                        // text()
	testComment                     // comment()
	testPI                          // processing-instruction('target'?)
)

type xpNodeTest struct {
	kind  xpTestKind
	space string
	local string // local name, or PI target
}

type xpStep struct {
	axis  xpAxis
	test  xpNodeTest
	preds []xpExpr
}

// ---------- parser ----------

type xpParser struct {
	toks  []xpToken
	pos   int
	ns    map[string]string
	depth int
}

func parseXPath(expr string, namespaces map[string]string) (xpExpr, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("xpath: empty expression")
	}
	if MaxXPathExpressionLength > 0 && len(expr) > MaxXPathExpressionLength {
		return nil, fmt.Errorf("xpath: expression length %d exceeds MaxXPathExpressionLength (%d)", len(expr), MaxXPathExpressionLength)
	}
	toks, err := tokenizeXPath(expr)
	if err != nil {
		return nil, err
	}
	p := &xpParser{toks: toks, ns: namespaces}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != xpEOF {
		return nil, fmt.Errorf("xpath: unexpected token %q at position %d", p.peek().text, p.peek().pos)
	}
	return e, nil
}

func (p *xpParser) peek() xpToken { return p.toks[p.pos] }
func (p *xpParser) peekAt(k int) xpToken {
	if p.pos+k < len(p.toks) {
		return p.toks[p.pos+k]
	}
	return p.toks[len(p.toks)-1]
}
func (p *xpParser) next() xpToken {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *xpParser) expect(kind xpTokKind, what string) error {
	if p.peek().kind != kind {
		return fmt.Errorf("xpath: expected %s at position %d, got %q", what, p.peek().pos, p.peek().text)
	}
	p.next()
	return nil
}

func (p *xpParser) enter() error {
	p.depth++
	if p.depth > maxXPathParseDepth {
		return fmt.Errorf("xpath: expression nesting exceeds %d levels", maxXPathParseDepth)
	}
	return nil
}

func (p *xpParser) parseExpr() (xpExpr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.parseBinary(0)
}

var xpPrecedence = [][]string{
	{"or"},
	{"and"},
	{"=", "!="},
	{"<", "<=", ">", ">="},
	{"+", "-"},
	{"*", "div", "mod"},
}

func (p *xpParser) parseBinary(level int) (xpExpr, error) {
	if level == len(xpPrecedence) {
		return p.parseUnary()
	}
	left, err := p.parseBinary(level + 1)
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		matched := false
		if t.kind == xpOperator {
			for _, op := range xpPrecedence[level] {
				if t.text == op {
					matched = true
					break
				}
			}
		}
		if !matched {
			return left, nil
		}
		p.next()
		right, err := p.parseBinary(level + 1)
		if err != nil {
			return nil, err
		}
		left = &xpBinary{op: t.text, left: left, right: right}
	}
}

func (p *xpParser) parseUnary() (xpExpr, error) {
	if p.peek().isOp("-") {
		p.next()
		if err := p.enter(); err != nil {
			return nil, err
		}
		defer func() { p.depth-- }()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &xpNegate{operand: operand}, nil
	}
	return p.parseUnion()
}

func (p *xpParser) parseUnion() (xpExpr, error) {
	left, err := p.parsePathExpr()
	if err != nil {
		return nil, err
	}
	for p.peek().isOp("|") {
		p.next()
		right, err := p.parsePathExpr()
		if err != nil {
			return nil, err
		}
		left = &xpBinary{op: "|", left: left, right: right}
	}
	return left, nil
}

func isXPathNodeType(name string) bool {
	switch name {
	case "node", "text", "comment", "processing-instruction":
		return true
	}
	return false
}

// startsFilterExpr reports whether the current token begins a FilterExpr
// (primary expression) rather than a location path.
func (p *xpParser) startsFilterExpr() bool {
	t := p.peek()
	switch t.kind {
	case xpVariable, xpLParen, xpLiteral, xpNumber:
		return true
	case xpName:
		return p.peekAt(1).kind == xpLParen && !isXPathNodeType(t.text)
	}
	return false
}

func (p *xpParser) startsStep() bool {
	switch p.peek().kind {
	case xpName, xpStar, xpPrefixStar, xpDot, xpDotDot, xpAt:
		return true
	}
	return false
}

func (p *xpParser) parsePathExpr() (xpExpr, error) {
	if p.startsFilterExpr() {
		primary, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		var preds []xpExpr
		for p.peek().kind == xpLBracket {
			pred, err := p.parsePredicate()
			if err != nil {
				return nil, err
			}
			preds = append(preds, pred)
		}
		var filter xpExpr = primary
		if len(preds) > 0 {
			filter = &xpFilter{primary: primary, preds: preds}
		}
		if p.peek().isOp("/") || p.peek().isOp("//") {
			path := &xpPath{filter: filter}
			if err := p.parseRelativePath(path, true); err != nil {
				return nil, err
			}
			return path, nil
		}
		return filter, nil
	}

	path := &xpPath{}
	switch {
	case p.peek().isOp("/"):
		p.next()
		path.absolute = true
		if !p.startsStep() {
			return path, nil
		}
		if err := p.parseRelativePath(path, false); err != nil {
			return nil, err
		}
	case p.peek().isOp("//"):
		path.absolute = true
		if err := p.parseRelativePath(path, true); err != nil {
			return nil, err
		}
	default:
		if !p.startsStep() {
			t := p.peek()
			if t.kind == xpEOF {
				return nil, fmt.Errorf("xpath: unexpected end of expression")
			}
			return nil, fmt.Errorf("xpath: unexpected token %q at position %d", t.text, t.pos)
		}
		if err := p.parseRelativePath(path, false); err != nil {
			return nil, err
		}
	}
	return path, nil
}

// parseRelativePath parses steps into path. When leadingSep is true, the
// path starts with a '/' or '//' separator that must be consumed first.
func (p *xpParser) parseRelativePath(path *xpPath, leadingSep bool) error {
	first := !leadingSep
	for {
		if !first {
			switch {
			case p.peek().isOp("/"):
				p.next()
			case p.peek().isOp("//"):
				p.next()
				path.steps = append(path.steps, &xpStep{axis: axisDescendantOrSelf, test: xpNodeTest{kind: testNode}})
			default:
				return nil
			}
		}
		first = false
		step, err := p.parseStep()
		if err != nil {
			return err
		}
		path.steps = append(path.steps, step)
	}
}

func (p *xpParser) parseStep() (*xpStep, error) {
	t := p.peek()
	switch t.kind {
	case xpDot:
		p.next()
		return &xpStep{axis: axisSelf, test: xpNodeTest{kind: testNode}}, nil
	case xpDotDot:
		p.next()
		return &xpStep{axis: axisParent, test: xpNodeTest{kind: testNode}}, nil
	}

	axis := axisChild
	if t.kind == xpAt {
		p.next()
		axis = axisAttribute
	} else if t.kind == xpName && p.peekAt(1).kind == xpColonColon {
		a, ok := xpAxisNames[t.text]
		if !ok {
			return nil, fmt.Errorf("xpath: unknown axis %q at position %d", t.text, t.pos)
		}
		axis = a
		p.next()
		p.next()
	}

	test, err := p.parseNodeTest()
	if err != nil {
		return nil, err
	}
	step := &xpStep{axis: axis, test: test}
	for p.peek().kind == xpLBracket {
		pred, err := p.parsePredicate()
		if err != nil {
			return nil, err
		}
		step.preds = append(step.preds, pred)
	}
	return step, nil
}

func (p *xpParser) parseNodeTest() (xpNodeTest, error) {
	t := p.next()
	switch t.kind {
	case xpStar:
		return xpNodeTest{kind: testAnyName}, nil
	case xpPrefixStar:
		uri, ok := p.ns[t.text]
		if !ok {
			return xpNodeTest{}, fmt.Errorf("xpath: undeclared namespace prefix %q", t.text)
		}
		return xpNodeTest{kind: testNSAnyName, space: uri}, nil
	case xpName:
		if isXPathNodeType(t.text) && p.peek().kind == xpLParen {
			p.next()
			test := xpNodeTest{}
			switch t.text {
			case "node":
				test.kind = testNode
			case "text":
				test.kind = testText
			case "comment":
				test.kind = testComment
			case "processing-instruction":
				test.kind = testPI
				if p.peek().kind == xpLiteral {
					test.local = p.next().text
				}
			}
			if err := p.expect(xpRParen, "')'"); err != nil {
				return xpNodeTest{}, err
			}
			return test, nil
		}
		space, local, err := p.resolveQName(t.text)
		if err != nil {
			return xpNodeTest{}, err
		}
		return xpNodeTest{kind: testName, space: space, local: local}, nil
	}
	return xpNodeTest{}, fmt.Errorf("xpath: expected a node test at position %d, got %q", t.pos, t.text)
}

func (p *xpParser) resolveQName(qname string) (string, string, error) {
	prefix, local, found := strings.Cut(qname, ":")
	if !found {
		return "", qname, nil
	}
	if prefix == "xml" {
		return xmlNamespaceURI, local, nil
	}
	uri, ok := p.ns[prefix]
	if !ok {
		return "", "", fmt.Errorf("xpath: undeclared namespace prefix %q", prefix)
	}
	return uri, local, nil
}

func (p *xpParser) parsePredicate() (xpExpr, error) {
	if err := p.expect(xpLBracket, "'['"); err != nil {
		return nil, err
	}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(xpRBracket, "']'"); err != nil {
		return nil, err
	}
	return e, nil
}

func (p *xpParser) parsePrimary() (xpExpr, error) {
	t := p.next()
	switch t.kind {
	case xpVariable:
		return &xpVarRef{name: t.text}, nil
	case xpLiteral:
		return &xpLiteralExpr{val: t.text}, nil
	case xpNumber:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, fmt.Errorf("xpath: invalid number %q", t.text)
		}
		return &xpNumberExpr{val: f}, nil
	case xpLParen:
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expect(xpRParen, "')'"); err != nil {
			return nil, err
		}
		return e, nil
	case xpName:
		if err := p.expect(xpLParen, "'('"); err != nil {
			return nil, err
		}
		call := &xpFuncCall{name: t.text}
		if p.peek().kind != xpRParen {
			for {
				arg, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				call.args = append(call.args, arg)
				if p.peek().kind != xpComma {
					break
				}
				p.next()
			}
		}
		if err := p.expect(xpRParen, "')'"); err != nil {
			return nil, err
		}
		if err := checkXPathFunction(call); err != nil {
			return nil, err
		}
		return call, nil
	}
	return nil, fmt.Errorf("xpath: unexpected token %q at position %d", t.text, t.pos)
}
