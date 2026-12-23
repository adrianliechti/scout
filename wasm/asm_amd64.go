//go:build linux || darwin || windows

package wasm

import "encoding/binary"

// An x86-64 assembler: roomette's (internal/kernel/machine_amd64.go), with
// what compiled code here needs.

const (
	rax, rcx, rdx, rbx, rsp, rbp, rsi, rdi = 0, 1, 2, 3, 4, 5, 6, 7
	r8, r9, r10, r11, r12, r13, r14, r15   = 8, 9, 10, 11, 12, 13, 14, 15

	xmm0, xmm1, xmm2 = 0, 1, 2
)

// A cond is an x86 condition; c^1 is its opposite.
type cond uint8

const (
	ccO, ccNO, ccB, ccAE, ccE, ccNE, ccBE, ccA cond = 0, 1, 2, 3, 4, 5, 6, 7
	ccS, ccNS, ccP, ccNP, ccL, ccGE, ccLE, ccG cond = 8, 9, 10, 11, 12, 13, 14, 15
)

// intConds are the conditions of eq, ne, lt_s, lt_u, gt_s, gt_u, le_s,
// le_u, ge_s, ge_u.
var intConds = [...]cond{ccE, ccNE, ccL, ccB, ccG, ccA, ccLE, ccBE, ccGE, ccAE}

// The two-operand arithmetic of x86, numbered as its opcodes are.
const xAdd, xOr, xAnd, xSub, xXor, xCmp = 0, 1, 4, 5, 6, 7

type x86 struct{ b []byte }

// An xop is a register, or memory at base + index<<scale + disp, or with
// rip at the instruction's end + disp.
type xop struct {
	mem   bool
	rip   bool
	reg   uint8
	index uint8
	scale uint8
	disp  int32
}

const noIndex = 0xff

func xr(r uint8) xop                { return xop{reg: r, index: noIndex} }
func xm(base uint8, disp int32) xop { return xop{mem: true, reg: base, index: noIndex, disp: disp} }
func xmi(base, index, scale uint8, disp int32) xop {
	return xop{mem: true, reg: base, index: index, scale: scale, disp: disp}
}

func (a *x86) pos() int        { return len(a.b) }
func (a *x86) raw(b ...byte)   { a.b = append(a.b, b...) }
func (a *x86) imm32(v int32)   { a.b = binary.LittleEndian.AppendUint32(a.b, uint32(v)) }
func (a *x86) put32(at, v int) { binary.LittleEndian.PutUint32(a.b[at:], uint32(v)) }

// ins emits an instruction with a ModRM byte: prefix, REX, opcode,
// operands. byteRegs says that a register operand is a byte. For a RIP
// operand it returns where its displacement is.
func (a *x86) ins(pre byte, w bool, reg uint8, rm xop, byteRegs bool, op ...byte) int {
	if pre != 0 {
		a.b = append(a.b, pre)
	}
	rex := byte(0x40)
	if w {
		rex |= 8
	}
	if reg >= 8 {
		rex |= 4
	}
	if rm.mem && !rm.rip && rm.index != noIndex && rm.index >= 8 {
		rex |= 2
	}
	if !rm.rip && rm.reg >= 8 {
		rex |= 1
	}
	if rex != 0x40 || byteRegs && (reg >= 4 || !rm.mem && rm.reg >= 4) {
		a.b = append(a.b, rex)
	}
	a.b = append(a.b, op...)
	return a.operand(reg, rm)
}

// operand emits the ModRM byte and what follows it.
func (a *x86) operand(reg uint8, rm xop) int {
	reg &= 7
	if !rm.mem {
		a.b = append(a.b, 0xc0|reg<<3|rm.reg&7)
		return -1
	}
	if rm.rip {
		a.b = append(a.b, reg<<3|5)
		a.imm32(rm.disp)
		return len(a.b) - 4
	}
	base, mod := rm.reg&7, byte(0x80)
	switch {
	case rm.disp == 0 && base != 5:
		mod = 0
	case rm.disp >= -128 && rm.disp <= 127:
		mod = 0x40
	}
	if rm.index != noIndex || base == 4 {
		index := byte(4)
		if rm.index != noIndex {
			index = rm.index & 7
		}
		a.b = append(a.b, mod|reg<<3|4, rm.scale<<6|index<<3|base)
	} else {
		a.b = append(a.b, mod|reg<<3|base)
	}
	switch mod {
	case 0x40:
		a.b = append(a.b, byte(rm.disp))
	case 0x80:
		a.imm32(rm.disp)
	}
	return -1
}

