package js

import (
	"math"
	"runtime"
	"slices"
	"unsafe"
	"weak"
)

// propCache is an inline cache for named property access. A hit requires
// the receiver's shape to match; for properties found on the prototype
// chain (holder != nil) the receiver's [[Prototype]] and the runtime's
// prototype epoch must match as well (any change to an object on a cached
// chain bumps the epoch, see protoChanged). An object in dictionary mode
// gets another shape when what caches know of it changes (dictChanged).
type propCache struct {
	shape  *Shape
	holder *Object
	proto  *Object
	// next is the shape after adding the property (put caches)
	next  *Shape
	idx   int32
	epoch uint32
}

// A sharedCache has what the inline caches of a runtime have been filled
// with, by shape and key, for instructions that get objects of many shapes:
// a propCache only has the last. There are two places for each, or lookups
// that take turns would keep replacing each other.
//
// It would keep documents and whatever else its prototypes know, so each
// collection has it go (Runtime.shared is nil then, until there is something
// to remember again).
type sharedCache [1 << sharedBits]sharedEntry

const sharedBits = 11

type sharedEntry struct {
	propCache
	// key is the Atom times 4 (atomLocalBit must remain, thus the 64 bits),
	// plus sharedPut or sharedDefine for the caches of what stores a property
	// or defines a new one.
	key uint64
}

func sharedKey(key Atom, how uint64) uint64 { return uint64(key)<<2 | how }

const (
	sharedForIn  = 1 // without a key: what for-in finds in the prototypes (inheritsNoKeys)
	sharedPut    = 2
	sharedDefine = 3
)

// find returns the cache for s and key, if there is one. (Compiled code has
// genLookup.)
func (sc *sharedCache) find(s *Shape, key uint64) *sharedEntry {
	i := sharedIndex(s, key)
	if e := &sc[i]; e.shape == s && e.key == key {
		return e
	}
	if e := &sc[i^1]; e.shape == s && e.key == key {
		return e
	}
	return nil
}

// (The keys of a shape are next to each other: how they are used differs in
// the bits that the second place leaves alone.)
func sharedIndex(s *Shape, key uint64) uint32 {
	return (uint32(uintptr(unsafe.Pointer(s)))*sharedMix>>(32-sharedBits) ^ uint32(key)) & (1<<sharedBits - 1)
}

// sharedMix has the bits of a Shape's address change all that count.
const sharedMix = 0x9e3779b1

// put has e in the first of its places; what was there moves to the other.
func (sc *sharedCache) put(e sharedEntry) {
	i := sharedIndex(e.shape, e.key)
	if old := &sc[i]; old.shape != e.shape || old.key != e.key {
		sc[i^1] = *old
	}
	sc[i] = e
}

// share remembers what c, the cache of an access to key (times 4, see
// sharedEntry), was filled with.
func (r *Runtime) share(c *propCache, key uint64) {
	sc := r.shared.Load()
	if sc == nil {
		sc = new(sharedCache)
		r.shared.Store(sc)
		// Nobody has the sentinel: the next collection finds it. (Compiled
		// code that uses the table then does so to the end undisturbed: until
		// it returns to Go, no collection can begin that would free it.)
		type sentinel struct{ _ *sentinel }
		runtime.AddCleanup(new(sentinel), func(w weak.Pointer[Runtime]) {
			if r := w.Value(); r != nil {
				r.shared.Store(nil)
			}
		}, weak.Make(r))
	}
	sc.put(sharedEntry{propCache: *c, key: key})
}

// remember has c, the cache of an access to key (as share has it), be what
// the access found.
//
// The caches of a document's code must not keep other documents that the page
// has had, or that were in its frames. A prototype of another realm is only
// for the shared cache.
func (r *Runtime) remember(c *propCache, found propCache, key uint64) {
	r.share(&found, key)
	if r.foreign(found.proto) {
		found = propCache{}
	}
	*c = found
}

// foreign says whether the prototype p, if any, is of another realm than the
// function that runs: the Object.prototype that it ends in knows.
func (r *Runtime) foreign(p *Object) bool {
	if p == nil {
		return false
	}
	for p.proto != nil {
		p = p.proto
	}
	re, ok := p.internal().(*realm)
	return ok && re != r.realm
}

// exec runs fr until it returns (suspended=false) or suspends at a
// yield/await (suspended=true). Uncaught exceptions propagate as panics.
func (r *Runtime) exec(fr *frame) (Value, bool) {
	v, susp, exc := r.run(fr)
	if exc != nil {
		panic(exc)
	}
	return v, susp
}

// run is exec, but returns an uncaught exception.
func (r *Runtime) run(fr *frame) (Value, bool, *Exception) {
	ci := fr.inst
	if ci.caches == nil {
		ci.caches = make([]propCache, max(1, fr.code.ncache))
	}
	r.pushFrame(fr)
	base := len(r.frames) - 1
	if ci.calls++; ci.calls == jitCalls {
		r.jitCompile(fr)
	}
	for {
		var v Value
		var susp bool
		exc := fr.pendingExc // (what a generator is resumed with)
		if exc != nil {
			fr.pendingExc = nil
		} else if len(r.frames)-1 > base || r.jitEntry(fr) != 0 {
			v, susp, exc = r.runJIT(base)
		} else {
			v, susp, exc = r.runInner(fr)
		}
		switch {
		case exc == nil:
			r.frames = r.frames[:base]
			if fr.pooled {
				r.releaseFrame(fr)
			}
			return v, susp, nil
		case exc == enterJIT: // fr goes on in compiled code
		case !r.catch(base, exc):
			r.truncFrames(base)
			return Undefined, false, exc
		}
	}
}

// catch has the innermost handler of the frames from base on handle exc. It
// reports whether there is one.
func (r *Runtime) catch(base int, exc *Exception) bool {
	for i := len(r.frames) - 1; i >= base; i-- {
		fr := r.frames[i]
		n := len(fr.tries)
		if fr.code == nil || n == 0 {
			continue
		}
		h := fr.tries[n-1]
		fr.tries = fr.tries[:n-1]
		fr.notOptimized()
		fr.stack[h.sp] = exc.val
		fr.sp, fr.pc = h.sp+1, h.pc
		r.truncFrames(i + 1)
		return true
	}
	return false
}

// truncFrames drops the frames from the nth on, which an exception left.
func (r *Runtime) truncFrames(n int) {
	for i := n; i < len(r.frames); i++ {
		if fr := r.frames[i]; fr.pooled {
			r.releaseFrame(fr)
		} else if gs := fr.gen; gs != nil && gs.kind == coSyncGen && gs.state == genExecuting {
			gs.state, gs.fr = genCompleted, nil
		}
		r.frames[i] = nil
	}
	r.frames = r.frames[:n]
}

