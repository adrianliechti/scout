package browser

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Editing the content of editing hosts (contenteditable, designMode) as
// Chrome does: typing, deleting, line breaks and paragraphs.

// gap is a place between nodes: in parent, before next.
type gap struct{ parent, next *html.Node }

func afterNode(n *html.Node) gap  { return gap{n.Parent, n.NextSibling} }
func beforeNode(n *html.Node) gap { return gap{n.Parent, n} }

// editLine is the paragraph an edit is in and where in it. Its units
// follow what the edit does.
type editLine struct {
	units []caretUnit
	at    int
	gap   gap // where the paragraph is while it has no units
}

func (l *editLine) prev() *caretUnit {
	if l.at == 0 {
		return nil
	}
	return &l.units[l.at-1]
}

func (l *editLine) next() *caretUnit {
	if l.at == len(l.units) {
		return nil
	}
	return &l.units[l.at]
}

// starts and ends report whether the caret is at the start or end of a
// line that breaks set.
func (l *editLine) starts() bool { return l.at == 0 || l.units[l.at-1].r == '\n' }
func (l *editLine) ends() bool   { return l.at == len(l.units) || l.units[l.at].r == '\n' }

func (l *editLine) pos() boundary {
	if len(l.units) == 0 {
		if l.gap.next != nil {
			return boundary{l.gap.parent, nodeIndex(l.gap.next)}
		}
		return boundary{l.gap.parent, nodeLength(l.gap.parent)}
	}
	return unitPos(l.units, l.at)
}

func (e *editor) lineAt(p caretPoint) *editLine {
	l := &editLine{units: slices.Clone(p.r.units), at: p.i}
	if len(l.units) == 0 {
		l.gap = gap{parent: e.host}
	}
	return l
}

// plainText reports whether an editing host takes text only.
func (c *Context) plainText(n *html.Node) bool {
	for ; n != nil; n = n.Parent {
		if v, ok := getAttr(n, "contenteditable"); ok {
			return strings.EqualFold(v, "plaintext-only")
		}
	}
	return false
}

// pageSelection returns the ends of the selection in an editing host.
func (c *Context) pageSelection(t *html.Node) (host *html.Node, a, b caretPoint, ok bool) {
	s := c.docSelection()
	if s.r == nil || !c.isConnected(s.r.start.node) {
		return
	}
	host = c.editingHost(s.r.start.node)
	if host == nil || !containsNode(host, t) && !containsNode(t, host) || c.editingHost(s.r.end.node) != host {
		return nil, a, b, false
	}
	if a, ok = c.caretPointAt(host, s.r.start); !ok {
		return
	}
	if b = a; !s.r.collapsed() {
		if b, ok = c.caretPointAt(host, s.r.end); ok && b.sameRun(a) {
			if b.r = a.r; b.i < a.i {
				b.i = a.i
			}
		}
	}
	return
}

// editRange is what getTargetRanges tells of an edit from a to b.
func (c *Context) editRange(host *html.Node, a, b caretPoint) []liveRange {
	if c.plainText(host) {
		return nil
	}
	from, to := a.pos(), b.pos()
	if a.same(b) {
		return []liveRange{{start: from, end: to}}
	}
	if a.i < len(a.r.units) {
		if u := &a.r.units[a.i]; u.text() {
			from = boundary{u.node, u.start}
		} else if a.sameRun(b) {
			from = boundary{u.node.Parent, nodeIndex(u.node)}
		}
	}
	if b.i == 0 && len(b.r.units) > 0 {
		n := b.r.units[0].node
		to = boundary{n.Parent, nodeIndex(n)}
	}
	return []liveRange{{start: from, end: to}}
}

// editPage makes an edit at the selection of an editing host, which it
// deletes first, and reports whether there was a place for it.
func (c *Context) editPage(t *html.Node, group editGroup, ev editEvent, do func(e *editor, l *editLine)) bool {
	host, a, b, ok := c.pageSelection(t)
	if !ok {
		return false
	}
	if !ev.quiet {
		ev.ranges = c.editRange(host, a, b)
		if !c.beforeInput(t, ev) {
			return true
		}
		if host, a, b, ok = c.pageSelection(t); !ok {
			return true
		}
	}
	e := c.newEditor(host, group)
	_ = c.edit(func() {
		style := c.edits.style
		if !a.same(b) {
			style = typingStyle{chain: e.chainOf(a)}
			style.over = true
		} else if style.at != a.pos() {
			style = typingStyle{}
		}
		e.style = style
		l := e.take(a, b)
		do(e, l)
		e.finish(l, false)
	})
	c.edits.style = typingStyle{}
	c.endEdit(e, ev)
	return true
}

