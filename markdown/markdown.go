// Package markdown converts the visible content of a scout document to
// Markdown for language models: headings, paragraphs, lists, links, tables,
// code and quotes.
//
// The HTML gives the meaning (headings, links, lists, emphasis) and the
// layout what is shown and how: block or inline from the computed display,
// not the tag; text out of sight (visibility: hidden, clipped to nothing,
// off the page) left out; a space between pieces of text that render
// apart; tables that lay out the page told from tables of data. Hidden
// elements, scripts and styles are skipped and open shadow roots are
// rendered in place of their host's children.
//
// Convert must run on the page's event loop (inside Page.Do).
package markdown

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
)

// Options select what is rendered.
type Options struct {
	Links  bool // [text](url); otherwise only the text
	Images bool // ![alt](src); otherwise alt text in brackets, if any
	Plain  bool // no Markdown syntax at all: just text with line breaks
	// Meta starts the Markdown with YAML front matter: the page's title,
	// site, author, publication date, language and description, from its
	// metadata (JSON-LD, Open Graph and other meta tags). Not in Plain.
	Meta bool
	// NoLayout converts the DOM alone, without reading the layout: block
	// or inline by tag, and all rendered text, seen or not.
	NoLayout bool
}

// Converter converts parts of one document, reading its layout once for
// all of them. Use it on the page's event loop, and not after the
// document changed.
type Converter struct {
	c     *browser.Context
	f     *facts
	fRead bool
}

// New returns a converter for the context's current document.
func New(c *browser.Context) *Converter { return &Converter{c: c} }

// Convert renders root (nil means the document body) as Markdown.
func Convert(c *browser.Context, root *html.Node, o Options) string {
	return New(c).Convert(root, o)
}

// Convert renders root (nil means the document body) as Markdown.
func (cv *Converter) Convert(root *html.Node, o Options) string {
	c := cv.c
	if root == nil {
		root = body(c.Document())
		if root == nil {
			root = c.Document()
		}
	}
	var f *facts
	if !o.NoLayout {
		if !cv.fRead {
			cv.f, cv.fRead = newFacts(c.LayoutTree()), true
		}
		f = cv.f
	}
	w := newWriter(c, o, f, f != nil)
	w.block(root)
	// Like Readability, which retries with fewer filters when too little
	// is left: when the layout would hide more than it shows, it is more
	// likely wrong than the page, so show it all.
	if w.filter && w.stats.dropped >= 200 && w.stats.dropped > 2*w.stats.kept {
		w = newWriter(c, o, f, false)
		w.block(root)
	}
	out := strings.TrimSpace(w.sb.String())
	if o.Meta && !o.Plain {
		if fm := frontMatter(c); fm != "" {
			out = strings.TrimSpace(fm + "\n" + out)
		}
	}
	return out + "\n"
}

func body(doc *html.Node) *html.Node {
	var find func(n *html.Node) *html.Node
	find = func(n *html.Node) *html.Node {
		if n.Type == html.ElementNode && n.Data == "body" {
			return n
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if f := find(ch); f != nil {
				return f
			}
		}
		return nil
	}
	return find(doc)
}

// stats count the text kept and the text the layout left out (bytes).
type stats struct{ kept, dropped int }

type writer struct {
	c    *browser.Context
	o    Options
	base *url.URL

	f      *facts
	filter bool // leave out text a reader can't see
	label  bool // keep visually hidden text: the label of an icon link or button
	inCell bool // in a Markdown table's cell: tables in it are flattened
	stats  *stats

	sb       strings.Builder
	prefix   []string // line prefixes (blockquote "> ", list indentation)
	pending  int      // newlines owed before the next text
	lineOpen bool     // text has been written on the current line
	space    bool     // a space is owed before the next inline text
	pre      int
	fresh    bool // the line holds only a list marker or a heading's #s
	ruby     int  // in a ruby: its bases and annotations run together, as innerText has them

	// where the first and the last text written on the current line were
	// painted
	first, last place
}

func newWriter(c *browser.Context, o Options, f *facts, filter bool) *writer {
	return &writer{c: c, o: o, base: c.URL(), f: f, filter: filter, stats: &stats{}}
}

// sub returns a writer for a part rendered on its own (a link's text, a
// table cell), with the same options and layout.
func (w *writer) sub() *writer {
	return &writer{c: w.c, o: w.o, base: w.base, f: w.f, filter: w.filter, label: w.label, inCell: w.inCell, stats: w.stats}
}

// ---------------------------------------------------------------------------
// Output primitives

