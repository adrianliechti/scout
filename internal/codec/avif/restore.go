package avif

// Loop restoration (AV1 §§5.11.57-58, 7.17): each unit of a plane has a
// Wiener filter or a self-guided one that brings the decoded picture
// nearer the original. A unit is filtered in stripes of 64 rows; past the
// edges of its stripe a filter reads the picture as CDEF got it.

const (
	restoreNone = iota
	restoreWiener
	restoreGuided
	restoreSwitchable
)

type restoration struct {
	kind       int // the filter of the plane's units (switchable: each says)
	size       int // of a unit, in samples
	cols, rows int
	units      []restorationUnit
}

type restorationUnit struct {
	kind   int
	wiener [2][3]int // the vertical filter, then the horizontal one
	set    int
	guided [2]int
}

// restorationInfo reads lr_params.
func (f *frame) restorationInfo(r *reader) {
	uses, chroma := false, false
	for p := range f.channels() {
		kind := [...]int{restoreNone, restoreSwitchable, restoreWiener, restoreGuided}[r.read(2)]
		f.restore[p].kind = kind
		uses = uses || kind != restoreNone
		chroma = chroma || kind != restoreNone && p > 0
	}
	if !uses {
		return
	}
	shift := r.read(1)
	if f.sb == 128 {
		shift++
	} else if shift != 0 {
		shift += r.read(1)
	}
	chromaShift := 0
	if chroma && f.subX != 0 && f.subY != 0 {
		chromaShift = r.read(1)
	}
	for p := range f.channels() {
		u := &f.restore[p]
		if u.kind == restoreNone {
			continue
		}
		sx, sy := f.subsampling(p)
		u.size = 64 << shift
		if p > 0 {
			u.size >>= chromaShift
		}
		count := func(n int) int { return max(1, (n+u.size/2)/u.size) }
		u.cols, u.rows = count((f.width+sx)>>sx), count((f.height+sy)>>sy)
		u.units = make([]restorationUnit, u.cols*u.rows)
	}
}

// readRestoration reads the filters of the units that start in the
// superblock at x, y of the tile.
func (f *frame) readRestoration(x, y int) {
	x, y = x+f.tileX, y+f.tileY
	for p := range f.channels() {
		u := &f.restore[p]
		if u.kind == restoreNone {
			continue
		}
		sx, sy := f.subsampling(p)
		first := func(v, sub int) int { return (v>>sub + u.size - 1) / u.size }
		for row := first(y, sy); row < min(u.rows, first(y+f.sb, sy)); row++ {
			for col := first(x, sx); col < min(u.cols, first(x+f.sb, sx)); col++ {
				f.readUnit(p, &u.units[row*u.cols+col])
			}
		}
	}
}

func (f *frame) readUnit(p int, u *restorationUnit) {
	switch f.restore[p].kind {
	case restoreWiener:
		u.kind = restoreWiener * f.symbol(f.x.wiener[:])
	case restoreGuided:
		u.kind = restoreGuided * f.symbol(f.x.guided[:])
	default:
		u.kind = f.symbol(f.x.restoration[:])
	}
	ref := &f.lastUnit[p]
	switch u.kind {
	case restoreWiener:
		for pass := range 2 {
			ref := &ref.wiener[pass]
			if p > 0 {
				u.wiener[pass][0] = 0
			}
			for j := min(1, p); j < 3; j++ {
				low, high := [...]int{-5, -23, -17}[j], [...]int{10, 8, 46}[j]
				ref[j] = low + f.recentered(high-low+1, j+1, ref[j]-low)
				u.wiener[pass][j] = ref[j]
			}
		}
	case restoreGuided:
		u.set = f.literal(4)
		for i := range 2 {
			low, high := [...]int{-96, -32}[i], [...]int{31, 95}[i]
			switch {
			case guidedSets[u.set][i].radius != 0:
				ref.guided[i] = low + f.recentered(high-low+1, 4, ref.guided[i]-low)
			case i == 1:
				ref.guided[i] = max(low, min(high, 128-ref.guided[0]))
			default:
				ref.guided[i] = 0
			}
		}
		u.guided = ref.guided
	}
}

