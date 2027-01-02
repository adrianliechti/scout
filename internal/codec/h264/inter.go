package h264

// The prediction lists of partitions: bits for list 0 and list 1.
const both = 3

// shapes of B macroblocks' two partitions: from type 4, two types each, of
// 16x8 and of 8x16.
var pairs = [9][2]uint8{{1, 1}, {2, 2}, {1, 2}, {2, 1}, {1, both}, {2, both}, {both, 1}, {both, 2}, {both, both}}

// subPart is a sub-macroblock type: its lists and its partitions' size in
// 4x4 blocks.
type subPart struct {
	lists uint8
	w, h  int
}

var (
	subP = [4]subPart{{1, 2, 2}, {1, 2, 1}, {1, 1, 2}, {1, 1, 1}}
	subB = [13]subPart{{}, {1, 2, 2}, {2, 2, 2}, {both, 2, 2}, {1, 2, 1}, {1, 1, 2}, {2, 2, 1}, {2, 1, 2},
		{both, 2, 1}, {both, 1, 2}, {1, 1, 1}, {2, 1, 1}, {both, 1, 1}}
)

func (p *parser) setRef(l, x, y, w, h, ref int) {
	id := p.s.ids[l][ref+1]
	for j := y; j < y+h; j++ {
		at := p.at2 + j*p.w2 + x
		for i := range w {
			p.mo.ref[l][at+i], p.mo.id[l][at+i] = int8(ref), id
		}
	}
}

func setVectors(of []vector, at, width, w, h int, v vector) {
	for range h {
		row := of[at : at+w]
		for i := range row {
			row[i] = v
		}
		at += width
	}
}

func (p *parser) setMV(l, x, y, w, h int, v vector) {
	setVectors(p.mo.mv[l], p.at4+y*p.w4+x, p.w4, w, h, v)
}

// beside is the motion of a block next to another: ref is -1 without any in
// the list, -2 outside the slice.
type beside struct {
	ref int
	mv  vector
}

// neighbor returns the motion at a 4x4 block of the macroblock or next to
// it.
func (p *parser) neighbor(l, x, y int) beside {
	m := p.m
	switch {
	case y < 0 && x < 0:
		m = p.topLeft
	case y < 0 && x > 3:
		m = p.topRight
	case y < 0:
		m = p.top
	case x < 0:
		m = p.left
	}
	if m == nil {
		return beside{ref: -2}
	}
	// (shifts round down, to the blocks of the neighbors)
	return beside{int(p.mo.ref[l][p.at2+y>>1*p.w2+x>>1]), p.mo.mv[l][p.at4+y*p.w4+x]}
}

// three returns the neighbors A, B and C of a partition (8.4.1.3.2).
func (p *parser) three(l, x, y, w int) (a, b, c beside) {
	a, b = p.neighbor(l, x-1, y), p.neighbor(l, x, y-1)
	c.ref = -2
	if y == 0 || x+w < 4 && blockAt[(y-1)*4+x+w] < blockAt[y*4+x] {
		c = p.neighbor(l, x+w, y-1)
	}
	if c.ref == -2 {
		c = p.neighbor(l, x-1, y-1)
	}
	return a, b, c
}

func median(a, b, c int16) int16 {
	return max(min(a, b), min(max(a, b), c))
}

// predict predicts the vector of a partition (8.4.1.3).
func (p *parser) predict(l, ref, x, y, w int) vector {
	a, b, c := p.three(l, x, y, w)
	return choose(ref, a, b, c)
}

func choose(ref int, a, b, c beside) vector {
	if b.ref == -2 && c.ref == -2 && a.ref != -2 {
		return a.mv
	}
	switch fa, fb, fc := a.ref == ref, b.ref == ref, c.ref == ref; {
	case fa && !fb && !fc:
		return a.mv
	case fb && !fa && !fc:
		return b.mv
	case fc && !fa && !fb:
		return c.mv
	}
	return vector{median(a.mv.x, b.mv.x, c.mv.x), median(a.mv.y, b.mv.y, c.mv.y)}
}

// readRef reads a ref_idx.
func (p *parser) readRef(l, x, y int) (int, error) {
	n := p.s.numRef[l]
	if n == 1 {
		return 0, nil
	}
	v := 0
	switch {
	case p.s.pps.cabac:
		v = p.refCABAC(l, x, y)
	case n == 2:
		v = 1 - p.r.u(1)
	default:
		v = p.r.ue()
	}
	if v >= n {
		return 0, errCorrupt
	}
	return v, nil
}

