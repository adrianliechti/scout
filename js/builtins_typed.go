package js

import (
	"encoding/binary"
	"math"
	"math/big"
	"slices"
	"sort"
)

// ArrayBuffer (§25.1), SharedArrayBuffer (§25.2), DataView (§25.3) and
// TypedArray objects (§23.2).

type arrayBuffer struct {
	data      []byte
	maxLen    int
	owner     any // keeps a host-managed mapping alive until detachment
	detached  bool
	resizable bool
	shared    bool
	immutable bool
}

func (ab *arrayBuffer) requireWritable(r *Runtime) {
	if ab.immutable {
		panic(r.newTypeError("ArrayBuffer is immutable"))
	}
}

type taKind uint8

const (
	taInt8 taKind = iota
	taUint8
	taUint8C
	taInt16
	taUint16
	taInt32
	taUint32
	taFloat16
	taFloat32
	taFloat64
	taBigInt64
	taBigUint64
	numTypedArrayKinds
)

var taNames = [numTypedArrayKinds]string{"Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array",
	"Int32Array", "Uint32Array", "Float16Array", "Float32Array", "Float64Array", "BigInt64Array", "BigUint64Array"}
var taSizes = [numTypedArrayKinds]int{1, 1, 1, 2, 2, 4, 4, 2, 4, 8, 8, 8}

func (k taKind) isBigInt() bool { return k == taBigInt64 || k == taBigUint64 }

// copiesFrom says whether the elements of kind from become those of kind k
// by copying their bytes: they are of the same kind, or integers of the same
// size, which wrap around.
func (k taKind) copiesFrom(from taKind) bool {
	switch {
	case k == from:
		return true
	case k == taUint8C:
		return from == taUint8
	case k == taFloat16 || k == taFloat32 || k == taFloat64 || from == taFloat16 || from == taFloat32 || from == taFloat64:
		return false
	}
	return taSizes[k] == taSizes[from]
}

type typedArray struct {
	buf      *Object // ArrayBuffer object
	kind     taKind
	offset   int
	fixedLen int // element length when not length-tracking
	tracking bool

	// store is buf's, and plain how many elements it has as long as it has
	// any data: 0 if the buffer can be resized. (For compiled code.)
	store *arrayBuffer
	plain int
}

func (ta *typedArray) ab() *arrayBuffer { return ta.buf.internal().(*arrayBuffer) }

// IsTypedArrayFixedLength: even a fixed-size view can lose and regain
// its indices on a shrinkable buffer. Shared buffers can only grow.
func (ta *typedArray) isFixedLength() bool {
	ab := ta.ab()
	return !ta.tracking && (!ab.resizable || ab.shared)
}

// isOutOfBounds implements §10.4.5.12 IsTypedArrayOutOfBounds.
func (ta *typedArray) isOutOfBounds(r *Runtime) bool {
	ab := ta.ab()
	if ab.detached {
		return true
	}
	bl := len(ab.data)
	if ta.offset > bl {
		return true
	}
	if !ta.tracking && ta.offset+ta.fixedLen*taSizes[ta.kind] > bl {
		return true
	}
	return false
}

// length implements TypedArrayLength (0 when out of bounds).
func (ta *typedArray) length(r *Runtime) int {
	if ta.isOutOfBounds(r) {
		return 0
	}
	if ta.tracking {
		return (len(ta.ab().data) - ta.offset) / taSizes[ta.kind]
	}
	return ta.fixedLen
}

func (ta *typedArray) byteLength(r *Runtime) int { return ta.length(r) * taSizes[ta.kind] }

// rawGet reads element i (assumed in bounds).
func (r *Runtime) taRawGet(ta *typedArray, i int) Value {
	b := ta.ab().data[ta.offset:]
	switch ta.kind {
	case taInt8:
		return Number(float64(int8(b[i])))
	case taUint8, taUint8C:
		return Number(float64(b[i]))
	case taInt16:
		return Number(float64(int16(binary.LittleEndian.Uint16(b[2*i:]))))
	case taUint16:
		return Number(float64(binary.LittleEndian.Uint16(b[2*i:])))
	case taInt32:
		return Number(float64(int32(binary.LittleEndian.Uint32(b[4*i:]))))
	case taUint32:
		return Number(float64(binary.LittleEndian.Uint32(b[4*i:])))
	case taFloat32:
		return Number(float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))))
	case taFloat64:
		return Number(math.Float64frombits(binary.LittleEndian.Uint64(b[8*i:])))
	}
	return rawBytesToValue(b[i*taSizes[ta.kind]:], ta.kind, true)
}

func rawBytesToValue(b []byte, kind taKind, little bool) Value {
	var bo binary.ByteOrder = binary.LittleEndian
	if !little {
		bo = binary.BigEndian
	}
	switch kind {
	case taInt8:
		return Number(float64(int8(b[0])))
	case taUint8, taUint8C:
		return Number(float64(b[0]))
	case taInt16:
		return Number(float64(int16(bo.Uint16(b))))
	case taUint16:
		return Number(float64(bo.Uint16(b)))
	case taInt32:
		return Number(float64(int32(bo.Uint32(b))))
	case taUint32:
		return Number(float64(bo.Uint32(b)))
	case taFloat16:
		return Number(float16ToFloat64(bo.Uint16(b)))
	case taFloat32:
		return Number(float64(math.Float32frombits(bo.Uint32(b))))
	case taFloat64:
		return Number(math.Float64frombits(bo.Uint64(b)))
	case taBigInt64:
		return bigVal(big.NewInt(int64(bo.Uint64(b))))
	case taBigUint64:
		return bigVal(new(big.Int).SetUint64(bo.Uint64(b)))
	}
	return Undefined
}

// numericToRawBytes converts an already-converted numeric value.
func numericToRawBytes(b []byte, kind taKind, v Value, little bool) {
	var bo binary.ByteOrder = binary.LittleEndian
	if !little {
		bo = binary.BigEndian
	}
	if kind.isBigInt() {
		bi := v.big()
		m := new(big.Int).And(bi, new(big.Int).SetUint64(math.MaxUint64))
		bo.PutUint64(b, m.Uint64())
		return
	}
	n := v.num()
	switch kind {
	case taInt8, taUint8:
		b[0] = byte(toUint32f(n))
	case taUint8C:
		var c byte
		switch {
		case math.IsNaN(n) || n <= 0:
			c = 0
		case n >= 255:
			c = 255
		default:
			c = byte(math.RoundToEven(n))
		}
		b[0] = c
	case taInt16, taUint16:
		bo.PutUint16(b, uint16(toUint32f(n)))
	case taInt32, taUint32:
		bo.PutUint32(b, toUint32f(n))
	case taFloat16:
		bo.PutUint16(b, float64ToFloat16(n))
	case taFloat32:
		bo.PutUint32(b, math.Float32bits(float32(n)))
	case taFloat64:
		bo.PutUint64(b, math.Float64bits(n))
	}
}

// toNumericForKind converts v per the element type (ToBigInt or ToNumber).
func (r *Runtime) toNumericForKind(kind taKind, v Value) Value {
	if kind.isBigInt() {
		return bigVal(r.toBigInt(v))
	}
	if v.IsNumber() {
		return v
	}
	return Number(r.toNumber(v))
}

