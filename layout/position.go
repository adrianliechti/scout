package layout

import (
	"math"
	"slices"
)

// Absolutely positioned boxes (CSS 2.1 §10.3.7, §10.6.4, css-position-3):
// laid out after the in-flow content, against the padding box of the
// nearest positioned ancestor (the viewport for position: fixed), from
// their insets or their static position. And scrollable overflow
// (css-overflow-3): scroll sizes and the document size.

func (lc *lctx) positionOutOfFlow(b *Box) {
	for _, ch := range b.Children {
		if ch.isOutOfFlow() && ch.kind != kText { // (a text run has its element's style)
			lc.placeAbs(ch)
		}
		lc.positionOutOfFlow(ch)
	}
}

// containerOf returns the box whose border box an out-of-flow box's
// position is relative to: its nearest non-inline ancestor.
func containerOf(b *Box) *Box {
	p := b.Parent
	for p != nil && p.IsInline() {
		p = p.Parent
	}
	return p
}

// cbRect returns the containing block of an absolutely or fixed
// positioned box in document coordinates, and whether it stays in the
// viewport: a fixed box's is the viewport, unless an ancestor's transform,
// filter or the like makes it that ancestor's.
func (lc *lctx) cbRect(b *Box) (Rect, bool) {
	fixed := b.Style.Position == PositionFixed
	if b.top {
		return Rect{0, 0, lc.vw, lc.vh}, fixed
	}
	for p := b.Parent; p != nil; p = p.Parent {
		if fixed && p.containsFixed() || !fixed && p.containsAbs() {
			r := p.PaddingBox()
			if p.IsInline() {
				r = p.BorderBox()
				if len(p.Frags) > 0 {
					f0 := p.Frags[0].Rect
					r.X, r.Y = f0.X+p.Border[Left], f0.Y+p.Border[Top]
				}
			}
			if s := &b.static; s.area && p == b.Parent {
				bb := p.BorderBox()
				r = Rect{bb.X + s.x, bb.Y + s.y, s.w, s.h}
			}
			if !p.IsInline() && p.Style.isScrollContainer() {
				r.X -= p.scrollX
				r.Y -= p.scrollY
			}
			return r, p.fixed
		}
	}
	return Rect{0, 0, lc.vw, lc.vh}, fixed
}

