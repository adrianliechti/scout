package layout

import (
	"math"
	"slices"
)

// Grid layout (css-grid-2): explicit tracks with repeat() (counts,
// auto-fill, auto-fit), line names and template areas, line-based and
// automatic placement (sparse or dense, row or column flow), implicit tracks, the
// track sizing algorithm for fixed, fr, auto, min-/max-content, fit-content()
// and minmax() tracks, subgrids, gaps, justify/align-content and
// justify/align-self.

type gridItem struct {
	b                  *Box
	c0, c1, r0, r1     int      // track ranges [c0, c1) and [r0, r1)
	rows               contribs // on the row axis
	jalign, aalign     Align
	fixedCol, fixedRow bool
	// an item of a subgrid sizing the parent's tracks: the subgrid's edges
	// as an extra margin (sizingItems)
	edge float64
	// what the item needs before or after it for its baseline to be where
	// that of the others in its row is
	shim float64
}

// aligned reports whether the item shares a baseline with others in a row.
func (it *gridItem) aligned() bool {
	return (it.aalign == AlignBaseline || it.aalign == AlignLastBaseline) &&
		!it.b.Style.Margin[Top].IsAuto() && !it.b.Style.Margin[Bottom].IsAuto()
}

// baselineGroup is a row whose items share a baseline: their first, or
// their last.
type baselineGroup struct {
	row  int
	last bool
}

func (it *gridItem) group() baselineGroup {
	if it.aalign == AlignLastBaseline {
		return baselineGroup{it.r1 - 1, true}
	}
	return baselineGroup{it.r0, false}
}

// baselineShims finds the shims of the items aligned by their baselines in
// a row: by the first in their first row, by the last in their last.
func baselineShims(items []*gridItem) {
	var most map[baselineGroup]float64
	for _, it := range items {
		if it.aligned() {
			if most == nil {
				most = map[baselineGroup]float64{}
			}
			k := it.group()
			most[k] = math.Max(most[k], it.shim)
		}
	}
	for _, it := range items {
		if it.aligned() {
			it.shim = most[it.group()] - it.shim
		}
	}
}

// Resolved track state. Keep just the two sizing functions and their
// resolved lengths here, so sizing never copies the style's calculations.
type track struct {
	base, limit, flex, fit float64
	planned, inc           float64 // increases during the intrinsic sizing steps
	single                 int     // index plus one of the contribution spanning just this track
	minKind, maxKind       TrackKind
	touched                bool
	growable               bool // a growth limit made finite by phIntrinsicMax
	inflexible             bool // frozen when distributing the fr units
}

// Support 10,000 tracks on either side of the explicit grid's origin.
// This also keeps shifted line numbers representable in absLines.
const gridLimit = 10000

type lineNames map[string][]int // name → line indices (0-based)

// expandTracks expands a track list for an available size (-1:
// indefinite), returning the tracks and named lines.
func expandTracks(list []TrackEntry, avail, gap float64) ([]TrackSize, lineNames, int) {
	var names lineNames
	var out []TrackSize
	autoRepeatAt := -1
	addNames := func(ns []string, line int) {
		for _, n := range ns {
			if names == nil {
				names = lineNames{}
			}
			ls := names[n]
			if len(ls) > 0 && ls[len(ls)-1] == line {
				continue
			}
			names[n] = append(ls, line)
		}
	}
	for _, e := range list {
		count := e.Count
		if e.Repeat != RepeatCount {
			// auto-fill/fit: as many as fit
			fixedOther := 0.0
			for _, o := range list {
				if o.Repeat == RepeatCount {
					for _, s := range o.Sizes {
						fixedOther += trackFixed(s, avail) * float64(max(o.Count, 1))
					}
				}
			}
			per := 0.0
			for _, s := range e.Sizes {
				per += trackFixed(s, avail)
			}
			count = 1
			if avail > 0 && per > 0 {
				n := len(e.Sizes)
				free := avail - fixedOther
				count = int(min(gridLimit, math.Floor((free+gap)/(per+gap*float64(n)))))
			}
			autoRepeatAt = len(out)
		}
		n := len(e.Sizes)
		if n == 0 {
			count = 1
		} else {
			left := gridLimit - len(out)
			if left == 0 {
				break
			}
			count = min(max(count, 1), 1+(left-1)/n)
			out = slices.Grow(out, min(left, count*n))
		}
		for r := 0; r < count; r++ {
			for i, s := range e.Sizes {
				if len(out) == gridLimit {
					return out, names, autoRepeatAt
				}
				if i < len(e.Names) {
					addNames(e.Names[i], len(out))
				}
				out = append(out, s)
			}
			// the names after a repetition's last track
			if len(e.Names) > len(e.Sizes) {
				addNames(e.Names[len(e.Sizes)], len(out))
			}
		}
	}
	return out, names, autoRepeatAt
}

// trackFixed returns a track's fixed size for auto-repeat counting.
func trackFixed(s TrackSize, avail float64) float64 {
	v := 0.0
	if s.Max.Kind == TrackLength {
		v = s.Max.Len.Or(avail, 0)
	} else if s.Min.Kind == TrackLength {
		v = s.Min.Len.Or(avail, 0)
	}
	return v
}

// autoTrack returns the size of the implicit track i after the explicit
// ones, or before them (negative): those of grid-auto-* in turn.
func autoTrack(list []TrackSize, i int) TrackSize {
	n := len(list)
	if n == 0 {
		return TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}}
	}
	return list[(i%n+n)%n]
}

// shifted returns the names of the lines n further on.
func (ln lineNames) shifted(n int) lineNames {
	out := make(lineNames, len(ln))
	for name, ls := range ln {
		l := make([]int, len(ls))
		for i, v := range ls {
			l[i] = v + n
		}
		out[name] = l
	}
	return out
}

