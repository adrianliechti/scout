package js

import (
	"hash/maphash"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/internal/side"
)

// Map, Set (§24.1, §24.2), WeakMap, WeakSet (§24.3, §24.4), WeakRef and
// FinalizationRegistry (§26.1, §26.2).

// mapEntry is an entry of an orderedMap. The key of one that was deleted is
// empty.
type mapEntry struct {
	key, value Value
	hash       uint32
	chain      uint32 // the next entry with the same bucket, see orderedMap.buckets
}

// orderedMap is a hash map keyed by SameValueZero that keeps the order in
// which entries were added: they are one after the other in an array, which
// both the collector and loops go through quickly. Compiled code finds and
// adds entries by itself (genMapFind).
type orderedMap struct {
	entries []mapEntry
	// buckets has for each hash, less its upper bits, 1 + the index of the last
	// such entry. There are as many as entries has room for.
	buckets []uint32
	size    uint32    // how many entries are not deleted
	first   uint32    // none before this one is there
	little  [4]uint32 // the first buckets
}

// mapSmall is how many entries a map has room for at first.
const mapSmall = len(orderedMap{}.little)

// noBuckets are those of a map that never had entries.
var noBuckets [1]uint32

// mapNone is what a map has for a key that is not there.
var mapNone mapEntry

func newOrderedMap() *orderedMap { return &orderedMap{buckets: noBuckets[:]} }

var mapSeed = maphash.MakeSeed()

// mapHash1 and mapHash2 are what mapHash multiplies the halves of a value by.
const (
	mapHash1 = 0x2c1b3c6d
	mapHash2 = 0x297a2d39
)

// mapKey returns k as a map has it: 0 for -0, and the same NaN for all.
func mapKey(k Value) Value {
	if k.IsNumber() {
		if f := k.num(); f == 0 || f != f {
			return Number(math.Abs(f))
		}
	}
	return k
}

// mapHash is a hash of k, which is as mapKey returns it.
func mapHash(k Value) uint32 {
	x := k.n ^ uint64(uintptr(k.p))
	switch k.n {
	case uint64(KindString):
		return k.str().mapHash()
	case uint64(KindBigInt):
		x = 0
		if w := k.big().Bits(); len(w) > 0 {
			x = uint64(w[0])
		}
	}
	h := uint32(x)*mapHash1 + uint32(x>>32)*mapHash2
	return h ^ h>>15
}

// mapHash returns the hash of s, which it keeps. It is never 0.
func (s *String) mapHash() uint32 {
	h := atomic.LoadUint32(&s.hash)
	if h != 0 {
		return h
	}
	s.flatten()
	if !s.isWide() {
		h = uint32(maphash.String(mapSeed, s.ascii()))
	} else {
		u := s.units()
		h = uint32(maphash.Bytes(mapSeed, unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(u))), 2*len(u))))
	}
	h = max(h, 1)
	atomic.StoreUint32(&s.hash, h) // (others may do so at the same time)
	return h
}

// find returns the entry of k, nil if there is none.
func (m *orderedMap) find(k Value) *mapEntry {
	if m.size == 0 {
		return nil
	}
	k = mapKey(k)
	return m.lookup(k, mapHash(k))
}

// lookup is find for a mapKey with its hash.
func (m *orderedMap) lookup(k Value, h uint32) *mapEntry {
	for i := m.buckets[h&uint32(len(m.buckets)-1)]; i != 0; {
		e := &m.entries[i-1]
		if e.hash == h && (e.key == k || e.key.n == k.n && sameValueZero(e.key, k)) {
			return e
		}
		i = e.chain
	}
	return nil
}

func (m *orderedMap) get(k Value) (*mapEntry, bool) {
	e := m.find(k)
	return e, e != nil
}

func (m *orderedMap) set(k, v Value) {
	k = mapKey(k)
	h := mapHash(k)
	if e := m.lookup(k, h); e != nil {
		e.value = v
		return
	}
	if len(m.entries) == cap(m.entries) {
		m.resize()
	}
	n := len(m.entries)
	m.entries = m.entries[:n+1]
	b := &m.buckets[h&uint32(len(m.buckets)-1)]
	m.entries[n] = mapEntry{k, v, h, *b}
	*b = uint32(n + 1)
	m.size++
}

// add is set for a set, whose entries have the key as their value too.
func (m *orderedMap) add(k Value) {
	k = mapKey(k)
	m.set(k, k)
}

// mapMoved is what the first entry of a map's former entries has instead of a
// key, for cursors that are still there: the address of what took their place,
// or that of a mapMove as gone is.
const (
	mapMoved = iota
	mapGone
)

