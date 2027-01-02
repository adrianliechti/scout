//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"slices"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// runJIT runs the frame that is the base-th and those that its calls put on
// top of it, until it returns or suspends (see runInner).
func (r *Runtime) runJIT(base int) (ret Value, susp bool, exc *Exception) {
	views := r.optim.viewing
	defer func() {
		r.optim.viewing = views
		if rec := recover(); rec != nil {
			if e, ok := rec.(*Exception); ok {
				exc = e
				return
			}
			panic(wrapPanic(rec))
		}
	}()
	j := &r.jit
	if j.flag == nil {
		j.flag = (*uint32)(unsafe.Pointer(&runtimeWriteBarrier))
		shade := gcWriteBarrier2
		j.shade = **(**uintptr)(unsafe.Pointer(&shade))
	}
	interpret := false
	// the jitExit that the code of the frame left with, unless code has been
	// entered since
	var exit *jitExit
	var left *frame
	replaced := jitReplaced.Load()
	var enter uintptr // where optimized code goes on
	// A host call enters through run, bypassing jitPush and the compiled
	// call stub. Honor requests to watch the next call and enter only the
	// optimized code belonging to this instance, never a shared jitAt.
	if fr := r.frames[base]; len(r.frames) == base+1 && fr.pc == 0 && fr.opt == 0 && fr.gen == nil && fr.inst.opt != nil {
		r.calledOptimizing(fr)
		if c := fr.inst.opt.codes[0]; c != nil && r.optim.watching == 0 {
			enter = c.entry
		}
	}
	for {
		r.optim.viewing = views
		if r.optim.watching > 0 && enter == 0 && r.frames[len(r.frames)-1].opt == 0 {
			if v, done := r.watchRun(base); done {
				return v, false, nil
			}
			exit = nil
		}
		fr := r.frames[len(r.frames)-1]
		if n := jitReplaced.Load(); n != replaced { // (perhaps by better code)
			if replaced = n; fr.opt == 0 {
				exit = nil
			}
		}
		if enter != 0 {
			j.target, enter = enter, 0
		} else if fr.opt != 0 {
			// Go has performed an instruction, or returned from a call.
			if exit == nil || fr != left {
				exit = *(**jitExit)(unsafe.Pointer(&fr.ret))
				exit = (*jitExit)(unsafe.Add(unsafe.Pointer(exit), -exitSize))
			}
			j.target = uintptr(unsafe.Pointer(&exit.next)) + uintptr(exit.next)
		} else if exit != nil && fr == left && fr.pc == int(exit.pc)+1 && exit.next != 0 && !j.off && Trace == nil {
			j.target = uintptr(unsafe.Pointer(&exit.next)) + uintptr(exit.next)
		} else {
			j.target = 0
			if !interpret {
				j.target = r.jitEntry(fr)
			}
			if j.target == 0 {
				interpret = false
				v, susp, exc := r.runInner(fr)
				if exc == enterJIT {
					continue
				}
				if exc != nil || len(r.frames)-1 == base {
					return v, susp, exc
				}
				if susp {
					if v, susp = r.stepOut(base, v, yielded(r.frames[len(r.frames)-1])); susp {
						return v, true, nil
					}
				} else {
					r.jitReturn(v)
				}
				continue
			}
		}
		exit = nil
		j.base, j.frame = base, fr
		masm.Call(unsafe.Pointer(r), jitStubs.enter)
		fr = r.frames[len(r.frames)-1]
		// what needs little of Go comes first
	again:
		switch j.reason {
		case exitMath:
			j.frame, j.x = fr, intrinsic(j.math).compute(j.x, j.y)
			masm.Call(unsafe.Pointer(r), jitStubs.enter)
			fr = r.frames[len(r.frames)-1]
			goto again
		case exitNative:
			exit, left = *(**jitExit)(unsafe.Pointer(&j.exit)), fr
			if !r.callDirect(fr, exit) {
				j.reason = exitOp
				break
			}
			if exit.next == 0 || r.optim.watching > 0 || jitReplaced.Load() != replaced || j.off || Trace != nil {
				continue
			}
			j.target = uintptr(unsafe.Pointer(&exit.next)) + uintptr(exit.next)
			j.base, j.frame, exit = base, fr, nil
			masm.Call(unsafe.Pointer(r), jitStubs.enter)
			fr = r.frames[len(r.frames)-1]
			goto again
		}
		switch j.reason {
		case exitOp:
			exit, left = *(**jitExit)(unsafe.Pointer(&j.exit)), fr
			fr.pc, fr.sp = int(exit.pc), int(exit.sp)
			if exit.inl != 0 {
				fr.inl, fr.pc = exit.inl, r.optimized(fr).pcAt(exit.inl)
				fr = r.inPlace(fr)
			}
			in := &exit.in
			switch in.op {
			case OpCall:
				if r.jitCall(fr, in) {
					continue
				}
			case OpNew:
				if r.jitNew(fr, in) {
					continue
				}
			case OpSuperCall, OpApply, OpCallSpread:
				if r.jitSuper(fr, in) {
					continue
				}
			case OpDerivedReturn:
				v := derivedResult(fr.stack[fr.sp-2], fr.stack[fr.sp-1])
				if len(r.frames)-1 == base {
					return v, false, nil
				}
				r.jitReturn(v)
				continue
			case OpClosure:
				r.closuresAhead(fr, int(in.a))
			case OpNewCell:
				r.cellsAhead(int(in.c) + 1)
			case OpCopyCell:
				r.cellsAhead(1)
			case OpObject, OpObjectLit, OpArray:
				r.objectsAhead(int(in.a), in.op == OpArray)
			case OpRestArgs:
				r.objectsAhead(max(0, len(fr.args)-int(in.a)), true)
			case OpInitialYield, OpYield, OpAwait, OpYieldRaw: // (as runInner)
				v := Undefined
				if in.op != OpInitialYield {
					fr.sp--
					v = fr.stack[fr.sp]
				}
				fr.pc++
				fr.suspendOp = in.op
				if in.op == OpYieldRaw && in.a != 0 {
					fr.suspendOp = opYieldRawAsync
				}
				if len(r.frames)-1 != base {
					if v, susp = r.stepOut(base, v, yielded(fr)); !susp {
						continue
					}
				}
				return v, true, nil
			case OpGetField, OpGetField2, OpPutField:
				// (the call of an accessor, which may be to see what is hot)
				if j.fuel < 0 && left.ret == uintptr(unsafe.Pointer(exit))+uintptr(exitSize) {
					if nf := r.pushAccessor(fr, in, false); nf != nil {
						r.jitRefuel()
						r.sample(nf, true)
						continue
					}
				}
			case OpIterNext, OpYieldStar:
				if left.opt != 0 { // (for when the generator has yielded)
					fr.ret = uintptr(unsafe.Pointer(exit)) + uintptr(exitSize)
				}
				if r.stepInto(fr, in) {
					continue
				}
			}
			fr.pc, fr.sp = r.stepOp(fr, in, fr.sp)
			if in.op == OpCall && in.c == callOfCall {
				fr.sp--
				fr.stack[fr.sp-1], fr.stack[fr.sp] = fr.stack[fr.sp], Undefined
			}
			if fr.inst.news && !fr.inPlace && fr.code.jit.Load().gaveUp.Add(1)%50 == 0 {
				r.jitCompile(fr)
			}
		case exitReturn:
			v := j.ret
			j.ret = Undefined
			if len(r.frames)-1 == base {
				return v, false, nil
			}
			r.jitReturn(v)
		case exitMachine:
			r.finishMachine()
		case exitFuel:
			j.fuel = optFuel
			if r.interrupted.Load() {
				r.checkInterrupt()
			}
			enter = r.sample(fr, false)
		case exitPoll:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			j.fuel = optFuel
			fr.pc = int(rec.id)
			if r.interrupted.Load() {
				r.checkInterrupt()
			}
			r.installOptimized()
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitRoom:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			(*Object)(r.optim.ptrs[rec.id]).dense().makeRoom(1)
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitCollection:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			r.collectionHelp(rec.id)
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitNew:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			j.got = unsafe.Pointer(r.make(r.optimized(fr).objects[rec.id]))
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitJoin:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			j.got = unsafe.Pointer(r.joinHelp(rec.id))
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitFlat:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			r.flatHelp(rec.id)
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitTries:
			rec := *(**optRecord)(unsafe.Pointer(&j.exit))
			fr.tries = slices.Grow(fr.tries, 1)
			enter = uintptr(unsafe.Pointer(&rec.next)) + uintptr(rec.next)
		case exitGaveUp:
			r.gaveUp(fr, *(**optRecord)(unsafe.Pointer(&j.exit)))
			interpret = true
		case exitGrow:
			enter = r.growFrame(fr, int(j.loop), j.exit)
		case exitReturned:
			v := j.ret
			j.ret = Undefined
			r.jitResult(v)
		case exitGuess:
			fr.code.noteLoop(j.loop)
			if slices.Contains(fr.code.jit.Load().guessed, j.loop) { // (not older code)
				r.jitCompile(fr)
			}
			interpret = true
		case exitInterp:
			fr.inst.noteResult(fr.code, fr.pc-1)
			jc := fr.code.jit.Load()
			if n := jc.gaveUp.Add(1); n%10 == 0 {
				r.jitCompile(fr)
			}
			interpret = true
		}
	}
}

