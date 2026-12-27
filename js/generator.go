package js

import "unsafe"

// Generators, async functions and async generators (§27.3 - §27.7).

const (
	genSuspendedStart = iota
	genSuspendedYield
	genExecuting
	genAwaitingReturn
	genCompleted
)

const (
	coSyncGen = iota
	coAsyncFunc
	coAsyncGen
)

type asyncGenRequest struct {
	mode    int
	val     Value
	promise *Object
}

// genState is the state of a generator / async function activation.
type genState struct {
	fr    *frame
	kind  uint8
	state uint8
	// yields says that what its yield* yields is the value itself, not the
	// result object of the other iterator (see stepOut)
	yields bool
	// promise is the result of an async function
	promise *Object
	// await is what its awaits, and those of an async generator, wait with
	await *promiseReaction
	// async generator request queue
	queue       []asyncGenRequest
	completedFn *Object // for stack traces of a completed async generator
}

// nextRequest takes the first request from the queue.
func (gs *genState) nextRequest() asyncGenRequest {
	req := gs.queue[0]
	gs.queue[0] = asyncGenRequest{}
	if len(gs.queue) == 1 {
		gs.queue = gs.queue[:0]
	} else {
		gs.queue = gs.queue[1:]
	}
	return req
}

// newCoroutine makes the activation of a generator or async function.
func (r *Runtime) newCoroutine(f *Object, c *closure, this Value, args []Value) *genState {
	if c.code.lazy != nil {
		r.compileLazy(c.code)
	}
	if c.code.isAsync {
		return r.newAsyncState(f, c, this, args)
	}
	co, buf := r.newCoroutineObject(int(c.code.nlocals) + int(c.code.maxStack))
	gs := &co.gs
	gs.fr, gs.kind = &co.fr, coSyncGen
	r.initFrame(gs.fr, f, c, this, args, buf)
	gs.fr.gen = gs
	return gs
}

// A synchronous generator owns its frame until it is collected.
type coroutine struct {
	gs genState
	fr frame
}

// An async function may suspend at any depth. A scheduled reaction or a
// generator object may outlive the body, so only the frame is reusable.
type asyncState struct {
	gs    genState
	await promiseReaction
}

type asyncGeneratorState struct {
	asyncState
	first [1]asyncGenRequest
}

func (r *Runtime) newAsyncState(f *Object, c *closure, this Value, args []Value) *genState {
	var a *asyncState
	if c.code.isGen {
		g := r.kinds.asyncGenerator.zero(r)
		g.gs.queue = g.first[:0]
		a = &g.asyncState
	} else {
		a = r.kinds.asyncFunction.zero(r)
	}
	gs := &a.gs
	gs.await, gs.kind = &a.await, coAsyncFunc
	a.await.kind, a.await.a = reactAwait, unsafe.Pointer(gs)

	var fr *frame
	if n := len(r.asyncFrames); n > 0 {
		fr = r.asyncFrames[n-1]
		r.asyncFrames[n-1] = nil
		r.asyncFrames = r.asyncFrames[:n-1]
	} else {
		fr = new(frame)
	}
	need := int(c.code.nlocals) + int(c.code.maxStack)
	buf := fr.buf
	if cap(buf) < need {
		buf = make([]Value, need, need+8)
	}
	r.initFrame(fr, f, c, this, args, buf[:need])
	gs.fr, fr.gen = fr, gs
	return gs
}

// finishAsync is called once when the body can never be resumed. Neither
// pending generator requests nor the reaction refer to the recycled storage.
func (r *Runtime) finishAsync(gs *genState) {
	fr := gs.fr
	gs.state, gs.fr = genCompleted, nil
	if gs.kind == coAsyncGen {
		gs.completedFn = fr.fnObj
	}
	if len(r.asyncFrames) >= 32 || cap(fr.buf) > 128 || cap(fr.cells) > 32 || cap(fr.tries) > 32 {
		return
	}
	clear(fr.buf)
	clear(fr.cells)
	*fr = frame{buf: fr.buf, cells: fr.cells[:0], tries: fr.tries[:0]}
	r.asyncFrames = append(r.asyncFrames, fr)
}

// newCoroutineObject allocates a coroutine with the n registers of its frame,
// in one piece for up to 22.
func (r *Runtime) newCoroutineObject(n int) (*coroutine, []Value) {
	switch {
	case n <= 6:
		c := r.kinds.coroutine6.zero(r)
		return &c.coroutine, c.buf[:n:n]
	case n <= 10:
		c := r.kinds.coroutine10.zero(r)
		return &c.coroutine, c.buf[:n:n]
	case n <= 14:
		c := r.kinds.coroutine14.zero(r)
		return &c.coroutine, c.buf[:n:n]
	case n <= 22:
		c := r.kinds.coroutine22.zero(r)
		return &c.coroutine, c.buf[:n:n]
	}
	return &coroutine{}, make([]Value, n)
}

