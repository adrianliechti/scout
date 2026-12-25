package js

import (
	"errors"
	"math"
)

// Func is the signature of native (host) functions. Return a non-nil error to
// throw (see TypeError, DOMException, Throw).
type Func func(c *Call) (Value, error)

// FastFunc does what a host function does in the usual case, for a call to
// cost little: there is no Call, no frame in stack traces and no error. It
// reports whether it did, and the function returns undefined then. If not,
// which it has to find out before it changes anything, the function itself is
// called. It must not call into script, allocate objects of the runtime,
// panic or keep args. (V8's fast API calls are the model.)
type FastFunc func(this Value, args []Value) bool

// SetFast has calls of o, a host function, try f first.
func (o *Object) SetFast(f FastFunc) {
	if nf, ok := o.internal().(*nativeFunc); ok && nf.host != nil {
		nf.fast = f
	}
}

// callFast tries the FastFunc of nf.
func (r *Runtime) callFast(nf *nativeFunc, this Value, args []Value) bool {
	return nf.fast != nil && len(r.frames) < r.maxDepth && nf.fast(this, args)
}

// Call describes one invocation of a native function. It is only valid
// during the call: do not retain it or the slice returned by Args.
type Call struct {
	r         *Runtime
	this      Value
	args      []Value
	newTarget *Object
	fn        *Object
	depth     int // len(r.frames) during the call (its own frame is on top)
}

// Runtime returns the runtime executing the call.
func (c *Call) Runtime() *Runtime { return c.r }

// Realm returns the current realm (the realm of the called function).
func (c *Call) Realm() *Realm { return (*Realm)(c.r.realm) }

// This returns the this value ([[Call]]); undefined for [[Construct]].
func (c *Call) This() Value { return c.this }

// SetThis replaces the receiver seen by later This and ThisObject calls (for
// example a wrapper unwrapping a WindowProxy before the brand check). It
// does not change anything on the JavaScript side.
func (c *Call) SetThis(v Value) { c.this = v }

// CallerRealm returns the realm of the nearest script (non-native) frame
// below this call: the realm of the code that called the native, directly
// or through other natives (a proxy trap, an accessor, Reflect.apply...).
// Realm and CurrentRealm return the native's own realm instead. It is nil
// when no script is on the stack (called from Go, or from a job).
func (c *Call) CallerRealm() *Realm {
	return c.r.scriptRealmBelow(min(c.depth, len(c.r.frames)) - 1)
}

// ScriptRealm returns the realm of the innermost script (non-native) frame
// on the stack, or nil when no script is running. It is the CallerRealm walk
// for Go code without a *Call at hand (the HTML incumbent realm).
func (r *Runtime) ScriptRealm() *Realm {
	return r.scriptRealmBelow(len(r.frames))
}

// ScriptReferrer returns the base for import() of the innermost script
// frame. A host compiling a string timer can carry that base into it.
func (r *Runtime) ScriptReferrer() string {
	for i := len(r.frames) - 1; i >= 0; i-- {
		if fc := r.frames[i].code; fc != nil && fc.source != nil && !fc.source.builtin {
			return fc.source.importReferrer()
		}
	}
	return ""
}

// scriptRealmBelow returns the realm of the nearest script frame below
// index top of the frame stack.
func (r *Runtime) scriptRealmBelow(top int) *Realm {
	fs := r.frames
	for i := top - 1; i >= 0; i-- {
		fr := fs[i]
		if fr.code == nil {
			continue // native frame
		}
		if fr.clo != nil && fr.clo.realm != nil {
			return (*Realm)(fr.clo.realm)
		}
		if re := realmOf(fr.fnObj); re != nil {
			return (*Realm)(re)
		}
	}
	return nil
}

// Callee returns the function object being called.
func (c *Call) Callee() *Object { return c.fn }

// NewTarget returns new.target: nil for an ordinary call.
func (c *Call) NewTarget() *Object { return c.newTarget }

// IsConstruct reports whether the function was invoked with new.
func (c *Call) IsConstruct() bool { return c.newTarget != nil }

// Len returns the number of arguments passed.
func (c *Call) Len() int { return len(c.args) }

// Args returns the arguments (valid during the call only).
func (c *Call) Args() []Value { return c.args }

// Arg returns argument i, or undefined when absent.
func (c *Call) Arg(i int) Value {
	if i < len(c.args) {
		return c.args[i]
	}
	return Undefined
}