func (w *writer) newlines(n int) {
	if w.sb.Len() == 0 || w.fresh {
		// (a block that starts a list item or heading stays on the
		// marker's line)
		return
	}
	if n > w.pending {
		w.pending = n
	}
	w.space = false
}

func (w *writer) startLine() {
	if w.pending > 0 {
		for i := 0; i < w.pending; i++ {
			w.sb.WriteByte('\n')
			if i < w.pending-1 {
				w.writePrefix(true)
			}
		}
		w.pending = 0
		w.lineOpen = false
	}
	if !w.lineOpen {
		w.writePrefix(false)
		w.lineOpen = true
	}
}

func (w *writer) writePrefix(blank bool) {
	for _, p := range w.prefix {
		if blank {
			p = strings.TrimRight(p, " ")
			if strings.TrimSpace(p) == "" {
				continue
			}
		}
		w.sb.WriteString(p)
	}
}

func (w *writer) raw(s string) {
	if s == "" {
		return
	}
	w.startLine()
	if w.space {
		w.sb.WriteByte(' ')
		w.space = false
	}
	w.sb.WriteString(s)
	w.fresh = false
}

// marker writes a list marker or heading prefix, which the item's content
// follows on the same line.
func (w *writer) marker(s string) {
	w.raw(s)
	w.space = false
	w.fresh = true
}

// sep separates text painted at p from the text written before it as the
// page does: a space when they were painted apart on a line, and one line
// for blocks painted side by side (table cells, flex items) rather than a
// line each.
func (w *writer) sep(p place) {
	if !p.ok || !w.last.ok || w.space || w.fresh || !w.lineOpen || w.ruby > 0 {
		return
	}
	switch w.pending {
	case 0:
		if apart(w.last, p) {
			w.space = true
		}
	case 1:
		if sameLine(w.last, p) {
			w.pending = 0
			w.space = true
		}
	}
}

// painted records where what was just written was painted.
func (w *writer) painted(first, last place) {
	if first.ok && !w.first.ok {
		w.first = first
	}
	if last.ok {
		w.last = last
	}
}

func (w *writer) text(s string) {
	if w.pre > 0 {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if i > 0 {
				w.sb.WriteByte('\n')
				w.writePrefix(false)
			}
			w.startLine()
			w.sb.WriteString(l)
		}
		return
	}
	lead := len(s) > 0 && isSpace(s[0])
	trail := len(s) > 0 && isSpace(s[len(s)-1])
	f := strings.Fields(s)
	if lead {
		w.owe()
	}
	if len(f) == 0 {
		return
	}
	t := strings.Join(f, " ")
	if !w.o.Plain {
		t = escape(t)
	}
	w.raw(t)
	if trail {
		w.space = true
	}
}

// textNode writes a text node, unless the layout says it is out of sight:
// what a reader sees is kept, and the text written for readers who can't
// see the page (screen-reader only), which a language model is too.
func (w *writer) textNode(n *html.Node) {
	var tf *textFacts
	if w.f != nil {
		tf = w.f.text[n]
	}
	content := strings.TrimSpace(n.Data)
	if tf != nil && content != "" && w.filter && !w.keep(tf.shown) {
		w.stats.dropped += len(content)
		return
	}
	if tf != nil && content != "" && w.pre == 0 {
		w.sep(tf.first)
	}
	if tf != nil && tf.shown == srOnly && w.pre == 0 {
		// where screen-reader text is painted says nothing: it is a
		// word or note of its own
		w.text(" " + n.Data + " ")
		w.stats.kept += len(content)
		return
	}
	w.text(n.Data)
	if content != "" {
		w.stats.kept += len(content)
		if tf != nil {
			w.painted(tf.first, tf.last)
		}
	}
}

// owe owes a space before the next text on the line (none at its start,
// or after a list marker).
func (w *writer) owe() {
	if w.lineOpen && w.pending == 0 && !w.fresh {
		w.space = true
	}
}

// keep reports whether text so shown is written.
func (w *writer) keep(s shown) bool {
	switch s {
	case hidden:
		return w.label
	case invisible:
		return false
	}
	return true
}

func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' || b == '\f' }

var mdEscaper = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]")

// urlEscaper escapes what would end a link's destination early.
var urlEscaper = strings.NewReplacer("(", "%28", ")", "%29", " ", "%20")

func escape(s string) string {
	s = mdEscaper.Replace(s)
	return s
}

// ---------------------------------------------------------------------------
// Tree walk

var skip = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true, "head": true, "meta": true,
	"link": true, "title": true, "svg": true, "canvas": true, "iframe": true, "object": true, "embed": true,
	"select": true, "datalist": true, "audio": true, "video": true, "map": true,
}

