package gocamel

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file implements the XPath 1.0 evaluator over the xmlNode tree.

// MaxXPathNodeVisits caps the number of nodes a single XPath evaluation may
// visit, protecting routes from combinatorial expressions such as //*//*//*.
var MaxXPathNodeVisits = 10_000_000

// xpNodeSet is a node-set kept in document order without duplicates.
type xpNodeSet []*xmlNode

type xpEnv struct {
	visits int
	vars   func(name string) (any, bool)
}

type xpContext struct {
	node *xmlNode
	pos  int
	size int
}

func (env *xpEnv) visit() error {
	env.visits++
	if MaxXPathNodeVisits > 0 && env.visits > MaxXPathNodeVisits {
		return fmt.Errorf("xpath: evaluation exceeded MaxXPathNodeVisits (%d)", MaxXPathNodeVisits)
	}
	return nil
}

func (env *xpEnv) eval(e xpExpr, ctx xpContext) (any, error) {
	switch x := e.(type) {
	case *xpLiteralExpr:
		return x.val, nil
	case *xpNumberExpr:
		return x.val, nil
	case *xpVarRef:
		return env.variable(x.name)
	case *xpNegate:
		v, err := env.eval(x.operand, ctx)
		if err != nil {
			return nil, err
		}
		return -xpToNumber(v), nil
	case *xpBinary:
		return env.evalBinary(x, ctx)
	case *xpFuncCall:
		return env.callFunction(x, ctx)
	case *xpFilter:
		v, err := env.eval(x.primary, ctx)
		if err != nil {
			return nil, err
		}
		ns, ok := v.(xpNodeSet)
		if !ok {
			return nil, fmt.Errorf("xpath: predicate applied to a non node-set value")
		}
		for _, pred := range x.preds {
			ns, err = env.applyPredicate(ns, pred)
			if err != nil {
				return nil, err
			}
		}
		return ns, nil
	case *xpPath:
		return env.evalPath(x, ctx)
	}
	return nil, fmt.Errorf("xpath: unsupported expression node %T", e)
}

func (env *xpEnv) variable(name string) (any, error) {
	if env.vars == nil {
		return nil, fmt.Errorf("xpath: undefined variable $%s", name)
	}
	v, ok := env.vars(name)
	if !ok {
		return nil, fmt.Errorf("xpath: undefined variable $%s", name)
	}
	switch t := v.(type) {
	case nil:
		return "", nil
	case string, bool, float64, xpNodeSet:
		return t, nil
	case []byte:
		return string(t), nil
	case int:
		return float64(t), nil
	case int8:
		return float64(t), nil
	case int16:
		return float64(t), nil
	case int32:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case uint:
		return float64(t), nil
	case uint8:
		return float64(t), nil
	case uint16:
		return float64(t), nil
	case uint32:
		return float64(t), nil
	case uint64:
		return float64(t), nil
	case float32:
		return float64(t), nil
	default:
		return FormatValue(t), nil
	}
}

func (env *xpEnv) evalBinary(x *xpBinary, ctx xpContext) (any, error) {
	switch x.op {
	case "or", "and":
		l, err := env.eval(x.left, ctx)
		if err != nil {
			return nil, err
		}
		lb := xpToBool(l)
		if x.op == "or" && lb {
			return true, nil
		}
		if x.op == "and" && !lb {
			return false, nil
		}
		r, err := env.eval(x.right, ctx)
		if err != nil {
			return nil, err
		}
		return xpToBool(r), nil
	}

	l, err := env.eval(x.left, ctx)
	if err != nil {
		return nil, err
	}
	r, err := env.eval(x.right, ctx)
	if err != nil {
		return nil, err
	}
	switch x.op {
	case "|":
		ln, ok1 := l.(xpNodeSet)
		rn, ok2 := r.(xpNodeSet)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("xpath: union operands must be node-sets")
		}
		return xpUnion(ln, rn), nil
	case "+":
		return xpToNumber(l) + xpToNumber(r), nil
	case "-":
		return xpToNumber(l) - xpToNumber(r), nil
	case "*":
		return xpToNumber(l) * xpToNumber(r), nil
	case "div":
		return xpToNumber(l) / xpToNumber(r), nil
	case "mod":
		return math.Mod(xpToNumber(l), xpToNumber(r)), nil
	case "=", "!=", "<", "<=", ">", ">=":
		return xpCompare(x.op, l, r), nil
	}
	return nil, fmt.Errorf("xpath: unsupported operator %q", x.op)
}

