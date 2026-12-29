package layout

import (
	"image/color"
	"math"
)

// Collapsed borders (CSS 2.1 §17.6.2): the cells, rows, row groups,
// columns, column groups and the table meet at edges of the grid, and at
// each edge the most prominent of their borders is drawn, centred on it.
// The boxes on both sides of an edge give half its width.

// edge is a border at an edge of the grid, one of the kinds of tableEdges.
type edge uint32

// edgeKind is a border of a box.
type edgeKind struct {
	w    float64
	rank uint8 // of its style, where widths are equal; 255: hidden
	box  *Box
	side uint8
}

// tableEdges are the borders at the edges of a table's grid.
type tableEdges struct {
	rows, cols int
	kinds      []edgeKind // [0]: none
	h          []edge     // above row r at column c: r*cols + c, and below the last
	v          []edge     // before column c in row r: r*(cols+1) + c, and after the last
}

// blocked marks an edge inside a cell that spans rows or columns: it has no
// border.
const blocked = ^edge(0)

// borderRank orders the styles where widths are equal.
var borderRank = [...]uint8{BorderNone: 0, BorderHidden: 255, BorderInset: 1, BorderGroove: 2, BorderOutset: 3, BorderRidge: 4,
	BorderDotted: 5, BorderDashed: 6, BorderSolid: 7, BorderDouble: 8}

// kindOf returns the kind of a box's border on a side, 0 without one.
func (e *tableEdges) kindOf(b *Box, side int) edge {
	st := b.Style
	bs := st.BorderSt[side]
	if bs == BorderNone || bs != BorderHidden && st.Border[side] <= 0 {
		return 0
	}
	e.kinds = append(e.kinds, edgeKind{w: st.Border[side], rank: borderRank[bs], box: b, side: uint8(side)})
	return edge(len(e.kinds) - 1)
}

// more reports whether border a comes before b.
func (e *tableEdges) more(a, b edge) bool {
	if a == 0 || b == blocked {
		return false
	}
	if b == 0 {
		return true
	}
	x, y := &e.kinds[a], &e.kinds[b]
	switch {
	case y.rank == 255:
		return false
	case x.rank == 255:
		return true
	case x.w != y.w:
		return x.w > y.w
	}
	return x.rank > y.rank
}

func (e *tableEdges) put(at *edge, k edge) {
	if e.more(k, *at) {
		*at = k
	}
}

// around puts the borders of a box that covers rows [r0, r1) and columns
// [c0, c1).
func (e *tableEdges) around(b *Box, r0, r1, c0, c1 int, rtl bool) {
	if r0 >= r1 || c0 >= c1 {
		return
	}
	start, end := Left, Right
	if rtl {
		start, end = Right, Left
	}
	if k := e.kindOf(b, Top); k != 0 {
		for c := c0; c < c1; c++ {
			e.put(&e.h[r0*e.cols+c], k)
		}
	}
	if k := e.kindOf(b, Bottom); k != 0 {
		for c := c0; c < c1; c++ {
			e.put(&e.h[r1*e.cols+c], k)
		}
	}
	if k := e.kindOf(b, start); k != 0 {
		for r := r0; r < r1; r++ {
			e.put(&e.v[r*(e.cols+1)+c0], k)
		}
	}
	if k := e.kindOf(b, end); k != 0 {
		for r := r0; r < r1; r++ {
			e.put(&e.v[r*(e.cols+1)+c1], k)
		}
	}
}

// width is the width of the border at an edge.
func (e *tableEdges) width(k edge) float64 {
	if k == 0 || k == blocked || e.kinds[k].rank == 255 {
		return 0
	}
	return e.kinds[k].w
}

