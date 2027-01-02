package js

import (
	"slices"
	"sync"
)

// Structured cloning of plain data, such as what JSON.parse returns: pages
// send workers a lot of it. A worker has a runtime of its own on another
// goroutine, so that what it is sent can't be an object of the sender's.

// Packed is a value taken apart: it belongs to no runtime. Any goroutine may
// have it.
type Packed struct {
	from    *Runtime
	ops     []uint32 // what Unpack makes, in order: a pack… with its operands
	vals    []Value  // primitives
	keys    [][]string
	bufs    []packedBuffer
	moved   int // how many of bufs were transferred: they are the first
	objects int // how many pkRef can name
}

type packedBuffer struct {
	data   []byte
	shared *arrayBuffer // of a SharedArrayBuffer, which has the same memory after
}

const (
	pkVal    uint32 = iota // the next value
	pkNums                 // n: an array of the next n values, numbers or holes
	pkArray                // n: an array of n elements that follow
	pkObject               // k: an object with the properties keys[k], whose values follow
	pkRef                  // i: the object made as number i
	pkBuffer               // b: the buffer bufs[b]
	pkTyped                // b, kind, offset, length: a view of it
	pkView                 // b, offset, length: a DataView
	pkMap                  // n: a Map of n keys and values that follow
	pkSet                  // n: a Set of n values that follow
	pkDate                 // of the next value
	pkRegExp               // of the next two values
	pkBoxed                // the next value as an object
)

// maxPackDepth is how deep Pack follows objects in objects.
const maxPackDepth = 1000

// Pack takes v apart, as structured cloning does, where v is made only of
// primitives, arrays, ordinary objects, maps, sets, dates, regular
// expressions, buffers and their views of this realm. The buffers of transfer
// are moved: they are detached. SharedArrayBuffers are only taken if shared
// is set.
//
// ok is false for anything else, for what cannot be cloned, and for what runs
// script (getters, proxies): then v and transfer are as they were.
func (re *Realm) Pack(v Value, transfer []Value, shared bool) (q *Packed, ok bool) {
	r := re.rt
	if r.filling != nil {
		return nil, false
	}
	room := packRooms.Get().(*packRoom)
	p := packer{Packed: &Packed{from: r, ops: room.ops, vals: room.vals}, r: r, realm: re.in(), shared: shared, seen: room.seen}
	defer func() {
		for _, o := range p.seen {
			o.alen = 0
		}
		ops, vals := p.ops, p.vals
		if p.ops, p.vals = nil, nil; ok {
			p.ops, p.vals = slices.Clone(ops), slices.Clone(vals)
		}
		room.put(ops, vals, p.seen)
	}()
	for _, t := range transfer {
		if !t.IsObject() || !p.plainBuffer(t.obj()) || !t.obj().Transferable() || !p.transfer(t.obj()) {
			return nil, false
		}
	}
	p.moved = len(p.bufs)
	if !p.value(v) {
		return nil, false
	}
	for _, t := range transfer {
		_ = t.obj().Detach()
	}
	p.objects = len(p.seen)
	return p.Packed, true
}

// packRoom is where Pack puts what it finds: how much that is turns out at the
// end, and slices that grow as far are most of the work.
type packRoom struct {
	ops  []uint32
	vals []Value
	seen []*Object
}

var packRooms = sync.Pool{New: func() any { return new(packRoom) }}

func (room *packRoom) put(ops []uint32, vals []Value, seen []*Object) {
	clear(vals)
	clear(seen)
	room.ops, room.vals, room.seen = ops[:0], vals[:0], seen[:0]
	packRooms.Put(room)
}

// Shared reports whether q has shared memory: what it is unpacked to then has
// the same.
func (q *Packed) Shared() bool {
	return slices.ContainsFunc(q.bufs, func(b packedBuffer) bool { return b.shared != nil })
}

