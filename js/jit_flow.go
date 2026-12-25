//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"slices"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// # Where code paths meet
//
// What the compiler knows of the variables (jitCompiler.locals) holds behind
// a place that something jumps to if it does on all paths there. The ones
// from before are known when the compiler gets to the place. No code is
// needed for this: a variable is always in memory too, so that one path may
// have it in a register and another not.
//
// Loops are different, as their end is not compiled yet. What is known when
// one begins is taken to hold in all of it, and the numbers that it uses are
// loaded into registers (enterLoop where it begins with a jump to its test).
// The jump back at the end moves or loads what is not where it was. If something is not known there any more, for example that a
// variable is a number, the function is compiled again without expecting that
// of the loop (notLoops).
//
// Go does not enter the code at such a place but at jitCompiler.entry, which
// checks for the numbers and loads the registers. If that fails the function
// is interpreted for a while (exitInterp).

const (
	// loopRounds is how often a function is compiled again for its loops.
	loopRounds = 8
	// spareRegs is how many registers loops leave for the instructions.
	spareRegs = 4
)

// flow is what the compiler knows of a place that something jumps to.
type flow struct {
	// wild says that Go may get there from where the compiler does not know,
	// such as a throw: nothing is known then.
	wild bool
	// end is the last instruction that jumps back there, if any.
	end int32
	// locals is what is known on all paths so far, once met is true.
	locals []local
	met    bool
	loop   masm.Label // where to jump back to, with registers as in locals
	// ready says that locals is what enterLoop expects of this loop, and test
	// that this is its test, which has numbers in the registers of locals.
	ready, test bool
	// zero are the variables that the loop begins with as 0, see zeroed.
	zero []int32
	// guess are those that seem to be numbers when the loop begins, for which
	// the code checks that then.
	guess []int32
}

// A jump is one that the current instruction makes, with what was known then.
type jump struct {
	to     int32
	locals []local
	back   *[]local // of a loop: gets what is known, for later
}

// notLoops has what was expected wrongly of the loops that begin at an
// instruction.
type notLoops map[int32]*notLoop

type notLoop struct {
	vars map[int]local
	// rounds is how often something was. After looseRounds nothing is
	// expected any more that may be wrong because something else was, and so
	// on: that numbers are whole, and what is guessed.
	rounds, round int
}

const looseRounds = 2

// of returns what was wrong about local i in the loop at pc.
func (n notLoops) of(pc, i int) local {
	if l := n[int32(pc)]; l != nil {
		return l.vars[i]
	}
	return local{}
}

func (n notLoops) loose(pc int) bool {
	l := n[int32(pc)]
	return l != nil && l.rounds > looseRounds
}

// ownJumps says that the jumps of an instruction are made by its code, with
// jitCompiler.target.
func ownJumps(op Op) bool {
	switch op {
	case OpJmp, OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep, OpJmpNullish, OpForInNext, OpIterNext, OpListNext:
		return true
	}
	return false
}

// both returns what is known if either a or b is.
func (a local) both(b local) local {
	l := local{num: a.num && b.num, set: a.set && b.set, whole: min(a.whole, b.whole), freg: noReg}
	l.whole = l.whole.of(l.num)
	if l.num && a.freg == b.freg {
		l.freg = a.freg
	}
	return l
}

// instrAt compiles the instruction at pc, which is before c.pc, and notes
// what is known where it jumps to.
func (c *jitCompiler) instrAt(pc int) bool {
	before := c.written
	c.written, c.jumps = 0, c.jumps[:0]
	flows := c.instr(pc, &c.fc.code[pc])
	for _, j := range c.jumps {
		// it may have come before or after what else the instruction did
		for i := range j.locals {
			l := j.locals[i].both(c.locals[i])
			if l.freg >= 0 && c.written&(1<<l.freg) != 0 {
				l.freg = noReg
			}
			j.locals[i] = l
		}
		if j.back != nil {
			*j.back = j.locals
			c.jumpsBack(j)
		} else {
			c.arrive(int(j.to), j.locals)
		}
	}
	c.written |= before
	return flows
}

// arrive notes what is known on a path to pc.
func (c *jitCompiler) arrive(pc int, locals []local) {
	f := c.flow[pc]
	if !f.met {
		f.met, f.locals = true, append([]local(nil), locals...)
		return
	}
	for i := range f.locals {
		f.locals[i] = f.locals[i].both(locals[i])
	}
}

