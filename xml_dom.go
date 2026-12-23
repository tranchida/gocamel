package gocamel

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// This file implements a small, read-only XML document object model built on
// top of encoding/xml. It backs the XPath engine (xpath*.go) and the XSD
// validator (xsd*.go) without any third-party dependency.
//
// encoding/xml never resolves external entities or DTDs, so parsing is not
// exposed to XXE. Documents are still bounded in size, depth and node count
// to keep hostile payloads from exhausting memory.

// Limits applied when parsing XML documents for XPath and XSD validation.
// They are package variables so that applications with unusual payloads can
// tune them at startup; do not change them while routes are running.
var (
	// MaxXMLDepth caps the element nesting depth of a parsed document.
	MaxXMLDepth = 1000
	// MaxXMLNodes caps the number of nodes (elements, attributes, text,
	// comments and processing instructions) of a parsed document.
	MaxXMLNodes = 2_000_000
)

const (
	xmlNamespaceURI   = "http://www.w3.org/XML/1998/namespace"
	xmlnsNamespaceURI = "http://www.w3.org/2000/xmlns/"
)

type xmlNodeType int

const (
	xmlRootNode xmlNodeType = iota
	xmlElementNode
	xmlAttributeNode
	xmlTextNode
	xmlCommentNode
	xmlPINode
)

// xmlNode is a node of a parsed XML document. Nodes are immutable once the
// document has been built, so a document can be shared between goroutines.
type xmlNode struct {
	typ      xmlNodeType
	space    string // namespace URI (elements and attributes)
	local    string // local name (elements, attributes) or PI target
	prefix   string // prefix used in the source document
	data     string // text, comment, PI or attribute value
	parent   *xmlNode
	children []*xmlNode
	attrs    []*xmlNode
	nsDecls  map[string]string // prefix -> URI declared on this element ("" = default namespace)
	order    int               // document order
	line     int               // source line (elements only), 1-based
}

// qname returns the node name as written in the document (prefix:local).
func (n *xmlNode) qname() string {
	if n.prefix != "" {
		return n.prefix + ":" + n.local
	}
	return n.local
}

// stringValue returns the XPath string-value of the node.
func (n *xmlNode) stringValue() string {
	switch n.typ {
	case xmlRootNode, xmlElementNode:
		var sb strings.Builder
		n.appendText(&sb)
		return sb.String()
	default:
		return n.data
	}
}

func (n *xmlNode) appendText(sb *strings.Builder) {
	for _, c := range n.children {
		switch c.typ {
		case xmlTextNode:
			sb.WriteString(c.data)
		case xmlElementNode:
			c.appendText(sb)
		}
	}
}

// lookupNamespace resolves a prefix using the in-scope namespace declarations.
func (n *xmlNode) lookupNamespace(prefix string) (string, bool) {
	if prefix == "xml" {
		return xmlNamespaceURI, true
	}
	for cur := n; cur != nil; cur = cur.parent {
		if uri, ok := cur.nsDecls[prefix]; ok {
			return uri, true
		}
	}
	if prefix == "" {
		return "", true
	}
	return "", false
}

// inScopeNamespaces returns every namespace declaration visible from n.
func (n *xmlNode) inScopeNamespaces() map[string]string {
	out := map[string]string{}
	for cur := n; cur != nil; cur = cur.parent {
		for p, u := range cur.nsDecls {
			if _, seen := out[p]; !seen {
				out[p] = u
			}
		}
	}
	return out
}

// elementChildren returns the element children of n.
func (n *xmlNode) elementChildren() []*xmlNode {
	var out []*xmlNode
	for _, c := range n.children {
		if c.typ == xmlElementNode {
			out = append(out, c)
		}
	}
	return out
}

// documentElement returns the single top-level element of a root node.
func (n *xmlNode) documentElement() *xmlNode {
	for _, c := range n.children {
		if c.typ == xmlElementNode {
			return c
		}
	}
	return nil
}

