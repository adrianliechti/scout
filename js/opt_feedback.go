//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"math/bits"
	"slices"
	"weak"
)

// # What the optimizer knows of the values
//
// Before it compiles a function the interpreter runs that for a while with
// each instruction noted: what it gets and what results, the shapes of
// objects, the functions that calls call and which way conditional jumps go
// (Runtime.watch). Go gets to do that whenever compiled code has used up its
// fuel, which is most often in the functions that run most. When optimized
// code gives up it is noted for some more instructions what is different.

// A kindSet has the kinds of values that there were.
type kindSet uint8

const (
	sawInt   kindSet = 1 << iota // a number that is an integer of 32 bits, not -0
	sawFloat                     // another number
	sawBool
	sawUndefined // or null
	sawString
	sawObject
	sawOther

	sawNumber = sawInt | sawFloat
)

func kindOf(v Value) kindSet {
	switch v.Kind() {
	case KindNumber:
		if n := v.num(); n == float64(int32(n)) && (n != 0 || !math.Signbit(n)) {
			return sawInt
		}
		return sawFloat
	case KindBool:
		return sawBool
	case KindUndefined, KindNull:
		return sawUndefined
	case KindString:
		return sawString
	case KindObject:
		return sawObject
	}
	return sawOther
}

func (k kindSet) only(of kindSet) bool { return k != 0 && k&^of == 0 }
func (k kindSet) one() bool            { return bits.OnesCount8(uint8(k)) == 1 }

// An access is where a property was: in slot idx of an object of the shape,
// or of holder, for objects with that shape and the prototype proto as long
// as protoEpoch does not change. next is the shape after adding it.
type access struct {
	shape  *Shape
	holder *Object
	proto  *Object
	next   *Shape
	idx    int32
	epoch  uint32
	getter getterKind
	// own says that the object has the accessor itself, and is the holder. Its
	// shape is no other object's then, and another one when properties change.
	own  bool
	atom Atom // of a private name
	// calls is what aGetter calls, if that is a function of a script. Only an
	// optJob has it.
	calls *accessorCall
	// chain is what the prototypes are up to holder, or all, for these to be
	// checked in place of protoEpoch, which changes all the time while
	// scripts are loaded. It is only set by refresh.
	chain []chainLink
}

type chainLink struct {
	o *Object
	s *Shape
}

// refresh has at be as the prototypes are now, for in. It reports whether
// that is possible.
func (at *access) refresh(r *Runtime, in *instr) bool {
	if at.holder == nil && at.next == nil {
		return true
	}
	if at.own {
		at.epoch = r.protoEpoch // (it does not matter to them)
		return at.holder.shape == at.shape
	}
	if at.epoch != r.protoEpoch && in.op != OpDefPrivate {
		p, i := r.chainLookup(at.proto, Atom(in.a))
		switch {
		case p != nil && at.next == nil:
			at.holder, at.idx = p, int32(i)
			at.setGetter()
		case p != nil || i != notThere:
			return false
		case at.next == nil:
			at.holder, at.getter = absent, noGetter
		}
	}
	at.epoch, at.chain = r.protoEpoch, nil
	plain := true
	for p := at.proto; p != nil; p = p.proto {
		p.flags |= objIsProto
		at.chain = append(at.chain, chainLink{p, p.shape})
		if plain = plain && !p.shape.dict && len(at.chain) <= 4; p == at.holder {
			break
		}
	}
	if !plain {
		at.chain = nil
	}
	return true
}

func (at *access) setGetter() {
	at.getter = noGetter
	if h := at.holder; h != nil && h != absent && h.slots[at.idx].isAccessor() {
		at.getter = aGetter
		if g := h.slots[at.idx].accessor().get; g != nil && g.flags&objLengthGetter != 0 {
			at.getter = lengthGetter
		} else if g != nil && g.flags&objNative != 0 {
			switch g.internal().(*nativeFunc).intr {
			case intrMapSize:
				at.getter = mapSizeGetter
			case intrSetSize:
				at.getter = setSizeGetter
			}
		}
	}
}

// An accessorCall is a call of the function fn, whose closure is clo, by the
// accessor at.
type accessorCall struct {
	at  *accessor
	fn  *Object
	clo *closure
}

