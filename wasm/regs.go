//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"cmp"
	"errors"
	"math/bits"
	"slices"
)

// Registers. Compiled code keeps the slots that a function uses most,
// more those in loops, in registers (regSlots): integers in general
// registers, floats in vector registers. An instruction reads such a slot
// from its register and writes its register alone: the frame has the
// value only once the register is stored there (flush). The code
// generators store the registers that may differ from the frame (dirty)
// before what reads the frame: a call, an exit to the host, a throw. After
// a call or an exit, whose callee or host may have written the frame and
// used the registers, they load them again (reload); so too where a caught
// exception goes on, which every other way into stores them before.
//
// At a label, which branches from anywhere reach, any register that some
// instruction writes may differ from the frame (maybe). Each generator
// reads a held slot only through its register: a vector, or a slot it
// cannot read through a register, it reads in the frame through fslot or
// vlane, which make sure that no register holds it.
//
// A slot of the operand stack may hold an integer at one time and a float
// at another, which keeps it from a register of its own. A float that an
// instruction writes to such a slot stays in a register of the temps'
// cache until something but a float read needs it in the frame, or a
// label, a branch, a call or an exit comes: then it is stored (storeCache,
// spill).
//
// A slot that holds an f32 keeps its upper half zero in the frame, as the
// interpreter does: the generators store the f32 and a zero.

// A heldReg is a slot in a register of a kind.
type heldReg struct {
	s, r uint32
	kind uint8
}

// The kinds of held slots: an integer in a general register, an f32 or an
// f64 in a vector register.
const (
	kGP = iota
	kF32
	kF64
)

const noReg = 0xff

type regs struct {
	held    []heldReg
	idxOf   []uint8 // each slot's index in held, or noReg
	dirty   uint32  // the held slots whose register may differ from the frame
	maybe   uint32  // the held slots that instructions write
	ever    uint32  // the held slots that the code wrote to registers alone
	through bool    // write the frame as well: it is read before the next flush
	targets []bool  // the instructions that branches go to
	catches []bool  // the instructions that caught exceptions go on at

	caching bool       // the temps' cache is in use
	cregs   []uint32   // its registers
	cache   []cacheEnt // what each has
	tick    uint32
	temps   [2]int          // the slots of the operand stack: [from, to)
	store   func(h heldReg) // writes a register to the frame
}

// A cacheEnt is a temp's float in a register of the cache.
type cacheEnt struct {
	s    uint32
	kind uint8 // kF32, kF64
	used bool
	age  uint32
}

var errHeld = errors.New("wasm: compile: a slot in a register read in the frame")

// assign chooses the slots of fc to keep in the registers of gp
// (integers) and fp (floats).
func (r *regs) assign(fc *funcCode, gp, fp []uint32) {
	r.held = r.held[:0]
	r.idxOf = slices.Grow(r.idxOf[:0], fc.frameSize)[:fc.frameSize]
	for i := range r.idxOf {
		r.idxOf[i] = noReg
	}
	ints, floats := regSlots(fc, len(gp), len(fp))
	for i, s := range ints {
		r.idxOf[s] = uint8(len(r.held))
		r.held = append(r.held, heldReg{s, gp[i], kGP})
	}
	for i, s := range floats {
		k := uint8(kF64)
		if fc.classes[s] == clF32 {
			k = kF32
		}
		r.idxOf[s] = uint8(len(r.held))
		r.held = append(r.held, heldReg{s, fp[i], k})
	}
	r.dirty, r.maybe, r.ever, r.through = 0, 0, 0, false
	r.cache = r.cache[:0]
	for range r.cregs {
		r.cache = append(r.cache, cacheEnt{})
	}
	r.temps = [2]int{fc.localSlots, fc.hiddenBase}
	r.targets = slices.Grow(r.targets[:0], len(fc.ins)+1)[:len(fc.ins)+1]
	r.catches = slices.Grow(r.catches[:0], len(fc.ins)+1)[:len(fc.ins)+1]
	clear(r.targets)
	clear(r.catches)
	for _, in := range fc.ins {
		if i, ok := r.idx(in.a); ok && writesA(in.op) {
			r.maybe |= 1 << i
		}
		switch op := in.op; {
		case isBranch(op):
			r.targets[in.imm] = true
		case op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				r.targets[t] = true
			}
		}
	}
	for _, h := range fc.handlers {
		for _, c := range h.catches {
			r.targets[c.target] = true
			r.catches[c.target] = true
		}
	}
}

