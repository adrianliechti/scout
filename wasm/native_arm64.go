//go:build linux || darwin || windows

package wasm

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"unsafe"
)

// The ARM64 code generator, as the x86-64 one (native_amd64.go): each
// instruction takes its operands from the registers that have them, or
// loads them from the frame (X23 + 8*slot), computes and writes its
// result. X19 is the thread's state block, X20 the instance's context, X21
// the memory's descriptor and X22 its base; X24 counts the fuel down. X0
// to X3, X16, X17 and V0 to V3, V16 are scratch; X18 and X28 (g) are never
// touched; the others but V31 are for values (regs.go). The encodings
// follow roomette's (internal/kernel/machine_arm64.go).
//
// A call pushes the caller's X20 and X23 as a pair; the callee pushes its
// return address (LR) in its prologue, in 16 bytes as the stack pointer
// stays aligned; an exit's stub does the same.

const (
	unwindRet    = 16
	unwindCtx    = 16
	unwindFP     = 24
	unwindResume = 16
)

const (
	xTS    uint32 = 19
	xCtx          = 20
	xMem          = 22
	xFrame        = 23
	xFuel         = 24
	x16           = 16
	x17           = 17
	xLR           = 30
	xSP           = 31 // as a base or for add; xzr elsewhere
	xZR           = 31
)

// ARM64 conditions.
type acond uint32

const (
	aEQ acond = iota
	aNE
	aHS
	aLO
	aMI
	aPL
	aVS
	aVC
	aHI
	aLS
	aGE
	aLT
	aGT
	aLE
)

var aIntConds = [...]acond{aEQ, aNE, aLT, aLO, aGT, aHI, aLE, aLS, aGE, aHS}

// aFloatConds are those of eq, ne, lt, gt, le, ge after fcmp: none holds
// for an unordered pair but ne.
var aFloatConds = [...]acond{aEQ, aNE, aMI, aGT, aLS, aGE}

// An a64 assembles ARM64 code; far makes its conditional branches reach
// as far as b does, as the opposite condition over a b.
type a64 struct {
	w   []uint32
	far bool
}

func (a *a64) emit(w uint32) { a.w = append(a.w, w) }
func (a *a64) pos() int      { return len(a.w) }

func sf(w64 bool) uint32 {
	if w64 {
		return 1 << 31
	}
	return 0
}

func (a *a64) movImm(d uint32, v uint64) {
	if v>>16 == 1<<48-1 {
		a.emit(0x92800000 | uint32(^v&0xffff)<<5 | d) // movn
		return
	}
	first := true
	for hw := uint32(0); hw < 4; hw++ {
		if part := uint32(v>>(16*hw)) & 0xffff; part != 0 {
			op := uint32(0xf2800000) // movk
			if first {
				op, first = 0xd2800000, false // movz
			}
			a.emit(op | hw<<21 | part<<5 | d)
		}
	}
	if first {
		a.emit(0xd2800000 | d)
	}
}

// addImm sets d = n + v (n may be SP); it may use X17.
func (a *a64) addImm(d, n uint32, v uint64) {
	if v>>24 != 0 {
		a.movImm(x17, v)
		a.emit(0x8b206000 | x17<<16 | n<<5 | d) // add d, n, x17, uxtx
		return
	}
	if hi := uint32(v >> 12); hi != 0 {
		a.emit(0x91400000 | hi<<10 | n<<5 | d)
		n = d
	}
	if lo := uint32(v & 0xfff); lo != 0 || v == 0 {
		a.emit(0x91000000 | lo<<10 | n<<5 | d)
	}
}

// ldr and str move 8 bytes at n + off; they may use X17.
func (a *a64) ldr(t, n uint32, off uint64) {
	if off%8 == 0 && off/8 < 4096 {
		a.emit(0xf9400000 | uint32(off/8)<<10 | n<<5 | t)
		return
	}
	a.addImm(x17, n, off)
	a.emit(0xf9400000 | x17<<5 | t)
}

func (a *a64) str(t, n uint32, off uint64) {
	if off%8 == 0 && off/8 < 4096 {
		a.emit(0xf9000000 | uint32(off/8)<<10 | n<<5 | t)
		return
	}
	a.addImm(x17, n, off)
	a.emit(0xf9000000 | x17<<5 | t)
}

func (a *a64) movR(w64 bool, d, s uint32) { a.emit(0x2a0003e0 | sf(w64) | s<<16 | d) }
func (a *a64) cmp(w64 bool, n, m uint32)  { a.emit(0x6b00001f | sf(w64) | m<<16 | n<<5) }
func (a *a64) cset(cc acond, d uint32)    { a.emit(0x1a9f07e0 | uint32(cc^1)<<12 | d) }
func (a *a64) ret()                       { a.emit(0xd65f03c0) }
func (a *a64) blr(n uint32)               { a.emit(0xd63f0000 | n<<5) }
func (a *a64) br(n uint32)                { a.emit(0xd61f0000 | n<<5) }
func (a *a64) brk()                       { a.emit(0xd4200000) }
func (a *a64) bcond(cc acond) int {
	if a.far {
		a.emit(0x54000000 | 2<<5 | uint32(cc^1)) // over the b
		return a.b()
	}
	a.emit(0x54000000 | uint32(cc))
	return a.pos() - 1
}

func (a *a64) b() int { a.emit(0x14000000); return a.pos() - 1 }

// cbz and cbnz branch on a register being zero.
func (a *a64) cbz(w64, nz bool, t uint32) int {
	op := uint32(0x34000000) | sf(w64)
	if nz {
		op |= 1 << 24
	}
	if a.far {
		a.emit(op ^ 1<<24 | 2<<5 | t) // over the b
		return a.b()
	}
	a.emit(op | t)
	return a.pos() - 1
}

var errFar = errors.New("wasm: a branch does not reach")

// link makes the branch at at reach target (in instructions).
func (a *a64) link(at, target int) {
	d := target - at
	switch w := a.w[at]; {
	case w&0x7c000000 == 0x14000000: // b, bl
		if d >= 1<<25 || d < -1<<25 {
			panic(errFar)
		}
		a.w[at] = w&^0x3ffffff | uint32(d)&0x3ffffff
	default: // b.cond, cbz, cbnz
		if d >= 1<<18 || d < -1<<18 {
			panic(errFar)
		}
		a.w[at] = w&^(0x7ffff<<5) | uint32(d)&0x7ffff<<5
	}
}

func (a *a64) here(at int) { a.link(at, a.pos()) }

func (a *a64) bytes() []byte {
	b := make([]byte, 4*len(a.w))
	for i, w := range a.w {
		binary.LittleEndian.PutUint32(b[4*i:], w)
	}
	return b
}

const (
	stpPre  = 0xa9bf0000 // stp xt, xt2, [sp, #-16]!
	ldpPost = 0xa8c10000 // ldp xt, xt2, [sp], #16
	movFrSP = 0x910003f0 // mov x16, sp
	movSPFr = 0x9100021f // mov sp, x16
	pushLR  = 0xf81f0ffe // str x30, [sp, #-16]!
	popLR   = 0xf84107fe // ldr x30, [sp], #16
)

