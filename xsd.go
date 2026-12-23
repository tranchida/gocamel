package gocamel

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// This file loads and compiles W3C XML Schema (XSD 1.0) documents into the
// model used by the validator in xsd_validate.go. It is stdlib-only.
//
// Supported: global and local elements (ref, type, anonymous types,
// nillable, fixed, substitutionGroup, abstract), named and anonymous
// complex types (sequence, choice, all, nested groups, minOccurs/maxOccurs,
// mixed, simpleContent and complexContent extension/restriction), model
// groups and attribute groups, attributes (use, fixed, form), wildcards
// (xs:any, xs:anyAttribute with namespace constraints and processContents),
// simple types (restriction with every facet, list, union) and all built-in
// datatypes, xs:include and xs:import of local files.
//
// Not supported: identity constraints (xs:key, xs:keyref, xs:unique are
// ignored), xs:redefine, xsi:type substitution, ID/IDREF uniqueness checks,
// character class subtraction in patterns, and remote schema locations.

type xsdQName struct{ space, local string }

func (q xsdQName) String() string {
	if q.space == "" {
		return q.local
	}
	return "{" + q.space + "}" + q.local
}

type xsdParticleKind int

const (
	particleElement xsdParticleKind = iota
	particleSequence
	particleChoice
	particleAll
	particleAny
)

type xsdParticle struct {
	kind     xsdParticleKind
	min, max int // max < 0 = unbounded
	element  *xsdElement
	children []*xsdParticle
	wildcard *xsdWildcard
}

type xsdWildcard struct {
	any     bool            // ##any
	other   string          // ##other: target namespace to exclude ("" also excluded)
	allowed map[string]bool // explicit list ("" = ##local)
	process string          // strict, lax, skip
	isOther bool
}

func (w *xsdWildcard) allows(ns string) bool {
	switch {
	case w.any:
		return true
	case w.isOther:
		return ns != "" && ns != w.other
	}
	return w.allowed[ns]
}

type xsdElement struct {
	name       xsdQName
	simple     *xsdSimpleType  // simple content type
	complex    *xsdComplexType // complex type; both nil = xs:anyType
	nillable   bool
	abstract   bool
	fixed      *string
	defaultVal *string // value of an empty element
	substGroup *xsdQName
}

type xsdAttribute struct {
	name     xsdQName
	typ      *xsdSimpleType
	required bool
	fixed    *string
}

type xsdComplexType struct {
	name         string
	mixed        bool
	content      *xsdParticle   // nil = empty content
	simple       *xsdSimpleType // simple content
	attributes   []*xsdAttribute
	anyAttribute *xsdWildcard
	anyType      bool // xs:anyType: anything goes
	abstract     bool

	// Compilation state. References from elements only need the pointer, so a
	// type may refer to itself; a derived type needs its base to be done.
	fill  func() error // compiles the type; nil once started
	ready bool
}

// XSDSchema is a compiled XML Schema. It is immutable and safe for
// concurrent use once loaded.
type XSDSchema struct {
	elements map[xsdQName]*xsdElement
	substs   map[xsdQName][]*xsdElement // head -> direct members

	childCache sync.Map // *xsdComplexType -> *xsdChildDecls, filled lazily by validations

	// compilation state
	raw         map[string]map[xsdQName]xsdRaw // kind -> name -> raw node
	simpleTypes map[xsdQName]*xsdSimpleType
	complex     map[xsdQName]*xsdComplexType
	groups      map[xsdQName]*xsdParticle
	attrGroups  map[xsdQName]*xsdAttrGroup
	attributes  map[xsdQName]*xsdAttribute
	inProgress  map[string]bool
	pending     []*xsdComplexType // referenced types still to compile
}

type xsdAttrGroup struct {
	attrs []*xsdAttribute
	any   *xsdWildcard
}

type xsdDoc struct {
	targetNS      string
	elemQualified bool
	attrQualified bool
	location      string
}

type xsdRaw struct {
	node *xmlNode
	doc  *xsdDoc
}

// xsdLoader reads a schema document referenced from another one.
type xsdLoader func(location, from string) (data []byte, resolved string, err error)

// ParseXSDSchema compiles a schema from its XML text. xs:include and
// xs:import with a schemaLocation are rejected; use LoadXSDSchema or
// LoadXSDSchemaFS for multi-document schemas.
func ParseXSDSchema(data []byte) (*XSDSchema, error) {
	return compileXSD(data, "", func(location, _ string) ([]byte, string, error) {
		return nil, "", fmt.Errorf("cannot resolve schemaLocation %q: use LoadXSDSchema or LoadXSDSchemaFS", location)
	})
}

// LoadXSDSchema loads a schema file. Included and imported schemas
// (schemaLocation) are resolved relative to the including file and must stay
// inside the directory of the main schema; remote locations are refused.
func LoadXSDSchema(file string) (*XSDSchema, error) {
	if err := ValidatePath(file); err != nil {
		return nil, fmt.Errorf("xsd: invalid schema path: %w", err)
	}
	rootDir := filepath.Dir(file)
	data, err := os.ReadFile(file) // #nosec G304 -- path validated above; schema paths are trusted configuration
	if err != nil {
		return nil, fmt.Errorf("xsd: failed to read schema %s: %w", file, err)
	}
	return compileXSD(data, filepath.Clean(file), func(location, from string) ([]byte, string, error) {
		if err := checkXSDLocation(location); err != nil {
			return nil, "", err
		}
		target := filepath.Join(filepath.Dir(from), filepath.FromSlash(location))
		if err := ValidatePathInDir(target, rootDir); err != nil {
			return nil, "", fmt.Errorf("schemaLocation %q: %w", location, err)
		}
		b, err := os.ReadFile(target) // #nosec G304 G703 -- confined to the schema directory above
		if err != nil {
			return nil, "", fmt.Errorf("failed to read schema %s: %w", target, err)
		}
		return b, target, nil
	})
}

