//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"math/bits"
	"slices"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

func (b *builder) push(v *value) { b.stack = append(b.stack[:len(b.stack):len(b.stack)], v) }

func (b *builder) pop() *value {
	n := len(b.stack) - 1
	v := b.stack[n]
	b.stack = b.stack[:n]
	return b.best(v)
}

// permute replaces the top n operands by those at the places of is.
func (b *builder) permute(n int, is ...int) {
	at := len(b.stack) - n
	was := b.stack[at:]
	b.stack = slices.Clone(b.stack[:at])
	for _, i := range is {
		b.stack = append(b.stack, was[i])
	}
}

// instr builds the instruction in at b.pc.
func (b *builder) instr(in *instr) {
	switch in.op {
	case OpNop, OpDebugger:
	case OpPop:
		b.pop()
	case OpDup:
		b.permute(1, 0, 0)
	case OpDup2:
		b.permute(2, 0, 1, 0, 1)
	case OpSwap:
		b.permute(2, 1, 0)
	case OpRot3L:
		b.permute(3, 1, 2, 0)
	case OpRot3R:
		b.permute(3, 2, 0, 1)
	case OpInsert2:
		b.permute(2, 1, 0, 1)
	case OpInsert3:
		b.permute(3, 2, 0, 1, 2)
	case OpInsert4:
		b.permute(4, 3, 0, 1, 2, 3)
	case OpUndef:
		b.push(b.constant(Undefined))
	case OpNull:
		b.push(b.constant(Null))
	case OpTrue:
		b.push(b.boolean(true))
	case OpFalse:
		b.push(b.boolean(false))
	case OpUninit:
		b.push(b.constant(uninit))
	case OpInt:
		b.push(b.int(int64(in.a)))
	case OpConst:
		b.push(b.constant(b.fr.fc.consts[in.a]))
	case OpThisRaw:
		b.push(b.this())

	case OpHomeRaw:
		p := b.ofClosure(offCloHome)
		b.push(b.objectValue(b.guard(&value{op: oGuardNot, args: []*value{p}}, noteKind)))
	case OpSuperBase, OpSuperCtor:
		n := len(b.stack)
		o := b.object(b.stack[n-1])
		if o == nil {
			b.step(in)
			return
		}
		if in.op == OpSuperBase && !b.initialized(b.stack[n-2]) {
			return
		}
		p := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjProto), place2{what: memProto})
		b.pop()
		b.push(b.objectValue(b.guard(&value{op: oGuardNot, args: []*value{p}}, noteKind)))

	case OpGetLoc, OpGetLocChk:
		v := b.locals[in.a]
		if v == nil {
			b.fail("a variable without a value")
		}
		if in.op == OpGetLocChk && !b.initialized(v) {
			return
		}
		b.push(v)
	case OpPutLoc, OpPutLocChk, OpSetLoc:
		if in.op == OpPutLocChk {
			if v := b.locals[in.a]; v != nil && !b.initialized(v) {
				return
			}
		}
		v := b.pop()
		if in.op == OpSetLoc {
			b.push(v)
		}
		b.locals = slices.Clone(b.locals)
		b.locals[in.a] = v

	case OpGetClo, OpGetCloChk, OpGetCell, OpGetCellChk:
		cell, at := b.cell(in)
		v := b.loadValue(cell, nil, 0, 0, at, b.site().out)
		if (in.op == OpGetCloChk || in.op == OpGetCellChk) && !b.initialized(v) {
			return
		}
		b.push(v)
	case OpPutClo, OpPutCloChk, OpSetClo, OpPutCell, OpPutCellChk, OpSetCell:
		cell, at := b.cell(in)
		if in.op == OpPutCloChk || in.op == OpPutCellChk {
			w := b.load(&value{op: oLoadWord, rep: repWord}, cell, nil, 0, int64(offN), place2{at.what, at.key | 1<<40})
			b.guard(&value{op: oGuardNot, args: []*value{w}, imm: int64(kindUninit)}, noteKind)
		}
		v := b.pop()
		if in.op == OpSetClo || in.op == OpSetCell {
			b.push(v)
		}
		b.storeValue(cell, nil, 0, 0, at, v)

	case OpResolveGlobal:
		s := b.site()
		switch {
		case s.lex != nil:
			b.push(b.constant(Undefined))
		case len(s.accesses) == 1 && !s.odd:
			x := s.accesses[0]
			b.shaped(b.address(addressOf(x.holder), x.holder), x.shape)
			b.push(b.constant(Undefined))
		default:
			b.step(in)
		}
	case OpCheckGlobal:
		v := b.pop()
		if b.initialized(b.pop()) {
			b.push(v)
		}
	case OpGetGlobal, OpGetGlobalTypeof:
		b.getGlobal(in)
	case OpPutGlobal:
		s := b.site()
		switch {
		case s.lex != nil:
			at := b.address(addressOf(s.lex), s.lex)
			b.storeValue(at, nil, 0, int64(offLexV), place2{memLex, 0}, b.best(b.pop()))
		case len(s.accesses) == 1 && !s.odd:
			x := s.accesses[0]
			o := b.shaped(b.address(addressOf(x.holder), x.holder), x.shape)
			b.storeValue(b.slots(o), nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, b.best(b.pop()))
		default:
			b.step(in)
		}
	case OpGetField, OpGetField2:
		b.getField(in)
	case OpPutField:
		b.putField(in)
	case OpDefineField, OpPutPrivate, OpDefPrivate:
		b.putField(in)
	case OpGetPrivate, OpGetPrivate2:
		b.getPrivate(in)
	case OpGetElem, OpGetElem2:
		b.getElem(in)
	case OpPutElem:
		b.putElem(in)

	case OpAdd:
		if !b.concat() {
			b.arith(in, oAdd, oAddF)
		}
	case OpSub:
		b.arith(in, oSub, oSubF)
	case OpMul:
		b.arith(in, oMul, oMulF)
	case OpDiv:
		b.arith(in, oNone, oDivF)
	case OpMod:
		b.mod(in)
	case OpInc, OpDec:
		x := b.toNumber(b.stack[len(b.stack)-1])
		if x == nil {
			b.step(in)
			return
		}
		b.pop()
		d := int64(1)
		if in.op == OpDec {
			d = -1
		}
		b.push(b.add2(oAdd, oAddF, x, b.int(d)))
	case OpPlus, OpToNumeric:
		x := b.toNumber(b.stack[len(b.stack)-1])
		if x == nil {
			b.step(in)
			return
		}
		b.pop()
		b.push(x)
	case OpNeg:
		x := b.toNumber(b.stack[len(b.stack)-1])
		if x == nil {
			b.step(in)
			return
		}
		b.pop()
		switch {
		case x.op == oInt && x.imm != 0:
			x = b.int(-x.imm)
		case x.rep == repInt && b.site().notes&noteWide == 0:
			v := &value{op: oNeg, rep: repInt, args: []*value{x}, lo: -x.hi, hi: -x.lo}
			if x.lo <= 0 && x.hi >= 0 {
				v.cc, v.state, v.note = 1, b.stateNow(), noteWide
			}
			x = b.pure(v)
		default:
			x = b.pure(&value{op: oNegF, rep: repFloat, args: []*value{b.float(x)}})
		}
		b.push(x)
	case OpBitAnd, OpBitOr, OpBitXor, OpShl, OpSar, OpShr, OpBitNot:
		b.bitwise(in)

	case OpEq, OpNe, OpStrictEq, OpStrictNe, OpLt, OpLe, OpGt, OpGe:
		b.compare(in)
	case OpNot:
		v := b.truth(b.pop())
		b.push(b.not(v))
	case OpTypeof:
		b.typeof(in)

	case OpJmp:
		b.goTo(in.a)
	case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep:
		b.jump(in)
	case OpJmpNullish, OpJmpNotNullishKeep:
		b.jumpNullish(in)
	case OpReturn, OpReturnUndef:
		v := b.constant(Undefined)
		if in.op == OpReturn {
			v = b.pop()
		}
		b.ret(v)

	case OpCall:
		b.callOp(in)
	case OpNew:
		b.newOp(in)
	case OpObject, OpObjectLit:
		if b.unseen() || !b.literal(in) {
			b.step(in)
		}
	case OpRegExp:
		if b.unseen() || !b.regexp() {
			b.step(in)
		}
	case OpArray, OpArrayPush, OpClosure, OpInstanceof,
		OpDefineElem, OpTemplateObject, OpToPropKey, OpDeleteField, OpDeleteElem,
		OpPow, OpRequireObjectCoercible, OpArrayHole, OpBuiltin:
		b.step(in)
	case OpIn:
		b.in(in)
	case OpToString:
		if v := b.best(b.stack[len(b.stack)-1]); !v.isKind(KindString) && b.site().b != sawString || b.ofKind(v, KindString) == nil {
			b.step(in)
		}
	case OpToObject:
		if s := b.site(); b.unseen() || s.b != sawObject || b.object(b.stack[len(b.stack)-1]) == nil {
			b.step(in)
		}
	case OpCallable:
		p := b.object(b.stack[len(b.stack)-1])
		if p == nil {
			b.step(in)
			return
		}
		b.guard(&value{op: oGuardMask, args: []*value{p}, imm: int64(offObjFlags), aux: int64(objCallable)<<32 | int64(objCallable)}, noteShape)
	case OpToLength:
		if v := b.best(b.stack[len(b.stack)-1]); v.rep != repInt || v.lo < 0 {
			b.step(in)
		}
	case OpToPropKeyRef:
		// (a number is a key as it is, a string too)
		n := len(b.stack)
		if s := b.site(); b.unseen() || s.a != sawObject || !s.b.only(sawNumber) && s.b != sawString || b.object(b.stack[n-2]) == nil {
			b.step(in)
			return
		}
		if k := b.best(b.stack[n-1]); k.isNum() || k.isKind(KindString) {
			return
		} else if b.site().b == sawString {
			b.ofKind(k, KindString)
		} else {
			b.number(k, noteKind)
		}
	case OpArguments:
		if in.a == 1 {
			b.fail("has arguments that are its variables")
		}
		b.step(in)
	case OpArgCount:
		if b.fr.up != nil {
			b.push(b.int(int64(len(b.fr.args))))
			return
		}
		b.step(in)
	case OpRestArgs:
		if b.fr.up == nil {
			b.step(in)
			return
		}
		// (an array literal, whose values are the arguments)
		rest := b.fr.args[min(int(in.a), len(b.fr.args)):]
		if len(rest) > madeSlots {
			b.refuse("many arguments")
		}
		b.stack = slices.Concat(b.stack, rest)
		b.then, b.before = b.stack, nil
		lit := &instr{op: OpArray, a: int32(len(rest))}
		b.stepAs(lit, lit)
	case OpCalleeRaw, OpNewTargetRaw:
		switch {
		case b.fr.up == nil:
			b.step(in)
		case in.op == OpNewTargetRaw && b.fr.object == nil:
			b.push(b.constant(Undefined))
		default:
			b.push(b.objectValue(b.fr.fn))
		}
	case OpGetArg, OpNewCell, OpCopyCell, OpDeleteVar, OpThrowIfInit,
		OpCheckThisInit, OpSuperRef, OpGetSuper, OpGetSuper2, OpPutSuper, OpHasPrivate, OpPrivateSym, OpArraySpread, OpDefineMethod,
		OpDefineMethodE, OpSetProto, OpCopyDataProps, OpSetFuncName, OpSetHome, OpSetPrivateMethod, OpClass, OpSetFieldInit, OpApply, OpSuperCall,
		OpImportMeta, OpImportCall:
		b.step(in)
	case OpTry:
		if b.fr.up != nil {
			b.refuse(in.op.String())
		}
		b.add(&value{op: oTry, imm: int64(in.a), aux: int64(len(b.stack))})
	case OpGetIter, OpIterStep, OpIterRest, OpIterClose, OpIterCloseQ, OpForInStart, OpCheckObject:
		b.step(in)
	case OpEndTry:
		if b.fr.up != nil {
			b.refuse(in.op.String())
		}
		b.add(&value{op: oEndTry})
	case OpIterNext:
		b.iterNext(in)
	case OpListNext:
		b.listNext(in)
	case OpCallSpread:
		b.callSpread(in)
	case OpUnpack:
		b.unpack(in)
	case OpUnpackable:
		if s := b.site(); b.unseen() {
			b.giveUp(noteReached)
		} else if s.notes&noteShape != 0 {
			b.stepJump(in, in.b)
		} else {
			b.plain(b.state0)
		}
	case OpForInNext, OpIterResult:
		b.stepJump(in, in.b)
	case OpFieldInit:
		if b.fieldInit(in) {
			return
		}
		b.stepJump(in, in.a)
	case OpThrow, OpThrowError, OpThrowConst:
		b.giveUp(0)
	default:
		if b.unseen() {
			b.giveUp(noteReached)
			return
		}
		b.fail("does " + in.op.String())
	}
}

