package wasm

import "encoding/binary"

// The vector instructions (prefix 0xfd), by the shape of their operands.
const (
	sNone = iota
	sLoad
	sStore
	sConst
	sShuffle
	sSplat
	sExtract
	sReplace
	sUnary
	sBinary
	sTernary
	sTest
	sShift
	sLoadLane
	sStoreLane
)

type simdShape struct {
	kind  uint8
	t     ValType // splat, extract, replace: the scalar's type
	align uint32  // loads and stores: the natural alignment
	lanes uint8   // extract, replace, load_lane, store_lane
}

var simdShapes [0x100]simdShape

func init() {
	s := &simdShapes
	set := func(from, to int, sh simdShape) {
		for i := from; i <= to; i++ {
			s[i] = sh
		}
	}
	s[0x00] = simdShape{kind: sLoad, align: 4}
	set(0x01, 0x06, simdShape{kind: sLoad, align: 3})
	s[0x07] = simdShape{kind: sLoad, align: 0}
	s[0x08] = simdShape{kind: sLoad, align: 1}
	s[0x09] = simdShape{kind: sLoad, align: 2}
	s[0x0a] = simdShape{kind: sLoad, align: 3}
	s[0x0b] = simdShape{kind: sStore, align: 4}
	s[0x0c] = simdShape{kind: sConst}
	s[0x0d] = simdShape{kind: sShuffle}
	s[0x0e] = simdShape{kind: sBinary}
	for i, t := range []ValType{I32, I32, I32, I64, F32, F64} {
		s[0x0f+i] = simdShape{kind: sSplat, t: t}
	}
	lane := func(op int, kind uint8, t ValType, n uint8) { s[op] = simdShape{kind: kind, t: t, lanes: n} }
	lane(0x15, sExtract, I32, 16)
	lane(0x16, sExtract, I32, 16)
	lane(0x17, sReplace, I32, 16)
	lane(0x18, sExtract, I32, 8)
	lane(0x19, sExtract, I32, 8)
	lane(0x1a, sReplace, I32, 8)
	lane(0x1b, sExtract, I32, 4)
	lane(0x1c, sReplace, I32, 4)
	lane(0x1d, sExtract, I64, 2)
	lane(0x1e, sReplace, I64, 2)
	lane(0x1f, sExtract, F32, 4)
	lane(0x20, sReplace, F32, 4)
	lane(0x21, sExtract, F64, 2)
	lane(0x22, sReplace, F64, 2)
	bin := simdShape{kind: sBinary}
	un := simdShape{kind: sUnary}
	test := simdShape{kind: sTest}
	shift := simdShape{kind: sShift}
	set(0x23, 0x4c, bin)
	s[0x4d] = un
	set(0x4e, 0x51, bin)
	s[0x52] = simdShape{kind: sTernary}
	s[0x53] = test
	for i := 0; i < 4; i++ {
		s[0x54+i] = simdShape{kind: sLoadLane, align: uint32(i), lanes: uint8(16 >> i)}
		s[0x58+i] = simdShape{kind: sStoreLane, align: uint32(i), lanes: uint8(16 >> i)}
	}
	s[0x5c] = simdShape{kind: sLoad, align: 2}
	s[0x5d] = simdShape{kind: sLoad, align: 3}
	set(0x5e, 0x5f, un)
	// i8x16
	set(0x60, 0x62, un)
	set(0x63, 0x64, test)
	set(0x65, 0x66, bin)
	set(0x67, 0x6a, un)
	set(0x6b, 0x6d, shift)
	set(0x6e, 0x73, bin)
	set(0x74, 0x75, un)
	set(0x76, 0x79, bin)
	s[0x7a] = un
	s[0x7b] = bin
	set(0x7c, 0x7f, un)
	// i16x8
	set(0x80, 0x81, un)
	s[0x82] = bin
	set(0x83, 0x84, test)
	set(0x85, 0x86, bin)
	set(0x87, 0x8a, un)
	set(0x8b, 0x8d, shift)
	set(0x8e, 0x93, bin)
	s[0x94] = un
	set(0x95, 0x99, bin)
	set(0x9b, 0x9f, bin)
	// i32x4
	set(0xa0, 0xa1, un)
	set(0xa3, 0xa4, test)
	set(0xa7, 0xaa, un)
	set(0xab, 0xad, shift)
	s[0xae] = bin
	s[0xb1] = bin
	set(0xb5, 0xba, bin)
	set(0xbc, 0xbf, bin)
	// i64x2
	set(0xc0, 0xc1, un)
	set(0xc3, 0xc4, test)
	set(0xc7, 0xca, un)
	set(0xcb, 0xcd, shift)
	s[0xce] = bin
	s[0xd1] = bin
	set(0xd5, 0xdf, bin)
	// f32x4, f64x2
	set(0xe0, 0xe1, un)
	s[0xe3] = un
	set(0xe4, 0xeb, bin)
	set(0xec, 0xed, un)
	s[0xef] = un
	set(0xf0, 0xf7, bin)
	// conversions
	set(0xf8, 0xff, un)
}

