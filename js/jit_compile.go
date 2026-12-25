//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"log"
	"math"
	"math/bits"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// A place says where the value of an entry of the operand stack is.
type place uint8

const (
	inStack  place = iota // in its slot of the frame's operand stack
	inLocal               // in register idx of the frame (a copy not made yet)
	isConst               // it is val
	isShared              // at the address at, of a constant
	inFloat               // a number, in floating-point register reg
	inInt                 // a number, the int32 in general register reg
	inBool                // a boolean, 0 or 1 in general register reg
	inMemory              // idx bytes from the address in general register reg
	inFrame               // idx bytes from the address in register reg, which is not one to allocate: this and new.target in the frame, for one
)

// An entry is what the compiler knows of a value on the operand stack.
type entry struct {
	how   place
	num   bool // it is a number
	whole wholeness
	reg   uint8
	idx   int32
	val   Value
	at    uintptr
}

// A wholeness says how it is known that a number has no fraction: that it is
// an integer, an infinity or NaN. Of what is no number it says nothing.
type wholeness uint8

const (
	perhapsWhole wholeness = iota
	// The code has made sure. Where it goes on after something that Go did
	// it has to again.
	checkedWhole
	// It is so by the instructions that the value comes from, whoever performs
	// them.
	alwaysWhole
	alwaysInt32 // and has 32 bits
)

// of is what remains of w if num says whether it is known that the value is
// a number: only then the check was made, and is made again.
func (w wholeness) of(num bool) wholeness {
	if w == checkedWhole && !num {
		return perhapsWhole
	}
	return w
}

// inSlot is what is known of e once it is in its place in memory.
func (c *jitCompiler) inSlot(e entry) entry {
	num := c.isNumber(e)
	return entry{num: num, whole: c.wholeness(e).of(num)}
}

// wholeness returns what is known of e.
func (c *jitCompiler) wholeness(e entry) wholeness {
	switch e.how {
	case isConst:
		if !e.num {
			return perhapsWhole
		}
		switch n := e.val.num(); {
		case n == float64(int32(n)):
			return alwaysInt32
		case n == math.Trunc(n):
			return alwaysWhole
		}
		return perhapsWhole
	case inInt:
		return max(e.whole, checkedWhole)
	case inLocal:
		return max(e.whole, c.locals[e.idx].whole)
	}
	return e.whole
}

const noReg = -1

// A local is what the compiler knows of a register of the frame. Its value
// is always in memory too.
type local struct {
	num   bool // it is a number
	set   bool // it is initialized
	whole wholeness
	freg  int8 // the floating-point register that also has it, or noReg
}

// jitCompiler compiles a function to machine code, in one pass over its
// instructions.
type jitCompiler struct {
	saved      *savedOperands // snapshots used by out-of-line blocks
	emitLocals []local        // scratch for the block being emitted
	backStack  []entry        // operands saved across nested attempts to inline
	backLocals []local        // their local registers
	a          *masm.Asm
	jitFunc
	pinF uint32 // the registers that the instruction uses
	pinP uint32

	// resumes says that stepOp may perform the instruction before this one.
	resumes bool
	as      *instr       // what is performed in place of the instruction (value.as)
	done    bool         // all instructions are compiled, except for what is in later
	later   []*lateBatch // code out of the way
	nlater  int
	interp  masm.Label
	out     masm.Label // leaves with the jitExit in T0
	ret     masm.Label

	sites []*inlineSite
	size  int  // the instructions of the functions compiled in place
	fails bool // the function being compiled in place can't be

	lives []uint64 // the variables whose values are used, by instruction (live)

	written uint32   // the floating-point registers that the instruction changes
	not     notLoops // what loops turned out not to keep
	round   int      // how often the function was compiled again for that
	again   bool     // that was news: this code is not right

	marks []perfMark // for profiles (jit_perf.go)
}

// A jitFunc is the state of a function that is being compiled: of the one
// that the code is for, or of one compiled in place of its call.
type jitFunc struct {
	late *jitFunc // the parts shared by its out-of-line code

	fc     *funcCode
	seen   []uint8
	calls  map[int]*inlineTarget
	leader []bool // something jumps here
	depth  []int32
	labels []masm.Label // of the leaders
	entry  []masm.Label // where the code is entered from outside, or -1

	stack  []entry
	locals []local
	pc     int

	// flow has what is known where code paths meet (jit_flow.go), and jumps
	// are those of the instruction so far.
	flow  []*flow // only leaders have flow data
	jumps []jump

	inl          *inlined // it is compiled in place
	at           int32    // where the variables and operands are in the frame
	place        int32    // the optPlace of what is compiled, or 0
	framePC      int32    // where the frame's own function is then
	heldF, heldP uint32   // registers that are not its to change
}

// jitCompile compiles fr's function, or has that done meanwhile (jitAside).
// It reports whether there is new code already.
func (r *Runtime) jitCompile(fr *frame) bool {
	fc := fr.code
	if r.jit.off || Trace != nil || len(fc.code) > jitMaxCode || !initJITStubs() {
		return false
	}
	if n := fc.jitTries.Load(); n < 0 || n > jitRetries+fc.unsureLoops() {
		fr.inst.news = false
		return false
	}
	if !fc.jitBusy.CompareAndSwap(false, true) {
		return false
	}
	fr.inst.news = false
	fc.jitTries.Add(1)
	j := jitJob{fc, fr.inst.seenIn(r.realm, fc), fr.inst.inlineTargets(r.realm, []*funcCode{fc})}
	if jitAside {
		compileAside(j)
		return false
	}
	return j.compile(false)
}

// seenIn returns a copy of ci.seen that says which global variables are
// properties of the global object.
func (ci *codeInst) seenIn(re *realm, fc *funcCode) []uint8 {
	seen := slices.Clone(ci.seen)
	for pc := range fc.code {
		if in := &fc.code[pc]; in.op == OpGetGlobal || in.op == OpGetGlobalTypeof {
			if s := &re.globalSites[Atom(in.a)%Atom(len(re.globalSites))]; s.key == Atom(in.a) && s.shape != nil {
				if seen == nil {
					seen = make([]uint8, len(fc.code))
				}
				seen[pc] = seenObject
			}
		}
	}
	return seen
}

// A jitJob is a function to compile, with what instances of it have seen
// (codeInst.seen, codeInst.targets).
type jitJob struct {
	fc    *funcCode
	seen  []uint8
	calls map[int]*inlineTarget
}

// jitReplaced counts when code took the place of older code of the function,
// for frames that are in that.
var jitReplaced atomic.Uint32

