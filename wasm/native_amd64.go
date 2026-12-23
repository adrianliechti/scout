//go:build linux || darwin || windows

package wasm

import (
	"encoding/binary"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/cpu"

	"github.com/adrianliechti/scout/internal/host"
)

// The x86-64 code generator. Each instruction (ops.go) becomes a few
// machine instructions that read its operands from the frame (RBP + 8*slot)
// or from the registers that hold slots, and write its result there. R12
// is the thread's state block, R15 the instance's context, R13 the
// memory's descriptor and R14 its base, which the code loads again after
// every call. RBX counts the fuel down. R8 to R11, RSI and RDI hold
// integer slots, XMM8 to XMM15 float slots (regs.go). RAX, RCX, RDX and
// XMM0 to XMM7 are scratch; a function without vector instructions uses
// XMM0 and XMM1 alone, and XMM2 to XMM5 for the temps' cache and XMM6 and
// XMM7 for floats too.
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
)

func slot(s uint32) xop                { return xm(rbp, int32(8*s)) }
func tsWord(i int) xop                 { return xm(r12, int32(8*i)) }
func ctxWord(i int) xop                { return xm(r15, int32(8*i)) }
func memAt(index uint8) xop            { return xmi(r14, index, 0, 0) }
func fieldOf(r uint8, off uintptr) xop { return xm(r, int32(off)) }

// genStubs makes the code that all compiled code shares: entry runs a
// function (tsTarget), exit leaves for the host and resume goes back; direct
// is for calls by other machine code (Direct).
func genStubs() (code []byte, entry, resume, exit, entryRet, direct int) {
	var a x86
	entry = a.pos()
	a.movTo(true, tsWord(tsGoSP), rsp)
	a.mov(true, rsp, tsWord(tsSP))
	a.mov(true, r15, tsWord(tsCtx))
	a.mov(true, r13, ctxWord(ctxMem))
	a.mov(true, r14, xm(r13, 0))
	a.mov(true, rbp, tsWord(tsFP))
	a.mov(true, rbx, tsWord(tsFuel))
	a.ins(0, false, 2, tsWord(tsTarget), false, 0xff) // call [r12+tsTarget]
	entryRet = a.pos()
	a.movTo(true, tsWord(tsFuel), rbx)
	a.storeImm(tsWord(tsExit), exitDone)
	a.movTo(true, tsWord(tsSP), rsp)
	a.mov(true, rsp, tsWord(tsGoSP))
	a.ret()

	exit = a.pos()
	a.movTo(true, tsWord(tsSP), rsp)
	a.movTo(true, tsWord(tsFP), rbp)
	a.movTo(true, tsWord(tsCtx), r15)
	a.movTo(true, tsWord(tsFuel), rbx)
	a.mov(true, rsp, tsWord(tsGoSP))
	a.ret()

	resume = a.pos()
	a.movTo(true, tsWord(tsGoSP), rsp)
	a.mov(true, rsp, tsWord(tsSP))
	a.mov(true, rbp, tsWord(tsFP))
	a.mov(true, rbx, tsWord(tsFuel))
	a.mov(true, r15, tsWord(tsCtx))
	a.mov(true, r13, ctxWord(ctxMem))
	a.mov(true, r14, xm(r13, 0))
	a.ret()

	direct = a.pos()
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
	return a.b, entry, resume, exit, entryRet, direct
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
	calls []struct{ at, fn int } // calls of the module's functions
	pool  []struct{ at, k int }  // RIP operands of the pool
	exits []int                  // RIP operands of the exit slot
	vpool []vpoolRef             // RIP operands of vector constants
	sites []nsite
	regs
	cold []func() // code out of the way, after the function's
}

// slotRegs are the registers that hold slots.
var slotRegs = [...]uint32{r8, r9, r10, r11, rsi, rdi}

// floatRegs are the XMM registers that hold floats: XMM8 to XMM15, and in
// a function without vector instructions, which use XMM2 to XMM7 as
// scratch, XMM6 and XMM7 too; XMM2 to XMM5 are then the temps' cache.
var floatRegs = [...]uint32{8, 9, 10, 11, 12, 13, 14, 15, 6, 7}

var cacheRegs = [...]uint32{xmm2, xmm3, xmm4, xmm5}

// usesSIMD says whether fc has vector instructions.
func usesSIMD(fc *funcCode) bool {
	for _, in := range fc.ins {
		if in.op >= opSIMD && in.op < opSIMD+0x100 {
			return true
		}
	}
	return false
}

