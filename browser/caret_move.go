package browser

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Where a caret can be in what is laid out, and where the keys move it:
// by characters, words, lines and paragraphs, in the positions of the
// document that Chrome gives them.

// caretUnit is something a caret goes past at once: a character shown, a
// line break ('\n') or an element like an image ('\ufffc').
type caretUnit struct {
	node       *html.Node
	start, end int // in the node's data: UTF-16 units
	from, to   int // bytes
	r          rune
}

func (u *caretUnit) text() bool { return u.node.Type == html.TextNode }

// caretRun is a paragraph as a caret goes through it: what is shown of
// text and other inline content between two block boundaries. There are
// stops 0 to last(), each before the unit of that number.
type caretRun struct {
	c           *Context
	root        *html.Node
	units       []caretUnit
	first, end_ *html.Node // its first and last leaves
	s           string     // the units' characters
}

const objectRune = '\ufffc'

// caretScope returns what the caret at p stays in: its editing host, or
// the document.
func (c *Context) caretScope(p boundary) *html.Node {
	if h := c.editingHost(p.node); h != nil {
		return h
	}
	return rootElement(p.node)
}

func rootElement(n *html.Node) *html.Node {
	for n.Parent != nil && n.Parent.Type == html.ElementNode {
		n = n.Parent
	}
	return n
}

const (
	caretSkip  = iota // nothing for a caret
	caretBreak        // nor this, but it ends a paragraph
	caretLeaf
	caretInto // something with leaves in it
)

func (c *Context) caretKind(t *layout.Tree, root, n *html.Node) int {
	switch n.Type {
	case html.TextNode:
		if t.HasText(n) {
			return caretLeaf
		}
		return caretSkip
	case html.ElementNode:
	default:
		return caretSkip
	}
	d := c.cssDisplay(n)
	if d == "none" {
		return caretSkip
	}
	b := t.Box(n)
	switch {
	case b == nil && d != "contents":
		return caretSkip
	case isTag(n, "br", "button") || b != nil && b.IsReplaced() || c.shadowRoots.get(n) != nil:
		return caretLeaf
	case isTag(n, "hr"):
		return caretBreak
	case strings.EqualFold(attr(n, "contenteditable"), "false") && c.isEditable(root):
		if strings.HasPrefix(d, "inline") {
			return caretLeaf
		}
		return caretBreak
	}
	if ps := c.cssProp(n, "position"); ps == "absolute" || ps == "fixed" {
		return caretSkip
	}
	return caretInto
}

// caretBlock reports whether an element starts and ends a paragraph.
func (c *Context) caretBlock(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch d := c.cssDisplay(n); d {
	case "inline", "contents":
		return false
	case "inline-block", "inline-flex", "inline-grid", "inline-table":
		t := c.layoutTree()
		return c.caretKind(t, n, n) == caretInto
	default:
		return !strings.HasPrefix(d, "ruby")
	}
}

func siblingOf(n *html.Node, fwd bool) *html.Node {
	if fwd {
		return n.NextSibling
	}
	return n.PrevSibling
}

// caretScan returns the first leaf from n on (forward or back), a child of
// parent, or nil for its end, and whether a paragraph ends on the way.
func (c *Context) caretScan(root, parent, n *html.Node, fwd bool) (leaf *html.Node, crossed bool) {
	t := c.layoutTree()
	for {
		for n == nil {
			if parent == root || parent == nil {
				return nil, true
			}
			crossed = crossed || c.caretBlock(parent)
			n, parent = siblingOf(parent, fwd), parent.Parent
		}
		switch c.caretKind(t, root, n) {
		case caretSkip:
			n = siblingOf(n, fwd)
		case caretBreak:
			n, crossed = siblingOf(n, fwd), true
		case caretLeaf:
			return n, crossed || c.caretBlock(n)
		default:
			crossed = crossed || c.caretBlock(n)
			if parent = n; fwd {
				n = n.FirstChild
			} else {
				n = n.LastChild
			}
		}
	}
}

// caretNext returns the leaf after (or before) a leaf.
func (c *Context) caretNext(root, leaf *html.Node, fwd bool) (*html.Node, bool) {
	n, crossed := c.caretScan(root, leaf.Parent, siblingOf(leaf, fwd), fwd)
	return n, crossed || c.caretBlock(leaf)
}

