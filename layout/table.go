package layout

import (
	"math"
	"strconv"
	"strings"
)

// Tables (CSS 2.1 §17, approximately): the automatic table layout with
// column widths from the cells' min- and max-content widths, colspan and
// rowspan, border-spacing, captions, row heights from the cells, and the
// cells' vertical-align.

type tcell struct {
	b            *Box
	row, col     int
	rspan, cspan int
	mn, mx       float64
	specW        float64
	hasSpec      bool
}

type tgrid struct {
	groups  []*Box // row groups in order (header first, footer last)
	rows    []*Box
	rowGrp  []*Box
	cells   []*tcell
	ncols   int
	caption []*Box
}

func spanAttr(b *Box, k string) int {
	if b.Node == nil {
		return 1
	}
	v, err := strconv.Atoi(strings.TrimSpace(attr(b.Node, k)))
	if err != nil || v < 1 {
		if k == "rowspan" && err == nil && v == 0 {
			return 1
		}
		return 1
	}
	if v > 1000 {
		v = 1000
	}
	return v
}

func (lc *lctx) tableGrid(b *Box) *tgrid {
	g := &tgrid{}
	var head, body, foot []*Box
	for _, ch := range b.Children {
		switch {
		case ch.Style.Display == DisplayTableCaption:
			g.caption = append(g.caption, ch)
		case ch.kind == kRowGroup:
			switch ch.Style.Display {
			case DisplayTableHeaderGroup:
				if len(head) == 0 {
					head = append(head, ch)
					continue
				}
			case DisplayTableFooterGroup:
				if len(foot) == 0 {
					foot = append(foot, ch)
					continue
				}
			}
			body = append(body, ch)
		}
	}
	g.groups = append(append(append(g.groups, head...), body...), foot...)
	occ := map[[2]int]bool{}
	r := 0
	for _, grp := range g.groups {
		for _, row := range grp.Children {
			if row.kind != kRow {
				continue
			}
			g.rows = append(g.rows, row)
			g.rowGrp = append(g.rowGrp, grp)
			col := 0
			for _, cb := range row.Children {
				if cb.kind != kCell {
					continue
				}
				for occ[[2]int{r, col}] {
					col++
				}
				c := &tcell{b: cb, row: r, col: col, rspan: spanAttr(cb, "rowspan"), cspan: spanAttr(cb, "colspan")}
				for i := 0; i < c.rspan; i++ {
					for j := 0; j < c.cspan; j++ {
						occ[[2]int{r + i, col + j}] = true
					}
				}
				col += c.cspan
				if col > g.ncols {
					g.ncols = col
				}
				g.cells = append(g.cells, c)
			}
			r++
		}
	}
	// rowspans past the last row end there
	for _, c := range g.cells {
		if c.row+c.rspan > len(g.rows) {
			c.rspan = maxInt(1, len(g.rows)-c.row)
		}
	}
	return g
}

func tableSpacing(b *Box) (float64, float64) {
	if b.Style.BorderCollapse {
		return 0, 0
	}
	return b.Style.BorderSpacingX, b.Style.BorderSpacingY
}

// columns computes the columns' min and max widths.
func (lc *lctx) tableColumns(b *Box, g *tgrid) (mins, maxs []float64) {
	hs, _ := tableSpacing(b)
	mins = make([]float64, g.ncols)
	maxs = make([]float64, g.ncols)
	cells := append([]*tcell(nil), g.cells...)
	// single-column cells first
	for pass := 0; pass < 2; pass++ {
		for _, c := range cells {
			if (c.cspan == 1) != (pass == 0) {
				continue
			}
			mn, mx := lc.intrinsic(c.b)
			if w, ok := c.b.Style.Width.Resolve(-1); ok {
				bw := w + fixedBP(c.b.Style)
				if c.b.Style.BoxSizing == BorderBox {
					bw = w
				}
				mn = math.Max(mn, bw)
				mx = math.Max(mn, bw)
			}
			if c.cspan == 1 {
				mins[c.col] = math.Max(mins[c.col], mn)
				maxs[c.col] = math.Max(maxs[c.col], mx)
				continue
			}
			end := minInt(c.col+c.cspan, g.ncols)
			curMn, curMx := hs*float64(end-c.col-1), hs*float64(end-c.col-1)
			for i := c.col; i < end; i++ {
				curMn += mins[i]
				curMx += maxs[i]
			}
			n := float64(end - c.col)
			if mn > curMn {
				for i := c.col; i < end; i++ {
					mins[i] += (mn - curMn) / n
				}
			}
			if mx > curMx {
				for i := c.col; i < end; i++ {
					maxs[i] += (mx - curMx) / n
				}
			}
		}
	}
	for i := range maxs {
		if maxs[i] < mins[i] {
			maxs[i] = mins[i]
		}
	}
	return mins, maxs
}

