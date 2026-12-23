package js

// Promise implementation (ECMA-262 §27.2).

const (
	promisePending = iota
	promiseFulfilled
	promiseRejected
)

// PromiseRejectionOperation values passed to the rejection tracker.
const (
	rejectionReject = 0
	rejectionHandle = 1
)

type promiseData struct {
	state     int
	result    Value
	fulfill   []*promiseReaction
	reject    []*promiseReaction
	isHandled bool
}

// promiseCapability is a PromiseCapability Record (§27.2.1.1). For
// promises created internally the resolving functions are implemented in Go
// (resolveFn/rejectFn) and materialized as JS functions only on demand.
type promiseCapability struct {
	promise Value
	resolve Value
	reject  Value
	// native capability on an intrinsic promise
	native *Object
	state  *resolvingState
}

type resolvingState struct{ done bool }

type promiseReaction struct {
	cap     *promiseCapability
	reject  bool
	handler Value
	native  func(v Value) Value
	// realm the reaction job runs in: GetFunctionRealm of the handler, or
	// the current realm when the reaction was created (native reactions)
	realm *realm
	// awaiter is the coroutine an await reaction resumes (for the async
	// frames of stack traces)
	awaiter *genState
}

// combElem marks the element functions of Promise.all and allSettled,
// which stack traces show as "async Promise.all (index 0)".
type combElem struct {
	name  string
	index int
	cap   *promiseCapability
}

func (r *Runtime) newPromiseObject(proto *Object) *Object {
	if proto == nil {
		proto = r.promiseProto
	}
	o := r.newObjectProto(proto, classPromise)
	o.extend().internal = &promiseData{}
	return o
}

func promiseOf(o *Object) *promiseData {
	if o == nil {
		return nil
	}
	pd, _ := o.internal().(*promiseData)
	return pd
}

// newNativeCapability creates an intrinsic promise with Go-side resolving
// functions.
func (r *Runtime) newNativeCapability() *promiseCapability {
	p := r.newPromiseObject(nil)
	return &promiseCapability{promise: objVal(p), native: p, state: &resolvingState{}}
}

func (c *promiseCapability) doResolve(r *Runtime, v Value) {
	if c.native != nil {
		if c.state.done {
			return
		}
		c.state.done = true
		r.resolvePromise(c.native, v)
		return
	}
	r.call(c.resolve, Undefined, v)
}

func (c *promiseCapability) doReject(r *Runtime, v Value) {
	if c.native != nil {
		if c.state.done {
			return
		}
		c.state.done = true
		r.rejectPromise(c.native, v)
		return
	}
	r.call(c.reject, Undefined, v)
}

// createResolvingFunctions implements §27.2.1.3.
func (r *Runtime) createResolvingFunctions(p *Object, st *resolvingState) (*Object, *Object) {
	if st == nil {
		st = &resolvingState{}
	}
	resolve := r.newNativeFunc("", 1, func(r *Runtime, this Value, args []Value) Value {
		if st.done {
			return Undefined
		}
		st.done = true
		r.resolvePromise(p, arg(args, 0))
		return Undefined
	})
	reject := r.newNativeFunc("", 1, func(r *Runtime, this Value, args []Value) Value {
		if st.done {
			return Undefined
		}
		st.done = true
		r.rejectPromise(p, arg(args, 0))
		return Undefined
	})
	return resolve, reject
}

// resolvePromise implements the body of a promise resolve function
// (§27.2.1.3.2) without the alreadyResolved check.
func (r *Runtime) resolvePromise(p *Object, resolution Value) {
	if resolution.k == KindObject && resolution.obj() == p {
		r.rejectPromise(p, objVal(r.newError(errType, "promise self resolution")))
		return
	}
	if resolution.k != KindObject {
		r.fulfillPromise(p, resolution)
		return
	}
	var then Value
	if exc := r.tryCall(func() { then = r.get(resolution.obj(), atomThen, resolution) }); exc != nil {
		r.rejectPromise(p, exc.val)
		return
	}
	if !then.isCallable() {
		r.fulfillPromise(p, resolution)
		return
	}
	// PromiseResolveThenableJob runs in the realm of then
	var thenRealm *realm
	if then.k == KindObject {
		thenRealm = realmOf(then.obj())
	}
	r.enqueueJobIn(thenRealm, func() {
		// PromiseResolveThenableJob (§27.2.2.2)
		st := &resolvingState{}
		res, rej := r.createResolvingFunctions(p, st)
		if exc := r.tryCall(func() { r.call(then, resolution, objVal(res), objVal(rej)) }); exc != nil {
			if !st.done {
				st.done = true
				r.rejectPromise(p, exc.val)
			}
		}
	})
}

