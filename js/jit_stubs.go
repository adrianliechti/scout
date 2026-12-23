//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/adrianliechti/scout/internal/host"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// Go's write barrier. (Both are symbols that the runtime lets others refer
// to, for compilers like this one.)

//go:linkname runtimeWriteBarrier runtime.writeBarrier
var runtimeWriteBarrier struct {
	enabled bool
	_       [3]byte
	_       uint64
}

//go:linkname gcWriteBarrier2 runtime.gcWriteBarrier2
func gcWriteBarrier2()

// jitStubs is the code that all compiled code shares.
var jitStubs struct {
	once sync.Once
	ok   bool
	// enter begins to run jitState.frame at jitState.target.
	enter uintptr
	// call calls a function: the values from T1 on are this, the function
	// and its T0 arguments. The caller has stored its pc, sp and ret. The
	// result is in T0 (p), T1 (n) and T2 (k) then.
	call uintptr
	// shade is the write barrier for T2 about to be stored at T3. It
	// changes both. shadeF is shade that keeps the floating-point
	// registers.
	shade, shadeF uintptr
}

func initJITStubs() bool {
	s := &jitStubs
	s.once.Do(func() {
		if !masm.Supported || jitOff {
			return
		}
		a := &masm.Asm{}
		enter, call, shade, shadeF := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(enter)
		genEnterStub(a)
		a.Bind(call)
		genCallStub(a)
		a.Bind(shade)
		genShadeStub(a, false)
		a.Bind(shadeF)
		genShadeStub(a, true)
		code, err := a.Finish()
		if err != nil {
			panic(err)
		}
		base, _ := jitAlloc(code)
		if base == 0 {
			return
		}
		at := func(l masm.Label) uintptr { return base + uintptr(a.Offset(l)) }
		s.enter, s.call, s.shade, s.shadeF, s.ok = at(enter), at(call), at(shade), at(shadeF), true
	})
	return s.ok
}

func genEnterStub(a *masm.Asm) {
	a.Enter(offJitLR)
	// (from here on the collector cannot begin or end to mark)
	a.Ld64(masm.T0, masm.State, offJitFlag)
	a.Ld32(masm.T0, masm.T0, 0)
	a.St32(masm.State, offJitBarrier, masm.T0)
	a.Ld64(masm.Frame, masm.State, offJitFrame)
	genLoadFrame(a, masm.T0)
	a.JmpMem(masm.State, offJitTarget)
}

// genLoadFrame sets Base and Caches for Frame.
func genLoadFrame(a *masm.Asm, scratch masm.R) {
	a.Ld64(masm.Base, masm.Frame, offFrameBuf)
	a.Ld64(scratch, masm.Frame, offFrameInst)
	a.Ld64(masm.Caches, scratch, offInstCaches)
}

func genShadeStub(a *masm.Asm, floats bool) {
	const T2, T3, State = masm.T2, masm.T3, masm.State
	a.Enter(offJitLR2)
	each := func(do func(f masm.F, off int32)) {
		if !floats {
			return
		}
		do(masm.F0, offJitFloats)
		do(masm.F1, offJitFloats+8)
		for i := range masm.NumF {
			do(masm.FP(i), offJitFloats+16+int32(8*i))
		}
	}
	each(func(f masm.F, off int32) { a.StF(State, off, f) })
	a.CallMem(State, offJitShade)
	a.St64(masm.BarrierResult, 0, T2)
	a.Ld64(T2, T3, 0)
	a.St64(masm.BarrierResult, 8, T2)
	each(func(f masm.F, off int32) { a.LdF(f, State, off) })
	a.Leave(offJitLR2)
}

