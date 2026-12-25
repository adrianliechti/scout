//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math/bits"
	"slices"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// # Functions compiled in place
//
// A call takes compiled code some hundred instructions, which is more than
// many of the functions called have. So a small one is compiled in place of
// the call, if that called no other so far (codeInst.targets) and the
// function is only made of what never has to leave: it reads and stores
// properties, compares, calculates, and calls others like it. The code
// checks that the function still is the one called. Where it would have to
// leave for Go, or something is not as expected, it forgets what it did and
// makes the call after all (inlined.bail): that does it all again, with a
// frame for errors, getters and stack traces to be right. What it has stored
// by then is stored again, which nobody notices as long as the function had
// not read it before (inlineMem): otherwise it is not compiled in place.
//
// The arguments stay where they are, in registers perhaps. The function's
// variables and operands are in jitState.inline. No frame exists for it, so
// that nothing in it may leave.

const (
	// inlineCode is the number of instructions up to which functions are
	// compiled in place, inlineDepth how deep one in the other, and
	// inlineTotal up to how many in one function.
	inlineCode  = 48
	inlineDepth = 5
	inlineTotal = 3000
	// inlineBails is how many calls that had to be made after all have the
	// function compiled without this one in place.
	inlineBails = 5000
)

// inlined is what the compiler knows of a function that it compiles in
// place.
type inlined struct {
	target *inlineTarget
	at     int32 // where its values are in jitState.inline
	// fn, this and params are the values of the call. A parameter that is
	// assigned to is a variable as others are: inStack is for these.
	fn, this entry
	params   []entry
	bail     masm.Label // makes the call that is not in another one in place (jitCompiler.bail)
	mem      *inlineMem
	end      masm.Label // after the call
	last     int        // the last instruction
	// The result is in register reg or at out+outOff.
	reg     uint8
	out     masm.R
	outOff  int32
	results resultKind // all that there are
}

// inlineMem is what a call in place has read and stored so far, with those
// that are in it.
type inlineMem struct {
	reads []memKey
	// changed says that something was stored that had been read: the call
	// cannot be made again.
	changed bool
}

// A memKey is what an instruction reads or stores: the Atom of a property, of
// whatever object, or one of these.
type memKey uint64

const (
	memElem memKey = 1<<32 + iota // elements, which are properties by any name too
	memVar                        // variables of the functions around
)

// memory returns what in reads or stores.
func (in *instr) memory() (key memKey, reads, stores bool) {
	switch in.op {
	case OpGetField, OpGetField2, OpGetGlobal, OpGetGlobalTypeof:
		return memKey(uint32(in.a)), true, false
	case OpInstanceof:
		return memKey(atomPrototype), true, false
	case OpGetElem, OpGetElem2:
		return memElem, true, false
	case OpGetClo, OpGetCloChk:
		return memVar, true, false
	case OpPutField:
		return memKey(uint32(in.a)), false, true
	case OpPutElem:
		return memElem, false, true
	case OpPutClo, OpPutCloChk, OpSetClo:
		return memVar, false, true
	}
	return 0, false, false
}

// after notes that in has been performed.
func (m *inlineMem) after(in *instr) {
	key, reads, stores := in.memory()
	if reads {
		m.reads = append(m.reads, key)
	}
	for _, k := range m.reads {
		if stores && (k == key || k == memElem && key < memElem || key == memElem && k < memElem) {
			m.changed = true
		}
	}
}

