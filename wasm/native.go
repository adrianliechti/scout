//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"encoding/binary"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/internal/host"
)

// Compiled code. On amd64 and arm64 a module's functions are compiled from
// their instructions (ops.go) to machine code, which runs on the frames
// that the interpreter would: the thread's stack of values, the frame at
// RBP (X23). The layout, the stubs and the way into and out of the code are
// roomette's: the code has a stack of its own (the thread's machine stack,
// for return addresses), and leaves for the host by saving its state in the
// thread's state block (ts, at R12) and returning from swap; the host then
// resumes it there. It leaves to call a host function or a function that is
// not compiled yet (native_code.go), for the rare instructions
// (Thread.rare), for memory when an allocation finds none, to throw, to
// trap, and now and then to let an interrupt stop it.
//
// A call of compiled code by compiled code pushes the caller's R15 (the
// context of its instance) and RBP, and then its return address (X20,
// X23 and LR, which the callee pushes): from the return addresses and what
// they say of the call (nsite), the host finds the frames to unwind an
// exception through (the offsets unwind*).
//
// Instance state that the code reads is in the instance's context (ctx,
// at R15): the memory's base (which R14 has) and length, its functions,
// tables and globals.

// The thread's state block, by word.
const (
	tsGoSP     = iota // Go's stack pointer in swap
	tsSP              // the code's stack pointer while the host runs
	tsFP              // its frame
	tsCtx             // its context
	tsExit            // why it left: exit*
	tsArg             // a trap's code, or the function a call is of
	tsTarget          // the function a run starts with
	tsStackEnd        // the end of the stack of values
	tsLimit           // the lowest the machine stack may go
	tsFuel            // decremented at every call and loop: at 0 the code leaves
	tsExitFn          // the exit stub
	tsGoLR            // Go's link register in swap (arm64)
	tsTop             // where a call by other machine code has its arguments (Direct)
	tsRunSP           // the code's stack pointer when such a call began
	tsMove            // the routine that copies bytes
	tsFill            // and the one that sets them
	tsWords    = 16
)

// The exit word (tsExit) says why the code left, and for an exit from an
// instruction which one: the function's index among the module's code
// and the instruction's (exitWord), so that the host needs no search.
const (
	exitDone    = iota // the run's function returned
	exitTrap           // the code trapped (tsArg)
	exitCall           // a call of a function that is not compiled
	exitRare           // an instruction for the host (Thread.rare)
	exitCheck          // the fuel ran out
	exitThrow          // throw, throw_ref, rethrow
	exitCompile        // a function's first call
)

func exitWord(kind uint64, fn *funcCode, pc int) uint64 {
	return kind | uint64(pc)<<8 | uint64(fn.code)<<40
}

const (
	valueStackBytes   = 16 << 20
	machineStackBytes = 1 << 20
	machineStackSlack = 64 << 10
)

// Interpret has modules that compile from now on interpreted, not
// compiled. SCOUT_WASM_INTERPRET sets it.
var Interpret = os.Getenv("SCOUT_WASM_INTERPRET") != ""

// nativeState is a thread's: its state block and its stacks.
type nativeState struct {
	lastCtx    uint64
	lastInst   *Instance // what lastCtx is the context of
	ts         []uint64
	values     []byte
	stack      []byte
	valuesBase uint64
	stackBase  uint64
}

func (ns *nativeState) word(at uint64) uint64 {
	return binary.LittleEndian.Uint64(ns.stack[at-ns.stackBase:])
}

func (ns *nativeState) setWord(at, v uint64) {
	binary.LittleEndian.PutUint64(ns.stack[at-ns.stackBase:], v)
}

// The stubs that all code shares (stubs_amd64.go).
var stubs struct {
	once sync.Once
	ok   bool
	code []byte
	stubAt
}

// stubAt is where they are.
type stubAt struct {
	entry    uintptr // runs a function (tsTarget)
	entryRet uintptr // where that returns to
	exit     uintptr // leaves for the host
	resume   uintptr // goes back to where the code left
	direct   uintptr // is for calls by other machine code (Direct)
	move     uintptr // copies bytes, which may overlap
	fill     uintptr // sets bytes
}