// caretRunOf returns the paragraph a leaf is in.
func (c *Context) caretRunOf(root, leaf *html.Node) *caretRun {
	first := leaf
	for {
		n, crossed := c.caretNext(root, first, false)
		if n == nil || crossed {
			break
		}
		first = n
	}
	r := &caretRun{c: c, root: root, first: first}
	var sb strings.Builder
	space := true // the character before is a space that takes in more
	add := func(u caretUnit) {
		r.units = append(r.units, u)
		sb.WriteRune(u.r)
	}
	drop := func() { // a collapsible space before a break is not shown
		if k := len(r.units); k > 0 && r.units[k-1].r == ' ' && r.units[k-1].text() && c.collapsesSpaces(r.units[k-1].node) {
			s := sb.String()
			r.units = r.units[:k-1]
			sb.Reset()
			sb.WriteString(s[:len(s)-1])
		}
	}
	for n := first; ; {
		r.end_ = n
		switch {
		case n.Type == html.TextNode:
			ws := c.cssWhiteSpaceCollapse(c.flatParentElement(n))
			off := 0
			for i, ch := range n.Data {
				u := caretUnit{node: n, start: off, from: i, to: i + utf8.RuneLen(ch), r: ch}
				if ch == utf8.RuneError {
					_, size := utf8.DecodeRuneInString(n.Data[i:])
					u.to = i + size
				}
				off += max(1, utf16RuneLen(ch))
				u.end = off
				white := ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f'
				switch {
				case !white:
					space = false
				case ch == '\n' && ws != "collapse":
					if ws == "preserve-breaks" {
						drop()
					}
					space = ws == "preserve-breaks"
				case ws == "collapse" || ws == "preserve-breaks":
					if space {
						continue
					}
					u.r, space = ' ', true
				default:
					space = false
				}
				add(u)
			}
		case isTag(n, "br"):
			drop()
			add(caretUnit{node: n, r: '\n'})
			space = true
		default:
			add(caretUnit{node: n, r: objectRune})
			space = false
		}
		next, crossed := c.caretNext(root, n, true)
		if next == nil || crossed {
			break
		}
		n = next
	}
	drop()
	r.s = sb.String()
	return r
}

func utf16RuneLen(r rune) int {
	if r > 0xffff {
		return 2
	}
	return 1
}

func (c *Context) collapsesSpaces(t *html.Node) bool {
	ws := c.cssWhiteSpaceCollapse(c.flatParentElement(t))
	return ws == "collapse" || ws == "preserve-breaks"
}

// last returns the paragraph's last stop: a line break at its end has
// nothing after it.
func (r *caretRun) last() int {
	if k := len(r.units); k > 0 && r.units[k-1].r == '\n' {
		return k - 1
	}
	return len(r.units)
}

// placeholder reports whether unit i is the line break at a paragraph's
// end that keeps its last line, an empty one, open.
func placeholder(units []caretUnit, i int) bool {
	return i == len(units)-1 && units[i].r == '\n' && (i == 0 || units[i-1].r == '\n')
}

// pos returns the position of stop i.
func (r *caretRun) pos(i int) boundary {
	if len(r.units) == 0 {
		return boundary{r.root, 0}
	}
	return unitPos(r.units, i)
}

// unitPos returns the position before unit i: at the end of the text
// before it, or else at the start of what is after.
func unitPos(units []caretUnit, i int) boundary {
	if i > 0 {
		if u := &units[i-1]; u.text() && (u.r != '\n' || i == len(units)) {
			return boundary{u.node, u.end}
		} else if !u.text() && u.r != '\n' {
			return boundary{u.node.Parent, nodeIndex(u.node) + 1}
		}
	}
	if i < len(units) {
		u := &units[i]
		if u.text() {
			return boundary{u.node, u.start}
		}
		return boundary{u.node.Parent, nodeIndex(u.node)}
	}
	u := &units[i-1]
	return boundary{u.node.Parent, nodeIndex(u.node) + 1}
}

// caretPoint is a stop of a paragraph.
type caretPoint struct {
	r *caretRun
	i int
}

