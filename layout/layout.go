// Package layout computes an approximate CSS layout: a box tree with
// border, padding and content rectangles in document coordinates, line
// boxes and text fragments, from an HTML node tree and computed styles.
//
// It follows the CSS 2.1 visual formatting model (block and inline
// formatting contexts, margin collapsing, floats, relative and absolute
// positioning), css-flexbox-1, css-grid-1 (basics) and the automatic table
// layout (approximately). Text is measured with the metric-compatible fonts
// of scout/layout/font.
//
// Layout runs on demand: Layout lays out a whole document, and the
// result can be queried (boxes, rectangles, hit testing) and painted.
// After the document changes, Relayout lays it out again from the last
// layout, rebuilding and laying out only the boxes of what changed and
// their ancestors, and RestyleNodes gives new styles that change only
// painting to the boxes in place. Both take over the boxes of the layout
// they start from: that one is not to be used after.
package layout

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/internal/uni"
)

// Options are the layout's inputs besides the tree and styles.
type Options struct {
	// ViewportWidth and ViewportHeight are the initial containing block's
	// size.
	ViewportWidth, ViewportHeight float64
	// ScrollX and ScrollY are the viewport's scroll position, which the
	// offsets of sticky positioned boxes depend on (see Tree.Scroll).
	ScrollX, ScrollY float64
	// QuirksMode enables HTML's percentage and line height quirks.
	// LimitedQuirksMode enables just the line height quirks.
	QuirksMode, LimitedQuirksMode bool
}

// Tree is a laid-out document.
type Tree struct {
	// Root is the root element's box, nil when it has none.
	Root *Box
	// Viewport is the initial containing block.
	Viewport Rect
	// Width and Height are the document's scrollable size (at least the
	// viewport's). After a Restyle, they and the boxes' ScrollW and
	// ScrollH are the transforms' before it: UpdateScrollSizes.
	Width, Height float64
	// Left is where the document's scrollable area starts on the x axis:
	// 0, or less when the root's scroll origin is at its right (a
	// vertical-rl or right-to-left root), whose overflow is to the left;
	// the area then runs from Left to the viewport's right edge.
	Left float64

	boxes      map[*html.Node]*Box
	all        map[*html.Node][]*Box
	paint      []DisplayItem
	paintValid bool
	// painted is how many items a display list of the tree, or of the one
	// before it, had
	painted int
	lc      *lctx
	// unsized: transforms changed since the scroll sizes were computed
	unsized bool
	// vertical: the tree has boxes in vertical writing modes, laid out in
	// logical coordinates (writing.go)
	vertical bool
	// annot: the tree has ruby or emphasis marks, which lines make room
	// for (ruby.go)
	annot bool
	// principal: an HTML root's style, its body's, and the style its box
	// takes from them (builder.principalStyle)
	principal [3]*Style
	// pass counts the layouts since the first whose boxes this one may have
	// (Relayout), and says which boxes it has (Box.pass)
	pass uint32
	// slab holds the boxes of a copy (Clone), and copied those of the tree
	// that they are copies of
	slab   []Box
	copied []*Box
}

// Layout lays out the document of root (a document node or its root
// element).
func Layout(root *html.Node, s Styler, opt Options) *Tree {
	return layoutTree(nil, root, s, nil, opt)
}

// Relayout lays out the document of root again after changes since prev
// was laid out from the same document and styles, reusing the boxes of
// prev, and their layouts, where nothing changed: dirty reports
// whether a node (an element or a text node), or one in its subtree of
// the flat tree, changed since (its children, data, attributes, styles,
// or the state of a control or image). The result is the layout Layout
// computes. Relayout takes prev's boxes: prev is not to be used after.
//
// Changing a box's subtree changes only the layout of the box and its
// ancestors; the others' are their cached layouts (lctx.layout), under
// the same constraints, so a small change in a large document costs
// about the depth of the change times the size of the containers on the
// way, not the document.
func Relayout(prev *Tree, root *html.Node, s Styler, dirty func(*html.Node) bool, opt Options) *Tree {
	opt = opt.defaults()
	if prev == nil || prev.Root == nil || prev.boxes == nil || dirty == nil ||
		prev.lc == nil || prev.lc.quirks != opt.QuirksMode || prev.lc.quirkyLines != (opt.QuirksMode || opt.LimitedQuirksMode) ||
		prev.vertical && (prev.Viewport.W != opt.ViewportWidth || prev.Viewport.H != opt.ViewportHeight) {
		// (orthogonal flows read the viewport's size: layoutWMRoot)
		return Layout(root, s, opt)
	}
	return layoutTree(prev, root, s, dirty, opt)
}

func (opt Options) defaults() Options {
	opt.ViewportWidth, opt.ViewportHeight = max(0, opt.ViewportWidth), max(0, opt.ViewportHeight)
	return opt
}

// Scrollport is the viewport inside the root's stable scrollbar gutters.
// Viewport units and media queries still use the entire viewport.
func (t *Tree) Scrollport() Rect {
	r := t.Viewport
	if t.Root == nil || t.Root.Style.Gutter == 0 {
		return r
	}
	st := t.Root.Style.physical()
	size := st.Gutter
	if st.GutterBoth {
		size *= 2
	}
	if st.WritingMode.Vertical() {
		r.H = max(0, r.H-size)
		if st.GutterBoth {
			r.Y += st.Gutter
		}
	} else {
		r.W = max(0, r.W-size)
		if st.GutterBoth {
			r.X += st.Gutter
		}
	}
	return r
}

func layoutTree(prev *Tree, root *html.Node, s Styler, dirty func(*html.Node) bool, opt Options) *Tree {
	opt = opt.defaults()
	t := &Tree{Viewport: Rect{0, 0, opt.ViewportWidth, opt.ViewportHeight}}
	t.Width, t.Height = opt.ViewportWidth, opt.ViewportHeight
	if root != nil && root.Type == html.DocumentNode {
		var el *html.Node
		for c := root.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				el = c
				break
			}
		}
		root = el
	}
	bd := &builder{t: t, s: s}
	if prev != nil {
		// the new tree takes over the map of the boxes: build overwrites
		// the entries of the boxes it makes, cleanup drops the others'
		t.boxes, prev.boxes, prev.all = prev.boxes, nil, nil
		t.takeDisplayBuffer(prev)
		t.painted = prev.painted
		bd.prev, bd.dirty = prev, dirty
		bd.pending, bd.replaced = map[*html.Node]markerSrc{}, map[*html.Node]*Box{}
		t.pass = prev.pass + 1
	} else {
		t.boxes = map[*html.Node]*Box{}
	}
	if root == nil || root.Type != html.ElementNode {
		clear(t.boxes)
		return t
	}
	bd.ft, _ = s.(FlatTree)
	bd.ps, _ = s.(PseudoStyler)
	t.Root = bd.build(root)
	if prev != nil {
		if prev.Root != nil && !bd.reused(prev.Root) {
			if t.boxes[prev.Root.Node] == prev.Root {
				delete(t.boxes, prev.Root.Node)
			}
			bd.cleanup(prev.Root)
		}
	}
	if t.Root == nil {
		clear(t.boxes)
		return t
	}
	view := t.Scrollport()
	lc := &lctx{t: t, vw: view.W, vh: view.H, sx: opt.ScrollX, sy: opt.ScrollY, quirks: opt.QuirksMode,
		quirkyLines: opt.QuirksMode || opt.LimitedQuirksMode}
	t.lc = lc
	lc.scroller, _ = s.(Scroller)
	lc.drawer, _ = s.(Drawer)
	lc.anchorer, _ = s.(Anchorer)
	r := t.Root
	rc := cons{cbW: lc.vw, cbH: lc.vh, w: -1, h: -1}
	t.vertical = bd.vertical || prev != nil && prev.vertical
	t.annot = bd.annot || prev != nil && prev.annot
	if t.vertical {
		// the initial containing block takes the root's writing mode
		// (css-writing-modes-4 §8)
		wm := r.Style.physical().WritingMode
		lc.toLayout(r, wm)
		if wm.Vertical() {
			rc.cbW, rc.cbH = lc.vh, lc.vw
		}
	}
	lc.layout(r, rc, nil, 0, 0)
	r.x, r.y = r.Margin[Left], r.Margin[Top]
	if t.vertical {
		lc.toPhysical(r, lc.vw, lc.vh)
	}
	r.x += view.X
	r.y += view.Y
	lc.position()
	return t
}