func (r *regs) idx(s uint32) (int, bool) {
	if int(s) < len(r.idxOf) && r.idxOf[s] != noReg {
		return int(r.idxOf[s]), true
	}
	return 0, false
}

// reg is the general register that holds slot s.
func (r *regs) reg(s uint32) (uint32, bool) {
	if i, ok := r.idx(s); ok && r.held[i].kind == kGP {
		return r.held[i].r, true
	}
	return 0, false
}

// freg is the vector register that holds slot s, an f64 (double) or an
// f32.
func (r *regs) freg(s uint32) (v uint32, double, ok bool) {
	if i, ok := r.idx(s); ok && r.held[i].kind != kGP {
		return r.held[i].r, r.held[i].kind == kF64, true
	}
	return 0, false, false
}

// wrote records that code wrote the register of held slot s; true if it
// must write the frame too.
func (r *regs) wrote(s uint32) bool {
	i, _ := r.idx(s)
	if r.through {
		r.dirty &^= 1 << i
		return true
	}
	r.dirty |= 1 << i
	r.ever |= 1 << i
	return false
}

// cached is the cache register that has slot s, and its kind.
func (r *regs) cached(s uint32) (uint32, uint8, bool) {
	if !r.caching {
		return 0, 0, false
	}
	for i, e := range r.cache {
		if e.used && e.s == s {
			return r.cregs[i], e.kind, true
		}
	}
	return 0, 0, false
}

// spill stores cache entry i to the frame and frees it.
func (r *regs) spill(i int) {
	e := &r.cache[i]
	r.store(heldReg{s: e.s, r: r.cregs[i], kind: e.kind})
	e.used = false
}

// storeCache stores the cache to the frame.
func (r *regs) storeCache() {
	for i := range r.cache {
		if r.cache[i].used {
			r.spill(i)
		}
	}
}

// uncache makes the frame have slot s again, for a read, or forgets it,
// for a write.
func (r *regs) uncache(s uint32, read bool) {
	for i := range r.cache {
		if r.cache[i].used && r.cache[i].s == s {
			if read {
				r.spill(i)
			} else {
				r.cache[i].used = false
			}
		}
	}
}

// cacheBelow stores the cache's slots below limit and forgets the others,
// before a call: they are dead.
func (r *regs) cacheBelow(limit uint32) {
	for i, e := range r.cache {
		if e.used && e.s < limit {
			r.spill(i)
		}
		r.cache[i].used = false
	}
}

// cacheIn stores the cache's slots of the n from s on.
func (r *regs) cacheIn(s uint32, n int) {
	for i, e := range r.cache {
		if e.used && e.s >= s && e.s < s+uint32(n) {
			r.spill(i)
		}
	}
}

// cacheFor is the cache register for a float of kind written to slot s,
// to which the generator moves it; false if s is not a temp, or the
// function does not cache.
func (r *regs) cacheFor(s uint32, kind uint8) (uint32, bool) {
	if !r.caching || int(s) < r.temps[0] || int(s) >= r.temps[1] {
		return 0, false
	}
	i := -1
	for j, e := range r.cache {
		switch {
		case e.used && e.s == s:
			i = j
		case i < 0 && !e.used:
			i = j
		}
	}
	if i < 0 { // the oldest goes to the frame
		i = 0
		for j, e := range r.cache {
			if e.age < r.cache[i].age {
				i = j
			}
		}
		r.spill(i)
	}
	r.tick++
	r.cache[i] = cacheEnt{s: s, kind: kind, used: true, age: r.tick}
	return r.cregs[i], true
}

// noReg panics if a register holds slot s.
func (r *regs) noReg(s uint32) {
	if _, ok := r.idx(s); ok {
		panic(errHeld)
	}
}

