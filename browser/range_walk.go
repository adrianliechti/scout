package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Walking what a selection contains, in the order of the light or of the
// flat tree: what it highlights, and its text.

// rangeWalk visits the nodes between two boundaries.
type rangeWalk struct {
	c          *Context
	start, end boundary
	// flat visits the flat tree: shadow trees with what is slotted in them.
	flat bool
	// before visits what is before the start too, muted.
	before bool

	// text visits the units [from, to) of a text node's data; there are
	// none (0, 0) before the start.
	text func(t *html.Node, from, to int)
	// enter visits an element, and returns whether to visit its children
	// and call exit after them.
	enter func(n *html.Node) bool
	exit  func(n *html.Node)

	in, done       bool
	toStart, toEnd map[*html.Node]bool // the nodes the boundaries are in
}

func (c *Context) flatPath(n *html.Node) map[*html.Node]bool {
	out := map[*html.Node]bool{}
	for p := n; p != nil; {
		out[p] = true
		if p.Parent != nil {
			p = p.Parent
		} else {
			p = c.shadowHosts.get(p)
		}
	}
	return out
}

// walk visits root, which contains both boundaries.
func (w *rangeWalk) walk(root *html.Node) {
	w.toStart, w.toEnd = w.c.flatPath(w.start.node), w.c.flatPath(w.end.node)
	if root.Type == html.ElementNode || root.Type == html.TextNode {
		w.node(root)
		return
	}
	w.children(root)
}

func (w *rangeWalk) children(p *html.Node) {
	c := w.c
	if w.flat && p.Type == html.ElementNode {
		if root := c.shadowRoots.get(p); root != nil {
			if p == w.start.node && w.start.off == 0 {
				w.in = true
			}
			if p == w.end.node && w.end.off == 0 {
				w.done = true
				return
			}
			w.children(root)
			return
		}
		if isSlot(p) && c.shadowHosts.get(rootOf(p)) != nil {
			if assigned := c.slottables(p); len(assigned) > 0 {
				for _, n := range assigned {
					if w.node(n); w.done {
						return
					}
				}
				return
			}
		}
	}
	i := 0
	for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
		w.at(p, i)
		if w.done {
			return
		}
		w.node(ch)
		if w.done {
			return
		}
		i++
	}
	w.at(p, i)
}

// at passes the boundary before child i of p.
func (w *rangeWalk) at(p *html.Node, i int) {
	if p == w.start.node && i == w.start.off {
		w.in = true
	}
	if p == w.end.node && i == w.end.off {
		w.done = true
	}
}

func (w *rangeWalk) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		from, to := 0, utf16Len(n.Data)
		if n == w.start.node {
			w.in, from = true, w.start.off
		}
		if n == w.end.node {
			to, w.done = w.end.off, true
		}
		if w.in {
			w.text(n, min(from, to), to)
		} else if w.before {
			w.text(n, 0, 0)
		}
		return
	case html.ElementNode:
	default:
		w.skip(n)
		return
	}
	if !w.in && !w.before && !w.toStart[n] {
		return // before the start
	}
	if !w.enter(n) {
		w.skip(n)
		return
	}
	w.children(n)
	if !w.done {
		w.skip(n) // (a boundary where nothing is visited)
	}
	if !w.done && w.exit != nil {
		w.exit(n)
	}
}

// skip passes the boundaries in n.
func (w *rangeWalk) skip(n *html.Node) {
	if w.toStart[n] {
		w.in = true
	}
	if w.toEnd[n] {
		w.done = true
	}
}

// flatParentElement returns the element of the flat tree that n is in, nil
// for none.
func (c *Context) flatParentElement(n *html.Node) *html.Node {
	p := c.lyFlatParent(n)
	if p != nil && p.Type != html.ElementNode {
		p = c.shadowHosts.get(p)
	}
	return p
}

// selectable reports whether a person can select the content of an
// element: user-select, which its descendants inherit.
func (c *Context) selectable(n *html.Node) bool {
	return n == nil || n.Type != html.ElementNode || c.cssProp(n, "user-select") != "none"
}