// jitJobs are those for the goroutine, which runs while there are any.
var jitJobs struct {
	sync.Mutex
	list    []jitJob
	running bool
}

func compileAside(j jitJob) {
	q := &jitJobs
	q.Lock()
	defer q.Unlock()
	q.list = append(q.list, j)
	if q.running {
		return
	}
	q.running = true
	go func() {
		for {
			q.Lock()
			if len(q.list) == 0 {
				q.list, q.running = nil, false
				q.Unlock()
				return
			}
			j := q.list[0]
			q.list[0] = jitJob{}
			q.list = q.list[1:]
			q.Unlock()
			j.compile(true)
		}
	}()
}

// jitAsms are assemblers with the buffers of earlier code.
var jitAsms = sync.Pool{New: func() any { return &masm.Asm{} }}

// Background compilers have no page task to catch a panic. Retire the
// failed compilation before publishing its completion. Interpreted or
// previously installed code stays available to every realm.
func recoverCompilation(fc *funcCode, job *optJob) {
	if err := recover(); err != nil {
		if job == nil {
			fc.jitTries.Store(-1)
		} else {
			job.code = nil
			job.why = "background compilation failed"
		}
		log.Printf("scout: background compilation failed (%T)\n%s", err, debug.Stack())
	}
}

// compile reports whether there is new code for the function.
func (j jitJob) compile(background bool) bool {
	fc := j.fc
	defer fc.jitBusy.Store(false)
	if background {
		defer recoverCompilation(fc, nil)
	}
	a := jitAsms.Get().(*masm.Asm)
	defer jitAsms.Put(a)
	var c *jitCompiler
	for round, not := 0, (notLoops{}); ; round++ {
		c = &jitCompiler{a: a, jitFunc: jitFunc{fc: fc, seen: j.seen, calls: j.calls}, not: not, round: round}
		if round == loopRounds {
			c.not = nil // (nothing is expected of loops)
		}
		if !c.analyze() {
			fc.jitTries.Store(-1)
			return false
		}
		// Most nontrivial functions use roughly this much machine code
		// and branch metadata per bytecode instruction. Reuse capacity
		// from previous compilations and bound the initial reservation.
		if n := min(len(fc.code), 16384); n >= 128 {
			a.ResetFor(n*128, n*3, n*6)
		} else {
			a.Reset()
		}
		if c.compile(); !c.again {
			break
		}
	}
	code, err := c.a.Finish()
	if err != nil {
		fc.jitTries.Store(-1)
		return false
	}
	base, mem := codemem.Alloc(code)
	if base == 0 {
		return false
	}
	if jitPerf != "" {
		writePerf(base, len(code), perfName(fc), c.marks)
	}
	jc := &jitCode{base: base, size: len(code), mem: mem, entry: make([]int32, len(fc.code)), older: fc.jit.Load(), sites: c.sites}
	for pc, l := range c.entry {
		jc.entry[pc] = -1
		if l >= 0 {
			jc.entry[pc] = int32(c.a.Offset(l))
		}
		if f := c.flow[pc]; f != nil && len(f.guess) > 0 {
			jc.guessed = append(jc.guessed, int32(pc))
		}
	}
	codemem.FreeWith(fc, jc.mem)
	fc.jit.Store(jc)
	if !fc.isGen && !fc.isAsync {
		at := base + uintptr(jc.entry[0])
		// (unless it is optimized, or calls are to go through Go for now)
		fc.jitAt.CompareAndSwap(fc.jitBase.Swap(at), at)
	}
	if jc.older != nil {
		jitReplaced.Add(1)
	}
	return true
}

// jumps returns whether an instruction jumps to in.a and in.b, and whether
// the next one follows it.
func jumps(in *instr) (a, b, next bool) {
	switch in.op {
	case OpJmp:
		return true, false, false
	case OpGosub: // (a finally block comes back by OpRet)
		return true, false, true
	case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep, OpJmpNullish, OpTry, OpResume, OpFieldInit:
		return true, false, true
	case OpWithGet, OpWithGetRef, OpWithResolve, OpWithPut, OpWithDelete, OpForInNext, OpIterNext, OpListNext, OpUnpack, OpUnpackable, OpIterResult, OpAsyncIterClose, OpYieldStar:
		return false, true, true
	case OpYieldStarResult:
		return true, true, true
	case OpReturn, OpReturnUndef, OpDerivedReturn, OpThrow, OpThrowError, OpThrowConst, OpRet:
		return false, false, false
	}
	return false, false, true
}

// stackEffect returns how many values in takes and leaves when the next
// instruction follows, and the height it leaves for in.a and in.b.
func stackEffect(in *instr, sp int32) (pop, next, a, b int32) {
	n := in.a
	switch in.op {
	case OpDefPrivate:
		if n == 1 {
			return 2, sp - 1, 0, 0
		}
		return 3, sp - 2, 0, 0
	case OpCopyDataProps:
		return n + 2, sp - n - 1, 0, 0
	case OpArray:
		return n, sp - n + 1, 0, 0
	case OpObjectLit:
		return n, sp - n + 1, 0, 0
	case OpBuiltin:
		return in.b, sp - in.b + 1, 0, 0
	case OpClass:
		if in.b&1 != 0 {
			return 1, sp + 1, 0, 0
		}
		return 0, sp + 2, 0, 0
	case OpCall, OpSuperCall, OpEval:
		return n + 2, sp - n - 1, 0, 0
	case OpCallSpread:
		return n + 3, sp - n - 2, 0, 0
	case OpNew:
		return n + 1, sp - n, 0, 0
	case OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep:
		return 1, sp - 1, sp, 0
	case OpJmpNullish:
		return in.b + 1, sp, sp - in.b - 1, 0
	case OpFieldInit:
		return 2, sp, sp - 2, 0
	case OpTry:
		return 0, sp, sp + 1, 0
	case OpWithGet, OpWithDelete:
		return 1, sp - 1, 0, sp
	case OpWithGetRef:
		return 1, sp - 1, 0, sp + 1
	case OpWithResolve:
		return 1, sp - 1, 0, sp + in.c
	case OpWithPut:
		return 2, sp - 1, 0, sp - 2
	case OpForInNext, OpIterNext:
		return 0, sp + 1, 0, sp
	case OpListNext:
		return 0, sp + 2, 0, sp
	case OpUnpack:
		return 1, sp - 1 + n + in.c, 0, sp
	case OpUnpackable:
		return n, sp, 0, sp - n + 1
	case OpIterResult:
		return 1, sp, 0, sp - 1
	case OpAsyncIterClose:
		return 0, sp + 1, 0, sp
	case OpDispose:
		return in.b, sp - in.b, 0, 0
	case OpDisposeAsync:
		return in.b, sp - in.b + 1, 0, 0
	}
	e := opStack[in.op]
	h := sp - int32(e[0]) + int32(e[1])
	return int32(e[0]), h, h, h
}

