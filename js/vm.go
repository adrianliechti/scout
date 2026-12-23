package js

import (
	"math"
	"slices"
	"unsafe"
)

// propCache is a monomorphic inline cache for named property loads.
// propCache is an inline cache for named property access. A hit requires
// the receiver's shape to match; for properties found on the prototype
// chain (holder != nil) the receiver's [[Prototype]] and the runtime's
// prototype epoch must match as well (any change to an object on a cached
// chain bumps the epoch, see protoChanged).
type propCache struct {
	shape  *Shape
	holder *Object
	proto  *Object
	// next is the shape after adding the property (put caches)
	next  *Shape
	idx   int32
	epoch uint32
}

// exec runs fr until it returns (suspended=false) or suspends at a
// yield/await (suspended=true). Uncaught exceptions propagate as panics.
func (r *Runtime) exec(fr *frame) (Value, bool) {
	if ci := fr.inst; ci.caches == nil && fr.code.ncache > 0 {
		ci.caches = make([]propCache, fr.code.ncache)
	}
	r.pushFrame(fr)
	base := len(r.frames) - 1
	for {
		v, susp, exc := r.runInner(fr)
		if exc == nil {
			r.truncFrames(base)
			return v, susp
		}
		if n := len(fr.tries); n > 0 {
			h := fr.tries[n-1]
			fr.tries = fr.tries[:n-1]
			fr.sp = h.sp
			fr.stack[fr.sp] = exc.val
			fr.sp++
			fr.pc = h.pc
			r.truncFrames(base + 1)
			continue
		}
		r.truncFrames(base)
		panic(exc)
	}
}

