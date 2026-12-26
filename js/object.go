package js

import (
	"math"
	"sort"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/internal/side"
)

// classID identifies the internal class of an object.
type classID uint8

const (
	classObject classID = iota
	classArray
	classFunction
	classBoundFunction
	classError
	classBoolean
	classNumber
	classString
	classSymbol
	classBigInt
	classDate
	classRegExp
	classArguments
	classMap
	classSet
	classWeakMap
	classWeakSet
	classWeakRef
	classFinalizationRegistry
	classPromise
	classProxy
	classArrayBuffer
	classSharedArrayBuffer
	classTypedArray
	classDataView
	classGenerator
	classAsyncGenerator
	classIterator // builtin iterators (array/map/set/string/regexp/...)
	classModuleNS
	classForInIterator
	classHost
	classDisposableStack
	classAsyncDisposableStack
	classAsyncFromSyncIterator
	classVarObject // variable environment object of a sloppy direct eval
)

type objFlags uint16

const (
	objExtensible objFlags = 1 << iota
	objCallable
	objConstructor
	objFastArray      // arrayObject with dense elements (holes are kindEmpty)
	objLengthReadonly // array length is not writable
	objClassCtor      // class constructor: [[Call]] throws
	objIsHTMLDDA
	objIsProto // on a cached prototype chain (see protoChanged)
	// a Web IDL interface object: [[Call]] throws Blink's TypeError, for
	// an interface with a constructor or without one (SetInterfaceCall)
	objWebCtor
	objIllegalCtor
	// a code-like object (V8's ObjectTemplate::SetCodeLike, the Dynamic
	// Code Brand Checks proposal): eval compiles its string value
	// instead of returning it. Blink's TrustedScript is one.
	objCodeLike
	objLengthGetter // the length getter of %TypedArray%.prototype
	objExotic       // has an exoticObject
	objClosure      // the Object of a closureObject
	objNative       // the Object of a nativeObject
	objSharedSlots  // slots are those of a codeInst: see own
)

// Object is a JavaScript object.
type Object struct {
	shape *Shape
	slots []Value
	proto *Object
	// ext is what most objects have nothing of: programs make so many plain
	// objects that their size decides how long that takes.
	ext *objExt
	// alen is the length of an array in slow (dictionary element) mode.
	alen      uint32
	class     classID
	sharedExt bool // literal RegExps share immutable data until extend
	flags     objFlags
}

// objExt extends an Object.
type objExt struct {
	// internal holds class-specific data (*closure, *nativeFunc, ...).
	internal any
	// exotic overrides the ordinary internal methods (nil = ordinary).
	exotic exoticObject
	// hclass is the host class of host objects (internal holds the host
	// slot then).
	hclass *Class
	// side has the values kept with this object: those of WeakMaps and
	// WeakSets, and of the host (ObjectMap).
	side *side.Entry
}

// extObject is an Object allocated together with its objExt.
type extObject struct {
	Object
	x objExt
}

// newExtObject makes an object of o and x.
func newExtObject(o Object, x objExt) *Object { return new(extObject).init(o, x) }

func (p *extObject) init(o Object, x objExt) *Object {
	p.Object, p.x = o, x
	p.ext = &p.x
	if x.exotic != nil {
		p.flags |= objExotic
	}
	return &p.Object
}

// extend returns o.ext, which it has then.
func (o *Object) extend() *objExt {
	if o.ext == nil {
		o.ext = new(objExt)
	} else if o.sharedExt {
		// A WeakMap key or RegExp.prototype.compile needs its own extension.
		x := *o.ext
		o.ext, o.sharedExt = &x, false
	}
	return o.ext
}

func (o *Object) internal() any {
	if o.flags&(objClosure|objNative) != 0 {
		return o.packed()
	}
	if o.ext == nil {
		return nil
	}
	return o.ext.internal
}

func (o *Object) packed() any {
	if o.flags&objClosure != 0 {
		return o.closure()
	}
	return &(*nativeObject)(unsafe.Pointer(o)).fn
}

// closure returns the data of a function of JavaScript, nil for others.
func (o *Object) closure() *closure {
	if o.flags&objClosure != 0 {
		return &(*closureObject)(unsafe.Pointer(o)).closure
	}
	if o.ext == nil {
		return nil
	}
	c, _ := o.ext.internal.(*closure) // (that of a Snapshot)
	return c
}

// native returns the data of a builtin function, nil for others.
func (o *Object) native() *nativeFunc {
	if o.flags&objNative != 0 {
		return &(*nativeObject)(unsafe.Pointer(o)).fn
	}
	if o.ext == nil {
		return nil
	}
	f, _ := o.ext.internal.(*nativeFunc)
	return f
}

func (o *Object) isExotic() bool { return o.flags&objExotic != 0 }

// exotic returns the internal methods of an exotic object.
func (o *Object) exotic() exoticObject {
	if o.ext == nil {
		return nil
	}
	return o.ext.exotic
}

func (o *Object) hclass() *Class {
	if o.ext == nil {
		return nil
	}
	return o.ext.hclass
}

func (o *Object) side() *side.Entry {
	if o.ext == nil {
		return nil
	}
	return o.ext.side
}

// exoticObject is implemented by objects with non-ordinary internal methods
// (ECMA-262 §10.4, §10.5).
type exoticObject interface {
	getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool)
	defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool
	hasProperty(r *Runtime, o *Object, key Atom) bool
	get(r *Runtime, o *Object, key Atom, receiver Value) Value
	set(r *Runtime, o *Object, key Atom, v, receiver Value) bool
	deleteProperty(r *Runtime, o *Object, key Atom) bool
	ownKeys(r *Runtime, o *Object) []Atom
}

// protoExotic is implemented by exotics that also override the prototype /
// extensibility internal methods (Proxy).
type protoExotic interface {
	getPrototypeOf(r *Runtime, o *Object) *Object
	setPrototypeOf(r *Runtime, o *Object, p *Object) bool
	isExtensible(r *Runtime, o *Object) bool
	preventExtensions(r *Runtime, o *Object) bool
}

// baseExotic provides ordinary behavior; exotics embed it and override what
// they need. Dispatch goes through Object.exotic(), so overridden
// getOwnProperty/defineOwnProperty are honored by the generic algorithms.
type baseExotic struct{}