// call returns the call that the accessor makes for in, nil if that is not of
// a function of a script in realm.
func (at *access) call(realm *realm, in *instr) *accessorCall {
	if at.getter != aGetter {
		return nil
	}
	a := at.holder.slots[at.idx].accessor()
	f := a.get
	if in.op == OpPutField {
		f = a.set
	}
	if f == nil {
		return nil
	}
	c := f.closure()
	if c == nil || c.realm != realm || c.code.isGen || c.code.isAsync || c.code.isClassCtor {
		return nil
	}
	return &accessorCall{a, f, c}
}

type getterKind uint8

const (
	noGetter getterKind = iota
	aGetter
	lengthGetter // of typed arrays
	mapSizeGetter
	setSizeGetter
)

const maxAccesses = 4

// A seenAccess is an access as it is kept until its function is compiled:
// what is watched may be of a page that is gone by then.
type seenAccess struct {
	access            // without holder and proto
	holderIs, protoIs weak.Pointer[Object]
}

func (at access) seen() seenAccess {
	s := seenAccess{at, weak.Make(at.holder), weak.Make(at.proto)}
	s.holder, s.proto = nil, nil
	return s
}

// is reports whether at is the same.
func (s *seenAccess) is(at *access) bool {
	return s.shape == at.shape && s.next == at.next && s.idx == at.idx && s.epoch == at.epoch && s.getter == at.getter &&
		s.holderIs.Value() == at.holder && s.protoIs.Value() == at.proto
}

// get returns the access, if there are still such objects.
func (s *seenAccess) get() (at access, ok bool) {
	at = s.access
	at.holder, at.proto = s.holderIs.Value(), s.protoIs.Value()
	return at, s.holderIs == weak.Make(at.holder) && s.protoIs == weak.Make(at.proto)
}

// hold has s, a copy, refer to what was seen.
func (s *feedback) hold() {
	s.fn = s.fnIs.Value()
	for i := range s.seen {
		if at, ok := s.seen[i].get(); ok {
			s.accesses = append(s.accesses, at)
		}
	}
	if len(s.accesses) == 0 && len(s.seen) > 0 {
		s.n = 0 // (as if it had not been watched)
	}
	s.seen = nil
}

// feedback is what is known of an instruction.
type feedback struct {
	n    uint32
	out  kindSet // the results
	a, b kindSet // the operands: the last is b
	// notes is why code that was optimized for it gave up (note*).
	notes uint8
	// jumped and stayed count what a conditional jump did.
	jumped, stayed uint32

	// lex is the binding of a global variable, and lexV what it has if that
	// is a constant.
	lex      *globalLexBinding
	lexV     Value
	lexConst bool

	seen     []seenAccess
	accesses []access // the same, in an optJob
	odd      bool     // there were others, that have no such place
	gaveUp   uint32   // the code that had to for another one
	full     bool     // there was no room for another property
	elems    elemSet
	// parts are what the first two that OpUnpack gets are, and lists the
	// kinds of iterations over maps and sets (1 << iterKind).
	parts  [2]kindSet
	lists  uint8
	array  taKind // of typed arrays
	count  int32  // how many elements OpCallSpread gets
	offset bool   // some of these begin in the middle of their buffer

	// fnIs is the function that a call called, if always the same (and fn is
	// too, in an optJob), clo has its code and nothing that it knows.
	fnIs  weak.Pointer[Object]
	fn    *Object
	clo   *closure
	other bool // it called several

	// object is what a new or a literal makes, if that is always the same (in
	// an optJob).
	object *madeObject

	// via is the call that f.call or f.apply makes, if that is the function.
	via *feedback
}

// An elemSet says what the elements that an instruction accessed were of.
type elemSet uint16

const (
	elemArray elemSet = 1 << iota
	elemTyped         // of one kind of typed arrays
	elemString
	elemBeyond // there was none
	elemOdd    // something else
	// and of those that are stored to an array:
	elemHeld // it was there already
	elemHole // there was none in its place
	elemNew  // it was added at the end
	// and of iterations:
	elemList // a map or set
	elemIter // an iterator of one
)

