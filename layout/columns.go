package layout

import (
	"cmp"
	"math"
	"slices"
	"sort"
)

// Multi-column layout (css-multicol-1, css-break-3), as Chrome does it:
// the content is laid out in one column first, its thread; breaks between
// lines, boxes and rows, as high up as all fits in the columns there are,
// divide it, and absPass moves what comes after each to its column. The
// boxes keep their places in the thread, so their cached layouts stay
// theirs.

// colSeg is a part of the thread in one column (or that of a box spanning
// all of them).
type colSeg struct {
	from   float64 // where it starts in the thread, from the container's border edge
	di, db float64 // how far its content moves in the inline and block directions
	bottom float64 // the end of its column in the thread
	run    int     // the columns between two spanning boxes
	span   bool    // a spanning box
}

// columnFlow is what the layout of a multi-column container keeps of its
// columns.
type columnFlow struct {
	segs []colSeg
	// what its column rules need: the width of a column and the gap, and
	// where the rows of columns are
	colW, gap float64
	rows      []colRow
}

// colRow is a row of columns: where it is in the container's border box,
// and how many columns have content.
type colRow struct {
	top, h float64
	n      int
}

// at returns the part of the thread a position is in.
func (cf *columnFlow) at(t float64) int {
	i := len(cf.segs) - 1
	for i > 0 && cf.segs[i].from > t+0.01 {
		i--
	}
	return i
}

// splitBox is a box in several columns: its border box in each, in document
// coordinates.
type splitBox struct {
	pieces []Rect
	cf     *columnFlow
	t      float64 // where it starts in the thread
}

// breakUnit is a part of a thread no column may end in (its ends are
// allowed); soft: it only avoids that (break-inside: avoid).
type breakUnit struct {
	top, bottom float64
	soft        bool
	reach       float64 // the lowest end of the units up to it (thread.sort)
}

// thread is what breaking a run of a multi-column container's content
// needs to know of it.
type thread struct {
	units  []breakUnit
	gaps   [][2]float64 // between boxes: a column starts after them
	edges  []float64    // where content ends
	forced [][2]float64 // forced breaks: where, and where the next column starts
	end    float64      // where the last content ends
	// beside: in boxes beside others, which would break each for itself:
	// their lines go where the column ends
	beside int
}

const breakEps = 0.02

// avoid adds a part no column may end in.
func (th *thread) avoid(top, bottom float64, soft bool) {
	if bottom > top {
		th.units = append(th.units, breakUnit{top: top, bottom: bottom, soft: soft})
	}
}

// monolithic reports whether a box is never divided.
func (b *Box) monolithic() bool {
	if b.kind == kReplaced || b.Field != nil || b.IsScrollContainer() || b.Style.clips() || b.cols != nil || b.fs != 0 ||
		b.Style.Contain&(ContainSizeW|ContainSizeH) != 0 || b.Style.LineClamp > 0 || b.isOutOfFlow() || b.owm != b.Style.WritingMode {
		return true
	}
	return isButton(b)
}

// collect adds the content of the box b, whose border box starts at t in
// the thread.
func (th *thread) collect(b *Box, t float64) {
	end := t + b.H
	if b.monolithic() {
		th.avoid(t, end, false)
		th.edges = append(th.edges, end)
		th.end = math.Max(th.end, end)
		return
	}
	if b.Style.BreakInside == BreakAvoid {
		th.avoid(t, end, true)
	}
	top, bottom := b.Border[Top]+b.Padding[Top], b.Border[Bottom]+b.Padding[Bottom]
	first, last := math.Inf(1), math.Inf(-1) // the content's extent
	if b.inlineFC {
		n := len(b.Lines)
		for i := range b.Lines {
			ln := &b.Lines[i]
			lt, lb := t+ln.ry, t+ln.ry+ln.H
			first, last = math.Min(first, lt), math.Max(last, lb)
			th.avoid(lt, lb, false)
			th.edges = append(th.edges, lb)
			if i > 0 && th.beside == 0 && i != b.Style.orphans() && (i < b.Style.orphans() || n-i < b.Style.widows()) {
				th.avoid(lt-breakEps, lt+breakEps, false) // no break before it
			}
		}
		for _, ch := range b.Children {
			if ch.isFloat() {
				th.collect(ch, t+ch.y)
			}
		}
	} else {
		row := b.kind == kRow || b.kind == kGrid || b.kind == kFlex && (b.Style.FlexDirection == FlexRow || b.Style.FlexDirection == FlexRowReverse)
		if row {
			th.beside++
		}
		first, last = th.children(b, b.Children, t)
		if row {
			th.beside--
		}
	}
	if top > 0 && !math.IsInf(first, 1) {
		th.avoid(t, first+breakEps, false)
	}
	inner := end - bottom
	if bottom > 0 {
		if !math.IsInf(last, -1) && last >= inner-breakEps {
			inner = last - breakEps
		}
		th.avoid(inner, end, false)
	}
	if bottom > 0 || math.IsInf(last, -1) || !b.Style.Height.IsAuto() || !b.Style.MinHeight.IsAuto() {
		th.edges = append(th.edges, end)
		th.end = math.Max(th.end, end)
	} else {
		th.end = math.Max(th.end, last)
	}
}

