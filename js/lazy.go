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
	numLazyGroups
)

// lazyFuncProto marks the not yet created prototype object of an ordinary
// function (Value.n of a kindLazy slot outside the global object).
const lazyFuncProto = 1000

// lazyHost marks a property of a LazyGroup (Value.p).
const lazyHost = 1001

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
	}
}

// registerLazy installs the placeholders of a group on the global object.
func (r *Runtime) registerLazy(g lazyGroup) {
	for _, name := range lazyGroupKeys[g] {
		r.addProp(r.global, r.atoms.internGo(name), Value{k: kindLazy, p: unsafe.Pointer(r.realm), n: float64(g)}, propHidden)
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
	if v.n == lazyFuncProto {
		var re *realm
		if c, ok := o.internal().(*closure); ok {
			re = c.realm
		}
		if re == nil {
			re = r.realm
		}
		p := &Object{shape: re.protoShape(), proto: re.objectProto, class: classObject, flags: objExtensible}
		p.slots = []Value{objVal(o)}
		o.slots[i] = objVal(p)
		return
	}
	if v.n == lazyHost {
		(*LazyGroup)(v.p).resolve()
		return
	}
	r.realizeLazy((*realm)(v.p), lazyGroup(v.n))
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
		if i := g.shape.find(key); i >= 0 && g.slots[i].k == kindLazy {
			g.slots[i] = v
		}
		return
	}
	r.setOwn(r.global, key, v, propHidden)
}

// resolveSlot returns o.slots[i], building a lazy group first if needed.
func (r *Runtime) resolveSlot(o *Object, key Atom, i int) (Value, int) {
	v := o.slots[i]
	for v.k == kindLazy {
		if v.n == lazyHost && (*LazyGroup)(v.p).state == lazyBuilding {
			if b := (*LazyGroup)(v.p).props[lazyProp{o, key}]; b.v.k != kindEmpty {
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
