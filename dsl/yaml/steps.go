package yamldsl

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tranchida/gocamel"
	"go.yaml.in/yaml/v3"
)

// stepFunc maps one YAML step onto the fluent DSL. n is the step's value
// (the node after "to:", "setBody:", ...).
type stepFunc func(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error

// stepFuncs is the registry of supported steps, keyed by their Camel YAML DSL name.
var stepFuncs map[string]stepFunc

func init() {
	stepFuncs = map[string]stepFunc{
		"to":                 stepTo,
		"toD":                stepToD,
		"wireTap":            stepWireTap,
		"enrich":             stepEnrich,
		"pollEnrich":         stepPollEnrich,
		"setBody":            stepSetBody,
		"transform":          stepTransform,
		"setHeader":          stepSetHeader,
		"setProperty":        stepSetProperty,
		"removeHeader":       stepRemoveHeader,
		"removeHeaders":      stepRemoveHeaders,
		"removeProperty":     stepRemoveProperty,
		"removeProperties":   stepRemoveProperties,
		"log":                stepLog,
		"process":            stepProcess,
		"stop":               stepStop,
		"filter":             stepFilter,
		"choice":             stepChoice,
		"split":              stepSplit,
		"loop":               stepLoop,
		"multicast":          stepMulticast,
		"pipeline":           stepPipeline,
		"doTry":              stepDoTry,
		"delay":              stepDelay,
		"throttle":           stepThrottle,
		"sample":             stepSample,
		"recipientList":      stepRecipientList,
		"routingSlip":        stepRoutingSlip,
		"dynamicRouter":      stepDynamicRouter,
		"validate":           stepValidate,
		"idempotentConsumer": stepIdempotentConsumer,
		"marshal":            stepMarshal,
		"unmarshal":          stepUnmarshal,
	}
}

// SupportedSteps returns the names of the steps understood by the YAML DSL,
// sorted alphabetically.
func SupportedSteps() []string {
	names := make([]string, 0, len(stepFuncs))
	for name := range stepFuncs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// steps compiles a "steps" list into b. A missing list is accepted (no steps).
func (l *loader) steps(b *gocamel.RouteBuilder, n *yaml.Node, owner string) error {
	n = resolve(n)
	if n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null") {
		return nil
	}
	if n.Kind != yaml.SequenceNode {
		return nodeError(n, "%s steps must be a list", owner)
	}
	for _, item := range n.Content {
		if err := l.step(b, item); err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) step(b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "step")
	if err != nil {
		return err
	}
	if len(m.keys) != 1 {
		return nodeError(n, "a step must have exactly one key, got %d", len(m.keys))
	}
	key := m.keys[0]
	fn, ok := stepFuncs[key.Value]
	if !ok {
		return nodeError(key, "unknown step %q (supported: %s)", key.Value, strings.Join(SupportedSteps(), ", "))
	}
	return fn(l, b, m.values[key.Value])
}

// within compiles a nested "steps" list into container.
func (l *loader) within(b *gocamel.RouteBuilder, container gocamel.ProcessorContainer, n *yaml.Node, owner string) error {
	var err error
	b.Within(container, func(sub *gocamel.RouteBuilder) {
		err = l.steps(sub, n, owner)
	})
	return err
}

// stepMapping accepts a mapping, or a null value (e.g. "stop:" or "stop: {}").
func stepMapping(n *yaml.Node, what string, allowed ...string) (*mapping, error) {
	r := resolve(n)
	if r == nil || (r.Kind == yaml.ScalarNode && r.Tag == "!!null") {
		return &mapping{node: n, values: map[string]*yaml.Node{}}, nil
	}
	return asMapping(n, what, allowed...)
}

// isScalar reports whether n is a non-null scalar, used for the short forms
// such as "to: direct:a" or "log: hello".
func isScalar(n *yaml.Node) bool {
	r := resolve(n)
	return r != nil && r.Kind == yaml.ScalarNode && r.Tag != "!!null"
}

// simpleTemplate parses a Simple expression up front so errors carry the YAML
// position instead of surfacing later without context.
func simpleTemplate(e *expression, what string) (*gocamel.SimpleTemplate, error) {
	t, err := gocamel.ParseSimpleTemplate(e.text)
	if err != nil {
		return nil, nodeError(e.node, "%s: invalid simple expression %q: %v", what, e.text, err)
	}
	return t, nil
}

// requireSimple rejects non-Simple languages for predicate-only steps.
func requireSimple(e *expression, what string) error {
	if !e.isSimple() {
		return nodeError(e.node, "%s only supports the simple language", what)
	}
	_, err := simpleTemplate(e, what)
	return err
}

// lookupBean resolves a registry reference and checks its type.
func lookupBean[T any](l *loader, n *yaml.Node, what string) (T, error) {
	var zero T
	name, err := scalar(n, what)
	if err != nil {
		return zero, err
	}
	val, ok := l.ctx.GetComponentRegistry().Lookup(name)
	if !ok {
		return zero, nodeError(n, "%s %q not found in the registry", what, name)
	}
	typed, ok := val.(T)
	if !ok {
		return zero, nodeError(n, "%s %q has type %T, which does not implement %T", what, name, val, (*T)(nil))
	}
	return typed, nil
}

func (l *loader) aggregationStrategy(m *mapping) (gocamel.AggregationStrategy, error) {
	n := m.get("aggregationStrategy")
	if n == nil {
		return nil, nil
	}
	return lookupBean[gocamel.AggregationStrategy](l, n, "aggregationStrategy")
}

// ---------------------------------------------------------------------------
// Endpoints
// ---------------------------------------------------------------------------

func stepTo(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	uri, _, err := endpointURI(n, "to")
	if err != nil {
		return err
	}
	b.To(uri)
	return nil
}

func stepToD(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	uri, _, err := endpointURI(n, "toD")
	if err != nil {
		return err
	}
	if _, err := gocamel.ParseSimpleTemplate(uri); err != nil {
		return nodeError(n, "toD: invalid URI template %q: %v", uri, err)
	}
	b.ToD(uri)
	return nil
}

func stepWireTap(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	uri, _, err := endpointURI(n, "wireTap")
	if err != nil {
		return err
	}
	b.WireTap(uri)
	return nil
}

func stepEnrich(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	uri, m, err := endpointURI(n, "enrich", "aggregationStrategy")
	if err != nil {
		return err
	}
	var strategy gocamel.AggregationStrategy
	if m != nil {
		if strategy, err = l.aggregationStrategy(m); err != nil {
			return err
		}
	}
	b.Enrich(uri, strategy)
	return nil
}

func stepPollEnrich(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	uri, m, err := endpointURI(n, "pollEnrich", "aggregationStrategy", "timeout")
	if err != nil {
		return err
	}
	var strategy gocamel.AggregationStrategy
	var timeouts []time.Duration
	if m != nil {
		if strategy, err = l.aggregationStrategy(m); err != nil {
			return err
		}
		if d, ok, err := m.duration("timeout"); err != nil {
			return err
		} else if ok {
			timeouts = append(timeouts, d)
		}
	}
	b.PollEnrich(uri, strategy, timeouts...)
	return nil
}

// ---------------------------------------------------------------------------
// Message transformation
// ---------------------------------------------------------------------------

func stepSetBody(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "setBody", expressionKeys...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "setBody")
	if err != nil {
		return err
	}
	if e.isSimple() {
		if _, err := simpleTemplate(e, "setBody"); err != nil {
			return err
		}
		b.SimpleSetBody(e.text)
		return nil
	}
	b.SetBody(e.text)
	return nil
}

