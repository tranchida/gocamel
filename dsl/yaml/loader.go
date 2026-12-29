package yamldsl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tranchida/gocamel"
	"go.yaml.in/yaml/v3"
)

// MaxDocumentSize bounds the size of a YAML route definition read by
// LoadRoutes and ParseGraph (16 MiB). Route files are configuration, never
// bulk data.
const MaxDocumentSize = 16 << 20

// LoadRoutesFromFile reads a YAML route file and adds its routes to ctx.
// See LoadRoutes.
func LoadRoutesFromFile(ctx *gocamel.CamelContext, path string, opts ...Option) ([]*gocamel.Route, error) {
	f, err := os.Open(path) // #nosec G304 -- the route file path is trusted configuration.
	if err != nil {
		return nil, fmt.Errorf("yaml dsl: failed to open route file %s: %w", path, err)
	}
	defer f.Close()
	routes, err := LoadRoutes(ctx, f, opts...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return routes, nil
}

// LoadRoutesFromBytes parses YAML route definitions and adds the routes to
// ctx. See LoadRoutes.
func LoadRoutesFromBytes(ctx *gocamel.CamelContext, data []byte, opts ...Option) ([]*gocamel.Route, error) {
	return LoadRoutes(ctx, bytes.NewReader(data), opts...)
}

// LoadRoutes parses YAML route definitions written in the GoCamel YAML DSL (a
// subset of the Apache Camel YAML DSL) and adds the resulting routes to ctx.
//
// The input may hold several YAML documents separated by "---"; each one must
// be a list of "route" or "from" entries. Loading is atomic: if any route is
// invalid, no route of the input is left in ctx and the returned error points
// at the offending line.
//
// Pass WithPropertyResolver and WithSecretResolver to resolve {{prop:...}} and
// {{secret:...}} placeholders. Resolved secret values are scrubbed from any
// returned error.
//
// Load routes before ctx.Start(), as with the fluent DSL. Route files are
// trusted configuration: they can reference any registered component
// (including exec, sql and file), so never load them from untrusted sources.
func LoadRoutes(ctx *gocamel.CamelContext, r io.Reader, opts ...Option) ([]*gocamel.Route, error) {
	if ctx == nil {
		return nil, errors.New("yaml dsl: CamelContext must not be nil")
	}
	if r == nil {
		return nil, errors.New("yaml dsl: reader must not be nil")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxDocumentSize+1))
	if err != nil {
		return nil, fmt.Errorf("yaml dsl: failed to read routes: %w", err)
	}
	if len(data) > MaxDocumentSize {
		return nil, fmt.Errorf("yaml dsl: route definition exceeds %d bytes", MaxDocumentSize)
	}

	l := newLoader(ctx, false, applyOptions(opts))
	routes, _, err := l.load(data)
	if err != nil {
		for _, route := range routes {
			_ = ctx.RemoveRoute(route)
		}
		return nil, l.scrubError(err)
	}
	return routes, nil
}

// loader turns YAML nodes into GoCamel routes (live mode) and/or a structured
// Graph (dry-run mode), sharing one single validation and parsing engine.
type loader struct {
	ctx    *gocamel.CamelContext
	dryRun bool
	opts   loadOptions

	routeIndex int

	// Graph-wide collected metadata
	graphProps   map[string]struct{}
	graphSecrets map[string]struct{}
	graphSchemes map[string]struct{}
	graphBeans   map[BeanRef]struct{}

	// Per-route collected metadata (reset for each route)
	routeProps   map[string]struct{}
	routeSecrets map[string]struct{}

	// Resolved secret values tracked for error scrubbing (never exported)
	secretSet       map[string]struct{}
	resolvedSecrets []string

	// Shared default in-memory Claim Check repository for claimCheck steps
	// that omit an explicit repository bean reference.
	defaultClaimCheckRepo gocamel.ClaimCheckRepository
}

func newLoader(ctx *gocamel.CamelContext, dryRun bool, opts loadOptions) *loader {
	return &loader{
		ctx:          ctx,
		dryRun:       dryRun,
		opts:         opts,
		graphProps:   make(map[string]struct{}),
		graphSecrets: make(map[string]struct{}),
		graphSchemes: make(map[string]struct{}),
		graphBeans:   make(map[BeanRef]struct{}),
	}
}

