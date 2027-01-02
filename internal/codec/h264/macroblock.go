package h264

// What a macroblock is.
const (
	intra4 = iota
	intra8
	intra16
	pcm
	inter
)

// Neighbors that intra prediction may use.
const (
	hasLeft = 1 << iota
	hasTop
	hasTopRight
	hasTopLeft
)

// The bits of macroblock.coded after those of the 16 blocks of luma, in
// rows, and 4 of each chroma: the DC coefficients of Intra_16x16, Cb, Cr.
const (
	codedCb = 16
	codedCr = 20
	codedDC = 24
)

// macroblock is what parsing leaves for reconstruction and for the
// macroblocks after it.
type macroblock struct {
	slice  int32 // the number of its slice in the picture; -1: not decoded
	coef   int32 // where its coefficients are (Decoder.coefs); -1: none
	coded  uint32
	kind   uint8
	skip   bool
	t8     bool  // transform_size_8x8_flag
	one    bool  // it moves as one (once it is painted)
	direct uint8 // the 8x8 blocks predicted directly, by bits
	mode   uint8 // of Intra_16x16
	modeC  uint8 // intra_chroma_pred_mode
	near   uint8 // hasLeft...
	cbp    uint8
	qp     int8
	qpC    [2]int8
}

// perMB is the coefficients of a macroblock: 16 blocks of luma in decoding
// order, then 4 of Cb and of Cr.
const perMB = 384

// blockX and blockY are where the 4x4 blocks of luma are, in decoding
// order.
var (
	blockX = [16]int{0, 1, 0, 1, 2, 3, 2, 3, 0, 1, 0, 1, 2, 3, 2, 3}
	blockY = [16]int{0, 0, 1, 1, 0, 0, 1, 1, 2, 2, 3, 3, 2, 2, 3, 3}
	// blockAt is the place in decoding order of a block by y*4+x.
	blockAt = [16]int{0, 1, 4, 5, 2, 3, 6, 7, 8, 9, 12, 13, 10, 11, 14, 15}
)

// parser parses the macroblocks of a slice into the picture's state.
type parser struct {
	d  *Decoder
	s  *slice
	mo *motion // of the picture
	r  reader
	c  cabac
	n  int32 // the slice's number in the picture

	addr, x, y int // the macroblock
	m          *macroblock
	// Its neighbors in the slice, or nil.
	left, top, topRight, topLeft *macroblock
	w4, w2                       int // blocks in a row of the picture, of 4x4 and 8x8
	at4, at2                     int // the macroblock's first blocks
	qp                           int
	deltaQP                      bool // the macroblock before had an mb_qp_delta that isn't 0
	colocated                    *motion

	// The coefficients of a block read last, and their places in the scan.
	found [64]int32
	at    [64]uint8
}

// parse parses the slice's data (7.3.4).
func (p *parser) parse() error {
	total := p.s.sps.mbW * p.s.sps.mbH
	p.addr = p.s.first
	p.qp = p.s.qp
	if p.s.kind == sliceB {
		if p.colocated = p.s.refs[1][0].motion; p.colocated == nil {
			return errCorrupt
		}
	}
	if p.s.pps.cabac {
		p.c.reset(p.s.table, p.qp)
		p.c.start(p.r.b, (p.r.pos+7)/8)
		for p.addr < total {
			if err := p.move(); err != nil {
				return err
			}
			if p.s.kind != sliceI && p.skipFlag() {
				p.skip()
			} else if err := p.macroblock(); err != nil {
				return err
			}
			if p.c.over() {
				return errCorrupt
			}
			p.addr++
			if p.c.terminate() {
				return nil
			}
		}
		return errCorrupt
	}
	for p.r.more() {
		if p.s.kind != sliceI {
			run := p.r.ue()
			if run > total-p.addr {
				return errCorrupt
			}
			for range run {
				if err := p.move(); err != nil {
					return err
				}
				p.skip()
				p.addr++
			}
			if !p.r.more() {
				break
			}
		}
		if p.addr >= total {
			return errCorrupt
		}
		if err := p.move(); err != nil {
			return err
		}
		if err := p.macroblock(); err != nil {
			return err
		}
		p.addr++
	}
	if p.r.over() {
		return errCorrupt
	}
	return nil
}