// unseen says that the instruction was not performed so far.
func (b *builder) unseen() bool { return b.site().n == 0 && b.site().notes&noteReached == 0 }

// this returns the function's this.
func (b *builder) this() *value {
	if b.fr.up != nil {
		return b.best(b.fr.this)
	}
	hint := b.job.start[len(b.job.start)-1]
	return b.loadValue(b.frame, nil, 0, int64(offFrameThis), place2{}, hint)
}

// initialized has the code go on only if v is not in its temporal dead zone.
// If it always is there is no more code.
func (b *builder) initialized(v *value) bool {
	v = b.best(v)
	if k, ok := v.kind(); ok {
		if k == kindUninit {
			b.giveUp(0)
			return false
		}
		return true
	}
	b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindUninit)}, noteKind)
	return true
}

// ofClosure loads the pointer that the closure which runs has at off.
func (b *builder) ofClosure(off int32) *value {
	at, from := b.fr.fn, int64(offObjClosure)
	if b.fr.up == nil {
		at, from = b.load(&value{op: oLoadPtr, rep: repPtr}, b.frame, nil, 0, int64(offFrameClo), place2{}), 0
	}
	return b.load(&value{op: oLoadPtr, rep: repPtr}, at, nil, 0, from+int64(off), place2{})
}

// cell returns the address of the Cell that in is about.
func (b *builder) cell(in *instr) (*value, place2) {
	ptr := func(base *value, off int64, at place2) *value {
		return b.load(&value{op: oLoadPtr, rep: repPtr}, base, nil, 0, off, at)
	}
	switch in.op {
	case OpGetCell, OpGetCellChk, OpPutCell, OpPutCellChk, OpSetCell:
		if b.fr.up != nil {
			b.refuse("cells")
		}
		cells := ptr(b.frame, int64(offFrameCells), place2{})
		return ptr(cells, int64(in.a)*int64(ptrSize), place2{what: memOwn}), place2{memCell, 0}
	}
	return ptr(b.ofClosure(offCloCells), int64(in.a)*int64(ptrSize), place2{}), place2{memCell, 0}
}

func (b *builder) getGlobal(in *instr) {
	s := b.site()
	switch {
	case s.lex != nil:
		b.keep = append(b.keep, s.lex)
		if s.lexConst {
			b.push(b.constant(s.lexV))
			return
		}
		at := b.address(addressOf(s.lex), nil)
		v := b.loadValue(at, nil, 0, int64(offLexV), place2{memLex, 0}, s.out)
		if b.initialized(v) {
			b.push(v)
		}
	case len(s.accesses) == 1 && !s.odd:
		x := s.accesses[0]
		o := b.shaped(b.address(addressOf(x.holder), x.holder), x.shape)
		slots := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjSlots), place2{what: memSlots})
		v := b.loadValue(slots, nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, s.out)
		b.notLazy(v)
		b.push(v)
	case b.unseen():
		b.giveUp(noteReached)
	default:
		b.step(in)
	}
}

// notLazy has the code go on only if the property v is there already.
func (b *builder) notLazy(v *value) {
	if _, ok := v.kind(); !ok {
		b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindLazy)}, noteKind)
	}
}

// ---------------------------------------------------------------------------
// properties

func (b *builder) getField(in *instr) {
	s := b.site()
	top := b.best(b.stack[len(b.stack)-1])
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	put := func(v *value) {
		if in.op == OpGetField {
			b.pop()
		}
		b.push(v)
	}
	if Atom(in.a) == atomLength {
		if v := b.length(top, s); v != nil {
			put(v)
			return
		}
	}
	if v := b.mapSize(top, s); v != nil {
		put(v)
		return
	}
	if t, o := b.accessor(top, s); t != nil {
		base := len(b.stack)
		if in.op == OpGetField {
			base--
		}
		if in.c != 0 {
			o = b.stack[base-1]
		}
		if b.inline(t, base, o, b.objectValue(b.address(addressOf(t.fn), t.fn)), nil, false) {
			return
		}
		b.stack = b.then
	}
	if len(s.accesses) == 0 || s.odd || slices.ContainsFunc(s.accesses, func(x access) bool { return x.getter != noGetter }) {
		b.step(in)
		return
	}
	if x := &s.accesses[0]; x.shape == primitiveShape && len(s.accesses) == 1 {
		p := b.ofKind(top, KindString)
		if p == nil {
			b.step(in)
			return
		}
		put(b.inherited(x, s, b.state0))
		return
	}
	o := b.object(top)
	if o == nil || slices.ContainsFunc(s.accesses, func(x access) bool { return x.shape == primitiveShape }) {
		b.step(in)
		return
	}
	b.eachShape(o, s.accesses, func(x *access, o *value) {
		if x.holder == nil {
			v := b.loadValue(b.slots(o), nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, s.out)
			b.notLazy(v)
			put(v)
			return
		}
		b.keep = append(b.keep, x.proto)
		b.memIs(o, offObjProto, 64, addressOf(x.proto), place2{what: memProto}, noteShape)
		put(b.inherited(x, s, o))
	})
}

// accessor has the code go on only if the object v has the accessor that s
// accesses, and returns what is known of the call of its function.
func (b *builder) accessor(v *value, s *feedback) (call *feedback, o *value) {
	if len(s.accesses) != 1 || s.odd || s.accesses[0].calls == nil || b.job.refused[callSite{b.fr.inst, b.pc}] != "" {
		return nil, nil
	}
	p := b.object(v)
	if p == nil {
		return nil, nil
	}
	x := &s.accesses[0]
	b.keep = append(b.keep, x.proto, x.calls)
	b.memIs(b.shaped(p, x.shape), offObjProto, 64, addressOf(x.proto), place2{what: memProto}, noteShape)
	as := b.chain(x)
	slots := b.load(&value{op: oLoadPtr, rep: repPtr, dep: as}, b.address(addressOf(x.holder), x.holder), nil, 0, int64(offObjSlots), place2{what: memSlots})
	a := b.load(&value{op: oLoadObj, rep: repPtr, cc: uint8(kindAccessor), state: b.stateNow(), note: noteShape}, slots, nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)})
	b.guard(&value{op: oGuardPtr, args: []*value{a}, imm: int64(uintptr(unsafe.Pointer(x.calls.at)))}, noteShape)
	return &feedback{n: s.n, out: s.out, fn: x.calls.fn, clo: x.calls.clo}, b.objectValue(p)
}

// slots returns where the object o has its properties.
func (b *builder) slots(o *value) *value {
	return b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjSlots), place2{what: memSlots})
}

// eachShape compiles what do does for each of the shapes that o has had, of
// which it is told which it is. They have to leave as many operands.
func (b *builder) eachShape(o *value, xs []access, do func(x *access, o *value)) {
	// A later iteration can have seen a property that the first one
	// still has to add. Never apply an access for another shape to
	// the fields of a known object, even after an impossible guard.
	if x := b.facts.fresh[o.plain()]; x != nil {
		for i := range xs {
			if xs[i].shape == x.shape {
				do(&xs[i], o)
				return
			}
		}
		b.giveUp(noteShape)
		return
	}

	key := func(x *access) memKey2 { return memKey2{place2{memShape, addressOf(x.shape)}, o.plain(), nil, 0} }
	for i := range xs {
		if at := b.facts.mem[key(&xs[i])]; at != nil { // (it is known)
			do(&xs[i], at)
			return
		}
	}
	if len(xs) == 1 {
		do(&xs[0], b.shaped(o, xs[0].shape))
		return
	}
	shape := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjShape), place2{what: memShape})
	var ends []edge
	arm := func(x *access, o *value) {
		if do(x, o); b.cur != nil {
			ends = append(ends, b.edge())
			b.cur = nil
		}
	}
	var from func(i int)
	from = func(i int) {
		x := &xs[i]
		if i == len(xs)-1 {
			arm(x, b.shaped(o, x.shape))
			return
		}
		b.branch(b.cond(oSame, uint8(masm.EQ), shape, b.address(addressOf(x.shape), x.shape)), func() {
			at := b.add(&value{op: oGuardShape, args: []*value{o}, imm: addressOf(x.shape), rep: repPtr, at: key(x).place2}) // (which it is here)
			b.remember(key(x), at)
			arm(x, at)
		}, func() { from(i + 1) })
	}
	from(0)
	b.join(ends)
}

// join has the code go on after ends, which are the ways to perform the
// instruction at pc.
func (b *builder) join(ends []edge) {
	if len(ends) > 0 {
		pc := b.pc
		b.enter(b.merge(ends, pc+1))
		b.pc = pc // (which is what comes next)
	}
}

// fork performs the instruction at pc in one of two ways.
func (b *builder) fork(cond *value, yes, no func()) {
	var ends []edge
	arm := func(do func()) func() {
		return func() {
			if do(); b.cur != nil {
				ends = append(ends, b.edge())
				b.cur = nil
			}
		}
	}
	b.branch(cond, arm(yes), arm(no))
	b.join(ends)
}

// inherited returns the property that x says the prototype chain has.
func (b *builder) inherited(x *access, s *feedback, o *value) *value {
	as := b.chain(x)
	if x.holder == absent {
		return b.constant(Undefined)
	}
	h := b.address(addressOf(x.holder), x.holder)
	slots := b.load(&value{op: oLoadPtr, rep: repPtr, dep: as}, h, nil, 0, int64(offObjSlots), place2{what: memSlots})
	v := b.loadValue(slots, nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, s.out)
	b.notLazy(v)
	if _, ok := v.kind(); !ok && x.chain != nil {
		b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindAccessor)}, noteKind) // (shapes don't say)
	}
	return v
}

// chain has the code go on only if the prototypes that x is about are as they
// were, and returns what that depends on.
func (b *builder) chain(x *access) *value {
	if x.own {
		return b.shaped(b.address(addressOf(x.holder), x.holder), x.shape)
	}
	if x.chain == nil {
		return b.memIs(b.state0, offProtoEpoch, 32, int64(x.epoch), place2{what: memEpoch}, noteShape)
	}
	var as *value
	for i, l := range x.chain {
		as = b.shaped(b.address(addressOf(l.o), l.o), l.s)
		if next := l.o; next != x.holder {
			var next int64
			if i+1 < len(x.chain) {
				next = addressOf(x.chain[i+1].o)
			}
			as = b.memIs(as, offObjProto, 64, next, place2{what: memProto}, noteShape)
		}
	}
	return as
}

func (b *builder) stringLen(s *value) *value {
	return b.load(&value{op: oLoad32, rep: repInt, hi: math.MaxInt32}, s, nil, 0, int64(offStringN), place2{})
}