// rangeTextWalk is the rendered text of a range, as Chrome's text iterator
// gives it to Selection.toString and the clipboard: white space collapses
// as it does on the page, blocks are on lines of their own, table cells
// are separated by tabs. What user-select excludes is left out.
type rangeTextWalk struct {
	cssTextCollector
	w     rangeWalk
	some  bool // text was emitted
	last  rune // the last character emitted
	moved bool // the range starts at the end of a line before the next text
}

// renderedRangeText returns the text of r.
func (c *Context) renderedRangeText(r *liveRange, flat bool) string {
	if r.collapsed() {
		return ""
	}
	root := c.commonFlatAncestor(r.start.node, r.end.node)
	for root != nil && root.Type == html.ElementNode && !cssTextIsBlockLevel(c.cssDisplay(root)) && c.cssDisplay(root) != "table-cell" {
		// (white space collapses with what is before it in its block)
		if p := c.lyFlatParent(root); p != nil {
			root = p
			continue
		}
		break
	}
	if root == nil {
		return ""
	}
	if root.Type == html.TextNode {
		root = root.Parent
	}
	// an end after an element is the end of the text in it
	end := r.end
	if end.node.Type == html.ElementNode && end.off > 0 {
		n := childAt(end.node, end.off-1)
		for n != nil && n.LastChild != nil {
			n = n.LastChild
		}
		for ; n != nil && n != end.node && !c.caretText(n, false); n = prevInTree(n) {
			if isTag(n, "br") {
				n = nil // (its line break counts)
				break
			}
		}
		if n != nil && n != end.node && cmpBoundary(boundary{n, nodeLength(n)}, r.start) > 0 {
			end = boundary{n, nodeLength(n)}
		}
	}
	t := &rangeTextWalk{cssTextCollector: cssTextCollector{c: c, lineStart: true, prev: '\n'}}
	if s := r.start; s.node.Type == html.ElementNode && s.off > 0 && childAt(s.node, s.off) == nil {
		n := c.textBeforeSpace(s, false)
		t.moved = n != nil && containsNode(s.node, n)
	}
	t.w = rangeWalk{c: c, start: r.start, end: end, flat: flat, before: true, text: t.textNode, enter: t.enter, exit: t.exit}
	t.w.walk(root)
	if t.pendingSpace && !t.spaceMute && end.node.Type == html.TextNode {
		// (it shows if there is more on its line)
		run := c.inlineRun(end.node)
		if run.nodes[len(run.nodes)-1] != end.node || run.after != nil && t.atomic(c.cssDisplay(run.after)) {
			t.flushSpace()
		}
	}
	return t.sb.String()
}

// commonFlatAncestor returns the nearest node that contains a and b,
// through the hosts of shadow trees.
func (c *Context) commonFlatAncestor(a, b *html.Node) *html.Node {
	in := c.flatPath(a)
	for p := b; p != nil; {
		if in[p] {
			return p
		}
		if p.Parent != nil {
			p = p.Parent
		} else {
			p = c.shadowHosts.get(p)
		}
	}
	return nil
}

// char writes a character, if it is within the range.
func (t *rangeTextWalk) char(r rune) {
	if t.w.in {
		t.sb.WriteRune(r)
		t.some = true
		t.last = r
	}
}

// newline ends the line; more adds an empty one (after a paragraph).
func (t *rangeTextWalk) newline(more bool) {
	t.pendingSpace = false
	t.lineStart = true
	t.prev, t.prev2 = '\n', t.prev
	if !t.some {
		return
	}
	if t.last != '\n' {
		t.char('\n')
	}
	if more {
		t.char('\n')
	}
}