func (baseExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	return r.ordinaryGetOwnProperty(o, key)
}
func (baseExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	return r.ordinaryDefineOwnProperty(o, key, d)
}
func (baseExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	return r.ordinaryHasProperty(o, key)
}
func (baseExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	return r.ordinaryGet(o, key, receiver)
}
func (baseExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	return r.ordinarySet(o, key, v, receiver)
}
func (baseExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	return r.ordinaryDelete(o, key)
}
func (baseExotic) ownKeys(r *Runtime, o *Object) []Atom {
	return r.ordinaryOwnPropertyKeys(o)
}

// PropertyDescriptor is a Property Descriptor record (§6.2.6).
type PropertyDescriptor struct {
	Value                              Value
	Getter, Setter                     Value
	Writable, Enumerable, Configurable bool
	HasValue, HasWritable              bool
	HasGet, HasSet                     bool
	HasEnumerable, HasConfigurable     bool
}

func (d *PropertyDescriptor) isAccessor() bool { return d.HasGet || d.HasSet }
func (d *PropertyDescriptor) isData() bool     { return d.HasValue || d.HasWritable }
func (d *PropertyDescriptor) isGeneric() bool  { return !d.isAccessor() && !d.isData() }

func dataDesc(v Value, flags propFlags) PropertyDescriptor {
	return PropertyDescriptor{Value: v, Writable: flags&propWritable != 0, Enumerable: flags&propEnumerable != 0,
		Configurable: flags&propConfigurable != 0, HasValue: true, HasWritable: true, HasEnumerable: true, HasConfigurable: true}
}

func slotDesc(v Value, flags propFlags) PropertyDescriptor {
	if flags&propAccessor != 0 {
		a := v.accessor()
		return PropertyDescriptor{Getter: a.getterValue(), Setter: a.setterValue(), HasGet: true, HasSet: true,
			Enumerable: flags&propEnumerable != 0, Configurable: flags&propConfigurable != 0, HasEnumerable: true, HasConfigurable: true}
	}
	return dataDesc(v, flags)
}

// ---------------------------------------------------------------------------
// object creation helpers

func (r *Runtime) newObjectProto(proto *Object, class classID) *Object {
	if class != classObject { // (it will have internal data)
		return newExtObject(Object{shape: r.rootShape, proto: proto, class: class, flags: objExtensible}, objExt{})
	}
	return &Object{shape: r.rootShape, proto: proto, class: class, flags: objExtensible}
}

// NewObject creates an ordinary object inheriting from Object.prototype.
func (r *Runtime) NewObject() *Object {
	return &Object{shape: r.rootShape, proto: r.objectProto, flags: objExtensible}
}

// Arrays and arguments carry a dense element slice after the common header.
// objFastArray is set only on these allocations. Elements may move into the
// shape later, at which point arrayToSlow clears both the slice and the flag.
type arrayObject struct {
	Object
	arr []Value
}

func (o *Object) dense() *arrayObject {
	if o.flags&objFastArray == 0 {
		return nil
	}
	return (*arrayObject)(unsafe.Pointer(o))
}

// elements also works for ordinary objects, e.g. on a prototype chain.
func (o *Object) elements() []Value {
	if a := o.dense(); a != nil {
		return a.arr
	}
	return nil
}

// withValues allocates an object and its slots or elements together.
// Compiled code addresses the first madeSlots values relative to the header.
type withValues[H, B any] struct {
	head H
	buf  B
}

// childRoot returns the shape without properties for the objects that a class
// makes, which inherit from proto. Each class has its own, so that instances
// of different classes have different shapes even with the same properties:
// inline caches find the methods by the shape.
func (r *Runtime) childRoot(proto *Object) *Shape {
	if proto == nil || proto == r.objectProto {
		return r.rootShape
	}
	if s, ok := r.childRoots.Get(proto.side()); ok {
		return s
	}
	s := &Shape{rt: r}
	r.childRoots.Set(&proto.extend().side, s)
	return s
}

// rootOf returns the root shape of objects such as o.
func (r *Runtime) rootOf(o *Object) *Shape {
	switch {
	case o.class == classTypedArray:
		return r.typedRoot
	case o.isExotic() && o.class != classArguments: // (exotic only in its elements)
		return r.exoticRoot
	case o.proto != nil:
		if s, ok := r.childRoots.Get(o.proto.side()); ok {
			return s
		}
	}
	return r.rootShape
}

// newObjectRoom creates an ordinary object with the shape root (without
// properties) that has room for n of them.
func newObjectRoom(proto *Object, root *Shape, n int) *Object {
	o, slots := objectWith[Object](min(n, shapeMaxNamed))
	o.shape, o.slots, o.proto, o.flags = root, slots[:0], proto, objExtensible
	return o
}

// freshRoom is for how many properties an object has room at most when it is
// made.
const freshRoom = 16

// createThis creates the object that a constructor initializes when it is
// called for newTarget.
func (r *Runtime) createThis(newTarget *Object) *Object {
	proto := r.getPrototypeFromConstructor(newTarget, r.objectProto)
	if c := newTarget.closure(); c != nil {
		return newObjectRoom(proto, r.childRoot(proto), c.inst.fresh.slots)
	}
	return r.newObjectProto(proto, classObject)
}

// takeFresh is createThis for calls from compiled code, which it leaves
// objects for the next ones.
func (r *Runtime) takeFresh(newTarget *Object) *Object {
	c := newTarget.closure()
	if c == nil {
		return r.createThis(newTarget)
	}
	return r.takeFreshOf(&c.inst.fresh, r.getPrototypeFromConstructor(newTarget, r.objectProto))
}

func (r *Runtime) takeFreshOf(f *freshObjects, proto *Object) *Object {
	if f.proto != proto || f.stock.n == 0 {
		r.freshAhead(f, proto)
	}
	f.stock.n--
	o := f.stock.list[f.stock.n]
	f.stock.list[f.stock.n] = nil
	return o
}

// freshAhead makes objects for a constructor whose instances have the prototype
// proto.
func (r *Runtime) freshAhead(f *freshObjects, proto *Object) {
	p := f.supply
	if p == nil {
		p = &freshSupply{}
		p.to, f.supply = &f.stock, p
	}
	if p.sampled {
		if o := p.sample.Value(); o != nil {
			f.slots = max(f.slots, len(o.slots))
		}
		p.sampled = false
	}
	if f.proto != proto || p.slots != f.slots {
		p.drop()
		root, slots := r.childRoot(proto), f.slots
		f.proto, p.slots = proto, slots
		p.fill = func(list []*Object) {
			for i := range list {
				list[i] = newObjectRoom(proto, root, slots)
			}
		}
	}
	n := p.count
	p.refill(&r.maker)
	// (weak pointers take time: ever fewer samples)
	if p.count != n && (n < 8 || n&(n-1) == 0) {
		p.sample, p.sampled = weak.Make(f.stock.list[f.stock.n-1]), true
	}
}