// genModule compiles the module's functions into code mapped to run.
func genModule(m *Module, exitAddr uintptr) (nc *nativeCode, err error) {
	g := &gen{m: m}
	// the exit's address, for every call of it
	g.b = binary.LittleEndian.AppendUint64(g.b, uint64(exitAddr))
	// trap stubs
	trapAt := make([]int, len(trapMessages))
	for c := range trapMessages {
		trapAt[c] = g.pos()
		g.storeImm(tsWord(tsArg), uint64(c))
		g.storeImm(tsWord(tsExit), exitTrap)
		g.callExitRaw()
		g.ud2()
	}
	// the functions, a piece at a time
	ps := pieces(m)
	gens := make([]*gen, len(ps))
	errs := make([]error, len(ps))
	starts := make([]int, len(m.code))
	eachPiece(len(ps), func(k int) {
		defer func() {
			if r := recover(); r != nil {
				errs[k] = fmt.Errorf("wasm: compile: %v", r)
			}
		}()
		pg := &gen{m: m}
		pg.b = make([]byte, 0, codeEstimate(m, ps[k]))
		for i := ps[k][0]; i < ps[k][1]; i++ {
			for pg.pos()%16 != 0 {
				pg.raw(0xcc)
			}
			starts[i] = pg.pos()
			pg.function(m.code[i])
		}
		gens[k] = pg
	})
	total := len(g.b) + 8*len(poolValues) + 8
	for k, pg := range gens {
		if errs[k] != nil {
			return nil, errs[k]
		}
		total += len(pg.b) + 16 + 16*len(pg.vpool)
	}
	g.b = append(make([]byte, 0, total), g.b...)
	for k, pg := range gens {
		for g.pos()%16 != 0 {
			g.raw(0xcc)
		}
		base := g.pos()
		g.b = append(g.b, pg.b...)
		for i := ps[k][0]; i < ps[k][1]; i++ {
			starts[i] += base
		}
		for _, t := range pg.traps {
			t.at += base
			g.traps = append(g.traps, t)
		}
		for _, c := range pg.calls {
			c.at += base
			g.calls = append(g.calls, c)
		}
		for _, p := range pg.pool {
			p.at += base
			g.pool = append(g.pool, p)
		}
		for _, at := range pg.exits {
			g.exits = append(g.exits, at+base)
		}
		for _, v := range pg.vpool {
			v.at += base
			g.vpool = append(g.vpool, v)
		}
	}
	for g.pos()%8 != 0 {
		g.raw(0xcc)
	}
	poolAt := g.pos()
	for _, v := range poolValues {
		g.b = binary.LittleEndian.AppendUint64(g.b, math.Float64bits(v))
	}
	// the vector constants, each once
	for g.pos()%16 != 0 {
		g.raw(0xcc)
	}
	vAt := map[[2]uint64]int{}
	for _, v := range g.vpool {
		at, ok := vAt[v.v]
		if !ok {
			at = g.pos()
			vAt[v.v] = at
			g.b = binary.LittleEndian.AppendUint64(g.b, v.v[0])
			g.b = binary.LittleEndian.AppendUint64(g.b, v.v[1])
		}
		g.put32(v.at, at-v.at-4)
	}
	for _, t := range g.traps {
		g.bind(t.at, trapAt[t.code])
	}
	for _, c := range g.calls {
		g.bind(c.at, starts[c.fn-m.importedFuncs])
	}
	for _, p := range g.pool {
		g.put32(p.at, poolAt+8*p.k-p.at-4)
	}
	for _, at := range g.exits {
		g.put32(at, 0-at-4)
	}
	mapped, err := host.MapCode(pageRound(len(g.b)))
	if err != nil {
		return nil, err
	}
	host.BeginWrite()
	copy(mapped, g.b)
	host.EndWrite(unsafe.Pointer(&mapped[0]), len(g.b))
	nc = &nativeCode{code: mapped, base: uintptr(unsafe.Pointer(&mapped[0])), funcs: m.code}
	for i, fc := range m.code {
		fc.start = uint32(starts[i])
	}
	return nc, nil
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
	g.storeImm(tsWord(tsExit), exitWord(kind, g.fn, pc))
	g.callExitRaw()
	g.site(pc)
	if kind != exitThrow {
		g.reload(math.MaxUint32)
	}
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
	g.branches = append(g.branches, struct{ at, pc int }{at, pc})
}

// fuel counts down the fuel, and leaves for the host when it is out, out
// of the way at the function's end.
func (g *gen) fuel(pc int) {
	g.ins(0, true, 1, xr(rbx), false, 0xff) // dec rbx
	out := g.jcc(ccE)
	back := g.pos()
	dirty := g.dirty
	g.cold = append(g.cold, func() {
		g.here(out)
		g.dirty = dirty
		g.exitTo(exitCheck, pc)
		g.bind(g.jmp(), back)
	})
}

