package yamldsl

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// nodeError formats an error located at a YAML node so users can find the
// offending line in their route file.
func nodeError(n *yaml.Node, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if n == nil {
		return fmt.Errorf("yaml dsl: %s", msg)
	}
	return fmt.Errorf("yaml dsl: line %d, column %d: %s", n.Line, n.Column, msg)
}

// mapping is an ordered view of a YAML mapping node with key lookup and
// strict validation of the accepted keys.
type mapping struct {
	node   *yaml.Node
	keys   []*yaml.Node
	values map[string]*yaml.Node
}

// asMapping converts a YAML mapping node, rejecting duplicate and unknown keys.
// allowed lists the keys accepted by the caller; nil accepts any key.
func asMapping(n *yaml.Node, what string, allowed ...string) (*mapping, error) {
	n = resolve(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nodeError(n, "%s must be a mapping", what)
	}
	m := &mapping{node: n, values: make(map[string]*yaml.Node, len(n.Content)/2)}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return nil, nodeError(k, "%s keys must be scalars", what)
		}
		if _, dup := m.values[k.Value]; dup {
			return nil, nodeError(k, "duplicate key %q in %s", k.Value, what)
		}
		if allowed != nil && !contains(allowed, k.Value) {
			return nil, nodeError(k, "unknown key %q in %s (allowed: %s)", k.Value, what, strings.Join(allowed, ", "))
		}
		m.keys = append(m.keys, k)
		m.values[k.Value] = v
	}
	return m, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Limits of a document once its aliases are expanded: a few lines of nested
// aliases describe billions of steps.
const (
	maxExpandedNodes = 1_000_000
	maxExpandedDepth = 10_000
)

// checkAliases rejects a document with an alias that refers to a node that
// contains it, which would be expanded forever, or that is too large once its
// aliases are expanded.
func checkAliases(doc *yaml.Node) error {
	type extent struct{ nodes, depth int }
	anchors := make(map[*yaml.Node]extent)
	open := make(map[*yaml.Node]bool)

	var measure func(n *yaml.Node) (extent, error)
	measure = func(n *yaml.Node) (extent, error) {
		if known, ok := anchors[n]; ok {
			return known, nil
		}
		children := n.Content
		if n.Kind == yaml.AliasNode {
			if open[n.Alias] {
				return extent{}, nodeError(n, "alias *%s refers to a node that contains it", n.Value)
			}
			children = []*yaml.Node{n.Alias}
		}
		if n.Anchor != "" {
			open[n] = true
			defer delete(open, n)
		}
		total := extent{nodes: 1}
		for _, child := range children {
			e, err := measure(child)
			if err != nil {
				return extent{}, err
			}
			total.nodes += e.nodes
			total.depth = max(total.depth, e.depth)
			if total.nodes > maxExpandedNodes || total.depth >= maxExpandedDepth {
				return extent{}, nodeError(n, "the document is too large once its aliases are expanded")
			}
		}
		total.depth++
		if n.Anchor != "" {
			anchors[n] = total
		}
		return total, nil
	}
	_, err := measure(doc)
	return err
}

// resolve follows YAML aliases and unwraps document nodes.
func resolve(n *yaml.Node) *yaml.Node {
	for n != nil {
		switch n.Kind {
		case yaml.AliasNode:
			n = n.Alias
		case yaml.DocumentNode:
			if len(n.Content) == 0 {
				return nil
			}
			n = n.Content[0]
		default:
			return n
		}
	}
	return nil
}

func (m *mapping) get(key string) *yaml.Node {
	return resolve(m.values[key])
}

func (m *mapping) has(key string) bool {
	_, ok := m.values[key]
	return ok
}

// str returns a scalar value as a string. ok is false when the key is absent.
func (m *mapping) str(key string) (string, bool, error) {
	n := m.get(key)
	if n == nil {
		return "", false, nil
	}
	s, err := scalar(n, key)
	return s, err == nil, err
}

// requiredStr returns a mandatory scalar value.
func (m *mapping) requiredStr(key, what string) (string, error) {
	s, ok, err := m.str(key)
	if err != nil {
		return "", err
	}
	if !ok || s == "" {
		return "", nodeError(m.node, "%s requires a non-empty %q", what, key)
	}
	return s, nil
}

func (m *mapping) boolean(key string) (bool, error) {
	n := m.get(key)
	if n == nil {
		return false, nil
	}
	s, err := scalar(n, key)
	if err != nil {
		return false, err
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return false, nodeError(n, "%q must be a boolean, got %q", key, s)
	}
	return b, nil
}

func (m *mapping) integer(key string) (int64, bool, error) {
	n := m.get(key)
	if n == nil {
		return 0, false, nil
	}
	v, err := intValue(n, key)
	return v, err == nil, err
}

func (m *mapping) duration(key string) (time.Duration, bool, error) {
	n := m.get(key)
	if n == nil {
		return 0, false, nil
	}
	d, err := durationValue(n, key)
	return d, err == nil, err
}

// scalar returns the value of a scalar node.
func scalar(n *yaml.Node, what string) (string, error) {
	n = resolve(n)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", nodeError(n, "%s must be a scalar value", what)
	}
	return n.Value, nil
}

func intValue(n *yaml.Node, what string) (int64, error) {
	s, err := scalar(n, what)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, nodeError(n, "%s must be an integer, got %q", what, s)
	}
	return v, nil
}

// durationValue parses a duration. Bare numbers are milliseconds, as in
// Apache Camel; strings such as "1.5s" or "200ms" use Go duration syntax.
func durationValue(n *yaml.Node, what string) (time.Duration, error) {
	s, err := scalar(n, what)
	if err != nil {
		return 0, err
	}
	s = strings.TrimSpace(s)
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		if ms < 0 {
			return 0, nodeError(n, "%s must not be negative", what)
		}
		return time.Duration(ms) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, nodeError(n, "%s must be milliseconds or a Go duration (e.g. 500ms, 2s), got %q", what, s)
	}
	if d < 0 {
		return 0, nodeError(n, "%s must not be negative", what)
	}
	return d, nil
}

// stringList accepts either a scalar or a sequence of scalars.
func stringList(n *yaml.Node, what string) ([]string, error) {
	n = resolve(n)
	if n == nil {
		return nil, nil
	}
	if n.Kind == yaml.ScalarNode {
		return []string{n.Value}, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, nodeError(n, "%s must be a string or a list of strings", what)
	}
	out := make([]string, 0, len(n.Content))
	for _, item := range n.Content {
		s, err := scalar(item, what)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
