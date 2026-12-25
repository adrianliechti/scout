package browser

// A namespace-aware XML 1.0 parser (XML 1.0 fifth edition + Namespaces in
// XML 1.0) building x/net/html trees, used by DOMParser and XHR.
//
// Node model (shared with the rest of the engine):
//   - elements: Namespace "" (XHTML, Data = local name), "svg", "math", the
//     namespace URI, or "\x00none" (null namespace); Data is the qualified
//     name for non-XHTML elements.
//   - attributes: xmlns="..." is {Key: "xmlns"} (as the HTML parser stores it),
//     xmlns:p is {Namespace: "xmlns", Key: p}, xml:* is {Namespace: "xml"},
//     xlink:* is {Namespace: "xlink"}, other prefixed attributes keep their
//     qualified name as Key with the namespace URI as Namespace.
//   - CDATA sections are text nodes marked in c.cdata; processing
//     instructions are RawNodes whose target is in c.piTarget.

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

const (
	nsParserError = "http://www.mozilla.org/newlayout/xml/parsererror.xml"
	nsXLinkURI    = "http://www.w3.org/1999/xlink"
)

// xmlSyntaxError is a well-formedness or namespace error.
type xmlSyntaxError struct {
	msg       string
	pos       int // byte offset in the (normalized) source
	line, col int
}

func (e *xmlSyntaxError) Error() string {
	return fmt.Sprintf("%s (line %d, column %d)", e.msg, e.line, e.col)
}

type xmlEntityDecl struct {
	value    string
	external bool
}

type xmlBinding struct{ prefix, uri string }

// xmlFrame is an open element.
type xmlFrame struct {
	node  *html.Node
	qname string
	nbind int // len(bindings) before the element's declarations
}

// xmlShared is the state shared by a parser and the sub-parsers it runs on
// entity replacement texts.
type xmlShared struct {
	src      string // the whole (normalized) document, for error positions
	doc      *html.Node
	cdata    *nodeMap[bool]
	pis      *nodeMap[string]
	bindings []xmlBinding
	entities map[string]xmlEntityDecl
	// dtdIncomplete: the document has an external subset or parameter entity
	// references, so an undeclared entity is not a well-formedness error.
	dtdIncomplete bool
	htmlEntities  bool // an XHTML public identifier: the HTML entities are declared
	standalone    bool
	expanding     map[string]bool
	budget        int // characters of entity expansion left
	text          strings.Builder
	textParent    *html.Node
}

type xmlParser struct {
	s      string
	pos    int
	sh     *xmlShared
	sub    bool // parsing an entity's replacement text
	refPos int  // for sub-parsers: position of the reference in sh.src
	// frag: parsing a fragment's content (the bottom of the stack is the
	// context element, closed by the end of input).
	frag bool
}

// xhtmlPublicIDs are the public identifiers for which the HTML standard's XML
// parser uses a DTD declaring the HTML named character references.
var xhtmlPublicIDs = map[string]bool{
	"-//W3C//DTD XHTML 1.0 Transitional//EN":                 true,
	"-//W3C//DTD XHTML 1.1//EN":                              true,
	"-//W3C//DTD XHTML 1.0 Strict//EN":                       true,
	"-//W3C//DTD XHTML 1.0 Frameset//EN":                     true,
	"-//W3C//DTD XHTML Basic 1.0//EN":                        true,
	"-//W3C//DTD XHTML 1.1 plus MathML 2.0//EN":              true,
	"-//W3C//DTD XHTML 1.1 plus MathML 2.0 plus SVG 1.1//EN": true,
	"-//W3C//DTD MathML 2.0//EN":                             true,
	"-//WAPFORUM//DTD XHTML Mobile 1.0//EN":                  true,
	"-//WAPFORUM//DTD XHTML Mobile 1.1//EN":                  true,
	"-//WAPFORUM//DTD XHTML Mobile 1.2//EN":                  true,
}

// parseXMLTree parses src into a new document node. CDATA sections and
// processing-instruction targets are recorded in cdata and pis. On a
// well-formedness error the partial tree is returned with the error.
func parseXMLTree(src string, cdata *nodeMap[bool], pis *nodeMap[string]) (doc *html.Node, err *xmlSyntaxError) {
	src = strings.TrimPrefix(src, "\uFEFF")
	if strings.IndexByte(src, '\r') >= 0 {
		src = strings.ReplaceAll(src, "\r\n", "\n")
		src = strings.ReplaceAll(src, "\r", "\n")
	}
	doc = &html.Node{Type: html.DocumentNode}
	sh := &xmlShared{
		src: src, doc: doc, cdata: cdata, pis: pis,
		bindings:  []xmlBinding{{"xml", nsXML}},
		entities:  map[string]xmlEntityDecl{},
		expanding: map[string]bool{},
		budget:    4 << 20,
	}
	p := &xmlParser{s: src, sh: sh}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*xmlSyntaxError)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	p.document()
	return doc, nil
}

// ---------------------------------------------------------------- errors and input

func (p *xmlParser) fail(format string, args ...any) {
	p.failAt(p.pos, format, args...)
}

func (p *xmlParser) failAt(pos int, format string, args ...any) {
	if p.sub {
		pos = p.refPos
	}
	src := p.sh.src
	if pos > len(src) {
		pos = len(src)
	}
	line := 1 + strings.Count(src[:pos], "\n")
	ls := strings.LastIndexByte(src[:pos], '\n') + 1
	col := 1 + utf8.RuneCountInString(src[ls:pos])
	panic(&xmlSyntaxError{msg: fmt.Sprintf(format, args...), pos: pos, line: line, col: col})
}