var blocks = map[string]int{ // newlines around the element
	"p": 2, "div": 1, "section": 2, "article": 2, "main": 2, "header": 2, "footer": 2, "nav": 2, "aside": 2,
	"form": 1, "fieldset": 1, "figure": 2, "figcaption": 1, "address": 1, "details": 1, "summary": 1,
	"dl": 2, "dt": 1, "dd": 1, "center": 1, "dialog": 2, "legend": 1, "label": 0, "body": 1, "html": 1,
	"hgroup": 1, "search": 1, "caption": 1, "option": 1, "output": 1,
}

// inline are the elements rendered inline by their own rules; laid out as
// blocks (display: block, flex or grid items, floats), they get lines of
// their own.
var inline = map[string]bool{
	"a": true, "img": true, "strong": true, "b": true, "em": true, "i": true, "del": true, "s": true,
	"strike": true, "code": true, "kbd": true, "samp": true, "tt": true, "input": true, "textarea": true,
	"button": true,
}

func (w *writer) children(n *html.Node) {
	if n.Type == html.ElementNode && w.c.IsConnected(n) && w.c.SkipsContents(n) {
		return // content-visibility: hidden (auto's skipped contents stay)
	}
	kids := n.FirstChild
	if root, _ := w.c.ShadowRoot(n); root != nil {
		kids = root.FirstChild
	}
	for ch := kids; ch != nil; ch = ch.NextSibling {
		w.node(ch)
	}
}

func (w *writer) block(n *html.Node) {
	if n.Type == html.DocumentNode || n.Parent == nil && n.Type != html.ElementNode {
		w.children(n)
		return
	}
	w.node(n)
}

func (w *writer) visible(n *html.Node) bool {
	return !w.c.IsConnected(n) || w.c.IsVisible(n)
}

// seen reports whether an element's box (an image, a control) is where a
// reader can see it, or it has none to tell.
func (w *writer) seen(n *html.Node) bool {
	if !w.filter {
		return true
	}
	s := w.f.elemShown(n)
	return s == unknown || s == drawn
}

func (w *writer) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.textNode(n)
		return
	case html.ElementNode:
	default:
		return
	}
	tag := strings.ToLower(n.Data)
	if skip[tag] || !w.visible(n) || attr(n, "aria-hidden") == "true" {
		return
	}
	blk, laid := w.f.block(n)
	if w.f.isRuby(n) {
		// a ruby: annotations follow their bases with no space between
		// (innerText's "漢kan"); the text after it continues its line
		p := w.f.boxPlace(n)
		w.sep(p)
		w.ruby++
		w.children(n)
		w.ruby--
		if p.ok {
			w.last = p
		}
		return
	}
	if w.o.Plain {
		w.plain(n, tag, blk, laid)
		return
	}
	if laid && blk && inline[tag] {
		w.newlines(1)
		defer w.newlines(1)
	}
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		sub := w.sub()
		sub.children(n)
		if t := strings.Join(strings.Fields(sub.sb.String()), " "); t != "" {
			w.newlines(2)
			w.raw(strings.Repeat("#", int(tag[1]-'0')) + " " + t)
			w.newlines(2)
		}
	case "br":
		w.startLine()
		w.sb.WriteString("  ")
		w.fresh = false
		w.pending = 1
	case "hr":
		w.newlines(2)
		w.raw("---")
		w.newlines(2)
	case "a":
		w.link(n)
	case "img":
		w.image(n)
	case "strong", "b":
		w.wrapInline(n, "**")
	case "em", "i":
		w.wrapInline(n, "*")
	case "del", "s", "strike":
		w.wrapInline(n, "~~")
	case "code", "kbd", "samp", "tt":
		if w.pre > 0 {
			w.children(n)
			return
		}
		if w.filter && !w.drawnText(n) {
			return
		}
		t := strings.Join(strings.Fields(textContent(n)), " ")
		if t != "" {
			fence := "`"
			if strings.Contains(t, "`") {
				fence = "``"
			}
			first, last := w.f.span(n)
			w.sep(first)
			w.raw(fence + t + fence)
			w.painted(first, last)
		}
	case "pre":
		w.newlines(2)
		w.raw("```")
		w.pending = 1
		w.pre++
		w.startLine()
		w.text(strings.TrimRight(strings.TrimPrefix(textContent(n), "\n"), "\n "))
		w.pre--
		w.pending = 1
		w.raw("```")
		w.newlines(2)
	case "blockquote":
		w.newlines(2)
		w.prefix = append(w.prefix, "> ")
		w.children(n)
		w.prefix = w.prefix[:len(w.prefix)-1]
		w.newlines(2)
	case "ul", "ol", "menu":
		w.list(n, tag == "ol")
	case "li":
		// li outside a list
		w.newlines(1)
		w.marker("- ")
		w.children(n)
		w.fresh = false
		w.newlines(1)
	case "table":
		if w.inCell || !w.dataTable(n) {
			w.layoutTable(n)
		} else {
			w.table(n)
		}
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "submit", "button", "reset":
			if v := attr(n, "value"); v != "" && w.seen(n) {
				w.text(" " + v + " ")
			}
		}
	case "textarea", "button":
		w.text(" ")
		w.labelled(n)
		w.text(" ")
	default:
		nl, ok := blocks[tag]
		if laid {
			ok = blk
			if blk && nl == 0 {
				nl = 1
			}
		}
		if ok {
			w.newlines(nl)
			w.children(n)
			w.newlines(nl)
			return
		}
		w.children(n)
	}
}