func (lc *lctx) tableIntrinsic(b *Box) (float64, float64) {
	g := lc.tableGrid(b)
	mins, maxs := lc.tableColumns(b, g)
	hs, _ := tableSpacing(b)
	sp := hs * float64(g.ncols+1)
	if g.ncols == 0 {
		sp = 0
	}
	mn, mx := sp, sp
	for i := range mins {
		mn += mins[i]
		mx += maxs[i]
	}
	if pct, _ := tablePercents(g, len(mins)); pct != nil {
		mx = math.Max(mx, tablePercentMax(maxs, pct)+sp)
	}
	for _, cap := range g.caption {
		cmn, _ := lc.intrinsic(cap)
		mn = math.Max(mn, cmn)
		mx = math.Max(mx, cmn)
	}
	return mn, mx
}

func (lc *lctx) layoutTable(b *Box, c cons) {
	st := b.Style
	g := lc.tableGrid(b)
	mins, maxs := lc.tableColumns(b, g)
	hs, vs := tableSpacing(b)
	sp := hs * float64(g.ncols+1)
	if g.ncols == 0 {
		sp = 0
	}
	sumMin, sumMax := sp, sp
	for i := range mins {
		sumMin += mins[i]
		sumMax += maxs[i]
	}
	pct, fixed := tablePercents(g, g.ncols)
	prefMax := sumMax // the max-content width, widened by percent columns
	if pct != nil {
		prefMax = math.Max(sumMax, tablePercentMax(maxs, pct)+sp)
	}
	bp := b.bpH()
	var W float64
	if c.w >= 0 {
		W = c.w
	} else if w, ok := b.specW(c.cbW); ok {
		W = math.Max(w, sumMin+bp)
	} else {
		avail := c.availW
		if avail <= 0 {
			avail = c.cbW
		}
		avail -= b.mH()
		W = math.Max(sumMin+bp, math.Min(avail, prefMax+bp))
	}
	W = b.clampW(W, c.cbW)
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
	// column widths
	avail := W - bp - sp
	cols := make([]float64, g.ncols)
	switch {
	case pct != nil && avail >= sumMin-sp:
		tablePercentLayout(cols, mins, maxs, pct, fixed, avail)
	case avail >= sumMax-sp && lc.tableDistribute(g, cols, mins, maxs, avail):
	case avail >= sumMax-sp:
		extra := avail - (sumMax - sp)
		tot := sumMax - sp
		for i := range cols {
			cols[i] = maxs[i]
			if tot > 0 {
				cols[i] += extra * maxs[i] / tot
			} else if g.ncols > 0 {
				cols[i] += extra / float64(g.ncols)
			}
		}
	case avail >= sumMin-sp:
		den := sumMax - sumMin
		for i := range cols {
			cols[i] = mins[i]
			if den > 0 {
				cols[i] += (maxs[i] - mins[i]) * (avail - (sumMin - sp)) / den
			}
		}
	default:
		copy(cols, mins)
	}
	colX := make([]float64, g.ncols+1)
	x := hs
	for i, w := range cols {
		colX[i] = x
		x += w + hs
	}
	colX[g.ncols] = x
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	innerW := W - bp
	// captions on top
	y := 0.0
	placeCaption := func(cap *Box) {
		lc.layout(cap, cons{cbW: innerW, cbH: -1, w: -1, h: -1}, nil, 0, 0)
		cap.x = ox + cap.Margin[Left]
		cap.y = oy + y + cap.Margin[Top]
		y += cap.H + cap.mV()
	}
	for _, cap := range g.caption {
		if !cap.Style.CaptionBottom {
			placeCaption(cap)
		}
	}
	gridTop := y
	// cells
	nrows := len(g.rows)
	rowH := make([]float64, nrows)
	for i, row := range g.rows {
		if h, ok := row.Style.Height.Resolve(-1); ok {
			rowH[i] = h
		}
	}
	cellW := func(c *tcell) float64 {
		end := minInt(c.col+c.cspan, g.ncols)
		return colX[end] - colX[c.col] - hs
	}
	for _, cl := range g.cells {
		lc.layout(cl.b, cons{cbW: innerW, cbH: -1, w: math.Max(0, cellW(cl)), h: -1}, nil, 0, 0)
		if cl.rspan == 1 {
			rowH[cl.row] = math.Max(rowH[cl.row], cl.b.H)
		}
	}
	for _, cl := range g.cells {
		if cl.rspan > 1 {
			end := minInt(cl.row+cl.rspan, nrows)
			cur := vs * float64(end-cl.row-1)
			for i := cl.row; i < end; i++ {
				cur += rowH[i]
			}
			if cl.b.H > cur && end > cl.row {
				rowH[end-1] += cl.b.H - cur
			}
		}
	}
	// a specified table height grows the rows
	gridH := vs
	for _, h := range rowH {
		gridH += h + vs
	}
	if nrows == 0 {
		gridH = 0
	}
	if h, ok := b.specH(c.cbH); ok {
		need := h - b.bpV() - gridH - y
		if need > 0 && nrows > 0 {
			for i := range rowH {
				rowH[i] += need / float64(nrows)
			}
			gridH += need
		}
	}
	rowY := make([]float64, nrows+1)
	ry := vs
	for i, h := range rowH {
		rowY[i] = ry
		ry += h + vs
	}
	rowY[nrows] = ry
	// row groups and rows
	for _, grp := range g.groups {
		grp.edges(innerW)
		first, last := -1, -1
		for i := range g.rows {
			if g.rowGrp[i] == grp {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		grp.placed()
		grp.Margin, grp.Padding, grp.Border = [4]float64{}, [4]float64{}, [4]float64{}
		grp.x, grp.W = ox, innerW
		if first < 0 {
			grp.y, grp.H = oy+gridTop, 0
			continue
		}
		grp.y = oy + gridTop + rowY[first]
		grp.H = rowY[last] + rowH[last] - rowY[first]
		for i := first; i <= last; i++ {
			row := g.rows[i]
			row.placed()
			row.edges(innerW)
			row.x, row.y = colX[0]-hs+hs, rowY[i]-rowY[first]
			row.x = hs
			row.W = math.Max(0, innerW-2*hs)
			row.H = rowH[i]
		}
	}
	for _, cl := range g.cells {
		end := minInt(cl.row+cl.rspan, nrows)
		h := rowY[end-1] + rowH[end-1] - rowY[cl.row]
		row := g.rows[cl.row]
		cb := cl.b
		content := cb.H
		if h > content {
			// stretched to its rows: no longer the layout its constraints give
			cb.H = h
			cb.altered()
		}
		cb.x = colX[cl.col] - row.x
		cb.y = 0
		// vertical-align in the cell
		free := cb.H - content
		if free > 0 {
			d := 0.0
			switch cb.Style.VerticalAlign {
			case VAMiddle:
				d = free / 2
			case VABottom:
				d = free
			}
			if d > 0 && cb.wmRoot() && cb.orthogonal() {
				// the table's block axis is the cell's inline axis
				if cb.Style.WritingMode == SidewaysLR {
					d = -d
				}
				shiftContentInline(cb, d)
			} else if d > 0 {
				shiftContent(cb, d)
			}
		}
	}
	y = gridTop + gridH
	for _, cap := range g.caption {
		if cap.Style.CaptionBottom {
			placeCaption(cap)
		}
	}
	if h, ok := lc.definiteH(b, c); ok {
		b.H = math.Max(h, y+b.bpV())
	} else {
		b.H = b.clampH(y+b.bpV(), c.cbH)
	}
	b.hasBaseline, b.hasFirstBL = false, false
	if len(g.cells) > 0 {
		cb := g.cells[0].b
		row := g.rows[g.cells[0].row]
		grp := g.rowGrp[g.cells[0].row]
		if v, ok := flexItemBaseline(cb); ok {
			b.firstBL = grp.y + row.y + cb.y + v
			b.hasFirstBL = true
			b.baseline, b.hasBaseline = b.firstBL, true
		}
	}
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			x.static = staticPos{x: ox, y: oy, set: true}
		}
	}
}

