package layout

import (
	"cmp"
	"math"
	"slices"
)

// Flex layout (css-flexbox-1 §9): flex base sizes, line breaking,
// resolving flexible lengths with min/max violations, cross sizes with
// stretching, justify-content, align-items/self/content, gaps, order,
// auto margins and baseline alignment.

type flexItem struct {
	b                *Box
	base, hypo, main float64 // border-box main sizes
	minM, maxM       float64
	grow, shrink     float64
	frozen           bool
	indefiniteH      bool
	m0, m1           float64 // main-axis margins
	a0, a1           bool    // auto main margins
	c0, c1           float64 // cross-axis margins
	ac0, ac1         bool
	cross            float64 // border-box cross size
	measured         result  // the layout at its main size (flexCross)
	pos, cpos        float64 // margin-box start offsets in the content box
	align            Align
	bl               float64 // baseline from the margin-box cross start
	hasBL            bool
}

type flexLine struct {
	items      []flexItem
	cross, pos float64
	maxBL      float64 // the baseline its items share, from its start
	below      float64 // the last baseline they share, from its end
}

func (it *flexItem) outerHypo() float64 { return it.hypo + it.m0 + it.m1 }
func (it *flexItem) outerMain() float64 { return it.main + it.m0 + it.m1 }

func (lc *lctx) flexGaps(b *Box, cw, ch float64, row bool) (mainGap, crossGap float64) {
	cg := b.Style.ColumnGap.Or(cw, 0)
	rg := b.Style.RowGap.Or(ch, 0)
	if b.Style.ColumnGap.IsAuto() {
		cg = 0
	}
	if b.Style.RowGap.IsAuto() {
		rg = 0
	}
	if row {
		return cg, rg
	}
	return rg, cg
}

// flexOrder returns in-flow children in order-modified document order.
// Callers only read the list. The common case can use Children directly.
func flexOrder(b *Box) []*Box {
	n, ordered := 0, true
	var prev *Box
	for _, ch := range b.Children {
		if ch.isOutOfFlow() {
			continue
		}
		if prev != nil && prev.Style.Order > ch.Style.Order {
			ordered = false
		}
		prev = ch
		n++
	}
	if ordered && n == len(b.Children) {
		return b.Children
	}
	items := make([]*Box, 0, n)
	for _, ch := range b.Children {
		if !ch.isOutOfFlow() {
			items = append(items, ch)
		}
	}
	if !ordered {
		slices.SortStableFunc(items, func(a, b *Box) int { return cmp.Compare(a.Style.Order, b.Style.Order) })
	}
	return items
}