// jumpsBack checks what was expected of a loop.
func (c *jitCompiler) jumpsBack(j jump) {
	for i, l := range c.flow[j.to].locals {
		if now := j.locals[i]; l.num && !now.num || l.set && !now.set || l.whole > now.whole {
			if c.not == nil {
				panic("js: the compiler expected too much of a loop")
			}
			not := c.not[j.to]
			if not == nil {
				not = &notLoop{vars: map[int]local{}, round: -1}
				c.not[j.to] = not
			}
			if not.round != c.round {
				not.round = c.round
				not.rounds++
			}
			was := not.vars[i]
			not.vars[i] = local{num: was.num || !now.num, set: was.set || !now.set, whole: was.whole + l.whole - min(l.whole, now.whole)}
			c.again = true
		}
	}
}

// expected returns what is taken to hold in the loop from pc to end, which
// begins with what is known in locals, at the instruction at: its test, if
// not pc. What is wrong costs time, as the function is compiled again: a look
// at how the loop uses its variables avoids most of that.
func (c *jitCompiler) expected(pc, at, end int, locals []local) []local {
	all, code := make([]local, len(locals)), c.fc.code
	writes := make([]uint8, len(locals)) // 1: numbers, 2: something else
	for i, l := range locals {
		all[i] = local{num: l.num, whole: l.whole, freg: noReg}
	}
	for k := pc; k <= end; k++ {
		switch in := &code[k]; in.op {
		case OpGetLocChk, OpPutLocChk: // (nothing else asks for set)
			all[in.a].set = locals[in.a].set
		}
	}
	for k := at; at > pc && k < end; k++ {
		// x - ..., or x < y
		if op := code[k].op; (op == OpGetLoc || op == OpGetLocChk) &&
			(wantsNumber(code[k+1].op) || k+2 <= end && wantsNumber(code[k+2].op) && pushesOne(code[k+1].op)) {
			all[code[k].a].num = true
		}
	}
	for k := pc + 1; k <= end; k++ {
		switch in := &code[k]; in.op {
		case OpPutLoc, OpPutLocChk, OpSetLoc:
			by := &code[k-1]
			if !(givesNumber(by.op) || by.op == OpConst && c.fc.consts[by.a].IsNumber() || by.op == OpGetLoc || by.op == OpGetLocChk) {
				all[in.a].num = false
				writes[in.a] |= 2
			} else {
				writes[in.a] |= 1
			}
			if by.op == OpUninit {
				all[in.a].set = false
			}
			switch {
			case by.op == OpDiv || !givesNumber(by.op) && by.op != OpConst:
				all[in.a].whole = perhapsWhole
			case by.op != OpInt && !givesInt32(by.op):
				all[in.a].whole = min(all[in.a].whole, alwaysWhole)
			}
		}
	}
	for i := range all {
		if c.not == nil {
			all[i] = local{freg: noReg}
			continue
		}
		not := c.not.of(pc, i)
		all[i].num, all[i].set = all[i].num && !not.num, all[i].set && !not.set
		all[i].whole -= min(all[i].whole, not.whole)
		if writes[i] != 0 && c.not.loose(pc) {
			all[i].whole = perhapsWhole
		}
		all[i].whole = all[i].whole.of(all[i].num)
	}
	c.flow[pc].zero = c.zeroed(pc, at, writes, locals, all)
	c.flow[pc].guess = c.guess(pc, at, end, writes, all)
	return all
}

// guess returns the variables that are numbers in the loop from pc to end,
// which begins at at, as far as is known: what calculates with them has not
// had anything else yet.
// If they are none when the loop begins the function is compiled again
// (exitGuess).
func (c *jitCompiler) guess(pc, at, end int, writes []uint8, all []local) (guess []int32) {
	if c.not == nil || c.inl != nil || c.not.loose(pc) {
		return nil
	}
	if p := c.fc.unsure.Load(); p != nil && slices.Contains(*p, int32(pc)) {
		return nil
	}
	uses := make([]uint8, len(all)) // 1: as a number, 2: as something else too
	for k := pc; k < end; k++ {
		if op := c.fc.code[k].op; (op == OpGetLoc || op == OpGetLocChk) && c.depth[k] >= 0 && !all[c.fc.code[k].a].num {
			uses[c.fc.code[k].a] |= c.use(k, end)
		}
	}
	for i, u := range uses {
		if u == 1 && writes[i]&2 == 0 && !c.not.of(pc, i).num && (c.live(pc, i) || c.live(at, i)) {
			guess = append(guess, int32(i))
			all[i].num, all[i].set = true, true
		}
	}
	return guess
}

