//go:build linux || darwin || windows

package wasm

import "unsafe"

// The code for the instructions on structs, arrays and other references
// (heap.go says how they look in memory). An object is allocated by adding
// its size to where the heap's run goes on; if that is beyond the run's
// end, the host does the whole instruction, out of the way (cold).

// srcReg is the register that holds integer slot s, or r with it.
func (g *gen) srcReg(r uint8, s uint32) uint8 {
	if h, ok := g.rg(s); ok {
		return h
	}
	g.ld64(r, s)
	return r
}

func (g *gen) testReg(r uint8) { g.ins(0, true, r, xr(r), false, 0x85) }

func (g *gen) testImm(r uint8, v int32) {
	g.ins(0, false, 0, xr(r), false, 0xf7)
	g.imm32(v)
}

// refReg is the register with the reference of slot s, or r with it, which
// is not null: if it may be (accNull), the code traps.
func (g *gen) refReg(r uint8, s uint32, imm uint64) uint8 {
	x := g.srcReg(r, s)
	if imm&accNull != 0 {
		g.testReg(x)
		g.trapIf(ccE, TrapNullReference)
	}
	return x
}

// orHost jumps at cc to code that has the host do instruction pc and goes
// on after it. The instruction must not have written its result, nor a
// register that has a slot. done is to be called at its end.
func (g *gen) orHost(pc int) (slow func(cc cond), done func()) {
	state := g.snapshot()
	var outs []int
	return func(cc cond) { outs = append(outs, g.jcc(cc)) }, func() {
		back := g.pos()
		g.cold = append(g.cold, func() {
			for _, at := range outs {
				g.here(at)
			}
			g.restore(state)
			g.exitTo(exitRare, pc)
			for i, e := range state.cache {
				if e.used {
					g.load(heldReg{s: e.s, r: g.cregs[i], kind: e.kind})
				}
			}
			g.bind(g.jmp(), back)
		})
	}
}

// gc compiles an instruction of opStructNew on; false for one that it
// leaves to the host.
func (g *gen) gc(pc int, in *instr) bool {
	switch op := in.op; op {
	case opStructNew, opStructNewDef:
		d := typeAt(uint32(in.imm))
		if d.size > maxSmall {
			return false
		}
		slow, done := g.orHost(pc)
		g.bump(d, int32(d.size), slow)
		if op == opStructNew {
			for i, a := range g.fn.args[in.b : in.b+in.c] {
				f := &d.fields[i]
				g.storeArg(xm(rax, int32(f.off)), &a, fieldKind(f, false))
			}
		}
		g.st64(in.a, rax)
		done()
	case opArrayNewFixed:
		d := typeAt(uint32(in.imm))
		f := &d.fields[0]
		size := (arrayData + int64(in.c)*int64(f.size()) + 7) &^ 7
		if size > maxSmall {
			return false
		}
		slow, done := g.orHost(pc)
		g.bump(d, int32(size), slow)
		g.ins(0, false, 0, xm(rax, arrayLength), false, 0xc7)
		g.imm32(int32(in.c))
		for i, a := range g.fn.args[in.b : in.b+in.c] {
			g.storeArg(xm(rax, arrayData+int32(i)*int32(f.size())), &a, fieldKind(f, false))
		}
		g.st64(in.a, rax)
		done()
	case opArrayNew, opArrayNewDef:
		g.newArray(pc, in)
	case opStructGet:
		x := g.refReg(rax, in.b, in.imm)
		g.loadKind(in.a, xm(x, int32(in.imm>>accOffset)), in.imm&accKind)
	case opStructSet:
		x := g.refReg(rax, in.b, in.imm)
		g.storeKind(xm(x, int32(in.imm>>accOffset)), in.c, in.imm&accKind)
	case opArrayLen:
		x := g.refReg(rax, in.b, in.imm)
		d := g.dest(in.a)
		g.mov(false, d, xm(x, arrayLength))
		g.st64(in.a, d)
	case opArrayGet:
		x := g.refReg(rax, in.b, in.imm)
		g.loadKind(in.a, g.element(x, in.c, in.imm&accKind), in.imm&accKind)
	case opArraySet:
		x := g.refReg(rax, in.a, in.imm)
		g.storeKind(g.element(x, in.b, in.imm&accKind), in.c, in.imm&accKind)
	case opNullCheck:
		g.aluImm(xCmp, true, g.src(in.b), 0)
		g.trapIf(ccE, TrapNullReference)
	case opRefI31:
		x := g.srcReg(rax, in.b)
		d := g.dest(in.a)
		g.lea(false, d, xmi(x, x, 0, 1))
		g.st64(in.a, d)
	case opI31GetS, opI31GetU:
		x := g.refReg(rax, in.b, in.imm)
		d := g.dest(in.a)
		if d != x {
			g.mov(false, d, xr(x))
		}
		sub := uint8(7) // sar
		if op == opI31GetU {
			sub = 5 // shr
		}
		g.ins(0, false, sub, xr(d), false, 0xd1)
		g.st64(in.a, d)
	case opRefCast:
		if deepCast(ValType(in.imm)) {
			return false
		}
		yes, no, cc := g.refIs(in.b, ValType(in.imm))
		no = append(no, g.jcc(cc^1))
		for _, at := range no {
			g.traps = append(g.traps, struct {
				at   int
				code TrapCode
			}{at, TrapIllegalCast})
		}
		for _, at := range yes {
			g.here(at)
		}
	case opRefTest:
		if deepCast(ValType(in.imm)) {
			return false
		}
		yes, no, cc := g.refIs(in.b, ValType(in.imm))
		g.setcc(cc, rdx)
		g.ins(0, false, rdx, xr(rdx), true, 0x0f, 0xb6) // movzx edx, dl
		var ends []int
		for v, ats := range [][]int{no, yes} {
			if len(ats) == 0 {
				continue
			}
			ends = append(ends, g.jmp())
			for _, at := range ats {
				g.here(at)
			}
			g.movImm(rdx, uint64(v))
		}
		for _, at := range ends {
			g.here(at)
		}
		g.st64(in.a, rdx)
	case opBrOnCast, opBrOnCastFail:
		to, stay, cc := g.refIs(in.b, ValType(in.c))
		if op == opBrOnCastFail {
			to, stay, cc = stay, to, cc^1
		}
		for _, at := range append(to, g.jcc(cc)) {
			g.branchTo(at, int(in.imm))
		}
		for _, at := range stay {
			g.here(at)
		}
	default:
		return false
	}
	return true
}

