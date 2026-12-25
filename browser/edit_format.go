package browser

import (
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Formatting the content of editing hosts: bold text, links, lists,
// headings, alignment.

// typingStyle is the formatting of what is typed next at a caret: that of
// what was deleted there, and what the user turned on or off.
type typingStyle struct {
	at    boundary
	chain []*html.Node // inline elements, the innermost first
	over  bool         // the text replaces some that had chain
	on    map[string]bool
}

// textFormat is a formatting that is on or off.
type textFormat struct {
	tags      []string // the first is what makes it
	prop, on  string
	off       string
	inputType string
}

var textFormats = map[string]*textFormat{
	"bold":          {[]string{"b", "strong"}, "font-weight", "bold", "normal", "formatBold"},
	"italic":        {[]string{"i", "em"}, "font-style", "italic", "normal", "formatItalic"},
	"underline":     {[]string{"u"}, "text-decoration-line", "underline", "", "formatUnderline"},
	"strikethrough": {[]string{"strike", "s", "del"}, "text-decoration-line", "line-through", "", "formatStrikeThrough"},
	"subscript":     {[]string{"sub"}, "vertical-align", "sub", "baseline", "formatSubscript"},
	"superscript":   {[]string{"sup"}, "vertical-align", "super", "baseline", "formatSuperscript"},
}

// chainOf returns the inline elements around the first thing after p.
func (e *editor) chainOf(p caretPoint) []*html.Node {
	if p.i >= len(p.r.units) {
		return nil
	}
	return e.inlineChain(p.r.units[p.i].node)
}

func (e *editor) inlineChain(n *html.Node) []*html.Node {
	var out []*html.Node
	for p := n.Parent; p != nil && p != e.host && !e.c.caretBlock(p); p = p.Parent {
		if !isTag(p, "a") {
			out = append(out, p)
		}
	}
	return out
}

func (e *editor) sameChain(n *html.Node, chain []*html.Node) bool {
	return slices.EqualFunc(e.inlineChain(n), chain, sameElement)
}

// sameElement reports whether two elements are, or could be, one.
func sameElement(a, b *html.Node) bool {
	return a == b || a.Data == b.Data && a.Namespace == b.Namespace && slices.Equal(a.Attr, b.Attr)
}

// has reports whether text in an element has a formatting.
func (c *Context) hasFormat(host, el *html.Node, f *textFormat) bool {
	switch f.prop {
	case "font-weight":
		w, _ := strconv.Atoi(c.cssProp(el, f.prop))
		return w >= 600
	case "font-style":
		return c.cssProp(el, f.prop) != "normal"
	}
	for p := el; p != nil && p.Type == html.ElementNode; p = p.Parent {
		v := c.cssProp(p, f.prop)
		if v == f.on || f.off == "" && slices.Contains(strings.Fields(v), f.on) {
			return true
		}
		if p == host || f.off != "" && c.caretBlock(p) {
			break
		}
	}
	return false
}

// editPart is what of a paragraph is selected.
type editPart struct {
	l        *editLine
	from, to int
	br       *html.Node // that ends a line in the paragraph
}

// partsOf returns the paragraphs from a to b.
func (e *editor) partsOf(a, b caretPoint) []editPart {
	var out []editPart
	for r := a.r; r != nil; r = r.neighbour(true) {
		p := editPart{l: &editLine{units: slices.Clone(r.units), gap: gap{parent: e.host}}, to: r.last()}
		if r.first == a.r.first {
			p.from = a.i
		}
		if r.first == b.r.first {
			p.to = b.i
		}
		p.l.at = p.from
		out = append(out, p)
		if r.first == b.r.first {
			break
		}
	}
	return out
}

// nodes returns the nodes selected in a paragraph, whose text it cuts at
// the ends of the selection.
func (e *editor) nodes(p *editPart) []*html.Node {
	if p.from >= p.to {
		return nil
	}
	if u := p.l.units[p.to-1]; u.text() && u.end < utf16Len(u.node.Data) {
		e.cut(p.l, u.node, u.end)
	}
	if u := p.l.units[p.from]; u.text() && u.start > 0 {
		e.cut(p.l, u.node, u.start)
	}
	var out []*html.Node
	for _, u := range p.l.units[p.from:p.to] {
		if len(out) == 0 || out[len(out)-1] != u.node {
			out = append(out, u.node)
		}
	}
	return out
}

// covered reports whether all there is in n is in set.
func covered(n *html.Node, set []*html.Node) bool {
	if slices.Contains(set, n) {
		return true
	}
	if n.Type != html.ElementNode {
		return n.Type != html.TextNode || strings.Trim(n.Data, " \t\r\n\f") == ""
	}
	if n.FirstChild == nil || isAtom(n) || isTag(n, "br") {
		return false
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !covered(ch, set) {
			return false
		}
	}
	return true
}

// unwrap leaves the content of an element in its place.
func (e *editor) unwrap(n *html.Node) {
	for ch := n.FirstChild; ch != nil; ch = n.FirstChild {
		e.insert(n.Parent, ch, n)
	}
	e.remove(n)
}

// groups returns runs of siblings that hold just nodes: each from the
// first there is on as far as it goes.
func (e *editor) groups(nodes []*html.Node) [][]*html.Node {
	var out [][]*html.Node
	for i := 0; i < len(nodes); {
		g := []*html.Node{nodes[i]}
		for n := nodes[i].NextSibling; n != nil && !e.c.caretBlock(n) && covered(n, nodes); n = n.NextSibling {
			g = append(g, n)
		}
		// (not white space there is no text after)
		for len(g) > 1 && !slices.ContainsFunc(nodes, func(n *html.Node) bool { return containsNode(g[len(g)-1], n) }) {
			g = g[:len(g)-1]
		}
		for i < len(nodes) && slices.ContainsFunc(g, func(n *html.Node) bool { return containsNode(n, nodes[i]) }) {
			i++
		}
		out = append(out, g)
	}
	return out
}

// holder returns the span or font that holds just a group.
func holder(g, nodes []*html.Node) *html.Node {
	if len(g) == 1 && isTag(g[0], "span", "font") {
		return g[0]
	}
	if p := g[0].Parent; isTag(p, "span", "font") && covered(p, nodes) {
		return p
	}
	return nil
}

// wrap puts siblings into el, where the first is, and joins it with the
// same element before or after.
func (e *editor) wrap(group []*html.Node, el *html.Node) *html.Node {
	e.insert(group[0].Parent, el, group[0])
	for _, n := range group {
		e.insert(el, n, nil)
	}
	return e.mergeSame(el)
}

func (e *editor) mergeSame(el *html.Node) *html.Node {
	if p := el.PrevSibling; p != nil && p.Type == html.ElementNode && sameElement(p, el) {
		for ch := el.FirstChild; ch != nil; ch = el.FirstChild {
			e.insert(p, ch, nil)
		}
		e.remove(el)
		el = p
	}
	if n := el.NextSibling; n != nil && n.Type == html.ElementNode && sameElement(n, el) {
		for ch := n.FirstChild; ch != nil; ch = n.FirstChild {
			e.insert(el, ch, nil)
		}
		e.remove(n)
	}
	return el
}

// alone splits an ancestor so that it holds nothing but n, and returns it.
func (e *editor) alone(n, anc *html.Node) *html.Node {
	e.splitUp(beforeNode(n), anc.Parent)
	anc = e.sameUp(n, anc)
	e.splitUp(afterNode(n), anc.Parent)
	return e.sameUp(n, anc)
}

// sameUp returns the ancestor of n that is anc or its copy.
func (e *editor) sameUp(n, anc *html.Node) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Parent == anc.Parent {
			return p
		}
	}
	return anc
}

