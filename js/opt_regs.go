//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math/bits"
	"slices"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// # Registers
//
// Each block gets its registers in one pass over its instructions. What is
// used gets one, and where none is free that goes whose value is used again
// last. A value that is needed again has a slot then, behind the frame's
// variables and operands, and is stored there once: where it is computed, or
// if that is in a loop and it is only needed after it, there. Constants are
// just made again. (That is how Go's compiler does it too.)
//
// A block begins with the registers that one of those before it ended with,
// and the others move their values there. A loop begins with those that it
// uses first.
//
// No value survives a call in a register.

// A regID is a register: one of masm.Regs, or from firstF on one of masm.FP.
type regID uint8

const (
	firstF regID = 32
	numIDs       = 64

	noRegID regID = 0xff
	// These are no registers to have values in.
	regBase  regID = 0xf0
	regFrame regID = 0xf1
	regState regID = 0xf2
)

var (
	gpRegs = uint64(1)<<len(masm.Regs) - 1
	fpRegs = uint64(1<<masm.NumF-1) << firstF
)

func (r regID) gp() masm.R {
	switch r {
	case regBase:
		return masm.Base
	case regFrame:
		return masm.Frame
	case regState:
		return masm.State
	}
	return masm.Regs[r]
}

func (r regID) fp() masm.F { return masm.FP(int(r - firstF)) }

// How far away the next use is: beyond farState it is only when the code
// gives up, beyond farCall after a call.
const (
	farState = 1 << 27
	farCall  = 1 << 28
)

// regInfo is what the allocator knows of a value.
type regInfo struct {
	in     uint64  // the registers that have it
	next   []int32 // where the block uses it in a register, the first last
	last   int32   // where it does anyhow
	out    int32   // how far the next use is from the block's end, or -1
	seen   bool    // these are set
	want   regID   // a register that would be good, plus 1
	folded bool    // a condition that only branches have
	mem    bool    // a phi that is in its slot only
	slot   int32   // plus 1
	users  []*block
	spill  regID // it is stored right after it is computed, from there; plus 1
}

type regVal struct {
	v *value
	r regID
}

type blockRegs struct {
	label      masm.Label
	in         map[*value]int32 // what it uses, and how far away
	start, end []regVal
	code       []mop
	spills     []regVal // to store when it begins
	done       bool
}

// A mop is a step of the code of a block.
type mop struct {
	kind mopKind
	v    *value
	out  regID
	args []regID
	exit *optExit
	live []regVal // of oPoll: what it keeps
	move []move
}

type mopKind uint8

const (
	mopRun  mopKind = iota // the instruction v
	mopLoad                // v from its slot, or a constant
	mopMove                // all of move at once
)

// A loc is where a value is.
type loc struct {
	how locKind
	r   regID
	n   int32  // the slot
	v   *value // a constant
}

type locKind uint8

const (
	locNone locKind = iota
	locReg
	locSlot
	locHome // where a function in place has it (see optPlace), for an optExit
	locConst
)

type move struct {
	to, from loc
	rep      rep
}

type allocator struct {
	g     *graph
	job   *optJob
	order []*block
	b     *block
	regs  [numIDs]*value
	pins  uint64
	pos   int32
	calls []int32 // where the block has calls
	seen  []*value
	slots [2]int32 // for addresses and for others
	all   []*value // those with slots
}

func (v *value) bank() uint64 {
	if v.rep == repFloat {
		return fpRegs
	}
	return gpRegs
}

// allocate finds the registers and slots, and the code of the blocks.
func (g *graph) allocate(j *optJob) *allocator {
	a := &allocator{g: g, job: j}
	a.fold()
	a.arrange()
	a.findUses()
	for _, b := range a.order {
		a.block(b)
	}
	for _, b := range a.order {
		a.edges(b)
	}
	for _, v := range a.all {
		a.placeSpill(v)
	}
	return a
}

// fold finds the conditions that only branches use, which compare themselves.
func (a *allocator) fold() {
	for _, b := range a.g.blocks {
		for _, v := range b.ins {
			v.regs.folded = v.op == oLess || v.op == oLessF || v.op == oSame || v.op == oTruthy
		}
	}
	for _, b := range a.g.blocks {
		for _, v := range b.ins {
			if v.op != oBranch {
				v.each(func(x *value) { x.regs.folded = false })
			}
		}
	}
}

