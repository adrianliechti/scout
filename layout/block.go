package layout

import "math"

// Block formatting (CSS 2.1 §9.4.1, §10.3, §10.6): block-level boxes stack
// vertically; adjoining vertical margins collapse (§8.3.1); floats are
// placed in their block formatting context and shorten the line boxes next
// to them (§9.5).

// strut accumulates collapsing margins: the largest positive and the most
// negative.
type strut struct{ pos, neg float64 }

func (s *strut) add(m float64) {
	if m > s.pos {
		s.pos = m
	}
	if m < s.neg {
		s.neg = m
	}
}

func (s *strut) addStrut(o strut) {
	s.add(o.pos)
	s.add(o.neg)
}

func (s strut) sum() float64 { return s.pos + s.neg }

// layoutFlow lays out a block container.
func (lc *lctx) layoutFlow(b *Box, c cons, f *floats, fx, fy float64) {
	b.W = lc.resolveWidth(b, c)
	cw := math.Max(0, b.W-b.bpH())
	defH, hasDefH := lc.definiteH(b, c)
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	cbH := -1.0
	if hasDefH && !c.indefiniteH {
		cbH = math.Max(0, defH-b.bpV())
	} else if b.forwardsHeight(lc.quirks) {
		cbH = c.cbH
		if lc.quirks && cbH >= 0 && (b == lc.t.Root || b.Parent == lc.t.Root && isTag(b.Node, "body")) {
			cbH = max(0, cbH-b.bpV()-b.mV())
		}
	}
	if b.bfcRoot || f == nil {
		f = lc.newFloats()
		defer lc.release(f)
		fx, fy = 0, 0
	} else {
		fx += b.Margin[Left]
	}
	// (fx, fy): b's border-box origin in BFC coordinates
	var contentH float64
	b.hasBaseline, b.hasFirstBL = false, false
	b.cols = nil
	if b.inlineFC {
		var same bool
		if contentH, same = lc.sameLines(b, cw); !same {
			contentH = lc.layoutInline(b, cw, cbH, f, fx+ox, fy+oy)
		}
	} else if n, colW, gap := b.columns(cw); n > 0 {
		maxH := -1.0
		if v, ok := b.Style.MaxHeight.Resolve(c.cbH); ok {
			maxH = math.Max(0, b.toBorderH(v)-b.bpV())
		}
		contentH = lc.layoutColumns(b, n, colW, gap, cw, cbH, maxH)
	} else {
		contentH = lc.layoutBlockChildren(b, cw, cbH, f, fx+ox, fy+oy)
	}
	if b.Marker != nil && b.cols == nil && !b.Style.WritingMode.Vertical() {
		contentH = lc.markerRoom(b, contentH)
	}
	if lc.t.annot && !b.bfcRoot {
		defer lc.annotEnd(b, f, contentH)
	}
	if b.bfcRoot {
		if fb := f.bottom(); fb > oy+contentH {
			contentH = fb - oy
		}
	}
	b.clampTarget = nil
	if n := b.Style.LineClamp; n > 0 {
		if bottom, ok := clampLines(b, n); ok {
			contentH = math.Max(0, bottom-oy)
		}
	}
	if b.Style.TextBoxTrim != 0 && b.inlineFC && len(b.Lines) > 0 {
		contentH = lc.trimTextBox(b, contentH)
	}
	if h, ok := b.containedSize(1); ok {
		contentH = h // size containment: the content counts for nothing
	}
	if b.Node != nil && b.kind == kBlock && b.Node.Data == "select" {
		contentH = lc.listBoxHeight(b)
	}
	b.cellH = contentH + b.bpV()
	if hasDefH {
		b.H = defH
		if h, ok := lc.raisedByContent(b, c, contentH); ok {
			b.H = h
		}
	} else {
		b.H = b.clampH(contentH+b.bpV(), c.cbH)
		if b.kind == kCell {
			b.H = b.cellH // (min- and max-height don't apply)
		}
	}
	if hasDefH || b.H != math.Max(contentH, 0)+b.bpV() {
		b.endStrut = strut{} // the margins after its content end in b
	}
	switch {
	case b.kind == kBlock && isButton(b):
		lc.centerButton(b, contentH)
	case b.kind == kBlock && b.bfcRoot && b.Style.AlignContent != AlignNormal:
		alignContent(b, contentH)
	}
}