func genStubs() (code []byte, at stubAt) {
	var a a64
	entry := a.pos()
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsGoSP)
	a.str(xLR, xTS, 8*tsGoLR)
	a.ldr(x16, xTS, 8*tsSP)
	a.emit(movSPFr)
	a.ldr(xCtx, xTS, 8*tsCtx)
	a.ldr(xMem, xCtx, 8*ctxMem)
	a.ldr(xFrame, xTS, 8*tsFP)
	a.ldr(xFuel, xTS, 8*tsFuel)
	a.ldr(x16, xTS, 8*tsTarget)
	a.blr(x16)
	at.entryRet = uintptr(4 * a.pos())
	a.str(xFuel, xTS, 8*tsFuel)
	a.movImm(x16, exitDone)
	a.str(x16, xTS, 8*tsExit)
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsSP)
	a.ldr(x16, xTS, 8*tsGoSP)
	a.emit(movSPFr)
	a.ldr(xLR, xTS, 8*tsGoLR)
	a.ret()

	at.exit = uintptr(4 * a.pos())
	a.emit(pushLR)
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsSP)
	a.str(xFrame, xTS, 8*tsFP)
	a.str(xCtx, xTS, 8*tsCtx)
	a.str(xFuel, xTS, 8*tsFuel)
	a.ldr(x16, xTS, 8*tsGoSP)
	a.emit(movSPFr)
	a.ldr(xLR, xTS, 8*tsGoLR)
	a.ret()

	at.resume = uintptr(4 * a.pos())
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsGoSP)
	a.str(xLR, xTS, 8*tsGoLR)
	a.ldr(x16, xTS, 8*tsSP)
	a.emit(movSPFr)
	a.ldr(xFrame, xTS, 8*tsFP)
	a.ldr(xCtx, xTS, 8*tsCtx)
	a.ldr(xFuel, xTS, 8*tsFuel)
	a.ldr(xMem, xCtx, 8*ctxMem)
	a.emit(popLR)
	a.ret()

	at.direct = uintptr(4 * a.pos())
	keep := [...][2]uint32{{xTS, xCtx}, {21, xMem}, {29, xLR}}
	for _, p := range keep {
		a.emit(stpPre | p[1]<<10 | xSP<<5 | p[0])
	}
	a.ldr(xTS, x0, 0)
	a.ldr(x1, x0, 8)
	a.str(x1, xTS, 8*tsCtx)
	a.ldr(x1, x0, 16)
	a.str(x1, xTS, 8*tsTarget)
	a.ldr(x1, xTS, 8*tsTop)
	a.str(x1, xTS, 8*tsFP)
	a.ldr(x1, xTS, 8*tsSP)
	a.str(x1, xTS, 8*tsRunSP)
	a.emit(0x94000000 | uint32(entry-a.pos())&0x3ffffff) // bl entry
	a.ldr(x0, xTS, 8*tsExit)
	for i := range keep {
		p := keep[len(keep)-1-i]
		a.emit(ldpPost | p[1]<<10 | xSP<<5 | p[0])
	}
	a.ret()

	at.entry = uintptr(4 * entry)
	at.move = uintptr(4 * a.pos())
	a.moveBytes()
	at.fill = uintptr(4 * a.pos())
	a.fillBytes()
	return a.bytes(), at
}

// Loads and stores with an offset from -256 to 255 of any alignment, and
// the ones of a pair of vectors that go on or back by 32.
const (
	ldurB    = 0x38400000
	ldurH    = 0x78400000
	ldurW    = 0xb8400000
	ldurX    = 0xf8400000
	ldurQ    = 0x3cc00000
	sturB    = 0x38000000
	sturH    = 0x78000000
	sturW    = 0xb8000000
	sturX    = 0xf8000000
	sturQ    = 0x3c800000
	ldpQPost = 0xacc10000
	stpQPost = 0xac810000
	ldpQPre  = 0xadff0000
	stpQPre  = 0xadbf0000
	ldpQ     = 0xad400000
	stpQ     = 0xad000000
	stpQ1    = 0xad3f0000 // at -32
	ldpQ1    = 0xad7f0000
)

// near emits such a load or store of register t at n + off.
func (a *a64) near(enc, t, n uint32, off int32) { a.emit(enc | uint32(off)&0x1ff<<12 | n<<5 | t) }

// pair emits one of vectors t and u.
func (a *a64) pair(enc, t, u, n uint32) { a.emit(enc | u<<10 | n<<5 | t) }

func (a *a64) cmpImm(n, v uint32)     { a.emit(0xf100001f | v<<10 | n<<5) }
func (a *a64) add(d, n, m uint32)     { a.emit(0x8b000000 | m<<16 | n<<5 | d) }
func (a *a64) subsImm(d, n, v uint32) { a.emit(0xf1000000 | v<<10 | n<<5 | d) }

// moveBytes makes the routine that copies X2 bytes from X1 to X0, which may
// overlap: it loads what it is going to write over first. It uses X3, X16,
// X17, V0, V1, V2 and V3 but for these three.
func (a *a64) moveBytes() {
	// two that overlap in the middle do for up to twice their size
	two := func(ld, st, t, u uint32, size int32) {
		a.near(ld, t, x1, 0)
		a.near(ld, u, x16, -size)
		a.near(st, t, x0, 0)
		a.near(st, u, x17, -size)
		a.ret()
	}
	a.add(x16, x1, x2)
	a.cmpImm(x2, 16)
	over16 := a.bcond(aHI)
	a.add(x17, x0, x2)
	a.cmpImm(x2, 8)
	under8 := a.bcond(aLO)
	a.near(ldurX, x3, x1, 0)
	a.near(ldurX, x16, x16, -8)
	a.near(sturX, x3, x0, 0)
	a.near(sturX, x16, x17, -8)
	a.ret()
	a.here(under8)
	a.cmpImm(x2, 4)
	under4 := a.bcond(aLO)
	a.near(ldurW, x3, x1, 0)
	a.near(ldurW, x16, x16, -4)
	a.near(sturW, x3, x0, 0)
	a.near(sturW, x16, x17, -4)
	a.ret()
	a.here(under4)
	none := a.cbz(true, false, x2)
	a.near(ldurB, x16, x16, -1)
	a.cmpImm(x2, 1)
	one := a.bcond(aEQ)
	a.near(ldurH, x3, x1, 0)
	a.near(sturH, x3, x0, 0)
	a.here(one)
	a.near(sturB, x16, x17, -1)
	a.here(none)
	a.ret()

	a.here(over16)
	a.add(x17, x0, x2)
	a.cmpImm(x2, 32)
	over32 := a.bcond(aHI)
	two(ldurQ, sturQ, 0, 1, 16)

	a.here(over32)
	a.emit(0xcb010003) // sub x3, x0, x1
	a.cmp(true, x3, x2)
	backward := a.bcond(aLO)
	a.pair(ldpQ1, 1, 2, x16)
	a.subsImm(x2, x2, 32)
	loop := a.pos()
	a.pair(ldpQPost, 0, 3, x1)
	a.pair(stpQPost, 0, 3, x0)
	a.subsImm(x2, x2, 32)
	a.link(a.bcond(aHI), loop)
	a.pair(stpQ1, 1, 2, x17)
	a.ret()

	a.here(backward)
	a.pair(ldpQ, 1, 2, x1)
	a.subsImm(x2, x2, 32)
	loop = a.pos()
	a.pair(ldpQPre, 0, 3, x16)
	a.pair(stpQPre, 0, 3, x17)
	a.subsImm(x2, x2, 32)
	a.link(a.bcond(aHI), loop)
	a.pair(stpQ, 1, 2, x0)
	a.ret()
}

