//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// runJIT runs the frame that is the base-th and those that its calls put on
// top of it, until it returns or suspends (see runInner).
func (r *Runtime) runJIT(base int) (ret Value, susp bool, exc *Exception) {
	defer func() {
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
	for {
		fr := r.frames[len(r.frames)-1]
		at := int32(-1)
		if !interpret {
			at = r.jitEntry(fr)
		}
		if at < 0 {
			interpret = false
			v, susp, exc := r.runInner(fr)
			if exc == enterJIT {
				continue
			}
			if exc != nil || susp || len(r.frames)-1 == base {
				return v, susp, exc
			}
			r.jitReturn(v)
			continue
		}
		j.base, j.frame, j.target = base, fr, fr.code.jit.Load().base+uintptr(at)
		masm.Call(unsafe.Pointer(r), jitStubs.enter)
		fr = r.frames[len(r.frames)-1]
		switch j.reason {
		case exitOp:
			in := &fr.code.code[fr.pc]
			switch in.op {
			case OpCall:
				if r.jitCall(fr, in) {
					continue
				}
			case OpNew:
				if r.jitNew(fr, in) {
					continue
				}
			case OpDerivedReturn:
				v := r.derivedReturn(fr.stack[fr.sp-2], fr.stack[fr.sp-1])
				if len(r.frames)-1 == base {
					return v, false, nil
				}
				r.jitReturn(v)
				continue
			case OpInitialYield, OpYield, OpAwait, OpYieldRaw:
				return r.runInner(fr)
			}
			fr.pc, fr.sp = r.stepOp(fr, fr.sp)
		case exitReturn:
			v := j.ret
			j.ret = Undefined
			if len(r.frames)-1 == base {
				return v, false, nil
			}
			r.jitReturn(v)
		case exitFuel:
			j.fuel = jitFuel
			if r.interrupted.Load() {
				r.checkInterrupt()
			}
		case exitInterp:
			fr.inst.note(fr.code, fr.pc-1)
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
	r.jit.fuel = jitFuel
	base := fr.sp - int(in.a) - 2
	fn := fr.stack[base+1]
	if fn.k != KindObject || fn.obj().flags&(objWebCtor|objIllegalCtor|objClassCtor) != 0 {
		return false
	}
	f := fn.obj()
	c, ok := f.internal.(*closure)
	if !ok || c.realm != r.realm || c.code.isGen || c.code.isAsync {
		return false
	}
	if r.interrupted.Load() {
		r.checkInterrupt()
	}
	this := fr.stack[base]
	if !c.code.strict && !c.code.isArrow && this.k != KindObject {
		if this.IsNullish() {
			this = r.globalThis()
		} else {
			this = objVal(r.toObject(this))
		}
	}
	r.jitPush(r.newPooledFrame(f, c, this, fr.stack[base+2:fr.sp], nil))
	return true
}

// jitNew is jitCall for OpNew.
func (r *Runtime) jitNew(fr *frame, in *instr) bool {
	base := fr.sp - int(in.a) - 1
	fn := fr.stack[base]
	if fn.k != KindObject || fn.obj().flags&objConstructor == 0 {
		return false
	}
	f := fn.obj()
	c, ok := f.internal.(*closure)
	if !ok || c.realm != r.realm || c.code.isDerived {
		return false
	}
	this := objVal(r.ordinaryCreateFromConstructor(f, r.objectProto, classObject))
	nf := r.newPooledFrame(f, c, this, fr.stack[base+1:fr.sp], f)
	// (what the expression results in if the constructor returns no object)
	fr.stack[base] = this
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
}

// jitReturn ends the current frame, which returns v to the one below. That
// is at the instruction that made the call.
func (r *Runtime) jitReturn(v Value) {
	top := len(r.frames) - 1
	r.releaseFrame(r.frames[top])
	r.frames = r.frames[:top]
	fr := r.frames[top-1]
	in := &fr.code.code[fr.pc]
	base := fr.sp - int(in.a) - 2
	if in.op == OpNew {
		base++
		if v.k != KindObject {
			v = fr.stack[base]
		}
	}
	clear(fr.stack[base+1 : fr.sp])
	fr.stack[base] = v
	fr.sp = base + 1
	fr.pc++
}
