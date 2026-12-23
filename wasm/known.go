//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import "slices"

// What compiled code knows of the slots, for it to leave out checks: that
// the memory has the bytes at an address in a slot, as an access before
// found, since a memory never shrinks. A slot that is written is not known
// any more; where branches join, what is known on all ways is; and at the
// head of a loop, what was before it of the slots that the loop leaves
// alone.

// A fact says that the memory has the first end bytes from the address in
// slot s on (of an address that is constant: end bytes in all).
type fact struct {
	s   uint32
	end uint64
}

// maxFacts is the most that are known at a time: the last ones.
const maxFacts = 8

type facts struct {
	n    int
	next int
	f    [maxFacts]fact
}

func (k *facts) find(s uint32) *fact {
	for i := range k.f[:k.n] {
		if k.f[i].s == s {
			return &k.f[i]
		}
	}
	return nil
}

func (k *facts) add(s uint32, end uint64) {
	if k.n < maxFacts {
		k.f[k.n] = fact{s, end}
		k.n++
		return
	}
	k.f[k.next] = fact{s, end}
	k.next = (k.next + 1) % maxFacts
}

func (k *facts) keep(f func(f *fact) bool) {
	n := 0
	for i := range k.f[:k.n] {
		if x := k.f[i]; f(&x) {
			k.f[n] = x
			n++
		}
	}
	k.n, k.next = n, 0
}

// knowing is the state of a function's generation.
type knowing struct {
	facts
	least uint64  // how many bytes the memory has at least
	inAt  []int32 // the index in in of what is known at each block's start, or -1
	in    []facts
}

func (r *regs) beginKnowing(m *Module) {
	k := &r.known
	k.n, k.next, k.least = 0, 0, 0
	if len(m.mems) > 0 {
		k.least = m.mems[0].Min * pageSize
	}
	k.in = k.in[:0]
	k.inAt = filled(k.inAt, len(r.blocks), -1)
}

// knows says whether an access of the bytes before end from the address in
// slot s on needs no check, and records that it is checked if not.
func (r *regs) knows(fc *funcCode, s uint32, end uint64) bool {
	k := &r.known
	if s == fc.zero && end <= k.least {
		return true
	}
	if f := k.find(s); f != nil {
		if end <= f.end {
			return true
		}
		f.end = end
		return false
	}
	k.add(s, end)
	return false
}

// learn does for what is known what instruction in, whose operands are
// accs, changes of the slots.
func (r *regs) learn(in *instr, accs []access) {
	k := &r.known
	if k.n == 0 {
		return
	}
	var f fact
	switch in.op {
	case opCopy:
		if b := k.find(in.b); b != nil {
			f = fact{in.a, b.end}
		}
	case opImm + 0x6a: // i32.add: within what is known the sum does not wrap
		if b := k.find(in.b); b != nil && uint64(uint32(in.imm)) < b.end {
			f = fact{in.a, b.end - uint64(uint32(in.imm))}
		}
	}
	for _, a := range accs {
		if a.how&hDef != 0 && k.find(a.s) != nil {
			k.keep(func(f *fact) bool { return f.s != a.s })
		}
	}
	if f.end != 0 {
		k.add(f.s, f.end)
	}
}

// knownAt finds what is known at the start of block b, instruction pc.
func (r *regs) knownAt(fc *funcCode, b, pc int) {
	k := &r.known
	falls := b == 0 || r.blocks[b-1].falls
	if !falls || r.marks[pc]&mCatch != 0 {
		k.n = 0
	}
	if i := k.inAt[b]; i >= 0 && r.marks[pc]&mCatch == 0 {
		if in := &k.in[i]; falls {
			k.meet(in)
		} else {
			k.facts = *in
		}
	}
	if r.marks[pc]&mLoop != 0 && k.n > 0 {
		k.keep(func(f *fact) bool { return f.s == fc.zero || r.unchanged(f.s, pc) })
	}
}

// meet leaves what in knows too.
func (k *facts) meet(in *facts) {
	k.keep(func(f *fact) bool {
		o := in.find(f.s)
		if o == nil {
			return false
		}
		f.end = min(f.end, o.end)
		return true
	})
}

// unchanged says whether a slot that is in a register is not written in the
// loop that begins at instruction pc.
func (r *regs) unchanged(s uint32, pc int) bool {
	p := r.rd[s]
	return p != nowhere && r.ivs[r.root(r.now[p&63].iv)].def < int32(pc)
}

// know records what is known at a branch to instruction to.
func (r *regs) know(to int) {
	if to <= r.pc || to >= len(r.blockAt)-1 {
		return
	}
	k := &r.known
	b := r.blockAt[to]
	if i := k.inAt[b]; i >= 0 {
		k.in[i].meet(&k.facts)
		return
	}
	k.inAt[b] = int32(len(k.in))
	k.in = append(slices.Grow(k.in, 1), k.facts)
}

// fuses says whether what instruction pc puts in slot a is only the
// condition of the next one, a branch or, with selects, a select, so that
// the code need not make a number of the flags.
func (r *regs) fuses(fc *funcCode, pc int, a uint32, selects bool) bool {
	if pc+1 >= len(fc.ins) || r.marks[pc+1]&(mTarget|mLeader) != 0 {
		return false
	}
	switch next := &fc.ins[pc+1]; next.op {
	case opBrIf, opBrIfNot:
		if next.b != a || r.catching(fc, next) {
			return false
		}
	case opSelect, opSelect2:
		if !selects || uint32(next.imm) != a || next.b == a || next.c == a {
			return false
		}
	default:
		return false
	}
	for i := r.startAt[pc]; i >= 0; i = r.ivs[i].begins {
		if iv := &r.ivs[i]; iv.s == a && iv.from == 2*uint32(pc)+1 {
			return iv.to == 2*uint32(pc)+2
		}
	}
	return false
}
