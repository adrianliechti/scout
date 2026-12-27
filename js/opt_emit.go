//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// An optExit is a place where optimized code gives up.
type optExit struct {
	label   masm.Label
	ptrs    uint32 // the registers that have addresses that the collector has to know
	note    uint8
	hoisted bool
	slot    int32 // the variable of a loop that it is about, plus 1
	fc      *funcCode
	inst    *codeInst
	pc      int32
	// frames are first and the n-1 that follow in exitTables, the outermost
	// last.
	first, n int32
	// objs are the first and the number of the objects that it has to make.
	objs, nobjs int32
}

// exitTables have what optExits need to put frames where they are. (These are
// many, so that there is little of it, and no addresses.)
type exitTables struct {
	frames []optFrame
	vals   []optLoc
	objs   []optObject
	consts []Value
}

// An optFrame is a function that is running when code gives up.
type optFrame struct {
	pc, sp   int32
	this, fn optLoc
	first, n int32 // of vals: the variables and operands, those of no matter are none
	// args is where vals has the nargs arguments, or -1 if they are on the
	// stack of the frame before.
	args, nargs int32
	new         bool // it is one that a new called
}

// An optLoc is where a value is: its word and address if it is a pair, or
// else the first. (These are a locKind, and then which.)
type optLoc struct {
	n, p   uint32
	rep    rep
	fits32 bool
}

const optLocShift = 28

func locAt(how locKind, n int32) uint32 { return uint32(how)<<optLocShift | uint32(n) }

// exitOf returns the optExit for v with all as it is now.
func (a *allocator) exitOf(v *value) *optExit {
	x := &optExit{label: -1, note: v.note, hoisted: v.hoisted, slot: v.slot, fc: v.fr.fc, inst: v.fr.inst, pc: v.pc, first: int32(len(a.tables.frames)), objs: int32(len(a.tables.objs))}
	at := func(v *value) uint32 {
		switch l := a.locOf(v); l.how {
		case locReg:
			if v.rep == repPtr {
				x.ptrs |= 1 << l.r
			}
			return locAt(locReg, int32(l.r))
		case locSlot:
			return locAt(locSlot, l.n)
		}
		return locAt(locConst, a.constOf(v.plain()))
	}
	var objs []*value
	locate := func(v *value) optLoc {
		if o := v.made(); o != nil && o.unmade {
			i := slices.Index(objs, o)
			if i < 0 {
				i = len(objs)
				objs = append(objs, o)
			}
			return optLoc{rep: repUnmade, n: uint32(i)}
		}
		if v.rep == repPair {
			return optLoc{rep: repPair, n: at(v.args[0]), p: at(v.args[1])}
		}
		return optLoc{rep: v.rep, fits32: v.fits32(), n: at(v)}
	}
	t := &a.tables
	for s := v.state; s != nil; s = s.up {
		f := optFrame{pc: s.pc, sp: int32(len(s.vals) - int(s.fr.fc.nlocals)), first: int32(len(t.vals)), n: int32(len(s.vals)), args: -1}
		for i, v := range s.vals {
			var l optLoc
			switch {
			case v == nil:
			case s.home == nil || !s.home[i]:
				l = locate(v)
			case s.fr.up != nil:
				l = optLoc{rep: repPair, n: locAt(locHome, int32(s.fr.at+i)), p: locAt(locHome, int32(s.fr.at+i))}
			}
			t.vals = append(t.vals, l)
		}
		if s.fr.up != nil {
			f.this, f.fn, f.new = locate(s.fr.this), locate(s.fr.fn), s.fr.object != nil
			if s.fr.own {
				f.args, f.nargs = int32(len(t.vals)), int32(len(s.fr.args))
				for _, v := range s.fr.args {
					t.vals = append(t.vals, locate(v))
				}
			}
		}
		t.frames = append(t.frames, f)
		x.n++
	}
	for i := 0; i < len(objs); i++ { // (there may be others in it)
		in := v.state.fresh[objs[i]]
		o := optObject{object: objs[i].object, shape: in.shape, first: int32(len(t.vals)), n: int32(len(in.vals))}
		for _, v := range in.vals {
			t.vals = append(t.vals, locate(v))
		}
		t.objs = append(t.objs, o)
	}
	x.nobjs = int32(len(objs))
	return x
}

// constOf returns which of the consts the constant v is.
func (a *allocator) constOf(v *value) int32 {
	if v.regs.slot == 0 {
		c := v.con
		switch v.op {
		case oConst:
		case oFloat:
			c = Value{n: math.Float64bits(v.f)}
		case oPtr:
			at := uintptr(v.imm)
			c = Value{p: *(*unsafe.Pointer)(unsafe.Pointer(&at))} // (keep has it)
		default:
			c = Value{n: uint64(v.imm)}
		}
		a.tables.consts = append(a.tables.consts, c)
		v.regs.slot = int32(len(a.tables.consts))
	}
	return v.regs.slot - 1
}

// An optRecord is in the machine code for where it leaves (jitStubs.giveUp),
// which has all its fields: those that nothing here reads give the others
// their place.
type optRecord struct {
	ptrs   uint32 // as in optExit
	reason int32
	id     int32 // the exit, pc of a loop that is polled, or register with an array
	next   int32 // where the code goes on after exitPoll or exitRoom, relative to this field
}

// optEmitter emits the code of a graph with registers.
type optEmitter struct {
	a      *masm.Asm
	al     *allocator
	job    *optJob
	base   int32 // where the slots are
	later  []func()
	ret    masm.Label
	exits  []optExit
	tables exitTables
	b      *block
	next   *block
	total  int32 // the Values that the frame needs
	marks  []perfMark
	entry  masm.Label

	// for fragments
	leaders []bool
	seen    map[*codeInst][]uint8
	out     masm.Label // leaves with the jitExit in T0
	left    bool       // that is there

	places  []optPlace
	objects []*madeObject // of the oNews
	placeAt map[placeKey]int32
}

type placeKey struct {
	fr *inlineFrame
	pc int32
}

// place returns which optPlace the instruction at pc of fr is, or 0 if fr is
// the function that the code is for.
func (e *optEmitter) place(fr *inlineFrame, pc int32) int32 {
	if fr.up == nil {
		return 0
	}
	k := placeKey{fr, pc}
	if e.placeAt[k] == 0 {
		up := e.place(fr.up, fr.call.pc)
		e.places = append(e.places, optPlace{code: fr.fc, inst: fr.inst, at: int32(fr.at), pc: pc, up: up, framePC: fr.call.pc, new: fr.object != nil})
		if e.placeAt == nil {
			e.placeAt = map[placeKey]int32{}
		}
		e.placeAt[k] = int32(len(e.places))
	}
	return e.placeAt[k]
}

// framePC returns where the function that the code is for is at the
// instruction at pc of fr.
func framePC(fr *inlineFrame, pc int32) int32 {
	for ; fr.up != nil; fr = fr.up {
		pc = fr.call.pc
	}
	return pc
}

func (e *optEmitter) outOfLine(f func()) { e.later = append(e.later, f) }

// emit emits all code. The numbers of the job's code and instance are what
// frames and closures have to say that it is for them.
func (e *optEmitter) emit(number uint32, homes int) {
	a := e.a
	e.base = int32(int(e.job.fc.frameSize) + homes)
	e.total = e.base + max(e.al.slots[0], e.al.slots[1])
	e.ret, e.entry = a.NewLabel(), a.NewLabel()
	a.Bind(e.entry)
	grow := a.NewLabel()
	if e.job.pc == 0 {
		other := a.NewLabel()
		a.Ld64(jT0, jFrame, offFrameInst)
		a.MovImm(jT1, e.job.id)
		a.Br64Mem(masm.NE, jT1, jT0, offInstID, other)
		e.outOfLine(func() {
			a.Bind(other)
			a.Ld64(jT0, jFrame, offFrameCode)
			a.JmpMem(jT0, offCodeBase)
		})
	}
	a.BrMem64Imm(masm.LT, jFrame, offFrameBuf+2*ptrSize, e.total, grow)
	e.outOfLine(func() {
		a.Bind(grow)
		a.LeaLabel(jT0, e.entry)
		a.St64(jState, offJitExit, jT0)
		a.St32Imm(jState, offJitLoop, e.total)
		a.St32Imm(jState, offJitReason, exitGrow)
		a.Leave(offJitLR)
	})
	a.St64Imm(jFrame, offFrameBuf+ptrSize, e.total)
	a.St32Imm(jFrame, offFrameOpt, int32(number))
	for i, b := range e.al.order {
		b.regs.label = a.NewLabel()
		_ = i
	}
	for i, b := range e.al.order {
		e.b, e.next = b, nil
		if i+1 < len(e.al.order) {
			e.next = e.al.order[i+1]
		}
		a.Bind(b.regs.label)
		for _, s := range b.regs.spills {
			e.toSlot(s.v, s.r)
		}
		for k := range b.regs.code {
			e.step(&b.regs.code[k])
		}
	}
	e.emitLater()
	e.genReturn()
	e.emitLater()
}