func (p *xmlParser) eof() bool { return p.pos >= len(p.s) }

func (p *xmlParser) has(prefix string) bool { return strings.HasPrefix(p.s[p.pos:], prefix) }

func (p *xmlParser) expect(lit string) {
	if !p.has(lit) {
		if p.eof() {
			p.fail("unclosed token")
		}
		p.fail("not well-formed (invalid token)")
	}
	p.pos += len(lit)
}

func xmlIsSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// skipSpace skips S and reports whether there was any.
func (p *xmlParser) skipSpace() bool {
	start := p.pos
	for p.pos < len(p.s) && xmlIsSpace(p.s[p.pos]) {
		p.pos++
	}
	return p.pos > start
}

func (p *xmlParser) requireSpace() {
	if !p.skipSpace() {
		if p.eof() {
			p.fail("unclosed token")
		}
		p.fail("not well-formed (invalid token)")
	}
}

// xmlIsChar reports whether r matches the Char production.
func xmlIsChar(r rune) bool {
	switch {
	case r == 0x9 || r == 0xA || r == 0xD:
		return true
	case r < 0x20:
		return false
	case r <= 0xD7FF:
		return true
	case r < 0xE000:
		return false
	case r <= 0xFFFD:
		return true
	case r < 0x10000:
		return false
	}
	return r <= 0x10FFFF
}

func xmlNameStartChar(r rune) bool {
	switch {
	case r < 0x80:
		return r == ':' || r == '_' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z')
	case r >= 0xC0 && r <= 0xD6, r >= 0xD8 && r <= 0xF6, r >= 0xF8 && r <= 0x2FF,
		r >= 0x370 && r <= 0x37D, r >= 0x37F && r <= 0x1FFF, r >= 0x200C && r <= 0x200D,
		r >= 0x2070 && r <= 0x218F, r >= 0x2C00 && r <= 0x2FEF, r >= 0x3001 && r <= 0xD7FF,
		r >= 0xF900 && r <= 0xFDCF, r >= 0xFDF0 && r <= 0xFFFD, r >= 0x10000 && r <= 0xEFFFF:
		return true
	}
	return false
}

func xmlNameChar(r rune) bool {
	if xmlNameStartChar(r) {
		return true
	}
	switch {
	case r < 0x80:
		return r == '-' || r == '.' || ('0' <= r && r <= '9')
	case r == 0xB7, r >= 0x300 && r <= 0x36F, r >= 0x203F && r <= 0x2040:
		return true
	}
	return false
}

// xmlIsName reports whether s matches the Name production.
func xmlIsName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == utf8.RuneError {
			return false
		}
		if i == 0 && !xmlNameStartChar(r) || !xmlNameChar(r) {
			return false
		}
	}
	return true
}

// xmlIsQName reports whether s is a Name with at most one colon, not at
// either end.
func xmlIsQName(s string) bool {
	if !xmlIsName(s) {
		return false
	}
	i := strings.IndexByte(s, ':')
	return i < 0 || (i > 0 && i < len(s)-1 && strings.IndexByte(s[i+1:], ':') < 0)
}

// checkChars fails unless every character of s (found at pos) is a Char.
func (p *xmlParser) checkChars(s string, pos int) {
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 {
			if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
				p.failAt(pos+i, "not well-formed (invalid token)")
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || !xmlIsChar(r) {
			p.failAt(pos+i, "not well-formed (invalid token)")
		}
		i += size
	}
}

// name reads a Name.
func (p *xmlParser) name() string {
	start := p.pos
	for p.pos < len(p.s) {
		b := p.s[p.pos]
		if b < 0x80 {
			ok := ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || b == '_' || b == ':'
			if p.pos > start {
				ok = ok || ('0' <= b && b <= '9') || b == '-' || b == '.'
			}
			if !ok {
				break
			}
			p.pos++
			continue
		}
		r, size := utf8.DecodeRuneInString(p.s[p.pos:])
		if r == utf8.RuneError && size == 1 {
			break
		}
		if p.pos == start && !xmlNameStartChar(r) || p.pos > start && !xmlNameChar(r) {
			break
		}
		p.pos += size
	}
	if p.pos == start {
		if p.eof() {
			p.fail("unclosed token")
		}
		p.fail("not well-formed (invalid token)")
	}
	return p.s[start:p.pos]
}

// splitQName splits a qualified name read at pos, failing on a name that
// isn't a QName.
func (p *xmlParser) splitQName(name string, pos int) (prefix, local string) {
	if !xmlIsQName(name) {
		p.failAt(pos, "not well-formed (invalid token)")
	}
	if i := strings.IndexByte(name, ':'); i > 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}

// quoted reads a quoted literal without interpreting it.
func (p *xmlParser) quoted() string {
	if p.eof() {
		p.fail("unclosed token")
	}
	q := p.s[p.pos]
	if q != '"' && q != '\'' {
		p.fail("not well-formed (invalid token)")
	}
	end := strings.IndexByte(p.s[p.pos+1:], q)
	if end < 0 {
		p.fail("unclosed token")
	}
	v := p.s[p.pos+1 : p.pos+1+end]
	p.checkChars(v, p.pos+1)
	p.pos += end + 2
	return v
}

// ---------------------------------------------------------------- tree building

func (p *xmlParser) flushText() {
	sh := p.sh
	if sh.text.Len() > 0 && sh.textParent != nil {
		sh.textParent.AppendChild(newText(sh.text.String()))
	}
	sh.text.Reset()
	sh.textParent = nil
}

