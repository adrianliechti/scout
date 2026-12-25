//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"maps"
	"slices"
	"sync/atomic"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// # Objects of optimized code
//
// Optimized code takes objects from those that Go has made ahead, as the code
// of the other compiler does, and has constructors in place of new. Many of
// these objects are gone soon: points and colors that a function computes with,
// what one function returns for another to take apart. The builder follows each
// new object as long as nothing else can know it, and has its shape and what is
// in it at each place (facts.fresh). If that never ends (findUnmade) there is
// no need for the object: the code has its values in registers, and only where
// it gives up is an object made of them, for the code that goes on.

// madeObject says what objects an instruction makes.
type madeObject struct {
	proto *Object
	root  *Shape // that they begin with, for a literal with all properties
	n     int    // of a literal: how many properties it has
	room  int    // capacity needed by later oAddSlot instructions
	// inst is of a constructor, and shape and init are what its function has:
	// the shape, and the function that sets the fields, or nil.
	inst  *codeInst
	shape *Shape
	init  *Object
	// regexp is of a literal of a regular expression.
	regexp *madeRegExp
}

// madeBy returns what the call s of a constructor makes, or nil if that is not
// sure.
func (r *Runtime) madeBy(s *feedback) *madeObject {
	if s.other || s.fn == nil || s.clo == nil || s.clo.realm != r.realm || s.clo.code.isDerived {
		return nil
	}
	c, shape := s.fn.closure(), s.fn.shape
	if c == nil || shape.dict || len(shape.entries) <= protoSlot || shape.entries[protoSlot].key != atomPrototype || !s.fn.slots[protoSlot].IsObject() {
		return nil
	}
	proto := s.fn.slots[protoSlot].obj()
	return &madeObject{proto: proto, root: r.childRoot(proto), inst: c.inst, shape: shape, init: c.fieldInit}
}

// freshObject is a new object that nothing else knows, as it is at a place of
// the graph. It does not change.
type freshObject struct {
	shape *Shape
	vals  []*value
}

// freshMap has the new objects that nothing else knows at a place of the graph.
// It does not change either: states refer to it.
type freshMap map[*value]*freshObject

// owner returns the new object that base is or has the properties of, or nil.
func (base *value) owner() *value {
	o := base.plain()
	if o.op == oLoadPtr && o.at.what == memSlots {
		o = o.args[0].plain()
	}
	if o.op != oNew {
		return nil
	}
	return o
}

// made returns the new object that v is, or nil.
func (v *value) made() *value {
	if v.rep == repPair {
		v = v.args[1]
	}
	if v.rep != repPtr {
		return nil
	}
	if v = v.plain(); v.op != oNew {
		return nil
	}
	return v
}

// newObject makes one of the objects that m says.
func (b *builder) newObject(m *madeObject) *value {
	b.keep = append(b.keep, m.proto, m.root, m.inst)
	o := b.add(&value{op: oNew, rep: repPtr, object: m})
	know := func(at place2, off int32, v *value) {
		v.args, v.imm, v.rep, v.at = []*value{o}, int64(off), repPtr, at
		b.remember(memKey2{at, o, nil, int64(off)}, b.add(v))
	}
	b.remember(memKey2{place2{memShape, addressOf(m.root)}, o, nil, 0}, o)
	know(place2{what: memProto}, offObjProto, &value{op: oGuardMem, cc: 64, aux: addressOf(m.proto)})
	know(place2{what: memProto}, offObjFlags, &value{op: oGuardMask, aux: int64(objExtensible|objIsProto)<<32 | int64(objExtensible)})
	b.setFresh(o, &freshObject{shape: m.root})
	return o
}

// joinFresh keeps only objects still local to this code with the same
// shape along every edge. Merge different values of the same field just
// like different values of a local variable.
func joinFresh(edges []edge, one func(**value, func(*edge) *value)) freshMap {
	for i := range edges {
		if len(edges[i].facts.fresh) == 0 {
			return nil
		}
	}
	first := edges[0].facts.fresh
	out := make(freshMap, len(first))
next:
	for o, x := range first {
		same := true
		for i := 1; i < len(edges); i++ {
			y := edges[i].facts.fresh[o]
			if y == nil || y.shape != x.shape || len(y.vals) != len(x.vals) {
				continue next
			}
			same = same && x == y
		}
		if same {
			out[o] = x
			continue
		}
		joined := &freshObject{shape: x.shape, vals: make([]*value, len(x.vals))}
		for i := range x.vals {
			one(&joined.vals[i], func(e *edge) *value { return e.facts.fresh[o].vals[i] })
		}
		out[o] = joined
	}
	return out
}

