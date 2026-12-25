package soft

import (
	"math"

	"github.com/adrianliechti/scout/gpu"
)

// Pixel positions are fixed point numbers with 8 bits below the point.
const (
	subBits = 8
	sub     = 1 << subBits
)

// triangle is one ready to draw. Its edges are functions that are 0 or
// more inside; the planes give the weights of its second and third vertex
// and the depth, from the middle of the pixel x0, y0 on.
type triangle struct {
	primitive      uint32 // original primitive, before clipping
	a, b           [3]int32
	c              [3]int64
	job            int32
	v              [3]uint32 // the vertices, in the job's verts
	x0, y0, x1, y1 int32     // the pixels it can touch, both ends in
	w1, w2         plane
	z              plane
	iw             [3]float32 // 1/w of the vertices
	front          bool
	flat           bool // all of the same w
	clamp          bool // the depth may leave 0 to 1
	point          bool // a square: w1 and w2 are gl_PointCoord
	provoking      uint8
}

type plane struct{ x, y, c float32 }

func (p *plane) at(x, y float32) float32 { return p.c + p.x*x + p.y*y }

// corner is a vertex in window coordinates.
type corner struct {
	x, y int32
	z    float32
	iw   float32
	v    uint32
}

// viewport takes clip space to the window.
type viewport struct {
	sx, sy, ox, oy float64
	sz, oz         float64
	gx, gy         float32 // how far beyond the viewport needs no clipping
	bias           [2]float32
	unit           float64
}

func (j *job) viewport() viewport {
	r := j.d.Viewport
	n, f := float64(j.d.DepthRange[0]), float64(j.d.DepthRange[1])
	v := viewport{sx: float64(r.W) / 2, sy: float64(r.H) / 2, sz: (f - n) / 2, oz: (f + n) / 2, unit: 1.0 / (1 << 24)}
	v.ox, v.oy = float64(r.X)+v.sx, float64(r.Y)+v.sy
	const most = 30000 // pixels
	v.gx, v.gy = float32(max(1, most/max(v.sx, 1))), float32(max(1, most/max(v.sy, 1)))
	if t := j.target.depth.t; t != nil && t.desc.Format == gpu.Depth16 {
		v.unit = 1.0 / (1 << 16)
	}
	return v
}

type assembler struct {
	primitive uint32
	d         *Driver
	j         *job
	ji        int32
	v         viewport
	line      float32
	stride    int
	out       []triangle
}

// assemble makes triangles of a draw's vertices.
func (d *Driver) assemble(v *vertexRun, ji int32) {
	a := &assembler{d: d, j: v.j, ji: ji, v: v.j.viewport(), stride: v.stride, line: max(v.j.d.LineWidth, 1), out: d.tris}
	mode := v.j.d.Mode
	for inst := range v.inst {
		a.primitive = v.j.firstPrimitive
		base := uint32(inst * v.per)
		at := func(i int) uint32 {
			if v.index != nil {
				if x := v.index[i]; x != noVertex {
					return base + x
				}
				return noVertex
			}
			return base + uint32(i)
		}
		n := v.count
		if v.index == nil || !v.j.d.Restart {
			a.strip(mode, n, at)
			continue
		}
		for from := 0; from < n; {
			to := from
			for to < n && v.index[to] != noVertex {
				to++
			}
			a.strip(mode, to-from, func(i int) uint32 { return at(from + i) })
			from = to + 1
		}
	}
	d.tris = a.out
}

func (a *assembler) strip(mode gpu.Primitive, n int, at func(int) uint32) {
	switch mode {
	case gpu.Points:
		for i := range n {
			a.point(at(i))
			a.primitive++
		}
	case gpu.Lines:
		for i := 0; i+1 < n; i += 2 {
			a.segment(at(i), at(i+1))
			a.primitive++
		}
	case gpu.LineStrip, gpu.LineLoop:
		for i := 0; i+1 < n; i++ {
			a.segment(at(i), at(i+1))
			a.primitive++
		}
		if mode == gpu.LineLoop && n > 2 {
			a.segment(at(n-1), at(0))
			a.primitive++
		}
	case gpu.Triangles:
		for i := 0; i+2 < n; i += 3 {
			a.triangle(at(i), at(i+1), at(i+2), 2)
			a.primitive++
		}
	case gpu.TriangleStrip:
		for i := 0; i+2 < n; i++ {
			if i%2 == 0 {
				a.triangle(at(i), at(i+1), at(i+2), 2)
			} else if a.j.d.FirstProvoking {
				a.triangle(at(i), at(i+2), at(i+1), 2)
			} else {
				a.triangle(at(i+1), at(i), at(i+2), 2)
			}
			a.primitive++
		}
	case gpu.TriangleFan:
		for i := 1; i+1 < n; i++ {
			a.triangle(at(0), at(i), at(i+1), 2)
			a.primitive++
		}
	}
}

