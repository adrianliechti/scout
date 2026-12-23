//go:build linux || darwin || windows

package wasm

import (
	"encoding/binary"
	"math"
	"slices"
	"unsafe"

	"golang.org/x/sys/cpu"
)

// The x86-64 code generator. Each instruction (ops.go) becomes a few
// machine instructions that read its operands from the frame (RBP + 8*slot)
// or from the registers that hold slots, and write its result there. R12
// is the thread's state block, R15 the instance's context, R13 the
// memory's descriptor and R14 its base, which the code loads again after
// every call. RBX counts the fuel down. The other registers are for values
// (regs.go) but for RAX, RCX, RDX and XMM0 to XMM5, which are scratch; a
// function without vector instructions uses XMM0 and XMM1 alone.
//
// Every access of the memory is checked: its end against the length in
// the descriptor, which for a shared memory another goroutine may change.

// Where a function's caller's frame and context are, from where its
// return address is, and how far below that its caller resumes.
const (
	unwindRet    = 8
	unwindFP     = 8
	unwindCtx    = 16
	unwindResume = 16
)

var (
	hasPOPCNT = cpu.X86.HasPOPCNT
	hasSSE41  = cpu.X86.HasSSE41
	hasAVX    = cpu.X86.HasAVX
	hasBMI    = cpu.X86.HasBMI1 && cpu.X86.HasBMI2 && hasAVX
)

func slot(s uint32) xop                { return xm(rbp, int32(8*s)) }
func tsWord(i int) xop                 { return xm(r12, int32(8*i)) }
func ctxWord(i int) xop                { return xm(r15, int32(8*i)) }
func memAt(index uint8) xop            { return xmi(r14, index, 0, 0) }
func fieldOf(r uint8, off uintptr) xop { return xm(r, int32(off)) }

// genStubs makes the code that all compiled code shares.
func genStubs() (code []byte, at stubAt) {
	var a x86
	entry := a.pos()
	a.movTo(true, tsWord(tsGoSP), rsp)
	a.mov(true, rsp, tsWord(tsSP))
	a.mov(true, r15, tsWord(tsCtx))
	a.mov(true, r14, ctxWord(ctxMem))
	a.mov(true, rbp, tsWord(tsFP))
	a.mov(true, rbx, tsWord(tsFuel))
	a.ins(0, false, 2, tsWord(tsTarget), false, 0xff) // call [r12+tsTarget]
	at.entryRet = uintptr(a.pos())
	a.movTo(true, tsWord(tsFuel), rbx)
	a.storeImm(tsWord(tsExit), exitDone)
	a.movTo(true, tsWord(tsSP), rsp)
	a.mov(true, rsp, tsWord(tsGoSP))
	a.ret()

	at.exit = uintptr(a.pos())
	a.movTo(true, tsWord(tsSP), rsp)
	a.movTo(true, tsWord(tsFP), rbp)
	a.movTo(true, tsWord(tsCtx), r15)
	a.movTo(true, tsWord(tsFuel), rbx)
	a.mov(true, rsp, tsWord(tsGoSP))
	a.ret()

	at.resume = uintptr(a.pos())
	a.movTo(true, tsWord(tsGoSP), rsp)
	a.mov(true, rsp, tsWord(tsSP))
	a.mov(true, rbp, tsWord(tsFP))
	a.mov(true, rbx, tsWord(tsFuel))
	a.mov(true, r15, tsWord(tsCtx))
	a.mov(true, r14, ctxWord(ctxMem))
	a.ret()

	at.direct = uintptr(a.pos())
	keep := [...]uint8{rbx, rbp, r12, r13, r14, r15}
	for _, r := range keep {
		a.push(r)
	}
	a.mov(true, r12, xm(rax, 0))
	a.mov(true, rcx, xm(rax, 8))
	a.movTo(true, tsWord(tsCtx), rcx)
	a.mov(true, rcx, xm(rax, 16))
	a.movTo(true, tsWord(tsTarget), rcx)
	a.mov(true, rcx, tsWord(tsTop))
	a.movTo(true, tsWord(tsFP), rcx)
	a.mov(true, rcx, tsWord(tsSP))
	a.movTo(true, tsWord(tsRunSP), rcx)
	a.raw(0xe8, 0, 0, 0, 0)
	a.bind(a.pos()-4, entry)
	a.mov(true, rax, tsWord(tsExit))
	for i := range keep {
		a.pop(keep[len(keep)-1-i])
	}
	a.ret()

	at.entry = uintptr(entry)
	at.move = uintptr(a.pos())
	a.moveBytes()
	at.fill = uintptr(a.pos())
	a.fillBytes()
	return a.b, at
}

// bigBytes is how many bytes the processor's own instructions are better
// for than a loop.
const bigBytes = 2048

// moveBytes makes the routine that copies RCX bytes from RSI to RDI, which
// may overlap: it loads what it is going to write over first. It uses RAX,
// RDX, XMM0 and XMM1 but for these three.
func (a *x86) moveBytes() {
	const movdqu, movdquTo = 0x6f, 0x7f
	first, last := func(r uint8) xop { return xm(r, 0) }, func(r uint8, size int32) xop { return xmi(r, rcx, 0, -size) }
	// two that overlap in the middle do for up to twice their size
	two := func(w bool) {
		n := int32(4)
		if w {
			n = 8
		}
		a.mov(w, rax, first(rsi))
		a.mov(w, rdx, last(rsi, n))
		a.movTo(w, first(rdi), rax)
		a.movTo(w, last(rdi, n), rdx)
		a.ret()
	}
	a.aluImm(xCmp, true, xr(rcx), 16)
	over16 := a.jcc(ccA)
	a.aluImm(xCmp, false, xr(rcx), 8)
	under8 := a.jcc(ccB)
	two(true)
	a.here(under8)
	a.aluImm(xCmp, false, xr(rcx), 4)
	under4 := a.jcc(ccB)
	two(false)
	a.here(under4)
	a.ins(0, false, rcx, xr(rcx), false, 0x85)
	none := a.jcc(ccE)
	a.ins(0, false, rdx, last(rsi, 1), false, 0x0f, 0xb6)
	a.aluImm(xCmp, false, xr(rcx), 1)
	one := a.jcc(ccE)
	a.ins(0, false, rax, first(rsi), false, 0x0f, 0xb7)
	a.ins(0x66, false, rax, first(rdi), false, 0x89)
	a.here(one)
	a.ins(0, false, rdx, last(rdi, 1), true, 0x88)
	a.here(none)
	a.ret()

	a.here(over16)
	a.sse(0xf3, false, 1, last(rsi, 16), movdqu)
	a.aluImm(xCmp, true, xr(rcx), 32)
	over32 := a.jcc(ccA)
	a.sse(0xf3, false, 0, first(rsi), movdqu)
	a.sse(0xf3, false, 0, first(rdi), movdquTo)
	a.sse(0xf3, false, 1, last(rdi, 16), movdquTo)
	a.ret()

	a.here(over32)
	a.mov(true, rax, xr(rdi))
	a.alu(xSub, true, rax, xr(rsi))
	a.alu(xCmp, true, rax, xr(rcx))
	backward := a.jcc(ccB)
	a.aluImm(xCmp, true, xr(rcx), bigBytes)
	small := a.jcc(ccB)
	a.aluImm(xCmp, true, xr(rax), -64) // just below, which rep movsb does a byte at a time
	near := a.jcc(ccAE)
	a.raw(0xf3, 0xa4) // rep movsb
	a.ret()
	a.here(small)
	a.here(near)
	a.lea(true, rdx, xm(rcx, -16))
	a.alu(xXor, false, rax, xr(rax))
	loop := a.pos()
	a.sse(0xf3, false, 0, xmi(rsi, rax, 0, 0), movdqu)
	a.sse(0xf3, false, 0, xmi(rdi, rax, 0, 0), movdquTo)
	a.aluImm(xAdd, true, xr(rax), 16)
	a.alu(xCmp, true, rax, xr(rdx))
	a.bind(a.jcc(ccB), loop)
	a.sse(0xf3, false, 1, last(rdi, 16), movdquTo)
	a.ret()

	a.here(backward)
	a.sse(0xf3, false, 1, first(rsi), movdqu)
	loop = a.pos()
	a.sse(0xf3, false, 0, last(rsi, 16), movdqu)
	a.sse(0xf3, false, 0, last(rdi, 16), movdquTo)
	a.aluImm(xSub, true, xr(rcx), 16)
	a.aluImm(xCmp, true, xr(rcx), 16)
	a.bind(a.jcc(ccA), loop)
	a.sse(0xf3, false, 1, first(rdi), movdquTo)
	a.ret()
}

