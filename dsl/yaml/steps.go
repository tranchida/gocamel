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

// stepFunc maps one YAML step onto the fluent DSL (when b != nil) and returns
// its structured StepNode representation. n is the step's value (the node after
// "to:", "setBody:", ...).
type stepFunc func(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error)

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
		"aggregate":          stepAggregate,
		"resequence":         stepResequence,
		"loop":               stepLoop,
		"multicast":          stepMulticast,
		"loadBalance":        stepLoadBalance,
		"pipeline":           stepPipeline,
		"doTry":              stepDoTry,
		"circuitBreaker":     stepCircuitBreaker,
		"claimCheck":         stepClaimCheck,
		"saga":               stepSaga,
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

// steps compiles a "steps" list into b (when non-nil) and returns its StepNode
// tree. A missing list is accepted (no steps).
func (l *loader) steps(b *gocamel.RouteBuilder, n *yaml.Node, owner, idPrefix string) ([]*StepNode, error) {
	n = resolve(n)
	if n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null") {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, nodeError(n, "%s steps must be a list", owner)
	}
	out := make([]*StepNode, 0, len(n.Content))
	for i, item := range n.Content {
		stepID := fmt.Sprintf("%s/step-%d", idPrefix, i)
		node, err := l.step(b, item, stepID)
		if err != nil {
			return nil, err
		}
		out = append(out, node)
	}
	return out, nil
}

func (l *loader) step(b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "step")
	if err != nil {
		return nil, err
	}
	if len(m.keys) != 1 {
		return nil, nodeError(n, "a step must have exactly one key, got %d", len(m.keys))
	}
	key := m.keys[0]
	fn, ok := stepFuncs[key.Value]
	if !ok {
		return nil, nodeError(key, "unknown step %q (supported: %s)", key.Value, strings.Join(SupportedSteps(), ", "))
	}
	node, err := fn(l, b, m.values[key.Value], stepID)
	if err != nil {
		return nil, err
	}
	if node != nil && node.Line == 0 {
		node.Line = key.Line
		node.Column = key.Column
	}
	return node, nil
}

// within compiles a nested "steps" list into container (when b != nil) and
// returns the nested StepNodes.
func (l *loader) within(b *gocamel.RouteBuilder, container gocamel.ProcessorContainer, n *yaml.Node, owner, idPrefix string) ([]*StepNode, error) {
	if b == nil {
		return l.steps(nil, n, owner, idPrefix)
	}
	var nodes []*StepNode
	var err error
	b.Within(container, func(sub *gocamel.RouteBuilder) {
		nodes, err = l.steps(sub, n, owner, idPrefix)
	})
	return nodes, err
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

func (l *loader) resolveSimpleText(e *expression, what string) (resolved string, tmpl *gocamel.SimpleTemplate, err error) {
	tokens, parseErr := parsePlaceholders(e.text)
	if parseErr != nil {
		return "", nil, nodeError(e.node, "%s: %s", what, parseErr.Error())
	}
	if tokensHaveSecret(tokens) {
		return "", nil, nodeError(e.node, "%s: secret placeholders are not allowed in %s", what, what)
	}

	resolvedText, unresolved, err := l.resolveScalarText(e.node, e.text, false)
	if err != nil {
		return "", nil, err
	}
	parseTarget := resolvedText
	if unresolved {
		// Replace unresolved {{prop:...}} with an inert identifier so Simple
		// syntax is still validated during dry-run.
		var sb strings.Builder
		for _, tok := range tokens {
			if tok.kind == placeholderProp {
				sb.WriteString("placeholder")
			} else {
				sb.WriteString(tok.raw)
			}
		}
		parseTarget = sb.String()
	}
	t, err := gocamel.ParseSimpleTemplate(parseTarget)
	if err != nil {
		return "", nil, nodeError(e.node, "%s: invalid simple expression %q: %v", what, e.text, err)
	}
	return resolvedText, t, nil
}

// requireSimple rejects non-Simple languages and secret placeholders for
// predicate-only steps.
func (l *loader) requireSimple(e *expression, what string) (string, error) {
	if !e.isSimple() {
		return "", nodeError(e.node, "%s only supports the simple language", what)
	}
	resolved, _, err := l.resolveSimpleText(e, what)
	return resolved, err
}

// resolveExprWithSecretSupport resolves a simple or constant expression where
// {{secret:...}} is allowed. For simple templates containing secrets, evalFn is
// returned so secrets are never passed through gocamel.ParseSimpleTemplate.
func (l *loader) resolveExprWithSecretSupport(e *expression, what string) (resolved string, evalFn func(*gocamel.Exchange) (any, error), tmpl *gocamel.SimpleTemplate, err error) {
	tokens, parseErr := parsePlaceholders(e.text)
	if parseErr != nil {
		return "", nil, nil, nodeError(e.node, "%s: %s", what, parseErr.Error())
	}
	if !e.isSimple() {
		res, _, err := l.resolveScalarText(e.node, e.text, true)
		return res, nil, nil, err
	}
	if tokensHaveSecret(tokens) {
		fn, err := l.buildSecretSafeSimple(e.node, e.text, what)
		return "", fn, nil, err
	}
	res, t, err := l.resolveSimpleText(e, what)
	return res, nil, t, err
}

// lookupBean resolves a registry reference, records it for the graph, and
// checks its type (in live mode, or in dry-run when WithValidationContext is set).
func lookupBean[T any](l *loader, n *yaml.Node, what string) (T, string, error) {
	var zero T
	rawName, err := scalar(n, what)
	if err != nil {
		return zero, "", err
	}
	name, unresolved, err := l.resolveScalarText(n, rawName, false)
	if err != nil {
		return zero, "", err
	}
	l.recordBean(name, what)
	if unresolved {
		return zero, rawName, nil
	}

	regCtx := l.ctx
	if l.dryRun {
		regCtx = l.opts.validationCtx
	}
	if regCtx == nil {
		return zero, name, nil
	}
	val, ok := regCtx.GetComponentRegistry().Lookup(name)
	if !ok {
		return zero, "", nodeError(n, "%s %q not found in the registry", what, name)
	}
	typed, ok := val.(T)
	if !ok {
		return zero, "", nodeError(n, "%s %q has type %T, which does not implement %T", what, name, val, (*T)(nil))
	}
	return typed, name, nil
}

func builtinAggregationStrategy(name string) (gocamel.AggregationStrategy, bool) {
	switch name {
	case "groupedBody":
		return gocamel.NewGroupedBodyAggregationStrategy(), true
	case "groupedMessage":
		return gocamel.NewGroupedMessageAggregationStrategy(), true
	case "useLatest":
		return gocamel.NewUseLatestAggregationStrategy(), true
	case "useOriginal":
		return gocamel.NewUseOriginalAggregationStrategy(), true
	case "stringConcat":
		return gocamel.NewStringConcatAggregationStrategy(""), true
	default:
		return nil, false
	}
}

func (l *loader) aggregationStrategy(m *mapping) (gocamel.AggregationStrategy, string, error) {
	n := m.get("aggregationStrategy")
	if n == nil {
		return nil, "", nil
	}
	rawName, err := scalar(n, "aggregationStrategy")
	if err != nil {
		return nil, "", err
	}
	name, unresolved, err := l.resolveScalarText(n, rawName, false)
	if err != nil {
		return nil, "", err
	}
	if !unresolved {
		// Registry beans take precedence over built-in strategy names.
		regCtx := l.ctx
		if l.dryRun {
			regCtx = l.opts.validationCtx
		}
		if regCtx != nil {
			if val, ok := regCtx.GetComponentRegistry().Lookup(name); ok {
				l.recordBean(name, "aggregationStrategy")
				typed, ok := val.(gocamel.AggregationStrategy)
				if !ok {
					return nil, "", nodeError(n, "aggregationStrategy %q has type %T, which does not implement %T", name, val, (*gocamel.AggregationStrategy)(nil))
				}
				return typed, name, nil
			}
		}
		if builtin, ok := builtinAggregationStrategy(name); ok {
			return builtin, name, nil
		}
	}
	return lookupBean[gocamel.AggregationStrategy](l, n, "aggregationStrategy")
}

func exprNode(e *expression) *ExpressionNode {
	if e == nil {
		return nil
	}
	return &ExpressionNode{
		Language: e.language,
		Text:     e.text,
	}
}

func nodePos(n *yaml.Node) (int, int) {
	n = resolve(n)
	if n == nil {
		return 0, 0
	}
	return n.Line, n.Column
}

// ---------------------------------------------------------------------------
// Endpoints
// ---------------------------------------------------------------------------

func stepTo(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	ep, err := l.parseEndpointURI(n, "to", false)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.To(ep.resolvedURI)
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "to",
		Label:  "to " + ep.displayURI,
		URI:    ep.displayURI,
		Scheme: ep.scheme,
		Line:   ep.line,
		Column: ep.column,
	}, nil
}