// use returns how the value that the instruction at k puts on the stack is
// used: 1 as a number, 2 perhaps as something else, 0 unknown.
func (c *jitCompiler) use(k, end int) uint8 {
	for m := k + 1; m <= end && !c.leader[m]; m++ {
		in := &c.fc.code[m]
		pop, _, _, _ := stackEffect(in, c.depth[m])
		if c.depth[m]-pop > c.depth[k] {
			if a, b, next := jumps(in); a || b || !next {
				return 0
			}
			continue
		}
		switch in.op {
		case OpAdd, OpNeg, OpBitNot, OpToNumeric:
		case OpGetElem, OpGetElem2:
			if c.depth[m]-1 != c.depth[k] {
				return 2
			}
		default:
			if !wantsNumber(in.op) {
				return 0
			}
		}
		if c.noted(m) {
			return 2
		}
		return 1
	}
	return 0
}

// checkGuess emits the check of the variables guess when the loop at pc
// begins, which it does at the instruction at.
func (c *jitCompiler) checkGuess(guess []int32, pc, at int) {
	if len(guess) == 0 {
		return
	}
	a, wrong := c.a, c.a.NewLabel()
	for _, i := range guess {
		c.kindAt(masm.NE, jBase, c.localOff(i), KindNumber, wrong)
	}
	c.outOfLine(func() {
		a.Bind(wrong)
		a.St64Imm(jFrame, offFramePC, int32(at))
		a.St64Imm(jFrame, offFrameSP, c.depth[at])
		a.St32Imm(jState, offJitLoop, int32(pc))
		a.St32Imm(jState, offJitReason, exitGuess)
		a.Leave(offJitLR)
	})
}

// zeroed returns the variables that have no value that matters when the loop
// at pc begins, at at, but get numbers in it, as those do that are declared
// there.
// They are 0 then, so that they always are numbers: another one is stored
// without the pointer that a value has.
func (c *jitCompiler) zeroed(pc, at int, writes []uint8, locals, all []local) (zero []int32) {
	if c.not == nil || c.inl != nil {
		return nil
	}
	for i, w := range writes {
		not := c.not.of(pc, i)
		if w != 1 || locals[i].num || i < int(c.fc.nparams) || not.num || not.set || c.live(pc, i) || c.live(at, i) {
			continue
		}
		zero = append(zero, int32(i))
		all[i] = local{num: true, set: true, freg: noReg}
	}
	return zero
}

// setZero emits the code that makes the variables 0.
func (c *jitCompiler) setZero(zero []int32) {
	for _, i := range zero {
		c.store(c.home(), c.localOff(i), entry{how: isConst, num: true, val: Number(0)}, false)
	}
}

// live says whether what local i has when the code gets to pc, which
// something jumps to, may be used.
func (c *jitCompiler) live(pc, i int) bool {
	words := (int(c.fc.nlocals) + 63) / 64
	if c.lives == nil {
		c.findLives(words)
	}
	return c.lives[pc*words+i/64]>>(i%64)&1 != 0
}