// styleValue returns a property of an element's style attribute.
func styleValue(n *html.Node, prop string) string {
	v, ok := getAttr(n, "style")
	if !ok {
		return ""
	}
	return cssParseInlineStyle(v, false).get(prop)
}

// setStyle sets a property of an element's style attribute ("" removes
// it).
func (e *editor) setStyle(n *html.Node, prop, value string) {
	b := cssParseInlineStyle(attr(n, "style"), false)
	if value == "" {
		b.remove(prop)
	} else {
		cssBlockSet(b, prop, cssParseComponents(value), false, false)
	}
	if s := b.exactText(); s != "" {
		e.setAttr(n, "style", s)
	} else {
		e.removeAttr(n, "style")
	}
}

// setFormat turns a formatting of nodes on or off.
func (e *editor) setFormat(nodes []*html.Node, f *textFormat, on bool) {
	if len(nodes) == 0 {
		return
	}
	if f.off == "baseline" && on {
		other := textFormats["subscript"]
		if other == f {
			other = textFormats["superscript"]
		}
		e.setFormat(nodes, other, false)
	}
	// what makes it around the nodes alone goes in any case
	for _, n := range nodes {
		for p := n.Parent; p != nil && p != e.host && !e.c.caretBlock(p); {
			up := p.Parent
			if !on || covered(p, nodes) {
				switch {
				case isTag(p, f.tags...):
					if !on {
						p = e.alone(n, p)
					}
					e.unwrap(p)
				case e.styledBy(p, f):
					if !on {
						p = e.alone(n, p)
					}
					e.dropStyle(p, f)
				}
			}
			p = up
		}
	}
	var rest []*html.Node
	for _, n := range nodes {
		if n.Parent != nil && e.c.hasFormat(e.host, n.Parent, f) != on {
			rest = append(rest, n)
		}
	}
	if len(rest) == 0 {
		return
	}
	for _, g := range e.groups(rest) {
		switch {
		case !on && f.off == "":
			// (a decoration of an element around can't be taken away)
		case !on || e.c.edits.css:
			v := f.on
			if !on {
				v = f.off
			}
			if el := holder(g, nodes); el != nil && el != e.host {
				if old := styleValue(el, f.prop); f.off == "" && old != "" && old != "none" {
					v = old + " " + v
				}
				e.setStyle(el, f.prop, v)
				continue
			}
			span := newElement("span", "")
			span.Attr = []html.Attribute{{Key: "style", Val: f.prop + ": " + v + ";"}}
			e.c.allowStyle(span, attr(span, "style"))
			e.wrap(g, span)
		default:
			e.wrap(g, newElement(f.tags[0], ""))
		}
	}
}

