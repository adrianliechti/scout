//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"math/bits"
	"slices"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// instr compiles the instruction at pc; c.pc is the next one, which it
// moves on when it compiles that as well. It reports whether the code goes
// on there.
func (c *jitCompiler) instr(pc int, in *instr) bool {
	a := c.a
	switch in.op {
	case OpNop, OpDebugger:

	case OpPop:
		c.stack = c.stack[:len(c.stack)-1]
	case OpDup:
		c.permute(1, 0, 0)
	case OpDup2:
		c.permute(2, 0, 1, 0, 1)
	case OpSwap:
		c.permute(2, 1, 0)
	case OpRot3L:
		c.permute(3, 1, 2, 0)
	case OpRot3R:
		c.permute(3, 2, 0, 1)
	case OpInsert2:
		c.permute(2, 1, 0, 1)
	case OpInsert3:
		c.permute(3, 2, 0, 1, 2)
	case OpInsert4:
		c.permute(4, 3, 0, 1, 2, 3)

	case OpUndef:
		c.pushConst(Undefined)
	case OpNull:
		c.pushConst(Null)
	case OpTrue:
		c.pushConst(True)
	case OpFalse:
		c.pushConst(False)
	case OpUninit:
		c.pushConst(uninit)
	case OpArgCount:
		f := c.allocF()
		c.a.Ld64(jT0, jFrame, offFrameArgs+ptrSize)
		c.a.CvtF(f, jT0)
		c.pushF(f)
	case OpGetArg:
		c.getArgument(pc, in.a == 1)
	case OpInt:
		c.pushConst(Number(float64(in.a)))
	case OpConst:
		if v := &c.fc.consts[in.a]; v.p == nil {
			c.pushConst(*v)
		} else {
			c.push(entry{how: isShared, val: *v, at: uintptr(unsafe.Pointer(v))})
		}
	case OpThisRaw:
		if c.inl != nil {
			c.inlineThis(pc)
			break
		}
		c.push(entry{how: inFrame, reg: uint8(jFrame), idx: offFrameThis})
	case OpNewTargetRaw:
		c.push(entry{how: inFrame, reg: uint8(jFrame), idx: offFrameNewTarget})
	case OpCalleeRaw:
		a.Ld64(jT0, jFrame, offFrameFn)
		c.pushObject()
	case OpHomeRaw:
		s := c.slow(pc)
		a.Ld64(jT0, jFrame, offFrameClo)
		a.Ld64(jT0, jT0, offCloHome)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		c.pushObject()

	case OpSuperBase:
		s := c.slow(pc)
		p := c.pop()
		if e := c.stack[len(c.stack)-1]; e.inMem() && !e.num {
			b, o := c.address(e, jT1)
			c.kindAt(masm.EQ, b, o, kindUninit, s.label())
		}
		c.object(jT1, p, s)
		a.Ld64(jT0, jT1, offObjProto)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		c.pushObject()

	case OpGetLoc:
		c.pushLocal(in.a)
	case OpGetLocChk:
		c.checkInit(pc, in.a)
		c.pushLocal(in.a)
	case OpPutLoc:
		c.putLocal(in.a, c.pop())
	case OpPutLocChk:
		c.checkInit(pc, in.a)
		c.putLocal(in.a, c.pop())
		c.locals[in.a].set = true
	case OpSetLoc:
		e := c.pop()
		c.stack = c.stack[:len(c.stack)+1]
		c.putLocal(in.a, e)

	case OpGetCell, OpGetCellChk, OpGetClo, OpGetCloChk:
		c.reserve(1, 0)
		p := c.cell(in)
		if in.op == OpGetCellChk || in.op == OpGetCloChk {
			c.kindAt(masm.EQ, p, 0, kindUninit, c.slow(pc).throws())
		}
		c.push(entry{how: inMemory, reg: uint8(p)})
	case OpPutCell, OpPutCellChk, OpSetCell, OpPutClo, OpPutCloChk, OpSetClo:
		c.settle(1)
		c.reserve(1, 0)
		p := c.cell(in)
		if in.op == OpPutCellChk || in.op == OpPutCloChk {
			c.kindAt(masm.EQ, p, 0, kindUninit, c.slow(pc).throws())
		}
		if in.op == OpSetCell || in.op == OpSetClo {
			c.settle(0)
			e := c.pop()
			c.stack = c.stack[:len(c.stack)+1]
			c.store(p, 0, e, false)
		} else {
			c.store(p, 0, c.pop(), false)
		}
	case OpResolveGlobal:
		c.resolveGlobal(pc, in)
	case OpCheckGlobal:
		base := len(c.stack) - 2
		if c.stack[base].how != inStack {
			return c.step(pc, in)
		}
		c.kindAt(masm.EQ, c.home(), c.slotOff(base), kindUninit, c.slow(pc).throws())
		c.permute(2, 1)
	case OpGetGlobal, OpGetGlobalTypeof:
		c.getGlobal(pc, in)
	case OpPutGlobal:
		c.putGlobal(pc, in)
	case OpCheckThisInit:
		e := c.pop()
		c.stack = c.stack[:len(c.stack)+1]
		if e.inMem() {
			b, o := c.address(e, jT0)
			c.kindAt(masm.EQ, b, o, kindUninit, c.slow(pc).throws())
		}

	case OpThrowIfInit:
		s := c.slow(pc)
		e := c.pop()
		if !e.inMem() {
			a.Jmp(s.throws())
			break
		}
		b, o := c.address(e, jT0)
		c.kindAt(masm.NE, b, o, kindUninit, s.throws())

	case OpGetPrivate, OpGetPrivate2:
		c.getPrivate(pc, in)
	case OpPutPrivate:
		c.putPrivate(pc, in)
	case OpDefPrivate:
		if in.a == 1 {
			c.privateMethod(pc, in)
			break
		}
		c.defineField(pc, in)
	case OpDefineField:
		c.defineField(pc, in)
	case OpGetField, OpGetField2:
		if Atom(in.a) == atomLength && !c.noted(pc) && c.length(pc, in) {
			break
		}
		c.getField(pc, in)
	case OpPutField:
		c.putField(pc, in)
	case OpGetElem, OpGetElem2, OpPutElem:
		c.elem(pc, in)
	case OpIn:
		return c.in(pc, in)
	case OpToObject:
		top := len(c.stack) - 1
		if c.isNumber(c.stack[top]) || !c.stack[top].inMem() {
			return c.step(pc, in)
		}
		c.spill(top) // (as in OpToPropKeyRef)
		c.kindAt(masm.NE, c.home(), c.slotOff(top), KindObject, c.slow(pc).label())
	case OpBuiltin:
		class := classMap
		switch builtinHelpers[in.a] {
		case "map":
		case "set":
			class = classSet
		default:
			return c.step(pc, in)
		}
		s := c.slow(pc)
		f, o := c.pop(), c.pop()
		c.object(jT0, f, s)
		a.Ld16(jT0, jT0, offObjFlags)
		a.BrBits(masm.EQ, jT0, uint32(objCallable), s.label())
		c.object(jT0, o, s)
		a.BrMem8Imm(masm.NE, jT0, offObjClass, int32(class), s.label())
		a.MovImm(jT1, iterKindEntries)
		a.CallAbs(jitStubs.listOf)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		c.storeKind(c.home(), c.slotOff(len(c.stack)), kindInternal)
		c.push(entry{})
	case OpCallable:
		e := c.stack[len(c.stack)-1]
		if c.isNumber(e) || !e.inMem() {
			return c.step(pc, in)
		}
		c.reserve(1, 0)
		s, p := c.slow(pc), c.allocP()
		c.object(p, e, s)
		a.Ld16(jT0, p, offObjFlags)
		a.BrBits(masm.EQ, jT0, uint32(objCallable), s.label())
	case OpToLength:
		// (that of an array)
		e := c.stack[len(c.stack)-1]
		if !c.isNumber(e) {
			return c.step(pc, in)
		}
		if e.how != inInt {
			s := c.slow(pc)
			f := c.float(e, s)
			a.TruncF(jT1, f, s.label())
			a.MovImm(jT0, 1<<53-1)
			a.Br64(masm.HI, jT1, jT0, s.label()) // (nor is it negative)
			a.CvtF(jF1, jT1)
			a.BrF(masm.FNE, jF1, f, s.label())
		}
	case OpToPropKeyRef:
		// (a number is a key as it is, a string or symbol too)
		top := len(c.stack) - 1
		convert := !c.isNumber(c.stack[top]) && c.stack[top].how != isShared
		if convert {
			// what stepOp makes of others is in the stack, so that is where
			// the code after this must find it
			c.spill(top)
		}
		s := c.slow(pc)
		if convert {
			number := a.NewLabel()
			a.Ld64(jT0, c.home(), c.slotOff(top)+offN)
			a.Br64Imm(masm.HS, jT0, numberBias, number)
			a.Br64Imm(masm.LO, jT0, int32(KindString), s.label())
			a.Br64Imm(masm.HI, jT0, int32(KindSymbol), s.label())
			a.Bind(number)
		}
		if e := c.stack[len(c.stack)-2]; e.inMem() {
			if e.how == inStack {
				e.idx = c.slotOff(len(c.stack) - 2)
			}
			b, o := c.address(e, jT0)
			a.BrMem64Imm(masm.LS, b, o+offN, int32(KindNull), s.throws())
		}
	case OpRequireObjectCoercible:
		s := c.slow(pc)
		e := c.pop()
		c.stack = c.stack[:len(c.stack)+1]
		if !e.inMem() {
			return c.step(pc, in)
		}
		b, o := c.address(e, jT0)
		a.BrMem64Imm(masm.LS, b, o+offN, int32(KindNull), s.throws())

	case OpCall:
		c.call(pc, in)
	case OpNew:
		if in.a == 1 && c.seen != nil && c.seen[pc] == uint8(intrArray) {
			c.newArray(pc)
			break
		}
		c.construct(pc, len(c.stack)-int(in.a)-1, int(in.a), false)
	case OpSuperCall:
		if in.b != 0 {
			c.callSpread(pc, in)
			break
		}
		c.construct(pc, len(c.stack)-int(in.a)-2, int(in.a), true)
	case OpCallSpread:
		c.callSpread(pc, in)
	case OpRestArgs:
		c.restArgs(pc, in)
	case OpApply:
		if in.a != 0 && in.a != 2 {
			return c.step(pc, in)
		}
		c.apply(pc, in)
	case OpFieldInit:
		c.fieldInit(pc, in)
	case OpDerivedReturn:
		s := c.slow(pc)
		this, v := c.pop(), c.pop()
		if v.how != isConst || !v.val.IsUndefined() || !this.inMem() {
			a.Jmp(s.throws())
			return false
		}
		b, o := c.address(this, jT0)
		c.kindAt(masm.EQ, b, o, kindUninit, s.throws())
		c.load(this)
		a.Jmp(c.ret)
		return false
	case OpReturn:
		if c.inl != nil {
			c.inlineReturn(pc, c.pop())
			return false
		}
		c.load(c.pop())
		a.Jmp(c.ret)
		return false
	case OpReturnUndef:
		if c.inl != nil {
			c.inlineReturn(pc, entry{how: isConst})
			return false
		}
		c.load(entry{how: isConst})
		a.Jmp(c.ret)
		return false

	case OpJmp:
		c.flush()
		c.enterLoop(int(in.a))
		a.Jmp(c.target(in.a))
		return false
	case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep:
		c.reserve(0, 1)
		s := c.slow(pc)
		e := c.pop()
		c.jump(pc, pc, false, s, &e, c.truthy(e, s))
	case OpJmpNotNullishKeep, OpJmpNullish:
		c.jumpNullish(pc, in)
	case OpTry:
		s := c.slow(pc)
		a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
		a.Br64Mem(masm.GE, jT0, jFrame, offFrameTries+2*ptrSize, s.label())
		c.enterTry(in, len(c.stack))
	case OpEndTry:
		a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
		a.AddImm(jT0, jT0, -1)
		a.St64(jFrame, offFrameTries+ptrSize, jT0)

	case OpTypeof:
		if !c.typeof(pc) {
			c.typeName()
		}
	case OpNot:
		c.reserve(1, 1)
		s := c.slow(pc)
		e := c.pop()
		c.outcome(true, s, c.truthy(e, s))
	case OpNeg:
		c.reserve(0, 2)
		s := c.slowNum(pc)
		e := c.pop()
		whole := c.wholeResult(e)
		x := c.float(e, s)
		f := c.allocF()
		a.NegF(f, x)
		c.result(f, s, whole)
	case OpPlus, OpToNumeric:
		if c.isNumber(c.stack[len(c.stack)-1]) {
			break
		}
		c.reserve(0, 1)
		s := c.slowNum(pc)
		c.result(c.float(c.pop(), s), s, perhapsWhole)
	case OpInc, OpDec:
		c.reserve(0, 3)
		s := c.slowNum(pc)
		e := c.pop()
		whole := c.wholeResult(e)
		x := c.float(e, s)
		f := c.allocF()
		d := 1.0
		if in.op == OpDec {
			d = -1
		}
		a.MovFImm(jF1, d)
		a.AddF(f, x, jF1)
		c.result(f, s, whole)
	case OpAdd, OpSub, OpMul, OpDiv:
		c.reserve(0, 3)
		s := c.slowNum(pc)
		y, x := c.pop(), c.pop()
		whole := c.wholeResult(x, y)
		fx, fy := c.float(x, s), c.float(y, s)
		f := c.allocF()
		switch in.op {
		case OpAdd:
			a.AddF(f, fx, fy)
		case OpSub:
			a.SubF(f, fx, fy)
		case OpMul:
			a.MulF(f, fx, fy)
		case OpDiv:
			a.DivF(f, fx, fy)
			whole = perhapsWhole
		}
		c.result(f, s, whole)
	case OpMod:
		c.mod(pc)
	case OpPow:
		c.reserve(0, 3)
		s := c.slowNum(pc)
		y, x := c.pop(), c.pop()
		fx := c.float(x, s)
		if y.how == isConst && y.num && y.val.num() == 2 { // (as fdlibm does)
			f := c.allocF()
			a.MulF(f, fx, fx)
			c.result(f, s, perhapsWhole)
			break
		}
		fy := c.float(y, s)
		c.flush()
		a.StF(jState, offJitX, fx)
		a.StF(jState, offJitY, fy)
		c.compute(intrPow)
		c.dropFloats()
		f := c.allocF()
		a.LdF(f, jState, offJitX)
		c.result(f, s, perhapsWhole)
	case OpBitAnd, OpBitOr, OpBitXor, OpShl, OpSar, OpShr, OpBitNot:
		c.bits(pc, in)
	case OpEq, OpNe, OpStrictEq, OpStrictNe:
		c.reserve(1, 2)
		s := c.slow(pc)
		y, x := c.pop(), c.pop()
		c.outcome(in.op == OpNe || in.op == OpStrictNe, s, c.equal(x, y, in.op == OpEq || in.op == OpNe, s))
	case OpLt, OpLe, OpGt, OpGe:
		c.compare(pc, in)
	case OpInstanceof:
		c.reserve(2, 0)
		s := c.slow(pc)
		f, v := c.pop(), c.pop()
		c.outcome(false, s, c.instanceOf(v, f, cacheOff(in.b), c.allocP(), s))

	case OpForInNext:
		c.flush()
		c.reserve(1, 0)
		s := c.slow(pc)
		p := c.allocP()
		a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
		a.Ld64(jT1, jT0, offForInShape)
		a.Br64Imm(masm.EQ, jT1, 0, s.label())
		a.Ld64(p, jT0, offForInObj)
		a.Br64Mem(masm.NE, jT1, p, offObjShape, s.label())
		a.Ld64(jT1, jT0, offForInPos)
		a.Br64Mem(masm.HS, jT1, jT0, offForInKeys+ptrSize, c.target(in.b))
		a.Ld64(p, jT0, offForInKeys)
		a.AddMul16(p, p, jT1)
		a.AddImm(jT1, jT1, 1)
		a.St64(jT0, offForInPos, jT1)
		c.push(entry{how: inMemory, reg: uint8(p)})

	case OpIterNext:
		c.iterNext(pc, in)
	case OpListNext:
		c.flush()
		over, base := a.NewLabel(), len(c.stack)
		a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
		a.CallAbs(jitStubs.listNext)
		a.Br64Imm(masm.EQ, jT0, 0, over)
		a.Br64Imm(masm.EQ, jT0, 1, c.slow(pc).label())
		c.entryParts(base, 1, 0)
		c.push(entry{})
		c.push(entry{})
		to := c.target(in.b)
		c.outOfLine(func() {
			a.Bind(over)
			a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
			c.listFree(to)
		})
	case OpGetIter:
		if in.a != 0 {
			return c.step(pc, in)
		}
		c.getIter(pc, in)
	case OpIterStep:
		c.iterStep(pc, in)
	case OpIterClose:
		c.iterClose(pc, in)
	case OpUnpack:
		if in.c != 0 {
			return c.step(pc, in)
		}
		c.unpack(pc, in)
	case OpUnpackable:
		leave := c.slow(pc).label()
		a.CallAbs(jitStubs.plainAll)
		a.Br64Imm(masm.EQ, jT0, 0, leave)
	case OpClosure:
		if fc := c.fc.funcs[in.a]; fc.isGen || len(fc.captures) > maxCaptures {
			return c.step(pc, in)
		}
		c.closure(pc, in)
	case OpObject, OpObjectLit, OpArray:
		if in.a > madeSlots || in.op == OpObject && in.a != 0 { // (the variables of an eval)
			return c.step(pc, in)
		}
		c.literal(pc, in)
	case OpResume:
		a.BrMem64Imm(masm.NE, jFrame, offFrameResumeMode, 0, c.slow(pc).label())
	case OpNewCell, OpCopyCell:
		if in.op == OpNewCell && in.c >= cellGroups {
			return c.step(pc, in)
		}
		c.newCell(pc, in)

	case OpThrow, OpThrowError, OpThrowConst:
		if c.inl == nil {
			return c.step(pc, in)
		}
		a.Jmp(c.bail())
		return false

	default:
		return c.step(pc, in)
	}
	return true
}

