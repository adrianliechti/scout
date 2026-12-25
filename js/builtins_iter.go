package js

// Iterator prototypes, array/string iterators and iterator helpers.

const (
	iterKindKeys = iota
	iterKindValues
	iterKindEntries
)

type arrayIterState struct {
	obj   Value
	kind  int
	index int
	done  bool
}

func (r *Runtime) initIterators() {
	r.iteratorProto = r.newObjectProto(r.objectProto, classObject)
	ip := r.iteratorProto
	r.iteratorSelf = r.defineFuncSym(ip, symIterator, "[Symbol.iterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		return this
	})
	r.asyncIteratorProto = r.newObjectProto(r.objectProto, classObject)
	r.defineFuncSym(r.asyncIteratorProto, symAsyncIterator, "[Symbol.asyncIterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		return this
	})
	// %AsyncIteratorPrototype%[@@asyncDispose] (explicit resource management)
	r.defineFuncSym(r.asyncIteratorProto, symAsyncDispose, "[Symbol.asyncDispose]", 0, func(r *Runtime, this Value, args []Value) Value {
		cap := r.newPromiseCapability(objVal(r.promiseCtor))
		exc := r.tryCall(func() {
			m := r.getMethod(this, atomReturn)
			if m.IsUndefined() {
				cap.doResolve(r, Undefined)
				return
			}
			res := r.call(m, this)
			p := r.promiseResolve(r.promiseCtor, res)
			onOK := r.newNativeFunc("", 1, func(r *Runtime, _ Value, _ []Value) Value { return Undefined })
			r.performPromiseThen(p.obj(), objVal(onOK), Undefined, cap)
		})
		if exc != nil {
			cap.doReject(r, exc.val)
		}
		return cap.promise
	})
	// %ArrayIteratorPrototype%
	aip := r.newObjectProto(ip, classObject)
	r.arrayIteratorProto = aip
	r.arrayIterNext = r.defineNext(aip, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		if !this.IsObject() {
			panic(r.newTypeError("not an Array Iterator"))
		}
		st, ok := this.obj().internal().(*arrayIterState)
		if !ok || this.obj().class != classIterator {
			panic(r.newTypeError("not an Array Iterator"))
		}
		if st.done {
			return Undefined, stepDone
		}
		// The length getter can reenter next on this iterator.
		i := st.index
		o := st.obj.obj()
		var n int
		if o.class == classTypedArray {
			ta := o.internal().(*typedArray)
			if ta.isOutOfBounds(r) {
				panic(r.newTypeError("TypedArray is detached or out of bounds"))
			}
			n = ta.length(r)
		} else {
			n = int(r.toLength(r.get(o, atomLength, st.obj)))
		}
		if i >= n {
			st.done = true
			return Undefined, stepDone
		}
		st.index = i + 1
		switch st.kind {
		case iterKindKeys:
			return Number(float64(i)), stepValue
		case iterKindValues:
			return r.get(o, r.keyOf(int64(i)), st.obj), stepValue
		}
		v := r.get(o, r.keyOf(int64(i)), st.obj)
		return objVal(r.newArrayFrom([]Value{Number(float64(i)), v})), stepValue
	})
	r.setOwn(aip, symToStringTag, StringValue("Array Iterator"), propConfigurable)
	aip.shape = aip.shape.cloneDict() // (one that it has alone: see watchPut)

	// %AsyncFromSyncIteratorPrototype%
	afs := r.newObjectProto(r.asyncIteratorProto, classObject)
	r.asyncFromSyncIteratorProto = afs
	afsMethod := func(name string, mode int) {
		r.defineFunc(afs, name, 1, func(r *Runtime, this Value, args []Value) Value {
			cap := r.newNativeCapability()
			it := this.obj().internal().(*iterRecord)
			var res Value
			exc := r.tryCall(func() {
				iter := objVal(it.iter)
				switch mode {
				case resumeNext:
					if len(args) > 0 {
						res = r.call(it.next, iter, args[0])
					} else {
						res = r.call(it.next, iter)
					}
				case resumeReturn:
					m := r.getMethod(iter, atomReturn)
					if m.IsUndefined() {
						res = objVal(r.createIterResult(arg(args, 0), true))
						return
					}
					if len(args) > 0 {
						res = r.call(m, iter, args[0])
					} else {
						res = r.call(m, iter)
					}
				case resumeThrow:
					m := r.getMethod(iter, atomThrow)
					if m.IsUndefined() {
						r.iteratorClose(it)
						panic(r.newTypeError("The iterator does not provide a 'throw' method"))
					}
					res = r.call(m, iter, arg(args, 0))
				}
				if !res.IsObject() {
					panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(res)))
				}
			})
			if exc != nil {
				cap.doReject(r, exc.val)
				return cap.promise
			}
			r.asyncFromSyncContinuation(res.obj(), cap, it, mode != resumeReturn)
			return cap.promise
		})
	}
	afsMethod("next", resumeNext)
	afsMethod("return", resumeReturn)
	afsMethod("throw", resumeThrow)

	// Iterator constructor
	var ctor *Object
	ctor = r.newNativeCtor("Iterator", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		if nt == nil || nt == ctor {
			panic(r.newTypeError("Iterator cannot be constructed directly"))
		}
		return objVal(r.ordinaryCreateFromConstructor(nt, r.iteratorProto, classObject))
	}, ip)
	r.setOwn(r.global, r.atoms.internGo("Iterator"), objVal(ctor), propHidden)
	// SetterThatIgnoresPrototypeProperties (§27.1.3.2.1.1)
	setter := func(key Atom) nativeFn {
		return func(r *Runtime, this Value, args []Value) Value {
			if !this.IsObject() {
				panic(r.newTypeError("not an object"))
			}
			o := this.obj()
			if o == ip {
				panic(r.newTypeError("cannot set %s on Iterator.prototype", r.atoms.goString(key)))
			}
			if _, has := r.getOwnProperty(o, key); !has {
				r.createDataPropertyOrThrow(o, key, arg(args, 0))
			} else if !r.set(o, key, arg(args, 0), this) {
				r.throwReadOnly(o, key)
			}
			return Undefined
		}
	}
	r.defineGetter(ip, symToStringTag, "[Symbol.toStringTag]", func(r *Runtime, this Value, args []Value) Value {
		return StringValue("Iterator")
	}, setter(symToStringTag))
	r.defineGetter(ip, atomConstructor, "constructor", func(r *Runtime, this Value, args []Value) Value {
		return objVal(ctor)
	}, setter(atomConstructor))
	r.defineFuncSym(ip, symDispose, "[Symbol.dispose]", 0, func(r *Runtime, this Value, args []Value) Value {
		if m := r.getMethod(this, atomReturn); !m.IsUndefined() {
			r.call(m, this)
		}
		return Undefined
	})
}

