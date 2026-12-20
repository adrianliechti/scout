package layout

import "sync"

// Writing modes (css-writing-modes-4). Layout runs in logical
// coordinates, as Blink's LayoutNG and Gecko do: the layout algorithms
// see x as the inline axis, from line-left to line-right, and y as the
// block axis, from block-start to block-end, which is horizontal-tb's
// physical geometry. A box in a vertical writing mode is laid out with a
// twin of its style whose physical properties are transposed into those
// axes (width is its inline size, height its block size, the top margin
// its block-start margin...), and after the layout pass its geometry and
// that of its lines and fragments are mapped to physical coordinates
// (toPhysical), so that what reads the tree after layout (positioning,
// painting, hit testing, the DOM's geometry) sees physical boxes. The next
// layout maps them back from the logical geometry it saved (toLayout).
//
// A box whose writing mode differs from its parent's is laid out as an
// independent formatting context (§3.3): its own box in its parent's
// coordinates, its contents in its own (layoutWMRoot); one whose inline
// axis is its parent's block axis is an orthogonal flow (§7), whose
// available inline size comes from its containing block's block size or
// the initial containing block.

// WritingMode is the writing-mode property.
type WritingMode uint8

const (
	HorizontalTB WritingMode = iota
	VerticalRL
	VerticalLR
	SidewaysRL
	SidewaysLR
)

// Vertical reports whether lines run vertically.
func (w WritingMode) Vertical() bool { return w != HorizontalTB }

// FlowRL reports whether blocks flow right to left.
func (w WritingMode) FlowRL() bool { return w == VerticalRL || w == SidewaysRL }

// sides maps the sides of the logical box (Top: block-start, Right:
// line-right, Bottom: block-end, Left: line-left) to physical sides.
func (w WritingMode) sides() [4]int {
	switch w {
	case VerticalRL, SidewaysRL:
		return [4]int{Top: Right, Right: Bottom, Bottom: Left, Left: Top}
	case VerticalLR:
		return [4]int{Top: Left, Right: Bottom, Bottom: Right, Left: Top}
	case SidewaysLR:
		// line-left is the bottom: the inline axis runs upwards
		return [4]int{Top: Left, Right: Top, Bottom: Right, Left: Bottom}
	}
	return [4]int{Top, Right, Bottom, Left}
}

// TextOrientation is the text-orientation property: the orientation of
// characters in vertical lines (§5.1).
type TextOrientation uint8

const (
	OrientMixed    TextOrientation = iota // upright CJK, other scripts turned 90° clockwise
	OrientUpright                         // all characters upright
	OrientSideways                        // all characters turned 90° clockwise
)

// CentralBaseline reports whether a style's text aligns on the central
// baseline (css-inline-3 dominant-baseline: auto): in vertical lines
// unless the text is set sideways.
func (s *Style) CentralBaseline() bool {
	return (s.WritingMode == VerticalRL || s.WritingMode == VerticalLR) && s.TextOrientation != OrientSideways
}

// styleTwins are a physical style's twins in the vertical writing modes
// (of), or the physical style of a twin (phys, transposed for wm). owner
// is the style they belong to: a copy of a style doesn't share them.
type styleTwins struct {
	owner *Style
	of    [5]*Style
	phys  *Style
	wm    WritingMode
}

var twinMu sync.Mutex

// physical returns the physical style of s, which may be a twin.
func (s *Style) physical() *Style {
	t := s.twins
	switch {
	case t == nil || t.phys == nil:
		return s
	case t.owner != s:
		// a copy of a twin (anchor positioning's used styles): its own
		// transposition back
		return untranspose(s, t.wm)
	}
	return t.phys
}