func genCallStub(a *masm.Asm) {
	const T0, T1, T2, T3, State, Frame, Base = masm.T0, masm.T1, masm.T2, masm.T3, masm.State, masm.Frame, masm.Base
	P0, P1, P2, P3 := masm.P(0), masm.P(1), masm.P(2), masm.P(3)
	slow, setup, ready, bind, bound, push := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()

	a.BrMem8Imm(masm.NE, T1, valSize+offK, int32(KindObject), slow)
	a.Ld64(T2, T1, valSize+offP)
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, slow)
	a.DecMem32(State, offJitFuel, slow) // (recursion may take long too)
	a.Ld64(T3, State, offFrames+ptrSize)
	a.Ld64(P0, State, offFramePool+ptrSize)
	a.Br64(masm.HS, T3, P0, slow)
	a.Ld64(P0, State, offFramePool)
	a.AddMul8(P0, P0, T3)
	a.Ld64(P0, P0, 0) // the new frame
	a.Br64Mem(masm.NE, T2, P0, offFrameFn, setup)

	a.Bind(ready)
	a.Ld64(P1, P0, offFrameClo)
	a.Ld64(P2, P1, offCloRealm)
	a.Br64Mem(masm.NE, P2, State, offRealm, slow)
	a.Ld64(P1, P0, offFrameCode)
	a.BrMem64Imm(masm.EQ, P1, offCodeAt, 0, slow)
	a.Ld64(P2, T1, offP)
	a.BrMem8Imm(masm.NE, P1, offCodeBind, 0, bind)
	a.Ld64(P3, T1, offN)
	a.St64(P0, offFrameThis+offN, P3)
	a.Ld64(P3, T1, offK)
	a.St64(P0, offFrameThis+offK, P3)
	a.Bind(bound)
	a.St64(P0, offFrameThis+offP, P2)
	a.AddImm(T1, T1, 2*valSize)
	a.St64(P0, offFrameArgs, T1)
	a.St64(P0, offFrameArgs+ptrSize, T0)
	a.St64(P0, offFrameArgs+2*ptrSize, T0)
	a.St64Imm(P0, offFramePC, 0)
	a.St64Imm(P0, offFrameSP, 0)
	a.St64Imm(P0, offFrameTries+ptrSize, 0)
	a.Ld64(P2, State, offFrames)
	a.AddMul8(P2, P2, T3)
	a.St64(P2, 0, P0)
	a.AddImm(T3, T3, 1)
	a.St64(State, offFrames+ptrSize, T3)
	a.Mov(Frame, P0)
	genLoadFrame(a, T2)
	// the arguments that are parameters
	a.Ld64(P2, P1, offCodeNParams)
	a.Br64(masm.LE, P2, T0, push)
	a.Mov(P2, T0)
	a.Bind(push)
	a.Mov(T3, Base)
	loop, done := a.NewLabel(), a.NewLabel()
	a.Bind(loop)
	a.Br64Imm(masm.EQ, P2, 0, done)
	a.Ld128(masm.F0, T1, offP)
	a.Ld64(T0, T1, offK)
	a.St128(T3, offP, masm.F0)
	a.St64(T3, offK, T0)
	a.AddImm(T1, T1, valSize)
	a.AddImm(T3, T3, valSize)
	a.AddImm(P2, P2, -1)
	a.Jmp(loop)
	a.Bind(done)
	a.JmpMem(P1, offCodeAt)

	// A sloppy function's this is an object: undefined and null are the
	// global one, stepOp makes objects of other values.
	a.Bind(bind)
	a.Ld8(P3, T1, offK)
	isObj := a.NewLabel()
	a.Br32Imm(masm.EQ, P3, int32(KindObject), isObj)
	a.Br32Imm(masm.HI, P3, int32(KindNull), slow)
	a.Ld64(P3, State, offRealm)
	a.Ld64(P2, P3, offRealmThis)
	a.Br64Imm(masm.NE, P2, 0, isObj)
	a.Ld64(P2, P3, offRealmGlobal)
	a.Bind(isObj)
	a.St64Imm(P0, offFrameThis+offN, 0)
	a.St64Imm(P0, offFrameThis+offK, int32(KindObject))
	a.Jmp(bound)

	// The frame was another function's last (newPooledFrame).
	a.Bind(setup)
	a.Ld64(P1, T2, offObjInternal)
	a.MovImm(P2, uint64(closureType))
	a.Br64(masm.NE, P1, P2, slow)
	a.Ld16(P1, T2, offObjFlags)
	a.BrBits(masm.NE, P1, uint32(objClassCtor|objWebCtor|objIllegalCtor), slow)
	a.Ld64(P1, T2, offObjInternal+ptrSize)
	a.Ld64(P2, P1, offCloCode)
	a.BrMem64Imm(masm.EQ, P2, offCodeAt, 0, slow)
	a.Ld64(P3, P1, offCloInst)
	a.BrMem64Imm(masm.EQ, P3, offInstCaches, 0, slow)
	a.Ld64(P3, P2, offCodeSize)
	a.Br64Mem(masm.GT, P3, P0, offFrameBuf+2*ptrSize, slow)
	a.St64(P0, offFrameBuf+ptrSize, P3)
	a.Ld64(P3, P2, offCodeNCells)
	a.Br64Mem(masm.GT, P3, P0, offFrameCellBuf+2*ptrSize, slow)
	a.St64(P0, offFrameCellBuf+ptrSize, P3)
	a.St64(P0, offFrameCells+ptrSize, P3)
	a.St64(P0, offFrameCells+2*ptrSize, P3)
	a.Ld64(P3, P0, offFrameCellBuf)
	a.St64(P0, offFrameCells, P3)
	a.St64(P0, offFrameFn, T2)
	a.St64(P0, offFrameClo, P1)
	a.St64(P0, offFrameCode, P2)
	a.Ld64(P3, P1, offCloInst)
	a.St64(P0, offFrameInst, P3)
	a.Ld64(P1, P0, offFrameBuf)
	a.St64(P0, offFrameRegs, P1)
	a.Ld64(P3, P2, offCodeNLocals)
	a.St64(P0, offFrameRegs+ptrSize, P3)
	a.St64(P0, offFrameRegs+2*ptrSize, P3)
	a.AddMul24(P1, P1, P3)
	a.St64(P0, offFrameStack, P1)
	a.Ld64(P3, P2, offCodeMaxStack)
	a.St64(P0, offFrameStack+ptrSize, P3)
	a.St64(P0, offFrameStack+2*ptrSize, P3)
	a.Jmp(ready)

	a.Bind(slow)
	a.St32Imm(State, offJitReason, exitOp)
	a.Leave(offJitLR)
}