const (
	noteKind    = 1 << iota // the kinds of the values are other ones
	noteWide                // an integer has more than 32 bits, or is -0
	noteHoist               // it would not have been performed where a loop begins
	noteReached             // it was, though it had not been before
	noteShape               // an object has another shape, or a call another function
	noteIndex               // there is no such element
	noteLoop                // of a loop: what it begins with is no such number
)

// watched is what Runtime.watch remembers of the instruction before.
type watched struct {
	fr    *frame
	pc    int
	shape *Shape
}

// watchPut notes the object o that may get another property.
func (s *feedback) watchPut(r *Runtime, o Value) {
	r.optim.last.shape = shapeOf(o)
	if !o.IsObject() {
		return
	}
	p := o.obj()
	s.full = s.full || len(p.slots) == cap(p.slots)
	if p.shape.hasIter || p == r.arrayIteratorProto {
		s.odd = true // (see oGuardPlain; no other object has the shape of that)
	}
}

func (r *Runtime) feedbackOf(fr *frame) []feedback {
	o := fr.inst.optimizing()
	if o.sites == nil {
		o.sites = make([]feedback, len(fr.code.code))
	}
	return o.sites
}

// watch notes what the instruction in of fr is about to do, and what the one
// before resulted in.
func (r *Runtime) watch(fr *frame, in *instr) {
	sites := r.feedbackOf(fr)
	st, sp := fr.stack, fr.sp
	if w := &r.optim.last; w.fr == fr && w.pc == fr.pc-1 && sp > 0 {
		sites[w.pc].out |= kindOf(st[sp-1])
	} else if fr.pc > 0 && sp > 0 && w.fr != nil && w.fr != fr {
		if op := fr.code.code[fr.pc-1].op; op == OpCall || op == OpNew || op == OpCallSpread || op == OpGetField || op == OpGetField2 { // it has returned
			sites[fr.pc-1].out |= kindOf(st[sp-1])
		}
	}
	r.optim.last = watched{fr: fr, pc: fr.pc}
	s := &sites[fr.pc]
	s.n++
	if sp > 0 {
		s.b |= kindOf(st[sp-1])
	}
	if sp > 1 {
		s.a |= kindOf(st[sp-2])
	}
	if fr.pc == 0 {
		o := fr.inst.optimizing()
		if o.params == nil {
			o.params = make([]kindSet, fr.code.nparams+1)
		}
		for i := range o.params[1:] {
			o.params[i+1] |= kindOf(fr.regs[i])
		}
		o.params[0] |= kindOf(fr.this)
	}
	switch in.op {
	case OpGetField, OpGetField2:
		if r.optim.last.shape = shapeOf(st[sp-1]); st[sp-1].IsString() {
			r.optim.last.shape = primitiveShape
		}
		if Atom(in.a) == atomLength {
			s.watchLength(st[sp-1])
		}
	case OpPutField, OpDefineField:
		s.watchPut(r, st[sp-2])
	case OpGetPrivate, OpGetPrivate2:
		r.optim.last.shape = shapeOf(st[sp-2])
	case OpPutPrivate:
		r.optim.last.shape = shapeOf(st[sp-3])
	case OpDefPrivate:
		if in.a == 0 {
			s.watchPut(r, st[sp-3])
		} else {
			s.watchPut(r, st[sp-2])
		}
	case OpGetElem, OpGetElem2:
		s.watchElem(st[sp-2], st[sp-1], false)
	case OpPutElem:
		s.a |= kindOf(st[sp-2])
		s.watchElem(st[sp-3], st[sp-2], true)
	case OpIn:
		s.watchElem(st[sp-1], st[sp-2], false)
	case OpUnpack:
		if a := r.denseIteration(st[sp-1]); a == nil || len(a.arr) < int(in.a) || hasHoles(a.arr[:in.a]) {
			s.elems |= elemOdd
		} else {
			s.elems |= elemArray
			for _, x := range a.arr[:in.a] {
				s.out |= kindOf(x)
			}
			for i := range min(2, in.a) {
				s.parts[i] |= kindOf(a.arr[i])
			}
		}
	case OpListNext:
		c := (*iterRecord)(fr.regs[in.a].p).own
		if e := c.next(); e != nil {
			s.parts[0] |= kindOf(e.key)
			s.parts[1] |= kindOf(e.value)
		}
	case OpIterNext:
		if it := (*iterRecord)(fr.regs[in.a].p); it.arr != nil && it.iter == nil && it.arr.flags&objFastArray != 0 {
			s.elems |= elemArray
		} else if it.list != nil {
			s.lists |= 1 << it.kind
			if it.iter != nil {
				s.elems |= elemIter
			} else {
				s.elems |= elemList
			}
		} else {
			s.elems |= elemOdd
		}
	case OpCall:
		base := sp - int(in.a) - 2
		s.watchCall(r, st[base+1])
		if nf := nativeOf(st[base+1]); nf != nil && (nf.intr == intrCall || nf.intr == intrApply) {
			if s.via == nil {
				s.via = &feedback{}
			}
			s.via.n++
			if s.via.watchCall(r, st[base]); nf.intr == intrApply && in.a > 1 {
				s.via.watchList(st[base+3], true)
			}
		}
	case OpNew:
		s.watchCall(r, st[sp-int(in.a)-1])
	case OpCallSpread:
		if in.c == spreadCall {
			s.watchCall(r, st[sp-int(in.a)-2])
		}
		s.watchList(st[sp-1], st[sp-1].IsObject() && r.isPlainArrayIteration(st[sp-1].obj()))
	}
}

