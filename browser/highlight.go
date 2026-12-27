package browser

import (
	"image/color"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// What a frame shows of the document's selection: the text and images in
// it on their highlight, or the caret in editable content. A live frame
// also shows what the user searches the page for (find.go).

// highlightKey is what the highlight shown last was made from.
type highlightKey struct {
	start, end boundary
	tree       *layout.Tree
	caret      bool
}

// highlight returns what a frame highlights in the document, nil when
// there is nothing. The same in the same layout is the same value.
func (c *Context) highlight(live bool) *paint.Highlight {
	h := c.selected(live)
	if f := c.page.find; f != nil && live {
		return f.highlight(c, h)
	}
	return h
}

// selected returns the document's selection for a frame, nil when it
// shows none.
func (c *Context) selected(live bool) *paint.Highlight {
	if c.ranges == nil {
		return nil
	}
	s := c.docSelection()
	if s.r == nil || !c.isConnected(s.r.start.node) || !c.isConnected(s.r.end.node) {
		s.shown = nil
		return nil
	}
	k := highlightKey{start: s.r.start, end: s.r.end, tree: c.layoutTree()}
	if s.r.collapsed() {
		if k.caret = live && c.caretShown(s.r); !k.caret {
			s.shown = nil
			return nil
		}
	}
	if s.shown == nil || s.shownKey != k {
		s.shownKey = k
		if k.caret {
			s.shown = c.caretHighlight(k.start)
		} else {
			s.shown = c.selectionHighlight(s.r)
		}
	}
	return s.shown
}

// caretShown reports whether the caret of a collapsed selection shows now:
// in editable content that has the focus, half of the time.
func (c *Context) caretShown(r *liveRange) bool {
	n := r.start.node
	if n.Type != html.ElementNode {
		n = c.flatParentElement(n)
	}
	if n == nil || c.focused == nil || !c.flatContains(c.focused, n) || isTextLike(c.focused) || !c.isEditable(n) {
		return false
	}
	return time.Since(c.caretSince)/(500*time.Millisecond)%2 == 0
}

// selectionHighlight returns what the selection r shows.
func (c *Context) selectionHighlight(r *liveRange) *paint.Highlight {
	root := c.commonFlatAncestor(r.start.node, r.end.node)
	if root == nil {
		return nil
	}
	t := c.layoutTree()
	h := &paint.Highlight{Text: map[*html.Node][]paint.HighlightSpan{}, Tint: map[*html.Node]color.NRGBA{}}
	type style struct {
		bg, fg color.NRGBA
		keep   bool
	}
	styles := map[*html.Node]style{}
	var styleOf func(n *html.Node) style
	styleOf = func(n *html.Node) style {
		if n == nil || n.Type != html.ElementNode {
			return style{bg: paint.DefaultHighlight, keep: true}
		}
		if st, ok := styles[n]; ok {
			return st
		}
		// (what ::selection does not set of an element, its parent's does)
		st := styleOf(c.flatParentElement(n))
		if es := c.cssStyleOf(n, "selection"); len(es.matched) > 0 {
			bg, fg := c.cssGet(es, "background-color"), c.cssGet(es, "color")
			st = style{bg: lyColor(bg), fg: lyColor(fg)}
			if fg == c.cssProp(n, "color") {
				st.keep = true
			}
		}
		styles[n] = st
		return st
	}

	// the last fragment visited: its line break is selected when the
	// selection goes on with another line
	var line *paint.HighlightSpan
	var lineBox *layout.Box
	flush := func() {
		if line != nil {
			line.Widen(lineBox, t.SpaceWidth(lineBox))
			line = nil
		}
	}
	sameLine := func(b *layout.Box, i int) bool {
		if line == nil {
			return false
		}
		f, g := &lineBox.Frags[line.Frag], &b.Frags[i]
		return b.Container() == lineBox.Container() && f.Line == g.Line
	}
	w := rangeWalk{c: c, start: r.start, end: r.end, flat: true}
	w.text = func(n *html.Node, from, to int) {
		b := t.Box(n)
		if b == nil || len(b.Frags) == 0 {
			return
		}
		p := c.flatParentElement(n)
		if p == nil || !c.selectable(p) {
			if line != nil && sameLine(b, 0) {
				line = nil
			}
			return
		}
		spans := t.TextSpans(n, byteOffset16(n.Data, from), byteOffset16(n.Data, to))
		if len(spans) == 0 {
			if sameLine(b, 0) {
				line = nil
			}
			return
		}
		st := styleOf(p)
		out := make([]paint.HighlightSpan, len(spans))
		for i, sp := range spans {
			if line != nil && !sameLine(b, sp.Frag) {
				flush()
			}
			out[i] = paint.HighlightSpan{TextSpan: sp, Background: st.bg, Color: st.fg, Keep: st.keep}
			if line = nil; sp.End {
				line, lineBox = &out[i], b
			}
		}
		h.Text[n] = out
	}
	w.enter = func(n *html.Node) bool {
		b := t.Box(n)
		if b == nil {
			return c.cssDisplay(n) != "none"
		}
		if b.Field != nil || isFormControl(n) && b.IsReplaced() {
			line = nil
			return false
		}
		if n.Namespace == "svg" || b.IsReplaced() {
			line = nil
			if w.in && c.selectable(n) {
				h.Tint[n] = styleOf(n).bg
			}
			return false
		}
		return true
	}
	w.walk(root)
	if line != nil && r.end.node.Type != html.TextNode {
		flush()
	}
	if len(h.Text) == 0 && len(h.Tint) == 0 {
		return nil
	}
	return h
}

// caretHighlight returns a caret at p, in the color caret-color says.
func (c *Context) caretHighlight(p boundary) *paint.Highlight {
	t := c.layoutTree()
	n := p.node
	elem := n
	if n.Type != html.ElementNode {
		elem = c.flatParentElement(n)
	} else if ch := childAt(n, p.off); ch != nil && ch.Type == html.TextNode && t.Box(ch) != nil && len(t.Box(ch).Frags) > 0 {
		n, p = ch, boundary{ch, 0}
	} else if p.off > 0 {
		if ch := childAt(n, p.off-1); ch != nil && ch.Type == html.TextNode && t.Box(ch) != nil && len(t.Box(ch).Frags) > 0 {
			n, p = ch, boundary{ch, utf16Len(ch.Data)}
		}
	}
	if elem == nil {
		return nil
	}
	col := lyColor(c.cssProp(elem, "color"))
	if v := c.cssProp(elem, "caret-color"); v != "" && v != "auto" && v != "currentcolor" {
		col = lyColor(v)
	}
	if n.Type == html.TextNode {
		if b := t.Box(n); b != nil && len(b.Frags) > 0 {
			i, r := t.CaretIn(n, byteOffset16(n.Data, p.off))
			return &paint.Highlight{Caret: &paint.Caret{Node: n, Frag: i, Rect: r, Color: col}}
		}
		n = elem
	}
	// no text: at the start of its line in the block
	line := 0
	for ch, i := n.FirstChild, 0; ch != nil && i < p.off; ch, i = ch.NextSibling, i+1 {
		if isTag(ch, "br") {
			line++
		}
	}
	for ; n != nil; n = c.flatParentElement(n) {
		b := t.Box(n)
		if b == nil || b.IsInline() {
			continue
		}
		return &paint.Highlight{Caret: &paint.Caret{Node: n, Rect: b.LineCaret(line), Color: col}}
	}
	return nil
}