func (p caretPoint) pos() boundary { return p.r.pos(p.i) }

func (p caretPoint) sameRun(q caretPoint) bool { return p.r.first == q.r.first }

func (p caretPoint) same(q caretPoint) bool { return p.sameRun(q) && p.i == q.i }

// move returns the stop a step on, in ways that don't depend on lines
// above and below.
func (p caretPoint) move(step caretStep, fwd bool) caretPoint {
	switch step {
	case byChar:
		return p.char(fwd)
	case byWord:
		return p.word(fwd)
	case toLineEdge:
		return p.lineEdge(fwd)
	case toEdge:
		return p.edge(fwd)
	}
	return p
}

// caretPointAt returns the stop of a position in the document.
func (c *Context) caretPointAt(root *html.Node, p boundary) (caretPoint, bool) {
	t := c.layoutTree()
	if t == nil || root == nil {
		return caretPoint{}, false
	}
	if p.node.Type == html.TextNode && t.HasText(p.node) {
		r := c.caretRunOf(root, p.node)
		i, after := -1, 0
		seen := false
		for k := range r.units {
			u := &r.units[k]
			if u.node == p.node {
				seen = true
				if after = k + 1; u.start >= p.off {
					i = k
					break
				}
			} else if !seen && cmpBoundary(boundary{u.node, 0}, p) < 0 {
				after = k + 1
			}
		}
		if i < 0 {
			i = after
		}
		return caretPoint{r, min(i, r.last())}, true
	}
	parent, child := p.node, (*html.Node)(nil)
	if p.node.Type == html.ElementNode {
		child = childAt(p.node, p.off)
	} else {
		parent, child = p.node.Parent, p.node.NextSibling
	}
	if parent == nil || !containsNode(root, parent) {
		return caretPoint{}, false
	}
	prev := (*html.Node)(nil)
	if child != nil {
		prev = child.PrevSibling
	} else {
		prev = parent.LastChild
	}
	if p.node.Type != html.ElementNode {
		prev = p.node.PrevSibling
	}
	fl, fx := c.caretScan(root, parent, child, true)
	bl, bx := c.caretScan(root, parent, prev, false)
	if fl != nil && (!fx || bl == nil || bx && child != nil) {
		r := c.caretRunOf(root, fl)
		for k := range r.units {
			if r.units[k].node == fl {
				return caretPoint{r, min(k, r.last())}, true
			}
		}
		return caretPoint{r, 0}, true
	}
	if bl != nil {
		r := c.caretRunOf(root, bl)
		for k := len(r.units) - 1; k >= 0; k-- {
			if r.units[k].node == bl {
				if r.units[k].r == '\n' && !r.units[k].text() && fl != nil {
					break // (right after a <br> before a block)
				}
				return caretPoint{r, min(k+1, r.last())}, true
			}
		}
		return caretPoint{r, r.last()}, true
	}
	return caretPoint{&caretRun{c: c, root: root}, 0}, true // (an empty host)
}

// neighbour returns the paragraph after (or before) r.
func (r *caretRun) neighbour(fwd bool) *caretRun {
	if r.first == nil {
		return nil
	}
	from := r.end_
	if !fwd {
		from = r.first
	}
	for {
		n, _ := r.c.caretNext(r.root, from, fwd)
		if n == nil {
			return nil
		}
		o := r.c.caretRunOf(r.root, n)
		if len(o.units) > 0 {
			return o
		}
		if from = o.end_; !fwd {
			from = o.first
		}
	}
}

// char returns the stop a character on: past a whole grapheme, or in the
// next paragraph.
func (p caretPoint) char(fwd bool) caretPoint {
	r := p.r
	if fwd {
		if p.i >= r.last() {
			if n := r.neighbour(true); n != nil {
				return caretPoint{n, 0}
			}
			return p
		}
		s := r.s[r.byteAt(p.i):]
		return caretPoint{r, min(p.i+utf8.RuneCountInString(s[:grapheme.Next(s)]), r.last())}
	}
	if p.i == 0 {
		if n := r.neighbour(false); n != nil {
			return caretPoint{n, n.last()}
		}
		return p
	}
	// (the graphemes of the line: they don't go past a break)
	i := p.i - 1
	for i > 0 && r.units[i-1].r != '\n' && p.i-i < 64 {
		i--
	}
	s := r.s[r.byteAt(i):r.byteAt(p.i)]
	for {
		n := grapheme.Next(s)
		if n >= len(s) {
			return caretPoint{r, i}
		}
		i, s = i+utf8.RuneCountInString(s[:n]), s[n:]
	}
}

