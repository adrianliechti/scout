//go:build linux || darwin || windows

package wasm

// The vector instructions on ARM64, with NEON: an instruction reads its
// vectors from their registers, or loads them from the frame to V0 and V1;
// what takes more than one step it computes in V0 to V3.
// The encodings are those of the Arm architecture's manual, checked with
// an assembler.

var hasSIMD = true

// Lane sizes of the size field (bits 23:22) and the double-precision bit.
const (
	vB, vH, vS, vD uint32 = 0, 1 << 22, 2 << 22, 3 << 22
	vF64           uint32 = 1 << 22
)

// Instructions with no registers in them (Rd, Rn, Rm zero), Q = 1.
const (
	nADD     = 0x4e208400
	nSUB     = 0x6e208400
	nSQADD   = 0x4e200c00
	nUQADD   = 0x6e200c00
	nSQSUB   = 0x4e202c00
	nUQSUB   = 0x6e202c00
	nSMIN    = 0x4e206c00
	nUMIN    = 0x6e206c00
	nSMAX    = 0x4e206400
	nUMAX    = 0x6e206400
	nURHADD  = 0x6e201400
	nMUL     = 0x4e209c00
	nSQRDMUL = 0x6e20b400
	nCMEQ    = 0x6e208c00
	nCMGT    = 0x4e203400
	nCMHI    = 0x6e203400
	nCMGE    = 0x4e203c00
	nCMHS    = 0x6e203c00
	nAND     = 0x4e201c00
	nBIC     = 0x4e601c00
	nORR     = 0x4ea01c00
	nEOR     = 0x6e201c00
	nBSL     = 0x6e601c00
	nBIT     = 0x6ea01c00
	nSSHL    = 0x4e204400
	nUSHL    = 0x6e204400
	nADDP    = 0x4e20bc00
	nFADD    = 0x4e20d400
	nFSUB    = 0x4ea0d400
	nFMUL    = 0x6e20dc00
	nFDIV    = 0x6e20fc00
	nFMAX    = 0x4e20f400
	nFMIN    = 0x4ea0f400
	nFCMEQ   = 0x4e20e400
	nFCMGE   = 0x6e20e400
	nFCMGT   = 0x6ea0e400
	nTBL1    = 0x4e000000
	nTBL2    = 0x4e002000
	nSMULL   = 0x0e20c000 // and SMULL2 with Q
	nUMULL   = 0x2e20c000
	nMVN     = 0x6e205800
	nDUP     = 0x4e000c00 // dup v.T, w: with imm5 at 16
	q        = 1 << 30
)

// vbin3 is a vector instruction that is one or two of NEON on its operands
// b and c (swap: c and b), maybe complemented.
type vbin3 struct {
	enc       uint32
	swap, not bool
}

var abins [256]vbin3

// aunary are those that are one or two instructions on one operand.
var aunary [256][2]uint32