func (p *xmlParser) appendText(parent *html.Node, s string) {
	sh := p.sh
	if sh.textParent != parent {
		p.flushText()
		sh.textParent = parent
	}
	sh.text.WriteString(s)
}

func (p *xmlParser) appendChild(parent, n *html.Node) {
	p.flushText()
	parent.AppendChild(n)
}

func (p *xmlParser) lookupPrefix(prefix string) (string, bool) {
	b := p.sh.bindings
	for i := len(b) - 1; i >= 0; i-- {
		if b[i].prefix == prefix {
			return b[i].uri, b[i].uri != ""
		}
	}
	return "", false
}

// newXMLElement creates an element in the engine's node model.
func newXMLElement(uri, local, qname string) *html.Node {
	switch uri {
	case nsHTML:
		return &html.Node{Type: html.ElementNode, Data: local, DataAtom: atom.Lookup([]byte(local))}
	case nsSVG:
		return &html.Node{Type: html.ElementNode, Data: qname, Namespace: "svg", DataAtom: atom.Lookup([]byte(qname))}
	case nsMathML:
		return &html.Node{Type: html.ElementNode, Data: qname, Namespace: "math", DataAtom: atom.Lookup([]byte(qname))}
	case "":
		return &html.Node{Type: html.ElementNode, Data: qname, Namespace: "\x00none"}
	}
	return &html.Node{Type: html.ElementNode, Data: qname, Namespace: uri}
}

// ---------------------------------------------------------------- document

func (p *xmlParser) document() {
	if p.has("<?xml") && len(p.s) > 5 && xmlIsSpace(p.s[5]) {
		p.xmlDecl()
	}
	p.misc(true)
	if p.eof() {
		p.fail("no root element found")
	}
	if p.s[p.pos] != '<' {
		p.fail("syntax error")
	}
	p.root()
	p.misc(false)
	if !p.eof() {
		p.fail("junk after document element")
	}
}

// misc reads Misc* (and, in the prolog, the doctype declaration).
func (p *xmlParser) misc(prolog bool) {
	for {
		p.skipSpace()
		switch {
		case p.eof():
			return
		case p.has("<!--"):
			p.comment(p.sh.doc)
		case p.has("<?"):
			p.pi(p.sh.doc)
		case prolog && p.has("<!DOCTYPE"):
			for ch := p.sh.doc.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.DoctypeNode {
					p.fail("syntax error")
				}
			}
			p.doctype()
		case prolog && p.has("<!"):
			p.fail("syntax error")
		case !prolog:
			p.fail("junk after document element")
		default:
			return
		}
	}
}

func (p *xmlParser) xmlDecl() {
	p.pos += 5
	p.requireSpace()
	if !p.has("version") {
		p.fail("XML declaration not well-formed")
	}
	p.pos += 7
	p.eq()
	v := p.quoted()
	if !xmlValidVersion(v) {
		p.fail("XML declaration not well-formed")
	}
	sp := p.skipSpace()
	if sp && p.has("encoding") {
		p.pos += 8
		p.eq()
		if !xmlValidEncName(p.quoted()) {
			p.fail("XML declaration not well-formed")
		}
		sp = p.skipSpace()
	}
	if sp && p.has("standalone") {
		p.pos += 10
		p.eq()
		switch p.quoted() {
		case "yes":
			p.sh.standalone = true
		case "no":
		default:
			p.fail("XML declaration not well-formed")
		}
		p.skipSpace()
	}
	if !p.has("?>") {
		p.fail("XML declaration not well-formed")
	}
	p.pos += 2
}

func (p *xmlParser) eq() {
	p.skipSpace()
	p.expect("=")
	p.skipSpace()
}

// xmlValidVersion: VersionNum ::= '1.' [0-9]+
func xmlValidVersion(v string) bool {
	if len(v) < 3 || v[:2] != "1." {
		return false
	}
	for i := 2; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// xmlValidEncName: EncName ::= [A-Za-z] ([A-Za-z0-9._] | '-')*
func xmlValidEncName(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		b := v[i]
		alpha := ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
		if i == 0 && !alpha || i > 0 && !alpha && !('0' <= b && b <= '9') && b != '.' && b != '_' && b != '-' {
			return false
		}
	}
	return true
}

func (p *xmlParser) comment(parent *html.Node) {
	start := p.pos
	p.pos += 4
	end := strings.Index(p.s[p.pos:], "--")
	if end < 0 {
		p.failAt(start, "unclosed token")
	}
	data := p.s[p.pos : p.pos+end]
	p.checkChars(data, p.pos)
	p.pos += end + 2
	if !p.has(">") {
		p.fail("not well-formed (invalid token)")
	}
	p.pos++
	if parent != nil {
		p.appendChild(parent, &html.Node{Type: html.CommentNode, Data: data})
	}
}

func (p *xmlParser) pi(parent *html.Node) {
	start := p.pos
	p.pos += 2
	target := p.name()
	if strings.EqualFold(target, "xml") {
		p.failAt(start, "XML or text declaration not at start of entity")
	}
	if strings.IndexByte(target, ':') >= 0 {
		p.failAt(start+2, "not well-formed (invalid token)")
	}
	data := ""
	if p.has("?>") {
		p.pos += 2
	} else {
		p.requireSpace()
		end := strings.Index(p.s[p.pos:], "?>")
		if end < 0 {
			p.failAt(start, "unclosed token")
		}
		data = p.s[p.pos : p.pos+end]
		p.checkChars(data, p.pos)
		p.pos += end + 2
	}
	if parent != nil {
		n := &html.Node{Type: html.RawNode, Data: data}
		p.sh.pis.set(n, target)
		p.appendChild(parent, n)
	}
}

