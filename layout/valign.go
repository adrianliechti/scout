package layout

import "math"

// lineExtent is the vertical extent of a line.
type lineExtent struct {
	h, baseline float64 // the height, and the baseline from its top
	content     bool
	emptyBreak  bool            // in quirks mode a final br can have zero height
	shift       map[int]float64 // the atomic inlines' from the baseline
}

// subtree is an aligned subtree on a line (CSS 2.1 §10.8): what stands on
// the line's baseline, or an inline box at the line's top or bottom with
// what is in it, on a baseline of its own.
type subtree struct {
	top, bot float64 // its extent about its baseline
	// the same with the boxes at its top and bottom, which extend it on the
	// other side
	extTop, extBot float64
	shift          float64 // its baseline from the line's
	first, last    int     // the edgeBoxes in it, 0: none (index + 1)
}

func (s *subtree) include(a, d, shift float64) {
	s.top = math.Min(s.top, shift-a)
	s.bot = math.Max(s.bot, shift+d)
}

// edgeBox is a box aligned to the top or bottom of an aligned subtree: an
// inline box, itself the root of one, or an atomic inline.
type edgeBox struct {
	in     int // the index of the subtree it is in
	next   int // the next in it (index + 1)
	bottom bool
	sub    int     // its own, 0 for an atomic inline
	it     int     // the atomic inline's item
	h, asc float64 // and its height and ascent
}

// lineExtent returns the extent of a line of atoms, on which the inline
// boxes of stack are open from the start, and places the boxes aligned to
// its top and bottom.
func (lc *lctx) lineExtent(d *ifcData, b *Box, atoms []atom, stack []int, first bool, rootA, rootD float64) lineExtent {
	st := b.Style
	var buf [4]subtree
	subs := buf[:1] // the line's own first, one before those in it
	var edges []edgeBox
	// the subtree of what is in item p
	in := func(p int) int {
		if p >= 0 && d.items[p].root >= 0 {
			return d.items[d.items[p].root].sub
		}
		return 0
	}
	edge := func(e edgeBox) {
		edges = append(edges, e)
		if s := &subs[e.in]; s.last > 0 {
			edges[s.last-1].next, s.last = len(edges), len(edges)
		} else {
			s.first, s.last = len(edges), len(edges)
		}
	}
	content := lineHasContent(d, atoms)
	// In quirks and limited-quirks documents there is no minimum
	// height from the block's font. Count the font of a box only on
	// lines where it has text of its own or inline padding or borders.
	// https://quirks.spec.whatwg.org/#the-line-height-calculation-quirk
	empty := subtree{top: math.Inf(1), bot: math.Inf(-1)}
	firstText, lastText := len(d.items), -1
	breakParent, emptyBreak := -1, false
	if content && lc.quirkyLines {
		subs[0] = empty
		for _, a := range atoms {
			if a.kind == iAtomic || a.kind == iText && a.hasText(d) {
				firstText = min(firstText, a.it)
				lastText = a.it
			}
			if a.kind == iBreak {
				breakParent = d.items[a.it].parent
				emptyBreak = lastText >= 0 && lastText > breakParent &&
					(breakParent < 0 || d.items[breakParent].box.bpH() == 0)
			}
		}
	} else if content {
		subs[0].top, subs[0].bot = -rootA, rootD
	}
	if first && b.Marker != nil && !st.WritingMode.Vertical() {
		subs[0].top = min(subs[0].top, -lc.markerAscent(b))
	}
	if content {
		open := func(oi int) {
			it := &d.items[oi]
			if it.root == oi {
				it.sub = len(subs)
				edge(edgeBox{in: in(it.parent), bottom: it.box.Style.VerticalAlign == VABottom, sub: it.sub})
				subs = append(subs, empty)
			}
			if !lc.quirkyLines || it.box.bpH() > 0 {
				subs[in(oi)].include(it.a, it.d, it.rel)
			}
		}
		for _, oi := range stack {
			open(oi)
		}
		// and the fallback fonts of text of line-height normal
		for _, a := range atoms {
			if a.kind == iOpen {
				open(a.it)
			}
			if lc.quirkyLines && (a.kind == iText || a.kind == iBreak) {
				it := &d.items[a.it]
				p := it.parent
				// Ignore collapsed spaces at the edges. A br establishes
				// its parent's metrics when alone in the box on this line.
				text := a.kind == iText && (a.hasText(d) || a.sw > 0 && firstText < a.it && a.it < lastText)
				if text && p == breakParent {
					emptyBreak = false
				}
				if text || a.kind == iBreak && !emptyBreak {
					if p < 0 {
						subs[0].include(rootA, rootD, 0)
					} else {
						parent := &d.items[p]
						subs[in(p)].include(parent.a, parent.d, parent.rel)
					}
				}
			}
			if a.kind == iText && a.fa+a.fd > 0 && a.twe > a.ts {
				p, shift := d.items[a.it].parent, 0.0
				if p >= 0 {
					shift = d.items[p].rel
				}
				subs[in(p)].include(a.fa, a.fd, shift)
			}
		}
	}
	rootM := lc.metrics(st)
	var atomicShift map[int]float64
	place := func(it int, s float64) {
		if atomicShift == nil {
			atomicShift = map[int]float64{}
		}
		atomicShift[it] = s
	}
	central := st.CentralBaseline()
	mirror := st.WritingMode == VerticalLR // (mirrorLine turns the line)
	for _, a := range atoms {
		if a.kind != iAtomic {
			continue
		}
		it := &d.items[a.it]
		ab := it.box
		mh := ab.H + ab.mV()
		asc := atomicAscent(ab, central, mirror)
		if va := ab.Style.VerticalAlign; va == VATop || va == VABottom {
			edge(edgeBox{in: in(it.parent), bottom: va == VABottom, it: a.it, h: mh, asc: asc})
			continue
		}
		s, pm := 0.0, rootM
		if it.parent >= 0 {
			s, pm = d.items[it.parent].rel, d.items[it.parent].m
		}
		s += vshift(ab.Style, pm, asc, mh-asc, lc.metrics(ab.Style).lh)
		place(a.it, s)
		subs[in(it.parent)].include(asc, mh-asc, s)
	}
	for i := range subs {
		if subs[i].bot < subs[i].top {
			subs[i].top, subs[i].bot = 0, 0
		}
		subs[i].extTop, subs[i].extBot = subs[i].top, subs[i].bot
	}
	if len(edges) > 0 {
		lc.alignEdges(d, atoms, stack, subs, edges, atomicShift, place)
	}
	h := subs[0].extBot - subs[0].extTop
	if !content && len(edges) == 0 {
		h = 0
	}
	return lineExtent{h, -subs[0].extTop, content, emptyBreak, atomicShift}
}