// position computes the document positions of the laid-out boxes and the
// scrollable overflow.
func (lc *lctx) position() {
	t, r := lc.t, lc.t.Root
	lc.anchors, lc.placed, lc.docW = nil, nil, -1
	lc.absPass(r, 0, 0, r.Style.Position == PositionFixed)
	lc.positionOutOfFlow(r)
	lc.flexItems, lc.floats = nil, nil // the tree outlives this pass
	t.scrollSizes()
}

// UpdateScrollSizes computes the scrollable sizes of the document and of
// its boxes again, if transforms moved something since.
func (t *Tree) UpdateScrollSizes() {
	if t != nil && t.unsized && t.Root != nil {
		t.scrollSizes()
	}
}

func (t *Tree) scrollSizes() {
	t.unsized = false
	r := t.Root
	var sp spill
	lx, ly, ow, oh := r.overflow(&sp)
	if lx >= ow || ly >= oh {
		lx, ow, oh = 0, 0, 0
	}
	for _, x := range sp { // of the initial containing block
		lx, ow, oh = math.Min(lx, x.l), math.Max(ow, x.r), math.Max(oh, x.b)
	}
	pb := r.PaddingBox()
	if !r.BorderBox().Empty() { // (the root's margins count, where the flow has it)
		ow, oh = math.Max(ow, r.x+r.W+r.Margin[Right]), math.Max(oh, r.y+r.H+r.Margin[Bottom])
	}
	vw, vh := t.Viewport.W, t.Viewport.H
	view := t.Scrollport()
	t.Width = vw + max(0, ow-view.Right())
	t.Height = vh + max(0, oh-view.Bottom())
	t.Left = 0
	if r.ScrollsRTL() {
		// the scroll origin is at the right: the area runs left from the
		// viewport's right edge (CSSOM View's scrolling area origin)
		t.Left = math.Min(0, math.Min(lx, pb.Right()-r.ScrollW)-view.X)
		t.Width = vw - t.Left
	}
}

// Scroll moves the sticky positioned boxes to where a scroll position of
// the viewport puts them. It reports whether t has such boxes: else its
// layout doesn't depend on the scroll position.
func (t *Tree) Scroll(x, y float64) bool {
	lc := t.lc
	if lc == nil || !lc.sticky {
		return false
	}
	if x != lc.sx || y != lc.sy {
		lc.sx, lc.sy = x, y
		lc.position()
		t.paint, t.paintValid = nil, false
	}
	return true
}

// Box returns the (first) box of a node: an element's principal box, or a
// text node's run. nil: the node has none.
func (t *Tree) Box(n *html.Node) *Box {
	if t == nil {
		return nil
	}
	return t.boxes[n]
}

// Boxes returns all boxes of a node: an inline split by blocks has several.
func (t *Tree) Boxes(n *html.Node) []*Box {
	return t.appendBoxes(nil, n)
}

func (t *Tree) appendBoxes(dst []*Box, n *html.Node) []*Box {
	b := t.Box(n)
	if b == nil {
		return dst
	}
	dst = append(dst, b)
	if b.kind != kInline || !b.noEnd {
		return dst // no continuations, so no need to index them
	}
	if t.all == nil {
		t.all = map[*html.Node][]*Box{}
		t.Root.Walk(func(x *Box) bool {
			if x.cont != nil && x.Node != nil {
				t.all[x.Node] = append(t.all[x.Node], x)
			}
			return true
		})
	}
	return append(dst, t.all[n]...)
}

// PseudoBox returns the box of the pseudo-element name of n: "before",
// "after" or "file-selector-button" (nil: it has none).
func (t *Tree) PseudoBox(n *html.Node, name string) *Box {
	var in func(b *Box, inline bool) *Box
	in = func(b *Box, inline bool) *Box {
		for _, ch := range b.Children {
			if ch.Node == n && ch.Pseudo == name {
				return ch
			}
			if ch.anonymous || inline && ch.kind == kInline {
				if x := in(ch, inline); x != nil {
					return x
				}
			}
		}
		return nil
	}
	p := t.Box(n)
	if p != nil {
		if x := in(p, false); x != nil {
			return x
		}
		if p.kind != kInline {
			return nil
		}
	}
	// (a block of an inline box, or a child of a box around one that has
	// display: contents)
	for a := n.Parent; p == nil && a != nil; a = a.Parent {
		p = t.Box(a)
	}
	for p != nil && (p.kind == kInline || p.anonymous) {
		p = p.Parent
	}
	if p == nil {
		return nil
	}
	return in(p, true)
}

// Rects returns the border boxes of a node's boxes in document coordinates
// (getClientRects): one per line fragment for inline boxes. An inline box
// split by block-level children (<a><div>…</div></a>) also has the boxes
// that wrap those children, which span their container as in Chrome.
func (t *Tree) Rects(n *html.Node) []Rect { return t.rects(n, (*Box).Xform) }

// rects is Rects with the transforms xform gives boxes.
func (t *Tree) rects(n *html.Node, xform func(*Box) Xform) []Rect {
	var buf [1]*Box
	boxes := t.appendBoxes(buf[:0], n)
	switch len(boxes) {
	case 0:
		return nil
	case 1:
		return boxes[0].rects(xform(boxes[0]))
	}
	return splitRects(boxes, xform)
}

// OffsetRect returns the corner of the first of a node's rectangles in its
// layout coordinates, without transforms, and the size of the union of
// those with a width or height.
func (t *Tree) OffsetRect(n *html.Node) (x, y, w, h float64) {
	rs := t.rects(n, func(*Box) Xform { return Identity })
	if len(rs) == 0 {
		return 0, 0, 0, 0
	}
	var all Rect
	for _, r := range rs {
		switch {
		case r.W == 0 && r.H == 0:
		case all.W == 0 && all.H == 0:
			all = r
		default:
			all = all.Union(r)
		}
	}
	return rs[0].X, rs[0].Y, all.W, all.H
}

// BoundingRect returns the union of a node's rectangles that have an area,
// else the first (zero if none).
func (t *Tree) BoundingRect(n *html.Node) Rect {
	var r Rect
	empty := true
	for i, x := range t.Rects(n) {
		switch {
		case x.W != 0 && x.H != 0 && empty:
			r, empty = x, false
		case x.W != 0 && x.H != 0:
			r = r.Union(x)
		case i == 0:
			r = x
		}
	}
	return r
}

