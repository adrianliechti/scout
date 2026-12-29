package layout

import (
	"math"

	"github.com/adrianliechti/scout/html"
)

// Fieldsets (HTML §15.3.13 "The fieldset and legend elements", as Chrome
// lays them out). A fieldset is an independent formatting context. Its
// first child box that is a legend, neither floated nor absolutely
// positioned, is its rendered legend: shrink-wrapped and placed on the
// block-start border, centred on it, which is not painted behind it. The
// rest of its content, ::before and ::after included, is in an anonymous
// content box after the legend, which takes the fieldset's padding,
// overflow and flex, grid or multi-column layout: the legend stays out of
// its scrollport, and a fieldset's scroll position is its content box's.
//
// The fieldset's box keeps its padding for its sizing (box-sizing, its
// intrinsic sizes) and for the legend, which is placed in what would be
// its content box; its content box lays its children out with it.

// What a box is to a fieldset (Box.fs).
const (
	fsBox     uint8 = 1 + iota // a fieldset's box
	fsContent                  // its anonymous content box
	fsLegend                   // its rendered legend
)

// fieldsetStyle is the style a fieldset's box is laid out with: a block
// container (an inline-block when inline-level) that neither scrolls nor
// clips, which its content box does, nor lays its children out in
// columns.
func fieldsetStyle(st *Style, inline bool) *Style {
	u := *st
	u.twins = nil
	u.Display = DisplayFlowRoot
	if inline {
		u.Display = DisplayInlineBlock
	}
	u.OverflowX, u.OverflowY = OverflowVisible, OverflowVisible
	u.ColumnCount, u.ColumnWidth, u.ColumnHeight = 0, Auto, Auto
	u.LineClamp, u.TextOverflow = 0, 0
	return &u
}

// fieldsetContentStyle is the style of a fieldset's anonymous content
// box, which inherits from the fieldset and takes the properties HTML
// lists of its computed style st.
func fieldsetContentStyle(st *Style) *Style {
	s := Inherit(st)
	switch st.Display {
	case DisplayFlex, DisplayInlineFlex:
		s.Display = DisplayFlex
		s.LegacyBox = st.LegacyBox
	case DisplayGrid, DisplayInlineGrid:
		s.Display = DisplayGrid
	default:
		s.Display = DisplayFlowRoot
	}
	s.AlignContent, s.AlignItems, s.AlignItemsSafe = st.AlignContent, st.AlignItems, st.AlignItemsSafe
	s.JustifyContent, s.JustifyItems, s.JustifyItemsSafe = st.JustifyContent, st.JustifyItems, st.JustifyItemsSafe
	s.Radius = st.Radius
	s.Padding = st.Padding
	s.ColumnCount, s.ColumnWidth, s.ColumnGap, s.RowGap = st.ColumnCount, st.ColumnWidth, st.ColumnGap, st.RowGap
	s.ColumnHeight, s.ColumnWrap = st.ColumnHeight, st.ColumnWrap
	s.FlexDirection, s.FlexWrap = st.FlexDirection, st.FlexWrap
	s.GridTemplateColumns, s.GridTemplateRows = st.GridTemplateColumns, st.GridTemplateRows
	s.GridAutoColumns, s.GridAutoRows, s.GridAutoFlow, s.GridAreas = st.GridAutoColumns, st.GridAutoRows, st.GridAutoFlow, st.GridAreas
	s.OverflowX, s.OverflowY = st.OverflowX, st.OverflowY
	s.TextOverflow, s.LineClamp = st.TextOverflow, st.LineClamp
	// the containing block of the content's positioned boxes, when the
	// fieldset would be theirs (Chrome)
	switch {
	case st.containsFixed():
		s.FixedCB = true
	case st.isPositioned():
		s.Position = PositionRelative
	}
	return s
}

// renderedLegend reports whether box c, a child box of a fieldset's
// content, can be its rendered legend.
func renderedLegend(c *Box) bool {
	return c.Node != nil && c.Pseudo == "" && c.kind != kText && isTag(c.Node, "legend") &&
		c.Style.Float == FloatNone && !c.Style.isOutOfFlow()
}