func stepTransform(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "transform", expressionKeys...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "transform")
	if err != nil {
		return err
	}
	if e.isSimple() {
		if _, err := simpleTemplate(e, "transform"); err != nil {
			return err
		}
		b.TransformSimple(e.text)
		return nil
	}
	text := e.text
	b.Transform(func(*gocamel.Exchange) (any, error) { return text, nil })
	return nil
}

func stepSetHeader(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "setHeader", append([]string{"name"}, expressionKeys...)...)
	if err != nil {
		return err
	}
	name, err := m.requiredStr("name", "setHeader")
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "setHeader")
	if err != nil {
		return err
	}
	if e.isSimple() {
		if _, err := simpleTemplate(e, "setHeader"); err != nil {
			return err
		}
		b.SimpleSetHeader(name, e.text)
		return nil
	}
	b.SetHeader(name, e.text)
	return nil
}

func stepSetProperty(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "setProperty", append([]string{"name"}, expressionKeys...)...)
	if err != nil {
		return err
	}
	name, err := m.requiredStr("name", "setProperty")
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "setProperty")
	if err != nil {
		return err
	}
	if e.isSimple() {
		t, err := simpleTemplate(e, "setProperty")
		if err != nil {
			return err
		}
		b.SetPropertyFunc(name, t.Evaluate)
		return nil
	}
	b.SetProperty(name, e.text)
	return nil
}

