//go:build linux || darwin || windows

package wasm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/adrianliechti/scout/internal/host"
)

// The ARM64 code generator, as the x86-64 one (native_amd64.go): each
// instruction takes its operands from the registers that hold slots, or
// loads them from the frame (X23 + 8*slot), computes and writes its
// result. X19 is the thread's state block, X20 the instance's context, X21
// the memory's descriptor and X22 its base; X24 counts the fuel down. X4
// to X15 and X25 to X27 hold integer slots, V4 to V15 and V17 to V19 float
// slots, and V20 to V23 are the temps' cache (regs.go); X0 to X3, X16, X17
// and V0 to V3, V16 are scratch; X18 and X28 (g) are never touched. The encodings follow roomette's
// (internal/kernel/machine_arm64.go).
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
	xMemD         = 21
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

func genStubs() (code []byte, entry, resume, exit, entryRet, direct int) {
	var a a64
	entry = a.pos()
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsGoSP)
	a.str(xLR, xTS, 8*tsGoLR)
	a.ldr(x16, xTS, 8*tsSP)
	a.emit(movSPFr)
	a.ldr(xCtx, xTS, 8*tsCtx)
	a.ldr(xMemD, xCtx, 8*ctxMem)
	a.ldr(xMem, xMemD, 0)
	a.ldr(xFrame, xTS, 8*tsFP)
	a.ldr(xFuel, xTS, 8*tsFuel)
	a.ldr(x16, xTS, 8*tsTarget)
	a.blr(x16)
	entryRet = a.pos()
	a.str(xFuel, xTS, 8*tsFuel)
	a.movImm(x16, exitDone)
	a.str(x16, xTS, 8*tsExit)
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsSP)
	a.ldr(x16, xTS, 8*tsGoSP)
	a.emit(movSPFr)
	a.ldr(xLR, xTS, 8*tsGoLR)
	a.ret()

	exit = a.pos()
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

	resume = a.pos()
	a.emit(movFrSP)
	a.str(x16, xTS, 8*tsGoSP)
	a.str(xLR, xTS, 8*tsGoLR)
	a.ldr(x16, xTS, 8*tsSP)
	a.emit(movSPFr)
	a.ldr(xFrame, xTS, 8*tsFP)
	a.ldr(xCtx, xTS, 8*tsCtx)
	a.ldr(xFuel, xTS, 8*tsFuel)
	a.ldr(xMemD, xCtx, 8*ctxMem)
	a.ldr(xMem, xMemD, 0)
	a.emit(popLR)
	a.ret()

	direct = a.pos()
	keep := [...][2]uint32{{xTS, xCtx}, {xMemD, xMem}, {29, xLR}}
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
	return a.bytes(), 4 * entry, 4 * resume, 4 * exit, 4 * entryRet, 4 * direct
}

type agen struct {
	a64
	m        *Module
	fn       *funcCode
	start    int
	pcOff    []uint32
	branches []struct{ at, pc int }
	tables   []struct{ at, base, pc int }
	traps    map[TrapCode][]int
	calls    []struct{ at, fn int }
	sites    []nsite
	regs
	cold []func() // code out of the way, after the function's
}

// slotRegs are the registers that hold slots; floatRegs those that hold
// floats, and cacheRegs those of the temps' cache.
var (
	slotRegs  = [...]uint32{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 25, 26, 27}
	floatRegs = [...]uint32{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 18, 19}
	cacheRegs = [...]uint32{20, 21, 22, 23}
)