func (e *optEmitter) emitLater() {
	for len(e.later) > 0 {
		l := e.later
		e.later = nil
		for _, f := range l {
			f()
		}
	}
}

func (e *optEmitter) step(m *mop) {
	switch m.kind {
	case mopLoad:
		e.load(m.out, m.v)
	case mopMove:
		e.moves(m.move)
	default:
		if jitPerf == "ops" {
			e.mark(m.v)
		}
		e.run(m)
		if m.v.regs.spill > 0 && m.out != noRegID {
			e.toSlot(m.v, m.out)
		}
	}
}

// mark is jitCompiler.mark.
func (e *optEmitter) mark(v *value) {
	at := e.a.Pos()
	if n := len(e.marks); n > 0 && e.marks[n-1].at == at {
		e.marks = e.marks[:n-1]
	}
	e.marks = append(e.marks, perfMark{at, fmt.Sprintf("opt:%s:%d:%v:%s", perfName(v.fr.fc), v.pc, v.fr.fc.code[v.pc].op, oopNames[v.op])})
}

func (e *optEmitter) slotOff(v rep, n int32) int32 {
	off := (e.base+n)*valSize + offN
	if v == repPtr {
		off = (e.base+n)*valSize + offP
	}
	return off
}

func (e *optEmitter) load(r regID, v *value) {
	a := e.a
	switch {
	case v.op == oFloat:
		a.MovFImm(r.fp(), v.f)
	case v.op.isConst():
		a.MovImm(r.gp(), uint64(v.imm))
	case v.rep == repFloat:
		a.LdF(r.fp(), jBase, e.slotOff(v.rep, v.regs.slot-1))
	default:
		a.Ld64(r.gp(), jBase, e.slotOff(v.rep, v.regs.slot-1))
	}
}

func (e *optEmitter) toSlot(v *value, r regID) {
	off := e.slotOff(v.rep, v.regs.slot-1)
	switch v.rep {
	case repFloat:
		e.a.StF(jBase, off, r.fp())
	case repPtr:
		e.storePtr(jBase, off, r.gp())
	default:
		e.a.St64(jBase, off, r.gp())
	}
}

// shade emits, out of line, the write barrier for p about to be stored at
// base+off, or for nil if there is no p. T0 may be base; all registers keep
// what they have, except for T1.
func (e *optEmitter) shade(base masm.R, off int32, p func()) {
	a := e.a
	slow, do := a.NewLabel(), a.NewLabel()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
	a.Bind(do)
	e.outOfLine(func() {
		a.Bind(slow)
		p()
		a.AddImm(jT0, base, off)
		a.CallAbs(jitStubs.shadeKeep)
		if base == jT0 {
			a.AddImm(jT0, jT0, -off)
		}
		a.Jmp(do)
	})
}

func (e *optEmitter) storePtr(base masm.R, off int32, r masm.R) {
	e.shade(base, off, func() { e.a.Mov(jT1, r) })
	e.a.St64(base, off, r)
}

// moves does what ms say, all at once.
func (e *optEmitter) moves(ms []move) {
	a := e.a
	const scratch = 0xfe // (F0 or F1)
	left := append([]move(nil), ms...)
	same := func(x, y loc, rx, ry rep) bool {
		if x.how != y.how {
			return false
		}
		switch x.how {
		case locReg:
			return x.r == y.r
		case locSlot:
			return x.n == y.n && (rx == repPtr) == (ry == repPtr)
		}
		return false
	}
	one := func(m move) {
		f := m.rep == repFloat
		switch {
		case m.to.how == locReg && m.from.how == locConst:
			e.load(m.to.r, m.from.v)
		case m.to.how == locReg && m.from.how == locSlot:
			if f {
				a.LdF(m.to.r.fp(), jBase, e.slotOff(m.rep, m.from.n))
			} else {
				a.Ld64(m.to.r.gp(), jBase, e.slotOff(m.rep, m.from.n))
			}
		case m.to.how == locReg && m.from.r == scratch:
			if f {
				a.MovF(m.to.r.fp(), jF0)
			} else {
				a.MovRF(m.to.r.gp(), jF1)
			}
		case m.to.how == locReg:
			if f {
				a.MovF(m.to.r.fp(), m.from.r.fp())
			} else {
				a.Mov(m.to.r.gp(), m.from.r.gp())
			}
		default:
			off := e.slotOff(m.rep, m.to.n)
			switch {
			case m.from.how == locConst && m.from.v.op == oFloat:
				a.MovImm(jT0, math.Float64bits(m.from.v.f))
			case m.from.how == locConst:
				a.MovImm(jT0, uint64(m.from.v.imm))
			case m.from.how == locSlot:
				a.Ld64(jT0, jBase, e.slotOff(m.rep, m.from.n))
			case m.from.r == scratch && f:
				a.StF(jBase, off, jF0)
				return
			case m.from.r == scratch:
				a.MovRF(jT0, jF1)
			case f:
				a.StF(jBase, off, m.from.r.fp())
				return
			default:
				a.Mov(jT0, m.from.r.gp())
			}
			if m.rep == repPtr {
				slow, do := a.NewLabel(), a.NewLabel()
				a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
				a.Bind(do)
				e.outOfLine(func() {
					a.Bind(slow)
					a.Mov(jT1, jT0)
					a.AddImm(jT0, jBase, off)
					a.CallAbs(jitStubs.shadeKeep)
					a.Mov(jT0, jT1)
					a.Jmp(do)
				})
			}
			a.St64(jBase, off, jT0)
		}
	}
	for len(left) > 0 {
		done := false
		for i, m := range left {
			free := true
			for k, x := range left {
				if k != i && same(x.from, m.to, x.rep, m.rep) {
					free = false
					break
				}
			}
			if free {
				one(m)
				left = append(left[:i], left[i+1:]...)
				done = true
				break
			}
		}
		if done {
			continue
		}
		// All that is left is in cycles.
		m := left[0]
		f := m.rep == repFloat
		switch {
		case m.from.how == locSlot && f:
			a.LdF(jF0, jBase, e.slotOff(m.rep, m.from.n))
		case m.from.how == locSlot:
			a.LdF(jF1, jBase, e.slotOff(m.rep, m.from.n))
		case f:
			a.MovF(jF0, m.from.r.fp())
		default:
			a.MovFR(jF1, m.from.r.gp())
		}
		for i := range left {
			if i != 0 && same(left[i].from, m.from, left[i].rep, m.rep) {
				left[i].from = loc{how: locReg, r: scratch}
			}
		}
		left[0].from = loc{how: locReg, r: scratch}
	}
}

// exit returns where to jump to for giving up at m.
func (e *optEmitter) exit(m *mop) masm.Label {
	x := m.exit
	if x.label < 0 {
		a := e.a
		x.label = a.NewLabel()
		id := int32(len(e.exits))
		e.exits = append(e.exits, *x)
		k := &e.exits[id]
		k.first = int32(len(e.tables.frames))
		for _, f := range e.al.tables.frames[x.first : x.first+x.n] {
			vals := e.al.tables.vals[f.first : f.first+f.n]
			f.first = int32(len(e.tables.vals))
			e.tables.vals = append(e.tables.vals, vals...)
			e.tables.frames = append(e.tables.frames, f)
		}
		k.objs = int32(len(e.tables.objs))
		for _, o := range e.al.tables.objs[x.objs : x.objs+x.nobjs] {
			vals := e.al.tables.vals[o.first : o.first+o.n]
			o.first = int32(len(e.tables.vals))
			e.tables.vals = append(e.tables.vals, vals...)
			e.tables.objs = append(e.tables.objs, o)
		}
		e.outOfLine(func() {
			a.Bind(x.label)
			e.leave(x.ptrs, exitGaveUp, id, -1)
		})
	}
	return x.label
}

// leave emits the end of a stint with an optRecord.
func (e *optEmitter) leave(ptrs uint32, reason, id int32, next masm.Label) {
	a := e.a
	at := a.NewLabel()
	a.LeaLabel(jT0, at)
	a.JmpAbs(jitStubs.giveUp)
	a.Bind(at)
	a.Word(ptrs)
	a.Word(uint32(reason))
	a.Word(uint32(id))
	if next >= 0 {
		a.WordTo(next)
	} else {
		a.Word(0)
	}
}