// Has reports whether argument i was passed and is not undefined (WebIDL
// optional argument presence).
func (c *Call) Has(i int) bool { return i < len(c.args) && !c.args[i].IsUndefined() }

// String converts argument i with ToString (WebIDL DOMString; lone
// surrogates become U+FFFD). Throws for symbols.
func (c *Call) String(i int) string {
	v := c.Arg(i)
	if v.IsString() {
		return v.str().String()
	}
	return c.r.toString(v).String()
}

// OptString returns def when argument i is absent or undefined, otherwise
// ToString(argument i).
func (c *Call) OptString(i int, def string) string {
	if !c.Has(i) {
		return def
	}
	return c.String(i)
}

// Float converts argument i with ToNumber.
func (c *Call) Float(i int) float64 {
	v := c.Arg(i)
	if v.IsNumber() {
		return v.num()
	}
	return c.r.toNumber(v)
}

// Int converts argument i with ToIntegerOrInfinity, clamped to the int
// range (NaN becomes 0).
func (c *Call) Int(i int) int {
	v := c.Arg(i)
	var f float64
	if v.IsNumber() {
		f = v.num()
		if f != f {
			return 0
		}
		f = math.Trunc(f)
	} else {
		f = c.r.toIntegerOrInfinity(v)
	}
	if f >= math.MaxInt64 {
		return math.MaxInt
	}
	if f <= math.MinInt64 {
		return math.MinInt
	}
	return int(f)
}

// Int32 converts argument i with ToInt32 (WebIDL long).
func (c *Call) Int32(i int) int32 {
	v := c.Arg(i)
	if v.IsNumber() {
		if n := int32(v.num()); float64(n) == v.num() {
			return n
		}
	}
	return c.r.toInt32(v)
}

// Uint32 converts argument i with ToUint32 (WebIDL unsigned long).
func (c *Call) Uint32(i int) uint32 {
	v := c.Arg(i)
	if v.IsNumber() {
		if n := uint32(v.num()); float64(n) == v.num() {
			return n
		}
	}
	return c.r.toUint32(v)
}

// Bool converts argument i with ToBoolean.
func (c *Call) Bool(i int) bool { return toBoolean(c.Arg(i)) }

// Object returns argument i if it is an object, else nil.
func (c *Call) Object(i int) *Object { return c.Arg(i).Object() }

// Func returns argument i if it is callable, else nil.
func (c *Call) Func(i int) *Object {
	v := c.Arg(i)
	if v.isCallable() {
		return v.obj()
	}
	return nil
}

// ThisObject returns the this value if it is an object, else nil.
func (c *Call) ThisObject() *Object { return c.this.Object() }

// NewInstance creates the object for a [[Construct]] call of a host class
// constructor: its prototype comes from new.target (so JavaScript
// subclasses work) and its host slot is set to host.
func (c *Call) NewInstance(host any) *Object {
	nf, _ := c.fn.internal().(*nativeFunc)
	if nf == nil || nf.hcls == nil {
		panic(c.r.newTypeError("NewInstance called outside a host class constructor"))
	}
	cls := nf.hcls
	cr := c.r.classRealm(cls)
	proto := c.r.getPrototypeFromConstructor(c.newTarget, cr.proto)
	return c.r.newHostObject(cls, proto, host)
}

// This returns the host slot of the this value when it is an instance of cls
// (or a subclass) whose slot holds a T. Otherwise it returns a TypeError
// ("Illegal invocation").
func This[T any](c *Call, cls *Class) (T, error) {
	if c.this.IsObject() {
		o := c.this.obj()
		if o.hclass() != nil && !o.hclass().is(cls) {
			o = forwarded(o)
		}
		if o.hclass() != nil && o.hclass().is(cls) {
			if t, ok := o.internal().(T); ok {
				return t, nil
			}
		}
	}
	var zero T
	return zero, TypeError("Illegal invocation")
}

// HostOf returns the host slot of v when v is an instance of cls (or a
// subclass; cls may be nil to accept any host class) holding a T.
func HostOf[T any](v Value, cls *Class) (T, bool) {
	if v.IsObject() {
		o := v.obj()
		if o.hclass() != nil && cls != nil && !o.hclass().is(cls) {
			o = forwarded(o)
		}
		if o.hclass() != nil && (cls == nil || o.hclass().is(cls)) {
			t, ok := o.internal().(T)
			return t, ok
		}
	}
	var zero T
	return zero, false
}

