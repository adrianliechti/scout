package js

import (
	"os"
	"runtime"
	"slices"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/fdlibm"
	"github.com/adrianliechti/scout/js/regexp"
)

// The compiler to machine code. A function that has run a few times, or
// loops, is compiled from its bytecode (jit_compile.go) by an assembler for
// x86-64 or ARM64 (internal/masm).
//
// Compiled code works on the frames of the interpreter: a value is in the
// register or on the operand stack where the interpreter would have it,
// though perhaps in a machine register until something needs it there. So
// it can leave at any instruction and the interpreter, or the function that
// performs a single instruction (stepOp), goes on from there, and it can be
// entered at every instruction that something jumps to. It does what is
// quick itself: arithmetic of numbers, branches, properties that an inline
// cache has, elements of arrays, calls of compiled functions and of some
// builtins (jit_intrinsics.go). For the rest it leaves (exitOp).
//
// It has no stack of its own. A call from compiled code to compiled code
// pushes a frame (Runtime.frames) and jumps; a return jumps to where the
// caller's frame says (frame.ret). So exceptions, stack traces and the
// limit of the depth work as they do for the interpreter, and calls do not
// use the Go stack. runJIT runs the frames that such calls stack up on the
// one that it began with, in compiled code or not.
//
// # The garbage collector
//
// Go does not preempt code that it does not know, so no phase of a
// collection begins or ends while compiled code runs. Every so often
// it leaves for a moment to let that happen (jitFuel). A pointer in a
// machine register is safe for as long: what it points to cannot be freed
// before the phase that is running ends. Where compiled code stores a
// pointer into memory while the collector marks (jitState.barrier), it
// calls Go's write barrier, as Go's own code does.
//
// # Speculation
//
// The code expects that what arithmetic is done with are numbers, and once
// it has seen that a variable is one relies on it for the rest of the basic
// block. When an instruction had to be performed by stepOp, the code after
// it checks what it relies on (compiler.resume) and gives up if that does
// not hold (exitInterp): the interpreter finishes the function or reaches a
// loop. codeInst.seen remembers the instruction then, and the function is
// compiled again without that expectation.

const (
	// jitMaxCode is the number of instructions up to which functions are
	// compiled.
	jitMaxCode = 20000
	// jitFuel is how many loop iterations and calls compiled code does before it
	// lets Go's scheduler and Interrupt in.
	jitFuel = 5000
	// jitRetries is how often a function is compiled again.
	jitRetries = 3
)

// jitState is a runtime's state of compiled code, which reads and writes it.
type jitState struct {
	off bool // this runtime interprets

	frame   *frame  // the frame to enter
	target  uintptr // the code to enter it at
	base    int     // the index of the frame that runJIT returns from
	args    uintptr // exitNative/exitMachine: where the operands of the call are, and
	argc    int     // how many arguments
	fuel    int32
	reason  int32   // why the code left: exit*
	exit    uintptr // exitOp: the jitExit
	ret     Value   // exitReturn: the value returned
	math    int32   // exitMath: the function, for x and perhaps y
	x, y    float64 // and x is what it returns, to target
	barrier uint32  // whether the collector marks, while compiled code runs
	flag    *uint32 // what barrier is a copy of
	shade   uintptr // Go's write barrier
	lr, lr2 uintptr // return addresses (ARM64)
	floats  [14]float64
	// types has the results of typeof by the kind of the value, and after
	// KindObject that of functions.
	types [KindObject + 2]Value
	cells [cellGroups]madeCells // variables of closures (jit_ahead.go)
	// inline has the variables and operands of functions that are compiled
	// in place of their calls. The collector does not look at it, and need
	// not: what is there is in use elsewhere too, and is not used any more
	// once compiled code leaves.
	inline [inlineValues * 2]uint64
	loop   int32     // see exitGuess
	saved  [7]uint64 // what stubs use the registers of meanwhile
	// scratch is where optimized code puts a key and a value for a stub, with
	// their addresses as numbers. The collector gets to know of these if Go is
	// to do it (exitCollection), and got is what that returns.
	scratch [4]uint64
	got     unsafe.Pointer
	longest uint32 // maxStringLength
	// lose counts down to where optimized code gives up without a reason, and
	// lost is what decides how far away the next is (optLose).
	lose int32
	lost uint32
	// lookups counts down those in the sharedCache, see lookupsMissed.
	lookups int32
}