// fillBytes makes the routine that sets RCX bytes at RDI to AL. It uses
// RDX and XMM0 but for these three.
func (a *x86) fillBytes() {
	last := func(size int32) xop { return xmi(rdi, rcx, 0, -size) }
	a.ins(0, false, rax, xr(rax), true, 0x0f, 0xb6) // movzx eax, al
	a.aluImm(xCmp, true, xr(rcx), bigBytes)
	small := a.jcc(ccB)
	a.raw(0xf3, 0xaa) // rep stosb
	a.ret()
	a.here(small)
	a.movImm(rdx, 0x0101010101010101)
	a.ins(0, true, rax, xr(rdx), false, 0x0f, 0xaf) // imul rax, rdx
	a.aluImm(xCmp, false, xr(rcx), 16)
	over16 := a.jcc(ccA)
	a.aluImm(xCmp, false, xr(rcx), 8)
	under8 := a.jcc(ccB)
	a.movTo(true, xm(rdi, 0), rax)
	a.movTo(true, last(8), rax)
	a.ret()
	a.here(under8)
	a.aluImm(xCmp, false, xr(rcx), 4)
	under4 := a.jcc(ccB)
	a.movTo(false, xm(rdi, 0), rax)
	a.movTo(false, last(4), rax)
	a.ret()
	a.here(under4)
	loop := a.pos()
	a.aluImm(xSub, false, xr(rcx), 1)
	none := a.jcc(ccB)
	a.ins(0, false, rax, xmi(rdi, rcx, 0, 0), true, 0x88)
	a.bind(a.jmp(), loop)
	a.here(none)
	a.ret()

	a.here(over16)
	a.ins(0x66, true, 0, xr(rax), false, 0x0f, 0x6e) // movq xmm0, rax
	a.sse(0x66, false, 0, xr(0), 0x6c)               // punpcklqdq xmm0, xmm0
	a.sse(0xf3, false, 0, last(16), 0x7f)
	a.aluImm(xSub, false, xr(rcx), 16)
	loop = a.pos()
	a.sse(0xf3, false, 0, xm(rdi, 0), 0x7f)
	a.aluImm(xAdd, true, xr(rdi), 16)
	a.aluImm(xSub, false, xr(rcx), 16)
	a.bind(a.jcc(ccA), loop)
	a.ret()
}

// The constants of the code, at the end of a module's code.
var poolValues = [...]float64{
	-2147483649, 2147483648, -1, 4294967296, -9223372036854775808, 9223372036854775808, 18446744073709551616,
	-2147483648, 2147483647, 0, 4294967295,
}

const (
	pMinI32m1 = iota // -2^31 - 1
	p2e31            // 2^31
	pMinus1
	p2e32
	pMinI64 // -2^63
	p2e63
	p2e64
	pMinI32
	pMaxI32
	pZero
	pMaxU32
)

type gen struct {
	x86
	fused    fusedCond
	m        *Module
	fn       *funcCode
	start    int
	pcOff    []uint32
	branches []struct{ at, pc int }       // rel32s to instructions of the function
	tables   []struct{ at, base, pc int } // entries of jump tables
	traps    []struct {
		at   int
		code TrapCode
	}
	pool  []struct{ at, k int } // RIP operands of the pool
	exits []int                 // RIP operands of the exit slot
	vpool []vpoolRef            // RIP operands of vector constants
	calls []ownCall
	sites []nsite
	regs
	cold  []coldExit
	outs  []int     // the jumps to them
	lists []heldReg // the registers they store and load
}

// A coldExit is code out of the way, after the function's: a jump to it
// leaves for the host in the middle of instruction pc, or for a call to the
// function in RDX, and goes on at back.
type coldExit struct {
	kind        uint64
	pc, back    int
	outs        [2]int32 // in gen.outs
	store, load [2]int32 // in gen.lists
}

// slotRegs are the registers for integers.
var slotRegs = [...]uint32{rsi, rdi, r8, r9, r10, r11, r13}

