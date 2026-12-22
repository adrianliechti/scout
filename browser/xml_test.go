package browser

import (
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
)

func xmlTestParse(src string) (*html.Node, *nodeMap[bool], *nodeMap[string], *xmlSyntaxError) {
	cdata, pis := &nodeMap[bool]{}, &nodeMap[string]{}
	doc, err := parseXMLTree(src, cdata, pis)
	return doc, cdata, pis, err
}

func xmlTestContext() *Context {
	return &Context{docState: &docState{fragments: &nodeMap[bool]{}}}
}

func TestXMLWellFormedness(t *testing.T) {
	bad := []string{
		"", "   ", "<a>", "<a><b>c</a>", "<a><b></a></b>", "<a/><b/>", "text<a/>", "< a/>",
		`<a b="1" b="2"/>`, "<x:a>1</x:a>", "<a>&#0;</a>", "<a><?1x?></a>", "<?1x?><a/>",
		`<?xml version="2.0"?><a/>`, `<?xml version="10.0"?><a/>`, `<?xml version=1.0?><a/>`,
		`<?xml encoding="UTF-8"?><a/>`, `<?xml version="1."?><a/>`, "<a>&undefined;</a>",
		"<![CDATA[]]><r/>", "<r/><![CDATA[ ]]>", "<r><![CDATA[unclosed</r>",
		"<a>]]></a>", "<a><!-- a -- b --></a>", `<a b="<"/>`, "<a:b:c xmlns:a='u'/>",
		`<a xmlns:p=""/>`, `<a xmlns:xmlns="u"/>`, `<a xmlns:xml="u"/>`, `<a xmlns="http://www.w3.org/2000/xmlns/"/>`,
		`<a xmlns:p="u" xmlns:q="u" p:x="1" q:x="2"/>`, `<a p:x="1"/>`, " <?xml version='1.0'?><a/>",
		"<a>\x01</a>", `<!DOCTYPE a [<!ENTITY e "&e;">]><a>&e;</a>`, `<?xml version="1.0" standalone="yes"?><!DOCTYPE a SYSTEM "a.dtd"><a>&u;</a>`,
		"<a></a><!DOCTYPE a>", "<a>&#xD800;</a>", "<a>&#x110000;</a>",
	}
	for _, src := range bad {
		if _, _, _, err := xmlTestParse(src); err == nil {
			t.Errorf("%q: parsed, want a well-formedness error", src)
		}
	}
	good := []string{
		"<a/>", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<a/>\n", "<?xml version = '1.1075' ?><a/>",
		`<?xml version="1.000" standalone="yes"?><a/>`, "\uFEFF<a/>", "<a><![CDATA[<x>]]><!-- c --><?pi d?></a><!-- trailing -->",
		`<a b="x&quot;y&apos;&lt;&#169;"/>`, `<a xml:lang="en"> </a>`,
		`<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Strict//EN" "http://www.w3.org/TR/xhtml1/DTD/xhtml1-strict.dtd"><html xmlns="http://www.w3.org/1999/xhtml"><body><p>a&nbsp;b</p></body></html>`,
		"<!DOCTYPE svg PUBLIC \"-//W3C//DTD SVG 1.1//EN\" \"http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd\" [\n\t<!ENTITY ns_svg \"http://www.w3.org/2000/svg\">\n]>\n<svg xmlns=\"&ns_svg;\"><rect/></svg>",
		"<a>\x7F</a>", `<!DOCTYPE a SYSTEM "a.dtd"><a>&undefined;</a>`, "<a\n\tb = 'c'\n/>", "<a>&#x1F600;&#65;</a>",
		`<a xmlns:xml="http://www.w3.org/XML/1998/namespace"/>`, "<!---->\n<a/>", "<?xml-stylesheet href='a.css'?><a/>",
	}
	for _, src := range good {
		if _, _, _, err := xmlTestParse(src); err != nil {
			t.Errorf("%q: %v, want well-formed", src, err)
		}
	}
}

