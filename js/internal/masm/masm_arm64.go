package masm

import (
	"encoding/binary"
	"math"
	"math/bits"
)

// Supported says that there is an assembler for this architecture.
const Supported = true

// The registers by role. X18 is the platform's, X28 Go's g, X29 the frame
// pointer; Go's write barrier changes X27 and returns in X25.
const (
	State  R = 19
	Base   R = 20
	Frame  R = 21
	Caches R = 22
	T0     R = 0
	T1     R = 1
	T2     R = 2
	T3     R = 3
	tmp    R = 16 // the assembler's
	tmp2   R = 17
	lr     R = 30
	zr     R = 31
	// BarrierResult is where Go's write barrier returns its buffer.
	BarrierResult R = 25
)

const (
	F0 F = 0 // scratch
	F1 F = 1
	// tmpF is the assembler's, biasF has the bias.
	tmpF  F = 16
	biasF F = 17
)

const (
	NumP = 8
	NumF = 12
)

// P returns the ith register for values.
func P(i int) R { return R(4 + i) }

// FP returns the ith floating-point register for values.
func FP(i int) F { return F(2 + i) }

const (
	fixB   = iota // 26 bits
	fixBcc        // 19 bits
	fixAdr        // adr
)

func (a *Asm) emit(w uint32) { a.b = binary.LittleEndian.AppendUint32(a.b, w) }

func (a *Asm) patch(at, to int, kind uint8) bool {
	d := (to - at) / 4
	w := binary.LittleEndian.Uint32(a.b[at:])
	switch kind {
	case fixB:
		if d < -1<<25 || d >= 1<<25 {
			return false
		}
		w |= uint32(d) & 0x3ffffff
	case fixBcc:
		if d < -1<<18 || d >= 1<<18 {
			return false
		}
		w |= uint32(d) & 0x7ffff << 5
	case fixAdr:
		if d < -1<<18 || d >= 1<<18 {
			return false
		}
		w |= uint32(d) & 0x7ffff << 5
	}
	binary.LittleEndian.PutUint32(a.b[at:], w)
	return true
}

func sf(w bool) uint32 {
	if w {
		return 1 << 31
	}
	return 0
}

// Mov copies a register.
func (a *Asm) Mov(d, s R) {
	if d != s {
		a.emit(0xaa0003e0 | uint32(s)<<16 | uint32(d))
	}
}

// Mov32 copies the lower half of a register and clears the upper.
func (a *Asm) Mov32(d, s R) { a.emit(0x2a0003e0 | uint32(s)<<16 | uint32(d)) }

// MovImm puts v in d.
func (a *Asm) MovImm(d R, v uint64) {
	zeros, ones := 0, 0
	for i := range 4 {
		switch uint16(v >> (16 * i)) {
		case 0:
			zeros++
		case 0xffff:
			ones++
		}
	}
	first, skip := uint32(0xd2800000), uint16(0) // movz
	if ones > zeros {
		first, skip = 0x92800000, 0xffff // movn
	}
	done := false
	for i := range uint32(4) {
		p := uint16(v >> (16 * i))
		if p == skip {
			continue
		}
		if done {
			a.emit(0xf2800000 | i<<21 | uint32(p)<<5 | uint32(d)) // movk
			continue
		}
		done = true
		a.emit(first | i<<21 | uint32(p^skip)<<5 | uint32(d))
	}
	if !done {
		a.emit(first | uint32(d))
	}
}

// mem emits a load or store of 1<<size bytes at b+off; enc is the
// instruction with an unsigned scaled offset.
func (a *Asm) mem(enc, t uint32, b R, off int32, size uint) {
	if off >= 0 && off&(1<<size-1) == 0 && off>>size < 1<<12 {
		a.emit(enc | uint32(off)>>size<<10 | uint32(b)<<5 | t)
		return
	}
	if off >= -256 && off < 256 {
		a.emit(enc&^(1<<24) | uint32(off)&0x1ff<<12 | uint32(b)<<5 | t)
		return
	}
	// (register offset: tmp2, so that tmp can be the value)
	a.MovImm(tmp2, uint64(int64(off)))
	a.emit(enc&^(1<<24) | 0x206800 | uint32(tmp2)<<16 | uint32(b)<<5 | t)
}

func (a *Asm) Ld64(d, b R, off int32) { a.mem(0xf9400000, uint32(d), b, off, 3) }