// move goes to the macroblock at addr.
func (p *parser) move() error {
	w := p.s.sps.mbW
	p.x, p.y = p.addr%w, p.addr/w
	p.m = &p.d.mbs[p.addr]
	if p.m.slice >= 0 {
		return errCorrupt // (it was there before)
	}
	in := func(addr int, ok bool) *macroblock {
		if ok && addr >= 0 && p.d.mbs[addr].slice == p.n {
			return &p.d.mbs[addr]
		}
		return nil
	}
	p.left = in(p.addr-1, p.x > 0)
	p.top = in(p.addr-w, true)
	p.topRight = in(p.addr-w+1, p.x < w-1)
	p.topLeft = in(p.addr-w-1, p.x > 0)
	p.at4, p.at2 = (p.y*p.w4*4)+p.x*4, (p.y*p.w2*2)+p.x*2
	*p.m = macroblock{slice: p.n, coef: -1}
	return nil
}

// setQP notes the quantizers of the macroblock, for deblocking too.
func (p *parser) setQP(qp int) {
	p.m.qp = int8(qp)
	for i, o := range p.s.pps.qpC {
		p.m.qpC[i] = int8(p.chromaQP(qp + o))
	}
}

var chromaQPs = [...]int{29, 30, 31, 32, 32, 33, 34, 34, 35, 35, 36, 36, 37, 37, 37, 38, 38, 38, 39, 39, 39, 39}

func (p *parser) chromaQP(qp int) int {
	qp = max(-6*(p.s.sps.depthC-8), min(qp, 51))
	if qp >= 30 {
		return chromaQPs[qp-30]
	}
	return qp
}

// skip is a macroblock that is not there: P_Skip or B_Skip.
func (p *parser) skip() {
	m := p.m
	m.kind, m.skip = inter, true
	p.deltaQP = false
	p.setQP(p.qp)
	p.clearCoded()
	p.clearModes()
	p.clearMVD()
	if p.s.kind == sliceB {
		m.direct = 0xF
		p.direct(0xF)
		return
	}
	p.setRef(0, 0, 0, 2, 2, 0)
	p.setRef(1, 0, 0, 2, 2, -1)
	a, b := p.neighbor(0, -1, 0), p.neighbor(0, 0, -1)
	v := vector{}
	if p.left != nil && p.top != nil && (a.ref != 0 || a.mv != v) && (b.ref != 0 || b.mv != v) {
		v = p.predict(0, 0, 0, 0, 4)
	}
	p.setMV(0, 0, 0, 4, 4, v)
}

func (p *parser) clearCoded() {
	d := p.d
	for y := range 4 {
		*(*[4]uint8)(d.count[p.at4+y*p.w4:]) = [4]uint8{}
	}
	for c := range d.countC {
		*(*[2]uint8)(d.countC[c][p.at2:]) = [2]uint8{}
		*(*[2]uint8)(d.countC[c][p.at2+p.w2:]) = [2]uint8{}
	}
}

// clearModes notes the intra prediction modes other macroblocks see of one
// without them: DC.
func (p *parser) clearModes() {
	for y := range 4 {
		*(*[4]int8)(p.d.modes[p.at4+y*p.w4:]) = [4]int8{2, 2, 2, 2}
	}
}

func (p *parser) clearMVD() {
	if !p.s.pps.cabac {
		return
	}
	for l := range 1 + p.s.kind&1 {
		for y := range 4 {
			*(*[4]vector)(p.d.mvd[l][p.at4+y*p.w4:]) = [4]vector{}
		}
	}
}