// styledBy reports whether the style attribute of an element makes f.
func (e *editor) styledBy(n *html.Node, f *textFormat) bool {
	v := styleValue(n, f.prop)
	if f.prop == "font-weight" {
		w, _ := strconv.Atoi(v)
		return v == "bold" || v == "bolder" || w >= 600
	}
	return slices.Contains(strings.Fields(v), f.on)
}

func (e *editor) dropStyle(n *html.Node, f *textFormat) {
	v := ""
	if f.off == "" {
		v = strings.Join(slices.DeleteFunc(strings.Fields(styleValue(n, f.prop)), func(s string) bool { return s == f.on }), " ")
	}
	e.setStyle(n, f.prop, v)
	e.dropBare(n)
}

// dropBare unwraps a span or font that says nothing.
func (e *editor) dropBare(n *html.Node) {
	if isTag(n, "span", "font") && len(n.Attr) == 0 {
		e.unwrap(n)
	}
}

// typedFormat gives what was typed from unit k on the formatting the user
// turned on or off before.
func (e *editor) typedFormat(l *editLine, k int) {
	p := editPart{l: l, from: k, to: l.at}
	nodes := e.nodes(&p)
	for _, name := range sortedKeys(e.style.on) {
		if f, on := textFormats[name], e.style.on[name]; len(nodes) > 0 && e.c.hasFormat(e.host, nodes[0].Parent, f) != on {
			e.setFormat(nodes, f, on)
		}
	}
}

// formatKey turns a formatting on or off for a key.
func (c *Context) formatKey(t *html.Node, name string) { c.toggleFormat(t, name, false) }

func (c *Context) toggleFormat(t *html.Node, name string, quiet bool) {
	f := textFormats[name]
	host, a, b, ok := c.pageSelection(t)
	if !ok || c.plainText(host) {
		return
	}
	ev := editEvent{typ: f.inputType, quiet: quiet, ranges: c.editRange(host, a, b)}
	if !c.beforeInput(t, ev) {
		return
	}
	if host, a, b, ok = c.pageSelection(t); !ok {
		return
	}
	on := !c.formatState(host, a, b, f, name)
	if a.same(b) {
		if c.edits.style.at != a.pos() {
			c.edits.style = typingStyle{at: a.pos()}
		}
		if c.edits.style.on == nil {
			c.edits.style.on = map[string]bool{}
		}
		c.edits.style.on[name] = on
		return
	}
	c.formatSelection(host, a, b, ev, func(e *editor, nodes []*html.Node) { e.setFormat(nodes, f, on) })
}

// formatState reports whether the selection has a formatting: at its
// start or, on a Mac, in all of it.
func (c *Context) formatState(host *html.Node, a, b caretPoint, f *textFormat, name string) bool {
	if a.same(b) {
		if on, ok := c.edits.style.on[name]; ok && c.edits.style.at == a.pos() {
			return on
		}
		n := a.pos().node
		if n.Type != html.ElementNode {
			n = n.Parent
		}
		return c.hasFormat(host, n, f)
	}
	some, all := c.formatOver(host, a, b, f)
	if c.onMac() {
		return all
	}
	return some && a.i < len(a.r.units) && c.hasFormat(host, a.r.units[a.i].node.Parent, f)
}

// formatOver reports whether some and all of the text from a to b has a
// formatting.
func (c *Context) formatOver(host *html.Node, a, b caretPoint, f *textFormat) (some, all bool) {
	all = true
	var last *html.Node
	for _, p := range (&editor{c: c, host: host}).partsOf(a, b) {
		for _, u := range p.l.units[p.from:max(p.from, p.to)] {
			if u.node == last || !u.text() {
				continue
			}
			last = u.node
			if c.hasFormat(host, u.node.Parent, f) {
				some = true
			} else {
				all = false
			}
		}
	}
	return some, all && some
}

