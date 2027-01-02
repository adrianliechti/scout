package js

import (
	"slices"
	"sort"
	"unsafe"

	"github.com/adrianliechti/scout/js/parser"
)

func numberToGoString(f float64) string { return parser.NumberToString(f) }

// Runtime returns the runtime that owns the object.
func (o *Object) Runtime() *Runtime { return o.shape.rt }

// Value returns the object as a Value.
func (o *Object) Value() Value { return ObjectValue(o) }

// Get returns o[name] ([[Get]] with o as receiver).
func (o *Object) Get(name string) (Value, error) {
	r := o.shape.rt
	return o.GetAtom(r.atoms.internGo(name))
}

// GetAtom returns o[key].
func (o *Object) GetAtom(key Atom) (v Value, err error) {
	if !o.isExotic() {
		if i := o.shape.find(key); i >= 0 && o.shape.entries[i].flags&propAccessor == 0 && !o.slots[i].isLazy() {
			return o.slots[i], nil
		}
	}
	r := o.shape.rt
	err = r.enter(nil, func() { v = r.get(o, key, objVal(o)) })
	return v, err
}

// GetIndex returns o[i].
func (o *Object) GetIndex(i int) (Value, error) {
	if a := o.dense(); a != nil && i >= 0 && i < len(a.arr) {
		if v := a.arr[i]; !v.isEmpty() {
			return v, nil
		}
	}
	return o.GetAtom(o.shape.rt.intKey(i))
}

func (r *Runtime) intKey(i int) Atom {
	if i >= 0 && i < 1<<31 {
		return indexAtom(uint32(i))
	}
	return r.atoms.internGo(numberToGoString(float64(i)))
}

// Set performs o[name] = v with strict-mode semantics (failure throws a
// TypeError).
func (o *Object) Set(name string, v Value) error {
	return o.SetAtom(o.shape.rt.atoms.internGo(name), v)
}

// SetAtom performs o[key] = v (strict).
func (o *Object) SetAtom(key Atom, v Value) error {
	r := o.shape.rt
	return r.enter(nil, func() {
		if !r.set(o, key, v, objVal(o)) {
			panic(r.setFailure(o, key))
		}
	})
}

// TrySet performs o[name] = v as Reflect.set does: it reports whether the
// assignment took effect, where a strict one would throw.
func (o *Object) TrySet(name string, v Value) (ok bool, err error) {
	r := o.shape.rt
	key := r.atoms.internGo(name)
	err = r.enter(nil, func() { ok = r.set(o, key, v, objVal(o)) })
	return ok, err
}

// SetIndex performs o[i] = v (strict).
func (o *Object) SetIndex(i int, v Value) error {
	if a := o.dense(); a != nil && i >= 0 && i < len(a.arr) && !a.arr[i].isEmpty() {
		a.arr[i] = v
		return nil
	}
	return o.SetAtom(o.shape.rt.intKey(i), v)
}

// Has implements the in operator.
func (o *Object) Has(name string) (bool, error) {
	return o.HasAtom(o.shape.rt.atoms.internGo(name))
}

// HasAtom implements the in operator.
func (o *Object) HasAtom(key Atom) (ok bool, err error) {
	r := o.shape.rt
	err = r.enter(nil, func() { ok = r.hasProperty(o, key) })
	return
}

// HasOwn reports whether o has an own property key.
func (o *Object) HasOwn(key Atom) (ok bool, err error) {
	r := o.shape.rt
	err = r.enter(nil, func() { _, ok = r.getOwnProperty(o, key) })
	return
}

// Delete implements the delete operator (strict: failure throws).
func (o *Object) Delete(name string) error {
	return o.DeleteAtom(o.shape.rt.atoms.internGo(name))
}

// DeleteAtom implements the delete operator (strict).
func (o *Object) DeleteAtom(key Atom) error {
	r := o.shape.rt
	return r.enter(nil, func() {
		if !r.deleteProperty(o, key) {
			panic(r.newTypeError("Cannot delete property '%s' of %s", r.keyDesc(key), r.noSideEffectsToString(objVal(o))))
		}
	})
}

