package js

// Proxy exotic objects (§10.5), the Proxy constructor (§28.2) and the
// Reflect object (§28.1).

type proxyData struct {
	target  *Object
	handler *Object // nil when revoked
	// unchecked: a host object written as a proxy (Object.SetProxyUnchecked),
	// whose [[GetOwnProperty]] and [[DefineOwnProperty]] results are not
	// checked against its target
	unchecked bool
}

type proxyExotic struct{}

// proxyCheck returns the proxy's target and handler. It is a copy: a trap
// may revoke the proxy, and the invariant checks after it use the target
// read before (§10.5).
func (r *Runtime) proxyCheck(o *Object) proxyData {
	pd := o.internal().(*proxyData)
	if pd.handler == nil {
		panic(r.newTypeError("cannot perform operation on a revoked proxy"))
	}
	return *pd
}

// proxyTrap returns the trap method or Undefined.
func (r *Runtime) proxyTrap(pd proxyData, name string) Value {
	return r.getMethod(objVal(pd.handler), r.atoms.internGo(name))
}

// hiddenKey reports whether key is a hidden symbol (Realm.NewHiddenSymbol),
// which a proxy neither forwards to its handler nor to its target.
func (r *Runtime) hiddenKey(key Atom) bool {
	if key.isIndex() || key&atomLocalBit == 0 {
		return false
	}
	s := r.atoms.entry(key).sym
	return s != nil && s.hidden
}

// proxyDepth guards a proxy internal method: a proxy without a trap
// forwards to its target natively, so a deep or cyclic chain of proxies
// recurses in Go without growing the JavaScript stack; past the limit it
// throws RangeError as V8 does instead of overflowing Go's stack. Each
// call is paired with a deferred proxyLeave.
func (r *Runtime) proxyDepth() {
	r.nativeDepth++
	if len(r.frames) > r.maxDepth || r.nativeDepth > 10000 {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
}

func (r *Runtime) proxyLeave() { r.nativeDepth-- }

// §10.5.1 [[GetPrototypeOf]]
func (proxyExotic) getPrototypeOf(r *Runtime, o *Object) *Object {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "getPrototypeOf")
	if trap.k == KindUndefined {
		return r.getPrototypeOf(pd.target)
	}
	v := r.call(trap, objVal(pd.handler), objVal(pd.target))
	if v.k != KindObject && v.k != KindNull {
		panic(r.newTypeError("proxy: getPrototypeOf trap returned neither object nor null"))
	}
	p := v.Object()
	if r.isExtensible(pd.target) {
		return p
	}
	if r.getPrototypeOf(pd.target) != p {
		panic(r.newTypeError("proxy: inconsistent getPrototypeOf trap result"))
	}
	return p
}

// §10.5.2 [[SetPrototypeOf]]
func (proxyExotic) setPrototypeOf(r *Runtime, o *Object, p *Object) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "setPrototypeOf")
	if trap.k == KindUndefined {
		return r.setPrototypeOf(pd.target, p)
	}
	pv := Null
	if p != nil {
		pv = objVal(p)
	}
	if !toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target), pv)) {
		return false
	}
	if r.isExtensible(pd.target) {
		return true
	}
	if r.getPrototypeOf(pd.target) != p {
		panic(r.newTypeError("proxy: inconsistent setPrototypeOf trap result"))
	}
	return true
}

// §10.5.3 [[IsExtensible]]
func (proxyExotic) isExtensible(r *Runtime, o *Object) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "isExtensible")
	if trap.k == KindUndefined {
		return r.isExtensible(pd.target)
	}
	res := toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target)))
	if res != r.isExtensible(pd.target) {
		panic(r.newTypeError("proxy: inconsistent isExtensible trap result"))
	}
	return res
}

// §10.5.4 [[PreventExtensions]]
func (proxyExotic) preventExtensions(r *Runtime, o *Object) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "preventExtensions")
	if trap.k == KindUndefined {
		return r.preventExtensions(pd.target)
	}
	res := toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target)))
	if res && r.isExtensible(pd.target) {
		panic(r.newTypeError("proxy: inconsistent preventExtensions trap result"))
	}
	return res
}