// endEdit tells the page of an edit that was made.
func (c *Context) endEdit(e *editor, ev editEvent) {
	if c.disposed {
		return
	}
	e.done()
	c.restartPageCaret()
	c.selectionChanged()
	c.inputWithData(e.host, "input", ev.typ, ev.data, ev.entries)
	c.showCaret(e.host)
}

// insertPage inserts text, or a line or paragraph break.
func (c *Context) insertPage(t *html.Node, text string, ev editEvent) bool {
	group := editTyping
	if ev.typ == "insertFromPaste" || ev.typ == "insertFromDrop" {
		group = editAlone
	}
	return c.editPage(t, group, ev, func(e *editor, l *editLine) {
		switch ev.typ {
		case "insertParagraph":
			e.breakParagraph(l)
		case "insertLineBreak":
			e.breakLine(l)
		default:
			e.typeText(l, normalizeNewlines(text))
		}
	})
}

// deletePage deletes the selection, or a step from the caret.
func (c *Context) deletePage(t *html.Node, step caretStep, fwd bool, ev editEvent) {
	plan := func() (host *html.Node, a, b caretPoint, collapsed, ok bool) {
		if host, a, b, ok = c.pageSelection(t); ok && a.same(b) {
			if collapsed = true; fwd {
				b = a.move(step, true)
			} else {
				a = b.move(step, false)
			}
		}
		return
	}
	host, a, b, collapsed, ok := plan()
	if !ok {
		return
	}
	if !collapsed {
		step = byChar
	} else if ev.typ == "deleteByCut" {
		return
	}
	if ev.typ == "" {
		ev.typ = deleteType(step, fwd)
	}
	if !ev.quiet {
		ev.ranges = c.editRange(host, a, b)
		if !c.beforeInput(t, ev) {
			return
		}
		if host, a, b, collapsed, ok = plan(); !ok {
			return
		}
	}
	group := editDeleting
	switch {
	case ev.typ == "deleteByCut":
		group = editAlone
	case step != byChar:
		group = editApart
	case fwd:
		group = editTyping
	}
	e := c.newEditor(host, group)
	e.picks = !collapsed
	made := false
	var style typingStyle
	_ = c.edit(func() {
		var l *editLine
		switch {
		case a.same(b):
			if l = e.deleteEmpty(a, fwd); l == nil {
				return
			}
		case collapsed && !a.sameRun(b) && e.cellOf(a) != e.cellOf(b):
			return
		default:
			if rule := e.ruleBetween(a, b); rule != nil && collapsed {
				e.remove(rule)
				made = true
				return
			}
			e.closes = collapsed && (!a.sameRun(b) || a.i < len(a.r.units) && a.r.units[a.i].r == '\n')
			chain := e.chainOf(a)
			l = e.take(a, b)
			if slices.ContainsFunc(chain, func(n *html.Node) bool { return !c.isConnected(n) }) {
				style.chain = chain
			}
		}
		e.finish(l, true)
		made, style.at = true, l.pos()
	})
	if c.edits.style = style; !made {
		return
	}
	c.endEdit(e, ev)
}

// deleteEmpty is for a caret with nothing before it to delete: it leaves
// an empty list, and drops an empty paragraph that is all there is.
func (e *editor) deleteEmpty(p caretPoint, fwd bool) *editLine {
	if fwd || len(p.r.units) > 1 || len(p.r.units) == 1 && !placeholder(p.r.units, 0) {
		return nil
	}
	l := e.lineAt(p)
	if len(l.units) == 0 {
		return nil
	}
	br := l.units[0].node
	if li := e.within(br, "li"); li != nil && !hasContent(li) && li.Parent != e.host {
		e.leaveList(l, li)
		return l
	}
	b := e.blockOf(br)
	if b == e.host || br.Type != html.ElementNode || hasContent(e.host) || p.r.neighbour(true) != nil {
		return nil
	}
	for b.Parent != e.host {
		b = b.Parent
	}
	l.gap = afterNode(b)
	e.remove(b)
	l.units, l.at = nil, 0
	e.bare = true
	return l
}

// finish leaves the caret where the edit ends, on a line that shows.
func (e *editor) finish(l *editLine, deleted bool) {
	switch {
	case e.bare:
	case l.starts() && l.at == len(l.units):
		if p := l.prev(); p != nil && p.text() {
			e.putChars(l, p.node, p.end, "\n")
			l.at--
		} else {
			g := l.gap
			if p != nil {
				g = afterNode(p.node)
			}
			e.putBreak(l, g)
			l.at--
		}
		e.closes = e.closes || deleted && !e.picks
	case deleted:
		e.spaces(l, l.at, nil)
	}
	if n := len(e.picked); n > 0 {
		e.c.selectNodes(e.picked[0], e.picked[n-1], false)
		return
	}
	p := l.pos()
	e.c.collapseSelection(p.node, p.off)
}

// ---------------------------------------------------------------------------
// Structure