// inWM returns the style transposed into the logical coordinates of
// writing mode wm: s's physical style for horizontal-tb.
func (s *Style) inWM(wm WritingMode) *Style {
	p := s.physical()
	if wm == HorizontalTB {
		return p
	}
	twinMu.Lock()
	defer twinMu.Unlock()
	if p.twins == nil || p.twins.owner != p {
		p.twins = &styleTwins{owner: p}
	}
	if t := p.twins.of[wm]; t != nil {
		return t
	}
	t := transpose(p, wm)
	t.twins = &styleTwins{owner: t, phys: p, wm: wm}
	p.twins.of[wm] = t
	return t
}

// transpose returns a copy of the physical style p with its physical
// properties in wm's logical coordinates.
func transpose(p *Style, wm WritingMode) *Style {
	t := *p
	t.twins = nil
	sd := wm.sides()
	for i := range 4 {
		j := sd[i]
		t.Margin[i], t.Padding[i], t.Border[i] = p.Margin[j], p.Padding[j], p.Border[j]
		t.BorderSt[i], t.BorderCol[i], t.Inset[i] = p.BorderSt[j], p.BorderCol[j], p.Inset[j]
	}
	if wm.Vertical() {
		t.Width, t.Height = p.Height, p.Width
		t.MinWidth, t.MinHeight = p.MinHeight, p.MinWidth
		t.MaxWidth, t.MaxHeight = p.MaxHeight, p.MaxWidth
		t.OverflowX, t.OverflowY = p.OverflowY, p.OverflowX
		if p.AspectRatio > 0 {
			t.AspectRatio = 1 / p.AspectRatio
		}
		t.NaturalW, t.NaturalH = p.NaturalH, p.NaturalW
		if p.NaturalRatio > 0 {
			t.NaturalRatio = 1 / p.NaturalRatio
		}
		t.IntrinsicW, t.IntrinsicH = p.IntrinsicH, p.IntrinsicW
		t.Contain &^= ContainSizeW | ContainSizeH
		if p.Contain&ContainSizeW != 0 {
			t.Contain |= ContainSizeH
		}
		if p.Contain&ContainSizeH != 0 {
			t.Contain |= ContainSizeW
		}
		t.BorderSpacingX, t.BorderSpacingY = p.BorderSpacingY, p.BorderSpacingX
	}
	return &t
}

// untranspose is transpose's inverse, for a copy of a twin.
func untranspose(t *Style, wm WritingMode) *Style {
	p := *t
	p.twins = nil
	sd := wm.sides()
	for i := range 4 {
		j := sd[i]
		p.Margin[j], p.Padding[j], p.Border[j] = t.Margin[i], t.Padding[i], t.Border[i]
		p.BorderSt[j], p.BorderCol[j], p.Inset[j] = t.BorderSt[i], t.BorderCol[i], t.Inset[i]
	}
	if wm.Vertical() {
		q := transpose(&Style{Width: t.Width, Height: t.Height, MinWidth: t.MinWidth, MinHeight: t.MinHeight,
			MaxWidth: t.MaxWidth, MaxHeight: t.MaxHeight, OverflowX: t.OverflowX, OverflowY: t.OverflowY,
			AspectRatio: t.AspectRatio, NaturalW: t.NaturalW, NaturalH: t.NaturalH, NaturalRatio: t.NaturalRatio,
			IntrinsicW: t.IntrinsicW, IntrinsicH: t.IntrinsicH, Contain: t.Contain,
			BorderSpacingX: t.BorderSpacingX, BorderSpacingY: t.BorderSpacingY}, VerticalRL)
		p.Width, p.Height, p.MinWidth, p.MinHeight, p.MaxWidth, p.MaxHeight = q.Width, q.Height, q.MinWidth, q.MinHeight, q.MaxWidth, q.MaxHeight
		p.OverflowX, p.OverflowY, p.AspectRatio = q.OverflowX, q.OverflowY, q.AspectRatio
		p.NaturalW, p.NaturalH, p.NaturalRatio = q.NaturalW, q.NaturalH, q.NaturalRatio
		p.IntrinsicW, p.IntrinsicH, p.Contain = q.IntrinsicW, q.IntrinsicH, q.Contain
		p.BorderSpacingX, p.BorderSpacingY = q.BorderSpacingX, q.BorderSpacingY
	}
	return &p
}