// arrange puts the blocks in order: each after one that leads there, those
// of a loop together as far as possible, and cold ones at the end.
func (a *allocator) arrange() {
	left := map[*block]int{}
	for _, b := range a.g.blocks {
		n := 0
		for _, p := range b.preds {
			if !p.cold && (b.loop == nil || b.loop.latch != p || b.loop.head != b) {
				n++
			}
		}
		left[b] = n
	}
	var ready, cold []*block
	placed := map[*block]bool{}
	place := func(b *block) {
		placed[b] = true
		b.regs.done = false
		a.order = append(a.order, b)
		for _, s := range b.succs {
			if placed[s] || s.loop != nil && s.loop.head == s && s.loop.latch == b {
				continue
			}
			if s.cold {
				cold = append(cold, s)
				continue
			}
			if !b.cold {
				if left[s]--; left[s] == 0 {
					ready = append(ready, s)
				}
			} else if left[s] == 0 && !slices.Contains(ready, s) {
				ready = append(ready, s) // (only cold ones lead there)
			}
		}
	}
	place(a.g.blocks[0])
	depth := func(b *block) int {
		if b.loop == nil {
			return 0
		}
		return b.loop.depth
	}
	for len(ready)+len(cold) > 0 {
		if len(ready) == 0 {
			b := cold[0]
			cold = cold[1:]
			if !placed[b] {
				place(b)
			}
			continue
		}
		last := a.order[len(a.order)-1]
		best := len(ready) - 1
		score := func(b *block) int {
			n := 4 * depth(b)
			if slices.Contains(last.succs, b) {
				n += 2
			}
			return n
		}
		for i := len(ready) - 1; i >= 0; i-- {
			if score(ready[i]) > score(ready[best]) {
				best = i
			}
		}
		b := ready[best]
		ready = slices.Delete(ready, best, best+1)
		if !placed[b] {
			place(b)
		}
	}
}

// ---------------------------------------------------------------------------
// uses

// isNop says that v has no code of its own.
func (v *value) isNop() bool {
	switch v.op {
	case oPair, oPhi, oBase, oFrame, oState:
		return true
	case oGuardRange:
		return v.state == nil
	}
	return v.op.isConst() || v.regs.folded
}

func small(n int64) bool { return n == int64(int32(n)) }

// folds says that argument i of v is a constant that its code has in it, or
// of no matter.
func (v *value) folds(i int) bool {
	x := v.args[i].plain()
	switch x.op {
	case oBase, oFrame, oState:
		return true
	case oInt:
		if !small(x.imm) {
			return false
		}
		switch v.op {
		case oAdd, oSub, oAnd, oOr, oXor, oShl, oSar, oShr:
			return i == 1
		case oLess, oMod:
			return i == 1 && v.op == oLess
		case oGuardIndex, oStore, oHome, oAddSlot, oReturn:
			return true
		case oStore8, oStore16, oStore32:
			return i == int(v.cc) || i == 1
		}
		if v.op == oStoreInt && i == int(v.cc) {
			return true
		}
		return (v.op.isLoad() || v.op.isStore()) && i == 1 && small(x.imm<<v.scale+v.imm)
	case oWord:
		return v.op == oStore || v.op == oHome || v.op == oAddSlot || v.op == oReturn || v.op == oSame && i == 1 && small(x.imm)
	case oPtr:
		return x.imm == 0 && (v.op == oSame && i == 1 || (v.op == oStore || v.op == oHome || v.op == oAddSlot || v.op == oStorePtr) && i > 0) || v.op == oHome || v.op == oReturn
	case oFloat, oBool, oConst:
		return v.op == oStore || v.op == oHome || v.op == oAddSlot || v.op == oReturn
	}
	return false
}

// operands calls do for the values that v needs in registers.
func (v *value) operands(do func(i int, x *value)) {
	if v.isNop() {
		return
	}
	if v.op == oBranch && v.args[0].regs.folded {
		v = v.args[0]
	}
	for i := range v.args {
		if x := v.args[i].plain(); !v.folds(i) && !x.op.leaves() {
			do(i, x)
		}
	}
}