func (r *Runtime) taSet(ta *typedArray, i int, num Value) {
	ab := ta.ab()
	if ab.immutable {
		return
	}
	b := ab.data[ta.offset:]
	switch ta.kind {
	case taInt8, taUint8:
		b[i] = byte(toUint32f(num.num()))
	case taInt16, taUint16:
		binary.LittleEndian.PutUint16(b[2*i:], uint16(toUint32f(num.num())))
	case taInt32, taUint32:
		binary.LittleEndian.PutUint32(b[4*i:], toUint32f(num.num()))
	case taFloat32:
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(float32(num.num())))
	case taFloat64:
		binary.LittleEndian.PutUint64(b[8*i:], math.Float64bits(num.num()))
	default:
		numericToRawBytes(b[i*taSizes[ta.kind]:], ta.kind, num, true)
	}
}

// typedArrayGetNumeric is the fast path for ta[number].
func (r *Runtime) typedArrayGetNumeric(o *Object, n float64) (Value, bool) {
	ta := o.internal().(*typedArray)
	i := int(n)
	if float64(i) != n || i < 0 {
		return Undefined, false
	}
	if i >= ta.length(r) {
		return Undefined, true
	}
	return r.taRawGet(ta, i), true
}

// typedArraySetNumeric is the fast path for ta[number] = v.
func (r *Runtime) typedArraySetNumeric(o *Object, n float64, v Value) bool {
	ta := o.internal().(*typedArray)
	if ta.store.immutable {
		return false // let [[Set]] report the failed write before coercing v
	}
	i := int(n)
	if float64(i) != n || i < 0 {
		return false
	}
	num := r.toNumericForKind(ta.kind, v)
	if i < ta.length(r) {
		r.taSet(ta, i, num)
	}
	return true
}

// typedArrayExotic implements §10.4.5 TypedArray exotic objects.
type typedArrayExotic struct{ baseExotic }

func (r *Runtime) taIndex(o *Object, key Atom) (float64, bool) {
	return r.canonicalNumericIndexString(key)
}

func (r *Runtime) isValidIntegerIndex(ta *typedArray, idx float64) bool {
	if ta.ab().detached {
		return false
	}
	if idx != math.Trunc(idx) || (idx == 0 && math.Signbit(idx)) {
		return false
	}
	return idx >= 0 && idx < float64(ta.length(r))
}

func (typedArrayExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	if idx, ok := r.taIndex(o, key); ok {
		ta := o.internal().(*typedArray)
		if !r.isValidIntegerIndex(ta, idx) {
			return PropertyDescriptor{}, false
		}
		flags := propFlags(propDefault)
		if ta.store.immutable {
			flags = propEnumerable
		}
		return dataDesc(r.taRawGet(ta, int(idx)), flags), true
	}
	return r.ordinaryGetOwnProperty(o, key)
}

func (typedArrayExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	if idx, ok := r.taIndex(o, key); ok {
		return r.isValidIntegerIndex(o.internal().(*typedArray), idx)
	}
	return r.ordinaryHasProperty(o, key)
}

func (typedArrayExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	if idx, ok := r.taIndex(o, key); ok {
		ta := o.internal().(*typedArray)
		if !r.isValidIntegerIndex(ta, idx) {
			return false
		}
		if ta.store.immutable {
			cur := dataDesc(r.taRawGet(ta, int(idx)), propEnumerable)
			return r.validateAndApplyPropertyDescriptor(nil, key, false, d, cur, true)
		}
		if d.HasConfigurable && !d.Configurable || d.HasEnumerable && !d.Enumerable || d.isAccessor() || d.HasWritable && !d.Writable {
			return false
		}
		if d.HasValue {
			num := r.toNumericForKind(ta.kind, d.Value)
			if r.isValidIntegerIndex(ta, idx) {
				r.taSet(ta, int(idx), num)
			}
		}
		return true
	}
	return r.ordinaryDefineOwnProperty(o, key, d)
}

func (typedArrayExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	if idx, ok := r.taIndex(o, key); ok {
		ta := o.internal().(*typedArray)
		if !r.isValidIntegerIndex(ta, idx) {
			return Undefined
		}
		return r.taRawGet(ta, int(idx))
	}
	return r.ordinaryGet(o, key, receiver)
}

func (typedArrayExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	if idx, ok := r.taIndex(o, key); ok {
		ta := o.internal().(*typedArray)
		if ta.store.immutable {
			return false
		}
		if receiver.IsObject() && receiver.obj() == o {
			num := r.toNumericForKind(ta.kind, v)
			if r.isValidIntegerIndex(ta, idx) {
				r.taSet(ta, int(idx), num)
			}
			return true
		}
		if !r.isValidIntegerIndex(ta, idx) {
			return true
		}
	}
	return r.ordinarySet(o, key, v, receiver)
}

func (typedArrayExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	if idx, ok := r.taIndex(o, key); ok {
		return !r.isValidIntegerIndex(o.internal().(*typedArray), idx)
	}
	return r.ordinaryDelete(o, key)
}

func (typedArrayExotic) ownKeys(r *Runtime, o *Object) []Atom {
	ta := o.internal().(*typedArray)
	n := ta.length(r)
	keys := make([]Atom, 0, n+len(o.shape.entries))
	for i := 0; i < n; i++ {
		keys = append(keys, r.keyOf(int64(i)))
	}
	keys = append(keys, r.ordinaryOwnPropertyKeys(o)...)
	return keys
}

// ---------------------------------------------------------------------------

func (r *Runtime) thisArrayBuffer(v Value, method string, shared bool) (*Object, *arrayBuffer) {
	if v.IsObject() {
		if ab, ok := v.obj().internal().(*arrayBuffer); ok && ab.shared == shared {
			return v.obj(), ab
		}
	}
	name := "ArrayBuffer"
	if shared {
		name = "SharedArrayBuffer"
	}
	panic(r.newTypeError("%s.prototype.%s called on incompatible receiver", name, method))
}

func (r *Runtime) allocateArrayBuffer(nt *Object, n int64, maxLen int64, shared bool) *Object {
	proto := r.arrayBufferProto
	class := classArrayBuffer
	if shared {
		proto = r.sharedArrayBufferProto
		class = classSharedArrayBuffer
	}
	if maxLen >= 0 && n > maxLen {
		panic(r.newRangeError("invalid array buffer length"))
	}
	o := r.ordinaryCreateFromConstructor(nt, proto, class)
	if n > 1<<31 || maxLen > 1<<31 {
		panic(r.newRangeError("invalid array buffer length"))
	}
	ab := &arrayBuffer{shared: shared}
	if shared { // (others have it too, so that it can't move: growShared)
		ab.data = make([]byte, n, max(n, maxLen))
	} else {
		ab.data = make([]byte, n)
	}
	if maxLen >= 0 {
		ab.resizable = true
		ab.maxLen = int(maxLen)
	}
	o.extend().internal = ab
	return o
}

// NewArrayBufferObject wraps bytes in a new ArrayBuffer (no copy).
func (r *Runtime) newArrayBuffer(data []byte) *Object {
	o := r.newObjectProto(r.arrayBufferProto, classArrayBuffer)
	o.extend().internal = &arrayBuffer{data: data}
	return o
}