// alignEdges places the boxes of a line that are aligned to the top or
// bottom of the aligned subtrees they are in, and moves what is in them.
func (lc *lctx) alignEdges(d *ifcData, atoms []atom, stack []int, subs []subtree, edges []edgeBox,
	atomicShift map[int]float64, place func(it int, s float64)) {
	// the heights from the inside out: a box higher than what it is in
	// extends that on the side it isn't aligned to
	for i := len(subs) - 1; i >= 0; i-- {
		s := &subs[i]
		for k := s.first; k > 0; k = edges[k-1].next {
			e := &edges[k-1]
			if e.sub > 0 {
				e.h = subs[e.sub].extBot - subs[e.sub].extTop
			}
			switch {
			case e.h <= s.extBot-s.extTop:
			case e.bottom:
				s.extTop = s.extBot - e.h
			default:
				s.extBot = s.extTop + e.h
			}
		}
	}
	if len(subs) == 1 {
		return // (atomic inlines at the line's edges: finishLine)
	}
	in := func(p int) int {
		if p >= 0 && d.items[p].root >= 0 {
			return d.items[d.items[p].root].sub
		}
		return 0
	}
	for i := range edges {
		if e := &edges[i]; e.sub > 0 {
			s, c := &subs[e.in], &subs[e.sub]
			if e.bottom {
				c.shift = s.shift + s.extBot - c.extBot
			} else {
				c.shift = s.shift + s.extTop - c.extTop
			}
		}
	}
	for it, s := range atomicShift {
		atomicShift[it] = s + subs[in(d.items[it].parent)].shift
	}
	for i := range edges {
		if e := &edges[i]; e.sub == 0 && e.in > 0 {
			s := &subs[e.in]
			if e.bottom {
				place(e.it, s.shift+s.extBot-e.h+e.asc)
			} else {
				place(e.it, s.shift+s.extTop+e.asc)
			}
		}
	}
	move := func(oi int) {
		it := &d.items[oi]
		it.shift = it.rel + subs[in(oi)].shift
	}
	for _, oi := range stack {
		move(oi)
	}
	for _, a := range atoms {
		if a.kind == iOpen {
			move(a.it)
		}
	}
}