// maxCaptures is up to how many variables of a closure are filled in here.
const maxCaptures = 24

// closure compiles OpClosure: it takes a function that Go has made ahead.
func (c *jitCompiler) closure(pc int, in *instr) {
	a, captures := c.a, c.fc.funcs[in.a].captures
	c.reserve(2, 0)
	leave := c.slow(pc).label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	own := false
	for _, cp := range captures {
		if cp.fromCell {
			if !own {
				own = true
				a.Ld64(jT2, jFrame, offFrameCells)
			}
			a.BrMem64Imm(masm.EQ, jT2, cp.idx*ptrSize, 0, leave)
		}
	}
	p, q := c.allocP(), masm.R(0)
	c.pinP |= 1 << p
	q = c.allocP()
	a.Ld64(p, jFrame, offFrameInst)
	a.BrMem64Imm(masm.EQ, p, offInstChildren+ptrSize, 0, leave)
	a.Ld64(p, p, offInstChildren)
	a.Ld64(p, p, in.a*ptrSize)
	a.Br64Imm(masm.EQ, p, 0, leave)
	a.Ld64(p, p, offInstMade)
	a.Br64Imm(masm.EQ, p, 0, leave)
	c.take(p, 0, offMadeList, offMadeN, leave)
	if len(captures) > 0 {
		a.Ld64(p, jT0, offObjClosure+offCloCells)
		a.Ld64(q, jFrame, offFrameClo)
		a.Ld64(q, q, offCloCells)
		for i, cp := range captures {
			from := q
			if cp.fromCell {
				from = jT2
			}
			a.Ld64(jT1, from, cp.idx*ptrSize)
			a.St64(p, int32(i)*ptrSize, jT1)
		}
	}
	c.pushObject()
}

// take puts the last of a list of what Go has made ahead in T0. It uses T1
// and T3. The list is at p+list, where the pointer that it takes is cleared:
// the collector must not be marking.
func (c *jitCompiler) take(p masm.R, at, list, n int32, leave masm.Label) {
	a := c.a
	a.Ld64(jT1, p, at+n)
	a.Br64Imm(masm.EQ, jT1, 0, leave)
	a.AddImm(jT1, jT1, -1)
	a.St64(p, at+n, jT1)
	a.Ld64(jT3, p, at+list)
	a.AddMul8(jT3, jT3, jT1)
	a.Ld64(jT0, jT3, 0)
	a.St64Imm(jT3, 0, 0)
}

// literal compiles OpObject, OpObjectLit and OpArray: the values go into an
// object that Go has made ahead.
func (c *jitCompiler) literal(pc int, in *instr) {
	a, n := c.a, int(in.a)
	c.reserve(1, 0)
	leave := c.slow(pc).label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	o, list, size := c.allocP(), in.a, objectSize
	if in.op == OpArray {
		list += madeSlots + 1
		size = arraySize
	} else if in.op == OpObjectLit {
		a.Ld64(jT2, jCaches, cacheOff(in.c)+offCacheNext)
		a.Br64Imm(masm.EQ, jT2, 0, leave)
	}
	a.Ld64(o, jState, offRealm)
	c.take(o, offRealmMade+list*madeObjectsSize, offObjectsList, offObjectsN, leave)
	a.Mov(o, jT0)
	if in.op == OpObjectLit {
		a.St64(o, offObjShape, jT2)
	}
	for i := n - 1; i >= 0; i-- {
		c.storeMode(o, size+int32(i)*int32(valSize), c.pop(), false, barrierOff)
	}
	a.Mov(jT0, o)
	c.pushObject()
}

// restArgs compiles OpRestArgs with an array that Go has made ahead.
func (c *jitCompiler) restArgs(pc int, in *instr) {
	c.reserve(3, 0)
	a := c.a
	leave := c.slow(pc).label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	n, from, to := c.allocP(), c.allocP(), c.allocP()
	some := a.NewLabel()
	a.Ld64(n, jFrame, offFrameArgs+ptrSize)
	a.AddImm(n, n, -in.a)
	a.Br64Imm(masm.GE, n, 0, some)
	a.MovImm(n, 0)
	a.Bind(some)
	a.Br64Imm(masm.GT, n, madeSlots, leave)
	a.Ld64(to, jState, offRealm)
	a.AddMul16(to, to, n)
	a.AddMul16(to, to, n)
	c.take(to, offRealmMade+(madeSlots+1)*madeObjectsSize, offObjectsList, offObjectsN, leave)
	a.Ld64(from, jFrame, offFrameArgs)
	a.AddImm(from, from, in.a*valSize)
	a.AddImm(to, jT0, arraySize)
	loop, done := a.NewLabel(), a.NewLabel()
	a.Bind(loop)
	a.Br64Imm(masm.EQ, n, 0, done)
	a.Ld64(jT1, from, offN)
	a.Ld64(jT2, from, offP)
	a.St64(to, offN, jT1)
	a.St64(to, offP, jT2)
	a.AddImm(from, from, valSize)
	a.AddImm(to, to, valSize)
	a.AddImm(n, n, -1)
	a.Jmp(loop)
	a.Bind(done)
	c.pushObject()
}

// newArray compiles new Array(n).
func (c *jitCompiler) newArray(pc int) {
	c.reserve(2, 1)
	a, s := c.a, c.slowCall(pc)
	leave := s.label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	n, ctor := c.pop(), c.pop()
	i, o := c.allocP(), c.allocP()
	c.object(jT0, ctor, s)
	a.Ld64(o, jState, offRealm)
	a.Br64Mem(masm.NE, jT0, o, offRealmArrayCtor, leave)
	a.Mov(i, c.index(n, s))
	a.Br64Imm(masm.HI, i, madeSlots, leave)
	a.AddMul16(o, o, i)
	a.AddMul16(o, o, i)
	c.take(o, offRealmMade+(madeSlots+1)*madeObjectsSize, offObjectsList, offObjectsN, leave)
	fill, done := a.NewLabel(), a.NewLabel()
	a.Bind(fill)
	a.Br64Imm(masm.EQ, i, 0, done)
	a.AddImm(i, i, -1)
	a.AddMul16(o, jT0, i)
	a.St64Imm(o, arraySize+offN, int32(kindEmpty))
	a.Jmp(fill)
	a.Bind(done)
	c.pushObject()
}

// newCell compiles OpNewCell and OpCopyCell.
func (c *jitCompiler) newCell(pc int, in *instr) {
	a, n := c.a, int32(1)
	if in.op == OpNewCell {
		n += in.c
	}
	leave := c.slow(pc).label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	c.take(jState, offJitCells+(n-1)*madeCellsSize, offCellsList, offCellsN, leave)
	a.Ld64(jT2, jFrame, offFrameCells)
	for i := range n {
		at := (in.a + i) * ptrSize
		if in.op == OpCopyCell {
			a.Ld64(jT3, jT2, at)
			a.Ld64(jT1, jT3, offN)
			a.Ld64(jT3, jT3, offP)
			a.St64(jT0, offN, jT1)
			a.St64(jT0, offP, jT3)
		} else if in.b != 1 {
			a.St64Imm(jT0, i*valSize+offN, int32(kindUninit))
		}
		a.AddImm(jT1, jT0, i*valSize)
		a.St64(jT2, at, jT1)
	}
}

// iterNext compiles OpIterNext for loops over arrays, maps and sets (iterStep).
func (c *jitCompiler) iterNext(pc int, in *instr) {
	a := c.a
	c.flush()
	c.reserve(1, 0)
	leave := c.slow(pc).label()
	p, end, list, value := c.allocP(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
	a.Ld64(p, jT0, offIterArr)
	a.Br64Imm(masm.EQ, p, 0, list)
	c.iterArray(p, leave, end)
	a.Bind(value)
	to := c.target(in.b)
	c.outOfLine(func() {
		a.Bind(end)
		c.iterFree(leave)
		a.Jmp(to)
	})
	var pair func()
	if in.c != 0 && c.labels[pc+3] >= 0 {
		pair = c.iterPair(pc, leave, to)
	}
	c.outOfLine(func() {
		a.Bind(list)
		a.BrMem64Imm(masm.EQ, jT0, offIterList, 0, leave)
		a.Ld64(p, jT0, offIterKind)
		if pair != nil {
			pair()
		}
		a.Br64Imm(masm.EQ, p, iterKindEntries, leave)
		a.CallAbs(jitStubs.listNext)
		a.Br64Imm(masm.EQ, jT0, 1, leave)
		a.AddMul16(p, jT0, p)
		a.Br64Imm(masm.NE, jT0, 0, value)
		a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
		c.listFree(to)
	})
	c.push(entry{how: inMemory, reg: uint8(p)})
}

// iterArray has p be where the next element is of the array p, which the
// iterRecord T0 is for.
func (c *jitCompiler) iterArray(p masm.R, leave, end masm.Label) {
	a := c.a
	a.BrMem8Imm(masm.NE, jT0, offIterDone, 0, leave)
	a.Ld16(jT1, p, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objFastArray), leave)
	a.Ld64(jT1, jT0, offIterIndex)
	a.Br64Mem(masm.HS, jT1, p, offObjArr+ptrSize, end)
	a.Ld64(p, p, offObjArr)
	a.AddMul16(p, p, jT1)
	c.kindAt(masm.EQ, p, 0, kindEmpty, leave)
	a.AddImm(jT1, jT1, 1)
	a.St64(jT0, offIterIndex, jT1)
}

// iterFree leaves the iterRecord T0, of an array, for the next loop.
func (c *jitCompiler) iterFree(leave masm.Label) {
	a := c.a
	a.BrMem64Imm(masm.NE, jT0, offIterIter, 0, leave)
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	a.St64Imm(jT0, offIterArr, 0)
	a.St64Imm(jT0, offIterIndex, 0)
	a.Ld64(jT1, jState, offSpareIter)
	a.St64(jT0, offIterSpare, jT1)
	a.St64(jState, offSpareIter, jT0)
}

// listFree is iterFree for one of a map or set that is at its end, and then
// jumps.
func (c *jitCompiler) listFree(to masm.Label) {
	a := c.a
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, to)
	a.BrMem64Imm(masm.NE, jT0, offIterIter, 0, to)
	a.Clear(jT0, offIterOwn, int(unsafe.Sizeof(mapCursor{})/8))
	a.St64Imm(jT0, offIterList, 0)
	a.Clear(jT0, offIterKind, int(unsafe.Sizeof(iterEntries{})/8))
	a.Ld64(jT1, jState, offSpareIter)
	a.St64(jT0, offIterSpare, jT1)
	a.St64(jState, offSpareIter, jT0)
	a.Jmp(to)
}

// iterPair is for the key and value of a map's entry that OpUnpack gets, after
// OpTry: this does what the three instructions do. The kind of the iteration is
// in p, and T0 is the iterRecord.
func (c *jitCompiler) iterPair(pc int, leave, end masm.Label) func() {
	a, code := c.a, c.fc.code
	in, try, unpack := &code[pc], &code[pc+1], &code[pc+2]
	if unpack.c != 0 {
		return nil
	}
	n, base := int(unpack.a), len(c.stack)
	to := c.target(int32(pc) + 3)
	return func() {
		other, over := a.NewLabel(), a.NewLabel()
		a.BrMem64Imm(masm.NE, jT0, offIterKind, iterKindEntries, other)
		a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
		a.CallAbs(jitStubs.plainAll)
		a.Br64Imm(masm.EQ, jT0, 0, leave)
		a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
		a.Br64Mem(masm.GE, jT0, jFrame, offFrameTries+2*ptrSize, leave)
		a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
		a.CallAbs(jitStubs.listNext)
		a.Br64Imm(masm.EQ, jT0, 0, over)
		a.Br64Imm(masm.EQ, jT0, 1, leave)
		for i := range n {
			at := c.slotOff(base + n - 1 - i)
			if i >= 2 {
				a.St64Imm(c.home(), at+offN, int32(KindUndefined))
				a.St64Imm(c.home(), at+offP, 0)
				continue
			}
			c.entryParts(base+n-1-i, int32(i))
		}
		c.enterTry(try, base+1) // (the entry was there)
		a.Jmp(to)
		a.Bind(over)
		a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
		c.listFree(end)
		a.Bind(other)
	}
}

// entryParts stores the key (0) or value (1) of the mapEntry T0 as the operand
// base, and so on.
func (c *jitCompiler) entryParts(base int, parts ...int32) {
	a := c.a
	for i, x := range parts {
		at := c.slotOff(base + i)
		a.Ld64(jT1, jT0, x*valSize+offN)
		a.Ld64(jT2, jT0, x*valSize+offP)
		a.St64(c.home(), at+offN, jT1)
		a.St64(c.home(), at+offP, jT2)
	}
}