// children adds in-flow children of a box that starts at t, and returns
// where the first starts and the last ends.
func (th *thread) children(p *Box, kids []*Box, t float64) (first, last float64) {
	first, last = math.Inf(1), math.Inf(-1)
	force := false
	var before *Box
	for _, ch := range kids {
		if ch.isOutOfFlow() || ch.IsInline() {
			continue
		}
		top := t + ch.y
		if ch.isFloat() {
			th.collect(ch, top)
			continue
		}
		if before != nil && top >= last-breakEps {
			th.gaps = append(th.gaps, [2]float64{last, top})
			switch {
			case force || ch.Style.BreakBefore == BreakForce:
				th.forced = append(th.forced, [2]float64{last, math.Max(last, top-math.Max(0, ch.Margin[Top]))})
			case before.Style.BreakAfter == BreakAvoid || ch.Style.BreakBefore == BreakAvoid:
				th.avoid(last-breakEps, top+breakEps, true)
			}
		}
		th.collect(ch, top)
		first, last = math.Min(first, top), math.Max(last, top+ch.H)
		force, before = ch.Style.BreakAfter == BreakForce, ch
	}
	return first, last
}

// sort orders what was collected, for unitAt and fill.
func (th *thread) sort() {
	slices.SortFunc(th.units, func(a, b breakUnit) int { return cmp.Compare(a.top, b.top) })
	reach := math.Inf(-1)
	for i := range th.units {
		reach = math.Max(reach, th.units[i].bottom)
		th.units[i].reach = reach
	}
	slices.Sort(th.edges)
	slices.SortFunc(th.gaps, func(a, b [2]float64) int { return cmp.Compare(a[1], b[1]) })
	slices.SortFunc(th.forced, func(a, b [2]float64) int { return cmp.Compare(a[0], b[0]) })
}

// unitAt returns the unit t is inside of; nil: a column may end at t.
func (th *thread) unitAt(t float64, soft bool) *breakUnit {
	i := sort.Search(len(th.units), func(i int) bool { return th.units[i].top+breakEps/2 >= t })
	for i--; i >= 0 && t < th.units[i].reach-breakEps/2; i-- {
		if u := &th.units[i]; t < u.bottom-breakEps/2 && (soft || !u.soft) {
			return u
		}
	}
	return nil
}

// colBreak is a break: where the column before it ends and the next one
// starts.
type colBreak struct{ at, next float64 }

// fill divides the thread from start on into columns h high. It returns
// the breaks, whether one divides what avoids it, and how much higher the
// columns would have to be at least for a break to come later.
func (th *thread) fill(start, h float64) (breaks []colBreak, bad bool, short float64) {
	short = math.Inf(1)
	forced := th.forced
	for len(breaks) < 10000 {
		limit := start + h
		for len(forced) > 0 && forced[0][1] <= start+breakEps {
			forced = forced[1:]
		}
		if len(forced) > 0 && forced[0][0] <= limit+breakEps {
			breaks = append(breaks, colBreak{forced[0][0], forced[0][1]})
			start = forced[0][1]
			continue
		}
		if th.end <= limit+breakEps {
			return breaks, bad, short
		}
		y, soft := limit, true
		for {
			for u := th.unitAt(y, soft); u != nil; u = th.unitAt(y, soft) {
				y = u.top
			}
			if y > start+breakEps {
				break
			}
			if y = limit; !soft {
				// nothing fits: the column overflows
				for u := th.unitAt(y, false); u != nil; u = th.unitAt(y, false) {
					y = u.bottom
				}
				break
			}
			soft, bad = false, true
		}
		// what would have to fit for the break to come later
		e := math.Inf(1)
		from := math.Max(limit, y) + breakEps
		for _, v := range th.edges[sort.SearchFloat64s(th.edges, from):] {
			if v > from && th.unitAt(v, true) == nil {
				e = v
				break
			}
		}
		if y > limit {
			e = math.Min(e, y)
		}
		short = math.Min(short, e-limit)
		next := y
		for i := sort.Search(len(th.gaps), func(i int) bool { return th.gaps[i][1] >= y-breakEps }); i < len(th.gaps) && th.gaps[i][0] <= y+breakEps; i++ {
			next = math.Max(next, th.gaps[i][1])
		}
		if next >= th.end-breakEps {
			return breaks, bad, short
		}
		breaks = append(breaks, colBreak{y, next})
		start = next
	}
	return breaks, bad, short
}