// clampLines applies a line clamp of n lines to the block container b
// (css-overflow-4's legacy -webkit-line-clamp, as Chrome lays it out): it
// finds the n-th line of b's content, counting the lines of the in-flow
// block containers in it in order, and, when more lines follow, marks that
// line for an ellipsis and returns its bottom relative to b's border box.
func clampLines(b *Box, n int) (bottom float64, ok bool) {
	// (no line of the formatting context keeps the mark of an earlier
	// clamp: its blocks may keep their layouts, lctx.layout)
	var reset func(p *Box)
	reset = func(p *Box) {
		p.ellipsisLine = 0
		for _, ch := range p.Children {
			if ch.kind == kBlock && !ch.bfcRoot && !ch.isOutOfFlow() && ch.Style.Float == FloatNone {
				reset(ch)
			}
		}
	}
	reset(b)
	count := 0
	var target *Box
	line := -1
	more := false
	var walk func(p *Box, off float64)
	walk = func(p *Box, off float64) {
		if p.inlineFC {
			for i := range p.Lines {
				if target != nil {
					more = true
					return
				}
				if count++; count == n {
					target, line = p, i
					bottom = off + p.Lines[i].ry + p.Lines[i].H
				}
			}
			return
		}
		for _, ch := range p.Children {
			// lines of the same formatting context only
			if ch.kind != kBlock || ch.bfcRoot || ch.isOutOfFlow() || ch.Style.Float != FloatNone {
				continue
			}
			if walk(ch, off+ch.y); more {
				return
			}
		}
	}
	walk(b, 0)
	if target == nil || !more {
		return 0, false
	}
	target.ellipsisLine, target.clampedBy, b.clampTarget = int32(line+1), b, target
	return bottom, true
}

// clampLine returns the index of b's line a line clamp ends with, -1 if
// none does.
func (b *Box) clampLine() int {
	c := b.clampedBy
	if b.ellipsisLine == 0 || c == nil || c.clampTarget != b {
		return -1
	}
	for p := b; p != nil; p = p.Parent {
		if p == c {
			return int(b.ellipsisLine) - 1
		}
	}
	return -1
}

// trimTextBox applies text-box-trim to a block container with inline
// content (css-inline-3): its first line loses what lies above the over
// edge of the root inline box's font, its last line what lies below the
// under edge. It returns the content height.
func (lc *lctx) trimTextBox(b *Box, contentH float64) float64 {
	st := b.Style
	m := lc.metrics(st)
	fm := m.f.Metrics(m.size)
	top, bottom := 0.0, 0.0
	if st.TextBoxTrim&TrimStart != 0 {
		over := m.asc
		switch st.TextBoxOver {
		case EdgeCap:
			over = fm.CapHeight
		case EdgeEx:
			over = fm.XHeight
		}
		ln := b.Lines[0]
		top = ln.rb - ln.ry - over
	}
	// Chrome leaves the end of a line clamp's content that ends right at
	// the clamp (more lines are clamped, fewer end the block: both trim)
	if st.TextBoxTrim&TrimEnd != 0 && len(b.Lines) != st.LineClamp {
		under := m.desc
		if st.TextBoxUnder == EdgeAlphabetic {
			under = 0
		}
		ln := b.Lines[len(b.Lines)-1]
		bottom = ln.ry + ln.H - ln.rb - under
	}
	if top != 0 {
		shiftContent(b, -top)
		b.baseline -= top
		b.firstBL -= top
	}
	return snap(math.Max(0, contentH-top-bottom))
}