func (r *Runtime) runInner(fr *frame) (ret Value, susp bool, exc *Exception) {
	defer func() {
		if rec := recover(); rec != nil {
			if e, ok := rec.(*Exception); ok {
				exc = e
				return
			}
			panic(wrapPanic(rec))
		}
	}()
	insts := fr.code.code
	stack := fr.stack
	regs := fr.regs
	sp := fr.sp
	pc := fr.pc
	for {
		in := &insts[pc]
		fr.pc = pc
		pc++
		switch in.dispatch {
		case OpGetLocGetLoc:
			stack[sp] = regs[in.a]
			stack[sp+1] = regs[insts[pc].a]
			sp += 2
			pc++
		case OpGetLocInt:
			stack[sp] = regs[in.a]
			stack[sp+1] = Int(int64(insts[pc].a))
			sp += 2
			pc++
		case OpGetLocConst:
			stack[sp] = regs[in.a]
			stack[sp+1] = fr.code.consts[insts[pc].a]
			sp += 2
			pc++
		case OpPutLocGetLoc:
			regs[in.a] = stack[sp-1]
			stack[sp-1] = regs[insts[pc].a]
			pc++
		case OpUninitPutLoc:
			regs[insts[pc].a] = uninit
			pc++
		case OpIncLoc:
			v := &regs[in.a]
			if v.IsNumber() {
				v.setNum(v.num() + 1)
				pc += 2
				continue
			}
			if v.isUninit() {
				r.throwUninit(in.b)
			}
			stack[sp] = *v
			sp++
		case OpDecLoc:
			v := &regs[in.a]
			if v.IsNumber() {
				v.setNum(v.num() - 1)
				pc += 2
				continue
			}
			if v.isUninit() {
				r.throwUninit(in.b)
			}
			stack[sp] = *v
			sp++
		case OpGetLoc:
			stack[sp] = regs[in.a]
			sp++
		case OpPutLoc:
			sp--
			regs[in.a] = stack[sp]
		case OpSetLoc:
			regs[in.a] = stack[sp-1]
		case OpGetLocChk:
			if regs[in.a].isUninit() {
				r.throwUninit(in.b)
			}
			stack[sp] = regs[in.a]
			sp++
		case OpGetCell:
			stack[sp] = fr.cells[in.a].v
			sp++
		case OpPutCell:
			sp--
			fr.cells[in.a].v = stack[sp]
		case OpGetCellChk:
			c := fr.cells[in.a]
			if c.v.isUninit() {
				r.throwUninit(in.b)
			}
			stack[sp] = c.v
			sp++
		case OpGetClo:
			stack[sp] = fr.clo.cells[in.a].v
			sp++
		case OpPutClo:
			sp--
			fr.clo.cells[in.a].v = stack[sp]
		case OpGetCloChk:
			c := fr.clo.cells[in.a]
			if c.v.isUninit() {
				r.throwUninit(in.b)
			}
			stack[sp] = c.v
			sp++
		case OpGetGlobal:
			stack[sp] = r.getGlobal(Atom(in.a), false)
			sp++

		case OpPop:
			sp--
			stack[sp] = Undefined
		case OpDup:
			stack[sp] = stack[sp-1]
			sp++
		case OpInsert2:
			b := stack[sp-1]
			stack[sp] = b
			stack[sp-1] = stack[sp-2]
			stack[sp-2] = b
			sp++
		case OpInsert3:
			c := stack[sp-1]
			stack[sp] = c
			stack[sp-1] = stack[sp-2]
			stack[sp-2] = stack[sp-3]
			stack[sp-3] = c
			sp++
		case OpUndef:
			stack[sp] = Undefined
			sp++
		case OpNull:
			stack[sp] = Null
			sp++
		case OpTrue:
			stack[sp] = True
			sp++
		case OpFalse:
			stack[sp] = False
			sp++
		case OpInt:
			stack[sp] = Int(int64(in.a))
			sp++
		case OpConst:
			stack[sp] = fr.code.consts[in.a]
			sp++
		case OpThisRaw:
			stack[sp] = fr.this
			sp++
		case OpUninit:
			stack[sp] = uninit
			sp++

		case OpGetLocField:
			stack[sp] = regs[in.a]
			sp++
			fr.pc, in = pc, &insts[pc]
			pc++
			fallthrough
		case OpGetField:
			obj := stack[sp-1]
			if obj.IsObject() {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape {
					if c.holder == nil {
						if v := o.slots[c.idx]; !v.isLazy() {
							stack[sp-1] = v
							continue
						}
					} else if o.proto == c.proto && c.epoch == r.protoEpoch {
						if v := c.holder.slots[c.idx]; !v.isAccessor() {
							stack[sp-1] = v
							continue
						}
					}
				}
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpGetLocField2:
			stack[sp] = regs[in.a]
			sp++
			fr.pc, in = pc, &insts[pc]
			pc++
			fallthrough
		case OpGetField2:
			obj := stack[sp-1]
			if obj.IsObject() {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape {
					if c.holder == nil {
						if v := o.slots[c.idx]; !v.isLazy() {
							stack[sp] = v
							sp++
							continue
						}
					} else if o.proto == c.proto && c.epoch == r.protoEpoch {
						if v := c.holder.slots[c.idx]; !v.isAccessor() {
							stack[sp] = v
							sp++
							continue
						}
					}
				}
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpPutField:
			if obj := &stack[sp-2]; obj.IsObject() {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape && c.holder == nil && c.next == nil {
					o.slots[c.idx] = stack[sp-1]
					sp -= 2
					continue
				}
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpGetLocElem:
			stack[sp] = regs[in.a]
			sp++
			fr.pc, in = pc, &insts[pc]
			pc++
			fallthrough
		case OpGetElem:
			sp--
			if !stack[sp].IsNumber() {
				fr.inst.note(fr.code, fr.pc)
			} else if o := &stack[sp-1]; o.IsObject() && o.obj().class == classTypedArray {
				fr.inst.noteElem(fr.code, fr.pc, o.obj())
			}
			stack[sp-1] = r.getElem(stack[sp-1], stack[sp])
		case OpPutElem:
			if in.c != 0 {
				pc, sp = r.stepOp(fr, in, sp)
				continue
			}
			sp -= 3
			if !stack[sp+1].IsNumber() {
				fr.inst.note(fr.code, fr.pc)
			} else if o := &stack[sp]; o.IsObject() && o.obj().class == classTypedArray {
				fr.inst.noteElem(fr.code, fr.pc, o.obj())
			}
			r.putElem(stack[sp], stack[sp+1], stack[sp+2], in.strict)

		case OpCall:
			argc := int(in.a)
			base := sp - argc - 2
			fn := stack[base+1]
			if !fn.IsObject() || fn.obj().flags&objCallable == 0 {
				r.throwNotFunction(fn, in.b, fr.code.consts)
			}
			if nf, ok := fn.obj().internal().(*nativeFunc); ok && nf.intr != 0 {
				fr.inst.noteCall(fr.code, fr.pc, nf.intr)
			} else if c := fn.obj().closure(); c != nil && !r.jit.off {
				fr.inst.noteClosure(fr.code, fr.pc, fn.obj(), c)
			}
			var res Value
			if in.c < 0 && fn.obj() == r.regexpExecFn && Trace == nil {
				r.pushNativeFrame(fn.obj(), stack[base], nil)
				res = r.localExec(fr, in.c, stack[base], stack[base+2:sp])
				r.popFrame()
			} else {
				res = r.callObj(fn.obj(), stack[base], stack[base+2:sp])
			}
			for i := base + 1; i < sp; i++ {
				stack[i] = Undefined
			}
			stack[base] = res
			sp = base + 1
		case OpReturn:
			return stack[sp-1], false, nil
		case OpReturnUndef:
			return Undefined, false, nil
		case OpDerivedReturn:
			return derivedResult(stack[sp-2], stack[sp-1]), false, nil

		case OpJmpFalse, OpJmpTrue, OpEqJmp, OpNeJmp, OpStrictEqJmp, OpStrictNeJmp, OpLtJmp, OpLeJmp, OpGtJmp, OpGeJmp:
			var truth bool
			if in.op == OpJmpFalse || in.op == OpJmpTrue {
				sp--
				truth = toBoolean(stack[sp])
			} else {
				a, b := &stack[sp-2], &stack[sp-1]
				if !a.IsNumber() || !b.IsNumber() {
					// Let stepOp compare, then dispatch the jump normally.
					pc, sp = r.stepOp(fr, in, sp)
					continue
				}
				sp -= 2
				switch in.op {
				case OpEq, OpStrictEq:
					truth = a.num() == b.num()
				case OpNe, OpStrictNe:
					truth = a.num() != b.num()
				case OpLt:
					truth = a.num() < b.num()
				case OpLe:
					truth = a.num() <= b.num()
				case OpGt:
					truth = a.num() > b.num()
				case OpGe:
					truth = a.num() >= b.num()
				}
				in = &insts[pc]
				pc++
			}
			if truth != (in.op == OpJmpTrue) {
				continue
			}
			// Conditional loop backedges also poll interrupts and enter the JIT.
			fallthrough
		case OpJmp:
			if int(in.a) < pc {
				if r.interrupted.Load() {
					r.checkInterrupt()
				}
				if ci := fr.inst; ci.loops < jitLoops {
					ci.loops++
				} else if r.jitLoop(fr, int(in.a)) {
					fr.pc, fr.sp = int(in.a), sp
					return Undefined, false, enterJIT
				}
			}
			pc = int(in.a)
		case OpJmpFalseKeep:
			if !toBoolean(stack[sp-1]) {
				pc = int(in.a)
			} else {
				sp--
			}
		case OpJmpTrueKeep:
			if toBoolean(stack[sp-1]) {
				pc = int(in.a)
			} else {
				sp--
			}

		case OpInitialYield:
			fr.sp = sp
			fr.pc = pc
			fr.suspendOp = OpInitialYield
			return Undefined, true, nil
		case OpYield, OpAwait, OpYieldRaw:
			sp--
			v := stack[sp]
			fr.sp = sp
			fr.pc = pc
			in := insts[pc-1]
			fr.suspendOp = in.op
			if in.op == OpYieldRaw && in.a != 0 {
				fr.suspendOp = opYieldRawAsync
			}
			return v, true, nil

		case OpNot:
			stack[sp-1] = Bool(!toBoolean(stack[sp-1]))
		case OpInc:
			if v := &stack[sp-1]; v.IsNumber() {
				v.setNum(v.num() + 1)
			} else {
				fr.inst.note(fr.code, fr.pc)
				*v = r.incDec(*v, 1)
			}
		case OpDec:
			if v := &stack[sp-1]; v.IsNumber() {
				v.setNum(v.num() - 1)
			} else {
				fr.inst.note(fr.code, fr.pc)
				*v = r.incDec(*v, -1)
			}
		case OpToNumeric:
			if !stack[sp-1].IsNumber() {
				fr.inst.note(fr.code, fr.pc)
				stack[sp-1] = r.toNumeric(stack[sp-1])
			}
		case OpAdd:
			a, b := &stack[sp-2], &stack[sp-1]
			sp--
			if a.IsNumber() && b.IsNumber() {
				a.setNum(a.num() + b.num())
			} else {
				fr.inst.note(fr.code, fr.pc)
				*a = r.addValues(*a, *b)
			}
		case OpSub:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(a.num() - b.num())
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpMul:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(a.num() * b.num())
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpDiv:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(a.num() / b.num())
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpShl:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toInt32f(a.num()) << (toUint32f(b.num()) & 31)))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpSar:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toInt32f(a.num()) >> (toUint32f(b.num()) & 31)))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpShr:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toUint32f(a.num()) >> (toUint32f(b.num()) & 31)))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpBitAnd:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toInt32f(a.num()) & toInt32f(b.num())))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpBitOr:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toInt32f(a.num()) | toInt32f(b.num())))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpBitXor:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				a.setNum(float64(toInt32f(a.num()) ^ toInt32f(b.num())))
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpEq:
			sp--
			stack[sp-1] = Bool(r.isLooselyEqual(stack[sp-1], stack[sp]))
		case OpNe:
			sp--
			stack[sp-1] = Bool(!r.isLooselyEqual(stack[sp-1], stack[sp]))
		case OpStrictEq:
			sp--
			stack[sp-1] = Bool(strictEquals(stack[sp-1], stack[sp]))
		case OpStrictNe:
			sp--
			stack[sp-1] = Bool(!strictEquals(stack[sp-1], stack[sp]))
		case OpLt:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				stack[sp-2] = Bool(a.num() < b.num())
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)
		case OpGt:
			if a, b := &stack[sp-2], &stack[sp-1]; a.IsNumber() && b.IsNumber() {
				stack[sp-2] = Bool(a.num() > b.num())
				sp--
				continue
			}
			pc, sp = r.stepOp(fr, in, sp)

		default:
			pc, sp = r.stepOp(fr, in, sp)
		}
	}
}

