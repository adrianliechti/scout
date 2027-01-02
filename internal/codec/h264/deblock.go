package h264

// The deblocking filter (8.7), over the whole picture once it is painted.

var (
	alphas = [52]uint8{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4, 4, 5, 6, 7, 8, 9, 10, 12, 13, 15, 17, 20, 22, 25, 28,
		32, 36, 40, 45, 50, 56, 63, 71, 80, 90, 101, 113, 127, 144, 162, 182, 203, 226, 255, 255}
	betas = [52]uint8{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 6, 6, 7, 7, 8, 8,
		9, 9, 10, 10, 11, 11, 12, 12, 13, 13, 14, 14, 15, 15, 16, 16, 17, 17, 18, 18}
	// clips is tC0 by indexA and bS, from 1.
	clips = [52][3]uint8{17: {0, 0, 1}, {0, 0, 1}, {0, 0, 1}, {0, 0, 1}, {0, 1, 1}, {0, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 1, 1},
		{1, 1, 2}, {1, 1, 2}, {1, 1, 2}, {1, 1, 2}, {1, 2, 3}, {1, 2, 3}, {2, 2, 3}, {2, 2, 4}, {2, 3, 4}, {2, 3, 4}, {3, 3, 5},
		{3, 4, 6}, {3, 4, 6}, {4, 5, 7}, {4, 5, 8}, {4, 6, 9}, {5, 7, 10}, {6, 8, 11}, {6, 8, 13}, {7, 10, 14}, {8, 11, 16},
		{9, 12, 18}, {10, 13, 20}, {11, 15, 23}, {13, 17, 25}}
)

// deblock filters the edges of a macroblock: those upright first, from the
// left, then the others, from the top.
func (p *painter[P]) deblock(x, y int) {
	d := p.d
	w := d.sps.mbW
	m := &d.mbs[y*w+x]
	s := d.slices[m.slice]
	if s.noDeblock {
		return
	}
	for dir := range 2 {
		var other *macroblock
		if dir == 0 && x > 0 {
			other = &d.mbs[y*w+x-1]
		} else if dir == 1 && y > 0 {
			other = &d.mbs[(y-1)*w+x]
		}
		if other != nil && s.deblockIn && other.slice != m.slice {
			other = nil
		}
		for e := range 4 {
			n := m
			if e == 0 {
				if n = other; n == nil {
					continue
				}
			} else if e&1 == 1 && m.t8 || m.one && m.coded&0xFFFF == 0 {
				continue
			}
			var bS [4]uint8
			if m.kind != inter || n.kind != inter {
				v := uint8(3)
				if e == 0 {
					v = 4
				}
				bS = [4]uint8{v, v, v, v}
			} else if !p.strengths(&bS, m, n, x, y, dir, e) {
				continue
			}
			p.edgeOf(0, x, y, dir, e, &bS, int(m.qp), int(n.qp), s)
			if s.sps.chroma && e&1 == 0 {
				for c := range 2 {
					p.edgeOf(1+c, x, y, dir, e/2, &bS, int(m.qpC[c]), int(n.qpC[c]), s)
				}
			}
		}
	}
}

// strengths finds how strongly to filter an edge between inter blocks: bS
// is 2 next to coefficients, 1 where the motion differs. It reports whether
// to filter at all.
func (p *painter[P]) strengths(bS *[4]uint8, m, n *macroblock, x, y, dir, e int) (some bool) {
	w4 := p.d.sps.mbW * 4
	at := (y*w4 + x) * 4
	step, back := w4, 1 // along the edge, and to the other side
	bit, stepBit, backBit := e, 4, e-1
	if dir == 1 {
		step, back = 1, w4
		bit, stepBit, backBit = 4*e, 1, 4*e-4
		at += e * w4
	} else {
		at += e
	}
	if e == 0 {
		backBit = 3
		if dir == 1 {
			backBit = 12
		}
	}
	for i := range 4 {
		if (m.coded>>(bit+i*stepBit)|n.coded>>(backBit+i*stepBit))&1 != 0 {
			bS[i] = 2
			some = true
		} else if (e == 0 || !m.one) && p.apart(at+i*step, at+i*step-back, w4) {
			bS[i] = 1
			some = true
		}
	}
	return some
}

// apart tells whether two 4x4 blocks moved differently.
func (p *painter[P]) apart(a, b, w4 int) bool {
	mo := p.mo
	a2, b2 := a/w4/2*(w4/2)+a%w4/2, b/w4/2*(w4/2)+b%w4/2
	a0, a1, b0, b1 := mo.id[0][a2], mo.id[1][a2], mo.id[0][b2], mo.id[1][b2]
	if !(a0 == b0 && a1 == b1 || a0 == b1 && a1 == b0) {
		return true
	}
	far := func(u, v vector) bool {
		return uint(int(u.x)-int(v.x)+3) > 6 || uint(int(u.y)-int(v.y)+3) > 6
	}
	u0, u1, v0, v1 := mo.mv[0][a], mo.mv[1][a], mo.mv[0][b], mo.mv[1][b]
	straight := far(u0, v0) || far(u1, v1)
	crossed := far(u0, v1) || far(u1, v0)
	switch {
	case a0 == a1:
		return straight && crossed
	case a0 == b0:
		return straight
	}
	return crossed
}

