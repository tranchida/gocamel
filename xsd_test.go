package gocamel

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustXSD(t *testing.T, schema string) *XSDSchema {
	t.Helper()
	s, err := ParseXSDSchema([]byte(schema))
	require.NoError(t, err)
	return s
}

func xsdWrap(body string) string {
	return `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema">` + body + `</xs:schema>`
}

func assertXSDInvalid(t *testing.T, s *XSDSchema, doc, contains string) {
	t.Helper()
	err := s.Validate(doc)
	require.Error(t, err, doc)
	assert.True(t, errors.Is(err, ErrSchemaValidation), "%v", err)
	assert.True(t, errors.Is(err, ErrValidationFailed), "%v", err)
	if contains != "" {
		assert.Contains(t, err.Error(), contains)
	}
}

func TestXSDBuiltinTypes(t *testing.T) {
	cases := []struct {
		typ     string
		valid   []string
		invalid []string
	}{
		{"xs:int", []string{"0", "-2147483648", " 42 ", "+7"}, []string{"2147483648", "1.0", "abc", ""}},
		{"xs:positiveInteger", []string{"1", "99999999999999999999"}, []string{"0", "-1"}},
		{"xs:unsignedByte", []string{"0", "255"}, []string{"256", "-1"}},
		{"xs:decimal", []string{"1", "-1.50", ".5", "+3."}, []string{"1e3", "abc", "."}},
		{"xs:double", []string{"1e3", "-INF", "NaN", "1.5E-7"}, []string{"inf", "1e"}},
		{"xs:boolean", []string{"true", "false", "1", "0"}, []string{"yes", "TRUE"}},
		{"xs:date", []string{"2026-12-20", "2026-12-20Z", "2026-12-20+01:00"}, []string{"2026-13-01", "20-12-2026", "2026-02-30"}},
		{"xs:dateTime", []string{"2026-12-20T10:15:30", "2026-12-20T10:15:30.123Z", "2026-12-20T24:00:00"}, []string{"2026-12-20", "2026-12-20T25:00:00"}},
		{"xs:time", []string{"10:15:30", "23:59:59.5+02:00"}, []string{"10:15", "1015"}},
		{"xs:duration", []string{"P1Y2M3DT4H5M6.5S", "-P10D", "PT1H"}, []string{"P", "PT", "1Y"}},
		{"xs:gYear", []string{"2026", "2026Z"}, []string{"26"}},
		{"xs:hexBinary", []string{"0FB7", ""}, []string{"0FB", "XYZ0"}},
		{"xs:base64Binary", []string{"aGVsbG8=", ""}, []string{"a===="}},
		{"xs:NCName", []string{"order", "_x-1.y"}, []string{"1abc", "a:b"}},
		{"xs:QName", []string{"a:b", "b"}, []string{"a:b:c"}},
		{"xs:language", []string{"en", "en-GB", "fr-CH"}, []string{"toolongtag", "e n"}},
		{"xs:NMTOKENS", []string{"a b c"}, []string{" "}},
		{"xs:anyURI", []string{"https://example.com/a?b=c", "urn:x"}, []string{"a b"}},
		{"xs:token", []string{"  a   b  "}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			s := mustXSD(t, xsdWrap(`<xs:element name="v" type="`+tc.typ+`"/>`))
			for _, v := range tc.valid {
				assert.NoError(t, s.Validate("<v>"+v+"</v>"), "%s %q", tc.typ, v)
			}
			for _, v := range tc.invalid {
				assert.Error(t, s.Validate("<v>"+v+"</v>"), "%s %q", tc.typ, v)
			}
		})
	}
}