// ---------------------------------------------------------------------------
// instructions

// whole returns a register that has all of the integer x, which is in r.
func (e *optEmitter) whole(x *value, r regID, scratch masm.R) masm.R {
	if x.whole() {
		return r.gp()
	}
	e.a.Ext32(scratch, r.gp())
	return scratch
}

// address returns the base and offset of what v accesses.
func (e *optEmitter) address(m *mop, v *value) (masm.R, int32) {
	off := int32(v.imm)
	base := m.args[0].gp()
	if v.op.isStore() && v.cc == 1 || v.op.isLoad() && len(v.args) == 1 {
		return base, off
	}
	i := v.args[1]
	if m.args[1] == noRegID {
		return base, int32(i.plain().imm<<v.scale + v.imm)
	}
	r := e.whole(i, m.args[1], jT0)
	if v.scale == 4 {
		e.a.AddMul16(jT0, base, r)
	} else {
		e.a.AddShl(jT0, base, r, v.scale)
	}
	return jT0, off
}

// bitsOf returns the word that the number or boolean x is in a Value, if it
// is constant.
func bitsOf(x *value) (uint64, bool) {
	switch x.op {
	case oInt:
		return Number(float64(x.imm)).n, true
	case oFloat:
		return Number(x.f).n, true
	case oBool:
		return Bool(x.imm != 0).n, true
	case oWord:
		return uint64(x.imm), true
	case oConst:
		return x.con.n, true
	}
	return 0, false
}

// word returns a register that has the word of the Value x, which is in r.
func (e *optEmitter) word(x *value, r regID, d masm.R) masm.R {
	a := e.a
	if n, ok := bitsOf(x.plain()); ok {
		a.MovImm(d, n)
		return d
	}
	switch x.rep {
	case repInt:
		e.toFloat(jF0, x, r)
		a.MovRF(d, jF0)
		a.AddImm(d, d, numberBias)
	case repFloat:
		a.MovRF(d, r.fp())
		a.AddImm(d, d, numberBias)
	case repBool:
		a.Shift32Imm(masm.Shl, d, r.gp(), uint8(bits.TrailingZeros64(kindTrue-uint64(KindBool))))
		a.AddImm(d, d, int32(KindBool))
	default:
		return r.gp()
	}
	return d
}

func (e *optEmitter) toFloat(d masm.F, x *value, r regID) {
	if x.fits32() {
		e.a.CvtF32(d, r.gp())
	} else {
		e.a.CvtF(d, r.gp())
	}
}

// store stores the Value that xs are the parts of, in rs, at base+off. If
// clean there is none with an address yet.
func (e *optEmitter) store(base masm.R, off int32, xs []*value, rs []regID, clean bool) {
	a := e.a
	x := xs[0]
	if len(xs) == 2 {
		p := xs[1].plain()
		switch {
		case p.op == oPtr && p.imm == 0:
			if !clean {
				e.shade(base, off+offP, func() { a.MovImm(jT1, 0) })
				a.St64Imm(base, off+offP, 0)
			}
		case p.op == oPtr && rs[1] == noRegID:
			e.shade(base, off+offP, func() { a.MovImm(jT1, uint64(p.imm)) })
			a.MovImm(jT1, uint64(p.imm))
			a.St64(base, off+offP, jT1)
		default:
			e.storePtr(base, off+offP, rs[1].gp())
		}
	} else if !clean {
		e.shade(base, off+offP, func() { a.MovImm(jT1, 0) })
		a.St64Imm(base, off+offP, 0)
	}
	n, isConst := bitsOf(x.plain())
	switch {
	case isConst && small(int64(n)):
		a.St64Imm(base, off+offN, int32(n))
	case isConst:
		a.MovImm(jT1, n)
		a.St64(base, off+offN, jT1)
	case x.rep == repFloat:
		a.StNum(base, off+offN, rs[0].fp())
	case x.rep == repInt:
		e.toFloat(jF0, x, rs[0])
		a.StNum(base, off+offN, jF0)
	default:
		a.St64(base, off+offN, e.word(x, rs[0], jT1))
	}
}