func (g *gen) function(fc *funcCode) {
	g.fn = fc
	g.start = g.pos()
	g.pcOff = make([]uint32, len(fc.ins)+1)
	g.branches, g.tables, g.sites = g.branches[:0], g.tables[:0], nil
	g.caching, g.cregs, g.regs.store = !usesSIMD(fc), cacheRegs[:], g.store
	if g.caching {
		g.assign(fc, slotRegs[:], floatRegs[:])
	} else {
		g.assign(fc, slotRegs[:], floatRegs[:8])
	}
	// the prologue: fuel, room on the stacks, locals zero
	g.fuel(0)
	g.lea(true, rax, slot(uint32(fc.frameSize)))
	g.alu(xCmp, true, rax, tsWord(tsStackEnd))
	g.trapIf(ccA, TrapStackExhausted)
	g.alu(xCmp, true, rsp, tsWord(tsLimit))
	g.trapIf(ccB, TrapStackExhausted)
	if n := fc.localSlots - fc.paramSlots; n > 0 {
		if n <= 8 {
			g.movImm(rax, 0)
			for s := fc.paramSlots; s < fc.localSlots; s++ {
				g.movTo(true, slot(uint32(s)), rax)
			}
		} else {
			g.lea(true, rdi, slot(uint32(fc.paramSlots)))
			g.movImm(rcx, uint64(n))
			g.movImm(rax, 0)
			g.raw(0xf3, 0x48, 0xab) // rep stosq
		}
	}
	for _, h := range g.held {
		switch {
		case int(h.s) < fc.paramSlots:
			g.load(h)
		case int(h.s) >= fc.localSlots:
		case h.kind == kGP:
			g.ins(0, false, uint8(h.r), xr(uint8(h.r)), false, 0x33) // xor r32, r32
		default:
			g.sse(0, false, uint8(h.r), xr(uint8(h.r)), 0x57) // xorps
		}
	}
	for pc := range fc.ins {
		if g.targets[pc] {
			g.storeCache()
		}
		if g.catches[pc] {
			g.flush()
		}
		g.pcOff[pc] = uint32(g.pos() - g.start)
		g.label(pc)
		g.instr(pc, &fc.ins[pc])
	}
	g.pcOff[len(fc.ins)] = uint32(g.pos() - g.start)
	for _, f := range g.cold {
		f()
	}
	g.cold = g.cold[:0]
	g.check()
	for _, b := range g.branches {
		g.bind(b.at, g.start+int(g.pcOff[b.pc]))
	}
	for _, t := range g.tables {
		g.put32(t.at, g.start+int(g.pcOff[t.pc])-t.base)
	}
	fc.pcOff = g.pcOff
	fc.sites = g.sites
	fc.classes = nil
}

// rg is the general register that holds slot s.
func (g *gen) rg(s uint32) (uint8, bool) {
	r, ok := g.reg(s)
	return uint8(r), ok
}

// xg is the XMM register that holds slot s, an f64 (double) or an f32.
func (g *gen) xg(s uint32) (x uint8, double, ok bool) {
	r, double, ok := g.freg(s)
	return uint8(r), double, ok
}

// store writes held slot h's register to the frame.
func (g *gen) store(h heldReg) {
	switch h.kind {
	case kGP:
		g.movTo(true, slot(h.s), uint8(h.r))
	case kF64:
		g.sse(0xf2, false, uint8(h.r), slot(h.s), 0x11) // movsd
	default:
		g.sse(0xf3, false, uint8(h.r), slot(h.s), 0x11) // movss
		g.ins(0, false, 0, xm(rbp, int32(8*h.s)+4), false, 0xc7)
		g.imm32(0)
	}
}

// load loads held slot h's register from the frame.
func (g *gen) load(h heldReg) {
	switch h.kind {
	case kGP:
		g.mov(true, uint8(h.r), slot(h.s))
	case kF64:
		g.sse(0xf2, false, uint8(h.r), slot(h.s), 0x10) // movsd
	default:
		g.sse(0xf3, false, uint8(h.r), slot(h.s), 0x10) // movss
	}
}

// flush stores the registers that may differ from the frame.
func (g *gen) flush() {
	g.storeCache()
	g.each(g.dirty, g.store)
	g.dirty = 0
}

// toCache keeps XMM r's float of slot s in the temps' cache; false if it
// cannot.
func (g *gen) toCache(s uint32, r uint8, kind uint8) bool {
	c, ok := g.cacheFor(s, kind)
	if ok && uint8(c) != r {
		g.sse(0, false, uint8(c), xr(r), 0x28) // movaps
	}
	return ok
}

// reload loads the registers of the slots below limit from the frame.
func (g *gen) reload(limit uint32) {
	for i, h := range g.held {
		if h.s < limit {
			if g.dirty&(1<<i) != 0 {
				panic(errHeld)
			}
			g.load(h)
		}
	}
}

// label begins instruction pc, which branches may reach.
func (g *gen) label(pc int) {
	if g.catches[pc] {
		g.reload(math.MaxUint32)
		return
	}
	g.atLabel(pc)
}

// branching stores the temps' cache before a branch, and the registers
// before one to where caught exceptions go on.
func (g *gen) branching(in *instr) {
	switch op := in.op; {
	case isBranch(op):
		g.storeCache()
		if g.catches[in.imm] {
			g.flush()
		}
	case op == opBrTable:
		g.storeCache()
		for _, t := range g.fn.brTables[in.imm] {
			if g.catches[t] {
				g.flush()
				return
			}
		}
	case op == opCheck:
		g.storeCache()
	}
}

// src is the operand to read integer slot s from.
func (g *gen) src(s uint32) xop {
	if r, ok := g.rg(s); ok {
		return xr(r)
	}
	g.noReg(s)
	g.uncache(s, true)
	return slot(s)
}

// fsrc is the operand to read float slot s from.
func (g *gen) fsrc(s uint32) xop {
	if x, _, ok := g.xg(s); ok {
		return xr(x)
	}
	if x, _, ok := g.cached(s); ok {
		return xr(uint8(x))
	}
	g.noReg(s)
	return slot(s)
}

