package soft

import (
	"github.com/adrianliechti/scout/gpu"
)

// blendKind is how a color goes into a target.
type blendKind uint8

const (
	blendSkip      blendKind = iota // it doesn't
	blendNone                       // it replaces what is there
	blendOver                       // over it, premultiplied by its alpha
	blendAlpha                      // over it, not premultiplied
	blendAlphaBoth                  // the same, with alpha multiplied by itself too
	blendAdd                        // added to it
	blendAddAlpha                   // added to it, multiplied by its alpha
	blendGeneral                    // any other way
	blendKeep      blendKind = 0x80 // with one of the others: the alpha there stays
)

func kindOf(b gpu.BlendState, t *texture) blendKind {
	if t.comps != 4 || t.srgb || t.store != store8 && t.desc.Format != gpu.RGBA16F && t.desc.Format != gpu.RGBA32F {
		return blendGeneral
	}
	var keep blendKind
	switch b.Write {
	case [4]bool{true, true, true, true}:
	case [4]bool{true, true, true, false}:
		keep = blendKeep
		b.SrcA, b.DstA, b.OpA = b.Src, b.Dst, b.Op // any will do
		if b.Src == gpu.SrcAlpha && b.Dst == gpu.OneMinusSrcAlpha {
			b.SrcA = gpu.FactorOne
		}
	default:
		return blendGeneral
	}
	if !b.Enabled {
		return blendNone | keep
	}
	if b.Op != gpu.BlendAdd || b.OpA != gpu.BlendAdd || b.Dst != b.DstA {
		return blendGeneral
	}
	switch [3]gpu.Factor{b.Src, b.SrcA, b.Dst} {
	case [3]gpu.Factor{gpu.FactorOne, gpu.FactorOne, gpu.FactorZero}:
		return blendNone | keep
	case [3]gpu.Factor{gpu.FactorOne, gpu.FactorOne, gpu.OneMinusSrcAlpha}:
		return blendOver | keep
	case [3]gpu.Factor{gpu.SrcAlpha, gpu.FactorOne, gpu.OneMinusSrcAlpha}:
		return blendAlpha | keep
	case [3]gpu.Factor{gpu.SrcAlpha, gpu.SrcAlpha, gpu.OneMinusSrcAlpha}:
		return blendAlphaBoth | keep
	case [3]gpu.Factor{gpu.FactorOne, gpu.FactorOne, gpu.FactorOne}:
		return blendAdd | keep
	case [3]gpu.Factor{gpu.SrcAlpha, gpu.SrcAlpha, gpu.FactorOne}:
		return blendAddAlpha | keep
	}
	return blendGeneral
}

// write puts the batch's colors in a target.
func (w *worker) write(j *job, i int, c *[4]*reg, n int) {
	r := &w.raster
	a := &j.target.colors[i]
	if j.target.samples > 1 {
		w.writeSamples(j, i, c, n)
		return
	}
	width := a.m.w
	if kind := j.blend[i]; kind != blendGeneral {
		c0, c1, c2, c3 := c[0].f(), c[1].f(), c[2].f(), c[3].f()
		floats := a.t.store == storeFloat
		for g := range n {
			m := r.mask[g]
			at := a.offset + int(r.y[g])*width + int(r.x[g])
			for k := range 4 {
				if m>>k&1 == 0 {
					continue
				}
				p := (at + k&1 + k>>1*width) * 4
				if floats {
					a.t.putFloat(kind, a.m.f[p:p+4:p+4], c0[g][k], c1[g][k], c2[g][k], c3[g][k])
				} else {
					put8(kind, a.m.u8[p:p+4:p+4], c0[g][k], c1[g][k], c2[g][k], c3[g][k])
				}
			}
		}
		return
	}
	b := j.blending(i)
	for g := range n {
		m := r.mask[g]
		at := a.offset + int(r.y[g])*width + int(r.x[g])
		for k := range 4 {
			if m>>k&1 != 0 {
				a.t.blend(a.m, at+k&1+k>>1*width, [4]uint32{c[0][g][k], c[1][g][k], c[2][g][k], c[3][g][k]}, &b, &j.d.BlendColor)
			}
		}
	}
}

func (j *job) blending(i int) gpu.BlendState {
	if i < len(j.d.Blend) {
		return j.d.Blend[i]
	}
	return gpu.BlendState{Write: [4]bool{true, true, true, true}}
}