// nameOrMapping reads the short form "step: value" or "step: {key: value}".
func nameOrMapping(n *yaml.Node, what, key string, extra ...string) (string, *mapping, error) {
	if isScalar(n) {
		s, err := scalar(n, what)
		return s, nil, err
	}
	m, err := asMapping(n, what, append([]string{key}, extra...)...)
	if err != nil {
		return "", nil, err
	}
	s, err := m.requiredStr(key, what)
	return s, m, err
}

func excludePatterns(m *mapping) ([]string, error) {
	if m == nil {
		return nil, nil
	}
	return stringList(m.get("excludePattern"), "excludePattern")
}

func stepRemoveHeader(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	name, _, err := nameOrMapping(n, "removeHeader", "name")
	if err != nil {
		return err
	}
	b.RemoveHeader(name)
	return nil
}

func stepRemoveHeaders(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	pattern, m, err := nameOrMapping(n, "removeHeaders", "pattern", "excludePattern")
	if err != nil {
		return err
	}
	excludes, err := excludePatterns(m)
	if err != nil {
		return err
	}
	b.RemoveHeaders(pattern, excludes...)
	return nil
}

func stepRemoveProperty(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	name, _, err := nameOrMapping(n, "removeProperty", "name")
	if err != nil {
		return err
	}
	b.RemoveProperty(name)
	return nil
}

func stepRemoveProperties(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	pattern, m, err := nameOrMapping(n, "removeProperties", "pattern", "excludePattern")
	if err != nil {
		return err
	}
	excludes, err := excludePatterns(m)
	if err != nil {
		return err
	}
	b.RemoveProperties(pattern, excludes...)
	return nil
}

func stepLog(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	msg, m, err := nameOrMapping(n, "log", "message")
	if err != nil {
		return err
	}
	node := n
	if m != nil {
		node = m.get("message")
	}
	if _, err := gocamel.ParseSimpleTemplate(msg); err != nil {
		return nodeError(node, "log: invalid simple expression %q: %v", msg, err)
	}
	b.LogSimple(msg)
	return nil
}

func stepProcess(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "process", "ref")
	if err != nil {
		return err
	}
	ref, err := m.requiredStr("ref", "process")
	if err != nil {
		return err
	}
	// Resolved at runtime, like the fluent ProcessRef, so processors may be
	// registered after the routes are loaded.
	b.ProcessRef(ref)
	return nil
}

func stepStop(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	if _, err := stepMapping(n, "stop"); err != nil {
		return err
	}
	b.Stop()
	return nil
}

// ---------------------------------------------------------------------------
// Routing EIPs
// ---------------------------------------------------------------------------

// stepFilter follows Apache Camel semantics when "steps" is given: only the
// nested steps are skipped for non-matching exchanges and the route goes on.
// Without "steps", it maps to the fluent Filter: non-matching exchanges stop.
func stepFilter(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "filter", append([]string{"steps"}, expressionKeys...)...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "filter")
	if err != nil {
		return err
	}
	if err := requireSimple(e, "filter"); err != nil {
		return err
	}
	if !m.has("steps") {
		b.Filter(e.text)
		return nil
	}
	body := gocamel.NewPipeline()
	b.Process(gocamel.NewChoiceProcessor().When(e.text, body))
	return l.within(b, body, m.get("steps"), "filter")
}

