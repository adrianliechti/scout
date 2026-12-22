package browser

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Selecting the text of a page with the mouse: a press puts the selection
// where it is, a drag extends it, by characters, words (a double-click) or
// paragraphs (a triple-click), and Shift extends it from where it began.

type selectUnit int

const (
	selectChars selectUnit = iota
	selectWords
	selectParagraphs
)

// mouseSelection is the selection the mouse made last.
type mouseSelection struct {
	active bool // a press is selecting: moves extend it
	unit   selectUnit
	// from and to are what the press selected (the same boundary for
	// characters): what it extends from
	from, to boundary
	// made is the range it became: a selection made otherwise since is
	// another one
	made *liveRange
	// inside: the press was on selected text, which a drag moves, and a
	// release unselects
	inside bool
	x, y   float64 // where the mouse is
	beyond bool    // it is out of the scroller the press was in, which scrolls
}

// textPoint is the text under or nearest to a point.
type textPoint struct {
	p    boundary
	on   bool       // the point is on the text
	node *html.Node // what the point is on: the text node, or an element
}

// textPointAt returns the position in the rendered text nearest to a
// viewport point: in the innermost element there, on the line nearest to
// it. ok is false for none.
func (c *Context) textPointAt(x, y float64) (tp textPoint, ok bool) {
	t := c.layoutTree()
	if t == nil {
		return tp, false
	}
	hit := c.hitTest(x, y)
	if hit == nil {
		if hit = c.topModal(); hit == nil {
			hit = documentElement(c.doc)
		}
	}
	if hit == nil {
		return tp, false
	}
	tp.node = hit
	sx, sy := c.windowScroll()
	var best *html.Node
	var frag layout.Frag
	bestDy, bestDx := math.Inf(1), math.Inf(1)
	// at returns the point in the coordinates of a text box's fragments
	at := func(b *layout.Box) (float64, float64, bool) {
		px, py := x, y
		if !b.Fixed() {
			px, py = x+sx, y+sy
		}
		return b.Xform().Inverse(px, py)
	}
	s := &lyStyler{c: c}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n != hit {
			if b := t.Box(n); b != nil && (b.IsReplaced() || b.Field != nil) || hasAttr(n, "inert") || n.Namespace == "svg" {
				return
			}
		}
		for _, ch := range s.Children(n, nil) {
			if ch.Type == html.ElementNode {
				walk(ch)
				continue
			}
			if ch.Type != html.TextNode {
				continue
			}
			b := t.Box(ch)
			if b == nil || len(b.Frags) == 0 {
				continue
			}
			px, py, ok := at(b)
			if !ok {
				continue
			}
			for _, f := range b.Frags {
				if f.End <= f.Start {
					continue
				}
				ln := b.LineOf(&f)
				dy := math.Max(0, math.Max(ln.Y-py, py-(ln.Y+ln.H)))
				dx := math.Max(0, math.Max(f.X-px, px-(f.X+f.W)))
				if f.Vertical {
					dy = math.Max(0, math.Max(f.Y-py, py-(f.Y+f.H)))
					dx = math.Max(0, math.Max(ln.X-px, px-(ln.X+ln.W)))
					dx, dy = dy, dx // (across the line first: x on a vertical one)
				}
				if dy < bestDy || dy == bestDy && dx < bestDx {
					best, frag, bestDy, bestDx = ch, f, dy, dx
				}
			}
		}
	}
	walk(hit)
	if best == nil {
		return tp, false
	}
	b := t.Box(best)
	if bestDy > 0 {
		// above or below the text: the start or the end of its line
		px, py, _ := at(b)
		ln := b.LineOf(&frag)
		before := py < ln.Y
		if frag.Vertical {
			before = px < ln.X != b.Style.WritingMode.FlowRL()
		}
		tp.p = c.lineEnd(best, frag.Line, before)
		return tp, true
	}
	px, py, _ := at(b)
	if px >= frag.X && px < frag.X+frag.W && py >= frag.Y && py < frag.Y+frag.H {
		tp.on, tp.node = true, best
	}
	if frag.Vertical {
		px = frag.X + frag.W/2
	} else {
		py = frag.Y + frag.H/2
	}
	off, ok := t.TextOffsetAt(best, px, py)
	if !ok {
		return tp, false
	}
	tp.p = boundary{best, utf16Len(best.Data[:off])}
	if !c.selectable(c.flatParentElement(best)) {
		// what cannot be selected ends a selection where the text after it
		// starts
		if n := c.selectableAfter(best); n != nil {
			tp.p = boundary{n.Parent, nodeIndex(n)}
		}
	}
	return tp, true
}