// blockOf returns the element whose lines n is on: a block in the host,
// or the host.
func (e *editor) blockOf(n *html.Node) *html.Node {
	for p := n.Parent; p != nil && p != e.host; p = p.Parent {
		if e.c.caretBlock(p) {
			return p
		}
	}
	return e.host
}

// within returns the innermost ancestor of n in the host with a tag.
func (e *editor) within(n *html.Node, tags ...string) *html.Node {
	for ; n != nil && n != e.host; n = n.Parent {
		if isTag(n, tags...) {
			return n
		}
	}
	return nil
}

// nodeAt returns a node on the line of p.
func (e *editor) nodeAt(p caretPoint) *html.Node {
	switch {
	case len(p.r.units) == 0:
		return nil
	case p.i < len(p.r.units):
		return p.r.units[p.i].node
	}
	return p.r.units[p.i-1].node
}

func (e *editor) cellOf(p caretPoint) *html.Node {
	return e.within(e.nodeAt(p), "td", "th", "caption")
}

// ruleBetween returns an <hr> between two paragraphs.
func (e *editor) ruleBetween(a, b caretPoint) (rule *html.Node) {
	if a.sameRun(b) || a.r.end_ == nil || b.r.first == nil {
		return nil
	}
	for n := nextInside(a.r.end_, e.host); n != nil && n != b.r.first; n = nextInside(n, e.host) {
		if isTag(n, "hr") {
			rule = n
		}
	}
	return
}

func nextInside(n, root *html.Node) *html.Node {
	if n.FirstChild != nil {
		return n.FirstChild
	}
	for ; n != nil && n != root; n = n.Parent {
		if n.NextSibling != nil {
			return n.NextSibling
		}
	}
	return nil
}

// childOver returns the child of p that n is in.
func childOver(p, n *html.Node) *html.Node {
	for n != nil && n.Parent != p {
		n = n.Parent
	}
	return n
}

// hasContent reports whether an element holds anything but empty lines.
func hasContent(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		switch {
		case ch.Type == html.TextNode:
			if strings.Trim(ch.Data, " \t\n\r\f") != "" {
				return true
			}
		case ch.Type != html.ElementNode || isTag(ch, "br"):
		case isAtom(ch) || hasContent(ch):
			return true
		}
	}
	return false
}

// isAtom reports whether an element is something by itself.
func isAtom(n *html.Node) bool {
	return n.Namespace != "" || strings.EqualFold(attr(n, "contenteditable"), "false") ||
		isTag(n, "img", "hr", "input", "button", "select", "textarea", "video", "audio", "canvas", "iframe", "embed", "object", "picture", "meter", "progress") ||
		strings.Contains(n.Data, "-")
}

// bareInline reports whether an inline element has nothing left in it.
func (e *editor) bareInline(n *html.Node) bool {
	if n == e.host || n.Type != html.ElementNode || isAtom(n) {
		return false
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.TextNode || ch.Data != "" {
			return false
		}
	}
	return !e.c.caretBlock(n)
}

// prune removes the inline elements around g that are empty.
func (e *editor) prune(g gap) gap {
	for e.bareInline(g.parent) {
		n := g.parent
		g = afterNode(n)
		e.remove(n)
	}
	return g
}

// replace is setText for text of l.
func (e *editor) replace(l *editLine, n *html.Node, off, cnt int, s string) {
	e.setText(n, off, cnt, s)
	if d := utf16Len(s) - cnt; d != 0 {
		for i := range l.units {
			if u := &l.units[i]; u.node == n && u.start >= off+cnt {
				u.start, u.end = u.start+d, u.end+d
			}
		}
	}
}

// deleteUnits deletes units [from, to) of l, leaving the caret there.
func (e *editor) deleteUnits(l *editLine, from, to int) {
	gone := slices.Clone(l.units[from:to])
	l.units = slices.Delete(l.units, from, to)
	l.at = from
	for len(gone) > 0 {
		u, k := gone[0], 1
		if u.text() {
			for k < len(gone) && gone[k].node == u.node {
				k++
			}
			if end := gone[k-1].end; u.start > 0 || end < utf16Len(u.node.Data) {
				l.gap = beforeNode(u.node)
				e.replace(l, u.node, u.start, end-u.start, "")
				gone = gone[k:]
				continue
			}
		}
		g := afterNode(u.node)
		e.remove(u.node)
		l.gap = e.prune(g)
		gone = gone[k:]
	}
}