func TestXSDFacets(t *testing.T) {
	s := mustXSD(t, xsdWrap(`
  <xs:element name="root">
    <xs:complexType>
      <xs:sequence>
        <xs:element name="code" minOccurs="0">
          <xs:simpleType>
            <xs:restriction base="xs:string">
              <xs:pattern value="[A-Z]{2}\d{2}"/>
              <xs:pattern value="X+"/>
            </xs:restriction>
          </xs:simpleType>
        </xs:element>
        <xs:element name="qty" type="Qty" minOccurs="0"/>
        <xs:element name="price" minOccurs="0">
          <xs:simpleType>
            <xs:restriction base="xs:decimal">
              <xs:totalDigits value="5"/>
              <xs:fractionDigits value="2"/>
              <xs:minExclusive value="0"/>
            </xs:restriction>
          </xs:simpleType>
        </xs:element>
        <xs:element name="name" minOccurs="0">
          <xs:simpleType>
            <xs:restriction base="xs:string">
              <xs:minLength value="2"/>
              <xs:maxLength value="5"/>
            </xs:restriction>
          </xs:simpleType>
        </xs:element>
        <xs:element name="tags" minOccurs="0">
          <xs:simpleType>
            <xs:restriction>
              <xs:simpleType><xs:list itemType="xs:int"/></xs:simpleType>
              <xs:length value="3"/>
            </xs:restriction>
          </xs:simpleType>
        </xs:element>
        <xs:element name="size" minOccurs="0">
          <xs:simpleType>
            <xs:union memberTypes="Qty">
              <xs:simpleType>
                <xs:restriction base="xs:string"><xs:enumeration value="auto"/></xs:restriction>
              </xs:simpleType>
            </xs:union>
          </xs:simpleType>
        </xs:element>
        <xs:element name="day" minOccurs="0">
          <xs:simpleType>
            <xs:restriction base="xs:date">
              <xs:minInclusive value="2026-01-01"/>
              <xs:maxExclusive value="2027-01-01"/>
            </xs:restriction>
          </xs:simpleType>
        </xs:element>
        <xs:element name="id" minOccurs="0">
          <xs:simpleType><xs:restriction base="xs:string"><xs:pattern value="\i\c*"/></xs:restriction></xs:simpleType>
        </xs:element>
        <xs:element name="lit" minOccurs="0">
          <xs:simpleType><xs:restriction base="xs:string"><xs:pattern value="^a$"/></xs:restriction></xs:simpleType>
        </xs:element>
      </xs:sequence>
    </xs:complexType>
  </xs:element>
  <xs:simpleType name="Qty">
    <xs:restriction base="xs:int">
      <xs:minInclusive value="1"/>
      <xs:maxInclusive value="10"/>
      <xs:enumeration value="1"/>
      <xs:enumeration value="5"/>
      <xs:enumeration value="10"/>
    </xs:restriction>
  </xs:simpleType>`))

	valid := []string{
		"<code>AB12</code>", "<code>XXX</code>",
		"<qty>5</qty>", "<qty> 05 </qty>",
		"<price>123.45</price>", "<price>0.5</price>",
		"<name>ab</name>", "<name>héllo</name>",
		"<tags>1 2  3</tags>",
		"<size>10</size>", "<size>auto</size>",
		"<day>2026-06-30</day>",
		"<id>_a-b.c</id>",
		"<lit>^a$</lit>",
	}
	for _, v := range valid {
		assert.NoError(t, s.Validate("<root>"+v+"</root>"), v)
	}
	invalid := map[string]string{
		"<code>ab12</code>":        "does not match pattern",
		"<qty>3</qty>":             "enumeration",
		"<qty>11</qty>":            "",
		"<price>12345.6</price>":   "totalDigits",
		"<price>1.234</price>":     "",
		"<price>0</price>":         "minExclusive",
		"<name>a</name>":           "minimum",
		"<name>abcdef</name>":      "maximum",
		"<tags>1 2</tags>":         "length",
		"<tags>1 x 3</tags>":       "list item",
		"<size>manual</size>":      "member type",
		"<day>2027-01-01</day>":    "maxExclusive",
		"<id>1a</id>":              "pattern",
		"<lit>a</lit>":             "pattern",
		"<code><b>AB12</b></code>": "child element",
	}
	for doc, msg := range invalid {
		assertXSDInvalid(t, s, "<root>"+doc+"</root>", msg)
	}
}