// loopField identifies a numeric field by a local or operand holding
// its object at loop entry. The graph is rebuilt between rounds.
type loopField struct{ local, slot int }

func (k loopField) object(l *loop) *value {
	if k.local >= len(l.state.vals) {
		return nil
	}
	if v := l.state.vals[k.local]; v != nil {
		return v.made()
	}
	return nil
}

// enterObjects runs before the loop header. An object entering a
// variable phi has another name, so stop tracking it and its contents.
// Convert loop-carried numbers on the incoming edge.
func (b *builder) enterObjects(l *loop, entry map[int]*value) []*value {
	n := l.notes
	if n.loseFresh {
		b.facts.fresh = nil
		return nil
	}
	if len(b.facts.fresh) > 0 {
		for _, v := range entry {
			b.facts.leak(v)
		}
	}
	var initial []*value
	for _, k := range n.fields {
		x := b.facts.fresh[k.object(l)]
		if x == nil || k.slot >= len(x.vals) || !x.vals[k.slot].isNum() {
			n.loseFresh = true
			b.facts.fresh = nil
			return nil
		}
		initial = append(initial, b.float(x.vals[k.slot]))
	}
	return initial
}

// closeObjects checks the assumptions at the head against the merged
// back edges. An object can stay local when all paths preserve its
// identity and shape. Carry numeric updates through phis, and fall back
// to an ordinary object on escapes or changes of representation.
func (b *builder) closeObjects(l *loop) bool {
	after := b.facts
	for i := range l.notes.vars {
		if i >= len(b.locals)+len(b.stack) {
			continue
		}
		if v := b.at(i); v != nil {
			after.leak(b.best(v))
		}
	}
	for o, x := range l.facts.fresh {
		y := after.fresh[o]
		if y == x {
			continue
		}
		if y == nil || y.shape != x.shape || len(y.vals) != len(x.vals) {
			return false
		}
		for i, v := range x.vals {
			if v == y.vals[i] {
				continue
			}
			if !v.isNum() || !y.vals[i].isNum() {
				return false
			}
			local := slices.IndexFunc(l.state.vals, func(p *value) bool { return p != nil && p.made() == o })
			if local < 0 {
				return false
			}
			key := loopField{local, i}
			if !slices.Contains(l.notes.fields, key) {
				l.notes.fields = append(l.notes.fields, key)
				b.again = true
			}
		}
	}
	if !b.again {
		for _, k := range l.notes.fields {
			o := k.object(l)
			p := l.facts.fresh[o].vals[k.slot]
			if p.op != oPhi || p.loop != l || len(p.args) != 1 {
				return false
			}
			p.args = append(p.args, b.float(after.fresh[o].vals[k.slot]))
		}
	}
	return true
}

func (b *builder) setFresh(o *value, f *freshObject) {
	fresh := maps.Clone(b.facts.fresh)
	if fresh == nil {
		fresh = freshMap{}
	}
	fresh[o] = f
	b.facts.fresh = fresh
}

// leak notes that others may know the new object v from now on, and what is in
// it.
func (f *facts) leak(v *value) {
	o := v.made()
	if o == nil || f.fresh[o] == nil {
		return
	}
	vals := f.fresh[o].vals
	f.fresh = maps.Clone(f.fresh)
	delete(f.fresh, o)
	for _, v := range vals {
		f.leak(v)
	}
}

// leaks has the facts know which new objects v gives to others.
func (b *builder) leaks(v *value) {
	first := 0
	switch op := v.op; {
	case op.returnsArg(), op.isLoad(), op == oPair, op == oSame, op == oTruthy:
		return
	case op == oAddSlot, op == oStore:
		first = 1
		if op == oStore {
			first = int(v.cc)
		}
		if o := v.args[0].owner(); o != nil && b.facts.fresh[o] != nil {
			return // (they are in it)
		}
	}
	for _, x := range v.args[first:] {
		b.facts.leak(x)
	}
}

