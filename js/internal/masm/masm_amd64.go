package masm

import (
	"encoding/binary"
	"math"

	"golang.org/x/sys/cpu"
)

// Supported says that there is an assembler for this architecture.
const Supported = true

const (
	rax, rcx, rdx, rbx, rsp, rbp, rsi, rdi R = 0, 1, 2, 3, 4, 5, 6, 7
	r8, r9, r10, r11, r12, r13, r14, r15   R = 8, 9, 10, 11, 12, 13, 14, 15
)

// The registers by role. RSP and RBP stay Go's, and R14 its g.
const (
	State  = r12
	Base   = rbx
	Frame  = r13
	Caches = r15
	T0     = rax
	T1     = rcx
	T2     = rdx
	T3     = rsi
	tmp    = r11 // the assembler's
	// BarrierResult is where Go's write barrier returns its buffer.
	BarrierResult = r11
)

const (
	F0 F = 0 // scratch
	F1 F = 1
	// tmpF is the assembler's, biasF has the bias.
	tmpF  F = 15
	biasF F = 14
)

var pRegs = [...]R{rdi, r8, r9, r10}

const (
	NumP = len(pRegs)
	NumF = 12
)

// P returns the ith register for values.
func P(i int) R { return pRegs[i] }

// FP returns the ith floating-point register for values.
func FP(i int) F { return F(2 + i) }

const (
	fixRel32 = iota
	fixLea
)

func (a *Asm) patch(at, to int, kind uint8) bool {
	binary.LittleEndian.PutUint32(a.b[at:], uint32(int32(to-at-4)))
	return true
}

func (a *Asm) imm32(v int32) { a.b = binary.LittleEndian.AppendUint32(a.b, uint32(v)) }

// rr emits an instruction of two registers.
func (a *Asm) rr(pre byte, w bool, reg, rm uint8, op ...byte) {
	if pre != 0 {
		a.b = append(a.b, pre)
	}
	if rex := rexOf(w, reg, 0, rm); rex != 0x40 {
		a.b = append(a.b, rex)
	}
	a.b = append(a.b, op...)
	a.b = append(a.b, 0xc0|reg&7<<3|rm&7)
}

func rexOf(w bool, reg, index, base uint8) byte {
	rex := byte(0x40)
	if w {
		rex |= 8
	}
	return rex | reg>>3<<2 | index>>3<<1 | base>>3
}

// rm emits an instruction of a register and memory at base+off.
func (a *Asm) rm(pre byte, w bool, reg uint8, base R, off int32, op ...byte) {
	if pre != 0 {
		a.b = append(a.b, pre)
	}
	if rex := rexOf(w, reg, 0, uint8(base)); rex != 0x40 {
		a.b = append(a.b, rex)
	}
	a.b = append(a.b, op...)
	b, mod := uint8(base)&7, byte(0x80)
	switch {
	case off == 0 && b != 5:
		mod = 0
	case off >= -128 && off <= 127:
		mod = 0x40
	}
	a.b = append(a.b, mod|reg&7<<3|b)
	if b == 4 {
		a.b = append(a.b, 0x24)
	}
	switch mod {
	case 0x40:
		a.b = append(a.b, byte(off))
	case 0x80:
		a.imm32(off)
	}
}

// Mov copies a register.
func (a *Asm) Mov(d, s R) {
	if d != s {
		a.rr(0, true, uint8(d), uint8(s), 0x8b)
	}
}

// Mov32 copies the lower half of a register and clears the upper.
func (a *Asm) Mov32(d, s R) { a.rr(0, false, uint8(d), uint8(s), 0x8b) }

