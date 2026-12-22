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
	if hasDefH {
		cbH = math.Max(0, defH-b.bpV())
	}
	if b.bfcRoot || f == nil {
		f = &floats{}
		fx, fy = 0, 0
	} else {
		fx += b.Margin[Left]
	}
	// (fx, fy): b's border-box origin in BFC coordinates
	var contentH float64
	b.hasBaseline, b.hasFirstBL = false, false
	if b.inlineFC {
		contentH = lc.layoutInline(b, cw, cbH, f, fx+ox, fy+oy)
	} else if n, colW, gap := b.columns(cw); n > 1 {
		contentH = lc.layoutColumns(b, n, colW, gap, cbH, f, fx+ox, fy+oy)
	} else {
		contentH = lc.layoutBlockChildren(b, cw, cbH, f, fx+ox, fy+oy)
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
	b.cellH = contentH + b.bpV()
	if hasDefH {
		b.H = defH
		if lc.heightFromRatio(b, c) && b.Style.MinHeight.IsAuto() && !b.Style.clips() {
			// min-height: auto: the content's height is a minimum
			b.H = math.Max(defH, b.clampH(contentH+b.bpV(), c.cbH))
		}
	} else {
		b.H = b.clampH(contentH+b.bpV(), c.cbH)
		if b.kind == kCell {
			b.H = b.cellH // (min- and max-height don't apply)
		}
	}
	switch {
	case b.kind == kBlock && b.Node != nil && isTag(b.Node, "button"):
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
	target.ellipsisLine, target.clampedBy, b.clampTarget = line+1, b, target
	return bottom, true
}

// clampLine returns the index of b's line a line clamp ends with, -1 if
// none does.
func (b *Box) clampLine() int {
	c := b.clampedBy
	if b.ellipsisLine == 0 || c == nil || c.clampTarget != b {
		return -1
	}
	for p := b.Parent; p != nil; p = p.Parent {
		if p == c {
			return b.ellipsisLine - 1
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

// centerButton centers a button's content vertically, as browsers do.
func (lc *lctx) centerButton(b *Box, contentH float64) {
	free := b.H - b.bpV() - contentH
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

// topStrut returns the margins collapsing at b's top edge: its own and
// those of its first children, when adjoining.
func (lc *lctx) topStrut(b *Box, cbW float64) strut {
	s, _ := lc.topEdge(b, cbW)
	return s
}

// topEdge returns topStrut and collapsesThrough of b: finding the first
// takes the second of children, so for nested boxes finding them one by one
// would visit those inside again and again.
func (lc *lctx) topEdge(b *Box, cbW float64) (s strut, through bool) {
	s.add(b.Style.Margin[Top].Or(cbW, 0))
	if b.Style.Margin[Top].IsAuto() {
		s = strut{}
	}
	if b.kind == kReplaced || b.kind == kTable || b.kind == kFlex || b.kind == kGrid {
		return s, false
	}
	if b.bfcRoot || b.inlineFC || b.Style.Border[Top] != 0 || b.Style.Padding[Top].Or(cbW, 0) != 0 {
		return s, lc.collapsesThrough(b, cbW)
	}
	cw := cbW
	if w, ok := b.Style.Width.Resolve(cbW); ok {
		cw = w
	}
	inline := false
	for _, ch := range b.Children {
		if !ch.inFlow() {
			continue
		}
		if ch.IsInline() {
			inline = true
			continue
		}
		if ch.Style.Clear != ClearNone {
			return s, lc.collapsesThrough(b, cbW)
		}
		cs, ok := lc.topEdge(ch, cw)
		s.addStrut(cs)
		if !ok {
			return s, false
		}
		s.add(ch.Style.Margin[Bottom].Or(cw, 0))
	}
	return s, !inline && lc.adjoining(b, cbW)
}

// collapsesThrough reports whether b's top and bottom margins are
// adjoining: an empty block with no height and no clearance (Chrome: a
// box with clearance ends where the floats it clears do).
func (lc *lctx) collapsesThrough(b *Box, cbW float64) bool {
	if !lc.adjoining(b, cbW) {
		return false
	}
	if b.inlineFC {
		return !hasLineContent(b)
	}
	var sides Clear // the sides of the floats so far (ClearBoth is ClearLeft|ClearRight)
	for _, ch := range b.Children {
		switch {
		case ch.isFloat() && ch.Style.Float == FloatLeft:
			sides |= ClearLeft
		case ch.isFloat():
			sides |= ClearRight
		}
		if !ch.inFlow() {
			continue
		}
		// (before it is laid out, a child clearing an earlier float is
		// taken to get clearance)
		if ch.Style.Clear&sides != 0 || !lc.collapsesThrough(ch, cbW) {
			return false
		}
	}
	return true
}

// adjoining reports whether nothing of b itself, whatever its content,
// parts its top and bottom margins.
func (lc *lctx) adjoining(b *Box, cbW float64) bool {
	st := b.Style
	if b.bfcRoot || b.kind != kBlock || b.inlineLevel || b.cleared {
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
	top := b.topCollapses()
	y := 0.0
	var pending strut
	first := true
	var last *Box
	// the room the box before leaves below its content, and what b leaves
	// (ruby.go): with no content, the room above it
	var sibSpace, endSpace float64
	if lc.t.annot {
		endSpace = annotStart(b, f)
	}
	for _, ch := range b.Children {
		if ch.isOutOfFlow() {
			ch.static = staticPos{x: ox, y: oy + y + pending.sum(), set: true}
			if ch.Style.Display.IsInlineLevel() {
				ch.static.x += alignShift(b.Style, cw) // on an empty line
			} else if b.Style.RTL {
				// right to left: a block-level box starts at the right
				ch.static.w, ch.static.fx = cw, 1
			}
			continue
		}
		if ch.isFloat() {
			lc.placeFloat(ch, cw, f, cx, cy+y+pending.sum(), ox, oy, cx, cy)
			continue
		}
		ts := lc.topStrut(ch, cw)
		var off float64
		collapseWithParent := first && top && ch.Style.Clear == ClearNone
		if collapseWithParent {
			off = 0
		} else {
			s := pending
			s.addStrut(ts)
			off = y + s.sum()
		}
		ch.cleared = false
		if ch.Style.Clear != ClearNone {
			if cl, ok := f.clearY(ch.Style.Clear); ok && cy+off < cl {
				off = cl - cy
				pending = strut{}
				ch.cleared = true
			}
		}
		chc := cons{cbW: cw, cbH: lc.childCbH(b, ch, cbH), w: -1, h: -1}
		shiftX := 0.0
		if ch.bfcRoot && len(f.list) > 0 {
			// A box establishing a BFC doesn't overlap floats: it goes beside
			// them, narrowed, or below them.
			for tries := 0; tries < 50; tries++ {
				l, r := f.avail(cy+off, cy+off+1, cx, cx+cw)
				if l == cx && r == cx+cw {
					break
				}
				need := 0.0
				if w, ok := ch.specW(cw); ok {
					ch.edges(cw)
					need = w + ch.mH()
				}
				if r-l >= need || r-l >= cw {
					shiftX = l - cx
					chc.availW = r - l
					if ch.Style.Width.IsAuto() {
						ch.edges(cw)
						chc.w = math.Max(0, r-l-ch.mH())
						if ch.kind == kTable {
							chc.w = -1
							chc.shrink = true
						}
					}
					break
				}
				nb, ok := f.nextBottom(cy + off)
				if !ok {
					break
				}
				off = nb - cy
			}
		}
		if lc.t.annot {
			// the room for the annotations over the first line of ch (or
			// of the first box in it that its top margin collapses with):
			// the margins collapsing there, and what the box before leaves
			// (a first child's are those of its parent's top)
			if collapseWithParent {
				f.room.prev = 0
			} else {
				s := pending
				s.addStrut(ts)
				f.room = annotRoom{s.sum(), sibSpace}
			}
		}
		lc.layout(ch, chc, f, cx+shiftX, cy+off)
		ch.x = ox + shiftX + ch.Margin[Left]
		ch.y = oy + off
		if lc.t.annot {
			sibSpace = 0
			if !ch.bfcRoot && !lc.collapsesThrough(ch, cw) {
				sibSpace = f.endSpace
			}
			endSpace = sibSpace
		}
		if lc.collapsesThrough(ch, cw) {
			if !collapseWithParent {
				pending.addStrut(ts)
				pending.add(ch.Margin[Bottom])
			}
			continue
		}
		first = false
		y = off + ch.H
		pending = lc.bottomStrut(ch)
		last = ch
		if bl, ok := firstBaseline(ch); ok && !b.hasFirstBL {
			b.firstBL, b.hasFirstBL = oy+off+bl, true
		}
		if ch.hasBaseline && ch.kind != kTable {
			// (an inline-block has no baseline from tables in it)
			b.baseline, b.hasBaseline = oy+off+ch.baseline, true
		}
	}
	_ = last
	f.endSpace = endSpace
	if b.bottomCollapses() {
		b.endStrut = pending
		return y
	}
	b.endStrut = strut{}
	return y + pending.sum()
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
func (lc *lctx) placeFloat(ch *Box, cw float64, f *floats, fx, fy, ox, oy, cx, cy float64) {
	lc.layout(ch, cons{cbW: cw, cbH: -1, w: -1, h: -1, shrink: true, availW: cw}, nil, 0, 0)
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
	// For the ruby annotations and emphasis marks over the first line of a
	// block (ruby.go): the room above the block laid out, set by its
	// parent's layoutBlockChildren; endSpace, the room it leaves below its
	// content for the next; lines, the lines laid out.
	room     annotRoom
	endSpace float64
	lines    int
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
	gap = st.ColumnGap.Or(cw, st.FontSize) // normal: 1em
	if st.ColumnGap.IsAuto() {
		gap = st.FontSize
	}
	gap = math.Max(0, gap)
	cw = math.Max(0, cw)
	if st.ColumnWidth.IsAuto() {
		n = st.ColumnCount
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

// layoutColumns lays out the block children of a multi-column container
// in n columns colW wide: in one column first, then into the shortest
// height that holds them in n balanced columns, each child whole (scout
// does not split a box across columns). A definite height caps the
// columns; what does not fit goes on in more columns. It returns the
// height of the content.
func (lc *lctx) layoutColumns(b *Box, n int, colW, gap, cbH float64, f *floats, cx, cy float64) float64 {
	total := lc.layoutBlockChildren(b, colW, cbH, f, cx, cy)
	_, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	// the in-flow children, each a piece that goes in one column, with its
	// extent in the single column (from its top margin)
	type piece struct {
		ch         *Box
		top, bot   float64
		marginLess float64
	}
	var ps []piece
	tallest := 0.0
	for _, ch := range b.Children {
		if ch.isOutOfFlow() || ch.isFloat() {
			continue
		}
		top := ch.y - oy - ch.Margin[Top]
		bot := ch.y - oy + ch.H // a margin at a column's end is truncated
		ps = append(ps, piece{ch: ch, top: top, bot: bot, marginLess: ch.y - oy})
		tallest = math.Max(tallest, bot-top)
	}
	if len(ps) == 0 {
		return total
	}
	// pack places the pieces into columns at most h tall; it returns the
	// first piece of each column.
	pack := func(h float64) []int {
		starts := []int{0}
		start := ps[0].top
		for i := 1; i < len(ps); i++ {
			if ps[i].bot-start > h+0.01 {
				starts = append(starts, i)
				start = ps[i].marginLess // no margin at a column's top
			}
		}
		return starts
	}
	lo, hi := math.Max(tallest, total/float64(n)), math.Max(total, tallest)
	if len(pack(lo)) > n {
		for i := 0; i < 40 && hi-lo > 0.5; i++ {
			mid := (lo + hi) / 2
			if len(pack(mid)) <= n {
				hi = mid
			} else {
				lo = mid
			}
		}
		lo = hi
	}
	h := lo
	if cbH >= 0 && cbH < h {
		h = math.Max(cbH, tallest) // a definite height: more columns
	}
	starts := pack(h)
	used := 0.0
	for k, s := range starts {
		end := len(ps)
		if k+1 < len(starts) {
			end = starts[k+1]
		}
		shiftY := 0.0
		if k > 0 {
			shiftY = ps[s].marginLess
		}
		dx := float64(k) * (colW + gap)
		for _, p := range ps[s:end] {
			p.ch.x += dx
			p.ch.y -= shiftY
		}
		used = math.Max(used, ps[end-1].bot-shiftY)
	}
	return used
}