func put8(kind blendKind, p []uint8, r, g, b, a float32) {
	if kind&blendKeep != 0 {
		was := p[3]
		put8(kind&^blendKeep, p, r, g, b, a)
		p[3] = was
		return
	}
	if kind == blendNone {
		p[0], p[1], p[2], p[3] = toByte(r), toByte(g), toByte(b), toByte(a)
		return
	}
	r, g, b, a = clampLane(r, 0, 1), clampLane(g, 0, 1), clampLane(b, 0, 1), clampLane(a, 0, 1)
	q := 1 - a
	switch kind {
	case blendAlpha:
		r, g, b = r*a, g*a, b*a
	case blendAlphaBoth:
		r, g, b, a = r*a, g*a, b*a, a*a
	case blendAdd:
		q = 1
	case blendAddAlpha:
		r, g, b, a, q = r*a, g*a, b*a, a*a, 1
	}
	if q <= 0 {
		p[0], p[1], p[2], p[3] = uint8(r*255+0.5), uint8(g*255+0.5), uint8(b*255+0.5), 255
		return
	}
	p[0] = uint8(min(r*255+float32(p[0])*q+0.5, 255))
	p[1] = uint8(min(g*255+float32(p[1])*q+0.5, 255))
	p[2] = uint8(min(b*255+float32(p[2])*q+0.5, 255))
	p[3] = uint8(min(a*255+float32(p[3])*q+0.5, 255))
}

// putFloat is put8 for floats, which aren't clamped.
func (t *texture) putFloat(kind blendKind, p []float32, r, g, b, a float32) {
	blendFloat(kind, p, r, g, b, a)
	if t.desc.Format == gpu.RGBA16F {
		roundHalf(p)
	}
}

func blendFloat(kind blendKind, p []float32, r, g, b, a float32) {
	_ = p[3]
	was := p[3]
	q := 1 - a
	switch kind &^ blendKeep {
	case blendNone:
		p[0], p[1], p[2] = r, g, b
		if kind&blendKeep == 0 {
			p[3] = a
		}
		return
	case blendAlpha:
		r, g, b = r*a, g*a, b*a
	case blendAlphaBoth:
		r, g, b, a = r*a, g*a, b*a, a*a
	case blendAdd:
		q = 1
	case blendAddAlpha:
		r, g, b, a, q = r*a, g*a, b*a, a*a, 1
	}
	p[0], p[1], p[2], p[3] = r+p[0]*q, g+p[1]*q, b+p[2]*q, a+was*q
	if kind&blendKeep != 0 {
		p[3] = was
	}
}

// writeSamples is write for four samples to a pixel: they are kept apart
// only where they differ.
func (w *worker) writeSamples(j *job, i int, c *[4]*reg, n int) {
	r := &w.raster
	a := &j.target.colors[i]
	kind := j.blend[i]
	b := j.blending(i)
	width := a.m.w
	floats := a.t.store == storeFloat
	// (where the alpha stays, the samples may go on to differ in it)
	replaces := kind == blendNone || kind == blendGeneral && !b.Enabled && b.Write == [4]bool{true, true, true, true}
	for g := range n {
		m := r.mask[g]
		at := a.offset + int(r.y[g])*width + int(r.x[g])
		for k := range 4 {
			s := m >> (4 * k) & 15
			if s == 0 {
				continue
			}
			p := at + k&1 + k>>1*width
			v := [4]uint32{c[0][g][k], c[1][g][k], c[2][g][k], c[3][g][k]}
			put := func(m *image, at int) {
				switch {
				case kind == blendGeneral:
					a.t.blend(m, at, v, &b, &j.d.BlendColor)
				case floats:
					a.t.putFloat(kind, m.f[at*4:][:4:4], funbits(v[0]), funbits(v[1]), funbits(v[2]), funbits(v[3]))
				default:
					put8(kind, m.u8[at*4:][:4:4], funbits(v[0]), funbits(v[1]), funbits(v[2]), funbits(v[3]))
				}
			}
			mixed := a.m.mixed[p] != 0
			if s == 15 && (!mixed || replaces) {
				put(a.m, p)
				a.m.mixed[p] = 0
				continue
			}
			if !mixed {
				a.spread(p)
			}
			for q := range 4 {
				if s>>q&1 == 0 {
					continue
				}
				if q == 0 {
					put(a.m, p)
				} else {
					put(a.m.more, 3*p+q-1)
				}
			}
		}
	}
}