// DefineValue defines an own data property (DefinePropertyOrThrow).
func (o *Object) DefineValue(key Atom, v Value, flags PropFlags) error {
	r := o.shape.rt
	if r.filling == nil && !o.isExotic() && o.shape.find(key) < 0 && o.flags&objExtensible != 0 && !(key.isIndex() && o.class == classArray) {
		r.addProp(o, key, v, flags&propDefault)
		r.protoChanged(o)
		return nil
	}
	d := dataDesc(v, flags&propDefault)
	return r.enter(nil, func() { r.definePropertyOrThrow(o, key, &d) })
}

// DefineAccessor defines an own accessor property; get or set may be nil.
func (o *Object) DefineAccessor(key Atom, get, set *Object, flags PropFlags) error {
	r := o.shape.rt
	d := PropertyDescriptor{HasGet: true, HasSet: true, HasEnumerable: true, HasConfigurable: true,
		Enumerable: flags&propEnumerable != 0, Configurable: flags&propConfigurable != 0}
	if get != nil {
		d.Getter = objVal(get)
	}
	if set != nil {
		d.Setter = objVal(set)
	}
	return r.enter(nil, func() { r.definePropertyOrThrow(o, key, &d) })
}

// DefineFunc defines a native method (writable, configurable, not
// enumerable unless flags say otherwise) and returns the function.
func (o *Object) DefineFunc(name string, length int, fn Func, flags PropFlags) *Object {
	r := o.shape.rt
	var f *Object
	r.inRealm(r.objectRealm(o), func() { f = r.newHostFunc(name, length, fn) })
	r.setOwn(o, r.atoms.internGo(name), objVal(f), flags&propDefault)
	r.protoChanged(o)
	return f
}

// DefineGetter defines a native accessor property with the given getter and
// optional setter.
func (o *Object) DefineGetter(name string, get, set Func, flags PropFlags) {
	r := o.shape.rt
	var g, s *Object
	r.inRealm(r.objectRealm(o), func() {
		if get != nil {
			g = r.newHostFunc("get "+name, 0, get)
		}
		if set != nil {
			s = r.newHostFunc("set "+name, 1, set)
		}
	})
	r.setOwnAccessor(o, r.atoms.internGo(name), g, s, flags&(propEnumerable|propConfigurable))
	r.protoChanged(o)
}

// An AccessorMaker makes the getter and setter (nil: none) of an accessor.
type AccessorMaker interface {
	MakeAccessor() (get, set Func)
}

// hostAccessor is an accessor whose functions m makes on first use.
type hostAccessor struct {
	accessor
	r     *Runtime
	realm *realm
	name  string
	m     AccessorMaker
}

// DefineLazyGetter is DefineGetter for the functions that m makes when a
// script first uses or looks at the property.
func (o *Object) DefineLazyGetter(name string, m AccessorMaker, flags PropFlags) {
	r := o.shape.rt
	h := &hostAccessor{r: r, realm: r.objectRealm(o), name: name, m: m}
	h.lazy = h
	r.setOwn(o, r.atoms.internGo(name), accessorVal(&h.accessor), flags&(propEnumerable|propConfigurable)|propAccessor)
	r.protoChanged(o)
}

func (h *hostAccessor) resolveAccessor(a *accessor) {
	get, set := h.m.MakeAccessor()
	r := h.r
	a.lazy = nil
	r.inRealm(h.realm, func() {
		if get != nil {
			a.get = r.newHostFunc("get "+h.name, 0, get)
		}
		if set != nil {
			a.set = r.newHostFunc("set "+h.name, 1, set)
		}
	})
	h.m = nil
}

// Keys returns the object's own enumerable string-keyed property names
// (Object.keys).
func (o *Object) Keys() (keys []string, err error) {
	r := o.shape.rt
	err = r.enter(nil, func() {
		for _, k := range r.enumerableOwnKeys(o) {
			keys = append(keys, r.atoms.goString(k))
		}
	})
	return
}

// OwnKeys returns all own property keys ([[OwnPropertyKeys]]).
func (o *Object) OwnKeys() (keys []Atom, err error) {
	r := o.shape.rt
	err = r.enter(nil, func() { keys = r.ownPropertyKeys(o) })
	return
}