func (lc *lctx) placeAbs(b *Box) {
	st := b.Style
	cont := containerOf(b)
	if cont == nil {
		return
	}
	cr, cbFixed := lc.cbRect(b)
	cbW, cbH := cr.W, cr.H
	// container origin (scrolled) in document coordinates
	cx, cy := cont.ax-cont.scrollX, cont.ay-cont.scrollY
	// scrolling a container between the box and its containing block
	// doesn't move its static position
	stx, sty := cx, cy
	cbBox := cbBoxOf(b)
	for p := cont; p != nil && p != cbBox; p = p.Parent {
		if !p.IsInline() && p.Style.isScrollContainer() {
			stx, sty = stx+p.scrollX, sty+p.scrollY
		}
	}
	static := b.staticPos()
	sx, sy := stx+static.x, sty+static.y
	if cont.cols != nil || cont.split != nil {
		dx, dy := staticMove(cont, static.x, static.y)
		sx, sy = sx+dx, sy+dy
	}
	// (the parts of a containing block in several columns, as one)
	var back func(x, y float64) (float64, float64)
	if cbBox != nil && cbBox.split != nil && !b.Style.WritingMode.Vertical() {
		cr, back = cbBox.stitched(cr)
		cbH = cr.H
	}
	if b.top {
		static, sx, sy = staticPos{}, 0, 0
	} else if !static.set {
		sx, sy = cx+cont.Border[Left]+cont.Padding[Left], cy+cont.Border[Top]+cont.Padding[Top]
	}
	var x, y float64
	b.anchorHidden, b.tryIdx = false, 0
	if st.anchored() {
		x, y = lc.placeAnchored(b, cr, cbFixed, cbBox, sx, sy)
	} else {
		b.edges(cbW)
		left, okL := st.Inset[Left].Resolve(cbW)
		right, okR := st.Inset[Right].Resolve(cbW)
		top, okT := st.Inset[Top].Resolve(cbH)
		bottom, okB := st.Inset[Bottom].Resolve(cbH)
		c := cons{cbW: cbW, cbH: cbH, w: -1, h: -1, shrink: true}
		_, wSpec := b.specW(cbW)
		avail := cbW - b.mH()
		if okL {
			avail -= left
		}
		if okR {
			avail -= right
		}
		if !okL && !okR {
			// from its static position on, or around it
			switch at := sx - cr.X + static.fx*static.w; static.fx {
			case 0:
				avail -= at
			case 1:
				avail += at - cbW
			default:
				avail += 2*math.Min(at, cbW-at) - cbW
			}
		}
		c.availW = math.Max(tiny, math.Max(0, avail)+b.mH())
		if b.Style.WritingMode.Vertical() {
			// an orthogonal flow's inline size fits in the containing
			// block's height less the insets
			availH := cbH - b.mV()
			if okT {
				availH -= top
			}
			if okB {
				availH -= bottom
			}
			c.availH = math.Max(0, availH) + b.mV()
		}
		if !wSpec && okL && okR && b.kind != kReplaced && b.kind != kTable && st.Width.Kind == LengthAuto {
			c.w = b.clampW(math.Max(0, cbW-left-right-b.mH()), cbW)
		}
		_, hSpec := b.specH(cbH)
		fillH := cbH - b.mV() // what the insets, or its static position, leave of it
		if okT {
			fillH -= top
		} else if !okB {
			fillH -= sy - cr.Y
		}
		if okB {
			fillH -= bottom
		}
		if st.Height.Kind == LengthStretch {
			c.h = b.clampH(math.Max(0, fillH), cbH)
		} else if !hSpec && okT && okB && b.kind != kReplaced && b.kind != kTable && st.Height.IsAuto() {
			c.h = b.clampH(math.Max(0, cbH-top-bottom-b.mV()), cbH)
		}
		lc.layoutOutOfFlow(b, c)
		if st.MinHeight.Kind == LengthStretch && b.H < fillH || st.MaxHeight.Kind == LengthStretch && b.H > fillH {
			c.h = b.clampH(math.Max(0, fillH), cbH)
			lc.layoutOutOfFlow(b, c)
		}
		switch {
		case okL && okR && st.Margin[Left].IsAuto() && st.Margin[Right].IsAuto():
			free := cbW - left - right - b.W
			if free > 0 {
				b.Margin[Left], b.Margin[Right] = free/2, free/2
			}
			x = cr.X + left + b.Margin[Left]
		case okL && okR && st.Margin[Left].IsAuto():
			// one auto margin takes the room left (CSS 2.1 §10.3.7)
			b.Margin[Left] = cbW - left - right - b.W - b.Margin[Right]
			x = cr.X + left + b.Margin[Left]
		case okL:
			x = cr.X + left + b.Margin[Left]
		case okR:
			x = cr.X + cbW - right - b.Margin[Right] - b.W
		default:
			x = sx + static.fx*(static.w-b.W-b.mH()) + b.Margin[Left]
		}
		switch {
		case okT && okB && st.Margin[Top].IsAuto() && st.Margin[Bottom].IsAuto():
			free := cbH - top - bottom - b.H
			if free > 0 {
				b.Margin[Top], b.Margin[Bottom] = free/2, free/2
			}
			y = cr.Y + top + b.Margin[Top]
		case okT && okB && st.Margin[Top].IsAuto():
			b.Margin[Top] = cbH - top - bottom - b.H - b.Margin[Bottom]
			y = cr.Y + top + b.Margin[Top]
		case okT:
			y = cr.Y + top + b.Margin[Top]
		case okB:
			y = cr.Y + cbH - bottom - b.Margin[Bottom] - b.H
		default:
			y = sy + static.fy*(static.h-b.H-b.mV()) + b.Margin[Top]
		}
		b.insets = [4]float64{
			Top:    y - b.Margin[Top] - cr.Y,
			Right:  cr.X + cbW - (x + b.W + b.Margin[Right]),
			Bottom: cr.Y + cbH - (y + b.H + b.Margin[Bottom]),
			Left:   x - b.Margin[Left] - cr.X,
		}
		if back != nil && (okT || okB) {
			x, y = back(x, y)
		}
	}
	b.x, b.y = x-cx, y-cy
	b.hasInsets = true
	if lc.placed == nil {
		lc.placed = map[*Box]bool{}
	}
	lc.placed[b] = true
	fixed := cont.fixed
	if b.Style.Position == PositionFixed {
		fixed = cbFixed // in the viewport, unless its containing block is not
	}
	lc.absPass(b, cx, cy, fixed)
}