// take deletes what is between two carets and returns the line it was on,
// joined from two if it reached over paragraphs.
func (e *editor) take(a, b caretPoint) *editLine {
	l := e.lineAt(a)
	if a.sameRun(b) {
		if b.i > a.i {
			e.deleteUnits(l, a.i, b.i)
		}
		return l
	}
	left := l.units[:a.i:a.i]
	right := slices.Clone(b.r.units[b.i:])
	na, nb := e.nodeAt(a), e.nodeAt(b)
	from, to := a.pos(), b.pos()
	if na == nil || nb == nil {
		return l
	}
	blockA, blockB := e.blockOf(na), e.blockOf(nb)
	joined := e.cellOf(a) == e.cellOf(b)
	l.gap = gap{blockA, blockA.FirstChild}
	var before *html.Node
	if top := childOver(blockA, na); top != nil {
		before = top.PrevSibling
	}
	e.clear(commonAncestor(from.node, to.node), &from, &to)
	for i := range right {
		if u := &right[i]; u.node == to.node {
			u.start, u.end = u.start-to.off, u.end-to.off
		}
	}
	for _, n := range []*html.Node{from.node, to.node} {
		if n.Type == html.TextNode {
			p := n.Parent
			if p != nil && n.Data == "" {
				e.remove(n)
			}
			if n = p; n == nil {
				continue
			}
		}
		if n.Parent != nil {
			e.prune(gap{parent: n})
		}
	}
	if l.gap.next = blockA.FirstChild; before != nil {
		l.gap.next = before.NextSibling
	}
	l.units, l.at = left, len(left)
	if !joined {
		if len(right) == 0 && !hasContent(blockB) && blockB.Parent != nil {
			e.insert(blockB, newElement("br", ""), nil)
		}
		return l
	}
	if blockA == blockB {
		l.units = append(l.units, right...)
		return l
	}
	// what is left of the line goes after the caret
	if k := slices.IndexFunc(right, func(u caretUnit) bool { return u.r == '\n' }); k >= 0 {
		rest := &editLine{units: right, at: k}
		if u := right[k]; !u.text() {
			e.splitUp(afterNode(u.node), blockB)
			e.deleteUnits(rest, k, k+1)
		} else if k+1 < len(right) {
			rest.at = k + 1
			e.splitUp(e.gapOf(rest), blockB)
			e.deleteUnits(rest, k, k+1)
		} else {
			e.deleteUnits(rest, k, k+1)
		}
		right = rest.units[:k]
	}
	if len(right) > 0 {
		g := l.gap
		if len(left) > 0 {
			g = afterNode(childOver(blockA, left[len(left)-1].node))
		}
		last := childOver(blockB, right[len(right)-1].node)
		for n := childOver(blockB, right[0].node); n != nil; {
			next := n.NextSibling
			e.insert(g.parent, n, g.next)
			if n == last {
				break
			}
			n = next
		}
		l.units = append(l.units, right...)
	}
	for n := blockB; n != e.host && n.Parent != nil && !containsNode(n, blockA) && !hasContent(n) && !isTag(n, "td", "th", "caption"); {
		p := n.Parent
		e.remove(n)
		n = p
	}
	if n := len(left); n > 0 && n < len(l.units) {
		e.joinText(l, l.units[n-1].node, l.units[n].node)
	}
	if len(left) == 0 && len(l.units) == 0 && l.gap.next != nil && l.gap.next.Parent != l.gap.parent {
		l.gap.next = nil
	}
	return l
}

// joinText makes one node of two texts of l next to each other.
func (e *editor) joinText(l *editLine, a, b *html.Node) {
	if a == b || a.Type != html.TextNode || b.Type != html.TextNode || a.NextSibling != b {
		return
	}
	size := utf16Len(a.Data)
	e.setText(a, size, 0, b.Data)
	e.remove(b)
	for i := range l.units {
		if u := &l.units[i]; u.node == b {
			u.node, u.start, u.end = a, u.start+size, u.end+size
		}
	}
}

// clear removes what is in n from one place to another (nil: its start or
// end), but for the elements either is in.
func (e *editor) clear(n *html.Node, from, to *boundary) {
	if n == nil {
		return
	}
	if n.Type != html.ElementNode {
		a, b := 0, utf16Len(n.Data)
		if from != nil {
			a = from.off
		}
		if to != nil {
			b = to.off
		}
		if n.Type == html.TextNode && b > a {
			e.setText(n, a, b-a, "")
		}
		return
	}
	kids := childNodes(n)
	lo, hi := 0, len(kids)
	in := func(p *boundary) int {
		if p.node == n {
			return -1
		}
		return slices.Index(kids, childOver(n, p.node))
	}
	first, last := -1, -1 // the children the places are in
	if from != nil {
		if first = in(from); first >= 0 {
			lo = first + 1
		} else {
			lo = from.off
		}
	}
	if to != nil {
		if last = in(to); last >= 0 {
			hi = last
		} else {
			hi = to.off
		}
	}
	if first >= 0 && first == last {
		e.clear(kids[first], from, to)
		return
	}
	if first >= 0 {
		e.clear(kids[first], from, nil)
	}
	for i := lo; i < hi; i++ {
		e.remove(kids[i])
	}
	if last >= 0 {
		e.clear(kids[last], nil, to)
	}
}