// enterTry adds to the frame's tries, which have the room.
func (c *jitCompiler) enterTry(in *instr, sp int) {
	a := c.a
	a.Ld64(jT0, jFrame, offFrameTries+ptrSize)
	a.Ld64(jT1, jFrame, offFrameTries)
	a.AddMul8(jT1, jT1, jT0)
	a.AddMul8(jT1, jT1, jT0)
	a.St64Imm(jT1, offTryPC, in.a)
	a.St64Imm(jT1, offTrySP, int32(sp))
	a.AddImm(jT0, jT0, 1)
	a.St64(jFrame, offFrameTries+ptrSize, jT0)
}

// iterStep compiles OpIterStep for arrays.
func (c *jitCompiler) iterStep(pc int, in *instr) {
	a := c.a
	c.reserve(1, 0)
	leave := c.slow(pc).label()
	p, end, on := c.allocP(), a.NewLabel(), a.NewLabel()
	a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
	a.Ld64(p, jT0, offIterArr)
	a.Br64Imm(masm.EQ, p, 0, leave)
	c.iterArray(p, leave, end)
	a.Bind(on)
	c.outOfLine(func() {
		a.Bind(end)
		a.MovImm(jT1, 1)
		a.St8(jT0, offIterDone, jT1)
		a.MovImm(p, uint64(uintptr(unsafe.Pointer(&undefinedValue))))
		a.Jmp(on)
	})
	c.push(entry{how: inMemory, reg: uint8(p)})
}

// iterClose compiles OpIterClose for arrays.
func (c *jitCompiler) iterClose(pc int, in *instr) {
	a := c.a
	leave := c.slow(pc).label()
	a.Ld64(jT0, c.home(), c.localOff(in.a)+offP)
	a.BrMem64Imm(masm.EQ, jT0, offIterArr, 0, leave)
	c.iterFree(leave)
	a.MovImm(jT1, 0)
	a.St8(jT0, offIterDone, jT1)
}

// getIter compiles OpGetIter for arrays, maps and sets.
func (c *jitCompiler) getIter(pc int, in *instr) {
	a, s := c.a, c.slow(pc)
	leave, other, done := s.label(), a.NewLabel(), a.NewLabel()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	c.object(jT0, c.pop(), s)
	if in.c != 0 {
		a.BrMem8Imm(masm.NE, jT0, offObjClass, int32(classArray), other)
	}
	a.CallAbs(jitStubs.plain)
	a.Br64Imm(masm.EQ, jT0, 0, leave)
	a.Ld64(jT1, jState, offSpareIter)
	a.Br64Imm(masm.EQ, jT1, 0, leave)
	a.Ld64(jT2, jT1, offIterSpare)
	a.St64(jState, offSpareIter, jT2)
	a.St64(jT1, offIterArr, jT0)
	a.Mov(jT0, jT1)
	a.Bind(done)
	if in.c != 0 {
		c.outOfLine(func() {
			a.Bind(other)
			a.CallAbs(jitStubs.listStart)
			a.Br64Imm(masm.EQ, jT0, 0, leave)
			a.Jmp(done)
		})
	}
	c.storeKind(c.home(), c.slotOff(len(c.stack)), kindInternal)
	c.push(entry{})
}

// unpack compiles OpUnpack for the elements of arrays.
func (c *jitCompiler) unpack(pc int, in *instr) {
	a, s, n := c.a, c.slow(pc), int(in.a)
	leave := s.label()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	c.object(jT0, c.pop(), s)
	a.CallAbs(jitStubs.plain)
	a.Br64Imm(masm.EQ, jT0, 0, leave)
	a.Ld64(jT3, jT0, offObjArr+ptrSize)
	a.Ld64(jT0, jT0, offObjArr)
	base, done := len(c.stack), a.NewLabel()
	short := make([]masm.Label, n)
	for i := range n {
		short[i] = a.NewLabel()
		a.Br64Imm(masm.LE, jT3, int32(i), short[i])
		at, from := c.slotOff(base+n-1-i), int32(i)*valSize
		c.kindAt(masm.EQ, jT0, from, kindEmpty, leave)
		a.Ld64(jT1, jT0, from+offN)
		a.Ld64(jT2, jT0, from+offP)
		a.St64(c.home(), at+offN, jT1)
		a.St64(c.home(), at+offP, jT2)
	}
	a.Bind(done)
	c.outOfLine(func() {
		for i := range n {
			a.Bind(short[i])
			at := c.slotOff(base + n - 1 - i)
			a.St64Imm(c.home(), at+offN, int32(KindUndefined))
			a.St64Imm(c.home(), at+offP, 0)
		}
		a.Jmp(done)
	})
	for range n {
		c.push(entry{})
	}
}

// noted says that the instruction did not get what it is compiled for.
func (c *jitCompiler) noted(pc int) bool { return c.seen != nil && c.seen[pc] == seenOther }

// throws is label for when stepOp will throw: nothing resumes.
func (s *slowPath) throws() masm.Label {
	was := s.c.resumes
	l := s.label()
	s.c.resumes = was
	return l
}

// result pushes the number f, which is the result unless s was taken.
func (c *jitCompiler) result(f masm.F, s *slowPath, whole wholeness) {
	if !s.generic {
		c.push(entry{how: inFloat, num: true, whole: whole, reg: uint8(f)})
		return
	}
	c.store(c.home(), c.slotOff(len(c.stack)), entry{how: inFloat, num: true, reg: uint8(f)}, false)
	c.push(entry{})
}

// wholeResult is what is known of a sum or product of the operands, or of one
// that is negated: only of numbers, or of something else it may be the slow
// path's.
func (c *jitCompiler) wholeResult(operands ...entry) wholeness {
	w := alwaysWhole
	for _, e := range operands {
		if !c.isNumber(e) {
			return perhapsWhole
		}
		w = min(w, c.wholeness(e))
	}
	return w
}

// permute replaces the top n entries by others of them: from has the index
// of each, counted from the lowest of the n.
func (c *jitCompiler) permute(n int, from ...int) {
	base := len(c.stack) - n
	old := append([]entry(nil), c.stack[base:]...)
	for i := range old {
		// (it may be at the address of a slot)
		if old[i].how == inMemory && len(from) > 0 && !(n == 1) {
			c.spill(base + i)
			old[i] = c.stack[base+i]
		}
	}
	type move struct{ to, from int }
	var moves []move
	c.stack = c.stack[:base]
	for i, f := range from {
		c.stack = append(c.stack, old[f])
		if old[f].how == inStack && i != f {
			moves = append(moves, move{i, f})
		}
	}
	emit := func(m move) {
		num := m.from < len(old) && old[m.from].num
		c.store(c.home(), c.slotOff(base+m.to), entry{how: inStack, num: num, idx: c.slotOff(base + m.from)}, false)
	}
	for len(moves) > 0 {
		free := -1
		for i, m := range moves {
			ok := true
			for _, o := range moves {
				ok = ok && o.from != m.to
			}
			if ok {
				free = i
				break
			}
		}
		if free >= 0 {
			emit(moves[free])
			moves = append(moves[:free], moves[free+1:]...)
			continue
		}
		// a cycle: go by the slot above
		tmp, f := len(from), moves[0].from
		emit(move{tmp, f})
		for i := range moves {
			if moves[i].from == f {
				moves[i].from = tmp
			}
		}
	}
}

// ---------------------------------------------------------------------------
// variables

func (c *jitCompiler) pushLocal(i int32) {
	if c.inl != nil {
		if p := c.inl.params[i]; p.how != inStack && p.how != inFrame {
			c.push(p)
			return
		}
	}
	if l := c.locals[i]; l.num && l.freg >= 0 {
		c.push(entry{how: inFloat, num: true, whole: l.whole, reg: uint8(l.freg)})
	} else {
		c.push(entry{how: inLocal, idx: i, num: l.num})
	}
}

// checkInit throws if local i is in its temporal dead zone.
func (c *jitCompiler) checkInit(pc int, i int32) {
	if c.locals[i].set || c.locals[i].num {
		return
	}
	b, o := c.localAt(i)
	c.kindAt(masm.EQ, b, o, kindUninit, c.slow(pc).throws())
	c.locals[i].set = true
}

func (c *jitCompiler) putLocal(i int32, e entry) {
	if e.how == inLocal && e.idx == i {
		return
	}
	was := c.locals[i]
	for j := range c.stack {
		if s := &c.stack[j]; s.how == inLocal && s.idx == i {
			if was.num && was.freg >= 0 {
				*s = entry{how: inFloat, num: true, whole: was.whole, reg: uint8(was.freg)}
			} else {
				c.spill(j)
			}
		}
	}
	is := c.inSlot(e)
	l := local{freg: noReg, num: is.num, whole: is.whole}
	switch e.how {
	case isConst:
		l.set = !e.val.isUninit()
	case isShared, inFloat, inInt, inBool:
		l.set = true
	case inLocal:
		l.set = c.locals[e.idx].set
	}
	if l.num && e.how != isConst {
		if e.how != inFloat {
			c.reserve(0, 1)
			e = entry{how: inFloat, num: true, reg: uint8(c.float(e, nil))}
		}
		l.freg = int8(e.reg)
	}
	c.store(c.home(), c.localOff(i), e, was.num)
	c.locals[i] = l
}

// cell returns a register with the address of the Cell that in is about.
func (c *jitCompiler) cell(in *instr) masm.R {
	p := c.allocP()
	switch in.op {
	case OpGetCell, OpGetCellChk, OpPutCell, OpPutCellChk, OpSetCell:
		c.a.Ld64(p, jFrame, offFrameCells)
	default:
		if c.inl != nil {
			c.a.Ld64(p, masm.R(c.inl.fn.reg), c.inl.fn.idx+offP)
			c.a.Ld64(p, p, offObjClosure+offCloCells)
			break
		}
		c.a.Ld64(p, jFrame, offFrameClo)
		c.a.Ld64(p, p, offCloCells)
	}
	c.a.Ld64(p, p, in.a*ptrSize)
	return p
}

// globalSlot has the realm p be the address of the variable of the
// globalSite at site, if that has a shape.
func (c *jitCompiler) globalSlot(p masm.R, site int32, other masm.Label) {
	a := c.a
	a.Ld64(jT1, p, offRealmGlobal)
	a.Ld64(jT0, jT1, offObjShape)
	a.Br64Mem(masm.NE, jT0, p, site+offSiteShape, other)
	a.Ld32S(jT0, p, site+offSiteIdx)
	a.Ld64(p, jT1, offObjSlots)
	a.AddMul16(p, p, jT0)
}

// Checking that a name exists must never read its value or invoke a getter.
// The global site proves existence for a lexical or an unchanged own slot.
func (c *jitCompiler) resolveGlobal(pc int, in *instr) {
	a, s := c.a, c.slow(pc)
	site := offRealmSites + int32(Atom(in.a)%Atom(len(realm{}.globalSites)))*int32(unsafe.Sizeof(globalSite{}))
	found := a.NewLabel()
	a.Ld64(jT0, jState, offRealm)
	a.BrMem32Imm(masm.NE, jT0, site+offSiteKey, in.a, s.label())
	a.BrMem64Imm(masm.NE, jT0, site+offSiteLex, 0, found)
	a.Ld64(jT1, jT0, offRealmGlobal)
	a.Ld64(jT1, jT1, offObjShape)
	a.Br64Mem(masm.NE, jT1, jT0, site+offSiteShape, s.label())
	a.Bind(found)
	c.store(c.home(), c.slotOff(len(c.stack)), entry{how: isConst, val: Undefined}, false)
	c.push(entry{})
}

func (c *jitCompiler) getGlobal(pc int, in *instr) {
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	p := c.allocP()
	key := Atom(in.a)
	site := offRealmSites + int32(key%Atom(len(realm{}.globalSites)))*int32(unsafe.Sizeof(globalSite{}))
	full, done := a.NewLabel(), a.NewLabel()
	a.Ld64(p, jState, offRealm)
	a.BrMem32Imm(masm.NE, p, site+offSiteKey, in.a, s.label())
	lex := func() {
		a.Ld64(p, p, site+offSiteLex)
		a.AddImm(p, p, offLexV)
		c.kindAt(masm.EQ, p, 0, kindUninit, s.throws())
	}
	object := func(other masm.Label) {
		c.globalSlot(p, site, other)
	}
	// what it was when this was compiled comes first
	other := a.NewLabel()
	if c.seen != nil && c.seen[pc] == seenObject {
		object(other)
	} else {
		a.BrMem64Imm(masm.EQ, p, site+offSiteLex, 0, other)
		lex()
	}
	a.Bind(done)
	inObject := c.seen != nil && c.seen[pc] == seenObject
	c.outOfLine(func() {
		a.Bind(other)
		if inObject {
			a.BrMem64Imm(masm.EQ, p, site+offSiteLex, 0, full)
			lex()
		} else {
			object(full)
		}
		a.Jmp(done)
		a.Bind(full)
		a.Ld32S(jT0, p, site+offSiteIdx)
		a.Ld64(jT1, p, offRealmGlobal)
		a.Ld64(jT2, jT1, offObjShape)
		a.Br64Mem(masm.GE, jT0, jT2, offShapeEntries+ptrSize, s.label())
		a.Ld64(jT2, jT2, offShapeEntries)
		a.AddMul8(jT2, jT2, jT0)
		a.BrMem32Imm(masm.NE, jT2, offEntryKey, in.a, s.label())
		a.Ld64(jT1, jT1, offObjSlots)
		a.AddMul16(p, jT1, jT0)
		c.kindAt(masm.EQ, p, 0, kindLazy, s.label())
		c.kindAt(masm.EQ, p, 0, kindAccessor, s.label())
		a.Jmp(done)
	})
	s.label() // (now: the code that uses it comes later)
	c.push(entry{how: inMemory, reg: uint8(p)})
}

// ---------------------------------------------------------------------------
// properties

func cacheOff(i int32) int32 { return i * cacheSize }