// lineEnd returns the start or the end of line i of the block container
// that text node n is in.
func (c *Context) lineEnd(n *html.Node, i int, start bool) boundary {
	t := c.layoutTree()
	box := t.Box(n).Container()
	r := c.inlineRun(n)
	var p boundary
	for _, m := range r.nodes {
		b := t.Box(m)
		if b == nil || b.Container() != box {
			continue
		}
		for _, f := range b.Frags {
			if f.Line != i || f.End <= f.Start {
				continue
			}
			if start {
				if p.node == nil {
					p = boundary{m, utf16Len(m.Data[:f.Start])}
				}
			} else {
				p = boundary{m, utf16Len(m.Data[:f.End])}
			}
		}
	}
	return p
}

// selectPress starts a selection with a press at m, which on selected text
// may start a drag of it, and reports whether moves extend it.
func (c *Context) selectPress(target *html.Node, m MouseInit) bool {
	ms := &c.mouse.text
	*ms = mouseSelection{made: ms.made, unit: ms.unit, from: ms.from, to: ms.to}
	tp, ok := c.textPointAt(m.X, m.Y)
	n, on := target, target
	if tp.on {
		n, on = c.flatParentElement(tp.node), tp.node
	}
	if !c.selectable(n) || c.isInert(n) {
		return false
	}
	sel := c.docSelection()
	shift := m.Modifiers&8 != 0
	if tp.on && m.ClickCount < 2 && !shift && sel.r != nil && !sel.r.collapsed() && c.inSelection(tp.p, sel.r) {
		ms.inside = true
		return false
	}
	if m.Button == 0 && (c.dragSource(target) != nil || inSVGLink(target)) {
		return false // (a link, an image: a press drags it)
	}
	if m.ClickCount == 2 && !shift && sel.r != nil && !sel.r.collapsed() {
		return false // (the first click selected something)
	}
	made := sel.r
	if !c.fire(on, "selectstart", true, true) || c.disposed || !ok || !c.isConnected(tp.p.node) {
		return false
	}
	if shift && sel.r != nil && c.isConnected(sel.r.start.node) {
		if ms.made == nil || ms.made != made || made != sel.r {
			a := sel.anchor()
			ms.unit, ms.from, ms.to = selectChars, a, a
		}
		ms.active = m.Button == 0
		c.extendMouseSelection(tp.p)
		return ms.active
	}
	switch {
	case m.ClickCount >= 3:
		ms.unit = selectParagraphs
	case m.ClickCount == 2:
		ms.unit = selectWords
	default:
		ms.unit = selectChars
	}
	ms.from, ms.to = c.unitAt(tp.p, ms.unit)
	ms.active = m.Button == 0
	c.extendMouseSelection(tp.p)
	return ms.active
}

// inSelection reports whether a position is within r.
func (c *Context) inSelection(p boundary, r *liveRange) bool {
	if rootOf(p.node) != rootOf(r.start.node) {
		if p = c.rescope(p, rootOf(r.start.node), false); p.node == nil {
			return false
		}
	}
	if cmpBoundary(r.start, p) > 0 {
		return false
	}
	// (a selection of whole lines ends where the next one starts)
	return cmpBoundary(p, r.end) <= 0 || c.startsLine(p) && cmpBoundary(c.endBackward(p), r.end) <= 0
}

// startsLine reports whether a position in text is at the start of its
// paragraph or after a line break.
func (c *Context) startsLine(p boundary) bool {
	if p.node.Type != html.TextNode {
		return false
	}
	if start, end := c.textExtent(p.node); end == 0 || byteOffset16(p.node.Data, p.off) > start {
		return false
	}
	r := c.inlineRun(p.node)
	if i := slices.Index(r.nodes, p.node); i > 0 {
		b := c.endBackward(p)
		return strings.HasSuffix(b.node.Data[:byteOffset16(b.node.Data, b.off)], "\n")
	}
	n := r.before
	return n == nil || isTag(n, "br") || c.beyondLine(n)
}