func (p *xmlParser) cdataSection(parent *html.Node) {
	start := p.pos
	p.pos += 9
	end := strings.Index(p.s[p.pos:], "]]>")
	if end < 0 {
		p.failAt(start, "unclosed CDATA section")
	}
	data := p.s[p.pos : p.pos+end]
	p.checkChars(data, p.pos)
	p.pos += end + 3
	n := newText(data)
	p.sh.cdata.set(n, true)
	p.appendChild(parent, n)
}

// ---------------------------------------------------------------- doctype

func (p *xmlParser) doctype() {
	p.pos += 9
	p.requireSpace()
	name := p.name()
	sp := p.skipSpace()
	var attrs []html.Attribute
	switch {
	case p.has("PUBLIC"):
		if !sp {
			p.fail("not well-formed (invalid token)")
		}
		p.pos += 6
		p.requireSpace()
		pub := p.pubidLiteral()
		p.requireSpace()
		sys := p.quoted()
		attrs = []html.Attribute{{Key: "public", Val: pub}, {Key: "system", Val: sys}}
		p.sh.dtdIncomplete = true
		p.sh.htmlEntities = xhtmlPublicIDs[pub]
		p.skipSpace()
	case p.has("SYSTEM"):
		if !sp {
			p.fail("not well-formed (invalid token)")
		}
		p.pos += 6
		p.requireSpace()
		attrs = []html.Attribute{{Key: "system", Val: p.quoted()}}
		p.sh.dtdIncomplete = true
		p.skipSpace()
	}
	if p.has("[") {
		p.pos++
		p.internalSubset()
		p.skipSpace()
	}
	p.expect(">")
	p.appendChild(p.sh.doc, &html.Node{Type: html.DoctypeNode, Data: name, Attr: attrs})
}

func (p *xmlParser) pubidLiteral() string {
	start := p.pos
	v := p.quoted()
	for i := 0; i < len(v); i++ {
		b := v[i]
		if !(('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9') ||
			strings.IndexByte(" \r\n-'()+,./:=?;!*#@$_%", b) >= 0) {
			p.failAt(start+1+i, "not well-formed (invalid token)")
		}
	}
	return v
}

func (p *xmlParser) internalSubset() {
	for {
		p.skipSpace()
		switch {
		case p.eof():
			p.fail("unclosed token")
		case p.s[p.pos] == ']':
			p.pos++
			return
		case p.has("<!--"):
			p.comment(nil)
		case p.has("<?"):
			p.pi(nil)
		case p.s[p.pos] == '%':
			p.pos++
			p.name()
			p.expect(";")
			p.sh.dtdIncomplete = true
		case p.has("<!ENTITY"):
			p.entityDecl()
		case p.has("<!ELEMENT"), p.has("<!ATTLIST"), p.has("<!NOTATION"):
			p.skipMarkupDecl()
		default:
			p.fail("syntax error")
		}
	}
}

// skipMarkupDecl skips a declaration up to its closing '>', honoring quotes.
func (p *xmlParser) skipMarkupDecl() {
	start := p.pos
	for p.pos < len(p.s) {
		switch b := p.s[p.pos]; b {
		case '>':
			p.pos++
			return
		case '"', '\'':
			end := strings.IndexByte(p.s[p.pos+1:], b)
			if end < 0 {
				p.failAt(start, "unclosed token")
			}
			p.pos += end + 2
		default:
			p.pos++
		}
	}
	p.failAt(start, "unclosed token")
}

func (p *xmlParser) entityDecl() {
	p.pos += 8
	p.requireSpace()
	pe := false
	if p.has("%") {
		pe = true
		p.pos++
		p.requireSpace()
	}
	name := p.name()
	p.requireSpace()
	var decl xmlEntityDecl
	if !p.eof() && (p.s[p.pos] == '"' || p.s[p.pos] == '\'') {
		decl.value = p.entityValue()
	} else {
		switch {
		case p.has("SYSTEM"):
			p.pos += 6
			p.requireSpace()
			p.quoted()
		case p.has("PUBLIC"):
			p.pos += 6
			p.requireSpace()
			p.pubidLiteral()
			p.requireSpace()
			p.quoted()
		default:
			p.fail("syntax error")
		}
		decl.external = true
		if sp := p.skipSpace(); sp && !pe && p.has("NDATA") {
			p.pos += 5
			p.requireSpace()
			p.name()
		}
	}
	p.skipSpace()
	p.expect(">")
	if pe {
		return
	}
	if _, dup := p.sh.entities[name]; !dup {
		p.sh.entities[name] = decl
	}
}

// entityValue reads an EntityValue, expanding character references (general
// entity references are expanded where the entity is used).
func (p *xmlParser) entityValue() string {
	q := p.s[p.pos]
	p.pos++
	var b strings.Builder
	for {
		if p.eof() {
			p.fail("unclosed token")
		}
		c := p.s[p.pos]
		switch {
		case c == q:
			p.pos++
			return b.String()
		case c == '%':
			p.fail("illegal parameter entity reference")
		case c == '&' && p.has("&#"):
			b.WriteRune(p.charRef())
		case c == '&':
			start := p.pos
			p.pos++
			p.name()
			p.expect(";")
			b.WriteString(p.s[start:p.pos])
		default:
			start := p.pos
			for p.pos < len(p.s) && p.s[p.pos] != q && p.s[p.pos] != '%' && p.s[p.pos] != '&' {
				p.pos++
			}
			p.checkChars(p.s[start:p.pos], start)
			b.WriteString(p.s[start:p.pos])
		}
	}
}