func init() {
	b := &abins
	cmp := func(at int, size uint32) {
		b[at] = vbin3{enc: nCMEQ | size}
		b[at+1] = vbin3{enc: nCMEQ | size, not: true}
		b[at+2] = vbin3{enc: nCMGT | size, swap: true}
		b[at+3] = vbin3{enc: nCMHI | size, swap: true}
		b[at+4] = vbin3{enc: nCMGT | size}
		b[at+5] = vbin3{enc: nCMHI | size}
		b[at+6] = vbin3{enc: nCMGE | size, swap: true}
		b[at+7] = vbin3{enc: nCMHS | size, swap: true}
		b[at+8] = vbin3{enc: nCMGE | size}
		b[at+9] = vbin3{enc: nCMHS | size}
	}
	cmp(0x23, vB)
	cmp(0x2d, vH)
	cmp(0x37, vS)
	b[0xd6] = vbin3{enc: nCMEQ | vD}
	b[0xd7] = vbin3{enc: nCMEQ | vD, not: true}
	b[0xd8] = vbin3{enc: nCMGT | vD, swap: true}
	b[0xd9] = vbin3{enc: nCMGT | vD}
	b[0xda] = vbin3{enc: nCMGE | vD, swap: true}
	b[0xdb] = vbin3{enc: nCMGE | vD}
	for i, f := range []uint32{0, vF64} {
		at := 0x41 + 6*i
		b[at] = vbin3{enc: nFCMEQ | f}
		b[at+1] = vbin3{enc: nFCMEQ | f, not: true}
		b[at+2] = vbin3{enc: nFCMGT | f, swap: true}
		b[at+3] = vbin3{enc: nFCMGT | f}
		b[at+4] = vbin3{enc: nFCMGE | f, swap: true}
		b[at+5] = vbin3{enc: nFCMGE | f}
		at = 0xe4 + 12*i
		for k, op := range []uint32{nFADD, nFSUB, nFMUL, nFDIV, nFMIN, nFMAX} {
			b[at+k] = vbin3{enc: op | f}
		}
	}
	for sub, enc := range map[byte]uint32{
		0x4e: nAND, 0x4f: nBIC, 0x50: nORR, 0x51: nEOR,
		0x6e: nADD | vB, 0x6f: nSQADD | vB, 0x70: nUQADD | vB, 0x71: nSUB | vB, 0x72: nSQSUB | vB, 0x73: nUQSUB | vB,
		0x76: nSMIN | vB, 0x77: nUMIN | vB, 0x78: nSMAX | vB, 0x79: nUMAX | vB, 0x7b: nURHADD | vB,
		0x82: nSQRDMUL | vH,
		0x8e: nADD | vH, 0x8f: nSQADD | vH, 0x90: nUQADD | vH, 0x91: nSUB | vH, 0x92: nSQSUB | vH, 0x93: nUQSUB | vH,
		0x95: nMUL | vH, 0x96: nSMIN | vH, 0x97: nUMIN | vH, 0x98: nSMAX | vH, 0x99: nUMAX | vH, 0x9b: nURHADD | vH,
		0xae: nADD | vS, 0xb1: nSUB | vS, 0xb5: nMUL | vS,
		0xb6: nSMIN | vS, 0xb7: nUMIN | vS, 0xb8: nSMAX | vS, 0xb9: nUMAX | vS,
		0xce: nADD | vD, 0xd1: nSUB | vD,
	} {
		b[sub] = vbin3{enc: enc}
	}

	u := &aunary
	for sub, enc := range map[byte]uint32{
		0x4d: nMVN,
		0x60: 0x4e20b800 | vB, 0x80: 0x4e20b800 | vH, 0xa0: 0x4e20b800 | vS, 0xc0: 0x4e20b800 | vD, // abs
		0x61: 0x6e20b800 | vB, 0x81: 0x6e20b800 | vH, 0xa1: 0x6e20b800 | vS, 0xc1: 0x6e20b800 | vD, // neg
		0x62: 0x4e205800,                                                                           // cnt
		0x7c: 0x4e202800 | vB, 0x7d: 0x6e202800 | vB, 0x7e: 0x4e202800 | vH, 0x7f: 0x6e202800 | vH, // saddlp, uaddlp
		// sshll, sshll2, ushll, ushll2 by 0
		0x87: 0x0f08a400, 0x88: 0x4f08a400, 0x89: 0x2f08a400, 0x8a: 0x6f08a400,
		0xa7: 0x0f10a400, 0xa8: 0x4f10a400, 0xa9: 0x2f10a400, 0xaa: 0x6f10a400,
		0xc7: 0x0f20a400, 0xc8: 0x4f20a400, 0xc9: 0x2f20a400, 0xca: 0x6f20a400,
		// fabs fneg fsqrt frintp frintm frintz frintn
		0xe0: 0x4ea0f800, 0xe1: 0x6ea0f800, 0xe3: 0x6ea1f800,
		0x67: 0x4ea18800, 0x68: 0x4e219800, 0x69: 0x4ea19800, 0x6a: 0x4e218800,
		0xec: 0x4ea0f800 | vF64, 0xed: 0x6ea0f800 | vF64, 0xef: 0x6ea1f800 | vF64,
		0x74: 0x4ea18800 | vF64, 0x75: 0x4e219800 | vF64, 0x7a: 0x4ea19800 | vF64, 0x94: 0x4e218800 | vF64,
		// fcvtzs fcvtzu scvtf ucvtf
		0xf8: 0x4ea1b800, 0xf9: 0x6ea1b800, 0xfa: 0x4e21d800, 0xfb: 0x6e21d800,
		0x5e: 0x0e616800, // fcvtn, the upper half zero
		0x5f: 0x0e617800, // fcvtl
	} {
		u[sub] = [2]uint32{enc}
	}
	u[0xfc] = [2]uint32{0x4ee1b800, 0x0ea14800} // fcvtzs .2d, sqxtn .2s
	u[0xfd] = [2]uint32{0x6ee1b800, 0x2ea14800} // fcvtzu .2d, uqxtn .2s
	u[0xfe] = [2]uint32{0x0f20a400, 0x4e61d800} // sshll .2d, scvtf .2d
	u[0xff] = [2]uint32{0x2f20a400, 0x6e61d800} // ushll .2d, ucvtf .2d
}