// fslot is the frame operand of slot s, which no register holds.
func (g *gen) fslot(s uint32) xop {
	g.noReg(s)
	g.uncache(s, true)
	return slot(s)
}

// vlane is the frame operand of the bytes at off in vector slot s.
func (g *gen) vlane(s uint32, off int32) xop {
	g.noReg(s)
	g.noReg(s + 1)
	g.uncache(s, true)
	g.uncache(s+1, true)
	return xm(rbp, int32(8*s)+off)
}

// stImm stores the word v to slot s.
func (g *gen) stImm(s uint32, v uint64) {
	g.uncache(s, false)
	if _, _, ok := g.xg(s); ok {
		g.movImm(rax, v)
		g.st64(s, rax)
		return
	}
	r, ok := g.rg(s)
	if !ok {
		g.storeImm(slot(s), v)
		return
	}
	g.movImm(r, v)
	if g.wrote(s) {
		g.movTo(true, slot(s), r)
	}
}

// Operands.

// ld32 puts the low half of slot s in r, the upper half zero.
func (g *gen) ld32(r uint8, s uint32) {
	if x, ok := g.floatReg(s); ok {
		g.sse(0x66, false, x, xr(r), 0x7e) // movd r32, xmm
		return
	}
	g.mov(false, r, g.src(s))
}

// floatReg is the XMM register, held or cached, that has float slot s.
func (g *gen) floatReg(s uint32) (uint8, bool) {
	if x, _, ok := g.xg(s); ok {
		return x, true
	}
	x, _, ok := g.cached(s)
	return uint8(x), ok
}

// ld64 puts slot s in r.
func (g *gen) ld64(r uint8, s uint32) {
	if x, double, ok := g.xg(s); ok {
		g.sse(0x66, double, x, xr(r), 0x7e) // movq r, xmm (movd for an f32)
		return
	}
	if x, kind, ok := g.cached(s); ok {
		g.sse(0x66, kind == kF64, uint8(x), xr(r), 0x7e)
		return
	}
	if h, ok := g.rg(s); !ok || h != r {
		g.mov(true, r, g.src(s))
	}
}

// st64 writes register r to slot s, to its register if it has one.
func (g *gen) st64(s uint32, r uint8) {
	g.uncache(s, false)
	if x, double, ok := g.xg(s); ok {
		g.sse(0x66, double, x, xr(r), 0x6e) // movq xmm, r (movd for an f32)
		if g.wrote(s) {
			g.movTo(true, slot(s), r)
		}
		return
	}
	h, ok := g.rg(s)
	if !ok {
		g.movTo(true, slot(s), r)
		return
	}
	if h != r {
		g.mov(true, h, xr(r))
	}
	if g.wrote(s) {
		g.movTo(true, slot(s), r)
	}
}

// stF32 writes XMM r's f32 to slot s, its upper half zero in the frame.
func (g *gen) stF32(s uint32, r uint8) {
	if x, _, ok := g.xg(s); ok {
		if x != r {
			g.sse(0, false, x, xr(r), 0x28) // movaps
		}
		if g.wrote(s) {
			g.store(heldReg{s: s, r: uint32(x), kind: kF32})
		}
		return
	}
	if g.toCache(s, r, kF32) {
		return
	}
	g.sse(0x66, false, r, xr(rax), 0x7e) // movd eax, xmm
	g.st64(s, rax)
}

// stF64 writes XMM r's f64 to slot s.
func (g *gen) stF64(s uint32, r uint8) {
	if x, _, ok := g.xg(s); ok {
		if x != r {
			g.sse(0, false, x, xr(r), 0x28) // movaps
		}
		if g.wrote(s) {
			g.sse(0xf2, false, x, slot(s), 0x11)
		}
		return
	}
	if g.toCache(s, r, kF64) {
		return
	}
	g.uncache(s, false)
	g.noReg(s)
	g.sse(0xf2, false, r, slot(s), 0x11)
}

// ldF32 and ldF64 put float slot s in XMM r.
func (g *gen) ldF32(r uint8, s uint32) {
	if x, ok := g.floatReg(s); ok {
		if x != r {
			g.sse(0, false, r, xr(x), 0x28)
		}
		return
	}
	g.sse(0xf3, false, r, g.fslot(s), 0x10)
}

func (g *gen) ldF64(r uint8, s uint32) {
	if x, ok := g.floatReg(s); ok {
		if x != r {
			g.sse(0, false, r, xr(x), 0x28)
		}
		return
	}
	g.sse(0xf2, false, r, g.fslot(s), 0x10)
}

// copySlots copies n slots from src on to dst on.
func (g *gen) copySlots(dst, src uint32, n int) {
	if dst == src {
		if g.through {
			g.flushRange(dst, n)
		}
		return
	}
	for i := range uint32(n) {
		g.ld64(rcx, src+i)
		g.st64(dst+i, rcx)
	}
}

// callFlush stores the registers of a call's arguments and of what is
// below them, which may live on after it; what is above them is dead.
func (g *gen) callFlush(in *instr) {
	n := uint32(slotCount(g.fnType(in).Params))
	g.cacheBelow(in.a + n)
	g.each(g.dirty, func(h heldReg) {
		if h.s < in.a+n {
			g.store(h)
		}
	})
	g.dirty = 0
}