// fillBytes makes the routine that sets X2 bytes at X0 to W1. It uses X3,
// X17 and V0 but for these three.
func (a *a64) fillBytes() {
	a.emit(0x4e010c00 | x1<<5) // dup v0.16b, w1
	a.add(x17, x0, x2)
	a.cmpImm(x2, 16)
	over16 := a.bcond(aHI)
	a.emit(0x9e660000 | x3) // fmov x3, d0
	a.cmpImm(x2, 8)
	under8 := a.bcond(aLO)
	a.near(sturX, x3, x0, 0)
	a.near(sturX, x3, x17, -8)
	a.ret()
	a.here(under8)
	a.cmpImm(x2, 4)
	under4 := a.bcond(aLO)
	a.near(sturW, x3, x0, 0)
	a.near(sturW, x3, x17, -4)
	a.ret()
	a.here(under4)
	loop := a.pos()
	none := a.cbz(true, false, x2)
	a.emit(0x38001400 | x0<<5 | x3) // strb w3, [x0], #1
	a.subsImm(x2, x2, 1)
	a.link(a.b(), loop)
	a.here(none)
	a.ret()

	a.here(over16)
	a.near(sturQ, 0, x17, -16)
	a.subsImm(x2, x2, 16)
	loop = a.pos()
	a.emit(0x3c810400 | x0<<5) // str q0, [x0], #16
	a.subsImm(x2, x2, 16)
	a.link(a.bcond(aHI), loop)
	a.ret()
}

type gen struct {
	a64
	fused struct { // the condition of the instruction at pc, in the flags
		pc int
		cc acond
	}
	m        *Module
	fn       *funcCode
	start    int
	pcOff    []uint32
	branches []struct{ at, pc int }
	tables   []struct{ at, base, pc int }
	calls    []struct{ at, fn int } // of the functions of the module's code
	traps    map[TrapCode][]int
	sites    []nsite
	regs
	cold  []coldExit
	outs  []int     // the jumps to them
	lists []heldReg // the registers they store and load
}

// A coldExit is code out of the way, after the function's: a jump to it
// leaves for the host in the middle of instruction pc, or for a call to the
// function in X16, and goes on at back.
type coldExit struct {
	kind        uint64
	pc, back    int
	outs        [2]int32 // in gen.outs
	store, load [2]int32 // in gen.lists
}

// slotRegs are the registers for integers, floatRegs those for floats and
// vectors.
var (
	slotRegs  = [...]uint32{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 21, 25, 26, 27}
	floatRegs = [...]uint32{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}
)

// An entry loads its slot and jumps there, and then has what the slot has at
// first: the function's number and a jump to the region's code that leaves
// for the host with it. The slot is the entry's end.
const (
	entryStep = 32
	entryRest = 8
	slotStep  = entryStep
)

// genHead makes the beginning of a region for n functions, but for their
// slots.
func genHead(n int, _ uintptr) ([]byte, codeHead) {
	var h codeHead
	g := &gen{}
	g.w = make([]uint32, 0, entryStep/4*n+16)
	g.emit(pushLR)
	g.emit(0xd3400000 | (64-40)<<16 | (63-40)<<10 | x17<<5 | x17) // lsl x17, x17, #40
	g.addImm(x17, x17, exitCompile)
	g.str(x17, xTS, 8*tsExit)
	g.ldr(x16, xTS, 8*tsExitFn)
	g.blr(x16)
	g.emit(popLR)
	g.ldr(x16, xTS, 8*tsTarget)
	g.br(x16)
	for g.pos()%8 != 0 {
		g.brk()
	}
	h.entries = 4 * g.pos()
	h.slots = h.entries + 24
	for i := range n {
		g.emit(0x58000000 | 24/4<<5 | x16) // ldr x16, slot
		g.br(x16)
		g.emit(0x52800000 | uint32(i)&0xffff<<5 | x17) // movz w17
		g.emit(0x72a00000 | uint32(i)>>16<<5 | x17)    // movk w17, lsl #16
		g.link(g.b(), 0)
		g.brk()
		g.emit(0)
		g.emit(0)
	}
	return g.bytes(), h
}

func newGen() *gen { return &gen{} }

// generate makes the code of fc, for place.
func (g *gen) generate(m *Module, fc *funcCode) {
	g.m = m
	g.w = g.w[:0]
	g.function(fc)
	g.m, g.fn = nil, nil
}

func (g *gen) size() int { return 4 * len(g.w) }

// place returns the code, of function i, as it is at off in region r.
func (g *gen) place(nc *nativeCode, r *codeRegion, i, off int) []byte {
	for _, c := range g.calls {
		at, ok := r.compiled(nc, c.fn)
		switch {
		case c.fn == i: // itself
			at = off
		case !ok:
			at = r.head.entries + entryStep*c.fn
		}
		g.link(c.at, (at-off)/4)
	}
	return g.bytes()
}

// callOwn records that the branch before is to function f of the module.
func (g *gen) callOwn(f int) {
	g.calls = append(g.calls, struct{ at, fn int }{g.pos() - 1, f - g.m.importedFuncs})
}

func (g *gen) site(pc int) {
	g.sites = append(g.sites, nsite{off: uint32(4 * (g.pos() - g.start)), pc: uint32(pc)})
}

// exitTo leaves for the host for instruction pc, which reads and writes
// the frame.
func (g *gen) exitTo(kind uint64, pc int) {
	g.flush()
	g.exit(kind, pc)
	if kind != exitThrow {
		g.loadAll(g.after())
	}
}

func (g *gen) exit(kind uint64, pc int) {
	g.movImm(x16, exitWord(kind, g.fn, pc))
	g.str(x16, xTS, 8*tsExit)
	g.ldr(x16, xTS, 8*tsExitFn)
	g.blr(x16)
	g.site(pc)
}

func (g *gen) loadAll(l []heldReg) {
	for _, h := range l {
		g.load(h)
	}
}

// flush stores the registers that may differ from the frame.
func (g *gen) flush() {
	for _, h := range g.unsaved() {
		g.store(h)
	}
}

// keep puts a list of registers in g.lists.
func (g *gen) keep(l []heldReg) [2]int32 {
	from := len(g.lists)
	g.lists = append(g.lists, l...)
	return [2]int32{int32(from), int32(len(g.lists))}
}

// orHost jumps at cc to code that has the host do instruction pc and goes
// on after it. The instruction must not have written its result yet, nor
// any register that has a slot. done is to be called at its end.
func (g *gen) orHost(pc int) (slow func(cc acond), done func()) {
	c := coldExit{kind: exitRare, pc: pc, store: g.keep(g.mayDiffer())}
	c.load = g.keep(g.after())
	c.outs[0] = int32(len(g.outs))
	return func(cc acond) { g.outs = append(g.outs, g.bcond(cc)) }, func() {
		c.back, c.outs[1] = g.pos(), int32(len(g.outs))
		g.cold = append(g.cold, c)
	}
}

// coldCode makes the code out of the way.
func (g *gen) coldCode() {
	for _, c := range g.cold {
		for _, at := range g.outs[c.outs[0]:c.outs[1]] {
			g.here(at)
		}
		for _, h := range g.lists[c.store[0]:c.store[1]] {
			g.store(h)
		}
		if c.kind == exitCall {
			g.str(x16, xTS, 8*tsArg) // whom: the index's slot is dead
		}
		g.exit(c.kind, c.pc)
		g.loadAll(g.lists[c.load[0]:c.load[1]])
		g.link(g.b(), c.back)
	}
}

func (g *gen) trapIf(cc acond, code TrapCode) {
	g.traps[code] = append(g.traps[code], g.bcond(cc))
}

func (g *gen) trapAlways(code TrapCode) {
	g.traps[code] = append(g.traps[code], g.b())
}

func (g *gen) trapCbz(w64, nz bool, r uint32, code TrapCode) {
	g.traps[code] = append(g.traps[code], g.cbz(w64, nz, r))
}

func (g *gen) branchTo(at, pc int) {
	g.branch(pc)
	g.branches = append(g.branches, struct{ at, pc int }{at, pc})
}