// jitCall performs the call at fr.pc by pushing the frame of the function,
// if it has one. Compiled code does that itself for functions that have
// been compiled.
func (r *Runtime) jitCall(fr *frame, in *instr) bool {
	sample := r.jitRefuel()
	if sample && !fr.inPlace {
		r.jitSites(fr)
	}
	if r.interrupted.Load() { // (a loop that calls would not get to exitFuel)
		r.checkInterrupt()
	}
	base := fr.sp - int(in.a) - 2
	fn := fr.stack[base+1]
	if !fn.IsObject() || fn.obj().flags&(objWebCtor|objIllegalCtor|objClassCtor) != 0 {
		return false
	}
	f := fn.obj()
	this, args := fr.stack[base], fr.stack[base+2:fr.sp]
	c := f.closure()
	if c == nil {
		nf := f.native()
		if nf == nil || nf.realm != r.realm || Trace != nil {
			return false
		}
		if nf.host != nil {
			if !r.callFast(nf, this, args) {
				return false
			}
			clear(fr.stack[base:fr.sp])
			fr.stack[base] = Undefined
			fr.sp = base + 1
			fr.pc++
			return true
		}
		if nf.fn == nil {
			return false
		}
		if f == r.generatorNext && in.c != callOfCall && !fr.inPlace && r.stepInto(fr, in) {
			return true
		}
		if nf.intr != 0 {
			if fr.inst.noteCall(fr.code, fr.pc, nf.intr) {
				fr.inst.news = true
			} else if fr.inst.news && !fr.inPlace && fr.code.jit.Load().gaveUp.Add(1)%50 == 0 {
				r.jitCompile(fr)
			}
		}
		// f.call(this, ...) and f.apply(this, args) are calls of f
		if (nf.intr == intrCall || nf.intr == intrApply) && this.IsObject() &&
			this.obj().flags&(objWebCtor|objIllegalCtor|objClassCtor) == 0 {
			f = this.obj()
			c = f.closure()
		}
		if c == nil {
			r.pushNativeFrame(fn.obj(), this, nil)
			var v Value
			if in.c < 0 && fn.obj() == r.regexpExecFn {
				v = r.localExec(fr, in.c, this, args)
			} else {
				v = nf.fn(r, this, args)
			}
			r.popFrame()
			clear(fr.stack[base+1 : fr.sp])
			fr.stack[base] = v
			fr.sp = base + 1
			fr.pc++
			return true
		}
		if nf.intr == intrCall {
			this, args = arg(args, 0), args[min(1, len(args)):]
		} else if list := arg(args, 1); list.IsNullish() {
			this, args = arg(args, 0), nil
		} else {
			if !list.IsObject() || list.obj().flags&objFastArray == 0 || list.obj().class != classArray || list.obj().isExotic() {
				return false
			}
			this, args = arg(args, 0), slices.Clone(list.obj().elements())
			for _, v := range args {
				if v.isEmpty() {
					return false
				}
			}
		}
	}
	if c.realm != r.realm || c.code.isGen {
		return false
	}
	if c.code.isAsync {
		v := r.callAsync(f, c, r.callThis(c, this), args)
		// Use the original call's result slot, as for a synchronous
		// return. For a compiled f.call(this, ...), it is below base.
		r.jitResult(v)
		return true
	}
	nf := r.newPooledFrame(f, c, r.callThis(c, this), args, nil)
	r.jitPush(nf)
	if sample {
		r.sample(nf, true)
	}
	return true
}

