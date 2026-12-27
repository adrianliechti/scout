package layout

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// Tables (css-tables-3, as Blink lays them out): the grid of the cells,
// the columns' constraints from <col>s and cells, the table's width, the
// widths of its columns (table-layout auto and fixed), the heights of its
// rows and row groups, and its captions. Collapsed borders are in
// tableborders.go.

// tcell is a cell of the grid.
type tcell struct {
	b            *Box
	row, col     int
	rspan, cspan int
	fixedH       bool    // its height is a length
	fill         bool    // its content has percentages of its height (layoutCell)
	h            float64 // the height it needs
}

// tgroup is a row group: rows [first, first+n).
type tgroup struct {
	b        *Box
	first, n int
	h        float64
	pct      float64 // a percentage height, else 0
	body     bool    // a tbody (all that is no header or footer)
}

type trow struct {
	b           *Box
	first, n    int // its cells
	h           float64
	pct         float64 // the percentage height of it or its cells, else 0
	baseline    float64
	hasBL       bool // a cell is aligned to its baseline
	endBL       bool // baseline is measured from the row's end, which may move
	constrained bool // it or a cell has a height
	spanStart   bool // a cell spanning rows starts in it
	collapsed   bool // visibility: collapse
}

// tcol is a column: what <col>s and cells ask of its width.
type tcol struct {
	mn, mx      float64
	has         bool    // mn and mx are set
	pct         float64 // a percentage width, if isPct
	isPct       bool
	pctBP       float64 // what a percentage width comes on top of (fixed layout)
	constrained bool    // it has a width in px
	merged      bool    // only cells spanning columns make it: it has no width of its own
	collapsed   bool    // visibility: collapse
}

type tgrid struct {
	groups   []tgroup // in the order they are laid out: header, bodies, footer
	rows     []trow
	cells    []tcell
	ncols    int
	captions []*Box
	columns  []*Box // the column boxes of the table, and of its column groups
}

// tableBox is what a table's layout keeps of the table and its cells.
type tableBox struct {
	collapsed bool
	border    [4]float64 // half the collapsed borders, which its borders are
	// a table: the room captions take above and below its grid box
	capTop, capBottom float64
	// a table with collapsed borders: the borders, and where its rows and
	// columns are in its content box
	edges      *tableEdges
	rows, cols []span
	// the col and colgroup boxes of the table's columns, if it has any
	columns []columnBoxes
}

// clone returns a copy for the copies box returns of the boxes it has.
func (tb *tableBox) clone(box func(*Box) *Box) *tableBox {
	if tb == nil || tb.edges == nil && tb.columns == nil {
		return tb
	}
	c := *tb
	if c.edges != nil {
		e := *c.edges
		e.kinds = slices.Clone(e.kinds)
		for i := range e.kinds {
			e.kinds[i].box = box(e.kinds[i].box)
		}
		c.edges = &e
	}
	c.columns = slices.Clone(c.columns)
	for i, cb := range c.columns {
		c.columns[i] = columnBoxes{box(cb.col), box(cb.group)}
	}
	return &c
}

// columnBoxes are the boxes a column has: its col's and its colgroup's.
type columnBoxes struct{ col, group *Box }

// span is a stretch of a column: its start and size.
type span struct{ at, size float64 }

func (s span) end() float64 { return s.at + s.size }

// maxColspan and maxRowspan bound the spans (HTML).
const (
	maxColspan = 1000
	maxRowspan = 65534
)

func spanAttr(b *Box, k string, most int) int {
	if b.Node == nil {
		return 1
	}
	s := attr(b.Node, k)
	if s == "" {
		return 1
	}
	s = strings.TrimLeft(s, " \t\n\f\r+")
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	v, err := strconv.Atoi(s[:i])
	switch {
	case i == 0:
		return 1
	case err != nil || v > most:
		return most
	case v == 0 && k != "rowspan":
		return 1
	}
	return v
}

// tableGrid places the table's cells in rows and columns.
func (lc *lctx) tableGrid(b *Box) *tgrid {
	g := &tgrid{}
	var head, foot *Box
	var body []*Box
	for _, ch := range b.Children {
		switch {
		case ch.Style.Display == DisplayTableCaption:
			if ch.inFlow() {
				g.captions = append(g.captions, ch)
			}
		case ch.kind == kColumn:
			g.columns = append(g.columns, ch)
		case ch.kind == kRowGroup:
			switch {
			case ch.Style.Display == DisplayTableHeaderGroup && head == nil:
				head = ch
			case ch.Style.Display == DisplayTableFooterGroup && foot == nil:
				foot = ch
			default:
				body = append(body, ch)
			}
		}
	}
	var busy []int // by column: for how many more rows a cell above has it
	add := func(grp *Box, isBody bool) {
		tg := tgroup{b: grp, first: len(g.rows), body: isBody}
		for _, row := range grp.Children {
			if row.kind == kRow {
				tg.n++
			}
		}
		clear(busy)
		r := 0
		for _, row := range grp.Children {
			if row.kind != kRow {
				continue
			}
			tr := trow{b: row, first: len(g.cells), collapsed: row.Style.Visibility == Collapse}
			col := 0
			for _, cb := range row.Children {
				if cb.kind != kCell {
					continue
				}
				for col < len(busy) && busy[col] > 0 {
					col++
				}
				c := tcell{b: cb, row: len(g.rows), col: col, rspan: spanAttr(cb, "rowspan", maxRowspan), cspan: spanAttr(cb, "colspan", maxColspan)}
				if c.rspan == 0 || c.rspan > tg.n-r { // (0: to the end of the group)
					c.rspan = tg.n - r
				}
				cb.col = int32(col)
				col += c.cspan
				for len(busy) < col {
					busy = append(busy, 0)
				}
				for i := c.col; i < col; i++ {
					busy[i] = max(busy[i], c.rspan)
				}
				g.ncols = max(g.ncols, col)
				g.cells = append(g.cells, c)
			}
			tr.n = len(g.cells) - tr.first
			g.rows = append(g.rows, tr)
			for i := range busy {
				if busy[i] > 0 {
					busy[i]--
				}
			}
			r++
		}
		g.groups = append(g.groups, tg)
	}
	if head != nil {
		add(head, false)
	}
	for _, grp := range body {
		add(grp, true)
	}
	if foot != nil {
		add(foot, false)
	}
	return g
}

