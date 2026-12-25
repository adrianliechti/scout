//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// intrinsic compiles the call at pc of the builtin function id, if it can.
// The code checks that it still is that function which is called.
func (c *jitCompiler) intrinsic(pc int, in *instr, id intrinsic) bool {
	n := int(in.a)
	args, this := c.stack[len(c.stack)-n:], c.stack[len(c.stack)-n-2]
	switch {
	case id == intrPush:
		if n != 1 || !this.inMem() || this.num {
			return false
		}
		c.arrayPush(pc)
		return true
	case id == intrPop:
		if n != 0 || !this.inMem() || this.num {
			return false
		}
		c.arrayPop(pc)
		return true
	case id == intrCall:
		if n < 1 || !this.inMem() || this.num {
			return false
		}
		c.callOfCall(pc, in)
		return true
	case id == intrIsArray:
		if n != 1 {
			return false
		}
		c.isArray(pc)
		return true
	case id == intrFromCharCode:
		if n != 1 || !args[0].inMem() && !args[0].num {
			return false
		}
		c.fromCharCode(pc)
		return true
	case id >= intrMapGet && id <= intrSetDelete && id != intrMapSize:
		if id == intrMapSet {
			n--
		}
		if n != 1 || c.inl != nil {
			return false
		}
		c.mapCall(pc, in, id)
		return true
	case id == intrCharCodeAt || id == intrCodePointAt:
		if n != 1 || !this.inMem() || this.num {
			return false
		}
		c.charCodeAt(pc, id)
		return true
	case id == intrMax, id == intrMin:
		if n < 1 || n > 4 {
			return false
		}
	case id == intrPow, id == intrAtan2:
		if n != 2 {
			return false
		}
	case id == intrIsNaN, id == intrIsFinite, id >= intrMath:
		if n != 1 {
			return false
		}
	default:
		return false
	}
	for _, e := range args {
		if !e.inMem() && !e.num {
			return false
		}
	}
	c.reserve(1, n+1)
	a, s := c.a, c.slowCall(pc)
	// (what isNaN is called with often is no number)
	s.generic = id == intrIsNaN || id == intrIsFinite
	vals := make([]entry, n)
	for i := range vals {
		vals[n-1-i] = c.pop()
	}
	c.isIntrinsic(c.pop(), id, s)
	c.pop()
	x := make([]masm.F, n)
	for i, v := range vals {
		x[i] = c.float(v, s)
	}
	name := ""
	if id >= intrMath {
		name = mathFuncs[id-intrMath].name
	}
	round := map[string]masm.Rounding{"floor": masm.Floor, "ceil": masm.Ceil, "trunc": masm.Truncate}
	switch mode, rounds := round[name]; {
	case id == intrIsNaN || id == intrIsFinite:
		p, done := c.allocP(), a.NewLabel()
		a.MovImm(p, 1)
		if id == intrIsNaN {
			a.BrF(masm.FNE, x[0], x[0], done)
		} else {
			a.SubF(jF1, x[0], x[0]) // (NaN for infinities)
			a.BrF(masm.FEQ, jF1, jF1, done)
		}
		a.MovImm(p, 0)
		a.Bind(done)
		c.push(entry{how: inBool, reg: uint8(p)})
		return true
	case id == intrMax || id == intrMin:
		f := c.allocF()
		a.MovF(f, x[0])
		for _, y := range x[1:] {
			c.minMax(f, y, id == intrMax)
		}
		c.pushF(f)
	case name == "abs":
		f := c.allocF()
		a.AbsF(f, x[0])
		c.pushF(f)
	case name == "sqrt":
		f := c.allocF()
		a.SqrtF(f, x[0])
		c.pushF(f)
	case rounds && masm.CanRound:
		f := c.allocF()
		a.RoundF(f, x[0], mode)
		c.pushF(f)
	case name == "round" && masm.CanRound:
		// up, unless that is by more than a half (-0.5 to 0 give -0)
		f, done := c.allocF(), a.NewLabel()
		a.RoundF(f, x[0], masm.Ceil)
		a.MovFImm(jF1, 0.5)
		a.SubF(jF0, f, jF1)
		a.BrF(masm.FNGT, jF0, x[0], done)
		a.MovFImm(jF1, 1)
		a.SubF(f, f, jF1)
		a.Bind(done)
		c.pushF(f)
	case name == "sin" || name == "cos":
		stub := jitStubs.sin
		if name == "cos" {
			stub = jitStubs.cos
		}
		c.flush()
		ask, done := a.NewLabel(), a.NewLabel()
		a.StF(jState, offJitX, x[0])
		a.MovF(jF0, x[0])
		a.CallAbs(stub)
		a.Br32Imm(masm.NE, jT0, 0, ask)
		a.Bind(done)
		c.outOfLine(func() {
			a.Bind(ask)
			c.compute(id)
			a.LdF(jF0, jState, offJitX)
			a.Jmp(done)
		})
		c.dropFloats()
		f := c.allocF()
		a.MovF(f, jF0)
		c.pushF(f)
	default:
		c.flush()
		a.StF(jState, offJitX, x[0])
		if n > 1 {
			a.StF(jState, offJitY, x[1])
		}
		c.compute(id)
		c.dropFloats()
		f := c.allocF()
		a.LdF(f, jState, offJitX)
		c.pushF(f)
	}
	return true
}

