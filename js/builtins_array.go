package js

import (
	"math"
	"slices"
	"sort"
)

// Array builtins (§23.1).

const maxArrayIndex = 1<<32 - 1

func (r *Runtime) keyOf(i int64) Atom {
	if i >= 0 && i < int64(atomIndexBit) {
		return indexAtom(uint32(i))
	}
	return r.atoms.intern(r.numberToString(float64(i)))
}

func (r *Runtime) lengthOf(o *Object) int64 {
	if o.class == classArray && !o.isExotic() {
		return int64(arrayLen(o))
	}
	return r.toLength(r.get(o, atomLength, objVal(o)))
}

func (r *Runtime) getIdx(o *Object, i int64) Value {
	if o.flags&objFastArray != 0 && !o.isExotic() && i < int64(len(o.arr)) {
		if v := o.arr[i]; !v.isEmpty() {
			return v
		}
	}
	return r.get(o, r.keyOf(i), objVal(o))
}

func (r *Runtime) hasIdx(o *Object, i int64) bool {
	if o.flags&objFastArray != 0 && !o.isExotic() && i < int64(len(o.arr)) && !o.arr[i].isEmpty() {
		return true
	}
	return r.hasProperty(o, r.keyOf(i))
}

// skipOthers returns the first index from k on, below n, where o may have x
// or lacks an element.
func skipOthers(o *Object, x Value, k, n int64) int64 {
	if o.flags&objFastArray == 0 || o.isExotic() || k < 0 {
		return k
	}
	if m := int64(len(o.arr)); m < n {
		n = m
	}
	if k >= n {
		return k
	}
	return k + int64(indexValue(o.arr[k:n], x))
}

func (r *Runtime) setIdx(o *Object, i int64, v Value) {
	k := r.keyOf(i)
	if !r.set(o, k, v, objVal(o)) {
		r.throwReadOnly(o, k)
	}
}

func (r *Runtime) setLength(o *Object, n int64) {
	if !r.set(o, atomLength, Number(float64(n)), objVal(o)) {
		r.throwReadOnly(o, atomLength)
	}
}

func (r *Runtime) deleteIdx(o *Object, i int64) {
	k := r.keyOf(i)
	if !r.deleteProperty(o, k) {
		panic(r.newTypeError("Cannot delete property '%s' of %s", r.keyDesc(k), r.noSideEffectsToString(objVal(o))))
	}
}

// arrayCreate implements §10.4.2.2 ArrayCreate.
func (r *Runtime) arrayCreate(n int64, proto *Object) *Object {
	if n > maxArrayIndex {
		panic(r.newRangeError("Invalid array length"))
	}
	if proto == nil {
		proto = r.arrayProto
	}
	if n <= 1<<20 {
		arr := make([]Value, n)
		for i := range arr {
			arr[i] = empty
		}
		o := r.newArrayFrom(arr)
		o.proto = proto
		return o
	}
	o := r.newArrayFrom(nil)
	o.proto = proto
	r.arrayToSlow(o)
	o.alen = uint32(n)
	return o
}

// arraySpeciesCreate implements §10.4.2.3.
func (r *Runtime) arraySpeciesCreate(orig *Object, n int64) *Object {
	if !r.isArray(objVal(orig)) {
		return r.arrayCreate(n, nil)
	}
	c := r.get(orig, atomConstructor, objVal(orig))
	if c.IsObject() {
		c = r.get(c.obj(), symSpecies, c)
		if c.IsNull() {
			c = Undefined
		}
	}
	if c.IsUndefined() {
		return r.arrayCreate(n, nil)
	}
	if !c.isConstructor() {
		panic(r.newTypeError("species is not a constructor"))
	}
	res := r.construct(c.obj(), []Value{Number(float64(n))}, nil)
	if !res.IsObject() {
		panic(r.newTypeError("species constructor did not return an object"))
	}
	return res.obj()
}

func (r *Runtime) callbackArg(args []Value, name string) Value {
	f := arg(args, 0)
	if !f.isCallable() {
		panic(r.newTypeError("%s is not a function", r.callbackDesc(f)))
	}
	return f
}

func relIndex(r *Runtime, v Value, length int64, def int64) int64 {
	if v.IsUndefined() {
		return def
	}
	rel := r.toIntegerOrInfinity(v)
	if rel < 0 {
		x := float64(length) + rel
		if x < 0 {
			return 0
		}
		return int64(x)
	}
	if rel > float64(length) {
		return length
	}
	return int64(rel)
}

