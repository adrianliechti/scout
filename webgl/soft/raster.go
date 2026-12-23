package soft

import (
	"math/bits"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// rasterScratch is a worker's batch of 2 by 2 pixels that wait for the
// fragment shader.
type rasterScratch struct {
	job   *job
	n     int
	tri   [groups]*triangle
	x, y  [groups]int32
	mask  [groups]uint32 // for each pixel its samples: 4 or 16 bits
	b1    reg            // the weights of the triangles' vertices
	b2    reg
	zs    reg
	iw    reg
	color [4]reg
	other reg
	count int64
}

func (j *job) varyings() []glsl.VaryingScalar { return j.d.Program.(*program).p.Varyings }

// The four samples of a pixel, from its middle, in 1/16 pixels.
var samples4 = [4][2]int32{{-2, -6}, {6, -2}, {-6, 2}, {2, 6}}

// tile draws a tile's share of the jobs.
func (w *worker) tile(d *Driver, tx, ty int, list []int32) {
	r := &w.raster
	x0, y0 := int32(tx<<tileBits), int32(ty<<tileBits)
	x1, y1 := x0+tileSize-1, y0+tileSize-1
	r.job, r.n = nil, 0
	for _, i := range list {
		if i < 0 {
			w.flush()
			d.jobs[^i].erase(int(x0), int(y0), int(x1)+1, int(y1)+1)
			continue
		}
		t := &d.tris[i]
		if j := d.jobs[t.job]; j != r.job {
			w.flush()
			w.finishJob()
			w.use(j.fs, &j.env, j.u)
			r.job = j
		}
		a, b, c, e := max(t.x0, x0), max(t.y0, y0), min(t.x1, x1), min(t.y1, y1)
		switch {
		case t.point:
			w.square(t, a, b, c, e)
		case r.job.target.samples > 1:
			w.fillSamples(t, a, b, c, e)
		default:
			w.fill(t, a, b, c, e)
		}
	}
	w.flush()
	w.finishJob()
}

func (w *worker) finishJob() {
	if j := w.raster.job; j != nil && w.raster.count > 0 {
		j.passed.Add(w.raster.count)
	}
	w.raster.count = 0
}

const (
	blockBits = 3
	blockSize = 1 << blockBits
)

// fill finds the pixels of a triangle in x0..x1, y0..y1 (both in).
func (w *worker) fill(t *triangle, x0, y0, x1, y1 int32) {
	var ax, by, e0 [3]int64
	for i := range 3 {
		ax[i], by[i] = int64(t.a[i])*sub, int64(t.b[i])*sub
		e0[i] = t.c[i] + int64(t.a[i])*(sub/2) + int64(t.b[i])*(sub/2) // at the pixel 0, 0
	}
	if x1-x0 < blockSize && y1-y0 < blockSize {
		w.quads(t, x0, y0, x1, y1, &ax, &by, &e0)
		return
	}
	var far, near [3]int64 // from a block's first pixel to the ones deepest in and out
	for i := range 3 {
		far[i] = (max(ax[i], 0) + max(by[i], 0)) * (blockSize - 1)
		near[i] = (min(ax[i], 0) + min(by[i], 0)) * (blockSize - 1)
	}
	for y := y0 &^ (blockSize - 1); y <= y1; y += blockSize {
		for x := x0 &^ (blockSize - 1); x <= x1; x += blockSize {
			in := true
			out := false
			for i := range 3 {
				e := e0[i] + ax[i]*int64(x) + by[i]*int64(y)
				out = out || e+far[i] < 0
				in = in && e+near[i] >= 0
			}
			if out {
				continue
			}
			if in && x >= x0 && y >= y0 && x+blockSize-1 <= x1 && y+blockSize-1 <= y1 {
				for qy := y; qy < y+blockSize; qy += 2 {
					for qx := x; qx < x+blockSize; qx += 2 {
						w.quad(t, qx, qy, 15)
					}
				}
				continue
			}
			w.quads(t, max(x, x0), max(y, y0), min(x+blockSize-1, x1), min(y+blockSize-1, y1), &ax, &by, &e0)
		}
	}
}

// quads tests every pixel.
func (w *worker) quads(t *triangle, x0, y0, x1, y1 int32, ax, by, e0 *[3]int64) {
	qx0, qy0 := x0&^1, y0&^1
	var row [3]int64
	for i := range 3 {
		row[i] = e0[i] + ax[i]*int64(qx0) + by[i]*int64(qy0)
	}
	for y := qy0; y <= y1; y += 2 {
		a, b, c := row[0], row[1], row[2]
		for x := qx0; x <= x1; x += 2 {
			m := uint32(uint64((a|b|c))>>63) |
				uint32(uint64((a+ax[0])|(b+ax[1])|(c+ax[2]))>>63)<<1 |
				uint32(uint64((a+by[0])|(b+by[1])|(c+by[2]))>>63)<<2 |
				uint32(uint64((a+ax[0]+by[0])|(b+ax[1]+by[1])|(c+ax[2]+by[2]))>>63)<<3
			m ^= 15
			if m != 0 {
				if x < x0 {
					m &= 0b1010
				}
				if x+1 > x1 {
					m &= 0b0101
				}
				if y < y0 {
					m &= 0b1100
				}
				if y+1 > y1 {
					m &= 0b0011
				}
				if m != 0 {
					w.quad(t, x, y, m)
				}
			}
			a, b, c = a+2*ax[0], b+2*ax[1], c+2*ax[2]
		}
		for i := range 3 {
			row[i] += 2 * by[i]
		}
	}
}

// fillSamples is fill for targets with four samples to a pixel.
func (w *worker) fillSamples(t *triangle, x0, y0, x1, y1 int32) {
	var e0 [3]int64
	var so [4][3]int64
	for i := range 3 {
		e0[i] = t.c[i] + int64(t.a[i])*(sub/2) + int64(t.b[i])*(sub/2)
		for s, p := range samples4 {
			so[s][i] = int64(t.a[i])*int64(p[0])*(sub/16) + int64(t.b[i])*int64(p[1])*(sub/16)
		}
	}
	var far, near [3]int64 // for the samples of a block
	const reach = 6 * sub / 16
	for i := range 3 {
		a, b := int64(t.a[i]), int64(t.b[i])
		const most = (blockSize - 1) * sub
		far[i] = max(a*(most+reach), -a*reach) + max(b*(most+reach), -b*reach)
		near[i] = min(a*(most+reach), -a*reach) + min(b*(most+reach), -b*reach)
	}
	for y := y0 &^ (blockSize - 1); y <= y1; y += blockSize {
		for x := x0 &^ (blockSize - 1); x <= x1; x += blockSize {
			in, out := true, false
			var e [3]int64
			for i := range 3 {
				e[i] = e0[i] + (int64(t.a[i])*int64(x)+int64(t.b[i])*int64(y))*sub
				out = out || e[i]+far[i] < 0
				in = in && e[i]+near[i] >= 0
			}
			if out {
				continue
			}
			whole := x >= x0 && y >= y0 && x+blockSize-1 <= x1 && y+blockSize-1 <= y1
			for qy := max(y, y0&^1); qy <= min(y+blockSize-1, y1); qy += 2 {
				for qx := max(x, x0&^1); qx <= min(x+blockSize-1, x1); qx += 2 {
					m := uint32(0xffff)
					if !in {
						m = 0
						for k := range int32(4) {
							px, py := int64(qx-x+k&1)*sub, int64(qy-y+k>>1)*sub
							a, b, c := e[0]+int64(t.a[0])*px+int64(t.b[0])*py, e[1]+int64(t.a[1])*px+int64(t.b[1])*py, e[2]+int64(t.a[2])*px+int64(t.b[2])*py
							for s := range so {
								m |= (uint32(uint64((a+so[s][0])|(b+so[s][1])|(c+so[s][2]))>>63) ^ 1) << (4*uint32(k) + uint32(s))
							}
						}
					}
					if !whole {
						m &= pixels4(qx, qy, x0, y0, x1, y1)
					}
					if m != 0 {
						w.quad(t, qx, qy, m)
					}
				}
			}
		}
	}
}

// pixels4 masks the pixels of a quad inside a rectangle.
func pixels4(x, y, x0, y0, x1, y1 int32) uint32 {
	m := uint32(0xffff)
	if x < x0 {
		m &= 0xf0f0
	}
	if x+1 > x1 {
		m &= 0x0f0f
	}
	if y < y0 {
		m &= 0xff00
	}
	if y+1 > y1 {
		m &= 0x00ff
	}
	return m
}

// square finds the pixels of a point.
func (w *worker) square(t *triangle, x0, y0, x1, y1 int32) {
	n := w.raster.job.target.samples
	l, b, r, top := t.a[0], t.b[0], t.a[1], t.b[1]
	for y := y0 &^ 1; y <= y1; y += 2 {
		for x := x0 &^ 1; x <= x1; x += 2 {
			m := uint32(0)
			for k := range int32(4) {
				px, py := (x+k&1)*sub+sub/2, (y+k>>1)*sub+sub/2
				if x+k&1 < x0 || x+k&1 > x1 || y+k>>1 < y0 || y+k>>1 > y1 {
					continue
				}
				if n == 1 {
					m |= b2u(px >= l && px < r && py >= b && py < top) << k
					continue
				}
				for s, o := range samples4 {
					sx, sy := px+o[0]*(sub/16), py+o[1]*(sub/16)
					m |= b2u(sx >= l && sx < r && sy >= b && sy < top) << (4*k + int32(s))
				}
			}
			if m != 0 {
				w.quad(t, x, y, m)
			}
		}
	}
}

// quad tests four pixels against depth and stencil, when that can be done
// before the shader, and adds them to the batch.
func (w *worker) quad(t *triangle, x, y int32, m uint32) {
	r := &w.raster
	j := r.job
	if j.target.samples > 1 {
		if j.sampleMask != 15 {
			m &= j.sampleMask * 0x1111
		}
	}
	if j.early && (j.depth || j.d.Stencil) {
		if j.target.samples == 1 && !j.d.Stencil {
			m = j.testDepth(t, x, y, m)
		} else {
			m = j.test(t, x, y, m, nil, true)
		}
		if m == 0 {
			return
		}
	} else if !j.early && j.depth && j.fs.out.depth == noOperand && !j.d.Stencil && j.target.samples == 1 {
		// hidden pixels need no shader; those left are tested again, in
		// order, when it is known which are discarded
		if w.hidden(t, x, y, m) {
			return
		}
	}
	if m == 0 {
		return
	}
	if j.early && j.counter != nil {
		r.count += int64(bits.OnesCount32(m))
	}
	n := r.n
	r.tri[n], r.x[n], r.y[n], r.mask[n] = t, x, y, m
	if r.n++; r.n == groups {
		w.flush()
	}
}

func (t *triangle) depths(x, y int32) (z [4]float32) {
	fx, fy := float32(x-t.x0), float32(y-t.y0)
	z[0] = t.z.c + t.z.x*fx + t.z.y*fy
	z[1] = z[0] + t.z.x
	z[2] = z[0] + t.z.y
	z[3] = z[2] + t.z.x
	if t.clamp {
		for i := range z {
			z[i] = clampLane(z[i], 0, 1)
		}
	}
	return z
}

// testDepth tests and writes the depth of four pixels, and returns those
// that pass.
func (j *job) testDepth(t *triangle, x, y int32, m uint32) uint32 {
	z := t.depths(x, y)
	d := &j.target.depth
	at := d.offset + int(y)*d.m.w + int(x)
	f := j.d.DepthFunc
	write := j.d.DepthWrite
	for k := range 4 {
		if m>>k&1 == 0 {
			continue
		}
		p := &d.m.f[at+k&1+k>>1*d.m.w]
		var ok bool
		switch f {
		case webgl.LessEqual:
			ok = z[k] <= *p
		case webgl.Less:
			ok = z[k] < *p
		default:
			ok = compare(f, z[k], *p)
		}
		if !ok {
			m &^= 1 << k
		} else if write {
			*p = z[k]
		}
	}
	return m
}

func (w *worker) hidden(t *triangle, x, y int32, m uint32) bool {
	j := w.raster.job
	z := t.depths(x, y)
	d := &j.target.depth
	at := d.offset + int(y)*d.m.w + int(x)
	for k := range 4 {
		if m>>k&1 != 0 && compare(j.d.DepthFunc, z[k], d.m.f[at+k&1+k>>1*d.m.w]) {
			return false
		}
	}
	return true
}

// test is the general depth and stencil test, for any samples. zs are the
// depths the shader wrote, if it did.
func (j *job) test(t *triangle, x, y int32, m uint32, zs *[4]float32, write bool) uint32 {
	n := j.target.samples
	dep, st := &j.target.depth, &j.target.stencil
	c := &j.d
	side := &c.Back
	if t.front {
		side = &c.Front
	}
	bitsPer := 1
	if n > 1 {
		bitsPer = 4
	}
	for k := range 4 {
		px, py := int(x)+k&1, int(y)+k>>1
		for s := range n {
			bit := uint32(1) << (k*bitsPer + s)
			if m&bit == 0 {
				continue
			}
			var sp *uint8
			if c.Stencil {
				sp = &st.m.stencil[(st.offset+py*st.m.w+px)*n+s]
				if !compare(side.Func, float32(side.Ref&side.ReadMask), float32(*sp&side.ReadMask)) {
					applyStencil(side, side.Fail, sp)
					m &^= bit
					continue
				}
			}
			if j.depth {
				var z float32
				if zs != nil {
					z = clampLane(zs[k], 0, 1)
				} else {
					fx, fy := float32(int32(px)-t.x0), float32(int32(py)-t.y0)
					if n > 1 {
						at := &samples4[s]
						fx += float32(at[0]) * (1.0 / 16)
						fy += float32(at[1]) * (1.0 / 16)
					}
					z = t.z.at(fx, fy)
					if t.clamp {
						z = clampLane(z, 0, 1)
					}
				}
				p := &dep.m.f[(dep.offset+py*dep.m.w+px)*n+s]
				if !compare(c.DepthFunc, z, *p) {
					if sp != nil {
						applyStencil(side, side.DepthFail, sp)
					}
					m &^= bit
					continue
				}
				if write && c.DepthWrite {
					*p = z
				}
			}
			if sp != nil {
				applyStencil(side, side.Pass, sp)
			}
		}
	}
	return m
}

func applyStencil(s *webgl.StencilState, o webgl.StencilOp, p *uint8) {
	old := *p
	v := old
	switch o {
	case webgl.Keep:
		return
	case webgl.Zero:
		v = 0
	case webgl.Replace:
		v = s.Ref
	case webgl.Incr:
		if v < 255 {
			v++
		}
	case webgl.Decr:
		if v > 0 {
			v--
		}
	case webgl.Invert:
		v = ^v
	case webgl.IncrWrap:
		v++
	case webgl.DecrWrap:
		v--
	}
	*p = old&^s.WriteMask | v&s.WriteMask
}

// flush shades the batch and writes its pixels.
func (w *worker) flush() {
	r := &w.raster
	n := r.n
	if n == 0 {
		return
	}
	r.n = 0
	j := r.job
	fs := j.fs
	o := &fs.out
	w.interpolate(j, fs, n)
	per := uint32(1)
	if j.target.samples > 1 {
		per = 4
	}
	if o.killed != noOperand {
		for g := range n {
			m := r.mask[g]
			for k := range uint32(4) {
				w.covered[g][k] = b2u(m>>(k*per)&(1<<per-1) != 0)
			}
		}
	}
	w.run(fs, n)
	if !j.early {
		w.late(j, n, per)
	}
	for i := range j.target.n {
		if j.blend[i] == blendSkip {
			continue
		}
		var c [4]*reg
		for k := range c {
			if o.colors[i][k] == noOperand {
				c[k] = &w.raster.other
				continue
			}
			c[k] = w.at(o.colors[i][k], &r.color[k], n)
		}
		w.write(j, i, &c, n)
	}
}

// late takes out the pixels the shader discarded and tests the rest.
func (w *worker) late(j *job, n int, per uint32) {
	r := &w.raster
	o := &j.fs.out
	var scratch reg
	if o.killed != noOperand {
		k := w.at(o.killed, &scratch, n)
		for g := range n {
			for i := range uint32(4) {
				if k[g][i] != 0 {
					r.mask[g] &^= (1<<per - 1) << (i * per)
				}
			}
		}
	}
	if j.d.AlphaToCoverage && j.target.samples > 1 && o.colors[0][3] != noOperand {
		a := w.at(o.colors[0][3], &scratch, n).f()
		for g := range n {
			for i := range uint32(4) {
				c := min(uint32(clampLane(a[g][i], 0, 1)*5), 4)
				r.mask[g] &^= (15 &^ (1<<c - 1)) << (4 * i)
			}
		}
	}
	var zs *reg
	if o.depth != noOperand {
		zs = w.at(o.depth, &scratch, n)
	}
	for g := range n {
		if r.mask[g] == 0 {
			continue
		}
		if j.depth || j.d.Stencil {
			var z *[4]float32
			if zs != nil {
				z = &zs.f()[g]
			}
			r.mask[g] = j.test(r.tri[g], r.x[g], r.y[g], r.mask[g], z, true)
		}
		if j.counter != nil {
			r.count += int64(bits.OnesCount32(r.mask[g]))
		}
	}
}

// interpolate sets the fragment shader's inputs.
func (w *worker) interpolate(j *job, fs *code, n int) {
	if len(fs.inputs) == 0 {
		return
	}
	r := &w.raster
	needW := false
	for _, in := range fs.inputs {
		if in.from < inSpecial || in.from == inFragW {
			needW = true
		}
	}
	if needW {
		b1, b2, iw := r.b1.f(), r.b2.f(), r.iw.f()
		for g := range n {
			t := r.tri[g]
			fx, fy := float32(r.x[g]-t.x0), float32(r.y[g]-t.y0)
			p, q := &b1[g], &b2[g]
			if t.point {
				*p, *q, iw[g] = [4]float32{}, [4]float32{}, [4]float32{t.iw[0], t.iw[0], t.iw[0], t.iw[0]}
				continue
			}
			p[0], q[0] = t.w1.at(fx, fy), t.w2.at(fx, fy)
			p[1], q[1] = p[0]+t.w1.x, q[0]+t.w2.x
			p[2], q[2] = p[0]+t.w1.y, q[0]+t.w2.y
			p[3], q[3] = p[2]+t.w1.x, q[2]+t.w2.x
			if t.flat {
				iw[g] = [4]float32{t.iw[0], t.iw[0], t.iw[0], t.iw[0]}
				continue
			}
			i1, i2 := t.iw[1]-t.iw[0], t.iw[2]-t.iw[0]
			for k := range p {
				v := t.iw[0] + p[k]*i1 + q[k]*i2
				iw[g][k] = v
				v = 1 / v
				p[k] *= t.iw[1] * v
				q[k] *= t.iw[2] * v
			}
		}
	}
	vary := j.varyings()
	for _, in := range fs.inputs {
		d := &w.r[in.reg]
		f := d.f()
		if in.from >= inSpecial {
			for g := range n {
				t := r.tri[g]
				p := &f[g]
				x, y := float32(r.x[g]), float32(r.y[g])
				switch in.from {
				case inFragX:
					*p = [4]float32{x + 0.5, x + 1.5, x + 0.5, x + 1.5}
				case inFragY:
					*p = [4]float32{y + 0.5, y + 0.5, y + 1.5, y + 1.5}
				case inFragZ:
					*p = t.depths(r.x[g], r.y[g])
				case inFragW:
					*p = r.iw.f()[g]
				case inFront:
					v := b2u(t.front)
					d[g] = [4]uint32{v, v, v, v}
				case inPointX, inPointY:
					pl := &t.w1
					if in.from == inPointY {
						pl = &t.w2
					}
					if !t.point {
						*p = [4]float32{}
						continue
					}
					v := pl.at(float32(r.x[g]-t.x0), float32(r.y[g]-t.y0))
					*p = [4]float32{v, v + pl.x, v + pl.y, v + pl.x + pl.y}
				}
			}
			continue
		}
		k := 4 + int(in.from)
		verts, stride := j.verts, j.stride
		if vary[in.from].Flat {
			for g := range n {
				t := r.tri[g]
				v := verts[int(t.v[t.provoking])*stride+k]
				f[g] = [4]float32{v, v, v, v}
			}
			continue
		}
		b1, b2 := r.b1.f(), r.b2.f()
		for g := range n {
			t := r.tri[g]
			v0 := verts[int(t.v[0])*stride+k]
			d1, d2 := verts[int(t.v[1])*stride+k]-v0, verts[int(t.v[2])*stride+k]-v0
			p, a, b := &f[g], &b1[g], &b2[g]
			p[0] = v0 + a[0]*d1 + b[0]*d2
			p[1] = v0 + a[1]*d1 + b[1]*d2
			p[2] = v0 + a[2]*d1 + b[2]*d2
			p[3] = v0 + a[3]*d1 + b[3]*d2
		}
	}
}