// parts of what a state has: the instructions whose results it is.
func (v *value) parts(do func(*value)) {
	if v.rep == repPair {
		v.args[0].plain().parts(do)
		v.args[1].plain().parts(do)
		return
	}
	if v = v.plain(); !v.op.isConst() {
		do(v)
	}
}

// findUses finds what the blocks use of values from before them. How far away
// that is only matters for what to keep in registers, and is good enough
// after some rounds: a call behind one path and none behind the other can have
// it change forever.
func (a *allocator) findUses() {
	const enough = 10
	for again, round := true, 0; again; round++ {
		again = false
		for i := len(a.order) - 1; i >= 0; i-- {
			b := a.order[i]
			in := a.usesOf(b)
			same := len(in) == len(b.regs.in)
			for v, n := range in {
				if was, ok := b.regs.in[v]; !ok || was != n && round < enough {
					same = false
					break
				}
			}
			if !same {
				b.regs.in, again = in, true
			}
		}
	}
}

// after returns what is used after b, and how far from its end.
func (a *allocator) after(b *block) map[*value]int32 {
	d := map[*value]int32{}
	add := func(v *value, n int32) {
		if was, ok := d[v]; !ok || n < was {
			d[v] = n
		}
	}
	for _, s := range b.succs {
		w := int32(1)
		if s.cold && !b.cold {
			w = 300
		}
		if !s.loop.within(b.loop) || b.loop != nil && s.loop == nil {
			w += 2000
		}
		for v, n := range s.regs.in {
			if n < farState {
				n = min(n+w, farState-1)
			}
			add(v, n)
		}
		k := slices.Index(s.preds, b)
		for _, p := range s.ins {
			if p.op != oPhi {
				break
			}
			if x := p.args[k].plain(); x.op != oState {
				add(x, w)
			}
		}
	}
	return d
}

func (a *allocator) usesOf(b *block) map[*value]int32 {
	d := a.after(b)
	n := int32(len(b.ins))
	for v, x := range d {
		if x < farState {
			d[v] = min(x+n, farState-1)
		}
	}
	for i := n - 1; i >= 0; i-- {
		v := b.ins[i]
		delete(d, v)
		if v.op.leaves() {
			for x := range d {
				d[x] = farCall
			}
		}
		if v.isNop() {
			continue
		}
		v.operands(func(_ int, x *value) { d[x] = i })
		if v.state != nil {
			v.state.each(func(x *value) {
				x.parts(func(x *value) {
					if _, ok := d[x]; !ok {
						d[x] = farState
					}
				})
			})
		}
	}
	return d
}

// ---------------------------------------------------------------------------
// a block

func (a *allocator) touch(v *value) *regInfo {
	if r := &v.regs; !r.seen {
		r.seen, r.next, r.last, r.out = true, r.next[:0], -1, -1
		a.seen = append(a.seen, v)
	}
	return &v.regs
}

// scan sets next, last and out of the values that b uses.
func (a *allocator) scan(b *block) {
	for _, v := range a.seen {
		v.regs.seen, v.regs.in = false, 0
	}
	a.seen, a.calls = a.seen[:0], a.calls[:0]
	n := int32(len(b.ins))
	for v, d := range a.after(b) {
		r := a.touch(v)
		r.out, r.last = d, n
	}
	for i := n - 1; i >= 0; i-- {
		v := b.ins[i]
		a.touch(v)
		if v.op.leaves() {
			a.calls = append(a.calls, i)
		}
		v.operands(func(_ int, x *value) {
			r := a.touch(x)
			if k := len(r.next); k == 0 || r.next[k-1] != i {
				r.next = append(r.next, i)
			}
			r.last = max(r.last, i)
		})
		if v.state != nil && !v.isNop() {
			v.state.each(func(x *value) {
				x.parts(func(x *value) { r := a.touch(x); r.last = max(r.last, i) })
			})
		}
	}
}

// distance returns how far away the next use of v in a register is.
func (a *allocator) distance(v *value) int32 {
	r := &v.regs
	for len(r.next) > 0 && r.next[len(r.next)-1] < a.pos {
		r.next = r.next[:len(r.next)-1]
	}
	for len(a.calls) > 0 && a.calls[len(a.calls)-1] < a.pos {
		a.calls = a.calls[:len(a.calls)-1]
	}
	call := int32(farCall)
	if len(a.calls) > 0 {
		call = a.calls[len(a.calls)-1]
	}
	if len(r.next) > 0 {
		if n := r.next[len(r.next)-1]; n <= call {
			return n - a.pos
		}
		return farCall
	}
	if r.out < 0 {
		return farState
	}
	if call < farCall {
		return farCall
	}
	if r.out >= farState {
		return r.out
	}
	return min(r.out+int32(len(a.b.ins))-a.pos, farState-1)
}