// gapOf returns the place of the caret between nodes, where text is cut
// in two if needed.
func (e *editor) gapOf(l *editLine) gap {
	p, n := l.prev(), l.next()
	switch {
	case p != nil && p.text() && p.r != '\n':
		if p.end >= utf16Len(p.node.Data) {
			return afterNode(p.node)
		}
		return e.cut(l, p.node, p.end)
	case n != nil && n.text():
		if n.start == 0 {
			return beforeNode(n.node)
		}
		return e.cut(l, n.node, n.start)
	case n != nil:
		return beforeNode(n.node)
	case p != nil:
		return afterNode(p.node)
	}
	return l.gap
}

// cut makes two nodes of a text node.
func (e *editor) cut(l *editLine, n *html.Node, off int) gap {
	i := byteOffset16(n.Data, off)
	tail := newText(n.Data[i:])
	e.setText(n, off, utf16Len(tail.Data), "")
	e.insert(n.Parent, tail, n.NextSibling)
	for i := range l.units {
		if u := &l.units[i]; u.node == n && u.start >= off {
			u.node, u.start, u.end = tail, u.start-off, u.end-off
		}
	}
	return beforeNode(tail)
}

// splitUp makes g a place in top, splitting the elements in between where
// both halves have something.
func (e *editor) splitUp(g gap, top *html.Node) gap {
	for g.parent != top && g.parent != nil {
		p := g.parent
		switch {
		case g.next == nil:
			g = afterNode(p)
		case g.next == p.FirstChild:
			g = beforeNode(p)
		default:
			g = beforeNode(e.splitOne(g))
		}
	}
	return g
}

// splitOne moves what is after g to a copy of its element, after it.
func (e *editor) splitOne(g gap) *html.Node {
	cl := e.c.cloneNodeTree(g.parent, false)
	for n := g.next; n != nil; {
		next := n.NextSibling
		e.insert(cl, n, nil)
		n = next
	}
	e.insert(g.parent.Parent, cl, g.parent.NextSibling)
	return cl
}

// splitBoth splits the elements around g up to and with last, if it isn't
// the host, and returns the start of the innermost copy.
func (e *editor) splitBoth(g gap, last *html.Node) (inner, outer gap) {
	for g.parent != e.host {
		p := g.parent
		if p != last && g.next == nil && isTag(p, "a") {
			g = afterNode(p)
			continue
		}
		cl := e.splitOne(g)
		if inner.parent == nil {
			inner = gap{cl, cl.FirstChild}
		}
		if g = beforeNode(cl); p == last {
			break
		}
	}
	if inner.parent == nil {
		inner = g
	}
	return inner, g
}

// ---------------------------------------------------------------------------
// Text

// putBreak inserts a <br> at g, which is the caret's place.
func (e *editor) putBreak(l *editLine, g gap) {
	br := newElement("br", "")
	e.insert(g.parent, br, g.next)
	l.units = slices.Insert(l.units, l.at, caretUnit{node: br, r: '\n'})
	l.at++
}

// putChars inserts text in a text node, at the caret's place.
func (e *editor) putChars(l *editLine, n *html.Node, off int, s string) {
	e.replace(l, n, off, 0, s)
	e.addUnits(l, n, off, s)
}

func (e *editor) addUnits(l *editLine, n *html.Node, off int, s string) {
	var add []caretUnit
	for _, r := range s {
		k := utf16RuneLen(r)
		add = append(add, caretUnit{node: n, start: off, end: off + k, r: r})
		off += k
	}
	l.units = slices.Insert(l.units, l.at, add...)
	l.at += len(add)
}

// linkOf returns the link a node is in.
func (e *editor) linkOf(n *html.Node) *html.Node {
	a := e.within(n.Parent, "a")
	if a != nil && !hasAttr(a, "href") {
		return nil
	}
	return a
}

// place returns where text goes: in the text before the caret or, at a
// line's start, after it, but not at the end of a link; or a place for a
// new text node.
func (e *editor) place(l *editLine) (n *html.Node, off int, g gap) {
	p, x := l.prev(), l.next()
	var pl, xl *html.Node
	if p != nil {
		pl = e.linkOf(p.node)
	}
	if x != nil {
		xl = e.linkOf(x.node)
	}
	if e.style.over || e.style.chain != nil {
		fits := func(u *caretUnit) bool { return u != nil && u.text() && e.sameChain(u.node, e.style.chain) }
		if fits(p) {
			return p.node, p.end, g
		}
		if fits(x) {
			return x.node, x.start, g
		}
		if len(e.style.chain) > 0 {
			g = e.gapOf(l)
			k, top := len(e.style.chain), e.blockOf(cmpNode(g))
			for k > 0 && containsNode(e.style.chain[k-1], g.parent) {
				k--
				top = e.style.chain[k]
			}
			g = e.splitUp(g, top)
			for _, el := range slices.Backward(e.style.chain[:k]) {
				cl := e.c.cloneNodeTree(el, false)
				e.insert(g.parent, cl, g.next)
				g = gap{parent: cl}
			}
			return nil, 0, g
		}
	}
	switch {
	case p != nil && p.text() && (pl == nil || pl == xl):
		return p.node, p.end, g
	case p != nil && pl != nil && pl != xl:
		g = afterNode(pl)
		if x != nil && x.text() && xl == nil && x.start == 0 && x.node == g.next {
			return x.node, 0, g
		}
		return nil, 0, g
	case x != nil && x.text() && (xl == nil || xl == pl):
		return x.node, x.start, g
	case x != nil && xl != nil && xl != pl:
		return nil, 0, beforeNode(xl)
	}
	return nil, 0, e.gapOf(l)
}