// derivedResult preserves uninitialized this until [[Construct]] checks
// the result in the caller's realm. A returned object always takes priority.
func derivedResult(v, this Value) Value {
	if v.IsUndefined() {
		return this
	}
	return v
}

func (r *Runtime) checkDerivedResult(v Value) {
	if v.IsObject() {
		return
	}
	if v.isUninit() {
		panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
	}
	panic(r.newTypeError("derived class constructor must return an object or undefined"))
}

// opYieldRawAsync marks a yield* step of an async generator.
const opYieldRawAsync = OpLast + 1

func (r *Runtime) throwUninit(atom int32) {
	name := r.atoms.goString(Atom(atom))
	if name == "this" {
		panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
	}
	panic(r.newReferenceError("Cannot access '%s' before initialization", name))
}

// exprRefText resolves an expression reference made by the compiler's
// calleeAtom ("" when there is none).
func (r *Runtime) exprRefText(ref int32, consts []Value) string {
	switch {
	case ref > 0:
		return r.atoms.goString(Atom(ref - 1))
	case ref < 0 && int(-ref-1) < len(consts):
		if s := consts[-ref-1]; s.IsString() {
			return s.str().String()
		}
	}
	return ""
}

func (r *Runtime) throwNotFunction(v Value, ref int32, consts []Value) {
	if s := r.exprRefText(ref, consts); s != "" {
		panic(r.newTypeError("%s is not a function", s))
	}
	panic(r.newTypeError("%s is not a function", r.valueDesc(v)))
}

func (r *Runtime) throwNotConstructor(v Value, ref int32, consts []Value) {
	if s := r.exprRefText(ref, consts); s != "" {
		panic(r.newTypeError("%s is not a constructor", s))
	}
	panic(r.newTypeError("%s is not a constructor", r.valueDesc(v)))
}

// ---------------------------------------------------------------------------
// property access helpers

// getFieldCached is get(o, key, this) with the inline cache c.
func (r *Runtime) getFieldCached(o *Object, key Atom, this Value, c *propCache) Value {
	if key == atomLength && o.class == classArray && !o.isExotic() {
		return Number(float64(arrayLen(o)))
	}
	if v, ok := r.getShared(o, key, this, c); ok {
		return v
	}
	// A typed array is like any object except for numeric property names.
	if (!o.isExotic() || o.class == classTypedArray && !r.namesNumber(key)) && !key.isIndex() && o.shape.cacheable() {
		if i := o.shape.find(key); i >= 0 {
			if o.shape.entries[i].flags&propAccessor == 0 && !o.slots[i].isLazy() {
				o.shape.ownCached = o.shape.dict
				r.remember(c, propCache{shape: o.shape, idx: int32(i)}, sharedKey(key, 0))
				return o.slots[i]
			}
			if v := o.slots[i]; v.isAccessor() {
				// An object that has getters itself, as the exports of a module
				// do, is cached as what holds them once they are read often:
				// a dictionary is of one object only.
				// (That is not made of one with getters of our own, RegExp say:
				// fastRegExp goes by the shape.)
				if a := v.accessor(); a.reads < getterReads {
					a.reads++
				} else if o.shape.dict || a.get != nil && a.get.closure() != nil {
					if !o.shape.dict {
						r.makeDict(o)
					}
					o.shape.ownCached = true
					r.remember(c, propCache{shape: o.shape, holder: o, proto: o.proto, idx: int32(i), epoch: r.protoEpoch}, sharedKey(key, 0))
				}
				return r.callGetter(v, this, key)
			}
		} else if p, i := r.protoLookup(o, key); p != nil || i == notThere {
			if p == nil { // (it is undefined until the chain changes)
				p, i = absent, 0
				r.markChain(o)
			}
			o.shape.missCached = o.shape.dict
			r.remember(c, propCache{shape: o.shape, holder: p, proto: o.proto, idx: int32(i), epoch: r.protoEpoch}, sharedKey(key, 0))
			v := p.slots[i]
			if v.isAccessor() {
				return r.callGetter(v, this, key)
			}
			return v
		}
	}
	return r.get(o, key, this)
}

// getterReads is how often a getter is read as an object's own property before
// caches have it.
const getterReads = 4

// absent has the value of properties that an object does not have, for
// caches: it is what they inherit.
var absent = &Object{shape: &Shape{}, slots: make([]Value, 1)}

// getShared is getFieldCached for what the shared cache has.
func (r *Runtime) getShared(o *Object, key Atom, this Value, c *propCache) (Value, bool) {
	sc := r.shared.Load()
	if sc == nil {
		return Undefined, false
	}
	k := sharedKey(key, 0)
	e := sc.find(o.shape, k)
	if e == nil {
		return Undefined, false
	}
	if e.holder == nil {
		*c = e.propCache
		v := o.slots[c.idx]
		return v, !v.isLazy()
	}
	if o.proto != e.proto || e.epoch != r.protoEpoch {
		return Undefined, false
	}
	if !r.foreign(e.proto) { // (see remember)
		*c = e.propCache
	}
	v := e.holder.slots[e.idx]
	if v.isAccessor() {
		return r.callGetter(v, this, key), true
	}
	return v, true
}

// primitiveShape marks the caches of properties read from a primitive. No
// object has it. Their proto is the primitive's prototype.
var primitiveShape = &Shape{}

// getPrimitiveField is getV with an inline cache for the methods of strings
// and numbers.
func (r *Runtime) getPrimitiveField(v Value, key Atom, c *propCache) Value {
	var proto *Object
	switch v.Kind() {
	case KindString:
		if key == atomLength {
			return Number(float64(v.str().Len()))
		}
		proto = r.stringProto
	case KindNumber:
		proto = r.numberProto
	default:
		return r.getV(v, key)
	}
	if c.shape != primitiveShape || c.proto != proto || c.epoch != r.protoEpoch {
		if key.isIndex() {
			return r.getV(v, key)
		}
		p, i := r.chainLookup(proto, key)
		if p == nil {
			return r.getV(v, key)
		}
		*c = propCache{shape: primitiveShape, holder: p, proto: proto, idx: int32(i), epoch: r.protoEpoch}
	}
	f := c.holder.slots[c.idx]
	if f.isAccessor() {
		return r.callGetter(f, v, key)
	}
	return f
}

// protoLookup finds key on the prototype chain of o (which must not have it
// as an own property) for caching. It returns nil when the chain contains
// exotic objects or synthesized properties. Objects on the walked chain are
// marked so that later changes to them invalidate caches.
func (r *Runtime) protoLookup(o *Object, key Atom) (*Object, int) {
	if o.class == classArray && key == atomLength {
		return nil, -1
	}
	return r.chainLookup(o.proto, key)
}