// balance returns the height n columns need to hold the thread from start,
// total long.
func (th *thread) balance(start, total float64, n int) float64 {
	// the content between forced breaks, each divided among some of the
	// columns
	type run struct{ h, cols float64 }
	var runs []run
	at := start
	for _, f := range th.forced {
		if f[1] > at {
			runs = append(runs, run{f[1] - at, 1})
			at = f[1]
		}
	}
	runs = append(runs, run{math.Max(0, start+total-at), 1})
	tallest := func() *run {
		best := &runs[0]
		for i := range runs {
			if runs[i].h/runs[i].cols > best.h/best.cols {
				best = &runs[i]
			}
		}
		return best
	}
	for i := len(runs); i < n; i++ {
		tallest().cols++
	}
	t := tallest()
	h := t.h / t.cols
	for i := range th.units {
		if u := &th.units[i]; !u.soft {
			h = math.Max(h, u.bottom-u.top)
		}
	}
	return math.Ceil(h*64-1e-6) / 64
}

// balanced returns the breaks that divide the end of the thread, from
// start, total long, evenly among up to n columns at most maxH high.
func (th *thread) balanced(start, total, maxH float64, n int) []colBreak {
	h := th.balance(start, total, n)
	for i := 0; ; i++ {
		h = math.Min(h, maxH)
		breaks, bad, short := th.fill(start, h)
		if len(breaks) < n && !bad || h >= maxH || math.IsInf(short, 1) || i > 200 {
			return breaks
		}
		h += math.Max(short, 1.0/64)
	}
}

// columnRows returns the height of a multi-column container's columns that
// column-height sets (-1: none), and whether those that don't fit side by
// side go to another row of columns, a gap below. The container's content
// box is cw wide and cbH high.
func (b *Box) columnRows(cw, cbH float64) (h float64, wrap bool, gap float64) {
	st := b.Style
	h, ok := st.ColumnHeight.Resolve(-1)
	if !ok {
		h = -1
	}
	if wrap = st.ColumnWrap == ColumnWrapOn || st.ColumnWrap == ColumnWrapAuto && ok; wrap && !ok {
		h = cbH
	}
	if h <= 0 {
		return h, false, 0
	}
	gap = st.FontSize // normal: 1em
	if !st.RowGap.IsAuto() {
		gap = math.Max(0, st.RowGap.Or(cbH, 0))
	}
	return h, wrap, gap
}