// bump puts a new object of type d and size in RAX, or jumps by slow.
func (g *gen) bump(d *typeDef, size int32, slow func(cond)) {
	g.mov(true, rdx, ctxWord(ctxHeap))
	g.mov(true, rax, xm(rdx, 0))
	g.lea(true, rcx, xm(rax, size))
	g.alu(xCmp, true, rcx, xm(rdx, 8))
	slow(ccA)
	g.movTo(true, xm(rdx, 0), rcx)
	g.ins(0, false, 0, xm(rax, 0), false, 0xc7)
	g.imm32(int32(d.rtt()))
}

// newArray compiles array.new and array.new_default, of a length that is
// not known.
func (g *gen) newArray(pc int, in *instr) {
	d := typeAt(uint32(in.imm))
	k := fieldKind(&d.fields[0], false)
	shift := kindShift(k)
	slow, done := g.orHost(pc)
	n := g.srcReg(rcx, in.b)
	g.aluImm(xCmp, false, xr(n), (maxSmall-arrayData)>>shift)
	slow(ccA)
	if n != rcx {
		g.mov(false, rcx, xr(n))
	}
	if shift > 0 {
		g.ins(0, false, 4, xr(rcx), false, 0xc1) // shl ecx, shift
		g.raw(shift)
	}
	g.aluImm(xAdd, false, xr(rcx), arrayData+7)
	g.aluImm(xAnd, false, xr(rcx), -8)
	g.mov(true, rdx, ctxWord(ctxHeap))
	g.mov(true, rax, xm(rdx, 0))
	g.alu(xAdd, true, rcx, xr(rax))
	g.alu(xCmp, true, rcx, xm(rdx, 8))
	slow(ccA)
	g.movTo(true, xm(rdx, 0), rcx)
	g.ins(0, false, 0, xm(rax, 0), false, 0xc7)
	g.imm32(int32(d.rtt()))
	if n == rcx {
		n = rdx
		g.ld32(rdx, in.b)
	}
	g.movTo(false, xm(rax, arrayLength), n)
	if in.op == opArrayNew {
		// from the last element down
		if n != rdx {
			g.mov(false, rdx, xr(n))
		}
		at := xmi(rax, rdx, min(shift, 3), arrayData)
		if shift == 4 {
			g.alu(xAdd, false, rdx, xr(rdx)) // twice as many halves
		}
		g.ins(0, false, rdx, xr(rdx), false, 0x85)
		end := g.jcc(ccE)
		var x uint8
		var float bool
		if k == fkF32 || k == fkF64 {
			x, float = g.floatReg(in.c)
		}
		if !float && k != fkV128 {
			x = g.srcReg(rcx, in.c)
		}
		loop := g.pos()
		at.disp -= 1 << min(shift, 3)
		switch {
		case float:
			g.sse(0xf3-byte(k-fkF32), false, x, at, 0x11)
		case k == fkV128:
			g.ld64(rcx, in.c+1)
			g.movTo(true, at, rcx)
			g.ld64(rcx, in.c)
			at.disp -= 8
			g.movTo(true, at, rcx)
			g.aluImm(xSub, false, xr(rdx), 1)
		default:
			g.storeReg(at, x, k)
		}
		g.aluImm(xSub, false, xr(rdx), 1)
		g.bind(g.jcc(ccNE), loop)
		g.here(end)
	}
	g.st64(in.a, rax)
	done()
}