// MovImm puts v in d.
func (a *Asm) MovImm(d R, v uint64) {
	switch {
	case v == 0:
		a.rr(0, false, uint8(d), uint8(d), 0x31)
	case v <= math.MaxUint32:
		if d >= 8 {
			a.b = append(a.b, 0x41)
		}
		a.b = append(a.b, 0xb8|uint8(d)&7)
		a.imm32(int32(v))
	case int64(v) == int64(int32(v)):
		a.rr(0, true, 0, uint8(d), 0xc7)
		a.imm32(int32(v))
	default:
		a.b = append(a.b, 0x48|uint8(d)>>3, 0xb8|uint8(d)&7)
		a.b = binary.LittleEndian.AppendUint64(a.b, v)
	}
}

func (a *Asm) Ld64(d, b R, off int32) { a.rm(0, true, uint8(d), b, off, 0x8b) }

// Ld32, Ld16 and Ld8 extend with zeros, Ld32S with the sign; Ld16S and Ld8S
// with the sign to 32 bits and with zeros from there.
func (a *Asm) Ld32(d, b R, off int32)  { a.rm(0, false, uint8(d), b, off, 0x8b) }
func (a *Asm) Ld16(d, b R, off int32)  { a.rm(0, false, uint8(d), b, off, 0x0f, 0xb7) }
func (a *Asm) Ld8(d, b R, off int32)   { a.rm(0, false, uint8(d), b, off, 0x0f, 0xb6) }
func (a *Asm) Ld32S(d, b R, off int32) { a.rm(0, true, uint8(d), b, off, 0x63) }
func (a *Asm) Ld16S(d, b R, off int32) { a.rm(0, false, uint8(d), b, off, 0x0f, 0xbf) }
func (a *Asm) Ld8S(d, b R, off int32)  { a.rm(0, false, uint8(d), b, off, 0x0f, 0xbe) }
func (a *Asm) St64(b R, off int32, s R) {
	a.rm(0, true, uint8(s), b, off, 0x89)
}
func (a *Asm) St32(b R, off int32, s R) {
	a.rm(0, false, uint8(s), b, off, 0x89)
}
func (a *Asm) St16(b R, off int32, s R) {
	a.rm(0x66, false, uint8(s), b, off, 0x89)
}
func (a *Asm) St8(b R, off int32, s R) {
	if s >= 4 && s < 8 && b < 8 {
		a.b = append(a.b, 0x40) // (or it would be AH and so on)
	}
	a.rm(0, false, uint8(s), b, off, 0x88)
}

// St64Imm and St32Imm store a small constant.
func (a *Asm) St64Imm(b R, off, v int32) {
	a.rm(0, true, 0, b, off, 0xc7)
	a.imm32(v)
}

func (a *Asm) St32Imm(b R, off, v int32) {
	a.rm(0, false, 0, b, off, 0xc7)
	a.imm32(v)
}

func (a *Asm) LdF(d F, b R, off int32) { a.rm(0xf2, false, uint8(d), b, off, 0x0f, 0x10) }
func (a *Asm) StF(b R, off int32, s F) { a.rm(0xf2, false, uint8(s), b, off, 0x0f, 0x11) }

// LdF32 and StF32 are LdF and StF for a float of 32 bits in memory.
func (a *Asm) LdF32(d F, b R, off int32) {
	a.rm(0xf3, false, uint8(d), b, off, 0x0f, 0x10)
	a.rr(0xf3, false, uint8(d), uint8(d), 0x0f, 0x5a)
}
func (a *Asm) StF32(b R, off int32, s F) {
	a.rr(0, false, uint8(tmpF), uint8(tmpF), 0x0f, 0x57)
	a.rr(0xf2, false, uint8(tmpF), uint8(s), 0x0f, 0x5a)
	a.rm(0xf3, false, uint8(tmpF), b, off, 0x0f, 0x11)
}

// Ld128 and St128 move 16 bytes through a floating-point register.
func (a *Asm) Ld128(d F, b R, off int32) { a.rm(0, false, uint8(d), b, off, 0x0f, 0x10) }
func (a *Asm) St128(b R, off int32, s F) { a.rm(0, false, uint8(s), b, off, 0x0f, 0x11) }