// notThere is the index of a property that no object of the chain has.
const notThere = -2

// chainLookup is protoLookup for a chain that begins with first. key is not
// an array index.
func (r *Runtime) chainLookup(first *Object, key Atom) (*Object, int) {
	depth, p := 0, first
	for ; p != nil && depth < 16; p = p.proto {
		// (String.prototype is a String object: only its indices are exotic)
		if p.isExotic() && p != r.stringProto || key == atomLength && (p.class == classArray || p.isExotic()) {
			return nil, -1
		}
		if i := p.shape.find(key); i >= 0 {
			if p.slots[i].isLazy() {
				return nil, -1
			}
			for q := first; ; q = q.proto {
				q.flags |= objIsProto
				if q == p {
					break
				}
			}
			return p, i
		}
		depth++
	}
	if p == nil {
		return nil, notThere
	}
	return nil, -1
}

func (r *Runtime) callGetter(v Value, receiver Value, key Atom) Value {
	g := v.accessor().get
	if g == nil {
		return Undefined
	}
	if g.flags&objLengthGetter != 0 && receiver.IsObject() {
		if ta, ok := receiver.obj().internal().(*typedArray); ok {
			return Number(float64(ta.length(r)))
		}
	}
	return r.callObj(g, receiver, nil)
}

// Legacy caller and arguments access is limited to ordinary, non-strict
// functions. Check the receiver even on writes and detached accessor calls.
func legacyFunction(receiver Value) *Object {
	if receiver.IsObject() {
		f := receiver.obj()
		if c := f.closure(); c != nil && !c.code.strict && isConstructorCode(c.code) {
			return f
		}
	}
	return nil
}

// sloppyFuncProp reads the caller or a copy of the arguments of f's
// newest active call. An inactive function has neither.
func (r *Runtime) sloppyFuncProp(f *Object, key Atom) Value {
	for i := len(r.frames) - 1; i >= 0; i-- {
		fr := r.frames[i]
		if fr.fnObj != f || fr.code == nil {
			continue
		}
		if key == atomArguments {
			return objVal(r.createArguments(fr, false))
		}
		for j := i - 1; j >= 0; j-- {
			cf := r.frames[j]
			if cf.code != nil && cf.code.isEvalCode {
				continue
			}
			if cf.code == nil || cf.code.strict || cf.code.isProgram || cf.code.isModule ||
				cf.code.isAsync || cf.code.isGen || cf.fnObj == nil {
				return Null
			}
			return objVal(cf.fnObj)
		}
		return Null
	}
	return Null
}

// putFieldCached performs o.key = v and fills the inline cache.
func (r *Runtime) putFieldCached(o *Object, key Atom, v Value, strict bool, c *propCache) {
	if r.filling != nil && r.filling.fill(o, key, v) {
		return
	}
	if !o.isExotic() && !key.isIndex() && o.shape.cacheable() && !(o.class == classArray && key == atomLength) {
		s := o.shape
		if i := s.find(key); i >= 0 {
			if s.entries[i].flags&(propAccessor|propWritable) == propWritable {
				if o.flags&objSharedSlots != 0 {
					o.own()
					o.slots[i] = v
					return
				}
				s.ownCached = s.dict
				o.slots[i] = v
				r.remember(c, propCache{shape: s, idx: int32(i)}, sharedKey(key, sharedPut))
				return
			}
		} else if o.flags&objExtensible != 0 && !s.dict {
			p, i := r.protoLookup(o, key)
			switch {
			case p != nil && p.slots[i].isAccessor():
				if set := p.slots[i].accessor().set; set != nil {
					if !r.foreign(o.proto) {
						*c = propCache{shape: s, holder: p, proto: o.proto, idx: int32(i), epoch: r.protoEpoch}
					}
					r.callObj(set, objVal(o), []Value{v})
					return
				}
			case p != nil && p.shape.entries[i].flags&propWritable == 0:
				// read-only inherited property: slow path
			case p != nil || r.chainIsPlain(o):
				if len(s.entries) < shapeMaxNamed {
					r.addNamed(o, key, v, propDefault)
					if !o.shape.dict {
						if p == nil {
							r.markChain(o)
						}
						r.remember(c, propCache{shape: s, next: o.shape, proto: o.proto, epoch: r.protoEpoch}, sharedKey(key, sharedPut))
					}
					return
				}
			}
		}
	}
	if !r.set(o, key, v, objVal(o)) && strict {
		r.throwReadOnly(o, key)
	}
}

// chainIsPlain reports whether the prototype chain of o has no exotic
// objects (so a missing property can be added without consulting traps).
func (r *Runtime) chainIsPlain(o *Object) bool {
	for p := o.proto; p != nil; p = p.proto {
		if p.isExotic() {
			return false
		}
	}
	return true
}

func (r *Runtime) markChain(o *Object) {
	for p := o.proto; p != nil; p = p.proto {
		p.flags |= objIsProto
	}
}

// protoChanged must be called after a change to an object's own property
// layout or [[Prototype]]; it invalidates prototype-chain caches when the
// object is part of a cached chain. (It is not part of one then any more, so
// more changes do no harm to other caches.)
func (r *Runtime) protoChanged(o *Object) {
	if o.flags&objIsProto != 0 {
		o.flags &^= objIsProto
		r.protoEpoch++
	}
}

// getElem implements obj[key].
func (r *Runtime) getElem(obj, key Value) Value {
	if obj.IsObject() {
		o := obj.obj()
		if a := o.dense(); key.IsNumber() && a != nil {
			if i := int(key.num()); float64(i) == key.num() && i >= 0 && i < len(a.arr) {
				if v := a.arr[i]; !v.isEmpty() {
					if !o.isExotic() {
						return v
					}
					if ad, ok := o.internal().(*argumentsData); ok {
						if i < len(ad.cells) && ad.cells[i] != nil {
							return ad.cells[i].v
						}
						return v
					}
				}
			}
		}
		if key.IsNumber() && o.class == classTypedArray {
			if v, ok := r.typedArrayGetNumeric(o, key.num()); ok {
				return v
			}
		}
		if Trace != nil {
			k := r.toPropertyKey(key)
			v := r.get(o, k, obj)
			r.traceGet("get", o, k, v)
			return v
		}
		k := r.toPropertyKey(key)
		if !key.IsNumber() {
			var c propCache // (compiled code finds it in the shared cache)
			return r.getFieldCached(o, k, objVal(o), &c)
		}
		return r.get(o, k, obj)
	}
	if obj.IsString() && key.IsNumber() {
		s := obj.str()
		if i := int(key.num()); float64(i) == key.num() && i >= 0 && i < s.Len() {
			return strVal(r.charString(s.At(i)))
		}
	}
	if obj.IsNullish() {
		// ToObject(base) throws before the key is converted
		panic(r.newTypeError("Cannot read properties of %s (reading '%s')", r.typeofString(obj), r.keyForMessage(key)))
	}
	return r.getV(obj, r.toPropertyKey(key))
}

// putField implements obj.key = v.
func (r *Runtime) putField(obj Value, key Atom, v Value, strict bool) {
	if obj.IsObject() {
		o := obj.obj()
		if !r.set(o, key, v, obj) && strict {
			r.throwReadOnly(o, key)
		}
		return
	}
	r.putPrimitive(obj, key, v, strict)
}

func (r *Runtime) throwReadOnly(o *Object, key Atom) {
	panic(r.setFailure(o, key))
}

// keyDesc renders a property key the way V8's messages do.
func (r *Runtime) keyDesc(key Atom) string {
	if r.atoms.isSymbol(key) {
		return r.symbolDescriptiveString(r.atoms.symbol(key))
	}
	return r.atoms.goString(key)
}

// setFailure is V8's TypeError for a failed strict-mode [[Set]] of key on
// o: a read-only data property, a getter without a setter, or a new
// property on a non-extensible object.
func (r *Runtime) setFailure(o *Object, key Atom) *Exception {
	k := r.keyDesc(key)
	if o.class == classProxy {
		return r.newTypeError("'set' on proxy: trap returned falsish for property '%s'", k)
	}
	for p, depth := o, 0; p != nil && depth < 100; p, depth = p.proto, depth+1 {
		if p.isExotic() && p.class == classProxy {
			break
		}
		d, ok := r.getOwnProperty(p, key)
		if !ok {
			continue
		}
		if d.isAccessor() {
			return r.newTypeError("Cannot set property %s of %s which has only a getter", k, r.noSideEffectsToString(objVal(o)))
		}
		if !d.Writable {
			kind := "object"
			if o.flags&objCallable != 0 {
				kind = "function"
			}
			return r.newTypeError("Cannot assign to read only property '%s' of %s '%s'", k, kind, r.noSideEffectsToString(objVal(o)))
		}
		break
	}
	if !r.isExtensible(o) {
		return r.newTypeError("Cannot add property %s, object is not extensible", k)
	}
	return r.newTypeError("Cannot assign to read only property '%s' of object '%s'", k, r.noSideEffectsToString(objVal(o)))
}