func xpUnion(a, b xpNodeSet) xpNodeSet {
	seen := make(map[*xmlNode]struct{}, len(a)+len(b))
	out := make(xpNodeSet, 0, len(a)+len(b))
	for _, set := range []xpNodeSet{a, b} {
		for _, n := range set {
			if _, ok := seen[n]; !ok {
				seen[n] = struct{}{}
				out = append(out, n)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}

// xpCompare implements the XPath 1.0 comparison rules (section 3.4).
func xpCompare(op string, l, r any) bool {
	ln, lIsSet := l.(xpNodeSet)
	rn, rIsSet := r.(xpNodeSet)
	switch {
	case lIsSet && rIsSet:
		return xpCompareSets(op, ln, rn)
	case lIsSet:
		return xpCompareSetWith(op, ln, r, false)
	case rIsSet:
		return xpCompareSetWith(op, rn, l, true)
	}
	return xpCompareAtomic(op, l, r)
}

// xpCompareSets reports whether a node of l and a node of r satisfy op. It is
// linear in the size of the sets: comparing every pair would let a small
// document ("//a = //b" on a few hundred KB) keep a CPU busy for seconds.
func xpCompareSets(op string, l, r xpNodeSet) bool {
	if len(l) == 0 || len(r) == 0 {
		return false
	}
	switch op {
	case "=":
		values := make(map[string]struct{}, len(l))
		for _, n := range l {
			values[n.stringValue()] = struct{}{}
		}
		for _, n := range r {
			if _, ok := values[n.stringValue()]; ok {
				return true
			}
		}
		return false
	case "!=":
		// Two nodes differ unless all the values of both sets are the same.
		first := l[0].stringValue()
		differs := func(n *xmlNode) bool { return n.stringValue() != first }
		return slices.ContainsFunc(l, differs) || slices.ContainsFunc(r, differs)
	}
	lmin, lmax, lok := xpNumberBounds(l)
	rmin, rmax, rok := xpNumberBounds(r)
	if !lok || !rok {
		return false
	}
	switch op {
	case "<", "<=":
		return xpCompareAtomic(op, lmin, rmax)
	default: // ">", ">="
		return xpCompareAtomic(op, lmax, rmin)
	}
}

// xpNumberBounds returns the smallest and largest numeric values of the set,
// ignoring the nodes that are not numbers (NaN never compares true).
func xpNumberBounds(set xpNodeSet) (lowest, highest float64, ok bool) {
	for _, n := range set {
		f := xpStringToNumber(n.stringValue())
		if math.IsNaN(f) {
			continue
		}
		if !ok {
			lowest, highest, ok = f, f, true
			continue
		}
		lowest, highest = min(lowest, f), max(highest, f)
	}
	return lowest, highest, ok
}

func xpCompareSetWith(op string, set xpNodeSet, other any, swapped bool) bool {
	if b, ok := other.(bool); ok {
		if swapped {
			return xpCompareAtomic(op, b, len(set) > 0)
		}
		return xpCompareAtomic(op, len(set) > 0, b)
	}
	for _, n := range set {
		var v any = n.stringValue()
		if _, isNum := other.(float64); isNum {
			v = xpStringToNumber(n.stringValue())
		}
		var res bool
		if swapped {
			res = xpCompareAtomic(op, other, v)
		} else {
			res = xpCompareAtomic(op, v, other)
		}
		if res {
			return true
		}
	}
	return false
}

func xpCompareAtomic(op string, l, r any) bool {
	if op == "=" || op == "!=" {
		var eq bool
		_, lb := l.(bool)
		_, rb := r.(bool)
		_, lf := l.(float64)
		_, rf := r.(float64)
		switch {
		case lb || rb:
			eq = xpToBool(l) == xpToBool(r)
		case lf || rf:
			eq = xpToNumber(l) == xpToNumber(r)
		default:
			eq = xpToString(l) == xpToString(r)
		}
		if op == "=" {
			return eq
		}
		return !eq
	}
	a, b := xpToNumber(l), xpToNumber(r)
	switch op {
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}

// ---------- conversions ----------

func xpToBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0 && !math.IsNaN(t)
	case string:
		return t != ""
	case xpNodeSet:
		return len(t) > 0
	}
	return false
}

func xpToNumber(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case bool:
		if t {
			return 1
		}
		return 0
	case string:
		return xpStringToNumber(t)
	case xpNodeSet:
		return xpStringToNumber(xpToString(t))
	}
	return math.NaN()
}

func xpStringToNumber(s string) float64 {
	s = strings.Trim(s, " \t\r\n")
	if s == "" {
		return math.NaN()
	}
	body := strings.TrimPrefix(s, "-")
	digits, dot := 0, 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == '.':
			dot++
		default:
			return math.NaN()
		}
	}
	if digits == 0 || dot > 1 {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func xpToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		return xpNumberToString(t)
	case xpNodeSet:
		if len(t) == 0 {
			return ""
		}
		return t[0].stringValue()
	}
	return ""
}