func (w *writer) plain(n *html.Node, tag string, blk, laid bool) {
	switch {
	case tag == "br":
		w.pending = max(w.pending, 1)
	case tag == "img":
		if alt := strings.TrimSpace(attr(n, "alt")); alt != "" && w.seen(n) {
			w.text(" " + alt + " ")
		}
	case tag == "pre":
		w.newlines(1)
		w.pre++
		w.text(textContent(n))
		w.pre--
		w.newlines(1)
	case tag == "td" || tag == "th":
		w.text(" ")
		w.children(n)
		w.text(" ")
	default:
		nl, ok := blocks[tag]
		if !ok {
			switch tag {
			case "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr", "table", "ul", "ol", "blockquote", "hr":
				nl, ok = 1, true
			}
		}
		if laid {
			ok = blk
		}
		if ok {
			w.newlines(max(nl, 1))
			w.children(n)
			w.newlines(max(nl, 1))
			return
		}
		w.children(n)
	}
}

// drawnText reports whether some text in n's subtree is drawn where a
// reader sees it, or has no box to tell (or n has no text at all).
func (w *writer) drawnText(n *html.Node) bool {
	any := false
	var walk func(x *html.Node) bool
	walk = func(x *html.Node) bool {
		if x.Type == html.TextNode {
			if strings.TrimSpace(x.Data) == "" {
				return false
			}
			any = true
			s := w.f.textShown(x)
			return s == unknown || s == drawn
		}
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	return walk(n) || !any
}

// asLabel reports whether n's visually hidden text is kept as its label:
// none of its text is drawn, but n is (an icon link or button).
func (w *writer) asLabel(n *html.Node) bool {
	return w.filter && !w.label && !w.drawnText(n) && w.f.paintedIn(n)
}

// labelled renders n's children, keeping visually hidden text as its
// label when asLabel says so.
func (w *writer) labelled(n *html.Node) {
	if w.asLabel(n) {
		w.label = true
		defer func() { w.label = false }()
	}
	w.children(n)
}

func (w *writer) wrapInline(n *html.Node, mark string) {
	if hasElementChild(n, "br") {
		w.children(n)
		return
	}
	sub := w.sub()
	sub.children(n)
	t := strings.Join(strings.Fields(sub.sb.String()), " ")
	if t == "" {
		return
	}
	s := textContent(n)
	if len(s) > 0 && isSpace(s[0]) {
		w.owe()
	}
	w.sep(sub.first)
	w.raw(mark + t + mark)
	w.painted(sub.first, sub.last)
	if len(s) > 0 && isSpace(s[len(s)-1]) {
		w.space = true
	}
}

func (w *writer) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || w.base == nil {
		return ref
	}
	u, err := w.base.Parse(ref)
	if err != nil {
		return ref
	}
	return u.String()
}