func (a *assembler) pos(v uint32) *[4]float32 {
	return (*[4]float32)(a.j.verts[int(v)*a.stride:])
}

// Where a vertex is outside, one bit for a plane.
const (
	outNear = 1 << iota
	outFar
	outLeft
	outRight
	outBottom
	outTop
	needLeft // beyond what can be drawn without clipping
	needRight
	needBottom
	needTop
	needW
)

func (a *assembler) outside(p *[4]float32) (o uint) {
	x, y, z, w := p[0], p[1], p[2], p[3]
	if !(z >= -w) {
		o |= outNear
	}
	if !(z <= w) {
		o |= outFar
	}
	if !(x >= -w) {
		o |= outLeft
		if !(x >= -w*a.v.gx) {
			o |= needLeft
		}
	}
	if !(x <= w) {
		o |= outRight
		if !(x <= w*a.v.gx) {
			o |= needRight
		}
	}
	if !(y >= -w) {
		o |= outBottom
		if !(y >= -w*a.v.gy) {
			o |= needBottom
		}
	}
	if !(y <= w) {
		o |= outTop
		if !(y <= w*a.v.gy) {
			o |= needTop
		}
	}
	if !(w > 0) {
		o |= needW
	}
	return o
}

const needClip = outNear | outFar | needLeft | needRight | needBottom | needTop | needW

func (a *assembler) window(v uint32, p *[4]float32) corner {
	iw := 1 / float64(p[3])
	x, y, z := float64(p[0])*iw, float64(p[1])*iw, float64(p[2])*iw
	return corner{
		x: int32(math.Floor((x*a.v.sx+a.v.ox)*sub + 0.5)), y: int32(math.Floor((y*a.v.sy+a.v.oy)*sub + 0.5)),
		z: float32(z*a.v.sz + a.v.oz), iw: float32(iw), v: v,
	}
}

func (a *assembler) triangle(i, k, l uint32, provoking uint8) {
	if a.j.d.FirstProvoking {
		i, k, l = k, l, i
	}
	p, q, r := a.pos(i), a.pos(k), a.pos(l)
	o, u, v := a.outside(p), a.outside(q), a.outside(r)
	if o&u&v != 0 {
		return
	}
	if (o|u|v)&needClip == 0 {
		a.setup(a.window(i, p), a.window(k, q), a.window(l, r), provoking)
		return
	}
	if bad(p) || bad(q) || bad(r) {
		return
	}
	poly := a.clip([]uint32{i, k, l}, (o|u|v)&needClip)
	for n := 1; n+1 < len(poly); n++ {
		// (flat varyings are the same in all vertices then: see flatten)
		a.setup(a.window(poly[0], a.pos(poly[0])), a.window(poly[n], a.pos(poly[n])), a.window(poly[n+1], a.pos(poly[n+1])), 0)
	}
}

func bad(p *[4]float32) bool {
	s := p[0] + p[1] + p[2] + p[3]
	return s-s != 0 // infinite or NaN
}