// formatSelection makes an edit of the nodes selected in each paragraph,
// which stay selected.
func (c *Context) formatSelection(host *html.Node, a, b caretPoint, ev editEvent, do func(e *editor, nodes []*html.Node)) {
	e := c.newEditor(host, editAlone)
	back := c.docSelection().dir < 0
	_ = c.edit(func() {
		var first, last *html.Node
		for _, p := range e.partsOf(a, b) {
			nodes := e.nodes(&p)
			if len(nodes) == 0 {
				continue
			}
			do(e, nodes)
			if first == nil {
				first = nodes[0]
			}
			last = nodes[len(nodes)-1]
		}
		if first != nil && c.isConnected(first) && c.isConnected(last) {
			c.selectNodes(first, last, back)
		}
	})
	c.endEdit(e, ev)
}

// selectNodes selects from the start of a leaf to the end of another.
func (c *Context) selectNodes(first, last *html.Node, back bool) {
	from, to := boundary{first, 0}, boundary{last, nodeLength(last)}
	if first.Type != html.TextNode {
		from = boundary{first.Parent, nodeIndex(first)}
	}
	if last.Type != html.TextNode {
		to = boundary{last.Parent, nodeIndex(last) + 1}
	}
	if back {
		from, to = to, from
	}
	c.selectBetween(from, to)
}

// setFont gives nodes a color, font or size: an attribute of <font>, or
// its style.
func (e *editor) setFont(nodes []*html.Node, attrName, prop, val, css string) {
	for _, n := range nodes {
		for p := n.Parent; p != nil && p != e.host && !e.c.caretBlock(p); {
			up := p.Parent
			if covered(p, nodes) {
				if isTag(p, "font") && attrName != "" {
					e.removeAttr(p, attrName)
				}
				if styleValue(p, prop) != "" {
					e.setStyle(p, prop, "")
				}
				if len(e.groups(nodes)) != 1 {
					e.dropBare(p)
				}
			}
			p = up
		}
	}
	useCSS := e.c.edits.css || attrName == ""
	for _, g := range e.groups(nodes) {
		el := holder(g, nodes)
		if el == nil || el == e.host {
			tag := "font"
			if useCSS {
				tag = "span"
			}
			el = newElement(tag, "")
			if useCSS {
				el.Attr = []html.Attribute{{Key: "style", Val: prop + ": " + css + ";"}}
				e.c.allowStyle(el, attr(el, "style"))
			} else {
				el.Attr = []html.Attribute{{Key: attrName, Val: val}}
			}
			e.wrap(g, el)
			continue
		}
		if useCSS || el.Data == "span" {
			e.setStyle(el, prop, css)
		} else {
			e.setAttr(el, attrName, val)
		}
	}
}

// plainFormat takes all formatting of text away.
func (e *editor) plainFormat(nodes []*html.Node) {
	for _, n := range nodes {
		for p := n.Parent; p != nil && p != e.host && !e.c.caretBlock(p); {
			up := p.Parent
			if isTag(p, "b", "strong", "i", "em", "u", "s", "strike", "del", "ins", "sub", "sup", "font", "span", "code", "tt", "kbd", "samp", "var",
				"big", "small", "cite", "dfn", "abbr", "q", "mark", "acronym", "nobr", "bdo") {
				e.unwrap(e.alone(n, p))
			}
			p = up
		}
	}
}

// ---------------------------------------------------------------------------
// Links

func (e *editor) link(nodes []*html.Node, url string) {
	e.unlink(nodes)
	for _, g := range e.groups(nodes) {
		a := newElement("a", "")
		a.Attr = []html.Attribute{{Key: "href", Val: url}}
		e.wrap(g, a)
	}
}

func (e *editor) unlink(nodes []*html.Node) {
	for _, n := range nodes {
		if a := e.within(n.Parent, "a"); a != nil {
			e.unwrap(a)
		}
	}
}

// ---------------------------------------------------------------------------
// Blocks