// cmpNode returns a node at g to look for its block from.
func cmpNode(g gap) *html.Node {
	if g.next != nil {
		return g.next
	}
	if g.parent.LastChild != nil {
		return g.parent.LastChild
	}
	return &html.Node{Parent: g.parent}
}

// putText inserts text of one line at the caret.
func (e *editor) putText(l *editLine, s string) {
	if s == "" {
		return
	}
	removed := false
	if l.at < len(l.units) && placeholder(l.units, l.at) && !strings.HasPrefix(e.c.cssDisplay(e.host), "inline") {
		// the line is not empty any more
		if u := l.units[l.at]; u.text() {
			e.replace(l, u.node, u.start, 1, "")
			l.units = l.units[:l.at]
			if l.at == 0 {
				e.putChars(l, u.node, u.start, s)
				return
			}
		} else {
			l.gap = afterNode(u.node)
			e.remove(u.node)
			l.units, removed = l.units[:l.at], true
		}
	}
	n, off, g := (*html.Node)(nil), 0, l.gap
	if !removed || len(e.style.chain) > 0 {
		if n, off, g = e.place(l); removed && len(e.style.chain) == 0 {
			n, g = nil, l.gap
		}
	}
	k := l.at
	if n != nil {
		e.putChars(l, n, off, s)
	} else {
		n = newText(s)
		e.insert(g.parent, n, g.next)
		e.addUnits(l, n, 0, s)
	}
	e.spaces(l, l.at, n)
	if strings.Trim(s, " \t\n\u00a0") != "" {
		if k > 0 {
			n = l.units[k-1].node
		}
		e.spaces(l, k, n)
	}
	if len(e.style.on) > 0 {
		e.typedFormat(l, k)
	}
}

// typeText inserts text, whose lines are paragraphs but where only text
// goes.
func (e *editor) typeText(l *editLine, s string) {
	if s != "\n" && l.at < len(l.units) && placeholder(l.units, l.at) {
		e.closes = true
	}
	if e.c.plainText(e.host) {
		if strings.Contains(s, "\n") && l.at < len(l.units) && placeholder(l.units, l.at) && !l.units[l.at].text() {
			e.deleteUnits(l, l.at, l.at+1)
		}
		e.putText(l, s)
		return
	}
	if s == "\t" && e.c.collapsesSpaces(&html.Node{Type: html.TextNode, Parent: e.contextOf(l)}) {
		g := e.gapOf(l)
		span := newElement("span", "")
		e.insert(g.parent, span, g.next)
		e.setAttr(span, "style", "white-space:pre")
		tab := newText("\t")
		e.insert(span, tab, nil)
		e.addUnits(l, tab, 0, "\t")
		return
	}
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			e.breakParagraph(l)
		}
		e.putText(l, line)
	}
}

// contextOf returns the element the caret is in.
func (e *editor) contextOf(l *editLine) *html.Node {
	if p := l.prev(); p != nil && p.r != '\n' {
		return p.node.Parent
	}
	if n := l.next(); n != nil {
		return n.node.Parent
	}
	if p := l.prev(); p != nil {
		return p.node.Parent
	}
	return l.gap.parent
}

const nbsp = '\u00a0'