func (l *loader) resetRouteTrackers() {
	l.routeProps = make(map[string]struct{})
	l.routeSecrets = make(map[string]struct{})
}

func (l *loader) recordProperty(key string) {
	if key == "" {
		return
	}
	l.graphProps[key] = struct{}{}
	if l.routeProps != nil {
		l.routeProps[key] = struct{}{}
	}
}

func (l *loader) recordSecret(key string) {
	if key == "" {
		return
	}
	l.graphSecrets[key] = struct{}{}
	if l.routeSecrets != nil {
		l.routeSecrets[key] = struct{}{}
	}
}

func (l *loader) recordScheme(scheme string) {
	if scheme == "" {
		return
	}
	l.graphSchemes[scheme] = struct{}{}
}

func (l *loader) recordBean(name, kind string) {
	if name == "" {
		return
	}
	l.graphBeans[BeanRef{Name: name, Kind: kind}] = struct{}{}
}

func (l *loader) validateEndpoint(n *yaml.Node, resolvedURI, displayURI string, hasUnresolved, isDynamicTemplate bool) (string, error) {
	scheme := extractScheme(resolvedURI)
	if scheme == "" {
		scheme = extractScheme(displayURI)
	}
	if scheme != "" {
		l.recordScheme(scheme)
		if len(l.opts.allowedSchemes) > 0 && !l.opts.allowedSchemes[scheme] {
			return "", nodeError(n, "endpoint scheme %q is not allowed", scheme)
		}
		if l.dryRun && l.opts.validationCtx != nil {
			if _, err := l.opts.validationCtx.GetComponent(scheme); err != nil {
				return "", nodeError(n, "unknown component %q in URI %q", scheme, displayURI)
			}
			if !hasUnresolved && !isDynamicTemplate && !strings.Contains(resolvedURI, "${") {
				if _, err := l.opts.validationCtx.CreateEndpoint(resolvedURI); err != nil {
					return "", nodeError(n, "invalid endpoint %q: %v", displayURI, err)
				}
			}
		}
	}
	return scheme, nil
}

// load returns the routes built so far even on error, so the caller can roll
// them back.
func (l *loader) load(data []byte) ([]*gocamel.Route, *Graph, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var routes []*gocamel.Route
	var specs []*RouteSpec
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return routes, nil, fmt.Errorf("yaml dsl: invalid YAML: %w", err)
		}
		if err := checkAliases(&doc); err != nil {
			return routes, nil, err
		}
		root := resolve(&doc)
		if root == nil || (root.Kind == yaml.ScalarNode && root.Tag == "!!null") {
			continue // empty document
		}
		if root.Kind != yaml.SequenceNode {
			return routes, nil, nodeError(root, "a route file must be a list of \"route\" or \"from\" entries")
		}
		for _, item := range root.Content {
			route, spec, err := l.entry(item)
			if err != nil {
				return routes, nil, err
			}
			if route != nil {
				routes = append(routes, route)
			}
			if spec != nil {
				specs = append(specs, spec)
			}
		}
	}
	if len(specs) == 0 {
		return nil, nil, errors.New("yaml dsl: no route defined")
	}
	graph := &Graph{
		Routes:          specs,
		Properties:      sortedKeys(l.graphProps),
		Secrets:         sortedKeys(l.graphSecrets),
		EndpointSchemes: sortedKeys(l.graphSchemes),
		ReferencedBeans: sortedBeanRefs(l.graphBeans),
	}
	return routes, graph, nil
}

// entry builds one top-level list item: either "route: {...}" or the
// "from: {...}" shorthand.
func (l *loader) entry(n *yaml.Node) (*gocamel.Route, *RouteSpec, error) {
	m, err := asMapping(n, "route entry")
	if err != nil {
		return nil, nil, err
	}
	if len(m.keys) != 1 {
		return nil, nil, nodeError(n, "a route entry must have exactly one key (route or from)")
	}
	key := m.keys[0]
	switch key.Value {
	case "route":
		return l.route(m.get("route"))
	case "from":
		return l.build(m.get("from"), nil, key.Line, key.Column)
	case "beans", "routeConfiguration", "routeTemplate", "templatedRoute", "rest", "errorHandler", "intercept", "onException":
		return nil, nil, nodeError(key, "%q is not supported by the GoCamel YAML DSL: register beans and error handling in Go, or declare them inside a route", key.Value)
	default:
		return nil, nil, nodeError(key, "unknown route entry %q (expected route or from)", key.Value)
	}
}

