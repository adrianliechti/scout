//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"errors"
	"math/bits"
	"slices"
)

// Registers. Compiled code keeps the values that a function uses most, more
// those in loops, in registers: integers in general registers, floats and
// vectors in vector registers. What is kept is not a slot but a web of it:
// the instructions that write a slot and those that read what they wrote.
// Two uses of a slot that have nothing to do with each other, as almost all
// of the operand stack's have, are two webs, which may have different
// registers and different types; and a register has many webs, one after the
// other.
//
// Before a function's code is generated, assign finds the webs and their
// registers:
//
//   - operands lists the slots that each instruction reads and writes;
//   - the instructions are split into blocks, and what is live at the start
//     of each is found the usual way, backward until nothing changes;
//   - a scan from the end makes the intervals of each slot: from the
//     instruction that writes it to the last that reads that;
//   - intervals that a branch connects are one web (union-find);
//   - a web is worth what its instructions save by a register, eight times as
//     much in each loop, less what calls cost, which keep no registers; the
//     webs of the innermost loops choose first, among them those that are
//     worth the most for the time they take the register.
//
// The home of a web is its slot in the frame. A call, and an exit to the
// host, find the values they need there: before them the generators store
// the registers that may differ from the frame (dirty) and whose webs are
// live (unsaved), and after them load the registers of the live webs again
// (after). So too where a caught exception goes on, which every other way
// into stores the registers before. Everywhere else, the registers of all
// live webs have their values.
//
// Positions in the code are twice the index of an instruction for what it
// reads, and one more for what it writes: a result may take the register of
// an operand that is not needed any more. An instruction's code must read
// its operands before it writes the register of the result, or see that
// they are not the same.
//
// A v128 takes two slots, but counts as its first alone.
//
// A slot that holds an f32 keeps its upper half zero in the frame, as the
// interpreter does: the generators store the f32 and a zero.

// The kinds of values in registers: an integer in a general register, an
// f32, an f64 or a v128 in a vector register.
const (
	kGP = iota
	kF32
	kF64
	kVec
)

// The classes of values, for sets of them.
const (
	clInt = 1 << iota // i32, i64, references
	clF32
	clF64
	clVec // v128
)

// A place is a register that has a web: the kind in the upper two bits, then
// one that says it is a vector register, and its number.
type place uint8

const nowhere place = 0xff

func placeOf(kind uint8, r uint32) place {
	p := place(kind)<<6 | place(r)
	if kind != kGP {
		p |= 32
	}
	return p
}

func (p place) reg() uint32 { return uint32(p & 31) }
func (p place) kind() uint8 { return uint8(p >> 6) }
func (p place) bit() uint64 { return 1 << (p & 63) } // in the masks of registers

// A heldReg is a slot in a register of a kind.
type heldReg struct {
	s, r uint32
	kind uint8
	iv   int32 // its interval
}

// An access is a slot that an instruction reads or writes, the class of its
// value (0 if the instruction only moves it), and how.
type access struct {
	s  uint32
	cl uint8
	how
}

type how uint8

const (
	hDef   how = 1 << iota // it writes the slot
	hFrame                 // in the frame: a call's operands and results, and the host's
)

// What branches do at an instruction (regs.marks).
const (
	mTarget = 1 << iota // a branch goes here
	mLoop               // one from below does
	mCatch              // caught exceptions go on here
	mLeader             // a block begins
)

type codeBlock struct {
	start, end int32 // instructions
	edges      int32 // where its edges begin; the next block's are where they end
	falls      bool  // it may go on with the next block
}

// An edge is a way from a block to another one but the next. Slots from
// kill on, n of them, are written on the way (an exception's values).
type edge struct {
	to      int32
	kill, n uint32
}

// An interval is a run of positions through which a slot holds the value
// that is written at its start, or that comes from other blocks. The web of
// intervals is that of the root of parent, whose sums are the web's.
type interval struct {
	from, to uint32
	s        uint32
	parent   int32
	next     int32 // the next of the web's
	begins   int32 // the next that begins at the same instruction
	hint     int32 // one whose register would save a move
	def      int32 // the last instruction that writes the web
	gain     int64
	time     int64
	cl       uint8
	level    uint8
	p        place
}

type pending struct{ to, at int32 }

type regs struct {
	accs  []access
	accAt []uint32 // where each instruction's accesses begin
	marks []uint8  // of each instruction

	blocks  []codeBlock
	blockAt []int32 // the block that begins at an instruction
	edges   []edge
	seen    []int32
	nums    []int32    // each slot's number in the sets of live slots, or -1
	named   []uint32   // the slots with numbers
	sets    []uint64   // the sets: gen, kill and live-in of each block
	words   int        // of a set
	set     []uint64   // one set
	ivs     []interval //
	open    []int32    // each slot's interval that the scan is in, -1, or untracked
	entryAt []int32    // where each block's intervals begin in entries
	entries []int32    // the intervals live at the blocks' starts, as liveIn has their slots
	exits   []int32    // the same at the ends of the edges from below
	pending []pending  // which they are
	order   []int32
	webs    []int32
	rows    [64]uint8 // each register's row in taken
	freq    []int64   // the instructions' frequencies, summed up
	callsF  []int64   // the calls'
	depth   []int32
	taken   []uint64 // of each register, the positions that a web has it
	tw      int      // the words for each
	used    uint64   // the registers that webs have
	startAt []int32  // the intervals that begin at each instruction

	// while the code is generated
	pc      int
	rd, wr  []place // where the slots are for the instruction's reads, and its writes
	now     [64]heldReg
	then    [64]heldReg // what the registers have after the instruction
	changes []uint32    // the slots for which wr differs from rd
	known   knowing
	dirty   uint64   // the registers that may differ from the frame
	dirtyIn []uint64 // the same at each instruction that branches go to
	list    []heldReg
}