// LoadXSDSchemaFS loads a schema from a file system, such as an embed.FS.
// schemaLocation values are resolved relative to the including document.
func LoadXSDSchemaFS(fsys fs.FS, name string) (*XSDSchema, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("xsd: failed to read schema %s: %w", name, err)
	}
	return compileXSD(data, path.Clean(name), func(location, from string) ([]byte, string, error) {
		if err := checkXSDLocation(location); err != nil {
			return nil, "", err
		}
		target := path.Join(path.Dir(from), location)
		if !fs.ValidPath(target) {
			return nil, "", fmt.Errorf("schemaLocation %q escapes the file system root", location)
		}
		b, err := fs.ReadFile(fsys, target)
		if err != nil {
			return nil, "", fmt.Errorf("failed to read schema %s: %w", target, err)
		}
		return b, target, nil
	})
}

func checkXSDLocation(location string) error {
	if strings.Contains(location, "://") || strings.HasPrefix(location, "/") || filepath.IsAbs(location) {
		return fmt.Errorf("schemaLocation %q must be a relative local path", location)
	}
	if strings.Contains(location, "\x00") {
		return fmt.Errorf("schemaLocation contains a null byte")
	}
	return nil
}

func compileXSD(data []byte, location string, load xsdLoader) (*XSDSchema, error) {
	s := &XSDSchema{
		elements:    map[xsdQName]*xsdElement{},
		substs:      map[xsdQName][]*xsdElement{},
		raw:         map[string]map[xsdQName]xsdRaw{},
		simpleTypes: map[xsdQName]*xsdSimpleType{},
		complex:     map[xsdQName]*xsdComplexType{},
		groups:      map[xsdQName]*xsdParticle{},
		attrGroups:  map[xsdQName]*xsdAttrGroup{},
		attributes:  map[xsdQName]*xsdAttribute{},
		inProgress:  map[string]bool{},
	}
	visited := map[string]bool{}
	if err := s.collect(data, location, nil, load, visited); err != nil {
		return nil, err
	}
	// Compile every global component so reference errors surface at load time.
	for _, kind := range []string{"simpleType", "complexType", "group", "attributeGroup", "attribute", "element"} {
		for name := range s.raw[kind] {
			var err error
			switch kind {
			case "simpleType":
				_, err = s.simpleTypeByName(name)
			case "complexType":
				s.complexTypeRef(name) // compiled below
			case "group":
				_, err = s.groupByName(name)
			case "attributeGroup":
				_, err = s.attrGroupByName(name)
			case "attribute":
				_, err = s.attributeByName(name)
			case "element":
				_, err = s.elementByName(name)
			}
			if err != nil {
				return nil, fmt.Errorf("xsd: %w", err)
			}
		}
	}
	// Compiling a type may reference new ones, which extends the list.
	for i := 0; i < len(s.pending); i++ {
		if err := s.compileComplexType(s.pending[i]); err != nil {
			return nil, fmt.Errorf("xsd: %w", err)
		}
	}
	for _, el := range s.elements {
		if el.substGroup != nil {
			head, ok := s.elements[*el.substGroup]
			if !ok {
				return nil, fmt.Errorf("xsd: element %s: unknown substitutionGroup %s", el.name, *el.substGroup)
			}
			s.substs[head.name] = append(s.substs[head.name], el)
		}
	}
	s.raw = nil
	s.inProgress = nil
	s.pending = nil
	return s, nil
}

