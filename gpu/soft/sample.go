package soft

import (
	"math"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

// sampled is a texture as a draw reads it.
type sampled struct {
	source      *texture // owner of the view storage
	t           *texture
	s           gpu.SamplerState
	first, last int  // the levels it may use
	lod         bool // whether the level or the filter depends on how far off it is
	kind        texKind
}

func newSampled(u gpu.TextureUse) sampled {
	t, _ := u.Texture.(*texture)
	if t == nil || len(t.levels) == 0 {
		return sampled{}
	}
	s := sampled{source: t, t: t, s: u.Sampler}
	s.first = min(u.Sampler.BaseLevel, len(t.levels)-1)
	s.last = max(min(u.Sampler.MaxLevel, len(t.levels)-1), s.first)
	s.lod = u.Sampler.Mip != gpu.NoMip || u.Sampler.Min != u.Sampler.Mag || u.Sampler.Anisotropy > 1
	if v := u.View; v.Layers != 0 {
		if v.Format != t.desc.Format || v.Kind != t.desc.Kind || v.Base != 0 || v.Kind != gpu.Texture3D && v.Layers != t.levels[0].d {
			view := *t
			view.desc.Format, view.desc.Kind = v.Format, v.Kind
			view.srgb = v.Format == gpu.SRGB8A8
			if v.Kind != gpu.Texture3D {
				view.levels = append([]image(nil), t.levels...)
				for i := range view.levels {
					m := &view.levels[i]
					at, n := m.w*m.h*v.Base, m.w*m.h*v.Layers
					m.d = v.Layers
					if t.store == storeDepth {
						at, n = at*t.desc.Samples, n*t.desc.Samples
						if v.Format == gpu.Stencil8 {
							m.f = nil
						}
					}
					if m.stencil != nil {
						m.stencil = m.stencil[at : at+n]
					}
					at, n = at*t.comps, n*t.comps
					if m.u8 != nil {
						m.u8 = m.u8[at : at+n]
					}
					if m.f != nil {
						m.f = m.f[at : at+n]
					}
					if m.i != nil {
						m.i = m.i[at : at+n]
					}
				}
			}
			s.t = &view
		}
	}
	s.kind = s.t.kind()
	return s
}

// texScratch holds a worker's lanes between a texture operation's steps.
type texScratch struct {
	out  [4]reg
	lod  [lanes]float32
	face [lanes]int32
	s, t reg // a cube map's coordinates on the faces
	a, b reg
}

func wrap(i, n int32, w gpu.Wrap) int32 {
	if uint32(i) < uint32(n) {
		return i
	}
	switch w {
	case gpu.ClampToEdge:
		if i < 0 {
			return 0
		}
		return n - 1
	case gpu.Repeat:
		if i %= n; i < 0 {
			i += n
		}
		return i
	}
	if i %= 2 * n; i < 0 {
		i += 2 * n
	}
	if i >= n {
		i = 2*n - 1 - i
	}
	return i
}

func floorInt(x float32) int32 {
	if !(x > -1<<30 && x < 1<<30) {
		return shader.FloatToInt(x)
	}
	i := int32(x)
	if float32(i) > x {
		i--
	}
	return i
}

// sample runs a texture operation.
func (w *worker) sample(t *texIns, n int) {
	if t.slot < 0 {
		w.sampleSlot(t, int(w.u[^t.slot]), n, nil)
		return
	}
	// the lanes read different textures: each in turn
	slots := w.r[t.slot]
	var done [lanes]bool
	var out [4]reg
	for i := range 4 * n {
		if done[i] {
			continue
		}
		s := slots[i/4][i%4]
		w.sampleSlot(t, int(s), n, &out)
		for k := i; k < 4*n; k++ {
			if slots[k/4][k%4] == s {
				done[k] = true
				for c, d := range t.dst {
					if d >= 0 {
						w.r[d][k/4][k%4] = out[c][k/4][k%4]
					}
				}
			}
		}
	}
}

func (w *worker) sampleSlot(t *texIns, slot, n int, to *[4]reg) {
	var s sampled
	if slot < len(w.textures) {
		s = w.textures[slot]
	}
	out := func(c int) *reg {
		if to != nil {
			return &to[c]
		}
		if t.dst[c] < 0 {
			return &w.tex.out[c]
		}
		return &w.r[t.dst[c]]
	}
	o := [4]*reg{out(0), out(1), out(2), out(3)}
	one := fbits(1)
	if t.op.of != shader.Float {
		one = 1
	}
	if s.t == nil {
		for c := range 3 {
			fill(o[c], 0, n)
		}
		if t.op.how == shader.SampleSize || t.op.ref != none {
			one = 0
		}
		fill(o[3], one, n)
		return
	}
	coord := func(r int32) *reg {
		if r < 0 {
			return nil
		}
		return &w.r[r]
	}
	if s.t.store == storeInt != (t.op.of != shader.Float) && !(s.t.store == storeDepth && s.t.levels[0].f == nil) {
		for c := range o { // a texture of another kind than the sampler reads
			fill(o[c], 0, n)
		}
		return
	}
	switch t.op.how {
	case shader.SampleSize:
		lod := coord(t.lod)
		for i := range 4 * n {
			l := min(max(int(int32(lod[i/4][i%4]))+s.first, s.first), s.last)
			m := &s.t.levels[l]
			layers := m.d
			if t.op.dim == shader.DimCubeArray {
				layers /= 6
			}
			o[0][i/4][i%4], o[1][i/4][i%4], o[2][i/4][i%4] = uint32(m.w), uint32(m.h), uint32(layers)
		}
		return
	case shader.SampleFetch:
		w.fetch(&s, t, o, n)
		return
	}
	x, y, z := coord(t.coord[0]), coord(t.coord[1]), coord(t.coord[2])
	lod := &w.tex.lod
	if t.op.dim.Cube() {
		w.cube(x, y, z, n)
		w.level(&s, t, x, y, z, n)
		if t.op.dim == shader.DimCubeArray {
			layer := coord(t.coord[3])
			last := int32(s.t.levels[s.first].d/6 - 1)
			for i := range 4 * n {
				w.tex.face[i] += 6 * min(max(floorInt(layer.f()[i/4][i%4]+0.5), 0), last)
			}
		}
		x, y, z = &w.tex.s, &w.tex.t, nil
	} else {
		w.level(&s, t, x, y, z, n)
	}
	if t.op.how == shader.SampleGather {
		w.gatherTexels(&s, t.op, o, x, y, z, coord(t.ref), n, one)
		return
	}
	st := &s.s
	probed := st.Anisotropy > 1 && t.op.dim == shader.Dim2D && t.op.how <= shader.SampleBias && t.op.ref == none
	if s.fast(t.op) {
		w.sampleFast(&s, t.op, o, x, y, z, n, probed)
		return
	}
	if t.op.of != shader.Float {
		w.sampleInts(&s, t, o, x, y, z, n)
		return
	}
	ref := coord(t.ref)
	probes := 1
	var ax, ay *reg
	if probed {
		ax, ay = &w.tex.a, &w.tex.b // set by level
		probes = 0
	}
	for i := range 4 * n {
		g, k := i/4, i%4
		var c [4]float32
		p := point{u: x.f()[g][k], v: y.f()[g][k], ref: 0}
		if z != nil {
			p.w = z.f()[g][k]
		}
		if t.op.dim.Cube() {
			p.face = w.tex.face[i]
		}
		if ref != nil {
			p.ref = ref.f()[g][k]
		}
		if probes == 1 {
			c = s.at(t.op, p, lod[i])
		} else { // along the longer axis of the pixel's footprint
			m := int(w.tex.face[i])
			for j := range m {
				q := p
				f := (float32(j)+0.5)/float32(m) - 0.5
				q.u += ax.f()[g][k] * f
				q.v += ay.f()[g][k] * f
				d := s.at(t.op, q, lod[i])
				for e := range c {
					c[e] += d[e]
				}
			}
			for e := range c {
				c[e] /= float32(m)
			}
		}
		if t.op.ref != none {
			o[0].f()[g][k] = c[0]
			continue
		}
		if !s.t.plain {
			c = swizzle(s.t.desc.Swizzle, c, 1)
		}
		for e := range c {
			o[e].f()[g][k] = c[e]
		}
	}
}

func swizzle[T float32 | uint32](s [4]uint8, c [4]T, one T) (r [4]T) {
	for i, k := range s {
		switch k {
		case gpu.SwizzleZero:
		case gpu.SwizzleOne:
			r[i] = one
		default:
			r[i] = c[k]
		}
	}
	return r
}

// cube finds each lane's face and the coordinates on it.
func (w *worker) cube(x, y, z *reg, n int) {
	for i := range 4 * n {
		g, k := i/4, i%4
		f, s, t := cubeFace(x.f()[g][k], y.f()[g][k], z.f()[g][k])
		w.tex.face[i] = f
		w.tex.s.f()[g][k], w.tex.t.f()[g][k] = s, t
	}
}

func cubeFace(x, y, z float32) (face int32, s, t float32) {
	ax, ay, az := abs32(x), abs32(y), abs32(z)
	switch {
	case ax >= ay && ax >= az:
		face = b2i(x < 0)
	case ay >= az:
		face = 2 + b2i(y < 0)
	default:
		face = 4 + b2i(z < 0)
	}
	s, t = onFace(face, x, y, z)
	return face, s, t
}

func b2i(b bool) int32 { return int32(b2u(b)) }

func abs32(x float32) float32 { return funbits(fbits(x) &^ (1 << 31)) }

// onFace projects a direction on a face.
func onFace(face int32, x, y, z float32) (s, t float32) {
	var sc, tc, ma float32
	switch face {
	case 0:
		sc, tc, ma = -z, -y, x
	case 1:
		sc, tc, ma = z, -y, x
	case 2:
		sc, tc, ma = x, z, y
	case 3:
		sc, tc, ma = x, -z, y
	case 4:
		sc, tc, ma = x, -y, z
	default:
		sc, tc, ma = -x, -y, z
	}
	ma = abs32(ma)
	return (sc/ma + 1) * 0.5, (tc/ma + 1) * 0.5
}

// direction is the way from the middle to a point on a face, onFace's
// other way round.
func direction(face int32, s, t float32) (x, y, z float32) {
	s, t = 2*s-1, 2*t-1
	switch face {
	case 0:
		return 1, -t, -s
	case 1:
		return -1, -t, s
	case 2:
		return s, 1, t
	case 3:
		return s, -1, -t
	case 4:
		return s, -t, 1
	}
	return -s, -t, -1
}

// level computes the level of detail for each lane; with anisotropy also
// how many probes to take (in face) and along what (a, b).
func (w *worker) level(s *sampled, t *texIns, x, y, z *reg, n int) {
	lod := &w.tex.lod
	how := t.op.how
	if how == shader.SampleGather {
		return
	}
	if how == shader.SampleLod {
		l := w.r[t.lod].f()
		for i := range 4 * n {
			lod[i] = l[i/4][i%4]
		}
	} else if s.lod {
		m := &s.t.levels[s.first]
		fw, fh, fd := float32(m.w), float32(m.h), float32(m.d)
		aniso := s.s.Anisotropy > 1 && t.op.dim == shader.Dim2D && t.op.ref == none && how <= shader.SampleBias
		for g := range n {
			for k := range 4 {
				i := 4*g + k
				var d [2][3]float32 // of the coordinates, to the right and up
				if how == shader.SampleGrad {
					for c, r := range t.dx {
						if r >= 0 {
							d[0][c], d[1][c] = w.r[r].f()[g][k], w.r[t.dy[c]].f()[g][k]
						}
					}
				} else {
					if k > 0 { // the same for the four
						lod[i] = lod[i-1]
						if aniso {
							w.tex.face[i] = w.tex.face[i-1]
							w.tex.a.f()[g][k], w.tex.b.f()[g][k] = w.tex.a.f()[g][0], w.tex.b.f()[g][0]
						}
						continue
					}
					for c, r := range [3]*reg{x, y, z} {
						if r != nil {
							q := &r.f()[g]
							d[0][c], d[1][c] = q[1]-q[0], q[2]-q[0]
						}
					}
				}
				switch t.op.dim {
				case shader.DimCube, shader.DimCubeArray: // on the first one's face
					face := w.tex.face[i]
					px, py, pz := x.f()[g][k], y.f()[g][k], z.f()[g][k]
					s0, t0 := onFace(face, px, py, pz)
					for e := range d {
						s1, t1 := onFace(face, px+d[e][0], py+d[e][1], pz+d[e][2])
						d[e] = [3]float32{s1 - s0, t1 - t0, 0}
					}
				case shader.Dim2DArray:
					d[0][2], d[1][2] = 0, 0
				}
				var l [2]float32
				for e := range d {
					a, b, c := d[e][0]*fw, d[e][1]*fh, float32(0)
					if t.op.dim == shader.Dim3D {
						c = d[e][2] * fd
					}
					l[e] = a*a + b*b + c*c
				}
				if aniso {
					long, short := max(l[0], l[1]), min(l[0], l[1])
					e := 0
					if l[1] > l[0] {
						e = 1
					}
					p := float32(1)
					if long > short && long > 1 {
						p = min(float32(math.Ceil(math.Sqrt(float64(long/max(short, 1))))), s.s.Anisotropy, 16)
					}
					w.tex.face[i] = int32(max(p, 1))
					w.tex.a.f()[g][k], w.tex.b.f()[g][k] = d[e][0], d[e][1]
					lod[i] = 0.5*log2(long) - log2(p)
					continue
				}
				lod[i] = 0.5 * log2(max(l[0], l[1]))
			}
		}
		if how == shader.SampleBias {
			b := w.r[t.lod].f()
			for i := range 4 * n {
				lod[i] += b[i/4][i%4]
			}
		}
	} else {
		for i := range 4 * n {
			lod[i] = 0
		}
		return
	}
	lo, hi := s.s.MinLod, s.s.MaxLod
	for i := range 4 * n {
		lod[i] = clampLane(lod[i], lo, hi)
	}
}

// levels are those a level of detail reads: the second counts f.
func (s *sampled) levels(lod float32) (filter gpu.Filter, a, b int, f float32) {
	if !(lod > 0) {
		return s.s.Mag, s.first, s.first, 0
	}
	switch s.s.Mip {
	case gpu.NearestMip:
		a = min(s.first+int(lod+0.5), s.last)
		return s.s.Min, a, a, 0
	case gpu.LinearMip:
		k := int(lod)
		a = min(s.first+k, s.last)
		b = min(a+1, s.last)
		return s.s.Min, a, b, lod - float32(k)
	}
	return s.s.Min, s.first, s.first, 0
}

// point is where a lane samples.
type point struct {
	u, v, w float32
	ref     float32
	face    int32
}

// at samples any texture at a level of detail.
func (s *sampled) at(op *texOp, p point, lod float32) [4]float32 {
	filter, a, b, f := s.levels(lod)
	c := s.level(op, &s.t.levels[a], filter, p)
	if f > 0 && a != b {
		d := s.level(op, &s.t.levels[b], filter, p)
		for i := range c {
			c[i] += (d[i] - c[i]) * f
		}
	}
	return c
}

func (s *sampled) level(op *texOp, m *image, filter gpu.Filter, p point) [4]float32 {
	w, h := int32(m.w), int32(m.h)
	ox, oy, oz := int32(op.offset[0]), int32(op.offset[1]), int32(op.offset[2])
	layer := int32(0)
	ws, wt := s.s.WrapS, s.s.WrapT
	switch op.dim {
	case shader.DimCube, shader.DimCubeArray:
		layer = p.face
		ws, wt = gpu.ClampToEdge, gpu.ClampToEdge
	case shader.Dim2DArray:
		layer = min(max(floorInt(p.w+0.5), 0), int32(m.d)-1)
	}
	read := func(x, y, z int32) [4]float32 {
		if op.dim.Cube() && (uint32(x) >= uint32(w) || uint32(y) >= uint32(h)) {
			x, y, z = beyond(m, z, x, y)
		} else {
			x, y = wrap(x, w, ws), wrap(y, h, wt)
		}
		c := s.t.texel(m, (int(z)*m.h+int(y))*m.w+int(x))
		if op.ref != none {
			c[0] = s.compare(p.ref, c[0])
		}
		return c
	}
	if filter == gpu.Nearest {
		x, y := floorInt(p.u*float32(w))+ox, floorInt(p.v*float32(h))+oy
		if op.dim == shader.Dim3D {
			layer = wrap(floorInt(p.w*float32(m.d))+oz, int32(m.d), s.s.WrapR)
		}
		return read(x, y, layer)
	}
	fx, fy := p.u*float32(w)-0.5, p.v*float32(h)-0.5
	x, y := floorInt(fx), floorInt(fy)
	fx, fy = clampLane(fx-float32(x), 0, 1), clampLane(fy-float32(y), 0, 1)
	x, y = x+ox, y+oy
	plane := func(z int32) (c [4]float32) {
		c00, c10, c01, c11 := read(x, y, z), read(x+1, y, z), read(x, y+1, z), read(x+1, y+1, z)
		for i := range c {
			a := c00[i] + (c10[i]-c00[i])*fx
			b := c01[i] + (c11[i]-c01[i])*fx
			c[i] = a + (b-a)*fy
		}
		return c
	}
	if op.dim != shader.Dim3D {
		return plane(layer)
	}
	fz := p.w*float32(m.d) - 0.5
	z := floorInt(fz)
	fz = clampLane(fz-float32(z), 0, 1)
	z += oz
	c, d := plane(wrap(z, int32(m.d), s.s.WrapR)), plane(wrap(z+1, int32(m.d), s.s.WrapR))
	for i := range c {
		c[i] += (d[i] - c[i]) * fz
	}
	return c
}

// beyond locates the texel on the adjacent face of a cube map.
func beyond(m *image, face, x, y int32) (int32, int32, int32) {
	n := float32(m.w)
	if uint32(x) >= uint32(m.w) && uint32(y) >= uint32(m.h) { // a corner has no fourth texel
		x = wrap(x, int32(m.w), gpu.ClampToEdge)
	}
	f, u, v := cubeFace(direction(face%6, (float32(x)+0.5)/n, (float32(y)+0.5)/n))
	px, py := wrap(floorInt(u*n), int32(m.w), gpu.ClampToEdge), wrap(floorInt(v*n), int32(m.h), gpu.ClampToEdge)
	f += (face / 6) * 6
	return px, py, f
}

// gatherTexels returns the bottom-left, bottom-right, top-right and top-left
// components of a bilinear footprint without interpolating between them.
func (w *worker) gatherTexels(s *sampled, op *texOp, o [4]*reg, x, y, z, ref *reg, n int, one uint32) {
	m := &s.t.levels[s.first]
	width, height := int32(m.w), int32(m.h)
	for i := range 4 * n {
		g, k := i/4, i%4
		u := floorInt(x.f()[g][k]*float32(width)-0.5) + int32(op.offset[0])
		v := floorInt(y.f()[g][k]*float32(height)-0.5) + int32(op.offset[1])
		layer := int32(0)
		if op.dim.Cube() {
			layer = w.tex.face[i]
		} else if op.dim == shader.Dim2DArray {
			layer = min(max(floorInt(z.f()[g][k]+0.5), 0), int32(m.d)-1)
		}
		for j, d := range [4][2]int32{{0, 1}, {1, 1}, {1, 0}, {0, 0}} {
			px, py, pz := u+d[0], v+d[1], layer
			if op.dim.Cube() {
				if uint32(px) >= uint32(width) || uint32(py) >= uint32(height) {
					px, py, pz = beyond(m, pz, px, py)
				}
			} else {
				px, py = wrap(px, width, s.s.WrapS), wrap(py, height, s.s.WrapT)
			}
			c := s.t.bits(m, (int(pz)*m.h+int(py))*m.w+int(px))
			if !s.t.plain {
				c = swizzle(s.t.desc.Swizzle, c, one)
			}
			a := c[op.component]
			if ref != nil {
				a = fbits(s.compare(ref.f()[g][k], funbits(a)))
			}
			o[j][g][k] = a
		}
	}
}

func (s *sampled) compare(ref, d float32) float32 {
	if !s.s.Compare {
		return d
	}
	return float32(b2u(compare(s.s.CompareFunc, clampLane(ref, 0, 1), d)))
}

func compare(f gpu.Func, a, b float32) bool {
	switch f {
	case gpu.Less:
		return a < b
	case gpu.Equal:
		return a == b
	case gpu.LessEqual:
		return a <= b
	case gpu.Greater:
		return a > b
	case gpu.NotEqual:
		return a != b
	case gpu.GreaterEqual:
		return a >= b
	case gpu.Always:
		return true
	}
	return false
}

// fetch reads single texels, and those of integer textures any way.
func (w *worker) fetch(s *sampled, t *texIns, o [4]*reg, n int) {
	x, y := &w.r[t.coord[0]], &w.r[t.coord[1]]
	var z *reg
	if t.coord[2] >= 0 {
		z = &w.r[t.coord[2]]
	}
	lod := &w.r[t.lod]
	tx := s.t
	one := fbits(1)
	if t.op.of != shader.Float {
		one = 1
	}
	for i := range 4 * n {
		g, k := i/4, i%4
		c := [4]uint32{0, 0, 0, 0}
		l := int64(int32(lod[g][k])) + int64(s.first)
		sample := 0
		if tx.desc.Samples > 1 {
			// The same operand selects a sample instead of a mip level.
			sample, l = int(l), 0
		}
		px, py, pz := int64(int32(x[g][k]))+int64(t.op.offset[0]), int64(int32(y[g][k]))+int64(t.op.offset[1]), int64(0)
		if z != nil {
			pz = int64(int32(z[g][k])) + int64(t.op.offset[2])
		}
		if l >= int64(s.first) && l <= int64(s.last) && sample >= 0 && sample < tx.desc.Samples {
			m := &tx.levels[l]
			if px >= 0 && py >= 0 && pz >= 0 && px < int64(m.w) && py < int64(m.h) && pz < int64(m.d) {
				at := (int(pz)*m.h+int(py))*m.w + int(px)
				if tx.store == storeDepth {
					at = at*tx.desc.Samples + sample
				} else if sample > 0 && m.mixed[at] != 0 {
					m, at = m.more, 3*at+sample-1
				}
				c = tx.bits(m, at)
				if !tx.plain {
					c = swizzle(tx.desc.Swizzle, c, one)
				}
			}
		}
		o[0][g][k], o[1][g][k], o[2][g][k], o[3][g][k] = c[0], c[1], c[2], c[3]
	}
}

// bits reads a texel as a shader's registers hold it.
func (t *texture) bits(m *image, at int) (c [4]uint32) {
	if t.store == storeInt {
		c[3] = 1
		copy(c[:], m.i[at*t.comps:(at+1)*t.comps])
		return c
	}
	if t.store == storeDepth && m.f == nil {
		return [4]uint32{uint32(m.stencil[at]), 0, 0, 1}
	}
	f := t.texel(m, at)
	return [4]uint32{fbits(f[0]), fbits(f[1]), fbits(f[2]), fbits(f[3])}
}

// sampleInts samples textures of integers, which have no filters.
func (w *worker) sampleInts(s *sampled, t *texIns, o [4]*reg, x, y, z *reg, n int) {
	for i := range 4 * n {
		g, k := i/4, i%4
		_, l, _, _ := s.levels(w.tex.lod[i])
		m := &s.t.levels[l]
		px := wrap(floorInt(x.f()[g][k]*float32(m.w))+int32(t.op.offset[0]), int32(m.w), s.s.WrapS)
		py := wrap(floorInt(y.f()[g][k]*float32(m.h))+int32(t.op.offset[1]), int32(m.h), s.s.WrapT)
		pz := int32(0)
		switch t.op.dim {
		case shader.DimCube, shader.DimCubeArray:
			pz = w.tex.face[i]
		case shader.Dim2DArray:
			pz = min(max(floorInt(z.f()[g][k]+0.5), 0), int32(m.d)-1)
		case shader.Dim3D:
			pz = wrap(floorInt(z.f()[g][k]*float32(m.d))+int32(t.op.offset[2]), int32(m.d), s.s.WrapR)
		}
		c := s.t.bits(m, (int(pz)*m.h+int(py))*m.w+int(px))
		if !s.t.plain {
			c = swizzle(s.t.desc.Swizzle, c, 1)
		}
		o[0][g][k], o[1][g][k], o[2][g][k], o[3][g][k] = c[0], c[1], c[2], c[3]
	}
}