// mapMove says which entries were left out when a map got others.
type mapMove struct {
	to   *mapEntry
	gone []uint32 // the indexes of those that had been deleted
	all  bool
}

func (m *orderedMap) allocEntries(n int) {
	m.entries, m.first = make([]mapEntry, 0, n), 0
	if n == mapSmall {
		m.little = [mapSmall]uint32{}
		m.buckets = m.little[:]
	} else {
		m.buckets = make([]uint32, n)
	}
}

// appendEntry copies a known unique entry into a map with enough space.
// The caller sets the size once for the whole table.
func (m *orderedMap) appendEntry(e *mapEntry) {
	b := &m.buckets[e.hash&uint32(len(m.buckets)-1)]
	m.entries = append(m.entries, mapEntry{e.key, e.value, e.hash, *b})
	*b = uint32(len(m.entries))
}

// clone takes a snapshot without growing the new table or rehashing keys.
// A dense table with the same capacity already has the right bucket chains.
func (m *orderedMap) clone() *orderedMap {
	dst := newOrderedMap()
	if m.size == 0 {
		return dst
	}
	n := mapSmall
	for n < int(m.size) {
		n *= 2
	}
	dst.allocEntries(n)
	dst.size = m.size
	if len(m.entries) == int(m.size) && cap(m.entries) == n {
		dst.entries = append(dst.entries, m.entries...)
		copy(dst.buckets, m.buckets)
		return dst
	}
	for i := m.first; i < uint32(len(m.entries)); i++ {
		if e := &m.entries[i]; !e.key.isEmpty() {
			dst.appendEntry(e)
		}
	}
	return dst
}

// resize gives the map room for more entries, but for no more than it needs,
// and leaves out those that were deleted.
func (m *orderedMap) resize() {
	n := mapSmall
	for n < int(m.size)+int(m.size)/3+1 {
		n *= 2
	}
	old := m.entries
	m.allocEntries(n)
	var gone []uint32
	for i := range old {
		e := &old[i]
		if e.key.isEmpty() {
			gone = append(gone, uint32(i))
			continue
		}
		m.appendEntry(e)
	}
	to := unsafe.SliceData(m.entries)
	if gone == nil {
		m.moved(old, Value{unsafe.Pointer(to), mapMoved})
	} else {
		m.moved(old, Value{unsafe.Pointer(&mapMove{to: to, gone: gone}), mapGone})
	}
}

func (m *orderedMap) moved(old []mapEntry, how Value) {
	if cap(old) > 0 {
		old[:1][0].key = how
	}
}

func (m *orderedMap) remove(k Value) bool {
	e := m.find(k)
	if e == nil {
		return false
	}
	m.erase(e)
	if m.sparse() {
		m.resize()
	}
	return true
}

func (m *orderedMap) erase(e *mapEntry) {
	e.key, e.value = empty, Undefined
	m.size--
	for int(m.first) < len(m.entries) && m.entries[m.first].key.isEmpty() {
		m.first++
	}
}

func (m *orderedMap) sparse() bool {
	n := cap(m.entries)
	return n > 4*mapSmall && int(m.size) < n/4
}

func (m *orderedMap) clear() {
	m.moved(m.entries, Value{unsafe.Pointer(&mapMove{all: true}), mapGone})
	*m = orderedMap{buckets: noBuckets[:]}
}

// mapCursor iterates an orderedMap tolerating concurrent modification.
type mapCursor struct {
	m  *orderedMap
	of *mapEntry // where the entries are that at is an index of
	at int       // of the next one, or mapOver
}

// mapOver is what a cursor is at when it has been through all.
const mapOver = -1

func (m *orderedMap) cursor() mapCursor {
	return mapCursor{m, unsafe.SliceData(m.entries), int(m.first)}
}

func (c *mapCursor) next() *mapEntry {
	if c.at == mapOver {
		return nil
	}
	m := c.m
	if to := unsafe.SliceData(m.entries); c.of != to {
		c.follow(to)
	}
	for i := max(c.at, int(m.first)); i < len(m.entries); i++ {
		if e := &m.entries[i]; !e.key.isEmpty() {
			c.at = i + 1
			return e
		}
	}
	c.at = mapOver
	return nil
}

