package gocamel

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// This file implements XML Schema simple types: the built-in datatypes of
// XSD 1.0 Part 2 and user-defined restrictions, lists and unions with their
// constraining facets.

const xsdNamespaceURI = "http://www.w3.org/2001/XMLSchema"
const xsiNamespaceURI = "http://www.w3.org/2001/XMLSchema-instance"

type xsdValueKind int

const (
	kindString xsdValueKind = iota
	kindBoolean
	kindDecimal
	kindFloat
	kindDuration
	kindDateTime
	kindDate
	kindTime
	kindGregorian
	kindHexBinary
	kindBase64Binary
	kindAnyURI
	kindQName
)

type xsdWhitespace int

const (
	wsPreserve xsdWhitespace = iota
	wsReplace
	wsCollapse
)

type xsdBuiltin struct {
	name     string
	kind     xsdValueKind
	ws       xsdWhitespace
	pattern  *regexp.Regexp // lexical constraint, nil = none
	min, max *big.Int       // integer bounds
	integer  bool
	list     bool // NMTOKENS, IDREFS, ENTITIES
}

var (
	reXSDNCName   = `[\p{L}_][\p{L}\p{N}\p{Mn}\p{Mc}_.\-\x{B7}]*`
	reXSDDecimal  = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)
	reXSDInteger  = regexp.MustCompile(`^[+-]?\d+$`)
	reXSDFloat    = regexp.MustCompile(`^([+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?|[+-]?INF|NaN)$`)
	reXSDDuration = regexp.MustCompile(`^-?P(?:(\d+)Y)?(?:(\d+)M)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)
	reXSDTZ       = `(Z|[+-]\d{2}:\d{2})?`
	reXSDDateTime = regexp.MustCompile(`^-?\d{4,}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?` + reXSDTZ + `$`)
	reXSDDate     = regexp.MustCompile(`^-?\d{4,}-\d{2}-\d{2}` + reXSDTZ + `$`)
	reXSDTime     = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}(\.\d+)?` + reXSDTZ + `$`)
	reXSDNCNameRe = regexp.MustCompile(`^` + reXSDNCName + `$`)
	reXSDQName    = regexp.MustCompile(`^(` + reXSDNCName + `:)?` + reXSDNCName + `$`)
	reXSDName     = regexp.MustCompile(`^[\p{L}_:][\p{L}\p{N}\p{Mn}\p{Mc}_.:\-\x{B7}]*$`)
	reXSDNMTOKEN  = regexp.MustCompile(`^[\p{L}\p{N}\p{Mn}\p{Mc}_.:\-\x{B7}]+$`)
	reXSDLanguage = regexp.MustCompile(`^[a-zA-Z]{1,8}(-[a-zA-Z0-9]{1,8})*$`)
)

func xsdBigInt(s string) *big.Int {
	b, _ := new(big.Int).SetString(s, 10)
	return b
}

var xsdBuiltins = map[string]*xsdBuiltin{}