// jitArena is memory for machine code, which is freed when none of the code
// in it is used any more.
type jitArena struct {
	mem  []byte
	used int
	live int // bytes, of code that is still used
}

const jitArenaSize = 1 << 20

var jitMem struct {
	sync.Mutex
	cur    *jitArena
	failed bool
}

// jitAlloc makes code runnable and returns where it is (0: it could not).
func jitAlloc(code []byte) (uintptr, *jitArena) {
	m := &jitMem
	m.Lock()
	defer m.Unlock()
	if m.failed {
		return 0, nil
	}
	n := (len(code) + 63) &^ 63
	if m.cur == nil || m.cur.used+n > len(m.cur.mem) {
		mem, err := host.MapCode(max(jitArenaSize, (n+1<<16-1)&^(1<<16-1)))
		if err != nil {
			m.failed = true // a policy forbids it: all is interpreted
			return 0, nil
		}
		old := m.cur
		m.cur = &jitArena{mem: mem}
		if old != nil && old.live == 0 {
			host.UnmapCode(old.mem)
		}
	}
	c := m.cur
	at := c.mem[c.used : c.used+len(code)]
	c.used += n
	c.live += n
	host.BeginWrite()
	copy(at, code)
	host.EndWrite(unsafe.Pointer(&at[0]), len(code))
	return uintptr(unsafe.Pointer(&at[0])), c
}

// jitFree gives back code of n bytes.
func jitFree(c *jitArena, n int) {
	m := &jitMem
	m.Lock()
	defer m.Unlock()
	c.live -= (n + 63) &^ 63
	if c.live > 0 {
		return
	}
	if c == m.cur {
		c.used = 0
	} else {
		host.UnmapCode(c.mem)
	}
}

// freeWith frees the code when fc is garbage.
func (jc *jitCode) freeWith(fc *funcCode) {
	type region struct {
		mem *jitArena
		n   int
	}
	runtime.AddCleanup(fc, func(r region) { jitFree(r.mem, r.n) }, region{jc.mem, jc.size})
}