func TestXSDContentModels(t *testing.T) {
	s := mustXSD(t, xsdWrap(`
  <xs:element name="seq">
    <xs:complexType>
      <xs:sequence>
        <xs:element name="a" type="xs:string"/>
        <xs:choice minOccurs="0" maxOccurs="unbounded">
          <xs:element name="b" type="xs:string"/>
          <xs:element name="c" type="xs:string"/>
        </xs:choice>
        <xs:element name="d" type="xs:string" minOccurs="2" maxOccurs="3"/>
      </xs:sequence>
    </xs:complexType>
  </xs:element>
  <xs:element name="all">
    <xs:complexType>
      <xs:all>
        <xs:element name="x" type="xs:int"/>
        <xs:element name="y" type="xs:int" minOccurs="0"/>
      </xs:all>
    </xs:complexType>
  </xs:element>
  <xs:element name="empty"><xs:complexType/></xs:element>
  <xs:element name="mixed">
    <xs:complexType mixed="true">
      <xs:sequence><xs:element name="b" type="xs:string" minOccurs="0" maxOccurs="unbounded"/></xs:sequence>
    </xs:complexType>
  </xs:element>
  <xs:element name="grp">
    <xs:complexType>
      <xs:sequence>
        <xs:group ref="pair" maxOccurs="2"/>
      </xs:sequence>
      <xs:attributeGroup ref="common"/>
    </xs:complexType>
  </xs:element>
  <xs:group name="pair">
    <xs:sequence>
      <xs:element name="k" type="xs:string"/>
      <xs:element name="v" type="xs:string"/>
    </xs:sequence>
  </xs:group>
  <xs:attributeGroup name="common">
    <xs:attribute name="version" type="xs:int" use="required" fixed="2"/>
  </xs:attributeGroup>
  <xs:element name="tree" type="Node"/>
  <xs:complexType name="Node">
    <xs:sequence>
      <xs:element name="node" type="Node" minOccurs="0" maxOccurs="unbounded"/>
    </xs:sequence>
    <xs:attribute name="name" type="xs:string"/>
  </xs:complexType>
  <xs:element name="nil" nillable="true" type="xs:int"/>
  <xs:element name="fix" type="xs:decimal" fixed="1.5"/>`))

	valid := []string{
		"<seq><a/><d/><d/></seq>",
		"<seq><a/><b/><c/><b/><d/><d/><d/></seq>",
		"<seq>\n  <a>x</a>\n  <d/>\n  <d/>\n</seq>",
		"<all><y>1</y><x>2</x></all>",
		"<all><x>2</x></all>",
		"<empty/>",
		"<mixed>hello <b>bold</b> world</mixed>",
		`<grp version="2"><k/><v/><k/><v/></grp>`,
		`<tree><node name="a"><node><node/></node></node><node/></tree>`,
		`<nil xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:nil="true"/>`,
		"<fix>1.50</fix>",
		"<fix></fix>",
	}
	for _, v := range valid {
		assert.NoError(t, s.Validate(v), v)
	}

	invalid := map[string]string{
		"<seq><d/><d/></seq>":                       "unexpected element <d>; expected <a>",
		"<seq><a/><d/></seq>":                       "content is incomplete; expected <d>",
		"<seq><a/><d/><d/><d/><d/></seq>":           "unexpected element <d>",
		"<seq><a/><e/><d/><d/></seq>":               "unexpected element <e>",
		"<seq><a/>text<d/><d/></seq>":               "text content is not allowed",
		"<all><y>1</y></all>":                       "expected <x>",
		"<all><x>1</x><x>2</x></all>":               "unexpected element <x>",
		"<all><x>a</x></all>":                       "xs:int",
		"<empty><a/></empty>":                       "must be empty",
		`<grp version="2"><k/><v/><k/></grp>`:       "expected <v>",
		`<grp><k/><v/></grp>`:                       "missing required attribute version",
		`<grp version="3"><k/><v/></grp>`:           "fixed value",
		`<grp version="2" other="1"><k/><v/></grp>`: "attribute other is not allowed",
		`<tree><node><leaf/></node></tree>`:         "unexpected element <leaf>",
		"<nil/>":                                    "xs:int",
		`<nil xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:nil="true">1</nil>`: "must be empty",
		"<fix>2</fix>": "fixed value",
		"<unknown/>":   "no global element declaration",
		"<seq><a/>":    "unclosed element",
	}
	for doc, msg := range invalid {
		assertXSDInvalid(t, s, doc, msg)
	}
}

