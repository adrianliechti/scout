package h264

// Motion compensation (8.4.2).

// motion predicts an inter macroblock, in parts as large as those that move
// alike. It reports whether that is all of it.
func (p *painter[P]) motion(s *slice, x, y int) (one bool) {
	mo, w4 := p.mo, p.d.sps.mbW*4
	at4, at2 := (y*w4+x)*4, y*w4+x*2
	w2 := w4 / 2
	ref := [4]int{at2, at2 + 1, at2 + w2, at2 + w2 + 1}
	first := [4]int{at4, at4 + 2, at4 + 2*w4, at4 + 2*w4 + 2}
	whole := true // each of the 8x8 blocks moves as one
	for _, at := range first {
		for l := range 1 + s.kind&1 {
			mv := mo.mv[l]
			if v := mv[at]; mv[at+1] != v || mv[at+w4] != v || mv[at+w4+1] != v {
				whole = false
			}
		}
	}
	same := func(i, j int) bool {
		return mo.ref[0][ref[i]] == mo.ref[0][ref[j]] && mo.ref[1][ref[i]] == mo.ref[1][ref[j]] &&
			mo.mv[0][first[i]] == mo.mv[0][first[j]] && mo.mv[1][first[i]] == mo.mv[1][first[j]]
	}
	if whole {
		across, down := same(0, 1) && same(2, 3), same(0, 2) && same(1, 3)
		switch {
		case across && down:
			p.part(s, x*16, y*16, 16, 16, at2, at4)
			return true
		case across:
			p.part(s, x*16, y*16, 16, 8, ref[0], first[0])
			p.part(s, x*16, y*16+8, 16, 8, ref[2], first[2])
			return false
		case down:
			p.part(s, x*16, y*16, 8, 16, ref[0], first[0])
			p.part(s, x*16+8, y*16, 8, 16, ref[1], first[1])
			return false
		}
	}
	for i := range 4 {
		x, y := x*16+i&1*8, y*16+i>>1*8
		if whole {
			p.part(s, x, y, 8, 8, ref[i], first[i])
			continue
		}
		for j := range 4 {
			p.part(s, x+j&1*4, y+j>>1*4, 4, 4, ref[i], first[i]+j>>1*w4+j&1)
		}
	}
	return false
}

// part predicts a partition at x, y.
func (p *painter[P]) part(s *slice, x, y, w, h, at2, at4 int) {
	r0, r1 := int(p.mo.ref[0][at2]), int(p.mo.ref[1][at2])
	planes := 3
	if !s.sps.chroma {
		planes = 1
	}
	for c := range planes {
		st := p.strides[c]
		cx, cy, cw, ch := x, y, w, h
		if c > 0 {
			cx, cy, cw, ch = x/2, y/2, w/2, h/2
		}
		to := p.planes[c][cy*st+cx:]
		from := func(l, ref int, to []P, st int) {
			pl := planesOf[P](s.refs[l][ref].frame)[c]
			v := p.mo.mv[l][at4]
			if c == 0 {
				p.luma(to, st, pl, cx, cy, int(v.x), int(v.y), cw, ch)
			} else {
				p.color(to, st, pl, c, cx, cy, int(v.x), int(v.y), cw, ch)
			}
		}
		if r0 >= 0 && r1 >= 0 {
			from(0, r0, to, st)
			from(1, r1, p.second[:], 16)
			p.combine(s, c, r0, r1, to, st, cw, ch)
			continue
		}
		l, ref := 0, r0
		if r0 < 0 {
			l, ref = 1, max(r1, 0)
		}
		from(l, ref, to, st)
		if w := s.weights[l][ref][c]; s.weighted && (w.w != 1<<s.logWD[min(c, 1)] || w.o != 0) {
			wd := s.logWD[min(c, 1)]
			round := int32(1) << wd >> 1
			for j := range ch {
				row := to[j*st:][:cw]
				for i, v := range row {
					row[i] = p.clip((int32(v)*w.w+round)>>wd + w.o)
				}
			}
		}
	}
}

// combine makes the prediction from two: the one in to and p.second.
func (p *painter[P]) combine(s *slice, c, r0, r1 int, to []P, stride, w, h int) {
	w0, w1, o, wd := int32(1), int32(1), int32(0), uint(0)
	switch {
	case s.weighted:
		a, b := s.weights[0][r0][c], s.weights[1][r1][c]
		w0, w1, o, wd = a.w, b.w, (a.o+b.o+1)>>1, s.logWD[min(c, 1)]
	case s.weightedBi:
		w1, wd = s.implicit[r0][r1], 5
		w0 = 64 - w1
	}
	if w0 == w1 && w0 == 1<<wd && o == 0 {
		for j := range h {
			row, b := to[j*stride:][:w], p.second[16*j:][:w]
			for i, v := range row {
				row[i] = P((uint32(v) + uint32(b[i]) + 1) >> 1)
			}
		}
		return
	}
	round := int32(1) << wd
	for j := range h {
		row, b := to[j*stride:][:w], p.second[16*j:][:w]
		for i, v := range row {
			row[i] = p.clip((int32(v)*w0+int32(b[i])*w1+round)>>(wd+1) + o)
		}
	}
}