// analyze finds the leaders and the height of the operand stack at every
// instruction. It reports whether the function can be compiled.
func (c *jitCompiler) analyze() bool {
	c.flow = make([]*flow, len(c.fc.code))
	return c.analyzeStack()
}

// The optimizing compiler needs the stack depths and leaders too, but
// computes its own flow information.
func (c *jitCompiler) analyzeStack() bool {
	code := c.fc.code
	n := len(code)
	c.leader = make([]bool, n)
	c.depth = make([]int32, n)
	for i := range c.depth {
		c.depth[i] = -1
	}
	ok := true
	todo := []int32{0}
	var from int32
	var own bool
	reach := func(pc, sp int32, jump bool) {
		if int(pc) >= n || sp < 0 || int(sp) > int(c.fc.maxStack) || c.depth[pc] >= 0 && c.depth[pc] != sp {
			ok = false
			return
		}
		if jump {
			c.leader[pc] = true
		}
		if jump && c.flow != nil {
			f := c.flow[pc]
			if f == nil {
				f = new(flow)
				c.flow[pc] = f
			}
			f.wild = f.wild || !own
			if pc <= from {
				f.end = max(f.end, from)
			}
		}
		if c.depth[pc] < 0 {
			c.depth[pc] = sp
			todo = append(todo, pc)
		}
	}
	c.depth[0], c.leader[0] = 0, true
	if c.flow != nil {
		c.flow[0] = &flow{wild: true}
	}
	for len(todo) > 0 && ok {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		in := &code[pc]
		from, own = pc, ownJumps(in.op)
		a, b, next := jumps(in)
		pop, sn, sa, sb := stackEffect(in, c.depth[pc])
		if c.depth[pc] < pop {
			return false
		}
		if a {
			reach(in.a, sa, true)
		}
		if b {
			reach(in.b, sb, true)
		}
		if next {
			reach(pc+1, sn, in.op == OpGosub)
		}
		switch in.op {
		case OpIterNext:
			if in.c != 0 { // (see iterPair)
				reach(pc+3, sn-1+code[pc+2].a+code[pc+2].c, true)
			}
		case OpJmpFalseKeep, OpJmpTrueKeep:
			if to, keep := c.thread(in.a, in.op == OpJmpTrueKeep); !keep {
				reach(to, sa-1, true)
			}
		}
	}
	return ok
}

// thread follows a jump to pc with a value on the stack that is true or not
// (truth), to where the code goes on for that value. keep says that the
// value is on the stack there.
func (c *jitCompiler) thread(pc int32, truth bool) (to int32, keep bool) {
	for range 16 {
		switch in := &c.fc.code[pc]; in.op {
		case OpJmpFalse, OpJmpTrue:
			if truth == (in.op == OpJmpTrue) {
				return in.a, false
			}
			return pc + 1, false
		case OpJmpFalseKeep, OpJmpTrueKeep:
			if truth != (in.op == OpJmpTrueKeep) {
				return pc + 1, false
			}
			pc = in.a
		default:
			return pc, true
		}
	}
	return pc, true
}

const (
	jT0, jT1, jT2, jT3 = masm.T0, masm.T1, masm.T2, masm.T3
	jF0, jF1           = masm.F0, masm.F1
	jState             = masm.State
	jFrame             = masm.Frame
	jBase              = masm.Base
	jCaches            = masm.Caches
)

// home is the register that localOff and slotOff are relative to.
func (c *jitCompiler) home() masm.R {
	if c.inl != nil {
		return jState
	}
	return jBase
}

func (c *jitCompiler) localOff(i int32) int32 {
	if c.inl != nil {
		return offJitInline + (c.inl.at+i)*valSize
	}
	return (c.at + i) * valSize
}

func (c *jitCompiler) slotOff(i int) int32 { return c.localOff(int32(int(c.fc.nlocals) + i)) }

// localAt returns where local i is.
func (c *jitCompiler) localAt(i int32) (masm.R, int32) {
	if c.inl != nil {
		if p := c.inl.params[i]; p.how == inFrame {
			return masm.R(p.reg), p.idx
		}
	}
	return c.home(), c.localOff(i)
}

func (c *jitCompiler) compile() {
	a, code := c.a, c.fc.code
	n := len(code)
	c.labels = make([]masm.Label, n)
	c.entry = make([]masm.Label, n)
	c.locals = make([]local, c.fc.nlocals)
	c.interp, c.out, c.ret = a.NewLabel(), a.NewLabel(), a.NewLabel()
	for pc := range code {
		c.entry[pc], c.labels[pc] = -1, -1
		if c.leader[pc] {
			c.labels[pc], c.entry[pc] = a.NewLabel(), a.NewLabel()
		}
	}
	flows := false // the code before goes on here
	for c.pc = 0; c.pc < n; {
		pc := c.pc
		if c.depth[pc] < 0 {
			flows = false
			c.pc++
			continue
		}
		if c.leader[pc] {
			c.meet(pc, flows)
		} else if c.resumes {
			c.resume(pc)
		}
		// A long argument list would save and restore all earlier
		// arguments on each call or exit. Commit them to their slots
		// in batches. Forget their types too, so resuming doesn't have
		// to recheck them all. Keep the working end in registers.
		if n := len(c.stack); n >= 32 && n%16 == 0 {
			older := c.stack[:n-16]
			c.flushEntries(older, false)
			clear(older)
		}
		c.resumes, c.pinF, c.pinP = false, 0, 0
		c.mark(pc, false)
		c.pc++
		flows = c.instrAt(pc)
		if flows && c.pc < n && c.depth[c.pc] != int32(len(c.stack)) {
			panic("js: the compiler lost track of the operand stack at " + code[pc].op.String())
		}
	}
	c.done = true
	c.emitLater()
	a.Bind(c.interp)
	a.St32Imm(jState, offJitReason, exitInterp)
	a.Leave(offJitLR)
	a.Bind(c.out)
	a.St64(jState, offJitExit, jT0)
	a.St32Imm(jState, offJitReason, exitOp)
	a.Leave(offJitLR)
	c.genReturn()
}

