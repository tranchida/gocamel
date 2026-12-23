package gocamel

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrSchemaValidation is matched (errors.Is) by every XML Schema validation
// failure. Such failures also match ErrValidationFailed.
var ErrSchemaValidation = errors.New("xml schema validation failed")

// MaxXSDValidationIssues caps the number of issues collected for one document.
var MaxXSDValidationIssues = 100

// maxXSDMatchSteps bounds the work spent matching one content model.
const maxXSDMatchSteps = 1_000_000

// XSDValidationIssue describes one schema violation.
type XSDValidationIssue struct {
	Line    int    // 1-based line of the offending element in the instance document
	Path    string // element path, e.g. /order/item
	Message string
}

func (i XSDValidationIssue) String() string {
	return fmt.Sprintf("line %d: %s: %s", i.Line, i.Path, i.Message)
}

// XSDValidationError reports every issue found while validating a document.
// It matches ErrSchemaValidation and ErrValidationFailed with errors.Is.
type XSDValidationError struct {
	Issues []XSDValidationIssue
}

func (e *XSDValidationError) Error() string {
	if len(e.Issues) == 0 {
		return ErrSchemaValidation.Error()
	}
	msg := ErrSchemaValidation.Error() + ": " + e.Issues[0].String()
	if n := len(e.Issues) - 1; n > 0 {
		msg += fmt.Sprintf(" (and %d more issue(s))", n)
	}
	return msg
}

// Is makes errors.Is match ErrSchemaValidation and ErrValidationFailed.
func (e *XSDValidationError) Is(target error) bool {
	return target == ErrSchemaValidation || target == ErrValidationFailed
}

// Validate validates an XML document (string, []byte, io.Reader or a value
// marshalled with encoding/xml) against the schema. It returns nil, an
// *XSDValidationError listing the violations, or a parse error that also
// matches ErrSchemaValidation.
func (s *XSDSchema) Validate(source any) error {
	if s == nil {
		return fmt.Errorf("xsd: nil schema")
	}
	data, err := xmlSourceBytes(source)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSchemaValidation, err)
	}
	doc, err := parseXMLDocument(data)
	if err != nil {
		return &XSDValidationError{Issues: []XSDValidationIssue{{Line: 0, Path: "/", Message: err.Error()}}}
	}
	v := &xsdValidator{s: s}
	root := doc.documentElement()
	decl, ok := s.elements[xsdQName{root.space, root.local}]
	if !ok {
		v.report(root, "/"+root.qname(), "no global element declaration for %s", xsdQName{root.space, root.local})
	} else {
		v.validateElement(root, decl, "/"+root.qname())
	}
	if len(v.issues) > 0 {
		return &XSDValidationError{Issues: v.issues}
	}
	return nil
}

type xsdValidator struct {
	s      *XSDSchema
	issues []XSDValidationIssue
}

func (v *xsdValidator) full() bool {
	return MaxXSDValidationIssues > 0 && len(v.issues) >= MaxXSDValidationIssues
}

func (v *xsdValidator) report(n *xmlNode, path, format string, args ...any) {
	if v.full() {
		return
	}
	message := fmt.Sprintf(format, args...)
	if len(message) > maxXSDIssueLength {
		// Messages quote the offending value, which may be megabytes long.
		message = strings.ToValidUTF8(message[:maxXSDIssueLength], "") + "..."
	}
	v.issues = append(v.issues, XSDValidationIssue{Line: n.line, Path: path, Message: message})
}

// maxXSDIssueLength caps the length in bytes of a validation message.
const maxXSDIssueLength = 1024

func xsiAttr(n *xmlNode, local string) (string, bool) {
	for _, a := range n.attrs {
		if a.space == xsiNamespaceURI && a.local == local {
			return a.data, true
		}
	}
	return "", false
}