func (lc *lctx) layoutFlex(b *Box, c cons) {
	st := b.Style
	row := st.FlexDirection == FlexRow || st.FlexDirection == FlexRowReverse
	b.W = lc.resolveWidth(b, c)
	cw := math.Max(0, b.W-b.bpH())
	defH, hasDefH := lc.definiteH(b, c)
	ch := -1.0
	if hasDefH {
		ch = math.Max(0, defH-b.bpV())
	}
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	// A column item can have space to distribute while still lacking
	// a percentage basis for gaps and children.
	percentH := ch
	if c.indefiniteH {
		percentH = -1
	}
	mainGap, crossGap := lc.flexGaps(b, cw, percentH, row)
	boxes := flexOrder(b)
	availMain := cw
	if !row {
		availMain = ch
		if !hasDefH {
			availMain = math.Inf(1)
			if v, ok := st.MaxHeight.Resolve(c.cbH); ok {
				availMain = math.Max(0, b.toBorderH(v)-b.bpV())
			}
		}
	}
	crossAvail := ch
	if !row {
		crossAvail = cw
	}
	// Flex lines are consecutive ranges of the ordered items. Keep the
	// measurements together, including across line breaks.
	// A nested flex container may use only the spare tail. Each call
	// to flexBase overwrites the whole item before measuring its box.
	items := lc.flexItems
	if len(items) < len(boxes) {
		items = make([]flexItem, len(boxes))
	}
	items, lc.flexItems = items[:len(boxes)], items[len(boxes):]
	for i, ib := range boxes {
		lc.flexBase(&items[i], ib, row, cw, percentH, availMain, crossAvail, st)
	}
	lines := make([]flexLine, 0, 1)
	first := 0
	if st.FlexWrap != FlexNoWrap && !math.IsInf(availMain, 1) {
		used := 0.0
		for i := range items {
			w := items[i].outerHypo()
			if i > first && used+mainGap+w > availMain+0.001 {
				lines = append(lines, flexLine{items: items[first:i]})
				first = i
				used = 0
			}
			if i > first {
				used += mainGap
			}
			used += w
		}
	}
	lines = append(lines, flexLine{items: items[first:]})
	// the container's main size, for an auto-height column container
	containerMain := availMain
	if !row {
		m := 0.0
		for li := range lines {
			ln := &lines[li]
			s := 0.0
			for i := range ln.items {
				it := &ln.items[i]
				if i > 0 {
					s += mainGap
				}
				s += it.outerHypo()
			}
			m = math.Max(m, s)
		}
		if hasDefH {
			if h, ok := lc.raisedByContent(b, c, m); ok {
				defH, containerMain = h, h-b.bpV()
			}
		} else if math.IsInf(availMain, 1) {
			containerMain = m
		} else {
			containerMain = math.Min(m, availMain)
		}
		if !hasDefH {
			containerMain = b.clampH(containerMain+b.bpV(), c.cbH) - b.bpV()
		}
	}
	for li := range lines {
		ln := &lines[li]
		resolveFlexible(ln.items, containerMain, mainGap)
	}
	// cross sizes
	for li := range lines {
		ln := &lines[li]
		for i := range ln.items {
			it := &ln.items[i]
			lc.flexCross(it, row, cw, percentH, st)
		}
	}
	// line cross sizes (baseline alignment included)
	crossRow := -1.0 // a row's definite height
	if row {
		crossRow = ch
	}
	for li := range lines {
		ln := &lines[li]
		maxBL, maxBelow := 0.0, 0.0
		maxAbove := 0.0 // of the last baseline
		for i := range ln.items {
			it := &ln.items[i]
			oc := it.cross + it.c0 + it.c1
			if it.stretchesRow(st, crossRow) && it.b.Style.Height.IsAuto() {
				oc = it.b.clampH(math.Max(0, ch-it.c0-it.c1), percentH) + it.c0 + it.c1
			}
			if row && (it.align == AlignBaseline || it.align == AlignLastBaseline) && !it.ac0 && !it.ac1 {
				last := it.align == AlignLastBaseline
				bl := it.c0 + it.measured.itemBaseline(last)
				it.bl, it.hasBL = bl, true
				if last {
					maxAbove = math.Max(maxAbove, bl)
					ln.below = math.Max(ln.below, oc-bl)
				} else {
					maxBL = math.Max(maxBL, bl)
					maxBelow = math.Max(maxBelow, oc-bl)
				}
				continue
			}
			ln.cross = math.Max(ln.cross, oc)
		}
		ln.maxBL = maxBL
		ln.cross = math.Max(ln.cross, math.Max(maxBL+maxBelow, maxAbove+ln.below))
	}
	containerCross := crossAvail
	if row && hasDefH {
		sum := crossGap * float64(len(lines)-1)
		for li := range lines {
			ln := &lines[li]
			sum += ln.cross
		}
		if h, ok := lc.raisedByContent(b, c, sum); ok {
			defH, containerCross = h, h-b.bpV()
		}
	}
	crossDefinite := (row && hasDefH) || !row
	// a single-line (nowrap) container's line fills its definite cross
	// size; a wrapping container with one line leaves that to
	// align-content
	singleLine := st.FlexWrap == FlexNoWrap && len(lines) == 1
	if singleLine && crossDefinite && !math.IsInf(containerCross, 1) && containerCross >= 0 {
		lines[0].cross = containerCross
	}
	sumCross := 0.0
	for i := range lines {
		ln := &lines[i]
		if i > 0 {
			sumCross += crossGap
		}
		sumCross += ln.cross
	}
	if !crossDefinite {
		containerCross = sumCross
		if row {
			containerCross = b.clampH(sumCross+b.bpV(), c.cbH) - b.bpV()
		}
		// otherwise a single line is clamped by the container's min and
		// max cross sizes (CSS Flexbox §9.4 step 8)
		if singleLine {
			lines[0].cross, sumCross = containerCross, containerCross
		}
	}
	// align-content
	free := containerCross - sumCross
	lpos, lgap := distribute(st.AlignContent, free, len(lines), true, st.FlexWrap != FlexNoWrap)
	if st.AlignContent == AlignNormal || st.AlignContent == AlignStretch {
		if free > 0 && st.FlexWrap != FlexNoWrap {
			add := free / float64(len(lines))
			for li := range lines {
				ln := &lines[li]
				ln.cross += add
			}
		}
	}
	p := lpos
	for i := range lines {
		ln := &lines[i]
		if i > 0 {
			p += crossGap + lgap
		}
		ln.pos = p
		p += ln.cross
	}
	if st.FlexWrap == FlexWrapReverse {
		for li := range lines {
			ln := &lines[li]
			ln.pos = containerCross - ln.pos - ln.cross
		}
	}
	// the final layouts: stretched, else as flexCross measured; then
	// cross positions
	for li := range lines {
		ln := &lines[li]
		for i := range ln.items {
			it := &ln.items[i]
			final := it.measured.c
			if it.align == AlignStretch && !it.ac0 && !it.ac1 && lc.crossAuto(it.b, row) {
				target := math.Max(0, ln.cross-it.c0-it.c1)
				if row {
					target = it.b.clampH(target, percentH)
					final = cons{cbW: cw, cbH: percentH, w: it.main, h: target}
				} else {
					target = lc.clampContentW(it.b, target, cw, target)
					final = cons{cbW: cw, cbH: percentH, w: target, h: it.main, indefiniteH: it.indefiniteH}
				}
				it.cross = target
			}
			lc.layout(it.b, final, nil, 0, 0)
			oc := it.cross + it.c0 + it.c1
			free := ln.cross - oc
			switch {
			case it.ac0 && it.ac1:
				it.cpos = ln.pos + math.Max(0, free)/2
			case it.ac0:
				it.cpos = ln.pos + math.Max(0, free)
			case it.ac1:
				it.cpos = ln.pos
			default:
				switch it.align {
				case AlignEnd:
					it.cpos = ln.pos + free
				case AlignCenter:
					it.cpos = ln.pos + free/2
				case AlignBaseline, AlignLastBaseline:
					switch {
					case !it.hasBL:
						it.cpos = ln.pos
					case it.align == AlignLastBaseline:
						it.cpos = ln.pos + ln.cross - ln.below - it.bl
					default:
						it.cpos = ln.pos + ln.maxBL - it.bl
					}
				default:
					it.cpos = ln.pos
				}
				// (baseline without a baseline falls back to flex-start)
				fallback := it.align == AlignBaseline && !it.hasBL
				if st.FlexWrap == FlexWrapReverse && (it.align == AlignStretch || it.align == AlignStart || it.align == AlignNormal || fallback) {
					it.cpos = ln.pos + free
					if it.align == AlignStretch || it.align == AlignNormal {
						it.cpos = ln.pos
					}
				}
			}
		}
	}
	// main axis positions
	reverse := st.FlexDirection == FlexRowReverse || st.FlexDirection == FlexColumnReverse
	// right to left (horizontal writing): a row starts at the right,
	// row-reverse at the left, and columns stack from the right
	rtl := st.RTL
	if row && rtl {
		reverse = !reverse
	}
	for li := range lines {
		ln := &lines[li]
		used := 0.0
		autos := 0
		for i := range ln.items {
			it := &ln.items[i]
			if i > 0 {
				used += mainGap
			}
			used += it.outerMain()
			if it.a0 {
				autos++
			}
			if it.a1 {
				autos++
			}
		}
		free := containerMain - used
		start, between := 0.0, 0.0
		if autos > 0 && free > 0 {
			each := free / float64(autos)
			for i := range ln.items {
				it := &ln.items[i]
				if it.a0 {
					it.m0 += each
				}
				if it.a1 {
					it.m1 += each
				}
			}
		} else {
			jc := st.JustifyContent
			if reverse && (jc == AlignStart || jc == AlignNormal) {
				jc = AlignNormal
			}
			if reverse && row {
				// left and right are physical: mirrored with the positions
				jc = swapLR(jc)
			}
			start, between = distribute(jc, free, len(ln.items), false, true)
		}
		p := start
		for i := range ln.items {
			it := &ln.items[i]
			if i > 0 {
				p += mainGap + between
			}
			it.pos = p
			p += it.outerMain()
		}
		if reverse {
			for i := range ln.items {
				it := &ln.items[i]
				it.pos = containerMain - it.pos - it.outerMain()
			}
		}
	}
	// place
	b.hasBaseline, b.hasFirstBL = false, false
	aligned := false // the baseline is one its items share
	for li := range lines {
		ln := &lines[li]
		for i := range ln.items {
			it := &ln.items[i]
			if row {
				it.b.x = ox + it.pos + it.m0
				it.b.y = oy + it.cpos + it.c0
			} else {
				it.b.y = oy + it.pos + it.m0
				it.b.x = ox + it.cpos + it.c0
				if rtl {
					it.b.x = ox + cw - it.cpos - (it.cross + it.c0 + it.c1) + it.c0
				}
			}
			if li == 0 && (!b.hasFirstBL || it.hasBL && it.align == AlignBaseline && !aligned) {
				b.itemsBaseline(it.b)
				aligned = it.hasBL && it.align == AlignBaseline
			}
		}
	}
	if hasDefH {
		b.H = defH
	} else if h, ok := b.containedSize(1); ok {
		b.H = b.clampH(h+b.bpV(), c.cbH) // size containment
	} else if row {
		b.H = b.clampH(containerCross+b.bpV(), c.cbH)
	} else {
		b.H = b.clampH(containerMain+b.bpV(), c.cbH)
	}
	// abs-pos children: placed as the sole item in the content box
	// (css-flexbox-1 §4.1)
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			jc := st.JustifyContent
			if reverse && row {
				jc = swapLR(jc)
			}
			ia := itemAlign(x, st)
			fm, fc := alignFrac(jc), alignFrac(ia)
			if reverse {
				fm = 1 - fm
			}
			// (last baseline falls back to end, which wrap-reverse
			// doesn't flip)
			if st.FlexWrap == FlexWrapReverse && ia != AlignLastBaseline {
				fc = 1 - fc
			}
			if !row {
				if rtl {
					fc = 1 - fc
				}
				fm, fc = fc, fm
			}
			x.static = staticPos{x: ox, y: oy, set: true, w: cw, h: b.H - b.bpV(), fx: fm, fy: fc}
		}
	}
	if cap(items) > len(lc.flexItems) {
		lc.flexItems = items[:cap(items)]
	}
}