// fuel counts down the fuel, and leaves for the host when it is out, out
// of the way at the function's end; store and load are the registers to
// store before that and to load after it.
func (g *gen) fuel(pc int, store, load []heldReg) {
	c := coldExit{kind: exitCheck, pc: pc, store: g.keep(store), load: g.keep(load)}
	g.emit(0xf1000400 | xFuel<<5 | xFuel) // subs x24, x24, #1
	c.outs[0] = int32(len(g.outs))
	g.outs = append(g.outs, g.bcond(aEQ))
	c.back, c.outs[1] = g.pos(), int32(len(g.outs))
	g.cold = append(g.cold, c)
}

// alwaysFar makes every branch reach far (for tests).
var alwaysFar = false

// function compiles fc, again with branches that reach further if those
// of its code do not.
func (g *gen) function(fc *funcCode) {
	if !alwaysFar && g.compileFunc(fc) {
		return
	}
	g.w = g.w[:0]
	g.far = true
	defer func() { g.far = false }()
	g.compileFunc(fc)
}

// compileFunc compiles fc; false if a branch does not reach.
func (g *gen) compileFunc(fc *funcCode) (ok bool) {
	if !g.far {
		defer func() {
			if r := recover(); r != nil {
				if r != errFar {
					panic(r)
				}
				ok = false
			}
		}()
	}
	g.cold, g.outs, g.lists, g.calls = g.cold[:0], g.outs[:0], g.lists[:0], g.calls[:0]
	g.fn = fc
	g.fused.pc = -1
	g.start = g.pos()
	g.pcOff = resized(g.pcOff, len(fc.ins)+1)
	g.branches, g.tables, g.sites = nil, nil, nil
	g.traps = map[TrapCode][]int{}
	g.assign(g.m, fc, slotRegs[:], floatRegs[:], true)
	g.emit(pushLR)
	leaf := isLeaf(fc)
	if !leaf {
		g.fuel(0, nil, nil)
	}
	if !leaf || fc.frameSize > leafSlots {
		g.addImm(x16, xFrame, 8*uint64(fc.frameSize))
		g.ldr(x17, xTS, 8*tsStackEnd)
		g.cmp(true, x16, x17)
		g.trapIf(aHI, TrapStackExhausted)
	}
	if !leaf {
		g.emit(movFrSP)
		g.ldr(x17, xTS, 8*tsLimit)
		g.cmp(true, x16, x17)
		g.trapIf(aLO, TrapStackExhausted)
	}
	g.entry(fc, func(s uint32, p place, vec bool) {
		switch {
		case int(s) < fc.paramSlots:
			if p != nowhere {
				g.load(heldReg{s: s, r: p.reg(), kind: p.kind()})
			}
		case p == nowhere:
			g.str(xZR, xFrame, 8*uint64(s))
			if vec {
				g.str(xZR, xFrame, 8*uint64(s+1))
			}
		case p.kind() == kGP:
			g.movR(true, p.reg(), xZR)
		default:
			g.emit(0x6f00e400 | p.reg()) // movi v.2d, #0
		}
	})
	for pc := range fc.ins {
		g.step(fc, pc)
		if g.catches(pc) {
			g.flush()
		}
		g.pcOff[pc] = uint32(4 * (g.pos() - g.start))
		if g.catches(pc) {
			g.loadAll(g.before())
		}
		in := &fc.ins[pc]
		if g.catching(fc, in) {
			g.flush()
		}
		g.instr(pc, in)
	}
	g.pcOff[len(fc.ins)] = uint32(4 * (g.pos() - g.start))
	g.coldCode()
	// the traps of the function, near it
	for code, ats := range g.traps {
		stub := g.pos()
		g.movImm(x16, uint64(code))
		g.str(x16, xTS, 8*tsArg)
		g.movImm(x16, exitTrap)
		g.str(x16, xTS, 8*tsExit)
		g.ldr(x16, xTS, 8*tsExitFn)
		g.blr(x16)
		g.brk()
		for _, at := range ats {
			g.link(at, stub)
		}
	}
	for _, b := range g.branches {
		g.link(b.at, g.start+int(g.pcOff[b.pc])/4)
	}
	for _, t := range g.tables {
		g.w[t.at] = uint32(4*g.start + int(g.pcOff[t.pc]) - 4*t.base)
	}
	fc.pcOff = nil
	if len(fc.handlers) > 0 { // where catches go on
		fc.pcOff = slices.Clone(g.pcOff)
	}
	fc.sites = g.sites
	return true
}

const x0, x1, x2, x3 uint32 = 0, 1, 2, 3

// frameOp emits a load or store with an unsigned offset (enc, scaled by
// size) of register r and the frame at off.
func (g *gen) frameOp(enc, r uint32, off, size uint64) {
	if off%size == 0 && off/size < 4096 {
		g.emit(enc | uint32(off/size)<<10 | xFrame<<5 | r)
		return
	}
	g.addImm(x17, xFrame, off)
	g.emit(enc | x17<<5 | r)
}

// store writes a register that has a slot to the frame. An instruction that
// writes an f32 clears the rest of the register, so that the slot's upper
// half is zero.
func (g *gen) store(h heldReg) {
	off := 8 * uint64(h.s)
	switch h.kind {
	case kGP:
		g.str(h.r, xFrame, off)
	case kVec:
		g.frameQ(false, h.r, off)
	default:
		g.frameOp(0xfd000000, h.r, off, 8) // str d
	}
}

// load loads a register that has a slot from the frame.
func (g *gen) load(h heldReg) {
	off := 8 * uint64(h.s)
	switch h.kind {
	case kGP:
		g.ldr(h.r, xFrame, off)
	case kF64:
		g.frameOp(0xfd400000, h.r, off, 8) // ldr d
	case kF32:
		g.frameOp(0xbd400000, h.r, off, 4) // ldr s
	default:
		g.frameQ(true, h.r, off)
	}
}

// Operands. An instruction must read them all before it writes the
// register of its result, which one of them may have.

// use is the register that has integer slot s, or r, which it loads.
func (g *gen) use(r, s uint32) uint32 {
	if h, ok := g.reg(s); ok {
		return h
	}
	g.ld(r, s)
	return r
}

// dst is the general register to compute the result for slot a in: its own,
// or r.
func (g *gen) dst(a, r uint32) uint32 {
	if h, ok := g.regTo(a); ok {
		return h
	}
	return r
}

// ld puts slot s in register r.
func (g *gen) ld(r uint32, s uint32) {
	p := g.at(s)
	switch {
	case p == nowhere:
		g.ldr(r, xFrame, 8*uint64(s))
	case p.kind() == kF32:
		g.emit(0x1e260000 | p.reg()<<5 | r) // fmov w, s
	case p.kind() != kGP:
		g.emit(0x9e660000 | p.reg()<<5 | r) // fmov x, d
	case p.reg() != r:
		g.movR(true, r, p.reg())
	}
}

// st writes register r to slot s.
func (g *gen) st(s uint32, r uint32) {
	p := g.to(s)
	switch {
	case p == nowhere:
		g.str(r, xFrame, 8*uint64(s))
		return
	case p.kind() == kF32:
		g.emit(0x1e270000 | r<<5 | p.reg()) // fmov s, w
	case p.kind() != kGP:
		g.emit(0x9e670000 | r<<5 | p.reg()) // fmov d, x
	case p.reg() != r:
		g.movR(true, p.reg(), r)
	}
	g.wrote(s)
}

// fuse is the vector register that has float slot s, or v, which it loads.
func (g *gen) fuse(double bool, v, s uint32) uint32 {
	if h, ok := g.vreg(s); ok {
		return h
	}
	g.ldF(double, v, s)
	return v
}

// fdst is the vector register to compute the result for slot a in: its own,
// or V0.
func (g *gen) fdst(a uint32) uint32 {
	if h, ok := g.vregTo(a); ok {
		return h
	}
	return 0
}