func (a *allocator) set(r regID, v *value) {
	a.drop(r)
	a.regs[r] = v
	v.regs.in |= 1 << r
}

func (a *allocator) drop(r regID) {
	if v := a.regs[r]; v != nil {
		v.regs.in &^= 1 << r
		a.regs[r] = nil
	}
}

// take returns a register for v, which is free then.
func (a *allocator) take(v *value) regID {
	free, bank := uint64(0), v.bank()&^a.pins
	for m := bank; m != 0; m &= m - 1 {
		if r := bits.TrailingZeros64(m); a.regs[r] == nil {
			free |= 1 << r
		}
	}
	if w := v.regs.want; w > 0 && free&(1<<(w-1)) != 0 {
		return w - 1
	}
	if free != 0 {
		// (the last one, for the first are those that others want)
		return regID(63 - bits.LeadingZeros64(free))
	}
	best, far := noRegID, int32(-1)
	for m := bank; m != 0; m &= m - 1 {
		r := regID(bits.TrailingZeros64(m))
		x := a.regs[r]
		d := a.distance(x)
		if x.regs.in&^(1<<r) != 0 { // (it is in another one too)
			d = farCall + 2
		} else if x.op.isConst() && d >= farState {
			d = farCall + 1
		}
		if d > far {
			best, far = r, d
		}
	}
	if best == noRegID {
		panic(optFailure("out of registers"))
	}
	a.drop(best)
	return best
}

func (a *allocator) emit(m mop) { a.b.regs.code = append(a.b.regs.code, m) }

// slot returns the slot of v, from which b needs it.
func (a *allocator) slot(v *value, b *block) int32 {
	if v.regs.slot == 0 {
		k := 1
		if v.rep == repPtr {
			k = 0
		}
		a.slots[k]++
		v.regs.slot = a.slots[k]
		a.all = append(a.all, v)
	}
	if u := v.regs.users; len(u) == 0 || u[len(u)-1] != b {
		v.regs.users = append(u, b)
	}
	return v.regs.slot - 1
}

// load returns a register that has v, from now on if none had.
func (a *allocator) load(v *value) regID {
	if m := v.regs.in; m != 0 {
		return regID(bits.TrailingZeros64(m))
	}
	r := a.take(v)
	if !v.op.isConst() {
		a.slot(v, a.b)
	}
	a.emit(mop{kind: mopLoad, v: v, out: r})
	a.set(r, v)
	return r
}

func fixedReg(x *value) regID {
	switch x.op {
	case oBase:
		return regBase
	case oFrame:
		return regFrame
	case oState:
		return regState
	}
	return noRegID
}

// early says that v's code writes to its result before it has read all of
// its operands for the last time.
func (v *value) early() bool {
	switch v.op {
	case oMinF, oMaxF, oMin, oMax, oMod, oLess, oSame, oTruthy, oStringItem, oSameString, oRoundF, oAbs, oBox:
		return true
	case oMul:
		return v.cc != 0
	}
	return false
}

