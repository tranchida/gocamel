package yamldsl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Graph is the structured, secret-free representation of a YAML route document
// produced by ParseGraph or ParseAndValidate. It is JSON-serializable and
// designed for dry-run validation, dependency inspection, and read-only UI
// graph rendering without re-parsing the YAML.
type Graph struct {
	Routes          []*RouteSpec `json:"routes"`
	Properties      []string     `json:"properties,omitempty"`
	Secrets         []string     `json:"secrets,omitempty"`
	EndpointSchemes []string     `json:"endpointSchemes,omitempty"`
	ReferencedBeans []BeanRef    `json:"referencedBeans,omitempty"`
}

// BeanRef identifies a registry bean referenced by a route.
type BeanRef struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // "process" | "aggregationStrategy" | "aggregationRepository" | "claimCheckRepository" | "loadBalancerStrategy" | "sagaRepository" | "idempotentRepository"
}

// RouteSpec describes one parsed YAML route.
type RouteSpec struct {
	ID             string             `json:"id,omitempty"`
	Description    string             `json:"description,omitempty"`
	MessageHistory bool               `json:"messageHistory,omitempty"`
	From           EndpointNode       `json:"from"`
	ErrorHandler   *ErrorHandlerNode  `json:"errorHandler,omitempty"`
	OnExceptions   []*OnExceptionNode `json:"onExceptions,omitempty"`
	Steps          []*StepNode        `json:"steps,omitempty"`
	Properties     []string           `json:"properties,omitempty"`
	Secrets        []string           `json:"secrets,omitempty"`
	Line           int                `json:"line"`
	Column         int                `json:"column"`
}

// OnExceptionNode describes one route-level onException clause.
type OnExceptionNode struct {
	ID                 string      `json:"id"`
	Exceptions         []string    `json:"exceptions,omitempty"`
	Handled            bool        `json:"handled,omitempty"`
	Continued          bool        `json:"continued,omitempty"`
	MaxRedeliveries    *int        `json:"maxRedeliveries,omitempty"`
	RedeliveryDelay    string      `json:"redeliveryDelay,omitempty"`
	BackOffMultiplier  *float64    `json:"backOffMultiplier,omitempty"`
	MaxRedeliveryDelay string      `json:"maximumRedeliveryDelay,omitempty"`
	Steps              []*StepNode `json:"steps,omitempty"`
	Line               int         `json:"line"`
	Column             int         `json:"column"`
}

// EndpointNode describes a route endpoint with credentials masked and secret
// placeholders preserved symbolically (never expanded).
type EndpointNode struct {
	URI        string            `json:"uri"`
	Scheme     string            `json:"scheme,omitempty"`
	Parameters map[string]string `json:"parameters,omitempty"`
	Line       int               `json:"line"`
	Column     int               `json:"column"`
}

// ErrorHandlerNode describes a route-level error handler (DeadLetterChannel).
type ErrorHandlerNode struct {
	Kind              string   `json:"kind"`
	DeadLetterURI     string   `json:"deadLetterUri"`
	DeadLetterScheme  string   `json:"deadLetterScheme,omitempty"`
	Handled           bool     `json:"handled,omitempty"`
	MaxRedeliveries   *int     `json:"maxRedeliveries,omitempty"`
	RedeliveryDelay   string   `json:"redeliveryDelay,omitempty"`
	BackOffMultiplier *float64 `json:"backOffMultiplier,omitempty"`
	Line              int      `json:"line"`
	Column            int      `json:"column"`
}

// ExpressionNode describes a Simple or Constant expression in symbolic form.
type ExpressionNode struct {
	Language string `json:"language"` // "simple" | "constant"
	Text     string `json:"text"`
}

// StepNode describes a single step inside a route's step tree.
type StepNode struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Label      string            `json:"label"`
	URI        string            `json:"uri,omitempty"`
	Scheme     string            `json:"scheme,omitempty"`
	Ref        string            `json:"ref,omitempty"`
	Expression *ExpressionNode   `json:"expression,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Steps      []*StepNode       `json:"steps,omitempty"`
	Branches   []*BranchNode     `json:"branches,omitempty"`
	Line       int               `json:"line"`
	Column     int               `json:"column"`
}

// BranchNode describes one branch of a multi-branch EIP (choice when/otherwise,
// doTry try/doCatch/doFinally).
type BranchNode struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"` // "when" | "otherwise" | "try" | "doCatch" | "doFinally"
	Label      string          `json:"label"`
	Expression *ExpressionNode `json:"expression,omitempty"`
	Exceptions []string        `json:"exceptions,omitempty"`
	Steps      []*StepNode     `json:"steps,omitempty"`
	Line       int             `json:"line"`
	Column     int             `json:"column"`
}

// FlowGraph is a flat directed graph projection of a RouteSpec ready for
// rendering as SVG, Mermaid, or Cytoscape in an administration console.
type FlowGraph struct {
	RouteID string      `json:"routeId,omitempty"`
	Nodes   []GraphNode `json:"nodes"`
	Edges   []GraphEdge `json:"edges"`
}