func (e *optEmitter) run(m *mop) {
	a, v := e.a, m.v
	arg := func(i int) masm.R { return m.args[i].gp() }
	argF := func(i int) masm.F { return m.args[i].fp() }
	var out masm.R
	var outF masm.F
	if m.out != noRegID {
		if v.rep == repFloat {
			outF = m.out.fp()
		} else {
			out = m.out.gp()
		}
	}
	// constant returns argument i if that is a constant in the code.
	constant := func(i int) (int32, bool) {
		if m.args[i] == noRegID && v.args[i].plain().op == oInt {
			return int32(v.args[i].plain().imm), true
		}
		return 0, false
	}
	if optLose > 0 && m.exit != nil && (v.op < oRoom || v.op > oPoll) {
		a.DecMem32(jState, offJitLose, e.exit(m))
	}
	switch op := v.op; op {
	case oLoadPtr, oLoadWord, oLoadInt:
		b, off := e.address(m, v)
		a.Ld64(out, b, off)
	case oLoad8:
		b, off := e.address(m, v)
		a.Ld8(out, b, off)
	case oLoad8S:
		b, off := e.address(m, v)
		a.Ld8S(out, b, off)
	case oLoad16:
		b, off := e.address(m, v)
		a.Ld16(out, b, off)
	case oLoad16S:
		b, off := e.address(m, v)
		a.Ld16S(out, b, off)
	case oLoad32:
		b, off := e.address(m, v)
		a.Ld32(out, b, off)
	case oLoad32S:
		b, off := e.address(m, v)
		a.Ld32S(out, b, off)
	case oLoadF32:
		b, off := e.address(m, v)
		a.LdF32(outF, b, off)
	case oLoadF64:
		b, off := e.address(m, v)
		a.LdF(outF, b, off)
	case oLoadNum:
		b, off := e.address(m, v)
		a.BrMem64Imm(masm.LO, b, off+offN, numberBias, e.exit(m))
		a.LdNum(outF, b, off+offN)
	case oLoadObj:
		b, off := e.address(m, v)
		a.BrMem64Imm(masm.NE, b, off+offN, int32(v.cc), e.exit(m))
		a.Ld64(out, b, off+offP)

	case oStore:
		b, off := e.address(m, v)
		e.store(b, off, v.args[v.cc:], m.args[v.cc:], v.aux != 0)
	case oHome:
		e.store(jBase, int32(v.imm)*valSize, v.args, m.args, v.aux != 0)
	case oStore8, oStore16, oStore32:
		b, off := e.address(m, v)
		r := jT1
		if n, ok := constant(int(v.cc)); ok {
			a.MovImm(jT1, uint64(uint32(n)))
		} else {
			r = arg(int(v.cc))
		}
		switch op {
		case oStore8:
			a.St8(b, off, r)
		case oStore16:
			a.St16(b, off, r)
		default:
			a.St32(b, off, r)
		}
	case oStoreInt:
		b, off := e.address(m, v)
		if n, ok := constant(int(v.cc)); ok {
			a.St64Imm(b, off, int32(n))
		} else {
			a.St64(b, off, e.whole(v.args[v.cc], m.args[v.cc], jT1))
		}
	case oStorePtr:
		b, off := e.address(m, v)
		if m.args[v.cc] >= numIDs { // (nil)
			e.shade(b, off, func() { a.MovImm(jT1, 0) })
			a.St64Imm(b, off, 0)
			break
		}
		e.storePtr(b, off, arg(int(v.cc)))
	case oAddSlot:
		next := func() { a.MovImm(jT1, uint64(v.imm)) }
		e.shade(arg(0), offObjShape, next)
		next()
		a.St64(arg(0), offObjShape, jT1)
		a.St64Imm(arg(0), offObjSlots+ptrSize, int32(v.aux)+1)
		a.Ld64(jT0, arg(0), offObjSlots)
		e.store(jT0, int32(v.aux)*valSize, v.args[1:], m.args[1:], false)
	case oEndTry:
		a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
		a.AddImm(jT0, jT0, -1)
		a.St64(jFrame, offFrameTries+ptrSize, jT0)
	case oStoreF32:
		b, off := e.address(m, v)
		a.StF32(b, off, argF(int(v.cc)))
	case oStoreF64:
		b, off := e.address(m, v)
		a.StF(b, off, argF(int(v.cc)))

	case oGuardKind:
		a.Br64Imm(masm.NE, arg(1), int32(v.imm), e.exit(m))
	case oGuardNum:
		a.Br64Imm(masm.LO, arg(0), numberBias, e.exit(m))
	case oGuardNot:
		a.Br64Imm(masm.EQ, arg(0), int32(v.imm), e.exit(m))
	case oGuardShape:
		if v.state == nil { // (known)
			break
		}
		a.MovImm(jT0, uint64(v.imm))
		a.Br64Mem(masm.NE, jT0, arg(0), offObjShape, e.exit(m))
	case oGuardPtr:
		a.MovImm(jT0, uint64(v.imm))
		a.Br64(masm.NE, arg(0), jT0, e.exit(m))
	case oGuardMem:
		if v.state == nil { // (known)
			break
		}
		off := int32(v.imm)
		switch {
		case v.cc == 8:
			a.BrMem8Imm(masm.NE, arg(0), off, int32(v.aux), e.exit(m))
		case v.cc == 32:
			a.BrMem32Imm(masm.NE, arg(0), off, int32(v.aux), e.exit(m))
		case small(v.aux):
			a.BrMem64Imm(masm.NE, arg(0), off, int32(v.aux), e.exit(m))
		default:
			a.MovImm(jT0, uint64(v.aux))
			a.Br64Mem(masm.NE, jT0, arg(0), off, e.exit(m))
		}
	case oGuardMask:
		if v.state == nil { // (known)
			break
		}
		a.Ld16(jT0, arg(0), int32(v.imm))
		a.And32Imm(jT0, jT0, int32(v.aux>>32))
		a.Br32Imm(masm.NE, jT0, int32(uint32(v.aux)), e.exit(m))
	case oGuardRoom:
		a.BrMem64Imm(masm.LE, arg(0), int32(v.imm), int32(v.aux), e.exit(m))
	case oGuardIndex:
		x := v.args[0]
		n, isConst := constant(1)
		i, ok := constant(0)
		switch {
		case ok:
			a.Br32Imm(masm.LS, arg(1), i, e.exit(m))
			if i < 0 {
				a.Jmp(e.exit(m))
			}
		case x.fits32() && isConst:
			a.Br32Imm(masm.HS, arg(0), n, e.exit(m))
		case x.fits32():
			a.Br32(masm.HS, arg(0), arg(1), e.exit(m))
		case isConst:
			a.Br64Imm(masm.HS, arg(0), n, e.exit(m))
		default:
			a.Br64(masm.HS, arg(0), arg(1), e.exit(m))
		}
	case oGuardRange:
		e.guardRange(m)
	case oGuardBool:
		ok := a.NewLabel()
		w := arg(0)
		a.Br64Imm(masm.EQ, w, int32(kindTrue), ok)
		a.Br64Imm(masm.NE, w, int32(KindBool), e.exit(m))
		a.Bind(ok)
		a.Shift32Imm(masm.Shr, out, w, uint8(bits.TrailingZeros64(kindTrue-uint64(KindBool))))
	case oGiveUp:
		a.Jmp(e.exit(m))

	case oUnbox:
		a.AddImm(jT0, arg(0), -numberBias)
		a.MovFR(outF, jT0)
	case oNumber:
		// (0 is undefined, 1 null, 2 false, and kindTrue true)
		w := arg(0)
		other, unbox, ok := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Br64Imm(masm.LO, w, numberBias, other)
		a.Bind(unbox)
		a.AddImm(jT0, w, -numberBias)
		a.MovFR(outF, jT0)
		a.Bind(ok)
		e.outOfLine(func() {
			is := func(cc masm.Cond, n int32, f float64) {
				no := a.NewLabel()
				a.Br64Imm(cc, w, n, no)
				a.MovFImm(outF, f)
				a.Jmp(ok)
				a.Bind(no)
			}
			a.Bind(other)
			is(masm.NE, 0, math.NaN())
			is(masm.HI, 2, 0)
			is(masm.NE, int32(kindTrue), 1)
			a.Jmp(e.exit(m))
		})
	case oBox:
		e.word(v.args[0], m.args[0], out)
	case oIntFloat:
		e.toFloat(outF, v.args[0], m.args[0])
	case oToInt:
		f := argF(0)
		a.Trunc32(out, f)
		a.CvtF32(jF0, out)
		a.BrF(masm.FNE, jF0, f, e.exit(m))
		if v.cc != 0 {
			zero, ok := a.NewLabel(), a.NewLabel()
			a.Br32Imm(masm.EQ, out, 0, zero)
			a.Bind(ok)
			e.outOfLine(func() {
				a.Bind(zero)
				a.MovRF(jT0, f)
				a.Br64Imm(masm.NE, jT0, 0, e.exit(m))
				a.Jmp(ok)
			})
		}
	case oTrunc:
		e.trunc(m, out, argF(0))
	case oLow:
		if v.exact {
			a.Ext32(out, arg(0))
		} else {
			a.Mov(out, arg(0))
		}
	case oBoolInt:
		a.Mov(out, arg(0))

	case oAdd, oSub, oMul:
		e.arith(m, out)
	case oMod:
		e.mod(m, out)
	case oNeg:
		x := e.whole(v.args[0], m.args[0], jT0)
		if v.cc != 0 {
			a.Br64Imm(masm.EQ, x, 0, e.exit(m))
		}
		a.MovImm(jT1, 0)
		a.Sub(out, jT1, x)
	case oAnd, oOr, oXor:
		if n, ok := constant(1); ok {
			switch op {
			case oAnd:
				a.And32Imm(out, arg(0), n)
			case oOr:
				a.Or32Imm(out, arg(0), n)
			default:
				a.Xor32Imm(out, arg(0), n)
			}
			return
		}
		switch op {
		case oAnd:
			a.And32(out, arg(0), arg(1))
		case oOr:
			a.Or32(out, arg(0), arg(1))
		default:
			a.Xor32(out, arg(0), arg(1))
		}
	case oShl, oSar, oShr:
		how := map[oop]masm.Shift{oShl: masm.Shl, oSar: masm.Sar, oShr: masm.Shr}[op]
		if n, ok := constant(1); ok {
			a.Shift32Imm(how, out, arg(0), uint8(n&31))
			return
		}
		a.Mov32(jT1, arg(1))
		a.Shift32(how, out, arg(0), jT1)

	case oAddF:
		a.AddF(outF, argF(0), argF(1))
	case oSubF:
		a.SubF(outF, argF(0), argF(1))
	case oMulF:
		a.MulF(outF, argF(0), argF(1))
	case oDivF:
		a.DivF(outF, argF(0), argF(1))
	case oNegF:
		a.NegF(outF, argF(0))
	case oAbsF:
		a.AbsF(outF, argF(0))
	case oSqrtF:
		a.SqrtF(outF, argF(0))
	case oRoundF:
		a.RoundF(outF, argF(0), masm.Rounding(v.cc))
	case oMinF, oMaxF:
		e.minMax(outF, argF(0), argF(1), op == oMaxF)
	case oAbs:
		done := a.NewLabel()
		x := e.whole(v.args[0], m.args[0], jT0)
		a.Mov(out, x)
		a.Br64Imm(masm.GE, x, 0, done)
		a.MovImm(jT1, 0)
		a.Sub(out, jT1, x)
		a.Bind(done)
	case oMin, oMax:
		done := a.NewLabel()
		x, y := e.whole(v.args[0], m.args[0], jT0), e.whole(v.args[1], m.args[1], jT1)
		cc := masm.LE
		if op == oMax {
			cc = masm.GE
		}
		a.Mov(out, x)
		a.Br64(cc, x, y, done)
		a.Mov(out, y)
		a.Bind(done)

	case oLess, oLessF, oSame, oTruthy:
		yes := a.NewLabel()
		a.MovImm(out, 1)
		e.cond(v, m.args, false, yes)
		a.MovImm(out, 0)
		a.Bind(yes)
	case oNot:
		a.Xor32Imm(out, arg(0), 1)
	case oNoNaN:
		nan, done := a.NewLabel(), a.NewLabel()
		a.MovF(outF, argF(0))
		a.BrF(masm.FNE, outF, outF, nan)
		a.Bind(done)
		e.outOfLine(func() {
			a.Bind(nan)
			a.MovFImm(outF, math.NaN())
			a.Jmp(done)
		})
	case oSameString:
		e.sameString(m, out)
	case oStringItem:
		e.stringItem(m, out)

	case oRoom:
		out, back := a.NewLabel(), a.NewLabel()
		a.Ld64(jT0, arg(0), offObjArr+ptrSize)
		a.Br64Mem(masm.GE, jT0, arg(0), offObjArr+2*ptrSize, out)
		a.Bind(back)
		e.help(m, 1<<m.args[0], exitRoom, int32(m.args[0]), out, back)
	case oScratch:
		off := offJitScratch + 8*int32(v.imm)
		if v.args[0].rep == repFloat {
			a.StNum(jState, off, argF(0))
		} else {
			a.St64(jState, off, arg(0))
		}
	case oList:
		e.list(m, out)
	case oNew:
		e.newObject(m, out)
	case oJoin:
		e.join(m, out)
	case oFind, oDelete, oPut:
		stub := jitStubs.mapFind
		if op == oDelete {
			stub = jitStubs.mapDelete
		} else if op == oPut {
			if stub = jitStubs.mapSet; v.cc != 0 {
				stub = jitStubs.setAdd
			}
		}
		slow, back := a.NewLabel(), a.NewLabel()
		// the stub changes T2 and T3
		a.MovFR(jF0, jT2)
		a.MovFR(jF1, jT3)
		a.Mov(jT0, arg(0))
		a.AddImm(jT1, jState, offJitScratch)
		if op == oPut {
			a.AddImm(jT2, jState, offJitScratch+valSize)
		}
		a.CallAbs(stub)
		a.MovRF(jT2, jF0)
		a.MovRF(jT3, jF1)
		a.Br64Imm(masm.EQ, jT0, 1, slow)
		if op == oFind {
			a.Mov(out, jT0)
		} else if op == oDelete {
			a.Shift32Imm(masm.Shr, out, jT0, 1)
		}
		a.Bind(back)
		e.collection(m, slow, back)
	case oTry:
		out, back := a.NewLabel(), a.NewLabel()
		a.Bind(back)
		a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
		a.Br64Mem(masm.GE, jT0, jFrame, offFrameTries+2*ptrSize, out)
		a.Ld64(jT1, jFrame, offFrameTries)
		a.AddMul8(jT1, jT1, jT0)
		a.AddMul8(jT1, jT1, jT0)
		a.St64Imm(jT1, offTryPC, int32(v.imm))
		a.St64Imm(jT1, offTrySP, int32(v.aux))
		a.AddImm(jT0, jT0, 1)
		a.St64(jFrame, offFrameTries+ptrSize, jT0)
		e.help(m, 0, exitTries, 0, out, back)
	case oGuardBare, oGuardPlain:
		stub := jitStubs.bare
		if op == oGuardPlain {
			if stub = jitStubs.plain; v.args[0].op == oState {
				stub = jitStubs.plainAll
			}
		}
		// the stub changes T2 and T3
		a.MovFR(jF0, jT2)
		a.MovFR(jF1, jT3)
		a.Mov(jT0, arg(0))
		a.CallAbs(stub)
		a.MovRF(jT2, jF0)
		a.MovRF(jT3, jF1)
		a.Br64Imm(masm.EQ, jT0, 0, e.exit(m))
	case oPoll:
		e.poll(m)
	case oCall:
		e.call(m)
	case oStep:
		e.fragment(m)
	case oResult:
		if v.imm != 0 || v.rep == repBool {
			a.Mov(out, jT0)
		} else {
			a.Mov(out, jT1)
		}

	case oJump:
		if s := e.b.succs[0]; s != e.next {
			a.Jmp(s.regs.label)
		}
	case oBranch:
		yes, no := e.b.succs[0], e.b.succs[1]
		neg := yes == e.next
		if neg {
			yes, no = no, yes
		}
		if c := v.args[0]; c.regs.folded {
			e.cond(c, m.args, neg, yes.regs.label)
		} else {
			cc := masm.NE
			if neg {
				cc = masm.EQ
			}
			a.Br32Imm(cc, arg(0), 0, yes.regs.label)
		}
		if no != e.next {
			a.Jmp(no.regs.label)
		}
	case oReturn:
		if len(v.args) == 2 {
			p := v.args[1].plain()
			w := e.word(v.args[0], m.args[0], jT1)
			a.Mov(jT1, w)
			if m.args[1] == noRegID {
				a.MovImm(jT0, uint64(p.imm))
			} else {
				a.Mov(jT0, arg(1))
			}
		} else {
			a.Mov(jT1, e.word(v.args[0], m.args[0], jT1))
			a.MovImm(jT0, 0)
		}
		a.Jmp(e.ret)
	default:
		panic("js: the optimizer has no code for " + oopNames[op])
	}
}