func (lc *lctx) gridSetup(b *Box, cw, ch float64) (cols, rows []TrackSize, items []*gridItem, colGap, rowGap float64) {
	st := b.Style
	colGap = st.ColumnGap.Or(math.Max(cw, 0), 0)
	rowGap = st.RowGap.Or(math.Max(ch, 0), 0)
	if st.ColumnGap.IsAuto() {
		colGap = 0
	}
	if st.RowGap.IsAuto() {
		rowGap = 0
	}
	cols, cnames, _ := expandTracks(st.GridTemplateColumns, cw, colGap)
	rows, rnames, _ := expandTracks(st.GridTemplateRows, ch, rowGap)
	sg := b.sub
	if sg != nil && sg.n[0] > 0 {
		cols, cnames = sg.tracks(0, st.GridTemplateColumns)
		if st.ColumnGap.IsAuto() {
			colGap = sg.gap[0]
		}
	}
	if sg != nil && sg.n[1] > 0 {
		rows, rnames = sg.tracks(1, st.GridTemplateRows)
		if st.RowGap.IsAuto() {
			rowGap = sg.gap[1]
		}
	}
	explC, explR := len(cols), len(rows)
	// template areas: name-start/name-end lines
	if len(st.GridAreas) > 0 {
		if cnames == nil {
			cnames = lineNames{}
		}
		if rnames == nil {
			rnames = lineNames{}
		}
		nr := min(len(st.GridAreas), gridLimit)
		nc := 0
		for _, r := range st.GridAreas[:nr] {
			nc = max(nc, min(len(r), gridLimit))
		}
		rows = slices.Grow(rows, max(nr-len(rows), 0))
		cols = slices.Grow(cols, max(nc-len(cols), 0))
		for len(rows) < nr {
			rows = append(rows, autoTrack(st.GridAutoRows, len(rows)-explR))
		}
		for len(cols) < nc {
			cols = append(cols, autoTrack(st.GridAutoColumns, len(cols)-explC))
		}
		seen := map[string]bool{}
		for ri, r := range st.GridAreas[:nr] {
			r = r[:min(len(r), gridLimit)]
			for ci, name := range r {
				if name == "." || name == "" || seen[name] {
					continue
				}
				seen[name] = true
				r1, c1 := ri, ci
				for r1+1 < nr && ci < len(st.GridAreas[r1+1]) && st.GridAreas[r1+1][ci] == name {
					r1++
				}
				for c1+1 < len(r) && r[c1+1] == name {
					c1++
				}
				cnames[name+"-start"] = append(cnames[name+"-start"], ci)
				cnames[name+"-end"] = append(cnames[name+"-end"], c1+1)
				rnames[name+"-start"] = append(rnames[name+"-start"], ri)
				rnames[name+"-end"] = append(rnames[name+"-end"], r1+1)
			}
		}
	}
	colFlow := st.GridAutoFlow == FlowColumn || st.GridAutoFlow == FlowColumnDense
	boxes := flexOrder(b)
	placed := make([]gridItem, len(boxes))
	items = make([]*gridItem, len(boxes))
	for i, ib := range boxes {
		it := &placed[i]
		it.b = ib
		ist := ib.Style
		it.c0, it.c1, it.fixedCol = resolveLines(ist.GridColumnStart, ist.GridColumnEnd, len(cols), cnames)
		it.r0, it.r1, it.fixedRow = resolveLines(ist.GridRowStart, ist.GridRowEnd, len(rows), rnames)
		items[i] = it
	}
	// items placed before the explicit grid make implicit tracks there
	leadC, leadR := 0, 0
	for _, it := range items {
		leadC, leadR = max(leadC, -it.c0), max(leadR, -it.r0)
	}
	if sg != nil && sg.n[0] > 0 {
		leadC = 0
	}
	if sg != nil && sg.n[1] > 0 {
		leadR = 0
	}
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			x.static.lines = absGridLines(x.Style, len(cols), len(rows), cnames, rnames, leadC, leadR)
		}
	}
	if leadC > 0 {
		lead := make([]TrackSize, leadC, leadC+len(cols))
		for i := range lead {
			lead[i] = autoTrack(st.GridAutoColumns, i-leadC)
		}
		cols, cnames = append(lead, cols...), cnames.shifted(leadC)
	}
	if leadR > 0 {
		lead := make([]TrackSize, leadR, leadR+len(rows))
		for i := range lead {
			lead[i] = autoTrack(st.GridAutoRows, i-leadR)
		}
		rows, rnames = append(lead, rows...), rnames.shifted(leadR)
	}
	for _, it := range items {
		if it.fixedCol {
			it.c0, it.c1 = max(0, it.c0+leadC), max(1, it.c1+leadC)
		}
		if it.fixedRow {
			it.r0, it.r1 = max(0, it.r0+leadR), max(1, it.r1+leadR)
		}
	}
	// Perform column flow by exchanging the axes during placement.
	dense := st.GridAutoFlow == FlowRowDense || st.GridAutoFlow == FlowColumnDense
	var ncols, nrows int
	if colFlow {
		for _, it := range items {
			it.transpose()
		}
		nrows, ncols = placeGrid(items, len(rows), len(cols), leadR+gridLimit, leadC+gridLimit, dense)
		for _, it := range items {
			it.transpose()
		}
	} else {
		ncols, nrows = placeGrid(items, len(cols), len(rows), leadC+gridLimit, leadR+gridLimit, dense)
	}
	// a subgrid has no implicit tracks in the axes it subgrids: its items
	// are clamped into its grid (css-grid-2 §9)
	if sg != nil && sg.n[0] > 0 {
		cols, ncols = cols[:sg.n[0]], sg.n[0]
		for _, it := range items {
			it.c1 = min(it.c1, ncols)
			it.c0 = min(it.c0, it.c1-1)
		}
	}
	if sg != nil && sg.n[1] > 0 {
		rows, nrows = rows[:sg.n[1]], sg.n[1]
		for _, it := range items {
			it.r1 = min(it.r1, nrows)
			it.r0 = min(it.r0, it.r1-1)
		}
	}
	// implicit tracks
	cols = slices.Grow(cols, ncols-len(cols))
	rows = slices.Grow(rows, nrows-len(rows))
	for i := len(cols); i < ncols; i++ {
		cols = append(cols, autoTrack(st.GridAutoColumns, i-leadC-explC))
	}
	for i := len(rows); i < nrows; i++ {
		rows = append(rows, autoTrack(st.GridAutoRows, i-leadR-explR))
	}
	for _, it := range items {
		it.jalign = gridSelf(it.b, st, true)
		it.aalign = gridSelf(it.b, st, false)
		// a subgrid spans its area, stretched in the axes it subgrids
		ist := it.b.Style
		if it.b.kind != kGrid || !ist.SubgridColumns && !ist.SubgridRows {
			continue
		}
		s := &subgrid{}
		if ist.SubgridColumns {
			s.n[0], s.names[0], s.gap[0] = it.c1-it.c0, cnames.slice(it.c0, it.c1), colGap
			it.jalign = AlignStretch
		}
		if ist.SubgridRows {
			s.n[1], s.names[1], s.gap[1] = it.r1-it.r0, rnames.slice(it.r0, it.r1), rowGap
			it.aalign = AlignStretch
		}
		it.b.sub = s
	}
	return
}

// A large span can cover millions of cells. Most occupied rows are
// a single prefix. Store only the ranges after a gap separately.
type gridRow struct {
	prefix int
	later  []gridRange
	cursor int // sparse placement of items locked to this row
}

type gridRange struct{ lo, hi int }

func (r *gridRow) occupy(lo, hi int) {
	if lo <= r.prefix {
		r.prefix = max(r.prefix, hi)
		for len(r.later) > 0 && r.later[0].lo <= r.prefix {
			r.prefix = max(r.prefix, r.later[0].hi)
			r.later = r.later[1:]
		}
		return
	}
	i := 0
	for i < len(r.later) && r.later[i].hi < lo {
		i++
	}
	j := i
	for j < len(r.later) && r.later[j].lo <= hi {
		lo, hi = min(lo, r.later[j].lo), max(hi, r.later[j].hi)
		j++
	}
	r.later = slices.Replace(r.later, i, j, gridRange{lo, hi})
}

// nextColumn skips directly past a conflict. Return c if the area fits.
func nextColumn(rows []gridRow, r0, r1, c, span int) int {
	for r := r0; r < min(len(rows), r1); r++ {
		row := &rows[r]
		if c < row.prefix {
			return row.prefix
		}
		for _, a := range row.later {
			if a.lo >= c+span {
				break
			}
			if c < a.hi {
				return a.hi
			}
		}
	}
	return c
}

func (it *gridItem) transpose() {
	it.c0, it.r0 = it.r0, it.c0
	it.c1, it.r1 = it.r1, it.c1
	it.fixedCol, it.fixedRow = it.fixedRow, it.fixedCol
}