func (r *Runtime) putPrimitive(obj Value, key Atom, v Value, strict bool) {
	if obj.IsNullish() {
		panic(r.newTypeError("Cannot set properties of %s (setting '%s')", r.typeofString(obj), r.atoms.goString(key)))
	}
	proto := r.toObject(obj)
	ok := r.set(proto, key, v, obj)
	if !ok && strict {
		panic(r.newTypeError("cannot create property '%s' on %s", r.atoms.goString(key), r.typeofString(obj)))
	}
}

// putElem implements obj[key] = v.
func (r *Runtime) putElem(obj, key, v Value, strict bool) {
	if obj.IsObject() {
		o := obj.obj()
		if a := o.dense(); key.IsNumber() && a != nil && !o.isExotic() {
			if i := int(key.num()); float64(i) == key.num() && i >= 0 && i < len(a.arr) && !a.arr[i].isEmpty() {
				a.arr[i] = v
				return
			}
		}
		if key.IsNumber() && o.class == classTypedArray {
			if r.typedArraySetNumeric(o, key.num(), v) {
				return
			}
		}
		k := r.toPropertyKey(key)
		if !key.IsNumber() && !o.shape.dict {
			var c propCache // (as getElem)
			r.putFieldCached(o, k, v, strict, &c)
			return
		}
		if !r.set(o, k, v, obj) && strict {
			r.throwReadOnly(o, k)
		}
		return
	}
	if obj.IsNullish() {
		panic(r.newTypeError("Cannot set properties of %s (setting '%s')", r.typeofString(obj), r.keyForMessage(key)))
	}
	r.putPrimitive(obj, r.toPropertyKey(key), v, strict)
}

// keyForMessage names a property key in an error message without calling
// user code (objects are not converted).
func (r *Runtime) keyForMessage(key Value) string {
	if key.IsObject() {
		return "[object]"
	}
	return r.atoms.goString(r.toPropertyKey(key))
}

func (r *Runtime) deleteRef(obj Value, key Atom, strict bool) bool {
	o := r.toObject(obj)
	ok := r.deleteProperty(o, key)
	if !ok && strict {
		panic(r.newTypeError("Cannot delete property '%s' of %s", r.keyDesc(key), r.noSideEffectsToString(objVal(o))))
	}
	return ok
}

func (r *Runtime) superBase(this, home Value) *Object {
	if this.isUninit() {
		panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
	}
	if !home.IsObject() {
		panic(r.newSyntaxError("'super' keyword unexpected here"))
	}
	return r.getPrototypeOf(home.obj())
}

// superObject handles immediate reads of a named super property.
func (r *Runtime) superObject(this, home Value, key Atom) *Object {
	p := r.superBase(this, home)
	if p == nil {
		panic(r.newTypeError("Cannot read properties of null (reading '%s')", r.atoms.goString(key)))
	}
	return p
}

func (r *Runtime) getSuper(this, base, key Value) Value {
	if base.IsNull() {
		panic(r.newTypeError("Cannot read properties of null (reading '%s')", r.keyForMessage(key)))
	}
	return r.get(base.obj(), r.toPropertyKey(key), this)
}

func (r *Runtime) putSuper(this, base, key, v Value, strict bool) {
	if base.IsNull() {
		panic(r.newTypeError("Cannot set properties of null (setting '%s')", r.keyForMessage(key)))
	}
	p := base.obj()
	k := r.toPropertyKey(key)
	if !r.set(p, k, v, this) && strict {
		if t := this.Object(); t != nil {
			panic(r.setFailure(t, k))
		}
		panic(r.setFailure(p, k))
	}
}

// toPropertyKeyValue converts v to a string or symbol value.
func (r *Runtime) toPropertyKeyValue(v Value) Value {
	switch v.Kind() {
	case KindString, KindSymbol:
		return v
	case KindNumber:
		return strVal(r.numberToString(v.num()))
	}
	p := r.toPrimitive(v, hintString)
	if p.IsSymbol() {
		return p
	}
	return strVal(r.toString(p))
}

// ---------------------------------------------------------------------------
// private names (§7.3.31 PrivateElementFind etc.)

// newPrivateSymbol creates a private name. The runtime's atom table keeps
// the Symbol naming the new atom for as long as the runtime lives, so the
// private name value is a copy of it: the copy carries the class's private
// methods (OpSetPrivateMethod), and those, with their realm, go away with
// the class instead of staying reachable from the table.
func (r *Runtime) newPrivateSymbol(name Atom) Value {
	s := r.atoms.newSymbol(r.atoms.toString(name))
	s.private = true
	pn := *s
	return symVal(&pn)
}

func (r *Runtime) privateDesc(sym *Symbol) string {
	if sym.desc != nil {
		return sym.desc.String()
	}
	return "#<private>"
}

// privateBrandError is the TypeError for a private member access on an
// object that lacks it: V8's message in page code, but Blink's "Illegal
// invocation" in the embedder's platform code (CompileBuiltin), where a
// private field is an interface's brand check.
func (r *Runtime) privateBrandError(format string, args ...any) *Exception {
	if n := len(r.frames); n > 0 {
		if c := r.frames[n-1].code; c != nil && c.source != nil && c.source.builtin {
			return r.newTypeError("Illegal invocation")
		}
	}
	return r.newTypeError(format, args...)
}

// The inline caches of private names have own properties only. The name is
// a variable of the class, so they remember its atom too: as epoch, or as idx
// where a field is defined.

func (r *Runtime) getPrivate(obj, symv Value, c *propCache) Value {
	sym := symv.sym()
	if !obj.IsObject() {
		panic(r.privateBrandError("Cannot read private member %s from an object whose class did not declare it", r.privateDesc(sym)))
	}
	o := obj.obj()
	i := o.shape.find(sym.atom)
	if i < 0 {
		panic(r.privateBrandError("Cannot read private member %s from an object whose class did not declare it", r.privateDesc(sym)))
	}
	v := o.slots[i]
	if v.isAccessor() {
		g := v.accessor().get
		if g == nil {
			panic(r.newTypeError("'%s' was defined without a getter", r.privateDesc(sym)))
		}
		return r.callObj(g, obj, nil)
	}
	r.cachePrivate(o, sym, i, c, 0)
	return v
}

func (r *Runtime) cachePrivate(o *Object, sym *Symbol, i int, c *propCache, how uint64) {
	if s := o.shape; s.cacheable() {
		s.ownCached = s.dict
		*c = propCache{shape: s, idx: int32(i), epoch: uint32(sym.atom)}
		r.share(c, sharedKey(sym.atom, how))
	}
}

func (r *Runtime) putPrivate(obj, symv, v Value, c *propCache) {
	sym := symv.sym()
	if !obj.IsObject() {
		panic(r.privateBrandError("Cannot write private member %s to an object whose class did not declare it", r.privateDesc(sym)))
	}
	o := obj.obj()
	i := o.shape.find(sym.atom)
	if i < 0 {
		panic(r.privateBrandError("Cannot write private member %s to an object whose class did not declare it", r.privateDesc(sym)))
	}
	cur := o.slots[i]
	if cur.isAccessor() {
		s := cur.accessor().set
		if s == nil {
			panic(r.newTypeError("'%s' was defined without a setter", r.privateDesc(sym)))
		}
		r.callObj(s, obj, []Value{v})
		return
	}
	if o.shape.entries[i].flags&propWritable == 0 {
		panic(r.newTypeError("cannot assign to private method %s", r.privateDesc(sym)))
	}
	o.slots[i] = v
	r.cachePrivate(o, sym, i, c, sharedPut)
}

func (r *Runtime) definePrivateField(obj, symv, v Value, c *propCache) {
	sym := symv.sym()
	if !obj.IsObject() {
		panic(r.newTypeError("not an object"))
	}
	o := obj.obj()
	if o.shape.find(sym.atom) >= 0 {
		panic(r.newTypeError("private field %s already defined", r.privateDesc(sym)))
	}
	if r.addCached(o, sym.atom, v, propWritable, c) {
		c.idx = int32(sym.atom)
	}
}

