package font

import (
	"encoding/binary"
	"math"
)

// Glyph outlines of an instance: each glyph's points (simple glyphs) or
// component offsets (composite glyphs) and its four phantom points are
// moved by the gvar deltas, the bounding boxes recomputed as fontTools
// does, and the glyf table rewritten.

// Limits on the work malformed fonts can cause.
const (
	instMaxPoints = 1 << 24 // points of a font's simple glyphs
	instMaxFlat   = 1 << 24 // points of all composite glyphs, flattened
	instMaxDepth  = 16
)

// instGlyph is a glyph of the instance.
type instGlyph struct {
	off, end    int // original glyph data in glyf (no pointers, for the GC)
	nc          int // number of contours, -1: composite, 0: empty
	p0, n       int // simple: points in px, py, pf
	instr       int // simple: end of the instructions in the data
	c0, cn      int // composite: components in comps
	ci0, ci1    int // composite: instructions in the data
	left, right float64
	box         [4]int // xMin, yMin, xMax, yMax
	state       uint8  // bounds: 0 to do, 1 in progress, 2 done
}

func (in *instancer) data(g *instGlyph) []byte { return in.glyf[g.off:g.end] }

// instComp is a component of a composite glyph.
type instComp struct {
	flags  uint16
	glyph  int
	x, y   float64 // offset (ARGS_ARE_XY_VALUES), varied
	p1, p2 int     // else the points to align
	t      [4]float64
	hasT   bool
	t0, t1 int // the transform as stored in the glyph data
}

type instPoint struct{ x, y float64 }

// loadGlyphs parses every glyph and applies its deltas.
func (in *instancer) loadGlyphs(head []byte) error {
	glyf, loca := in.t["glyf"], in.t["loca"]
	in.glyf = glyf
	long := i16(head, 50) != 0
	if (long && len(loca) < 4*(in.numGlyphs+1)) || (!long && len(loca) < 2*(in.numGlyphs+1)) {
		return errBadVariations
	}
	locaAt := func(i int) int {
		if long {
			return int(u32(loca, 4*i))
		}
		return 2 * int(u16(loca, 2*i))
	}
	in.glyphs = make([]instGlyph, in.numGlyphs)
	in.px = make([]int16, 0, len(glyf)/2)
	in.py = make([]int16, 0, len(glyf)/2)
	in.pf = make([]byte, 0, len(glyf)/2)
	for gid := range in.glyphs {
		g := &in.glyphs[gid]
		if a, b := locaAt(gid), locaAt(gid+1); a >= 0 && a < b && b <= len(glyf) {
			g.off, g.end = a, b
		}
		xMin := 0
		if d := in.data(g); len(d) > 0 {
			if len(d) < 10 {
				return errBadVariations
			}
			g.nc, xMin = int(i16(d, 0)), int(i16(d, 2))
		}
		n := 0
		switch {
		case g.nc > 0:
			var err error
			if n, err = in.parseSimple(g); err != nil {
				return err
			}
		case g.nc < 0:
			if err := in.parseComposite(g); err != nil {
				return err
			}
			n = g.cn
		}
		total := n + 4
		in.grow(total)
		left := float64(xMin - in.lsb[gid])
		in.ox[n], in.ox[n+1], in.ox[n+2], in.ox[n+3] = left, left+float64(in.adv[gid]), 0, 0
		in.oy[n], in.oy[n+1], in.oy[n+2], in.oy[n+3] = 0, 0, 0, 0
		dx, dy := in.dx[:total], in.dy[:total]
		clear(dx)
		clear(dy)
		if in.gvar.b != nil && !in.applyGvar(gid, total, g.nc > 0) {
			if in.gvarWork < 0 {
				return errBadVariations
			}
			clear(dx)
			clear(dy)
		}
		g.left, g.right = in.ox[n]+dx[n], in.ox[n+1]+dx[n+1]
		switch {
		case g.nc > 0:
			box := [4]int{math.MaxInt, math.MaxInt, math.MinInt, math.MinInt}
			for i := 0; i < n; i++ {
				x := clampInt(roundHalfUp(in.ox[i]+dx[i]), -0x8000, 0x7fff)
				y := clampInt(roundHalfUp(in.oy[i]+dy[i]), -0x8000, 0x7fff)
				in.px, in.py = append(in.px, int16(x)), append(in.py, int16(y))
				box = [4]int{min(box[0], x), min(box[1], y), max(box[2], x), max(box[3], y)}
			}
			g.box, g.state = box, 2
		case g.nc < 0:
			for k := 0; k < n; k++ {
				if c := &in.comps[g.c0+k]; c.flags&0x2 != 0 {
					c.x, c.y = in.ox[k]+dx[k], in.oy[k]+dy[k]
				}
			}
		default:
			g.state = 2
		}
	}
	return nil
}