// jitCalls and jitLoops are how many calls and iterations make a function
// worth compiling. (Tests change them.)
var (
	jitCalls uint32 = 30
	jitLoops uint32 = 200
)

// Why compiled code left.
const (
	exitOp         = iota // stepOp is to perform the instruction of jitState.exit
	exitNative            // likewise, a call of a builtin function that is direct
	exitReturn            // the function returned jitState.ret
	exitFuel              // jitFuel ran out; frame.pc is next
	exitInterp            // what the code expected does not hold; frame.pc is next
	exitMath              // Go is to compute a function of numbers
	exitMachine           // finishMachine is to do the rest of the call at frame.pc
	exitGaveUp            // optimized code gave up; exit is the optRecord
	exitPoll              // it used up its fuel, likewise
	exitRoom              // an array is to have room for another element, likewise
	exitCollection        // Go is to do something with a map, likewise (collectionHelp)
	exitNew               // it is to have another object, likewise
	exitJoin              // two strings are to be one, likewise (joinHelp)
	exitFlat              // ropes are to be plain strings, likewise (flatHelp)
	exitTries             // the frame is to have room for another tryEntry, likewise
	exitGrow              // it needs more room in the frame, for loop Values, and begins at exit
	exitReturned          // a function returned ret to a frame that has jitStubs.returned
	exitGuess             // a loop did not begin with the numbers that it was compiled for; frame.pc is next, jitState.loop the loop's
)

// A jitExit is in the machine code next to where that leaves (exitOp), for
// Go to need nothing else, which it would have to wait for: what it knows of
// the function is not in the processor's caches when it is compiled code
// that runs. The one of a call is in front of where that returns to.
type jitExit struct {
	in     instr
	pc, sp int32
	inl    int32 // the optPlace that it is of, or 0
	next   int32 // where the code goes on at pc+1, relative to this field; 0: not known
}

// callOfCall, as c of an OpCall in a jitExit, says that it is of the function
// that f.call(this, ...) calls: this is where f was. The result belongs one
// lower.
const callOfCall = 1

const exitSize = int32(unsafe.Sizeof(jitExit{}))

// jitted is what a funcCode has of its machine code.
type jitted struct {
	jit atomic.Pointer[jitCode]
	// jitAt is where calls enter it (0: there is none), for compiled code.
	jitAt atomic.Uintptr
	// jitBase is that of the code that is not optimized.
	jitBase  atomic.Uintptr
	jitTries atomic.Int32 // how often it was compiled; negative: never again
	jitBusy  atomic.Bool  // it is being compiled
	// frameSize is nlocals + maxStack.
	frameSize int32
	// bindThis says that calls make this an object (sloppy functions).
	bindThis bool
	// special says that there is something about calls: that, or that it is
	// a class.
	special bool
	// unsure are the loops that have begun with other values than numbers
	// where the compiler had guessed that (jitCompiler.guess).
	unsure atomic.Pointer[[]int32]
	// inlines is whether calls can be compiled in place (canInline).
	inlines atomic.Uint32
	info    atomic.Pointer[codeInfo] // see infoOf
}

// jitCode is the machine code of a function.
type jitCode struct {
	base uintptr
	size int
	// entry has where to enter the code before each instruction, relative
	// to base, or -1.
	entry  []int32
	gaveUp atomic.Int32 // how often exitInterp happened
	older  *jitCode     // the code that this replaced: frames may be in it
	sites  []*inlineSite
	mem    codemem.Code
	// guessed are the loops for which it checks what jitCompiler.guess says.
	guessed []int32
}

// jitAside has a goroutine compile, while the page goes on interpreting. A
// single processor would have to do both by turns, and the page would wait.
var jitAside = runtime.GOMAXPROCS(0) > 1

// enterJIT is what runInner returns as the exception when the function is to
// go on in compiled code.
var enterJIT = new(Exception)

// SCOUT_JS_COMPILE is for tests and measurements: "never" has all runtimes
// interpret, "always" compiles every function when it is first called, before
// it runs, and "now" the usual ones without a goroutine.
var jitOff = func() bool {
	mode := os.Getenv("SCOUT_JS_COMPILE")
	if mode == "always" {
		jitCalls, jitLoops, jitAside = 1, 0, false
	}
	if mode == "now" {
		jitAside = false
	}
	switch mode {
	case "never", "base":
		regexp.CompileAfter = -1
	case "always", "opt", "now":
		regexp.CompileAfter = 0
	}
	return mode == "never"
}()