func (r *Runtime) getMaxByteLengthOption(opts Value) int64 {
	if !opts.IsObject() {
		return -1
	}
	m := r.get(opts.obj(), r.atoms.internGo("maxByteLength"), opts)
	if m.IsUndefined() {
		return -1
	}
	return r.toIndex(m)
}

func (r *Runtime) initTypedArrays() {
	defer r.initAtomics()
	// ArrayBuffer
	abp := r.newObjectProto(r.objectProto, classObject)
	r.arrayBufferProto = abp
	abc := r.newNativeCtor("ArrayBuffer", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		n := r.toIndexMsg(arg(args, 0), "Invalid array buffer length")
		maxLen := r.getMaxByteLengthOption(arg(args, 1))
		return objVal(r.allocateArrayBuffer(nt, n, maxLen, false))
	}, abp)
	r.arrayBufferCtor = abc
	r.defineGlobalBuiltin(r.atoms.internGo("ArrayBuffer"), objVal(abc))
	r.defineSpecies(abc)
	r.setOwn(abp, symToStringTag, StringValue("ArrayBuffer"), propConfigurable)
	r.defineFunc(abc, "isView", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.IsObject() && (v.obj().class == classTypedArray || v.obj().class == classDataView))
	})
	r.defineGetter(abp, r.atoms.internGo("byteLength"), "byteLength", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "byteLength", false)
		if ab.detached {
			return Number(0)
		}
		return Number(float64(len(ab.data)))
	}, nil)
	r.defineGetter(abp, r.atoms.internGo("maxByteLength"), "maxByteLength", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "maxByteLength", false)
		if ab.detached {
			return Number(0)
		}
		if ab.resizable {
			return Number(float64(ab.maxLen))
		}
		return Number(float64(len(ab.data)))
	}, nil)
	r.defineGetter(abp, r.atoms.internGo("resizable"), "resizable", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "resizable", false)
		return Bool(ab.resizable)
	}, nil)
	r.defineGetter(abp, r.atoms.internGo("detached"), "detached", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "detached", false)
		return Bool(ab.detached)
	}, nil)
	r.defineGetter(abp, r.atoms.internGo("immutable"), "immutable", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "immutable", false)
		return Bool(ab.immutable)
	}, nil)
	r.defineFunc(abp, "resize", 1, func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "resize", false)
		if !ab.resizable {
			panic(r.newTypeError("ArrayBuffer is not resizable"))
		}
		n := r.toIndex(arg(args, 0))
		if ab.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		if n > int64(ab.maxLen) {
			panic(r.newRangeError("invalid array buffer length"))
		}
		ab.data = resizeBytes(ab.data, int(n))
		return Undefined
	})
	slice := func(shared bool) nativeFn {
		return func(r *Runtime, this Value, args []Value) Value {
			o, ab := r.thisArrayBuffer(this, "slice", shared)
			if ab.detached {
				panic(r.newTypeError("ArrayBuffer is detached"))
			}
			n := int64(len(ab.data))
			first := relIndex(r, arg(args, 0), n, 0)
			final := relIndex(r, arg(args, 1), n, n)
			newLen := max(final-first, 0)
			def := r.arrayBufferCtor
			if shared {
				def = r.sharedArrayBufferCtor
			}
			c := r.speciesConstructor(o, def)
			nv := r.construct(c, []Value{Number(float64(newLen))}, nil)
			if !nv.IsObject() {
				panic(r.newTypeError("species constructor did not return an ArrayBuffer"))
			}
			nab, ok := nv.obj().internal().(*arrayBuffer)
			if !ok || nab.shared != shared {
				panic(r.newTypeError("species constructor did not return an ArrayBuffer"))
			}
			nab.requireWritable(r)
			if nab.detached {
				panic(r.newTypeError("ArrayBuffer is detached"))
			}
			if nv.obj() == o {
				panic(r.newTypeError("species constructor returned the same buffer"))
			}
			if int64(len(nab.data)) < newLen {
				panic(r.newTypeError("new ArrayBuffer is too small"))
			}
			if ab.detached {
				panic(r.newTypeError("ArrayBuffer is detached"))
			}
			cur := int64(len(ab.data))
			if first < cur {
				end := min(final, cur)
				if end > first {
					copy(nab.data, ab.data[first:end])
				}
			}
			return nv
		}
	}
	r.defineFunc(abp, "slice", 2, slice(false))
	transfer := func(name string, fixed, immutable bool) {
		r.defineFunc(abp, name, 0, func(r *Runtime, this Value, args []Value) Value {
			_, ab := r.thisArrayBuffer(this, name, false)
			var n int64
			if a := arg(args, 0); a.IsUndefined() {
				n = int64(len(ab.data))
			} else {
				n = r.toIndex(a)
			}
			if ab.detached {
				panic(r.newTypeError("ArrayBuffer is detached"))
			}
			ab.requireWritable(r)
			if ab.owner != nil {
				panic(r.newTypeError("ArrayBuffer cannot be transferred"))
			}
			var maxLen int64 = -1
			if ab.resizable && !fixed {
				maxLen = int64(ab.maxLen)
			}
			if maxLen >= 0 && n > maxLen || n > 1<<31 {
				panic(r.newRangeError("invalid array buffer length"))
			}
			no := r.allocateArrayBuffer(r.arrayBufferCtor, 0, maxLen, false)
			nab := no.internal().(*arrayBuffer)
			if immutable {
				// The host may still hold a writable slice of the old bytes.
				nab.data = make([]byte, int(n))
				copy(nab.data, ab.data)
				nab.immutable = true
			} else {
				nab.data = resizeBytes(ab.data, int(n))
			}
			ab.data = nil
			ab.detached = true
			return objVal(no)
		})
	}
	transfer("transfer", false, false)
	transfer("transferToFixedLength", true, false)
	transfer("transferToImmutable", true, true)
	r.defineFunc(abp, "sliceToImmutable", 2, func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "sliceToImmutable", false)
		if ab.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		n := int64(len(ab.data))
		first := relIndex(r, arg(args, 0), n, 0)
		final := relIndex(r, arg(args, 1), n, n)
		if ab.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		if final > int64(len(ab.data)) {
			panic(r.newRangeError("ArrayBuffer was resized below the end of the slice"))
		}
		data := slices.Clone(ab.data[min(first, final):final])
		no := r.newArrayBuffer(data)
		no.internal().(*arrayBuffer).immutable = true
		return objVal(no)
	})

	// SharedArrayBuffer
	sabp := r.newObjectProto(r.objectProto, classObject)
	r.sharedArrayBufferProto = sabp
	sabc := r.newNativeCtor("SharedArrayBuffer", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		n := r.toIndexMsg(arg(args, 0), "Invalid array buffer length")
		maxLen := r.getMaxByteLengthOption(arg(args, 1))
		return objVal(r.allocateArrayBuffer(nt, n, maxLen, true))
	}, sabp)
	r.sharedArrayBufferCtor = sabc
	r.defineGlobalBuiltin(r.atoms.internGo("SharedArrayBuffer"), objVal(sabc))
	r.defineSpecies(sabc)
	r.setOwn(sabp, symToStringTag, StringValue("SharedArrayBuffer"), propConfigurable)
	r.defineGetter(sabp, r.atoms.internGo("byteLength"), "byteLength", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "byteLength", true)
		return Number(float64(len(ab.data)))
	}, nil)
	r.defineGetter(sabp, r.atoms.internGo("growable"), "growable", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "growable", true)
		return Bool(ab.resizable)
	}, nil)
	r.defineGetter(sabp, r.atoms.internGo("maxByteLength"), "maxByteLength", func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "maxByteLength", true)
		if ab.resizable {
			return Number(float64(ab.maxLen))
		}
		return Number(float64(len(ab.data)))
	}, nil)
	r.defineFunc(sabp, "grow", 1, func(r *Runtime, this Value, args []Value) Value {
		_, ab := r.thisArrayBuffer(this, "grow", true)
		if !ab.resizable {
			panic(r.newTypeError("SharedArrayBuffer is not growable"))
		}
		n := r.toIndex(arg(args, 0))
		if n > int64(ab.maxLen) || !ab.growShared(int(n)) {
			panic(r.newRangeError("invalid array buffer length"))
		}
		return Undefined
	})
	r.defineFunc(sabp, "slice", 2, slice(true))

	r.initTypedArrayCtors()
	r.initDataView()
}