func (e *optEmitter) guardRange(m *mop) {
	a, v := e.a, m.v
	x := v.args[0]
	r := e.whole(x, m.args[0], jT0)
	check := func(cc masm.Cond, n int64) {
		if small(n) {
			a.Br64Imm(cc, r, int32(n), e.exit(m))
			return
		}
		a.MovImm(jT1, uint64(n))
		a.Br64(cc, r, jT1, e.exit(m))
	}
	if x.lo < v.imm {
		check(masm.LT, v.imm)
	}
	if x.hi > v.aux {
		check(masm.GT, v.aux)
	}
}

func (e *optEmitter) arith(m *mop, out masm.R) {
	a, v := e.a, m.v
	x, y := v.args[0], v.args[1]
	if v.narrow || v.fits32() && !v.exact {
		if y.plain().op == oInt && m.args[1] == noRegID {
			n := int32(y.plain().imm)
			if v.op == oSub {
				n = -n
			}
			a.Add32Imm(out, m.args[0].gp(), n)
			return
		}
		p, q := m.args[0].gp(), m.args[1].gp()
		switch v.op {
		case oAdd:
			a.Add32(out, p, q)
		case oSub:
			a.Sub32(out, p, q)
		default:
			a.Mul32(out, p, q)
		}
		return
	}
	p := e.whole(x, m.args[0], jT0)
	if y.plain().op == oInt && m.args[1] == noRegID {
		n := int32(y.plain().imm)
		if v.op == oSub {
			a.MovImm(jT1, uint64(int64(n)))
			a.Sub(out, p, jT1)
			return
		}
		a.AddImm(out, p, n)
		return
	}
	q := e.whole(y, m.args[1], jT1)
	switch v.op {
	case oAdd:
		a.Add(out, p, q)
	case oSub:
		a.Sub(out, p, q)
	default:
		a.Mul(out, p, q)
		if v.cc != 0 {
			zero, ok := a.NewLabel(), a.NewLabel()
			a.Br64Imm(masm.EQ, out, 0, zero)
			a.Bind(ok)
			e.outOfLine(func() {
				a.Bind(zero)
				// (T0 and T1 may have been used since)
				a.Br64Imm(masm.LT, e.whole(x, m.args[0], jT0), 0, e.exit(m))
				a.Br64Imm(masm.LT, e.whole(y, m.args[1], jT1), 0, e.exit(m))
				a.Jmp(ok)
			})
		}
	}
}

func (e *optEmitter) mod(m *mop, out masm.R) {
	a := e.a
	x, y := m.args[0].gp(), m.args[1].gp()
	if out != jT2 {
		a.MovFR(jF0, jT2)
	}
	a.Mov32(jT1, y)
	a.Mov32(jT0, x)
	a.Rem32(jT1)
	if out != jT2 {
		a.Mov32(out, jT2)
		a.MovRF(jT2, jF0)
	}
}

// trunc emits ToInt32 of f, or if cc the conversion of a Uint8ClampedArray.
func (e *optEmitter) trunc(m *mop, out masm.R, f masm.F) {
	a := e.a
	if m.v.cc != 0 {
		low, high, done := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.MovFImm(jF1, 0)
		a.BrF(masm.FNGT, f, jF1, low)
		a.MovFImm(jF1, 255)
		a.BrF(masm.FGE, f, jF1, high)
		a.NearF(out, f)
		a.Bind(done)
		e.outOfLine(func() {
			a.Bind(low)
			a.MovImm(out, 0)
			a.Jmp(done)
			a.Bind(high)
			a.MovImm(out, 255)
			a.Jmp(done)
		})
		return
	}
	huge, done := a.NewLabel(), a.NewLabel()
	a.TruncF(out, f, huge)
	a.Bind(done)
	a.Mov32(out, out)
	e.outOfLine(func() { // (see jitCompiler.int32Of)
		a.Bind(huge)
		a.MovFImm(jF0, 1.0/(1<<32))
		a.MulF(jF0, jF0, f)
		a.RoundF(jF0, jF0, masm.Truncate)
		a.MovFImm(jF1, 1<<32)
		a.MulF(jF0, jF0, jF1)
		a.SubF(jF1, f, jF0)
		a.NearF(out, jF1)
		a.Jmp(done)
	})
}

