//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

// Inlining. A call has its arguments at the end of the caller's frame, where
// the callee's frame begins: the callee's instructions, with their slots
// moved there, do in the caller's code what the call does. The arguments and
// the results are then values like any others, which registers may have, and
// what the caller has in registers stays there. Languages that compile to
// structs and arrays leave this to the engine (V8 does it for them too);
// modules of LLVM's have most of it done.
//
// Small functions go wherever they are called, larger ones into loops, or
// where the only call is; what calls them on a path that ends in a trap or a
// throw keeps the call.

const (
	inlineDepth = 4
	inlineSmall = 10  // instructions
	inlineLarge = 24  // in a loop, or if there is one call
	inlineRoom  = 300 // how many more a function gets at least; at most as many as it has if that is more
)

// inline replaces calls in the module's functions, all in their first form,
// by what they call.
func inline(m *Module) {
	sizes := make([]int, len(m.code)) // of each function, 0 if it is not to be inlined
	calls := make([]int32, len(m.code))
	for i, fc := range m.code {
		sizes[i] = inlineSize(fc)
		for k := range fc.ins {
			if in := &fc.ins[k]; in.op == opCall && int(in.imm) >= m.importedFuncs {
				calls[int(in.imm)-m.importedFuncs]++
			}
		}
	}
	ps := pieces(m)
	done := make([]funcCode, len(m.code))
	eachPiece(len(ps), func(k int) {
		x := &inliner{m: m, sizes: sizes, calls: calls}
		for i := ps[k][0]; i < ps[k][1]; i++ {
			done[i] = x.function(m.code[i])
		}
	})
	for i, fc := range m.code {
		if d := &done[i]; d.ins != nil {
			fc.ins, fc.consts, fc.brTables, fc.args, fc.handlers = d.ins, d.consts, d.brTables, d.args, d.handlers
			fc.frameSize, fc.hiddenBase = d.frameSize, d.hiddenBase
		}
	}
}

// inlineSize is the size of a function that can be inlined, 0 for others.
func inlineSize(fc *funcCode) int {
	if len(fc.handlers) > 0 || fc.hiddenBase != fc.frameSize || len(fc.ins) > inlineLarge+4 {
		return 0
	}
	n := 1
	for i := range fc.ins {
		in := fc.ins[i]
		if in.op == opReturn || in.op == opJmp {
			continue
		}
		if in.op != opBrTable && !moveSlots(&in, 0) {
			return 0
		}
		n++
	}
	return n
}

type inliner struct {
	m     *Module
	sizes []int
	calls []int32
	fc    *funcCode
	out   funcCode
	room  int
	in    []int // the functions that are being inlined
	at    []uint32
	fixes []int // the branches whose targets are to be found
}

// function returns fc with its calls replaced, or nothing if none is.
func (x *inliner) function(fc *funcCode) funcCode {
	x.fc = fc
	x.room = max(inlineRoom, len(fc.ins))
	any := false
	for pc := range fc.ins {
		if in := &fc.ins[pc]; in.op == opCall && x.wanted(fc, pc, true) != nil {
			any = true
			break
		}
	}
	if !any {
		return funcCode{}
	}
	x.out = funcCode{frameSize: fc.hiddenBase, zero: fc.zero}
	x.out.ins = make([]instr, 0, len(fc.ins)+len(fc.ins)/2+16)
	x.in = append(x.in[:0], fc.code)
	x.expand(fc, 0)
	x.out.hiddenBase = x.out.frameSize
	x.out.frameSize += fc.frameSize - fc.hiddenBase
	return x.out
}

// wanted is the function that instruction pc of fc, a call, is to be
// replaced by, if any.
func (x *inliner) wanted(fc *funcCode, pc int, loop bool) *funcCode {
	i := int(fc.ins[pc].imm) - x.m.importedFuncs
	if i < 0 {
		return nil
	}
	n := x.sizes[i]
	if n == 0 || n > inlineSmall && !loop && x.calls[i] != 1 || n > x.room || len(x.in) > inlineDepth {
		return nil
	}
	for _, k := range x.in {
		if k == i {
			return nil
		}
	}
	for _, next := range fc.ins[pc+1 : min(pc+3, len(fc.ins))] {
		if next.op == opUnreachable || next.op == opThrow || next.op == opThrowRef {
			return nil
		}
	}
	return x.m.code[i]
}