// frameQ moves V v from or to (load) the frame at off.
func (g *agen) frameQ(load bool, v uint32, off uint64) {
	scaled, unscaled := uint32(0x3d800000), uint32(0x3c800000) // str q, stur q
	if load {
		scaled, unscaled = 0x3dc00000, 0x3cc00000
	}
	switch {
	case off%16 == 0 && off/16 < 4096:
		g.emit(scaled | uint32(off/16)<<10 | xFrame<<5 | v)
	case off < 256:
		g.emit(unscaled | uint32(off)<<12 | xFrame<<5 | v)
	default:
		g.addImm(x17, xFrame, off)
		g.emit(scaled | x17<<5 | v)
	}
}

// vuse is the register that has the vector of slot s, or v, which it loads.
func (g *agen) vuse(v, s uint32) uint32 {
	if h, ok := g.vreg(s); ok {
		return h
	}
	g.inFrame(s)
	g.frameQ(true, v, 8*uint64(s))
	return v
}

// vld puts the vector of slot s in V v, vst writes that to it.
func (g *agen) vld(v, s uint32) { g.vmov(v, g.vuse(v, s)) }

func (g *agen) vst(s, v uint32) {
	h, ok := g.vregTo(s)
	if !ok {
		g.frameQ(false, v, 8*uint64(s))
		return
	}
	g.vmov(h, v)
	g.wrote(s)
}

func (g *agen) vmov(d, s uint32) {
	if d != s {
		g.v3(nORR, d, s, s)
	}
}

// v3 emits enc with Vd = d, Vn = n, Vm = m.
func (g *agen) v3(enc, d, n, m uint32) { g.emit(enc | m<<16 | n<<5 | d) }

// vconst puts lo, hi in V v.
func (g *agen) vconst(v uint32, lo, hi uint64) {
	g.movImm(x16, lo)
	if hi == lo {
		g.emit(0x4e080c00 | x16<<5 | v) // dup v.2d, x16
		return
	}
	g.emit(0x9e670000 | x16<<5 | v) // fmov d, x16
	g.movImm(x16, hi)
	g.emit(0x4e181c00 | x16<<5 | v) // mov v.d[1], x16
}

// memN moves size bytes between register r and the memory at X1.
func (g *agen) memN(load bool, r uint32, size uint64) {
	enc := uint32(0x38206800)
	if load {
		enc = 0x38606800
	}
	g.emit(enc | uint32(lg2(size))<<30 | x1<<16 | xMem<<5 | r)
}

func lg2(n uint64) uint64 {
	k := uint64(0)
	for n > 1 {
		n >>= 1
		k++
	}
	return k
}