// clip cuts a polygon at the planes that need it, making new vertices.
func (a *assembler) clip(poly []uint32, need uint) []uint32 {
	flat := a.flatten(poly)
	planes := [...]struct {
		bit  uint
		dist func(p *[4]float32) float32
	}{
		{needW | outNear, func(p *[4]float32) float32 { return p[2] + p[3] }},
		{needW, func(p *[4]float32) float32 { return p[3] - 1e-6 }},
		{outFar, func(p *[4]float32) float32 { return p[3] - p[2] }},
		{needLeft | needW, func(p *[4]float32) float32 { return p[0] + a.v.gx*p[3] }},
		{needRight | needW, func(p *[4]float32) float32 { return a.v.gx*p[3] - p[0] }},
		{needBottom | needW, func(p *[4]float32) float32 { return p[1] + a.v.gy*p[3] }},
		{needTop | needW, func(p *[4]float32) float32 { return a.v.gy*p[3] - p[1] }},
	}
	poly = flat
	for _, pl := range planes {
		if need&pl.bit == 0 {
			continue
		}
		var out []uint32
		for i, v := range poly {
			w := poly[(i+1)%len(poly)]
			d, e := pl.dist(a.pos(v)), pl.dist(a.pos(w))
			if d >= 0 {
				out = append(out, v)
			}
			if (d >= 0) != (e >= 0) {
				if d >= 0 {
					out = append(out, a.between(v, w, d/(d-e)))
				} else { // from the inside, so that neighbours get the same
					out = append(out, a.between(w, v, e/(e-d)))
				}
			}
		}
		if poly = out; len(poly) < 3 {
			return nil
		}
	}
	return poly
}

// flatten gives a triangle's corners the flat varyings of its last vertex,
// in copies of them if they differ.
func (a *assembler) flatten(poly []uint32) []uint32 {
	last := a.stride*int(poly[len(poly)-1]) + 4
	out := append([]uint32(nil), poly...)
	for k, v := range a.j.varyings() {
		if !v.Flat {
			continue
		}
		for i := range out {
			if at := a.stride*int(out[i]) + 4 + k; fbits(a.j.verts[at]) != fbits(a.j.verts[last+k]) {
				if out[i] == poly[i] {
					out[i] = a.add(poly[i])
					at = a.stride*int(out[i]) + 4 + k
				}
				a.j.verts[at] = a.j.verts[last+k]
			}
		}
	}
	return out
}

func (a *assembler) add(v uint32) uint32 {
	n := uint32(len(a.j.verts) / a.stride)
	at := int(v) * a.stride
	a.j.verts = append(a.j.verts, a.j.verts[at:at+a.stride]...)
	return n
}

func (a *assembler) between(v, w uint32, t float32) uint32 {
	n := a.add(v)
	p, q := a.j.verts[int(n)*a.stride:][:a.stride], a.j.verts[int(w)*a.stride:][:a.stride]
	for i := range p {
		f := t
		if k := i - 4; k >= 0 && k < len(a.j.varyings()) {
			v := a.j.varyings()[k]
			if v.Flat {
				continue
			}
			if v.Linear && p[3] != 0 {
				// Clipping uses a homogeneous edge parameter. Convert
				// to the fraction along the projected edge.
				f = t * q[3] / p[3]
			}
		}
		p[i] += (q[i] - p[i]) * f
	}
	return n
}

// setup makes the triangle of three corners, if it can be seen.
func (a *assembler) setup(p, q, r corner, provoking uint8) {
	area := int64(q.x-p.x)*int64(r.y-p.y) - int64(r.x-p.x)*int64(q.y-p.y)
	if area == 0 {
		return
	}
	c := &a.j.d
	front := area > 0 != c.FrontCW
	if c.Mode >= gpu.Triangles && (c.Cull == gpu.CullBack && !front || c.Cull == gpu.CullFront && front) {
		return
	}
	if area < 0 {
		q, r, area = r, q, -area
		provoking = [3]uint8{0, 2, 1}[provoking]
	}
	a.solid(p, q, r, area, front, provoking)
}