// §10.5.5 [[GetOwnProperty]]
func (proxyExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return PropertyDescriptor{}, false
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "getOwnPropertyDescriptor")
	if trap.k == KindUndefined {
		return r.getOwnProperty(pd.target, key)
	}
	res := r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key))
	if res.k != KindObject && res.k != KindUndefined {
		panic(r.newTypeError("proxy: getOwnPropertyDescriptor trap returned neither object nor undefined"))
	}
	targetDesc, has := r.getOwnProperty(pd.target, key)
	if res.k == KindUndefined {
		if !has || pd.unchecked {
			return PropertyDescriptor{}, false
		}
		if !targetDesc.Configurable {
			panic(r.newTypeError("proxy: cannot report a non-configurable property as non-existent"))
		}
		if !r.isExtensible(pd.target) {
			panic(r.newTypeError("proxy: cannot report an existing property of a non-extensible object as non-existent"))
		}
		return PropertyDescriptor{}, false
	}
	d := r.toPropertyDescriptor(res)
	completePropertyDescriptor(&d)
	if pd.unchecked {
		return d, true
	}
	ext := r.isExtensible(pd.target)
	if !r.validateAndApplyPropertyDescriptor(nil, key, ext, &d, targetDesc, has) {
		panic(r.newTypeError("proxy: getOwnPropertyDescriptor trap returned an incompatible descriptor"))
	}
	if !d.Configurable {
		if !has || targetDesc.Configurable {
			panic(r.newTypeError("proxy: cannot report a non-configurable property that is configurable or missing on the target"))
		}
		if d.HasWritable && !d.Writable && targetDesc.Writable {
			panic(r.newTypeError("proxy: cannot report a non-writable property that is writable on the target"))
		}
	}
	return d, true
}

// completePropertyDescriptor implements §6.2.6.6.
func completePropertyDescriptor(d *PropertyDescriptor) {
	if d.isGeneric() || d.isData() {
		if !d.HasValue {
			d.HasValue = true
			d.Value = Undefined
		}
		if !d.HasWritable {
			d.HasWritable = true
		}
	} else {
		if !d.HasGet {
			d.HasGet = true
		}
		if !d.HasSet {
			d.HasSet = true
		}
	}
	d.HasEnumerable = true
	d.HasConfigurable = true
}

// §10.5.6 [[DefineOwnProperty]]
func (proxyExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return false
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "defineProperty")
	if trap.k == KindUndefined {
		return r.defineOwnProperty(pd.target, key, d)
	}
	descObj := r.fromPropertyDescriptor(*d)
	if !toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key), objVal(descObj))) {
		return false
	}
	if pd.unchecked {
		return true
	}
	targetDesc, has := r.getOwnProperty(pd.target, key)
	ext := r.isExtensible(pd.target)
	settingConfigFalse := d.HasConfigurable && !d.Configurable
	if !has {
		if !ext {
			panic(r.newTypeError("proxy: cannot add a property to a non-extensible object"))
		}
		if settingConfigFalse {
			panic(r.newTypeError("proxy: cannot define a non-configurable property that does not exist on the target"))
		}
	} else {
		if !r.validateAndApplyPropertyDescriptor(nil, key, ext, d, targetDesc, true) {
			panic(r.newTypeError("proxy: defineProperty trap result is incompatible with the target property"))
		}
		if settingConfigFalse && targetDesc.Configurable {
			panic(r.newTypeError("proxy: cannot define a non-configurable property that is configurable on the target"))
		}
		if targetDesc.isData() && !targetDesc.Configurable && targetDesc.Writable && d.HasWritable && !d.Writable {
			panic(r.newTypeError("proxy: cannot define a non-writable property that is writable on the target"))
		}
	}
	return true
}