func (r *Runtime) initArray() {
	proto := r.newArrayFrom(nil)
	proto.proto = r.objectProto
	r.arrayProto = proto
	construct := func(r *Runtime, args []Value, nt *Object) Value {
		p := r.getPrototypeFromConstructor(nt, r.arrayProto)
		if len(args) == 1 {
			l := args[0]
			if !l.IsNumber() {
				a := r.arrayCreate(0, p)
				a.arr = append(a.arr, l)
				return objVal(a)
			}
			n := toUint32f(l.num())
			if float64(n) != l.num() {
				panic(r.newRangeError("Invalid array length"))
			}
			return objVal(r.arrayCreate(int64(n), p))
		}
		vals := make([]Value, len(args))
		copy(vals, args)
		a := r.newArrayFrom(vals)
		a.proto = p
		return objVal(a)
	}
	ctor := r.newNativeCtor("Array", 1, func(r *Runtime, this Value, args []Value) Value {
		return construct(r, args, nil)
	}, construct, proto)
	r.arrayCtor = ctor
	intrinsicFunc(ctor, intrArray)
	r.setOwn(r.global, atomArray, objVal(ctor), propHidden)
	r.defineSpecies(ctor)

	intrinsicFunc(r.defineFunc(ctor, "isArray", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.isArray(arg(args, 0)))
	}), intrIsArray)
	r.defineFunc(ctor, "of", 0, func(r *Runtime, this Value, args []Value) Value {
		n := int64(len(args))
		var a *Object
		if this.isConstructor() {
			a = r.construct(this.obj(), []Value{Number(float64(n))}, nil).obj()
		} else {
			a = r.arrayCreate(n, nil)
		}
		for i, v := range args {
			r.createDataPropertyOrThrow(a, r.keyOf(int64(i)), v)
		}
		r.setLength(a, n)
		return objVal(a)
	})
	r.defineFunc(ctor, "from", 1, func(r *Runtime, this Value, args []Value) Value {
		items := arg(args, 0)
		mapFn := arg(args, 1)
		thisArg := arg(args, 2)
		mapping := !mapFn.IsUndefined()
		if mapping && !mapFn.isCallable() {
			panic(r.newTypeError("Array.from: mapFn is not a function"))
		}
		if items.IsUndefined() || items.IsNull() {
			panic(r.notIterable(items, ""))
		}
		using := r.getMethod(items, symIterator)
		if !using.IsUndefined() {
			var a *Object
			if this.isConstructor() {
				a = r.construct(this.obj(), nil, nil).obj()
			} else {
				a = r.arrayCreate(0, nil)
			}
			it := r.getIteratorFromMethod(items, using)
			k := int64(0)
			r.forEachIter(it, func(v Value) {
				if mapping {
					v = r.call(mapFn, thisArg, v, Number(float64(k)))
				}
				r.createDataPropertyOrThrow(a, r.keyOf(k), v)
				k++
			})
			r.setLength(a, k)
			return objVal(a)
		}
		src := r.toObject(items)
		n := r.lengthOf(src)
		var a *Object
		if this.isConstructor() {
			a = r.construct(this.obj(), []Value{Number(float64(n))}, nil).obj()
		} else {
			a = r.arrayCreate(n, nil)
		}
		for k := int64(0); k < n; k++ {
			v := r.getIdx(src, k)
			if mapping {
				v = r.call(mapFn, thisArg, v, Number(float64(k)))
			}
			r.createDataPropertyOrThrow(a, r.keyOf(k), v)
		}
		r.setLength(a, n)
		return objVal(a)
	})

	r.defineFunc(ctor, "fromAsync", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.arrayFromAsync(this, args)
	})

	r.defineFunc(proto, "at", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		rel := r.toIntegerOrInfinity(arg(args, 0))
		var k float64
		if rel >= 0 {
			k = rel
		} else {
			k = float64(n) + rel
		}
		if k < 0 || k >= float64(n) {
			return Undefined
		}
		return r.getIdx(o, int64(k))
	})
	r.defineFunc(proto, "concat", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		a := r.arraySpeciesCreate(o, 0)
		n := int64(0)
		items := append([]Value{objVal(o)}, args...)
		for _, e := range items {
			spreadable := false
			if e.IsObject() {
				sv := r.get(e.obj(), symIsConcatSpreadable, e)
				if !sv.IsUndefined() {
					spreadable = toBoolean(sv)
				} else {
					spreadable = r.isArray(e)
				}
			}
			if spreadable {
				eo := e.obj()
				l := r.lengthOf(eo)
				if n+l > 1<<53-1 {
					panic(r.newTypeError("array too long"))
				}
				if eo.flags&objFastArray != 0 && !eo.isExotic() && a.flags&objFastArray != 0 && !a.isExotic() && int64(len(a.arr)) == n && l == int64(len(eo.arr)) && a.class == classArray {
					a.arr = append(a.arr, eo.arr...)
					n += l
					continue
				}
				for k := int64(0); k < l; k++ {
					if r.hasIdx(eo, k) {
						r.createDataPropertyOrThrow(a, r.keyOf(n), r.getIdx(eo, k))
					}
					n++
				}
			} else {
				if n >= 1<<53-1 {
					panic(r.newTypeError("array too long"))
				}
				r.createDataPropertyOrThrow(a, r.keyOf(n), e)
				n++
			}
		}
		r.setLength(a, n)
		return objVal(a)
	})
	r.defineFunc(proto, "copyWithin", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		to := relIndex(r, arg(args, 0), n, 0)
		from := relIndex(r, arg(args, 1), n, 0)
		final := relIndex(r, arg(args, 2), n, n)
		count := min(final-from, n-to)
		dir := int64(1)
		if from < to && to < from+count {
			dir = -1
			from += count - 1
			to += count - 1
		}
		for ; count > 0; count-- {
			if r.hasIdx(o, from) {
				r.setIdx(o, to, r.getIdx(o, from))
			} else {
				r.deleteIdx(o, to)
			}
			from += dir
			to += dir
		}
		return objVal(o)
	})
	r.defineFunc(proto, "entries", 0, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.newArrayIterator(objVal(r.toObject(this)), iterKindEntries))
	})
	r.defineFunc(proto, "keys", 0, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.newArrayIterator(objVal(r.toObject(this)), iterKindKeys))
	})
	r.arrayProtoValues = r.defineFunc(proto, "values", 0, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.newArrayIterator(objVal(r.toObject(this)), iterKindValues))
	})
	r.setOwn(proto, symIterator, objVal(r.arrayProtoValues), propHidden)

	iterFn := func(name string, body func(o *Object, n int64, f, thisArg Value) Value) {
		r.defineFunc(proto, name, 1, func(r *Runtime, this Value, args []Value) Value {
			o := r.toObject(this)
			n := r.lengthOf(o)
			f := r.callbackArg(args, "Array.prototype."+name)
			return body(o, n, f, arg(args, 1))
		})
	}
	iterFn("every", func(o *Object, n int64, f, t Value) Value {
		for k := int64(0); k < n; k++ {
			if r.hasIdx(o, k) {
				if !toBoolean(r.call(f, t, r.getIdx(o, k), Number(float64(k)), objVal(o))) {
					return False
				}
			}
		}
		return True
	})
	iterFn("some", func(o *Object, n int64, f, t Value) Value {
		for k := int64(0); k < n; k++ {
			if r.hasIdx(o, k) {
				if toBoolean(r.call(f, t, r.getIdx(o, k), Number(float64(k)), objVal(o))) {
					return True
				}
			}
		}
		return False
	})
	iterFn("forEach", func(o *Object, n int64, f, t Value) Value {
		for k := int64(0); k < n; k++ {
			if r.hasIdx(o, k) {
				r.call(f, t, r.getIdx(o, k), Number(float64(k)), objVal(o))
			}
		}
		return Undefined
	})
	iterFn("map", func(o *Object, n int64, f, t Value) Value {
		a := r.arraySpeciesCreate(o, n)
		for k := int64(0); k < n; k++ {
			if r.hasIdx(o, k) {
				v := r.call(f, t, r.getIdx(o, k), Number(float64(k)), objVal(o))
				r.createDataPropertyOrThrow(a, r.keyOf(k), v)
			}
		}
		return objVal(a)
	})
	iterFn("filter", func(o *Object, n int64, f, t Value) Value {
		a := r.arraySpeciesCreate(o, 0)
		to := int64(0)
		for k := int64(0); k < n; k++ {
			if r.hasIdx(o, k) {
				v := r.getIdx(o, k)
				if toBoolean(r.call(f, t, v, Number(float64(k)), objVal(o))) {
					r.createDataPropertyOrThrow(a, r.keyOf(to), v)
					to++
				}
			}
		}
		return objVal(a)
	})
	findFn := func(name string, last, index bool) {
		iterFn(name, func(o *Object, n int64, f, t Value) Value {
			for i := int64(0); i < n; i++ {
				k := i
				if last {
					k = n - 1 - i
				}
				v := r.getIdx(o, k)
				if toBoolean(r.call(f, t, v, Number(float64(k)), objVal(o))) {
					if index {
						return Number(float64(k))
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
	r.defineFunc(proto, "fill", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		v := arg(args, 0)
		k := relIndex(r, arg(args, 1), n, 0)
		final := relIndex(r, arg(args, 2), n, n)
		for ; k < final; k++ {
			r.setIdx(o, k, v)
		}
		return objVal(o)
	})
	var flatten func(target, src *Object, srcLen, start int64, depth float64, mapper, thisArg Value) int64
	flatten = func(target, src *Object, srcLen, start int64, depth float64, mapper, thisArg Value) int64 {
		ti := start
		for si := int64(0); si < srcLen; si++ {
			if !r.hasIdx(src, si) {
				continue
			}
			el := r.getIdx(src, si)
			if !mapper.IsUndefined() {
				el = r.call(mapper, thisArg, el, Number(float64(si)), objVal(src))
			}
			if depth > 0 && r.isArray(el) {
				if len(r.frames) > r.maxDepth {
					panic(r.newRangeError("Maximum call stack size exceeded"))
				}
				ti = flatten(target, el.obj(), r.lengthOf(el.obj()), ti, depth-1, Undefined, Undefined)
			} else {
				r.createDataPropertyOrThrow(target, r.keyOf(ti), el)
				ti++
			}
		}
		return ti
	}
	r.defineFunc(proto, "flat", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		depth := 1.0
		if d := arg(args, 0); !d.IsUndefined() {
			depth = r.toIntegerOrInfinity(d)
			if depth < 0 {
				depth = 0
			}
		}
		a := r.arraySpeciesCreate(o, 0)
		flatten(a, o, n, 0, depth, Undefined, Undefined)
		return objVal(a)
	})
	r.defineFunc(proto, "flatMap", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		f := r.callbackArg(args, "Array.prototype.flatMap")
		a := r.arraySpeciesCreate(o, 0)
		flatten(a, o, n, 0, 1, f, arg(args, 1))
		return objVal(a)
	})
	r.defineFunc(proto, "includes", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		if n == 0 {
			return False
		}
		k := relIndex(r, arg(args, 1), n, 0)
		x := arg(args, 0)
		nan := x.IsNumber() && x.num() != x.num()
		for ; k < n; k++ {
			if !nan {
				k = skipOthers(o, x, k, n)
			}
			if k < n && sameValueZero(r.getIdx(o, k), x) {
				return True
			}
		}
		return False
	})
	r.defineFunc(proto, "indexOf", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		if n == 0 {
			return Int(-1)
		}
		k := relIndex(r, arg(args, 1), n, 0)
		x := arg(args, 0)
		for ; k < n; k++ {
			k = skipOthers(o, x, k, n)
			if k < n && r.hasIdx(o, k) && strictEquals(r.getIdx(o, k), x) {
				return Number(float64(k))
			}
		}
		return Int(-1)
	})
	r.defineFunc(proto, "lastIndexOf", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		if n == 0 {
			return Int(-1)
		}
		k := n - 1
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
		x := arg(args, 0)
		for ; k >= 0; k-- {
			if r.hasIdx(o, k) && strictEquals(r.getIdx(o, k), x) {
				return Number(float64(k))
			}
		}
		return Int(-1)
	})
	r.defineFunc(proto, "join", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		return strVal(r.arrayJoin(o, arg(args, 0)))
	})
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		f := r.get(o, atomJoin, objVal(o))
		if f.isCallable() {
			return r.call(f, objVal(o))
		}
		return strVal(r.objectToString(objVal(o)))
	})
	r.defineFunc(proto, "toLocaleString", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if r.enterJoin(o) {
			return strVal(emptyString)
		}
		defer r.leaveJoin(o)
		n := r.lengthOf(o)
		var b stringBuilder
		for k := int64(0); k < n; k++ {
			if k > 0 {
				b.writeASCII(",")
			}
			v := r.getIdx(o, k)
			if !v.IsNullish() {
				// ECMA-402: the elements get the locales and options
				b.writeString(r.toString(r.invoke(v, r.atoms.internGo("toLocaleString"), arg(args, 0), arg(args, 1))))
			}
		}
		return strVal(b.String())
	})
	intrinsicFunc(r.defineFunc(proto, "pop", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if o.flags&objFastArray != 0 && o.class == classArray && !o.isExotic() && o.flags&objLengthReadonly == 0 && len(o.arr) > 0 {
			n := len(o.arr) - 1
			v := o.arr[n]
			if !v.isEmpty() {
				o.arr[n] = Undefined
				o.arr = o.arr[:n]
				return v
			}
		}
		n := r.lengthOf(o)
		if n == 0 {
			r.setLength(o, 0)
			return Undefined
		}
		v := r.getIdx(o, n-1)
		r.deleteIdx(o, n-1)
		r.setLength(o, n-1)
		return v
	}), intrPop)
	intrinsicFunc(r.defineFunc(proto, "push", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if o.flags&objFastArray != 0 && o.class == classArray && !o.isExotic() && o.flags&(objLengthReadonly) == 0 && o.flags&objExtensible != 0 {
			if cap(o.arr) == 0 && len(args) < 4 {
				o.arr = make([]Value, 0, 4) // rather than 1, 2 and 4
			}
			o.arr = append(o.arr, args...)
			return Number(float64(len(o.arr)))
		}
		n := r.lengthOf(o)
		if n+int64(len(args)) > 1<<53-1 {
			panic(r.newTypeError("array too long"))
		}
		for _, v := range args {
			r.setIdx(o, n, v)
			n++
		}
		r.setLength(o, n)
		return Number(float64(n))
	}), intrPush)
	reduceFn := func(name string, right bool) {
		r.defineFunc(proto, name, 1, func(r *Runtime, this Value, args []Value) Value {
			o := r.toObject(this)
			n := r.lengthOf(o)
			f := r.callbackArg(args, "Array.prototype."+name)
			k, end, step := int64(0), n, int64(1)
			if right {
				k, end, step = n-1, -1, -1
			}
			var acc Value
			if len(args) > 1 {
				acc = args[1]
			} else {
				found := false
				for ; k != end; k += step {
					if r.hasIdx(o, k) {
						acc = r.getIdx(o, k)
						found = true
						k += step
						break
					}
				}
				if !found {
					panic(r.newTypeError("Reduce of empty array with no initial value"))
				}
			}
			for ; k != end; k += step {
				if r.hasIdx(o, k) {
					acc = r.call(f, Undefined, acc, r.getIdx(o, k), Number(float64(k)), objVal(o))
				}
			}
			return acc
		})
	}
	reduceFn("reduce", false)
	reduceFn("reduceRight", true)
	r.defineFunc(proto, "reverse", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if o.flags&objFastArray != 0 && o.class == classArray && !o.isExotic() && !r.arrayHasHoles(o) {
			a := o.arr
			for i, j := 0, len(a)-1; i < j; i, j = i+1, j-1 {
				a[i], a[j] = a[j], a[i]
			}
			return objVal(o)
		}
		n := r.lengthOf(o)
		for lower := int64(0); lower < n/2; lower++ {
			upper := n - 1 - lower
			le, ue := r.hasIdx(o, lower), r.hasIdx(o, upper)
			var lv, uv Value
			if le {
				lv = r.getIdx(o, lower)
			}
			if ue {
				uv = r.getIdx(o, upper)
			}
			switch {
			case le && ue:
				r.setIdx(o, lower, uv)
				r.setIdx(o, upper, lv)
			case ue:
				r.setIdx(o, lower, uv)
				r.deleteIdx(o, upper)
			case le:
				r.deleteIdx(o, lower)
				r.setIdx(o, upper, lv)
			}
		}
		return objVal(o)
	})
	r.defineFunc(proto, "shift", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if len(o.arr) > 0 && movable(o) {
			v := o.arr[0]
			if v.isEmpty() {
				v = Undefined
			}
			o.arr[0] = Undefined
			o.arr = o.arr[1:] // (the space before it goes when a push finds none after)
			return v
		}
		n := r.lengthOf(o)
		if n == 0 {
			r.setLength(o, 0)
			return Undefined
		}
		first := r.getIdx(o, 0)
		for k := int64(1); k < n; k++ {
			if r.hasIdx(o, k) {
				r.setIdx(o, k-1, r.getIdx(o, k))
			} else {
				r.deleteIdx(o, k-1)
			}
		}
		r.deleteIdx(o, n-1)
		r.setLength(o, n-1)
		return first
	})
	r.defineFunc(proto, "unshift", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		argc := int64(len(args))
		if movable(o) && int64(len(o.arr))+argc < math.MaxInt32 {
			o.arr = slices.Insert(o.arr, 0, args...)
			return Number(float64(len(o.arr)))
		}
		n := r.lengthOf(o)
		if argc > 0 {
			if n+argc > 1<<53-1 {
				panic(r.newTypeError("array too long"))
			}
			for k := n; k > 0; k-- {
				if r.hasIdx(o, k-1) {
					r.setIdx(o, k+argc-1, r.getIdx(o, k-1))
				} else {
					r.deleteIdx(o, k+argc-1)
				}
			}
			for j, v := range args {
				r.setIdx(o, int64(j), v)
			}
		}
		r.setLength(o, n+argc)
		return Number(float64(n + argc))
	})
	r.defineFunc(proto, "slice", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		k := relIndex(r, arg(args, 0), n, 0)
		final := relIndex(r, arg(args, 1), n, n)
		count := max(final-k, 0)
		if o.flags&objFastArray != 0 && o.class == classArray && !o.isExotic() && o.proto == r.arrayProto && r.isPlainArrayCtor(o) && final <= int64(len(o.arr)) {
			vals := make([]Value, count)
			copy(vals, o.arr[k:k+count])
			return objVal(r.newArrayFrom(vals))
		}
		a := r.arraySpeciesCreate(o, count)
		i := int64(0)
		for ; k < final; k++ {
			if r.hasIdx(o, k) {
				r.createDataPropertyOrThrow(a, r.keyOf(i), r.getIdx(o, k))
			}
			i++
		}
		r.setLength(a, i)
		return objVal(a)
	})
	r.defineFunc(proto, "sort", 1, func(r *Runtime, this Value, args []Value) Value {
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !cmp.isCallable() {
			panic(r.newTypeError("The comparison function must be either a function or undefined: %s", r.noSideEffectsToString(cmp)))
		}
		o := r.toObject(this)
		n := r.lengthOf(o)
		vals, holes := r.sortIndexedProperties(o, n, cmp, true)
		i := int64(0)
		for ; i < int64(len(vals)); i++ {
			r.setIdx(o, i, vals[i])
		}
		_ = holes
		for ; i < n; i++ {
			if r.hasIdx(o, i) {
				r.deleteIdx(o, i)
			}
		}
		return objVal(o)
	})
	r.defineFunc(proto, "splice", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		start := relIndex(r, arg(args, 0), n, 0)
		var delCount int64
		var items []Value
		switch len(args) {
		case 0:
		case 1:
			delCount = n - start
		default:
			dc := r.toIntegerOrInfinity(args[1])
			delCount = int64(math.Max(0, math.Min(dc, float64(n-start))))
			items = args[2:]
		}
		itemCount := int64(len(items))
		if n+itemCount-delCount > 1<<53-1 {
			panic(r.newTypeError("array too long"))
		}
		if movable(o) && int64(len(o.arr)) == n && n+itemCount < math.MaxInt32 && o.proto == r.arrayProto && r.isPlainArrayCtor(o) {
			return objVal(r.newArrayFrom(spliceValues(&o.arr, int(start), int(delCount), items)))
		}
		a := r.arraySpeciesCreate(o, delCount)
		for k := int64(0); k < delCount; k++ {
			if r.hasIdx(o, start+k) {
				r.createDataPropertyOrThrow(a, r.keyOf(k), r.getIdx(o, start+k))
			}
		}
		r.setLength(a, delCount)
		if itemCount < delCount {
			for k := start; k < n-delCount; k++ {
				from, to := k+delCount, k+itemCount
				if r.hasIdx(o, from) {
					r.setIdx(o, to, r.getIdx(o, from))
				} else {
					r.deleteIdx(o, to)
				}
			}
			for k := n; k > n-delCount+itemCount; k-- {
				r.deleteIdx(o, k-1)
			}
		} else if itemCount > delCount {
			for k := n - delCount; k > start; k-- {
				from, to := k+delCount-1, k+itemCount-1
				if r.hasIdx(o, from) {
					r.setIdx(o, to, r.getIdx(o, from))
				} else {
					r.deleteIdx(o, to)
				}
			}
		}
		for i, v := range items {
			r.setIdx(o, start+int64(i), v)
		}
		r.setLength(o, n-delCount+itemCount)
		return objVal(a)
	})
	r.defineFunc(proto, "toReversed", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		a := r.arrayCreate(n, nil)
		for k := int64(0); k < n; k++ {
			r.createDataPropertyOrThrow(a, r.keyOf(k), r.getIdx(o, n-1-k))
		}
		return objVal(a)
	})
	r.defineFunc(proto, "toSorted", 1, func(r *Runtime, this Value, args []Value) Value {
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !cmp.isCallable() {
			panic(r.newTypeError("The comparison function must be either a function or undefined: %s", r.noSideEffectsToString(cmp)))
		}
		o := r.toObject(this)
		n := r.lengthOf(o)
		a := r.arrayCreate(n, nil)
		vals, _ := r.sortIndexedProperties(o, n, cmp, false)
		for k, v := range vals {
			r.createDataPropertyOrThrow(a, r.keyOf(int64(k)), v)
		}
		return objVal(a)
	})
	r.defineFunc(proto, "toSpliced", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		start := relIndex(r, arg(args, 0), n, 0)
		var skip int64
		var items []Value
		switch len(args) {
		case 0:
		case 1:
			skip = n - start
		default:
			dc := r.toIntegerOrInfinity(args[1])
			skip = int64(math.Max(0, math.Min(dc, float64(n-start))))
			items = args[2:]
		}
		newLen := n + int64(len(items)) - skip
		if newLen > 1<<53-1 {
			panic(r.newTypeError("array too long"))
		}
		a := r.arrayCreate(newLen, nil)
		i := int64(0)
		for ; i < start; i++ {
			r.createDataPropertyOrThrow(a, r.keyOf(i), r.getIdx(o, i))
		}
		for _, v := range items {
			r.createDataPropertyOrThrow(a, r.keyOf(i), v)
			i++
		}
		for rd := start + skip; i < newLen; i++ {
			r.createDataPropertyOrThrow(a, r.keyOf(i), r.getIdx(o, rd))
			rd++
		}
		return objVal(a)
	})
	r.defineFunc(proto, "with", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		n := r.lengthOf(o)
		rel := r.toIntegerOrInfinity(arg(args, 0))
		idx := rel
		if rel < 0 {
			idx = float64(n) + rel
		}
		if idx >= float64(n) || idx < 0 {
			panic(r.newRangeError("invalid array index"))
		}
		a := r.arrayCreate(n, nil)
		for k := int64(0); k < n; k++ {
			v := arg(args, 1)
			if k != int64(idx) {
				v = r.getIdx(o, k)
			}
			r.createDataPropertyOrThrow(a, r.keyOf(k), v)
		}
		return objVal(a)
	})
	uns := r.newObjectProto(nil, classObject)
	for _, name := range []string{"at", "copyWithin", "entries", "fill", "find", "findIndex", "findLast", "findLastIndex", "flat", "flatMap", "includes", "keys", "toReversed", "toSorted", "toSpliced", "values"} {
		r.createDataProperty(uns, r.atoms.internGo(name), True)
	}
	r.setOwn(proto, symUnscopables, objVal(uns), propConfigurable)
}