// SetInterpret has the runtime interpret all code from now on (or not):
// none is compiled to machine code.
func (r *Runtime) SetInterpret(on bool) {
	r.jit.off = on
	if r.reMachine != nil {
		r.reMachine.Interpret = on
	}
}

// jitEntry returns where fr's compiled code can go on at fr.pc, or 0. (Other
// code may take the place of that at any moment.)
func (r *Runtime) jitEntry(fr *frame) uintptr {
	if jc := fr.code.jit.Load(); jc != nil && !r.jit.off && Trace == nil && jc.entry[fr.pc] >= 0 {
		return jc.base + uintptr(jc.entry[fr.pc])
	}
	return 0
}

// jitLoop is called when fr, which is interpreted, has looped often and is
// about to go to pc. It reports whether to go on there in compiled code.
func (r *Runtime) jitLoop(fr *frame, pc int) bool {
	jc := fr.code.jit.Load()
	if jc == nil {
		if fr.code.jitTries.Load() != 0 || !r.jitCompile(fr) {
			return false
		}
		jc = fr.code.jit.Load()
	}
	return jc != nil && jc.entry[pc] >= 0 && !r.jit.off && Trace == nil
}

// What codeInst.seen has of an instruction: seenOther, the intrinsic that a
// call called, or for an access to an element seenTyped and the kind of the
// typed array, with seenAny if what it gets is not always a number, or
// seenMixed: arrays and typed arrays, or several kinds of those. For a global
// variable that is a property of the global object it is seenObject.
const (
	seenOther  = 1
	seenMixed  = 2
	seenObject = 3
	seenTyped  = 0x40
	seenAny    = 0x80
)

// note remembers that the instruction at pc was not given numbers.
func (ci *codeInst) note(fc *funcCode, pc int) {
	if ci.seen == nil {
		ci.seen = make([]uint8, len(fc.code))
	}
	ci.seen[pc] = seenOther
}

// noteLoop remembers that the variables of the loop at pc are not always the
// numbers that they seemed to be.
func (fc *funcCode) noteLoop(pc int32) {
	for {
		p := fc.unsure.Load()
		var l []int32
		if p != nil {
			l = *p
		}
		if slices.Contains(l, pc) {
			return
		}
		l = append(slices.Clip(l), pc)
		if fc.unsure.CompareAndSwap(p, &l) {
			return
		}
	}
}

// unsureLoops is how many loops noteLoop was told of: the function may be
// compiled once more for each.
func (fc *funcCode) unsureLoops() int32 {
	if p := fc.unsure.Load(); p != nil {
		return int32(len(*p))
	}
	return 0
}

// noteResult remembers that the result of the instruction at pc is not what
// compiled code expected.
func (ci *codeInst) noteResult(fc *funcCode, pc int) {
	if ci.seen != nil && ci.seen[pc]&seenTyped != 0 {
		ci.seen[pc] |= seenAny
		return
	}
	ci.note(fc, pc)
}

// noteLength remembers that the instruction at pc gets the length of o, if
// that is an ordinary property.
func (ci *codeInst) noteLength(fc *funcCode, pc int, o *Object) {
	if o.class != classArray && o.class != classTypedArray && (ci.seen == nil || ci.seen[pc] != seenOther) {
		ci.note(fc, pc)
		ci.news = true
	}
}

// noteElem remembers of which object the instruction at pc accesses an
// element, by a number.
func (ci *codeInst) noteElem(fc *funcCode, pc int, o *Object) {
	was := uint8(0)
	if ci.seen != nil {
		was = ci.seen[pc]
	}
	now := was
	switch {
	case o.class != classTypedArray:
		if was&seenTyped != 0 {
			now = seenMixed
		}
	case was == 0:
		now = seenTyped + uint8(o.internal().(*typedArray).kind)
	case was&seenTyped != 0 && was&^seenAny != seenTyped+uint8(o.internal().(*typedArray).kind):
		now = seenMixed
	}
	if now == was {
		return
	}
	if ci.seen == nil {
		ci.seen = make([]uint8, len(fc.code))
	}
	ci.seen[pc], ci.news = now, true
}