// macroblock parses a macroblock_layer() (7.3.5).
func (p *parser) macroblock() error {
	m := p.m
	t := 0
	if p.s.pps.cabac {
		t = p.typeCABAC()
	} else {
		t = p.r.ue()
	}
	switch p.s.kind {
	case sliceP:
		if t < 5 {
			return p.inter(t)
		}
		t -= 5
	case sliceB:
		if t < 23 {
			return p.inter(t)
		}
		t -= 23
	}
	// Intra
	for l := range 2 {
		p.setRef(l, 0, 0, 2, 2, -1)
	}
	p.clearMVD()
	p.near()
	switch {
	case t > 25:
		return errCorrupt
	case t == 25:
		p.clearModes()
		return p.pcm()
	case t == 0:
		if p.s.pps.transform8x8 {
			m.t8 = p.transform8()
		}
		m.kind = intra4
		if m.t8 {
			m.kind = intra8
		}
		p.intraModes()
	default:
		m.kind = intra16
		m.mode = uint8((t - 1) & 3)
		m.cbp = uint8((t-1)/4%3) << 4
		if t > 12 {
			m.cbp |= 15
		}
		p.clearModes()
	}
	if p.s.sps.chroma {
		if p.s.pps.cabac {
			m.modeC = uint8(p.chromaModeCABAC())
		} else {
			m.modeC = uint8(p.r.ue())
		}
		if m.modeC > 3 {
			return errCorrupt
		}
	}
	if t == 0 {
		if err := p.codedPattern(true); err != nil {
			return err
		}
	}
	return p.residual()
}

// near finds which neighbors intra prediction may use.
func (p *parser) near() {
	ok := func(m *macroblock) bool {
		return m != nil && (m.kind != inter || !p.s.pps.constrained)
	}
	if ok(p.left) {
		p.m.near |= hasLeft
	}
	if ok(p.top) {
		p.m.near |= hasTop
	}
	if ok(p.topRight) {
		p.m.near |= hasTopRight
	}
	if ok(p.topLeft) {
		p.m.near |= hasTopLeft
	}
}

// intraModes reads the prediction modes of Intra_4x4 and Intra_8x8
// (8.3.1.1).
func (p *parser) intraModes() {
	modes := p.d.modes
	size, step := 1, 1
	if p.m.t8 {
		size, step = 2, 4
	}
	for b := 0; b < 16; b += step {
		x, y := blockX[b], blockY[b]
		at := p.at4 + y*p.w4 + x
		a, t := 2, 2
		// Without one of its neighbors a block has both DC.
		if (x > 0 || p.m.near&hasLeft != 0) && (y > 0 || p.m.near&hasTop != 0) {
			a, t = int(modes[at-1]), int(modes[at-p.w4])
		}
		mode := min(a, t)
		if p.s.pps.cabac {
			if p.c.bit(68) == 0 {
				v := p.c.bit(69)
				v |= p.c.bit(69) << 1
				v |= p.c.bit(69) << 2
				if v >= mode {
					v++
				}
				mode = v
			}
		} else if !p.r.flag() {
			v := p.r.u(3)
			if v >= mode {
				v++
			}
			mode = v
		}
		for i := range size {
			for j := range size {
				modes[at+i*p.w4+j] = int8(mode)
			}
		}
	}
}

// pcm reads the samples of an I_PCM macroblock.
func (p *parser) pcm() error {
	m := p.m
	m.kind = pcm
	m.cbp = 0x2F
	m.coded = 1<<27 - 1
	r := &p.r
	if p.s.pps.cabac {
		r.pos = p.c.pos() * 8
	} else {
		r.pos = (r.pos + 7) &^ 7
	}
	out := p.coefs()
	for i := range out[:256] {
		out[i] = int32(r.u(p.s.sps.depthY))
	}
	if p.s.sps.chroma {
		for i := range out[256:] {
			out[256+i] = int32(r.u(p.s.sps.depthC))
		}
	}
	if r.pos > len(r.b)*8 {
		return errCorrupt
	}
	if p.s.pps.cabac {
		p.c.start(r.b, r.pos/8)
	}
	for y := range 4 {
		*(*[4]uint8)(p.d.count[p.at4+y*p.w4:]) = [4]uint8{16, 16, 16, 16}
	}
	for c := range p.d.countC {
		*(*[2]uint8)(p.d.countC[c][p.at2:]) = [2]uint8{16, 16}
		*(*[2]uint8)(p.d.countC[c][p.at2+p.w2:]) = [2]uint8{16, 16}
	}
	p.deltaQP = false
	p.setQP(0) // (for deblocking; p.qp stays)
	return nil
}

// coefs makes room for the macroblock's coefficients.
func (p *parser) coefs() *[perMB]int32 {
	d := p.d
	if p.m.coef < 0 {
		n := len(d.coefs)
		if n+perMB > cap(d.coefs) {
			d.coefs = append(make([]int32, 0, max(2*cap(d.coefs), 64*perMB)), d.coefs...)
		}
		d.coefs = d.coefs[:n+perMB]
		clear(d.coefs[n:])
		p.m.coef = int32(n)
	}
	return (*[perMB]int32)(d.coefs[p.m.coef:])
}

