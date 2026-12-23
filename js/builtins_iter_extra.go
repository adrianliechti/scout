package js

import (
	"math"
	"slices"
)

// Iterator.concat (iterator sequencing), Iterator.zip / Iterator.zipKeyed
// (joint iteration), Iterator.prototype.chunks / windows (iterator
// chunking) and Iterator.prototype.includes.

// newIterHelper creates an %IteratorHelperPrototype% object running next.
func (r *Runtime) newIterHelper(u *iterRecord, next func() (Value, bool)) (*Object, *iterHelper) {
	h := &iterHelper{underlying: u, next: next}
	o := r.newObjectProto(r.iteratorHelperProto, classIterator)
	o.extend().internal = h
	return o, h
}

// directIter implements GetIteratorDirect.
func (r *Runtime) directIter(o *Object) *iterRecord {
	return &iterRecord{iter: o, next: r.get(o, atomNext, objVal(o))}
}

// closeAll implements IteratorCloseAll: the iterators are closed in reverse
// order; after a throw completion the remaining closes ignore errors.
func (r *Runtime) closeAll(open []*iterRecord, exc *Exception) {
	for i := len(open) - 1; i >= 0; i-- {
		if exc != nil {
			r.iteratorCloseQuiet(open[i])
			continue
		}
		it := open[i]
		if e := r.tryCall(func() { r.iteratorClose(it) }); e != nil {
			exc = e
		}
	}
	if exc != nil {
		panic(exc)
	}
}

// flattenableNoStrings is GetIteratorFlattenable(v, reject-primitives).
func (r *Runtime) flattenableNoStrings(v Value) *iterRecord {
	if v.k != KindObject {
		panic(r.newTypeError("%s is not an iterable object", r.safeToString(v)))
	}
	return r.getIteratorFlattenable(v)
}