// fillFieldset adds the boxes of the children of n, a fieldset whose box
// is b and computed style st: its rendered legend, then its content box
// with the others.
func (bd *builder) fillFieldset(b *Box, n *html.Node, st *Style) {
	cs := fieldsetContentStyle(st)
	if old := bd.oldBox(n); bd.prev != nil && old != nil && old.fs == fsBox && old.fsSrc == st {
		// (the same style as the previous box's: its children may be
		// the previous ones, laid out in content boxes alike)
		if _, oc := old.fieldsetParts(); oc != nil && oc.Style.Equal(cs) {
			cs = oc.Style
		}
	}
	content := &Box{Style: cs, anonymous: true, bfcRoot: true, fs: fsContent, styleMod: modFieldset}
	switch cs.Display {
	case DisplayFlex:
		content.kind = kFlex
	case DisplayGrid:
		content.kind = kGrid
	default:
		content.kind = kBlock
	}
	b.add(content)
	b.pseudoSt[0] = bd.pseudo(content, n, "before")
	bd.addChildren(content, n, st)
	b.pseudoSt[1] = bd.pseudo(content, n, "after")
	var legend *Box
	for i, c := range content.Children {
		if renderedLegend(c) {
			legend = c
			content.Children = append(content.Children[:i], content.Children[i+1:]...)
			break
		}
	}
	bd.fixup(content)
	if legend != nil {
		legend.fs = fsLegend
		legend.bfcRoot = true // it lays out its content on its own
		legend.inlineLevel = false
		b.Children = []*Box{legend, content}
		legend.Parent = b
	}
}

// fieldsetParts returns the rendered legend (nil: none) and the content
// box of a fieldset's box.
func (b *Box) fieldsetParts() (legend, content *Box) {
	if b.fs != fsBox {
		return nil, nil
	}
	for _, c := range b.Children {
		switch c.fs {
		case fsLegend:
			legend = c
		case fsContent:
			content = c
		}
	}
	return legend, content
}

// layoutFieldset lays out a fieldset's box under c: its rendered legend
// on its block-start border, its content box below.
func (lc *lctx) layoutFieldset(b *Box, c cons) {
	legend, content := b.fieldsetParts()
	b.W = lc.resolveWidth(b, c)
	defH, hasDefH := lc.definiteH(b, c)
	bt, bb := b.Border[Top], b.Border[Bottom]
	innerW := math.Max(0, b.W-b.Border[Left]-b.Border[Right])
	// the legend is laid out in what would be the fieldset's content box
	legW := math.Max(0, innerW-b.Padding[Left]-b.Padding[Right])
	blockStart := bt // where the content box starts
	if legend != nil {
		lc.layout(legend, cons{cbW: legW, cbH: -1, w: -1, h: -1, shrink: true, availW: legW}, nil, 0, 0)
		// its border box centred on the border, or at the fieldset's
		// edge when it is the taller; its block-end margin makes room
		y := math.Max(0, (bt-legend.H)/2)
		blockStart = math.Max(bt, y+legend.H+legend.Margin[Bottom])
		x := legendInlineOffset(b, legend, legW)
		if b.Style.RTL {
			legend.x = b.W - b.Border[Right] - b.Padding[Right] - x - legend.W
		} else {
			legend.x = b.Border[Left] + b.Padding[Left] + x
		}
		legend.y = y
	}
	// what the legend adds to the block-start border counts against a
	// definite height (HTML: subtracted from the block-size), and the
	// content box is no shorter than nothing
	minH := b.bpV() + blockStart - bt
	cc := cons{cbW: c.cbW, cbH: -1, w: innerW, h: -1} // (its padding is the fieldset's: percentages of the same)
	ch, contained := b.containedSize(1)
	switch {
	case hasDefH:
		b.H = math.Max(defH, minH)
		cc.h = b.H - blockStart - bb
		lc.layout(content, cc, nil, 0, 0)
	case contained:
		// size containment: as tall as with nothing in it, the legend
		// too (its content overflows)
		b.H = b.clampH(ch+b.bpV(), c.cbH)
		lc.layout(content, cc, nil, 0, 0)
	default:
		lc.layout(content, cc, nil, 0, 0)
		b.H = math.Max(b.clampH(blockStart+content.H+bb, c.cbH), minH)
		if room := b.H - blockStart - bb; room < content.H {
			// a max-height: the content box gets what is left (a
			// min-height doesn't stretch it)
			cc.h = room
			lc.layout(content, cc, nil, 0, 0)
		}
	}
	content.x, content.y = b.Border[Left], blockStart
	// its baselines are its content's
	b.baseline, b.hasBaseline = content.y+content.baseline, content.hasBaseline
	b.firstBL, b.hasFirstBL = content.y+content.firstBL, content.hasFirstBL
}