// centerButton centers a button's content vertically, as browsers do. One
// without a line stands on its content box's bottom (Blink's
// LayoutButton).
func (lc *lctx) centerButton(b *Box, contentH float64) {
	free := max(0, b.H-b.bpV()-contentH)
	if !b.hasBaseline {
		b.baseline, b.hasBaseline = b.H-b.Border[Bottom]-b.Padding[Bottom]-free/2, true
	}
	if free <= 0 {
		return
	}
	shiftContent(b, free/2)
	b.baseline += free / 2
	b.firstBL += free / 2
}

// alignContent moves a block container's content as align-content says,
// down only (css-align-3 §5.3).
func alignContent(b *Box, contentH float64) {
	if free := b.H - b.bpV() - contentH; free > 0 {
		if d, _ := distribute(b.Style.AlignContent, free, 1, true, false); d > 0 {
			shiftContent(b, d)
			b.baseline += d
			b.firstBL += d
		}
	}
}

// shiftContent moves the content of a block container down by d: its
// lines, inline fragments and children.
func shiftContent(b *Box, d float64) {
	for i := range b.Lines {
		b.Lines[i].ry += d
		b.Lines[i].rb += d
	}
	for _, ch := range b.Children {
		if ch.IsInline() {
			for i := range ch.Frags {
				ch.Frags[i].ry += d
				ch.Frags[i].rb += d
			}
			if ch.kind == kInline {
				shiftContent(ch, d)
			}
		} else {
			ch.y += d
			ch.static.y += d
		}
	}
}

// topCollapses reports whether b's top margin collapses with its first
// child's.
func (b *Box) topCollapses() bool {
	return !b.bfcRoot && !b.inlineFC && b.Border[Top] == 0 && b.Padding[Top] == 0 &&
		(b.kind == kBlock || b.kind == kCell)
}

// bottomCollapses reports whether b's bottom margin collapses with its last
// child's.
func (b *Box) bottomCollapses() bool {
	return !b.bfcRoot && !b.inlineFC && b.Border[Bottom] == 0 && b.Padding[Bottom] == 0 &&
		b.Style.Height.IsAuto() && (b.kind == kBlock || b.kind == kCell)
}

// A topPlace is where the top of a block goes as far as that is settled before
// its layout: at the first border, padding, line or other content in it that
// parts the margins collapsing there from those after them, or at clearance.
type topPlace struct {
	settled bool
	y       float64 // settled: the top of its border box
	pushed  bool    // settled: floats it clears moved it down there
	strut   strut   // the margins collapsing so far, but its own bottom one
	sides   Clear   // not settled: the floats in it, and those given
}

