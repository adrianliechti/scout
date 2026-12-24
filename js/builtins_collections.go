package js

import (
	"hash/maphash"
	"math"
	"math/bits"
	"runtime"
	"slices"
	"sync"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/internal/side"
)

// Map, Set (§24.1, §24.2), WeakMap, WeakSet (§24.3, §24.4), WeakRef and
// FinalizationRegistry (§26.1, §26.2).

type mapEntry struct {
	key, value Value
	prev, next *mapEntry
	hash       uint32
	deleted    bool
}

// orderedMap is an insertion-ordered hash map keyed by SameValueZero.
// Deleted entries keep their prev pointer so live iterators can resume.
type orderedMap struct {
	// table finds the entries by hash, with linear probing. It is nil until
	// there are more than mapScan.
	table      []*mapEntry
	used       int // the table's slots that are not nil
	tail, head *mapEntry
	size       uint32
	_          bool // false (see front)
}

// front returns what a cursor is at before the first entry: the map itself,
// whose head is where an entry has next, and which is not deleted.
func (m *orderedMap) front() *mapEntry { return (*mapEntry)(unsafe.Pointer(m)) }

var (
	_ = [1]struct{}{}[unsafe.Offsetof(orderedMap{}.head)-unsafe.Offsetof(mapEntry{}.next)]
	_ = [1]struct{}{}[unsafe.Offsetof(orderedMap{}.size)+4-unsafe.Offsetof(mapEntry{}.deleted)]
	_ = [1]struct{}{}[unsafe.Sizeof(orderedMap{})-unsafe.Sizeof(mapEntry{})]
)

// mapScan is how many entries are looked through one by one: most maps are
// small, and a table takes longer to make than to do without.
const mapScan = 8

// mapGone takes the place of an entry deleted from a table.
var mapGone = &mapEntry{deleted: true}

func newOrderedMap() *orderedMap { return &orderedMap{} }

var (
	mapSeed  = maphash.MakeSeed()
	mapSeed0 = maphash.String(mapSeed, "")
)

// mapHash is a hash of k that is the same for the values SameValueZero has
// as one.
func mapHash(k Value) uint32 {
	var x uint64
	switch k.Kind() {
	case KindNumber:
		if f := k.num(); f == f && f != 0 { // (NaNs are one, and 0 and -0)
			x = math.Float64bits(f)
		}
	case KindString:
		s := k.str()
		s.flatten()
		if !s.isWide() {
			return uint32(maphash.String(mapSeed, s.ascii()))
		}
		u := s.units()
		return uint32(maphash.Bytes(mapSeed, unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(u))), 2*len(u))))
	case KindBigInt:
		if w := k.big().Bits(); len(w) > 0 {
			x = uint64(w[0])
		}
	default:
		x = uint64(uintptr(k.p)) ^ k.n
	}
	hi, lo := bits.Mul64(x^mapSeed0, 0x9e3779b97f4a7c15)
	return uint32(hi ^ lo)
}

// find returns the entry of k, nil if there is none.
func (m *orderedMap) find(k Value) *mapEntry {
	if m.table != nil {
		return m.lookup(k, mapHash(k))
	}
	switch k.Kind() {
	case KindNumber, KindString, KindBigInt:
		for e := m.head; e != nil; e = e.next {
			if sameValueZero(e.key, k) {
				return e
			}
		}
	default:
		for e := m.head; e != nil; e = e.next {
			if e.key == k {
				return e
			}
		}
	}
	return nil
}

func (m *orderedMap) lookup(k Value, h uint32) *mapEntry {
	mask := uint32(len(m.table) - 1)
	for i := h & mask; ; i = (i + 1) & mask {
		e := m.table[i]
		if e == nil {
			return nil
		}
		if e.hash == h && !e.deleted && sameValueZero(e.key, k) {
			return e
		}
	}
}

// insert adds e, which has its hash, to the table.
func (m *orderedMap) insert(e *mapEntry) {
	mask := uint32(len(m.table) - 1)
	i := e.hash & mask
	for m.table[i] != nil {
		i = (i + 1) & mask
	}
	m.table[i] = e
	m.used++
}

// rebuild makes the table anew, at most half full.
func (m *orderedMap) rebuild(hashed bool) {
	n := 4 * mapScan
	for n < 2*int(m.size) {
		n *= 2
	}
	m.table, m.used = make([]*mapEntry, n), 0
	for e := m.head; e != nil; e = e.next {
		if !hashed {
			e.hash = mapHash(e.key)
		}
		m.insert(e)
	}
}