func TestXSDDerivationAndWildcards(t *testing.T) {
	s := mustXSD(t, `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"
	  xmlns:t="urn:t" targetNamespace="urn:t" elementFormDefault="qualified">
  <xs:complexType name="Base">
    <xs:sequence><xs:element name="id" type="xs:int"/></xs:sequence>
    <xs:attribute name="kind" type="xs:string"/>
    <xs:attribute name="legacy" type="xs:string"/>
  </xs:complexType>
  <xs:complexType name="Ext">
    <xs:complexContent>
      <xs:extension base="t:Base">
        <xs:sequence><xs:element name="label" type="xs:string"/></xs:sequence>
        <xs:attribute name="extra" type="xs:boolean"/>
      </xs:extension>
    </xs:complexContent>
  </xs:complexType>
  <xs:complexType name="Restricted">
    <xs:complexContent>
      <xs:restriction base="t:Base">
        <xs:sequence><xs:element name="id" type="xs:int"/></xs:sequence>
        <xs:attribute name="legacy" use="prohibited"/>
      </xs:restriction>
    </xs:complexContent>
  </xs:complexType>
  <xs:complexType name="Price">
    <xs:simpleContent>
      <xs:extension base="xs:decimal">
        <xs:attribute name="currency" type="xs:string" use="required"/>
      </xs:extension>
    </xs:simpleContent>
  </xs:complexType>
  <xs:complexType name="SmallPrice">
    <xs:simpleContent>
      <xs:restriction base="t:Price">
        <xs:maxInclusive value="100"/>
      </xs:restriction>
    </xs:simpleContent>
  </xs:complexType>
  <xs:element name="ext" type="t:Ext"/>
  <xs:element name="res" type="t:Restricted"/>
  <xs:element name="price" type="t:SmallPrice"/>
  <xs:element name="envelope">
    <xs:complexType>
      <xs:sequence>
        <xs:element name="header" minOccurs="0">
          <xs:complexType>
            <xs:sequence><xs:any namespace="##other" processContents="lax" maxOccurs="unbounded"/></xs:sequence>
            <xs:anyAttribute namespace="##any" processContents="skip"/>
          </xs:complexType>
        </xs:element>
        <xs:element name="body">
          <xs:complexType>
            <xs:sequence><xs:any namespace="##targetNamespace" processContents="strict"/></xs:sequence>
          </xs:complexType>
        </xs:element>
      </xs:sequence>
    </xs:complexType>
  </xs:element>
  <xs:element name="shape" abstract="true" type="xs:string"/>
  <xs:element name="circle" substitutionGroup="t:shape"/>
  <xs:element name="square" substitutionGroup="t:shape" type="xs:string"/>
  <xs:element name="drawing">
    <xs:complexType><xs:sequence><xs:element ref="t:shape" maxOccurs="unbounded"/></xs:sequence></xs:complexType>
  </xs:element>
</xs:schema>`)

	ns := ` xmlns="urn:t"`
	valid := []string{
		`<ext` + ns + ` kind="a" extra="true"><id>1</id><label>x</label></ext>`,
		`<res` + ns + ` kind="a"><id>1</id></res>`,
		`<price` + ns + ` currency="CHF">99.90</price>`,
		`<envelope` + ns + `><header a="1" xmlns:o="urn:other"><o:trace>x</o:trace></header><body><price currency="EUR">1</price></body></envelope>`,
		`<drawing` + ns + `><circle>c</circle><square>s</square></drawing>`,
	}
	for _, v := range valid {
		assert.NoError(t, s.Validate(v), v)
	}
	invalid := map[string]string{
		`<ext` + ns + `><id>1</id></ext>`:                 "expected <label>",
		`<ext` + ns + `><label>x</label><id>1</id></ext>`: "unexpected element <label>",
		`<res` + ns + ` legacy="x"><id>1</id></res>`:      "attribute legacy is not allowed",
		`<price` + ns + ` currency="CHF">100.01</price>`:  "maxInclusive",
		`<price` + ns + `>1</price>`:                      "missing required attribute currency",
		`<envelope` + ns + `><header><trace/></header><body><price currency="EUR">1</price></body></envelope>`: "unexpected element <trace>",
		`<envelope` + ns + `><body><unknown/></body></envelope>`:                                               "no global element declaration",
		`<drawing` + ns + `><shape>s</shape></drawing>`:                                                        "unexpected element <shape>",
		`<ext><id>1</id><label>x</label></ext>`:                                                                "no global element declaration",
	}
	for doc, msg := range invalid {
		assertXSDInvalid(t, s, doc, msg)
	}
}

func TestXSDSchemaErrors(t *testing.T) {
	bad := map[string]string{
		`<root/>`: "xs:schema",
		xsdWrap(`<xs:element name="a" type="Missing"/>`): "unknown type",
		xsdWrap(`<xs:element name="a" type="p:T"/>`):     "undeclared namespace prefix",
		xsdWrap(`<xs:element name="a"><xs:complexType><xs:sequence><xs:element ref="b"/></xs:sequence></xs:complexType></xs:element>`):           "unknown element",
		xsdWrap(`<xs:simpleType name="s"><xs:restriction base="xs:string"><xs:pattern value="[a-z-[aeiou]]"/></xs:restriction></xs:simpleType>`): "subtraction",
		xsdWrap(`<xs:simpleType name="s"><xs:restriction base="xs:int"><xs:minInclusive value="abc"/></xs:restriction></xs:simpleType>`):         "minInclusive",
		xsdWrap(`<xs:simpleType name="s"><xs:restriction base="xs:string"><xs:maxInclusive value="z"/></xs:restriction></xs:simpleType>`):        "not applicable",
		xsdWrap(`<xs:element name="a"/><xs:element name="a"/>`):                                                                                  "duplicate",
		xsdWrap(`<xs:include schemaLocation="other.xsd"/>`):                                                                                      "LoadXSDSchema",
		xsdWrap(`<xs:group name="g"><xs:sequence><xs:group ref="g"/></xs:sequence></xs:group>`):                                                  "circular",
		xsdWrap(`<xs:complexType name="A"><xs:complexContent><xs:extension base="A"/></xs:complexContent></xs:complexType>`):                     "circular",
	}
	for schema, msg := range bad {
		_, err := ParseXSDSchema([]byte(schema))
		require.Error(t, err, schema)
		if msg != "" {
			assert.Contains(t, err.Error(), msg, schema)
		}
	}
}