func stepChoice(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "choice", "when", "otherwise")
	if err != nil {
		return err
	}
	whens := m.get("when")
	if whens == nil || whens.Kind != yaml.SequenceNode || len(whens.Content) == 0 {
		return nodeError(n, "choice requires a non-empty \"when\" list")
	}
	choice := gocamel.NewChoiceProcessor()
	b.Process(choice)
	for _, w := range whens.Content {
		wm, err := asMapping(w, "when", append([]string{"steps"}, expressionKeys...)...)
		if err != nil {
			return err
		}
		e, err := requiredExpression(wm, "when")
		if err != nil {
			return err
		}
		if err := requireSimple(e, "when"); err != nil {
			return err
		}
		body := gocamel.NewPipeline()
		choice.When(e.text, body)
		if err := l.within(b, body, wm.get("steps"), "when"); err != nil {
			return err
		}
	}
	if o := m.get("otherwise"); o != nil {
		om, err := stepMapping(o, "otherwise", "steps")
		if err != nil {
			return err
		}
		body := gocamel.NewPipeline()
		choice.Otherwise(body)
		if err := l.within(b, body, om.get("steps"), "otherwise"); err != nil {
			return err
		}
	}
	return nil
}

// stepSplit supports:
//
//	split:
//	  tokenize: ","            # split the body (as a string) on a token
//	  simple: "${body}"        # or split the result of an expression
//	  parallelProcessing: true
//	  maxConcurrency: 4
//	  aggregationStrategy: myStrategy
//	  steps: [...]
//
// When both are given, the expression result is converted to a string and
// split on the token.
func stepSplit(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	allowed := append([]string{"tokenize", "parallelProcessing", "maxConcurrency", "aggregationStrategy", "steps"}, expressionKeys...)
	m, err := asMapping(n, "split", allowed...)
	if err != nil {
		return err
	}
	e, hasExpr, err := parseExpression(m, "split")
	if err != nil {
		return err
	}
	token, hasToken, err := splitToken(m)
	if err != nil {
		return err
	}
	if !hasExpr && !hasToken {
		return nodeError(n, "split requires an expression (simple) or a tokenize token")
	}

	var value func(*gocamel.Exchange) (any, error)
	switch {
	case hasExpr && e.isSimple():
		t, err := simpleTemplate(e, "split")
		if err != nil {
			return err
		}
		value = t.EvaluateValue
	case hasExpr:
		text := e.text
		value = func(*gocamel.Exchange) (any, error) { return text, nil }
	default:
		value = func(ex *gocamel.Exchange) (any, error) { return ex.GetIn().GetBody(), nil }
	}
	expr := value
	if hasToken {
		expr = func(ex *gocamel.Exchange) (any, error) {
			v, err := value(ex)
			if err != nil {
				return nil, err
			}
			data, err := gocamel.PayloadBytes(v)
			if err != nil {
				return nil, fmt.Errorf("split: tokenize: %w", err)
			}
			if len(data) == 0 {
				return []string{}, nil
			}
			return strings.Split(string(data), token), nil
		}
	}

	s := gocamel.NewSplitter(expr)
	parallel, err := m.boolean("parallelProcessing")
	if err != nil {
		return err
	}
	s.SetParallelProcessing(parallel)
	if c, ok, err := m.integer("maxConcurrency"); err != nil {
		return err
	} else if ok {
		s.SetMaxConcurrency(int(c))
	}
	strategy, err := l.aggregationStrategy(m)
	if err != nil {
		return err
	}
	if strategy != nil {
		s.SetAggregationStrategy(strategy)
	}
	b.Process(s)
	return l.within(b, s, m.get("steps"), "split")
}

// splitToken reads "tokenize: ," or "tokenize: {token: ,}".
func splitToken(m *mapping) (string, bool, error) {
	n := m.get("tokenize")
	if n == nil {
		return "", false, nil
	}
	token, _, err := nameOrMapping(n, "tokenize", "token")
	if err != nil {
		return "", false, err
	}
	if token == "" {
		return "", false, nodeError(n, "tokenize token must not be empty")
	}
	return token, true, nil
}

func stepLoop(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "loop", append([]string{"steps"}, expressionKeys...)...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "loop")
	if err != nil {
		return err
	}
	var loop *gocamel.LoopProcessor
	if e.isSimple() {
		if _, err := simpleTemplate(e, "loop"); err != nil {
			return err
		}
		loop, err = gocamel.NewSimpleLoopProcessor(e.text)
		if err != nil {
			return nodeError(e.node, "loop: %v", err)
		}
	} else {
		count, err := strconv.Atoi(strings.TrimSpace(e.text))
		if err != nil || count < 0 {
			return nodeError(e.node, "loop constant must be a non-negative integer, got %q", e.text)
		}
		loop = gocamel.NewStaticLoopProcessor(count)
	}
	b.Process(loop)
	return l.within(b, loop, m.get("steps"), "loop")
}