func genModule(m *Module, _ uintptr) (nc *nativeCode, err error) {
	defer func() {
		if r := recover(); r != nil {
			nc, err = nil, fmt.Errorf("wasm: compile: %v", r)
		}
	}()
	// the functions, a piece at a time
	ps := pieces(m)
	gens := make([]*agen, len(ps))
	errs := make([]error, len(ps))
	starts := make([]int, len(m.code))
	eachPiece(len(ps), func(k int) {
		defer func() {
			if r := recover(); r != nil {
				errs[k] = fmt.Errorf("wasm: compile: %v", r)
			}
		}()
		pg := &agen{m: m}
		pg.w = make([]uint32, 0, codeEstimate(m, ps[k])/4)
		for i := ps[k][0]; i < ps[k][1]; i++ {
			for pg.pos()%4 != 0 {
				pg.brk()
			}
			starts[i] = pg.pos()
			pg.function(m.code[i])
		}
		gens[k] = pg
	})
	g := &agen{m: m}
	total := 0
	for k, pg := range gens {
		if errs[k] != nil {
			return nil, errs[k]
		}
		total += len(pg.w) + 4
	}
	g.w = make([]uint32, 0, total)
	for k, pg := range gens {
		for g.pos()%4 != 0 {
			g.brk()
		}
		base := g.pos()
		g.w = append(g.w, pg.w...)
		for i := ps[k][0]; i < ps[k][1]; i++ {
			starts[i] += base
		}
		for _, c := range pg.calls {
			c.at += base
			g.calls = append(g.calls, c)
		}
	}
	for _, c := range g.calls {
		g.link(c.at, starts[c.fn-m.importedFuncs])
	}
	code := g.bytes()
	mapped, err := host.MapCode(pageRound(len(code)))
	if err != nil {
		return nil, err
	}
	host.BeginWrite()
	copy(mapped, code)
	host.EndWrite(unsafe.Pointer(&mapped[0]), len(code))
	nc = &nativeCode{code: mapped, base: uintptr(unsafe.Pointer(&mapped[0])), funcs: m.code}
	for i, fc := range m.code {
		fc.start = uint32(4 * starts[i])
	}
	return nc, nil
}

func (g *agen) site(pc int) {
	g.sites = append(g.sites, nsite{off: uint32(4 * (g.pos() - g.start)), pc: uint32(pc)})
}

// exitTo leaves for the host for instruction pc, which reads and writes
// the frame.
func (g *agen) exitTo(kind uint64, pc int) {
	g.flush()
	g.movImm(x16, exitWord(kind, g.fn, pc))
	g.str(x16, xTS, 8*tsExit)
	g.ldr(x16, xTS, 8*tsExitFn)
	g.blr(x16)
	g.site(pc)
	if kind != exitThrow {
		g.reload(math.MaxUint32)
	}
}

func (g *agen) trapIf(cc acond, code TrapCode) {
	g.traps[code] = append(g.traps[code], g.bcond(cc))
}

func (g *agen) trapAlways(code TrapCode) {
	g.traps[code] = append(g.traps[code], g.b())
}

func (g *agen) trapCbz(w64, nz bool, r uint32, code TrapCode) {
	g.traps[code] = append(g.traps[code], g.cbz(w64, nz, r))
}

func (g *agen) branchTo(at, pc int) { g.branches = append(g.branches, struct{ at, pc int }{at, pc}) }

// fuel counts down the fuel, and leaves for the host when it is out, out
// of the way at the function's end.
func (g *agen) fuel(pc int) {
	g.emit(0xf1000400 | xFuel<<5 | xFuel) // subs x24, x24, #1
	out := g.bcond(aEQ)
	back := g.pos()
	dirty := g.dirty
	g.cold = append(g.cold, func() {
		g.here(out)
		g.dirty = dirty
		g.exitTo(exitCheck, pc)
		g.link(g.b(), back)
	})
}

// alwaysFar makes every branch reach far (for tests).
var alwaysFar = false

// function compiles fc, again with branches that reach further if those
// of its code do not.
func (g *agen) function(fc *funcCode) {
	at, calls := g.pos(), len(g.calls)
	if !alwaysFar && g.compileFunc(fc) {
		return
	}
	g.w, g.calls = g.w[:at], g.calls[:calls]
	g.far = true
	defer func() { g.far = false }()
	g.compileFunc(fc)
}