// inlineOps are the instructions that do not leave: 1, or 2 if they always
// would once they got no numbers.
var inlineOps = func() (m [256]uint8) {
	for _, op := range []Op{OpNop, OpDebugger, OpPop, OpDup, OpDup2, OpSwap, OpRot3L, OpRot3R, OpInsert2, OpInsert3, OpInsert4,
		OpUndef, OpNull, OpTrue, OpFalse, OpUninit, OpInt, OpConst, OpThisRaw, OpGetLoc, OpGetLocChk, OpPutLoc, OpPutLocChk, OpSetLoc,
		OpGetClo, OpGetCloChk, OpGetGlobal, OpGetGlobalTypeof, OpGetField, OpGetField2, OpInstanceof, OpGetElem, OpGetElem2, OpCall,
		OpPutField, OpPutElem, OpPutClo, OpPutCloChk, OpSetClo,
		OpReturn, OpReturnUndef, OpThrow, OpThrowError, OpThrowConst, OpJmp, OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep,
		OpJmpNotNullishKeep, OpJmpNullish, OpTypeof, OpNot, OpEq, OpNe, OpStrictEq, OpStrictNe} {
		m[op] = 1
	}
	for _, op := range []Op{OpNeg, OpPlus, OpToNumeric, OpInc, OpDec, OpAdd, OpSub, OpMul, OpDiv, OpBitAnd, OpBitOr, OpBitXor, OpBitNot,
		OpShl, OpSar, OpShr, OpLt, OpLe, OpGt, OpGe} {
		m[op] = 2
	}
	return m
}()

// canInline reports whether calls of fc may be compiled in place, as far as
// its code says.
func (fc *funcCode) canInline() bool {
	if is := fc.inlines.Load(); is != 0 {
		return is == 1
	}
	can := len(fc.code) <= inlineCode && fc.frameSize < inlineValues && fc.ncells == 0 &&
		!fc.isGen && !fc.isAsync && !fc.isDerived && !fc.isProgram && !fc.isModule && !fc.isEvalCode
	for pc := 0; can && pc < len(fc.code); pc++ {
		in := &fc.code[pc]
		jump, _, _ := jumps(in)
		can = inlineOps[in.op] != 0 && !(jump && int(in.a) <= pc)
	}
	is := uint32(2)
	if can {
		is = 1
	}
	fc.inlines.Store(is)
	return can
}

// inlineIntrinsic says that a builtin function can be compiled in a function
// that is in place: it changes nothing, and does not leave (exitMath).
func (id intrinsic) inlines() bool {
	switch id {
	case intrCharCodeAt, intrCodePointAt, intrFromCharCode, intrIsArray, intrIsNaN, intrIsFinite, intrMax, intrMin:
		return true
	}
	if id < intrMath {
		return false
	}
	switch mathFuncs[id-intrMath].name {
	case "abs", "sqrt":
		return true
	case "floor", "ceil", "trunc", "round":
		return masm.CanRound
	}
	return false
}

// inlineTargets returns the functions to compile in place of the calls that
// ci has seen, by instruction. They are not in chain, the functions that
// these are in.
func (ci *codeInst) inlineTargets(re *realm, chain []*funcCode) map[int]*inlineTarget {
	var m map[int]*inlineTarget
	if len(chain) > inlineDepth {
		return nil
	}
	for pc, t := range ci.targets {
		if ci.seen[pc] != uint8(intrClosure) || !t.fc.canInline() || slices.Contains(chain, t.fc) {
			continue
		}
		if it := t.inline(re, chain); it != nil {
			if m == nil {
				m = map[int]*inlineTarget{}
			}
			m[pc] = it
		}
	}
	return m
}

func (t callTarget) inline(re *realm, chain []*funcCode) *inlineTarget {
	it := &inlineTarget{fc: t.fc, seen: t.inst.seenIn(re, t.fc), size: len(t.fc.code)}
	it.calls = t.inst.inlineTargets(re, append(slices.Clip(chain), t.fc))
	for pc := range t.fc.code {
		in, seen := &t.fc.code[pc], uint8(0)
		_, _, stores := in.memory()
		it.stores = it.stores || stores
		if it.seen != nil {
			seen = it.seen[pc]
		}
		switch in.op {
		case OpGetField, OpGetField2, OpPutField, OpInstanceof:
			it.caches, it.inside = true, true
		case OpCall:
			if seen == 0 {
				break // (it was not made so far)
			}
			if in := it.calls[pc]; in != nil {
				it.size += in.size
				it.inside = it.inside || in.inside
				it.stores = it.stores || in.stores
			} else if !intrinsic(seen).inlines() {
				return nil
			}
		default:
			if seen == seenOther && inlineOps[in.op] == 2 {
				return nil
			}
		}
	}
	return it
}

