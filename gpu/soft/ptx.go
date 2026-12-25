//go:build cuda

package soft

import (
	"fmt"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// ComputePTX translates a buffer-only compute program to PTX. Use the
// same scalar operations, loop-carried values and write masks as the
// software driver, before its vector register allocation. Each CUDA
// thread runs one lane. Unsupported operations fail pipeline creation.
//
// The one kernel argument is an array of (address, size) pairs of uint64s
// in block order (including placeholders for workgroup blocks), followed
// by the program's uint32 uniforms. No shader identifiers reach the JIT.
func ComputePTX(p *shader.Program) (source string, err error) {
	if p == nil || p.Compute == nil || len(p.Samplers) != 0 {
		return "", fmt.Errorf("cuda: expected a buffer compute program")
	}
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(complexityLimit); !ok {
				panic(x)
			}
			source, err = "", fmt.Errorf("cuda: shader is too complex")
		}
	}()
	b, _, fail := lowerShader(p, p.Compute)
	if fail != "" {
		return "", fmt.Errorf("cuda: %s", fail)
	}
	s := p.Compute
	e := ptxEmitter{blocks: s.Blocks}
	params := 16*len(s.Blocks) + 4*p.Words
	if params > 4096 || len(b.nodes) > 1<<15 {
		return "", fmt.Errorf("cuda: program exceeds kernel limits")
	}
	size := s.WorkgroupSize
	e.line(".version 7.0\n.target sm_70\n.address_size 64")
	e.line(".visible .entry scout(.param .align 8 .b8 args[%d])", max(8, (params+7)&^7))
	e.line(".reqntid %d,%d,%d\n{", size[0], size[1], size[2])
	e.line(".reg .b32 v<%d>, tmp, ix, n, loops, tx, ty, tz, bx, by, bz, lane;", max(1, len(b.nodes)))
	e.line(".reg .b64 ptr, scale, base<%d>;", max(1, len(s.Blocks)))
	e.line(".reg .b32 bytes<%d>;", max(1, len(s.Blocks)))
	e.line(".reg .b16 h, hi;")
	e.line(".reg .pred ok;")
	for i, b := range s.Blocks {
		if b.Shared {
			e.line(".shared .align 16 .b8 shared%d[%d];", i, (b.Size+3)&^3)
		}
	}
	for _, axis := range "xyz" {
		e.line("mov.u32 t%c, %%tid.%c;", axis, axis)
		e.line("mov.u32 b%c, %%ctaid.%c;", axis, axis)
	}
	e.line("mov.u32 loops, 0;")
	e.line("mad.lo.u32 lane, tz, %d, ty;", size[1])
	e.line("mad.lo.u32 lane, lane, %d, tx;", size[0])
	shared := false
	for i, b := range s.Blocks {
		if !b.Shared {
			e.line("ld.param.u64 base%d, [args+%d];", i, 16*i)
			e.line("ld.param.u32 bytes%d, [args+%d];", i, 16*i+8)
			continue
		}
		shared = true
		e.line("mov.u64 base%d, shared%d;", i, i)
		e.line("mov.u32 bytes%d, %d;", i, b.Size)
		e.line("shl.b32 ix, lane, 2;")
		e.line("zero%d:", i)
		e.line("setp.ge.u32 ok, ix, bytes%d;", i)
		e.line("@ok bra ready%d;", i)
		e.line("cvt.u64.u32 ptr, ix;")
		e.line("add.u64 ptr, base%d, ptr;", i)
		e.line("st.shared.u32 [ptr], 0;")
		e.line("add.u32 ix, ix, %d;", 4*size[0]*size[1]*size[2])
		e.line("bra zero%d;", i)
		e.line("ready%d:", i)
	}
	if shared {
		e.line("bar.sync 0;")
	}
	for i, v := range b.nodes {
		switch v.op {
		case opConst:
			e.line("mov.b32 v%d, 0x%08x;", i, v.imm)
		case opInput:
			switch k := v.imm; {
			case k >= inGlobalX && k <= inGlobalZ:
				j := k - inGlobalX
				e.line("mad.lo.u32 v%d, b%c, %d, t%c;", i, "xyz"[j], size[j], "xyz"[j])
			case k >= inLocalX && k <= inLocalZ:
				e.line("mov.u32 v%d, t%c;", i, "xyz"[k-inLocalX])
			case k >= inWorkX && k <= inWorkZ:
				e.line("mov.u32 v%d, b%c;", i, "xyz"[k-inWorkX])
			case k >= inNumX && k <= inNumZ:
				e.line("mov.u32 v%d, %%nctaid.%c;", i, "xyz"[k-inNumX])
			case k == inLocalIndex:
				e.line("mov.u32 v%d, lane;", i)
			default:
				return "", fmt.Errorf("cuda: unsupported compute input")
			}
		}
	}
	for _, list := range [][]val{b.pre, b.code} {
		for _, i := range list {
			if err := e.instruction(i, b.nodes[i]); err != nil {
				return "", err
			}
		}
	}
	e.line("ret;\n}")
	return e.String(), nil
}