func stepToD(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	ep, err := l.parseEndpointURI(n, "toD", true)
	if err != nil {
		return nil, err
	}
	// Validate Simple syntax against the symbolic display URI (with placeholders
	// replaced by an inert token) so secrets never leak into Simple parse errors.
	checkURI := sanitizePlaceholdersForSimpleCheck(ep.displayURI)
	if _, err := gocamel.ParseSimpleTemplate(checkURI); err != nil {
		return nil, nodeError(n, "toD: invalid URI template %q: %v", ep.displayURI, err)
	}
	if b != nil {
		b.ToD(ep.resolvedURI)
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "toD",
		Label:  "toD " + ep.displayURI,
		URI:    ep.displayURI,
		Scheme: ep.scheme,
		Line:   ep.line,
		Column: ep.column,
	}, nil
}

func sanitizePlaceholdersForSimpleCheck(raw string) string {
	tokens, err := parsePlaceholders(raw)
	if err != nil || !tokensHavePlaceholder(tokens) {
		return raw
	}
	var sb strings.Builder
	for _, tok := range tokens {
		if tok.kind == placeholderLiteral {
			sb.WriteString(tok.raw)
		} else {
			sb.WriteString("placeholder")
		}
	}
	return sb.String()
}

func stepWireTap(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	ep, err := l.parseEndpointURI(n, "wireTap", false)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.WireTap(ep.resolvedURI)
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "wireTap",
		Label:  "wireTap " + ep.displayURI,
		URI:    ep.displayURI,
		Scheme: ep.scheme,
		Line:   ep.line,
		Column: ep.column,
	}, nil
}

func stepEnrich(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	ep, err := l.parseEndpointURI(n, "enrich", false, "aggregationStrategy")
	if err != nil {
		return nil, err
	}
	var strategy gocamel.AggregationStrategy
	var stratName string
	if ep.mapping != nil {
		if strategy, stratName, err = l.aggregationStrategy(ep.mapping); err != nil {
			return nil, err
		}
	}
	if b != nil {
		b.Enrich(ep.resolvedURI, strategy)
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "enrich",
		Label:  "enrich " + ep.displayURI,
		URI:    ep.displayURI,
		Scheme: ep.scheme,
		Ref:    stratName,
		Line:   ep.line,
		Column: ep.column,
	}, nil
}

func stepPollEnrich(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	ep, err := l.parseEndpointURI(n, "pollEnrich", false, "aggregationStrategy", "timeout")
	if err != nil {
		return nil, err
	}
	var strategy gocamel.AggregationStrategy
	var stratName string
	var timeouts []time.Duration
	var attrs map[string]string
	if ep.mapping != nil {
		if strategy, stratName, err = l.aggregationStrategy(ep.mapping); err != nil {
			return nil, err
		}
		if d, rawD, ok, unresolved, err := l.durationOpt(ep.mapping, "timeout"); err != nil {
			return nil, err
		} else if ok {
			attrs = map[string]string{"timeout": rawD}
			if !unresolved {
				attrs["timeout"] = d.String()
				timeouts = append(timeouts, d)
			}
		}
	}
	if b != nil {
		b.PollEnrich(ep.resolvedURI, strategy, timeouts...)
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "pollEnrich",
		Label:      "pollEnrich " + ep.displayURI,
		URI:        ep.displayURI,
		Scheme:     ep.scheme,
		Ref:        stratName,
		Attributes: attrs,
		Line:       ep.line,
		Column:     ep.column,
	}, nil
}

// ---------------------------------------------------------------------------
// Message transformation
// ---------------------------------------------------------------------------