// columnBoxes returns the col and colgroup boxes of each column cells are
// in, nil without any.
func (g *tgrid) columnBoxes() []columnBoxes {
	var out []columnBoxes
	add := func(col, group *Box, n int) {
		for range min(n, g.ncols-len(out)) {
			out = append(out, columnBoxes{col, group})
		}
	}
	for _, cb := range g.columns {
		if cb.Style.Display != DisplayTableColumnGroup {
			add(cb, nil, spanAttr(cb, "span", maxColspan))
			continue
		}
		cols := false
		for _, ch := range cb.Children {
			if ch.kind == kColumn {
				add(ch, cb, spanAttr(ch, "span", maxColspan))
				cols = true
			}
		}
		if !cols {
			add(nil, cb, spanAttr(cb, "span", maxColspan))
		}
	}
	return out
}

func (g *tgrid) rowCells(r *trow) []tcell { return g.cells[r.first : r.first+r.n] }

func tableSpacing(b *Box) (float64, float64) {
	if b.Style.BorderCollapse {
		return 0, 0
	}
	return b.Style.BorderSpacingX, b.Style.BorderSpacingY
}

// tableFixed reports whether a table is laid out by table-layout: fixed,
// which one without a width is not.
func tableFixed(b *Box) bool {
	k := b.Style.Width.Kind
	return b.Style.TableFixed && (k == LengthFixed || k == LengthMinContent || k == LengthFitContent)
}

// inlineLimits returns the width, min-width and max-width of a column or
// cell with borders and padding bp, as border-box sizes (-1: none), and
// its percentage width (-1: none).
func inlineLimits(st *Style, bp float64) (w, lo, hi, pct float64) {
	px := func(l Length) float64 {
		v, ok := l.Resolve(-1)
		if !ok {
			return -1
		}
		if st.BoxSizing == BorderBox {
			return math.Max(v, bp)
		}
		return math.Max(0, v) + bp
	}
	of := func(l Length) float64 {
		if l.Kind == LengthFixed && l.Calc == nil && l.HasPct() && l.Px == 0 {
			return l.Pct
		}
		return -1
	}
	w, lo, hi = px(st.Width), px(st.MinWidth), px(st.MaxWidth)
	if hi >= 0 && lo > hi {
		hi = lo
	}
	// A percentage min-width does not give the column a percentage
	// width. Only width can do that, subject to max-width.
	pct = of(st.Width)
	if p := of(st.MaxWidth); pct >= 0 && p >= 0 {
		pct = math.Min(pct, p)
	}
	return w, lo, hi, pct
}

// bpIntrinsic returns the borders and non-percentage padding of a cell or
// table on the inline axis.
func (b *Box) bpIntrinsic() float64 {
	if tb := b.tb; tb != nil && tb.collapsed {
		w := tb.border[Left] + tb.border[Right]
		if b.kind != kTable {
			w += b.Style.Padding[Left].Or(0, 0) + b.Style.Padding[Right].Or(0, 0)
		}
		return w
	}
	return fixedBP(b.Style)
}

// tableColumns returns the constraints of the table's columns.
func (lc *lctx) tableColumns(b *Box, g *tgrid, fixed bool) []tcol {
	hs, _ := tableSpacing(b)
	cols := make([]tcol, 0, g.ncols)
	column := func(st *Style, def float64) tcol {
		w, lo, _, pct := inlineLimits(st, 0)
		if w < 0 {
			w = def
		}
		if lo >= 0 && w >= 0 {
			w = math.Max(w, lo)
		}
		c := tcol{mn: math.Max(lo, 0), mx: math.Max(w, 0), has: true, pct: math.Max(pct, 0), isPct: pct > 0, constrained: w >= 0,
			collapsed: st.Visibility == Collapse}
		if fixed {
			c.mn = math.Max(c.mn, c.mx)
			c.mx = c.mn
		}
		c.merged = !fixed && w <= 0 && !c.isPct
		return c
	}
	for _, cb := range g.columns {
		if cb.Style.Display != DisplayTableColumnGroup {
			c := column(cb.Style, -1)
			for range spanAttr(cb, "span", maxColspan) {
				cols = append(cols, c)
			}
			continue
		}
		grp := column(cb.Style, -1)
		def, any := -1.0, false
		if grp.constrained && !fixed {
			def = grp.mx
		}
		for _, ch := range cb.Children {
			if ch.kind != kColumn {
				continue
			}
			any = true
			c := column(ch.Style, def)
			c.collapsed = c.collapsed || grp.collapsed
			for range spanAttr(ch, "span", maxColspan) {
				cols = append(cols, c)
			}
		}
		if !any {
			for range spanAttr(cb, "span", maxColspan) {
				cols = append(cols, grp)
			}
		}
	}
	if !fixed {
		// columns no cell is in, and that ask for nothing, don't count
		for len(cols) > g.ncols && cols[len(cols)-1].merged {
			cols = cols[:len(cols)-1]
		}
	}
	for len(cols) < g.ncols {
		cols = append(cols, tcol{merged: !fixed})
	}
	// the cells': all of them, or those of the first row
	cells := g.cells
	if fixed {
		cells = nil
		if len(g.rows) > 0 {
			cells = g.rowCells(&g.rows[0])
		}
	}
	type spanning struct {
		col, n int
		c      tcol
	}
	var wide []spanning
	for i := range cells {
		cl := &cells[i]
		c := lc.cellColumn(cl.b, fixed)
		if cl.cspan > 1 {
			wide = append(wide, spanning{cl.col, cl.cspan, c})
			continue
		}
		cols[cl.col].encompass(c, fixed)
	}
	for _, w := range wide {
		if c := &cols[w.col]; c.merged {
			c.merged = false
		}
	}
	slices.SortStableFunc(wide, func(a, b spanning) int {
		if a.n != b.n {
			return a.n - b.n
		}
		return a.col - b.col
	})
	for _, w := range wide {
		over := cols[w.col:min(w.col+w.n, len(cols))]
		if fixed {
			spanFixed(over, w.c, hs)
		} else {
			spanAuto(over, w.c, hs)
		}
	}
	// percentages of more than 100 in all: a fixed layout scales them, an
	// automatic one lets the first have theirs
	total := 0.0
	for i := range cols {
		total += cols[i].pct
	}
	if total > 100 {
		left := 100.0
		for i := range cols {
			c := &cols[i]
			if fixed {
				c.pct *= 100 / total
				continue
			}
			c.pct = math.Max(0, math.Min(c.pct, left))
			left -= c.pct
		}
	}
	return cols
}