// wmRoot reports whether b's writing mode differs from that of the
// coordinates its box is laid out in: its contents are laid out in its
// own.
func (b *Box) wmRoot() bool { return b.Style.WritingMode != b.owm }

// orthogonal reports whether b is an orthogonal flow: its inline axis is
// the block axis of the coordinates its box is laid out in.
func (b *Box) orthogonal() bool { return b.Style.WritingMode.Vertical() != b.owm.Vertical() }

// wmState is what a box in a vertical writing mode keeps: its
// layout-space geometry (lg), an out-of-flow box's static position mapped
// from a vertical container's coordinates (static), an orthogonal flow's
// intrinsic contributions to its parent (ortho). It is replaced, never
// changed: a restyled copy of the tree shares it.
type wmState struct {
	lg     *logicalGeom
	static *staticPos
	ortho  *[2]float64
}

// setWM replaces b's writing-mode state by a copy changed by f.
func (b *Box) setWM(f func(*wmState)) {
	var s wmState
	if b.wm != nil {
		s = *b.wm
	}
	f(&s)
	b.wm = &s
}

// logicalGeom is the layout-space geometry of a box that toPhysical
// mapped to physical coordinates, which toLayout gives back.
type logicalGeom struct {
	x, y, w, h              float64
	margin, border, padding [4]float64
	lines                   []Line
	frags                   []Frag
}

// toLayout prepares b's subtree for a layout pass: each box gets the
// twin of its style for the writing mode its box is laid out in (owm),
// and the geometry toPhysical mapped back. Out-of-flow boxes are laid
// out against physical containing blocks: their own coordinates are
// physical.
func (lc *lctx) toLayout(b *Box, owm WritingMode) {
	if b.phys {
		g := b.wm.lg
		b.x, b.y, b.W, b.H = g.x, g.y, g.w, g.h
		b.Margin, b.Border, b.Padding = g.margin, g.border, g.padding
		b.Lines = append(b.Lines[:0], g.lines...)
		b.Frags = append(b.Frags[:0], g.frags...)
		b.phys = false
	}
	p := b.Style.physical()
	b.owm = owm
	b.Style = p.inWM(owm)
	wm := p.WritingMode
	if wm.Vertical() || owm.Vertical() {
		lc.t.vertical = true
	}
	for _, ch := range b.Children {
		cw := wm
		if ch.Style.isOutOfFlow() && ch.kind != kText {
			cw = HorizontalTB
			if ch.wm != nil && ch.wm.static != nil {
				ch.setWM(func(s *wmState) { s.static = nil }) // (toPhysical maps b's static positions)
			}
		}
		lc.toLayout(ch, cw)
	}
}

// staticPos returns an out-of-flow box's static position relative to its
// container, in physical coordinates.
func (b *Box) staticPos() staticPos {
	if b.wm != nil && b.wm.static != nil {
		return *b.wm.static
	}
	return b.static
}

// layoutOutOfFlow lays out an absolutely positioned box under c, in
// physical coordinates (placeAbs), its contents in theirs.
func (lc *lctx) layoutOutOfFlow(b *Box, c cons) {
	if !lc.t.vertical {
		lc.layout(b, c, nil, 0, 0)
		return
	}
	lc.toLayout(b, HorizontalTB)
	lc.layout(b, c, nil, 0, 0)
	lc.toPhysical(b, 0, 0)
}

// physRect maps a rectangle in the logical coordinates of writing mode
// wm, relative to a box whose physical border box is pw x ph, to physical
// coordinates relative to it.
func physRect(wm WritingMode, x, y, w, h, pw, ph float64) (float64, float64, float64, float64) {
	switch wm {
	case VerticalRL, SidewaysRL:
		return pw - y - h, x, h, w
	case VerticalLR:
		return y, x, h, w
	case SidewaysLR:
		return y, ph - x - w, h, w
	}
	return x, y, w, h
}