func (r *caretRun) byteAt(i int) int {
	n := 0
	for ; i > 0; i-- {
		n += utf8.RuneLen(r.units[i-1].r)
	}
	return n
}

// wordStop returns the offset in runes of s where moving by a word from i
// ends: the end of the next word or punctuation, or the start of the one
// before; -1 when there is none.
func wordStop(s string, i int, fwd bool) int {
	at, stop := 0, -1
	for _, w := range js.Words(s) {
		n := utf8.RuneCountInString(s[w.Start:w.End])
		if strings.TrimFunc(s[w.Start:w.End], func(r rune) bool { return unicode.IsSpace(r) }) != "" {
			if fwd && at+n > i {
				return at + n
			}
			if !fwd && at < i {
				stop = at
			}
		}
		at += n
	}
	return stop
}

func (p caretPoint) word(fwd bool) caretPoint {
	// (a line break is a stop between the words around it)
	edge := p.lineBreak(fwd)
	i := wordStop(p.r.s, p.i, fwd)
	if !edge.same(p) && (i < 0 || fwd && i > edge.i || !fwd && i < edge.i) {
		return edge
	}
	if edge.same(p) && (fwd && p.i < p.r.last() || !fwd && p.i > 0) {
		return p.char(fwd)
	}
	if i >= 0 {
		return caretPoint{p.r, min(i, p.r.last())}
	}
	switch {
	case fwd && p.i < p.r.last():
		return caretPoint{p.r, p.r.last()}
	case !fwd && p.i > 0:
		return caretPoint{p.r, 0}
	}
	return p.char(fwd)
}

// caretLine is a line of a paragraph: units [from, to), whether text goes
// on on the next one, and where it is.
type caretLine struct {
	from, to int
	wraps    bool
	place    layout.Place
}

func (r *caretRun) lines() []caretLine {
	t := r.c.layoutTree()
	var out []caretLine
	for i := range r.units {
		u := &r.units[i]
		var pl layout.Place
		known := false
		if !u.text() || t.Shows(u.node, u.from) {
			pl, known = t.PlaceOf(u.node, u.from, u.to)
		}
		k := len(out) - 1
		if k < 0 || r.units[i-1].r == '\n' || known && (pl.Block != out[k].place.Block || pl.Line != out[k].place.Line) && out[k].place.Block != nil {
			if k >= 0 {
				out[k].wraps = r.units[i-1].r != '\n'
				if !known {
					// (an empty line of preserved breaks)
					pl = layout.Place{Block: out[k].place.Block, Line: out[k].place.Line + 1}
				}
			}
			out = append(out, caretLine{from: i, to: i + 1, place: pl})
			continue
		}
		out[k].to = i + 1
		if known && out[k].place.Block == nil {
			out[k].place = pl
		}
	}
	return out
}

// lineOf returns the line of stop i.
func (r *caretRun) lineOf(ls []caretLine, i int) int {
	for k := range ls {
		if i < ls[k].to {
			return k
		}
	}
	return len(ls) - 1
}

// x returns where stop i is along its line.
func (r *caretRun) x(i int) float64 {
	t := r.c.layoutTree()
	if i < len(r.units) {
		u := &r.units[i]
		if !u.text() || t.Shows(u.node, u.from) {
			if pl, ok := t.PlaceOf(u.node, u.from, u.to); ok {
				return pl.Start
			}
		}
		if i == 0 || r.units[i-1].r == '\n' {
			return r.lineStart(u.node)
		}
	}
	if i > 0 {
		u := &r.units[i-1]
		if pl, ok := t.PlaceOf(u.node, u.from, u.to); ok {
			return pl.End
		}
	}
	return r.lineStart(r.root)
}