// watchList notes the array v that a call has its last arguments from, if it
// is plain.
func (s *feedback) watchList(v Value, plain bool) {
	if !plain || !v.IsObject() || v.obj().class != classArray || v.obj().isExotic() {
		s.elems |= elemOdd
		return
	}
	a := v.obj().dense()
	if a == nil || hasHoles(a.arr) {
		s.elems |= elemOdd
		return
	}
	if s.elems |= elemArray; s.n == 1 {
		s.count = int32(min(len(a.arr), spreadRoom+1))
	} else if int(s.count) != len(a.arr) {
		s.elems |= elemOdd
	}
}

// nativeOf returns the native function that v is, or nil.
func nativeOf(v Value) *nativeFunc {
	if !v.IsObject() {
		return nil
	}
	return v.obj().native()
}

func shapeOf(v Value) *Shape {
	if v.IsObject() {
		return v.obj().shape
	}
	return nil
}

func (s *feedback) watchCall(r *Runtime, fn Value) {
	switch {
	case !fn.IsObject() || fn.obj().madeIn() != r.realm:
		s.other = true // (functions of other realms would keep these)
	case s.n == 1:
		if s.fnIs = weak.Make(fn.obj()); fn.obj().closure() != nil {
			c := fn.obj().closure()
			s.clo = &closure{code: c.code, inst: c.inst, realm: c.realm}
			if c.code.ofEngine() {
				s.clo.inst = newCodeInst(c.code) // (ownFeedback)
			}
		}
	case s.fnIs.Value() != fn.obj():
		s.fnIs = weak.Pointer[Object]{}
		if c := fn.obj().closure(); s.clo == nil || c == nil || c.code != s.clo.code || c.inst != s.clo.inst {
			s.other = true
		}
	}
}

// ownFeedback has the frame of a builtin in JavaScript that the call s has
// just pushed note what it learns for this call alone: all of a page's code
// calls the same builtin, with other functions and arrays each time.
func (r *Runtime) ownFeedback(s *feedback) {
	fr := r.frames[len(r.frames)-1]
	if s.other || s.clo == nil || fr.code != s.clo.code || !fr.code.ofEngine() || fr.pc != 0 {
		return
	}
	if fr.inst = s.clo.inst; fr.inst.caches == nil {
		fr.inst.caches = make([]propCache, max(1, fr.code.ncache))
	}
}

// madeIn returns the realm of the function o.
func (o *Object) madeIn() *realm {
	if c := o.closure(); c != nil {
		return c.realm
	}
	if nf := o.native(); nf != nil {
		return nf.realm
	}
	return nil
}

func (s *feedback) watchLength(of Value) {
	if !of.IsObject() {
		return
	}
	switch o := of.obj(); {
	case o.class == classArray && o.flags&objFastArray != 0:
		s.elems |= elemArray
	case o.class == classTypedArray:
		ta := o.internal().(*typedArray)
		s.elems |= elemTyped
		s.array = ta.kind
		if ta.plain == 0 {
			s.elems |= elemOdd
		}
	default:
		s.elems |= elemOdd
	}
}