// The prefixes and the opcode maps of vex.
const (
	vexNone, vex66, vexF3, vexF2 = 0, 1, 2, 3
	vex0F, vex0F38, vex0F3A      = 1, 2, 3
)

// vex emits an instruction with a VEX prefix, on 128 bits: reg = v op rm.
func (a *x86) vex(pre, opmap byte, w bool, op byte, reg, v uint8, rm xop) int {
	r, x, b := byte(0x80), byte(0x40), byte(0x20)
	if reg >= 8 {
		r = 0
	}
	if rm.mem && !rm.rip && rm.index != noIndex && rm.index >= 8 {
		x = 0
	}
	if !rm.rip && rm.reg >= 8 {
		b = 0
	}
	last := ^v&15<<3 | pre
	if opmap == vex0F && !w && x != 0 && b != 0 {
		a.b = append(a.b, 0xc5, r|last, op)
	} else {
		if w {
			last |= 0x80
		}
		a.b = append(a.b, 0xc4, r|x|b|opmap, last, op)
	}
	return a.operand(reg, rm)
}

func (a *x86) mov(w bool, d uint8, s xop)   { a.ins(0, w, d, s, false, 0x8b) }
func (a *x86) movTo(w bool, d xop, s uint8) { a.ins(0, w, s, d, false, 0x89) }
func (a *x86) alu(op uint8, w bool, d uint8, s xop) {
	a.ins(0, w, d, s, false, op<<3|3)
}

func (a *x86) aluImm(op uint8, w bool, d xop, v int32) {
	if v >= -128 && v <= 127 {
		a.ins(0, w, op, d, false, 0x83)
		a.b = append(a.b, byte(v))
	} else {
		a.ins(0, w, op, d, false, 0x81)
		a.imm32(v)
	}
}

// movImm puts v in register d, leaving the flags as they are.
func (a *x86) movImm(d uint8, v uint64) {
	switch {
	case v <= 0xffffffff:
		if d >= 8 {
			a.raw(0x41)
		}
		a.raw(0xb8 | d&7)
		a.imm32(int32(v))
	case int64(v) == int64(int32(v)):
		a.ins(0, true, 0, xr(d), false, 0xc7)
		a.imm32(int32(v))
	default:
		a.raw(0x48|d>>3, 0xb8|d&7)
		a.b = binary.LittleEndian.AppendUint64(a.b, v)
	}
}

// storeImm stores a 64-bit word v at m.
func (a *x86) storeImm(m xop, v uint64) {
	if int64(v) == int64(int32(v)) {
		a.ins(0, true, 0, m, false, 0xc7)
		a.imm32(int32(v))
		return
	}
	a.movImm(rax, v)
	a.movTo(true, m, rax)
}

func (a *x86) lea(w bool, d uint8, s xop) { a.ins(0, w, d, s, false, 0x8d) }

// sse emits an instruction of the 0F map; reg and a register rm are XMM
// registers.
func (a *x86) sse(pre byte, w bool, reg uint8, rm xop, op byte) int {
	return a.ins(pre, w, reg, rm, false, 0x0f, op)
}

func (a *x86) jcc(cc cond) int {
	a.raw(0x0f, 0x80|byte(cc), 0, 0, 0, 0)
	return a.pos() - 4
}

func (a *x86) jmp() int {
	a.raw(0xe9, 0, 0, 0, 0)
	return a.pos() - 4
}

// bind makes the rel32 at at reach target.
func (a *x86) bind(at, target int) { a.put32(at, target-at-4) }

// here makes the rel32 at at reach the next instruction.
func (a *x86) here(at int) { a.bind(at, a.pos()) }

func (a *x86) setcc(cc cond, r uint8) { a.ins(0, false, 0, xr(r), true, 0x0f, 0x90|byte(cc)) }

func (a *x86) push(r uint8) {
	if r >= 8 {
		a.raw(0x41)
	}
	a.raw(0x50 | r&7)
}

func (a *x86) pop(r uint8) {
	if r >= 8 {
		a.raw(0x41)
	}
	a.raw(0x58 | r&7)
}

func (a *x86) ret() { a.raw(0xc3) }
func (a *x86) ud2() { a.raw(0x0f, 0x0b) }