func (r *caretRun) lineStart(n *html.Node) float64 {
	t := r.c.layoutTree()
	for ; n != nil; n = n.Parent {
		if b := t.Box(n); b != nil && !b.IsInline() {
			in := b.ContentBox()
			switch {
			case b.Style.WritingMode.Vertical():
				return in.Y
			case b.Style.RTL:
				return in.X + in.W
			}
			return in.X
		}
	}
	return 0
}

// nearest returns the stop of a line nearest to x.
func (r *caretRun) nearest(l caretLine, x float64) (best int) {
	dist := math.Inf(1)
	best = l.from
	at := func(i int, px float64) {
		if d := math.Abs(px - x); d < dist {
			best, dist = i, d
		}
	}
	t := r.c.layoutTree()
	low, high := math.Inf(1), math.Inf(-1)
	defer func() {
		// beyond the text: the line's start or end
		if b := l.place.Block; b != nil && (x < low-.5 || x > high+.5) {
			if best = l.from; (x > high) != b.Style.RTL {
				best = caretPoint{r, l.from}.lineEdge(true).i
			}
		}
	}()
	for i := l.from; i < l.to; {
		p := caretPoint{r, i}
		here := r.x(i)
		low, high = math.Min(low, here), math.Max(high, here)
		at(i, here)
		if i >= r.last() {
			break
		}
		next := p.char(true).i
		if next >= l.to && next > i && !l.wraps && r.units[l.to-1].r != '\n' {
			if u := &r.units[l.to-1]; true {
				if pl, ok := t.PlaceOf(u.node, u.from, u.to); ok {
					low, high = math.Min(low, pl.End), math.Max(high, pl.End)
					at(min(l.to, r.last()), pl.End)
				}
			}
		}
		if next <= i {
			break
		}
		i = next
	}
	return best
}

// line returns the stop at x a line further down or up, and whether there
// is one.
func (p caretPoint) line(fwd bool, x float64) (caretPoint, bool) {
	r := p.r
	if len(r.units) == 0 {
		return p, false
	}
	ls := r.lines()
	k := r.lineOf(ls, p.i)
	if fwd {
		k++
	} else {
		k--
	}
	if k < 0 || k >= len(ls) {
		if r = r.neighbour(fwd); r == nil {
			return p, false
		}
		ls = r.lines()
		if k = 0; !fwd {
			k = len(ls) - 1
		}
	}
	return caretPoint{r, r.nearest(ls[k], x)}, true
}

// lineEdge returns the start or end of the line p is on.
func (p caretPoint) lineEdge(end bool) caretPoint {
	if len(p.r.units) == 0 {
		return p
	}
	ls := p.r.lines()
	l := ls[p.r.lineOf(ls, p.i)]
	switch {
	case !end:
		return caretPoint{p.r, l.from}
	case !l.wraps && p.r.units[l.to-1].r == '\n':
		return caretPoint{p.r, l.to - 1}
	}
	if u := &p.r.units[l.to-1]; l.wraps && l.to-1 > l.from && u.r == ' ' && u.text() && p.r.c.collapsesSpaces(u.node) &&
		p.r.c.cssProp(u.node.Parent, "line-break") != "after-white-space" {
		return caretPoint{p.r, l.to - 1} // (the space at the end doesn't show)
	}
	return caretPoint{p.r, min(l.to, p.r.last())}
}

// edge returns the first or last stop of all.
func (p caretPoint) edge(end bool) caretPoint {
	var leaf *html.Node
	if end {
		leaf, _ = p.r.c.caretScan(p.r.root, p.r.root, p.r.root.LastChild, false)
	} else {
		leaf, _ = p.r.c.caretScan(p.r.root, p.r.root, p.r.root.FirstChild, true)
	}
	if leaf == nil {
		return p
	}
	r := p.r.c.caretRunOf(p.r.root, leaf)
	if len(r.units) == 0 {
		if r = r.neighbour(!end); r == nil {
			return p
		}
	}
	if end {
		return caretPoint{r, r.last()}
	}
	return caretPoint{r, 0}
}

// How far keys move the caret or delete.
type caretStep int