// Ld32, Ld16 and Ld8 extend with zeros, Ld32S with the sign; Ld16S and Ld8S
// with the sign to 32 bits and with zeros from there.
func (a *Asm) Ld32(d, b R, off int32)  { a.mem(0xb9400000, uint32(d), b, off, 2) }
func (a *Asm) Ld16(d, b R, off int32)  { a.mem(0x79400000, uint32(d), b, off, 1) }
func (a *Asm) Ld8(d, b R, off int32)   { a.mem(0x39400000, uint32(d), b, off, 0) }
func (a *Asm) Ld32S(d, b R, off int32) { a.mem(0xb9800000, uint32(d), b, off, 2) }
func (a *Asm) Ld16S(d, b R, off int32) { a.mem(0x79c00000, uint32(d), b, off, 1) }
func (a *Asm) Ld8S(d, b R, off int32)  { a.mem(0x39c00000, uint32(d), b, off, 0) }
func (a *Asm) St64(b R, off int32, s R) {
	a.mem(0xf9000000, uint32(s), b, off, 3)
}
func (a *Asm) St32(b R, off int32, s R) {
	a.mem(0xb9000000, uint32(s), b, off, 2)
}
func (a *Asm) St16(b R, off int32, s R) {
	a.mem(0x79000000, uint32(s), b, off, 1)
}
func (a *Asm) St8(b R, off int32, s R) {
	a.mem(0x39000000, uint32(s), b, off, 0)
}

// St64Imm and St32Imm store a small constant.
func (a *Asm) St64Imm(b R, off, v int32) {
	s := zr
	if v != 0 {
		s = tmp
		a.MovImm(tmp, uint64(int64(v)))
	}
	a.St64(b, off, s)
}

func (a *Asm) St32Imm(b R, off, v int32) {
	s := zr
	if v != 0 {
		s = tmp
		a.MovImm(tmp, uint64(uint32(v)))
	}
	a.St32(b, off, s)
}

func (a *Asm) LdF(d F, b R, off int32) { a.mem(0xfd400000, uint32(d), b, off, 3) }
func (a *Asm) StF(b R, off int32, s F) { a.mem(0xfd000000, uint32(s), b, off, 3) }

// LdF32 and StF32 are LdF and StF for a float of 32 bits in memory.
func (a *Asm) LdF32(d F, b R, off int32) {
	a.mem(0xbd400000, uint32(d), b, off, 2)
	a.f1(0x1e22c000, d, d)
}
func (a *Asm) StF32(b R, off int32, s F) {
	a.f1(0x1e624000, tmpF, s)
	a.mem(0xbd000000, uint32(tmpF), b, off, 2)
}

// Ld128 and St128 move 16 bytes through a floating-point register.
func (a *Asm) Ld128(d F, b R, off int32) { a.mem(0x3dc00000, uint32(d), b, off, 4) }
func (a *Asm) St128(b R, off int32, s F) { a.mem(0x3d800000, uint32(s), b, off, 4) }

// Clear stores n zero words from b+off on. It uses F0.
func (a *Asm) Clear(b R, off int32, n int) {
	for ; n > 0 && off&15 != 0; n-- {
		a.St64(b, off, zr)
		off += 8
	}
	if n > 1 {
		a.emit(0x6f00e400 | uint32(F0)) // movi v0.2d, #0
	}
	for ; n >= 2; n -= 2 {
		a.St128(b, off, F0)
		off += 16
	}
	if n > 0 {
		a.St64(b, off, zr)
	}
}

// AddImm sets d = s + v (64 bits).
func (a *Asm) AddImm(d, s R, v int32) {
	switch {
	case v == 0:
		a.Mov(d, s)
	case v > 0 && v < 1<<12:
		a.emit(0x91000000 | uint32(v)<<10 | uint32(s)<<5 | uint32(d))
	case v < 0 && v > -1<<12:
		a.emit(0xd1000000 | uint32(-v)<<10 | uint32(s)<<5 | uint32(d))
	default:
		a.MovImm(tmp2, uint64(int64(v)))
		a.Add(d, s, tmp2)
	}
}

func (a *Asm) add(d, s, t R, shift uint32) {
	a.emit(0x8b000000 | uint32(t)<<16 | shift<<10 | uint32(s)<<5 | uint32(d))
}

// Add sets d = s + t (64 bits).
func (a *Asm) Add(d, s, t R) { a.add(d, s, t, 0) }

// AddShl sets d = b + i<<n, for n up to 3.
func (a *Asm) AddShl(d, b, i R, n uint8) { a.add(d, b, i, uint32(n)) }