// pushAccessor calls the function of a script that the property which in
// accesses has for that, if the inline cache knows it, as compiled code does.
// It returns the frame.
func (r *Runtime) pushAccessor(fr *frame, in *instr, watched bool) *frame {
	n := 1
	if in.op == OpPutField {
		n = 2
	}
	v, c := fr.stack[fr.sp-n], &fr.inst.caches[in.b]
	if !v.IsObject() || c.shape == nil || c.shape != v.obj().shape || c.holder == nil || c.proto != v.obj().proto || c.epoch != r.protoEpoch {
		return nil
	}
	at := access{holder: c.holder, idx: c.idx}
	at.setGetter()
	call := at.call(r.realm, in)
	if call == nil || len(r.frames) >= r.maxDepth {
		return nil
	}
	if watched {
		r.watchedStep(fr, in)
	}
	if in.op == OpGetField && in.c != 0 {
		v = fr.stack[fr.sp-2]
	}
	nf := r.newPooledFrame(call.fn, call.clo, r.callThis(call.clo, v), fr.stack[fr.sp-n+1:fr.sp], nil)
	r.jitPush(nf)
	return nf
}

// jitNew is jitCall for OpNew.
func (r *Runtime) jitNew(fr *frame, in *instr) bool {
	base := fr.sp - int(in.a) - 1
	fn := fr.stack[base]
	if !fn.IsObject() || fn.obj().flags&objConstructor == 0 {
		return false
	}
	f := fn.obj()
	if f == r.arrayCtor {
		if in.a == 1 && fr.inst.noteCall(fr.code, fr.pc, intrArray) {
			fr.inst.news = true
		}
		if n := fr.stack[fr.sp-1]; in.a == 1 && n.IsNumber() && n.num() >= 0 && n.num() <= madeSlots {
			r.objectsAhead(int(n.num()), true)
		}
		return false
	}
	if seen := fr.inst.seen; seen != nil && seen[fr.pc] == uint8(intrArray) {
		seen[fr.pc], fr.inst.news = seenOther, true
	}
	c := f.closure()
	if c == nil {
		nf := f.native()
		if nf == nil || nf.ctor == nil || nf.realm != r.realm || Trace != nil {
			return false
		}
		if r.interrupted.Load() {
			r.checkInterrupt()
		}
		args := fr.stack[base+1 : fr.sp]
		if f != r.promiseCtor { // (others may keep them)
			args = slices.Clone(args)
		}
		r.pushNativeFrame(f, Undefined, f)
		v := nf.ctor(r, args, f)
		r.popFrame()
		clear(fr.stack[base+1 : fr.sp])
		fr.stack[base] = v
		fr.sp = base + 1
		fr.pc++
		return true
	}
	if c.realm != r.realm || c.code.isDerived {
		return false
	}
	this := objVal(r.takeFresh(f))
	nf := r.newPooledFrame(f, c, this, fr.stack[base+1:fr.sp], f)
	// (what the expression results in if the constructor returns no object)
	fr.stack[base] = this
	sample := r.jitRefuel()
	r.jitPush(nf)
	if sample {
		r.sample(nf, true)
	}
	return true
}

