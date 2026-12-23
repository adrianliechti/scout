//go:build linux || darwin || windows

package wasm

import "unsafe"

// atomic compiles an atomic instruction, on a memory that other threads may
// use at once or not; false for those that wait and notify. The x86's loads
// and stores are in order but for a store and a load after it, so that a
// store is an exchange.
func (g *gen) atomic(in *instr) bool {
	sub := in.op - opAtomic
	size := atomicSize(sub)
	if size == 0 {
		return false
	}
	g.lea(true, rcx, g.addr(in.b, in.imm, int32(size)))
	m := xm(rcx, 0)
	if size > 1 {
		g.testImm(rcx, int32(size-1)) // the memory begins at a multiple of 8
		g.trapIf(ccNE, TrapUnalignedAtomic)
	}
	// op emits an instruction of the size: 0F, if two, and op, one less for
	// bytes.
	op := func(lock bool, r uint8, op ...byte) {
		if lock {
			g.raw(0xf0)
		}
		pre := byte(0)
		if size == 2 {
			pre = 0x66
		}
		if size == 1 {
			op[len(op)-1]--
		}
		g.ins(pre, size == 8, r, m, size == 1, op...)
	}
	// extend puts x, of the size, in register d
	extend := func(d uint8, x xop) {
		switch size {
		case 1:
			g.ins(0, false, d, x, true, 0x0f, 0xb6)
		case 2:
			g.ins(0, false, d, x, false, 0x0f, 0xb7)
		default:
			g.mov(size == 8, d, x)
		}
	}
	switch {
	case sub <= 0x16: // loads
		d := g.dest(in.a)
		extend(d, m)
		g.st64(in.a, d)
	case sub <= 0x1d: // stores
		g.ld64(rdx, in.c)
		op(false, rdx, 0x87) // xchg, which locks
	case sub > 0x47: // cmpxchg
		g.ld64(rax, in.b+1)
		g.ld64(rdx, in.b+2)
		extend(rax, xr(rax))
		op(true, rdx, 0x0f, 0xb1)
		g.st64(in.a, rax)
	default:
		k := (sub - 0x1e) / 7
		if k >= 2 && k <= 4 { // and, or, xor
			extend(rax, m)
			loop := g.pos()
			g.mov(true, rdx, xr(rax))
			g.alu([...]uint8{xAnd, xOr, xXor}[k-2], size == 8, rdx, g.src(in.c))
			op(true, rdx, 0x0f, 0xb1) // cmpxchg
			g.bind(g.jcc(ccNE), loop)
			g.st64(in.a, rax)
			break
		}
		g.ld64(rdx, in.c)
		switch k {
		case 1: // sub
			g.ins(0, true, 3, xr(rdx), false, 0xf7) // neg
			fallthrough
		case 0:
			op(true, rdx, 0x0f, 0xc1) // xadd
		default:
			op(false, rdx, 0x87)
		}
		if size < 4 {
			extend(rdx, xr(rdx))
		}
		g.st64(in.a, rdx)
	}
	return true
}

// refFunc compiles ref.func, of a function whose instance is held on to
// already.
func (g *gen) refFunc(pc int, in *instr) {
	slow, done := g.orHost(pc)
	g.mov(true, rax, ctxWord(ctxFuncs))
	g.mov(true, rax, xm(rax, int32(8*in.imm)))
	g.mov(true, rcx, fieldOf(rax, unsafe.Offsetof(Func{}.inst)))
	g.testReg(rcx)
	slow(ccE)
	g.ins(0, false, 7, fieldOf(rcx, unsafe.Offsetof(Instance{}.pinned)), false, 0x80) // cmp byte, 0
	g.raw(0)
	slow(ccE)
	g.st64(in.a, rax)
	done()
}