func (c *jitCompiler) getField(pc int, in *instr) {
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	e := c.pop()
	if in.op == OpGetField2 {
		c.stack = c.stack[:len(c.stack)+1]
	}
	o, k := c.allocP(), cacheOff(in.b)
	proto, done, prim, inherited := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	slot, array, count := c.slotOff(len(c.stack)), a.NewLabel(), a.NewLabel()
	if e.inMem() && !e.num {
		b, off := c.address(e, o)
		c.kindAt(masm.NE, b, off, KindObject, prim)
		c.outOfLine(func() {
			// a string's method (see getPrimitiveField)
			a.Bind(prim)
			c.kindAt(masm.NE, b, off, KindString, s.label())
			if Atom(in.a) == atomLength { // (see length)
				a.Ld64(jT0, b, off+offP)
				a.Ld32(jT1, jT0, offStringN)
				a.Bind(count)
				a.CvtF(jF0, jT1)
				c.store(c.home(), slot, entry{how: inFloat, num: true, reg: uint8(jF0)}, false)
				a.AddImm(o, c.home(), slot)
				a.Jmp(done)
				a.Bind(array)
				a.Ld16(jT0, o, offObjFlags)
				a.BrBits(masm.EQ, jT0, uint32(objFastArray), s.label())
				a.Ld64(jT1, o, offObjArr+ptrSize)
				a.Jmp(count)
			}
			a.MovImm(jT0, uint64(uintptr(unsafe.Pointer(primitiveShape))))
			a.Br64Mem(masm.NE, jT0, jCaches, k+offCacheShape, s.label())
			a.Ld64(jT0, jState, offRealm)
			a.Ld64(jT0, jT0, offRealmStringProto)
			a.Jmp(inherited)
		})
		a.Ld64(o, b, off+offP)
	} else {
		a.Jmp(s.label())
	}
	if Atom(in.a) == atomLength && e.inMem() && !e.num {
		a.BrMem8Imm(masm.EQ, o, offObjClass, int32(classArray), array)
	}
	a.Ld64(jT1, o, offObjShape)
	other := a.NewLabel()
	getter := c.getter(pc, o, s)
	a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, other)
	a.BrMem64Imm(masm.NE, jCaches, k+offCacheHolder, 0, proto)
	a.Ld64(jT0, o, offObjSlots)
	a.Ld32S(jT1, jCaches, k+offCacheIdx)
	a.AddMul16(o, jT0, jT1)
	c.kindAt(masm.EQ, o, 0, kindLazy, s.label())
	a.Bind(done)
	found := a.NewLabel()
	c.shared(other, o, sharedKey(Atom(in.a), 0), jitStubs.get, s, found)
	c.outOfLine(func() {
		a.Bind(proto)
		a.Ld64(jT0, o, offObjProto)
		a.Bind(inherited)
		a.Br64Mem(masm.NE, jT0, jCaches, k+offCacheProto, s.label())
		a.Ld32(jT0, jState, offProtoEpoch)
		a.Ld32(jT1, jCaches, k+offCacheEpoch)
		a.Br32(masm.NE, jT0, jT1, s.label())
		a.Ld64(jT0, jCaches, k+offCacheHolder)
		a.Ld64(jT0, jT0, offObjSlots)
		a.Ld32S(jT1, jCaches, k+offCacheIdx)
		a.AddMul16(o, jT0, jT1)
		a.Bind(found)
		c.kindAt(masm.EQ, o, 0, kindAccessor, getter)
		a.Jmp(done)
	})
	c.push(entry{how: inMemory, reg: uint8(o)})
}

// putGlobal compiles the assignment to a global variable, see putGlobal of
// Runtime.
func (c *jitCompiler) putGlobal(pc int, in *instr) {
	c.settle(1)
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	v := c.pop()
	p := c.allocP()
	key := Atom(in.a)
	site := offRealmSites + int32(key%Atom(len(realm{}.globalSites)))*int32(unsafe.Sizeof(globalSite{}))
	object, found := a.NewLabel(), a.NewLabel()
	a.Ld64(p, jState, offRealm)
	a.BrMem32Imm(masm.NE, p, site+offSiteKey, in.a, s.label())
	a.Ld64(jT1, p, site+offSiteLex)
	a.Br64Imm(masm.EQ, jT1, 0, object)
	if in.b != 2 {
		c.kindAt(masm.EQ, jT1, offLexV, kindUninit, s.label())
		a.BrMem8Imm(masm.NE, jT1, offLexConst, 0, s.label())
	}
	a.AddImm(p, jT1, offLexV)
	a.Bind(found)
	c.outOfLine(func() {
		full := a.NewLabel()
		a.Bind(object)
		c.globalSlot(p, site, full)
		a.Jmp(found)
		a.Bind(full)
		a.Ld32S(jT0, p, site+offSiteIdx)
		a.Ld64(jT1, p, offRealmGlobal)
		a.Ld64(jT2, jT1, offObjShape)
		a.Br64Mem(masm.GE, jT0, jT2, offShapeEntries+ptrSize, s.label())
		a.Ld64(jT2, jT2, offShapeEntries)
		a.AddMul8(jT2, jT2, jT0)
		a.BrMem32Imm(masm.NE, jT2, offEntryKey, in.a, s.label())
		a.Ld8(jT2, jT2, offEntryFlags)
		a.BrBits(masm.EQ, jT2, uint32(propWritable), s.label())
		a.BrBits(masm.NE, jT2, uint32(propAccessor), s.label())
		a.Ld64(jT1, jT1, offObjSlots)
		a.AddMul16(p, jT1, jT0)
		a.Jmp(found)
	})
	s.label()
	c.store(p, 0, v, false)
}

// getter emits, out of line, the call of the getter of the accessor whose
// address is in o, for the OpGetField(2) at pc. For Go the frame is before
// that instruction meanwhile, so that it may perform it in place of the call
// (see also jitReturn).
func (c *jitCompiler) getter(pc int, o masm.R, s *slowPath) masm.Label {
	if c.inl != nil {
		return s.label()
	}
	a := c.a
	l := a.NewLabel()
	s.label()
	c.outOfLine(func() {
		a.Bind(l)
		c.accessor(o, offAccessorGet, s)
		n := s.sp
		this, to, from := n-1, n-1, -1
		if in := &c.fc.code[pc]; in.op == OpGetField2 { // (which leaves the object)
			this, to, from = n, n, n-1
		} else if in.c != 0 {
			this, from = n, n-2
		}
		if from >= 0 {
			for off := int32(0); off < valSize; off += 8 {
				a.Ld64(jT0, c.home(), c.slotOff(from)+off)
				a.St64(c.home(), c.slotOff(this)+off, jT0)
			}
		}
		a.Ld64(jT0, jState, offJitTarget)
		a.St64(c.home(), c.slotOff(this+1)+offP, jT0)
		a.St64Imm(c.home(), c.slotOff(this+1)+offN, int32(KindObject))
		back := c.away(pc, n)
		a.MovImm(jT0, 0)
		a.AddImm(jT1, c.home(), c.slotOff(this))
		a.JmpAbs(jitStubs.call)
		c.comeBack(back, pc, n)
		c.storeReturned(to)
		c.goOn(pc + 1)
	})
	return l
}

// accessor prepares for the call of the function that the accessor at o has at
// off, if that is a closure: jitState.target is that then, and the operands
// are in the frame.
func (c *jitCompiler) accessor(o masm.R, off int32, s *slowPath) {
	a := c.a
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, s.label())
	a.Ld64(jT0, o, offP)
	a.Ld64(jT0, jT0, off)
	a.Br64Imm(masm.EQ, jT0, 0, s.label())
	a.Ld16(jT1, jT0, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objClosure), s.label())
	a.St64(jState, offJitTarget, jT0)
	c.flushSlots(s.first, s.stack, true)
}

// setter is getter for the OpPutField at pc on the object o, of whose
// prototypes the inline cache at k says which one has the accessor.
func (c *jitCompiler) setter(pc int, o masm.R, k int32, s *slowPath) masm.Label {
	if c.inl != nil {
		return s.label()
	}
	a := c.a
	l := a.NewLabel()
	s.label()
	c.outOfLine(func() {
		a.Bind(l)
		a.Ld64(jT0, o, offObjProto)
		a.Br64Mem(masm.NE, jT0, jCaches, k+offCacheProto, s.label())
		a.Ld32(jT0, jState, offProtoEpoch)
		a.Ld32(jT1, jCaches, k+offCacheEpoch)
		a.Br32(masm.NE, jT0, jT1, s.label())
		a.Ld64(jT0, jCaches, k+offCacheHolder)
		a.Ld64(jT0, jT0, offObjSlots)
		a.Ld32S(jT1, jCaches, k+offCacheIdx)
		a.AddMul16(o, jT0, jT1)
		c.kindAt(masm.NE, o, 0, kindAccessor, s.label())
		c.accessor(o, offAccessorSet, s)
		n := s.sp
		// (the operands stay where they are, for Go)
		for off := int32(0); off < valSize; off += 8 {
			for _, x := range [][2]int{{n - 2, n}, {n - 1, n + 2}} {
				a.Ld64(jT0, c.home(), c.slotOff(x[0])+off)
				a.St64(c.home(), c.slotOff(x[1])+off, jT0)
			}
		}
		a.Ld64(jT0, jState, offJitTarget)
		a.St64(c.home(), c.slotOff(n+1)+offP, jT0)
		a.St64Imm(c.home(), c.slotOff(n+1)+offN, int32(KindObject))
		back := c.away(pc, n)
		a.MovImm(jT0, 1)
		a.AddImm(jT1, c.home(), c.slotOff(n))
		a.JmpAbs(jitStubs.call)
		c.comeBack(back, pc, n)
		c.goOn(pc + 1)
	})
	return l
}

// lookupsMissed is of how many lookups in the sharedCache one is left to Go,
// which gives the instruction what is found there in its own cache: else one
// whose object has changed its shape once and for all would look there forever.
// (In a function compiled in place that would be a call made after all.)
const lookupsMissed = 1000

// shared emits, out of line, the lookup of key for the object o in the
// sharedCache. It goes on at done with o the address of the value. If key
// has no Atom, that is in T2.
func (c *jitCompiler) shared(l masm.Label, o masm.R, key uint64, stub uintptr, s *slowPath, done masm.Label) {
	a := c.a
	s.label()
	refresh := c.inl == nil && key >= 4
	c.outOfLine(func() {
		a.Bind(l)
		if refresh {
			skip := a.NewLabel()
			a.DecMem32(jState, offJitLookups, skip)
			defer func() {
				a.Bind(skip)
				a.St32Imm(jState, offJitLookups, lookupsMissed)
				a.Jmp(s.label())
			}()
		}
		a.Mov(jT0, o)
		a.MovImm(jT3, key)
		if key < 4 {
			a.AddShl(jT3, jT3, jT2, 2)
		}
		a.CallAbs(stub)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		a.Mov(o, jT0)
		a.Jmp(done)
	})
}

// length compiles the length of an array or string.
func (c *jitCompiler) length(pc int, in *instr) bool {
	if e := c.stack[len(c.stack)-1]; !e.inMem() || c.isNumber(e) {
		return false
	}
	c.reserve(0, 1)
	a, s := c.a, c.slow(pc)
	e := c.pop()
	if in.op == OpGetField2 {
		c.stack = c.stack[:len(c.stack)+1]
	}
	str, conv, typed := a.NewLabel(), a.NewLabel(), a.NewLabel()
	b, o := c.address(e, jT2)
	a.Ld64(jT1, b, o+offN)
	a.Ld64(jT0, b, o+offP)
	a.Br64Imm(masm.NE, jT1, int32(KindObject), str)
	a.Ld8(jT1, jT0, offObjClass)
	a.Br32Imm(masm.NE, jT1, int32(classArray), typed)
	a.Ld16(jT1, jT0, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objFastArray), s.label())
	a.Ld64(jT1, jT0, offObjArr+ptrSize)
	a.Bind(conv)
	f := c.allocF()
	a.CvtF(f, jT1)
	c.outOfLine(func() {
		a.Bind(str)
		a.Br64Imm(masm.NE, jT1, int32(KindString), s.label())
		a.Ld32(jT1, jT0, offStringN)
		a.Jmp(conv)

		// a typed array has it from a getter that its prototypes have
		a.Bind(typed)
		k := cacheOff(in.b)
		a.Br32Imm(masm.NE, jT1, int32(classTypedArray), s.label())
		a.Ld64(jT1, jT0, offObjShape)
		a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, s.label())
		a.Ld64(jT1, jT0, offObjProto)
		a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheProto, s.label())
		a.Ld32(jT1, jState, offProtoEpoch)
		a.Ld32(jT2, jCaches, k+offCacheEpoch)
		a.Br32(masm.NE, jT1, jT2, s.label())
		a.Ld64(jT1, jCaches, k+offCacheHolder)
		a.Br64Imm(masm.EQ, jT1, 0, s.label())
		a.Ld64(jT1, jT1, offObjSlots)
		a.Ld32S(jT2, jCaches, k+offCacheIdx)
		a.AddMul16(jT1, jT1, jT2)
		c.kindAt(masm.NE, jT1, 0, kindAccessor, s.label())
		a.Ld64(jT1, jT1, offP)
		a.Ld64(jT1, jT1, offAccessorGet)
		a.Br64Imm(masm.EQ, jT1, 0, s.label())
		a.Ld16(jT1, jT1, offObjFlags)
		a.BrBits(masm.EQ, jT1, uint32(objLengthGetter), s.label())
		a.Ld64(jT1, jT0, offTypedStore)
		a.BrMem64Imm(masm.EQ, jT1, offBufferData, 0, s.label())
		a.Ld64(jT1, jT0, offTypedPlain)
		a.Br64Imm(masm.NE, jT1, 0, conv)
		a.Jmp(s.label())
	})
	c.pushF(f)
	return true
}

func (c *jitCompiler) putField(pc int, in *instr) {
	c.settle(2)
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	v, e := c.pop(), c.pop()
	o, k := c.allocP(), cacheOff(in.b)
	add, done, other, found := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	c.object(o, e, s)
	a.Ld64(jT1, o, offObjShape)
	a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, other)
	a.BrMem64Imm(masm.NE, jCaches, k+offCacheHolder, 0, c.setter(pc, o, k, s))
	a.BrMem64Imm(masm.NE, jCaches, k+offCacheNext, 0, add)
	a.Ld64(jT0, o, offObjSlots)
	a.Ld32S(jT1, jCaches, k+offCacheIdx)
	a.AddMul16(o, jT0, jT1)
	a.Bind(found)
	c.store(o, 0, v, false)
	a.Bind(done)
	c.shared(other, o, sharedKey(Atom(in.a), sharedPut), jitStubs.put, s, found)
	c.outOfLine(func() {
		a.Bind(add)
		c.addField(o, k, v, s)
		a.Jmp(done)
	})
	s.label()
}

// addField adds a property to the object o, for which there must be room.
// The inline cache at k is for that.
func (c *jitCompiler) addField(o masm.R, k int32, v entry, s *slowPath) {
	a := c.a
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, s.label())
	a.Ld64(jT0, o, offObjProto)
	a.Br64Mem(masm.NE, jT0, jCaches, k+offCacheProto, s.label())
	a.Ld32(jT0, jState, offProtoEpoch)
	a.Ld32(jT1, jCaches, k+offCacheEpoch)
	a.Br32(masm.NE, jT0, jT1, s.label())
	a.Ld16(jT0, o, offObjFlags)
	a.BrBits(masm.EQ, jT0, uint32(objExtensible), s.label())
	a.BrBits(masm.NE, jT0, uint32(objIsProto), s.label())
	a.Ld64(jT0, o, offObjSlots+ptrSize)
	a.Br64Mem(masm.GE, jT0, o, offObjSlots+2*ptrSize, s.label())
	a.Ld64(jT1, jCaches, k+offCacheNext)
	a.St64(o, offObjShape, jT1)
	a.AddImm(jT1, jT0, 1)
	a.St64(o, offObjSlots+ptrSize, jT1)
	a.Ld64(jT1, o, offObjSlots)
	a.AddMul16(o, jT1, jT0)
	c.storeMode(o, 0, v, false, barrierOff)
}

// defineField compiles OpDefineField and OpDefPrivate.
func (c *jitCompiler) defineField(pc int, in *instr) {
	private := in.op == OpDefPrivate
	c.settle(1)
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	v := c.pop()
	var sym entry
	if private {
		sym = c.pop()
	}
	e := c.pop()
	c.stack = c.stack[:len(c.stack)+1]
	o, k := c.allocP(), cacheOff(in.b)
	done, other, found := a.NewLabel(), a.NewLabel(), a.NewLabel()
	c.object(o, e, s)
	key := sharedKey(Atom(in.a), sharedDefine)
	if private {
		c.privateKey(sym, s)
		key = sharedDefine
	}
	a.Ld64(jT1, o, offObjShape)
	a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, other)
	if private {
		a.Ld32(jT1, jCaches, k+offCacheIdx)
		a.Br32(masm.NE, jT1, jT2, other)
	}
	c.addField(o, k, v, s)
	a.Bind(done)
	c.shared(other, o, key, jitStubs.put, s, found)
	c.outOfLine(func() {
		a.Bind(found)
		c.storeMode(o, 0, v, false, barrierOff)
		a.Jmp(done)
	})
}