// Clear stores n zero words from b+off on. It uses F0.
func (a *Asm) Clear(b R, off int32, n int) {
	if n > 1 {
		a.rr(0, false, uint8(F0), uint8(F0), 0x0f, 0x57)
	}
	for ; n >= 2; n -= 2 {
		a.St128(b, off, F0)
		off += 16
	}
	if n > 0 {
		a.St64Imm(b, off, 0)
	}
}

// AddImm sets d = s + v (64 bits).
func (a *Asm) AddImm(d, s R, v int32) {
	if v == 0 {
		a.Mov(d, s)
		return
	}
	a.rm(0, true, uint8(d), s, v, 0x8d)
}

// Add sets d = s + t (64 bits).
func (a *Asm) Add(d, s, t R) { a.lea(d, s, t, 0) }

// AddShl sets d = b + i<<n, for n up to 3.
func (a *Asm) AddShl(d, b, i R, n uint8) { a.lea(d, b, i, n) }

// AddMul8 sets d = b + 8*i.
func (a *Asm) AddMul8(d, b, i R) { a.lea(d, b, i, 3) }

// AddMul16 sets d = b + 16*i.
func (a *Asm) AddMul16(d, b, i R) {
	a.lea(tmp, i, i, 0)
	a.lea(d, b, tmp, 3)
}

// AddMul24 sets d = b + 24*i.
func (a *Asm) AddMul24(d, b, i R) {
	a.lea(tmp, i, i, 1)
	a.lea(d, b, tmp, 3)
}

func (a *Asm) lea(d, b, i R, scale uint8) {
	a.b = append(a.b, rexOf(true, uint8(d), uint8(i), uint8(b)), 0x8d,
		0x40|uint8(d)&7<<3|4, scale<<6|uint8(i)&7<<3|uint8(b)&7, 0)
}

var intCC = [...]byte{EQ: 4, NE: 5, LT: 0xc, GE: 0xd, LE: 0xe, GT: 0xf, LO: 2, HS: 3, LS: 6, HI: 7}

func (a *Asm) jcc(cc byte, l Label) {
	a.b = append(a.b, 0x0f, 0x80|cc)
	a.fix(l, fixRel32)
	a.imm32(0)
}

// aluImm emits op (an index of the 81 /op group) of a register with v.
func (a *Asm) aluImm(op byte, w bool, r R, v int32) {
	if v >= -128 && v <= 127 {
		a.rr(0, w, op, uint8(r), 0x83)
		a.b = append(a.b, byte(v))
		return
	}
	a.rr(0, w, op, uint8(r), 0x81)
	a.imm32(v)
}

// Br64 branches to l if x cc y, comparing 64 bits; Br32 compares 32.
func (a *Asm) Br64(cc Cond, x, y R, l Label) {
	a.rr(0, true, uint8(x), uint8(y), 0x3b)
	a.jcc(intCC[cc], l)
}

func (a *Asm) Br32(cc Cond, x, y R, l Label) {
	a.rr(0, false, uint8(x), uint8(y), 0x3b)
	a.jcc(intCC[cc], l)
}

// Br64Imm branches to l if x cc v.
func (a *Asm) Br64Imm(cc Cond, x R, v int32, l Label) { a.brImm(cc, true, x, v, l) }
func (a *Asm) Br32Imm(cc Cond, x R, v int32, l Label) { a.brImm(cc, false, x, v, l) }

func (a *Asm) brImm(cc Cond, w bool, x R, v int32, l Label) {
	if v == 0 && cc <= NE {
		a.rr(0, w, uint8(x), uint8(x), 0x85)
	} else {
		a.aluImm(7, w, x, v)
	}
	a.jcc(intCC[cc], l)
}

// Br64Mem branches to l if x cc the 64 bits at b+off.
func (a *Asm) Br64Mem(cc Cond, x, b R, off int32, l Label) {
	a.rm(0, true, uint8(x), b, off, 0x3b)
	a.jcc(intCC[cc], l)
}