// Prototype returns [[GetPrototypeOf]]() (nil for null).
func (o *Object) Prototype() (p *Object, err error) {
	if !o.isExotic() {
		return o.proto, nil
	}
	r := o.shape.rt
	err = r.enter(nil, func() { p = r.getPrototypeOf(o) })
	return
}

// SetPrototype performs [[SetPrototypeOf]] (failure throws a TypeError).
func (o *Object) SetPrototype(p *Object) error {
	r := o.shape.rt
	return r.enter(nil, func() {
		if !r.setPrototypeOf(o, p) {
			panic(r.newTypeError("cannot set prototype"))
		}
	})
}

// Len returns LengthOfArrayLike(o).
func (o *Object) Len() (n int, err error) {
	if o.class == classArray {
		return int(arrayLen(o)), nil
	}
	r := o.shape.rt
	err = r.enter(nil, func() { n = int(r.lengthOf(o)) })
	return
}

// Call calls o as a function. When this is the outermost call into
// JavaScript, pending jobs run before it returns (see SetAutoRunJobs).
func (o *Object) Call(this Value, args ...Value) (v Value, err error) {
	r := o.shape.rt
	if o.flags&objCallable == 0 {
		return Undefined, &Exception{r: r, val: objVal(r.newError(errType, "not a function"))}
	}
	err = r.enter(nil, func() { v = r.callObj(o, this, args) })
	return v, err
}

// Construct calls o as a constructor (new o(...args)).
func (o *Object) Construct(args ...Value) (res *Object, err error) {
	r := o.shape.rt
	if o.flags&objConstructor == 0 {
		return nil, &Exception{r: r, val: objVal(r.newError(errType, "not a constructor"))}
	}
	err = r.enter(nil, func() { res = r.construct(o, args, nil).Object() })
	return res, err
}

// IsCallable reports whether o is a function.
func (o *Object) IsCallable() bool { return o.flags&objCallable != 0 }

// IsConstructor reports whether o has [[Construct]].
// DateValue returns the time value of a Date (milliseconds since the
// epoch, NaN for an invalid date); ok is false for other objects.
func (o *Object) DateValue() (t float64, ok bool) {
	if o.class != classDate {
		return 0, false
	}
	return o.internal().(Value).num(), true
}

func (o *Object) IsConstructor() bool { return o.flags&objConstructor != 0 }

// IsArray reports whether o is an Array exotic object.
func (o *Object) IsArray() bool { return o.class == classArray }

// IsFunction reports whether typeof o is "function" (callable, and not an
// [[IsHTMLDDA]] object such as document.all).
// SetInterfaceCall makes o, a function standing for a Web IDL interface,
// throw Blink's TypeError when called without new: "Illegal constructor"
// for an interface without a constructor, else "Failed to construct
// '<name>': Please use the 'new' operator, ...". new o() is unchanged.
func (o *Object) SetInterfaceCall(constructible bool) {
	if o.flags&objCallable == 0 {
		return
	}
	o.flags &^= objWebCtor | objIllegalCtor
	if constructible {
		o.flags |= objWebCtor
	} else {
		o.flags |= objIllegalCtor
	}
}

func (o *Object) IsFunction() bool {
	return o.flags&objCallable != 0 && o.flags&objIsHTMLDDA == 0
}

// IsArrayBuffer reports whether o is an ArrayBuffer (not a
// SharedArrayBuffer).
func (o *Object) IsArrayBuffer() bool {
	ab, ok := o.internal().(*arrayBuffer)
	return ok && !ab.shared
}

// IsSharedArrayBuffer reports whether o is a SharedArrayBuffer.
func (o *Object) IsSharedArrayBuffer() bool {
	ab, ok := o.internal().(*arrayBuffer)
	return ok && ab.shared
}

// IsDetached reports whether o is a detached ArrayBuffer, or a view on one.
func (o *Object) IsDetached() bool {
	switch d := o.internal().(type) {
	case *arrayBuffer:
		return d.detached
	case *typedArray:
		return d.ab().detached
	case *dataView:
		return d.ab().detached
	}
	return false
}