// newLiteralObject creates an ordinary object with shape s (whose entries
// are plain data properties) and the given slot values, in one allocation
// for up to 12 properties.
func (r *Runtime) newLiteralObject(s *Shape, vals []Value) *Object {
	if o := r.madeObject(len(vals), false); o != nil {
		copy(o.slots, vals)
		o.shape = s
		return o
	}
	o, slots := objectWith[Object](len(vals))
	copy(slots, vals)
	o.shape, o.slots, o.proto, o.flags = s, slots, r.objectProto, objExtensible
	return o
}

// newArrayOf returns an array of vals, which it copies.
func (r *Runtime) newArrayOf(vals []Value) *Object {
	if len(vals) == 0 {
		return r.newArrayFrom(nil)
	}
	if o := r.madeObject(len(vals), true); o != nil {
		copy(o.elements(), vals)
		return o
	}
	o, arr := objectWith[arrayObject](len(vals))
	copy(arr, vals)
	return o.init(r.rootShape, r.arrayProto, arr)
}

// newPlainArray is new Array(...args), or nil for lengths that are better
// left to the constructor.
func (r *Runtime) newPlainArray(args []Value) *Object {
	if len(args) != 1 || !args[0].IsNumber() {
		return r.newArrayOf(args)
	}
	n := args[0].num()
	if !(n >= 0 && n <= 1<<10) || n != float64(int(n)) {
		return nil
	}
	if n == 0 {
		return r.newArrayFrom(nil)
	}
	o, arr := objectWith[arrayObject](int(n))
	for i := range arr {
		arr[i] = empty
	}
	return o.init(r.rootShape, r.arrayProto, arr)
}

// objectWith returns a header and n values for it.
func objectWith[H any](n int) (*H, []Value) {
	switch {
	case n <= 0:
		return new(H), nil
	case n == 1:
		p := new(withValues[H, [1]Value])
		return &p.head, p.buf[:n]
	case n == 2:
		p := new(withValues[H, [2]Value])
		return &p.head, p.buf[:n]
	case n == 3:
		p := new(withValues[H, [3]Value])
		return &p.head, p.buf[:n]
	case n == 4:
		p := new(withValues[H, [4]Value])
		return &p.head, p.buf[:n]
	case n <= 6:
		p := new(withValues[H, [6]Value])
		return &p.head, p.buf[:n]
	case n <= 8:
		p := new(withValues[H, [8]Value])
		return &p.head, p.buf[:n]
	case n <= madeSlots:
		p := new(withValues[H, [madeSlots]Value])
		return &p.head, p.buf[:n]
	case n <= 16:
		p := new(withValues[H, [16]Value])
		return &p.head, p.buf[:n]
	default:
		return new(H), make([]Value, n)
	}
}

func (a *arrayObject) init(shape *Shape, proto *Object, vals []Value) *Object {
	a.Object = Object{shape: shape, proto: proto, class: classArray, flags: objExtensible | objFastArray}
	a.arr = vals
	return &a.Object
}

func (r *Runtime) newArrayFrom(vals []Value) *Object {
	return new(arrayObject).init(r.rootShape, r.arrayProto, vals)
}

func (r *Runtime) newArray(n int) *Object {
	return r.newArrayFrom(make([]Value, 0, n))
}

// ---------------------------------------------------------------------------
// raw own-property manipulation (no checks)

// addProp appends a new own property (the key must not exist).
func (r *Runtime) addProp(o *Object, key Atom, v Value, flags propFlags) {
	r.addPropUpTo(shapeMaxShared, o, key, v, flags)
}

// addNamed is addProp for a name that is in the program: o does not become a
// dictionary as soon.
func (r *Runtime) addNamed(o *Object, key Atom, v Value, flags propFlags) {
	r.addPropUpTo(shapeMaxNamed, o, key, v, flags)
}

func (r *Runtime) addPropUpTo(most int, o *Object, key Atom, v Value, flags propFlags) {
	if o.shape.missCached {
		o.dictChanged()
	}
	switch s := o.shape; {
	case s.dict:
		s.add(key, flags)
	case len(s.entries) >= most:
		o.shape = s.cloneDict()
		o.shape.add(key, flags)
	default:
		o.shape = s.withProp(key, flags)
	}
	if n := len(o.slots); n == cap(o.slots) {
		r.growRoom(o)
	}
	o.slots = append(o.slots, v)
	r.protoChanged(o)
}

// setOwn defines or overwrites an own data property with the given flags
// (used to build builtin objects; bypasses extensibility checks).
func (r *Runtime) setOwn(o *Object, key Atom, v Value, flags propFlags) {
	if r.filling != nil && r.filling.fill(o, key, v) {
		return
	}
	if a := o.dense(); a != nil && key.isIndex() {
		if flags == propDefault {
			i := key.index()
			if int(i) < len(a.arr) {
				a.arr[i] = v
				return
			}
			if int(i) == len(a.arr) {
				a.arr = appendElem(a.arr, v)
				return
			}
		}
		r.arrayToSlow(o)
	}
	if i := o.shape.find(key); i >= 0 {
		if o.shape.entries[i].flags != flags {
			r.makeDict(o)
			o.shape.entries[i].flags = flags
			r.protoChanged(o)
		}
		o.own()
		o.slots[i] = v
		return
	}
	r.addProp(o, key, v, flags)
}

func (r *Runtime) setOwnAccessor(o *Object, key Atom, get, set *Object, flags propFlags) {
	r.setOwn(o, key, accessorVal(&accessor{get: get, set: set}), flags|propAccessor)
}

// makeDict puts o in dictionary mode for a change of its properties other
// than that there is one more.
func (r *Runtime) makeDict(o *Object) {
	o.own()
	if !o.shape.dict {
		o.shape = o.shape.cloneDict()
	} else {
		o.dictChanged()
	}
}