func (r *Runtime) initIteratorExtras(ip, ctor *Object) {
	thisObj := func(this Value, name string) *Object {
		if this.k != KindObject {
			panic(r.newTypeError("Iterator.prototype.%s called on non-object", name))
		}
		return this.obj()
	}
	// argument errors close the iterator before its next method is read
	argError := func(o *Object, exc *Exception) {
		r.iteratorCloseQuiet(&iterRecord{iter: o})
		panic(exc)
	}
	sizeArg := func(o *Object, v Value, what string) int {
		if v.k != KindNumber {
			argError(o, r.newTypeError("%s must be a number", what))
		}
		if n := v.n; n != math.Trunc(n) || math.IsInf(n, 0) {
			argError(o, r.newTypeError("%s must be an integer", what))
		}
		if v.n < 1 || v.n > 1<<32-1 {
			argError(o, r.newRangeError("%s must be between 1 and 2^32-1", what))
		}
		return int(v.n)
	}

	r.defineFunc(ip, "includes", 1, func(r *Runtime, this Value, args []Value) Value {
		o := thisObj(this, "includes")
		search := arg(args, 0)
		skip := 0.0
		if s := arg(args, 1); s.k != KindUndefined {
			switch {
			case s.k != KindNumber:
				argError(o, r.newTypeError("skippedElements must be a number"))
			case math.IsInf(s.n, 1):
			case s.n != math.Trunc(s.n) && !math.IsInf(s.n, -1):
				argError(o, r.newTypeError("skippedElements must be an integer"))
			case s.n < 0 || s.n > 1<<53-1:
				argError(o, r.newRangeError("skippedElements out of range"))
			}
			skip = s.n + 0 // -0 → 0
		}
		u := r.directIter(o)
		for skipped := 0.0; ; {
			v, ok := r.iterStep(u)
			if !ok {
				return False
			}
			if skipped < skip {
				skipped++
				continue
			}
			if sameValueZero(v, search) {
				r.iteratorClose(u)
				return True
			}
		}
	})

	r.defineFunc(ip, "chunks", 1, func(r *Runtime, this Value, args []Value) Value {
		o := thisObj(this, "chunks")
		size := sizeArg(o, arg(args, 0), "chunkSize")
		u := r.directIter(o)
		finished := false
		h, _ := r.newIterHelper(u, func() (Value, bool) {
			if finished {
				return Undefined, true
			}
			var buf []Value
			for {
				v, ok := r.iterStep(u)
				if !ok {
					finished = true
					if len(buf) > 0 {
						return objVal(r.newArrayFrom(buf)), false
					}
					return Undefined, true
				}
				buf = append(buf, v)
				if len(buf) == size {
					return objVal(r.newArrayFrom(buf)), false
				}
			}
		})
		return objVal(h)
	})

	r.defineFunc(ip, "windows", 1, func(r *Runtime, this Value, args []Value) Value {
		o := thisObj(this, "windows")
		size := sizeArg(o, arg(args, 0), "windowSize")
		partial := false
		switch us := arg(args, 1); {
		case us.k == KindUndefined:
		case us.k == KindString && us.str().String() == "only-full":
		case us.k == KindString && us.str().String() == "allow-partial":
			partial = true
		default:
			argError(o, r.newTypeError("undersized must be \"only-full\" or \"allow-partial\""))
		}
		u := r.directIter(o)
		finished := false
		var buf []Value
		h, _ := r.newIterHelper(u, func() (Value, bool) {
			if finished {
				return Undefined, true
			}
			for {
				v, ok := r.iterStep(u)
				if !ok {
					finished = true
					if partial && len(buf) > 0 && len(buf) < size {
						return objVal(r.newArrayFrom(slices.Clone(buf))), false
					}
					return Undefined, true
				}
				if len(buf) == size {
					buf = append(buf[:0], buf[1:]...)
				}
				buf = append(buf, v)
				if len(buf) == size {
					return objVal(r.newArrayFrom(slices.Clone(buf))), false
				}
			}
		})
		return objVal(h)
	})

	r.defineFunc(ctor, "concat", 0, func(r *Runtime, this Value, args []Value) Value {
		type source struct{ open, iterable Value }
		srcs := make([]source, len(args))
		for i, it := range args {
			if it.k != KindObject {
				panic(r.newTypeError("Iterator.concat: argument is not an object"))
			}
			m := r.getMethod(it, symIterator)
			if m.k == KindUndefined {
				panic(r.newTypeError("Iterator.concat: argument is not iterable"))
			}
			srcs[i] = source{m, it}
		}
		idx := 0
		var cur *iterRecord
		o, h := r.newIterHelper(nil, func() (Value, bool) {
			for idx < len(srcs) {
				if cur == nil {
					it := r.call(srcs[idx].open, srcs[idx].iterable)
					if it.k != KindObject {
						panic(r.newTypeError("iterator is not an object"))
					}
					cur = r.directIter(it.obj())
				}
				if v, ok := r.iterStep(cur); ok {
					return v, false
				}
				cur = nil
				idx++
			}
			return Undefined, true
		})
		h.onReturn = func() {
			if c := cur; c != nil {
				cur = nil
				r.iteratorClose(c)
			}
		}
		return objVal(o)
	})

	r.defineFunc(ctor, "zip", 1, func(r *Runtime, this Value, args []Value) Value {
		iterables := arg(args, 0)
		if iterables.k != KindObject {
			panic(r.newTypeError("Iterator.zip: iterables is not an object"))
		}
		mode, padOpt := r.zipOptions(arg(args, 1))
		input := r.getIterator(iterables, false)
		var iters []*iterRecord
		for {
			var v Value
			var ok bool
			if e := r.tryCall(func() { v, ok = r.iterStep(input) }); e != nil {
				r.closeAll(iters, e)
			}
			if !ok {
				break
			}
			var it *iterRecord
			if e := r.tryCall(func() { it = r.flattenableNoStrings(v) }); e != nil {
				r.closeAll(append([]*iterRecord{input}, iters...), e)
			}
			iters = append(iters, it)
		}
		padding := make([]Value, len(iters))
		if mode == "longest" && padOpt.k != KindUndefined {
			var pit *iterRecord
			if e := r.tryCall(func() { pit = r.getIterator(padOpt, false) }); e != nil {
				r.closeAll(iters, e)
			}
			using := true
			for i := range padding {
				if !using {
					break
				}
				var v Value
				var ok bool
				if e := r.tryCall(func() { v, ok = r.iterStep(pit) }); e != nil {
					r.closeAll(iters, e)
				}
				if ok {
					padding[i] = v
				} else {
					using = false
				}
			}
			if using {
				if e := r.tryCall(func() { r.iteratorClose(pit) }); e != nil {
					r.closeAll(iters, e)
				}
			}
		}
		return r.iteratorZip(iters, mode, padding, func(vals []Value) Value {
			return objVal(r.newArrayFrom(vals))
		})
	})

	r.defineFunc(ctor, "zipKeyed", 1, func(r *Runtime, this Value, args []Value) Value {
		iterables := arg(args, 0)
		if iterables.k != KindObject {
			panic(r.newTypeError("Iterator.zipKeyed: iterables is not an object"))
		}
		obj := iterables.obj()
		mode, padOpt := r.zipOptions(arg(args, 1))
		var iters []*iterRecord
		var keys []Atom
		for _, key := range r.ownPropertyKeys(obj) {
			var desc PropertyDescriptor
			var has bool
			if e := r.tryCall(func() { desc, has = r.getOwnProperty(obj, key) }); e != nil {
				r.closeAll(iters, e)
			}
			if !has || !desc.Enumerable {
				continue
			}
			var v Value
			if e := r.tryCall(func() { v = r.get(obj, key, iterables) }); e != nil {
				r.closeAll(iters, e)
			}
			if v.k == KindUndefined {
				continue
			}
			var it *iterRecord
			if e := r.tryCall(func() { it = r.flattenableNoStrings(v) }); e != nil {
				r.closeAll(iters, e)
			}
			keys = append(keys, key)
			iters = append(iters, it)
		}
		padding := make([]Value, len(iters))
		if mode == "longest" && padOpt.k != KindUndefined {
			for i, key := range keys {
				if e := r.tryCall(func() { padding[i] = r.get(padOpt.obj(), key, padOpt) }); e != nil {
					r.closeAll(iters, e)
				}
			}
		}
		return r.iteratorZip(iters, mode, padding, func(vals []Value) Value {
			o := r.newObjectProto(nil, classObject)
			for i, k := range keys {
				r.createDataPropertyOrThrow(o, k, vals[i])
			}
			return objVal(o)
		})
	})
}