// privateMethod compiles OpDefPrivate for a method or accessor, which the
// private name has.
func (c *jitCompiler) privateMethod(pc int, in *instr) {
	c.settle(1)
	c.reserve(2, 0)
	a, s := c.a, c.slow(pc)
	sym, e := c.pop(), c.pop()
	c.stack = c.stack[:len(c.stack)+1]
	if !sym.inMem() || sym.num {
		a.Jmp(s.label())
		return
	}
	o, p, k := c.allocP(), c.allocP(), cacheOff(in.b)
	c.object(o, e, s)
	c.privateKey(sym, s)
	b, off := c.address(sym, p)
	a.Ld64(p, b, off+offP)
	a.Ld64(jT1, o, offObjShape)
	a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, s.label())
	a.Ld32(jT1, jCaches, k+offCacheIdx)
	a.Br32(masm.NE, jT1, jT2, s.label())
	c.addField(o, k, entry{how: inMemory, reg: uint8(p), idx: offSymbolMember}, s)
}

// privateKey loads the Atom of the private name e into T2.
func (c *jitCompiler) privateKey(e entry, s *slowPath) {
	a := c.a
	if !e.inMem() || e.num {
		a.Jmp(s.label())
		return
	}
	b, o := c.address(e, jT0)
	c.kindAt(masm.NE, b, o, KindSymbol, s.label())
	a.Ld64(jT2, b, o+offP)
	a.Ld32(jT2, jT2, offSymbolAtom)
}

func (c *jitCompiler) getPrivate(pc int, in *instr) {
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	sym, e := c.pop(), c.pop()
	if in.op == OpGetPrivate2 {
		c.stack = c.stack[:len(c.stack)+1]
	}
	o := c.allocP()
	c.object(o, e, s)
	done := a.NewLabel()
	c.privateSlot(o, sym, cacheOff(in.b), 0, s)
	a.Bind(done)
	c.push(entry{how: inMemory, reg: uint8(o)})
}

func (c *jitCompiler) putPrivate(pc int, in *instr) {
	c.settle(3)
	c.reserve(1, 0)
	s := c.slow(pc)
	v, sym, e := c.pop(), c.pop(), c.pop()
	o := c.allocP()
	c.object(o, e, s)
	c.privateSlot(o, sym, cacheOff(in.b), sharedPut, s)
	c.store(o, 0, v, false)
}

// privateSlot has the object o become the address of its private field sym.
func (c *jitCompiler) privateSlot(o masm.R, sym entry, k int32, key uint64, s *slowPath) {
	a := c.a
	other, done := a.NewLabel(), a.NewLabel()
	c.privateKey(sym, s)
	a.Ld64(jT1, o, offObjShape)
	a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, other)
	a.Ld32(jT1, jCaches, k+offCacheEpoch)
	a.Br32(masm.NE, jT1, jT2, other)
	a.Ld64(jT0, o, offObjSlots)
	a.Ld32S(jT1, jCaches, k+offCacheIdx)
	a.AddMul16(o, jT0, jT1)
	a.Bind(done)
	stub := jitStubs.get
	if key != 0 {
		stub = jitStubs.put
	}
	c.shared(other, o, key, stub, s, done)
}

// fieldInit compiles OpFieldInit.
func (c *jitCompiler) fieldInit(pc int, in *instr) {
	a, s := c.a, c.slow(pc)
	e := c.pop()
	c.flush()
	c.object(jT0, e, s)
	a.Ld64(jT0, jT0, offObjClosure+offCloFieldInit)
	c.stack = c.stack[:len(c.stack)-1]
	a.Br64Imm(masm.EQ, jT0, 0, c.target(in.a))
	c.stack = c.stack[:len(c.stack)+1]
	c.pushObject()
}

// getArgument compiles arguments[i].
func (c *jitCompiler) getArgument(pc int, mapped bool) {
	c.reserve(1, 1)
	a, s := c.a, c.slow(pc)
	key, params := c.pop(), 0
	if mapped {
		params = int(c.fc.nparams)
	}
	if key.how == isConst && key.num {
		if n := key.val.num(); n >= 0 && n < float64(params) && n == math.Trunc(n) {
			// (into the stack, which is where Go would leave it)
			a.BrMem64Imm(masm.LS, jFrame, offFrameArgs+ptrSize, int32(n), s.label())
			c.store(c.home(), c.slotOff(len(c.stack)), entry{how: inLocal, idx: int32(n)}, false)
			c.push(entry{})
			return
		}
	}
	i := c.index(key, s)
	a.Br64Mem(masm.HS, i, jFrame, offFrameArgs+ptrSize, s.label())
	if params > 0 { // (the first are the parameters)
		a.Br64Imm(masm.LO, i, int32(params), s.label())
	}
	p := c.allocP()
	a.Ld64(p, jFrame, offFrameArgs)
	a.AddMul16(p, p, i)
	c.push(entry{how: inMemory, reg: uint8(p)})
}

// elem compiles the access to an element of an array or typed array: its key
// is a number.
func (c *jitCompiler) elem(pc int, in *instr) {
	put := in.op == OpPutElem
	if put {
		c.settle(3)
	}
	c.reserve(1, 3)
	a, s := c.a, c.slow(pc)
	var seen uint8
	if c.seen != nil {
		seen = c.seen[pc]
	}
	named := seen == seenOther
	if named {
		seen = 0
	}
	kind := taKind(seen &^ (seenTyped | seenAny))
	s.generic = named || seen&seenAny != 0 || !kind.compiled()
	var v entry
	if put {
		v = c.pop()
	}
	key, e := c.pop(), c.pop()
	o := c.allocP()
	done, found := a.NewLabel(), a.NewLabel()
	if named && key.inMem() && !key.num && key.how != isShared {
		c.namedElem(o, e, key, put, s, found)
	}
	i := c.index(key, s)
	typed := seen&seenTyped != 0 && kind.compiled()
	if !put && !typed && e.inMem() && !e.num {
		c.stringElem(o, e, i, len(c.stack), in.op == OpGetElem2, s, done)
	} else {
		c.object(o, e, s)
	}
	if in.op == OpGetElem2 {
		c.stack = c.stack[:len(c.stack)+1]
	}
	if typed {
		a.BrMem8Imm(masm.NE, o, offObjClass, int32(classTypedArray), s.label())
		c.typedElem(o, i, kind, s)
		if put {
			c.typedStore(o, kind, v, s)
		} else {
			c.typedLoad(o, kind, s)
		}
		return
	}
	if seen == seenMixed {
		c.typedElems(o, i, put, v, s, done)
	}
	a.Ld16(jT0, o, offObjFlags)
	a.BrBits(masm.EQ, jT0, uint32(objFastArray), s.label())
	a.BrBits(masm.NE, jT0, uint32(objExotic), s.label())
	beyond, hole := a.NewLabel(), a.NewLabel()
	a.Br64Mem(masm.HS, i, o, offObjArr+ptrSize, beyond)
	a.Ld64(jT0, o, offObjArr)
	a.AddMul16(jT0, jT0, i)
	c.kindAt(masm.EQ, jT0, 0, kindEmpty, hole)
	a.Mov(o, jT0)
	a.Bind(found)
	c.outOfLine(func() {
		// an element that the array does not have, nor what it inherits from
		bare := func() {
			a.BrMem8Imm(masm.NE, o, offObjClass, int32(classArray), s.label())
			a.Ld64(jT0, o, offObjProto)
			a.CallAbs(jitStubs.bare)
			a.Br64Imm(masm.EQ, jT0, 0, s.label())
		}
		a.Bind(beyond)
		if !put {
			// (what is no index is the name of a property)
			a.Br64Imm(masm.LT, i, 0, s.label())
			a.Br64Imm(masm.GE, i, math.MaxInt32, s.label())
			a.Bind(hole)
			bare()
			a.MovImm(o, uint64(uintptr(unsafe.Pointer(&undefinedValue))))
			a.Jmp(found)
			return
		}
		if in.c != 0 { // (to define it, what the array inherits from does not matter)
			bare = func() { a.BrMem8Imm(masm.NE, o, offObjClass, int32(classArray), s.label()) }
		}
		a.Br64Mem(masm.NE, i, o, offObjArr+ptrSize, s.label())
		a.Br64Mem(masm.GE, i, o, offObjArr+2*ptrSize, s.label())
		a.Ld16(jT0, o, offObjFlags)
		a.BrBits(masm.EQ, jT0, uint32(objExtensible), s.label())
		a.BrBits(masm.NE, jT0, uint32(objLengthReadonly), s.label())
		bare()
		a.AddImm(jT0, i, 1)
		a.St64(o, offObjArr+ptrSize, jT0)
		place := a.NewLabel()
		a.Bind(place)
		a.Ld64(jT0, o, offObjArr)
		a.AddMul16(o, jT0, i)
		a.Jmp(found)

		a.Bind(hole)
		a.Ld16(jT0, o, offObjFlags)
		a.BrBits(masm.EQ, jT0, uint32(objExtensible), s.label())
		bare()
		a.Jmp(place)
	})
	s.label()
	if put {
		c.store(o, 0, v, false)
		a.Bind(done)
		return
	}
	a.Bind(done)
	c.push(entry{how: inMemory, reg: uint8(o)})
}

// in compiles key in object, for an element of an array.
func (c *jitCompiler) in(pc int, in *instr) bool {
	n := len(c.stack)
	if key := c.stack[n-2]; c.noted(pc) || key.how == isShared || key.how == isConst && !key.num {
		return c.step(pc, in)
	}
	c.reserve(1, 1)
	a, s := c.a, c.slow(pc)
	e, key := c.pop(), c.pop()
	o := c.allocP()
	i := c.index(key, s)
	c.object(o, e, s)
	a.Ld16(jT0, o, offObjFlags)
	a.BrBits(masm.EQ, jT0, uint32(objFastArray), s.label())
	a.BrBits(masm.NE, jT0, uint32(objExotic), s.label())
	hole, done := a.NewLabel(), a.NewLabel()
	a.Br64Mem(masm.HS, i, o, offObjArr+ptrSize, s.label())
	a.Ld64(jT0, o, offObjArr)
	a.AddMul16(jT0, jT0, i)
	c.kindAt(masm.EQ, jT0, 0, kindEmpty, hole)
	a.MovImm(o, 1)
	a.Bind(done)
	c.outOfLine(func() {
		a.Bind(hole)
		a.BrMem8Imm(masm.NE, o, offObjClass, int32(classArray), s.label())
		a.Ld64(jT0, o, offObjProto)
		a.CallAbs(jitStubs.bare)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		a.MovImm(o, 0)
		a.Jmp(done)
	})
	c.push(entry{how: inBool, reg: uint8(o)})
	return false
}

// stringElem is object for the e of e[i], with the case that it is a string,
// out of line: that goes on at done, with o the address of the character.
func (c *jitCompiler) stringElem(o masm.R, e entry, i masm.R, height int, keep bool, s *slowPath, done masm.Label) {
	a := c.a
	if keep {
		height++
	}
	slot := c.slotOff(height)
	str, wide, char := a.NewLabel(), a.NewLabel(), a.NewLabel()
	b, off := c.address(e, o)
	c.kindAt(masm.NE, b, off, KindObject, str)
	a.Ld64(o, b, off+offP)
	s.label()
	c.outOfLine(func() {
		a.Bind(str)
		c.kindAt(masm.NE, b, off, KindString, s.label())
		a.Ld64(jT0, b, off+offP)
		a.BrMem8Imm(masm.EQ, jT0, offStringForm, int32(stringRope), s.label())
		a.Ld32(jT2, jT0, offStringN)
		a.Br64(masm.HS, i, jT2, s.label())
		a.Ld64(jT2, jT0, offStringP)
		a.Add(jT2, jT2, i)
		a.BrMem8Imm(masm.EQ, jT0, offStringForm, int32(stringWide), wide)
		a.Ld8(jT0, jT2, 0)
		a.Bind(char)
		c.charString(s)
		c.storeKind(c.home(), slot, KindString)
		a.AddImm(o, c.home(), slot)
		a.Jmp(done)
		a.Bind(wide)
		a.Add(jT2, jT2, i)
		a.Ld16(jT0, jT2, 0)
		a.Jmp(char)
	})
}

// namedElem emits the lookup of the property of e that a string or symbol
// names, whose address is in o at found then.
func (c *jitCompiler) namedElem(o masm.R, e, key entry, put bool, s *slowPath, found masm.Label) {
	a := c.a
	str, sym, look := a.NewLabel(), a.NewLabel(), a.NewLabel()
	b, off := c.address(key, jT0)
	a.Ld64(jT1, b, off+offN)
	a.Br64Imm(masm.EQ, jT1, int32(KindString), str)
	a.Br64Imm(masm.EQ, jT1, int32(KindSymbol), sym)
	s.label()
	c.outOfLine(func() {
		a.Bind(str)
		b, off := c.address(key, jT0)
		a.Ld64(jT2, b, off+offP)
		a.Ld32(jT2, jT2, offStringAtom)
		a.Jmp(look)
		a.Bind(sym)
		b, off = c.address(key, jT0)
		a.Ld64(jT2, b, off+offP)
		a.Ld32(jT2, jT2, offSymbolAtom)
		a.Bind(look)
		a.Br32Imm(masm.LE, jT2, 0, s.label()) // not known, or an index
		how, stub := uint64(0), jitStubs.get
		if put {
			how, stub = sharedPut, jitStubs.put
		}
		c.object(o, e, s)
		a.Mov(jT0, o)
		a.MovImm(jT3, how)
		a.AddShl(jT3, jT3, jT2, 2)
		a.CallAbs(stub)
		a.Br64Imm(masm.EQ, jT0, 0, s.label())
		if !put {
			c.kindAt(masm.EQ, jT0, 0, kindAccessor, s.label())
		}
		a.Mov(o, jT0)
		a.Jmp(found)
	})
}

// undefinedValue is where compiled code finds the value of what is not there.
var undefinedValue Value

// compiled says that compiled code has the elements of such arrays.
func (k taKind) compiled() bool { return k <= taFloat64 && k != taFloat16 }

// typedElem has o, a typed array of the kind, become the address of its
// element i. (T0 and T2)
func (c *jitCompiler) typedElem(o, i masm.R, kind taKind, s *slowPath) {
	a := c.a
	a.BrMem8Imm(masm.NE, o, offTyped, int32(kind), s.label())
	c.typedAddress(o, i, kind, s)
}

func (c *jitCompiler) typedAddress(o, i masm.R, kind taKind, s *slowPath) {
	a := c.a
	a.Br64Mem(masm.HS, i, o, offTypedPlain, s.label())
	a.Ld64(jT0, o, offTypedStore)
	a.Ld64(jT2, o, offTypedOffset)
	a.Ld64(jT0, jT0, offBufferData)
	a.Br64Imm(masm.EQ, jT0, 0, s.label()) // (it is detached)
	a.Add(o, jT0, jT2)
	a.AddShl(o, o, i, uint8(bits.TrailingZeros(uint(taSizes[kind]))))
}