// cellColumn returns what a cell asks of its column.
func (lc *lctx) cellColumn(b *Box, fixed bool) tcol {
	bp := b.bpIntrinsic()
	w, lo, hi, pct := inlineLimits(b.Style, bp)
	c := tcol{has: true, pct: math.Max(pct, 0), isPct: pct >= 0, constrained: w >= 0}
	if fixed {
		if hi >= 0 {
			w = math.Min(w, hi)
		}
		c.mn, c.mx = math.Max(w, 0), math.Max(w, 0)
		if c.isPct && b.Style.BoxSizing != BorderBox {
			c.pctBP = bp
		}
		return c
	}
	mn, mx := lc.contentIntrinsic(b)
	c.mn = math.Max(mn, lo)
	if w >= 0 {
		mx = w
	}
	if hi >= 0 {
		mx, c.mn = math.Min(mx, hi), math.Min(c.mn, hi)
	}
	c.mx = math.Max(c.mn, mx)
	return c
}

// encompass makes a column satisfy what a cell in it asks.
func (c *tcol) encompass(o tcol, fixed bool) {
	if fixed && c.constrained {
		return // a <col>'s width comes before the cells'
	}
	c.merged = false
	if c.has {
		mn := c.mn
		c.mn = math.Max(mn, o.mn)
		// (in a column with a width, cells without one ask for their min
		// width at most)
		switch {
		case c.constrained && !o.constrained:
			c.mx = math.Max(c.mx, o.mn)
		case !c.constrained && o.constrained:
			c.mx = math.Max(mn, o.mx)
		default:
			c.mx = math.Max(c.mx, o.mx)
		}
	} else {
		c.mn, c.mx, c.has = o.mn, o.mx, true
	}
	c.pct, c.isPct = math.Max(c.pct, o.pct), c.isPct || o.isPct
	c.pctBP = math.Max(c.pctBP, o.pctBP)
	c.mx = math.Max(c.mx, c.mn)
	c.constrained = c.constrained || o.constrained
}

// spanFixed shares out what a cell spanning cols asks among them evenly.
func spanFixed(cols []tcol, o tcol, hs float64) {
	n := float64(len(cols))
	sp := hs * (n - 1)
	mn, mx := math.Max(0, o.mn-sp)/n, math.Max(0, o.mx-sp)/n
	for i := range cols {
		c := &cols[i]
		if c.constrained {
			continue
		}
		c.mn, c.mx, c.has = math.Max(c.mn, mn), math.Max(c.mx, mx), true
		c.pct, c.isPct = math.Max(c.pct, o.pct/n), c.isPct || o.isPct
		c.constrained = c.constrained || o.constrained
	}
}

// spanAuto shares out what a cell spanning cols asks among them.
func spanAuto(cols []tcol, o tcol, hs float64) {
	n := 0
	for i := range cols {
		if !cols[i].merged {
			n++
		}
	}
	sp := hs * float64(max(n-1, 0))
	mn, mx := math.Max(0, o.mn-sp), math.Max(0, o.mx-sp)
	if o.isPct {
		// the percentage its columns don't have goes to those without one
		have, maxs, without := 0.0, 0.0, 0
		for i := range cols {
			if c := &cols[i]; c.isPct {
				have += c.pct
			} else if !c.merged {
				without++
				maxs += c.mx
			}
		}
		if left := o.pct - have; left > 0 && without > 0 {
			for i := range cols {
				c := &cols[i]
				if c.isPct || c.merged {
					continue
				}
				if maxs > 0 {
					c.pct = left * c.mx / maxs
				} else {
					c.pct = left / float64(without)
				}
				c.isPct = true
			}
		}
	}
	sizes := distributeAuto(mn, cols)
	for i := range cols {
		cols[i].mn = math.Max(cols[i].mn, sizes[i])
	}
	sizes = distributeAuto(mx, cols)
	for i := range cols {
		c := &cols[i]
		c.mx, c.has = math.Max(math.Max(c.mn, c.mx), sizes[i]), true
	}
}