// parseXMLDocument parses data into a document tree whose root node has type
// xmlRootNode.
func parseXMLDocument(data []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(trimUTF8BOM(data)))
	dec.Strict = true

	root := &xmlNode{typ: xmlRootNode}
	stack := []*xmlNode{root}
	order := 1
	count := 0

	addChild := func(parent, child *xmlNode) error {
		count++
		if MaxXMLNodes > 0 && count > MaxXMLNodes {
			return fmt.Errorf("xml: document exceeds MaxXMLNodes (%d)", MaxXMLNodes)
		}
		child.parent = parent
		child.order = order
		order++
		parent.children = append(parent.children, child)
		return nil
	}

	// Adjacent character data (text and CDATA sections) forms a single text
	// node. It is accumulated in a builder: appending to the node's string would
	// copy it for every section, which is quadratic on "<![CDATA[..]]>" repeated
	// thousands of times.
	var textNode *xmlNode
	var text strings.Builder
	endText := func() {
		if textNode != nil {
			textNode.data = text.String()
			textNode = nil
			text = strings.Builder{}
		}
	}

	for {
		line, _ := dec.InputPos()
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("xml: parse error: %w", err)
		}
		cur := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			endText()
			if MaxXMLDepth > 0 && len(stack) > MaxXMLDepth {
				return nil, fmt.Errorf("xml: document exceeds MaxXMLDepth (%d)", MaxXMLDepth)
			}
			if cur.typ == xmlRootNode && cur.documentElement() != nil {
				return nil, fmt.Errorf("xml: multiple root elements")
			}
			el := &xmlNode{typ: xmlElementNode, local: t.Name.Local, prefix: t.Name.Space, line: line}
			if err := addChild(cur, el); err != nil {
				return nil, err
			}
			// Namespace declarations first, so attribute prefixes resolve.
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					if el.nsDecls == nil {
						el.nsDecls = map[string]string{}
					}
					el.nsDecls[""] = a.Value
				case a.Name.Space == "xmlns":
					if a.Value == "" {
						return nil, fmt.Errorf("xml: line %d: empty namespace for prefix %q", line, a.Name.Local)
					}
					if el.nsDecls == nil {
						el.nsDecls = map[string]string{}
					}
					el.nsDecls[a.Name.Local] = a.Value
				}
			}
			uri, ok := el.lookupNamespace(el.prefix)
			if !ok {
				return nil, fmt.Errorf("xml: line %d: undeclared namespace prefix %q", line, el.prefix)
			}
			el.space = uri
			seen := map[string]bool{}
			for _, a := range t.Attr {
				if (a.Name.Space == "" && a.Name.Local == "xmlns") || a.Name.Space == "xmlns" {
					continue
				}
				attr := &xmlNode{typ: xmlAttributeNode, local: a.Name.Local, prefix: a.Name.Space, data: a.Value, parent: el}
				if attr.prefix != "" {
					auri, ok := el.lookupNamespace(attr.prefix)
					if !ok {
						return nil, fmt.Errorf("xml: line %d: undeclared namespace prefix %q", line, attr.prefix)
					}
					attr.space = auri
				}
				key := attr.space + "\x00" + attr.local
				if seen[key] {
					return nil, fmt.Errorf("xml: line %d: duplicate attribute %q", line, attr.qname())
				}
				seen[key] = true
				count++
				if MaxXMLNodes > 0 && count > MaxXMLNodes {
					return nil, fmt.Errorf("xml: document exceeds MaxXMLNodes (%d)", MaxXMLNodes)
				}
				attr.order = order
				order++
				el.attrs = append(el.attrs, attr)
			}
			stack = append(stack, el)
		case xml.EndElement:
			endText()
			if cur.typ != xmlElementNode || cur.prefix != t.Name.Space || cur.local != t.Name.Local {
				return nil, fmt.Errorf("xml: line %d: unexpected end element </%s>", line, rawName(t.Name))
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if cur.typ == xmlRootNode {
				if len(bytes.TrimSpace(t)) > 0 {
					return nil, fmt.Errorf("xml: line %d: text outside of the root element", line)
				}
				continue
			}
			if textNode == nil {
				textNode = &xmlNode{typ: xmlTextNode}
				if err := addChild(cur, textNode); err != nil {
					return nil, err
				}
			}
			text.Write(t)
		case xml.Comment:
			endText()
			if err := addChild(cur, &xmlNode{typ: xmlCommentNode, data: string(t)}); err != nil {
				return nil, err
			}
		case xml.ProcInst:
			if t.Target == "xml" {
				continue
			}
			endText()
			if err := addChild(cur, &xmlNode{typ: xmlPINode, local: t.Target, data: string(t.Inst)}); err != nil {
				return nil, err
			}
		case xml.Directive:
			// DTDs are ignored; encoding/xml never resolves external entities.
		}
	}
	if len(stack) != 1 {
		return nil, fmt.Errorf("xml: unexpected end of document: unclosed element <%s>", stack[len(stack)-1].qname())
	}
	if root.documentElement() == nil {
		return nil, fmt.Errorf("xml: document has no root element")
	}
	return root, nil
}