// length returns the length of v, if that is what it had one of so far.
func (b *builder) length(v *value, s *feedback) *value {
	lengthOf := func(base *value, off int32, at place2) *value {
		return b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, base, nil, 0, int64(off), at)
	}
	switch {
	case v.isKind(KindString) || s.b == sawString:
		if p := b.ofKind(v, KindString); p != nil {
			return b.stringLen(p)
		}
	case s.elems == elemArray:
		if o := b.object(v); o != nil {
			return lengthOf(b.fastArray(o), offObjArr+ptrSize, place2{what: memArray})
		}
	case s.elems == elemTyped:
		if len(s.accesses) != 1 || s.odd || s.accesses[0].getter != lengthGetter {
			return nil
		}
		if o := b.object(v); o != nil {
			// (a getter that its prototypes have)
			x := &s.accesses[0]
			o = b.memIs(b.shaped(o, x.shape), offObjClass, 8, int64(classTypedArray), place2{}, noteShape)
			b.keep = append(b.keep, x.proto)
			b.memIs(o, offObjProto, 64, addressOf(x.proto), place2{what: memProto}, noteShape)
			b.chain(x)
			b.typedData(o)
			n := lengthOf(o, offTypedPlain, place2{what: memData})
			return b.inRange(n, 1, math.MaxInt32, noteShape)
		}
	}
	return nil
}

func (b *builder) putField(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	private := in.op == OpPutPrivate || in.op == OpDefPrivate
	method := in.op == OpDefPrivate && in.a != 0 // (or an accessor: the name has it)
	at, left, name := n-2, n-2, n-2
	if in.op == OpDefineField {
		left++
	} else if method {
		left, name = n-1, n-1
	} else if private {
		if at--; in.op == OpPutPrivate {
			left--
		}
	}
	if in.op == OpPutField {
		if t, o := b.accessor(b.stack[n-2], s); t != nil {
			if b.inline(t, n-2, o, b.objectValue(b.address(addressOf(t.fn), t.fn)), []*value{b.best(b.stack[n-1])}, false) {
				if b.cur != nil {
					b.pop()
				}
				return
			}
			b.stack = b.then
		}
	}
	// An ordinary literal can be made with room for properties that
	// follow it. Its original capacity need not force a slow store.
	literal := false
	if s.full {
		if p := b.best(b.stack[at]).made(); p != nil && b.facts.fresh[p] != nil {
			literal = p.object.inst == nil && p.object.regexp == nil
		}
	}
	if len(s.accesses) == 0 || s.odd ||
		slices.ContainsFunc(s.accesses, func(x access) bool {
			full := s.full && (!literal || x.idx >= madeSlots)
			return x.holder != nil || x.next != nil && (full || s.notes&noteIndex != 0) || x.next == nil && in.op == OpDefineField
		}) {
		b.step(in)
		return
	}
	o := b.object(b.stack[at])
	if o == nil || private && !b.privateName(b.stack[name], s) {
		b.step(in)
		return
	}
	b.eachShape(o, s.accesses, func(x *access, o *value) {
		v := b.best(b.stack[n-1])
		if method {
			v = b.loadValue(b.ofKind(v, KindSymbol), nil, 0, int64(offSymbolMember), place2{}, 0)
		}
		if x.next == nil {
			b.storeValue(b.slots(o), nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, v)
		} else {
			b.addSlot(o, x, v)
		}
		b.stack = b.stack[:left]
	})
}

// addSlot gives the object o, which has the shape for that, a property as x
// says.
func (b *builder) addSlot(o *value, x *access, v *value) {
	b.keep = append(b.keep, x.proto, x.next)
	b.memIs(o, offObjProto, 64, addressOf(x.proto), place2{what: memProto}, noteShape)
	b.chain(x)
	flags := memKey2{place2{what: memProto}, o.plain(), nil, int64(offObjFlags)}
	if b.facts.mem[flags] == nil {
		b.remember(flags, b.add(&value{op: oGuardMask, args: []*value{o}, imm: int64(offObjFlags), aux: int64(objExtensible|objIsProto)<<32 | int64(objExtensible),
			rep: repPtr, at: flags.place2, state: b.stateNow(), note: noteShape}))
	}
	b.add(&value{op: oGuardRoom, args: []*value{o}, imm: int64(offObjSlots + 2*ptrSize), aux: int64(x.idx), rep: repPtr, at: place2{what: memSlots}, state: b.stateNow(), note: noteIndex})
	b.add(&value{op: oAddSlot, args: append([]*value{o}, b.parts(v)...), imm: addressOf(x.next), aux: int64(x.idx)})
	b.kill(kills{shapes: map[int64]bool{0: true, addressOf(x.shape): true}}, nil)
	if p := o.plain(); b.facts.fresh[p] != nil {
		if m := p.object; m.inst == nil && m.regexp == nil && x.idx < madeSlots {
			m.room = max(m.room, int(x.idx)+1)
		}
		// (which kill does not touch)
		delete(b.facts.mem, memKey2{place2{memShape, addressOf(x.shape)}, p, nil, 0})
		delete(b.facts.mem, memKey2{place2{what: memShape}, p, nil, int64(offObjShape)})
		b.setFresh(p, &freshObject{shape: x.next, vals: append(slices.Clone(b.facts.fresh[p].vals), v)})
	}
	b.remember(memKey2{place2{memShape, addressOf(x.next)}, o.plain(), nil, 0}, o)
	b.remember(memKey2{place2{memSlot, int64(x.idx)}, b.slots(o).plain(), nil, int64(x.idx) * int64(valSize)}, v)
}

// privateName has the code go on only if v is the private name that s has
// seen.
func (b *builder) privateName(v *value, s *feedback) bool {
	name := s.accesses[0].atom
	if name == 0 || slices.ContainsFunc(s.accesses, func(x access) bool { return x.atom != name }) {
		return false
	}
	p := b.ofKind(v, KindSymbol)
	if p == nil {
		return false
	}
	b.memIs(p, offSymbolAtom, 32, int64(int32(name)), place2{}, noteShape)
	return true
}

// getPrivate compiles OpGetPrivate and OpGetPrivate2.
func (b *builder) getPrivate(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	var o *value
	if len(s.accesses) > 0 && !s.odd && !slices.ContainsFunc(s.accesses, func(x access) bool { return x.holder != nil || x.next != nil }) {
		o = b.object(b.stack[n-2])
	}
	if o == nil || !b.privateName(b.stack[n-1], s) {
		b.step(in)
		return
	}
	b.eachShape(o, s.accesses, func(x *access, o *value) {
		v := b.loadValue(b.slots(o), nil, 0, int64(x.idx)*int64(valSize), place2{memSlot, int64(x.idx)}, s.out)
		if b.stack = b.stack[:n-2]; in.op == OpGetPrivate2 {
			b.stack = b.stack[:n-1]
		}
		b.push(v)
	})
}

// ---------------------------------------------------------------------------
// elements

// fastArray returns the object o, which is expected to be an array whose
// elements are in arr.
func (b *builder) fastArray(o *value) *value {
	k := memKey2{place2{what: memArrayFlags}, o.plain(), nil, int64(offObjFlags)}
	if x := b.facts.mem[k]; x != nil {
		return x
	}
	v := &value{op: oGuardMask, args: []*value{o}, imm: int64(offObjFlags), aux: int64(objFastArray|objExotic)<<32 | int64(objFastArray),
		rep: repPtr, at: k.place2, state: b.stateNow(), note: noteShape}
	b.add(v)
	b.remember(k, v)
	return v
}

// typedArray returns the object o, which is expected to be a typed array of
// that kind.
func (b *builder) typedArray(o *value, kind taKind) *value {
	o = b.memIs(o, offObjClass, 8, int64(classTypedArray), place2{}, noteShape)
	return b.memIs(o, offTyped, 8, int64(kind), place2{}, noteShape)
}

// index returns v as the index of an element, which is expected to be less
// than n.
func (b *builder) index(v, n *value) *value {
	i := b.number(v, noteKind)
	if i == nil {
		return nil
	}
	i = b.toInt(i, false, noteIndex)
	if i.op == oInt && n.op == oInt && i.imm >= 0 && i.imm < n.imm {
		return i
	}
	g := b.guard(&value{op: oGuardIndex, args: []*value{i, n}}, noteIndex)
	g.lo, g.hi = max(i.lo, 0), min(i.hi, math.MaxInt32)
	if g.lo > g.hi {
		g.hi = g.lo
	}
	return g
}

// typedData returns where the buffer of the typed array o has its data.
func (b *builder) typedData(o *value) *value {
	store := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offTypedStore), place2{what: memData})
	data := b.load(&value{op: oLoadPtr, rep: repPtr}, store, nil, 0, int64(offBufferData), place2{what: memData})
	// (there is none if it is detached)
	return b.guard(&value{op: oGuardNot, args: []*value{data}}, noteIndex)
}

// typedIndex returns element i as an index from the start of the buffer.
func (b *builder) typedIndex(o, i *value, s *feedback) (*value, uint8) {
	shift := uint8(bits.TrailingZeros(uint(taSizes[s.array])))
	if !s.offset {
		b.memIs(o, offTypedOffset, 64, 0, place2{what: memData}, noteIndex)
		return i, shift
	}
	at := b.load(&value{op: oLoadInt, rep: repInt, hi: 1 << 40}, o, nil, 0, int64(offTypedOffset), place2{what: memData})
	if shift > 0 {
		i = b.pure(&value{op: oMul, rep: repInt, args: []*value{i, b.int(1 << shift)}, lo: i.lo << shift, hi: i.hi << shift})
	}
	return b.pure(&value{op: oAdd, rep: repInt, args: []*value{i, at}, lo: i.lo, hi: i.hi + at.hi}), 0
}

func (b *builder) getElem(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	of, key := b.best(b.stack[n-2]), b.best(b.stack[n-1])
	put := func(v *value) {
		b.pop()
		if in.op == OpGetElem {
			b.pop()
		}
		b.push(v)
	}
	if s.b&^sawNumber != 0 {
		b.step(in)
		return
	}
	switch s.elems {
	case elemArray:
		o := b.object(of)
		if o == nil {
			break
		}
		o = b.fastArray(o)
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
		i := b.index(key, size)
		if i == nil {
			break
		}
		at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
		v := b.loadValue(at, i, 4, 0, place2{what: memItem}, s.out)
		if _, ok := v.kind(); !ok {
			b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindEmpty)}, noteIndex)
		}
		put(v)
		return
	case elemTyped:
		o := b.object(of)
		if o == nil || !s.array.compiled() {
			break
		}
		o = b.typedArray(o, s.array)
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offTypedPlain), place2{what: memData})
		i := b.index(key, size)
		if i == nil {
			break
		}
		data := b.typedData(o)
		i, shift := b.typedIndex(o, i, s)
		put(b.typedLoad(data, i, shift, s.array))
		return
	case elemString:
		p := b.ofKind(of, KindString)
		if p == nil || s.notes&noteIndex != 0 {
			break
		}
		if i := b.index(key, b.stringLen(p)); i != nil {
			put(b.charString(b.stringItem(p, i)))
			return
		}
	}
	b.step(in)
}

// stringItem returns the UTF-16 unit i, which there is, of the string p.
func (b *builder) stringItem(p, i *value) *value {
	return b.pure(&value{op: oStringItem, rep: repInt, args: []*value{p, i}, hi: math.MaxUint16, state: b.stateNow(), note: noteKind})
}

// charString returns the string of one unit, which is expected to be one of
// those that Runtime.charStrings has.
func (b *builder) charString(unit *value) *value {
	unit = b.inRange(unit, 0, int64(len(Runtime{}.charStrings))-1, noteIndex)
	p := b.load(&value{op: oLoadPtr, rep: repPtr}, b.state0, unit, 3, int64(offCharStrings), place2{})
	return b.pair(b.wordConst(int64(KindString)), p, sawString)
}