// §10.5.7 [[HasProperty]]
func (proxyExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return false
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "has")
	if trap.k == KindUndefined {
		return r.hasProperty(pd.target, key)
	}
	res := toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key)))
	if !res {
		if td, has := r.getOwnProperty(pd.target, key); has {
			if !td.Configurable {
				panic(r.newTypeError("proxy: cannot report a non-configurable property as non-existent"))
			}
			if !r.isExtensible(pd.target) {
				panic(r.newTypeError("proxy: cannot report an existing property of a non-extensible object as non-existent"))
			}
		}
	}
	return res
}

// §10.5.8 [[Get]]
func (proxyExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return Undefined
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "get")
	if trap.k == KindUndefined {
		return r.get(pd.target, key, receiver)
	}
	v := r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key), receiver)
	if td, has := r.getOwnProperty(pd.target, key); has && !td.Configurable {
		if td.isData() && !td.Writable && !sameValue(v, td.Value) {
			panic(r.newTypeError("proxy: get trap result differs from non-writable, non-configurable property"))
		}
		if td.isAccessor() && td.Getter.k == KindUndefined && v.k != KindUndefined {
			panic(r.newTypeError("proxy: get trap must report undefined for a property without getter"))
		}
	}
	return v
}

// §10.5.9 [[Set]]
func (proxyExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return false
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "set")
	if trap.k == KindUndefined {
		return r.set(pd.target, key, v, receiver)
	}
	if !toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key), v, receiver)) {
		return false
	}
	if td, has := r.getOwnProperty(pd.target, key); has && !td.Configurable {
		if td.isData() && !td.Writable && !sameValue(v, td.Value) {
			panic(r.newTypeError("proxy: cannot change the value of a non-writable, non-configurable property"))
		}
		if td.isAccessor() && td.Setter.k == KindUndefined {
			panic(r.newTypeError("proxy: cannot set a property without setter"))
		}
	}
	return true
}

// §10.5.10 [[Delete]]
func (proxyExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	r.proxyDepth()
	defer r.proxyLeave()
	if r.hiddenKey(key) {
		return true
	}
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "deleteProperty")
	if trap.k == KindUndefined {
		return r.deleteProperty(pd.target, key)
	}
	if !toBoolean(r.call(trap, objVal(pd.handler), objVal(pd.target), r.atoms.toValue(key))) {
		return false
	}
	if td, has := r.getOwnProperty(pd.target, key); has {
		if !td.Configurable {
			panic(r.newTypeError("proxy: cannot delete a non-configurable property"))
		}
		if !r.isExtensible(pd.target) {
			panic(r.newTypeError("proxy: cannot delete a property of a non-extensible object"))
		}
	}
	return true
}

// §10.5.11 [[OwnPropertyKeys]]
func (proxyExotic) ownKeys(r *Runtime, o *Object) []Atom {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(o)
	trap := r.proxyTrap(pd, "ownKeys")
	if trap.k == KindUndefined {
		return r.ownPropertyKeys(pd.target)
	}
	res := r.call(trap, objVal(pd.handler), objVal(pd.target))
	if res.k != KindObject {
		panic(r.newTypeError("proxy: ownKeys trap result is not an object"))
	}
	ro := res.obj()
	n := r.lengthOf(ro)
	var keys []Atom
	seen := map[Atom]bool{}
	for i := int64(0); i < n; i++ {
		v := r.getIdx(ro, i)
		if v.k != KindString && v.k != KindSymbol {
			panic(r.newTypeError("proxy: ownKeys trap result contains a non-property key"))
		}
		k := r.toPropertyKey(v)
		if seen[k] {
			panic(r.newTypeError("proxy: ownKeys trap result contains duplicate entries"))
		}
		seen[k] = true
		keys = append(keys, k)
	}
	ext := r.isExtensible(pd.target)
	targetKeys := r.ownPropertyKeys(pd.target)
	var configurable, nonconfigurable []Atom
	for _, k := range targetKeys {
		d, has := r.getOwnProperty(pd.target, k)
		if has && !d.Configurable {
			nonconfigurable = append(nonconfigurable, k)
		} else {
			configurable = append(configurable, k)
		}
	}
	if ext && len(nonconfigurable) == 0 {
		return keys
	}
	unchecked := map[Atom]bool{}
	for _, k := range keys {
		unchecked[k] = true
	}
	for _, k := range nonconfigurable {
		if !unchecked[k] {
			panic(r.newTypeError("proxy: ownKeys trap result must include all non-configurable keys"))
		}
		delete(unchecked, k)
	}
	if ext {
		return keys
	}
	for _, k := range configurable {
		if !unchecked[k] {
			panic(r.newTypeError("proxy: ownKeys trap result must include all keys of a non-extensible target"))
		}
		delete(unchecked, k)
	}
	if len(unchecked) > 0 {
		panic(r.newTypeError("proxy: ownKeys trap result cannot add keys to a non-extensible target"))
	}
	return keys
}

