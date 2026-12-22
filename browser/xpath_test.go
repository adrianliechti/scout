package browser

import (
	"math"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

const xpathTestDoc = `<!DOCTYPE html><html><head><title>T</title></head><body>
<h1 id="h" class="primary">Hello <b>World</b></h1>
<ul id="list"><li class="a">1</li><li class="b">2</li><li class="a">3</li><li>4</li></ul>
<!-- note -->
<p id="p1" lang="en" data-x="1">One</p><p id="p2">Two <em>x</em></p>
<svg><circle r="1"/></svg>
</body></html>`

func xpathTestEval(t *testing.T, doc *html.Node, ctx *html.Node, src string) xval {
	t.Helper()
	e, err := compileXPath(src, nil)
	if err != nil {
		t.Fatalf("%s: compile: %v", src, err)
	}
	if ctx == nil {
		ctx = doc
	}
	v, err := e.evaluate(xnode{ctx, -1}, xpathEnv{}, nil)
	if err != nil {
		t.Fatalf("%s: evaluate: %v", src, err)
	}
	return v
}

func TestXPathEvaluator(t *testing.T) {
	doc, err := htmlparse.Parse(strings.NewReader(xpathTestDoc))
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{
		"/":                                 1,
		"/html/body":                        1,
		"//li":                              4,
		"//LI":                              4, // HTML elements match case-insensitively
		"//li[1]":                           1,
		"//li[last()]":                      1,
		"//li[position() > 1]":              3,
		"(//li)[2]":                         1,
		"//li[@class='a']":                  2,
		"//li[@class='a'][2]":               1,
		"//li[3]/preceding-sibling::li":     2,
		"//li[3]/preceding-sibling::li[1]":  1,
		"//li[1]/following-sibling::*":      3,
		"//li/..":                           1,
		"//li/ancestor::*":                  3,
		"//b/ancestor-or-self::*":           4,
		"//li[2]/following::*":              7, // li li p p em svg circle
		"//li[2]/following::p":              2,
		"//li[2]/preceding::*":              5, // head title h1 b li (not the ancestors)
		"//comment()":                       1,
		"//text()[normalize-space()='One']": 1,
		"//@*":                              11,
		"//p/@*":                            4,
		"//*[@id]":                          4,
		"id('p1 p2 nope')":                  2,
		"//h1 | //p | //h1":                 3,
		"//svg":                             0, // not in the HTML namespace
		"//*[local-name()='svg']":           1,
		"//li[. = 2]":                       1,
		"//li[. > 2]":                       2,
		"//ul[li = '3']":                    1,
		"//ul[li != '3']":                   1,
		"//p[em]":                           1,
		"//p[not(em)]":                      1,
		"//p[lang('en')]":                   0, // only xml:lang counts
		"//*[starts-with(@id, 'p')]":        2,
		"//body/descendant::li[2]":          1,
		"//body//li[2]":                     1,
		"descendant::li[2]":                 1,
		"//li[2]/self::li":                  1,
		"//li[2]/self::p":                   0,
		"//p[1]/@data-x/..":                 1,
		"//li[contains(concat(' ', @class, ' '), ' a ')]": 2,
	}
	for src, want := range counts {
		v := xpathTestEval(t, doc, nil, src)
		if v.t != xvNodes {
			t.Errorf("%s: not a node-set", src)
			continue
		}
		if len(v.nodes) != want {
			t.Errorf("%s: got %d nodes, want %d", src, len(v.nodes), want)
		}
	}

	strs := map[string]string{
		"string(//h1)":            "Hello World",
		"name(//h1)":              "h1",
		"local-name(//p/@data-x)": "data-x",
		"namespace-uri(//h1)":     nsHTML,
		"namespace-uri(//*[local-name()='circle'])":     nsSVG,
		"concat('a', 1, true())":                        "a1true",
		"substring('12345', 1.5, 2.6)":                  "234",
		"substring('12345', 0, 3)":                      "12",
		"substring('12345', 0 div 0, 3)":                "",
		"substring('12345', -42, 1 div 0)":              "12345",
		"substring('12345', -1 div 0, 1 div 0)":         "",
		"substring-before('1999/04/01', '/')":           "1999",
		"substring-after('1999/04/01', '/')":            "04/01",
		"translate('bar', 'abc', 'ABC')":                "BAr",
		"translate('--aaa--', 'abc-', 'ABC')":           "AAA",
		"normalize-space('  a  b \n c ')":               "a b c",
		"string(1 div 0)":                               "Infinity",
		"string(-1 div 0)":                              "-Infinity",
		"string(0 div 0)":                               "NaN",
		"string(-0)":                                    "0",
		"string(1.5)":                                   "1.5",
		"string(10)":                                    "10",
		"string(1000000 * 1000000 * 1000000 * 1000000)": "1000000000000000000000000",
		"string(//li[2]/following-sibling::li[1])":      "3",
		"string(//li[3]/preceding-sibling::li[1])":      "2",
		"string(//li[3]/preceding::li[last()])":         "1",
		"string((//li)[last()])":                        "4",
		"string(//b/ancestor::*[1]/@id)":                "h",
	}
	for src, want := range strs {
		v := xpathTestEval(t, doc, nil, src)
		if got := xtoString(v); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}

	nums := map[string]float64{
		"count(//li)":          4,
		"sum(//li)":            10,
		"string-length('abc')": 3,
		"7 mod 3":              1,
		"-7 mod 3":             -1,
		"7 div 2":              3.5,
		"round(2.5)":           3,
		"round(-2.5)":          -2,
		"floor(-1.5)":          -2,
		"ceiling(1.2)":         2,
		"number(' 12 ')":       12,
		"number('.5')":         0.5,
		"number('5.')":         5,
		"-(3)":                 -3,
		"2 * 3 + 1":            7,
		"1 + 2 * 3":            7,
		"last()":               1,
	}
	for src, want := range nums {
		v := xpathTestEval(t, doc, nil, src)
		if got := xtoNumber(v); got != want {
			t.Errorf("%s = %v, want %v", src, got, want)
		}
	}
	for _, src := range []string{"number('1e3')", "number('+1')", "number('')", "number('1.2.3')", "number('abc')"} {
		if got := xtoNumber(xpathTestEval(t, doc, nil, src)); !math.IsNaN(got) {
			t.Errorf("%s = %v, want NaN", src, got)
		}
	}
	if v := xpathTestEval(t, doc, nil, "round(-0.2)"); !math.Signbit(v.n) || v.n != 0 {
		t.Errorf("round(-0.2) = %v, want -0", v.n)
	}

	bools := map[string]bool{
		"1 = 1":                      true,
		"'1' = 1.0":                  true,
		"true() = 'x'":               true,
		"//li = 4":                   true,
		"//li = 5":                   false,
		"//li != 4":                  true,
		"//li < 2":                   true,
		"2 > //li":                   true,
		"//li > 4":                   false,
		"//li = //p":                 false,
		"//li[1] = //li[last()] - 3": true,
		"//nope = //nope":            false,
		"//nope != 'x'":              false,
		"not(//nope)":                true,
		"boolean(0 div 0)":           false,
		"'a' and ''":                 false,
		"0 or 'x'":                   true,
		"starts-with('abc', '')":     true,
		"contains('abc', 'bc')":      true,
		"//li[1] < //li[2]":          true,
	}
	for src, want := range bools {
		v := xpathTestEval(t, doc, nil, src)
		if got := xtoBool(v); got != want {
			t.Errorf("%s = %v, want %v", src, got, want)
		}
	}

	// Document order, attributes after their element, no duplicates.
	v := xpathTestEval(t, doc, nil, "//p[1]/@* | //p | //li[4] | //h1/@id")
	var got []string
	for _, x := range v.nodes {
		if x.a >= 0 {
			got = append(got, "@"+x.n.Attr[x.a].Key)
		} else {
			got = append(got, x.n.Data)
		}
	}
	if s := strings.Join(got, " "); s != "@id li p @id @lang @data-x p" {
		t.Errorf("union order = %q", s)
	}

	// Relative to a context node.
	ul := xpathTestEval(t, doc, nil, "//ul").nodes[0].n
	if v := xpathTestEval(t, doc, ul, "count(li)"); v.n != 4 {
		t.Errorf("count(li) from ul = %v", v.n)
	}
	if v := xpathTestEval(t, doc, ul, "count(/html)"); v.n != 1 {
		t.Errorf("count(/html) from ul = %v", v.n)
	}
}

func TestXPathErrors(t *testing.T) {
	for _, src := range []string{"", "//", "//[", "a b", "count()", "concat('a')", "foo()", "@", "1 +", "'abc", "child::", "bogus::a", "(1", "a[1", "!a"} {
		if _, err := compileXPath(src, nil); err == nil || err.(*xpathError).code != "SyntaxError" {
			t.Errorf("%q: err = %v, want SyntaxError", src, err)
		}
	}
	if _, err := compileXPath("//x:a", nil); err == nil || err.(*xpathError).code != "NamespaceError" {
		t.Errorf("unresolved prefix: err = %v", err)
	}
	e, err := compileXPath("//x:a", func(p string) (string, bool) { return "urn:x", p == "x" })
	if err != nil {
		t.Fatal(err)
	}
	if e.root.(*xPath).steps[0].test.ns != "urn:x" {
		t.Errorf("prefix not resolved")
	}
	doc, _ := htmlparse.Parse(strings.NewReader("<p>x</p>"))
	for _, src := range []string{"count(1)", "1 | //p", "(1)/a", "sum('x')"} {
		e, err := compileXPath(src, nil)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if _, err := e.evaluate(xnode{doc, -1}, xpathEnv{}, nil); err == nil || err.(*xpathError).code != "TypeError" {
			t.Errorf("%s: err = %v, want TypeError", src, err)
		}
	}
	// Lexer disambiguation: operator names and * after operands.
	for src, want := range map[string]float64{
		"count(//div div 2)": -1, "2*3": 6, "4 div 2": 2, "5mod 3": 2,
	} {
		e, err := compileXPath(src, nil)
		if want < 0 {
			if err != nil {
				t.Errorf("%s: %v", src, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		v, _ := e.evaluate(xnode{doc, -1}, xpathEnv{}, nil)
		if v.n != want {
			t.Errorf("%s = %v, want %v", src, v.n, want)
		}
	}
}

func TestXPathDeepTree(t *testing.T) {
	// Traversals must not recurse: a 100000-deep chain.
	const depth = 100000
	root := &html.Node{Type: html.ElementNode, Data: "section"}
	before := root
	for i := 0; i < depth; i++ {
		d := &html.Node{Type: html.ElementNode, Data: "div"}
		before.AppendChild(d)
		before = d
	}
	mid := &html.Node{Type: html.ElementNode, Data: "span"}
	root.AppendChild(mid)
	num := func(ctx *html.Node, src string) float64 {
		return xtoNumber(xpathTestEval(t, root, ctx, src))
	}
	if n := num(root, "count(.//div)"); n != depth {
		t.Errorf("count(.//div) = %v", n)
	}
	if n := num(root, "count(descendant::div[1])"); n != 1 {
		t.Errorf("count(descendant::div[1]) = %v", n)
	}
	if n := num(mid, "count(preceding::div)"); n != depth {
		t.Errorf("count(preceding::div) = %v", n)
	}
	if n := num(before, "count(ancestor::div)"); n != depth-1 {
		t.Errorf("count(ancestor::div) = %v", n)
	}
	if n := num(root, "count(//div//div)"); n != depth-1 {
		t.Errorf("count(//div//div) = %v", n)
	}
	if n := num(root, "count(//div/..)"); n != depth {
		t.Errorf("count(//div/..) = %v", n)
	}
	if n := num(root, "string-length(string(/))"); n != 0 {
		t.Errorf("string(/) = %v", n)
	}
	v := xpathTestEval(t, root, mid, "preceding::div[1]")
	if len(v.nodes) != 1 || v.nodes[0].n != before {
		t.Errorf("preceding::div[1] is not the deepest div")
	}
}

func TestXPathBindings(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `document.body.innerHTML = '<p id="a" title="t">x</p><p id="b">y</p>'`)
	cases := map[string]string{
		`(() => { const p = document.getElementById('a'); const r = document.evaluate('//p/@title', document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null); return r.singleNodeValue === p.getAttributeNode('title') })()`:                                                                     "true",
		`document.evaluate('string(.)', document.getElementById('a').getAttributeNode('title'), null, XPathResult.STRING_TYPE, null).stringValue`:                                                                                                                                                  "t",
		`document.evaluate('count(..)', document.getElementById('a').attributes[0], null, XPathResult.NUMBER_TYPE, null).numberValue`:                                                                                                                                                              "1",
		`(() => { const a = document.createAttribute('z'); a.value = 'v'; return document.evaluate('.', a, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue === a })()`:                                                                                                            "true",
		`(() => { const r = document.evaluate('//p', document, null, XPathResult.ORDERED_NODE_ITERATOR_TYPE, null); r.iterateNext(); document.body.appendChild(document.createElement('i')); try { r.iterateNext(); return 'no' } catch (e) { return e.name + ' ' + r.invalidIteratorState } })()`: "InvalidStateError true",
		`(() => { try { document.evaluate('//p[', document, null, 0, null); return 'no' } catch (e) { return e.name + ' ' + (e instanceof DOMException) } })()`:                                                                                                                                    "SyntaxError true",
		`(() => { try { document.evaluate('//x:p', document, null, 0, null); return 'no' } catch (e) { return e.name } })()`:                                                                                                                                                                       "NamespaceError",
		`(() => { try { document.evaluate('//p', document, null, 1, null).stringValue; return 'no' } catch (e) { return e.name } })()`:                                                                                                                                                             "TypeError",
		`(() => { try { document.evaluate('1', document, null, 7, null); return 'no' } catch (e) { return e.name } })()`:                                                                                                                                                                           "TypeError",
		`(() => { try { new XPathResult(); return 'no' } catch (e) { return e.name } })()`:                                                                                                                                                                                                         "TypeError",
		`document.evaluate('//x:p', document, (p) => p === 'x' ? 'http://www.w3.org/1999/xhtml' : null, XPathResult.NUMBER_TYPE, null).numberValue`:                                                                                                                                                "NaN",
		`document.evaluate('count(//x:p)', document, { lookupNamespaceURI: () => 'http://www.w3.org/1999/xhtml' }, 0, null).numberValue`:                                                                                                                                                           "2",
		`String(Object.prototype.toString.call(new XPathEvaluator().createExpression('1')))`:                                                                                                                                                                                                       "[object XPathExpression]",
		`document.evaluate.length + ',' + XPathResult.FIRST_ORDERED_NODE_TYPE + ',' + Object.keys(XPathResult.prototype).includes('snapshotItem')`:                                                                                                                                                 "2,9,true",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}
