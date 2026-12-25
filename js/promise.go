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

// promiseData is what a promise has besides the object.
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
// settled queues it as its job. Programs make as many as promises, so it is
// small, and what a and b are depends on the kind.
type promiseReaction struct {
	next *promiseReaction
	// realm the reaction job runs in unless the handler has one
	realm *realm
	// derived is the promise that becomes what the handler returns. There may
	// be none.
	derived *Object
	a, b    unsafe.Pointer
	kind    reactionKind
	index   uint32
}

type reactionKind uint8

const (
	// a and b are the handlers for a value and a reason: functions, nil to
	// pass on the outcome.
	reactThen reactionKind = iota
	// a is the coroutine (*genState) that an await resumes.
	reactAwait
	// a is the *combinator, of which the promise is number index.
	reactElement
	// a is a *reactionFuncs.
	reactFuncs
	// a is a *reactionCap.
	reactCap
)

// reactionFuncs are Go callbacks that wait for a promise.
type reactionFuncs struct{ fulfilled, rejected func(v Value) Value }

// reactionCap is a reaction whose derived promise is not one of the engine's.
type reactionCap struct {
	onFulfilled, onRejected *Object
	cap                     *promiseCapability
}

// thenPromise is the promise that then returns, with the reaction that
// settles it.
type thenPromise struct {
	promiseObject
	re promiseReaction
}

func (re *promiseReaction) awaiter() *genState {
	if re.kind == reactAwait {
		return (*genState)(re.a)
	}
	return nil
}

// handler returns the function that handles the outcome kind, nil if there is
// none.
func (re *promiseReaction) handler(kind jobKind) *Object {
	switch re.kind {
	case reactThen:
		if kind == jobRejected {
			return (*Object)(re.b)
		}
		return (*Object)(re.a)
	case reactCap:
		c := (*reactionCap)(re.a)
		if kind == jobRejected {
			return c.onRejected
		}
		return c.onFulfilled
	}
	return nil
}

// promise returns the promise that the reaction settles in the end: nil if
// there is none, or the engine doesn't know it.
func (re *promiseReaction) promise() *Object {
	switch re.kind {
	case reactAwait:
		return re.awaiter().resultPromise()
	case reactCap:
		if p := (*reactionCap)(re.a).cap.promise; p.IsObject() {
			return p.obj()
		}
	}
	return re.derived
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
	p := r.kinds.promise.zero(r)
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
	return o.class == classPromise && o.proto == r.promiseProto && o.shape == r.rootShape && r.promiseMethodsIntact()
}