// AddMul8 sets d = b + 8*i.
func (a *Asm) AddMul8(d, b, i R) { a.add(d, b, i, 3) }

// AddMul16 sets d = b + 16*i.
func (a *Asm) AddMul16(d, b, i R) { a.add(d, b, i, 4) }

// AddMul24 sets d = b + 24*i.
func (a *Asm) AddMul24(d, b, i R) {
	a.add(tmp, i, i, 1)
	a.add(d, b, tmp, 3)
}

var intCC = [...]uint32{EQ: 0, NE: 1, LT: 11, GE: 10, LE: 13, GT: 12, LO: 3, HS: 2, LS: 9, HI: 8}

func (a *Asm) bcc(cc uint32, l Label) {
	a.fix(l, fixBcc)
	a.emit(0x54000000 | cc)
}

func (a *Asm) cmp(w bool, x, y R) { a.emit(0x6b00001f | sf(w) | uint32(y)<<16 | uint32(x)<<5) }

// cmpImm compares x with v; the scratch register for v is tmp2, x may be
// tmp.
func (a *Asm) cmpImm(w bool, x R, v int32) {
	switch {
	case v >= 0 && v < 1<<12:
		a.emit(0x7100001f | sf(w) | uint32(v)<<10 | uint32(x)<<5)
	case v < 0 && v > -1<<12:
		a.emit(0x3100001f | sf(w) | uint32(-v)<<10 | uint32(x)<<5) // cmn
	default:
		a.MovImm(tmp2, uint64(int64(v)))
		a.cmp(w, x, tmp2)
	}
}

// Br64 branches to l if x cc y, comparing 64 bits; Br32 compares 32.
func (a *Asm) Br64(cc Cond, x, y R, l Label) { a.cmp(true, x, y); a.bcc(intCC[cc], l) }
func (a *Asm) Br32(cc Cond, x, y R, l Label) { a.cmp(false, x, y); a.bcc(intCC[cc], l) }

// Br64Imm branches to l if x cc v.
func (a *Asm) Br64Imm(cc Cond, x R, v int32, l Label) { a.brImm(cc, true, x, v, l) }
func (a *Asm) Br32Imm(cc Cond, x R, v int32, l Label) { a.brImm(cc, false, x, v, l) }

func (a *Asm) brImm(cc Cond, w bool, x R, v int32, l Label) {
	if v == 0 && cc <= NE {
		a.fix(l, fixBcc)
		a.emit(0x34000000 | sf(w) | uint32(cc)<<24 | uint32(x)) // cbz, cbnz
		return
	}
	a.cmpImm(w, x, v)
	a.bcc(intCC[cc], l)
}

// Br64Mem branches to l if x cc the 64 bits at b+off.
func (a *Asm) Br64Mem(cc Cond, x, b R, off int32, l Label) {
	a.Ld64(tmp, b, off)
	a.Br64(cc, x, tmp, l)
}

// Br32Mem and Br8Mem do for the 32 and 8 bits there.
func (a *Asm) Br32Mem(cc Cond, x, b R, off int32, l Label) {
	a.Ld32(tmp, b, off)
	a.Br32(cc, x, tmp, l)
}

// (x has no more than the 8 bits)
func (a *Asm) Br8Mem(cc Cond, x, b R, off int32, l Label) {
	a.Ld8(tmp, b, off)
	a.Br32(cc, x, tmp, l)
}

// BrMem8Imm, BrMem32Imm and BrMem64Imm branch to l if the value at b+off
// cc v. (Compared as signed or unsigned numbers of that size, by cc.)
func (a *Asm) BrMem8Imm(cc Cond, b R, off, v int32, l Label) {
	a.Ld8(tmp, b, off)
	a.brImm(cc, false, tmp, v, l)
}

func (a *Asm) BrMem32Imm(cc Cond, b R, off, v int32, l Label) {
	a.Ld32(tmp, b, off)
	a.brImm(cc, false, tmp, v, l)
}

func (a *Asm) BrMem64Imm(cc Cond, b R, off, v int32, l Label) {
	a.Ld64(tmp, b, off)
	a.brImm(cc, true, tmp, v, l)
}

// BrBits branches to l if x has (NE) or does not have (EQ) a bit of mask.
func (a *Asm) BrBits(cc Cond, x R, mask uint32, l Label) {
	if n, r, ok := bitmask32(mask); ok {
		a.emit(0x7200001f | r<<16 | n<<10 | uint32(x)<<5) // tst
	} else {
		a.MovImm(tmp2, uint64(mask))
		a.emit(0x6a00001f | uint32(tmp2)<<16 | uint32(x)<<5)
	}
	a.bcc(intCC[cc], l)
}