// simd compiles a vector instruction; false for one it leaves to the host.
func (g *agen) simd(in *instr) bool {
	sub := byte(in.op - opSIMD)
	if e := abins[sub]; e.enc != 0 {
		x, y := in.b, in.c
		if e.swap {
			x, y = y, x
		}
		x, y = g.vuse(0, x), g.vuse(1, y)
		d := g.fdst(in.a)
		g.v3(e.enc, d, x, y)
		if e.not {
			g.v3(nMVN, d, d, 0)
		}
		g.vst(in.a, d)
		return true
	}
	if e := aunary[sub]; e[0] != 0 {
		x, d := g.vuse(0, in.b), g.fdst(in.a)
		g.v3(e[0], d, x, 0)
		if e[1] != 0 {
			g.v3(e[1], d, d, 0)
		}
		g.vst(in.a, d)
		return true
	}
	switch {
	case sub <= 0x0b || sub >= 0x54 && sub <= 0x5d:
		g.simdMemory(in, sub)
		return true
	case sub >= 0x0f && sub <= 0x22:
		g.simdLane(in, sub)
		return true
	}
	switch sub {
	case 0x0d: // i8x16.shuffle: a table of the two vectors
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.vconst(2, g.fn.consts[in.imm], g.fn.consts[in.imm+1])
		g.v3(nTBL2, 0, 0, 2)
		g.vst(in.a, 0)
	case 0x0e: // i8x16.swizzle: an index from 16 on is 0
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.v3(nTBL1, 0, 0, 1)
		g.vst(in.a, 0)
	case 0x52: // v128.bitselect
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.vld(2, uint32(in.imm))
		g.v3(nBSL, 2, 0, 1)
		g.vst(in.a, 2)
	case 0xea, 0xeb, 0xf6, 0xf7: // pmin: b < a ? b : a; pmax: a < b ? b : a
		f := uint32(0)
		if sub >= 0xf6 {
			f = vF64
		}
		g.vld(0, in.b)
		g.vld(1, in.c)
		if sub&1 == 0 {
			g.v3(nFCMGT|f, 2, 0, 1)
		} else {
			g.v3(nFCMGT|f, 2, 1, 0)
		}
		g.v3(nBIT, 0, 1, 2)
		g.vst(in.a, 0)
	case 0x53: // v128.any_true
		g.halves(in.b)
		g.emit(0xaa010000) // orr x0, x0, x1
		g.emit(0xf100001f) // cmp x0, #0
		g.cset(aNE, x0)
		g.st(in.a, x0)
	case 0xc3: // i64x2.all_true
		g.halves(in.b)
		g.emit(0xf100001f) // cmp x0, #0
		g.emit(0xfa401824) // ccmp x1, #0, #4, ne
		g.cset(aNE, x0)
		g.st(in.a, x0)
	case 0x63, 0x83, 0xa3: // all_true: the least lane is not zero
		g.vld(0, in.b)
		g.v3(0x6e31a800|uint32(sub-0x63)/0x20<<22, 0, 0, 0) // uminv
		g.emit(0x1e260000)                                  // fmov w0, s0
		g.emit(0x7100001f)                                  // cmp w0, #0
		g.cset(aNE, x0)
		g.st(in.a, x0)
	case 0x64, 0x84, 0xa4: // bitmask: the sign of each lane, weighted, summed
		g.vld(0, in.b)
		switch sub {
		case 0x64:
			g.v3(0x4f090400, 0, 0, 0) // sshr v0.16b, #7
			g.vconst(1, 0x8040201008040201, 0x8040201008040201)
			g.v3(nAND, 0, 0, 1)
			g.v3(0x6e004000, 1, 0, 0) // ext v1.16b, v0.16b, v0.16b, #8
			g.v3(0x4e003800, 0, 0, 1) // zip1 v0.16b, v0.16b, v1.16b
			g.v3(0x4e71b800, 0, 0, 0) // addv h0, v0.8h
		case 0x84:
			g.v3(0x4f110400, 0, 0, 0) // sshr v0.8h, #15
			g.vconst(1, 0x0008000400020001, 0x0080004000200010)
			g.v3(nAND, 0, 0, 1)
			g.v3(0x4e71b800, 0, 0, 0)
		default:
			g.v3(0x4f210400, 0, 0, 0) // sshr v0.4s, #31
			g.vconst(1, 0x0000000200000001, 0x0000000800000004)
			g.v3(nAND, 0, 0, 1)
			g.v3(0x4eb1b800, 0, 0, 0) // addv s0, v0.4s
		}
		g.emit(0x1e260000) // fmov w0, s0
		g.st(in.a, x0)
	case 0xc4: // i64x2.bitmask
		g.halves(in.b)
		g.emit(0xd37ffc00) // lsr x0, x0, #63
		g.emit(0xd37ffc00 | x1<<5 | x1)
		g.emit(0xaa010400) // orr x0, x0, x1, lsl #1
		g.st(in.a, x0)
	case 0x65, 0x66, 0x85, 0x86: // narrow: the two halves, saturated
		enc := uint32(0x0e214800) // sqxtn
		if sub == 0x66 || sub == 0x86 {
			enc = 0x2e212800 // sqxtun
		}
		if sub >= 0x85 {
			enc |= vH
		}
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.v3(enc, 0, 0, 0)
		g.v3(enc|q, 0, 1, 0)
		g.vst(in.a, 0)
	case 0x6b, 0x6c, 0x6d, 0x8b, 0x8c, 0x8d, 0xab, 0xac, 0xad, 0xcb, 0xcc, 0xcd:
		// shifts: by the count modulo the lane's width, to the right as a
		// negative count
		shape := uint32(sub-0x6b) / 0x20
		kind := (sub - 0x6b) % 0x20
		g.ld(x0, in.c)
		g.emit(0x12000800 + shape<<10) // and w0, w0, #7 (15, 31, 63)
		if kind != 0 {
			g.emit(0x4b0003e0) // neg w0, w0
		}
		g.v3(nDUP|1<<(16+shape), 1, 0, 0)
		g.vld(0, in.b)
		enc := uint32(nUSHL)
		if kind == 1 {
			enc = nSSHL
		}
		g.v3(enc|shape<<22, 0, 0, 1)
		g.vst(in.a, 0)
	case 0x9c, 0x9d, 0x9e, 0x9f, 0xbc, 0xbd, 0xbe, 0xbf, 0xdc, 0xdd, 0xde, 0xdf: // extmul
		size := uint32(sub-0x9c) / 0x20 << 22
		k := (sub - 0x9c) % 0x20 // low_s, high_s, low_u, high_u
		enc := uint32(nSMULL)
		if k >= 2 {
			enc = nUMULL
		}
		if k&1 != 0 {
			enc |= q
		}
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.v3(enc|size, 0, 0, 1)
		g.vst(in.a, 0)
	case 0xba: // i32x4.dot_i16x8_s: the products, pairwise added
		g.vld(0, in.b)
		g.vld(1, in.c)
		g.v3(nSMULL|vH, 2, 0, 1)
		g.v3(nSMULL|vH|q, 3, 0, 1)
		g.v3(nADDP|vS, 0, 2, 3)
		g.vst(in.a, 0)
	case 0xd5: // i64x2.mul: of the general registers
		x, y := g.vuse(0, in.b), g.vuse(1, in.c)
		g.emit(0x9e660000 | x<<5 | x0) // fmov x0, d
		g.emit(0x9e660000 | y<<5 | x1) // fmov x1, d
		g.emit(0x4e183c00 | x<<5 | x2) // mov x2, v.d[1]
		g.emit(0x4e183c00 | y<<5 | x3) // mov x3, v.d[1]
		g.emit(0x9b017c00)             // mul x0, x0, x1
		g.emit(0x9b037c42)             // mul x2, x2, x3
		g.emit(0x9e670000 | x0<<5 | 0) // fmov d0, x0
		g.emit(0x4e181c00 | x2<<5 | 0) // mov v0.d[1], x2
		g.vst(in.a, 0)
	default:
		return false
	}
	return true
}

