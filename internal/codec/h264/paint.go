package h264

// Reconstruction: macroblocks are predicted and get their coefficients
// once the whole picture is parsed, its rows in parallel.

type pixel interface{ uint8 | uint16 }

// painter paints macroblocks of a picture; each goroutine has its own.
type painter[P pixel] struct {
	d       *Decoder
	mo      *motion
	planes  [3][]P
	strides [3]int
	w, h    int // in luma samples
	most    int32
	extraY  int // QpBdOffset
	extraC  int

	edge   [24 * 24]P // a reference's block that is partly outside
	second [256]P     // the prediction from list 1
	half   [256]P
	sums   [21 * 16]int32
}

func planesOf[P pixel](f *Frame) *[3][]P {
	if f.Depth > 8 {
		return any(&f.Deep).(*[3][]P)
	}
	return any(&f.Planes).(*[3][]P)
}

func newPainter[P pixel](d *Decoder) *painter[P] {
	f, s := d.cur.frame, d.sps
	return &painter[P]{d: d, mo: d.cur.motion, planes: *planesOf[P](f), strides: f.Strides,
		w: f.Width, h: f.Height, most: 1<<f.Depth - 1, extraY: 6 * (s.depthY - 8), extraC: 6 * (s.depthC - 8)}
}

func (p *painter[P]) clip(v int32) P {
	if uint32(v) > uint32(p.most) {
		v = ^(v >> 31) & p.most
	}
	return P(v)
}

func (p *painter[P]) macroblock(x, y int) {
	m := &p.d.mbs[y*p.d.sps.mbW+x]
	var c *[perMB]int32
	if m.coef >= 0 {
		c = (*[perMB]int32)(p.d.coefs[m.coef:])
	}
	luma, stride := p.planes[0], p.strides[0]
	at := (y*stride + x) * 16
	s := p.d.slices[m.slice]
	color := s.sps.chroma
	switch m.kind {
	case pcm:
		p.samples(m, c, x, y)
		return
	case inter:
		m.one = p.motion(s, x, y)
	case intra16:
		p.intra16(luma, at, stride, m)
	}
	if color && m.kind != inter {
		for i := 1; i < 3; i++ {
			st := p.strides[i]
			at := (y*st + x) * 8
			p.intraC(p.planes[i], at, st, m)
		}
	}
	switch {
	case m.kind == intra4:
		for b := range 16 {
			p.intra4(luma, at, stride, m, b, int(p.d.modes[(y*4+blockY[b])*p.d.sps.mbW*4+x*4+blockX[b]]))
			if m.coded>>(blockY[b]*4+blockX[b])&1 != 0 {
				p.add4(luma[at+4*(blockY[b]*stride+blockX[b]):], stride, (*[16]int32)(c[16*b:]))
			}
		}
	case m.kind == intra8:
		for b := range 4 {
			bx, by := b&1, b>>1
			p.intra8(luma, at, stride, m, b, int(p.d.modes[(y*4+2*by)*p.d.sps.mbW*4+x*4+2*bx]))
			if m.coded>>(8*by+2*bx)&1 != 0 {
				p.add8(luma[at+8*(by*stride+bx):], stride, (*[64]int32)(c[64*b:]))
			}
		}
	case c == nil:
	case m.t8:
		for b := range 4 {
			bx, by := b&1, b>>1
			if m.coded>>(8*by+2*bx)&1 != 0 {
				p.add8(luma[at+8*(by*stride+bx):], stride, (*[64]int32)(c[64*b:]))
			}
		}
	default:
		if m.coded>>codedDC&1 != 0 && m.kind == intra16 {
			dc16(c, s.levels.b4[0][int(m.qp)+p.extraY][0])
		}
		for b := range 16 {
			to := luma[at+4*(blockY[b]*stride+blockX[b]):]
			if m.coded>>(blockY[b]*4+blockX[b])&1 != 0 {
				p.add4(to, stride, (*[16]int32)(c[16*b:]))
			} else if c[16*b] != 0 {
				p.addDC(to, stride, 4, (c[16*b]+32)>>6)
			}
		}
	}
	if c == nil || !color || m.coded>>codedCb&0xFF == 0 && m.coded>>(codedDC+1) == 0 {
		return
	}
	list := 1
	if m.kind == inter {
		list = 4
	}
	for i := range 2 {
		st := p.strides[1+i]
		at := (y*st + x) * 8
		c := c[256+64*i:][:64]
		if m.coded>>(codedDC+1+i)&1 != 0 {
			k := s.levels.b4[list+i][int(m.qpC[i])+p.extraC][0]
			a, b, e, f := c[0], c[16], c[32], c[48]
			c[0], c[16] = (a+b+e+f)*k>>5, (a-b+e-f)*k>>5
			c[32], c[48] = (a+b-e-f)*k>>5, (a-b-e+f)*k>>5
		}
		for b := range 4 {
			to := p.planes[1+i][at+4*(b>>1*st+b&1):]
			if m.coded>>(codedCb+4*i+b)&1 != 0 {
				p.add4(to, st, (*[16]int32)(c[16*b:]))
			} else if c[16*b] != 0 {
				p.addDC(to, st, 4, (c[16*b]+32)>>6)
			}
		}
	}
}