// itemsBaseline gives a flex or grid container the baseline of its item ib.
func (b *Box) itemsBaseline(ib *Box) {
	v, ok := firstBaseline(ib)
	if !ok {
		v = ib.H
	}
	b.firstBL, b.hasFirstBL = ib.y+v, true
	b.baseline, b.hasBaseline = b.firstBL, true
}

// distribute returns the offset of the first of n things and the extra
// space between them for a justify/align-content value and free space.
func distribute(a Align, free float64, n int, content, wrap bool) (start, between float64) {
	switch a {
	case AlignEnd, AlignRight:
		return free, 0
	case AlignCenter:
		return free / 2, 0
	case AlignSpaceBetween:
		if n > 1 && free > 0 {
			return 0, free / float64(n-1)
		}
		return 0, 0
	case AlignSpaceAround:
		if n > 0 && free > 0 {
			return free / float64(n) / 2, free / float64(n)
		}
		if free < 0 {
			return free / 2, 0
		}
	case AlignSpaceEvenly:
		if n > 0 && free > 0 {
			return free / float64(n+1), free / float64(n+1)
		}
		if free < 0 {
			return free / 2, 0
		}
	}
	return 0, 0
}

// crossAuto reports whether an item's cross size is auto.
func (lc *lctx) crossAuto(b *Box, row bool) bool {
	if row {
		return b.Style.Height.IsAuto()
	}
	return b.Style.Width.IsAuto()
}