func initStubs() bool {
	stubs.once.Do(func() {
		code, at := genStubs()
		mapped, err := host.MapCode(pageRound(len(code)))
		if err != nil {
			return
		}
		host.BeginWrite()
		copy(mapped, code)
		host.EndWrite(unsafe.Pointer(&mapped[0]), len(code))
		base := uintptr(unsafe.Pointer(&mapped[0]))
		stubs.code = mapped
		for _, p := range []*uintptr{&at.entry, &at.entryRet, &at.exit, &at.resume, &at.direct, &at.move, &at.fill} {
			*p += base
		}
		stubs.stubAt = at
		stubs.ok = true
	})
	return stubs.ok
}

// leafSlots is how many slots a function that calls none may have in its
// frame without a look at the stack's end: every other one leaves room for
// them.
const leafSlots = 256

// isLeaf says whether fc calls no function and has no loop: it returns soon.
func isLeaf(fc *funcCode) bool {
	for i := range fc.ins {
		switch fc.ins[i].op {
		case opCheck, opCall, opCallIndirect, opCallRef, opReturnCall, opReturnCallIndirect, opReturnCallRef:
			return false
		}
	}
	return true
}

// The instances by their contexts, for the host to know which an exit is
// of.
var instances struct {
	sync.Mutex
	m map[uintptr]weak.Pointer[Instance]
}

func (in *Instance) setupNative() {
	if in.Module.nc == nil {
		return
	}
	ctx := make([]uint64, ctxGlobals+len(in.globals))
	if in.mem != nil {
		in.mem.attach(ctx)
	}
	if len(in.funcs) > 0 {
		ctx[ctxFuncs] = uint64(uintptr(unsafe.Pointer(&in.funcs[0])))
	}
	if len(in.tables) > 0 {
		ctx[ctxTables] = uint64(uintptr(unsafe.Pointer(&in.tables[0])))
	}
	ctx[ctxHeap] = uint64(uintptr(unsafe.Pointer(&in.heap.nat)))
	for i, g := range in.globals {
		ctx[ctxGlobals+i] = uint64(uintptr(unsafe.Pointer(&g.val)))
	}
	in.ctx = ctx
	key := uintptr(unsafe.Pointer(&ctx[0]))
	for _, f := range in.funcs {
		if f.inst == in {
			f.nctx = key
		}
	}
	instances.Lock()
	if instances.m == nil {
		instances.m = map[uintptr]weak.Pointer[Instance]{}
	}
	w := weak.Make(in)
	instances.m[key] = w
	instances.Unlock()
	runtime.AddCleanup(in, func(key uintptr) {
		instances.Lock()
		if instances.m[key] == w { // its context's memory may be another one's already
			delete(instances.m, key)
		}
		instances.Unlock()
	}, key)
}

func instanceOf(ctx uint64) *Instance {
	instances.Lock()
	defer instances.Unlock()
	return instances.m[uintptr(ctx)].Value()
}

// instanceOf is the instance of a context, the last one remembered: an
// exit is most often of the instance the one before was.
func (t *Thread) instanceOf(ctx uint64) *Instance {
	ns := t.ns
	if ns.lastCtx != ctx || ns.lastInst == nil {
		ns.lastCtx, ns.lastInst = ctx, instanceOf(ctx)
	}
	return ns.lastInst
}