// bitmask32 encodes a mask that is one run of ones (rotated) as an
// immediate of a 32-bit logical instruction: imms and immr.
func bitmask32(m uint32) (imms, immr uint32, ok bool) {
	if m == 0 || m == math.MaxUint32 {
		return 0, 0, false
	}
	n := uint32(bits.OnesCount32(m))
	for r := range uint32(32) {
		if bits.RotateLeft32(1<<n-1, -int(r)) == m {
			return n - 1, r, true
		}
	}
	return 0, 0, false
}

// DecMem32 decrements the 32-bit word at b+off and branches to l if it is
// negative then.
func (a *Asm) DecMem32(b R, off int32, l Label) {
	a.Ld32(tmp, b, off)
	a.emit(0x71000400 | uint32(tmp)<<5 | uint32(tmp)) // subs
	a.St32(b, off, tmp)
	a.bcc(4, l) // mi
}

// Jmp branches to l.
func (a *Asm) Jmp(l Label) {
	a.fix(l, fixB)
	a.emit(0x14000000)
}

// JmpMem jumps to the address at b+off, JmpReg to that in r.
func (a *Asm) JmpMem(b R, off int32) {
	a.Ld64(tmp, b, off)
	a.JmpReg(tmp)
}
func (a *Asm) JmpReg(r R) { a.emit(0xd61f0000 | uint32(r)<<5) }

// CallAbs calls code at an address; CallMem that whose address is at b+off.
func (a *Asm) CallAbs(addr uintptr) {
	a.MovImm(tmp, uint64(addr))
	a.emit(0xd63f0000 | uint32(tmp)<<5)
}

func (a *Asm) CallMem(b R, off int32) {
	a.Ld64(tmp, b, off)
	a.emit(0xd63f0000 | uint32(tmp)<<5)
}

// JmpAbs jumps to an address.
func (a *Asm) JmpAbs(addr uintptr) {
	a.MovImm(tmp, uint64(addr))
	a.JmpReg(tmp)
}

// Ret returns from a call.
func (a *Asm) Ret() { a.emit(0xd65f03c0) }

// Enter and Leave are the first and last instructions of code that Go
// calls: they keep the return address, at State+off if it is in a register.
func (a *Asm) Enter(off int32) { a.St64(State, off, lr) }
func (a *Asm) Leave(off int32) {
	a.Ld64(lr, State, off)
	a.Ret()
}

// LeaLabel puts the address of l in d.
func (a *Asm) LeaLabel(d R, l Label) {
	a.fix(l, fixAdr)
	a.emit(0x10000000 | uint32(d))
}

// The 32-bit operations. They clear the upper half of d.
func (a *Asm) alu32(op uint32, d, s, t R) {
	a.emit(op | uint32(t)<<16 | uint32(s)<<5 | uint32(d))
}

func (a *Asm) And32(d, s, t R) { a.alu32(0x0a000000, d, s, t) }
func (a *Asm) Or32(d, s, t R)  { a.alu32(0x2a000000, d, s, t) }
func (a *Asm) Xor32(d, s, t R) { a.alu32(0x4a000000, d, s, t) }

func (a *Asm) alu32Imm(imm, reg uint32, d, s R, v int32) {
	if n, r, ok := bitmask32(uint32(v)); ok {
		a.emit(imm | r<<16 | n<<10 | uint32(s)<<5 | uint32(d))
		return
	}
	a.MovImm(tmp2, uint64(uint32(v)))
	a.alu32(reg, d, s, tmp2)
}

func (a *Asm) And32Imm(d, s R, v int32) { a.alu32Imm(0x12000000, 0x0a000000, d, s, v) }
func (a *Asm) Or32Imm(d, s R, v int32)  { a.alu32Imm(0x32000000, 0x2a000000, d, s, v) }
func (a *Asm) Xor32Imm(d, s R, v int32) { a.alu32Imm(0x52000000, 0x4a000000, d, s, v) }

// Shift is a kind of shift, by its count modulo 32.
type Shift uint8

const (
	Shl Shift = iota
	Shr
	Sar
)

// Shift32 sets d = s shifted by t.
func (a *Asm) Shift32(op Shift, d, s, t R) { a.alu32(0x1ac02000|uint32(op)<<10, d, s, t) }

