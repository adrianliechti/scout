package js

import (
	"strconv"
	"unsafe"
)

// iterRecord is an Iterator Record (§7.4.1). For plain arrays iterated with
// the unmodified built-in iterator, arr is set and the iterator object is
// only materialized on demand.
type iterRecord struct {
	iter  *Object
	next  Value
	done  bool
	arr   *Object
	index int

	// list is set for a loop over a Map, a Set or a new iterator of one, if
	// scripts have not changed how these are iterated, and kind says what of
	// each entry the loop gets. For a pair of key and value that nobody will
	// see (reuse), it is the same array each time.
	list *mapCursor
	iterEntries
	own mapCursor

	spare *iterRecord // see Runtime.spareIter
}

// iterEntries is the part of an iterRecord that says what the loop gets.
type iterEntries struct {
	kind  int
	reuse bool
	pair  Value
}

// newIterRecord returns a record for a loop, perhaps that of one before.
func (r *Runtime) newIterRecord() *iterRecord {
	it := r.spareIter
	if it == nil {
		return &iterRecord{}
	}
	r.spareIter, it.spare = it.spare, nil
	return it
}

// freeIterRecord is for when the loop that has the record alone is over.
func (r *Runtime) freeIterRecord(it *iterRecord) {
	// (also without the pair: that belongs to a page, which may go away)
	*it = iterRecord{spare: r.spareIter}
	r.spareIter = it
}

// listIteration returns a record for a loop over o, if that is a Map or Set, or
// an iterator of one, and nobody can tell that no method is called for it.
func (r *Runtime) listIteration(o *Object) *iterRecord {
	if o.shape != r.rootShape || o.isExotic() {
		return nil
	}
	switch {
	case o.class == classMap && o.proto == r.mapProto && r.plainMaps():
		return r.listRecord(o.internal().(*orderedMap), iterKindEntries)
	case o.class == classSet && o.proto == r.setProto && r.plainSets():
		return r.listRecord(o.internal().(*orderedMap), iterKindValues)
	case o.class == classIterator:
		proto, next := o.proto, r.mapIterNextFn
		if proto == nil || proto != r.mapIteratorProto && proto != r.setIteratorProto || proto.proto != r.iteratorProto ||
			proto.shape.find(symIterator) >= 0 || !r.hasMethod(r.iteratorProto, symIterator, r.iteratorSelf) {
			return nil
		}
		if proto == r.setIteratorProto {
			next = r.setIterNextFn
		}
		if l, ok := o.internal().(*mapIterState); ok && r.hasMethod(proto, atomNext, next) {
			it := r.newIterRecord()
			it.list, it.kind, it.iter = &l.c, l.kind, o
			return it
		}
	}
	return nil
}

// listRecord returns a record for a loop over the entries of m.
func (r *Runtime) listRecord(m *orderedMap, kind int) *iterRecord {
	it := r.newIterRecord()
	it.own, it.kind = m.cursor(), kind
	it.list = &it.own
	return it
}

func (r *Runtime) hasMethod(o *Object, key Atom, f *Object) bool {
	i := o.shape.find(key)
	return i >= 0 && o.slots[i].IsObject() && o.slots[i].obj() == f
}

// plainArrays says that plain arrays are iterated as they are by default, and
// plainMaps and plainSets that maps and sets are.
func (r *Runtime) plainArrays() bool {
	return r.plainly(plainArray, r.arrayProto, r.arrayIteratorProto, r.arrayProtoValues, r.arrayIterNext)
}

func (r *Runtime) plainMaps() bool {
	return r.plainly(plainMap, r.mapProto, r.mapIteratorProto, r.mapEntries, r.mapIterNextFn)
}

func (r *Runtime) plainSets() bool {
	return r.plainly(plainSet, r.setProto, r.setIteratorProto, r.setValues, r.setIterNextFn)
}