// in compiles key in object, for an element of an array that is there.
func (b *builder) in(in *instr) {
	s := b.site()
	n := len(b.stack)
	key, of := b.best(b.stack[n-2]), b.best(b.stack[n-1])
	if !b.unseen() && s.elems == elemArray && s.a.only(sawNumber) && s.notes&noteIndex == 0 {
		if o := b.object(of); o != nil {
			o = b.fastArray(o)
			size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
			if i := b.index(key, size); i != nil {
				at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
				w := b.load(&value{op: oLoadWord, rep: repWord}, at, i, 4, int64(offN), place2{what: memItem})
				b.guard(&value{op: oGuardNot, args: []*value{w}, imm: int64(kindEmpty)}, noteIndex)
				b.pop()
				b.pop()
				b.push(b.boolean(true))
				return
			}
		}
	}
	b.step(in)
}

func (b *builder) typedLoad(data, i *value, shift uint8, kind taKind) *value {
	x := map[taKind]*value{
		taInt8:   {op: oLoad8S, rep: repInt, lo: math.MinInt8, hi: math.MaxInt8},
		taUint8:  {op: oLoad8, rep: repInt, hi: math.MaxUint8},
		taUint8C: {op: oLoad8, rep: repInt, hi: math.MaxUint8},
		taInt16:  {op: oLoad16S, rep: repInt, lo: math.MinInt16, hi: math.MaxInt16},
		taUint16: {op: oLoad16, rep: repInt, hi: math.MaxUint16},
		taInt32:  {op: oLoad32S, rep: repInt, lo: math.MinInt32, hi: math.MaxInt32},
		taUint32: {op: oLoad32, rep: repInt, hi: math.MaxUint32},
	}[kind]
	at := place2{memTyped, int64(kind)}
	if x == nil {
		x = &value{op: oLoadF32, rep: repFloat}
		if kind == taFloat64 {
			x.op = oLoadF64
		}
		v := b.load(x, data, i, shift, 0, at)
		if kind == taFloat64 {
			v = b.pure(&value{op: oNoNaN, rep: repFloat, args: []*value{v}})
		}
		return v
	}
	return b.load(x, data, i, shift, 0, at)
}

// extensible returns the object o, which is expected to be an array that can
// have more elements, all of them in arr.
func (b *builder) extensible(o *value) *value {
	k := memKey2{place2{what: memArrayFlags, key: 1}, o.plain(), nil, int64(offObjFlags)}
	if b.facts.mem[k] != nil {
		return o
	}
	const has, not = objFastArray | objExtensible, objExotic | objLengthReadonly
	o = b.memIs(o, offObjClass, 8, int64(classArray), place2{}, noteShape)
	v := b.guard(&value{op: oGuardMask, args: []*value{o}, imm: int64(offObjFlags), aux: int64(has|not)<<32 | int64(has), at: k.place2}, noteShape)
	b.remember(k, v)
	b.remember(memKey2{place2{what: memArrayFlags}, o.plain(), nil, int64(offObjFlags)}, v)
	return v
}

// bare has the code go on only if what has the prototype p inherits no
// elements.
func (b *builder) bare(p *value) {
	k := memKey2{place2{what: memBare}, p.plain(), nil, 0}
	if b.facts.mem[k] == nil {
		v := &value{op: oGuardBare, args: []*value{p}, rep: repPtr, at: k.place2, state: b.stateNow(), note: noteShape}
		b.add(v)
		b.remember(k, v)
	}
}

// plain has the code go on only if iterating o is as it is for arrays by
// default, or any array for b.state0.
func (b *builder) plain(o *value) {
	k := memKey2{place2{what: memPlain}, o.plain(), nil, 0}
	if b.facts.mem[k] == nil {
		v := &value{op: oGuardPlain, args: []*value{o}, rep: repPtr, at: k.place2, state: b.stateNow(), note: noteShape}
		b.add(v)
		b.remember(k, v)
	}
}

// unpack compiles OpUnpack for arrays that have an element for every variable.
func (b *builder) unpack(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	var o *value
	if in.c == 0 && s.elems == elemArray && s.notes&(noteShape|noteIndex) == 0 {
		o = b.object(b.stack[len(b.stack)-1])
	}
	if o == nil {
		b.stepJump(in, in.b)
		return
	}
	b.plain(o)
	vals := b.elements(o, int(in.a), math.MaxInt32)
	b.pop()
	for _, v := range slices.Backward(vals) {
		b.push(v)
	}
}

// elements returns the first n elements of the object o, which is expected to
// be an array of at most most, all there.
func (b *builder) elements(o *value, n int, most int64) []*value {
	s := b.site()
	o = b.fastArray(o)
	size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
	// (none of what follows can be in front of this, which has no other use)
	b.dep = b.inRange(size, int64(n), most, noteIndex)
	at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
	vals := make([]*value, n)
	for i := range vals {
		hint := s.out
		if i < len(s.parts) {
			hint = s.parts[i]
		}
		v := b.loadValue(at, nil, 0, int64(i)*int64(valSize), place2{what: memItem}, hint)
		if _, ok := v.kind(); !ok {
			b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindEmpty)}, noteIndex)
		}
		vals[i] = v
	}
	b.dep = nil
	return vals
}

// callSpread compiles OpCallSpread. A function that is called with as many
// elements each time gets them in place.
func (b *builder) callSpread(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	base := n - int(in.a) - 3
	if in.c == spreadCall && !s.other && s.clo != nil && s.elems == elemArray && s.count <= spreadRoom && s.notes&(noteShape|noteIndex) == 0 && b.canInline(s, false) {
		if o := b.object(b.stack[n-1]); o != nil {
			this, fn, args := b.stack[base], b.best(b.stack[base+1]), slices.Clone(b.stack[base+2:n-1])
			b.plain(o)
			if b.inline(s, base, this, fn, append(args, b.elements(o, int(s.count), int64(s.count))...), true) {
				return
			}
			b.stack = b.then
		}
	}
	b.step(in)
}

// mapOf returns the orderedMap of the object o, which is expected to be of that
// class.
func (b *builder) mapOf(o *value, class classID) *value {
	o = b.memIs(o, offObjClass, 8, int64(class), place2{}, noteShape)
	x := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjExt), place2{})
	return b.load(&value{op: oLoadPtr, rep: repPtr}, x, nil, 0, int64(offExtData), place2{})
}

// mapSize returns the size of the object v, which it has from the getter of Map
// or Set.
func (b *builder) mapSize(v *value, s *feedback) *value {
	if len(s.accesses) != 1 || s.odd || s.accesses[0].getter < mapSizeGetter {
		return nil
	}
	o := b.object(v)
	if o == nil {
		return nil
	}
	x, class := &s.accesses[0], classMap
	if x.getter == setSizeGetter {
		class = classSet
	}
	o = b.shaped(o, x.shape)
	b.keep = append(b.keep, x.proto)
	b.memIs(o, offObjProto, 64, addressOf(x.proto), place2{what: memProto}, noteShape)
	b.chain(x)
	return b.load(&value{op: oLoad32, rep: repInt, hi: math.MaxInt32}, b.mapOf(o, class), nil, 0, int64(offMapSize), place2{what: memMap, key: 2})
}

// collection is what the function id of a Map or Set returns for o.
func (b *builder) collection(id intrinsic, s *feedback, o, this *value, args []*value) *value {
	class := classMap
	if id >= intrSetHas {
		class = classSet
	}
	m := b.mapOf(o, class)
	key := b.best(args[0])
	put := func(i int64, v *value) *value { // an argument to where the stubs expect it
		if v.isNum() {
			b.add(&value{op: oScratch, args: []*value{b.float(v)}, imm: 2*i + int64(offN/8)})
			b.add(&value{op: oScratch, args: []*value{b.null()}, imm: 2*i + int64(offP/8)})
			return b.null()
		}
		p := b.ptr(v)
		b.add(&value{op: oScratch, args: []*value{b.word(v)}, imm: 2*i + int64(offN/8)})
		b.add(&value{op: oScratch, args: []*value{p}, imm: 2*i + int64(offP/8)})
		return p
	}
	changed := kills{kinds: 1<<memMap | 1<<memIter}
	switch id {
	case intrMapDelete, intrSetDelete:
		p := put(0, key)
		was := b.add(&value{op: oDelete, rep: repBool, args: []*value{m, p}})
		b.kill(changed, nil)
		return was
	case intrMapSet, intrSetAdd:
		x := &value{op: oPut, args: []*value{m, put(0, key)}}
		if id == intrMapSet {
			x.args = append(x.args, put(1, b.best(args[1])))
		} else {
			x.cc = 1
		}
		b.add(x)
		b.kill(changed, nil)
		return this
	}
	found := memKey2{place2{what: memMap}, m.plain(), key.plain(), 0}
	e := b.facts.mem[found]
	if e == nil {
		p := put(0, key)
		e = b.add(&value{op: oFind, rep: repPtr, args: []*value{m, p}})
		b.remember(found, e)
	}
	if id == intrMapGet {
		return b.loadValue(e, nil, 0, int64(offEntryValue), place2{what: memMap, key: 1}, s.out)
	}
	return b.cond(oSame, uint8(masm.NE), e, b.address(int64(uintptr(unsafe.Pointer(&mapNone))), nil))
}

// addElem adds v to the array o (see extensible), which has size elements,
// and returns how many there are then.
func (b *builder) addElem(o, size, v *value) *value {
	b.add(&value{op: oRoom, args: []*value{o}})
	b.kill(killKinds(memArray), func(k memKey2) bool { return k.off != int64(offObjArr) })
	at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
	b.storeValue(at, size, 4, 0, place2{what: memItem}, v)
	n := b.addInts(oAdd, size, b.int(1), size.lo+1, size.hi+1)
	b.setLength(o, n)
	return n
}

// setLength has the array o have n elements in arr.
func (b *builder) setLength(o, n *value) {
	b.add(&value{op: oStoreInt, cc: 1, args: []*value{o, n}, imm: int64(offObjArr + ptrSize), at: place2{what: memArray}})
	b.kill(killKinds(memArray), func(k memKey2) bool { return k.off != int64(offObjArr+ptrSize) })
	b.remember(memKey2{place2{what: memArray}, o.plain(), nil, int64(offObjArr + ptrSize)}, n)
}

func (b *builder) putElem(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	of, key, v := b.best(b.stack[n-3]), b.best(b.stack[n-2]), b.best(b.stack[n-1])
	done := func() { b.pop(); b.pop(); b.pop() }
	if s.a&^sawNumber != 0 && !key.isNum() {
		b.step(in)
		return
	}
	define := in.c != 0
	adds := s.elems & (elemHole | elemNew)
	switch s.elems &^ (elemHeld | adds) {
	case elemArray:
		o := b.object(of)
		if o == nil || s.notes&noteIndex != 0 && adds&elemNew != 0 {
			break
		}
		if s.notes&noteIndex != 0 {
			adds |= elemHole
		}
		if define || adds != 0 {
			o = b.extensible(o)
		}
		o = b.fastArray(o)
		if !define && adds != 0 {
			b.bare(b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjProto), place2{what: memProto}))
		}
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
		held := func(key *value) bool {
			i := b.index(key, size)
			if i == nil {
				return false
			}
			at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
			if !define && adds == 0 && b.facts.mem[memKey2{place2{what: memItem}, at.plain(), i.plain(), 0}] == nil {
				w := &value{op: oLoadWord, rep: repWord}
				b.loadTo(w, at, i, 4, int64(offN), place2{what: memItem})
				b.add(w)
				b.guard(&value{op: oGuardNot, args: []*value{w}, imm: int64(kindEmpty)}, noteIndex)
			}
			done()
			b.storeValue(at, i, 4, 0, place2{what: memItem}, v)
			return true
		}
		if adds&elemNew == 0 {
			if held(key) {
				return
			}
			break
		}
		i := b.number(key, noteKind)
		if i == nil {
			break
		}
		i = b.toInt(i, false, noteIndex)
		add := func() {
			done()
			b.addElem(o, size, v)
		}
		if i.plain() == size.plain() {
			add()
			return
		}
		b.fork(b.cond(oLess, uint8(masm.EQ), i, size), add, func() {
			if s.elems&(elemHeld|elemHole) == 0 {
				b.giveUp(noteIndex)
				return
			}
			held(i)
		})
		return
	case elemTyped:
		o := b.object(of)
		if o == nil || !s.array.compiled() {
			break
		}
		o = b.typedArray(o, s.array)
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offTypedPlain), place2{what: memData})
		i := b.index(key, size)
		if i == nil {
			break
		}
		x := b.toNumber(v)
		if x == nil {
			break
		}
		data := b.typedData(o)
		i, shift := b.typedIndex(o, i, s)
		done()
		b.typedStore(data, i, shift, s.array, x)
		return
	}
	b.step(in)
}