// Copy returns q with buffers of its own, to unpack once more.
func (q *Packed) Copy() *Packed {
	c := *q
	c.bufs = make([]packedBuffer, len(q.bufs))
	for i, b := range q.bufs {
		if b.shared == nil {
			b.data = append(make([]byte, 0, len(b.data)), b.data...)
		}
		c.bufs[i] = b
	}
	return &c
}

// Detached returns the primitive v for another runtime to have: a string's
// characters are shared, but not what the engine notes with them.
func (v Value) Detached() Value {
	if !v.IsString() || v.str().shared {
		return v
	}
	s := v.str()
	s.flatten()
	return strVal(&String{p: s.p, size: s.size, form: s.form})
}

type packer struct {
	*Packed
	r      *Runtime
	realm  *realm
	shared bool
	// seen are the objects visited. The alen of one, which only slow arrays
	// use, is its index plus one meanwhile: most data has no object twice,
	// and a map takes longer than all the rest.
	seen    []*Object
	buffers map[*Object]int // their indexes in bufs
	shapes  map[*Shape]*packedShape
	last    *packedShape
	protos  map[*Object]bool // whether instances of a class are cloned as objects
	depth   int
}

// packedShape says how to pack the objects of a shape.
type packedShape struct {
	of    *Shape
	keys  uint32 // the index in Packed.keys
	slots []int32
}

func (p *packer) op(ops ...uint32) { p.ops = append(p.ops, ops...) }

func (p *packer) prim(v Value) {
	if v.IsString() {
		v.str().flatten() // (then it has what another goroutine reads)
	}
	p.vals = append(p.vals, v)
}

func (p *packer) value(v Value) bool {
	switch v.Kind() {
	case KindUndefined, KindNull, KindBool, KindNumber, KindString, KindBigInt:
		p.op(pkVal)
		p.prim(v)
		return true
	case KindObject:
		return p.object(v.obj())
	}
	return false
}

func (p *packer) object(o *Object) bool {
	if o.class == classArrayBuffer || o.class == classSharedArrayBuffer {
		b, ok := p.buffer(o)
		p.op(pkBuffer, b)
		return ok
	}
	if i := int(o.alen); i != 0 {
		p.op(pkRef, uint32(i-1))
		return i <= len(p.seen) && p.seen[i-1] == o
	}
	if p.depth == maxPackDepth {
		return false
	}
	p.depth++
	defer func() { p.depth-- }()
	switch o.class {
	case classObject, classArray:
		if o.flags&(objExotic|objCallable) != 0 || o.internal() != nil || o.hclass() != nil {
			return false
		}
		if o.class == classArray {
			return p.array(o)
		}
		return p.ordinary(o)
	case classTypedArray:
		ta, ok := o.internal().(*typedArray)
		if !ok || ta.tracking || o.proto != p.realm.typedArrayProtos[ta.kind] || ta.isOutOfBounds(p.r) {
			return false
		}
		p.visit(o)
		b, ok := p.buffer(ta.buf)
		p.op(pkTyped, b, uint32(ta.kind), uint32(ta.offset), uint32(ta.fixedLen))
		return ok
	case classDataView:
		dv, ok := o.internal().(*dataView)
		if !ok || dv.tracking || o.proto != p.realm.dataViewProto || dv.outOfBounds() {
			return false
		}
		p.visit(o)
		b, ok := p.buffer(dv.buf)
		p.op(pkView, b, uint32(dv.offset), uint32(dv.length))
		return ok
	case classMap, classSet:
		m, ok := o.internal().(*orderedMap)
		if !ok {
			return false
		}
		p.visit(o)
		if o.class == classMap {
			p.op(pkMap, m.size)
		} else {
			p.op(pkSet, m.size)
		}
		for i := range m.entries {
			e := &m.entries[i]
			if e.key.isEmpty() {
				continue
			}
			if !p.value(e.key) || o.class == classMap && !p.value(e.value) {
				return false
			}
		}
		return true
	case classDate:
		t, ok := o.internal().(Value)
		p.visit(o)
		p.op(pkDate)
		p.prim(t)
		return ok
	case classRegExp:
		d, ok := o.internal().(*regexpData)
		if !ok {
			return false
		}
		p.visit(o)
		p.op(pkRegExp)
		p.prim(strVal(d.source))
		p.prim(StringValue(d.flags))
		return true
	case classBoolean, classNumber, classString, classBigInt:
		v, ok := o.internal().(Value)
		p.visit(o)
		p.op(pkBoxed)
		p.prim(v)
		return ok
	}
	return false
}