func (r *Runtime) iteratorCtorObj() *Object {
	v := r.get(r.iteratorProto, atomConstructor, objVal(r.iteratorProto))
	if v.IsObject() {
		return v.obj()
	}
	return nil
}

// asyncFromSyncContinuation implements §27.1.6.4 AsyncFromSyncIteratorContinuation.
func (r *Runtime) asyncFromSyncContinuation(result *Object, cap *promiseCapability, it *iterRecord, closeOnRejection bool) {
	var done bool
	var value Value
	var vp *Object
	exc := r.tryCall(func() {
		done = toBoolean(r.get(result, atomDone, objVal(result)))
		value = r.get(result, atomValue, objVal(result))
	})
	if exc != nil {
		cap.doReject(r, exc.val)
		return
	}
	// Only an abrupt PromiseResolve, not a failed read of done or value,
	// closes the still-open synchronous iterator here.
	if exc = r.tryCall(func() { vp = r.promiseResolveIntrinsic(value) }); exc != nil {
		if !done && closeOnRejection {
			r.iteratorCloseQuiet(it)
		}
		cap.doReject(r, exc.val)
		return
	}
	r.performPromiseThenNative(vp, func(v Value) Value {
		cap.doResolve(r, objVal(r.createIterResult(v, done)))
		return Undefined
	}, func(e Value) Value {
		if !done && closeOnRejection {
			r.iteratorCloseQuiet(it)
		}
		cap.doReject(r, e)
		return Undefined
	})
}