// forwarded returns the target of a forwarding host object (WindowProxy),
// or o itself.
func forwarded(o *Object) *Object {
	if x := o.hclass().exotic; x != nil && x.x.Forward != nil {
		if t := x.x.Forward(o); t != nil {
			return t
		}
	}
	return o
}

// callHost invokes a host function.
func (r *Runtime) callHost(f *Object, nf *nativeFunc, fn Func, this Value, args []Value, newTarget *Object) Value {
	r.pushNativeFrame(f, this, newTarget)
	n := len(r.frames)
	blk := n >> 5
	for blk >= len(r.callPool) {
		r.callPool = append(r.callPool, make([]Call, 32))
	}
	c := &r.callPool[blk][n&31]
	c.r = r
	c.this = this
	c.args = args
	c.newTarget = newTarget
	c.fn = f
	c.depth = n
	v, err := fn(c)
	c.args = nil
	c.this = Undefined
	if err != nil {
		r.throwGoError(err)
	}
	r.popFrame()
	if newTarget != nil && !v.IsObject() {
		panic(r.newTypeError("%s constructor did not return an object", nf.name))
	}
	return v
}

// ---------------------------------------------------------------------------
// host classes

// PropFlags are property attributes.
type PropFlags = propFlags

// Property attribute flags.
const (
	Writable     PropFlags = propWritable
	Enumerable   PropFlags = propEnumerable
	Configurable PropFlags = propConfigurable
	// WebIDL defaults: operations are writable, enumerable and configurable.
	FlagsDefault PropFlags = propDefault
)

// Method is a native method of a host class.
type Method struct {
	Name   string
	Symbol Atom // when non-zero, the key is this symbol atom (Name is used for the function name)
	Length int
	Fn     Func
	// Flags defaults to writable|enumerable|configurable (WebIDL).
	Flags PropFlags
}

// Accessor is a native accessor property (WebIDL attribute).
type Accessor struct {
	Name   string
	Symbol Atom
	Get    Func
	Set    Func // nil: read-only
	// Flags defaults to enumerable|configurable (WebIDL).
	Flags PropFlags

	getName, setName string // "get Name" / "set Name", set by NewClass
}

// Constant is a constant defined on both the constructor and the prototype
// (WebIDL: not writable, enumerable, not configurable).
type Constant struct {
	Name  string
	Value Value
}

// NotHandled may be returned by Exotic.SetItem and Exotic.SetNamed to
// decline a write so that the ordinary [[Set]] / [[DefineOwnProperty]]
// algorithm handles it (goja DynamicObject-style objects such as
// CSSStyleDeclaration).
var NotHandled = errors.New("js: not handled")

// Exotic customizes property access on instances of a host class (WebIDL
// legacy platform objects). All hooks are optional.
type Exotic struct {
	// Indexed properties: keys that are array indices below Len.
	Len  func(o *Object) int
	Item func(o *Object, i int) Value
	// SetItem handles writes to array-index keys (nil: indexed properties
	// are read-only). It may return NotHandled to decline the write.
	SetItem func(o *Object, i int, v Value) error

	// Named properties (string keys). Named returns ok=false when the
	// name is not supported.
	Named func(o *Object, name string) (Value, bool)
	// SetNamed handles writes to string keys (nil: read-only). It may
	// return NotHandled for names it does not support; the ordinary
	// algorithm then applies (a setter on the prototype runs, or an
	// ordinary own data property is created or updated).
	SetNamed    func(o *Object, name string, v Value) error
	DeleteNamed func(o *Object, name string) bool // nil: not deletable
	Names       func(o *Object) []string
	// OverrideBuiltins makes named properties shadow the prototype chain
	// ([LegacyOverrideBuiltIns]); otherwise they are only visible when the
	// name is not found on the object or its prototypes.
	OverrideBuiltins bool
	// NamedEnumerable marks named properties enumerable.
	NamedEnumerable bool

	// Forward, when set, forwards every internal method to the returned
	// object (WindowProxy). Indexed/named hooks are then ignored.
	Forward func(o *Object) *Object
}