const (
	byChar caretStep = iota
	byWord
	byLine
	byPage
	byParagraph
	bySentence
	toSentenceEdge
	byParagraphEdge
	toLineEdge
	toParagraphEdge
	toEdge
)

// caretCommand returns what a key does to the caret: how far it goes and
// whether forward. Left and right are along the text's direction.
func (c *Context) caretCommand(k KeyInit, rtl bool) (step caretStep, fwd, ok bool) {
	mac := c.onMac()
	word := k.Modifiers&modCtrl != 0 || mac && k.Modifiers&modAlt != 0
	if !mac && k.Modifiers&modAlt != 0 {
		return
	}
	cmd := mac && k.Modifiers&modMeta != 0
	switch k.Key {
	case "ArrowLeft", "ArrowRight":
		fwd = (k.Key == "ArrowRight") != rtl
		switch {
		case cmd:
			return toLineEdge, fwd, true
		case word:
			return byWord, fwd, true
		}
		return byChar, fwd, true
	case "ArrowUp", "ArrowDown":
		fwd = k.Key == "ArrowDown"
		switch {
		case cmd:
			return toEdge, fwd, true
		case mac && k.Modifiers&modAlt != 0:
			return byParagraphEdge, fwd, true
		case word:
			return byParagraph, fwd, true
		}
		return byLine, fwd, true
	case "Home", "End":
		if word {
			return toEdge, k.Key == "End", true
		}
		return toLineEdge, k.Key == "End", true
	case "PageUp", "PageDown":
		if word || cmd {
			return
		}
		return byPage, k.Key == "PageDown", true
	}
	return
}

// caretX is where along its line the caret goes up and down: where it was
// when that began.
type caretX struct {
	x  float64
	p  boundary // where the last step left it
	on bool
}

// keepX returns the x to go up or down at from a caret at p.
func (c *Context) keepX(p boundary, x func() float64) float64 {
	if !c.caretX.on || c.caretX.p != p {
		c.caretX = caretX{x: x(), p: p, on: true}
	}
	return c.caretX.x
}

// stepCaret returns the stop a step on from at, which is that of from, and
// whether it is another one. A page is as many lines as go down px.
func (c *Context) stepCaret(at caretPoint, from boundary, step caretStep, fwd bool, down float64) (caretPoint, bool) {
	to, moved := at, true
	switch step {
	case byChar:
		to = at.char(fwd)
	case byWord:
		to = at.word(fwd)
	case toLineEdge:
		to = at.lineEdge(fwd)
	case toEdge:
		to = at.edge(fwd)
	case toParagraphEdge:
		to = at.lineBreak(fwd)
	case byParagraphEdge:
		if to = at.lineBreak(fwd); to.same(at) {
			to = at.char(fwd).lineBreak(fwd)
		}
	case byLine, byParagraph, byPage:
		x := c.keepX(from, func() float64 { return at.r.x(at.i) })
		lineAt := func(p caretPoint) float64 {
			ls := p.r.lines()
			if len(ls) == 0 {
				return 0
			}
			pl := ls[p.r.lineOf(ls, p.i)].place
			if pl.Block == nil || pl.Line >= len(pl.Block.Lines) {
				return 0
			}
			return pl.Block.Lines[pl.Line].Y
		}
		y := lineAt(at)
		for {
			next, some := to.line(fwd, x)
			if !some {
				// past the first or last line: to its end
				if edge := to.lineEdge(fwd); edge.pos() != to.pos() {
					to = edge
				}
				moved = to.pos() != at.pos()
				break
			}
			if step == byPage && math.Abs(lineAt(next)-y) > down {
				break
			}
			done := step == byLine || step == byParagraph && !next.lineBreak(false).same(at.lineBreak(false))
			if to = next; done {
				break
			}
		}
		c.caretX.p = to.pos()
	case bySentence, toSentenceEdge:
		to = at.sentence(fwd, step == bySentence)
	}
	if step != byLine && step != byParagraph && step != byPage {
		c.caretX.on = false
	}
	return to, moved
}

// lineBreak returns the start or end of what is between two line breaks,
// or the paragraph's ends, where p is.
func (p caretPoint) lineBreak(end bool) caretPoint {
	us := p.r.units
	if end {
		for p.i < p.r.last() && us[p.i].r != '\n' {
			p.i++
		}
		return p
	}
	for p.i > 0 && us[p.i-1].r != '\n' {
		p.i--
	}
	return p
}