func (a *allocator) block(b *block) {
	a.b = b
	for r := range a.regs {
		a.regs[r] = nil
	}
	a.scan(b)
	a.pos = 0
	a.begin(b)
	for i, v := range b.ins {
		a.pos = int32(i)
		if v.isNop() {
			continue
		}
		a.pins = 0
		m := mop{v: v, out: noRegID}
		of := v
		if v.op == oBranch && v.args[0].regs.folded {
			of = v.args[0]
		}
		if len(of.args) > 0 {
			m.args = make([]regID, len(of.args))
			for i, x := range of.args {
				m.args[i] = fixedReg(x.plain())
			}
		}
		// (first those that are in registers, for them to stay)
		v.operands(func(_ int, x *value) {
			if x.regs.in != 0 {
				a.pins |= 1 << a.load(x)
			}
		})
		v.operands(func(i int, x *value) {
			m.args[i] = a.load(x)
			a.pins |= 1 << m.args[i]
		})
		if v.op.leaves() {
			for r := range a.regs {
				a.drop(regID(r))
			}
		}
		a.pos++
		result := v.rep != repNone && !v.op.returnsArg() && !v.op.leaves()
		if result {
			if !v.early() {
				used := map[*value]bool{}
				if v.state != nil {
					v.state.each(func(x *value) { x.parts(func(x *value) { used[x] = true }) })
				}
				v.operands(func(_ int, x *value) {
					if x.regs.last < a.pos && !used[x] {
						a.pins &^= x.regs.in
						a.free(x)
					}
				})
				if v.regs.want == 0 && len(m.args) > 0 && m.args[0] < numIDs && a.regs[m.args[0]] == nil && v.bank()&(1<<m.args[0]) != 0 {
					v.regs.want = m.args[0] + 1
				}
			}
			m.out = a.take(v)
		}
		if v.state != nil {
			m.exit = a.exitOf(v)
		}
		if v.op == oPoll {
			for r, x := range a.regs {
				if x != nil && x.regs.last >= a.pos {
					m.live = append(m.live, regVal{x, regID(r)})
				} else {
					a.drop(regID(r))
				}
			}
		}
		a.emit(m)
		// what is not used any more
		for r, x := range a.regs {
			if x != nil && x.regs.last < a.pos {
				a.drop(regID(r))
			}
		}
		if result && v.regs.last >= a.pos {
			a.set(m.out, v)
		}
	}
	for r, x := range a.regs {
		if x != nil {
			b.regs.end = append(b.regs.end, regVal{x, regID(r)})
		}
	}
	b.regs.done = true
}

func (a *allocator) free(v *value) {
	for m := v.regs.in; m != 0; m &= m - 1 {
		a.drop(regID(bits.TrailingZeros64(m)))
	}
}

// begin finds what is in which register at the start of b.
func (a *allocator) begin(b *block) {
	b.regs.start = nil
	if len(b.preds) == 0 {
		return
	}
	from := -1
	for i, p := range b.preds {
		if p.regs.done && (from < 0 || b.preds[from].cold && !p.cold) {
			from = i
		}
	}
	if from < 0 {
		panic(optFailure("a block that nothing leads to"))
	}
	loop := b.loop != nil && b.loop.head == b
	was := b.preds[from].regs.end
	if len(b.preds) == 1 && !loop {
		for _, x := range was {
			if _, ok := b.regs.in[x.v]; ok {
				a.set(x.r, x.v)
				b.regs.start = append(b.regs.start, x)
			}
		}
		return
	}
	at := map[*value]regID{}
	for _, x := range was {
		if _, ok := at[x.v]; !ok {
			at[x.v] = x.r
		}
	}
	// What is worth a register, and of phis which one: that of their value if
	// nothing else needs that any more.
	type candidate struct {
		v  *value
		d  int32
		r  regID
		id int32
	}
	var list []candidate
	for v, d := range b.regs.in {
		r, ok := at[v]
		if !ok {
			r = noRegID
		}
		if loop && d < 2000 || !loop && ok && d < farCall {
			list = append(list, candidate{v, d, r, v.id})
		}
	}
	taken := uint64(0)
	for _, p := range b.ins {
		if p.op != oPhi {
			break
		}
		d := a.distance(p)
		if d >= farCall {
			p.regs.mem = true
			a.slot(p, b)
			continue
		}
		c := candidate{p, d, noRegID, p.id}
		x := p.args[from].plain()
		if r, ok := at[x]; ok && taken&(1<<r) == 0 && !x.op.isConst() {
			if _, live := b.regs.in[x]; !live {
				c.r, taken = r, taken|1<<r
			}
		}
		list = append(list, c)
	}
	slices.SortFunc(list, func(x, y candidate) int {
		if x.d != y.d {
			return int(x.d) - int(y.d)
		}
		return int(x.id) - int(y.id)
	})
	for _, bank := range []uint64{gpRegs, fpRegs} {
		room := bits.OnesCount64(bank)
		n := 0
		var keep []candidate
		for _, c := range list {
			if c.v.bank() != bank {
				continue
			}
			if n++; n > room {
				if c.v.op == oPhi && c.v.block == b {
					c.v.regs.mem = true
					a.slot(c.v, b)
				}
				continue
			}
			keep = append(keep, c)
		}
		used := uint64(0)
		for i := range keep {
			if r := keep[i].r; r != noRegID && used&(1<<r) == 0 {
				used |= 1 << r
			} else {
				keep[i].r = noRegID
			}
		}
		for i := range keep {
			c := &keep[i]
			if c.r == noRegID {
				c.r = regID(63 - bits.LeadingZeros64(bank&^used))
				used |= 1 << c.r
			}
			a.set(c.r, c.v)
			b.regs.start = append(b.regs.start, regVal{c.v, c.r})
			if c.v.op == oPhi && c.v.block == b {
				for _, x := range c.v.args {
					if x := x.plain(); x.regs.want == 0 {
						x.regs.want = c.r + 1
					}
				}
			}
		}
	}
}