func (s *feedback) watchElem(of, key Value, put bool) {
	if !key.IsNumber() {
		s.elems |= elemOdd
		return
	}
	k := key.num()
	i := int(k)
	if float64(i) != k || i < 0 {
		s.elems |= elemOdd
		return
	}
	switch {
	case of.IsString() && !put:
		s.elems |= elemString
		if i >= of.str().Len() {
			s.elems |= elemBeyond
		}
	case !of.IsObject():
		s.elems |= elemOdd
	default:
		switch o := of.obj(); {
		case o.class == classTypedArray:
			ta := o.internal().(*typedArray)
			if s.elems&elemTyped != 0 && s.array != ta.kind {
				s.elems |= elemOdd
			}
			s.elems, s.array = s.elems|elemTyped, ta.kind
			s.offset = s.offset || ta.offset != 0
			if i >= ta.plain {
				s.elems |= elemBeyond
			}
		case o.flags&objFastArray != 0 && !o.isExotic():
			s.elems |= elemArray
			elems := o.elements()
			switch in := i < len(elems) && !elems[i].isEmpty(); {
			case !put && !in:
				s.elems |= elemBeyond
			case !put:
			case in:
				s.elems |= elemHeld
			case i < len(elems):
				s.elems |= elemHole
			case i == len(elems):
				s.elems |= elemNew
			default:
				s.elems |= elemOdd
			}
		default:
			s.elems |= elemOdd
		}
	}
}

// watchedStep notes what in of fr has done.
func (r *Runtime) watchedStep(fr *frame, in *instr) {
	w := &r.optim.last
	if w.fr != fr {
		return
	}
	s := &fr.inst.opt.sites[w.pc]
	switch in.op {
	case OpGetGlobal, OpGetGlobalTypeof, OpResolveGlobal, OpPutGlobal:
		g := r.global
		s.lex, s.lexConst, s.seen = nil, false, nil
		if lex, _ := r.lookupGlobal(Atom(in.a)); lex != nil {
			// A mutable initialized global lexical binding is permanent.
			if in.op == OpPutGlobal && (lex.isConst || lex.v.isUninit() || in.b == 2) {
				return
			}
			s.lex = lex
			if lex.isConst && !lex.v.isUninit() {
				s.lexV, s.lexConst = lex.v, true
			}
		} else if c := &r.globalSites[Atom(in.a)%Atom(len(r.globalSites))]; c.key == Atom(in.a) && c.shape != nil {
			// A dictionary can have moved since the slot was cached. Only
			// record the current shape and an ordinary writable data slot.
			if c.shape != g.shape || uint(c.idx) >= uint(len(g.shape.entries)) {
				return
			}
			e := g.shape.entries[c.idx]
			if e.key != Atom(in.a) || e.flags&(propAccessor|propWritable) != propWritable {
				return
			}
			s.seen = []seenAccess{access{shape: c.shape, holder: g, idx: c.idx}.seen()}
		}
	case OpForInNext, OpIterNext, OpListNext, OpUnpack, OpUnpackable, OpIterResult:
		if fr.pc == int(in.b) {
			s.jumped++
		} else {
			s.stayed++
		}
	case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep, OpJmpNullish, OpFieldInit:
		if fr.pc == int(in.a) {
			s.jumped++
		} else {
			s.stayed++
		}
	case OpGetField, OpGetField2, OpPutField, OpDefineField, OpGetPrivate, OpGetPrivate2, OpPutPrivate, OpDefPrivate:
		if len(r.frames) == 0 || r.frames[len(r.frames)-1] != fr {
			return
		}
		c := &fr.inst.caches[in.b]
		at, ok := r.accessOf(in, c)
		if w.shape == nil || c.shape != w.shape || !ok {
			s.odd = true
			return
		}
		for i := range s.seen {
			if x := &s.seen[i]; x.shape == at.shape {
				if !x.is(&at) {
					*x = at.seen()
				}
				return
			}
		}
		if len(s.seen) == maxAccesses {
			s.odd = true
			return
		}
		s.seen = append(slices.Clip(s.seen), at.seen())
	}
}