// splitRects returns the rectangles of the pieces of a split inline box and
// of the block-level boxes between them, those in a row together: as wide
// as their container's content box. The pieces sit in anonymous block boxes
// of that container. An empty one is where the block after it is, past their
// margins, unless the container starts above these.
func splitRects(pieces []*Box, xform func(*Box) Xform) []Rect {
	within := func(x, a *Box) bool {
		for ; x != nil; x = x.Parent {
			if x == a {
				return true
			}
		}
		return false
	}
	var out []Rect
	cont := pieces[0].Parent
	for cont != nil && slices.ContainsFunc(pieces, func(p *Box) bool { return !within(p, cont) }) {
		cont = cont.Parent
	}
	if cont == nil {
		for _, p := range pieces {
			out = append(out, p.rects(xform(p))...)
		}
		return out
	}
	cb, xf := cont.ContentBox(), xform(cont)
	starts := cont.bfcRoot || cont.Border[Top]+cont.Padding[Top] > 0
	for in, i := 0, 0; starts && i < len(cont.Children); i++ {
		ch := cont.Children[i]
		for _, p := range pieces {
			if within(p, ch) {
				in++
			}
		}
		if (in == 0 || in == len(pieces) && !within(pieces[in-1], ch)) &&
			ch.inFlow() && ch.Node != nil && ch.Node.Parent == cont.Node { // (not one that splits another inline)
			starts = false // (then an anonymous block has the pieces)
		}
	}
	var row *Box // the first block of the row before
	var end float64
	var gap []Rect // of the pieces since, before xf
	endRow := func() {
		if row != nil {
			y := row.BorderBox().Y
			out = append(out, xf.Rect(Rect{cb.X, y, cb.W, end - y}))
			row = nil
		}
	}
	flush := func(next *Box) {
		endRow()
		for _, r := range gap {
			if next != nil && r.W == 0 && r.H == 0 && !starts {
				r.Y = next.BorderBox().Y
			}
			out = append(out, xf.Rect(r))
		}
		gap = nil
	}
	left := len(pieces)
	for _, ch := range cont.Children {
		held, bare := 0, true
		for _, p := range pieces {
			if within(p, ch) {
				held++
				rs := p.rects(Identity)
				gap = append(gap, rs...)
				bare = bare && !slices.ContainsFunc(rs, func(r Rect) bool { return r.W != 0 || r.H != 0 }) &&
					!slices.ContainsFunc(p.Children, func(c *Box) bool { return !c.inFlow() })
			}
		}
		switch {
		case held > 0:
			if left -= held; left == 0 {
				flush(nil)
				return out
			}
			if !bare {
				endRow()
			}
		case left == len(pieces) || ch.IsInline() || !ch.inFlow():
		case row != nil && row.Node != nil && ch.Node != nil && row.Node.Parent == ch.Node.Parent:
			gap, end = nil, ch.BorderBox().Bottom()
		default:
			flush(ch)
			row, end = ch, ch.BorderBox().Bottom()
		}
	}
	flush(nil)
	return out
}

// lctx is the state of one layout pass.
type lctx struct {
	t                   *Tree
	vw, vh              float64
	sx, sy              float64 // the viewport's scroll position
	sticky              bool    // the tree has sticky positioned boxes
	quirks, quirkyLines bool
	// Line.shift and Line.over of the line finishLine placed last
	lineShift float64
	lineOver  bool
	scroller  Scroller
	drawer    Drawer
	anchorer  Anchorer
	// the cell being measured whose content has percentages of the height
	// it is to have (table.go)
	measuring *Box
	// A row item's definite cross size while measuring the intrinsic
	// widths of percentage-height children (flexBase).
	crossItem   *Box
	crossHeight float64
	// anchor positioning (anchor.go): the anchors of the current
	// position pass, the out-of-flow boxes it placed so far, and the
	// document's extent (docW < 0: not known yet)
	anchors    *anchorIndex
	placed     map[*Box]bool
	docW, docH float64
	fm         map[*Style]*fmetrics
	layouts    int        // boxes laid out, not from the cache
	results    []result   // unused cache entries for this pass
	flexItems  []flexItem // spare measurements during this layout pass
	floats     []*floats  // spare float contexts, as many as were nested
	// the lines laid out last, of the box linesOf, for its result (nil: they
	// depend on more than their width)
	lines   textLines
	linesOf *Box
}

// cons are the constraints a box is laid out under: besides its subtree,
// all its layout depends on, so they key the layout cache.
type cons struct {
	cbW, cbH float64 // containing block content size (cbH < 0: indefinite)
	w, h     float64 // forced border-box size (< 0: none)
	// the available width for shrink-to-fit (defaults to cbW)
	availW float64
	// the available height, for the inline size of an orthogonal flow
	// (writing.go; 0: cbH, else the initial containing block's)
	availH float64
	shrink bool // auto width shrinks to fit
	// ignoreH: lay out as if height were auto (content-based sizes)
	ignoreH bool
	// A flex item can have a forced size without providing a definite
	// height for percentages in its contents (css-flexbox-1 §9.8).
	indefiniteH bool
	// what intrinsic sizes in b take percentage heights of (lctx.pctBase),
	// set by layout and measure
	pctBase float64
}

// tiny is the available width where there is none (0: unknown).
const tiny = 1e-9

// normalize clears what of c b's layout does not read, so that the
// constraints of equal layouts are equal: a forced width makes the
// shrink-to-fit inputs moot, a forced or auto height ignoreH, and the
// containing block's height matters only to percentages and stretch in b's
// own height properties and when its children also depend on it.
func (c cons) normalize(b *Box, quirks bool) cons {
	if c.availW == 0 && !c.shrink {
		c.availW = c.cbW
	}
	if noCache {
		return c
	}
	if c.w >= 0 {
		c.shrink, c.availW = false, 0
	}
	st := b.Style
	if c.h >= 0 || st.Height.IsAuto() && st.AspectRatio <= 0 {
		c.ignoreH = false
	}
	if !st.Height.ofContainer() && !st.MinHeight.ofContainer() && !st.MaxHeight.ofContainer() && !(b.wmRoot() && b.orthogonal()) && !b.forwardsHeight(quirks) {
		// (an orthogonal flow's inline size fits in it, writing.go)
		c.cbH = -1
	}
	return c
}

// passesHeight reports whether the height b's children take percentages of
// is its containing block's: b is an anonymous block around inline content
// (CSS 2.1 §9.2.1.1).
func (b *Box) passesHeight() bool {
	return b.anonymous && b.kind == kBlock && !b.bfcRoot && b.Parent != nil && b.Parent.kind == kBlock
}

// In quirks mode, percentages in a descendant's height can skip
// auto-height block containers. This does not apply to relative offsets.
// https://quirks.spec.whatwg.org/#the-percentage-height-calculation-quirk
func (b *Box) forwardsHeight(quirks bool) bool {
	return b.passesHeight() || quirks && b.kind == kBlock && b.Style.Height.IsAuto() && !b.isOutOfFlow()
}

// result is what a layout under c made of a box itself, its subtree
// aside.
type result struct {
	c                 cons
	w, h              float64
	margin, padding   [4]float64
	baseline, firstBL float64
	endStrut          strut // the margins collapsing through its bottom edge
	// a block in flow: the room for annotations above it, the room it
	// left below its content and the lines it laid out (ruby.go)
	// (annot: laid out in a tree with annotations, which computes them)
	room                    annotRoom
	endSpace                float64
	lines                   int
	hasBaseline, hasFirstBL bool
	hDef                    bool
	annot                   bool
	// a block in flow: the layout placed no float in its block formatting
	// context (else laying it out places them again)
	noFloats bool
	text     textLines
}

func (b *Box) result(c cons) result {
	return result{c: c, w: b.W, h: b.H, margin: b.Margin, padding: b.Padding,
		baseline: b.baseline, firstBL: b.firstBL, hasBaseline: b.hasBaseline, hasFirstBL: b.hasFirstBL,
		hDef: b.hDef, endStrut: b.endStrut}
}

// apply gives b its own values from r, as laying it out under r.c does.
func (r *result) apply(b *Box) {
	b.W, b.H, b.Margin, b.Padding = r.w, r.h, r.margin, r.padding
	b.baseline, b.firstBL, b.hasBaseline, b.hasFirstBL = r.baseline, r.firstBL, r.hasBaseline, r.hasFirstBL
	b.hDef, b.endStrut = r.hDef, r.endStrut
}

// itemBaseline is the first baseline a flex or grid item aligns by, or
// its last one: without any, its bottom border edge.
func (r *result) itemBaseline(last bool) float64 {
	switch {
	case r.hasBaseline && (last || !r.hasFirstBL):
		return r.baseline
	case r.hasFirstBL:
		return r.firstBL
	}
	return r.h
}