// plainly says that proto has the function values, and the prototype iter of
// its iterators next, for the iteration that r.plain[i] is for.
func (r *Runtime) plainly(i int, proto, iter, values, next *Object) bool {
	p := &r.plain[i]
	if p.proto == proto.shape && p.iter == iter.shape {
		return proto.slots[p.values].p == unsafe.Pointer(values) && iter.slots[p.next].p == unsafe.Pointer(next)
	}
	if !r.hasMethod(proto, symIterator, values) || !r.hasMethod(iter, atomNext, next) {
		return false
	}
	if proto.shape.cacheable() && iter.shape.cacheable() {
		proto.shape.ownCached, iter.shape.ownCached = true, true
		*p = plainIteration{proto.shape, iter.shape, proto.shape.find(symIterator), iter.shape.find(atomNext)}
	}
	return true
}

// pairOf returns the array [e.key, e.value].
func (r *Runtime) pairOf(it *iterRecord, e *mapEntry) Value {
	if !it.reuse {
		return objVal(r.newArrayFrom([]Value{e.key, e.value}))
	}
	if !it.pair.IsObject() {
		it.pair = objVal(r.newArrayFrom(make([]Value, 2)))
	}
	p := it.pair.obj()
	pair := p.elements()
	pair[0], pair[1] = e.key, e.value
	return it.pair
}

// isPlainArrayIteration reports whether iterating o with the iteration
// protocol is unobservable (array with intact %Array.prototype.values% and
// %ArrayIteratorPrototype%.next).
func (r *Runtime) isPlainArrayIteration(o *Object) bool {
	if o.class != classArray || o.isExotic() || o.proto != r.arrayProto {
		return false
	}
	return !o.shape.hasIter && r.plainArrays()
}

// denseIteration returns a fast array whose iterator can be bypassed.
func (r *Runtime) denseIteration(v Value) *arrayObject {
	if !v.IsObject() || !r.isPlainArrayIteration(v.obj()) {
		return nil
	}
	return v.obj().dense()
}

// getIterator implements §7.4.4 GetIterator.
func (r *Runtime) getIterator(v Value, async bool) *iterRecord {
	return r.getIteratorDesc(v, async, "")
}

// getIteratorDesc is GetIterator with the source text of the iterated
// expression (may be empty) for the error message.
func (r *Runtime) getIteratorDesc(v Value, async bool, desc string) *iterRecord {
	if v.IsUndefined() || v.IsNull() {
		panic(r.notIterable(v, desc))
	}
	if async {
		m := r.getMethod(v, symAsyncIterator)
		if m.IsUndefined() {
			sync := r.getIteratorDesc(v, false, desc)
			r.materializeIter(sync)
			return r.createAsyncFromSyncIterator(sync)
		}
		it := r.call(m, v)
		if !it.IsObject() {
			panic(r.newTypeError("Result of the Symbol.asyncIterator method is not an object"))
		}
		return r.iterRecordOf(it)
	}
	if v.IsObject() && r.isPlainArrayIteration(v.obj()) {
		return &iterRecord{arr: v.obj()}
	}
	m := r.getV(v, symIterator)
	if !m.isCallable() {
		panic(r.notIterable(v, desc))
	}
	it := r.call(m, v)
	if !it.IsObject() {
		panic(r.newTypeError("Result of the Symbol.iterator method is not an object"))
	}
	return r.iterRecordOf(it)
}

// iterRecordOf is GetIteratorDirect.
func (r *Runtime) iterRecordOf(it Value) *iterRecord {
	next := r.get(it.obj(), atomNext, it)
	rec := r.kinds.iter.zero(r)
	rec.iter, rec.next = it.obj(), next
	return rec
}

// notIterable builds V8's "is not iterable" TypeError: with the expression
// text when known ("obj is not iterable"), else describing the value
// ("number 5 is not iterable (cannot read property Symbol(Symbol.iterator))").
func (r *Runtime) notIterable(v Value, desc string) *Exception {
	if desc != "" {
		return r.newTypeError("%s is not iterable", desc)
	}
	return r.newTypeError("%s is not iterable (cannot read property Symbol(Symbol.iterator))", r.valueDescIter(v))
}