func init() {
	add := func(b *xsdBuiltin) { xsdBuiltins[b.name] = b }
	for _, n := range []string{"string", "anySimpleType"} {
		add(&xsdBuiltin{name: n, kind: kindString, ws: wsPreserve})
	}
	add(&xsdBuiltin{name: "normalizedString", kind: kindString, ws: wsReplace})
	add(&xsdBuiltin{name: "token", kind: kindString, ws: wsCollapse})
	add(&xsdBuiltin{name: "language", kind: kindString, ws: wsCollapse, pattern: reXSDLanguage})
	add(&xsdBuiltin{name: "Name", kind: kindString, ws: wsCollapse, pattern: reXSDName})
	for _, n := range []string{"NCName", "ID", "IDREF", "ENTITY"} {
		add(&xsdBuiltin{name: n, kind: kindString, ws: wsCollapse, pattern: reXSDNCNameRe})
	}
	add(&xsdBuiltin{name: "NMTOKEN", kind: kindString, ws: wsCollapse, pattern: reXSDNMTOKEN})
	add(&xsdBuiltin{name: "NMTOKENS", kind: kindString, ws: wsCollapse, pattern: reXSDNMTOKEN, list: true})
	for _, n := range []string{"IDREFS", "ENTITIES"} {
		add(&xsdBuiltin{name: n, kind: kindString, ws: wsCollapse, pattern: reXSDNCNameRe, list: true})
	}
	add(&xsdBuiltin{name: "anyURI", kind: kindAnyURI, ws: wsCollapse})
	for _, n := range []string{"QName", "NOTATION"} {
		add(&xsdBuiltin{name: n, kind: kindQName, ws: wsCollapse, pattern: reXSDQName})
	}
	add(&xsdBuiltin{name: "boolean", kind: kindBoolean, ws: wsCollapse, pattern: regexp.MustCompile(`^(true|false|1|0)$`)})
	add(&xsdBuiltin{name: "decimal", kind: kindDecimal, ws: wsCollapse, pattern: reXSDDecimal})
	for _, n := range []string{"float", "double"} {
		add(&xsdBuiltin{name: n, kind: kindFloat, ws: wsCollapse, pattern: reXSDFloat})
	}
	add(&xsdBuiltin{name: "duration", kind: kindDuration, ws: wsCollapse, pattern: reXSDDuration})
	add(&xsdBuiltin{name: "dateTime", kind: kindDateTime, ws: wsCollapse, pattern: reXSDDateTime})
	add(&xsdBuiltin{name: "date", kind: kindDate, ws: wsCollapse, pattern: reXSDDate})
	add(&xsdBuiltin{name: "time", kind: kindTime, ws: wsCollapse, pattern: reXSDTime})
	gregorian := map[string]string{
		"gYear":      `^-?\d{4,}` + reXSDTZ + `$`,
		"gYearMonth": `^-?\d{4,}-(0[1-9]|1[0-2])` + reXSDTZ + `$`,
		"gMonth":     `^--(0[1-9]|1[0-2])` + reXSDTZ + `$`,
		"gMonthDay":  `^--(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])` + reXSDTZ + `$`,
		"gDay":       `^---(0[1-9]|[12]\d|3[01])` + reXSDTZ + `$`,
	}
	for n, p := range gregorian {
		add(&xsdBuiltin{name: n, kind: kindGregorian, ws: wsCollapse, pattern: regexp.MustCompile(p)})
	}
	add(&xsdBuiltin{name: "hexBinary", kind: kindHexBinary, ws: wsCollapse})
	add(&xsdBuiltin{name: "base64Binary", kind: kindBase64Binary, ws: wsCollapse})

	integers := []struct {
		name     string
		min, max string
	}{
		{"integer", "", ""},
		{"nonPositiveInteger", "", "0"},
		{"negativeInteger", "", "-1"},
		{"nonNegativeInteger", "0", ""},
		{"positiveInteger", "1", ""},
		{"long", "-9223372036854775808", "9223372036854775807"},
		{"int", "-2147483648", "2147483647"},
		{"short", "-32768", "32767"},
		{"byte", "-128", "127"},
		{"unsignedLong", "0", "18446744073709551615"},
		{"unsignedInt", "0", "4294967295"},
		{"unsignedShort", "0", "65535"},
		{"unsignedByte", "0", "255"},
	}
	for _, it := range integers {
		b := &xsdBuiltin{name: it.name, kind: kindDecimal, ws: wsCollapse, pattern: reXSDInteger, integer: true}
		if it.min != "" {
			b.min = xsdBigInt(it.min)
		}
		if it.max != "" {
			b.max = xsdBigInt(it.max)
		}
		add(b)
	}
}

func (b *xsdBuiltin) check(v string) error {
	if b.list {
		items := strings.Fields(v)
		if len(items) == 0 {
			return fmt.Errorf("value must contain at least one item")
		}
		for _, it := range items {
			if !b.pattern.MatchString(it) {
				return fmt.Errorf("%q is not a valid xs:%s item", it, b.name)
			}
		}
		return nil
	}
	if b.pattern != nil && !b.pattern.MatchString(v) {
		return fmt.Errorf("%q is not a valid xs:%s value", v, b.name)
	}
	switch b.kind {
	case kindDecimal:
		if b.integer {
			n, ok := new(big.Int).SetString(strings.TrimPrefix(v, "+"), 10)
			if !ok {
				return fmt.Errorf("%q is not a valid xs:%s value", v, b.name)
			}
			if (b.min != nil && n.Cmp(b.min) < 0) || (b.max != nil && n.Cmp(b.max) > 0) {
				return fmt.Errorf("%q is out of range for xs:%s", v, b.name)
			}
		}
	case kindDuration:
		if v == "P" || v == "-P" || strings.HasSuffix(v, "T") {
			return fmt.Errorf("%q is not a valid xs:duration value", v)
		}
	case kindDateTime, kindDate, kindTime:
		if _, ok := xsdParseTime(b.kind, v); !ok {
			return fmt.Errorf("%q is not a valid xs:%s value", v, b.name)
		}
	case kindHexBinary:
		if _, err := hex.DecodeString(v); err != nil {
			return fmt.Errorf("%q is not a valid xs:hexBinary value", v)
		}
	case kindBase64Binary:
		if _, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(v, " ", "")); err != nil {
			return fmt.Errorf("%q is not a valid xs:base64Binary value", v)
		}
	case kindAnyURI:
		if strings.ContainsAny(v, " <>\"{}|\\^`") {
			return fmt.Errorf("%q is not a valid xs:anyURI value", v)
		}
	}
	return nil
}

