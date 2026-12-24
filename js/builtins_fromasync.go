package js

// Array.fromAsync (§23.1.2.2): the async abstract closure runs as a Go state
// machine whose Awaits are native promise reactions.

type fromAsyncState struct {
	r       *Runtime
	cap     *promiseCapability
	mapFn   Value
	thisArg Value
	mapping bool
	a       *Object
	k       int64
	// iterable path
	it *iterRecord
	// array-like path
	src *Object
	n   int64
}

func (r *Runtime) arrayFromAsync(c Value, args []Value) Value {
	s := &fromAsyncState{r: r, cap: r.newNativeCapability(), mapFn: arg(args, 1), thisArg: arg(args, 2)}
	if exc := r.tryCall(func() { s.start(c, arg(args, 0)) }); exc != nil {
		s.cap.doReject(r, exc.val)
	}
	return s.cap.promise
}

func (s *fromAsyncState) start(c, items Value) {
	r := s.r
	s.mapping = !s.mapFn.IsUndefined()
	if s.mapping && !s.mapFn.isCallable() {
		panic(r.newTypeError("Array.fromAsync: mapFn is not a function"))
	}
	usingAsync := r.getMethod(items, symAsyncIterator)
	var usingSync Value
	if usingAsync.IsUndefined() {
		usingSync = r.getMethod(items, symIterator)
	}
	switch {
	case !usingAsync.IsUndefined():
		s.it = r.getIteratorFromMethod(items, usingAsync)
	case !usingSync.IsUndefined():
		s.it = r.createAsyncFromSyncIterator(r.getIteratorFromMethod(items, usingSync))
	}
	if s.it != nil {
		r.materializeIter(s.it)
		if c.isConstructor() {
			s.a = r.construct(c.obj(), nil, nil).obj()
		} else {
			s.a = r.arrayCreate(0, nil)
		}
		s.nextIter()
		return
	}
	s.src = r.toObject(items)
	s.n = r.lengthOf(s.src)
	if c.isConstructor() {
		s.a = r.construct(c.obj(), []Value{Number(float64(s.n))}, nil).obj()
	} else {
		s.a = r.arrayCreate(s.n, nil)
	}
	s.nextArrayLike()
}

// await subscribes the continuations to PromiseResolve(%Promise%, v).
func (s *fromAsyncState) await(v Value, onFulfilled, onRejected func(Value)) {
	p := s.r.promiseResolveIntrinsic(v)
	s.r.performPromiseThenNative(p, func(v Value) Value {
		onFulfilled(v)
		return Undefined
	}, func(e Value) Value {
		onRejected(e)
		return Undefined
	})
}

func (s *fromAsyncState) reject(e Value) { s.cap.doReject(s.r, e) }

// step runs fn; an exception rejects the promise, or closes the iterator
// first when closing is true (IfAbruptCloseAsyncIterator).
func (s *fromAsyncState) step(closing bool, fn func()) {
	if exc := s.r.tryCall(fn); exc != nil {
		if closing {
			s.closeAndReject(exc.val)
		} else {
			s.reject(exc.val)
		}
	}
}

// closeAndReject is AsyncIteratorClose with a throw completion: the
// iterator's return result is awaited, then the original error rejects.
func (s *fromAsyncState) closeAndReject(err Value) {
	r := s.r
	var res Value
	exc := r.tryCall(func() {
		m := r.getMethod(objVal(s.it.iter), atomReturn)
		if !m.IsUndefined() {
			res = r.call(m, objVal(s.it.iter))
		}
	})
	if exc != nil || res.IsUndefined() && res.p == nil {
		s.reject(err)
		return
	}
	done := func(Value) { s.reject(err) }
	if exc := r.tryCall(func() { s.await(res, done, done) }); exc != nil {
		s.reject(err)
	}
}

func (s *fromAsyncState) nextIter() {
	r := s.r
	s.step(false, func() {
		if s.k >= 1<<53-1 {
			s.closeAndReject(r.newTypeError("Array.fromAsync: too many elements").val)
			return
		}
		res := r.call(s.it.next, objVal(s.it.iter))
		s.await(res, s.onNext, s.reject)
	})
}

func (s *fromAsyncState) onNext(res Value) {
	r := s.r
	var v Value
	done := false
	s.step(false, func() {
		if !res.IsObject() {
			panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(res)))
		}
		if toBoolean(r.get(res.obj(), atomDone, res)) {
			r.setLength(s.a, s.k)
			s.cap.doResolve(r, objVal(s.a))
			done = true
			return
		}
		v = r.get(res.obj(), atomValue, res)
		if !s.mapping {
			s.store(v, s.nextIter)
			done = true
		}
	})
	if done || !s.mapping {
		return
	}
	s.step(true, func() {
		mv := r.call(s.mapFn, s.thisArg, v, Number(float64(s.k)))
		s.await(mv, func(mv Value) { s.store(mv, s.nextIter) }, s.closeAndReject)
	})
}

// store defines A[k] (closing the iterator if that throws), then continues.
func (s *fromAsyncState) store(v Value, next func()) {
	ok := false
	s.step(s.it != nil, func() {
		s.r.createDataPropertyOrThrow(s.a, s.r.keyOf(s.k), v)
		ok = true
	})
	if ok {
		s.k++
		next()
	}
}

func (s *fromAsyncState) nextArrayLike() {
	r := s.r
	s.step(false, func() {
		if s.k >= s.n {
			r.setLength(s.a, s.n)
			s.cap.doResolve(r, objVal(s.a))
			return
		}
		v := r.getIdx(s.src, s.k)
		s.await(v, func(v Value) {
			if !s.mapping {
				s.store(v, s.nextArrayLike)
				return
			}
			s.step(false, func() {
				mv := r.call(s.mapFn, s.thisArg, v, Number(float64(s.k)))
				s.await(mv, func(mv Value) { s.store(mv, s.nextArrayLike) }, s.reject)
			})
		}, s.reject)
	})
}