// PreventTransfer reserves detachment of an ArrayBuffer to its host.
// Keep its non-nil owner alive as long as the mapping is reachable.
func (o *Object) PreventTransfer(owner any) {
	if ab, ok := o.internal().(*arrayBuffer); ok && !ab.detached {
		ab.owner = owner
	}
}

// Transferable reports whether script may transfer an ArrayBuffer.
func (o *Object) Transferable() bool {
	ab, ok := o.internal().(*arrayBuffer)
	return ok && !ab.shared && !ab.immutable && !ab.detached && ab.owner == nil
}

// Detach detaches an ArrayBuffer (DetachArrayBuffer, §25.1.3.5): its views
// become out of bounds and its bytes are released. It is used for
// transfers (postMessage). Shared and immutable buffers reject detachment.
func (o *Object) Detach() error {
	ab, ok := o.internal().(*arrayBuffer)
	if !ok || ab.shared || ab.immutable {
		return TypeError("not a detachable ArrayBuffer")
	}
	ab.data = nil
	ab.owner = nil
	ab.detached = true
	return nil
}

// IsTypedArray reports whether o is a typed array.
func (o *Object) IsTypedArray() bool {
	_, ok := o.internal().(*typedArray)
	return ok
}

// TypedArrayName returns the constructor name of a typed array
// ("Uint8Array", "Float64Array", ...), or "" for other objects.
func (o *Object) TypedArrayName() string {
	if ta, ok := o.internal().(*typedArray); ok {
		return taNames[ta.kind]
	}
	return ""
}

// ViewRange returns what a typed array or DataView sees of its buffer: the
// offset in bytes, and how many elements, or bytes of a DataView. tracking is
// set if that changes with the buffer's length. ok is false for anything
// else, and for a view whose buffer is detached or has become too short.
func (o *Object) ViewRange() (offset, length int, tracking, ok bool) {
	switch v := o.internal().(type) {
	case *typedArray:
		if r := o.shape.rt; !v.isOutOfBounds(r) {
			return v.offset, v.length(r), v.tracking, true
		}
	case *dataView:
		if !v.outOfBounds() {
			return v.offset, v.viewLen(), v.tracking, true
		}
	}
	return 0, 0, false, false
}

// Float32Bits returns the elements of a Float32Array as their bits, in its
// own memory. ok is false for anything else, and for one that has no memory
// or whose memory is immutable or isn't aligned.
func (o *Object) Float32Bits() (bits []uint32, ok bool) {
	ta, ok := o.internal().(*typedArray)
	if !ok || ta.kind != taFloat32 || ta.store.immutable {
		return nil, false
	}
	n := ta.length(o.shape.rt)
	if n == 0 {
		return nil, false
	}
	p := unsafe.Pointer(&ta.ab().data[ta.offset])
	if uintptr(p)%4 != 0 {
		return nil, false
	}
	return unsafe.Slice((*uint32)(p), n), true
}

func (ab *arrayBuffer) exposedBytes(data []byte) []byte {
	if ab.immutable {
		return slices.Clone(data)
	}
	return data
}

// IsDataView reports whether o is a DataView.
func (o *Object) IsDataView() bool {
	_, ok := o.internal().(*dataView)
	return ok
}

// IsArrayBufferView reports whether o is a typed array or a DataView (the
// WebIDL ArrayBufferView). Bytes returns the viewed bytes.
func (o *Object) IsArrayBufferView() bool {
	switch o.internal().(type) {
	case *typedArray, *dataView:
		return true
	}
	return false
}

// Buffer returns the ArrayBuffer or SharedArrayBuffer of a typed array or
// DataView, or nil.
func (o *Object) Buffer() *Object {
	switch d := o.internal().(type) {
	case *typedArray:
		return d.buf
	case *dataView:
		return d.buf
	}
	return nil
}

// Class returns the host class of a host object, or nil.
func (o *Object) Class() *Class { return o.hclass() }

// Host returns the host slot of a host object (nil for other objects).
func (o *Object) Host() any {
	if o.hclass() == nil {
		return nil
	}
	return o.internal()
}

// SetHost replaces the host slot of a host object.
// SetCodeLike marks o as code-like: eval(o) evaluates ToString(o), as V8
// does for objects of a template marked with SetCodeLike (TrustedScript).
func (o *Object) SetCodeLike() { o.flags |= objCodeLike }