func (m *orderedMap) get(k Value) (*mapEntry, bool) {
	e := m.find(k)
	return e, e != nil
}

func (m *orderedMap) set(k, v Value) {
	var h uint32
	var e *mapEntry
	if m.table != nil {
		h = mapHash(k)
		e = m.lookup(k, h)
	} else {
		e = m.find(k)
	}
	if e != nil {
		e.value = v
		return
	}
	if k.IsNumber() && k.num() == 0 {
		k = Number(0) // normalize -0
	}
	e = &mapEntry{key: k, value: v, prev: m.tail, hash: h}
	if m.tail != nil {
		m.tail.next = e
	} else {
		m.head = e
	}
	m.tail = e
	m.size++
	switch {
	case m.table == nil:
		if m.size > mapScan {
			m.rebuild(false)
		}
	case 4*(m.used+1) > 3*len(m.table):
		m.rebuild(true)
	default:
		m.insert(e)
	}
}

func (m *orderedMap) remove(k Value) bool {
	e := m.find(k)
	if e == nil {
		return false
	}
	if m.table != nil {
		mask := uint32(len(m.table) - 1)
		i := e.hash & mask
		for m.table[i] != e {
			i = (i + 1) & mask
		}
		m.table[i] = mapGone
	}
	m.unlink(e)
	return true
}

func (m *orderedMap) unlink(e *mapEntry) {
	e.deleted = true
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		m.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		m.tail = e.prev
	}
	e.value = Undefined
	m.size--
}

func (m *orderedMap) clear() {
	for e := m.head; e != nil; e = e.next {
		e.deleted = true
		e.prev = nil
		e.value = Undefined
	}
	*m = orderedMap{}
}

// mapCursor iterates an orderedMap tolerating concurrent modification.
type mapCursor struct {
	m   *orderedMap
	cur *mapEntry // the last one, front before the first, or mapOver
}

// mapOver is what a cursor is at when it has been through all.
var mapOver = mapEntry{deleted: true}

func (m *orderedMap) cursor() mapCursor { return mapCursor{m, m.front()} }

func (c *mapCursor) next() *mapEntry {
	p := c.cur
	if p == &mapOver {
		return nil
	}
	for p != nil && p.deleted {
		p = p.prev
	}
	if p == nil {
		p = c.m.front()
	}
	e := p.next
	if c.cur = e; e == nil {
		c.cur = &mapOver
	}
	return e
}

type mapIterState struct {
	c    mapCursor
	kind int
}

func (r *Runtime) thisMap(v Value, class classID, method string) *orderedMap {
	if v.IsObject() && v.obj().class == class {
		if m, ok := v.obj().internal().(*orderedMap); ok {
			return m
		}
	}
	name := "Map"
	if class == classSet {
		name = "Set"
	}
	panic(r.newTypeError("Method %s.prototype.%s called on incompatible receiver %s", name, method, r.noSideEffectsToString(v)))
}