// fulfillPromise implements §27.2.1.4 FulfillPromise.
func (r *Runtime) fulfillPromise(p *Object, v Value) {
	pd := promiseOf(p)
	if pd.state != promisePending {
		return
	}
	reactions := pd.fulfill
	pd.result = v
	pd.fulfill = nil
	pd.reject = nil
	pd.state = promiseFulfilled
	r.triggerReactions(reactions, v)
}

// rejectPromise implements §27.2.1.7 RejectPromise.
func (r *Runtime) rejectPromise(p *Object, reason Value) {
	pd := promiseOf(p)
	if pd.state != promisePending {
		return
	}
	reactions := pd.reject
	pd.result = reason
	pd.fulfill = nil
	pd.reject = nil
	pd.state = promiseRejected
	if !pd.isHandled && r.rejectionTracker != nil {
		r.rejectionTracker(p, rejectionReject)
	}
	r.triggerReactions(reactions, reason)
}

func (r *Runtime) triggerReactions(reactions []*promiseReaction, arg Value) {
	for _, re := range reactions {
		re := re
		r.enqueueJobIn(re.realm, func() { r.promiseReactionJob(re, arg) })
	}
}

// promiseReactionJob implements §27.2.2.1 NewPromiseReactionJob.
func (r *Runtime) promiseReactionJob(re *promiseReaction, argument Value) {
	if re.native == nil && re.handler.k == KindObject && callbacksDisabled(re.handler.obj()) {
		return // HTML: the handler's realm can no longer run script
	}
	prev := r.curReaction
	r.curReaction = re // the microtask stack traces continue from
	defer func() { r.curReaction = prev }()
	var result Value
	var exc *Exception
	switch {
	case re.native != nil:
		exc = r.tryCall(func() { result = re.native(argument) })
	case re.handler.k == KindUndefined:
		if re.reject {
			exc = r.exception(argument)
		} else {
			result = argument
		}
	default:
		exc = r.tryCall(func() { result = r.call(re.handler, Undefined, argument) })
	}
	if re.cap == nil {
		if exc != nil && re.native != nil {
			panic(exc)
		}
		return
	}
	if exc != nil {
		re.cap.doReject(r, exc.val)
	} else {
		re.cap.doResolve(r, result)
	}
}

// performPromiseThen implements §27.2.5.4.1.
func (r *Runtime) performPromiseThen(p *Object, onFulfilled, onRejected Value, cap *promiseCapability) {
	if !onFulfilled.isCallable() {
		onFulfilled = Undefined
	}
	if !onRejected.isCallable() {
		onRejected = Undefined
	}
	fr := &promiseReaction{cap: cap, handler: onFulfilled, realm: r.handlerRealm(onFulfilled)}
	rr := &promiseReaction{cap: cap, reject: true, handler: onRejected, realm: r.handlerRealm(onRejected)}
	r.addReactions(p, fr, rr)
}

// performAwait subscribes the coroutine gs, suspended in an await, to p.
func (r *Runtime) performAwait(p *Object, gs *genState, onFulfilled, onRejected func(Value) Value) {
	fr := &promiseReaction{native: onFulfilled, realm: r.realm, awaiter: gs}
	rr := &promiseReaction{reject: true, native: onRejected, realm: r.realm, awaiter: gs}
	r.addReactions(p, fr, rr)
}

// performPromiseThenNative subscribes Go callbacks (used by await).
func (r *Runtime) performPromiseThenNative(p *Object, onFulfilled, onRejected func(Value) Value) {
	fr := &promiseReaction{native: onFulfilled, realm: r.realm}
	rr := &promiseReaction{reject: true, native: onRejected, realm: r.realm}
	r.addReactions(p, fr, rr)
}

// handlerRealm is the realm of a reaction job (NewPromiseReactionJob):
// that of the handler function, else the current realm.
func (r *Runtime) handlerRealm(h Value) *realm {
	if h.k == KindObject {
		if re := realmOf(h.obj()); re != nil {
			return re
		}
	}
	return r.realm
}

