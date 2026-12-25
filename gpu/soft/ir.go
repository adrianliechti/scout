package soft

import (
	"math"
	"slices"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Shaders run on many vertices or pixels at once, their lanes. A program
// (ir.go, lower.go) is a list of operations on scalars, each making one
// value for every lane; values that are the same for a whole draw are
// computed once, before it. Both sides of a branch run, or are jumped
// over when no lane takes them, and a select merges what they made.
//
// emit.go gives the values registers and exec.go runs them.

// val names a value: an index into the nodes.
type val int32

const none val = -1

type op uint8

const (
	opConst     op = iota // imm
	opUniform             // word imm of the uniforms
	opBlock               // the word at byte imm of block b (an index, not a value), plus the bytes a when it is a value
	opBlockHalf           // f16 load with the same addressing as opBlock
	opUniDyn              // word imm+a of the uniforms, a < b (an index)
	opInput               // input imm
	opPhi                 // a register that moves write
	opTexOut              // component imm of the texture operation a

	opFAdd
	opFSub
	opFMul
	opFDiv
	opFMad // a*b + c
	opFMsb // a*b - c
	opFNma // c - a*b
	opFNeg
	opFAbs
	opFMin
	opFMax
	opFFloor
	opFFract
	opFSqrt
	opFRsq
	opFExp2
	opFLog2
	opFPow
	opFSin
	opFCos
	opFAtan2
	opFunc // the function imm of functions, of one float
	opFLt
	opFLe
	opFEq
	opFNe
	opF2I
	opF2U
	opI2F
	opU2F

	opIAdd
	opISub
	opIMul
	opIDiv
	opIMod
	opUDiv
	opUMod
	opAnd
	opOr
	opXor
	opShl
	opShr
	opUShr
	opILt
	opILe
	opULt
	opULe
	opIEq
	opINe

	opSelect // a ? b : c
	opGather // list[a], a < len(list)
	opDFdx
	opDFdy
	opBitFunc
	opExtractU
	opExtractI
	opBitMask
	opFrexpMantissa
	opFrexpExponent
	opLdexp
	opQuantizeHalf
	opPackedDot
	opPackBytes
	opUnpackByte
	opPack   // shader.Pack2x16 of a and b, by functions' name imm
	opUnpack // component c (an index) of shader.Unpack2x16
	opTex    // tex, to the opTexOuts in list
	opCopy   // a, as a value of its own

	opAtomic // byte address a, value b, live lanes c, block and operation in imm

	// Control: these make no value.
	opStore      // byte address a, value b, live lanes c, block imm
	opStoreHalf  // f16 store
	opImageStore // list: x, y, z, rgba, live lanes; texture slot imm
	opBarrier
	opMove   // phi a = b, in lanes c (none: all)
	opJump   // to label imm
	opJumpNo // to label imm when no lane has a (or a is none for a whole draw)
	opJumpAll
	opJumpDead // to label imm when all lanes that count discarded
	opLabel
	opLoop    // the start of loop imm
	opLoopEnd // its end: phi b = a, and back to label imm when any lane has it
	opNop
)

type class uint8

const (
	constant class = iota
	uniform        // the same for a draw
	varying
)

type node struct {
	op      op
	class   class
	a, b, c val
	imm     uint32
	list    []val
	tex     *texOp
}

// texOp is a texture operation.
type texOp struct {
	slot      val // the program's sampler slot
	coord     [4]val
	n         int // coordinates (without the reference)
	ref       val // what to compare with, or none
	lod       val
	dx, dy    [3]val
	offset    [3]int
	component int
	how       shader.SampleHow
	dim       shader.Dim
	of        shader.Basic
	lanes     bool // slot differs between lanes
}

type nodeKey struct {
	op      op
	a, b, c val
	imm     uint32
}

// functions are those of one float that opFunc calls.
var functionNames = []string{"tan", "asin", "acos", "atan", "sinh", "cosh", "tanh", "asinh", "acosh", "atanh", "exp", "log", "trunc", "roundEven", "ceil", "sign"}

var functions = func() (f []func(float32) float32) {
	for _, n := range functionNames {
		f = append(f, shader.Float1(n))
	}
	return f
}()

var bitNames = []string{"countOneBits", "countLeadingZeros", "countTrailingZeros", "reverseBits", "firstLeadingBit", "firstTrailingBit"}
var byteNames = []string{"pack4xI8", "pack4xU8", "pack4xI8Clamp", "pack4xU8Clamp", "pack4x8unorm", "pack4x8snorm", "unpack4xI8", "unpack4xU8", "unpack4x8unorm", "unpack4x8snorm"}
var packNames = []string{"packSnorm2x16", "packUnorm2x16", "packHalf2x16", "unpackSnorm2x16", "unpackUnorm2x16", "unpackHalf2x16"}

// builder makes the nodes.
type builder struct {
	cost   int
	nodes  []node
	pre    []val // the draw's values, in order
	code   []val // the lanes' operations, in order
	known  []map[nodeKey]val
	labels int
	loops  int
}

type complexityLimit struct{}

// Small source programs can expand into much larger code when calls are
// inlined, loops unrolled and array accesses converted to scalar operations.
// Count work even when an expression folds to a previously seen value.
func (b *builder) spend(n int) {
	b.cost += n
	if b.cost > 1<<22 || len(b.nodes) >= 1<<18 {
		panic(complexityLimit{})
	}
}

func newBuilder() *builder {
	return &builder{known: []map[nodeKey]val{{}, {}}} // the first: constants and the draw's
}

func (b *builder) push() { b.known = append(b.known, map[nodeKey]val{}) }
func (b *builder) pop()  { b.known = b.known[:len(b.known)-1] }

func fbits(f float32) uint32   { return math.Float32bits(f) }
func funbits(u uint32) float32 { return math.Float32frombits(u) }

func (b *builder) imm(v uint32) val {
	return b.node(node{op: opConst, a: none, b: none, c: none, imm: v})
}
func (b *builder) f(v float32) val { return b.imm(fbits(v)) }

func (b *builder) isConst(v val) (uint32, bool) {
	if v < 0 || b.nodes[v].op != opConst {
		return 0, false
	}
	return b.nodes[v].imm, true
}

func (b *builder) classOf(v val) class {
	if v < 0 {
		return constant
	}
	return b.nodes[v].class
}

// node adds a node, or finds the same one made before.
func (b *builder) node(n node) val {
	b.spend(1 + len(n.list))
	k := nodeKey{n.op, n.a, n.b, n.c, n.imm}
	shared := n.op != opPhi && n.op != opCopy && n.op < opAtomic && n.tex == nil && n.list == nil
	if shared {
		for i := len(b.known) - 1; i >= 0; i-- {
			if v, ok := b.known[i][k]; ok {
				return v
			}
		}
	}
	v := val(len(b.nodes))
	b.nodes = append(b.nodes, n)
	switch {
	case n.class == uniform:
		b.pre = append(b.pre, v)
	case n.class == varying && n.op != opInput && n.op != opPhi && n.op != opTexOut:
		b.code = append(b.code, v)
	}
	if shared {
		at := len(b.known) - 1
		if n.class != varying || n.op == opInput {
			at = 0
		}
		b.known[at][k] = v
	}
	return v
}

func (b *builder) control(o op, x, y, z val, imm uint32) val {
	b.spend(1)
	v := val(len(b.nodes))
	b.nodes = append(b.nodes, node{op: o, class: varying, a: x, b: y, c: z, imm: imm})
	b.code = append(b.code, v)
	return v
}

func (b *builder) label() uint32 { b.labels++; return uint32(b.labels - 1) }

func (b *builder) phi() val {
	return b.node(node{op: opPhi, class: varying, a: none, b: none, c: none})
}

// do makes an operation of up to three values, simplified.
func (b *builder) do(o op, args ...val) val {
	x, y, z := args[0], none, none
	if len(args) > 1 {
		y = args[1]
	}
	if len(args) > 2 {
		z = args[2]
	}
	cx, okx := b.isConst(x)
	cy, oky := b.isConst(y)
	cz, okz := b.isConst(z)
	if okx && (oky || y == none) && (okz || z == none) {
		return b.imm(scalar(o, cx, cy, cz, 0))
	}
	switch o { // constants go right
	case opFAdd, opFMul, opFMin, opFMax, opFEq, opFNe, opIAdd, opIMul, opAnd, opOr, opXor, opIEq, opINe:
		if okx || !oky && x > y {
			x, y, cx, cy, okx, oky = y, x, cy, cx, oky, okx
		}
	}
	const one = 0x3f800000
	switch o {
	case opFAdd:
		if oky && cy<<1 == 0 {
			return x
		}
	case opFSub:
		switch {
		case oky && cy<<1 == 0:
			return x
		case okx && cx<<1 == 0:
			return b.do(opFNeg, y)
		case oky:
			return b.do(opFAdd, x, b.f(-funbits(cy)))
		case b.classOf(y) == uniform && b.classOf(x) == varying:
			return b.do(opFAdd, x, b.do(opFNeg, y))
		}
	case opFMul:
		if oky {
			switch cy {
			case one:
				return x
			case 0, 1 << 31:
				return b.imm(0)
			case one | 1<<31:
				return b.do(opFNeg, x)
			}
		}
	case opFDiv:
		if oky {
			if cy == one {
				return x
			}
			if m, _ := math.Frexp(float64(funbits(cy))); math.Abs(m) == 0.5 && !math.IsInf(float64(1/funbits(cy)), 0) {
				return b.do(opFMul, x, b.f(1/funbits(cy)))
			}
		}
		if okx && cx<<1 == 0 {
			return b.imm(0)
		}
	case opFNeg:
		if n := &b.nodes[x]; n.op == opFNeg {
			return n.a
		}
	case opFAbs:
		if n := &b.nodes[x]; n.op == opFNeg || n.op == opFAbs {
			return b.do(opFAbs, n.a)
		}
	case opFMin, opFMax:
		if x == y {
			return x
		}
	case opFPow:
		if oky {
			switch funbits(cy) {
			case 1:
				return x
			case 2:
				return b.do(opFMul, x, x)
			case 3:
				return b.do(opFMul, b.do(opFMul, x, x), x)
			case 4:
				q := b.do(opFMul, x, x)
				return b.do(opFMul, q, q)
			case 5:
				q := b.do(opFMul, x, x)
				return b.do(opFMul, b.do(opFMul, q, q), x)
			case 0.5:
				return b.do(opFSqrt, x)
			}
		}
	case opIAdd, opISub, opOr, opXor, opShl, opShr, opUShr:
		if oky && cy == 0 {
			return x
		}
		if o == opXor && oky && cy == 1 { // not
			n := &b.nodes[x]
			if n.op == opXor {
				if c, ok := b.isConst(n.b); ok && c == 1 {
					return n.a
				}
			}
			inverse := map[op]op{opILt: opILe, opILe: opILt, opULt: opULe, opULe: opULt, opIEq: opINe, opINe: opIEq, opFEq: opFNe, opFNe: opFEq}
			if i, ok := inverse[n.op]; ok {
				if i == opIEq || i == opINe || i == opFEq || i == opFNe {
					return b.do(i, n.a, n.b)
				}
				return b.do(i, n.b, n.a)
			}
		}
		if o == opOr && x == y {
			return x
		}
	case opAnd:
		if oky && cy == 0 {
			return b.imm(0)
		}
		if oky && cy == math.MaxUint32 || x == y {
			return x
		}
		if oky && cy == 1 && b.isBool(x) {
			return x
		}
	case opIMul:
		if oky {
			switch cy {
			case 0:
				return b.imm(0)
			case 1:
				return x
			}
		}
	case opINe:
		if oky && cy == 0 && b.isBool(x) {
			return x
		}
	case opIEq:
		if oky && cy == 0 && b.isBool(x) {
			return b.do(opXor, x, b.imm(1))
		}
		if oky && cy == 1 && b.isBool(x) {
			return x
		}
	case opSelect:
		if okx {
			if cx != 0 {
				return y
			}
			return z
		}
		if y == z {
			return y
		}
		bools := b.isBool(y) && b.isBool(z)
		if bools {
			switch {
			case oky && cy == 1:
				return b.do(opOr, x, z)
			case oky && cy == 0:
				return b.do(opAnd, b.do(opXor, x, b.imm(1)), z)
			case okz && cz == 0:
				return b.do(opAnd, x, y)
			case okz && cz == 1:
				return b.do(opOr, b.do(opXor, x, b.imm(1)), y)
			}
		}
		if n := &b.nodes[x]; n.op == opXor {
			if c, ok := b.isConst(n.b); ok && c == 1 {
				return b.do(opSelect, n.a, z, y)
			}
		}
	case opDFdx, opDFdy:
		if b.classOf(x) != varying {
			return b.imm(0)
		}
	}
	return b.node(node{op: o, class: max(b.classOf(x), b.classOf(y), b.classOf(z)), a: x, b: y, c: z})
}

// isBool reports whether a value is known to be 0 or 1.
func (b *builder) isBool(v val) bool {
	n := &b.nodes[v]
	switch n.op {
	case opConst:
		return n.imm <= 1
	case opFLt, opFLe, opFEq, opFNe, opILt, opILe, opULt, opULe, opIEq, opINe:
		return true
	case opAnd, opOr, opXor:
		return b.isBool(n.a) && b.isBool(n.b)
	case opSelect:
		return b.isBool(n.b) && b.isBool(n.c)
	case opInput:
		return n.imm == inFront
	case opPhi:
		return n.imm == 1 // (set for those that hold one)
	}
	return false
}

func (b *builder) not(v val) val { return b.do(opXor, v, b.imm(1)) }

func (b *builder) fn(name string, x val) val {
	return b.immOp(opFunc, x, none, uint32(slices.Index(functionNames, name)))
}

// immOp makes an operation with a number that isn't a value.
func (b *builder) immOp(o op, x, y val, imm uint32) val {
	cx, okx := b.isConst(x)
	cy, oky := b.isConst(y)
	if okx && (oky || y == none) && o != opUniDyn && o != opBlock && o != opBlockHalf {
		return b.imm(scalar(o, cx, cy, 0, imm))
	}
	return b.node(node{op: o, class: max(b.classOf(x), b.classOf(y), uniform), a: x, b: y, c: none, imm: imm})
}

// gather picks one of a list's values by an index.
func (b *builder) gather(i val, list []val) val {
	same := true
	cl := b.classOf(i)
	for _, v := range list {
		same = same && v == list[0]
		cl = max(cl, b.classOf(v))
	}
	if same {
		return list[0]
	}
	if c, ok := b.isConst(i); ok {
		return list[min(int(c), len(list)-1)]
	}
	if len(list) == 2 {
		return b.do(opSelect, i, list[1], list[0])
	}
	return b.node(node{op: opGather, class: max(cl, uniform), a: i, b: none, c: none, list: list})
}

func b2u(x bool) uint32 {
	if x {
		return 1
	}
	return 0
}

func floor32(x float32) float32 { return float32(math.Floor(float64(x))) }
func sqrt32(x float32) float32  { return float32(math.Sqrt(float64(x))) }

// scalar computes an operation of single values.
func scalar(o op, a, b, c, imm uint32) uint32 {
	x, y := funbits(a), funbits(b)
	switch o {
	case opFAdd:
		return fbits(x + y)
	case opFSub:
		return fbits(x - y)
	case opFMul:
		return fbits(x * y)
	case opFDiv:
		return fbits(x / y)
	case opFMad:
		return fbits(float32(x*y) + funbits(c))
	case opFMsb:
		return fbits(float32(x*y) - funbits(c))
	case opFNma:
		return fbits(funbits(c) - float32(x*y))
	case opFNeg:
		return a ^ 1<<31
	case opFAbs:
		return a &^ (1 << 31)
	case opFMin:
		if y < x {
			return b
		}
		return a
	case opFMax:
		if y > x {
			return b
		}
		return a
	case opFFloor:
		return fbits(floor32(x))
	case opFFract:
		return fbits(x - floor32(x))
	case opFSqrt:
		return fbits(sqrt32(x))
	case opFRsq:
		return fbits(1 / sqrt32(x))
	case opFExp2:
		return fbits(exp2(x))
	case opFLog2:
		return fbits(log2(x))
	case opFPow:
		return fbits(pow(x, y))
	case opFSin:
		return fbits(sin(x))
	case opFCos:
		return fbits(cos(x))
	case opFAtan2:
		return fbits(float32(math.Atan2(float64(x), float64(y))))
	case opFunc:
		return fbits(functions[imm](x))
	case opFLt:
		return b2u(x < y)
	case opFLe:
		return b2u(x <= y)
	case opFEq:
		return b2u(x == y)
	case opFNe:
		return b2u(x != y)
	case opF2I:
		return uint32(shader.FloatToInt(x))
	case opF2U:
		return shader.FloatToUint(x)
	case opI2F:
		return fbits(float32(int32(a)))
	case opU2F:
		return fbits(float32(a))
	case opIAdd:
		return a + b
	case opISub:
		return a - b
	case opIMul:
		return a * b
	case opIDiv:
		return uint32(shader.DivInt(int32(a), int32(b)))
	case opIMod:
		return uint32(shader.ModInt(int32(a), int32(b)))
	case opUDiv:
		if b == 0 {
			return math.MaxUint32
		}
		return a / b
	case opUMod:
		if b == 0 {
			return a
		}
		return a % b
	case opAnd:
		return a & b
	case opOr:
		return a | b
	case opXor:
		return a ^ b
	case opShl:
		return a << (b & 31)
	case opShr:
		return uint32(int32(a) >> (b & 31))
	case opUShr:
		return a >> (b & 31)
	case opILt:
		return b2u(int32(a) < int32(b))
	case opILe:
		return b2u(int32(a) <= int32(b))
	case opULt:
		return b2u(a < b)
	case opULe:
		return b2u(a <= b)
	case opIEq:
		return b2u(a == b)
	case opINe:
		return b2u(a != b)
	case opSelect:
		if a != 0 {
			return b
		}
		return c
	case opExtractU, opExtractI:
		return shader.ExtractBits(a, b, c, o == opExtractI)
	case opBitMask:
		return shader.BitMask(a, b)
	case opFrexpMantissa, opFrexpExponent:
		m, e := math.Frexp(float64(x))
		if o == opFrexpExponent {
			return uint32(e)
		}
		return fbits(float32(m))
	case opLdexp:
		return fbits(float32(math.Ldexp(float64(x), int(int32(b)))))
	case opQuantizeHalf:
		return fbits(shader.FloatFromHalf(shader.HalfFromFloat(x)))
	case opBitFunc:
		return shader.BitOperation(bitNames[imm&15], a, imm&16 != 0)
	case opPackedDot:
		return shader.DotPacked(a, b, imm != 0)
	case opPackBytes:
		name := byteNames[imm]
		return shader.PackByte(name, a) | shader.PackByte(name, b)<<8
	case opUnpackByte:
		return shader.UnpackByte(byteNames[imm&15], a, int(imm>>4))
	case opPack:
		return shader.Pack2x16(packNames[imm], x, y)
	case opUnpack:
		p, q := shader.Unpack2x16(packNames[imm&15], a)
		if imm>>4 == 1 {
			return fbits(q)
		}
		return fbits(p)
	}
	return 0
}