// lateBlock records where to emit a block without wrapping each instruction's
// emitter in a second closure.
type lateBlock struct {
	fn     *jitFunc
	pc     int
	locals []local
	emit   func()
	// When emit is nil, the block is a write barrier for a pointer
	// or for a range of operand slots. Neither reads local registers.
	barrier lateBarrier
}

type lateBarrier struct {
	slow, resume masm.Label
	off          int32
	base         masm.R
	value        bool
	flush        bool
	before       uint8 // number of slot ranges preceding this block in the batch
}

type slotStore struct {
	first int
	stack []entry
}

// Some functions have thousands of slow paths. Grow the queue a batch
// at a time so that adding a block never copies the preceding ones.
const blocksPerBatch = 127

// Only slot barriers need an operand range. Keep their ranges separately
// so the much more common pointer stores need no space for a slice.
type lateBatch struct {
	blocks [blocksPerBatch]lateBlock
	slots  []slotStore
}

var lateBatches = sync.Pool{New: func() any { return new(lateBatch) }}

func (c *jitCompiler) lateBlock(i int) *lateBlock {
	return &c.later[i/blocksPerBatch].blocks[i%blocksPerBatch]
}

// trimLater discards blocks after a failed inline attempt or after
// emission. Keep the prefix including any incomplete final batch.
func (c *jitCompiler) trimLater(n int) {
	for c.nlater > n {
		last := len(c.later) - 1
		p := c.later[last]
		start := last * blocksPerBatch
		keep := max(n-start, 0)
		discard := p.blocks[keep : c.nlater-start]
		// The first discarded block records exactly how many operand
		// ranges belong to the retained prefix, even if it isn't a flush.
		ranges := discard[0].barrier.before
		clear(p.slots[ranges:])
		p.slots = p.slots[:ranges]
		clear(discard)
		c.nlater = start + keep
		if keep == 0 {
			c.later[last] = nil
			c.later = c.later[:last]
			lateBatches.Put(p)
		}
	}
}

// A snapshot lives through emitLater, including blocks added while
// emitting another one. Pack short snapshots together and recycle
// their storage once the last block has finished.
const operandsPerBuffer = 127 // a page with the link and count

type savedOperands struct {
	next  *savedOperands
	used  int
	slots [operandsPerBuffer]entry
}

var operandBuffers = sync.Pool{New: func() any { return new(savedOperands) }}

func (c *jitCompiler) reserveOperands(n int) []entry {
	if n == 0 {
		return nil
	}
	if n > operandsPerBuffer {
		return make([]entry, n)
	}
	p := c.saved
	if p == nil || len(p.slots)-p.used < n {
		p = operandBuffers.Get().(*savedOperands)
		p.next, c.saved = c.saved, p
	}
	p.used += n
	return p.slots[p.used-n : p.used : p.used]
}

func (c *jitCompiler) saveOperands(st []entry) []entry {
	dst := c.reserveOperands(len(st))
	copy(dst, st)
	return dst
}

// emitLater emits the code of outOfLine. A block can add further blocks
// at the end of the queue.
func (c *jitCompiler) emitLater() {
	now := c.jitFunc
	for i := 0; i < c.nlater; i++ {
		b := *c.lateBlock(i)
		c.jitFunc = *b.fn
		c.pc = b.pc
		c.mark(max(b.pc-1, 0), true)
		if b.emit == nil {
			p := b.barrier
			c.a.Bind(p.slow)
			if !p.flush {
				c.shadePointer(p.base, p.off, p.value)
			} else {
				st := c.later[i/blocksPerBatch].slots[p.before]
				c.storeSlots(st.first, st.stack, barrierOn)
			}
			c.a.Jmp(p.resume)
			continue
		}
		c.emitLocals = append(c.emitLocals[:0], b.locals...)
		c.locals = c.emitLocals
		b.emit()
	}
	c.jitFunc = now
	c.trimLater(0)
	for p := c.saved; p != nil; p = c.saved {
		c.saved, p.next = p.next, nil
		clear(p.slots[:p.used]) // entries may refer to constants
		p.used = 0
		operandBuffers.Put(p)
	}
}

// outOfLine has f emit code later, behind the function's, with what the
// compiler knows of the function and its locals now.
func (c *jitCompiler) outOfLine(f func()) {
	c.queueLate(lateBlock{emit: f}, nil)
}

func (c *jitCompiler) queueLate(b lateBlock, st *slotStore) {
	// All blocks of a function share its code, labels and flow data.
	// Only the position and local registers vary by instruction. Stack
	// entries are saved as needed by the instruction itself.
	if c.late == nil {
		c.late = new(jitFunc)
		*c.late = c.jitFunc
		c.late.stack, c.late.locals, c.late.jumps = nil, nil, nil
	}
	// Adjacent instructions usually have the same locals. Save one
	// immutable copy and restore into scratch when each block runs.
	b.fn, b.pc = c.late, c.pc
	if b.emit != nil {
		if !slices.Equal(c.late.locals, c.locals) {
			c.late.locals = slices.Clone(c.locals)
		}
		b.locals = c.late.locals
	}
	if c.nlater%blocksPerBatch == 0 {
		if c.later == nil {
			c.later = make([]*lateBatch, 0, 4)
		}
		c.later = append(c.later, lateBatches.Get().(*lateBatch))
	}
	batch := c.later[c.nlater/blocksPerBatch]
	b.barrier.before = uint8(len(batch.slots))
	if st != nil {
		b.barrier.flush = true
		batch.slots = append(batch.slots, *st)
	}
	batch.blocks[c.nlater%blocksPerBatch] = b
	c.nlater++
}