func stepSetBody(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "setBody", expressionKeys...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "setBody")
	if err != nil {
		return nil, err
	}
	resolved, secretEval, _, err := l.resolveExprWithSecretSupport(e, "setBody")
	if err != nil {
		return nil, err
	}
	if b != nil {
		switch {
		case secretEval != nil:
			b.ProcessFunc(func(ex *gocamel.Exchange) error {
				val, evalErr := secretEval(ex)
				if evalErr != nil {
					return evalErr
				}
				ex.In.SetBody(val)
				return nil
			})
		case e.isSimple():
			b.SimpleSetBody(resolved)
		default:
			b.SetBody(resolved)
		}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "setBody",
		Label:      "setBody (" + e.language + ")",
		Expression: exprNode(e),
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

func stepTransform(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "transform", expressionKeys...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "transform")
	if err != nil {
		return nil, err
	}
	resolved, secretEval, _, err := l.resolveExprWithSecretSupport(e, "transform")
	if err != nil {
		return nil, err
	}
	if b != nil {
		switch {
		case secretEval != nil:
			b.Transform(secretEval)
		case e.isSimple():
			b.TransformSimple(resolved)
		default:
			text := resolved
			b.Transform(func(*gocamel.Exchange) (any, error) { return text, nil })
		}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "transform",
		Label:      "transform (" + e.language + ")",
		Expression: exprNode(e),
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

func stepSetHeader(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "setHeader", append([]string{"name"}, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	name, rawName, _, err := l.requiredStrOpt(m, "name", "setHeader", false)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "setHeader")
	if err != nil {
		return nil, err
	}
	resolved, secretEval, _, err := l.resolveExprWithSecretSupport(e, "setHeader")
	if err != nil {
		return nil, err
	}
	if b != nil {
		switch {
		case secretEval != nil:
			hdrName := name
			b.ProcessFunc(func(ex *gocamel.Exchange) error {
				val, evalErr := secretEval(ex)
				if evalErr != nil {
					return evalErr
				}
				ex.In.SetHeader(hdrName, val)
				return nil
			})
		case e.isSimple():
			b.SimpleSetHeader(name, resolved)
		default:
			b.SetHeader(name, resolved)
		}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "setHeader",
		Label:      "setHeader " + rawName,
		Expression: exprNode(e),
		Attributes: map[string]string{"name": rawName},
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

func stepSetProperty(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "setProperty", append([]string{"name"}, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	name, rawName, _, err := l.requiredStrOpt(m, "name", "setProperty", false)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "setProperty")
	if err != nil {
		return nil, err
	}
	resolved, secretEval, tmpl, err := l.resolveExprWithSecretSupport(e, "setProperty")
	if err != nil {
		return nil, err
	}
	if b != nil {
		switch {
		case secretEval != nil:
			b.SetPropertyFunc(name, secretEval)
		case e.isSimple():
			b.SetPropertyFunc(name, tmpl.Evaluate)
		default:
			b.SetProperty(name, resolved)
		}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "setProperty",
		Label:      "setProperty " + rawName,
		Expression: exprNode(e),
		Attributes: map[string]string{"name": rawName},
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// nameOrMapping reads the short form "step: value" or "step: {key: value}".
func (l *loader) nameOrMapping(n *yaml.Node, what, key string, allowSecret bool, extra ...string) (resolved, raw string, m *mapping, valueNode *yaml.Node, err error) {
	if isScalar(n) {
		raw, err = scalar(n, what)
		if err != nil {
			return "", "", nil, nil, err
		}
		resolved, _, err = l.resolveScalarText(n, raw, allowSecret)
		return resolved, raw, nil, n, err
	}
	m, err = asMapping(n, what, append([]string{key}, extra...)...)
	if err != nil {
		return "", "", nil, nil, err
	}
	resolved, raw, _, err = l.requiredStrOpt(m, key, what, allowSecret)
	return resolved, raw, m, m.get(key), err
}

func (l *loader) excludePatterns(m *mapping) ([]string, error) {
	if m == nil {
		return nil, nil
	}
	raws, err := stringList(m.get("excludePattern"), "excludePattern")
	if err != nil {
		return nil, err
	}
	out := make([]string, len(raws))
	node := m.get("excludePattern")
	for i, r := range raws {
		res, _, err := l.resolveScalarText(node, r, false)
		if err != nil {
			return nil, err
		}
		out[i] = res
	}
	return out, nil
}

func stepRemoveHeader(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	name, rawName, _, _, err := l.nameOrMapping(n, "removeHeader", "name", false)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.RemoveHeader(name)
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:         stepID,
		Kind:       "removeHeader",
		Label:      "removeHeader " + rawName,
		Attributes: map[string]string{"name": rawName},
		Line:       line,
		Column:     col,
	}, nil
}

func stepRemoveHeaders(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	pattern, rawPattern, m, _, err := l.nameOrMapping(n, "removeHeaders", "pattern", false, "excludePattern")
	if err != nil {
		return nil, err
	}
	excludes, err := l.excludePatterns(m)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.RemoveHeaders(pattern, excludes...)
	}
	attrs := map[string]string{"pattern": rawPattern}
	if len(excludes) > 0 {
		attrs["excludePattern"] = strings.Join(excludes, ",")
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:         stepID,
		Kind:       "removeHeaders",
		Label:      "removeHeaders " + rawPattern,
		Attributes: attrs,
		Line:       line,
		Column:     col,
	}, nil
}

func stepRemoveProperty(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	name, rawName, _, _, err := l.nameOrMapping(n, "removeProperty", "name", false)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.RemoveProperty(name)
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:         stepID,
		Kind:       "removeProperty",
		Label:      "removeProperty " + rawName,
		Attributes: map[string]string{"name": rawName},
		Line:       line,
		Column:     col,
	}, nil
}

func stepRemoveProperties(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	pattern, rawPattern, m, _, err := l.nameOrMapping(n, "removeProperties", "pattern", false, "excludePattern")
	if err != nil {
		return nil, err
	}
	excludes, err := l.excludePatterns(m)
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.RemoveProperties(pattern, excludes...)
	}
	attrs := map[string]string{"pattern": rawPattern}
	if len(excludes) > 0 {
		attrs["excludePattern"] = strings.Join(excludes, ",")
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:         stepID,
		Kind:       "removeProperties",
		Label:      "removeProperties " + rawPattern,
		Attributes: attrs,
		Line:       line,
		Column:     col,
	}, nil
}

func stepLog(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	// Secrets are explicitly disallowed in log steps to prevent credential leakage.
	msg, rawMsg, _, valNode, err := l.nameOrMapping(n, "log", "message", false)
	if err != nil {
		return nil, err
	}
	checkMsg := sanitizePlaceholdersForSimpleCheck(msg)
	if _, err := gocamel.ParseSimpleTemplate(checkMsg); err != nil {
		return nil, nodeError(valNode, "log: invalid simple expression %q: %v", rawMsg, err)
	}
	if b != nil {
		b.LogSimple(msg)
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:         stepID,
		Kind:       "log",
		Label:      "log " + truncateSnippet(rawMsg, 48),
		Expression: &ExpressionNode{Language: langSimple, Text: rawMsg},
		Line:       line,
		Column:     col,
	}, nil
}

func stepProcess(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "process", "ref")
	if err != nil {
		return nil, err
	}
	ref, rawRef, _, err := l.requiredStrOpt(m, "ref", "process", false)
	if err != nil {
		return nil, err
	}
	l.recordBean(ref, "process")
	// Resolved at runtime, like the fluent ProcessRef, so processors may be
	// registered after the routes are loaded.
	if b != nil {
		b.ProcessRef(ref)
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "process",
		Label:  "process " + rawRef,
		Ref:    rawRef,
		Line:   m.node.Line,
		Column: m.node.Column,
	}, nil
}

func stepStop(_ *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	if _, err := stepMapping(n, "stop"); err != nil {
		return nil, err
	}
	if b != nil {
		b.Stop()
	}
	line, col := nodePos(n)
	return &StepNode{
		ID:     stepID,
		Kind:   "stop",
		Label:  "stop",
		Line:   line,
		Column: col,
	}, nil
}

// ---------------------------------------------------------------------------
// Routing EIPs
// ---------------------------------------------------------------------------

// stepFilter follows Apache Camel semantics when "steps" is given: only the
// nested steps are skipped for non-matching exchanges and the route goes on.
// Without "steps", it maps to the fluent Filter: non-matching exchanges stop.
func stepFilter(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "filter", append([]string{"steps"}, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "filter")
	if err != nil {
		return nil, err
	}
	resolved, err := l.requireSimple(e, "filter")
	if err != nil {
		return nil, err
	}
	sn := &StepNode{
		ID:         stepID,
		Kind:       "filter",
		Label:      "filter " + truncateSnippet(e.text, 48),
		Expression: exprNode(e),
		Line:       m.node.Line,
		Column:     m.node.Column,
	}
	if !m.has("steps") {
		if b != nil {
			b.Filter(resolved)
		}
		return sn, nil
	}
	var body gocamel.ProcessorContainer
	if b != nil {
		p := gocamel.NewPipeline()
		b.Process(gocamel.NewChoiceProcessor().When(resolved, p))
		body = p
	}
	children, err := l.within(b, body, m.get("steps"), "filter", stepID)
	if err != nil {
		return nil, err
	}
	sn.Steps = children
	return sn, nil
}

func stepChoice(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "choice", "when", "otherwise")
	if err != nil {
		return nil, err
	}
	whens := m.get("when")
	if whens == nil || whens.Kind != yaml.SequenceNode || len(whens.Content) == 0 {
		return nil, nodeError(n, "choice requires a non-empty \"when\" list")
	}

	var choice *gocamel.ChoiceProcessor
	if b != nil {
		choice = gocamel.NewChoiceProcessor()
		b.Process(choice)
	}

	sn := &StepNode{
		ID:     stepID,
		Kind:   "choice",
		Label:  "choice",
		Line:   m.node.Line,
		Column: m.node.Column,
	}

	for i, w := range whens.Content {
		wm, err := asMapping(w, "when", append([]string{"steps"}, expressionKeys...)...)
		if err != nil {
			return nil, err
		}
		e, err := requiredExpression(wm, "when")
		if err != nil {
			return nil, err
		}
		resolved, err := l.requireSimple(e, "when")
		if err != nil {
			return nil, err
		}
		branchID := fmt.Sprintf("%s/when-%d", stepID, i)
		var body gocamel.ProcessorContainer
		if choice != nil {
			p := gocamel.NewPipeline()
			choice.When(resolved, p)
			body = p
		}
		children, err := l.within(b, body, wm.get("steps"), "when", branchID)
		if err != nil {
			return nil, err
		}
		sn.Branches = append(sn.Branches, &BranchNode{
			ID:         branchID,
			Kind:       "when",
			Label:      "when " + truncateSnippet(e.text, 48),
			Expression: exprNode(e),
			Steps:      children,
			Line:       wm.node.Line,
			Column:     wm.node.Column,
		})
	}
	if o := m.get("otherwise"); o != nil {
		om, err := stepMapping(o, "otherwise", "steps")
		if err != nil {
			return nil, err
		}
		branchID := stepID + "/otherwise"
		var body gocamel.ProcessorContainer
		if choice != nil {
			p := gocamel.NewPipeline()
			choice.Otherwise(p)
			body = p
		}
		children, err := l.within(b, body, om.get("steps"), "otherwise", branchID)
		if err != nil {
			return nil, err
		}
		line, col := nodePos(o)
		sn.Branches = append(sn.Branches, &BranchNode{
			ID:     branchID,
			Kind:   "otherwise",
			Label:  "otherwise",
			Steps:  children,
			Line:   line,
			Column: col,
		})
	}
	return sn, nil
}