// removeSlot deletes the own property at shape index i. In a large
// dictionary, as an object used as a cache is, it leaves a hole: moving the
// properties after it would make emptying it take quadratic time.
func (r *Runtime) removeSlot(o *Object, i int) {
	r.makeDict(o)
	r.protoChanged(o)
	s := o.shape
	last := len(s.entries) - 1
	if last < shapeLinearMax {
		copy(s.entries[i:], s.entries[i+1:])
		copy(o.slots[i:], o.slots[i+1:])
		o.slots[last] = Undefined
		s.entries, o.slots, s.index = s.entries[:last], o.slots[:last], nil
		return
	}
	s.entries[i], o.slots[i] = shapeEntry{}, Undefined
	s.holes++
	for ; last >= 0 && s.entries[last].key == atomInvalid; last-- {
		s.entries, o.slots = s.entries[:last], o.slots[:last]
		s.holes--
	}
	if s.index != nil {
		s.index.n = min(s.index.n, len(s.entries))
	}
	if 2*s.holes > len(s.entries) {
		o.compact()
	}
}

// arrayLen returns the length of an Array object.
func arrayLen(o *Object) uint32 {
	if a := o.dense(); a != nil {
		return uint32(len(a.arr))
	}
	return o.alen
}

// arrayToSlow moves fast elements into the shape.
func (r *Runtime) arrayToSlow(o *Object) {
	a := o.dense()
	if a == nil {
		return
	}
	arr := a.arr
	a.arr = nil
	o.flags &^= objFastArray
	if o.class == classArray {
		o.alen = uint32(len(arr))
	}
	r.makeDict(o)
	// indices must come before existing string keys in the shape for
	// natural ordering; ownKeys sorts indices anyway.
	for i, v := range arr {
		if !v.isEmpty() {
			r.addProp(o, indexAtom(uint32(i)), v, propDefault)
		}
	}
}

// ---------------------------------------------------------------------------
// [[GetPrototypeOf]] etc. (§10.1.1 - §10.1.4)

func (r *Runtime) getPrototypeOf(o *Object) *Object {
	if pe, ok := o.exotic().(protoExotic); ok {
		return pe.getPrototypeOf(r, o)
	}
	return o.proto
}

// ordinarySetPrototypeOf implements §10.1.2.1.
func (r *Runtime) ordinarySetPrototypeOf(o *Object, v *Object) bool {
	if v == o.proto {
		return true
	}
	if o.flags&objExtensible == 0 {
		return false
	}
	if o == r.objectProto {
		// Object.prototype is an immutable prototype exotic object
		return false
	}
	for p := v; p != nil; {
		if p == o {
			return false
		}
		if _, ok := p.exotic().(protoExotic); ok {
			break
		}
		p = p.proto
	}
	o.proto = v
	r.protoChanged(o)
	return true
}

func (r *Runtime) setPrototypeOf(o *Object, v *Object) bool {
	if pe, ok := o.exotic().(protoExotic); ok {
		return pe.setPrototypeOf(r, o, v)
	}
	return r.ordinarySetPrototypeOf(o, v)
}

func (r *Runtime) isExtensible(o *Object) bool {
	if pe, ok := o.exotic().(protoExotic); ok {
		return pe.isExtensible(r, o)
	}
	return o.flags&objExtensible != 0
}

func (r *Runtime) preventExtensions(o *Object) bool {
	if pe, ok := o.exotic().(protoExotic); ok {
		return pe.preventExtensions(r, o)
	}
	if ta, ok := o.internal().(*typedArray); ok && !ta.isFixedLength() {
		return false
	}
	o.flags &^= objExtensible
	return true
}

// ---------------------------------------------------------------------------
// [[GetOwnProperty]] (§10.1.5)

func (r *Runtime) getOwnProperty(o *Object, key Atom) (PropertyDescriptor, bool) {
	if o.isExotic() {
		return o.exotic().getOwnProperty(r, o, key)
	}
	return r.ordinaryGetOwnProperty(o, key)
}

// ordinaryGetOwnProperty implements §10.1.5.1 OrdinaryGetOwnProperty (plus
// the Array exotic length property).
func (r *Runtime) ordinaryGetOwnProperty(o *Object, key Atom) (PropertyDescriptor, bool) {
	if a := o.dense(); a != nil && key.isIndex() {
		i := key.index()
		if int(i) < len(a.arr) && !a.arr[i].isEmpty() {
			return dataDesc(a.arr[i], propDefault), true
		}
		return PropertyDescriptor{}, false
	}
	if o.class == classArray && key == atomLength {
		f := propWritable
		if o.flags&objLengthReadonly != 0 {
			f = 0
		}
		return dataDesc(Number(float64(arrayLen(o))), f), true
	}
	if b, ok := r.base(o, key); ok {
		if b.v.isEmpty() {
			return PropertyDescriptor{}, false
		}
		return slotDesc(b.v, b.flags), true
	}
	if i := o.shape.find(key); i >= 0 {
		if o.slots[i].isLazy() {
			if _, i = r.resolveSlot(o, key, i); i < 0 {
				return PropertyDescriptor{}, false
			}
		}
		return slotDesc(o.slots[i], o.shape.entries[i].flags), true
	}
	return PropertyDescriptor{}, false
}

// ---------------------------------------------------------------------------
// [[DefineOwnProperty]] (§10.1.6)

func (r *Runtime) defineOwnProperty(o *Object, key Atom, d *PropertyDescriptor) bool {
	if r.filling != nil && r.filling.define(o, key, d) {
		return true
	}
	if o.isExotic() {
		return o.exotic().defineOwnProperty(r, o, key, d)
	}
	if o.class == classArray {
		return r.arrayDefineOwnProperty(o, key, d)
	}
	return r.ordinaryDefineOwnProperty(o, key, d)
}

// definePropertyOrThrow implements §7.3.8 DefinePropertyOrThrow.
func (r *Runtime) definePropertyOrThrow(o *Object, key Atom, d *PropertyDescriptor) {
	if !r.defineOwnProperty(o, key, d) {
		if o.class != classProxy && !r.isExtensible(o) {
			if _, ok := r.getOwnProperty(o, key); !ok {
				panic(r.newTypeError("Cannot define property %s, object is not extensible", r.keyDesc(key)))
			}
		}
		panic(r.newTypeError("Cannot redefine property: %s", r.keyDesc(key)))
	}
}

// createDataProperty implements §7.3.5 CreateDataProperty.
func (r *Runtime) createDataProperty(o *Object, key Atom, v Value) bool {
	if r.filling == nil && !o.isExotic() && o.flags&objExtensible != 0 {
		// fast path: absent property on an ordinary extensible object
		if a := o.dense(); a != nil && key.isIndex() {
			i := key.index()
			if int(i) < len(a.arr) {
				a.arr[i] = v
				return true
			}
			if int(i) == len(a.arr) && o.flags&objLengthReadonly == 0 {
				a.arr = appendElem(a.arr, v)
				return true
			}
		} else if !(o.class == classArray && (key == atomLength || key.isIndex())) {
			if i := o.shape.find(key); i < 0 {
				r.addProp(o, key, v, propDefault)
				return true
			}
		}
	}
	d := dataDesc(v, propDefault)
	return r.defineOwnProperty(o, key, &d)
}