func resizeBytes(b []byte, n int) []byte {
	if n <= cap(b) {
		old := len(b)
		b = b[:n]
		for i := old; i < n; i++ {
			b[i] = 0
		}
		return b
	}
	nb := make([]byte, n)
	copy(nb, b)
	return nb
}

// ---------------------------------------------------------------------------
// %TypedArray%

func (r *Runtime) thisTA(v Value, method string) (*Object, *typedArray) {
	if v.IsObject() {
		if ta, ok := v.obj().internal().(*typedArray); ok {
			return v.obj(), ta
		}
	}
	panic(r.newTypeError("this is not a typed array."))
}

// validateTypedArray implements §23.2.4.4 ValidateTypedArray.
func (r *Runtime) validateTA(v Value, method string) (*Object, *typedArray, int) {
	o, ta := r.thisTA(v, method)
	if ta.isOutOfBounds(r) {
		panic(r.newTypeError("TypedArray is detached or out of bounds"))
	}
	return o, ta, ta.length(r)
}

func (r *Runtime) newTypedArrayObject(kind taKind, proto *Object, buf *Object, offset, length int, tracking bool) *Object {
	to := &typedObject{ta: typedArray{buf: buf, kind: kind, offset: offset, fixedLen: length, tracking: tracking, store: buf.internal().(*arrayBuffer)}}
	ta := &to.ta
	if !tracking && !ta.store.resizable && !ta.store.immutable && !ta.isOutOfBounds(r) {
		ta.plain = length
	}
	to.x = objExt{exotic: typedArrayExotic{}, internal: ta}
	to.Object = Object{shape: r.typedRoot, proto: proto, class: classTypedArray, flags: objExtensible | objExotic, ext: &to.x}
	return &to.Object
}

// typedObject packs a typed array object with its data.
type typedObject struct {
	extObject
	ta typedArray
}

// allocateTypedArray creates a typed array with a fresh buffer.
func (r *Runtime) allocateTypedArray(kind taKind, nt *Object, n int64) *Object {
	proto := r.getPrototypeFromConstructor(nt, r.typedArrayProtos[kind])
	if n*int64(taSizes[kind]) > 1<<31 {
		panic(r.newRangeError("invalid typed array length"))
	}
	buf := r.allocateArrayBuffer(r.arrayBufferCtor, n*int64(taSizes[kind]), -1, false)
	return r.newTypedArrayObject(kind, proto, buf, 0, int(n), false)
}

// typedArrayCreate implements §23.2.4.2 TypedArrayCreateFromConstructor.
func (r *Runtime) typedArrayCreate(ctor *Object, args []Value, write bool) (*Object, *typedArray) {
	nv := r.construct(ctor, args, nil)
	o, ta, n := r.validateTA(nv, "constructor")
	if write {
		ta.store.requireWritable(r)
	}
	if len(args) == 1 && args[0].IsNumber() {
		if float64(n) < args[0].num() {
			panic(r.newTypeError("TypedArray species constructor returned a too short array"))
		}
	}
	return o, ta
}

// typedArraySpeciesCreate implements §23.2.4.1.
func (r *Runtime) typedArraySpeciesCreate(exemplar *Object, args []Value) (*Object, *typedArray) {
	ta := exemplar.internal().(*typedArray)
	def := r.typedArrayCtors[ta.kind]
	c := r.speciesConstructor(exemplar, def)
	o, nta := r.typedArrayCreate(c, args, true)
	if nta.kind.isBigInt() != ta.kind.isBigInt() {
		panic(r.newTypeError("TypedArray species constructor returned an incompatible array"))
	}
	return o, nta
}

func (r *Runtime) initTypedArrayCtors() {
	tap := r.newObjectProto(r.objectProto, classObject)
	r.typedArrayProto = tap
	tac := r.newNativeCtor("TypedArray", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		panic(r.newTypeError("Abstract class TypedArray cannot be called directly"))
	}, tap)
	r.typedArrayCtor = tac
	r.defineSpecies(tac)
	r.defineFunc(tac, "from", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.isConstructor() {
			panic(r.newTypeError("TypedArray.from: this is not a constructor"))
		}
		src := arg(args, 0)
		mapFn := arg(args, 1)
		thisArg := arg(args, 2)
		mapping := !mapFn.IsUndefined()
		if mapping && !mapFn.isCallable() {
			panic(r.newTypeError("TypedArray.from: mapFn is not a function"))
		}
		// Iterators are exhausted before construction. Array-like inputs
		// are read lazily, after verifying that the destination is writable.
		var vals []Value
		var from *Object
		var n int64
		if using := r.getMethod(src, symIterator); !using.IsUndefined() {
			r.forEachIter(r.getIteratorFromMethod(src, using), func(v Value) { vals = append(vals, v) })
			n = int64(len(vals))
		} else {
			from = r.toObject(src)
			n = r.lengthOf(from)
		}
		o, _ := r.typedArrayCreate(this.obj(), []Value{Number(float64(n))}, true)
		for i := int64(0); i < n; i++ {
			var v Value
			if from != nil {
				v = r.getIdx(from, i)
			} else {
				v = vals[i]
			}
			if mapping {
				v = r.call(mapFn, thisArg, v, Number(float64(i)))
			}
			r.setIdx(o, i, v)
		}
		return objVal(o)
	})
	r.defineFunc(tac, "of", 0, func(r *Runtime, this Value, args []Value) Value {
		if !this.isConstructor() {
			panic(r.newTypeError("TypedArray.of: this is not a constructor"))
		}
		o, _ := r.typedArrayCreate(this.obj(), []Value{Number(float64(len(args)))}, true)
		for i, v := range args {
			r.setIdx(o, int64(i), v)
		}
		return objVal(o)
	})
	r.defineGetter(tap, r.atoms.internGo("buffer"), "buffer", func(r *Runtime, this Value, args []Value) Value {
		_, ta := r.thisTA(this, "buffer")
		return objVal(ta.buf)
	}, nil)
	r.defineGetter(tap, r.atoms.internGo("byteLength"), "byteLength", func(r *Runtime, this Value, args []Value) Value {
		_, ta := r.thisTA(this, "byteLength")
		return Number(float64(ta.byteLength(r)))
	}, nil)
	r.defineGetter(tap, r.atoms.internGo("byteOffset"), "byteOffset", func(r *Runtime, this Value, args []Value) Value {
		_, ta := r.thisTA(this, "byteOffset")
		if ta.isOutOfBounds(r) {
			return Number(0)
		}
		return Number(float64(ta.offset))
	}, nil)
	r.defineGetter(tap, atomLength, "length", func(r *Runtime, this Value, args []Value) Value {
		_, ta := r.thisTA(this, "length")
		return Number(float64(ta.length(r)))
	}, nil)
	if i := tap.shape.find(atomLength); i >= 0 && tap.slots[i].isAccessor() {
		tap.slots[i].accessor().get.flags |= objLengthGetter
	}
	r.defineGetter(tap, symToStringTag, "[Symbol.toStringTag]", func(r *Runtime, this Value, args []Value) Value {
		if this.IsObject() {
			if ta, ok := this.obj().internal().(*typedArray); ok {
				return StringValue(taNames[ta.kind])
			}
		}
		return Undefined
	}, nil)

	r.initTypedArrayMethods(tap)

	for k := taKind(0); k < numTypedArrayKinds; k++ {
		kind := k
		proto := r.newObjectProto(tap, classObject)
		r.typedArrayProtos[kind] = proto
		ctor := r.newNativeCtor(taNames[kind], 3, nil, func(r *Runtime, args []Value, nt *Object) Value {
			return objVal(r.constructTypedArray(kind, args, nt))
		}, proto)
		ctor.proto = tac
		r.typedArrayCtors[kind] = ctor
		r.defineGlobalBuiltin(r.atoms.internGo(taNames[kind]), objVal(ctor))
		bpe := Number(float64(taSizes[kind]))
		r.setOwn(ctor, r.atoms.internGo("BYTES_PER_ELEMENT"), bpe, 0)
		r.setOwn(proto, r.atoms.internGo("BYTES_PER_ELEMENT"), bpe, 0)
	}
	r.initUint8Base64()
}