const untracked = -2

var (
	errHeld  = errors.New("wasm: compile: a slot in a register read in the frame")
	errDirty = errors.New("wasm: compile: a register written that the loop's head does not know of")
)

func classOf(t ValType) uint8 {
	switch t {
	case F32:
		return clF32
	case F64:
		return clF64
	case V128:
		return clVec
	}
	return clInt
}

// kindClass is the class of a field of kind k (fk*).
func kindClass(k uint64) uint8 {
	switch k {
	case fkF32:
		return clF32
	case fkF64:
		return clF64
	case fkV128:
		return clVec
	}
	return clInt
}

func (r *regs) use(s uint32, cl uint8) { r.accs = append(r.accs, access{s, cl, 0}) }
func (r *regs) put(s uint32, cl uint8) { r.accs = append(r.accs, access{s, cl, hDef}) }

// address records the read of an address, unless it is constant.
func (r *regs) address(fc *funcCode, s uint32) {
	if s != fc.zero {
		r.use(s, clInt)
	}
}

// useFrame records the reads of the n slots from s on in the frame.
func (r *regs) useFrame(s, n uint32) {
	for i := range n {
		r.accs = append(r.accs, access{s + i, clInt, hFrame})
	}
}

// values records the accesses of values of types ts from slot s on.
func (r *regs) values(s uint32, ts []ValType, how how) {
	for _, t := range ts {
		r.accs = append(r.accs, access{s, classOf(t), how})
		s += uint32(t.slots())
	}
}

// operands records the accesses of an instruction, its reads first.
func (r *regs) operands(m *Module, fc *funcCode, in *instr) {
	switch op := in.op; {
	case op < opBrCmp:
		r.plainOperands(m, fc, in)
	case op < opNum:
		r.use(in.b, clInt)
		if op < opBrCmpI || op >= opBrCmp64 && op < opBrCmp64I || op >= opBrTest && op&tstImm == 0 {
			r.use(in.c, clInt)
		}
	case op < opImm:
		w := byte(op - opNum)
		switch {
		case w >= 0x45:
			sig := &numSig[w]
			r.use(in.b, classOf(sig.in1))
			if sig.in2 != 0 {
				r.use(in.c, classOf(sig.in2))
			}
			r.put(in.a, classOf(sig.out))
		case w == 0x3f: // memory.size
			r.put(in.a, clInt)
		case w == 0x40: // memory.grow
			r.useFrame(in.b, 1)
			r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
		case w >= 0x36:
			r.address(fc, in.b)
			r.use(in.c, classOf(memOps[w-0x28].t))
		default:
			r.address(fc, in.b)
			r.put(in.a, classOf(memOps[w-0x28].t))
		}
	case op < opFC:
		sig := &numSig[byte(op-opImm)]
		r.use(in.b, classOf(sig.in1))
		r.put(in.a, classOf(sig.out))
	case op < opSIMD:
		cl := uint8(clF32)
		if (op-opFC)&2 != 0 {
			cl = clF64
		}
		r.use(in.b, cl)
		r.put(in.a, clInt)
	case op < opAtomic:
		r.simdOperands(fc, in)
	case op < opStructNew:
		r.atomicOperands(in)
	default:
		r.gcOperands(fc, in)
	}
}

func (r *regs) plainOperands(m *Module, fc *funcCode, in *instr) {
	switch op := in.op; op {
	case opBrIf, opBrIfNot, opBrIfZero64, opBrIfNonZero64, opBrTable:
		r.use(in.b, clInt)
	case opReturn:
		r.values(in.b, fc.typ.Results, 0)
	case opCall, opReturnCall, opCallIndirect, opReturnCallIndirect, opCallRef, opReturnCallRef:
		var t *FuncType
		if op == opCall || op == opReturnCall {
			t = m.funcType(uint32(in.imm))
		} else {
			t = typeOf(uint32(in.imm))
			r.use(in.b, clInt)
		}
		r.values(in.a, t.Params, hFrame)
		if op == opCall || op == opCallIndirect || op == opCallRef {
			r.values(in.a, t.Results, hDef|hFrame)
		}
	case opThrow:
		r.values(in.a, m.tagType(int(in.imm)).Params, hFrame)
	case opThrowRef:
		r.useFrame(in.b, 1)
	case opConst, opGlobalGet:
		r.put(in.a, 0)
	case opConst128, opGlobalGet2:
		r.put(in.a, clVec)
	case opCopy:
		r.use(in.b, 0)
		r.put(in.a, 0)
	case opCopy2:
		r.use(in.b, clVec)
		r.put(in.a, clVec)
	case opSelect, opSelect2:
		cl := uint8(0)
		if op == opSelect2 {
			cl = clVec
		}
		r.use(in.b, cl)
		r.use(in.c, cl)
		r.use(uint32(in.imm), clInt)
		r.put(in.a, cl)
	case opGlobalSet:
		r.use(in.b, 0)
	case opGlobalSet2:
		r.use(in.b, clVec)
	case opRefIsNull, opWrap:
		r.use(in.b, clInt)
		r.put(in.a, clInt)
	case opRefFunc:
		r.put(in.a, clInt)
	case opTableSize:
		r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
	case opTableGet:
		r.useFrame(in.b, 1)
		r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
	case opTableSet:
		r.useFrame(in.b, 1)
		r.useFrame(in.c, 1)
	case opTableGrow:
		r.useFrame(in.b, 1)
		r.useFrame(in.c, 1)
		r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
	case opTableFill, opTableCopy, opTableInit, opMemoryInit:
		r.useFrame(in.a, 1)
		r.useFrame(in.b, 1)
		r.useFrame(in.c, 1)
	case opMemoryCopy, opMemoryFill:
		r.use(in.a, clInt)
		r.use(in.b, clInt)
		r.use(in.c, clInt)
	}
}