func (a *assembler) solid(p, q, r corner, area int64, front bool, provoking uint8) {
	j := a.j
	x0, x1 := min(p.x, q.x, r.x), max(p.x, q.x, r.x)
	y0, y1 := min(p.y, q.y, r.y), max(p.y, q.y, r.y)
	if j.target.samples == 1 { // only the pixels' middles count
		x0, y0, x1, y1 = x0+sub/2-1, y0+sub/2-1, x1-sub/2, y1-sub/2
	}
	x0, y0, x1, y1 = max(x0>>subBits, int32(j.x0)), max(y0>>subBits, int32(j.y0)), min(x1>>subBits, int32(j.x1-1)), min(y1>>subBits, int32(j.y1-1))
	if x0 > x1 || y0 > y1 {
		return
	}
	a.out = append(a.out, triangle{primitive: a.primitive, job: a.ji, v: [3]uint32{p.v, q.v, r.v}, x0: x0, y0: y0, x1: x1, y1: y1,
		iw: [3]float32{p.iw, q.iw, r.iw}, front: front, provoking: provoking, flat: p.iw == q.iw && q.iw == r.iw})
	t := &a.out[len(a.out)-1]
	inv := 1 / float64(area)
	mx, my := int64(x0)*sub+sub/2, int64(y0)*sub+sub/2
	pts := [3]corner{p, q, r}
	var w [3]plane
	for i := range 3 {
		s, e := &pts[(i+1)%3], &pts[(i+2)%3]
		ea, eb := s.y-e.y, e.x-s.x
		ec := -(int64(ea)*int64(s.x) + int64(eb)*int64(s.y))
		if i > 0 {
			v := int64(ea)*mx + int64(eb)*my + ec
			w[i] = plane{float32(float64(ea) * sub * inv), float32(float64(eb) * sub * inv), float32(float64(v) * inv)}
		}
		if !(ea > 0 || ea == 0 && eb > 0) { // a pixel on this edge is the neighbour's
			ec--
		}
		t.a[i], t.b[i], t.c[i] = ea, eb, ec
	}
	t.w1, t.w2 = w[1], w[2]
	d1, d2 := q.z-p.z, r.z-p.z
	t.z = plane{w[1].x*d1 + w[2].x*d2, w[1].y*d1 + w[2].y*d2, p.z + w[1].c*d1 + w[2].c*d2}
	if j.bias && j.d.Mode >= gpu.Triangles {
		m := max(abs32(t.z.x), abs32(t.z.y))
		t.z.c += j.d.PolygonOffset[0]*m + float32(float64(j.d.PolygonOffset[1])*a.v.unit)
		t.clamp = true
	}
	const edge = 1e-5
	t.clamp = t.clamp || min(p.z, q.z, r.z) < edge || max(p.z, q.z, r.z) > 1-edge
}

// segment draws a line as a thin rectangle.
func (a *assembler) segment(i, k uint32) {
	if a.j.d.FirstProvoking {
		i, k = k, i
	}
	p, q := a.pos(i), a.pos(k)
	o, u := a.outside(p), a.outside(q)
	if o&u != 0 || bad(p) || bad(q) {
		return
	}
	if (o|u)&needClip != 0 {
		poly := a.clipLine(i, k, (o|u)&needClip)
		if poly == nil {
			return
		}
		i, k = poly[0], poly[1]
		p, q = a.pos(i), a.pos(k)
	}
	s, e := a.window(i, p), a.window(k, q)
	dx, dy := float64(e.x-s.x), float64(e.y-s.y)
	if dx == 0 && dy == 0 {
		return
	}
	var nx, ny int32
	half := float64(a.line) * sub / 2
	switch {
	case a.j.target.samples > 1:
		l := math.Hypot(dx, dy)
		nx, ny = int32(math.Round(-dy/l*half)), int32(math.Round(dx/l*half))
	case math.Abs(dx) >= math.Abs(dy):
		ny = int32(half)
	default:
		nx = int32(half)
	}
	c := [4]corner{s, e, e, s}
	c[0].x, c[0].y, c[1].x, c[1].y = s.x-nx, s.y-ny, e.x-nx, e.y-ny
	c[2].x, c[2].y, c[3].x, c[3].y = e.x+nx, e.y+ny, s.x+nx, s.y+ny
	for _, t := range [2][3]corner{{c[0], c[1], c[2]}, {c[0], c[2], c[3]}} {
		p, q, r := t[0], t[1], t[2]
		area := int64(q.x-p.x)*int64(r.y-p.y) - int64(r.x-p.x)*int64(q.y-p.y)
		last := uint8(0)
		for n, x := range t {
			if x.v == k {
				last = uint8(n)
			}
		}
		if area < 0 {
			q, r, area = r, q, -area
			last = [3]uint8{0, 2, 1}[last]
		}
		if area > 0 {
			a.solid(p, q, r, area, true, last)
		}
	}
}