// distributeAuto gives the columns of an automatic layout their widths in
// target (css-tables-3 §3.9.3.4): between the guesses where all are at
// their min width, percentage columns at their percentage too, columns with
// a width at that, and all at their max width, the widths are interpolated;
// what is left past the last goes to the columns without a width, else to
// those with one, else to percentage columns.
func distributeAuto(target float64, cols []tcol) []float64 {
	var guess [4]float64 // min, percentage, specified, max
	var incr [4]float64
	pctW := func(c *tcol) float64 { return math.Max(c.mn, c.pct*target/100) }
	nPct, nFixed, nAuto := 0, 0, 0
	totPct, maxFixed, maxAuto := 0.0, 0.0, 0.0
	for i := range cols {
		c := &cols[i]
		if c.merged {
			continue
		}
		at := func(a, b, d, e float64) {
			guess[0], guess[1], guess[2], guess[3] = guess[0]+a, guess[1]+b, guess[2]+d, guess[3]+e
		}
		switch {
		case c.isPct:
			nPct++
			totPct += c.pct
			p := pctW(c)
			at(c.mn, p, p, p)
			incr[1] += p - c.mn
		case c.constrained:
			nFixed++
			maxFixed += c.mx
			at(c.mn, c.mn, c.mx, c.mx)
			incr[2] += c.mx - c.mn
		default:
			nAuto++
			maxAuto += c.mx
			at(c.mn, c.mn, c.mn, c.mx)
			incr[3] += c.mx - c.mn
		}
	}
	out := make([]float64, len(cols))
	k := 0
	for k < 4 && guess[k] < target-1e-6 {
		k++
	}
	share := 0.0 // of the increase to guess k
	if k > 0 && k < 4 && incr[k] > 0 {
		share = (target - guess[k-1]) / incr[k]
	}
	rest := target - guess[3]
	for i := range cols {
		c := &cols[i]
		if c.merged {
			continue
		}
		class, to := 3, c.mx
		switch {
		case c.isPct:
			class, to = 1, pctW(c)
		case c.constrained:
			class = 2
		}
		switch {
		case k < class:
			out[i] = c.mn
		case k == class:
			out[i] = c.mn + (to-c.mn)*share
		default:
			out[i] = to
		}
		if k < 4 {
			continue
		}
		of := func(v, total float64, n int) float64 {
			if total > 0 {
				return rest * v / total
			}
			return rest / float64(n)
		}
		switch {
		case nAuto > 0:
			if class == 3 {
				out[i] += of(c.mx, maxAuto, nAuto)
			}
		case nFixed > 0:
			if class == 2 {
				out[i] += of(c.mx, maxFixed, nFixed)
			}
		case nPct > 0:
			if class == 1 {
				out[i] += of(c.pct, totPct, nPct)
			}
		}
	}
	return out
}

// distributeFixed gives the columns of a fixed layout their widths in
// target: columns with a width get it, percentage columns their share, and
// the others what is left evenly. Without others the columns grow to fill
// the table; those with a width shrink where they don't fit.
func distributeFixed(target float64, cols []tcol) []float64 {
	out := make([]float64, len(cols))
	nPct, nFixed, nAuto, nRest := 0, 0, 0, 0
	totPct, totFixed, assigned := 0.0, 0.0, 0.0
	pctW := func(c *tcol) float64 { return math.Max(c.mn, c.pct*target/100+c.pctBP) }
	fixed := func(c *tcol) bool { return !c.isPct && c.constrained && c.mx > 0 }
	for i := range cols {
		switch c := &cols[i]; {
		case c.isPct:
			nPct++
			totPct += pctW(c)
		case fixed(c):
			nFixed++
			totFixed += c.mx
		default:
			nRest++
			if !c.constrained {
				nAuto++
			}
		}
	}
	if nFixed > 0 {
		scale, room := 1.0, math.Max(0, target-totPct)
		if totFixed < room && nAuto == 0 || totFixed > target {
			scale = room / totFixed
		}
		for i := range cols {
			if c := &cols[i]; fixed(c) {
				out[i] = c.mx * scale
				assigned += out[i]
			}
		}
	}
	if assigned >= target-1e-6 {
		return out
	}
	if nPct > 0 {
		scale, room := 1.0, target-assigned
		if totPct < room && nAuto == 0 || totPct > room {
			scale = -1
			if totPct > 0 {
				scale = room / totPct
			}
		}
		for i := range cols {
			if c := &cols[i]; c.isPct {
				out[i] = pctW(c) * scale
				if scale < 0 {
					out[i] = room / float64(nPct)
				}
				assigned += out[i]
			}
		}
	}
	if assigned >= target-1e-6 || nRest == 0 {
		return out
	}
	each := (target - assigned) / float64(nRest)
	for i := range cols {
		if c := &cols[i]; !c.isPct && !fixed(c) {
			out[i] = each
		}
	}
	return out
}