type staticPos struct {
	x, y float64 // relative to the box's container
	// in a flex or grid container, the box is aligned in the static
	// position rectangle (x, y, w, h), at the fractions fx, fy of the free
	// space
	w, h, fx, fy float64
	// lines are those its placement names in its parent grid, and area tells
	// that the rectangle is the area between them, its containing block
	lines absLines
	area  bool
	set   bool
}

// alignFrac returns the fraction of the free space before a box aligned
// by a, as the sole item for content distribution.
func alignFrac(a Align) float64 {
	switch a {
	case AlignEnd, AlignRight, AlignLastBaseline:
		// last baseline falls back to (safe) end
		return 1
	case AlignCenter, AlignSpaceAround, AlignSpaceEvenly:
		return 0.5
	}
	return 0
}

// edges sets the used padding, border and margins (auto: 0).
func (b *Box) edges(cbW float64) {
	st := b.Style
	pb := cbW
	if pb < 0 {
		pb = 0
	}
	for i := 0; i < 4; i++ {
		b.Padding[i] = math.Max(0, st.Padding[i].Or(pb, 0))
		b.Border[i] = st.Border[i]
		b.Margin[i] = st.Margin[i].Or(pb, 0)
	}
	if b.kind == kInline || b.kind == kText || b.kind == kBreak {
		if b.kind != kInline {
			b.Padding, b.Border, b.Margin = [4]float64{}, [4]float64{}, [4]float64{}
		}
	}
	if b.kind == kRow || b.kind == kRowGroup || b.kind == kColumn {
		b.Padding = [4]float64{}
		b.Margin = [4]float64{}
	}
	if b.kind == kTable && b.Style.BorderCollapse {
		b.Padding = [4]float64{}
	}
	if b.tb != nil && b.tb.collapsed {
		b.Border = b.tb.border
	}
}

func (b *Box) bpH() float64 {
	return b.Padding[Left] + b.Padding[Right] + b.Border[Left] + b.Border[Right]
}
func (b *Box) bpV() float64 {
	return b.Padding[Top] + b.Padding[Bottom] + b.Border[Top] + b.Border[Bottom]
}
func (b *Box) mH() float64 { return b.Margin[Left] + b.Margin[Right] }
func (b *Box) mV() float64 { return b.Margin[Top] + b.Margin[Bottom] }

// toBorderW converts a width property value to a border-box width.
func (b *Box) toBorderW(v float64) float64 {
	if b.Style.BoxSizing == BorderBox {
		return math.Max(v, b.bpH())
	}
	return math.Max(0, v) + b.bpH()
}

func (b *Box) toBorderH(v float64) float64 {
	if b.Style.BoxSizing == BorderBox {
		return math.Max(v, b.bpV())
	}
	return math.Max(0, v) + b.bpV()
}

// contentKeyword reports whether l is min-content, max-content or
// fit-content.
func (l Length) contentKeyword() bool {
	return l.Kind == LengthMinContent || l.Kind == LengthMaxContent || l.Kind == LengthFitContent
}

// contentW resolves a content keyword for b's width as a border-box width
// (css-sizing-3 §3.1): fit-content fills avail between the other two.
func (lc *lctx) contentW(b *Box, l Length, avail float64) float64 {
	st := b.Style
	if h, ok := st.Height.Resolve(-1); ok && st.AspectRatio > 0 && b.kind != kReplaced {
		return st.ratioWidth(h, b.bpH()) // whatever its content
	}
	mn, mx := lc.contentIntrinsic(b)
	switch l.Kind {
	case LengthMinContent:
		return mn
	case LengthMaxContent:
		return mx
	}
	return math.Min(mx, math.Max(mn, avail))
}

// clampContentW is clampW with content keywords in min-width and
// max-width resolved from b's content; the minimum still wins.
func (lc *lctx) clampContentW(b *Box, w, cbW, avail float64) float64 {
	st := b.Style
	if st.MaxWidth.contentKeyword() {
		w = math.Min(w, lc.contentW(b, st.MaxWidth, avail))
	}
	out := st.isOutOfFlow() // stretch is then what its insets leave
	if out && st.MaxWidth.Kind == LengthStretch {
		w = math.Min(w, avail)
	}
	w = b.clampW(w, cbW)
	if st.MinWidth.contentKeyword() {
		w = math.Max(w, lc.contentW(b, st.MinWidth, avail))
	}
	if out && st.MinWidth.Kind == LengthStretch {
		w = math.Max(w, avail)
	}
	return w
}

// clampW applies min-width and max-width to a border-box width; content
// keywords count as none and auto (see clampContentW).
func (b *Box) clampW(w, cbW float64) float64 {
	st := b.Style
	if st.AspectRatio > 0 {
		mn, mx := b.ratioLimits(b.bpH(), b.bpV())
		w = math.Max(mn, math.Min(w, mx))
	}
	if v, ok := st.MaxWidth.Resolve(cbW); ok {
		w = math.Min(w, b.toBorderW(v))
	} else if st.MaxWidth.Kind == LengthStretch && cbW >= 0 && !st.isOutOfFlow() {
		w = math.Min(w, cbW-b.mH())
	}
	if v, ok := st.MinWidth.Resolve(cbW); ok {
		w = math.Max(w, b.toBorderW(v))
	} else if st.MinWidth.Kind == LengthStretch && cbW >= 0 && !st.isOutOfFlow() {
		w = math.Max(w, cbW-b.mH())
	}
	return math.Max(w, b.bpH())
}

// ratioLimits returns the border-box widths b's min-height and max-height
// give through its ratio, between which its width is when it and the height
// are auto (css-sizing-4 §5.2.2); bpH and bpV are its padding and border.
func (b *Box) ratioLimits(bpH, bpV float64) (mn, mx float64) {
	st := b.Style
	mn, mx = 0, math.Inf(1)
	if st.AspectRatio <= 0 || b.kind == kReplaced || st.Width.Fixed() || st.Height.Fixed() {
		return mn, mx
	}
	of := func(h float64) float64 {
		if st.BoxSizing == BorderBox {
			return toUnit(math.Max(h, bpV) * st.AspectRatio)
		}
		return toUnit(h*st.AspectRatio) + bpH
	}
	if v, ok := st.MaxHeight.Resolve(-1); ok {
		mx = of(v)
	}
	if v, ok := st.MinHeight.Resolve(-1); ok && v > 0 {
		mn = of(v)
	}
	return mn, mx
}

// clampH applies min-height and max-height to a border-box height.
func (b *Box) clampH(h, cbH float64) float64 {
	st := b.Style
	if v, ok := st.MaxHeight.Resolve(cbH); ok {
		h = math.Min(h, b.toBorderH(v))
	} else if st.MaxHeight.Kind == LengthStretch && cbH >= 0 && !st.isOutOfFlow() {
		h = math.Min(h, cbH-b.mV())
	}
	if v, ok := st.MinHeight.Resolve(cbH); ok {
		h = math.Max(h, b.toBorderH(v))
	} else if st.MinHeight.Kind == LengthStretch && cbH >= 0 && !st.isOutOfFlow() {
		h = math.Max(h, cbH-b.mV())
	}
	return math.Max(h, b.bpV())
}

// specW returns the border-box width from the width property, if definite.
func (b *Box) specW(cbW float64) (float64, bool) {
	v, ok := b.Style.Width.Resolve(cbW)
	if !ok {
		if b.Style.Width.Kind == LengthStretch && cbW >= 0 && !b.Style.isOutOfFlow() {
			return math.Max(b.bpH(), cbW-b.mH()), true
		}
		return 0, false
	}
	return b.toBorderW(v), true
}