// charRef reads '&#' [0-9]+ ';' or '&#x' [0-9a-fA-F]+ ';'.
func (p *xmlParser) charRef() rune {
	start := p.pos
	p.pos += 2
	hex := false
	if p.has("x") {
		hex = true
		p.pos++
	}
	var r rune
	digits := 0
	for p.pos < len(p.s) {
		b := p.s[p.pos]
		var d rune
		switch {
		case '0' <= b && b <= '9':
			d = rune(b - '0')
		case hex && 'a' <= b && b <= 'f':
			d = rune(b-'a') + 10
		case hex && 'A' <= b && b <= 'F':
			d = rune(b-'A') + 10
		default:
			d = -1
		}
		if d < 0 {
			break
		}
		if hex {
			r = r*16 + d
		} else {
			r = r*10 + d
		}
		if r > 0x10FFFF {
			r = 0x110000
		}
		digits++
		p.pos++
	}
	if digits == 0 || !p.has(";") {
		p.failAt(start, "not well-formed (invalid token)")
	}
	p.pos++
	if !xmlIsChar(r) {
		p.failAt(start, "reference to invalid character number")
	}
	return r
}

// ---------------------------------------------------------------- elements

func (p *xmlParser) root() {
	var stack []*xmlFrame
	p.startTag(p.sh.doc, &stack)
	if len(stack) > 0 {
		p.content(&stack)
	}
}

type xmlRawAttr struct {
	name, value string
	pos         int
}

// startTag reads a start tag or empty-element tag, appends the element to
// parent and, unless it is empty, pushes it on stack.
func (p *xmlParser) startTag(parent *html.Node, stack *[]*xmlFrame) {
	start := p.pos
	p.pos++
	qname := p.name()
	var attrs []xmlRawAttr
	for {
		sp := p.skipSpace()
		if p.eof() {
			p.failAt(start, "unclosed token")
		}
		if c := p.s[p.pos]; c == '>' || c == '/' {
			break
		}
		if !sp {
			p.fail("not well-formed (invalid token)")
		}
		apos := p.pos
		an := p.name()
		p.eq()
		v := p.attValue()
		for _, a := range attrs {
			if a.name == an {
				p.failAt(apos, "duplicate attribute")
			}
		}
		attrs = append(attrs, xmlRawAttr{an, v, apos})
	}
	empty := false
	if p.s[p.pos] == '/' {
		p.pos++
		empty = true
	}
	p.expect(">")

	// Namespace declarations.
	sh := p.sh
	nbind := len(sh.bindings)
	for _, a := range attrs {
		if a.name == "xmlns" {
			if a.value == nsXML || a.value == nsXMLNS {
				p.failAt(a.pos, "reserved namespace bound to the default namespace")
			}
			sh.bindings = append(sh.bindings, xmlBinding{"", a.value})
			continue
		}
		pfx, ok := strings.CutPrefix(a.name, "xmlns:")
		if !ok {
			continue
		}
		p.splitQName(a.name, a.pos)
		switch {
		case pfx == "xmlns":
			p.failAt(a.pos, "reserved prefix (xmlns) must not be declared or undeclared")
		case pfx == "xml" && a.value != nsXML:
			p.failAt(a.pos, "reserved prefix (xml) must not be undeclared or bound to another namespace name")
		case pfx != "xml" && (a.value == nsXML || a.value == nsXMLNS):
			p.failAt(a.pos, "reserved namespace must not be bound to a prefix")
		case a.value == "":
			p.failAt(a.pos, "must not undeclare prefix")
		}
		sh.bindings = append(sh.bindings, xmlBinding{pfx, a.value})
	}

	prefix, local := p.splitQName(qname, start+1)
	uri, ok := p.lookupPrefix(prefix)
	if prefix != "" && !ok {
		p.failAt(start+1, "unbound prefix")
	}
	n := newXMLElement(uri, local, qname)

	// Attributes: namespace declarations first, then the rest, each in
	// source order.
	type expanded struct{ ns, local string }
	var seen []expanded
	for pass := 0; pass < 2; pass++ {
		for _, a := range attrs {
			decl := a.name == "xmlns" || strings.HasPrefix(a.name, "xmlns:")
			if decl != (pass == 0) {
				continue
			}
			switch {
			case a.name == "xmlns":
				n.Attr = append(n.Attr, html.Attribute{Key: "xmlns", Val: a.value})
			case decl:
				n.Attr = append(n.Attr, html.Attribute{Namespace: "xmlns", Key: a.name[6:], Val: a.value})
			default:
				ap, al := p.splitQName(a.name, a.pos)
				if ap == "" {
					n.Attr = append(n.Attr, html.Attribute{Key: a.name, Val: a.value})
					continue
				}
				auri, ok := p.lookupPrefix(ap)
				if !ok {
					p.failAt(a.pos, "unbound prefix")
				}
				for _, e := range seen {
					if e.ns == auri && e.local == al {
						p.failAt(a.pos, "duplicate attribute")
					}
				}
				seen = append(seen, expanded{auri, al})
				switch {
				case auri == nsXML:
					n.Attr = append(n.Attr, html.Attribute{Namespace: "xml", Key: al, Val: a.value})
				case auri == nsXLinkURI && ap == "xlink":
					n.Attr = append(n.Attr, html.Attribute{Namespace: "xlink", Key: al, Val: a.value})
				default:
					n.Attr = append(n.Attr, html.Attribute{Namespace: auri, Key: a.name, Val: a.value})
				}
			}
		}
	}
	p.appendChild(parent, n)
	if empty {
		sh.bindings = sh.bindings[:nbind]
		return
	}
	*stack = append(*stack, &xmlFrame{node: n, qname: qname, nbind: nbind})
}