func (w *writer) link(n *html.Node) {
	href := attr(n, "href")
	if w.filter && strings.HasPrefix(strings.TrimSpace(href), "#") && !w.drawnText(n) && !w.f.paintedIn(n) {
		return // a skip link ("Skip to content"), shown when focused
	}
	if !w.o.Links || href == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "javascript:") {
		w.labelled(n)
		return
	}
	sub := w.sub()
	sub.label = w.label || w.asLabel(n)
	sub.children(n)
	t := strings.Join(strings.Fields(sub.sb.String()), " ")
	if t == "" {
		// a link without text, named by its attributes: when it shows
		// something (an icon) or covers a card (a transparent link over
		// it), not when it is a hover-only anchor
		if w.filter && !w.f.paintedIn(n) && !w.covers(n) {
			return
		}
		t = strings.TrimSpace(attr(n, "aria-label"))
		if t == "" {
			t = strings.TrimSpace(attr(n, "title"))
		}
		if t == "" {
			return
		}
		t = escape(t)
	}
	u := w.resolve(href)
	if lead := textContent(n); len(lead) > 0 && isSpace(lead[0]) {
		w.owe()
	}
	w.sep(sub.first)
	w.raw("[" + t + "](" + urlEscaper.Replace(u) + ")")
	w.painted(sub.first, sub.last)
	if s := textContent(n); len(s) > 0 && isSpace(s[len(s)-1]) {
		w.space = true
	}
}

// covers reports whether a link is the size of a card, not of an icon:
// a transparent link laid over a card's content is the card's link.
func (w *writer) covers(n *html.Node) bool {
	if !w.seen(n) {
		return false
	}
	b := w.f.t.Box(n)
	if b == nil {
		return false
	}
	r := b.BorderBox()
	return r.W >= 48 && r.H >= 48
}

func (w *writer) image(n *html.Node) {
	if !w.seen(n) {
		return
	}
	p := w.f.boxPlace(n)
	if p.ok && p.r.W <= 2 && p.r.H <= 2 {
		return // a tracking pixel
	}
	alt := strings.Join(strings.Fields(attr(n, "alt")), " ")
	if w.o.Images {
		if src := attr(n, "src"); src != "" && !strings.HasPrefix(src, "data:") {
			w.sep(p)
			w.raw("![" + escape(alt) + "](" + urlEscaper.Replace(w.resolve(src)) + ")")
			w.painted(p, p)
			return
		}
	}
	if alt != "" {
		w.sep(p)
		w.raw("[image: " + escape(alt) + "]")
		w.painted(p, p)
	}
}

func (w *writer) list(n *html.Node, ordered bool) {
	w.newlines(1)
	if len(w.prefix) == 0 {
		w.newlines(2)
	}
	i := 1
	if s := attr(n, "start"); s != "" {
		var v int
		for _, r := range s {
			if r < '0' || r > '9' {
				v = 1
				break
			}
			v = v*10 + int(r-'0')
		}
		if v > 0 {
			i = v
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		if !strings.EqualFold(ch.Data, "li") {
			w.node(ch)
			continue
		}
		if !w.visible(ch) || attr(ch, "aria-hidden") == "true" {
			continue
		}
		// an item with nothing a reader can see, like the items of a
		// collapsed menu, has no marker either
		if w.filter && !w.drawnText(ch) && !w.f.paintedIn(ch) {
			w.stats.dropped += len(strings.TrimSpace(textContent(ch)))
			continue
		}
		marker := "- "
		if ordered {
			marker = itoa(i) + ". "
			i++
		}
		w.newlines(1)
		w.marker(marker)
		w.prefix = append(w.prefix, strings.Repeat(" ", len(marker)))
		// The first line already carries the marker.
		w.lineOpen = true
		w.children(ch)
		w.fresh = false
		w.prefix = w.prefix[:len(w.prefix)-1]
		w.newlines(1)
	}
	if len(w.prefix) == 0 {
		w.newlines(2)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}

func atoi(s string) int {
	v := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			break
		}
		v = v*10 + int(r-'0')
	}
	return v
}

// ---------------------------------------------------------------------------
// Helpers

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, k string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return true
		}
	}
	return false
}

func textContent(n *html.Node) string {
	var sb strings.Builder
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			sb.WriteString(x.Data)
			return
		}
		if x.Type == html.ElementNode && (x.Data == "script" || x.Data == "style") {
			return
		}
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return sb.String()
}

func hasElementChild(n *html.Node, tags ...string) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			for _, t := range tags {
				if strings.EqualFold(ch.Data, t) {
					return true
				}
			}
			if hasElementChild(ch, tags...) {
				return true
			}
		}
	}
	return false
}

// Chunk returns s[start:] cut to at most max bytes at a line break when
// possible, and the offset where the next chunk starts (0 at the end).
func Chunk(s string, start, max int) (chunk string, next int) {
	if start < 0 {
		start = 0
	}
	if start >= len(s) {
		return "", 0
	}
	for start > 0 && start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	end := start + max
	if max <= 0 || end >= len(s) {
		return s[start:], 0
	}
	if i := strings.LastIndexByte(s[start:end], '\n'); i > max/2 {
		end = start + i + 1
	}
	for end > start && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[start:end], end
}