func (e *optEmitter) minMax(out, x, y masm.F, greater bool) {
	a := e.a
	keep, notBeyond := masm.FGT, masm.FNLT
	if !greater {
		keep, notBeyond = masm.FLT, masm.FNGT
	}
	same, done := a.NewLabel(), a.NewLabel()
	a.MovF(out, x)
	a.BrF(keep, x, y, done)
	a.BrF(notBeyond, x, y, same)
	a.MovF(out, y)
	a.Bind(done)
	e.outOfLine(func() { // (see jitCompiler.minMax)
		sum := a.NewLabel()
		a.Bind(same)
		a.BrF(masm.FNE, x, y, sum)
		a.MovFImm(jF1, 0)
		a.BrF(masm.FNE, x, jF1, done)
		a.Bind(sum)
		if greater {
			a.AddF(out, x, y)
		} else {
			a.NegF(jF1, y)
			a.NegF(out, x)
			a.AddF(out, out, jF1)
			a.NegF(out, out)
		}
		a.Jmp(done)
	})
}

// cond branches to yes if the condition v holds, or if neg if it does not.
func (e *optEmitter) cond(v *value, args []regID, neg bool, yes masm.Label) {
	a := e.a
	switch v.op {
	case oLess:
		cc := masm.Cond(v.cc)
		if neg {
			cc = cc.Not()
		}
		x, y := v.args[0], v.args[1]
		is32 := x.fits32() && y.fits32()
		if args[1] == noRegID {
			n := int32(y.plain().imm)
			if is32 {
				a.Br32Imm(cc, args[0].gp(), n, yes)
			} else {
				a.Br64Imm(cc, e.whole(x, args[0], jT0), n, yes)
			}
			return
		}
		if is32 {
			a.Br32(cc, args[0].gp(), args[1].gp(), yes)
			return
		}
		p := e.whole(x, args[0], jT0)
		a.Br64(cc, p, e.whole(y, args[1], jT1), yes)
	case oLessF:
		cc := masm.FCond(v.cc)
		if neg {
			cc = cc.Not()
		}
		a.BrF(cc, args[0].fp(), args[1].fp(), yes)
	case oSame:
		cc := masm.Cond(v.cc)
		if neg {
			cc = cc.Not()
		}
		if args[1] == noRegID {
			a.Br64Imm(cc, args[0].gp(), int32(v.args[1].plain().imm), yes)
			return
		}
		a.Br64(cc, args[0].gp(), args[1].gp(), yes)
	case oTruthy:
		w, p := args[0].gp(), args[1]
		no, number, str, big := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
		isTrue, isFalse := yes, no
		if neg {
			isTrue, isFalse = no, yes
		}
		a.Br64Imm(masm.EQ, w, int32(KindObject), isTrue)
		a.Br64Imm(masm.HS, w, numberBias, number)
		a.Br64Imm(masm.EQ, w, int32(kindTrue), isTrue)
		if p != noRegID {
			a.Br64Imm(masm.EQ, w, int32(KindString), str)
			a.Br64Imm(masm.EQ, w, int32(KindSymbol), isTrue)
			a.Br64Imm(masm.EQ, w, int32(KindBigInt), big)
		}
		a.Jmp(isFalse)
		a.Bind(no)
		if p == noRegID {
			a.Bind(str)
			a.Bind(big)
		} else {
			// (out of the way of the code that follows)
			e.outOfLine(func() {
				a.Bind(str)
				a.BrMem32Imm(masm.NE, p.gp(), offStringN, 0, isTrue)
				a.Jmp(isFalse)
				a.Bind(big)
				a.BrMem64Imm(masm.NE, p.gp(), offBigLen, 0, isTrue)
				a.Jmp(isFalse)
			})
		}
		e.outOfLine(func() {
			a.Bind(number)
			a.AddImm(jT0, w, -numberBias)
			a.MovFR(jF0, jT0)
			a.AbsF(jF0, jF0)
			a.MovFImm(jF1, 0)
			a.BrF(masm.FGT, jF0, jF1, isTrue)
			a.Jmp(isFalse)
		})
	}
}

// offBigLen is where a big.Int has how many words it has.
var offBigLen = int32(unsafe.Sizeof(uintptr(0))) * 2

func (e *optEmitter) sameString(m *mop, out masm.R) {
	a := e.a
	x, y := m.args[0].gp(), m.args[1].gp()
	yes, no, done, look, unknown := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Br64(masm.EQ, x, y, yes)
	a.Ld32(jT0, x, offStringN)
	a.Br32Mem(masm.EQ, jT0, y, offStringN, look)
	a.Bind(no)
	a.MovImm(out, 0)
	a.Bind(done)
	e.outOfLine(func() {
		a.Bind(yes)
		a.MovImm(out, 1)
		a.Jmp(done)
		a.Bind(look)
		// the stub changes T2 and T3
		a.MovFR(jF0, jT2)
		a.MovFR(jF1, jT3)
		a.Mov(jT1, y)
		a.Mov(jT0, x)
		a.Ld32(jT2, x, offStringN)
		a.CallAbs(jitStubs.same)
		a.MovRF(jT2, jF0)
		a.MovRF(jT3, jF1)
		a.Br64Imm(masm.EQ, jT0, 0, yes)
		a.Br64Imm(masm.EQ, jT0, 1, no)
		// (it is one or none if they are no ropes: they are too long)
		a.BrMem8Imm(masm.EQ, x, offStringForm, int32(stringRope), unknown)
		a.BrMem8Imm(masm.NE, y, offStringForm, int32(stringRope), e.exit(m))
		a.Jmp(unknown)
	})
	e.flat(m, unknown, look)
}

// flat has Go put together those of the strings args[0] and perhaps args[1]
// that are ropes. They stay where they are.
func (e *optEmitter) flat(m *mop, out, back masm.Label) {
	id, ptrs := int32(0), uint32(0)
	for i, x := range m.v.args {
		if x.rep == repPtr {
			id |= (int32(m.args[i]) + 1) << (5 * i)
			ptrs |= 1 << m.args[i]
		}
	}
	e.help(m, ptrs, exitFlat, id, out, back)
}

// join makes a rope of two strings (see Runtime.concat), unless that would be
// short.
func (e *optEmitter) join(m *mop, out masm.R) {
	a, x, y := e.a, m.args[0].gp(), m.args[1].gp()
	slow, back := a.NewLabel(), a.NewLabel()
	a.Ld32(jT0, x, offStringN)
	a.Ld32(jT1, y, offStringN)
	a.Br32Imm(masm.EQ, jT0, 0, slow)
	a.Br32Imm(masm.EQ, jT1, 0, slow)
	a.Add(jT1, jT1, jT0)
	a.Br32Imm(masm.LO, jT1, ropeLong, slow)
	a.Br32Mem(masm.HI, jT1, jState, offJitLongest, e.exit(m))
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
	a.Ld64(jT0, jState, offRopesN)
	a.Br64Imm(masm.EQ, jT0, 0, slow)
	a.AddImm(jT0, jT0, -1)
	a.St64(jState, offRopesN, jT0)
	a.Ld64(out, jState, offRopesList)
	a.AddMul8(out, out, jT0)
	a.Ld64(jT0, out, 0)
	a.St64Imm(out, 0, 0)
	a.Mov(out, jT0)
	a.St64(out, offStringP, x)
	a.St64(out, offStringRight, y)
	a.St32(out, offStringN, jT1)
	a.MovImm(jT0, uint64(stringRope))
	a.St8(out, offStringForm, jT0)
	a.Bind(back)
	ptrs := uint32(1<<m.args[0] | 1<<m.args[1])
	e.helpAnd(m, ptrs, exitJoin, int32(m.args[0])|int32(m.args[1])<<5, slow, back, func() { a.Ld64(out, jState, offJitGot) })
}

// joinHelp does what optEmitter.join left for.
func (r *Runtime) joinHelp(id int32) *String {
	a, b := (*String)(r.optim.ptrs[id&31]), (*String)(r.optim.ptrs[id>>5])
	if k := &r.kinds.rope; k.stock.n == 0 && a.Len()+b.Len() >= ropeLong {
		k.refill(r)
	}
	return r.concat(a, b)
}

// flatHelp does what optEmitter.flat left for.
func (r *Runtime) flatHelp(id int32) {
	for ; id != 0; id >>= 5 {
		(*String)(r.optim.ptrs[id&31-1]).flatten()
	}
}