func (l *loader) route(n *yaml.Node) (*gocamel.Route, *RouteSpec, error) {
	m, err := asMapping(n, "route", "id", "description", "from", "errorHandler", "onException", "messageHistory")
	if err != nil {
		return nil, nil, err
	}
	from := m.get("from")
	if from == nil {
		return nil, nil, nodeError(n, "route requires a \"from\"")
	}
	return l.build(from, m, m.node.Line, m.node.Column)
}

// build creates the route (in live mode) and RouteSpec (always) from its
// "from" node and the optional route-level settings.
func (l *loader) build(fromNode *yaml.Node, route *mapping, line, col int) (*gocamel.Route, *RouteSpec, error) {
	l.resetRouteTrackers()
	routeIdx := l.routeIndex
	l.routeIndex++

	ep, err := l.parseEndpointURI(fromNode, "from", false, "steps")
	if err != nil {
		return nil, nil, err
	}
	if ep.mapping == nil {
		return nil, nil, nodeError(fromNode, "from must be a mapping with \"uri\" and \"steps\"")
	}

	spec := &RouteSpec{
		From: EndpointNode{
			URI:        ep.displayURI,
			Scheme:     ep.scheme,
			Parameters: ep.paramsDisplay,
			Line:       ep.line,
			Column:     ep.column,
		},
		Line:   line,
		Column: col,
	}

	var b *gocamel.RouteBuilder
	if !l.dryRun {
		b = l.ctx.CreateRouteBuilder().From(ep.resolvedURI)
	}
	// The builder registered the route in the context. On a YAML error,
	// detach it: Build() already does so when the builder recorded an error,
	// otherwise the route is built and removed explicitly.
	fail := func(err error) (*gocamel.Route, *RouteSpec, error) {
		if b != nil {
			if builtRoute, buildErr := b.Build(); buildErr == nil {
				_ = l.ctx.RemoveRoute(builtRoute)
			}
		}
		return nil, nil, err
	}

	if route != nil {
		if err := l.routeSettings(b, route, spec); err != nil {
			return fail(err)
		}
	}

	routePrefix := spec.ID
	if routePrefix == "" {
		routePrefix = fmt.Sprintf("route-%d", routeIdx)
	}

	stepNodes, err := l.steps(b, ep.mapping.get("steps"), "from", routePrefix)
	if err != nil {
		return fail(err)
	}
	spec.Steps = stepNodes
	spec.Properties = sortedKeys(l.routeProps)
	spec.Secrets = sortedKeys(l.routeSecrets)

	if l.dryRun {
		return nil, spec, nil
	}

	built, err := b.Build()
	if err != nil {
		return nil, nil, nodeError(fromNode, "invalid route %q: %v", ep.displayURI, err)
	}
	return built, spec, nil
}

func (l *loader) routeSettings(b *gocamel.RouteBuilder, m *mapping, spec *RouteSpec) error {
	if id, _, ok, _, err := l.strOpt(m, "id", false); err != nil {
		return err
	} else if ok && id != "" {
		spec.ID = id
		if b != nil {
			b.SetID(id)
		}
	}
	if desc, _, ok, _, err := l.strOpt(m, "description", false); err != nil {
		return err
	} else if ok {
		spec.Description = desc
		if b != nil {
			b.SetDescription(desc)
		}
	}
	if history, unresolved, err := l.boolOpt(m, "messageHistory"); err != nil {
		return err
	} else if !unresolved && history {
		spec.MessageHistory = true
		if b != nil {
			b.EnableMessageHistory()
		}
	}
	if eh := m.get("errorHandler"); eh != nil {
		ehNode, err := l.errorHandler(b, eh)
		if err != nil {
			return err
		}
		spec.ErrorHandler = ehNode
	}
	if oe := m.get("onException"); oe != nil {
		clauses, err := l.onExceptions(b, oe, spec.ID)
		if err != nil {
			return err
		}
		spec.OnExceptions = clauses
	}
	return nil
}