// addCached is addProp for an instruction that defines a field: c is its
// inline cache. It reports whether it filled that.
func (r *Runtime) addCached(o *Object, key Atom, v Value, flags propFlags, c *propCache) bool {
	s := o.shape
	r.addNamed(o, key, v, flags)
	if o.shape.dict || o.isExotic() {
		return false
	}
	r.remember(c, propCache{shape: s, proto: o.proto, next: o.shape, epoch: r.protoEpoch}, sharedKey(key, sharedDefine))
	return true
}

// installPrivateMethods adds the private methods/accessors of a private name
// to obj (PrivateMethodOrAccessorAdd).
func (r *Runtime) installPrivateMethods(obj, symv Value, c *propCache) {
	sym := symv.sym()
	o := obj.obj()
	if o.shape.find(sym.atom) >= 0 {
		panic(r.newTypeError("private method %s already defined", r.privateDesc(sym)))
	}
	flags := propFlags(0)
	if sym.member.isAccessor() {
		flags = propAccessor
	}
	if r.addCached(o, sym.atom, sym.member, flags, c) {
		c.idx = int32(sym.atom)
	}
}

func (r *Runtime) hasPrivate(symv, obj Value) Value {
	if !obj.IsObject() {
		panic(r.newTypeError("Cannot use 'in' operator to search for '%s' in %s", r.privateDesc(symv.sym()), r.noSideEffectsToString(obj)))
	}
	return Bool(obj.obj().shape.find(symv.sym().atom) >= 0)
}

// ---------------------------------------------------------------------------
// literal helpers

// defineField performs OpDefineField: the field of a literal or class. c is
// its inline cache.
func (r *Runtime) defineField(o *Object, key Atom, v Value, c *propCache) {
	if !o.isExotic() && o.flags&(objFastArray|objExtensible) == objExtensible && !key.isIndex() {
		if i := o.shape.find(key); i < 0 {
			r.addCached(o, key, v, propDefault, c)
			return
		}
	}
	r.createDataPropertyOrThrow(o, key, v)
}

func methodPrefix(flags int) string {
	switch flags & mdKindMask {
	case mdGetter:
		return "get"
	case mdSetter:
		return "set"
	}
	return ""
}

// defineMethod defines a method / accessor on obj (object literals and
// classes) and sets its [[HomeObject]].
func (r *Runtime) defineMethod(obj *Object, key Atom, fn *Object, flags int) {
	if c := fn.closure(); c != nil {
		c.home = obj
	}
	enum := flags&mdEnumerable != 0 || flags&mdIDL != 0 && !r.atoms.isSymbol(key)
	if !obj.isExotic() && obj.flags&objExtensible != 0 && obj.class != classArray && !key.isIndex() && obj.shape.find(key) < 0 {
		f := propConfigurable
		if enum {
			f |= propEnumerable
		}
		switch flags & mdKindMask {
		case mdMethod:
			r.addProp(obj, key, objVal(fn), f|propWritable)
		case mdGetter:
			r.addProp(obj, key, accessorVal(&accessor{get: fn}), f|propAccessor)
		case mdSetter:
			r.addProp(obj, key, accessorVal(&accessor{set: fn}), f|propAccessor)
		}
		return
	}
	switch flags & mdKindMask {
	case mdMethod:
		d := PropertyDescriptor{Value: objVal(fn), Writable: true, Enumerable: enum, Configurable: true,
			HasValue: true, HasWritable: true, HasEnumerable: true, HasConfigurable: true}
		r.definePropertyOrThrow(obj, key, &d)
	case mdGetter:
		d := PropertyDescriptor{Getter: objVal(fn), HasGet: true, Enumerable: enum, Configurable: true, HasEnumerable: true, HasConfigurable: true}
		r.definePropertyOrThrow(obj, key, &d)
	case mdSetter:
		d := PropertyDescriptor{Setter: objVal(fn), HasSet: true, Enumerable: enum, Configurable: true, HasEnumerable: true, HasConfigurable: true}
		r.definePropertyOrThrow(obj, key, &d)
	}
}

// copyDataProperties implements §7.3.25 CopyDataProperties.
func (r *Runtime) copyDataProperties(target *Object, src Value, excluded []Value) {
	if src.IsNullish() {
		return
	}
	from := r.toObject(src)
	var excl []Atom
	for _, e := range excluded {
		excl = append(excl, r.toPropertyKey(e))
	}
	if from.hasPlainData() {
		s := from.shape
		if len(excl) == 0 && !s.dict && target.shape == r.rootShape && target.class == classObject &&
			!target.isExotic() && target.flags&(objExtensible|objIsProto) == objExtensible && s.allDefault() {
			// a copy: it has the layout of its source
			target.shape, target.slots = s, append(target.slots[:0], from.slots...)
			return
		}
		for i, e := range s.entries {
			if e.flags&propEnumerable != 0 && !slices.Contains(excl, e.key) {
				r.createDataProperty(target, e.key, from.slots[i])
			}
		}
		return
	}
	if a := from.dense(); a != nil && !from.isExotic() && len(excl) == 0 {
		for i, v := range a.arr {
			if !v.isEmpty() {
				r.createDataProperty(target, indexAtom(uint32(i)), v)
			}
		}
	}
	keys := r.ownPropertyKeys(from)
outer:
	for _, k := range keys {
		for _, e := range excl {
			if e == k {
				continue outer
			}
		}
		if !from.isExotic() && from.flags&objFastArray != 0 && len(excl) == 0 && k.isIndex() {
			continue
		}
		d, ok := r.getOwnProperty(from, k)
		if ok && d.Enumerable {
			r.createDataProperty(target, k, r.get(from, k, objVal(from)))
		}
	}
}

// hasPlainData reports whether all own properties of o are data properties
// in its slots, none of them an array index: they can be read without running
// code.
func (o *Object) hasPlainData() bool {
	if o.class != classObject || o.isExotic() || o.hclass() != nil || o.shape.hasIndex {
		return false
	}
	for i := range o.slots {
		if k := o.slots[i].Kind(); k == kindAccessor || k == kindLazy {
			return false
		}
	}
	return true
}

// assignProp is a step of Object.assign: to[k] = from[k], if from has k.
func (r *Runtime) assignProp(to, from *Object, k Atom) {
	d, ok := r.getOwnProperty(from, k)
	if ok && d.Enumerable {
		if v := r.get(from, k, objVal(from)); !r.set(to, k, v, objVal(to)) {
			r.throwReadOnly(to, k)
		}
	}
}

// hasSymbolKey reports whether a key is a symbol: those are listed after the
// strings, whatever their place.
func (r *Runtime) hasSymbolKey(s *Shape) bool {
	for i := range s.entries {
		if r.atoms.isSymbol(s.entries[i].key) {
			return true
		}
	}
	return false
}

// allDefault reports whether all properties are writable, enumerable and
// configurable.
func (s *Shape) allDefault() bool {
	for i := range s.entries {
		if s.entries[i].flags != propDefault {
			return false
		}
	}
	return true
}

// spread appends the elements of an iterable to list, for a literal array or
// the arguments of a call. desc returns the iterable's expression as V8 names
// it.
func (r *Runtime) spread(list []Value, iterable Value, call bool, desc func() string) []Value {
	if iterable.IsObject() {
		src := iterable.obj()
		if r.isPlainArrayIteration(src) {
			// iterate without an iterator object; iterStep re-reads the
			// length each step and reads holes and sparse arrays with Get
			it := iterRecord{arr: src}
			if a := src.dense(); a != nil {
				if list = slices.Grow(list, len(a.arr)); !hasHoles(a.arr) {
					return append(list, a.arr...)
				}
			}
			for {
				v, ok := r.iterStep(&it)
				if !ok {
					return list
				}
				list = append(list, v)
			}
		}
	}
	if iterable.IsNullish() {
		if s := desc(); s != "" && call {
			panic(r.newTypeError("%s is not iterable (cannot read property %s)", s, r.safeToString(iterable)))
		} else if s != "" {
			panic(r.notIterable(iterable, s))
		}
	}
	m := r.getV(iterable, symIterator)
	if !m.isCallable() {
		if call {
			panic(r.newTypeError("Spread syntax requires ...iterable[Symbol.iterator] to be a function"))
		}
		panic(r.notIterable(iterable, desc()))
	}
	it := r.getIteratorFromMethod(iterable, m)
	for {
		v, ok := r.iterStep(it)
		if !ok {
			return list
		}
		list = append(list, v)
	}
}

// arrayToArgs converts a spread argument array to a Go slice.
func (r *Runtime) arrayToArgs(v Value) []Value {
	o := v.obj()
	if a := o.dense(); a != nil {
		args := make([]Value, len(a.arr))
		for i, x := range a.arr {
			if x.isEmpty() {
				x = Undefined
			}
			args[i] = x
		}
		return args
	}
	n := arrayLen(o)
	args := make([]Value, n)
	for i := range args {
		args[i] = r.get(o, r.indexKey(uint32(i)), v)
	}
	return args
}