// jitRefuel gives compiled code new fuel if there is none left, and reports
// that. (If there is it goes on with that: this is how much was done since the
// last sample.)
func (r *Runtime) jitRefuel() bool {
	if r.jit.fuel >= 0 {
		return false
	}
	r.jit.fuel = optFuel
	return true
}

// callOperands returns the actual operands passed by the call stub. They
// may be above the instruction's stack, e.g. the expanded arguments of
// a spread call. The frame keeps that storage alive.
func (j *jitState) callOperands() []Value {
	return unsafe.Slice(*(**Value)(unsafe.Pointer(&j.args)), j.argc+2)
}

// callDirect performs a call that compiled code has left for with exitNative.
// This is what jitCall does, with less to look at. It returns false if that is
// to do it.
func (r *Runtime) callDirect(fr *frame, exit *jitExit) bool {
	vals := r.jit.callOperands()
	f := (*Object)(vals[1].p)
	nf := &(*nativeObject)(unsafe.Pointer(f)).fn
	// (what calls getters has another instruction)
	ordinary := exit.in.op == OpCall && exit.in.c != callOfCall || exit.in.op == OpCallSpread && exit.in.c == spreadCall
	if !ordinary || nf.realm != r.realm || r.interrupted.Load() || Trace != nil {
		return false
	}
	r.pushNativeFrame(f, vals[0], nil)
	var v Value
	if exit.in.c < 0 && exit.inl == 0 && f == r.regexpExecFn {
		v = r.localExec(fr, exit.in.c, vals[0], vals[2:])
	} else {
		v = nf.fn(r, vals[0], vals[2:])
	}
	r.popFrame()
	for i := range vals[1:] { // (not kept from the collector)
		vals[i+1].n, vals[i+1].p = 0, nil
	}
	vals[0] = v
	n := int(exit.in.a) + 1
	if exit.in.op == OpCallSpread { // (the operands are below)
		n++
		vals[0] = Undefined
		below := unsafe.Slice((*Value)(unsafe.Add(unsafe.Pointer(&vals[0]), -int(valSize)*(n+1))), n+1)
		clear(below)
		below[0] = v
	}
	if exit.inl == 0 {
		fr.pc, fr.sp = int(exit.pc)+1, int(exit.sp)-n
	}
	return true
}