// constructTypedArray implements §23.2.5.1 TypedArray(...args).
func (r *Runtime) constructTypedArray(kind taKind, args []Value, nt *Object) *Object {
	first := arg(args, 0)
	if !first.IsObject() {
		n := r.toIndexMsg(first, "Invalid typed array length: %s")
		return r.allocateTypedArray(kind, nt, n)
	}
	fo := first.obj()
	proto := r.getPrototypeFromConstructor(nt, r.typedArrayProtos[kind])
	size := taSizes[kind]
	switch src := fo.internal().(type) {
	case *typedArray:
		if src.isOutOfBounds(r) {
			panic(r.newTypeError("TypedArray is detached or out of bounds"))
		}
		n := src.length(r)
		if src.kind.isBigInt() != kind.isBigInt() {
			panic(r.newTypeError("Cannot mix BigInt and other types, use explicit conversions"))
		}
		buf := r.allocateArrayBuffer(r.arrayBufferCtor, int64(n*size), -1, false)
		o := r.newTypedArrayObject(kind, proto, buf, 0, n, false)
		ta := o.internal().(*typedArray)
		if kind.copiesFrom(src.kind) {
			copy(buf.internal().(*arrayBuffer).data, src.ab().data[src.offset:src.offset+n*size])
		} else {
			for i := 0; i < n; i++ {
				r.taSet(ta, i, r.taRawGet(src, i))
			}
		}
		return o
	case *arrayBuffer:
		offset := r.toIndexMsg(arg(args, 1), "Start offset %s is outside the bounds of the buffer")
		if offset%int64(size) != 0 {
			panic(r.newRangeError("start offset of %s should be a multiple of %d", taNames[kind], size))
		}
		lenArg := arg(args, 2)
		var newLen int64
		if !lenArg.IsUndefined() {
			newLen = r.toIndex(lenArg)
		}
		if src.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		bufLen := int64(len(src.data))
		if lenArg.IsUndefined() && src.resizable {
			if offset > bufLen {
				panic(r.newRangeError("Start offset %d is outside the bounds of the buffer", offset))
			}
			return r.newTypedArrayObject(kind, proto, fo, int(offset), 0, true)
		}
		if lenArg.IsUndefined() {
			if bufLen%int64(size) != 0 {
				panic(r.newRangeError("byte length of %s should be a multiple of %d", taNames[kind], size))
			}
			if offset > bufLen {
				panic(r.newRangeError("Start offset %d is outside the bounds of the buffer", offset))
			}
			newLen = (bufLen - offset) / int64(size)
		} else if offset+newLen*int64(size) > bufLen {
			panic(r.newRangeError("invalid typed array length"))
		}
		return r.newTypedArrayObject(kind, proto, fo, int(offset), int(newLen), false)
	}
	// iterable or array-like
	var vals []Value
	if using := r.getMethod(first, symIterator); !using.IsUndefined() {
		if fo.class == classArray && r.isPlainArrayIteration(fo) {
			rec := iterRecord{arr: fo}
			vals = make([]Value, 0, int(arrayLen(fo)))
			for {
				v, ok := r.iterStep(&rec)
				if !ok {
					break
				}
				vals = append(vals, v)
			}
		} else {
			r.forEachIter(r.getIteratorFromMethod(first, using), func(v Value) { vals = append(vals, v) })
		}
	} else {
		// an array-like: the typed array first (a length too large throws
		// before anything is read), then each element into it
		n := r.lengthOf(fo)
		if n > 1<<32 {
			panic(r.newRangeError("invalid typed array length: %d", n))
		}
		buf := r.allocateArrayBuffer(r.arrayBufferCtor, n*int64(size), -1, false)
		o := r.newTypedArrayObject(kind, proto, buf, 0, int(n), false)
		ta := o.internal().(*typedArray)
		for i := int64(0); i < n; i++ {
			num := r.toNumericForKind(kind, r.getIdx(fo, i))
			if int(i) < ta.length(r) {
				r.taSet(ta, int(i), num)
			}
		}
		return o
	}
	buf := r.allocateArrayBuffer(r.arrayBufferCtor, int64(len(vals)*size), -1, false)
	o := r.newTypedArrayObject(kind, proto, buf, 0, len(vals), false)
	ta := o.internal().(*typedArray)
	for i, v := range vals {
		num := r.toNumericForKind(kind, v)
		if i < ta.length(r) {
			r.taSet(ta, i, num)
		}
	}
	return o
}