type ptxEmitter struct {
	strings.Builder
	blocks []*shader.Block
}

func (e *ptxEmitter) line(format string, args ...any) {
	fmt.Fprintf(&e.Builder, format, args...)
	e.WriteByte('\n')
	if e.Len() > 8<<20 {
		panic(complexityLimit{})
	}
}

var ptxBinary = map[op]string{
	opIAdd: "add.u32", opISub: "sub.u32", opIMul: "mul.lo.u32",
	opIDiv: "div.s32", opIMod: "rem.s32", opUDiv: "div.u32", opUMod: "rem.u32",
	opAnd: "and.b32", opOr: "or.b32", opXor: "xor.b32",
	opFAdd: "add.rn.f32", opFSub: "sub.rn.f32", opFMul: "mul.rn.f32", opFDiv: "div.rn.f32",
	opFMin: "min.f32", opFMax: "max.f32",
}
var ptxUnary = map[op]string{
	opFNeg: "neg.f32", opFAbs: "abs.f32", opFFloor: "cvt.rmi.f32.f32",
	opFSqrt: "sqrt.rn.f32", opFRsq: "rsqrt.approx.f32", opFExp2: "ex2.approx.f32", opFLog2: "lg2.approx.f32",
	opFSin: "sin.approx.f32", opFCos: "cos.approx.f32", opI2F: "cvt.rn.f32.s32", opU2F: "cvt.rn.f32.u32",
	opF2I: "cvt.rzi.s32.f32", opF2U: "cvt.rzi.u32.f32", opCopy: "mov.b32",
}
var ptxCompare = map[op]string{
	opILt: "lt.s32", opILe: "le.s32", opULt: "lt.u32", opULe: "le.u32", opIEq: "eq.u32", opINe: "ne.u32",
	opFLt: "lt.f32", opFLe: "le.f32", opFEq: "eq.f32", opFNe: "neu.f32",
}

