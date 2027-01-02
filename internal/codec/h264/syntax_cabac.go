package h264

// The syntax elements in CABAC: their binarizations, and the contexts that
// follow from the neighbors (9.3.2, 9.3.3.1).

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (p *parser) skipFlag() bool {
	ctx := 11
	if p.s.kind == sliceB {
		ctx = 24
	}
	return p.c.bit(ctx+b2i(p.left != nil && !p.left.skip)+b2i(p.top != nil && !p.top.skip)) == 1
}

// typeCABAC reads mb_type, numbered as in CAVLC.
func (p *parser) typeCABAC() int {
	c := &p.c
	switch p.s.kind {
	case sliceP:
		if c.bit(14) == 1 {
			return 5 + p.intraType(17, false)
		}
		if c.bit(15) == 0 {
			return 3 * c.bit(16)
		}
		return 2 - c.bit(17)
	case sliceB:
		coded := func(m *macroblock) int { return b2i(m != nil && !(m.skip || m.kind == inter && m.direct == 0x1F)) }
		if c.bit(27+coded(p.left)+coded(p.top)) == 0 {
			return 0
		}
		if c.bit(30) == 0 {
			return 1 + c.bit(32)
		}
		v := c.bit(31) << 3
		v |= c.bit(32) << 2
		v |= c.bit(32) << 1
		v |= c.bit(32)
		switch {
		case v < 8:
			return v + 3
		case v == 13:
			return 23 + p.intraType(32, false)
		case v == 14:
			return 11
		case v == 15:
			return 22
		}
		return v<<1 + c.bit(32) - 4
	}
	return p.intraType(3, true)
}

func (p *parser) intraType(ctx int, slice bool) int {
	c := &p.c
	k := 0
	if slice {
		large := func(m *macroblock) int { return b2i(m != nil && m.kind != intra4 && m.kind != intra8) }
		if c.bit(ctx+large(p.left)+large(p.top)) == 0 {
			return 0
		}
		ctx += 2
		k = 1
	} else if c.bit(ctx) == 0 {
		return 0
	}
	if c.terminate() {
		return 25
	}
	t := 1 + 12*c.bit(ctx+1)
	if c.bit(ctx+2) == 1 {
		t += 4 + 4*c.bit(ctx+2+k)
	}
	t += 2 * c.bit(ctx+3+k)
	return t + c.bit(ctx+3+2*k)
}

// subType reads sub_mb_type.
func (p *parser) subType() int {
	c := &p.c
	if p.s.kind == sliceP {
		switch {
		case c.bit(21) == 1:
			return 0
		case c.bit(22) == 0:
			return 1
		}
		return 3 - c.bit(23)
	}
	if c.bit(36) == 0 {
		return 0
	}
	if c.bit(37) == 0 {
		return 1 + c.bit(39)
	}
	t := 3
	if c.bit(38) == 1 {
		if c.bit(39) == 1 {
			return 11 + c.bit(39)
		}
		t += 4
	}
	t += 2 * c.bit(39)
	return t + c.bit(39)
}

func (p *parser) transform8CABAC() bool {
	return p.c.bit(399+b2i(p.left != nil && p.left.t8)+b2i(p.top != nil && p.top.t8)) == 1
}

func (p *parser) chromaModeCABAC() int {
	set := func(m *macroblock) int { return b2i(m != nil && m.modeC != 0) }
	c := &p.c
	switch {
	case c.bit(64+set(p.left)+set(p.top)) == 0:
		return 0
	case c.bit(67) == 0:
		return 1
	}
	return 2 + c.bit(67)
}

func (p *parser) patternCABAC() int {
	// The blocks to the left and above, by their bit: those outside the
	// slice count as coded.
	left, top := 15, 15
	leftC, topC := 0, 0
	if p.left != nil {
		left, leftC = int(p.left.cbp&15), int(p.left.cbp>>4)
	}
	if p.top != nil {
		top, topC = int(p.top.cbp&15), int(p.top.cbp>>4)
	}
	c := &p.c
	v := c.bit(73 + (left>>1&1 ^ 1) + 2*(top>>2&1^1))
	v |= c.bit(73+(v&1^1)+2*(top>>3&1^1)) << 1
	v |= c.bit(73+(left>>3&1^1)+2*(v&1^1)) << 2
	v |= c.bit(73+(v>>2&1^1)+2*(v>>1&1^1)) << 3
	if p.s.sps.chroma && c.bit(77+b2i(leftC != 0)+2*b2i(topC != 0)) == 1 {
		v |= (1 + c.bit(81+b2i(leftC == 2)+2*b2i(topC == 2))) << 4
	}
	return v
}

func (p *parser) deltaQPCABAC() int {
	c := &p.c
	if c.bit(60+b2i(p.deltaQP)) == 0 {
		return 0
	}
	v := 1
	for ctx := 62; c.bit(ctx) == 1 && v < 200; ctx = 63 {
		v++
	}
	if v&1 == 1 {
		return (v + 1) / 2
	}
	return -v / 2
}