func (a *assembler) clipLine(i, k uint32, need uint) []uint32 {
	t0, t1 := float32(0), float32(1)
	p, q := *a.pos(i), *a.pos(k)
	for _, f := range [...]func(p *[4]float32) float32{
		func(p *[4]float32) float32 { return p[2] + p[3] }, func(p *[4]float32) float32 { return p[3] - p[2] },
		func(p *[4]float32) float32 { return p[3] - 1e-6 },
		func(p *[4]float32) float32 { return p[0] + a.v.gx*p[3] }, func(p *[4]float32) float32 { return a.v.gx*p[3] - p[0] },
		func(p *[4]float32) float32 { return p[1] + a.v.gy*p[3] }, func(p *[4]float32) float32 { return a.v.gy*p[3] - p[1] },
	} {
		d, e := f(&p), f(&q)
		switch {
		case d < 0 && e < 0:
			return nil
		case d < 0:
			t0 = max(t0, d/(d-e))
		case e < 0:
			t1 = min(t1, d/(d-e))
		}
	}
	if t0 >= t1 {
		return nil
	}
	ends := a.flatten([]uint32{i, k})
	s, e := ends[0], ends[1]
	if t0 > 0 {
		s = a.between(ends[0], ends[1], t0)
	}
	if t1 < 1 {
		e = a.between(ends[0], ends[1], t1)
	}
	return []uint32{s, e}
}

func (a *assembler) point(i uint32) {
	p := a.pos(i)
	if o := a.outside(p); o&(outNear|outFar|needW|needLeft|needRight|needBottom|needTop) != 0 || bad(p) {
		return
	}
	size := a.j.verts[int(i)*a.stride+a.stride-1]
	if !(size > 0) {
		return
	}
	size = min(max(size, 1), 1024)
	c := a.window(i, p)
	j := a.j
	half := int32(size * sub / 2)
	l, b, r, t := c.x-half, c.y-half, c.x+half, c.y+half
	x0, y0, x1, y1 := l, b, r-1, t-1
	if j.target.samples == 1 {
		x0, y0, x1, y1 = l+sub/2-1, b+sub/2-1, r-sub/2-1, t-sub/2-1
	}
	x0, y0, x1, y1 = max(x0>>subBits, int32(j.x0)), max(y0>>subBits, int32(j.y0)), min(x1>>subBits, int32(j.x1-1)), min(y1>>subBits, int32(j.y1-1))
	if x0 > x1 || y0 > y1 {
		return
	}
	s := 1 / (float32(r-l) / sub)
	tr := triangle{primitive: a.primitive, job: a.ji, v: [3]uint32{i, i, i}, x0: x0, y0: y0, x1: x1, y1: y1, iw: [3]float32{c.iw, c.iw, c.iw}, front: true, point: true, flat: true}
	// edges: left, right and bottom; the top is a fourth
	mx, my := int64(x0)*sub+sub/2, int64(y0)*sub+sub/2
	tr.w1 = plane{s, 0, float32(mx-int64(l)) / sub * s}
	tr.w2 = plane{0, -s, 1 - float32(my-int64(b))/sub*s}
	tr.a, tr.b = [3]int32{l, r, 0}, [3]int32{b, t, 0}
	tr.z = plane{0, 0, c.z}
	tr.clamp = true
	a.out = append(a.out, tr)
}

// bin sorts the triangles from one on into the tiles.
func (d *Driver) bin(from int) {
	for i := from; i < len(d.tris); i++ {
		t := &d.tris[i]
		x0, y0, x1, y1 := t.x0>>tileBits, t.y0>>tileBits, t.x1>>tileBits, t.y1>>tileBits
		if x0 == x1 || y0 == y1 || t.point {
			for y := y0; y <= y1; y++ {
				for x := x0; x <= x1; x++ {
					b := &d.tiles[int(y)*d.tilesW+int(x)]
					*b = append(*b, int32(i))
				}
			}
			continue
		}
		for y := y0; y <= y1; y++ {
		next:
			for x := x0; x <= x1; x++ {
				for k := range 3 { // is the tile's corner that is deepest inside out?
					cx, cy := int64(x)<<(tileBits+subBits), int64(y)<<(tileBits+subBits)
					if t.a[k] > 0 {
						cx += tileSize * sub
					}
					if t.b[k] > 0 {
						cy += tileSize * sub
					}
					if int64(t.a[k])*cx+int64(t.b[k])*cy+t.c[k] < 0 {
						continue next
					}
				}
				b := &d.tiles[int(y)*d.tilesW+int(x)]
				*b = append(*b, int32(i))
			}
		}
	}
}