func (r *regs) simdOperands(fc *funcCode, in *instr) {
	sh := &simdShapes[byte(in.op-opSIMD)]
	switch sh.kind {
	case sLoad:
		r.address(fc, in.b)
		r.put(in.a, clVec)
	case sStore, sStoreLane:
		r.address(fc, in.b)
		r.use(in.c, clVec)
	case sSplat:
		r.use(in.b, classOf(sh.t))
		r.put(in.a, clVec)
	case sExtract:
		r.use(in.b, clVec)
		r.put(in.a, classOf(sh.t))
	case sReplace:
		r.use(in.b, clVec)
		r.use(in.c, classOf(sh.t))
		r.put(in.a, clVec)
	case sUnary:
		r.use(in.b, clVec)
		r.put(in.a, clVec)
	case sTest:
		r.use(in.b, clVec)
		r.put(in.a, clInt)
	case sBinary, sShuffle:
		r.use(in.b, clVec)
		r.use(in.c, clVec)
		r.put(in.a, clVec)
	case sShift:
		r.use(in.b, clVec)
		r.use(in.c, clInt)
		r.put(in.a, clVec)
	case sTernary:
		r.use(in.b, clVec)
		r.use(in.c, clVec)
		r.use(uint32(in.imm), clVec)
		r.put(in.a, clVec)
	case sLoadLane:
		r.use(in.b, clInt)
		r.use(in.c, clVec)
		r.put(in.a, clVec)
	}
}

func (r *regs) atomicOperands(in *instr) {
	switch sub := in.op - opAtomic; {
	case sub < 0x10: // the host's: notify, and the waits
		if sub == 0 {
			r.useFrame(in.b, 1)
			r.useFrame(in.c, 1)
		} else {
			r.useFrame(in.b, 3)
		}
		r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
	case sub <= 0x16: // loads
		r.use(in.b, clInt)
		r.put(in.a, clInt)
	case sub <= 0x1d: // stores
		r.use(in.b, clInt)
		r.use(in.c, clInt)
	case sub <= 0x47:
		r.use(in.b, clInt)
		r.use(in.c, clInt)
		r.put(in.a, clInt)
	default: // cmpxchg
		r.use(in.b, clInt)
		r.use(in.b+1, clInt)
		r.use(in.b+2, clInt)
		r.put(in.a, clInt)
	}
}

func (r *regs) gcOperands(fc *funcCode, in *instr) {
	switch op := in.op; op {
	case opStructNew, opArrayNewFixed:
		d := typeAt(uint32(in.imm))
		for i, a := range fc.args[in.b : in.b+in.c] {
			if a.isConst {
				continue
			}
			if op == opArrayNewFixed {
				i = 0
			}
			r.use(a.slot, kindClass(fieldKind(&d.fields[i], false)))
		}
		r.put(in.a, clInt)
	case opStructNewDef:
		r.put(in.a, clInt)
	case opStructGet:
		r.use(in.b, clInt)
		r.put(in.a, kindClass(in.imm&accKind))
	case opStructSet:
		r.use(in.b, clInt)
		r.use(in.c, kindClass(in.imm&accKind))
	case opArrayNew:
		r.use(in.b, clInt)
		r.use(in.c, kindClass(fieldKind(&typeAt(uint32(in.imm)).fields[0], false)))
		r.put(in.a, clInt)
	case opArrayNewData, opArrayNewElem:
		r.useFrame(in.b, 2)
		r.accs = append(r.accs, access{in.a, clInt, hDef | hFrame})
	case opArrayGet:
		r.use(in.b, clInt)
		r.use(in.c, clInt)
		r.put(in.a, kindClass(in.imm&accKind))
	case opArraySet:
		r.use(in.a, clInt)
		r.use(in.b, clInt)
		r.use(in.c, kindClass(in.imm&accKind))
	case opArrayFill:
		r.useFrame(in.b, 2)
		r.values(in.b+2, []ValType{typeAt(uint32(in.imm)).fields[0].typ}, hFrame)
		r.useFrame(in.c, 1)
	case opArrayCopy:
		r.useFrame(in.b, 5)
	case opArrayInitData, opArrayInitElem:
		r.useFrame(in.b, 4)
	case opRefCast, opNullCheck, opBrOnCast, opBrOnCastFail:
		r.use(in.b, clInt)
	default: // array.new_default, array.len, ref.test, the i31s
		r.use(in.b, clInt)
		r.put(in.a, clInt)
	}
}