// createDataPropertyOrThrow implements §7.3.7.
func (r *Runtime) createDataPropertyOrThrow(o *Object, key Atom, v Value) {
	if !r.createDataProperty(o, key, v) {
		if o.class != classProxy && !r.isExtensible(o) {
			if _, ok := r.getOwnProperty(o, key); !ok {
				panic(r.newTypeError("Cannot define property %s, object is not extensible", r.keyDesc(key)))
			}
		}
		panic(r.newTypeError("Cannot redefine property: %s", r.keyDesc(key)))
	}
}

// ordinaryDefineOwnProperty implements §10.1.6.1.
func (r *Runtime) ordinaryDefineOwnProperty(o *Object, key Atom, d *PropertyDescriptor) bool {
	current, has := r.getOwnPropertyForDefine(o, key)
	ext := o.flags&objExtensible != 0
	if o.isExotic() {
		ext = r.isExtensible(o)
	}
	return r.validateAndApplyPropertyDescriptor(o, key, ext, d, current, has)
}

func (r *Runtime) getOwnPropertyForDefine(o *Object, key Atom) (PropertyDescriptor, bool) {
	if a := o.dense(); a != nil && key.isIndex() {
		i := key.index()
		if int(i) < len(a.arr) && !a.arr[i].isEmpty() {
			return dataDesc(a.arr[i], propDefault), true
		}
		return PropertyDescriptor{}, false
	}
	if i := o.shape.find(key); i >= 0 {
		if o.slots[i].isLazy() {
			if _, i = r.resolveSlot(o, key, i); i < 0 {
				return PropertyDescriptor{}, false
			}
		}
		return slotDesc(o.slots[i], o.shape.entries[i].flags), true
	}
	return PropertyDescriptor{}, false
}

// validateAndApplyPropertyDescriptor implements §10.1.6.3.
func (r *Runtime) validateAndApplyPropertyDescriptor(o *Object, key Atom, extensible bool, d *PropertyDescriptor, current PropertyDescriptor, has bool) bool {
	if !has {
		if !extensible {
			return false
		}
		if o == nil {
			return true
		}
		if d.isAccessor() {
			var flags propFlags = propAccessor
			if d.Enumerable {
				flags |= propEnumerable
			}
			if d.Configurable {
				flags |= propConfigurable
			}
			a := &accessor{}
			if d.HasGet {
				a.get = d.Getter.Object()
			}
			if d.HasSet {
				a.set = d.Setter.Object()
			}
			r.putOwnSlot(o, key, accessorVal(a), flags)
		} else {
			var flags propFlags
			if d.Writable {
				flags |= propWritable
			}
			if d.Enumerable {
				flags |= propEnumerable
			}
			if d.Configurable {
				flags |= propConfigurable
			}
			v := d.Value
			if !d.HasValue {
				v = Undefined
			}
			r.putOwnSlot(o, key, v, flags)
		}
		return true
	}
	// current exists
	if !current.Configurable {
		if d.HasConfigurable && d.Configurable {
			return false
		}
		if d.HasEnumerable && d.Enumerable != current.Enumerable {
			return false
		}
		if !d.isGeneric() && d.isAccessor() != current.isAccessor() {
			return false
		}
		if current.isAccessor() {
			if d.HasGet && !sameValue(d.Getter, current.Getter) {
				return false
			}
			if d.HasSet && !sameValue(d.Setter, current.Setter) {
				return false
			}
		} else if !current.Writable {
			if d.HasWritable && d.Writable {
				return false
			}
			if d.HasValue && !sameValue(d.Value, current.Value) {
				return false
			}
		}
	}
	if o == nil {
		return true
	}
	// apply
	enumerable := current.Enumerable
	if d.HasEnumerable {
		enumerable = d.Enumerable
	}
	configurable := current.Configurable
	if d.HasConfigurable {
		configurable = d.Configurable
	}
	var flags propFlags
	if enumerable {
		flags |= propEnumerable
	}
	if configurable {
		flags |= propConfigurable
	}
	if current.isAccessor() && d.isData() || (!current.isAccessor() && d.isAccessor()) {
		// convert kind
		if d.isAccessor() {
			a := &accessor{}
			if d.HasGet {
				a.get = d.Getter.Object()
			}
			if d.HasSet {
				a.set = d.Setter.Object()
			}
			r.putOwnSlot(o, key, accessorVal(a), flags|propAccessor)
		} else {
			if d.HasWritable && d.Writable {
				flags |= propWritable
			}
			v := Undefined
			if d.HasValue {
				v = d.Value
			}
			r.putOwnSlot(o, key, v, flags)
		}
		return true
	}
	if current.isAccessor() {
		g, s := current.Getter.Object(), current.Setter.Object()
		if d.HasGet {
			g = d.Getter.Object()
		}
		if d.HasSet {
			s = d.Setter.Object()
		}
		r.putOwnSlot(o, key, accessorVal(&accessor{get: g, set: s}), flags|propAccessor)
		return true
	}
	writable := current.Writable
	if d.HasWritable {
		writable = d.Writable
	}
	if writable {
		flags |= propWritable
	}
	v := current.Value
	if d.HasValue {
		v = d.Value
	}
	r.putOwnSlot(o, key, v, flags)
	return true
}

// putOwnSlot stores an own property value+flags, creating it if needed.
func (r *Runtime) putOwnSlot(o *Object, key Atom, v Value, flags propFlags) {
	if a := o.dense(); a != nil && key.isIndex() {
		i := int(key.index())
		if flags == propDefault {
			if i < len(a.arr) {
				a.arr[i] = v
				return
			}
			if i == len(a.arr) {
				a.arr = appendElem(a.arr, v)
				return
			}
			if i < len(a.arr)+1024 && o.class == classArray {
				for len(a.arr) < i {
					a.arr = append(a.arr, empty)
				}
				a.arr = appendElem(a.arr, v)
				return
			}
		}
		r.arrayToSlow(o)
	}
	if i := o.shape.find(key); i >= 0 {
		if o.shape.entries[i].flags != flags {
			r.makeDict(o)
			o.shape.entries[i].flags = flags
			r.protoChanged(o)
		}
		o.own()
		o.slots[i] = v
		return
	}
	r.addProp(o, key, v, flags)
	if o.class == classArray && key.isIndex() && o.flags&objFastArray == 0 {
		if idx := key.index(); idx >= o.alen {
			o.alen = idx + 1
		}
	}
}