const xsdValidOrder = `<order xmlns="urn:gocamel:orders" id="42" priority="high">
  <customer>Alice</customer>
  <email>alice@example.com</email>
  <item sku="ABC-1234" qty="2">Book</item>
  <item sku="XYZ-0001" qty="1">Pen</item>
  <total>12.50</total>
</order>`

func TestXSDLoadFromFiles(t *testing.T) {
	s, err := LoadXSDSchema("testdata/xsd/order.xsd")
	require.NoError(t, err)
	require.NoError(t, s.Validate(xsdValidOrder))

	invalid := strings.NewReplacer(`priority="high"`, `priority="urgent"`, `ABC-1234`, `abc-1`, `12.50`, `-1`).Replace(xsdValidOrder)
	err = s.Validate(invalid)
	var verr *XSDValidationError
	require.ErrorAs(t, err, &verr)
	assert.Len(t, verr.Issues, 3)
	assert.Equal(t, 1, verr.Issues[0].Line)
	assert.Equal(t, "/order/@priority", verr.Issues[0].Path)
	assert.Equal(t, 4, verr.Issues[1].Line)
	assert.Contains(t, verr.Error(), "and 2 more")

	_, err = LoadXSDSchema("testdata/xsd/evil.xsd")
	assert.Error(t, err)
	_, err = LoadXSDSchema("testdata/xsd/missing.xsd")
	assert.Error(t, err)
}

func TestXSDLoadFromFS(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/xsd/" + name)
		require.NoError(t, err)
		return b
	}
	fsys := fstest.MapFS{
		"schemas/order.xsd":        {Data: read("order.xsd")},
		"schemas/order-items.xsd":  {Data: read("order-items.xsd")},
		"schemas/common/types.xsd": {Data: read("common/types.xsd")},
		"schemas/evil.xsd":         {Data: []byte(xsdWrap(`<xs:include schemaLocation="../../secret.xsd"/>`))},
	}
	s, err := LoadXSDSchemaFS(fsys, "schemas/order.xsd")
	require.NoError(t, err)
	assert.NoError(t, s.Validate([]byte(xsdValidOrder)))
	assert.NoError(t, s.Validate(strings.NewReader(xsdValidOrder)))

	_, err = LoadXSDSchemaFS(fsys, "schemas/evil.xsd")
	assert.Error(t, err)
}