func (r *Runtime) addReactions(p *Object, fr, rr *promiseReaction) {
	pd := promiseOf(p)
	switch pd.state {
	case promisePending:
		pd.fulfill = append(pd.fulfill, fr)
		pd.reject = append(pd.reject, rr)
	case promiseFulfilled:
		v := pd.result
		r.enqueueJobIn(fr.realm, func() { r.promiseReactionJob(fr, v) })
	case promiseRejected:
		v := pd.result
		if !pd.isHandled && r.rejectionTracker != nil {
			r.rejectionTracker(p, rejectionHandle)
		}
		r.enqueueJobIn(rr.realm, func() { r.promiseReactionJob(rr, v) })
	}
	pd.isHandled = true
}

// newPromiseCapability implements §27.2.1.5 NewPromiseCapability(C).
func (r *Runtime) newPromiseCapability(c Value) *promiseCapability {
	if c.k == KindObject && c.obj() == r.promiseCtor {
		return r.newNativeCapability()
	}
	if !c.isConstructor() {
		panic(r.newTypeError("not a constructor"))
	}
	cap := &promiseCapability{}
	executor := r.newNativeFunc("", 2, func(r *Runtime, this Value, args []Value) Value {
		if cap.resolve.k != KindUndefined || cap.reject.k != KindUndefined {
			panic(r.newTypeError("resolve or reject already set"))
		}
		cap.resolve = arg(args, 0)
		cap.reject = arg(args, 1)
		return Undefined
	})
	p := r.construct(c.obj(), []Value{objVal(executor)}, nil)
	if !cap.resolve.isCallable() || !cap.reject.isCallable() {
		panic(r.newTypeError("resolve or reject is not callable"))
	}
	cap.promise = p
	return cap
}

// promiseResolve implements §27.2.4.7.1 PromiseResolve(C, x).
func (r *Runtime) promiseResolve(c *Object, x Value) Value {
	if x.k == KindObject && promiseOf(x.obj()) != nil {
		ctor := r.get(x.obj(), atomConstructor, x)
		if ctor.k == KindObject && ctor.obj() == c {
			return x
		}
	}
	cap := r.newPromiseCapability(objVal(c))
	cap.doResolve(r, x)
	return cap.promise
}

// promiseResolveIntrinsic resolves x with %Promise% (used by await).
func (r *Runtime) promiseResolveIntrinsic(x Value) *Object {
	return r.promiseResolve(r.promiseCtor, x).obj()
}

func (r *Runtime) thisPromise(v Value, method string) *Object {
	if v.k == KindObject && promiseOf(v.obj()) != nil {
		return v.obj()
	}
	panic(r.newTypeError("Method %s called on incompatible receiver %s", method, r.noSideEffectsToString(v)))
}