func (o *Object) SetHost(v any) {
	if o.hclass() != nil {
		o.extend().internal = v
	}
}

// ClassName returns a short description of the object's kind ("Object",
// "Array", "Function", the host class name, ...).
func (o *Object) ClassName() string {
	if o.hclass() != nil {
		return o.hclass().spec.Name
	}
	switch o.class {
	case classArray:
		return "Array"
	case classFunction, classBoundFunction:
		return "Function"
	case classError:
		return "Error"
	case classBoolean:
		return "Boolean"
	case classNumber:
		return "Number"
	case classString:
		return "String"
	case classSymbol:
		return "Symbol"
	case classBigInt:
		return "BigInt"
	case classDate:
		return "Date"
	case classRegExp:
		return "RegExp"
	case classArguments:
		return "Arguments"
	case classMap:
		return "Map"
	case classSet:
		return "Set"
	case classWeakMap:
		return "WeakMap"
	case classWeakSet:
		return "WeakSet"
	case classPromise:
		return "Promise"
	case classProxy:
		return "Proxy"
	case classArrayBuffer:
		return "ArrayBuffer"
	case classSharedArrayBuffer:
		return "SharedArrayBuffer"
	case classTypedArray:
		return taNames[o.internal().(*typedArray).kind]
	case classDataView:
		return "DataView"
	}
	return "Object"
}

// PromiseState describes a promise.
type PromiseState int

// Promise states.
const (
	PromisePending   PromiseState = promisePending
	PromiseFulfilled PromiseState = promiseFulfilled
	PromiseRejected  PromiseState = promiseRejected
)

// IsPromise reports whether o is a promise.
func (o *Object) IsPromise() bool { return promiseOf(o) != nil }

// PromiseState returns the state and result of a promise (Pending and
// undefined for non-promises).
func (o *Object) PromiseState() (PromiseState, Value) {
	pd := promiseOf(o)
	if pd == nil {
		return PromisePending, Undefined
	}
	return PromiseState(pd.state), pd.result
}

// MarkHandled marks a promise as handled (no rejection tracking).
func (o *Object) MarkHandled() {
	if pd := promiseOf(o); pd != nil {
		pd.isHandled = true
	}
}

// Bytes returns the bytes viewed by an ArrayBuffer, SharedArrayBuffer,
// typed array or DataView. Mutable buffers alias the original memory.
// Immutable buffers return a copy. Detached and out-of-bounds views return
// nil. ok is false for other objects.
func (o *Object) Bytes() (b []byte, ok bool) {
	r := o.shape.rt
	switch d := o.internal().(type) {
	case *arrayBuffer:
		return d.exposedBytes(d.data), true
	case *typedArray:
		ab := d.ab()
		if ab.detached || d.isOutOfBounds(r) {
			return nil, true
		}
		return ab.exposedBytes(ab.data[d.offset : d.offset+d.byteLength(r)]), true
	case *dataView:
		ab := d.ab()
		if ab.detached {
			return nil, true
		}
		n := d.length
		if d.tracking {
			n = len(ab.data) - d.offset
		}
		if d.offset+n > len(ab.data) || n < 0 {
			return nil, true
		}
		return ab.exposedBytes(ab.data[d.offset : d.offset+n]), true
	}
	return nil, false
}