// jitSites has fr's function compiled again if calls that are compiled in
// place are of other functions, or with other values, too often.
func (r *Runtime) jitSites(fr *frame) {
	jc := fr.code.jit.Load()
	if jc == nil {
		return
	}
	found := false
	for _, s := range jc.sites {
		if atomic.LoadUint32(&s.bails) >= inlineBails {
			atomic.StoreUint32(&s.bails, 0)
			fr.inst.note(fr.code, s.pc)
			found = true
		}
	}
	if found {
		r.jitCompile(fr)
	}
}

// inlineCall compiles the call at pc as the function t, in place. It reports
// whether it did; if not nothing has changed.
func (c *jitCompiler) inlineCall(pc int, in *instr, t *inlineTarget) bool {
	if c.size+t.size > inlineTotal {
		return false
	}
	mark, later, sites, size := c.a.Mark(), len(c.later), len(c.sites), c.size
	was, pinF, pinP, resumes := c.jitFunc, c.pinF, c.pinP, c.resumes
	// These snapshots live only until the attempt succeeds or is undone.
	// Nested calls append beyond them. Blocks emitted later keep their own
	// copies of the few slots they actually need.
	sp, lp := len(c.backStack), len(c.backLocals)
	c.backStack = append(c.backStack, c.stack...)
	c.backLocals = append(c.backLocals, c.locals...)
	defer func() { c.backStack, c.backLocals = c.backStack[:sp], c.backLocals[:lp] }()
	var mem inlineMem
	if c.inl != nil {
		mem = *c.inl.mem
	}
	back := func() {
		if c.inl = was.inl; c.inl != nil {
			*c.inl.mem = mem
		}
		c.a.BackTo(mark)
		clear(c.later[later:])
		c.later, c.sites, c.size = c.later[:later], c.sites[:sites], size
		c.jitFunc, c.pinF, c.pinP, c.resumes = was, pinF, pinP, resumes
		copy(c.stack, c.backStack[sp:])
		copy(c.locals, c.backLocals[lp:])
		c.fails = false
	}
	for {
		results, ok := c.inlineBody(pc, in, t, c.backStack[sp:])
		if !ok {
			back()
			return false
		}
		if t.result != resultUnknown {
			return true
		}
		// now it is known what the function returns
		switch results {
		case resultBool, resultInt, resultNum, resultMem:
			t.result = results
		case resultInt | resultNum:
			t.result = resultNum
		default:
			t.result = resultAny
			return true
		}
		back()
	}
}