func TestXMLParserTree(t *testing.T) {
	doc, _, _, err := xmlTestParse(`<r id="a" xmlns="urn:a" x="b" xmlns:b="urn:b"><b:c b:k="1" xml:lang="en"/><child xmlns="" xmlns:b="urn:other"><b:c/><d/></child><svg xmlns="http://www.w3.org/2000/svg"><rect/></svg><html xmlns="http://www.w3.org/1999/xhtml"><body/></html></r>`)
	if err != nil {
		t.Fatal(err)
	}
	r := documentElement(doc)
	if r.Namespace != "urn:a" || r.Data != "r" {
		t.Fatalf("root = %q in %q", r.Data, r.Namespace)
	}
	var names []string
	for _, a := range r.Attr {
		names = append(names, qualifiedAttrName(a))
	}
	if got := strings.Join(names, ","); got != "xmlns,xmlns:b,id,x" {
		t.Errorf("attribute order = %s", got)
	}
	bc := r.FirstChild
	if bc.Namespace != "urn:b" || bc.Data != "b:c" || elementLocalName(bc) != "c" {
		t.Errorf("b:c = %q in %q", bc.Data, bc.Namespace)
	}
	if len(bc.Attr) != 2 || bc.Attr[0] != (html.Attribute{Namespace: "urn:b", Key: "b:k", Val: "1"}) ||
		bc.Attr[1] != (html.Attribute{Namespace: "xml", Key: "lang", Val: "en"}) {
		t.Errorf("b:c attributes = %#v", bc.Attr)
	}
	child := bc.NextSibling
	if child.Namespace != "\x00none" {
		t.Errorf("undeclared default namespace: %q", child.Namespace)
	}
	if child.FirstChild.Namespace != "urn:other" || child.LastChild.Namespace != "\x00none" {
		t.Errorf("child namespaces = %q, %q", child.FirstChild.Namespace, child.LastChild.Namespace)
	}
	svg := child.NextSibling
	if svg.Namespace != "svg" || svg.FirstChild.Namespace != "svg" || svg.FirstChild.Data != "rect" {
		t.Errorf("svg = %q/%q", svg.Namespace, svg.FirstChild.Namespace)
	}
	xh := svg.NextSibling
	if !isTag(xh, "html") || !isTag(xh.FirstChild, "body") {
		t.Errorf("xhtml elements = %q in %q", xh.Data, xh.Namespace)
	}
}

func TestXMLParserNodes(t *testing.T) {
	src := "\uFEFF<?xml version='1.0'?><!DOCTYPE r [<!ENTITY e \"x<b>&amp;bold</b>y\"><!ENTITY q 'v&#10;w'>]><?pi  data ?><r a='&q; &#10;t'>a\r\nb&lt;<![CDATA[c\rd]]>&e;<!--k--></r>"
	doc, cdata, pis, err := xmlTestParse(src)
	if err != nil {
		t.Fatal(err)
	}
	dt := doc.FirstChild
	if dt.Type != html.DoctypeNode || dt.Data != "r" {
		t.Fatalf("doctype = %#v", dt)
	}
	pi := dt.NextSibling
	if pi.Type != html.RawNode || pis.get(pi) != "pi" || pi.Data != "data " {
		t.Errorf("pi = %q %q", pis.get(pi), pi.Data)
	}
	r := pi.NextSibling
	if v := r.Attr[0].Val; v != "v w \nt" {
		t.Errorf("normalized attribute = %q", v)
	}
	var got []string
	for n := r.FirstChild; n != nil; n = n.NextSibling {
		switch {
		case cdata.get(n):
			got = append(got, "cdata:"+n.Data)
		case n.Type == html.TextNode:
			got = append(got, "text:"+n.Data)
		case n.Type == html.ElementNode:
			got = append(got, "elem:"+n.Data+"="+textContent(n))
		case n.Type == html.CommentNode:
			got = append(got, "comment:"+n.Data)
		}
	}
	want := "text:a\nb<|cdata:c\nd|text:x|elem:b=&bold|text:y|comment:k"
	if s := strings.Join(got, "|"); s != want {
		t.Errorf("children = %q, want %q", s, want)
	}

	// HTML named references are declared by XHTML public identifiers only.
	doc, _, _, err = xmlTestParse(`<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Strict//EN" "x"><p>a&nbsp;b&notit;</p>`)
	if err != nil {
		t.Fatal(err)
	}
	if got := textContent(documentElement(doc)); got != "a b" {
		t.Errorf("XHTML entities: %q", got)
	}
}

func TestXMLErrorDocument(t *testing.T) {
	src := "<a>\n<b></a>"
	doc, _, _, err := xmlTestParse(src)
	if err == nil {
		t.Fatal("want an error")
	}
	if err.line != 2 || err.col != 4 {
		t.Errorf("error at %d:%d, want 2:4", err.line, err.col)
	}
	xmlErrorDocument(doc, src, err, "about:blank")
	root := documentElement(doc)
	if doc.FirstChild != root || root.NextSibling != nil || root.Data != "parsererror" || root.Namespace != nsParserError {
		t.Fatalf("error document root = %#v", root)
	}
	if !strings.Contains(textContent(root), "mismatched tag") {
		t.Errorf("error text = %q", textContent(root))
	}
}