// ClassSpec declares a host class.
type ClassSpec struct {
	Name   string
	Parent *Class
	// Length is the constructor's "length".
	Length int
	// Construct implements new X(...). Use c.NewInstance(host) to create
	// the object. Nil: the constructor throws "Failed to construct 'Name':
	// Illegal constructor".
	Construct Func
	// Call implements X(...) without new. Nil: TypeError.
	Call Func
	// CallInstance makes instances callable (a WebIDL legacy caller, such
	// as document.all(0)): c.This() is the receiver of the call and
	// c.Callee() the instance. Inherited by subclasses.
	CallInstance Func
	// HTMLDDA gives instances the [[IsHTMLDDA]] slot (Annex B.3.6, for
	// document.all): typeof is "undefined", ToBoolean is false and == null
	// / == undefined are true, while properties and CallInstance still
	// work. Inherited by subclasses.
	HTMLDDA bool

	Methods         []Method
	Accessors       []Accessor
	Constants       []Constant
	StaticMethods   []Method
	StaticAccessors []Accessor
	// Exotic hooks for instances (nil: ordinary objects).
	Exotic *Exotic
	// NoToStringTag suppresses the @@toStringTag property on the prototype.
	NoToStringTag bool
	// Init runs after the constructor and prototype have been created in a
	// realm (for anything the declarative fields do not cover).
	Init func(re *Realm, ctor, proto *Object)
}

// Class is a compiled host class. It is realm independent: each realm
// creates its constructor and prototype on first use.
type Class struct {
	spec      ClassSpec
	depth     int
	ancestors []*Class // ancestors[d] is the ancestor at depth d (self last)
	exotic    *hostExotic
	instCall  Func     // CallInstance, own or inherited
	instFlags objFlags // objCallable / objIsHTMLDDA for instances
}

// NewClass compiles a class specification. Classes are typically created
// once per process (in an init function) and shared by all runtimes.
func NewClass(spec ClassSpec) *Class {
	spec.Accessors = prepareAccessors(spec.Accessors)
	spec.StaticAccessors = prepareAccessors(spec.StaticAccessors)
	c := &Class{spec: spec}
	if spec.Parent != nil {
		c.depth = spec.Parent.depth + 1
		c.ancestors = append(append([]*Class(nil), spec.Parent.ancestors...), c)
		c.instCall, c.instFlags = spec.Parent.instCall, spec.Parent.instFlags
	} else {
		c.ancestors = []*Class{c}
	}
	if spec.CallInstance != nil {
		c.instCall = spec.CallInstance
		c.instFlags |= objCallable
	}
	if spec.HTMLDDA {
		c.instFlags |= objIsHTMLDDA
	}
	if spec.Exotic != nil {
		c.exotic = &hostExotic{x: spec.Exotic}
	} else if p := spec.Parent; p != nil && p.exotic != nil {
		c.exotic = p.exotic
	}
	return c
}

// Name returns the class name.
func (c *Class) Name() string { return c.spec.Name }

// Parent returns the parent class or nil.
func (c *Class) Parent() *Class { return c.spec.Parent }

// Is reports whether c is cls or a subclass of cls.
func (c *Class) Is(cls *Class) bool { return c.is(cls) }

func (c *Class) is(cls *Class) bool {
	return c == cls || (cls.depth < c.depth && c.ancestors[cls.depth] == cls)
}

// classRealm is the realm-specific materialization of a host class.
type classRealm struct {
	ctor, proto *Object
}