// Br32Mem and Br8Mem do for the 32 and 8 bits there.
func (a *Asm) Br32Mem(cc Cond, x, b R, off int32, l Label) {
	a.rm(0, false, uint8(x), b, off, 0x3b)
	a.jcc(intCC[cc], l)
}

// (x has no more than the 8 bits)
func (a *Asm) Br8Mem(cc Cond, x, b R, off int32, l Label) {
	a.Ld8(tmp, b, off)
	a.Br32(cc, x, tmp, l)
}

// BrMem8Imm, BrMem32Imm and BrMem64Imm branch to l if the value at b+off
// cc v. (Compared as signed or unsigned numbers of that size, by cc.)
func (a *Asm) BrMem8Imm(cc Cond, b R, off, v int32, l Label) {
	a.rm(0, false, 7, b, off, 0x80)
	a.b = append(a.b, byte(v))
	a.jcc(intCC[cc], l)
}

func (a *Asm) BrMem32Imm(cc Cond, b R, off, v int32, l Label) { a.brMemImm(cc, false, b, off, v, l) }
func (a *Asm) BrMem64Imm(cc Cond, b R, off, v int32, l Label) { a.brMemImm(cc, true, b, off, v, l) }

func (a *Asm) brMemImm(cc Cond, w bool, b R, off, v int32, l Label) {
	if v >= -128 && v <= 127 {
		a.rm(0, w, 7, b, off, 0x83)
		a.b = append(a.b, byte(v))
	} else {
		a.rm(0, w, 7, b, off, 0x81)
		a.imm32(v)
	}
	a.jcc(intCC[cc], l)
}

// BrBits branches to l if x has (NE) or does not have (EQ) a bit of mask.
func (a *Asm) BrBits(cc Cond, x R, mask uint32, l Label) {
	a.rr(0, false, 0, uint8(x), 0xf7)
	a.imm32(int32(mask))
	a.jcc(intCC[cc], l)
}

// DecMem32 decrements the 32-bit word at b+off and branches to l if it is
// negative then.
func (a *Asm) DecMem32(b R, off int32, l Label) {
	a.rm(0, false, 5, b, off, 0x83)
	a.b = append(a.b, 1)
	a.jcc(8, l)
}

// Jmp branches to l.
func (a *Asm) Jmp(l Label) {
	a.b = append(a.b, 0xe9)
	a.fix(l, fixRel32)
	a.imm32(0)
}

// JmpMem jumps to the address at b+off, JmpReg to that in r.
func (a *Asm) JmpMem(b R, off int32) { a.rm(0, false, 4, b, off, 0xff) }
func (a *Asm) JmpReg(r R)            { a.rr(0, false, 4, uint8(r), 0xff) }

// CallAbs calls code at an address; CallMem that whose address is at b+off.
func (a *Asm) CallAbs(addr uintptr) {
	a.MovImm(tmp, uint64(addr))
	a.rr(0, false, 2, uint8(tmp), 0xff)
}
func (a *Asm) CallMem(b R, off int32) { a.rm(0, false, 2, b, off, 0xff) }

// JmpAbs jumps to an address.
func (a *Asm) JmpAbs(addr uintptr) {
	a.MovImm(tmp, uint64(addr))
	a.JmpReg(tmp)
}

// Ret returns from a call.
func (a *Asm) Ret() { a.b = append(a.b, 0xc3) }

// Enter and Leave are the first and last instructions of code that Go
// calls: they keep the return address, at State+off if it is in a register.
func (a *Asm) Enter(off int32) {}
func (a *Asm) Leave(off int32) { a.Ret() }

// LeaLabel puts the address of l in d.
func (a *Asm) LeaLabel(d R, l Label) {
	a.b = append(a.b, 0x48|uint8(d)>>3<<2, 0x8d, uint8(d)&7<<3|5)
	a.fix(l, fixLea)
	a.imm32(0)
}