func (c *compiler) laneIdx(n uint8) uint64 {
	l := c.d.byte()
	if l >= n && c.err == nil && c.d.err == nil {
		c.fail("invalid lane index %d", l)
	}
	return uint64(l)
}

func (c *compiler) simd(sub uint32) {
	if sub >= uint32(len(simdShapes)) || simdShapes[sub].kind == sNone {
		c.fail("invalid opcode 0xfd %d", sub)
		return
	}
	sh := simdShapes[sub]
	op := opSIMD + uint16(sub)
	switch sh.kind {
	case sLoad:
		off := c.memarg(sh.align, false)
		c.load(op, V128, off)
	case sStore:
		off := c.memarg(sh.align, false)
		v := c.pop(V128)
		sx, off := c.address(off)
		c.emit(instr{op: op, b: sx, c: c.use(v), imm: off})
	case sConst:
		if b := c.d.bytes(16); b != nil {
			c.pushOp(opnd{t: V128, k: kConst, c: binary.LittleEndian.Uint64(b), c2: binary.LittleEndian.Uint64(b[8:])})
		}
	case sShuffle:
		b := c.d.bytes(16)
		if b == nil {
			return
		}
		for _, l := range b {
			if l >= 32 {
				c.fail("invalid lane index %d", l)
				return
			}
		}
		y := c.pop(V128)
		x := c.pop(V128)
		sx, sy := c.use(x), c.use(y)
		i := len(c.fn.consts)
		c.fn.consts = append(c.fn.consts, binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:]))
		r := c.push(V128)
		c.emitProd(instr{op: op, a: r.home, b: sx, c: sy, imm: uint64(i)})
	case sSplat:
		c.unary(op, sh.t, V128)
	case sExtract:
		l := c.laneIdx(sh.lanes)
		c.unaryImm(op, V128, sh.t, l)
	case sReplace:
		l := c.laneIdx(sh.lanes)
		y := c.pop(sh.t)
		x := c.pop(V128)
		sx, sy := c.use(x), c.use(y)
		r := c.push(V128)
		c.emitProd(instr{op: op, a: r.home, b: sx, c: sy, imm: l})
	case sUnary:
		c.unary(op, V128, V128)
	case sTest:
		c.unary(op, V128, I32)
	case sBinary, sShift:
		in2 := V128
		if sh.kind == sShift {
			in2 = I32
		}
		y := c.pop(in2)
		x := c.pop(V128)
		sx, sy := c.use(x), c.use(y)
		r := c.push(V128)
		c.emitProd(instr{op: op, a: r.home, b: sx, c: sy})
	case sTernary:
		z := c.pop(V128)
		y := c.pop(V128)
		x := c.pop(V128)
		sx, sy, sz := c.use(x), c.use(y), c.use(z)
		r := c.push(V128)
		c.emitProd(instr{op: op, a: r.home, b: sx, c: sy, imm: uint64(sz)})
	case sLoadLane:
		off := c.memarg(sh.align, false)
		l := c.laneIdx(sh.lanes)
		v := c.pop(V128)
		x := c.pop(I32)
		sx, sv := c.use(x), c.use(v)
		r := c.push(V128)
		c.emitProd(instr{op: op, a: r.home, b: sx, c: sv, imm: off | l<<32})
	case sStoreLane:
		off := c.memarg(sh.align, false)
		l := c.laneIdx(sh.lanes)
		v := c.pop(V128)
		x := c.pop(I32)
		sx := c.use(x)
		c.emit(instr{op: op, b: sx, c: c.use(v), imm: off | l<<32})
	}
}