// callbackDesc describes a non-callable callback the way V8's builtins do
// ("number 1 is not a function", "object null is not a function").
func (r *Runtime) callbackDesc(v Value) string {
	if v.IsNull() {
		return "object null"
	}
	return r.valueDescIter(v)
}

// valueDescIter describes a value the way V8's iteration errors do.
func (r *Runtime) valueDescIter(v Value) string {
	switch v.Kind() {
	case KindObject:
		if v.obj().flags&objCallable != 0 {
			return "function"
		}
		return "object"
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "object null"
	case KindSymbol:
		return "symbol"
	case KindBigInt:
		return "bigint"
	case KindString:
		return "string " + strconv.Quote(v.str().String())
	}
	return r.typeofString(v) + " " + r.safeToString(v)
}

// getIteratorFromMethod implements §7.4.3.
func (r *Runtime) getIteratorFromMethod(v Value, m Value) *iterRecord {
	it := r.call(m, v)
	if !it.IsObject() {
		panic(r.newTypeError("Result of the Symbol.iterator method is not an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}

// materializeIter creates the real iterator object for a fast record. (One with
// a list is about to be closed, which does not need next.)
func (r *Runtime) materializeIter(it *iterRecord) {
	if it.list != nil {
		if it.iter == nil {
			it.iter = r.newObjectProto(r.listProto(it), classIterator)
			it.iter.extend().internal = &mapIterState{c: *it.list, kind: it.kind}
		}
		it.list = nil
		return
	}
	if it.arr == nil {
		return
	}
	o := r.newArrayIterator(objVal(it.arr), iterKindValues)
	ai := o.internal().(*arrayIterState)
	ai.index = it.index
	if it.done {
		ai.done = true
	}
	it.iter = o
	it.next = objVal(r.arrayIterNext)
	it.arr = nil
}

// stepFn is what the next method of a builtin iterator does for the argument
// v. What it returns is not in a result object yet, so that a loop does not
// need one.
type stepFn func(r *Runtime, this, v Value) (Value, stepKind)

type stepKind uint8

const (
	stepValue  stepKind = iota // the iterator goes on with the value
	stepDone                   // it is done, with the value
	stepResult                 // the value is the result object of another iterator (yield*)
)

// defineNext defines the next method of a builtin iterator.
func (r *Runtime) defineNext(proto *Object, params int, step stepFn) *Object {
	f := r.defineFunc(proto, "next", params, func(r *Runtime, this Value, args []Value) Value {
		return r.stepped(step(r, this, arg(args, 0)))
	})
	f.native().rare().step = step
	return f
}

// stepped returns the result object of a step.
func (r *Runtime) stepped(v Value, k stepKind) Value {
	if k == stepResult {
		return v
	}
	return objVal(r.createIterResult(v, k == stepDone))
}

// iterStep implements IteratorStepValue (§7.4.8).
func (r *Runtime) iterStep(it *iterRecord) (Value, bool) {
	if it.list != nil {
		e := it.list.next()
		if e == nil {
			it.done = true
			return Undefined, false
		}
		switch it.kind {
		case iterKindKeys:
			return e.key, true
		case iterKindValues:
			return e.value, true
		}
		return r.pairOf(it, e), true
	}
	if it.arr != nil {
		if it.done {
			return Undefined, false
		}
		a := it.arr
		dense := a.dense()
		n := int(a.alen)
		if dense != nil {
			n = len(dense.arr)
		}
		if it.index >= n {
			it.done = true
			return Undefined, false
		}
		i := it.index
		it.index++
		if dense != nil {
			if v := dense.arr[i]; !v.isEmpty() {
				return v, true
			}
		}
		return r.get(a, r.indexKey(uint32(i)), objVal(a)), true
	}
	if !it.next.IsObject() || it.next.obj().flags&objCallable == 0 {
		it.done = true
		panic(r.newTypeError("iterator next is not a function"))
	}
	var res Value
	if nf := it.next.obj().native(); nf != nil && nf.step != nil && nf.realm == r.realm && Trace == nil {
		r.pushNativeFrame(it.next.obj(), objVal(it.iter), nil)
		v, k := nf.step(r, objVal(it.iter), Undefined)
		r.popFrame()
		switch k {
		case stepValue:
			return v, true
		case stepDone:
			it.done = true
			return Undefined, false
		}
		res = v
	} else {
		res = r.callObj(it.next.obj(), objVal(it.iter), nil)
	}
	return r.iterResult(it, res)
}

// iterResult returns the value of a result object that the iterator returned.
func (r *Runtime) iterResult(it *iterRecord, res Value) (Value, bool) {
	if !res.IsObject() {
		it.done = true
		panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(res)))
	}
	ro := res.obj()
	if toBoolean(r.get(ro, atomDone, res)) {
		it.done = true
		return Undefined, false
	}
	return r.get(ro, atomValue, res), true
}

// iterStepDestructure steps an iterator during destructuring: errors mark
// the record done (so it is not closed), exhaustion yields undefined.
func (r *Runtime) iterStepDestructure(it *iterRecord) (v Value, ok bool) {
	if it.done {
		return Undefined, false
	}
	defer func() {
		if rec := recover(); rec != nil {
			it.done = true
			panic(rec)
		}
	}()
	v, ok = r.iterStep(it)
	if !ok {
		return Undefined, false
	}
	return v, true
}

func (r *Runtime) iterRest(it *iterRecord) *Object {
	var vals []Value
	for !it.done {
		v, ok := r.iterStepDestructure(it)
		if !ok {
			break
		}
		vals = append(vals, v)
	}
	if vals == nil {
		vals = []Value{}
	}
	return r.newArrayFrom(vals)
}

// prepareIteratorClose materializes a fast iterator only when a return
// method might be observable. A script can add it after iteration began.
func (r *Runtime) prepareIteratorClose(it *iterRecord) {
	if it.done {
		return
	}
	p := it.iter
	switch {
	case it.arr != nil:
		p = r.arrayIteratorProto
	case it.list != nil:
		if p == nil {
			p = r.listProto(it)
		}
	default:
		return
	}
	for ; p != nil; p = p.proto {
		if p.isExotic() || p.shape.find(atomReturn) >= 0 {
			r.materializeIter(it)
			return
		}
	}
	it.done = true
}

// listProto returns the prototype of the iterator that a record without one
// stands for.
func (r *Runtime) listProto(it *iterRecord) *Object {
	if it.kind == iterKindEntries {
		return r.mapIteratorProto
	}
	return r.setIteratorProto
}

// iteratorClose implements §7.4.10 IteratorClose for a normal completion.
func (r *Runtime) iteratorClose(it *iterRecord) {
	r.prepareIteratorClose(it)
	if it.done {
		return
	}
	it.done = true
	m := r.getMethod(objVal(it.iter), atomReturn)
	if m.IsUndefined() {
		return
	}
	res := r.call(m, objVal(it.iter))
	if !res.IsObject() {
		panic(r.newTypeError("Iterator result %s is not an object", r.noSideEffectsToString(res)))
	}
}

// iteratorCloseQuiet implements IteratorClose for a throw completion: errors
// from the return method are ignored.
func (r *Runtime) iteratorCloseQuiet(it *iterRecord) {
	r.prepareIteratorClose(it)
	if it.done {
		return
	}
	it.done = true
	r.tryCall(func() {
		m := r.getMethod(objVal(it.iter), atomReturn)
		if !m.IsUndefined() {
			r.call(m, objVal(it.iter))
		}
	})
}

// iterateToSlice collects all values of an iterable.
func (r *Runtime) iterateToSlice(v Value) []Value {
	it := r.getIterator(v, false)
	var out []Value
	for {
		x, ok := r.iterStep(it)
		if !ok {
			return out
		}
		out = append(out, x)
	}
}

// forEachIter calls fn for each value; when fn panics the iterator is
// closed (IfAbruptCloseIterator).
func (r *Runtime) forEachIter(it *iterRecord, fn func(v Value)) {
	for {
		v, ok := r.iterStep(it)
		if !ok {
			return
		}
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					if _, ok := rec.(*Exception); ok {
						r.iteratorCloseQuiet(it)
					}
					panic(rec)
				}
			}()
			fn(v)
		}()
	}
}

