package wasm

import (
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
)

// A Thread runs code: it holds the values and the frames of the calls in
// progress. A host function that calls into code again does so on the
// thread it was called on (its calls nest), or on another. A thread is not
// safe for concurrent use.
type Thread struct {
	stack  []uint64
	gen    int // how often the stack moved
	sp     int // the first slot free for a call
	frames []frame
	runs   []run
	susp   *suspension

	// CanBlock says whether memory.atomic.wait may block the thread (a
	// browser's main thread may not).
	CanBlock bool
	// Waiter, if set, is what the code waits and notifies with.
	Waiter Waiter
	// Interrupt, if set, is called now and then while code runs: an
	// error it returns stops the code, which returns it.
	Interrupt func() error
	// Data is the embedder's.
	Data any

	heap   *Heap   // the instances' that are made on it (Heap.NewThread)
	joined []*Heap // those that know of it

	ns       *nativeState // compiled code's stacks (native.go)
	noNative bool
}

type frame struct {
	fn   *funcCode
	inst *Instance
	pc   int
	fp   int
}

// A run is a call of the embedder's: its frames start at base.
type run struct {
	base        int
	sp          int
	f           *Func
	suspendable bool
	native      bool   // it runs compiled code
	nsp         uint64 // and its machine stack began here
}

// A suspension is a suspended thread: the host function's results go to
// the slots at at.
type suspension struct {
	at    int
	n     int
	end   int // of the frames
	types []ValType
	// In compiled code: where it left.
	native      bool
	sp, fp, ctx uint64
}

const (
	maxFrames     = 50000
	maxStackSlots = 1 << 23 // 64 MiB
	fuelPeriod    = 1 << 14
)

var (
	// ErrSuspended is what Start and Resume return for a thread that a
	// host function suspended (ErrSuspend).
	ErrSuspended = errors.New("wasm: suspended")
	errBusy      = errors.New("wasm: thread is suspended")
)

// NewThread makes a thread with a heap of its own.
func NewThread() *Thread { return NewHeap().NewThread() }

// Call calls f with args and returns its results.
func (t *Thread) Call(f *Func, args ...uint64) ([]uint64, error) {
	return t.call(nil, f, args, false)
}

// CallTo is Call that appends the results to res.
func (t *Thread) CallTo(res []uint64, f *Func, args []uint64) ([]uint64, error) {
	return t.call(res, f, args, false)
}

// Start calls f on a thread with nothing else running, as Call does, but a
// host function that f reaches with only f's code between them may
// suspend the thread (ErrSuspend): Start then returns ErrSuspended, and
// Resume goes on.
func (t *Thread) Start(f *Func, args ...uint64) ([]uint64, error) {
	if len(t.frames) != 0 || len(t.runs) != 0 {
		return nil, errBusy
	}
	return t.call(nil, f, args, true)
}

// CanSuspend reports whether a host function called now may return
// ErrSuspend.
func (t *Thread) CanSuspend() bool {
	return len(t.runs) == 1 && t.runs[0].suspendable
}

// Suspended reports whether the thread is suspended.
func (t *Thread) Suspended() bool { return t.susp != nil }

// SuspendedResults are the result types of the host function that
// suspended the thread: what Resume takes.
func (t *Thread) SuspendedResults() []ValType {
	if t.susp == nil {
		return nil
	}
	return t.susp.types
}

// Resume goes on with a suspended thread: the host function that
// suspended it returns results, or fails with err.
func (t *Thread) Resume(results []uint64, err error) ([]uint64, error) {
	s := t.susp
	if s == nil {
		return nil, errors.New("wasm: thread is not suspended")
	}
	t.susp = nil
	if s.native {
		if err == nil {
			copy(t.stack[s.at:s.at+s.n], results)
			maskResults(t.stack[s.at:], s.types)
			err = t.nativeResume(s, nil)
		} else if exc, ok := err.(*Exception); ok {
			err = t.nativeResume(s, exc)
		} else {
			t.nativeAbort()
		}
		return t.finish(err)
	}
	if err == nil {
		copy(t.stack[s.at:s.at+s.n], results)
		maskResults(t.stack[s.at:], s.types)
		err = t.run()
	} else if exc, ok := err.(*Exception); ok {
		if t.unwind(exc, 0) {
			err = t.run()
		} else {
			err = exc
		}
	} else {
		t.frames = t.frames[:0]
	}
	return t.finish(err)
}

func (t *Thread) call(res []uint64, f *Func, args []uint64, suspendable bool) ([]uint64, error) {
	if t.susp != nil {
		return nil, errBusy
	}
	ft := f.typ
	np, nr := slotCount(ft.Params), slotCount(ft.Results)
	if len(args) != np {
		return nil, errors.New("wasm: wrong number of arguments")
	}
	if f.inst != nil && f.inst.heap != t.heap {
		t.join(f.inst.heap)
	}
	at := t.sp
	if !t.ensure(at + max(np, nr)) {
		return nil, trap(TrapStackExhausted)
	}
	copy(t.stack[at:], args)
	maskResults(t.stack[at:], ft.Params)
	if err := t.invoke(f, at, suspendable); err != nil {
		if err == ErrSuspend {
			err = errors.New("wasm: cannot suspend")
		}
		return nil, err // ErrSuspended too: the run waits for Resume
	}
	return append(res, t.stack[at:at+nr]...), nil
}

// invoke calls f with its arguments at t.stack[at:], where it leaves its
// results: a call of the embedder's (call), or of code by code. A run of
// code that may suspend (suspendable) and does returns ErrSuspended and
// stays, for Resume.
func (t *Thread) invoke(f *Func, at int, suspendable bool) error {
	ft := f.typ
	if f.host != nil {
		np, nr := slotCount(ft.Params), slotCount(ft.Results)
		n := max(np, nr)
		if !t.ensure(at + n) {
			return trap(TrapStackExhausted)
		}
		saved := t.sp
		t.setSP(at + n)
		if t.heap != nil && t.heap.want {
			t.heap.Collect()
		}
		s := t.stack[at : at+n]
		gen := t.gen
		err := f.host(t, s)
		t.setSP(saved)
		if t.gen != gen {
			copy(t.stack[at:at+n], s)
		}
		if err == nil {
			maskResults(t.stack[at:at+nr], ft.Results)
		}
		return err
	}
	code := f.code
	if !t.ensure(at+code.frameSize) || len(t.frames) >= maxFrames || len(t.runs) >= maxFrames {
		return trap(TrapStackExhausted)
	}
	clear(t.stack[at+code.paramSlots : at+code.localSlots])
	saved := t.sp
	t.runs = append(t.runs, run{base: len(t.frames), sp: at, f: f, suspendable: suspendable})
	var err error
	if t.ns != nil && f.machine() != 0 {
		err = t.nativeStart(f, at)
	} else {
		t.frames = append(t.frames, frame{fn: code, inst: f.inst, fp: at})
		err = t.run()
	}
	if err == ErrSuspended {
		return err
	}
	t.runs = t.runs[:len(t.runs)-1]
	t.setSP(saved)
	if err == nil {
		maskResults(t.stack[at:at+slotCount(ft.Results)], ft.Results)
	}
	return err
}