// recentered reads one of n values that is likely near ref
// (decode_unsigned_subexp_with_ref_bool).
func (f *frame) recentered(n, k, ref int) int {
	v := f.subexp(n, k)
	near := func(ref int) int {
		switch {
		case v > 2*ref:
			return v
		case v&1 != 0:
			return ref - (v+1)>>1
		}
		return ref + v>>1
	}
	if ref<<1 <= n {
		return near(ref)
	}
	return n - 1 - near(n-1-ref)
}

func (f *frame) subexp(n, k int) int {
	base := 0
	for i := 0; ; i++ {
		b := k
		if i > 0 {
			b = k + i - 1
		}
		if n <= base+3<<b {
			n -= base
			w := log2(n) + 1
			m := 1<<w - n
			v := f.literal(w - 1)
			if v >= m {
				v = v<<1 - m + f.literal(1)
			}
			return v + base
		}
		if f.literal(1) == 0 {
			return f.literal(b) + base
		}
		base += 1 << b
	}
}

// restoreFrame filters the planes: cdef is what CDEF gave, before what it
// got (the same without CDEF).
func (f *frame) restoreFrame(before [3][]sample) {
	for p := range f.channels() {
		u := &f.restore[p]
		if u.kind == restoreNone {
			continue
		}
		pl := &f.planes[p]
		sx, sy := f.subsampling(p)
		w, h := (f.width+sx)>>sx, (f.height+sy)>>sy
		dst := make([]sample, len(pl.pix))
		copy(dst, pl.pix)
		s := stripe{plane: pl, w: w, h: h, before: before[p]}
		for top := -8 >> sy; top < h; top += 64 >> sy {
			s.top, s.bottom = max(0, top), min(h, top+64>>sy)
			s.first, s.last = top, top+64>>sy-1
			row := min(u.rows-1, (s.top+8>>sy)/u.size)
			for col := range u.cols {
				unit := &u.units[row*u.cols+col]
				s.left, s.right = col*u.size, (col+1)*u.size
				if col == u.cols-1 {
					s.right = w
				}
				switch unit.kind {
				case restoreWiener:
					s.wiener(dst, unit)
				case restoreGuided:
					s.guided(dst, unit)
				}
			}
		}
		pl.pix = dst
	}
}

// stripe is the part of a unit to filter: the samples from left, top to
// right, bottom of a plane of w by h.
type stripe struct {
	*plane
	w, h                     int
	left, top, right, bottom int
	first, last              int // the rows of the stripe, in the picture or not
	before                   []sample
	rows                     [70][]int32 // what the filters read: from 3 above top, 3 left of left
	buf                      []int32
	sums                     [2][]int32
	blend                    [2][]int32
	flat                     [2][]int32
}

const stripeEdge = 3

// load reads the samples of the stripe and those around it.
func (s *stripe) load() (rows [][]int32, w, h int) {
	w, h = s.right-s.left, s.bottom-s.top
	n := w + 2*stripeEdge
	if len(s.buf) < n*(h+2*stripeEdge) {
		s.buf = make([]int32, n*(h+2*stripeEdge))
	}
	for i := range h + 2*stripeEdge {
		y := max(0, min(s.h-1, s.top+i-stripeEdge))
		pix := s.pix
		if y < s.first {
			y, pix = max(s.first-2, y), s.before
		} else if y > s.last {
			y, pix = min(s.last+2, y), s.before
		}
		row := s.buf[i*n : (i+1)*n]
		src := pix[y*s.stride : y*s.stride+s.w]
		for j := range row {
			row[j] = int32(src[max(0, min(s.w-1, s.left+j-stripeEdge))])
		}
		s.rows[i] = row
	}
	return s.rows[:h+2*stripeEdge], w, h
}