// tableSpaces is the border spacing around and between the columns.
func tableSpaces(hs float64, cols []tcol) float64 {
	n := 0
	for i := range cols {
		if !cols[i].merged {
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return hs * float64(n+1)
}

// tableMinMax returns the min- and max-content widths of the table's grid,
// less its borders and padding. pcts: percentages count in the latter.
func tableMinMax(cols []tcol, spaces float64, pcts bool) (mn, mx float64) {
	total, need, others := 0.0, 0.0, 0.0
	for i := range cols {
		c := &cols[i]
		mn += c.mn
		mx += c.mx
		if c.pct > 0 {
			total += c.pct
			need = math.Max(need, 100/c.pct*c.mx)
		} else {
			others += c.mx
		}
	}
	if total > 0 && pcts {
		if others > 0 {
			if total >= 100-1e-6 {
				need = math.Max(need, tableMaxWidth)
			} else {
				need = math.Max(need, 100/(100-total)*others)
			}
		}
		mx = math.Max(mx, need)
	}
	mx = math.Min(math.Max(mn, mx), tableMaxWidth)
	return mn + spaces, mx + spaces
}

// tableMaxWidth is the width of a table whose percentages leave no room
// for its other columns.
const tableMaxWidth = 1000000

// tablePercents reports whether the percentages of the table's columns
// count in its max-content width: not in a cell, or an item of a flex or
// grid container.
func tablePercents(b *Box) bool {
	for p := b.Parent; p != nil; p = p.Parent {
		switch p.kind {
		case kCell, kFlex, kGrid:
			return false
		}
	}
	return true
}

// tableIntrinsic returns the min- and max-content border-box widths of a
// table, whose width property counts unless ignoreWidth.
func (lc *lctx) tableIntrinsic(b *Box, ignoreWidth bool) (float64, float64) {
	st := b.Style
	g := lc.tableGrid(b)
	lc.collapseBorders(b, g)
	fixed := tableFixed(b)
	cols := lc.tableColumns(b, g, fixed)
	hs, _ := tableSpacing(b)
	bp := b.bpIntrinsic()
	mn, mx := tableMinMax(cols, tableSpaces(hs, cols), tablePercents(b))
	mn, mx = mn+bp, mx+bp
	for _, cap := range g.captions {
		cmn, _ := lc.intrinsic(cap)
		cmn += fixedM(cap.Style)
		mn, mx = math.Max(mn, cmn), math.Max(mx, cmn)
	}
	if fixed && st.Width.HasPct() {
		mx = tableMaxWidth
	}
	least := mn
	size := func(v float64) float64 {
		if st.BoxSizing == BorderBox {
			return math.Max(v, bp)
		}
		return v + bp
	}
	if w, ok := st.Width.Resolve(-1); ok && !ignoreWidth {
		mn, mx = size(w), size(w)
	}
	if v, ok := st.MaxWidth.Resolve(-1); ok {
		mn, mx = math.Min(mn, size(v)), math.Min(mx, size(v))
	}
	if v, ok := st.MinWidth.Resolve(-1); ok {
		mn, mx = math.Max(mn, size(v)), math.Max(mx, size(v))
	}
	return math.Max(mn, least), math.Max(mx, least)
}

func (lc *lctx) layoutTable(b *Box, c cons) {
	st := b.Style
	g := lc.tableGrid(b)
	lc.collapseBorders(b, g)
	if b.tb != nil {
		b.edges(c.cbW)
	}
	fixed := tableFixed(b)
	cols := lc.tableColumns(b, g, fixed)
	hs, vs := tableSpacing(b)
	spaces := tableSpaces(hs, cols)
	bp := b.bpH()
	mn, mx := tableMinMax(cols, spaces, true)
	mn, mx = mn+bp, mx+bp
	least := mn
	for _, cap := range g.captions {
		cmn, _ := lc.intrinsic(cap)
		cmn += fixedM(cap.Style)
		least, mx = math.Max(least, cmn), math.Max(mx, cmn)
	}
	// its width
	var W float64
	avail := c.availW
	if avail <= 0 {
		avail = c.cbW
	}
	avail -= b.mH()
	if c.w >= 0 {
		W = c.w
	} else if w, ok := b.specW(c.cbW); ok {
		W = lc.clampContentW(b, w, c.cbW, avail)
	} else {
		switch st.Width.Kind {
		case LengthMinContent:
			W = least
		case LengthMaxContent:
			W = mx
		default:
			W = math.Max(least, math.Min(avail, mx))
		}
		W = lc.clampContentW(b, W, c.cbW, avail)
	}
	W = math.Max(W, least)
	b.W = W
	if !b.inlineLevel && c.cbW >= 0 && c.w < 0 {
		ml, mr := st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
		free := c.cbW - W - b.mH()
		if ml && mr && free > 0 {
			b.Margin[Left] += free / 2
			b.Margin[Right] += free / 2
		} else if ml && free > 0 {
			b.Margin[Left] += free
		} else if !ml && !mr {
			webkitShift(b, free)
		}
	}
	// the columns
	innerW := W - bp
	var sizes []float64
	if fixed {
		sizes = distributeFixed(math.Max(0, innerW-spaces), cols)
	} else {
		sizes = distributeAuto(math.Max(0, innerW-spaces), cols)
	}
	at := make([]span, len(cols))
	x, end := hs, hs
	for i, w := range sizes {
		if cols[i].merged || cols[i].collapsed {
			at[i] = span{end, 0}
			continue
		}
		at[i] = span{x, w}
		end = x + w
		x = end + hs
	}
	gridW := 0.0 // of the columns, less the spacing around them
	if len(cols) > 0 {
		gridW = math.Max(0, end-hs)
	}
	// where a stretch of the grid is, right to left mirrored
	place := func(x, w float64) float64 {
		if st.RTL {
			return innerW - x - w
		}
		return x
	}
	cellSpan := func(cl *tcell) span {
		s := at[cl.col]
		for _, o := range at[cl.col+1 : min(cl.col+cl.cspan, len(at))] {
			if o.end() > s.end() {
				s.size = o.end() - s.at
			}
		}
		return s
	}

	// the captions, above and below the grid box
	bl, bt := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	y := 0.0
	placeCaption := func(cap *Box) {
		lc.layout(cap, cons{cbW: W, cbH: -1, w: -1, h: -1}, nil, 0, 0)
		cap.x = cap.Margin[Left]
		cap.y = y + cap.Margin[Top]
		y += cap.H + cap.mV()
	}
	for _, cap := range g.captions {
		if !cap.Style.CaptionBottom {
			placeCaption(cap)
		}
	}
	capTop := y

	// the rows
	tableH := -1.0 // the height the grid box is to have at least
	if h, ok := lc.tableHeight(b, c); ok {
		tableH = h
	}
	lc.tableRows(g, cellSpan, innerW, vs, !st.Height.IsAuto() || c.h >= 0)
	bpV := b.bpV()
	if tableH >= 0 {
		g.growGroups(tableH-bpV, vs)
	}

	// their places, and their cells'
	sp := vs
	rowX, rowW := hs, gridW
	if len(cols) == 0 || !slices.ContainsFunc(cols, func(c tcol) bool { return !c.merged }) {
		// (a table without columns has no spacing)
		sp, rowX, rowW = 0, 0, innerW
	}
	gy, removed := 0.0, false
	for gi := range g.groups {
		grp := &g.groups[gi]
		gb := grp.b
		gb.edges(innerW)
		gb.placed()
		gb.Margin, gb.Padding, gb.Border = [4]float64{}, [4]float64{}, [4]float64{}
		if grp.n > 0 {
			gy += sp
		}
		gb.x, gb.y, gb.W = bl+place(rowX, rowW), capTop+bt+gy, rowW
		ry := 0.0
		for i := grp.first; i < grp.first+grp.n; i++ {
			r := &g.rows[i]
			if r.collapsed {
				r.h = 0
			}
			r.b.placed()
			r.b.edges(innerW)
			r.b.Border = [4]float64{}
			r.b.x, r.b.y = 0, ry
			r.b.W, r.b.H = rowW, r.h
			if r.collapsed {
				removed = true
				if ry > 0 {
					r.b.y -= sp
				}
				continue
			}
			ry += r.h + sp
		}
		h := grp.h
		if grp.n > 0 {
			h = math.Max(0, ry-sp)
		}
		gb.H = h
		gy += h
	}
	for i := range g.cells {
		cl := &g.cells[i]
		r := &g.rows[cl.row]
		h := -vs
		for k := cl.row; k < cl.row+cl.rspan; k++ {
			if !g.rows[k].collapsed {
				h += g.rows[k].h + vs
			}
		}
		h = math.Max(0, h)
		s := cellSpan(cl)
		cl.b.x = place(s.at, s.size) - place(rowX, rowW)
		cl.b.y = 0
		lc.alignCell(cl, r, innerW, h)
	}
	gridH := gy
	if len(g.rows) > 0 {
		gridH += sp
	}
	lc.placeColumns(g, at, place, bl)
	H := bpV + gridH
	if tableH >= 0 && !removed {
		H = math.Max(H, tableH)
	}
	y = capTop + H
	for _, cap := range g.captions {
		if cap.Style.CaptionBottom {
			placeCaption(cap)
		}
	}
	b.H = y
	if capTop > 0 || y > capTop+H || len(g.columns) > 0 || b.tb != nil {
		if b.tb == nil {
			b.tb = &tableBox{}
		}
		b.tb.capTop, b.tb.capBottom, b.tb.columns = capTop, y-capTop-H, g.columnBoxes()
		if b.tb.collapsed {
			b.tb.cols, b.tb.rows = at, make([]span, len(g.rows))
			if st.RTL {
				for i := range at {
					at[i].at = innerW - at[i].end()
				}
			}
			for i := range g.rows {
				r := g.rows[i].b
				b.tb.rows[i] = span{r.Parent.y - capTop - bt + r.y, r.H}
			}
		}
	}
	b.hasBaseline, b.hasFirstBL = false, false
	if len(g.rows) > 0 {
		r := &g.rows[0]
		b.firstBL = r.b.Parent.y + r.b.y + r.baseline
		b.hasFirstBL = true
		b.baseline, b.hasBaseline = b.firstBL, true
	}
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			x.static = staticPos{x: bl, y: capTop + bt, set: true}
		}
	}
}

