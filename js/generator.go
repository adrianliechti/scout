package js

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
	mode int
	val  Value
	cap  *promiseCapability
}

// genState is the state of a generator / async function activation.
type genState struct {
	fr    *frame
	kind  int
	state int
	// async function result
	cap *promiseCapability
	// async generator request queue
	queue []*asyncGenRequest
}

// startCoroutine is called when a generator or async function is invoked:
// it runs the prologue and returns the generator object / promise.
func (r *Runtime) startCoroutine(fr *frame) Value {
	code := fr.code
	switch {
	case code.isGen:
		gs := &genState{fr: fr, kind: coSyncGen}
		if code.isAsync {
			gs.kind = coAsyncGen
		}
		fr.gen = gs
		// run parameter initialization up to OpInitialYield
		r.exec(fr)
		fr.args = nil
		def := r.generatorProto
		class := classGenerator
		if code.isAsync {
			def = r.asyncGeneratorProto
			class = classAsyncGenerator
		}
		proto := def
		if fr.fnObj != nil {
			p := r.get(fr.fnObj, atomPrototype, objVal(fr.fnObj))
			if p.IsObject() {
				proto = p.obj()
			}
		}
		o := r.newObjectProto(proto, class)
		o.extend().internal = gs
		gs.state = genSuspendedStart
		return objVal(o)
	default:
		gs := &genState{fr: fr, kind: coAsyncFunc, cap: r.newNativeCapability(), state: genExecuting}
		fr.gen = gs
		r.runCoroutine(gs)
		fr.args = nil
		return gs.cap.promise
	}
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
	var v Value
	var susp bool
	exc := r.tryCall(func() { v, susp = r.exec(fr) })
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
	fr := gs.fr
	var p *Object
	if exc := r.tryCall(func() { p = r.promiseResolveIntrinsic(v) }); exc != nil {
		r.resumeFrame(fr, resumeThrow, exc.val)
		r.runCoroutine(gs)
		return
	}
	r.performAwait(p, gs, func(val Value) Value {
		r.resumeFrame(fr, resumeNext, val)
		r.runCoroutine(gs)
		return Undefined
	}, func(reason Value) Value {
		r.resumeFrame(fr, resumeThrow, reason)
		r.runCoroutine(gs)
		return Undefined
	})
}

// resultPromise is the promise an async function settles, or that of the
// request an async generator is serving; nil if none.
func (gs *genState) resultPromise() *Object {
	var p Value
	switch gs.kind {
	case coAsyncFunc:
		if gs.cap != nil {
			p = gs.cap.promise
		}
	case coAsyncGen:
		if len(gs.queue) > 0 {
			p = gs.queue[0].cap.promise
		}
	}
	if !p.IsObject() {
		return nil
	}
	return p.obj()
}

func (r *Runtime) coroutineDone(gs *genState, v Value, isThrow bool) {
	switch gs.kind {
	case coAsyncFunc:
		gs.state = genCompleted
		if isThrow {
			gs.cap.doReject(r, v)
		} else {
			gs.cap.doResolve(r, v)
		}
	case coAsyncGen:
		gs.state = genCompleted
		gs.fr = &frame{code: gs.fr.code, fnObj: gs.fr.fnObj}
		req := gs.queue[0]
		gs.queue = gs.queue[1:]
		if isThrow {
			req.cap.doReject(r, v)
		} else {
			req.cap.doResolve(r, objVal(r.createIterResult(v, true)))
		}
		r.asyncGenResumeNext(gs)
	}
}

// createIterResult implements §7.4.14 CreateIterResultObject.
func (r *Runtime) createIterResult(v Value, done bool) *Object {
	p := &object2{buf: [2]Value{v, Bool(done)}}
	p.Object = Object{shape: r.iterResultShape, proto: r.objectProto, flags: objExtensible, slots: p.buf[:]}
	return &p.Object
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
		if fr.suspendOp == OpYieldRaw {
			return res, stepResult
		}
		return res, stepValue
	}
	gs.state = genCompleted
	gs.fr = nil
	return res, stepDone
}

// ---------------------------------------------------------------------------
// async generators (§27.6.3)

func (r *Runtime) asyncGenEnqueue(this Value, mode int, v Value) Value {
	cap := r.newNativeCapability()
	var gs *genState
	if this.IsObject() && this.obj().class == classAsyncGenerator {
		gs, _ = this.obj().internal().(*genState)
	}
	if gs == nil {
		cap.doReject(r, objVal(r.newError(errType, "not an AsyncGenerator")))
		return cap.promise
	}
	gs.queue = append(gs.queue, &asyncGenRequest{mode: mode, val: v, cap: cap})
	if gs.state != genExecuting && gs.state != genAwaitingReturn {
		r.asyncGenResumeNext(gs)
	}
	return cap.promise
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
				gs.state = genCompleted
			}
			if gs.state == genCompleted {
				if req.mode == resumeReturn {
					gs.state = genAwaitingReturn
					r.asyncGenAwaitReturn(gs, req)
					return
				}
				gs.queue = gs.queue[1:]
				req.cap.doReject(r, req.val)
				continue
			}
		} else if gs.state == genCompleted {
			gs.queue = gs.queue[1:]
			req.cap.doResolve(r, objVal(r.createIterResult(Undefined, true)))
			continue
		}
		// resume the generator body
		fr := gs.fr
		r.resumeFrame(fr, req.mode, req.val)
		gs.state = genExecuting
		r.runCoroutine(gs)
		return
	}
}

func (r *Runtime) asyncGenAwaitReturn(gs *genState, req *asyncGenRequest) {
	var p *Object
	if exc := r.tryCall(func() { p = r.promiseResolveIntrinsic(req.val) }); exc != nil {
		gs.state = genCompleted
		gs.queue = gs.queue[1:]
		req.cap.doReject(r, exc.val)
		r.asyncGenResumeNext(gs)
		return
	}
	r.performPromiseThenNative(p, func(v Value) Value {
		gs.state = genCompleted
		gs.queue = gs.queue[1:]
		req.cap.doResolve(r, objVal(r.createIterResult(v, true)))
		r.asyncGenResumeNext(gs)
		return Undefined
	}, func(e Value) Value {
		gs.state = genCompleted
		gs.queue = gs.queue[1:]
		req.cap.doReject(r, e)
		r.asyncGenResumeNext(gs)
		return Undefined
	})
}

// asyncGenYield handles a yield of an async generator (AsyncGeneratorYield).
func (r *Runtime) asyncGenYield(gs *genState, v Value) {
	gs.state = genSuspendedYield
	req := gs.queue[0]
	gs.queue = gs.queue[1:]
	req.cap.doResolve(r, objVal(r.createIterResult(v, false)))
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
	r.defineNext(gp, 1, func(r *Runtime, this, v Value) (Value, stepKind) {
		return r.generatorStep(r.thisGenerator(this, "next"), resumeNext, v)
	})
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
