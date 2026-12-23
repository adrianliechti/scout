package js

// Explicit resource management (using declarations, DisposableStack,
// AsyncDisposableStack, SuppressedError).

type disposeResource struct {
	value  Value
	method Value
	async  bool
}

type disposeStack struct {
	res      []disposeResource
	disposed bool
}

// getDisposeMethod implements GetDisposeMethod.
func (r *Runtime) getDisposeMethod(v Value, async bool) (Value, bool) {
	if async {
		m := r.getMethod(v, symAsyncDispose)
		if m.k != KindUndefined {
			return m, true
		}
		m = r.getMethod(v, symDispose)
		if m.k == KindUndefined {
			return m, false
		}
		// wrap the sync method: its result is ignored, errors reject
		sm := m
		w := r.newNativeFunc("", 0, func(r *Runtime, this Value, args []Value) Value {
			cap := r.newNativeCapability()
			if exc := r.tryCall(func() { r.call(sm, this) }); exc != nil {
				cap.doReject(r, exc.val)
			} else {
				cap.doResolve(r, Undefined)
			}
			return cap.promise
		})
		return objVal(w), true
	}
	m := r.getMethod(v, symDispose)
	return m, m.k != KindUndefined
}

// addDisposableResource implements AddDisposableResource for using
// declarations.
func (r *Runtime) addDisposableResource(ds *disposeStack, v Value, async bool) {
	if v.IsNullish() {
		if async {
			ds.res = append(ds.res, disposeResource{value: Undefined, method: Undefined, async: true})
		}
		return
	}
	if v.k != KindObject {
		panic(r.newTypeError("using declaration value is not an object"))
	}
	m, ok := r.getDisposeMethod(v, async)
	if !ok {
		panic(r.newTypeError("object is not disposable"))
	}
	if !m.isCallable() {
		panic(r.newTypeError("dispose method is not a function"))
	}
	ds.res = append(ds.res, disposeResource{value: v, method: m, async: async})
}

func (r *Runtime) newSuppressedError(err, suppressed Value) Value {
	o := r.newObjectProto(r.errorProtos[errSuppressed], classError)
	r.addProp(o, atomError2, err, propHidden)
	r.addProp(o, atomSuppressed, suppressed, propHidden)
	r.addProp(o, atomMessage, StringValue(""), propHidden)
	r.captureStack(o, nil)
	return objVal(o)
}

// disposeResources implements DisposeResources (sync). When isThrow, the
// completion is a throw completion and the function always throws.
func (r *Runtime) disposeResources(ds *disposeStack, completion Value, isThrow bool) {
	errVal := completion
	hasErr := isThrow
	res := ds.res
	ds.res = nil
	ds.disposed = true
	for i := len(res) - 1; i >= 0; i-- {
		d := res[i]
		if d.method.k == KindUndefined {
			continue
		}
		if exc := r.tryCall(func() { r.call(d.method, d.value) }); exc != nil {
			if hasErr {
				errVal = r.newSuppressedError(exc.val, errVal)
			} else {
				errVal = exc.val
				hasErr = true
			}
		}
	}
	if hasErr {
		panic(r.exception(errVal))
	}
}

// disposeResourcesAsync implements DisposeResources for await using /
// AsyncDisposableStack: resources are disposed one after another, awaiting
// each result. Returns a promise (rejected with the final error).
func (r *Runtime) disposeResourcesAsync(ds *disposeStack, completion Value, isThrow bool) Value {
	cap := r.newNativeCapability()
	errVal := completion
	hasErr := isThrow
	res := ds.res
	ds.res = nil
	ds.disposed = true
	record := func(v Value) {
		if hasErr {
			errVal = r.newSuppressedError(v, errVal)
		} else {
			errVal = v
			hasErr = true
		}
	}
	var step func(i int)
	step = func(i int) {
		for ; i >= 0; i-- {
			d := res[i]
			var result Value
			if d.method.k != KindUndefined {
				if exc := r.tryCall(func() { result = r.call(d.method, d.value) }); exc != nil {
					record(exc.val)
					continue
				}
			}
			if !d.async {
				continue
			}
			var p *Object
			if exc := r.tryCall(func() { p = r.promiseResolveIntrinsic(result) }); exc != nil {
				record(exc.val)
				continue
			}
			next := i - 1
			r.performPromiseThenNative(p, func(Value) Value {
				step(next)
				return Undefined
			}, func(v Value) Value {
				record(v)
				step(next)
				return Undefined
			})
			return
		}
		if hasErr {
			cap.doReject(r, errVal)
		} else {
			cap.doResolve(r, Undefined)
		}
	}
	step(len(res) - 1)
	return cap.promise
}