// specH returns the border-box height from the height property, if
// definite.
func (b *Box) specH(cbH float64) (float64, bool) {
	v, ok := b.Style.Height.Resolve(cbH)
	if !ok {
		if b.Style.Height.Kind == LengthStretch && cbH >= 0 && !b.Style.isOutOfFlow() {
			return math.Max(b.bpV(), cbH-b.mV()), true
		}
		return 0, false
	}
	return b.toBorderH(v), true
}

// Layout results are cached per box, as in other engines (Blink's layout
// and measure result caches, Gecko's cached flex and grid measurements,
// Taffy's per-node cache): a box laid out again under the constraints of
// its current layout keeps it, and the measuring passes of flex and grid
// containers (an item's content height, its row contribution) read the
// size an earlier layout under the same constraints gave, without laying
// the subtree out again. Without that, nested flex and grid containers
// lay out their contents a number of times exponential in their depth.
// A box's layout depends on nothing but its subtree and its constraints
// (the float context aside), so a box whose subtree did not change keeps
// its layouts across layouts of the document (Relayout reuses boxes).
// That holds for the boxes that establish a block formatting context,
// and for blocks in flow laid out where their formatting context has no
// floats and that place none: no float makes their lines or children go
// elsewhere, and the margins collapsing through their bottom edge are
// part of the result.

// maxEarlier is how many results of layouts before the current one a box
// keeps: flex items are measured under up to three constraints.
const maxEarlier = 6

// noCache turns the layout cache and the normalization of constraints off:
// tests compare layouts with them and without them.
var noCache bool

// layout lays out b under c and sets its size and margins; the caller
// positions it. f is the float context of the block formatting context b is
// in, (fx, fy) the BFC position of b's containing block's content left edge
// and of b's border-box top.
func (lc *lctx) layout(b *Box, c cons, f *floats, fx, fy float64) {
	c = c.normalize(b, lc.quirks)
	c.pctBase = lc.pctBase(b)
	// a block in flow where there are no floats
	inFlow := !b.bfcRoot && b.kind == kBlock && f != nil && len(f.list) == 0
	if b.cur != nil && b.cur.c == c && !noCache &&
		(b.bfcRoot || inFlow && b.cur.noFloats && b.cur.room == f.room && b.cur.annot == lc.t.annot) {
		// a measure since may have given b other values, and the parent
		// other edges (flexBase, layoutGrid)
		b.cur.apply(b)
		if inFlow {
			f.endSpace, f.lines = b.cur.endSpace, f.lines+b.cur.lines
		}
		return
	}
	var room annotRoom
	lines := 0
	if inFlow {
		room, lines = f.room, f.lines
	}
	lc.layouts++
	if b.wmRoot() {
		lc.layoutWMRoot(b, c)
	} else {
		b.edges(c.cbW)
		lc.dispatch(b, c, f, fx, fy)
	}
	b.cellD = 0
	if b.Style.isScrollContainer() {
		// a scroll container has its baselines inside (Chrome)
		b.baseline, b.firstBL = math.Max(0, math.Min(b.baseline, b.H)), math.Max(0, math.Min(b.firstBL, b.H))
	}
	if b.Style.Contain&ContainLayout != 0 && b.kind != kReplaced {
		b.hasBaseline, b.hasFirstBL = false, false // (css-contain-2 §3.3)
	}
	if !b.bfcRoot && !inFlow {
		b.cur = nil
		return
	}
	if b.cur == nil {
		// A text or inline box never needs an entry. Group the
		// pointer-free entries for blocks in small batches, so even
		// a single surviving box retains at most a few kilobytes.
		if len(lc.results) == 0 {
			lc.results = make([]result, min(32, max(4, lc.layouts)))
		}
		b.cur, lc.results = &lc.results[0], lc.results[1:]
	} else if b.bfcRoot {
		b.keep(*b.cur)
	}
	*b.cur = b.result(c)
	if lc.linesOf == b {
		b.cur.text, lc.linesOf = lc.lines, nil
	}
	if inFlow {
		b.cur.noFloats = len(f.list) == 0
		// (the room for annotations it had, and left: ruby.go)
		b.cur.room, b.cur.endSpace, b.cur.lines, b.cur.annot = room, f.endSpace, f.lines-lines, lc.t.annot
	}
}

// dispatch lays out b by its kind, its edges set.
func (lc *lctx) dispatch(b *Box, c cons, f *floats, fx, fy float64) {
	if b.fs == fsBox {
		lc.layoutFieldset(b, c)
		return
	}
	switch b.kind {
	case kFlex:
		lc.layoutFlex(b, c)
	case kGrid:
		lc.layoutGrid(b, c)
	case kTable:
		lc.layoutTable(b, c)
	case kReplaced:
		lc.layoutReplaced(b, c)
	case kRubyCol:
		lc.layoutRubyCol(b, c)
	default:
		lc.layoutFlow(b, c, f, fx, fy)
	}
	if tickBox(b) && !b.Style.CentralBaseline() {
		// Its bottom, without the margin, as for a native slider.
		b.baseline, b.hasBaseline = b.H, true
		b.firstBL, b.hasFirstBL = b.H, true
	}
}

// altered records that b's parent changed b's layout after laying it out
// (a cell with a writing mode of its own, aligned in its row): b is no
// longer in the layout of its constraints, and is laid out anew under them.
func (b *Box) altered() {
	if b.cur != nil {
		b.keep(*b.cur)
		b.cur = nil
	}
}

// keep remembers the result of a layout b is no longer in.
func (b *Box) keep(r result) {
	for i := range b.earlier {
		if b.earlier[i].c == r.c {
			b.earlier[i] = r
			return
		}
	}
	if len(b.earlier) == maxEarlier {
		copy(b.earlier, b.earlier[1:])
		b.earlier = b.earlier[:maxEarlier-1]
	}
	if n := len(b.earlier); n == cap(b.earlier) {
		b.earlier = append(make([]result, 0, min(n+2, maxEarlier)), b.earlier...)
	}
	b.earlier = append(b.earlier, r)
}

// measure lays b out under c for its size, as layout does, but from the
// cache when a layout under c is cached: b itself then gets the values
// of that layout while its subtree stays in its current one, so a caller
// lays b out under its final constraints after.
func (lc *lctx) measure(b *Box, c cons) result {
	c = c.normalize(b, lc.quirks)
	c.pctBase = lc.pctBase(b)
	if b.bfcRoot && b.cur != nil && !noCache {
		if b.cur.c == c {
			b.cur.apply(b)
			return *b.cur
		}
		for i := range b.earlier {
			if r := &b.earlier[i]; r.c == c {
				r.apply(b)
				return *r
			}
		}
	}
	lc.layout(b, c, nil, 0, 0)
	return b.result(c)
}

// fitsContent reports whether a block-level box of auto width is as wide as
// its content where other boxes fill the containing block, as form controls
// are (Blink's ShouldBlockContainerChildStretchAutoInlineSize; the others
// are replaced boxes here).
func fitsContent(b *Box) bool {
	return isButton(b) || b.Pseudo == "" && !b.anonymous && b.kind != kText && isTag(b.Node, "input")
}