// noteCall remembers that the instruction at pc called the builtin function
// id. It reports whether that is news.
func (ci *codeInst) noteCall(fc *funcCode, pc int, id intrinsic) bool {
	if ci.seen == nil {
		ci.seen = make([]uint8, len(fc.code))
	}
	switch ci.seen[pc] {
	case uint8(id), seenOther:
		return false
	case 0:
		ci.seen[pc] = uint8(id)
	default:
		ci.seen[pc] = seenOther
	}
	return true
}

// A callTarget is a function that a call called.
type callTarget struct {
	fc   *funcCode
	inst *codeInst
}

// noteClosure is noteCall for the function f of a script, c.
func (ci *codeInst) noteClosure(fc *funcCode, pc int, f *Object, c *closure) {
	if ci.seen == nil {
		ci.seen = make([]uint8, len(fc.code))
	}
	switch was := ci.seen[pc]; {
	case was == seenOther, was == uint8(intrClosure) && ci.targets[pc].fc == c.code:
	case was == 0 && f.flags&(objWebCtor|objIllegalCtor|objClassCtor) == 0:
		if ci.targets == nil {
			ci.targets = map[int]callTarget{}
		}
		ci.seen[pc], ci.targets[pc] = uint8(intrClosure), callTarget{c.code, c.inst}
	default:
		ci.seen[pc] = seenOther
		delete(ci.targets, pc)
	}
}

// inlineValues is how many values there is room for in jitState.inline.
const inlineValues = 64

// An inlineSite is a call that was compiled as the function that it called
// before, in place. bails counts how often it was an ordinary call after all.
type inlineSite struct {
	pc    int
	bails uint32
	calls *inlineTarget // (whose address the code has)
}

// An inlineTarget is a function to compile in place of a call, with what is
// known of its own instructions and calls.
type inlineTarget struct {
	fc     *funcCode
	seen   []uint8
	calls  map[int]*inlineTarget
	size   int // the instructions, with those of calls
	result resultKind
	caches bool // it uses the inline caches
	inside bool // it does or a function that it calls in place
	stores bool // it stores something, or one of these does
}

// A resultKind says how compiled code has what a function returns.
type resultKind uint8

const (
	resultUnknown resultKind = 0
	resultBool    resultKind = 1 << iota
	resultInt                // an int32
	resultNum
	resultMem // that it has the address of (inMemory)
	resultAny // in memory
)

// An intrinsic is a builtin function that the compiler knows.
type intrinsic uint8

const (
	intrCharCodeAt intrinsic = iota + 2 // (see seenOther)
	intrCodePointAt
	intrFromCharCode
	intrPush
	intrPop
	intrIsArray
	intrIsNaN
	intrIsFinite
	intrMax
	intrMin
	intrPow
	intrAtan2
	intrCall
	intrApply
	intrArray
	intrMapGet
	intrMapHas
	intrMapSet
	intrMapDelete
	intrMapSize
	intrSetHas
	intrSetAdd
	intrSetDelete
	intrSetSize
	intrClosure // no builtin, but the function in codeInst.targets
	intrMath    // and up: those of mathFuncs
)

// intrinsicFunc marks f, a builtin function, as id.
func intrinsicFunc(f *Object, id intrinsic) {
	nf := f.internal().(*nativeFunc)
	nf.intr, nf.direct = id, false
}

// compute returns what the function id of numbers returns.
func (id intrinsic) compute(x, y float64) float64 {
	switch id {
	case intrPow:
		return jsPow(x, y)
	case intrAtan2:
		return fdlibm.Atan2(x, y)
	}
	return mathFuncs[id-intrMath].fn(x)
}