func itemAlign(b *Box, container *Style) Align {
	a := b.Style.AlignSelf
	if a == AlignAuto {
		a = container.AlignItems
	}
	switch a {
	case AlignNormal:
		return AlignStretch
	case AlignLeft:
		return AlignStart
	case AlignRight:
		return AlignEnd
	case AlignSelfStart, AlignSelfEnd:
		// a column's cross axis is the inline one: the item's own start is
		// the container's cross start when their directions agree
		col := container.FlexDirection == FlexColumn || container.FlexDirection == FlexColumnReverse
		if col && b.Style.RTL != container.RTL {
			if a == AlignSelfStart {
				return AlignEnd
			}
			return AlignStart
		}
		if a == AlignSelfStart {
			return AlignStart
		}
		return AlignEnd
	}
	return a
}

// flexBase computes an item's flex base size and hypothetical main size.
func (lc *lctx) flexBase(it *flexItem, ib *Box, row bool, cw, ch, availMain, crossAvail float64, cst *Style) {
	st := ib.Style
	ib.edges(cw)
	*it = flexItem{b: ib, grow: st.FlexGrow, shrink: st.FlexShrink, align: itemAlign(ib, cst)}
	if row {
		it.m0, it.m1 = ib.Margin[Left], ib.Margin[Right]
		it.a0, it.a1 = st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
		it.c0, it.c1 = ib.Margin[Top], ib.Margin[Bottom]
		it.ac0, it.ac1 = st.Margin[Top].IsAuto(), st.Margin[Bottom].IsAuto()
	} else {
		it.m0, it.m1 = ib.Margin[Top], ib.Margin[Bottom]
		it.a0, it.a1 = st.Margin[Top].IsAuto(), st.Margin[Bottom].IsAuto()
		it.c0, it.c1 = ib.Margin[Left], ib.Margin[Right]
		it.ac0, it.ac1 = st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
	}
	mainBase := cw
	if !row {
		mainBase = ch // (not the container's maximum: css-flexbox-1 §9.2)
	}
	toBorder := ib.toBorderW
	if !row {
		toBorder = ib.toBorderH
	}
	base, ok := 0.0, false
	ratioMain := -1.0 // the main size the cross size gives through the ratio
	basis := st.FlexBasis
	if basis.Kind == LengthFixed {
		if v, ok2 := basis.Resolve(mainBase); ok2 {
			base, ok = toBorder(v), true
		}
	}
	if basis.Kind == LengthAuto {
		if row {
			if base, ok = mainSpec(ib, true, cw, ch); !ok && st.Width.contentKeyword() && st.AspectRatio > 0 && st.Height.Fixed() {
				base, ok = lc.contentW(ib, st.Width, cw), true
			}
		} else {
			base, ok = ib.specH(ch)
		}
	}
	contentMain := func() float64 {
		if !row && basis.Kind == LengthFixed {
			// a percentage of an unknown height: the content's, whatever the
			// item's own height
			return lc.flexContentHeight(it, cw, ch)
		}
		if row {
			if ib.kind == kReplaced && ratioMain >= 0 && st.Width.IsAuto() {
				return ratioMain
			}
			if ib.kind == kReplaced {
				// sized into the available space: one with a ratio and no
				// natural size fills it (Chrome)
				return lc.measure(ib, cons{cbW: cw, cbH: ch, w: -1, h: -1, shrink: true, availW: cw}).w
			}
			_, mx := lc.usedIntrinsic(ib)
			return mx
		}
		w := -1.0
		if it.stretchesColumn(cst) {
			w = math.Max(0, cw-it.c0-it.c1)
			w = lc.clampContentW(ib, w, cw, w)
		}
		return lc.measure(ib, cons{cbW: cw, cbH: ch, w: w, h: -1, shrink: w < 0, availW: math.Max(0, cw)}).h
	}
	if row && ib.kind == kReplaced && st.Height.IsAuto() && it.stretchesRow(cst, ch) {
		// a replaced element with a ratio: its stretched height gives its
		// content width, whatever its flex basis
		if _, _, _, _, ratio := lc.sizing(ib); ratio > 0 {
			h := ib.clampH(math.Max(0, ch-it.c0-it.c1), ch)
			ratioMain = ib.clampW(math.Max(0, h-ib.bpV())*ratio+ib.bpH(), cw)
		}
	}
	if row && (!ok && basis.Kind == LengthAuto || ib.kind == kBlock) {
		h := -1.0
		if v, ok2 := ib.specH(ch); ok2 {
			h = ib.clampH(v, ch)
		} else if st.Height.IsAuto() && it.stretchesRow(cst, ch) {
			// stretched in a single-line container of definite height
			// (§9.8: definite)
			h = ib.clampH(math.Max(0, ch-it.c0-it.c1), ch)
		}
		if h >= 0 && !ok && basis.Kind == LengthAuto {
			// Transfer the definite cross size through a preferred
			// aspect ratio (§9.2.3 B).
			if w := lc.ratioW(ib, h, cw, ch); w >= 0 {
				base, ok, ratioMain = w, true, w
			}
		}
		// A percentage height can give a child's width through its aspect
		// ratio, and with it the flex basis and the automatic minimum
		// width of the item. The percentage resolves against the item's
		// definite content height.
		if h >= 0 && (ib.kind == kBlock || ib.kind == kFlex || ib.kind == kGrid) && !ib.wmRoot() && (st.Height.HasPct() || st.Height.IsAuto()) &&
			slices.ContainsFunc(ib.Children, func(b *Box) bool {
				return (b.anonymous || b.Style.Height.HasPct()) && !b.isOutOfFlow()
			}) {
			parent, height := lc.crossItem, lc.crossHeight
			lc.crossItem, lc.crossHeight = ib, math.Max(0, h-ib.bpV())
			defer func() { lc.crossItem, lc.crossHeight = parent, height }()
		}
	}
	if !ok {
		// A content-based item in an indefinite column has no definite
		// block size, unless an aspect ratio supplies it from the width.
		it.indefiniteH = !row && ch < 0 && !ib.orthogonal() && st.AspectRatio <= 0
		base = contentMain()
	}
	it.base = base
	// min and max main sizes
	minM, maxM := 0.0, math.Inf(1)
	var minL, maxL Length
	if row {
		minL, maxL = st.MinWidth, st.MaxWidth
	} else {
		minL, maxL = st.MinHeight, st.MaxHeight
	}
	refMain := cw
	if !row {
		refMain = ch
	}
	// content keywords: the content's size (in the block axis, the
	// content height, css-sizing-3 §3.1)
	contentKW := func(l Length) float64 {
		if row {
			return lc.contentW(ib, l, availMain-it.m0-it.m1)
		}
		return lc.flexContentHeight(it, cw, ch)
	}
	if maxL.contentKeyword() {
		maxM = contentKW(maxL)
	} else if v, ok := maxL.Resolve(refMain); ok {
		maxM = toBorder(v)
	}
	if minL.contentKeyword() {
		minM = contentKW(minL)
	} else if v, ok := minL.Resolve(refMain); ok {
		minM = toBorder(v)
	} else if minL.IsAuto() && !st.isScrollContainer() {
		// the automatic minimum size: the content size, no larger than a
		// specified size
		var content float64
		if row {
			if ib.kind == kReplaced {
				content = ib.bpH()
				if ratioMain >= 0 {
					content = ratioMain
				} else if _, _, hasW, _, ratio := lc.sizing(ib); ratio > 0 && st.Width.IsAuto() &&
					(!hasW || ch >= 0 && (st.MaxHeight.HasPct() || st.MinHeight.HasPct())) {
					content = lc.measure(ib, cons{cbW: cw, cbH: ch, w: -1, h: -1, shrink: true, availW: cw}).w
				} else if !st.Width.HasPct() {
					content += lc.replacedIntrinsicW(ib)
				}
			} else {
				content, _ = lc.contentIntrinsic(ib)
				// a ratio box's min-content size includes the size its
				// cross size gives (Chrome)
				content = math.Max(content, ratioMain)
			}
		} else {
			if ok && basis.Kind != LengthAuto || ok {
				// a definite basis: the content height still bounds it
			}
			content = lc.flexContentHeight(it, cw, ch)
		}
		if spec, ok := mainSpec(ib, row, cw, ch); ok {
			content = math.Min(content, spec)
		} else if row && st.Width.contentKeyword() && st.AspectRatio > 0 && st.Height.Fixed() {
			content = math.Min(content, base)
		}
		minM = math.Min(content, maxM)
	}
	it.minM, it.maxM = minM, maxM
	it.hypo = math.Max(minM, math.Min(base, maxM))
}