func xpNumberToString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// ---------- location paths ----------

func xpRootOf(n *xmlNode) *xmlNode {
	for n.parent != nil {
		n = n.parent
	}
	return n
}

func (env *xpEnv) evalPath(x *xpPath, ctx xpContext) (any, error) {
	var current xpNodeSet
	switch {
	case x.filter != nil:
		v, err := env.eval(x.filter, ctx)
		if err != nil {
			return nil, err
		}
		ns, ok := v.(xpNodeSet)
		if !ok {
			return nil, fmt.Errorf("xpath: path applied to a non node-set value")
		}
		current = ns
	case x.absolute:
		current = xpNodeSet{xpRootOf(ctx.node)}
	default:
		current = xpNodeSet{ctx.node}
	}

	for _, step := range x.steps {
		next, err := env.evalStep(step, current)
		if err != nil {
			return nil, err
		}
		current = next
		if len(current) == 0 {
			break
		}
	}
	return current, nil
}

func (env *xpEnv) evalStep(step *xpStep, input xpNodeSet) (xpNodeSet, error) {
	seen := map[*xmlNode]struct{}{}
	var out xpNodeSet
	for _, n := range input {
		var matched xpNodeSet
		var err error
		xpAxisWalk(step.axis, n, func(c *xmlNode) bool {
			if err = env.visit(); err != nil {
				return false
			}
			if xpMatchTest(step.axis, step.test, c) {
				matched = append(matched, c)
			}
			return true
		})
		if err != nil {
			return nil, err
		}
		for _, pred := range step.preds {
			matched, err = env.applyPredicate(matched, pred)
			if err != nil {
				return nil, err
			}
		}
		for _, m := range matched {
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				out = append(out, m)
			}
		}
	}
	if len(input) > 1 || step.axis.reverse() {
		sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	}
	return out, nil
}

// applyPredicate filters nodes (given in axis order) with a predicate.
func (env *xpEnv) applyPredicate(nodes xpNodeSet, pred xpExpr) (xpNodeSet, error) {
	var out xpNodeSet
	size := len(nodes)
	for i, n := range nodes {
		v, err := env.eval(pred, xpContext{node: n, pos: i + 1, size: size})
		if err != nil {
			return nil, err
		}
		keep := false
		if f, ok := v.(float64); ok {
			keep = f == float64(i+1)
		} else {
			keep = xpToBool(v)
		}
		if keep {
			out = append(out, n)
		}
	}
	return out, nil
}

func xpMatchTest(axis xpAxis, test xpNodeTest, n *xmlNode) bool {
	principal := xmlElementNode
	if axis == axisAttribute {
		principal = xmlAttributeNode
	}
	switch test.kind {
	case testNode:
		return true
	case testText:
		return n.typ == xmlTextNode
	case testComment:
		return n.typ == xmlCommentNode
	case testPI:
		return n.typ == xmlPINode && (test.local == "" || test.local == n.local)
	case testAnyName:
		return n.typ == principal
	case testNSAnyName:
		return n.typ == principal && n.space == test.space
	case testName:
		return n.typ == principal && n.local == test.local && n.space == test.space
	}
	return false
}