// follow is for when the map has got its entries elsewhere, once or more often.
func (c *mapCursor) follow(to *mapEntry) {
	for c.of != to {
		if c.of == nil { // (it had none)
			c.of, c.at = to, 0
			return
		}
		how := c.of.key
		if how.n == mapMoved {
			c.of = (*mapEntry)(how.p)
			continue
		}
		move := (*mapMove)(how.p)
		if move.all {
			c.at = 0
		} else {
			before, _ := slices.BinarySearch(move.gone, uint32(c.at))
			c.at -= before
		}
		c.of = move.to
	}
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
	if method == "size" {
		name = "get " + name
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
	intrinsicFunc(r.defineFunc(mp, "get", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "get")
		if e, ok := m.get(arg(args, 0)); ok {
			return e.value
		}
		return Undefined
	}), intrMapGet)
	intrinsicFunc(r.defineFunc(mp, "set", 2, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "set")
		m.set(arg(args, 0), arg(args, 1))
		return this
	}), intrMapSet)
	intrinsicFunc(r.defineFunc(mp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "has")
		_, ok := m.get(arg(args, 0))
		return Bool(ok)
	}), intrMapHas)
	intrinsicFunc(r.defineFunc(mp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classMap, "delete")
		return Bool(m.remove(arg(args, 0)))
	}), intrMapDelete)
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
		v := r.call(f, Undefined, mapKey(k))
		m.set(k, v)
		return v
	})
	r.defineJS(mp, "Map.forEach", 1)
	r.defineGetter(mp, r.atoms.internGo("size"), "size", func(r *Runtime, this Value, args []Value) Value {
		return Int(int64(r.thisMap(this, classMap, "size").size))
	}, nil)
	intrinsicFunc(mp.slots[mp.shape.find(r.atoms.internGo("size"))].accessor().get, intrMapSize)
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
				m.add(v)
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
		m.add(arg(args, 0))
		return this
	})
	intrinsicFunc(r.setAdd, intrSetAdd)
	intrinsicFunc(r.defineFunc(sp, "has", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "has")
		_, ok := m.get(arg(args, 0))
		return Bool(ok)
	}), intrSetHas)
	intrinsicFunc(r.defineFunc(sp, "delete", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "delete")
		return Bool(m.remove(arg(args, 0)))
	}), intrSetDelete)
	r.defineFunc(sp, "clear", 0, func(r *Runtime, this Value, args []Value) Value {
		r.thisMap(this, classSet, "clear").clear()
		return Undefined
	})
	r.defineJS(sp, "Set.forEach", 1)
	r.defineGetter(sp, r.atoms.internGo("size"), "size", func(r *Runtime, this Value, args []Value) Value {
		return Int(int64(r.thisMap(this, classSet, "size").size))
	}, nil)
	intrinsicFunc(sp.slots[sp.shape.find(r.atoms.internGo("size"))].accessor().get, intrSetSize)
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
	obj   *Object
	size  float64
	has   Value
	keys  Value
	table *orderedMap // for the matching built-in Set or Map has method
}

// getSetRecord implements §24.2.1.2 GetSetRecord.
func (r *Runtime) getSetRecord(v Value) setRecord {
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
	rec := setRecord{obj: o, size: intSize, has: has, keys: keys}
	// Use the method already read, even if the keys getter replaced it.
	if f := has.obj().native(); f != nil &&
		(f.intr == intrSetHas && o.class == classSet || f.intr == intrMapHas && o.class == classMap) {
		rec.table, _ = o.internal().(*orderedMap)
	}
	return rec
}

// Entries already have canonical keys and hashes. For native membership
// checks we can reuse both and avoid an argument slice for each call.
func (rec *setRecord) hasEntry(r *Runtime, e *mapEntry) bool {
	if rec.table != nil {
		return rec.table.lookup(e.key, e.hash) != nil
	}
	return toBoolean(r.call(rec.has, objVal(rec.obj), e.key))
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
	canon := func(v Value) Value {
		if v.IsNumber() && v.num() == 0 {
			return Number(0)
		}
		return v
	}
	r.defineFunc(sp, "union", 1, func(r *Runtime, this Value, args []Value) Value {
		m := r.thisMap(this, classSet, "union")
		rec := r.getSetRecord(arg(args, 0))
		it := r.setRecordKeys(&rec)
		res := m.clone()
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
				if rec.hasEntry(r, e) {
					res.set(k, k)
				}
			}
		} else {
			it := r.setRecordKeys(&rec)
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
		res := m.clone()
		if float64(m.size) <= rec.size {
			// other.has can change the receiver, but it cannot see this
			// dense copy. Delete by index and compact at most once.
			for i := range res.entries {
				e := &res.entries[i]
				if rec.hasEntry(r, e) {
					res.erase(e)
				}
			}
			if res.sparse() {
				res = res.clone()
			}
		} else {
			it := r.setRecordKeys(&rec)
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
		it := r.setRecordKeys(&rec)
		res := m.clone()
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
			if !rec.hasEntry(r, e) {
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
		it := r.setRecordKeys(&rec)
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
				if rec.hasEntry(r, e) {
					return False
				}
			}
			return True
		}
		it := r.setRecordKeys(&rec)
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