// movable reports whether the elements of o may be moved as a block: it is
// a fast array that nothing keeps from changing, and its holes show no
// element of a prototype.
func movable(o *Object) bool {
	if o.flags&objFastArray == 0 || o.class != classArray || o.isExotic() || o.flags&objLengthReadonly != 0 || o.flags&objExtensible == 0 {
		return false
	}
	for p := o.proto; p != nil; p = p.proto {
		if p.isExotic() || len(p.arr) > 0 || p.shape.hasIndex {
			return false
		}
	}
	return true
}

// spliceValues replaces del values at start by items and returns them. Of
// the values before and after, it moves the fewer.
func spliceValues(arr *[]Value, start, del int, items []Value) []Value {
	a := *arr
	removed := slices.Clone(a[start : start+del])
	switch less := del - len(items); {
	case less >= 0 && start < len(a)-start-del:
		copy(a[less:], a[:start])
		setAll(a[:less], Undefined)
		a = a[less:]
		copy(a[start:], items)
	case less >= 0:
		copy(a[start:], items)
		n := start + len(items) + copy(a[start+len(items):], a[start+del:])
		setAll(a[n:], Undefined)
		a = a[:n]
	default:
		copy(a[start:], items[:del])
		a = slices.Insert(a, start+del, items[del:]...)
	}
	*arr = a
	return removed
}

