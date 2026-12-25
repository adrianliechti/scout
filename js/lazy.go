package js

import "unsafe"

// Lazily created builtins. Groups of global constructors / namespaces that
// are self-contained (no other builtin needs their intrinsics eagerly) are
// installed as placeholders on the global object and built on first use, per
// realm. A placeholder is a kindLazy slot value on the global object; it is
// never visible to scripts (every read path resolves it first).

type lazyGroup int

const (
	lazyMath lazyGroup = iota
	lazyCollections
	lazyReflectProxy
	lazyRegExp
	lazyDate
	lazyTyped
	lazyDisposable
	lazyIntl
	lazyTemporal
	numLazyGroups
)

const (
	// lazyFuncProto marks the not yet created prototype object of an ordinary
	// function (a kindLazy slot outside the global object).
	lazyFuncProto lazyGroup = 100 + iota
	// lazyHost marks a property of a LazyGroup (lazyRef.p).
	lazyHost
)

// lazyRef is what a kindLazy value refers to.
type lazyRef struct {
	g lazyGroup
	p unsafe.Pointer // the *realm of the group, or *LazyGroup
}

func lazyVal(g lazyGroup, p unsafe.Pointer) Value {
	return Value{n: uint64(kindLazy), p: unsafe.Pointer(&lazyRef{g, p})}
}

func (v Value) lazy() *lazyRef { return (*lazyRef)(v.p) }

// host returns the LazyGroup of a property that one makes, otherwise nil.
func (l *lazyRef) host() *LazyGroup {
	if l.g != lazyHost {
		return nil
	}
	return (*LazyGroup)(l.p)
}

var lazyGroupKeys = [numLazyGroups][]string{
	lazyMath:         {"Math"},
	lazyCollections:  {"Map", "Set", "WeakMap", "WeakSet", "WeakRef", "FinalizationRegistry"},
	lazyReflectProxy: {"Reflect", "Proxy"},
	lazyRegExp:       {"RegExp"},
	lazyDate:         {"Date"},
	lazyTyped: append([]string{"ArrayBuffer", "SharedArrayBuffer"},
		append(taNames[:], "DataView", "Atomics")...),
	lazyDisposable: {"DisposableStack", "AsyncDisposableStack"},
	lazyIntl:       {"Intl"},
	lazyTemporal:   {"Temporal"},
}

func (r *Runtime) initLazyGroup(g lazyGroup) {
	switch g {
	case lazyMath:
		r.initMath()
	case lazyCollections:
		r.initMapSet()
		r.initWeak()
	case lazyReflectProxy:
		r.initReflect()
		r.initProxy()
	case lazyRegExp:
		r.initRegExp()
	case lazyDate:
		r.initDate()
	case lazyTyped:
		r.initTypedArrays()
	case lazyDisposable:
		r.initDisposableStacks()
	case lazyIntl:
		r.initIntl()
	case lazyTemporal:
		r.initTemporal()
	}
}

// registerLazy installs the placeholders of a group on the global object.
func (r *Runtime) registerLazy(g lazyGroup) {
	for _, name := range lazyGroupKeys[g] {
		r.addProp(r.global, r.atoms.internGo(name), lazyVal(g, unsafe.Pointer(r.realm)), propHidden)
	}
}

// need builds a lazy group of the current realm if necessary.
func (r *Runtime) need(g lazyGroup) {
	if !r.lazyDone[g] {
		r.realizeLazy(r.realm, g)
	}
}

// Builtin returns the value that the engine gave the global variable name of
// a builtin that it makes on first use, whatever scripts did to the variable
// since. It is undefined for others.
func (re *Realm) Builtin(name string) Value {
	g, ok := lazyGroupOf[name]
	if !ok {
		return Undefined
	}
	re.rt.realizeLazy(re.in(), g)
	return re.builtins[re.rt.atoms.internGo(name)]
}

var lazyGroupOf = func() map[string]lazyGroup {
	m := map[string]lazyGroup{}
	for g, names := range lazyGroupKeys {
		for _, name := range names {
			m[name] = lazyGroup(g)
		}
	}
	return m
}()

// resolveLazy materializes the placeholder in o.slots[i].
func (r *Runtime) resolveLazy(o *Object, i int, v Value) {
	l := v.lazy()
	if l.g == lazyFuncProto {
		var re *realm
		if c := o.closure(); c != nil {
			re = c.realm
		}
		if re == nil {
			re = r.realm
		}
		p := &Object{shape: re.protoShape(), proto: re.objectProto, class: classObject, flags: objExtensible}
		p.slots = []Value{objVal(o)}
		o.own()
		o.slots[i] = objVal(p)
		return
	}
	if h := l.host(); h != nil {
		h.resolve()
		return
	}
	r.realizeLazy((*realm)(l.p), l.g)
}

func (r *Runtime) realizeLazy(re *realm, g lazyGroup) {
	if re.lazyDone[g] {
		return
	}
	re.lazyDone[g] = true
	prev := r.realm
	r.realm = re
	r.atoms.builtins++
	defer func() { r.realm = prev; r.atoms.builtins-- }()
	re.realizing++
	r.initLazyGroup(g)
	r.orderBuiltins(g) // v8order.go
	re.realizing--
}

// defineGlobalBuiltin defines a global constructor / namespace (writable,
// configurable, not enumerable). While a lazy group is being built it only
// fills placeholders that scripts have not replaced or deleted.
func (r *Runtime) defineGlobalBuiltin(key Atom, v Value) {
	if r.realizing > 0 {
		if r.builtins == nil {
			r.builtins = map[Atom]Value{}
		}
		r.builtins[key] = v
		g := r.global
		if i := g.shape.find(key); i >= 0 && g.slots[i].isLazy() {
			g.slots[i] = v
		}
		return
	}
	r.setOwn(r.global, key, v, propHidden)
}

// resolveSlot returns o.slots[i], building a lazy group first if needed.
func (r *Runtime) resolveSlot(o *Object, key Atom, i int) (Value, int) {
	v := o.slots[i]
	for v.isLazy() {
		if h := v.lazy().host(); h != nil && h.state == lazyBuilding {
			if b := h.props[lazyProp{o, key}]; !b.v.isEmpty() {
				return b.v, i
			}
			return Undefined, i // not defined yet
		}
		r.resolveLazy(o, i, v)
		if i = o.shape.find(key); i < 0 {
			return Undefined, -1
		}
		v = o.slots[i]
	}
	return v, i
}

// protoShape is the shape {constructor} of function prototype objects.
func (re *realm) protoShape() *Shape {
	if re.protoShape1 == nil {
		re.protoShape1 = re.rt.rootShape.withProp(atomConstructor, propHidden)
	}
	return re.protoShape1
}