func (v *xsdValidator) validateElement(n *xmlNode, decl *xsdElement, path string) {
	if v.full() {
		return
	}
	if decl.abstract {
		v.report(n, path, "element %s is abstract", decl.name)
		return
	}
	if nilVal, ok := xsiAttr(n, "nil"); ok && (strings.TrimSpace(nilVal) == "true" || strings.TrimSpace(nilVal) == "1") {
		if !decl.nillable {
			v.report(n, path, "element is not nillable")
			return
		}
		if len(n.elementChildren()) > 0 || strings.TrimSpace(n.stringValue()) != "" {
			v.report(n, path, "nil element must be empty")
		}
		if decl.complex != nil && !decl.complex.anyType {
			v.validateAttributes(n, decl.complex, path)
		}
		return
	}

	switch {
	case decl.simple != nil:
		v.checkNoAttributes(n, path)
		if v.checkNoElementChildren(n, path) {
			v.validateSimpleValue(n, path, decl.simple, decl)
		}
	case decl.complex != nil:
		v.validateComplex(n, decl.complex, decl, path)
	default:
		// xs:anyType: any content is valid.
	}
}

func (v *xsdValidator) checkNoAttributes(n *xmlNode, path string) {
	for _, a := range n.attrs {
		if a.space != xsiNamespaceURI {
			v.report(n, path, "attribute %s is not allowed", a.qname())
		}
	}
}

func (v *xsdValidator) checkNoElementChildren(n *xmlNode, path string) bool {
	if kids := n.elementChildren(); len(kids) > 0 {
		v.report(kids[0], path, "element has simple content, child element <%s> is not allowed", kids[0].qname())
		return false
	}
	return true
}

func (v *xsdValidator) validateSimpleValue(n *xmlNode, path string, st *xsdSimpleType, decl *xsdElement) {
	value := n.stringValue()
	fixed := decl.fixed
	if value == "" {
		// An empty element takes the declared default or fixed value.
		switch {
		case fixed != nil:
			value = *fixed
		case decl.defaultVal != nil:
			value = *decl.defaultVal
		}
	}
	if err := st.validate(value); err != nil {
		v.report(n, path, "%v", err)
		return
	}
	if fixed != nil && !st.valuesEqual(xsdNormalize(value, st.whitespace()), xsdNormalize(*fixed, st.whitespace())) {
		v.report(n, path, "value %q does not match fixed value %q", value, *fixed)
	}
}

func (v *xsdValidator) validateAttributes(n *xmlNode, ct *xsdComplexType, path string) {
	declared := make(map[xsdQName]*xsdAttribute, len(ct.attributes))
	for _, a := range ct.attributes {
		declared[a.name] = a
	}
	present := map[xsdQName]bool{}
	for _, a := range n.attrs {
		if a.space == xsiNamespaceURI {
			continue
		}
		q := xsdQName{a.space, a.local}
		present[q] = true
		apath := path + "/@" + a.qname()
		if d, ok := declared[q]; ok {
			v.checkAttributeValue(n, apath, d, a.data)
			continue
		}
		w := ct.anyAttribute
		if w == nil || !w.allows(a.space) {
			v.report(n, path, "attribute %s is not allowed", a.qname())
			continue
		}
		if w.process == "skip" {
			continue
		}
		g, ok := v.s.attributes[q]
		if !ok {
			if w.process == "strict" && a.space != xmlNamespaceURI {
				v.report(n, path, "no global attribute declaration for %s", q)
			}
			continue
		}
		v.checkAttributeValue(n, apath, g, a.data)
	}
	for _, d := range ct.attributes {
		if d.required && !present[d.name] {
			v.report(n, path, "missing required attribute %s", d.name.local)
		}
	}
}

func (v *xsdValidator) checkAttributeValue(n *xmlNode, path string, d *xsdAttribute, value string) {
	if err := d.typ.validate(value); err != nil {
		v.report(n, path, "%v", err)
		return
	}
	if d.fixed != nil {
		ws := d.typ.whitespace()
		if !d.typ.valuesEqual(xsdNormalize(value, ws), xsdNormalize(*d.fixed, ws)) {
			v.report(n, path, "value %q does not match fixed value %q", value, *d.fixed)
		}
	}
}