type coroutineWith[B any] struct {
	coroutine
	buf B
}

// callAsync calls an async function.
func (r *Runtime) callAsync(f *Object, c *closure, this Value, args []Value) Value {
	if c.code.lazy != nil {
		r.compileLazy(c.code)
	}
	if c.code.awaits {
		return r.startCoroutine(r.newCoroutine(f, c, this, args))
	}
	// (it runs to its end like others)
	p := r.newPromiseObject(nil)
	if len(r.frames) >= r.maxDepth {
		r.rejectPromise(p, r.newRangeError("Maximum call stack size exceeded").val)
		return objVal(p)
	}
	v, _, exc := r.run(r.newPooledFrame(f, c, this, args, nil))
	if exc != nil {
		v = exc.val
	}
	r.settlePromise(p, v, exc != nil)
	return objVal(p)
}

// startCoroutine is called when a generator or async function is invoked:
// it runs the prologue and returns the generator object / promise.
func (r *Runtime) startCoroutine(gs *genState) Value {
	fr := gs.fr
	code := fr.code
	if !code.isGen {
		p := r.newPromiseObject(nil)
		gs.promise, gs.state = p, genExecuting
		r.runCoroutine(gs)
		if gs.fr != nil {
			gs.fr.args = nil
		}
		return objVal(p)
	}
	if code.isAsync {
		gs.kind = coAsyncGen
	}
	// run parameter initialization up to OpInitialYield
	r.exec(fr)
	fr.args = nil
	proto, class := r.generatorProto, classGenerator
	if code.isAsync {
		proto, class = r.asyncGeneratorProto, classAsyncGenerator
	}
	if fr.fnObj != nil {
		p := r.get(fr.fnObj, atomPrototype, objVal(fr.fnObj))
		if p.IsObject() {
			proto = p.obj()
		}
	}
	gs.state = genSuspendedStart
	o := r.kinds.extended.zero(r)
	return objVal(o.init(Object{shape: r.rootShape, proto: proto, class: class, flags: objExtensible}, objExt{internal: gs}))
}

// resumeFrame prepares fr for resumption with a value / mode.
func (r *Runtime) resumeFrame(fr *frame, mode int, v Value) {
	fr.resumeMode = mode
	if mode == resumeThrow && fr.suspendOp != OpYieldRaw && fr.suspendOp != opYieldRawAsync {
		fr.pendingExc = r.exception(v)
		fr.resumeMode = resumeNext
		return
	}
	if fr.suspendOp != OpInitialYield {
		fr.stack[fr.sp] = v
		fr.sp++
	}
}

// runCoroutine runs an async function / async generator frame until it
// suspends or completes, dispatching the outcome.
func (r *Runtime) runCoroutine(gs *genState) {
	fr := gs.fr
	if fr.clo != nil && fr.clo.realm != r.realm && fr.clo.realm != nil {
		prev := r.realm
		r.realm = fr.clo.realm
		defer func() { r.realm = prev }()
	}
	if len(r.frames) >= r.maxDepth {
		r.coroutineDone(gs, r.newRangeError("Maximum call stack size exceeded").val, true)
		return
	}
	v, susp, exc := r.run(fr)
	if exc != nil {
		r.coroutineDone(gs, exc.val, true)
		return
	}
	if !susp {
		r.coroutineDone(gs, v, false)
		return
	}
	if fr.suspendOp == OpAwait {
		r.awaitValue(gs, v)
		return
	}
	// async generator yield
	r.asyncGenYield(gs, v)
}

// awaitValue implements Await (§27.7.5.3) for a suspended coroutine.
func (r *Runtime) awaitValue(gs *genState, v Value) {
	gs.await.realm = r.realm
	if !v.IsObject() {
		// (a promise that is resolved with it would do just that)
		r.enqueueReaction(gs.await, jobFulfilled, v)
		return
	}
	o := v.obj()
	if promiseOf(o) != nil {
		same := r.plainPromise(o)
		if !same {
			var ctor Value
			if exc := r.tryCall(func() { ctor = r.get(o, atomConstructor, v) }); exc != nil {
				r.resumeFrame(gs.fr, resumeThrow, exc.val)
				r.runCoroutine(gs)
				return
			}
			same = ctor.IsObject() && ctor.obj() == r.promiseCtor
		}
		if same {
			r.addReaction(o, gs.await)
			return
		}
	}
	then, exc := r.getThen(v)
	switch {
	case exc != nil:
		r.enqueueReaction(gs.await, jobRejected, exc.val)
	case then.isCallable():
		p := r.newPromiseObject(nil)
		r.resolveThenable(p, v, then)
		r.addReaction(p, gs.await)
	default:
		r.enqueueReaction(gs.await, jobFulfilled, v)
	}
}