// placeTop returns the place of b's top in a containing block cbW wide, in the
// order and with the rules of Chrome's block layout. y is the end of what is
// before b, in strut collapsing with its margins, or with known the place of
// b's containing block, whose own margins collapse with them and are in y.
// clear is the end of the floats its containing block clears, sides are the
// floats before b with no place of their own yet: the margins say where.
func (lc *lctx) placeTop(b *Box, cbW float64, f *floats, y float64, in strut, clear float64, sides Clear, known bool) topPlace {
	st := b.Style
	if !st.Margin[Top].IsAuto() {
		in.add(st.Margin[Top].Or(cbW, 0))
	}
	if st.Clear != ClearNone {
		clear = max(clear, f.clearTo(st.Clear))
	}
	at := func(s strut) topPlace {
		e := topPlace{settled: true, y: y, strut: s}
		if !known {
			e.y += s.sum()
		}
		if e.y < clear {
			e.y, e.pushed = clear, true
		}
		return e
	}
	if b.ownContext() || st.Border[Top] != 0 || st.Padding[Top].Or(cbW, 0) != 0 || b.inlineFC && hasLineContent(b) {
		return at(in)
	}
	cw := cbW
	if w, ok := st.Width.Resolve(cbW); ok {
		cw = w
	}
	inline := false
	for _, ch := range b.Children {
		if ch.isFloat() {
			sides |= ch.floatSide()
		}
		if !ch.inFlow() {
			continue
		}
		if ch.IsInline() {
			inline = !b.inlineFC
			continue
		}
		if ch.Style.Clear&sides != 0 {
			return at(in) // the floats go to b's top, and ch below them
		}
		e := lc.placeTop(ch, cw, f, y, in, clear, sides, known)
		if e.settled {
			switch {
			case !e.pushed || f.clearTo(ch.Style.Clear) <= clear:
				return e // (b clears those floats, too)
			case ch.ownContext():
				return at(e.strut)
			}
			return at(in)
		}
		if ch.Style.Clear != ClearNone {
			p := y
			if !known {
				p += e.strut.sum()
			}
			if p < max(f.clearTo(ch.Style.Clear), clear) {
				return at(in)
			}
		}
		in, sides = e.strut, e.sides
		in.add(ch.Style.Margin[Bottom].Or(cw, 0))
	}
	if inline || !lc.adjoining(b, cbW) {
		return at(in)
	}
	return topPlace{strut: in, sides: sides}
}

// ownContext reports whether b's content is laid out apart from the floats
// around b.
func (b *Box) ownContext() bool {
	return b.bfcRoot || b.kind == kReplaced || b.kind == kTable || b.kind == kFlex || b.kind == kGrid
}

// floatSide returns the side a float is on, for the boxes that clear it.
func (b *Box) floatSide() Clear {
	if b.Style.Float == FloatLeft {
		return ClearLeft
	}
	return ClearRight
}

// adjoining reports whether nothing of b itself, whatever its content,
// parts its top and bottom margins.
func (lc *lctx) adjoining(b *Box, cbW float64) bool {
	st := b.Style
	if b.bfcRoot || b.kind != kBlock || b.inlineLevel || b.Marker != nil {
		return false
	}
	if st.Border[Top] != 0 || st.Border[Bottom] != 0 || st.Padding[Top].Or(cbW, 0) != 0 || st.Padding[Bottom].Or(cbW, 0) != 0 {
		return false
	}
	if h, ok := st.Height.Resolve(-1); ok && h != 0 || st.Height.HasPct() {
		return false
	}
	if h, ok := st.MinHeight.Resolve(-1); ok && h > 0 || st.AspectRatio > 0 && st.Height.IsAuto() {
		return false // (an aspect-ratio derives a height from the width)
	}
	return true
}

// hasLineContent reports whether inline content produces non-empty lines.
func hasLineContent(b *Box) bool {
	for _, ch := range b.Children {
		switch ch.kind {
		case kText:
			if !isWhitespaceText(ch) {
				return true
			}
		case kBreak:
			return true
		case kInline:
			if ch.Style.Border[Left]+ch.Style.Border[Right] > 0 || !zeroLen(ch.Style.Padding[Left]) || !zeroLen(ch.Style.Padding[Right]) ||
				!zeroLen(ch.Style.Margin[Left]) || !zeroLen(ch.Style.Margin[Right]) || hasLineContent(ch) {
				return true
			}
		default:
			if ch.inFlow() {
				return true
			}
		}
	}
	return false
}

func zeroLen(l Length) bool { return l.Kind != LengthFixed || l.Calc == nil && l.Px == 0 && l.Pct == 0 }