func setAll(vs []Value, v Value) {
	for i := range vs {
		vs[i] = v
	}
}

func (r *Runtime) isPlainArrayCtor(o *Object) bool {
	if o.shape.find(atomConstructor) >= 0 {
		return false
	}
	i := r.arrayProto.shape.find(atomConstructor)
	if i < 0 || !r.arrayProto.slots[i].IsObject() || r.arrayProto.slots[i].obj() != r.arrayCtor {
		return false
	}
	j := r.arrayCtor.shape.find(symSpecies)
	if j < 0 {
		return false
	}
	return true
}

func (r *Runtime) arrayHasHoles(o *Object) bool {
	for _, v := range o.arr {
		if v.isEmpty() {
			return true
		}
	}
	return false
}

// sortIndexedProperties implements §23.1.3.30.1 SortIndexedProperties
// with SortCompare; skipHoles controls whether holes are skipped.
func (r *Runtime) sortIndexedProperties(o *Object, n int64, cmp Value, skipHoles bool) ([]Value, int64) {
	var vals []Value
	holes := int64(0)
	for k := int64(0); k < n; k++ {
		if skipHoles {
			if r.hasIdx(o, k) {
				vals = append(vals, r.getIdx(o, k))
			} else {
				holes++
			}
		} else {
			vals = append(vals, r.getIdx(o, k))
		}
	}
	// undefined values go last
	var defined []Value
	undef := 0
	for _, v := range vals {
		if v.IsUndefined() {
			undef++
		} else {
			defined = append(defined, v)
		}
	}
	r.sortValues(defined, cmp)
	for i := 0; i < undef; i++ {
		defined = append(defined, Undefined)
	}
	return defined, holes
}