// readMV reads a partition's vector difference and sets its vector.
func (p *parser) readMV(l, x, y, w, h int, pred vector) {
	var dx, dy int
	if p.s.pps.cabac {
		of := p.d.mvd[l]
		at := p.at4 + y*p.w4 + x
		sx, sy := 0, 0
		add := func(v vector) {
			sx += max(int(v.x), -int(v.x))
			sy += max(int(v.y), -int(v.y))
		}
		if x > 0 || p.left != nil {
			add(of[at-1])
		}
		if y > 0 || p.top != nil {
			add(of[at-p.w4])
		}
		dx = p.mvdCABAC(40, sx)
		dy = p.mvdCABAC(47, sy)
		setVectors(of, at, p.w4, w, h, vector{int16(dx), int16(dy)})
	} else {
		dx, dy = p.r.se(), p.r.se()
	}
	p.setMV(l, x, y, w, h, vector{pred.x + int16(dx), pred.y + int16(dy)})
}

// inter parses an inter macroblock of a type.
func (p *parser) inter(t int) error {
	m := p.m
	m.kind = inter
	p.clearModes()
	p.clearMVD()
	small := false // it has partitions smaller than 8x8
	b := p.s.kind == sliceB
	if !b {
		p.setRef(1, 0, 0, 2, 2, -1)
	}
	var err error
	switch {
	case b && t == 0:
		m.direct = 0x1F
		p.direct(0xF)
		small = !p.s.sps.direct8x8
	case b && t == 22 || !b && t >= 3:
		small, err = p.eights(!b && t == 4)
	case b && t < 4:
		err = p.parts(1, 4, 4, [2]uint8{uint8(t)})
	case b:
		err = p.parts(2, 4-2*(t&1), 2+2*(t&1), pairs[(t-4)/2])
	case t == 0:
		err = p.parts(1, 4, 4, [2]uint8{1})
	default:
		err = p.parts(2, 4-2*(t>>1), 2*t, [2]uint8{1, 1})
	}
	if err != nil {
		return err
	}
	if err := p.codedPattern(false); err != nil {
		return err
	}
	if m.cbp&15 != 0 && p.s.pps.transform8x8 && !small {
		m.t8 = p.transform8()
	}
	return p.residual()
}

// parts reads the motion of a macroblock of n partitions of w by h blocks,
// with lists.
func (p *parser) parts(n, w, h int, lists [2]uint8) error {
	var refs [2][2]int
	for l := range 1 + p.s.kind {
		for i := range n {
			x, y := i*(w&3)/2, i*(h&3)/2
			ref := -1
			if lists[i]>>l&1 == 1 {
				var err error
				if ref, err = p.readRef(l, x, y); err != nil {
					return err
				}
			}
			refs[l][i] = ref
			p.setRef(l, x, y, w/2, h/2, ref)
		}
	}
	for l := range 1 + p.s.kind {
		for i := range n {
			ref := refs[l][i]
			if ref < 0 {
				continue
			}
			x, y := i*(w&3), i*(h&3)
			a, b, c := p.three(l, x, y, w)
			pred := vector{}
			switch {
			case n == 2 && w == 4 && i == 0 && b.ref == ref:
				pred = b.mv
			case n == 2 && w == 4 && i == 1 && a.ref == ref:
				pred = a.mv
			case n == 2 && w == 2 && i == 0 && a.ref == ref:
				pred = a.mv
			case n == 2 && w == 2 && i == 1 && c.ref == ref:
				pred = c.mv
			default:
				pred = choose(ref, a, b, c)
			}
			p.readMV(l, x, y, w, h, pred)
		}
	}
	return nil
}

// eights reads the motion of a macroblock of four 8x8 blocks. It reports
// whether there are parts smaller than that.
func (p *parser) eights(first bool) (small bool, err error) {
	var sub [4]subPart
	b := p.s.kind == sliceB
	for i := range sub {
		t := 0
		if p.s.pps.cabac {
			t = p.subType()
		} else {
			t = p.r.ue()
		}
		switch {
		case b && t < len(subB):
			sub[i] = subB[t]
			if t == 0 {
				p.m.direct |= 1 << i
				small = small || !p.s.sps.direct8x8
			}
		case !b && t < len(subP):
			sub[i] = subP[t]
		default:
			return false, errCorrupt
		}
		small = small || sub[i].lists != 0 && sub[i].w*sub[i].h < 4
	}
	if p.m.direct != 0 {
		p.direct(p.m.direct)
	}
	for l := range 1 + p.s.kind {
		for i, s := range sub {
			if s.lists == 0 {
				continue
			}
			ref := -1
			if s.lists>>l&1 == 1 {
				if ref = 0; !first {
					if ref, err = p.readRef(l, i&1, i>>1); err != nil {
						return false, err
					}
				}
			}
			p.setRef(l, i&1, i>>1, 1, 1, ref)
		}
	}
	for l := range 1 + p.s.kind {
		for i, s := range sub {
			if s.lists>>l&1 == 0 {
				continue
			}
			ref := int(p.mo.ref[l][p.at2+i>>1*p.w2+i&1])
			for y := i >> 1 * 2; y < i>>1*2+2; y += s.h {
				for x := i & 1 * 2; x < i&1*2+2; x += s.w {
					p.readMV(l, x, y, s.w, s.h, p.predict(l, ref, x, y, s.w))
				}
			}
		}
	}
	return small, nil
}