// tableHeight returns the border-box height the table's grid box has at
// least: its height and min-height, or what its container forces.
func (lc *lctx) tableHeight(b *Box, c cons) (float64, bool) {
	h, ok := lc.definiteH(b, c)
	if v, has := b.Style.MinHeight.Resolve(c.cbH); has && c.h < 0 {
		h, ok = math.Max(h, b.toBorderH(v)), true
	} else if b.Style.MinHeight.Kind == LengthStretch && c.h < 0 && c.cbH >= 0 {
		h, ok = math.Max(h, c.cbH-b.mV()), true
	}
	return h, ok
}

// tableRows lays out the cells and gives the rows and row groups the
// heights they need. known: the table has a height, which percentage
// heights in its cells can refer to.
func (lc *lctx) tableRows(g *tgrid, cellSpan func(*tcell) span, innerW, vs float64, known bool) {
	var wide []*tcell
	for gi := range g.groups {
		grp := &g.groups[gi]
		wide = wide[:0]
		pct := 0.0
		for i := grp.first; i < grp.first+grp.n; i++ {
			r := &g.rows[i]
			ascent, descent := math.Inf(-1), math.Inf(-1)
			fallback := math.Inf(1)
			cells := g.rowCells(r)
			for k := range cells {
				cl := &cells[k]
				cb := cl.b
				cl.fill = (known || !cb.Style.Height.IsAuto() && !cb.Style.Height.HasPct()) && pctHeights(cb)
				lc.layoutCell(cb, innerW, cellSpan(cl).size, cl.fill)
				h, ok := cb.Style.Height.Resolve(-1)
				if cl.fixedH = ok; ok {
					h = math.Max(cb.H, cb.toBorderH(h)) // (a minimum)
				} else {
					h = cb.H
				}
				if cl.rspan == 1 {
					r.h = math.Max(r.h, h)
					r.pct = math.Max(r.pct, percentHeight(cb.Style))
					r.constrained = r.constrained || cl.fixedH || r.pct > 0
				} else {
					r.spanStart = true
					wide = append(wide, cl)
				}
				cl.h = h
				if bl, ok := cb.cellBaseline(cb.H); ok {
					ascent = math.Max(ascent, bl)
					if cl.rspan > 1 {
						descent = math.Max(descent, 0)
					} else {
						descent = math.Max(descent, cb.H-bl)
					}
				}
				fallback = math.Min(fallback, cb.Border[Bottom]+cb.Padding[Bottom])
			}
			if v := percentHeight(r.b.Style); v > 0 {
				r.constrained = true
				r.pct = math.Max(r.pct, v)
			} else if h, ok := r.b.Style.Height.Resolve(-1); ok {
				r.constrained = true
				r.h = math.Max(r.h, h)
			}
			if !math.IsInf(ascent, -1) {
				r.hasBL, r.baseline = true, ascent
				r.h = math.Max(r.h, ascent+descent)
			} else if !math.IsInf(fallback, 1) {
				r.endBL, r.baseline = true, fallback
			}
			r.pct = math.Max(0, math.Min(r.pct, 100-pct))
			pct += r.pct
		}
		// (Blink measures the group before the cells spanning rows)
		rows := g.rows[grp.first : grp.first+grp.n]
		grp.h = rowsHeight(rows, vs)
		slices.SortStableFunc(wide, func(a, b *tcell) int { return a.rspan - b.rspan })
		for _, cl := range wide {
			growRows(g.rows[cl.row:cl.row+cl.rspan], cl.h, true, vs, -1)
		}
		if p := percentHeight(grp.b.Style); p > 0 {
			grp.pct = p
		} else if h, ok := grp.b.Style.Height.Resolve(-1); ok && h > grp.h {
			growRows(rows, h, false, vs, h)
			grp.h = h
		}
	}
	for i := range g.rows {
		if r := &g.rows[i]; r.endBL {
			r.baseline = math.Max(0, r.h-r.baseline)
		}
	}
}