// placeGrid implements CSS Grid §8.5 in row order. Column flow uses
// the same algorithm with the axes exchanged.
func placeGrid(items []*gridItem, ncols, nrows, colLimit, rowLimit int, dense bool) (int, int) {
	// Determine the implicit width before placing automatic items. A
	// definite column or a wide span anywhere can extend an earlier row.
	allFixed, needRows := true, dense
	for _, it := range items {
		ncols = max(ncols, it.c1)
		if it.fixedRow {
			nrows = max(nrows, it.r1)
		}
		allFixed = allFixed && it.fixedCol && it.fixedRow
		needRows = needRows || it.fixedRow || it.r1 > 1
	}
	if allFixed {
		return ncols, nrows
	}
	// Sparse, single-row items without a definite row can use just the
	// cursor. Nothing later can overlap an item behind it.
	var small [8]gridRow
	rows := small[:0]
	mark := func(it *gridItem) {
		if !needRows {
			return
		}
		if it.r1 > len(rows) {
			rows = slices.Grow(rows, it.r1-len(rows))[:it.r1]
		}
		for r := it.r0; r < it.r1; r++ {
			rows[r].occupy(it.c0, it.c1)
		}
	}
	for _, it := range items {
		if it.fixedCol && it.fixedRow {
			mark(it)
		}
	}
	// Place items locked to a row. They too may extend the grid.
	for _, it := range items {
		if !it.fixedRow || it.fixedCol {
			continue
		}
		span := it.c1 - it.c0
		c := 0
		if !dense && it.r0 < len(rows) {
			c = rows[it.r0].cursor
		}
		for {
			next := nextColumn(rows, it.r0, it.r1, c, span)
			if next == c {
				break
			}
			c = next
		}
		it.c0, it.c1 = min(c, colLimit-1), min(c+span, colLimit)
		ncols = max(ncols, it.c1)
		mark(it)
		rows[it.r0].cursor = it.c1
	}
	r, c, firstOpen := 0, 0, 0
	for _, it := range items {
		if it.fixedRow {
			continue
		}
		if dense {
			for firstOpen < len(rows) && rows[firstOpen].prefix == ncols {
				firstOpen++
			}
			r, c = firstOpen, 0
		}
		width, height := it.c1-it.c0, it.r1-it.r0
		if it.fixedCol {
			if it.c0 < c {
				r++
			}
			c = it.c0
			for nextColumn(rows, r, r+height, c, width) != c {
				r++
			}
		} else {
			for {
				if c+width > ncols {
					c = 0
					r++
				}
				next := nextColumn(rows, r, r+height, c, width)
				if next == c {
					break
				}
				c = next
			}
			it.c0, it.c1 = c, c+width
		}
		it.r0, it.r1 = min(r, rowLimit-1), min(r+height, rowLimit)
		nrows = max(nrows, it.r1)
		mark(it)
		c = it.c1
	}
	return ncols, nrows
}

// subgrid is what a subgrid takes from its parent grid in the axes it
// subgrids (css-grid-2 §9), columns first: as many tracks as it spans,
// their line names and gap, and their sizes once the parent sized them.
type subgrid struct {
	n     [2]int // 0: the axis is not subgridded
	names [2]lineNames
	gap   [2]float64
	sizes [2][]float64
	rows  []*gridItem // the items sizing its rows, measured (layoutGrid)
}

// sizingItems returns the items that size a grid's tracks on an axis (0:
// columns) from its items: a subgrid in that axis gives way to its own
// (css-grid-2 §9), which span the parent's tracks, with the subgrid's
// margin, border and padding at its edges, and half the difference of a
// gap of its own at its inner lines, as extra margin. base resolves their
// percentages.
func (lc *lctx) sizingItems(items []*gridItem, axis int, base float64) []*gridItem {
	var out []*gridItem
	for i, it := range items {
		sg := it.b.sub
		if sg == nil || sg.n[axis] == 0 {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		// Only a subgrid replaces items in the placement list.
		if out == nil {
			out = make([]*gridItem, i, len(items))
			copy(out, items[:i])
		}
		st := it.b.Style
		s, e, own, off := Left, Right, st.ColumnGap, it.c0
		inner := sg.rows
		if axis == 0 {
			_, _, inner, _, _ = lc.gridSetup(it.b, -1, -1)
			inner = lc.sizingItems(inner, 0, base)
		} else {
			s, e, own, off = Top, Bottom, st.RowGap, it.r0
		}
		edge := func(side int) float64 {
			return st.Margin[side].Or(base, 0) + st.Border[side] + st.Padding[side].Or(base, 0)
		}
		d := 0.0
		if !own.IsAuto() {
			d = (own.Or(base, 0) - sg.gap[axis]) / 2
		}
		for _, g := range inner {
			v := *g
			l0, l1 := &v.c0, &v.c1
			if axis == 1 {
				l0, l1 = &v.r0, &v.r1
			}
			if *l0 == 0 {
				v.edge += edge(s)
			} else {
				v.edge += d
			}
			if *l1 == sg.n[axis] {
				v.edge += edge(e)
			} else {
				v.edge += d
			}
			*l0, *l1 = *l0+off, *l1+off
			out = append(out, &v)
		}
	}
	if out == nil {
		return items
	}
	return out
}

// plus returns c with an extra margin e.
func (c contribs) plus(e float64) contribs {
	c.minimum, c.minContent, c.maxContent = c.minimum+e, c.minContent+e, c.maxContent+e
	return c
}

// tracks returns a subgrid's tracks on an axis, auto until sized, and the
// names of their lines: its parent's, and those it lists itself.
func (sg *subgrid) tracks(axis int, own []TrackEntry) ([]TrackSize, lineNames) {
	ts := make([]TrackSize, sg.n[axis])
	for i := range ts {
		ts[i] = TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}}
	}
	names := sg.names[axis].slice(0, sg.n[axis])
	for line, e := range own {
		for _, ns := range e.Names {
			for _, nm := range ns {
				names[nm] = append(names[nm], line)
				slices.Sort(names[nm])
			}
		}
	}
	return ts, names
}

// subTracks returns the sizes of a subgrid's tracks on an axis from its
// parent's: its margin, border and padding come off its first and last
// tracks, and a gap of its own takes half the difference off the tracks
// beside it.
func (b *Box) subTracks(axis int, gap float64) []float64 {
	sg := b.sub
	out := append([]float64(nil), sg.sizes[axis]...)
	s, e := Left, Right
	if axis == 1 {
		s, e = Top, Bottom
	}
	out[0] -= b.Margin[s] + b.Border[s] + b.Padding[s]
	out[len(out)-1] -= b.Margin[e] + b.Border[e] + b.Padding[e]
	d := (sg.gap[axis] - gap) / 2
	for i := range out {
		if i > 0 {
			out[i] += d
		}
		if i < len(out)-1 {
			out[i] += d
		}
		out[i] = math.Max(0, out[i])
	}
	return out
}

// slice returns the names of lines a to b, numbered from a.
func (ln lineNames) slice(a, b int) lineNames {
	out := lineNames{}
	for nm, ls := range ln {
		for _, l := range ls {
			if l >= a && l <= b {
				out[nm] = append(out[nm], l-a)
			}
		}
	}
	return out
}