func (r *Runtime) negate(v Value) Value {
	n := r.toNumeric(v)
	if n.IsNumber() {
		return Number(-n.num())
	}
	return bigVal(bigNeg(n.big()))
}

func (r *Runtime) incDec(v Value, d int) Value {
	n := r.toNumeric(v)
	if n.IsNumber() {
		return Number(n.num() + float64(d))
	}
	return bigVal(bigAddInt(n.big(), d))
}

// ---------------------------------------------------------------------------
// globals

// A globalSite remembers where the realm has a global variable: in a
// script-level let, const or class binding, or in a slot of the global
// object. (One that moved or went is noticed: the slot has another key.)
type globalSite struct {
	key Atom
	idx int32
	lex *globalLexBinding
	// shape is that of the global object with the variable at idx, if it is a
	// plain writable one: compiled code needs to look at nothing else then
	// (see dictChanged).
	shape *Shape
}

// global finds the variable key: its binding, or its slot of the global
// object, an ordinary one (-1: neither).
func (re *realm) lookupGlobal(key Atom) (*globalLexBinding, int32) {
	c := &re.globalSites[key%Atom(len(re.globalSites))]
	if c.key == key {
		if c.lex != nil {
			return c.lex, -1
		}
		if e := re.global.shape.entries; int(c.idx) < len(e) && e[c.idx].key == key {
			return nil, c.idx
		}
	}
	if b, ok := re.globalLex[key]; ok {
		*c = globalSite{key: key, lex: b}
		return b, -1
	}
	if !re.global.isExotic() {
		s := re.global.shape
		if i := s.find(key); i >= 0 {
			*c = globalSite{key: key, idx: int32(i)}
			if s.entries[i].flags&(propAccessor|propWritable) == propWritable && !re.global.slots[i].isLazy() && s.cacheable() {
				c.shape, s.ownCached = s, s.dict
			}
			return nil, int32(i)
		}
	}
	return nil, -1
}

func (r *Runtime) getGlobal(key Atom, typeofMode bool) Value {
	b, i := r.lookupGlobal(key)
	if b != nil {
		if b.v.isUninit() {
			r.throwUninit(int32(key))
		}
		return b.v
	}
	g := r.global
	if i >= 0 {
		v := g.slots[i]
		if v.isLazy() {
			v, _ = r.resolveSlot(g, key, int(i))
		}
		if v.isAccessor() {
			if get := v.accessor().get; get != nil {
				return r.callObj(get, objVal(g), nil)
			}
			return Undefined
		}
		return v
	}
	if r.hasProperty(g, key) {
		return r.get(g, key, objVal(g))
	}
	if typeofMode {
		return Undefined
	}
	panic(r.newReferenceError("%s is not defined", r.atoms.goString(key)))
}

// putGlobal assigns a global binding. mode: 0 sloppy, 1 strict, 2 lexical
// initialization.
func (r *Runtime) putGlobal(key Atom, v Value, mode int32) {
	b, i := r.lookupGlobal(key)
	if b != nil {
		if mode != 2 {
			if b.v.isUninit() {
				r.throwUninit(int32(key))
			}
			if b.isConst {
				panic(r.newTypeError("Assignment to constant variable."))
			}
		}
		b.v = v
		return
	}
	g := r.global
	if i >= 0 && g.shape.entries[i].flags&(propAccessor|propWritable) == propWritable {
		g.slots[i] = v
		return
	}
	if mode == 1 && !r.hasProperty(g, key) {
		panic(r.newReferenceError("%s is not defined", r.atoms.goString(key)))
	}
	if !r.set(g, key, v, objVal(g)) && mode == 1 {
		panic(r.setFailure(g, key))
	}
}

func (r *Runtime) deleteGlobalVar(key Atom) bool {
	if _, ok := r.globalLex[key]; ok {
		return false
	}
	ok := r.deleteProperty(r.global, key)
	if ok {
		delete(r.globalVar, key)
	}
	return ok
}

// globalDeclInstantiation implements §16.1.7 GlobalDeclarationInstantiation
// (and the global part of §19.2.1.3 EvalDeclarationInstantiation).
func (r *Runtime) globalDeclInstantiation(gd *globalDecl, regs []Value) {
	g := r.global
	shadowsProperty := false
	for _, name := range gd.lexical {
		if r.globalVar[name] {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
		}
		if _, ok := r.globalLex[name]; ok {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
		}
		if d, ok := r.getOwnProperty(g, name); ok {
			if !d.Configurable {
				panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
			}
			shadowsProperty = true
		}
	}
	check := func(name Atom) {
		if _, ok := r.globalLex[name]; ok {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
		}
	}
	for _, name := range gd.vars {
		check(name)
	}
	for _, name := range gd.funcs {
		check(name)
		d, ok := r.getOwnProperty(g, name)
		if !ok {
			if !r.isExtensible(g) {
				panic(r.newTypeError("cannot define variable '%s'", r.atoms.goString(name)))
			}
		} else if !d.Configurable && !(d.isData() && d.Writable && d.Enumerable) {
			panic(r.newTypeError("cannot define variable '%s'", r.atoms.goString(name)))
		}
	}
	// Check every required var before creating any bindings. An inherited
	// property is not enough when the global object is non-extensible.
	if len(gd.vars) > 0 && !r.isExtensible(g) {
		for _, name := range gd.vars {
			if !r.hasOwnProperty(g, name) {
				panic(r.newTypeError("cannot define variable '%s'", r.atoms.goString(name)))
			}
		}
	}
	for _, name := range gd.funcs {
		d, ok := r.getOwnProperty(g, name)
		if !ok || d.Configurable {
			nd := PropertyDescriptor{Value: Undefined, Writable: true, Enumerable: true, Configurable: gd.isEval,
				HasValue: true, HasWritable: true, HasEnumerable: true, HasConfigurable: true}
			if ok {
				nd.Value = d.Value
			}
			r.definePropertyOrThrow(g, name, &nd)
		}
		if !gd.isEval {
			r.globalVar[name] = true
		}
	}
	declareVar := func(name Atom) {
		if !r.hasOwnProperty(g, name) {
			nd := PropertyDescriptor{Value: Undefined, Writable: true, Enumerable: true, Configurable: gd.isEval,
				HasValue: true, HasWritable: true, HasEnumerable: true, HasConfigurable: true}
			r.definePropertyOrThrow(g, name, &nd)
		}
		if !gd.isEval {
			r.globalVar[name] = true
		}
	}
	// Annex B only creates the extra var if CanDeclareGlobalVar succeeds.
	for i, name := range gd.annexB {
		allowed := r.globalLex[name] == nil && (r.isExtensible(g) || r.hasOwnProperty(g, name))
		regs[gd.annexBase+i] = Bool(allowed)
		if allowed {
			declareVar(name)
		}
	}
	for _, name := range gd.vars {
		declareVar(name)
	}
	if shadowsProperty {
		// Optimized global loads can guard on the object's shape alone.
		// Retire that shape when a lexical binding hides an own property.
		r.makeDict(g)
	}
	for i, name := range gd.lexical {
		b := &globalLexBinding{v: uninit, isConst: gd.consts[i]}
		r.globalLex[name] = b
		r.globalSites[name%Atom(len(r.globalSites))] = globalSite{key: name, lex: b} // it hides a property of the global object
	}
}

// with-statement / eval variable object binding lookup (§9.1.1.2.1).
func (r *Runtime) withHas(o *Object, key Atom) bool {
	if !r.hasProperty(o, key) {
		return false
	}
	if o.class == classVarObject {
		return true
	}
	u := r.get(o, symUnscopables, objVal(o))
	if u.IsObject() {
		if toBoolean(r.get(u.obj(), key, u)) {
			return false
		}
	}
	return true
}

func (r *Runtime) withGetValue(o *Object, key Atom, strict bool) Value {
	if !r.hasProperty(o, key) {
		if strict {
			panic(r.newReferenceError("%s is not defined", r.atoms.goString(key)))
		}
		return Undefined
	}
	return r.get(o, key, objVal(o))
}

// ---------------------------------------------------------------------------
// closures & classes

// makeClosure instantiates a nested function (OpClosure).
func (r *Runtime) makeClosure(fr *frame, idx int) *Object {
	fc := fr.code.funcs[idx]
	co := newClosureObject(len(fc.captures))
	cells := co.closure.cells
	for i, cp := range fc.captures {
		if cp.fromCell {
			c := fr.cells[cp.idx]
			if c == nil {
				c = &Cell{v: uninit}
				fr.cells[cp.idx] = c
			}
			cells[i] = c
		} else {
			cells[i] = fr.clo.cells[cp.idx]
		}
	}
	return r.initClosure(co, fc, fr.inst.child(fr.code, idx))
}