// collect registers the global components of a schema document and of the
// documents it includes or imports. chameleonNS, when set, is the target
// namespace adopted by an included schema without targetNamespace.
func (s *XSDSchema) collect(data []byte, location string, chameleonNS *string, load xsdLoader, visited map[string]bool) error {
	doc, err := parseXMLDocument(data)
	if err != nil {
		return fmt.Errorf("xsd: %s: %w", xsdLocName(location), err)
	}
	root := doc.documentElement()
	if root.space != xsdNamespaceURI || root.local != "schema" {
		return fmt.Errorf("xsd: %s: root element must be xs:schema", xsdLocName(location))
	}
	d := &xsdDoc{
		targetNS:      xsdAttr(root, "targetNamespace"),
		elemQualified: xsdAttr(root, "elementFormDefault") == "qualified",
		attrQualified: xsdAttr(root, "attributeFormDefault") == "qualified",
		location:      location,
	}
	if chameleonNS != nil && d.targetNS == "" {
		d.targetNS = *chameleonNS
		adoptXSDNamespace(root, d.targetNS)
	}
	// A document without targetNamespace may be included by schemas of several
	// namespaces: it defines different components for each of them.
	if location != "" {
		key := location + "\x00" + d.targetNS
		if visited[key] {
			return nil
		}
		visited[key] = true
	}
	for _, c := range root.elementChildren() {
		if c.space != xsdNamespaceURI {
			continue
		}
		switch c.local {
		case "include", "import":
			loc := xsdAttr(c, "schemaLocation")
			if loc == "" {
				continue // namespace known to the processor or unused
			}
			sub, resolved, err := load(loc, location)
			if err != nil {
				return fmt.Errorf("xsd: %s: %w", xsdLocName(location), err)
			}
			var cham *string
			if c.local == "include" {
				cham = &d.targetNS
			}
			if err := s.collect(sub, resolved, cham, load, visited); err != nil {
				return err
			}
		case "redefine", "override":
			return fmt.Errorf("xsd: %s: xs:%s is not supported", xsdLocName(location), c.local)
		case "element", "attribute", "simpleType", "complexType", "group", "attributeGroup":
			name := xsdAttr(c, "name")
			if name == "" {
				return fmt.Errorf("xsd: %s: global xs:%s without name (line %d)", xsdLocName(location), c.local, c.line)
			}
			q := xsdQName{d.targetNS, name}
			if s.raw[c.local] == nil {
				s.raw[c.local] = map[xsdQName]xsdRaw{}
			}
			if _, dup := s.raw[c.local][q]; dup {
				return fmt.Errorf("xsd: duplicate global xs:%s %s", c.local, q)
			}
			s.raw[c.local][q] = xsdRaw{node: c, doc: d}
		}
	}
	return nil
}

// adoptXSDNamespace makes the unqualified references of an included schema
// without targetNamespace ("chameleon" include) resolve to the namespace of
// the including schema, as its components do.
func adoptXSDNamespace(root *xmlNode, namespace string) {
	if namespace == "" {
		return
	}
	if uri, _ := root.lookupNamespace(""); uri == "" {
		if root.nsDecls == nil {
			root.nsDecls = map[string]string{}
		}
		root.nsDecls[""] = namespace
	}
	var walk func(n *xmlNode)
	walk = func(n *xmlNode) {
		for _, c := range n.elementChildren() {
			if uri, declared := c.nsDecls[""]; declared && uri == "" {
				c.nsDecls[""] = namespace
			}
			walk(c)
		}
	}
	walk(root)
}

func xsdLocName(location string) string {
	if location == "" {
		return "schema"
	}
	return location
}

func xsdAttr(n *xmlNode, name string) string {
	for _, a := range n.attrs {
		if a.space == "" && a.local == name {
			return a.data
		}
	}
	return ""
}

// xsdBoolAttr reads an xs:boolean attribute, whose true values are "true" and
// "1".
func xsdBoolAttr(n *xmlNode, name string) bool {
	v := strings.TrimSpace(xsdAttr(n, name))
	return v == "true" || v == "1"
}

func xsdHasAttr(n *xmlNode, name string) (string, bool) {
	for _, a := range n.attrs {
		if a.space == "" && a.local == name {
			return a.data, true
		}
	}
	return "", false
}

// resolveQName resolves a QName-valued attribute using the namespace
// declarations in scope at n.
func xsdResolveQName(n *xmlNode, value string) (xsdQName, error) {
	value = strings.TrimSpace(value)
	prefix, local, found := strings.Cut(value, ":")
	if !found {
		local, prefix = prefix, ""
	}
	uri, ok := n.lookupNamespace(prefix)
	if !ok {
		return xsdQName{}, fmt.Errorf("undeclared namespace prefix %q in %q (line %d)", prefix, value, n.line)
	}
	return xsdQName{uri, local}, nil
}

func xsdXSChildren(n *xmlNode) []*xmlNode {
	var out []*xmlNode
	for _, c := range n.elementChildren() {
		if c.space == xsdNamespaceURI && c.local != "annotation" {
			out = append(out, c)
		}
	}
	return out
}

func xsdOccurs(n *xmlNode) (int, int, error) {
	minV, maxV := 1, 1
	if v, ok := xsdHasAttr(n, "minOccurs"); ok {
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || i < 0 {
			return 0, 0, fmt.Errorf("invalid minOccurs %q (line %d)", v, n.line)
		}
		minV = i
	}
	if v, ok := xsdHasAttr(n, "maxOccurs"); ok {
		v = strings.TrimSpace(v)
		if v == "unbounded" {
			maxV = -1
		} else {
			i, err := strconv.Atoi(v)
			if err != nil || i < 0 {
				return 0, 0, fmt.Errorf("invalid maxOccurs %q (line %d)", v, n.line)
			}
			maxV = i
		}
	}
	if maxV >= 0 && minV > maxV {
		return 0, 0, fmt.Errorf("minOccurs > maxOccurs (line %d)", n.line)
	}
	return minV, maxV, nil
}

func (s *XSDSchema) guard(key string) (func(), error) {
	if s.inProgress[key] {
		return nil, fmt.Errorf("circular definition of %s", key)
	}
	s.inProgress[key] = true
	return func() { delete(s.inProgress, key) }, nil
}

// ---------- types ----------