func TestXSDConcurrentValidation(t *testing.T) {
	s, err := LoadXSDSchema("testdata/xsd/order.xsd")
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			doc := xsdValidOrder
			if i%2 == 1 {
				doc = strings.Replace(doc, "<customer>Alice</customer>", "", 1)
			}
			err := s.Validate(doc)
			if i%2 == 1 {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestXSDRouteIntegration(t *testing.T) {
	ctx := NewCamelContext()

	var mu sync.Mutex
	var valid []string
	_, err := ctx.CreateRouteBuilder().
		From("direct:dsl").
		ValidateXSD("testdata/xsd/order.xsd").
		ProcessFunc(func(ex *Exchange) error {
			b, _ := ex.GetIn().GetBody().([]byte)
			mu.Lock()
			valid = append(valid, string(b))
			mu.Unlock()
			return nil
		}).
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:component").
		To("validator:testdata/xsd/order.xsd").
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:header").
		To("validator:testdata/xsd/order.xsd?headerName=Payload").
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	send := func(uri string, body any, headers map[string]any) error {
		ex := NewExchange(context.Background())
		ex.GetIn().SetBody(body)
		for k, v := range headers {
			ex.GetIn().SetHeader(k, v)
		}
		ep, err := ctx.CreateEndpoint(uri)
		require.NoError(t, err)
		prod, err := ep.CreateProducer()
		require.NoError(t, err)
		require.NoError(t, prod.Start(context.Background()))
		defer func() { _ = prod.Stop() }()
		return prod.Send(ex)
	}

	invalid := strings.Replace(xsdValidOrder, `id="42"`, `id="0"`, 1)

	assert.NoError(t, send("direct:dsl", strings.NewReader(xsdValidOrder), nil))
	assert.Equal(t, []string{xsdValidOrder}, valid, "stream body is cached for later processors")
	err = send("direct:dsl", invalid, nil)
	assert.ErrorIs(t, err, ErrSchemaValidation)

	assert.NoError(t, send("direct:component", xsdValidOrder, nil))
	assert.ErrorIs(t, send("direct:component", invalid, nil), ErrValidationFailed)
	assert.ErrorIs(t, send("direct:component", nil, nil), ErrSchemaValidation)

	assert.NoError(t, send("direct:header", "ignored", map[string]any{"Payload": xsdValidOrder}))
	assert.ErrorIs(t, send("direct:header", xsdValidOrder, nil), ErrSchemaValidation)

	// Build-time errors.
	_, err = ctx.CreateRouteBuilder().From("direct:bad1").ValidateXSD("testdata/xsd/missing.xsd").Build()
	assert.Error(t, err)
	_, err = ctx.CreateRouteBuilder().From("direct:bad2").ValidateXSDSchema(nil).Build()
	assert.Error(t, err)
	_, err = ctx.CreateEndpoint("validator:testdata/xsd/evil.xsd")
	assert.Error(t, err)
	_, err = ctx.CreateEndpoint("validator:")
	assert.Error(t, err)
}

func TestXSDValidatorComponentFS(t *testing.T) {
	fsys := fstest.MapFS{"s.xsd": {Data: []byte(xsdWrap(`<xs:element name="a" type="xs:int"/>`))}}
	ep, err := NewValidatorComponentFS(fsys).CreateEndpoint("validator:s.xsd")
	require.NoError(t, err)
	prod, err := ep.CreateProducer()
	require.NoError(t, err)
	ex := NewExchange(context.Background())
	ex.GetIn().SetBody("<a>1</a>")
	assert.NoError(t, prod.Send(ex))
	ex.GetIn().SetBody("<a>x</a>")
	assert.Error(t, prod.Send(ex))
	_, err = ep.CreateConsumer(nil)
	assert.Error(t, err)
}

func TestXSDRecursiveTypes(t *testing.T) {
	schemas := map[string]struct{ body, valid, invalid string }{
		"base refers to a type derived from it": {
			body: `<xs:element name="root" type="Base"/>
<xs:complexType name="Base"><xs:sequence><xs:element name="child" type="Derived" minOccurs="0"/></xs:sequence></xs:complexType>
<xs:complexType name="Derived"><xs:complexContent><xs:extension base="Base"><xs:sequence><xs:element name="x" type="xs:string"/></xs:sequence></xs:extension></xs:complexContent></xs:complexType>`,
			valid:   `<root><child><child><x>1</x></child><x>2</x></child></root>`,
			invalid: `<root><child><child/></child></root>`,
		},
		"inline type derived from the enclosing type": {
			body: `<xs:element name="root" type="Base"/>
<xs:complexType name="Base"><xs:sequence><xs:element name="child" minOccurs="0"><xs:complexType><xs:complexContent><xs:extension base="Base"><xs:attribute name="id" use="required"/></xs:extension></xs:complexContent></xs:complexType></xs:element></xs:sequence></xs:complexType>`,
			valid:   `<root><child id="1"><child id="2"/></child></root>`,
			invalid: `<root><child id="1"><child/></child></root>`,
		},
		"group recursive through elements": {
			body: `<xs:element name="root" type="T1"/>
<xs:group name="G"><xs:choice><xs:element name="a" type="T1"/><xs:element name="b" type="T2"/><xs:element name="c"><xs:complexType><xs:group ref="G"/></xs:complexType></xs:element></xs:choice></xs:group>
<xs:complexType name="T1"><xs:group ref="G" minOccurs="0" maxOccurs="unbounded"/></xs:complexType>
<xs:complexType name="T2"><xs:group ref="G" minOccurs="0"/></xs:complexType>`,
			valid:   `<root><a><b/><c><a/></c></a><b><a/></b></root>`,
			invalid: `<root><b><a/><a/></b></root>`,
		},
	}
	for name, tc := range schemas {
		t.Run(name, func(t *testing.T) {
			// The compilation order follows the random order of map iteration.
			for range 100 {
				mustXSD(t, xsdWrap(tc.body))
			}
			s := mustXSD(t, xsdWrap(tc.body))
			require.NoError(t, s.Validate(tc.valid))
			assertXSDInvalid(t, s, tc.invalid, "")
		})
	}
}

func TestXSDCircularDefinitionsAreRejected(t *testing.T) {
	for name, body := range map[string]string{
		"derivation": `<xs:complexType name="A"><xs:complexContent><xs:extension base="B"/></xs:complexContent></xs:complexType>
<xs:complexType name="B"><xs:complexContent><xs:extension base="A"/></xs:complexContent></xs:complexType>`,
		"self derivation": `<xs:complexType name="A"><xs:complexContent><xs:extension base="A"/></xs:complexContent></xs:complexType>`,
		"group": `<xs:group name="G"><xs:sequence><xs:group ref="H"/></xs:sequence></xs:group>
<xs:group name="H"><xs:sequence><xs:group ref="G"/></xs:sequence></xs:group>`,
		"simple type": `<xs:simpleType name="A"><xs:restriction base="A"/></xs:simpleType>`,
	} {
		_, err := ParseXSDSchema([]byte(xsdWrap(body)))
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "circular", name)
	}
	_, err := ParseXSDSchema([]byte(xsdWrap(`<xs:element name="r"><xs:complexType><xs:sequence><xs:element name="x" type="Missing"/></xs:sequence></xs:complexType></xs:element>`)))
	assert.ErrorContains(t, err, "unknown type")
}

func TestXSDIncludes(t *testing.T) {
	const open = `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"`
	common := open + `><xs:simpleType name="S"><xs:restriction base="xs:string"><xs:minLength value="1"/></xs:restriction></xs:simpleType><xs:complexType name="A"><xs:sequence><xs:element name="s" type="S"/></xs:sequence></xs:complexType></xs:schema>`
	fsys := fstest.MapFS{
		"common.xsd": {Data: []byte(common)},
		"main.xsd":   {Data: []byte(open + ` targetNamespace="urn:m" xmlns="urn:m"><xs:include schemaLocation="common.xsd"/><xs:import namespace="urn:o" schemaLocation="other.xsd"/><xs:element name="r" type="A"/></xs:schema>`)},
		"other.xsd":  {Data: []byte(open + ` targetNamespace="urn:o" xmlns="urn:o"><xs:include schemaLocation="./common.xsd"/><xs:element name="o" type="A"/></xs:schema>`)},
		"a.xsd":      {Data: []byte(open + `><xs:include schemaLocation="b.xsd"/><xs:element name="a" type="xs:string"/></xs:schema>`)},
		"b.xsd":      {Data: []byte(open + `><xs:include schemaLocation="./a.xsd"/><xs:element name="b" type="xs:string"/></xs:schema>`)},
	}

	t.Run("chameleon include in two namespaces", func(t *testing.T) {
		s, err := LoadXSDSchemaFS(fsys, "main.xsd")
		require.NoError(t, err)
		require.NoError(t, s.Validate(`<m:r xmlns:m="urn:m"><s>x</s></m:r>`))
		require.NoError(t, s.Validate(`<o:o xmlns:o="urn:o"><s>x</s></o:o>`))
		assertXSDInvalid(t, s, `<m:r xmlns:m="urn:m"><s></s></m:r>`, "length")
	})

	t.Run("circular include", func(t *testing.T) {
		_, err := LoadXSDSchemaFS(fsys, "a.xsd")
		require.NoError(t, err)

		dir := t.TempDir()
		for _, name := range []string{"a.xsd", "b.xsd"} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), fsys[name].Data, 0o600))
		}
		t.Chdir(dir)
		for _, name := range []string{"a.xsd", "./a.xsd", filepath.Join(dir, "a.xsd")} {
			_, err := LoadXSDSchema(name)
			require.NoError(t, err, name)
		}
	})
}

