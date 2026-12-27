package layout

import (
	"math"
	"sort"

	"github.com/adrianliechti/scout/html"
)

// Anchor positioning (css-anchor-position-1, as Chrome ships it): an
// absolutely or fixed positioned box placed against other boxes, its
// anchors. Its insets, sizes and margins may use anchor() and
// anchor-size(), position-area places it in a region of the grid its
// default anchor makes of its containing block, anchor-center centers it
// on that anchor, and position-try-fallbacks gives other styles to try
// when it overflows its inset-modified containing block. Anchors are
// found by anchor-name among the boxes laid out before the box (§2.1),
// limited by anchor-scope; position-anchor: auto names the implicit
// anchor (a popover's invoker, through Anchorer).
//
// As in Chrome, anchor() resolves against the anchors' positions with the
// scroll containers between them and the box's containing block at their
// initial scroll position, and the box then moves with its default
// anchor's scrolling (the spec's "taking scroll into account"); with a
// default anchor, its containing block is the scrollable containing block
// (the containing block's scrollable overflow area).

// Anchorer lets a Styler supply an element's implicit anchor element: the
// invoker of a popover, which position-anchor: auto (and normal, with
// position-area or anchor-center) names.
type Anchorer interface {
	ImplicitAnchor(n *html.Node) *html.Node
}

// anchorIndex has the boxes with an anchor-name, in tree order.
type anchorIndex struct {
	byName map[string][]*Box
	order  map[*Box]int
}

// anchorIdx returns the index of the anchors of the current layout.
func (lc *lctx) anchorIdx() *anchorIndex {
	if lc.anchors != nil {
		return lc.anchors
	}
	ai := &anchorIndex{byName: map[string][]*Box{}, order: map[*Box]int{}}
	n := 0
	lc.t.Root.Walk(func(b *Box) bool {
		ai.order[b] = n
		n++
		if b.kind != kText && b.cont == nil && b.Style != nil {
			for _, name := range b.Style.AnchorNames {
				ai.byName[name] = append(ai.byName[name], b)
			}
		}
		return true
	})
	lc.anchors = ai
	return ai
}

// anchored reports whether a positioned box's placement involves anchors.
func (s *Style) anchored() bool {
	if s.PositionArea != nil || len(s.PositionTry) > 0 || s.JustifySelf == AlignAnchorCenter || s.AlignSelf == AlignAnchorCenter {
		return true
	}
	if s.PositionAnchor != "" && s.PositionAnchor != "none" {
		return true
	}
	for _, l := range [...]*Length{&s.Inset[0], &s.Inset[1], &s.Inset[2], &s.Inset[3], &s.Margin[0], &s.Margin[1], &s.Margin[2],
		&s.Margin[3], &s.Width, &s.Height, &s.MinWidth, &s.MinHeight, &s.MaxWidth, &s.MaxHeight} {
		if l.Anchor != nil {
			return true
		}
	}
	return false
}

// cbBoxOf returns the box whose padding box is the containing block of
// an absolutely or fixed positioned box, nil for the initial containing
// block (or the viewport).
func cbBoxOf(b *Box) *Box {
	if b.top {
		return nil
	}
	fixed := b.Style.Position == PositionFixed
	for p := b.Parent; p != nil; p = p.Parent {
		if fixed && p.containsFixed() || !fixed && p.containsAbs() {
			return p
		}
	}
	return nil
}

// within reports whether b is a descendant of a (or a itself).
func within(b, a *Box) bool {
	for ; b != nil; b = b.Parent {
		if b == a {
			return true
		}
	}
	return false
}