// typedLoad pushes the element of a typed array at p.
func (c *jitCompiler) typedLoad(p masm.R, kind taKind, s *slowPath) {
	a := c.a
	e := entry{how: inInt, num: true, reg: uint8(p)}
	switch kind {
	case taInt8:
		a.Ld8S(p, p, 0)
	case taUint8, taUint8C:
		a.Ld8(p, p, 0)
	case taInt16:
		a.Ld16S(p, p, 0)
	case taUint16:
		a.Ld16(p, p, 0)
	case taInt32:
		a.Ld32(p, p, 0)
	default:
		f := c.allocF()
		switch kind {
		case taUint32:
			a.Ld32(p, p, 0)
			a.CvtF(f, p)
		case taFloat32:
			a.LdF32(f, p, 0)
		case taFloat64:
			a.LdF(f, p, 0)
			c.anyNaN(f)
		}
		whole := perhapsWhole
		if kind == taUint32 {
			whole = checkedWhole
		}
		c.result(f, s, whole)
		return
	}
	if s.generic {
		c.store(c.home(), c.slotOff(len(c.stack)), e, false)
		e = entry{}
	}
	c.push(e)
}

// anyNaN makes f, if it is a NaN, one that a Value can have (see
// numberBits).
func (c *jitCompiler) anyNaN(f masm.F) {
	a := c.a
	nan, done := a.NewLabel(), a.NewLabel()
	a.BrF(masm.FNE, f, f, nan)
	a.Bind(done)
	c.outOfLine(func() {
		a.Bind(nan)
		a.MovFImm(f, math.NaN())
		a.Jmp(done)
	})
}

// typedStore stores v to the element of a typed array at p.
func (c *jitCompiler) typedStore(p masm.R, kind taKind, v entry, s *slowPath) {
	a := c.a
	switch kind {
	case taFloat32:
		a.StF32(p, 0, c.float(v, s))
	case taFloat64:
		a.StF(p, 0, c.float(v, s))
	case taUint8C:
		f := c.float(v, s)
		done, low, high := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.MovFImm(jF1, 0)
		a.BrF(masm.FNGT, f, jF1, low)
		a.MovFImm(jF1, 255)
		a.BrF(masm.FGE, f, jF1, high)
		a.NearF(jT0, f)
		a.St8(p, 0, jT0)
		a.Bind(done)
		c.outOfLine(func() {
			for _, x := range []struct {
				l masm.Label
				v uint64
			}{{low, 0}, {high, 255}} {
				a.Bind(x.l)
				a.MovImm(jT0, x.v)
				a.St8(p, 0, jT0)
				a.Jmp(done)
			}
		})
	default:
		r := c.int32Of(v, jT0, s)
		switch taSizes[kind] {
		case 1:
			a.St8(p, 0, r)
		case 2:
			a.St16(p, 0, r)
		case 4:
			a.St32(p, 0, r)
		}
	}
}

// typedElems emits, out of line, the access to element i of o, if that is a
// typed array of whatever kind. It goes on at done: with the store of v done
// if put, or with o the address of the value.
func (c *jitCompiler) typedElems(o, i masm.R, put bool, v entry, s *slowPath, done masm.Label) {
	a := c.a
	typed := a.NewLabel()
	a.BrMem8Imm(masm.EQ, o, offObjClass, int32(classTypedArray), typed)
	s.label()
	slot := c.slotOff(len(c.stack))
	var fv masm.F
	if put {
		// (it is a number for stores that are not slow)
		fv = c.allocF()
	}
	c.outOfLine(func() {
		a.Bind(typed)
		if put {
			if !v.inMem() && !v.num {
				a.Jmp(s.label())
				return
			}
			switch {
			case v.how == inFloat:
				a.MovF(fv, masm.F(v.reg))
			case v.how == inInt:
				a.CvtF32(fv, masm.R(v.reg))
			case v.how == isConst:
				a.MovFImm(fv, v.val.num())
			default:
				b, off := c.address(v, jT0)
				c.kindAt(masm.NE, b, off, KindNumber, s.label())
				a.LdNum(fv, b, off+offN)
			}
		}
		for kind := range numTypedArrayKinds {
			if !kind.compiled() {
				continue
			}
			next := a.NewLabel()
			a.BrMem8Imm(masm.NE, o, offTyped, int32(kind), next)
			c.typedAddress(o, i, kind, s)
			if put {
				c.typedStore(o, kind, entry{how: inFloat, num: true, reg: uint8(fv)}, s)
			} else {
				switch kind {
				case taUint32:
					a.Ld32(o, o, 0)
					a.CvtF(jF1, o)
				case taFloat32:
					a.LdF32(jF1, o, 0)
				case taFloat64:
					a.LdF(jF1, o, 0)
					c.anyNaN(jF1)
				default:
					switch kind {
					case taInt8:
						a.Ld8S(o, o, 0)
					case taUint8, taUint8C:
						a.Ld8(o, o, 0)
					case taInt16:
						a.Ld16S(o, o, 0)
					case taUint16:
						a.Ld16(o, o, 0)
					case taInt32:
						a.Ld32(o, o, 0)
					}
					a.CvtF32(jF1, o)
				}
				c.store(c.home(), slot, entry{how: inFloat, num: true, reg: uint8(jF1)}, false)
				a.AddImm(o, c.home(), slot)
			}
			a.Jmp(done)
			a.Bind(next)
		}
		a.Jmp(s.label())
	})
}

// ---------------------------------------------------------------------------
// calls

// away stores the frame's state for a call, except for the stack of height
// sp.
func (c *jitCompiler) away(pc, sp int) (back masm.Label) {
	a := c.a
	back = a.NewLabel()
	if c.place != 0 {
		a.St64Imm(jFrame, offFramePC, c.framePC)
		a.St32Imm(jFrame, offFrameInl, c.place)
	} else {
		a.St64Imm(jFrame, offFramePC, int32(pc))
	}
	a.St64Imm(jFrame, offFrameSP, int32(sp))
	a.LeaLabel(jT0, back)
	a.St64(jFrame, offFrameRet, jT0)
	return back
}

// comeBack is where the call that away was for returns to, after the
// jitExit for when Go has to perform it.
func (c *jitCompiler) comeBack(back masm.Label, pc, sp int) {
	c.exitData(pc, sp)
	c.a.Bind(back)
}

// exitCall leaves for Go to perform a call.
func (c *jitCompiler) exitCall() {
	c.a.Ld64(jT0, jFrame, offFrameRet)
	c.a.AddImm(jT0, jT0, -exitSize)
	c.a.Jmp(c.out)
}

func (c *jitCompiler) call(pc int, in *instr) {
	if t := c.calls[pc]; t != nil && c.inlineCall(pc, in, t) {
		return
	}
	if c.inl != nil {
		c.callInline(pc, in)
		return
	}
	if c.seen != nil && c.seen[pc] > seenOther && c.intrinsic(pc, in, intrinsic(c.seen[pc])) {
		return
	}
	c.flush()
	base := len(c.stack) - int(in.a) - 2
	c.jumpToCall(pc, int(in.a), base)
	c.storeReturned(base)
	c.returned(base)
}

// jumpToCall emits a call: the function is entry base+1 of the stack.
func (c *jitCompiler) jumpToCall(pc, argc, base int) {
	a := c.a
	back := c.away(pc, base+2+argc)
	a.MovImm(jT0, uint64(argc))
	a.AddImm(jT1, c.home(), c.slotOff(base))
	a.JmpAbs(jitStubs.call)
	c.comeBack(back, pc, base+2+argc)
}

// slowCall is slow for a call: if it is not of the function that the code is
// for, or not with values that it can do, it is an ordinary call.
func (c *jitCompiler) slowCall(pc int) *slowPath {
	s := c.slow(pc)
	s.call = true
	return s
}

// callAnyway emits the code of a slowCall.
func (c *jitCompiler) callAnyway(s *slowPath) {
	argc := int(c.fc.code[s.pc].a)
	base := s.sp - argc - 2
	c.flushSlots(s.first, s.stack, true)
	if c.fc.code[s.pc].op == OpNew {
		base++
		c.jumpToConstruct(s.pc, base, argc, false)
		c.storeConstructed(base)
	} else {
		c.jumpToCall(s.pc, argc, base)
		c.storeReturned(base)
	}
	c.goOn(s.pc + 1)
}

// goOn has the code go on at pc where it does after stepOp. The frame has to
// be there too, as then: if what the code expects does not hold there the
// interpreter takes over from the frame, and would do again what is done.
func (c *jitCompiler) goOn(pc int) {
	c.a.St64Imm(jFrame, offFramePC, int32(pc))
	c.a.St64Imm(jFrame, offFrameSP, c.depth[pc])
	c.a.Jmp(c.entry[pc])
}

// construct compiles OpNew, or OpSuperCall if super: base is the entry of the
// constructor.
func (c *jitCompiler) construct(pc, base, argc int, super bool) {
	c.flush()
	c.jumpToConstruct(pc, base, argc, super)
	c.constructed(base)
}

func (c *jitCompiler) jumpToConstruct(pc, base, argc int, super bool) {
	a := c.a
	sp := base + 1 + argc
	if super {
		sp++
	}
	back := c.away(pc, sp)
	slow := a.NewLabel()
	slot := func(i int) int32 { return c.slotOff(base + i) }
	c.kindAt(masm.NE, jBase, slot(0), KindObject, slow)
	a.Ld64(jT2, jBase, slot(0)+offP)
	args := 1
	if super {
		args = 2
		a.Ld16(masm.P(1), jT2, offObjFlags)
		a.BrBits(masm.NE, masm.P(1), uint32(objExotic), slow)
		a.Ld64(jT2, jT2, offObjProto)
		a.Br64Imm(masm.EQ, jT2, 0, slow)
		c.kindAt(masm.NE, jBase, slot(1), KindObject, slow)
		a.Ld64(masm.P(1), jBase, slot(1)+offP)
	} else {
		a.Mov(masm.P(1), jT2)
	}
	a.MovImm(jT0, uint64(argc))
	a.AddImm(jT1, jBase, slot(args))
	a.AddImm(jT3, jBase, slot(0))
	a.JmpAbs(jitStubs.construct)
	c.outOfLine(func() {
		a.Bind(slow)
		c.exitCall()
	})
	c.comeBack(back, pc, sp)
}

// callSpread compiles OpCallSpread, and OpSuperCall with the function's own
// arguments. If there are not many elements, of an ordinary array, the
// arguments are put above the operands, for a call as any other. The operands
// stay for Go, which does it otherwise.
func (c *jitCompiler) callSpread(pc int, in *instr) {
	n, src := masm.P(2), masm.P(3)
	c.flush()
	a, sp, mode := c.a, len(c.stack), in.c
	base, end := sp-int(in.a)-3, sp-1
	if in.op == OpSuperCall {
		base, end, mode = sp-2, sp, spreadSuper
	}
	back, leave := c.away(pc, sp), a.NewLabel()
	a.BrMem32Imm(masm.NE, jState, offJitBarrier, 0, leave)
	for i := range 2 {
		if mode != spreadCall {
			c.kindAt(masm.NE, jBase, c.slotOff(base+i), KindObject, leave)
		}
	}
	if in.op == OpSuperCall {
		a.Ld64(src, jFrame, offFrameArgs)
		a.Ld64(n, jFrame, offFrameArgs+ptrSize)
	} else {
		c.kindAt(masm.NE, jBase, c.slotOff(end), KindObject, leave)
		a.Ld64(jT0, jBase, c.slotOff(end)+offP)
		a.CallAbs(jitStubs.plain)
		a.Br64Imm(masm.EQ, jT0, 0, leave)
		a.Ld64(src, jT0, offObjArr)
		a.Ld64(n, jT0, offObjArr+ptrSize)
	}
	a.Br64Imm(masm.GT, n, spreadRoom, leave)
	from, to := base, sp
	if mode != spreadCall {
		from += 2
	}
	for ; from < end; from, to = from+1, to+1 {
		for off := int32(0); off < valSize; off += 8 {
			a.Ld64(jT0, jBase, c.slotOff(from)+off)
			a.St64(jBase, c.slotOff(to)+off, jT0)
		}
	}
	loop, done := a.NewLabel(), a.NewLabel()
	a.AddImm(jT2, jBase, c.slotOff(to))
	a.Mov(jT3, n)
	a.Bind(loop)
	a.Br64Imm(masm.EQ, jT3, 0, done)
	a.Ld64(jT1, src, offN)
	a.Br64Imm(masm.EQ, jT1, int32(kindEmpty), leave)
	a.Ld64(jT0, src, offP)
	a.St64(jT2, offN, jT1)
	a.St64(jT2, offP, jT0)
	a.AddImm(src, src, valSize)
	a.AddImm(jT2, jT2, valSize)
	a.AddImm(jT3, jT3, -1)
	a.Jmp(loop)
	a.Bind(done)
	a.Mov(jT0, n)
	a.AddImm(jT0, jT0, in.a)
	a.AddImm(jT1, jBase, c.slotOff(sp))
	if mode == spreadCall {
		a.JmpAbs(jitStubs.call)
	} else {
		a.Ld64(jT2, jBase, c.slotOff(base)+offP)
		if mode == spreadSuper {
			a.Ld16(jT3, jT2, offObjFlags)
			a.BrBits(masm.NE, jT3, uint32(objExotic), leave)
			a.Ld64(jT2, jT2, offObjProto)
			a.Br64Imm(masm.EQ, jT2, 0, leave)
		}
		a.Ld64(masm.P(1), jBase, c.slotOff(base+1)+offP)
		a.AddImm(jT3, jBase, c.slotOff(base))
		a.JmpAbs(jitStubs.construct)
	}
	c.outOfLine(func() {
		a.Bind(leave)
		c.exitCall()
	})
	c.comeBack(back, pc, sp)
	if mode == spreadCall {
		c.storeReturned(base)
		c.returned(base)
		return
	}
	c.constructed(base)
}

// apply compiles OpApply, a call with an array of arguments. Go pushes the
// frame.
func (c *jitCompiler) apply(pc int, in *instr) {
	c.flush()
	base := len(c.stack) - 3
	back := c.away(pc, len(c.stack))
	c.exitCall()
	c.comeBack(back, pc, len(c.stack))
	if in.a == 0 {
		c.storeReturned(base)
		c.returned(base)
		return
	}
	c.constructed(base)
}

// constructed is where a constructor returns to.
func (c *jitCompiler) constructed(base int) {
	c.storeConstructed(base)
	c.returned(base)
}

// storeConstructed is storeReturned for a constructor: the new object, if
// that is not what it returned, is in the slot already.
func (c *jitCompiler) storeConstructed(base int) {
	done := c.a.NewLabel()
	c.a.Br64Imm(masm.NE, jT1, int32(KindObject), done)
	c.storeReturned(base)
	c.a.Bind(done)
}

// storeReturned stores what a call returned as entry base.
func (c *jitCompiler) storeReturned(base int) {
	a, off := c.a, c.slotOff(base)
	a.St64(jBase, off+offN, jT1)
	c.storePointer(jBase, off+offP, true, barrierCheck)
}

// returned is for after a call whose result is entry base.
func (c *jitCompiler) returned(base int) {
	c.stack = append(c.stack[:base], entry{})
	c.dropFloats()
	c.resumes = true
}

// ---------------------------------------------------------------------------
// arithmetic

