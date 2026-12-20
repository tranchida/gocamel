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

// endpointURI builds an endpoint URI from either a scalar ("direct:a") or a
// mapping with "uri" and optional "parameters", which are appended to the URI
// query string in declaration order.
func endpointURI(n *yaml.Node, what string, extraKeys ...string) (string, *mapping, error) {
	n = resolve(n)
	if n != nil && n.Kind == yaml.ScalarNode {
		if n.Value == "" {
			return "", nil, nodeError(n, "%s URI must not be empty", what)
		}
		return n.Value, nil, nil
	}
	m, err := asMapping(n, what, append([]string{"uri", "parameters"}, extraKeys...)...)
	if err != nil {
		return "", nil, err
	}
	uri, err := m.requiredStr("uri", what)
	if err != nil {
		return "", nil, err
	}
	uri, err = appendParameters(uri, m.get("parameters"))
	if err != nil {
		return "", nil, err
	}
	return uri, m, nil
}

func appendParameters(uri string, params *yaml.Node) (string, error) {
	if params == nil {
		return uri, nil
	}
	pm, err := asMapping(params, "parameters")
	if err != nil {
		return "", err
	}
	if len(pm.keys) == 0 {
		return uri, nil
	}
	var sb strings.Builder
	sb.WriteString(uri)
	sep := "?"
	if strings.Contains(uri, "?") {
		sep = "&"
	}
	for _, k := range pm.keys {
		v, err := scalar(pm.get(k.Value), "parameter "+k.Value)
		if err != nil {
			return "", err
		}
		sb.WriteString(sep)
		sb.WriteString(url.QueryEscape(k.Value))
		sb.WriteByte('=')
		sb.WriteString(url.QueryEscape(v))
		sep = "&"
	}
	return sb.String(), nil
}