// findLives computes jitCompiler.lives: it goes through the code backwards
// until nothing changes.
func (c *jitCompiler) findLives(words int) {
	code := c.fc.code
	c.lives = make([]uint64, len(code)*words)
	for i := range code {
		if op := code[i].op; op == OpTry || op == OpGosub {
			for k := range c.lives { // (it may go on somewhere else from anywhere)
				c.lives[k] = ^uint64(0)
			}
			return
		}
	}
	at := func(pc int32) []uint64 { return c.lives[int(pc)*words : (int(pc)+1)*words] }
	now := make([]uint64, words)
	for changed := true; changed; {
		changed = false
		for pc := len(code) - 1; pc >= 0; pc-- {
			if c.depth[pc] < 0 {
				continue
			}
			in := &code[pc]
			a, b, next := jumps(in)
			clear(now)
			add := func(l []uint64) {
				for k := range now {
					now[k] |= l[k]
				}
			}
			if a {
				add(at(in.a))
			}
			if b {
				add(at(in.b))
			}
			if next {
				add(at(int32(pc + 1)))
			}
			use := func(i int32) {
				if i >= 0 && int(i) < int(c.fc.nlocals) {
					now[i/64] |= 1 << (i % 64)
				}
			}
			switch in.op {
			case OpPutLoc, OpSetLoc:
				now[in.a/64] &^= 1 << (in.a % 64)
			case OpGetLoc, OpGetLocChk, OpPutLocChk:
				use(in.a)
			default:
				if inlineOps[in.op] == 0 { // (some use variables of their own)
					use(in.a)
					use(in.b)
				}
			}
			was := at(int32(pc))
			for k := range now {
				if now[k] != was[k] {
					was[k], changed = now[k], true
				}
			}
		}
	}
}

// wantsNumber says that op has numbers as operands, probably.
func wantsNumber(op Op) bool {
	switch op {
	case OpSub, OpMul, OpDiv, OpMod, OpLt, OpLe, OpGt, OpGe, OpInc, OpDec, OpBitAnd, OpBitOr, OpBitXor, OpShl, OpSar, OpShr:
		return true
	}
	return false
}

// givesNumber says that the result of op is a number, probably.
func givesNumber(op Op) bool {
	switch op {
	case OpInt, OpAdd, OpSub, OpMul, OpDiv, OpMod, OpInc, OpDec, OpBitAnd, OpBitOr, OpBitXor, OpBitNot, OpShl, OpSar, OpShr, OpNeg, OpPlus, OpToNumeric:
		return true
	}
	return false
}

// givesInt32 says that the result of op is a number of 32 bits, if it is one.
func givesInt32(op Op) bool {
	switch op {
	case OpBitAnd, OpBitOr, OpBitXor, OpBitNot, OpShl, OpSar:
		return true
	}
	return false
}

// pushesOne says that op puts a value on the stack and does nothing else.
func pushesOne(op Op) bool {
	return op == OpGetLoc || op == OpGetLocChk || op == OpInt || op == OpConst || op == OpGetClo || op == OpGetCell
}

// enterLoop prepares the jump to the test of a loop, at to. The loop begins
// behind that jump, and if only its end jumps there what it finds is what the
// test leaves.
func (c *jitCompiler) enterLoop(to int) {
	if c.pc >= len(c.flow) || to <= c.pc || c.inl != nil {
		return
	}
	f := c.flow[c.pc]
	if f == nil || f.wild || f.met || int(f.end) < to || c.flow[to].wild || c.flow[to].met {
		return
	}
	f.locals, f.ready = c.expected(c.pc, to, int(f.end), c.locals), true
	c.loopRegs(c.pc, int(f.end), f.locals)
	c.checkGuess(f.guess, c.pc, to)
	for _, i := range f.guess {
		c.locals[i].num, c.locals[i].set = true, true
	}
	c.setZero(f.zero)
	for _, i := range f.zero {
		c.locals[i] = local{num: true, set: true, freg: noReg}
	}
	for i, l := range f.locals {
		now := &c.locals[i]
		if now.freg = noReg; now.num && l.freg >= 0 {
			now.freg = l.freg
			b, o := c.localAt(int32(i))
			c.a.LdNum(masm.F(l.freg), b, o+offN)
		}
	}
	c.flow[to].test = true
}