func (b *builder) typedStore(data, i *value, shift uint8, kind taKind, x *value) {
	st := &value{}
	switch kind {
	case taFloat32:
		st.op, x = oStoreF32, b.float(x)
	case taFloat64:
		st.op, x = oStoreF64, b.float(x)
	default:
		if kind == taUint8C {
			x = b.clamped(x)
		} else {
			x = b.int32Of(x)
		}
		st.op = map[int]oop{1: oStore8, 2: oStore16, 4: oStore32}[taSizes[kind]]
	}
	at := place2{memTyped, int64(kind)}
	b.loadTo(st, data, i, shift, 0, at)
	st.cc = uint8(len(st.args))
	st.args = append(st.args, x)
	b.add(st)
	b.kill(killKinds(memTyped), nil)
}

// clamped returns the number x as a Uint8ClampedArray has it.
func (b *builder) clamped(x *value) *value {
	if x.rep == repInt {
		if x.lo < 0 {
			x = b.pure(&value{op: oMax, rep: repInt, args: []*value{x, b.int(0)}, hi: max(x.hi, 0)})
		}
		if x.hi > 255 {
			x = b.pure(&value{op: oMin, rep: repInt, args: []*value{x, b.int(255)}, lo: x.lo, hi: 255})
		}
		return x
	}
	return b.pure(&value{op: oTrunc, cc: 1, rep: repInt, args: []*value{x}, hi: 255})
}

// ---------------------------------------------------------------------------
// numbers

// two returns the two operands as numbers, or false.
func (b *builder) two() (x, y *value, ok bool) {
	n := len(b.stack)
	s := b.site()
	p, q := b.best(b.stack[n-2]), b.best(b.stack[n-1])
	if s.n > 0 && (!p.isNum() && s.a&(sawString|sawObject|sawOther) != 0 || !q.isNum() && s.b&(sawString|sawObject|sawOther) != 0) {
		return nil, nil, false
	}
	to := b.toNumber
	switch b.fr.fc.code[b.pc].op {
	case OpEq, OpNe, OpStrictEq, OpStrictNe:
		to = func(v *value) *value { return b.number(v, noteKind) }
	}
	if x = to(p); x == nil {
		return nil, nil, false
	}
	if y = to(q); y == nil {
		return nil, nil, false
	}
	b.pop()
	b.pop()
	return x, y, true
}

// concat joins two strings, if that is what there was so far.
func (b *builder) concat() bool {
	n, s := len(b.stack), b.site()
	x, y := b.best(b.stack[n-2]), b.best(b.stack[n-1])
	if !x.isKind(KindString) && s.a != sawString || !y.isKind(KindString) && s.b != sawString {
		return false
	}
	p, q := b.ofKind(x, KindString), b.ofKind(y, KindString)
	if p == nil || q == nil {
		return false
	}
	b.pop()
	b.pop()
	v := b.add(&value{op: oJoin, rep: repPtr, args: []*value{p, q}, state: b.stateNow(), note: noteKind})
	b.push(b.pair(b.wordConst(int64(KindString)), v, sawString))
	return true
}

func (b *builder) arith(in *instr, op, opF oop) {
	x, y, ok := b.two()
	if !ok {
		b.step(in)
		return
	}
	b.push(b.add2(op, opF, x, y))
}

// add2 returns x op y.
func (b *builder) add2(op, opF oop, x, y *value) *value {
	wide := b.site().notes&noteWide != 0
	hinted := func(v *value) bool { return v.rep == repInt || v.hintI }
	if op != oNone && (x.rep == repInt || y.rep == repInt) && hinted(x) && hinted(y) && !wide && (x.op != oIntFloat || y.rep == repInt) {
		xi, yi := x, y
		if x.rep != repInt {
			xi = &value{lo: math.MinInt32, hi: math.MaxInt32}
		}
		if y.rep != repInt {
			yi = &value{lo: math.MinInt32, hi: math.MaxInt32}
		}
		if lo, hi, ok := rangeOf(op, xi, yi); ok {
			// (what the other operand is to be added to is no -0)
			x, y = b.toInt(x, op != oAdd, noteWide), b.toInt(y, op == oMul, noteWide)
			return b.addInts(op, x, y, lo, hi)
		}
	}
	return b.pure(&value{op: opF, rep: repFloat, args: []*value{b.float(x), b.float(y)}, hintI: hinted(x) && hinted(y) && op != oNone && !wide})
}

func (b *builder) addInts(op oop, x, y *value, lo, hi int64) *value {
	if x.op == oInt && y.op == oInt && !(op == oMul && x.imm*y.imm == 0) {
		switch op {
		case oAdd:
			return b.int(x.imm + y.imm)
		case oSub:
			return b.int(x.imm - y.imm)
		case oMul:
			return b.int(x.imm * y.imm)
		}
	}
	if op == oSub && y.op == oInt {
		op, y = oAdd, b.int(-y.imm)
	}
	if x.op == oInt && op != oSub {
		x, y = y, x
	}
	if op == oAdd && y.isInt(0) || op == oMul && y.isInt(1) {
		return x
	}
	v := &value{op: op, rep: repInt, args: []*value{x, y}, lo: lo, hi: hi}
	if op == oMul && (x.lo < 0 && y.lo <= 0 && y.hi >= 0 || y.lo < 0 && x.lo <= 0 && x.hi >= 0) {
		v.cc, v.state, v.note = 1, b.stateNow(), noteWide
	}
	return b.pure(v)
}

// rangeOf returns what x op y is at least and at most, if that is exact.
func rangeOf(op oop, x, y *value) (lo, hi int64, ok bool) {
	switch op {
	case oAdd:
		lo, hi = x.lo+y.lo, x.hi+y.hi
	case oSub:
		lo, hi = x.lo-y.hi, x.hi-y.lo
	case oMul:
		if max(bitLen(x.lo), bitLen(x.hi))+max(bitLen(y.lo), bitLen(y.hi)) > 62 {
			return 0, 0, false
		}
		a, b, c, d := x.lo*y.lo, x.lo*y.hi, x.hi*y.lo, x.hi*y.hi
		lo, hi = min(a, b, c, d), max(a, b, c, d)
	}
	return lo, hi, lo >= -maxSafe && hi <= maxSafe
}

func bitLen(n int64) int {
	if n < 0 {
		n = -n
	}
	return bits.Len64(uint64(n))
}

func (b *builder) mod(in *instr) {
	s := b.site()
	x, y, ok := b.two()
	if !ok {
		b.step(in)
		return
	}
	hinted := func(v *value) bool { return v.rep == repInt || v.hintI }
	if s.notes&noteWide != 0 || !hinted(x) || !hinted(y) {
		b.stack = b.then
		b.step(in)
		return
	}
	x, y = b.toInt(x, true, noteWide), b.toInt(y, true, noteWide)
	if n := y.imm; y.op == oInt && n > 0 && n&(n-1) == 0 && x.lo >= 0 && x.fits32() {
		b.push(b.pure(&value{op: oAnd, rep: repInt, args: []*value{x, b.int(n - 1)}, hi: n - 1}))
		return
	}
	x = b.inRange(x, 0, math.MaxInt32, noteWide)
	y = b.inRange(y, 1, math.MaxInt32, noteWide)
	b.push(b.pure(&value{op: oMod, rep: repInt, args: []*value{x, y}, hi: min(x.hi, y.hi-1)}))
}

func (b *builder) bitwise(in *instr) {
	var x, y *value
	if in.op == OpBitNot {
		if x = b.int32Of(b.stack[len(b.stack)-1]); x == nil {
			b.step(in)
			return
		}
		b.pop()
		y = b.int(-1)
	} else {
		var ok bool
		if x, y, ok = b.two(); !ok {
			b.step(in)
			return
		}
		x, y = b.int32Of(x), b.int32Of(y)
	}
	v := &value{rep: repInt, args: []*value{x, y}, lo: math.MinInt32, hi: math.MaxInt32}
	switch in.op {
	case OpBitAnd:
		v.op = oAnd
		if x.lo >= 0 && y.lo >= 0 {
			v.lo, v.hi = 0, min(x.hi, y.hi)
		} else if x.lo >= 0 {
			v.lo, v.hi = 0, x.hi
		} else if y.lo >= 0 {
			v.lo, v.hi = 0, y.hi
		}
	case OpBitOr, OpBitXor, OpBitNot:
		v.op = oOr
		if in.op != OpBitOr {
			v.op = oXor
		} else if y.isInt(0) {
			b.push(x)
			return
		} else if x.isInt(0) {
			b.push(y)
			return
		}
		if x.lo >= 0 && y.lo >= 0 {
			v.lo, v.hi = 0, 1<<max(bitLen(x.hi), bitLen(y.hi))-1
		}
	case OpShl:
		v.op = oShl
		if y.op == oInt {
			n := uint(y.imm & 31)
			if n == 0 {
				b.push(x)
				return
			}
			if lo, hi := x.lo<<n, x.hi<<n; lo >= math.MinInt32 && hi <= math.MaxInt32 {
				v.lo, v.hi = lo, hi
			}
		}
	case OpSar:
		v.op = oSar
		v.lo, v.hi = min(x.lo, 0), max(x.hi, 0)
		if y.op == oInt {
			n := uint(y.imm & 31)
			if n == 0 {
				b.push(x)
				return
			}
			v.lo, v.hi = x.lo>>n, x.hi>>n
		}
	case OpShr:
		v.op = oShr
		v.lo, v.hi = 0, math.MaxUint32
		if y.op == oInt && y.imm&31 != 0 {
			v.hi >>= uint(y.imm & 31)
		}
		if x.lo >= 0 {
			v.hi = min(v.hi, x.hi)
		}
		if x.lo >= 0 && y.isInt(0) {
			b.push(x)
			return
		}
	}
	if x.op == oInt && y.op == oInt {
		p, q := int32(x.imm), int32(y.imm)
		n := int64(0)
		switch v.op {
		case oAnd:
			n = int64(p & q)
		case oOr:
			n = int64(p | q)
		case oXor:
			n = int64(p ^ q)
		case oShl:
			n = int64(p << (uint32(q) & 31))
		case oSar:
			n = int64(p >> (uint32(q) & 31))
		case oShr:
			n = int64(uint32(p) >> (uint32(q) & 31))
		}
		b.push(b.int(n))
		return
	}
	if x.op == oInt && v.op <= oXor {
		v.args[0], v.args[1] = y, x
	}
	b.push(b.pure(v))
}

// ---------------------------------------------------------------------------
// conditions

func (b *builder) not(v *value) *value {
	if v.op == oBool {
		return b.boolean(v.imm == 0)
	}
	switch v.op {
	case oLess, oSame:
		return b.pure(&value{op: v.op, rep: repBool, args: v.args, cc: uint8(masm.Cond(v.cc).Not())})
	case oLessF:
		return b.pure(&value{op: v.op, rep: repBool, args: v.args, cc: uint8(masm.FCond(v.cc).Not())})
	case oNot:
		return v.args[0]
	}
	return b.pure(&value{op: oNot, rep: repBool, args: []*value{v}})
}

func (b *builder) cond(op oop, cc uint8, x, y *value) *value {
	if op == oLess && x.op == oInt {
		x, y = y, x
		cc = uint8([...]masm.Cond{masm.EQ: masm.EQ, masm.NE: masm.NE, masm.LT: masm.GT, masm.GE: masm.LE, masm.LE: masm.GE, masm.GT: masm.LT}[cc])
	}
	return b.pure(&value{op: op, rep: repBool, cc: cc, args: []*value{x, y}})
}