// beyondLine reports whether an element is not on the lines around it: a
// block, or one taken out of the flow.
func (c *Context) beyondLine(n *html.Node) bool {
	ps := c.cssProp(n, "position")
	return ps == "absolute" || ps == "fixed" || cssTextIsBlockLevel(c.cssDisplay(n))
}

// selectMove extends the selection to the mouse.
func (c *Context) selectMove(m MouseInit) {
	ms := &c.mouse.text
	ms.x, ms.y = m.X, m.Y
	if ms.made == nil || c.docSelection().r != ms.made || !c.isConnected(ms.from.node) || !c.isConnected(ms.to.node) {
		ms.active = false // (the page made another)
		return
	}
	if tp, ok := c.textPointAt(m.X, m.Y); ok {
		c.extendMouseSelection(tp.p)
	}
	if n, _, _ := c.selectScroller(); n != nil && !ms.beyond {
		ms.beyond = true
		c.queueFrame(time.Time{})
	}
}

// selectScrollZone is how far inside of a scroller's edges a selection's
// drag starts to scroll it (Blink's kAutoscrollBeltSize).
const selectScrollZone = 20

// selectScroller returns the scroller that a selection's drag to its edge
// or beyond scrolls, and by how much: as far as the mouse is in the zone.
func (c *Context) selectScroller() (n *html.Node, dx, dy float64) {
	ms := &c.mouse.text
	if !ms.active || ms.from.node == nil || !c.isConnected(ms.from.node) {
		return nil, 0, 0
	}
	// where the mouse is in the zone inside of border box o, from that of
	// padding box r
	past := func(o, r rect) (dx, dy float64) {
		in := func(v, olo, ohi, lo, hi float64) float64 {
			switch {
			case v < olo+selectScrollZone:
				return v - lo - selectScrollZone
			case v > ohi-selectScrollZone:
				return v - hi + selectScrollZone + 1
			}
			return 0
		}
		return in(ms.x, o.x, o.x+o.w, r.x, r.x+r.w), in(ms.y, o.y, o.y+o.h, r.y, r.y+r.h)
	}
	for p := c.flatParentElement(ms.from.node); p != nil; p = c.flatParentElement(p) {
		if c.isRootScroller(p) {
			break
		}
		b := c.lyBox(p).ScrollBox()
		if b == nil || b.Style == nil || !b.IsScrollContainer() {
			continue
		}
		dx, dy = past(c.toViewport(b, b.Xform().Rect(b.BorderBox())), c.toViewport(b, b.Xform().Rect(b.PaddingBox())))
		if !userScrolls(b.Style.OverflowX) {
			dx = 0
		}
		if !userScrolls(b.Style.OverflowY) {
			dy = 0
		}
		if c.scrollsBy(p, dx, dy) {
			return p, dx, dy
		}
	}
	vw, vh := c.viewport()
	dx, dy = past(rect{0, 0, vw, vh}, rect{0, 0, vw, vh})
	ux, uy := c.ViewportUserScrolls()
	if !ux {
		dx = 0
	}
	if !uy {
		dy = 0
	}
	if root := documentElement(c.doc); root != nil && c.scrollsBy(root, dx, dy) {
		return root, dx, dy
	}
	return nil, 0, 0
}

// scrollsBy reports whether scroller n can scroll by some of (dx, dy).
func (c *Context) scrollsBy(n *html.Node, dx, dy float64) bool {
	if dx == 0 && dy == 0 {
		return false
	}
	mx, my, ok := c.maxScroll(n)
	if !ok {
		return false
	}
	x, y := c.elementScroll(n)
	lo, hi := c.scrollRangeX(n, mx)
	top, bottom := c.scrollRangeY(n, my)
	return min(max(x+dx, lo), hi) != x || min(max(y+dy, top), bottom) != y
}