// ldF puts slot s in V r as an f32 or an f64.
func (g *gen) ldF(double bool, r, s uint32) {
	p := g.at(s)
	switch {
	case p == nowhere:
		g.load(heldReg{s: s, r: r, kind: fkind(double)})
	case p.kind() != kGP:
		g.movF(double, r, p.reg())
	case double:
		g.emit(0x9e670000 | p.reg()<<5 | r) // fmov d, x
	default:
		g.emit(0x1e270000 | p.reg()<<5 | r) // fmov s, w
	}
}

func (g *gen) movF(double bool, d, s uint32) {
	if d != s {
		g.emit(0x1e204000 | ftype(double) | s<<5 | d) // fmov
	}
}

// stF writes V r, an f32 or an f64, to slot s.
func (g *gen) stF(double bool, s, r uint32) {
	p := g.to(s)
	switch {
	case p == nowhere:
		g.store(heldReg{s: s, r: r, kind: fkind(double)})
		return
	case p.kind() != kGP:
		g.movF(double, p.reg(), r)
	case double:
		g.emit(0x9e660000 | r<<5 | p.reg()) // fmov x, d
	default:
		g.emit(0x1e260000 | r<<5 | p.reg()) // fmov w, s
	}
	g.wrote(s)
}

// copySlot copies slot b, of 64 bits, to slot a.
func (g *gen) copySlot(a, b uint32) {
	d, s := g.to(a), g.at(b)
	switch {
	case d != nowhere && d.kind() == kGP:
		g.ld(d.reg(), b)
		g.wrote(a)
	case d != nowhere:
		g.ldF(d.kind() == kF64, d.reg(), b)
		g.wrote(a)
	case s == nowhere:
		g.ld(x0, b)
		g.st(a, x0)
	default:
		g.store(heldReg{s: a, r: s.reg(), kind: s.kind()})
	}
}

// toFrame writes values of types ts, at slots from src on, to the frame's
// slots from dst on, which are not above those.
func (g *gen) toFrame(dst, src uint32, ts []ValType) {
	for _, t := range ts {
		switch p := g.at(src); {
		case p != nowhere:
			g.store(heldReg{s: dst, r: p.reg(), kind: p.kind()})
		case dst == src:
		case t == V128:
			g.vld(0, src)
			g.store(heldReg{s: dst, r: 0, kind: kVec})
		default:
			g.ldr(x0, xFrame, 8*uint64(src))
			g.str(x0, xFrame, 8*uint64(dst))
		}
		dst += uint32(t.slots())
		src += uint32(t.slots())
	}
}

func fkind(double bool) uint8 {
	if double {
		return kF64
	}
	return kF32
}

func ftype(double bool) uint32 {
	if double {
		return 1 << 22
	}
	return 0
}

// setTo puts condition cc in slot a, or leaves it to the next instruction.
func (g *gen) setTo(a uint32, cc acond) {
	if g.fuses(g.fn, g.pc, a, true) {
		g.fused.pc, g.fused.cc = g.pc+1, cc
		return
	}
	d := g.dst(a, x0)
	g.cset(cc, d)
	g.st(a, d)
}

// condition is that of the select at hand, which is of slot s.
func (g *gen) condition(s uint32) acond {
	if g.fused.pc == g.pc {
		return g.fused.cc
	}
	g.emit(0x7100001f | g.use(x2, s)<<5) // cmp w, #0
	return aNE
}