func (c *jitCompiler) inlineBody(pc int, in *instr, t *inlineTarget, before []entry) (results resultKind, ok bool) {
	a, argc := c.a, int(in.a)
	base := len(c.stack) - argc - 2
	inl := &inlined{target: t, end: a.NewLabel(), out: c.home(), outOff: c.slotOff(base)}
	if c.inl != nil {
		inl.at = c.inl.at + int32(c.fc.frameSize) + 1 // (permute may use one more)
		inl.mem = c.inl.mem
	} else {
		inl.mem = &inlineMem{}
	}
	if int(inl.at)+int(t.fc.frameSize)+1 > inlineValues {
		return 0, false
	}

	// It has to be the function, which is checked where it is.
	guard := a.NewLabel()
	if c.inl != nil {
		guard = c.bail()
	}
	fn := c.stack[base+1]
	if !fn.inMem() || fn.num {
		return 0, false
	}
	if fn.how == inStack {
		fn.idx = c.slotOff(base + 1)
	}
	b, off := c.address(fn, jT0)
	c.kindAt(masm.NE, b, off, KindObject, guard)
	a.Ld64(jT0, b, off+offP)
	a.Ld16(jT1, jT0, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objClosure), guard)
	a.MovImm(jT2, uint64(uintptr(unsafe.Pointer(t.fc))))
	a.Br64Mem(masm.NE, jT2, jT0, offObjClosure+offCloCode, guard)
	a.Ld64(jT1, jT0, offObjClosure+offCloRealm)
	a.Br64Mem(masm.NE, jT1, jState, offRealm, guard)
	if t.caches {
		a.Ld64(jT0, jT0, offObjClosure+offCloInst)
		a.Ld64(jT0, jT0, offInstCaches)
		a.Br64Imm(masm.EQ, jT0, 0, guard)
		a.Mov(jCaches, jT0)
	}

	// Values in registers stay there, those of the call first, as long as
	// there are enough others.
	heldF, heldP := c.heldF, c.heldP
	hold := func(held *uint32, reg uint8, most int) bool {
		if *held&(1<<reg) == 0 && bits.OnesCount32(*held) >= most {
			return false
		}
		*held |= 1 << reg
		return true
	}
	const mostF, mostP = masm.NumF - 6, 4
	first, end := len(c.stack), 0
	for n := range c.stack {
		i := (base + n) % len(c.stack)
		e := c.stack[i]
		switch {
		case e.how == inFloat && !hold(&heldF, e.reg, mostF),
			e.how == inMemory && t.stores, // (perhaps there)
			e.usesP() && (i < base || !hold(&heldP, e.reg, masm.NumP-mostP)):
			first, end = min(first, i), max(end, i+1)
			c.stack[i] = c.inSlot(e)
		}
	}
	// Spill just the slots moved to the frame. The guard needs the same
	// stores with the original values even after the snapshot is reused.
	var out []entry
	if first < end {
		out = c.reserveOperands(end - first)
		for i, e := range c.stack[first:end] {
			if e.how == inStack {
				out[i] = before[first+i]
			}
		}
		c.flushSlots(first, out, true)
	}
	value := func(i int) entry {
		e := c.stack[i]
		switch e.how {
		case inStack:
			return entry{how: inFrame, num: e.num, whole: e.whole, reg: uint8(c.home()), idx: c.slotOff(i)}
		case inLocal:
			l := c.locals[e.idx]
			if l.num && l.freg >= 0 && hold(&heldF, uint8(l.freg), mostF) {
				return entry{how: inFloat, num: true, whole: l.whole, reg: uint8(l.freg)}
			}
			b, o := c.localAt(e.idx)
			return entry{how: inFrame, num: e.num || l.num, whole: c.wholeness(e), reg: uint8(b), idx: o}
		case inMemory:
			e.how = inFrame
		}
		return e
	}
	inl.this, inl.fn = value(base), value(base+1)
	if inl.fn.how != inFrame || inl.fn.num {
		return 0, false
	}
	args := make([]entry, argc)
	for i := range args {
		args[i] = value(base + 2 + i)
	}

	// what the caller has of its variables in registers stays too
	for i := range c.locals {
		if f := c.locals[i].freg; f >= 0 && !hold(&heldF, uint8(f), mostF) {
			c.locals[i].freg = noReg
		}
	}

	var s *slowPath
	if c.inl == nil {
		s, inl.bail = c.slowCall(pc), a.NewLabel()
		s.label()
	} else {
		inl.bail = c.bail()
	}
	for i := range masm.NumP { // (the result may take the place of an argument)
		if r := uint8(masm.P(i)); c.heldP&(1<<r) == 0 && t.result&(resultBool|resultInt|resultMem) != 0 {
			inl.reg = r
			break
		}
	}
	for i := range masm.NumF {
		if r := uint8(masm.FP(i)); heldF&(1<<r) == 0 && t.result == resultNum {
			inl.reg = r
			break
		}
	}

	caller := c.jitFunc
	c.jitFunc = jitFunc{fc: t.fc, seen: t.seen, calls: t.calls, inl: inl, heldF: heldF, heldP: heldP}
	if !c.analyze() {
		return 0, false
	}
	c.size += len(t.fc.code)
	c.inlineCode(args)
	if c.fails {
		return 0, false
	}
	c.jitFunc = caller

	a.Bind(inl.end)
	if t.inside {
		c.loadCaches()
	}
	if c.inl == nil {
		site := &inlineSite{pc: pc, calls: t}
		c.sites = append(c.sites, site)
		c.outOfLine(func() {
			a.Bind(guard)
			c.flushSlots(first, out, true)
			a.Bind(inl.bail)
			if t.inside {
				c.loadCaches()
			}
			a.MovImm(jT0, uint64(uintptr(unsafe.Pointer(&site.bails))))
			a.Ld32(jT1, jT0, 0)
			a.AddImm(jT1, jT1, 1)
			a.St32(jT0, 0, jT1)
			a.Br32Imm(masm.LO, jT1, inlineBails, s.label())
			a.St32Imm(jState, offJitFuel, -1) // the call is Go's then: jitSites
			a.Jmp(s.label())
		})
	}
	c.stack = c.stack[:base]
	c.pinF, c.pinP = 0, 0
	e := entry{}
	switch t.result {
	case resultBool:
		e = entry{how: inBool, reg: inl.reg}
	case resultInt:
		e = entry{how: inInt, num: true, reg: inl.reg}
	case resultNum:
		e = entry{how: inFloat, num: true, reg: inl.reg}
	case resultMem:
		e = entry{how: inMemory, reg: inl.reg}
	}
	c.push(e)
	c.pin(e)
	if c.inl == nil {
		c.resumes = true
	}
	return inl.results, true
}