// yieldStarStep performs one delegation step of yield* (§15.5.5): it calls
// next/throw/return on the inner iterator. jump reports that the generator
// must return the received value (return mode without a return method).
func (r *Runtime) yieldStarStep(it *iterRecord, mode int, received Value, async bool) (Value, bool) {
	r.materializeIter(it)
	iter := objVal(it.iter)
	switch mode {
	case resumeThrow:
		m := r.getMethod(iter, atomThrow)
		if m.IsUndefined() {
			if async {
				r.tryCall(func() {
					rm := r.getMethod(iter, atomReturn)
					if !rm.IsUndefined() {
						r.call(rm, iter)
					}
				})
			} else {
				r.iteratorClose(it)
			}
			panic(r.newTypeError("The iterator does not provide a 'throw' method"))
		}
		return r.call(m, iter, received), false
	case resumeReturn:
		m := r.getMethod(iter, atomReturn)
		if m.IsUndefined() {
			return received, true
		}
		return r.call(m, iter, received), false
	}
	return r.call(it.next, iter, received), false
}

// ---------------------------------------------------------------------------
// for-in (§14.7.5.9 EnumerateObjectProperties)

type forInIterator struct {
	// While obj has this shape, keys are what is left to visit, from pos on.
	// (Compiled code goes on by itself then.) nil: slow has the state.
	obj   *Object
	shape *Shape
	keys  []Value
	pos   int
	slow  *forInSlow
}