// §10.5.12 [[Call]]
func (r *Runtime) proxyCall(f *Object, _ *proxyData, this Value, args []Value) Value {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(f)
	trap := r.proxyTrap(pd, "apply")
	if trap.k == KindUndefined {
		return r.call(objVal(pd.target), this, args...)
	}
	argArray := r.newArrayFrom(append([]Value(nil), args...))
	return r.call(trap, objVal(pd.handler), objVal(pd.target), this, objVal(argArray))
}

// §10.5.13 [[Construct]]
func (r *Runtime) proxyConstruct(f *Object, _ *proxyData, args []Value, newTarget *Object) Value {
	r.proxyDepth()
	defer r.proxyLeave()
	pd := r.proxyCheck(f)
	trap := r.proxyTrap(pd, "construct")
	if trap.k == KindUndefined {
		return r.construct(pd.target, args, newTarget)
	}
	argArray := r.newArrayFrom(append([]Value(nil), args...))
	res := r.call(trap, objVal(pd.handler), objVal(pd.target), objVal(argArray), objVal(newTarget))
	if res.k != KindObject {
		panic(r.newTypeError("proxy: construct trap must return an object"))
	}
	return res
}

// proxyCreate implements §10.5.14 ProxyCreate.
func (r *Runtime) proxyCreate(target, handler Value) *Object {
	if target.k != KindObject || handler.k != KindObject {
		panic(r.newTypeError("Cannot create proxy with a non-object as target or handler"))
	}
	t := target.obj()
	o := newExtObject(Object{shape: r.exoticRoot, class: classProxy, flags: objExtensible},
		objExt{exotic: proxyExotic{}, internal: &proxyData{target: t, handler: handler.obj()}})
	if t.flags&objCallable != 0 {
		o.flags |= objCallable
		if t.flags&objConstructor != 0 {
			o.flags |= objConstructor
		}
	}
	return o
}

func (r *Runtime) initProxy() {
	ctor := r.newNativeCtor("Proxy", 2, nil, func(r *Runtime, args []Value, nt *Object) Value {
		return objVal(r.proxyCreate(arg(args, 0), arg(args, 1)))
	}, nil)
	r.defineGlobalBuiltin(r.atoms.internGo("Proxy"), objVal(ctor))
	r.defineFunc(ctor, "revocable", 2, func(r *Runtime, this Value, args []Value) Value {
		p := r.proxyCreate(arg(args, 0), arg(args, 1))
		revoke := r.newNativeFunc("", 0, func(r *Runtime, this Value, args []Value) Value {
			pd := p.internal().(*proxyData)
			pd.handler = nil
			pd.target = nil
			return Undefined
		})
		res := r.NewObject()
		r.createDataPropertyOrThrow(res, r.atoms.internGo("proxy"), objVal(p))
		r.createDataPropertyOrThrow(res, r.atoms.internGo("revoke"), objVal(revoke))
		return objVal(res)
	})
}