// spreadNative performs the call at fr.pc with the values from base on, and
// those of list, if it is one of a function in Go.
func (r *Runtime) spreadNative(fr *frame, base int, list []Value) bool {
	this, fn := fr.stack[base], fr.stack[base+1]
	if !fn.IsObject() || fn.obj().flags&(objWebCtor|objIllegalCtor|objClassCtor) != 0 {
		return false
	}
	nf := fn.obj().native()
	if nf == nil || nf.realm != r.realm || nf.fn == nil || nf.host != nil || Trace != nil {
		return false
	}
	// (they do not keep their arguments, but may change the list)
	args := append(append(r.spreadArgs[:0], fr.stack[base+2:fr.sp-1]...), list...)
	r.spreadArgs = nil
	r.pushNativeFrame(fn.obj(), this, nil)
	v := nf.fn(r, this, args)
	r.popFrame()
	if clear(args); cap(args) <= maxSpreadArgs {
		r.spreadArgs = args
	}
	clear(fr.stack[base+1 : fr.sp])
	fr.stack[base] = v
	fr.sp = base + 1
	fr.pc++
	return true
}

// maxSpreadArgs is how many Values Runtime.spreadArgs has at most.
const maxSpreadArgs = 256

// jitSuper is jitCall for OpSuperCall, and for calls with an array of
// arguments.
func (r *Runtime) jitSuper(fr *frame, in *instr) bool {
	r.jitRefuel()
	if r.interrupted.Load() {
		r.checkInterrupt()
	}
	base, super, construct := fr.sp-int(in.a)-2, true, false
	var args []Value
	switch in.op {
	case OpSuperCall:
		if args = fr.args; in.b == 0 {
			// (the slots are cleared when the frame returns)
			args = fr.stack[base+2 : fr.sp]
		}
	case OpCallSpread:
		base--
		list := r.denseIteration(fr.stack[fr.sp-1])
		if list == nil || hasHoles(list.arr) {
			return false
		}
		super, construct = in.c == spreadSuper, in.c == spreadNew
		if in.c == spreadCall && r.spreadNative(fr, base, list.arr) {
			return true
		}
		args = slices.Concat(fr.stack[base+2:fr.sp-1], list.arr)
	case OpApply:
		base = fr.sp - 3
		if in.a == applyForward {
			if !r.canForward(fr.stack[base], fr.stack[base+1], fr.args) {
				return false
			}
			super, args = false, fr.args
			break
		}
		list := fr.stack[base+2].obj()
		if in.a != 0 && in.a != 2 || list.isExotic() || list.flags&objFastArray == 0 {
			return false
		}
		super, args = in.a == 2, list.elements()
		for i := range args {
			if args[i].isEmpty() {
				return false
			}
		}
	}
	this, fn, nt := fr.stack[base], fr.stack[base+1], (*Object)(nil)
	if in.op == OpApply && in.a == applyForward {
		this, fn = fr.stack[base+2], this
	}
	if super && !fn.IsObject() {
		return false
	}
	if super || construct {
		if fn, nt = this, fn.Object(); !fn.IsObject() || fn.obj().flags&objConstructor == 0 {
			return false
		}
	}
	if !fn.IsObject() || !super && !construct && fn.obj().flags&(objWebCtor|objIllegalCtor|objClassCtor) != 0 {
		return false
	}
	f := fn.obj()
	c := f.closure()
	if c == nil || c.realm != r.realm || !super && (c.code.isGen || c.code.isAsync) {
		return false
	}
	switch {
	case !super && !construct:
		this = r.callThis(c, this)
	case c.code.isDerived:
		this = uninit
	default:
		this = objVal(r.takeFresh(nt))
	}
	nf := r.newPooledFrame(f, c, this, args, nt)
	if nt != nil && this.IsObject() {
		fr.stack[base] = this
	}
	r.jitPush(nf)
	return true
}