// physBlock maps a block-axis coordinate (a baseline) of writing mode wm
// in a box whose physical border box is pw wide to a physical one.
func physBlock(wm WritingMode, y, pw float64) float64 {
	if wm.FlowRL() {
		return pw - y
	}
	return y
}

// physSides maps the logical sides of wm to physical ones.
func physSides(wm WritingMode, v [4]float64) [4]float64 {
	sd := wm.sides()
	var out [4]float64
	for i := range 4 {
		out[sd[i]] = v[i]
	}
	return out
}

// logSides maps physical sides to the logical ones of wm.
func logSides(wm WritingMode, v [4]float64) [4]float64 {
	sd := wm.sides()
	var out [4]float64
	for i := range 4 {
		out[i] = v[sd[i]]
	}
	return out
}

// toPhysical maps the layout-space geometry of b's subtree to physical
// coordinates (b's own box too when it was laid out in vertical
// coordinates); pw x ph is the physical border box of the box b's
// position is relative to. Out-of-flow descendants are left to
// placeAbs, which lays them out.
func (lc *lctx) toPhysical(b *Box, pw, ph float64) {
	if b.phys {
		return
	}
	wm := b.Style.physical().WritingMode
	own := b.owm.Vertical() // (out-of-flow boxes are laid out in physical coordinates)
	if !own && !wm.Vertical() {
		// nothing of b's own is in vertical coordinates
		b.Style = b.Style.physical()
		for _, ch := range b.Children {
			if !ch.Style.isOutOfFlow() || ch.kind == kText {
				lc.toPhysical(ch, b.W, b.H)
			}
		}
		return
	}
	g := &logicalGeom{x: b.x, y: b.y, w: b.W, h: b.H, margin: b.Margin, border: b.Border, padding: b.Padding,
		lines: append([]Line(nil), b.Lines...), frags: append([]Frag(nil), b.Frags...)}
	b.setWM(func(s *wmState) { s.lg = g })
	b.phys = true
	if own {
		ow := b.owm
		if !b.IsInline() {
			b.x, b.y, b.W, b.H = physRect(ow, b.x, b.y, b.W, b.H, pw, ph)
		}
		b.Margin, b.Border, b.Padding = physSides(ow, b.Margin), physSides(ow, b.Border), physSides(ow, b.Padding)
		for i := range b.Frags {
			f := &b.Frags[i]
			f.rx, f.ry, f.W, f.H = physRect(ow, f.rx, f.ry, f.W, f.H, pw, ph)
			f.rb = physBlock(ow, f.rb, pw)
			f.Vertical = true
		}
	}
	b.Style = b.Style.physical()
	if wm.Vertical() && !b.IsInline() {
		for i := range b.Lines {
			ln := &b.Lines[i]
			ln.rx, ln.ry, ln.W, ln.H = physRect(wm, ln.rx, ln.ry, ln.W, ln.H, b.W, b.H)
			ln.rb = physBlock(wm, ln.rb, b.W)
		}
	}
	cw, ch := b.W, b.H
	if b.IsInline() {
		cw, ch = pw, ph // its children are relative to its container
	}
	for _, c := range b.Children {
		if c.Style.isOutOfFlow() && c.kind != kText {
			if wm.Vertical() && c.static.set {
				// its static position, in b's coordinates: the corner
				// of its margin box at its block and inline starts
				s := c.static
				x, y, w, h := physRect(wm, s.x, s.y, s.w, s.h, cw, ch)
				fx, fy := s.fy, s.fx
				switch wm {
				case VerticalRL, SidewaysRL:
					fx = 1 - s.fy
				case SidewaysLR:
					fy = 1 - s.fx
				}
				sp := &staticPos{x: x, y: y, w: w, h: h, fx: fx, fy: fy, set: true}
				c.setWM(func(s *wmState) { s.static = sp })
			}
			continue
		}
		lc.toPhysical(c, cw, ch)
	}
}