// gridSelf returns the justify-self (inline) or align-self alignment of a
// child of the grid container cst. normal stretches, but a replaced element
// keeps its natural size, and a box with a preferred aspect ratio is sized
// as a block (css-grid-2 §6.2): its width fills the area unless its height
// is given or stretched (then the ratio gives it), and the ratio gives its
// height, which stretches though (as in Chrome) for an auto width aligned
// otherwise.
func gridSelf(b *Box, cst *Style, inline bool) Align {
	st := b.Style
	self := func(a, items Align) Align {
		if a == AlignAuto {
			return items
		}
		return a
	}
	a := self(st.AlignSelf, cst.AlignItems)
	if inline {
		a = self(st.JustifySelf, cst.JustifyItems)
		// self-start: the item's own inline start
		switch {
		case a == AlignSelfStart && st.RTL || a == AlignSelfEnd && !st.RTL:
			a = AlignRight
		case a == AlignSelfStart || a == AlignSelfEnd:
			a = AlignLeft
		}
		if cst.RTL {
			a = swapLR(a)
		}
	}
	switch a {
	case AlignNormal:
		switch {
		case b.kind == kReplaced && !formControl(b):
			return AlignStart
		case st.AspectRatio <= 0:
			return AlignStretch
		case inline:
			if !st.Height.IsAuto() || self(st.AlignSelf, cst.AlignItems) == AlignStretch {
				return AlignStart
			}
			return AlignStretch
		}
		if j := self(st.JustifySelf, cst.JustifyItems); j != AlignNormal && j != AlignStretch && st.Width.IsAuto() {
			return AlignStretch
		}
		return AlignStart
	case AlignLeft:
		return AlignStart
	case AlignRight:
		return AlignEnd
	case AlignSelfStart:
		return AlignStart
	case AlignSelfEnd:
		return AlignEnd
	}
	return a
}

// line returns the line a grid-*-start (or -end) value names, negative for
// one before the explicit grid, false for auto and spans.
func (g GridLine) line(end bool, explicit int, names lineNames) (int, bool) {
	if g.Auto || g.Span > 0 {
		return 0, false
	}
	if g.Name != "" {
		suffix := "-start"
		if end {
			suffix = "-end"
		}
		ls := names[g.Name+suffix]
		if len(ls) == 0 {
			ls = names[g.Name]
		}
		// the Nth line of the name, or the Nth from the end: all lines of
		// the implicit grid have it
		switch n := max(g.Line, 1); {
		case g.Line < 0 && g.Line >= -len(ls):
			return ls[len(ls)+g.Line], true
		case g.Line < 0:
			return len(ls) + g.Line, true
		case n <= len(ls):
			return ls[n-1], true
		default:
			return explicit + min(n-len(ls), math.MaxInt-1-explicit), true
		}
	}
	if g.Line > 0 {
		return g.Line - 1, true
	}
	if g.Line < 0 {
		return explicit + 1 + g.Line, true
	}
	return 0, false
}

// absLines are the lines the placement of an absolutely positioned child of
// a grid names: column start and end, row start and end, each plus 1 (0:
// auto).
type absLines [4]int16

func absGridLines(st *Style, ncols, nrows int, cnames, rnames lineNames, leadC, leadR int) (l absLines) {
	for i, g := range [4]GridLine{st.GridColumnStart, st.GridColumnEnd, st.GridRowStart, st.GridRowEnd} {
		explicit, names, lead := ncols, cnames, leadC
		if i > 1 {
			explicit, names, lead = nrows, rnames, leadR
		}
		if n, ok := g.line(i%2 == 1, explicit, names); ok && n+lead >= 0 {
			l[i] = int16(min(n+lead, math.MaxInt16-2)) + 1
		}
	}
	span := func(l []int16, s, e GridLine) {
		switch {
		case l[0] > 0 && l[1] > 0:
			if l[0] > l[1] {
				l[0], l[1] = l[1], l[0]
			} else if l[0] == l[1] {
				l[1]++
			}
		case l[0] > 0 && e.Span > 0:
			l[1] = int16(min(math.MaxInt16, int(l[0])+min(e.Span, 2*gridLimit+1)))
		case l[1] > 0 && s.Span > 0:
			l[0] = max(0, l[1]-int16(min(s.Span, 2*gridLimit+1)))
		}
	}
	span(l[:2], st.GridColumnStart, st.GridColumnEnd)
	span(l[2:], st.GridRowStart, st.GridRowEnd)
	return l
}

// absArea returns the start and end on an axis of the area between the
// lines l of tracks at pos, sized sizes, from start to end where it names
// none (css-grid-2 §9.1).
func absArea(l0, l1 int16, pos, sizes []float64, start, end float64) (float64, float64) {
	if i := int(l0) - 1; i >= 0 && i <= len(sizes) && len(sizes) > 0 {
		if start = pos[i]; i == len(sizes) {
			start = pos[i-1] + sizes[i-1]
		}
	}
	if i := int(l1) - 1; i >= 0 && i <= len(sizes) && len(sizes) > 0 {
		if end = pos[0]; i > 0 {
			end = pos[i-1] + sizes[i-1]
		}
	}
	return start, max(start, end)
}

// resolveLines resolves a grid-*-start/end pair to a track range; ok is
// false for automatic placement (the range is then the span at 0).
func resolveLines(s, e GridLine, explicit int, names lineNames) (int, int, bool) {
	a, aok := s.line(false, explicit, names)
	b, bok := e.line(true, explicit, names)
	switch {
	case aok && bok:
		if a > b {
			a, b = b, a
		}
		if b == a {
			b++
		}
	case aok:
		span := max(1, e.Span)
		// Bound same-sign additions before computing the far edge.
		if a > 0 {
			span = min(span, gridLimit)
		}
		b = min(a, gridLimit) + span
	case bok:
		span := max(1, s.Span)
		if b < 0 {
			span = min(span, gridLimit)
		}
		a = max(b, -gridLimit) - span
	default:
		span := s.Span
		if span <= 0 {
			span = e.Span
		}
		return 0, min(max(span, 1), gridLimit), false
	}
	// Clip the area to the supported range. An item entirely outside
	// it occupies the nearest single track (CSS Grid §5.4).
	return max(-gridLimit, min(a, gridLimit-1)), max(1-gridLimit, min(b, gridLimit)), true
}

// contribs are a grid item's outer size contributions on an axis
// (css-grid-2 §12.5).
type contribs struct {
	minimum, minContent, maxContent float64
	// autoMin: the minimum contribution is the automatic minimum size,
	// which depends on the tracks the item spans (sizeTracks); minimum is
	// then its size for a zero minimum
	autoMin bool
}

// gridContribs returns an item's contributions on an axis from its outer
// min- and max-content contributions, bp being its border and padding and
// m its margins on the axis. Its minimum contribution is the size its
// min-width (min-height) gives as its preferred size if that is auto or a
// percentage (of the grid area, unknown here: resolved against 0), else its
// min-content contribution.
func gridContribs(st *Style, cols bool, mn, mx, bp, m float64) contribs {
	pref, minSz := st.Width, st.MinWidth
	if !cols {
		pref, minSz = st.Height, st.MinHeight
	}
	c := contribs{minimum: mn, minContent: mn, maxContent: mx}
	if (pref.IsAuto() || pref.HasPct()) && (minSz.IsAuto() || minSz.Fixed()) {
		v := minSz.Or(0, 0)
		if st.BoxSizing == BorderBox {
			v = math.Max(v, bp)
		} else {
			v += bp
		}
		c.minimum = v + m
		// a scroll container's automatic minimum size is 0 (§6.6)
		c.autoMin = minSz.IsAuto() && !st.isScrollContainer()
	}
	return c
}