// stretchesColumn reports whether it, an item of a column container styled
// cst, is as wide as the container: those of a wrapping container are as
// wide as their line, which their content widths give.
func (it *flexItem) stretchesColumn(cst *Style) bool {
	return cst.FlexWrap == FlexNoWrap && it.align == AlignStretch && it.b.Style.Width.IsAuto() && !it.ac0 && !it.ac1
}

// stretchesRow reports whether an item of auto height is as high as its
// row's container, cst, whose content height ch is definite: stretched on
// the only line (css-flexbox-1 §9.8).
func (it *flexItem) stretchesRow(cst *Style, ch float64) bool {
	return ch >= 0 && cst.FlexWrap == FlexNoWrap && it.align == AlignStretch && !it.ac0 && !it.ac1
}

func mainSpec(b *Box, row bool, cw, ch float64) (float64, bool) {
	if row {
		return b.specW(cw)
	}
	return b.specH(ch)
}

// flexContentHeight returns the content height of a column item at its
// cross size.
func (lc *lctx) flexContentHeight(it *flexItem, cw, ch float64) float64 {
	ib := it.b
	w := -1.0
	if it.align == AlignStretch && ib.Style.Width.IsAuto() && !it.ac0 && !it.ac1 {
		w = math.Max(0, cw-it.c0-it.c1)
		w = lc.clampContentW(ib, w, cw, w)
	}
	// A ratio gives the item a preferred height, but resolving its
	// children's percentages against it here can hide taller intrinsic
	// content from the automatic minimum. Resolve them after flexing.
	return lc.measure(ib, cons{
		cbW: cw, cbH: -1, w: w, h: -1, shrink: w < 0, availW: math.Max(0, cw),
		ignoreH: true, indefiniteH: ib.Style.AspectRatio > 0,
	}).h
}