// sortValues sorts with SortCompare (stable merge sort).
func (r *Runtime) sortValues(vals []Value, cmp Value) {
	less := func(a, b Value) bool {
		if !cmp.IsUndefined() {
			v := r.toNumber(r.call(cmp, Undefined, a, b))
			return v < 0
		}
		if a.IsNumber() && b.IsNumber() {
			// compare as strings
			if a.num() == b.num() {
				return false
			}
		}
		return r.toString(a).Compare(r.toString(b)) < 0
	}
	if cmp.IsUndefined() {
		// precompute strings
		type pair struct {
			s *String
			v Value
		}
		ps := make([]pair, len(vals))
		for i, v := range vals {
			ps[i] = pair{r.toString(v), v}
		}
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].s.Compare(ps[j].s) < 0 })
		for i := range ps {
			vals[i] = ps[i].v
		}
		return
	}
	mergeSort(vals, less)
}

func mergeSort(a []Value, less func(a, b Value) bool) {
	if len(a) < 2 {
		return
	}
	tmp := make([]Value, len(a))
	var rec func(lo, hi int)
	rec = func(lo, hi int) {
		if hi-lo < 2 {
			return
		}
		if hi-lo <= 8 {
			for i := lo + 1; i < hi; i++ {
				for j := i; j > lo && less(a[j], a[j-1]); j-- {
					a[j], a[j-1] = a[j-1], a[j]
				}
			}
			return
		}
		mid := (lo + hi) / 2
		rec(lo, mid)
		rec(mid, hi)
		if !less(a[mid], a[mid-1]) {
			return
		}
		copy(tmp[lo:hi], a[lo:hi])
		i, j, k := lo, mid, lo
		for i < mid && j < hi {
			if less(tmp[j], tmp[i]) {
				a[k] = tmp[j]
				j++
			} else {
				a[k] = tmp[i]
				i++
			}
			k++
		}
		for i < mid {
			a[k] = tmp[i]
			i++
			k++
		}
		for j < hi {
			a[k] = tmp[j]
			j++
			k++
		}
	}
	rec(0, len(a))
}

func (r *Runtime) enterJoin(o *Object) bool {
	for _, x := range r.joinStack {
		if x == o {
			return true
		}
	}
	if len(r.joinStack) > 1000 {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	r.joinStack = append(r.joinStack, o)
	return false
}

func (r *Runtime) leaveJoin(o *Object) {
	r.joinStack[len(r.joinStack)-1] = nil
	r.joinStack = r.joinStack[:len(r.joinStack)-1]
}

// arrayJoin implements Array.prototype.join with cycle detection.
func (r *Runtime) arrayJoin(o *Object, sepv Value) *String {
	n := r.lengthOf(o)
	sep := asciiString(",")
	if !sepv.IsUndefined() {
		sep = r.toString(sepv)
	}
	if r.enterJoin(o) {
		return emptyString
	}
	defer r.leaveJoin(o)
	var b stringBuilder
	for k := int64(0); k < n; k++ {
		if k > 0 {
			b.writeString(sep)
		}
		v := r.getIdx(o, k)
		if !v.IsNullish() {
			b.writeString(r.toString(v))
		}
		if b.len() > maxStringLength {
			panic(r.newRangeError("Invalid string length"))
		}
	}
	return b.String()
}