func (c *jitCompiler) mod(pc int) {
	c.reserve(1, 4)
	a, s := c.a, c.slowNum(pc)
	y, x := c.pop(), c.pop()
	whole := c.wholeResult(x, y)
	fx, fy := c.float(x, s), c.float(y, s)
	p := c.allocP()
	other, done, finish, slow := a.NewLabel(), a.NewLabel(), a.NewLabel(), s.label()
	// natural numbers (see jsMod)
	exact := func(d masm.R, f masm.F) {
		a.TruncF(d, f, other)
		a.Br64Imm(masm.LE, d, 0, other)
		a.CvtF(jF1, d)
		a.BrF(masm.FNE, jF1, f, other)
	}
	exact(p, fy)
	exact(jT0, fx)
	wide := a.NewLabel()
	a.Br64Imm(masm.GT, p, math.MaxInt32, wide)
	a.Br64Imm(masm.GT, jT0, math.MaxInt32, wide)
	a.Rem32(p) // (much faster than Rem64 on many processors)
	a.Bind(done)
	f := c.allocF()
	a.CvtF(f, jT2)
	a.Bind(finish)
	g := c.allocF()
	c.outOfLine(func() {
		a.Bind(other)
		if !masm.CanFuse || !masm.CanRound {
			c.modSmall(f, g, fx, fy, finish, slow)
			return
		}
		// The steps of jsMod for all numbers whose quotient has at most 53
		// bits. (No comparison holds for NaN, which is Go's then.)
		divide, positive := a.NewLabel(), a.NewLabel()
		a.AbsF(jF0, fx)
		a.AbsF(jF1, fy)
		a.BrF(masm.FNLT, jF0, jF1, divide)
		a.MovF(f, fx)
		a.Jmp(finish)
		a.Bind(divide)
		a.DivF(f, jF0, jF1)
		a.RoundF(f, f, masm.Truncate)
		a.MovFImm(g, 1<<53)
		a.BrF(masm.FNLT, f, g, slow)
		a.MulSubF(g, jF0, f, jF1)
		a.MovFImm(jF0, 0)
		a.BrF(masm.FNLT, g, jF0, positive)
		a.AddF(g, g, jF1)
		a.Bind(positive)
		a.MovF(f, g)
		a.BrF(masm.FNLT, fx, jF0, finish)
		a.NegF(f, f)
		a.Jmp(finish)
	})
	c.outOfLine(func() {
		a.Bind(wide)
		a.MovImm(jT1, 1<<53)
		a.Br64(masm.GE, p, jT1, slow)
		a.Rem64(p)
		a.Jmp(done)
	})
	c.result(f, s, whole)
}

// modSmall is what mod does with other numbers without MulSubF: y must be an
// integer of 20 bits, and the quotient have at most 32. The product of these
// is exact.
func (c *jitCompiler) modSmall(f, g, fx, fy masm.F, finish, slow masm.Label) {
	a := c.a
	divide, positive := a.NewLabel(), a.NewLabel()
	a.AbsF(jF0, fx)
	a.AbsF(jF1, fy)
	a.BrF(masm.FNLT, jF0, jF1, divide)
	a.MovF(f, fx)
	a.Jmp(finish)
	a.Bind(divide)
	a.TruncF(jT0, jF1, slow)
	a.Br64Imm(masm.GE, jT0, 1<<20, slow)
	a.CvtF(f, jT0)
	a.BrF(masm.FNE, f, jF1, slow)
	a.DivF(f, jF0, jF1)
	a.TruncF(jT0, f, slow)
	a.MovImm(jT1, 1<<32)
	a.Br64(masm.GE, jT0, jT1, slow)
	a.CvtF(f, jT0)
	a.MulF(f, f, jF1)
	a.SubF(g, jF0, f)
	a.MovFImm(jF0, 0)
	a.BrF(masm.FNLT, g, jF0, positive)
	a.AddF(g, g, jF1)
	a.Bind(positive)
	a.MovF(f, g)
	a.BrF(masm.FNLT, fx, jF0, finish)
	a.NegF(f, f)
	a.Jmp(finish)
}

func (c *jitCompiler) bits(pc int, in *instr) {
	c.reserve(1, 2)
	a, s := c.a, c.slowNum(pc)
	d := masm.R(0)
	unsigned := false
	if in.op == OpBitNot {
		x := c.int32Of(c.pop(), jT0, s)
		d = c.allocP()
		a.Xor32Imm(d, x, -1)
	} else {
		y, x := c.pop(), c.pop()
		if x.how == isConst && x.num && (in.op == OpBitAnd || in.op == OpBitOr || in.op == OpBitXor) {
			x, y = y, x
		}
		rx := c.int32Of(x, jT0, s)
		if y.how == isConst && y.num {
			n := toInt32f(y.val.num())
			d = c.allocP()
			switch in.op {
			case OpBitAnd:
				a.And32Imm(d, rx, n)
			case OpBitOr:
				a.Or32Imm(d, rx, n)
			case OpBitXor:
				a.Xor32Imm(d, rx, n)
			case OpShl:
				a.Shift32Imm(masm.Shl, d, rx, uint8(n&31))
			case OpSar:
				a.Shift32Imm(masm.Sar, d, rx, uint8(n&31))
			case OpShr:
				a.Shift32Imm(masm.Shr, d, rx, uint8(n&31))
				unsigned = n&31 == 0
			}
		} else {
			ry := c.int32Of(y, jT1, s)
			d = c.allocP()
			switch in.op {
			case OpBitAnd:
				a.And32(d, rx, ry)
			case OpBitOr:
				a.Or32(d, rx, ry)
			case OpBitXor:
				a.Xor32(d, rx, ry)
			case OpShl:
				a.Shift32(masm.Shl, d, rx, ry)
			case OpSar:
				a.Shift32(masm.Sar, d, rx, ry)
			case OpShr:
				a.Shift32(masm.Shr, d, rx, ry)
				unsigned = true
			}
		}
	}
	switch {
	case unsigned:
		f := c.allocF()
		a.CvtF(f, d)
		c.result(f, s, alwaysWhole)
	case s.generic:
		c.store(c.home(), c.slotOff(len(c.stack)), entry{how: inInt, num: true, reg: uint8(d)}, false)
		c.push(entry{})
	default:
		whole := alwaysInt32
		if in.op == OpShr {
			whole = alwaysWhole
		}
		c.push(entry{how: inInt, num: true, whole: whole, reg: uint8(d)})
	}
}

// ---------------------------------------------------------------------------
// conditions

// A test emits a branch to yes or no. It returns which of the two is to
// follow its code; want is the one that would be better.
type test func(yes, no masm.Label, want bool) bool

// always is the test whose outcome is known.
func always(v bool) test { return func(_, _ masm.Label, _ bool) bool { return v } }

// target is where to jump to for the instruction at pc, with all values in
// memory.
func (c *jitCompiler) target(pc int32) masm.Label {
	// An optimizer fragment compiles one instruction. Its caller handles
	// both directions of the branch and joins the paths.
	if c.flow == nil {
		return c.labels[pc]
	}
	j := jump{to: pc, locals: slices.Clone(c.locals)}
	if int(pc) >= c.pc {
		c.jumps = append(c.jumps, j)
		return c.labels[pc]
	}
	// a loop
	j.back = new([]local)
	c.jumps = append(c.jumps, j)
	l := c.a.NewLabel()
	c.outOfLine(func() {
		c.a.Bind(l)
		c.fuel(pc)
		c.reload(*j.back, c.flow[pc].locals)
		c.a.Jmp(c.flow[pc].loop)
	})
	return l
}

// fuel emits the count of the iterations of the loop at pc, with all values
// in memory.
func (c *jitCompiler) fuel(pc int32) {
	a := c.a
	out := a.NewLabel()
	a.DecMem32(jState, offJitFuel, out)
	c.outOfLine(func() {
		a.Bind(out)
		a.St64Imm(jFrame, offFramePC, pc)
		a.St64Imm(jFrame, offFrameSP, c.depth[pc])
		a.St32Imm(jState, offJitReason, exitFuel)
		a.Leave(offJitLR)
	})
}

// outcome uses the outcome of t (the opposite if neg), which the
// instruction before c.pc has: in the jump that follows, or as a value.
func (c *jitCompiler) outcome(neg bool, s *slowPath, t test) {
	code := c.fc.code
	q, flip := c.pc, neg
	for q < len(code) && !c.leader[q] && code[q].op == OpNot {
		q++
		flip = !flip
	}
	if q < len(code) && !c.leader[q] {
		switch code[q].op {
		case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep:
			first := c.pc
			c.pc = q + 1
			c.jump(q, first, flip, s, nil, t)
			return
		}
	}
	c.reserve(1, 0)
	a := c.a
	p := c.allocP()
	yes, no, done := a.NewLabel(), a.NewLabel(), a.NewLabel()
	bit := func(v bool) uint64 {
		if v != neg {
			return 1
		}
		return 0
	}
	if t(yes, no, true) {
		a.Bind(yes)
		a.MovImm(p, bit(true))
		a.Jmp(done)
		a.Bind(no)
		a.MovImm(p, bit(false))
	} else {
		a.Bind(no)
		a.MovImm(p, bit(false))
		a.Jmp(done)
		a.Bind(yes)
		a.MovImm(p, bit(true))
	}
	a.Bind(done)
	c.push(entry{how: inBool, reg: uint8(p)})
}

// jump compiles the conditional jump at q for the outcome of t, or for the
// opposite if neg. first is the instruction where stepOp goes on after s,
// with the outcome on the stack. val is the value that is tested, where s
// performs the jump itself (nil: it is the outcome of what s performs).
func (c *jitCompiler) jump(q, first int, neg bool, s *slowPath, val *entry, t test) {
	a, in := c.a, &c.fc.code[q]
	truth := in.op == OpJmpTrue || in.op == OpJmpTrueKeep // of the value, to jump
	to, keep := in.a, false
	if in.op == OpJmpFalseKeep || in.op == OpJmpTrueKeep {
		to, keep = c.thread(in.a, truth)
	}
	c.flush()
	h := len(c.stack) // where the value would be
	taken, next := c.target(to), a.NewLabel()
	if keep {
		goal := taken
		taken = a.NewLabel()
		v := entry{how: isConst, val: Bool(truth)}
		if val != nil {
			v = *val
		}
		c.outOfLine(func() {
			a.Bind(taken)
			if v.how != inStack {
				c.store(c.home(), c.slotOff(h), v, false)
			}
			a.Jmp(goal)
		})
	}
	want := truth != neg // the outcome that jumps
	if want {
		if t(taken, next, false) {
			a.Jmp(taken)
		}
	} else {
		if !t(next, taken, true) {
			a.Jmp(taken)
		}
	}
	a.Bind(next)
	if !s.used || val != nil {
		return
	}
	// stepOp has performed what was tested: here comes the rest
	jumps := truth != ((q-first)%2 == 1) // (all between are OpNot)
	rest := a.NewLabel()
	c.entry[first] = rest
	after := c.pc
	c.outOfLine(func() {
		a.Bind(rest)
		cc := masm.NE
		if jumps {
			cc = masm.EQ
		}
		l := a.NewLabel()
		if keep && val != nil {
			panic("js: a tested value has been performed")
		}
		a.BrMem64Imm(cc, c.home(), c.slotOff(h)+offN, int32(kindTrue), l)
		c.goOn(after)
		a.Bind(l)
		if keep {
			c.store(c.home(), c.slotOff(h), entry{how: isConst, val: Bool(truth)}, false)
		}
		if int(to) < after {
			c.fuel(to)
		}
		c.goOn(int(to))
	})
}

// truthy tests ToBoolean(e).
func (c *jitCompiler) truthy(e entry, s *slowPath) test {
	a := c.a
	switch {
	case e.how == isConst:
		return always(toBoolean(e.val))
	case e.how == isShared:
		return always(toBoolean(e.val))
	case e.how == inBool:
		return func(yes, no masm.Label, want bool) bool {
			if want {
				a.Br32Imm(masm.EQ, masm.R(e.reg), 0, no)
			} else {
				a.Br32Imm(masm.NE, masm.R(e.reg), 0, yes)
			}
			return want
		}
	case e.how == inInt:
		return func(yes, no masm.Label, want bool) bool {
			a.Br32Imm(masm.EQ, masm.R(e.reg), 0, no)
			return true
		}
	case c.isNumber(e):
		f := c.float(e, s)
		return func(yes, no masm.Label, want bool) bool {
			a.MovFImm(jF1, 0)
			a.BrF(masm.FEQ, f, jF1, no)
			a.BrF(masm.FNE, f, f, no)
			return true
		}
	}
	return func(yes, no masm.Label, want bool) bool {
		b, o := c.address(e, jT1)
		obj, str := a.NewLabel(), a.NewLabel()
		a.Ld64(jT0, b, o+offN)
		a.Br64Imm(masm.EQ, jT0, int32(kindTrue), yes)
		a.Br64Imm(masm.LS, jT0, int32(KindBool), no) // (that is false)
		a.Br64Imm(masm.EQ, jT0, int32(KindObject), obj)
		a.Br64Imm(masm.EQ, jT0, int32(KindString), str)
		a.Br64Imm(masm.EQ, jT0, int32(KindBigInt), s.label())
		a.Br64Imm(masm.LO, jT0, numberBias, yes)
		a.LdNum(jF0, b, o+offN)
		a.MovFImm(jF1, 0)
		a.BrF(masm.FEQ, jF0, jF1, no)
		a.BrF(masm.FNE, jF0, jF0, no)
		a.Jmp(yes)
		a.Bind(str)
		a.Ld64(jT0, b, o+offP)
		a.BrMem32Imm(masm.EQ, jT0, offStringN, 0, no)
		a.Jmp(yes)
		a.Bind(obj)
		a.Ld64(jT0, b, o+offP)
		a.Ld16(jT0, jT0, offObjFlags)
		a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), no)
		return true
	}
}

// jumpNullish compiles OpJmpNotNullishKeep and OpJmpNullish.
func (c *jitCompiler) jumpNullish(pc int, in *instr) {
	a := c.a
	e := c.stack[len(c.stack)-1]
	nullish := e.how == isConst && e.val.IsNullish()
	known := !e.inMem() || c.isNumber(e) || e.how == isShared
	c.flush() // (the value stays, or it is in memory)
	n := len(c.stack)
	off := c.slotOff(n-1) + offN
	if in.op == OpJmpNullish {
		if known && !nullish {
			return
		}
		to := c.target(in.a)
		if known {
			a.Jmp(to)
		} else {
			a.BrMem64Imm(masm.LS, c.home(), off, int32(KindNull), to)
		}
		return
	}
	to := c.target(in.a)
	if known && !nullish {
		a.Jmp(to)
	} else if !known {
		a.BrMem64Imm(masm.HI, c.home(), off, int32(KindNull), to)
	}
	c.stack = c.stack[:n-1]
}