// compileFunc compiles fc; false if a branch does not reach.
func (g *agen) compileFunc(fc *funcCode) (ok bool) {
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
	g.cold = g.cold[:0]
	g.fn = fc
	g.start = g.pos()
	g.pcOff = make([]uint32, len(fc.ins)+1)
	g.branches, g.tables, g.sites = nil, nil, nil
	g.traps = map[TrapCode][]int{}
	g.caching, g.cregs, g.regs.store = true, cacheRegs[:], g.storeHeld
	g.assign(fc, slotRegs[:], floatRegs[:])
	g.emit(pushLR)
	g.fuel(0)
	g.addImm(x16, xFrame, 8*uint64(fc.frameSize))
	g.ldr(x17, xTS, 8*tsStackEnd)
	g.cmp(true, x16, x17)
	g.trapIf(aHI, TrapStackExhausted)
	g.emit(movFrSP)
	g.ldr(x17, xTS, 8*tsLimit)
	g.cmp(true, x16, x17)
	g.trapIf(aLO, TrapStackExhausted)
	if n := fc.localSlots - fc.paramSlots; n > 0 {
		if n <= 8 {
			for s := fc.paramSlots; s < fc.localSlots; s++ {
				g.str(xZR, xFrame, 8*uint64(s))
			}
		} else {
			g.addImm(x16, xFrame, 8*uint64(fc.paramSlots))
			g.movImm(x0, uint64(n))
			loop := g.pos()
			g.emit(0xf800861f) // str xzr, [x16], #8
			g.emit(0xf1000400) // subs x0, x0, #1
			g.link(g.bcond(aNE), loop)
		}
	}
	for _, h := range g.held {
		switch {
		case int(h.s) < fc.paramSlots:
			g.loadHeld(h)
		case int(h.s) >= fc.localSlots:
		case h.kind == kGP:
			g.movR(true, h.r, xZR)
		default:
			g.emit(0x2f00e400 | h.r) // movi d, #0
		}
	}
	for pc := range fc.ins {
		if g.targets[pc] {
			g.storeCache()
		}
		if g.catches[pc] {
			g.flush()
		}
		g.pcOff[pc] = uint32(4 * (g.pos() - g.start))
		g.label(pc)
		g.instr(pc, &fc.ins[pc])
	}
	g.pcOff[len(fc.ins)] = uint32(4 * (g.pos() - g.start))
	for _, f := range g.cold {
		f()
	}
	g.cold = g.cold[:0]
	g.check()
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
	fc.pcOff = g.pcOff
	fc.sites = g.sites
	fc.classes = nil
	return true
}

const x0, x1, x2, x3 uint32 = 0, 1, 2, 3

// rg is the general register that holds slot s.
func (g *agen) rg(s uint32) (uint32, bool) { return g.reg(s) }

// vreg is the vector register, held or cached, that has float slot s, and
// whether it holds an f64.
func (g *agen) vreg(s uint32) (uint32, bool, bool) {
	if v, double, ok := g.freg(s); ok {
		return v, double, true
	}
	v, kind, ok := g.cached(s)
	return v, kind == kF64, ok
}

// frameOp emits a load or store with an unsigned offset (enc, scaled by
// size) of register r and the frame at off.
func (g *agen) frameOp(enc, r uint32, off, size uint64) {
	if off%size == 0 && off/size < 4096 {
		g.emit(enc | uint32(off/size)<<10 | xFrame<<5 | r)
		return
	}
	g.addImm(x17, xFrame, off)
	g.emit(enc | x17<<5 | r)
}

// storeHeld writes held slot h's register to the frame.
func (g *agen) storeHeld(h heldReg) {
	off := 8 * uint64(h.s)
	switch h.kind {
	case kGP:
		g.str(h.r, xFrame, off)
	case kF64:
		g.frameOp(0xfd000000, h.r, off, 8) // str d
	default:
		g.frameOp(0xbd000000, h.r, off, 4)   // str s
		g.frameOp(0xb9000000, xZR, off+4, 4) // str wzr
	}
}

// loadHeld loads held slot h's register from the frame.
func (g *agen) loadHeld(h heldReg) {
	off := 8 * uint64(h.s)
	switch h.kind {
	case kGP:
		g.ldr(h.r, xFrame, off)
	case kF64:
		g.frameOp(0xfd400000, h.r, off, 8) // ldr d
	default:
		g.frameOp(0xbd400000, h.r, off, 4) // ldr s
	}
}

// use is the register that has slot s: its own, or r, which it loads.
func (g *agen) use(r, s uint32) uint32 {
	if h, ok := g.reg(s); ok {
		return h
	}
	g.ld(r, s)
	return r
}

// dst is the register to compute the result for slot a in: its own, or r.
func (g *agen) dst(a, r uint32) uint32 {
	if h, ok := g.reg(a); ok {
		return h
	}
	return r
}

// flush stores the registers that may differ from the frame.
func (g *agen) flush() {
	g.storeCache()
	g.each(g.dirty, g.storeHeld)
	g.dirty = 0
}