// element is the operand of element slot i, of kind k, of the array in x;
// it traps if there is none. It may use RCX.
func (g *gen) element(x uint8, i uint32, k uint64) xop {
	n := g.srcReg(rcx, i)
	g.alu(xCmp, false, n, xm(x, arrayLength))
	g.trapIf(ccAE, TrapArrayOutOfBounds)
	shift := kindShift(k)
	if shift == 4 {
		if n != rcx {
			g.mov(false, rcx, xr(n))
		}
		g.ins(0, true, 4, xr(rcx), false, 0xc1) // shl rcx, 4
		g.raw(4)
		n, shift = rcx, 0
	}
	return xmi(x, n, shift, arrayData)
}

// loadKind loads a field of kind k at m to slot a.
func (g *gen) loadKind(a uint32, m xop, k uint64) {
	switch k {
	case fkF32, fkF64:
		x := uint8(xmm0)
		if r, ok := g.floatReg(a); ok {
			x = r
		}
		g.sse(0xf3-byte(k-fkF32), false, x, m, 0x10) // movss, movsd
		if k == fkF32 {
			g.stF32(a, x)
		} else {
			g.stF64(a, x)
		}
		return
	case fkV128:
		g.mov(true, rdx, m)
		m.disp += 8
		g.mov(true, rax, m)
		g.st64(a, rdx)
		g.st64(a+1, rax)
		return
	}
	d := g.dest(a)
	switch k {
	case fk8s:
		g.ins(0, false, d, m, false, 0x0f, 0xbe)
	case fk8u:
		g.ins(0, false, d, m, false, 0x0f, 0xb6)
	case fk16s:
		g.ins(0, false, d, m, false, 0x0f, 0xbf)
	case fk16u:
		g.ins(0, false, d, m, false, 0x0f, 0xb7)
	default:
		g.mov(k == fk64, d, m)
	}
	g.st64(a, d)
}

// storeKind stores slot s to a field of kind k at m; it uses RDX.
func (g *gen) storeKind(m xop, s uint32, k uint64) {
	switch k {
	case fkF32, fkF64:
		if x, ok := g.floatReg(s); ok {
			g.sse(0xf3-byte(k-fkF32), false, x, m, 0x11)
			return
		}
		k -= fkF32 - fk32
	case fkV128:
		g.ld64(rdx, s)
		g.movTo(true, m, rdx)
		m.disp += 8
		g.ld64(rdx, s+1)
		g.movTo(true, m, rdx)
		return
	}
	g.storeReg(m, g.srcReg(rdx, s), k)
}

// storeReg stores register r to a field of kind k at m.
func (g *gen) storeReg(m xop, r uint8, k uint64) {
	switch k {
	case fk8s, fk8u:
		g.ins(0, false, r, m, true, 0x88)
	case fk16s, fk16u:
		g.ins(0x66, false, r, m, false, 0x89)
	default:
		g.movTo(k == fk64 || k == fkF64, m, r)
	}
}