func TestXMLSerializer(t *testing.T) {
	c := xmlTestContext()
	roundTrip := []string{
		`<root a="1"><item/><x>t &amp; u</x><?pi data?><!-- k --><![CDATA[c<d]]></root>`,
		`<r xmlns="urn:a" xmlns:b="urn:b" id="a" x="b"><b:c/><child xmlns="" xmlns:b="urn:other"><b:c/></child></r>`,
		`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="#a"/></svg>`,
		`<html xmlns="http://www.w3.org/1999/xhtml"><head/><body><br /><p></p></body></html>`,
		`<a xml:lang="en" b="&quot;&lt;&amp;&gt;&#10;&#9;">&lt;&gt;</a>`,
	}
	for _, src := range roundTrip {
		doc, err := parseXMLTree(src, &c.cdata, &c.piTarget)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		got, serr := c.xmlSerialize(doc, false)
		if serr != nil || got != strings.ReplaceAll(src, "<head/>", "<head></head>") {
			t.Errorf("serialize(%s) = %s, %v", src, got, serr)
		}
	}

	// Namespace fixup on trees built without declarations.
	el := func(ns, qname string) *html.Node {
		return newXMLElement(ns, qname[strings.IndexByte(qname, ':')+1:], qname)
	}
	r := el("", "r")
	a := el("urn:p", "p:a")
	r.AppendChild(a)
	a.AppendChild(el("urn:p", "p:b"))
	a.AppendChild(el("urn:q", "c"))
	a.Attr = []html.Attribute{{Namespace: "urn:z", Key: "z", Val: "1"}, {Namespace: "urn:p", Key: "p:y", Val: "2"}}
	div := &html.Node{Type: html.ElementNode, Data: "div"}
	div.AppendChild(&html.Node{Type: html.ElementNode, Data: "img"})
	r.AppendChild(div)
	got, _ := c.xmlSerialize(r, false)
	want := `<r><p:a xmlns:p="urn:p" xmlns:ns1="urn:z" ns1:z="1" p:y="2"><p:b/><c xmlns="urn:q"/></p:a>` +
		`<div xmlns="http://www.w3.org/1999/xhtml"><img /></div></r>`
	if got != want {
		t.Errorf("fixup:\n got %s\nwant %s", got, want)
	}

	// Well-formedness checks.
	bad := &html.Node{Type: html.CommentNode, Data: "a--b"}
	if _, err := c.xmlSerialize(bad, true); err == nil {
		t.Error("comment with -- serialized as well-formed")
	}
	if s, err := c.xmlSerialize(bad, false); err != nil || s != "<!--a--b-->" {
		t.Errorf("lenient comment = %q, %v", s, err)
	}
}

func TestXMLDOMParserJS(t *testing.T) {
	_, p := newTestPage(t)
	cases := map[string]string{
		`new DOMParser().parseFromString('<a/>', 'image/svg+xml').contentType`:                                                                                                                                                                                                              "image/svg+xml",
		`new DOMParser().parseFromString('<a>', 'text/xml').documentElement.namespaceURI`:                                                                                                                                                                                                   nsParserError,
		`new DOMParser().parseFromString('<a xmlns="http://www.w3.org/2000/svg"/>', 'text/xml').documentElement instanceof SVGElement`:                                                                                                                                                      "true",
		`new XMLSerializer().serializeToString(new DOMParser().parseFromString('<r xmlns:p="urn:p"><p:a p:b="1"/></r>', 'text/xml'))`:                                                                                                                                                       `<r xmlns:p="urn:p"><p:a p:b="1"/></r>`,
		`new DOMParser().parseFromString('<r xmlns:p="urn:p" p:b="1"/>', 'text/xml').documentElement.getAttributeNS('urn:p', 'b')`:                                                                                                                                                          "1",
		`document.implementation.createDocument('http://www.w3.org/1999/xhtml', 'html').contentType`:                                                                                                                                                                                        "application/xhtml+xml",
		`new XMLSerializer().serializeToString(document.implementation.createDocument(null, 'r').documentElement)`:                                                                                                                                                                          "<r/>",
		`(() => { const d = document.implementation.createDocument(null, 'r'); d.documentElement.appendChild(d.createElement('c')); return new XMLSerializer().serializeToString(d) })()`:                                                                                                   "<r><c/></r>",
		`new DOMParser().parseFromString('<r xmlns:p="urn:p"><a/></r>', 'text/xml').documentElement.firstChild.lookupNamespaceURI('p')`:                                                                                                                                                     "urn:p",
		`Array.from(new DOMParser().parseFromString('<r xmlns="urn:a" xmlns:p="urn:p" p:b="1" xml:lang="en" c="2"/>', 'text/xml').documentElement.attributes, a => a.namespaceURI + '|' + a.prefix + '|' + a.localName).join(' ')`:                                                          "http://www.w3.org/2000/xmlns/|null|xmlns http://www.w3.org/2000/xmlns/|xmlns|p urn:p|p|b http://www.w3.org/XML/1998/namespace|xml|lang null|null|c",
		`(() => { const d = new DOMParser().parseFromString('<r xmlns="urn:r" xmlns:p="urn:p"/>', 'text/xml'); d.documentElement.innerHTML = '<p:x/><y>&amp;</y>'; const e = d.documentElement; return e.firstChild.namespaceURI + ' ' + e.lastChild.namespaceURI + ' ' + e.innerHTML })()`: `urn:p urn:r <p:x xmlns:p="urn:p"/><y xmlns="urn:r">&amp;</y>`,
		`(() => { const d = new DOMParser().parseFromString('<r/>', 'text/xml'); try { d.documentElement.innerHTML = '<a>'; return 'no error' } catch (e) { return e.name } })()`:                                                                                                           "SyntaxError",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}
