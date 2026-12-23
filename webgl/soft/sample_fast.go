package soft

import (
	"encoding/binary"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// texKind says how texels lie in memory.
type texKind uint8

const (
	kindOther texKind = iota
	kind8
	kindSRGB
	kindFloat
	kindFew      // one or two bytes
	kindFewFloat // one or two floats
)

func (t *texture) kind() texKind {
	switch {
	case t.store == storeFloat && t.comps < 3:
		return kindFewFloat
	case t.store == store8 && t.comps < 3 && !t.srgb:
		return kindFew
	case t.comps != 4:
	case t.store == storeFloat:
		return kindFloat
	case t.store == store8 && t.srgb:
		return kindSRGB
	case t.store == store8:
		return kind8
	}
	return kindOther
}

// fast tells whether sampleFast can do an operation.
func (s *sampled) fast(op *texOp) bool {
	return s.kind != kindOther && op.of == glsl.Float && op.ref == none && op.offset == [3]int{} &&
		(op.dim == glsl.Dim2D || op.dim == glsl.DimCube || op.dim == glsl.Dim2DArray)
}

// sampleFast reads the commonest textures. With probes, level has set the
// number of them for each lane, and along what they are.
func (w *worker) sampleFast(s *sampled, op *texOp, o [4]*reg, x, y, z *reg, n int, probes bool) {
	o0, o1, o2, o3 := o[0].f(), o[1].f(), o[2].f(), o[3].f()
	r := reader{s: s, op: op, ws: s.s.WrapS, wt: s.s.WrapT, comps: s.t.comps}
	if op.dim == glsl.DimCube {
		r.ws, r.wt = webgl.ClampToEdge, webgl.ClampToEdge
	}
	lod := &w.tex.lod
	for g := range n {
		l := lod[4*g : 4*g+4 : 4*g+4]
		filter, a, b, f := s.levels(l[0])
		same := l[1] == l[0] && l[2] == l[0] && l[3] == l[0]
		us, vs := &x.f()[g], &y.f()[g]
		for k := range 4 {
			if !same && k > 0 {
				filter, a, b, f = s.levels(l[k])
			}
			r.filter = filter
			u, v := us[k], vs[k]
			if op.dim == glsl.DimCube {
				r.layer = w.tex.face[4*g+k]
			} else if z != nil {
				r.layer = min(max(floorInt(z.f()[g][k]+0.5), 0), int32(s.t.levels[a].d)-1)
			}
			if !probes || w.tex.face[4*g+k] == 1 {
				c0, c1, c2, c3 := r.read(&s.t.levels[a], u, v)
				if f > 0 && a != b {
					d0, d1, d2, d3 := r.read(&s.t.levels[b], u, v)
					c0, c1, c2, c3 = c0+(d0-c0)*f, c1+(d1-c1)*f, c2+(d2-c2)*f, c3+(d3-c3)*f
				}
				o0[g][k], o1[g][k], o2[g][k], o3[g][k] = c0, c1, c2, c3
				continue
			}
			m := int(w.tex.face[4*g+k])
			var e0, e1, e2, e3 float32
			step := 1 / float32(m)
			du, dv := w.tex.a.f()[g][k]*step, w.tex.b.f()[g][k]*step
			at := 0.5 - 0.5*float32(m)
			u, v = u+du*at, v+dv*at
			for range m {
				c0, c1, c2, c3 := r.read(&s.t.levels[a], u, v)
				if f > 0 && a != b {
					d0, d1, d2, d3 := r.read(&s.t.levels[b], u, v)
					c0, c1, c2, c3 = c0+(d0-c0)*f, c1+(d1-c1)*f, c2+(d2-c2)*f, c3+(d3-c3)*f
				}
				e0, e1, e2, e3 = e0+c0, e1+c1, e2+c2, e3+c3
				u, v = u+du, v+dv
			}
			o0[g][k], o1[g][k], o2[g][k], o3[g][k] = e0*step, e1*step, e2*step, e3*step
		}
	}
	if !s.t.plain {
		s.t.arrange(o, n)
	}
}

// arrange puts the components where the format has them.
func (t *texture) arrange(o [4]*reg, n int) {
	to := t.desc.Swizzle
	if t.comps == 1 && to == [4]uint8{0, webgl.SwizzleZero, webgl.SwizzleZero, webgl.SwizzleOne} ||
		t.comps == 2 && to == [4]uint8{0, 1, webgl.SwizzleZero, webgl.SwizzleOne} {
		return // as read has them
	}
	for g := range n {
		for k := range 4 {
			c := swizzle(to, [4]uint32{o[0][g][k], o[1][g][k], o[2][g][k], o[3][g][k]}, fbits(1))
			o[0][g][k], o[1][g][k], o[2][g][k], o[3][g][k] = c[0], c[1], c[2], c[3]
		}
	}
}

// reader reads a texture's levels at points.
type reader struct {
	s      *sampled
	op     *texOp
	ws, wt webgl.Wrap
	filter webgl.Filter
	layer  int32 // or face
	comps  int
}

func (r *reader) read(m *image, u, v float32) (c0, c1, c2, c3 float32) {
	w, h := int32(m.w), int32(m.h)
	base := 0
	if r.layer > 0 {
		base = int(r.layer) * m.w * m.h * 4
	}
	kind := r.s.kind
	if kind >= kindFew {
		return r.readFew(m, u, v)
	}
	if r.filter == webgl.Nearest {
		at := base + (int(wrap(floorInt(v*float32(h)), h, r.wt))*m.w+int(wrap(floorInt(u*float32(w)), w, r.ws)))*4
		switch kind {
		case kindFloat:
			p := m.f[at : at+4 : at+4]
			return p[0], p[1], p[2], p[3]
		case kindSRGB:
			p := m.u8[at : at+4 : at+4]
			return linear[p[0]], linear[p[1]], linear[p[2]], float32(p[3]) * (1.0 / 255)
		}
		p := m.u8[at : at+4 : at+4]
		return float32(p[0]) * (1.0 / 255), float32(p[1]) * (1.0 / 255), float32(p[2]) * (1.0 / 255), float32(p[3]) * (1.0 / 255)
	}
	// four texels are mixed, by weights of 8 bits as in GPUs
	fx, fy := u*float32(w)*256-128, v*float32(h)*256-128
	ix, iy := floorInt(fx), floorInt(fy)
	x0, y0 := ix>>8, iy>>8
	a, b := uint32(ix&255), uint32(iy&255)
	x1, y1 := x0+1, y0+1
	if x0 < 0 || x1 >= w || y0 < 0 || y1 >= h {
		if r.op.dim == glsl.DimCube { // over the edge, on another face
			c := r.s.level(r.op, m, r.filter, point{u: u, v: v, face: r.layer})
			return c[0], c[1], c[2], c[3]
		}
		x0, x1 = wrap(x0, w, r.ws), wrap(x1, w, r.ws)
		y0, y1 = wrap(y0, h, r.wt), wrap(y1, h, r.wt)
	}
	w11 := a * b >> 8
	w10 := a - w11
	w01 := b - w11
	w00 := 256 - a - w01
	i0, i1 := base+int(y0)*m.w*4, base+int(y1)*m.w*4
	at00, at10, at01, at11 := i0+int(x0)*4, i0+int(x1)*4, i1+int(x0)*4, i1+int(x1)*4
	if kind == kind8 {
		p := m.u8
		c := pairs(p[at00:at00+4])*uint64(w00) + pairs(p[at10:at10+4])*uint64(w10) + pairs(p[at01:at01+4])*uint64(w01) + pairs(p[at11:at11+4])*uint64(w11)
		const scale = 1.0 / (255 * 256)
		return float32(int32(c&0xffff)) * scale, float32(int32(c>>32&0xffff)) * scale, float32(int32(c>>16&0xffff)) * scale, float32(int32(c>>48)) * scale
	}
	const scale = 1.0 / 256
	f00, f10, f01, f11 := float32(int32(w00))*scale, float32(int32(w10))*scale, float32(int32(w01))*scale, float32(int32(w11))*scale
	if kind == kindFloat {
		p, q, s, t := m.f[at00:at00+4:at00+4], m.f[at10:at10+4:at10+4], m.f[at01:at01+4:at01+4], m.f[at11:at11+4:at11+4]
		return p[0]*f00 + q[0]*f10 + s[0]*f01 + t[0]*f11, p[1]*f00 + q[1]*f10 + s[1]*f01 + t[1]*f11,
			p[2]*f00 + q[2]*f10 + s[2]*f01 + t[2]*f11, p[3]*f00 + q[3]*f10 + s[3]*f01 + t[3]*f11
	}
	p, q, s, t := m.u8[at00:at00+4:at00+4], m.u8[at10:at10+4:at10+4], m.u8[at01:at01+4:at01+4], m.u8[at11:at11+4:at11+4]
	return linear[p[0]]*f00 + linear[q[0]]*f10 + linear[s[0]]*f01 + linear[t[0]]*f11,
		linear[p[1]]*f00 + linear[q[1]]*f10 + linear[s[1]]*f01 + linear[t[1]]*f11,
		linear[p[2]]*f00 + linear[q[2]]*f10 + linear[s[2]]*f01 + linear[t[2]]*f11,
		(float32(p[3])*f00 + float32(q[3])*f10 + float32(s[3])*f01 + float32(t[3])*f11) * (1.0 / 255)
}

// readFew is read for textures of one or two components.
func (r *reader) readFew(m *image, u, v float32) (c0, c1, c2, c3 float32) {
	w, h := int32(m.w), int32(m.h)
	n := r.comps
	base := int(r.layer) * m.w * m.h
	if r.filter == webgl.Nearest {
		at := (base + int(wrap(floorInt(v*float32(h)), h, r.wt))*m.w + int(wrap(floorInt(u*float32(w)), w, r.ws))) * n
		if r.s.kind == kindFew {
			if n > 1 {
				c1 = float32(m.u8[at+1]) * (1.0 / 255)
			}
			return float32(m.u8[at]) * (1.0 / 255), c1, 0, 1
		}
		if n > 1 {
			c1 = m.f[at+1]
		}
		return m.f[at], c1, 0, 1
	}
	fx, fy := u*float32(w)*256-128, v*float32(h)*256-128
	ix, iy := floorInt(fx), floorInt(fy)
	x0, y0 := ix>>8, iy>>8
	a, b := float32(ix&255)*(1.0/256), float32(iy&255)*(1.0/256)
	x1, y1 := x0+1, y0+1
	if x0 < 0 || x1 >= w || y0 < 0 || y1 >= h {
		if r.op.dim == glsl.DimCube {
			c := r.s.level(r.op, m, r.filter, point{u: u, v: v, face: r.layer})
			return c[0], c[1], c[2], c[3]
		}
		x0, x1 = wrap(x0, w, r.ws), wrap(x1, w, r.ws)
		y0, y1 = wrap(y0, h, r.wt), wrap(y1, h, r.wt)
	}
	i0, i1 := base+int(y0)*m.w, base+int(y1)*m.w
	at00, at10, at01, at11 := (i0+int(x0))*n, (i0+int(x1))*n, (i1+int(x0))*n, (i1+int(x1))*n
	mix := func(p, q, s, t float32) float32 {
		p, q = p+(q-p)*a, s+(t-s)*a
		return p + (q-p)*b
	}
	if r.s.kind == kindFew {
		p := m.u8
		if n > 1 {
			c1 = mix(float32(p[at00+1]), float32(p[at10+1]), float32(p[at01+1]), float32(p[at11+1])) * (1.0 / 255)
		}
		return mix(float32(p[at00]), float32(p[at10]), float32(p[at01]), float32(p[at11])) * (1.0 / 255), c1, 0, 1
	}
	p := m.f
	if n > 1 {
		c1 = mix(p[at00+1], p[at10+1], p[at01+1], p[at11+1])
	}
	return mix(p[at00], p[at10], p[at01], p[at11]), c1, 0, 1
}

// pairs gives each byte of a texel 16 bits, in the order 0, 2, 1, 3.
func pairs(b []byte) uint64 {
	v := uint64(binary.LittleEndian.Uint32(b))
	return v&0x00ff00ff | v&0xff00ff00<<24
}