// flushRange stores the registers of the n slots from s on that may
// differ from the frame.
func (g *gen) flushRange(s uint32, n int) {
	g.cacheIn(s, n)
	g.each(g.dirty, func(h heldReg) {
		if h.s >= s && h.s < s+uint32(n) {
			g.store(h)
			i, _ := g.idx(h.s)
			g.dirty &^= 1 << i
		}
	})
}

// setcc stores condition cc of the flags as 0 or 1 to slot a; edx must
// have been zeroed before the flags were set.
func (g *gen) setTo(a uint32, cc cond) {
	g.setcc(cc, rdx)
	g.st64(a, rdx)
}

func (g *gen) zeroEDX() { g.ins(0, false, rdx, xr(rdx), false, 0x33) }

// fits32 says whether v is a sign-extended 32-bit immediate.
func fits32(v uint64) bool { return int64(v) == int64(int32(v)) }

func (g *gen) instr(pc int, in *instr) {
	g.branching(in)
	switch op := in.op; {
	case op == opUnreachable:
		g.trapAlways(TrapUnreachable)
	case op == opJmp:
		g.branchTo(g.jmp(), int(in.imm))
	case op == opBrIf, op == opBrIfNot:
		g.aluImm(xCmp, false, g.src(in.b), 0)
		cc := ccNE
		if op == opBrIfNot {
			cc = ccE
		}
		g.branchTo(g.jcc(cc), int(in.imm))
	case op == opBrIfZero64, op == opBrIfNonZero64:
		g.aluImm(xCmp, true, g.src(in.b), 0)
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
			g.tables = append(g.tables, struct{ at, base, pc int }{g.pos(), base, int(t)})
			g.imm32(0)
		}
	case op == opCheck:
		g.fuel(pc)
	case op == opReturn:
		g.through = true
		g.copySlots(0, in.b, g.fn.resultSlots)
		g.through = false
		g.ret()
	case op == opCall, op == opReturnCall:
		tail := op == opReturnCall
		f := int(in.imm)
		g.callFlush(in)
		if f >= g.m.importedFuncs {
			fc := g.m.code[f-g.m.importedFuncs]
			if tail {
				g.through = true
				g.copySlots(0, in.a, fc.paramSlots)
				g.through = false
				g.calls = append(g.calls, struct{ at, fn int }{g.jmp(), f})
				return
			}
			g.push(r15)
			g.push(rbp)
			g.lea(true, rbp, slot(in.a))
			g.raw(0xe8, 0, 0, 0, 0)
			g.calls = append(g.calls, struct{ at, fn int }{g.pos() - 4, f})
			g.site(pc)
			g.pop(rbp)
			g.pop(r15)
			g.mov(true, r14, xm(r13, 0))
			g.reload(in.a + uint32(fc.resultSlots))
			return
		}
		g.mov(true, rdx, ctxWord(ctxFuncs))
		g.mov(true, rdx, xm(rdx, int32(8*f)))
		g.callFunc(pc, in, tail)
	case op == opCallIndirect, op == opReturnCallIndirect:
		g.callFlush(in)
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
		g.callFlush(in)
		g.ld64(rdx, in.b)
		g.ins(0, true, rdx, xr(rdx), false, 0x85) // test rdx, rdx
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
		g.stImm(in.a, g.fn.consts[in.imm])
		g.stImm(in.a+1, g.fn.consts[in.imm+1])
	case op == opCopy:
		g.copySlots(in.a, in.b, 1)
	case op == opCopy2:
		g.copySlots(in.a, in.b, 2)
	case op == opSelect, op == opSelect2:
		n := uint32(1)
		if op == opSelect2 {
			n = 2
		}
		g.ld64(rax, in.b)
		if n == 2 {
			g.ld64(rcx, in.b+1)
		}
		var c xop
		if _, _, ok := g.xg(in.c); ok { // a float in an XMM register
			g.ld64(rdx, in.c)
			c = xr(rdx)
		} else {
			c = g.src(in.c)
		}
		g.aluImm(xCmp, false, g.src(uint32(in.imm)), 0)
		g.ins(0, true, rax, c, false, 0x0f, 0x44) // cmove
		if n == 2 {
			g.ins(0, true, rcx, g.fslot(in.c+1), false, 0x0f, 0x44)
		}
		g.st64(in.a, rax)
		if n == 2 {
			g.st64(in.a+1, rcx)
		}
	case op == opGlobalGet, op == opGlobalGet2:
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		g.mov(true, rax, xm(rcx, 0))
		g.st64(in.a, rax)
		if op == opGlobalGet2 {
			g.mov(true, rax, xm(rcx, 8))
			g.st64(in.a+1, rax)
		}
	case op == opGlobalSet, op == opGlobalSet2:
		g.mov(true, rcx, ctxWord(ctxGlobals+int(in.imm)))
		g.ld64(rax, in.b)
		g.movTo(true, xm(rcx, 0), rax)
		if op == opGlobalSet2 {
			g.ld64(rax, in.b+1)
			g.movTo(true, xm(rcx, 8), rax)
		}
	case op == opRefIsNull:
		g.zeroEDX()
		g.aluImm(xCmp, true, g.src(in.b), 0)
		g.setTo(in.a, ccE)
	case op == opWrap:
		g.ld32(rax, in.b)
		g.st64(in.a, rax)
	case op == opMemoryCopy:
		g.memoryCopy(in)
	case op == opMemoryFill:
		g.memoryFill(in)
	case op >= opNum+0x28 && op <= opNum+0x3e:
		g.access(in, byte(op-opNum))
	case op == opNum+0x3f: // memory.size
		g.mov(true, rax, xm(r13, 8))
		g.ins(0, true, 5, xr(rax), false, 0xc1) // shr rax, 16
		g.raw(16)
		g.st64(in.a, rax)
	case op >= opNum+0x45 && op <= opNum+0xc4, op >= opImm && op < opImm+0x100, op >= opFC && op <= opFC+7:
		if !g.numeric(in) {
			g.exitTo(exitRare, pc)
		}
	case op >= opSIMD && op < opSIMD+0x100:
		if !g.simd(in) {
			g.exitTo(exitRare, pc)
		}
	default:
		// tables, bulk memory, memory.grow, ref.func, atomics
		g.exitTo(exitRare, pc)
	}
}

