//go:build linux || darwin || windows

package wasm

import "unsafe"

// atomic compiles an atomic instruction, on a memory that other threads may
// use at once or not; false for those that wait and notify. It uses the
// loads and stores that ARMv8.0 has for it: exclusive ones in a loop.
func (g *gen) atomic(in *instr) bool {
	sub := in.op - opAtomic
	size := atomicSize(sub)
	if size == 0 {
		return false
	}
	g.add(x16, xMem, g.ea(in.b, in.imm, size))
	log := uint32(0) // of the size
	for 1<<log < size {
		log++
	}
	if log > 0 {
		g.emit(0xf240001f | (log-1)<<10 | x16<<5) // tst x16, #size-1: the memory begins at a multiple of 8
		g.trapIf(aNE, TrapUnalignedAtomic)
	}
	wide := size == 8
	load := func(enc, t uint32) { g.emit(enc | log<<30 | x16<<5 | t) }
	switch {
	case sub <= 0x16: // loads
		d := g.dst(in.a, x1)
		load(0x08dffc00, d) // ldar
		g.st(in.a, d)
		return true
	case sub <= 0x1d: // stores
		load(0x089ffc00, g.use(x1, in.c)) // stlr
		return true
	}
	// x1 is the old value, w3 whether the new one was not stored
	const ldaxr, stlxr = 0x085ffc00, 0x0800fc00 | 3<<16
	if sub > 0x47 { // cmpxchg
		g.ld(x2, in.b+1)
		switch log {
		case 0:
			g.emit(0x53001c00 | x2<<5 | x2) // uxtb
		case 1:
			g.emit(0x53003c00 | x2<<5 | x2) // uxth
		case 2:
			g.movR(false, x2, x2)
		}
		v := g.use(x17, in.b+2)
		loop := g.pos()
		load(ldaxr, x1)
		g.cmp(true, x1, x2)
		other := g.bcond(aNE)
		load(stlxr, v)
		g.link(g.cbz(false, true, x3), loop)
		g.here(other)
		g.st(in.a, x1)
		return true
	}
	v := g.use(x17, in.c)
	loop := g.pos()
	load(ldaxr, x1)
	if k := (sub - 0x1e) / 7; k < 5 {
		ops := [...]uint32{0x0b000000, 0x4b000000, 0x0a000000, 0x2a000000, 0x4a000000} // add, sub, and, orr, eor
		g.emit(ops[k] | sf(wide) | v<<16 | x1<<5 | x2)
		load(stlxr, x2)
	} else {
		load(stlxr, v)
	}
	g.link(g.cbz(false, true, x3), loop)
	g.st(in.a, x1)
	return true
}

// refFunc compiles ref.func, of a function whose instance is held on to
// already.
func (g *gen) refFunc(pc int, in *instr) {
	slow, done := g.orHost(pc)
	g.ldr(x0, xCtx, 8*ctxFuncs)
	g.ldr(x0, x0, 8*in.imm)
	g.ldr(x1, x0, uint64(unsafe.Offsetof(Func{}.inst)))
	g.cmpImm(x1, 0)
	slow(aEQ)
	g.addImm(x1, x1, uint64(unsafe.Offsetof(Instance{}.pinned)))
	g.emit(0x39400000 | x1<<5 | x1) // ldrb
	g.cmpImm(x1, 0)
	slow(aEQ)
	g.st(in.a, x0)
	done()
}