func (c *jitCompiler) compare(pc int, in *instr) {
	a := c.a
	x, y := c.stack[len(c.stack)-2], c.stack[len(c.stack)-1]
	isInt := func(e entry) bool {
		return e.how == inInt || e.how == isConst && e.num && float64(int32(e.val.num())) == e.val.num()
	}
	if isInt(x) && isInt(y) && (x.how == inInt || y.how == inInt) {
		y, x = c.pop(), c.pop()
		cc := map[Op]masm.Cond{OpLt: masm.LT, OpLe: masm.LE, OpGt: masm.GT, OpGe: masm.GE}[in.op]
		if x.how == isConst {
			x, y = y, x
			cc = map[Op]masm.Cond{OpLt: masm.GT, OpLe: masm.GE, OpGt: masm.LT, OpGe: masm.LE}[in.op]
		}
		c.outcome(false, c.slow(pc), func(yes, no masm.Label, want bool) bool {
			cond, to := cc, yes
			if want {
				cond, to = cc.Not(), no
			}
			if y.how == isConst {
				a.Br32Imm(cond, masm.R(x.reg), int32(y.val.num()), to)
			} else {
				a.Br32(cond, masm.R(x.reg), masm.R(y.reg), to)
			}
			return want
		})
		return
	}
	c.reserve(1, 3)
	s := c.slowNum(pc)
	y, x = c.pop(), c.pop()
	fx, fy := c.float(x, s), c.float(y, s)
	cc := map[Op]masm.FCond{OpLt: masm.FLT, OpLe: masm.FLE, OpGt: masm.FGT, OpGe: masm.FGE}[in.op]
	c.outcome(false, s, func(yes, no masm.Label, want bool) bool {
		if want {
			a.BrF(cc.Not(), fx, fy, no)
		} else {
			a.BrF(cc, fx, fy, yes)
		}
		return want
	})
}

// equal tests x === y, or x == y if loose.
func (c *jitCompiler) equal(x, y entry, loose bool, s *slowPath) test {
	a := c.a
	if x.how == isConst || x.how == isShared {
		x, y = y, x
	}
	if (x.how == isConst || x.how == isShared) && !(loose && x.val.Kind() != y.val.Kind()) {
		if y.how == isConst || y.how == isShared {
			return always(strictEquals(x.val, y.val))
		}
	}
	other := func(no masm.Label) masm.Label { // the types differ
		if loose {
			return s.label()
		}
		return no
	}
	if y.how == isConst && y.val.IsNullish() {
		switch {
		case x.how == isConst:
			return always(x.val.IsNullish())
		case !x.inMem() || c.isNumber(x) || x.how == isShared:
			return always(false)
		case !loose:
			return func(yes, no masm.Label, want bool) bool {
				b, o := c.address(x, jT0)
				if want {
					c.kindAt(masm.NE, b, o, y.val.Kind(), no)
				} else {
					c.kindAt(masm.EQ, b, o, y.val.Kind(), yes)
				}
				return want
			}
		}
		return func(yes, no masm.Label, want bool) bool {
			b, o := c.address(x, jT0)
			a.Ld64(jT1, b, o+offN)
			a.Br64Imm(masm.LS, jT1, int32(KindNull), yes)
			a.Br64Imm(masm.NE, jT1, int32(KindObject), no)
			a.Ld64(jT0, b, o+offP)
			a.Ld16(jT0, jT0, offObjFlags)
			a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), yes)
			return false
		}
	}
	nx, ny := c.isNumber(x), c.isNumber(y)
	if ny && !nx {
		x, y, nx, ny = y, x, ny, nx
	}
	floats := func(fx, fy masm.F) test {
		return func(yes, no masm.Label, want bool) bool {
			if want {
				a.BrF(masm.FNE, fx, fy, no)
			} else {
				a.BrF(masm.FEQ, fx, fy, yes)
			}
			return want
		}
	}
	switch {
	case nx && ny:
		if x.how == inInt && (y.how == inInt || y.how == isConst && float64(int32(y.val.num())) == y.val.num()) ||
			y.how == inInt && x.how == isConst && float64(int32(x.val.num())) == x.val.num() {
			if x.how == isConst {
				x, y = y, x
			}
			return func(yes, no masm.Label, want bool) bool {
				if y.how == isConst {
					a.Br32Imm(masm.EQ, masm.R(x.reg), int32(y.val.num()), yes)
				} else {
					a.Br32(masm.EQ, masm.R(x.reg), masm.R(y.reg), yes)
				}
				return false
			}
		}
		return floats(c.float(x, s), c.float(y, s))
	case nx:
		if !y.inMem() || y.how == isShared {
			if loose {
				break
			}
			return always(false)
		}
		fx := c.float(x, s)
		return func(yes, no masm.Label, want bool) bool {
			b, o := c.address(y, jT0)
			if loose {
				c.nullishAt(b, o, no)
			}
			c.kindAt(masm.NE, b, o, KindNumber, other(no))
			a.LdNum(jF1, b, o+offN)
			return floats(fx, jF1)(yes, no, want)
		}
	}
	if x.how == inBool && y.how == inBool {
		return func(yes, no masm.Label, want bool) bool {
			a.Br32(masm.EQ, masm.R(x.reg), masm.R(y.reg), yes)
			return false
		}
	}
	if y.how == inBool {
		x, y = y, x
	}
	if x.how == inBool && y.how == isConst && y.val.IsBool() {
		return func(yes, no masm.Label, want bool) bool {
			is := int32(0)
			if y.val.BoolValue() {
				is = 1
			}
			a.Br32Imm(masm.EQ, masm.R(x.reg), is, yes)
			return false
		}
	}
	if y.how == isConst && !y.val.IsBool() || !x.inMem() && !(x.how == inBool && y.inMem()) || !y.inMem() && y.how != isConst {
		// (what is left is rare)
		return func(yes, no masm.Label, want bool) bool {
			a.Jmp(s.label())
			return true
		}
	}
	if x.how == inBool {
		return func(yes, no masm.Label, want bool) bool {
			b, o := c.address(y, jT0)
			zero := a.NewLabel()
			if loose {
				c.nullishAt(b, o, no)
			}
			c.kindAt(masm.NE, b, o, KindBool, other(no))
			a.BrMem64Imm(masm.EQ, b, o+offN, int32(KindBool), zero)
			a.Br32Imm(masm.NE, masm.R(x.reg), 0, yes)
			a.Jmp(no)
			a.Bind(zero)
			a.Br32Imm(masm.EQ, masm.R(x.reg), 0, yes)
			return false
		}
	}
	if y.how == isConst { // true or false
		return func(yes, no masm.Label, want bool) bool {
			b, o := c.address(x, jT0)
			if loose {
				c.nullishAt(b, o, no)
				c.kindAt(masm.NE, b, o, KindBool, s.label())
			}
			a.BrMem64Imm(masm.EQ, b, o+offN, int32(y.val.n), yes)
			return false
		}
	}
	strings := func(yes, no masm.Label) { // T0 and T1
		a.Br64(masm.EQ, jT0, jT1, yes)
		a.Ld32(jT2, jT0, offStringN)
		a.Br32Mem(masm.NE, jT2, jT1, offStringN, no)
		a.CallAbs(jitStubs.same)
		a.Br64Imm(masm.EQ, jT0, 0, yes)
		a.Br64Imm(masm.EQ, jT0, 1, no)
		a.Jmp(s.label())
	}
	if y.how == isShared && y.val.IsString() {
		return func(yes, no masm.Label, want bool) bool {
			b, o := c.address(x, jT0)
			if loose {
				c.nullishAt(b, o, no)
			}
			c.kindAt(masm.NE, b, o, KindString, other(no))
			a.Ld64(jT0, b, o+offP)
			a.MovImm(jT1, uint64(uintptr(y.val.p)))
			strings(yes, no)
			return true
		}
	}
	return func(yes, no masm.Label, want bool) bool {
		bx, ox := c.address(x, jT2)
		by, oy := c.address(y, jT3)
		num, str, differs := a.NewLabel(), a.NewLabel(), no
		if loose {
			differs = a.NewLabel()
			s.label()
			c.outOfLine(func() {
				a.Bind(differs)
				c.differ(x, y, yes, no, s)
			})
		}
		a.Ld64(jT0, bx, ox+offN)
		a.Ld64(jT1, by, oy+offN)
		a.Br64Imm(masm.HS, jT0, numberBias, num)
		a.Br64(masm.NE, jT0, jT1, differs)
		a.Br64Imm(masm.EQ, jT0, int32(KindString), str)
		a.Br64Imm(masm.EQ, jT0, int32(KindBigInt), s.label())
		a.Ld64(jT0, bx, ox+offP)
		a.Br64Mem(masm.EQ, jT0, by, oy+offP, yes)
		a.Jmp(no)
		a.Bind(str)
		a.Ld64(jT0, bx, ox+offP)
		a.Ld64(jT1, by, oy+offP)
		strings(yes, no)
		a.Bind(num)
		a.Br64Imm(masm.LO, jT1, numberBias, differs)
		a.LdNum(jF0, bx, ox+offN)
		a.LdNum(jF1, by, oy+offN)
		a.BrF(masm.FEQ, jF0, jF1, yes)
		return false
	}
}

// nullishAt branches to l if the value at b+o is undefined or null.
func (c *jitCompiler) nullishAt(b masm.R, o int32, l masm.Label) {
	c.a.BrMem64Imm(masm.LS, b, o+offN, int32(KindNull), l)
}

// differ emits the loose comparison of values of different kinds, x's in T0
// and y's in T1, for all but what is converted.
func (c *jitCompiler) differ(x, y entry, yes, no masm.Label, s *slowPath) {
	a := c.a
	// (undefined and null are equal, and what document.all is is that too)
	nullish := func(kind masm.R, other entry) {
		next := a.NewLabel()
		against := jT0 + jT1 - kind
		a.Br64Imm(masm.HI, kind, int32(KindNull), next)
		a.Br64Imm(masm.LS, against, int32(KindNull), yes)
		a.Br64Imm(masm.NE, against, int32(KindObject), no)
		b, o := c.address(other, jT0)
		a.Ld64(jT0, b, o+offP)
		a.Ld16(jT0, jT0, offObjFlags)
		a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), yes)
		a.Jmp(no)
		a.Bind(next)
	}
	nullish(jT0, y)
	nullish(jT1, x)
	for _, r := range []masm.R{jT0, jT1} { // true and false
		a.Br64Imm(masm.HI, r, int32(kindTrue), s.label())
		a.Or32Imm(r, r, int32(kindTrue))
		a.Br32Imm(masm.NE, r, int32(kindTrue), s.label())
	}
	a.Jmp(no)
}

// instanceOf tests v instanceof f with the cache at k (instanceofCached).
func (c *jitCompiler) instanceOf(v, f entry, k int32, p masm.R, s *slowPath) test {
	a := c.a
	return func(yes, no masm.Label, want bool) bool {
		c.object(jT0, f, s)
		a.Ld64(jT1, jT0, offObjShape)
		a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheShape, s.label())
		a.Ld64(jT1, jT0, offObjProto)
		a.Br64Mem(masm.NE, jT1, jCaches, k+offCacheProto, s.label())
		a.Ld32(jT1, jState, offProtoEpoch)
		a.Ld32(jT2, jCaches, k+offCacheEpoch)
		a.Br32(masm.NE, jT1, jT2, s.label())
		a.Ld16(jT1, jT0, offObjFlags)
		a.And32Imm(jT1, jT1, int32(objClosure|objConstructor|objExotic))
		a.Br32Imm(masm.NE, jT1, int32(objClosure|objConstructor), s.label())
		a.Ld64(jT0, jT0, offObjSlots)
		a.Ld32S(jT1, jCaches, k+offCacheIdx)
		a.AddMul16(jT0, jT0, jT1)
		c.kindAt(masm.NE, jT0, 0, KindObject, s.label())
		if !v.inMem() || v.num {
			return false
		}
		a.Ld64(p, jT0, offP)
		b, o := c.address(v, jT0)
		c.kindAt(masm.NE, b, o, KindObject, no)
		a.Ld64(jT0, b, o+offP)
		loop := a.NewLabel()
		a.Bind(loop)
		a.Ld16(jT1, jT0, offObjFlags)
		a.BrBits(masm.NE, jT1, uint32(objExotic), s.label())
		a.Ld64(jT0, jT0, offObjProto)
		a.Br64(masm.EQ, jT0, p, yes)
		a.Br64Imm(masm.NE, jT0, 0, loop)
		return false
	}
}

// typeName compiles typeof x.
func (c *jitCompiler) typeName() {
	c.reserve(1, 0)
	a := c.a
	e := c.pop()
	p := c.allocP()
	switch {
	case e.inMem() && !c.isNumber(e) && e.how != isShared:
		b, o := c.address(e, jT0)
		a.Ld64(jT1, b, o+offN)
		a.Ld64(jT0, b, o+offP)
		object, number, found := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Br64Imm(masm.HS, jT1, numberBias, number)
		a.And32Imm(jT1, jT1, kindMask)
		a.Br32Imm(masm.EQ, jT1, int32(KindObject), object)
		a.Bind(found)
		a.AddImm(p, jState, offJitTypes)
		a.AddMul16(p, p, jT1)
		c.outOfLine(func() {
			a.Bind(object)
			a.Ld16(jT0, jT0, offObjFlags)
			html := a.NewLabel()
			a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), html)
			a.BrBits(masm.EQ, jT0, uint32(objCallable), found)
			a.MovImm(jT1, uint64(KindObject)+1)
			a.Jmp(found)
			a.Bind(html)
			a.MovImm(jT1, uint64(KindUndefined))
			a.Jmp(found)
			a.Bind(number)
			a.MovImm(jT1, uint64(KindNumber))
			a.Jmp(found)
		})
	default:
		kind := KindNumber
		switch {
		case e.how == inBool:
			kind = KindBool
		case e.how == isConst || e.how == isShared:
			kind = e.val.Kind()
		}
		a.AddImm(p, jState, offJitTypes+int32(kind)*valSize)
	}
	c.push(entry{how: inMemory, reg: uint8(p)})
}

// typeof compiles typeof x === "type".
func (c *jitCompiler) typeof(pc int) bool {
	code := c.fc.code
	if pc+2 >= len(code) || c.leader[pc+1] || c.leader[pc+2] || code[pc+1].op != OpConst {
		return false
	}
	neg := false
	switch code[pc+2].op {
	case OpStrictNe, OpNe:
		neg = true
	case OpStrictEq, OpEq:
	default:
		return false
	}
	v := c.fc.consts[code[pc+1].a]
	if !v.IsString() {
		return false
	}
	name := v.str().String()
	e := c.stack[len(c.stack)-1]
	if !e.inMem() || c.isNumber(e) || e.how == isShared {
		return false
	}
	kind := map[string]Kind{"undefined": KindUndefined, "boolean": KindBool, "number": KindNumber, "string": KindString,
		"symbol": KindSymbol, "bigint": KindBigInt, "object": KindObject, "function": KindObject}
	k, ok := kind[name]
	if !ok {
		return false
	}
	c.reserve(1, 0)
	a, s := c.a, c.slow(pc)
	e = c.pop()
	c.pc = pc + 3
	c.outcome(neg, s, func(yes, no masm.Label, want bool) bool {
		b, o := c.address(e, jT0)
		if name != "undefined" && name != "object" && name != "function" {
			if want {
				c.kindAt(masm.NE, b, o, k, no)
			} else {
				c.kindAt(masm.EQ, b, o, k, yes)
			}
			return want
		}
		a.Ld64(jT1, b, o+offN)
		switch name {
		case "undefined":
			a.Br64Imm(masm.EQ, jT1, int32(KindUndefined), yes)
		case "object":
			a.Br64Imm(masm.EQ, jT1, int32(KindNull), yes)
		}
		a.Br64Imm(masm.NE, jT1, int32(KindObject), no)
		a.Ld64(jT0, b, o+offP)
		a.Ld16(jT0, jT0, offObjFlags)
		switch name {
		case "undefined":
			a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), yes)
			return false
		case "object":
			a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA|objCallable), no)
			return true
		}
		a.BrBits(masm.NE, jT0, uint32(objIsHTMLDDA), no)
		a.BrBits(masm.NE, jT0, uint32(objCallable), yes)
		return false
	})
	return true
}