// createAsyncFromSyncIterator implements §27.1.6.1.
func (r *Runtime) createAsyncFromSyncIterator(sync *iterRecord) *iterRecord {
	o := r.newObjectProto(r.asyncFromSyncIteratorProto, classAsyncFromSyncIterator)
	o.extend().internal = sync
	next := r.get(r.asyncFromSyncIteratorProto, atomNext, objVal(o))
	return &iterRecord{iter: o, next: next}
}

// newArrayIterator implements §23.1.5.1 CreateArrayIterator.
func (r *Runtime) newArrayIterator(obj Value, kind int) *Object {
	o := r.newObjectProto(r.arrayIteratorProto, classIterator)
	o.extend().internal = &arrayIterState{obj: obj, kind: kind}
	return o
}

// ---------------------------------------------------------------------------
// Iterator helpers (§27.1.3.2)

type iterHelper struct {
	underlying *iterRecord
	next       func() (Value, bool) // returns value, done
	done       bool
	running    bool
	// onReturn replaces closing underlying in return() (helpers with
	// several or changing underlying iterators)
	onReturn func()
	started  bool // left suspended-start
}

func (r *Runtime) initIteratorHelpers() {
	ip := r.iteratorProto
	hp := r.newObjectProto(ip, classObject)
	r.iteratorHelperProto = hp
	r.setOwn(hp, symToStringTag, StringValue("Iterator Helper"), propConfigurable)
	thisHelper := func(v Value) *iterHelper {
		if v.IsObject() {
			if h, ok := v.obj().internal().(*iterHelper); ok {
				return h
			}
		}
		panic(r.newTypeError("not an Iterator Helper"))
	}
	r.defineNext(hp, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		h := thisHelper(this)
		if h.running {
			panic(r.newTypeError("iterator helper is already running"))
		}
		if h.done {
			return Undefined, stepDone
		}
		h.running = true
		h.started = true
		var v Value
		var done bool
		exc := r.tryCall(func() { v, done = h.next() })
		h.running = false
		if exc != nil {
			h.done = true
			panic(exc)
		}
		if done {
			h.done = true
			return Undefined, stepDone
		}
		return v, stepValue
	})
	r.defineFunc(hp, "return", 0, func(r *Runtime, this Value, args []Value) Value {
		h := thisHelper(this)
		if h.running {
			panic(r.newTypeError("iterator helper is already running"))
		}
		if !h.done {
			if !h.started {
				h.done = true // completed before the iterators are closed
			} else {
				h.running = true // executing: re-entrant calls throw
			}
			exc := r.tryCall(func() {
				if h.onReturn != nil {
					h.onReturn()
				} else if h.underlying != nil {
					r.iteratorClose(h.underlying)
				}
			})
			h.running = false
			h.done = true
			if exc != nil {
				panic(exc)
			}
		}
		return objVal(r.createIterResult(Undefined, true))
	})
	getDirect := func(this Value) *iterRecord {
		if !this.IsObject() {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		return &iterRecord{iter: this.obj(), next: r.get(this.obj(), atomNext, this)}
	}
	newHelper := func(u *iterRecord, next func() (Value, bool)) Value {
		o := r.newObjectProto(hp, classIterator)
		o.extend().internal = &iterHelper{underlying: u, next: next}
		return objVal(o)
	}
	argError := func(this Value, exc *Exception) {
		r.iteratorCloseQuiet(&iterRecord{iter: this.obj()})
		panic(exc)
	}
	checkFn := func(this Value, f Value) {
		if !this.IsObject() {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		if !f.isCallable() {
			argError(this, r.newTypeError("callback is not a function"))
		}
	}
	callClose := func(u *iterRecord, f Value, args ...Value) (res Value) {
		if exc := r.tryCall(func() { res = r.call(f, Undefined, args...) }); exc != nil {
			r.iteratorCloseQuiet(u)
			panic(exc)
		}
		return
	}
	r.defineFunc(ip, "map", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		return newHelper(u, func() (Value, bool) {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			res := callClose(u, f, v, Number(float64(n)))
			n++
			return res, false
		})
	})
	r.defineFunc(ip, "filter", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		return newHelper(u, func() (Value, bool) {
			for {
				v, ok := r.iterStep(u)
				if !ok {
					return Undefined, true
				}
				res := callClose(u, f, v, Number(float64(n)))
				n++
				if toBoolean(res) {
					return v, false
				}
			}
		})
	})
	limitArg := func(this Value, v Value) float64 {
		if !this.IsObject() {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		var n float64
		if exc := r.tryCall(func() { n = r.toNumber(v) }); exc != nil {
			argError(this, exc)
		}
		if n != n {
			argError(this, r.newRangeError("invalid limit"))
		}
		l := r.toIntegerOrInfinity(Number(n))
		if l < 0 || l > 1<<53-1 && l != posInf {
			argError(this, r.newRangeError("invalid limit"))
		}
		return l
	}
	r.defineFunc(ip, "take", 1, func(r *Runtime, this Value, args []Value) Value {
		limit := limitArg(this, arg(args, 0))
		u := getDirect(this)
		remaining := limit
		return newHelper(u, func() (Value, bool) {
			if remaining == 0 {
				r.iteratorClose(u)
				return Undefined, true
			}
			if remaining != posInf {
				remaining--
			}
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			return v, false
		})
	})
	r.defineFunc(ip, "drop", 1, func(r *Runtime, this Value, args []Value) Value {
		limit := limitArg(this, arg(args, 0))
		u := getDirect(this)
		remaining := limit
		return newHelper(u, func() (Value, bool) {
			for remaining > 0 {
				if remaining != posInf {
					remaining--
				}
				if !r.iterStepNoValue(u) {
					return Undefined, true
				}
			}
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			return v, false
		})
	})
	r.defineFunc(ip, "flatMap", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		var inner *iterRecord
		o := newHelper(u, func() (Value, bool) {
			for {
				if inner != nil {
					var v Value
					var ok bool
					if exc := r.tryCall(func() { v, ok = r.iterStep(inner) }); exc != nil {
						r.iteratorCloseQuiet(u)
						panic(exc)
					}
					if ok {
						return v, false
					}
					inner = nil
				}
				v, ok := r.iterStep(u)
				if !ok {
					return Undefined, true
				}
				mapped := callClose(u, f, v, Number(float64(n)))
				n++
				if exc := r.tryCall(func() { inner = r.flattenableNoStrings(mapped) }); exc != nil {
					r.iteratorCloseQuiet(u)
					panic(exc)
				}
			}
		})
		o.obj().internal().(*iterHelper).onReturn = func() {
			if in := inner; in != nil {
				inner = nil
				if exc := r.tryCall(func() { r.iteratorClose(in) }); exc != nil {
					r.iteratorCloseQuiet(u)
					panic(exc)
				}
			}
			r.iteratorClose(u)
		}
		return o
	})
	reduceLike := func(name string, body func(u *iterRecord, f Value, args []Value) Value) {
		r.defineFunc(ip, name, 1, func(r *Runtime, this Value, args []Value) Value {
			f := arg(args, 0)
			checkFn(this, f)
			return body(getDirect(this), f, args)
		})
	}
	reduceLike("forEach", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined
			}
			callClose(u, f, v, Number(float64(n)))
			n++
		}
	})
	reduceLike("some", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return False
			}
			if toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return True
			}
			n++
		}
	})
	reduceLike("every", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return True
			}
			if !toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return False
			}
			n++
		}
	})
	reduceLike("find", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined
			}
			if toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return v
			}
			n++
		}
	})
	reduceLike("reduce", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		var acc Value
		if len(args) > 1 {
			acc = args[1]
		} else {
			v, ok := r.iterStep(u)
			if !ok {
				panic(r.newTypeError("reduce of empty iterator with no initial value"))
			}
			acc = v
			n = 1
		}
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return acc
			}
			acc = callClose(u, f, acc, v, Number(float64(n)))
			n++
		}
	})
	r.defineFunc(ip, "join", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("Iterator.prototype.join called on non-object"))
		}
		// Coercion errors close the receiver, including when the separator
		// throws before we read next. Errors from next itself propagate.
		it := iterRecord{iter: this.obj()}
		convert := func(v Value) (s *String) {
			if v.IsString() {
				return v.str()
			}
			if exc := r.tryCall(func() { s = r.toString(v) }); exc != nil {
				r.iteratorCloseQuiet(&it)
				panic(exc)
			}
			return s
		}
		sep := asciiString(",")
		if v := arg(args, 0); !v.IsUndefined() {
			sep = convert(v)
		}
		it.next = r.get(it.iter, atomNext, this)
		var b stringBuilder
		write := func(s *String) {
			if s.Len() > maxStringLength-b.len() {
				argError(this, r.newRangeError("Invalid string length"))
			}
			b.writeString(s)
		}
		for first := true; ; first = false {
			v, ok := r.iterStep(&it)
			if !ok {
				return strVal(b.String())
			}
			if !first {
				write(sep)
			}
			if !v.IsNullish() {
				write(convert(v))
			}
		}
	})
	r.defineFunc(ip, "toArray", 0, func(r *Runtime, this Value, args []Value) Value {
		u := getDirect(this)
		var vals []Value
		for {
			v, ok := r.iterStep(u)
			if !ok {
				if vals == nil {
					vals = []Value{}
				}
				return objVal(r.newArrayFrom(vals))
			}
			vals = append(vals, v)
		}
	})
	// Iterator.from
	ctor := r.iteratorCtorObj()
	wp := r.newObjectProto(ip, classObject)
	r.wrapForValidIteratorProto = wp
	thisWrapped := func(this Value) *iterRecord {
		if this.IsObject() {
			if w, ok := this.obj().internal().(wrappedIter); ok {
				return w.iterRecord
			}
		}
		panic(r.newTypeError("not a wrapped iterator"))
	}
	r.defineFunc(wp, "next", 0, func(r *Runtime, this Value, args []Value) Value {
		it := thisWrapped(this)
		return r.call(it.next, objVal(it.iter))
	})
	r.defineFunc(wp, "return", 0, func(r *Runtime, this Value, args []Value) Value {
		it := thisWrapped(this)
		m := r.getMethod(objVal(it.iter), atomReturn)
		if m.IsUndefined() {
			return objVal(r.createIterResult(Undefined, true))
		}
		return r.call(m, objVal(it.iter))
	})
	r.defineFunc(ctor, "from", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		var it *iterRecord
		if o.IsString() {
			it = r.getIterator(o, false)
		} else {
			it = r.getIteratorFlattenable(o)
		}
		r.materializeIter(it)
		if r.ordinaryHasInstance(objVal(ctor), objVal(it.iter)) {
			return objVal(it.iter)
		}
		w := r.newObjectProto(wp, classObject)
		w.extend().internal = wrappedIter{it}
		return objVal(w)
	})
	r.initIteratorExtras(ip, ctor)
}

// wrappedIter is the [[Iterated]] slot of %WrapForValidIteratorPrototype%
// objects (Iterator.from).
type wrappedIter struct{ *iterRecord }

// getIteratorFlattenable implements §7.4.13 GetIteratorFlattenable.
func (r *Runtime) getIteratorFlattenable(v Value) *iterRecord {
	if !v.IsObject() {
		if !v.IsString() {
			panic(r.newTypeError("value is not an object"))
		}
	}
	m := r.getMethod(v, symIterator)
	var it Value
	if m.IsUndefined() {
		it = v
	} else {
		it = r.call(m, v)
	}
	if !it.IsObject() {
		panic(r.newTypeError("iterator is not an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}