func (a *Asm) Shift32Imm(op Shift, d, s R, n uint8) {
	k := uint32(n & 31)
	switch op {
	case Shl:
		a.emit(0x53000000 | (32-k)&31<<16 | (31-k)<<10 | uint32(s)<<5 | uint32(d))
	case Shr:
		a.emit(0x53007c00 | k<<16 | uint32(s)<<5 | uint32(d))
	case Sar:
		a.emit(0x13007c00 | k<<16 | uint32(s)<<5 | uint32(d))
	}
}

// Mul32Imm sets d = s * v.
func (a *Asm) Mul32Imm(d, s R, v int32) {
	a.MovImm(tmp, uint64(uint32(v)))
	a.alu32(0x1b007c00, d, s, tmp)
}

// Rem32 sets T2 = T0 % s, unsigned numbers; s is none of the two. It
// changes T0.
func (a *Asm) Rem32(s R) {
	a.alu32(0x1ac00800, tmp, T0, s)                                                   // udiv
	a.emit(0x1b008000 | uint32(s)<<16 | uint32(T0)<<10 | uint32(tmp)<<5 | uint32(T2)) // msub
}

// Rem64 is Rem32 for 64 bits.
func (a *Asm) Rem64(s R) {
	a.alu32(0x9ac00800, tmp, T0, s)
	a.emit(0x9b008000 | uint32(s)<<16 | uint32(T0)<<10 | uint32(tmp)<<5 | uint32(T2))
}

func (a *Asm) f1(op uint32, d, s F)    { a.emit(op | uint32(s)<<5 | uint32(d)) }
func (a *Asm) f2(op uint32, d, s, t F) { a.emit(op | uint32(t)<<16 | uint32(s)<<5 | uint32(d)) }

func (a *Asm) MovF(d, s F) {
	if d != s {
		a.f1(0x1e604000, d, s)
	}
}

// MovFImm puts v in d.
func (a *Asm) MovFImm(d F, v float64) {
	b := math.Float64bits(v)
	if b == 0 {
		a.emit(0x2f00e400 | uint32(d)) // movi d, #0
		return
	}
	a.MovImm(tmp, b)
	a.MovFR(d, tmp)
}

// MovFR and MovRF move the bits of a float.
func (a *Asm) MovFR(d F, s R) { a.emit(0x9e670000 | uint32(s)<<5 | uint32(d)) }
func (a *Asm) MovRF(d R, s F) { a.emit(0x9e660000 | uint32(s)<<5 | uint32(d)) }

// HighF sets d to the high half of the bits of s, and SetHighF d to the float
// with the high half s and a low half of 0.
func (a *Asm) HighF(d R, s F) { a.emit(0x0e0c3c00 | uint32(s)<<5 | uint32(d)) } // umov d, s.s[1]
func (a *Asm) SetHighF(d F, s R) {
	a.emit(0xd3607c00 | uint32(s)<<5 | uint32(tmp)) // lsl tmp, s, #32
	a.MovFR(d, tmp)
}

// SetBias sets the number that LdNum and StNum are about.
func (a *Asm) SetBias(v uint32) {
	a.MovImm(tmp, uint64(v))
	a.MovFR(biasF, tmp)
}

// LdNum loads a float whose bits have the bias added, as an integer.
func (a *Asm) LdNum(d F, b R, off int32) {
	a.LdF(d, b, off)
	a.f2(0x7ee08400, d, d, biasF) // SUB
}

// StNum stores s for LdNum.
func (a *Asm) StNum(b R, off int32, s F) {
	a.f2(0x5ee08400, tmpF, s, biasF) // ADD
	a.StF(b, off, tmpF)
}

func (a *Asm) AddF(d, s, t F) { a.f2(0x1e602800, d, s, t) }
func (a *Asm) SubF(d, s, t F) { a.f2(0x1e603800, d, s, t) }
func (a *Asm) MulF(d, s, t F) { a.f2(0x1e600800, d, s, t) }
func (a *Asm) DivF(d, s, t F) { a.f2(0x1e601800, d, s, t) }
func (a *Asm) SqrtF(d, s F)   { a.f1(0x1e61c000, d, s) }
func (a *Asm) NegF(d, s F)    { a.f1(0x1e614000, d, s) }

// CanFuse says that this processor has MulSubF.
const CanFuse = true