// hangless returns the box of an inline-level box without the spaces that
// hang at its lines' ends, ok false when none do.
func (b *Box) hangless() (r Rect, ok bool) {
	for i := range b.Frags {
		ok = ok || b.Frags[i].Hang > 0
	}
	if !ok {
		return r, false
	}
	rtl := b.container != nil && b.container.Style.RTL
	for i, f := range b.Frags {
		x := f.Rect
		start, size := &x.X, &x.W
		if f.Vertical {
			start, size = &x.Y, &x.H
		}
		// (it may be amid the spaces: then it has no size where they start)
		if rtl {
			*start += f.Hang
		} else {
			*start -= max(0, f.Hang-*size)
		}
		*size = max(0, *size-f.Hang)
		if i == 0 {
			r = x
		} else {
			r = r.Union(x)
		}
		if h, ok := b.HyphenRect(&f); ok {
			r = r.Union(h)
		}
	}
	return r, true
}

// spill is the overflow of positioned boxes on the way up to their
// containing blocks: the boxes between, which don't move with them or clip
// them, don't scroll to them either.
type spill []spilled

type spilled struct {
	cb         *Box
	l, t, r, b float64
}

// overflowOf adds the overflow of b's child ch to what calls add: at once,
// or if another box contains the child, there. Fixed positioned boxes of
// the viewport are nobody's.
func (b *Box) overflowOf(ch *Box, sp *spill, add func(l, t, r, b float64)) {
	l, t, r, bt := ch.overflow(sp)
	if ch.kind != kText && ch.isOutOfFlow() { // (a text run has its element's style)
		if cb := cbBoxOf(ch); cb != b {
			if cb != nil || !ch.top && ch.Style.Position != PositionFixed {
				*sp = append(*sp, spilled{cb, l, t, r, bt})
			}
			return
		}
	}
	add(l, t, r, bt)
}

// spilled adds the overflow of the boxes b contains from further down,
// those since index from.
func (b *Box) spilled(sp *spill, from int, add func(l, t, r, b float64)) {
	if from == len(*sp) {
		return
	}
	*sp = slices.DeleteFunc(*sp, func(x spilled) bool {
		if x.cb == b {
			add(x.l, x.t, x.r, x.b)
		}
		return x.cb == b
	})
}

// nowhere is the extent of nothing: its union with others is theirs.
func nowhere() (left, top, right, bottom float64) {
	return math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
}

