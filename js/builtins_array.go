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
	if a := o.dense(); a != nil && !o.isExotic() && i < int64(len(a.arr)) {
		if v := a.arr[i]; !v.isEmpty() {
			return v
		}
	}
	return r.get(o, r.keyOf(i), objVal(o))
}

func (r *Runtime) hasIdx(o *Object, i int64) bool {
	return hasElem(o, float64(i)) || r.hasProperty(o, r.keyOf(i))
}

// hasElem reports whether o is an array with the element k in arr.
func hasElem(o *Object, k float64) bool {
	i := int(k)
	a := o.dense()
	return a != nil && !o.isExotic() && float64(i) == k && i >= 0 && i < len(a.arr) && !a.arr[i].isEmpty()
}

// skipOthers returns the first index from k on, below n, where o may have x
// or lacks an element.
func skipOthers(o *Object, x Value, k, n int64) int64 {
	a := o.dense()
	if a == nil || o.isExotic() || k < 0 {
		return k
	}
	if m := int64(len(a.arr)); m < n {
		n = m
	}
	if k >= n {
		return k
	}
	return k + int64(indexValue(a.arr[k:n], x))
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
	if orig.proto == r.arrayProto && !orig.isExotic() && r.isPlainArrayCtor(orig) {
		return r.arrayCreate(n, nil)
	}
	c := r.get(orig, atomConstructor, objVal(orig))
	if c.isConstructor() {
		// (the Array of another realm is as good as this one's)
		if re := r.objectRealm(c.obj()); re != nil && re != r.realm && c.obj() == re.arrayCtor {
			c = Undefined
		}
	}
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
		panic(r.newTypeError("object.constructor[Symbol.species] is not a constructor"))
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
		if len(args) == 1 && args[0].IsNumber() {
			l := args[0]
			n := toUint32f(l.num())
			if float64(n) != l.num() {
				panic(r.newRangeError("Invalid array length"))
			}
			return objVal(r.arrayCreate(int64(n), p))
		}
		a := r.newArrayOf(args)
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
	r.arraySpecies = ctor.slots[ctor.shape.find(symSpecies)].accessor().get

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

	r.defineJS(proto, "at", 1)
	r.defineFunc(proto, "concat", 1, func(r *Runtime, this Value, args []Value) Value {
		if a := r.concatPlain(this, args); a != nil {
			return objVal(a)
		}
		if this.IsNullish() {
			panic(r.newTypeError("Array.prototype.concat called on null or undefined"))
		}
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
				src, dst := eo.dense(), a.dense()
				if src != nil && dst != nil && !eo.isExotic() && !a.isExotic() && a.class == classArray &&
					int64(len(dst.arr)) == n && int64(len(src.arr)) == l && !hasIndexedPrototype(eo) &&
					a.flags&(objExtensible|objLengthReadonly) == objExtensible {
					dst.arr = append(dst.arr, src.arr...)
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

	for _, name := range []string{"every", "some", "forEach", "map", "filter", "find", "findIndex", "findLast", "findLastIndex", "flatMap", "reduce", "reduceRight"} {
		r.defineJS(proto, name, 1)
	}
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
		r.flatten(a, o, n, 0, depth)
		return objVal(a)
	})
	r.defineJS(proto, "includes", 1)
	r.defineJS(proto, "indexOf", 1)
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
		if a := o.dense(); a != nil && o.class == classArray && !o.isExotic() && o.flags&objLengthReadonly == 0 && len(a.arr) > 0 {
			n := len(a.arr) - 1
			v := a.arr[n]
			if !v.isEmpty() {
				a.arr[n] = Undefined
				a.arr = a.arr[:n]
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
		if a := movable(o); a != nil {
			a.makeRoom(len(args))
			a.arr = append(a.arr, args...)
			return Number(float64(len(a.arr)))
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
	r.defineFunc(proto, "reverse", 0, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if a := o.dense(); a != nil && o.class == classArray && !o.isExotic() && !hasHoles(a.arr) {
			slices.Reverse(a.arr)
			return objVal(o)
		}
		n := r.lengthOf(o)
		for lower := int64(0); lower < n/2; lower++ {
			upper := n - 1 - lower
			le := r.hasIdx(o, lower)
			var lv, uv Value
			if le {
				lv = r.getIdx(o, lower)
			}
			ue := r.hasIdx(o, upper)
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
		if a := movable(o); a != nil && len(a.arr) > 0 {
			v := a.arr[0]
			if v.isEmpty() {
				v = Undefined
			}
			a.arr[0] = Undefined
			a.arr = a.arr[1:] // (the space before it goes when a push finds none after)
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
		if a := movable(o); a != nil && int64(len(a.arr))+argc < math.MaxInt32 {
			a.arr = slices.Insert(a.arr, 0, args...)
			return Number(float64(len(a.arr)))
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
		if a := o.dense(); a != nil && o.class == classArray && !o.isExotic() && o.proto == r.arrayProto && !hasIndexedPrototype(o) && r.isPlainArrayCtor(o) && final <= int64(len(a.arr)) {
			return objVal(r.newArrayOf(a.arr[k : k+count]))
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
		if n < 2 {
			return objVal(o)
		}
		vals := r.sortIndexedProperties(o, n, cmp, true)
		i := int64(0)
		for ; i < int64(len(vals)); i++ {
			r.setIdx(o, i, vals[i])
		}
		for ; i < n; i++ {
			r.deleteIdx(o, i)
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
		if a := movable(o); a != nil && int64(len(a.arr)) == n && n+itemCount < math.MaxInt32 && o.proto == r.arrayProto && r.isPlainArrayCtor(o) {
			return objVal(r.newArrayFrom(spliceValues(&a.arr, int(start), int(delCount), items)))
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
		if n > maxArrayIndex {
			panic(r.newRangeError("Invalid array length"))
		}
		return objVal(r.newArrayFrom(r.sortIndexedProperties(o, n, cmp, false)))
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

// makeRoom has the array a have room for n more elements.
func (a *arrayObject) makeRoom(n int) {
	if cap(a.arr) == 0 && n < 4 {
		n = 4 // rather than 1, 2 and 4
	}
	a.arr = slices.Grow(a.arr, n)
}

// movable returns the dense array if its elements may move as a block.
// Its holes must not expose elements of a prototype.
func movable(o *Object) *arrayObject {
	a := o.dense()
	if a == nil || o.class != classArray || o.isExotic() || o.flags&objLengthReadonly != 0 || o.flags&objExtensible == 0 {
		return nil
	}
	if hasIndexedPrototype(o) {
		return nil
	}
	return a
}

func hasIndexedPrototype(o *Object) bool {
	for p := o.proto; p != nil; p = p.proto {
		if p.isExotic() || len(p.elements()) > 0 || p.shape.hasIndex {
			return true
		}
	}
	return false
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

// isPlainArrayCtor reports whether the species of o, an array with the
// prototype arrayProto, is Array.
func (r *Runtime) isPlainArrayCtor(o *Object) bool {
	if o.shape.find(atomConstructor) >= 0 {
		return false
	}
	i := r.arrayProto.shape.find(atomConstructor)
	if i < 0 || !r.arrayProto.slots[i].IsObject() || r.arrayProto.slots[i].obj() != r.arrayCtor {
		return false
	}
	j := r.arrayCtor.shape.find(symSpecies)
	return j >= 0 && r.arrayCtor.slots[j].isAccessor() && r.arrayCtor.slots[j].accessor().get == r.arraySpecies
}

func hasHoles(vals []Value) bool {
	for i := range vals {
		if vals[i].isEmpty() {
			return true
		}
	}
	return false
}

// flatten implements FlattenIntoArray (§23.1.3.13.1) without a function.
func (r *Runtime) flatten(target, src *Object, srcLen, start int64, depth float64) int64 {
	ti := start
	for si := int64(0); si < srcLen; si++ {
		if !r.hasIdx(src, si) {
			continue
		}
		el := r.getIdx(src, si)
		if depth > 0 && r.isArray(el) {
			if len(r.frames) > r.maxDepth {
				panic(r.newRangeError("Maximum call stack size exceeded"))
			}
			ti = r.flatten(target, el.obj(), r.lengthOf(el.obj()), ti, depth-1)
		} else {
			r.createDataPropertyOrThrow(target, r.keyOf(ti), el)
			ti++
		}
	}
	return ti
}

// sortIndexedProperties implements §23.1.3.30.1 SortIndexedProperties
// with SortCompare; skipHoles controls whether holes are skipped.
func (r *Runtime) sortIndexedProperties(o *Object, n int64, cmp Value, skipHoles bool) []Value {
	// Collect defined values once and append undefined values after the
	// comparison calls. No user code may see the sort's work buffer.
	var vals []Value
	var undef int
	if a := o.dense(); a != nil && o.class == classArray && !o.isExotic() &&
		int64(len(a.arr)) == n && !hasIndexedPrototype(o) {
		if !skipHoles || !hasHoles(a.arr) {
			vals = make([]Value, 0, len(a.arr))
		}
		for _, v := range a.arr {
			if v.isEmpty() && skipHoles {
				continue
			}
			if v.isEmpty() || v.IsUndefined() {
				undef++
			} else {
				vals = append(vals, v)
			}
		}
	} else {
		for k := int64(0); k < n; k++ {
			if skipHoles && !r.hasIdx(o, k) {
				continue
			}
			if v := r.getIdx(o, k); v.IsUndefined() {
				undef++
			} else {
				vals = append(vals, v)
			}
		}
	}
	vals = r.sortValues(vals, cmp)
	if undef > 0 {
		vals = slices.Grow(vals, undef)
		for range undef {
			vals = append(vals, Undefined)
		}
	}
	return vals
}

// sortValues sorts with SortCompare. It may change vals.
func (r *Runtime) sortValues(vals []Value, cmp Value) []Value {
	if len(vals) < 2 {
		return vals
	}
	if !cmp.IsUndefined() {
		return r.callJS("$mergeSort", objVal(r.newArrayFrom(vals)), cmp).obj().elements()
	}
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
	return vals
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

// arrayAt is o.at(i) for the length n of o.
func (r *Runtime) arrayAt(o *Object, n int64, i Value) Value {
	k := r.toIntegerOrInfinity(i)
	if k < 0 {
		k += float64(n)
	}
	if k < 0 || k >= float64(n) {
		return Undefined
	}
	return r.getIdx(o, int64(k))
}

// arrayIncludes is o.includes(x, from) for the length n of o.
func (r *Runtime) arrayIncludes(o *Object, n int64, x, from Value) Value {
	if n == 0 {
		return False
	}
	nan := x.IsNumber() && x.num() != x.num()
	for k := relIndex(r, from, n, 0); k < n; k++ {
		if !nan {
			k = skipOthers(o, x, k, n)
		}
		if k < n && sameValueZero(r.getIdx(o, k), x) {
			return True
		}
	}
	return False
}

// arrayIndexOf is o.indexOf(x, from) for the length n of o.
func (r *Runtime) arrayIndexOf(o *Object, n int64, x, from Value) Value {
	if n == 0 {
		return Int(-1)
	}
	for k := relIndex(r, from, n, 0); k < n; k++ {
		k = skipOthers(o, x, k, n)
		if k < n && r.hasIdx(o, k) && strictEquals(r.getIdx(o, k), x) {
			return Number(float64(k))
		}
	}
	return Int(-1)
}

// concatPlain is this.concat(...args) if that is an array, and the arrays among
// args are as their literals make them. It is nil otherwise.
func (r *Runtime) concatPlain(this Value, args []Value) *Object {
	if !this.IsObject() || this.obj().proto != r.arrayProto || !r.isPlainArrayCtor(this.obj()) || hasIndexedPrototype(this.obj()) ||
		r.arrayProto.shape.find(symIsConcatSpreadable) >= 0 || r.objectProto.shape.find(symIsConcatSpreadable) >= 0 || r.arrayProto.proto != r.objectProto {
		return nil
	}
	n := 0
	for i := -1; i < len(args); i++ {
		v := this
		if i >= 0 {
			v = args[i]
		}
		if !v.IsObject() {
			n++
			continue
		}
		o := v.obj()
		if o.class != classArray || o.flags&objFastArray == 0 || o.isExotic() || o.proto != r.arrayProto || o.shape != r.rootShape {
			return nil
		}
		n += len(o.elements())
	}
	a, to := objectWith[arrayObject](n)
	i := copy(to, this.obj().elements())
	for _, v := range args {
		if v.IsObject() {
			i += copy(to[i:], v.obj().elements())
		} else {
			to[i] = v
			i++
		}
	}
	return a.init(r.rootShape, r.arrayProto, to)
}