// The steps of resolving intrinsic track sizes for a group of items
// (css-grid-2 §12.5 step 3): the sizes they grow, of which tracks, by which
// contributions.
const (
	phIntrinsicMin  = iota // base sizes of intrinsic minimums, by minimum contributions
	phContentMin           // of min-/max-content minimums, by min-content contributions
	phMaxContentMin        // of max-content minimums, by max-content contributions
	phIntrinsicMax         // growth limits of intrinsic maximums, by min-content contributions
	phMaxContentMax        // of auto and max-content maximums, by max-content contributions
)

// Indefinite sizes to give tracks: a max-content or a min-content one.
const (
	maxContentAvail = -1
	minContentAvail = -2
)

// sizeTracks runs the track sizing algorithm on one axis. contrib gives an
// item's contributions on the axis; avail < 0 is an indefinite size.
func sizeTracks(sizes []TrackSize, items []*gridItem, axisCols bool, avail, gap float64, stretch bool,
	contrib func(*gridItem) contribs) []float64 {
	n := len(sizes)
	// A list of fixed lengths has its final sizes already. In particular,
	// avoid measuring the contents of children that cannot affect the result.
	fixed := true
	for i := range sizes {
		s := &sizes[i]
		if s.Min.Kind != TrackLength || s.Min != s.Max || !s.Min.Len.Fixed() || avail < 0 && s.Min.Len.HasPct() {
			fixed = false
			break
		}
	}
	if fixed {
		out := make([]float64, n)
		for i := range sizes {
			out[i] = sizes[i].Min.Len.Or(avail, 0)
		}
		return out
	}
	var local [8]track
	tr := local[:]
	if n > len(tr) {
		tr = make([]track, n)
	} else {
		tr = tr[:n]
	}
	needItems := false
	for i := range sizes {
		s, t := &sizes[i], &tr[i]
		t.minKind, t.maxKind = s.Min.Kind, s.Max.Kind
		if avail < 0 {
			// A percentage of an indefinite size is auto.
			if t.minKind == TrackLength && s.Min.Len.HasPct() {
				t.minKind = TrackAuto
			}
			if t.maxKind == TrackLength && s.Max.Len.HasPct() {
				t.maxKind = TrackAuto
			}
		}
		if t.minKind == TrackLength {
			t.base = s.Min.Len.Or(avail, 0)
		} else {
			needItems = true
		}
		t.limit, t.fit = math.Inf(1), math.Inf(1)
		switch t.maxKind {
		case TrackLength:
			if s.Max.Len.Fixed() {
				t.limit = math.Max(t.base, s.Max.Len.Or(avail, 0))
			}
		case TrackFr:
			t.flex = s.Max.Fr
			// With definite space and a fixed minimum, distributing fr
			// units does not depend on item contributions.
			needItems = needItems || avail == maxContentAvail
		case TrackFitContent:
			t.fit = s.Max.Len.Or(avail, math.Inf(1))
			needItems = true
		default:
			needItems = true
		}
	}
	if !needItems {
		items = nil
	}
	span := func(it *gridItem) (int, int) {
		if axisCols {
			return it.c0, it.c1
		}
		return it.r0, it.r1
	}
	intrinsicMin := func(t *track) bool {
		k := t.minKind
		return k == TrackAuto || k == TrackMinContent || k == TrackMaxContent || k == TrackFitContent
	}
	intrinsicMax := func(t *track) bool {
		k := t.maxKind
		return k == TrackAuto || k == TrackMinContent || k == TrackMaxContent || k == TrackFitContent
	}
	maxContentMax := func(t *track) bool {
		k := t.maxKind
		return k == TrackAuto || k == TrackMaxContent || k == TrackFitContent
	}
	// the items in the order of §12.5: those crossing no flexible track by
	// their span (step 3), then those crossing one (step 4)
	type sizing struct {
		s0, s1 int
		c      contribs
		flex   bool // crosses a flexible track
	}
	compare := func(a, b sizing) int {
		if a.flex != b.flex {
			if a.flex {
				return 1
			}
			return -1
		}
		return (a.s1 - a.s0) - (b.s1 - b.s0)
	}
	var localItems [8]sizing
	all := localItems[:0]
	// Each track needs at most one entry for its single-track items.
	capacity := len(items)
	if capacity > n && capacity > cap(all) {
		capacity = n
		for _, it := range items {
			lo, hi := span(it)
			if hi-lo > 1 {
				capacity++
			}
		}
		capacity = min(capacity, len(items))
	}
	if capacity > cap(all) {
		all = make([]sizing, 0, capacity)
	}
	ordered := true
	for _, it := range items {
		s0, s1 := span(it)
		s1 = min(s1, n)
		if s0 >= s1 {
			continue
		}
		g := sizing{s0: s0, s1: s1, c: contrib(it)}
		auto, fixed, area := false, true, gap*float64(s1-s0-1)
		for i := s0; i < s1; i++ {
			t := &tr[i]
			g.flex = g.flex || t.maxKind == TrackFr
			auto = auto || t.minKind == TrackAuto
			if t.maxKind == TrackLength && !math.IsInf(t.limit, 1) {
				area += t.limit
			} else {
				fixed = false
			}
		}
		// the automatic minimum size (§6.6): content-based if the item spans
		// an auto minimum, but not several tracks one of them flexible, and
		// at most an area of fixed maximums
		if g.c.autoMin && auto && !(g.flex && s1-s0 > 1) {
			mc := g.c.minContent
			if fixed {
				mc = math.Min(mc, area)
			}
			g.c.minimum = math.Max(g.c.minimum, mc)
		}
		// For a single track each step uses only the largest item
		// contribution. Apply the automatic minimum per item first.
		if s1 == s0+1 {
			t := &tr[s0]
			if t.single > 0 {
				c := &all[t.single-1].c
				c.minimum = math.Max(c.minimum, g.c.minimum)
				c.minContent = math.Max(c.minContent, g.c.minContent)
				c.maxContent = math.Max(c.maxContent, g.c.maxContent)
				continue
			}
			t.single = len(all) + 1
		}
		if ordered && len(all) > 0 && compare(all[len(all)-1], g) > 0 {
			ordered = false
		}
		all = append(all, g)
	}
	if !ordered {
		slices.SortStableFunc(all, compare)
	}
	// Reuse the index lists across items, phases and span lengths.
	var indices [3][8]int
	ts, live, bs := indices[0][:0], indices[1][:0], indices[2][:0]
	// accommodate runs a step of §12.5 for a group of items: for items
	// crossing flexible tracks, only those grow, by their flex factors. Each
	// item's extra space goes to the affected tracks up to their limits,
	// then beyond; a track grows by the most an item needs (§12.5.1).
	accommodate := func(group []sizing, ph int) {
		flex := group[0].flex
		affected := func(t *track) bool {
			if flex && t.maxKind != TrackFr {
				return false
			}
			switch k := t.minKind; ph {
			case phIntrinsicMin:
				return intrinsicMin(t)
			case phContentMin:
				return k == TrackMinContent || k == TrackMaxContent
			case phMaxContentMin:
				return k == TrackMaxContent
			case phIntrinsicMax:
				return intrinsicMax(t)
			}
			return maxContentMax(t)
		}
		// the size the step grows (an infinite growth limit: the base size)
		size := func(t *track) float64 {
			if ph <= phMaxContentMin || math.IsInf(t.limit, 1) {
				return t.base
			}
			return t.limit
		}
		// the size up to which a track grows before the space goes
		// beyond the limits, and then: a fit-content() track counts as
		// max-content up to its argument
		limit := func(i int) float64 {
			t := &tr[i]
			switch {
			case ph <= phMaxContentMin:
				return math.Min(t.limit, t.fit)
			case math.IsInf(t.limit, 1) || t.growable:
				return t.fit
			}
			return t.limit
		}
		beyondLimit := func(i int) float64 {
			if ph >= phMaxContentMin {
				return tr[i].fit
			}
			return math.Inf(1)
		}
		beyond := func(t *track) bool {
			switch ph {
			case phIntrinsicMin, phContentMin:
				return intrinsicMax(t)
			case phMaxContentMin:
				return maxContentMax(t)
			}
			return true
		}
		// fill spreads space over the increases of tracks ts, each up to
		// lim, and returns what is left
		fill := func(ts []int, space float64, lim func(int) float64) float64 {
			live = append(live[:0], ts...)
			for space > 1e-9 && len(live) > 0 {
				// Compute shares from the same initial amount. A sum of
				// flex factors under 1 leaves the rest to share equally.
				sum, before := 0.0, space
				if flex {
					for _, i := range live {
						sum += tr[i].flex
					}
				}
				next := live[:0]
				for _, i := range live {
					share := before * tr[i].flex
					if sum >= 1 {
						share /= sum
					} else {
						share += before * (1 - sum) / float64(len(live))
					}
					room := lim(i) - size(&tr[i]) - tr[i].inc
					d := math.Max(0, math.Min(share, room))
					tr[i].inc += d
					space -= d
					if room-d > 1e-9 {
						next = append(next, i)
					}
				}
				live = next
			}
			return space
		}
		for _, g := range group {
			space := g.c.maxContent
			switch ph {
			case phIntrinsicMin:
				space = g.c.minimum
			case phContentMin, phIntrinsicMax:
				space = g.c.minContent
			}
			space -= gap * float64(g.s1-g.s0-1)
			ts = ts[:0]
			for i := g.s0; i < g.s1; i++ {
				space -= size(&tr[i])
				if affected(&tr[i]) {
					ts = append(ts, i)
					tr[i].touched = true
					tr[i].inc = 0
				}
			}
			if space = fill(ts, space, limit); space > 1e-9 {
				bs = bs[:0]
				for _, i := range ts {
					if beyond(&tr[i]) {
						bs = append(bs, i)
					}
				}
				if len(bs) == 0 && ph < phIntrinsicMax {
					bs = append(bs, ts...)
				}
				fill(bs, space, beyondLimit)
			}
			for _, i := range ts {
				tr[i].planned = math.Max(tr[i].planned, tr[i].inc)
			}
		}
		for i := range tr {
			t := &tr[i]
			switch {
			case !t.touched:
			case ph <= phMaxContentMin:
				t.base += t.planned
			case math.IsInf(t.limit, 1):
				t.limit = t.base + t.planned
				t.growable = ph == phIntrinsicMax
			default:
				t.limit += t.planned
			}
			t.touched, t.planned = false, 0
			if ph == phMaxContentMin && t.limit < t.base {
				t.limit = t.base
			}
		}
	}
	for g0 := 0; g0 < len(all); {
		g1 := g0 + 1
		for g1 < len(all) && all[g1].flex == all[g0].flex && (all[g0].flex || all[g1].s1-all[g1].s0 == all[g0].s1-all[g0].s0) {
			g1++
		}
		last := phMaxContentMax
		if all[g0].flex {
			last = phMaxContentMin // flexible maximums have no intrinsic limit
		}
		for ph := phIntrinsicMin; ph <= last; ph++ {
			accommodate(all[g0:g1], ph)
		}
		for i := range tr {
			tr[i].growable = false
		}
		g0 = g1
	}
	// growth limits still infinite (no items; flexible tracks): the base
	for i := range tr {
		if math.IsInf(tr[i].limit, 1) {
			tr[i].limit = tr[i].base
		}
	}
	base := func() []float64 {
		out := make([]float64, n)
		for i := range tr {
			out[i] = tr[i].base
		}
		return out
	}
	if avail == minContentAvail {
		// no free space: tracks stay at their base sizes (§12.6, §12.7)
		return base()
	}
	gaps := gap * float64(max(n-1, 0))
	sumBase := func() float64 {
		s := gaps
		for i := range tr {
			s += tr[i].base
		}
		return s
	}
	// maximize tracks
	if avail >= 0 {
		freeSp := avail - sumBase()
		grow := ts
		for iter := 0; iter < 10 && freeSp > 0.001; iter++ {
			grow = grow[:0]
			for i := range tr {
				if tr[i].limit > tr[i].base {
					grow = append(grow, i)
				}
			}
			if len(grow) == 0 {
				break
			}
			each := freeSp / float64(len(grow))
			for _, i := range grow {
				d := math.Min(each, tr[i].limit-tr[i].base)
				tr[i].base += d
				freeSp -= d
			}
		}
	} else {
		for i := range tr {
			tr[i].base = tr[i].limit
		}
	}
	// flexible tracks
	sumFlex := 0.0
	for i := range tr {
		sumFlex += tr[i].flex
	}
	if sumFlex > 0 {
		var fr float64
		if avail >= 0 {
			for iter := 0; iter < n+1; iter++ {
				left := avail - gaps
				sf := 0.0
				for i := range tr {
					if tr[i].flex > 0 && !tr[i].inflexible {
						sf += tr[i].flex
					} else {
						left -= tr[i].base
					}
				}
				if sf < 1 && sf > 0 {
					sf = math.Max(sf, 1)
				}
				if sf == 0 {
					break
				}
				fr = math.Max(0, left/sf)
				changed := false
				for i := range tr {
					if tr[i].flex > 0 && !tr[i].inflexible && tr[i].flex*fr < tr[i].base {
						tr[i].inflexible = true
						changed = true
					}
				}
				if !changed {
					break
				}
			}
		} else {
			for _, g := range all {
				sf, fixed := 0.0, gap*float64(g.s1-g.s0-1)
				for i := g.s0; i < g.s1; i++ {
					if tr[i].flex > 0 {
						sf += tr[i].flex
					} else {
						fixed += tr[i].base
					}
				}
				if sf > 0 {
					fr = math.Max(fr, (g.c.maxContent-fixed)/math.Max(sf, 1))
				}
			}
			for i := range tr {
				if tr[i].flex > 0 {
					fr = math.Max(fr, tr[i].base/tr[i].flex)
				}
			}
		}
		for i := range tr {
			if tr[i].flex > 0 {
				tr[i].base = math.Max(tr[i].base, tr[i].flex*fr)
			}
		}
	}
	// stretch auto tracks
	if stretch && avail >= 0 {
		if freeSp := avail - sumBase(); freeSp > 0.001 {
			autos := ts[:0]
			for i := range tr {
				if tr[i].maxKind == TrackAuto {
					autos = append(autos, i)
				}
			}
			for _, i := range autos {
				tr[i].base += freeSp / float64(len(autos))
			}
		}
	}
	return base()
}