// reach returns a block of a reference with the samples around it that the
// filters take, before and after: where it is, at, in from. Outside the
// picture are the samples of its edge.
func (p *painter[P]) reach(pl []P, stride, x, y, w, h, before, after, width, height int) (from []P, at, st int) {
	if x >= before && y >= before && x+w+after <= width && y+h+after <= height {
		return pl, y*stride + x, stride
	}
	for j := range h + before + after {
		row := pl[max(0, min(y-before+j, height-1))*stride:][:width]
		out := p.edge[24*j:][:w+before+after]
		for i := range out {
			out[i] = row[max(0, min(x-before+i, width-1))]
		}
	}
	return p.edge[:], 24*before + before, 24
}

func (p *painter[P]) luma(to []P, st int, pl []P, x, y, mx, my, w, h int) {
	fx, fy := mx&3, my&3
	x, y = x+mx>>2, y+my>>2
	if fx|fy == 0 {
		from, at, fst := p.reach(pl, p.strides[0], x, y, w, h, 0, 0, p.w, p.h)
		for j := range h {
			copy(to[j*st:][:w], from[at+j*fst:])
		}
		return
	}
	from, at, fst := p.reach(pl, p.strides[0], x, y, w, h, 2, 3, p.w, p.h)
	switch {
	case fy == 0:
		p.across(to, st, from, at, fst, w, h)
		if fx != 2 {
			p.average(to, st, from[at+fx>>1:], fst, w, h)
		}
	case fx == 0:
		p.down(to, st, from, at, fst, w, h)
		if fy != 2 {
			p.average(to, st, from[at+fy>>1*fst:], fst, w, h)
		}
	case fx == 2 || fy == 2:
		p.middle(to, st, from, at, fst, w, h)
		if fx != 2 {
			p.down(p.half[:], 16, from, at+fx>>1, fst, w, h)
		} else if fy != 2 {
			p.across(p.half[:], 16, from, at+fy>>1*fst, fst, w, h)
		} else {
			return
		}
		p.average(to, st, p.half[:], 16, w, h)
	default:
		p.across(to, st, from, at+fy>>1*fst, fst, w, h)
		p.down(p.half[:], 16, from, at+fx>>1, fst, w, h)
		p.average(to, st, p.half[:], 16, w, h)
	}
}

func (p *painter[P]) average(to []P, st int, from []P, fst, w, h int) {
	for j := range h {
		row, b := to[j*st:][:w], from[j*fst:][:w]
		for i, v := range row {
			row[i] = P((uint32(v) + uint32(b[i]) + 1) >> 1)
		}
	}
}

// across makes the samples halfway to the next in the row, down those
// halfway to the next row, middle those halfway both ways.
func (p *painter[P]) across(to []P, st int, from []P, at, fst, w, h int) {
	for j := range h {
		row := to[j*st:][:w]
		f := from[at+j*fst-2:][:w+5]
		a, b, c, d, e := int32(f[0]), int32(f[1]), int32(f[2]), int32(f[3]), int32(f[4])
		for i, v := range f[5:] {
			g := int32(v)
			row[i] = p.clip((a + g - 5*(b+e) + 20*(c+d) + 16) >> 5)
			a, b, c, d, e = b, c, d, e, g
		}
	}
}

func (p *painter[P]) down(to []P, st int, from []P, at, fst, w, h int) {
	for j := range h {
		k := at + j*fst
		row := to[j*st:][:w]
		a, b, c := from[k-2*fst:][:w], from[k-fst:][:w], from[k:][:w]
		d, e, g := from[k+fst:][:w], from[k+2*fst:][:w], from[k+3*fst:][:w]
		for i := range row {
			row[i] = p.clip((int32(a[i]) + int32(g[i]) - 5*(int32(b[i])+int32(e[i])) + 20*(int32(c[i])+int32(d[i])) + 16) >> 5)
		}
	}
}

func (p *painter[P]) middle(to []P, st int, from []P, at, fst, w, h int) {
	for j := range h + 5 {
		sums := p.sums[16*j:][:w]
		f := from[at+(j-2)*fst-2:][:w+5]
		a, b, c, d, e := int32(f[0]), int32(f[1]), int32(f[2]), int32(f[3]), int32(f[4])
		for i, v := range f[5:] {
			g := int32(v)
			sums[i] = a + g - 5*(b+e) + 20*(c+d)
			a, b, c, d, e = b, c, d, e, g
		}
	}
	for j := range h {
		row := to[j*st:][:w]
		s := p.sums[16*j:][:80+w]
		for i := range row {
			row[i] = p.clip((s[i] + s[i+80] - 5*(s[i+16]+s[i+64]) + 20*(s[i+32]+s[i+48]) + 512) >> 10)
		}
	}
}

// color predicts a block of chroma, by eighths of a sample.
func (p *painter[P]) color(to []P, st int, pl []P, c, x, y, mx, my, w, h int) {
	fx, fy := int32(mx&7), int32(my&7)
	from, at, fst := p.reach(pl, p.strides[c], x+mx>>3, y+my>>3, w, h, 0, 1, p.w/2, p.h/2)
	if fx|fy == 0 {
		for j := range h {
			copy(to[j*st:][:w], from[at+j*fst:])
		}
		return
	}
	a, b, d, e := (8-fx)*(8-fy), fx*(8-fy), (8-fx)*fy, fx*fy
	for j := range h {
		row := to[j*st:][:w]
		f, g := from[at+j*fst:][:w+1], from[at+(j+1)*fst:][:w+1]
		k, l := int32(f[0]), int32(g[0])
		for i := range row {
			m, n := int32(f[i+1]), int32(g[i+1])
			row[i] = P((a*k + b*m + d*l + e*n + 32) >> 6)
			k, l = m, n
		}
	}
}
