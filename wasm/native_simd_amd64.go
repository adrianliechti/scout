//go:build linux || darwin || windows

package wasm

import (
	"encoding/binary"

	"golang.org/x/sys/cpu"
)

// The vector instructions on x86-64, with SSE up to 4.2, and the forms of
// AVX that leave their operands as they are if the processor has them. An
// instruction reads its vectors from their registers, or loads them from
// the frame (unaligned, as a v128 takes two slots at any 8 bytes) to XMM0
// and XMM1; what takes more than one step it computes in XMM0 to XMM4, with
// XMM5 for a complement. Masks and other constants are in the code's pool
// (vconst).
//
// Without SSSE3, SSE4.1 and SSE4.2 the host runs them.

var hasSIMD = cpu.X86.HasSSSE3 && cpu.X86.HasSSE41 && cpu.X86.HasSSE42

const xmm3, xmm4, xmm5 = 3, 4, 5

// The opcode maps of vop.
const (
	m66   = 0x000 // 66 0F op
	m6638 = 0x100 // 66 0F 38 op
	m0F   = 0x200 // 0F op
	mF3   = 0x300 // F3 0F op
)

// vop emits d = d op s.
func (g *gen) vop(op uint16, d, s uint8) {
	switch op >> 8 {
	case 0:
		g.sse(0x66, false, d, xr(s), byte(op))
	case 1:
		g.ins(0x66, false, d, xr(s), false, 0x0f, 0x38, byte(op))
	case 2:
		g.sse(0, false, d, xr(s), byte(op))
	default:
		g.sse(0xf3, false, d, xr(s), byte(op))
	}
}

// vop3 emits d = x op y, of a register x and a register or the frame y. The
// operation commutes or not; d may be that of an operand.
func (g *gen) vop3(op uint16, d, x uint8, y xop, commutes bool) {
	if hasAVX {
		pre, opmap := byte(vex66), byte(vex0F)
		switch op >> 8 {
		case 1:
			opmap = vex0F38
		case 2:
			pre = vexNone
		case 3:
			pre = vexF3
		}
		g.vex(pre, opmap, false, byte(op), d, x, y)
		return
	}
	if y.mem { // which SSE has aligned
		g.sse(0xf3, false, xmm1, y, 0x6f)
		y = xr(xmm1)
	}
	switch {
	case y.reg != d || x == d:
		g.vmov(d, x)
		g.vop(op, d, y.reg)
	case commutes:
		g.vop(op, d, x)
	default:
		g.vmov(xmm5, y.reg)
		g.vmov(d, x)
		g.vop(op, d, xmm5)
	}
}

// vuse is the XMM register that has the vector of slot s, or x with it.
func (g *gen) vuse(x uint8, s uint32) uint8 {
	if r, ok := g.xg(s); ok {
		return r
	}
	g.vld(x, s)
	return x
}

// vld puts the vector of slot s in XMM x, vst writes that to it.
func (g *gen) vld(x uint8, s uint32) {
	if r, ok := g.xg(s); ok {
		g.vmov(x, r)
		return
	}
	g.sse(0xf3, false, x, g.src(s), 0x6f) // movdqu
}

func (g *gen) vst(s uint32, x uint8) {
	if r, ok := g.vregTo(s); ok {
		g.vmov(uint8(r), x)
		g.wrote(s)
		return
	}
	g.sse(0xf3, false, x, slot(s), 0x7f)
}

func (g *gen) vmov(d, s uint8) {
	if d != s {
		g.sse(0, false, d, xr(s), 0x28) // movaps
	}
}
func (g *gen) vzero(x uint8) { g.sse(0, false, x, xr(x), 0x57) }    // xorps
func (g *gen) vones(x uint8) { g.sse(0x66, false, x, xr(x), 0x76) } // pcmpeqd

// vnot complements XMM x, with XMM5.
func (g *gen) vnot(x uint8) {
	g.vones(xmm5)
	g.sse(0x66, false, x, xr(xmm5), 0xef)
}

// vshift shifts XMM x by n: op 0x71 (words), 0x72 (doublewords) or 0x73
// (quadwords, and psrldq), sub 2 right, 4 right arithmetic, 6 left.
func (g *gen) vshift(op byte, sub, x uint8, n byte) {
	g.ins(0x66, false, sub, xr(x), false, 0x0f, op)
	g.raw(n)
}

func (g *gen) pshufd(d, s uint8, sel byte) {
	g.ins(0x66, false, d, xr(s), false, 0x0f, 0x70)
	g.raw(sel)
}

// vcmp emits cmpps (or cmppd, double) d, s, pred.
func (g *gen) vcmp(double bool, d, s uint8, pred byte) {
	pre := byte(0)
	if double {
		pre = 0x66
	}
	g.sse(pre, false, d, xr(s), 0xc2)
	g.raw(pred)
}

// vconst loads the 16 bytes lo, hi from the pool to XMM x.
func (g *gen) vconst(x uint8, lo, hi uint64) {
	at := g.sse(0xf3, false, x, xop{mem: true, rip: true}, 0x6f)
	g.vpool = append(g.vpool, vpoolRef{at, [2]uint64{lo, hi}})
}

// vpoolOp emits an instruction of the 0F map without a prefix (andps and
// the like) on XMM x and 16 bytes of the pool, which are aligned.
func (g *gen) vpoolOp(op byte, x uint8, lo, hi uint64) {
	at := g.sse(0, false, x, xop{mem: true, rip: true}, op)
	g.vpool = append(g.vpool, vpoolRef{at, [2]uint64{lo, hi}})
}