func (v *xsdValidator) validateComplex(n *xmlNode, ct *xsdComplexType, decl *xsdElement, path string) {
	if ct.anyType {
		return
	}
	if ct.abstract {
		v.report(n, path, "type %s is abstract", ct.name)
		return
	}
	v.validateAttributes(n, ct, path)

	if ct.simple != nil {
		if v.checkNoElementChildren(n, path) {
			v.validateSimpleValue(n, path, ct.simple, decl)
		}
		return
	}

	if !ct.mixed {
		for _, c := range n.children {
			if c.typ == xmlTextNode && strings.TrimSpace(c.data) != "" {
				v.report(n, path, "text content is not allowed in element-only content")
				break
			}
		}
	}

	kids := n.elementChildren()
	if ct.content == nil {
		if len(kids) > 0 {
			v.report(kids[0], path, "element must be empty, child element <%s> is not allowed", kids[0].qname())
		}
		return
	}

	m := &xsdMatcher{s: v.s, kids: kids, furthestFail: -1}
	ends := m.match(ct.content, 0)
	if m.err != nil {
		v.report(n, path, "%v", m.err)
		return
	}
	if !ends[len(kids)] {
		furthest := m.furthest
		expected := m.expectedList()
		switch {
		case m.furthestFail > furthest:
			furthest = m.furthestFail
		}
		if furthest < len(kids) {
			msg := fmt.Sprintf("unexpected element <%s>", kids[furthest].qname())
			if expected != "" {
				msg += "; expected " + expected
			}
			v.report(kids[furthest], path, "%s", msg)
		} else {
			msg := "content is incomplete"
			if expected != "" {
				msg += "; expected " + expected
			}
			v.report(n, path, "%s", msg)
		}
		return
	}

	decls := v.s.childDeclarations(ct)
	for _, c := range kids {
		cpath := path + "/" + c.qname()
		q := xsdQName{c.space, c.local}
		if d, ok := decls.elements[q]; ok {
			v.validateElement(c, d, cpath)
			continue
		}
		// Matched a wildcard.
		process := "strict"
		for _, w := range decls.wildcards {
			if w.allows(c.space) {
				process = w.process
				break
			}
		}
		if process == "skip" {
			continue
		}
		if g, ok := v.s.elements[q]; ok {
			v.validateElement(c, g, cpath)
		} else if process == "strict" {
			v.report(c, cpath, "no global element declaration for %s", q)
		}
	}
}

// ---------- content model matching ----------

type xsdMatcher struct {
	s            *XSDSchema
	kids         []*xmlNode
	steps        int
	err          error
	furthest     int
	furthestFail int
	expected     map[string]bool
}

type xsdPosSet map[int]bool

func (m *xsdMatcher) tick() bool {
	m.steps++
	if m.steps > maxXSDMatchSteps {
		if m.err == nil {
			m.err = fmt.Errorf("content model too complex to validate")
		}
		return false
	}
	return true
}