// overflow computes scroll sizes; it returns the extent (left, top, right,
// bottom) of b and its descendants as seen by its ancestors: border boxes
// where their transforms put them, without the margins and padding that
// only extend b's own scrollable area. That area extends right and down,
// but left instead of right when b is right to left (its scroll origin is
// at the right).
func (b *Box) overflow(sp *spill) (left, top, right, bottom float64) {
	r := b.bounds()
	x0, y0, x1, y1 := r.X, r.Y, r.Right(), r.Bottom()
	if b.IsInline() {
		if len(b.Frags) == 0 {
			x0, y0, x1, y1 = nowhere()
		}
		if r, ok := b.hangless(); ok {
			x0, y0, x1, y1 = r.X, r.Y, r.Right(), r.Bottom()
		}
		add := func(l, t, r, b float64) {
			x0, y0, x1, y1 = math.Min(x0, l), math.Min(y0, t), math.Max(x1, r), math.Max(y1, b)
		}
		from := len(*sp)
		for _, ch := range b.Children {
			b.overflowOf(ch, sp, add)
		}
		b.spilled(sp, from, add)
		return x0, y0, x1, y1
	}
	pb := b.PaddingBox()
	sx, ex, ey := pb.X, pb.Right(), pb.Bottom() // b's scrollable area
	if b.Style.isScrollContainer() {
		// (its content is scrolled by that much, the box is not)
		sx, ex, ey = sx-b.scrollX, ex-b.scrollX, ey-b.scrollY
	}
	lx, ly, ox, oy := x0, y0, x1, y1 // what b's ancestors see
	if b.hasParts() {
		b.partsOverflow(sp)
		return lx, ly, ox, oy
	}
	if b.kind == kReplaced && len(b.Children) > 0 {
		for _, ch := range b.Children { // (HTML in a drawing: overflows its own box)
			ch.overflow(sp)
		}
		b.ScrollW, b.ScrollH = pb.W, pb.H
		return lx, ly, ox, oy
	}
	// A scroll container scrolls to the end of its in-flow content, with
	// the margins there, and its padding after it; other boxes overflow
	// by what their content covers.
	scrolls := b.Style.isScrollContainer()
	var padR, padB float64
	if scrolls {
		padR, padB = b.Padding[Right], b.Padding[Bottom]
		if b.kind == kBlock && b.cols == nil && !b.Style.WritingMode.Vertical() {
			ey = math.Max(ey, y0-b.scrollY+b.cellH-b.Border[Bottom])
		}
	}
	for _, ln := range b.Lines {
		ey = math.Max(ey, ln.Y+ln.H+padB)
		oy = math.Max(oy, ln.Y+ln.H)
	}
	add := func(l, t, r, b float64) {
		if l < r && t < b { // (what is empty overflows nothing, as in Chrome)
			lx, ly, ox, oy = math.Min(lx, l), math.Min(ly, t), math.Max(ox, r), math.Max(oy, b)
			sx, ex, ey = math.Min(sx, l), math.Max(ex, r), math.Max(ey, b)
		}
	}
	from := len(*sp)
	for _, ch := range b.Children {
		inline := ch.IsInline()
		flow := inline || ch.inFlow()
		if flow || ch.isFloat() {
			add(ch.overflow(sp))
		} else {
			b.overflowOf(ch, sp, add)
			continue
		}
		switch {
		case inline:
			if len(ch.Frags) > 0 && scrolls {
				r := ch.bounds()
				if h, ok := ch.hangless(); ok {
					r = h
				}
				ex, ey = math.Max(ex, r.Right()+padR), math.Max(ey, r.Bottom()+padB)
			}
		case b.cols != nil:
			if scrolls {
				ey = math.Max(ey, ch.bounds().Bottom()+padB)
			}
		case scrolls || b.inlineFC && flow: // (a line is as wide as the margin boxes in it)
			// the margins at the inline end as specified (Chrome: not the
			// one an over-constrained width adjusts)
			cw := b.ContentBox().W
			r := ch.BorderBox()
			if !b.inlineFC {
				// (where the flow has it, not where position: relative does)
				r.X, r.Y = b.ax-b.scrollX+ch.x, b.ay-b.scrollY+ch.y
			}
			ex = math.Max(ex, r.Right()+ch.Style.Margin[Right].Or(cw, 0)+padR)
			sx = math.Min(sx, r.X-ch.Style.Margin[Left].Or(cw, 0)-padR)
			switch {
			case !scrolls:
			case b.kind == kBlock: // (its margins are in cellH)
				ey = math.Max(ey, r.Bottom()+padB)
			case b.kind == kFlex: // (a negative one doesn't count)
				ey = math.Max(ey, r.Bottom()+math.Max(0, ch.Margin[Bottom])+padB)
			default:
				ey = math.Max(ey, r.Bottom()+ch.Margin[Bottom]+padB)
			}
		}
	}
	b.spilled(sp, from, add)
	if b.kind == kTable && b.CollapsedBorders() && !b.Style.isScrollContainer() {
		ex, ey = math.Max(ex, x1), math.Max(ey, y1) // (Chrome)
	}
	if b.Style.isScrollContainer() {
		sx += b.scrollX
		ex += b.scrollX
		ey += b.scrollY
	}
	b.ScrollW = math.Max(pb.W, ex-pb.X)
	if b.ScrollsRTL() {
		b.ScrollW = math.Max(pb.W, pb.Right()-sx)
	}
	b.ScrollH = math.Max(pb.H, ey-pb.Y)
	if field := b.Field; field != nil && !b.clipsPlaceholder() {
		w, h := field.Width, float64(len(field.Lines))*field.LineHeight
		if b.Style.WritingMode.Vertical() {
			w, h = h, w
		}
		b.ScrollW = math.Max(pb.W, w+b.Padding[Left]+b.Padding[Right])
		b.ScrollH = math.Max(pb.H, h+b.Padding[Top]+b.Padding[Bottom])
	}
	cx, cy := b.Style.clipsAxes()
	if cx {
		lx, ox = x0, x1
	}
	if cy {
		ly, oy = y0, y1
	}
	if b.transformed() && lx <= ox {
		m := b.ownXform().Rect(Rect{lx, ly, ox - lx, oy - ly})
		return m.X, m.Y, m.Right(), m.Bottom()
	}
	return lx, ly, ox, oy
}