// isCall says whether op is a call that comes back.
func isCall(op uint16) bool { return op == opCall || op == opCallIndirect || op == opCallRef }

// isEnd says whether nothing goes on after op.
func isEnd(op uint16) bool {
	switch op {
	case opUnreachable, opJmp, opBrTable, opReturn, opReturnCall, opReturnCallIndirect, opReturnCallRef,
		opThrow, opThrowRef, opRethrow:
		return true
	}
	return false
}

// throws says whether op may throw an exception in the function itself.
func throws(op uint16) bool {
	return isCall(op) || op == opThrow || op == opThrowRef || op == opRethrow
}

func resized[T any](s []T, n int) []T { return slices.Grow(s[:0], n)[:n] }

func cleared[T any](s []T, n int) []T {
	s = resized(s, n)
	clear(s)
	return s
}

func filled(s []int32, n int, v int32) []int32 {
	s = resized(s, n)
	for i := range s {
		s[i] = v
	}
	return s
}

// assign finds the webs of fc and gives them registers, of gp the integers,
// of fp the floats and, if vectors, the vectors.
func (r *regs) assign(m *Module, fc *funcCode, gp, fp []uint32, vectors bool) {
	n := len(fc.ins)
	r.accs, r.accAt = r.accs[:0], resized(r.accAt, n+1)
	r.marks = cleared(r.marks, n+1)
	r.depth = cleared(r.depth, n+1)
	for pc := range fc.ins {
		r.accAt[pc] = uint32(len(r.accs))
		in := &fc.ins[pc]
		r.operands(m, fc, in)
		switch op := in.op; {
		case isBranch(op):
			r.mark(pc, int(in.imm))
		case op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				r.mark(pc, int(t))
			}
			r.marks[pc+1] |= mLeader
		case isEnd(op), len(fc.handlers) > 0 && throws(op):
			r.marks[pc+1] |= mLeader
		}
	}
	r.accAt[n] = uint32(len(r.accs))
	for _, h := range fc.handlers {
		for _, c := range h.catches {
			r.marks[c.target] |= mTarget | mCatch
		}
	}
	r.split(m, fc)
	r.liveness(fc)
	r.scan(fc)
	r.choose(fc, gp, fp, vectors)
	r.begin(fc)
	r.beginKnowing(m)
}

// mark records a branch from an instruction to another.
func (r *regs) mark(from, to int) {
	r.marks[to] |= mTarget
	if to <= from {
		r.marks[to] |= mLoop
		r.depth[to]++
		r.depth[from+1]--
	}
	r.marks[from+1] |= mLeader
}

// split makes the blocks and the edges between them.
func (r *regs) split(m *Module, fc *funcCode) {
	n := len(fc.ins)
	r.blocks, r.edges = r.blocks[:0], r.edges[:0]
	r.blockAt = resized(r.blockAt, n+1)
	for pc := range fc.ins {
		if pc == 0 || r.marks[pc]&(mTarget|mLeader) != 0 {
			r.blockAt[pc] = int32(len(r.blocks))
			r.blocks = append(r.blocks, codeBlock{start: int32(pc)})
		}
	}
	r.seen = filled(r.seen, len(r.blocks), -1)
	for b := range r.blocks {
		bl := &r.blocks[b]
		bl.edges = int32(len(r.edges))
		bl.end = int32(n)
		if b+1 < len(r.blocks) {
			bl.end = r.blocks[b+1].start
		}
		pc := int(bl.end) - 1
		in := &fc.ins[pc]
		bl.falls = !isEnd(in.op) && pc+1 < n
		to := func(t int) {
			if t < n && r.seen[r.blockAt[t]] != int32(b) {
				r.seen[r.blockAt[t]] = int32(b)
				r.edges = append(r.edges, edge{to: r.blockAt[t]})
			}
		}
		switch {
		case isBranch(in.op):
			to(int(in.imm))
		case in.op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				to(int(t))
			}
		case len(fc.handlers) > 0 && throws(in.op):
			r.handlerEdges(m, fc, pc)
		}
	}
	r.blocks = append(r.blocks, codeBlock{start: int32(n), end: int32(n), edges: int32(len(r.edges))}) // the end
}

// handlerEdges adds the edges to where an exception that instruction pc
// throws may go on (findCatch).
func (r *regs) handlerEdges(m *Module, fc *funcCode, pc int) {
	h := -1
	for i := len(fc.handlers) - 1; i >= 0; i-- {
		if hh := &fc.handlers[i]; hh.start <= pc && pc < hh.end {
			h = i
			break
		}
	}
	for h >= 0 {
		hh := &fc.handlers[h]
		if hh.delegate {
			h = hh.next
			continue
		}
		for _, c := range hh.catches {
			if c.target >= len(fc.ins) {
				continue
			}
			n := 0
			if c.tag >= 0 {
				n = slotCount(m.tagType(c.tag).Params)
			}
			if c.ref {
				n++
			}
			r.edges = append(r.edges, edge{to: r.blockAt[c.target], kill: c.dst, n: uint32(n)})
			if c.tag < 0 {
				return
			}
		}
		h = hh.parent
	}
}

func (r *regs) out(b int) []edge { return r.edges[r.blocks[b].edges:r.blocks[b+1].edges] }

// maxSets bounds the sets of live slots of a function, in words: the slots
// beyond are not tracked, and stay in the frame.
const maxSets = 1 << 19

