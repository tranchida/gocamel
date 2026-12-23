package yamldsl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tranchida/gocamel"
	"go.yaml.in/yaml/v3"
)

// MaxDocumentSize bounds the size of a YAML route definition read by
// LoadRoutes (16 MiB). Route files are configuration, never bulk data.
const MaxDocumentSize = 16 << 20

// LoadRoutesFromFile reads a YAML route file and adds its routes to ctx.
// See LoadRoutes.
func LoadRoutesFromFile(ctx *gocamel.CamelContext, path string) ([]*gocamel.Route, error) {
	f, err := os.Open(path) // #nosec G304 -- the route file path is trusted configuration.
	if err != nil {
		return nil, fmt.Errorf("yaml dsl: failed to open route file %s: %w", path, err)
	}
	defer f.Close()
	routes, err := LoadRoutes(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return routes, nil
}

// LoadRoutesFromBytes parses YAML route definitions and adds the routes to
// ctx. See LoadRoutes.
func LoadRoutesFromBytes(ctx *gocamel.CamelContext, data []byte) ([]*gocamel.Route, error) {
	return LoadRoutes(ctx, bytes.NewReader(data))
}

// LoadRoutes parses YAML route definitions written in the GoCamel YAML DSL (a
// subset of the Apache Camel YAML DSL) and adds the resulting routes to ctx.
//
// The input may hold several YAML documents separated by "---"; each one must
// be a list of "route" or "from" entries. Loading is atomic: if any route is
// invalid, no route of the input is left in ctx and the returned error points
// at the offending line.
//
// Load routes before ctx.Start(), as with the fluent DSL. Route files are
// trusted configuration: they can reference any registered component
// (including exec, sql and file), so never load them from untrusted sources.
func LoadRoutes(ctx *gocamel.CamelContext, r io.Reader) ([]*gocamel.Route, error) {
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

	l := &loader{ctx: ctx}
	routes, err := l.load(data)
	if err != nil {
		for _, route := range routes {
			_ = ctx.RemoveRoute(route)
		}
		return nil, err
	}
	return routes, nil
}

// loader turns YAML nodes into routes built with the fluent RouteBuilder DSL.
type loader struct {
	ctx *gocamel.CamelContext
}

// load returns the routes built so far even on error, so the caller can roll
// them back.
func (l *loader) load(data []byte) ([]*gocamel.Route, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var routes []*gocamel.Route
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return routes, fmt.Errorf("yaml dsl: invalid YAML: %w", err)
		}
		if err := checkAliases(&doc); err != nil {
			return routes, err
		}
		root := resolve(&doc)
		if root == nil || (root.Kind == yaml.ScalarNode && root.Tag == "!!null") {
			continue // empty document
		}
		if root.Kind != yaml.SequenceNode {
			return routes, nodeError(root, "a route file must be a list of \"route\" or \"from\" entries")
		}
		for _, item := range root.Content {
			route, err := l.entry(item)
			if err != nil {
				return routes, err
			}
			routes = append(routes, route)
		}
	}
	if len(routes) == 0 {
		return nil, errors.New("yaml dsl: no route defined")
	}
	return routes, nil
}

// entry builds one top-level list item: either "route: {...}" or the
// "from: {...}" shorthand.
func (l *loader) entry(n *yaml.Node) (*gocamel.Route, error) {
	m, err := asMapping(n, "route entry")
	if err != nil {
		return nil, err
	}
	if len(m.keys) != 1 {
		return nil, nodeError(n, "a route entry must have exactly one key (route or from)")
	}
	key := m.keys[0]
	switch key.Value {
	case "route":
		return l.route(m.get("route"))
	case "from":
		return l.build(m.get("from"), nil)
	case "beans", "routeConfiguration", "routeTemplate", "templatedRoute", "rest", "errorHandler", "intercept", "onException":
		return nil, nodeError(key, "%q is not supported by the GoCamel YAML DSL: register beans and error handling in Go, or declare them inside a route", key.Value)
	default:
		return nil, nodeError(key, "unknown route entry %q (expected route or from)", key.Value)
	}
}

