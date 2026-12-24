//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"math/bits"
	"slices"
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
	atom   Atom // of a private name
}

type getterKind uint8

const (
	noGetter getterKind = iota
	aGetter
	lengthGetter // of typed arrays
)

const maxAccesses = 4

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

	accesses []access
	odd      bool // there were others, that have no such place
	full     bool // there was no room for another property
	elems    elemSet
	array    taKind // of typed arrays
	offset   bool   // some of these begin in the middle of their buffer

	fn    *Object // the function that a call called, if always the same
	clo   *closure
	other bool // it called several
}

// An elemSet says what the elements that an instruction accessed were of.
type elemSet uint8

const (
	elemArray elemSet = 1 << iota
	elemTyped         // of one kind of typed arrays
	elemString
	elemBeyond // there was none, or it was added
	elemNew    // it was added at the end
	elemOdd    // something else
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
	s.full = s.full || o.IsObject() && len(o.obj().slots) == cap(o.obj().slots)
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
		if op := fr.code.code[fr.pc-1].op; op == OpCall || op == OpNew { // it has returned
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
		r.optim.last.shape = shapeOf(st[sp-1])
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
		}
	case OpGetElem, OpGetElem2:
		s.watchElem(st[sp-2], st[sp-1], false)
	case OpPutElem:
		s.a |= kindOf(st[sp-2])
		s.watchElem(st[sp-3], st[sp-2], true)
	case OpIterNext:
		if it := (*iterRecord)(fr.regs[in.a].p); it.arr != nil && it.iter == nil && it.arr.flags&objFastArray != 0 {
			s.elems |= elemArray
		} else {
			s.elems |= elemOdd
		}
	case OpCall:
		s.watchCall(r, st[sp-int(in.a)-1])
	case OpNew:
		s.watchCall(r, st[sp-int(in.a)-1])
	}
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
	case s.fn == nil && s.clo == nil:
		s.fn, s.clo = fn.obj(), fn.obj().closure()
	case s.fn != fn.obj():
		s.fn = nil
		if c := fn.obj().closure(); s.clo == nil || c == nil || c.code != s.clo.code || c.inst != s.clo.inst {
			s.other = true
		}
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
			if i >= len(o.arr) || o.arr[i].isEmpty() {
				s.elems |= elemBeyond
				if put && i == len(o.arr) {
					s.elems |= elemNew
				}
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
	case OpGetGlobal, OpGetGlobalTypeof:
		g := r.global
		s.lex, s.accesses = nil, nil
		if lex, _ := r.lookupGlobal(Atom(in.a)); lex != nil {
			s.lex = lex
			if lex.isConst && !lex.v.isUninit() {
				s.lexV, s.lexConst = lex.v, true
			}
		} else if c := &r.globalSites[Atom(in.a)%Atom(len(r.globalSites))]; c.key == Atom(in.a) && c.shape != nil {
			// (which has the shape be another one if that changes)
			s.accesses = []access{{shape: c.shape, holder: g, idx: c.idx}}
		}
	case OpForInNext, OpIterNext, OpIterResult:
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
		if w.shape == nil || c.shape != w.shape || w.shape.dict && in.op != OpGetField && in.op != OpGetField2 {
			s.odd = true
			return
		}
		at := access{shape: c.shape, holder: c.holder, proto: c.proto, next: c.next, idx: c.idx, epoch: c.epoch}
		if at.next != nil {
			at.idx = int32(len(at.shape.entries))
			if len(at.next.entries) != int(at.idx)+1 {
				s.odd = true
				return
			}
			if in.op == OpDefPrivate {
				at.atom = Atom(c.idx)
			}
		} else if in.op == OpGetPrivate || in.op == OpGetPrivate2 || in.op == OpPutPrivate {
			at.atom = Atom(c.epoch)
		}
		if h := at.holder; h != nil && h != absent && h.slots[at.idx].isAccessor() {
			at.getter = aGetter
			if g := h.slots[at.idx].accessor().get; g != nil && g.flags&objLengthGetter != 0 {
				at.getter = lengthGetter
			}
		}
		for i := range s.accesses {
			if s.accesses[i].shape == at.shape {
				s.accesses[i] = at
				return
			}
		}
		if len(s.accesses) == maxAccesses {
			s.odd = true
			return
		}
		s.accesses = append(slices.Clip(s.accesses), at)
	}
}