// The 32-bit operations. They clear the upper half of d.
func (a *Asm) alu32(op byte, d, s, t R) {
	if d == t && d != s { // (they are commutative)
		s, t = t, s
	}
	if d != s {
		a.rr(0, false, uint8(d), uint8(s), 0x8b)
	}
	a.rr(0, false, uint8(d), uint8(t), op)
}

func (a *Asm) And32(d, s, t R) { a.alu32(0x23, d, s, t) }
func (a *Asm) Or32(d, s, t R)  { a.alu32(0x0b, d, s, t) }
func (a *Asm) Xor32(d, s, t R) { a.alu32(0x33, d, s, t) }

func (a *Asm) alu32Imm(op byte, d, s R, v int32) {
	if d != s {
		a.rr(0, false, uint8(d), uint8(s), 0x8b)
	}
	a.aluImm(op, false, d, v)
}

func (a *Asm) And32Imm(d, s R, v int32) { a.alu32Imm(4, d, s, v) }
func (a *Asm) Or32Imm(d, s R, v int32)  { a.alu32Imm(1, d, s, v) }
func (a *Asm) Xor32Imm(d, s R, v int32) { a.alu32Imm(6, d, s, v) }

// Shift is a kind of shift, by its count modulo 32.
type Shift uint8

const (
	Shl Shift = 4
	Shr Shift = 5
	Sar Shift = 7
)

// Shift32 sets d = s shifted by t.
func (a *Asm) Shift32(op Shift, d, s, t R) {
	a.rr(0, false, uint8(tmp), uint8(s), 0x8b)
	if t != rcx {
		a.b = append(a.b, 0x51) // push rcx
		a.rr(0, false, uint8(rcx), uint8(t), 0x8b)
	}
	a.rr(0, false, uint8(op), uint8(tmp), 0xd3)
	if t != rcx {
		a.b = append(a.b, 0x59) // pop rcx
	}
	a.rr(0, false, uint8(d), uint8(tmp), 0x8b)
}

func (a *Asm) Shift32Imm(op Shift, d, s R, n uint8) {
	if d != s || n&31 == 0 { // (which clears the upper half of d)
		a.rr(0, false, uint8(d), uint8(s), 0x8b)
	}
	if n&31 != 0 {
		a.rr(0, false, uint8(op), uint8(d), 0xc1)
		a.b = append(a.b, n&31)
	}
}

// Mul32Imm sets d = s * v.
func (a *Asm) Mul32Imm(d, s R, v int32) {
	a.rr(0, false, uint8(d), uint8(s), 0x69)
	a.imm32(v)
}

// Rem32 sets T2 = T0 % s, unsigned numbers; s is none of the two. It
// changes T0.
func (a *Asm) Rem32(s R) {
	a.rr(0, false, uint8(rdx), uint8(rdx), 0x31)
	a.rr(0, false, 6, uint8(s), 0xf7)
}

// Rem64 is Rem32 for 64 bits.
func (a *Asm) Rem64(s R) {
	a.rr(0, false, uint8(rdx), uint8(rdx), 0x31)
	a.rr(0, true, 6, uint8(s), 0xf7)
}

func (a *Asm) MovF(d, s F) {
	if d != s {
		a.rr(0, false, uint8(d), uint8(s), 0x0f, 0x28)
	}
}

// MovFImm puts v in d.
func (a *Asm) MovFImm(d F, v float64) {
	if v == 0 && !math.Signbit(v) {
		a.rr(0, false, uint8(d), uint8(d), 0x0f, 0x57)
		return
	}
	a.MovImm(tmp, math.Float64bits(v))
	a.MovFR(d, tmp)
}

// HighF sets d to the high half of the bits of s, and SetHighF d to the float
// with the high half s and a low half of 0.
func (a *Asm) HighF(d R, s F) {
	a.MovRF(d, s)
	a.rr(0, true, 5, uint8(d), 0xc1) // shr d, 32
	a.b = append(a.b, 32)
}