// direct derives the motion of 8x8 blocks predicted directly (8.4.1.2).
func (p *parser) direct(blocks uint8) {
	s := p.s
	if !s.spatial {
		p.directTemporal(blocks)
		return
	}
	var ref [2]int
	var mv [2]vector
	for l := range 2 {
		a, b, c := p.three(l, 0, 0, 4)
		least := func(x, y int) int {
			if x >= 0 && y >= 0 {
				return min(x, y)
			}
			return max(x, y)
		}
		if ref[l] = max(-1, least(a.ref, least(b.ref, c.ref))); ref[l] >= 0 {
			mv[l] = choose(ref[l], a, b, c)
		}
	}
	zero := ref == [2]int{-1, -1}
	if zero {
		ref = [2]int{}
	}
	check := s.colZero && !zero && (ref[0] == 0 && mv[0] != vector{} || ref[1] == 0 && mv[1] != vector{})
	for i := range 4 {
		if blocks>>i&1 == 0 {
			continue
		}
		x, y := i&1, i>>1
		for l := range 2 {
			p.setRef(l, x, y, 1, 1, ref[l])
			p.setMV(l, 2*x, 2*y, 2, 2, mv[l])
		}
		if !check {
			continue
		}
		still := func(x4, y4 int) bool {
			ref, _, v := p.colocatedAt(x, y, x4, y4)
			return ref == 0 && v.x >= -1 && v.x <= 1 && v.y >= -1 && v.y <= 1
		}
		stop := func(x4, y4, n int) {
			for l := range 2 {
				if ref[l] == 0 {
					p.setMV(l, x4, y4, n, n, vector{})
				}
			}
		}
		if s.sps.direct8x8 {
			if still(3*x, 3*y) {
				stop(2*x, 2*y, 2)
			}
			continue
		}
		for j := range 4 {
			if x4, y4 := 2*x+j&1, 2*y+j>>1; still(x4, y4) {
				stop(x4, y4, 1)
			}
		}
	}
}

// colocatedAt returns the motion in the first picture of list 1 of an 8x8
// block, at a 4x4 block: its reference as an index and as a picture.
func (p *parser) colocatedAt(x, y, x4, y4 int) (ref int, id int32, v vector) {
	c := p.colocated
	at2, at4 := p.at2+y*p.w2+x, p.at4+y4*p.w4+x4
	for l := range 2 {
		if r := c.ref[l][at2]; r >= 0 {
			return int(r), c.id[l][at2], c.mv[l][at4]
		}
	}
	return -1, -1, vector{}
}

func (p *parser) directTemporal(blocks uint8) {
	s := p.s
	for i := range 4 {
		if blocks>>i&1 == 0 {
			continue
		}
		x, y := i&1, i>>1
		p.setRef(1, x, y, 1, 1, 0)
		move := func(fromX, fromY, x4, y4, n int) {
			ref, id, v := p.colocatedAt(x, y, fromX, fromY)
			to := 0
			if ref >= 0 {
				for to = range s.numRef[0] {
					if s.ids[0][to+1] == id {
						break
					}
				}
				if s.ids[0][to+1] != id {
					to = 0
				}
			}
			p.setRef(0, x, y, 1, 1, to)
			a, b := v, vector{}
			if !s.temporalLong[to] {
				f := s.temporal[to]
				a = vector{int16((f*int32(v.x) + 128) >> 8), int16((f*int32(v.y) + 128) >> 8)}
				b = vector{a.x - v.x, a.y - v.y}
			}
			p.setMV(0, x4, y4, n, n, a)
			p.setMV(1, x4, y4, n, n, b)
		}
		if s.sps.direct8x8 {
			move(3*x, 3*y, 2*x, 2*y, 2)
			continue
		}
		for j := range 4 {
			x4, y4 := 2*x+j&1, 2*y+j>>1
			move(x4, y4, x4, y4, 1)
		}
	}
}