// Export converts an array to []Value (a copy); other objects return nil.
func (o *Object) Elements() ([]Value, error) {
	if a := o.dense(); a != nil {
		out := make([]Value, len(a.arr))
		for i, v := range a.arr {
			if v.isEmpty() {
				v = Undefined
			}
			out[i] = v
		}
		return out, nil
	}
	n, err := o.Len()
	if err != nil {
		return nil, err
	}
	out := make([]Value, n)
	for i := range out {
		if out[i], err = o.GetIndex(i); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AppendNumbers appends the elements of an array of nothing but numbers to
// dst; ok is false for anything else.
func (o *Object) AppendNumbers(dst []float64) (_ []float64, ok bool) {
	a := o.dense()
	if a == nil || o.class != classArray {
		return dst, false
	}
	n := len(dst)
	dst = slices.Grow(dst, len(a.arr))
	for _, v := range a.arr {
		if !v.IsNumber() {
			return dst[:n], false
		}
		dst = append(dst, v.num())
	}
	return dst, true
}

// SetEnumerable sets the enumerable attribute of each own property of o
// to what want returns for it, given its key (a symbol as "@" and its
// description), its current attribute and, for a data property already
// built, its value (Undefined otherwise). It serves host setup: WebIDL
// makes the members of a [Global] interface enumerable own properties of
// the global object, and its interface objects not. An object that is not
// in dictionary mode keeps a shared shape.
func (o *Object) SetEnumerable(want func(key string, v Value, enumerable bool) bool) {
	r := o.shape.rt
	o.compact()
	var flags []propFlags
	for i, e := range o.shape.entries {
		if e.key.isIndex() {
			continue
		}
		v := Undefined
		if e.flags&propAccessor == 0 && !o.slots[i].isLazy() {
			v = o.slots[i]
		}
		cur := e.flags&propEnumerable != 0
		if want(r.ownKeyName(e.key), v, cur) == cur {
			continue
		}
		if flags == nil {
			flags = make([]propFlags, len(o.shape.entries))
			for j, e := range o.shape.entries {
				flags[j] = e.flags
			}
		}
		flags[i] ^= propEnumerable
	}
	if flags == nil {
		return
	}
	if o.shape.dict {
		o.dictChanged()
		for i := range flags {
			o.shape.entries[i].flags = flags[i]
		}
	} else {
		s := r.rootOf(o)
		for i, e := range o.shape.entries {
			s = s.withProp(e.key, flags[i])
		}
		o.shape = s
	}
	r.protoChanged(o)
}

// KeyShape is the shape Conform gives an own property: its place among
// the object's keys, whether it is enumerable and, for a method (a data
// property holding a function), the function's length; a constructor's
// own "length" takes Length as its value. Length -1 keeps the length.
type KeyShape struct {
	Rank   int
	Enum   bool
	Length int
}

// Conform gives o's own properties the shape lookup reports for them, in
// one pass: their order (by Rank; keys lookup does not know follow in
// their order, index keys stay first and symbols last), enumerable
// attributes and method lengths. For keys lookup does not know, enum, if
// not nil, decides the attribute of string keys. Keys are named as for
// SortOwn. It serves host setup, like SortOwn and SetEnumerable; a
// changed object is left in dictionary mode.
func (o *Object) Conform(lookup func(key string) (KeyShape, bool), enum func(key string, v Value, enumerable bool) bool) {
	r := o.shape.rt
	o.compact()
	old := o.shape
	n := len(old.entries)
	items := r.conformBuf[:0]
	changed := false
	for i, e := range old.entries {
		it := conformItem{idx: i, flags: e.flags}
		if !e.key.isIndex() {
			it.class = 1
			if r.atoms.isSymbol(e.key) {
				it.class = 2
			}
			name := r.ownKeyName(e.key)
			v := Undefined
			if e.flags&propAccessor == 0 && !o.slots[i].isLazy() {
				v = o.slots[i]
			}
			cur := e.flags&propEnumerable != 0
			if ks, ok := lookup(name); !ok {
				it.rank = n + i
				if enum != nil && it.class == 1 && enum(name, v, cur) != cur {
					it.flags ^= propEnumerable
					changed = true
				}
			} else {
				it.rank = ks.Rank
				if ks.Enum != cur {
					it.flags ^= propEnumerable
					changed = true
				}
				if ks.Length >= 0 {
					conformLength(o, i, e.key, v, ks.Length)
				}
			}
		}
		items = append(items, it)
	}
	r.conformBuf = items
	slices.SortStableFunc(items, func(a, b conformItem) int {
		if a.class != b.class {
			return a.class - b.class
		}
		return a.rank - b.rank
	})
	for i := range items {
		if items[i].idx != i {
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	entries := make([]shapeEntry, n, n+4)
	slots := make([]Value, len(o.slots))
	copy(slots, o.slots)
	for i, it := range items {
		entries[i] = shapeEntry{old.entries[it.idx].key, it.flags}
		slots[i] = o.slots[it.idx]
	}
	o.shape = &Shape{rt: r, dict: true, hasIndex: old.hasIndex, hasIter: old.hasIter, entries: entries}
	o.slots = slots
	r.protoChanged(o)
}

// conformItem is an own property as Conform sorts it.
type conformItem struct {
	class, rank, idx int
	flags            propFlags
}

// conformLength gives the method held by o's own data property key (v,
// stored in slot) the length n; a constructor's own "length" takes n as
// its value.
func conformLength(o *Object, i int, key Atom, v Value, n int) {
	if key == atomLength && o.flags&objCallable != 0 && v.IsNumber() {
		o.own()
		o.slots[i] = Int(int64(n))
		return
	}
	if !v.IsObject() || v.obj().flags&objCallable == 0 {
		return
	}
	f := v.obj()
	if j := f.shape.find(atomLength); j >= 0 && f.shape.entries[j].flags&propAccessor == 0 &&
		f.slots[j].IsNumber() && f.slots[j].num() != float64(n) {
		f.own()
		f.slots[j] = Int(int64(n))
	}
}

// ownKeyName is key as SortOwn and SetEnumerable name it: a symbol as "@"
// and its description.
func (r *Runtime) ownKeyName(key Atom) string {
	if r.atoms.isSymbol(key) {
		if s := r.atoms.entry(key).sym; s != nil && s.desc != nil {
			return "@" + s.desc.String()
		}
		return "@"
	}
	return r.atoms.goString(key)
}

// OwnData returns the value of o's own data property name (building a
// lazy builtin if it is one); ok is false for an accessor or a missing
// property. It runs no script.
func (o *Object) OwnData(name string) (v Value, ok bool) {
	return o.OwnDataAtom(o.shape.rt.atoms.internGo(name))
}

// OwnDataAtom is OwnData for a key given as an atom (a symbol's too).
func (o *Object) OwnDataAtom(key Atom) (v Value, ok bool) {
	r := o.shape.rt
	i := o.shape.find(key)
	if i < 0 || o.shape.entries[i].flags&propAccessor != 0 {
		return Undefined, false
	}
	if v, i = r.resolveSlot(o, key, i); i < 0 {
		return Undefined, false
	}
	return v, true
}

// SortOwn reorders o's own properties by rank (stable; lower first), which
// [[OwnPropertyKeys]] and so Object.keys follow. Index keys stay first and
// symbols last, as the ordinary order has them; symbols are ranked among
// themselves by "@" and their description ("@Symbol.iterator"). It serves
// host setup, giving objects their members in the order a browser defines
// them. An object that is not in dictionary mode keeps a shared shape.
func (o *Object) SortOwn(rank func(key string) int) {
	r := o.shape.rt
	o.compact()
	n := len(o.shape.entries)
	type sortKey struct{ class, rank int }
	keys := make([]sortKey, n)
	perm := make([]int, n)
	for i, e := range o.shape.entries {
		perm[i] = i
		switch {
		case e.key.isIndex():
			keys[i] = sortKey{0, 0}
		case r.atoms.isSymbol(e.key):
			keys[i] = sortKey{2, rank(r.ownKeyName(e.key))}
		default:
			keys[i] = sortKey{1, rank(r.atoms.goString(e.key))}
		}
	}
	sort.SliceStable(perm, func(a, b int) bool {
		ka, kb := keys[perm[a]], keys[perm[b]]
		if ka.class != kb.class {
			return ka.class < kb.class
		}
		return ka.rank < kb.rank
	})
	moved := false
	for i, j := range perm {
		if i != j {
			moved = true
			break
		}
	}
	if !moved {
		return
	}
	old := o.shape
	slots := make([]Value, len(o.slots))
	copy(slots, o.slots)
	for i, j := range perm {
		slots[i] = o.slots[j]
	}
	if old.dict {
		entries := make([]shapeEntry, n, cap(old.entries))
		for i, j := range perm {
			entries[i] = old.entries[j]
		}
		o.dictChanged()
		s := o.shape
		s.entries, s.index = entries, nil
	} else {
		s := r.rootOf(o)
		for _, j := range perm {
			s = s.withProp(old.entries[j].key, old.entries[j].flags)
		}
		o.shape = s
	}
	o.slots = slots
	r.protoChanged(o)
}