// callFunc calls the function at RDX, of the instruction's type: compiled
// code of its own instance or another's directly, anything else through
// the host.
func (g *gen) callFunc(pc int, in *instr, tail bool) {
	g.mov(true, rax, fieldOf(rdx, unsafe.Offsetof(Func{}.native)))
	g.ins(0, true, rax, xr(rax), false, 0x85) // test rax, rax
	slow := g.jcc(ccE)
	ft := g.fnType(in)
	np, nr := slotCount(ft.Params), slotCount(ft.Results)
	if tail {
		g.through = true
		g.copySlots(0, in.a, np)
		g.through = false
		g.mov(true, r15, fieldOf(rdx, unsafe.Offsetof(Func{}.nctx)))
		g.mov(true, r13, ctxWord(ctxMem))
		g.mov(true, r14, xm(r13, 0))
		g.ins(0, false, 4, xr(rax), false, 0xff) // jmp rax
	} else {
		g.push(r15)
		g.push(rbp)
		g.mov(true, r15, fieldOf(rdx, unsafe.Offsetof(Func{}.nctx)))
		g.mov(true, r13, ctxWord(ctxMem))
		g.mov(true, r14, xm(r13, 0))
		g.lea(true, rbp, slot(in.a))
		g.ins(0, false, 2, xr(rax), false, 0xff) // call rax
		g.site(pc)
		g.pop(rbp)
		g.pop(r15)
		g.mov(true, r13, ctxWord(ctxMem))
		g.mov(true, r14, xm(r13, 0))
		g.reload(in.a + uint32(nr))
	}
	done := g.jmp()
	g.here(slow)
	g.movTo(true, tsWord(tsArg), rdx) // whom: the index's slot is dead
	g.exitTo(exitCall, pc)
	if tail {
		g.through = true
		g.copySlots(0, in.a, nr)
		g.through = false
		g.ret()
	}
	g.here(done)
}

func (g *gen) fnType(in *instr) *FuncType {
	if in.op == opCall || in.op == opReturnCall {
		return g.m.funcType(uint32(in.imm))
	}
	return typeOf(uint32(in.imm))
}

// Memory.

// ea puts the effective address of an access of size bytes at the
// address in slot b plus off in RCX, trapping if it is beyond the memory.
func (g *gen) ea(b uint32, off uint64, size int32) {
	g.ld32(rax, b)
	if off+uint64(size) < 1<<31 {
		g.lea(true, rcx, xm(rax, int32(off)))
		g.lea(true, rdx, xm(rax, int32(off)+size))
	} else {
		g.movImm(rcx, off)
		g.alu(xAdd, true, rcx, xr(rax))
		g.lea(true, rdx, xm(rcx, size))
	}
	g.alu(xCmp, true, rdx, xm(r13, 8))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
}

// addr is the operand of an access of size bytes at the address in slot b
// plus off, trapping if it is beyond the memory; it may use RAX and RDX.
func (g *gen) addr(b uint32, off uint64, size int32) xop {
	x, ok := g.rg(b)
	if !ok {
		x = rax
		g.ld32(rax, b)
	}
	if off+uint64(size) < 1<<31 {
		g.lea(true, rdx, xm(x, int32(off)+size))
		g.alu(xCmp, true, rdx, xm(r13, 8))
		g.trapIf(ccA, TrapMemoryOutOfBounds)
		return xmi(r14, x, 0, int32(off))
	}
	g.movImm(rdx, off)
	g.alu(xAdd, true, rdx, xr(x))
	g.mov(true, rax, xr(rdx))
	g.aluImm(xAdd, true, xr(rdx), size)
	g.alu(xCmp, true, rdx, xm(r13, 8))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	return xmi(r14, rax, 0, 0)
}

// dest is the register to compute the result for slot a in: its own, or
// RAX.
func (g *gen) dest(a uint32) uint8 {
	if r, ok := g.rg(a); ok {
		return r
	}
	return rax
}