// stepMulticast sends a copy of the exchange to every step of its list: each
// step is one branch. Use a "pipeline" step for multi-step branches.
func stepMulticast(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "multicast", "parallelProcessing", "aggregationStrategy", "steps")
	if err != nil {
		return err
	}
	mc := gocamel.NewMulticast()
	parallel, err := m.boolean("parallelProcessing")
	if err != nil {
		return err
	}
	mc.SetParallelProcessing(parallel)
	strategy, err := l.aggregationStrategy(m)
	if err != nil {
		return err
	}
	if strategy != nil {
		mc.SetAggregationStrategy(strategy)
	}
	b.Process(mc)
	return l.within(b, mc, m.get("steps"), "multicast")
}

func stepPipeline(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "pipeline", "steps")
	if err != nil {
		return err
	}
	p := gocamel.NewPipeline()
	b.Process(p)
	return l.within(b, p, m.get("steps"), "pipeline")
}

// stepDoTry maps doTry/doCatch/doFinally. A doCatch "exception" entry matches
// when the error message contains it (GoCamel errors carry no class names);
// a doCatch without "exception" catches every error.
func stepDoTry(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "doTry", "steps", "doCatch", "doFinally")
	if err != nil {
		return err
	}
	tp := gocamel.NewTryProcessor()
	tryBlock := gocamel.NewPipeline()
	tp.SetTryBlock(tryBlock)
	b.Process(tp)
	if err := l.within(b, tryBlock, m.get("steps"), "doTry"); err != nil {
		return err
	}

	if c := m.get("doCatch"); c != nil {
		if c.Kind != yaml.SequenceNode {
			return nodeError(c, "doCatch must be a list")
		}
		for _, item := range c.Content {
			cm, err := asMapping(item, "doCatch", "exception", "steps")
			if err != nil {
				return err
			}
			patterns, err := stringList(cm.get("exception"), "exception")
			if err != nil {
				return err
			}
			if len(patterns) == 0 {
				patterns = []string{""}
			}
			body := gocamel.NewPipeline()
			for _, p := range patterns {
				tp.AddCatchClause(p, body)
			}
			if err := l.within(b, body, cm.get("steps"), "doCatch"); err != nil {
				return err
			}
		}
	}

	if f := m.get("doFinally"); f != nil {
		fm, err := stepMapping(f, "doFinally", "steps")
		if err != nil {
			return err
		}
		body := gocamel.NewPipeline()
		tp.SetFinallyBlock(body)
		if err := l.within(b, body, fm.get("steps"), "doFinally"); err != nil {
			return err
		}
	}
	return nil
}

func stepRecipientList(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	return routingExpression(b, n, "recipientList", func(text string, m *mapping) error {
		def := b.RecipientList(text)
		parallel, err := m.boolean("parallelProcessing")
		if err != nil {
			return err
		}
		if parallel {
			def.ParallelProcessing()
		}
		def.End()
		return nil
	}, "parallelProcessing")
}

func stepRoutingSlip(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	return routingExpression(b, n, "routingSlip", func(text string, _ *mapping) error {
		b.RoutingSlip(text)
		return nil
	})
}

func stepDynamicRouter(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	return routingExpression(b, n, "dynamicRouter", func(text string, _ *mapping) error {
		b.DynamicRouter(text)
		return nil
	})
}

// routingExpression handles the steps driven by a URI-list expression:
// "simple" is evaluated per exchange, "constant" is a static comma-separated list.
func routingExpression(_ *gocamel.RouteBuilder, n *yaml.Node, what string, apply func(string, *mapping) error, extra ...string) error {
	m, err := asMapping(n, what, append(extra, expressionKeys...)...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, what)
	if err != nil {
		return err
	}
	if e.isSimple() {
		if _, err := simpleTemplate(e, what); err != nil {
			return err
		}
	}
	return apply(e.text, m)
}

// ---------------------------------------------------------------------------
// Flow control
// ---------------------------------------------------------------------------