func (e *optEmitter) stringItem(m *mop, out masm.R) {
	a := e.a
	s := m.args[0].gp()
	wide, done, rope, look := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Bind(look)
	i := e.whole(m.v.args[1], m.args[1], jT1)
	a.BrMem8Imm(masm.NE, s, offStringForm, int32(stringASCII), wide)
	a.Ld64(jT0, s, offStringP)
	a.Add(jT0, jT0, i)
	a.Ld8(out, jT0, 0)
	a.Bind(done)
	e.outOfLine(func() {
		a.Bind(wide)
		a.BrMem8Imm(masm.EQ, s, offStringForm, int32(stringRope), rope)
		a.Ld64(jT0, s, offStringP)
		a.AddShl(jT0, jT0, i, 1)
		a.Ld16(out, jT0, 0)
		a.Jmp(done)
	})
	e.flat(m, rope, look)
}

// ---------------------------------------------------------------------------
// leaving

// poll lets Go in at the end of a loop now and then.
func (e *optEmitter) poll(m *mop) {
	a := e.a
	out, back := a.NewLabel(), a.NewLabel()
	a.DecMem32(jState, offJitFuel, out)
	a.Bind(back)
	e.help(m, 0, exitPoll, m.v.fr.outer(m.v.pc), out, back)
}

// help has Go do something at out, and then goes on at back with the registers
// as they were. Those of ptrs have addresses that it needs.
func (e *optEmitter) help(m *mop, ptrs uint32, reason, id int32, out, back masm.Label) {
	e.helpAnd(m, ptrs, reason, id, out, back, func() {})
}

// helpAnd is help with something to do after it.
func (e *optEmitter) helpAnd(m *mop, ptrs uint32, reason, id int32, out, back masm.Label, then func()) {
	a := e.a
	e.outOfLine(func() {
		a.Bind(out)
		for _, x := range m.live {
			if x.v.rep == repPtr && !x.v.op.isConst() {
				ptrs |= 1 << x.r
			}
		}
		again := a.NewLabel()
		e.leave(ptrs, reason, id, again)
		a.Bind(again)
		for _, x := range m.live {
			if x.v.rep == repFloat {
				a.LdF(x.r.fp(), jState, offOptFloats+8*int32(x.r-firstF))
			} else {
				a.Ld64(x.r.gp(), jState, offOptRegs+8*int32(x.r))
			}
		}
		then()
		a.Jmp(back)
	})
}

// list finds the next entry in a loop over a map or set (see mapCursor.next).
// The cursor stays there: what is done with the entry may give up.
func (e *optEmitter) list(m *mop, out masm.R) {
	a := e.a
	it := m.args[0].gp()
	other, slow, over, back := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Ld64(out, it, offIterList)
	a.Ld64(jT0, out, offCursorMap)
	a.Ld64(jT1, out, offCursorOf)
	a.Br64Mem(masm.NE, jT1, jT0, offMapEntries, other)
	a.Ld64(jT1, out, offCursorAt)
	a.Br64Mem(masm.HS, jT1, jT0, offMapEntries+ptrSize, over)
	a.Ld64(jT0, jT0, offMapEntries)
	entryAt(a, out, jT0, jT1, jT1)
	a.BrMem64Imm(masm.EQ, out, offN, int32(kindEmpty), other)
	a.Bind(back)
	e.outOfLine(func() {
		a.Bind(over)
		a.St64Imm(out, offCursorAt, mapOver)
		a.MovImm(out, 0)
		a.Jmp(back)
		a.Bind(other)
		a.MovFR(jF0, jT2)
		a.MovFR(jF1, jT3)
		a.Mov(jT0, it)
		a.CallAbs(jitStubs.listNext)
		a.MovRF(jT2, jF0)
		a.MovRF(jT3, jF1)
		a.Br64Imm(masm.EQ, jT0, 1, slow)
		none := a.NewLabel()
		a.Br64Imm(masm.EQ, jT0, 0, none)
		a.Ld64(jT1, it, offIterList)
		a.Ld64(out, jT1, offCursorAt)
		a.AddImm(out, out, -1)
		a.St64(jT1, offCursorAt, out)
		a.Bind(none)
		a.Mov(out, jT0)
		a.Jmp(back)
	})
	e.collection(m, slow, back)
}

// collection has Go do what m does (collectionHelp), from out on.
func (e *optEmitter) collection(m *mop, out, back masm.Label) {
	id, ptrs := int32(m.v.op-oList)|int32(m.v.cc)<<2, uint32(0)
	for i, r := range m.args {
		id |= (int32(r) + 1) << (4 + 5*i)
		ptrs |= 1 << r
	}
	e.helpAnd(m, ptrs, exitCollection, id, out, back, func() {
		switch m.v.op {
		case oList, oFind:
			e.a.Ld64(m.out.gp(), jState, offJitGot)
		case oDelete:
			e.a.Ld64(m.out.gp(), jState, offJitScratch)
		}
	})
}

// collectionHelp does what optEmitter.collection left for.
func (r *Runtime) collectionHelp(id int32) {
	j := &r.jit
	arg := func(i int) unsafe.Pointer {
		if n := id >> (4 + 5*i) & 31; n != 0 {
			return r.optim.ptrs[n-1]
		}
		return nil
	}
	value := func(i int) Value { return Value{arg(1 + i), j.scratch[2*i+int(offN/8)]} }
	switch op := oList + oop(id&3); op {
	case oList:
		c := (*iterRecord)(arg(0)).list
		if j.got = unsafe.Pointer(c.next()); j.got != nil {
			c.at--
		}
	case oFind:
		e := (*orderedMap)(arg(0)).find(value(0))
		if e == nil {
			e = &mapNone
		}
		j.got = unsafe.Pointer(e)
	case oDelete:
		was := (*orderedMap)(arg(0)).remove(value(0))
		if j.scratch[0] = 0; was {
			j.scratch[0] = 1
		}
	case oPut:
		if m := (*orderedMap)(arg(0)); id&4 != 0 {
			m.add(value(0))
		} else {
			m.set(value(0), value(1))
		}
	}
}

// outer returns the instruction of the outermost function that pc of fr is
// for.
func (fr *inlineFrame) outer(pc int32) int32 {
	for ; fr.up != nil; fr = fr.up {
		pc = fr.call.pc
	}
	return pc
}

// exitData is jitCompiler.exitData, for the instruction in.
func (e *optEmitter) exitData(in *instr, pc, sp, place int32, next masm.Label) {
	a := e.a
	a.Word(in.headerWord())
	for _, v := range []int32{in.a, in.b, in.c, pc, sp, place} {
		a.Word(uint32(v))
	}
	a.WordTo(next)
}

// call calls a function, or if cc constructs an object.
func (e *optEmitter) call(m *mop) {
	a, v := e.a, m.v
	base, argc := int32(v.imm), int32(v.aux)
	slot := func(i int32) int32 { return (int32(v.fr.at+int(v.fr.fc.nlocals)) + base + i) * valSize }
	in, place := &v.fr.fc.code[v.pc], e.place(v.fr, v.pc)
	sp := base + argc + 2
	if v.cc != 0 {
		sp--
	}
	back, after, done := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.St64Imm(jFrame, offFramePC, framePC(v.fr, v.pc))
	a.St64Imm(jFrame, offFrameSP, sp)
	if place != 0 {
		a.St32Imm(jFrame, offFrameInl, place)
	}
	a.LeaLabel(jT0, back)
	a.St64(jFrame, offFrameRet, jT0)
	if v.cc != 0 {
		slow := a.NewLabel()
		a.BrMem64Imm(masm.NE, jBase, slot(0)+offN, int32(KindObject), slow)
		a.Ld64(jT2, jBase, slot(0)+offP)
		a.Mov(masm.P(1), jT2)
		a.MovImm(jT0, uint64(argc))
		a.AddImm(jT1, jBase, slot(1))
		a.AddImm(jT3, jBase, slot(0))
		a.JmpAbs(jitStubs.construct)
		e.outOfLine(func() {
			a.Bind(slow)
			genLeaveCall(a, exitOp)
		})
	} else {
		a.MovImm(jT0, uint64(argc))
		a.AddImm(jT1, jBase, slot(0))
		a.JmpAbs(jitStubs.call)
	}
	e.exitData(in, v.pc, sp, place, after)
	a.Bind(back)
	if v.cc != 0 { // (the new object is in its place)
		a.Br64Imm(masm.NE, jT1, int32(KindObject), after)
	}
	a.Bind(done)
	if place != 0 {
		a.St32Imm(jFrame, offFrameInl, 0)
	}
	e.outOfLine(func() {
		// Go has performed it.
		a.Bind(after)
		a.Ld64(jT0, jBase, slot(0)+offP)
		a.Ld64(jT1, jBase, slot(0)+offN)
		a.Jmp(done)
	})
}