// refCABAC reads the ref_idx of an 8x8 block.
func (p *parser) refCABAC(l, x, y int) int {
	set := func(m *macroblock, x, y, at int) int {
		return b2i(m != nil && m.direct>>(y*2+x)&1 == 0 && p.mo.ref[l][at] > 0)
	}
	at := p.at2 + y*p.w2 + x
	a, b := p.left, p.top
	if x > 0 {
		a = p.m
	}
	if y > 0 {
		b = p.m
	}
	ctx := 54 + set(a, x^1, y, at-1) + 2*set(b, x, y^1, at-p.w2)
	v := 0
	for v < 32 && p.c.bit(ctx) == 1 {
		v++
		ctx = 57 + min(v, 2)
	}
	return v
}

// mvdCABAC reads a component of a motion vector difference; sum is that of
// the neighbors'.
func (p *parser) mvdCABAC(ctx, sum int) int {
	c := &p.c
	if c.bit(ctx+b2i(sum > 2)+b2i(sum > 32)) == 0 {
		return 0
	}
	v := 1
	ctx += 3
	for v < 9 && c.bit(ctx) == 1 {
		if v < 4 {
			ctx++
		}
		v++
	}
	if v >= 9 {
		k := 3
		for k < 16 && c.bypass() == 1 {
			v += 1 << k
			k++
		}
		for k--; k >= 0; k-- {
			v += c.bypass() << k
		}
	}
	if c.bypass() == 1 {
		return -v
	}
	return v
}

// The kinds of blocks of coefficients (ctxBlockCat).
const (
	catDC16 = iota
	catAC16
	catLuma
	catDCC
	catACC
	catLuma8
)

var (
	sigBase  = [6]int{105, 120, 134, 149, 152, 402}
	lastBase = [6]int{166, 181, 195, 210, 213, 417}
	absBase  = [6]int{227, 237, 247, 257, 266, 426}
	sigCtx8  = [63]uint8{0, 1, 2, 3, 4, 5, 5, 4, 4, 3, 3, 4, 4, 4, 5, 5, 4, 4, 4, 4, 3, 3, 6, 7, 7, 7, 8, 9, 10, 9, 8, 7,
		7, 6, 11, 12, 13, 11, 6, 7, 8, 9, 14, 10, 9, 8, 6, 11, 12, 13, 11, 6, 9, 14, 10, 9, 11, 12, 13, 11, 14, 10, 12}
	lastCtx8 = [63]uint8{0, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
		3, 3, 3, 3, 3, 3, 3, 3, 4, 4, 4, 4, 4, 4, 4, 4, 5, 5, 5, 5, 6, 6, 6, 6, 7, 7, 7, 7, 8, 8, 8}
)

// levels reads the coefficients of a block that has some, from start to
// most in the scan. It returns how many there are, in p.found.
func (p *parser) levelsCABAC(cat, most int) int {
	c := &p.c
	sig, last, abs := sigBase[cat], lastBase[cat], absBase[cat]
	n := 0
	i := 0
	switch cat {
	case catLuma8:
		for ; i < 63; i++ {
			if c.bit(sig+int(sigCtx8[i])) == 1 {
				p.at[n] = uint8(i)
				n++
				if c.bit(last+int(lastCtx8[i])) == 1 {
					break
				}
			}
		}
	case catDCC:
		for ; i < 3; i++ {
			if c.bit(sig+min(i, 2)) == 1 {
				p.at[n] = uint8(i)
				n++
				if c.bit(last+min(i, 2)) == 1 {
					break
				}
			}
		}
	default:
		for ; i < most-1; i++ {
			if c.bit(sig+i) == 1 {
				p.at[n] = uint8(i)
				n++
				if c.bit(last+i) == 1 {
					break
				}
			}
		}
	}
	if i == most-1 { // the last one needs no flag
		p.at[n] = uint8(i)
		n++
	}
	ones, more := 0, 0
	moreMax := 4 - b2i(cat == catDCC)
	for j := n - 1; j >= 0; j-- {
		ctx := 0
		if more == 0 {
			ctx = min(4, 1+ones)
		}
		v := 1
		if c.bit(abs+ctx) == 1 {
			ctx = abs + 5 + min(moreMax, more)
			v++
			for v < 15 && c.bit(ctx) == 1 {
				v++
			}
			if v == 15 {
				k := 0
				for k < 20 && c.bypass() == 1 {
					v += 1 << k
					k++
				}
				for k--; k >= 0; k-- {
					v += c.bypass() << k
				}
			}
			more++
		} else {
			ones++
		}
		if c.bypass() == 1 {
			v = -v
		}
		p.found[j] = int32(v)
	}
	return n
}