// stepSelectScroll scrolls, in a frame, where the mouse drags a selection
// beyond the edge.
func (c *Context) stepSelectScroll() {
	ms := &c.mouse.text
	if !ms.beyond {
		return
	}
	n, dx, dy := c.selectScroller()
	if n == nil {
		ms.beyond = false
		return
	}
	x, y := c.elementScroll(n)
	c.scrollElement(n, x+dx, y+dy, scrollByUser)
	if tp, ok := c.textPointAt(ms.x, ms.y); ok {
		c.extendMouseSelection(tp.p)
	}
}

// selectRelease ends the press.
func (c *Context) selectRelease(m MouseInit) {
	ms := &c.mouse.text
	ms.active, ms.beyond = false, false
	if !ms.inside {
		return
	}
	ms.inside = false
	if m.Button != 0 {
		return
	}
	// a click on selected text unselects it: there is a caret only where
	// text is edited
	tp, ok := c.textPointAt(m.X, m.Y)
	if ok && c.isEditable(c.flatParentElement(tp.p.node)) {
		c.collapseSelection(tp.p.node, tp.p.off)
		c.restartPageCaret()
	} else {
		c.setSelection(nil, nil, 0)
	}
	c.selectionChanged()
}

// extendMouseSelection makes the selection reach from what the press
// selected to p.
func (c *Context) extendMouseSelection(p boundary) {
	ms := &c.mouse.text
	from, to := ms.from, ms.to
	p = c.editingBound(from, p)
	a, b := p, p
	if ms.unit != selectChars {
		a, b = c.unitAt(p, ms.unit)
	}
	a, b = c.selectAll(a, b)
	from, to = c.selectAll(from, to)
	if root := c.commonScope(from.node, p.node); root != nil {
		from, to = c.rescope(from, root, false), c.rescope(to, root, true)
		a, b = c.rescope(a, root, false), c.rescope(b, root, true)
	}
	if from.node == nil || to.node == nil || a.node == nil || b.node == nil {
		return
	}
	anchor, focus := from, b
	if cmpBoundary(a, from) < 0 {
		anchor, focus = to, a
	} else if cmpBoundary(focus, to) < 0 {
		focus = to
	}
	switch cmp := cmpBoundary(anchor, focus); {
	case cmp < 0:
		if a, b := c.startForward(anchor), c.endBackward(focus); cmpBoundary(a, b) < 0 {
			anchor, focus = a, b
		}
	case cmp > 0:
		if a, b := c.startForward(focus), c.endBackward(anchor); cmpBoundary(a, b) < 0 {
			anchor, focus = b, a
		}
	}
	s := c.docSelection()
	if s.r != nil && s.r == ms.made && s.anchor() == anchor && s.focus() == focus {
		return
	}
	if cmpBoundary(focus, anchor) < 0 {
		c.setSelection(&liveRange{start: focus, end: anchor}, nil, -1)
	} else {
		c.setSelection(&liveRange{start: anchor, end: focus}, nil, 1)
	}
	ms.made = s.r
	c.restartPageCaret()
	c.selectionChanged()
}

// restartPageCaret shows the caret now, before it blinks.
func (c *Context) restartPageCaret() { c.caretSince = time.Now() }

// commonScope returns the root of the innermost tree that contains a and b
// or the hosts of the shadow trees they are in.
func (c *Context) commonScope(a, b *html.Node) *html.Node {
	in := map[*html.Node]bool{}
	for n := a; n != nil; {
		r := rootOf(n)
		in[r] = true
		n = c.shadowHosts.get(r)
	}
	for n := b; n != nil; {
		r := rootOf(n)
		if in[r] {
			return r
		}
		n = c.shadowHosts.get(r)
	}
	return nil
}

// rescope returns a boundary of a tree within shadow trees of root's as
// one of root's: before the host, or after it for an end.
func (c *Context) rescope(p boundary, root *html.Node, end bool) boundary {
	for rootOf(p.node) != root {
		host := c.shadowHosts.get(rootOf(p.node))
		if host == nil || host.Parent == nil {
			return boundary{}
		}
		i := nodeIndex(host)
		if end {
			i++
		}
		p = boundary{host.Parent, i}
	}
	return p
}

// editingHost returns the outermost editable element n is in, nil for
// none.
func (c *Context) editingHost(n *html.Node) *html.Node {
	if n.Type != html.ElementNode {
		n = c.flatParentElement(n)
	}
	var host *html.Node
	for ; n != nil && n.Type == html.ElementNode && c.isEditable(n); n = n.Parent {
		host = n
	}
	return host
}