// grow sizes the per-glyph scratch for n points.
func (in *instancer) grow(n int) {
	if len(in.ox) >= n {
		return
	}
	n = max(n, 2*len(in.ox), 256)
	in.ox, in.oy = make([]float64, n), make([]float64, n)
	in.dx, in.dy = make([]float64, n), make([]float64, n)
	in.tx, in.ty = make([]float64, n), make([]float64, n)
	in.has = make([]bool, n)
}

// parseSimple decodes a simple glyph's points into ox, oy and its flags
// into pf, returning the number of points.
func (in *instancer) parseSimple(g *instGlyph) (int, error) {
	d, nc := in.data(g), g.nc
	if 12+2*nc > len(d) {
		return 0, errBadVariations
	}
	in.ends = in.ends[:0]
	last := -1
	for i := 0; i < nc; i++ {
		e := int(u16(d, 10+2*i))
		if e < last {
			return 0, errBadVariations
		}
		in.ends = append(in.ends, e)
		last = e
	}
	n := last + 1
	off := 12 + 2*nc + int(u16(d, 10+2*nc))
	if off > len(d) || len(in.pf)+n > instMaxPoints {
		return 0, errBadVariations
	}
	g.instr, g.p0, g.n = off, len(in.pf), n
	in.grow(n + 4)
	flags := in.pf
	for len(flags) < g.p0+n {
		if off >= len(d) {
			return 0, errBadVariations
		}
		f := d[off]
		off++
		flags = append(flags, f)
		if f&0x8 != 0 {
			if off >= len(d) {
				return 0, errBadVariations
			}
			for r := int(d[off]); r > 0 && len(flags) < g.p0+n; r-- {
				flags = append(flags, f)
			}
			off++
		}
	}
	in.pf = flags
	flags = flags[g.p0:]
	for axis, o := range [2][]float64{in.ox, in.oy} {
		short, same := byte(0x2)<<axis, byte(0x10)<<axis
		v := 0
		for i, f := range flags {
			switch {
			case f&short != 0:
				if off >= len(d) {
					return 0, errBadVariations
				}
				if f&same != 0 {
					v += int(d[off])
				} else {
					v -= int(d[off])
				}
				off++
			case f&same == 0:
				if off+2 > len(d) {
					return 0, errBadVariations
				}
				v += int(i16(d, off))
				off += 2
			}
			o[i] = float64(v)
		}
	}
	return n, nil
}