// truth returns whether v is true in a condition.
func (b *builder) truth(v *value) *value {
	v = b.best(v)
	switch v.rep {
	case repBool:
		return v
	case repInt:
		if v.op == oInt {
			return b.boolean(v.imm != 0)
		}
		return b.cond(oLess, uint8(masm.NE), v, b.int(0))
	case repFloat:
		// (this is what abs(v) > 0 is of NaN)
		return b.cond(oLessF, uint8(masm.FGT), b.pure(&value{op: oAbsF, rep: repFloat, args: []*value{v}}), b.floatConst(0))
	case repConst:
		return b.boolean(false)
	}
	switch k, _ := v.kind(); k {
	case KindObject:
		return b.boolean(true)
	case KindString:
		n := b.stringLen(v.args[1])
		return b.cond(oLess, uint8(masm.NE), n, b.int(0))
	}
	if v.hint == sawBool && b.site().notes&noteKind == 0 {
		w := b.pure(&value{op: oGuardBool, rep: repBool, args: []*value{b.word(v)}, state: b.stateNow(), note: noteKind})
		b.refine(v, w)
		return w
	}
	return b.pure(&value{op: oTruthy, rep: repBool, args: v.args})
}

var intConds = map[Op]masm.Cond{OpEq: masm.EQ, OpStrictEq: masm.EQ, OpNe: masm.NE, OpStrictNe: masm.NE, OpLt: masm.LT, OpLe: masm.LE, OpGt: masm.GT, OpGe: masm.GE}
var floatConds = map[Op]masm.FCond{OpEq: masm.FEQ, OpStrictEq: masm.FEQ, OpNe: masm.FNE, OpStrictNe: masm.FNE, OpLt: masm.FLT, OpLe: masm.FLE, OpGt: masm.FGT, OpGe: masm.FGE}

func (b *builder) numbers(op Op, x, y *value) *value {
	if x.rep == repInt && y.rep == repInt {
		if x.op == oInt && y.op == oInt {
			c := masm.Cond(intConds[op])
			return b.boolean(map[masm.Cond]bool{masm.EQ: x.imm == y.imm, masm.NE: x.imm != y.imm, masm.LT: x.imm < y.imm, masm.LE: x.imm <= y.imm,
				masm.GT: x.imm > y.imm, masm.GE: x.imm >= y.imm}[c])
		}
		return b.cond(oLess, uint8(intConds[op]), x, y)
	}
	return b.cond(oLessF, uint8(floatConds[op]), b.float(x), b.float(y))
}

func (b *builder) compare(in *instr) {
	n, s := len(b.stack), b.site()
	x, y := b.best(b.stack[n-2]), b.best(b.stack[n-1])
	eq := in.op == OpEq || in.op == OpNe || in.op == OpStrictEq || in.op == OpStrictNe
	strict := in.op == OpStrictEq || in.op == OpStrictNe
	put := func(v *value) { b.pop(); b.pop(); b.push(v) }
	cc := uint8(intConds[in.op])
	if b.unseen() && !(x.isNum() && y.isNum()) {
		b.giveUp(noteReached)
		return
	}
	if !eq || (x.isNum() || s.a.only(sawNumber)) && (y.isNum() || s.b.only(sawNumber)) {
		if x, y, ok := b.two(); ok {
			b.push(b.numbers(in.op, x, y))
			return
		}
		b.step(in)
		return
	}
	nullish := func(v *value) bool {
		k, ok := v.kind()
		return ok && (k == KindUndefined || k == KindNull)
	}
	if nullish(x) {
		x, y = y, x
	}
	if nullish(y) {
		if strict {
			put(b.cond(oSame, cc, b.word(x), b.word(y)))
			return
		}
		if k, ok := x.kind(); ok {
			put(b.boolean((k <= KindNull) == (in.op == OpEq)))
			return
		}
		c := masm.LS
		if in.op == OpNe {
			c = masm.HI
		}
		put(b.cond(oSame, uint8(c), b.word(x), b.wordConst(int64(KindNull))))
		return
	}
	if x.rep == repBool && y.rep == repBool {
		put(b.cond(oLess, cc, b.number(x, 0), b.number(y, 0)))
		return
	}
	if (x.isKind(KindObject) || s.a == sawObject) && (y.isKind(KindObject) || s.b == sawObject) || strict && (x.isKind(KindObject) || y.isKind(KindObject)) {
		if !strict {
			b.object(x)
			b.object(y)
			x, y = b.best(x), b.best(y)
		} else if !x.isKind(KindObject) && !y.isKind(KindObject) {
			b.object(x)
			x = b.best(x)
		}
		// New objects have distinct identities even if neither is ever
		// allocated. An alias of the same definition compares equal.
		if a, c := x.made(), y.made(); a != nil && c != nil {
			put(b.boolean((a == c) == (cc == uint8(masm.EQ))))
			return
		}
		put(b.cond(oSame, cc, b.ptr(x), b.ptr(y)))
		return
	}
	if (x.isKind(KindString) || s.a == sawString) && (y.isKind(KindString) || s.b == sawString) {
		p, q := b.ofKind(x, KindString), b.ofKind(y, KindString)
		if p != nil && q != nil {
			v := b.pure(&value{op: oSameString, rep: repBool, args: []*value{p, q}, state: b.stateNow(), note: noteKind})
			if cc == uint8(masm.NE) {
				v = b.not(v)
			}
			put(v)
			return
		}
	}
	b.step(in)
}

func (b *builder) typeof(in *instr) {
	v := b.best(b.stack[len(b.stack)-1])
	if k, ok := v.kind(); ok && k != KindObject && k != KindUndefined {
		name := map[Kind]string{KindNumber: "number", KindString: "string", KindBool: "boolean", KindNull: "object"}[k]
		if c := b.job.typeNames[name]; c.Kind() == KindString {
			b.pop()
			b.push(b.constant(c))
			return
		}
	}
	b.step(in)
}

// branch goes on with yes if cond holds, and else with no.
func (b *builder) branch(cond *value, yes, no func()) {
	if cond.op == oBool {
		if cond.imm != 0 {
			yes()
		} else {
			no()
		}
		return
	}
	at := b.cur
	x := b.newBlock(at)
	y := b.newBlock(at)
	b.add(&value{op: oBranch, args: []*value{cond}})
	at.succs = []*block{x, y}
	e := b.edge()
	other := e
	other.from, other.facts = y, e.facts.clone()
	b.cur = x
	b.learn(cond, true)
	yes()
	b.enter(other)
	b.learn(cond, false)
	no()
	b.cur = nil
}

// learn notes what follows from the outcome of the condition v.
func (b *builder) learn(v *value, is bool) {
	if v.op != oLess {
		return
	}
	cc := masm.Cond(v.cc)
	if !is {
		cc = cc.Not()
	}
	x, y := v.args[0], v.args[1]
	b.limit(x, cc, y)
	if y.op != oInt {
		b.limit(y, [...]masm.Cond{masm.EQ: masm.EQ, masm.NE: masm.NE, masm.LT: masm.GT, masm.GE: masm.LE, masm.LE: masm.GE, masm.GT: masm.LT}[cc], x)
	}
}

// limit notes that x cc y holds.
func (b *builder) limit(x *value, cc masm.Cond, y *value) {
	lo, hi := x.lo, x.hi
	switch cc {
	case masm.EQ:
		lo, hi = max(lo, y.lo), min(hi, y.hi)
	case masm.LT:
		hi = min(hi, y.hi-1)
	case masm.LE:
		hi = min(hi, y.hi)
	case masm.GT:
		lo = max(lo, y.lo+1)
	case masm.GE:
		lo = max(lo, y.lo)
	}
	if (lo == x.lo && hi == x.hi) || lo > hi || x.op == oInt {
		return
	}
	// (a guard without a state is known to hold)
	n := b.add(&value{op: oGuardRange, rep: repInt, args: []*value{x}, imm: lo, aux: hi, lo: lo, hi: hi})
	b.refine(x, n)
}

// jump compiles the conditional jumps.
func (b *builder) jump(in *instr) {
	s := b.site()
	v := b.pop()
	cond := b.truth(v)
	if in.op == OpJmpFalse || in.op == OpJmpFalseKeep {
		cond = b.not(cond)
	}
	next := b.pc + 1
	seen := s.jumped+s.stayed >= 2
	b.branch(cond, func() {
		if in.op == OpJmpFalseKeep || in.op == OpJmpTrueKeep {
			b.push(v)
		}
		b.way(in.a, seen && s.jumped == 0)
	}, func() { b.way(next, seen && s.stayed == 0) })
}

// way is goTo, for a way that never was gone so far if cold.
func (b *builder) way(pc int32, cold bool) {
	if cold {
		t := &b.fr.sites[pc]
		leaves := b.region != nil && (pc < b.region.span.head || pc > b.region.span.end)
		if t.n == 0 && t.notes&noteReached == 0 && !leaves {
			b.begin(pc)
			b.giveUp(noteReached)
			return
		}
		b.cur.cold = b.cur.cold || !leaves
	}
	b.goTo(pc)
}

func (b *builder) jumpNullish(in *instr) {
	s := b.site()
	v := b.pop()
	next := b.pc + 1
	var cond *value
	if k, ok := v.kind(); ok {
		cond = b.boolean(k <= KindNull)
	} else {
		cond = b.cond(oSame, uint8(masm.LS), b.word(v), b.wordConst(int64(KindNull)))
	}
	seen := s.jumped+s.stayed >= 2
	if in.op == OpJmpNotNullishKeep {
		b.branch(cond, func() { b.way(next, seen && s.stayed == 0) }, func() {
			b.push(v)
			b.way(in.a, seen && s.jumped == 0)
		})
		return
	}
	b.branch(cond, func() {
		for range in.b {
			b.pop()
		}
		b.way(in.a, seen && s.jumped == 0)
	}, func() {
		b.push(v)
		b.way(next, seen && s.stayed == 0)
	})
}

// ---------------------------------------------------------------------------
// calls

// ret returns v from the function.
func (b *builder) ret(v *value) {
	v = b.best(v)
	if b.fr.up != nil {
		if b.fr.object != nil {
			if k, ok := v.kind(); !ok {
				b.refuse("a constructor that returns something")
			} else if k != KindObject {
				v = b.best(b.fr.this)
			}
		}
		*b.returns = append(*b.returns, edge{b.cur, nil, []*value{v}, b.facts})
		b.cur = nil
		return
	}
	b.add(&value{op: oReturn, args: b.parts(v)})
	b.cur = nil
}

// step has the instruction be performed by the code that the other compiler
// has for it, or by Go.
func (b *builder) step(in *instr) {
	if b.unseen() {
		b.stack = b.then
		b.giveUp(noteReached)
		return
	}
	if b.fr.up != nil && !stepsInPlace(in.op) {
		b.refuse(in.op.String())
	}
	b.stepAs(in, nil)
}

// stepAs performs the instruction in, which is the one here if as is nil.
func (b *builder) stepAs(in, as *instr) {
	b.stack = b.then
	b.materialize(false)
	b.add(&value{op: oStep, aux: int64(b.before.sp()), as: as})
	pops, height, _, _ := stackEffect(in, int32(len(b.stack)))
	b.stack = b.stack[:len(b.stack)-int(pops)]
	b.away(len(b.stack))
	for len(b.stack) < int(height) {
		b.push(b.fromHome(b.fr.at+len(b.locals)+len(b.stack), b.site().out))
	}
}