// allocNative gives the thread the stacks that compiled code runs on: its
// stack of values is the interpreter's too. Without them, the thread
// interprets compiled modules too.
func (t *Thread) allocNative() {
	if t.ns != nil || t.noNative {
		return
	}
	t.noNative = true
	if !stubs.ok {
		return
	}
	values, err := host.MapStack(valueStackBytes)
	if err != nil {
		return
	}
	stack, err := host.MapStack(machineStackBytes)
	if err != nil {
		host.UnmapStack(values)
		return
	}
	ns := &nativeState{ts: make([]uint64, tsWords), values: values, stack: stack,
		valuesBase: uint64(uintptr(unsafe.Pointer(&values[0]))), stackBase: uint64(uintptr(unsafe.Pointer(&stack[0])))}
	ns.ts[tsSP] = (ns.stackBase + machineStackBytes) &^ 15
	ns.ts[tsLimit] = ns.stackBase + machineStackSlack
	ns.ts[tsStackEnd] = ns.valuesBase + valueStackBytes - 8*leafSlots
	ns.ts[tsFuel] = fuelPeriod
	ns.ts[tsExitFn] = uint64(stubs.exit)
	ns.ts[tsMove], ns.ts[tsFill] = uint64(stubs.move), uint64(stubs.fill)
	old := t.stack
	t.stack = unsafe.Slice((*uint64)(unsafe.Pointer(&values[0])), valueStackBytes/8)
	copy(t.stack, old)
	t.gen++
	t.ns = ns
	t.noNative = false
	t.nativeTop()
	runtime.AddCleanup(t, func(ns *nativeState) {
		host.UnmapStack(ns.values)
		host.UnmapStack(ns.stack)
	}, ns)
}

// swap runs code at stub, with R12 at the thread's state, until it leaves.
//
//go:noescape
func swap(stub uintptr, ts *uint64)

// nativeStart runs compiled function f, whose arguments are at
// t.stack[at:], on the top run.
func (t *Thread) nativeStart(f *Func, at int) error {
	ts := t.ns.ts
	t.runs[len(t.runs)-1].native = true
	t.runs[len(t.runs)-1].nsp = ts[tsSP]
	ts[tsFP] = t.ns.valuesBase + uint64(at)*8
	ts[tsCtx] = uint64(f.nctx)
	ts[tsTarget] = uint64(f.machine())
	return t.nativeRun(stubs.entry)
}

// nativeAbort ends the top run's compiled frames.
func (t *Thread) nativeAbort() {
	t.ns.ts[tsSP] = t.runs[len(t.runs)-1].nsp
}

// nativeRun runs the top run's compiled code from stub until it returns
// or fails, doing what it leaves for the host. Without a stub, the code has
// just left.
func (t *Thread) nativeRun(stub uintptr) error {
	ns := t.ns
	ts := ns.ts
	for {
		if stub != 0 {
			swap(stub, &ts[0])
		}
		stub = stubs.resume
		word := ts[tsExit]
		kind := word & 0xff
		switch kind {
		case exitDone:
			return nil
		case exitTrap:
			t.nativeAbort()
			return trap(TrapCode(ts[tsArg]))
		case exitCheck:
			ts[tsFuel] = fuelPeriod
			if t.Interrupt != nil {
				if err := t.Interrupt(); err != nil {
					t.nativeAbort()
					return err
				}
			}
			continue
		}
		sp, fp, ctx := ts[tsSP], ts[tsFP], ts[tsCtx]
		inst := t.instanceOf(ctx)
		if inst == nil {
			t.nativeAbort()
			return errors.New("wasm: compiled code left from an instance it does not know")
		}
		if kind == exitCompile {
			i := int(word >> 40)
			at, err := inst.Module.compileNow(i)
			if err != nil {
				t.nativeAbort()
				return err
			}
			atomic.StoreUintptr(&inst.funcs[inst.Module.importedFuncs+i].native, at)
			ts[tsTarget] = uint64(at)
			continue
		}
		fn, pc := inst.Module.nc.fns[word>>40].Load(), int(uint32(word>>8))
		fi := int((fp - ns.valuesBase) / 8)
		r := t.stack[fi : fi+fn.frameSize]
		in := &fn.ins[pc]
		saved := t.sp
		t.sp = fi + fn.frameSize
		var err error
		switch kind {
		case exitCall:
			callee := *(**Func)(unsafe.Pointer(&ts[tsArg]))
			err = t.invoke(callee, fi+int(in.a), false)
			if err == ErrSuspend && t.CanSuspend() {
				t.sp = saved
				t.susp = &suspension{at: fi + int(in.a), n: slotCount(callee.typ.Results), end: fi + fn.frameSize, types: callee.typ.Results,
					native: true, sp: sp, fp: fp, ctx: ctx}
				t.nativeTop()
				return ErrSuspended
			}
		case exitRare:
			var tc TrapCode
			tc, err = t.rare(in, r, inst, memOf(inst), fn)
			if err == nil && tc != noTrap {
				err = trap(tc)
			}
		case exitThrow:
			err = thrown(in, r, inst, fn)
		}
		t.sp = saved
		if err == nil {
			ts[tsSP], ts[tsFP], ts[tsCtx] = sp, fp, ctx
			continue
		}
		if exc, ok := err.(*Exception); ok && t.nativeCatch(exc, sp, fp, ctx) {
			continue
		}
		if err == ErrSuspend {
			err = errors.New("wasm: cannot suspend")
		}
		t.nativeAbort()
		return err
	}
}