// layoutColumns lays out the content of a multi-column container in n
// columns colW wide with gaps between them, cw in all: balanced, or
// filled one after the other to the end of a definite height (cbH; -1:
// none) or a maximum one. It returns the height of the content.
func (lc *lctx) layoutColumns(b *Box, n int, colW, gap, cw, cbH, maxH float64) float64 {
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	limit := maxH
	if cbH >= 0 && (limit < 0 || cbH < limit) {
		limit = cbH
	}
	rowH, wrap, rowGap := b.columnRows(cw, cbH)
	if rowH >= 0 && !wrap && (limit < 0 || rowH < limit) {
		limit = rowH
	}
	cf := &columnFlow{colW: colW, gap: gap}
	kids := b.Children
	y := oy      // where it starts in the box
	rowTop := oy // and where its row of columns does
	// nextRow goes to the next row when h does not fit in this one.
	nextRow := func(h float64) {
		if wrap && y > rowTop+breakEps && y+h > rowTop+rowH+breakEps {
			rowTop += rowH + rowGap
			y = rowTop
		}
	}
	thread0 := oy // where the next run starts in the thread
	base := 0.0   // the start of the first column, right to left
	dir := 1.0
	if b.Style.RTL {
		base, dir = cw-colW, -1
	}
	run := func(kids []*Box, last bool) {
		nextRow(breakEps)
		all := b.Children
		b.Children = kids
		f := lc.newFloats()
		defer lc.release(f)
		total := lc.layoutBlockChildren(b, colW, cbH, f, ox, oy)
		b.Children = all
		total = math.Max(total, f.bottom()-oy)
		th := &thread{}
		th.children(b, kids, 0)
		th.sort()
		h := th.balance(oy, total, n)
		avail := math.Inf(1)
		if limit >= 0 {
			avail = math.Max(0, limit-(y-oy))
		}
		tail := -1.0 // the height of the last row, when something follows it
		var breaks []colBreak
		auto := last && cbH >= 0 && b.Style.ColumnFillAuto
		if auto {
			h = avail
			breaks, _, _ = th.fill(oy, h)
		} else {
			for i := 0; ; i++ {
				h = math.Min(h, avail)
				var bad bool
				var short float64
				breaks, bad, short = th.fill(oy, h)
				if len(breaks) < n && !bad || h >= avail || math.IsInf(short, 1) || i > 200 {
					break
				}
				h += math.Max(short, 1.0/64)
			}
		}
		if len(breaks) == 0 && auto {
			h = math.Min(h, total)
		}
		if wrap {
			// rows of columns, all as high (css-multicol-2): balancing
			// is for the last of them
			h = rowH - (y - rowTop)
			at := oy
			if breaks, _, _ = th.fill(oy, h); len(breaks) >= n && h < rowH {
				// (a spanning box took a part of the first)
				at = breaks[n-1].next
				rest, _, _ := th.fill(at, rowH)
				breaks = append(breaks[:n:n], rest...)
			}
			if k := len(breaks) / n * n; n > 1 && !(last && b.Style.ColumnFillAuto) {
				lastH := rowH
				if k > 0 {
					at = breaks[k-1].next
				} else {
					lastH = h
				}
				even := th.balanced(at, oy+total-at, lastH, n)
				breaks = append(breaks[:k:k], even...)
				if !last {
					// the next box follows the last row
					tail = 0
					for i := range len(even) + 1 {
						end := th.end
						if i < len(even) {
							end = even[i].at
						}
						tail = math.Max(tail, end-at)
						if i < len(even) {
							at = even[i].next
						}
					}
				}
			} else if n == 1 && !last {
				if len(breaks) > 0 {
					at = breaks[len(breaks)-1].next
				}
				tail = th.end - at
			}
		}
		rows := (len(breaks) + n) / n
		if wrap && rows == 1 && tail >= 0 {
			h = math.Min(h, tail)
		}
		d := thread0 - oy // how far the run is down the thread
		seg := colSeg{from: d, di: base, db: y - thread0, run: len(cf.rows)}
		if len(cf.segs) > 0 {
			seg.from = thread0
		}
		for k := range len(breaks) + 1 {
			if k > 0 {
				seg.from = breaks[k-1].next + d
				col := k
				if wrap {
					if col = k % n; col == 0 {
						rowTop += rowH + rowGap
						y, h = rowTop, rowH
						if tail >= 0 && k/n == rows-1 {
							h = math.Min(h, tail)
						}
					}
				}
				seg.di = base + dir*float64(col)*(colW+gap)
				seg.db = y - seg.from
			}
			seg.bottom = y + h - seg.db
			cf.segs = append(cf.segs, seg)
			if wrap && k%n == 0 {
				cf.rows = append(cf.rows, colRow{y, h, min(n, len(breaks)+1-k)})
			}
		}
		if !wrap {
			cf.rows = append(cf.rows, colRow{y, h, len(breaks) + 1})
		}
		if d != 0 {
			for _, ch := range kids {
				ch.y += d
				ch.static.y += d
			}
		}
		thread0 += total + 1
		y += h
	}
	from := 0
	var margin strut
	for i, ch := range kids {
		if ch.Style.ColumnSpanAll && ch.inFlow() && !ch.IsInline() {
			if from < i {
				run(kids[from:i], false)
			}
			from = i + 1
			lc.layout(ch, cons{cbW: cw, cbH: cbH, w: -1, h: -1}, nil, 0, 0)
			if from == i+1 && i > 0 && kids[i-1].Style.ColumnSpanAll {
				margin.add(ch.Margin[Top]) // it collapses with the spanner's before it
				y += margin.sum()
			} else {
				y += ch.Margin[Top]
			}
			nextRow(ch.H)
			ch.x, ch.y = ox+ch.Margin[Left], thread0
			ch.static.y = ch.y
			cf.segs = append(cf.segs, colSeg{from: thread0, db: y - thread0, bottom: thread0 + ch.H, run: -1, span: true})
			thread0 += ch.H + 1
			y += ch.H
			margin = strut{}
			margin.add(ch.Margin[Bottom])
			if i+1 == len(kids) || !kids[i+1].Style.ColumnSpanAll {
				y += ch.Margin[Bottom]
			}
		}
	}
	if from < len(kids) || from == 0 {
		run(kids[from:], true)
	}
	if len(cf.segs) > 0 {
		cf.segs[0].from = 0
	}
	b.cols = cf
	return y - oy
}