// edges has what leads to b put the values where b expects them.
func (a *allocator) edges(b *block) {
	if len(b.preds) == 1 && (b.loop == nil || b.loop.head != b) {
		return
	}
	for k, p := range b.preds {
		at := map[*value]regID{}
		for _, x := range p.regs.end {
			at[x.v] = x.r
		}
		has := func(x *value, r regID) bool {
			return slices.Contains(p.regs.end, regVal{x, r})
		}
		from := func(x *value) loc {
			if r, ok := at[x]; ok {
				return loc{how: locReg, r: r}
			}
			if x.op.isConst() {
				return loc{how: locConst, v: x}
			}
			return loc{how: locSlot, n: a.slot(x, p)}
		}
		var ms []move
		add := func(x *value, to loc, rep rep) {
			if f := from(x); f != to {
				ms = append(ms, move{to, f, rep})
			}
		}
		for _, s := range b.regs.start {
			x := s.v
			if x.op == oPhi && x.block == b {
				x = x.args[k].plain()
			}
			if !has(x, s.r) {
				add(x, loc{how: locReg, r: s.r}, s.v.rep)
			}
		}
		for _, v := range b.ins {
			if v.op != oPhi {
				break
			}
			if v.regs.mem {
				add(v.args[k].plain(), loc{how: locSlot, n: v.regs.slot - 1}, v.rep)
			}
		}
		if len(ms) > 0 {
			c := &p.regs.code
			end := len(*c) - 1 // (the jump)
			*c = slices.Insert(*c, end, mop{kind: mopMove, move: ms})
		}
	}
}

// placeSpill finds where to store v to its slot.
func (a *allocator) placeSpill(v *value) {
	if v.regs.mem {
		return
	}
	var need *block
	for _, u := range v.regs.users {
		if need == nil {
			need = u
			continue
		}
		for x := u; need != x; {
			if need.depth >= x.depth {
				need = need.idom
			} else {
				x = x.idom
			}
		}
	}
	depth := func(b *block) int {
		n := 0
		if b.loop != nil {
			n = 2 * b.loop.depth
		}
		if !b.cold {
			n++
		}
		return n
	}
	inAt := func(b *block) (regID, bool) {
		for _, s := range b.regs.start {
			if s.v == v {
				return s.r, true
			}
		}
		return 0, false
	}
	var best *block
	var reg regID
	cost := depth(v.block)
	if v.op == oPhi {
		best = v.block
		reg, _ = inAt(best)
	}
	for b := need; b != nil && b != v.block; b = b.idom {
		// (of the best the one that comes first)
		if r, ok := inAt(b); ok && (depth(b) < cost || best != nil && best != v.block && depth(b) == cost) {
			best, reg, cost = b, r, depth(b)
		}
	}
	if best == nil {
		v.regs.spill = 1 // (from the register that its code has)
		return
	}
	best.regs.spills = append(best.regs.spills, regVal{v, reg})
}

// ---------------------------------------------------------------------------
// where values are when the code gives up

// locOf returns where v is.
func (a *allocator) locOf(v *value) loc {
	v = v.plain()
	switch {
	case v.op.isConst():
		return loc{how: locConst, v: v}
	case v.regs.in != 0:
		return loc{how: locReg, r: regID(bits.TrailingZeros64(v.regs.in))}
	}
	return loc{how: locSlot, n: a.slot(v, a.b)}
}