// xsdParseTime parses date, dateTime and time values. Values without a
// timezone are interpreted as UTC, which is enough for facet comparisons.
func xsdParseTime(kind xsdValueKind, v string) (time.Time, bool) {
	if strings.HasPrefix(v, "-") {
		return time.Time{}, false // BC dates are not supported
	}
	tz := ""
	body := v
	switch {
	case strings.HasSuffix(v, "Z"):
		tz, body = "Z", strings.TrimSuffix(v, "Z")
	case len(v) > 6 && (v[len(v)-6] == '+' || v[len(v)-6] == '-') && v[len(v)-3] == ':':
		tz, body = v[len(v)-6:], v[:len(v)-6]
	}
	if tz == "" {
		tz = "Z"
	}
	var layout string
	switch kind {
	case kindDate:
		layout = "2006-01-02"
	case kindTime:
		layout = "15:04:05.999999999"
		body = "" + body
	default:
		layout = "2006-01-02T15:04:05.999999999"
	}
	// 24:00:00 is a valid end-of-day time in XSD 1.0.
	end := false
	if kind != kindDate {
		if strings.HasPrefix(body, "24:00:00") || strings.Contains(body, "T24:00:00") {
			body = strings.Replace(body, "24:00:00", "00:00:00", 1)
			end = true
		}
	}
	t, err := time.Parse(layout+"Z07:00", body+tz)
	if err != nil {
		return time.Time{}, false
	}
	if end {
		t = t.Add(24 * time.Hour)
	}
	return t, true
}

// ---------- simple types ----------

type xsdVariety int

const (
	varietyAtomic xsdVariety = iota
	varietyList
	varietyUnion
)

type xsdFacets struct {
	enumeration    []string
	patterns       []*regexp.Regexp
	patternSrc     []string
	length         *int
	minLength      *int
	maxLength      *int
	minInclusive   *string
	maxInclusive   *string
	minExclusive   *string
	maxExclusive   *string
	totalDigits    *int
	fractionDigits *int
	whitespace     *xsdWhitespace
}

type xsdSimpleType struct {
	name    string // for error messages
	builtin *xsdBuiltin
	base    *xsdSimpleType
	variety xsdVariety
	item    *xsdSimpleType   // list
	members []*xsdSimpleType // union
	facets  xsdFacets
}

func builtinSimpleType(name string) *xsdSimpleType {
	b, ok := xsdBuiltins[name]
	if !ok {
		return nil
	}
	return &xsdSimpleType{name: "xs:" + name, builtin: b}
}

// primitive returns the built-in type at the root of an atomic derivation.
func (st *xsdSimpleType) primitive() *xsdBuiltin {
	for t := st; t != nil; t = t.base {
		if t.builtin != nil {
			return t.builtin
		}
		if t.variety != varietyAtomic {
			return nil
		}
	}
	return nil
}

func (st *xsdSimpleType) effectiveVariety() xsdVariety {
	for t := st; t != nil; t = t.base {
		if t.builtin != nil {
			if t.builtin.list {
				return varietyList
			}
			return varietyAtomic
		}
		if t.variety != varietyAtomic || t.base == nil {
			return t.variety
		}
	}
	return varietyAtomic
}

func (st *xsdSimpleType) whitespace() xsdWhitespace {
	for t := st; t != nil; t = t.base {
		if t.facets.whitespace != nil {
			return *t.facets.whitespace
		}
		if t.builtin != nil {
			return t.builtin.ws
		}
		switch t.variety {
		case varietyList:
			return wsCollapse
		case varietyUnion:
			return wsPreserve
		}
	}
	return wsPreserve
}

func xsdNormalize(v string, ws xsdWhitespace) string {
	switch ws {
	case wsReplace:
		return strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return ' '
			}
			return r
		}, v)
	case wsCollapse:
		return strings.Join(strings.Fields(v), " ")
	}
	return v
}