func (s *stripe) wiener(dst []sample, u *restorationUnit) {
	rows, w, h := s.load()
	filter := func(c [3]int) (t [7]int32) {
		t[3] = 128
		for i, v := range c {
			t[i], t[6-i] = int32(v), int32(v)
			t[3] -= 2 * int32(v)
		}
		return
	}
	vert, horiz := filter(u.wiener[0]), filter(u.wiener[1])
	const round0, round1 = 3, 11
	offset := int32(1) << (s.depth + 7 - round0 - 1)
	limit := int32(1)<<(s.depth+1+7-round0) - 1 - offset
	for _, row := range rows {
		for x := range w { // (in place: the filter reads to the right of what it writes)
			t := row[x : x+7 : x+7]
			v := horiz[0]*(t[0]+t[6]) + horiz[1]*(t[1]+t[5]) + horiz[2]*(t[2]+t[4]) + horiz[3]*t[3]
			row[x] = max(-offset, min(limit, (v+1<<(round0-1))>>round0))
		}
	}
	for y := range h {
		r := rows[y : y+7]
		a, b, c, d, e, g, i := r[0][:w], r[1][:w], r[2][:w], r[3][:w], r[4][:w], r[5][:w], r[6][:w]
		out := dst[(s.top+y)*s.stride+s.left:][:w]
		for x := range out {
			v := vert[0]*(a[x]+i[x]) + vert[1]*(b[x]+g[x]) + vert[2]*(c[x]+e[x]) + vert[3]*d[x]
			out[x] = clipSample(int(v+1<<(round1-1))>>round1, s.depth)
		}
	}
}

// guidedSets are Sgr_Params: the radius and the strength of the two box
// filters of a set.
var guidedSets = [16][2]struct{ radius, strength int }{
	{{2, 140}, {1, 3236}}, {{2, 112}, {1, 2158}}, {{2, 93}, {1, 1618}}, {{2, 80}, {1, 1438}},
	{{2, 70}, {1, 1295}}, {{2, 58}, {1, 1177}}, {{2, 47}, {1, 1079}}, {{2, 37}, {1, 996}},
	{{2, 30}, {1, 925}}, {{2, 25}, {1, 863}}, {{0, -1}, {1, 2589}}, {{0, -1}, {1, 1618}},
	{{0, -1}, {1, 1177}}, {{0, -1}, {1, 925}}, {{2, 56}, {0, -1}}, {{2, 22}, {0, -1}},
}

func (s *stripe) guided(dst []sample, u *restorationUnit) {
	rows, w, h := s.load()
	var flat [2][]int32
	for pass, p := range guidedSets[u.set] {
		if p.radius != 0 {
			flat[pass] = s.box(rows, w, h, pass, p.radius, p.strength)
		}
	}
	w0, w1 := int32(u.guided[0]), int32(u.guided[1])
	w2 := 128 - w0 - w1
	for y := range h {
		src := rows[y+stripeEdge][stripeEdge:][:w]
		out := dst[(s.top+y)*s.stride+s.left:][:w]
		for x, c := range src {
			c <<= 4
			a, b := c, c
			if flat[0] != nil {
				a = flat[0][y*w+x]
			}
			if flat[1] != nil {
				b = flat[1][y*w+x]
			}
			out[x] = clipSample(int(w1*c+w0*a+w2*b+1<<10)>>11, s.depth)
		}
	}
}