// literal compiles ordinary OpObject and OpObjectLit.
func (b *builder) literal(in *instr) bool {
	m, n := b.site().object, int(in.a)
	if m == nil || n > madeSlots {
		return false
	}
	if n == 0 {
		b.push(b.objectValue(b.newObject(m)))
		return true
	}
	first := len(b.stack) - n
	vals := make([]*value, n)
	for i := range vals {
		vals[i] = b.best(b.stack[first+i])
	}
	o := b.newObject(m)
	slots := b.slots(o)
	for i, v := range vals {
		at := place2{memSlot, int64(i)}
		b.add(&value{op: oStore, args: append([]*value{o}, b.parts(v)...), cc: 1, imm: int64(objectSize) + int64(i)*int64(valSize), at: at, aux: 1})
		b.remember(memKey2{at, slots.plain(), nil, int64(i) * int64(valSize)}, v)
	}
	b.setFresh(o, &freshObject{shape: m.root, vals: vals})
	b.stack = b.stack[:first]
	b.push(b.objectValue(o))
	return true
}

// regexp compiles OpRegExp.
func (b *builder) regexp() bool {
	m := b.site().object
	if m == nil {
		return false
	}
	o := b.newObject(m)
	last := b.constant(Number(0))
	b.remember(memKey2{place2{memSlot, 0}, b.slots(o).plain(), nil, 0}, last)
	b.setFresh(o, &freshObject{shape: m.root, vals: []*value{last}})
	b.push(b.objectValue(o))
	return true
}

// lent returns what the call s from base on is to be called with in place of a
// new regular expression: the function, and where the other object goes.
func (b *builder) lent(s *feedback, base int) (x *madeRegExp, call, at int) {
	if s.other || s.fn == nil {
		return nil, 0, 0
	}
	for _, at := range []int{base, base + 2} {
		if at >= len(b.stack) {
			break
		}
		o := b.best(b.stack[at]).made()
		if o == nil || o.object.regexp == nil {
			continue
		}
		// (it has to be as it was made, and be so after the call too)
		f, x := b.facts.fresh[o], o.object.regexp
		if f == nil || f.shape != o.object.root || f.vals[0].plain().op != oInt || f.vals[0].plain().imm != 0 || x.d.sticky {
			continue
		}
		for call, c := range x.calls {
			if c.fn == s.fn && (call >= regexpMatch) == (at != base) && (call >= regexpMatch || !x.d.global) {
				return x, call, at
			}
		}
	}
	return nil, 0, 0
}

// lend compiles a call of a builtin for a regular expression that nothing else
// knows, if this is one.
func (b *builder) lend(s *feedback, base, argc int) bool {
	x, call, at := b.lent(s, base)
	if x == nil {
		return false
	}
	if b.isFunction(b.best(b.stack[base+1]), s) == nil {
		b.stack = b.then
		return false
	}
	fn := x.calls[call].borrowed
	b.keep = append(b.keep, fn, x.lent)
	b.stack = slices.Clone(b.stack)
	b.stack[base+1] = b.objectValue(b.address(addressOf(fn), fn))
	b.stack[at] = b.objectValue(b.address(addressOf(x.lent), x.lent))
	b.then, b.before = b.stack, nil // (what the call finds)
	b.calling(base, argc, 0)
	return true
}

// construct compiles a new with the constructor in its place.
func (b *builder) construct(s *feedback, base int) bool {
	m := s.object
	if m == nil || s.notes&(noteShape|noteKind) != 0 || !b.canInline(s, true) {
		return false
	}
	args := slices.Clone(b.stack[base+1:])
	fn := b.isFunction(b.best(b.stack[base]), s)
	if fn == nil {
		return false
	}
	slots, at := b.slots(b.shaped(fn, m.shape)), place2{memSlot, protoSlot}
	proto := b.object(b.loadValue(slots, nil, 0, protoSlot*int64(valSize), at, sawObject))
	if proto == nil {
		return false
	}
	if proto.op != oPtr || proto.imm != addressOf(m.proto) {
		b.keep = append(b.keep, m.proto)
		b.guard(&value{op: oGuardPtr, args: []*value{proto}, imm: addressOf(m.proto)}, noteShape)
		b.remember(memKey2{at, slots.plain(), nil, protoSlot * int64(valSize)}, b.objectValue(b.address(addressOf(m.proto), m.proto)))
	}
	this := b.objectValue(b.newObject(m))
	return b.inPlace(s, base, this, fn, args, false, m)
}

