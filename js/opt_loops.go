//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import "slices"

// # Loops
//
// What gives the same result each time a loop comes by is moved to before the
// loop: arithmetic, loads of what the loop does not store to, and guards. A
// guard gives up at the start of the loop then. If it does the instruction is
// noted (noteHoist), for the next code to leave it where it is.

// improve does what there is to do once the graph is complete.
func (g *graph) improve() {
	loops := slices.Clone(g.loops)
	slices.SortStableFunc(loops, func(a, b *loop) int { return b.depth - a.depth })
	for _, l := range loops {
		if l.latch != nil {
			g.hoist(l)
		}
	}
	for _, b := range g.blocks {
		if e := b.end(); e != nil && e.op == oBranch && e.args[0].op == oNot {
			e.args = []*value{e.args[0].args[0]}
			b.succs = []*block{b.succs[1], b.succs[0]}
		}
	}
	g.dropUnused()
	g.narrow()
	g.findExact()
}

// hoist moves instructions of l to its l.before.
func (g *graph) hoist(l *loop) {
	inside := func(v *value) bool { return v.block.loop.within(l) }
	at := l.before
	end := at.ins[len(at.ins)-1]
	at.ins = at.ins[:len(at.ins)-1]
	for _, b := range g.blocks {
		if !b.loop.within(l) || b.cold {
			continue
		}
		always := b.dominates(l.latch)
		n := 0
		for _, v := range b.ins {
			if !g.canHoist(v, l, always) || slices.ContainsFunc(v.args, inside) || v.dep != nil && inside(v.dep) {
				b.ins[n] = v
				n++
				continue
			}
			v.block = at
			if v.state != nil {
				v.state, v.hoisted = l.state, true
			}
			at.ins = append(at.ins, v)
		}
		clear(b.ins[n:])
		b.ins = b.ins[:n]
	}
	at.ins = append(at.ins, end)
}

func (g *graph) canHoist(v *value, l *loop, always bool) bool {
	op := v.op
	switch {
	case op == oPhi || op == oResult || op.isStore() || op.leaves() || op >= oRoom || op == oGiveUp || op == oNone:
		return false
	case v.at.what != memFixed && l.notes.kills.has(v.at):
		return false
	case op.isGuard() && v.state == nil:
		return false // (it says what is known here)
	}
	if v.state != nil {
		return always && v.fr.sites[v.pc].notes&noteHoist == 0
	}
	return true
}

// needed says that v does something else than to compute its result. What
// checks numbers for being integers matters only to who gets these.
func (v *value) needed() bool {
	switch op := v.op; {
	case op.isStore(), op.leaves(), op >= oRoom && op != oResult:
		return true
	case op == oToInt, op == oGuardRange, op == oMul, op == oNeg, op == oSameString, op == oStringItem:
		return false
	}
	return v.state != nil
}

// each calls do for all values that v uses, with those of its state.
func (v *value) each(do func(*value)) {
	for _, a := range v.args {
		do(a)
	}
	if v.dep != nil {
		do(v.dep)
	}
	v.state.each(do)
}

func (s *state) each(do func(*value)) {
	for ; s != nil; s = s.up {
		for i, x := range s.vals {
			if x != nil && (s.home == nil || !s.home[i]) {
				do(x)
			}
		}
		if s.fr.up != nil {
			do(s.fr.this)
			do(s.fr.fn)
			if s.fr.own {
				for _, x := range s.fr.args {
					do(x)
				}
			}
		}
	}
}

// dropUnused removes the instructions whose results are not used.
func (g *graph) dropUnused() {
	var todo []*value
	use := func(v *value) {
		if !v.keep {
			v.keep = true
			todo = append(todo, v)
		}
	}
	for _, b := range g.blocks {
		for _, v := range b.ins {
			if v.needed() {
				use(v)
			}
		}
	}
	for len(todo) > 0 {
		v := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		v.each(use)
	}
	for _, b := range g.blocks {
		b.ins = slices.DeleteFunc(b.ins, func(v *value) bool { return !v.keep })
	}
}

// narrow finds the integers beyond 32 bits of which only the lower half is
// used: they need no more of what they are computed from either.
func (g *graph) narrow() {
	arith := func(v *value) bool { return v.op == oAdd || v.op == oSub || v.op == oMul }
	var all []*value
	for _, b := range g.blocks {
		for _, v := range b.ins {
			if arith(v) && !v.fits32() && v.state == nil {
				v.narrow = true
				all = append(all, v)
			}
		}
	}
	for again := true; again; {
		again = false
		for _, b := range g.blocks {
			for _, v := range b.ins {
				if v.op == oLow || v.narrow {
					continue
				}
				v.each(func(a *value) {
					if p := a.plain(); p.narrow {
						p.narrow, again = false, true
					}
				})
			}
		}
	}
}

// findExact finds the integers that have all of their register: others that
// may be negative have zeros in the upper half.
func (g *graph) findExact() {
	for _, b := range g.blocks {
		for _, v := range b.ins {
			v.exact = v.rep == repInt
		}
	}
	for again := true; again; {
		again = false
		for _, b := range g.blocks {
			for _, v := range b.ins {
				if v.exact && !v.isExact() {
					v.exact, again = false, true
				}
			}
		}
	}
	// A variable that has more than 32 bits needs all of those that it gets.
	for _, b := range g.blocks {
		for _, v := range b.ins {
			if v.op != oPhi || !v.exact || v.lo >= 0 && v.fits32() {
				continue
			}
			for i, x := range v.args {
				if x.whole() {
					continue
				}
				p := b.preds[i]
				g.nvals++
				w := &value{op: oLow, rep: repInt, id: g.nvals, args: []*value{x}, lo: x.lo, hi: x.hi, block: p, fr: v.fr, pc: v.pc, exact: true, keep: true}
				p.ins = slices.Insert(p.ins, len(p.ins)-1, w)
				v.args[i] = w
			}
		}
	}
}

func (v *value) isExact() bool {
	if v.narrow {
		return false
	}
	if v.lo >= 0 || !v.fits32() {
		// (what has 32 bits and is not negative is right in any case)
		return true
	}
	switch v.op {
	case oInt, oLoad32S, oNeg, oAbs, oMin, oMax:
		return true
	case oLow:
		return !v.args[0].plain().narrow
	case oAdd, oSub, oMul:
		return v.state != nil || v.args[0].whole() && v.args[1].whole()
	case oPhi:
		for _, a := range v.args {
			if !a.whole() {
				return false
			}
		}
		return true
	}
	return false
}

// whole says that v's register has all of v, which may be known to be more
// than where it comes from.
func (v *value) whole() bool { return v.lo >= 0 && !v.plain().narrow || v.plain().exact }