func (r *Runtime) initMapSet() {
	// Map
	mp := r.newObjectProto(r.objectProto, classObject)
	r.mapProto = mp
	mctor := r.newNativeCtor("Map", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		o := r.ordinaryCreateFromConstructor(nt, r.mapProto, classMap)
		m := newOrderedMap()
		o.extend().internal = m
		it := arg(args, 0)
		if it.IsNullish() {
			return objVal(o)
		}
		adder := r.get(o, atomSet, objVal(o))
		if !adder.isCallable() {
			panic(r.newTypeError("Map.prototype.set is not a function"))
		}
		r.addEntriesFromIterable(o, it, adder)
		return objVal(o)
	}, mp)
	r.defineGlobalBuiltin(r.atoms.internGo("Map"), objVal(mctor))
	r.defineSpecies(mctor)
	r.defineFunc(mctor, "groupBy", 2, func(r *Runtime, this Value, args []Value) Value {
		keys, groups := r.groupBy(arg(args, 0), arg(args, 1), false)
		o := r.newObjectProto(r.mapProto, classMap)
		m := newOrderedMap()
		o.extend().internal = m
		for i, k := range keys {
			m.set(k, objVal(r.newArrayFrom(groups[i])))
		}
		return objVal(o)
	})
	r.defineFunc(mp, "get", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "get")
		if e, ok := m.get(arg(args, 0)); ok {
			return e.value
		}
		return Undefined
	})
	r.defineFunc(mp, "set", 2, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "set")
		m.set(arg(args, 0), arg(args, 1))
		return this
	})
	r.defineFunc(mp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "has")
		_, ok := m.get(arg(args, 0))
		return Bool(ok)
	})
	r.defineFunc(mp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "delete")
		return Bool(m.remove(arg(args, 0)))
	})
	r.defineFunc(mp, "clear", 0, func(r *Runtime, this Value, args []Value) Value {
		r.thisMap(this, classMap, "clear").clear()
		return Undefined
	})
	r.defineFunc(mp, "getOrInsert", 2, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "getOrInsert")
		if e, ok := m.get(arg(args, 0)); ok {
			return e.value
		}
		m.set(arg(args, 0), arg(args, 1))
		return arg(args, 1)
	})
	r.defineFunc(mp, "getOrInsertComputed", 2, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "getOrInsertComputed")
		f := arg(args, 1)
		if !f.isCallable() {
			panic(r.newTypeError("callback is not a function"))
		}
		k := arg(args, 0)
		if e, ok := m.get(k); ok {
			return e.value
		}
		v := r.call(f, Undefined, k)
		m.set(k, v)
		return v
	})
	r.defineFunc(mp, "forEach", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "forEach")
		f := r.callbackArg(args, "Map.prototype.forEach")
		c := m.cursor()
		for e := c.next(); e != nil; e = c.next() {
			r.call(f, arg(args, 1), e.value, e.key, this)
		}
		return Undefined
	})
	r.defineGetter(mp, r.atoms.internGo("size"), "size", func(r *Runtime, this Value, args []Value) Value {
		return Int(int64(r.thisMap(this, classMap, "size").size))
	}, nil)
	mip := r.newObjectProto(r.iteratorProto, classObject)
	r.mapIteratorProto = mip
	r.setOwn(mip, symToStringTag, StringValue("Map Iterator"), propConfigurable)
	r.mapIterNextFn = r.defineNext(mip, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		var st *mapIterState
		if this.IsObject() && this.obj().proto != nil {
			st, _ = this.obj().internal().(*mapIterState)
		}
		if st == nil || this.obj().class != classIterator {
			panic(r.newTypeError("not a Map Iterator"))
		}
		return r.mapIterNext(st)
	})
	newMapIter := func(this Value, kind int, class classID, proto *Object, method string) Value {
		m := r.thisMap(this, class, method)
		o := r.newObjectProto(proto, classIterator)
		o.extend().internal = &mapIterState{c: m.cursor(), kind: kind}
		return objVal(o)
	}
	r.defineFunc(mp, "keys", 0, func(r *Runtime, this Value, args []Value) Value {
		return newMapIter(this, iterKindKeys, classMap, mip, "keys")
	})
	r.defineFunc(mp, "values", 0, func(r *Runtime, this Value, args []Value) Value {
		return newMapIter(this, iterKindValues, classMap, mip, "values")
	})
	entries := r.defineFunc(mp, "entries", 0, func(r *Runtime, this Value, args []Value) Value {
		return newMapIter(this, iterKindEntries, classMap, mip, "entries")
	})
	r.mapEntries = entries
	r.setOwn(mp, symIterator, objVal(entries), propHidden)
	r.setOwn(mp, symToStringTag, StringValue("Map"), propConfigurable)

	// Set
	sp := r.newObjectProto(r.objectProto, classObject)
	r.setProto = sp
	sctor := r.newNativeCtor("Set", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		o := r.ordinaryCreateFromConstructor(nt, r.setProto, classSet)
		m := newOrderedMap()
		o.extend().internal = m
		it := arg(args, 0)
		if it.IsNullish() {
			return objVal(o)
		}
		adder := r.get(o, atomAdd, objVal(o))
		if !adder.isCallable() {
			panic(r.newTypeError("Set.prototype.add is not a function"))
		}
		if it.IsObject() && r.isPlainArrayIteration(it.obj()) && adder.IsObject() && adder.obj() == r.setAdd {
			rec := iterRecord{arr: it.obj()}
			for {
				v, ok := r.iterStep(&rec)
				if !ok {
					break
				}
				m.set(v, v)
			}
			return objVal(o)
		}
		iter := r.getIterator(it, false)
		r.forEachIter(iter, func(v Value) {
			if exc := r.tryCall(func() { r.call(adder, objVal(o), v) }); exc != nil {
				r.iteratorCloseQuiet(iter)
				panic(exc)
			}
		})
		return objVal(o)
	}, sp)
	r.defineGlobalBuiltin(r.atoms.internGo("Set"), objVal(sctor))
	r.defineSpecies(sctor)
	r.setAdd = r.defineFunc(sp, "add", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "add")
		v := arg(args, 0)
		m.set(v, v)
		return this
	})
	r.defineFunc(sp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "has")
		_, ok := m.get(arg(args, 0))
		return Bool(ok)
	})
	r.defineFunc(sp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "delete")
		return Bool(m.remove(arg(args, 0)))
	})
	r.defineFunc(sp, "clear", 0, func(r *Runtime, this Value, args []Value) Value {
		r.thisMap(this, classSet, "clear").clear()
		return Undefined
	})
	r.defineFunc(sp, "forEach", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "forEach")
		f := r.callbackArg(args, "Set.prototype.forEach")
		c := m.cursor()
		for e := c.next(); e != nil; e = c.next() {
			r.call(f, arg(args, 1), e.key, e.key, this)
		}
		return Undefined
	})
	r.defineGetter(sp, r.atoms.internGo("size"), "size", func(r *Runtime, this Value, args []Value) Value {
		return Int(int64(r.thisMap(this, classSet, "size").size))
	}, nil)
	sip := r.newObjectProto(r.iteratorProto, classObject)
	r.setIteratorProto = sip
	r.setOwn(sip, symToStringTag, StringValue("Set Iterator"), propConfigurable)
	r.setIterNextFn = r.defineNext(sip, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		var st *mapIterState
		if this.IsObject() {
			st, _ = this.obj().internal().(*mapIterState)
		}
		if st == nil || this.obj().proto == nil {
			panic(r.newTypeError("not a Set Iterator"))
		}
		return r.mapIterNext(st)
	})
	values := r.defineFunc(sp, "values", 0, func(r *Runtime, this Value, args []Value) Value {
		return newMapIter(this, iterKindKeys, classSet, sip, "values")
	})
	r.setOwn(sp, r.atoms.internGo("keys"), objVal(values), propHidden)
	r.setValues = values
	r.setOwn(sp, symIterator, objVal(values), propHidden)
	r.defineFunc(sp, "entries", 0, func(r *Runtime, this Value, args []Value) Value {
		return newMapIter(this, iterKindEntries, classSet, sip, "entries")
	})
	r.setOwn(sp, symToStringTag, StringValue("Set"), propConfigurable)
	r.initSetMethods(sp)
}