// attValue reads a quoted attribute value, normalizing it.
func (p *xmlParser) attValue() string {
	if p.eof() {
		p.fail("unclosed token")
	}
	q := p.s[p.pos]
	if q != '"' && q != '\'' {
		p.fail("not well-formed (invalid token)")
	}
	end := strings.IndexByte(p.s[p.pos+1:], q)
	if end < 0 {
		p.fail("unclosed token")
	}
	raw := p.s[p.pos+1 : p.pos+1+end]
	p.pos++
	var b strings.Builder
	p.normalizeAtt(&b, raw)
	p.pos++ // closing quote
	return b.String()
}

// normalizeAtt appends the normalized value of raw (which starts at p.pos)
// to b, leaving p.pos after it.
func (p *xmlParser) normalizeAtt(b *strings.Builder, raw string) {
	end := p.pos + len(raw)
	for p.pos < end {
		c := p.s[p.pos]
		switch {
		case c == '<':
			p.fail("not well-formed (invalid token)")
		case c == '\t' || c == '\n' || c == '\r':
			b.WriteByte(' ')
			p.pos++
		case c == '&':
			p.attRef(b)
		default:
			start := p.pos
			for p.pos < end {
				c := p.s[p.pos]
				if c == '<' || c == '&' || c == '\t' || c == '\n' || c == '\r' {
					break
				}
				p.pos++
			}
			p.checkChars(p.s[start:p.pos], start)
			b.WriteString(p.s[start:p.pos])
		}
	}
}

// predefinedEntity returns the replacement of the five predefined entities.
func predefinedEntity(name string) (string, bool) {
	switch name {
	case "lt":
		return "<", true
	case "gt":
		return ">", true
	case "amp":
		return "&", true
	case "apos":
		return "'", true
	case "quot":
		return "\"", true
	}
	return "", false
}

// htmlNamedEntity resolves an HTML named character reference exactly (no
// legacy prefix matching).
func htmlNamedEntity(name string) (string, bool) {
	ref := "&" + name + ";"
	v := html.UnescapeString(ref)
	if v == ref || (strings.HasSuffix(v, ";") && name != "semi") {
		return "", false
	}
	return v, true
}

// entityRef reads '&' Name ';' and resolves it. It returns the text for
// predefined and HTML entities, or the declaration of a declared entity;
// skip is set for references that expand to nothing.
func (p *xmlParser) entityRef() (name, text string, decl *xmlEntityDecl, skip bool) {
	start := p.pos
	p.pos++
	name = p.name()
	if !p.has(";") {
		p.failAt(start, "not well-formed (invalid token)")
	}
	p.pos++
	if v, ok := predefinedEntity(name); ok {
		return name, v, nil, false
	}
	if d, ok := p.sh.entities[name]; ok {
		return name, "", &d, false
	}
	if p.sh.htmlEntities {
		if v, ok := htmlNamedEntity(name); ok {
			return name, v, nil, false
		}
	}
	if !p.sh.dtdIncomplete || p.sh.standalone {
		p.failAt(start, "undefined entity")
	}
	return name, "", nil, true
}

// subParser returns a parser for an entity's replacement text.
func (p *xmlParser) subParser(name, value string, refPos int) *xmlParser {
	sh := p.sh
	if sh.expanding[name] {
		p.failAt(refPos, "recursive entity reference")
	}
	sh.budget -= len(value)
	if sh.budget < 0 {
		p.failAt(refPos, "entity expansion limit exceeded")
	}
	if p.sub {
		refPos = p.refPos
	}
	return &xmlParser{s: value, sh: sh, sub: true, refPos: refPos}
}

func (p *xmlParser) attRef(b *strings.Builder) {
	start := p.pos
	if p.has("&#") {
		b.WriteRune(p.charRef())
		return
	}
	name, text, decl, skip := p.entityRef()
	switch {
	case skip:
	case decl == nil:
		b.WriteString(text)
	case decl.external:
		p.failAt(start, "reference to external entity in attribute")
	default:
		sub := p.subParser(name, decl.value, start)
		p.sh.expanding[name] = true
		sub.normalizeAtt(b, decl.value)
		delete(p.sh.expanding, name)
	}
}

