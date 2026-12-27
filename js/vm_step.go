package js

import "slices"

// stepOp performs in, the instruction of fr at fr.pc: any that neither leaves
// the function nor suspends it. sp is the height of the operand stack; it
// returns the next instruction and the new height. The interpreter's loop
// (runInner) has the fast paths of the common instructions and comes here
// for the rest; compiled code leaves for it (jit_run.go).
func (r *Runtime) stepOp(fr *frame, in *instr, sp int) (int, int) {
	code := fr.code
	pc := fr.pc + 1
	consts := code.consts
	stack := fr.stack
	regs := fr.regs
	strict := in.strict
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
		stack[sp] = Int(int64(in.a))
		sp++
	case OpConst:
		stack[sp] = consts[in.a]
		sp++
	case OpThisRaw:
		stack[sp] = fr.this
		sp++
	case OpArgCount:
		stack[sp] = Number(float64(len(fr.args)))
		sp++
	case OpGetArg:
		stack[sp-1] = r.getArgument(fr, stack[sp-1], in.a == 1)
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
		if v.isUninit() {
			r.throwUninit(in.b)
		}
		stack[sp] = v
		sp++
	case OpPutLocChk:
		if regs[in.a].isUninit() {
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
		if v.isUninit() {
			r.throwUninit(in.b)
		}
		stack[sp] = v
		sp++
	case OpPutCellChk:
		c := fr.cells[in.a]
		if c.v.isUninit() {
			r.throwUninit(in.b)
		}
		sp--
		c.v = stack[sp]
	case OpNewCell:
		if in.c > 0 {
			// The variables of a scope live as long as each other.
			block := make([]Cell, in.c+1)
			for i := range block {
				if in.b != 1 {
					block[i].v = uninit
				}
				fr.cells[int(in.a)+i] = &block[i]
			}
		} else if in.b == 1 {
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
		if v.isUninit() {
			r.throwUninit(in.b)
		}
		stack[sp] = v
		sp++
	case OpPutCloChk:
		c := fr.clo.cells[in.a]
		if c.v.isUninit() {
			r.throwUninit(in.b)
		}
		sp--
		c.v = stack[sp]
	case OpResolveGlobal:
		key := Atom(in.a)
		b, i := r.lookupGlobal(key)
		stack[sp] = Undefined
		if b == nil && i < 0 && !r.hasProperty(r.global, key) {
			stack[sp] = uninit
		}
		sp++
	case OpCheckGlobal:
		sp--
		if stack[sp-1].isUninit() {
			panic(r.newReferenceError("%s is not defined", r.atoms.goString(Atom(in.a))))
		}
		stack[sp-1] = stack[sp]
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
		if !stack[sp].isUninit() {
			panic(r.newReferenceError("'this' can be initialized only once"))
		}
	case OpCheckThisInit:
		if stack[sp-1].isUninit() {
			panic(r.newReferenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor"))
		}
	case OpGlobalDecl:
		r.globalDeclInstantiation(code.extra.globalDecls[in.a], regs)

	case OpWithGet:
		sp--
		obj := stack[sp].obj()
		if r.withHas(obj, Atom(in.a)) {
			stack[sp] = r.withGetValue(obj, Atom(in.a), strict)
			sp++
			pc = int(in.b)
		}
	case OpWithGetRef, OpWithResolve:
		sp--
		obj := stack[sp].obj()
		if r.withHas(obj, Atom(in.a)) {
			if in.op == OpWithGetRef && obj.class == classVarObject {
				stack[sp] = Undefined
			}
			sp++
			if in.op == OpWithGetRef || in.c != 0 {
				stack[sp] = r.withGetValue(obj, Atom(in.a), strict)
				sp++
			}
			pc = int(in.b)
		}
	case OpWithPut:
		sp--
		if base := stack[sp-1]; base.IsUndefined() {
			stack[sp-1] = stack[sp]
		} else if base.isUninit() {
			panic(r.newReferenceError("%s is not defined", r.atoms.goString(Atom(in.a))))
		} else {
			obj, key := base.obj(), Atom(in.a)
			// SetMutableBinding checks the property again on the original
			// object. It does not look at unscopables or outer scopes.
			if !r.hasProperty(obj, key) && strict {
				panic(r.newReferenceError("%s is not defined", r.atoms.goString(key)))
			}
			if !r.set(obj, key, stack[sp], base) && strict {
				panic(r.setFailure(obj, key))
			}
			sp--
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
		if obj.IsObject() {
			this := obj
			if in.c != 0 {
				this = stack[sp-2]
			}
			o := obj.obj()
			if Atom(in.a) == atomLength {
				fr.inst.noteLength(code, fr.pc, o)
			}
			c := &fr.inst.caches[in.b]
			if o.shape == c.shape {
				if c.holder == nil {
					if v := o.slots[c.idx]; !v.isLazy() {
						stack[sp-1] = v
						return pc, sp
					}
				} else if o.proto == c.proto && c.epoch == r.protoEpoch {
					v := c.holder.slots[c.idx]
					if v.isAccessor() {
						v = r.callGetter(v, this, Atom(in.a))
					}
					stack[sp-1] = v
					return pc, sp
				}
			}
			stack[sp-1] = r.getFieldCached(o, Atom(in.a), this, c)
		} else {
			stack[sp-1] = r.getPrimitiveField(obj, Atom(in.a), &fr.inst.caches[in.b])
		}
	case OpGetField2:
		obj := stack[sp-1]
		if obj.IsObject() {
			o := obj.obj()
			if Atom(in.a) == atomLength {
				fr.inst.noteLength(code, fr.pc, o)
			}
			c := &fr.inst.caches[in.b]
			if o.shape == c.shape && c.holder == nil && !o.slots[c.idx].isLazy() {
				stack[sp] = o.slots[c.idx]
			} else if o.shape == c.shape && c.holder != nil && o.proto == c.proto && c.epoch == r.protoEpoch {
				v := c.holder.slots[c.idx]
				if v.isAccessor() {
					v = r.callGetter(v, obj, Atom(in.a))
				}
				stack[sp] = v
			} else {
				stack[sp] = r.getFieldCached(o, Atom(in.a), obj, c)
			}
		} else {
			stack[sp] = r.getPrimitiveField(obj, Atom(in.a), &fr.inst.caches[in.b])
		}
		sp++
	case OpPutField:
		sp -= 2
		obj := stack[sp]
		if obj.IsObject() {
			o := obj.obj()
			c := &fr.inst.caches[in.b]
			if o.shape == c.shape {
				if c.holder == nil && c.next == nil {
					o.slots[c.idx] = stack[sp+1]
					return pc, sp
				}
				if o.proto == c.proto && c.epoch == r.protoEpoch {
					if c.next != nil {
						if o.flags&objExtensible != 0 {
							o.shape = c.next
							if len(o.slots) == cap(o.slots) {
								r.growRoom(o)
							}
							o.slots = append(o.slots, stack[sp+1])
							r.protoChanged(o)
							return pc, sp
						}
					} else if v := c.holder.slots[c.idx]; v.isAccessor() && v.accessor().set != nil {
						r.callObj(v.accessor().set, obj, []Value{stack[sp+1]})
						return pc, sp
					}
				}
			}
			r.putFieldCached(o, Atom(in.a), stack[sp+1], strict, c)
			return pc, sp
		}
		r.putField(obj, Atom(in.a), stack[sp+1], strict)
	case OpGetElem:
		sp--
		if o := &stack[sp-1]; !stack[sp].IsNumber() {
			fr.inst.note(code, fr.pc)
		} else if o.IsObject() {
			fr.inst.noteElem(code, fr.pc, o.obj())
		}
		stack[sp-1] = r.getElem(stack[sp-1], stack[sp])
	case OpGetElem2:
		if o := &stack[sp-2]; !stack[sp-1].IsNumber() {
			fr.inst.note(code, fr.pc)
		} else if o.IsObject() {
			fr.inst.noteElem(code, fr.pc, o.obj())
		}
		stack[sp-1] = r.getElem(stack[sp-2], stack[sp-1])
	case OpPutElem:
		sp -= 3
		if in.c != 0 {
			r.createDataPropertyOrThrow(stack[sp].obj(), r.toPropertyKey(stack[sp+1]), stack[sp+2])
			break
		}
		if o := &stack[sp]; !stack[sp+1].IsNumber() {
			fr.inst.note(code, fr.pc)
		} else if o.IsObject() {
			fr.inst.noteElem(code, fr.pc, o.obj())
		}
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
	case OpSuperCtor:
		stack[sp-1] = ObjectValue(r.getPrototypeOf(stack[sp-1].obj()))
	case OpSuperBase:
		stack[sp-1] = objVal(r.superObject(stack[sp-2], stack[sp-1], Atom(in.a)))
	case OpSuperRef:
		stack[sp-2] = ObjectValue(r.superBase(stack[sp-3], stack[sp-2]))
	case OpGetSuper:
		sp -= 2
		stack[sp-1] = r.getSuper(stack[sp-1], stack[sp], stack[sp+1])
	case OpGetSuper2:
		sp--
		stack[sp-1] = r.getSuper(stack[sp-2], stack[sp-1], stack[sp])
	case OpPutSuper:
		sp -= 4
		r.putSuper(stack[sp], stack[sp+1], stack[sp+2], stack[sp+3], strict)
	case OpGetPrivate:
		sp--
		stack[sp-1] = r.getPrivate(stack[sp-1], stack[sp], &fr.inst.caches[in.b])
	case OpGetPrivate2:
		stack[sp-1] = r.getPrivate(stack[sp-2], stack[sp-1], &fr.inst.caches[in.b])
	case OpPutPrivate:
		sp -= 3
		r.putPrivate(stack[sp], stack[sp+1], stack[sp+2], &fr.inst.caches[in.b])
	case OpDefPrivate:
		if in.a == 1 {
			sp--
			r.installPrivateMethods(stack[sp-1], stack[sp], &fr.inst.caches[in.b])
		} else {
			sp -= 2
			r.definePrivateField(stack[sp-1], stack[sp], stack[sp+1], &fr.inst.caches[in.b])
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
			if in.a == 1 {
				panic(r.newTypeError("Cannot set properties of %s (setting '%s')", r.typeofString(obj), r.keyForMessage(stack[sp-1])))
			}
			panic(r.newTypeError("Cannot read properties of %s (reading '%s')", r.typeofString(obj), r.keyForMessage(stack[sp-1])))
		}
		if !stack[sp-1].IsNumber() { // (nobody can tell when it is converted)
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
		sp -= n
		stack[sp] = objVal(r.newArrayOf(stack[sp : sp+n]))
		sp++
	case OpArrayPush:
		sp--
		a := stack[sp-1].obj().dense()
		a.arr = appendElem(a.arr, stack[sp])
	case OpArrayHole:
		a := stack[sp-1].obj().dense()
		a.arr = appendElem(a.arr, empty)
	case OpArraySpread:
		sp--
		a := stack[sp-1].obj().dense()
		a.arr = r.spread(a.arr, stack[sp], in.a == 1, func() string { return r.exprRefText(in.b, consts) })
	case OpObjectLit:
		n := int(in.a)
		pc := &fr.inst.caches[in.c]
		s := pc.next
		if s == nil {
			s = r.rootShape
			for _, k := range code.extra.litKeys[in.b] {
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
		r.defineField(o, Atom(in.a), stack[sp], &fr.inst.caches[in.b])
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
		if p.IsObject() {
			r.setPrototypeOf(stack[sp-1].obj(), p.obj())
		} else if p.IsNull() {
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
		if fn.IsObject() {
			r.setFunctionNameIfAnon(fn.obj(), r.toPropertyKey(stack[sp-2]))
		}
	case OpSetHome:
		sp--
		fn := stack[sp].obj()
		if c := fn.closure(); c != nil {
			c.home = stack[sp-1].obj()
		}
		stack[sp-1] = stack[sp]
	case OpSetPrivateMethod:
		sp -= 2
		sym := stack[sp+1].sym()
		fn := stack[sp].obj()
		kind := in.b & mdKindMask
		if kind != mdGetter && kind != mdSetter {
			sym.member = objVal(fn)
			break
		}
		if !sym.member.isAccessor() {
			sym.member = accessorVal(&accessor{})
		}
		if kind == mdGetter {
			sym.member.accessor().get = fn
		} else {
			sym.member.accessor().set = fn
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
		ctor.closure().fieldInit = stack[sp].obj()
	case OpFieldInit:
		if c := stack[sp-1].obj().closure(); c.fieldInit != nil {
			stack[sp-1] = objVal(c.fieldInit)
		} else {
			sp -= 2
			pc = int(in.a)
		}
	case OpCall:
		argc := int(in.a)
		base := sp - argc - 2
		fn := stack[base+1]
		if !fn.IsObject() || fn.obj().flags&objCallable == 0 {
			r.throwNotFunction(fn, in.b, consts)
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
	case OpNew:
		argc := int(in.a)
		base := sp - argc - 1
		fn := stack[base]
		if !fn.IsObject() || fn.obj().flags&objConstructor == 0 {
			r.throwNotConstructor(fn, in.b, consts)
		}
		if fn.obj() == r.arrayCtor {
			if a := r.newPlainArray(stack[base+1 : sp]); a != nil {
				for i := base + 1; i < sp; i++ {
					stack[i] = Undefined
				}
				stack[base] = objVal(a)
				sp = base + 1
				break
			}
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
		a, b := stack[sp-1], stack[sp]
		if in.a == applyForward {
			receiver := stack[sp+1]
			if r.canForward(a, b, fr.args) {
				stack[sp-1] = r.callObj(a.obj(), receiver, fr.args)
			} else {
				if !b.isCallable() {
					r.throwNotFunction(b, in.b, consts)
				}
				list := r.createArguments(fr, !code.strict)
				stack[sp-1] = r.callObj(b.obj(), a, []Value{receiver, objVal(list)})
			}
			clear(stack[sp : sp+2])
			break
		}
		args := r.arrayToArgs(stack[sp+1])
		switch in.a {
		case 0:
			if !b.IsObject() || b.obj().flags&objCallable == 0 {
				r.throwNotFunction(b, 0, nil)
			}
			stack[sp-1] = r.callObj(b.obj(), a, args)
		case 1:
			if !a.IsObject() || a.obj().flags&objConstructor == 0 {
				r.throwNotConstructor(a, 0, nil)
			}
			stack[sp-1] = r.construct(a.obj(), args, b.obj())
		case 2:
			stack[sp-1] = r.superCall(a, b, args)
		case 3:
			stack[sp-1] = r.evalCall(fr, a, b, args, int(in.b))
		}
	case OpCallSpread:
		base := sp - int(in.a) - 3
		args := r.spread(slices.Clone(stack[base+2:sp-1]), stack[sp-1], true, func() string { return r.exprRefText(in.b, consts) })
		a, b := stack[base], stack[base+1]
		switch in.c {
		case spreadCall:
			if !b.IsObject() || b.obj().flags&objCallable == 0 {
				r.throwNotFunction(b, 0, nil)
			}
			stack[base] = r.callObj(b.obj(), a, args)
		case spreadNew:
			if !a.IsObject() || a.obj().flags&objConstructor == 0 {
				r.throwNotConstructor(a, 0, nil)
			}
			stack[base] = r.construct(a.obj(), args, b.obj())
		case spreadSuper:
			stack[base] = r.superCall(a, b, args)
		}
		sp = base + 1
	case OpSuperCall:
		argc := int(in.a)
		base := sp - argc - 2
		args := make([]Value, argc)
		copy(args, stack[base+2:sp])
		if in.b != 0 {
			args = slices.Clone(fr.args)
		}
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
	case OpJmpFalse, OpJmpTrue:
		sp--
		if toBoolean(stack[sp]) != (in.op == OpJmpTrue) {
			break
		}
		fallthrough
	case OpJmp:
		if int(in.a) < pc && r.interrupted.Load() {
			r.checkInterrupt()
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
		regs[in.b] = Int(int64(pc))
		pc = int(in.a)
	case OpRet:
		pc = int(regs[in.b].num())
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
	case OpUnpackable:
		if n := int(in.a); !r.plainArrays() {
			sp -= n - 1
			stack[sp-1] = objVal(r.newArrayFrom(slices.Clone(stack[sp-1 : sp-1+n])))
			pc = int(in.b)
		}
	case OpUnpack:
		v, n := stack[sp-1], int(in.a)
		if !v.IsObject() || !r.isPlainArrayIteration(v.obj()) || v.obj().flags&objFastArray == 0 {
			pc = int(in.b)
			break
		}
		list := v.obj().elements()
		if had := list; hasHoles(had[:min(n, len(had))]) || in.c != 0 && hasHoles(had) {
			pc = int(in.b)
			break
		}
		sp--
		if in.c != 0 {
			stack[sp] = objVal(r.newArrayFrom(slices.Clone(list[min(n, len(list)):])))
			sp++
		}
		for i := n - 1; i >= 0; i-- {
			if stack[sp] = Undefined; i < len(list) {
				stack[sp] = list[i]
			}
			sp++
		}
	case OpGetIter:
		if in.c != 0 && stack[sp-1].IsObject() {
			if it := r.listIteration(stack[sp-1].obj()); it != nil {
				stack[sp-1] = ptrVal(it)
				break
			}
		}
		if v := stack[sp-1]; in.a != 1 && v.IsObject() && r.isPlainArrayIteration(v.obj()) {
			it := r.newIterRecord()
			it.arr = v.obj()
			stack[sp-1] = ptrVal(it)
			break
		}
		desc := ""
		if in.b != 0 {
			desc = r.exprRefText(in.b, consts)
		}
		stack[sp-1] = ptrVal(r.getIteratorDesc(stack[sp-1], in.a == 1, desc))
	case OpIterNext:
		it := (*iterRecord)(regs[in.a].p)
		if in.c != 0 && it.kind == iterKindEntries {
			it.reuse = r.plainArrays()
		}
		if v, ok := r.iterStep(it); ok {
			stack[sp] = v
			sp++
		} else {
			pc = int(in.b)
			if it.list != nil || it.iter == nil { // the loop's alone, which is over
				r.freeIterRecord(it)
			}
		}
	case OpListNext:
		it := (*iterRecord)(regs[in.a].p)
		if e := it.list.next(); e != nil {
			stack[sp], stack[sp+1] = e.value, e.key
			sp += 2
		} else {
			pc = int(in.b)
			r.freeIterRecord(it)
		}
	case OpIterNextR:
		it := (*iterRecord)(regs[in.a].p)
		stack[sp] = r.call(it.next, objVal(it.iter))
		sp++
	case OpIterResult:
		res := stack[sp-1]
		if !res.IsObject() {
			panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(stack[sp-1])))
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
		if it.iter == nil {
			r.freeIterRecord(it)
		}
	case OpIterCloseQ:
		it := (*iterRecord)(regs[in.a].p)
		r.iteratorCloseQuiet(it)
	case OpAsyncIterClose:
		it := (*iterRecord)(regs[in.a].p)
		m := r.getMethod(objVal(it.iter), atomReturn)
		if m.IsUndefined() {
			pc = int(in.b)
		} else {
			stack[sp] = r.call(m, objVal(it.iter))
			sp++
		}
	case OpCheckObject:
		if !stack[sp-1].IsObject() {
			panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(stack[sp-1])))
		}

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
		fr.ysMode = uint8(mode)
		res, jump := r.yieldStarStep(it, mode, received, in.c != 0)
		if jump {
			pc = int(in.b)
		} else {
			stack[sp-1] = res
		}
	case OpYieldStarResult:
		res := stack[sp-1]
		if !res.IsObject() {
			panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(stack[sp-1])))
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
		if v.IsNumber() {
			stack[sp-1] = Number(-v.num())
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.negate(v)
		}
	case OpPlus:
		v := stack[sp-1]
		if !v.IsNumber() {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = Number(r.toNumber(v))
		}
	case OpBitNot:
		if !stack[sp-1].IsNumber() {
			fr.inst.note(code, fr.pc)
		}
		v := r.toNumeric(stack[sp-1])
		if v.IsNumber() {
			stack[sp-1] = Number(float64(^toInt32f(v.num())))
		} else {
			stack[sp-1] = bigVal(bigNot(v.big()))
		}
	case OpInc:
		v := stack[sp-1]
		if v.IsNumber() {
			stack[sp-1] = Number(v.num() + 1)
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.incDec(v, 1)
		}
	case OpDec:
		v := stack[sp-1]
		if v.IsNumber() {
			stack[sp-1] = Number(v.num() - 1)
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.incDec(v, -1)
		}
	case OpToNumeric:
		if !stack[sp-1].IsNumber() {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.toNumeric(stack[sp-1])
		}
	case OpAdd:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(a.num() + b.num())
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.addValues(a, b)
		}
	case OpSub:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(a.num() - b.num())
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.arith(opSub, a, b)
		}
	case OpMul:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(a.num() * b.num())
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.arith(opMul, a, b)
		}
	case OpDiv:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(a.num() / b.num())
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.arith(opDiv, a, b)
		}
	case OpMod:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(jsMod(a.num(), b.num()))
		} else {
			fr.inst.note(code, fr.pc)
			stack[sp-1] = r.arith(opMod, a, b)
		}
	case OpPow:
		sp--
		if !stack[sp-1].IsNumber() || !stack[sp].IsNumber() {
			fr.inst.note(code, fr.pc)
		}
		stack[sp-1] = r.arith(opPow, stack[sp-1], stack[sp])
	case OpShl, OpSar, OpShr, OpBitAnd, OpBitOr, OpBitXor:
		sp--
		a, b := stack[sp-1], stack[sp]
		op := int(in.op-OpShl) + opShl
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Number(numberOp(op, a.num(), b.num()))
		} else {
			fr.inst.note(code, fr.pc)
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
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Bool(a.num() < b.num())
		} else {
			fr.inst.note(code, fr.pc)
			lt, ok := r.isLessThan(a, b, true)
			stack[sp-1] = Bool(ok && lt)
		}
	case OpGt:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Bool(a.num() > b.num())
		} else {
			fr.inst.note(code, fr.pc)
			lt, ok := r.isLessThan(b, a, false)
			stack[sp-1] = Bool(ok && lt)
		}
	case OpLe:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Bool(a.num() <= b.num())
		} else {
			fr.inst.note(code, fr.pc)
			lt, ok := r.isLessThan(b, a, false)
			stack[sp-1] = Bool(ok && !lt)
		}
	case OpGe:
		sp--
		a, b := stack[sp-1], stack[sp]
		if a.IsNumber() && b.IsNumber() {
			stack[sp-1] = Bool(a.num() >= b.num())
		} else {
			fr.inst.note(code, fr.pc)
			lt, ok := r.isLessThan(a, b, true)
			stack[sp-1] = Bool(ok && !lt)
		}
	case OpInstanceof:
		sp--
		stack[sp-1] = Bool(r.instanceofCached(stack[sp-1], stack[sp], &fr.inst.caches[in.b]))
	case OpIn:
		sp--
		obj := stack[sp]
		if !stack[sp-1].IsNumber() {
			fr.inst.note(code, fr.pc)
		} else if obj.IsObject() && hasElem(obj.obj(), stack[sp-1].num()) {
			stack[sp-1] = True
			break
		}
		if !obj.IsObject() {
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
		if v := stack[sp-1]; !v.IsString() {
			stack[sp-1] = strVal(r.toString(v))
		}
	case OpTemplateObject:
		stack[sp] = objVal(r.getTemplateObject((*templateSite)(consts[in.a].p)))
		sp++
	case OpRegExp:
		ext := r.regexpLiteralExt(consts[in.a].str(), consts[in.b].str())
		// Optimized exits have a fixed continuation. Only advance past
		// the following call when execution resumes at the returned PC.
		if fr.opt == 0 && !fr.inPlace && fr.inl == 0 && pc < len(code.code) && Trace == nil && len(r.frames)+2 < r.maxDepth {
			switch code.code[pc].op {
			case OpCall:
				if next, ok := r.matchLiteral(stack[:sp], code.code[pc], ext); ok {
					return pc + 1, next
				}
			case OpGetField2:
				if v, ok := r.literalMethod(fr, code.code[pc:], ext); ok {
					stack[sp] = v
					return pc + 3, sp + 1
				}
			}
		}
		stack[sp] = objVal(r.newRegExpOf(ext))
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
		if stack[sp-1].IsNullish() && fr.code.ofEngine() {
			switch name := fr.code.name; name {
			case "flatMap", "at", "includes": // (as in V8)
			default:
				panic(r.newTypeError("Array.prototype.%s called on null or undefined", name))
			}
		}
		stack[sp-1] = objVal(r.toObject(stack[sp-1]))
	case OpToLength:
		stack[sp-1] = Number(float64(r.toLength(stack[sp-1])))
	case OpCallable:
		if v := stack[sp-1]; !v.isCallable() {
			panic(r.newTypeError("%s is not a function", r.callbackDesc(v)))
		}
	case OpBuiltin:
		args := stack[sp-int(in.b) : sp]
		v := r.builtinHelper(in.a, args)
		clear(args)
		sp -= int(in.b) - 1
		stack[sp-1] = v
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
			ds.suppress(r, stack[sp])
		}
		v, more := ds.next(r)
		if !more {
			ds.rethrow(r)
		}
		regs[in.c], stack[sp] = v, Bool(more)
		sp++
	default:
		panic(r.newErrorException(errInternal, "invalid opcode %s", []any{in.op}))
	}
	return pc, sp
}