// spread copies a pixel's one color to all its samples.
func (a *attachment) spread(p int) {
	n := a.t.comps
	for q := range 3 {
		to := (3*p + q) * n
		switch a.t.store {
		case store8:
			copy(a.m.more.u8[to:to+n], a.m.u8[p*n:])
		case storeFloat:
			copy(a.m.more.f[to:to+n], a.m.f[p*n:])
		case storeInt:
			copy(a.m.more.i[to:to+n], a.m.i[p*n:])
		}
	}
	a.m.mixed[p] = 1
}

func factor(f gpu.Factor, s, d, c *[4]float32, i int) float32 {
	switch f {
	case gpu.FactorOne:
		return 1
	case gpu.SrcColor:
		return s[i]
	case gpu.OneMinusSrcColor:
		return 1 - s[i]
	case gpu.SrcAlpha:
		return s[3]
	case gpu.OneMinusSrcAlpha:
		return 1 - s[3]
	case gpu.DstColor:
		return d[i]
	case gpu.OneMinusDstColor:
		return 1 - d[i]
	case gpu.DstAlpha:
		return d[3]
	case gpu.OneMinusDstAlpha:
		return 1 - d[3]
	case gpu.SrcAlphaSaturate:
		if i == 3 {
			return 1
		}
		return min(s[3], 1-d[3])
	case gpu.ConstColor:
		return c[i]
	case gpu.OneMinusConstColor:
		return 1 - c[i]
	case gpu.ConstAlpha:
		return c[3]
	case gpu.OneMinusConstAlpha:
		return 1 - c[3]
	}
	return 0
}

// blend is the general way to put a color in a texel.
func (t *texture) blend(m *image, at int, v [4]uint32, b *gpu.BlendState, constant *[4]float32) {
	if t.store == storeInt {
		for i := range t.comps {
			if b.Write[i] {
				m.i[at*t.comps+i] = t.narrow(v[i], i)
			}
		}
		return
	}
	s := [4]float32{funbits(v[0]), funbits(v[1]), funbits(v[2]), funbits(v[3])}
	all := b.Write == [4]bool{true, true, true, true}
	if !b.Enabled && all {
		t.setTexel(m, at, s)
		return
	}
	d := t.texel(m, at)
	out := s
	if b.Enabled {
		k := *constant
		if t.store == store8 || t.desc.Format == gpu.RGB10A2 {
			for i := range s {
				s[i], k[i] = clampLane(s[i], 0, 1), clampLane(k[i], 0, 1)
			}
		}
		for i := range out {
			fs, fd, op := b.Src, b.Dst, b.Op
			if i == 3 {
				fs, fd, op = b.SrcA, b.DstA, b.OpA
			}
			x, y := s[i], d[i]
			switch op {
			case gpu.BlendMin:
				out[i] = min(x, y)
				continue
			case gpu.BlendMax:
				out[i] = max(x, y)
				continue
			}
			x, y = x*factor(fs, &s, &d, &k, i), y*factor(fd, &s, &d, &k, i)
			switch op {
			case gpu.BlendAdd:
				out[i] = x + y
			case gpu.BlendSubtract:
				out[i] = x - y
			default:
				out[i] = y - x
			}
		}
	}
	if !all {
		for i := range out {
			if !b.Write[i] {
				out[i] = d[i]
			}
		}
	}
	t.setTexel(m, at, out)
}

// narrow keeps the bits an integer format has.
func (t *texture) narrow(v uint32, channel int) uint32 {
	switch f := t.desc.Format; {
	case f == gpu.RGB10A2UI:
		if channel == 3 {
			return v & 3
		}
		return v & 1023
	case f.Info().Class == gpu.ClassInt:
		switch f.Info().Bytes / f.Info().Comps {
		case 1:
			return uint32(int8(v))
		case 2:
			return uint32(int16(v))
		}
	default:
		switch f.Info().Bytes / f.Info().Comps {
		case 1:
			return uint32(uint8(v))
		case 2:
			return uint32(uint16(v))
		}
	}
	return v
}