// zipOptions reads the options of Iterator.zip / zipKeyed.
func (r *Runtime) zipOptions(options Value) (mode string, padding Value) {
	mode = "shortest"
	if options.k == KindUndefined {
		return
	}
	if options.k != KindObject {
		panic(r.newTypeError("options must be an object"))
	}
	m := r.get(options.obj(), r.atoms.internGo("mode"), options)
	if m.k != KindUndefined {
		s := ""
		if m.k == KindString {
			s = m.str().String()
		}
		if s != "shortest" && s != "longest" && s != "strict" {
			panic(r.newTypeError("mode must be \"shortest\", \"longest\" or \"strict\""))
		}
		mode = s
	}
	if mode == "longest" {
		padding = r.get(options.obj(), r.atoms.internGo("padding"), options)
		if padding.k != KindUndefined && padding.k != KindObject {
			panic(r.newTypeError("padding must be an object"))
		}
	}
	return
}

// iterStepNoValue implements IteratorStep: it reports whether the iterator
// produced a result, without reading its value.
func (r *Runtime) iterStepNoValue(it *iterRecord) bool {
	res := r.call(it.next, objVal(it.iter))
	if res.k != KindObject {
		it.done = true
		panic(r.newTypeError("iterator result is not an object"))
	}
	if toBoolean(r.get(res.obj(), atomDone, res)) {
		it.done = true
		return false
	}
	return true
}

// iteratorZip implements IteratorZip.
func (r *Runtime) iteratorZip(iters []*iterRecord, mode string, padding []Value, finish func([]Value) Value) Value {
	n := len(iters)
	open := slices.Clone(iters)
	cur := slices.Clone(iters) // nil: exhausted (longest)
	remove := func(it *iterRecord) {
		open = slices.DeleteFunc(open, func(x *iterRecord) bool { return x == it })
	}
	o, h := r.newIterHelper(nil, func() (Value, bool) {
		if n == 0 {
			return Undefined, true
		}
		results := make([]Value, n)
		for i := 0; i < n; i++ {
			it := cur[i]
			if it == nil {
				results[i] = padding[i]
				continue
			}
			var v Value
			var ok bool
			if e := r.tryCall(func() { v, ok = r.iterStep(it) }); e != nil {
				remove(it)
				r.closeAll(open, e)
			}
			if ok {
				results[i] = v
				continue
			}
			remove(it)
			switch mode {
			case "shortest":
				r.closeAll(open, nil)
				return Undefined, true
			case "strict":
				if i != 0 {
					r.closeAll(open, r.newTypeError("Iterator.zip: iterators have different lengths"))
				}
				for k := 1; k < n; k++ {
					var more bool
					if e := r.tryCall(func() { more = r.iterStepNoValue(cur[k]) }); e != nil {
						remove(cur[k])
						r.closeAll(open, e)
					}
					if more {
						r.closeAll(open, r.newTypeError("Iterator.zip: iterators have different lengths"))
					}
					remove(cur[k])
				}
				return Undefined, true
			default: // longest
				if len(open) == 0 {
					return Undefined, true
				}
				cur[i] = nil
				results[i] = padding[i]
			}
		}
		return finish(results), false
	})
	h.onReturn = func() { r.closeAll(open, nil) }
	return objVal(o)
}