// resolveWidth returns b's border-box width as a block-level box in normal
// flow, or shrink-to-fit, and sets auto margins.
func (lc *lctx) resolveWidth(b *Box, c cons) float64 {
	st := b.Style
	if c.w >= 0 {
		return c.w
	}
	w, ok := b.specW(c.cbW)
	if !ok && (st.Width.Kind == LengthMinContent || st.Width.Kind == LengthMaxContent) {
		mn, mx := lc.usedIntrinsic(b)
		w, ok = mx, true
		if st.Width.Kind == LengthMinContent {
			w = mn
		}
	}
	avail := c.availW
	if avail <= 0 && !c.shrink {
		avail = c.cbW
	}
	if c.shrink && avail == 0 {
		avail = c.cbW
	}
	avail -= b.mH()
	justify := blockJustify(b)
	if !ok && st.Width.Kind == LengthStretch && c.cbW >= 0 {
		w, ok = math.Max(b.bpH(), avail), true
	}
	if rw := lc.ratioW(b, -1, c.cbW, c.cbH); !ok && rw >= 0 && justify != AlignStretch {
		w = rw // of the height it has
	} else if !ok {
		if c.shrink || b.inlineLevel || b.kind == kTable || st.Width.Kind == LengthFitContent ||
			justify != AlignNormal && justify != AlignStretch || justify == AlignNormal && fitsContent(b) {
			mn, mx := lc.usedIntrinsic(b)
			w = math.Min(math.Max(mn, avail), mx)
		} else {
			w = c.cbW - b.mH()
		}
	}
	w = lc.clampContentW(b, w, c.cbW, avail)
	if !c.shrink && !b.inlineLevel && c.cbW >= 0 {
		b.alignBlock(c.cbW-w-b.mH(), justify)
	}
	return w
}

// alignBlock places a block-level box in its containing block, which it
// leaves free space in (or overflows: less than 0), by adding to its
// margins (CSS 2.1 §10.3.3, css-align-3).
func (b *Box) alignBlock(free float64, justify Align) {
	st := b.Style
	ml, mr := st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
	// (auto margins are 0 of a box that overflows)
	switch {
	case free > 0 && ml && mr:
		b.Margin[Left] += free / 2
		b.Margin[Right] += free / 2
		return
	case free > 0 && ml:
		b.Margin[Left] += free
		return
	case free > 0 && mr:
		b.Margin[Right] += free
		return
	}
	if justify == AlignNormal && webkitShift(b, free) {
		return
	}
	// over-constrained: justify-self places the box, by default at the
	// containing block's start (the end margin gives way)
	rtl := b.Parent != nil && b.Parent.Style != nil && b.Parent.Style.RTL
	if free < 0 && st.JustifySelfSafe {
		justify = AlignStart
	}
	f := 0.0 // the fraction of the free space left of the box
	switch justify {
	case AlignEnd:
		f = 1
	case AlignCenter:
		f = 0.5
	case AlignRight:
		f = 1
	}
	if rtl && (justify == AlignNormal || justify == AlignStretch || justify == AlignStart || justify == AlignEnd) {
		f = 1 - f
	}
	b.Margin[Left] += f * free
	b.Margin[Right] += (1 - f) * free
}

// blockJustify returns the justify-self of a block-level box in a block
// container (css-align-3 §6.1), auto as its parent's justify-items, as
// start, end, center, left or right; AlignNormal when the box fills its
// containing block.
func blockJustify(b *Box) Align {
	st, p := b.Style, b.Parent
	if p == nil || p.Style == nil || p.kind != kBlock && p.kind != kCell || b.anonymous || b.inlineLevel ||
		st.isOutOfFlow() || st.Float != FloatNone {
		return AlignNormal
	}
	a := st.JustifySelf
	if a == AlignAuto {
		a = p.Style.JustifyItems
	}
	switch a {
	case AlignStart, AlignEnd, AlignCenter, AlignLeft, AlignRight, AlignStretch:
		return a
	case AlignSelfStart, AlignSelfEnd:
		if (a == AlignSelfStart) == st.RTL {
			return AlignRight
		}
		return AlignLeft
	}
	return AlignNormal
}

// webkitShift places a block-level box without auto margins as its
// parent's text-align: -webkit-center or -webkit-right says (Chrome).
func webkitShift(b *Box, free float64) bool {
	p := b.Parent
	if p == nil || p.Style == nil || free <= 0 || b.Style.isOutOfFlow() || b.Style.Float != FloatNone {
		return false
	}
	switch p.Style.WebkitAlign {
	case WebkitCenter:
		b.Margin[Left] += free / 2
		b.Margin[Right] += free / 2
		return true
	case WebkitRight:
		b.Margin[Left] += free
		return true
	}
	return false
}

// definiteH returns b's border-box height if known before laying out its
// content (fixed, a percentage of a definite height, or forced).
func (lc *lctx) definiteH(b *Box, c cons) (h float64, ok bool) {
	defer func() { b.hDef = ok && !c.indefiniteH }()
	if c.h >= 0 {
		return c.h, true
	}
	// A content-based flex basis ignores the preferred height, but a
	// definite width still supplies an auto height via aspect-ratio.
	if !c.ignoreH {
		if h, ok := b.specH(c.cbH); ok {
			return b.clampH(h, c.cbH), true
		}
	}
	if b.Style.AspectRatio > 0 {
		h := toUnit((b.W - b.bpH()) / b.Style.AspectRatio)
		if b.Style.BoxSizing == BorderBox {
			h = toUnit(b.W / b.Style.AspectRatio)
			return b.clampH(math.Max(h, b.bpV()), c.cbH), true
		}
		return b.clampH(h+b.bpV(), c.cbH), true
	}
	if !c.ignoreH && tickBox(b) {
		return b.clampH(tickBoxSize*b.Style.zoom()+b.bpV(), c.cbH), true
	}
	return 0, false
}

// heightFromRatio reports whether definiteH took b's height from its
// aspect-ratio.
func (lc *lctx) heightFromRatio(b *Box, c cons) bool {
	if c.h >= 0 || b.Style.AspectRatio <= 0 {
		return false
	}
	_, ok := b.specH(c.cbH)
	return c.ignoreH || !ok
}

// raisedByContent returns the border-box height of b whose content is
// contentH high when that is more than the height its aspect-ratio gives,
// which min-height: auto makes the content's a minimum of
// (css-sizing-4 §5.2.1). (Flex and grid containers size their items in the
// height of the ratio first, and then in the one returned.)
func (lc *lctx) raisedByContent(b *Box, c cons, contentH float64) (float64, bool) {
	if !lc.heightFromRatio(b, c) || !b.Style.MinHeight.IsAuto() || b.Style.isScrollContainer() {
		return 0, false
	}
	if tickBox(b) {
		contentH = tickBoxSize * b.Style.zoom() // the control itself supplies its minimum
	}
	defH, _ := lc.definiteH(b, c)
	h := b.clampH(contentH+b.bpV(), c.cbH)
	return h, h > defH+0.001
}

// absPass computes document positions: (ox, oy) is the document position
// of the box b's x/y are relative to.
func (lc *lctx) absPass(b *Box, ox, oy float64, fixed bool) {
	b.fixed = fixed
	b.ax, b.ay = ox+b.x, oy+b.y
	b.stick, b.split = nil, nil
	switch b.Style.Position {
	case PositionRelative:
		dx, dy := lc.relOffset(b)
		b.ax += dx
		b.ay += dy
	case PositionSticky:
		dx, dy := lc.stickyOffset(b, fixed)
		b.ax += dx
		b.ay += dy
	}
	if b.IsInline() {
		return // fragments are positioned by their container
	}
	cx, cy := b.ax, b.ay
	if n := b.ScrollNode(); b.IsScrollContainer() && lc.scroller != nil && n != nil {
		b.scrollX, b.scrollY = lc.scroller.ScrollOffset(n)
		cx -= b.scrollX
		cy -= b.scrollY
	}
	if b.inlineFC {
		lc.placeInline(b, cx, cy, fixed)
	}
	if b.Marker != nil {
		lc.placeMarker(b, cx, cy)
	}
	for _, ch := range b.Children {
		if ch.IsInline() {
			lc.absPassInline(ch, cx, cy, fixed)
			continue
		}
		if ch.isOutOfFlow() {
			continue // placeAbs
		}
		lc.absPass(ch, cx, cy, fixed)
	}
	if b.cols != nil {
		b.placeColumns()
	}
}