// arrayDefineOwnProperty implements §10.4.2.1 for Array exotic objects.
func (r *Runtime) arrayDefineOwnProperty(o *Object, key Atom, d *PropertyDescriptor) bool {
	if key == atomLength {
		return r.arraySetLength(o, d)
	}
	idx, isIdx := r.atoms.arrayIndex(key)
	if isIdx {
		length := arrayLen(o)
		if idx >= length && o.flags&objLengthReadonly != 0 {
			return false
		}
		if a := o.dense(); a != nil {
			// fast path for plain data definitions
			if !d.isAccessor() && (!d.HasWritable || d.Writable) && (!d.HasEnumerable || d.Enumerable) && (!d.HasConfigurable || d.Configurable) {
				i := int(idx)
				if key.isIndex() && i < len(a.arr) && !a.arr[i].isEmpty() {
					if d.HasValue {
						a.arr[i] = d.Value
					}
					return true
				}
				if d.HasWritable && d.HasEnumerable && d.HasConfigurable && key.isIndex() {
					if o.flags&objExtensible == 0 {
						return false
					}
					v := d.Value
					if !d.HasValue {
						v = Undefined
					}
					if i < len(a.arr) {
						a.arr[i] = v
						return true
					}
					if i < len(a.arr)+1024 {
						for len(a.arr) < i {
							a.arr = append(a.arr, empty)
						}
						a.arr = appendElem(a.arr, v)
						return true
					}
				}
			}
			r.arrayToSlow(o)
		}
		if !r.ordinaryDefineOwnProperty(o, key, d) {
			return false
		}
		if idx >= o.alen {
			o.alen = idx + 1
		}
		return true
	}
	return r.ordinaryDefineOwnProperty(o, key, d)
}

// setArrayLengthProp is [[Set]] of an array's length, whose invalid
// values V8 reports naming the assignment ("Failed to set the 'length'
// property on 'Array': Invalid array length").
func (r *Runtime) setArrayLengthProp(o *Object, v, receiver Value) bool {
	r.lengthSets++
	defer func() { r.lengthSets-- }()
	// Arrays always own length. For a direct assignment its descriptor
	// can stay on the stack.
	if o.class == classArray && r.filling == nil {
		if o.flags&objLengthReadonly != 0 {
			return false
		}
		return r.arraySetLength(o, &PropertyDescriptor{Value: v, HasValue: true})
	}
	return r.ordinarySet(o, atomLength, v, receiver)
}

// arraySetLength implements §10.4.2.4 ArraySetLength.
func (r *Runtime) arraySetLength(o *Object, d *PropertyDescriptor) bool {
	if !d.HasValue {
		if d.HasConfigurable && d.Configurable || d.HasEnumerable && d.Enumerable || d.isAccessor() {
			return false
		}
		if d.HasWritable && d.Writable && o.flags&objLengthReadonly != 0 {
			return false
		}
		if d.HasWritable && !d.Writable {
			o.flags |= objLengthReadonly
		}
		return true
	}
	newLen := r.toUint32(d.Value)
	numberLen := r.toNumber(d.Value)
	if float64(newLen) != numberLen {
		if r.lengthSets > 0 {
			panic(r.newRangeError("Failed to set the 'length' property on 'Array': Invalid array length"))
		}
		panic(r.newRangeError("Invalid array length"))
	}
	if d.HasConfigurable && d.Configurable || d.HasEnumerable && d.Enumerable || d.isAccessor() {
		return false
	}
	// Either numeric coercion can change the old length descriptor.
	oldLen := arrayLen(o)
	if o.flags&objLengthReadonly != 0 {
		if d.HasWritable && d.Writable {
			return false
		}
		return newLen == oldLen
	}
	if newLen >= oldLen {
		r.setArrayLength(o, newLen)
		if d.HasWritable && !d.Writable {
			o.flags |= objLengthReadonly
		}
		return true
	}
	ok := r.truncateArray(o, newLen)
	if d.HasWritable && !d.Writable {
		o.flags |= objLengthReadonly
	}
	return ok
}

// setArrayLength grows an array's length (newLen >= current).
func (r *Runtime) setArrayLength(o *Object, newLen uint32) {
	if a := o.dense(); a != nil {
		if int(newLen)-len(a.arr) <= 1<<20 {
			for uint32(len(a.arr)) < newLen {
				a.arr = append(a.arr, empty)
			}
			return
		}
		r.arrayToSlow(o)
	}
	o.alen = newLen
}

// truncateArray deletes elements >= newLen; returns false if a
// non-configurable element stopped the deletion.
func (r *Runtime) truncateArray(o *Object, newLen uint32) bool {
	if a := o.dense(); a != nil {
		for i := int(newLen); i < len(a.arr); i++ {
			a.arr[i] = Undefined
		}
		a.arr = a.arr[:newLen]
		return true
	}
	// slow: collect index keys >= newLen, delete in descending order
	var idxs []uint32
	for _, e := range o.shape.entries {
		if i, ok := r.atoms.arrayIndex(e.key); ok && i >= newLen {
			idxs = append(idxs, i)
		}
	}
	sort.Slice(idxs, func(a, b int) bool { return idxs[a] > idxs[b] })
	for _, i := range idxs {
		key := r.indexKey(i)
		if !r.ordinaryDelete(o, key) {
			o.alen = i + 1
			return false
		}
	}
	o.alen = newLen
	return true
}

// indexKey returns the atom for an array index (any uint32).
func (r *Runtime) indexKey(i uint32) Atom {
	if i < uint32(atomIndexBit) {
		return indexAtom(i)
	}
	return r.atoms.internGo(uitoa(uint64(i)))
}

// ---------------------------------------------------------------------------
// [[HasProperty]] (§10.1.7)

func (r *Runtime) hasProperty(o *Object, key Atom) bool {
	for o != nil {
		if o.isExotic() {
			return o.exotic().hasProperty(r, o, key)
		}
		if r.hasOwnFast(o, key) {
			return true
		}
		o = o.proto
	}
	return false
}

func (r *Runtime) hasOwnFast(o *Object, key Atom) bool {
	if a := o.dense(); a != nil && key.isIndex() {
		i := key.index()
		return int(i) < len(a.arr) && !a.arr[i].isEmpty()
	}
	if o.class == classArray && key == atomLength {
		return true
	}
	if b, ok := r.base(o, key); ok {
		return !b.v.isEmpty()
	}
	return o.shape.find(key) >= 0
}