// callFlush stores the registers of a call's arguments and of what is
// below them, which may live on after it; what is above them is dead.
func (g *agen) callFlush(in *instr) {
	n := uint32(slotCount(g.fnType(in).Params))
	g.cacheBelow(in.a + n)
	g.each(g.dirty, func(h heldReg) {
		if h.s < in.a+n {
			g.storeHeld(h)
		}
	})
	g.dirty = 0
}

// flushRange stores the registers of the n slots from s on that may
// differ from the frame.
func (g *agen) flushRange(s uint32, n int) {
	g.cacheIn(s, n)
	g.each(g.dirty, func(h heldReg) {
		if h.s >= s && h.s < s+uint32(n) {
			g.storeHeld(h)
			i, _ := g.idx(h.s)
			g.dirty &^= 1 << i
		}
	})
}

// reload loads the registers of the slots below limit from the frame.
func (g *agen) reload(limit uint32) {
	for i, h := range g.held {
		if h.s < limit {
			if g.dirty&(1<<i) != 0 {
				panic(errHeld)
			}
			g.loadHeld(h)
		}
	}
}

// label begins instruction pc, which branches may reach.
func (g *agen) label(pc int) {
	if g.catches[pc] {
		g.reload(math.MaxUint32)
		return
	}
	g.atLabel(pc)
}