// layoutWMRoot lays out a box whose writing mode differs from that of
// the coordinates its box is laid out in, under c in those coordinates:
// its contents in its own (css-writing-modes-4 §3.3, §7).
func (lc *lctx) layoutWMRoot(b *Box, c cons) {
	outer := b.Style
	inner := outer.physical().inWM(b.Style.WritingMode)
	ow, iw := b.owm, inner.WritingMode
	ic := c
	ortho := b.orthogonal()
	if ortho {
		// the available inline space: the containing block's block size
		// when definite, else the initial containing block's size on
		// that axis (§7.3); the box's inline size is fit-content
		avail := c.cbH
		if c.availH > 0 {
			avail = c.availH
		}
		if avail < 0 {
			avail = lc.vh
			if !iw.Vertical() {
				avail = lc.vw
			}
		}
		// (percentages of its inline size resolve against the containing
		// block's block size: auto when that is indefinite)
		ic = cons{cbW: c.cbH, cbH: c.cbW, w: c.h, h: c.w, shrink: c.h < 0, availW: avail}
		if ic.cbW < 0 {
			ic.cbW = -1
		}
		if !ic.shrink {
			ic.availW = 0
		}
	}
	b.Style, b.inner = inner, true
	b.edges(c.cbW) // percentages of the containing block's inline size
	lc.dispatch(b, ic, nil, 0, 0)
	b.Style, b.inner = outer, false
	// the box's own geometry in the outer coordinates
	sw, sh := b.W, b.H
	if ortho {
		b.W, b.H = sh, sw
	}
	b.Margin = logSides(ow, physSides(iw, b.Margin))
	b.Border = logSides(ow, physSides(iw, b.Border))
	b.Padding = logSides(ow, physSides(iw, b.Padding))
	switch {
	case ortho:
		// an orthogonal box has no baseline in its parent's lines: one is
		// synthesized from its border box (css-align-3 §9.1)
		b.hasBaseline, b.hasFirstBL = false, false
	case ow.FlowRL() != iw.FlowRL():
		// blocks flow the other way: its baselines from the other edge
		b.baseline, b.firstBL = b.H-b.baseline, b.H-b.firstBL
	}
	if ortho && !c.shrink && !b.inlineLevel && c.cbW >= 0 && b.Parent != nil &&
		(b.Parent.kind == kBlock || b.Parent.kind == kCell) && b.inFlow() {
		// auto margins in the containing block's inline axis
		// (CSS 2.1 §10.3.3), which are the box's block-axis ones
		ml, mr := outer.Margin[Left].IsAuto(), outer.Margin[Right].IsAuto()
		free := c.cbW - b.W - b.mH()
		switch {
		case ml && mr:
			if free > 0 {
				b.Margin[Left] += free / 2
				b.Margin[Right] += free / 2
			}
		case ml:
			b.Margin[Left] += free
		case mr:
			b.Margin[Right] += free
		}
	}
}

// intrinsicWMRoot returns the min- and max-content contributions of a
// box laid out in another writing mode than its parent's, in the
// parent's inline axis: an orthogonal flow's is its block size laid out
// in the available inline space of §7.3 (the initial containing
// block's); a parallel one's its own.
func (lc *lctx) intrinsicWMRoot(b *Box) (float64, float64) {
	if !b.orthogonal() {
		outer := b.Style
		b.Style, b.inner = outer.physical().inWM(b.Style.WritingMode), true
		mn, mx := lc.computeIntrinsic(b)
		b.Style, b.inner = outer, false
		return mn, mx
	}
	r := lc.measure(b, cons{cbW: -1, cbH: -1, w: -1, h: -1})
	return r.w, r.w
}