// expand appends fc's instructions, for a frame that begins at slot base.
func (x *inliner) expand(fc *funcCode, base uint32) {
	inner := len(x.in) > 1
	at, fixes := len(x.at), len(x.fixes)
	x.at = append(x.at, make([]uint32, len(fc.ins)+1)...)
	loopEnds(fc, x.at[at:]) // each until its instruction comes
	consts := uint64(len(x.out.consts))
	x.out.consts = append(x.out.consts, fc.consts...)
	loops := 0 // where the last loop that the instruction is in ends
	for pc := range fc.ins {
		in := fc.ins[pc]
		if in.op == opCheck {
			loops = max(loops, int(x.at[at+pc]))
		}
		x.at[at+pc] = uint32(len(x.out.ins))
		switch {
		case in.op == opCall:
			callee := x.wanted(fc, pc, pc < loops)
			if callee == nil {
				break
			}
			x.room -= x.sizes[callee.code]
			frame := base + in.a
			x.out.frameSize = max(x.out.frameSize, int(frame)+callee.frameSize)
			x.zero(callee, frame)
			x.in = append(x.in, callee.code)
			x.expand(callee, frame)
			x.in = x.in[:len(x.in)-1]
			continue
		case in.op == opReturn && inner:
			dst, src := base, base+in.b
			for _, t := range fc.typ.Results {
				op := opCopy
				if t == V128 {
					op = opCopy2
				}
				if dst != src {
					x.out.ins = append(x.out.ins, instr{op: op, a: dst, b: src})
				}
				dst += uint32(t.slots())
				src += uint32(t.slots())
			}
			if pc != len(fc.ins)-1 {
				x.fixes = append(x.fixes, len(x.out.ins))
				x.out.ins = append(x.out.ins, instr{op: opJmp, imm: uint64(len(fc.ins))})
			}
			continue
		}
		if inner && in.b == fc.zero && isAccess(in.op) {
			moveSlots(&in, base)
			in.b = x.out.zero
		} else if base != 0 {
			moveSlots(&in, base)
		}
		switch {
		case isBranch(in.op):
			x.fixes = append(x.fixes, len(x.out.ins))
		case in.op == opBrTable:
			x.fixes = append(x.fixes, len(x.out.ins))
			x.out.brTables = append(x.out.brTables, fc.brTables[in.imm])
			in.imm = uint64(len(x.out.brTables) - 1)
		case in.op == opConst128, in.op == opSIMD+0x0d:
			in.imm += consts
		case in.op == opStructNew, in.op == opArrayNewFixed:
			from := uint32(len(x.out.args))
			for _, a := range fc.args[in.b : in.b+in.c] {
				a.slot += base
				x.out.args = append(x.out.args, a)
			}
			in.b = from
		}
		x.out.ins = append(x.out.ins, in)
	}
	x.at[at+len(fc.ins)] = uint32(len(x.out.ins))
	to := x.at[at:]
	for _, i := range x.fixes[fixes:] {
		in := &x.out.ins[i]
		if in.op != opBrTable {
			in.imm = uint64(to[in.imm])
			continue
		}
		t := make([]uint32, len(x.out.brTables[in.imm]))
		for k, pc := range x.out.brTables[in.imm] {
			t[k] = to[pc]
		}
		x.out.brTables[in.imm] = t
	}
	for _, h := range fc.handlers {
		h.start, h.end = int(to[h.start]), int(to[h.end])
		h.catches = append([]catchClause(nil), h.catches...)
		for k := range h.catches {
			h.catches[k].target = int(to[h.catches[k].target])
		}
		x.out.handlers = append(x.out.handlers, h)
	}
	x.at, x.fixes = x.at[:at], x.fixes[:fixes]
}