func (e *ptxEmitter) instruction(i val, v node) error {
	a, b, c := v.a, v.b, v.c
	if op := ptxBinary[v.op]; op != "" {
		e.line("%s v%d, v%d, v%d;", op, i, a, b)
		return nil
	}
	if op := ptxUnary[v.op]; op != "" {
		e.line("%s v%d, v%d;", op, i, a)
		return nil
	}
	if cmp := ptxCompare[v.op]; cmp != "" {
		e.line("setp.%s ok, v%d, v%d;", cmp, a, b)
		e.line("selp.b32 v%d, 1, 0, ok;", i)
		return nil
	}
	switch v.op {
	case opNop, opPhi, opConst, opInput:
	case opUniform:
		e.line("ld.param.u32 v%d, [args+%d];", i, 16*len(e.blocks)+4*int(v.imm))
	case opBlock, opBlockHalf, opStore, opStoreHalf, opAtomic:
		e.memory(i, v)
	case opBarrier:
		e.line("bar.sync 0;")
	case opLoop, opLabel:
		e.line("L%d:", v.imm)
	case opLoopEnd:
		e.line("mov.b32 v%d, v%d;", b, a)
		e.line("add.u32 loops, loops, 1;")
		e.line("setp.lt.u32 ok, loops, %d;", maxLoops)
		e.line("setp.ne.and.b32 ok, v%d, 0, ok;", a)
		e.line("@ok bra L%d;", v.imm)
	case opJump:
		e.line("bra L%d;", v.imm)
	case opJumpNo, opJumpAll, opJumpDead:
		cmp := "ne"
		if v.op == opJumpNo {
			cmp = "eq"
		}
		e.line("setp.%s.b32 ok, v%d, 0;", cmp, a)
		e.line("@ok bra L%d;", v.imm)
	case opMove:
		if c == none {
			e.line("mov.b32 v%d, v%d;", a, b)
		} else {
			e.line("setp.ne.b32 ok, v%d, 0;", c)
			e.line("@ok mov.b32 v%d, v%d;", a, b)
		}
	case opSelect:
		e.line("setp.ne.b32 ok, v%d, 0;", a)
		e.line("selp.b32 v%d, v%d, v%d, ok;", i, b, c)
	case opGather:
		e.line("mov.b32 v%d, v%d;", i, v.list[len(v.list)-1])
		for j, k := range v.list[:len(v.list)-1] {
			e.line("setp.eq.u32 ok, v%d, %d;", a, j)
			e.line("@ok mov.b32 v%d, v%d;", i, k)
		}
	case opBitMask, opExtractI, opExtractU:
		// PTX only reads the low byte of bit-field operands. Clip to
		// the WGSL range before passing either one to bfi or bfe.
		offset, count := b, c
		if v.op == opBitMask {
			offset, count = a, b
		}
		e.line("min.u32 ix, v%d, 32;", offset)
		e.line("sub.u32 n, 32, ix;")
		e.line("min.u32 n, v%d, n;", count)
		switch v.op {
		case opBitMask:
			e.line("bfi.b32 v%d, 0xffffffff, 0, ix, n;", i)
		case opExtractI:
			e.line("bfe.s32 v%d, v%d, ix, n;", i, a)
		case opExtractU:
			e.line("bfe.u32 v%d, v%d, ix, n;", i, a)
		}
	case opBitFunc:
		switch bitNames[v.imm&15] {
		case "countOneBits":
			e.line("popc.b32 v%d, v%d;", i, a)
		case "countLeadingZeros":
			e.line("clz.b32 v%d, v%d;", i, a)
		case "countTrailingZeros", "firstTrailingBit":
			e.line("brev.b32 tmp, v%d;", a)
			e.line("clz.b32 v%d, tmp;", i)
			if bitNames[v.imm&15] == "firstTrailingBit" {
				e.line("setp.eq.u32 ok, v%d, 0;", a)
				e.line("@ok mov.b32 v%d, 0xffffffff;", i)
			}
		case "reverseBits":
			e.line("brev.b32 v%d, v%d;", i, a)
		case "firstLeadingBit":
			kind := "u32"
			if v.imm&16 != 0 {
				kind = "s32"
			}
			e.line("bfind.%s v%d, v%d;", kind, i, a)
		}
	case opShl, opShr, opUShr:
		e.line("and.b32 tmp, v%d, 31;", b)
		name := map[op]string{opShl: "shl.b32", opShr: "shr.s32", opUShr: "shr.u32"}[v.op]
		e.line("%s v%d, v%d, tmp;", name, i, a)
	case opFMad, opFMsb, opFNma:
		x, y := fmt.Sprintf("v%d", a), fmt.Sprintf("v%d", c)
		if v.op == opFMsb {
			e.line("neg.f32 tmp, %s;", y)
			y = "tmp"
		}
		if v.op == opFNma {
			e.line("neg.f32 tmp, %s;", x)
			x = "tmp"
		}
		e.line("fma.rn.f32 v%d, %s, v%d, %s;", i, x, b, y)
	case opFFract:
		e.line("cvt.rmi.f32.f32 tmp, v%d;", a)
		e.line("sub.rn.f32 v%d, v%d, tmp;", i, a)
	case opFPow:
		e.line("lg2.approx.f32 tmp, v%d;", a)
		e.line("mul.rn.f32 tmp, tmp, v%d;", b)
		e.line("ex2.approx.f32 v%d, tmp;", i)
	case opFunc:
		switch name := functionNames[v.imm]; name {
		case "roundEven", "trunc", "ceil":
			mode := map[string]string{"roundEven": "rni", "trunc": "rzi", "ceil": "rpi"}[name]
			e.line("cvt.%s.f32.f32 v%d, v%d;", mode, i, a)
		case "exp":
			e.line("mul.rn.f32 tmp, v%d, 0f3fb8aa3b;", a)
			e.line("ex2.approx.f32 v%d, tmp;", i)
		case "log":
			e.line("lg2.approx.f32 tmp, v%d;", a)
			e.line("mul.rn.f32 v%d, tmp, 0f3f317218;", i)
		default:
			return fmt.Errorf("cuda: unsupported function %s", name)
		}
	case opPackedDot:
		kind := "u32"
		if v.imm != 0 {
			kind = "s32"
		}
		e.line("dp4a.%s.%s v%d, v%d, v%d, 0;", kind, kind, i, a, b)
	case opPackBytes:
		for j, src := range []val{a, b} {
			dst := []string{"tmp", "ix"}[j]
			switch name := byteNames[v.imm]; name {
			case "pack4xI8", "pack4xU8":
				e.line("and.b32 %s, v%d, 255;", dst, src)
			case "pack4xI8Clamp":
				e.line("max.s32 %s, v%d, -128;", dst, src)
				e.line("min.s32 %s, %s, 127;", dst, dst)
				e.line("and.b32 %s, %s, 255;", dst, dst)
			case "pack4xU8Clamp":
				e.line("min.u32 %s, v%d, 255;", dst, src)
			case "pack4x8unorm", "pack4x8snorm":
				low, scale := "0f00000000", "0f437f0000" // 0, 255
				if name == "pack4x8snorm" {
					low, scale = "0fbf800000", "0f42fe0000" // -1, 127
				}
				e.line("max.f32 %s, v%d, %s;", dst, src, low)
				e.line("min.f32 %s, %s, 0f3f800000;", dst, dst)
				e.line("mul.rn.f32 %s, %s, %s;", dst, dst, scale)
				e.line("add.rn.f32 %s, %s, 0f3f000000;", dst, dst)
				e.line("cvt.rmi.s32.f32 %s, %s;", dst, dst)
				e.line("and.b32 %s, %s, 255;", dst, dst)
			default:
				return fmt.Errorf("cuda: unsupported function %s", name)
			}
		}
		e.line("shl.b32 ix, ix, 8;")
		e.line("or.b32 v%d, tmp, ix;", i)
	case opUnpackByte:
		switch name := byteNames[v.imm&15]; name {
		case "unpack4xI8":
			e.line("bfe.s32 v%d, v%d, %d, 8;", i, a, (v.imm>>4)*8)
		case "unpack4xU8":
			e.line("bfe.u32 v%d, v%d, %d, 8;", i, a, (v.imm>>4)*8)
		case "unpack4x8unorm":
			e.line("bfe.u32 tmp, v%d, %d, 8;", a, (v.imm>>4)*8)
			e.line("cvt.rn.f32.u32 tmp, tmp;")
			e.line("div.rn.f32 v%d, tmp, 0f437f0000;", i)
		case "unpack4x8snorm":
			e.line("bfe.s32 tmp, v%d, %d, 8;", a, (v.imm>>4)*8)
			e.line("max.s32 tmp, tmp, -127;")
			e.line("cvt.rn.f32.s32 tmp, tmp;")
			e.line("div.rn.f32 v%d, tmp, 0f42fe0000;", i)
		default:
			return fmt.Errorf("cuda: unsupported function %s", name)
		}
	case opQuantizeHalf:
		e.line("cvt.rn.f16.f32 h, v%d;", a)
		e.line("cvt.f32.f16 v%d, h;", i)
	case opFrexpMantissa, opFrexpExponent:
		// All finite nonzero f32 values including subnormals are
		// normal in f64. Extract its exponent and set it to -1.
		e.line("cvt.f64.f32 ptr, v%d;", a)
		e.line("and.b32 tmp, v%d, 0x7fffffff;", a)
		e.line("setp.eq.u32 ok, tmp, 0;")
		e.line("setp.ge.or.u32 ok, tmp, 0x7f800000, ok;")
		if v.op == opFrexpExponent {
			e.line("bfe.u64 ptr, ptr, 52, 11;")
			e.line("cvt.u32.u64 tmp, ptr;")
			e.line("sub.u32 tmp, tmp, 1022;")
			e.line("selp.u32 v%d, 0, tmp, ok;", i)
		} else {
			e.line("@!ok bfi.b64 ptr, 1022, ptr, 52, 11;")
			e.line("cvt.rn.f32.f64 v%d, ptr;", i)
		}
	case opLdexp:
		e.line("max.s32 tmp, v%d, -512;", b)
		e.line("min.s32 tmp, tmp, 512;")
		e.line("add.s32 tmp, tmp, 1023;")
		e.line("cvt.u64.u32 scale, tmp;")
		e.line("shl.b64 scale, scale, 52;")
		e.line("cvt.f64.f32 ptr, v%d;", a)
		e.line("mul.rn.f64 ptr, ptr, scale;")
		e.line("cvt.rn.f32.f64 v%d, ptr;", i)
	case opUnpack:
		if packNames[v.imm&15] != "unpackHalf2x16" {
			return fmt.Errorf("cuda: unsupported unpack format")
		}
		e.line("mov.b32 {h, hi}, v%d;", a)
		e.line("cvt.f32.f16 v%d, %s;", i, []string{"h", "hi"}[v.imm>>4])
	case opPack:
		if packNames[v.imm] != "packHalf2x16" {
			return fmt.Errorf("cuda: unsupported pack format")
		}
		e.line("cvt.rn.f16.f32 h, v%d;", a)
		e.line("cvt.rn.f16.f32 hi, v%d;", b)
		e.line("mov.b32 v%d, {h, hi};", i)
	default:
		return fmt.Errorf("cuda: unsupported shader operation %d", v.op)
	}
	return nil
}