// atLabel sets what may be dirty at instruction pc, which branches reach.
func (r *regs) atLabel(pc int) {
	if r.targets[pc] {
		r.dirty = r.maybe
	}
}

// snapshot is the state of the registers, for code out of the way that
// leaves for the host in the middle of an instruction and goes on after
// it (restore).
func (r *regs) snapshot() regState { return regState{r.dirty, slices.Clone(r.cache)} }

type regState struct {
	dirty uint32
	cache []cacheEnt
}

func (r *regs) restore(s regState) {
	r.dirty = s.dirty
	copy(r.cache, s.cache)
}

// check makes sure that the code wrote no register that a label did not
// count on.
func (r *regs) check() {
	if r.ever&^r.maybe != 0 {
		panic(errors.New("wasm: compile: a register written that labels do not know of"))
	}
}

// each calls f for the held slots in mask.
func (r *regs) each(mask uint32, f func(h heldReg)) {
	for mask != 0 {
		i := bits.TrailingZeros32(mask)
		mask &^= 1 << i
		f(r.held[i])
	}
}

// writesA says whether compiled code may write the result of op, at its
// slot a, to a register (the host's results it loads again).
func writesA(op uint16) bool {
	switch {
	case op < opLast:
		switch op {
		case opConst, opConst128, opCopy, opCopy2, opSelect, opSelect2, opGlobalGet, opGlobalGet2,
			opRefIsNull, opWrap:
			return true
		}
		return false
	case op >= opBrCmp && op < opBrCmp64I+10:
		return false
	case op >= opNum+0x36 && op <= opNum+0x3e: // stores
		return false
	case op == opSIMD+0x0b, op >= opSIMD+0x58 && op <= opSIMD+0x5b: // vector stores
		return false
	case op >= opStructNew:
		switch op {
		case opStructSet, opArraySet, opArrayFill, opArrayCopy, opArrayInitData, opArrayInitElem,
			opRefCast, opNullCheck, opBrOnCast, opBrOnCastFail:
			return false
		}
		return true
	case op >= opAtomic:
		return false
	}
	return true
}

// regSlots chooses up to ni slots of fc that hold integers and nf that
// hold floats of one type to keep in registers, by how often instructions
// use them, eight times as much in each loop.
func regSlots(fc *funcCode, ni, nf int) (ints, floats []uint32) {
	if len(fc.ins) == 0 {
		return nil, nil
	}
	limit := min(len(fc.classes), fc.hiddenBase)
	// the loop depth of each instruction: a backward branch closes a loop
	depth := make([]int32, len(fc.ins)+1)
	loop := func(from, to int) {
		if to <= from {
			depth[to]++
			depth[from+1]--
		}
	}
	for pc, in := range fc.ins {
		switch op := in.op; {
		case isBranch(op):
			loop(pc, int(in.imm))
		case op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				loop(pc, int(t))
			}
		}
	}
	weight := make([]uint64, limit)
	d := int32(0)
	for pc, in := range fc.ins {
		d += depth[pc]
		w := uint64(1) << (3 * min(d, 6))
		use := func(s uint32) {
			if int(s) < limit {
				weight[s] += w
			}
		}
		switch op := in.op; {
		case op == opStructNew, op == opArrayNewFixed:
			for _, a := range fc.args[in.b : in.b+in.c] {
				if !a.isConst {
					use(a.slot)
				}
			}
			use(in.a)
		case op >= opBrCmpI && op < opBrCmpI+10, op >= opBrCmp64I && op < opBrCmp64I+10, op == opBrOnCast, op == opBrOnCastFail:
			use(in.b)
		default:
			use(in.a)
			use(in.b)
			use(in.c)
		}
	}
	for s, cl := range fc.classes[:limit] {
		if weight[s] <= 1 {
			continue
		}
		switch cl {
		case clInt:
			ints = append(ints, uint32(s))
		case clF32, clF64:
			floats = append(floats, uint32(s))
		}
	}
	byWeight := func(x, y uint32) int { return cmp.Compare(weight[y], weight[x]) }
	slices.SortStableFunc(ints, byWeight)
	slices.SortStableFunc(floats, byWeight)
	return ints[:min(ni, len(ints))], floats[:min(nf, len(floats))]
}