// stepsInPlace says that step can do op in a function in place: it needs no
// more of a frame than its operands.
func stepsInPlace(op Op) bool {
	switch op {
	case OpGetField, OpGetField2, OpPutField, OpGetElem, OpGetElem2, OpPutElem, OpDefineField, OpGetPrivate, OpGetPrivate2, OpPutPrivate, OpDefPrivate,
		OpHasPrivate, OpGetGlobal, OpResolveGlobal, OpCheckGlobal, OpPutGlobal, OpObject, OpObjectLit, OpArray, OpArrayPush, OpArrayHole, OpDefineElem, OpRegExp, OpTemplateObject,
		OpInstanceof, OpIn, OpTypeof, OpToString, OpToPropKey, OpToPropKeyRef, OpToObject, OpRequireObjectCoercible, OpDeleteField, OpDeleteElem,
		OpCallable, OpToLength, OpBuiltin, OpAdd, OpSub, OpMul, OpDiv, OpMod, OpPow, OpBitAnd, OpBitOr, OpBitXor, OpBitNot, OpShl, OpSar, OpShr, OpNeg, OpInc, OpDec,
		OpEq, OpNe, OpStrictEq, OpStrictNe, OpLt, OpLe, OpGt, OpGe, OpCall:
		return true
	}
	return false
}

// stepJump is step for an instruction that may go on at to.
func (b *builder) stepJump(in *instr, to int32) {
	if b.unseen() {
		b.stack = b.then
		b.giveUp(noteReached)
		return
	}
	if b.fr.up != nil {
		b.refuse(in.op.String())
	}
	if to <= b.pc {
		b.fail("does " + in.op.String() + " that goes back")
	}
	s := b.site()
	b.stack = b.then
	b.materialize(false)
	v := b.add(&value{op: oStep, aux: int64(b.before.sp())})
	pops, next, ha, hb := stackEffect(in, int32(len(b.stack)))
	if to == in.a && in.op == OpFieldInit {
		hb = ha
	}
	b.stack = b.stack[:len(b.stack)-int(pops)]
	b.away(len(b.stack))
	on := b.add(&value{op: oResult, rep: repBool, args: []*value{v}})
	goOn := func(pc, height int32, cold bool) {
		b.stack = b.stack[:min(len(b.stack), int(height))]
		for len(b.stack) < int(height) {
			b.push(b.fromHome(len(b.locals)+len(b.stack), s.out))
		}
		b.way(pc, cold)
	}
	at := b.pc
	b.branch(on, func() { goOn(at+1, next, s.jumped > 2 && s.stayed == 0) }, func() { goOn(to, hb, s.stayed > 2 && s.jumped == 0) })
}

// spare has the iteration it, which is over, be one for the next loop.
func (b *builder) spare(it *value) {
	at := func(k int64) place2 { return place2{memIter, k} }
	b.storeRaw(oStorePtr, it, int64(offIterSpare), at(7), b.load(&value{op: oLoadPtr, rep: repPtr}, b.state0, nil, 0, int64(offSpareIter), at(3)))
	b.storeRaw(oStorePtr, b.state0, int64(offSpareIter), at(3), it)
}

// iterNext compiles the next step of an iteration: of one over an array it
// takes the next element itself.
func (b *builder) iterNext(in *instr) {
	s := b.site()
	if (s.elems == elemList || s.elems == elemIter) && b.iterList(in, s) {
		return
	}
	if s.elems != elemArray || s.notes&(noteShape|noteIndex) != 0 || b.unseen() || b.fr.up != nil {
		b.stepJump(in, in.b)
		return
	}
	it := b.ptr(b.best(b.locals[in.a]))
	at := func(k int64) place2 { return place2{memIter, k} }
	list := b.load(&value{op: oLoadPtr, rep: repPtr}, it, nil, 0, int64(offIterArr), at(0))
	b.guard(&value{op: oGuardNot, args: []*value{list}}, noteShape)
	o := b.fastArray(list)
	i := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, it, nil, 0, int64(offIterIndex), at(1))
	size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
	pc := b.pc
	b.branch(b.cond(oLess, uint8(masm.LT), i, size), func() {
		p := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
		v := b.loadValue(p, i, 4, 0, place2{what: memItem}, s.out)
		if _, ok := v.kind(); !ok {
			b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindEmpty)}, noteIndex)
		}
		b.storeRaw(oStoreInt, it, int64(offIterIndex), at(1), b.addInts(oAdd, i, b.int(1), i.lo+1, i.hi+1))
		b.push(v)
		b.way(pc+1, s.jumped > 2 && s.stayed == 0)
	}, func() {
		// (the record is for the next loop)
		b.memIs(it, offIterIter, 64, 0, at(2), noteShape)
		b.storeRaw(oStorePtr, it, int64(offIterArr), at(0), b.address(0, nil))
		b.storeRaw(oStoreInt, it, int64(offIterIndex), at(1), b.int(0))
		b.spare(it)
		b.way(in.b, s.stayed > 2 && s.jumped == 0)
	})
}

// iterList is iterNext for a loop over a map or set, or an iterator of one. It
// reports whether it can do that.
func (b *builder) iterList(in *instr, s *feedback) bool {
	kind, own := bits.TrailingZeros8(s.lists), s.elems == elemList
	if s.lists != 1<<kind || s.notes&(noteShape|noteIndex) != 0 || b.unseen() || b.fr.up != nil {
		return false
	}
	var try, unpack *instr
	if kind == iterKindEntries {
		if in.c == 0 {
			return false
		}
		if try, unpack = &b.fr.fc.code[b.pc+1], &b.fr.fc.code[b.pc+2]; unpack.c != 0 {
			return false
		}
		b.plain(b.state0)
	}
	it := b.ptr(b.best(b.locals[in.a]))
	at := func(k int64) place2 { return place2{memIter, k} }
	list := b.load(&value{op: oLoadPtr, rep: repPtr}, it, nil, 0, int64(offIterList), at(4))
	b.guard(&value{op: oGuardNot, args: []*value{list}}, noteShape)
	b.memIs(it, offIterKind, 64, int64(kind), at(5), noteShape)
	if own {
		b.memIs(it, offIterIter, 64, 0, at(2), noteShape)
	}
	if own {
		list = nil
	}
	pc := b.pc
	b.entries(it, list, func(part func(i int, hint kindSet) *value, step func()) {
		if try == nil {
			v := part(kind, s.out)
			step()
			b.push(v)
			b.way(pc+1, s.jumped > 2 && s.stayed == 0)
			return
		}
		// what the three instructions do, without the array
		vals := []*value{part(0, b.fr.sites[pc+2].parts[0])}
		if unpack.a > 1 {
			vals = append(vals, part(1, b.fr.sites[pc+2].parts[1]))
		}
		step()
		b.add(&value{op: oTry, imm: int64(try.a), aux: int64(len(b.stack)) + 1})
		for len(vals) < int(unpack.a) {
			vals = append(vals, b.constant(Undefined))
		}
		for _, v := range slices.Backward(vals) {
			b.push(v)
		}
		b.way(pc+3, s.jumped > 2 && s.stayed == 0)
	}, func() {
		b.way(in.b, s.stayed > 2 && s.jumped == 0)
	})
	return true
}

// entries compiles a step of the iteration it, which goes through a map or set
// with the cursor list, or if that is nil with its own, for nobody else. There is on for what is done with the next entry, with
// functions that return the key (0) or value (1) and that take the step: once
// nothing more can give up. Then there is over.
func (b *builder) entries(it, list *value, on func(part func(i int, hint kindSet) *value, step func()), over func()) {
	at := func(k int64) place2 { return place2{memIter, k} }
	own, cursorAt := list == nil, int64(offCursorAt)
	if own {
		list, cursorAt = it, int64(offIterOwn+offCursorAt)
	}
	e := b.add(&value{op: oList, rep: repPtr, args: []*value{it}})
	b.kill(killKinds(memIter), func(k memKey2) bool { return k.key != 6 })
	b.branch(b.cond(oSame, uint8(masm.NE), e, b.null()), func() {
		on(func(i int, hint kindSet) *value {
			return b.loadValue(e, nil, 0, int64(i)*int64(valSize), at(9), hint)
		}, func() {
			i := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, list, nil, 0, cursorAt, at(6))
			b.storeRaw(oStoreInt, list, cursorAt, at(6), b.addInts(oAdd, i, b.int(1), 1, i.hi+1))
		})
	}, func() {
		if own { // (the record is for the next loop)
			b.storeRaw(oStorePtr, it, int64(offIterOwn+offCursorMap), at(6), b.null())
			b.storeRaw(oStorePtr, it, int64(offIterOwn+offCursorOf), at(6), b.null())
			b.storeRaw(oStoreInt, it, int64(offIterOwn+offCursorAt), at(6), b.int(0))
			b.storeRaw(oStorePtr, it, int64(offIterList), at(4), b.null())
			b.storeRaw(oStoreInt, it, int64(offIterKind), at(5), b.int(0))
			b.storeRaw(oStoreInt, it, int64(offIterReuse), at(10), b.int(0)) // (all of the word)
			b.storeRaw(oStorePtr, it, int64(offIterPair+offP), at(11), b.null())
			b.storeRaw(oStoreInt, it, int64(offIterPair+offN), at(12), b.int(0))
			b.spare(it)
		}
		over()
	})
}

// listNext compiles OpListNext.
func (b *builder) listNext(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	it := b.ptr(b.best(b.locals[in.a]))
	pc := b.pc
	b.entries(it, nil, func(part func(i int, hint kindSet) *value, step func()) {
		k, v := part(0, s.parts[0]), part(1, s.parts[1])
		step()
		b.push(v)
		b.push(k)
		b.way(pc+1, s.jumped > 2 && s.stayed == 0)
	}, func() { b.way(in.b, s.stayed > 2 && s.jumped == 0) })
}

// storeRaw stores the integer or address v.
func (b *builder) storeRaw(op oop, base *value, off int64, at place2, v *value) {
	s := &value{op: op}
	b.loadTo(s, base, nil, 0, off, at)
	s.cc = uint8(len(s.args))
	s.args = append(s.args, v)
	b.add(s)
	b.kill(killKinds(at.what), nil)
}

// away is for after what other code may have done anything in: the operands
// from the nth on are not in the frame as they were.
func (b *builder) away(n int) {
	b.kill(kills{all: true}, nil)
	for i := b.fr.at + len(b.locals) + n; i < len(b.facts.home); i++ {
		if b.facts.home[i] != nil {
			b.setHome(i, nil)
		}
	}
	for l := b.loop; l != nil; l = l.parent {
		l.calls = true
	}
}

// optRestart has the graph be built again, with what the job knows now.
type optRestart struct{}

// refuse gives up on having the function b.fr in place of its call.
func (b *builder) refuse(why string) {
	b.job.refused[callSite{b.fr.up.inst, b.fr.call.pc}] = why
	panic(optRestart{})
}

func (b *builder) callOp(in *instr) {
	s := b.site()
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	n := len(b.stack)
	argc := int(in.a)
	base := n - argc - 2
	this, fn, args := b.stack[base], b.best(b.stack[base+1]), b.stack[base+2:]
	if s.via != nil && b.callThrough(s, base) || b.lend(s, base, argc) {
		return
	}
	if !s.other {
		if s.clo == nil && s.fn != nil {
			if nf := s.fn.native(); nf != nil && nf.intr != 0 && nf.realm == b.job.realm {
				if v := b.intrinsic(nf.intr, s, fn, this, args); v != nil {
					b.stack = b.stack[:base]
					b.push(v)
					return
				}
				b.stack = b.then
				b.step(in) // (the other compiler may know it)
				return
			}
		} else if s.clo != nil && b.inline(s, base, this, fn, slices.Clone(args), false) {
			return
		}
	}
	b.calling(base, argc, 0)
}