// MulSubF sets d = r - s*t, rounded once.
func (a *Asm) MulSubF(d, r, s, t F) {
	a.emit(0x1f408000 | uint32(t)<<16 | uint32(r)<<10 | uint32(s)<<5 | uint32(d))
}

// CanRound says that this processor has RoundF.
const CanRound = true

// RoundF sets d to s rounded to an integer.
func (a *Asm) RoundF(d, s F, how Rounding) {
	a.f1([...]uint32{Floor: 0x1e654000, Ceil: 0x1e64c000, Truncate: 0x1e65c000}[how], d, s)
}

func (a *Asm) AbsF(d, s F) { a.f1(0x1e60c000, d, s) }

var floatCC = [...]uint32{FEQ: 0, FNE: 1, FLT: 4, FNLT: 5, FLE: 9, FNLE: 8, FGT: 12, FNGT: 13, FGE: 10, FNGE: 11}

// BrF branches to l if x cc y.
func (a *Asm) BrF(cc FCond, x, y F, l Label) {
	a.emit(0x1e602000 | uint32(y)<<16 | uint32(x)<<5) // fcmp
	a.bcc(floatCC[cc], l)
}

// TruncF sets d to s without its fraction (64 bits). If that does not fit,
// it branches to l; for NaN it may branch or set d to 0.
func (a *Asm) TruncF(d R, s F, l Label) {
	a.emit(0x9e780000 | uint32(s)<<5 | uint32(d)) // fcvtzs, which saturates
	a.emit(0xd2f00000 | uint32(tmp2))             // movz tmp2, #0x8000, lsl 48
	a.cmp(true, d, tmp2)
	a.bcc(0, l)                       // the least
	a.emit(0xb100041f | uint32(d)<<5) // cmn d, #1: overflows for the greatest
	a.bcc(6, l)                       // vs
}

// TruncWhole sets d to s, which has no fraction. If that does not fit 64 bits
// d is less than 0 or the greatest integer, or it branches to l.
func (a *Asm) TruncWhole(d R, s F, l Label) {
	a.BrF(FNE, s, s, l) // (NaN, which would be 0)
	a.emit(0x9e780000 | uint32(s)<<5 | uint32(d))
}

// Trunc32 sets d to s, which is an integer of 32 bits.
func (a *Asm) Trunc32(d R, s F) { a.emit(0x1e780000 | uint32(s)<<5 | uint32(d)) }

// NearF sets d to the integer that is nearest to s, the even one of two, if
// it fits 64 bits.
func (a *Asm) NearF(d R, s F) { a.emit(0x9e600000 | uint32(s)<<5 | uint32(d)) }

// CvtF sets d = s, a signed 64-bit integer; CvtF32 one of 32 bits.
func (a *Asm) CvtF(d F, s R)   { a.emit(0x9e620000 | uint32(s)<<5 | uint32(d)) }
func (a *Asm) CvtF32(d F, s R) { a.emit(0x1e620000 | uint32(s)<<5 | uint32(d)) }

// Sub sets d = s - t and Mul d = s * t (64 bits).
func (a *Asm) Sub(d, s, t R) { a.alu32(0xcb000000, d, s, t) }
func (a *Asm) Mul(d, s, t R) { a.alu32(0x9b007c00, d, s, t) }

// The same for 32 bits. They clear the upper half of d.
func (a *Asm) Sub32(d, s, t R) { a.alu32(0x4b000000, d, s, t) }
func (a *Asm) Mul32(d, s, t R) { a.alu32(0x1b007c00, d, s, t) }
func (a *Asm) Add32(d, s, t R) { a.alu32(0x0b000000, d, s, t) }

func (a *Asm) Add32Imm(d, s R, v int32) {
	switch {
	case v >= 0 && v < 1<<12:
		a.emit(0x11000000 | uint32(v)<<10 | uint32(s)<<5 | uint32(d))
	case v < 0 && v > -1<<12:
		a.emit(0x51000000 | uint32(-v)<<10 | uint32(s)<<5 | uint32(d))
	default:
		a.MovImm(tmp2, uint64(uint32(v)))
		a.Add32(d, s, tmp2)
	}
}

// Ext32 sets d to the 32-bit integer in s.
func (a *Asm) Ext32(d, s R) { a.emit(0x93407c00 | uint32(s)<<5 | uint32(d)) }

// Regs are the registers that code may have values in if it uses neither
// Caches nor the scratch registers T2 and T3 as such: the last ones are not
// among those of P.
var Regs = [...]R{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, T2, T3, Caches, 23}