func (r *Runtime) initPromise() {
	proto := r.newObjectProto(r.objectProto, classObject)
	r.promiseProto = proto
	ctor := r.newNativeCtor("Promise", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		executor := arg(args, 0)
		if !executor.isCallable() {
			panic(r.newTypeError("Promise resolver %s is not a function", r.noSideEffectsToString(executor)))
		}
		p := r.newPromiseObject(r.getPrototypeFromConstructor(nt, r.promiseProto))
		st := &resolvingState{}
		res, rej := r.createResolvingFunctions(p, st)
		if exc := r.tryCall(func() { r.call(executor, Undefined, objVal(res), objVal(rej)) }); exc != nil {
			r.call(objVal(rej), Undefined, exc.val)
		}
		return objVal(p)
	}, proto)
	r.promiseCtor = ctor
	r.setOwn(r.global, atomPromise, objVal(ctor), propHidden)
	r.setOwn(proto, symToStringTag, StringValue("Promise"), propConfigurable)
	r.defineSpecies(ctor)

	r.promiseThenFn = r.defineFunc(proto, "then", 2, func(r *Runtime, this Value, args []Value) Value {
		p := r.thisPromise(this, "Promise.prototype.then")
		c := r.speciesConstructor(p, r.promiseCtor)
		cap := r.newPromiseCapability(objVal(c))
		r.performPromiseThen(p, arg(args, 0), arg(args, 1), cap)
		return cap.promise
	})
	r.defineFunc(proto, "catch", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.invoke(this, atomThen, Undefined, arg(args, 0))
	})
	r.defineFunc(proto, "finally", 1, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("Promise.prototype.finally called on non-object"))
		}
		c := r.speciesConstructor(this.obj(), r.promiseCtor)
		onFinally := arg(args, 0)
		if !onFinally.isCallable() {
			return r.invoke(this, atomThen, onFinally, onFinally)
		}
		thenFinally := r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
			value := arg(a, 0)
			res := r.call(onFinally, Undefined)
			p := r.promiseResolve(c, res)
			valueThunk := r.newNativeFunc("", 0, func(r *Runtime, _ Value, _ []Value) Value { return value })
			return r.invoke(p, atomThen, objVal(valueThunk))
		})
		catchFinally := r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
			reason := arg(a, 0)
			res := r.call(onFinally, Undefined)
			p := r.promiseResolve(c, res)
			thrower := r.newNativeFunc("", 0, func(r *Runtime, _ Value, _ []Value) Value { panic(r.exception(reason)) })
			return r.invoke(p, atomThen, objVal(thrower))
		})
		return r.invoke(this, atomThen, objVal(thenFinally), objVal(catchFinally))
	})

	r.promiseResolveFn = r.defineFunc(ctor, "resolve", 1, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("PromiseResolve called on non-object"))
		}
		return r.promiseResolve(this.obj(), arg(args, 0))
	})
	r.defineFunc(ctor, "reject", 1, func(r *Runtime, this Value, args []Value) Value {
		cap := r.newPromiseCapability(this)
		cap.doReject(r, arg(args, 0))
		return cap.promise
	})
	r.defineFunc(ctor, "withResolvers", 0, func(r *Runtime, this Value, args []Value) Value {
		cap := r.newPromiseCapability(this)
		o := r.NewObject()
		r.createDataProperty(o, r.atoms.internGo("promise"), cap.promise)
		r.createDataProperty(o, atomResolve, r.capResolveValue(cap))
		r.createDataProperty(o, atomReject, r.capRejectValue(cap))
		return objVal(o)
	})
	r.defineFunc(ctor, "try", 1, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("Promise.try called on non-object"))
		}
		cap := r.newPromiseCapability(this)
		var res Value
		var rest []Value
		if len(args) > 1 {
			rest = args[1:]
		}
		if exc := r.tryCall(func() { res = r.call(arg(args, 0), Undefined, rest...) }); exc != nil {
			cap.doReject(r, exc.val)
		} else {
			cap.doResolve(r, res)
		}
		return cap.promise
	})
	r.defineFunc(ctor, "all", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combAll)
	})
	r.defineFunc(ctor, "allSettled", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combAllSettled)
	})
	r.defineFunc(ctor, "any", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combAny)
	})
	r.defineFunc(ctor, "race", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combRace)
	})
}

func (r *Runtime) capResolveValue(cap *promiseCapability) Value {
	if cap.native != nil {
		res, _ := r.createResolvingFunctions(cap.native, cap.state)
		return objVal(res)
	}
	return cap.resolve
}

func (r *Runtime) capRejectValue(cap *promiseCapability) Value {
	if cap.native != nil {
		_, rej := r.createResolvingFunctions(cap.native, cap.state)
		return objVal(rej)
	}
	return cap.reject
}

// invoke implements §7.3.20 Invoke.
func (r *Runtime) invoke(v Value, key Atom, args ...Value) Value {
	f := r.getV(v, key)
	if !f.isCallable() {
		panic(r.newTypeError("%s is not a function", r.atoms.goString(key)))
	}
	return r.callObj(f.obj(), v, args)
}

// speciesConstructor implements §7.3.22 SpeciesConstructor.
func (r *Runtime) speciesConstructor(o *Object, def *Object) *Object {
	c := r.get(o, atomConstructor, objVal(o))
	if c.k == KindUndefined {
		return def
	}
	if c.k != KindObject {
		panic(r.newTypeError("constructor is not an object"))
	}
	s := r.get(c.obj(), symSpecies, c)
	if s.IsNullish() {
		return def
	}
	if s.isConstructor() {
		return s.obj()
	}
	panic(r.newTypeError("species is not a constructor"))
}

func (r *Runtime) defineSpecies(ctor *Object) {
	r.defineGetter(ctor, symSpecies, "[Symbol.species]", func(r *Runtime, this Value, args []Value) Value {
		return this
	}, nil)
}

const (
	combAll = iota
	combAllSettled
	combAny
	combRace
)