// ordinaryHasProperty implements §10.1.7.1.
func (r *Runtime) ordinaryHasProperty(o *Object, key Atom) bool {
	if _, ok := r.getOwnProperty(o, key); ok {
		return true
	}
	p := r.getPrototypeOf(o)
	if p == nil {
		return false
	}
	return r.hasProperty(p, key)
}

// hasOwnProperty implements §7.3.12 HasOwnProperty.
func (r *Runtime) hasOwnProperty(o *Object, key Atom) bool {
	if !o.isExotic() {
		return r.hasOwnFast(o, key)
	}
	_, ok := r.getOwnProperty(o, key)
	return ok
}

// ---------------------------------------------------------------------------
// [[Get]] (§10.1.8)

// get implements O.[[Get]](P, Receiver).
func (r *Runtime) get(o *Object, key Atom, receiver Value) Value {
	for obj := o; obj != nil; obj = obj.proto {
		if obj.isExotic() {
			return obj.exotic().get(r, obj, key, receiver)
		}
		if a := obj.dense(); a != nil && key.isIndex() {
			i := key.index()
			if int(i) < len(a.arr) {
				if v := a.arr[i]; !v.isEmpty() {
					return v
				}
			}
			if !obj.shape.hasIndex {
				continue
			}
		}
		if i := obj.shape.find(key); i >= 0 {
			v := obj.slots[i]
			if v.isLazy() {
				if v, i = r.resolveSlot(obj, key, i); i < 0 {
					continue
				}
			}
			if v.isAccessor() {
				g := v.accessor().get
				if g == nil {
					return Undefined
				}
				return r.call(objVal(g), receiver)
			}
			return v
		}
		if obj.class == classArray && key == atomLength {
			return Number(float64(arrayLen(obj)))
		}
	}
	return Undefined
}

// ordinaryGet implements §10.1.8.1 OrdinaryGet.
func (r *Runtime) ordinaryGet(o *Object, key Atom, receiver Value) Value {
	d, ok := r.getOwnProperty(o, key)
	if !ok {
		p := r.getPrototypeOf(o)
		if p == nil {
			return Undefined
		}
		return r.get(p, key, receiver)
	}
	if d.isAccessor() {
		if !d.Getter.IsObject() {
			return Undefined
		}
		return r.call(d.Getter, receiver)
	}
	return d.Value
}

// getV implements §7.3.3 GetV (property lookup on any value).
func (r *Runtime) getV(v Value, key Atom) Value {
	if v.IsObject() {
		return r.get(v.obj(), key, v)
	}
	switch v.Kind() {
	case KindString:
		s := v.str()
		if key == atomLength {
			return Number(float64(s.Len()))
		}
		if key.isIndex() {
			if i := int(key.index()); i < s.Len() {
				return strVal(r.charString(s.At(i)))
			}
		}
		return r.get(r.stringProto, key, v)
	case KindNumber:
		return r.get(r.numberProto, key, v)
	case KindBool:
		return r.get(r.booleanProto, key, v)
	case KindSymbol:
		return r.get(r.symbolProto, key, v)
	case KindBigInt:
		return r.get(r.bigintProto, key, v)
	}
	panic(r.newTypeError("Cannot read properties of %s (reading '%s')", r.typeofString(v), r.atoms.goString(key)))
}

// ---------------------------------------------------------------------------
// [[Set]] (§10.1.9)

// set implements O.[[Set]](P, V, Receiver) with fast paths for ordinary
// objects.
func (r *Runtime) set(o *Object, key Atom, v Value, receiver Value) bool {
	if r.filling != nil && r.filling.fill(o, key, v) {
		return true
	}
	if receiver.IsObject() && receiver.obj() == o && !o.isExotic() {
		// own data property fast path
		if o.class == classArray && key == atomLength {
			return r.setArrayLengthProp(o, v, receiver)
		}
		if a := o.dense(); a != nil && key.isIndex() {
			i := int(key.index())
			if i < len(a.arr) && !a.arr[i].isEmpty() {
				a.arr[i] = v
				return true
			}
		} else if i := o.shape.find(key); i >= 0 {
			f := o.shape.entries[i].flags
			if f&propAccessor == 0 {
				if f&propWritable == 0 {
					return false
				}
				o.own()
				o.slots[i] = v
				return true
			}
			return r.ordinarySet(o, key, v, receiver) // own accessor
		}
		// walk the prototype chain looking for setters/readonly
		for p := o.proto; p != nil; p = p.proto {
			if p.isExotic() {
				return r.ordinarySet(o, key, v, receiver)
			}
			if a := p.dense(); a != nil && key.isIndex() {
				if int(key.index()) < len(a.arr) && !a.arr[key.index()].isEmpty() {
					return r.ordinarySet(o, key, v, receiver)
				}
				if !p.shape.hasIndex {
					continue
				}
			}
			if i := p.shape.find(key); i >= 0 {
				f := p.shape.entries[i].flags
				if f&propAccessor != 0 {
					s := p.slots[i].accessor().set
					if s == nil {
						return false
					}
					r.call(objVal(s), receiver, v)
					return true
				}
				if f&propWritable == 0 {
					return false
				}
				break
			}
			if p.class == classArray && key == atomLength {
				return r.setArrayLengthProp(o, v, receiver)
			}
		}
		// add a new own property
		if o.flags&objExtensible == 0 {
			return false
		}
		if o.class == classArray {
			if a := o.dense(); a != nil && key.isIndex() {
				i := int(key.index())
				if o.flags&objLengthReadonly != 0 && i >= len(a.arr) {
					return false
				}
				if i == len(a.arr) {
					a.arr = appendElem(a.arr, v)
					return true
				}
				if i < len(a.arr) {
					a.arr[i] = v
					return true
				}
				if i < len(a.arr)+1024 {
					for len(a.arr) < i {
						a.arr = append(a.arr, empty)
					}
					a.arr = appendElem(a.arr, v)
					return true
				}
			}
			d := dataDesc(v, propDefault)
			return r.arrayDefineOwnProperty(o, key, &d)
		}
		if o.flags&objFastArray != 0 && key.isIndex() {
			d := dataDesc(v, propDefault)
			return r.defineOwnProperty(o, key, &d)
		}
		if o.shape.find(key) >= 0 {
			return r.ordinarySet(o, key, v, receiver)
		}
		r.addProp(o, key, v, propDefault)
		return true
	}
	if o.isExotic() {
		return o.exotic().set(r, o, key, v, receiver)
	}
	return r.ordinarySet(o, key, v, receiver)
}