func (r *Runtime) truncFrames(n int) {
	for i := n; i < len(r.frames); i++ {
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
	if fr.pendingExc != nil {
		e := fr.pendingExc
		fr.pendingExc = nil
		panic(e)
	}
	code := fr.code
	insts := code.code
	consts := code.consts
	stack := fr.stack
	regs := fr.regs
	sp := fr.sp
	pc := fr.pc
	strict := code.strict
	for {
		in := &insts[pc]
		fr.pc = pc
		pc++
		switch in.op {
		case OpNop, OpDebugger:
		case OpPop:
			sp--
			stack[sp] = Undefined
		case OpDup:
			stack[sp] = stack[sp-1]
			sp++
		case OpDup2:
			stack[sp] = stack[sp-2]
			stack[sp+1] = stack[sp-1]
			sp += 2
		case OpSwap:
			stack[sp-1], stack[sp-2] = stack[sp-2], stack[sp-1]
		case OpRot3L:
			a := stack[sp-3]
			stack[sp-3] = stack[sp-2]
			stack[sp-2] = stack[sp-1]
			stack[sp-1] = a
		case OpRot3R:
			c := stack[sp-1]
			stack[sp-1] = stack[sp-2]
			stack[sp-2] = stack[sp-3]
			stack[sp-3] = c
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
		case OpInsert4:
			d := stack[sp-1]
			stack[sp] = d
			stack[sp-1] = stack[sp-2]
			stack[sp-2] = stack[sp-3]
			stack[sp-3] = stack[sp-4]
			stack[sp-4] = d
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
			stack[sp] = Value{k: KindNumber, n: float64(in.a)}
			sp++
		case OpConst:
			stack[sp] = consts[in.a]
			sp++
		case OpThisRaw:
			stack[sp] = fr.this
			sp++
		case OpNewTargetRaw:
			stack[sp] = fr.newTarget
			sp++
		case OpCalleeRaw:
			stack[sp] = objVal(fr.fnObj)
			sp++
		case OpHomeRaw:
			if fr.clo != nil && fr.clo.home != nil {
				stack[sp] = objVal(fr.clo.home)
			} else {
				stack[sp] = Undefined
			}
			sp++
		case OpUninit:
			stack[sp] = uninit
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
			v := regs[in.a]
			if v.k == kindUninit {
				r.throwUninit(in.b)
			}
			stack[sp] = v
			sp++
		case OpPutLocChk:
			if regs[in.a].k == kindUninit {
				r.throwUninit(in.b)
			}
			sp--
			regs[in.a] = stack[sp]
		case OpGetCell:
			stack[sp] = fr.cells[in.a].v
			sp++
		case OpPutCell:
			sp--
			fr.cells[in.a].v = stack[sp]
		case OpSetCell:
			fr.cells[in.a].v = stack[sp-1]
		case OpGetCellChk:
			v := fr.cells[in.a].v
			if v.k == kindUninit {
				r.throwUninit(in.b)
			}
			stack[sp] = v
			sp++
		case OpPutCellChk:
			c := fr.cells[in.a]
			if c.v.k == kindUninit {
				r.throwUninit(in.b)
			}
			sp--
			c.v = stack[sp]
		case OpNewCell:
			if in.b == 1 {
				fr.cells[in.a] = &Cell{}
			} else {
				fr.cells[in.a] = &Cell{v: uninit}
			}
		case OpCopyCell:
			old := fr.cells[in.a]
			fr.cells[in.a] = &Cell{v: old.v}
		case OpGetClo:
			stack[sp] = fr.clo.cells[in.a].v
			sp++
		case OpPutClo:
			sp--
			fr.clo.cells[in.a].v = stack[sp]
		case OpSetClo:
			fr.clo.cells[in.a].v = stack[sp-1]
		case OpGetCloChk:
			v := fr.clo.cells[in.a].v
			if v.k == kindUninit {
				r.throwUninit(in.b)
			}
			stack[sp] = v
			sp++
		case OpPutCloChk:
			c := fr.clo.cells[in.a]
			if c.v.k == kindUninit {
				r.throwUninit(in.b)
			}
			sp--
			c.v = stack[sp]
		case OpGetGlobal:
			stack[sp] = r.getGlobal(Atom(in.a), false)
			sp++
		case OpGetGlobalTypeof:
			stack[sp] = r.getGlobal(Atom(in.a), true)
			sp++
		case OpPutGlobal:
			sp--
			r.putGlobal(Atom(in.a), stack[sp], in.b)
		case OpDeleteVar:
			stack[sp] = Bool(r.deleteGlobalVar(Atom(in.a)))
			sp++
		case OpThrowConst:
			panic(r.newTypeError("Assignment to constant variable."))
		case OpThrowIfInit:
			sp--
			if stack[sp].k != kindUninit {
				panic(r.newReferenceError("'this' can be initialized only once"))
			}
		case OpCheckThisInit:
			if stack[sp-1].k == kindUninit {
				panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
			}
		case OpGlobalDecl:
			r.globalDeclInstantiation(code.globalDecls[in.a])

		case OpWithGet:
			sp--
			obj := stack[sp].obj()
			if r.withHas(obj, Atom(in.a)) {
				stack[sp] = r.withGetValue(obj, Atom(in.a), strict)
				sp++
				pc = int(in.b)
			}
		case OpWithGetRef:
			sp--
			obj := stack[sp].obj()
			if r.withHas(obj, Atom(in.a)) {
				if obj.class == classVarObject {
					stack[sp] = Undefined
				} else {
					stack[sp] = objVal(obj)
				}
				stack[sp+1] = r.withGetValue(obj, Atom(in.a), strict)
				sp += 2
				pc = int(in.b)
			}
		case OpWithPut:
			sp--
			obj := stack[sp].obj()
			if r.withHas(obj, Atom(in.a)) {
				sp--
				if !r.set(obj, Atom(in.a), stack[sp], objVal(obj)) && strict {
					panic(r.setFailure(obj, Atom(in.a)))
				}
				pc = int(in.b)
			}
		case OpWithDelete:
			sp--
			obj := stack[sp].obj()
			if r.withHas(obj, Atom(in.a)) {
				stack[sp] = Bool(r.deleteProperty(obj, Atom(in.a)))
				sp++
				pc = int(in.b)
			}

		case OpGetField:
			obj := stack[sp-1]
			if obj.k == KindObject {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape {
					if c.holder == nil {
						if v := o.slots[c.idx]; v.k != kindLazy {
							stack[sp-1] = v
							continue
						}
					} else if o.proto == c.proto && c.epoch == r.protoEpoch {
						v := c.holder.slots[c.idx]
						if v.k == kindAccessor {
							v = r.callGetter(v, obj, Atom(in.a))
						}
						stack[sp-1] = v
						continue
					}
				}
				stack[sp-1] = r.getFieldCached(o, Atom(in.a), c)
			} else {
				stack[sp-1] = r.getPrimitiveField(obj, Atom(in.a), &fr.inst.caches[in.b])
			}
		case OpGetField2:
			obj := stack[sp-1]
			if obj.k == KindObject {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape && c.holder == nil && o.slots[c.idx].k != kindLazy {
					stack[sp] = o.slots[c.idx]
				} else if o.shape == c.shape && c.holder != nil && o.proto == c.proto && c.epoch == r.protoEpoch {
					v := c.holder.slots[c.idx]
					if v.k == kindAccessor {
						v = r.callGetter(v, obj, Atom(in.a))
					}
					stack[sp] = v
				} else {
					stack[sp] = r.getFieldCached(o, Atom(in.a), c)
				}
			} else {
				stack[sp] = r.getPrimitiveField(obj, Atom(in.a), &fr.inst.caches[in.b])
			}
			sp++
		case OpPutField:
			sp -= 2
			obj := stack[sp]
			if obj.k == KindObject {
				o := obj.obj()
				c := &fr.inst.caches[in.b]
				if o.shape == c.shape {
					if c.holder == nil && c.next == nil {
						o.slots[c.idx] = stack[sp+1]
						continue
					}
					if o.proto == c.proto && c.epoch == r.protoEpoch {
						if c.next != nil {
							if o.flags&objExtensible != 0 {
								o.shape = c.next
								o.slots = append(o.slots, stack[sp+1])
								if o.flags&objIsProto != 0 {
									r.protoEpoch++
								}
								continue
							}
						} else if v := c.holder.slots[c.idx]; v.k == kindAccessor && v.accessor().set != nil {
							r.callObj(v.accessor().set, obj, []Value{stack[sp+1]})
							continue
						}
					}
				}
				r.putFieldCached(o, Atom(in.a), stack[sp+1], strict, c)
				continue
			}
			r.putField(obj, Atom(in.a), stack[sp+1], strict)
		case OpGetElem:
			sp--
			stack[sp-1] = r.getElem(stack[sp-1], stack[sp])
		case OpGetElem2:
			stack[sp-1] = r.getElem(stack[sp-2], stack[sp-1])
		case OpPutElem:
			sp -= 3
			r.putElem(stack[sp], stack[sp+1], stack[sp+2], strict)
		case OpDeleteField:
			stack[sp-1] = Bool(r.deleteRef(stack[sp-1], Atom(in.a), strict))
		case OpDeleteElem:
			sp--
			obj := stack[sp-1]
			if obj.IsNullish() {
				panic(r.newTypeError("Cannot convert undefined or null to object"))
			}
			stack[sp-1] = Bool(r.deleteRef(obj, r.toPropertyKey(stack[sp]), strict))
		case OpGetSuper:
			sp -= 2
			stack[sp-1] = r.getSuper(stack[sp-1], stack[sp], stack[sp+1])
		case OpGetSuper2:
			sp--
			stack[sp-1] = r.getSuper(stack[sp-2], stack[sp-1], stack[sp])
		case OpPutSuper:
			sp -= 4
			r.putSuper(stack[sp], stack[sp+1], stack[sp+2], stack[sp+3])
		case OpGetPrivate:
			sp--
			stack[sp-1] = r.getPrivate(stack[sp-1], stack[sp])
		case OpGetPrivate2:
			stack[sp-1] = r.getPrivate(stack[sp-2], stack[sp-1])
		case OpPutPrivate:
			sp -= 3
			r.putPrivate(stack[sp], stack[sp+1], stack[sp+2])
		case OpDefPrivate:
			if in.a == 1 {
				sp--
				r.installPrivateMethods(stack[sp-1], stack[sp])
			} else {
				sp -= 2
				r.definePrivateField(stack[sp-1], stack[sp], stack[sp+1])
			}
		case OpHasPrivate:
			sp--
			stack[sp-1] = r.hasPrivate(stack[sp-1], stack[sp])
		case OpPrivateSym:
			stack[sp] = r.newPrivateSymbol(Atom(in.a))
			sp++
		case OpToPropKey:
			stack[sp-1] = r.toPropertyKeyValue(stack[sp-1])
		case OpToPropKeyRef:
			if obj := stack[sp-2]; obj.IsNullish() {
				panic(r.newTypeError("Cannot read properties of %s (reading '%s')", r.typeofString(obj), r.keyForMessage(stack[sp-1])))
			}
			if stack[sp-1].k != KindNumber { // (nobody sees when a number is converted)
				stack[sp-1] = r.toPropertyKeyValue(stack[sp-1])
			}

		case OpObject:
			if in.a == 1 {
				// variable object of a sloppy direct eval
				stack[sp] = objVal(r.newObjectProto(nil, classVarObject))
			} else {
				stack[sp] = objVal(r.NewObject())
			}
			sp++
		case OpArray:
			n := int(in.a)
			vals := make([]Value, n)
			copy(vals, stack[sp-n:sp])
			sp -= n
			stack[sp] = objVal(r.newArrayFrom(vals))
			sp++
		case OpArrayPush:
			sp--
			a := stack[sp-1].obj()
			a.arr = append(a.arr, stack[sp])
		case OpArrayHole:
			a := stack[sp-1].obj()
			a.arr = append(a.arr, empty)
		case OpArraySpread:
			sp--
			if v := stack[sp]; (v.k == KindUndefined || v.k == KindNull) && in.b != 0 {
				// V8's message names the spread expression; a call's
				// spread (a=1) adds its own odd suffix
				desc := r.exprRefText(in.b, consts)
				if in.a == 1 {
					panic(r.newTypeError("%s is not iterable (cannot read property %s)", desc, r.safeToString(v)))
				}
				panic(r.notIterable(v, desc))
			}
			if !r.arraySpread(stack[sp-1].obj(), stack[sp]) {
				if in.a == 1 {
					panic(r.newTypeError("Spread syntax requires ...iterable[Symbol.iterator] to be a function"))
				}
				panic(r.notIterable(stack[sp], r.exprRefText(in.b, consts)))
			}
		case OpObjectLit:
			n := int(in.a)
			pc := &fr.inst.caches[in.c]
			s := pc.next
			if s == nil {
				s = r.rootShape
				for _, k := range code.litKeys[in.b] {
					s = s.withProp(k, propDefault)
				}
				pc.next = s
			}
			sp -= n
			stack[sp] = objVal(r.newLiteralObject(s, stack[sp:sp+n]))
			clear(stack[sp+1 : sp+n])
			sp++
		case OpDefineField:
			sp--
			o := stack[sp-1].obj()
			r.defineLiteralField(o, Atom(in.a), stack[sp])
		case OpDefineElem:
			sp -= 2
			o := stack[sp-1].obj()
			r.createDataPropertyOrThrow(o, r.toPropertyKey(stack[sp]), stack[sp+1])
		case OpDefineMethod:
			sp--
			r.defineMethod(stack[sp-1].obj(), Atom(in.a), stack[sp].obj(), int(in.b))
		case OpDefineMethodE:
			sp -= 2
			key := r.toPropertyKey(stack[sp])
			fn := stack[sp+1].obj()
			r.setFunctionName(fn, key, methodPrefix(int(in.b)))
			r.defineMethod(stack[sp-1].obj(), key, fn, int(in.b))
		case OpSetProto:
			sp--
			p := stack[sp]
			if p.k == KindObject {
				r.setPrototypeOf(stack[sp-1].obj(), p.obj())
			} else if p.k == KindNull {
				r.setPrototypeOf(stack[sp-1].obj(), nil)
			}
		case OpCopyDataProps:
			n := int(in.a)
			excl := stack[sp-n : sp]
			src := stack[sp-n-1]
			target := stack[sp-n-2].obj()
			r.copyDataProperties(target, src, excl)
			sp -= n + 1
		case OpSetFuncName:
			fn := stack[sp-1]
			if fn.k == KindObject {
				r.setFunctionNameIfAnon(fn.obj(), r.toPropertyKey(stack[sp-2]))
			}
		case OpSetHome:
			sp--
			fn := stack[sp].obj()
			if c, ok := fn.internal.(*closure); ok {
				c.home = stack[sp-1].obj()
			}
			stack[sp-1] = stack[sp]
		case OpSetPrivateMethod:
			sp -= 2
			sym := stack[sp+1].sym()
			fn := stack[sp].obj()
			switch in.b & mdKindMask {
			case mdGetter:
				sym.privGet = fn
			case mdSetter:
				sym.privSet = fn
			default:
				sym.privMethod = fn
			}
		case OpDefineVarObj:
			sp--
			o := stack[sp].obj()
			if !r.hasOwnProperty(o, Atom(in.a)) {
				r.addProp(o, Atom(in.a), Undefined, propDefault)
			}

		case OpClosure:
			stack[sp] = objVal(r.makeClosure(fr, int(in.a)))
			sp++
		case OpClass:
			var heritage Value
			hasHeritage := in.b&1 != 0
			if hasHeritage {
				sp--
				heritage = stack[sp]
			}
			ctor, proto := r.createClass(int(in.a), fr, hasHeritage, heritage)
			stack[sp] = objVal(ctor)
			stack[sp+1] = objVal(proto)
			sp += 2
		case OpSetFieldInit:
			sp--
			ctor := stack[sp-1].obj()
			ctor.internal.(*closure).fieldInit = stack[sp].obj()
		case OpInitFields:
			sp -= 2
			fn := stack[sp]
			if fn.k == KindObject {
				if c, ok := fn.obj().internal.(*closure); ok && c.fieldInit != nil {
					r.callObj(c.fieldInit, stack[sp+1], nil)
				}
			}
		case OpCall:
			argc := int(in.a)
			base := sp - argc - 2
			fn := stack[base+1]
			if fn.k != KindObject || fn.obj().flags&objCallable == 0 {
				r.throwNotFunction(fn, in.b, consts)
			}
			res := r.callObj(fn.obj(), stack[base], stack[base+2:sp])
			for i := base + 1; i < sp; i++ {
				stack[i] = Undefined
			}
			stack[base] = res
			sp = base + 1
		case OpNew:
			argc := int(in.a)
			base := sp - argc - 1
			fn := stack[base]
			if fn.k != KindObject || fn.obj().flags&objConstructor == 0 {
				r.throwNotConstructor(fn, in.b, consts)
			}
			args := make([]Value, argc)
			copy(args, stack[base+1:sp])
			res := r.construct(fn.obj(), args, fn.obj())
			for i := base + 1; i < sp; i++ {
				stack[i] = Undefined
			}
			stack[base] = res
			sp = base + 1
		case OpApply:
			sp -= 2
			args := r.arrayToArgs(stack[sp+1])
			a, b := stack[sp-1], stack[sp]
			switch in.a {
			case 0:
				if b.k != KindObject || b.obj().flags&objCallable == 0 {
					r.throwNotFunction(b, 0, nil)
				}
				stack[sp-1] = r.callObj(b.obj(), a, args)
			case 1:
				if a.k != KindObject || a.obj().flags&objConstructor == 0 {
					r.throwNotConstructor(a, 0, nil)
				}
				stack[sp-1] = r.construct(a.obj(), args, b.obj())
			case 2:
				stack[sp-1] = r.superCall(a, b, args)
			case 3:
				stack[sp-1] = r.evalCall(fr, a, b, args, int(in.b))
			}
		case OpSuperCall:
			argc := int(in.a)
			base := sp - argc - 2
			args := make([]Value, argc)
			copy(args, stack[base+2:sp])
			res := r.superCall(stack[base], stack[base+1], args)
			stack[base] = res
			sp = base + 1
		case OpEval:
			argc := int(in.a)
			base := sp - argc - 2
			args := make([]Value, argc)
			copy(args, stack[base+2:sp])
			res := r.evalCall(fr, stack[base], stack[base+1], args, int(in.b))
			stack[base] = res
			sp = base + 1
		case OpReturn:
			return stack[sp-1], false, nil
		case OpReturnUndef:
			return Undefined, false, nil
		case OpDerivedReturn:
			v, this := stack[sp-2], stack[sp-1]
			if v.k == KindObject {
				return v, false, nil
			}
			if v.k != KindUndefined {
				panic(r.newTypeError("derived class constructor must return an object or undefined"))
			}
			if this.k == kindUninit {
				panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
			}
			return this, false, nil

		case OpJmp:
			if int(in.a) < pc {
				if r.interrupted.Load() {
					r.checkInterrupt()
				}
			}
			pc = int(in.a)
		case OpJmpFalse:
			sp--
			v := stack[sp]
			if v.k == KindBool && v.n == 0 || v.k != KindBool && !toBoolean(v) {
				if int(in.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(in.a)
			}
		case OpJmpTrue:
			sp--
			v := stack[sp]
			if v.k == KindBool && v.n != 0 || v.k != KindBool && toBoolean(v) {
				if int(in.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(in.a)
			}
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
		case OpJmpNotNullishKeep:
			if !stack[sp-1].IsNullish() {
				pc = int(in.a)
			} else {
				sp--
			}
		case OpJmpNullish:
			if stack[sp-1].IsNullish() {
				sp -= int(in.b) + 1
				pc = int(in.a)
			}
		case OpTry:
			fr.tries = append(fr.tries, tryEntry{pc: int(in.a), sp: sp})
		case OpEndTry:
			fr.tries = fr.tries[:len(fr.tries)-1]
		case OpThrow:
			sp--
			panic(r.exception(stack[sp]))
		case OpGosub:
			regs[in.b] = Value{k: KindNumber, n: float64(pc)}
			pc = int(in.a)
		case OpRet:
			pc = int(regs[in.b].n)
		case OpThrowError:
			panic(r.newErrorException(int(in.a), consts[in.b].str().String(), nil))

		case OpForInStart:
			stack[sp-1] = r.forInStart(stack[sp-1])
		case OpForInNext:
			it := (*forInIterator)(regs[in.a].p)
			if k, ok := r.forInNext(it); ok {
				stack[sp] = k
				sp++
			} else {
				pc = int(in.b)
			}
		case OpGetIter:
			desc := ""
			if in.b != 0 {
				desc = r.exprRefText(in.b, consts)
			}
			stack[sp-1] = ptrVal(r.getIteratorDesc(stack[sp-1], in.a == 1, desc))
		case OpIterNext:
			it := (*iterRecord)(regs[in.a].p)
			if v, ok := r.iterStep(it); ok {
				stack[sp] = v
				sp++
			} else {
				pc = int(in.b)
			}
		case OpIterNextR:
			it := (*iterRecord)(regs[in.a].p)
			stack[sp] = r.call(it.next, objVal(it.iter))
			sp++
		case OpIterResult:
			res := stack[sp-1]
			if res.k != KindObject {
				panic(r.newTypeError("iterator result is not an object"))
			}
			if toBoolean(r.get(res.obj(), atomDone, res)) {
				sp--
				pc = int(in.b)
			} else {
				stack[sp-1] = r.get(res.obj(), atomValue, res)
			}
		case OpIterStep:
			it := (*iterRecord)(regs[in.a].p)
			v, _ := r.iterStepDestructure(it)
			stack[sp] = v
			sp++
		case OpIterRest:
			it := (*iterRecord)(regs[in.a].p)
			stack[sp] = objVal(r.iterRest(it))
			sp++
		case OpIterClose:
			it := (*iterRecord)(regs[in.a].p)
			r.iteratorClose(it)
		case OpIterCloseQ:
			it := (*iterRecord)(regs[in.a].p)
			r.iteratorCloseQuiet(it)
		case OpAsyncIterClose:
			it := (*iterRecord)(regs[in.a].p)
			m := r.getMethod(objVal(it.iter), atomReturn)
			if m.k == KindUndefined {
				pc = int(in.b)
			} else {
				stack[sp] = r.call(m, objVal(it.iter))
				sp++
			}
		case OpCheckObject:
			if stack[sp-1].k != KindObject {
				panic(r.newTypeError("iterator result is not an object"))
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
			fr.suspendOp = in.op
			if in.op == OpYieldRaw && in.a == 0 {
				fr.suspendOp = OpYieldRaw
			} else if in.op == OpYieldRaw {
				fr.suspendOp = opYieldRawAsync
			}
			return v, true, nil
		case OpResume:
			if fr.resumeMode == resumeReturn {
				fr.resumeMode = resumeNext
				pc = int(in.a)
			}
		case OpYieldStar:
			received := stack[sp-1]
			it := (*iterRecord)(regs[in.a].p)
			mode := fr.resumeMode
			fr.resumeMode = resumeNext
			fr.ysMode = mode
			res, jump := r.yieldStarStep(it, mode, received, in.c != 0)
			if jump {
				pc = int(in.b)
			} else {
				stack[sp-1] = res
			}
		case OpYieldStarResult:
			res := stack[sp-1]
			if res.k != KindObject {
				panic(r.newTypeError("iterator result is not an object"))
			}
			ro := res.obj()
			if toBoolean(r.get(ro, atomDone, res)) {
				stack[sp-1] = r.get(ro, atomValue, res)
				if fr.ysMode == resumeReturn {
					pc = int(in.b)
				} else {
					pc = int(in.a)
				}
			} else if in.c != 0 {
				stack[sp-1] = r.get(ro, atomValue, res)
			}

		case OpTypeof:
			stack[sp-1] = r.typeOf(stack[sp-1])
		case OpNot:
			stack[sp-1] = Bool(!toBoolean(stack[sp-1]))
		case OpNeg:
			v := stack[sp-1]
			if v.k == KindNumber {
				stack[sp-1] = Number(-v.n)
			} else {
				stack[sp-1] = r.negate(v)
			}
		case OpPlus:
			v := stack[sp-1]
			if v.k != KindNumber {
				stack[sp-1] = Number(r.toNumber(v))
			}
		case OpBitNot:
			v := r.toNumeric(stack[sp-1])
			if v.k == KindNumber {
				stack[sp-1] = Number(float64(^toInt32f(v.n)))
			} else {
				stack[sp-1] = bigVal(bigNot(v.big()))
			}
		case OpInc:
			v := stack[sp-1]
			if v.k == KindNumber {
				stack[sp-1] = Number(v.n + 1)
			} else {
				stack[sp-1] = r.incDec(v, 1)
			}
		case OpDec:
			v := stack[sp-1]
			if v.k == KindNumber {
				stack[sp-1] = Number(v.n - 1)
			} else {
				stack[sp-1] = r.incDec(v, -1)
			}
		case OpToNumeric:
			if stack[sp-1].k != KindNumber {
				stack[sp-1] = r.toNumeric(stack[sp-1])
			}
		case OpAdd:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(a.n + b.n)
			} else {
				stack[sp-1] = r.addValues(a, b)
			}
		case OpSub:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(a.n - b.n)
			} else {
				stack[sp-1] = r.arith(opSub, a, b)
			}
		case OpMul:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(a.n * b.n)
			} else {
				stack[sp-1] = r.arith(opMul, a, b)
			}
		case OpDiv:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(a.n / b.n)
			} else {
				stack[sp-1] = r.arith(opDiv, a, b)
			}
		case OpMod:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(jsMod(a.n, b.n))
			} else {
				stack[sp-1] = r.arith(opMod, a, b)
			}
		case OpPow:
			sp--
			stack[sp-1] = r.arith(opPow, stack[sp-1], stack[sp])
		case OpShl, OpSar, OpShr, OpBitAnd, OpBitOr, OpBitXor:
			sp--
			a, b := stack[sp-1], stack[sp]
			op := int(in.op-OpShl) + opShl
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Number(numberOp(op, a.n, b.n))
			} else {
				stack[sp-1] = r.arith(op, a, b)
			}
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
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Bool(a.n < b.n)
			} else {
				lt, ok := r.isLessThan(a, b, true)
				stack[sp-1] = Bool(ok && lt)
			}
		case OpGt:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Bool(a.n > b.n)
			} else {
				lt, ok := r.isLessThan(b, a, false)
				stack[sp-1] = Bool(ok && lt)
			}
		case OpLe:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Bool(a.n <= b.n)
			} else {
				lt, ok := r.isLessThan(b, a, false)
				stack[sp-1] = Bool(ok && !lt)
			}
		case OpGe:
			sp--
			a, b := stack[sp-1], stack[sp]
			if a.k == KindNumber && b.k == KindNumber {
				stack[sp-1] = Bool(a.n >= b.n)
			} else {
				lt, ok := r.isLessThan(a, b, true)
				stack[sp-1] = Bool(ok && !lt)
			}
		// ---- merged neighbours (fuse)
		case OpGetLocGetLoc:
			stack[sp] = regs[in.a]
			stack[sp+1] = regs[insts[pc].a]
			sp += 2
			pc++
		case OpGetLocInt:
			stack[sp] = regs[in.a]
			stack[sp+1] = Value{k: KindNumber, n: float64(insts[pc].a)}
			sp += 2
			pc++
		case OpGetLocConst:
			stack[sp] = regs[in.a]
			stack[sp+1] = consts[insts[pc].a]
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
			if v.k == KindNumber {
				v.n++
				pc += 2
				continue
			}
			if v.k == kindUninit {
				r.throwUninit(in.b)
			}
			stack[sp] = *v
			sp++
		case OpDecLoc:
			v := &regs[in.a]
			if v.k == KindNumber {
				v.n--
				pc += 2
				continue
			}
			if v.k == kindUninit {
				r.throwUninit(in.b)
			}
			stack[sp] = *v
			sp++
		case OpGetLocElem:
			fr.pc = pc
			pc++
			stack[sp-1] = r.getElem(stack[sp-1], regs[in.a])
		case OpGetLocField:
			obj := &regs[in.a]
			next := &insts[pc]
			fr.pc = pc
			pc++
			if obj.k == KindObject {
				o := obj.obj()
				c := &fr.inst.caches[next.b]
				if o.shape == c.shape {
					if c.holder == nil {
						if v := &o.slots[c.idx]; v.k != kindLazy {
							stack[sp] = *v
							sp++
							continue
						}
					} else if o.proto == c.proto && c.epoch == r.protoEpoch {
						v := c.holder.slots[c.idx]
						if v.k == kindAccessor {
							v = r.callGetter(v, *obj, Atom(next.a))
						}
						stack[sp] = v
						sp++
						continue
					}
				}
				stack[sp] = r.getFieldCached(o, Atom(next.a), c)
			} else {
				stack[sp] = r.getPrimitiveField(*obj, Atom(next.a), &fr.inst.caches[next.b])
			}
			sp++
		case OpGetLocField2:
			obj := &regs[in.a]
			next := &insts[pc]
			fr.pc = pc
			pc++
			stack[sp] = *obj
			if obj.k == KindObject {
				o := obj.obj()
				c := &fr.inst.caches[next.b]
				if o.shape == c.shape && c.holder == nil && o.slots[c.idx].k != kindLazy {
					stack[sp+1] = o.slots[c.idx]
				} else if o.shape == c.shape && c.holder != nil && o.proto == c.proto && c.epoch == r.protoEpoch {
					v := c.holder.slots[c.idx]
					if v.k == kindAccessor {
						v = r.callGetter(v, *obj, Atom(next.a))
					}
					stack[sp+1] = v
				} else {
					stack[sp+1] = r.getFieldCached(o, Atom(next.a), c)
				}
			} else {
				stack[sp+1] = r.getPrimitiveField(*obj, Atom(next.a), &fr.inst.caches[next.b])
			}
			sp += 2
		case OpEqJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n == b.n
			} else {
				t = r.isLooselyEqual(*a, *b)
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpNeJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n != b.n
			} else {
				t = !r.isLooselyEqual(*a, *b)
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpStrictEqJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n == b.n
			} else {
				t = a.k == b.k && sameValueNonNumber(*a, *b)
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpStrictNeJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n != b.n
			} else {
				t = a.k != b.k || !sameValueNonNumber(*a, *b)
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpLtJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n < b.n
			} else {
				lt, ok := r.isLessThan(*a, *b, true)
				t = ok && lt
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpLeJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n <= b.n
			} else {
				lt, ok := r.isLessThan(*b, *a, false)
				t = ok && !lt
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpGtJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n > b.n
			} else {
				lt, ok := r.isLessThan(*b, *a, false)
				t = ok && lt
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpGeJmp:
			sp -= 2
			var t bool
			if a, b := &stack[sp], &stack[sp+1]; a.k == KindNumber && b.k == KindNumber {
				t = a.n >= b.n
			} else {
				lt, ok := r.isLessThan(*a, *b, true)
				t = ok && !lt
			}
			next := &insts[pc]
			pc++
			if t == (next.op == OpJmpTrue) {
				if int(next.a) < pc && r.interrupted.Load() {
					r.checkInterrupt()
				}
				pc = int(next.a)
			}
		case OpInstanceof:
			sp--
			stack[sp-1] = Bool(r.instanceofOperator(stack[sp-1], stack[sp]))
		case OpIn:
			sp--
			obj := stack[sp]
			if obj.k != KindObject {
				panic(r.newTypeError("Cannot use 'in' operator to search for '%s' in %s", r.noSideEffectsToString(stack[sp-1]), r.noSideEffectsToString(obj)))
			}
			if Trace != nil {
				k := r.toPropertyKey(stack[sp-1])
				v := Bool(r.hasProperty(obj.obj(), k))
				r.traceGet("in", obj.obj(), k, v)
				stack[sp-1] = v
				break
			}
			stack[sp-1] = Bool(r.hasProperty(obj.obj(), r.toPropertyKey(stack[sp-1])))
		case OpToString:
			if v := stack[sp-1]; v.k != KindString {
				stack[sp-1] = strVal(r.toString(v))
			}
		case OpTemplateObject:
			stack[sp] = objVal(r.getTemplateObject((*templateSite)(consts[in.a].p)))
			sp++
		case OpRegExp:
			stack[sp] = objVal(r.newRegExpFromLiteral(consts[in.a].str(), consts[in.b].str()))
			sp++
		case OpImportMeta:
			stack[sp] = r.importMetaFor(fr)
			sp++
		case OpImportCall:
			sp--
			stack[sp-1] = r.dynamicImport(fr, stack[sp-1], stack[sp])
		case OpRequireObjectCoercible:
			if stack[sp-1].IsNullish() {
				panic(r.newTypeError("cannot destructure %s", r.typeofString(stack[sp-1])))
			}
		case OpToObject:
			stack[sp-1] = objVal(r.toObject(stack[sp-1]))
		case OpArguments:
			stack[sp] = objVal(r.createArguments(fr, in.a == 1))
			sp++
		case OpRestArgs:
			start := int(in.a)
			var rest []Value
			if start < len(fr.args) {
				rest = make([]Value, len(fr.args)-start)
				copy(rest, fr.args[start:])
			} else {
				rest = []Value{}
			}
			stack[sp] = objVal(r.newArrayFrom(rest))
			sp++
		case OpCreateDisposeStack:
			regs[in.a] = ptrVal(&disposeStack{})
		case OpUsing:
			ds := (*disposeStack)(regs[in.b].p)
			r.addDisposableResource(ds, stack[sp-1], in.a == 1)
		case OpDispose:
			ds := (*disposeStack)(regs[in.a].p)
			if in.b == 1 {
				sp--
				r.disposeResources(ds, stack[sp], true)
			} else {
				r.disposeResources(ds, Undefined, false)
			}
		case OpDisposeAsync:
			ds := (*disposeStack)(regs[in.a].p)
			if in.b == 1 {
				sp--
				stack[sp] = r.disposeResourcesAsync(ds, stack[sp], true)
			} else {
				stack[sp] = r.disposeResourcesAsync(ds, Undefined, false)
			}
			sp++
		default:
			panic(r.newErrorException(errInternal, "invalid opcode %s", []any{in.op}))
		}
	}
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
		if s := consts[-ref-1]; s.k == KindString {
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

func (r *Runtime) getFieldCached(o *Object, key Atom, c *propCache) Value {
	if key == atomLength && o.class == classArray && o.exotic == nil {
		return Number(float64(arrayLen(o)))
	}
	// (a typed array is like any object but for the names that are numbers)
	if (o.exotic == nil || o.class == classTypedArray && !r.namesNumber(key)) && !o.shape.dict && !key.isIndex() {
		if i := o.shape.find(key); i >= 0 {
			if o.shape.entries[i].flags&propAccessor == 0 && o.slots[i].k != kindLazy {
				c.shape = o.shape
				c.idx = int32(i)
				c.holder = nil
				c.next = nil
				return o.slots[i]
			}
		} else if p, i := r.protoLookup(o, key); p != nil {
			c.shape = o.shape
			c.holder = p
			c.proto = o.proto
			c.idx = int32(i)
			c.epoch = r.protoEpoch
			c.next = nil
			v := p.slots[i]
			if v.k == kindAccessor {
				return r.callGetter(v, objVal(o), key)
			}
			return v
		}
	}
	return r.get(o, key, objVal(o))
}

// primitiveShape marks the caches of properties read from a primitive. No
// object has it. Their proto is the primitive's prototype.
var primitiveShape = &Shape{}

// getPrimitiveField is getV with an inline cache for the methods of strings
// and numbers.
func (r *Runtime) getPrimitiveField(v Value, key Atom, c *propCache) Value {
	var proto *Object
	switch v.k {
	case KindString:
		if key == atomLength {
			return Number(float64(v.str().n))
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
	if f.k == kindAccessor {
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

// chainLookup is protoLookup for a chain that begins with first. key is not
// an array index.
func (r *Runtime) chainLookup(first *Object, key Atom) (*Object, int) {
	depth := 0
	for p := first; p != nil && depth < 16; p = p.proto {
		// (String.prototype is a String object: only its indices are exotic)
		if p.exotic != nil && p != r.stringProto || (p.class == classArray && key == atomLength) {
			return nil, -1
		}
		if i := p.shape.find(key); i >= 0 {
			if p.slots[i].k == kindLazy {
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
	return nil, -1
}

func (r *Runtime) callGetter(v Value, receiver Value, key Atom) Value {
	g := v.accessor().get
	if g == nil {
		return Undefined
	}
	if g.flags&objLengthGetter != 0 && receiver.k == KindObject {
		if ta, ok := receiver.obj().internal.(*typedArray); ok {
			return Number(float64(ta.length(r)))
		}
	}
	return r.callObj(g, receiver, nil)
}

// sloppyFuncProp implements the caller and arguments properties of
// non-strict functions that browsers provide (a permitted extension,
// §17.1): Function.prototype's %ThrowTypeError% accessors answer for
// them instead of throwing. caller is the calling function (null for a
// strict or top-level caller), arguments a copy of the arguments of the
// function's newest active call (null when it is not running).
func (r *Runtime) sloppyFuncProp(receiver Value, key Atom) (Value, bool) {
	if receiver.k != KindObject || key != atomCaller && key != atomArguments {
		return Undefined, false
	}
	f := receiver.obj()
	c, ok := f.internal.(*closure)
	if !ok || c.code.strict || !isConstructorCode(c.code) {
		return Undefined, false
	}
	for i := len(r.frames) - 1; i >= 0; i-- {
		fr := r.frames[i]
		if fr.fnObj != f || fr.code == nil {
			continue
		}
		if key == atomArguments {
			return objVal(r.createArguments(fr, false)), true
		}
		for j := i - 1; j >= 0; j-- {
			cf := r.frames[j]
			if cf.code == nil {
				continue // builtins (Array.prototype.map, …) are skipped
			}
			if cf.code.strict || cf.code.isProgram || cf.code.isEvalCode || cf.code.isModule || cf.fnObj == nil {
				return Null, true
			}
			return objVal(cf.fnObj), true
		}
		return Null, true
	}
	return Null, true
}

// putFieldCached performs o.key = v and fills the inline cache.
func (r *Runtime) putFieldCached(o *Object, key Atom, v Value, strict bool, c *propCache) {
	if r.filling != nil && r.filling.fill(o, key, v) {
		return
	}
	if o.exotic == nil && !o.shape.dict && !key.isIndex() && !(o.class == classArray && key == atomLength) {
		s := o.shape
		if i := s.find(key); i >= 0 {
			if s.entries[i].flags&(propAccessor|propWritable) == propWritable {
				o.slots[i] = v
				c.shape = s
				c.idx = int32(i)
				c.holder = nil
				c.next = nil
				return
			}
		} else if o.flags&objExtensible != 0 {
			p, i := r.protoLookup(o, key)
			switch {
			case p != nil && p.slots[i].k == kindAccessor:
				if set := p.slots[i].accessor().set; set != nil {
					c.shape = s
					c.holder = p
					c.proto = o.proto
					c.idx = int32(i)
					c.epoch = r.protoEpoch
					c.next = nil
					r.callObj(set, objVal(o), []Value{v})
					return
				}
			case p != nil && p.shape.entries[i].flags&propWritable == 0:
				// read-only inherited property: slow path
			case p != nil || r.chainIsPlain(o):
				if len(s.entries) < shapeMaxShared {
					r.addProp(o, key, v, propDefault)
					if !o.shape.dict {
						if p == nil {
							r.markChain(o)
						}
						c.shape = s
						c.next = o.shape
						c.proto = o.proto
						c.epoch = r.protoEpoch
						c.holder = nil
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
		if p.exotic != nil {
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
// object is part of a cached chain.
func (r *Runtime) protoChanged(o *Object) {
	if o.flags&objIsProto != 0 {
		r.protoEpoch++
	}
}

// getElem implements obj[key].
func (r *Runtime) getElem(obj, key Value) Value {
	if obj.k == KindObject {
		o := obj.obj()
		if key.k == KindNumber && o.flags&objFastArray != 0 {
			if i := int(key.n); float64(i) == key.n && i >= 0 && i < len(o.arr) {
				if v := o.arr[i]; v.k != kindEmpty {
					if o.exotic == nil {
						return v
					}
					if ad, ok := o.internal.(*argumentsData); ok {
						if i < len(ad.cells) && ad.cells[i] != nil {
							return ad.cells[i].v
						}
						return v
					}
				}
			}
		}
		if key.k == KindNumber && o.class == classTypedArray {
			if v, ok := r.typedArrayGetNumeric(o, key.n); ok {
				return v
			}
		}
		if Trace != nil {
			k := r.toPropertyKey(key)
			v := r.get(o, k, obj)
			r.traceGet("get", o, k, v)
			return v
		}
		return r.get(o, r.toPropertyKey(key), obj)
	}
	if obj.k == KindString && key.k == KindNumber {
		s := obj.str()
		if i := int(key.n); float64(i) == key.n && i >= 0 && i < s.n {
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
	if obj.k == KindObject {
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
		if p.exotic != nil && p.class == classProxy {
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
	if obj.k == KindObject {
		o := obj.obj()
		if key.k == KindNumber && o.flags&objFastArray != 0 && o.exotic == nil {
			if i := int(key.n); float64(i) == key.n && i >= 0 && i < len(o.arr) && o.arr[i].k != kindEmpty {
				o.arr[i] = v
				return
			}
		}
		if key.k == KindNumber && o.class == classTypedArray {
			if r.typedArraySetNumeric(o, key.n, v) {
				return
			}
		}
		k := r.toPropertyKey(key)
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
	if key.k == KindObject {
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

func (r *Runtime) superBase(home Value) *Object {
	if home.k != KindObject {
		panic(r.newSyntaxError("'super' keyword unexpected here"))
	}
	p := r.getPrototypeOf(home.obj())
	return p
}

func (r *Runtime) getSuper(this, home, key Value) Value {
	if this.k == kindUninit {
		panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
	}
	k := r.toPropertyKey(key)
	p := r.superBase(home)
	if p == nil {
		panic(r.newTypeError("Cannot read properties of null (reading '%s')", r.atoms.goString(k)))
	}
	return r.get(p, k, this)
}

func (r *Runtime) putSuper(this, home, key, v Value) {
	if this.k == kindUninit {
		panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
	}
	k := r.toPropertyKey(key)
	p := r.superBase(home)
	if p == nil {
		panic(r.newTypeError("Cannot set properties of null (setting '%s')", r.atoms.goString(k)))
	}
	if !r.set(p, k, v, this) {
		if t := this.Object(); t != nil {
			panic(r.setFailure(t, k))
		}
		panic(r.setFailure(p, k))
	}
}

// toPropertyKeyValue converts v to a string or symbol value.
func (r *Runtime) toPropertyKeyValue(v Value) Value {
	switch v.k {
	case KindString, KindSymbol:
		return v
	case KindNumber:
		return strVal(r.numberToString(v.n))
	}
	p := r.toPrimitive(v, hintString)
	if p.k == KindSymbol {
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

func (r *Runtime) getPrivate(obj, symv Value) Value {
	sym := symv.sym()
	if obj.k != KindObject {
		panic(r.privateBrandError("Cannot read private member %s from an object whose class did not declare it", r.privateDesc(sym)))
	}
	o := obj.obj()
	i := o.shape.find(sym.atom)
	if i < 0 {
		panic(r.privateBrandError("Cannot read private member %s from an object whose class did not declare it", r.privateDesc(sym)))
	}
	v := o.slots[i]
	if v.k == kindAccessor {
		g := v.accessor().get
		if g == nil {
			panic(r.newTypeError("'%s' was defined without a getter", r.privateDesc(sym)))
		}
		return r.callObj(g, obj, nil)
	}
	return v
}

func (r *Runtime) putPrivate(obj, symv, v Value) {
	sym := symv.sym()
	if obj.k != KindObject {
		panic(r.privateBrandError("Cannot write private member %s to an object whose class did not declare it", r.privateDesc(sym)))
	}
	o := obj.obj()
	i := o.shape.find(sym.atom)
	if i < 0 {
		panic(r.privateBrandError("Cannot write private member %s to an object whose class did not declare it", r.privateDesc(sym)))
	}
	cur := o.slots[i]
	if cur.k == kindAccessor {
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
}

func (r *Runtime) definePrivateField(obj, symv, v Value) {
	sym := symv.sym()
	if obj.k != KindObject {
		panic(r.newTypeError("not an object"))
	}
	o := obj.obj()
	if o.shape.find(sym.atom) >= 0 {
		panic(r.newTypeError("private field %s already defined", r.privateDesc(sym)))
	}
	r.addProp(o, sym.atom, v, propWritable)
}

// installPrivateMethods adds the private methods/accessors of a private name
// to obj (PrivateMethodOrAccessorAdd).
func (r *Runtime) installPrivateMethods(obj, symv Value) {
	sym := symv.sym()
	o := obj.obj()
	if o.shape.find(sym.atom) >= 0 {
		panic(r.newTypeError("private method %s already defined", r.privateDesc(sym)))
	}
	if sym.privMethod != nil {
		r.addProp(o, sym.atom, objVal(sym.privMethod), 0)
	} else {
		r.addProp(o, sym.atom, accessorVal(&accessor{get: sym.privGet, set: sym.privSet}), propAccessor)
	}
}

func (r *Runtime) hasPrivate(symv, obj Value) Value {
	if obj.k != KindObject {
		panic(r.newTypeError("Cannot use 'in' operator to search for '%s' in %s", r.privateDesc(symv.sym()), r.noSideEffectsToString(obj)))
	}
	return Bool(obj.obj().shape.find(symv.sym().atom) >= 0)
}

// ---------------------------------------------------------------------------
// literal helpers

func (r *Runtime) defineLiteralField(o *Object, key Atom, v Value) {
	if o.exotic == nil && o.flags&objFastArray == 0 && !key.isIndex() {
		if i := o.shape.find(key); i < 0 {
			r.addProp(o, key, v, propDefault)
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
	if c, ok := fn.internal.(*closure); ok {
		c.home = obj
	}
	enum := flags&mdEnumerable != 0 || flags&mdIDL != 0 && !r.atoms.isSymbol(key)
	if obj.exotic == nil && obj.flags&objExtensible != 0 && obj.class != classArray && !key.isIndex() && obj.shape.find(key) < 0 {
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
			target.exotic == nil && target.flags&(objExtensible|objIsProto) == objExtensible && s.allDefault() {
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
	if from.exotic == nil && from.flags&objFastArray != 0 && len(excl) == 0 {
		for i, v := range from.arr {
			if v.k != kindEmpty {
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
		if from.exotic == nil && from.flags&objFastArray != 0 && len(excl) == 0 && k.isIndex() {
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
	if o.class != classObject || o.exotic != nil || o.hclass != nil || o.shape.hasIndex || len(o.arr) > 0 {
		return false
	}
	for i := range o.slots {
		if k := o.slots[i].k; k == kindAccessor || k == kindLazy {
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

// arraySpread appends the elements of an iterable to a literal array. It
// reports whether it is one.
func (r *Runtime) arraySpread(a *Object, iterable Value) bool {
	if iterable.k == KindObject {
		src := iterable.obj()
		if r.isPlainArrayIteration(src) {
			// iterate without an iterator object; iterStep re-reads the
			// length each step and reads holes and sparse arrays with Get
			it := iterRecord{arr: src}
			if src.flags&objFastArray != 0 {
				a.arr = slices.Grow(a.arr, len(src.arr))
			}
			for {
				v, ok := r.iterStep(&it)
				if !ok {
					return true
				}
				a.arr = append(a.arr, v)
			}
		}
	}
	m := r.getV(iterable, symIterator)
	if !m.isCallable() {
		return false
	}
	it := r.getIteratorFromMethod(iterable, m)
	for {
		v, ok := r.iterStep(it)
		if !ok {
			return true
		}
		a.arr = append(a.arr, v)
	}
}

// arrayToArgs converts a spread argument array to a Go slice.
func (r *Runtime) arrayToArgs(v Value) []Value {
	o := v.obj()
	if o.flags&objFastArray != 0 {
		args := make([]Value, len(o.arr))
		for i, x := range o.arr {
			if x.k == kindEmpty {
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
	if n.k == KindNumber {
		return Number(-n.n)
	}
	return bigVal(bigNeg(n.big()))
}

func (r *Runtime) incDec(v Value, d int) Value {
	n := r.toNumeric(v)
	if n.k == KindNumber {
		return Number(n.n + float64(d))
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
	if re.global.exotic == nil {
		if i := re.global.shape.find(key); i >= 0 {
			*c = globalSite{key: key, idx: int32(i)}
			return nil, int32(i)
		}
	}
	return nil, -1
}

func (r *Runtime) getGlobal(key Atom, typeofMode bool) Value {
	b, i := r.lookupGlobal(key)
	if b != nil {
		if b.v.k == kindUninit {
			r.throwUninit(int32(key))
		}
		return b.v
	}
	g := r.global
	if i >= 0 {
		v := g.slots[i]
		if v.k == kindLazy {
			v, _ = r.resolveSlot(g, key, int(i))
		}
		if v.k == kindAccessor {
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
			if b.v.k == kindUninit {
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
func (r *Runtime) globalDeclInstantiation(gd *globalDecl) {
	g := r.global
	for _, name := range gd.lexical {
		if r.globalVar[name] {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
		}
		if _, ok := r.globalLex[name]; ok {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
		}
		if d, ok := r.getOwnProperty(g, name); ok && !d.Configurable {
			panic(r.newSyntaxError("Identifier '%s' has already been declared", r.atoms.goString(name)))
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
	for _, name := range gd.vars {
		if !r.hasOwnProperty(g, name) && r.isExtensible(g) {
			nd := PropertyDescriptor{Value: Undefined, Writable: true, Enumerable: true, Configurable: gd.isEval,
				HasValue: true, HasWritable: true, HasEnumerable: true, HasConfigurable: true}
			r.definePropertyOrThrow(g, name, &nd)
		}
		if !gd.isEval {
			r.globalVar[name] = true
		}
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
	if u.k == KindObject {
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
	var cells []*Cell
	if len(fc.captures) > 0 {
		cells = make([]*Cell, len(fc.captures))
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
	}
	return r.newClosure(fc, fr.inst.child(fr.code, idx), cells)
}

// createClass implements the core of §15.7.14 ClassDefinitionEvaluation.
func (r *Runtime) createClass(idx int, fr *frame, hasHeritage bool, heritage Value) (*Object, *Object) {
	protoParent := r.objectProto
	ctorParent := r.functionProto
	if hasHeritage {
		if heritage.k == KindNull {
			protoParent = nil
		} else {
			if heritage.k != KindObject || heritage.obj().flags&objConstructor == 0 {
				panic(r.newTypeError("parent class must be a constructor"))
			}
			pp := r.get(heritage.obj(), atomPrototype, heritage)
			if pp.k == KindObject {
				protoParent = pp.obj()
			} else if pp.k == KindNull {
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
	c := ctor.internal.(*closure)
	c.home = proto
	r.addProp(ctor, atomPrototype, objVal(proto), 0)
	r.addProp(proto, atomConstructor, objVal(ctor), propHidden)
	return ctor, proto
}

// superCall implements SuperCall evaluation (§13.3.7.1).
func (r *Runtime) superCall(fn, newTarget Value, args []Value) Value {
	f := fn.obj()
	superCtor := r.getPrototypeOf(f)
	if superCtor == nil || superCtor.flags&objConstructor == 0 {
		panic(r.newTypeError("parent class must be a constructor"))
	}
	if newTarget.k != KindObject {
		panic(r.newSyntaxError("'super' keyword unexpected here"))
	}
	return r.construct(superCtor, args, newTarget.obj())
}

// ---------------------------------------------------------------------------
// arguments objects (§10.4.4)

type argumentsData struct {
	cells  []*Cell // mapped parameter cells (nil entries are unmapped)
	mapped bool
}

// mappedArguments is a mapped arguments object with what it refers to.
type mappedArguments struct {
	Object
	data  argumentsData
	slots [3]Value
}

func (r *Runtime) createArguments(fr *frame, mapped bool) *Object {
	vals := make([]Value, len(fr.args))
	copy(vals, fr.args)
	if mapped {
		if r.argumentsShape == nil {
			o := &Object{shape: r.rootShape}
			r.addProp(o, atomLength, Undefined, propHidden)
			r.addProp(o, symIterator, Undefined, propHidden)
			r.addProp(o, atomCallee, Undefined, propHidden)
			r.argumentsShape = o.shape
		}
		m := &mappedArguments{slots: [3]Value{Number(float64(len(vals))), objVal(r.arrayProtoValues), objVal(fr.fnObj)}}
		m.Object = Object{shape: r.argumentsShape, proto: r.objectProto, class: classArguments, flags: objExtensible | objFastArray, arr: vals,
			slots: m.slots[:], internal: &m.data, exotic: argumentsExotic{}}
		m.data = argumentsData{mapped: true, cells: make([]*Cell, len(vals))}
		pc := fr.code.paramCells
		for i := range min(len(vals), len(pc)) {
			if pc[i] >= 0 {
				m.data.cells[i] = fr.cells[pc[i]]
			}
		}
		return &m.Object
	}
	o := &Object{shape: r.rootShape, proto: r.objectProto, class: classArguments, flags: objExtensible | objFastArray, arr: vals}
	r.addProp(o, atomLength, Number(float64(len(vals))), propHidden)
	r.addProp(o, symIterator, objVal(r.arrayProtoValues), propHidden)
	acc := accessorVal(&accessor{get: r.throwTypeErrorFn, set: r.throwTypeErrorFn})
	r.addProp(o, atomCallee, acc, propAccessor)
	return o
}

// argumentsExotic implements the mapped arguments exotic object.
type argumentsExotic struct{ baseExotic }

func (argumentsExotic) mappedCell(o *Object, key Atom) *Cell {
	if !key.isIndex() {
		return nil
	}
	ad := o.internal.(*argumentsData)
	i := int(key.index())
	if i < len(ad.cells) {
		return ad.cells[i]
	}
	return nil
}

func (argumentsExotic) unmap(o *Object, key Atom) {
	ad := o.internal.(*argumentsData)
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
	if receiver.k == KindObject && receiver.obj() == o {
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