func (p *packer) visit(o *Object) {
	p.seen = append(p.seen, o)
	o.alen = uint32(len(p.seen))
}

func (p *packer) array(o *Object) bool {
	a := o.dense()
	if a == nil || o.proto != p.realm.arrayProto || len(o.shape.entries) != 0 {
		return false
	}
	p.visit(o)
	numbers := true
	for _, v := range a.arr {
		if !v.IsNumber() && !v.isEmpty() { // (a hole stays one)
			numbers = false
			break
		}
	}
	if numbers {
		p.op(pkNums, uint32(len(a.arr)))
		p.vals = append(p.vals, a.arr...)
		return true
	}
	p.op(pkArray, uint32(len(a.arr)))
	for _, v := range a.arr {
		if v.isEmpty() {
			p.op(pkVal)
			p.vals = append(p.vals, v)
		} else if !p.value(v) {
			return false
		}
	}
	return true
}

func (p *packer) ordinary(o *Object) bool {
	if o.dense() != nil || o.proto != nil && o.proto != p.realm.objectProto && !p.plainProto(o.proto) {
		return false
	}
	s := p.shape(o.shape)
	if s == nil {
		return false
	}
	p.visit(o)
	p.op(pkObject, s.keys)
	for _, slot := range s.slots {
		if !p.value(o.slots[slot]) {
			return false
		}
	}
	return true
}

// plainProto reports whether the objects that inherit from proto are ordinary
// ones, such as instances of a program's class, which are cloned without it.
// The host's objects have a toStringTag, or a hidden symbol.
func (p *packer) plainProto(proto *Object) bool {
	plain, known := p.protos[proto]
	if known {
		return plain
	}
	plain = true
	for o := proto; plain && o != nil && o != p.realm.objectProto; o = o.proto {
		plain = o.class == classObject && o.flags&(objExotic|objCallable) == 0 && o.internal() == nil && o.hclass() == nil
		for _, e := range o.shape.entries {
			if e.key == atomInvalid || e.key.isIndex() {
				continue
			}
			if sym := p.r.atoms.entry(e.key).sym; sym != nil && (sym.hidden || e.key == symToStringTag) {
				plain = false
			}
		}
	}
	if p.protos == nil {
		p.protos = map[*Object]bool{}
	}
	p.protos[proto] = plain
	return plain
}

// shape returns how to pack objects of the shape s: their enumerable
// properties with a string for a key. It is nil if one is an accessor.
func (p *packer) shape(s *Shape) *packedShape {
	if p.last != nil && p.last.of == s {
		return p.last
	}
	if ps, ok := p.shapes[s]; ok {
		p.last = ps
		return ps
	}
	ps := &packedShape{of: s, keys: uint32(len(p.keys))}
	var keys []string
	for i, e := range s.entries {
		if e.key == atomInvalid {
			continue
		}
		if !e.key.isIndex() {
			if sym := p.r.atoms.entry(e.key).sym; sym != nil {
				if sym.hidden { // (the host knows the object)
					return nil
				}
				continue
			}
		}
		if e.flags&propEnumerable == 0 {
			continue
		}
		if e.flags&propAccessor != 0 {
			return nil
		}
		keys, ps.slots = append(keys, p.r.atoms.goString(e.key)), append(ps.slots, int32(i))
	}
	p.keys = append(p.keys, keys)
	if p.shapes == nil {
		p.shapes = map[*Shape]*packedShape{}
	}
	p.shapes[s], p.last = ps, ps
	return ps
}