// intraPattern and interPattern are the coded block patterns of me(v)
// (Table 9-4), the others those of pictures without color.
var (
	intraPattern = [48]uint8{47, 31, 15, 0, 23, 27, 29, 30, 7, 11, 13, 14, 39, 43, 45, 46, 16, 3, 5, 10, 12, 19, 21, 26,
		28, 35, 37, 42, 44, 1, 2, 4, 8, 17, 18, 20, 24, 6, 9, 22, 25, 32, 33, 34, 36, 40, 38, 41}
	interPattern = [48]uint8{0, 16, 1, 2, 4, 8, 32, 3, 5, 10, 12, 15, 47, 7, 11, 13, 14, 6, 9, 31, 35, 37, 42, 44,
		33, 34, 36, 40, 39, 43, 45, 46, 17, 18, 20, 24, 19, 21, 26, 28, 23, 27, 29, 30, 22, 25, 38, 41}
	intraGray = [16]uint8{15, 0, 7, 11, 13, 14, 3, 5, 10, 12, 1, 2, 4, 8, 6, 9}
	interGray = [16]uint8{0, 1, 2, 4, 8, 3, 5, 10, 12, 15, 7, 11, 13, 14, 6, 9}
)

func (p *parser) codedPattern(intra bool) error {
	if p.s.pps.cabac {
		p.m.cbp = uint8(p.patternCABAC())
		return nil
	}
	v := p.r.ue()
	table := interPattern[:]
	switch {
	case p.s.sps.chroma && intra:
		table = intraPattern[:]
	case intra:
		table = intraGray[:]
	case !p.s.sps.chroma:
		table = interGray[:]
	}
	if v >= len(table) {
		return errCorrupt
	}
	p.m.cbp = table[v]
	return nil
}

func (p *parser) transform8() bool {
	if p.s.pps.cabac {
		return p.transform8CABAC()
	}
	return p.r.flag()
}

// residual reads mb_qp_delta and the coefficients (7.3.5.3).
func (p *parser) residual() error {
	m := p.m
	p.clearCoded()
	if m.cbp == 0 && m.kind != intra16 {
		p.deltaQP = false
		p.setQP(p.qp)
		return nil
	}
	delta := 0
	if p.s.pps.cabac {
		delta = p.deltaQPCABAC()
		p.deltaQP = delta != 0
	} else {
		delta = p.r.se()
	}
	extra := 6 * (p.s.sps.depthY - 8)
	if delta < -(26+extra/2) || delta > 25+extra/2 {
		return errCorrupt
	}
	p.qp = (p.qp+delta+52+2*extra)%(52+extra) - extra
	p.setQP(p.qp)
	out := p.coefs()
	levels := p.s.levels
	qp := p.qp + extra
	list := 0
	if m.kind == inter {
		list = 3
	}
	kind := catLuma
	if m.kind == intra16 {
		kind = catAC16
		if err := p.dc16(out); err != nil {
			return err
		}
	}
	for b8 := range 4 {
		if m.cbp>>b8&1 == 0 {
			continue
		}
		if m.t8 {
			if err := p.block8(b8, (*[64]int32)(out[64*b8:]), &levels.b8[list/3][qp]); err != nil {
				return err
			}
			continue
		}
		for b := 4 * b8; b < 4*b8+4; b++ {
			if err := p.block4(kind, b, (*[16]int32)(out[16*b:]), &levels.b4[list][qp]); err != nil {
				return err
			}
		}
	}
	if m.cbp>>4 == 0 {
		return nil
	}
	for c := range 2 {
		if err := p.dcChroma(c, out); err != nil {
			return err
		}
	}
	if m.cbp>>4 == 2 {
		extra := 6 * (p.s.sps.depthC - 8)
		for c := range 2 {
			scale := &levels.b4[list+1+c][int(m.qpC[c])+extra]
			for b := range 4 {
				if err := p.blockC(c, b, (*[16]int32)(out[256+64*c+16*b:]), scale); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