// edges finds the borders at the edges of the grid: a cell's comes before
// its row's where they are alike, then the row group's, the column's, the
// column group's and the table's, and the first cell's before the next's.
func (g *tgrid) edges(b *Box) *tableEdges {
	e := &tableEdges{rows: len(g.rows), cols: g.ncols, kinds: make([]edgeKind, 1, 16)}
	e.h = make([]edge, (e.rows+1)*e.cols)
	e.v = make([]edge, e.rows*(e.cols+1))
	rtl := b.Style.RTL
	for i := range g.cells {
		cl := &g.cells[i]
		r1, c1 := cl.row+cl.rspan, cl.col+cl.cspan
		e.around(cl.b, cl.row, r1, cl.col, c1, rtl)
		if cl.rspan == 1 && cl.cspan == 1 {
			continue
		}
		for r := cl.row; r < r1; r++ {
			for c := cl.col; c < c1; c++ {
				if r > cl.row {
					e.h[r*e.cols+c] = blocked
				}
				if c > cl.col {
					e.v[r*(e.cols+1)+c] = blocked
				}
			}
		}
	}
	for i := range g.rows {
		e.around(g.rows[i].b, i, i+1, 0, e.cols, rtl)
	}
	for i := range g.groups {
		grp := &g.groups[i]
		e.around(grp.b, grp.first, grp.first+grp.n, 0, e.cols, rtl)
	}
	col := 0
	type group struct {
		b     *Box
		c0, n int
	}
	var groups []group
	for _, cb := range g.columns {
		from := col
		one := func(b *Box) {
			n := spanAttr(b, "span", maxColspan)
			for i := col; i < min(col+n, e.cols); i++ {
				e.around(b, 0, e.rows, i, i+1, rtl)
			}
			col += n
		}
		if cb.Style.Display != DisplayTableColumnGroup {
			one(cb)
			continue
		}
		for _, ch := range cb.Children {
			if ch.kind == kColumn {
				one(ch)
			}
		}
		if col == from {
			col += spanAttr(cb, "span", maxColspan)
		}
		groups = append(groups, group{cb, from, col - from})
	}
	for _, gr := range groups {
		e.around(gr.b, 0, e.rows, min(gr.c0, e.cols), min(gr.c0+gr.n, e.cols), rtl)
	}
	e.around(b, 0, e.rows, 0, e.cols, rtl)
	return e
}

// collapseBorders gives the table and its cells their halves of the
// collapsed borders.
func (lc *lctx) collapseBorders(b *Box, g *tgrid) {
	if !b.Style.BorderCollapse {
		if b.tb != nil && b.tb.collapsed {
			b.tb = nil
		}
		for i := range g.cells {
			if cb := g.cells[i].b; cb.tb != nil {
				cb.setCollapsed(nil)
			}
		}
		return
	}
	e := g.edges(b)
	start, end := Left, Right
	if b.Style.RTL {
		start, end = Right, Left
	}
	for i := range g.cells {
		cl := &g.cells[i]
		var w [4]float64
		for c := cl.col; c < min(cl.col+cl.cspan, e.cols); c++ {
			w[Top] = math.Max(w[Top], e.width(e.h[cl.row*e.cols+c])/2)
			w[Bottom] = math.Max(w[Bottom], e.width(e.h[(cl.row+cl.rspan)*e.cols+c])/2)
		}
		for r := cl.row; r < cl.row+cl.rspan; r++ {
			w[start] = math.Max(w[start], e.width(e.v[r*(e.cols+1)+cl.col])/2)
			w[end] = math.Max(w[end], e.width(e.v[r*(e.cols+1)+cl.col+cl.cspan])/2)
		}
		cl.b.setCollapsed(&w)
	}
	// the table's: the widest on each side
	var w [4]float64
	if e.rows > 0 && e.cols > 0 {
		for c := range e.cols {
			w[Top] = math.Max(w[Top], e.width(e.h[c])/2)
			w[Bottom] = math.Max(w[Bottom], e.width(e.h[e.rows*e.cols+c])/2)
		}
		for r := range e.rows {
			w[start] = math.Max(w[start], e.width(e.v[r*(e.cols+1)])/2)
			w[end] = math.Max(w[end], e.width(e.v[r*(e.cols+1)+e.cols])/2)
		}
	} else {
		for i := range w {
			w[i] = b.Style.Border[i] / 2
		}
	}
	if b.tb == nil {
		b.tb = &tableBox{}
	}
	b.tb.collapsed, b.tb.border, b.tb.edges = true, w, e
}

// setCollapsed gives a cell its halves of the collapsed borders, nil for
// its own borders: a layout it has with others is forgotten.
func (b *Box) setCollapsed(w *[4]float64) {
	if w == nil {
		b.tb = nil
	} else {
		if b.tb != nil && b.tb.border == *w {
			return
		}
		b.tb = &tableBox{collapsed: true, border: *w}
	}
	b.cur, b.earlier, b.intrKey = nil, nil, 0
}

// hEdge is the edge above row r at column c, vEdge the one before column c
// in row r; none outside the grid.
func (e *tableEdges) hEdge(r, c int) edge {
	if c < 0 || c >= e.cols {
		return 0
	}
	return e.h[r*e.cols+c]
}