// ---------------------------------------------------------------------------
// DisposableStack / AsyncDisposableStack

func (r *Runtime) thisDisposeStack(v Value, class classID, name string) *disposeStack {
	if v.k == KindObject && v.obj().class == class {
		return v.obj().internal().(*disposeStack)
	}
	panic(r.newTypeError("%s method called on incompatible receiver", name))
}

func (r *Runtime) initDisposableStacks() {
	for _, async := range []bool{false, true} {
		async := async
		name := "DisposableStack"
		class := classDisposableStack
		if async {
			name = "AsyncDisposableStack"
			class = classAsyncDisposableStack
		}
		proto := r.newObjectProto(r.objectProto, classObject)
		ctor := r.newNativeCtor(name, 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
			def := r.disposableStackProto
			if async {
				def = r.asyncDisposableStackProto
			}
			o := r.ordinaryCreateFromConstructor(nt, def, class)
			o.extend().internal = &disposeStack{}
			return objVal(o)
		}, proto)
		if async {
			r.asyncDisposableStackProto = proto
		} else {
			r.disposableStackProto = proto
		}
		r.defineGlobalBuiltin(r.atoms.internGo(name), objVal(ctor))
		r.setOwn(proto, symToStringTag, StringValue(name), propConfigurable)
		r.defineGetter(proto, atomDisposed, "disposed", func(r *Runtime, this Value, args []Value) Value {
			return Bool(r.thisDisposeStack(this, class, name).disposed)
		}, nil)
		r.defineFunc(proto, "use", 1, func(r *Runtime, this Value, args []Value) Value {
			ds := r.thisDisposeStack(this, class, name)
			if ds.disposed {
				panic(r.newErrorException(errReference, "%s already disposed", []any{name}))
			}
			v := arg(args, 0)
			if v.IsNullish() {
				return v
			}
			r.addDisposableResource(ds, v, async)
			return v
		})
		r.defineFunc(proto, "adopt", 2, func(r *Runtime, this Value, args []Value) Value {
			ds := r.thisDisposeStack(this, class, name)
			if ds.disposed {
				panic(r.newErrorException(errReference, "%s already disposed", []any{name}))
			}
			v, onDispose := arg(args, 0), arg(args, 1)
			if !onDispose.isCallable() {
				panic(r.newTypeError("onDispose is not a function"))
			}
			f := r.newNativeFunc("", 0, func(r *Runtime, _ Value, _ []Value) Value {
				return r.call(onDispose, Undefined, v)
			})
			ds.res = append(ds.res, disposeResource{value: Undefined, method: objVal(f), async: async})
			return v
		})
		r.defineFunc(proto, "defer", 1, func(r *Runtime, this Value, args []Value) Value {
			ds := r.thisDisposeStack(this, class, name)
			if ds.disposed {
				panic(r.newErrorException(errReference, "%s already disposed", []any{name}))
			}
			onDispose := arg(args, 0)
			if !onDispose.isCallable() {
				panic(r.newTypeError("onDispose is not a function"))
			}
			ds.res = append(ds.res, disposeResource{value: Undefined, method: onDispose, async: async})
			return Undefined
		})
		r.defineFunc(proto, "move", 0, func(r *Runtime, this Value, args []Value) Value {
			ds := r.thisDisposeStack(this, class, name)
			if ds.disposed {
				panic(r.newErrorException(errReference, "%s already disposed", []any{name}))
			}
			p := r.disposableStackProto
			if async {
				p = r.asyncDisposableStackProto
			}
			o := r.newObjectProto(p, class)
			o.extend().internal = &disposeStack{res: ds.res}
			ds.res = nil
			ds.disposed = true
			return objVal(o)
		})
		if async {
			f := r.defineFunc(proto, "disposeAsync", 0, func(r *Runtime, this Value, args []Value) Value {
				if this.k != KindObject || this.obj().class != class {
					cap := r.newNativeCapability()
					cap.doReject(r, objVal(r.newError(errType, "not an AsyncDisposableStack")))
					return cap.promise
				}
				ds := this.obj().internal().(*disposeStack)
				if ds.disposed {
					cap := r.newNativeCapability()
					cap.doResolve(r, Undefined)
					return cap.promise
				}
				return r.disposeResourcesAsync(ds, Undefined, false)
			})
			r.setOwn(proto, symAsyncDispose, objVal(f), propHidden)
		} else {
			f := r.defineFunc(proto, "dispose", 0, func(r *Runtime, this Value, args []Value) Value {
				ds := r.thisDisposeStack(this, class, name)
				if ds.disposed {
					return Undefined
				}
				r.disposeResources(ds, Undefined, false)
				return Undefined
			})
			r.setOwn(proto, symDispose, objVal(f), propHidden)
		}
	}
}