func (r *Runtime) promiseMethodsIntact() bool {
	in, proto, ctor := &r.realm.promiseIntact, r.promiseProto, r.promiseCtor
	return proto.shape == in.proto && ctor.shape == in.ctor &&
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

func (c *promiseCapability) doResolve(r *Runtime, v Value) Value {
	if c.native == nil {
		return r.call(c.resolve, Undefined, v)
	}
	if !c.done {
		c.done = true
		r.resolvePromise(c.native, v)
	}
	return Undefined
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

// resolvingFunc is the function that resolves or rejects the promise p, unless
// one of the two did it before.
type resolvingFunc struct {
	nativeObject
	p    *Object
	done *bool
}

// resolveFn and rejectFn are the code of resolving functions.
func resolveFn(r *Runtime, this Value, args []Value) Value { return r.settleWith(args, false) }
func rejectFn(r *Runtime, this Value, args []Value) Value  { return r.settleWith(args, true) }

func (r *Runtime) settleWith(args []Value, reject bool) Value {
	if f := (*resolvingFunc)(unsafe.Pointer(r.frames[len(r.frames)-1].fnObj)); !*f.done {
		*f.done = true
		r.settlePromise(f.p, arg(args, 0), reject)
	}
	return Undefined
}

func (r *Runtime) initResolving(f *resolvingFunc, fn nativeFn, p *Object, done *bool) *Object {
	if r.resolvingSlots == nil {
		r.resolvingSlots = []Value{Number(1), StringValue("")}
	}
	f.p, f.done = p, done
	f.fn = nativeFunc{fn: fn, realm: r.realm, nativeRare: &noRare, direct: fn != nil}
	f.Object = Object{shape: r.fnShape(), slots: r.resolvingSlots, proto: r.functionProto, class: classFunction,
		flags: objExtensible | objCallable | objNative | objSharedSlots}
	return &f.Object
}

// createResolvingFunctions implements §27.2.1.3. done says whether one of
// them was called.
func (r *Runtime) createResolvingFunctions(p *Object, done *bool) (resolve, reject *Object) {
	fs := &[2]resolvingFunc{}
	return r.initResolving(&fs[0], resolveFn, p, done), r.initResolving(&fs[1], rejectFn, p, done)
}

// newPromise implements new Promise(executor) (§27.2.3.1).
func (r *Runtime) newPromise(executor Value, nt *Object) Value {
	if !executor.isCallable() {
		panic(r.newTypeError("Promise resolver %s is not a function", r.noSideEffectsToString(executor)))
	}
	proto := r.promiseProto
	if nt != r.promiseCtor {
		proto = r.getPrototypeFromConstructor(nt, proto)
	}
	p, f := r.newPromiseObject(proto), executor.obj()
	c := f.closure()
	if c == nil || c.realm != r.realm || c.code.isGen || c.code.isAsync || c.code.isClassCtor {
		done := false
		res, rej := r.createResolvingFunctions(p, &done)
		if exc := r.tryCall(func() { r.call(executor, Undefined, objVal(res), objVal(rej)) }); exc != nil && !done {
			done = true
			r.rejectPromise(p, exc.val)
		}
		return objVal(p)
	}
	var args []Value
	var done *bool
	if c.code.lazy != nil {
		r.compileLazy(c.code)
	}
	if c.code.nparams < 2 && !c.code.readsArgs {
		// (nobody sees that there is no function to reject it with)
		fs := &struct {
			resolve resolvingFunc
			arg     [1]Value
			done    bool
		}{}
		done = &fs.done
		fs.arg[0] = objVal(r.initResolving(&fs.resolve, resolveFn, p, done))
		args = fs.arg[:]
	} else {
		fs := &struct {
			resolve, reject resolvingFunc
			args            [2]Value
			done            bool
		}{}
		done = &fs.done
		fs.args = [2]Value{objVal(r.initResolving(&fs.resolve, resolveFn, p, done)), objVal(r.initResolving(&fs.reject, rejectFn, p, done))}
		args = fs.args[:]
	}
	_, _, exc := r.run(r.newPooledFrame(f, c, r.callThis(c, Undefined), args, nil))
	if exc != nil && !*done {
		*done = true
		r.rejectPromise(p, exc.val)
	}
	return objVal(p)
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
	exc = r.tryCall(func() { then = r.getFieldCached(o, atomThen, objVal(o), c) })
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
		r.jobs.push(job{kind: jobFollow, what: unsafe.Pointer(p), arg: resolution, realm: r.realm})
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
	if re.next == nil {
		r.enqueueReaction(re, kind, pd.result)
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
	in := re.realm
	if h := re.handler(kind); h != nil {
		if of := realmOf(h); of != nil {
			in = of
		}
	}
	r.jobs.push(job{kind: kind, what: unsafe.Pointer(re), arg: arg, realm: in})
}

// promiseReactionJob implements §27.2.2.1 NewPromiseReactionJob.
func (r *Runtime) promiseReactionJob(re *promiseReaction, kind jobKind, argument Value) {
	r.curReaction = re // the microtask stack traces continue from
	switch re.kind {
	case reactAwait:
		gs, mode := re.awaiter(), resumeNext
		if kind == jobRejected {
			mode = resumeThrow
		} else if op := gs.fr.suspendOp; op == OpYield || op == opYieldRawAsync {
			// A reaction while stopped at yield unwraps a return request.
			mode = resumeReturn
		}
		r.resumeFrame(gs.fr, mode, argument)
		r.runCoroutine(gs)
		return
	case reactFuncs:
		if f := (*reactionFuncs)(re.a); kind == jobRejected {
			f.rejected(argument)
		} else {
			f.fulfilled(argument)
		}
		return
	case reactElement:
		(*combinator)(re.a).settled(r, int(re.index), argument, kind == jobFulfilled)
		return
	}
	result, exc, threw := argument, (*Exception)(nil), kind == jobRejected
	if h := re.handler(kind); h != nil {
		if callbacksDisabled(h) {
			return // HTML: the handler's realm can no longer run script
		}
		if re.kind == reactThen {
			re.a, re.b = nil, nil // (the promise that then returned keeps the reaction)
		}
		if result, exc = r.callHandler(h, argument); exc != nil {
			result = exc.val
		}
		threw = exc != nil
	}
	if re.kind == reactCap {
		if cap := (*reactionCap)(re.a).cap; cap == nil {
		} else if threw {
			cap.doReject(r, result)
		} else {
			cap.doResolve(r, result)
		}
		return
	}
	if re.derived != nil {
		r.settlePromise(re.derived, result, threw)
	}
}

// settlePromise rejects or resolves p.
func (r *Runtime) settlePromise(p *Object, v Value, reject bool) {
	if reject {
		r.rejectPromise(p, v)
	} else {
		r.resolvePromise(p, v)
	}
}

// callHandler calls the handler f of a reaction, of the current realm.
func (r *Runtime) callHandler(f *Object, v Value) (result Value, exc *Exception) {
	args := r.jobArg[:] // (a job runs no others)
	args[0] = v
	if c := f.closure(); c != nil && c.realm == r.realm && !c.code.isGen && f.flags&(objWebCtor|objIllegalCtor|objClassCtor) == 0 {
		if this := r.callThis(c, Undefined); c.code.isAsync {
			result = r.callAsync(f, c, this, args)
		} else {
			result, _, exc = r.run(r.newPooledFrame(f, c, this, args, nil))
		}
	} else {
		exc = r.tryCall(func() { result = r.callObj(f, Undefined, args) })
	}
	args[0] = Undefined
	return result, exc
}

// follow implements the job of resolving p with o, another of the engine's
// promises (NewPromiseResolveThenableJob).
func (r *Runtime) follow(p, o *Object) {
	pd := promiseOf(o)
	kind := jobFollowed
	switch pd.state {
	case promisePending:
		r.addReaction(o, &promiseReaction{derived: p, realm: r.realm})
		return
	case promiseRejected:
		if !pd.isHandled && r.rejectionTracker != nil {
			r.rejectionTracker(o, rejectionHandle)
		}
		kind = jobFollowedRejected
	}
	pd.isHandled = true
	r.jobs.push(job{kind: kind, what: unsafe.Pointer(p), arg: pd.result, realm: r.realm})
}

// performPromiseThen implements §27.2.5.4.1. The promise that the handlers'
// results are for is that of cap (nil: there is none).
func (r *Runtime) performPromiseThen(p *Object, onFulfilled, onRejected Value, cap *promiseCapability) {
	c := &reactionCap{cap: cap}
	if onFulfilled.isCallable() {
		c.onFulfilled = onFulfilled.obj()
	}
	if onRejected.isCallable() {
		c.onRejected = onRejected.obj()
	}
	r.addReaction(p, &promiseReaction{kind: reactCap, a: unsafe.Pointer(c), realm: r.realm})
}

// performPromiseThenNative subscribes Go callbacks.
func (r *Runtime) performPromiseThenNative(p *Object, onFulfilled, onRejected func(Value) Value) {
	r.addReaction(p, &promiseReaction{kind: reactFuncs, a: unsafe.Pointer(&reactionFuncs{onFulfilled, onRejected}), realm: r.realm})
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
		return r.newPromise(arg(args, 0), nt)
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
		var res Value
		var rest []Value
		if len(args) > 1 {
			rest = args[1:]
		}
		if exc := r.tryCall(func() { res = r.call(arg(args, 0), Undefined, rest...) }); exc != nil {
			cap := r.newPromiseCapability(this)
			cap.doReject(r, exc.val)
			return cap.promise
		}
		// PromiseResolve preserves the identity of a matching promise,
		// including one returned from a subclass.
		return r.promiseResolve(this.obj(), res)
	})
	r.defineFunc(ctor, "all", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combAll)
	})
	r.defineFunc(ctor, "allSettled", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseCombinator(this, arg(args, 0), combAllSettled)
	})
	r.defineFunc(ctor, "allKeyed", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseKeyed(this, arg(args, 0), combAllKeyed)
	})
	r.defineFunc(ctor, "allSettledKeyed", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.promiseKeyed(this, arg(args, 0), combAllSettledKeyed)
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
			r.performPromiseThen(p, onFulfilled, onRejected, cap)
			return cap.promise
		}
	}
	d := &thenPromise{}
	d.Object = Object{shape: r.rootShape, proto: r.promiseProto, class: classPromise, flags: objExtensible}
	d.re.derived, d.re.realm = &d.Object, r.realm
	if onFulfilled.isCallable() {
		d.re.a = unsafe.Pointer(onFulfilled.obj())
	}
	if onRejected.isCallable() {
		d.re.b = unsafe.Pointer(onRejected.obj())
	}
	r.addReaction(p, &d.re)
	return objVal(&d.Object)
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