func (r *Runtime) initReflect() {
	re := r.newObjectProto(r.objectProto, classObject)
	r.defineGlobalBuiltin(r.atoms.internGo("Reflect"), objVal(re))
	r.setOwn(re, symToStringTag, StringValue("Reflect"), propConfigurable)
	target := func(args []Value, fn string) *Object {
		t := arg(args, 0)
		if t.k != KindObject {
			panic(r.newTypeError("Reflect.%s called on non-object", fn))
		}
		return t.obj()
	}
	hideFrame(r.defineFunc(re, "apply", 3, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		if !f.isCallable() {
			panic(r.newTypeError("Function.prototype.apply was called on %s, which is %s and not a function", r.noSideEffectsToString(f), r.typeWithArticle(f)))
		}
		list := r.createListFromArrayLike(arg(args, 2))
		return r.call(f, arg(args, 1), list...)
	}), frameHidden)
	reflectConstruct := r.defineFunc(re, "construct", 2, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		if !f.isConstructor() {
			panic(r.newTypeError("%s is not a constructor", r.noSideEffectsToString(f)))
		}
		nt := f
		if len(args) > 2 {
			nt = args[2]
			if !nt.isConstructor() {
				panic(r.newTypeError("Reflect.construct: newTarget is not a constructor"))
			}
		}
		list := r.createListFromArrayLike(arg(args, 1))
		return r.construct(f.obj(), list, nt.obj())
	})
	hideFrame(reflectConstruct, frameHidden)
	r.defineFunc(re, "defineProperty", 3, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "defineProperty")
		k := r.toPropertyKey(arg(args, 1))
		d := r.toPropertyDescriptor(arg(args, 2))
		return Bool(r.defineOwnProperty(t, k, &d))
	})
	r.defineFunc(re, "deleteProperty", 2, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "deleteProperty")
		return Bool(r.deleteProperty(t, r.toPropertyKey(arg(args, 1))))
	})
	r.defineFunc(re, "get", 2, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "get")
		k := r.toPropertyKey(arg(args, 1))
		recv := objVal(t)
		if len(args) > 2 {
			recv = args[2]
		}
		return r.get(t, k, recv)
	})
	r.defineFunc(re, "getOwnPropertyDescriptor", 2, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "getOwnPropertyDescriptor")
		d, ok := r.getOwnProperty(t, r.toPropertyKey(arg(args, 1)))
		if !ok {
			return Undefined
		}
		return objVal(r.fromPropertyDescriptor(d))
	})
	r.defineFunc(re, "getPrototypeOf", 1, func(r *Runtime, this Value, args []Value) Value {
		p := r.getPrototypeOf(target(args, "getPrototypeOf"))
		if p == nil {
			return Null
		}
		return objVal(p)
	})
	r.defineFunc(re, "has", 2, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "has")
		return Bool(r.hasProperty(t, r.toPropertyKey(arg(args, 1))))
	})
	r.defineFunc(re, "isExtensible", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.isExtensible(target(args, "isExtensible")))
	})
	r.defineFunc(re, "ownKeys", 1, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "ownKeys")
		keys := r.ownPropertyKeys(t)
		vals := make([]Value, len(keys))
		for i, k := range keys {
			vals[i] = r.atoms.toValue(k)
		}
		return objVal(r.newArrayFrom(vals))
	})
	r.defineFunc(re, "preventExtensions", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.preventExtensions(target(args, "preventExtensions")))
	})
	r.defineFunc(re, "set", 3, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "set")
		k := r.toPropertyKey(arg(args, 1))
		recv := objVal(t)
		if len(args) > 3 {
			recv = args[3]
		}
		return Bool(r.set(t, k, arg(args, 2), recv))
	})
	r.defineFunc(re, "setPrototypeOf", 2, func(r *Runtime, this Value, args []Value) Value {
		t := target(args, "setPrototypeOf")
		p := arg(args, 1)
		if p.k != KindObject && p.k != KindNull {
			panic(r.newTypeError("Object prototype may only be an Object or null"))
		}
		return Bool(r.setPrototypeOf(t, p.Object()))
	})
}