// resume makes an entry at pc for after stepOp has performed the
// instruction before: all values are in memory. It checks what the code
// from pc on expects of them, and loads the registers.
func (c *jitCompiler) resume(pc int) {
	a := c.a
	here := a.NewLabel()
	a.Bind(here)
	if c.entry[pc] < 0 {
		c.entry[pc] = a.NewLabel()
	}
	from := c.entry[pc]
	// Constants and local aliases need no loads. Keep just the part
	// of the stack with a register to restore or a type to check.
	needed := func(e entry) bool {
		switch e.how {
		case isConst, inLocal:
			return false
		case inStack, inFrame, isShared:
			return e.num
		default:
			return true
		}
	}
	start, end := 0, len(c.stack)
	for start < end && !needed(c.stack[start]) {
		start++
	}
	for end > start && !needed(c.stack[end-1]) {
		end--
	}
	stack := c.saveOperands(c.stack[start:end])
	c.outOfLine(func() {
		a.Bind(from)
		for i, l := range c.locals {
			off := c.localOff(int32(i))
			if l.num {
				c.kindAt(masm.NE, jBase, off, KindNumber, c.interp)
			}
			if l.freg >= 0 {
				a.LdNum(masm.F(l.freg), jBase, off+offN)
			}
			if l.num && l.whole == checkedWhole {
				c.checkWhole(jBase, off)
			}
		}
		for i, e := range stack {
			off := c.slotOff(start + i)
			if e.num && e.how != isConst && e.how != inLocal {
				c.kindAt(masm.NE, jBase, off, KindNumber, c.interp)
				if e.whole == checkedWhole && e.how != inInt {
					c.checkWhole(jBase, off)
				}
			}
			switch e.how {
			case inFloat:
				a.LdNum(masm.F(e.reg), jBase, off+offN)
			case inInt:
				// (it may be another number than an int32: the NaN of
				// charCodeAt, which TruncF makes 0 on ARM64, or -0, which
				// equals 0 but for its bits)
				r := masm.R(e.reg)
				a.LdNum(jF0, jBase, off+offN)
				a.TruncF(r, jF0, c.interp)
				a.Mov32(r, r)
				a.CvtF32(jF1, r)
				a.MovRF(jT0, jF0)
				a.MovRF(jT1, jF1)
				a.Br64(masm.NE, jT0, jT1, c.interp)
			case inBool:
				r := masm.R(e.reg)
				c.kindAt(masm.NE, jBase, off, KindBool, c.interp)
				a.Ld64(r, jBase, off+offN)
				a.Shift32Imm(masm.Shr, r, r, 4)
			case inMemory:
				a.AddImm(masm.R(e.reg), jBase, off-e.idx)
			}
		}
		a.Jmp(here)
	})
}

// checkWhole has the code go on only if the number at b+off is an integer.
func (c *jitCompiler) checkWhole(b masm.R, off int32) {
	a := c.a
	a.LdNum(jF0, b, off+offN)
	a.TruncF(jT0, jF0, c.interp)
	a.CvtF(jF1, jT0)
	a.BrF(masm.FNE, jF1, jF0, c.interp)
}

// ---------------------------------------------------------------------------
// registers

func (c *jitCompiler) allocF() masm.F {
	used := c.pinF | c.heldF
	for _, e := range c.stack {
		if e.how == inFloat {
			used |= 1 << e.reg
		}
	}
	cached := uint32(0)
	for _, l := range c.locals {
		if l.freg >= 0 {
			cached |= 1 << l.freg
		}
	}
	pick := noReg
	for i := range masm.NumF {
		f := uint32(1) << masm.FP(i)
		if used&f != 0 {
			continue
		}
		if cached&f == 0 {
			pick = int(masm.FP(i))
			break
		}
		if pick < 0 {
			pick = int(masm.FP(i))
		}
	}
	if pick < 0 { // all are on the stack: free the one that is deepest
		for i := range c.stack {
			if e := &c.stack[i]; e.how == inFloat && (c.pinF|c.heldF)&(1<<e.reg) == 0 {
				pick = int(e.reg)
				break
			}
		}
		for i := range c.stack {
			if e := &c.stack[i]; e.how == inFloat && int(e.reg) == pick {
				c.spill(i)
			}
		}
	}
	for i := range c.locals {
		if int(c.locals[i].freg) == pick {
			c.locals[i].freg = noReg
		}
	}
	c.pinF |= 1 << pick
	c.written |= 1 << pick
	return masm.F(pick)
}

// reserve makes sure that p general and f floating-point registers can be
// allocated without spilling anything: what a slowPath has would get lost.
func (c *jitCompiler) reserve(p, f int) {
	for {
		usedP, usedF, np, nf := c.heldP, c.heldF, bits.OnesCount32(c.heldP), bits.OnesCount32(c.heldF)
		for i := range c.stack {
			if e := &c.stack[i]; e.how == inFloat {
				if usedF&(1<<e.reg) == 0 {
					nf++
				}
				usedF |= 1 << e.reg
			} else if e.usesP() {
				if usedP&(1<<e.reg) == 0 {
					np++
				}
				usedP |= 1 << e.reg
			}
		}
		full := func(e *entry) bool { return false }
		switch {
		case np+p > masm.NumP:
			full = (*entry).usesP
		case nf+f > masm.NumF:
			full = func(e *entry) bool { return e.how == inFloat }
		default:
			return
		}
		for i := range c.stack {
			if full(&c.stack[i]) {
				c.spill(i)
				break
			}
		}
	}
}

func (e *entry) usesP() bool { return e.how == inInt || e.how == inBool || e.how == inMemory }

func (c *jitCompiler) allocP() masm.R {
	used := c.pinP | c.heldP
	for i := range c.stack {
		if e := &c.stack[i]; e.usesP() {
			used |= 1 << e.reg
		}
	}
	pick := noReg
	for i := range masm.NumP {
		if used&(1<<masm.P(i)) == 0 {
			pick = int(masm.P(i))
			break
		}
	}
	if pick < 0 {
		for i := range c.stack {
			if e := &c.stack[i]; e.usesP() && (c.pinP|c.heldP)&(1<<e.reg) == 0 {
				pick = int(e.reg)
				break
			}
		}
		if pick < 0 {
			panic("js: the compiler is out of registers")
		}
		for i := range c.stack {
			if e := &c.stack[i]; e.usesP() && int(e.reg) == pick {
				c.spill(i)
			}
		}
	}
	c.pinP |= 1 << pick
	return masm.R(pick)
}

// ---------------------------------------------------------------------------
// the operand stack

func (c *jitCompiler) push(e entry) { c.stack = append(c.stack, e) }

// pop takes the top entry. Its register stays the instruction's.
func (c *jitCompiler) pop() entry {
	n := len(c.stack) - 1
	e := c.stack[n]
	c.stack = c.stack[:n]
	if e.how == inStack {
		// (from here on it is a value in memory, wherever)
		e.idx = c.slotOff(n)
	}
	c.pin(e)
	return e
}

func (c *jitCompiler) pin(e entry) {
	if e.how == inFloat {
		c.pinF |= 1 << e.reg
	} else if e.usesP() {
		c.pinP |= 1 << e.reg
	}
}

func (c *jitCompiler) pushF(f masm.F) { c.push(entry{how: inFloat, num: true, reg: uint8(f)}) }
func (c *jitCompiler) pushConst(v Value) {
	c.push(entry{how: isConst, num: v.IsNumber(), val: v})
}