// sentence returns where the sentence p is in ends or starts, or the one
// before if it is at its start; beyond the paragraph if on is set.
func (p caretPoint) sentence(fwd, on bool) caretPoint {
	r := p.r
	if fwd && p.i >= r.last() || !fwd && p.i == 0 {
		next := r.neighbour(fwd)
		if !on || next == nil {
			return p
		}
		if r = next; fwd {
			return caretPoint{r, 0}
		}
		p = caretPoint{r, r.last() + 1}
	}
	at, start := 0, 0
	for _, w := range js.Sentences(r.s) {
		n := utf8.RuneCountInString(r.s[w.Start:w.End])
		if fwd && at+n > p.i {
			return caretPoint{r, min(at+n, r.last())}
		}
		if at < p.i {
			start = at
		}
		at += n
	}
	if fwd {
		return caretPoint{r, r.last()}
	}
	return caretPoint{r, start}
}

// movePageCaret moves the caret of an editing host, or the end of a
// selection, for a key, and reports whether the key was for it.
func (c *Context) movePageCaret(t *html.Node, k KeyInit) bool {
	s := c.docSelection()
	if s.r == nil {
		return false
	}
	extend := k.Modifiers&modShift != 0
	host := c.editingHost(s.focus().node)
	if host == nil && (!extend || s.r.collapsed()) {
		return false
	}
	root := c.caretScope(s.focus())
	dirOf := s.focus().node
	if dirOf.Type != html.ElementNode {
		dirOf = c.flatParentElement(dirOf)
	}
	step, fwd, ok := c.caretCommand(k, dirOf != nil && c.cssProp(c.blockOf(dirOf), "direction") == "rtl")
	if !ok || host == nil && step == byPage {
		return false
	}
	from := s.focus()
	if !extend && !s.r.collapsed() && (step == byChar || step == byPage || c.onMac() && (step == byLine || step == byParagraph)) {
		if from = s.r.start; fwd {
			from = s.r.end
		}
	}
	at, ok := c.caretPointAt(root, from)
	if !ok {
		return false
	}
	to, moved := at, true
	if step != byChar || extend || s.r.collapsed() {
		down := 0.0
		if step == byPage {
			down = c.pageOf(host)
		}
		to, moved = c.stepCaret(at, from, step, fwd, down)
	}
	if step == byPage && !moved {
		return false // the page scrolls
	}
	p := to.pos()
	if p == s.focus() && (extend || s.r.collapsed()) {
		return true
	}
	if !c.selectPage(s.anchor(), p, extend) {
		return true
	}
	c.showCaret(t)
	return true
}

// pageOf returns how far Page Up and Down move in an editing host.
func (c *Context) pageOf(host *html.Node) float64 {
	b := c.lyBox(host)
	if b == nil {
		return 1
	}
	_, vh := c.viewport()
	h := math.Min(b.PaddingBox().H, vh)
	if c.onMac() {
		return math.Max(math.Max(h*.875, h-40), 1)
	}
	return math.Max(h*.875, 1)
}

// selectPage moves the document's selection for its user: a caret at p,
// or from anchor to p. A page can cancel a new selection's selectstart.
func (c *Context) selectPage(anchor, p boundary, extend bool) bool {
	s := c.docSelection()
	if !extend {
		c.collapseSelection(p.node, p.off)
	} else {
		if s.r.collapsed() {
			on := p.node
			if on.Type != html.ElementNode {
				on = c.flatParentElement(on)
			}
			if on != nil && !c.fire(on, "selectstart", true, true) || c.disposed || s.r == nil || !c.isConnected(p.node) {
				return false
			}
			anchor = s.anchor()
		}
		if cmpBoundary(p, anchor) < 0 {
			c.setSelection(&liveRange{start: p, end: anchor}, nil, -1)
		} else {
			c.setSelection(&liveRange{start: anchor, end: p}, nil, 1)
		}
	}
	c.edits.open = nil
	c.restartPageCaret()
	c.selectionChanged()
	return true
}
