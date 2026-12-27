//go:build (amd64 || arm64) && (linux || darwin || windows)

package regexp

import (
	"encoding/binary"
	"slices"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// The compiler from the matcher's program (vm.go) to machine code. There is
// one for ASCII inputs and one for others, whose code units have two bytes
// (but not in unicode mode, where two of them can be one character). The code
// does what Machine.run does, with these differences:
//
//   - Positions are addresses. Captures and registers are in one array, the
//     slots; 0 is no position.
//   - An entry of the backtrack stack is the address of the code to go on
//     with and the position (or what a slot had) that it needs, so that
//     failing is a jump to what the last entry says. Most of these places
//     are not in the program: they restore a slot, or give back a character
//     of a repeat, before they go on.
//   - Characters that follow each other are tested before anything else
//     happens. If they are the first of an alternative or of an iteration
//     and fail, the code goes on with the next one without having pushed an
//     entry for it. Nor is there one if the next one is known to fail then.
//   - A greedy repeat gives back characters until what follows it may match.
//   - Slots that every match sets again are set without an entry to restore
//     them. Loops whose iterations cannot be empty count only if they must.
//
// It looks for the start of a match, too.

// native is the machine code of a program.
type native struct {
	at uintptr
	// where to begin, from there on: with the next start of a match, or with
	// a match that starts here, and where that has failed
	search, attempt, fail int32
	slots                 int
	shift                 uint8         // of the size of a code unit
	tables                []*[256]uint8 // that the code refers to
}

// nativeState is what the code and Go tell each other.
type nativeState struct {
	entry      uintptr // where to go on
	cur        uintptr // the position
	sp         uintptr // the top of the backtrack stack
	aux        uintptr // rAux
	base, end  uintptr // the input
	slots      uintptr
	bottom     uintptr // of the stack
	limit      uintptr // where the stack is almost full
	start      uintptr // of the match
	link       uintptr // the return address (ARM64)
	sticky     int32
	reason     int32
	slotBuf    []uintptr
	stack      []uint64
	emptyInput byte
}

// Why the code has left.
const (
	leftMatch  = iota // cur is the end of the match
	leftNone          // there is no match
	leftFuel          // it has failed very often: perhaps something wants to interrupt it
	leftGrow          // the stack is full
	leftSearch        // the next start is to be found by Go
)

const (
	nativeFuel  = 1 << 14 // how often the code fails before it asks
	nativeNear  = 64      // up to how many characters it searches for a literal itself
	nativeSlack = 64      // how many entries fit once the stack is almost full
	btSize      = 16
)

var (
	rCur  = masm.P(0) // position
	rEnd  = masm.P(1) // end of the input
	rFuel = masm.P(2)
	rAux  = masm.P(3)
)

const (
	rState = masm.State
	rSP    = masm.Frame  // the next free entry of the backtrack stack
	rSlots = masm.Caches //
	rBase  = masm.Base   // start of the input
	rT0    = masm.T0
	rT1    = masm.T1
	rT2    = masm.T2
	rT3    = masm.T3
)

const (
	offEntry  = int32(unsafe.Offsetof(nativeState{}.entry))
	offCur    = int32(unsafe.Offsetof(nativeState{}.cur))
	offSP     = int32(unsafe.Offsetof(nativeState{}.sp))
	offAux    = int32(unsafe.Offsetof(nativeState{}.aux))
	offBase   = int32(unsafe.Offsetof(nativeState{}.base))
	offEnd    = int32(unsafe.Offsetof(nativeState{}.end))
	offSlots  = int32(unsafe.Offsetof(nativeState{}.slots))
	offBottom = int32(unsafe.Offsetof(nativeState{}.bottom))
	offLimit  = int32(unsafe.Offsetof(nativeState{}.limit))
	offStart  = int32(unsafe.Offsetof(nativeState{}.start))
	offLink   = int32(unsafe.Offsetof(nativeState{}.link))
	offSticky = int32(unsafe.Offsetof(nativeState{}.sticky))
	offReason = int32(unsafe.Offsetof(nativeState{}.reason))
)

// units is a set of the code units that inputs of the code can have: a bitmap
// of those below 256, and ranges of others.
type units struct {
	lo   [4]uint64
	high []rng
}

func (u units) has(c rune) bool { return u.lo[c>>6]&(1<<(c&63)) != 0 }

func (u units) or(v units) units {
	for i := range u.lo {
		u.lo[i] |= v.lo[i]
	}
	u.high = slices.Concat(u.high, v.high)
	return u
}

func (u units) disjoint(v units) bool {
	for i := range u.lo {
		if u.lo[i]&v.lo[i] != 0 {
			return false
		}
	}
	return disjoint(u.high, v.high)
}

// ranges returns the ranges that u has, and those it does not have.
func (c *nativeCompiler) ranges(u units) (has, not []rng) {
	add := func(to *[]rng, lo, hi rune) {
		if n := len(*to); n > 0 && (*to)[n-1].hi == lo-1 {
			(*to)[n-1].hi = hi
		} else {
			*to = append(*to, rng{lo, hi})
		}
	}
	for i := range min(c.maxUnit+1, 256) {
		if u.has(i) {
			add(&has, i, i)
		} else {
			add(&not, i, i)
		}
	}
	if c.maxUnit < 256 {
		return has, not
	}
	next := rune(256)
	for _, r := range u.high { // (in order)
		if r.lo > next {
			add(&not, next, r.lo-1)
		}
		add(&has, r.lo, r.hi)
		next = r.hi + 1
	}
	if next <= c.maxUnit {
		add(&not, next, c.maxUnit)
	}
	return has, not
}

// all returns the set of all units.
func (c *nativeCompiler) all() units { return c.but() }

// but returns the set of all units but those.
func (c *nativeCompiler) but(cs ...rng) units {
	u := units{}
	next := rune(0)
	for _, r := range append(cs, rng{c.maxUnit + 1, c.maxUnit + 1}) {
		if r.lo > c.maxUnit {
			r.lo = c.maxUnit + 1
		}
		c.add(&u, rng{next, r.lo - 1})
		next = r.hi + 1
	}
	return u
}

// add adds r, which is above all that u has.
func (c *nativeCompiler) add(u *units, r rng) {
	r.hi = min(r.hi, c.maxUnit)
	if r.hi < r.lo {
		return
	}
	for i := r.lo; i <= min(r.hi, 255); i++ {
		u.lo[i>>6] |= 1 << (i & 63)
	}
	if r.hi >= 256 {
		u.high = append(u.high, rng{max(r.lo, 256), r.hi})
	}
}

func (c *nativeCompiler) only(rs ...rng) (u units) {
	for _, r := range rs {
		if r.lo <= c.maxUnit {
			c.add(&u, r)
		}
	}
	return u
}

// lineEnds are the line terminators.
var lineEnds = []rng{{'\n', '\n'}, {'\r', '\r'}, {0x2028, 0x2029}}

type nativeCompiler struct {
	a       masm.Asm
	size    int32 // of a code unit
	maxUnit rune  // the greatest
	re      *Regexp
	prog    []inst
	label   []masm.Label // of each instruction
	target  []bool       // whether anything goes there but the one before
	// always says that every match goes through the instruction
	always []bool
	fail   masm.Label // where to go to fail
	grow   masm.Label
	later  []func() // code that is not on the way
	undo   map[int]masm.Label
	looks  []look
	nslots int
	tables map[[4]uint64]*[256]uint8
	c      *native
}

// look is a lookaround whose body is being compiled.
type look struct {
	in     *inst
	slot   int // the height of the stack and the position where it began
	begin  int
	failed masm.Label
}

// compileNative returns the code of re's program for inputs of one kind, nil
// if it has something that is not worth to be compiled.
func compileNative(re *Regexp, wide bool) *native {
	c := &nativeCompiler{re: re, prog: re.prog, c: &native{}, undo: map[int]masm.Label{}, tables: map[[4]uint64]*[256]uint8{}, size: 1, maxUnit: 127}
	if wide {
		if re.unicode {
			return nil
		}
		c.size, c.maxUnit, c.c.shift = 2, 0xffff, 1
	}
	if !c.prepare() {
		return nil
	}
	a := &c.a
	a.Enter(offLink)
	a.Ld64(rCur, rState, offCur)
	a.Ld64(rSP, rState, offSP)
	a.Ld64(rAux, rState, offAux)
	a.Ld64(rBase, rState, offBase)
	a.Ld64(rEnd, rState, offEnd)
	a.Ld64(rSlots, rState, offSlots)
	a.MovImm(rFuel, nativeFuel)
	a.JmpMem(rState, offEntry)

	none, search, attempt, failed := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Bind(failed)
	a.BrMem32Imm(masm.NE, rState, offSticky, 0, none)
	if re.anchored {
		a.Jmp(none)
	} else {
		a.Ld64(rCur, rState, offStart)
		c.advance(1)
		a.AddImm(rSP, rSP, btSize)
	}
	a.Bind(search)
	c.search(attempt, none)
	a.Bind(attempt)
	a.St64(rState, offStart, rCur)
	for pc := 0; pc < len(c.prog); {
		a.Bind(c.label[pc])
		if pc = c.inst(pc); pc < 0 {
			return nil
		}
	}

	a.Bind(none)
	c.leave(leftNone)
	a.Bind(c.fail)
	fuel := a.NewLabel()
	a.Add32Imm(rFuel, rFuel, -1)
	a.Br32Imm(masm.LT, rFuel, 0, fuel)
	a.AddImm(rSP, rSP, -btSize)
	a.JmpMem(rSP, 0)
	a.Bind(fuel)
	a.LeaLabel(rT0, c.fail)
	a.St64(rState, offEntry, rT0)
	a.St64(rState, offSP, rSP)
	c.leave(leftFuel)
	a.Bind(c.grow)
	a.St64(rState, offEntry, rT0)
	a.St64(rState, offCur, rCur)
	a.St64(rState, offSP, rSP)
	a.St64(rState, offAux, rAux)
	c.leave(leftGrow)
	for len(c.later) > 0 {
		later := c.later
		c.later = nil
		for _, f := range later {
			f()
		}
	}
	// What restores slots is behind all other code (see compact).
	a.Bind(c.undoing())
	for i := range c.nslots {
		if l, ok := c.undo[i]; ok {
			a.Bind(l)
			a.Ld64(rT0, rSP, 8)
			a.St64(rSlots, int32(i*8), rT0)
			a.AddImm(rSP, rSP, -btSize)
			a.JmpMem(rSP, 0)
		}
	}

	code, err := a.Finish()
	if err != nil {
		return nil
	}
	at, mem := codemem.Alloc(code)
	if at == 0 {
		return nil
	}
	n := c.c
	n.at, n.slots = at, c.nslots
	n.search, n.attempt, n.fail = int32(a.Offset(search)), int32(a.Offset(attempt)), int32(a.Offset(failed))
	for _, t := range c.tables {
		n.tables = append(n.tables, t)
	}
	codemem.FreeWith(n, mem)
	return n
}

// undoing is the label of the code that restores slots.
func (c *nativeCompiler) undoing() masm.Label {
	l, ok := c.undo[-1]
	if !ok {
		l = c.a.NewLabel()
		c.undo[-1] = l
	}
	return l
}

func (c *nativeCompiler) leave(reason int32) {
	c.a.St32Imm(rState, offReason, reason)
	c.a.Leave(offLink)
}

// prepare finds out what compiling needs to know of the program. It reports
// whether that can compile it.
func (c *nativeCompiler) prepare() bool {
	n := len(c.prog)
	c.fail, c.grow = c.a.NewLabel(), c.a.NewLabel()
	c.label = make([]masm.Label, n)
	for i := range c.label {
		c.label[i] = c.a.NewLabel()
	}
	c.target, c.always = make([]bool, n), make([]bool, n)
	for i := range c.always {
		c.always[i] = true
	}
	not := func(from, to int) {
		for i := from; i < to; i++ {
			c.always[i] = false
		}
	}
	c.nslots = 2*(c.re.ngroups+1) + c.re.nregs
	for pc := range c.prog {
		in := &c.prog[pc]
		switch in.op {
		case opJmp:
			c.target[in.a] = true
			not(pc, int(in.a))
		case opSplit:
			c.target[in.b] = true
			not(pc, int(in.b))
		case opLook:
			c.target[in.a] = true
			not(pc, int(in.a))
			c.nslots += 2
		case opRepCheck:
			c.target[in.b] = true
			not(pc, int(in.b))
		case opRepEnd:
			c.target[in.b] = true
		case opRepBody:
			if in.d-in.c > nativeSlack/4 {
				return false
			}
		case opSimpleRep:
			if in.fl&fBack != 0 || in.c > 1<<24 || in.d > 1<<24 {
				return false
			}
		case opClass:
			if c.size > 1 && (!c.re.classes[in.a].highKnown || len(c.re.classes[in.a].high) > 24) {
				return false
			}
		case opBackref:
			if in.fl&fBack != 0 || in.fl&fICase != 0 && c.size > 1 {
				return false
			}
			// (a group that is after a reference to it must be unset before)
			for i := pc; i < n; i++ {
				if g := &c.prog[i]; g.op == opGroup && slices.Contains(c.re.brefs[in.a], int(g.a)) {
					c.always[i] = false
				}
			}
		}
	}
	return n < 1<<12
}

// search goes on at rCur or behind with the next index where a match may
// start, but never at 0.
func (c *nativeCompiler) search(attempt, none masm.Label) {
	a, re := &c.a, c.re
	switch {
	case len(re.prefix.u) > 0:
		p := &re.prefix
		if c.size == 1 && !p.ascii {
			a.Jmp(none)
			return
		}
		// (Go finds it faster than this if it is not near)
		near, loop, next := a.NewLabel(), a.NewLabel(), a.NewLabel()
		if c.size == 1 {
			a.Sub(rT0, rEnd, rCur)
			a.Br64Imm(masm.LE, rT0, nativeNear, near)
			a.St64(rState, offCur, rCur)
			c.leave(leftSearch)
		} else {
			a.Jmp(near)
		}
		a.Bind(next)
		c.advance(1)
		a.Jmp(loop)
		a.Bind(near)
		a.AddImm(rT2, rEnd, -int32(len(p.u))*c.size)
		a.Bind(loop)
		a.Br64(masm.HI, rCur, rT2, none)
		c.testSet(c.only(rng{rune(p.u[0]), rune(p.u[0])}), 0, next)
	case !re.useFirst:
		a.Br64(masm.HI, rCur, rEnd, none)
	case re.anchored:
		a.Jmp(none)
	case re.ahead != nil:
		// (see lookahead.find)
		l := re.ahead
		set := (*[256]uint8)(&l.set)
		a.MovImm(rT3, uint64(uintptr(unsafe.Pointer(set))))
		a.MovImm(rT1, 0)
		loop, high, known := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(loop)
		a.Br64(masm.HS, rCur, rEnd, none)
		c.load(rT0, 0)
		c.advance(1)
		if c.size > 1 {
			a.Br32Imm(masm.HS, rT0, 256, high)
			c.later = append(c.later, func() {
				a.Bind(high)
				a.MovImm(rT0, uint64(l.high))
				a.Jmp(known)
			})
		}
		a.AddShl(rT0, rT3, rT0, 0)
		a.Ld8(rT0, rT0, 0)
		a.Bind(known)
		a.Add32(rT1, rT1, rT1)
		a.Add32Imm(rT1, rT1, 1)
		a.And32(rT1, rT1, rT0)
		a.BrBits(masm.EQ, rT1, 1<<(l.n-1), loop)
		c.advance(-int32(l.n))
	default:
		loop, next := a.NewLabel(), a.NewLabel()
		a.Jmp(loop)
		a.Bind(next)
		c.advance(1)
		a.Bind(loop)
		a.Br64(masm.HS, rCur, rEnd, none)
		first := units{lo: re.first.set}
		if re.first.high {
			first.high = []rng{{256, 0xffff}}
		}
		c.testSet(c.mask(first), 0, next)
	}
}

// mask returns u without what the inputs cannot have.
func (c *nativeCompiler) mask(u units) units {
	if c.size == 1 {
		return units{lo: [4]uint64{u.lo[0], u.lo[1]}}
	}
	return u
}

// load loads the code unit that is off from here.
func (c *nativeCompiler) load(d masm.R, off int32) {
	if c.size == 1 {
		c.a.Ld8(d, rCur, off)
	} else {
		c.a.Ld16(d, rCur, off*2)
	}
}

// advance moves the position by n.
func (c *nativeCompiler) advance(n int32) { c.a.AddImm(rCur, rCur, n*c.size) }

// slot is where a register is.
func (c *nativeCompiler) slot(reg int32) int32 { return (2*int32(c.re.ngroups+1) + reg) * 8 }

// room makes sure that there is room on the stack for what an instruction
// pushes. (Nothing but rCur and rAux is kept.)
func (c *nativeCompiler) room() {
	a := &c.a
	again, full := a.NewLabel(), a.NewLabel()
	a.Bind(again)
	a.Br64Mem(masm.HS, rSP, rState, offLimit, full)
	c.later = append(c.later, func() {
		a.Bind(full)
		a.LeaLabel(rT0, again)
		a.Jmp(c.grow)
	})
}

// push has the code go on at l, with v, when what follows fails. It changes
// rT0.
func (c *nativeCompiler) push(l masm.Label, v masm.R) {
	a := &c.a
	a.LeaLabel(rT0, l)
	a.St64(rSP, 0, rT0)
	a.St64(rSP, 8, v)
	a.AddImm(rSP, rSP, btSize)
}

// choice pushes that the code goes on at the instruction pc at this position.
func (c *nativeCompiler) choice(pc int32) {
	a := &c.a
	l := a.NewLabel()
	c.room()
	c.push(l, rCur)
	c.later = append(c.later, func() {
		a.Bind(l)
		a.Ld64(rCur, rSP, 8)
		a.Jmp(c.label[pc])
	})
}

// set sets the slot at off to v, not rT0 or rT1, and pushes what it had if
// that may be needed.
func (c *nativeCompiler) set(off int32, v masm.R, undo bool) {
	a := &c.a
	if undo {
		i := int(off / 8)
		if _, ok := c.undo[i]; !ok {
			c.undo[i] = a.NewLabel()
		}
		a.Ld64(rT1, rSlots, off)
		c.push(c.undo[i], rT1)
	}
	a.St64(rSlots, off, v)
}

// unitsOf returns the code units for which the test in succeeds.
func (c *nativeCompiler) unitsOf(in *inst) units {
	switch in.op {
	case opChar:
		return c.only(rng{in.c, in.c})
	case opClass:
		cl := c.re.classes[in.a]
		u := c.mask(units{lo: cl.lo})
		for _, r := range cl.high {
			if r.lo <= c.maxUnit {
				c.add(&u, r)
			}
		}
		return u
	case opAny:
		if in.fl&fDotAll != 0 {
			return c.all()
		}
		return c.but(lineEnds...)
	case opString:
		first := rune(c.re.lits[in.a].u[0])
		return c.only(rng{first, first})
	}
	return units{}
}

// testSet goes to fail if the code unit off from here is not in the set. It
// uses rT0 and rT1.
func (c *nativeCompiler) testSet(u units, off int32, fail masm.Label) {
	a := &c.a
	has, not := c.ranges(u)
	switch {
	case len(not) == 0:
		return
	case len(has) == 0:
		a.Jmp(fail)
		return
	case c.size == 1 && len(has) == 1 && has[0].lo == has[0].hi:
		a.BrMem8Imm(masm.NE, rCur, off, has[0].lo, fail)
		return
	case c.size == 1 && len(not) == 1 && not[0].lo == not[0].hi:
		a.BrMem8Imm(masm.EQ, rCur, off, not[0].lo, fail)
		return
	}
	c.load(rT0, off)
	if len(has) == 1 {
		c.within1(has[0], masm.HI, fail)
		return
	}
	if len(not) <= 3 {
		for _, r := range not {
			c.within1(r, masm.LS, fail)
		}
		return
	}
	ok := a.NewLabel()
	if c.size > 1 {
		high := a.NewLabel()
		if len(u.high) == 0 {
			high = fail
		} else {
			c.later = append(c.later, func() {
				a.Bind(high)
				if u.high[0] != (rng{256, c.maxUnit}) {
					for _, r := range u.high {
						c.within1(r, masm.LS, ok)
					}
					a.Jmp(fail)
				} else {
					a.Jmp(ok)
				}
			})
		}
		a.Br32Imm(masm.HS, rT0, 256, high)
	}
	a.MovImm(rT1, uint64(uintptr(unsafe.Pointer(c.table(u.lo)))))
	a.AddShl(rT1, rT1, rT0, 0)
	a.BrMem8Imm(masm.EQ, rT1, 0, 0, fail)
	a.Bind(ok)
}

// within1 branches to l if the unit in rT0 is (LS) or is not (HI) in r.
func (c *nativeCompiler) within1(r rng, cc masm.Cond, l masm.Label) {
	a := &c.a
	switch {
	case r.lo == r.hi && cc == masm.LS:
		a.Br32Imm(masm.EQ, rT0, r.lo, l)
	case r.lo == r.hi:
		a.Br32Imm(masm.NE, rT0, r.lo, l)
	case r.lo == 0:
		a.Br32Imm(cc, rT0, r.hi, l)
	default:
		a.Add32Imm(rT1, rT0, -r.lo)
		a.Br32Imm(cc, rT1, r.hi-r.lo, l)
	}
}

// table returns a table that has a 1 for the units of the bitmap.
func (c *nativeCompiler) table(lo [4]uint64) *[256]uint8 {
	t := c.tables[lo]
	if t == nil {
		t = new([256]uint8)
		for i := range rune(256) {
			if (units{lo: lo}).has(i) {
				t[i] = 1
			}
		}
		c.tables[lo] = t
	}
	return t
}

// isTest says whether in tests characters from here on.
func isTest(in *inst) bool {
	switch in.op {
	case opChar, opCharCP, opClass, opAny, opString:
		return in.fl&fBack == 0
	}
	return false
}

// run returns where the tests that start at pc end, and how many characters
// they are about.
func (c *nativeCompiler) run(pc int) (end int, n int32) {
	for end = pc; isTest(&c.prog[end]) && (end == pc || !c.target[end]) && n < 1<<16; end++ {
		n += c.width(&c.prog[end])
	}
	return end, n
}

func (c *nativeCompiler) width(in *inst) int32 {
	if in.op == opString {
		return int32(len(c.re.lits[in.a].u))
	}
	return 1
}

// room for n more characters
func (c *nativeCompiler) within(n int32, fail masm.Label) {
	if n == 1 {
		c.a.Br64(masm.HS, rCur, rEnd, fail)
		return
	}
	c.a.AddImm(rT0, rCur, n*c.size)
	c.a.Br64(masm.HI, rT0, rEnd, fail)
}

// tests goes to fail unless the tests from pc to end succeed for the n
// characters here. The position stays.
func (c *nativeCompiler) tests(pc, end int, n int32, fail masm.Label) {
	if pc == end {
		return
	}
	c.within(n, fail)
	off := int32(0)
	for ; pc < end; pc++ {
		off += c.test(&c.prog[pc], off, fail)
	}
}

func (c *nativeCompiler) test(in *inst, off int32, fail masm.Label) int32 {
	if in.op != opString {
		c.testSet(c.unitsOf(in), off, fail)
		return 1
	}
	a, l := &c.a, &c.re.lits[in.a]
	var b []byte
	if c.size == 1 {
		if !l.ascii {
			a.Jmp(fail)
			return int32(len(l.u))
		}
		b = []byte(l.s)
	} else {
		for _, u := range l.u {
			b = binary.LittleEndian.AppendUint16(b, u)
		}
	}
	for off *= c.size; len(b) > 0; {
		n := 1
		switch {
		case len(b) >= 8:
			n = 8
			a.Ld64(rT0, rCur, off)
			a.MovImm(rT1, binary.LittleEndian.Uint64(b))
			a.Br64(masm.NE, rT0, rT1, fail)
		case len(b) >= 4:
			n = 4
			a.Ld32(rT0, rCur, off)
			a.Br32Imm(masm.NE, rT0, int32(binary.LittleEndian.Uint32(b)), fail)
		case len(b) >= 2:
			n = 2
			a.Ld16(rT0, rCur, off)
			a.Br32Imm(masm.NE, rT0, int32(binary.LittleEndian.Uint16(b)), fail)
		default:
			a.BrMem8Imm(masm.NE, rCur, off, int32(b[0]), fail)
		}
		b, off = b[n:], off+int32(n)
	}
	return int32(len(l.u))
}

// firstAt returns the code units one of which must be here for the program
// to match from pc on, given that there is one.
func (c *nativeCompiler) firstAt(pc int, depth int) units {
	if depth > 40 {
		return c.all()
	}
	in := &c.prog[pc]
	switch in.op {
	case opChar, opCharCP, opClass, opAny, opString:
		if in.fl&fBack == 0 {
			return c.unitsOf(in)
		}
	case opMark, opGroup, opBOL, opWordB, opRepInit, opRepBody:
		return c.firstAt(pc+1, depth+1)
	case opEOL, opFinalEnd:
		if in.op == opEOL && in.fl&fMulti == 0 {
			return units{}
		}
		return c.only(lineEnds...)
	case opLook, opJmp:
		return c.firstAt(int(in.a), depth+1)
	case opSplit:
		return c.firstAt(int(in.a), depth+1).or(c.firstAt(int(in.b), depth+1))
	case opRepCheck:
		// (coming from opRepInit; from opRepEnd it could only be less)
		first := c.firstAt(pc+1, depth+1)
		if in.c == 0 {
			first = first.or(c.firstAt(int(in.b), depth+1))
		}
		return first
	case opSimpleRep:
		first := c.unitsOf(&c.prog[pc+1])
		if in.c == 0 {
			first = first.or(c.firstAt(pc+2, depth+1))
		}
		return first
	}
	return c.all()
}

// lead is how an alternative or an iteration begins.
type lead struct {
	marks    []*inst
	from, to int   // tests
	n        int32 // how many characters they are about
	next     int   // where to go on after them
	peek     *inst // if there are none: the test of a repeat that must succeed
}

func (c *nativeCompiler) leadOf(pc int) lead {
	l := lead{next: pc}
	at := pc
	for c.prog[at].op == opMark && (at == pc || !c.target[at]) {
		l.marks = append(l.marks, &c.prog[at])
		at++
	}
	if at > pc && c.target[at] {
		return lead{next: pc}
	}
	if end, n := c.run(at); end > at {
		l.from, l.to, l.n, l.next = at, end, n, end
		return l
	}
	l.marks = nil
	if in := &c.prog[at]; in.op == opSimpleRep && in.c > 0 {
		l.peek = &c.prog[at+1]
	}
	return l
}

// otherwise pushes that the code goes on at pc when what l leads to fails,
// unless the code unit that l has just found there tells that pc fails, too.
func (c *nativeCompiler) otherwise(pc int32, l *lead) {
	found := l.peek
	if l.to > l.from {
		found = &c.prog[l.from]
	}
	if found == nil || !c.unitsOf(found).disjoint(c.firstAt(int(pc), 0)) {
		c.choice(pc)
	}
}

// begin tests how l begins.
func (c *nativeCompiler) begin(l *lead, fail masm.Label) {
	if l.peek != nil {
		c.within(1, fail)
		c.testSet(c.unitsOf(l.peek), 0, fail)
		return
	}
	c.tests(l.from, l.to, l.n, fail)
}

// go on after that
func (c *nativeCompiler) goOn(l *lead) {
	for _, in := range l.marks {
		c.mark(in)
	}
	if l.n > 0 {
		c.advance(l.n)
	}
}

// mark keeps the position in a register.
func (c *nativeCompiler) mark(in *inst) {
	undo := true
	pc := int(uintptr(unsafe.Pointer(in))-uintptr(unsafe.Pointer(&c.prog[0]))) / int(unsafe.Sizeof(*in))
	if c.always[pc] {
		undo = false
	} else {
		// If nothing between it and the end of the group can be gone on with
		// later, what the register had is of no use any more.
	find:
		for i := pc + 1; ; i++ {
			switch g := &c.prog[i]; g.op {
			case opGroup:
				if g.b == in.a {
					undo = false
					break find
				}
			case opMark, opChar, opCharCP, opClass, opAny, opString, opBOL, opEOL, opFinalEnd, opWordB:
			default:
				break find
			}
		}
	}
	if undo {
		c.room()
	}
	c.set(c.slot(in.a), rCur, undo)
}

// simpleLoop says whether the loop with this opRepCheck needs no registers:
// its iterations are never empty, and how many there were does not matter
// but for the first.
func simpleLoop(in *inst) bool { return in.fl&fNonEmpty != 0 && in.d < 0 && in.c <= 1 }

// body does what an iteration begins with.
func (c *nativeCompiler) body(in *inst, check *inst) {
	a := &c.a
	c.room()
	if check.fl&fNonEmpty == 0 {
		c.set(c.slot(in.a+1), rCur, true)
	}
	for i := 2 * in.c; i < 2*in.d; i++ {
		unset := a.NewLabel()
		a.BrMem64Imm(masm.EQ, rSlots, i*8, 0, unset)
		a.MovImm(rT2, 0)
		c.set(i*8, rT2, true)
		a.Bind(unset)
	}
}

// inst compiles the instruction at pc and returns where to go on (-1: it
// cannot).
func (c *nativeCompiler) inst(pc int) int {
	a, in := &c.a, &c.prog[pc]
	if end, n := c.run(pc); end > pc {
		c.tests(pc, end, n, c.fail)
		c.advance(n)
		return end
	}
	switch in.op {
	case opMatch:
		a.St64(rState, offCur, rCur)
		c.leave(leftMatch)
	case opChar, opCharCP, opClass, opAny, opString: // backwards
		n := c.width(in)
		if n == 1 {
			a.Br64(masm.EQ, rCur, rBase, c.fail)
		} else {
			a.Sub(rT0, rCur, rBase)
			a.Br64Imm(masm.LT, rT0, n*c.size, c.fail)
		}
		c.test(in, -n, c.fail)
		c.advance(-n)
	case opSplit:
		l := c.leadOf(int(in.a))
		c.begin(&l, c.label[in.b])
		c.otherwise(in.b, &l)
		c.goOn(&l)
		return l.next
	case opJmp:
		a.Jmp(c.label[in.a])
	case opMark:
		c.mark(in)
	case opGroup:
		undo := !c.always[pc]
		if undo {
			c.room()
		}
		from, to := in.a*16, in.a*16+8
		if in.fl&fBack != 0 {
			from, to = to, from
		}
		a.Ld64(rT2, rSlots, c.slot(in.b))
		c.set(from, rT2, undo)
		c.set(to, rCur, undo)
	case opBOL:
		ok := a.NewLabel()
		if in.fl&fMulti == 0 {
			a.Br64(masm.NE, rCur, rBase, c.fail)
			break
		}
		a.Br64(masm.EQ, rCur, rBase, ok)
		c.testSet(c.only(lineEnds...), -1, c.fail)
		a.Bind(ok)
	case opEOL:
		ok := a.NewLabel()
		if in.fl&fMulti == 0 {
			a.Br64(masm.NE, rCur, rEnd, c.fail)
			break
		}
		a.Br64(masm.EQ, rCur, rEnd, ok)
		c.testSet(c.only(lineEnds...), 0, c.fail)
		a.Bind(ok)
	case opFinalEnd:
		ok, one := a.NewLabel(), a.NewLabel()
		a.Sub(rT0, rEnd, rCur)
		a.Br64Imm(masm.EQ, rT0, 0, ok)
		a.Br64Imm(masm.EQ, rT0, c.size, one)
		a.Br64Imm(masm.NE, rT0, 2*c.size, c.fail)
		c.load(rT0, 0)
		a.Br32Imm(masm.NE, rT0, '\r', c.fail)
		c.load(rT0, 1)
		a.Br32Imm(masm.NE, rT0, '\n', c.fail)
		a.Jmp(ok)
		a.Bind(one)
		c.testSet(c.only(lineEnds...), 0, c.fail)
		a.Bind(ok)
	case opWordB:
		word := c.table([4]uint64{0x3ff << 48, 0x07fffffe87fffffe})
		a.MovImm(rT3, uint64(uintptr(unsafe.Pointer(word))))
		for i, d := range []masm.R{rT1, rT2} { // the one before, that here
			none, edge := a.NewLabel(), rBase
			if i > 0 {
				edge = rEnd
			}
			a.MovImm(d, 0)
			a.Br64(masm.EQ, rCur, edge, none)
			c.load(rT0, int32(i)-1)
			if c.size > 1 {
				a.Br32Imm(masm.HS, rT0, 256, none)
			}
			a.AddShl(rT0, rT3, rT0, 0)
			a.Ld8(d, rT0, 0)
			a.Bind(none)
		}
		if in.fl&fNeg == 0 {
			a.Br32(masm.EQ, rT1, rT2, c.fail)
		} else {
			a.Br32(masm.NE, rT1, rT2, c.fail)
		}
	case opBackref:
		c.backref(in)
	case opLook:
		l := look{in: in, slot: c.nslots - 2 - 2*len(c.looks), begin: pc, failed: c.label[in.a]}
		// (lookarounds in others have slots of their own, and those that
		// follow each other can share them)
		a.Ld64(rT0, rState, offBottom)
		a.Sub(rT0, rSP, rT0)
		a.St64(rSlots, int32(l.slot*8), rT0)
		a.St64(rSlots, int32(l.slot*8+8), rCur)
		if in.fl&fNeg != 0 {
			c.choice(in.a)
		}
		c.looks = append(c.looks, l)
	case opLookEnd:
		l := c.looks[len(c.looks)-1]
		c.looks = c.looks[:len(c.looks)-1]
		c.compact(l, pc)
		if l.in.fl&fNeg != 0 {
			a.Jmp(c.fail) // (which restores the slots first)
		} else {
			a.Ld64(rCur, rSlots, int32(l.slot*8+8))
		}
	case opRepInit:
		check := &c.prog[pc+1]
		if !simpleLoop(check) {
			a.MovImm(rT2, 0)
			c.room()
			c.set(c.slot(in.a), rT2, !c.always[pc])
		} else if check.c == 1 {
			// the first iteration must be
			l := c.leadOf(pc + 3)
			c.begin(&l, c.fail)
			c.body(&c.prog[pc+2], check)
			c.goOn(&l)
			a.Jmp(c.label[l.next])
		}
	case opRepCheck:
		return c.repCheck(pc)
	case opRepBody:
		c.body(in, &c.prog[pc-1])
	case opRepEnd:
		check := &c.prog[in.b]
		if simpleLoop(check) {
			a.Jmp(c.label[in.b])
			break
		}
		a.Ld64(rT2, rSlots, c.slot(in.a))
		if check.fl&fNonEmpty == 0 {
			ok := a.NewLabel()
			a.Br64Mem(masm.NE, rCur, rSlots, c.slot(in.a+1), ok)
			a.Br64Imm(masm.GE, rT2, in.c, c.fail)
			a.Bind(ok)
		}
		c.room()
		a.Ld64(rT2, rSlots, c.slot(in.a))
		a.AddImm(rT2, rT2, 1)
		c.set(c.slot(in.a), rT2, true)
		a.Jmp(c.label[in.b])
	case opSimpleRep:
		if in.fl&fGreedy != 0 {
			c.greedy(pc)
		} else {
			c.lazy(pc)
		}
		return pc + 2
	default:
		return -1
	}
	return pc + 1
}

func (c *nativeCompiler) repCheck(pc int) int {
	a, in := &c.a, &c.prog[pc]
	body := a.NewLabel()
	if !simpleLoop(in) {
		if in.d >= 0 || in.c > 0 {
			a.Ld64(rT1, rSlots, c.slot(in.a))
		}
		if in.d >= 0 {
			a.Br64Imm(masm.GE, rT1, in.d, c.label[in.b])
		}
		if in.c > 0 {
			a.Br64Imm(masm.LT, rT1, in.c, body)
		}
	}
	if in.fl&fGreedy == 0 {
		c.choice(int32(pc + 1))
		a.Jmp(c.label[in.b])
		a.Bind(body)
		return pc + 1
	}
	if !simpleLoop(in) && in.c > 0 {
		c.choice(in.b)
		a.Bind(body)
		return pc + 1
	}
	a.Bind(body)
	l := c.leadOf(pc + 2)
	c.begin(&l, c.label[in.b])
	c.otherwise(in.b, &l)
	c.body(&c.prog[pc+1], in)
	c.goOn(&l)
	return l.next
}

// atLeast goes past the characters that a repeat of t must have.
func (c *nativeCompiler) atLeast(n int32, t units) {
	a := &c.a
	if n == 0 {
		return
	}
	if n <= 4 {
		c.within(n, c.fail)
		for i := range n {
			c.testSet(t, i, c.fail)
		}
		c.advance(n)
		return
	}
	a.AddImm(rAux, rCur, n*c.size)
	a.Br64(masm.HI, rAux, rEnd, c.fail)
	loop := a.NewLabel()
	a.Bind(loop)
	c.testSet(t, 0, c.fail)
	c.advance(1)
	a.Br64(masm.LO, rCur, rAux, loop)
}

// following returns the code units that a repeat may be followed by, if the
// first thing that follows is a test of one. That is false for ok.
func (c *nativeCompiler) following(pc int) (u units, ok bool) {
	for i := pc; ; i++ {
		switch in := &c.prog[i]; in.op {
		case opMark, opGroup:
			continue
		case opSimpleRep:
			return c.unitsOf(&c.prog[i+1]), in.c > 0
		default:
			return c.unitsOf(in), isTest(in)
		}
	}
}

// greedy compiles a repeat of the test that follows pc.
func (c *nativeCompiler) greedy(pc int) {
	a, in := &c.a, &c.prog[pc]
	t := c.unitsOf(&c.prog[pc+1])
	c.atLeast(in.c, t)
	if in.d == in.c {
		return
	}
	keep := in.fl&fPossessive != 0 || t.disjoint(c.firstAt(pc+2, 0))
	if !keep {
		a.Mov(rAux, rCur) // what it does not give back
	}
	limit := rEnd
	if in.d >= 0 {
		limit = rT2
		ok := a.NewLabel()
		a.AddImm(rT2, rCur, (in.d-in.c)*c.size)
		a.Br64(masm.LS, rT2, rEnd, ok)
		a.Mov(rT2, rEnd)
		a.Bind(ok)
	}
	if _, not := c.ranges(t); len(not) == 0 {
		a.Mov(rCur, limit)
	} else {
		loop, done := a.NewLabel(), a.NewLabel()
		a.Bind(loop)
		a.Br64(masm.HS, rCur, limit, done)
		c.testSet(t, 0, done)
		c.advance(1)
		a.Jmp(loop)
		a.Bind(done)
	}
	if keep {
		return
	}
	// give back until what follows may match
	try, less, again := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Bind(try)
	if f, ok := c.following(pc + 2); ok {
		c.within(1, less)
		c.testSet(f, 0, less)
	}
	a.Br64(masm.EQ, rCur, rAux, c.label[pc+2])
	c.room()
	a.St64Imm(rSP, 0, 0) // (no code, see compact)
	a.St64(rSP, 8, rAux)
	a.AddImm(rSP, rSP, btSize)
	c.push(again, rCur)
	c.later = append(c.later, func() {
		a.Bind(again)
		a.Ld64(rCur, rSP, 8)
		a.Ld64(rAux, rSP, 8-btSize)
		a.AddImm(rSP, rSP, -btSize)
		a.Bind(less)
		a.Br64(masm.EQ, rCur, rAux, c.fail)
		c.advance(-1)
		a.Jmp(try)
	})
}

// lazy compiles a repeat, of the test that follows pc, that takes no more
// than it must.
func (c *nativeCompiler) lazy(pc int) {
	a, in := &c.a, &c.prog[pc]
	t := c.unitsOf(&c.prog[pc+1])
	c.atLeast(in.c, t)
	if in.d == in.c {
		return
	}
	if in.d >= 0 {
		a.AddImm(rAux, rCur, (in.d-in.c)*c.size)
	}
	try, more, again := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Bind(try)
	if f, ok := c.following(pc + 2); ok {
		c.within(1, c.fail)
		c.testSet(f, 0, more)
	}
	c.room()
	if in.d >= 0 {
		a.St64Imm(rSP, 0, 0)
		a.St64(rSP, 8, rAux)
		a.AddImm(rSP, rSP, btSize)
	}
	c.push(again, rCur)
	c.later = append(c.later, func() {
		a.Bind(again)
		a.Ld64(rCur, rSP, 8)
		if in.d >= 0 {
			a.Ld64(rAux, rSP, 8-btSize)
			a.AddImm(rSP, rSP, -btSize)
		}
		a.Bind(more)
		if in.d >= 0 {
			a.Br64(masm.HS, rCur, rAux, c.fail)
		}
		c.within(1, c.fail)
		c.testSet(t, 0, c.fail)
		c.advance(1)
		a.Jmp(try)
	})
}

// backref compares what a group has matched.
func (c *nativeCompiler) backref(in *inst) {
	a := &c.a
	compare, done := a.NewLabel(), a.NewLabel()
	for _, i := range c.re.brefs[in.a] {
		next := a.NewLabel()
		a.Ld64(rT2, rSlots, int32(i*16))
		a.Br64Imm(masm.EQ, rT2, 0, next)
		a.Ld64(rT3, rSlots, int32(i*16+8))
		a.Br64Imm(masm.NE, rT3, 0, compare)
		a.Bind(next)
	}
	a.Jmp(done)
	a.Bind(compare)
	a.Sub(rT0, rT3, rT2)
	a.Add(rT0, rCur, rT0)
	a.Br64(masm.HI, rT0, rEnd, c.fail)
	loop, same := a.NewLabel(), a.NewLabel()
	a.Bind(loop)
	a.Br64(masm.EQ, rT2, rT3, done)
	if c.size == 1 {
		a.Ld8(rT0, rT2, 0)
	} else {
		a.Ld16(rT0, rT2, 0)
	}
	c.load(rT1, 0)
	a.AddImm(rT2, rT2, c.size)
	c.advance(1)
	a.Br32(masm.EQ, rT0, rT1, same)
	if in.fl&fICase == 0 {
		a.Jmp(c.fail)
	} else {
		// two letters that differ in the case only
		a.Or32Imm(rT0, rT0, 0x20)
		a.Or32Imm(rT1, rT1, 0x20)
		a.Br32(masm.NE, rT0, rT1, c.fail)
		a.Add32Imm(rT0, rT0, -'a')
		a.Br32Imm(masm.HI, rT0, 'z'-'a', c.fail)
	}
	a.Bind(same)
	a.Jmp(loop)
	a.Bind(done)
}

// compact drops what the body of l has pushed but for what restores slots.
func (c *nativeCompiler) compact(l look, end int) {
	a := &c.a
	a.Ld64(rT0, rSlots, int32(l.slot*8))
	a.Ld64(rT1, rState, offBottom)
	a.Add(rT0, rT0, rT1)
	if !slices.ContainsFunc(c.prog[l.begin+1:end], func(in inst) bool {
		return in.op == opMark || in.op == opGroup || in.op == opRepInit || in.op == opRepBody
	}) {
		a.Mov(rSP, rT0)
		return
	}
	loop, next, done := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Mov(rT1, rT0)
	a.LeaLabel(rT3, c.undoing())
	a.Bind(loop)
	a.Br64(masm.HS, rT1, rSP, done)
	a.Ld64(rT2, rT1, 0)
	a.Br64(masm.LO, rT2, rT3, next)
	a.St64(rT0, 0, rT2)
	a.Ld64(rT2, rT1, 8)
	a.St64(rT0, 8, rT2)
	a.AddImm(rT0, rT0, btSize)
	a.Bind(next)
	a.AddImm(rT1, rT1, btSize)
	a.Jmp(loop)
	a.Bind(done)
	a.Mov(rSP, rT0)
}

// execNative is Exec by machine code.
func (m *Machine) execNative(re *Regexp, c *native, s string, u []uint16, start int, sticky bool, check func()) []int {
	base := unsafe.Pointer(unsafe.StringData(s))
	m.re, m.s, m.n, m.wide = re, s, len(s), false
	if u != nil {
		base = unsafe.Pointer(unsafe.SliceData(u))
		m.u, m.n, m.wide = u, len(u), true
	}
	if start > m.n {
		return nil
	}
	// That something is missing may save a lot of tries. But it is only looked
	// for in all of a long input at first if there may be as many; otherwise
	// when it takes long.
	missing := func() bool { l := &re.required; return len(l.u) > 0 && !m.contains(l, start) }
	looked := !sticky && !re.anchored && m.n-start > nativeNear
	if looked && missing() {
		return nil
	}
	st := &m.native
	if len(st.stack) == 0 {
		st.stack = make([]uint64, 1024)
	}
	if len(st.slotBuf) < c.slots {
		st.slotBuf = make([]uintptr, c.slots+16)
	}
	nc := 2 * (re.ngroups + 1)
	clear(st.slotBuf[:nc])
	if m.n == 0 {
		base = unsafe.Pointer(&st.emptyInput)
	}
	st.base = uintptr(base)
	st.end = st.base + uintptr(m.n)<<c.shift
	st.slots = uintptr(unsafe.Pointer(&st.slotBuf[0]))
	st.useStack()
	st.stack[0] = uint64(c.at) + uint64(c.fail)
	st.sp = st.bottom + btSize
	st.cur = st.base + uintptr(start)<<c.shift
	st.sticky, st.entry = 0, c.at+uintptr(c.search)
	if sticky {
		st.sticky = 1
	}
	st.reason = leftMatch
	switch {
	case sticky || start == 0 && len(re.prefix.u) == 0:
		st.entry = c.at + uintptr(c.attempt)
	case len(re.prefix.u) > 0 && !m.wide && m.n-start > nativeNear:
		st.reason = leftSearch
	}
	if st.reason != leftSearch {
		masm.Call(unsafe.Pointer(st), c.at)
	}
	for {
		switch st.reason {
		case leftMatch:
			if cap(m.caps) < nc {
				m.caps = make([]int, nc)
			}
			caps := m.caps[:nc]
			caps[0], caps[1] = int(st.start-st.base)>>c.shift, int(st.cur-st.base)>>c.shift
			for i := 2; i < nc; i++ {
				caps[i] = -1
				if p := st.slotBuf[i]; p != 0 {
					caps[i] = int(p-st.base) >> c.shift
				}
			}
			return caps
		case leftNone:
			return nil
		case leftFuel:
			if !looked {
				if looked = true; missing() {
					return nil
				}
			}
			if check != nil {
				check()
			}
		case leftGrow:
			sp := st.sp - st.bottom
			st.stack = append(st.stack, make([]uint64, len(st.stack))...)
			st.useStack()
			st.sp = st.bottom + sp
		case leftSearch:
			i := int(st.cur - st.base)
			if i <= m.n {
				i = m.candidate(i)
			} else {
				i = -1
			}
			if i < 0 {
				return nil
			}
			st.cur = st.base + uintptr(i)
			st.sp = st.bottom + btSize
			st.entry = c.at + uintptr(c.attempt)
		}
		masm.Call(unsafe.Pointer(st), c.at)
	}
}

// releaseNative drops what a use with a large input has left.
func (m *Machine) releaseNative() {
	if m.n > 1<<12 {
		m.s, m.u = "", nil
	}
	if len(m.native.stack) > 1<<17 {
		m.native.stack = nil
	}
}

func (st *nativeState) useStack() {
	st.bottom = uintptr(unsafe.Pointer(&st.stack[0]))
	st.limit = st.bottom + uintptr(len(st.stack))*8 - nativeSlack*btSize
}
