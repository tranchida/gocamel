package gocamel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const xpathOrdersXML = `<?xml version="1.0" encoding="UTF-8"?>
<orders xmlns:x="urn:extra">
  <!-- first comment -->
  <order id="1" type="gold" xml:lang="en-GB">
    <customer>Alice</customer>
    <item price="10.5" qty="2">Book</item>
    <item price="3" qty="1">Pen</item>
    <x:note>fragile</x:note>
  </order>
  <order id="2" type="standard">
    <customer>Bob</customer>
    <item price="100" qty="1">Laptop</item>
  </order>
  <order id="3" type="gold">
    <customer>Carol</customer>
  </order>
  <?audit level="high"?>
</orders>`

func evalXPathT(t *testing.T, expr string, opts ...XPathOption) any {
	t.Helper()
	v, err := EvaluateXPath(expr, xpathOrdersXML, opts...)
	require.NoError(t, err, expr)
	return v
}

func TestXPathLocationPaths(t *testing.T) {
	tests := []struct {
		expr string
		want any
	}{
		{"/orders/order[1]/customer", "Alice"},
		{"/orders/order[last()]/customer", "Carol"},
		{"//order[@id='2']/customer", "Bob"},
		{"//customer", []string{"Alice", "Bob", "Carol"}},
		{"//order[@type='gold']/@id", []string{"1", "3"}},
		{"//item[@price > 50]", "Laptop"},
		{"//order[item]/@id", []string{"1", "2"}},
		{"//order[not(item)]/customer", "Carol"},
		{"/orders/order[2]/preceding-sibling::order/@id", "1"},
		{"/orders/order[1]/following-sibling::order[1]/@id", "2"},
		{"//item[. = 'Pen']/../@id", "1"},
		{"//item[2]/ancestor::order/@id", "1"},
		{"(//item)[last()]", "Laptop"},
		{"//item[position() = 2]", "Pen"},
		{"//x:note", "fragile"},
		{"//comment()", " first comment "},
		{"//processing-instruction('audit')", `level="high"`},
		{"/orders/order[3]/customer/following::*", nil},
		{"count(/orders/order[3]/customer/preceding::item)", 3.0},
		{"//order[1]/item/@*[name()='qty']", []string{"2", "1"}},
		{"name(/*)", "orders"},
		{"local-name(//x:note)", "note"},
		{"namespace-uri(//x:note)", "urn:extra"},
		{"//order[lang('en')]/@id", "1"},
		{"(//order[@id='1']//text()[normalize-space()])[1]", "Alice"},
		{"//order[@id='1']//text()[normalize-space()][1]", []string{"Alice", "Book", "Pen", "fragile"}},
		{"//order[@id = //order[@type='standard']/@id]/customer", "Bob"},
		{"//item[@qty='2'] | //order[3]/customer", []string{"Book", "Carol"}},
		{"descendant-or-self::customer[ancestor-or-self::order/@id='3']", "Carol"},
		{"self::node()/orders/order[1]/self::order/@id", "1"},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			assert.Equal(t, tt.want, evalXPathT(t, tt.expr, XPathNamespace("x", "urn:extra")))
		})
	}
}