// accessOf returns how in accessed the property that c is of, if it can be
// compiled so.
func (r *Runtime) accessOf(in *instr, c *propCache) (at access, ok bool) {
	if c.shape == nil {
		return at, false
	}
	if s := c.shape; s.dict {
		// Unlike an inline-cache hit, sampling has no receiver to check
		// the shape against. dictChanged clears both flags on the old
		// shape. Its holder may have lost or reused the getter's slot
		// without changing protoEpoch.
		if !s.ownCached && !s.missCached || in.op != OpGetField && in.op != OpGetField2 {
			return at, false
		}
	}
	at = access{shape: c.shape, holder: c.holder, proto: c.proto, next: c.next, idx: c.idx, epoch: c.epoch}
	if at.next != nil {
		at.idx = int32(len(at.shape.entries))
		if len(at.next.entries) != int(at.idx)+1 {
			return at, false
		}
		if in.op == OpDefPrivate {
			at.atom = Atom(c.idx)
		}
	} else if in.op == OpGetPrivate || in.op == OpGetPrivate2 || in.op == OpPutPrivate {
		at.atom = Atom(c.epoch)
	}
	if at.holder != nil && at.epoch != r.protoEpoch {
		return at, false
	}
	at.setGetter()
	at.own = at.holder != nil && at.shape.dict && at.holder.shape == at.shape
	return at, true
}

// fillIn adds to sites, which are a copy of those of ci, what the other
// compiler's code knows: it has been through more than was watched.
func (ci *codeInst) fillIn(r *Runtime, fc *funcCode, sites []feedback) {
	info := infoOf(fc)
	if info == nil {
		return
	}
	reached := make([]bool, len(sites)) // blocks, by their first instruction
	first := 0
	for pc := range sites {
		if info.leader[pc] {
			first = pc
		}
		in, s := &fc.code[pc], &sites[pc]
		known := s.n > 0 || s.notes&noteReached != 0 || ci.seen != nil && ci.seen[pc] != 0
		switch in.op {
		case OpGetField, OpGetField2, OpPutField, OpDefineField, OpGetPrivate, OpGetPrivate2, OpPutPrivate, OpDefPrivate:
			c := &ci.caches[in.b]
			if c.shape == nil {
				break
			}
			known = true
			at, ok := r.accessOf(in, c)
			if !ok || s.odd || len(s.accesses) == maxAccesses || slices.ContainsFunc(s.accesses, func(x access) bool { return x.shape == at.shape }) ||
				s.n > 0 && len(s.accesses) == 0 || at.shape == primitiveShape && (s.n > 0 || at.proto != r.stringProto) {
				break
			}
			if s.accesses = append(s.accesses, at); s.n == 0 {
				s.n, s.b = 1, sawObject
				if at.shape == primitiveShape {
					s.b = sawString
				}
			}
		case OpCall:
			if t, ok := ci.targets[pc]; ok && s.n == 0 && ci.seen[pc] == uint8(intrClosure) {
				s.n, s.clo = 1, &closure{code: t.fc, inst: t.inst, realm: r.realm}
			}
		}
		if len(s.accesses) > 0 && (in.op != OpGetGlobal && in.op != OpGetGlobalTypeof && in.op != OpResolveGlobal && in.op != OpPutGlobal) {
			// Refresh once. A successful refresh builds the prototype
			// chain the compiler uses.
			kept := s.accesses[:0]
			for _, at := range s.accesses {
				if at.refresh(r, in) {
					kept = append(kept, at)
				}
			}
			clear(s.accesses[len(kept):])
			s.accesses = kept
			s.odd = s.odd || len(s.accesses) == 0
		}
		reached[first] = reached[first] || known
	}
	// (one that alone leads to one that was reached was too)
	for again := true; again; {
		again = false
		for pc := len(sites) - 1; pc >= 0; pc-- {
			if p := info.before[pc]; info.leader[pc] && reached[pc] && p >= 0 && !reached[p] {
				reached[p], again = true, true
			}
		}
	}
	for pc := range sites {
		if info.leader[pc] {
			first = pc
		}
		if reached[first] {
			sites[pc].notes |= noteReached
		}
	}
}
