package h264

import (
	"math/bits"
	"sync"
)

// code is a code of CAVLC: its length and its bits.
type code struct{ n, v uint8 }

// A lookup maps the next bits of the stream to what they start with: its
// length<<8, and its value. Most codes are short, and found in first.
type lookup struct {
	bits  int
	first [256]uint16 // by the next 8 bits; 0: a longer code
	of    []uint16
}

func makeLookup(codes []code) lookup {
	l := lookup{}
	for _, c := range codes {
		l.bits = max(l.bits, int(c.n))
	}
	l.of = make([]uint16, 1<<l.bits)
	for i, c := range codes {
		if c.n == 0 {
			continue
		}
		shift := l.bits - int(c.n)
		for j := range 1 << shift {
			l.of[int(c.v)<<shift|j] = uint16(c.n)<<8 | uint16(i)
		}
	}
	for i := range l.first {
		v := l.of[i<<8>>(16-l.bits)]
		if v>>8 <= 8 {
			l.first[i] = v
		}
	}
	return l
}

func (r *reader) code(l *lookup) int {
	next := r.peek(16)
	v := l.first[next>>8]
	if v == 0 {
		v = l.of[next>>(16-l.bits)]
	}
	if v == 0 {
		r.pos = r.end + 64 // (no such code)
		return 0
	}
	r.pos += int(v >> 8)
	return int(v & 255)
}

var (
	tokens      [5]lookup // total<<2 | trailing ones; the last is that of chroma's DC
	zeros       [15]lookup
	zerosC      [3]lookup
	runs        [7]lookup
	coeffTokenC = []code{{2, 1}, {}, {}, {}, {6, 7}, {1, 1}, {}, {}, {6, 4}, {6, 6}, {3, 1}, {}, {6, 3}, {7, 3}, {7, 2}, {6, 5},
		{6, 2}, {8, 3}, {8, 2}, {7, 0}}
	totalZerosC = [3][]code{{{1, 1}, {2, 1}, {3, 1}, {3, 0}}, {{1, 1}, {2, 1}, {2, 0}}, {{1, 1}, {1, 0}}}
	runBefore   = [7][]code{{{1, 1}, {1, 0}}, {{1, 1}, {2, 1}, {2, 0}}, {{2, 3}, {2, 2}, {2, 1}, {2, 0}},
		{{2, 3}, {2, 2}, {2, 1}, {3, 1}, {3, 0}}, {{2, 3}, {2, 2}, {3, 3}, {3, 2}, {3, 1}, {3, 0}},
		{{2, 3}, {3, 0}, {3, 1}, {3, 3}, {3, 2}, {3, 5}, {3, 4}},
		{{3, 7}, {3, 6}, {3, 5}, {3, 4}, {3, 3}, {3, 2}, {3, 1}, {4, 1}, {5, 1}, {6, 1}, {7, 1}, {8, 1}, {9, 1}, {10, 1}, {11, 1}}}
)

// makeTables makes the lookups, for the first decoder.
var makeTables = sync.OnceFunc(func() {
	for t := range coeffToken {
		var codes []code
		for _, c := range coeffToken[t] {
			codes = append(codes, c[:]...)
		}
		tokens[t] = makeLookup(codes)
	}
	tokens[4] = makeLookup(coeffTokenC)
	for i := range totalZeros {
		zeros[i] = makeLookup(totalZeros[i][:])
	}
	for i := range totalZerosC {
		zerosC[i] = makeLookup(totalZerosC[i])
	}
	for i := range runBefore {
		runs[i] = makeLookup(runBefore[i])
	}
})

// levelsCAVLC reads a block of up to most coefficients (9.2), nC being how
// many the blocks around it have, or -1. It returns how many there are: the
// values are in p.found, their places in p.at.
func (p *parser) levelsCAVLC(nC, most int) int {
	r := &p.r
	t := 4
	switch {
	case nC < 0:
	case nC < 2:
		t = 0
	case nC < 4:
		t = 1
	case nC < 8:
		t = 2
	default:
		t = 3
	}
	token := r.code(&tokens[t])
	total, trailing := token>>2, token&3
	if total == 0 {
		return 0
	}
	if total > most {
		r.pos = r.end + 64
		return 0
	}
	length := 0
	if total > 10 && trailing < 3 {
		length = 1
	}
	for i := range total {
		if i < trailing {
			p.found[total-1-i] = int32(1 - 2*r.u(1))
			continue
		}
		prefix := bits.LeadingZeros32(r.peek(32))
		if prefix > 25 {
			r.pos = r.end + 64
			return 0
		}
		r.pos += prefix + 1
		v := min(15, prefix) << length
		switch {
		case prefix >= 15:
			v += r.u(prefix - 3)
		case prefix == 14 && length == 0:
			v += r.u(4)
		default:
			v += r.u(length)
		}
		if prefix >= 15 && length == 0 {
			v += 15
		}
		if prefix >= 16 {
			v += 1<<(prefix-3) - 4096
		}
		if i == trailing && trailing < 3 {
			v += 2
		}
		level := (v + 2) >> 1
		if v&1 == 1 {
			level = (-v - 1) >> 1
		}
		p.found[total-1-i] = int32(level)
		if length == 0 {
			length = 1
		}
		if max(level, -level) > 3<<(length-1) && length < 6 {
			length++
		}
	}
	left := 0
	if total < most {
		if nC < 0 {
			left = r.code(&zerosC[total-1])
		} else {
			left = r.code(&zeros[total-1])
		}
	}
	at := left + total - 1
	if at >= most {
		r.pos = r.end + 64
		return 0
	}
	for i := total - 1; i >= 0; i-- {
		p.at[i] = uint8(at)
		at--
		if left > 0 && i > 0 {
			run := r.code(&runs[min(left, 7)-1])
			left -= run
			at -= run
			if left < 0 || at < 0 {
				r.pos = r.end + 64
				return 0
			}
		}
	}
	return total
}