// content parses element content until the element at the bottom of stack
// is closed (or, for an entity's replacement text, until its end).
func (p *xmlParser) content(stack *[]*xmlFrame) {
	for {
		if p.eof() {
			if (p.sub || p.frag) && len(*stack) == 1 {
				return
			}
			p.fail("no element found")
		}
		top := (*stack)[len(*stack)-1]
		c := p.s[p.pos]
		if c == '<' {
			switch {
			case p.has("</"):
				if (p.sub || p.frag) && len(*stack) == 1 {
					p.fail("mismatched tag")
				}
				start := p.pos
				p.pos += 2
				name := p.name()
				if name != top.qname {
					p.failAt(start, "mismatched tag. Expected: </%s>.", top.qname)
				}
				p.skipSpace()
				p.expect(">")
				p.flushText()
				p.sh.bindings = p.sh.bindings[:top.nbind]
				*stack = (*stack)[:len(*stack)-1]
				if len(*stack) == 0 {
					return
				}
			case p.has("<!--"):
				p.comment(top.node)
			case p.has("<![CDATA["):
				p.cdataSection(top.node)
			case p.has("<?"):
				p.pi(top.node)
			case p.has("<!"):
				p.fail("not well-formed (invalid token)")
			default:
				p.startTag(top.node, stack)
			}
			continue
		}
		if c == '&' {
			start := p.pos
			if p.has("&#") {
				p.appendText(top.node, string(p.charRef()))
				continue
			}
			name, text, decl, skip := p.entityRef()
			switch {
			case skip:
			case decl == nil:
				p.appendText(top.node, text)
			case decl.external:
				// External parsed entities are not fetched.
			default:
				sub := p.subParser(name, decl.value, start)
				p.sh.expanding[name] = true
				substack := []*xmlFrame{top}
				sub.content(&substack)
				delete(p.sh.expanding, name)
			}
			continue
		}
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] != '<' && p.s[p.pos] != '&' {
			p.pos++
		}
		chunk := p.s[start:p.pos]
		if i := strings.Index(chunk, "]]>"); i >= 0 {
			p.failAt(start+i, "not well-formed (invalid token)")
		}
		p.checkChars(chunk, start)
		p.appendText(top.node, chunk)
	}
}

// ---------------------------------------------------------------- error document

// xmlErrorDocument replaces doc's children with the <parsererror> element
// the XML parser produces for a document that isn't well-formed.
func xmlErrorDocument(doc *html.Node, src string, e *xmlSyntaxError, location string) {
	for ch := doc.FirstChild; ch != nil; {
		next := ch.NextSibling
		doc.RemoveChild(ch)
		ch = next
	}
	root := &html.Node{Type: html.ElementNode, Data: "parsererror", Namespace: nsParserError}
	root.Attr = []html.Attribute{{Key: "xmlns", Val: nsParserError}}
	root.AppendChild(newText(fmt.Sprintf("XML Parsing Error: %s\nLocation: %s\nLine Number %d, Column %d:", e.msg, location, e.line, e.col)))
	// The offending source line with a caret under the error column.
	pos := e.pos
	if pos > len(src) {
		pos = len(src)
	}
	ls := strings.LastIndexByte(src[:pos], '\n') + 1
	le := strings.IndexByte(src[pos:], '\n')
	if le < 0 {
		le = len(src)
	} else {
		le += pos
	}
	st := &html.Node{Type: html.ElementNode, Data: "sourcetext", Namespace: nsParserError}
	st.AppendChild(newText(src[ls:le] + "\n" + strings.Repeat("-", e.col-1) + "^"))
	root.AppendChild(st)
	doc.AppendChild(root)
}

// ---------------------------------------------------------------- Context glue

// parseXMLDocument runs the XML parser for DOMParser (and XHR) and returns
// the new XMLDocument; a document that isn't well-formed yields the
// <parsererror> document. contentType is the document's content type.
func (c *Context) parseXMLDocument(src, contentType string) *html.Node {
	if contentType == "" {
		contentType = "application/xml"
	}
	norm := strings.TrimPrefix(src, "\uFEFF")
	if strings.IndexByte(norm, '\r') >= 0 {
		norm = strings.ReplaceAll(strings.ReplaceAll(norm, "\r\n", "\n"), "\r", "\n")
	}
	d, err := parseXMLTree(src, &c.cdata, &c.piTarget)
	c.xmlDocs.set(d, true)
	c.setDocContentType(d, contentType)
	if err != nil {
		loc := ""
		if c.url != nil {
			loc = c.url.String()
		}
		xmlErrorDocument(d, norm, err, loc)
		return d
	}
	c.extractTemplates(d)
	c.finishParsedNodes([]*html.Node{d})
	return d
}

// setDocContentType records a document's content type (document.contentType).
func (c *Context) setDocContentType(d *html.Node, t string) {
	c.docContentTypes.set(d, t)
}

// ---------------------------------------------------------------- namespaced attribute helpers

// attrLocalName returns an attribute's local name. Attributes in a namespace
// other than xlink/xml/xmlns keep their qualified name as Key.
func attrLocalName(a html.Attribute) string {
	switch a.Namespace {
	case "", "xlink", "xml", "xmlns":
		return a.Key
	}
	if i := strings.IndexByte(a.Key, ':'); i > 0 {
		return a.Key[i+1:]
	}
	return a.Key
}

// attrMatchesNS reports whether a has namespace ns (as nsAttr returns it) and
// local name local.
func attrMatchesNS(a html.Attribute, ns, local string) bool {
	return a.Namespace == ns && attrLocalName(a) == local
}

// getAttrQName implements "get an attribute by name": the first attribute
// whose qualified name is name.
func getAttrQName(n *html.Node, name string) (string, bool) {
	if v, ok := getAttr(n, name); ok || n == nil {
		return v, ok
	}
	for _, a := range n.Attr {
		if a.Namespace != "" && qualifiedAttrName(a) == name {
			return a.Val, true
		}
	}
	return "", false
}

// elementLocalName returns an element's local name.
func elementLocalName(n *html.Node) string {
	if n.Namespace != "" {
		if i := strings.IndexByte(n.Data, ':'); i > 0 {
			return n.Data[i+1:]
		}
	}
	return n.Data
}