// erase does a clear's work in x0..x1, y0..y1.
func (j *job) erase(x0, y0, x1, y1 int) {
	c, t := j.clear, j.target
	x0, y0, x1, y1 = max(x0, j.x0), max(y0, j.y0), min(x1, j.x1), min(y1, j.y1)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	for i := range t.n {
		a := &t.colors[i]
		if a.t == nil || i >= len(c.Color) || !c.Color[i] {
			continue
		}
		// one pixel as it will be, to copy
		all := c.Write == [4]bool{true, true, true, true}
		b := gpu.BlendState{Write: c.Write}
		for y := y0; y < y1; y++ {
			at := a.offset + y*a.m.w + x0
			n := x1 - x0
			if !all {
				for p := at; p < at+n; p++ {
					a.t.blend(a.m, p, c.Value, &b, &[4]float32{})
					if a.m.mixed != nil && a.m.mixed[p] != 0 {
						for q := range 3 {
							a.t.blend(a.m.more, 3*p+q, c.Value, &b, &[4]float32{})
						}
					}
				}
				continue
			}
			a.t.blend(a.m, at, c.Value, &b, &[4]float32{})
			k := a.t.comps
			switch a.t.store {
			case store8:
				repeat(a.m.u8[at*k:(at+n)*k], k)
			case storeFloat:
				repeat(a.m.f[at*k:(at+n)*k], k)
			case storeInt:
				repeat(a.m.i[at*k:(at+n)*k], k)
			}
			if a.m.mixed != nil {
				clear(a.m.mixed[at : at+n])
			}
		}
	}
	if a := &t.depth; c.Depth && a.t != nil && a.m.f != nil {
		s := t.samples
		for y := y0; y < y1; y++ {
			at := a.offset + y*a.m.w
			row := a.m.f[(at+x0)*s : (at+x1)*s]
			row[0] = c.DepthValue
			repeat(row, 1)
		}
	}
	if a := &t.stencil; c.Stencil && a.t != nil && a.m.stencil != nil {
		s := t.samples
		for y := y0; y < y1; y++ {
			at := a.offset + y*a.m.w
			row := a.m.stencil[(at+x0)*s : (at+x1)*s]
			for i := range row {
				row[i] = row[i]&^c.StencilMask | c.StencilValue&c.StencilMask
			}
		}
	}
}

// repeat copies the first n values all over a slice.
func repeat[T any](s []T, n int) {
	for n < len(s) {
		n += copy(s[n:], s[:n])
	}
}