// typeByName resolves a type reference to a simple or complex type.
func (s *XSDSchema) typeByName(q xsdQName) (*xsdSimpleType, *xsdComplexType, error) {
	if q.space == xsdNamespaceURI {
		if q.local == "anyType" {
			return nil, &xsdComplexType{name: "xs:anyType", anyType: true}, nil
		}
		if st := builtinSimpleType(q.local); st != nil {
			return st, nil, nil
		}
		return nil, nil, fmt.Errorf("unknown built-in type xs:%s", q.local)
	}
	if _, ok := s.raw["simpleType"][q]; ok {
		st, err := s.simpleTypeByName(q)
		return st, nil, err
	}
	if ct := s.complexTypeRef(q); ct != nil {
		return nil, ct, nil
	}
	return nil, nil, fmt.Errorf("unknown type %s", q)
}

func (s *XSDSchema) simpleTypeRef(q xsdQName) (*xsdSimpleType, error) {
	st, ct, err := s.typeByName(q)
	if err != nil {
		return nil, err
	}
	if st == nil {
		if ct != nil && ct.anyType {
			return builtinSimpleType("anySimpleType"), nil
		}
		return nil, fmt.Errorf("type %s is not a simple type", q)
	}
	return st, nil
}

func (s *XSDSchema) simpleTypeByName(q xsdQName) (*xsdSimpleType, error) {
	if st, ok := s.simpleTypes[q]; ok {
		return st, nil
	}
	raw := s.raw["simpleType"][q]
	done, err := s.guard("simpleType " + q.String())
	if err != nil {
		return nil, err
	}
	defer done()
	st, err := s.compileSimpleType(raw.node, q.local)
	if err != nil {
		return nil, fmt.Errorf("simpleType %s: %w", q, err)
	}
	s.simpleTypes[q] = st
	return st, nil
}

func (s *XSDSchema) compileSimpleType(n *xmlNode, name string) (*xsdSimpleType, error) {
	kids := xsdXSChildren(n)
	if len(kids) != 1 {
		return nil, fmt.Errorf("xs:simpleType must contain one restriction, list or union (line %d)", n.line)
	}
	c := kids[0]
	st := &xsdSimpleType{name: name}
	switch c.local {
	case "restriction":
		base, rest, err := s.simpleBase(c)
		if err != nil {
			return nil, err
		}
		st.base = base
		if err := compileXSDFacets(st, rest); err != nil {
			return nil, err
		}
	case "list":
		st.variety = varietyList
		if it := xsdAttr(c, "itemType"); it != "" {
			q, err := xsdResolveQName(c, it)
			if err != nil {
				return nil, err
			}
			if st.item, err = s.simpleTypeRef(q); err != nil {
				return nil, err
			}
		} else {
			inner := xsdXSChildren(c)
			if len(inner) != 1 || inner[0].local != "simpleType" {
				return nil, fmt.Errorf("xs:list needs itemType or an inline xs:simpleType (line %d)", c.line)
			}
			it, err := s.compileSimpleType(inner[0], "")
			if err != nil {
				return nil, err
			}
			st.item = it
		}
	case "union":
		st.variety = varietyUnion
		for _, m := range strings.Fields(xsdAttr(c, "memberTypes")) {
			q, err := xsdResolveQName(c, m)
			if err != nil {
				return nil, err
			}
			mt, err := s.simpleTypeRef(q)
			if err != nil {
				return nil, err
			}
			st.members = append(st.members, mt)
		}
		for _, inner := range xsdXSChildren(c) {
			if inner.local == "simpleType" {
				mt, err := s.compileSimpleType(inner, "")
				if err != nil {
					return nil, err
				}
				st.members = append(st.members, mt)
			}
		}
		if len(st.members) == 0 {
			return nil, fmt.Errorf("xs:union without member types (line %d)", c.line)
		}
	default:
		return nil, fmt.Errorf("unexpected xs:%s in xs:simpleType (line %d)", c.local, c.line)
	}
	return st, nil
}

// simpleBase returns the base type of a restriction (base attribute or inline
// xs:simpleType) and the remaining (facet) children.
func (s *XSDSchema) simpleBase(c *xmlNode) (*xsdSimpleType, []*xmlNode, error) {
	kids := xsdXSChildren(c)
	if b := xsdAttr(c, "base"); b != "" {
		q, err := xsdResolveQName(c, b)
		if err != nil {
			return nil, nil, err
		}
		base, err := s.simpleTypeRef(q)
		return base, kids, err
	}
	if len(kids) > 0 && kids[0].local == "simpleType" {
		base, err := s.compileSimpleType(kids[0], "")
		return base, kids[1:], err
	}
	return nil, nil, fmt.Errorf("xs:restriction needs a base (line %d)", c.line)
}