// editingBound keeps the end of a selection that starts at from on its
// side of the borders of editable content: a selection that starts in an
// editing host ends in it, others do not end in one.
func (c *Context) editingBound(from, p boundary) boundary {
	h, g := c.editingHost(from.node), c.editingHost(p.node)
	if h == g {
		return p
	}
	if rootOf(from.node) != rootOf(p.node) {
		return from
	}
	back := cmpBoundary(p, from) < 0
	if h != nil {
		if back {
			if t := c.textAfter(boundary{h, 0}); t != nil && containsNode(h, t) {
				return boundary{t, 0}
			}
			return boundary{h, 0}
		}
		if t := c.textBefore(boundary{h, nodeLength(h)}); t != nil && containsNode(h, t) {
			return boundary{t, nodeLength(t)}
		}
		return boundary{h, nodeLength(h)}
	}
	if back {
		return boundary{g, nodeLength(g)}
	}
	return boundary{g, 0}
}

// selectAll grows a span to the elements with user-select: all it touches.
func (c *Context) selectAll(a, b boundary) (boundary, boundary) {
	all := func(n *html.Node) *html.Node {
		if n = c.flatParentElement(n); n == nil {
			return nil
		}
		var out *html.Node
		for ; n != nil && n.Type == html.ElementNode && c.cssProp(n, "user-select") == "all"; n = n.Parent {
			out = n
		}
		return out
	}
	if n := all(a.node); n != nil {
		if t := c.textAfter(boundary{n, 0}); t != nil && containsNode(n, t) {
			a = boundary{t, 0}
		}
	}
	if n := all(b.node); n != nil {
		if t := c.textBefore(boundary{n, nodeLength(n)}); t != nil && containsNode(n, t) {
			b = boundary{t, nodeLength(t)}
		}
	}
	return a, b
}

// unitAt returns the word or paragraph around p, or p.
func (c *Context) unitAt(p boundary, unit selectUnit) (boundary, boundary) {
	if unit == selectChars || p.node.Type != html.TextNode {
		return p, p
	}
	if unit == selectWords {
		if !c.selectable(c.flatParentElement(p.node)) {
			return p, p
		}
		return c.wordAt(p)
	}
	return c.paragraphAt(p)
}

// textRun is the text of a line of inline content, between the starts and
// ends of blocks and line breaks: its nodes and where they are in it.
type textRun struct {
	s             string
	nodes         []*html.Node
	at            []int      // the byte each node's data starts at
	block         *html.Node // the block container it is in
	before, after *html.Node // the elements at its ends, nil for the block's
}

// pos returns the boundary at byte i of the run; end prefers the end of a
// node's text to the start of the next's.
func (r *textRun) pos(i int, end bool) boundary {
	for k := len(r.nodes) - 1; k >= 0; k-- {
		if i > r.at[k] || i == r.at[k] && (!end || k == 0) {
			d := r.nodes[k].Data
			return boundary{r.nodes[k], utf16Len(d[:min(i-r.at[k], len(d))])}
		}
	}
	return boundary{r.nodes[0], 0}
}