// onExceptions maps route-level onException clauses:
//
//	onException:
//	  - exception:
//	      - "timeout"
//	    maximumRedeliveries: 2
//	    redeliveryDelay: 100ms
//	    backOffMultiplier: 2
//	    maximumRedeliveryDelay: 5s
//	    handled: true
//	    continued: false
//	    steps:
//	      - to: mock:recovered
func (l *loader) onExceptions(b *gocamel.RouteBuilder, n *yaml.Node, routeID string) ([]*OnExceptionNode, error) {
	r := resolve(n)
	if r == nil || r.Kind != yaml.SequenceNode || len(r.Content) == 0 {
		return nil, nodeError(n, "onException must be a non-empty list")
	}
	prefix := routeID
	if prefix == "" {
		prefix = fmt.Sprintf("route-%d", l.routeIndex-1)
	}
	out := make([]*OnExceptionNode, 0, len(r.Content))
	for i, item := range r.Content {
		cm, err := asMapping(
			item,
			"onException",
			"exception",
			"maximumRedeliveries",
			"redeliveryDelay",
			"backOffMultiplier",
			"maximumRedeliveryDelay",
			"handled",
			"continued",
			"steps",
		)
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
		targets := make([]any, 0, max(len(patterns), 1))
		if len(patterns) == 0 {
			targets = append(targets, gocamel.ErrorPattern("*"))
		} else {
			for _, pat := range patterns {
				targets = append(targets, gocamel.ErrorPattern(pat))
			}
		}

		clauseID := fmt.Sprintf("%s/onException-%d", prefix, i)
		oeNode := &OnExceptionNode{
			ID:         clauseID,
			Exceptions: rawPatterns,
			Line:       cm.node.Line,
			Column:     cm.node.Column,
		}

		var def *gocamel.OnExceptionDefinition
		if b != nil {
			def = b.OnException(targets...)
		}

		if maxRedeliv, ok, unres, err := l.intOpt(cm, "maximumRedeliveries"); err != nil {
			return nil, err
		} else if ok && !unres {
			if maxRedeliv < 0 {
				return nil, nodeError(cm.get("maximumRedeliveries"), "maximumRedeliveries must be >= 0, got %d", maxRedeliv)
			}
			v := int(maxRedeliv)
			oeNode.MaxRedeliveries = &v
			if def != nil {
				def.MaximumRedeliveries(v)
			}
		}

		if d, rawD, ok, unres, err := l.durationOpt(cm, "redeliveryDelay"); err != nil {
			return nil, err
		} else if ok {
			if unres {
				oeNode.RedeliveryDelay = rawD
			} else {
				oeNode.RedeliveryDelay = d.String()
				if def != nil {
					def.RedeliveryDelay(d)
				}
			}
		}

		if s, _, ok, unres, err := l.strOpt(cm, "backOffMultiplier", false); err != nil {
			return nil, err
		} else if ok && !unres {
			var f float64
			if _, err := fmt.Sscanf(s, "%g", &f); err != nil || f < 1 {
				return nil, nodeError(cm.get("backOffMultiplier"), "backOffMultiplier must be >= 1, got %q", s)
			}
			oeNode.BackOffMultiplier = &f
			if def != nil {
				def.BackOffMultiplier(f)
			}
		}

		if d, rawD, ok, unres, err := l.durationOpt(cm, "maximumRedeliveryDelay"); err != nil {
			return nil, err
		} else if ok {
			if !unres && d <= 0 {
				return nil, nodeError(cm.get("maximumRedeliveryDelay"), "maximumRedeliveryDelay must be positive, got %s", d)
			}
			if unres {
				oeNode.MaxRedeliveryDelay = rawD
			} else {
				oeNode.MaxRedeliveryDelay = d.String()
				if def != nil {
					def.MaximumRedeliveryDelay(d)
				}
			}
		}

		if handled, unres, err := l.boolOpt(cm, "handled"); err != nil {
			return nil, err
		} else if !unres && handled {
			oeNode.Handled = true
			if def != nil {
				def.Handled(true)
			}
		}

		if continued, unres, err := l.boolOpt(cm, "continued"); err != nil {
			return nil, err
		} else if !unres && continued {
			oeNode.Continued = true
			if def != nil {
				def.Continued(true)
			}
		}

		var handlerContainer gocamel.ProcessorContainer
		if def != nil {
			pipe := gocamel.NewPipeline()
			def.Process(pipe)
			handlerContainer = pipe
		}

		steps, err := l.within(b, handlerContainer, cm.get("steps"), "onException", clauseID)
		if err != nil {
			return nil, err
		}
		oeNode.Steps = steps

		if def != nil {
			def.End()
		}
		out = append(out, oeNode)
	}
	return out, nil
}