// floatRegs are those for floats and vectors; the first ones not in a
// function with vector instructions, which need them.
var floatRegs = [...]uint32{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

const simdScratch = 4

// usesSIMD says whether fc has vector instructions.
func usesSIMD(fc *funcCode) bool {
	for _, in := range fc.ins {
		if in.op >= opSIMD && in.op < opSIMD+0x100 {
			return true
		}
	}
	return false
}

// An entry is a jump by its slot, and then what the slot has at first: a
// push of the function's number and a jump to the region's code that leaves
// for the host with it.
const (
	entryStep = 16
	entryRest = 6
	slotStep  = 8
)

// genHead makes the beginning of a region for n functions, but for their
// slots.
func genHead(n int, exitAddr uintptr) ([]byte, codeHead) {
	var h codeHead
	g := &gen{}
	g.b = make([]byte, 0, (entryStep+slotStep)*n+1024)
	// the exit's address, for every call of it
	g.b = binary.LittleEndian.AppendUint64(g.b, uint64(exitAddr))
	for c := range trapMessages {
		h.traps[c] = g.pos()
		g.storeImm(tsWord(tsArg), uint64(c))
		g.storeImm(tsWord(tsExit), exitTrap)
		g.callExitRaw()
		g.ud2()
	}
	compile := g.pos()
	g.pop(rax)
	g.ins(0, true, 4, xr(rax), false, 0xc1) // shl rax, 40
	g.raw(40)
	g.aluImm(xOr, true, xr(rax), exitCompile)
	g.movTo(true, tsWord(tsExit), rax)
	g.callExitRaw()
	g.ins(0, false, 4, tsWord(tsTarget), false, 0xff) // jmp [r12+tsTarget]
	for _, at := range g.exits {
		g.put32(at, 0-at-4)
	}
	g.pad(16)
	h.pool = g.pos()
	for _, v := range poolValues {
		g.b = binary.LittleEndian.AppendUint64(g.b, math.Float64bits(v))
	}
	g.pad(16)
	h.entries = g.pos()
	h.slots = h.entries + entryStep*n
	for i := range n {
		at := g.ins(0, false, 4, xop{mem: true, rip: true}, false, 0xff) // jmp [rip+slot]
		g.bind(at, h.slots+slotStep*i)
		g.raw(0x68) // push
		g.imm32(int32(i))
		g.bind(g.jmp(), compile)
	}
	g.b = append(g.b, make([]byte, slotStep*n)...)
	return g.b, h
}

func newGen() *gen { return &gen{} }

// generate makes the code of fc, for place.
func (g *gen) generate(m *Module, fc *funcCode) {
	g.m = m
	g.b = g.b[:0]
	g.traps, g.pool, g.exits, g.vpool, g.calls = g.traps[:0], g.pool[:0], g.exits[:0], g.vpool[:0], g.calls[:0]
	g.function(fc)
	g.m, g.fn = nil, nil
	if len(g.vpool) == 0 {
		return
	}
	// the vector constants, each once
	g.pad(16)
	pool := map[[2]uint64]int{}
	for _, v := range g.vpool {
		at, ok := pool[v.v]
		if !ok {
			at = g.pos()
			pool[v.v] = at
			g.b = binary.LittleEndian.AppendUint64(g.b, v.v[0])
			g.b = binary.LittleEndian.AppendUint64(g.b, v.v[1])
		}
		g.bind(v.at, at)
	}
}

func (g *gen) size() int { return len(g.b) }

// place returns the code, of function i, as it is at off in region r.
func (g *gen) place(nc *nativeCode, r *codeRegion, i, off int) []byte {
	for _, t := range g.traps {
		g.bind(t.at, r.head.traps[t.code]-off)
	}
	for _, p := range g.pool {
		g.bind(p.at, r.head.pool+8*p.k-off)
	}
	for _, at := range g.exits {
		g.bind(at, -off)
	}
	for _, c := range g.calls {
		at, ok := r.compiled(nc, c.fn)
		switch {
		case c.fn == i: // itself
			at = off
		case !ok:
			g.bind(c.at+2, r.head.slots+slotStep*c.fn-off)
			continue
		}
		// not by the slot: call and jmp are a byte shorter
		if c.jump {
			copy(g.b[c.at:], []byte{0xe9, 0, 0, 0, 0, 0xcc})
			g.bind(c.at+1, at-off)
		} else {
			copy(g.b[c.at:], []byte{0x67, 0xe8}) // with a prefix that says nothing
			g.bind(c.at+2, at-off)
		}
	}
	return g.b
}

// pad fills up to a multiple of n.
func (g *gen) pad(n int) {
	for g.pos()%n != 0 {
		g.raw(0xcc)
	}
}

// callOwn calls function f of the module, or jumps to it, by its slot (see
// place).
func (g *gen) callOwn(f int, jump bool) {
	g.calls = append(g.calls, ownCall{g.pos(), f - g.m.importedFuncs, jump})
	sub := uint8(2)
	if jump {
		sub = 4
	}
	g.ins(0, false, sub, xop{mem: true, rip: true}, false, 0xff)
}

// An ownCall is a call of function fn of the module's code.
type ownCall struct {
	at, fn int
	jump   bool
}

// callExitRaw calls the exit stub through the slot at the code's start.
func (g *gen) callExitRaw() {
	at := g.ins(0, false, 2, xop{mem: true, rip: true}, false, 0xff)
	g.exits = append(g.exits, at)
}

// site records that the code after a call is of instruction pc.
func (g *gen) site(pc int) {
	g.sites = append(g.sites, nsite{off: uint32(g.pos() - g.start), pc: uint32(pc)})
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
	g.storeImm(tsWord(tsExit), exitWord(kind, g.fn, pc))
	g.callExitRaw()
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
func (g *gen) orHost(pc int) (slow func(cc cond), done func()) {
	c := coldExit{kind: exitRare, pc: pc, store: g.keep(g.mayDiffer())}
	c.load = g.keep(g.after())
	c.outs[0] = int32(len(g.outs))
	return func(cc cond) { g.outs = append(g.outs, g.jcc(cc)) }, func() {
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
			g.movTo(true, tsWord(tsArg), rdx) // whom: the index's slot is dead
		}
		g.exit(c.kind, c.pc)
		g.loadAll(g.lists[c.load[0]:c.load[1]])
		g.bind(g.jmp(), c.back)
	}
	g.cold, g.outs, g.lists = g.cold[:0], g.outs[:0], g.lists[:0]
}

func (g *gen) trapIf(cc cond, code TrapCode) {
	g.traps = append(g.traps, struct {
		at   int
		code TrapCode
	}{g.jcc(cc), code})
}

func (g *gen) trapAlways(code TrapCode) {
	g.traps = append(g.traps, struct {
		at   int
		code TrapCode
	}{g.jmp(), code})
}

func (g *gen) poolOp(k int) xop { return xop{mem: true, rip: true, disp: int32(k)} }

// sseRIP emits an SSE instruction whose operand is pool constant k.
func (g *gen) ssePool(pre byte, w bool, reg uint8, k int, op byte) {
	at := g.sse(pre, w, reg, xop{mem: true, rip: true}, op)
	g.pool = append(g.pool, struct{ at, k int }{at, k})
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
	g.ins(0, true, 1, xr(rbx), false, 0xff) // dec rbx
	c.outs[0] = int32(len(g.outs))
	g.outs = append(g.outs, g.jcc(ccE))
	c.back, c.outs[1] = g.pos(), int32(len(g.outs))
	g.cold = append(g.cold, c)
}

func (g *gen) function(fc *funcCode) {
	g.fn = fc
	g.fused.pc = -1
	g.start = g.pos()
	g.pcOff = resized(g.pcOff, len(fc.ins)+1)
	g.branches, g.tables, g.sites = g.branches[:0], g.tables[:0], nil
	fp := floatRegs[:]
	if usesSIMD(fc) {
		fp = fp[simdScratch:]
	}
	g.assign(g.m, fc, slotRegs[:], fp, hasSIMD)
	// the prologue: fuel, room on the stacks, locals zero
	leaf := isLeaf(fc)
	if !leaf {
		g.fuel(0, nil, nil)
	}
	if !leaf || fc.frameSize > leafSlots {
		g.lea(true, rax, slot(uint32(fc.frameSize)))
		g.alu(xCmp, true, rax, tsWord(tsStackEnd))
		g.trapIf(ccA, TrapStackExhausted)
	}
	if !leaf {
		g.alu(xCmp, true, rsp, tsWord(tsLimit))
		g.trapIf(ccB, TrapStackExhausted)
	}
	g.entry(fc, func(s uint32, p place, vec bool) {
		switch {
		case int(s) < fc.paramSlots:
			if p != nowhere {
				g.load(heldReg{s: s, r: p.reg(), kind: p.kind()})
			}
		case p == nowhere:
			g.storeImm(slot(s), 0)
			if vec {
				g.storeImm(slot(s+1), 0)
			}
		case p.kind() == kGP:
			g.ins(0, false, uint8(p.reg()), xr(uint8(p.reg())), false, 0x33) // xor r32, r32
		default:
			g.vzero(uint8(p.reg()))
		}
	})
	for pc := range fc.ins {
		g.step(fc, pc)
		if g.catches(pc) {
			g.flush()
		}
		g.pcOff[pc] = uint32(g.pos() - g.start)
		if g.catches(pc) {
			g.loadAll(g.before())
		}
		in := &fc.ins[pc]
		if g.catching(fc, in) {
			g.flush()
		}
		g.instr(pc, in)
	}
	g.pcOff[len(fc.ins)] = uint32(g.pos() - g.start)
	g.coldCode()
	for _, b := range g.branches {
		g.bind(b.at, g.start+int(g.pcOff[b.pc]))
	}
	for _, t := range g.tables {
		g.put32(t.at, g.start+int(g.pcOff[t.pc])-t.base)
	}
	fc.pcOff = nil
	if len(fc.handlers) > 0 { // where catches go on
		fc.pcOff = slices.Clone(g.pcOff)
	}
	fc.sites = g.sites
}

// store writes a register that has a slot to the frame.
func (g *gen) store(h heldReg) {
	r, m := uint8(h.r), slot(h.s)
	switch h.kind {
	case kGP:
		g.movTo(true, m, r)
	case kF64:
		g.sse(0xf2, false, r, m, 0x11) // movsd
	case kF32:
		g.sse(0xf3, false, r, m, 0x11) // movss
		m.disp += 4
		g.ins(0, false, 0, m, false, 0xc7)
		g.imm32(0)
	default:
		g.sse(0xf3, false, r, m, 0x7f) // movdqu
	}
}

// load loads a register that has a slot from the frame.
func (g *gen) load(h heldReg) {
	r, m := uint8(h.r), slot(h.s)
	switch h.kind {
	case kGP:
		g.mov(true, r, m)
	case kF64:
		g.sse(0xf2, false, r, m, 0x10) // movsd
	case kF32:
		g.sse(0xf3, false, r, m, 0x10) // movss
	default:
		g.sse(0xf3, false, r, m, 0x6f) // movdqu
	}
}

// Operands. An instruction must read them all before it writes the
// register of its result, which one of them may have.

// rg is the general register that has slot s for reads.
func (g *gen) rg(s uint32) (uint8, bool) {
	r, ok := g.reg(s)
	return uint8(r), ok
}

// xg is the XMM register that has slot s for reads.
func (g *gen) xg(s uint32) (uint8, bool) {
	r, ok := g.vreg(s)
	return uint8(r), ok
}

// src is the operand to read integer slot s from.
func (g *gen) src(s uint32) xop {
	if r, ok := g.rg(s); ok {
		return xr(r)
	}
	g.inFrame(s)
	return slot(s)
}

// fsrc is the operand to read float slot s from.
func (g *gen) fsrc(s uint32) xop {
	if x, ok := g.xg(s); ok {
		return xr(x)
	}
	g.inFrame(s)
	return slot(s)
}

// ld32 puts the low half of slot s in r, the upper half zero.
func (g *gen) ld32(r uint8, s uint32) {
	if x, ok := g.xg(s); ok {
		g.sse(0x66, false, x, xr(r), 0x7e) // movd r32, xmm
		return
	}
	g.mov(false, r, g.src(s))
}

// ld64 puts slot s in r.
func (g *gen) ld64(r uint8, s uint32) {
	if x, ok := g.xg(s); ok {
		g.sse(0x66, g.at(s).kind() != kF32, x, xr(r), 0x7e) // movq r, xmm (movd for an f32)
		return
	}
	if h, ok := g.rg(s); !ok || h != r {
		g.mov(true, r, g.src(s))
	}
}

// srcReg is the register that has integer slot s, or r with it.
func (g *gen) srcReg(r uint8, s uint32) uint8 {
	if h, ok := g.rg(s); ok {
		return h
	}
	g.ld64(r, s)
	return r
}

// st64 writes register r to slot s.
func (g *gen) st64(s uint32, r uint8) {
	p := g.to(s)
	h := uint8(p.reg())
	switch {
	case p == nowhere:
		g.movTo(true, slot(s), r)
		return
	case p.kind() != kGP:
		g.sse(0x66, p.kind() != kF32, h, xr(r), 0x6e) // movq xmm, r (movd for an f32)
	case h != r:
		g.mov(true, h, xr(r))
	}
	g.wrote(s)
}

// stImm writes the word v to slot s.
func (g *gen) stImm(s uint32, v uint64) {
	p := g.to(s)
	switch {
	case p == nowhere:
		g.storeImm(slot(s), v)
		return
	case p.kind() == kGP:
		g.movImm(uint8(p.reg()), v)
	case v == 0:
		g.vzero(uint8(p.reg()))
	default:
		g.movImm(rax, v)
		g.st64(s, rax)
	}
	g.wrote(s)
}

// ldF32 and ldF64 put float slot s in XMM r.
func (g *gen) ldF32(r uint8, s uint32) { g.ldF(r, s, kF32) }
func (g *gen) ldF64(r uint8, s uint32) { g.ldF(r, s, kF64) }

func (g *gen) ldF(r uint8, s uint32, kind uint8) {
	p := g.at(s)
	switch h := uint8(p.reg()); {
	case p == nowhere:
		g.load(heldReg{s: s, r: uint32(r), kind: kind})
	case p.kind() == kGP:
		g.sse(0x66, kind == kF64, r, xr(h), 0x6e)
	default:
		g.movF(r, h)
	}
}

// movF copies XMM s to XMM d.
func (g *gen) movF(d, s uint8) {
	if d != s {
		g.sse(0, false, d, xr(s), 0x28) // movaps
	}
}

// stF32 writes XMM r's f32 to slot s, stF64 its f64.
func (g *gen) stF32(s uint32, r uint8) { g.stF(s, r, kF32) }
func (g *gen) stF64(s uint32, r uint8) { g.stF(s, r, kF64) }

func (g *gen) stF(s uint32, r uint8, kind uint8) {
	p := g.to(s)
	switch h := uint8(p.reg()); {
	case p == nowhere && kind == kF32: // its upper half zero
		g.sse(0x66, false, r, xr(rax), 0x7e) // movd eax, xmm
		g.movTo(true, slot(s), rax)
		return
	case p == nowhere:
		g.store(heldReg{s: s, r: uint32(r), kind: kind})
		return
	case p.kind() == kGP:
		g.sse(0x66, kind == kF64, r, xr(h), 0x7e)
	default:
		g.movF(h, r)
	}
	g.wrote(s)
}

// dest is the general register to compute the result for slot a in: its
// own, or RAX.
func (g *gen) dest(a uint32) uint8 {
	if r, ok := g.regTo(a); ok {
		return uint8(r)
	}
	return rax
}

// fdest is the XMM register to compute the result for slot a in: its own,
// or XMM0.
func (g *gen) fdest(a uint32) uint8 {
	if x, ok := g.vregTo(a); ok {
		return uint8(x)
	}
	return xmm0
}

// copySlot copies slot b, of 64 bits, to slot a.
func (g *gen) copySlot(a, b uint32) {
	d, s := g.to(a), g.at(b)
	switch {
	case d != nowhere && d.kind() == kGP:
		g.ld64(uint8(d.reg()), b)
		g.wrote(a)
	case d != nowhere:
		g.ldF(uint8(d.reg()), b, d.kind())
		g.wrote(a)
	case s == nowhere:
		g.ld64(rcx, b)
		g.st64(a, rcx)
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
			g.vld(xmm0, src)
			g.store(heldReg{s: dst, r: xmm0, kind: kVec})
		default:
			g.mov(true, rcx, slot(src))
			g.movTo(true, slot(dst), rcx)
		}
		dst += uint32(t.slots())
		src += uint32(t.slots())
	}
}