// parseComposite decodes a composite glyph's components into comps, their
// offsets into ox, oy.
func (in *instancer) parseComposite(g *instGlyph) error {
	d, off := in.data(g), 10
	g.c0 = len(in.comps)
	instr := false
	for {
		if off+6 > len(d) {
			return errBadVariations
		}
		c := instComp{flags: u16(d, off), glyph: int(u16(d, off+2))}
		off += 4
		var a1, a2 int
		if c.flags&0x1 != 0 { // ARG_1_AND_2_ARE_WORDS
			if off+4 > len(d) {
				return errBadVariations
			}
			a1, a2 = int(u16(d, off)), int(u16(d, off+2))
			if c.flags&0x2 != 0 {
				a1, a2 = int(int16(a1)), int(int16(a2))
			}
			off += 4
		} else {
			a1, a2 = int(d[off]), int(d[off+1])
			if c.flags&0x2 != 0 {
				a1, a2 = int(int8(a1)), int(int8(a2))
			}
			off += 2
		}
		if c.flags&0x2 != 0 { // ARGS_ARE_XY_VALUES
			c.x, c.y = float64(a1), float64(a2)
		} else {
			c.p1, c.p2 = a1, a2
		}
		ts := off
		switch {
		case c.flags&0x8 != 0: // WE_HAVE_A_SCALE
			off += 2
		case c.flags&0x40 != 0: // WE_HAVE_AN_X_AND_Y_SCALE
			off += 4
		case c.flags&0x80 != 0: // WE_HAVE_A_TWO_BY_TWO
			off += 8
		}
		if off > len(d) {
			return errBadVariations
		}
		c.t0, c.t1, c.hasT = ts, off, off > ts
		switch off - ts {
		case 2:
			s := f2dot14(d, ts)
			c.t = [4]float64{s, 0, 0, s}
		case 4:
			c.t = [4]float64{f2dot14(d, ts), 0, 0, f2dot14(d, ts+2)}
		case 8:
			c.t = [4]float64{f2dot14(d, ts), f2dot14(d, ts+2), f2dot14(d, ts+4), f2dot14(d, ts+6)}
		}
		in.comps = append(in.comps, c)
		instr = instr || c.flags&0x100 != 0
		if c.flags&0x20 == 0 { // MORE_COMPONENTS
			break
		}
	}
	g.cn = len(in.comps) - g.c0
	g.ci0, g.ci1 = -1, -1
	if instr && off+2 <= len(d) {
		if n := int(u16(d, off)); off+2+n <= len(d) {
			g.ci0, g.ci1 = off+2, off+2+n
		}
	}
	in.grow(g.cn + 4)
	for k, c := range in.comps[g.c0:] {
		in.ox[k], in.oy[k] = c.x, c.y
	}
	return nil
}

// applyGvar adds the deltas of glyph gid at the instance to dx, dy, for
// its n points (the 4 phantom points last). Deltas a tuple lacks are
// interpolated (IUP) in the contours of a simple glyph (ends) and zero
// elsewhere. It reports false on malformed data.
func (in *instancer) applyGvar(gid, n int, simple bool) bool {
	d := in.gvar.glyph(gid)
	if len(d) < 4 {
		return true
	}
	tc := int(u16(d, 0))
	it := tupleIter{in: in, d: d, shared: &in.gvar, left: tc & 0xfff, hdr: 4, ser: int(u16(d, 2)), buf: in.fs}
	defer func() { in.fs = it.buf }()
	// the scratch, in locals: storing slices in in costs write barriers
	spts, ppts, xd, yd := in.spts[:0], in.ppts, in.xd, in.yd
	defer func() { in.spts, in.ppts, in.xd, in.yd = spts, ppts, xd, yd }()
	sharedAll, havePts := false, tc&0x8000 != 0
	if havePts {
		var ok bool
		if spts, sharedAll, it.ser, ok = decodePointNumbers(d, it.ser, spts); !ok {
			return false
		}
	}
	dx, dy, tx, ty, has := in.dx[:n], in.dy[:n], in.tx[:n], in.ty[:n], in.has[:n]
	for it.next() {
		if in.gvarWork -= n; in.gvarWork < 0 {
			return false
		}
		pts, all, pos := spts, sharedAll, 0
		if it.flags&0x2000 != 0 { // private point numbers
			var ok bool
			if ppts, all, pos, ok = decodePointNumbers(it.body, 0, ppts[:0]); !ok {
				return false
			}
			pts = ppts
		} else if !havePts {
			continue
		}
		cnt := len(pts)
		if all {
			cnt = n
		}
		var ok bool
		if xd, pos, ok = decodePackedDeltas(it.body, pos, cnt, xd); !ok {
			return false
		}
		if yd, _, ok = decodePackedDeltas(it.body, pos, cnt, yd); !ok {
			return false
		}
		fs := it.fs
		if all {
			for i := range dx {
				dx[i] += scaleDelta(xd[i], fs)
				dy[i] += scaleDelta(yd[i], fs)
			}
			continue
		}
		clear(has)
		for k, p := range pts {
			if p < n {
				tx[p], ty[p], has[p] = scaleDelta(xd[k], fs), scaleDelta(yd[k], fs), true
			}
		}
		s := 0
		if simple {
			for _, e := range in.ends {
				if e >= s {
					iupContour(tx, in.ox, has, s, e)
					iupContour(ty, in.oy, has, s, e)
				}
				s = e + 1
			}
		}
		for i := s; i < n; i++ {
			if !has[i] {
				tx[i], ty[i] = 0, 0
			}
		}
		for i := range dx {
			dx[i] += tx[i]
			dy[i] += ty[i]
		}
	}
	return !it.bad
}