// around finds a block's nC from those to the left and above.
func around(a, b int) int {
	switch {
	case a < 0 && b < 0:
		return 0
	case a < 0:
		return b
	case b < 0:
		return a
	}
	return (a + b + 1) >> 1
}

// counts returns how many coefficients the blocks to the left and above
// have; -1 for those outside the slice.
func (p *parser) counts(of []uint8, at, width, x, y int) (a, b int) {
	a, b = -1, -1
	if x > 0 || p.left != nil {
		a = int(of[at-1])
	}
	if y > 0 || p.top != nil {
		b = int(of[at-width])
	}
	return a, b
}

// has reads a coded_block_flag; a and b are counts.
func (p *parser) has(cat, a, b int) bool {
	set := func(v int) int {
		if v < 0 {
			return b2i(p.m.kind != inter)
		}
		return b2i(v > 0)
	}
	return p.c.bit(85+4*cat+set(a)+2*set(b)) == 1
}

func (p *parser) hasDC(cat, bit int) bool {
	of := func(m *macroblock) int {
		if m == nil {
			return -1
		}
		return int(m.coded >> bit & 1)
	}
	return p.has(cat, of(p.left), of(p.top))
}

func (p *parser) failed() error {
	if !p.s.pps.cabac && p.r.over() {
		return errCorrupt
	}
	return nil
}

// dc16 reads the DC coefficients of Intra_16x16 into the blocks they are of.
func (p *parser) dc16(out *[perMB]int32) error {
	n := 0
	if p.s.pps.cabac {
		if p.hasDC(catDC16, codedDC) {
			n = p.levelsCABAC(catDC16, 16)
		}
	} else {
		a, b := p.counts(p.d.count, p.at4, p.w4, 0, 0)
		n = p.levelsCAVLC(around(a, b), 16)
	}
	if n > 0 {
		p.m.coded |= 1 << codedDC
	}
	for i := range n {
		out[16*int(blockAt[zigzag4[p.at[i]]])] = p.found[i]
	}
	return p.failed()
}

// block4 reads a 4x4 block of luma: b is its place in decoding order.
func (p *parser) block4(cat, b int, out *[16]int32, scale *[16]int32) error {
	x, y := blockX[b], blockY[b]
	at := p.at4 + y*p.w4 + x
	first := b2i(cat == catAC16)
	a, t := p.counts(p.d.count, at, p.w4, x, y)
	n := 0
	if !p.s.pps.cabac {
		n = p.levelsCAVLC(around(a, t), 16-first)
	} else if p.has(cat, a, t) {
		n = p.levelsCABAC(cat, 16-first)
	}
	if n == 0 {
		return p.failed()
	}
	p.d.count[at] = uint8(n)
	p.m.coded |= 1 << (y*4 + x)
	for i := range n {
		k := zigzag4[int(p.at[i])+first]
		out[k] = (p.found[i]*scale[k] + 8) >> 4
	}
	return p.failed()
}

// block8 reads an 8x8 block of luma.
func (p *parser) block8(b8 int, out *[64]int32, scale *[64]int32) error {
	x, y := b8&1*2, b8>>1*2
	at := p.at4 + y*p.w4 + x
	put := func(n, first, step int) {
		for i := range n {
			k := zigzag8[int(p.at[i])*step+first]
			out[k] = (p.found[i]*scale[k] + 32) >> 6
		}
	}
	some := false
	if p.s.pps.cabac {
		n := p.levelsCABAC(catLuma8, 64)
		put(n, 0, 1)
		some = true
		p.d.count[at], p.d.count[at+1], p.d.count[at+p.w4], p.d.count[at+p.w4+1] = uint8(n), uint8(n), uint8(n), uint8(n)
	} else {
		// Four blocks take turns.
		for i := range 4 {
			x, y := x+i&1, y+i>>1
			at := p.at4 + y*p.w4 + x
			a, t := p.counts(p.d.count, at, p.w4, x, y)
			n := p.levelsCAVLC(around(a, t), 16)
			p.d.count[at] = uint8(n)
			put(n, i, 4)
			some = some || n > 0
		}
	}
	if some {
		p.m.coded |= 0x33 << (y*4 + x)
	}
	return p.failed()
}

func (p *parser) dcChroma(c int, out *[perMB]int32) error {
	n := 0
	if !p.s.pps.cabac {
		n = p.levelsCAVLC(-1, 4)
	} else if p.hasDC(catDCC, codedDC+1+c) {
		n = p.levelsCABAC(catDCC, 4)
	}
	if n > 0 {
		p.m.coded |= 1 << (codedDC + 1 + c)
	}
	for i := range n {
		out[256+64*c+16*int(p.at[i])] = p.found[i]
	}
	return p.failed()
}

// blockC reads the AC coefficients of a 4x4 block of chroma.
func (p *parser) blockC(c, b int, out *[16]int32, scale *[16]int32) error {
	x, y := b&1, b>>1
	at := p.at2 + y*p.w2 + x
	a, t := p.counts(p.d.countC[c], at, p.w2, x, y)
	n := 0
	if !p.s.pps.cabac {
		n = p.levelsCAVLC(around(a, t), 15)
	} else if p.has(catACC, a, t) {
		n = p.levelsCABAC(catACC, 15)
	}
	p.d.countC[c][at] = uint8(n)
	if n > 0 {
		p.m.coded |= 1 << (codedCb + 4*c + b)
	}
	for i := range n {
		k := zigzag4[int(p.at[i])+1]
		out[k] = (p.found[i]*scale[k] + 8) >> 4
	}
	return p.failed()
}