// box is the box filter process: each sample moves to the mean of its box
// of radius r, the more the less the box varies.
func (s *stripe) box(rows [][]int32, w, h, pass, r, strength int) []int32 {
	size := func(b []int32, n int) []int32 {
		if cap(b) < n {
			return make([]int32, n)
		}
		return b[:n]
	}
	// the samples' weight (a) and the mean's part (b) at each position, one
	// around the stripe
	aw := w + 2
	s.blend[0], s.blend[1] = size(s.blend[0], aw*(h+2)), size(s.blend[1], aw*(h+2))
	a, b := s.blend[0], s.blend[1]
	n := (2*r + 1) * (2*r + 1)
	one := uint32((1<<12 + n/2) / n)
	shift := s.depth - 8
	full := w + 2*stripeEdge
	s.sums[0], s.sums[1] = size(s.sums[0], full), size(s.sums[1], full) // of the box's columns
	sq, sum := s.sums[0], s.sums[1]
	clear(sq)
	clear(sum)
	start := stripeEdge - 1 - r // the first row of the box around row -1
	for _, row := range rows[start : start+2*r] {
		for x, v := range row {
			sq[x] += v * v
			sum[x] += v
		}
	}
	for y := range h + 2 {
		for x, v := range rows[start+y+2*r] {
			sq[x] += v * v
			sum[x] += v
		}
		if pass == 1 || y%2 == 0 { // (the first filter reads every other row)
			var bs, bb uint32
			for x := start; x < start+2*r; x++ {
				bs += uint32(sq[x])
				bb += uint32(sum[x])
			}
			for x := range aw {
				bs += uint32(sq[start+x+2*r])
				bb += uint32(sum[start+x+2*r])
				va, vd := bs, bb
				if shift > 0 {
					va = (va + 1<<(2*shift-1)) >> (2 * shift)
					vd = (vd + 1<<(shift-1)) >> shift
				}
				d := uint32(0)
				if va*uint32(n) > vd*vd {
					d = va*uint32(n) - vd*vd
				}
				z := (uint64(d)*uint64(strength) + 1<<19) >> 20
				a2 := uint32(1)
				if z >= 255 {
					a2 = 256
				} else if z > 0 {
					a2 = (uint32(z)<<8 + uint32(z)/2) / (uint32(z) + 1)
				}
				a[y*aw+x] = int32(a2)
				b[y*aw+x] = int32(((256-a2)*bb*one + 1<<11) >> 12)
				bs -= uint32(sq[start+x])
				bb -= uint32(sum[start+x])
			}
		}
		for x, v := range rows[start+y] {
			sq[x] -= v * v
			sum[x] -= v
		}
	}
	s.flat[pass] = size(s.flat[pass], w*h)
	out := s.flat[pass]
	for y := range h {
		src := rows[y+stripeEdge][stripeEdge:][:w]
		dst := out[y*w:][:w]
		at := func(v []int32, dy int) []int32 { return v[(y+1+dy)*aw:][:aw] }
		a0, a1, a2 := at(a, -1), at(a, 0), at(a, 1)
		b0, b1, b2 := at(b, -1), at(b, 0), at(b, 1)
		switch {
		case pass == 1:
			for x, c := range src {
				va := 4*(a0[x+1]+a1[x]+a1[x+1]+a1[x+2]+a2[x+1]) + 3*(a0[x]+a0[x+2]+a2[x]+a2[x+2])
				vb := 4*(b0[x+1]+b1[x]+b1[x+1]+b1[x+2]+b2[x+1]) + 3*(b0[x]+b0[x+2]+b2[x]+b2[x+2])
				dst[x] = (va*c + vb + 1<<8) >> 9
			}
		case y%2 == 0:
			for x, c := range src {
				va := 6*(a0[x+1]+a2[x+1]) + 5*(a0[x]+a0[x+2]+a2[x]+a2[x+2])
				vb := 6*(b0[x+1]+b2[x+1]) + 5*(b0[x]+b0[x+2]+b2[x]+b2[x+2])
				dst[x] = (va*c + vb + 1<<8) >> 9
			}
		default:
			for x, c := range src {
				va := 6*a1[x+1] + 5*(a1[x]+a1[x+2])
				vb := 6*b1[x+1] + 5*(b1[x]+b1[x+2])
				dst[x] = (va*c + vb + 1<<7) >> 8
			}
		}
	}
	return out
}
