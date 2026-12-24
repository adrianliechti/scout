package js

import "unsafe"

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
	result Value
	// reactions wait for the outcome, those added last first
	reactions *promiseReaction
	state     uint8
	isHandled bool
}

// promiseObject packs a promise with its data.
type promiseObject struct {
	Object
	pd promiseData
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
	done   bool // it was resolved
}

// promiseReaction is what waits for the outcome of a promise: the two
// PromiseReaction Records (§27.2.1.2) that then makes. A promise that is
// settled queues it as its job.
type promiseReaction struct {
	next *promiseReaction
	// the handlers: functions, undefined to pass on the outcome
	onFulfilled, onRejected Value
	// Go callbacks instead
	fulfilled, rejected func(v Value) Value
	// awaiter is the coroutine that an await resumes instead
	awaiter *genState
	// derived is the promise that becomes what the handler returns, cap has it
	// if it is not one of the engine's. There may be none.
	derived *Object
	cap     *promiseCapability
	// realm the reaction job runs in unless the handler has one
	realm *realm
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
	p := &promiseObject{}
	p.Object = Object{shape: r.rootShape, proto: proto, class: classPromise, flags: objExtensible}
	return &p.Object
}

func promiseOf(o *Object) *promiseData {
	if o == nil || o.class != classPromise {
		return nil
	}
	return &(*promiseObject)(unsafe.Pointer(o)).pd
}

// promiseIntact has where plainPromise finds that nothing was changed.
type promiseIntact struct {
	proto, ctor                *Shape
	ctorSlot, thenSlot, spSlot int
	species                    Value
	then                       propCache // of getThen
}

func (r *Runtime) snapshotPromise() {
	in, proto, ctor := &r.realm.promiseIntact, r.promiseProto, r.promiseCtor
	proto.shape.ownCached, ctor.shape.ownCached = proto.shape.dict, ctor.shape.dict
	in.proto, in.ctor = proto.shape, ctor.shape
	in.ctorSlot, in.thenSlot, in.spSlot = proto.shape.find(atomConstructor), proto.shape.find(atomThen), ctor.shape.find(symSpecies)
	in.species = ctor.slots[in.spSlot]
}

// plainPromise reports whether o is a promise of the current realm that has
// the constructor, its species and the then method that the engine made.
func (r *Runtime) plainPromise(o *Object) bool {
	in, proto, ctor := &r.realm.promiseIntact, r.promiseProto, r.promiseCtor
	return o.class == classPromise && o.proto == proto && o.shape == r.rootShape &&
		proto.shape == in.proto && ctor.shape == in.ctor &&
		proto.slots[in.ctorSlot] == objVal(ctor) && proto.slots[in.thenSlot] == objVal(r.promiseThenFn) &&
		ctor.slots[in.spSlot] == in.species
}

// newNativeCapability creates an intrinsic promise with Go-side resolving
// functions.
func (r *Runtime) newNativeCapability() *promiseCapability {
	c := &struct {
		promiseObject
		cap promiseCapability
	}{}
	p := &c.Object
	*p = Object{shape: r.rootShape, proto: r.promiseProto, class: classPromise, flags: objExtensible}
	c.cap = promiseCapability{promise: objVal(p), native: p}
	return &c.cap
}

func (c *promiseCapability) doResolve(r *Runtime, v Value) {
	if c.native != nil {
		if c.done {
			return
		}
		c.done = true
		r.resolvePromise(c.native, v)
		return
	}
	r.call(c.resolve, Undefined, v)
}

func (c *promiseCapability) doReject(r *Runtime, v Value) {
	if c.native != nil {
		if c.done {
			return
		}
		c.done = true
		r.rejectPromise(c.native, v)
		return
	}
	r.call(c.reject, Undefined, v)
}

// createResolvingFunctions implements §27.2.1.3. done says whether one of
// them was called.
func (r *Runtime) createResolvingFunctions(p *Object, done *bool) (*Object, *Object) {
	resolve := r.newNativeFunc("", 1, func(r *Runtime, this Value, args []Value) Value {
		if !*done {
			*done = true
			r.resolvePromise(p, arg(args, 0))
		}
		return Undefined
	})
	reject := r.newNativeFunc("", 1, func(r *Runtime, this Value, args []Value) Value {
		if !*done {
			*done = true
			r.rejectPromise(p, arg(args, 0))
		}
		return Undefined
	})
	return resolve, reject
}

// getThen gets the then property of an object that a promise is resolved
// with.
func (r *Runtime) getThen(v Value) (then Value, exc *Exception) {
	o, c := v.obj(), &r.realm.promiseIntact.then
	if o.shape == c.shape && c.holder != nil && o.proto == c.proto && c.epoch == r.protoEpoch {
		if then := c.holder.slots[c.idx]; !then.isAccessor() {
			return then, nil
		}
	}
	exc = r.tryCall(func() { then = r.getFieldCached(o, atomThen, c) })
	return then, exc
}