// xpAxisWalk calls fn for every node of the axis, in axis order (reverse
// document order for reverse axes). It stops when fn returns false.
func xpAxisWalk(axis xpAxis, n *xmlNode, fn func(*xmlNode) bool) {
	switch axis {
	case axisSelf:
		fn(n)
	case axisChild:
		if n.typ == xmlAttributeNode {
			return
		}
		for _, c := range n.children {
			if !fn(c) {
				return
			}
		}
	case axisDescendant:
		if n.typ != xmlAttributeNode {
			xpWalkDescendants(n, fn)
		}
	case axisDescendantOrSelf:
		if !fn(n) {
			return
		}
		if n.typ != xmlAttributeNode {
			xpWalkDescendants(n, fn)
		}
	case axisParent:
		if n.parent != nil {
			fn(n.parent)
		}
	case axisAncestor:
		for p := n.parent; p != nil; p = p.parent {
			if !fn(p) {
				return
			}
		}
	case axisAncestorOrSelf:
		for p := n; p != nil; p = p.parent {
			if !fn(p) {
				return
			}
		}
	case axisAttribute:
		for _, a := range n.attrs {
			if !fn(a) {
				return
			}
		}
	case axisFollowingSibling:
		if n.parent == nil || n.typ == xmlAttributeNode {
			return
		}
		sibs := n.parent.children
		for i := xpIndexOf(sibs, n) + 1; i < len(sibs); i++ {
			if !fn(sibs[i]) {
				return
			}
		}
	case axisPrecedingSibling:
		if n.parent == nil || n.typ == xmlAttributeNode {
			return
		}
		sibs := n.parent.children
		for i := xpIndexOf(sibs, n) - 1; i >= 0; i-- {
			if !fn(sibs[i]) {
				return
			}
		}
	case axisFollowing:
		cur := n
		if n.typ == xmlAttributeNode {
			// Descendants of the owner element follow its attributes.
			if !xpWalkDescendants(n.parent, fn) {
				return
			}
			cur = n.parent
		}
		for ; cur != nil && cur.parent != nil; cur = cur.parent {
			sibs := cur.parent.children
			for i := xpIndexOf(sibs, cur) + 1; i < len(sibs); i++ {
				if !fn(sibs[i]) || !xpWalkDescendants(sibs[i], fn) {
					return
				}
			}
		}
	case axisPreceding:
		cur := n
		if n.typ == xmlAttributeNode {
			cur = n.parent
		}
		for ; cur != nil && cur.parent != nil; cur = cur.parent {
			sibs := cur.parent.children
			for i := xpIndexOf(sibs, cur) - 1; i >= 0; i-- {
				if !xpWalkDescendantsReverse(sibs[i], fn) || !fn(sibs[i]) {
					return
				}
			}
		}
	case axisNamespace:
		// Namespace nodes are not modelled; the axis is always empty.
	}
}

func xpIndexOf(nodes []*xmlNode, n *xmlNode) int {
	for i, c := range nodes {
		if c == n {
			return i
		}
	}
	return -1
}

func xpWalkDescendants(n *xmlNode, fn func(*xmlNode) bool) bool {
	for _, c := range n.children {
		if !fn(c) {
			return false
		}
		if !xpWalkDescendants(c, fn) {
			return false
		}
	}
	return true
}

func xpWalkDescendantsReverse(n *xmlNode, fn func(*xmlNode) bool) bool {
	for i := len(n.children) - 1; i >= 0; i-- {
		c := n.children[i]
		if !xpWalkDescendantsReverse(c, fn) {
			return false
		}
		if !fn(c) {
			return false
		}
	}
	return true
}

// ---------- functions ----------

type xpFuncSpec struct {
	min, max int // max < 0 means unbounded
}

var xpFunctions = map[string]xpFuncSpec{
	"last":             {0, 0},
	"position":         {0, 0},
	"count":            {1, 1},
	"local-name":       {0, 1},
	"namespace-uri":    {0, 1},
	"name":             {0, 1},
	"string":           {0, 1},
	"concat":           {2, -1},
	"starts-with":      {2, 2},
	"ends-with":        {2, 2},
	"contains":         {2, 2},
	"substring-before": {2, 2},
	"substring-after":  {2, 2},
	"substring":        {2, 3},
	"string-length":    {0, 1},
	"normalize-space":  {0, 1},
	"translate":        {3, 3},
	"upper-case":       {1, 1},
	"lower-case":       {1, 1},
	"boolean":          {1, 1},
	"not":              {1, 1},
	"true":             {0, 0},
	"false":            {0, 0},
	"lang":             {1, 1},
	"number":           {0, 1},
	"sum":              {1, 1},
	"floor":            {1, 1},
	"ceiling":          {1, 1},
	"round":            {1, 1},
}

func checkXPathFunction(call *xpFuncCall) error {
	spec, ok := xpFunctions[call.name]
	if !ok {
		return fmt.Errorf("xpath: unknown function %s()", call.name)
	}
	n := len(call.args)
	if n < spec.min || (spec.max >= 0 && n > spec.max) {
		return fmt.Errorf("xpath: wrong number of arguments for %s(): %d", call.name, n)
	}
	return nil
}