// stepSplit supports:
//
//	split:
//	  tokenize: ","            # split the body (as a string) on a token
//	  xpath: "/orders/order"   # or split an XML document by XPath
//	  simple: "${body}"        # or split the result of an expression
//	  parallelProcessing: true
//	  maxConcurrency: 4
//	  aggregationStrategy: myStrategy
//	  steps: [...]
//
// When both tokenize and simple/constant are given, the expression result is
// converted to a string and split on the token.
func stepSplit(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	allowed := append([]string{"tokenize", "xpath", "parallelProcessing", "maxConcurrency", "aggregationStrategy", "steps"}, expressionKeys...)
	m, err := asMapping(n, "split", allowed...)
	if err != nil {
		return nil, err
	}
	e, hasExpr, err := parseExpression(m, "split")
	if err != nil {
		return nil, err
	}
	token, rawToken, hasToken, err := l.splitToken(m)
	if err != nil {
		return nil, err
	}
	xpathExpr, rawXPath, hasXPath, xpathUnresolved, err := l.splitXPath(m)
	if err != nil {
		return nil, err
	}
	if hasXPath && (hasExpr || hasToken) {
		return nil, nodeError(n, "split: xpath cannot be combined with tokenize or another expression")
	}
	if !hasExpr && !hasToken && !hasXPath {
		return nil, nodeError(n, "split requires an expression (simple), xpath, or a tokenize token")
	}

	var expr func(*gocamel.Exchange) (any, error)
	if hasXPath {
		if !xpathUnresolved {
			compiledXPath, err := gocamel.CompileXPath(xpathExpr)
			if err != nil {
				return nil, nodeError(m.get("xpath"), "split: invalid xpath expression %q: %v", rawXPath, err)
			}
			expr = compiledXPath.Split
		}
	} else {
		var value func(*gocamel.Exchange) (any, error)
		switch {
		case hasExpr && e.isSimple():
			_, t, err := l.resolveSimpleText(e, "split")
			if err != nil {
				return nil, err
			}
			if t != nil {
				value = t.EvaluateValue
			}
		case hasExpr:
			res, _, err := l.resolveScalarText(e.node, e.text, false)
			if err != nil {
				return nil, err
			}
			value = func(*gocamel.Exchange) (any, error) { return res, nil }
		default:
			value = func(ex *gocamel.Exchange) (any, error) { return ex.GetIn().GetBody(), nil }
		}
		expr = value
		if hasToken && value != nil {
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
	}

	parallel, parallelUnresolved, err := l.boolOpt(m, "parallelProcessing")
	if err != nil {
		return nil, err
	}
	maxConc, hasMaxConc, maxConcUnresolved, err := l.intOpt(m, "maxConcurrency")
	if err != nil {
		return nil, err
	}
	strategy, stratName, err := l.aggregationStrategy(m)
	if err != nil {
		return nil, err
	}

	var container gocamel.ProcessorContainer
	if b != nil {
		s := gocamel.NewSplitter(expr)
		if !parallelUnresolved {
			s.SetParallelProcessing(parallel)
		}
		if hasMaxConc && !maxConcUnresolved {
			s.SetMaxConcurrency(int(maxConc))
		}
		if strategy != nil {
			s.SetAggregationStrategy(strategy)
		}
		b.Process(s)
		container = s
	}

	children, err := l.within(b, container, m.get("steps"), "split", stepID)
	if err != nil {
		return nil, err
	}

	attrs := map[string]string{}
	if hasToken {
		attrs["tokenize"] = rawToken
	}
	if hasXPath {
		attrs["xpath"] = rawXPath
	}
	if m.has("parallelProcessing") && !parallelUnresolved {
		attrs["parallelProcessing"] = strconv.FormatBool(parallel)
	}
	if hasMaxConc && !maxConcUnresolved {
		attrs["maxConcurrency"] = strconv.FormatInt(maxConc, 10)
	}
	if len(attrs) == 0 {
		attrs = nil
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "split",
		Label:      "split",
		Expression: exprNode(e),
		Ref:        stratName,
		Attributes: attrs,
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// splitToken reads "tokenize: ," or "tokenize: {token: ,}".
func (l *loader) splitToken(m *mapping) (resolved, raw string, ok bool, err error) {
	n := m.get("tokenize")
	if n == nil {
		return "", "", false, nil
	}
	resolved, raw, _, _, err = l.nameOrMapping(n, "tokenize", "token", false)
	if err != nil {
		return "", "", false, err
	}
	if raw == "" || resolved == "" {
		return "", "", false, nodeError(n, "tokenize token must not be empty")
	}
	return resolved, raw, true, nil
}

// splitXPath reads "xpath: /orders/order" or "xpath: {expression: /orders/order}".
func (l *loader) splitXPath(m *mapping) (resolved, raw string, ok, unresolved bool, err error) {
	n := m.get("xpath")
	if n == nil {
		return "", "", false, false, nil
	}
	resolved, raw, _, _, err = l.nameOrMapping(n, "xpath", "expression", false)
	if err != nil {
		return "", "", false, false, err
	}
	unresolved = strings.Contains(resolved, "{{")
	if raw == "" || (!unresolved && resolved == "") {
		return "", "", false, false, nodeError(n, "xpath expression must not be empty")
	}
	return resolved, raw, true, unresolved, nil
}

// stepAggregate maps the Aggregator EIP:
//
//	aggregate:
//	  correlationExpression:
//	    simple: "${header.orderId}"
//	  completionSize: 2
//	  completionTimeout: 30s
//	  completionPredicate:
//	    simple: "${exchangeProperty.CamelAggregatorSize} >= 2"
//	  aggregationStrategy: groupedMessage  # optional; defaults to groupedBody
//	  aggregationRepository: myRepo        # optional; defaults to in-memory repository
//	  steps:                               # optional; nested downstream steps
//	    - to: direct:combined
func stepAggregate(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(
		n,
		"aggregate",
		"correlationExpression",
		"completionSize",
		"completionTimeout",
		"completionPredicate",
		"aggregationStrategy",
		"aggregationRepository",
		"steps",
	)
	if err != nil {
		return nil, err
	}

	corrNode := m.get("correlationExpression")
	if corrNode == nil {
		return nil, nodeError(n, "aggregate requires a \"correlationExpression\"")
	}
	corrExpr, err := parseNamedExpression(corrNode, "aggregate correlationExpression", true)
	if err != nil {
		return nil, err
	}
	var corrFn func(*gocamel.Exchange) string
	if corrExpr.isSimple() {
		_, tmpl, err := l.resolveSimpleText(corrExpr, "aggregate correlationExpression")
		if err != nil {
			return nil, err
		}
		corrFn = func(ex *gocamel.Exchange) string {
			val, evalErr := tmpl.EvaluateAsString(ex)
			if evalErr != nil {
				gocamel.LogError("aggregate: failed to evaluate correlationExpression", "error", evalErr)
				return ""
			}
			return val
		}
	} else {
		resolvedConst, _, err := l.resolveScalarText(corrExpr.node, corrExpr.text, false)
		if err != nil {
			return nil, err
		}
		corrFn = func(*gocamel.Exchange) string {
			return resolvedConst
		}
	}

	attrs := map[string]string{}

	compSize, hasSize, sizeUnresolved, err := l.intOpt(m, "completionSize")
	if err != nil {
		return nil, err
	}
	if hasSize {
		if !sizeUnresolved && compSize <= 0 {
			return nil, nodeError(m.get("completionSize"), "aggregate completionSize must be positive, got %d", compSize)
		}
		if sizeUnresolved {
			rawSize, _ := scalar(m.get("completionSize"), "completionSize")
			attrs["completionSize"] = rawSize
		} else {
			attrs["completionSize"] = strconv.FormatInt(compSize, 10)
		}
	}

	compTimeout, rawTimeout, hasTimeout, timeoutUnresolved, err := l.durationOpt(m, "completionTimeout")
	if err != nil {
		return nil, err
	}
	if hasTimeout {
		if !timeoutUnresolved && compTimeout <= 0 {
			return nil, nodeError(m.get("completionTimeout"), "aggregate completionTimeout must be positive, got %s", compTimeout)
		}
		if timeoutUnresolved {
			attrs["completionTimeout"] = rawTimeout
		} else {
			attrs["completionTimeout"] = compTimeout.String()
		}
	}

	var predFn func(*gocamel.Exchange) bool
	hasPred := false
	if predNode := m.get("completionPredicate"); predNode != nil {
		hasPred = true
		predExpr, err := parseNamedExpression(predNode, "aggregate completionPredicate", false)
		if err != nil {
			return nil, err
		}
		resolvedPred, err := l.requireSimple(predExpr, "aggregate completionPredicate")
		if err != nil {
			return nil, err
		}
		attrs["completionPredicate"] = predExpr.text
		if b != nil || !strings.Contains(resolvedPred, "{{") {
			predTmpl, err := gocamel.ParseSimpleTemplate(resolvedPred)
			if err != nil {
				return nil, nodeError(predExpr.node, "aggregate completionPredicate: invalid simple predicate %q: %v", predExpr.text, err)
			}
			if err := predTmpl.PredicateError(); err != nil {
				return nil, nodeError(predExpr.node, "aggregate completionPredicate: invalid simple predicate %q: %v", predExpr.text, err)
			}
			predFn = func(ex *gocamel.Exchange) bool {
				matched, evalErr := predTmpl.EvaluateAsBool(ex)
				if evalErr != nil {
					gocamel.LogError("aggregate: failed to evaluate completionPredicate", "error", evalErr)
					return false
				}
				return matched
			}
		}
	}

	if !hasSize && !hasTimeout && !hasPred {
		return nil, nodeError(n, "aggregate requires at least one completion condition (completionSize, completionTimeout, or completionPredicate)")
	}

	strategy, stratName, err := l.aggregationStrategy(m)
	if err != nil {
		return nil, err
	}
	if strategy == nil && stratName == "" {
		strategy = gocamel.NewGroupedBodyAggregationStrategy()
		stratName = "groupedBody"
	}
	if stratName != "" {
		attrs["aggregationStrategy"] = stratName
	}

	var repo gocamel.AggregationRepository = gocamel.NewMemoryAggregationRepository()
	var repoName string
	if rn := m.get("aggregationRepository"); rn != nil {
		if repo, repoName, err = lookupBean[gocamel.AggregationRepository](l, rn, "aggregationRepository"); err != nil {
			return nil, err
		}
		if repoName != "" {
			attrs["aggregationRepository"] = repoName
		}
	}

	var childContainer gocamel.ProcessorContainer
	hasSteps := false
	if stepsNode := resolve(m.get("steps")); stepsNode != nil && !(stepsNode.Kind == yaml.ScalarNode && stepsNode.Tag == "!!null") {
		hasSteps = true
	}

	if b != nil {
		agg := gocamel.NewAggregator(corrFn, strategy, repo)
		if hasSize && !sizeUnresolved {
			agg.SetCompletionSize(int(compSize))
		}
		if hasTimeout && !timeoutUnresolved {
			agg.SetCompletionTimeout(compTimeout)
		}
		if predFn != nil {
			agg.SetCompletionPredicate(predFn)
		}
		b.Aggregate(agg)
		if hasSteps {
			pipe := gocamel.NewPipeline()
			b.Process(pipe)
			childContainer = pipe
		}
	}

	var children []*StepNode
	if hasSteps {
		children, err = l.within(b, childContainer, m.get("steps"), "aggregate", stepID)
		if err != nil {
			return nil, err
		}
	}

	if len(attrs) == 0 {
		attrs = nil
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "aggregate",
		Label:      "aggregate " + truncateSnippet(corrExpr.text, 36),
		Expression: exprNode(corrExpr),
		Ref:        stratName,
		Attributes: attrs,
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// parseNamedExpression parses a nested expression node (such as
// correlationExpression or completionPredicate). It accepts either a mapping
// ({ simple: "...", constant: "...", expression: ... }) or a scalar Simple
// expression shorthand ("${header.key}").
func parseNamedExpression(n *yaml.Node, what string, allowConstant bool) (*expression, error) {
	r := resolve(n)
	if r != nil && r.Kind == yaml.ScalarNode && r.Tag != "!!null" {
		text, err := scalar(r, what)
		if err != nil {
			return nil, err
		}
		return &expression{language: langSimple, text: text, node: r}, nil
	}
	allowed := []string{langSimple, "expression"}
	if allowConstant {
		allowed = expressionKeys
	}
	em, err := asMapping(n, what, allowed...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(em, what)
	if err != nil {
		return nil, err
	}
	if !allowConstant && !e.isSimple() {
		return nil, nodeError(e.node, "%s only supports the simple language", what)
	}
	return e, nil
}

func stepLoop(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "loop", append([]string{"steps"}, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "loop")
	if err != nil {
		return nil, err
	}
	var container gocamel.ProcessorContainer
	if e.isSimple() {
		resolved, _, err := l.resolveSimpleText(e, "loop")
		if err != nil {
			return nil, err
		}
		if b != nil {
			loop, err := gocamel.NewSimpleLoopProcessor(resolved)
			if err != nil {
				return nil, nodeError(e.node, "loop: %v", err)
			}
			b.Process(loop)
			container = loop
		}
	} else {
		resolved, unresolved, err := l.resolveScalarText(e.node, e.text, false)
		if err != nil {
			return nil, err
		}
		if !unresolved {
			count, err := strconv.Atoi(strings.TrimSpace(resolved))
			if err != nil || count < 0 {
				return nil, nodeError(e.node, "loop constant must be a non-negative integer, got %q", resolved)
			}
			if b != nil {
				loop := gocamel.NewStaticLoopProcessor(count)
				b.Process(loop)
				container = loop
			}
		}
	}
	children, err := l.within(b, container, m.get("steps"), "loop", stepID)
	if err != nil {
		return nil, err
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "loop",
		Label:      "loop " + truncateSnippet(e.text, 32),
		Expression: exprNode(e),
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepMulticast sends a copy of the exchange to every step of its list: each
// step is one branch. Use a "pipeline" step for multi-step branches.
func stepMulticast(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "multicast", "parallelProcessing", "aggregationStrategy", "steps")
	if err != nil {
		return nil, err
	}
	parallel, parallelUnresolved, err := l.boolOpt(m, "parallelProcessing")
	if err != nil {
		return nil, err
	}
	strategy, stratName, err := l.aggregationStrategy(m)
	if err != nil {
		return nil, err
	}
	var container gocamel.ProcessorContainer
	if b != nil {
		mc := gocamel.NewMulticast()
		if !parallelUnresolved {
			mc.SetParallelProcessing(parallel)
		}
		if strategy != nil {
			mc.SetAggregationStrategy(strategy)
		}
		b.Process(mc)
		container = mc
	}
	children, err := l.within(b, container, m.get("steps"), "multicast", stepID)
	if err != nil {
		return nil, err
	}
	var attrs map[string]string
	if m.has("parallelProcessing") && !parallelUnresolved {
		attrs = map[string]string{"parallelProcessing": strconv.FormatBool(parallel)}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "multicast",
		Label:      "multicast",
		Ref:        stratName,
		Attributes: attrs,
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

func stepPipeline(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "pipeline", "steps")
	if err != nil {
		return nil, err
	}
	var container gocamel.ProcessorContainer
	if b != nil {
		p := gocamel.NewPipeline()
		b.Process(p)
		container = p
	}
	children, err := l.within(b, container, m.get("steps"), "pipeline", stepID)
	if err != nil {
		return nil, err
	}
	return &StepNode{
		ID:     stepID,
		Kind:   "pipeline",
		Label:  "pipeline",
		Steps:  children,
		Line:   m.node.Line,
		Column: m.node.Column,
	}, nil
}

// stepDoTry maps doTry/doCatch/doFinally. A doCatch "exception" entry matches
// when the error message contains it (GoCamel errors carry no class names);
// a doCatch without "exception" catches every error.
func stepDoTry(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "doTry", "steps", "doCatch", "doFinally")
	if err != nil {
		return nil, err
	}
	var tp *gocamel.TryProcessor
	var tryContainer gocamel.ProcessorContainer
	if b != nil {
		tp = gocamel.NewTryProcessor()
		tryBlock := gocamel.NewPipeline()
		tp.SetTryBlock(tryBlock)
		b.Process(tp)
		tryContainer = tryBlock
	}

	sn := &StepNode{
		ID:     stepID,
		Kind:   "doTry",
		Label:  "doTry",
		Line:   m.node.Line,
		Column: m.node.Column,
	}

	tryID := stepID + "/try"
	tryChildren, err := l.within(b, tryContainer, m.get("steps"), "doTry", tryID)
	if err != nil {
		return nil, err
	}
	sn.Branches = append(sn.Branches, &BranchNode{
		ID:     tryID,
		Kind:   "try",
		Label:  "try",
		Steps:  tryChildren,
		Line:   m.node.Line,
		Column: m.node.Column,
	})

	if c := m.get("doCatch"); c != nil {
		if c.Kind != yaml.SequenceNode {
			return nil, nodeError(c, "doCatch must be a list")
		}
		for i, item := range c.Content {
			cm, err := asMapping(item, "doCatch", "exception", "steps")
			if err != nil {
				return nil, err
			}
			rawPatterns, err := stringList(cm.get("exception"), "exception")
			if err != nil {
				return nil, err
			}
			patterns := make([]string, len(rawPatterns))
			excNode := cm.get("exception")
			for j, rp := range rawPatterns {
				res, _, err := l.resolveScalarText(excNode, rp, false)
				if err != nil {
					return nil, err
				}
				patterns[j] = res
			}
			label := "doCatch *"
			if len(patterns) > 0 {
				label = "doCatch " + strings.Join(patterns, ", ")
			} else {
				patterns = []string{""}
			}
			var body gocamel.ProcessorContainer
			if tp != nil {
				p := gocamel.NewPipeline()
				for _, pat := range patterns {
					tp.AddCatchClause(pat, p)
				}
				body = p
			}
			catchID := fmt.Sprintf("%s/doCatch-%d", stepID, i)
			catchChildren, err := l.within(b, body, cm.get("steps"), "doCatch", catchID)
			if err != nil {
				return nil, err
			}
			sn.Branches = append(sn.Branches, &BranchNode{
				ID:         catchID,
				Kind:       "doCatch",
				Label:      label,
				Exceptions: rawPatterns,
				Steps:      catchChildren,
				Line:       cm.node.Line,
				Column:     cm.node.Column,
			})
		}
	}

	if f := m.get("doFinally"); f != nil {
		fm, err := stepMapping(f, "doFinally", "steps")
		if err != nil {
			return nil, err
		}
		var body gocamel.ProcessorContainer
		if tp != nil {
			p := gocamel.NewPipeline()
			tp.SetFinallyBlock(p)
			body = p
		}
		finID := stepID + "/doFinally"
		finChildren, err := l.within(b, body, fm.get("steps"), "doFinally", finID)
		if err != nil {
			return nil, err
		}
		line, col := nodePos(f)
		sn.Branches = append(sn.Branches, &BranchNode{
			ID:     finID,
			Kind:   "doFinally",
			Label:  "doFinally",
			Steps:  finChildren,
			Line:   line,
			Column: col,
		})
	}
	return sn, nil
}

func stepRecipientList(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	return l.routingExpression(b, n, "recipientList", stepID, func(text string, m *mapping) (map[string]string, error) {
		parallel, unresolved, err := l.boolOpt(m, "parallelProcessing")
		if err != nil {
			return nil, err
		}
		if b != nil {
			def := b.RecipientList(text)
			if parallel && !unresolved {
				def.ParallelProcessing()
			}
			def.End()
		}
		if m.has("parallelProcessing") && !unresolved {
			return map[string]string{"parallelProcessing": strconv.FormatBool(parallel)}, nil
		}
		return nil, nil
	}, "parallelProcessing")
}

func stepRoutingSlip(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	return l.routingExpression(b, n, "routingSlip", stepID, func(text string, _ *mapping) (map[string]string, error) {
		if b != nil {
			b.RoutingSlip(text)
		}
		return nil, nil
	})
}

func stepDynamicRouter(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	return l.routingExpression(b, n, "dynamicRouter", stepID, func(text string, _ *mapping) (map[string]string, error) {
		if b != nil {
			b.DynamicRouter(text)
		}
		return nil, nil
	})
}

// routingExpression handles the steps driven by a URI-list expression:
// "simple" is evaluated per exchange, "constant" is a static comma-separated list.
func (l *loader) routingExpression(_ *gocamel.RouteBuilder, n *yaml.Node, what, stepID string, apply func(string, *mapping) (map[string]string, error), extra ...string) (*StepNode, error) {
	m, err := asMapping(n, what, append(extra, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, what)
	if err != nil {
		return nil, err
	}
	var resolved string
	if e.isSimple() {
		resolved, _, err = l.resolveSimpleText(e, what)
		if err != nil {
			return nil, err
		}
	} else {
		resolved, _, err = l.resolveScalarText(e.node, e.text, false)
		if err != nil {
			return nil, err
		}
	}
	attrs, err := apply(resolved, m)
	if err != nil {
		return nil, err
	}
	return &StepNode{
		ID:         stepID,
		Kind:       what,
		Label:      what + " (" + e.language + ")",
		Expression: exprNode(e),
		Attributes: attrs,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// ---------------------------------------------------------------------------
// Flow control
// ---------------------------------------------------------------------------

// stepDelay accepts "delay: 500", "delay: {constant: 2s}" or a Simple
// expression evaluated per exchange (milliseconds or Go duration).
func stepDelay(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	if isScalar(n) {
		d, raw, unresolved, err := l.durationNode(n, "delay")
		if err != nil {
			return nil, err
		}
		if b != nil && !unresolved {
			b.Delay(d)
		}
		labelVal := raw
		if !unresolved {
			labelVal = d.String()
		}
		line, col := nodePos(n)
		return &StepNode{
			ID:         stepID,
			Kind:       "delay",
			Label:      "delay " + labelVal,
			Attributes: map[string]string{"duration": labelVal},
			Line:       line,
			Column:     col,
		}, nil
	}
	m, err := asMapping(n, "delay", expressionKeys...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "delay")
	if err != nil {
		return nil, err
	}
	if !e.isSimple() {
		d, raw, unresolved, err := l.durationNode(e.node, "delay")
		if err != nil {
			return nil, err
		}
		if b != nil && !unresolved {
			b.Delay(d)
		}
		labelVal := raw
		if !unresolved {
			labelVal = d.String()
		}
		return &StepNode{
			ID:         stepID,
			Kind:       "delay",
			Label:      "delay " + labelVal,
			Expression: exprNode(e),
			Attributes: map[string]string{"duration": labelVal},
			Line:       m.node.Line,
			Column:     m.node.Column,
		}, nil
	}
	_, t, err := l.resolveSimpleText(e, "delay")
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.DelayFunc(func(ex *gocamel.Exchange) (time.Duration, error) {
			s, err := t.EvaluateAsString(ex)
			if err != nil {
				return 0, fmt.Errorf("delay expression: %w", err)
			}
			return parseRuntimeDuration(s)
		})
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "delay",
		Label:      "delay " + truncateSnippet(e.text, 32),
		Expression: exprNode(e),
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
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
func stepThrottle(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	if isScalar(n) {
		maxReq, unresolved, err := l.intNode(n, "throttle")
		if err != nil {
			return nil, err
		}
		if b != nil && !unresolved {
			b.Throttle(maxReq, time.Second)
		}
		rawVal, _ := scalar(n, "throttle")
		labelVal := rawVal
		if !unresolved {
			labelVal = strconv.FormatInt(maxReq, 10)
		}
		line, col := nodePos(n)
		return &StepNode{
			ID:         stepID,
			Kind:       "throttle",
			Label:      "throttle " + labelVal + "/1s",
			Attributes: map[string]string{"maxRequests": labelVal, "timePeriod": "1s"},
			Line:       line,
			Column:     col,
		}, nil
	}
	m, err := asMapping(n, "throttle", "constant", "timePeriodMillis", "timePeriod")
	if err != nil {
		return nil, err
	}
	cn := m.get("constant")
	if cn == nil {
		return nil, nodeError(n, "throttle requires \"constant\" (maximum requests per period)")
	}
	maxReq, maxUnresolved, err := l.intNode(cn, "throttle constant")
	if err != nil {
		return nil, err
	}
	if m.has("timePeriodMillis") && m.has("timePeriod") {
		return nil, nodeError(n, "throttle: use either timePeriodMillis or timePeriod, not both")
	}
	period := time.Second
	periodDisplay := period.String()
	periodUnresolved := false
	for _, key := range []string{"timePeriodMillis", "timePeriod"} {
		if d, rawD, ok, unres, err := l.durationOpt(m, key); err != nil {
			return nil, err
		} else if ok {
			if unres {
				periodUnresolved = true
				periodDisplay = rawD
			} else {
				period = d
				periodDisplay = d.String()
			}
		}
	}
	if b != nil && !maxUnresolved && !periodUnresolved {
		b.Throttle(maxReq, period)
	}
	maxDisplay, _ := scalar(cn, "throttle constant")
	if !maxUnresolved {
		maxDisplay = strconv.FormatInt(maxReq, 10)
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "throttle",
		Label:      "throttle " + maxDisplay + "/" + periodDisplay,
		Attributes: map[string]string{"maxRequests": maxDisplay, "timePeriod": periodDisplay},
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepSample accepts "sample: 1s", "sample: {samplePeriod: 1000}" or
// "sample: {messageFrequency: 10}".
func stepSample(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	if isScalar(n) {
		d, raw, unresolved, err := l.durationNode(n, "sample")
		if err != nil {
			return nil, err
		}
		if b != nil && !unresolved {
			b.Sample(d)
		}
		labelVal := raw
		if !unresolved {
			labelVal = d.String()
		}
		line, col := nodePos(n)
		return &StepNode{
			ID:         stepID,
			Kind:       "sample",
			Label:      "sample " + labelVal,
			Attributes: map[string]string{"samplePeriod": labelVal},
			Line:       line,
			Column:     col,
		}, nil
	}
	m, err := asMapping(n, "sample", "samplePeriod", "messageFrequency")
	if err != nil {
		return nil, err
	}
	switch {
	case m.has("samplePeriod") && m.has("messageFrequency"):
		return nil, nodeError(n, "sample: use either samplePeriod or messageFrequency, not both")
	case m.has("messageFrequency"):
		freq, _, unresolved, err := l.intOpt(m, "messageFrequency")
		if err != nil {
			return nil, err
		}
		if b != nil && !unresolved {
			b.SampleEvery(freq)
		}
		rawVal, _ := scalar(m.get("messageFrequency"), "messageFrequency")
		if !unresolved {
			rawVal = strconv.FormatInt(freq, 10)
		}
		return &StepNode{
			ID:         stepID,
			Kind:       "sample",
			Label:      "sample every " + rawVal,
			Attributes: map[string]string{"messageFrequency": rawVal},
			Line:       m.node.Line,
			Column:     m.node.Column,
		}, nil
	default:
		period := time.Second
		periodDisplay := period.String()
		periodUnresolved := false
		if d, rawD, ok, unres, err := l.durationOpt(m, "samplePeriod"); err != nil {
			return nil, err
		} else if ok {
			if unres {
				periodUnresolved = true
				periodDisplay = rawD
			} else {
				period = d
				periodDisplay = d.String()
			}
		}
		if b != nil && !periodUnresolved {
			b.Sample(period)
		}
		return &StepNode{
			ID:         stepID,
			Kind:       "sample",
			Label:      "sample " + periodDisplay,
			Attributes: map[string]string{"samplePeriod": periodDisplay},
			Line:       m.node.Line,
			Column:     m.node.Column,
		}, nil
	}
}

func stepValidate(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "validate", expressionKeys...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "validate")
	if err != nil {
		return nil, err
	}
	resolved, err := l.requireSimple(e, "validate")
	if err != nil {
		return nil, err
	}
	if b != nil {
		b.Validate(resolved)
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "validate",
		Label:      "validate " + truncateSnippet(e.text, 48),
		Expression: exprNode(e),
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepIdempotentConsumer uses the "idempotentRepository" registry bean, or a
// bounded in-memory repository when none is given.
func stepIdempotentConsumer(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "idempotentConsumer", append([]string{"idempotentRepository"}, expressionKeys...)...)
	if err != nil {
		return nil, err
	}
	e, err := requiredExpression(m, "idempotentConsumer")
	if err != nil {
		return nil, err
	}
	resolved, err := l.requireSimple(e, "idempotentConsumer")
	if err != nil {
		return nil, err
	}
	var repo gocamel.IdempotentRepository = gocamel.NewMemoryIdempotentRepository()
	var repoName string
	if rn := m.get("idempotentRepository"); rn != nil {
		if repo, repoName, err = lookupBean[gocamel.IdempotentRepository](l, rn, "idempotentRepository"); err != nil {
			return nil, err
		}
	}
	if b != nil {
		b.IdempotentConsumer(resolved, repo)
	}
	return &StepNode{
		ID:         stepID,
		Kind:       "idempotentConsumer",
		Label:      "idempotentConsumer " + truncateSnippet(e.text, 32),
		Expression: exprNode(e),
		Ref:        repoName,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// ---------------------------------------------------------------------------
// Data formats
// ---------------------------------------------------------------------------

func stepMarshal(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	return l.dataFormat(b, n, "marshal", true, stepID)
}

func stepUnmarshal(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	return l.dataFormat(b, n, "unmarshal", false, stepID)
}

// dataFormat maps "marshal: {json: {...}}" style steps. Supported formats:
// json, xml, csv, zip, tarGz and rss.
func (l *loader) dataFormat(b *gocamel.RouteBuilder, n *yaml.Node, what string, marshal bool, stepID string) (*StepNode, error) {
	formats := []string{"json", "xml", "csv", "zip", "tarGz", "rss"}
	m, err := asMapping(n, what, formats...)
	if err != nil {
		return nil, err
	}
	if len(m.keys) != 1 {
		return nil, nodeError(n, "%s requires exactly one data format (%s)", what, strings.Join(formats, ", "))
	}
	name := m.keys[0].Value
	opts := m.values[name]

	switch name {
	case "json":
		om, err := stepMapping(opts, what+" json", "prettyPrint", "useNumber")
		if err != nil {
			return nil, err
		}
		var jsonOpts []gocamel.JSONOption
		if v, unres, err := l.boolOpt(om, "prettyPrint"); err != nil {
			return nil, err
		} else if !unres && v {
			jsonOpts = append(jsonOpts, gocamel.JSONPrettyPrint(true))
		}
		if v, unres, err := l.boolOpt(om, "useNumber"); err != nil {
			return nil, err
		} else if !unres && v {
			jsonOpts = append(jsonOpts, gocamel.JSONUseNumber(true))
		}
		if b != nil {
			if marshal {
				b.MarshalJson(jsonOpts...)
			} else {
				b.UnmarshalJson(jsonOpts...)
			}
		}
	case "xml":
		om, err := stepMapping(opts, what+" xml", "prettyPrint", "header")
		if err != nil {
			return nil, err
		}
		var xmlOpts []gocamel.XMLOption
		if v, unres, err := l.boolOpt(om, "prettyPrint"); err != nil {
			return nil, err
		} else if !unres && v {
			xmlOpts = append(xmlOpts, gocamel.XMLPrettyPrint(true))
		}
		if om.has("header") {
			v, unres, err := l.boolOpt(om, "header")
			if err != nil {
				return nil, err
			}
			if !unres {
				xmlOpts = append(xmlOpts, gocamel.XMLHeader(v))
			}
		}
		if b != nil {
			if marshal {
				b.MarshalXml(xmlOpts...)
			} else {
				b.UnmarshalXml(xmlOpts...)
			}
		}
	case "csv":
		csvOpts, err := l.csvOptions(opts, what)
		if err != nil {
			return nil, err
		}
		if b != nil {
			if marshal {
				b.MarshalCSV(csvOpts...)
			} else {
				b.UnmarshalCSV(csvOpts...)
			}
		}
	case "zip":
		if _, err := stepMapping(opts, what+" zip"); err != nil {
			return nil, err
		}
		if b != nil {
			if marshal {
				b.MarshalZip()
			} else {
				b.UnmarshalZip()
			}
		}
	case "tarGz":
		if _, err := stepMapping(opts, what+" tarGz"); err != nil {
			return nil, err
		}
		if b != nil {
			if marshal {
				b.MarshalTarGz()
			} else {
				b.UnmarshalTarGz()
			}
		}
	case "rss":
		if _, err := stepMapping(opts, what+" rss"); err != nil {
			return nil, err
		}
		if b != nil {
			if marshal {
				b.Marshal(gocamel.NewRSSDataFormat())
			} else {
				b.Unmarshal(gocamel.NewRSSDataFormat())
			}
		}
	}
	return &StepNode{
		ID:         stepID,
		Kind:       what,
		Label:      what + " " + name,
		Attributes: map[string]string{"format": name},
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

func (l *loader) csvOptions(n *yaml.Node, what string) ([]gocamel.CSVOption, error) {
	om, err := stepMapping(n, what+" csv", "delimiter", "header", "skipHeaderRecord", "captureHeaderRecord", "useMaps", "trim")
	if err != nil {
		return nil, err
	}
	var opts []gocamel.CSVOption
	if d, _, ok, unres, err := l.strOpt(om, "delimiter", false); err != nil {
		return nil, err
	} else if ok && !unres {
		opts = append(opts, gocamel.CSVDelimiter(d))
	}
	if h := om.get("header"); h != nil {
		headers, err := stringList(h, "header")
		if err != nil {
			return nil, err
		}
		resolved := make([]string, len(headers))
		for i, item := range headers {
			v, _, err := l.resolveScalarText(h, item, false)
			if err != nil {
				return nil, err
			}
			resolved[i] = v
		}
		opts = append(opts, gocamel.CSVHeader(resolved...))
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
		v, unres, err := l.boolOpt(om, f.key)
		if err != nil {
			return nil, err
		}
		if !unres {
			opts = append(opts, f.opt(v))
		}
	}
	return opts, nil
}