func (g *gen) instr(pc int, in *instr) {
	switch op := in.op; {
	case (op == opConst || op == opConst128 || op == opCopy || op == opCopy2 || op == opGlobalGet) && g.dead(pc, in.a):
	case op == opUnreachable:
		g.trapAlways(TrapUnreachable)
	case op == opJmp:
		g.branchTo(g.b(), int(in.imm))
	case (op == opBrIf || op == opBrIfNot) && g.fused.pc == pc:
		cc := g.fused.cc
		if op == opBrIfNot {
			cc ^= 1
		}
		g.branchTo(g.bcond(cc), int(in.imm))
	case op >= opBrTest && op < opBrTest+8:
		how, wide := op-opBrTest, op&tst64 != 0
		x := g.use(x0, in.b)
		y := uint32(x1)
		if how&tstImm != 0 {
			g.movImm(x1, uint64(int32(in.c)))
		} else {
			y = g.use(x1, in.c)
		}
		g.emit(0x6a00001f | sf(wide) | y<<16 | x<<5) // tst x, y
		cc := aNE
		if how&tstZero != 0 {
			cc = aEQ
		}
		g.branchTo(g.bcond(cc), int(in.imm))
	case op == opBrIf, op == opBrIfNot, op == opBrIfZero64, op == opBrIfNonZero64:
		x := g.use(x0, in.b)
		wide := op == opBrIfZero64 || op == opBrIfNonZero64
		g.branchTo(g.cbz(wide, op == opBrIf || op == opBrIfNonZero64, x), int(in.imm))
	case op >= opBrCmp && op < opBrCmp+10:
		g.cmp(false, g.use(x0, in.b), g.use(x1, in.c))
		g.branchTo(g.bcond(aIntConds[op-opBrCmp]), int(in.imm))
	case op >= opBrCmpI && op < opBrCmpI+10:
		x := g.use(x0, in.b)
		if in.c < 4096 {
			g.emit(0x7100001f | in.c<<10 | x<<5) // cmp w, #c
		} else {
			g.movImm(x1, uint64(in.c))
			g.cmp(false, x, x1)
		}
		g.branchTo(g.bcond(aIntConds[op-opBrCmpI]), int(in.imm))
	case op >= opBrCmp64 && op < opBrCmp64+10:
		g.cmp(true, g.use(x0, in.b), g.use(x1, in.c))
		g.branchTo(g.bcond(aIntConds[op-opBrCmp64]), int(in.imm))
	case op >= opBrCmp64I && op < opBrCmp64I+10:
		x := g.use(x0, in.b)
		if in.c < 4096 {
			g.emit(0xf100001f | in.c<<10 | x<<5) // cmp x, #c
		} else {
			g.movImm(x1, uint64(int32(in.c)))
			g.cmp(true, x, x1)
		}
		g.branchTo(g.bcond(aIntConds[op-opBrCmp64I]), int(in.imm))
	case op == opBrTable:
		tab := g.fn.brTables[in.imm]
		g.ld(x0, in.b)
		g.movImm(x17, uint64(len(tab)-1))
		g.cmp(false, x0, x17)
		g.emit(0x1a800000 | x17<<16 | uint32(aLO)<<12 | x0<<5 | x17) // csel w17, w0, w17, lo
		g.emit(0x10000090)                                           // adr x16, the table
		g.emit(0xb8b15a11)                                           // ldrsw x17, [x16, w17, uxtw #2]
		g.emit(0x8b110210)                                           // add x16, x16, x17
		g.br(x16)
		base := g.pos()
		for _, t := range tab {
			g.branch(int(t))
			g.tables = append(g.tables, struct{ at, base, pc int }{g.pos(), base, int(t)})
			g.emit(0)
		}
	case op == opCheck:
		g.fuel(pc, g.mayDiffer(), nil)
		g.cold[len(g.cold)-1].load = g.keep(g.after())
	case op == opReturn:
		g.toFrame(0, in.b, g.fn.typ.Results)
		g.emit(popLR)
		g.ret()
	case op == opCall, op == opReturnCall:
		tail := op == opReturnCall
		f := int(in.imm)
		g.flush()
		if f >= g.m.importedFuncs {
			if tail {
				g.toFrame(0, in.a, g.m.funcType(uint32(f)).Params)
				g.emit(popLR)
				g.b()
				g.callOwn(f)
				return
			}
			g.emit(stpPre | xFrame<<10 | xSP<<5 | xCtx)
			g.addImm(xFrame, xFrame, 8*uint64(in.a))
			g.emit(0x94000000) // bl
			g.callOwn(f)
			g.site(pc)
			g.emit(ldpPost | xFrame<<10 | xSP<<5 | xCtx)
			g.ldr(xMem, xCtx, 8*ctxMem)
			g.loadAll(g.after())
			return
		}
		g.ldr(x16, xCtx, 8*ctxFuncs)
		g.ldr(x16, x16, 8*uint64(f))
		g.callFunc(pc, in, tail)
	case op == opCallIndirect, op == opReturnCallIndirect:
		g.flush()
		g.ld(x0, in.b)
		g.movR(false, x0, x0)
		g.ldr(x16, xCtx, 8*ctxTables)
		g.ldr(x16, x16, 8*uint64(in.c))
		g.ldr(x17, x16, uint64(unsafe.Offsetof(Table{}.funcs)+8))
		g.cmp(true, x0, x17)
		g.trapIf(aHS, TrapTableOutOfBounds)
		g.ldr(x16, x16, uint64(unsafe.Offsetof(Table{}.funcs)))
		g.emit(0xf8607800 | x0<<16 | x16<<5 | x16) // ldr x16, [x16, x0, lsl #3]
		g.trapCbz(true, false, x16, TrapIndirectCallNull)
		g.funcCheck(typeAt(uint32(in.imm)))
		g.callFunc(pc, in, op == opReturnCallIndirect)
	case op == opCallRef, op == opReturnCallRef:
		g.flush()
		g.ld(x16, in.b)
		g.trapCbz(true, false, x16, TrapNullReference)
		g.callFunc(pc, in, op == opReturnCallRef)
	case op == opMemoryCopy:
		g.ld(x0, in.a)
		g.ld(x1, in.b)
		g.ld(x2, in.c)
		g.movR(false, x2, x2)
		g.within(x0, x2)
		g.within(x1, x2)
		g.ldr(x16, xTS, 8*tsMove)
		g.blr(x16)
	case op == opMemoryFill:
		g.ld(x0, in.a)
		g.ld(x1, in.b)
		g.ld(x2, in.c)
		g.movR(false, x2, x2)
		g.within(x0, x2)
		g.ldr(x16, xTS, 8*tsFill)
		g.blr(x16)
	case op >= opStructNew:
		if !g.gc(pc, in) {
			g.exitTo(exitRare, pc)
		}
	case op == opThrow, op == opThrowRef, op == opRethrow:
		g.exitTo(exitThrow, pc)
		g.brk()
	case op == opConst:
		if in.imm == 0 {
			if v, ok := g.vregTo(in.a); ok {
				g.emit(0x6f00e400 | v) // movi v.2d, #0
				g.wrote(in.a)
				break
			}
		}
		d := g.dst(in.a, x0)
		g.movImm(d, in.imm)
		g.st(in.a, d)
	case op == opConst128:
		d := g.fdst(in.a)
		g.vconst(d, g.fn.consts[in.imm], g.fn.consts[in.imm+1])
		g.vst(in.a, d)
	case op == opCopy:
		g.copySlot(in.a, in.b)
	case op == opCopy2:
		g.vst(in.a, g.vuse(0, in.b))
	case op == opSelect:
		cc := uint32(g.condition(uint32(in.imm)))
		if p := g.to(in.a); p != nowhere && p.kind() != kGP {
			double := p.kind() == kF64
			x, y := g.fuse(double, 0, in.b), g.fuse(double, 1, in.c)
			g.emit(0x1e200c00 | ftype(double) | y<<16 | cc<<12 | x<<5 | p.reg()) // fcsel
			g.wrote(in.a)
			break
		}
		x, y, d := g.use(x0, in.b), g.use(x1, in.c), g.dst(in.a, x0)
		g.emit(0x9a800000 | y<<16 | cc<<12 | x<<5 | d) // csel d, x, y, cc
		g.st(in.a, d)
	case op == opSelect2:
		g.emit(0xda9f03e0 | uint32(g.condition(uint32(in.imm))^1)<<12 | x2) // csetm x2, cc
		g.v3(nDUP|8<<16, 2, x2, 0)                                          // dup v2.2d, x2
		g.v3(nBSL, 2, g.vuse(0, in.b), g.vuse(1, in.c))
		g.vst(in.a, 2)
	case op == opGlobalGet:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		if p := g.to(in.a); p != nowhere && p.kind() != kGP {
			enc := uint32(0xbd400000) // ldr s
			if p.kind() == kF64 {
				enc = 0xfd400000
			}
			g.emit(enc | x16<<5 | p.reg())
			g.wrote(in.a)
			break
		}
		d := g.dst(in.a, x0)
		g.ldr(d, x16, 0)
		g.st(in.a, d)
	case op == opGlobalSet:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		g.str(g.use(x0, in.b), x16, 0)
	case op == opGlobalGet2:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		d := g.fdst(in.a)
		g.emit(0x3dc00000 | x16<<5 | d) // ldr q
		g.vst(in.a, d)
	case op == opGlobalSet2:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		g.emit(0x3d800000 | x16<<5 | g.vuse(0, in.b)) // str q
	case op == opRefIsNull:
		g.emit(0xf100001f | g.use(x0, in.b)<<5) // cmp x, #0
		g.setTo(in.a, aEQ)
	case op == opWrap:
		d := g.dst(in.a, x0)
		g.movR(false, d, g.use(x0, in.b))
		g.st(in.a, d)
	case op >= opNum+0x28 && op <= opNum+0x3e:
		g.access(in, byte(op-opNum))
	case op == opNum+0x3f: // memory.size
		d := g.dst(in.a, x0)
		g.ldr(d, xCtx, 8*ctxMemLen)
		g.emit(0xd340fc00 | 16<<16 | d<<5 | d) // lsr d, d, #16
		g.st(in.a, d)
	case op >= opNum+0x45 && op <= opNum+0xc4, op >= opImm && op < opImm+0x100, op >= opFC && op <= opFC+7:
		if !g.numeric(in) {
			g.exitTo(exitRare, pc)
		}
	case op == opRefFunc:
		g.refFunc(pc, in)
	case op >= opAtomic && op < opStructNew:
		if !g.atomic(in) {
			g.exitTo(exitRare, pc)
		}
	case op >= opSIMD && op < opSIMD+0x100:
		if !g.simd(in) {
			g.exitTo(exitRare, pc)
		}
	default:
		g.exitTo(exitRare, pc)
	}
}

// callFunc calls the function at X16, as callFunc of amd64.
func (g *gen) callFunc(pc int, in *instr, tail bool) {
	g.ldr(x17, x16, uint64(unsafe.Offsetof(Func{}.native)))
	slow := g.cbz(true, false, x17)
	if tail {
		ft := g.fnType(in)
		g.toFrame(0, in.a, ft.Params)
		g.ldr(x17, x16, uint64(unsafe.Offsetof(Func{}.native))) // which toFrame may have used
		g.ldr(xCtx, x16, uint64(unsafe.Offsetof(Func{}.nctx)))
		g.ldr(xMem, xCtx, 8*ctxMem)
		g.emit(popLR)
		g.br(x17)
		g.here(slow)
		g.str(x16, xTS, 8*tsArg)
		g.exit(exitCall, pc)
		for i := range uint32(slotCount(ft.Results)) { // the host put them where the arguments were
			g.ldr(x0, xFrame, 8*uint64(in.a+i))
			g.str(x0, xFrame, 8*uint64(i))
		}
		g.emit(popLR)
		g.ret()
		return
	}
	g.emit(stpPre | xFrame<<10 | xSP<<5 | xCtx)
	g.ldr(xCtx, x16, uint64(unsafe.Offsetof(Func{}.nctx)))
	g.ldr(xMem, xCtx, 8*ctxMem)
	if 8*in.a < 4096 {
		g.emit(0x91000000 | (8*in.a)<<10 | xFrame<<5 | xFrame) // add x23, x23, #8a
	} else {
		g.movImm(x16, 8*uint64(in.a))
		g.emit(0x8b000000 | x16<<16 | xFrame<<5 | xFrame) // add x23, x23, x16
	}
	g.blr(x17)
	g.site(pc)
	g.emit(ldpPost | xFrame<<10 | xSP<<5 | xCtx)
	g.ldr(xMem, xCtx, 8*ctxMem)
	n := int32(len(g.outs))
	g.outs = append(g.outs, slow)
	g.cold = append(g.cold, coldExit{kind: exitCall, pc: pc, back: g.pos(), outs: [2]int32{n, n + 1}})
	g.loadAll(g.after())
}