func TestXSDBooleanAttributesAndDefaults(t *testing.T) {
	s := mustXSD(t, xsdWrap(`<xs:element name="r"><xs:complexType><xs:sequence>
<xs:element name="n" type="xs:int" nillable="1" minOccurs="0"/>
<xs:element name="d" type="xs:int" default="5" minOccurs="0"/>
<xs:element name="m" minOccurs="0"><xs:complexType mixed="1"><xs:sequence/></xs:complexType></xs:element>
</xs:sequence></xs:complexType></xs:element>`))
	require.NoError(t, s.Validate(`<r xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><n xsi:nil="1"/><d/><m>text</m></r>`))
	assertXSDInvalid(t, s, `<r><n/></r>`, "")
	assertXSDInvalid(t, s, `<r><d>x</d></r>`, "")

	_, err := ParseXSDSchema([]byte(xsdWrap(`<xs:element name="e" type="xs:int" default="1" fixed="2"/>`)))
	assert.Error(t, err)
}

func TestXSDUnicodePatterns(t *testing.T) {
	for _, tc := range []struct{ pattern, valid, invalid string }{
		{`\w+`, "Genève", "a b"},
		{`[\w-]+`, "Saint-Légier", "a.b"},
		{`\W`, ".", "é"},
		{`[\W]`, " ", "é"},
		{`\d+`, "٣4", "a"},
		{`\D+`, "é", "5"},
	} {
		s := mustXSD(t, xsdWrap(`<xs:element name="c"><xs:simpleType><xs:restriction base="xs:string"><xs:pattern value="`+tc.pattern+`"/></xs:restriction></xs:simpleType></xs:element>`))
		assert.NoError(t, s.Validate("<c>"+tc.valid+"</c>"), tc.pattern)
		assertXSDInvalid(t, s, "<c>"+tc.invalid+"</c>", "pattern")
	}
}