// columnsIntrinsic returns the min- and max-content widths of the content of
// a multi-column container from those of its columns' content.
func (b *Box) columnsIntrinsic(mn, mx float64) (float64, float64) {
	st := b.Style
	if !st.ColumnWidth.IsAuto() {
		w, _ := st.ColumnWidth.Resolve(-1)
		mn = math.Min(mn, w)
		mx = math.Max(mx, math.Max(mn, w))
	}
	if n := float64(st.ColumnCount); n > 0 {
		gap := (n - 1) * b.columnGap(0)
		mx = mx*n + gap
		if st.ColumnWidth.IsAuto() {
			mn = mn*n + gap
		}
	}
	return mn, mx
}

// placeColumns moves the content of a multi-column container b from the
// thread, where absPass placed it, to its columns.
func (b *Box) placeColumns() {
	for _, ch := range b.Children {
		if !ch.isOutOfFlow() && !ch.IsInline() {
			b.cols.place(b, ch, 0)
		}
	}
}

// physShift maps a move in the inline and block directions to a physical
// one.
func physShift(wm WritingMode, di, db float64) (dx, dy float64) {
	switch wm {
	case VerticalRL, SidewaysRL:
		return -db, di
	case VerticalLR:
		return db, di
	case SidewaysLR:
		return db, -di
	}
	return di, db
}

// threadPos returns where a part of the box p, at a physical rectangle
// relative to its border box, starts and ends in the block direction.
func (p *Box) threadPos(x, y, w, h float64) (from, to float64) {
	switch wm := p.Style.WritingMode; {
	case !wm.Vertical():
		return y, y + h
	case wm.FlowRL():
		return p.W - x - w, p.W - x
	}
	return x, x + w
}