// classRealm returns (creating on first use) the constructor and prototype
// of cls in the current realm.
func (r *Runtime) classRealm(cls *Class) *classRealm {
	if cr := r.classes[cls]; cr != nil {
		return cr
	}
	if r.classes == nil {
		r.classes = map[*Class]*classRealm{}
	}
	spec := &cls.spec
	protoParent, ctorParent := r.objectProto, r.functionProto
	if spec.Parent != nil {
		pr := r.classRealm(spec.Parent)
		protoParent, ctorParent = pr.proto, pr.ctor
	}
	proto := r.newObjectProto(protoParent, classObject)
	ctor := newExtObject(Object{shape: r.rootShape, proto: ctorParent, class: classFunction,
		flags: objExtensible | objCallable | objConstructor},
		objExt{internal: &nativeFunc{name: spec.Name, realm: r.realm, host: spec.Call, nativeRare: &nativeRare{hctor: spec.Construct, hcls: cls}}})
	if spec.Call == nil {
		name := spec.Name
		ctor.internal().(*nativeFunc).fn = func(r *Runtime, this Value, args []Value) Value {
			panic(r.newTypeError("Failed to construct '%s': Please use the 'new' operator, this DOM object constructor cannot be called as a function.", name))
		}
	}
	if spec.Construct == nil {
		msg := "Failed to construct '" + spec.Name + "': Illegal constructor"
		ctor.native().rare().hctor = func(*Call) (Value, error) { return Undefined, TypeError(msg) }
	}
	cr := &classRealm{ctor: ctor, proto: proto}
	r.classes[cls] = cr
	r.addProp(ctor, atomLength, Int(int64(spec.Length)), propConfigurable)
	r.addProp(ctor, atomName, StringValue(spec.Name), propConfigurable)
	r.addProp(ctor, atomPrototype, objVal(proto), 0)
	r.addProp(proto, atomConstructor, objVal(ctor), propHidden)
	for i := range spec.Constants {
		k := &spec.Constants[i]
		a := r.atoms.internGo(k.Name)
		r.setOwn(ctor, a, k.Value, propEnumerable)
		r.setOwn(proto, a, k.Value, propEnumerable)
	}
	r.defineHostMembers(proto, spec.Methods, spec.Accessors)
	r.defineHostMembers(ctor, spec.StaticMethods, spec.StaticAccessors)
	if !spec.NoToStringTag {
		r.setOwn(proto, symToStringTag, StringValue(spec.Name), propConfigurable)
	}
	if spec.Init != nil {
		spec.Init((*Realm)(r.realm), ctor, proto)
	}
	return cr
}

func (r *Runtime) defineHostMembers(o *Object, methods []Method, accessors []Accessor) {
	for i := range methods {
		m := &methods[i]
		key := m.Symbol
		name := m.Name
		if key == 0 {
			key = r.atoms.internShared(name)
		} else if name == "" {
			name = r.symbolFunctionName(key)
		}
		flags := m.Flags
		if flags == 0 {
			flags = propDefault
		}
		r.setOwn(o, key, objVal(r.newHostFunc(name, m.Length, m.Fn)), flags)
	}
	for i := range accessors {
		a := &accessors[i]
		key := a.Symbol
		name := a.Name
		if key == 0 {
			key = r.atoms.internShared(name)
		} else if name == "" {
			name = r.symbolFunctionName(key)
		}
		var g, s *Object
		if a.Get != nil {
			g = r.newHostFunc(accessorName(&a.getName, "get ", name, a.Symbol), 0, a.Get)
		}
		if a.Set != nil {
			s = r.newHostFunc(accessorName(&a.setName, "set ", name, a.Symbol), 1, a.Set)
		}
		flags := a.Flags
		if flags == 0 {
			flags = propEnumerable | propConfigurable
		}
		r.setOwnAccessor(o, key, g, s, flags&^propWritable)
	}
}

func (r *Runtime) symbolFunctionName(key Atom) string {
	if r.atoms.isSymbol(key) {
		if s := r.atoms.symbol(key); s != nil && s.desc != nil {
			return "[" + s.desc.String() + "]"
		}
		return ""
	}
	return r.atoms.goString(key)
}

// newHostFunc creates a function object for a host function.
func (r *Runtime) newHostFunc(name string, length int, fn Func) *Object {
	no := &nativeSlots{}
	no.fn = nativeFunc{name: name, realm: r.realm, host: fn, nativeRare: &noRare}
	no.slotBuf[0] = Int(int64(length))
	no.slotBuf[1] = strVal(sharedName(name))
	o := &no.Object
	*o = Object{shape: r.fnShape(), slots: no.slotBuf[:2:2], proto: r.functionProto, class: classFunction,
		flags: objExtensible | objCallable | objNative}
	return o
}

// prepareAccessors copies accessor specs, precomputing the getter and
// setter function names of string-keyed accessors.
func prepareAccessors(as []Accessor) []Accessor {
	if len(as) == 0 {
		return nil
	}
	out := append([]Accessor(nil), as...)
	for i := range out {
		if a := &out[i]; a.Symbol == 0 {
			a.getName, a.setName = "get "+a.Name, "set "+a.Name
		}
	}
	return out
}

// accessorName returns "get name" / "set name".
func accessorName(cached *string, prefix, name string, sym Atom) string {
	if sym == 0 && *cached != "" {
		return *cached
	}
	return prefix + name
}

// newHostObject creates an instance of a host class.
func (r *Runtime) newHostObject(cls *Class, proto *Object, host any) *Object {
	o, x := Object{shape: r.exoticRoot, proto: proto, class: classHost, flags: objExtensible | cls.instFlags}, objExt{internal: host, hclass: cls}
	if cls.exotic != nil {
		x.exotic = cls.exotic
	} else {
		o.shape = r.childRoot(proto)
	}
	return newExtObject(o, x)
}