func (a *Asm) SetHighF(d F, s R) {
	a.rr(0x66, false, uint8(d), uint8(s), 0x0f, 0x6e) // movd
	a.rr(0x66, false, 6, uint8(d), 0x0f, 0x73)        // psllq d, 32
	a.b = append(a.b, 32)
}

// SetBias sets the number that LdNum and StNum are about.
func (a *Asm) SetBias(v uint32) {
	a.MovImm(tmp, uint64(v))
	a.MovFR(biasF, tmp)
}

// LdNum loads a float whose bits have the bias added, as an integer.
func (a *Asm) LdNum(d F, b R, off int32) {
	a.LdF(d, b, off)
	a.rr(0x66, false, uint8(d), uint8(biasF), 0x0f, 0xfb) // PSUBQ
}

// StNum stores s for LdNum.
func (a *Asm) StNum(b R, off int32, s F) {
	a.MovF(tmpF, s)
	a.rr(0x66, false, uint8(tmpF), uint8(biasF), 0x0f, 0xd4) // PADDQ
	a.StF(b, off, tmpF)
}

// MovFR and MovRF move the bits of a float.
func (a *Asm) MovFR(d F, s R) { a.rr(0x66, true, uint8(d), uint8(s), 0x0f, 0x6e) }
func (a *Asm) MovRF(d R, s F) { a.rr(0x66, true, uint8(s), uint8(d), 0x0f, 0x7e) }

// farith sets d = s op t.
func (a *Asm) farith(op byte, d, s, t F) {
	if d == t && d != s {
		a.MovF(tmpF, t)
		t = tmpF
	}
	a.MovF(d, s)
	a.rr(0xf2, false, uint8(d), uint8(t), 0x0f, op)
}

func (a *Asm) AddF(d, s, t F) { a.farith(0x58, d, s, t) }
func (a *Asm) SubF(d, s, t F) { a.farith(0x5c, d, s, t) }
func (a *Asm) MulF(d, s, t F) { a.farith(0x59, d, s, t) }
func (a *Asm) DivF(d, s, t F) { a.farith(0x5e, d, s, t) }

func (a *Asm) SqrtF(d, s F) { a.rr(0xf2, false, uint8(d), uint8(s), 0x0f, 0x51) }

// CanFuse says that this processor has MulSubF. (Those with FMA3 do, but
// nothing here encodes its instructions.)
const CanFuse = false

// MulSubF sets d = r - s*t, rounded once.
func (a *Asm) MulSubF(d, r, s, t F) { panic("masm: no MulSubF") }

// CanRound says that this processor has RoundF.
var CanRound = cpu.X86.HasSSE41

// RoundF sets d to s rounded to an integer.
func (a *Asm) RoundF(d, s F, how Rounding) {
	a.rr(0x66, false, uint8(d), uint8(s), 0x0f, 0x3a, 0x0b)
	a.b = append(a.b, [...]byte{Floor: 9, Ceil: 10, Truncate: 11}[how])
}

func (a *Asm) NegF(d, s F) {
	a.MovImm(tmp, 1<<63)
	a.MovFR(tmpF, tmp)
	a.MovF(d, s)
	a.rr(0x66, false, uint8(d), uint8(tmpF), 0x0f, 0x57)
}

func (a *Asm) AbsF(d, s F) {
	a.MovImm(tmp, 1<<63-1)
	a.MovFR(tmpF, tmp)
	a.MovF(d, s)
	a.rr(0x66, false, uint8(d), uint8(tmpF), 0x0f, 0x54)
}

// BrF branches to l if x cc y.
func (a *Asm) BrF(cc FCond, x, y F, l Label) {
	switch cc {
	case FLT, FNLT, FLE, FNLE:
		x, y = y, x
	}
	a.rr(0x66, false, uint8(x), uint8(y), 0x0f, 0x2e) // ucomisd
	switch cc {
	case FEQ:
		skip := a.NewLabel()
		a.jcc(0xa, skip) // unordered
		a.jcc(4, l)
		a.Bind(skip)
	case FNE:
		a.jcc(0xa, l)
		a.jcc(5, l)
	case FLT, FGT:
		a.jcc(7, l)
	case FNLT, FNGT:
		a.jcc(6, l)
	case FLE, FGE:
		a.jcc(3, l)
	case FNLE, FNGE:
		a.jcc(2, l)
	}
}