// legendInlineOffset returns the offset of a rendered legend's border
// box from the inline start of the fieldset's content box legW wide, as
// Chrome places it: after its inline-start margin, or by its auto
// margins, or by its text-align (left, right and center only; the
// legacy align attribute maps to it), which an end margin offsets.
func legendInlineOffset(b, legend *Box, legW float64) float64 {
	st := legend.Style
	ms, me := legend.Margin[Left], legend.Margin[Right]
	autoS, autoE := st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
	far := TextAlignRight // the alignment of the inline end
	if b.Style.RTL {
		ms, me, autoS, autoE = me, ms, autoE, autoS
		far = TextAlignLeft
	}
	x := ms
	free := legW - legend.W
	if free <= 0 {
		return x
	}
	switch {
	case autoS && autoE:
		x = free / 2
	case autoS:
		x = free - me
	case autoE:
	case st.TextAlign == TextAlignCenter && st.WebkitAlign == WebkitNone:
		x += free / 2
	case st.TextAlign == far && st.WebkitAlign == WebkitNone:
		x += free - me
	}
	return x
}

// fieldsetIntrinsic returns the min- and max-content widths of a
// fieldset's content, its borders and padding aside: the wider of its
// legend's margin box and its content box's (whose padding is the
// fieldset's).
func (lc *lctx) fieldsetIntrinsic(b *Box) (mn, mx float64) {
	legend, content := b.fieldsetParts()
	if legend != nil {
		lmn, lmx := lc.intrinsic(legend)
		m := fixedM(legend.Style)
		mn, mx = lmn+m, lmx+m
	}
	if content != nil {
		cmn, cmx := lc.intrinsic(content)
		p := fixedBP(content.Style)
		mn, mx = math.Max(mn, cmn-p), math.Max(mx, cmx-p)
	}
	return mn, mx
}

// ScrollBox returns the box that scrolls the content of b's element: a
// fieldset's content box, else b.
func (b *Box) ScrollBox() *Box {
	if b != nil && b.fs == fsBox {
		if _, c := b.fieldsetParts(); c != nil {
			return c
		}
	}
	return b
}

// ScrollNode returns the element whose scroll position b's content
// scrolls by: b's own (a fieldset's for its content box); nil for other
// anonymous and generated boxes.
func (b *Box) ScrollNode() *html.Node {
	if b.fs == fsContent && b.Parent != nil {
		return b.Parent.Node
	}
	if b.Pseudo != "" {
		return nil
	}
	return b.Node
}

// FieldsetContainer returns the content box of a fieldset that is the
// containing block of b, an absolutely or fixed positioned box (nil when
// another box is): the box Chrome measures its offsetLeft and offsetTop
// from.
func (b *Box) FieldsetContainer() *Box {
	if b == nil || b.Style == nil || b.kind == kText || !b.Style.isOutOfFlow() {
		return nil
	}
	if cb := cbBoxOf(b); cb != nil && cb.fs == fsContent {
		return cb
	}
	return nil
}

// LegendGap returns how a fieldset's box with a rendered legend paints
// its decorations (Chrome's FieldsetPainter): its background, shadows
// and border in its border box less inset on the block-start side, by
// half of what the legend is taller than the border there; its border
// not behind gap, where the legend's border box is laid out (before a
// relative offset), across the border's side (document coordinates). ok
// is false for other boxes.
func (b *Box) LegendGap() (inset [4]float64, gap Rect, ok bool) {
	legend, _ := b.fieldsetParts()
	if legend == nil {
		return inset, gap, false
	}
	bb, lb := b.BorderBox(), legend.BorderBox()
	if legend.hasInsets && legend.Style.Position == PositionRelative {
		// where the legend is laid out: a relative offset doesn't move it
		lb.X, lb.Y = lb.X-legend.insets[Left], lb.Y-legend.insets[Top]
	}
	side := Top
	switch b.Style.WritingMode {
	case VerticalRL, SidewaysRL:
		side = Right
	case VerticalLR, SidewaysLR:
		side = Left
	}
	if side == Top {
		inset[Top] = math.Max(0, (lb.H-b.Border[Top])/2)
		return inset, Rect{lb.X, bb.Y, lb.W, math.Max(lb.H, b.Border[Top])}, true
	}
	w := math.Max(lb.W, b.Border[side])
	inset[side] = math.Max(0, (lb.W-b.Border[side])/2)
	gap = Rect{bb.X, lb.Y, w, lb.H}
	if side == Right {
		gap.X = bb.Right() - w
	}
	return inset, gap, true
}