// samples puts an I_PCM macroblock's.
func (p *painter[P]) samples(m *macroblock, c *[perMB]int32, x, y int) {
	size, from := 16, c[:]
	for i, pl := range p.planes {
		if len(pl) == 0 {
			break
		}
		st := p.strides[i]
		for j := range size {
			row := pl[(y*size+j)*st+x*size:][:size]
			for k := range row {
				row[k] = P(from[k])
			}
			from = from[size:]
		}
		size = 8
	}
}

// dc16 transforms the DC coefficients of Intra_16x16 (8.5.10), which then
// are their blocks' first.
func dc16(c *[perMB]int32, scale int32) {
	var t [16]int32
	for i := range 4 {
		a, b := c[16*int(blockAt[4*i])], c[16*int(blockAt[4*i+1])]
		e, f := c[16*int(blockAt[4*i+2])], c[16*int(blockAt[4*i+3])]
		t[4*i], t[4*i+1], t[4*i+2], t[4*i+3] = a+b+e+f, a+b-e-f, a-b-e+f, a-b+e-f
	}
	for i := range 4 {
		a, b, e, f := t[i], t[4+i], t[8+i], t[12+i]
		for j, v := range [4]int32{a + b + e + f, a + b - e - f, a - b - e + f, a - b + e - f} {
			c[16*int(blockAt[4*j+i])] = (v*scale + 32) >> 6
		}
	}
}

// addDC adds the same to a block.
func (p *painter[P]) addDC(to []P, stride, n int, v int32) {
	for y := range n {
		row := to[y*stride:][:n]
		for x := range row {
			row[x] = p.clip(int32(row[x]) + v)
		}
	}
}

// add4 adds a 4x4 block's transform (8.5.12).
func (p *painter[P]) add4(to []P, stride int, c *[16]int32) {
	var t [16]int32
	for i := 0; i < 16; i += 4 {
		a, b := c[i]+c[i+2], c[i]-c[i+2]
		e, f := c[i+1]>>1-c[i+3], c[i+1]+c[i+3]>>1
		t[i], t[i+1], t[i+2], t[i+3] = a+f, b+e, b-e, a-f
	}
	r0, r1, r2, r3 := to[:4], to[stride:][:4], to[2*stride:][:4], to[3*stride:][:4]
	for i := range 4 {
		a, b := t[i]+t[i+8]+32, t[i]-t[i+8]+32
		e, f := t[i+4]>>1-t[i+12], t[i+4]+t[i+12]>>1
		r0[i] = p.clip(int32(r0[i]) + (a+f)>>6)
		r1[i] = p.clip(int32(r1[i]) + (b+e)>>6)
		r2[i] = p.clip(int32(r2[i]) + (b-e)>>6)
		r3[i] = p.clip(int32(r3[i]) + (a-f)>>6)
	}
}

// half8 is one direction of the 8x8 transform (8.5.13).
func half8(c *[8]int32) {
	a0, a2, a4, a6 := c[0]+c[4], c[0]-c[4], c[2]>>1-c[6], c[2]+c[6]>>1
	b0, b2, b4, b6 := a0+a6, a2+a4, a2-a4, a0-a6
	a1 := -c[3] + c[5] - c[7] - c[7]>>1
	a3 := c[1] + c[7] - c[3] - c[3]>>1
	a5 := -c[1] + c[7] + c[5] + c[5]>>1
	a7 := c[3] + c[5] + c[1] + c[1]>>1
	b1, b7 := a1+a7>>2, a7-a1>>2
	b3, b5 := a3+a5>>2, a3>>2-a5
	*c = [8]int32{b0 + b7, b2 + b5, b4 + b3, b6 + b1, b6 - b1, b4 - b3, b2 - b5, b0 - b7}
}

func (p *painter[P]) add8(to []P, stride int, c *[64]int32) {
	for i := 0; i < 64; i += 8 {
		half8((*[8]int32)(c[i:]))
	}
	for x := range 8 {
		t := [8]int32{c[x] + 32, c[x+8], c[x+16], c[x+24], c[x+32], c[x+40], c[x+48], c[x+56]}
		half8(&t)
		for y, v := range t {
			q := &to[y*stride+x]
			*q = p.clip(int32(*q) + v>>6)
		}
	}
}