// layoutBlockChildren lays out block-level children; (cx, cy) is b's
// content box origin in BFC coordinates. It returns the content height.
func (lc *lctx) layoutBlockChildren(b *Box, cw, cbH float64, f *floats, cx, cy float64) float64 {
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	y := 0.0
	var pending strut
	// open: nothing parts b's top margin from what comes next, whose place is
	// b's own; sides are the floats so far then
	open := b.topCollapses()
	var sides Clear
	cleared := false // clearance parts an empty box before from what is before it
	from, fromStrut, floor := f.from, f.fromStrut, f.cleared
	// the room the box before leaves below its content, and what b leaves
	// (ruby.go): with no content, the room above it
	var sibSpace, endSpace float64
	if lc.t.annot {
		endSpace = annotStart(b, f)
	}
	splitStart := -1
	settled := false
	for i, ch := range b.Children {
		if ch.isOutOfFlow() {
			ch.static = staticPos{x: ox, y: oy + y + pending.sum(), set: true}
			if ch.Style.Display.IsInlineLevel() {
				ch.static.x += alignShift(b.Style, b.Style.TextAlign, cw) // on an empty line
			} else if b.Style.RTL {
				// right to left: a block-level box starts at the right
				ch.static.w, ch.static.fx = cw, 1
			}
			continue
		}
		if ch.isFloat() {
			lc.placeFloat(ch, cw, lc.childCbH(b, ch, cbH), f, cx, cy+y+pending.sum(), ox, oy, cx, cy)
			sides |= ch.floatSide()
			continue
		}
		clear, down := math.Inf(-1), floor
		if ch.Style.Clear != ClearNone {
			down = max(down, f.clearTo(ch.Style.Clear))
			clear = down
		}
		var e topPlace
		var off float64
		with := false // its top margin is b's
		chFrom, chStrut := cy+y, pending
		if open {
			e = lc.placeTop(ch, cw, f, cy, strut{}, math.Inf(-1), sides, true)
			under := cy
			if !e.settled {
				s := fromStrut
				s.addStrut(e.strut)
				under = min(cy, from+s.sum())
			}
			switch {
			case clear <= under && ch.Style.Clear&sides == 0:
				with, sides = true, e.sides
				chFrom, chStrut = from, fromStrut
				open = !e.settled
			default:
				open = false
				off = max(0, clear-cy)
				if !e.settled {
					y, pending, cleared = off-e.strut.sum(), e.strut, true
					pending.add(ch.Style.Margin[Bottom].Or(cw, 0))
				}
			}
		} else {
			e = lc.placeTop(ch, cw, f, cy+y, pending, floor, 0, false)
			if e.settled {
				off = e.y - cy
			} else {
				s := e.strut.sum()
				off = y + s
				// Chrome takes an empty box to get clearance by the margins
				// before it below the top of b, whatever is between
				if cy-oy+s < clear {
					off = max(off, clear-cy)
					// (the margins before it end there)
					e = lc.placeTop(ch, cw, f, cy, strut{}, math.Inf(-1), 0, true)
					y, cleared = off-e.strut.sum(), true
				}
				pending = e.strut
				pending.add(ch.Style.Margin[Bottom].Or(cw, 0))
			}
		}
		chc := cons{cbW: cw, cbH: lc.childCbH(b, ch, cbH), w: -1, h: -1}
		shiftX := 0.0
		beside := false
		if ch.bfcRoot && len(f.list) > 0 {
			_, beside = f.nextBottom(cy + off)
		}
		if lc.t.annot {
			// the room for the annotations over the first line of ch (or
			// of the first box in it that its top margin collapses with):
			// the margins collapsing there, and what the box before leaves
			// (a first child's are those of its parent's top)
			if with {
				f.room.prev = 0
			} else {
				f.room = annotRoom{e.strut.sum(), sibSpace}
			}
		}
		chStrut.add(ch.Style.Margin[Top].Or(cw, 0))
		f.from, f.fromStrut, f.cleared = chFrom, chStrut, down
		if beside {
			off, shiftX = lc.layoutBeside(ch, chc, f, cx, cy, off)
		} else {
			lc.layout(ch, chc, f, cx, cy+off)
		}
		ch.x = ox + shiftX + ch.Margin[Left]
		ch.y = oy + off
		if lc.t.annot {
			sibSpace = 0
			if !ch.bfcRoot && e.settled {
				sibSpace = f.endSpace
			}
			endSpace = sibSpace
		}
		if !e.settled {
			// splitInline lifted the blocks out of their inline. An
			// empty run after a block shares the collapsed margin
			// before the next block. At the start of the container
			// the initial inline fragment stays at the content edge.
			if ch.anonymous && ch.inlineFC && len(ch.Children) > 0 {
				if !ch.Children[len(ch.Children)-1].noEnd {
					splitStart = -1
				} else if splitStart < 0 {
					splitStart = i
					if !settled {
						splitStart++ // keep the initial inline at the top
					}
				}
			}
			continue
		}
		settled = true
		if splitStart >= 0 {
			for _, piece := range b.Children[splitStart:i] {
				if piece.inFlow() {
					piece.y = ch.y
				}
			}
			splitStart = -1
		}
		y, pending, cleared = off+ch.H, lc.bottomStrut(ch), false
		if bl, ok := firstBaseline(ch); ok && !b.hasFirstBL {
			b.firstBL, b.hasFirstBL = oy+off+bl, true
		}
		if ch.Style.isScrollContainer() && (ch.kind == kBlock || isTag(ch.Node, "textarea")) {
			b.baseline, b.hasBaseline = oy+off+ch.H+ch.Margin[Bottom], true
		} else if ch.hasBaseline && ch.kind != kTable {
			// (an inline-block has no baseline from tables in it)
			b.baseline, b.hasBaseline = oy+off+ch.baseline, true
		}
	}
	f.endSpace = endSpace
	if b.bottomCollapses() && !cleared {
		b.endStrut = pending
		return y
	}
	b.endStrut = strut{}
	return y + pending.sum()
}