// forInSlow looks up the keys of any object as it goes.
type forInSlow struct {
	obj  *Object
	keys []Atom
	pos  int
	slot int // where the last key was found in the shape: the next one follows
	// before has the keys of the objects before obj in the prototype chain,
	// without those gone by the time they were reached: a key is visited
	// once. They are only looked up for an enumerable one of a prototype
	// (visited), which few objects have.
	before  [][]Atom
	visited map[Atom]bool
	dups    bool // obj may list a key twice
	started bool
}

func (r *Runtime) forInStart(v Value) Value {
	if v.IsNullish() {
		return ptrVal(&forInIterator{slow: &forInSlow{}})
	}
	o := r.toObject(v)
	if keys, ok := r.enumerated(o); ok {
		return ptrVal(&forInIterator{obj: o, shape: o.shape, keys: keys})
	}
	return ptrVal(&forInIterator{slow: &forInSlow{obj: o}})
}

// enumerated returns the keys that for-in visits of o, if its shape tells.
func (r *Runtime) enumerated(o *Object) ([]Value, bool) {
	s := o.shape
	if s.dict || s.hasIndex || o.isExotic() || len(o.elements()) > 0 || o.class == classArray || r.filling != nil {
		return nil, false
	}
	if !r.inheritsNoKeys(o) {
		return nil, false
	}
	if s.enumerable == nil {
		keys := make([]Value, 0, len(s.entries))
		for i, e := range s.entries {
			ent := r.atoms.entry(e.key)
			if ent.hasIndex || o.slots[i].isLazy() {
				return nil, false
			}
			if ent.sym == nil && e.flags&propEnumerable != 0 {
				keys = append(keys, r.atoms.toValue(e.key))
			}
		}
		s.enumerable = keys
	}
	return s.enumerable, true
}

