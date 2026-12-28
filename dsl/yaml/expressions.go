package yamldsl

import (
	"net/url"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Expression languages supported by the YAML DSL.
const (
	langSimple   = "simple"
	langConstant = "constant"
)

// expressionKeys are the keys that introduce an expression inside a step.
var expressionKeys = []string{langSimple, langConstant, "expression"}

// expression is a parsed language/expression pair.
type expression struct {
	language string
	text     string
	node     *yaml.Node
}

func (e *expression) isSimple() bool { return e != nil && e.language == langSimple }

// parseExpression extracts the expression of a step. It accepts the three
// Camel YAML DSL forms:
//
//	simple: "${body}"
//	simple: { expression: "${body}" }
//	expression: { simple: "${body}" }
//
// ok is false when the step declares no expression.
func parseExpression(m *mapping, what string) (*expression, bool, error) {
	var found []string
	for _, k := range expressionKeys {
		if m.has(k) {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 0:
		return nil, false, nil
	case 1:
	default:
		return nil, false, nodeError(m.node, "%s declares several expressions (%s): keep only one", what, strings.Join(found, ", "))
	}

	key := found[0]
	n := m.get(key)
	if key != "expression" {
		text, err := languageValue(n, key)
		if err != nil {
			return nil, false, err
		}
		return &expression{language: key, text: text, node: n}, true, nil
	}

	inner, err := asMapping(n, what+" expression", langSimple, langConstant)
	if err != nil {
		return nil, false, err
	}
	e, ok, err := parseExpression(inner, what)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nodeError(n, "%s expression must declare a language (simple or constant)", what)
	}
	return e, true, nil
}

// requiredExpression is parseExpression for steps that cannot work without one.
func requiredExpression(m *mapping, what string) (*expression, error) {
	e, ok, err := parseExpression(m, what)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nodeError(m.node, "%s requires an expression (simple or constant)", what)
	}
	return e, nil
}

// languageValue reads "lang: text" or "lang: { expression: text }".
func languageValue(n *yaml.Node, lang string) (string, error) {
	n = resolve(n)
	if n != nil && n.Kind == yaml.MappingNode {
		m, err := asMapping(n, lang, "expression")
		if err != nil {
			return "", err
		}
		return m.requiredStr("expression", lang)
	}
	return scalar(n, lang)
}

type parsedEndpoint struct {
	resolvedURI   string
	displayURI    string
	scheme        string
	paramsDisplay map[string]string
	hasUnresolved bool
	mapping       *mapping
	line          int
	column        int
}

// parseEndpointURI builds an endpoint URI from either a scalar ("direct:a") or
// a mapping with "uri" and optional "parameters", resolving {{prop:...}} and
// {{secret:...}} placeholders while producing a safe redacted display URI for
// graphs and error messages.
func (l *loader) parseEndpointURI(n *yaml.Node, what string, isDynamicTemplate bool, extraKeys ...string) (*parsedEndpoint, error) {
	n = resolve(n)
	if n != nil && n.Kind == yaml.ScalarNode {
		if n.Value == "" {
			return nil, nodeError(n, "%s URI must not be empty", what)
		}
		resolved, display, hasUnresolved, err := l.resolveURIText(n, n.Value)
		if err != nil {
			return nil, err
		}
		scheme, err := l.validateEndpoint(n, resolved, display, hasUnresolved, isDynamicTemplate)
		if err != nil {
			return nil, err
		}
		return &parsedEndpoint{
			resolvedURI:   resolved,
			displayURI:    display,
			scheme:        scheme,
			hasUnresolved: hasUnresolved,
			line:          n.Line,
			column:        n.Column,
		}, nil
	}

	m, err := asMapping(n, what, append([]string{"uri", "parameters"}, extraKeys...)...)
	if err != nil {
		return nil, err
	}
	rawURI, err := m.requiredStr("uri", what)
	if err != nil {
		return nil, err
	}
	uriNode := m.get("uri")
	resolved, display, hasUnresolved, err := l.resolveURIText(uriNode, rawURI)
	if err != nil {
		return nil, err
	}
	resolved, display, paramsDisplay, paramUnresolved, err := l.appendParameters(resolved, display, m.get("parameters"))
	if err != nil {
		return nil, err
	}
	hasUnresolved = hasUnresolved || paramUnresolved
	scheme, err := l.validateEndpoint(uriNode, resolved, display, hasUnresolved, isDynamicTemplate)
	if err != nil {
		return nil, err
	}
	return &parsedEndpoint{
		resolvedURI:   resolved,
		displayURI:    display,
		scheme:        scheme,
		paramsDisplay: paramsDisplay,
		hasUnresolved: hasUnresolved,
		mapping:       m,
		line:          m.node.Line,
		column:        m.node.Column,
	}, nil
}

func (l *loader) appendParameters(resolvedURI, displayURI string, params *yaml.Node) (string, string, map[string]string, bool, error) {
	if params == nil {
		return resolvedURI, displayURI, nil, false, nil
	}
	pm, err := asMapping(params, "parameters")
	if err != nil {
		return "", "", nil, false, err
	}
	if len(pm.keys) == 0 {
		return resolvedURI, displayURI, nil, false, nil
	}

	var resolvedSB strings.Builder
	var displaySB strings.Builder
	resolvedSB.WriteString(resolvedURI)
	displaySB.WriteString(displayURI)

	resSep := "?"
	if strings.Contains(resolvedURI, "?") {
		resSep = "&"
	}
	dispSep := "?"
	if strings.Contains(displayURI, "?") {
		dispSep = "&"
	}

	paramsDisplay := make(map[string]string, len(pm.keys))
	hasUnresolved := false

	for _, k := range pm.keys {
		vn := pm.get(k.Value)
		rawVal, err := scalar(vn, "parameter "+k.Value)
		if err != nil {
			return "", "", nil, false, err
		}
		resolvedVal, unresolved, err := l.resolveScalarText(vn, rawVal, true)
		if err != nil {
			return "", "", nil, false, err
		}
		if unresolved {
			hasUnresolved = true
		}

		dispVal := redactParameterDisplay(k.Value, rawVal)
		paramsDisplay[k.Value] = dispVal

		resolvedSB.WriteString(resSep)
		resolvedSB.WriteString(url.QueryEscape(k.Value))
		resolvedSB.WriteByte('=')
		resolvedSB.WriteString(url.QueryEscape(resolvedVal))
		resSep = "&"

		displaySB.WriteString(dispSep)
		displaySB.WriteString(k.Value)
		displaySB.WriteByte('=')
		displaySB.WriteString(dispVal)
		dispSep = "&"
	}
	return resolvedSB.String(), displaySB.String(), paramsDisplay, hasUnresolved, nil
}