// layoutBeside lays out ch, a box that establishes a formatting context and
// so overlaps no floats (CSS 2.1 §9.5): in the first gap from off down that
// it fits in, of those at one height the widest first; one between floats
// has a height of its own. It returns where ch goes and by how much its
// left margin edge is moved. The margins of ch are those from its
// containing block's edges, floats may lie in them.
func (lc *lctx) layoutBeside(ch *Box, c cons, f *floats, cx, cy, off float64) (y, shiftX float64) {
	const eps = 0.01
	ch.edges(c.cbW)
	ml, mr := ch.Margin[Left], ch.Margin[Right]
	rtl := ch.Parent != nil && ch.Parent.Style.RTL
	stretch := ch.Style.Width.Kind == LengthStretch
	specW, spec := ch.specW(c.cbW)
	// Stretch fills the gap beside the floats. Percentages still
	// resolve against the containing block.
	spec = spec && !stretch
	if spec {
		specW = lc.clampContentW(ch, specW, c.cbW, c.cbW-ml-mr)
	}
	for {
		next, more := f.nextBottom(cy + off)
		l, r := f.avail(cy+off, cy+off, cx, cx+c.cbW)
		for {
			// An ancestor may already have left space for the floats.
			// Only constrain margins and overflow if a float actually
			// narrows the containing block here.
			from, to := cx+ml, cx+c.cbW-mr
			narrow := l > cx || r < cx+c.cbW
			if narrow {
				from, to = math.Max(from, l), math.Min(to, r)
			}
			avail, room := to-from, r-from // (what is over at the end may be margin)
			if rtl {
				room = to - l
			}
			if narrow && spec && specW > room+eps {
				break
			}
			c := c
			c.availW = math.Max(avail, tiny) + ml + mr
			switch {
			case !stretch && (!ch.Style.Width.IsAuto() || ch.kind == kReplaced):
			case !stretch && (ch.kind == kTable || fitsContent(ch)):
				c.shrink = true
			default:
				c.w = lc.clampContentW(ch, math.Max(avail, 0), c.cbW, math.Max(avail, 0))
			}
			lc.layout(ch, c, f, from-ml, cy+off)
			if narrow && ch.W > room+eps {
				break
			}
			l1, r1 := f.avail(cy+off, cy+off+ch.H, cx, cx+c.cbW)
			if l1 <= l && r1 >= r || !more {
				ch.Margin[Left], ch.Margin[Right] = ml, mr
				ch.alignBlock(avail-ch.W, blockJustify(ch))
				return off, from - cx - ml
			}
			l, r = l1, r1
		}
		off = next - cy
	}
}

