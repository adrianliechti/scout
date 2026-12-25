package soft

import (
	"math/bits"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

// rasterScratch is a worker's batch of 2 by 2 pixels that wait for the
// fragment shader.
type rasterScratch struct {
	job    *job
	n      int
	tri    [groups]*triangle
	x, y   [groups]int32
	sample int
	mask   [groups]uint32 // for each pixel its samples: 4 or 16 bits
	b1     reg            // the weights of the triangles' vertices
	b2     reg
	zs     reg
	iw     reg
	color  [4]reg
	other  reg
	count  int64
}

func (j *job) varyings() []shader.VaryingScalar { return j.d.Program.(*program).p.Varyings }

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
		default:
			w.fill(t, a, b, c, e, r.job.target.samples > 1)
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

// side is a triangle's edge along the rows of quads: from what quad on, or
// up to what quad, a row's samples can be inside, and all are.
type side struct{ some, all, step float64 }

// fill finds the pixels of a triangle in x0..x1, y0..y1 (both in), or with
// four samples to a pixel those.
func (w *worker) fill(t *triangle, x0, y0, x1, y1 int32, multi bool) {
	qx, qy := x0&^1, y0&^1
	last := (x1 - qx) >> 1
	var e, dx, dy, lo [3]int64 // at a quad's first pixel, from quad to quad, and its least
	var at [16][3]int64        // the samples of a quad from there
	// left and right edges: at most two of each
	const none = 1e9
	left, right := [2]side{{-none, -none, 0}, {-none, -none, 0}}, [2]side{{none, none, 0}, {none, none, 0}}
	nl, nr := 0, 0
	level := -1 // a horizontal edge
	for i := range 3 {
		a, b := int64(t.a[i]), int64(t.b[i])
		ax, by := a*sub, b*sub
		e[i] = t.c[i] + ax*int64(qx) + by*int64(qy) + a*(sub/2) + b*(sub/2)
		dx[i], dy[i] = 2*ax, 2*by
		least, most := min(ax, 0)+min(by, 0), max(ax, 0)+max(by, 0)
		if multi {
			l, m := int64(0), int64(0)
			for s, p := range samples4 {
				o := (a*int64(p[0]) + b*int64(p[1])) * (sub / 16)
				l, m = min(l, o), max(m, o)
				at[s][i], at[4+s][i], at[8+s][i], at[12+s][i] = o, o+ax, o+by, o+ax+by
			}
			least, most = least+l, most+m
		} else {
			at[1][i], at[2][i], at[3][i] = ax, by, ax+by
		}
		lo[i] = least
		if last == 0 {
			continue
		}
		switch {
		case a > 0:
			inv := -1 / float64(dx[i])
			left[nl] = side{float64(e[i]+most) * inv, float64(e[i]+least) * inv, float64(dy[i]) * inv}
			nl++
		case a < 0:
			inv := -1 / float64(dx[i])
			right[nr] = side{float64(e[i]+most) * inv, float64(e[i]+least) * inv, float64(dy[i]) * inv}
			nr++
		default:
			level = i
		}
	}
	n := 4
	if multi {
		n = 16
	}
	end := float64(last)
	for y := qy; y <= y1; y += 2 {
		rows := uint32(0xffff)
		if y < y0 {
			rows &= 0xff00
		}
		if y+1 > y1 {
			rows &= 0x00ff
		}
		from, to := int32(0), last     // the quads to look at
		in, out := int32(0), int32(-1) // those that are whole
		if last > 0 {
			// (a little more, and less, than what the edges say: the tests
			// of the samples are exact)
			const bit = 1e-6
			l, r := &left[0], &right[0]
			a, b, c, d := l.some, l.all, r.some, r.all
			l.some, l.all, r.some, r.all = a+l.step, b+l.step, c+r.step, d+r.step
			if nl > 1 {
				l = &left[1]
				if l.some > a {
					a = l.some
				}
				if l.all > b {
					b = l.all
				}
				l.some, l.all = l.some+l.step, l.all+l.step
			} else if nr > 1 {
				r = &right[1]
				if r.some < c {
					c = r.some
				}
				if r.all < d {
					d = r.all
				}
				r.some, r.all = r.some+r.step, r.all+r.step
			}
			if a > c+bit || a > end+bit || c < -bit { // nothing here
				e[0], e[1], e[2] = e[0]+dy[0], e[1]+dy[1], e[2]+dy[2]
				continue
			}
			if a > 0 {
				from = int32(a + (1 - bit))
			}
			if c < end {
				to = int32(c + bit)
			}
			if in = last + 1; b < 0 {
				in = 0
			} else if b < end {
				in = int32(b + (1 + bit))
			}
			if out = last; d < 0 {
				out = -1
			} else if d <= end {
				out = int32(d+(1-bit)) - 1
			}
			if level >= 0 && e[level]+lo[level] < 0 {
				out = -1
			}
		}
		for q := from; q <= to; q++ {
			m := uint32(0xffff)
			if q < in || q > out {
				a, b, c := e[0]+dx[0]*int64(q), e[1]+dx[1]*int64(q), e[2]+dx[2]*int64(q)
				m = 0
				for s := n - 1; s >= 0; s-- {
					o := &at[s&15]
					m = m<<1 | uint32(uint64((a+o[0])|(b+o[1])|(c+o[2]))>>63)
				}
				if m ^= 0xffff; !multi { // (four of the samples count)
					m = whole[m&15]
				}
			}
			m &= rows
			if q == 0 && qx < x0 {
				m &= 0xf0f0
			}
			if q == last && qx+2*q+1 > x1 {
				m &= 0x0f0f
			}
			if m != 0 {
				if !multi {
					m = m&1 | m>>3&2 | m>>6&4 | m>>9&8
				}
				w.quad(t, qx+2*q, y, m)
			}
		}
		e[0], e[1], e[2] = e[0]+dy[0], e[1]+dy[1], e[2]+dy[2]
	}
}

// whole has the masks of whole pixels for those of single samples.
var whole = func() (t [16]uint32) {
	for m := range t {
		for k := range 4 {
			t[m] |= uint32(m>>k&1) * 15 << (4 * k)
		}
	}
	return t
}()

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
	if j.sampleMask == 0 {
		return
	}
	if j.target.samples > 1 {
		if j.sampleMask != 15 {
			m &= j.sampleMask * 0x1111
		}
	}
	if j.early && (j.depth || j.d.Stencil) {
		if j.d.Stencil {
			m = j.test(t, x, y, m, nil, true)
		} else if j.target.samples == 1 {
			m = j.testDepth(t, x, y, m)
		} else {
			m = j.testDepths(t, x, y, m)
		}
		if m == 0 {
			return
		}
	} else if !j.early && !j.fs.writes && j.depth && j.fs.out.depth == noOperand && !j.d.Stencil {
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
		case gpu.LessEqual:
			ok = z[k] <= *p
		case gpu.Less:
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

// testDepths is testDepth for four samples to a pixel.
func (j *job) testDepths(t *triangle, x, y int32, m uint32) uint32 {
	d := &j.target.depth
	at := d.offset + int(y)*d.m.w + int(x)
	f := j.d.DepthFunc
	write := j.d.DepthWrite
	for k := range int32(4) {
		if m>>(4*k)&15 == 0 {
			continue
		}
		row := d.m.f[(at+int(k&1)+int(k>>1)*d.m.w)*4:][:4:4]
		z := t.samples(x+k&1, y+k>>1)
		for s := range row {
			bit := uint32(1) << (int(4*k) + s)
			if m&bit == 0 {
				continue
			}
			var ok bool
			switch f {
			case gpu.LessEqual:
				ok = z[s] <= row[s]
			case gpu.Less:
				ok = z[s] < row[s]
			default:
				ok = compare(f, z[s], row[s])
			}
			if !ok {
				m &^= bit
			} else if write {
				row[s] = z[s]
			}
		}
	}
	return m
}

// samples are the depths of a pixel's samples, just as test has them.
func (t *triangle) samples(x, y int32) (z [4]float32) {
	fx, fy := float32(x-t.x0), float32(y-t.y0)
	for s := range z {
		o := &samples4[s]
		z[s] = t.z.at(fx+float32(o[0])*(1.0/16), fy+float32(o[1])*(1.0/16))
		if t.clamp {
			z[s] = clampLane(z[s], 0, 1)
		}
	}
	return z
}

// hidden tells whether four pixels are behind what is there.
func (w *worker) hidden(t *triangle, x, y int32, m uint32) bool {
	j := w.raster.job
	d := &j.target.depth
	at := d.offset + int(y)*d.m.w + int(x)
	if j.target.samples > 1 {
		for k := range int32(4) {
			if m>>(4*k)&15 == 0 {
				continue
			}
			row := d.m.f[(at+int(k&1)+int(k>>1)*d.m.w)*4:][:4:4]
			z := t.samples(x+k&1, y+k>>1)
			for s := range row {
				if m>>(int(4*k)+s)&1 != 0 && compare(j.d.DepthFunc, z[s], row[s]) {
					return false
				}
			}
		}
		return true
	}
	z := t.depths(x, y)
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

func applyStencil(s *gpu.StencilState, o gpu.StencilOp, p *uint8) {
	old := *p
	v := old
	switch o {
	case gpu.Keep:
		return
	case gpu.Zero:
		v = 0
	case gpu.Replace:
		v = s.Ref
	case gpu.Incr:
		if v < 255 {
			v++
		}
	case gpu.Decr:
		if v > 0 {
			v--
		}
	case gpu.Invert:
		v = ^v
	case gpu.IncrWrap:
		v++
	case gpu.DecrWrap:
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
	r.sample = 0
	if j.fs.perSample && j.target.samples > 1 {
		// Keep the quad intact for derivatives, restricting writes
		// and side effects to the sample being shaded.
		coverage := r.mask
		for s := range j.target.samples {
			var active uint32
			for g := range n {
				r.mask[g] = coverage[g] & (0x1111 << s)
				active |= r.mask[g]
			}
			if active != 0 {
				r.sample = s
				w.shade(j, n)
			}
		}
		return
	}
	w.shade(j, n)
}

func (w *worker) shade(j *job, n int) {
	r := &w.raster
	fs := j.fs
	o := &fs.out
	w.interpolate(j, fs, n)
	per := uint32(1)
	if j.target.samples > 1 {
		per = 4
	}
	if fs.writes || o.killed != noOperand {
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
	if o.sampleMask != noOperand {
		mask := w.at(o.sampleMask, &scratch, n)
		for g := range n {
			for i := range uint32(4) {
				r.mask[g] &^= ((1<<per - 1) &^ mask[g][i]) << (i * per)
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
				case inSampleID:
					v := uint32(r.sample)
					d[g] = [4]uint32{v, v, v, v}
				case inSampleMask:
					per := j.target.samples
					for k := range 4 {
						d[g][k] = r.mask[g] >> (k * per) & (1<<per - 1)
					}
				case inPrimitiveID:
					v := t.primitive
					d[g] = [4]uint32{v, v, v, v}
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
		v := vary[in.from]
		if v.Linear || j.target.samples > 1 && (v.Centroid || v.Sample) {
			for g := range n {
				t := r.tri[g]
				v0 := verts[int(t.v[0])*stride+k]
				d1, d2 := verts[int(t.v[1])*stride+k]-v0, verts[int(t.v[2])*stride+k]-v0
				for i := range 4 {
					p, q := r.weights(g, i, v)
					f[g][i] = v0 + p*d1 + q*d2
				}
			}
			continue
		}
		b1, b2 := r.b1.f(), r.b2.f()
		var last *triangle
		var v0, d1, d2 float32
		for g := range n {
			if t := r.tri[g]; t != last {
				last = t
				v0 = verts[int(t.v[0])*stride+k]
				d1, d2 = verts[int(t.v[1])*stride+k]-v0, verts[int(t.v[2])*stride+k]-v0
			}
			p, a, b := &f[g], &b1[g], &b2[g]
			p[0] = v0 + a[0]*d1 + b[0]*d2
			p[1] = v0 + a[1]*d1 + b[1]*d2
			p[2] = v0 + a[2]*d1 + b[2]*d2
			p[3] = v0 + a[3]*d1 + b[3]*d2
		}
	}
}

// weights evaluates interpolation other than the common perspective
// case at the pixel center. For a partially covered pixel, a covered
// sample gives a centroid within the primitive.
func (r *rasterScratch) weights(g, i int, v shader.VaryingScalar) (float32, float32) {
	t := r.tri[g]
	if t.point {
		return 0, 0
	}
	x, y := float32(r.x[g]-t.x0)+float32(i&1), float32(r.y[g]-t.y0)+float32(i>>1)
	if r.job.target.samples > 1 {
		s := -1
		if v.Sample {
			s = r.sample
		} else if m := r.mask[g] >> (i * 4) & 15; v.Centroid && m != 0 && m != 15 {
			s = bits.TrailingZeros32(m)
		}
		if s >= 0 {
			x += float32(samples4[s][0]) / 16
			y += float32(samples4[s][1]) / 16
		}
	}
	p, q := t.w1.at(x, y), t.w2.at(x, y)
	if !v.Linear && !t.flat {
		w := 1 / (t.iw[0] + p*(t.iw[1]-t.iw[0]) + q*(t.iw[2]-t.iw[0]))
		p, q = p*t.iw[1]*w, q*t.iw[2]*w
	}
	return p, q
}
