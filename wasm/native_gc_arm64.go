//go:build linux || darwin || windows

package wasm

import "unsafe"

// The code for the instructions on structs, arrays and other references,
// as that of native_gc_amd64.go.

// memOp emits a load or a store (enc, with an unsigned offset scaled by
// size) of register r and [n + off]; it may use X17.
func (g *agen) memOp(enc, r, n uint32, off, size uint64) {
	if off%size != 0 || off/size > 4095 {
		g.addImm(x17, n, off)
		n, off = x17, 0
	}
	g.emit(enc | uint32(off/size)<<10 | n<<5 | r)
}

func (g *agen) ldr32(t, n uint32, off uint64) { g.memOp(0xb9400000, t, n, off, 4) }
func (g *agen) str32(t, n uint32, off uint64) { g.memOp(0xb9000000, t, n, off, 4) }

// lsl32 sets w d = w n << by.
func (g *agen) lsl32(d, n, by uint32) {
	g.emit(0x53000000 | (32-by)&31<<16 | (31-by)<<10 | n<<5 | d)
}

// tst sets the flags of w n & (1<<bits - 1).
func (g *agen) tst(n, bits uint32) { g.emit(0x7200001f | (bits-1)<<10 | n<<5) }

// cmpImm compares w n with a constant; it may use X1.
func (g *agen) cmpImm(n, v uint32) {
	if v < 4096 {
		g.emit(0x7100001f | v<<10 | n<<5)
		return
	}
	g.movImm(x1, uint64(v))
	g.cmp(false, n, x1)
}

// refReg is the register with the reference of slot s, or r with it, which
// is not null: if it may be (accNull), the code traps.
func (g *agen) refReg(r, s uint32, imm uint64) uint32 {
	x := g.use(r, s)
	if imm&accNull != 0 {
		g.trapCbz(true, false, x, TrapNullReference)
	}
	return x
}

// orHost jumps at cc to code that has the host do instruction pc and goes
// on after it. The instruction must not have written its result, nor a
// register that has a slot. done is to be called at its end.
func (g *agen) orHost(pc int) (slow func(cc acond), done func()) {
	state := g.snapshot()
	var outs []int
	return func(cc acond) { outs = append(outs, g.bcond(cc)) }, func() {
		back := g.pos()
		g.cold = append(g.cold, func() {
			for _, at := range outs {
				g.here(at)
			}
			g.restore(state)
			g.exitTo(exitRare, pc)
			for i, e := range state.cache {
				if e.used {
					g.loadHeld(heldReg{s: e.s, r: g.cregs[i], kind: e.kind})
				}
			}
			g.link(g.b(), back)
		})
	}
}