// edgeOf filters an edge of a macroblock in a plane.
func (p *painter[P]) edgeOf(c, x, y, dir, e int, bS *[4]uint8, qpA, qpB int, s *slice) {
	qp := (qpA + qpB + 1) >> 1
	a := max(0, min(qp+s.alpha, 51))
	b := max(0, min(qp+s.beta, 51))
	alpha, beta := int32(alphas[a]), int32(betas[b])
	if alpha == 0 || beta == 0 {
		return
	}
	depth := p.bits()
	alpha, beta = alpha<<(depth-8), beta<<(depth-8)
	size, run := 16, 4
	if c > 0 {
		size, run = 8, 2
	}
	st := p.strides[c]
	at := (y*st + x) * size
	across, along := 1, st
	if dir == 1 {
		across, along = st, 1
	}
	at += 4 * e * across
	pl := p.planes[c]
	for i, v := range bS {
		from := at + i*run*along
		switch {
		case v == 0:
		case v == 4 && c == 0:
			p.strong(pl, from, across, along, alpha, beta)
		case v == 4:
			p.strongC(pl, from, across, along, alpha, beta)
		default:
			tc := int32(clips[a][v-1]) << (depth - 8)
			if c == 0 {
				p.normal(pl, from, across, along, alpha, beta, tc)
			} else {
				p.normalC(pl, from, across, along, alpha, beta, tc+1)
			}
		}
	}
}

func abs(v int32) int32 { return max(v, -v) }

// The filters go along 4 samples of luma or 2 of chroma. q0 is at at, p0 on
// the other side of the edge.
func (p *painter[P]) normal(pl []P, at, across, along int, alpha, beta, tc0 int32) {
	for range 4 {
		w := pl[at-3*across:][:5*across+1]
		at += along
		p2, p1, p0 := int32(w[0]), int32(w[across]), int32(w[2*across])
		q0, q1, q2 := int32(w[3*across]), int32(w[4*across]), int32(w[5*across])
		if abs(p0-q0) >= alpha || abs(p1-p0) >= beta || abs(q1-q0) >= beta {
			continue
		}
		tc := tc0
		if abs(p2-p0) < beta {
			w[across] = P(p1 + max(-tc0, min((p2+(p0+q0+1)>>1-2*p1)>>1, tc0)))
			tc++
		}
		if abs(q2-q0) < beta {
			w[4*across] = P(q1 + max(-tc0, min((q2+(p0+q0+1)>>1-2*q1)>>1, tc0)))
			tc++
		}
		delta := max(-tc, min(((q0-p0)*4+p1-q1+4)>>3, tc))
		w[2*across], w[3*across] = p.clip(p0+delta), p.clip(q0-delta)
	}
}

func (p *painter[P]) normalC(pl []P, at, across, along int, alpha, beta, tc int32) {
	for range 2 {
		w := pl[at-2*across:][:3*across+1]
		at += along
		p1, p0, q0, q1 := int32(w[0]), int32(w[across]), int32(w[2*across]), int32(w[3*across])
		if abs(p0-q0) >= alpha || abs(p1-p0) >= beta || abs(q1-q0) >= beta {
			continue
		}
		delta := max(-tc, min(((q0-p0)*4+p1-q1+4)>>3, tc))
		w[across], w[2*across] = p.clip(p0+delta), p.clip(q0-delta)
	}
}

func (p *painter[P]) strong(pl []P, at, across, along int, alpha, beta int32) {
	for range 4 {
		w := pl[at-4*across:][:7*across+1]
		at += along
		p3, p2, p1, p0 := int32(w[0]), int32(w[across]), int32(w[2*across]), int32(w[3*across])
		q0, q1, q2, q3 := int32(w[4*across]), int32(w[5*across]), int32(w[6*across]), int32(w[7*across])
		if abs(p0-q0) >= alpha || abs(p1-p0) >= beta || abs(q1-q0) >= beta {
			continue
		}
		close := abs(p0-q0) < alpha>>2+2
		if close && abs(p2-p0) < beta {
			w[3*across] = P((p2 + 2*p1 + 2*p0 + 2*q0 + q1 + 4) >> 3)
			w[2*across] = P((p2 + p1 + p0 + q0 + 2) >> 2)
			w[across] = P((2*p3 + 3*p2 + p1 + p0 + q0 + 4) >> 3)
		} else {
			w[3*across] = P((2*p1 + p0 + q1 + 2) >> 2)
		}
		if close && abs(q2-q0) < beta {
			w[4*across] = P((p1 + 2*p0 + 2*q0 + 2*q1 + q2 + 4) >> 3)
			w[5*across] = P((p0 + q0 + q1 + q2 + 2) >> 2)
			w[6*across] = P((2*q3 + 3*q2 + q1 + q0 + p0 + 4) >> 3)
		} else {
			w[4*across] = P((2*q1 + q0 + p1 + 2) >> 2)
		}
	}
}

func (p *painter[P]) strongC(pl []P, at, across, along int, alpha, beta int32) {
	for range 2 {
		w := pl[at-2*across:][:3*across+1]
		at += along
		p1, p0, q0, q1 := int32(w[0]), int32(w[across]), int32(w[2*across]), int32(w[3*across])
		if abs(p0-q0) >= alpha || abs(p1-p0) >= beta || abs(q1-q0) >= beta {
			continue
		}
		w[across], w[2*across] = P((2*p1+p0+q1+2)>>2), P((2*q1+q0+p1+2)>>2)
	}
}