// setTo writes condition cc of the flags as 0 or 1 to slot a.
func (g *gen) setTo(a uint32, cc cond) {
	if g.fuses(g.fn, g.pc, a, true) {
		g.fused = fusedCond{pc: g.pc + 1, cc: cc}
		return
	}
	g.setcc(cc, rax)
	d := g.dest(a)
	g.ins(0, false, d, xr(rax), true, 0x0f, 0xb6) // movzx d, al
	g.st64(a, d)
}

// fits32 says whether v is a sign-extended 32-bit immediate.
func fits32(v uint64) bool { return int64(v) == int64(int32(v)) }

func (g *gen) instr(pc int, in *instr) {
	switch op := in.op; {
	case (op == opConst || op == opConst128 || op == opCopy || op == opCopy2 || op == opGlobalGet) && g.dead(pc, in.a):
	case op == opUnreachable:
		g.trapAlways(TrapUnreachable)
	case op == opJmp:
		g.branchTo(g.jmp(), int(in.imm))
	case op == opBrIf, op == opBrIfNot:
		if g.fused.pc == pc {
			g.fusedJump(int(in.imm), op == opBrIfNot)
			break
		}
		g.cmp0(false, in.b)
		cc := ccNE
		if op == opBrIfNot {
			cc = ccE
		}
		g.branchTo(g.jcc(cc), int(in.imm))
	case op >= opBrTest && op < opBrTest+8:
		how, wide := op-opBrTest, op&tst64 != 0
		if how&tstImm != 0 {
			g.ins(0, wide, 0, g.src(in.b), false, 0xf7) // test, imm32
			g.imm32(int32(in.c))
		} else {
			g.ins(0, wide, g.srcReg(rax, in.b), g.src(in.c), false, 0x85)
		}
		cc := ccNE
		if how&tstZero != 0 {
			cc = ccE
		}
		g.branchTo(g.jcc(cc), int(in.imm))
	case op == opBrIfZero64, op == opBrIfNonZero64:
		g.cmp0(true, in.b)
		cc := ccE
		if op == opBrIfNonZero64 {
			cc = ccNE
		}
		g.branchTo(g.jcc(cc), int(in.imm))
	case op >= opBrCmp && op < opBrCmp+10:
		x, ok := g.rg(in.b)
		if !ok {
			x = rax
			g.ld32(rax, in.b)
		}
		g.alu(xCmp, false, x, g.src(in.c))
		g.branchTo(g.jcc(intConds[op-opBrCmp]), int(in.imm))
	case op >= opBrCmpI && op < opBrCmpI+10:
		g.aluImm(xCmp, false, g.src(in.b), int32(in.c))
		g.branchTo(g.jcc(intConds[op-opBrCmpI]), int(in.imm))
	case op >= opBrCmp64 && op < opBrCmp64+10:
		x := g.srcReg(rax, in.b)
		g.alu(xCmp, true, x, g.src(in.c))
		g.branchTo(g.jcc(intConds[op-opBrCmp64]), int(in.imm))
	case op >= opBrCmp64I && op < opBrCmp64I+10:
		g.aluImm(xCmp, true, g.src(in.b), int32(in.c))
		g.branchTo(g.jcc(intConds[op-opBrCmp64I]), int(in.imm))
	case op == opBrTable:
		tab := g.fn.brTables[in.imm]
		g.ld32(rax, in.b)
		g.movImm(rcx, uint64(len(tab)-1))
		g.alu(xCmp, false, rax, xr(rcx))
		g.ins(0, false, rax, xr(rcx), false, 0x0f, 0x47) // cmova eax, ecx
		lea := g.pos()
		g.lea(true, rcx, xop{mem: true, rip: true})
		g.ins(0, true, rax, xmi(rcx, rax, 2, 0), false, 0x63) // movsxd rax, [rcx+rax*4]
		g.alu(xAdd, true, rax, xr(rcx))
		g.ins(0, false, 4, xr(rax), false, 0xff) // jmp rax
		base := g.pos()
		g.put32(lea+3, base-lea-7)
		for _, t := range tab {
			g.branch(int(t))
			g.tables = append(g.tables, struct{ at, base, pc int }{g.pos(), base, int(t)})
			g.imm32(0)
		}
	case op == opCheck:
		g.fuel(pc, g.mayDiffer(), nil)
		g.cold[len(g.cold)-1].load = g.keep(g.after())
	case op == opReturn:
		g.toFrame(0, in.b, g.fn.typ.Results)
		g.ret()
	case op == opCall, op == opReturnCall:
		tail := op == opReturnCall
		f := int(in.imm)
		g.flush()
		if f >= g.m.importedFuncs {
			if tail {
				g.toFrame(0, in.a, g.m.funcType(uint32(f)).Params)
				g.callOwn(f, true)
				return
			}
			g.push(r15)
			g.push(rbp)
			g.lea(true, rbp, slot(in.a))
			g.callOwn(f, false)
			g.site(pc)
			g.pop(rbp)
			g.pop(r15)
			g.mov(true, r14, ctxWord(ctxMem))
			g.loadAll(g.after())
			return
		}
		g.mov(true, rdx, ctxWord(ctxFuncs))
		g.mov(true, rdx, xm(rdx, int32(8*f)))
		g.callFunc(pc, in, tail)
	case op == opCallIndirect, op == opReturnCallIndirect:
		g.flush()
		g.ld32(rax, in.b)
		g.mov(true, rdx, ctxWord(ctxTables))
		g.mov(true, rdx, xm(rdx, int32(8*in.c)))
		g.alu(xCmp, true, rax, fieldOf(rdx, unsafe.Offsetof(Table{}.funcs)+8))
		g.trapIf(ccAE, TrapTableOutOfBounds)
		g.mov(true, rdx, fieldOf(rdx, unsafe.Offsetof(Table{}.funcs)))
		g.mov(true, rdx, xmi(rdx, rax, 3, 0))
		g.ins(0, true, rdx, xr(rdx), false, 0x85) // test rdx, rdx
		g.trapIf(ccE, TrapIndirectCallNull)
		if t := typeAt(uint32(in.imm)); t.final {
			g.aluImm(xCmp, false, fieldOf(rdx, unsafe.Offsetof(Func{}.tid)), int32(in.imm))
			g.trapIf(ccNE, TrapIndirectCallType)
		} else {
			g.funcCheck(t)
		}
		g.callFunc(pc, in, op == opReturnCallIndirect)
	case op == opCallRef, op == opReturnCallRef:
		g.flush()
		g.ld64(rdx, in.b)
		g.testReg(rdx)
		g.trapIf(ccE, TrapNullReference)
		g.callFunc(pc, in, op == opReturnCallRef)
	case op >= opStructNew:
		if !g.gc(pc, in) {
			g.exitTo(exitRare, pc)
		}
	case op == opThrow, op == opThrowRef, op == opRethrow:
		g.exitTo(exitThrow, pc)
		g.ud2()
	case op == opConst:
		g.stImm(in.a, in.imm)
	case op == opConst128:
		x := g.fdest(in.a)
		g.vconst(x, g.fn.consts[in.imm], g.fn.consts[in.imm+1])
		g.vst(in.a, x)
	case op == opCopy:
		g.copySlot(in.a, in.b)
	case op == opCopy2:
		x := g.fdest(in.a)
		g.vld(x, in.b)
		g.vst(in.a, x)
	case op == opSelect, op == opSelect2:
		g.selects(in)
	case op == opGlobalGet:
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		if p := g.to(in.a); p != nowhere && p.kind() != kGP {
			g.sse(0xf2+byte(kF64-p.kind()), false, uint8(p.reg()), xm(rcx, 0), 0x10) // movsd, movss
			g.wrote(in.a)
			break
		}
		d := g.dest(in.a)
		g.mov(true, d, xm(rcx, 0))
		g.st64(in.a, d)
	case op == opGlobalSet:
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		g.movTo(true, xm(rcx, 0), g.srcReg(rax, in.b))
	case op == opGlobalGet2:
		x := g.fdest(in.a)
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		g.sse(0xf3, false, x, xm(rcx, 0), 0x6f) // movdqu
		g.vst(in.a, x)
	case op == opGlobalSet2:
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		g.sse(0xf3, false, g.vuse(xmm0, in.b), xm(rcx, 0), 0x7f)
	case op == opRefIsNull:
		g.cmp0(true, in.b)
		g.setTo(in.a, ccE)
	case op == opWrap:
		d := g.dest(in.a)
		g.ld32(d, in.b)
		g.st64(in.a, d)
	case op == opMemoryCopy:
		g.memoryCopy(in)
	case op == opMemoryFill:
		g.memoryFill(in)
	case op >= opNum+0x28 && op <= opNum+0x3e:
		g.access(in, byte(op-opNum))
	case op == opNum+0x3f: // memory.size
		d := g.dest(in.a)
		g.mov(true, d, ctxWord(ctxMemLen))
		g.ins(0, true, 5, xr(d), false, 0xc1) // shr d, 16
		g.raw(16)
		g.st64(in.a, d)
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
		// tables, bulk memory, memory.grow, memory.atomic.wait and notify
		g.exitTo(exitRare, pc)
	}
}