// resolveFlexible distributes free space on a line (css-flexbox-1 §9.7).
func resolveFlexible(items []flexItem, avail, gap float64) {
	if len(items) == 0 {
		return
	}
	used := gap * float64(len(items)-1)
	for i := range items {
		it := &items[i]
		used += it.outerHypo()
	}
	growing := avail-used > 0
	for i := range items {
		it := &items[i]
		it.main = it.hypo
		it.frozen = false
		if growing && (it.grow == 0 || it.base > it.hypo) || !growing && (it.shrink == 0 || it.base < it.hypo) {
			it.frozen = true
		}
		if math.IsInf(avail, 1) {
			it.frozen = true
		}
	}
	initialFree := 0.0
	first := true
	for iter := 0; iter < 20; iter++ {
		free := avail - gap*float64(len(items)-1)
		sumF := 0.0
		unfrozen := 0
		for i := range items {
			it := &items[i]
			if it.frozen {
				free -= it.main + it.m0 + it.m1
			} else {
				free -= it.base + it.m0 + it.m1
				unfrozen++
				if growing {
					sumF += it.grow
				} else {
					sumF += it.shrink
				}
			}
		}
		if unfrozen == 0 {
			break
		}
		if first {
			initialFree = free
			first = false
		}
		if sumF < 1 {
			if v := initialFree * sumF; math.Abs(v) < math.Abs(free) {
				free = v
			}
		}
		if growing {
			for i := range items {
				it := &items[i]
				if !it.frozen && sumF > 0 {
					it.main = it.base + free*it.grow/sumF
				}
			}
		} else {
			sumScaled := 0.0
			for i := range items {
				it := &items[i]
				if !it.frozen {
					sumScaled += it.shrink * it.base
				}
			}
			for i := range items {
				it := &items[i]
				if !it.frozen {
					if sumScaled > 0 {
						it.main = it.base + free*(it.shrink*it.base)/sumScaled
					} else {
						it.main = it.base
					}
				}
			}
		}
		total := 0.0
		for i := range items {
			it := &items[i]
			if it.frozen {
				continue
			}
			clamped := math.Max(it.minM, math.Min(it.main, it.maxM))
			total += clamped - it.main
		}
		for i := range items {
			it := &items[i]
			if it.frozen {
				continue
			}
			clamped := math.Max(it.minM, math.Min(it.main, it.maxM))
			switch {
			case total == 0:
				it.main = clamped
				it.frozen = true
			case total > 0 && clamped > it.main, total < 0 && clamped < it.main:
				it.main = clamped
				it.frozen = true
			}
		}
	}
	for i := range items {
		it := &items[i]
		if it.main < 0 {
			it.main = 0
		}
	}
}