// promiseCombinator implements Promise.all/allSettled/any/race (§27.2.4).
func (r *Runtime) promiseCombinator(c Value, iterable Value, kind int) Value {
	cap := r.newPromiseCapability(c)
	var promiseResolve Value
	var it *iterRecord
	exc := r.tryCall(func() {
		promiseResolve = r.get(c.obj(), atomResolve, c)
		if !promiseResolve.isCallable() {
			panic(r.newTypeError("resolve is not a function"))
		}
		it = r.getIterator(iterable, false)
	})
	if exc != nil {
		cap.doReject(r, exc.val)
		return cap.promise
	}
	var values []Value
	remaining := 1
	index := 0
	finish := func() {
		switch kind {
		case combAll, combAllSettled:
			cap.doResolve(r, objVal(r.newArrayFrom(values)))
		case combAny:
			e := r.newError(errAggregate, "All promises were rejected")
			r.setOwn(e, atomErrors, objVal(r.newArrayFrom(values)), propHidden)
			cap.doReject(r, objVal(e))
		}
	}
	exc = r.tryCall(func() {
		for {
			v, ok := r.iterStep(it)
			if !ok {
				break
			}
			if kind != combRace {
				values = append(values, Undefined)
			}
			next := r.call(promiseResolve, c, v)
			i := index
			index++
			switch kind {
			case combRace:
				r.invokeCloseOnError(it, next, cap.resolveValue(r), cap.rejectValue(r))
			case combAll:
				remaining++
				called := false
				onF := r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
					if called {
						return Undefined
					}
					called = true
					values[i] = arg(a, 0)
					remaining--
					if remaining == 0 {
						finish()
					}
					return Undefined
				})
				onF.internal().(*nativeFunc).comb = &combElem{"Promise.all", i, cap}
				r.invokeCloseOnError(it, next, objVal(onF), cap.rejectValue(r))
			case combAllSettled:
				remaining++
				called := false
				mk := func(fulfilled bool) *Object {
					return r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
						if called {
							return Undefined
						}
						called = true
						o := r.NewObject()
						if fulfilled {
							r.createDataProperty(o, atomStatus, StringValue("fulfilled"))
							r.createDataProperty(o, atomValue, arg(a, 0))
						} else {
							r.createDataProperty(o, atomStatus, StringValue("rejected"))
							r.createDataProperty(o, atomReason, arg(a, 0))
						}
						values[i] = objVal(o)
						remaining--
						if remaining == 0 {
							finish()
						}
						return Undefined
					})
				}
				onF := mk(true)
				onF.internal().(*nativeFunc).comb = &combElem{"Promise.allSettled", i, cap}
				r.invokeCloseOnError(it, next, objVal(onF), objVal(mk(false)))
			case combAny:
				remaining++
				called := false
				onR := r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
					if called {
						return Undefined
					}
					called = true
					values[i] = arg(a, 0)
					remaining--
					if remaining == 0 {
						finish()
					}
					return Undefined
				})
				r.invokeCloseOnError(it, next, cap.resolveValue(r), objVal(onR))
			}
		}
		if kind != combRace {
			remaining--
			if remaining == 0 {
				finish()
			}
		}
	})
	if exc != nil {
		cap.doReject(r, exc.val)
	}
	return cap.promise
}

func (r *Runtime) invokeCloseOnError(it *iterRecord, p Value, onF, onR Value) {
	if exc := r.tryCall(func() { r.invoke(p, atomThen, onF, onR) }); exc != nil {
		r.iteratorCloseQuiet(it)
		panic(exc)
	}
}

func (c *promiseCapability) resolveValue(r *Runtime) Value {
	if c.native != nil {
		if c.resolve.k == KindUndefined {
			res, rej := r.createResolvingFunctions(c.native, c.state)
			c.resolve, c.reject = objVal(res), objVal(rej)
		}
	}
	return c.resolve
}

func (c *promiseCapability) rejectValue(r *Runtime) Value {
	c.resolveValue(r)
	return c.reject
}

// callbacksDisabled reports whether f is an ECMAScript function (bound
// functions: their target) of a realm whose callbacks are disabled
// (Realm.SetCallbacksEnabled).
func callbacksDisabled(f *Object) bool {
	for depth := 0; f != nil && depth < 1000; depth++ {
		switch d := f.internal().(type) {
		case *closure:
			return d.realm != nil && d.realm.callbacksDisabled
		case *boundFunc:
			f = d.target
			continue
		}
		return false
	}
	return false
}