// validate checks a raw lexical value against the type.
func (st *xsdSimpleType) validate(raw string) error {
	return st.validateNormalized(xsdNormalize(raw, st.whitespace()))
}

func (st *xsdSimpleType) validateNormalized(v string) error {
	switch {
	case st.builtin != nil:
		if err := st.builtin.check(v); err != nil {
			return err
		}
	case st.variety == varietyList:
		for _, item := range strings.Fields(v) {
			if err := st.item.validate(item); err != nil {
				return fmt.Errorf("list item: %w", err)
			}
		}
	case st.variety == varietyUnion:
		var firstErr error
		ok := false
		for _, m := range st.members {
			if err := m.validate(v); err == nil {
				ok = true
				break
			} else if firstErr == nil {
				firstErr = err
			}
		}
		if !ok {
			return fmt.Errorf("%q does not match any member type of %s", v, st.displayName())
		}
	case st.base != nil:
		if err := st.base.validateNormalized(v); err != nil {
			return err
		}
	}
	return st.checkFacets(v)
}

func (st *xsdSimpleType) displayName() string {
	if st.name != "" {
		return st.name
	}
	return "anonymous simple type"
}

func (st *xsdSimpleType) valueLength(v string) int {
	if st.effectiveVariety() == varietyList {
		return len(strings.Fields(v))
	}
	if p := st.primitive(); p != nil {
		switch p.kind {
		case kindHexBinary:
			return len(v) / 2
		case kindBase64Binary:
			b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(v, " ", ""))
			if err == nil {
				return len(b)
			}
		}
	}
	return utf8.RuneCountInString(v)
}

func (st *xsdSimpleType) checkFacets(v string) error {
	f := &st.facets
	if len(f.enumeration) > 0 {
		found := false
		for _, e := range f.enumeration {
			if st.valuesEqual(v, e) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("value %q is not in the enumeration %v", v, f.enumeration)
		}
	}
	if len(f.patterns) > 0 {
		matched := false
		for _, re := range f.patterns {
			if re.MatchString(v) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("value %q does not match pattern %q", v, strings.Join(f.patternSrc, "|"))
		}
	}
	if f.length != nil || f.minLength != nil || f.maxLength != nil {
		n := st.valueLength(v)
		if f.length != nil && n != *f.length {
			return fmt.Errorf("value %q has length %d, expected %d", v, n, *f.length)
		}
		if f.minLength != nil && n < *f.minLength {
			return fmt.Errorf("value %q has length %d, minimum is %d", v, n, *f.minLength)
		}
		if f.maxLength != nil && n > *f.maxLength {
			return fmt.Errorf("value %q has length %d, maximum is %d", v, n, *f.maxLength)
		}
	}
	bounds := []struct {
		limit *string
		name  string
		ok    func(int) bool
	}{
		{f.minInclusive, "minInclusive", func(c int) bool { return c >= 0 }},
		{f.maxInclusive, "maxInclusive", func(c int) bool { return c <= 0 }},
		{f.minExclusive, "minExclusive", func(c int) bool { return c > 0 }},
		{f.maxExclusive, "maxExclusive", func(c int) bool { return c < 0 }},
	}
	for _, b := range bounds {
		if b.limit == nil {
			continue
		}
		c, ok := st.compareValues(v, *b.limit)
		if !ok {
			return fmt.Errorf("value %q cannot be compared with %s %q", v, b.name, *b.limit)
		}
		if !b.ok(c) {
			return fmt.Errorf("value %q violates %s %q", v, b.name, *b.limit)
		}
	}
	if f.totalDigits != nil || f.fractionDigits != nil {
		total, frac := xsdDigits(v)
		if f.totalDigits != nil && total > *f.totalDigits {
			return fmt.Errorf("value %q has %d digits, totalDigits is %d", v, total, *f.totalDigits)
		}
		if f.fractionDigits != nil && frac > *f.fractionDigits {
			return fmt.Errorf("value %q has %d fraction digits, fractionDigits is %d", v, frac, *f.fractionDigits)
		}
	}
	return nil
}

// xsdDigits counts significant total and fraction digits of a decimal.
func xsdDigits(v string) (int, int) {
	v = strings.TrimLeft(v, "+-")
	intPart, fracPart, _ := strings.Cut(v, ".")
	intPart = strings.TrimLeft(intPart, "0")
	fracPart = strings.TrimRight(fracPart, "0")
	total := len(intPart) + len(fracPart)
	if total == 0 {
		total = 1
	}
	return total, len(fracPart)
}

