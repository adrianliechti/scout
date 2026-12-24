//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import "github.com/adrianliechti/scout/js/internal/masm"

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
	loopRounds = 6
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
}

// A jump is one that the current instruction makes, with what was known then.
type jump struct {
	to     int32
	locals []local
	back   *[]local // of a loop: gets what is known, for later
}

// notLoops has what was expected wrongly of the variables in the loops that
// begin at an instruction.
type notLoops map[int32]map[int]local

// ownJumps says that the jumps of an instruction are made by its code, with
// jitCompiler.target.
func ownJumps(op Op) bool {
	switch op {
	case OpJmp, OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep, OpJmpNullish, OpForInNext, OpIterNext:
		return true
	}
	return false
}

// both returns what is known if either a or b is.
func (a local) both(b local) local {
	l := local{num: a.num && b.num, set: a.set && b.set, freg: noReg}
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
	f := &c.flow[pc]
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
		if now := j.locals[i]; l.num && !now.num || l.set && !now.set {
			if c.not == nil {
				panic("js: the compiler expected too much of a loop")
			}
			if c.not[j.to] == nil {
				c.not[j.to] = map[int]local{}
			}
			was := c.not[j.to][i]
			c.not[j.to][i] = local{num: was.num || !now.num, set: was.set || !now.set}
			c.again = true
		}
	}
}

// expected returns what is taken to hold in the loop from pc to end, which
// begins with what is known in locals. Its test is from test on, if it begins
// where that ends. What is wrong costs time, as the function is compiled
// again: a look at how the loop uses its variables avoids most of that.
func (c *jitCompiler) expected(pc, test, end int, locals []local) []local {
	all, code := make([]local, len(locals)), c.fc.code
	for i, l := range locals {
		all[i] = local{num: l.num, freg: noReg}
	}
	for k := pc; k <= end; k++ {
		switch in := &code[k]; in.op {
		case OpGetLocChk, OpPutLocChk: // (nothing else asks for set)
			all[in.a].set = locals[in.a].set
		}
	}
	for k := test; k < end; k++ {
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
			}
			if by.op == OpUninit {
				all[in.a].set = false
			}
		}
	}
	for i := range all {
		if c.not == nil {
			all[i] = local{freg: noReg}
		} else if not := c.not[int32(pc)][i]; not.num || not.set {
			all[i].num, all[i].set = all[i].num && !not.num, all[i].set && !not.set
		}
	}
	return all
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
	f := &c.flow[c.pc]
	if f.wild || f.met || int(f.end) < to || c.flow[to].wild || c.flow[to].met {
		return
	}
	f.locals, f.ready = c.expected(c.pc, to, int(f.end), c.locals), true
	c.loopRegs(c.pc, int(f.end), f.locals)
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
	a, f := c.a, &c.flow[pc]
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
		f.locals = c.expected(pc, int(f.end), int(f.end), f.locals)
		c.loopRegs(pc, int(f.end), f.locals)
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
		for i, l := range f.locals {
			if l.num {
				b, o := c.localAt(int32(i))
				c.kindAt(masm.NE, b, o, KindNumber, c.interp)
				if l.freg >= 0 {
					a.LdNum(masm.F(l.freg), b, o+offN)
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

// loopRegs chooses registers for numbers that the loop from pc to end uses.
func (c *jitCompiler) loopRegs(pc, end int, locals []local) {
	reads, writes := make([]bool, len(locals)), make([]bool, len(locals))
	for i := pc; i <= end; i++ {
		switch in := &c.fc.code[i]; in.op {
		case OpPutLoc, OpPutLocChk, OpSetLoc:
			writes[in.a] = true
		case OpGetLoc, OpGetLocChk:
			reads[in.a] = true
		}
	}
	n := 0
	for _, first := range []bool{true, false} { // those that change
		for i, l := range locals {
			for l.num && reads[i] && writes[i] == first && n < masm.NumF-spareRegs {
				f := masm.FP(n)
				n++
				if c.heldF&(1<<f) == 0 {
					locals[i].freg = int8(f)
					break
				}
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