// compute leaves for Go to compute the function id of jitState.x and y, which
// sets x.
func (c *jitCompiler) compute(id intrinsic) {
	a, back := c.a, c.a.NewLabel()
	a.LeaLabel(jT0, back)
	a.St64(jState, offJitTarget, jT0)
	a.St32Imm(jState, offJitMath, int32(id))
	a.St32Imm(jState, offJitReason, exitMath)
	a.Leave(offJitLR)
	a.Bind(back)
}

// isIntrinsic checks that fn is the builtin function id.
func (c *jitCompiler) isIntrinsic(fn entry, id intrinsic, s *slowPath) {
	a := c.a
	c.object(jT0, fn, s)
	a.Ld16(jT1, jT0, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objNative), s.label())
	a.BrMem8Imm(masm.NE, jT0, offObjNative+offNativeIntr, int32(id), s.label())
}

// minMax sets f to the greater or lesser of f and y.
func (c *jitCompiler) minMax(f, y masm.F, greater bool) {
	a := c.a
	keep, notBeyond := masm.FGT, masm.FNLT
	if !greater {
		keep, notBeyond = masm.FLT, masm.FNGT
	}
	same, done := a.NewLabel(), a.NewLabel()
	a.BrF(keep, f, y, done)
	a.BrF(notBeyond, f, y, same)
	a.MovF(f, y)
	a.Bind(done)
	c.outOfLine(func() {
		// They are equal or there is a NaN. The sum has the NaN, and the
		// sign of zeros: it is -0 only of two of them.
		sum := a.NewLabel()
		a.Bind(same)
		a.BrF(masm.FNE, f, y, sum)
		a.MovFImm(jF1, 0)
		a.BrF(masm.FNE, f, jF1, done)
		a.Bind(sum)
		if greater {
			a.AddF(f, f, y)
		} else {
			a.NegF(jF1, y)
			a.NegF(f, f)
			a.AddF(f, f, jF1)
			a.NegF(f, f)
		}
		a.Jmp(done)
	})
}

// callOfCall compiles f.call(this, ...) as the call of f.
func (c *jitCompiler) callOfCall(pc int, in *instr) {
	a, s := c.a, c.slowCall(pc)
	argc := int(in.a)
	base := len(c.stack) - argc - 2
	c.isIntrinsic(c.stack[base+1], intrCall, s)
	c.object(jT0, c.stack[base], s)
	a.Ld16(jT1, jT0, offObjFlags)
	a.BrBits(masm.EQ, jT1, uint32(objClosure), s.label())
	c.flush()
	c.store(c.home(), c.slotOff(base+1), entry{how: inStack, idx: c.slotOff(base + 2)}, false)
	c.store(c.home(), c.slotOff(base+2), entry{how: inStack, idx: c.slotOff(base)}, false)
	sp := len(c.stack)
	back := c.away(pc, sp)
	a.MovImm(jT0, uint64(argc-1))
	a.AddImm(jT1, c.home(), c.slotOff(base+1))
	a.JmpAbs(jitStubs.call)
	call := instr{op: OpCall, a: in.a - 1, b: in.b, c: callOfCall}
	c.exitDataOf(&call, pc, sp)
	a.Bind(back)
	c.storeReturned(base)
	c.returned(base)
}

func (c *jitCompiler) isArray(pc int) {
	c.reserve(1, 0)
	a, s := c.a, c.slowCall(pc)
	e, fn := c.pop(), c.pop()
	c.pop()
	c.isIntrinsic(fn, intrIsArray, s)
	p, done := c.allocP(), a.NewLabel()
	a.MovImm(p, 0)
	if e.inMem() && !e.num {
		b, o := c.address(e, jT0)
		c.kindAt(masm.NE, b, o, KindObject, done)
		a.Ld64(jT0, b, o+offP)
		a.Ld16(jT1, jT0, offObjFlags)
		a.BrBits(masm.NE, jT1, uint32(objExotic), s.label())
		a.BrMem8Imm(masm.NE, jT0, offObjClass, int32(classArray), done)
		a.MovImm(p, 1)
	}
	a.Bind(done)
	c.push(entry{how: inBool, reg: uint8(p)})
}