func (r *Runtime) initTypedArrayMethods(tap *Object) {
	def := func(name string, length int, fn func(o *Object, ta *typedArray, n int, args []Value) Value) {
		r.defineFunc(tap, name, length, func(r *Runtime, this Value, args []Value) Value {
			o, ta, n := r.validateTA(this, name)
			return fn(o, ta, n, args)
		})
	}
	get := func(ta *typedArray, i int) Value {
		if i < ta.length(r) {
			return r.taRawGet(ta, i)
		}
		return Undefined
	}
	def("at", 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
		rel := r.toIntegerOrInfinity(arg(args, 0))
		k := rel
		if rel < 0 {
			k = float64(n) + rel
		}
		if k < 0 || k >= float64(n) {
			return Undefined
		}
		return get(ta, int(k))
	})
	def("copyWithin", 2, func(o *Object, ta *typedArray, n int, args []Value) Value {
		ta.store.requireWritable(r)
		ln := int64(n)
		to := relIndex(r, arg(args, 0), ln, 0)
		from := relIndex(r, arg(args, 1), ln, 0)
		final := relIndex(r, arg(args, 2), ln, ln)
		count := min(final-from, ln-to)
		if count > 0 {
			if ta.isOutOfBounds(r) {
				panic(r.newTypeError("TypedArray is detached or out of bounds"))
			}
			ln2 := int64(ta.length(r))
			sz := int64(taSizes[ta.kind])
			byteOff := int64(ta.offset)
			bufLimit := ln2*sz + byteOff
			toB := to*sz + byteOff
			fromB := from*sz + byteOff
			cnt := count * sz
			if fromB+cnt > bufLimit {
				cnt = bufLimit - fromB
			}
			if toB+cnt > bufLimit {
				cnt = bufLimit - toB
			}
			if cnt > 0 {
				d := ta.ab().data
				copy(d[toB:toB+cnt], d[fromB:fromB+cnt])
			}
		}
		return objVal(o)
	})
	def("entries", 0, func(o *Object, ta *typedArray, n int, args []Value) Value {
		return objVal(r.newArrayIterator(objVal(o), iterKindEntries))
	})
	def("keys", 0, func(o *Object, ta *typedArray, n int, args []Value) Value {
		return objVal(r.newArrayIterator(objVal(o), iterKindKeys))
	})
	values := r.defineFunc(tap, "values", 0, func(r *Runtime, this Value, args []Value) Value {
		o, _, _ := r.validateTA(this, "values")
		return objVal(r.newArrayIterator(objVal(o), iterKindValues))
	})
	r.setOwn(tap, symIterator, objVal(values), propHidden)
	pred := func(name string, body func(o *Object, ta *typedArray, n int, f, t Value) Value) {
		def(name, 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
			f := r.callbackArg(args, "%TypedArray%.prototype."+name)
			return body(o, ta, n, f, arg(args, 1))
		})
	}
	pred("every", func(o *Object, ta *typedArray, n int, f, t Value) Value {
		for i := 0; i < n; i++ {
			if !toBoolean(r.call(f, t, get(ta, i), Number(float64(i)), objVal(o))) {
				return False
			}
		}
		return True
	})
	pred("some", func(o *Object, ta *typedArray, n int, f, t Value) Value {
		for i := 0; i < n; i++ {
			if toBoolean(r.call(f, t, get(ta, i), Number(float64(i)), objVal(o))) {
				return True
			}
		}
		return False
	})
	pred("forEach", func(o *Object, ta *typedArray, n int, f, t Value) Value {
		for i := 0; i < n; i++ {
			r.call(f, t, get(ta, i), Number(float64(i)), objVal(o))
		}
		return Undefined
	})
	pred("filter", func(o *Object, ta *typedArray, n int, f, t Value) Value {
		var kept []Value
		for i := 0; i < n; i++ {
			v := get(ta, i)
			if toBoolean(r.call(f, t, v, Number(float64(i)), objVal(o))) {
				kept = append(kept, v)
			}
		}
		a, ata := r.typedArraySpeciesCreate(o, []Value{Number(float64(len(kept)))})
		for i, v := range kept {
			r.taSet(ata, i, r.toNumericForKind(ata.kind, v))
		}
		return objVal(a)
	})
	pred("map", func(o *Object, ta *typedArray, n int, f, t Value) Value {
		a, _ := r.typedArraySpeciesCreate(o, []Value{Number(float64(n))})
		for i := 0; i < n; i++ {
			v := r.call(f, t, get(ta, i), Number(float64(i)), objVal(o))
			r.setIdx(a, int64(i), v)
		}
		return objVal(a)
	})
	findFn := func(name string, last, index bool) {
		pred(name, func(o *Object, ta *typedArray, n int, f, t Value) Value {
			for j := 0; j < n; j++ {
				i := j
				if last {
					i = n - 1 - j
				}
				v := get(ta, i)
				if toBoolean(r.call(f, t, v, Number(float64(i)), objVal(o))) {
					if index {
						return Number(float64(i))
					}
					return v
				}
			}
			if index {
				return Int(-1)
			}
			return Undefined
		})
	}
	findFn("find", false, false)
	findFn("findIndex", false, true)
	findFn("findLast", true, false)
	findFn("findLastIndex", true, true)
	def("fill", 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
		ta.store.requireWritable(r)
		v := r.toNumericForKind(ta.kind, arg(args, 0))
		ln := int64(n)
		k := relIndex(r, arg(args, 1), ln, 0)
		final := relIndex(r, arg(args, 2), ln, ln)
		if ta.isOutOfBounds(r) {
			panic(r.newTypeError("TypedArray is detached or out of bounds"))
		}
		final = min(final, int64(ta.length(r)))
		for ; k < final; k++ {
			r.taSet(ta, int(k), v)
		}
		return objVal(o)
	})
	search := func(name string, mode int) {
		def(name, 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
			if n == 0 {
				if mode == 2 {
					return False
				}
				return Int(-1)
			}
			x := arg(args, 0)
			if mode == 1 { // lastIndexOf
				k := int64(n - 1)
				if len(args) > 1 {
					rel := r.toIntegerOrInfinity(args[1])
					if rel == negInf {
						return Int(-1)
					}
					if rel >= 0 {
						k = int64(math.Min(rel, float64(n-1)))
					} else {
						k = int64(float64(n) + rel)
					}
				}
				for ; k >= 0; k-- {
					if int(k) < ta.length(r) && strictEquals(r.taRawGet(ta, int(k)), x) {
						return Number(float64(k))
					}
				}
				return Int(-1)
			}
			k := relIndex(r, arg(args, 1), int64(n), 0)
			for ; k < int64(n); k++ {
				if mode == 2 {
					if sameValueZero(get(ta, int(k)), x) {
						return True
					}
				} else if int(k) < ta.length(r) && strictEquals(r.taRawGet(ta, int(k)), x) {
					return Number(float64(k))
				}
			}
			if mode == 2 {
				return False
			}
			return Int(-1)
		})
	}
	search("indexOf", 0)
	search("lastIndexOf", 1)
	search("includes", 2)
	def("join", 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
		sep := asciiString(",")
		if s := arg(args, 0); !s.IsUndefined() {
			sep = r.toString(s)
		}
		var b stringBuilder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.writeString(sep)
			}
			v := get(ta, i)
			if !v.IsUndefined() {
				b.writeString(r.toString(v))
			}
		}
		return strVal(b.String())
	})
	reduce := func(name string, right bool) {
		def(name, 1, func(o *Object, ta *typedArray, n int, args []Value) Value {
			f := r.callbackArg(args, "%TypedArray%.prototype."+name)
			k, end, step := 0, n, 1
			if right {
				k, end, step = n-1, -1, -1
			}
			var acc Value
			if len(args) > 1 {
				acc = args[1]
			} else {
				if n == 0 {
					panic(r.newTypeError("Reduce of empty array with no initial value"))
				}
				acc = get(ta, k)
				k += step
			}
			for ; k != end; k += step {
				acc = r.call(f, Undefined, acc, get(ta, k), Number(float64(k)), objVal(o))
			}
			return acc
		})
	}
	reduce("reduce", false)
	reduce("reduceRight", true)
	def("reverse", 0, func(o *Object, ta *typedArray, n int, args []Value) Value {
		ta.store.requireWritable(r)
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			a, b := r.taRawGet(ta, i), r.taRawGet(ta, j)
			r.taSet(ta, i, b)
			r.taSet(ta, j, a)
		}
		return objVal(o)
	})
	def("toReversed", 0, func(o *Object, ta *typedArray, n int, args []Value) Value {
		a := r.allocateTypedArray(ta.kind, r.typedArrayCtors[ta.kind], int64(n))
		ata := a.internal().(*typedArray)
		for i := 0; i < n; i++ {
			r.taSet(ata, i, r.taRawGet(ta, n-1-i))
		}
		return objVal(a)
	})
	r.defineFunc(tap, "set", 1, func(r *Runtime, this Value, args []Value) Value {
		_, ta := r.thisTA(this, "set")
		ta.store.requireWritable(r)
		off := r.toIntegerOrInfinity(arg(args, 1))
		if off < 0 {
			panic(r.newRangeError("offset is out of bounds"))
		}
		src := arg(args, 0)
		if ta.isOutOfBounds(r) {
			panic(r.newTypeError("TypedArray is detached or out of bounds"))
		}
		tlen := ta.length(r)
		if src.IsObject() {
			if sta, ok := src.obj().internal().(*typedArray); ok {
				if sta.isOutOfBounds(r) {
					panic(r.newTypeError("TypedArray is detached or out of bounds"))
				}
				slen := sta.length(r)
				if math.IsInf(off, 1) || float64(slen)+off > float64(tlen) {
					panic(r.newRangeError("offset is out of bounds"))
				}
				if sta.kind.isBigInt() != ta.kind.isBigInt() {
					panic(r.newTypeError("Cannot mix BigInt and other types, use explicit conversions"))
				}
				// §23.2.3.26.2: the same element type, or an integer of the
				// same size, copies the bytes as they are (copy handles
				// views that overlap); another converts each element, from a copy of the source bytes
				// when both views share a buffer. No Value per element: a
				// 2 GiB source would need 48 GiB of them.
				esz := taSizes[sta.kind]
				src := sta.ab().data[sta.offset : sta.offset+slen*esz]
				if ta.kind.copiesFrom(sta.kind) {
					copy(ta.ab().data[ta.offset+int(off)*esz:], src)
					return Undefined
				}
				if sta.ab() == ta.ab() {
					src = append([]byte(nil), src...)
				}
				for i := 0; i < slen; i++ {
					r.taSet(ta, int(off)+i, rawBytesToValue(src[i*esz:], sta.kind, true))
				}
				return Undefined
			}
		}
		so := r.toObject(src)
		slen := r.lengthOf(so)
		if math.IsInf(off, 1) || float64(slen)+off > float64(tlen) {
			panic(r.newRangeError("offset is out of bounds"))
		}
		for i := int64(0); i < slen; i++ {
			v := r.toNumericForKind(ta.kind, r.getIdx(so, i))
			if !ta.isOutOfBounds(r) && int(off)+int(i) < ta.length(r) {
				r.taSet(ta, int(off)+int(i), v)
			}
		}
		return Undefined
	})
	def("slice", 2, func(o *Object, ta *typedArray, n int, args []Value) Value {
		ln := int64(n)
		k := relIndex(r, arg(args, 0), ln, 0)
		final := relIndex(r, arg(args, 1), ln, ln)
		count := max(final-k, 0)
		a, ata := r.typedArraySpeciesCreate(o, []Value{Number(float64(count))})
		if count > 0 {
			if ta.isOutOfBounds(r) {
				panic(r.newTypeError("TypedArray is detached or out of bounds"))
			}
			final = min(final, int64(ta.length(r)))
			if ata.kind == ta.kind {
				// byte-wise copy in increasing order (spec semantics)
				sz := int64(taSizes[ta.kind])
				src := ta.ab().data
				dst := ata.ab().data
				srcB := int64(ta.offset) + k*sz
				dstB := int64(ata.offset)
				limit := min(int64(ta.offset)+final*sz, int64(len(src)))
				if ata.ab() != ta.ab() && srcB < limit { // no bytes that it copies are copied again
					srcB += int64(copy(dst[dstB:], src[srcB:limit]))
				}
				for srcB < limit {
					dst[dstB] = src[srcB]
					srcB++
					dstB++
				}
			} else {
				i := 0
				for ; k < final; k++ {
					r.setIdx(a, int64(i), r.taRawGet(ta, int(k)))
					i++
				}
			}
		}
		return objVal(a)
	})
	sortTA := func(ta *typedArray, n int, cmp Value) []Value {
		vals := make([]Value, n)
		for i := range vals {
			vals[i] = r.taRawGet(ta, i)
		}
		if !cmp.IsUndefined() {
			vals = r.sortValues(vals, cmp)
		} else {
			sort.SliceStable(vals, func(i, j int) bool {
				a, b := vals[i], vals[j]
				if a.IsBigInt() {
					return a.big().Cmp(b.big()) < 0
				}
				x, y := a.num(), b.num()
				if math.IsNaN(x) {
					return false
				}
				if math.IsNaN(y) {
					return true
				}
				if x == 0 && y == 0 {
					return math.Signbit(x) && !math.Signbit(y)
				}
				return x < y
			})
		}
		return vals
	}
	r.defineFunc(tap, "sort", 1, func(r *Runtime, this Value, args []Value) Value {
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !cmp.isCallable() {
			panic(r.newTypeError("The comparison function must be either a function or undefined: %s", r.noSideEffectsToString(cmp)))
		}
		o, ta, n := r.validateTA(this, "sort")
		ta.store.requireWritable(r)
		vals := sortTA(ta, n, cmp)
		m := min(n, ta.length(r))
		for i := 0; i < m; i++ {
			r.taSet(ta, i, vals[i])
		}
		return objVal(o)
	})
	r.defineFunc(tap, "toSorted", 1, func(r *Runtime, this Value, args []Value) Value {
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !cmp.isCallable() {
			panic(r.newTypeError("The comparison function must be either a function or undefined: %s", r.noSideEffectsToString(cmp)))
		}
		_, ta, n := r.validateTA(this, "toSorted")
		a := r.allocateTypedArray(ta.kind, r.typedArrayCtors[ta.kind], int64(n))
		ata := a.internal().(*typedArray)
		vals := sortTA(ta, n, cmp)
		for i, v := range vals {
			r.taSet(ata, i, v)
		}
		return objVal(a)
	})
	r.defineFunc(tap, "subarray", 2, func(r *Runtime, this Value, args []Value) Value {
		o, ta := r.thisTA(this, "subarray")
		srcLen := int64(ta.length(r))
		begin := relIndex(r, arg(args, 0), srcLen, 0)
		endArg := arg(args, 1)
		sz := taSizes[ta.kind]
		beginByte := ta.offset + int(begin)*sz
		var cargs []Value
		if ta.tracking && endArg.IsUndefined() {
			cargs = []Value{objVal(ta.buf), Number(float64(beginByte))}
		} else {
			end := relIndex(r, endArg, srcLen, srcLen)
			newLen := max(end-begin, 0)
			cargs = []Value{objVal(ta.buf), Number(float64(beginByte)), Number(float64(newLen))}
		}
		c := r.speciesConstructor(o, r.typedArrayCtors[ta.kind])
		res, nta := r.typedArrayCreate(c, cargs, false)
		if nta.kind.isBigInt() != ta.kind.isBigInt() {
			panic(r.newTypeError("TypedArray species constructor returned an incompatible array"))
		}
		return objVal(res)
	})
	def("toLocaleString", 0, func(o *Object, ta *typedArray, n int, args []Value) Value {
		var b stringBuilder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.writeASCII(",")
			}
			v := get(ta, i)
			if !v.IsNullish() {
				b.writeString(r.toString(r.invoke(v, r.atoms.internGo("toLocaleString"), arg(args, 0), arg(args, 1))))
			}
		}
		return strVal(b.String())
	})
	r.setOwn(tap, r.atoms.internGo("toString"), r.get(r.arrayProto, r.atoms.internGo("toString"), Undefined), propHidden)
	def("with", 2, func(o *Object, ta *typedArray, n int, args []Value) Value {
		rel := r.toIntegerOrInfinity(arg(args, 0))
		idx := rel
		if rel < 0 {
			idx = float64(n) + rel
		}
		v := r.toNumericForKind(ta.kind, arg(args, 1))
		if !r.isValidIntegerIndex(ta, idx) {
			panic(r.newRangeError("invalid typed array index"))
		}
		a := r.allocateTypedArray(ta.kind, r.typedArrayCtors[ta.kind], int64(n))
		ata := a.internal().(*typedArray)
		for i := 0; i < n; i++ {
			if i == int(idx) {
				r.taSet(ata, i, v)
			} else {
				// the source may have shrunk: Get gives undefined
				r.taSet(ata, i, r.toNumericForKind(ta.kind, get(ta, i)))
			}
		}
		return objVal(a)
	})
}