// createClass implements the core of §15.7.14 ClassDefinitionEvaluation.
func (r *Runtime) createClass(idx int, fr *frame, hasHeritage bool, heritage Value) (*Object, *Object) {
	protoParent := r.objectProto
	ctorParent := r.functionProto
	if hasHeritage {
		if heritage.IsNull() {
			protoParent = nil
		} else {
			if !heritage.IsObject() || heritage.obj().flags&objConstructor == 0 {
				panic(r.newTypeError("parent class must be a constructor"))
			}
			pp := r.get(heritage.obj(), atomPrototype, heritage)
			if pp.IsObject() {
				protoParent = pp.obj()
			} else if pp.IsNull() {
				protoParent = nil
			} else {
				panic(r.newTypeError("parent prototype must be an object or null"))
			}
			ctorParent = heritage.obj()
		}
	}
	proto := r.newObjectProto(protoParent, classObject)
	ctor := r.makeClosure(fr, idx)
	ctor.proto = ctorParent
	ctor.flags |= objConstructor | objClassCtor
	c := ctor.closure()
	c.home = proto
	r.addProp(ctor, atomPrototype, objVal(proto), 0)
	r.addProp(proto, atomConstructor, objVal(ctor), propHidden)
	return ctor, proto
}

// superCall implements SuperCall evaluation (§13.3.7.1).
func (r *Runtime) superCall(parent, newTarget Value, args []Value) Value {
	if !parent.IsObject() || parent.obj().flags&objConstructor == 0 {
		panic(r.newTypeError("parent class must be a constructor"))
	}
	if !newTarget.IsObject() {
		panic(r.newSyntaxError("'super' keyword unexpected here"))
	}
	return r.construct(parent.obj(), args, newTarget.obj())
}

// ---------------------------------------------------------------------------
// arguments objects (§10.4.4)

type argumentsData struct {
	cells []*Cell // mapped parameter cells (nil entries are unmapped)
}

// mappedArguments is a mapped arguments object with what it refers to.
type mappedArguments struct {
	arrayObject
	x     objExt
	data  argumentsData
	slots [3]Value
	small [2]*Cell
}

func (r *Runtime) createArguments(fr *frame, mapped bool) *Object {
	if mapped {
		if r.argumentsShape == nil {
			o := &Object{shape: r.rootShape}
			r.addProp(o, atomLength, Undefined, propHidden)
			r.addProp(o, symIterator, Undefined, propHidden)
			r.addProp(o, atomCallee, Undefined, propHidden)
			r.argumentsShape = o.shape
		}
		var pc []int
		if x := fr.code.extra; x != nil {
			pc = x.paramCells[:min(len(fr.args), len(x.paramCells))]
		}
		for len(pc) > 0 && pc[len(pc)-1] < 0 {
			pc = pc[:len(pc)-1]
		}
		slots := [3]Value{Number(float64(len(fr.args))), objVal(r.arrayProtoValues), objVal(fr.fnObj)}
		o := Object{shape: r.argumentsShape, proto: r.objectProto, class: classArguments, flags: objExtensible | objFastArray}
		if len(pc) == 0 {
			// A forwarding function often declares no parameters. It has
			// the ordinary callee property but no indices that can alias
			// a parameter. Keep its slots and elements in one allocation.
			a, buf := objectWith[arrayObject](len(slots) + len(fr.args))
			a.Object = o
			a.slots, a.arr = buf[:3:3], buf[3:]
			copy(a.slots, slots[:])
			copy(a.arr, fr.args)
			return &a.Object
		}
		m, vals := objectWith[mappedArguments](len(fr.args))
		m.Object, m.arr, m.slots = o, vals, slots
		copy(vals, fr.args)
		m.Object.flags |= objExotic
		m.Object.slots, m.ext = m.slots[:], &m.x
		m.x = objExt{internal: &m.data, exotic: argumentsExotic{}}
		if len(pc) <= len(m.small) {
			m.data.cells = m.small[:len(pc)]
		} else {
			m.data.cells = make([]*Cell, len(pc))
		}
		for i, cell := range pc {
			if cell >= 0 {
				m.data.cells[i] = fr.cells[cell]
			}
		}
		return &m.Object
	}
	vals := make([]Value, len(fr.args))
	copy(vals, fr.args)
	a := &arrayObject{arr: vals}
	o := &a.Object
	*o = Object{shape: r.rootShape, proto: r.objectProto, class: classArguments, flags: objExtensible | objFastArray}
	r.addProp(o, atomLength, Number(float64(len(vals))), propHidden)
	r.addProp(o, symIterator, objVal(r.arrayProtoValues), propHidden)
	acc := accessorVal(&accessor{get: r.throwTypeErrorFn, set: r.throwTypeErrorFn})
	r.addProp(o, atomCallee, acc, propAccessor)
	return o
}

// getArgument is arguments[key] in a function that doesn't make that object.
// If it would be mapped, its parameters are in their registers.
func (r *Runtime) getArgument(fr *frame, key Value, mapped bool) Value {
	if key.IsNumber() {
		n := key.num()
		if i := int(n); float64(i) == n && i >= 0 && i < 1<<30 {
			switch o := r.objectProto; {
			case i >= len(fr.args):
				if !o.shape.hasIndex {
					return Undefined
				}
			case mapped && i < int(fr.code.nparams):
				return fr.regs[i]
			default:
				return fr.args[i]
			}
		}
	}
	o := r.createArguments(fr, mapped)
	if mapped {
		elems := o.elements()
		copy(elems, fr.regs[:min(int(fr.code.nparams), len(elems))])
	}
	return r.getElem(objVal(o), key)
}

// argumentsExotic implements the mapped arguments exotic object.
type argumentsExotic struct{ baseExotic }

func (argumentsExotic) mappedCell(o *Object, key Atom) *Cell {
	if !key.isIndex() {
		return nil
	}
	ad := o.internal().(*argumentsData)
	i := int(key.index())
	if i < len(ad.cells) {
		return ad.cells[i]
	}
	return nil
}

func (argumentsExotic) unmap(o *Object, key Atom) {
	ad := o.internal().(*argumentsData)
	ad.cells[key.index()] = nil
}

func (e argumentsExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	d, ok := r.ordinaryGetOwnProperty(o, key)
	if !ok {
		return d, false
	}
	if c := e.mappedCell(o, key); c != nil {
		d.Value = c.v
	}
	return d, true
}

func (e argumentsExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	c := e.mappedCell(o, key)
	nd := *d
	if c != nil && d.isData() && !d.HasValue && d.HasWritable && !d.Writable {
		nd.Value = c.v
		nd.HasValue = true
	}
	if !r.ordinaryDefineOwnProperty(o, key, &nd) {
		return false
	}
	if c != nil {
		if d.isAccessor() {
			e.unmap(o, key)
		} else {
			if d.HasValue {
				c.v = d.Value
			}
			if d.HasWritable && !d.Writable {
				e.unmap(o, key)
			}
		}
	}
	return true
}

func (e argumentsExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	if c := e.mappedCell(o, key); c != nil {
		if _, ok := r.ordinaryGetOwnProperty(o, key); ok {
			return c.v
		}
	}
	return r.ordinaryGet(o, key, receiver)
}

func (e argumentsExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	if receiver.IsObject() && receiver.obj() == o {
		if c := e.mappedCell(o, key); c != nil {
			if d, ok := r.ordinaryGetOwnProperty(o, key); ok && d.Writable {
				c.v = v
			}
		}
	}
	return r.ordinarySet(o, key, v, receiver)
}

func (e argumentsExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	c := e.mappedCell(o, key)
	ok := r.ordinaryDelete(o, key)
	if ok && c != nil {
		e.unmap(o, key)
	}
	return ok
}

// ---------------------------------------------------------------------------
// template objects (§13.2.8.4 GetTemplateObject)

func (r *Runtime) getTemplateObject(site *templateSite) *Object {
	if o := r.templates[site]; o != nil {
		return o
	}
	cooked := make([]Value, len(site.cooked))
	copy(cooked, site.cooked)
	raw := make([]Value, len(site.raw))
	copy(raw, site.raw)
	rawObj := r.newArrayFrom(raw)
	r.freezeArray(rawObj)
	obj := r.newArrayFrom(cooked)
	r.addProp(obj, atomRaw, objVal(rawObj), 0)
	r.freezeArray(obj)
	if r.templates == nil {
		r.templates = map[*templateSite]*Object{}
	}
	r.templates[site] = obj // the realm's [[TemplateMap]]
	return obj
}

func (r *Runtime) freezeArray(o *Object) {
	r.setIntegrityLevel(o, true)
}

var _ = unsafe.Pointer(nil)
var _ = math.NaN