func (c *jitCompiler) fromCharCode(pc int) {
	c.reserve(0, 1)
	a, s := c.a, c.slowCall(pc)
	e, fn := c.pop(), c.pop()
	c.pop()
	c.isIntrinsic(fn, intrFromCharCode, s)
	a.Mov32(jT0, c.int32Of(e, jT0, s))
	c.charString(s)
	c.storeKind(c.home(), c.slotOff(len(c.stack)), KindString)
	c.push(entry{})
}

// charString puts the string of the one character in T0 there.
func (c *jitCompiler) charString(s *slowPath) {
	a := c.a
	a.Br32Imm(masm.HS, jT0, int32(len(Runtime{}.charStrings)), s.label())
	a.AddMul8(jT0, jState, jT0)
	a.Ld64(jT0, jT0, offCharStrings)
	a.Br64Imm(masm.EQ, jT0, 0, s.label())
}

// charCodeAt compiles that and codePointAt.
func (c *jitCompiler) charCodeAt(pc int, id intrinsic) {
	c.reserve(1, 1)
	a, s := c.a, c.slowCall(pc)
	pos, fn, this := c.pop(), c.pop(), c.pop()
	c.isIntrinsic(fn, id, s)
	i := c.index(pos, s)
	b, o := c.address(this, jT0)
	c.kindAt(masm.NE, b, o, KindString, s.label())
	a.Ld64(jT0, b, o+offP)
	a.BrMem8Imm(masm.EQ, jT0, offStringForm, int32(stringRope), s.label())
	a.Ld32(jT1, jT0, offStringN)
	a.Br64(masm.HS, i, jT1, s.label())
	p, wide, done := c.allocP(), a.NewLabel(), a.NewLabel()
	a.Ld64(jT2, jT0, offStringP)
	a.BrMem8Imm(masm.EQ, jT0, offStringForm, int32(stringWide), wide)
	a.Add(jT2, jT2, i)
	a.Ld8(p, jT2, 0)
	a.Bind(done)
	c.outOfLine(func() {
		a.Bind(wide)
		a.Add(jT2, jT2, i)
		a.Add(jT2, jT2, i)
		a.Ld16(p, jT2, 0)
		if id == intrCodePointAt { // (it may be half of one)
			a.And32Imm(jT0, p, 0xfc00)
			a.Br32Imm(masm.EQ, jT0, 0xd800, s.label())
		}
		a.Jmp(done)
	})
	c.push(entry{how: inInt, num: true, reg: uint8(p)})
}

// mapCall compiles the calls of Map's get, has, set and delete, and Set's has,
// add and delete.
func (c *jitCompiler) mapCall(pc int, in *instr, id intrinsic) {
	c.flush()
	c.reserve(1, 0)
	a, s, home := c.a, c.slowCall(pc), c.home()
	base := len(c.stack) - int(in.a) - 2
	class := classMap
	if id >= intrSetHas {
		class = classSet
	}
	c.isIntrinsic(c.stack[base+1], id, s)
	c.object(jT0, c.stack[base], s)
	a.BrMem8Imm(masm.NE, jT0, offObjClass, int32(class), s.label())
	a.Ld64(jT0, jT0, offObjExt)
	a.Ld64(jT0, jT0, offExtData)
	a.AddImm(jT1, home, c.slotOff(base+2))
	for range in.a + 2 {
		c.pop()
	}
	switch id {
	case intrMapSet, intrSetAdd:
		stub := jitStubs.setAdd
		if id == intrMapSet {
			stub = jitStubs.mapSet
			a.AddImm(jT2, jT1, valSize)
		}
		a.CallAbs(stub)
		a.Br64Imm(masm.NE, jT0, 0, s.label())
		c.push(entry{}) // (this, which is there)
		return
	case intrMapDelete, intrSetDelete:
		a.CallAbs(jitStubs.mapDelete)
		a.Br64Imm(masm.EQ, jT0, 1, s.label())
		p := c.allocP()
		a.Shift32Imm(masm.Shr, p, jT0, 1)
		c.push(entry{how: inBool, reg: uint8(p)})
		return
	}
	a.CallAbs(jitStubs.mapFind)
	a.Br64Imm(masm.EQ, jT0, 1, s.label())
	p := c.allocP()
	if id == intrMapGet {
		a.AddImm(p, jT0, offEntryValue)
		c.push(entry{how: inMemory, reg: uint8(p)})
		return
	}
	done := a.NewLabel()
	a.MovImm(jT1, uint64(uintptr(unsafe.Pointer(&mapNone))))
	a.MovImm(p, 0)
	a.Br64(masm.EQ, jT0, jT1, done)
	a.MovImm(p, 1)
	a.Bind(done)
	c.push(entry{how: inBool, reg: uint8(p)})
}