// attrDOMParts returns the namespace ("" for null), prefix (hasPrefix false
// for null) and local name the DOM exposes for attribute a. xmlnsNS makes an
// un-namespaced xmlns attribute a namespace declaration (the HTML parser
// leaves xmlns on foreign elements un-namespaced; XML documents store it so).
func attrDOMParts(a html.Attribute, xmlnsNS bool) (ns, prefix string, hasPrefix bool, local string) {
	if a.Namespace == "" {
		if xmlnsNS && a.Key == "xmlns" {
			return nsXMLNS, "", false, "xmlns"
		}
		return "", "", false, a.Key
	}
	return xmlAttrParts(a)
}

// attrObjectParts returns attrDOMParts for an Attr object attached to an
// element (ok false for a detached one).
func (c *Context) attrObjectParts(o *js.Object) (ns, prefix string, hasPrefix bool, local string, ok bool) {
	n, name := c.attrOwners.Get(o), c.attrNamesOf.Get(o)
	if n == nil {
		return "", "", false, "", false
	}
	for _, a := range n.Attr {
		if qualifiedAttrName(a) == name {
			ns, prefix, hasPrefix, local = attrDOMParts(a, n.Namespace != "" || !c.isHTMLDoc(n))
			return ns, prefix, hasPrefix, local, true
		}
	}
	return "", "", false, "", false
}

// ---------------------------------------------------------------- fragments (innerHTML in XML documents)

// parseXMLFragmentTree parses markup as the content of an element in whose
// scope bindings are declared (HTML "XML fragment parsing algorithm") and
// returns the parsed nodes, detached.
func parseXMLFragmentTree(markup string, bindings []xmlBinding, cdata *nodeMap[bool], pis *nodeMap[string]) (nodes []*html.Node, err *xmlSyntaxError) {
	if strings.IndexByte(markup, '\r') >= 0 {
		markup = strings.ReplaceAll(strings.ReplaceAll(markup, "\r\n", "\n"), "\r", "\n")
	}
	doc := &html.Node{Type: html.DocumentNode}
	holder := &html.Node{Type: html.ElementNode, Data: "fragment", Namespace: "\x00none"}
	doc.AppendChild(holder)
	sh := &xmlShared{
		src: markup, doc: doc, cdata: cdata, pis: pis,
		bindings:  append([]xmlBinding{{"xml", nsXML}}, bindings...),
		entities:  map[string]xmlEntityDecl{},
		expanding: map[string]bool{},
		budget:    4 << 20,
	}
	p := &xmlParser{s: markup, sh: sh, frag: true}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*xmlSyntaxError)
			if !ok {
				panic(r)
			}
			nodes, err = nil, e
		}
	}()
	stack := []*xmlFrame{{node: holder, nbind: len(sh.bindings)}}
	p.content(&stack)
	p.flushText()
	for ch := holder.FirstChild; ch != nil; {
		next := ch.NextSibling
		holder.RemoveChild(ch)
		nodes = append(nodes, ch)
		ch = next
	}
	return nodes, nil
}

// xmlFragmentHook parses markup for a context node in an XML document (the
// fragment parsing algorithm's XML case), throwing a SyntaxError when it
// isn't well-formed. ok is false for HTML documents.
func (c *Context) xmlFragmentHook(markup string, ctx *html.Node) (nodes []*html.Node, ok bool) {
	if ctx == nil || c.isHTMLDoc(ctx) {
		return nil, false
	}
	scope := ctx
	if scope.Type != html.ElementNode {
		scope = nil
		if host := c.templateHostOf(ctx); host != nil {
			scope = host
		}
	}
	var bindings []xmlBinding
	if scope != nil {
		if def, ok := c.locateNamespace(scope, "", false); ok {
			bindings = append(bindings, xmlBinding{"", def})
		}
		seen := map[string]bool{"xml": true, "xmlns": true}
		for e := scope; e != nil && e.Type == html.ElementNode; e = e.Parent {
			cands := []string{elementPrefix(e)}
			for _, a := range e.Attr {
				if p, ok := xmlnsDecl(a); ok {
					cands = append(cands, p)
				}
			}
			for _, p := range cands {
				if p == "" || seen[p] {
					continue
				}
				seen[p] = true
				if uri, ok := c.locateNamespace(scope, p, true); ok {
					bindings = append(bindings, xmlBinding{p, uri})
				}
			}
		}
	}
	nodes, err := parseXMLFragmentTree(markup, bindings, &c.cdata, &c.piTarget)
	if err != nil {
		c.throwDOM("SyntaxError", "Failed to parse the markup as XML: "+err.Error())
	}
	for _, n := range nodes {
		c.extractTemplates(n)
	}
	c.finishParsedNodes(nodes)
	return nodes, true
}

// templateHostOf returns the template element whose contents f is.
func (c *Context) templateHostOf(f *html.Node) *html.Node { return c.templateHost.get(f) }

// xmlMarkupHook serializes n for innerHTML (inner) or outerHTML in an XML
// document. ok is false for HTML documents. Nodes that can't be serialized
// as well-formed XML are serialized leniently rather than throwing.
func (c *Context) xmlMarkupHook(n *html.Node, inner bool) (string, bool) {
	if n == nil || c.isHTMLDoc(n) {
		return "", false
	}
	ser := func(x *html.Node) string {
		s, err := c.xmlSerialize(x, true)
		if err != nil {
			s, _ = c.xmlSerialize(x, false)
		}
		return s
	}
	if !inner {
		return ser(n), true
	}
	if n.Type == html.ElementNode && elementNamespace(n) == nsHTML && elementLocalName(n) == "template" {
		if f := c.templateContent.get(n); f != nil {
			n = f
		}
	}
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		sb.WriteString(ser(ch))
	}
	return sb.String(), true
}