func (l *loader) route(n *yaml.Node) (*gocamel.Route, error) {
	m, err := asMapping(n, "route", "id", "description", "from", "errorHandler", "messageHistory")
	if err != nil {
		return nil, err
	}
	from := m.get("from")
	if from == nil {
		return nil, nodeError(n, "route requires a \"from\"")
	}
	return l.build(from, m)
}

// build creates the route from its "from" node and the optional route-level
// settings.
func (l *loader) build(fromNode *yaml.Node, route *mapping) (*gocamel.Route, error) {
	uri, from, err := endpointURI(fromNode, "from", "steps")
	if err != nil {
		return nil, err
	}
	if from == nil {
		return nil, nodeError(fromNode, "from must be a mapping with \"uri\" and \"steps\"")
	}

	b := l.ctx.CreateRouteBuilder().From(uri)
	// The builder registered the route in the context. On a YAML error,
	// detach it: Build() already does so when the builder recorded an error,
	// otherwise the route is built and removed explicitly.
	fail := func(err error) (*gocamel.Route, error) {
		if route, buildErr := b.Build(); buildErr == nil {
			_ = l.ctx.RemoveRoute(route)
		}
		return nil, err
	}

	if route != nil {
		if err := l.routeSettings(b, route); err != nil {
			return fail(err)
		}
	}

	if err := l.steps(b, from.get("steps"), "from"); err != nil {
		return fail(err)
	}

	built, err := b.Build()
	if err != nil {
		return nil, nodeError(fromNode, "invalid route %q: %v", uri, err)
	}
	return built, nil
}

func (l *loader) routeSettings(b *gocamel.RouteBuilder, m *mapping) error {
	if id, ok, err := m.str("id"); err != nil {
		return err
	} else if ok && id != "" {
		b.SetID(id)
	}
	if desc, ok, err := m.str("description"); err != nil {
		return err
	} else if ok {
		b.SetDescription(desc)
	}
	if history, err := m.boolean("messageHistory"); err != nil {
		return err
	} else if history {
		b.EnableMessageHistory()
	}
	if eh := m.get("errorHandler"); eh != nil {
		if err := l.errorHandler(b, eh); err != nil {
			return err
		}
	}
	return nil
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
func (l *loader) errorHandler(b *gocamel.RouteBuilder, n *yaml.Node) error {
	m, err := asMapping(n, "errorHandler", "deadLetterChannel")
	if err != nil {
		return err
	}
	dlcNode := m.get("deadLetterChannel")
	if dlcNode == nil {
		return nodeError(n, "errorHandler requires a deadLetterChannel")
	}
	dlc, err := asMapping(dlcNode, "deadLetterChannel", "deadLetterUri", "redeliveryPolicy", "handled")
	if err != nil {
		return err
	}
	uri, err := dlc.requiredStr("deadLetterUri", "deadLetterChannel")
	if err != nil {
		return err
	}
	var opts []gocamel.DeadLetterChannelOption
	if handled, err := dlc.boolean("handled"); err != nil {
		return err
	} else if handled {
		opts = append(opts, gocamel.DeadLetterHandled(true))
	}
	if rp := dlc.get("redeliveryPolicy"); rp != nil {
		pm, err := asMapping(rp, "redeliveryPolicy", "maximumRedeliveries", "redeliveryDelay", "backOffMultiplier")
		if err != nil {
			return err
		}
		if n, ok, err := pm.integer("maximumRedeliveries"); err != nil {
			return err
		} else if ok {
			opts = append(opts, gocamel.MaxRedeliveries(int(n)))
		}
		if d, ok, err := pm.duration("redeliveryDelay"); err != nil {
			return err
		} else if ok {
			opts = append(opts, gocamel.RedeliveryDelay(d))
		}
		if s, ok, err := pm.str("backOffMultiplier"); err != nil {
			return err
		} else if ok {
			var f float64
			if _, err := fmt.Sscanf(s, "%g", &f); err != nil || f <= 0 {
				return nodeError(pm.get("backOffMultiplier"), "backOffMultiplier must be a positive number, got %q", s)
			}
			opts = append(opts, gocamel.ExponentialBackoff(f))
		}
	}
	b.DeadLetterChannel(uri, opts...)
	return nil
}