// fragment has the code that the other compiler has for the instruction at
// v.pc: all variables and operands are in the frame before and after it.
func (e *optEmitter) fragment(m *mop) {
	a, pc := e.a, int(m.v.pc)
	fr := m.v.fr
	fc, info := fr.fc, fr.info
	n := len(fc.code)
	if e.seen == nil {
		e.out, e.seen = a.NewLabel(), map[*codeInst][]uint8{}
	}
	seen := e.seen[fr.inst]
	if seen == nil {
		if seen = slices.Clone(e.job.seen[fr.inst]); seen == nil {
			seen = make([]uint8, n)
		}
		e.seen[fr.inst] = seen
	}
	for len(e.leaders) < n {
		e.leaders = append(e.leaders, true) // (for the instruction to be by itself)
	}
	c := &jitCompiler{a: a, jitFunc: jitFunc{fc: fc, seen: seen, leader: e.leaders[:n], at: int32(fr.at), depth: info.depth,
		labels: make([]masm.Label, n), entry: make([]masm.Label, n), locals: make([]local, fc.nlocals), stack: make([]entry, m.v.aux)}}
	c.out, c.interp, c.ret = e.out, a.NewLabel(), a.NewLabel()
	for i := range c.entry {
		c.entry[i], c.labels[i] = -1, -1
	}
	for i := range c.locals {
		c.locals[i].freg = noReg
	}
	next, jumped, goOn := a.NewLabel(), a.NewLabel(), a.NewLabel()
	c.entry[pc+1] = next
	ja, jb, _ := jumps(&fc.code[pc])
	if ja {
		c.labels[fc.code[pc].a] = jumped
	}
	if jb {
		c.labels[fc.code[pc].b] = jumped
	}
	if seen[pc] == 0 {
		// (what Go does may have any result)
		seen[pc] = seenOther
	}
	if c.place = e.place(fr, m.v.pc); c.place != 0 {
		c.framePC = framePC(fr, m.v.pc)
		a.MovImm(jT0, uint64(addressOf(fr.inst))) // (sites are kept)
	} else {
		a.Ld64(jT0, jFrame, offFrameInst)
	}
	a.Ld64(jCaches, jT0, offInstCaches)
	c.pc = pc + 1
	in := &fc.code[pc]
	if m.v.as != nil {
		in, c.as = m.v.as, m.v.as
	}
	if c.instr(pc, in) {
		c.flush()
	}
	if ja || jb {
		// the oResult that follows says which way it goes on
		done := a.NewLabel()
		a.Jmp(goOn)
		a.Bind(next) // (Go says it in the frame)
		a.BrMem64Imm(masm.NE, jFrame, offFramePC, int32(pc)+1, jumped)
		a.Bind(goOn)
		a.MovImm(jT0, 1)
		a.Jmp(done)
		a.Bind(jumped)
		a.MovImm(jT0, 0)
		a.Bind(done)
	} else {
		a.Bind(next)
		if c.place != 0 {
			a.St32Imm(jFrame, offFrameInl, 0)
		}
	}
	e.outOfLine(func() {
		c.done = true
		c.emitLater()
		if !e.left {
			e.left = true
			a.Bind(e.out)
			a.St64(jState, offJitExit, jT0)
			a.St32Imm(jState, offJitReason, exitOp)
			a.Leave(offJitLR)
		}
	})
}

func (s *state) sp() int32 { return int32(len(s.vals) - int(s.fr.fc.nlocals)) }

// genReturn returns the value in T0 and T1 from the function (see
// jitCompiler.genReturn).
func (e *optEmitter) genReturn() {
	a := e.a
	out := a.NewLabel()
	a.Bind(e.ret)
	a.St32Imm(jFrame, offFrameOpt, 0)
	a.Ld64(jT3, jState, offFrames+ptrSize)
	a.AddImm(jT3, jT3, -1)
	a.Br64Mem(masm.EQ, jT3, jState, offJitBase, out)
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, out)
	made, plain := a.NewLabel(), a.NewLabel()
	a.BrMem64Imm(masm.NE, jFrame, offFrameNewTarget+offN, 0, made)
	a.Bind(plain)
	e.outOfLine(func() {
		a.Bind(made)
		a.Clear(jFrame, offFrameNewTarget, int(valSize/8))
		a.Jmp(plain)
	})
	words := int(e.total) * int(valSize/8)
	if words <= 60 {
		a.Clear(jBase, 0, words)
	} else {
		loop := a.NewLabel()
		p, n := masm.P(0), masm.P(1)
		a.Mov(p, jBase)
		a.MovImm(n, uint64(words/12))
		a.Bind(loop)
		a.Clear(p, 0, 12)
		a.AddImm(p, p, 96)
		a.AddImm(n, n, -1)
		a.Br64Imm(masm.NE, n, 0, loop)
		a.Clear(p, 0, words%12)
	}
	if n := int(e.job.fc.ncells); n > 0 {
		a.Ld64(masm.P(0), jFrame, offFrameCells)
		a.Clear(masm.P(0), 0, n)
	}
	a.St64(jState, offFrames+ptrSize, jT3)
	a.Ld64(masm.P(0), jState, offFrames)
	a.AddMul8(masm.P(0), masm.P(0), jT3)
	a.Ld64(jFrame, masm.P(0), -8)
	genLoadFrame(a, jT3)
	a.JmpMem(jFrame, offFrameRet)

	a.Bind(out)
	slow, do := a.NewLabel(), a.NewLabel()
	a.St64(jState, offJitRet+offN, jT1)
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, slow)
	a.Bind(do)
	a.St64(jState, offJitRet+offP, jT0)
	a.St32Imm(jState, offJitReason, exitReturn)
	a.Leave(offJitLR)
	a.Bind(slow)
	a.Mov(jT1, jT0)
	a.AddImm(jT0, jState, offJitRet+offP)
	a.CallAbs(jitStubs.shadeKeep)
	a.Mov(jT0, jT1)
	a.Jmp(do)
}

// ---------------------------------------------------------------------------
// what the code of all functions shares

// genShadeKeep is genShadeStub for T1 about to be stored at T0. It changes no
// register.
func genShadeKeep(a *masm.Asm) {
	const T0, T1, State = masm.T0, masm.T1, masm.State
	a.Enter(offJitLR2)
	floats := func(do func(f masm.F, off int32)) {
		do(masm.F0, offJitFloats)
		do(masm.F1, offJitFloats+8)
		for i := range masm.NumF {
			do(masm.FP(i), offJitFloats+16+int32(8*i))
		}
	}
	floats(func(f masm.F, off int32) { a.StF(State, off, f) })
	a.St64(State, offOptKeep, T1)
	a.CallMem(State, offJitShade)
	a.St64(masm.BarrierResult, 0, T1)
	a.Ld64(T1, T0, 0)
	a.St64(masm.BarrierResult, 8, T1)
	a.Ld64(T1, State, offOptKeep)
	a.SetBias(numberBias)
	floats(func(f masm.F, off int32) { a.LdF(f, State, off) })
	a.Leave(offJitLR2)
}

// genGiveUp leaves with the optRecord in T0. The registers are in
// optimState.regs and floats then, and those with addresses also in ptrs.
func genGiveUp(a *masm.Asm) {
	const T0, T1, State = masm.T0, masm.T1, masm.State
	a.St64(State, offJitExit, T0)
	for i, r := range masm.Regs {
		a.St64(State, offOptRegs+8*int32(i), r)
	}
	for i := range masm.NumF {
		a.StF(State, offOptFloats+8*int32(i), masm.FP(i))
	}
	for i := range masm.Regs {
		skip, do := a.NewLabel(), a.NewLabel()
		off := offOptPtrs + 8*int32(i)
		a.Ld64(T0, State, offJitExit)
		a.Ld32(T1, T0, 0)
		a.BrBits(masm.EQ, T1, 1<<i, skip)
		a.Ld64(T1, State, offOptRegs+8*int32(i))
		a.BrMem32Imm(masm.EQ, State, offJitBarrier, 0, do)
		a.CallMem(State, offJitShade)
		a.St64(masm.BarrierResult, 0, T1)
		a.Ld64(T0, State, off)
		a.St64(masm.BarrierResult, 8, T0)
		a.Bind(do)
		a.St64(State, off, T1)
		a.Bind(skip)
	}
	a.Ld64(T0, State, offJitExit)
	a.Ld32(T1, T0, 4)
	a.St32(State, offJitReason, T1)
	a.Leave(offJitLR)
}