// Validate the complete scalar against its binding, including when a
// subrange ends in a partial aggregate. A predicated-off instruction
// cannot touch memory. Every out-of-range read yields zero.
func (e *ptxEmitter) memory(i val, v node) {
	load := v.op == opBlock || v.op == opBlockHalf
	half := v.op == opBlockHalf || v.op == opStoreHalf
	width := 4
	if half {
		width = 2
	}
	block, offset := int(v.imm), 0
	if load {
		block, offset = int(v.b), int(v.imm)
	}
	if v.op == opAtomic {
		block >>= 8
	}
	space := "global"
	if e.blocks[block].Shared {
		space = "shared"
	}
	e.line("setp.ge.u32 ok, bytes%d, %d;", block, offset+width)
	if v.a == none {
		e.line("mov.u32 ix, %d;", offset)
	} else {
		e.line("sub.u32 n, bytes%d, %d;", block, offset+width)
		e.line("setp.le.and.u32 ok, v%d, n, ok;", v.a)
		e.line("add.u32 ix, v%d, %d;", v.a, offset)
	}
	e.line("and.b32 tmp, ix, %d;", width-1)
	e.line("setp.eq.and.b32 ok, tmp, 0, ok;")
	e.line("cvt.u64.u32 ptr, ix;")
	e.line("add.u64 ptr, base%d, ptr;", block)
	if load {
		e.line("mov.b32 v%d, 0;", i)
		if half {
			e.line("@ok ld.%s.u16 h, [ptr];", space)
			e.line("@ok cvt.f32.f16 v%d, h;", i)
		} else {
			e.line("@ok ld.%s.u32 v%d, [ptr];", space, i)
		}
		return
	}
	e.line("setp.ne.and.b32 ok, v%d, 0, ok;", v.c)
	if v.op == opAtomic {
		op := v.imm & 255
		e.line("mov.b32 v%d, 0;", i)
		switch op {
		case atomicLoad:
			e.line("@ok atom.%s.add.u32 v%d, [ptr], 0;", space, i)
		case atomicSub:
			e.line("neg.s32 tmp, v%d;", v.b)
			e.line("@ok atom.%s.add.u32 v%d, [ptr], tmp;", space, i)
		case atomicCompareExchange:
			e.line("@ok atom.%s.cas.b32 v%d, [ptr], v%d, v%d;", space, i, v.b, v.list[0])
		default:
			name := map[uint32]string{atomicStore: "exch.b32", atomicAdd: "add.u32", atomicOr: "or.b32", atomicAnd: "and.b32", atomicXor: "xor.b32", atomicMin: "min.u32", atomicMax: "max.u32", atomicMinSigned: "min.s32", atomicMaxSigned: "max.s32"}[op]
			e.line("@ok atom.%s.%s v%d, [ptr], v%d;", space, name, i, v.b)
		}
	} else if half {
		e.line("cvt.rn.f16.f32 h, v%d;", v.b)
		e.line("@ok st.%s.u16 [ptr], h;", space)
	} else {
		e.line("@ok st.%s.u32 [ptr], v%d;", space, v.b)
	}
}