// meet begins the code at pc, that something jumps to; flows says that the
// code before goes on there.
func (c *jitCompiler) meet(pc int, flows bool) {
	a, f := c.a, c.flow[pc]
	if flows {
		c.flush()
		if f.met && !f.wild {
			c.join(f)
		}
		c.arrive(pc, c.locals)
	}
	a.Bind(c.labels[pc])
	c.stack = c.stack[:0]
	for range c.depth[pc] {
		c.stack = append(c.stack, entry{})
	}
	f.loop = c.labels[pc]
	switch {
	case f.ready && !f.met:
	case f.wild || !f.met:
		f.locals = make([]local, len(c.locals))
		for i := range f.locals {
			f.locals[i].freg = noReg
		}
	case f.end > 0:
		f.locals = c.expected(pc, pc, int(f.end), f.locals)
		c.loopRegs(pc, int(f.end), f.locals)
		c.checkGuess(f.guess, pc, pc)
		c.setZero(f.zero)
		for i, l := range f.locals {
			if l.freg >= 0 {
				b, o := c.localAt(int32(i))
				a.LdNum(masm.F(l.freg), b, o+offN)
			}
		}
		f.loop = a.NewLabel()
		a.Bind(f.loop)
	}
	copy(c.locals, f.locals)
	if c.inl != nil {
		return
	}
	// where Go enters
	checks := false
	for _, l := range f.locals {
		checks = checks || l.num
	}
	if !checks {
		a.Bind(c.entry[pc])
		return
	}
	c.outOfLine(func() {
		a.Bind(c.entry[pc])
		c.checkGuess(f.guess, pc, pc)
		c.setZero(f.zero)
		for i, l := range f.locals {
			if l.num {
				b, o := c.localAt(int32(i))
				c.kindAt(masm.NE, b, o, KindNumber, c.interp)
				if l.freg >= 0 {
					a.LdNum(masm.F(l.freg), b, o+offN)
				}
				if l.whole == checkedWhole {
					c.checkWhole(b, o)
				}
			}
		}
		a.Jmp(f.loop)
	})
}

// join has the code that goes on at f move what it has in registers to where
// it is when something jumps there. (Two that are equal there may share a
// register, which these need not be: only one gets it.)
func (c *jitCompiler) join(f *flow) {
	to, taken := make([]local, len(f.locals)), uint32(0)
	for i, l := range f.locals {
		to[i] = l
		if now := c.locals[i]; l.freg < 0 || !now.num || now.freg < 0 && !f.test || taken&(1<<l.freg) != 0 {
			to[i].freg = noReg
		} else {
			taken |= 1 << l.freg
		}
	}
	c.reload(c.locals, to)
	for i := range to {
		c.locals[i].freg = to[i].freg
	}
}

// loopRegs chooses registers for numbers that the loop from pc to end uses,
// if they are any when it begins: for those that are read the most, which
// what is in more loops is.
func (c *jitCompiler) loopRegs(pc, end int, locals []local) {
	reads, weight := make([]int, len(locals)), 1
	var ends []int32 // of the loops around
	for i := pc; i <= end; i++ {
		if f := c.flow[i]; i > pc && f != nil && f.end > 0 && len(ends) < 6 {
			ends, weight = append(ends, f.end), weight*8
		}
		switch in := &c.fc.code[i]; in.op {
		case OpGetLoc, OpGetLocChk:
			reads[in.a] += weight
		}
		for len(ends) > 0 && ends[len(ends)-1] <= int32(i) {
			ends, weight = ends[:len(ends)-1], weight/8
		}
	}
	var order []int
	for i, l := range locals {
		if l.num && reads[i] > 0 && (c.inl != nil || c.live(pc, i)) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return reads[b] - reads[a] })
	n := 0
	for _, i := range order {
		for ; n < masm.NumF-spareRegs; n++ {
			if f := masm.FP(n); c.heldF&(1<<f) == 0 {
				locals[i].freg = int8(f)
				n++
				break
			}
		}
	}
}

// reload makes the registers those of to, when they are as in from.
func (c *jitCompiler) reload(from, to []local) {
	type move struct{ to, from int8 }
	var moves []move
	for i, l := range to {
		if f := from[i].freg; l.freg >= 0 && f >= 0 && f != l.freg {
			moves = append(moves, move{l.freg, f})
		}
	}
	for len(moves) > 0 {
		next := -1
		for i, m := range moves {
			free := true
			for k, o := range moves {
				free = free && (k == i || o.from != m.to)
			}
			if free {
				next = i
				break
			}
		}
		if next < 0 { // a cycle
			f := moves[0].from
			c.a.MovF(jF0, masm.F(f))
			for i := range moves {
				if moves[i].from == f {
					moves[i].from = int8(jF0)
				}
			}
			continue
		}
		c.a.MovF(masm.F(moves[next].to), masm.F(moves[next].from))
		moves = append(moves[:next], moves[next+1:]...)
	}
	for i, l := range to {
		if l.freg >= 0 && from[i].freg < 0 {
			b, o := c.localAt(int32(i))
			c.a.LdNum(masm.F(l.freg), b, o+offN)
		}
	}
}
