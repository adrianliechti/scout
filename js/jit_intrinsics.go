//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"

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
	case id == intrCharCodeAt:
		if n != 1 || !this.inMem() || this.num {
			return false
		}
		c.charCodeAt(pc)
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
	default:
		// Go computes it
		c.flush()
		back := a.NewLabel()
		a.StF(jState, offJitX, x[0])
		if n > 1 {
			a.StF(jState, offJitY, x[1])
		}
		a.LeaLabel(jT0, back)
		a.St64(jState, offJitTarget, jT0)
		a.St32Imm(jState, offJitMath, int32(id))
		a.St32Imm(jState, offJitReason, exitMath)
		a.Leave(offJitLR)
		a.Bind(back)
		c.dropFloats()
		f := c.allocF()
		a.LdF(f, jState, offJitX)
		c.pushF(f)
	}
	return true
}

// isIntrinsic checks that fn is the builtin function id.
func (c *jitCompiler) isIntrinsic(fn entry, id intrinsic, s *slowPath) {
	a := c.a
	c.object(jT0, fn, s)
	a.Ld64(jT1, jT0, offObjInternal)
	a.MovImm(jT2, uint64(nativeFuncType))
	a.Br64(masm.NE, jT1, jT2, s.label())
	a.Ld64(jT0, jT0, offObjInternal+ptrSize)
	a.BrMem8Imm(masm.NE, jT0, offNativeIntr, int32(id), s.label())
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

func (c *jitCompiler) charCodeAt(pc int) {
	c.reserve(1, 1)
	a, s := c.a, c.slowCall(pc)
	pos, fn, this := c.pop(), c.pop(), c.pop()
	c.isIntrinsic(fn, intrCharCodeAt, s)
	i := c.index(pos, s)
	b, o := c.address(this, jT0)
	a.BrMem8Imm(masm.NE, b, o+offK, int32(KindString), s.label())
	a.Ld64(jT0, b, o+offP)
	a.BrMem8Imm(masm.NE, jT0, offStringRope, 0, s.label())
	a.Br64Mem(masm.HS, i, jT0, offStringN, s.label())
	p, wide, done := c.allocP(), a.NewLabel(), a.NewLabel()
	a.Ld64(jT2, jT0, offStringU)
	a.Br64Imm(masm.NE, jT2, 0, wide)
	a.Ld64(jT2, jT0, offStringA)
	a.Add(jT2, jT2, i)
	a.Ld8(p, jT2, 0)
	a.Bind(done)
	c.outOfLine(func() {
		a.Bind(wide)
		a.Add(jT2, jT2, i)
		a.Add(jT2, jT2, i)
		a.Ld16(p, jT2, 0)
		a.Jmp(done)
	})
	c.push(entry{how: inInt, num: true, reg: uint8(p)})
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
	a.BrBits(masm.NE, jT0, uint32(objLengthReadonly), s.label())
	a.BrMem64Imm(masm.NE, o, offObjExotic, 0, s.label())
	a.Ld64(jT1, o, offObjArr+ptrSize)
	a.Br64Mem(masm.GE, jT1, o, offObjArr+2*ptrSize, s.label())
	a.Ld64(jT0, o, offObjArr)
	a.AddMul24(slot, jT0, jT1)
	c.store(slot, 0, v, false)
	a.Ld64(jT1, o, offObjArr+ptrSize)
	a.AddImm(jT1, jT1, 1)
	a.St64(o, offObjArr+ptrSize, jT1)
	f := c.allocF()
	a.CvtF(f, jT1)
	c.pushF(f)
}

// index returns a register with the number key, which is not checked to be
// natural but to be an integer: T1 perhaps.
func (c *jitCompiler) index(key entry, s *slowPath) masm.R {
	a := c.a
	switch {
	case key.how == inInt:
		return masm.R(key.reg)
	case key.how == isConst && key.num:
		n := key.val.n
		if n != math.Trunc(n) || n < 0 || n > 1<<30 {
			a.Jmp(s.label())
			n = 0
		}
		a.MovImm(jT1, uint64(n))
	default:
		f := c.float(key, s)
		a.TruncF(jT1, f, s.label())
		a.CvtF(jF1, jT1)
		a.BrF(masm.FNE, jF1, f, s.label())
	}
	return jT1
}