// errorHandler maps:
//
//	errorHandler:
//	  deadLetterChannel:
//	    deadLetterUri: direct:dlq
//	    redeliveryPolicy:
//	      maximumRedeliveries: 3
//	      redeliveryDelay: 500
//	      backOffMultiplier: 2
//	    handled: true
func (l *loader) errorHandler(b *gocamel.RouteBuilder, n *yaml.Node) (*ErrorHandlerNode, error) {
	m, err := asMapping(n, "errorHandler", "deadLetterChannel")
	if err != nil {
		return nil, err
	}
	dlcNode := m.get("deadLetterChannel")
	if dlcNode == nil {
		return nil, nodeError(n, "errorHandler requires a deadLetterChannel")
	}
	dlc, err := asMapping(dlcNode, "deadLetterChannel", "deadLetterUri", "redeliveryPolicy", "handled")
	if err != nil {
		return nil, err
	}
	rawURI, err := dlc.requiredStr("deadLetterUri", "deadLetterChannel")
	if err != nil {
		return nil, err
	}
	uriNode := dlc.get("deadLetterUri")
	resolvedURI, displayURI, uriUnresolved, err := l.resolveURIText(uriNode, rawURI)
	if err != nil {
		return nil, err
	}
	scheme, err := l.validateEndpoint(uriNode, resolvedURI, displayURI, uriUnresolved, false)
	if err != nil {
		return nil, err
	}

	ehSpec := &ErrorHandlerNode{
		Kind:             "deadLetterChannel",
		DeadLetterURI:    displayURI,
		DeadLetterScheme: scheme,
		Line:             dlc.node.Line,
		Column:           dlc.node.Column,
	}

	var opts []gocamel.DeadLetterChannelOption
	if handled, unresolved, err := l.boolOpt(dlc, "handled"); err != nil {
		return nil, err
	} else if !unresolved && handled {
		ehSpec.Handled = true
		opts = append(opts, gocamel.DeadLetterHandled(true))
	}
	if rp := dlc.get("redeliveryPolicy"); rp != nil {
		pm, err := asMapping(rp, "redeliveryPolicy", "maximumRedeliveries", "redeliveryDelay", "backOffMultiplier")
		if err != nil {
			return nil, err
		}
		if maxRedeliv, ok, unresolved, err := l.intOpt(pm, "maximumRedeliveries"); err != nil {
			return nil, err
		} else if ok && !unresolved {
			v := int(maxRedeliv)
			ehSpec.MaxRedeliveries = &v
			opts = append(opts, gocamel.MaxRedeliveries(v))
		}
		if d, rawD, ok, unresolved, err := l.durationOpt(pm, "redeliveryDelay"); err != nil {
			return nil, err
		} else if ok {
			if unresolved {
				ehSpec.RedeliveryDelay = rawD
			} else {
				ehSpec.RedeliveryDelay = d.String()
				opts = append(opts, gocamel.RedeliveryDelay(d))
			}
		}
		if s, _, ok, unresolved, err := l.strOpt(pm, "backOffMultiplier", false); err != nil {
			return nil, err
		} else if ok && !unresolved {
			var f float64
			if _, err := fmt.Sscanf(s, "%g", &f); err != nil || f <= 0 {
				return nil, nodeError(pm.get("backOffMultiplier"), "backOffMultiplier must be a positive number, got %q", s)
			}
			ehSpec.BackOffMultiplier = &f
			opts = append(opts, gocamel.ExponentialBackoff(f))
		}
	}
	if b != nil {
		b.DeadLetterChannel(resolvedURI, opts...)
	}
	return ehSpec, nil
}