func TestXSDRangeFacetsOnDatesAndDurations(t *testing.T) {
	for _, tc := range []struct{ typ, facet, limit, valid, invalid string }{
		{"gYear", "minInclusive", "2000", "2000", "1999"},
		{"gYear", "maxExclusive", "-0100", "-0101", "0050"},
		{"gYearMonth", "maxInclusive", "2026-06", "2026-06", "2026-07"},
		{"gMonth", "minExclusive", "--03", "--04", "--03"},
		{"gMonthDay", "maxInclusive", "--02-29", "--02-29", "--03-01"},
		{"gDay", "minInclusive", "---15", "---15", "---14"},
		{"duration", "maxInclusive", "P1D", "PT24H", "PT24H0.5S"},
		{"duration", "minInclusive", "P1M", "P32D", "P27D"},
		{"duration", "minInclusive", "P1M", "P1M", "P30D"}, // undetermined order
		{"duration", "minExclusive", "-PT1S", "-PT0.5S", "-PT1.5S"},
	} {
		s := mustXSD(t, xsdWrap(`<xs:element name="c"><xs:simpleType><xs:restriction base="xs:`+tc.typ+`"><xs:`+tc.facet+` value="`+tc.limit+`"/></xs:restriction></xs:simpleType></xs:element>`))
		assert.NoError(t, s.Validate("<c>"+tc.valid+"</c>"), "%+v", tc)
		assertXSDInvalid(t, s, "<c>"+tc.invalid+"</c>", "")
	}
	_, err := ParseXSDSchema([]byte(xsdWrap(`<xs:element name="c"><xs:simpleType><xs:restriction base="xs:string"><xs:minInclusive value="a"/></xs:restriction></xs:simpleType></xs:element>`)))
	assert.ErrorContains(t, err, "not applicable")
}

func TestXSDCompareDecimals(t *testing.T) {
	ordered := []string{"-10", "-9.5", "-9.45", "-0.1", "0", "0.05", ".5", "1", "1.01", "2", "10", "99999999999999999999"}
	for i, a := range ordered {
		for j, b := range ordered {
			assert.Equal(t, cmp.Compare(i, j), xsdCompareDecimals(a, b), "%s <> %s", a, b)
		}
	}
	for _, equal := range [][2]string{{"0", "-0.00"}, {"+1", "001.0"}, {".50", "0.5"}, {"3.", "3"}} {
		assert.Zero(t, xsdCompareDecimals(equal[0], equal[1]), "%v", equal)
	}
}

func TestXSDHugeNumbersAreValidatedInLinearTime(t *testing.T) {
	s := mustXSD(t, xsdWrap(`<xs:element name="r"><xs:complexType><xs:choice><xs:element name="i" type="xs:int"/><xs:element name="d"><xs:simpleType><xs:restriction base="xs:decimal"><xs:maxInclusive value="10"/></xs:restriction></xs:simpleType></xs:element></xs:choice></xs:complexType></xs:element>`))
	digits := strings.Repeat("9", 8<<20)
	start := time.Now()
	for _, name := range []string{"i", "d"} {
		err := s.Validate("<r><" + name + ">" + digits + "</" + name + "></r>")
		require.ErrorIs(t, err, ErrSchemaValidation)
		assert.Less(t, len(err.Error()), 4096, "the message must not repeat the whole value")
	}
	assert.Less(t, time.Since(start), 20*time.Second)
}