// fieldInit compiles OpFieldInit in a constructor that is in place of new.
func (b *builder) fieldInit(in *instr) bool {
	if b.fr.object == nil {
		return false
	}
	n := len(b.stack)
	init := b.fr.object.init
	if init == nil {
		b.stack = b.stack[:n-2]
		b.goTo(in.a)
		return true
	}
	b.keep = append(b.keep, init)
	b.stack = b.stack[:n-1]
	b.push(b.objectValue(b.address(addressOf(init), init)))
	return true
}

// ---------------------------------------------------------------------------

// findUnmade finds the new objects that only this code gets to know, and
// removes what makes them and stores to them: they are where it gives up only.
func (g *graph) findUnmade() {
	var all []*value
	for _, b := range g.blocks {
		for _, v := range b.ins {
			if v.op == oNew {
				v.unmade = true
				all = append(all, v)
			}
		}
	}
	if len(all) == 0 {
		return
	}
	again := true
	needed := func(v *value) {
		if v = v.made(); v != nil && v.unmade {
			v.unmade, again = false, true
		}
	}
	states := map[*state]bool{}
	state := func(s *state) {
		if s == nil || states[s] {
			return
		}
		states[s] = true
		s.eachMade(func(o *value) {
			if s.fresh[o] == nil {
				needed(o)
			}
		})
	}
	for again {
		again = false
		clear(states)
		for _, b := range g.blocks {
			for _, v := range b.ins {
				state(v.state)
				switch op := v.op; {
				case op == oPair:
					continue
				case op == oGuardRoom, op == oGuardShape && v.state == nil, op == oGuardMem && v.state == nil, op == oGuardMask && v.state == nil:
					continue // (it holds)
				case op == oLoadPtr && v.at.what == memSlots && v.args[0].made() != nil:
					continue
				case op == oAddSlot, op == oStore:
					first := 1
					if op == oStore {
						first = int(v.cc)
					}
					if o := v.args[0].owner(); o != nil {
						if o.unmade {
							continue
						}
						needed(o)
					}
					for _, x := range v.args[first:] {
						needed(x)
					}
				default:
					for _, x := range v.args {
						if o := x.owner(); o != nil {
							needed(o)
						}
						needed(x)
					}
				}
			}
		}
		for _, l := range g.loops {
			state(l.state)
		}
	}
	if !slices.ContainsFunc(all, func(v *value) bool { return v.unmade }) {
		return
	}
	for _, b := range g.blocks {
		b.ins = slices.DeleteFunc(b.ins, func(v *value) bool {
			switch v.op {
			case oNew:
				return v.unmade
			case oGuardRoom, oGuardShape, oGuardMem, oGuardMask, oLoadPtr, oAddSlot, oStore:
				o := v.args[0].owner()
				return o != nil && o.unmade
			}
			return false
		})
	}
}

// eachMade calls do for the new objects that s has, those in others
// included as long as these are not made.
func (s *state) eachMade(do func(o *value)) {
	var seen []*value
	var visit func(v *value)
	visit = func(v *value) {
		o := v.made()
		if o == nil || slices.Contains(seen, o) {
			return
		}
		seen = append(seen, o)
		if do(o); o.unmade {
			for _, v := range s.fresh[o].vals {
				visit(v)
			}
		}
	}
	s.eachValue(visit)
}

// each calls do for the values that s needs: of objects that are not made
// what is in them.
func (s *state) each(do func(*value)) {
	if s == nil {
		return
	}
	var seen []*value
	var visit func(v *value)
	visit = func(v *value) {
		o := v.made()
		if o == nil || !o.unmade {
			do(v)
			return
		}
		if !slices.Contains(seen, o) {
			seen = append(seen, o)
			for _, v := range s.fresh[o].vals {
				visit(v)
			}
		}
	}
	s.eachValue(visit)
}