// spill stores entry i to its slot.
func (c *jitCompiler) spill(i int) {
	if e := &c.stack[i]; e.how != inStack {
		c.store(c.home(), c.slotOff(i), *e, false)
		*e = c.inSlot(*e)
	}
}

// settle stores the entries that are elsewhere in memory, which is about to
// change, except for the top n.
func (c *jitCompiler) settle(n int) {
	for i := range c.stack[:len(c.stack)-n] {
		if c.stack[i].how == inMemory {
			c.spill(i)
		}
	}
}

// flush stores all entries to their slots.
func (c *jitCompiler) flush() {
	c.flushEntries(c.stack, false)
	for i := range c.stack {
		c.stack[i] = c.inSlot(c.stack[i])
	}
}

// flushEntries emits the code that stores the entries of a stack. It uses
// T0, T1 and F0 (and T2 and T3). A saved stack stays unchanged until
// the code for the write barrier is emitted.
func (c *jitCompiler) flushEntries(st []entry, saved bool) {
	first, dirty := pendingSlots(st)
	c.flushSlots(first, dirty, saved)
}

// pendingSlots returns the range containing all operands that aren't
// already stored in their own slot. Slot numbers stay relative to the
// full stack even if no entries need storing.
func pendingSlots(st []entry) (first int, dirty []entry) {
	for first < len(st) && st[first].how == inStack {
		first++
	}
	end := len(st)
	for end > first && st[end-1].how == inStack {
		end--
	}
	return first, st[first:end]
}

func (c *jitCompiler) flushSlots(start int, st []entry, saved bool) {
	if len(st) == 0 {
		return
	}
	a := c.a
	if c.inl == nil && !saved {
		st = c.saveOperands(st)
	}
	if c.inl != nil {
		c.storeSlots(start, st, barrierOff) // (see storePointer)
		return
	}
	slow, done := a.NewLabel(), a.NewLabel()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
	c.storeSlots(start, st, barrierOff)
	a.Bind(done)
	c.queueLate(lateBlock{barrier: lateBarrier{slow: slow, resume: done}}, &slotStore{start, st})
}

func (c *jitCompiler) storeSlots(start int, st []entry, b barrierMode) {
	for i, e := range st {
		if e.how != inStack {
			c.storeMode(c.home(), c.slotOff(start+i), e, false, b)
		}
	}
}

// ---------------------------------------------------------------------------
// loads and stores

type barrierMode uint8

const (
	barrierCheck barrierMode = iota
	barrierOff               // the collector is known not to mark
	barrierOn                // it is known to
)

// address returns where e is in memory, if it is.
func (c *jitCompiler) address(e entry, scratch masm.R) (masm.R, int32) {
	switch e.how {
	case inStack:
		return c.home(), e.idx
	case inLocal:
		return c.localAt(e.idx)
	case inMemory, inFrame:
		return masm.R(e.reg), e.idx
	case isShared:
		c.a.MovImm(scratch, uint64(e.at))
		return scratch, 0
	}
	panic("js: the value is not in memory")
}

func (e *entry) inMem() bool {
	return e.how == inStack || e.how == inLocal || e.how == inMemory || e.how == isShared || e.how == inFrame
}

// kindAt branches to l if the value at b+o is of the kind, or if it is not
// with NE for cc. (For KindBool it needs T1.)
func (c *jitCompiler) kindAt(cc masm.Cond, b masm.R, o int32, kind Kind, l masm.Label) {
	a := c.a
	switch kind {
	case KindNumber:
		cc = map[masm.Cond]masm.Cond{masm.EQ: masm.HS, masm.NE: masm.LO}[cc]
		a.BrMem64Imm(cc, b, o+offN, numberBias, l)
	case KindBool:
		a.Ld64(jT1, b, o+offN)
		if cc == masm.EQ {
			a.Br64Imm(masm.EQ, jT1, int32(KindBool), l)
			a.Br64Imm(masm.EQ, jT1, int32(kindTrue), l)
			return
		}
		is := a.NewLabel()
		a.Br64Imm(masm.EQ, jT1, int32(KindBool), is)
		a.Br64Imm(masm.NE, jT1, int32(kindTrue), l)
		a.Bind(is)
	default:
		a.BrMem64Imm(cc, b, o+offN, int32(kind), l)
	}
}

// boolBits makes d the n of the boolean in s.
func (c *jitCompiler) boolBits(d, s masm.R) {
	c.a.Shift32Imm(masm.Shl, d, s, uint8(bits.TrailingZeros64(kindTrue-uint64(KindBool))))
	c.a.AddImm(d, d, int32(KindBool))
}

// store stores e at base+off, where there is a number already if num.
func (c *jitCompiler) store(base masm.R, off int32, e entry, num bool) {
	c.storeMode(base, off, e, num, barrierCheck)
}

func (c *jitCompiler) storeMode(base masm.R, off int32, e entry, num bool, b barrierMode) {
	a := c.a
	switch {
	case e.how == isConst:
		if n := e.val.n; int64(n) == int64(int32(n)) {
			a.St64Imm(base, off+offN, int32(n))
		} else {
			a.MovImm(jT1, n)
			a.St64(base, off+offN, jT1)
		}
	case e.how == inFloat:
		a.StNum(base, off+offN, masm.F(e.reg))
	case e.how == inInt:
		a.CvtF32(jF0, masm.R(e.reg))
		a.StNum(base, off+offN, jF0)
	case e.how == inBool:
		c.boolBits(jT1, masm.R(e.reg))
		a.St64(base, off+offN, jT1)
	case e.num:
		b, o := c.address(e, jT0)
		a.Ld64(jT1, b, o+offN)
		a.St64(base, off+offN, jT1)
	default:
		sb, so := c.address(e, jT0)
		a.Ld64(jT1, sb, so+offN)
		a.Ld64(jT0, sb, so+offP)
		a.St64(base, off+offN, jT1)
		c.storePointer(base, off+offP, true, b)
		return
	}
	if !num {
		c.storePointer(base, off+offP, false, b)
	}
}

// storeObject stores the object in T0 as a value at base+off.
func (c *jitCompiler) storeObject(base masm.R, off int32) { c.storeKind(base, off, KindObject) }

// storeKind stores the string or whatever in T0 as a value at base+off.
func (c *jitCompiler) storeKind(base masm.R, off int32, kind Kind) {
	c.a.St64Imm(base, off+offN, int32(kind))
	c.storePointer(base, off+offP, true, barrierCheck)
}