func (lc *lctx) layoutGrid(b *Box, c cons) {
	st := b.Style
	b.W = lc.resolveWidth(b, c)
	cw := math.Max(0, b.W-b.bpH())
	defH, hasDefH := lc.definiteH(b, c)
	ch := -1.0
	if hasDefH {
		ch = math.Max(0, defH-b.bpV())
	}
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	colsT, rowsT, items, colGap, rowGap := lc.gridSetup(b, cw, ch)
	sg := b.sub
	for _, it := range items {
		it.b.edges(cw)
		if it.b.sub != nil {
			// a subgrid's layouts depend on b's tracks: lay it out anew
			it.b.cur, it.b.earlier = nil, nil
		}
	}
	var cols []float64
	if sg != nil && sg.sizes[0] != nil {
		cols = b.subTracks(0, colGap)
	} else {
		sizing := lc.sizingItems(items, 0, cw)
		for _, it := range sizing {
			it.b.edges(cw) // a subgrid's items too
		}
		stretchCols := st.JustifyContent == AlignNormal || st.JustifyContent == AlignStretch
		cols = sizeTracks(colsT, sizing, true, cw, colGap, stretchCols, func(it *gridItem) contribs {
			mn, mx := lc.intrinsic(it.b)
			m := it.b.mH() + it.edge
			if it.b.kind == kReplaced && !it.b.Style.Width.Fixed() && !formControl(it.b) && lc.hasNaturalSize(it.b) {
				w := lc.measure(it.b, cons{cbW: cw, cbH: -1, w: -1, h: -1, shrink: true, availW: cw}).w
				mn, mx = w, w
			}
			return gridContribs(it.b.Style, true, mn+m, mx+m, it.b.bpH(), m)
		})
	}
	for _, it := range items {
		if s := it.b.sub; s != nil && s.n[0] > 0 {
			s.sizes[0] = cols[it.c0:min(it.c1, len(cols))]
		}
	}
	rtl := st.RTL
	jc := st.JustifyContent
	if rtl {
		// right to left: positions are mirrored below, so are left and right
		jc = swapLR(jc)
	}
	colPos := trackPositions(cols, colGap, cw, jc)
	areaW := func(it *gridItem) float64 {
		c1 := min(it.c1, len(cols))
		w := colGap * float64(c1-it.c0-1)
		for i := it.c0; i < c1; i++ {
			w += cols[i]
		}
		return math.Max(0, w)
	}
	// item widths, then heights
	itemW := func(it *gridItem) (float64, bool) {
		aw := areaW(it)
		if s := it.b.sub; s != nil && s.n[0] > 0 {
			return math.Max(0, aw-it.b.mH()), true
		}
		if it.jalign == AlignStretch && it.b.Style.Width.IsAuto() && !it.b.Style.Margin[Left].IsAuto() && !it.b.Style.Margin[Right].IsAuto() {
			w := math.Max(0, aw-it.b.mH())
			return lc.clampContentW(it.b, w, aw, w), true
		}
		return -1, false
	}
	for _, it := range items {
		aw := areaW(it)
		w, _ := itemW(it)
		r := lc.measure(it.b, cons{cbW: aw, cbH: -1, w: w, h: -1, shrink: w < 0, availW: aw})
		m := r.margin[Top] + r.margin[Bottom]
		it.rows = gridContribs(it.b.Style, false, r.h+m, r.h+m, r.padding[Top]+r.padding[Bottom]+it.b.Border[Top]+it.b.Border[Bottom], m)
		if it.aligned() {
			// (first, the space before the baseline, or after it)
			it.shim = r.margin[Top] + r.itemBaseline(false)
			if it.aalign == AlignLastBaseline {
				it.shim = r.h + r.margin[Bottom] - r.itemBaseline(true)
			}
		}
	}
	baselineShims(items)
	var rows []float64
	var sizeRows func(avail float64) []float64
	if sg != nil && sg.sizes[1] != nil {
		rows = b.subTracks(1, rowGap)
	} else {
		sizing := lc.sizingItems(items, 1, cw)
		if sg != nil && sg.n[1] > 0 {
			sg.rows = sizing // for the parent's rows
		}
		stretchRows := st.AlignContent == AlignNormal || st.AlignContent == AlignStretch
		sizeRows = func(avail float64) []float64 {
			return sizeTracks(rowsT, sizing, false, avail, rowGap, stretchRows, func(it *gridItem) contribs { return it.rows.plus(it.edge + it.shim) })
		}
		rows = sizeRows(ch)
	}
	sumRows := rowGap * float64(max(len(rows)-1, 0))
	for _, r := range rows {
		sumRows += r
	}
	contentH := sumRows
	if h, ok := b.containedSize(1); ok {
		contentH = h // size containment
	}
	if hasDefH {
		if h, ok := lc.raisedByContent(b, c, contentH); ok {
			c.h = h
			lc.layoutGrid(b, c)
			return
		}
		b.H = defH
	} else {
		b.H = b.clampH(contentH+b.bpV(), c.cbH)
		pct := func(t TrackSize) bool { return t.Min.Len.HasPct() || t.Max.Len.HasPct() }
		flex := func(t TrackSize) bool { return t.Max.Kind == TrackFr }
		free := b.H - b.bpV() - sumRows
		if sizeRows != nil && (st.RowGap.HasPct() || slices.ContainsFunc(rowsT, pct) || free > 0.001 ||
			free < -0.001 && slices.ContainsFunc(rowsT, flex)) {
			// percentages, which counted as auto for the height, are of the
			// height it gave (css-grid-2 §7.2.1); and tracks share what a
			// min-height leaves (§12.6-12.8)
			rowGap = st.RowGap.Or(b.H-b.bpV(), 0)
			rows = sizeRows(b.H - b.bpV())
		}
	}
	b.gridCols, b.gridRows = cols, rows
	rowPos := trackPositions(rows, rowGap, b.H-b.bpV(), st.AlignContent)
	b.hasBaseline, b.hasFirstBL = false, false
	aligned := false // the baseline is one its items share
	for _, it := range items {
		r1 := min(it.r1, len(rows))
		ax, ay := colPos[it.c0], rowPos[it.r0]
		aw := areaW(it)
		if rtl {
			// right to left: columns run from the right edge
			ax = cw - ax - aw
		}
		ah := rowGap * float64(r1-it.r0-1)
		for i := it.r0; i < r1; i++ {
			ah += rows[i]
		}
		ah = math.Max(0, ah)
		w, _ := itemW(it)
		var h float64 = -1
		if it.aalign == AlignStretch && it.b.Style.Height.IsAuto() && !it.b.Style.Margin[Top].IsAuto() && !it.b.Style.Margin[Bottom].IsAuto() {
			h = it.b.clampH(math.Max(0, ah-it.b.mV()), ah)
		}
		if s := it.b.sub; s != nil && s.n[1] > 0 {
			s.sizes[1] = rows[it.r0:r1]
			h = math.Max(0, ah-it.b.mV())
		}
		if w < 0 {
			w = lc.ratioW(it.b, h, aw, ah)
		}
		lc.layout(it.b, cons{cbW: aw, cbH: ah, w: w, h: h, shrink: w < 0, availW: aw}, nil, 0, 0)
		ib := it.b
		fx := aw - ib.W - ib.mH()
		fy := ah - ib.H - ib.mV()
		// the fraction of the free space left of the item: its area's start
		// is at the right when right to left
		jf := 0.0
		switch it.jalign {
		case AlignEnd:
			jf = 1
		case AlignCenter:
			jf = 0.5
		}
		// safe alignment keeps an overflowing item at its area's start
		if fx < 0 && (ib.Style.JustifySelfSafe || ib.Style.JustifySelf == AlignAuto && st.JustifyItemsSafe) {
			jf = 0
		}
		if rtl {
			jf = 1 - jf
		}
		if fy < 0 && (ib.Style.AlignSelfSafe || ib.Style.AlignSelf == AlignAuto && st.AlignItemsSafe) {
			fy = 0
		}
		x := ax + ib.Margin[Left]
		y := ay + ib.Margin[Top]
		switch {
		case ib.Style.Margin[Left].IsAuto() && ib.Style.Margin[Right].IsAuto():
			x += math.Max(0, fx) / 2
		case ib.Style.Margin[Left].IsAuto():
			x += math.Max(0, fx)
		case ib.Style.Margin[Right].IsAuto() && fx >= 0:
		default:
			x += jf * fx
		}
		switch {
		case ib.Style.Margin[Top].IsAuto() && ib.Style.Margin[Bottom].IsAuto():
			y += math.Max(0, fy) / 2
		case ib.Style.Margin[Top].IsAuto():
			y += math.Max(0, fy)
		case it.aalign == AlignEnd:
			y += fy
		case it.aalign == AlignCenter:
			y += fy / 2
		case it.aalign == AlignBaseline:
			y += it.shim
		case it.aalign == AlignLastBaseline:
			y += fy - it.shim
		}
		ib.x, ib.y = ox+x, oy+y
		if first := it.aligned() && it.aalign == AlignBaseline; it.r0 == 0 && (!b.hasFirstBL || first && !aligned) {
			b.itemsBaseline(ib)
			aligned = first
		}
	}
	// abs-pos children: aligned as in a grid area, the content box, but
	// the padding box when the grid is their containing block (css-grid-2
	// §10.1, auto lines)
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			sp := staticPos{x: ox, y: oy, set: true, w: cw, h: b.H - b.bpV(), lines: x.static.lines,
				fx: alignFrac(gridSelf(x, st, true)), fy: alignFrac(gridSelf(x, st, false))}
			if rtl {
				sp.fx = 1 - sp.fx
			}
			if x.Style.Position == PositionAbsolute && b.containsAbs() {
				l := sp.lines
				start, end := b.Padding[Left], b.Padding[Right]
				if rtl {
					start, end = end, start
				}
				x0, x1 := absArea(l[0], l[1], colPos, cols, -start, cw+end)
				if rtl {
					x0, x1 = cw-x1, cw-x0
				}
				y0, y1 := absArea(l[2], l[3], rowPos, rows, -b.Padding[Top], b.H-b.bpV()+b.Padding[Bottom])
				sp.x, sp.y, sp.w, sp.h = ox+x0, oy+y0, x1-x0, y1-y0
				sp.area = l != absLines{}
			}
			x.static = sp
		}
	}
}