// iupContour interpolates the deltas d of the points of the contour
// [s, e] that have none from the points before and after that have, by
// their original coordinates o, as fontTools' iup_contour does.
func iupContour(d, o []float64, has []bool, s, e int) {
	first := -1
	for i := s; i <= e; i++ {
		if has[i] {
			first = i
			break
		}
	}
	if first < 0 {
		clear(d[s : e+1])
		return
	}
	last := first
	for i := first + 1; i <= e; i++ {
		if has[i] {
			iupSegment(d, o, last+1, i, last, i)
			last = i
		}
	}
	iupSegment(d, o, s, first, first, last)
	iupSegment(d, o, last+1, e+1, last, first)
}

// iupSegment interpolates the deltas of points [a, b) between the
// reference points r1 and r2.
func iupSegment(d, o []float64, a, b, r1, r2 int) {
	if a >= b {
		return
	}
	x1, x2, d1, d2 := o[r1], o[r2], d[r1], d[r2]
	if x1 == x2 {
		v := 0.0
		if d1 == d2 {
			v = d1
		}
		for i := a; i < b; i++ {
			d[i] = v
		}
		return
	}
	if x1 > x2 {
		x1, x2, d1, d2 = x2, x1, d2, d1
	}
	scale := (d2 - d1) / (x2 - x1)
	for i := a; i < b; i++ {
		switch x := o[i]; {
		case x <= x1:
			d[i] = d1
		case x >= x2:
			d[i] = d2
		default:
			d[i] = d1 + float64((x-x1)*scale)
		}
	}
}

// bounds computes the bounding box of glyph gid, as fontTools does: for
// composites, from the component boxes when no component is transformed
// and all offsets are whole, else from the flattened outline.
func (in *instancer) bounds(gid, depth int) ([4]int, error) {
	if gid >= len(in.glyphs) {
		return [4]int{}, nil
	}
	g := &in.glyphs[gid]
	switch g.state {
	case 2:
		return g.box, nil
	case 1:
		return [4]int{}, errBadVariations // a cycle
	}
	if depth > instMaxDepth {
		return [4]int{}, errBadVariations
	}
	g.state = 1
	comps := in.comps[g.c0 : g.c0+g.cn]
	simple := true
	for _, c := range comps {
		if c.flags&0x2 == 0 || c.hasT || c.x != math.Trunc(c.x) || c.y != math.Trunc(c.y) {
			simple = false
			break
		}
	}
	var box [4]int
	if simple {
		have := false
		for _, c := range comps {
			b, err := in.bounds(c.glyph, depth+1)
			if err != nil {
				return box, err
			}
			if b[0] == b[2] && b[1] == b[3] {
				continue // empty
			}
			x, y := clampInt(c.x, -0x8000, 0x7fff), clampInt(c.y, -0x8000, 0x7fff)
			b = [4]int{b[0] + x, b[1] + y, b[2] + x, b[3] + y}
			if !have {
				box, have = b, true
			}
			box = [4]int{min(box[0], b[0]), min(box[1], b[1]), max(box[2], b[2]), max(box[3], b[3])}
		}
	} else {
		pts, err := in.flatten(gid, in.flat[:0], depth)
		if err != nil {
			return box, err
		}
		in.flat = pts
		if len(pts) > 0 {
			lo, hi := pts[0], pts[0]
			for _, p := range pts {
				lo.x, lo.y, hi.x, hi.y = min(lo.x, p.x), min(lo.y, p.y), max(hi.x, p.x), max(hi.y, p.y)
			}
			box = [4]int{
				clampInt(roundHalfUp(lo.x), -0x8000, 0x7fff), clampInt(roundHalfUp(lo.y), -0x8000, 0x7fff),
				clampInt(roundHalfUp(hi.x), -0x8000, 0x7fff), clampInt(roundHalfUp(hi.y), -0x8000, 0x7fff),
			}
		}
	}
	g.box, g.state = box, 2
	return box, nil
}