// storeArg stores an operand to a field of a new object at m.
func (g *gen) storeArg(m xop, a *gcArg, k uint64) {
	if !a.isConst {
		g.storeKind(m, a.slot, k)
		return
	}
	for v := a.c; ; v = a.c2 {
		switch {
		case v == 0: // as it is
		case k == fk8u:
			g.ins(0, false, 0, m, false, 0xc6)
			g.raw(byte(v))
		case k == fk16u:
			g.ins(0x66, false, 0, m, false, 0xc7)
			g.raw(byte(v), byte(v>>8))
		case k == fk32 || k == fkF32:
			g.ins(0, false, 0, m, false, 0xc7)
			g.imm32(int32(uint32(v)))
		case fits32(v):
			g.ins(0, true, 0, m, false, 0xc7)
			g.imm32(int32(v))
		default:
			g.movImm(rcx, v)
			g.movTo(true, m, rcx)
		}
		if k != fkV128 {
			return
		}
		k = fk64
		m.disp += 8
		a = &gcArg{c: a.c2, c2: a.c2}
	}
}

// refIs compares the reference of slot s with type t (castSpec): it is one
// if a jump of yes is taken, none if one of no is, and else if cc holds.
func (g *gen) refIs(s uint32, t ValType) (yes, no []int, cc cond) {
	null := t&castNonNull == 0
	object := t&castObject != 0
	t &= castMask
	x := g.srcReg(rax, s)
	top := false
	switch t & refCode {
	case AnyRef, ExternRef, FuncRef, ExnRef:
		top = true
	}
	if null {
		g.testReg(x)
		if top && !t.Nullable() {
			return nil, nil, ccNE
		}
		if at := g.jcc(ccE); t.Nullable() {
			yes = append(yes, at)
		} else {
			no = append(no, at)
		}
	}
	never := func(cc cond) (y, n []int, c cond) {
		g.alu(xCmp, true, rsp, xr(rsp))
		return yes, no, cc
	}
	if top {
		return never(ccE)
	}
	kind := defStruct
	d := t.def()
	if d != nil {
		kind = d.kind
	}
	switch t & refCode {
	case EqRef:
		g.mov(false, rcx, xr(x))
		g.aluImm(xAnd, false, xr(rcx), 3)
		g.aluImm(xCmp, false, xr(rcx), 2)
		return yes, no, ccNE
	case I31Ref:
		g.testImm(x, 1)
		return yes, no, ccNE
	case StructRef, ArrayRef, concreteRef:
	default: // null alone
		return never(ccNE)
	}
	if d != nil && kind == defFunc {
		g.mov(false, rcx, fieldOf(x, unsafe.Offsetof(Func{}.tid)))
		g.ins(0, false, 4, xr(rcx), false, 0xc1) // shl ecx, rttShift
		g.raw(rttShift)
	} else {
		if !object {
			g.testImm(x, 3)
			no = append(no, g.jcc(ccNE))
		}
		g.mov(false, rcx, xm(x, 0))
	}
	if d == nil {
		if t&refCode == ArrayRef {
			kind = defArray
		}
		g.movImm(rdx, typeTableBase())
		g.ins(0, false, 7, xmi(rdx, rcx, 0, 0), false, 0x80) // cmp byte [rdx+rcx], kind
		g.raw(byte(kind))
		return yes, no, ccE
	}
	g.aluImm(xCmp, false, xr(rcx), int32(d.rtt()))
	if !d.final {
		yes = append(yes, g.jcc(ccE))
		g.movImm(rdx, typeTableBase())
		g.aluImm(xCmp, false, xmi(rdx, rcx, 0, descRTTs+4*int32(len(d.above)-1)), int32(d.rtt()))
	}
	return yes, no, ccE
}

// funcCheck traps unless the function at RDX is of type t or one below it.
func (g *gen) funcCheck(t *typeDef) {
	if len(t.above)-1 > maxDepth {
		panic("call_indirect of a type with too many supertypes")
	}
	g.mov(false, rcx, fieldOf(rdx, unsafe.Offsetof(Func{}.tid)))
	g.aluImm(xCmp, false, xr(rcx), int32(t.id))
	same := g.jcc(ccE)
	g.ins(0, false, 4, xr(rcx), false, 0xc1) // shl ecx, rttShift
	g.raw(rttShift)
	g.movImm(rax, typeTableBase())
	g.aluImm(xCmp, false, xmi(rax, rcx, 0, descRTTs+4*int32(len(t.above)-1)), int32(t.rtt()))
	g.trapIf(ccNE, TrapIndirectCallType)
	g.here(same)
}