// acceptable reports whether el may be q's anchor (§2.1 "acceptable
// anchor element"): q's containing block holds it, it is laid out before
// q (an absolutely positioned box with q's containing block, or the
// outermost such box el is in, precedes q in tree order), it is not in
// q's subtree, not in the skipped contents of a box, and an anchor-scope
// that limits its name to a subtree has q in it.
func (lc *lctx) acceptable(el, q, qcb *Box, name string) bool {
	if el == q || within(el, q) {
		return false
	}
	if qcb != nil && (el == qcb || !within(el, qcb)) {
		return false
	}
	ai := lc.anchorIdx()
	c := el
	for {
		var p *Box
		if c.isOutOfFlow() {
			p = cbBoxOf(c)
		} else {
			p = c.Parent
		}
		if p == qcb || p == nil {
			break
		}
		c = p
	}
	if c.isOutOfFlow() && ai.order[c] > ai.order[q] {
		return false
	}
	for p := el.Parent; p != nil; p = p.Parent {
		if p.skipsContents() {
			return false
		}
	}
	if name != "" {
		// a lookup from inside a scope of the name sees its subtree only
		for s := q.Parent; s != nil; s = s.Parent {
			if s.kind != kText && s.Style != nil && (s.Style.AnchorScopeAll || containsName(s.Style.AnchorScope, name)) {
				if !within(el, s) {
					return false
				}
				break
			}
		}
		for s := el; s != nil; s = s.Parent {
			if s.kind == kText || s.Style == nil {
				continue
			}
			if s.Style.AnchorScopeAll || containsName(s.Style.AnchorScope, name) {
				if !within(q, s) {
					return false
				}
			}
		}
	}
	return true
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// findAnchor returns the anchor q names: the last acceptable box in tree
// order with the name.
func (lc *lctx) findAnchor(name string, q, qcb *Box) *Box {
	cands := lc.anchorIdx().byName[name]
	for i := len(cands) - 1; i >= 0; i-- {
		if lc.acceptable(cands[i], q, qcb, name) {
			return cands[i]
		}
	}
	return nil
}

// implicitAnchor returns q's implicit anchor box, nil if none.
func (lc *lctx) implicitAnchor(q, qcb *Box) *Box {
	if lc.anchorer == nil || q.Node == nil || q.Pseudo != "" {
		return nil
	}
	n := lc.anchorer.ImplicitAnchor(q.Node)
	if n == nil {
		return nil
	}
	a := lc.t.Box(n)
	if a == nil || !lc.acceptable(a, q, qcb, "") {
		return nil
	}
	return a
}

// defaultAnchors returns q's default anchor box for anchor() and
// anchor-size() without a name (fn), and the one position-area,
// anchor-center, position-visibility and the scroll adjustment use
// (area): Chrome's position-anchor: normal names the implicit anchor
// for those only, when the box has a position-area.
func (lc *lctx) defaultAnchors(q, qcb *Box, cands []*Style) (fn, area *Box) {
	st := q.Style
	switch st.PositionAnchor {
	case "none":
		return nil, nil
	case "auto":
		a := lc.implicitAnchor(q, qcb)
		return a, a
	case "":
		for _, c := range cands {
			if c.PositionArea != nil {
				return nil, lc.implicitAnchor(q, qcb)
			}
		}
		return nil, nil
	}
	a := lc.findAnchor(st.PositionAnchor, q, qcb)
	return a, a
}

// anchorRect returns anchor a's border box, with the scroll containers
// between it and q's containing block (qcb) at their initial scroll
// position, and the scroll offset that adds up to: in document
// coordinates, or the viewport's for a fixed containing block (qFixed).
func (lc *lctx) anchorRect(a, qcb *Box, qFixed bool) (Rect, float64, float64) {
	r := a.BorderBox()
	var dx, dy float64
	c := a
	for {
		var p *Box
		if c.isOutOfFlow() {
			p = cbBoxOf(c)
		} else {
			p = c.Parent
		}
		if p == nil || p == qcb {
			break
		}
		if !p.IsInline() && p.IsScrollContainer() {
			dx, dy = dx+p.scrollX, dy+p.scrollY
		}
		c = p
	}
	switch {
	case qFixed && !a.fixed:
		// the viewport scrolls between the anchor and the viewport
		dx, dy = dx+lc.sx, dy+lc.sy
		lc.sticky = true
		r = r.Translate(-lc.sx, -lc.sy)
	case !qFixed && a.fixed:
		r = r.Translate(lc.sx, lc.sy)
		lc.sticky = true
	}
	return r.Translate(dx, dy), dx, dy
}

// anchorClipped reports whether anchor a is out of sight: invisible, or
// clipped away by the boxes between it and q's containing block that
// clip their overflow (position-visibility: anchors-visible).
func anchorClipped(a, qcb *Box) bool {
	if a.Style.Visibility != Visible {
		return true
	}
	r := a.BorderBox()
	c := a
	for {
		var p *Box
		if c.isOutOfFlow() {
			p = cbBoxOf(c)
		} else {
			p = c.Parent
		}
		if p == nil || p == qcb {
			return false
		}
		if cx, cy := p.Style.clipsAxes(); (cx || cy) && !p.IsInline() {
			pb := p.clipArea()
			if cx && (r.Right() <= pb.X || r.X >= pb.Right()) || cy && (r.Bottom() <= pb.Y || r.Y >= pb.Bottom()) {
				return true
			}
		}
		c = p
	}
}

// anchorEnv is what resolving the anchor functions of a box's styles
// reads.
type anchorEnv struct {
	lc     *lctx
	q, qcb *Box
	qFixed bool
	def    *Box // the default anchor of anchor() and anchor-size()
	cb     Rect // the containing block the insets are relative to
	rtl    bool // the containing block's inline direction is right to left
	wm     WritingMode
}

// farStart reports whether the start of a physical axis (vertical: the y
// axis) is at its far end, the right or the bottom, in a writing mode
// and direction: the logical keywords' sides (css-anchor-position-1 §2.1).
func farStart(vertical bool, wm WritingMode, rtl bool) bool {
	if vertical {
		return wm.Vertical() && rtl != (wm == SidewaysLR)
	}
	if wm.Vertical() {
		return wm.FlowRL()
	}
	return rtl
}

// prop names what a length with anchor functions is the value of.
const (
	propTop = iota
	propRight
	propBottom
	propLeft
	propWidth  // width, min-width, max-width, margin-left, margin-right
	propHeight // height, min-height, max-height, margin-top, margin-bottom
)

// value answers fn in the value of prop.
func (e *anchorEnv) value(prop int, fn AnchorFn) (float64, bool) {
	a := e.def
	if fn.Name != "" {
		a = e.lc.findAnchor(fn.Name, e.q, e.qcb)
	}
	if a == nil {
		return 0, false
	}
	r, _, _ := e.lc.anchorRect(a, e.qcb, e.qFixed)
	vertical := prop == propTop || prop == propBottom || prop == propHeight
	if fn.Size {
		switch fn.Side {
		case SizeWidth, SizeInline, SizeSelfInline:
			return r.W, true
		case SizeHeight, SizeBlock, SizeSelfBlock:
			return r.H, true
		}
		if vertical {
			return r.H, true
		}
		return r.W, true
	}
	if prop >= propWidth {
		return 0, false // anchor() is only valid in an inset
	}
	lo, hi := r.X, r.Right()
	if vertical {
		lo, hi = r.Y, r.Bottom()
	}
	rtl := farStart(vertical, e.wm, e.rtl)
	selfRTL := farStart(vertical, e.q.Style.WritingMode, e.q.Style.RTL)
	var pos float64
	switch fn.Side {
	case AnchorTop, AnchorBottom:
		if !vertical {
			return 0, false
		}
		pos = lo
		if fn.Side == AnchorBottom {
			pos = hi
		}
	case AnchorLeft, AnchorRight:
		if vertical {
			return 0, false
		}
		pos = lo
		if fn.Side == AnchorRight {
			pos = hi
		}
	case AnchorStart, AnchorEnd:
		pos = lo
		if (fn.Side == AnchorEnd) != rtl {
			pos = hi
		}
	case AnchorSelfStart, AnchorSelfEnd:
		pos = lo
		if (fn.Side == AnchorSelfEnd) != selfRTL {
			pos = hi
		}
	case AnchorCenter:
		pos = (lo + hi) / 2
	case AnchorInside, AnchorOutside:
		pos = lo
		if (prop == propBottom || prop == propRight) == (fn.Side == AnchorInside) {
			pos = hi
		}
	case AnchorPct:
		pos = lo + fn.Pct/100*(hi-lo)
		if rtl {
			pos = hi - fn.Pct/100*(hi-lo)
		}
	default:
		return 0, false
	}
	switch prop {
	case propTop:
		return pos - e.cb.Y, true
	case propBottom:
		return e.cb.Bottom() - pos, true
	case propLeft:
		return pos - e.cb.X, true
	}
	return e.cb.Right() - pos, true
}

// resolve returns l with its anchor functions resolved for prop: a
// length, or auto (zero for a margin) where one has no anchor and no
// fallback.
func (e *anchorEnv) resolve(l Length, prop int, base float64, margin bool) Length {
	if l.Anchor == nil {
		return l
	}
	v, ok := l.Anchor.Eval(math.Max(0, base), func(fn AnchorFn) (float64, bool) { return e.value(prop, fn) })
	if !ok {
		if margin {
			return Px(0)
		}
		return Auto
	}
	return Px(v)
}

// usedStyle returns st with its anchor functions resolved; base is the
// containing block (or the position-area) the percentages resolve
// against.
func (e *anchorEnv) usedStyle(st *Style, base Rect) *Style {
	u := *st
	for i, p := range [4]int{propTop, propRight, propBottom, propLeft} {
		b := base.H
		if i == Left || i == Right {
			b = base.W
		}
		u.Inset[i] = e.resolve(st.Inset[i], p, b, false)
		mp := propHeight
		if i == Left || i == Right {
			mp = propWidth
		}
		u.Margin[i] = e.resolve(st.Margin[i], mp, base.W, true)
	}
	u.Width = e.resolve(st.Width, propWidth, base.W, false)
	u.MinWidth = e.resolve(st.MinWidth, propWidth, base.W, false)
	u.MaxWidth = e.resolve(st.MaxWidth, propWidth, base.W, false)
	u.Height = e.resolve(st.Height, propHeight, base.H, false)
	u.MinHeight = e.resolve(st.MinHeight, propHeight, base.H, false)
	u.MaxHeight = e.resolve(st.MaxHeight, propHeight, base.H, false)
	if u.MaxWidth.IsAuto() && st.MaxWidth.Anchor != nil {
		u.MaxWidth = None
	}
	if u.MaxHeight.IsAuto() && st.MaxHeight.Anchor != nil {
		u.MaxHeight = None
	}
	return &u
}

// tryCandidates returns a box's position options: its own style, then
// those of position-try-fallbacks in order (§5.1), each the style of its
// @position-try rule or a position-area, with its try tactics applied.
func tryCandidates(base *Style) []*Style {
	out := []*Style{base}
	for _, o := range base.PositionTry {
		st := base
		if o.Style != nil {
			st = o.Style
		}
		if o.Area != nil {
			cp := *st
			cp.PositionArea = o.Area
			st = &cp
		}
		for _, t := range o.Tactics {
			st = flipStyle(st, t)
		}
		out = append(out, st)
	}
	return out
}

// flipStyle applies a try tactic (§5.1.1): flip-block swaps the
// block-axis insets, margins, alignment and position-area tracks with
// their opposites, flip-inline the inline-axis ones, flip-start the two
// axes; the anchor() and anchor-size() functions in what moves flip
// with them.
func flipStyle(st *Style, t TryTactic) *Style {
	u := *st
	switch t {
	case FlipBlock:
		m := func(fn AnchorFn) AnchorFn { return flipFn(fn, AnchorTop, AnchorBottom) }
		u.Inset[Top], u.Inset[Bottom] = mapAnchor(st.Inset[Bottom], m), mapAnchor(st.Inset[Top], m)
		u.Margin[Top], u.Margin[Bottom] = st.Margin[Bottom], st.Margin[Top]
		u.AlignSelf = flipAlign(st.AlignSelf)
		if a := st.PositionArea; a != nil {
			u.PositionArea = &PositionArea{X: a.X, Y: [2]int8{2 - a.Y[1], 2 - a.Y[0]}}
		}
	case FlipInline:
		m := func(fn AnchorFn) AnchorFn { return flipFn(fn, AnchorLeft, AnchorRight) }
		u.Inset[Left], u.Inset[Right] = mapAnchor(st.Inset[Right], m), mapAnchor(st.Inset[Left], m)
		u.Margin[Left], u.Margin[Right] = st.Margin[Right], st.Margin[Left]
		u.JustifySelf = flipAlign(st.JustifySelf)
		if a := st.PositionArea; a != nil {
			u.PositionArea = &PositionArea{X: [2]int8{2 - a.X[1], 2 - a.X[0]}, Y: a.Y}
		}
	case FlipStart:
		m := transposeFn
		for _, p := range [][2]int{{Top, Left}, {Bottom, Right}} {
			u.Inset[p[0]], u.Inset[p[1]] = mapAnchor(st.Inset[p[1]], m), mapAnchor(st.Inset[p[0]], m)
			u.Margin[p[0]], u.Margin[p[1]] = mapAnchor(st.Margin[p[1]], m), mapAnchor(st.Margin[p[0]], m)
		}
		u.Width, u.Height = mapAnchor(st.Height, m), mapAnchor(st.Width, m)
		u.MinWidth, u.MinHeight = mapAnchor(st.MinHeight, m), mapAnchor(st.MinWidth, m)
		u.MaxWidth, u.MaxHeight = mapAnchor(st.MaxHeight, m), mapAnchor(st.MaxWidth, m)
		u.AlignSelf, u.JustifySelf = st.JustifySelf, st.AlignSelf
		if a := st.PositionArea; a != nil {
			u.PositionArea = &PositionArea{X: a.Y, Y: a.X}
		}
	}
	return &u
}

// flipFn flips an anchor() function's side along an axis whose sides are
// lo and hi: the sides swap, so do start and end, and a percentage
// counts from the other side.
func flipFn(fn AnchorFn, lo, hi AnchorSide) AnchorFn {
	if fn.Size {
		return fn
	}
	switch fn.Side {
	case lo:
		fn.Side = hi
	case hi:
		fn.Side = lo
	case AnchorStart:
		fn.Side = AnchorEnd
	case AnchorEnd:
		fn.Side = AnchorStart
	case AnchorSelfStart:
		fn.Side = AnchorSelfEnd
	case AnchorSelfEnd:
		fn.Side = AnchorSelfStart
	case AnchorPct:
		fn.Pct = 100 - fn.Pct
	}
	return fn
}

// transposeFn maps an anchor function to the other axis (flip-start).
func transposeFn(fn AnchorFn) AnchorFn {
	sw := map[AnchorSide]AnchorSide{AnchorTop: AnchorLeft, AnchorLeft: AnchorTop, AnchorBottom: AnchorRight, AnchorRight: AnchorBottom,
		SizeWidth: SizeHeight, SizeHeight: SizeWidth, SizeBlock: SizeInline, SizeInline: SizeBlock,
		SizeSelfBlock: SizeSelfInline, SizeSelfInline: SizeSelfBlock}
	if s, ok := sw[fn.Side]; ok {
		fn.Side = s
	}
	return fn
}

// mapAnchor returns l with its anchor functions mapped by m.
func mapAnchor(l Length, m func(AnchorFn) AnchorFn) Length {
	if l.Anchor == nil {
		return l
	}
	old := l.Anchor
	l.Anchor = &AnchorExpr{Text: old.Text + "~", Eval: func(base float64, res func(AnchorFn) (float64, bool)) (float64, bool) {
		if res == nil {
			return old.Eval(base, nil)
		}
		return old.Eval(base, func(fn AnchorFn) (float64, bool) { return res(m(fn)) })
	}}
	return l
}

func flipAlign(a Align) Align {
	switch a {
	case AlignStart:
		return AlignEnd
	case AlignEnd:
		return AlignStart
	case AlignSelfStart:
		return AlignSelfEnd
	case AlignSelfEnd:
		return AlignSelfStart
	case AlignLeft:
		return AlignRight
	case AlignRight:
		return AlignLeft
	}
	return a
}

// axisPlan is how an anchor-positioned box is placed on one axis.
type axisPlan struct {
	// lo, hi are the inset-modified containing block's edges (§4 of
	// css-position-3); with a single auto inset, the containing block's
	// edge on that side
	lo, hi   float64
	okLo     bool // the inset on the start side is not auto
	okHi     bool
	align    Align   // the box's self-alignment: start, end, center, anchor-center, stretch or normal
	anchorC  float64 // the default anchor's center (anchor-center)
	cbLo     float64 // the original containing block's edges
	cbHi     float64
	autoMarg bool // both margins auto: they center the box
}

// avail is the room for the box's margin box.
func (a *axisPlan) avail() float64 {
	if a.align == AlignAnchorCenter {
		return math.Max(0, 2*math.Min(a.anchorC-a.lo, a.hi-a.anchorC))
	}
	return math.Max(0, a.hi-a.lo)
}

// stretches reports whether an auto size fills the inset-modified
// containing block.
func (a *axisPlan) stretches() bool {
	return a.okLo && a.okHi && (a.align == AlignNormal || a.align == AlignStretch)
}

// place returns the position of a box of size w with margins m0, m1
// (static: its static position, when both insets are auto).
func (a *axisPlan) place(w, m0, m1, static float64) float64 {
	switch {
	case a.okLo && a.okHi:
		free := a.hi - a.lo - w - m0 - m1
		var x float64
		switch {
		case a.autoMarg:
			x = a.lo + m0 + math.Max(0, free)/2
		case a.align == AlignAnchorCenter:
			x = a.anchorC - (w+m0+m1)/2 + m0
		case a.align == AlignEnd:
			x = a.hi - m1 - w
		case a.align == AlignCenter:
			x = a.lo + m0 + free/2
		default:
			x = a.lo + m0
		}
		if free < 0 && a.hi >= a.lo && a.align != AlignAnchorCenter && w+m0+m1 <= a.cbHi-a.cbLo {
			// it overflows its inset-modified containing block: it stays
			// in its (original) containing block, which it fits in
			// (css-position-3 §4.4, as Chrome)
			if x+w+m1 > a.cbHi {
				x = a.cbHi - m1 - w
			}
			if x-m0 < a.cbLo {
				x = a.cbLo + m0
			}
		}
		return x
	case a.okLo:
		return a.lo + m0
	case a.okHi:
		return a.hi - m1 - w
	case a.align == AlignAnchorCenter:
		return a.anchorC - (w+m0+m1)/2 + m0
	}
	return static
}

// fits reports whether a margin box from x0 to x1 stays in the inset-
// modified containing block.
func (a *axisPlan) fits(x0, x1 float64) bool {
	lo, hi := a.lo, a.hi
	return x0 >= lo-0.01 && x1 <= hi+0.01
}

// areaAlign returns the self-alignment normal takes in a position-area
// that spans tracks t (§4.1): toward the anchor, centered in the center
// track, anchor-center across the three.
func areaAlign(t [2]int8) Align {
	switch {
	case t[0] == 0 && t[1] == 2:
		return AlignAnchorCenter
	case t[0] == 1 && t[1] == 1:
		return AlignCenter
	case t[1] == 2 || t[0] == 2:
		return AlignStart
	}
	return AlignEnd
}

// planAxis plans one axis of an anchor-positioned box with used style
// us: base is the containing block's (or the position-area's) extent on
// it, cb the containing block's.
func planAxis(us *Style, x bool, base0, base1, cb0, cb1, or0, or1 float64, area *[2]int8, anchor Rect, hasAnchor, rtl bool) axisPlan {
	lo, hi := Top, Bottom
	a := us.AlignSelf
	safe := us.AlignSelfSafe
	if x {
		lo, hi = Left, Right
		a = us.JustifySelf
		safe = us.JustifySelfSafe
	}
	p := axisPlan{lo: base0, hi: base1, cbLo: or0, cbHi: or1}
	size := math.Max(0, base1-base0)
	l, okL := us.Inset[lo].Resolve(size)
	r, okR := us.Inset[hi].Resolve(size)
	if area != nil {
		// position-area: auto insets are 0 (§3.1)
		if !okL {
			l, okL = 0, true
		}
		if !okR {
			r, okR = 0, true
		}
	}
	if okL {
		p.lo = base0 + l
	}
	if okR {
		p.hi = base1 - r
	}
	p.okLo, p.okHi = okL, okR
	if !okL && !okR && area == nil {
		// with both insets auto, the inset-modified containing block is
		// the containing block
		p.lo, p.hi = cb0, cb1
	}
	if x {
		p.anchorC = anchor.X + anchor.W/2
	} else {
		p.anchorC = anchor.Y + anchor.H/2
	}
	switch a {
	case AlignAuto, AlignNormal:
		a = AlignNormal
		if area != nil {
			a = areaAlign(*area)
		}
	case AlignSelfStart, AlignSelfEnd:
		end := (a == AlignSelfEnd) != (x && us.RTL)
		a = AlignStart
		if end {
			a = AlignEnd
		}
	case AlignLeft:
		a = AlignStart
		if x && rtl {
			a = AlignEnd
		}
	case AlignRight:
		a = AlignEnd
		if x && rtl {
			a = AlignStart
		}
	case AlignStart, AlignEnd, AlignCenter, AlignStretch, AlignAnchorCenter:
		if x && rtl && (a == AlignStart || a == AlignEnd) {
			a = flipAlign(a)
		}
	default:
		a = AlignStart
	}
	if a == AlignAnchorCenter && !hasAnchor {
		a = AlignCenter
	}
	p.align = a
	_ = safe
	p.autoMarg = area == nil && okL && okR && us.Margin[lo].IsAuto() && us.Margin[hi].IsAuto() && a == AlignNormal
	return p
}

// areaRect returns the region of a position-area: the tracks the
// default anchor's edges make of the containing block. A track beyond
// the containing block's edge (the anchor is outside it) has a negative
// size: its start edge stays where it is, which planAxis reads.
func areaRect(pa *PositionArea, cb, anchor Rect) (Rect, [2]float64) {
	xs := [4]float64{cb.X, anchor.X, anchor.Right(), cb.Right()}
	ys := [4]float64{cb.Y, anchor.Y, anchor.Bottom(), cb.Bottom()}
	x0, x1 := xs[pa.X[0]], xs[pa.X[1]+1]
	y0, y1 := ys[pa.Y[0]], ys[pa.Y[1]+1]
	return Rect{x0, y0, math.Max(0, x1-x0), math.Max(0, y1-y0)}, [2]float64{x1, y1}
}

// anchorTry is the outcome of laying a box out with one of its position
// options.
type anchorTry struct {
	us     *Style
	x, y   float64 // border box position
	px, py axisPlan
	fits   bool
	ins    [4]float64
}

// placeAnchored lays out and places an absolutely positioned box that
// uses anchors (placeAbs): cr is its containing block (cbFixed: the
// viewport, in its coordinates), cbBox the box of it (nil: the initial
// containing block or the viewport), (sx, sy) its static position. It
// returns its border box position, in the coordinates of cr.
func (lc *lctx) placeAnchored(b *Box, cr Rect, cbFixed bool, cbBox *Box, sx, sy float64) (float64, float64) {
	orig := b.Style
	defer func() { b.Style = orig }()
	cands := tryCandidates(orig)
	defFn, defArea := lc.defaultAnchors(b, cbBox, cands)
	cb := cr
	var anchor Rect
	var compX, compY float64
	if defArea != nil {
		cb = lc.scrollableCB(cr, cbBox, cbFixed)
		anchor, compX, compY = lc.anchorRect(defArea, cbBox, cbFixed)
	}
	rtl, wm := false, HorizontalTB
	if cbBox != nil {
		rtl, wm = cbBox.Style.RTL, cbBox.Style.WritingMode
	} else if lc.t.Root != nil {
		rtl, wm = lc.t.Root.Style.RTL, lc.t.Root.Style.WritingMode
	}
	env := &anchorEnv{lc: lc, q: b, qcb: cbBox, qFixed: cbFixed, def: defFn, cb: cb, rtl: rtl, wm: wm}
	// the options' inset-modified containing blocks, for
	// position-try-order
	type cand struct {
		i      int
		us     *Style
		base   Rect
		x1, y1 float64 // base's end edges (before its start ones, in an area past the anchor)
		w, h   float64
	}
	cs := make([]cand, len(cands))
	for i, st := range cands {
		base := cb
		ends := [2]float64{cb.Right(), cb.Bottom()}
		if st.PositionArea != nil && defArea != nil {
			base, ends = areaRect(st.PositionArea, cb, anchor)
		}
		e := *env
		e.cb = base
		us := e.usedStyle(st, base)
		if defArea == nil {
			us.PositionArea = nil
		}
		var ar *PositionArea
		if us.PositionArea != nil {
			ar = us.PositionArea
			// auto margins are 0 in a position-area (Chrome)
			for k := range us.Margin {
				if us.Margin[k].IsAuto() {
					us.Margin[k] = Px(0)
				}
			}
		}
		var tx, ty *[2]int8
		if ar != nil {
			tx, ty = &ar.X, &ar.Y
		}
		px := planAxis(us, true, base.X, ends[0], cb.X, cb.Right(), cr.X, cr.Right(), tx, anchor, defArea != nil, farStart(false, wm, rtl))
		py := planAxis(us, false, base.Y, ends[1], cb.Y, cb.Bottom(), cr.Y, cr.Bottom(), ty, anchor, defArea != nil, farStart(true, wm, rtl))
		cs[i] = cand{i: i, us: us, base: base, x1: ends[0], y1: ends[1], w: px.hi - px.lo, h: py.hi - py.lo}
	}
	order := make([]cand, len(cs))
	copy(order, cs)
	switch orig.TryOrder {
	case TryMostWidth:
		sort.SliceStable(order, func(i, j int) bool { return order[i].w > order[j].w })
	case TryMostHeight:
		sort.SliceStable(order, func(i, j int) bool { return order[i].h > order[j].h })
	}
	try := func(c cand) anchorTry {
		us := c.us
		b.Style = us
		b.altered() // its style is another: lay it out again
		base := c.base
		var tx, ty *[2]int8
		if us.PositionArea != nil {
			tx, ty = &us.PositionArea.X, &us.PositionArea.Y
		}
		px := planAxis(us, true, base.X, c.x1, cb.X, cb.Right(), cr.X, cr.Right(), tx, anchor, defArea != nil, farStart(false, wm, rtl))
		py := planAxis(us, false, base.Y, c.y1, cb.Y, cb.Bottom(), cr.Y, cr.Bottom(), ty, anchor, defArea != nil, farStart(true, wm, rtl))
		b.edges(base.W)
		cons := cons{cbW: base.W, cbH: base.H, w: -1, h: -1, shrink: true}
		cons.availW = math.Max(0, px.avail()-b.mH()) + b.mH()
		_, wSpec := b.specW(base.W)
		if !wSpec && px.stretches() && b.kind != kReplaced && b.kind != kTable && us.Width.Kind == LengthAuto {
			cons.w = b.clampW(math.Max(0, px.hi-px.lo-b.mH()), base.W)
		}
		_, hSpec := b.specH(base.H)
		if !hSpec && py.stretches() && b.kind != kReplaced && b.kind != kTable && us.Height.IsAuto() {
			cons.h = b.clampH(math.Max(0, py.hi-py.lo-b.mV()), base.H)
		}
		lc.layoutOutOfFlow(b, cons)
		sp := b.staticPos()
		x := px.place(b.W, b.Margin[Left], b.Margin[Right], sx+sp.fx*(sp.w-b.W-b.mH())+b.Margin[Left])
		y := py.place(b.H, b.Margin[Top], b.Margin[Bottom], sy+sp.fy*(sp.h-b.H-b.mV())+b.Margin[Top])
		if px.autoMarg && px.okLo && px.okHi {
			if free := px.hi - px.lo - b.W; free > 0 {
				b.Margin[Left], b.Margin[Right] = free/2, free/2
			}
		}
		if py.autoMarg && py.okLo && py.okHi {
			if free := py.hi - py.lo - b.H; free > 0 {
				b.Margin[Top], b.Margin[Bottom] = free/2, free/2
			}
		}
		t := anchorTry{us: us, x: x, y: y, px: px, py: py}
		t.fits = px.fits(x-b.Margin[Left], x+b.W+b.Margin[Right]) && py.fits(y-b.Margin[Top], y+b.H+b.Margin[Bottom])
		if us.PositionArea != nil {
			// the used insets of a box in a position-area: its own, auto
			// being 0 (as Chrome reports them)
			for k, side := range [4]int{Top, Right, Bottom, Left} {
				bs := base.H
				if side == Left || side == Right {
					bs = base.W
				}
				t.ins[k] = us.Inset[side].Or(bs, 0)
			}
		} else {
			t.ins = [4]float64{
				Top:    y - b.Margin[Top] - cb.Y,
				Right:  cb.Right() - (x + b.W + b.Margin[Right]),
				Bottom: cb.Bottom() - (y + b.H + b.Margin[Bottom]),
				Left:   x - b.Margin[Left] - cb.X,
			}
		}
		return t
	}
	chosen := -1
	var last anchorTry
	lastIdx := -1
	for _, c := range order {
		last, lastIdx = try(c), c.i
		if last.fits {
			chosen = c.i
			break
		}
	}
	fits := chosen >= 0
	if !fits {
		// none fits: the last option that did, or the box's own style
		chosen = 0
		if b.lastTry > 0 && int(b.lastTry) < len(cs) {
			chosen = int(b.lastTry)
		}
	} else {
		b.lastTry = int32(chosen)
	}
	if lastIdx != chosen {
		last = try(cs[chosen])
	}
	b.tryIdx = int32(chosen)
	b.insets = last.ins
	b.hasInsets = true
	// position-visibility (§5.3): hidden when its default anchor is out
	// of sight, or it overflows with every option
	vis := orig.PositionVisibility
	b.anchorHidden = vis&VisAnchorVisible != 0 && defArea != nil && anchorClipped(defArea, cbBox) ||
		vis&VisNoOverflow != 0 && !fits
	// it moves with its default anchor's scrolling
	return last.x - compX, last.y - compY
}

// scrollableCB returns the scrollable containing block of a box with a
// default anchor: its containing block grown to the scrollable overflow
// of the box that makes it (the document's for the initial containing
// block; a fixed box's is the viewport, at its scroll position).
func (lc *lctx) scrollableCB(cr Rect, cbBox *Box, cbFixed bool) Rect {
	if cbFixed {
		return cr
	}
	if cbBox == nil {
		if lc.docW < 0 {
			lc.docW, lc.docH = lc.extent(lc.t.Root)
			if r := lc.t.Root; r != nil {
				lc.docH = math.Max(lc.docH, r.MarginBox().Bottom())
			}
		}
		return Rect{cr.X, cr.Y, math.Max(cr.W, lc.docW-cr.X), math.Max(cr.H, lc.docH-cr.Y)}
	}
	if !cbBox.IsScrollContainer() {
		return cr
	}
	var w, h float64
	for _, ch := range cbBox.Children {
		x1, y1 := lc.extent(ch)
		if !ch.isOutOfFlow() {
			y1 += ch.Margin[Bottom]
		}
		w, h = math.Max(w, x1), math.Max(h, y1)
	}
	h += cbBox.Padding[Bottom]
	return Rect{cr.X, cr.Y, math.Max(cr.W, w-cr.X), math.Max(cr.H, h-cr.Y)}
}

// extent returns the right and bottom edges of what b and its subtree
// lay out so far in this pass (absolutely positioned boxes not placed
// yet left out), as its scrollable overflow counts them.
func (lc *lctx) extent(b *Box) (float64, float64) {
	r := b.BorderBox()
	x1, y1 := r.Right(), r.Bottom()
	if b.IsInline() {
		return x1, y1
	}
	if cx, cy := b.Style.clipsAxes(); cx || cy {
		return x1, y1
	}
	for _, ln := range b.Lines {
		y1 = math.Max(y1, ln.Y+ln.H)
	}
	for _, ch := range b.Children {
		if ch.isOutOfFlow() && !lc.placed[ch] || ch.fixed && !b.fixed || ch.IsInline() {
			continue
		}
		cx, cy := lc.extent(ch)
		if !ch.isOutOfFlow() {
			cy += ch.Margin[Bottom]
		}
		x1, y1 = math.Max(x1, cx), math.Max(y1, cy)
	}
	return x1, y1
}

// AnchorHidden reports whether position-visibility hides b (its subtree
// is neither painted nor hit).
func (b *Box) AnchorHidden() bool { return b.anchorHidden }

// PositionTry returns which of an anchor-positioned box's position
// options its layout used: 0 for its own style, i for the i-th of
// position-try-fallbacks.
func (b *Box) PositionTry() int { return int(b.tryIdx) }