// loadCaches sets Caches for the function that is being compiled.
func (c *jitCompiler) loadCaches() {
	switch {
	case c.inl == nil:
		c.a.Ld64(jT0, jFrame, offFrameInst)
	case c.inl.target.caches:
		c.a.Ld64(jT0, masm.R(c.inl.fn.reg), c.inl.fn.idx+offP)
		c.a.Ld64(jT0, jT0, offObjClosure+offCloInst)
	default:
		return
	}
	c.a.Ld64(jCaches, jT0, offInstCaches)
}

// inlineCode compiles the function that c.inl is about, see compile.
func (c *jitCompiler) inlineCode(args []entry) {
	a, code, inl := c.a, c.fc.code, c.inl
	n := len(code)
	c.labels = make([]masm.Label, n)
	c.entry = make([]masm.Label, n)
	assigned := make([]int, c.fc.nlocals)
	for pc := range code {
		c.entry[pc], c.labels[pc] = -1, -1
		if c.leader[pc] {
			c.labels[pc] = a.NewLabel()
		}
		if c.depth[pc] >= 0 {
			inl.last = pc
		}
		switch code[pc].op {
		case OpPutLoc, OpPutLocChk, OpSetLoc:
			assigned[code[pc].a]++
		}
	}
	c.locals = make([]local, c.fc.nlocals)
	inl.params = make([]entry, c.fc.nlocals)
	for i := range c.locals {
		e := entry{how: isConst} // undefined
		if i < int(c.fc.nparams) && i < len(args) {
			e = args[i]
		}
		if assigned[i] == 0 {
			inl.params[i] = e
			continue
		}
		c.store(c.home(), c.localOff(int32(i)), e, false)
	}
	for i := range c.locals {
		p := &inl.params[i]
		c.locals[i] = local{freg: noReg, num: p.num, set: p.how != inStack, whole: c.wholeness(*p).of(p.num)}
	}
	// The variable that this is in is the caller's value.
	this := 0
	for this < n-1 && code[this].op != OpThisRaw && !c.leader[this+1] {
		this++
	}
	if put := &code[min(this+1, n-1)]; code[this].op != OpThisRaw || put.op != OpPutLoc || assigned[put.a] != 1 || c.leader[this+1] {
		this = -1
	}
	flows := false
	for c.pc = 0; c.pc < n; {
		pc := c.pc
		if c.depth[pc] < 0 {
			flows = false
			c.pc++
			continue
		}
		if c.leader[pc] && pc > 0 {
			c.meet(pc, flows)
		}
		c.pinF, c.pinP = 0, 0
		c.mark(pc, false)
		c.pc++
		if pc == this {
			c.inlineThis(pc)
			i, e := code[c.pc].a, c.pop()
			inl.params[i], c.locals[i] = e, local{freg: noReg, num: e.num, set: true}
			c.pc++
			flows = true
			continue
		}
		flows = c.instrAt(pc)
		if c.fails {
			return
		}
		inl.mem.after(&code[pc])
		if flows && c.pc < n && c.depth[c.pc] != int32(len(c.stack)) {
			panic("js: the compiler lost track of the operand stack at " + code[pc].op.String())
		}
	}
}