// ordinarySet implements §10.1.9.1 OrdinarySet.
func (r *Runtime) ordinarySet(o *Object, key Atom, v Value, receiver Value) bool {
	ownDesc, ok := r.getOwnProperty(o, key)
	return r.ordinarySetWithOwnDescriptor(o, key, v, receiver, ownDesc, ok)
}

// ordinarySetWithOwnDescriptor implements §10.1.9.2.
func (r *Runtime) ordinarySetWithOwnDescriptor(o *Object, key Atom, v Value, receiver Value, ownDesc PropertyDescriptor, has bool) bool {
	if !has {
		parent := r.getPrototypeOf(o)
		if parent != nil {
			return r.set(parent, key, v, receiver)
		}
		ownDesc = dataDesc(Undefined, propDefault)
	}
	if ownDesc.isData() {
		if !ownDesc.Writable {
			return false
		}
		if !receiver.IsObject() {
			return false
		}
		ro := receiver.obj()
		existing, ok := r.getOwnProperty(ro, key)
		if ok {
			if existing.isAccessor() {
				return false
			}
			if !existing.Writable {
				return false
			}
			d := PropertyDescriptor{Value: v, HasValue: true}
			return r.defineOwnProperty(ro, key, &d)
		}
		return r.createDataProperty(ro, key, v)
	}
	if !ownDesc.Setter.IsObject() {
		return false
	}
	r.call(ownDesc.Setter, receiver, v)
	return true
}

// ---------------------------------------------------------------------------
// [[Delete]] (§10.1.10)

func (r *Runtime) deleteProperty(o *Object, key Atom) bool {
	if o.isExotic() {
		return o.exotic().deleteProperty(r, o, key)
	}
	return r.ordinaryDelete(o, key)
}

// ordinaryDelete implements §10.1.10.1 OrdinaryDelete.
func (r *Runtime) ordinaryDelete(o *Object, key Atom) bool {
	if a := o.dense(); a != nil && key.isIndex() {
		i := int(key.index())
		if i < len(a.arr) {
			if i == len(a.arr)-1 && o.class != classArray {
				a.arr = a.arr[:i]
			} else {
				a.arr[i] = empty
			}
		}
		return true
	}
	if o.class == classArray && key == atomLength {
		return false
	}
	i := o.shape.find(key)
	if i < 0 {
		return true
	}
	if o.shape.entries[i].flags&propConfigurable == 0 {
		return false
	}
	r.removeSlot(o, i)
	return true
}

// ---------------------------------------------------------------------------
// [[OwnPropertyKeys]] (§10.1.11)

func (r *Runtime) ownPropertyKeys(o *Object) []Atom {
	if o.isExotic() {
		return o.exotic().ownKeys(r, o)
	}
	return r.ordinaryOwnPropertyKeys(o)
}

// ordinaryOwnPropertyKeys implements §10.1.11.1: integer indices ascending,
// then strings and symbols in creation order.
func (r *Runtime) ordinaryOwnPropertyKeys(o *Object) []Atom {
	elems := o.elements()
	keys := make([]Atom, 0, len(elems)+len(o.shape.entries)+1)
	for i, v := range elems {
		if !v.isEmpty() {
			keys = append(keys, indexAtom(uint32(i)))
		}
	}
	nIdx := len(keys)
	hasBigIdx := false
	if o.shape.hasIndex || o.flags&objFastArray == 0 {
		for _, e := range o.shape.entries {
			if e.key.isIndex() {
				keys = append(keys, e.key)
			} else if _, ok := r.atoms.arrayIndex(e.key); ok {
				keys = append(keys, e.key)
				hasBigIdx = true
			}
		}
		if len(keys) > nIdx || hasBigIdx {
			sort.Slice(keys, func(a, b int) bool {
				ia, _ := r.atoms.arrayIndex(keys[a])
				ib, _ := r.atoms.arrayIndex(keys[b])
				return ia < ib
			})
		}
	}
	if o.class == classArray {
		keys = append(keys, atomLength)
	}
	for _, e := range o.shape.entries {
		if e.key.isIndex() || e.key == atomInvalid {
			continue
		}
		ent := r.atoms.entry(e.key)
		if ent.sym != nil || ent.hasIndex {
			continue
		}
		keys = append(keys, e.key)
	}
	for _, e := range o.shape.entries {
		if e.key.isIndex() {
			continue
		}
		if s := r.atoms.entry(e.key).sym; s != nil && !s.private && !s.hidden {
			keys = append(keys, e.key)
		}
	}
	return keys
}

func uitoa(u uint64) string {
	if u == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for u > 0 {
		i--
		b[i] = byte('0' + u%10)
		u /= 10
	}
	return string(b[i:])
}

// isIntegralNumber reports whether f is an integer.
func isIntegralNumber(f float64) bool {
	return f == math.Trunc(f) && !math.IsInf(f, 0)
}

// appendElem is append for the elements of an array: most that get one get
// more.
func appendElem(arr []Value, v Value) []Value {
	if n := len(arr); n == cap(arr) && n < minElems {
		arr = append(make([]Value, 0, minElems), arr...)
	}
	return append(arr, v)
}

const minElems = 4

// growRoom makes room for one more property of o, whose shape has it
// already. The constructor that made o, if one did, leaves room for that in
// the next ones.
func (r *Runtime) growRoom(o *Object) {
	n := len(o.slots)
	o.slots = growSlots(o.slots, o.shape)
	if p := o.proto; p != nil && n < freshRoom {
		if i := p.shape.find(atomConstructor); i >= 0 && p.slots[i].IsObject() {
			if c := p.slots[i].obj().closure(); c != nil && c.inst.fresh.proto == p {
				c.inst.fresh.slots = max(c.inst.fresh.slots, n+1)
			}
		}
	}
}

// growSlots enlarges a full slot array. The expected final size is predicted
// from the transition chain after s (objects built the same way follow it),
// so objects of a known layout get their slots in one allocation.
func growSlots(slots []Value, s *Shape) []Value {
	n := len(slots)
	want := n + 1
	if !s.dict {
		// follow the chain only while it is unambiguous
		for t := s; t.trans1 != nil && t.trans == nil && want < shapeMaxNamed; t = t.trans1 {
			want++
		}
	}
	if want < 2*n {
		want = 2 * n
	}
	if want < 2 {
		want = 2
	}
	ns := make([]Value, n, want)
	copy(ns, slots)
	return ns
}