func (st *xsdSimpleType) valuesEqual(a, b string) bool {
	if st.effectiveVariety() == varietyAtomic {
		if c, ok := st.compareValues(a, b); ok {
			return c == 0
		}
	}
	return a == b
}

// compareValues orders two values of the type's primitive value space.
func (st *xsdSimpleType) compareValues(a, b string) (int, bool) {
	p := st.primitive()
	if p == nil {
		return 0, false
	}
	switch p.kind {
	case kindDecimal:
		ra, ok1 := new(big.Rat).SetString(strings.TrimPrefix(a, "+"))
		rb, ok2 := new(big.Rat).SetString(strings.TrimPrefix(b, "+"))
		if !ok1 || !ok2 {
			return 0, false
		}
		return ra.Cmp(rb), true
	case kindFloat:
		fa, ok1 := xsdParseFloat(a)
		fb, ok2 := xsdParseFloat(b)
		if !ok1 || !ok2 || math.IsNaN(fa) || math.IsNaN(fb) {
			return 0, false
		}
		switch {
		case fa < fb:
			return -1, true
		case fa > fb:
			return 1, true
		}
		return 0, true
	case kindDateTime, kindDate, kindTime:
		ta, ok1 := xsdParseTime(p.kind, a)
		tb, ok2 := xsdParseTime(p.kind, b)
		if !ok1 || !ok2 {
			return 0, false
		}
		return ta.Compare(tb), true
	case kindBoolean:
		return strings.Compare(xsdCanonicalBool(a), xsdCanonicalBool(b)), true
	}
	return 0, false
}

func xsdCanonicalBool(v string) string {
	if v == "1" || v == "true" {
		return "true"
	}
	return "false"
}

func xsdParseFloat(v string) (float64, bool) {
	switch v {
	case "INF", "+INF":
		return math.Inf(1), true
	case "-INF":
		return math.Inf(-1), true
	case "NaN":
		return math.NaN(), true
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil && !strings.Contains(err.Error(), "range") {
		return 0, false
	}
	return f, true
}

// ---------- XSD regular expressions ----------

const (
	xsdNameStartClass = `_:A-Za-z\x{C0}-\x{D6}\x{D8}-\x{F6}\x{F8}-\x{2FF}\x{370}-\x{37D}\x{37F}-\x{1FFF}\x{200C}-\x{200D}\x{2070}-\x{218F}\x{2C00}-\x{2FEF}\x{3001}-\x{D7FF}\x{F900}-\x{FDCF}\x{FDF0}-\x{FFFD}`
	xsdNameCharClass  = xsdNameStartClass + `\-.0-9\x{B7}\x{300}-\x{36F}\x{203F}-\x{2040}`
)

// compileXSDPattern translates an XSD regular expression (always anchored,
// no ^/$ metacharacters, \i \c name escapes) into a Go regexp.
func compileXSDPattern(p string) (*regexp.Regexp, error) {
	var sb strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p):
			n := p[i+1]
			i++
			switch n {
			case 'i', 'c':
				cls := xsdNameStartClass
				if n == 'c' {
					cls = xsdNameCharClass
				}
				if inClass {
					sb.WriteString(cls)
				} else {
					sb.WriteString("[" + cls + "]")
				}
			case 'I', 'C':
				if inClass {
					return nil, fmt.Errorf("\\%c inside a character class is not supported", n)
				}
				cls := xsdNameStartClass
				if n == 'C' {
					cls = xsdNameCharClass
				}
				sb.WriteString("[^" + cls + "]")
			default:
				sb.WriteByte('\\')
				sb.WriteByte(n)
			}
		case inClass:
			if c == '-' && i+1 < len(p) && p[i+1] == '[' {
				return nil, fmt.Errorf("character class subtraction is not supported")
			}
			if c == '[' {
				sb.WriteString(`\[`)
				continue
			}
			if c == ']' {
				inClass = false
			}
			sb.WriteByte(c)
		case c == '[':
			inClass = true
			sb.WriteByte(c)
			if i+1 < len(p) && p[i+1] == '^' {
				sb.WriteByte('^')
				i++
			}
		case c == '^' || c == '$':
			sb.WriteByte('\\')
			sb.WriteByte(c)
		default:
			sb.WriteByte(c)
		}
	}
	re, err := regexp.Compile(`^(?:` + sb.String() + `)$`)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern %q: %w", p, err)
	}
	return re, nil
}