// ---------------------------------------------------------------------------
// DataView

type dataView struct {
	buf      *Object
	offset   int
	length   int
	tracking bool
}

func (dv *dataView) ab() *arrayBuffer { return dv.buf.internal().(*arrayBuffer) }

func (dv *dataView) outOfBounds() bool {
	ab := dv.ab()
	if ab.detached {
		return true
	}
	if dv.offset > len(ab.data) {
		return true
	}
	return !dv.tracking && dv.offset+dv.length > len(ab.data)
}

func (dv *dataView) viewLen() int {
	if dv.tracking {
		return len(dv.ab().data) - dv.offset
	}
	return dv.length
}

func (r *Runtime) initDataView() {
	dvp := r.newObjectProto(r.objectProto, classObject)
	r.dataViewProto = dvp
	dvc := r.newNativeCtor("DataView", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		b := arg(args, 0)
		var ab *arrayBuffer
		if b.IsObject() {
			ab, _ = b.obj().internal().(*arrayBuffer)
		}
		if ab == nil {
			panic(r.newTypeError("DataView: argument is not an ArrayBuffer"))
		}
		off := r.toIndexMsg(arg(args, 1), "Start offset %s is outside the bounds of the buffer")
		if ab.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		bl := int64(len(ab.data))
		if off > bl {
			panic(r.newRangeError("Start offset %d is outside the bounds of the buffer", off))
		}
		lenArg := arg(args, 2)
		tracking := false
		var vl int64
		if lenArg.IsUndefined() {
			if ab.resizable {
				tracking = true
			} else {
				vl = bl - off
			}
		} else {
			vl = r.toIndex(lenArg)
			if off+vl > bl {
				panic(r.newRangeError("invalid DataView length"))
			}
		}
		o := r.ordinaryCreateFromConstructor(nt, r.dataViewProto, classDataView)
		if ab.detached {
			panic(r.newTypeError("ArrayBuffer is detached"))
		}
		bl = int64(len(ab.data))
		if off > bl || (!lenArg.IsUndefined() && off+vl > bl) {
			panic(r.newRangeError("invalid DataView length"))
		}
		o.extend().internal = &dataView{buf: b.obj(), offset: int(off), length: int(vl), tracking: tracking}
		return objVal(o)
	}, dvp)
	r.defineGlobalBuiltin(r.atoms.internGo("DataView"), objVal(dvc))
	r.setOwn(dvp, symToStringTag, StringValue("DataView"), propConfigurable)
	thisDV := func(v Value, m string) *dataView {
		if v.IsObject() {
			if dv, ok := v.obj().internal().(*dataView); ok {
				return dv
			}
		}
		panic(r.newTypeError("DataView.prototype.%s called on incompatible receiver", m))
	}
	r.defineGetter(dvp, r.atoms.internGo("buffer"), "buffer", func(r *Runtime, this Value, args []Value) Value {
		return objVal(thisDV(this, "buffer").buf)
	}, nil)
	r.defineGetter(dvp, r.atoms.internGo("byteLength"), "byteLength", func(r *Runtime, this Value, args []Value) Value {
		dv := thisDV(this, "byteLength")
		if dv.outOfBounds() {
			return Int(0) // IsViewOutOfBounds: +0
		}
		return Number(float64(dv.viewLen()))
	}, nil)
	r.defineGetter(dvp, r.atoms.internGo("byteOffset"), "byteOffset", func(r *Runtime, this Value, args []Value) Value {
		dv := thisDV(this, "byteOffset")
		if dv.outOfBounds() {
			return Int(0) // IsViewOutOfBounds: +0
		}
		return Number(float64(dv.offset))
	}, nil)
	types := []struct {
		name string
		kind taKind
	}{{"Int8", taInt8}, {"Uint8", taUint8}, {"Int16", taInt16}, {"Uint16", taUint16}, {"Int32", taInt32}, {"Uint32", taUint32},
		{"Float16", taFloat16}, {"Float32", taFloat32}, {"Float64", taFloat64}, {"BigInt64", taBigInt64}, {"BigUint64", taBigUint64}}
	for _, t := range types {
		kind := t.kind
		size := taSizes[kind]
		r.defineFunc(dvp, "get"+t.name, 1, func(r *Runtime, this Value, args []Value) Value {
			dv := thisDV(this, "get")
			idx := r.toIndex(arg(args, 0))
			little := toBoolean(arg(args, 1))
			if dv.outOfBounds() {
				panic(r.newTypeError("DataView is detached or out of bounds"))
			}
			if idx+int64(size) > int64(dv.viewLen()) {
				panic(r.newRangeError("offset is outside the bounds of the DataView"))
			}
			off := dv.offset + int(idx)
			return rawBytesToValue(dv.ab().data[off:off+size], kind, little)
		})
		r.defineFunc(dvp, "set"+t.name, 2, func(r *Runtime, this Value, args []Value) Value {
			dv := thisDV(this, "set")
			dv.ab().requireWritable(r)
			idx := r.toIndex(arg(args, 0))
			num := r.toNumericForKind(kind, arg(args, 1))
			little := toBoolean(arg(args, 2))
			if dv.outOfBounds() {
				panic(r.newTypeError("DataView is detached or out of bounds"))
			}
			if idx+int64(size) > int64(dv.viewLen()) {
				panic(r.newRangeError("offset is outside the bounds of the DataView"))
			}
			off := dv.offset + int(idx)
			numericToRawBytes(dv.ab().data[off:off+size], kind, num, little)
			return Undefined
		})
	}
}