// resultPromise is the promise an async function settles, or that of the
// request an async generator is serving; nil if none.
func (gs *genState) resultPromise() *Object {
	if gs.kind == coAsyncGen && len(gs.queue) > 0 {
		return gs.queue[0].promise
	}
	return gs.promise
}

func (r *Runtime) coroutineDone(gs *genState, v Value, isThrow bool) {
	r.finishAsync(gs)
	p := gs.promise
	if gs.kind == coAsyncGen {
		p = gs.nextRequest().promise
		if !isThrow {
			v = objVal(r.createIterResult(v, true))
		}
	}
	if isThrow {
		r.rejectPromise(p, v)
	} else {
		r.resolvePromise(p, v)
	}
	if gs.kind == coAsyncGen {
		r.asyncGenResumeNext(gs)
	}
}

// createIterResult implements §7.4.14 CreateIterResultObject.
func (r *Runtime) createIterResult(v Value, done bool) *Object {
	if o := r.madeObject(2, false); o != nil {
		o.shape, o.slots[0], o.slots[1] = r.iterResultShape, v, Bool(done)
		return o
	}
	p := &withValues[Object, [2]Value]{buf: [2]Value{v, Bool(done)}}
	p.head = Object{shape: r.iterResultShape, proto: r.objectProto, flags: objExtensible, slots: p.buf[:]}
	return &p.head
}

// ---------------------------------------------------------------------------
// sync generators

func (r *Runtime) thisGenerator(v Value, method string) *genState {
	if v.IsObject() && v.obj().class == classGenerator {
		if gs, ok := v.obj().internal().(*genState); ok {
			return gs
		}
	}
	panic(r.newTypeError("%s called on incompatible receiver", method))
}

// generatorResume implements GeneratorResume / GeneratorResumeAbrupt.
func (r *Runtime) generatorResume(gs *genState, mode int, v Value) Value {
	return r.stepped(r.generatorStep(gs, mode, v))
}

// generatorStep is generatorResume without the result object.
func (r *Runtime) generatorStep(gs *genState, mode int, v Value) (Value, stepKind) {
	switch gs.state {
	case genExecuting:
		panic(r.newTypeError("cannot invoke a running generator"))
	case genSuspendedStart:
		if mode != resumeNext {
			gs.state = genCompleted
			gs.fr = nil
		}
	}
	if gs.state == genCompleted {
		switch mode {
		case resumeThrow:
			panic(r.exception(v))
		case resumeReturn:
			return v, stepDone
		}
		return Undefined, stepDone
	}
	fr := gs.fr
	r.resumeFrame(fr, mode, v)
	gs.state = genExecuting
	defer func() {
		if gs.state == genExecuting { // it threw
			gs.state, gs.fr = genCompleted, nil
		}
	}()
	res, susp := r.exec(fr)
	if susp {
		gs.state = genSuspendedYield
		if fr.suspendOp == OpYieldRaw && !gs.yields {
			return res, stepResult
		}
		gs.yields = false
		return res, stepValue
	}
	gs.state = genCompleted
	gs.fr = nil
	return res, stepDone
}

// ---------------------------------------------------------------------------
// async generators (§27.6.3)

func (r *Runtime) asyncGenEnqueue(this Value, mode int, v Value) Value {
	p := r.newPromiseObject(nil)
	var gs *genState
	if this.IsObject() && this.obj().class == classAsyncGenerator {
		gs, _ = this.obj().internal().(*genState)
	}
	if gs == nil {
		r.rejectPromise(p, objVal(r.newError(errType, "not an AsyncGenerator")))
		return objVal(p)
	}
	gs.queue = append(gs.queue, asyncGenRequest{mode: mode, val: v, promise: p})
	if gs.state != genExecuting && gs.state != genAwaitingReturn {
		r.asyncGenResumeNext(gs)
	}
	return objVal(p)
}

// asyncGenResumeNext drains the request queue while the generator is not
// running (AsyncGeneratorResumeNext / AsyncGeneratorDrainQueue).
func (r *Runtime) asyncGenResumeNext(gs *genState) {
	for {
		if gs.state == genExecuting || gs.state == genAwaitingReturn {
			return
		}
		if len(gs.queue) == 0 {
			return
		}
		req := gs.queue[0]
		if req.mode != resumeNext {
			if gs.state == genSuspendedStart {
				r.finishAsync(gs)
			}
			if gs.state == genCompleted {
				if req.mode == resumeReturn {
					gs.state = genAwaitingReturn
					r.asyncGenAwaitReturn(gs, req)
					return
				}
				gs.nextRequest()
				r.rejectPromise(req.promise, req.val)
				continue
			}
		} else if gs.state == genCompleted {
			gs.nextRequest()
			r.resolvePromise(req.promise, objVal(r.createIterResult(Undefined, true)))
			continue
		}
		// resume the generator body
		gs.state = genExecuting
		if req.mode == resumeReturn {
			// AsyncGeneratorUnwrapYieldResumption awaits the caller's
			// value before yield* looks up the inner return method.
			r.awaitValue(gs, req.val)
			return
		}
		r.resumeFrame(gs.fr, req.mode, req.val)
		r.runCoroutine(gs)
		return
	}
}