// lines splits paragraphs at the line breaks in them. A break between two
// that become blocks goes.
func (e *editor) lines(parts []editPart) []editPart {
	var out []editPart
	for _, p := range parts {
		us := p.l.units
		if len(us) == 0 || !slices.ContainsFunc(us[:len(us)-1], func(u caretUnit) bool { return u.r == '\n' && !u.text() }) {
			out = append(out, p)
			continue
		}
		for i := 0; i < len(us); {
			k := i
			for k < len(us) && !(us[k].r == '\n' && !us[k].text()) {
				k++
			}
			end := k // of the line; an empty one is its <br>
			if k == i && k < len(us) {
				end++
			}
			if i <= p.to && p.from <= k {
				q := editPart{l: &editLine{units: slices.Clone(us[i:end]), gap: p.l.gap}, from: max(p.from-i, 0), to: min(p.to, end) - i}
				if k < len(us) && end == k {
					q.br = us[k].node
				}
				out = append(out, q)
			}
			i = k + 1
		}
	}
	return out
}

// lineNodes returns the children of a paragraph's block that hold it,
// which a line of one has for itself.
func (e *editor) lineNodes(p editPart) (block *html.Node, nodes []*html.Node) {
	if len(p.l.units) == 0 {
		return e.host, nil
	}
	first, last := p.l.units[0].node, p.l.units[len(p.l.units)-1].node
	block = e.blockOf(first)
	if p.br != nil && e.c.isConnected(p.br) {
		e.splitUp(beforeNode(p.br), block)
	}
	if prev := childOver(block, first); prev != first {
		e.splitUp(e.gapOf(&editLine{units: p.l.units}), block)
	}
	for n := childOver(block, first); n != nil; n = n.NextSibling {
		nodes = append(nodes, n)
		if containsNode(n, last) {
			break
		}
	}
	return
}

// paragraph returns an element that holds just a paragraph: its block, or
// a new one with a tag for text in the host, a cell or a list item.
func (e *editor) paragraph(p editPart, tag string) *html.Node {
	block, nodes := e.lineNodes(p)
	if block != e.host && !isTag(block, "td", "th", "caption", "li", "ul", "ol", "dl", "table") && coversBlock(block, nodes) {
		return block
	}
	el := newElement(tag, "")
	if len(nodes) == 0 {
		e.insert(e.host, el, nil)
		return el
	}
	e.insert(block, el, nodes[0])
	for _, n := range nodes {
		e.insert(el, n, nil)
	}
	if p.br != nil {
		e.remove(p.br)
	}
	return el
}

func coversBlock(block *html.Node, nodes []*html.Node) bool {
	for ch := block.FirstChild; ch != nil; ch = ch.NextSibling {
		if !slices.Contains(nodes, ch) && (ch.Type == html.ElementNode || ch.Type == html.TextNode && strings.TrimSpace(ch.Data) != "") {
			return false
		}
	}
	return true
}

// rename gives the content of an element another one.
func (e *editor) rename(n *html.Node, tag string) *html.Node {
	el := newElement(tag, "")
	e.insert(n.Parent, el, n)
	for ch := n.FirstChild; ch != nil; ch = n.FirstChild {
		e.insert(el, ch, nil)
	}
	e.remove(n)
	return el
}

func (e *editor) listItem(p editPart) *html.Node {
	if len(p.l.units) == 0 {
		return nil
	}
	li := e.within(p.l.units[0].node, "li")
	if li == nil || li.Parent == nil || !isTag(li.Parent, "ul", "ol") {
		return nil
	}
	return li
}

// toggleList makes paragraphs a list, or takes them out of theirs.
func (e *editor) toggleList(parts []editPart, tag string) {
	all := true
	for _, p := range parts {
		if li := e.listItem(p); li == nil || li.Parent.Data != tag {
			all = false
		}
	}
	if all {
		for _, p := range parts {
			e.leaveItem(e.listItem(p))
		}
		return
	}
	var list *html.Node
	for _, p := range parts {
		if li := e.listItem(p); li != nil {
			if list = li.Parent; list.Data != tag && list != e.host {
				list = e.rename(list, tag)
			}
			continue
		}
		block, nodes := e.lineNodes(p)
		whole := block != e.host && !isTag(block, "td", "th", "caption") && coversBlock(block, nodes)
		g := gap{parent: block}
		if whole {
			g = beforeNode(block)
		} else if len(nodes) > 0 {
			g = beforeNode(nodes[0])
		}
		if list == nil || list.NextSibling != g.next || list.Parent != g.parent {
			if prev := prevElement(g); prev != nil && isTag(prev, tag) && prev != e.host {
				list = prev
			} else {
				list = newElement(tag, "")
				e.insert(g.parent, list, g.next)
			}
		}
		li := newElement("li", "")
		e.insert(list, li, nil)
		for _, n := range nodes {
			e.insert(li, n, nil)
		}
		if len(nodes) == 0 {
			e.insert(li, newElement("br", ""), nil)
		}
		if p.br != nil {
			e.remove(p.br)
		}
		if whole {
			e.remove(block)
		}
	}
}