// finish ends a run that returned err.
func (t *Thread) finish(err error) ([]uint64, error) {
	if err == ErrSuspended {
		return nil, err
	}
	r := t.runs[len(t.runs)-1]
	t.runs = t.runs[:len(t.runs)-1]
	t.setSP(r.sp)
	if err != nil {
		return nil, err
	}
	nr := slotCount(r.f.typ.Results)
	res := make([]uint64, nr)
	copy(res, t.stack[r.sp:r.sp+nr])
	return res, nil
}

// setSP sets t.sp, before the embedder's code runs.
func (t *Thread) setSP(n int) {
	t.sp = n
	if t.ns != nil {
		t.nativeTop()
	}
}

// maskResults zero-extends the i32 and f32 values among vals.
func maskResults(vals []uint64, types []ValType) {
	i := 0
	for _, ty := range types {
		if i >= len(vals) {
			return
		}
		switch ty {
		case I32, F32:
			vals[i] = uint64(uint32(vals[i]))
		case V128:
			i++
		}
		i++
	}
}

// ensure makes the stack at least n slots long.
func (t *Thread) ensure(n int) bool {
	if t.ns == nil && !t.noNative {
		t.allocNative()
	}
	if n <= len(t.stack) {
		return true
	}
	if t.ns != nil {
		return false
	}
	if n > maxStackSlots {
		return false
	}
	c := max(2*len(t.stack), n, 1024)
	c = min(c, maxStackSlots)
	ns := make([]uint64, c)
	copy(ns, t.stack)
	t.stack = ns
	t.gen++
	return true
}

// abort ends the run's frames with err.
func (t *Thread) abort(base int, err error) error {
	t.frames = t.frames[:base]
	return err
}

// unwind looks for a catch of exc in the frames from the top down to base:
// it reports whether one took it, leaving the frames above it popped and
// its frame to go on at the catch.
func (t *Thread) unwind(exc *Exception, base int) bool {
	for len(t.frames) > base {
		fr := &t.frames[len(t.frames)-1]
		if len(fr.fn.handlers) > 0 {
			if h, cc := findCatch(fr.fn, fr.inst, fr.pc-1, exc); cc != nil {
				dst := fr.fp + int(cc.dst)
				if cc.tag >= 0 {
					dst += copy(t.stack[dst:], exc.Payload)
				}
				if cc.ref {
					t.stack[dst] = fr.inst.heap.exnRef(exc)
				}
				if h.hidden >= 0 {
					t.stack[fr.fp+fr.fn.hiddenBase+h.hidden] = fr.inst.heap.exnRef(exc)
				}
				fr.pc = cc.target
				return true
			}
		}
		t.frames = t.frames[:len(t.frames)-1]
	}
	return false
}

func findCatch(fn *funcCode, inst *Instance, pc int, exc *Exception) (*handler, *catchClause) {
	h := -1
	for i := len(fn.handlers) - 1; i >= 0; i-- {
		if hh := &fn.handlers[i]; hh.start <= pc && pc < hh.end {
			h = i
			break
		}
	}
	for h >= 0 {
		hh := &fn.handlers[h]
		if hh.delegate {
			h = hh.next
			continue
		}
		for i := range hh.catches {
			cc := &hh.catches[i]
			if cc.tag < 0 || inst.tags[cc.tag] == exc.Tag {
				return hh, cc
			}
		}
		h = hh.parent
	}
	return nil, nil
}

func memOf(inst *Instance) []byte {
	if inst.mem == nil {
		return nil
	}
	return inst.mem.Bytes()
}