// combKind says which function a combinator is of.
type combKind uint8

const (
	combAll combKind = iota
	combAllSettled
	combAny
	combRace
	combAllKeyed
	combAllSettledKeyed
)

func (k combKind) all() bool { return k == combAll || k == combAllKeyed }

// combNames are the combinators that stack traces show.
var combNames = [...]string{
	combAll: "Promise.all", combAllSettled: "Promise.allSettled",
	combAllKeyed: "Promise.allKeyed", combAllSettledKeyed: "Promise.allSettledKeyed",
}

// combinator is what Promise.all, allSettled, any or race waits with.
type combinator struct {
	kind combKind
	cap  *promiseCapability
	// values has the outcomes so far, and remaining counts those to come
	values    []Value
	keys      []Atom // for the keyed variants, in enumeration order
	remaining int
}

// done counts an outcome that is there.
func (c *combinator) done(r *Runtime) Value {
	if c.remaining--; c.remaining > 0 {
		return Undefined
	}
	switch c.kind {
	case combAllKeyed, combAllSettledKeyed:
		o := r.newObjectProto(nil, classObject)
		for i, k := range c.keys {
			r.createDataProperty(o, k, c.values[i])
		}
		return c.cap.doResolve(r, objVal(o))
	case combAll, combAllSettled:
		c.cap.doResolve(r, objVal(r.newArrayFrom(c.values)))
	case combAny:
		e := r.newError(errAggregate, "All promises were rejected")
		r.setOwn(e, atomErrors, objVal(r.newArrayFrom(c.values)), propHidden)
		c.cap.doReject(r, objVal(e))
	}
	return Undefined
}