// ---------------------------------------------------------------------------
// exotic host objects

type hostExotic struct {
	baseExotic
	x *Exotic
}

func (h *hostExotic) index(o *Object, key Atom) (int, bool) {
	if h.x.Len == nil || !key.isIndex() {
		return 0, false
	}
	i := int(key.index())
	return i, i < h.x.Len(o)
}

func (h *hostExotic) namedName(r *Runtime, key Atom) (string, bool) {
	if h.x.Named == nil || r.atoms.isSymbol(key) || (h.x.Len != nil && key.isIndex()) {
		return "", false
	}
	return r.atoms.goString(key), true
}

// namedVisible implements the WebIDL named property visibility algorithm.
func (h *hostExotic) namedVisible(r *Runtime, o *Object, key Atom) (Value, bool) {
	name, ok := h.namedName(r, key)
	if !ok {
		return Undefined, false
	}
	v, ok := h.x.Named(o, name)
	if !ok {
		return Undefined, false
	}
	if o.shape.find(key) >= 0 {
		return Undefined, false
	}
	if !h.x.OverrideBuiltins {
		for p := o.proto; p != nil; p = p.proto {
			if r.hasProperty(p, key) {
				return Undefined, false
			}
			break // hasProperty walks the rest of the chain
		}
	}
	return v, true
}

// namedVisibleKey is the prototype-chain part of the named property
// visibility algorithm for a supported name.
func (h *hostExotic) namedVisibleKey(r *Runtime, o *Object, key Atom) bool {
	if h.x.OverrideBuiltins || o.proto == nil {
		return true
	}
	return !r.hasProperty(o.proto, key)
}

func (h *hostExotic) fwd(o *Object) *Object {
	if h.x.Forward == nil {
		return nil
	}
	return h.x.Forward(o)
}

func (h *hostExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	if t := h.fwd(o); t != nil {
		return r.getOwnProperty(t, key)
	}
	if i, ok := h.index(o, key); ok {
		return dataDesc(h.x.Item(o, i), propEnumerable|propConfigurable|boolFlag(h.x.SetItem != nil, propWritable)), true
	} else if h.x.Len != nil && key.isIndex() {
		return r.ordinaryGetOwnProperty(o, key)
	}
	if v, ok := h.namedVisible(r, o, key); ok {
		return dataDesc(v, propConfigurable|boolFlag(h.x.NamedEnumerable, propEnumerable)|boolFlag(h.x.SetNamed != nil, propWritable)), true
	}
	return r.ordinaryGetOwnProperty(o, key)
}

func (h *hostExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	if t := h.fwd(o); t != nil {
		return r.defineOwnProperty(t, key, d)
	}
	if h.x.Len != nil && key.isIndex() {
		i := int(key.index())
		if h.x.SetItem == nil || d.isAccessor() {
			return false
		}
		if !d.HasValue {
			return true
		}
		if err := h.x.SetItem(o, i, d.Value); err == nil {
			return true
		} else if !errors.Is(err, NotHandled) {
			r.throwGoError(err)
		}
		return r.ordinaryDefineOwnProperty(o, key, d)
	}
	if h.x.Named != nil && (h.x.OverrideBuiltins || o.shape.find(key) < 0) {
		if name, ok := h.namedName(r, key); ok {
			_, exists := h.x.Named(o, name)
			if h.x.SetNamed != nil {
				if d.isAccessor() {
					return false
				}
				if !d.HasValue {
					return true
				}
				if err := h.x.SetNamed(o, name, d.Value); err == nil {
					return true
				} else if !errors.Is(err, NotHandled) {
					r.throwGoError(err)
				}
				return r.ordinaryDefineOwnProperty(o, key, d)
			}
			if exists {
				return false
			}
		}
	}
	return r.ordinaryDefineOwnProperty(o, key, d)
}

func (h *hostExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	if t := h.fwd(o); t != nil {
		return r.hasProperty(t, key)
	}
	if _, ok := h.index(o, key); ok {
		return true
	} else if h.x.Len != nil && key.isIndex() {
		return r.ordinaryHasProperty(o, key)
	}
	if name, ok := h.namedName(r, key); ok {
		if _, ok := h.x.Named(o, name); ok {
			return true
		}
	}
	return r.ordinaryHasProperty(o, key)
}