func (m *xsdMatcher) expectedList() string {
	if len(m.expected) == 0 {
		return ""
	}
	names := make([]string, 0, len(m.expected))
	for n := range m.expected {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 1 {
		return names[0]
	}
	return "one of: " + strings.Join(names, ", ")
}

func (m *xsdMatcher) noteFailure(pos int, what string) {
	if pos > m.furthestFail {
		m.furthestFail = pos
		m.expected = map[string]bool{}
	}
	if pos == m.furthestFail {
		m.expected[what] = true
	}
}

// match returns the set of positions reachable after matching p (with its
// occurrence constraints) starting at start.
func (m *xsdMatcher) match(p *xsdParticle, start int) xsdPosSet {
	result := xsdPosSet{}
	if p.min == 0 {
		result[start] = true
	}
	frontier := xsdPosSet{start: true}
	seen := xsdPosSet{start: true}
	for i := 1; len(frontier) > 0 && (p.max < 0 || i <= p.max); i++ {
		next := xsdPosSet{}
		for pos := range frontier {
			if !m.tick() {
				return xsdPosSet{}
			}
			for end := range m.matchOnce(p, pos) {
				if end == pos {
					// An empty iteration satisfies every remaining required one.
					result[pos] = true
					continue
				}
				next[end] = true
			}
		}
		frontier = xsdPosSet{}
		for pos := range next {
			if pos > m.furthest {
				m.furthest = pos
			}
			if i >= p.min {
				result[pos] = true
			}
			if !seen[pos] || i < p.min {
				frontier[pos] = true
			}
			seen[pos] = true
		}
		if p.max < 0 && i > len(m.kids)+1 {
			break
		}
	}
	return result
}

func (m *xsdMatcher) matchOnce(p *xsdParticle, pos int) xsdPosSet {
	switch p.kind {
	case particleElement:
		if pos < len(m.kids) && m.s.elementMatches(p.element, m.kids[pos]) {
			return xsdPosSet{pos + 1: true}
		}
		m.noteFailure(pos, "<"+p.element.name.local+">")
		return nil
	case particleAny:
		if pos < len(m.kids) && p.wildcard.allows(m.kids[pos].space) {
			return xsdPosSet{pos + 1: true}
		}
		m.noteFailure(pos, "any element")
		return nil
	case particleSequence:
		cur := xsdPosSet{pos: true}
		for _, c := range p.children {
			next := xsdPosSet{}
			for q := range cur {
				for e := range m.match(c, q) {
					next[e] = true
				}
			}
			cur = next
			if len(cur) == 0 {
				return nil
			}
		}
		return cur
	case particleChoice:
		out := xsdPosSet{}
		for _, c := range p.children {
			for e := range m.match(c, pos) {
				out[e] = true
			}
		}
		return out
	case particleAll:
		used := make([]bool, len(p.children))
		i := pos
	outer:
		for i < len(m.kids) {
			for ci, c := range p.children {
				if !used[ci] && m.s.elementMatches(c.element, m.kids[i]) {
					used[ci] = true
					i++
					continue outer
				}
			}
			break
		}
		for ci, c := range p.children {
			if !used[ci] && c.min > 0 {
				m.noteFailure(i, "<"+c.element.name.local+">")
				return nil
			}
		}
		return xsdPosSet{i: true}
	}
	return nil
}

// elementMatches reports whether an instance element matches a declaration,
// directly or through its substitution group.
func (s *XSDSchema) elementMatches(decl *xsdElement, n *xmlNode) bool {
	q := xsdQName{n.space, n.local}
	if q == decl.name {
		return !decl.abstract
	}
	return s.substitute(decl.name, q, 0) != nil
}

// substitute finds the member of head's substitution group named q.
func (s *XSDSchema) substitute(head, q xsdQName, depth int) *xsdElement {
	if depth > 64 {
		return nil
	}
	for _, m := range s.substs[head] {
		if m.name == q && !m.abstract {
			return m
		}
		if found := s.substitute(m.name, q, depth+1); found != nil {
			return found
		}
	}
	return nil
}

type xsdChildDecls struct {
	elements  map[xsdQName]*xsdElement
	wildcards []*xsdWildcard
}

// childDeclarations maps every element name allowed by the content model of
// ct to its declaration. XSD's "Element Declarations Consistent" constraint
// guarantees that a name maps to a single type within one content model.
func (s *XSDSchema) childDeclarations(ct *xsdComplexType) *xsdChildDecls {
	if v, ok := s.childCache.Load(ct); ok {
		return v.(*xsdChildDecls)
	}
	d := &xsdChildDecls{elements: map[xsdQName]*xsdElement{}}
	visited := map[*xsdParticle]bool{}
	var walk func(p *xsdParticle)
	walk = func(p *xsdParticle) {
		if p == nil || visited[p] {
			return
		}
		visited[p] = true
		switch p.kind {
		case particleElement:
			if _, ok := d.elements[p.element.name]; !ok {
				d.elements[p.element.name] = p.element
			}
			s.addSubstitutes(d, p.element.name, 0)
		case particleAny:
			d.wildcards = append(d.wildcards, p.wildcard)
		default:
			for _, c := range p.children {
				walk(c)
			}
		}
	}
	walk(ct.content)
	actual, _ := s.childCache.LoadOrStore(ct, d)
	return actual.(*xsdChildDecls)
}

func (s *XSDSchema) addSubstitutes(d *xsdChildDecls, head xsdQName, depth int) {
	if depth > 64 {
		return
	}
	for _, m := range s.substs[head] {
		if _, ok := d.elements[m.name]; !ok {
			d.elements[m.name] = m
		}
		s.addSubstitutes(d, m.name, depth+1)
	}
}