// thrown is the exception that a throw, throw_ref or rethrow throws.
func thrown(in *instr, r []uint64, inst *Instance, fn *funcCode) error {
	switch in.op {
	case opThrow:
		tag := inst.tags[in.imm]
		p := make([]uint64, slotCount(tag.typ.Params))
		copy(p, r[in.a:])
		return inst.heap.NewException(tag, p)
	case opThrowRef:
		if r[in.b] == 0 {
			return trap(TrapRethrowNull)
		}
		return inst.heap.exception(r[in.b])
	}
	exc := inst.heap.exception(r[fn.hiddenBase+int(in.imm)])
	if exc == nil {
		return trap(TrapRethrowNull)
	}
	return exc
}

// nativeCatch unwinds the compiled frames of the top run from the exit at
// sp, looking for a catch of exc. It reports whether one took it: the code
// then goes on there when it resumes.
func (t *Thread) nativeCatch(exc *Exception, sp, fp, ctx uint64) bool {
	ns := t.ns
	at, resume := sp, sp
	for {
		ret := ns.word(at)
		if ret == uint64(stubs.entryRet) {
			return false
		}
		fn, pc, ok := siteOf(ret)
		inst := t.instanceOf(ctx)
		if !ok || inst == nil {
			return false
		}
		if h, cc := findCatch(fn, inst, pc, exc); cc != nil {
			dst := int((fp-ns.valuesBase)/8) + int(cc.dst)
			if cc.tag >= 0 {
				dst += copy(t.stack[dst:], exc.Payload)
			}
			if cc.ref {
				t.stack[dst] = inst.heap.exnRef(exc)
			}
			if h.hidden >= 0 {
				t.stack[int((fp-ns.valuesBase)/8)+fn.hiddenBase+h.hidden] = inst.heap.exnRef(exc)
			}
			ns.setWord(resume, uint64(fn.native)+uint64(fn.pcOff[cc.target]))
			ns.ts[tsSP], ns.ts[tsFP], ns.ts[tsCtx] = resume, fp, ctx
			return true
		}
		// to the caller: past the function's return address are the
		// caller's frame and context
		at = resume + unwindRet
		if ns.word(at) == uint64(stubs.entryRet) {
			return false
		}
		fp, ctx = ns.word(at+unwindFP), ns.word(at+unwindCtx)
		resume = at + unwindResume
	}
}

// nativeResume goes on with a thread that suspended in compiled code.
func (t *Thread) nativeResume(s *suspension, exc *Exception) error {
	ts := t.ns.ts
	if exc != nil {
		if !t.nativeCatch(exc, s.sp, s.fp, s.ctx) {
			t.nativeAbort()
			return exc
		}
	} else {
		ts[tsSP], ts[tsFP], ts[tsCtx] = s.sp, s.fp, s.ctx
	}
	return t.nativeRun(stubs.resume)
}

// A Direct is a compiled function for machine code of the embedder's to
// call, without Go in between. That code puts the arguments, a word each, at
// the address that TopWord points to, unless it is 0 (then the thread cannot
// be called now, or has no room), and calls DirectCode with the address of
// the Direct in RAX (X0). DirectCode keeps RBX, RBP and R12 to R15 (X19 to
// X22, X28 and X29) and needs 128 bytes of the stack. It returns 0 in RAX,
// and the results are where the arguments were, or something else: then the
// call goes on with Finish.
type Direct struct {
	ts     *uint64
	ctx    uint64
	target uint64
	t      *Thread
	f      *Func
}