// flatten appends the outline points of composite glyph gid to pts: its
// simple glyphs' points, transformed and moved by the components' rounded
// offsets, as fontTools' getCoordinates does.
func (in *instancer) flatten(gid int, pts []instPoint, depth int) ([]instPoint, error) {
	if depth > instMaxDepth {
		return pts, errBadVariations
	}
	g := &in.glyphs[gid]
	base := len(pts)
	for _, c := range in.comps[g.c0 : g.c0+g.cn] {
		start := len(pts)
		if in.flatWork--; in.flatWork < 0 {
			return pts, errBadVariations
		}
		if c.glyph < len(in.glyphs) {
			switch cg := &in.glyphs[c.glyph]; {
			case cg.nc > 0:
				if in.flatWork -= cg.n; in.flatWork < 0 {
					return pts, errBadVariations
				}
				for i := cg.p0; i < cg.p0+cg.n; i++ {
					pts = append(pts, instPoint{float64(in.px[i]), float64(in.py[i])})
				}
			case cg.nc < 0:
				var err error
				if pts, err = in.flatten(c.glyph, pts, depth+1); err != nil {
					return pts, err
				}
			}
		}
		seg := pts[start:]
		x, y := roundHalfUp(c.x), roundHalfUp(c.y) // as the offsets are stored
		switch {
		case c.flags&0x2 == 0: // align points: transform, then move
			if c.hasT {
				transformPoints(seg, c.t)
			}
			if p1, p2 := base+c.p1, c.p2; p1 < start && p2 < len(seg) {
				translatePoints(seg, pts[p1].x-seg[p2].x, pts[p1].y-seg[p2].y)
			}
		case !c.hasT:
			translatePoints(seg, x, y)
		case c.flags&0x800 != 0: // SCALED_COMPONENT_OFFSET
			translatePoints(seg, x, y)
			transformPoints(seg, c.t)
		default:
			transformPoints(seg, c.t)
			translatePoints(seg, x, y)
		}
	}
	return pts, nil
}

func translatePoints(pts []instPoint, dx, dy float64) {
	for i := range pts {
		pts[i].x += dx
		pts[i].y += dy
	}
}

// transformPoints applies a component's 2×2 matrix (xx, xy, yx, yy).
func transformPoints(pts []instPoint, t [4]float64) {
	for i, p := range pts {
		pts[i] = instPoint{float64(p.x*t[0]) + float64(p.y*t[2]), float64(p.x*t[1]) + float64(p.y*t[3])}
	}
}