func compileXSDFacets(st *xsdSimpleType, nodes []*xmlNode) error {
	f := &st.facets
	intFacet := func(n *xmlNode) (*int, error) {
		v, err := strconv.Atoi(strings.TrimSpace(xsdAttr(n, "value")))
		if err != nil || v < 0 {
			return nil, fmt.Errorf("invalid xs:%s value %q (line %d)", n.local, xsdAttr(n, "value"), n.line)
		}
		return &v, nil
	}
	var err error
	for _, n := range nodes {
		value := xsdAttr(n, "value")
		switch n.local {
		case "enumeration":
			f.enumeration = append(f.enumeration, value)
		case "pattern":
			re, perr := compileXSDPattern(value)
			if perr != nil {
				return fmt.Errorf("xs:pattern (line %d): %w", n.line, perr)
			}
			f.patterns = append(f.patterns, re)
			f.patternSrc = append(f.patternSrc, value)
		case "length":
			f.length, err = intFacet(n)
		case "minLength":
			f.minLength, err = intFacet(n)
		case "maxLength":
			f.maxLength, err = intFacet(n)
		case "totalDigits":
			f.totalDigits, err = intFacet(n)
		case "fractionDigits":
			f.fractionDigits, err = intFacet(n)
		case "minInclusive", "maxInclusive", "minExclusive", "maxExclusive":
			v := strings.TrimSpace(value)
			if st.base != nil {
				if verr := st.base.validate(v); verr != nil {
					return fmt.Errorf("invalid xs:%s value (line %d): %w", n.local, n.line, verr)
				}
				if _, ok := st.base.compareValues(v, v); !ok {
					return fmt.Errorf("xs:%s is not applicable to %s (line %d)", n.local, st.base.displayName(), n.line)
				}
			}
			switch n.local {
			case "minInclusive":
				f.minInclusive = &v
			case "maxInclusive":
				f.maxInclusive = &v
			case "minExclusive":
				f.minExclusive = &v
			default:
				f.maxExclusive = &v
			}
		case "whiteSpace":
			var ws xsdWhitespace
			switch value {
			case "preserve":
				ws = wsPreserve
			case "replace":
				ws = wsReplace
			case "collapse":
				ws = wsCollapse
			default:
				return fmt.Errorf("invalid xs:whiteSpace value %q (line %d)", value, n.line)
			}
			f.whitespace = &ws
		case "simpleType", "attribute", "attributeGroup", "anyAttribute":
			// handled by callers (simpleContent restriction) or not facets
		default:
			return fmt.Errorf("unsupported facet xs:%s (line %d)", n.local, n.line)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// complexTypeRef returns a global complex type, or nil if it is not declared.
// The type may not be compiled yet: it is queued, so that the content of a type
// can refer to the type itself, directly or through others.
func (s *XSDSchema) complexTypeRef(q xsdQName) *xsdComplexType {
	if ct, ok := s.complex[q]; ok {
		return ct
	}
	raw, ok := s.raw["complexType"][q]
	if !ok {
		return nil
	}
	ct := s.queueComplexType(q.local, raw.node, raw.doc, "complexType "+q.String())
	s.complex[q] = ct
	return ct
}

// queueComplexType declares a type whose definition is compiled later.
func (s *XSDSchema) queueComplexType(name string, n *xmlNode, d *xsdDoc, label string) *xsdComplexType {
	ct := &xsdComplexType{name: name}
	ct.fill = func() error {
		if err := s.fillComplexType(ct, n, d); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		return nil
	}
	s.pending = append(s.pending, ct)
	return ct
}

// compileComplexType compiles a queued type. Only a derivation compiles another
// type (its base) while doing so, therefore finding a type that is started but
// not ready means that it derives from itself.
func (s *XSDSchema) compileComplexType(ct *xsdComplexType) error {
	if ct.ready || ct.anyType {
		return nil
	}
	if ct.fill == nil {
		return fmt.Errorf("circular derivation from %s", ct.name)
	}
	fill := ct.fill
	ct.fill = nil
	if err := fill(); err != nil {
		return err
	}
	ct.ready = true
	return nil
}

// baseComplexType resolves the base of a complexContent derivation, which
// must be fully compiled (derivation cannot be circular).
func (s *XSDSchema) baseComplexType(n *xmlNode) (*xsdSimpleType, *xsdComplexType, error) {
	q, err := xsdResolveQName(n, xsdAttr(n, "base"))
	if err != nil {
		return nil, nil, err
	}
	st, ct, err := s.typeByName(q)
	if err != nil {
		return nil, nil, err
	}
	if ct != nil {
		if err := s.compileComplexType(ct); err != nil {
			return nil, nil, err
		}
	}
	return st, ct, nil
}

func (s *XSDSchema) fillComplexType(ct *xsdComplexType, n *xmlNode, d *xsdDoc) error {
	ct.mixed = xsdBoolAttr(n, "mixed")
	ct.abstract = xsdBoolAttr(n, "abstract")
	kids := xsdXSChildren(n)
	if len(kids) > 0 && (kids[0].local == "simpleContent" || kids[0].local == "complexContent") {
		derivs := xsdXSChildren(kids[0])
		if len(derivs) != 1 || (derivs[0].local != "extension" && derivs[0].local != "restriction") {
			return fmt.Errorf("xs:%s must contain an extension or restriction (line %d)", kids[0].local, kids[0].line)
		}
		der := derivs[0]
		baseSimple, baseComplex, err := s.baseComplexType(der)
		if err != nil {
			return err
		}
		if kids[0].local == "simpleContent" {
			return s.fillSimpleContent(ct, der, baseSimple, baseComplex, d)
		}
		if _, ok := xsdHasAttr(kids[0], "mixed"); ok {
			ct.mixed = xsdBoolAttr(kids[0], "mixed")
		}
		if baseComplex == nil {
			return fmt.Errorf("complexContent base must be a complex type (line %d)", der.line)
		}
		content, attrs, anyAttr, err := s.compileContentAndAttrs(xsdXSChildren(der), d)
		if err != nil {
			return err
		}
		if der.local == "extension" {
			ct.anyType = baseComplex.anyType && content == nil
			switch {
			case baseComplex.content == nil:
				ct.content = content
			case content == nil:
				ct.content = baseComplex.content
			default:
				ct.content = &xsdParticle{kind: particleSequence, min: 1, max: 1, children: []*xsdParticle{baseComplex.content, content}}
			}
			ct.attributes = mergeXSDAttributes(baseComplex.attributes, attrs, nil)
			ct.anyAttribute = anyAttr
			if ct.anyAttribute == nil {
				ct.anyAttribute = baseComplex.anyAttribute
			}
			if baseComplex.mixed {
				ct.mixed = true
			}
		} else {
			ct.content = content
			prohibited := xsdProhibited(xsdXSChildren(der), d)
			ct.attributes = mergeXSDAttributes(baseComplex.attributes, attrs, prohibited)
			ct.anyAttribute = anyAttr
		}
		return nil
	}
	content, attrs, anyAttr, err := s.compileContentAndAttrs(kids, d)
	if err != nil {
		return err
	}
	ct.content, ct.attributes, ct.anyAttribute = content, attrs, anyAttr
	return nil
}

func (s *XSDSchema) fillSimpleContent(ct *xsdComplexType, der *xmlNode, baseSimple *xsdSimpleType, baseComplex *xsdComplexType, d *xsdDoc) error {
	var baseAttrs []*xsdAttribute
	var baseAny *xsdWildcard
	var contentType *xsdSimpleType
	switch {
	case baseSimple != nil:
		contentType = baseSimple
	case baseComplex != nil && baseComplex.simple != nil:
		contentType = baseComplex.simple
		baseAttrs = baseComplex.attributes
		baseAny = baseComplex.anyAttribute
	case baseComplex != nil && baseComplex.anyType:
		contentType = builtinSimpleType("anySimpleType")
	default:
		return fmt.Errorf("simpleContent base must be a simple type or a complex type with simple content (line %d)", der.line)
	}
	kids := xsdXSChildren(der)
	if der.local == "restriction" {
		restricted := &xsdSimpleType{base: contentType}
		var facetNodes []*xmlNode
		for _, k := range kids {
			switch k.local {
			case "attribute", "attributeGroup", "anyAttribute":
			case "simpleType":
				inner, err := s.compileSimpleType(k, "")
				if err != nil {
					return err
				}
				restricted.base = inner
			default:
				facetNodes = append(facetNodes, k)
			}
		}
		if err := compileXSDFacets(restricted, facetNodes); err != nil {
			return err
		}
		contentType = restricted
	}
	_, attrs, anyAttr, err := s.compileContentAndAttrs(xsdAttrNodes(kids), d)
	if err != nil {
		return err
	}
	ct.simple = contentType
	ct.attributes = mergeXSDAttributes(baseAttrs, attrs, xsdProhibited(kids, d))
	ct.anyAttribute = anyAttr
	if ct.anyAttribute == nil && der.local == "extension" {
		ct.anyAttribute = baseAny
	}
	return nil
}

func xsdAttrNodes(nodes []*xmlNode) []*xmlNode {
	var out []*xmlNode
	for _, n := range nodes {
		switch n.local {
		case "attribute", "attributeGroup", "anyAttribute":
			out = append(out, n)
		}
	}
	return out
}

func xsdProhibited(nodes []*xmlNode, d *xsdDoc) map[xsdQName]bool {
	out := map[xsdQName]bool{}
	for _, n := range nodes {
		if n.local == "attribute" && xsdAttr(n, "use") == "prohibited" {
			if name := xsdAttr(n, "name"); name != "" {
				out[xsdLocalAttrName(n, name, d)] = true
			} else if ref := xsdAttr(n, "ref"); ref != "" {
				if q, err := xsdResolveQName(n, ref); err == nil {
					out[q] = true
				}
			}
		}
	}
	return out
}

func mergeXSDAttributes(base, own []*xsdAttribute, prohibited map[xsdQName]bool) []*xsdAttribute {
	byName := map[xsdQName]int{}
	var out []*xsdAttribute
	for _, a := range base {
		if prohibited[a.name] {
			continue
		}
		byName[a.name] = len(out)
		out = append(out, a)
	}
	for _, a := range own {
		if i, ok := byName[a.name]; ok {
			out[i] = a
			continue
		}
		byName[a.name] = len(out)
		out = append(out, a)
	}
	return out
}

// compileContentAndAttrs compiles the model group and attribute declarations
// found among the children of a complexType, extension or restriction.
func (s *XSDSchema) compileContentAndAttrs(kids []*xmlNode, d *xsdDoc) (*xsdParticle, []*xsdAttribute, *xsdWildcard, error) {
	var content *xsdParticle
	var attrs []*xsdAttribute
	var anyAttr *xsdWildcard
	for _, k := range kids {
		switch k.local {
		case "sequence", "choice", "all", "group":
			if content != nil {
				return nil, nil, nil, fmt.Errorf("more than one model group (line %d)", k.line)
			}
			p, err := s.compileParticle(k, d)
			if err != nil {
				return nil, nil, nil, err
			}
			content = p
		case "attribute":
			if xsdAttr(k, "use") == "prohibited" {
				continue
			}
			a, err := s.compileAttributeUse(k, d)
			if err != nil {
				return nil, nil, nil, err
			}
			attrs = append(attrs, a)
		case "attributeGroup":
			q, err := xsdResolveQName(k, xsdAttr(k, "ref"))
			if err != nil {
				return nil, nil, nil, err
			}
			g, err := s.attrGroupByName(q)
			if err != nil {
				return nil, nil, nil, err
			}
			attrs = append(attrs, g.attrs...)
			if g.any != nil && anyAttr == nil {
				anyAttr = g.any
			}
		case "anyAttribute":
			anyAttr = compileXSDWildcard(k, d)
		case "assert", "openContent":
			return nil, nil, nil, fmt.Errorf("xs:%s (XSD 1.1) is not supported (line %d)", k.local, k.line)
		}
	}
	return content, attrs, anyAttr, nil
}

func compileXSDWildcard(n *xmlNode, d *xsdDoc) *xsdWildcard {
	w := &xsdWildcard{process: xsdAttr(n, "processContents")}
	if w.process == "" {
		w.process = "strict"
	}
	ns, ok := xsdHasAttr(n, "namespace")
	if !ok {
		ns = "##any"
	}
	switch strings.TrimSpace(ns) {
	case "##any":
		w.any = true
	case "##other":
		w.isOther = true
		w.other = d.targetNS
	default:
		w.allowed = map[string]bool{}
		for _, item := range strings.Fields(ns) {
			switch item {
			case "##local":
				w.allowed[""] = true
			case "##targetNamespace":
				w.allowed[d.targetNS] = true
			default:
				w.allowed[item] = true
			}
		}
	}
	return w
}

func (s *XSDSchema) compileParticle(n *xmlNode, d *xsdDoc) (*xsdParticle, error) {
	minV, maxV, err := xsdOccurs(n)
	if err != nil {
		return nil, err
	}
	p := &xsdParticle{min: minV, max: maxV}
	switch n.local {
	case "element":
		p.kind = particleElement
		el, err := s.compileLocalElement(n, d)
		if err != nil {
			return nil, err
		}
		p.element = el
	case "any":
		p.kind = particleAny
		p.wildcard = compileXSDWildcard(n, d)
	case "group":
		q, err := xsdResolveQName(n, xsdAttr(n, "ref"))
		if err != nil {
			return nil, err
		}
		g, err := s.groupByName(q)
		if err != nil {
			return nil, err
		}
		cp := *g
		cp.min, cp.max = minV, maxV
		return &cp, nil
	case "sequence", "choice", "all":
		switch n.local {
		case "sequence":
			p.kind = particleSequence
		case "choice":
			p.kind = particleChoice
		default:
			p.kind = particleAll
		}
		for _, c := range xsdXSChildren(n) {
			child, err := s.compileParticle(c, d)
			if err != nil {
				return nil, err
			}
			if p.kind == particleAll && (child.kind != particleElement || child.max > 1) {
				return nil, fmt.Errorf("xs:all may only contain elements with maxOccurs <= 1 (line %d)", c.line)
			}
			p.children = append(p.children, child)
		}
	default:
		return nil, fmt.Errorf("unexpected xs:%s in a content model (line %d)", n.local, n.line)
	}
	return p, nil
}

func (s *XSDSchema) groupByName(q xsdQName) (*xsdParticle, error) {
	if g, ok := s.groups[q]; ok {
		return g, nil
	}
	raw, ok := s.raw["group"][q]
	if !ok {
		return nil, fmt.Errorf("unknown group %s", q)
	}
	done, err := s.guard("group " + q.String())
	if err != nil {
		return nil, err
	}
	defer done()
	kids := xsdXSChildren(raw.node)
	if len(kids) != 1 {
		return nil, fmt.Errorf("group %s must contain exactly one sequence, choice or all", q)
	}
	p, err := s.compileParticle(kids[0], raw.doc)
	if err != nil {
		return nil, fmt.Errorf("group %s: %w", q, err)
	}
	s.groups[q] = p
	return p, nil
}

func (s *XSDSchema) attrGroupByName(q xsdQName) (*xsdAttrGroup, error) {
	if g, ok := s.attrGroups[q]; ok {
		return g, nil
	}
	raw, ok := s.raw["attributeGroup"][q]
	if !ok {
		return nil, fmt.Errorf("unknown attributeGroup %s", q)
	}
	done, err := s.guard("attributeGroup " + q.String())
	if err != nil {
		return nil, err
	}
	defer done()
	_, attrs, anyAttr, err := s.compileContentAndAttrs(xsdXSChildren(raw.node), raw.doc)
	if err != nil {
		return nil, fmt.Errorf("attributeGroup %s: %w", q, err)
	}
	g := &xsdAttrGroup{attrs: attrs, any: anyAttr}
	s.attrGroups[q] = g
	return g, nil
}

// ---------- attributes ----------

func xsdLocalAttrName(n *xmlNode, name string, d *xsdDoc) xsdQName {
	form := xsdAttr(n, "form")
	if form == "qualified" || (form == "" && d.attrQualified) {
		return xsdQName{d.targetNS, name}
	}
	return xsdQName{"", name}
}

func (s *XSDSchema) attributeByName(q xsdQName) (*xsdAttribute, error) {
	if a, ok := s.attributes[q]; ok {
		return a, nil
	}
	if q.space == xmlNamespaceURI {
		// xml:lang, xml:space, xml:base, xml:id
		return &xsdAttribute{name: q, typ: builtinSimpleType("string")}, nil
	}
	raw, ok := s.raw["attribute"][q]
	if !ok {
		return nil, fmt.Errorf("unknown attribute %s", q)
	}
	a := &xsdAttribute{name: q}
	if err := s.fillAttributeType(a, raw.node); err != nil {
		return nil, fmt.Errorf("attribute %s: %w", q, err)
	}
	s.attributes[q] = a
	return a, nil
}

func (s *XSDSchema) fillAttributeType(a *xsdAttribute, n *xmlNode) error {
	if t := xsdAttr(n, "type"); t != "" {
		q, err := xsdResolveQName(n, t)
		if err != nil {
			return err
		}
		st, err := s.simpleTypeRef(q)
		if err != nil {
			return err
		}
		a.typ = st
	} else {
		for _, c := range xsdXSChildren(n) {
			if c.local == "simpleType" {
				st, err := s.compileSimpleType(c, "")
				if err != nil {
					return err
				}
				a.typ = st
			}
		}
	}
	if a.typ == nil {
		a.typ = builtinSimpleType("anySimpleType")
	}
	if f, ok := xsdHasAttr(n, "fixed"); ok {
		a.fixed = &f
		if err := a.typ.validate(f); err != nil {
			return fmt.Errorf("invalid fixed value: %w", err)
		}
	}
	return nil
}

func (s *XSDSchema) compileAttributeUse(n *xmlNode, d *xsdDoc) (*xsdAttribute, error) {
	required := xsdAttr(n, "use") == "required"
	if ref := xsdAttr(n, "ref"); ref != "" {
		q, err := xsdResolveQName(n, ref)
		if err != nil {
			return nil, err
		}
		g, err := s.attributeByName(q)
		if err != nil {
			return nil, err
		}
		a := *g
		a.required = required
		if f, ok := xsdHasAttr(n, "fixed"); ok {
			a.fixed = &f
		}
		return &a, nil
	}
	name := xsdAttr(n, "name")
	if name == "" {
		return nil, fmt.Errorf("xs:attribute needs a name or a ref (line %d)", n.line)
	}
	a := &xsdAttribute{name: xsdLocalAttrName(n, name, d), required: required}
	if err := s.fillAttributeType(a, n); err != nil {
		return nil, fmt.Errorf("attribute %s: %w", name, err)
	}
	return a, nil
}

// ---------- elements ----------

func (s *XSDSchema) elementByName(q xsdQName) (*xsdElement, error) {
	if el, ok := s.elements[q]; ok {
		return el, nil
	}
	raw, ok := s.raw["element"][q]
	if !ok {
		return nil, fmt.Errorf("unknown element %s", q)
	}
	el := &xsdElement{name: q}
	s.elements[q] = el // registered first: recursive structures are allowed
	if sg := xsdAttr(raw.node, "substitutionGroup"); sg != "" {
		hq, err := xsdResolveQName(raw.node, sg)
		if err != nil {
			return nil, err
		}
		el.substGroup = &hq
	}
	if err := s.fillElement(el, raw.node, raw.doc); err != nil {
		delete(s.elements, q)
		return nil, fmt.Errorf("element %s: %w", q, err)
	}
	return el, nil
}

func (s *XSDSchema) compileLocalElement(n *xmlNode, d *xsdDoc) (*xsdElement, error) {
	if ref := xsdAttr(n, "ref"); ref != "" {
		q, err := xsdResolveQName(n, ref)
		if err != nil {
			return nil, err
		}
		return s.elementByName(q)
	}
	name := xsdAttr(n, "name")
	if name == "" {
		return nil, fmt.Errorf("xs:element needs a name or a ref (line %d)", n.line)
	}
	q := xsdQName{"", name}
	form := xsdAttr(n, "form")
	if form == "qualified" || (form == "" && d.elemQualified) {
		q.space = d.targetNS
	}
	el := &xsdElement{name: q}
	if err := s.fillElement(el, n, d); err != nil {
		return nil, fmt.Errorf("element %s: %w", name, err)
	}
	return el, nil
}

func (s *XSDSchema) fillElement(el *xsdElement, n *xmlNode, d *xsdDoc) error {
	el.nillable = xsdBoolAttr(n, "nillable")
	el.abstract = xsdBoolAttr(n, "abstract")
	if t := xsdAttr(n, "type"); t != "" {
		q, err := xsdResolveQName(n, t)
		if err != nil {
			return err
		}
		st, ct, err := s.typeByName(q)
		if err != nil {
			return err
		}
		el.simple, el.complex = st, ct
	} else {
		for _, c := range xsdXSChildren(n) {
			switch c.local {
			case "simpleType":
				st, err := s.compileSimpleType(c, "")
				if err != nil {
					return err
				}
				el.simple = st
			case "complexType":
				el.complex = s.queueComplexType("", c, d, "element "+el.name.String())
			}
		}
		if el.simple == nil && el.complex == nil && el.substGroup != nil {
			// The type defaults to the head's type.
			head, err := s.elementByName(*el.substGroup)
			if err != nil {
				return err
			}
			el.simple, el.complex = head.simple, head.complex
		}
	}
	if f, ok := xsdHasAttr(n, "fixed"); ok {
		el.fixed = &f
	}
	if v, ok := xsdHasAttr(n, "default"); ok {
		if el.fixed != nil {
			return fmt.Errorf("default and fixed cannot be used together (line %d)", n.line)
		}
		el.defaultVal = &v
	}
	return nil
}