// stepDelay accepts "delay: 500", "delay: {constant: 2s}" or a Simple
// expression evaluated per exchange (milliseconds or Go duration).
func stepDelay(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	if isScalar(n) {
		d, err := durationValue(n, "delay")
		if err != nil {
			return err
		}
		b.Delay(d)
		return nil
	}
	m, err := asMapping(n, "delay", expressionKeys...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "delay")
	if err != nil {
		return err
	}
	if !e.isSimple() {
		d, err := durationValue(e.node, "delay")
		if err != nil {
			return err
		}
		b.Delay(d)
		return nil
	}
	t, err := simpleTemplate(e, "delay")
	if err != nil {
		return err
	}
	b.DelayFunc(func(ex *gocamel.Exchange) (time.Duration, error) {
		s, err := t.EvaluateAsString(ex)
		if err != nil {
			return 0, fmt.Errorf("delay expression: %w", err)
		}
		return parseRuntimeDuration(s)
	})
	return nil
}

func parseRuntimeDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Duration(ms) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("delay expression: invalid duration %q", s)
	}
	return d, nil
}

// stepThrottle accepts "throttle: 10" or
// "throttle: {constant: 10, timePeriodMillis: 1000}" (default period: 1s).
func stepThrottle(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	if isScalar(n) {
		max, err := intValue(n, "throttle")
		if err != nil {
			return err
		}
		b.Throttle(max, time.Second)
		return nil
	}
	m, err := asMapping(n, "throttle", "constant", "timePeriodMillis", "timePeriod")
	if err != nil {
		return err
	}
	cn := m.get("constant")
	if cn == nil {
		return nodeError(n, "throttle requires \"constant\" (maximum requests per period)")
	}
	max, err := intValue(cn, "throttle constant")
	if err != nil {
		return err
	}
	if m.has("timePeriodMillis") && m.has("timePeriod") {
		return nodeError(n, "throttle: use either timePeriodMillis or timePeriod, not both")
	}
	period := time.Second
	for _, key := range []string{"timePeriodMillis", "timePeriod"} {
		if d, ok, err := m.duration(key); err != nil {
			return err
		} else if ok {
			period = d
		}
	}
	b.Throttle(max, period)
	return nil
}

// stepSample accepts "sample: 1s", "sample: {samplePeriod: 1000}" or
// "sample: {messageFrequency: 10}".
func stepSample(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	if isScalar(n) {
		d, err := durationValue(n, "sample")
		if err != nil {
			return err
		}
		b.Sample(d)
		return nil
	}
	m, err := asMapping(n, "sample", "samplePeriod", "messageFrequency")
	if err != nil {
		return err
	}
	switch {
	case m.has("samplePeriod") && m.has("messageFrequency"):
		return nodeError(n, "sample: use either samplePeriod or messageFrequency, not both")
	case m.has("messageFrequency"):
		freq, _, err := m.integer("messageFrequency")
		if err != nil {
			return err
		}
		b.SampleEvery(freq)
	default:
		period := time.Second
		if d, ok, err := m.duration("samplePeriod"); err != nil {
			return err
		} else if ok {
			period = d
		}
		b.Sample(period)
	}
	return nil
}

func stepValidate(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "validate", expressionKeys...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "validate")
	if err != nil {
		return err
	}
	if err := requireSimple(e, "validate"); err != nil {
		return err
	}
	b.Validate(e.text)
	return nil
}

// stepIdempotentConsumer uses the "idempotentRepository" registry bean, or a
// bounded in-memory repository when none is given.
func stepIdempotentConsumer(l *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "idempotentConsumer", append([]string{"idempotentRepository"}, expressionKeys...)...)
	if err != nil {
		return err
	}
	e, err := requiredExpression(m, "idempotentConsumer")
	if err != nil {
		return err
	}
	if err := requireSimple(e, "idempotentConsumer"); err != nil {
		return err
	}
	var repo gocamel.IdempotentRepository = gocamel.NewMemoryIdempotentRepository()
	if rn := m.get("idempotentRepository"); rn != nil {
		if repo, err = lookupBean[gocamel.IdempotentRepository](l, rn, "idempotentRepository"); err != nil {
			return err
		}
	}
	b.IdempotentConsumer(e.text, repo)
	return nil
}

// ---------------------------------------------------------------------------
// Data formats
// ---------------------------------------------------------------------------