// resolvePromise implements the body of a promise resolve function
// (§27.2.1.3.2) without the alreadyResolved check.
func (r *Runtime) resolvePromise(p *Object, resolution Value) {
	if !resolution.IsObject() {
		r.fulfillPromise(p, resolution)
		return
	}
	o := resolution.obj()
	if o == p {
		r.rejectPromise(p, objVal(r.newError(errType, "promise self resolution")))
		return
	}
	if r.plainPromise(o) {
		// What its then method would do with the resolving functions of p that
		// a PromiseResolveThenableJob gives it, without the functions.
		r.jobs.push(job{kind: jobFollow, re: &promiseReaction{derived: p, realm: r.realm}, arg: resolution, realm: r.realm})
		return
	}
	then, exc := r.getThen(resolution)
	switch {
	case exc != nil:
		r.rejectPromise(p, exc.val)
	case then.isCallable():
		r.resolveThenable(p, resolution, then)
	default:
		r.fulfillPromise(p, resolution)
	}
}

// resolveThenable queues a PromiseResolveThenableJob (§27.2.2.2), which runs
// in the realm of then.
func (r *Runtime) resolveThenable(p *Object, resolution, then Value) {
	r.enqueueJobIn(realmOf(then.obj()), func() {
		done := false
		res, rej := r.createResolvingFunctions(p, &done)
		if exc := r.tryCall(func() { r.call(then, resolution, objVal(res), objVal(rej)) }); exc != nil {
			if !done {
				done = true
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
	pd.result, pd.state = v, promiseFulfilled
	r.triggerReactions(pd, jobFulfilled)
}

// rejectPromise implements §27.2.1.7 RejectPromise.
func (r *Runtime) rejectPromise(p *Object, reason Value) {
	pd := promiseOf(p)
	if pd.state != promisePending {
		return
	}
	pd.result, pd.state = reason, promiseRejected
	if !pd.isHandled && r.rejectionTracker != nil {
		r.rejectionTracker(p, rejectionReject)
	}
	r.triggerReactions(pd, jobRejected)
}

// triggerReactions queues the reactions of a promise that is settled now, in
// the order that they were added in.
func (r *Runtime) triggerReactions(pd *promiseData, kind jobKind) {
	re := pd.reactions
	pd.reactions = nil
	if re == nil {
		return
	}
	var first *promiseReaction
	for re != nil {
		re, re.next, first = re.next, first, re
	}
	for re := first; re != nil; {
		next := re.next
		re.next = nil
		r.enqueueReaction(re, kind, pd.result)
		re = next
	}
}

// enqueueReaction queues the job of a reaction (NewPromiseReactionJob). It
// runs in the realm of the handler.
func (r *Runtime) enqueueReaction(re *promiseReaction, kind jobKind, arg Value) {
	h, in := re.onFulfilled, re.realm
	if kind == jobRejected {
		h = re.onRejected
	}
	if h.IsObject() {
		if of := realmOf(h.obj()); of != nil {
			in = of
		}
	}
	r.jobs.push(job{kind: kind, re: re, arg: arg, realm: in})
}

// promiseReactionJob implements §27.2.2.1 NewPromiseReactionJob.
func (r *Runtime) promiseReactionJob(re *promiseReaction, kind jobKind, argument Value) {
	r.curReaction = re // the microtask stack traces continue from
	if gs := re.awaiter; gs != nil {
		mode := resumeNext
		if kind == jobRejected {
			mode = resumeThrow
		}
		r.resumeFrame(gs.fr, mode, argument)
		r.runCoroutine(gs)
		return
	}
	if re.fulfilled != nil {
		if kind == jobRejected {
			re.rejected(argument)
		} else {
			re.fulfilled(argument)
		}
		return
	}
	handler := re.onFulfilled
	if kind == jobRejected {
		handler = re.onRejected
	}
	var result Value
	var exc *Exception
	switch {
	case handler.IsUndefined():
		result = argument
		if kind == jobRejected {
			exc = r.exception(argument)
		}
	case callbacksDisabled(handler.obj()):
		return // HTML: the handler's realm can no longer run script
	default:
		exc = r.tryCall(func() { result = r.call(handler, Undefined, argument) })
	}
	switch {
	case re.derived != nil && exc != nil:
		r.rejectPromise(re.derived, exc.val)
	case re.derived != nil:
		r.resolvePromise(re.derived, result)
	case re.cap != nil && exc != nil:
		re.cap.doReject(r, exc.val)
	case re.cap != nil:
		re.cap.doResolve(r, result)
	}
}

// performPromiseThen implements §27.2.5.4.1. The promise that the handlers'
// results are for is derived or, if it is not one of the engine's, that of
// cap.
func (r *Runtime) performPromiseThen(p *Object, onFulfilled, onRejected Value, derived *Object, cap *promiseCapability) {
	if !onFulfilled.isCallable() {
		onFulfilled = Undefined
	}
	if !onRejected.isCallable() {
		onRejected = Undefined
	}
	r.addReaction(p, &promiseReaction{onFulfilled: onFulfilled, onRejected: onRejected, derived: derived, cap: cap, realm: r.realm})
}

// performPromiseThenNative subscribes Go callbacks.
func (r *Runtime) performPromiseThenNative(p *Object, onFulfilled, onRejected func(Value) Value) {
	r.addReaction(p, &promiseReaction{fulfilled: onFulfilled, rejected: onRejected, realm: r.realm})
}

func (r *Runtime) addReaction(p *Object, re *promiseReaction) {
	pd := promiseOf(p)
	switch pd.state {
	case promisePending:
		re.next, pd.reactions = pd.reactions, re
	case promiseFulfilled:
		r.enqueueReaction(re, jobFulfilled, pd.result)
	case promiseRejected:
		if !pd.isHandled && r.rejectionTracker != nil {
			r.rejectionTracker(p, rejectionHandle)
		}
		r.enqueueReaction(re, jobRejected, pd.result)
	}
	pd.isHandled = true
}

// newPromiseCapability implements §27.2.1.5 NewPromiseCapability(C).
func (r *Runtime) newPromiseCapability(c Value) *promiseCapability {
	if c.IsObject() && c.obj() == r.promiseCtor {
		return r.newNativeCapability()
	}
	if !c.isConstructor() {
		panic(r.newTypeError("not a constructor"))
	}
	cap := &promiseCapability{}
	executor := r.newNativeFunc("", 2, func(r *Runtime, this Value, args []Value) Value {
		if !cap.resolve.IsUndefined() || !cap.reject.IsUndefined() {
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
	if x.IsObject() && promiseOf(x.obj()) != nil {
		if c == r.promiseCtor && r.plainPromise(x.obj()) {
			return x
		}
		ctor := r.get(x.obj(), atomConstructor, x)
		if ctor.IsObject() && ctor.obj() == c {
			return x
		}
	}
	if c == r.promiseCtor {
		p := r.newPromiseObject(nil)
		r.resolvePromise(p, x)
		return objVal(p)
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
	if v.IsObject() && promiseOf(v.obj()) != nil {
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
		done := false
		res, rej := r.createResolvingFunctions(p, &done)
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
		return r.promiseThen(p, arg(args, 0), arg(args, 1))
	})
	r.defineFunc(proto, "catch", 1, func(r *Runtime, this Value, args []Value) Value {
		if this.IsObject() && r.plainPromise(this.obj()) {
			return r.promiseThen(this.obj(), Undefined, arg(args, 0))
		}
		return r.invoke(this, atomThen, Undefined, arg(args, 0))
	})
	r.defineFunc(proto, "finally", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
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
		if !this.IsObject() {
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
		if !this.IsObject() {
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

// promiseThen is Promise.prototype.then (§27.2.5.4).
func (r *Runtime) promiseThen(p *Object, onFulfilled, onRejected Value) Value {
	if !r.plainPromise(p) {
		if c := r.speciesConstructor(p, r.promiseCtor); c != r.promiseCtor {
			cap := r.newPromiseCapability(objVal(c))
			r.performPromiseThen(p, onFulfilled, onRejected, nil, cap)
			return cap.promise
		}
	}
	d := r.newPromiseObject(nil)
	r.performPromiseThen(p, onFulfilled, onRejected, d, nil)
	return objVal(d)
}

func (r *Runtime) capResolveValue(cap *promiseCapability) Value {
	if cap.native != nil {
		res, _ := r.createResolvingFunctions(cap.native, &cap.done)
		return objVal(res)
	}
	return cap.resolve
}

func (r *Runtime) capRejectValue(cap *promiseCapability) Value {
	if cap.native != nil {
		_, rej := r.createResolvingFunctions(cap.native, &cap.done)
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
	if c.IsUndefined() {
		return def
	}
	if !c.IsObject() {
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
			var next Value
			if promiseResolve.IsObject() && promiseResolve.obj() == r.promiseResolveFn {
				next = r.promiseResolve(c.obj(), v)
			} else {
				next = r.call(promiseResolve, c, v)
			}
			i := index
			index++
			switch kind {
			case combRace:
				r.combineThen(cap, it, next, cap.resolveValue(r), cap.rejectValue(r))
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
				r.combineThen(cap, it, next, objVal(onF), cap.rejectValue(r))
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
				r.combineThen(cap, it, next, objVal(onF), objVal(mk(false)))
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
				r.combineThen(cap, it, next, cap.resolveValue(r), objVal(onR))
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

// combineThen calls the then method of p, one of the promises that cap is
// for, and closes the iterator if it throws.
func (r *Runtime) combineThen(cap *promiseCapability, it *iterRecord, p Value, onF, onR Value) {
	if cap.native != nil && p.IsObject() && r.plainPromise(p.obj()) {
		// nobody gets the promise that then returns
		r.performPromiseThen(p.obj(), onF, onR, nil, nil)
		return
	}
	if exc := r.tryCall(func() { r.invoke(p, atomThen, onF, onR) }); exc != nil {
		r.iteratorCloseQuiet(it)
		panic(exc)
	}
}

func (c *promiseCapability) resolveValue(r *Runtime) Value {
	if c.native != nil {
		if c.resolve.IsUndefined() {
			res, rej := r.createResolvingFunctions(c.native, &c.done)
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