// percentHeight is a percentage height, 0 for others.
func percentHeight(st *Style) float64 {
	if l := st.Height; l.Kind == LengthFixed && l.Calc == nil && l.HasPct() && l.Px == 0 {
		return l.Pct
	}
	return 0
}

// cellBaseline returns the baseline of a cell that is aligned by it, h
// high as its content makes it: that of its first line or, without one, the
// bottom of its content (CSS 2.1 §17.5.3).
func (b *Box) cellBaseline(h float64) (float64, bool) {
	if b.Style.AlignContent != AlignNormal {
		return 0, false
	}
	switch b.Style.VerticalAlign {
	case VATop, VAMiddle, VABottom:
		return 0, false
	}
	if b.orthogonal() {
		return 0, false
	}
	if bl, ok := firstBaseline(b); ok {
		return bl, true
	}
	return h - b.Border[Bottom] - b.Padding[Bottom], true
}

func rowsHeight(rows []trow, vs float64) float64 {
	h := 0.0
	for i := range rows {
		h += rows[i].h
	}
	if len(rows) > 1 {
		h += vs * float64(len(rows)-1)
	}
	return h
}

// growRows makes rows as high as want together, with the spacing between
// them: percentage rows up to their percentage of base (< 0: none), then,
// for a cell spanning them (span), the rows other than the first that
// cells spanning rows start in, else rows without a height, by the height
// they have, else empty rows, else all.
func growRows(rows []trow, want float64, span bool, vs, base float64) {
	if len(rows) == 0 {
		return
	}
	total := 0.0
	pctNeed := 0.0
	short := func(r *trow) float64 {
		if base < 0 || r.pct <= 0 {
			return 0
		}
		return math.Max(0, r.pct*base/100-r.h)
	}
	constrained := func(r *trow) bool { return r.constrained && (r.pct <= 0 || base >= 0) }
	nStart, nFree, nEmpty, nFreeEmpty := 0, 0, 0, 0
	freeH := 0.0
	for i := range rows {
		r := &rows[i]
		total += r.h
		pctNeed += short(r)
		if span && r.spanStart && i > 0 {
			nStart++
		}
		if r.h == 0 && short(r) == 0 {
			nEmpty++
			if !constrained(r) {
				nFreeEmpty++
			}
		} else if !constrained(r) {
			nFree++
			freeH += r.h
		}
	}
	left := want - vs*float64(len(rows)-1) - total
	if left <= 1e-6 {
		return
	}
	if pctNeed > 0 {
		give := math.Min(pctNeed, left)
		for i := range rows {
			if r := &rows[i]; short(r) > 0 {
				d := give * short(r) / pctNeed
				total += d
				r.h += d
			}
		}
		left -= give
		if left <= 1e-6 {
			return
		}
	}
	switch {
	case nStart > 0:
		for i := 1; i < len(rows); i++ {
			if rows[i].spanStart {
				rows[i].h += left / float64(nStart)
			}
		}
	case nFree > 0:
		for i := range rows {
			if r := &rows[i]; !constrained(r) && r.h > 0 {
				r.h += left * r.h / freeH
			}
		}
	case nEmpty > 0 && span && nEmpty == len(rows):
		rows[len(rows)-1].h += left
	case nEmpty > 0 && !span && (nEmpty == len(rows) || nFreeEmpty > 0):
		n := nEmpty
		if nFreeEmpty > 0 {
			n = nFreeEmpty
		}
		for i := range rows {
			if r := &rows[i]; r.h == 0 && (nFreeEmpty == 0 || !constrained(r)) {
				r.h += left / float64(n)
			}
		}
	default:
		for i := range rows {
			if r := &rows[i]; r.h > 0 {
				r.h += left * r.h / total
			}
		}
	}
}

// growGroups makes the row groups fill a grid as high as want: percentage
// groups up to their percentage, then the bodies, or all groups without
// one.
func (g *tgrid) growGroups(want, vs float64) {
	if len(g.groups) == 0 {
		return
	}
	room := want - vs*float64(len(g.groups)+1)
	total, need, bodies := 0.0, 0.0, false
	short := func(t *tgroup) float64 {
		if t.pct <= 0 {
			return 0
		}
		return math.Max(0, math.Min(t.pct, 100)*room/100-t.h)
	}
	for i := range g.groups {
		t := &g.groups[i]
		total += t.h
		need += short(t)
		bodies = bodies || t.body
	}
	left := room - total
	if left <= 1e-6 {
		return
	}
	add := make([]float64, len(g.groups))
	if need > 0 {
		give := math.Min(need, left)
		for i := range g.groups {
			add[i] = give * short(&g.groups[i]) / need
		}
		left -= give
	}
	if left > 1e-6 {
		// auto groups first, then those with a height
		for pass := range 3 {
			n, sum := 0, 0.0
			in := func(t *tgroup) bool {
				if bodies && !t.body {
					return false
				}
				fixed := t.b.Style.Height.Fixed()
				return pass == 0 && !fixed && t.pct == 0 || pass == 1 && fixed || pass == 2
			}
			for i := range g.groups {
				if t := &g.groups[i]; in(t) {
					n++
					sum += t.h
				}
			}
			if n == 0 {
				continue
			}
			for i := range g.groups {
				if t := &g.groups[i]; in(t) {
					if sum > 0 {
						add[i] += left * t.h / sum
					} else {
						add[i] += left / float64(n)
					}
				}
			}
			break
		}
	}
	for i := range g.groups {
		if t := &g.groups[i]; add[i] > 0 {
			t.h += add[i]
			growRows(g.rows[t.first:t.first+t.n], t.h, false, vs, t.h)
		}
	}
}

// pctHeights reports whether the height of a cell matters to its content:
// a child of it has a percentage height.
func pctHeights(b *Box) bool {
	for _, ch := range b.Children {
		if ch.isOutOfFlow() {
			continue
		}
		if ch.anonymous || ch.IsInline() {
			if ch.kind != kText && pctHeights(ch) {
				return true
			}
			continue
		}
		if st := ch.Style; st.Height.HasPct() || st.MinHeight.HasPct() || st.MaxHeight.HasPct() {
			return true
		}
	}
	return false
}