// arrayPush compiles array.push(value) for when there is room.
func (c *jitCompiler) arrayPush(pc int) {
	c.reserve(2, 1)
	a, s := c.a, c.slowCall(pc)
	v, fn, this := c.pop(), c.pop(), c.pop()
	c.isIntrinsic(fn, intrPush, s)
	o, slot := c.allocP(), c.allocP()
	c.object(o, this, s)
	a.BrMem8Imm(masm.NE, o, offObjClass, int32(classArray), s.label())
	a.Ld16(jT0, o, offObjFlags)
	a.BrBits(masm.EQ, jT0, uint32(objFastArray), s.label())
	a.BrBits(masm.EQ, jT0, uint32(objExtensible), s.label())
	a.BrBits(masm.NE, jT0, uint32(objLengthReadonly|objExotic), s.label())
	a.Ld64(jT0, o, offObjProto)
	a.CallAbs(jitStubs.bare)
	a.Br64Imm(masm.EQ, jT0, 0, s.label())
	a.Ld64(jT1, o, offObjArr+ptrSize)
	a.Br64Mem(masm.GE, jT1, o, offObjArr+2*ptrSize, s.label())
	a.Ld64(jT0, o, offObjArr)
	a.AddMul16(slot, jT0, jT1)
	c.store(slot, 0, v, false)
	a.Ld64(jT1, o, offObjArr+ptrSize)
	a.AddImm(jT1, jT1, 1)
	a.St64(o, offObjArr+ptrSize, jT1)
	f := c.allocF()
	a.CvtF(f, jT1)
	c.pushF(f)
}

func (c *jitCompiler) arrayPop(pc int) {
	c.reserve(2, 0)
	a, s := c.a, c.slowCall(pc)
	fn, this := c.pop(), c.pop()
	c.isIntrinsic(fn, intrPop, s)
	o, slot := c.allocP(), c.allocP()
	c.object(o, this, s)
	a.BrMem8Imm(masm.NE, o, offObjClass, int32(classArray), s.label())
	a.Ld16(jT0, o, offObjFlags)
	a.BrBits(masm.EQ, jT0, uint32(objFastArray), s.label())
	a.BrBits(masm.NE, jT0, uint32(objLengthReadonly|objExotic), s.label())
	a.Ld64(jT1, o, offObjArr+ptrSize)
	a.Br64Imm(masm.EQ, jT1, 0, s.label())
	a.AddImm(jT1, jT1, -1)
	a.Ld64(jT0, o, offObjArr)
	a.AddMul16(slot, jT0, jT1)
	c.kindAt(masm.EQ, slot, 0, kindEmpty, s.label())
	a.St64(o, offObjArr+ptrSize, jT1)
	c.store(c.home(), c.slotOff(len(c.stack)), entry{how: inMemory, reg: uint8(slot)}, false)
	// (the collector knows of the pointer now: that was a store of it)
	a.St64Imm(slot, offN, 0)
	a.St64Imm(slot, offP, 0)
	c.push(entry{})
}

// index returns a register with the number key, which is not checked to be
// natural but to be an integer: T1 perhaps.
func (c *jitCompiler) index(key entry, s *slowPath) masm.R {
	a := c.a
	switch {
	case key.how == inInt:
		return masm.R(key.reg)
	case key.how == isConst && key.num:
		n := key.val.num()
		if n != math.Trunc(n) || n < 0 || n > 1<<30 {
			a.Jmp(s.label())
			n = 0
		}
		a.MovImm(jT1, uint64(n))
	default:
		whole := c.isNumber(key) && c.wholeness(key) != perhapsWhole
		f := c.float(key, s)
		if whole {
			a.TruncWhole(jT1, f, s.label())
			break
		}
		a.TruncF(jT1, f, s.label())
		a.CvtF(jF1, jT1)
		a.BrF(masm.FNE, jF1, f, s.label())
		if s.generic {
			break
		}
		for i := range c.locals {
			if l := &c.locals[i]; l.num && l.freg == int8(f) {
				l.whole = max(l.whole, checkedWhole)
			}
		}
	}
	return jT1
}