type vpoolRef struct {
	at int
	v  [2]uint64
}

// bytes8 is b in each byte of a word.
func bytes8(b byte) uint64 { return 0x0101010101010101 * uint64(b) }

// vbin is a vector instruction that is one instruction of SSE of its
// operands b and c (swap: c and b), maybe complemented.
type vbin struct {
	op                  uint16
	swap, not, commutes bool
}

var vbins [256]vbin

// vunary are those that are one instruction on their operand.
var vunary [256]uint16

func init() {
	b := &vbins
	cmp := func(at int, eq, gt uint16) {
		b[at] = vbin{op: eq}
		b[at+1] = vbin{op: eq, not: true}
		b[at+2] = vbin{op: gt, swap: true}
		b[at+4] = vbin{op: gt}
		b[at+6] = vbin{op: gt, not: true}
		b[at+8] = vbin{op: gt, swap: true, not: true}
	}
	cmp(0x23, 0x74, 0x64)
	cmp(0x2d, 0x75, 0x65)
	cmp(0x37, 0x76, 0x66)
	b[0xd6] = vbin{op: m6638 | 0x29}
	b[0xd7] = vbin{op: m6638 | 0x29, not: true}
	b[0xd8] = vbin{op: m6638 | 0x37, swap: true}
	b[0xd9] = vbin{op: m6638 | 0x37}
	b[0xda] = vbin{op: m6638 | 0x37, not: true}
	b[0xdb] = vbin{op: m6638 | 0x37, swap: true, not: true}
	for sub, op := range map[byte]uint16{
		0x4e: 0xdb, 0x50: 0xeb, 0x51: 0xef, // and or xor
		// i8x16
		0x65: 0x63, 0x66: 0x67, 0x6e: 0xfc, 0x6f: 0xec, 0x70: 0xdc, 0x71: 0xf8, 0x72: 0xe8, 0x73: 0xd8,
		0x76: m6638 | 0x38, 0x77: 0xda, 0x78: m6638 | 0x3c, 0x79: 0xde, 0x7b: 0xe0,
		// i16x8
		0x85: 0x6b, 0x86: m6638 | 0x2b, 0x8e: 0xfd, 0x8f: 0xed, 0x90: 0xdd, 0x91: 0xf9, 0x92: 0xe9, 0x93: 0xd9,
		0x95: 0xd5, 0x96: 0xea, 0x97: m6638 | 0x3a, 0x98: 0xee, 0x99: m6638 | 0x3e, 0x9b: 0xe3,
		// i32x4
		0xae: 0xfe, 0xb1: 0xfa, 0xb5: m6638 | 0x40, 0xb6: m6638 | 0x39, 0xb7: m6638 | 0x3b,
		0xb8: m6638 | 0x3d, 0xb9: m6638 | 0x3f, 0xba: 0xf5,
		// i64x2
		0xce: 0xd4, 0xd1: 0xfb,
		// f32x4, f64x2: add sub mul div
		0xe4: m0F | 0x58, 0xe5: m0F | 0x5c, 0xe6: m0F | 0x59, 0xe7: m0F | 0x5e,
		0xf0: 0x58, 0xf1: 0x5c, 0xf2: 0x59, 0xf3: 0x5e,
	} {
		b[sub] = vbin{op: op}
	}
	b[0x4f] = vbin{op: 0xdf, swap: true} // andnot: pandn
	// pmin and pmax: minps and maxps the other way round
	b[0xea] = vbin{op: m0F | 0x5d, swap: true}
	b[0xeb] = vbin{op: m0F | 0x5f, swap: true}
	b[0xf6] = vbin{op: 0x5d, swap: true}
	b[0xf7] = vbin{op: 0x5f, swap: true}

	// those that do not commute: subtractions, narrowing, and as said above
	for sub := range b {
		e := &b[sub]
		switch byte(sub) {
		case 0x65, 0x66, 0x71, 0x72, 0x73, 0x85, 0x86, 0x91, 0x92, 0x93, 0xb1, 0xd1, 0xe5, 0xe7, 0xf1, 0xf3:
		default:
			eq := e.op == 0x74 || e.op == 0x75 || e.op == 0x76 || e.op == m6638|0x29
			e.commutes = !e.swap && (eq || sub < 0x23 || sub > 0x40 && (sub < 0xd6 || sub > 0xdb))
		}
	}

	for sub, op := range map[byte]uint16{
		0x60: m6638 | 0x1c, 0x80: m6638 | 0x1d, 0xa0: m6638 | 0x1e, // abs
		0x87: m6638 | 0x20, 0x89: m6638 | 0x30, 0xa7: m6638 | 0x23, // extend_low
		0xa9: m6638 | 0x33, 0xc7: m6638 | 0x25, 0xc9: m6638 | 0x35,
		0xe3: m0F | 0x51, 0xef: 0x51, // sqrt
		0xfa: m0F | 0x5b, 0xfe: mF3 | 0xe6, // convert from i32
		0x5e: 0x5a, 0x5f: m0F | 0x5a, // demote, promote
	} {
		vunary[sub] = op
	}
}