// jitPush makes fr the current frame.
func (r *Runtime) jitPush(fr *frame) {
	r.pushFrame(fr)
	ci := fr.inst
	if ci.caches == nil {
		ci.caches = make([]propCache, max(1, fr.code.ncache))
	}
	if ci.calls++; ci.calls == jitCalls {
		r.jitCompile(fr)
	}
	r.calledOptimizing(fr)
}

// jitReturn ends the current frame, which returns v to the one below. That
// is at the instruction that made the call.
func (r *Runtime) jitReturn(v Value) {
	top := len(r.frames) - 1
	if r.frames[top].gen != nil {
		r.stepOut(0, v, stepDone)
		return
	}
	// Same-realm calls pushed by jitSuper skip constructClosure.
	derived := r.frames[top].code.isDerived
	r.releaseFrame(r.frames[top])
	r.frames = r.frames[:top]
	if derived {
		r.checkDerivedResult(v)
	}
	r.jitResult(v)
}

// jitResult has the current frame, which is at a call, go on with its result
// v.
func (r *Runtime) jitResult(v Value) {
	fr := r.frames[len(r.frames)-1]
	if fr.inl != 0 {
		fr = r.inPlace(fr)
	}
	in := &fr.code.code[fr.pc]
	if in.op == OpGetField || in.op == OpGetField2 { // of a getter
		if in.op == OpGetField {
			fr.sp--
		}
		if in.c != 0 {
			fr.stack[fr.sp+2] = Undefined
		}
		fr.stack[fr.sp+1] = Undefined
		fr.stack[fr.sp] = v
		fr.sp++
		fr.pc++
		return
	}
	if in.op == OpPutField { // of a setter
		clear(fr.stack[fr.sp-2 : fr.sp+3])
		fr.sp -= 2
		fr.pc++
		return
	}
	base := fr.sp - int(in.a) - 2
	made := in.op == OpNew || in.op == OpSuperCall
	switch in.op {
	case OpNew:
		base++
	case OpApply:
		base, made = fr.sp-3, in.a == 2
	case OpCallSpread:
		base, made = base-1, in.c != spreadCall
	}
	if made && !v.IsObject() {
		v = fr.stack[base]
	}
	clear(fr.stack[base+1 : fr.sp])
	fr.stack[base] = v
	fr.sp = base + 1
	fr.pc++
}