func (e *tableEdges) vEdge(r, c int) edge {
	if r < 0 || r >= e.rows {
		return 0
	}
	return e.v[r*(e.cols+1)+c]
}

// before reports whether the border b hides a where they cross: a wider
// one, one of a more prominent style or one of an earlier box; both are
// painted when they are the same box's.
func (e *tableEdges) before(b, a edge) bool {
	if e.width(b) == 0 {
		return false
	}
	x, y := &e.kinds[a], &e.kinds[b]
	switch {
	case x.w != y.w:
		return y.w > x.w
	case x.rank != y.rank:
		return y.rank > x.rank
	}
	return x.box != y.box && b < a
}

// rowBorders reports whether a table with collapsed borders has some above
// or in row r (or, r being the number of rows, below the last).
func (b *Box) rowBorders(r int) bool {
	e := b.tb.edges
	for c := range e.cols {
		if e.width(e.h[r*e.cols+c]) > 0 {
			return true
		}
	}
	for c := 0; r < e.rows && c <= e.cols; c++ {
		if e.width(e.v[r*(e.cols+1)+c]) > 0 {
			return true
		}
	}
	return false
}

// TableBorder is a collapsed border at an edge of a table's grid.
type TableBorder struct {
	Rect  Rect // its layout coordinates (as BorderBox)
	Side  int  // Top or Left: the direction it runs in
	Style BorderStyle
	Color color.NRGBA
}

// TableBorders calls f with the borders a display item of the kind
// ItemTableBorders paints, those above and in row r of a table with
// collapsed borders, in paint order (Blink's TablePainter).
func (b *Box) TableBorders(r int, f func(TableBorder)) {
	tb := b.tb
	if tb == nil || tb.edges == nil || r > tb.edges.rows || len(tb.rows) != tb.edges.rows || len(tb.cols) < tb.edges.cols {
		return
	}
	e := tb.edges
	wm := b.Style.WritingMode
	// where the lines of the grid are
	x := func(c int) float64 {
		s := tb.cols[min(c, e.cols-1)]
		if (c == e.cols) != b.Style.RTL {
			return s.end()
		}
		return s.at
	}
	y := func(r int) float64 {
		if r == e.rows {
			return tb.rows[r-1].end()
		}
		return tb.rows[r].at
	}
	ox := tb.border[Left]
	oy := tb.capTop + tb.border[Top]
	bb := b.BorderBox()
	side, hSide, vSide := wm.sides(), Top, Left
	if wm.Vertical() {
		hSide, vSide = Left, Top
	}
	var place func(k edge, along bool, at, from, to, di, db float64)
	paint := func(k edge, along bool, at, from, to float64) { place(k, along, at, from, to, 0, 0) }
	if sp := b.split; sp != nil {
		// a table in several columns: each part has its borders, and a
		// line between two rows in different ones ends the first and
		// starts the second
		segs, first := sp.cf.segs, sp.cf.at(sp.t)
		start := sp.t + oy
		paint = func(k edge, along bool, at, from, to float64) {
			in := func(i int, at, from, to float64) {
				place(k, along, at, from, to, segs[i].di-segs[first].di, segs[i].db-segs[first].db)
			}
			if along {
				i := max(first, sp.cf.at(start+at))
				if i > first && start+at < segs[i].from+breakEps {
					in(i-1, at, from, to)
				}
				in(i, at, from, to)
				return
			}
			for i := first; i < len(segs); i++ {
				lo, hi := start+from, start+to
				if i > first {
					lo = math.Max(lo, segs[i].from)
				}
				if i+1 < len(segs) {
					hi = math.Min(hi, segs[i+1].from)
				}
				if i+1 < len(segs) || i > first {
					hi = math.Min(hi, math.Max(segs[i].bottom, lo))
				}
				if hi > lo {
					in(i, at, lo-start, hi-start)
				}
			}
		}
	}
	place = func(k edge, along bool, at, from, to, di, db float64) {
		kd := &e.kinds[k]
		var q Rect
		if along {
			q.X, q.Y, q.W, q.H = physRect(wm, ox+math.Min(from, to), oy+at-kd.w/2, math.Abs(to-from), kd.w, bb.W, bb.H)
		} else {
			q.X, q.Y, q.W, q.H = physRect(wm, ox+at-kd.w/2, oy+from, kd.w, to-from, bb.W, bb.H)
		}
		dx, dy := physShift(wm, di, db)
		q.X, q.Y = q.X+bb.X+dx, q.Y+bb.Y+dy
		st := kd.box.Style
		s := side[kd.side]
		t := TableBorder{Rect: q, Side: vSide, Style: st.BorderSt[s], Color: st.BorderCol[s]}
		if along {
			t.Side = hSide
		}
		f(t)
	}
	// joint returns how far beyond the line an edge reaches where it meets
	// the edges a and b that cross it and o, its continuation (negative: it
	// ends before it)
	joint := func(k, o, a, b edge) float64 {
		w := math.Max(e.width(a), e.width(b)) / 2
		if e.before(o, k) || e.before(a, k) || e.before(b, k) {
			return -w
		}
		return w
	}
	dir := 1.0 // right to left, columns run the other way
	if b.Style.RTL {
		dir = -1
	}
	for c := 0; c <= e.cols; c++ {
		if r < e.rows {
			if k := e.vEdge(r, c); e.width(k) > 0 {
				j0 := joint(k, e.vEdge(r-1, c), e.hEdge(r, c-1), e.hEdge(r, c))
				j1 := joint(k, e.vEdge(r+1, c), e.hEdge(r+1, c-1), e.hEdge(r+1, c))
				if from, to := y(r)-j0, y(r+1)+j1; to > from {
					paint(k, false, x(c), from, to)
				}
			}
		}
		if c < e.cols {
			if k := e.hEdge(r, c); e.width(k) > 0 {
				j0 := joint(k, e.hEdge(r, c-1), e.vEdge(r-1, c), e.vEdge(r, c))
				j1 := joint(k, e.hEdge(r, c+1), e.vEdge(r-1, c+1), e.vEdge(r, c+1))
				if from, to := x(c)-dir*j0, x(c+1)+dir*j1; dir*(to-from) > 0 {
					paint(k, true, y(r), from, to)
				}
			}
		}
	}
}