// place moves a box that p has at t in the thread to its columns.
func (cf *columnFlow) place(p, b *Box, t float64) {
	from, to := p.threadPos(b.x, b.y, b.W, b.H)
	from, to = from+t, to+t
	k := cf.at(from)
	l := k
	for l+1 < len(cf.segs) && cf.segs[l+1].from < to-breakEps && cf.segs[l+1].run == cf.segs[k].run {
		l++
	}
	wm := p.Style.WritingMode
	move := func(k int) (float64, float64) { return physShift(wm, cf.segs[k].di, cf.segs[k].db) }
	dx, dy := move(k)
	if k == l || b.monolithic() {
		b.moveAll(dx, dy)
		return
	}
	sp := &splitBox{cf: cf, t: from}
	for i := k; i <= l; i++ {
		f, u := cf.segs[i].from, cf.segs[i].bottom
		if i == k {
			f = from
		}
		if i == l {
			u = to
		}
		u = math.Max(u, f)
		// its part from f to u, moved
		r := Rect{b.ax, b.ay + f - from, b.W, u - f}
		switch {
		case wm.Vertical() && wm.FlowRL():
			r = Rect{b.ax + to - u, b.ay, u - f, b.H}
		case wm.Vertical():
			r = Rect{b.ax + f - from, b.ay, u - f, b.H}
		}
		x, y := move(i)
		sp.pieces = append(sp.pieces, Rect{r.X + x, r.Y + y, r.W, r.H})
	}
	b.split = sp
	b.ax, b.ay = b.ax+dx, b.ay+dy
	if b.Marker != nil {
		b.Marker.move(dx, dy)
	}
	if !b.inlineFC {
		for _, ch := range b.Children {
			if !ch.isOutOfFlow() && !ch.IsInline() {
				cf.place(b, ch, from)
			}
		}
		return
	}
	moves := make([][2]float64, len(b.Lines))
	for i := range b.Lines {
		ln := &b.Lines[i]
		lf, _ := b.threadPos(ln.rx, ln.ry, ln.W, ln.H)
		moves[i][0], moves[i][1] = move(cf.at(from + lf + breakEps))
		ln.move(b, moves[i][0], moves[i][1])
	}
	var walk func(q *Box)
	walk = func(q *Box) {
		for _, ch := range q.Children {
			switch {
			case ch.IsInline():
				for i := range ch.Frags {
					if n := ch.Frags[i].Line; n < len(moves) {
						ch.Frags[i].move(moves[n][0], moves[n][1])
					}
				}
				walk(ch)
			case ch.isOutOfFlow():
			case ch.isFloat():
				cf.place(b, ch, from)
			default:
				// an atomic inline goes with the line its middle is on
				cf, ct := b.threadPos(ch.x, ch.y, ch.W, ch.H)
				at := 0
				for i := range b.Lines {
					if lf, _ := b.threadPos(b.Lines[i].rx, b.Lines[i].ry, b.Lines[i].W, b.Lines[i].H); lf <= (cf+ct)/2 {
						at = i
					}
				}
				if at < len(moves) {
					ch.moveAll(moves[at][0], moves[at][1])
				}
			}
		}
	}
	walk(b)
}

func (ln *Line) move(b *Box, dx, dy float64) {
	ln.X, ln.Y = ln.X+dx, ln.Y+dy
	if b.Style.WritingMode.Vertical() {
		ln.Baseline += dx
	} else {
		ln.Baseline += dy
	}
}

func (fr *Frag) move(dx, dy float64) {
	fr.X, fr.Y = fr.X+dx, fr.Y+dy
	d := dy
	if fr.Vertical {
		d = dx
	}
	fr.Baseline += d
}

func (mk *Marker) move(dx, dy float64) {
	mk.X, mk.Y = mk.X+dx, mk.Y+dy
	mk.BulletR.X, mk.BulletR.Y = mk.BulletR.X+dx, mk.BulletR.Y+dy
}

// moveAll moves a placed box and what it has, except for out-of-flow boxes,
// which are placed later.
func (b *Box) moveAll(dx, dy float64) {
	b.ax, b.ay = b.ax+dx, b.ay+dy
	for i := range b.Lines {
		b.Lines[i].move(b, dx, dy)
	}
	for i := range b.Frags {
		b.Frags[i].move(dx, dy)
	}
	if b.Marker != nil {
		b.Marker.move(dx, dy)
	}
	if b.split != nil {
		sp := *b.split
		sp.pieces = slices.Clone(sp.pieces)
		for i := range sp.pieces {
			sp.pieces[i].X += dx
			sp.pieces[i].Y += dy
		}
		b.split = &sp
	}
	for _, ch := range b.Children {
		if !ch.isOutOfFlow() {
			ch.moveAll(dx, dy)
		}
	}
}

// staticMove returns how far the static position of an out-of-flow box, at
// (x, y) in the box cont, is moved by the columns cont is in.
func staticMove(cont *Box, x, y float64) (dx, dy float64) {
	cf, t := cont.cols, 0.0
	if cf == nil {
		if cont.split == nil {
			return 0, 0
		}
		cf, t = cont.split.cf, cont.split.t
	}
	from, _ := cont.threadPos(x, y, 0, 0)
	s := cf.segs[cf.at(t+from)]
	dx, dy = physShift(cont.Style.WritingMode, s.di, s.db)
	if cont.split != nil {
		// (cont was moved with its first part)
		f := cf.segs[cf.at(t)]
		fx, fy := physShift(cont.Style.WritingMode, f.di, f.db)
		dx, dy = dx-fx, dy-fy
	}
	return dx, dy
}