// absPassInline handles the descendants of an inline box: atomic inlines
// and out-of-flow boxes are relative to the same container.
func (lc *lctx) absPassInline(b *Box, cx, cy float64, fixed bool) {
	b.fixed = fixed
	if b.Style.Position == PositionRelative {
		// a relatively positioned inline moves its atomic inlines and floats
		dx, dy := lc.relOffset(b)
		cx, cy = cx+dx, cy+dy
	}
	if b.Marker != nil {
		b.placeInsideMarker()
	}
	for _, ch := range b.Children {
		if ch.IsInline() {
			lc.absPassInline(ch, cx, cy, fixed)
			continue
		}
		if ch.isOutOfFlow() {
			continue
		}
		lc.absPass(ch, cx, cy, fixed)
	}
}

// relOffset returns the offset of a relatively positioned box.
func (lc *lctx) relOffset(b *Box) (float64, float64) {
	cbW, cbH := lc.cbSize(b)
	st := b.Style
	dx, dy := 0.0, 0.0
	if v, ok := st.Inset[Left].Resolve(cbW); ok {
		dx = v
	} else if v, ok := st.Inset[Right].Resolve(cbW); ok {
		dx = -v
	}
	if v, ok := st.Inset[Top].Resolve(cbH); ok {
		dy = v
	} else if v, ok := st.Inset[Bottom].Resolve(cbH); ok {
		dy = -v
	}
	// the used insets: the start sides win, the end ones mirror them
	b.insets = [4]float64{Top: dy, Right: -dx, Bottom: -dy, Left: dx}
	b.hasInsets = true
	return dx, dy
}

// stickyOffset returns the offset of a sticky positioned box at its
// document position (css-position-3 §3.4, as Chrome computes it): for each
// side with an inset, it moves inward of its sticky view rectangle (the
// content box of its nearest scrollport: the viewport, scrolled, when it
// has none) by the inset, a percentage of that rectangle's size, as far as
// its margin box stays in its containing block's content box. A cell
// sticks within its table. fixed: b is inside a fixed box, in viewport
// coordinates.
func (lc *lctx) stickyOffset(b *Box, fixed bool) (float64, float64) {
	cont := containerOf(b)
	if b.IsInline() || cont == nil {
		return 0, 0 // (sticky inline boxes aren't supported)
	}
	lc.sticky = true
	view := Rect{lc.sx, lc.sy, lc.vw, lc.vh}
	viewport := !fixed // the view is the viewport, scrolled
	if fixed {
		view.X, view.Y = 0, 0
	}
	for p := b.Parent; p != nil; p = p.Parent {
		if p.IsScrollContainer() {
			view = p.ContentBox()
			viewport = false
			break
		}
	}
	for cont.Parent != nil && (cont.kind == kRow || cont.kind == kRowGroup) {
		cont = cont.Parent
	}
	cb := cont.ContentBox()
	if cont.IsScrollContainer() {
		// its content scrolls, to the end of its scrollable overflow
		cb = Rect{cb.X - cont.scrollX, cb.Y - cont.scrollY, math.Inf(1), math.Inf(1)}
	}
	st := b.Style
	cbW := cont.W - cont.bpH()
	var m [4]float64 // auto: 0
	for i := range m {
		m[i] = st.Margin[i].Or(cbW, 0)
	}
	cb = Rect{cb.X + m[Left], cb.Y + m[Top], cb.W - m[Left] - m[Right], cb.H - m[Top] - m[Bottom]}
	r := b.BorderBox()
	inset := [4]float64{math.NaN(), math.NaN(), math.NaN(), math.NaN()}
	for _, side := range [...]int{Top, Right, Bottom, Left} {
		base := view.H
		if side == Left || side == Right {
			base = view.W
		}
		if v, ok := st.Inset[side].Resolve(base); ok {
			inset[side] = v
		}
	}
	b.stick = &StickyConstraint{Rect: r, Container: cb, Inset: inset, Viewport: viewport, Width: view.W, Height: view.H}
	return stickyShift(r, cb, view, inset)
}

// stickyShift returns the offset of a sticky positioned box with border
// box r, kept in cb, in a sticky view rectangle, by its used insets (NaN:
// auto).
func stickyShift(r, cb, view Rect, inset [4]float64) (dx, dy float64) {
	if v := inset[Right]; !math.IsNaN(v) {
		if d, room := view.Right()-v-r.Right(), r.X-cb.X; d < 0 && room > 0 {
			dx += math.Max(d, -room)
		}
	}
	if v := inset[Left]; !math.IsNaN(v) {
		if d, room := view.X+v-r.X, cb.Right()-r.Right(); d > 0 && room > 0 {
			dx += math.Min(d, room)
		}
	}
	if v := inset[Bottom]; !math.IsNaN(v) {
		if d, room := view.Bottom()-v-r.Bottom(), r.Y-cb.Y; d < 0 && room > 0 {
			dy += math.Max(d, -room)
		}
	}
	if v := inset[Top]; !math.IsNaN(v) {
		if d, room := view.Y+v-r.Y, cb.Bottom()-r.Bottom(); d > 0 && room > 0 {
			dy += math.Min(d, room)
		}
	}
	return dx, dy
}

// cbSize returns the content size of b's containing block in flow.
func (lc *lctx) cbSize(b *Box) (float64, float64) {
	for p := b.Parent; p != nil; p = p.Parent {
		if !p.IsInline() {
			if p.passesHeight() {
				_, h := lc.cbSize(p)
				return p.W - p.bpH(), h
			}
			h := -1.0
			if p.Style.Height.Fixed() && !p.Style.Height.HasPct() || p.hDef {
				h = p.H - p.bpV()
			}
			return p.W - p.bpH(), h
		}
	}
	return lc.vw, lc.vh
}