// inlineRun returns the run of text that text node t is in.
func (c *Context) inlineRun(t *html.Node) *textRun {
	block := c.flatParentElement(t)
	for block != nil {
		if d := c.cssDisplay(block); d != "inline" && d != "contents" && !strings.HasPrefix(d, "ruby") {
			break
		}
		p := c.flatParentElement(block)
		if p == nil {
			break
		}
		block = p
	}
	r := &textRun{block: block}
	found, done := false, false
	var sb strings.Builder
	cut := func(n *html.Node) {
		if found {
			r.after, done = n, true
			return
		}
		r.before, r.nodes, r.at = n, nil, nil
		sb.Reset()
	}
	s := &lyStyler{c: c}
	tree := c.layoutTree()
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for _, ch := range s.Children(n, nil) {
			if done {
				return
			}
			switch ch.Type {
			case html.TextNode:
				if ch == t {
					found = true
				}
				if b := tree.Box(ch); ch == t || b != nil && len(b.Frags) > 0 {
					r.nodes, r.at = append(r.nodes, ch), append(r.at, sb.Len())
					sb.WriteString(ch.Data)
				}
			case html.ElementNode:
				d := c.cssDisplay(ch)
				switch {
				case d == "none" || !c.isRenderedSelf(ch):
				case isTag(ch, "br") || cssTextIsBlockLevel(d) || d != "inline" && d != "contents" || tree.Box(ch) != nil && tree.Box(ch).IsReplaced():
					if ps := c.cssProp(ch, "position"); (ps == "absolute" || ps == "fixed") && !containsNode(ch, t) {
						if len(r.nodes) == 0 {
							r.before = ch
						}
						continue
					}
					cut(ch)
				default:
					walk(ch)
				}
			}
		}
	}
	if block != nil {
		walk(block)
	}
	if !found {
		return &textRun{s: t.Data, nodes: []*html.Node{t}, at: []int{0}, block: block}
	}
	r.s = sb.String()
	return r
}

// textExtent returns where the rendered text of n starts and ends in its
// data.
func (c *Context) textExtent(n *html.Node) (start, end int) {
	if b := c.layoutTree().Box(n); b != nil && len(b.Frags) > 0 {
		start, end = b.Frags[0].Start, b.Frags[0].End
		for _, f := range b.Frags {
			start, end = min(start, f.Start), max(end, f.End)
		}
		return start, end
	}
	return 0, 0
}

// textIn returns the first or the last text node with rendered text in n.
func (c *Context) textIn(n *html.Node, last bool) (t *html.Node) {
	s := &lyStyler{c: c}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for _, ch := range s.Children(n, nil) {
			if t != nil && !last {
				return
			}
			if ch.Type == html.ElementNode {
				walk(ch)
			} else if _, end := c.textExtent(ch); ch.Type == html.TextNode && end > 0 {
				t = ch
			}
		}
	}
	walk(n)
	return t
}

// startForward returns the last of the positions equivalent to p, the
// start of a range: at the end of a text the start of the one after it on
// the line, or before what follows (Blink's MostForwardCaretPosition).
func (c *Context) startForward(p boundary) boundary {
	if p.node.Type != html.TextNode {
		return p
	}
	if _, end := c.textExtent(p.node); end == 0 || byteOffset16(p.node.Data, p.off) < end {
		return p
	}
	r := c.inlineRun(p.node)
	next := r.after
	if i := slices.Index(r.nodes, p.node); i+1 < len(r.nodes) {
		next = r.nodes[i+1]
	} else if next == nil || next.Parent == nil || cssTextIsBlockLevel(c.cssDisplay(next)) {
		return p
	} else if t := c.textIn(next, false); t == nil {
		return boundary{next.Parent, nodeIndex(next)}
	} else {
		next = t
	}
	start, _ := c.textExtent(next)
	return boundary{next, utf16Len(next.Data[:start])}
}

// endBackward returns the first of the positions equivalent to p, the end
// of a range: at the start of a text the end of the one before it on the
// line, or after what comes before (Blink's MostBackwardCaretPosition).
func (c *Context) endBackward(p boundary) boundary {
	if p.node.Type != html.TextNode {
		return p
	}
	if start, end := c.textExtent(p.node); end == 0 || byteOffset16(p.node.Data, p.off) > start {
		return p
	}
	r := c.inlineRun(p.node)
	prev := r.before
	if i := slices.Index(r.nodes, p.node); i > 0 {
		prev = r.nodes[i-1]
	} else if prev == nil && r.block != nil && r.block.Type == html.ElementNode {
		return boundary{r.block, 0}
	} else if prev == nil || prev.Parent == nil {
		return p
	} else if !isTag(prev, "br") && c.beyondLine(prev) {
		// (the start of the inline element it is in)
		for n := c.flatParentElement(p.node); n != nil && n != r.block; n = c.flatParentElement(n) {
			p = boundary{n, 0}
		}
		return p
	} else if t := c.textIn(prev, true); t == nil {
		return boundary{prev.Parent, nodeIndex(prev) + 1}
	} else {
		prev = t
	}
	_, end := c.textExtent(prev)
	if strings.HasPrefix(prev.Data[end:], "\n") && c.cssWhiteSpaceCollapse(c.flatParentElement(prev)) != "collapse" {
		end++
	}
	return boundary{prev, utf16Len(prev.Data[:end])}
}