// halves puts the halves of slot s's vector in X0 and X1.
func (g *agen) halves(s uint32) {
	v := g.vuse(0, s)
	g.emit(0x9e660000 | v<<5 | x0) // fmov x0, d
	g.emit(0x4e183c00 | v<<5 | x1) // mov x1, v.d[1]
}

// ea puts the address of an access of size bytes at the address in slot b
// plus off in X1, trapping if it is beyond the memory.
func (g *agen) ea(b uint32, off, size uint64) {
	g.ld(x0, b)
	g.movR(false, x0, x0)
	if off < 4096 {
		g.emit(0x91000000 | uint32(off)<<10 | x0<<5 | x1) // add x1, x0, #off
	} else {
		g.movImm(x1, off)
		g.emit(0x8b000000 | x0<<16 | x1<<5 | x1) // add x1, x1, x0
	}
	g.emit(0x91000000 | uint32(size)<<10 | x1<<5 | x2) // add x2, x1, #size
	g.ldr(x3, xMemD, 8)
	g.cmp(true, x2, x3)
	g.trapIf(aHI, TrapMemoryOutOfBounds)
}

func (g *agen) simdMemory(in *instr, sub byte) {
	const ldrQ, strQ, ldrD, ldrS = 0x3ce06800, 0x3ca06800, 0xfc606800, 0xbc606800
	d := g.fdst(in.a)
	switch {
	case sub == 0x00:
		g.ea(in.b, in.imm, 16)
		g.v3(ldrQ, d, xMem, x1)
	case sub <= 0x06: // load and extend
		g.ea(in.b, in.imm, 8)
		g.v3(ldrD, d, xMem, x1)
		g.v3([...]uint32{0x0f08a400, 0x2f08a400, 0x0f10a400, 0x2f10a400, 0x0f20a400, 0x2f20a400}[sub-1], d, d, 0)
	case sub <= 0x0a: // load and splat: ld1r
		size := uint32(sub - 0x07)
		g.ea(in.b, in.imm, 1<<size)
		g.emit(0x8b000000 | x1<<16 | xMem<<5 | x16) // add x16, x22, x1
		g.emit(0x4d40c000 | size<<10 | x16<<5 | d)
	case sub == 0x0b:
		g.ea(in.b, in.imm, 16)
		g.v3(strQ, g.vuse(0, in.c), xMem, x1)
		return
	case sub <= 0x57: // load a lane
		size := uint64(1) << (sub - 0x54)
		g.ea(in.b, in.imm&0xffffffff, size)
		g.memN(true, x2, size)
		g.vld(0, in.c)
		g.setLane(0, x2, uint32(size), uint32(in.imm>>32))
		d = 0
	case sub <= 0x5b: // store a lane
		size := uint64(1) << (sub - 0x58)
		g.ea(in.b, in.imm&0xffffffff, size)
		g.getLane(false, x2, g.vuse(0, in.c), uint32(size), uint32(in.imm>>32))
		g.memN(false, x2, size)
		return
	default: // load32_zero, load64_zero
		enc, size := uint32(ldrS), uint64(4)
		if sub == 0x5d {
			enc, size = ldrD, 8
		}
		g.ea(in.b, in.imm, size)
		g.v3(enc, d, xMem, x1)
	}
	g.vst(in.a, d)
}