// zero appends what sets the locals of fc, with its frame at base, to zero.
func (x *inliner) zero(fc *funcCode, base uint32) {
	s := base + uint32(fc.paramSlots)
	for _, t := range x.m.codes[fc.code].locals {
		if t == V128 {
			x.out.ins = append(x.out.ins, instr{op: opConst128, a: s, imm: uint64(len(x.out.consts))})
			x.out.consts = append(x.out.consts, 0, 0)
		} else {
			x.out.ins = append(x.out.ins, instr{op: opConst, a: s})
		}
		s += uint32(t.slots())
	}
}

// loopEnds sets ends, for the head of each loop, to the index after the last
// branch back to it.
func loopEnds(fc *funcCode, ends []uint32) {
	for pc := range fc.ins {
		in := &fc.ins[pc]
		if isBranch(in.op) {
			if int(in.imm) <= pc {
				ends[in.imm] = uint32(pc + 1)
			}
		} else if in.op == opBrTable {
			for _, t := range fc.brTables[in.imm] {
				if int(t) <= pc {
					ends[t] = uint32(pc + 1)
				}
			}
		}
	}
}

// isAccess says whether op is a load or a store, whose address may be
// constant (funcCode.zero).
func isAccess(op uint16) bool {
	if op >= opSIMD && op < opSIMD+0x100 {
		k := simdShapes[op-opSIMD].kind
		return k == sLoad || k == sStore
	}
	return op >= opNum+0x28 && op <= opNum+0x3e
}

// moveSlots adds by to the slots that in names. It returns false for the
// instructions it does not know, and those that are not to be inlined.
func moveSlots(in *instr, by uint32) bool {
	a, b, c, imm := false, false, false, false
	switch op := in.op; {
	case op < opBrCmp:
		switch op {
		case opUnreachable, opJmp, opCheck:
		case opBrIf, opBrIfNot, opBrIfZero64, opBrIfNonZero64, opBrTable, opReturn, opGlobalSet, opGlobalSet2, opThrowRef:
			b = true
		case opCall, opConst, opConst128, opGlobalGet, opGlobalGet2, opRefFunc, opTableSize, opThrow:
			a = true
		case opCallIndirect, opCallRef, opCopy, opCopy2, opRefIsNull, opWrap, opTableGet:
			a, b = true, true
		case opSelect, opSelect2:
			a, b, c, imm = true, true, true, true
		case opTableSet:
			b, c = true, true
		case opMemoryCopy, opMemoryFill:
			a, b, c = true, true, true
		default:
			return false
		}
	case op < opNum:
		b = true
		c = op < opBrCmpI || op >= opBrCmp64 && op < opBrCmp64I || op >= opBrTest && op&tstImm == 0
	case op < opImm:
		switch w := byte(op - opNum); {
		case w >= 0x45:
			a, b, c = true, true, numSig[w].in2 != 0
		case w == 0x3f:
			a = true
		case w == 0x40:
			a, b = true, true
		case w >= 0x36:
			b, c = true, true
		default:
			a, b = true, true
		}
	case op < opSIMD:
		a, b = true, true
	case op < opAtomic:
		switch simdShapes[byte(op-opSIMD)].kind {
		case sStore, sStoreLane:
			b, c = true, true
		case sLoad, sSplat, sExtract, sUnary, sTest:
			a, b = true, true
		case sTernary:
			a, b, c, imm = true, true, true, true
		default:
			a, b, c = true, true, true
		}
	default:
		switch op {
		case opStructNew, opArrayNewFixed, opStructNewDef: // b is an index
			a = true
		case opStructGet, opArrayNewDef, opArrayLen, opRefTest, opRefI31, opI31GetS, opI31GetU:
			a, b = true, true
		case opStructSet:
			b, c = true, true
		case opArrayNew, opArrayGet, opArraySet:
			a, b, c = true, true, true
		case opRefCast, opNullCheck, opBrOnCast, opBrOnCastFail:
			b = true
		default:
			return false
		}
	}
	if a {
		in.a += by
	}
	if b {
		in.b += by
	}
	if c {
		in.c += by
	}
	if imm {
		in.imm += uint64(by)
	}
	return true
}