func (h *hostExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	if t := h.fwd(o); t != nil {
		return r.get(t, key, receiver)
	}
	if i, ok := h.index(o, key); ok {
		return h.x.Item(o, i)
	} else if h.x.Len != nil && key.isIndex() {
		return r.ordinaryGet(o, key, receiver)
	}
	if v, ok := h.namedVisible(r, o, key); ok {
		return v
	}
	return r.ordinaryGet(o, key, receiver)
}

func (h *hostExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	if t := h.fwd(o); t != nil {
		if receiver.IsObject() && receiver.obj() == o {
			receiver = objVal(t)
		}
		return r.set(t, key, v, receiver)
	}
	if receiver.IsObject() && receiver.obj() == o {
		if h.x.Len != nil && key.isIndex() {
			if h.x.SetItem == nil {
				return false
			}
			if err := h.x.SetItem(o, int(key.index()), v); err == nil {
				return true
			} else if !errors.Is(err, NotHandled) {
				r.throwGoError(err)
			}
			return r.ordinarySet(o, key, v, receiver)
		}
		if h.x.SetNamed != nil {
			if name, ok := h.namedName(r, key); ok {
				if err := h.x.SetNamed(o, name, v); err == nil {
					return true
				} else if !errors.Is(err, NotHandled) {
					r.throwGoError(err)
				}
			}
		}
	}
	return r.ordinarySet(o, key, v, receiver)
}

func (h *hostExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	if t := h.fwd(o); t != nil {
		return r.deleteProperty(t, key)
	}
	if i, ok := h.index(o, key); ok {
		_ = i
		return false
	} else if h.x.Len != nil && key.isIndex() {
		return true
	}
	if name, ok := h.namedName(r, key); ok && o.shape.find(key) < 0 {
		if _, exists := h.x.Named(o, name); exists {
			if h.x.DeleteNamed == nil {
				return false
			}
			return h.x.DeleteNamed(o, name)
		}
	}
	return r.ordinaryDelete(o, key)
}

func (h *hostExotic) ownKeys(r *Runtime, o *Object) []Atom {
	if t := h.fwd(o); t != nil {
		return r.ownPropertyKeys(t)
	}
	var keys []Atom
	if h.x.Len != nil {
		n := h.x.Len(o)
		for i := 0; i < n; i++ {
			keys = append(keys, indexAtom(uint32(i)))
		}
	}
	ord := r.ordinaryOwnPropertyKeys(o)
	if h.x.Names != nil {
		// WebIDL legacy platform object [[OwnPropertyKeys]]: indices,
		// visible supported names (in their order), own string keys,
		// own symbols
		for _, n := range h.x.Names(o) {
			a := r.atoms.internGo(n)
			if h.x.Len != nil && a.isIndex() {
				continue // indexed properties take precedence
			}
			if o.shape.find(a) >= 0 || !h.namedVisibleKey(r, o, a) {
				continue
			}
			keys = append(keys, a)
		}
		var syms []Atom
		for _, k := range ord {
			if r.atoms.isSymbol(k) {
				syms = append(syms, k)
			} else {
				keys = append(keys, k)
			}
		}
		return append(keys, syms...)
	}
	return append(keys, ord...)
}

func (h *hostExotic) getPrototypeOf(r *Runtime, o *Object) *Object {
	if t := h.fwd(o); t != nil {
		return r.getPrototypeOf(t)
	}
	return o.proto
}

func (h *hostExotic) setPrototypeOf(r *Runtime, o *Object, p *Object) bool {
	if t := h.fwd(o); t != nil {
		return r.setPrototypeOf(t, p)
	}
	return r.ordinarySetPrototypeOf(o, p)
}

func (h *hostExotic) isExtensible(r *Runtime, o *Object) bool {
	if t := h.fwd(o); t != nil {
		return r.isExtensible(t)
	}
	return o.flags&objExtensible != 0
}

func (h *hostExotic) preventExtensions(r *Runtime, o *Object) bool {
	if t := h.fwd(o); t != nil {
		return r.preventExtensions(t)
	}
	if h.x.Len != nil || h.x.Named != nil {
		return false // legacy platform objects cannot be made non-extensible
	}
	o.flags &^= objExtensible
	return true
}

func boolFlag(b bool, f propFlags) propFlags {
	if b {
		return f
	}
	return 0
}