// callThrough compiles f.call(this, ...) and f.apply(this, list) as a call of
// f, if that can be compiled in place.
func (b *builder) callThrough(s *feedback, base int) bool {
	t := s.via
	if s.other || s.fn == nil || t.other || t.clo == nil || s.notes&(noteShape|noteIndex) != 0 || !b.canInline(t, false) {
		return false
	}
	nf := s.fn.native()
	if nf == nil || nf.realm != b.job.realm {
		return false
	}
	fn, this, args := b.best(b.stack[base]), b.constant(Undefined), slices.Clone(b.stack[base+2:])
	if len(args) > 0 {
		this, args = args[0], args[1:]
	}
	var list *value
	if nf.intr == intrApply && len(args) > 0 {
		k, known := b.best(args[0]).kind()
		if !known || k != KindUndefined && k != KindNull {
			if t.elems != elemArray || t.count > spreadRoom {
				return false
			}
			if list = b.object(args[0]); list == nil {
				return false
			}
		}
		args = nil
	}
	if b.isFunction(b.best(b.stack[base+1]), s) != nil {
		if list != nil {
			list = b.memIs(list, offObjClass, 8, int64(classArray), place2{}, noteShape)
			args = b.elements(list, int(t.count), int64(t.count))
		}
		if b.inline(t, base, this, fn, args, true) {
			return true
		}
	}
	b.stack = b.then
	return false
}

func (b *builder) newOp(in *instr) {
	if b.unseen() {
		b.giveUp(noteReached)
		return
	}
	base := len(b.stack) - int(in.a) - 1
	if !b.construct(b.site(), base) {
		b.stack = b.then
		b.calling(base, int(in.a), 1)
	}
}

// calling calls the function, or if new constructs an object, with the
// operands from the base-th on.
func (b *builder) calling(base, argc int, new uint8) {
	b.materialize(true)
	c := b.add(&value{op: oCall, cc: new, imm: int64(base), aux: int64(argc)})
	b.stack = b.stack[:base]
	b.away(base)
	w := b.add(&value{op: oResult, rep: repWord, args: []*value{c}})
	p := b.add(&value{op: oResult, rep: repPtr, args: []*value{c}, imm: 1})
	out := b.site().out
	if new != 0 {
		out = sawObject
	}
	b.push(b.pair(w, p, out))
}

// isFunction has the code go on only if fn is the function that s has.
func (b *builder) isFunction(fn *value, s *feedback) *value {
	p := b.object(fn)
	if p == nil {
		return nil
	}
	if p.op == oPtr && s.fn != nil && p.imm == addressOf(s.fn) {
		return p
	}
	if s.fn != nil {
		b.keep = append(b.keep, s.fn)
		b.guard(&value{op: oGuardPtr, args: []*value{p}, imm: addressOf(s.fn)}, noteShape)
		return b.address(addressOf(s.fn), s.fn)
	}
	b.keep = append(b.keep, s.clo.inst)
	p = b.guard(&value{op: oGuardMask, args: []*value{p}, imm: int64(offObjFlags), aux: int64(objClosure)<<32 | int64(objClosure)}, noteShape)
	return b.memIs(p, offObjClosure+offCloInst, 64, addressOf(s.clo.inst), place2{}, noteShape)
}

// The sizes of functions that are compiled in place of their calls: up to
// inlineSmall always, up to inlineLarge in loops.
const (
	optInlineTiny  = 12
	optInlineSmall = 60
	optInlineLarge = 250
	optInlineDepth = 6
	optInlineTotal = 1500
	optInlineOften = 0.15 // as often as the function that has the call
)

// often returns how often the instruction is performed for each call of the
// function that is compiled.
func (b *builder) often() float64 {
	return b.fr.often * float64(max(b.site().n, 1)) / float64(max(b.fr.sites[0].n, 1))
}

// canInline reports whether the function s.clo is one to compile in place of
// its call.
func (b *builder) canInline(s *feedback, new bool) bool {
	fc := s.clo.code
	site := callSite{b.fr.inst, b.pc}
	if b.job.refused[site] != "" || s.clo.realm != b.job.realm {
		return false
	}
	sites := b.job.sites[s.clo.inst]
	if sites == nil || fc.isClassCtor && !new || fc.isGen || fc.isAsync || fc.isDerived || fc.ncells > 0 || fc.isProgram || fc.isModule || fc.isEvalCode {
		return false
	}
	n := len(fc.code)
	often := b.often()
	large := n > optInlineSmall && b.loop == nil && !fc.ofEngine() // (these have a loop)
	if n > optInlineLarge || large || b.size+n > optInlineTotal || often < optInlineOften && n > optInlineTiny {
		return false
	}
	depth := 0
	for f := b.fr; f != nil; f = f.up {
		if depth++; f.fc == fc || depth > optInlineDepth {
			return false
		}
	}
	return infoOf(fc) != nil
}

// inline has the function s.clo, which fn is expected to be, in place of its
// call with this and args. The result takes the place of the operands from the
// base-th on. If own is set the arguments are not these.
func (b *builder) inline(s *feedback, base int, this, fn *value, args []*value, own bool) bool {
	if !b.canInline(s, false) {
		return false
	}
	at := b.isFunction(fn, s)
	return at != nil && b.inPlace(s, base, this, at, args, own, nil)
}

// inPlace compiles the function fn, which s has called, in place of its call,
// or if new is not nil of the new that makes this.
func (b *builder) inPlace(s *feedback, base int, this, fn *value, args []*value, own bool, new *madeObject) bool {
	fc := s.clo.code
	sites, info := b.job.sites[s.clo.inst], infoOf(fc)
	often := b.often()
	this = b.best(this)
	if fc.bindThis {
		switch k, ok := this.kind(); {
		case ok && k == KindObject:
		case ok && (k == KindUndefined || k == KindNull):
			this = b.objectValue(b.address(addressOf(b.job.global), b.job.global))
		default:
			if b.object(this) == nil {
				return false
			}
			this = b.best(this)
		}
	}
	fr := &inlineFrame{fc: fc, inst: s.clo.inst, sites: sites, info: info, up: b.fr, call: b.stateNow(), this: this, fn: fn, object: new,
		at: b.fr.at + int(b.fr.fc.nlocals) + int(b.fr.fc.maxStack) + 2, args: args, own: own && fc.readsArgs, often: often}
	b.keep = append(b.keep, s.clo.inst)
	locals, stack, pc, path, up := b.locals, b.stack[:base], b.pc, b.path, b.fr
	b.locals, b.stack = make([]*value, fc.nlocals), nil
	for i := range b.locals {
		b.locals[i] = b.constant(Undefined)
		if i < int(fc.nparams) && i < len(args) {
			b.locals[i] = args[i]
		}
	}
	b.fr, b.path = fr, path+"/"+string(rune(pc))
	var rets []edge
	b.run(&rets, 0)
	b.fr, b.path, b.pc = up, path, pc
	if len(rets) == 0 {
		b.cur = nil
		return true
	}
	b.begin(pc)
	b.locals, b.stack = nil, nil
	b.enter(b.merge(rets, pc))
	v := b.stack[0]
	b.locals, b.stack = locals, stack
	b.begin(pc)
	b.push(v)
	return true
}

func (b *builder) intrinsic(id intrinsic, s *feedback, fn, this *value, args []*value) *value {
	number := func(i int) *value {
		if i >= len(args) {
			return nil
		}
		return b.toNumber(args[i])
	}
	switch id {
	case intrMax, intrMin:
		if len(args) != 2 {
			return nil
		}
		x, y := number(0), number(1)
		if x == nil || y == nil || b.isFunction(fn, s) == nil {
			return nil
		}
		op, opF := oMax, oMaxF
		if id == intrMin {
			op, opF = oMin, oMinF
		}
		if x.rep == repInt && y.rep == repInt {
			v := &value{op: op, rep: repInt, args: []*value{x, y}, lo: max(x.lo, y.lo), hi: max(x.hi, y.hi)}
			if op == oMin {
				v.lo, v.hi = min(x.lo, y.lo), min(x.hi, y.hi)
			}
			return b.pure(v)
		}
		return b.pure(&value{op: opF, rep: repFloat, args: []*value{b.float(x), b.float(y)}})
	case intrPush:
		o := b.object(this)
		if len(args) != 1 || o == nil || s.notes&noteShape != 0 || b.isFunction(fn, s) == nil {
			return nil
		}
		b.bare(b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjProto), place2{what: memProto}))
		o = b.extensible(o)
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
		// The guard requires o.proto == Array.prototype, so o itself
		// cannot be Array.prototype. The append preserves memBare.
		return b.addElem(o, size, args[0])
	case intrPop:
		o := b.object(this)
		if len(args) != 0 || o == nil || s.notes&(noteShape|noteIndex) != 0 || b.isFunction(fn, s) == nil {
			return nil
		}
		o = b.extensible(o)
		size := b.load(&value{op: oLoadInt, rep: repInt, hi: math.MaxInt32}, o, nil, 0, int64(offObjArr+ptrSize), place2{what: memArray})
		base := len(b.stack) - 2
		b.fork(b.cond(oLess, uint8(masm.GT), size, b.int(0)), func() {
			n := b.addInts(oAdd, size, b.int(-1), max(size.lo, 1)-1, size.hi-1)
			at := b.load(&value{op: oLoadPtr, rep: repPtr}, o, nil, 0, int64(offObjArr), place2{what: memArray})
			v := b.loadValue(at, n, 4, 0, place2{what: memItem}, s.out)
			if _, ok := v.kind(); !ok {
				b.guard(&value{op: oGuardNot, args: []*value{v.args[0]}, imm: int64(kindEmpty)}, noteIndex)
			}
			b.storeValue(at, n, 4, 0, place2{what: memItem}, b.constant(Undefined))
			b.setLength(o, n)
			b.stack = b.stack[:base]
			b.push(v)
		}, func() {
			b.stack = b.stack[:base]
			b.push(b.constant(Undefined))
		})
		return b.stack[base]
	case intrMapGet, intrMapHas, intrMapSet, intrMapDelete, intrSetHas, intrSetAdd, intrSetDelete:
		n := 1
		if id == intrMapSet {
			n = 2
		}
		o := b.object(this)
		if len(args) != n || o == nil || s.notes&noteShape != 0 || b.isFunction(fn, s) == nil {
			return nil
		}
		return b.collection(id, s, o, this, args)
	case intrCharCodeAt, intrCodePointAt:
		if s.notes&noteWide != 0 {
			return nil
		}
		p := b.ofKind(this, KindString)
		x := number(0)
		if p == nil || x == nil || b.isFunction(fn, s) == nil {
			return nil
		}
		size := b.stringLen(p)
		if !s.out.only(sawInt) {
			return nil
		}
		i := b.index(x, size)
		unit := b.stringItem(p, i)
		if id == intrCodePointAt { // (not one that may be half of a character)
			unit = b.inRange(unit, 0, 0xd7ff, noteWide)
		}
		return unit
	}
	if id < intrMath {
		return nil
	}
	name := mathFuncs[id-intrMath].name
	var v *value
	switch name {
	case "abs", "sqrt", "floor", "ceil", "trunc", "round":
	default:
		return nil
	}
	if name != "abs" && name != "sqrt" && !masm.CanRound {
		return nil
	}
	x := number(0)
	if x == nil || b.isFunction(fn, s) == nil {
		return nil
	}
	if x.rep == repInt {
		switch name {
		case "sqrt":
			x = b.float(x)
		case "abs":
			hi := max(x.hi, -x.lo)
			if x.lo >= 0 {
				return x
			}
			return b.pure(&value{op: oAbs, rep: repInt, args: []*value{x}, hi: hi})
		default:
			return x
		}
	}
	x = b.float(x)
	round := func(x *value, how masm.Rounding) *value {
		return b.pure(&value{op: oRoundF, cc: uint8(how), rep: repFloat, args: []*value{x}, hintI: s.out == sawInt})
	}
	switch name {
	case "abs":
		v = b.pure(&value{op: oAbsF, rep: repFloat, args: []*value{x}, hintI: x.hintI})
	case "sqrt":
		v = b.pure(&value{op: oSqrtF, rep: repFloat, args: []*value{x}})
	case "floor":
		v = round(x, masm.Floor)
	case "ceil":
		v = round(x, masm.Ceil)
	case "trunc":
		v = round(x, masm.Truncate)
	default:
		return nil
	}
	return v
}