// inlineThis pushes the this of the function.
func (c *jitCompiler) inlineThis(pc int) {
	e := c.inl.this
	if c.fc.bindThis {
		if e.how != inFrame || e.num {
			c.fails = true // (the global object, or one to make)
			e = entry{how: isConst}
		} else {
			c.kindAt(masm.NE, masm.R(e.reg), e.idx, KindObject, c.bail())
		}
	}
	c.push(e)
}

// bail is where the code of a function in place branches to make the call
// after all.
func (c *jitCompiler) bail() masm.Label {
	c.fails = c.fails || c.inl.mem.changed
	return c.inl.bail
}

// callInline compiles the call at pc, of no function to compile in place.
func (c *jitCompiler) callInline(pc int, in *instr) {
	id := intrinsic(0)
	if c.seen != nil {
		id = intrinsic(c.seen[pc])
	}
	if id.inlines() && c.intrinsic(pc, in, id) {
		return
	}
	c.fails = c.fails || id != 0
	c.a.Jmp(c.bail())
	c.stack = c.stack[:len(c.stack)-int(in.a)-2]
	c.push(entry{})
}

// inlineReturn ends the function at pc with the result e.
func (c *jitCompiler) inlineReturn(pc int, e entry) {
	a, inl := c.a, c.inl
	isInt := e.how == inInt || e.how == isConst && e.num && Number(float64(int32(e.val.num()))) == e.val
	isBool := e.how == inBool || e.how == isConst && e.val.IsBool()
	switch {
	case isBool:
		inl.results |= resultBool
	case isInt:
		inl.results |= resultInt
	case c.isNumber(e):
		inl.results |= resultNum
	case e.how == inMemory:
		inl.results |= resultMem
	default:
		inl.results |= resultAny
	}
	switch r := inl.target.result; {
	case r == resultBool && isBool:
		if e.how == inBool {
			a.Mov(masm.R(inl.reg), masm.R(e.reg))
		} else if toBoolean(e.val) {
			a.MovImm(masm.R(inl.reg), 1)
		} else {
			a.MovImm(masm.R(inl.reg), 0)
		}
	case r == resultInt && isInt:
		if e.how == inInt {
			a.Mov(masm.R(inl.reg), masm.R(e.reg))
		} else {
			a.MovImm(masm.R(inl.reg), uint64(uint32(int32(e.val.num()))))
		}
	case r == resultNum && c.isNumber(e):
		a.MovF(masm.F(inl.reg), c.float(e, nil))
	case r == resultMem && e.how == inMemory:
		a.AddImm(masm.R(inl.reg), masm.R(e.reg), e.idx)
	case r == resultUnknown || r == resultAny:
		c.store(inl.out, inl.outOff, e, false)
	default:
		c.fails = true
	}
	if pc != inl.last {
		a.Jmp(inl.end)
	}
}