// ratioWidth returns the border-box width of a box whose height property is
// h, by its ratio; bp is its horizontal padding and border.
func (st *Style) ratioWidth(h, bp float64) float64 {
	if v, ok := st.MaxHeight.Resolve(-1); ok {
		h = math.Min(h, v)
	}
	if v, ok := st.MinHeight.Resolve(-1); ok {
		h = math.Max(h, v)
	}
	if st.BoxSizing == BorderBox {
		return math.Max(bp, toUnit(h*st.AspectRatio))
	}
	return toUnit(h*st.AspectRatio) + bp
}

// ratioMinW returns the least width b's height gives it through its ratio:
// its content's min-content width when min-width is auto
// (css-sizing-4 §5.2.1).
func (lc *lctx) ratioMinW(b *Box, padding float64) float64 {
	if st := b.Style; !st.MinWidth.IsAuto() || st.isScrollContainer() || st.isOutOfFlow() && st.clips() {
		return 0 // (overflow: clip: as Chrome)
	}
	mn, _ := lc.computeIntrinsicW(b, true, padding)
	return mn
}

// ratioW returns the border-box width an auto-width box with a preferred
// aspect ratio takes from a stretched height h or its own definite height
// in a containing block of cbW x cbH, or -1.
func (lc *lctx) ratioW(b *Box, h, cbW, cbH float64) float64 {
	st := b.Style
	if st.AspectRatio <= 0 || b.kind == kReplaced || !st.Width.IsAuto() {
		return -1
	}
	if h < 0 {
		v, ok := b.specH(cbH)
		if !ok {
			return -1
		}
		h = b.clampH(v, cbH)
	}
	w := 0.0
	if st.BoxSizing == BorderBox {
		w = toUnit(h * st.AspectRatio)
	} else {
		w = toUnit(math.Max(0, h-b.bpV())*st.AspectRatio) + b.bpH()
	}
	return lc.clampContentW(b, math.Max(w, lc.ratioMinW(b, b.pctPadding())), cbW, cbW)
}