// bottomStrut returns the margins collapsing at b's bottom edge.
func (lc *lctx) bottomStrut(b *Box) strut {
	s := b.endStrut
	if !b.bottomCollapses() {
		s = strut{}
	}
	s.add(b.Margin[Bottom])
	return s
}

// firstBaseline returns the distance from b's border-box top to its first
// line's baseline.
func firstBaseline(b *Box) (float64, bool) {
	if b.hasFirstBL {
		return b.firstBL, true
	}
	return b.baseline, b.hasBaseline
}

// placeFloat lays out a float and places it in the float context. (fx, fy)
// is the position the float would have in BFC coordinates (fy its top);
// (ox, oy) is the container content origin relative to its border box and
// (cx, cy) the content origin in BFC coordinates.
func (lc *lctx) placeFloat(ch *Box, cw, cbH float64, f *floats, fx, fy, ox, oy, cx, cy float64) {
	lc.layout(ch, cons{cbW: cw, cbH: cbH, w: -1, h: -1, shrink: true, availW: cw}, nil, 0, 0)
	mw, mh := ch.W+ch.mH(), ch.H+ch.mV()
	if ch.Style.Clear != ClearNone {
		if cl, ok := f.clearY(ch.Style.Clear); ok && fy < cl {
			fy = cl
		}
	}
	right := ch.Style.Float == FloatRight
	x, y := f.place(right, mw, mh, fy, fx, fx+cw)
	ch.x = x - cx + ox + ch.Margin[Left]
	ch.y = y - cy + oy + ch.Margin[Top]
}

// floats is the float context of a block formatting context: the margin
// boxes of its floats in its coordinates.
type floats struct {
	list []floatBox
	top  float64 // a float's top can't be above an earlier float's
	// where the block laid out next would be but for the floats it clears:
	// the end of what is before it, and the margins from there
	from      float64
	fromStrut strut
	// the end of the floats that the boxes around it clear: Chrome lets no
	// block in them go above it, whatever its margins
	cleared float64
	// For the ruby annotations and emphasis marks over the first line of a
	// block (ruby.go): the room above the block laid out, set by its
	// parent's layoutBlockChildren; endSpace, the room it leaves below its
	// content for the next; lines, the lines laid out.
	room     annotRoom
	endSpace float64
	lines    int
}

// newFloats returns an empty float context, for the caller to release.
func (lc *lctx) newFloats() *floats {
	f := new(floats)
	if n := len(lc.floats); n > 0 {
		f, lc.floats = lc.floats[n-1], lc.floats[:n-1]
	}
	*f = floats{list: f.list[:0], top: math.Inf(-1), cleared: math.Inf(-1)}
	return f
}

func (lc *lctx) release(f *floats) { lc.floats = append(lc.floats, f) }

// clearTo returns the end of the floats c clears, -∞ without any.
func (f *floats) clearTo(c Clear) float64 {
	if c != ClearNone {
		if y, ok := f.clearY(c); ok {
			return y
		}
	}
	return math.Inf(-1)
}

// annotRoom is the room above a block for the annotations over its first
// line, as Chrome counts it in ComputeInitialBlockStartAnnotationSpace:
// the margins collapsing at its top, and the room the block before it in
// its parent leaves below its content.
type annotRoom struct{ margins, prev float64 }

type floatBox struct {
	x0, y0, x1, y1 float64
	right          bool
}