func (r *Runtime) mapIterNext(st *mapIterState) (Value, stepKind) {
	e := st.c.next()
	if e == nil {
		return Undefined, stepDone
	}
	switch st.kind {
	case iterKindKeys:
		return e.key, stepValue
	case iterKindValues:
		return e.value, stepValue
	}
	return objVal(r.newArrayFrom([]Value{e.key, e.value})), stepValue
}

// addEntriesFromIterable implements §24.1.1.2 AddEntriesFromIterable.
func (r *Runtime) addEntriesFromIterable(target *Object, iterable, adder Value) {
	iter := r.getIterator(iterable, false)
	r.forEachIter(iter, func(item Value) {
		exc := r.tryCall(func() {
			if !item.IsObject() {
				panic(r.newTypeError("Iterator value %s is not an entry object", r.noSideEffectsToString(item)))
			}
			k := r.getIdx(item.obj(), 0)
			v := r.getIdx(item.obj(), 1)
			r.call(adder, objVal(target), k, v)
		})
		if exc != nil {
			r.iteratorCloseQuiet(iter)
			panic(exc)
		}
	})
}

// ---------------------------------------------------------------------------
// Set methods (§24.2.4 ES2025)

type setRecord struct {
	obj  *Object
	size float64
	has  Value
	keys Value
}

// getSetRecord implements §24.2.1.2 GetSetRecord.
func (r *Runtime) getSetRecord(v Value) *setRecord {
	if !v.IsObject() {
		panic(r.newTypeError("set-like argument must be an object"))
	}
	o := v.obj()
	rawSize := r.get(o, r.atoms.internGo("size"), v)
	num := r.toNumber(rawSize)
	if math.IsNaN(num) {
		panic(r.newTypeError("invalid .size property: NaN"))
	}
	intSize := r.toIntegerOrInfinity(Number(num))
	if intSize < 0 {
		panic(r.newRangeError("invalid .size property: must be non-negative"))
	}
	has := r.get(o, r.atoms.internGo("has"), v)
	if !has.isCallable() {
		panic(r.newTypeError("set-like .has is not a function"))
	}
	keys := r.get(o, r.atoms.internGo("keys"), v)
	if !keys.isCallable() {
		panic(r.newTypeError("set-like .keys is not a function"))
	}
	return &setRecord{obj: o, size: intSize, has: has, keys: keys}
}