func TestXPathFunctionsAndOperators(t *testing.T) {
	tests := []struct {
		expr string
		want any
	}{
		{"count(//item)", 3.0},
		{"sum(//item/@price)", 113.5},
		{"sum(//item/@price) div count(//item)", 113.5 / 3},
		{"7 mod 3", 1.0},
		{"-(2 + 3) * 2", -10.0},
		{"1 div 0", math.Inf(1)},
		{"floor(2.7) + ceiling(2.1) + round(2.5) + round(-2.5)", 2.0 + 3 + 3 - 2},
		{"concat('a', 'b', 1)", "ab1"},
		{"substring('12345', 2, 3)", "234"},
		{"substring('12345', 1.5, 2.6)", "234"},
		{"substring('12345', 0, 3)", "12"},
		{"substring-before('2026-12-20', '-')", "2026"},
		{"substring-after('2026-12-20', '-')", "12-20"},
		{"string-length('héllo')", 5.0},
		{"normalize-space('  a   b \n c ')", "a b c"},
		{"translate('bar', 'abc', 'ABC')", "BAr"},
		{"translate('--aaa--', 'a-', 'A')", "AAA"},
		{"starts-with('gocamel', 'go')", true},
		{"ends-with('gocamel', 'camel')", true},
		{"contains(//order[1]/customer, 'lic')", true},
		{"upper-case('abc')", "ABC"},
		{"lower-case('ABC')", "abc"},
		{"boolean(//nothing)", false},
		{"true() and not(false())", true},
		{"1 = 1 or 1 div 0", true},
		{"string(1.50)", "1.5"},
		{"string(1 div 0)", "Infinity"},
		{"string(0 div 0)", "NaN"},
		{"number('abc')", math.NaN()},
		{"number(' 42 ')", 42.0},
		{"//item/@price = 3", true},
		{"//item/@price != 3", true},
		{"//item/@price > 1000", false},
		{"//nothing = ''", false},
		{"//nothing != ''", false},
		{"//order = true()", true},
		{"'10' < '9'", false},
		{"'abc' = 'abc'", true},
		{"true() = 'x'", true},
		{"count(//order[@type='gold'][2])", 1.0},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			got := evalXPathT(t, tt.expr)
			if f, ok := tt.want.(float64); ok && math.IsNaN(f) {
				g, ok := got.(float64)
				require.True(t, ok)
				assert.True(t, math.IsNaN(g))
				return
			}
			if f, ok := tt.want.(float64); ok {
				assert.InDelta(t, f, got, 1e-9)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestXPathResultTypes(t *testing.T) {
	assert.Equal(t, "Alice", evalXPathT(t, "//customer", XPathResult(XPathResultString)))
	assert.Equal(t, 3.0, evalXPathT(t, "count(//order)", XPathResult(XPathResultNumber)))
	assert.Equal(t, true, evalXPathT(t, "//customer", XPathResult(XPathResultBoolean)))
	assert.Equal(t, []string{"Alice", "Bob", "Carol"}, evalXPathT(t, "//customer", XPathResult(XPathResultNodes)))
	assert.Equal(t, []string{"Alice"}, evalXPathT(t, "//order[1]/customer", XPathResult(XPathResultNodes)))
	assert.Equal(t,
		[]string{`<x:note xmlns:x="urn:extra">fragile</x:note>`},
		evalXPathT(t, "//x:note", XPathNamespace("x", "urn:extra"), XPathResult(XPathResultXML)))
	assert.Equal(t,
		[]string{`<item xmlns:x="urn:extra" price="100" qty="1">Laptop</item>`},
		evalXPathT(t, "//order[2]/item", XPathResult(XPathResultXML)))
}

func TestXPathDefaultNamespace(t *testing.T) {
	doc := `<o:orders xmlns:o="urn:orders" xmlns="urn:default"><order id="7"><total>12</total></order></o:orders>`
	v, err := EvaluateXPath("/o:orders/d:order/d:total", doc,
		XPathNamespaces(map[string]string{"o": "urn:orders", "d": "urn:default"}))
	require.NoError(t, err)
	assert.Equal(t, "12", v)

	// Unprefixed names never match elements in a namespace (XPath 1.0).
	v, err = EvaluateXPath("/o:orders/order", doc, XPathNamespace("o", "urn:orders"))
	require.NoError(t, err)
	assert.Nil(t, v)

	v, err = EvaluateXPath("//*[local-name()='order']/@id", doc)
	require.NoError(t, err)
	assert.Equal(t, "7", v)

	v, err = EvaluateXPath("//d:order", doc, XPathNamespace("d", "urn:default"), XPathResult(XPathResultXML))
	require.NoError(t, err)
	assert.Equal(t, []string{`<order xmlns="urn:default" xmlns:o="urn:orders" id="7"><total>12</total></order>`}, v)
}

func TestXPathCompileErrors(t *testing.T) {
	bad := []string{
		"", "/orders/[", "//order[@id='1'", "count()", "unknown(1)", "p:order",
		"'unterminated", "1 +", "foo::bar", "a ! b", "//order]",
	}
	for _, expr := range bad {
		_, err := CompileXPath(expr)
		assert.Error(t, err, expr)
		assert.Error(t, XPath(expr).Validate(), expr)
	}
	_, err := XPath("/a[").Evaluate(newTestExchange("<a/>"))
	assert.Error(t, err)
}

func TestXPathMalformedXML(t *testing.T) {
	for _, doc := range []string{"", "<a>", "<a></b>", "<a/><b/>", "text", "<p:a/>", `<a x="1" x="2"/>`} {
		_, err := EvaluateXPath("/", doc)
		assert.Error(t, err, doc)
	}
}

func TestXPathLimits(t *testing.T) {
	saved := MaxXPathNodeVisits
	MaxXPathNodeVisits = 50
	t.Cleanup(func() { MaxXPathNodeVisits = saved })
	_, err := EvaluateXPath("//*//*//*", xpathOrdersXML)
	assert.ErrorContains(t, err, "MaxXPathNodeVisits")

	savedDepth := MaxXMLDepth
	MaxXMLDepth = 5
	t.Cleanup(func() { MaxXMLDepth = savedDepth })
	deep := strings.Repeat("<a>", 10) + strings.Repeat("</a>", 10)
	_, err = EvaluateXPath("/", deep)
	assert.ErrorContains(t, err, "MaxXMLDepth")

	_, err = CompileXPath(strings.Repeat("(", 1000) + "1" + strings.Repeat(")", 1000))
	assert.Error(t, err)
}

func newTestExchange(body any) *Exchange {
	ex := NewExchange(context.Background())
	ex.GetIn().SetBody(body)
	return ex
}

func TestXPathExchangeEvaluation(t *testing.T) {
	ex := newTestExchange([]byte(xpathOrdersXML))
	ex.GetIn().SetHeader("wanted", "2")
	ex.SetProperty("minPrice", 50)
	ex.GetIn().SetHeader("Doc", `<cfg><env>prod</env></cfg>`)

	v, err := XPath("//order[@id=$wanted]/customer").Evaluate(ex)
	require.NoError(t, err)
	assert.Equal(t, "Bob", v)

	v, err = XPath("//item[@price > $minPrice]").Evaluate(ex)
	require.NoError(t, err)
	assert.Equal(t, "Laptop", v)

	_, err = XPath("//item[@price > $missing]").Evaluate(ex)
	assert.ErrorContains(t, err, "undefined variable")

	s, err := XPath("/cfg/env", XPathHeader("Doc")).EvaluateAsString(ex)
	require.NoError(t, err)
	assert.Equal(t, "prod", s)

	_, err = XPath("/cfg", XPathHeader("Nope")).Evaluate(ex)
	assert.Error(t, err)

	ok, err := XPath("//order[@type='gold']").Matches(ex)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = XPath("//order[@type='platinum']").Matches(ex)
	require.NoError(t, err)
	assert.False(t, ok)

	ex.GetIn().SetBody(strings.NewReader("<a>1</a>"))
	v, err = XPath("/a + 1").Evaluate(ex)
	require.NoError(t, err)
	assert.Equal(t, 2.0, v)
}

func TestXPathConcurrentEvaluation(t *testing.T) {
	x := XPath("count(//item[@price > $min])")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ex := newTestExchange(xpathOrdersXML)
			ex.GetIn().SetHeader("min", 5)
			v, err := x.Evaluate(ex)
			assert.NoError(t, err)
			assert.Equal(t, 2.0, v)
		}()
	}
	wg.Wait()
}

func TestXPathSimpleLanguage(t *testing.T) {
	ex := newTestExchange(xpathOrdersXML)
	ex.GetIn().SetHeader("Cfg", "<cfg><limit>5</limit></cfg>")

	tests := []struct {
		expr string
		want any
	}{
		{"${xpath:/orders/order[1]/customer}", "Alice"},
		{"${xpath:count(//item)}", "3"},
		{"${xpath:'count(//order[@type = \"gold\"])'}", "2"},
		{`${xpath:"//order[@type = 'standard']/customer"}`, "Bob"},
		{"${xpath:header.Cfg:/cfg/limit}", "5"},
		{"Customer: ${xpath:/orders/order[2]/customer}!", "Customer: Bob!"},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			tmpl, err := ParseSimpleTemplate(tt.expr)
			require.NoError(t, err)
			got, err := tmpl.EvaluateAsString(ex)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	bools := map[string]bool{
		"${xpath:count(//item) > 2}":                    true,
		"${xpath:/orders/order[2]/item/@price > 99}":    true,
		"${xpath:/orders/order[2]/item/@price > 999}":   false,
		"${xpath:/orders/order[1]/@type == 'gold'}":     true,
		"${xpath:'//order[@type=\"gold\"]' != null}":    true,
		"${xpath:'//order[@type=\"plat\"]' != null}":    false,
		"${xpath:/orders/order[3]/@type == 'standard'}": false,
		"${xpath:'count(//item) > 2'}":                  true,
	}
	for expr, want := range bools {
		t.Run(expr, func(t *testing.T) {
			tmpl, err := ParseSimpleTemplate(expr)
			require.NoError(t, err)
			got, err := tmpl.EvaluateAsBool(ex)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	for _, bad := range []string{"${xpath:/a[}", "${xpath:'/a}", "${xpath:p:a}"} {
		tmpl, err := ParseSimpleTemplate(bad)
		if err == nil {
			_, err = tmpl.Evaluate(ex)
		}
		assert.Error(t, err, bad)
	}
}

func TestXPathRouteIntegration(t *testing.T) {
	ctx := NewCamelContext()
	var mu sync.Mutex
	var gotOrders, gotItems []string

	_, err := ctx.CreateRouteBuilder().
		From("direct:choice").
		Choice().
		WhenXPath("/order[@type='gold']").
		ProcessFunc(func(ex *Exchange) error { ex.GetIn().SetHeader("route", "gold"); return nil }).
		WhenPredicate(XPath("/order/total > 100")).
		ProcessFunc(func(ex *Exchange) error { ex.GetIn().SetHeader("route", "big"); return nil }).
		Otherwise().
		ProcessFunc(func(ex *Exchange) error { ex.GetIn().SetHeader("route", "standard"); return nil }).
		EndChoice().
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:filter").
		Filter(XPath("/order[@type='gold']")).
		ProcessFunc(func(ex *Exchange) error {
			s, _ := ex.GetIn().GetBodyAsString()
			mu.Lock()
			gotOrders = append(gotOrders, s)
			mu.Unlock()
			return nil
		}).
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:split").
		SplitXPath("/order/item").
		ProcessFunc(func(ex *Exchange) error {
			name, err := XPath("/item/@name").EvaluateAsString(ex)
			if err != nil {
				return err
			}
			mu.Lock()
			gotItems = append(gotItems, name)
			mu.Unlock()
			return nil
		}).
		End().
		Build()
	require.NoError(t, err)

	_, err = ctx.CreateRouteBuilder().
		From("direct:validate").
		Validate(XPath("/order/total >= 0")).
		Build()
	require.NoError(t, err)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	send := func(uri, body string) (*Exchange, error) {
		ex := NewExchange(context.Background())
		ex.GetIn().SetBody(body)
		ep, err := ctx.CreateEndpoint(uri)
		require.NoError(t, err)
		prod, err := ep.CreateProducer()
		require.NoError(t, err)
		require.NoError(t, prod.Start(context.Background()))
		defer func() { _ = prod.Stop() }()
		return ex, prod.Send(ex)
	}

	cases := map[string]string{
		`<order type="gold"><total>5</total></order>`:  "gold",
		`<order type="std"><total>500</total></order>`: "big",
		`<order type="std"><total>5</total></order>`:   "standard",
	}
	for body, want := range cases {
		ex, err := send("direct:choice", body)
		require.NoError(t, err)
		route, _ := ex.GetResponse().GetHeader("route")
		assert.Equal(t, want, route, body)
	}

	_, err = send("direct:filter", `<order type="gold"/>`)
	require.NoError(t, err)
	_, err = send("direct:filter", `<order type="std"/>`)
	require.NoError(t, err)
	assert.Equal(t, []string{`<order type="gold"/>`}, gotOrders)

	_, err = send("direct:split", `<order><item name="a"/><item name="b"/><item name="c"/></order>`)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "c"}, gotItems)

	_, err = send("direct:validate", `<order><total>5</total></order>`)
	require.NoError(t, err)
	_, err = send("direct:validate", `<order><total>-5</total></order>`)
	assert.True(t, errors.Is(err, ErrValidationFailed), "got %v", err)
}

func TestXPathRouteBuildErrors(t *testing.T) {
	ctx := NewCamelContext()
	_, err := ctx.CreateRouteBuilder().From("direct:a").Filter(XPath("/a[")).Build()
	assert.Error(t, err)

	_, err = ctx.CreateRouteBuilder().From("direct:b").
		Choice().WhenXPath("/a[").SetBody("x").EndChoice().Build()
	assert.Error(t, err)

	_, err = ctx.CreateRouteBuilder().From("direct:c").SplitXPath("/a[").End().Build()
	assert.Error(t, err)

	_, err = ctx.CreateRouteBuilder().From("direct:d").Validate(XPath("/a[")).Build()
	assert.Error(t, err)
}

func TestXPath_NodeSetComparisons(t *testing.T) {
	doc := `<r><a>1</a><a>5</a><a>x</a><b>5</b><b>9</b><c>5</c><c>5</c><t>x</t><e/></r>`
	for expr, want := range map[string]bool{
		"/r/a = /r/b":     true,
		"/r/a = /r/e":     false,
		"/r/a != /r/b":    true,
		"/r/c != /r/c":    false,
		"/r/c != /r/a":    true,
		"/r/a[1] = /r/b":  false,
		"/r/a < /r/b":     true,
		"/r/a > /r/b":     false,
		"/r/a >= /r/b":    true,
		"/r/b <= /r/a":    true,
		"/r/b < /r/a":     false,
		"/r/t < /r/b":     false,
		"/r/t >= /r/t":    false,
		"/r/none = /r/a":  false,
		"/r/none != /r/a": false,
		"/r/a < /r/none":  false,
	} {
		x, err := CompileXPath(expr)
		require.NoError(t, err, expr)
		got, err := x.Evaluate(exchangeWithBody(doc))
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}
}

func TestXPath_NodeSetComparisonIsNotQuadratic(t *testing.T) {
	const n = 40_000
	var sb strings.Builder
	sb.WriteString("<r>")
	for i := range n {
		fmt.Fprintf(&sb, "<a>%d</a><b>-%d</b>", i, i+1)
	}
	sb.WriteString("</r>")
	doc := sb.String()
	for _, expr := range []string{"//a = //b", "//a < //b"} {
		x, err := CompileXPath(expr)
		require.NoError(t, err)
		start := time.Now()
		got, err := x.Evaluate(exchangeWithBody(doc))
		require.NoError(t, err)
		assert.Equal(t, false, got, expr)
		assert.Less(t, time.Since(start), 10*time.Second, expr)
	}
}

func TestXMLDocument_ManyCDATASections(t *testing.T) {
	const n = 200_000
	doc := "<r>a" + strings.Repeat("<![CDATA[0123456789]]>", n) + "<!--c-->tail</r>"
	start := time.Now()
	root, err := parseXMLDocument([]byte(doc))
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 10*time.Second)

	children := root.documentElement().children
	require.Len(t, children, 3)
	assert.Len(t, children[0].data, 1+10*n)
	assert.Equal(t, "tail", children[2].data)
}