// A fusedCond is the condition of the instruction at pc, which is in the
// flags: cc, and with ordered not unordered, or with unordered that as well.
type fusedCond struct {
	pc                 int
	cc                 cond
	ordered, unordered bool
}

// fusedJump jumps if g.fused holds, or if not.
func (g *gen) fusedJump(to int, not bool) {
	f := &g.fused
	switch {
	case !f.ordered && !f.unordered:
		if not {
			f.cc ^= 1
		}
		g.branchTo(g.jcc(f.cc), to)
	case f.ordered == not: // one of two
		if not {
			f.cc ^= 1
		}
		g.branchTo(g.jcc(ccP), to)
		g.branchTo(g.jcc(f.cc), to)
	default: // both
		if not {
			f.cc ^= 1
		}
		over := g.jcc(ccP)
		g.branchTo(g.jcc(f.cc), to)
		g.here(over)
	}
}

// condition is the condition of the select at hand.
func (g *gen) condition(in *instr) cond {
	if g.fused.pc == g.pc {
		return g.fused.cc
	}
	g.cmp0(false, uint32(in.imm))
	return ccNE
}

// cmp0 compares integer slot s with zero.
func (g *gen) cmp0(wide bool, s uint32) {
	if r, ok := g.rg(s); ok {
		g.ins(0, wide, r, xr(r), false, 0x85) // test
		return
	}
	g.aluImm(xCmp, wide, g.src(s), 0)
}

// selects compiles opSelect and opSelect2.
func (g *gen) selects(in *instr) {
	pa, pb, pc := g.to(in.a), g.at(in.b), g.at(in.c)
	vector := func(p place) bool { return p != nowhere && p.kind() != kGP }
	if in.op == opSelect2 || vector(pa) {
		// in the result's register, one or the other
		kind := pa.kind()
		if in.op == opSelect2 {
			kind = kVec
		}
		ld := func(x uint8, s uint32) {
			if kind == kVec {
				g.vld(x, s)
			} else {
				g.ldF(x, s, kind)
			}
		}
		x, y, z, cc := g.fdest(in.a), in.b, in.c, g.condition(in)
		if vector(pc) && uint8(pc.reg()) == x {
			y, z, cc = in.c, in.b, cc^1
		}
		ld(x, y)
		over := g.jcc(cc)
		ld(x, z)
		g.here(over)
		if kind == kVec {
			g.vst(in.a, x)
		} else {
			g.wrote(in.a)
		}
		return
	}
	if vector(pb) || vector(pc) {
		g.ld64(rax, in.b)
		g.ld64(rcx, in.c)
		g.ins(0, true, rax, xr(rcx), false, 0x0f, 0x40|byte(g.condition(in)^1)) // cmov
		g.st64(in.a, rax)
		return
	}
	cc := g.condition(in)
	d := g.dest(in.a)
	if r, ok := g.rg(in.c); ok && r == d {
		g.ins(0, true, d, g.src(in.b), false, 0x0f, 0x40|byte(cc)) // cmov
	} else {
		g.ld64(d, in.b)
		g.ins(0, true, d, g.src(in.c), false, 0x0f, 0x40|byte(cc^1))
	}
	g.st64(in.a, d)
}