func (g *gen) access(in *instr, op byte) {
	sizes := [...]int32{4, 8, 4, 8, 1, 1, 2, 2, 1, 1, 2, 2, 4, 4, 4, 8, 4, 8, 1, 2, 1, 2, 4}
	m := g.addr(in.b, in.imm, sizes[op-0x28])
	if op == 0x38 || op == 0x39 { // a float from its XMM register
		if x, ok := g.floatReg(in.c); ok {
			g.sse(0xf3-byte(op-0x38), false, x, m, 0x11) // movss, movsd
			return
		}
	}
	if op == 0x2a || op == 0x2b { // a float to its XMM register
		x := uint8(xmm0)
		if r, ok := g.floatReg(in.a); ok {
			x = r
		}
		g.sse(0xf3-byte(op-0x2a), false, x, m, 0x10)
		if op == 0x2a {
			g.stF32(in.a, x)
		} else {
			g.stF64(in.a, x)
		}
		return
	}
	if op >= 0x36 { // stores
		v, ok := g.rg(in.c)
		if !ok {
			v = rcx
			g.ld64(rcx, in.c)
		}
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
	g.alu(xCmp, true, rax, xm(r13, 8))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.lea(true, rax, xmi(rdi, rcx, 0, 0))
	g.alu(xCmp, true, rax, xm(r13, 8))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.alu(xAdd, true, rdi, xr(r14))
	g.alu(xAdd, true, rsi, xr(r14))
	g.alu(xCmp, true, rdi, xr(rsi))
	fwd1 := g.jcc(ccBE)
	g.lea(true, rax, xmi(rsi, rcx, 0, 0))
	g.alu(xCmp, true, rdi, xr(rax))
	fwd2 := g.jcc(ccAE)
	// backward, for a destination within the source
	g.lea(true, rsi, xmi(rsi, rcx, 0, -1))
	g.lea(true, rdi, xmi(rdi, rcx, 0, -1))
	g.raw(0xfd)       // std
	g.raw(0xf3, 0xa4) // rep movsb
	g.raw(0xfc)       // cld
	done := g.jmp()
	g.here(fwd1)
	g.here(fwd2)
	g.raw(0xf3, 0xa4)
	g.here(done)
	g.pop(rdi)
	g.pop(rsi)
}

func (g *gen) memoryFill(in *instr) {
	g.ld32(rdx, in.a)
	g.ld32(rcx, in.c)
	g.lea(true, rax, xmi(rdx, rcx, 0, 0))
	g.alu(xCmp, true, rax, xm(r13, 8))
	g.trapIf(ccA, TrapMemoryOutOfBounds)
	g.ld32(rax, in.b)
	g.push(rdi)
	g.lea(true, rdi, xmi(rdx, r14, 0, 0))
	g.raw(0xf3, 0xaa) // rep stosb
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
		g.zeroEDX()
		g.aluImm(xCmp, w == 0x50, g.src(in.b), 0)
		g.setTo(in.a, ccE)
	case w >= 0x46 && w <= 0x4f || w >= 0x51 && w <= 0x5a: // integer comparisons
		wide := w >= 0x51
		k := w - 0x46
		if wide {
			k = w - 0x51
		}
		g.zeroEDX()
		switch {
		case imm && (!wide || fits32(in.imm)):
			g.aluImm(xCmp, wide, g.src(in.b), int32(in.imm))
		case imm:
			g.ld64(rax, in.b)
			g.movImm(rcx, in.imm)
			g.alu(xCmp, true, rax, xr(rcx))
		default:
			x, ok := g.rg(in.b)
			if !ok {
				x = rax
				g.mov(wide, rax, g.src(in.b))
			}
			g.alu(xCmp, wide, x, g.src(in.c))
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
		g.movImm(rcx, n)
		g.ins(0, wide, rax, g.src(in.b), false, 0x0f, 0xbc) // bsf
		g.ins(0, wide, rax, xr(rcx), false, 0x0f, 0x44)     // cmovz
		g.st64(in.a, rax)
	case w == 0x69 || w == 0x7b: // popcnt
		if !hasPOPCNT {
			return false
		}
		g.ins(0xf3, w == 0x7b, rax, g.src(in.b), false, 0x0f, 0xb8)
		g.st64(in.a, rax)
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
// unless that is its second operand's, which a commutative operation
// takes as its first.
func (g *gen) binDest(in *instr, imm, commutes bool) binDest {
	r, ok := g.rg(in.a)
	switch {
	case !ok:
		return binDest{r: rax}
	case imm || in.c != in.a || in.b == in.a:
		return binDest{r: r}
	case commutes:
		return binDest{r: r, swap: true}
	}
	return binDest{r: rax}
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
	pre := byte(0)
	if double {
		k = w - 0x61
		pre = 0x66
	}
	load := func(r uint8, s uint32) {
		if double {
			g.ldF64(r, s)
		} else {
			g.ldF32(r, s)
		}
	}
	g.movImm(rax, 0)
	g.movImm(rcx, 0)
	switch k {
	case 0, 1: // eq, ne
		load(xmm0, in.b)
		g.sse(pre, false, xmm0, g.fsrc(in.c), 0x2e)
		if k == 0 {
			g.setcc(ccE, rax)
			g.setcc(ccNP, rcx)
			g.alu(xAnd, false, rax, xr(rcx))
		} else {
			g.setcc(ccNE, rax)
			g.setcc(ccP, rcx)
			g.alu(xOr, false, rax, xr(rcx))
		}
	case 2, 4: // lt, le: the other way round
		load(xmm0, in.c)
		g.sse(pre, false, xmm0, g.fsrc(in.b), 0x2e)
		cc := ccA
		if k == 4 {
			cc = ccAE
		}
		g.setcc(cc, rax)
	default: // gt, ge
		load(xmm0, in.b)
		g.sse(pre, false, xmm0, g.fsrc(in.c), 0x2e)
		cc := ccA
		if k == 5 {
			cc = ccAE
		}
		g.setcc(cc, rax)
	}
	g.st64(in.a, rax)
}

func (g *gen) floatOp(in *instr, w byte) bool {
	double := w >= 0x99
	k := w - 0x8b
	pre := byte(0xf3)
	if double {
		k = w - 0x99
		pre = 0xf2
	}
	load := func(r uint8, s uint32) {
		if double {
			g.ldF64(r, s)
		} else {
			g.ldF32(r, s)
		}
	}
	store := func(r uint8) {
		if double {
			g.stF64(in.a, r)
		} else {
			g.stF32(in.a, r)
		}
	}
	switch k {
	case 0, 1: // abs, neg: of the bits
		if double {
			g.ld64(rax, in.b)
			sub := uint8(6) // btr
			if k == 1 {
				sub = 7 // btc
			}
			g.ins(0, true, sub, xr(rax), false, 0x0f, 0xba)
			g.raw(63)
		} else {
			g.ld32(rax, in.b)
			if k == 0 {
				g.aluImm(xAnd, false, xr(rax), 0x7fffffff)
			} else {
				g.aluImm(xXor, false, xr(rax), math.MinInt32)
			}
		}
		g.st64(in.a, rax)
	case 2, 3, 4, 5: // ceil floor trunc nearest
		if !hasSSE41 {
			return false
		}
		mode := [...]byte{2, 1, 3, 0}[k-2] | 8
		op := byte(0x0a)
		if double {
			op = 0x0b
		}
		g.ins(0x66, false, xmm0, g.fsrc(in.b), false, 0x0f, 0x3a, op)
		g.raw(mode)
		store(xmm0)
	case 6: // sqrt
		g.sse(pre, false, xmm0, g.fsrc(in.b), 0x51)
		store(xmm0)
	case 7, 8, 9, 10: // add sub mul div, in the result's register if it is safe
		d := uint8(xmm0)
		if r, ok := g.floatReg(in.a); ok {
			if c, ok := g.floatReg(in.c); !ok || c != r || in.b == in.a {
				d = r
			}
		}
		load(d, in.b)
		g.sse(pre, false, d, g.fsrc(in.c), [...]byte{0x58, 0x5c, 0x59, 0x5e}[k-7])
		store(d)
	case 11, 12: // min, max
		load(xmm0, in.b)
		load(xmm1, in.c)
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
		store(xmm0)
	case 13: // copysign
		if double {
			g.ld64(rax, in.b)
			g.ld64(rcx, in.c)
			g.ins(0, true, 6, xr(rax), false, 0x0f, 0xba) // btr rax, 63
			g.raw(63)
			g.ins(0, true, 5, xr(rcx), false, 0xc1) // shr rcx, 63
			g.raw(63)
			g.ins(0, true, 4, xr(rcx), false, 0xc1) // shl rcx, 63
			g.raw(63)
			g.alu(xOr, true, rax, xr(rcx))
		} else {
			g.ld32(rax, in.b)
			g.ld32(rcx, in.c)
			g.aluImm(xAnd, false, xr(rax), 0x7fffffff)
			g.aluImm(xAnd, false, xr(rcx), math.MinInt32)
			g.alu(xOr, false, rax, xr(rcx))
		}
		g.st64(in.a, rax)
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
		g.ins(0, true, rax, g.src(in.b), false, 0x63) // movsxd
		g.st64(in.a, rax)
	case 0xb2, 0xb3, 0xb4, 0xb5, 0xb7, 0xb8, 0xb9, 0xba: // to float
		double := w >= 0xb7
		pre := byte(0xf3)
		if double {
			pre = 0xf2
		}
		g.sse(0, false, xmm0, xr(xmm0), 0x57) // xorps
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
	case 0xbb: // promote
		g.sse(0xf3, false, xmm0, g.fsrc(in.b), 0x5a)
		g.stF64(in.a, xmm0)
	case 0xc0, 0xc1: // i32.extend8_s, extend16_s
		op := byte(0xbe)
		if w == 0xc1 {
			op = 0xbf
		}
		g.ins(0, false, rax, g.src(in.b), true, 0x0f, op)
		g.st64(in.a, rax)
	case 0xc2, 0xc3:
		op := byte(0xbe)
		if w == 0xc3 {
			op = 0xbf
		}
		g.ins(0, true, rax, g.src(in.b), true, 0x0f, op)
		g.st64(in.a, rax)
	case 0xc4:
		g.ins(0, true, rax, g.src(in.b), false, 0x63)
		g.st64(in.a, rax)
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