// encodeGlyphs writes the glyf and (long) loca tables of the instance.
func (in *instancer) encodeGlyphs() (glyf, loca []byte) {
	glyf = make([]byte, 0, len(in.t["glyf"])+len(in.t["glyf"])/8+64)
	loca = make([]byte, 4*(len(in.glyphs)+1))
	var flags, xs, ys []byte
	for gid := range in.glyphs {
		binary.BigEndian.PutUint32(loca[4*gid:], uint32(len(glyf)))
		g := &in.glyphs[gid]
		if g.nc == 0 {
			continue
		}
		nc := g.nc
		if nc < 0 {
			nc = -1
		}
		glyf = append(glyf, byte(nc>>8), byte(nc))
		for _, v := range g.box {
			glyf = append(glyf, byte(v>>8), byte(v))
		}
		if g.nc > 0 {
			glyf = append(glyf, in.data(g)[10:g.instr]...) // contour ends, instructions
			flags, xs, ys = flags[:0], xs[:0], ys[:0]
			px, py := 0, 0
			for i := g.p0; i < g.p0+g.n; i++ {
				f := in.pf[i] & 0xc1 // on curve, overlap, cubic
				if i == g.p0 {
					f |= 0x40 // OVERLAP_SIMPLE, as fontTools sets
				}
				x, y := int(in.px[i]), int(in.py[i])
				f, xs = appendPointDelta(f, xs, x-px, 0)
				f, ys = appendPointDelta(f, ys, y-py, 1)
				px, py = x, y
				flags = append(flags, f)
			}
			for i := 0; i < len(flags); {
				j := i + 1
				for j < len(flags) && flags[j] == flags[i] && j-i <= 255 {
					j++
				}
				if j-i > 2 {
					glyf = append(glyf, flags[i]|0x8, byte(j-i-1))
				} else {
					glyf = append(glyf, flags[i:j]...)
				}
				i = j
			}
			glyf = append(glyf, xs...)
			glyf = append(glyf, ys...)
		} else {
			comps := in.comps[g.c0 : g.c0+g.cn]
			for k, c := range comps {
				f := c.flags &^ (0x1 | 0x20 | 0x100) // words, more components, instructions
				if k == 0 {
					f |= 0x400 // OVERLAP_COMPOUND, as fontTools sets
				}
				if k < len(comps)-1 {
					f |= 0x20
				} else if g.ci0 >= 0 {
					f |= 0x100
				}
				a1, a2 := c.p1, c.p2
				var bytes bool
				if f&0x2 != 0 {
					a1, a2 = clampInt(roundHalfUp(c.x), -0x8000, 0x7fff), clampInt(roundHalfUp(c.y), -0x8000, 0x7fff)
					bytes = a1 >= -128 && a1 <= 127 && a2 >= -128 && a2 <= 127
				} else {
					bytes = a1 <= 255 && a2 <= 255
				}
				if !bytes {
					f |= 0x1
				}
				glyf = append(glyf, byte(f>>8), byte(f), byte(c.glyph>>8), byte(c.glyph))
				if bytes {
					glyf = append(glyf, byte(a1), byte(a2))
				} else {
					glyf = append(glyf, byte(a1>>8), byte(a1), byte(a2>>8), byte(a2))
				}
				glyf = append(glyf, in.data(g)[c.t0:c.t1]...)
			}
			if g.ci0 >= 0 {
				n := g.ci1 - g.ci0
				glyf = append(glyf, byte(n>>8), byte(n))
				glyf = append(glyf, in.data(g)[g.ci0:g.ci1]...)
			}
		}
		for len(glyf)&3 != 0 {
			glyf = append(glyf, 0)
		}
	}
	binary.BigEndian.PutUint32(loca[4*len(in.glyphs):], uint32(len(glyf)))
	return glyf, loca
}

// appendPointDelta encodes a coordinate delta of axis (0: x, 1: y) in the
// shortest form, setting its flag bits.
func appendPointDelta(f byte, b []byte, d, axis int) (byte, []byte) {
	short, same := byte(0x2)<<axis, byte(0x10)<<axis
	switch {
	case d == 0:
		return f | same, b
	case d > 0 && d <= 255:
		return f | short | same, append(b, byte(d))
	case d < 0 && d >= -255:
		return f | short, append(b, byte(-d))
	}
	return f, append(b, byte(d>>8), byte(d))
}