var (
	statusFulfilled = sharedString("fulfilled")
	statusRejected  = sharedString("rejected")
)

// settled takes v, the outcome of promise i.
func (c *combinator) settled(r *Runtime, i int, v Value, fulfilled bool) Value {
	switch {
	case c.kind == combAllSettled || c.kind == combAllSettledKeyed:
		status, key := statusFulfilled, atomValue
		if !fulfilled {
			status, key = statusRejected, atomReason
		}
		shape := r.rootShape.withProp(atomStatus, propDefault).withProp(key, propDefault)
		v = objVal(r.newLiteralObject(shape, []Value{strVal(status), v}))
	case c.kind == combRace || fulfilled != c.kind.all():
		// it decides
		if fulfilled {
			c.cap.doResolve(r, v)
		} else {
			c.cap.doReject(r, v)
		}
		return Undefined
	}
	c.values[i] = v
	return c.done(r)
}

// element makes the functions that then gets for promise i: undefined for an
// outcome that decides.
func (c *combinator) element(r *Runtime, i int) (onFulfilled, onRejected Value) {
	called := false
	settle := func(fulfilled bool) Value {
		f := r.newNativeFunc("", 1, func(r *Runtime, _ Value, a []Value) Value {
			if !called {
				called = true
				return c.settled(r, i, arg(a, 0), fulfilled)
			}
			return Undefined
		})
		if name := combNames[c.kind]; fulfilled && name != "" {
			f.native().rare().comb = &combElem{name, i, c.cap}
		}
		return objVal(f)
	}
	if c.kind != combAny {
		onFulfilled = settle(true)
	}
	if !c.kind.all() {
		onRejected = settle(false)
	}
	return onFulfilled, onRejected
}

func (r *Runtime) getPromiseResolve(ctor Value) Value {
	resolve := r.get(ctor.obj(), atomResolve, ctor)
	if !resolve.isCallable() {
		panic(r.newTypeError("resolve is not a function"))
	}
	return resolve
}