func (r *Runtime) setRecordKeys(rec *setRecord) *iterRecord {
	it := r.call(rec.keys, objVal(rec.obj))
	if !it.IsObject() {
		panic(r.newTypeError("keys() result is not an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}

func (r *Runtime) initSetMethods(sp *Object) {
	newSet := func(m *orderedMap) Value {
		o := r.newObjectProto(r.setProto, classSet)
		o.extend().internal = m
		return objVal(o)
	}
	copyMap := func(m *orderedMap) *orderedMap {
		n := newOrderedMap()
		for e := m.head; e != nil; e = e.next {
			n.set(e.key, e.key)
		}
		return n
	}
	canon := func(v Value) Value {
		if v.IsNumber() && v.num() == 0 {
			return Number(0)
		}
		return v
	}
	r.defineFunc(sp, "union", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "union")
		rec := r.getSetRecord(arg(args, 0))
		it := r.setRecordKeys(rec)
		res := copyMap(m)
		for {
			v, ok := r.iterStep(it)
			if !ok {
				break
			}
			v = canon(v)
			res.set(v, v)
		}
		return newSet(res)
	})
	r.defineFunc(sp, "intersection", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "intersection")
		rec := r.getSetRecord(arg(args, 0))
		res := newOrderedMap()
		if float64(m.size) <= rec.size {
			c := m.cursor()
			for e := c.next(); e != nil; e = c.next() {
				k := e.key
				if toBoolean(r.call(rec.has, objVal(rec.obj), k)) {
					res.set(k, k)
				}
			}
		} else {
			it := r.setRecordKeys(rec)
			for {
				v, ok := r.iterStep(it)
				if !ok {
					break
				}
				v = canon(v)
				if _, ok := m.get(v); ok {
					res.set(v, v)
				}
			}
		}
		return newSet(res)
	})
	r.defineFunc(sp, "difference", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "difference")
		rec := r.getSetRecord(arg(args, 0))
		res := copyMap(m)
		if float64(m.size) <= rec.size {
			c := m.cursor()
			for e := c.next(); e != nil; e = c.next() {
				k := e.key
				if toBoolean(r.call(rec.has, objVal(rec.obj), k)) {
					res.remove(k)
				}
			}
		} else {
			it := r.setRecordKeys(rec)
			for {
				v, ok := r.iterStep(it)
				if !ok {
					break
				}
				res.remove(canon(v))
			}
		}
		return newSet(res)
	})
	r.defineFunc(sp, "symmetricDifference", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "symmetricDifference")
		rec := r.getSetRecord(arg(args, 0))
		it := r.setRecordKeys(rec)
		res := copyMap(m)
		for {
			v, ok := r.iterStep(it)
			if !ok {
				break
			}
			v = canon(v)
			if _, in := m.get(v); in {
				res.remove(v)
			} else {
				res.set(v, v)
			}
		}
		return newSet(res)
	})
	r.defineFunc(sp, "isSubsetOf", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "isSubsetOf")
		rec := r.getSetRecord(arg(args, 0))
		if float64(m.size) > rec.size {
			return False
		}
		c := m.cursor()
		for e := c.next(); e != nil; e = c.next() {
			if !toBoolean(r.call(rec.has, objVal(rec.obj), e.key)) {
				return False
			}
		}
		return True
	})
	r.defineFunc(sp, "isSupersetOf", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "isSupersetOf")
		rec := r.getSetRecord(arg(args, 0))
		if float64(m.size) < rec.size {
			return False
		}
		it := r.setRecordKeys(rec)
		for {
			v, ok := r.iterStep(it)
			if !ok {
				return True
			}
			if _, in := m.get(v); !in {
				r.iteratorClose(it)
				return False
			}
		}
	})
	r.defineFunc(sp, "isDisjointFrom", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "isDisjointFrom")
		rec := r.getSetRecord(arg(args, 0))
		if float64(m.size) <= rec.size {
			c := m.cursor()
			for e := c.next(); e != nil; e = c.next() {
				if toBoolean(r.call(rec.has, objVal(rec.obj), e.key)) {
					return False
				}
			}
			return True
		}
		it := r.setRecordKeys(rec)
		for {
			v, ok := r.iterStep(it)
			if !ok {
				return True
			}
			if _, in := m.get(v); in {
				r.iteratorClose(it)
				return False
			}
		}
	})
}

// ---------------------------------------------------------------------------
// WeakMap / WeakSet
//
// Entries for object keys are stored on the key object itself (an
// "inverted" ephemeron table), so a value is reachable only while its key
// is. Non-registered symbol keys are held strongly by the collection.