// maxDirect is how many words of arguments and results there may be.
const maxDirect = 16

// DirectCode is the address of the code that calls a Direct.
func DirectCode() uintptr { return stubs.direct }

// Direct returns f to call on t, or nil if it is not compiled.
func (t *Thread) Direct(f *Func) *Direct {
	if t.ns == nil || f.machine() == 0 || f.inst == nil || f.inst.heap != t.heap ||
		slotCount(f.typ.Params) > maxDirect || slotCount(f.typ.Results) > maxDirect {
		return nil
	}
	return &Direct{ts: &t.ns.ts[0], ctx: uint64(f.nctx), target: uint64(f.machine()), t: t, f: f}
}

// TopWord is where the address of the arguments is.
func (d *Direct) TopWord() *uint64 { return &d.t.ns.ts[tsTop] }

// nativeTop sets tsTop, for t.sp.
func (t *Thread) nativeTop() {
	top := uint64(0)
	if t.susp == nil && t.sp+leafSlots <= valueStackBytes/8 {
		top = t.ns.valuesBase + uint64(t.sp)*8
	}
	t.ns.ts[tsTop] = top
}

// Finish goes on with a call of d that DirectCode left unfinished, as
// Call does. The results are the thread's: they are good until its next call.
func (d *Direct) Finish() ([]uint64, error) {
	t, at := d.t, d.t.sp
	t.runs = append(t.runs, run{base: len(t.frames), sp: at, f: d.f, native: true, nsp: t.ns.ts[tsRunSP]})
	var err error
	if len(t.runs) > maxFrames {
		t.nativeAbort()
		err = trap(TrapStackExhausted)
	} else {
		err = t.nativeRun(0)
	}
	t.runs = t.runs[:len(t.runs)-1]
	t.setSP(at)
	if err != nil {
		return nil, err
	}
	res := t.stack[at : at+slotCount(d.f.typ.Results)]
	maskResults(res, d.f.typ.Results)
	return res, nil
}

// The memory of a heap (heap.go).

func mapArena(size int) []byte {
	b, err := host.MapStack(size)
	if err != nil {
		return nil
	}
	return b
}

func unmapArena(b []byte) { host.UnmapStack(b) }

// typeTable is what compiled code reads of types: for each, at its rtt
// (typeDef.rtt), sixteen words: its kind and how many supertypes it has,
// and the rtts of the supertypes from the top down, then its own, as many
// as there is room for. It is made for the first type that needs it.
var typeTable struct {
	base uint64 // 0 if there is none
	mem  []byte
}

// typeTableBase is where the table is, for code that is to read it.
func typeTableBase() uint64 {
	if typeTable.base == 0 {
		panic("no memory for the table of types") // what needs it is interpreted
	}
	return typeTable.base
}

const (
	descWords = 1 << rttShift / 4
	descRTTs  = 4 // where the rtts begin, in bytes
)

// describeType puts d in the table; typeDefs is locked.
func describeType(d *typeDef) {
	if typeTable.mem == nil {
		if d.kind == defFunc && d.final && d.super < 0 {
			return
		}
		b, err := host.MapStack(maxTypeID << rttShift)
		if err != nil {
			return
		}
		typeTable.mem = b
		typeTable.base = uint64(uintptr(unsafe.Pointer(&b[0])))
		for _, e := range (*typeDefs.list.Load())[1:d.id] {
			describeType(e)
		}
	}
	w := unsafe.Slice((*uint32)(unsafe.Pointer(&typeTable.mem[d.rtt()])), descWords)
	w[0] = uint32(d.kind) | uint32(len(d.above)-1)<<8
	for i, id := range d.above[:min(len(d.above), maxDepth+1)] {
		w[1+i] = id << rttShift
	}
}