// prevElement returns the element right before g.
func prevElement(g gap) *html.Node {
	n := g.parent.LastChild
	if g.next != nil {
		n = g.next.PrevSibling
	}
	for ; n != nil; n = n.PrevSibling {
		if n.Type == html.ElementNode {
			return n
		}
		if n.Type == html.TextNode && strings.TrimSpace(n.Data) != "" {
			return nil
		}
	}
	return nil
}

func hasItems(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			return true
		}
	}
	return false
}

// leaveItem takes an item out of its list: into the one around it, or
// as text of its own.
func (e *editor) leaveItem(li *html.Node) {
	list := li.Parent
	if list == e.host || list.Parent == nil {
		return
	}
	if li.NextSibling != nil {
		e.splitOne(gap{list, li.NextSibling})
		if next := list.NextSibling; next != nil && !hasItems(next) {
			e.remove(next)
		}
	}
	switch outer := list.Parent; {
	case isTag(outer, "ul", "ol"):
		e.insert(outer, li, list.NextSibling)
	case isTag(outer, "li") && outer != e.host && isTag(outer.Parent, "ul", "ol"):
		if rest := list.NextSibling; rest != nil && isTag(rest, list.Data) {
			e.insert(li, rest, nil)
		}
		e.insert(outer.Parent, li, outer.NextSibling)
	default:
		g := afterNode(list)
		inline := false
		for ch := li.FirstChild; ch != nil; ch = li.FirstChild {
			inline = !e.c.caretBlock(ch)
			e.insert(g.parent, ch, g.next)
		}
		e.remove(li)
		if n := g.next; inline && n != nil && !e.c.caretBlock(n) {
			e.insert(g.parent, newElement("br", ""), n) // text after it stays a line of its own
		}
		if p := list.PrevSibling; p != nil && !hasItems(list) && !e.c.caretBlock(p) {
			e.insert(g.parent, newElement("br", ""), list)
		}
	}
	if !hasItems(list) || list.FirstChild == li {
		e.remove(list)
	}
}

const indentStyle = "margin: 0 0 0 40px; border: none; padding: 0px;"

func (e *editor) indent(parts []editPart) {
	var quote, list *html.Node
	for _, p := range parts {
		if li := e.listItem(p); li != nil && li.Parent != e.host {
			if list == nil || list.NextSibling != li {
				if prev := prevElement(beforeNode(li)); prev != nil && isTag(prev, li.Parent.Data) {
					list = prev
				} else {
					list = newElement(li.Parent.Data, "")
					e.insert(li.Parent, list, li)
				}
			}
			e.insert(list, li, nil)
			continue
		}
		el := e.paragraph(p, "div")
		if quote == nil || quote.NextSibling != el {
			quote = newElement("blockquote", "")
			quote.Attr = []html.Attribute{{Key: "style", Val: indentStyle}}
			e.c.allowStyle(quote, indentStyle)
			e.insert(el.Parent, quote, el)
		}
		e.insert(quote, el, nil)
	}
}

func (e *editor) outdent(parts []editPart) {
	for _, p := range parts {
		if li := e.listItem(p); li != nil {
			e.leaveItem(li)
			continue
		}
		if len(p.l.units) == 0 {
			continue
		}
		first := p.l.units[0].node
		q := e.within(first, "blockquote")
		if q == nil {
			continue
		}
		top := childOver(q, first)
		e.splitUp(beforeNode(top), q.Parent)
		q = e.within(first, "blockquote")
		e.splitUp(afterNode(top), q.Parent)
		e.unwrap(e.within(first, "blockquote"))
	}
}

// ---------------------------------------------------------------------------
// Markup