func (env *xpEnv) callFunction(call *xpFuncCall, ctx xpContext) (any, error) {
	args := make([]any, len(call.args))
	for i, a := range call.args {
		v, err := env.eval(a, ctx)
		if err != nil {
			return nil, err
		}
		args[i] = v
	}
	argNodes := func() (xpNodeSet, error) {
		if len(args) == 0 {
			return xpNodeSet{ctx.node}, nil
		}
		ns, ok := args[0].(xpNodeSet)
		if !ok {
			return nil, fmt.Errorf("xpath: %s() expects a node-set argument", call.name)
		}
		return ns, nil
	}
	strArg := func() string {
		if len(args) == 0 {
			return ctx.node.stringValue()
		}
		return xpToString(args[0])
	}

	switch call.name {
	case "last":
		return float64(ctx.size), nil
	case "position":
		return float64(ctx.pos), nil
	case "count":
		ns, err := argNodes()
		if err != nil {
			return nil, err
		}
		return float64(len(ns)), nil
	case "local-name", "namespace-uri", "name":
		ns, err := argNodes()
		if err != nil {
			return nil, err
		}
		if len(ns) == 0 {
			return "", nil
		}
		n := ns[0]
		if n.typ != xmlElementNode && n.typ != xmlAttributeNode && n.typ != xmlPINode {
			return "", nil
		}
		switch call.name {
		case "local-name":
			return n.local, nil
		case "namespace-uri":
			return n.space, nil
		default:
			return n.qname(), nil
		}
	case "string":
		return strArg(), nil
	case "concat":
		var sb strings.Builder
		for _, a := range args {
			sb.WriteString(xpToString(a))
		}
		return sb.String(), nil
	case "starts-with":
		return strings.HasPrefix(xpToString(args[0]), xpToString(args[1])), nil
	case "ends-with":
		return strings.HasSuffix(xpToString(args[0]), xpToString(args[1])), nil
	case "contains":
		return strings.Contains(xpToString(args[0]), xpToString(args[1])), nil
	case "substring-before":
		s, sep := xpToString(args[0]), xpToString(args[1])
		before, _, found := strings.Cut(s, sep)
		if !found {
			return "", nil
		}
		return before, nil
	case "substring-after":
		s, sep := xpToString(args[0]), xpToString(args[1])
		_, after, found := strings.Cut(s, sep)
		if !found {
			return "", nil
		}
		return after, nil
	case "substring":
		runes := []rune(xpToString(args[0]))
		start := xpRound(xpToNumber(args[1]))
		end := math.Inf(1)
		if len(args) == 3 {
			end = start + xpRound(xpToNumber(args[2]))
		}
		var sb strings.Builder
		for i, r := range runes {
			p := float64(i + 1)
			if p >= start && p < end {
				sb.WriteRune(r)
			}
		}
		return sb.String(), nil
	case "string-length":
		return float64(utf8.RuneCountInString(strArg())), nil
	case "normalize-space":
		return strings.Join(strings.FieldsFunc(strArg(), func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}), " "), nil
	case "translate":
		from, to := []rune(xpToString(args[1])), []rune(xpToString(args[2]))
		mapping := map[rune]rune{}
		for i, r := range from {
			if _, dup := mapping[r]; dup {
				continue
			}
			if i < len(to) {
				mapping[r] = to[i]
			} else {
				mapping[r] = -1
			}
		}
		var sb strings.Builder
		for _, r := range xpToString(args[0]) {
			if m, ok := mapping[r]; ok {
				if m >= 0 {
					sb.WriteRune(m)
				}
				continue
			}
			sb.WriteRune(r)
		}
		return sb.String(), nil
	case "upper-case":
		return strings.ToUpper(xpToString(args[0])), nil
	case "lower-case":
		return strings.ToLower(xpToString(args[0])), nil
	case "boolean":
		return xpToBool(args[0]), nil
	case "not":
		return !xpToBool(args[0]), nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "lang":
		want := strings.ToLower(xpToString(args[0]))
		for n := ctx.node; n != nil; n = n.parent {
			for _, a := range n.attrs {
				if a.space == xmlNamespaceURI && a.local == "lang" {
					got := strings.ToLower(a.data)
					return got == want || strings.HasPrefix(got, want+"-"), nil
				}
			}
		}
		return false, nil
	case "number":
		if len(args) == 0 {
			return xpStringToNumber(ctx.node.stringValue()), nil
		}
		return xpToNumber(args[0]), nil
	case "sum":
		ns, err := argNodes()
		if err != nil {
			return nil, err
		}
		total := 0.0
		for _, n := range ns {
			total += xpStringToNumber(n.stringValue())
		}
		return total, nil
	case "floor":
		return math.Floor(xpToNumber(args[0])), nil
	case "ceiling":
		return math.Ceil(xpToNumber(args[0])), nil
	case "round":
		return xpRound(xpToNumber(args[0])), nil
	}
	return nil, fmt.Errorf("xpath: unknown function %s()", call.name)
}

// xpRound implements XPath round(): the closest integer, rounding halves
// towards positive infinity.
func xpRound(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return f
	}
	if f < 0 && f >= -0.5 {
		return math.Copysign(0, -1)
	}
	return math.Floor(f + 0.5)
}