// GraphNode is one visual vertex in a FlowGraph.
type GraphNode struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // "from" | "errorHandler" | step kind | branch kind
	Label  string `json:"label"`
	URI    string `json:"uri,omitempty"`
	Scheme string `json:"scheme,omitempty"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// GraphEdge connects two vertices in a FlowGraph.
type GraphEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
	Kind  string `json:"kind"` // "next" | "branch" | "wireTap" | "error"
}

// ParseGraph validates a YAML route stream without mutating any CamelContext
// and returns its structured Graph representation.
func ParseGraph(r io.Reader, opts ...Option) (*Graph, error) {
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

	l := newLoader(nil, true, applyOptions(opts))
	_, graph, err := l.load(data)
	if err != nil {
		return nil, l.scrubError(err)
	}
	return graph, nil
}

// ParseAndValidate validates YAML route bytes in dry-run mode and returns the
// exported Graph. Equivalent to ParseGraph(bytes.NewReader(data), opts...).
func ParseAndValidate(data []byte, opts ...Option) (*Graph, error) {
	return ParseGraph(bytes.NewReader(data), opts...)
}

// ParseGraphFromFile reads and validates a YAML route file in dry-run mode.
func ParseGraphFromFile(path string, opts ...Option) (*Graph, error) {
	f, err := os.Open(path) // #nosec G304 -- the route file path is trusted configuration.
	if err != nil {
		return nil, fmt.Errorf("yaml dsl: failed to open route file %s: %w", path, err)
	}
	defer f.Close()
	graph, err := ParseGraph(f, opts...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return graph, nil
}

// FlowGraph projects the hierarchical step tree of r into a flat list of nodes
// and directed edges suitable for SVG / Mermaid / Cytoscape layout.
func (r *RouteSpec) FlowGraph() *FlowGraph {
	if r == nil {
		return &FlowGraph{}
	}
	prefix := r.ID
	if prefix == "" {
		prefix = "route"
	}

	fg := &FlowGraph{RouteID: r.ID}
	fromID := prefix + "/from"
	fg.Nodes = append(fg.Nodes, GraphNode{
		ID:     fromID,
		Kind:   "from",
		Label:  r.From.URI,
		URI:    r.From.URI,
		Scheme: r.From.Scheme,
		Line:   r.From.Line,
		Column: r.From.Column,
	})

	if r.ErrorHandler != nil {
		ehID := prefix + "/errorHandler"
		fg.Nodes = append(fg.Nodes, GraphNode{
			ID:     ehID,
			Kind:   "errorHandler",
			Label:  "deadLetterChannel: " + r.ErrorHandler.DeadLetterURI,
			URI:    r.ErrorHandler.DeadLetterURI,
			Scheme: r.ErrorHandler.DeadLetterScheme,
			Line:   r.ErrorHandler.Line,
			Column: r.ErrorHandler.Column,
		})
		fg.Edges = append(fg.Edges, GraphEdge{
			From:  fromID,
			To:    ehID,
			Label: "onError",
			Kind:  "error",
		})
	}

	for _, oe := range r.OnExceptions {
		label := "onException *"
		if len(oe.Exceptions) > 0 {
			label = "onException " + strings.Join(oe.Exceptions, ", ")
		}
		fg.Nodes = append(fg.Nodes, GraphNode{
			ID:     oe.ID,
			Kind:   "onException",
			Label:  label,
			Line:   oe.Line,
			Column: oe.Column,
		})
		fg.Edges = append(fg.Edges, GraphEdge{
			From:  fromID,
			To:    oe.ID,
			Label: label,
			Kind:  "error",
		})
		appendStepFlow(fg, []string{oe.ID}, oe.Steps)
	}

	appendStepFlow(fg, []string{fromID}, r.Steps)
	return fg
}

func appendStepFlow(fg *FlowGraph, frontier []string, steps []*StepNode) []string {
	cur := frontier
	for _, s := range steps {
		fg.Nodes = append(fg.Nodes, GraphNode{
			ID:     s.ID,
			Kind:   s.Kind,
			Label:  s.Label,
			URI:    s.URI,
			Scheme: s.Scheme,
			Line:   s.Line,
			Column: s.Column,
		})

		edgeKind := "next"
		if s.Kind == "wireTap" {
			edgeKind = "wireTap"
		}
		for _, prev := range cur {
			fg.Edges = append(fg.Edges, GraphEdge{
				From: prev,
				To:   s.ID,
				Kind: edgeKind,
			})
		}

		switch s.Kind {
		case "wireTap":
			// Asynchronous side tap: main route continues from the previous frontier.
			continue
		case "stop":
			cur = nil
		case "choice":
			var exits []string
			hasOtherwise := false
			for _, br := range s.Branches {
				if br.Kind == "otherwise" {
					hasOtherwise = true
				}
				fg.Nodes = append(fg.Nodes, GraphNode{
					ID:     br.ID,
					Kind:   br.Kind,
					Label:  br.Label,
					Line:   br.Line,
					Column: br.Column,
				})
				fg.Edges = append(fg.Edges, GraphEdge{
					From:  s.ID,
					To:    br.ID,
					Label: br.Label,
					Kind:  "branch",
				})
				branchExits := appendStepFlow(fg, []string{br.ID}, br.Steps)
				exits = append(exits, branchExits...)
			}
			if !hasOtherwise {
				exits = append(exits, s.ID)
			}
			cur = exits
		case "doTry":
			var tryAndCatchExits []string
			var finallyBranch *BranchNode
			for _, br := range s.Branches {
				if br.Kind == "doFinally" {
					finallyBranch = br
					continue
				}
				fg.Nodes = append(fg.Nodes, GraphNode{
					ID:     br.ID,
					Kind:   br.Kind,
					Label:  br.Label,
					Line:   br.Line,
					Column: br.Column,
				})
				ek := "branch"
				if br.Kind == "doCatch" {
					ek = "error"
				}
				fg.Edges = append(fg.Edges, GraphEdge{
					From:  s.ID,
					To:    br.ID,
					Label: br.Label,
					Kind:  ek,
				})
				branchExits := appendStepFlow(fg, []string{br.ID}, br.Steps)
				tryAndCatchExits = append(tryAndCatchExits, branchExits...)
			}
			if finallyBranch != nil {
				fg.Nodes = append(fg.Nodes, GraphNode{
					ID:     finallyBranch.ID,
					Kind:   finallyBranch.Kind,
					Label:  finallyBranch.Label,
					Line:   finallyBranch.Line,
					Column: finallyBranch.Column,
				})
				sources := tryAndCatchExits
				if len(sources) == 0 {
					sources = []string{s.ID}
				}
				for _, prev := range sources {
					fg.Edges = append(fg.Edges, GraphEdge{
						From: prev,
						To:   finallyBranch.ID,
						Kind: "next",
					})
				}
				cur = appendStepFlow(fg, []string{finallyBranch.ID}, finallyBranch.Steps)
			} else {
				cur = tryAndCatchExits
			}
		case "filter":
			if len(s.Steps) > 0 {
				exits := appendStepFlow(fg, []string{s.ID}, s.Steps)
				cur = append(exits, s.ID)
			} else {
				cur = []string{s.ID}
			}
		case "circuitBreaker":
			var exits []string
			for _, br := range s.Branches {
				fg.Nodes = append(fg.Nodes, GraphNode{
					ID:     br.ID,
					Kind:   br.Kind,
					Label:  br.Label,
					Line:   br.Line,
					Column: br.Column,
				})
				ek := "branch"
				if br.Kind == "onFallback" {
					ek = "error"
				}
				fg.Edges = append(fg.Edges, GraphEdge{
					From:  s.ID,
					To:    br.ID,
					Label: br.Label,
					Kind:  ek,
				})
				exits = append(exits, appendStepFlow(fg, []string{br.ID}, br.Steps)...)
			}
			cur = exits
		case "saga":
			prev := []string{s.ID}
			for _, br := range s.Branches {
				if len(br.Steps) == 0 {
					continue
				}
				act := br.Steps[0]
				fg.Nodes = append(fg.Nodes, GraphNode{
					ID:     act.ID,
					Kind:   act.Kind,
					Label:  act.Label,
					URI:    act.URI,
					Scheme: act.Scheme,
					Line:   act.Line,
					Column: act.Column,
				})
				for _, p := range prev {
					fg.Edges = append(fg.Edges, GraphEdge{
						From: p,
						To:   act.ID,
						Kind: "next",
					})
				}
				if len(br.Steps) > 1 {
					comp := br.Steps[1]
					fg.Nodes = append(fg.Nodes, GraphNode{
						ID:     comp.ID,
						Kind:   comp.Kind,
						Label:  comp.Label,
						URI:    comp.URI,
						Scheme: comp.Scheme,
						Line:   comp.Line,
						Column: comp.Column,
					})
					fg.Edges = append(fg.Edges, GraphEdge{
						From:  act.ID,
						To:    comp.ID,
						Label: "compensate",
						Kind:  "error",
					})
				}
				prev = []string{act.ID}
			}
			cur = prev
		case "split", "aggregate", "resequence", "loop", "multicast", "loadBalance", "pipeline":
			if len(s.Steps) > 0 {
				if s.Kind == "multicast" || s.Kind == "loadBalance" {
					var exits []string
					for _, child := range s.Steps {
						exits = append(exits, appendStepFlow(fg, []string{s.ID}, []*StepNode{child})...)
					}
					cur = exits
				} else {
					cur = appendStepFlow(fg, []string{s.ID}, s.Steps)
				}
			} else {
				cur = []string{s.ID}
			}
		default:
			cur = []string{s.ID}
		}
	}
	return cur
}

func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedBeanRefs(set map[BeanRef]struct{}) []BeanRef {
	if len(set) == 0 {
		return nil
	}
	out := make([]BeanRef, 0, len(set))
	for b := range set {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}