// avail narrows [left, right] by the floats overlapping [y0, y1).
func (f *floats) avail(y0, y1, left, right float64) (float64, float64) {
	if f == nil {
		return left, right
	}
	if y1 <= y0 {
		y1 = y0 + 0.01
	}
	l, r := left, right
	for _, fb := range f.list {
		if fb.y1 <= y0 || fb.y0 >= y1 || fb.y1 <= fb.y0 {
			continue
		}
		if fb.right {
			if fb.x0 < r {
				r = fb.x0
			}
		} else if fb.x1 > l {
			l = fb.x1
		}
	}
	return l, r
}

// nextBottom returns the lowest float bottom below y... the nearest float
// bottom after y.
func (f *floats) nextBottom(y float64) (float64, bool) {
	best, ok := math.Inf(1), false
	for _, fb := range f.list {
		if fb.y1 > y && fb.y1 < best {
			best, ok = fb.y1, true
		}
	}
	return best, ok
}

// place puts a float of margin-box size w x h at or below y within
// [left, right], returning its margin-box position.
func (f *floats) place(right bool, w, h, y, left, rightEdge float64) (float64, float64) {
	if y < f.top {
		y = f.top
	}
	for i := 0; i < 1000; i++ {
		l, r := f.avail(y, y+math.Max(h, 0.01), left, rightEdge)
		if r-l >= w || (l == left && r == rightEdge) {
			x := l
			if right {
				x = r - w
			}
			f.list = append(f.list, floatBox{x, y, x + w, y + h, right})
			f.top = y
			return x, y
		}
		nb, ok := f.nextBottom(y)
		if !ok {
			break
		}
		y = nb
	}
	x := left
	if right {
		x = rightEdge - w
	}
	f.list = append(f.list, floatBox{x, y, x + w, y + h, right})
	f.top = y
	return x, y
}

// clearY returns the bottom of the floats a clear value clears.
func (f *floats) clearY(c Clear) (float64, bool) {
	if f == nil {
		return 0, false
	}
	y, ok := math.Inf(-1), false
	for _, fb := range f.list {
		if c == ClearBoth || c == ClearLeft && !fb.right || c == ClearRight && fb.right {
			if fb.y1 > y {
				y, ok = fb.y1, true
			}
		}
	}
	return y, ok
}

// bottom returns the lowest float bottom (0 without floats).
func (f *floats) bottom() float64 {
	y := 0.0
	for _, fb := range f.list {
		y = math.Max(y, fb.y1)
	}
	return y
}

// columns returns the number and width of the columns of a multi-column
// container whose content box is cw wide, and the gap between them
// (css-multicol-1 §3.4); n < 2 when b is not one or has a single column.
func (b *Box) columns(cw float64) (n int, w, gap float64) {
	st := b.Style
	if !st.multicol() || b.kind != kBlock {
		return 0, 0, 0
	}
	gap = b.columnGap(cw)
	cw = math.Max(0, cw)
	if st.ColumnWidth.IsAuto() {
		n = max(1, st.ColumnCount) // (column-height alone: one)
	} else {
		cwid, _ := st.ColumnWidth.Resolve(cw)
		n = int(math.Floor((cw + gap) / (math.Max(cwid, 1) + gap)))
		if n < 1 {
			n = 1
		}
		if st.ColumnCount > 0 && st.ColumnCount < n {
			n = st.ColumnCount
		}
	}
	if n < 1 {
		return n, cw, gap
	}
	return n, math.Max(0, (cw+gap)/float64(n)-gap), gap
}

// columnGap returns the gap between the columns of a container cw wide.
func (b *Box) columnGap(cw float64) float64 {
	st := b.Style
	if st.ColumnGap.IsAuto() {
		return st.FontSize // normal: 1em
	}
	return math.Max(0, st.ColumnGap.Or(cw, st.FontSize))
}