func stepMarshal(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	return dataFormat(b, n, "marshal", true)
}

func stepUnmarshal(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node) error {
	return dataFormat(b, n, "unmarshal", false)
}

// dataFormat maps "marshal: {json: {...}}" style steps. Supported formats:
// json, xml, csv, zip and tarGz.
func dataFormat(b *gocamel.RouteBuilder, n *yaml.Node, what string, marshal bool) error {
	formats := []string{"json", "xml", "csv", "zip", "tarGz"}
	m, err := asMapping(n, what, formats...)
	if err != nil {
		return err
	}
	if len(m.keys) != 1 {
		return nodeError(n, "%s requires exactly one data format (%s)", what, strings.Join(formats, ", "))
	}
	name := m.keys[0].Value
	opts := m.values[name]

	switch name {
	case "json":
		om, err := stepMapping(opts, what+" json", "prettyPrint", "useNumber")
		if err != nil {
			return err
		}
		var jsonOpts []gocamel.JSONOption
		if v, err := om.boolean("prettyPrint"); err != nil {
			return err
		} else if v {
			jsonOpts = append(jsonOpts, gocamel.JSONPrettyPrint(true))
		}
		if v, err := om.boolean("useNumber"); err != nil {
			return err
		} else if v {
			jsonOpts = append(jsonOpts, gocamel.JSONUseNumber(true))
		}
		if marshal {
			b.MarshalJson(jsonOpts...)
		} else {
			b.UnmarshalJson(jsonOpts...)
		}
	case "xml":
		om, err := stepMapping(opts, what+" xml", "prettyPrint", "header")
		if err != nil {
			return err
		}
		var xmlOpts []gocamel.XMLOption
		if v, err := om.boolean("prettyPrint"); err != nil {
			return err
		} else if v {
			xmlOpts = append(xmlOpts, gocamel.XMLPrettyPrint(true))
		}
		if om.has("header") {
			v, err := om.boolean("header")
			if err != nil {
				return err
			}
			xmlOpts = append(xmlOpts, gocamel.XMLHeader(v))
		}
		if marshal {
			b.MarshalXml(xmlOpts...)
		} else {
			b.UnmarshalXml(xmlOpts...)
		}
	case "csv":
		csvOpts, err := csvOptions(opts, what)
		if err != nil {
			return err
		}
		if marshal {
			b.MarshalCSV(csvOpts...)
		} else {
			b.UnmarshalCSV(csvOpts...)
		}
	case "zip":
		if _, err := stepMapping(opts, what+" zip"); err != nil {
			return err
		}
		if marshal {
			b.MarshalZip()
		} else {
			b.UnmarshalZip()
		}
	case "tarGz":
		if _, err := stepMapping(opts, what+" tarGz"); err != nil {
			return err
		}
		if marshal {
			b.MarshalTarGz()
		} else {
			b.UnmarshalTarGz()
		}
	}
	return nil
}

func csvOptions(n *yaml.Node, what string) ([]gocamel.CSVOption, error) {
	om, err := stepMapping(n, what+" csv", "delimiter", "header", "skipHeaderRecord", "captureHeaderRecord", "useMaps", "trim")
	if err != nil {
		return nil, err
	}
	var opts []gocamel.CSVOption
	if d, ok, err := om.str("delimiter"); err != nil {
		return nil, err
	} else if ok {
		opts = append(opts, gocamel.CSVDelimiter(d))
	}
	if h := om.get("header"); h != nil {
		headers, err := stringList(h, "header")
		if err != nil {
			return nil, err
		}
		opts = append(opts, gocamel.CSVHeader(headers...))
	}
	flags := []struct {
		key string
		opt func(bool) gocamel.CSVOption
	}{
		{"skipHeaderRecord", gocamel.CSVSkipHeaderRecord},
		{"captureHeaderRecord", gocamel.CSVCaptureHeaderRecord},
		{"useMaps", gocamel.CSVUseMaps},
		{"trim", gocamel.CSVTrim},
	}
	for _, f := range flags {
		if !om.has(f.key) {
			continue
		}
		v, err := om.boolean(f.key)
		if err != nil {
			return nil, err
		}
		opts = append(opts, f.opt(v))
	}
	return opts, nil
}