// spaces makes the spaces around unit i show, where white space
// collapses: with no-break spaces where an ordinary one would not. In
// nodes other than in (nil: that of the caret) it changes no more than
// that takes.
func (e *editor) spaces(l *editLine, i int, in *html.Node) {
	white := func(k int) bool {
		u := &l.units[k]
		return u.text() && (u.r == ' ' || u.r == '\t' || u.r == nbsp) && e.c.collapsesSpaces(u.node)
	}
	lo, hi := i, i
	for lo > 0 && white(lo-1) {
		lo--
	}
	for hi < len(l.units) && white(hi) {
		hi++
	}
	if lo == hi {
		return
	}
	if in == nil {
		if in = l.units[lo].node; l.at > 0 && l.at <= hi {
			in = l.units[l.at-1].node
		}
	}
	starts := lo == 0 || l.units[lo-1].r == '\n'
	ends := hi == len(l.units) || l.units[hi].r == '\n'
	plain := false // the one before is an ordinary one
	for a := lo; a < hi; {
		n := l.units[a].node
		b := a + 1
		for b < hi && l.units[b].node == n {
			b++
		}
		want := make([]rune, 0, b-a)
		for k := a; k < b; k++ {
			r := ' '
			if k == lo && starts || k == hi-1 && ends || plain || n == in && k == a && b-a > 1 ||
				n != in && l.units[k].r == nbsp {
				r = nbsp
			}
			plain = r == ' '
			want = append(want, r)
		}
		data := toUTF16(n.Data)
		from, to := l.units[a].start, l.units[b-1].end
		// the white space around that doesn't show goes, up to a line
		// break that does
		low, high := 0, len(data)
		if a > 0 && l.units[a-1].node == n {
			low = l.units[a-1].end
		}
		if b < len(l.units) && l.units[b].node == n {
			high = l.units[b].start
		}
		raw := func(k int) bool { return data[k] == ' ' || data[k] >= '\t' && data[k] <= '\r' }
		for from > low && raw(from-1) {
			from--
		}
		for to < high && raw(to) {
			to++
		}
		cur := fromUTF16(data[from:to])
		if s := string(want); s != cur && !(!strings.ContainsRune(cur, nbsp) && s == " ") {
			for k := a; k < b; k++ { // (replace moves only what is after)
				l.units[k].start, l.units[k].end = -1, -1
			}
			e.replace(l, n, from, to-from, s)
			for k := a; k < b; k++ {
				u := &l.units[k]
				u.start, u.end, u.r = from+k-a, from+k-a+1, want[k-a]
			}
		}
		a = b
	}
}

// ---------------------------------------------------------------------------
// Lines and paragraphs

// breakLine starts a new line in the paragraph.
func (e *editor) breakLine(l *editLine) {
	el := e.contextOf(l)
	ws := e.c.cssWhiteSpaceCollapse(el)
	if e.c.plainText(e.host) || ws != "collapse" && !inPre(el) {
		n, off, g := e.place(l)
		k := 1
		if l.at == len(l.units) {
			k = 2 // with one that keeps the new line open
		}
		s := strings.Repeat("\n", k)
		if n != nil {
			e.putChars(l, n, off, s)
		} else {
			n = newText(s)
			e.insert(g.parent, n, g.next)
			e.addUnits(l, n, 0, s)
		}
		l.at -= k - 1
		return
	}
	g := e.gapOf(l)
	if p := l.prev(); p != nil && p.r != '\n' && g.next == nil {
		if a := e.linkOf(p.node); a != nil {
			g = e.splitUp(g, a.Parent)
		}
	}
	e.putBreak(l, g)
	if l.at == len(l.units) {
		e.putBreak(l, afterNode(l.prev().node))
		l.at--
	} else {
		e.spaces(l, l.at, nil)
	}
	if l.at > 1 {
		e.spaces(l, l.at-1, nil)
	}
}

func inPre(n *html.Node) bool {
	for ; n != nil; n = n.Parent {
		if isTag(n, "pre") {
			return true
		}
	}
	return false
}

// paragraphTag is the element of paragraphs the host's own text gets.
func (e *editor) paragraphTag() string {
	if e.c.edits.separator == "p" {
		return "p"
	}
	return "div"
}

// emptyLine makes an element with an empty line the paragraph of l.
func (e *editor) emptyLine(l *editLine, g gap, el *html.Node) {
	e.insert(g.parent, el, g.next)
	l.units, l.at, l.gap = nil, 0, gap{parent: el}
	e.putBreak(l, l.gap)
	l.at = 0
}