// simd compiles a vector instruction; false for one it leaves to the host.
func (g *gen) simd(in *instr) bool {
	if !hasSIMD {
		return false
	}
	sub := byte(in.op - opSIMD)
	if e := vbins[sub]; e.op != 0 {
		x, y := in.b, in.c
		if e.swap {
			x, y = y, x
		}
		d := g.fdest(in.a)
		g.vop3(e.op, d, g.vuse(xmm0, x), g.fsrc(y), e.commutes)
		if e.not {
			g.vnot(d)
		}
		g.vst(in.a, d)
		return true
	}
	if op := vunary[sub]; op != 0 {
		d := g.fdest(in.a)
		g.vop(op, d, g.vuse(xmm0, in.b))
		g.vst(in.a, d)
		return true
	}
	switch {
	case sub <= 0x0b || sub >= 0x54 && sub <= 0x5d:
		return g.simdMemory(in, sub)
	case sub >= 0x0f && sub <= 0x22:
		g.simdLane(in, sub)
		return true
	}
	switch sub {
	case 0x0d:
		g.shuffle(in)
	case 0x0e: // i8x16.swizzle: an index from 16 on has its top bit set
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vconst(xmm2, bytes8(0x70), bytes8(0x70))
		g.vop(0xdc, xmm1, xmm2)       // paddusb
		g.vop(m6638|0x00, xmm0, xmm1) // pshufb
		g.vst(in.a, xmm0)
	case 0x26, 0x28, 0x2a, 0x2c, 0x30, 0x32, 0x34, 0x36, 0x3a, 0x3c, 0x3e, 0x40:
		// unsigned comparisons: a <= b if min(a, b) == a, a >= b if max(a, b) == a
		base := sub - (sub-0x23)%10 // eq of the shape
		k := sub - base             // 3 lt_u, 5 gt_u, 7 le_u, 9 ge_u
		var eq, mn, mx uint16
		switch base {
		case 0x23:
			eq, mn, mx = 0x74, 0xda, 0xde
		case 0x2d:
			eq, mn, mx = 0x75, m6638|0x3a, m6638|0x3e
		default:
			eq, mn, mx = 0x76, m6638|0x3b, m6638|0x3f
		}
		op := mx
		if k == 5 || k == 7 {
			op = mn
		}
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vmov(xmm2, xmm0)
		g.vop(op, xmm2, xmm1)
		g.vop(eq, xmm0, xmm2)
		if k == 3 || k == 5 {
			g.vnot(xmm0)
		}
		g.vst(in.a, xmm0)
	case 0x41, 0x42, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a, 0x4b, 0x4c: // float comparisons
		double := sub >= 0x47
		k := sub - 0x41
		if double {
			k = sub - 0x47
		}
		x, y := in.b, in.c
		if k == 3 || k == 5 { // gt, ge: lt, le the other way round
			x, y = y, x
		}
		g.vld(xmm0, x)
		g.vld(xmm1, y)
		g.vcmp(double, xmm0, xmm1, [...]byte{0, 4, 1, 1, 2, 2}[k])
		g.vst(in.a, xmm0)
	case 0x4d: // v128.not
		g.vld(xmm0, in.b)
		g.vnot(xmm0)
		g.vst(in.a, xmm0)
	case 0x52: // v128.bitselect: ((x ^ y) & m) ^ y
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vld(xmm2, uint32(in.imm))
		g.vop(0xef, xmm0, xmm1)
		g.vop(0xdb, xmm0, xmm2)
		g.vop(0xef, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x53: // v128.any_true
		x := g.vuse(xmm0, in.b)
		g.vop(m6638|0x17, x, x) // ptest
		g.setTo(in.a, ccNE)
	case 0x63, 0x83, 0xa3, 0xc3: // all_true: no lane is zero
		eq := [...]uint16{0x74, 0x75, 0x76, m6638 | 0x29}[(sub-0x63)/0x20]
		g.vzero(xmm1)
		g.vop(eq, xmm1, g.vuse(xmm0, in.b))
		g.vop(m6638|0x17, xmm1, xmm1) // ptest
		g.setTo(in.a, ccE)
	case 0x64, 0x84, 0xa4, 0xc4: // bitmask
		g.vld(xmm0, in.b)
		switch sub {
		case 0x64:
			g.sse(0x66, false, rax, xr(xmm0), 0xd7) // pmovmskb
		case 0x84:
			g.vop(0x63, xmm0, xmm0) // packsswb
			g.sse(0x66, false, rax, xr(xmm0), 0xd7)
			g.ins(0, false, rax, xr(rax), true, 0x0f, 0xb6) // movzx eax, al
		case 0xa4:
			g.sse(0, false, rax, xr(xmm0), 0x50) // movmskps
		default:
			g.sse(0x66, false, rax, xr(xmm0), 0x50) // movmskpd
		}
		g.st64(in.a, rax)
	case 0x61, 0x81, 0xa1, 0xc1: // neg
		g.vld(xmm0, in.b)
		g.vzero(xmm1)
		g.vop(uint16([...]byte{0xf8, 0xf9, 0xfa, 0xfb}[(sub-0x61)/0x20]), xmm1, xmm0) // psub
		g.vst(in.a, xmm1)
	case 0x62: // i8x16.popcnt: of each half byte, from a table
		g.vld(xmm0, in.b)
		g.vconst(xmm2, bytes8(0x0f), bytes8(0x0f))
		g.vmov(xmm1, xmm0)
		g.vshift(0x71, 2, xmm1, 4)
		g.vop(0xdb, xmm0, xmm2)
		g.vop(0xdb, xmm1, xmm2)
		g.vconst(xmm3, 0x0302020102010100, 0x0403030203020201)
		g.vmov(xmm4, xmm3)
		g.vop(m6638|0x00, xmm3, xmm0)
		g.vop(m6638|0x00, xmm4, xmm1)
		g.vop(0xfc, xmm3, xmm4)
		g.vst(in.a, xmm3)
	case 0x67, 0x68, 0x69, 0x6a, 0x74, 0x75, 0x7a, 0x94: // ceil floor trunc nearest
		op, mode := byte(0x08), byte(0)
		switch sub {
		case 0x67, 0x74:
			mode = 2
		case 0x68, 0x75:
			mode = 1
		case 0x69, 0x7a:
			mode = 3
		}
		if sub >= 0x74 {
			op = 0x09
		}
		g.vld(xmm0, in.b)
		g.ins(0x66, false, xmm0, xr(xmm0), false, 0x0f, 0x3a, op) // roundps, roundpd
		g.raw(mode | 8)
		g.vst(in.a, xmm0)
	case 0x6b, 0x6c, 0x6d, 0x8b, 0x8c, 0x8d, 0xab, 0xac, 0xad, 0xcb, 0xcc, 0xcd:
		g.simdShift(in, sub)
	case 0x7c: // i16x8.extadd_pairwise_i8x16_s: pmaddubsw of ones and the bytes
		g.vld(xmm1, in.b)
		g.vones(xmm0)
		g.vop(m6638|0x1c, xmm0, xmm0) // pabsb: ones
		g.vop(m6638|0x04, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x7d: // _u: of the bytes and ones
		g.vld(xmm0, in.b)
		g.vones(xmm1)
		g.vop(m6638|0x1c, xmm1, xmm1)
		g.vop(m6638|0x04, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x7e: // i32x4.extadd_pairwise_i16x8_s: pmaddwd with ones
		g.vld(xmm0, in.b)
		g.vones(xmm1)
		g.vshift(0x71, 2, xmm1, 15)
		g.vop(0xf5, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x7f: // _u: the high halves plus the low ones
		g.vld(xmm0, in.b)
		g.vmov(xmm1, xmm0)
		g.vshift(0x72, 2, xmm1, 16)
		g.vshift(0x72, 6, xmm0, 16)
		g.vshift(0x72, 2, xmm0, 16)
		g.vop(0xfe, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x82: // i16x8.q15mulr_sat_s: pmulhrsw, but for -1 * -1
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vop(m6638|0x0b, xmm0, xmm1)
		g.vones(xmm1)
		g.vshift(0x71, 6, xmm1, 15)
		g.vop(0x75, xmm1, xmm0)
		g.vop(0xef, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0x88, 0x8a, 0xa8, 0xaa, 0xc8, 0xca: // extend_high
		g.vld(xmm0, in.b)
		g.vop(0x6d, xmm0, xmm0) // punpckhqdq
		g.vop(vunary[sub-1], xmm0, xmm0)
		g.vst(in.a, xmm0)
	case 0x9c, 0x9d, 0x9e, 0x9f: // i16x8.extmul_*_i8x16
		ext := uint16(m6638 | 0x20)
		if sub >= 0x9e {
			ext = m6638 | 0x30
		}
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		if sub&1 != 0 {
			g.vop(0x6d, xmm0, xmm0)
			g.vop(0x6d, xmm1, xmm1)
		}
		g.vop(ext, xmm0, xmm0)
		g.vop(ext, xmm1, xmm1)
		g.vop(0xd5, xmm0, xmm1) // pmullw
		g.vst(in.a, xmm0)
	case 0xbc, 0xbd, 0xbe, 0xbf: // i32x4.extmul_*_i16x8: the low and high halves of the products
		hi := uint16(0xe5) // pmulhw
		if sub >= 0xbe {
			hi = 0xe4 // pmulhuw
		}
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vmov(xmm2, xmm0)
		g.vop(0xd5, xmm2, xmm1)
		g.vop(hi, xmm0, xmm1)
		if sub&1 == 0 {
			g.vop(0x61, xmm2, xmm0) // punpcklwd
		} else {
			g.vop(0x69, xmm2, xmm0) // punpckhwd
		}
		g.vst(in.a, xmm2)
	case 0xdc, 0xdd, 0xde, 0xdf: // i64x2.extmul_*_i32x4
		sel := byte(0x50)
		if sub&1 != 0 {
			sel = 0xfa
		}
		mul := uint16(m6638 | 0x28) // pmuldq
		if sub >= 0xde {
			mul = 0xf4 // pmuludq
		}
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.pshufd(xmm0, xmm0, sel)
		g.pshufd(xmm1, xmm1, sel)
		g.vop(mul, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0xc0: // i64x2.abs
		g.vld(xmm0, in.b)
		g.vmov(xmm1, xmm0)
		g.vshift(0x72, 4, xmm1, 31)
		g.pshufd(xmm1, xmm1, 0xf5)
		g.vop(0xef, xmm0, xmm1)
		g.vop(0xfb, xmm0, xmm1)
		g.vst(in.a, xmm0)
	case 0xd5: // i64x2.mul: of the halves
		g.vld(xmm0, in.b)
		g.vld(xmm1, in.c)
		g.vmov(xmm2, xmm0)
		g.vshift(0x73, 2, xmm2, 32)
		g.vop(0xf4, xmm2, xmm1)
		g.vmov(xmm3, xmm1)
		g.vshift(0x73, 2, xmm3, 32)
		g.vop(0xf4, xmm3, xmm0)
		g.vop(0xd4, xmm2, xmm3)
		g.vshift(0x73, 6, xmm2, 32)
		g.vop(0xf4, xmm0, xmm1)
		g.vop(0xd4, xmm0, xmm2)
		g.vst(in.a, xmm0)
	case 0xe0, 0xe1, 0xec, 0xed: // abs, neg: of the sign bits
		g.vld(xmm0, in.b)
		g.vones(xmm1)
		op, n := byte(0x72), byte(1)
		if sub >= 0xec {
			op = 0x73
		}
		if sub&1 == 0 {
			g.vshift(op, 2, xmm1, n)
			g.vop(m0F|0x54, xmm0, xmm1) // andps
		} else {
			n = 31
			if sub >= 0xec {
				n = 63
			}
			g.vshift(op, 6, xmm1, n)
			g.vop(m0F|0x57, xmm0, xmm1) // xorps
		}
		g.vst(in.a, xmm0)
	case 0xe8, 0xe9, 0xf4, 0xf5: // min, max
		g.simdMinMax(in, sub >= 0xf4, sub&1 != 0)
	default:
		return g.simdConvert(in, sub)
	}
	return true
}

// shuffle compiles i8x16.shuffle.
func (g *gen) shuffle(in *instr) {
	var lanes [16]byte
	binary.LittleEndian.PutUint64(lanes[:], g.fn.consts[in.imm])
	binary.LittleEndian.PutUint64(lanes[8:], g.fn.consts[in.imm+1])
	var m1, m2 [16]byte
	first, second := false, false
	for i, l := range lanes {
		m1[i], m2[i] = 0x80, 0x80
		if l < 16 {
			m1[i], first = l, true
		} else {
			m2[i], second = l-16, true
		}
	}
	d := g.fdest(in.a)
	one := in.b
	if !first {
		one = in.c
		m1 = m2
	}
	if first != second { // of one vector
		if sel, ok := shuffle32(&m1); ok {
			g.pshufd(d, g.vuse(xmm0, one), sel)
			g.vst(in.a, d)
			return
		}
		g.vshuffle(d, g.vuse(xmm0, one), &m1)
		g.vst(in.a, d)
		return
	}
	x, y := g.vuse(xmm0, in.b), g.vuse(xmm1, in.c)
	if op, swap, ok := unpacks(&lanes); ok {
		if swap {
			x, y = y, x
		}
		g.vop3(op, d, x, xr(y), false)
		g.vst(in.a, d)
		return
	}
	if n, ok := concats(&lanes); ok { // bytes n to n+15 of both
		if n > 16 {
			x, y, n = y, x, n-16
		}
		if hasAVX {
			g.vex(vex66, vex0F3A, false, 0x0f, d, y, xr(x)) // vpalignr
			g.raw(n)
		} else {
			g.vmov(xmm5, y)
			g.ins(0x66, false, xmm5, xr(x), false, 0x0f, 0x3a, 0x0f)
			g.raw(n)
			d = xmm5
		}
		g.vst(in.a, d)
		return
	}
	if sel, ok := shuffles2(&lanes); ok { // two lanes of 32 bits of each
		if hasAVX {
			g.vex(vexNone, vex0F, false, 0xc6, d, x, xr(y)) // vshufps
		} else {
			g.vmov(xmm5, x)
			g.sse(0, false, xmm5, xr(y), 0xc6)
			d = xmm5
		}
		g.raw(sel)
		g.vst(in.a, d)
		return
	}
	g.vshuffle(xmm0, x, &m1)
	g.vshuffle(xmm1, y, &m2)
	g.vop3(0xeb, d, xmm0, xr(xmm1), true) // por
	g.vst(in.a, d)
}

// vshuffle sets XMM d to the bytes of XMM x that m says (pshufb).
func (g *gen) vshuffle(d, x uint8, m *[16]byte) {
	lo, hi := binary.LittleEndian.Uint64(m[:]), binary.LittleEndian.Uint64(m[8:])
	op := xop{mem: true, rip: true}
	var at int
	if hasAVX {
		at = g.vex(vex66, vex0F38, false, 0x00, d, x, op)
	} else {
		g.vmov(d, x)
		at = g.ins(0x66, false, d, op, false, 0x0f, 0x38, 0x00)
	}
	g.vpool = append(g.vpool, vpoolRef{at, [2]uint64{lo, hi}})
}

// shuffle32 is the selector of pshufd for a shuffle of whole lanes of 32
// bits.
func shuffle32(m *[16]byte) (sel byte, ok bool) {
	for i := range 4 {
		l := m[4*i]
		if l&3 != 0 || l >= 16 || m[4*i+1] != l+1 || m[4*i+2] != l+2 || m[4*i+3] != l+3 {
			return 0, false
		}
		sel |= l / 4 << (2 * i)
	}
	return sel, true
}

// shuffles2 is that of shufps, whose lower half is of the first vector and
// upper half of the second.
func shuffles2(m *[16]byte) (sel byte, ok bool) {
	var a [16]byte
	for i, l := range m {
		if l>>4 != byte(i>>3) {
			return 0, false
		}
		a[i] = l & 15
	}
	return shuffle32(&a)
}

// unpacks is the instruction that interleaves the lanes of the lower or the
// upper halves of two vectors as m does.
func unpacks(m *[16]byte) (op uint16, swap, ok bool) {
	ops := [...]uint16{0x60, 0x61, 0x62, 0x6c, 0x68, 0x69, 0x6a, 0x6d}
	for k, op := range ops {
		size := 1 << (k & 3)
		from := k >> 2 * 8
		same, swapped := true, true
		for i, l := range m {
			lane := i / size
			at := byte(from + lane/2*size + i%size)
			same = same && l == at+byte(lane&1*16)
			swapped = swapped && l == at+byte((lane&1^1)*16)
		}
		if same || swapped {
			return op, swapped, true
		}
	}
	return 0, false, false
}

// concats is the first byte of a shuffle that takes 16 in a row of the two
// vectors, the first after the second again.
func concats(m *[16]byte) (n byte, ok bool) {
	for i, l := range m {
		if l != (m[0]+byte(i))&31 {
			return 0, false
		}
	}
	return m[0], true
}

// simdMemory compiles the loads and stores.
func (g *gen) simdMemory(in *instr, sub byte) bool {
	d := uint8(xmm0)
	if sub != 0x0b && sub-0x58 > 3 {
		d = g.fdest(in.a)
	}
	switch {
	case sub == 0x00:
		g.sse(0xf3, false, d, g.addr(in.b, in.imm, 16), 0x6f)
	case sub <= 0x06: // load and extend: pmovsx, pmovzx
		g.ins(0x66, false, d, g.addr(in.b, in.imm, 8), false, 0x0f, 0x38, [...]byte{0x20, 0x30, 0x23, 0x33, 0x25, 0x35}[sub-1])
	case sub <= 0x08: // load and splat
		size := int32(1) << (sub - 0x07)
		m := g.addr(in.b, in.imm, size)
		g.loadN(rax, m, size)
		g.splat(d, rax, size)
	case sub == 0x09:
		g.sse(0x66, false, d, g.addr(in.b, in.imm, 4), 0x6e) // movd
		g.pshufd(d, d, 0)
	case sub == 0x0a:
		g.sse(0xf2, false, d, g.addr(in.b, in.imm, 8), 0x12) // movddup
	case sub == 0x0b:
		m := g.addr(in.b, in.imm, 16)
		g.sse(0xf3, false, g.vuse(xmm0, in.c), m, 0x7f)
		return true
	case sub <= 0x57: // load a lane
		m := g.addr(in.b, in.imm&0xffffffff, 1<<(sub-0x54))
		g.vld(xmm0, in.c)
		g.insertLane(xmm0, m, int32(1)<<(sub-0x54), byte(in.imm>>32))
		d = xmm0
	case sub <= 0x5b: // store a lane
		m := g.addr(in.b, in.imm&0xffffffff, 1<<(sub-0x58))
		g.extractLane(m, g.vuse(xmm0, in.c), int32(1)<<(sub-0x58), byte(in.imm>>32))
		return true
	case sub == 0x5c: // load32_zero
		g.sse(0x66, false, d, g.addr(in.b, in.imm, 4), 0x6e) // movd
	default: // load64_zero
		g.sse(0xf3, false, d, g.addr(in.b, in.imm, 8), 0x7e) // movq
	}
	g.vst(in.a, d)
	return true
}

// insertLane sets a lane of size bytes of XMM x to a general register or
// memory.
func (g *gen) insertLane(x uint8, s xop, size int32, lane byte) {
	switch size {
	case 1:
		g.ins(0x66, false, x, s, false, 0x0f, 0x3a, 0x20) // pinsrb
	case 2:
		g.sse(0x66, false, x, s, 0xc4) // pinsrw
	default:
		g.ins(0x66, size == 8, x, s, false, 0x0f, 0x3a, 0x22) // pinsrd, pinsrq
	}
	g.raw(lane)
}

// extractLane writes a lane of size bytes of XMM x to a general register,
// zero-extended, or memory.
func (g *gen) extractLane(d xop, x uint8, size int32, lane byte) {
	switch {
	case size >= 4 && lane == 0:
		g.sse(0x66, size == 8, x, d, 0x7e) // movd, movq
		return
	case size == 1:
		g.ins(0x66, false, x, d, false, 0x0f, 0x3a, 0x14) // pextrb
	case size == 2:
		g.ins(0x66, false, x, d, false, 0x0f, 0x3a, 0x15) // pextrw
	default:
		g.ins(0x66, size == 8, x, d, false, 0x0f, 0x3a, 0x16) // pextrd, pextrq
	}
	g.raw(lane)
}

// loadN loads size bytes at m to r, zero-extended.
func (g *gen) loadN(r uint8, m xop, size int32) {
	switch size {
	case 1:
		g.ins(0, false, r, m, false, 0x0f, 0xb6)
	case 2:
		g.ins(0, false, r, m, false, 0x0f, 0xb7)
	default:
		g.mov(size == 8, r, m)
	}
}

// splat sets each lane of size bytes of XMM x to general register r.
func (g *gen) splat(x, r uint8, size int32) {
	g.sse(0x66, size == 8, x, xr(r), 0x6e) // movd, movq
	switch size {
	case 1:
		g.vop(0x60, x, x) // punpcklbw
		fallthrough
	case 2:
		g.sse(0xf2, false, x, xr(x), 0x70) // pshuflw
		g.raw(0)
		g.pshufd(x, x, 0)
	case 4:
		g.pshufd(x, x, 0)
	default:
		g.vop(0x6c, x, x) // punpcklqdq
	}
}

// simdLane compiles the splats and the lanes' extraction and replacement.
func (g *gen) simdLane(in *instr, sub byte) {
	switch {
	case sub == 0x13: // f32x4.splat
		d := g.fdest(in.a)
		x, ok := g.xg(in.b)
		if !ok {
			x = d
			g.ldF32(d, in.b)
		}
		g.pshufd(d, x, 0)
		g.vst(in.a, d)
		return
	case sub == 0x14:
		d := g.fdest(in.a)
		g.sse(0xf2, false, d, g.fsrc(in.b), 0x12) // movddup
		g.vst(in.a, d)
		return
	case sub < 0x13:
		d := g.fdest(in.a)
		g.splat(d, g.srcReg(rax, in.b), 1<<(sub-0x0f))
		g.vst(in.a, d)
		return
	}
	lane := byte(in.imm)
	switch sub {
	case 0x15, 0x16, 0x18, 0x19, 0x1b, 0x1d: // extract
		size := [...]int32{1, 1, 0, 2, 2, 0, 4, 0, 8}[sub-0x15]
		x := g.vuse(xmm0, in.b)
		d := g.dest(in.a)
		g.extractLane(xr(d), x, size, lane)
		switch sub {
		case 0x15:
			g.ins(0, false, d, xr(d), true, 0x0f, 0xbe) // movsx
		case 0x18:
			g.ins(0, false, d, xr(d), false, 0x0f, 0xbf)
		}
		g.st64(in.a, d)
	case 0x1f: // f32x4.extract_lane
		d := g.fdest(in.a)
		x := g.vuse(xmm0, in.b)
		if lane == 0 {
			g.vmov(d, x)
		} else {
			g.pshufd(d, x, lane)
		}
		g.stF32(in.a, d)
	case 0x21:
		d := g.fdest(in.a)
		x := g.vuse(xmm0, in.b)
		if lane == 0 {
			g.vmov(d, x)
		} else {
			g.pshufd(d, x, 0xee)
		}
		g.stF64(in.a, d)
	case 0x20: // f32x4.replace_lane
		g.ldF32(xmm1, in.c)
		g.vld(xmm0, in.b)
		g.ins(0x66, false, xmm0, xr(xmm1), false, 0x0f, 0x3a, 0x21) // insertps
		g.raw(lane << 4)
		g.vst(in.a, xmm0)
	case 0x22:
		g.ldF64(xmm1, in.c)
		g.vld(xmm0, in.b)
		if lane == 0 {
			g.sse(0xf2, false, xmm0, xr(xmm1), 0x10) // movsd
		} else {
			g.vop(0x6c, xmm0, xmm1) // punpcklqdq
		}
		g.vst(in.a, xmm0)
	default: // replace
		size := [...]int32{1, 0, 0, 2, 0, 4, 0, 8}[sub-0x17]
		d := g.fdest(in.a)
		g.vld(d, in.b)
		g.insertLane(d, xr(g.srcReg(rax, in.c)), size, lane)
		g.vst(in.a, d)
	}
}

// simdShift compiles the shifts by a count in a slot, modulo the lane's
// width.
func (g *gen) simdShift(in *instr, sub byte) {
	shape := (sub - 0x6b) / 0x20 // i8x16, i16x8, i32x4, i64x2
	kind := (sub - 0x6b) % 0x20  // shl, shr_s, shr_u
	g.ld32(rcx, in.c)
	g.aluImm(xAnd, false, xr(rcx), int32(8<<shape-1))
	g.sse(0x66, false, xmm1, xr(rcx), 0x6e) // movd xmm1, ecx
	g.vld(xmm0, in.b)
	switch {
	case shape == 0 && kind == 0: // i8x16.shl: clear what would cross into the next byte, shift words
		g.aluImm(xAdd, false, xr(rcx), 8)
		g.sse(0x66, false, xmm3, xr(rcx), 0x6e)
		g.vones(xmm2)
		g.vop(0xd1, xmm2, xmm3) // psrlw
		g.vop(0x67, xmm2, xmm2) // packuswb
		g.vop(0xdb, xmm0, xmm2)
		g.vop(0xf1, xmm0, xmm1) // psllw
	case shape == 0: // i8x16.shr: each byte twice in a word, shifted by 8 more, packed
		g.aluImm(xAdd, false, xr(rcx), 8)
		g.sse(0x66, false, xmm1, xr(rcx), 0x6e)
		sh, pack := uint16(0xe1), uint16(0x63) // psraw, packsswb
		if kind == 2 {
			sh, pack = 0xd1, 0x67 // psrlw, packuswb
		}
		g.vmov(xmm2, xmm0)
		g.vop(0x68, xmm2, xmm2) // punpckhbw
		g.vop(0x60, xmm0, xmm0) // punpcklbw
		g.vop(sh, xmm0, xmm1)
		g.vop(sh, xmm2, xmm1)
		g.vop(pack, xmm0, xmm2)
	case shape == 3 && kind == 1: // i64x2.shr_s: ((x >> n) ^ m) - m, m the sign bit >> n
		g.vones(xmm2)
		g.vshift(0x73, 6, xmm2, 63)
		g.vop(0xd3, xmm0, xmm1)
		g.vop(0xd3, xmm2, xmm1)
		g.vop(0xef, xmm0, xmm2)
		g.vop(0xfb, xmm0, xmm2)
	default:
		ops := [3][3]uint16{{0xf1, 0xe1, 0xd1}, {0xf2, 0xe2, 0xd2}, {0xf3, 0, 0xd3}}
		g.vop(ops[shape-1][kind], xmm0, xmm1)
	}
	g.vst(in.a, xmm0)
}

// simdMinMax compiles min and max: minps (maxps) both ways round, ored
// (anded) for zeros of either sign, and a NaN for an operand that is one.
func (g *gen) simdMinMax(in *instr, double, max bool) {
	op := uint16(m0F | 0x5d)
	if max {
		op = m0F | 0x5f
	}
	if double {
		op &= 0xff // 66 0F
	}
	g.vld(xmm0, in.b)
	g.vld(xmm1, in.c)
	g.vmov(xmm2, xmm0)
	g.vop(op, xmm2, xmm1)
	g.vmov(xmm3, xmm1)
	g.vop(op, xmm3, xmm0)
	if max {
		g.vop(m0F|0x54, xmm2, xmm3) // andps
	} else {
		g.vop(m0F|0x56, xmm2, xmm3) // orps
	}
	g.vmov(xmm3, xmm0)
	g.vcmp(double, xmm3, xmm1, 3) // unordered
	g.vop(m0F|0x56, xmm2, xmm3)
	// the NaNs' payload clear
	if double {
		g.vshift(0x73, 2, xmm3, 13)
	} else {
		g.vshift(0x72, 2, xmm3, 10)
	}
	g.vop(m0F|0x55, xmm3, xmm2) // andnps
	g.vst(in.a, xmm3)
}

func (g *gen) simdConvert(in *instr, sub byte) bool {
	switch sub {
	case 0xf8: // i32x4.trunc_sat_f32x4_s: NaN to 0, positive overflow to the greatest
		g.vld(xmm0, in.b)
		g.vmov(xmm1, xmm0)
		g.vcmp(false, xmm1, xmm1, 0)
		g.vop(m0F|0x54, xmm0, xmm1)
		g.vop(0xef, xmm1, xmm0)
		g.vop(mF3|0x5b, xmm0, xmm0) // cvttps2dq
		g.vop(0xdb, xmm1, xmm0)
		g.vshift(0x72, 4, xmm1, 31)
		g.vop(0xef, xmm0, xmm1)
	case 0xf9: // i32x4.trunc_sat_f32x4_u: from 2^31 on, as the sum of 2^31 and the rest
		g.vld(xmm0, in.b)
		g.vzero(xmm1)
		g.vop(m0F|0x5f, xmm0, xmm1) // maxps: NaN and negatives to 0
		g.vones(xmm1)
		g.vshift(0x72, 2, xmm1, 1)
		g.vop(m0F|0x5b, xmm1, xmm1) // cvtdq2ps: 2^31
		g.vmov(xmm2, xmm0)
		g.vop(m0F|0x5c, xmm2, xmm1) // subps
		g.vcmp(false, xmm1, xmm2, 2)
		g.vop(mF3|0x5b, xmm2, xmm2)
		g.vop(0xef, xmm2, xmm1)
		g.vzero(xmm1)
		g.vop(m6638|0x3d, xmm2, xmm1) // pmaxsd
		g.vop(mF3|0x5b, xmm0, xmm0)
		g.vop(0xfe, xmm0, xmm2)
	case 0xfb: // f32x4.convert_i32x4_u: the high and the low 16 bits apart
		g.vld(xmm0, in.b)
		g.vmov(xmm1, xmm0)
		g.vshift(0x72, 6, xmm1, 16)
		g.vshift(0x72, 2, xmm1, 16)
		g.vop(0xfa, xmm0, xmm1)
		g.vop(m0F|0x5b, xmm1, xmm1)
		g.vshift(0x72, 2, xmm0, 1)
		g.vop(m0F|0x5b, xmm0, xmm0)
		g.vop(m0F|0x58, xmm0, xmm0)
		g.vop(m0F|0x58, xmm0, xmm1)
	case 0xfc: // i32x4.trunc_sat_f64x2_s_zero
		g.vld(xmm0, in.b)
		g.vmov(xmm1, xmm0)
		g.vcmp(true, xmm1, xmm1, 0)
		g.vconst(xmm2, 0x41dfffffffc00000, 0x41dfffffffc00000) // 2^31 - 1
		g.vop(m0F|0x54, xmm1, xmm2)
		g.vop(0x5d, xmm0, xmm1) // minpd
		g.vop(0xe6, xmm0, xmm0) // cvttpd2dq
	case 0xfd: // i32x4.trunc_sat_f64x2_u_zero: truncated, plus 2^52, the low halves
		g.vld(xmm0, in.b)
		g.vzero(xmm1)
		g.vop(0x5f, xmm0, xmm1)                                // maxpd
		g.vconst(xmm2, 0x41efffffffe00000, 0x41efffffffe00000) // 2^32 - 1
		g.vop(0x5d, xmm0, xmm2)
		g.ins(0x66, false, xmm0, xr(xmm0), false, 0x0f, 0x3a, 0x09) // roundpd
		g.raw(3 | 8)
		g.vconst(xmm2, 0x4330000000000000, 0x4330000000000000) // 2^52
		g.vop(0x58, xmm0, xmm2)
		g.sse(0, false, xmm0, xr(xmm1), 0xc6) // shufps
		g.raw(0x88)
	case 0xff: // f64x2.convert_low_i32x4_u: 2^52 + x, less 2^52
		g.vld(xmm0, in.b)
		g.vconst(xmm1, 0x4330000043300000, 0x4330000043300000)
		g.vop(m0F|0x14, xmm0, xmm1) // unpcklps
		g.vconst(xmm1, 0x4330000000000000, 0x4330000000000000)
		g.vop(0x5c, xmm0, xmm1) // subpd
	default:
		return false
	}
	g.vst(in.a, xmm0)
	return true
}

// simdCompiles says whether vector instruction sub is compiled (for tests).
func simdCompiles(sub byte) bool {
	g := &gen{fn: &funcCode{consts: make([]uint64, 2)}}
	return g.simd(&instr{op: opSIMD + uint16(sub)})
}