// gc compiles an instruction of opStructNew on; false for one that it
// leaves to the host.
func (g *agen) gc(pc int, in *instr) bool {
	switch op := in.op; op {
	case opStructNew, opStructNewDef:
		d := typeAt(uint32(in.imm))
		if d.size > maxSmall {
			return false
		}
		slow, done := g.orHost(pc)
		g.bump(d, uint64(d.size), slow)
		if op == opStructNew {
			for i, a := range g.fn.args[in.b : in.b+in.c] {
				f := &d.fields[i]
				g.storeArg(x0, uint64(f.off), &a, fieldKind(f, false))
			}
		}
		g.st(in.a, x0)
		done()
	case opArrayNewFixed:
		d := typeAt(uint32(in.imm))
		f := &d.fields[0]
		size := (arrayData + uint64(in.c)*uint64(f.size()) + 7) &^ 7
		if size > maxSmall {
			return false
		}
		slow, done := g.orHost(pc)
		g.bump(d, size, slow)
		g.movImm(x1, uint64(in.c))
		g.str32(x1, x0, arrayLength)
		for i, a := range g.fn.args[in.b : in.b+in.c] {
			g.storeArg(x0, arrayData+uint64(i)*uint64(f.size()), &a, fieldKind(f, false))
		}
		g.st(in.a, x0)
		done()
	case opArrayNew, opArrayNewDef:
		g.newArray(pc, in)
	case opStructGet:
		x := g.refReg(x0, in.b, in.imm)
		g.loadKind(in.a, x, in.imm>>accOffset, in.imm&accKind)
	case opStructSet:
		x := g.refReg(x0, in.b, in.imm)
		g.storeKind(x, in.imm>>accOffset, in.c, in.imm&accKind)
	case opArrayLen:
		x := g.refReg(x0, in.b, in.imm)
		d := g.dst(in.a, x0)
		g.ldr32(d, x, arrayLength)
		g.st(in.a, d)
	case opArrayGet:
		x := g.refReg(x0, in.b, in.imm)
		g.element(x, in.c, in.imm&accKind)
		g.loadKind(in.a, x16, arrayData, in.imm&accKind)
	case opArraySet:
		x := g.refReg(x0, in.a, in.imm)
		g.element(x, in.b, in.imm&accKind)
		g.storeKind(x16, arrayData, in.c, in.imm&accKind)
	case opNullCheck:
		g.trapCbz(true, false, g.use(x0, in.b), TrapNullReference)
	case opRefI31:
		x, d := g.use(x0, in.b), g.dst(in.a, x0)
		g.lsl32(d, x, 1)
		g.emit(0x32000000 | d<<5 | d) // orr d, d, #1
		g.st(in.a, d)
	case opI31GetS, opI31GetU:
		x, d := g.refReg(x0, in.b, in.imm), g.dst(in.a, x0)
		enc := uint32(0x13017c00) // asr d, x, #1
		if op == opI31GetU {
			enc = 0x53017c00 // lsr
		}
		g.emit(enc | x<<5 | d)
		g.st(in.a, d)
	case opRefCast:
		if deepCast(ValType(in.imm)) {
			return false
		}
		yes, no, cc := g.refIs(in.b, ValType(in.imm))
		no = append(no, g.bcond(cc^1))
		g.traps[TrapIllegalCast] = append(g.traps[TrapIllegalCast], no...)
		for _, at := range yes {
			g.here(at)
		}
	case opRefTest:
		if deepCast(ValType(in.imm)) {
			return false
		}
		yes, no, cc := g.refIs(in.b, ValType(in.imm))
		g.cset(cc, x0)
		var ends []int
		for v, ats := range [][]int{no, yes} {
			if len(ats) == 0 {
				continue
			}
			ends = append(ends, g.b())
			for _, at := range ats {
				g.here(at)
			}
			g.movImm(x0, uint64(v))
		}
		for _, at := range ends {
			g.here(at)
		}
		g.st(in.a, x0)
	case opBrOnCast, opBrOnCastFail:
		to, stay, cc := g.refIs(in.b, ValType(in.c))
		if op == opBrOnCastFail {
			to, stay, cc = stay, to, cc^1
		}
		for _, at := range append(to, g.bcond(cc)) {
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

// bump puts a new object of type d and size in X0, or jumps by slow.
func (g *agen) bump(d *typeDef, size uint64, slow func(acond)) {
	g.ldr(x2, xCtx, 8*ctxHeap)
	g.ldr(x0, x2, 0)
	g.addImm(x1, x0, size)
	g.bumped(d, slow)
}

// bumped is the rest of an allocation: X2 is the heap, X0 the object and
// X1 its end.
func (g *agen) bumped(d *typeDef, slow func(acond)) {
	g.ldr(x3, x2, 8)
	g.cmp(true, x1, x3)
	slow(aHI)
	g.str(x1, x2, 0)
	g.movImm(x1, uint64(d.rtt()))
	g.str32(x1, x0, 0)
}

// newArray compiles array.new and array.new_default, of a length that is
// not known.
func (g *agen) newArray(pc int, in *instr) {
	d := typeAt(uint32(in.imm))
	k := fieldKind(&d.fields[0], false)
	shift := uint32(kindShift(k))
	slow, done := g.orHost(pc)
	n := g.use(x3, in.b)
	g.cmpImm(n, (maxSmall-arrayData)>>shift)
	slow(aHI)
	g.lsl32(x1, n, shift)
	g.emit(0x11000000 | (arrayData+7)<<10 | x1<<5 | x1) // add w1, w1, #15
	g.emit(0x121d7000 | x1<<5 | x1)                     // and w1, w1, #-8
	g.ldr(x2, xCtx, 8*ctxHeap)
	g.ldr(x0, x2, 0)
	g.emit(0x8b000000 | x1<<16 | x0<<5 | x1) // add x1, x0, x1
	g.bumped(d, slow)
	g.ld(x3, in.b)
	g.str32(x3, x0, arrayLength)
	if in.op == opArrayNew {
		end := g.cbz(false, false, x3)
		var store uint32 // with a post-index
		switch k {
		case fkF32, fkF64:
			v, _, ok := g.vreg(in.c)
			if !ok {
				v = 0
				g.ldF(k == fkF64, v, in.c)
			}
			store = 0xbc004400 | v
			if k == fkF64 {
				store = 0xfc008400 | v
			}
		case fkV128:
			g.ld(x1, in.c)
			g.ld(x2, in.c+1)
			store = 0xa8810000 | x2<<10 | x1 // stp x1, x2, [], #16
		default:
			store = [...]uint32{0x38001400, 0x78002400, 0xb8004400, 0xf8008400}[shift] | g.use(x1, in.c)
		}
		g.addImm(x16, x0, arrayData)
		loop := g.pos()
		g.emit(store | x16<<5)
		g.emit(0x71000400 | x3<<5 | x3) // subs w3, w3, #1
		g.link(g.bcond(aNE), loop)
		g.here(end)
	}
	g.st(in.a, x0)
	done()
}

// element sets X16 so that element slot i, of kind k, of the array in x is
// at X16 + arrayData; it traps if there is none. It uses X1 and X2.
func (g *agen) element(x, i uint32, k uint64) {
	n := g.use(x1, i)
	g.ldr32(x2, x, arrayLength)
	g.cmp(false, n, x2)
	g.trapIf(aHS, TrapArrayOutOfBounds)
	g.emit(0x8b204000 | n<<16 | uint32(kindShift(k))<<10 | x<<5 | x16) // add x16, x, n, uxtw #shift
}

// loadKind loads a field of kind k at n + off to slot a.
func (g *agen) loadKind(a, n uint32, off, k uint64) {
	switch k {
	case fkF32, fkF64: // as access
		v, _, ok := g.vreg(a)
		if !ok {
			v = 0
		}
		if k == fkF32 {
			g.memOp(0xbd400000, v, n, off, 4)
		} else {
			g.memOp(0xfd400000, v, n, off, 8)
		}
		g.stF(k == fkF64, a, v)
		return
	case fkV128:
		g.memOp(0xf9400000, x1, n, off, 8)
		g.memOp(0xf9400000, x2, n, off+8, 8)
		g.st(a, x1)
		g.st(a+1, x2)
		return
	}
	d := g.dst(a, x0)
	switch k {
	case fk8s:
		g.memOp(0x39c00000, d, n, off, 1)
	case fk8u:
		g.memOp(0x39400000, d, n, off, 1)
	case fk16s:
		g.memOp(0x79c00000, d, n, off, 2)
	case fk16u:
		g.memOp(0x79400000, d, n, off, 2)
	case fk32:
		g.memOp(0xb9400000, d, n, off, 4)
	default:
		g.memOp(0xf9400000, d, n, off, 8)
	}
	g.st(a, d)
}

// storeKind stores slot s to a field of kind k at n + off; it uses X1.
func (g *agen) storeKind(n uint32, off uint64, s uint32, k uint64) {
	switch k {
	case fkF32, fkF64:
		if v, _, ok := g.vreg(s); ok {
			if k == fkF32 {
				g.memOp(0xbd000000, v, n, off, 4)
			} else {
				g.memOp(0xfd000000, v, n, off, 8)
			}
			return
		}
	case fkV128:
		g.storeReg(n, off, g.use(x1, s), fk64)
		g.storeReg(n, off+8, g.use(x1, s+1), fk64)
		return
	}
	g.storeReg(n, off, g.use(x1, s), k)
}

// storeReg stores general register r to a field of kind k at n + off.
func (g *agen) storeReg(n uint32, off uint64, r uint32, k uint64) {
	switch k {
	case fk8s, fk8u:
		g.memOp(0x39000000, r, n, off, 1)
	case fk16s, fk16u:
		g.memOp(0x79000000, r, n, off, 2)
	case fk64, fkF64:
		g.memOp(0xf9000000, r, n, off, 8)
	default:
		g.memOp(0xb9000000, r, n, off, 4)
	}
}

// storeArg stores an operand to a field of a new object, at n + off.
func (g *agen) storeArg(n uint32, off uint64, a *gcArg, k uint64) {
	if !a.isConst {
		g.storeKind(n, off, a.slot, k)
		return
	}
	put := func(off, v, k uint64) {
		if v != 0 { // else as it is
			g.movImm(x1, v)
			g.storeReg(n, off, x1, k)
		}
	}
	if k == fkV128 {
		put(off, a.c, fk64)
		put(off+8, a.c2, fk64)
		return
	}
	put(off, a.c, k)
}

// refIs compares the reference of slot s with type t (castSpec): it is one
// if a jump of yes is taken, none if one of no is, and else if cc holds.
func (g *agen) refIs(s uint32, t ValType) (yes, no []int, cc acond) {
	null := t&castNonNull == 0
	object := t&castObject != 0
	t &= castMask
	x := g.use(x0, s)
	top := false
	switch t & refCode {
	case AnyRef, ExternRef, FuncRef, ExnRef:
		top = true
	}
	if null {
		if top && !t.Nullable() {
			g.emit(0xf100001f | x<<5) // cmp x, #0
			return nil, nil, aNE
		}
		if at := g.cbz(true, false, x); t.Nullable() {
			yes = append(yes, at)
		} else {
			no = append(no, at)
		}
	}
	if top {
		g.cmp(true, xZR, xZR)
		return yes, no, aEQ
	}
	kind := defStruct
	d := t.def()
	if d != nil {
		kind = d.kind
	}
	switch t & refCode {
	case EqRef:
		g.emit(0x12000400 | x<<5 | x1) // and w1, x, #3
		g.cmpImm(x1, 2)
		return yes, no, aNE
	case I31Ref:
		g.tst(x, 1)
		return yes, no, aNE
	case StructRef, ArrayRef, concreteRef:
	default: // null alone
		g.cmp(true, xZR, xZR)
		return yes, no, aNE
	}
	if d != nil && kind == defFunc {
		g.ldr32(x2, x, uint64(unsafe.Offsetof(Func{}.tid)))
		g.lsl32(x2, x2, rttShift)
	} else {
		if !object {
			g.tst(x, 2)
			no = append(no, g.bcond(aNE))
		}
		g.ldr32(x2, x, 0)
	}
	if d == nil {
		if t&refCode == ArrayRef {
			kind = defArray
		}
		g.movImm(x3, typeTableBase())
		g.emit(0x38606800 | x2<<16 | x3<<5 | x2) // ldrb w2, [x3, x2]
		g.cmpImm(x2, uint32(kind))
		return yes, no, aEQ
	}
	g.movImm(x1, uint64(d.rtt()))
	g.cmp(false, x2, x1)
	if !d.final {
		yes = append(yes, g.bcond(aEQ))
		g.supertype(x2, d)
	}
	return yes, no, aEQ
}

// supertype compares X1 with the supertype at d's depth of the type whose
// rtt is in r; it uses X3.
func (g *agen) supertype(r uint32, d *typeDef) {
	g.movImm(x3, typeTableBase()+descRTTs+4*uint64(len(d.above)-1))
	g.emit(0xb8606800 | r<<16 | x3<<5 | r) // ldr w r, [x3, r]
	g.cmp(false, r, x1)
}

// funcCheck traps unless the function at X16 is of type t or one below it.
func (g *agen) funcCheck(t *typeDef) {
	g.ldr32(x2, x16, uint64(unsafe.Offsetof(Func{}.tid)))
	g.movImm(x1, uint64(t.id))
	g.cmp(false, x2, x1)
	if t.final {
		g.trapIf(aNE, TrapIndirectCallType)
		return
	}
	if len(t.above)-1 > maxDepth {
		panic("call_indirect of a type with too many supertypes")
	}
	same := g.bcond(aEQ)
	g.lsl32(x2, x2, rttShift)
	g.movImm(x1, uint64(t.rtt()))
	g.supertype(x2, t)
	g.trapIf(aNE, TrapIndirectCallType)
	g.here(same)
}