// escapesScroller reports whether b is positioned against a containing
// block outside a scroll container it is in. That container's scrolling
// does not move b, and b is no part of its scrollable overflow (as in
// Chrome); counted, it would grow the container's scroll range by every
// pixel scrolled (a dialog's tooltips placed against the dialog). The
// container clips the overflow it shows its ancestors, so b's is dropped.
func escapesScroller(b *Box) bool {
	if b.kind == kText || !b.isOutOfFlow() { // (a text run has its element's style)
		return false
	}
	cb := cbBoxOf(b)
	for p := b.Parent; p != nil && p != cb; p = p.Parent {
		if p.IsScrollContainer() {
			return true
		}
	}
	return false
}

// ScrollsRTL reports whether b's scroll origin is at its right edge (right
// to left): its horizontal scroll offset then runs from -(ScrollW - the
// padding box width) to 0.
func (b *Box) ScrollsRTL() bool {
	st := b.Style
	if st == nil {
		return false
	}
	if b.Field != nil {
		// a field's lines go right to left in vertical-rl, a horizontal
		// one's text from its inline start
		if st.WritingMode.Vertical() {
			return st.WritingMode.FlowRL()
		}
		return st.RTL
	}
	if st.WritingMode.Vertical() {
		// blocks flowing right to left start at the right
		// (css-writing-modes-4 §7.1)
		return st.WritingMode.FlowRL()
	}
	rtl := st.RTL
	if b.kind == kFlex {
		// a flex container's origin is at its main start (rows) or cross
		// start (columns)
		switch st.FlexDirection {
		case FlexRowReverse:
			rtl = !rtl
		case FlexColumn, FlexColumnReverse:
			if st.FlexWrap == FlexWrapReverse {
				rtl = !rtl
			}
		}
	}
	return rtl
}

// ScrollsUp reports whether b's scroll origin is at its bottom edge: its
// vertical scroll offset then runs from -(ScrollH - the padding box
// height) to 0. A vertical text field's is where its text starts, at the
// bottom when right to left in vertical-rl and vertical-lr, and when left
// to right in sideways-lr, whose lines run up.
func (b *Box) ScrollsUp() bool {
	st := b.Style
	if st == nil || b.Field == nil || !st.WritingMode.Vertical() {
		return false
	}
	return (st.WritingMode == SidewaysLR) != st.RTL
}

// firstLineBaselineX returns the physical x of the baseline of b's first
// vertical line relative to its border box, descending into block
// children.
func firstLineBaselineX(b *Box) (float64, bool) {
	if b.inlineFC {
		if len(b.Lines) > 0 {
			return b.Lines[0].rb, true
		}
		return 0, false
	}
	for _, ch := range b.Children {
		if ch.inFlow() && !ch.IsInline() && (ch.kind == kBlock || ch.kind == kCell) {
			if v, ok := firstLineBaselineX(ch); ok {
				return ch.x + v, true
			}
		}
	}
	return 0, false
}