// inheritsNoKeys reports whether for-in finds nothing in the prototypes of
// o, and not until they change (Runtime.protoEpoch). The shared cache has the
// answer for the objects of a shape.
func (r *Runtime) inheritsNoKeys(o *Object) bool {
	if sc := r.shared.Load(); sc != nil {
		if e := sc.find(o.shape, sharedForIn); e != nil && e.proto == o.proto && e.epoch == r.protoEpoch {
			return true
		}
	}
	for p := o.proto; p != nil; p = p.proto {
		if p.flags&objFastArray != 0 { // (its elements come and go unnoticed)
			return false
		}
	}
	if !noneEnumerable(o.proto) {
		return false
	}
	r.markChain(o)
	r.share(&propCache{shape: o.shape, proto: o.proto, epoch: r.protoEpoch}, sharedForIn)
	return true
}

func (r *Runtime) forInNext(it *forInIterator) (Value, bool) {
	if it.slow != nil {
		return r.forInSlowly(it.slow)
	}
	for ; it.pos < len(it.keys); it.pos++ {
		k := it.keys[it.pos]
		if it.obj.shape != it.shape { // it may be gone
			slot := 0
			if enumerable, _ := r.ownEnumerable(it.obj, r.toPropertyKey(k), &slot); !enumerable {
				continue
			}
		}
		it.pos++
		return k, true
	}
	return Undefined, false
}

func (r *Runtime) forInSlowly(it *forInSlow) (Value, bool) {
	for it.obj != nil {
		if !it.started {
			it.started = true
			if noneEnumerable(it.obj) {
				break
			}
			it.keys = r.ownPropertyKeys(it.obj)
			it.pos, it.slot = 0, 0
			it.dups = it.obj.isExotic()
		}
		for it.pos < len(it.keys) {
			k := it.keys[it.pos]
			it.pos++
			if k == atomInvalid || r.atoms.isSymbol(k) {
				continue
			}
			if it.dups && it.seen(r, k) {
				continue
			}
			enumerable, ok := r.ownEnumerable(it.obj, k, &it.slot)
			if !ok {
				if !it.dups {
					it.keys[it.pos-1] = atomInvalid // (a prototype may have it)
				}
				continue
			}
			if it.dups {
				it.visited[k] = true
			}
			if !enumerable || !it.dups && it.before != nil && it.seen(r, k) {
				continue
			}
			return r.atoms.toValue(k), true
		}
		if it.dups {
			it.keys = nil // (visited has them)
		}
		it.before = append(it.before, it.keys)
		it.obj = r.getPrototypeOf(it.obj)
		it.started = false
	}
	it.obj = nil
	return Undefined, false
}

// seen reports whether an object before the one enumerated has the key k.
func (it *forInSlow) seen(r *Runtime, k Atom) bool {
	if it.visited == nil {
		it.visited = map[Atom]bool{}
	}
	for i, keys := range it.before {
		for _, k := range keys {
			it.visited[k] = true
		}
		it.before[i] = nil
	}
	return it.visited[k]
}

// noneEnumerable reports whether for-in finds nothing in o and its
// prototypes: the built-in ones and those of classes.
func noneEnumerable(o *Object) bool {
	for ; o != nil; o = o.proto {
		if o.isExotic() || len(o.elements()) > 0 {
			return false
		}
		for i := range o.shape.entries {
			if o.shape.entries[i].flags&propEnumerable != 0 {
				return false
			}
		}
	}
	return true
}

// ownEnumerable reports whether o has its own property key, and whether it
// is enumerable. slot is where the key before it was found: keys are listed
// in the shape's order.
func (r *Runtime) ownEnumerable(o *Object, key Atom, slot *int) (enumerable, ok bool) {
	if !o.isExotic() && r.filling == nil {
		if a := o.dense(); a != nil && key.isIndex() {
			i := int(key.index())
			ok = i < len(a.arr) && !a.arr[i].isEmpty()
			return ok, ok
		}
		if es := o.shape.entries; *slot < len(es) && (o.class != classArray || key != atomLength) {
			i := *slot
			if es[i].key != key {
				i = o.shape.find(key)
			}
			if i < 0 {
				return false, false
			}
			if !o.slots[i].isLazy() {
				*slot = i + 1
				return es[i].flags&propEnumerable != 0, true
			}
		}
	}
	d, ok := r.getOwnProperty(o, key)
	return d.Enumerable, ok
}