// eachValue calls do for the variables and operands of s.
func (s *state) eachValue(do func(*value)) {
	for ; s != nil; s = s.up {
		for i, x := range s.vals {
			if x != nil && (s.home == nil || !s.home[i]) {
				do(x)
			}
		}
		if s.fr.up != nil {
			do(s.fr.this)
			do(s.fr.fn)
			if s.fr.own {
				for _, x := range s.fr.args {
					do(x)
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------

// newObject emits an oNew.
func (e *optEmitter) newObject(m *mop, out masm.R) {
	a, x := e.a, m.v.object
	slow, back := a.NewLabel(), a.NewLabel()
	if x.regexp != nil {
		a.Jmp(slow)
		a.Bind(back)
		e.madeByGo(m, x, out, slow, back)
		return
	}
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
	list, n := int32(offFreshList), int32(offFreshN)
	if x.inst != nil {
		a.MovImm(out, uint64(addressOf(x.inst)))
		a.MovImm(jT0, uint64(addressOf(x.proto)))
		a.Br64Mem(masm.NE, jT0, out, offFreshProto, slow)
	} else {
		at := offRealmMade + int32(max(x.n, x.room))*madeObjectsSize
		list, n = at+offObjectsList, at+offObjectsN
		a.Ld64(out, jState, offRealm)
	}
	a.Ld64(jT0, out, n)
	a.Br64Imm(masm.EQ, jT0, 0, slow)
	a.AddImm(jT0, jT0, -1)
	a.St64(out, n, jT0)
	a.Ld64(out, out, list)
	a.AddMul8(out, out, jT0)
	a.Ld64(jT0, out, 0)
	a.St64Imm(out, 0, 0)
	a.Mov(out, jT0)
	if x.inst == nil {
		a.MovImm(jT0, uint64(addressOf(x.root)))
		a.St64(out, offObjShape, jT0)
		if x.room > x.n {
			a.St64Imm(out, offObjSlots+ptrSize, int32(x.n))
		}
	}
	a.Bind(back)
	e.madeByGo(m, x, out, slow, back)
}

// madeByGo has Go make an object at slow.
func (e *optEmitter) madeByGo(m *mop, x *madeObject, out masm.R, slow, back masm.Label) {
	e.objects = append(e.objects, x)
	e.helpAnd(m, 0, exitNew, int32(len(e.objects)-1), slow, back, func() { e.a.Ld64(out, jState, offJitGot) })
}

// make returns a new object of m.
func (r *Runtime) make(m *madeObject) *Object {
	if m.inst != nil {
		return r.takeFreshOf(&m.inst.fresh, m.proto)
	}
	if m.regexp != nil {
		return r.newRegExpOf(m.regexp.lent.ext)
	}
	var vals [madeSlots]Value
	n := max(m.n, m.room)
	o := r.newLiteralObject(m.root, vals[:n])
	o.slots = o.slots[:m.n]
	r.objectsAhead(n, false)
	return o
}

// optObject is an object that optimized code has only the values of.
type optObject struct {
	object   *madeObject
	shape    *Shape
	first, n int32 // of the exitTables' vals
}

// unmade makes the objects of an exit that are not made yet: at returns
// what is at a location.
type unmade struct {
	r    *Runtime
	c    *optCode
	objs []optObject
	done []*Object
	at   func(optLoc) Value
}

// unmadeCount counts the objects that get made (for tests).
var unmadeCount atomic.Int64

func (u *unmade) get(i uint32) Value {
	if u.done == nil {
		u.done = make([]*Object, len(u.objs))
	}
	if o := u.done[i]; o != nil {
		return objVal(o)
	}
	x := &u.objs[i]
	var o *Object
	switch m := x.object; {
	case m.inst != nil:
		o = newObjectRoom(m.proto, m.root, max(m.inst.fresh.slots, int(x.n)))
	case m.regexp != nil:
		o = u.r.newRegExpOf(m.regexp.lent.ext)
		o.slots = o.slots[:0]
	default:
		o = newObjectRoom(m.proto, m.root, int(x.n))
	}
	u.done[i] = o // (it may be in itself)
	unmadeCount.Add(1)
	for _, l := range u.c.tables.vals[x.first : x.first+x.n] {
		o.slots = append(o.slots, u.at(l))
	}
	o.shape = x.shape
	return objVal(o)
}