// callFunc calls the function at RDX, of the instruction's type: compiled
// code of its own instance or another's directly, anything else through
// the host.
func (g *gen) callFunc(pc int, in *instr, tail bool) {
	g.mov(true, rax, fieldOf(rdx, unsafe.Offsetof(Func{}.native)))
	g.testReg(rax)
	slow := g.jcc(ccE)
	if tail {
		ft := g.fnType(in)
		g.toFrame(0, in.a, ft.Params)
		g.mov(true, r15, fieldOf(rdx, unsafe.Offsetof(Func{}.nctx)))
		g.mov(true, r14, ctxWord(ctxMem))
		g.ins(0, false, 4, xr(rax), false, 0xff) // jmp rax
		g.here(slow)
		g.movTo(true, tsWord(tsArg), rdx)
		g.exit(exitCall, pc)
		for i := range uint32(slotCount(ft.Results)) { // the host put them where the arguments were
			g.mov(true, rcx, slot(in.a+i))
			g.movTo(true, slot(i), rcx)
		}
		g.ret()
		return
	}
	g.push(r15)
	g.push(rbp)
	g.mov(true, r15, fieldOf(rdx, unsafe.Offsetof(Func{}.nctx)))
	g.mov(true, r14, ctxWord(ctxMem))
	g.lea(true, rbp, slot(in.a))
	g.ins(0, false, 2, xr(rax), false, 0xff) // call rax
	g.site(pc)
	g.pop(rbp)
	g.pop(r15)
	g.mov(true, r14, ctxWord(ctxMem))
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

// Memory.

// addr is the operand of an access of size bytes at the address in slot b
// plus off, trapping if it is beyond the memory; it may use RAX and RDX.
func (g *gen) addr(b uint32, off uint64, size int32) xop {
	end := off + uint64(size)
	known := g.knows(g.fn, b, end)
	if b == g.fn.zero {
		if !known {
			g.movImm(rdx, end)
			g.alu(xCmp, true, rdx, ctxWord(ctxMemLen))
			g.trapIf(ccA, TrapMemoryOutOfBounds)
		}
		if off < 1<<31 {
			return xm(r14, int32(off))
		}
		g.movImm(rax, off)
		return xmi(r14, rax, 0, 0)
	}
	x, ok := g.rg(b)
	if !ok {
		x = rax
		g.ld32(rax, b)
	}
	if end < 1<<31 {
		if !known {
			g.lea(true, rdx, xm(x, int32(end)))
			g.alu(xCmp, true, rdx, ctxWord(ctxMemLen))
			g.trapIf(ccA, TrapMemoryOutOfBounds)
		}
		return xmi(r14, x, 0, int32(off))
	}
	g.movImm(rdx, off)
	g.alu(xAdd, true, rdx, xr(x))
	g.mov(true, rax, xr(rdx))
	if !known {
		g.aluImm(xAdd, true, xr(rdx), size)
		g.alu(xCmp, true, rdx, ctxWord(ctxMemLen))
		g.trapIf(ccA, TrapMemoryOutOfBounds)
	}
	return xmi(r14, rax, 0, 0)
}

func (g *gen) access(in *instr, op byte) {
	sizes := [...]int32{4, 8, 4, 8, 1, 1, 2, 2, 1, 1, 2, 2, 4, 4, 4, 8, 4, 8, 1, 2, 1, 2, 4}
	m := g.addr(in.b, in.imm, sizes[op-0x28])
	if op == 0x38 || op == 0x39 { // a float from its XMM register
		if x, ok := g.xg(in.c); ok {
			g.sse(0xf3-byte(op-0x38), false, x, m, 0x11) // movss, movsd
			return
		}
	}
	if op == 0x2a || op == 0x2b { // a float to its XMM register
		if x, ok := g.vregTo(in.a); ok {
			g.sse(0xf3-byte(op-0x2a), false, uint8(x), m, 0x10)
			g.wrote(in.a)
			return
		}
	}
	if op >= 0x36 { // stores
		v := g.srcReg(rcx, in.c)
		switch op {
		case 0x36, 0x38, 0x3e:
			g.movTo(false, m, v)
		case 0x37, 0x39:
			g.movTo(true, m, v)
		case 0x3a, 0x3c:
			g.ins(0, false, v, m, true, 0x88)
		default:
			g.ins(0x66, false, v, m, false, 0x89)
		}
		return
	}
	d := g.dest(in.a)
	switch op {
	case 0x28, 0x2a, 0x35:
		g.mov(false, d, m)
	case 0x29, 0x2b:
		g.mov(true, d, m)
	case 0x2c:
		g.ins(0, false, d, m, false, 0x0f, 0xbe)
	case 0x2d, 0x31:
		g.ins(0, false, d, m, false, 0x0f, 0xb6)
	case 0x2e:
		g.ins(0, false, d, m, false, 0x0f, 0xbf)
	case 0x2f, 0x33:
		g.ins(0, false, d, m, false, 0x0f, 0xb7)
	case 0x30:
		g.ins(0, true, d, m, false, 0x0f, 0xbe)
	case 0x32:
		g.ins(0, true, d, m, false, 0x0f, 0xbf)
	case 0x34:
		g.ins(0, true, d, m, false, 0x63)
	}
	g.st64(in.a, d)
}

func (g *gen) memoryCopy(in *instr) {
	g.ld32(rax, in.a)
	g.ld32(rdx, in.b)
	g.ld32(rcx, in.c)
	g.push(rsi)
	g.push(rdi)
	g.mov(true, rdi, xr(rax))
	g.mov(true, rsi, xr(rdx))
	g.lea(true, rax, xmi(rsi, rcx, 0, 0))
	g.alu(xCmp, true, rax, ctxWord(ctxMemLen))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.lea(true, rax, xmi(rdi, rcx, 0, 0))
	g.alu(xCmp, true, rax, ctxWord(ctxMemLen))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.alu(xAdd, true, rdi, xr(r14))
	g.alu(xAdd, true, rsi, xr(r14))
	g.ins(0, false, 2, tsWord(tsMove), false, 0xff) // call
	g.pop(rdi)
	g.pop(rsi)
}

func (g *gen) memoryFill(in *instr) {
	g.ld32(rdx, in.a)
	g.ld32(rcx, in.c)
	g.lea(true, rax, xmi(rdx, rcx, 0, 0))
	g.alu(xCmp, true, rax, ctxWord(ctxMemLen))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.ld32(rax, in.b)
	g.push(rdi)
	g.lea(true, rdi, xmi(rdx, r14, 0, 0))
	g.ins(0, false, 2, tsWord(tsFill), false, 0xff) // call
	g.pop(rdi)
}

// Numbers.

// numeric compiles a numeric instruction; false for one it leaves to the
// host.
func (g *gen) numeric(in *instr) bool {
	op := in.op
	if op >= opFC && op <= opFC+7 {
		g.truncSat(in, byte(op-opFC))
		return true
	}
	imm := op >= opImm && op < opImm+0x100
	w := byte(op)
	if imm {
		w = byte(op - opImm)
	} else {
		w = byte(op - opNum)
	}
	switch {
	case w == 0x45 || w == 0x50: // eqz
		g.cmp0(w == 0x50, in.b)
		g.setTo(in.a, ccE)
	case w >= 0x46 && w <= 0x4f || w >= 0x51 && w <= 0x5a: // integer comparisons
		wide := w >= 0x51
		k := w - 0x46
		if wide {
			k = w - 0x51
		}
		switch {
		case imm && (!wide || fits32(in.imm)):
			g.aluImm(xCmp, wide, g.src(in.b), int32(in.imm))
		case imm:
			g.movImm(rcx, in.imm)
			g.alu(xCmp, true, g.srcReg(rax, in.b), xr(rcx))
		default:
			g.alu(xCmp, wide, g.srcReg(rax, in.b), g.src(in.c))
		}
		g.setTo(in.a, intConds[k])
	case w >= 0x5b && w <= 0x66: // float comparisons
		g.floatCmp(in, w)
	case w == 0x67 || w == 0x79: // clz
		wide := w == 0x79
		g.movImm(rcx, math.MaxUint64)
		if !wide {
			g.movImm(rcx, math.MaxUint32)
		}
		g.ins(0, wide, rax, g.src(in.b), false, 0x0f, 0xbd) // bsr
		g.ins(0, wide, rax, xr(rcx), false, 0x0f, 0x44)     // cmovz
		g.ins(0, wide, 3, xr(rax), false, 0xf7)             // neg
		bits := int32(31)
		if wide {
			bits = 63
		}
		g.aluImm(xAdd, wide, xr(rax), bits)
		g.st64(in.a, rax)
	case w == 0x68 || w == 0x7a: // ctz
		wide := w == 0x7a
		n := uint64(32)
		if wide {
			n = 64
		}
		if hasBMI {
			d := g.dest(in.a)
			g.ins(0xf3, wide, d, g.src(in.b), false, 0x0f, 0xbc) // tzcnt
			g.st64(in.a, d)
			break
		}
		g.movImm(rcx, n)
		g.ins(0, wide, rax, g.src(in.b), false, 0x0f, 0xbc) // bsf
		g.ins(0, wide, rax, xr(rcx), false, 0x0f, 0x44)     // cmovz
		g.st64(in.a, rax)
	case w == 0x69 || w == 0x7b: // popcnt
		if !hasPOPCNT {
			return false
		}
		d := g.dest(in.a)
		g.ins(0xf3, w == 0x7b, d, g.src(in.b), false, 0x0f, 0xb8)
		g.st64(in.a, d)
	case w >= 0x6a && w <= 0x78 || w >= 0x7c && w <= 0x8a:
		g.intBinary(in, w, imm)
	case w >= 0x8b && w <= 0x98 || w >= 0x99 && w <= 0xa6:
		return g.floatOp(in, w)
	default:
		return g.convert(in, w)
	}
	return true
}

func (g *gen) intBinary(in *instr, w byte, imm bool) {
	wide := w >= 0x7c
	k := w
	if wide {
		k = w - 0x7c + 0x6a
	}
	// the second operand: a slot, or the constant as an immediate or in RCX
	second := func() (xop, bool) {
		if !imm {
			return g.src(in.c), true
		}
		if !wide || fits32(in.imm) {
			return xop{}, false
		}
		g.movImm(rcx, in.imm)
		return xr(rcx), true
	}
	switch k {
	case 0x6a, 0x6b, 0x71, 0x72, 0x73: // add sub and or xor
		x := uint8(xAdd)
		switch k {
		case 0x6b:
			x = xSub
		case 0x71:
			x = xAnd
		case 0x72:
			x = xOr
		case 0x73:
			x = xXor
		}
		if (k == 0x6a || k == 0x6b) && g.leaAdd(in, k, wide, imm) {
			break
		}
		d := g.binDest(in, imm, x != xSub)
		if d.swap {
			g.alu(x, wide, d.r, g.src(in.b))
		} else {
			g.first(d.r, wide, in)
			if o, ok := second(); ok {
				g.alu(x, wide, d.r, o)
			} else {
				g.aluImm(x, wide, xr(d.r), int32(in.imm))
			}
		}
		g.st64(in.a, d.r)
	case 0x6c: // mul
		d := g.binDest(in, imm, true)
		switch o, ok := second(); {
		case d.swap:
			g.ins(0, wide, d.r, g.src(in.b), false, 0x0f, 0xaf)
		case ok:
			g.first(d.r, wide, in)
			g.ins(0, wide, d.r, o, false, 0x0f, 0xaf)
		default:
			g.ins(0, wide, d.r, g.src(in.b), false, 0x69)
			g.imm32(int32(in.imm))
		}
		g.st64(in.a, d.r)
	case 0x74, 0x75, 0x76, 0x77, 0x78: // shl shr_s shr_u rotl rotr
		sub := [...]uint8{4, 7, 5, 0, 1}[k-0x74]
		if !imm && k <= 0x76 && hasBMI {
			d := g.dest(in.a)
			pre := [...]byte{vex66, vexF3, vexF2}[k-0x74] // shlx, sarx, shrx
			g.vex(pre, vex0F38, wide, 0xf7, d, g.srcReg(rcx, in.c), g.src(in.b))
			g.st64(in.a, d)
			break
		}
		if !imm {
			g.ld32(rcx, in.c)
		}
		d := g.dest(in.a)
		g.first(d, wide, in)
		if imm {
			g.ins(0, wide, sub, xr(d), false, 0xc1)
			g.raw(byte(in.imm))
		} else {
			g.ins(0, wide, sub, xr(d), false, 0xd3)
		}
		g.st64(in.a, d)
	case 0x6d, 0x6e, 0x6f, 0x70: // div_s div_u rem_s rem_u
		signed := k == 0x6d || k == 0x6f
		rem := k >= 0x6f
		g.mov(wide, rcx, g.src(in.c))
		g.ins(0, wide, rcx, xr(rcx), false, 0x85) // test
		if rem {
			g.trapIf(ccE, TrapRemByZero)
		} else {
			g.trapIf(ccE, TrapDivByZero)
		}
		g.mov(wide, rax, g.src(in.b))
		var special, done int
		if signed {
			g.aluImm(xCmp, wide, xr(rcx), -1)
			normal := g.jcc(ccNE)
			if rem {
				g.movImm(rdx, 0)
				special = g.jmp()
			} else {
				if wide {
					g.movImm(rdx, 1<<63)
					g.alu(xCmp, true, rax, xr(rdx))
				} else {
					g.aluImm(xCmp, false, xr(rax), math.MinInt32)
				}
				g.trapIf(ccE, TrapIntOverflow)
			}
			g.here(normal)
			if wide {
				g.raw(0x48, 0x99) // cqo
			} else {
				g.raw(0x99) // cdq
			}
			g.ins(0, wide, 7, xr(rcx), false, 0xf7) // idiv
		} else {
			g.movImm(rdx, 0)
			g.ins(0, wide, 6, xr(rcx), false, 0xf7) // div
		}
		if special != 0 {
			g.here(special)
		}
		_ = done
		if rem {
			if !wide {
				g.mov(false, rdx, xr(rdx)) // zero the upper half
			}
			g.st64(in.a, rdx)
		} else {
			g.st64(in.a, rax)
		}
	}
}

// A binDest is the register to compute a binary instruction's result in,
// and whether its second operand is there already (swap: a = c op b).
type binDest struct {
	r    uint8
	swap bool
}

// binDest is where to compute in's result: the register of its slot a,
// unless that has its second operand, which a commutative operation takes
// as its first.
func (g *gen) binDest(in *instr, imm, commutes bool) binDest {
	d := g.dest(in.a)
	c, ok := g.rg(in.c)
	if imm || !ok || c != d {
		return binDest{r: d}
	}
	if b, ok := g.rg(in.b); ok && b == d {
		return binDest{r: d}
	}
	if commutes {
		return binDest{r: d, swap: true}
	}
	return binDest{r: rax}
}

// leaAdd compiles an addition or the subtraction of a constant as an LEA,
// if that saves a move.
func (g *gen) leaAdd(in *instr, k byte, wide, imm bool) bool {
	b, ok := g.rg(in.b)
	d := g.dest(in.a)
	if !ok || b == d {
		return false
	}
	if !imm {
		c, ok := g.rg(in.c)
		if !ok || c == d || k != 0x6a {
			return false
		}
		g.lea(wide, d, xmi(b, c, 0, 0))
		g.st64(in.a, d)
		return true
	}
	v := int64(in.imm)
	if !wide {
		v = int64(int32(in.imm))
	}
	if k == 0x6b {
		v = -v
	}
	if v != int64(int32(v)) {
		return false
	}
	g.lea(wide, d, xm(b, int32(v)))
	g.st64(in.a, d)
	return true
}

// first puts in's first operand in register d.
func (g *gen) first(d uint8, wide bool, in *instr) {
	if r, ok := g.rg(in.b); !ok || r != d {
		g.mov(wide, d, g.src(in.b))
	}
}

func (g *gen) floatCmp(in *instr, w byte) {
	double := w >= 0x61
	k := w - 0x5b
	pre, kind := byte(0), uint8(kF32)
	if double {
		k = w - 0x61
		pre, kind = 0x66, kF64
	}
	x, y := in.b, in.c
	cc := ccA
	switch k {
	case 2, 4: // lt, le: the other way round
		x, y = y, x
		if k == 4 {
			cc = ccAE
		}
	case 5:
		cc = ccAE
	}
	r, ok := g.xg(x)
	if !ok {
		r = xmm0
		g.ldF(r, x, kind)
	}
	g.sse(pre, false, r, g.fsrc(y), 0x2e) // ucomis
	if g.fuses(g.fn, g.pc, in.a, k >= 2) {
		switch k {
		case 0:
			g.fused = fusedCond{pc: g.pc + 1, cc: ccE, ordered: true}
		case 1:
			g.fused = fusedCond{pc: g.pc + 1, cc: ccNE, unordered: true}
		default:
			g.fused = fusedCond{pc: g.pc + 1, cc: cc}
		}
		return
	}
	switch k {
	case 0:
		g.setcc(ccE, rax)
		g.setcc(ccNP, rcx)
		g.alu(xAnd, false, rax, xr(rcx))
	case 1:
		g.setcc(ccNE, rax)
		g.setcc(ccP, rcx)
		g.alu(xOr, false, rax, xr(rcx))
	default:
		g.setcc(cc, rax)
	}
	d := g.dest(in.a)
	g.ins(0, false, d, xr(rax), true, 0x0f, 0xb6) // movzx d, al
	g.st64(in.a, d)
}

func (g *gen) floatOp(in *instr, w byte) bool {
	kind := uint8(kF32)
	k := w - 0x8b
	pre, vpre := byte(0xf3), byte(vexF3)
	if w >= 0x99 {
		kind = kF64
		k = w - 0x99
		pre, vpre = 0xf2, vexF2
	}
	double := kind == kF64
	d := g.fdest(in.a)
	switch k {
	case 0, 1, 13: // abs, neg, copysign: of the bits
		sign := uint64(1) << 63
		if !double {
			sign = 1<<31 | 1<<63
		}
		if k == 13 {
			g.ldF(xmm1, in.c, kind)
		}
		x := d
		if k == 13 {
			x = xmm0
		}
		g.ldF(x, in.b, kind)
		switch k {
		case 0:
			g.vpoolOp(0x54, x, ^sign, ^sign) // andps
		case 1:
			g.vpoolOp(0x57, x, sign, sign) // xorps
		default:
			g.vpoolOp(0x54, xmm0, ^sign, ^sign)
			g.vpoolOp(0x54, xmm1, sign, sign)
			g.sse(0, false, xmm0, xr(xmm1), 0x56) // orps
		}
		g.stF(in.a, x, kind)
	case 2, 3, 4, 5: // ceil floor trunc nearest
		if !hasSSE41 {
			return false
		}
		mode := [...]byte{2, 1, 3, 0}[k-2] | 8
		op := byte(0x0a)
		if double {
			op = 0x0b
		}
		if hasAVX {
			g.vex(vex66, vex0F3A, false, op, d, d, g.fsrc(in.b))
		} else {
			g.ins(0x66, false, d, g.fsrc(in.b), false, 0x0f, 0x3a, op)
		}
		g.raw(mode)
		g.stF(in.a, d, kind)
	case 6: // sqrt
		if hasAVX {
			g.vex(vpre, vex0F, false, 0x51, d, d, g.fsrc(in.b))
		} else {
			g.sse(pre, false, d, g.fsrc(in.b), 0x51)
		}
		g.stF(in.a, d, kind)
	case 7, 8, 9, 10: // add sub mul div
		op := [...]byte{0x58, 0x5c, 0x59, 0x5e}[k-7]
		if hasAVX {
			b, ok := g.xg(in.b)
			if !ok {
				b = xmm0
				g.ldF(b, in.b, kind)
			}
			g.vex(vpre, vex0F, false, op, d, b, g.fsrc(in.c))
			g.stF(in.a, d, kind)
			break
		}
		if c, ok := g.xg(in.c); ok && c == d { // the result's register has the second operand
			if b, ok := g.xg(in.b); !ok || b != d {
				d = xmm0
			}
		}
		g.ldF(d, in.b, kind)
		g.sse(pre, false, d, g.fsrc(in.c), op)
		g.stF(in.a, d, kind)
	case 11, 12: // min, max
		g.ldF(xmm0, in.b, kind)
		g.ldF(xmm1, in.c, kind)
		ppre := byte(0)
		if double {
			ppre = 0x66
		}
		g.sse(ppre, false, xmm0, xr(xmm1), 0x2e) // ucomis
		nan := g.jcc(ccP)
		ne := g.jcc(ccNE)
		// equal, maybe zeros of either sign: min ors the signs, max ands them
		bitop := byte(0x56)
		if k == 12 {
			bitop = 0x54
		}
		g.sse(ppre, false, xmm0, xr(xmm1), bitop)
		d1 := g.jmp()
		g.here(ne)
		op := byte(0x5d)
		if k == 12 {
			op = 0x5f
		}
		g.sse(pre, false, xmm0, xr(xmm1), op)
		d2 := g.jmp()
		g.here(nan)
		g.sse(pre, false, xmm0, xr(xmm1), 0x58) // add: a NaN of either
		g.here(d1)
		g.here(d2)
		g.stF(in.a, xmm0, kind)
	}
	return true
}

// loadDouble puts the value of slot s, an f32 (f) or an f64, in XMM0 as
// an f64.
func (g *gen) loadDouble(s uint32, f bool) {
	if f {
		g.sse(0xf3, false, xmm0, g.fsrc(s), 0x5a) // cvtss2sd
	} else {
		g.ldF64(xmm0, s)
	}
}

func (g *gen) cmpPool(k int) { g.ssePool(0x66, false, xmm0, k, 0x2e) } // ucomisd xmm0, [k]

func (g *gen) convert(in *instr, w byte) bool {
	switch w {
	case 0xa8, 0xa9, 0xaa, 0xab, 0xae, 0xaf, 0xb0, 0xb1: // trapping truncations
		g.loadDouble(in.b, w == 0xa8 || w == 0xa9 || w == 0xae || w == 0xaf)
		g.sse(0x66, false, xmm0, xr(xmm0), 0x2e)
		g.trapIf(ccP, TrapInvalidConversion)
		var lo, hi int
		loCC := ccBE
		switch w {
		case 0xa8, 0xaa:
			lo, hi = pMinI32m1, p2e31
		case 0xa9, 0xab:
			lo, hi = pMinus1, p2e32
		case 0xae, 0xb0:
			lo, hi, loCC = pMinI64, p2e63, ccB
		default:
			lo, hi = pMinus1, p2e64
		}
		g.cmpPool(lo)
		g.trapIf(loCC, TrapInvalidConversion)
		g.cmpPool(hi)
		g.trapIf(ccAE, TrapInvalidConversion)
		switch w {
		case 0xa8, 0xaa:
			g.sse(0xf2, false, rax, xr(xmm0), 0x2c) // cvttsd2si eax
		case 0xaf, 0xb1:
			g.truncU64()
		default:
			g.sse(0xf2, true, rax, xr(xmm0), 0x2c) // cvttsd2si rax
		}
		g.st64(in.a, rax)
	case 0xac:
		d := g.dest(in.a)
		g.ins(0, true, d, g.src(in.b), false, 0x63) // movsxd
		g.st64(in.a, d)
	case 0xb2, 0xb3, 0xb4, 0xb5, 0xb7, 0xb8, 0xb9, 0xba: // to float
		double := w >= 0xb7
		pre := byte(0xf3)
		if double {
			pre = 0xf2
		}
		g.vzero(xmm0)
		switch w {
		case 0xb2, 0xb7:
			g.sse(pre, false, xmm0, g.src(in.b), 0x2a)
		case 0xb3, 0xb8:
			g.ld32(rax, in.b)
			g.sse(pre, true, xmm0, xr(rax), 0x2a)
		case 0xb4, 0xb9:
			g.sse(pre, true, xmm0, g.src(in.b), 0x2a)
		default: // from u64: halve what does not fit, keeping its last bit
			g.ld64(rax, in.b)
			g.ins(0, true, rax, xr(rax), false, 0x85)
			big := g.jcc(ccS)
			g.sse(pre, true, xmm0, xr(rax), 0x2a)
			done := g.jmp()
			g.here(big)
			g.mov(true, rcx, xr(rax))
			g.ins(0, true, 5, xr(rcx), false, 0xd1) // shr rcx, 1
			g.aluImm(xAnd, false, xr(rax), 1)
			g.alu(xOr, true, rcx, xr(rax))
			g.sse(pre, true, xmm0, xr(rcx), 0x2a)
			g.sse(pre, false, xmm0, xr(xmm0), 0x58) // add to itself
			g.here(done)
		}
		if double {
			g.stF64(in.a, xmm0)
		} else {
			g.stF32(in.a, xmm0)
		}
	case 0xb6: // demote
		g.sse(0xf2, false, xmm0, g.fsrc(in.b), 0x5a)
		g.stF32(in.a, xmm0)
	case 0xbc, 0xbd, 0xbe, 0xbf: // reinterpretations
		g.copySlot(in.a, in.b)
	case 0xbb: // promote
		g.sse(0xf3, false, xmm0, g.fsrc(in.b), 0x5a)
		g.stF64(in.a, xmm0)
	case 0xc0, 0xc1, 0xc2, 0xc3: // extend8_s, extend16_s
		op := byte(0xbe)
		if w&1 != 0 {
			op = 0xbf
		}
		d := g.dest(in.a)
		g.ins(0, w >= 0xc2, d, g.src(in.b), true, 0x0f, op)
		g.st64(in.a, d)
	case 0xc4:
		d := g.dest(in.a)
		g.ins(0, true, d, g.src(in.b), false, 0x63)
		g.st64(in.a, d)
	default:
		return false
	}
	return true
}

// truncU64 truncates the f64 in XMM0, in [0, 2^64), to RAX.
func (g *gen) truncU64() {
	g.cmpPool(p2e63)
	big := g.jcc(ccAE)
	g.sse(0xf2, true, rax, xr(xmm0), 0x2c)
	done := g.jmp()
	g.here(big)
	g.ssePool(0xf2, false, xmm0, p2e63, 0x5c) // subsd
	g.sse(0xf2, true, rax, xr(xmm0), 0x2c)
	g.ins(0, true, 7, xr(rax), false, 0x0f, 0xba) // btc rax, 63
	g.raw(63)
	g.here(done)
}

// truncSat compiles the saturating truncations (prefix 0xfc, 0 to 7).
func (g *gen) truncSat(in *instr, sub byte) {
	g.loadDouble(in.b, sub&2 == 0)
	var lo, hi int
	var min, max uint64
	switch sub {
	case 0, 2:
		lo, hi, min, max = pMinI32, pMaxI32, 1<<31, math.MaxInt32
	case 1, 3:
		lo, hi, min, max = pZero, pMaxU32, 0, math.MaxUint32
	case 4, 6:
		lo, hi, min, max = pMinI64, p2e63, 1<<63, math.MaxInt64
	default:
		lo, hi, min, max = pZero, p2e64, 0, math.MaxUint64
	}
	g.movImm(rax, 0)
	g.sse(0x66, false, xmm0, xr(xmm0), 0x2e)
	nan := g.jcc(ccP)
	g.cmpPool(lo)
	below := g.jcc(ccBE)
	g.cmpPool(hi)
	above := g.jcc(ccAE)
	switch sub {
	case 0, 2:
		g.sse(0xf2, false, rax, xr(xmm0), 0x2c)
	case 7, 5:
		g.truncU64()
	default:
		g.sse(0xf2, true, rax, xr(xmm0), 0x2c)
	}
	d1 := g.jmp()
	g.here(below)
	g.movImm(rax, min)
	d2 := g.jmp()
	g.here(above)
	g.movImm(rax, max)
	g.here(nan)
	g.here(d1)
	g.here(d2)
	if sub == 0 || sub == 2 {
		g.mov(false, rax, xr(rax))
	}
	g.st64(in.a, rax)
}