func (g *gen) fnType(in *instr) *FuncType {
	if in.op == opCall || in.op == opReturnCall {
		return g.m.funcType(uint32(in.imm))
	}
	return typeOf(uint32(in.imm))
}

// within makes the memory's address in r one of the machine's; it traps
// unless n bytes are there. It uses X3 and X17.
func (g *gen) within(r, n uint32) {
	g.movR(false, r, r)
	g.add(x3, r, n)
	g.ldr(x17, xCtx, 8*ctxMemLen)
	g.cmp(true, x3, x17)
	g.trapIf(aHI, TrapMemoryOutOfBounds)
	g.add(r, r, xMem)
}

// ea is a register, X0, X1 or a slot's, with the address of an access of
// size bytes at the address in slot b plus off; it traps if that is beyond
// the memory.
func (g *gen) ea(b uint32, off, size uint64) uint32 {
	known := g.knows(g.fn, b, off+size)
	x := uint32(x1)
	switch {
	case b == g.fn.zero:
		g.movImm(x1, off)
	case off == 0:
		x = g.use(x0, b)
	case off < 4096:
		g.emit(0x91000000 | uint32(off)<<10 | g.use(x0, b)<<5 | x1) // add x1, x, #off
	default:
		g.movImm(x1, off)
		g.emit(0x8b000000 | g.use(x0, b)<<16 | x1<<5 | x1) // add x1, x1, x
	}
	if !known {
		g.emit(0x91000000 | uint32(size)<<10 | x<<5 | x2) // add x2, x, #size
		g.ldr(x3, xCtx, 8*ctxMemLen)
		g.cmp(true, x2, x3)
		g.trapIf(aHI, TrapMemoryOutOfBounds)
	}
	return x
}

// access compiles a load or a store.
func (g *gen) access(in *instr, op byte) {
	sizes := [...]uint64{4, 8, 4, 8, 1, 1, 2, 2, 1, 1, 2, 2, 4, 4, 4, 8, 4, 8, 1, 2, 1, 2, 4}
	x := g.ea(in.b, in.imm, sizes[op-0x28])
	// size<<30, opc<<22 of the register-offset forms
	kinds := [...]uint32{
		2<<30 | 1<<22, 3<<30 | 1<<22, 2<<30 | 1<<22, 3<<30 | 1<<22,
		0<<30 | 3<<22, 0<<30 | 1<<22, 1<<30 | 3<<22, 1<<30 | 1<<22,
		0<<30 | 2<<22, 0<<30 | 1<<22, 1<<30 | 2<<22, 1<<30 | 1<<22,
		2<<30 | 2<<22, 2<<30 | 1<<22,
		2 << 30, 3 << 30, 2 << 30, 3 << 30, 0, 1 << 30,
		0, 1 << 30, 2 << 30,
	}
	switch op {
	case 0x2a, 0x2b: // to the float's vector register
		v := g.fdst(in.a)
		g.emit([2]uint32{0xbc606800, 0xfc606800}[op-0x2a] | x<<16 | xMem<<5 | v) // ldr s, d
		g.stF(op == 0x2b, in.a, v)
		return
	case 0x38, 0x39: // from it
		if v, ok := g.vreg(in.c); ok {
			g.emit([2]uint32{0xbc206800, 0xfc206800}[op-0x38] | x<<16 | xMem<<5 | v) // str s, d
			return
		}
	}
	enc := 0x38200800 | kinds[op-0x28] | x<<16 | 3<<13 | xMem<<5
	if op >= 0x36 {
		g.emit(enc | g.use(x2, in.c))
		return
	}
	d := g.dst(in.a, x0)
	g.emit(enc | d)
	g.st(in.a, d)
}

func (g *gen) numeric(in *instr) bool {
	op := in.op
	if op >= opFC && op <= opFC+7 {
		sub := uint32(op - opFC)
		double := sub&2 != 0
		d := g.dst(in.a, x0)
		enc := uint32(0x1e380000) // fcvtzs
		if sub&1 != 0 {
			enc = 0x1e390000 // fcvtzu
		}
		g.emit(enc | sf(sub >= 4) | ftype(double) | g.fuse(double, 0, in.b)<<5 | d)
		g.st(in.a, d)
		return true
	}
	imm := op >= opImm && op < opImm+0x100
	var w byte
	if imm {
		w = byte(op - opImm)
	} else {
		w = byte(op - opNum)
	}
	// the second operand, in X1 if it is a constant
	second := func() uint32 {
		if imm {
			g.movImm(x1, in.imm)
			return x1
		}
		return g.use(x1, in.c)
	}
	d := g.dst(in.a, x0)
	switch {
	case w == 0x45 || w == 0x50:
		g.emit(0x7100001f | sf(w == 0x50) | g.use(x0, in.b)<<5)
		g.setTo(in.a, aEQ)
	case w >= 0x46 && w <= 0x4f || w >= 0x51 && w <= 0x5a:
		wide := w >= 0x51
		k := w - 0x46
		if wide {
			k = w - 0x51
		}
		b := g.use(x0, in.b)
		if imm && in.imm < 4096 {
			g.emit(0x7100001f | sf(wide) | uint32(in.imm)<<10 | b<<5) // cmp b, #imm
		} else {
			g.cmp(wide, b, second())
		}
		g.setTo(in.a, aIntConds[k])
	case w >= 0x5b && w <= 0x66:
		double := w >= 0x61
		k := w - 0x5b
		if double {
			k = w - 0x61
		}
		x, y := g.fuse(double, 0, in.b), g.fuse(double, 1, in.c)
		g.emit(0x1e202000 | ftype(double) | y<<16 | x<<5) // fcmp x, y
		g.setTo(in.a, aFloatConds[k])
	case w == 0x67 || w == 0x79:
		g.emit(0x5ac01000 | sf(w == 0x79) | g.use(x0, in.b)<<5 | d) // clz
		g.st(in.a, d)
	case w == 0x68 || w == 0x7a:
		g.emit(0x5ac00000 | sf(w == 0x7a) | g.use(x0, in.b)<<5 | x0) // rbit
		g.emit(0x5ac01000 | sf(w == 0x7a) | x0<<5 | d)               // clz
		g.st(in.a, d)
	case w == 0x69 || w == 0x7b:
		g.ld(x0, in.b)
		if w == 0x69 {
			g.movR(false, x0, x0)
		}
		g.emit(0x9e670010) // fmov d16, x0
		g.emit(0x0e205a10) // cnt v16.8b, v16.8b
		g.emit(0x0e31ba10) // addv b16, v16.8b
		g.emit(0x1e260200) // fmov w0, s16
		g.st(in.a, x0)
	case w >= 0x6a && w <= 0x78 || w >= 0x7c && w <= 0x8a:
		wide := w >= 0x7c
		k := w
		if wide {
			k = w - 0x7c + 0x6a
		}
		s := sf(wide)
		b := g.use(x0, in.b)
		if k == 0x6a || k == 0x6b { // add, sub of a small constant
			v := int64(in.imm)
			if !wide {
				v = int64(int32(in.imm))
			}
			if k == 0x6b {
				v = -v
			}
			if imm && v > -4096 && v < 4096 {
				if v >= 0 {
					g.emit(0x11000000 | s | uint32(v)<<10 | b<<5 | d) // add d, b, #v
				} else {
					g.emit(0x51000000 | s | uint32(-v)<<10 | b<<5 | d) // sub d, b, #-v
				}
				g.st(in.a, d)
				break
			}
		}
		c := second()
		rrr := c<<16 | b<<5 | d
		switch k {
		case 0x6a:
			g.emit(0x0b000000 | s | rrr)
		case 0x6b:
			g.emit(0x4b000000 | s | rrr)
		case 0x6c:
			g.emit(0x1b007c00 | s | rrr)
		case 0x6d, 0x6e, 0x6f, 0x70:
			code := TrapDivByZero
			if k >= 0x6f {
				code = TrapRemByZero
			}
			g.trapCbz(wide, false, c, code)
			if k == 0x6d {
				// the one quotient that does not fit: the least number by -1
				g.emit(0x3100041f | s | c<<5) // cmn c, #1
				over := g.bcond(aNE)
				g.emit(0x7100041f | s | b<<5) // cmp b, #1
				g.trapIf(aVS, TrapIntOverflow)
				g.here(over)
			}
			div := uint32(0x1ac00800) // udiv
			if k == 0x6d || k == 0x6f {
				div = 0x1ac00c00 // sdiv
			}
			if k <= 0x6e {
				g.emit(div | s | rrr)
			} else {
				g.emit(div | s | c<<16 | b<<5 | x2)
				g.emit(0x1b008000 | s | c<<16 | b<<10 | x2<<5 | d) // msub d, x2, c, b
			}
		case 0x71:
			g.emit(0x0a000000 | s | rrr)
		case 0x72:
			g.emit(0x2a000000 | s | rrr)
		case 0x73:
			g.emit(0x4a000000 | s | rrr)
		case 0x74:
			g.emit(0x1ac02000 | s | rrr)
		case 0x75:
			g.emit(0x1ac02800 | s | rrr)
		case 0x76:
			g.emit(0x1ac02400 | s | rrr)
		case 0x77: // rotl: to the right by the opposite
			g.emit(0x4b0003e0 | c<<16 | x2)
			g.emit(0x1ac02c00 | s | x2<<16 | b<<5 | d)
		case 0x78:
			g.emit(0x1ac02c00 | s | rrr)
		}
		g.st(in.a, d)
	case w >= 0x8b && w <= 0xa6:
		return g.floatOp(in, w)
	default:
		return g.convert(in, w)
	}
	return true
}