// stitched returns the padding box of an absolutely positioned box's
// containing block in several columns as one: its parts one below the
// other; and back returns where a position in it is.
func (b *Box) stitched(r Rect) (_ Rect, back func(x, y float64) (float64, float64)) {
	ps := b.split.pieces
	h := 0.0
	for _, p := range ps {
		h += p.H
	}
	r.H += h - b.H
	return r, func(x, y float64) (float64, float64) {
		at := y - ps[0].Y
		for i, p := range ps {
			if at < p.H || i == len(ps)-1 {
				return x + p.X - ps[0].X, p.Y + at
			}
			at -= p.H
		}
		return x, y
	}
}

// Pieces returns the parts of the border box of a box in several columns,
// nil for others.
func (b *Box) Pieces() []Rect {
	if b.split == nil {
		return nil
	}
	return b.split.pieces
}

// Piece returns the i-th part of the border box of a box in several
// columns, and the whole box, not divided, where that part of it is there.
func (b *Box) Piece(i int) (part, whole Rect, ok bool) {
	ps := b.Pieces()
	if i >= len(ps) {
		return Rect{}, Rect{}, false
	}
	part = ps[i]
	whole = part
	vertical := b.Style.WritingMode.Vertical()
	for j, p := range ps {
		if vertical {
			if j != i {
				whole.W += p.W
			}
			if (j < i) != b.Style.WritingMode.FlowRL() && j != i {
				whole.X -= p.W
			}
			continue
		}
		if j != i {
			whole.H += p.H
		}
		if j < i {
			whole.Y -= p.H
		}
	}
	return part, whole, true
}

// PieceBox returns a box in several columns as if it were not divided, where
// its i-th part is, and the area of that part's decorations: as far as they
// go on its sides, up to its cut edges.
func (b *Box) PieceBox(i int) (*Box, Rect, bool) {
	part, whole, ok := b.Piece(i)
	if !ok {
		return b, Rect{}, false
	}
	c := *b
	c.split = nil
	c.ax, c.ay, c.W, c.H = whole.X, whole.Y, whole.W, whole.H
	const far = 1e5
	start, end := far, far
	if i > 0 {
		start = 0
	}
	if i < len(b.split.pieces)-1 {
		end = 0
	}
	if !b.Style.WritingMode.Vertical() {
		return &c, Rect{part.X - far, part.Y - start, part.W + 2*far, start + part.H + end}, true
	}
	if b.Style.WritingMode.FlowRL() {
		start, end = end, start
	}
	return &c, Rect{part.X - start, part.Y - far, start + part.W + end, part.H + 2*far}, true
}

// UsedHeight returns the height of b's border box: that of its parts in
// several columns together.
func (b *Box) UsedHeight() float64 {
	ps := b.Pieces()
	if ps == nil || b.Style.WritingMode.Vertical() {
		return b.H
	}
	h := 0.0
	for _, p := range ps {
		h += p.H
	}
	return h
}

// bounds returns the border box, or what its parts in several columns span.
func (b *Box) bounds() Rect {
	ps := b.Pieces()
	if ps == nil {
		return b.BorderBox()
	}
	r := ps[0]
	for _, p := range ps[1:] {
		r = r.Union(p)
	}
	return r
}

// ColumnRules calls f with the rules between the columns of a multi-column
// container: their rectangles in document coordinates.
func (b *Box) ColumnRules(f func(Rect)) {
	st := b.Style
	if b.cols == nil || st.ColumnRule.Style <= BorderHidden || st.ColumnRule.Width <= 0 {
		return
	}
	cf := b.cols
	w := st.ColumnRule.Width
	wm := st.WritingMode
	bb := b.BorderBox()
	inlineSize := bb.W
	if wm.Vertical() {
		inlineSize = bb.H
	}
	side := wm.sides()
	start, end := b.Border[side[Left]]+b.Padding[side[Left]], b.Border[side[Right]]+b.Padding[side[Right]]
	for _, r := range cf.rows {
		for k := 1; k < r.n; k++ {
			x := start + float64(k)*(cf.colW+cf.gap) - cf.gap/2 - w/2
			if st.RTL {
				x = inlineSize - end - float64(k)*(cf.colW+cf.gap) + cf.gap/2 - w/2
			}
			var q Rect
			q.X, q.Y, q.W, q.H = physRect(wm, x, r.top, w, r.h, bb.W, bb.H)
			q.X, q.Y = q.X+bb.X, q.Y+bb.Y
			f(q)
		}
	}
}