// Offsets of what compiled code reads and writes.
const (
	offP    = int32(unsafe.Offsetof(Value{}.p))
	offN    = int32(unsafe.Offsetof(Value{}.n))
	valSize = int32(unsafe.Sizeof(Value{}))
	ptrSize = int32(unsafe.Sizeof(uintptr(0)))

	offRealm      = int32(unsafe.Offsetof(Runtime{}.realm))
	offFrames     = int32(unsafe.Offsetof(Runtime{}.frames))
	offFramePool  = int32(unsafe.Offsetof(Runtime{}.framePool))
	offProtoEpoch = int32(unsafe.Offsetof(Runtime{}.protoEpoch))
	offShared     = int32(unsafe.Offsetof(Runtime{}.shared))
	offSharedKey  = int32(unsafe.Offsetof(sharedEntry{}.key))

	offJit        = int32(unsafe.Offsetof(Runtime{}.jit))
	offJitFrame   = offJit + int32(unsafe.Offsetof(jitState{}.frame))
	offJitTypes   = offJit + int32(unsafe.Offsetof(jitState{}.types))
	offJitTarget  = offJit + int32(unsafe.Offsetof(jitState{}.target))
	offJitBase    = offJit + int32(unsafe.Offsetof(jitState{}.base))
	offJitFuel    = offJit + int32(unsafe.Offsetof(jitState{}.fuel))
	offJitExit    = offJit + int32(unsafe.Offsetof(jitState{}.exit))
	offJitReason  = offJit + int32(unsafe.Offsetof(jitState{}.reason))
	offJitRet     = offJit + int32(unsafe.Offsetof(jitState{}.ret))
	offJitBarrier = offJit + int32(unsafe.Offsetof(jitState{}.barrier))
	offJitLoop    = offJit + int32(unsafe.Offsetof(jitState{}.loop))
	offJitLookups = offJit + int32(unsafe.Offsetof(jitState{}.lookups))
	offJitFlag    = offJit + int32(unsafe.Offsetof(jitState{}.flag))
	offJitShade   = offJit + int32(unsafe.Offsetof(jitState{}.shade))
	offJitLR      = offJit + int32(unsafe.Offsetof(jitState{}.lr))
	offJitLR2     = offJit + int32(unsafe.Offsetof(jitState{}.lr2))
	offJitMath    = offJit + int32(unsafe.Offsetof(jitState{}.math))
	offJitX       = offJit + int32(unsafe.Offsetof(jitState{}.x))
	offJitY       = offJit + int32(unsafe.Offsetof(jitState{}.y))
	offJitCells   = offJit + int32(unsafe.Offsetof(jitState{}.cells))
	offJitInline  = offJit + int32(unsafe.Offsetof(jitState{}.inline))
	offJitFloats  = offJit + int32(unsafe.Offsetof(jitState{}.floats))

	offRealmThis        = int32(unsafe.Offsetof(realm{}.thisValue))
	offRealmStringProto = int32(unsafe.Offsetof(realm{}.stringProto))
	offRealmArrayProto  = int32(unsafe.Offsetof(realm{}.arrayProto))
	offRealmObjectProto = int32(unsafe.Offsetof(realm{}.objectProto))
	offRealmArrayIter   = int32(unsafe.Offsetof(realm{}.arrayIteratorProto))
	offRealmValues      = int32(unsafe.Offsetof(realm{}.arrayProtoValues))
	offRealmNext        = int32(unsafe.Offsetof(realm{}.arrayIterNext))
	offRealmPlain       = int32(unsafe.Offsetof(realm{}.plain))
	offPlainProto       = int32(unsafe.Offsetof(plainIteration{}.proto))
	offPlainIter        = int32(unsafe.Offsetof(plainIteration{}.iter))
	offPlainValues      = int32(unsafe.Offsetof(plainIteration{}.values))
	offPlainNext        = int32(unsafe.Offsetof(plainIteration{}.next))
	offRealmMapProto    = int32(unsafe.Offsetof(realm{}.mapProto))
	offRealmMapIter     = int32(unsafe.Offsetof(realm{}.mapIteratorProto))
	offRealmMapEntries  = int32(unsafe.Offsetof(realm{}.mapEntries))
	offRealmMapNext     = int32(unsafe.Offsetof(realm{}.mapIterNextFn))
	offRealmSetProto    = int32(unsafe.Offsetof(realm{}.setProto))
	offRealmSetIter     = int32(unsafe.Offsetof(realm{}.setIteratorProto))
	offRealmSetValues   = int32(unsafe.Offsetof(realm{}.setValues))
	offRealmSetNext     = int32(unsafe.Offsetof(realm{}.setIterNextFn))
	offRealmArrayCtor   = int32(unsafe.Offsetof(realm{}.arrayCtor))
	offRealmGlobal      = int32(unsafe.Offsetof(realm{}.global))
	offRealmSites       = int32(unsafe.Offsetof(realm{}.globalSites))
	offSiteKey          = int32(unsafe.Offsetof(globalSite{}.key))
	offSiteIdx          = int32(unsafe.Offsetof(globalSite{}.idx))
	offSiteLex          = int32(unsafe.Offsetof(globalSite{}.lex))
	offSiteShape        = int32(unsafe.Offsetof(globalSite{}.shape))
	offLexV             = int32(unsafe.Offsetof(globalLexBinding{}.v))
	offLexConst         = int32(unsafe.Offsetof(globalLexBinding{}.isConst))

	offFrameFn         = int32(unsafe.Offsetof(frame{}.fnObj))
	offFrameClo        = int32(unsafe.Offsetof(frame{}.clo))
	offFrameCode       = int32(unsafe.Offsetof(frame{}.code))
	offFrameInst       = int32(unsafe.Offsetof(frame{}.inst))
	offFramePC         = int32(unsafe.Offsetof(frame{}.pc))
	offFrameSP         = int32(unsafe.Offsetof(frame{}.sp))
	offFrameRegs       = int32(unsafe.Offsetof(frame{}.regs))
	offFrameStack      = int32(unsafe.Offsetof(frame{}.stack))
	offFrameCells      = int32(unsafe.Offsetof(frame{}.cells))
	offFrameThis       = int32(unsafe.Offsetof(frame{}.this))
	offFrameNewTarget  = int32(unsafe.Offsetof(frame{}.newTarget))
	offFrameResumeMode = int32(unsafe.Offsetof(frame{}.resumeMode))
	offFrameArgs       = int32(unsafe.Offsetof(frame{}.args))
	offFrameTries      = int32(unsafe.Offsetof(frame{}.tries))
	offFrameBuf        = int32(unsafe.Offsetof(frame{}.buf))
	offFrameCellBuf    = int32(unsafe.Offsetof(frame{}.cellBuf))
	offFrameRet        = int32(unsafe.Offsetof(frame{}.ret))

	offCloRealm = int32(unsafe.Offsetof(closure{}.realm))
	offCloCode  = int32(unsafe.Offsetof(closure{}.code))
	offCloInst  = int32(unsafe.Offsetof(closure{}.inst))
	offCloCells = int32(unsafe.Offsetof(closure{}.cells))
	offCloHome  = int32(unsafe.Offsetof(closure{}.home))

	offCloFieldInit = int32(unsafe.Offsetof(closure{}.fieldInit))

	offCodeAt       = int32(unsafe.Offsetof(funcCode{}.jitted) + unsafe.Offsetof(jitted{}.jitAt))
	offCodeSize     = int32(unsafe.Offsetof(funcCode{}.jitted) + unsafe.Offsetof(jitted{}.frameSize))
	offCodeNLocals  = int32(unsafe.Offsetof(funcCode{}.nlocals))
	offCodeNParams  = int32(unsafe.Offsetof(funcCode{}.nparams))
	offCodeNCells   = int32(unsafe.Offsetof(funcCode{}.ncells))
	offCodeMaxStack = int32(unsafe.Offsetof(funcCode{}.maxStack))
	offCodeBind     = int32(unsafe.Offsetof(funcCode{}.jitted) + unsafe.Offsetof(jitted{}.bindThis))
	offCodeSpecial  = int32(unsafe.Offsetof(funcCode{}.jitted) + unsafe.Offsetof(jitted{}.special))
	offCodeDerived  = int32(unsafe.Offsetof(funcCode{}.isDerived))
	offInstCaches   = int32(unsafe.Offsetof(codeInst{}.caches))
	offFreshList    = int32(unsafe.Offsetof(codeInst{}.fresh) + unsafe.Offsetof(freshObjects{}.stock) + unsafe.Offsetof(stock[Object]{}.list))
	offFreshN       = int32(unsafe.Offsetof(codeInst{}.fresh) + unsafe.Offsetof(freshObjects{}.stock) + unsafe.Offsetof(stock[Object]{}.n))
	offFreshProto   = int32(unsafe.Offsetof(codeInst{}.fresh) + unsafe.Offsetof(freshObjects{}.proto))

	offCacheShape  = int32(unsafe.Offsetof(propCache{}.shape))
	offCacheHolder = int32(unsafe.Offsetof(propCache{}.holder))
	offCacheProto  = int32(unsafe.Offsetof(propCache{}.proto))
	offCacheNext   = int32(unsafe.Offsetof(propCache{}.next))
	offCacheIdx    = int32(unsafe.Offsetof(propCache{}.idx))
	offCacheEpoch  = int32(unsafe.Offsetof(propCache{}.epoch))
	cacheSize      = int32(unsafe.Sizeof(propCache{}))

	offObjShape = int32(unsafe.Offsetof(Object{}.shape))
	offObjSlots = int32(unsafe.Offsetof(Object{}.slots))
	offObjProto = int32(unsafe.Offsetof(Object{}.proto))
	offObjArr   = int32(unsafe.Offsetof(arrayObject{}.arr))
	// where the objects of these kinds have their data
	offObjClosure = int32(unsafe.Offsetof(closureObject{}.closure))
	offObjNative  = int32(unsafe.Offsetof(nativeObject{}.fn))
	offObjTyped   = int32(unsafe.Offsetof(typedObject{}.ta))
	offObjClass   = int32(unsafe.Offsetof(Object{}.class))
	offObjFlags   = int32(unsafe.Offsetof(Object{}.flags))

	offShapeEntries  = int32(unsafe.Offsetof(Shape{}.entries))
	offShapeHasIndex = int32(unsafe.Offsetof(Shape{}.hasIndex))
	offShapeHasIter  = int32(unsafe.Offsetof(Shape{}.hasIter))
	offEntryKey      = int32(unsafe.Offsetof(shapeEntry{}.key))
	offEntryFlags    = int32(unsafe.Offsetof(shapeEntry{}.flags))
	entrySize        = int32(unsafe.Sizeof(shapeEntry{}))

	offSymbolAtom   = int32(unsafe.Offsetof(Symbol{}.atom))
	offSymbolMember = int32(unsafe.Offsetof(Symbol{}.member))

	offStringN     = int32(unsafe.Offsetof(String{}.size))
	offStringP     = int32(unsafe.Offsetof(String{}.p))
	offStringForm  = int32(unsafe.Offsetof(String{}.form))
	offStringRight = int32(unsafe.Offsetof(String{}.right))
	offStringAtom  = int32(unsafe.Offsetof(String{}.atom))
	offStringHash  = int32(unsafe.Offsetof(String{}.hash))

	offTyped       = offObjTyped + int32(unsafe.Offsetof(typedArray{}.kind))
	offTypedOffset = offObjTyped + int32(unsafe.Offsetof(typedArray{}.offset))
	offTypedStore  = offObjTyped + int32(unsafe.Offsetof(typedArray{}.store))
	offTypedPlain  = offObjTyped + int32(unsafe.Offsetof(typedArray{}.plain))
	offBufferData  = int32(unsafe.Offsetof(arrayBuffer{}.data))

	offAccessorGet = int32(unsafe.Offsetof(accessor{}.get))
	offAccessorSet = int32(unsafe.Offsetof(accessor{}.set))

	offForInObj   = int32(unsafe.Offsetof(forInIterator{}.obj))
	offForInShape = int32(unsafe.Offsetof(forInIterator{}.shape))
	offForInKeys  = int32(unsafe.Offsetof(forInIterator{}.keys))
	offForInPos   = int32(unsafe.Offsetof(forInIterator{}.pos))

	offRopes     = int32(unsafe.Offsetof(Runtime{}.kinds) + unsafe.Offsetof(kinds{}.rope) + unsafe.Offsetof(kind[String]{}.stock))
	offRopesList = offRopes + int32(unsafe.Offsetof(stock[String]{}.list))
	offRopesN    = offRopes + int32(unsafe.Offsetof(stock[String]{}.n))

	offCharStrings = int32(unsafe.Offsetof(Runtime{}.charStrings))

	offNativeIntr = int32(unsafe.Offsetof(nativeFunc{}.intr))
	offObjDirect  = int32(unsafe.Offsetof(nativeObject{}.fn) + unsafe.Offsetof(nativeFunc{}.direct))
	offJitSaved   = offJit + int32(unsafe.Offsetof(jitState{}.saved))
	offJitScratch = offJit + int32(unsafe.Offsetof(jitState{}.scratch))
	offJitLongest = offJit + int32(unsafe.Offsetof(jitState{}.longest))
	offJitGot     = offJit + int32(unsafe.Offsetof(jitState{}.got))
	offJitLose    = offJit + int32(unsafe.Offsetof(jitState{}.lose))
	offJitArgs    = offJit + int32(unsafe.Offsetof(jitState{}.args))
	offJitArgc    = offJit + int32(unsafe.Offsetof(jitState{}.argc))

	offTryPC = int32(unsafe.Offsetof(tryEntry{}.pc))
	offTrySP = int32(unsafe.Offsetof(tryEntry{}.sp))
)