func (r *Runtime) asyncGenAwaitReturn(gs *genState, req asyncGenRequest) {
	var p *Object
	if exc := r.tryCall(func() { p = r.promiseResolveIntrinsic(req.val) }); exc != nil {
		gs.state = genCompleted
		gs.nextRequest()
		r.rejectPromise(req.promise, exc.val)
		r.asyncGenResumeNext(gs)
		return
	}
	r.performPromiseThenNative(p, func(v Value) Value {
		gs.state = genCompleted
		gs.nextRequest()
		r.resolvePromise(req.promise, objVal(r.createIterResult(v, true)))
		r.asyncGenResumeNext(gs)
		return Undefined
	}, func(e Value) Value {
		gs.state = genCompleted
		gs.nextRequest()
		r.rejectPromise(req.promise, e)
		r.asyncGenResumeNext(gs)
		return Undefined
	})
}

// asyncGenYield handles a yield of an async generator (AsyncGeneratorYield).
func (r *Runtime) asyncGenYield(gs *genState, v Value) {
	gs.state = genSuspendedYield
	r.resolvePromise(gs.nextRequest().promise, objVal(r.createIterResult(v, false)))
	r.asyncGenResumeNext(gs)
}

// ---------------------------------------------------------------------------
// prototypes

func (r *Runtime) initGenerators() {
	// %GeneratorFunction.prototype% and %GeneratorPrototype%
	r.generatorFunctionProto = r.newObjectProto(r.functionProto, classObject)
	r.generatorProto = r.newObjectProto(r.iteratorProto, classObject)
	r.asyncFunctionProto = r.newObjectProto(r.functionProto, classObject)
	r.asyncGeneratorFunctionProto = r.newObjectProto(r.functionProto, classObject)
	r.asyncGeneratorProto = r.newObjectProto(r.asyncIteratorProto, classObject)

	gp := r.generatorProto
	r.generatorNext = r.defineNext(gp, 1, func(r *Runtime, this, v Value) (Value, stepKind) {
		return r.generatorStep(r.thisGenerator(this, "next"), resumeNext, v)
	})
	r.generatorNext.native().direct = false // (see jitCall)
	r.defineFunc(gp, "return", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.generatorResume(r.thisGenerator(this, "return"), resumeReturn, arg(args, 0))
	})
	r.defineFunc(gp, "throw", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.generatorResume(r.thisGenerator(this, "throw"), resumeThrow, arg(args, 0))
	})
	r.setOwn(gp, symToStringTag, StringValue("Generator"), propConfigurable)

	agp := r.asyncGeneratorProto
	r.defineFunc(agp, "next", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.asyncGenEnqueue(this, resumeNext, arg(args, 0))
	})
	r.defineFunc(agp, "return", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.asyncGenEnqueue(this, resumeReturn, arg(args, 0))
	})
	r.defineFunc(agp, "throw", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.asyncGenEnqueue(this, resumeThrow, arg(args, 0))
	})
	r.setOwn(agp, symToStringTag, StringValue("AsyncGenerator"), propConfigurable)

	mkCtor := func(name string, fproto, instProto *Object, kind string) *Object {
		c := r.newNativeCtor(name, 1, func(r *Runtime, this Value, args []Value) Value {
			return r.createDynamicFunction(args, kind, nil)
		}, func(r *Runtime, args []Value, nt *Object) Value {
			return r.createDynamicFunction(args, kind, nt)
		}, nil)
		c.proto = r.functionCtor
		r.setOwn(c, atomPrototype, objVal(fproto), 0)
		r.setOwn(fproto, atomConstructor, objVal(c), propConfigurable)
		if instProto != nil {
			r.setOwn(fproto, atomPrototype, objVal(instProto), propConfigurable)
			r.setOwn(instProto, atomConstructor, objVal(fproto), propConfigurable)
		}
		r.setOwn(fproto, symToStringTag, StringValue(name), propConfigurable)
		return c
	}
	mkCtor("GeneratorFunction", r.generatorFunctionProto, gp, "generator")
	mkCtor("AsyncFunction", r.asyncFunctionProto, nil, "async")
	mkCtor("AsyncGeneratorFunction", r.asyncGeneratorFunctionProto, agp, "asyncGenerator")
}