// TextRects returns the rectangles of the part [start, end) (byte offsets
// in its data) of a text node, one per line fragment, in document
// coordinates.
func (t *Tree) TextRects(n *html.Node, start, end int) []Rect {
	b := t.Box(n)
	if b == nil || b.kind != kText {
		return nil
	}
	var out []Rect
	if start < end {
		// a cluster of characters isn't cut: the range takes all of it (a
		// ZWNJ is one of its own when shaped)
		if !strings.HasPrefix(n.Data[start:], zwnj) {
			start, _ = grapheme.Around(n.Data, start)
		}
		if !strings.HasPrefix(n.Data[end:], zwnj) {
			_, end = grapheme.Around(n.Data, end)
		}
	}
	// the spaces a line ends with are removed: they have no rectangle
	empty := start >= end
	removed := func(i int) bool {
		f := &b.Frags[i]
		return !empty && f.Start < f.End && f.W == 0 && !isTabs(f.Text) && strings.Trim(n.Data[f.Start:f.End], " \t\n\r\f") == "" &&
			(i == 0 || b.Frags[i-1].Line != f.Line)
	}
	if len(b.Frags) > 0 {
		// collapsed spaces before the text are at its start
		first := -1
		for i := range b.Frags {
			if f := &b.Frags[i]; (first < 0 || f.Start < first) && !removed(i) {
				first = f.Start
			}
		}
		if first < 0 {
			first = b.Frags[0].Start
		}
		start = max(start, first)
		end = max(end, start)
	}
	// (as Chrome: a line the range only comes up to counts when there is
	// nothing else)
	var places []Rect
	for i, f := range b.Frags {
		if i > 0 && end > start {
			out = b.breakRect(out, n.Data, &b.Frags[i-1], start, end)
		}
		if f.Start == f.End {
			continue // (an empty line: its break shows, not the place before it)
		}
		if removed(i) {
			continue
		}
		// along the inline axis, from the fragment's start
		x, length := f.X, f.W
		if f.Vertical {
			x, length = f.Y, f.H
		}
		last := f.End
		if (start > f.Start && start <= last || f.Hyphen > 0) && b.Style.WhiteSpace.collapsesSpaces() {
			// (without the spaces removed at the end of its line)
			if e := f.Start + len(strings.TrimRight(n.Data[f.Start:last], " \t\n\r\f")); e < last && e > f.Start && t.textOffset(b, n.Data, &f, e) >= length-1.0/32 {
				if last = e; start > e && i+1 < len(b.Frags) && !strings.HasPrefix(n.Data[f.End:], "\n") {
					continue
				}
			}
		}
		if end < f.Start || start > f.End {
			continue
		}
		from, to, whole := 0.0, length, length
		if start > f.Start {
			from = t.textOffset(b, n.Data, &f, min(start, f.End))
		}
		if end < f.End {
			to = max(from, t.textOffset(b, n.Data, &f, max(end, f.Start)))
		} else if start > f.Start && length-from < 1.0/32 { // (nothing, but for the rounding)
			from = min(from, length)
			to = max(from, min(length, t.textOffset(b, n.Data, &f, f.End)))
		}
		if f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR {
			// right to left (sideways-lr: upwards): offsets run from the
			// end edge
			if start > f.Start || end < f.End {
				whole = min(length, t.textOffset(b, n.Data, &f, f.End))
			}
			from, to = whole-min(to, whole), whole-min(from, whole)
		}
		// (as Chrome, out to 1/64 px; a place alone to the one before it)
		x0, x1 := x+math.Floor(from*64+1e-4)/64, x+min(length, math.Ceil(to*64-1e-4)/64)
		if from == to || x1 < x0 {
			x1 = x0
		}
		r := Rect{x0, f.Y, x1 - x0, f.H}
		if f.Vertical {
			r = Rect{f.X, x0, f.W, x1 - x0}
		}
		if max(start, f.Start) >= min(end, last) {
			places = append(places, b.Xform().Rect(r))
		} else {
			out = append(out, b.Xform().Rect(r))
			if f.IsCut() && f.Cut.To > f.Cut.From { // (what is shown of it too)
				if s := f.shownRect().Intersect(r); s.W > 0 && s.H > 0 {
					out = append(out, b.Xform().Rect(s))
				}
			}
		}
		if h, ok := b.HyphenRect(&f); ok && end >= last {
			out = append(out, b.Xform().Rect(h))
		}
	}
	if len(b.Frags) > 0 && end > start {
		out = b.breakRect(out, n.Data, &b.Frags[len(b.Frags)-1], start, end)
	}
	if len(out) == 0 {
		return places
	}
	return out
}

const zwnj = "\u200c"

// breakRect appends the rectangle of the preserved line break after fragment
// f of a text box when the range [start, end) of its data has it: an empty
// one at the end of the line.
func (b *Box) breakRect(out []Rect, data string, f *Frag, start, end int) []Rect {
	if f.End < start || f.End >= end || f.End >= len(data) || data[f.End] != '\n' && data[f.End] != '\r' ||
		!b.Style.WhiteSpace.preservesNewlines() {
		return out
	}
	r := f.Rect
	atEnd := !b.Style.RTL
	if f.Vertical {
		if atEnd != (b.Style.WritingMode == SidewaysLR) {
			r.Y += r.H
		}
		r.H = 0
	} else {
		if atEnd {
			r.X += r.W
		}
		r.W = 0
	}
	return append(out, b.Xform().Rect(r))
}

// TextOffsetAt returns the offset in a text node's data closest to a
// document x on the fragment containing y (caretPositionFromPoint).
func (t *Tree) TextOffsetAt(n *html.Node, x, y float64) (int, bool) {
	b := t.Box(n)
	if b == nil || b.kind != kText || len(b.Frags) == 0 {
		return 0, false
	}
	best := 0
	for i, f := range b.Frags {
		// the fragment across the block axis (y; x in vertical lines,
		// whose block axis may run leftwards)
		bp, b0, b1 := y, f.Y, f.Y+f.H
		if f.Vertical {
			bp, b0, b1 = x, f.X, f.X+f.W
		}
		if bp >= b0 && bp < b1 {
			best = i
			break
		}
		if bp >= b0 != (f.Vertical && b.Style.WritingMode.FlowRL()) {
			best = i
		}
	}
	f := b.Frags[best]
	fx, fw := f.X, f.W
	if f.Vertical {
		x, fx, fw = y, f.Y, f.H
	}
	if f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR {
		x = 2*fx + fw - x // offsets run from the end edge
	}
	prev := f.Start
	for off := f.Start; off <= f.End; {
		w := t.textWidth(b, n.Data, &f, off)
		if fx+w > x {
			pw := t.textWidth(b, n.Data, &f, prev)
			if x-(fx+pw) < fx+w-x {
				return prev, true
			}
			return off, true
		}
		prev = off
		if off == f.End {
			break
		}
		_, sz := utf8DecodeRune(n.Data[off:])
		off += sz
	}
	return f.End, true
}

// CaretRect returns the caret of byte offset off in text node n's data:
// a zero-width rectangle as tall as the fragment holding it, in document
// coordinates.
func (t *Tree) CaretRect(n *html.Node, off int) (Rect, bool) {
	b := t.Box(n)
	if b == nil || b.kind != kText || len(b.Frags) == 0 {
		return Rect{}, false
	}
	f := b.Frags[len(b.Frags)-1]
	for _, g := range b.Frags {
		if off >= g.Start && off <= g.End {
			f = g
			break
		}
	}
	off = min(max(off, f.Start), f.End)
	w := t.textWidth(b, n.Data, &f, off)
	if f.Vertical {
		// a vertical line's caret is a zero-height rectangle across it
		if b.Style.WritingMode == SidewaysLR {
			return Rect{X: f.X, Y: f.Y + f.H - w, W: f.W}, true
		}
		return Rect{X: f.X, Y: f.Y + w, W: f.W}, true
	}
	if f.RTL {
		return Rect{X: f.X + f.W - w, Y: f.Y, H: f.H}, true
	}
	return Rect{X: f.X + w, Y: f.Y, H: f.H}, true
}

// TextFrags returns the fragments of text node n's box, in document
// coordinates, and whether its box is fixed (viewport coordinates).
func (t *Tree) TextFrags(n *html.Node) ([]Frag, bool) {
	b := t.Box(n)
	if b == nil || b.kind != kText {
		return nil, false
	}
	return b.Frags, b.Fixed()
}

// textWidth measures the text of b's fragment f, data[f.Start:f.End] of its
// node's, up to byte off of that (collapsed like layout). Ligatures are
// those of the whole fragment, a caret inside one taking its share of the
// advance.
func (t *Tree) textWidth(b *Box, data string, f *Frag, off int) float64 {
	return snapWidth(t.textOffset(b, data, f, off))
}

// textOffset is textWidth before it is rounded.
func (t *Tree) textOffset(b *Box, data string, f *Frag, off int) float64 {
	if t.lc == nil {
		t.lc = &lctx{}
	}
	before := textBefore{mark: off - f.Start}
	if b.Style.TextTransform == uni.Capitalize {
		var n int
		before.prev, n = utf8.DecodeLastRuneInString(data[:f.Start])
		before.prev2, _ = utf8.DecodeLastRuneInString(data[:f.Start-n])
	}
	var buf [4]seg
	text, _, _ := processText(data[f.Start:f.End], b.Style, &before, buf[:0])
	if len(f.Text) == len(text) {
		text = f.Text // (as its place among the text around has it)
	}
	if isTabs(text) {
		w := f.W
		if f.Vertical {
			w = f.H
		}
		return b.Style.tabsWidth(t.lc.metrics(b.Style).f, text, w, before.marked)
	}
	w, _ := t.lc.offsetIn(text, b.Style, before.marked, f.Context)
	if f.WordGap != 0 {
		w += f.WordGap * float64(strings.Count(text[:before.marked], " ")+strings.Count(text[:before.marked], "\u00a0"))
	}
	return w
}