func (t *rangeTextWalk) textNode(n *html.Node, from, to int) {
	c := t.c
	p := c.flatParentElement(n)
	if p == nil || !t.w.flat && !c.cssFlatRendered(n, n.Parent) {
		return
	}
	if isTag(p, "details") && !hasAttr(p, "open") {
		return // (only its summary shows)
	}
	hidden := false
	if v := c.cssProp(p, "visibility"); v != "visible" && v != "" {
		hidden = true
	}
	ws, data := c.cssWhiteSpaceCollapse(p), n.Data
	mask := lyTextSecurity(c.cssProp(p, "-webkit-text-security"))
	item := cssIsFlexOrGrid(c.cssDisplay(p))
	if item {
		if strings.TrimLeft(data, " \t\n\r\f") == "" && ws == "collapse" && mask == 0 {
			return
		}
		t.startBlock()
	}
	t.from, t.to = byteOffset16(n.Data, from), byteOffset16(n.Data, to)
	if hidden || !c.selectable(p) {
		t.from, t.to = 0, 0
	}
	if mask != 0 {
		ws, data = "preserve", layout.MaskText(data[t.from:t.to], mask)
		t.from, t.to = 0, len(data)
	}
	t.ranged = true
	at := t.sb.Len()
	c.textOf(&t.cssTextCollector, data, ws, p)
	t.ranged = false
	if s := t.sb.String()[at:]; s != "" {
		t.some = true
		for _, r := range s[max(0, len(s)-4):] {
			t.last = r
		}
	} else if !t.some && t.w.in && n == t.w.start.node && from > 0 {
		t.moved = true
	}
	if item && !t.w.done {
		t.newline(false)
	}
}

// startBlock starts a block: on a new line, if there is text before it, or
// the range starts at the end of the line before.
func (t *rangeTextWalk) startBlock() {
	if !t.some && t.moved && t.w.in {
		t.char('\n')
		t.moved = false
	}
	t.newline(false)
}

func (t *rangeTextWalk) enter(n *html.Node) bool {
	c := t.c
	if !t.w.flat && n.Parent != nil && !c.cssFlatRendered(n, n.Parent) || !c.isRenderedSelf(n) {
		return false
	}
	display := c.cssDisplay(n)
	if display == "none" {
		return false
	}
	if n.Namespace == "" && n.Data == "br" {
		if v := c.cssProp(n, "visibility"); (v == "visible" || v == "") && c.selectable(n) {
			t.pendingSpace = false
			t.char('\n')
			t.lineStart = true
			t.prev, t.prev2 = '\n', t.prev
		}
		return false
	}
	if n.Namespace == "" && (cssReplacedTags[n.Data] || n.Data == "select") {
		if cssTextIsBlockLevel(display) {
			t.startBlock()
			t.newline(false)
			return false
		}
		t.muteSpace()
		t.lineStart = false
		t.prev2, t.prev = t.prev, '￼'
		return false
	}
	if c.cvSkipped(n) {
		return false
	}
	switch block := cssTextIsBlockLevel(display); {
	case block && t.outOfFlow(n):
		t.muteSpace()
		t.lineStart = true
	case block || display == "table-caption":
		t.startBlock()
	case display == "table-cell" || display == "table-row":
		t.pendingSpace = false
		t.lineStart = true
	case t.atomic(display):
		t.muteSpace()
		t.lineStart = true
	}
	return true
}

// outOfFlow reports whether an element is a float or positioned out of the
// flow: no line of its own.
func (t *rangeTextWalk) outOfFlow(n *html.Node) bool {
	if f := t.c.cssProp(n, "float"); f != "" && f != "none" {
		return true
	}
	p := t.c.cssProp(n, "position")
	return p == "absolute" || p == "fixed"
}

func (t *rangeTextWalk) atomic(display string) bool {
	return !cssTextIsBlockLevel(display) && display != "inline" && display != "contents" &&
		!strings.HasPrefix(display, "table-") && !strings.HasPrefix(display, "ruby")
}

// muteSpace writes the space that waits for more text before an atomic
// inline.
func (t *rangeTextWalk) muteSpace() {
	at := t.sb.Len()
	t.flushSpace()
	if t.sb.Len() > at {
		t.some, t.last = true, ' '
	}
}

func (t *rangeTextWalk) exit(n *html.Node) {
	c := t.c
	display := c.cssDisplay(n)
	switch block := cssTextIsBlockLevel(display); {
	case block && t.outOfFlow(n):
		t.pendingSpace = false
	case block || display == "table-caption":
		t.newline(n.Namespace == "" && n.Data == "p")
	case display == "table-cell":
		t.pendingSpace = false
		if !c.cssLastCell(n) {
			t.char('\t')
			t.lineStart = true
			t.prev, t.prev2 = '\t', t.prev
		}
	case display == "table-row":
		t.pendingSpace = false
		if !c.cssLastRow(n) {
			t.newline(false)
		}
	case t.atomic(display):
		t.pendingSpace = false
		t.lineStart = false
		t.prev2, t.prev = t.prev, '￼'
	}
}