type weakColl struct {
	objs side.Map[Value]
	syms map[*Symbol]Value
}

func canBeHeldWeakly(r *Runtime, v Value) bool {
	switch v.Kind() {
	case KindObject:
		return true
	case KindSymbol:
		return !r.isRegisteredSymbol(v.sym())
	}
	return false
}

func (r *Runtime) isRegisteredSymbol(s *Symbol) bool {
	if r.symbolRegistry == nil {
		return false
	}
	for _, x := range r.symbolRegistry {
		if x == s {
			return true
		}
	}
	return false
}

func (w *weakColl) get(k Value) (Value, bool) {
	if k.IsObject() {
		return w.objs.Get(k.obj().side())
	}
	if k.IsSymbol() && w.syms != nil {
		v, ok := w.syms[k.sym()]
		return v, ok
	}
	return Undefined, false
}

func (w *weakColl) set(k, v Value) {
	if k.IsObject() {
		k.obj().heldWeakly()
		w.objs.Set(&k.obj().extend().side, v)
		return
	}
	if w.syms == nil {
		w.syms = map[*Symbol]Value{}
	}
	w.syms[k.sym()] = v
}

func (w *weakColl) remove(k Value) bool {
	if k.IsObject() {
		return w.objs.Delete(&k.obj().extend().side)
	}
	if k.IsSymbol() && w.syms != nil {
		if _, ok := w.syms[k.sym()]; ok {
			delete(w.syms, k.sym())
			return true
		}
	}
	return false
}

func (r *Runtime) thisWeak(v Value, class classID, method string) *weakColl {
	if v.IsObject() && v.obj().class == class {
		if w, ok := v.obj().internal().(*weakColl); ok {
			return w
		}
	}
	name := "WeakMap"
	if class == classWeakSet {
		name = "WeakSet"
	}
	panic(r.newTypeError("Method %s.prototype.%s called on incompatible receiver %s", name, method, r.noSideEffectsToString(v)))
}