// breakParagraph starts a new paragraph.
func (e *editor) breakParagraph(l *editLine) {
	el := e.contextOf(l)
	block := e.host
	if el != e.host {
		if block = el; !e.c.caretBlock(el) {
			block = e.blockOf(el)
		}
	}
	d := e.c.cssDisplay(e.host)
	if inPre(el) || e.within(el, "td", "th", "caption") != nil || isTag(e.host, "td", "th") ||
		block == e.host && strings.HasPrefix(d, "inline") {
		e.breakLine(l)
		return
	}
	top := block
	if li := e.within(el, "li"); li != nil {
		if !hasContent(li) && li.Parent != e.host {
			e.leaveList(l, li)
			return
		}
		top = li
	}
	empty := l.starts() && (l.at == len(l.units) || placeholder(l.units, l.at))
	kept := !empty && l.at == len(l.units)-1 && l.units[l.at].r == '\n' && !l.units[l.at].text()
	if kept {
		l.at++ // a <br> at the end does nothing: it stays
	}
	atEnd := l.at == len(l.units)
	if !atEnd && !empty && !l.starts() {
		e.closes = true
	}
	if top == e.host {
		e.breakHost(l, empty, atEnd)
		return
	}
	if isTag(top, "h1", "h2", "h3", "h4", "h5", "h6") && atEnd && !empty && nextContent(top, l) {
		e.emptyLine(l, afterNode(top), newElement(e.paragraphTag(), ""))
		return
	}
	if empty && l.at < len(l.units) && !l.units[l.at].text() {
		// the <br> goes to the new one
	} else {
		empty = false
	}
	g := e.gapOf(l)
	left := &editLine{units: l.units[:l.at:l.at], at: l.at}
	inner, _ := e.splitBoth(g, top)
	if !kept && left.starts() || empty {
		br := newElement("br", "")
		e.insert(g.parent, br, nil)
	} else {
		e.spaces(left, left.at, nil)
	}
	l.units, l.at, l.gap = slices.Clone(l.units[l.at:]), 0, inner
	if len(l.units) == 0 {
		e.putBreak(l, inner)
		l.at = 0
	} else {
		e.spaces(l, 0, nil)
	}
}

// nextContent reports whether nothing is in a block after the caret.
func nextContent(top *html.Node, l *editLine) bool {
	p := l.prev()
	if p == nil {
		return false
	}
	for n := p.node; n != top; n = n.Parent {
		for s := n.NextSibling; s != nil; s = s.NextSibling {
			if s.Type == html.TextNode && strings.TrimSpace(s.Data) != "" || s.Type == html.ElementNode {
				return false
			}
		}
	}
	return true
}

// breakHost starts a new paragraph in text that is in no block of the
// host: what is after the caret gets one.
func (e *editor) breakHost(l *editLine, empty, atEnd bool) {
	tag := e.paragraphTag()
	switch {
	case empty:
		g := l.gap
		if n := l.next(); n != nil && !n.text() {
			g = afterNode(n.node)
			e.remove(n.node)
			g = e.prune(g)
		}
		g = e.splitUp(g, e.host)
		first := newElement(tag, "")
		e.insert(g.parent, first, g.next)
		e.insert(first, newElement("br", ""), nil)
		e.emptyLine(l, afterNode(first), newElement(tag, ""))
		return
	case l.starts() && !atEnd:
		// an empty one before
		g := e.splitUp(e.gapOf(l), e.host)
		first := newElement(tag, "")
		e.insert(g.parent, first, g.next)
		e.insert(first, newElement("br", ""), nil)
		return
	}
	left := &editLine{units: l.units[:l.at:l.at], at: l.at}
	inner, g := e.splitBoth(e.gapOf(l), nil)
	el := newElement(tag, "")
	n := g.next
	e.insert(g.parent, el, g.next)
	if atEnd && inner.parent != e.host {
		e.insert(el, n, nil) // the copies of the elements around it
	} else if !atEnd {
		for n != nil {
			next := n.NextSibling
			e.insert(el, n, nil)
			n = next
		}
	}
	e.spaces(left, left.at, nil)
	if l.units, l.at = slices.Clone(l.units[l.at:]), 0; !atEnd {
		e.spaces(l, 0, nil)
		return
	}
	if inner.parent == e.host {
		inner = gap{parent: el}
	}
	e.putBreak(l, inner)
	l.at = 0
}

// leaveList takes an empty item out of its list, which it cuts in two
// when it is in the middle.
func (e *editor) leaveList(l *editLine, li *html.Node) {
	e.closes = true
	list := li.Parent
	outer := list.Parent
	items := func(n *html.Node) bool {
		for ; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode {
				return true
			}
		}
		return false
	}
	more := items(li.NextSibling)
	var g gap
	var el *html.Node
	switch {
	case isTag(outer, "li") && outer != e.host && isTag(outer.Parent, "ul", "ol"):
		// an item of the list around it, with the items after
		if more {
			rest := e.splitOne(gap{list, li.NextSibling})
			e.insert(li, rest, nil)
		}
		el, g = li, afterNode(outer)
	case isTag(outer, "ul", "ol"):
		if more {
			e.splitOne(gap{list, li.NextSibling})
		}
		el, g = li, afterNode(list)
	default:
		if more {
			e.splitOne(gap{list, li.NextSibling})
		}
		g = afterNode(list)
		e.remove(li)
	}
	if el != nil {
		e.insert(g.parent, el, g.next)
	} else {
		e.emptyLine(l, g, newElement(e.paragraphTag(), ""))
	}
	if !items(list.FirstChild) {
		e.remove(list)
	}
}

// staticRanges returns StaticRange objects for ranges.
func (c *Context) staticRanges(rs []liveRange) []js.Value {
	var out []js.Value
	for i := range rs {
		out = append(out, c.newStaticRange(&rs[i]).Value())
	}
	return out
}