// grown reports whether a shared memory has grown since mem was taken: an
// access beyond mem may be within it now.
func grown(inst *Instance, mem []byte) bool {
	return inst.mem != nil && inst.mem.all != nil && uint64(len(mem)) != inst.mem.size.Load()
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

func f32(v uint64) float32  { return math.Float32frombits(uint32(v)) }
func f64(v uint64) float64  { return math.Float64frombits(v) }
func u32f(f float32) uint64 { return uint64(math.Float32bits(f)) }
func u64f(f float64) uint64 { return math.Float64bits(f) }

// run runs the frames of the thread's top run until it returns.
func (t *Thread) run() error {
	base := t.runs[len(t.runs)-1].base
	fuel := fuelPeriod
	var (
		callee  *Func
		argAt   int // the callee's first argument, in the stack
		exc     *Exception
		tc      TrapCode
		tail    bool
		trapErr error
	)
outer:
	for {
		fr := &t.frames[len(t.frames)-1]
		fn := fr.fn
		code := fn.ins
		pc := fr.pc
		fp := fr.fp
		inst := fr.inst
		r := t.stack[fp : fp+fn.frameSize : fp+fn.frameSize]
		mem := memOf(inst)
		for {
			in := &code[pc]
			pc++
			switch in.op {
			case opUnreachable:
				tc = TrapUnreachable
				goto trap
			case opJmp:
				pc = int(in.imm)
			case opBrIf:
				if uint32(r[in.b]) != 0 {
					pc = int(in.imm)
				}
			case opBrIfNot:
				if uint32(r[in.b]) == 0 {
					pc = int(in.imm)
				}
			case opBrIfZero64:
				if r[in.b] == 0 {
					pc = int(in.imm)
				}
			case opBrIfNonZero64:
				if r[in.b] != 0 {
					pc = int(in.imm)
				}
			case opBrTest:
				if uint32(r[in.b])&uint32(r[in.c]) != 0 {
					pc = int(in.imm)
				}
			case opBrTest + tstZero:
				if uint32(r[in.b])&uint32(r[in.c]) == 0 {
					pc = int(in.imm)
				}
			case opBrTest + tstImm:
				if uint32(r[in.b])&in.c != 0 {
					pc = int(in.imm)
				}
			case opBrTest + tstImm + tstZero:
				if uint32(r[in.b])&in.c == 0 {
					pc = int(in.imm)
				}
			case opBrTest + tst64:
				if r[in.b]&r[in.c] != 0 {
					pc = int(in.imm)
				}
			case opBrTest + tst64 + tstZero:
				if r[in.b]&r[in.c] == 0 {
					pc = int(in.imm)
				}
			case opBrTest + tst64 + tstImm:
				if r[in.b]&uint64(int32(in.c)) != 0 {
					pc = int(in.imm)
				}
			case opBrTest + tst64 + tstImm + tstZero:
				if r[in.b]&uint64(int32(in.c)) == 0 {
					pc = int(in.imm)
				}
			case opBrCmp + 0:
				if uint32(r[in.b]) == uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 1:
				if uint32(r[in.b]) != uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 2:
				if int32(r[in.b]) < int32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 3:
				if uint32(r[in.b]) < uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 4:
				if int32(r[in.b]) > int32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 5:
				if uint32(r[in.b]) > uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 6:
				if int32(r[in.b]) <= int32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 7:
				if uint32(r[in.b]) <= uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 8:
				if int32(r[in.b]) >= int32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp + 9:
				if uint32(r[in.b]) >= uint32(r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmpI + 0:
				if uint32(r[in.b]) == in.c {
					pc = int(in.imm)
				}
			case opBrCmpI + 1:
				if uint32(r[in.b]) != in.c {
					pc = int(in.imm)
				}
			case opBrCmpI + 2:
				if int32(r[in.b]) < int32(in.c) {
					pc = int(in.imm)
				}
			case opBrCmpI + 3:
				if uint32(r[in.b]) < in.c {
					pc = int(in.imm)
				}
			case opBrCmpI + 4:
				if int32(r[in.b]) > int32(in.c) {
					pc = int(in.imm)
				}
			case opBrCmpI + 5:
				if uint32(r[in.b]) > in.c {
					pc = int(in.imm)
				}
			case opBrCmpI + 6:
				if int32(r[in.b]) <= int32(in.c) {
					pc = int(in.imm)
				}
			case opBrCmpI + 7:
				if uint32(r[in.b]) <= in.c {
					pc = int(in.imm)
				}
			case opBrCmpI + 8:
				if int32(r[in.b]) >= int32(in.c) {
					pc = int(in.imm)
				}
			case opBrCmpI + 9:
				if uint32(r[in.b]) >= in.c {
					pc = int(in.imm)
				}
			case opBrCmp64 + 0:
				if r[in.b] == r[in.c] {
					pc = int(in.imm)
				}
			case opBrCmp64 + 1:
				if r[in.b] != r[in.c] {
					pc = int(in.imm)
				}
			case opBrCmp64 + 2, opBrCmp64 + 3, opBrCmp64 + 4, opBrCmp64 + 5, opBrCmp64 + 6, opBrCmp64 + 7, opBrCmp64 + 8, opBrCmp64 + 9:
				if compare64(in.op-opBrCmp64, r[in.b], r[in.c]) {
					pc = int(in.imm)
				}
			case opBrCmp64I + 0, opBrCmp64I + 1, opBrCmp64I + 2, opBrCmp64I + 3, opBrCmp64I + 4,
				opBrCmp64I + 5, opBrCmp64I + 6, opBrCmp64I + 7, opBrCmp64I + 8, opBrCmp64I + 9:
				if compare64(in.op-opBrCmp64I, r[in.b], uint64(int64(int32(in.c)))) {
					pc = int(in.imm)
				}
			case opBrOnCast, opBrOnCastFail:
				if refIs(r[in.b], ValType(in.c)) == (in.op == opBrOnCast) {
					pc = int(in.imm)
				}
			case opBrTable:
				tab := fn.brTables[in.imm]
				i := uint64(uint32(r[in.b]))
				if i >= uint64(len(tab)) {
					i = uint64(len(tab) - 1)
				}
				pc = int(tab[i])
			case opCheck:
				fuel--
				if fuel <= 0 {
					fuel = fuelPeriod
					if t.Interrupt != nil {
						if err := t.Interrupt(); err != nil {
							t.frames[len(t.frames)-1].pc = pc
							return t.abort(base, err)
						}
					}
					mem = memOf(inst)
				}
			case opReturn:
				if in.b != 0 {
					copy(r[:fn.resultSlots], r[in.b:])
				}
				t.frames = t.frames[:len(t.frames)-1]
				if len(t.frames) == base {
					return nil
				}
				continue outer
			case opCall:
				callee = inst.funcs[in.imm]
				argAt = fp + int(in.a)
				tail = false
				goto call
			case opCallIndirect, opReturnCallIndirect:
				tb := inst.tables[in.c]
				i := uint64(uint32(r[in.b]))
				if i >= uint64(len(tb.funcs)) {
					tc = TrapTableOutOfBounds
					goto trap
				}
				callee = tb.funcs[i]
				if callee == nil {
					tc = TrapIndirectCallNull
					goto trap
				}
				if !isSub(callee.tid, uint32(in.imm)) {
					tc = TrapIndirectCallType
					goto trap
				}
				argAt = fp + int(in.a)
				tail = in.op == opReturnCallIndirect
				goto call
			case opCallRef, opReturnCallRef:
				callee = FuncOf(r[in.b])
				if callee == nil {
					tc = TrapNullReference
					goto trap
				}
				argAt = fp + int(in.a)
				tail = in.op == opReturnCallRef
				goto call
			case opReturnCall:
				callee = inst.funcs[in.imm]
				argAt = fp + int(in.a)
				tail = true
				goto call
			case opThrow:
				tag := inst.tags[in.imm]
				n := slotCount(tag.typ.Params)
				p := make([]uint64, n)
				copy(p, r[in.a:])
				exc = inst.heap.NewException(tag, p)
				goto throw
			case opThrowRef:
				if r[in.b] == 0 {
					tc = TrapRethrowNull
					goto trap
				}
				exc = inst.heap.exception(r[in.b])
				goto throw
			case opRethrow:
				exc = inst.heap.exception(r[fn.hiddenBase+int(in.imm)])
				if exc == nil {
					tc = TrapRethrowNull
					goto trap
				}
				goto throw
			case opConst:
				r[in.a] = in.imm
			case opConst128:
				r[in.a], r[in.a+1] = fn.consts[in.imm], fn.consts[in.imm+1]
			case opCopy:
				r[in.a] = r[in.b]
			case opCopy2:
				r[in.a], r[in.a+1] = r[in.b], r[in.b+1]
			case opSelect:
				if uint32(r[in.imm]) != 0 {
					r[in.a] = r[in.b]
				} else {
					r[in.a] = r[in.c]
				}
			case opSelect2:
				if uint32(r[in.imm]) != 0 {
					r[in.a], r[in.a+1] = r[in.b], r[in.b+1]
				} else {
					r[in.a], r[in.a+1] = r[in.c], r[in.c+1]
				}
			case opGlobalGet:
				r[in.a] = inst.globals[in.imm].val
			case opGlobalSet:
				inst.globals[in.imm].val = r[in.b]
			case opGlobalGet2:
				g := inst.globals[in.imm]
				r[in.a], r[in.a+1] = g.val, g.hi
			case opGlobalSet2:
				g := inst.globals[in.imm]
				g.val, g.hi = r[in.b], r[in.b+1]
			case opRefIsNull:
				r[in.a] = b2u(r[in.b] == 0)
			case opWrap:
				r[in.a] = uint64(uint32(r[in.b]))

			// loads and stores
			case opNum + 0x28, opNum + 0x2a: // i32.load, f32.load
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+4 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(binary.LittleEndian.Uint32(mem[ea:]))
			case opNum + 0x29, opNum + 0x2b: // i64.load, f64.load
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+8 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = binary.LittleEndian.Uint64(mem[ea:])
			case opNum + 0x2c: // i32.load8_s
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea >= uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(uint32(int32(int8(mem[ea]))))
			case opNum + 0x2d: // i32.load8_u
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea >= uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(mem[ea])
			case opNum + 0x2e: // i32.load16_s
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+2 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(uint32(int32(int16(binary.LittleEndian.Uint16(mem[ea:])))))
			case opNum + 0x2f: // i32.load16_u
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+2 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(binary.LittleEndian.Uint16(mem[ea:]))
			case opNum + 0x30: // i64.load8_s
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea >= uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(int64(int8(mem[ea])))
			case opNum + 0x31: // i64.load8_u
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea >= uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(mem[ea])
			case opNum + 0x32: // i64.load16_s
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+2 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(int64(int16(binary.LittleEndian.Uint16(mem[ea:]))))
			case opNum + 0x33: // i64.load16_u
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+2 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(binary.LittleEndian.Uint16(mem[ea:]))
			case opNum + 0x34: // i64.load32_s
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+4 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(int64(int32(binary.LittleEndian.Uint32(mem[ea:]))))
			case opNum + 0x35: // i64.load32_u
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+4 > uint64(len(mem)) {
					goto oob
				}
				r[in.a] = uint64(binary.LittleEndian.Uint32(mem[ea:]))
			case opNum + 0x36, opNum + 0x38, opNum + 0x3e: // i32.store, f32.store, i64.store32
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+4 > uint64(len(mem)) {
					goto oob
				}
				binary.LittleEndian.PutUint32(mem[ea:], uint32(r[in.c]))
			case opNum + 0x37, opNum + 0x39: // i64.store, f64.store
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+8 > uint64(len(mem)) {
					goto oob
				}
				binary.LittleEndian.PutUint64(mem[ea:], r[in.c])
			case opNum + 0x3a, opNum + 0x3c: // i32.store8, i64.store8
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea >= uint64(len(mem)) {
					goto oob
				}
				mem[ea] = byte(r[in.c])
			case opNum + 0x3b, opNum + 0x3d: // i32.store16, i64.store16
				ea := uint64(uint32(r[in.b])) + in.imm
				if ea+2 > uint64(len(mem)) {
					goto oob
				}
				binary.LittleEndian.PutUint16(mem[ea:], uint16(r[in.c]))

			// i32
			case opNum + 0x45:
				r[in.a] = b2u(uint32(r[in.b]) == 0)
			case opNum + 0x46:
				r[in.a] = b2u(uint32(r[in.b]) == uint32(r[in.c]))
			case opNum + 0x47:
				r[in.a] = b2u(uint32(r[in.b]) != uint32(r[in.c]))
			case opNum + 0x48:
				r[in.a] = b2u(int32(r[in.b]) < int32(r[in.c]))
			case opNum + 0x49:
				r[in.a] = b2u(uint32(r[in.b]) < uint32(r[in.c]))
			case opNum + 0x4a:
				r[in.a] = b2u(int32(r[in.b]) > int32(r[in.c]))
			case opNum + 0x4b:
				r[in.a] = b2u(uint32(r[in.b]) > uint32(r[in.c]))
			case opNum + 0x4c:
				r[in.a] = b2u(int32(r[in.b]) <= int32(r[in.c]))
			case opNum + 0x4d:
				r[in.a] = b2u(uint32(r[in.b]) <= uint32(r[in.c]))
			case opNum + 0x4e:
				r[in.a] = b2u(int32(r[in.b]) >= int32(r[in.c]))
			case opNum + 0x4f:
				r[in.a] = b2u(uint32(r[in.b]) >= uint32(r[in.c]))
			case opImm + 0x46:
				r[in.a] = b2u(uint32(r[in.b]) == uint32(in.imm))
			case opImm + 0x47:
				r[in.a] = b2u(uint32(r[in.b]) != uint32(in.imm))
			case opImm + 0x48:
				r[in.a] = b2u(int32(r[in.b]) < int32(in.imm))
			case opImm + 0x49:
				r[in.a] = b2u(uint32(r[in.b]) < uint32(in.imm))
			case opImm + 0x4a:
				r[in.a] = b2u(int32(r[in.b]) > int32(in.imm))
			case opImm + 0x4b:
				r[in.a] = b2u(uint32(r[in.b]) > uint32(in.imm))
			case opImm + 0x4c:
				r[in.a] = b2u(int32(r[in.b]) <= int32(in.imm))
			case opImm + 0x4d:
				r[in.a] = b2u(uint32(r[in.b]) <= uint32(in.imm))
			case opImm + 0x4e:
				r[in.a] = b2u(int32(r[in.b]) >= int32(in.imm))
			case opImm + 0x4f:
				r[in.a] = b2u(uint32(r[in.b]) >= uint32(in.imm))

			// i64 comparisons
			case opNum + 0x50:
				r[in.a] = b2u(r[in.b] == 0)
			case opNum + 0x51:
				r[in.a] = b2u(r[in.b] == r[in.c])
			case opNum + 0x52:
				r[in.a] = b2u(r[in.b] != r[in.c])
			case opNum + 0x53:
				r[in.a] = b2u(int64(r[in.b]) < int64(r[in.c]))
			case opNum + 0x54:
				r[in.a] = b2u(r[in.b] < r[in.c])
			case opNum + 0x55:
				r[in.a] = b2u(int64(r[in.b]) > int64(r[in.c]))
			case opNum + 0x56:
				r[in.a] = b2u(r[in.b] > r[in.c])
			case opNum + 0x57:
				r[in.a] = b2u(int64(r[in.b]) <= int64(r[in.c]))
			case opNum + 0x58:
				r[in.a] = b2u(r[in.b] <= r[in.c])
			case opNum + 0x59:
				r[in.a] = b2u(int64(r[in.b]) >= int64(r[in.c]))
			case opNum + 0x5a:
				r[in.a] = b2u(r[in.b] >= r[in.c])
			case opImm + 0x51:
				r[in.a] = b2u(r[in.b] == in.imm)
			case opImm + 0x52:
				r[in.a] = b2u(r[in.b] != in.imm)
			case opImm + 0x53:
				r[in.a] = b2u(int64(r[in.b]) < int64(in.imm))
			case opImm + 0x54:
				r[in.a] = b2u(r[in.b] < in.imm)
			case opImm + 0x55:
				r[in.a] = b2u(int64(r[in.b]) > int64(in.imm))
			case opImm + 0x56:
				r[in.a] = b2u(r[in.b] > in.imm)
			case opImm + 0x57:
				r[in.a] = b2u(int64(r[in.b]) <= int64(in.imm))
			case opImm + 0x58:
				r[in.a] = b2u(r[in.b] <= in.imm)
			case opImm + 0x59:
				r[in.a] = b2u(int64(r[in.b]) >= int64(in.imm))
			case opImm + 0x5a:
				r[in.a] = b2u(r[in.b] >= in.imm)

			// f32 and f64 comparisons
			case opNum + 0x5b:
				r[in.a] = b2u(f32(r[in.b]) == f32(r[in.c]))
			case opNum + 0x5c:
				r[in.a] = b2u(f32(r[in.b]) != f32(r[in.c]))
			case opNum + 0x5d:
				r[in.a] = b2u(f32(r[in.b]) < f32(r[in.c]))
			case opNum + 0x5e:
				r[in.a] = b2u(f32(r[in.b]) > f32(r[in.c]))
			case opNum + 0x5f:
				r[in.a] = b2u(f32(r[in.b]) <= f32(r[in.c]))
			case opNum + 0x60:
				r[in.a] = b2u(f32(r[in.b]) >= f32(r[in.c]))
			case opNum + 0x61:
				r[in.a] = b2u(f64(r[in.b]) == f64(r[in.c]))
			case opNum + 0x62:
				r[in.a] = b2u(f64(r[in.b]) != f64(r[in.c]))
			case opNum + 0x63:
				r[in.a] = b2u(f64(r[in.b]) < f64(r[in.c]))
			case opNum + 0x64:
				r[in.a] = b2u(f64(r[in.b]) > f64(r[in.c]))
			case opNum + 0x65:
				r[in.a] = b2u(f64(r[in.b]) <= f64(r[in.c]))
			case opNum + 0x66:
				r[in.a] = b2u(f64(r[in.b]) >= f64(r[in.c]))

			// i32 arithmetic
			case opNum + 0x67:
				r[in.a] = uint64(bits.LeadingZeros32(uint32(r[in.b])))
			case opNum + 0x68:
				r[in.a] = uint64(bits.TrailingZeros32(uint32(r[in.b])))
			case opNum + 0x69:
				r[in.a] = uint64(bits.OnesCount32(uint32(r[in.b])))
			case opNum + 0x6a:
				r[in.a] = uint64(uint32(r[in.b]) + uint32(r[in.c]))
			case opNum + 0x6b:
				r[in.a] = uint64(uint32(r[in.b]) - uint32(r[in.c]))
			case opNum + 0x6c:
				r[in.a] = uint64(uint32(r[in.b]) * uint32(r[in.c]))
			case opNum + 0x6d:
				x, y := int32(r[in.b]), int32(r[in.c])
				if y == 0 {
					tc = TrapDivByZero
					goto trap
				}
				if x == math.MinInt32 && y == -1 {
					tc = TrapIntOverflow
					goto trap
				}
				r[in.a] = uint64(uint32(x / y))
			case opNum + 0x6e:
				x, y := uint32(r[in.b]), uint32(r[in.c])
				if y == 0 {
					tc = TrapDivByZero
					goto trap
				}
				r[in.a] = uint64(x / y)
			case opNum + 0x6f:
				x, y := int32(r[in.b]), int32(r[in.c])
				if y == 0 {
					tc = TrapRemByZero
					goto trap
				}
				if y == -1 {
					r[in.a] = 0
				} else {
					r[in.a] = uint64(uint32(x % y))
				}
			case opNum + 0x70:
				x, y := uint32(r[in.b]), uint32(r[in.c])
				if y == 0 {
					tc = TrapRemByZero
					goto trap
				}
				r[in.a] = uint64(x % y)
			case opNum + 0x71:
				r[in.a] = uint64(uint32(r[in.b]) & uint32(r[in.c]))
			case opNum + 0x72:
				r[in.a] = uint64(uint32(r[in.b]) | uint32(r[in.c]))
			case opNum + 0x73:
				r[in.a] = uint64(uint32(r[in.b]) ^ uint32(r[in.c]))
			case opNum + 0x74:
				r[in.a] = uint64(uint32(r[in.b]) << (r[in.c] & 31))
			case opNum + 0x75:
				r[in.a] = uint64(uint32(int32(r[in.b]) >> (r[in.c] & 31)))
			case opNum + 0x76:
				r[in.a] = uint64(uint32(r[in.b]) >> (r[in.c] & 31))
			case opNum + 0x77:
				r[in.a] = uint64(bits.RotateLeft32(uint32(r[in.b]), int(r[in.c]&31)))
			case opNum + 0x78:
				r[in.a] = uint64(bits.RotateLeft32(uint32(r[in.b]), -int(r[in.c]&31)))
			case opImm + 0x6a:
				r[in.a] = uint64(uint32(r[in.b]) + uint32(in.imm))
			case opImm + 0x6c:
				r[in.a] = uint64(uint32(r[in.b]) * uint32(in.imm))
			case opImm + 0x71:
				r[in.a] = uint64(uint32(r[in.b]) & uint32(in.imm))
			case opImm + 0x72:
				r[in.a] = uint64(uint32(r[in.b]) | uint32(in.imm))
			case opImm + 0x73:
				r[in.a] = uint64(uint32(r[in.b]) ^ uint32(in.imm))
			case opImm + 0x74:
				r[in.a] = uint64(uint32(r[in.b]) << (in.imm & 31))
			case opImm + 0x75:
				r[in.a] = uint64(uint32(int32(r[in.b]) >> (in.imm & 31)))
			case opImm + 0x76:
				r[in.a] = uint64(uint32(r[in.b]) >> (in.imm & 31))
			case opImm + 0x77:
				r[in.a] = uint64(bits.RotateLeft32(uint32(r[in.b]), int(in.imm&31)))
			case opImm + 0x78:
				r[in.a] = uint64(bits.RotateLeft32(uint32(r[in.b]), -int(in.imm&31)))

			// i64 arithmetic
			case opNum + 0x79:
				r[in.a] = uint64(bits.LeadingZeros64(r[in.b]))
			case opNum + 0x7a:
				r[in.a] = uint64(bits.TrailingZeros64(r[in.b]))
			case opNum + 0x7b:
				r[in.a] = uint64(bits.OnesCount64(r[in.b]))
			case opNum + 0x7c:
				r[in.a] = r[in.b] + r[in.c]
			case opNum + 0x7d:
				r[in.a] = r[in.b] - r[in.c]
			case opNum + 0x7e:
				r[in.a] = r[in.b] * r[in.c]
			case opNum + 0x7f:
				x, y := int64(r[in.b]), int64(r[in.c])
				if y == 0 {
					tc = TrapDivByZero
					goto trap
				}
				if x == math.MinInt64 && y == -1 {
					tc = TrapIntOverflow
					goto trap
				}
				r[in.a] = uint64(x / y)
			case opNum + 0x80:
				if r[in.c] == 0 {
					tc = TrapDivByZero
					goto trap
				}
				r[in.a] = r[in.b] / r[in.c]
			case opNum + 0x81:
				x, y := int64(r[in.b]), int64(r[in.c])
				if y == 0 {
					tc = TrapRemByZero
					goto trap
				}
				if y == -1 {
					r[in.a] = 0
				} else {
					r[in.a] = uint64(x % y)
				}
			case opNum + 0x82:
				if r[in.c] == 0 {
					tc = TrapRemByZero
					goto trap
				}
				r[in.a] = r[in.b] % r[in.c]
			case opNum + 0x83:
				r[in.a] = r[in.b] & r[in.c]
			case opNum + 0x84:
				r[in.a] = r[in.b] | r[in.c]
			case opNum + 0x85:
				r[in.a] = r[in.b] ^ r[in.c]
			case opNum + 0x86:
				r[in.a] = r[in.b] << (r[in.c] & 63)
			case opNum + 0x87:
				r[in.a] = uint64(int64(r[in.b]) >> (r[in.c] & 63))
			case opNum + 0x88:
				r[in.a] = r[in.b] >> (r[in.c] & 63)
			case opNum + 0x89:
				r[in.a] = bits.RotateLeft64(r[in.b], int(r[in.c]&63))
			case opNum + 0x8a:
				r[in.a] = bits.RotateLeft64(r[in.b], -int(r[in.c]&63))
			case opImm + 0x7c:
				r[in.a] = r[in.b] + in.imm
			case opImm + 0x7e:
				r[in.a] = r[in.b] * in.imm
			case opImm + 0x83:
				r[in.a] = r[in.b] & in.imm
			case opImm + 0x84:
				r[in.a] = r[in.b] | in.imm
			case opImm + 0x85:
				r[in.a] = r[in.b] ^ in.imm
			case opImm + 0x86:
				r[in.a] = r[in.b] << (in.imm & 63)
			case opImm + 0x87:
				r[in.a] = uint64(int64(r[in.b]) >> (in.imm & 63))
			case opImm + 0x88:
				r[in.a] = r[in.b] >> (in.imm & 63)
			case opImm + 0x89:
				r[in.a] = bits.RotateLeft64(r[in.b], int(in.imm&63))
			case opImm + 0x8a:
				r[in.a] = bits.RotateLeft64(r[in.b], -int(in.imm&63))

			// f32
			case opNum + 0x8b:
				r[in.a] = r[in.b] &^ (1 << 31) & 0xffffffff
			case opNum + 0x8c:
				r[in.a] = (r[in.b] ^ 1<<31) & 0xffffffff
			case opNum + 0x8d:
				r[in.a] = u32f(float32(math.Ceil(float64(f32(r[in.b])))))
			case opNum + 0x8e:
				r[in.a] = u32f(float32(math.Floor(float64(f32(r[in.b])))))
			case opNum + 0x8f:
				r[in.a] = u32f(float32(math.Trunc(float64(f32(r[in.b])))))
			case opNum + 0x90:
				r[in.a] = u32f(float32(math.RoundToEven(float64(f32(r[in.b])))))
			case opNum + 0x91:
				r[in.a] = u32f(float32(math.Sqrt(float64(f32(r[in.b])))))
			case opNum + 0x92:
				r[in.a] = u32f(f32(r[in.b]) + f32(r[in.c]))
			case opNum + 0x93:
				r[in.a] = u32f(f32(r[in.b]) - f32(r[in.c]))
			case opNum + 0x94:
				r[in.a] = u32f(f32(r[in.b]) * f32(r[in.c]))
			case opNum + 0x95:
				r[in.a] = u32f(f32(r[in.b]) / f32(r[in.c]))
			case opNum + 0x96:
				r[in.a] = u32f(fmin32(f32(r[in.b]), f32(r[in.c])))
			case opNum + 0x97:
				r[in.a] = u32f(fmax32(f32(r[in.b]), f32(r[in.c])))
			case opNum + 0x98:
				r[in.a] = (r[in.b]&^(1<<31) | r[in.c]&(1<<31)) & 0xffffffff

			// f64
			case opNum + 0x99:
				r[in.a] = r[in.b] &^ (1 << 63)
			case opNum + 0x9a:
				r[in.a] = r[in.b] ^ 1<<63
			case opNum + 0x9b:
				r[in.a] = u64f(round64(math.Ceil, f64(r[in.b])))
			case opNum + 0x9c:
				r[in.a] = u64f(round64(math.Floor, f64(r[in.b])))
			case opNum + 0x9d:
				r[in.a] = u64f(round64(math.Trunc, f64(r[in.b])))
			case opNum + 0x9e:
				r[in.a] = u64f(round64(math.RoundToEven, f64(r[in.b])))
			case opNum + 0x9f:
				r[in.a] = u64f(math.Sqrt(f64(r[in.b])))
			case opNum + 0xa0:
				r[in.a] = u64f(f64(r[in.b]) + f64(r[in.c]))
			case opNum + 0xa1:
				r[in.a] = u64f(f64(r[in.b]) - f64(r[in.c]))
			case opNum + 0xa2:
				r[in.a] = u64f(f64(r[in.b]) * f64(r[in.c]))
			case opNum + 0xa3:
				r[in.a] = u64f(f64(r[in.b]) / f64(r[in.c]))
			case opNum + 0xa4:
				r[in.a] = u64f(fmin64(f64(r[in.b]), f64(r[in.c])))
			case opNum + 0xa5:
				r[in.a] = u64f(fmax64(f64(r[in.b]), f64(r[in.c])))
			case opNum + 0xa6:
				r[in.a] = r[in.b]&^(1<<63) | r[in.c]&(1<<63)

			// conversions
			case opNum + 0xa8, opNum + 0xa9, opNum + 0xaa, opNum + 0xab, opNum + 0xae, opNum + 0xaf, opNum + 0xb0, opNum + 0xb1:
				v, ok := truncate(in.op-opNum, r[in.b])
				if !ok {
					tc = TrapInvalidConversion
					goto trap
				}
				r[in.a] = v
			case opNum + 0xac:
				r[in.a] = uint64(int64(int32(r[in.b])))
			case opNum + 0xb2:
				r[in.a] = u32f(float32(int32(r[in.b])))
			case opNum + 0xb3:
				r[in.a] = u32f(float32(uint32(r[in.b])))
			case opNum + 0xb4:
				r[in.a] = u32f(float32(int64(r[in.b])))
			case opNum + 0xb5:
				r[in.a] = u32f(u64ToF32(r[in.b]))
			case opNum + 0xb6:
				r[in.a] = u32f(float32(f64(r[in.b])))
			case opNum + 0xb7:
				r[in.a] = u64f(float64(int32(r[in.b])))
			case opNum + 0xb8:
				r[in.a] = u64f(float64(uint32(r[in.b])))
			case opNum + 0xb9:
				r[in.a] = u64f(float64(int64(r[in.b])))
			case opNum + 0xba:
				r[in.a] = u64f(float64(r[in.b]))
			case opNum + 0xbb:
				r[in.a] = u64f(float64(f32(r[in.b])))
			case opNum + 0xbc, opNum + 0xbd, opNum + 0xbe, opNum + 0xbf: // reinterpretations
				r[in.a] = r[in.b]
			case opNum + 0xc0:
				r[in.a] = uint64(uint32(int32(int8(r[in.b]))))
			case opNum + 0xc1:
				r[in.a] = uint64(uint32(int32(int16(r[in.b]))))
			case opNum + 0xc2:
				r[in.a] = uint64(int64(int8(r[in.b])))
			case opNum + 0xc3:
				r[in.a] = uint64(int64(int16(r[in.b])))
			case opNum + 0xc4:
				r[in.a] = uint64(int64(int32(r[in.b])))
			case opFC + 0, opFC + 1, opFC + 2, opFC + 3, opFC + 4, opFC + 5, opFC + 6, opFC + 7:
				r[in.a] = truncSat(in.op-opFC, r[in.b])

			default:
				var err error
				t.sp = fp + fn.frameSize // for a collection
				tc, err = t.rare(in, r, inst, mem, fn)
				if err != nil {
					t.frames[len(t.frames)-1].pc = pc
					return t.abort(base, err)
				}
				if in.op == opNum+0x40 {
					mem = memOf(inst) // memory.grow
				}
				if tc != noTrap {
					if tc == TrapMemoryOutOfBounds && grown(inst, mem) {
						mem = memOf(inst)
						pc--
						continue
					}
					goto trap
				}
			}
			continue

		oob:
			if grown(inst, mem) {
				mem = memOf(inst)
				pc--
				continue
			}
			tc = TrapMemoryOutOfBounds
			goto trap

		call:
			t.frames[len(t.frames)-1].pc = pc
			if callee.host != nil || t.ns != nil && callee.machine() != 0 {
				// the host's, or compiled code: a call that returns here
				ft := callee.typ
				np, nr := slotCount(ft.Params), slotCount(ft.Results)
				if tail {
					copy(r[:np], t.stack[argAt:argAt+np])
					argAt = fp
				}
				t.sp = fp + fn.frameSize
				err := t.invoke(callee, argAt, false)
				if err != nil {
					if e, ok := err.(*Exception); ok {
						exc = e
						goto throw
					}
					if err == ErrSuspend && t.CanSuspend() && !tail && callee.host != nil {
						t.susp = &suspension{at: argAt, n: nr, end: fp + fn.frameSize, types: ft.Results}
						t.setSP(t.sp)
						return ErrSuspended
					}
					if err == ErrSuspend {
						err = errors.New("wasm: cannot suspend")
					}
					return t.abort(base, err)
				}
				if tail {
					t.frames = t.frames[:len(t.frames)-1]
					if len(t.frames) == base {
						return nil
					}
				}
				continue outer
			}
			{
				cfn := callee.code
				nfp := argAt
				if tail {
					copy(r[:cfn.paramSlots], t.stack[argAt:argAt+cfn.paramSlots])
					nfp = fp
				} else if len(t.frames) >= maxFrames {
					tc = TrapStackExhausted
					goto trap
				}
				if !t.ensure(nfp + cfn.frameSize) {
					tc = TrapStackExhausted
					goto trap
				}
				clear(t.stack[nfp+cfn.paramSlots : nfp+cfn.localSlots])
				nf := frame{fn: cfn, inst: callee.inst, fp: nfp}
				if tail {
					t.frames[len(t.frames)-1] = nf
				} else {
					t.frames = append(t.frames, nf)
				}
				fuel--
				if fuel <= 0 {
					fuel = fuelPeriod
					if t.Interrupt != nil {
						if err := t.Interrupt(); err != nil {
							return t.abort(base, err)
						}
					}
				}
				continue outer
			}

		throw:
			t.frames[len(t.frames)-1].pc = pc
			if t.unwind(exc, base) {
				continue outer
			}
			return exc

		trap:
			t.frames[len(t.frames)-1].pc = pc
			trapErr = trap(tc)
			return t.abort(base, trapErr)
		}
	}
}

// compare64 is comparison k of x and y (opBrCmp).
func compare64(k uint16, x, y uint64) bool {
	switch k {
	case 0:
		return x == y
	case 1:
		return x != y
	case 2:
		return int64(x) < int64(y)
	case 3:
		return x < y
	case 4:
		return int64(x) > int64(y)
	case 5:
		return x > y
	case 6:
		return int64(x) <= int64(y)
	case 7:
		return x <= y
	case 8:
		return int64(x) >= int64(y)
	}
	return x >= y
}

// round64 rounds x, quieting a NaN as the processor's arithmetic does.
func round64(f func(float64) float64, x float64) float64 {
	if x != x {
		return x + x
	}
	return f(x)
}

// rare runs the instructions that neither the interpreter's loop nor
// compiled code has a case of its own for: tables, bulk memory, the size of
// the memory, references of functions, vectors and atomics. An access
// beyond mem may be within a shared memory that grew (grown).
func (t *Thread) rare(in *instr, r []uint64, inst *Instance, mem []byte, fn *funcCode) (TrapCode, error) {
	switch in.op {
	case opRefFunc:
		r[in.a] = inst.ref(uint32(in.imm))
	case opTableGet:
		v, ok := inst.tables[in.imm].Get(uint32(r[in.b]))
		if !ok {
			return TrapTableOutOfBounds, nil
		}
		r[in.a] = v
	case opTableSet:
		if !inst.tables[in.imm].Set(uint32(r[in.b]), r[in.c]) {
			return TrapTableOutOfBounds, nil
		}
	case opTableSize:
		r[in.a] = inst.tables[in.imm].size()
	case opTableGrow:
		prev, ok := inst.tables[in.imm].Grow(uint32(r[in.c]), r[in.b])
		if !ok {
			r[in.a] = uint64(math.MaxUint32)
		} else {
			r[in.a] = uint64(prev)
		}
	case opTableFill:
		tb := inst.tables[in.imm]
		i, n, v := uint64(uint32(r[in.a])), uint64(uint32(r[in.c])), r[in.b]
		if i+n > tb.size() {
			return TrapTableOutOfBounds, nil
		}
		tb.fill(i, n, v)
	case opTableCopy:
		dt, st := inst.tables[in.imm>>32], inst.tables[uint32(in.imm)]
		d, s, n := uint64(uint32(r[in.a])), uint64(uint32(r[in.b])), uint64(uint32(r[in.c]))
		if s+n > st.size() || d+n > dt.size() {
			return TrapTableOutOfBounds, nil
		}
		dt.copyFrom(d, st, s, n)
	case opTableInit:
		if err := inst.tableInit(uint32(in.imm>>32), uint32(in.imm), uint32(r[in.a]), uint32(r[in.b]), uint32(r[in.c])); err != nil {
			return TrapTableOutOfBounds, nil
		}
	case opElemDrop:
		inst.elems[in.imm] = nil
	case opMemoryInit:
		src := inst.datas[in.imm]
		d, s, n := uint64(uint32(r[in.a])), uint64(uint32(r[in.b])), uint64(uint32(r[in.c]))
		if s+n > uint64(len(src)) || d+n > uint64(len(mem)) {
			return TrapMemoryOutOfBounds, nil
		}
		copy(mem[d:d+n], src[s:s+n])
	case opDataDrop:
		inst.datas[in.imm] = nil
	case opMemoryCopy:
		d, s, n := uint64(uint32(r[in.a])), uint64(uint32(r[in.b])), uint64(uint32(r[in.c]))
		if s+n > uint64(len(mem)) || d+n > uint64(len(mem)) {
			return TrapMemoryOutOfBounds, nil
		}
		copy(mem[d:d+n], mem[s:s+n])
	case opMemoryFill:
		d, n := uint64(uint32(r[in.a])), uint64(uint32(r[in.c]))
		if d+n > uint64(len(mem)) {
			return TrapMemoryOutOfBounds, nil
		}
		b := byte(r[in.b])
		s := mem[d : d+n]
		for j := range s {
			s[j] = b
		}
	case opNum + 0x3f: // memory.size
		r[in.a] = inst.mem.Pages()
	case opNum + 0x40: // memory.grow
		prev, ok := inst.mem.Grow(uint64(uint32(r[in.b])))
		if ok {
			r[in.a] = prev
		} else {
			r[in.a] = uint64(math.MaxUint32)
		}
	default:
		switch {
		case in.op >= opStructNew:
			return t.gcOp(in, r, inst, fn), nil
		case in.op >= opAtomic:
			return t.atomic(in, r, mem, inst)
		case in.op >= opSIMD:
			return simd(in, r, mem, fn), nil
		}
		return rareNum(in, r), nil
	}
	return noTrap, nil
}

// noTrap is what an instruction that did not trap returns.
const noTrap TrapCode = -1

func fmin32(x, y float32) float32 {
	if x != x || y != y {
		return x + y
	}
	return min(x, y)
}

func fmax32(x, y float32) float32 {
	if x != x || y != y {
		return x + y
	}
	return max(x, y)
}

func fmin64(x, y float64) float64 {
	if x != x || y != y {
		return x + y
	}
	return min(x, y)
}

func fmax64(x, y float64) float64 {
	if x != x || y != y {
		return x + y
	}
	return max(x, y)
}

// u64ToF32 converts with one rounding (float32(float64(x)) would round
// twice).
func u64ToF32(x uint64) float32 {
	if x>>63 == 0 {
		return float32(int64(x))
	}
	// halve, keeping the lowest bit sticky
	h := x>>1 | x&1
	return float32(int64(h)) * 2
}

// truncate converts a float to an integer as the trapping truncations do
// (op is the opcode: 0xa8 to 0xb1); false if the value is out of range.
func truncate(op uint16, v uint64) (uint64, bool) {
	var x float64
	switch op {
	case 0xa8, 0xa9, 0xae, 0xaf:
		x = float64(f32(v))
	default:
		x = f64(v)
	}
	if x != x {
		return 0, false
	}
	switch op {
	case 0xa8, 0xaa: // i32 signed
		if x <= -2147483649 || x >= 2147483648 {
			return 0, false
		}
		return uint64(uint32(int32(x))), true
	case 0xa9, 0xab: // i32 unsigned
		if x <= -1 || x >= 4294967296 {
			return 0, false
		}
		return uint64(uint32(x)), true
	case 0xae, 0xb0: // i64 signed
		if x < -9223372036854775808 || x >= 9223372036854775808 {
			return 0, false
		}
		return uint64(int64(x)), true
	default: // i64 unsigned
		if x <= -1 || x >= 18446744073709551616 {
			return 0, false
		}
		return uint64(x), true
	}
}

// truncSat converts a float to an integer, saturating (sub is the 0xfc
// sub-opcode 0 to 7).
func truncSat(sub uint16, v uint64) uint64 {
	var x float64
	if sub&2 == 0 {
		x = float64(f32(v))
	} else {
		x = f64(v)
	}
	if x != x {
		return 0
	}
	switch sub {
	case 0, 2:
		if x <= math.MinInt32 {
			return 1 << 31
		}
		if x >= math.MaxInt32 {
			return math.MaxInt32
		}
		return uint64(uint32(int32(x)))
	case 1, 3:
		if x <= 0 {
			return 0
		}
		if x >= math.MaxUint32 {
			return math.MaxUint32
		}
		return uint64(uint32(x))
	case 4, 6:
		if x <= math.MinInt64 {
			return 1 << 63
		}
		if x >= 9223372036854775808 {
			return math.MaxInt64
		}
		return uint64(int64(x))
	default:
		if x <= 0 {
			return 0
		}
		if x >= 18446744073709551616 {
			return math.MaxUint64
		}
		return uint64(x)
	}
}

// rareNum runs the numeric instructions that compiled code may leave to
// the host, where the processor lacks what they need.
func rareNum(in *instr, r []uint64) TrapCode {
	switch in.op {
	case opNum + 0x69:
		r[in.a] = uint64(bits.OnesCount32(uint32(r[in.b])))
	case opNum + 0x7b:
		r[in.a] = uint64(bits.OnesCount64(r[in.b]))
	case opNum + 0x8d:
		r[in.a] = u32f(float32(math.Ceil(float64(f32(r[in.b])))))
	case opNum + 0x8e:
		r[in.a] = u32f(float32(math.Floor(float64(f32(r[in.b])))))
	case opNum + 0x8f:
		r[in.a] = u32f(float32(math.Trunc(float64(f32(r[in.b])))))
	case opNum + 0x90:
		r[in.a] = u32f(float32(math.RoundToEven(float64(f32(r[in.b])))))
	case opNum + 0x9b:
		r[in.a] = u64f(round64(math.Ceil, f64(r[in.b])))
	case opNum + 0x9c:
		r[in.a] = u64f(round64(math.Floor, f64(r[in.b])))
	case opNum + 0x9d:
		r[in.a] = u64f(round64(math.Trunc, f64(r[in.b])))
	case opNum + 0x9e:
		r[in.a] = u64f(round64(math.RoundToEven, f64(r[in.b])))
	default:
		return TrapUnreachable
	}
	return noTrap
}