func (r *Runtime) initWeak() {
	wmp := r.newObjectProto(r.objectProto, classObject)
	r.weakMapProto = wmp
	wmc := r.newNativeCtor("WeakMap", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		o := r.ordinaryCreateFromConstructor(nt, r.weakMapProto, classWeakMap)
		o.extend().internal = &weakColl{}
		it := arg(args, 0)
		if !it.IsNullish() {
			adder := r.get(o, atomSet, objVal(o))
			if !adder.isCallable() {
				panic(r.newTypeError("WeakMap.prototype.set is not a function"))
			}
			r.addEntriesFromIterable(o, it, adder)
		}
		return objVal(o)
	}, wmp)
	r.defineGlobalBuiltin(r.atoms.internGo("WeakMap"), objVal(wmc))
	r.setOwn(wmp, symToStringTag, StringValue("WeakMap"), propConfigurable)
	r.defineFunc(wmp, "get", 1, func(r *Runtime, this Value, args []Value) Value {
		v, _ := r.thisWeak(this, classWeakMap, "get").get(arg(args, 0))
		return v
	})
	r.defineFunc(wmp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		_, ok := r.thisWeak(this, classWeakMap, "has").get(arg(args, 0))
		return Bool(ok)
	})
	r.defineFunc(wmp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.thisWeak(this, classWeakMap, "delete").remove(arg(args, 0)))
	})
	r.defineFunc(wmp, "set", 2, func(r *Runtime, this Value, args []Value) Value {
		w := r.thisWeak(this, classWeakMap, "set")
		k := arg(args, 0)
		if !canBeHeldWeakly(r, k) {
			panic(r.newTypeError("Invalid value used as weak map key"))
		}
		w.set(k, arg(args, 1))
		return this
	})
	r.defineFunc(wmp, "getOrInsert", 2, func(r *Runtime, this Value, args []Value) Value {
		w := r.thisWeak(this, classWeakMap, "getOrInsert")
		k := arg(args, 0)
		if !canBeHeldWeakly(r, k) {
			panic(r.newTypeError("Invalid value used as weak map key"))
		}
		if v, ok := w.get(k); ok {
			return v
		}
		w.set(k, arg(args, 1))
		return arg(args, 1)
	})
	r.defineFunc(wmp, "getOrInsertComputed", 2, func(r *Runtime, this Value, args []Value) Value {
		w := r.thisWeak(this, classWeakMap, "getOrInsertComputed")
		k := arg(args, 0)
		if !canBeHeldWeakly(r, k) {
			panic(r.newTypeError("Invalid value used as weak map key"))
		}
		f := arg(args, 1)
		if !f.isCallable() {
			panic(r.newTypeError("callback is not a function"))
		}
		if v, ok := w.get(k); ok {
			return v
		}
		v := r.call(f, Undefined, k)
		w.set(k, v)
		return v
	})

	wsp := r.newObjectProto(r.objectProto, classObject)
	r.weakSetProto = wsp
	wsc := r.newNativeCtor("WeakSet", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		o := r.ordinaryCreateFromConstructor(nt, r.weakSetProto, classWeakSet)
		o.extend().internal = &weakColl{}
		it := arg(args, 0)
		if !it.IsNullish() {
			adder := r.get(o, atomAdd, objVal(o))
			if !adder.isCallable() {
				panic(r.newTypeError("WeakSet.prototype.add is not a function"))
			}
			iter := r.getIterator(it, false)
			r.forEachIter(iter, func(v Value) {
				if exc := r.tryCall(func() { r.call(adder, objVal(o), v) }); exc != nil {
					r.iteratorCloseQuiet(iter)
					panic(exc)
				}
			})
		}
		return objVal(o)
	}, wsp)
	r.defineGlobalBuiltin(r.atoms.internGo("WeakSet"), objVal(wsc))
	r.setOwn(wsp, symToStringTag, StringValue("WeakSet"), propConfigurable)
	r.defineFunc(wsp, "add", 1, func(r *Runtime, this Value, args []Value) Value {
		w := r.thisWeak(this, classWeakSet, "add")
		k := arg(args, 0)
		if !canBeHeldWeakly(r, k) {
			panic(r.newTypeError("Invalid value used in weak set"))
		}
		w.set(k, True)
		return this
	})
	r.defineFunc(wsp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		_, ok := r.thisWeak(this, classWeakSet, "has").get(arg(args, 0))
		return Bool(ok)
	})
	r.defineFunc(wsp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.thisWeak(this, classWeakSet, "delete").remove(arg(args, 0)))
	})

	// WeakRef
	wrp := r.newObjectProto(r.objectProto, classObject)
	r.weakRefProto = wrp
	wrc := r.newNativeCtor("WeakRef", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		t := arg(args, 0)
		if !canBeHeldWeakly(r, t) {
			panic(r.newTypeError("WeakRef: invalid target"))
		}
		o := r.ordinaryCreateFromConstructor(nt, r.weakRefProto, classWeakRef)
		o.extend().internal = newWeakTarget(t)
		r.keepDuringJob(t)
		return objVal(o)
	}, wrp)
	r.defineGlobalBuiltin(r.atoms.internGo("WeakRef"), objVal(wrc))
	r.setOwn(wrp, symToStringTag, StringValue("WeakRef"), propConfigurable)
	r.defineFunc(wrp, "deref", 0, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() || this.obj().class != classWeakRef {
			panic(r.newTypeError("WeakRef.prototype.deref called on incompatible receiver"))
		}
		v := this.obj().internal().(*weakTarget).get()
		if !v.IsUndefined() {
			r.keepDuringJob(v)
		}
		return v
	})

	// FinalizationRegistry
	frp := r.newObjectProto(r.objectProto, classObject)
	r.finRegProto = frp
	frc := r.newNativeCtor("FinalizationRegistry", 1, nil, func(r *Runtime, args []Value, nt *Object) Value {
		cb := arg(args, 0)
		if !cb.isCallable() {
			panic(r.newTypeError("FinalizationRegistry: cleanup must be callable"))
		}
		o := r.ordinaryCreateFromConstructor(nt, r.finRegProto, classFinalizationRegistry)
		o.extend().internal = &finRegistry{r: r, cleanup: cb}
		return objVal(o)
	}, frp)
	r.defineGlobalBuiltin(r.atoms.internGo("FinalizationRegistry"), objVal(frc))
	r.setOwn(frp, symToStringTag, StringValue("FinalizationRegistry"), propConfigurable)
	thisFR := func(v Value) *finRegistry {
		if v.IsObject() && v.obj().class == classFinalizationRegistry {
			return v.obj().internal().(*finRegistry)
		}
		panic(r.newTypeError("not a FinalizationRegistry"))
	}
	r.defineFunc(frp, "register", 2, func(r *Runtime, this Value, args []Value) Value {
		fr := thisFR(this)
		t, held, token := arg(args, 0), arg(args, 1), arg(args, 2)
		if !canBeHeldWeakly(r, t) {
			panic(r.newTypeError("FinalizationRegistry.prototype.register: invalid target"))
		}
		if sameValue(t, held) {
			panic(r.newTypeError("FinalizationRegistry.prototype.register: target and holdings must not be the same"))
		}
		if !canBeHeldWeakly(r, token) && !token.IsUndefined() {
			panic(r.newTypeError("FinalizationRegistry.prototype.register: invalid unregister token"))
		}
		fr.register(t, held, token)
		return Undefined
	})
	r.defineFunc(frp, "unregister", 1, func(r *Runtime, this Value, args []Value) Value {
		fr := thisFR(this)
		token := arg(args, 0)
		if !canBeHeldWeakly(r, token) {
			panic(r.newTypeError("FinalizationRegistry.prototype.unregister: invalid unregister token"))
		}
		return Bool(fr.unregister(token))
	})
}