func rawName(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

// xmlSourceBytes converts a message body or header value into raw XML bytes.
func xmlSourceBytes(source any) ([]byte, error) {
	switch v := source.(type) {
	case nil:
		return nil, fmt.Errorf("xml: source is nil")
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	case io.Reader:
		return ReadLimited(v, DefaultMaxBodySize)
	case fmt.Stringer:
		return []byte(v.String()), nil
	default:
		b, err := xml.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("xml: cannot convert %T to XML: %w", source, err)
		}
		return b, nil
	}
}

// serializeXMLNode renders a node as XML text. Namespace declarations that are
// in scope but declared on an ancestor are repeated on the top element so the
// fragment is self-contained.
func serializeXMLNode(n *xmlNode) string {
	var sb strings.Builder
	switch n.typ {
	case xmlRootNode:
		for _, c := range n.children {
			writeXMLNode(&sb, c, nil)
		}
	case xmlElementNode:
		writeXMLNode(&sb, n, n.inScopeNamespaces())
	default:
		return n.stringValue()
	}
	return sb.String()
}

func writeXMLNode(sb *strings.Builder, n *xmlNode, nsDecls map[string]string) {
	switch n.typ {
	case xmlTextNode:
		_ = xml.EscapeText(sb, []byte(n.data))
	case xmlCommentNode:
		sb.WriteString("<!--")
		sb.WriteString(n.data)
		sb.WriteString("-->")
	case xmlPINode:
		sb.WriteString("<?")
		sb.WriteString(n.local)
		if n.data != "" {
			sb.WriteString(" ")
			sb.WriteString(n.data)
		}
		sb.WriteString("?>")
	case xmlElementNode:
		if nsDecls == nil {
			nsDecls = n.nsDecls
		}
		sb.WriteString("<")
		sb.WriteString(n.qname())
		prefixes := make([]string, 0, len(nsDecls))
		for p := range nsDecls {
			prefixes = append(prefixes, p)
		}
		sort.Strings(prefixes)
		for _, p := range prefixes {
			if p == "" {
				sb.WriteString(` xmlns="`)
			} else {
				sb.WriteString(" xmlns:")
				sb.WriteString(p)
				sb.WriteString(`="`)
			}
			_ = xml.EscapeText(sb, []byte(nsDecls[p]))
			sb.WriteString(`"`)
		}
		for _, a := range n.attrs {
			sb.WriteString(" ")
			sb.WriteString(a.qname())
			sb.WriteString(`="`)
			_ = xml.EscapeText(sb, []byte(a.data))
			sb.WriteString(`"`)
		}
		if len(n.children) == 0 {
			sb.WriteString("/>")
			return
		}
		sb.WriteString(">")
		for _, c := range n.children {
			writeXMLNode(sb, c, nil)
		}
		sb.WriteString("</")
		sb.WriteString(n.qname())
		sb.WriteString(">")
	}
}