// flexCross measures an item at its main size: its hypothetical cross
// size (§9.4).
func (lc *lctx) flexCross(it *flexItem, row bool, cw, ch float64, cst *Style) {
	ib := it.b
	if row {
		it.measured = lc.measure(ib, cons{cbW: cw, cbH: ch, w: it.main, h: -1})
		it.cross = it.measured.h
		return
	}
	w := -1.0
	if it.stretchesColumn(cst) {
		w = math.Max(0, cw-it.c0-it.c1)
		w = lc.clampContentW(ib, w, cw, w)
	}
	it.measured = lc.measure(ib, cons{cbW: cw, cbH: ch, w: w, h: it.main, indefiniteH: it.indefiniteH, shrink: w < 0, availW: math.Max(0, cw)})
	it.cross = it.measured.w
}

// flexIntrinsic returns a flex container's min- and max-content widths
// (content box).
func (lc *lctx) flexIntrinsic(b *Box) (float64, float64) {
	st := b.Style
	row := st.FlexDirection == FlexRow || st.FlexDirection == FlexRowReverse
	gap := st.ColumnGap.Or(0, 0)
	if st.ColumnGap.IsAuto() {
		gap = 0
	}
	mn, mx := 0.0, 0.0
	n := 0
	for _, ch := range flexOrder(b) {
		cmn, cmx := lc.intrinsic(ch)
		m := fixedM(ch.Style)
		if row {
			if v, ok := ch.Style.FlexBasis.Resolve(-1); ok && ch.Style.FlexBasis.Kind == LengthFixed && ch.Style.FlexGrow == 0 {
				border := func(v float64) float64 {
					if ch.Style.BoxSizing == BorderBox {
						return math.Max(v, fixedBP(ch.Style))
					}
					return v + fixedBP(ch.Style)
				}
				cmx = border(v)
				if v, ok := ch.Style.MaxWidth.Resolve(-1); ok {
					cmx = math.Min(cmx, border(v))
				}
				if minW := ch.Style.MinWidth; minW.Fixed() || minW.IsAuto() && ch.Style.isScrollContainer() {
					// (no automatic minimum: a percentage counts as 0)
					cmx = math.Max(cmx, border(minW.Or(-1, 0)))
					cmn = math.Min(cmn, cmx)
				} else {
					cmx = math.Max(cmn, cmx)
				}
			}
			if n > 0 {
				mx += gap
				if st.FlexWrap == FlexNoWrap {
					mn += gap
				}
			}
			mx += cmx + m
			if st.FlexWrap == FlexNoWrap {
				mn += cmn + m
			} else {
				mn = math.Max(mn, cmn+m)
			}
		} else {
			mn = math.Max(mn, cmn+m)
			mx = math.Max(mx, cmx+m)
		}
		n++
	}
	return mn, mx
}