// ---------------------------------------------------------------------------
// Placeholder-aware typed scalar accessors
// ---------------------------------------------------------------------------

func (l *loader) strOpt(m *mapping, key string, allowSecret bool) (resolved, raw string, ok, unresolved bool, err error) {
	n := m.get(key)
	if n == nil {
		return "", "", false, false, nil
	}
	raw, err = scalar(n, key)
	if err != nil {
		return "", "", false, false, err
	}
	resolved, unresolved, err = l.resolveScalarText(n, raw, allowSecret)
	if err != nil {
		return "", "", false, false, err
	}
	return resolved, raw, true, unresolved, nil
}

func (l *loader) requiredStrOpt(m *mapping, key, what string, allowSecret bool) (resolved, raw string, unresolved bool, err error) {
	resolved, raw, ok, unresolved, err := l.strOpt(m, key, allowSecret)
	if err != nil {
		return "", "", false, err
	}
	if !ok || (!unresolved && resolved == "") || raw == "" {
		return "", "", false, nodeError(m.node, "%s requires a non-empty %q", what, key)
	}
	return resolved, raw, unresolved, nil
}

func (l *loader) boolOpt(m *mapping, key string) (val, unresolved bool, err error) {
	n := m.get(key)
	if n == nil {
		return false, false, nil
	}
	raw, err := scalar(n, key)
	if err != nil {
		return false, false, err
	}
	resolved, unresolved, err := l.resolveScalarText(n, raw, false)
	if err != nil {
		return false, false, err
	}
	if unresolved {
		return false, true, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(resolved))
	if err != nil {
		return false, false, nodeError(n, "%q must be a boolean, got %q", key, resolved)
	}
	return b, false, nil
}

func (l *loader) intOpt(m *mapping, key string) (val int64, ok, unresolved bool, err error) {
	n := m.get(key)
	if n == nil {
		return 0, false, false, nil
	}
	v, unresolved, err := l.intNode(n, key)
	if err != nil {
		return 0, false, false, err
	}
	return v, true, unresolved, nil
}

func (l *loader) intNode(n *yaml.Node, what string) (int64, bool, error) {
	raw, err := scalar(n, what)
	if err != nil {
		return 0, false, err
	}
	resolved, unresolved, err := l.resolveScalarText(n, raw, false)
	if err != nil {
		return 0, false, err
	}
	if unresolved {
		return 0, true, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(resolved), 10, 64)
	if err != nil {
		return 0, false, nodeError(n, "%s must be an integer, got %q", what, resolved)
	}
	return v, false, nil
}

func (l *loader) durationOpt(m *mapping, key string) (d time.Duration, raw string, ok, unresolved bool, err error) {
	n := m.get(key)
	if n == nil {
		return 0, "", false, false, nil
	}
	d, raw, unresolved, err = l.durationNode(n, key)
	if err != nil {
		return 0, "", false, false, err
	}
	return d, raw, true, unresolved, nil
}

func (l *loader) durationNode(n *yaml.Node, what string) (time.Duration, string, bool, error) {
	raw, err := scalar(n, what)
	if err != nil {
		return 0, "", false, err
	}
	resolved, unresolved, err := l.resolveScalarText(n, raw, false)
	if err != nil {
		return 0, "", false, err
	}
	if unresolved {
		return 0, raw, true, nil
	}
	s := strings.TrimSpace(resolved)
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		if ms < 0 {
			return 0, "", false, nodeError(n, "%s must not be negative", what)
		}
		return time.Duration(ms) * time.Millisecond, raw, false, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, "", false, nodeError(n, "%s must be milliseconds or a Go duration (e.g. 500ms, 2s), got %q", what, s)
	}
	if d < 0 {
		return 0, "", false, nodeError(n, "%s must not be negative", what)
	}
	return d, raw, false, nil
}