// weakTarget holds a weak reference to an object (symbols are held
// strongly since they cannot be observed being collected).
type weakTarget struct {
	p   weak.Pointer[Object]
	sym Value
}

func newWeakTarget(v Value) *weakTarget {
	if v.IsObject() {
		v.obj().heldWeakly()
		return &weakTarget{p: weak.Make(v.obj())}
	}
	return &weakTarget{sym: v}
}

func (w *weakTarget) get() Value {
	if !w.sym.IsUndefined() {
		return w.sym
	}
	if o := w.p.Value(); o != nil {
		return objVal(o)
	}
	return Undefined
}

func (r *Runtime) keepDuringJob(v Value) {
	if v.IsObject() {
		r.keptAlive = append(r.keptAlive, v.obj())
	}
}

type finCell struct {
	held  Value
	token Value // a symbol; an object's cells are in byToken
}

type finRegistry struct {
	r       *Runtime
	cleanup Value
	cells   map[*finCell]bool // the active cells
	byToken side.Map[[]*finCell]
}

// pendingFinalizers is filled by Go cleanup functions (which run on a
// separate goroutine) and drained by the runtime between jobs.
type pendingFinalizers struct {
	mu    sync.Mutex
	cells []pendingFin
}

// pendingFin is a cell whose target is gone. It doesn't keep the registry:
// what the callback refers to may include the target, and a registry that is
// gone itself calls nobody.
type pendingFin struct {
	reg  weak.Pointer[finRegistry]
	cell weak.Pointer[finCell]
}

func (fr *finRegistry) register(t, held, token Value) {
	c := &finCell{held: held}
	if fr.cells == nil {
		fr.cells = map[*finCell]bool{}
	}
	fr.cells[c] = true
	switch token.Kind() {
	case KindObject:
		l, _ := fr.byToken.Get(token.obj().side())
		if n := len(l); n >= 16 && n&(n-1) == 0 { // (forget those called)
			l = slices.DeleteFunc(l, func(c *finCell) bool { return !fr.cells[c] })
		}
		fr.byToken.Set(&token.obj().extend().side, append(l, c))
	case KindSymbol:
		c.token = token
	}
	if t.IsObject() {
		t.obj().heldWeakly()
		pf := fr.r.pendingFin
		runtime.AddCleanup(t.obj(), func(c pendingFin) {
			pf.mu.Lock()
			pf.cells = append(pf.cells, c)
			pf.mu.Unlock()
		}, pendingFin{weak.Make(fr), weak.Make(c)})
	}
}

func (fr *finRegistry) unregister(token Value) bool {
	n := len(fr.cells)
	if token.IsObject() {
		l, _ := fr.byToken.Get(token.obj().side())
		for _, c := range l {
			delete(fr.cells, c)
		}
		fr.byToken.Delete(&token.obj().extend().side)
	} else {
		for c := range fr.cells {
			if c.token.IsSymbol() && sameValue(c.token, token) {
				delete(fr.cells, c)
			}
		}
	}
	return len(fr.cells) < n
}

// runFinalizers enqueues cleanup jobs for collected targets.
func (r *Runtime) runFinalizers() {
	pf := r.pendingFin
	pf.mu.Lock()
	cells := pf.cells
	pf.cells = nil
	pf.mu.Unlock()
	for _, p := range cells {
		reg, cell := p.reg.Value(), p.cell.Value()
		if reg == nil || !reg.cells[cell] {
			continue
		}
		delete(reg.cells, cell)
		r.enqueueJobIn(realmOf(reg.cleanup.obj()), func() {
			r.call(reg.cleanup, Undefined, cell.held)
		})
	}
}