// pushObject pushes the object in T0.
func (c *jitCompiler) pushObject() {
	c.storeObject(c.home(), c.slotOff(len(c.stack)))
	c.push(entry{})
}

func (c *jitCompiler) shadePointer(base masm.R, off int32, value bool) {
	a := c.a
	a.AddImm(jT3, base, off)
	if value {
		a.Mov(jT2, jT0)
	} else {
		a.MovImm(jT2, 0)
	}
	a.CallAbs(jitStubs.shadeF)
}

// storePointer stores the pointer in T0, or nil, at base+off.
func (c *jitCompiler) storePointer(base masm.R, off int32, value bool, b barrierMode) {
	a := c.a
	if c.inl != nil && base == jState {
		b = barrierOff // jitState.inline is nothing the collector knows
	}
	switch b {
	case barrierCheck:
		slow, do := a.NewLabel(), a.NewLabel()
		a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
		a.Bind(do)
		c.queueLate(lateBlock{barrier: lateBarrier{slow: slow, resume: do, base: base, off: off, value: value}}, nil)
	case barrierOn:
		c.shadePointer(base, off, value)
	}
	if value {
		a.St64(base, off, jT0)
	} else {
		a.St64Imm(base, off, 0)
	}
}

// float returns a register that has the number e. If e may be something
// else it checks that, for slow.
func (c *jitCompiler) float(e entry, slow *slowPath) masm.F {
	a := c.a
	switch e.how {
	case inFloat:
		return masm.F(e.reg)
	case inInt:
		f := c.allocF()
		a.CvtF32(f, masm.R(e.reg))
		return f
	case isConst:
		if e.num {
			f := c.allocF()
			a.MovFImm(f, e.val.num())
			return f
		}
	case inBool:
	default:
		if e.how == inLocal {
			if f := c.locals[e.idx].freg; f >= 0 {
				c.pinF |= 1 << f
				return masm.F(f)
			}
		}
		if !c.isNumber(e) && slow.converts && e.how != isShared {
			return c.toNumber(e, slow)
		}
		b, o := c.address(e, jT0)
		if !c.isNumber(e) {
			c.kindAt(masm.NE, b, o, KindNumber, slow.label())
		}
		f := c.allocF()
		a.LdNum(f, b, o+offN)
		if e.how == inLocal && (slow == nil || !slow.generic) {
			c.locals[e.idx].num = true
			c.locals[e.idx].freg = int8(f)
		}
		return f
	}
	// not a number
	a.Jmp(slow.label())
	return c.allocF()
}

// toNumber is float for an operand that was no number before: undefined, null
// and booleans become one.
func (c *jitCompiler) toNumber(e entry, slow *slowPath) masm.F {
	a := c.a
	f := c.allocF()
	b, o := c.address(e, jT0)
	other, done := a.NewLabel(), a.NewLabel()
	c.kindAt(masm.NE, b, o, KindNumber, other)
	a.LdNum(f, b, o+offN)
	a.Bind(done)
	slow.label()
	c.outOfLine(func() {
		one, nan := a.NewLabel(), a.NewLabel()
		a.Bind(other)
		a.BrMem64Imm(masm.EQ, b, o+offN, int32(KindUndefined), nan)
		a.BrMem64Imm(masm.EQ, b, o+offN, int32(kindTrue), one)
		a.BrMem64Imm(masm.HI, b, o+offN, int32(KindBool), slow.label())
		a.MovFImm(f, 0)
		a.Jmp(done)
		a.Bind(one)
		a.MovFImm(f, 1)
		a.Jmp(done)
		a.Bind(nan)
		a.MovFImm(f, math.NaN())
		a.Jmp(done)
	})
	return f
}

// isNumber says that e is known to be a number.
func (c *jitCompiler) isNumber(e entry) bool {
	return e.num || e.how == inLocal && c.locals[e.idx].num
}

// int32Of returns a register with the number e as an int32 (ToInt32), which
// may be scratch.
func (c *jitCompiler) int32Of(e entry, scratch masm.R, slow *slowPath) masm.R {
	switch {
	case e.how == inInt:
		return masm.R(e.reg)
	case e.how == isConst && e.num:
		c.a.MovImm(scratch, uint64(uint32(toInt32f(e.val.num()))))
		return scratch
	}
	a, whole := c.a, c.wholeness(e)
	f := c.float(e, slow)
	if whole == alwaysInt32 && c.isNumber(e) {
		a.Trunc32(scratch, f)
		return scratch
	}
	if !masm.CanRound {
		a.TruncF(scratch, f, slow.label())
		a.Mov32(scratch, scratch)
		return scratch
	}
	huge, done := a.NewLabel(), a.NewLabel()
	a.TruncF(scratch, f, huge)
	a.Bind(done)
	a.Mov32(scratch, scratch)
	c.outOfLine(func() {
		// what remains of the division by 2^32 is exact (and of what is no
		// finite number it is NaN, which NearF makes one that ends in zeros)
		a.Bind(huge)
		a.MovFImm(jF0, 1.0/(1<<32))
		a.MulF(jF0, jF0, f)
		a.RoundF(jF0, jF0, masm.Truncate)
		a.MovFImm(jF1, 1<<32)
		a.MulF(jF0, jF0, jF1)
		a.SubF(jF1, f, jF0)
		a.NearF(scratch, jF1)
		a.Jmp(done)
	})
	return scratch
}

// object puts the object e into d; if it is none that is for slow.
func (c *jitCompiler) object(d masm.R, e entry, slow *slowPath) {
	if !e.inMem() || e.num {
		c.a.Jmp(slow.label())
		return
	}
	b, o := c.address(e, d)
	c.kindAt(masm.NE, b, o, KindObject, slow.label())
	c.a.Ld64(d, b, o+offP)
}

// load puts e into T0 (its pointer) and T1.
func (c *jitCompiler) load(e entry) {
	a := c.a
	switch e.how {
	case isConst:
		a.MovImm(jT1, e.val.n)
	case inFloat:
		a.MovRF(jT1, masm.F(e.reg))
		a.AddImm(jT1, jT1, numberBias)
	case inInt:
		a.CvtF32(jF0, masm.R(e.reg))
		a.MovRF(jT1, jF0)
		a.AddImm(jT1, jT1, numberBias)
	case inBool:
		c.boolBits(jT1, masm.R(e.reg))
	default:
		b, o := c.address(e, jT0)
		a.Ld64(jT1, b, o+offN)
		a.Ld64(jT0, b, o+offP)
		return
	}
	a.MovImm(jT0, 0)
}