func (g *gen) floatOp(in *instr, w byte) bool {
	double := w >= 0x99
	k := w - 0x8b
	if double {
		k = w - 0x99
	}
	t := ftype(double)
	d := g.fdst(in.a)
	switch k {
	case 0, 1, 2, 3, 4, 5, 6: // abs neg ceil floor trunc nearest sqrt
		enc := [...]uint32{0x1e20c000, 0x1e214000, 0x1e24c000, 0x1e254000, 0x1e25c000, 0x1e244000, 0x1e21c000}[k]
		g.emit(enc | t | g.fuse(double, 0, in.b)<<5 | d)
	case 13: // copysign: the sign's bit of the other
		if double {
			g.movImm(x16, 1<<63)
		} else {
			g.movImm(x16, 1<<31)
		}
		g.emit(0x9e670000 | x16<<5 | 2) // fmov d2, x16
		y := g.fuse(double, 1, in.c)
		g.ldF(double, 0, in.b)
		g.v3(nBIT, 0, y, 2)
		d = 0
	default: // add sub mul div min max
		x, y := g.fuse(double, 0, in.b), g.fuse(double, 1, in.c)
		enc := [...]uint32{0x1e202800, 0x1e203800, 0x1e200800, 0x1e201800, 0x1e205800, 0x1e204800}[k-7]
		g.emit(enc | t | y<<16 | x<<5 | d)
	}
	g.stF(double, in.a, d)
	return true
}

// fbound compares V0, an f64, with constant v.
func (g *gen) fbound(v float64) {
	g.movImm(x16, math.Float64bits(v))
	g.emit(0x9e670000 | x16<<5 | 1)   // fmov d1, x16
	g.emit(0x1e602000 | 1<<16 | 0<<5) // fcmp d0, d1
}

func (g *gen) convert(in *instr, w byte) bool {
	switch w {
	case 0xa8, 0xa9, 0xaa, 0xab, 0xae, 0xaf, 0xb0, 0xb1: // trapping truncations
		single := w == 0xa8 || w == 0xa9 || w == 0xae || w == 0xaf
		g.ldF(!single, 0, in.b)
		if single {
			g.emit(0x1e22c000) // fcvt d0, s0
		}
		g.emit(0x1e602000) // fcmp d0, d0
		g.trapIf(aVS, TrapInvalidConversion)
		var lo, hi float64
		loCC := aLS
		switch w {
		case 0xa8, 0xaa:
			lo, hi = -2147483649, 2147483648
		case 0xa9, 0xab:
			lo, hi = -1, 4294967296
		case 0xae, 0xb0:
			lo, hi, loCC = -9223372036854775808, 9223372036854775808, aMI
		default:
			lo, hi = -1, 18446744073709551616
		}
		g.fbound(lo)
		g.trapIf(loCC, TrapInvalidConversion)
		g.fbound(hi)
		g.trapIf(aGE, TrapInvalidConversion)
		unsigned := w == 0xa9 || w == 0xab || w == 0xaf || w == 0xb1
		wide := w >= 0xae
		enc := uint32(0x1e780000) // fcvtzs from d
		if unsigned {
			enc = 0x1e790000
		}
		g.emit(enc | sf(wide) | 0<<5 | x0)
		g.st(in.a, x0)
	case 0xac, 0xc0, 0xc1, 0xc2, 0xc3, 0xc4: // sign extensions
		enc := uint32(0x93407c00) // sxtw
		if w != 0xac && w != 0xc4 {
			enc = [...]uint32{0x13001c00, 0x13003c00, 0x93401c00, 0x93403c00}[w-0xc0]
		}
		d := g.dst(in.a, x0)
		g.emit(enc | g.use(x0, in.b)<<5 | d)
		g.st(in.a, d)
	case 0xb2, 0xb3, 0xb4, 0xb5, 0xb7, 0xb8, 0xb9, 0xba: // to float
		double := w >= 0xb7
		k := w - 0xb2
		if double {
			k = w - 0xb7
		}
		enc := uint32(0x1e220000) // scvtf
		if k&1 != 0 {
			enc = 0x1e230000 // ucvtf
		}
		d := g.fdst(in.a)
		g.emit(enc | sf(k >= 2) | ftype(double) | g.use(x0, in.b)<<5 | d)
		g.stF(double, in.a, d)
	case 0xb6: // demote
		d := g.fdst(in.a)
		g.emit(0x1e624000 | g.fuse(true, 0, in.b)<<5 | d)
		g.stF(false, in.a, d)
	case 0xbc, 0xbd, 0xbe, 0xbf: // reinterpretations
		g.copySlot(in.a, in.b)
	case 0xbb: // promote
		d := g.fdst(in.a)
		g.emit(0x1e22c000 | g.fuse(false, 0, in.b)<<5 | d)
		g.stF(true, in.a, d)
	default:
		return false
	}
	return true
}