// TruncF sets d to s without its fraction (64 bits). If that does not fit,
// it branches to l; for NaN it may branch or set d to 0.
func (a *Asm) TruncF(d R, s F, l Label) {
	a.rr(0xf2, true, uint8(d), uint8(s), 0x0f, 0x2c)
	a.aluImm(7, true, d, 1) // overflows for the "integer indefinite" only
	a.jcc(0, l)
}

// TruncWhole sets d to s, which has no fraction. If that does not fit 64 bits
// d is less than 0 or the greatest integer, or it branches to l.
func (a *Asm) TruncWhole(d R, s F, l Label) { a.rr(0xf2, true, uint8(d), uint8(s), 0x0f, 0x2c) }

// Trunc32 sets d to s, which is an integer of 32 bits.
func (a *Asm) Trunc32(d R, s F) { a.rr(0xf2, false, uint8(d), uint8(s), 0x0f, 0x2c) }

// NearF sets d to the integer that is nearest to s, the even one of two, if
// it fits 64 bits.
func (a *Asm) NearF(d R, s F) { a.rr(0xf2, true, uint8(d), uint8(s), 0x0f, 0x2d) }

// CvtF sets d = s, a signed 64-bit integer; CvtF32 one of 32 bits.
func (a *Asm) CvtF(d F, s R) {
	a.rr(0, false, uint8(d), uint8(d), 0x0f, 0x57)
	a.rr(0xf2, true, uint8(d), uint8(s), 0x0f, 0x2a)
}

func (a *Asm) CvtF32(d F, s R) {
	a.rr(0, false, uint8(d), uint8(d), 0x0f, 0x57)
	a.rr(0xf2, false, uint8(d), uint8(s), 0x0f, 0x2a)
}

// Sub sets d = s - t and Mul d = s * t (64 bits).
func (a *Asm) Sub(d, s, t R) { a.sub(true, d, s, t) }
func (a *Asm) Mul(d, s, t R) { a.mul(true, d, s, t) }

// The same for 32 bits. They clear the upper half of d.
func (a *Asm) Sub32(d, s, t R) { a.sub(false, d, s, t) }
func (a *Asm) Mul32(d, s, t R) { a.mul(false, d, s, t) }
func (a *Asm) Add32(d, s, t R) { a.alu32(0x03, d, s, t) }

func (a *Asm) Add32Imm(d, s R, v int32) {
	if d != s {
		a.Mov32(d, s)
	}
	a.aluImm(0, false, d, v)
}

// Ext32 sets d to the 32-bit integer in s.
func (a *Asm) Ext32(d, s R) { a.rr(0, true, uint8(d), uint8(s), 0x63) }

func (a *Asm) sub(w bool, d, s, t R) {
	if d == t && d != s {
		a.rr(0, w, uint8(tmp), uint8(t), 0x8b)
		t = tmp
	}
	if d != s {
		a.rr(0, w, uint8(d), uint8(s), 0x8b)
	}
	a.rr(0, w, uint8(d), uint8(t), 0x2b)
}

func (a *Asm) mul(w bool, d, s, t R) {
	if d == t {
		s, t = t, s
	}
	if d != s {
		a.rr(0, w, uint8(d), uint8(s), 0x8b)
	}
	a.rr(0, w, uint8(d), uint8(t), 0x0f, 0xaf)
}

// Regs are the registers that code may have values in if it uses neither
// Caches nor the scratch registers T2 and T3 as such: the last ones are not
// among those of P.
var Regs = [...]R{rdi, r8, r9, r10, rsi, rdx, Caches, rbp}