// ---------------------------------------------------------------------------
// leaving

// A slowPath leaves the code for stepOp to perform the instruction, with
// the stack as it was when the slowPath was made.
type slowPath struct {
	c       *jitCompiler
	pc      int
	stack   []entry // pending slots only
	first   int     // index of stack[0] in the full stack
	sp      int     // height before the instruction
	l       masm.Label
	used    bool
	generic bool // the instruction is known not to get numbers always
	call    bool // it is a call, which goes ahead for whatever function
	// converts says that the operands may be converted to numbers (toNumber)
	converts bool
	inl      *inlined
	changed  bool // see inlineMem
}

func (c *jitCompiler) slow(pc int) *slowPath {
	s := &slowPath{c: c, pc: pc, sp: len(c.stack), generic: c.noted(pc), inl: c.inl}
	if c.inl != nil { // an inlined function bails to its caller instead
		s.changed = c.inl.mem.changed
	} else {
		first, pending := pendingSlots(c.stack)
		s.first, s.stack = first, c.saveOperands(pending)
	}
	return s
}

// slowNum is slow for an instruction that converts its operands to numbers.
func (c *jitCompiler) slowNum(pc int) *slowPath {
	s := c.slow(pc)
	s.converts = s.generic
	return s
}

// label is where to branch to leave.
func (s *slowPath) label() masm.Label {
	if s.inl != nil {
		s.c.fails = s.c.fails || s.changed
		return s.inl.bail
	}
	if !s.used {
		s.used = true
		s.l = s.c.a.NewLabel()
		s.c.resumes = true
		s.c.outOfLine(func() {
			s.c.a.Bind(s.l)
			if s.call {
				s.c.callAnyway(s)
				return
			}
			s.c.flushSlots(s.first, s.stack, true)
			s.c.leave(s.pc, s.sp)
		})
	}
	return s.l
}

// leave has stepOp perform the instruction at pc with the flushed stack.
func (c *jitCompiler) leave(pc, sp int) {
	a := c.a
	at := a.NewLabel()
	a.LeaLabel(jT0, at)
	a.Jmp(c.out)
	a.Bind(at)
	c.exitData(pc, sp)
}

// exitData puts the jitExit for the instruction at pc here, with the stack
// of height sp.
func (c *jitCompiler) exitData(pc, sp int) {
	in := &c.fc.code[pc]
	if c.as != nil {
		in = c.as
	}
	c.exitDataOf(in, pc, sp)
}

func (c *jitCompiler) exitDataOf(in *instr, pc, sp int) {
	a := c.a
	a.Word(uint32(in.op) | uint32(in.dispatch)<<16)
	for _, v := range []int32{in.a, in.b, in.c, int32(pc), int32(sp), c.place} {
		a.Word(uint32(v))
	}
	next := pc + 1
	if next >= len(c.entry) || c.depth[next] < 0 {
		a.Word(0)
		return
	}
	if c.entry[next] < 0 {
		if c.done { // (there is no entry)
			a.Word(0)
			return
		}
		c.entry[next] = a.NewLabel() // which resume binds
	}
	a.WordTo(c.entry[next])
}

// step has stepOp perform the instruction at pc always.
func (c *jitCompiler) step(pc int, in *instr) bool {
	c.flushEntries(c.stack, false)
	c.leave(pc, len(c.stack))
	pops, height, _, _ := stackEffect(in, c.depth[pc])
	if _, _, next := jumps(in); !next {
		return false
	}
	c.stack = c.stack[:len(c.stack)-int(pops)]
	for i := range c.stack {
		c.stack[i] = c.inSlot(c.stack[i])
	}
	for len(c.stack) < int(height) {
		c.stack = append(c.stack, entry{})
	}
	c.dropFloats()
	switch in.op {
	case OpCreateDisposeStack:
		c.locals[in.a] = local{freg: noReg}
	case OpDisposeAsync:
		c.locals[in.c] = local{freg: noReg}
	}
	c.resumes = true
	return false
}

// dropFloats forgets what the floating-point registers have of the locals.
func (c *jitCompiler) dropFloats() {
	for i := range c.locals {
		c.locals[i].freg = noReg
	}
}

// genReturn emits the end of the function: it returns T0 and T1.
func (c *jitCompiler) genReturn() {
	a := c.a
	out := a.NewLabel()
	a.Bind(c.ret)
	if c.fc.isGen {
		c.leaveReturn()
		return
	}
	a.Ld64(jT3, jState, offFrames+ptrSize)
	a.AddImm(jT3, jT3, -1)
	a.Br64Mem(masm.EQ, jT3, jState, offJitBase, out)
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, out)
	made, plain := a.NewLabel(), a.NewLabel()
	a.BrMem64Imm(masm.NE, jFrame, offFrameNewTarget+offN, 0, made)
	a.Bind(plain)
	c.outOfLine(func() {
		a.Bind(made)
		a.Clear(jFrame, offFrameNewTarget, int(valSize/8))
		a.Jmp(plain)
	})
	// clear the frame, for the next call at this depth
	words := int(c.fc.frameSize) * int(valSize/8)
	if words <= 60 {
		a.Clear(jBase, 0, words)
	} else {
		loop := a.NewLabel()
		p, n := masm.P(0), masm.P(1)
		a.Mov(p, jBase)
		a.MovImm(n, uint64(words/12))
		a.Bind(loop)
		a.Clear(p, 0, 12)
		a.AddImm(p, p, 96)
		a.AddImm(n, n, -1)
		a.Br64Imm(masm.NE, n, 0, loop)
		a.Clear(p, 0, words%12)
	}
	if n := int(c.fc.ncells); n > 0 {
		a.Ld64(masm.P(0), jFrame, offFrameCells)
		a.Clear(masm.P(0), 0, n)
	}
	a.St64(jState, offFrames+ptrSize, jT3)
	a.Ld64(masm.P(0), jState, offFrames)
	a.AddMul8(masm.P(0), masm.P(0), jT3)
	a.Ld64(jFrame, masm.P(0), -8)
	genLoadFrame(a, jT3)
	a.JmpMem(jFrame, offFrameRet)

	a.Bind(out)
	c.leaveReturn()
}

// leaveReturn has Go return T0 and T1 from the function.
func (c *jitCompiler) leaveReturn() {
	a := c.a
	a.St64(jState, offJitRet+offN, jT1)
	c.storePointer(jState, offJitRet+offP, true, barrierCheck)
	a.St32Imm(jState, offJitReason, exitReturn)
	a.Leave(offJitLR)
	c.emitLater()
}