// Blit implements gpu.Driver.
func (d *Driver) Blit(c *gpu.Blit) {
	d.Flush()
	from, to := newTarget(c.From), newTarget(c.To)
	x0, x1, y0, y1 := c.Dst.X, c.Dst.X+c.Dst.W, c.Dst.Y, c.Dst.Y+c.Dst.H
	x0, x1, y0, y1 = min(x0, x1), max(x0, x1), min(y0, y1), max(y0, y1)
	x0, y0 = max(x0, c.Scissor.X, 0), max(y0, c.Scissor.Y, 0)
	x1, y1 = min(x1, c.Scissor.X+c.Scissor.W, to.w), min(y1, c.Scissor.Y+c.Scissor.H, to.h)
	if x0 >= x1 || y0 >= y1 || c.Dst.W == 0 || c.Dst.H == 0 {
		return
	}
	same := c.Src.W == c.Dst.W && c.Src.H == c.Dst.H
	sx, sy := float64(c.Src.W)/float64(c.Dst.W), float64(c.Src.H)/float64(c.Dst.H)
	d.parallel(y1-y0, 16, func(w *worker, i int) {
		y := y0 + i
		fy := float64(c.Src.Y) + (float64(y-c.Dst.Y)+0.5)*sy
		py := floor64(fy)
		if c.Color && from.n > 0 && from.colors[0].t != nil {
			a := &from.colors[0]
			for k := range to.n {
				b := &to.colors[k]
				if b.t == nil {
					continue
				}
				if same && a.t.desc.Format == b.t.desc.Format && py >= 0 && py < from.h {
					// row by row
					off := c.Src.X - c.Dst.X
					l, r := max(x0, -off), min(x1, from.w-off)
					if l < r {
						a.copyRow(b, l+off, py, l, y, r-l)
					}
					continue
				}
				for x := x0; x < x1; x++ {
					fx := float64(c.Src.X) + (float64(x-c.Dst.X)+0.5)*sx
					px := floor64(fx)
					if px < 0 || py < 0 || px >= from.w || py >= from.h {
						continue
					}
					at := b.offset + y*b.m.w + x
					if a.t.store == storeInt {
						if b.t.store == storeInt {
							var v [4]uint32
							copy(v[:], a.m.i[(a.offset+py*a.m.w+px)*a.t.comps:][:a.t.comps])
							b.t.blend(b.m, at, v, &gpu.BlendState{Write: [4]bool{true, true, true, true}}, nil)
						}
						continue
					}
					if !c.Linear || same {
						b.t.setTexel(b.m, at, a.resolved(px, py))
						continue
					}
					gx, gy := fx-0.5, fy-0.5
					ix, iy := floor64(gx), floor64(gy)
					tx, ty := float32(gx-float64(ix)), float32(gy-float64(iy))
					cl := func(v, n int) int { return min(max(v, 0), n-1) }
					p, q := a.resolved(cl(ix, from.w), cl(iy, from.h)), a.resolved(cl(ix+1, from.w), cl(iy, from.h))
					r, s := a.resolved(cl(ix, from.w), cl(iy+1, from.h)), a.resolved(cl(ix+1, from.w), cl(iy+1, from.h))
					for e := range p {
						u := p[e] + (q[e]-p[e])*tx
						v := r[e] + (s[e]-r[e])*tx
						p[e] = u + (v-u)*ty
					}
					b.t.setTexel(b.m, at, p)
				}
			}
		}
		for x := x0; x < x1; x++ {
			if !c.Depth && !c.Stencil {
				break
			}
			px := floor64(float64(c.Src.X) + (float64(x-c.Dst.X)+0.5)*sx)
			if px < 0 || py < 0 || px >= from.w || py >= from.h {
				continue
			}
			for s := range to.samples {
				k := min(s, from.samples-1)
				if a, b := &from.depth, &to.depth; c.Depth && a.t != nil && b.t != nil && a.m.f != nil && b.m.f != nil {
					b.m.f[(b.offset+y*b.m.w+x)*to.samples+s] = a.m.f[(a.offset+py*a.m.w+px)*from.samples+k]
				}
				if a, b := &from.stencil, &to.stencil; c.Stencil && a.t != nil && b.t != nil && a.m.stencil != nil && b.m.stencil != nil {
					b.m.stencil[(b.offset+y*b.m.w+x)*to.samples+s] = a.m.stencil[(a.offset+py*a.m.w+px)*from.samples+k]
				}
			}
		}
	})
}

func floor64(f float64) int {
	i := int(f)
	if float64(i) > f {
		i--
	}
	return i
}

// copyRow copies n resolved pixels.
func (a *attachment) copyRow(b *attachment, x, y, tx, ty, n int) {
	k := a.t.comps
	s, d := a.offset+y*a.m.w+x, b.offset+ty*b.m.w+tx
	switch a.t.store {
	case store8:
		copy(b.m.u8[d*k:(d+n)*k], a.m.u8[s*k:])
	case storeFloat:
		copy(b.m.f[d*k:(d+n)*k], a.m.f[s*k:])
	case storeInt:
		copy(b.m.i[d*k:(d+n)*k], a.m.i[s*k:])
	}
	if a.m.mixed == nil {
		return
	}
	for i, m := range a.m.mixed[s : s+n] {
		if m == 0 {
			continue
		}
		p := s + i
		if a.t.store == store8 && !a.t.srgb {
			q := a.m.more.u8[3*p*k : 3*(p+1)*k]
			for e := range k {
				b.m.u8[(d+i)*k+e] = uint8((uint32(a.m.u8[p*k+e]) + uint32(q[e]) + uint32(q[k+e]) + uint32(q[2*k+e]) + 2) / 4)
			}
			continue
		}
		if a.t.store != storeInt {
			b.t.setTexel(b.m, d+i, a.resolved(x+i, y))
		}
	}
	if b.m.mixed != nil {
		clear(b.m.mixed[d : d+n])
	}
}

// resolved is a pixel's color, over its samples.
func (a *attachment) resolved(x, y int) [4]float32 {
	p := a.offset + y*a.m.w + x
	c := a.t.texel(a.m, p)
	if a.m.mixed == nil || a.m.mixed[p] == 0 {
		return c
	}
	for q := range 3 {
		s := a.t.texel(a.m.more, 3*p+q)
		for e := range c {
			c[e] += s[e]
		}
	}
	for e := range c {
		c[e] *= 0.25
	}
	return c
}