// trackPositions returns the start offsets of tracks with content
// distribution.
func trackPositions(sizes []float64, gap, avail float64, a Align) []float64 {
	pos := make([]float64, len(sizes)+1)
	total := gap * float64(max(len(sizes)-1, 0))
	for _, s := range sizes {
		total += s
	}
	start, between := 0.0, 0.0
	if avail >= 0 {
		start, between = distribute(a, avail-total, len(sizes), true, true)
	}
	p := start
	for i, s := range sizes {
		pos[i] = p
		p += s + gap + between
	}
	pos[len(sizes)] = p
	return pos
}

// gridIntrinsic returns a grid container's min- and max-content widths.
func (lc *lctx) gridIntrinsic(b *Box) (float64, float64) {
	colsT, _, items, colGap, _ := lc.gridSetup(b, -1, -1)
	items = lc.sizingItems(items, 0, -1)
	contrib := func(it *gridItem) contribs {
		mn, mx := lc.intrinsic(it.b)
		m := fixedM(it.b.Style) + it.edge
		return gridContribs(it.b.Style, true, mn+m, mx+m, fixedBP(it.b.Style), m)
	}
	sum := func(s []float64) float64 {
		t := colGap * float64(max(len(s)-1, 0))
		for _, x := range s {
			t += x
		}
		return t
	}
	mn := sum(sizeTracks(colsT, items, true, minContentAvail, colGap, false, contrib))
	mx := sum(sizeTracks(colsT, items, true, maxContentAvail, colGap, false, contrib))
	return math.Min(mn, mx), mx
}

// swapLR swaps left and right alignment: a mirrored layout places by the
// other edge.
func swapLR(a Align) Align {
	switch a {
	case AlignLeft:
		return AlignRight
	case AlignRight:
		return AlignLeft
	}
	return a
}