func (p *packer) plainBuffer(o *Object) bool {
	ab, ok := o.internal().(*arrayBuffer)
	return ok && o.proto == p.realm.arrayBufferProto && !ab.shared && !ab.immutable && !ab.resizable && !ab.detached
}

// transfer notes that o is to be moved, unless it was before.
func (p *packer) transfer(o *Object) bool {
	if _, twice := p.buffers[o]; twice {
		return false
	}
	p.add(o, packedBuffer{data: o.internal().(*arrayBuffer).data})
	return true
}

func (p *packer) add(o *Object, b packedBuffer) uint32 {
	if p.buffers == nil {
		p.buffers = map[*Object]int{}
	}
	i := len(p.bufs)
	p.buffers[o], p.bufs = i, append(p.bufs, b)
	return uint32(i)
}

func (p *packer) buffer(o *Object) (uint32, bool) {
	if i, ok := p.buffers[o]; ok {
		return uint32(i), true
	}
	if p.plainBuffer(o) {
		data := o.internal().(*arrayBuffer).data
		return p.add(o, packedBuffer{data: append(make([]byte, 0, len(data)), data...)}), true
	}
	if ab, ok := o.internal().(*arrayBuffer); ok && ab.shared && p.shared && o.class == classSharedArrayBuffer {
		return p.add(o, packedBuffer{shared: ab}), true
	}
	return 0, false
}

// Unpack makes the value again in the realm to, on whose goroutine it runs,
// and the transferred buffers. It gives the buffers their bytes, so that it
// can be called once.
func (q *Packed) Unpack(to *Realm) (v Value, moved []Value) {
	r := to.rt
	prev := r.realm
	r.realm = to.in()
	defer func() { r.realm = prev }()
	u := unpacker{Packed: q, r: r, here: q.from == r, shapes: make([]madeShape, len(q.keys)), buffers: make([]*Object, len(q.bufs))}
	if q.objects > 0 {
		u.made = make([]*Object, 0, q.objects)
	}
	v = u.value()
	for i := range q.moved {
		moved = append(moved, objVal(u.buffer(uint32(i))))
	}
	return v, moved
}

type unpacker struct {
	*Packed
	r       *Runtime
	here    bool // it was packed in the same runtime
	op, val int  // the next ones
	made    []*Object
	shapes  []madeShape
	buffers []*Object
	str     *String // the last string, and what it is here
	strHere Value
}

type madeShape struct {
	known bool
	keys  []Atom
	to    *Shape // nil if they have too many properties
}

// prim returns the next primitive. Another runtime's string has the same
// characters, but what the engine notes in a String is a runtime's own.
func (u *unpacker) prim() Value {
	v := u.vals[u.val]
	u.val++
	if u.here || !v.IsString() {
		return v
	}
	if s := v.str(); s != u.str {
		u.str, u.strHere = s, v.Detached()
	}
	return u.strHere
}

func (u *unpacker) arg() uint32 {
	a := u.ops[u.op]
	u.op++
	return a
}

func (u *unpacker) add(o *Object) Value {
	u.made = append(u.made, o)
	return objVal(o)
}

func (u *unpacker) buffer(i uint32) *Object {
	if u.buffers[i] == nil {
		re := (*Realm)(u.r.realm)
		if b := u.bufs[i]; b.shared != nil {
			u.buffers[i] = re.NewSharedArrayBuffer(nil)
			u.buffers[i].ext.internal = b.shared
		} else {
			u.buffers[i] = re.NewArrayBuffer(b.data)
		}
	}
	return u.buffers[i]
}