// setLane sets a lane of size bytes of V v to general register r.
func (g *agen) setLane(v, r, size, lane uint32) {
	g.emit(0x4e001c00 | (2*lane+1)*size<<16 | r<<5 | v) // ins
}

// getLane puts a lane of size bytes of V v in general register r, extended
// to 32 bits (signed) or with zeros.
func (g *agen) getLane(signed bool, r, v, size, lane uint32) {
	enc := uint32(0x0e003c00) // umov
	if signed {
		enc = 0x0e002c00 // smov
	}
	if size == 8 {
		enc |= q
	}
	g.emit(enc | (2*lane+1)*size<<16 | v<<5 | r)
}

// simdLane compiles the splats and the lanes' extraction and replacement.
func (g *agen) simdLane(in *instr, sub byte) {
	lane := uint32(in.imm)
	switch sub {
	case 0x0f, 0x10, 0x11, 0x12: // splat: dup
		x, d := g.use(x0, in.b), g.fdst(in.a)
		g.v3(nDUP|1<<(16+uint32(sub-0x0f)), d, x, 0)
		g.vst(in.a, d)
	case 0x13, 0x14: // of a lane
		x, d := g.fuse(sub == 0x14, 0, in.b), g.fdst(in.a)
		g.v3(0x4e000400|1<<(18+uint32(sub-0x13)), d, x, 0)
		g.vst(in.a, d)
	case 0x15, 0x16, 0x18, 0x19, 0x1b, 0x1d: // extract
		size := [...]uint32{1, 1, 0, 2, 2, 0, 4, 0, 8}[sub-0x15]
		x, d := g.vuse(0, in.b), g.dst(in.a, x0)
		g.getLane(sub == 0x15 || sub == 0x18, d, x, size, lane)
		g.st(in.a, d)
	case 0x1f, 0x21: // to a float: dup of a lane alone
		double := sub == 0x21
		size := uint32(4)
		if double {
			size = 8
		}
		x, d := g.vuse(0, in.b), g.fdst(in.a)
		g.emit(0x5e000400 | (2*lane+1)*size<<16 | x<<5 | d)
		g.stF(double, in.a, d)
	case 0x20, 0x22: // replace by a float: ins of a lane
		size := uint32(4)
		if sub == 0x22 {
			size = 8
		}
		y := g.fuse(sub == 0x22, 1, in.c)
		g.vld(0, in.b)
		g.emit(0x6e000400 | (2*lane+1)*size<<16 | y<<5 | 0)
		g.vst(in.a, 0)
	default: // replace
		size := [...]uint32{1, 0, 0, 2, 0, 4, 0, 8}[sub-0x17]
		y := g.use(x2, in.c)
		d := g.fdst(in.a)
		g.vld(d, in.b)
		g.setLane(d, y, size, lane)
		g.vst(in.a, d)
	}
}

// simdCompiles says whether vector instruction sub is compiled (for tests).
func simdCompiles(sub byte) bool {
	g := &agen{fn: &funcCode{consts: make([]uint64, 2)}, traps: map[TrapCode][]int{}}
	return g.simd(&instr{op: opSIMD + uint16(sub)})
}