// wordAt returns the word around p, or the spaces or the sign it is at. At
// the end of a paragraph it is the paragraph's end, at the end of the
// document the last word.
func (c *Context) wordAt(p boundary) (boundary, boundary) {
	r := c.inlineRun(p.node)
	i := 0
	for k, n := range r.nodes {
		if n == p.node {
			i = r.at[k] + byteOffset16(n.Data, p.off)
		}
	}
	if strings.TrimRight(r.s[i:], " \t\n\r\f") == "" {
		if t := c.nextParagraph(p.node); t.node != nil {
			return p, t
		}
		i = max(0, len(strings.TrimRight(r.s, " \t\n\r\f"))-1)
	}
	for _, w := range js.Words(r.s) {
		if i < w.End {
			return r.pos(w.Start, false), r.pos(w.End, true)
		}
	}
	return p, p
}

// nextParagraph returns the start of the paragraph after the one of text
// node t, where a selection of all of t's ends; nothing in the last, or in
// the last of a table cell or an editing host.
func (c *Context) nextParagraph(t *html.Node) boundary {
	r := c.inlineRun(t)
	last := r.nodes[len(r.nodes)-1]
	n := c.selectableAfter(last)
	if n == nil || c.editingHost(n) != c.editingHost(t) || c.cellOf(n) != c.cellOf(t) {
		return boundary{}
	}
	return boundary{n.Parent, nodeIndex(n)}
}

// selectableAfter returns the next text node after t that shows text a
// person can select.
func (c *Context) selectableAfter(t *html.Node) *html.Node {
	n := c.textAfterSpace(boundary{t, nodeLength(t)}, false)
	for ; n != nil; n = c.textAfterSpace(boundary{n, nodeLength(n)}, false) {
		if b := c.layoutTree().Box(n); b != nil && len(b.Frags) > 0 && c.selectable(c.flatParentElement(n)) {
			break
		}
	}
	return n
}

// cellOf returns the table cell n is in, nil for none.
func (c *Context) cellOf(n *html.Node) *html.Node {
	for p := c.flatParentElement(n); p != nil; p = c.flatParentElement(p) {
		if c.cssDisplay(p) == "table-cell" {
			return p
		}
	}
	return nil
}

// paragraphAt returns the paragraph around p with its end.
func (c *Context) paragraphAt(p boundary) (boundary, boundary) {
	r := c.inlineRun(p.node)
	from, to := 0, len(r.s)
	broken := false
	if c.cssWhiteSpaceCollapse(c.flatParentElement(p.node)) != "collapse" {
		// (preserved line breaks end paragraphs too)
		i := 0
		for k, n := range r.nodes {
			if n == p.node {
				i = r.at[k] + byteOffset16(n.Data, p.off)
			}
		}
		from = strings.LastIndexByte(r.s[:i], '\n') + 1
		if j := strings.IndexByte(r.s[i:], '\n'); j >= 0 {
			to, broken = i+j+1, true
		}
	} else {
		lead := len(r.s) - len(strings.TrimLeft(r.s, " \t\n\r\f"))
		from = lead
		to = max(from, len(strings.TrimRight(r.s, " \t\n\r\f")))
	}
	a, b := r.pos(from, false), r.pos(to, true)
	if !broken {
		if t := c.nextParagraph(p.node); t.node != nil {
			b = t
		}
	}
	return a, b
}

// selectionToField takes the document's selection to a text control that
// gets the focus: seen from the document, it is before the control.
func (c *Context) selectionToField(n *html.Node) {
	if c.ranges == nil && c.realmIfMade == nil || n.Parent == nil {
		return
	}
	p := boundary{n.Parent, nodeIndex(n)}
	if s := c.docSelection(); s.r != nil && s.r.collapsed() && s.r.start == p {
		return
	}
	// (the control gets the selectionchange event)
	c.collapseSelection(p.node, p.off)
	s := c.docSelection()
	s.told = selectionTold{some: true, r: *s.r, dir: s.dir}
	c.scheduleSelectionChange(n)
}