func (u *unpacker) value() Value {
	r := u.r
	switch op := u.arg(); op {
	case pkVal:
		return u.prim()
	case pkRef:
		return objVal(u.made[u.arg()])
	case pkBuffer:
		return objVal(u.buffer(u.arg()))
	case pkTyped:
		b, kind, offset, n := u.buffer(u.arg()), taKind(u.arg()), int(u.arg()), int(u.arg())
		return u.add(r.newTypedArrayObject(kind, r.typedArrayProtos[kind], b, offset, n, false))
	case pkView:
		b, offset, n := u.buffer(u.arg()), int(u.arg()), int(u.arg())
		o := r.newObjectProto(r.dataViewProto, classDataView)
		o.extend().internal = &dataView{buf: b, offset: offset, length: n}
		return u.add(o)
	case pkMap, pkSet:
		return u.mapOrSet(op == pkMap, int(u.arg()))
	case pkDate:
		return u.add((*Realm)(r.realm).NewDate(u.prim().num()))
	case pkRegExp:
		source, flags := u.prim(), u.prim()
		return u.add(r.regexpCreate(source, flags))
	case pkBoxed:
		return u.add(r.wrapPrimitive(u.prim()))
	case pkObject:
		k := u.arg()
		return u.object(&u.shapes[k], u.keys[k])
	default:
		return u.array(op == pkNums, int(u.arg()))
	}
}

func (u *unpacker) array(numbers bool, n int) Value {
	var c *Object
	if n > 0 {
		c = u.r.madeObject(n, true)
	}
	if c == nil {
		made, arr := objectWith[arrayObject](n)
		c = made.init(u.r.rootShape, u.r.arrayProto, arr)
	}
	v := u.add(c)
	to := c.elements()
	if numbers {
		u.val += copy(to, u.vals[u.val:u.val+n])
		return v
	}
	for i := range to {
		to[i] = u.value()
	}
	return v
}

func (u *unpacker) object(s *madeShape, keys []string) Value {
	r := u.r
	if !s.known {
		s.known, s.keys = true, make([]Atom, len(keys))
		if len(keys) <= shapeMaxShared {
			s.to = r.rootShape
		}
		for i, k := range keys {
			s.keys[i] = r.atoms.internGo(k)
			if s.to != nil {
				s.to = s.to.withProp(s.keys[i], propDefault)
			}
		}
	}
	var c *Object
	if s.to == nil {
		c = r.NewObject()
	} else if c = r.madeObject(len(keys), false); c == nil {
		var slots []Value
		c, slots = objectWith[Object](len(keys))
		c.slots, c.proto, c.flags = slots, r.objectProto, objExtensible
	}
	o := u.add(c)
	for i := range keys {
		if v := u.value(); s.to != nil {
			c.slots[i] = v
		} else {
			r.addProp(c, s.keys[i], v, propDefault)
		}
	}
	if s.to != nil {
		c.shape = s.to
	}
	return o
}

func (u *unpacker) mapOrSet(isMap bool, n int) Value {
	r := u.r
	r.need(lazyCollections)
	m := newOrderedMap()
	o := Object{shape: r.rootShape, proto: r.setProto, class: classSet, flags: objExtensible}
	if isMap {
		o.proto, o.class = r.mapProto, classMap
	}
	v := u.add(newExtObject(o, objExt{internal: m}))
	if n == 0 {
		return v
	}
	size := mapSmall
	for size < n {
		size *= 2
	}
	m.allocEntries(size)
	for range n { // (the keys differ, as they did)
		e := mapEntry{key: u.value()}
		if e.value = e.key; isMap {
			e.value = u.value()
		}
		e.hash = mapHash(e.key)
		m.appendEntry(&e)
		m.size++
	}
	return v
}

// sharedGrow makes one of the runtimes that have a growable SharedArrayBuffer
// wait for another that grows it.
var sharedGrow sync.Mutex

// growShared makes the shared buffer n bytes long, for all runtimes that have
// it. Its memory has room for that and stays where it is, and others may
// write there as soon as it is long enough.
func (ab *arrayBuffer) growShared(n int) bool {
	sharedGrow.Lock()
	defer sharedGrow.Unlock()
	if n > ab.maxLen || n < len(ab.data) {
		return false
	}
	ab.data = ab.data[:n]
	return true
}