// RowBorders returns the area the collapsed borders of a display item of
// the kind ItemTableBorders are in, in layout coordinates.
func (b *Box) RowBorders(r int) Rect {
	var out Rect
	some := false
	b.TableBorders(r, func(t TableBorder) {
		if some {
			out = out.Union(t.Rect)
		} else {
			out, some = t.Rect, true
		}
	})
	return out
}

// CollapsedBorders reports whether b is a table or cell whose borders are
// collapsed: painted by items of the kind ItemTableBorders.
func (b *Box) CollapsedBorders() bool { return b.tb != nil && b.tb.collapsed }

// UnderBorders reports whether b is a cell with collapsed borders painted
// after its table's borders, as a layer of its own: its background is
// painted in its padding box only.
func (b *Box) UnderBorders() bool {
	return b.kind == kCell && b.CollapsedBorders() && isLayer(b)
}

// HiddenCell reports whether b is a cell without content whose background,
// borders, shadows and outline empty-cells hides.
func (b *Box) HiddenCell() bool {
	if b.kind != kCell || !b.Style.HideEmptyCells || b.CollapsedBorders() || len(b.Lines) > 0 {
		return false
	}
	for _, ch := range b.Children {
		if !ch.Style.isOutOfFlow() && (ch.kind != kText || ch.H > 0) {
			return false
		}
	}
	return true
}

// CaptionInset returns the room captions take in a table's border box
// beside its grid, which has the table's background and borders; ok is
// false for other boxes.
func (b *Box) CaptionInset() (inset [4]float64, ok bool) {
	if b.kind != kTable || b.tb == nil || b.tb.capTop == 0 && b.tb.capBottom == 0 {
		return inset, false
	}
	return physSides(b.Style.WritingMode, [4]float64{Top: b.tb.capTop, Bottom: b.tb.capBottom}), true
}

// TablePart reports whether b is a row, row group, column or column group:
// its background is painted behind the cells it has (BehindCell).
func (b *Box) TablePart() bool {
	return b.kind == kRow || b.kind == kRowGroup || b.kind == kColumn
}

// BehindCell returns the boxes whose backgrounds are painted behind the
// cell b, where it is: its column group, column, row group and row (nil:
// none, or for other boxes).
func (b *Box) BehindCell() (parts [4]*Box) {
	if b.kind != kCell || b.Parent == nil || b.Parent.kind != kRow {
		return parts
	}
	parts[3] = b.Parent
	g := b.Parent.Parent
	if g == nil || g.kind != kRowGroup {
		return parts
	}
	parts[2] = g
	if t := g.Parent; t != nil && t.tb != nil && int(b.col) < len(t.tb.columns) {
		c := t.tb.columns[b.col]
		parts[0], parts[1] = c.group, c.col
	}
	return parts
}