// branching stores the temps' cache before a branch, and the registers
// before one to where caught exceptions go on.
func (g *agen) branching(in *instr) {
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

// ld puts slot s in register r.
func (g *agen) ld(r uint32, s uint32) {
	if v, double, ok := g.vreg(s); ok {
		if double {
			g.emit(0x9e660000 | v<<5 | r) // fmov x, d
		} else {
			g.emit(0x1e260000 | v<<5 | r) // fmov w, s
		}
		return
	}
	if h, ok := g.reg(s); ok {
		if h != r {
			g.movR(true, r, h)
		}
		return
	}
	g.noReg(s)
	g.ldr(r, xFrame, 8*uint64(s))
}

// st writes register r to slot s, to its register if it has one.
func (g *agen) st(s uint32, r uint32) {
	g.uncache(s, false)
	if v, double, ok := g.freg(s); ok {
		if double {
			g.emit(0x9e670000 | r<<5 | v) // fmov d, x
		} else {
			g.emit(0x1e270000 | r<<5 | v) // fmov s, w
		}
		if g.wrote(s) {
			g.str(r, xFrame, 8*uint64(s))
		}
		return
	}
	h, ok := g.reg(s)
	if !ok {
		g.str(r, xFrame, 8*uint64(s))
		return
	}
	if h != r {
		g.movR(true, h, r)
	}
	if g.wrote(s) {
		g.str(r, xFrame, 8*uint64(s))
	}
}

func (g *agen) copySlots(dst, src uint32, n int) {
	if dst == src {
		if g.through {
			g.flushRange(dst, n)
		}
		return
	}
	for i := range uint32(n) {
		g.st(dst+i, g.use(x0, src+i))
	}
}

// ldF puts slot s in V r as an f32 or an f64.
func (g *agen) ldF(double bool, r, s uint32) {
	if v, _, ok := g.vreg(s); ok {
		if v != r {
			g.emit(0x1e204000 | ftype(double) | v<<5 | r) // fmov
		}
		return
	}
	g.noReg(s)
	if double {
		g.frameOp(0xfd400000, r, 8*uint64(s), 8)
	} else {
		g.frameOp(0xbd400000, r, 8*uint64(s), 4)
	}
}

// stF writes V r, an f32 or an f64, to slot s; an f32 keeps the slot's
// upper half zero in the frame.
func (g *agen) stF(double bool, s, r uint32) {
	kind := uint8(kF32)
	if double {
		kind = kF64
	}
	if v, _, ok := g.freg(s); ok {
		if v != r {
			g.emit(0x1e204000 | ftype(double) | r<<5 | v)
		}
		if g.wrote(s) {
			g.storeHeld(heldReg{s: s, r: v, kind: kind})
		}
		return
	}
	if c, ok := g.cacheFor(s, kind); ok {
		if c != r {
			g.emit(0x1e204000 | ftype(double) | r<<5 | c)
		}
		return
	}
	g.uncache(s, false)
	g.noReg(s)
	g.storeHeld(heldReg{s: s, r: r, kind: kind})
}

func ftype(double bool) uint32 {
	if double {
		return 1 << 22
	}
	return 0
}

func (g *agen) instr(pc int, in *instr) {
	g.branching(in)
	switch op := in.op; {
	case op == opUnreachable:
		g.trapAlways(TrapUnreachable)
	case op == opJmp:
		g.branchTo(g.b(), int(in.imm))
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
			g.tables = append(g.tables, struct{ at, base, pc int }{g.pos(), base, int(t)})
			g.emit(0)
		}
	case op == opCheck:
		g.fuel(pc)
	case op == opReturn:
		g.through = true
		g.copySlots(0, in.b, g.fn.resultSlots)
		g.through = false
		g.emit(popLR)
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
				g.emit(popLR)
				g.calls = append(g.calls, struct{ at, fn int }{g.b(), f})
				return
			}
			g.emit(stpPre | xFrame<<10 | xSP<<5 | xCtx)
			g.addImm(xFrame, xFrame, 8*uint64(in.a))
			g.emit(0x94000000) // bl
			g.calls = append(g.calls, struct{ at, fn int }{g.pos() - 1, f})
			g.site(pc)
			g.emit(ldpPost | xFrame<<10 | xSP<<5 | xCtx)
			g.ldr(xMem, xMemD, 0)
			g.reload(in.a + uint32(fc.resultSlots))
			return
		}
		g.ldr(x16, xCtx, 8*ctxFuncs)
		g.ldr(x16, x16, 8*uint64(f))
		g.callFunc(pc, in, tail)
	case op == opCallIndirect, op == opReturnCallIndirect:
		g.callFlush(in)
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
		g.callFlush(in)
		g.ld(x16, in.b)
		g.trapCbz(true, false, x16, TrapNullReference)
		g.callFunc(pc, in, op == opReturnCallRef)
	case op >= opStructNew:
		if !g.gc(pc, in) {
			g.exitTo(exitRare, pc)
		}
	case op == opThrow, op == opThrowRef, op == opRethrow:
		g.exitTo(exitThrow, pc)
		g.brk()
	case op == opConst:
		g.movImm(x0, in.imm)
		g.st(in.a, x0)
	case op == opConst128:
		g.movImm(x0, g.fn.consts[in.imm])
		g.st(in.a, x0)
		g.movImm(x0, g.fn.consts[in.imm+1])
		g.st(in.a+1, x0)
	case op == opCopy:
		g.copySlots(in.a, in.b, 1)
	case op == opCopy2:
		g.copySlots(in.a, in.b, 2)
	case op == opSelect, op == opSelect2:
		g.ld(x2, uint32(in.imm))
		g.emit(0x7100001f | x2<<5) // cmp w2, #0
		n := uint32(1)
		if op == opSelect2 {
			n = 2
		}
		for i := range n {
			g.ld(x0, in.b+i)
			g.ld(x1, in.c+i)
			g.emit(0x9a800000 | x1<<16 | uint32(aNE)<<12 | x0<<5 | x0) // csel x0, x0, x1, ne
			g.st(in.a+i, x0)
		}
	case op == opGlobalGet, op == opGlobalGet2:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		g.ldr(x0, x16, 0)
		g.st(in.a, x0)
		if op == opGlobalGet2 {
			g.ldr(x0, x16, 8)
			g.st(in.a+1, x0)
		}
	case op == opGlobalSet, op == opGlobalSet2:
		g.ldr(x16, xCtx, 8*(ctxGlobals+in.imm))
		g.ld(x0, in.b)
		g.str(x0, x16, 0)
		if op == opGlobalSet2 {
			g.ld(x0, in.b+1)
			g.str(x0, x16, 8)
		}
	case op == opRefIsNull:
		g.ld(x0, in.b)
		g.emit(0xf100001f | x0<<5) // cmp x0, #0
		g.cset(aEQ, x0)
		g.st(in.a, x0)
	case op == opWrap:
		g.ld(x0, in.b)
		g.movR(false, x0, x0)
		g.st(in.a, x0)
	case op >= opNum+0x28 && op <= opNum+0x3e:
		g.access(in, byte(op-opNum))
	case op == opNum+0x3f: // memory.size
		g.ldr(x0, xMemD, 8)
		g.emit(0xd340fc00 | 16<<16 | x0<<5 | x0) // lsr x0, x0, #16
		g.st(in.a, x0)
	case op >= opNum+0x45 && op <= opNum+0xc4, op >= opImm && op < opImm+0x100, op >= opFC && op <= opFC+7:
		if !g.numeric(in) {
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
func (g *agen) callFunc(pc int, in *instr, tail bool) {
	g.ldr(x17, x16, uint64(unsafe.Offsetof(Func{}.native)))
	slow := g.cbz(true, false, x17)
	ft := g.fnType(in)
	np, nr := slotCount(ft.Params), slotCount(ft.Results)
	if tail {
		g.through = true
		g.copySlots(0, in.a, np)
		g.through = false
		g.ldr(xCtx, x16, uint64(unsafe.Offsetof(Func{}.nctx)))
		g.ldr(xMemD, xCtx, 8*ctxMem)
		g.ldr(xMem, xMemD, 0)
		g.emit(popLR)
		g.br(x17)
	} else {
		g.emit(stpPre | xFrame<<10 | xSP<<5 | xCtx)
		g.ldr(xCtx, x16, uint64(unsafe.Offsetof(Func{}.nctx)))
		g.ldr(xMemD, xCtx, 8*ctxMem)
		g.ldr(xMem, xMemD, 0)
		g.emit(0x91000000 | (8*in.a)<<10 | xFrame<<5 | x16) // add x16, x23, #8a (when it fits)
		if 8*in.a >= 4096 {
			g.w = g.w[:len(g.w)-1]
			g.movImm(x16, 8*uint64(in.a))
			g.emit(0x8b000000 | x16<<16 | xFrame<<5 | x16) // add x16, x23, x16
		}
		g.movR(true, xFrame, x16)
		g.blr(x17)
		g.site(pc)
		g.emit(ldpPost | xFrame<<10 | xSP<<5 | xCtx)
		g.ldr(xMemD, xCtx, 8*ctxMem)
		g.ldr(xMem, xMemD, 0)
		g.reload(in.a + uint32(nr))
	}
	done := g.b()
	g.here(slow)
	g.str(x16, xTS, 8*tsArg) // whom: the index's slot is dead
	g.exitTo(exitCall, pc)
	if tail {
		g.through = true
		g.copySlots(0, in.a, nr)
		g.through = false
		g.emit(popLR)
		g.ret()
	}
	g.here(done)
}

func (g *agen) fnType(in *instr) *FuncType {
	if in.op == opCall || in.op == opReturnCall {
		return g.m.funcType(uint32(in.imm))
	}
	return typeOf(uint32(in.imm))
}

// access compiles a load or a store: the address in X1, checked.
func (g *agen) access(in *instr, op byte) {
	sizes := [...]uint64{4, 8, 4, 8, 1, 1, 2, 2, 1, 1, 2, 2, 4, 4, 4, 8, 4, 8, 1, 2, 1, 2, 4}
	// the address in a register, checked
	x := g.use(x0, in.b)
	if in.imm != 0 {
		if in.imm < 4096 {
			g.emit(0x91000000 | uint32(in.imm)<<10 | x<<5 | x1) // add x1, x, #off
		} else {
			g.movImm(x1, in.imm)
			g.emit(0x8b000000 | x<<16 | x1<<5 | x1) // add x1, x1, x
		}
		x = x1
	}
	g.emit(0x91000000 | uint32(sizes[op-0x28])<<10 | x<<5 | x2) // add x2, x, #size
	g.ldr(x3, xMemD, 8)
	g.cmp(true, x2, x3)
	g.trapIf(aHI, TrapMemoryOutOfBounds)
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
		v, _, ok := g.vreg(in.a)
		if !ok {
			v = 0
		}
		g.emit([2]uint32{0xbc606800, 0xfc606800}[op-0x2a] | x<<16 | xMem<<5 | v) // ldr s, d
		g.stF(op == 0x2b, in.a, v)
		return
	case 0x38, 0x39: // from it
		if v, _, ok := g.vreg(in.c); ok {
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

func (g *agen) numeric(in *instr) bool {
	op := in.op
	if op >= opFC && op <= opFC+7 {
		sub := uint32(op - opFC)
		double := sub&2 != 0
		g.ldF(double, 0, in.b)
		enc := uint32(0x1e380000) // fcvtzs
		if sub&1 != 0 {
			enc = 0x1e390000 // fcvtzu
		}
		g.emit(enc | sf(sub >= 4) | ftype(double) | 0<<5 | x0)
		g.st(in.a, x0)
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
		g.cset(aEQ, d)
		g.st(in.a, d)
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
		g.cset(aIntConds[k], d)
		g.st(in.a, d)
	case w >= 0x5b && w <= 0x66:
		double := w >= 0x61
		k := w - 0x5b
		if double {
			k = w - 0x61
		}
		g.ldF(double, 0, in.b)
		g.ldF(double, 1, in.c)
		g.emit(0x1e202000 | ftype(double) | 1<<16 | 0<<5) // fcmp v0, v1
		g.cset(aFloatConds[k], x0)
		g.st(in.a, x0)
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

func (g *agen) floatOp(in *instr, w byte) bool {
	double := w >= 0x99
	k := w - 0x8b
	if double {
		k = w - 0x99
	}
	t := ftype(double)
	switch k {
	case 0, 1, 13: // abs, neg, copysign: of the bits
		g.ld(x0, in.b)
		sign := uint64(1) << 31
		if double {
			sign = 1 << 63
		}
		g.movImm(x2, sign)
		s := sf(double)
		switch k {
		case 0:
			g.emit(0x0a200000 | s | x2<<16 | x0<<5 | x0) // bic
		case 1:
			g.emit(0x4a000000 | s | x2<<16 | x0<<5 | x0) // eor
		default:
			g.ld(x1, in.c)
			g.emit(0x0a200000 | s | x2<<16 | x0<<5 | x0) // bic x0, x0, x2
			g.emit(0x0a000000 | s | x2<<16 | x1<<5 | x1) // and x1, x1, x2
			g.emit(0x2a000000 | s | x1<<16 | x0<<5 | x0) // orr
		}
		g.st(in.a, x0)
	case 2, 3, 4, 5, 6: // ceil floor trunc nearest sqrt
		g.ldF(double, 0, in.b)
		enc := [...]uint32{0x1e24c000, 0x1e254000, 0x1e25c000, 0x1e244000, 0x1e21c000}[k-2]
		g.emit(enc | t | 0<<5 | 0)
		g.stF(double, in.a, 0)
	default: // add sub mul div min max
		g.ldF(double, 0, in.b)
		g.ldF(double, 1, in.c)
		enc := [...]uint32{0x1e202800, 0x1e203800, 0x1e200800, 0x1e201800, 0x1e205800, 0x1e204800}[k-7]
		g.emit(enc | t | 1<<16 | 0<<5 | 0)
		g.stF(double, in.a, 0)
	}
	return true
}

// fbound compares V0, an f64, with constant v.
func (g *agen) fbound(v float64) {
	g.movImm(x16, math.Float64bits(v))
	g.emit(0x9e670000 | x16<<5 | 1)   // fmov d1, x16
	g.emit(0x1e602000 | 1<<16 | 0<<5) // fcmp d0, d1
}

func (g *agen) convert(in *instr, w byte) bool {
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
	case 0xac, 0xc4:
		g.ld(x0, in.b)
		g.emit(0x93407c00 | x0<<5 | x0) // sxtw
		g.st(in.a, x0)
	case 0xc0, 0xc1, 0xc2, 0xc3:
		g.ld(x0, in.b)
		g.emit([...]uint32{0x13001c00, 0x13003c00, 0x93401c00, 0x93403c00}[w-0xc0] | x0<<5 | x0)
		g.st(in.a, x0)
	case 0xb2, 0xb3, 0xb4, 0xb5, 0xb7, 0xb8, 0xb9, 0xba: // to float
		double := w >= 0xb7
		k := w - 0xb2
		if double {
			k = w - 0xb7
		}
		g.ld(x0, in.b)
		enc := uint32(0x1e220000) // scvtf
		if k&1 != 0 {
			enc = 0x1e230000 // ucvtf
		}
		g.emit(enc | sf(k >= 2) | ftype(double) | x0<<5 | 0)
		g.stF(double, in.a, 0)
	case 0xb6: // demote
		g.ldF(true, 0, in.b)
		g.emit(0x1e624000)
		g.stF(false, in.a, 0)
	case 0xbb: // promote
		g.ldF(false, 0, in.b)
		g.emit(0x1e22c000)
		g.stF(true, in.a, 0)
	default:
		return false
	}
	return true
}