// liveness finds the slots that are live at the start of each block. Only
// those that a block reads before it writes them have a number there; the
// others live and die within blocks.
func (r *regs) liveness(fc *funcCode) {
	nb := len(r.blocks) - 1
	r.nums = filled(r.nums, fc.frameSize, -1)
	r.open = filled(r.open, fc.frameSize, -1)
	for s := fc.hiddenBase; s < fc.frameSize; s++ {
		r.open[s] = untracked
	}
	r.named = r.named[:0]
	written := filled(r.startAt, fc.frameSize, -1) // the last block that writes each slot
	r.startAt = written
	limit := max(maxSets/nb, 1) * 64
	for b := range nb {
		bl := &r.blocks[b]
		for _, a := range r.accs[r.accAt[bl.start]:r.accAt[bl.end]] {
			switch {
			case a.how&hDef != 0:
				written[a.s] = int32(b)
			case written[a.s] != int32(b) && r.nums[a.s] < 0 && r.open[a.s] != untracked:
				if len(r.named) == limit {
					r.open[a.s] = untracked
					continue
				}
				r.nums[a.s] = int32(len(r.named))
				r.named = append(r.named, a.s)
			}
		}
	}
	w := (len(r.named) + 63) / 64
	r.words = w
	r.sets = cleared(r.sets, 3*(nb+1)*w)
	r.set = cleared(r.set, w)
	if w == 0 {
		return
	}
	for b := range nb {
		bl := &r.blocks[b]
		gen, kill := r.sets[3*b*w:(3*b+1)*w], r.sets[(3*b+1)*w:(3*b+2)*w]
		for _, a := range r.accs[r.accAt[bl.start]:r.accAt[bl.end]] {
			i := r.nums[a.s]
			if i < 0 {
				continue
			}
			bit := uint64(1) << (i & 63)
			if a.how&hDef != 0 {
				kill[i>>6] |= bit
			} else if kill[i>>6]&bit == 0 {
				gen[i>>6] |= bit
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for b := nb - 1; b >= 0; b-- {
			out := r.liveOut(b)
			gen, kill, in := r.sets[3*b*w:(3*b+1)*w], r.sets[(3*b+1)*w:(3*b+2)*w], r.liveIn(b)
			for i := range in {
				if v := gen[i] | out[i]&^kill[i]; v != in[i] {
					in[i] = v
					changed = true
				}
			}
		}
	}
}

// liveIn is the set of the slots live at the start of block b.
func (r *regs) liveIn(b int) []uint64 { return r.sets[(3*b+2)*r.words : (3*b+3)*r.words] }

// liveOut is the set of those live at its end, in r.set.
func (r *regs) liveOut(b int) []uint64 {
	set := r.set
	clear(set)
	if r.blocks[b].falls {
		copy(set, r.liveIn(b+1))
	}
	for _, e := range r.out(b) {
		in := r.liveIn(int(e.to))
		if e.n == 0 {
			for i, v := range in {
				set[i] |= v
			}
			continue
		}
		for i, v := range in {
			for ; v != 0; v &= v - 1 {
				if k := i<<6 + bits.TrailingZeros64(v); !e.kills(r.named[k]) {
					set[i] |= v & -v
				}
			}
		}
	}
	return set
}

func (e *edge) kills(s uint32) bool { return s-e.kill < e.n }

// scan makes the intervals, from the code's end to its start.
func (r *regs) scan(fc *funcCode) {
	n := len(fc.ins)
	r.freq, r.callsF = resized(r.freq, n+1), resized(r.callsF, n+1)
	r.freq[0], r.callsF[0] = 0, 0
	depth := int32(0)
	for pc := range fc.ins {
		depth += r.depth[pc]
		r.depth[pc] = min(depth, 6)
		f := int64(1) << (3 * min(depth, 6))
		r.freq[pc+1] = r.freq[pc] + f
		if !isCall(fc.ins[pc].op) {
			f = 0
		}
		r.callsF[pc+1] = r.callsF[pc] + f
	}
	r.ivs = r.ivs[:0]
	r.entryAt = resized(r.entryAt, len(r.blocks))
	r.entries, r.exits, r.pending = r.entries[:0], r.exits[:0], r.pending[:0]
	begin := func(s, to uint32) int32 {
		i := int32(len(r.ivs))
		r.ivs = append(r.ivs, interval{to: to, s: s, parent: i, next: -1, hint: -1, def: -1, p: nowhere})
		return i
	}
	for b := len(r.blocks) - 2; b >= 0; b-- {
		bl := &r.blocks[b]
		if !bl.falls {
			r.each(r.liveIn(b+1), func(s uint32) { // those of the next block begin there
				r.ivs[r.open[s]].from = 2 * uint32(bl.end)
				r.open[s] = -1
			})
		}
		r.each(r.liveOut(b), func(s uint32) {
			if r.open[s] < 0 {
				r.open[s] = begin(s, 2*uint32(bl.end)-1)
			}
		})
		r.joinEdges(b)
		for pc := bl.end - 1; pc >= bl.start; pc-- {
			accs := r.accs[r.accAt[pc]:r.accAt[pc+1]]
			f, level := r.freq[pc+1]-r.freq[pc], uint8(r.depth[pc])
			def := int32(-1)
			for k := len(accs) - 1; k >= 0; k-- {
				a := accs[k]
				i := r.open[a.s]
				if i == untracked {
					continue
				}
				p := 2 * uint32(pc)
				if a.how&hDef != 0 {
					p++
					if i < 0 {
						i = begin(a.s, p)
					}
					r.ivs[i].from = p
					r.ivs[i].def = pc
					r.open[a.s] = -1
					def = i
				} else if i < 0 {
					i = begin(a.s, p)
					r.open[a.s] = i
				}
				iv := &r.ivs[i]
				iv.cl |= a.cl
				if a.how&hFrame != 0 {
					iv.gain -= f
				} else {
					iv.gain += f
					iv.level = max(iv.level, level)
				}
				if a.how&hDef == 0 && k == 0 && def >= 0 {
					r.ivs[def].hint = i
					if iv.hint < 0 {
						iv.hint = def
					}
				}
			}
		}
		if r.marks[bl.start]&mTarget != 0 {
			r.joinEntry(b, r.marks[bl.start]&(mLoop|mCatch) != 0)
		}
	}
	r.each(r.liveIn(0), func(s uint32) {
		r.ivs[r.open[s]].from = 0
		r.open[s] = -1
	})
}

// each calls f for the slots of a set.
func (r *regs) each(set []uint64, f func(s uint32)) {
	for i, v := range set {
		for ; v != 0; v &= v - 1 {
			f(r.named[i<<6+bits.TrailingZeros64(v)])
		}
	}
}

// joinEdges joins the intervals that are live at the end of block b, where
// the scan is, with those at the start of the blocks that its edges go to,
// or notes them for when the scan gets there.
func (r *regs) joinEdges(b int) {
	for _, e := range r.out(b) {
		if len(r.named) == 0 {
			return
		}
		at := r.entryAt[e.to]
		back := int(e.to) <= b
		if back {
			r.pending = append(r.pending, pending{e.to, int32(len(r.exits))})
		}
		for i, v := range r.liveIn(int(e.to)) {
			for ; v != 0; v &= v - 1 {
				s := r.named[i<<6+bits.TrailingZeros64(v)]
				x := r.open[s]
				if e.kills(s) {
					x = -1
				}
				if back {
					r.exits = append(r.exits, x)
					continue
				}
				if x >= 0 {
					r.join(x, r.entries[at])
				} else {
					r.ivs[r.entries[at]].def = r.blocks[e.to].start // written on the way
				}
				at++
			}
		}
	}
}

// joinEntry notes the intervals live at the start of block b, where the scan
// is, and joins them with those of the edges from below.
func (r *regs) joinEntry(b int, loop bool) {
	at := len(r.entries)
	r.entryAt[b] = int32(at)
	r.each(r.liveIn(b), func(s uint32) { r.entries = append(r.entries, r.open[s]) })
	if !loop {
		return
	}
	n := 0
	for _, p := range r.pending {
		if int(p.to) != b {
			r.pending[n] = p
			n++
			continue
		}
		for i, y := range r.entries[at:] {
			if x := r.exits[int(p.at)+i]; x >= 0 {
				r.join(x, y)
			} else {
				r.ivs[y].def = r.blocks[b].start
			}
		}
	}
	r.pending = r.pending[:n]
}

func (r *regs) join(x, y int32) {
	if x == y {
		return
	}
	if x, y = r.root(x), r.root(y); x != y {
		r.ivs[x].parent = y
	}
}

// root is the interval that stands for the web of interval i.
func (r *regs) root(i int32) int32 {
	for r.ivs[i].parent != i {
		r.ivs[i].parent = r.ivs[r.ivs[i].parent].parent
		i = r.ivs[i].parent
	}
	return i
}

// choose gives the webs registers, those that are worth the most first.
func (r *regs) choose(fc *funcCode, gp, fp []uint32, vectors bool) {
	r.webs = r.webs[:0]
	for i := range r.ivs {
		iv := &r.ivs[i]
		iv.time += r.freq[(iv.to+1)/2] - r.freq[iv.from/2] + 1
		if from, to := (iv.from+1)/2, (iv.to+1)/2; from < to {
			if calls := r.callsF[to] - r.callsF[from]; calls > 0 {
				iv.gain -= calls // the loads after them
				if iv.from&1 != 0 {
					iv.gain -= r.freq[iv.def+1] - r.freq[iv.def] // and the store before the first
				}
			}
		}
		w := r.root(int32(i))
		if w == int32(i) {
			r.webs = append(r.webs, w)
			continue
		}
		web := &r.ivs[w]
		iv.next, web.next = web.next, int32(i)
		web.gain += iv.gain
		web.time += iv.time
		web.cl |= iv.cl
		web.level = max(web.level, iv.level)
		web.def = max(web.def, iv.def)
	}
	// in the order of their worth: by its logarithm to a quarter, which is
	// near enough
	const keys = 7 * 128
	log := func(v int64) int {
		l := bits.Len64(uint64(v))
		return l<<2 | int(v<<3>>l)&3
	}
	var counts [keys + 1]int32
	n := 0
	for _, w := range r.webs {
		iv := &r.ivs[w]
		if iv.gain <= 0 || iv.cl&(iv.cl-1) != 0 || iv.cl == clVec && !vectors {
			continue
		}
		k := keys - 1 - (int(iv.level)*128 + max(min(log(iv.gain)-log(iv.time)+100, 127), 0))
		iv.time = int64(k)
		counts[k+1]++
		r.webs[n] = w
		n++
	}
	r.webs = r.webs[:n]
	for k := range keys {
		counts[k+1] += counts[k]
	}
	r.order = resized(r.order, n)
	for _, w := range r.webs {
		k := r.ivs[w].time
		r.order[counts[k]] = w
		counts[k]++
	}
	r.tw = (2*len(fc.ins) + 2 + 63) / 64
	r.taken = cleared(r.taken, (len(gp)+len(fp))*r.tw)
	r.used = 0
	for i, reg := range gp {
		r.rows[placeOf(kGP, reg)&63] = uint8(i)
	}
	for i, reg := range fp {
		r.rows[placeOf(kF64, reg)&63] = uint8(len(gp) + i)
	}
	for _, w := range r.order {
		iv := &r.ivs[w]
		kind, of := uint8(kGP), gp
		switch iv.cl {
		case clF32:
			kind, of = kF32, fp
		case clF64:
			kind, of = kF64, fp
		case clVec:
			kind, of = kVec, fp
		}
		p := nowhere
		for i := w; i >= 0 && p == nowhere; i = r.ivs[i].next {
			if h := r.ivs[i].hint; h >= 0 {
				if hp := r.ivs[r.root(h)].p; hp != nowhere && (hp.kind() == kGP) == (kind == kGP) && r.free(hp, w) {
					p = placeOf(kind, hp.reg())
				}
			}
		}
		for i := 0; i < len(of) && p == nowhere; i++ {
			if pi := placeOf(kind, of[i]); r.free(pi, w) {
				p = pi
			}
		}
		if p != nowhere {
			r.take(p, w)
		}
	}
}

// free says whether no web has register p when web w is live.
func (r *regs) free(p place, w int32) bool {
	row := int(r.rows[p&63]) * r.tw
	t := r.taken[row : row+r.tw]
	for i := w; i >= 0; i = r.ivs[i].next {
		iv := &r.ivs[i]
		a, b := iv.from>>6, iv.to>>6
		first, last := ^uint64(0)<<(iv.from&63), ^uint64(0)>>(63-iv.to&63)
		if a == b {
			if t[a]&first&last != 0 {
				return false
			}
			continue
		}
		if t[a]&first|t[b]&last != 0 {
			return false
		}
		for _, v := range t[a+1 : b] {
			if v != 0 {
				return false
			}
		}
	}
	return true
}

// take gives web w register p.
func (r *regs) take(p place, w int32) {
	r.used |= p.bit()
	row := int(r.rows[p&63]) * r.tw
	t := r.taken[row : row+r.tw]
	for i := w; i >= 0; i = r.ivs[i].next {
		iv := &r.ivs[i]
		iv.p = p
		a, b := iv.from>>6, iv.to>>6
		first, last := ^uint64(0)<<(iv.from&63), ^uint64(0)>>(63-iv.to&63)
		if a == b {
			t[a] |= first & last
			continue
		}
		t[a] |= first
		t[b] |= last
		for k := a + 1; k < b; k++ {
			t[k] = ^uint64(0)
		}
	}
}

// live is the registers whose webs are live at position p.
func (r *regs) live(p uint32) uint64 {
	m := uint64(0)
	for u := r.used; u != 0; u &= u - 1 {
		k := bits.TrailingZeros64(u)
		if r.taken[int(r.rows[k])*r.tw+int(p>>6)]>>(p&63)&1 != 0 {
			m |= u & -u
		}
	}
	return m
}

// begin prepares for the code's generation.
func (r *regs) begin(fc *funcCode) {
	r.startAt = filled(r.startAt, len(fc.ins)+1, -1)
	for i := range r.ivs { // the last of an instruction's first: they come before
		at := &r.startAt[r.ivs[i].from/2]
		r.ivs[i].begins = *at
		*at = int32(i)
	}
	r.rd, r.wr = resized(r.rd, fc.frameSize), resized(r.wr, fc.frameSize)
	for s := range r.rd {
		r.rd[s], r.wr[s] = nowhere, nowhere
	}
	r.changes = r.changes[:0]
	r.dirty = 0
	r.dirtyIn = cleared(r.dirtyIn, len(fc.ins)+1)
	r.pc = 0
}

// entry calls f for the slots that are live at the function's start: the
// place of each, and whether it is a vector. What locals f puts in
// registers are zero there alone.
func (r *regs) entry(fc *funcCode, f func(s uint32, p place, vec bool)) {
	for i := r.startAt[0]; i >= 0; i = r.ivs[i].begins {
		iv := &r.ivs[i]
		if iv.from != 0 {
			continue
		}
		f(iv.s, iv.p, r.ivs[r.root(i)].cl&clVec != 0)
		if iv.p != nowhere && int(iv.s) >= fc.paramSlots {
			r.dirty |= iv.p.bit()
		}
	}
	for s := fc.paramSlots; s < fc.localSlots; s++ {
		if r.open[s] == untracked {
			f(uint32(s), nowhere, s+1 < fc.localSlots)
		}
	}
}

// step begins instruction pc: it finds where the slots are for it, and what
// may be dirty before it.
func (r *regs) step(fc *funcCode, pc int) {
	if pc > 0 {
		r.learn(&fc.ins[pc-1], r.accs[r.accAt[pc-1]:r.accAt[pc]])
	}
	for _, s := range r.changes {
		p := r.wr[s]
		r.rd[s] = p
		if p != nowhere {
			r.now[p&63] = r.then[p&63]
		}
	}
	r.changes = r.changes[:0]
	r.pc = pc
	for i := r.startAt[pc]; i >= 0; i = r.ivs[i].begins {
		iv := &r.ivs[i]
		r.wr[iv.s] = iv.p
		if iv.p != nowhere {
			r.then[iv.p&63] = heldReg{s: iv.s, r: iv.p.reg(), kind: iv.p.kind(), iv: i}
		}
		if iv.from&1 != 0 {
			r.changes = append(r.changes, iv.s)
			continue
		}
		r.rd[iv.s] = iv.p
		if iv.p != nowhere {
			r.now[iv.p&63] = r.then[iv.p&63]
		}
	}
	if r.marks[pc]&(mTarget|mLeader) == 0 {
		return
	}
	b := r.blockAt[pc]
	r.knownAt(fc, int(b), pc)
	if b > 0 && !r.blocks[b-1].falls {
		r.dirty = 0
	}
	if r.marks[pc]&mTarget == 0 {
		return
	}
	d := r.dirty | r.dirtyIn[pc]
	live := r.live(2 * uint32(pc))
	if r.marks[pc]&(mLoop|mCatch) == mLoop {
		// what the code below writes may come back dirty
		for m := live &^ d; m != 0; m &= m - 1 {
			k := bits.TrailingZeros64(m)
			if r.ivs[r.root(r.now[k].iv)].def >= int32(pc) {
				d |= m & -m
			}
		}
	}
	r.dirty = d & live
	r.dirtyIn[pc] = r.dirty
}

// branch records what is dirty at a branch to instruction to.
func (r *regs) branch(to int) {
	r.know(to)
	if to > r.pc {
		r.dirtyIn[to] |= r.dirty
	} else if r.dirty&r.live(2*uint32(to))&^r.dirtyIn[to] != 0 {
		panic(errDirty)
	}
}

// catches says whether caught exceptions go on at instruction pc.
func (r *regs) catches(pc int) bool { return r.marks[pc]&mCatch != 0 }

// catching says whether in may branch to such an instruction.
func (r *regs) catching(fc *funcCode, in *instr) bool {
	switch {
	case len(fc.handlers) == 0:
	case isBranch(in.op):
		return r.catches(int(in.imm))
	case in.op == opBrTable:
		return slices.ContainsFunc(fc.brTables[in.imm], func(t uint32) bool { return r.catches(int(t)) })
	}
	return false
}

// dead says whether nothing reads what instruction pc puts in slot a.
func (r *regs) dead(pc int, a uint32) bool {
	for i := r.startAt[pc]; i >= 0; i = r.ivs[i].begins {
		if iv := &r.ivs[i]; iv.s == a && iv.from == 2*uint32(pc)+1 {
			return iv.to == iv.from
		}
	}
	return false
}

// unsaved is the registers to store before the frame is read, which then
// has all the values of live webs. It is valid until the next list.
func (r *regs) unsaved() []heldReg {
	d := r.dirty
	r.dirty = 0
	if d == 0 {
		return nil
	}
	return r.these(d&r.live(2*uint32(r.pc)), &r.now)
}

// mayDiffer is what unsaved would be, and leaves it at that.
func (r *regs) mayDiffer() []heldReg {
	return r.these(r.dirty&r.live(2*uint32(r.pc)), &r.now)
}

// before is the registers of the webs that are live before the instruction,
// after of those that are after it.
func (r *regs) before() []heldReg { return r.these(r.live(2*uint32(r.pc)), &r.now) }
func (r *regs) after() []heldReg  { return r.these(r.live(2*uint32(r.pc)+1), &r.then) }

func (r *regs) these(m uint64, of *[64]heldReg) []heldReg {
	r.list = r.list[:0]
	for ; m != 0; m &= m - 1 {
		r.list = append(r.list, of[bits.TrailingZeros64(m)])
	}
	return r.list
}

// at is the place of slot s for the instruction's reads, to for its writes.
func (r *regs) at(s uint32) place {
	if int(s) < len(r.rd) {
		return r.rd[s]
	}
	return nowhere
}

func (r *regs) to(s uint32) place {
	if int(s) < len(r.wr) {
		return r.wr[s]
	}
	return nowhere
}

// reg is the general register that has slot s for reads, regTo for writes.
func (r *regs) reg(s uint32) (uint32, bool) {
	p := r.at(s)
	return p.reg(), p.kind() == kGP
}

func (r *regs) regTo(s uint32) (uint32, bool) {
	p := r.to(s)
	return p.reg(), p.kind() == kGP
}

// vreg is the vector register that has slot s for reads, vregTo for writes.
func (r *regs) vreg(s uint32) (uint32, bool) {
	p := r.at(s)
	return p.reg(), p != nowhere && p.kind() != kGP
}

func (r *regs) vregTo(s uint32) (uint32, bool) {
	p := r.to(s)
	return p.reg(), p != nowhere && p.kind() != kGP
}

// inFrame panics if a register has slot s, which the code is to read in the
// frame.
func (r *regs) inFrame(s uint32) {
	if r.at(s) != nowhere {
		panic(errHeld)
	}
}

// wrote records that code wrote the register of slot s.
func (r *regs) wrote(s uint32) { r.dirty |= r.to(s).bit() }