// childCbH is the height a child's percentages refer to in a container
// with one of cbH: while a cell whose height will be known is measured, a
// child that scrolls asks for no room for them (css-tables-3 §3.10).
func (lc *lctx) childCbH(b, ch *Box, cbH float64) float64 {
	if lc.measuring != nil && cbH < 0 && ch.Style.Height.HasPct() && scrolls(ch.Style) {
		for b.anonymous && b.kind == kBlock && b.Parent != nil {
			b = b.Parent
		}
		if b == lc.measuring {
			return 0
		}
	}
	return cbH
}

func scrolls(st *Style) bool {
	return st.OverflowY == OverflowAuto || st.OverflowY == OverflowScroll
}

// layoutCell lays out a cell of the width w for the height its content
// needs. fill: its content's percentage heights will refer to its own,
// when alignCell lays it out in it.
func (lc *lctx) layoutCell(cb *Box, cbW, w float64, fill bool) {
	c := cons{cbW: cbW, cbH: -1, w: w, h: -1, ignoreH: true}
	if !fill {
		lc.layout(cb, c, nil, 0, 0)
		return
	}
	outer := lc.measuring
	lc.measuring = cb
	lc.measure(cb, c)
	lc.measuring = outer
}

// alignCell gives a cell the height h of its rows and aligns its content
// in it.
func (lc *lctx) alignCell(cl *tcell, r *trow, cbW, h float64) {
	cb := cl.b
	if cl.fill {
		c := cons{cbW: cbW, cbH: -1, w: cb.W, h: h}
		if !cl.fixedH && math.Abs(h-cb.H) < 1e-6 {
			// (Blink keeps the layout that gave this height, in which
			// percentages are auto)
			c.h, c.ignoreH = -1, true
		}
		outer := lc.measuring
		lc.measuring = nil
		if c.h < 0 {
			lc.measuring = cb
		}
		lc.layout(cb, c, nil, 0, 0)
		lc.measuring = outer
	}
	bl, isBL := cb.cellBaseline(cb.cellH)
	free := math.Max(0, h-cb.cellH)
	across := cb.wmRoot() && cb.orthogonal()
	if across {
		free = h - cb.H
	}
	d := 0.0
	switch va := cb.Style.VerticalAlign; {
	case cb.Style.AlignContent != AlignNormal:
		// (it comes before vertical-align)
		d, _ = distribute(cb.Style.AlignContent, math.Max(0, free), 1, true, false)
	case va == VATop:
	case va == VAMiddle:
		d = free / 2
	case va == VABottom:
		d = free
	case isBL && r.hasBL && cb.cellH > cb.bpV():
		d = r.baseline - bl // (nothing to move without content)
	}
	if r.collapsed {
		d = 0
	}
	if across {
		// the table's block axis is the cell's inline axis
		if h != cb.H || d != 0 {
			cb.H = h
			cb.altered()
		}
		if cb.Style.WritingMode == SidewaysLR {
			d = -d
		}
		if d != 0 {
			shiftContentInline(cb, d)
		}
		return
	}
	cb.H = h
	if d != cb.cellD {
		shiftContent(cb, d-cb.cellD)
		cb.cellD = d
	}
	cb.baseline += d
	cb.firstBL += d
}

// placeColumns gives the boxes of columns and column groups the area of
// their columns, from x in the table, along the row groups that have a
// height.
func (lc *lctx) placeColumns(g *tgrid, at []span, place func(x, w float64) float64, x float64) {
	top, bottom := math.Inf(1), 0.0
	for i := range g.groups {
		if b := g.groups[i].b; b.H > 0 {
			top, bottom = math.Min(top, b.y), math.Max(bottom, b.y+b.H)
		}
	}
	// (absolute: from the table's corner)
	put := func(cb *Box, from, n int) {
		cb.placed()
		cb.edges(0)
		cb.Border = [4]float64{}
		cb.x, cb.y, cb.W, cb.H = 0, 0, 0, 0
		to := min(from+n, len(at))
		if from >= to || bottom <= top {
			return
		}
		if w := at[to-1].end() - at[from].at; w > 0 {
			cb.W, cb.H = w, bottom-top
		}
		cb.x, cb.y = x+place(at[from].at, cb.W), top
	}
	i := 0
	for _, cb := range g.columns {
		from := i
		if cb.Style.Display == DisplayTableColumnGroup {
			for _, ch := range cb.Children {
				if ch.kind == kColumn {
					n := spanAttr(ch, "span", maxColspan)
					put(ch, i, n)
					i += n
				}
			}
		}
		if i == from {
			i += spanAttr(cb, "span", maxColspan)
		}
		put(cb, from, i-from)
		for _, ch := range cb.Children {
			if ch.kind == kColumn {
				ch.x -= cb.x
				ch.y -= cb.y
			}
		}
	}
}

// shiftContentInline moves a block container's content along its
// inline axis by d (an orthogonal cell's vertical-align).
func shiftContentInline(b *Box, d float64) {
	for i := range b.Lines {
		b.Lines[i].rx += d
	}
	var walk func(p *Box)
	walk = func(p *Box) {
		for _, ch := range p.Children {
			if ch.IsInline() {
				for i := range ch.Frags {
					ch.Frags[i].rx += d
				}
				walk(ch)
			} else if !ch.isOutOfFlow() {
				ch.x += d
			}
		}
	}
	walk(b)
}

// placed clears what a layout as a block container left in a row group or
// row, which the table places and sizes, as it does in a box made anew: a
// table part split out of an inline is laid out as a block, and its box
// may be reused in a table after (Relayout).
func (b *Box) placed() {
	b.baseline, b.firstBL, b.hasBaseline, b.hasFirstBL = 0, 0, false, false
	b.hDef, b.cur, b.endStrut = false, nil, strut{}
}