// insertNodes puts parsed markup at the caret: inline content into its
// line; of blocks, the first and last join what is before and after it.
func (e *editor) insertNodes(l *editLine, nodes []*html.Node) {
	nodes = e.trimNodes(nodes)
	if len(nodes) == 0 {
		return
	}
	block := func(n *html.Node) bool {
		return n.Type == html.ElementNode && (blockElements[n.Data] || isTag(n, "hr", "table", "li", "tr", "td"))
	}
	// a block that is a line of text
	line := func(n *html.Node) bool {
		return isTag(n, "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "address", "center") &&
			!slices.ContainsFunc(childNodes(n), block)
	}
	empty := l.starts() && (l.at == len(l.units) || placeholder(l.units, l.at)) && (l.at == 0 || !l.units[l.at-1].text())
	here := e.contextOf(l)
	if here != e.host && !e.c.caretBlock(here) {
		here = e.blockOf(here)
	}
	// a heading joins only its like
	joins := func(n *html.Node) bool {
		return line(n) && (len(n.Data) != 2 || n.Data[0] != 'h' || n.Data == here.Data)
	}
	if len(nodes) == 1 && joins(nodes[0]) && !empty {
		nodes = childNodes(nodes[0])
	}
	if !slices.ContainsFunc(nodes, block) {
		g := l.gap
		if l.at < len(l.units) && placeholder(l.units, l.at) && !l.units[l.at].text() {
			e.deleteUnits(l, l.at, l.at+1)
			g = l.gap
		} else {
			g = e.gapOf(l)
			// not in what formats the text before
			for g.next == nil && g.parent != here && g.parent != e.host {
				g = afterNode(g.parent)
			}
		}
		e.addNodes(l, g, nodes)
		return
	}
	el := e.contextOf(l)
	top := e.host
	if el != e.host {
		if top = el; !e.c.caretBlock(el) {
			top = e.blockOf(el)
		}
	}
	into := isTag(top, "li", "td", "th", "caption") || top == e.host
	// lines of inline content become paragraphs of their own
	var parts [][]*html.Node // each a block, or inline nodes
	for _, n := range nodes {
		if k := len(parts) - 1; block(n) || k < 0 || block(parts[k][0]) {
			parts = append(parts, []*html.Node{n})
		} else {
			parts[k] = append(parts[k], n)
		}
	}
	content := func(part []*html.Node) []*html.Node {
		if len(part) == 1 && joins(part[0]) {
			return childNodes(part[0])
		} else if !block(part[0]) {
			return part
		}
		return nil
	}
	right := slices.Clone(l.units[l.at:])
	if len(right) == 1 && placeholder(l.units, l.at) {
		e.deleteUnits(l, l.at, l.at+1)
		right = nil
	}
	var g gap
	if into {
		g = l.gap
		if len(l.units) > 0 {
			g = e.gapOf(l)
		}
		g = e.splitUp(g, top)
	} else if empty {
		g = afterNode(top)
	} else if l.at == 0 {
		g = beforeNode(top)
	} else if len(right) == 0 {
		g = afterNode(top)
	} else {
		_, g = e.splitBoth(e.gapOf(l), top)
	}
	right = slices.Clone(l.units[l.at:])
	var end *html.Node // the last thing put in
	if !empty && l.at > 0 {
		if in := content(parts[0]); in != nil {
			ref := afterNode(childOver(e.lineBlock(l), l.prev().node))
			for _, n := range in {
				e.insert(ref.parent, n, ref.next)
				end = n
			}
			if parts = parts[1:]; into {
				g = ref
				if end != nil {
					g = afterNode(end)
				}
			}
		}
	}
	for i, part := range parts {
		if i == len(parts)-1 && !block(part[0]) && len(right) > 0 && !into {
			// joins what is after
			b := e.blockOf(right[0].node)
			for _, n := range part {
				e.insert(b, n, childOver(b, right[0].node))
				end = n
			}
			continue
		}
		for _, n := range part {
			e.insert(g.parent, n, g.next)
			end = n
		}
	}
	if end == nil {
		return
	}
	if empty && !into && top.Parent != nil {
		e.remove(top)
	}
	if len(right) > 0 && joins(end) {
		// what is after the caret goes on in the last paragraph
		from := e.blockOf(right[0].node)
		last := childOver(from, right[len(right)-1].node)
		for n := childOver(from, right[0].node); n != nil; {
			next := n.NextSibling
			e.insert(end, n, nil)
			if n == last {
				break
			}
			n = next
		}
		if from != e.host && !into && !hasContent(from) && !containsNode(from, end) {
			e.remove(from)
		}
	}
	l.units, l.at = nil, 0
	e.caretAfter(l, end, right)
}

// lineBlock returns the element the line before the caret is in.
func (e *editor) lineBlock(l *editLine) *html.Node { return e.blockOf(l.prev().node) }

// caretAfter puts the caret at the end of what a node holds, before
// right.
func (e *editor) caretAfter(l *editLine, n *html.Node, right []caretUnit) {
	var leaf *html.Node
	var find func(*html.Node)
	find = func(n *html.Node) {
		if len(right) > 0 && n == right[0].node {
			return
		}
		if n.Type == html.TextNode && n.Data != "" || n.Type == html.ElementNode && (isAtom(n) || isTag(n, "br")) {
			leaf = n
			return
		}
		for ch := n.FirstChild; ch != nil && !(len(right) > 0 && containsNode(ch, right[0].node)); ch = ch.NextSibling {
			find(ch)
		}
	}
	find(n)
	l.units = slices.Clone(right)
	switch {
	case leaf == nil:
		l.gap = gap{parent: n}
		if n.Type != html.ElementNode || isTag(n, "br", "hr") {
			l.gap = afterNode(n)
		}
	case leaf.Type == html.TextNode:
		k := utf16Len(leaf.Data)
		r, _ := unitBefore(toUTF16(leaf.Data), k)
		l.units = slices.Insert(l.units, 0, caretUnit{node: leaf, start: k - utf16RuneLen(r), end: k, r: r})
		l.at = 1
	case isTag(leaf, "br"):
		l.units = slices.Insert(l.units, 0, caretUnit{node: leaf, r: '\n'})
		if l.at = 1; len(right) == 0 {
			l.at = 0
		}
	default:
		l.units = slices.Insert(l.units, 0, caretUnit{node: leaf, r: objectRune})
		l.at = 1
	}
}

// addNodes inserts inline nodes at g, which is the caret's place, and
// moves it after them.
func (e *editor) addNodes(l *editLine, g gap, nodes []*html.Node) {
	right := slices.Clone(l.units[l.at:])
	left := slices.Clone(l.units[:l.at])
	for _, n := range nodes {
		e.insert(g.parent, n, g.next)
	}
	end := &editLine{}
	for i := len(nodes) - 1; i >= 0 && end.at == 0; i-- {
		e.caretAfter(end, nodes[i], nil)
		if len(end.units) == 1 && end.units[0].r == '\n' {
			end.at = 1
		}
	}
	if end.at > 0 {
		left = append(left, end.units[0])
	}
	l.at = len(left)
	l.units = append(left, right...)
}

// trimNodes drops what markup has around its content: white space between
// blocks, spans without attributes.
func (e *editor) trimNodes(nodes []*html.Node) []*html.Node {
	blocks := slices.ContainsFunc(nodes, func(n *html.Node) bool { return n.Type == html.ElementNode && blockElements[n.Data] })
	var out []*html.Node
	for _, n := range nodes {
		switch {
		case n.Type == html.CommentNode, blocks && n.Type == html.TextNode && strings.Trim(n.Data, " \t\r\n\f") == "":
		case isTag(n, "span") && len(n.Attr) == 0:
			out = append(out, childNodes(n)...)
		case isTag(n, "meta", "title", "link", "base", "head"):
		default:
			out = append(out, n)
		}
	}
	return out
}

// pasteNodes parses markup from outside the page. It keeps nothing that
// runs.
func (e *editor) pasteNodes(markup string) []*html.Node {
	if i := strings.Index(markup, "<!--StartFragment-->"); i >= 0 {
		markup = markup[i+len("<!--StartFragment-->"):]
		if j := strings.LastIndex(markup, "<!--EndFragment-->"); j >= 0 {
			markup = markup[:j]
		}
	}
	nodes := e.c.parseFragment(markup, newElement("body", ""))
	var clean func(n *html.Node) bool
	clean = func(n *html.Node) bool {
		if n.Type == html.CommentNode || isTag(n, "script", "style", "iframe", "object", "embed", "meta", "link", "base", "title", "noscript", "template", "frame", "frameset", "applet") {
			return false
		}
		n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool {
			k := strings.ToLower(a.Key)
			if strings.HasPrefix(k, "on") || k == "srcdoc" {
				return true
			}
			v := strings.ToLower(strings.Map(func(r rune) rune {
				if r <= ' ' {
					return -1
				}
				return r
			}, a.Val))
			return strings.HasPrefix(v, "javascript:") || strings.HasPrefix(v, "vbscript:") || strings.HasPrefix(v, "data:text/html") && k != "class"
		})
		for ch := n.FirstChild; ch != nil; {
			next := ch.NextSibling
			if !clean(ch) {
				n.RemoveChild(ch)
			}
			ch = next
		}
		return true
	}
	return slices.DeleteFunc(nodes, func(n *html.Node) bool { return !clean(n) })
}

// pasteEdit inserts what was pasted: markup where it can be, or its text.
func (c *Context) pasteEdit(t *html.Node, text string, item ClipboardItem, entries js.Value) {
	markup := string(item["text/html"])
	ev := editEvent{typ: "insertFromPaste", entries: entries, textInput: true, text: text}
	if !isTextLike(t) {
		ev.at = c.clipboardTarget(t)
	}
	if isTextLike(t) || c.plainText(t) {
		if ev.data = text; text != "" {
			if !isTextLike(t) {
				ev.entries = js.Undefined
			}
			c.insertEdit(text, ev)
		}
		return
	}
	if !c.selReadWrite(t) {
		return
	}
	if markup == "" {
		if text != "" {
			c.insertPage(t, text, ev)
		}
		return
	}
	ev.text = ""
	c.editPage(t, editAlone, ev, func(e *editor, l *editLine) { e.insertNodes(l, e.pasteNodes(markup)) })
}