// shiftContent moves a block container's content down by d.
func shiftContent(b *Box, d float64) {
	if b.inlineFC {
		for i := range b.Lines {
			b.Lines[i].ry += d
			b.Lines[i].rb += d
		}
		shiftInline(b, d)
	} else {
		for _, ch := range b.Children {
			if !ch.IsInline() {
				ch.y += d
			}
		}
	}
	b.baseline += d
	b.firstBL += d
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

// tablePercents returns the percentage width of each column (from its
// single-column cells) and whether it has a fixed width; nil when no
// column has a percentage.
func tablePercents(g *tgrid, n int) (pct []float64, fixed []bool) {
	for _, c := range g.cells {
		if c.cspan != 1 || c.col >= n {
			continue
		}
		w := c.b.Style.Width
		if w.Kind != LengthFixed || w.Calc != nil {
			continue
		}
		if pct == nil {
			pct, fixed = make([]float64, n), make([]bool, n)
		}
		if w.Pct > 0 {
			pct[c.col] = math.Max(pct[c.col], w.Pct)
		} else {
			fixed[c.col] = true
		}
	}
	for _, p := range pct {
		if p > 0 {
			return pct, fixed
		}
	}
	return nil, nil
}

// tablePercentMax is the max-content width of an auto-layout table's
// columns with percentages (Blink's TableLayoutAlgorithmAuto): each
// percent column needs its max width to be its share, and the others
// fill what the percentages leave.
func tablePercentMax(maxs, pct []float64) float64 {
	maxPct, maxNon, remaining := 0.0, 0.0, 100.0
	for i, m := range maxs {
		if pct[i] > 0 {
			w := math.Min(pct[i], remaining)
			maxPct = math.Max(maxPct, m*100/math.Max(w, 1e-3))
			remaining -= w
		} else {
			maxNon += m
		}
	}
	maxNon = maxNon * 100 / math.Max(remaining, 1e-3)
	return math.Min(math.Max(maxPct, maxNon), 1e6)
}

// tablePercentLayout sizes the columns of an auto-layout table with
// percentage columns in avail as Chrome does (css-tables-3's guesses):
// from all columns at their min widths, percent columns grow to their
// share of the table (percentages capped at 100% in all), then fixed
// columns to their widths, then auto columns to their max widths; the
// widths interpolate linearly between the two guesses around avail. Past
// the last guess the rest goes to auto columns (by max width), else fixed
// ones, else percent ones (by percentage), else all.
func tablePercentLayout(cols, mins, maxs, pct []float64, fixed []bool, avail float64) {
	n := len(cols)
	guesses := make([][]float64, 4)
	for k := range guesses {
		guesses[k] = make([]float64, n)
	}
	remaining := 100.0
	capped := make([]float64, n)
	for i := 0; i < n; i++ {
		guesses[0][i] = mins[i]
		w := mins[i]
		if pct[i] > 0 {
			capped[i] = math.Min(pct[i], remaining)
			remaining -= capped[i]
			w = math.Max(mins[i], capped[i]*avail/100)
		}
		guesses[1][i] = w
		if pct[i] == 0 && fixed[i] {
			w = math.Max(mins[i], maxs[i])
		}
		guesses[2][i] = w
		if pct[i] == 0 && !fixed[i] {
			w = math.Max(mins[i], maxs[i])
		}
		guesses[3][i] = w
	}
	sum := func(g []float64) float64 {
		t := 0.0
		for _, v := range g {
			t += v
		}
		return t
	}
	if avail <= sum(guesses[0]) {
		copy(cols, guesses[0])
		return
	}
	for k := 0; k < 3; k++ {
		lo, hi := sum(guesses[k]), sum(guesses[k+1])
		if avail <= hi {
			t := 0.0
			if hi > lo {
				t = (avail - lo) / (hi - lo)
			}
			for i := range cols {
				cols[i] = guesses[k][i] + (guesses[k+1][i]-guesses[k][i])*t
			}
			return
		}
	}
	copy(cols, guesses[3])
	extra := avail - sum(guesses[3])
	for _, group := range []func(i int) (bool, float64){
		func(i int) (bool, float64) { return pct[i] == 0 && !fixed[i], maxs[i] },
		func(i int) (bool, float64) { return pct[i] == 0 && fixed[i], maxs[i] },
		func(i int) (bool, float64) { return capped[i] > 0, capped[i] },
		func(i int) (bool, float64) { return true, 1 },
	} {
		tot, cnt := 0.0, 0
		for i := range cols {
			if in, w := group(i); in {
				tot += w
				cnt++
			}
		}
		if cnt == 0 {
			continue
		}
		for i := range cols {
			if in, w := group(i); in {
				if tot > 0 {
					cols[i] += extra * w / tot
				} else {
					cols[i] += extra / float64(cnt)
				}
			}
		}
		return
	}
}

// tableDistribute sizes the columns of an auto-layout table wider than
// its columns' max widths (as browsers do): percentage columns take
// their share of the width, the rest grows auto columns (in proportion
// to their max widths), else fixed-width columns. false: no column has a
// width, the plain proportional distribution applies.
func (lc *lctx) tableDistribute(g *tgrid, cols, mins, maxs []float64, avail float64) bool {
	const (
		cAuto = iota
		cFixed
		cPct
	)
	kind := make([]uint8, len(cols))
	pct := make([]float64, len(cols))
	any := false
	for _, c := range g.cells {
		if c.cspan != 1 || c.col >= len(cols) {
			continue
		}
		w := c.b.Style.Width
		if w.Kind != LengthFixed {
			continue
		}
		any = true
		p := w.Pct
		if w.Calc != nil && avail > 0 {
			p = w.Calc.Eval(avail) / avail * 100 // its share of the table
		}
		if p > 0 {
			kind[c.col] = cPct
			pct[c.col] = math.Max(pct[c.col], p)
		} else if kind[c.col] == cAuto {
			kind[c.col] = cFixed
		}
	}
	if !any {
		return false
	}
	rest := avail
	for i := range cols {
		if kind[i] == cPct {
			cols[i] = math.Max(mins[i], pct[i]*avail/100)
		} else {
			cols[i] = maxs[i]
		}
		rest -= cols[i]
	}
	if rest < 0 {
		return false
	}
	for _, want := range []uint8{cAuto, cFixed, cPct} {
		tot, n := 0.0, 0
		for i := range cols {
			if kind[i] == want {
				tot += maxs[i]
				n++
			}
		}
		if n == 0 {
			continue
		}
		for i := range cols {
			if kind[i] != want {
				continue
			}
			if tot > 0 {
				cols[i] += rest * maxs[i] / tot
			} else {
				cols[i] += rest / float64(n)
			}
		}
		return true
	}
	return true
}

// placed clears what a layout as a block container left in a row group or
// row, which the table places and sizes, as it does in a box made anew: a
// table part split out of an inline is laid out as a block, and its box
// may be reused in a table after (Relayout).
func (b *Box) placed() {
	b.baseline, b.firstBL, b.hasBaseline, b.hasFirstBL = 0, 0, false, false
	b.hDef, b.laidOut, b.endStrut = false, false, strut{}
}