// promiseKeyed visits enumerable own keys, including symbols. Get each
// value and attach its reactions before observing the next descriptor.
func (r *Runtime) promiseKeyed(ctor, input Value, kind combKind) Value {
	cap := r.newPromiseCapability(ctor)
	exc := r.tryCall(func() {
		resolve := r.getPromiseResolve(ctor)
		if !input.IsObject() {
			panic(r.newTypeError("%s requires an object", combNames[kind]))
		}
		keys := r.ownPropertyKeys(input.obj())
		c := &combinator{kind: kind, cap: cap, remaining: 1,
			keys: make([]Atom, 0, len(keys)), values: make([]Value, 0, len(keys))}
		slot := 0
		for _, k := range keys {
			if enumerable, _ := r.ownEnumerable(input.obj(), k, &slot); !enumerable {
				continue
			}
			v := r.get(input.obj(), k, input)
			i := len(c.keys)
			c.keys = append(c.keys, k)
			c.values = append(c.values, Undefined)
			c.remaining++
			r.combineValue(c, i, ctor, resolve, v)
		}
		c.done(r)
	})
	if exc != nil {
		cap.doReject(r, exc.val)
	}
	return cap.promise
}

// promiseCombinator implements Promise.all/allSettled/any/race (§27.2.4).
func (r *Runtime) promiseCombinator(ctor Value, iterable Value, kind combKind) Value {
	cap := r.newPromiseCapability(ctor)
	// IteratorStepValue errors do not close the iterator. Failures while
	// resolving a yielded value or invoking then do.
	var it *iterRecord
	processing := false
	exc := r.tryCall(func() {
		resolve := r.getPromiseResolve(ctor)
		it = r.getIterator(iterable, false)
		v, ok := r.iterStep(it)
		if !ok {
			// No reaction needs to retain this state.
			empty := combinator{kind: kind, cap: cap, remaining: 1}
			empty.done(r)
			return
		}
		c := &combinator{kind: kind, cap: cap, remaining: 1}
		// Resolution can change the length. Only use it as a hint.
		if kind != combRace && it.arr != nil {
			if a := it.arr.dense(); a != nil {
				c.values = make([]Value, 0, min(len(a.arr), 1024))
			}
		}
		for i := 0; ok; i++ {
			if kind != combRace {
				c.values = append(c.values, Undefined)
				c.remaining++
			}
			processing = true
			r.combineValue(c, i, ctor, resolve, v)
			processing = false
			v, ok = r.iterStep(it)
		}
		if kind != combRace {
			c.done(r)
		}
	})
	if exc != nil {
		if processing {
			r.iteratorCloseQuiet(it)
		}
		cap.doReject(r, exc.val)
	}
	return cap.promise
}

// A fulfilled input has no waiting list. Keep the combinator and index
// in the job itself, still enqueuing one microtask per element.
func (r *Runtime) enqueueElement(c *combinator, i int, result Value) {
	r.jobs.push(job{kind: jobElement, what: unsafe.Pointer(c), index: uint32(i), arg: result, realm: r.realm})
}

// combineValue resolves the i-th input and attaches its reactions.
func (r *Runtime) combineValue(c *combinator, i int, ctor, resolve, v Value) {
	var p Value
	if resolve.obj() == r.promiseResolveFn {
		// Intrinsic Promise.resolve creates an already fulfilled promise
		// for a primitive. Nothing observes that promise with the usual then.
		if !v.IsObject() && c.cap.native != nil && r.promiseMethodsIntact() {
			r.enqueueElement(c, i, v)
			return
		}
		p = r.promiseResolve(ctor.obj(), v)
	} else {
		p = r.call(resolve, ctor, v)
	}
	if c.cap.native != nil && p.IsObject() && r.plainPromise(p.obj()) {
		if pd := promiseOf(p.obj()); pd.state == promiseFulfilled {
			pd.isHandled = true
			r.enqueueElement(c, i, pd.result)
			return
		}
		// Pending and rejected promises retain the normal reaction and
		// rejection tracking paths.
		r.addReaction(p.obj(), &promiseReaction{kind: reactElement, a: unsafe.Pointer(c), index: uint32(i), realm: r.realm})
		return
	}
	var onF, onR Value
	if c.kind == combRace {
		onF, onR = c.cap.resolveValue(r), c.cap.rejectValue(r)
	} else if onF, onR = c.element(r, i); onF.IsUndefined() {
		onF = c.cap.resolveValue(r)
	} else if onR.IsUndefined() {
		onR = c.cap.rejectValue(r)
	}
	r.invoke(p, atomThen, onF, onR)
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
	if c := f.closure(); c != nil {
		return c.realm != nil && c.realm.callbacksDisabled
	}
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
