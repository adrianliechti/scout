package regexp

import "slices"

// The matcher is a backtracking virtual machine in the style of QuickJS's
// libregexp: the pattern tree is compiled into a flat program that runs
// with an explicit backtrack stack. Capture and register writes push undo
// records onto the same stack, so failing back to a choice point restores
// them. Matching allocates nothing once a Machine's buffers have grown.

type opcode uint8

const (
	opMatch     opcode = iota
	opChar             // c: code unit (never half of a pair in unicode mode)
	opCharCP           // c: code point (unicode mode: astral or surrogate)
	opString           // a: literal index
	opClass            // a: class index
	opAny              // fDotAll
	opSplit            // try a, then b
	opJmp              // a: target
	opMark             // a: register := pos
	opGroup            // a: group, b: mark register
	opBOL              // fMulti
	opEOL              // fMulti
	opFinalEnd         // end of input or before its last line terminator
	opWordB            // fNeg, fExtra
	opBackref          // a: backref list index; fICase
	opLook             // a: continuation pc; fNeg; body follows, ends with opLookEnd
	opLookEnd          //
	opRepInit          // a: counter register (a+1: iteration start)
	opRepCheck         // a: register, b: exit pc, c: min, d: max; fGreedy
	opRepBody          // a: register, c..d: groups to clear
	opRepEnd           // a: register, b: loop head, c: min
	opSimpleRep        // c: min, d: max; fGreedy, fPossessive; char test follows
)

const (
	fBack uint8 = 1 << iota
	fNeg
	fMulti
	fDotAll
	fGreedy
	fPossessive
	fExtra
	fICase

	fNonEmpty = fExtra // of opRepCheck: no iteration can be empty
)

type inst struct {
	op   opcode
	fl   uint8
	a, b int32
	c, d int32
}

// ---------------------------------------------------------------------------
// compiler

type compiler struct {
	unicode bool
	prog    []inst
	classes []*class
	lits    []lit
	brefs   [][]int
	nregs   int
	atStart bool // firstOf is about index 0
}

func (c *compiler) emit(in inst) int {
	c.prog = append(c.prog, in)
	return len(c.prog) - 1
}

func (c *compiler) reg(n int) int32 {
	r := c.nregs
	c.nregs += n
	return int32(r)
}

func dirFlag(back bool) uint8 {
	if back {
		return fBack
	}
	return 0
}

// classFor builds the class of a single-character node.
func (c *compiler) classFor(n *node, f Flags) *class {
	test := c.charTest(n, f)
	hiNone := false
	switch {
	case n.kind == nChar && !f.IgnoreCase:
		hiNone = n.c < 256
	case n.kind == nSet && !f.IgnoreCase:
		hiNone = true
		for _, r := range n.set.ranges {
			if r.hi >= 256 {
				hiNone = false
			}
		}
	}
	cl := newClass(test, hiNone)
	cl.high, cl.highKnown = c.highRanges(n, f, hiNone)
	return cl
}

// highRanges returns the ranges of what n matches from 256 on.
func (c *compiler) highRanges(n *node, f Flags, none bool) ([]rng, bool) {
	ascii := func(set *charSet) bool {
		return !slices.ContainsFunc(set.ranges, func(r rng) bool { return r.hi >= 128 })
	}
	all := []rng{{256, 0x10ffff}}
	switch {
	case none:
		return nil, true
	case n.kind == nAny && f.DotAll:
		return all, true
	case n.kind == nAny:
		return []rng{{256, 0x2027}, {0x202a, 0x10ffff}}, true
	case !f.IgnoreCase:
		var rs []rng
		for _, r := range c.rangesOf(n, f) {
			if r.hi >= 256 {
				rs = append(rs, rng{max(r.lo, 256), r.hi})
			}
		}
		return rs, true
	case c.unicode:
		return nil, false
	case n.kind == nChar:
		return nil, n.c < 128 // (nothing else has the upper case of these)
	case n.set.not != nil:
		return all, len(n.set.not.strs) == 0 && n.set.not.not == nil && ascii(n.set.not)
	}
	return nil, ascii(n.set)
}

// isSimpleChar reports whether n matches exactly one character.
func isSimpleChar(n *node) bool {
	return n.kind == nChar || n.kind == nAny || (n.kind == nSet && len(n.set.strs) == 0)
}

// genChar emits a single-character test.
func (c *compiler) genChar(n *node, f Flags, back bool) {
	fl := dirFlag(back)
	switch n.kind {
	case nAny:
		if f.DotAll {
			fl |= fDotAll
		}
		c.emit(inst{op: opAny, fl: fl})
		return
	case nChar:
		if !f.IgnoreCase {
			ch := n.c
			if ch < 0x10000 && !(c.unicode && ch >= 0xd800 && ch <= 0xdfff) {
				c.emit(inst{op: opChar, fl: fl, c: int32(ch)})
			} else {
				c.emit(inst{op: opCharCP, fl: fl, c: int32(ch)})
			}
			return
		}
	}
	c.classes = append(c.classes, c.classFor(n, f))
	c.emit(inst{op: opClass, fl: fl, a: int32(len(c.classes) - 1)})
}

// literalUnit reports whether n is a case-sensitive character that can be
// merged into a literal string.
func (c *compiler) literalUnit(n *node, f Flags) bool {
	return n.kind == nChar && !f.IgnoreCase && n.c < 0x10000 && !(c.unicode && n.c >= 0xd800 && n.c <= 0xdfff)
}

func (c *compiler) gen(n *node, f Flags, back bool) { c.genF(n, f, back, nil) }

// genF emits n; follow is the node matched right after n (when known), for
// auto-possessive repeats.
func (c *compiler) genF(n *node, f Flags, back bool, follow *node) {
	switch n.kind {
	case nEmpty:
	case nChar, nAny:
		c.genChar(n, f, back)
	case nSet:
		if len(n.set.strs) == 0 {
			c.genChar(n, f, back)
			return
		}
		// v-mode class with strings: longest strings first, then the
		// single characters
		var alts []*node
		for _, s := range n.set.strs {
			seq := &node{kind: nSeq}
			for _, r := range s {
				seq.subs = append(seq.subs, &node{kind: nChar, c: r})
			}
			alts = append(alts, seq)
		}
		if len(n.set.ranges) > 0 {
			alts = append(alts, &node{kind: nSet, set: &charSet{ranges: n.set.ranges}})
		}
		if len(alts) == 0 {
			c.emit(inst{op: opClass, a: c.emptyClass()})
			return
		}
		c.gen(&node{kind: nAlt, subs: alts}, f, back)
	case nSeq:
		c.genSeq(n.subs, f, back, follow)
	case nAlt:
		var jumps []int
		for i, s := range n.subs {
			if i < len(n.subs)-1 {
				split := c.emit(inst{op: opSplit})
				c.prog[split].a = int32(len(c.prog))
				c.genF(s, f, back, follow)
				jumps = append(jumps, c.emit(inst{op: opJmp}))
				c.prog[split].b = int32(len(c.prog))
			} else {
				c.genF(s, f, back, follow)
			}
		}
		for _, j := range jumps {
			c.prog[j].a = int32(len(c.prog))
		}
	case nGroup:
		r := c.reg(1)
		c.emit(inst{op: opMark, a: r})
		c.genF(n.subs[0], f, back, follow)
		c.emit(inst{op: opGroup, fl: dirFlag(back), a: int32(n.idx), b: r})
	case nBackref:
		idxs := n.names
		if idxs == nil {
			idxs = []int{n.idx}
		}
		c.brefs = append(c.brefs, idxs)
		fl := dirFlag(back)
		if f.IgnoreCase {
			fl |= fICase
		}
		c.emit(inst{op: opBackref, fl: fl, a: int32(len(c.brefs) - 1)})
	case nStartInput:
		c.emit(inst{op: opBOL})
	case nEndInput:
		c.emit(inst{op: opEOL})
	case nFinalEnd:
		c.emit(inst{op: opFinalEnd})
	case nBOL, nEOL:
		op := opBOL
		if n.kind == nEOL {
			op = opEOL
		}
		var fl uint8
		if f.Multiline {
			fl = fMulti
		}
		c.emit(inst{op: op, fl: fl})
	case nWordB, nNotWordB:
		var fl uint8
		if n.kind == nNotWordB {
			fl |= fNeg
		}
		if c.unicode && f.IgnoreCase {
			fl |= fExtra
		}
		c.emit(inst{op: opWordB, fl: fl})
	case nLook:
		var fl uint8
		if n.neg {
			fl = fNeg
		}
		at := c.emit(inst{op: opLook, fl: fl})
		c.gen(n.subs[0], f, n.behind)
		c.emit(inst{op: opLookEnd})
		c.prog[at].a = int32(len(c.prog))
	case nRepeat:
		c.genRepeat(n, f, back, follow)
	case nMods:
		nf := modFlags(n, f)
		if nf.IgnoreCase != f.IgnoreCase {
			follow = nil
		}
		c.genF(n.subs[0], nf, back, follow)
	default:
		panic("regexp: unknown node")
	}
}

func (c *compiler) emptyClass() int32 {
	c.classes = append(c.classes, &class{hiNone: true, test: func(rune) bool { return false }})
	return int32(len(c.classes) - 1)
}

// genSeq emits a sequence, merging runs of literal characters into string
// comparisons and passing each repeat its follower (for auto-possessive
// quantifiers).
func (c *compiler) genSeq(subs []*node, f Flags, back bool, follow *node) {
	type item struct {
		n   *node
		lit []uint16
	}
	var items []item
	for i := 0; i < len(subs); {
		if c.literalUnit(subs[i], f) {
			j := i
			var u []uint16
			for j < len(subs) && c.literalUnit(subs[j], f) {
				u = append(u, uint16(subs[j].c))
				j++
			}
			if len(u) >= 2 {
				items = append(items, item{lit: u})
				i = j
				continue
			}
		}
		items = append(items, item{n: subs[i]})
		i++
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
		if back {
			order[i] = len(items) - 1 - i
		}
	}
	for _, i := range order {
		it := items[i]
		if it.lit != nil {
			c.lits = append(c.lits, makeLit(it.lit))
			c.emit(inst{op: opString, fl: dirFlag(back), a: int32(len(c.lits) - 1)})
			continue
		}
		var next *node
		if !back {
			next = follow
			if i+1 < len(items) {
				if items[i+1].lit != nil {
					next = &node{kind: nChar, c: rune(items[i+1].lit[0])}
				} else {
					next = firstNode(items[i+1].n)
				}
			}
		}
		c.genF(it.n, f, back, next)
	}
}

func (c *compiler) genRepeat(n *node, f Flags, back bool, follow *node) {
	atom := n.subs[0]
	min, max := n.min, n.max
	if max == 0 {
		return
	}
	if min == 1 && max == 1 {
		c.genF(atom, f, back, follow)
		return
	}
	if isSimpleChar(atom) && n.glast <= n.gfirst {
		fl := dirFlag(back)
		if n.greedy {
			fl |= fGreedy
			if !back && c.possessive(atom, f, follow) {
				fl |= fPossessive
			}
		}
		c.emit(inst{op: opSimpleRep, fl: fl, c: int32(min), d: int32(max)})
		c.genChar(atom, f, back)
		return
	}
	r := c.reg(2)
	c.emit(inst{op: opRepInit, a: r})
	var fl uint8
	if n.greedy {
		fl = fGreedy
	}
	if !canBeEmpty(atom) {
		fl |= fNonEmpty
	}
	head := c.emit(inst{op: opRepCheck, fl: fl, a: r, c: int32(min), d: int32(max)})
	gf, gl := n.gfirst, n.glast
	if gl < gf {
		gl = gf
	}
	c.emit(inst{op: opRepBody, a: r, c: int32(gf), d: int32(gl)})
	c.gen(atom, f, back)
	c.emit(inst{op: opRepEnd, a: r, b: int32(head), c: int32(min)})
	c.prog[head].b = int32(len(c.prog))
}

// canBeEmpty says whether n may match the empty string.
func canBeEmpty(n *node) bool {
	switch n.kind {
	case nChar, nAny:
		return false
	case nSet:
		return len(n.set.strs) > 0
	case nSeq:
		return !slices.ContainsFunc(n.subs, func(s *node) bool { return !canBeEmpty(s) })
	case nAlt:
		return slices.ContainsFunc(n.subs, canBeEmpty)
	case nGroup, nMods:
		return canBeEmpty(n.subs[0])
	case nRepeat:
		return n.min == 0 || canBeEmpty(n.subs[0])
	}
	return true
}

// possessive reports whether a greedy repeat of the single-character atom
// never needs to give back characters: the node that follows can never
// match where the atom matched (or is an end anchor the shorter match
// cannot satisfy).
func (c *compiler) possessive(atom *node, f Flags, follow *node) bool {
	if follow == nil || f.IgnoreCase {
		return false
	}
	switch follow.kind {
	case nEOL, nEndInput:
		if follow.kind == nEndInput || !f.Multiline {
			return true
		}
		as := c.rangesOf(atom, f)
		return as != nil && disjoint(as, []rng{{'\n', '\n'}, {'\r', '\r'}, {0x2028, 0x2029}})
	case nChar, nSet:
		if follow.kind == nSet && len(follow.set.strs) > 0 {
			return false
		}
	case nRepeat:
		if follow.min == 0 || !isSimpleChar(follow.subs[0]) {
			return false
		}
		follow = follow.subs[0]
	default:
		return false
	}
	as, bs := c.rangesOf(atom, f), c.rangesOf(follow, f)
	return as != nil && bs != nil && disjoint(as, bs)
}

// rangesOf returns the code point ranges of a case-sensitive single
// character node (nil if unknown).
func (c *compiler) rangesOf(n *node, f Flags) []rng {
	switch n.kind {
	case nChar:
		return []rng{{n.c, n.c}}
	case nSet:
		if len(n.set.strs) == 0 {
			return n.set.ranges
		}
	case nAny:
		if f.DotAll {
			return []rng{{0, 0x10ffff}}
		}
		return []rng{{0, 9}, {11, 12}, {14, 0x2027}, {0x202a, 0x10ffff}}
	}
	return nil
}

func disjoint(a, b []rng) bool {
	for _, x := range a {
		for _, y := range b {
			if x.lo <= y.hi && y.lo <= x.hi {
				return false
			}
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// machine

// bt is a backtrack stack entry.
type bt struct {
	pos  int32
	pc   int32
	a    int32
	kind uint8
}

const (
	btChoice uint8 = iota // resume at pc, pos
	btCap                 // undo: caps[a] = pos
	btReg                 // undo: regs[a] = pos
	btGreedy              // simple greedy repeat at pc: give back one char (a: floor)
	btLazy                // simple lazy repeat at pc: take one more char (a: count)
)

// Machine holds the state of a match. A Machine may be reused for any
// number of matches (of any Regexp) but not concurrently.
type Machine struct {
	re      *Regexp
	prog    []inst
	s       string
	u       []uint16
	wide    bool
	unicode bool
	n       int
	caps    []int
	regs    []int
	stack   []bt
	end     int
	steps   int
	check   func()
	// found is where the last literal was that contains looked for
	found struct {
		l     *lit
		s     uintptr
		n, at int
	}
	native nativeState
	// Interpret has nothing compiled to machine code from now on.
	Interpret bool
}

func (m *Machine) setInput(re *Regexp, s string, u []uint16, check func()) {
	m.re, m.prog, m.check = re, re.prog, check
	m.unicode = re.unicode
	if u != nil {
		m.u, m.wide, m.n = u, true, len(u)
	} else {
		m.s, m.wide, m.n = s, false, len(s)
	}
	nc := 2 * (re.ngroups + 1)
	if cap(m.caps) < nc {
		m.caps = make([]int, nc)
	}
	m.caps = m.caps[:nc]
	for i := range m.caps {
		m.caps[i] = -1
	}
	if cap(m.regs) < re.nregs {
		m.regs = make([]int, re.nregs)
	}
	m.regs = m.regs[:re.nregs]
}

// release drops references to the input.
func (m *Machine) release() {
	m.s, m.u, m.check = "", nil, nil
	if cap(m.stack) > 1<<16 {
		m.stack = nil
	}
}

func (m *Machine) at(i int) uint16 {
	if m.wide {
		return m.u[i]
	}
	return uint16(m.s[i])
}

// fwd reads the character at pos.
func (m *Machine) fwd(pos int) (rune, int) {
	if pos >= m.n {
		return -1, 0
	}
	if !m.wide {
		return rune(m.s[pos]), 1
	}
	c := m.u[pos]
	if m.unicode && isHigh(c) && pos+1 < m.n && isLow(m.u[pos+1]) {
		return 0x10000 + (rune(c)-0xd800)<<10 + rune(m.u[pos+1]-0xdc00), 2
	}
	return rune(c), 1
}

// bwd reads the character before pos.
func (m *Machine) bwd(pos int) (rune, int) {
	if pos <= 0 {
		return -1, 0
	}
	if !m.wide {
		return rune(m.s[pos-1]), 1
	}
	c := m.u[pos-1]
	if m.unicode && isLow(c) && pos-2 >= 0 && isHigh(m.u[pos-2]) {
		return 0x10000 + (rune(m.u[pos-2])-0xd800)<<10 + rune(c-0xdc00), 2
	}
	return rune(c), 1
}

// step runs the single-character test in at pos and returns the new
// position, or -1.
func (m *Machine) step(in *inst, pos int) int {
	var ch rune
	var w int
	back := in.fl&fBack != 0
	if back {
		ch, w = m.bwd(pos)
	} else {
		ch, w = m.fwd(pos)
	}
	if w == 0 {
		return -1
	}
	switch in.op {
	case opChar, opCharCP:
		if ch != rune(in.c) {
			return -1
		}
	case opClass:
		if !m.re.classes[in.a].has(ch) {
			return -1
		}
	case opAny:
		if in.fl&fDotAll == 0 && (ch == '\n' || ch == '\r' || ch == 0x2028 || ch == 0x2029) {
			return -1
		}
	}
	if back {
		return pos - w
	}
	return pos + w
}

func (m *Machine) push(e bt) { m.stack = append(m.stack, e) }

func (m *Machine) setCap(i, v int) {
	m.stack = append(m.stack, bt{kind: btCap, a: int32(i), pos: int32(m.caps[i])})
	m.caps[i] = v
}

func (m *Machine) setReg(i int32, v int) {
	m.stack = append(m.stack, bt{kind: btReg, a: i, pos: int32(m.regs[i])})
	m.regs[i] = v
}

func (m *Machine) isWord(i int, extra bool) bool {
	if i < 0 || i >= m.n {
		return false
	}
	ch := m.at(i)
	if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' {
		return true
	}
	return extra && (ch == 0x17f || ch == 0x212a)
}

// run executes the program from pc at pos until opMatch / opLookEnd
// (true; m.end is the final position) or until every alternative pushed
// since the call has failed (false, with the stack back at its height on
// entry).
func (m *Machine) run(pc, pos int) bool {
	base := len(m.stack)
	prog := m.prog
	for {
		in := &prog[pc]
		switch in.op {
		case opMatch, opLookEnd:
			m.end = pos
			return true
		case opChar:
			if in.fl&fBack == 0 {
				if pos < m.n && m.at(pos) == uint16(in.c) {
					pos++
					pc++
					continue
				}
			} else if pos > 0 && m.at(pos-1) == uint16(in.c) {
				pos--
				pc++
				continue
			}
		case opClass:
			if in.fl&fBack == 0 && !m.wide {
				if pos < m.n {
					c := m.s[pos]
					if m.re.classes[in.a].lo[c>>6]&(1<<(c&63)) != 0 {
						pos++
						pc++
						continue
					}
				}
			} else if np := m.step(in, pos); np >= 0 {
				pos = np
				pc++
				continue
			}
		case opCharCP, opAny:
			if np := m.step(in, pos); np >= 0 {
				pos = np
				pc++
				continue
			}
		case opString:
			l := &m.re.lits[in.a]
			k := len(l.u)
			if in.fl&fBack == 0 {
				if pos+k <= m.n && m.litAt(l, pos) {
					pos += k
					pc++
					continue
				}
			} else if pos-k >= 0 && m.litAt(l, pos-k) {
				pos -= k
				pc++
				continue
			}
		case opSplit:
			m.push(bt{kind: btChoice, pc: in.b, pos: int32(pos)})
			pc = int(in.a)
			continue
		case opJmp:
			pc = int(in.a)
			continue
		case opMark:
			m.setReg(in.a, pos)
			pc++
			continue
		case opGroup:
			i := int(in.a)
			start := m.regs[in.b]
			if in.fl&fBack == 0 {
				m.setCap(2*i, start)
				m.setCap(2*i+1, pos)
			} else {
				m.setCap(2*i, pos)
				m.setCap(2*i+1, start)
			}
			pc++
			continue
		case opBOL:
			if pos == 0 || (in.fl&fMulti != 0 && isLineTerm(m.at(pos-1))) {
				pc++
				continue
			}
		case opEOL:
			if pos == m.n || (in.fl&fMulti != 0 && isLineTerm(m.at(pos))) {
				pc++
				continue
			}
		case opFinalEnd:
			if pos == m.n || pos == m.n-1 && isLineTerm(m.at(pos)) ||
				pos == m.n-2 && m.at(pos) == '\r' && m.at(pos+1) == '\n' {
				pc++
				continue
			}
		case opWordB:
			extra := in.fl&fExtra != 0
			a := m.isWord(pos-1, extra)
			b := m.isWord(pos, extra)
			if (a != b) == (in.fl&fNeg == 0) {
				pc++
				continue
			}
		case opBackref:
			if np := m.backref(in, pos); np >= 0 {
				pos = np
				pc++
				continue
			}
		case opLook:
			h := len(m.stack)
			ok := m.run(pc+1, pos)
			if in.fl&fNeg != 0 {
				if ok {
					m.unwind(h)
				} else {
					pc = int(in.a)
					continue
				}
			} else if ok {
				// lookarounds are atomic: drop their choice points but
				// keep the undo records of their captures
				j := h
				for _, e := range m.stack[h:] {
					if e.kind == btCap || e.kind == btReg {
						m.stack[j] = e
						j++
					}
				}
				m.stack = m.stack[:j]
				pc = int(in.a)
				continue
			}
		case opRepInit:
			m.setReg(in.a, 0)
			pc++
			continue
		case opRepCheck:
			cnt := m.regs[in.a]
			if in.d >= 0 && cnt >= int(in.d) {
				pc = int(in.b)
				continue
			}
			if cnt < int(in.c) {
				pc++
				continue
			}
			if in.fl&fGreedy != 0 {
				m.push(bt{kind: btChoice, pc: in.b, pos: int32(pos)})
				pc++
			} else {
				m.push(bt{kind: btChoice, pc: int32(pc + 1), pos: int32(pos)})
				pc = int(in.b)
			}
			continue
		case opRepBody:
			m.setReg(in.a+1, pos)
			for i := 2 * int(in.c); i < 2*int(in.d); i++ {
				if m.caps[i] >= 0 {
					m.setCap(i, -1)
				}
			}
			pc++
			continue
		case opRepEnd:
			cnt := m.regs[in.a]
			if pos == m.regs[in.a+1] && cnt >= int(in.c) {
				break // empty iteration: fail
			}
			m.setReg(in.a, cnt+1)
			pc = int(in.b)
			continue
		case opSimpleRep:
			if np, ok := m.simpleRep(pc, pos); ok {
				pos = np
				pc += 2
				continue
			}
		}
		// failure: backtrack
		var ok bool
		if pc, pos, ok = m.backtrack(base); !ok {
			return false
		}
	}
}

func (m *Machine) litAt(l *lit, pos int) bool {
	if !m.wide {
		return l.ascii && m.s[pos:pos+len(l.s)] == l.s
	}
	for i, c := range l.u {
		if m.u[pos+i] != c {
			return false
		}
	}
	return true
}

// unwind pops the stack down to height h, applying undo records.
func (m *Machine) unwind(h int) {
	for len(m.stack) > h {
		e := m.stack[len(m.stack)-1]
		m.stack = m.stack[:len(m.stack)-1]
		switch e.kind {
		case btCap:
			m.caps[e.a] = int(e.pos)
		case btReg:
			m.regs[e.a] = int(e.pos)
		}
	}
}

// backtrack resumes at the most recent choice point above base.
func (m *Machine) backtrack(base int) (pc, pos int, ok bool) {
	m.steps++
	if m.steps&0x3fff == 0 && m.check != nil {
		m.check()
	}
	for len(m.stack) > base {
		e := m.stack[len(m.stack)-1]
		m.stack = m.stack[:len(m.stack)-1]
		switch e.kind {
		case btCap:
			m.caps[e.a] = int(e.pos)
		case btReg:
			m.regs[e.a] = int(e.pos)
		case btChoice:
			return int(e.pc), int(e.pos), true
		case btGreedy:
			// give back one character
			in := &m.prog[e.pc]
			p, floor := int(e.pos), int(e.a)
			var np int
			if in.fl&fBack == 0 {
				_, w := m.bwd(p)
				if p-w < floor {
					w = p - floor
				}
				np = p - w
				if np > floor {
					m.push(bt{kind: btGreedy, pc: e.pc, pos: int32(np), a: e.a})
				}
			} else {
				_, w := m.fwd(p)
				if p+w > floor {
					w = floor - p
				}
				np = p + w
				if np < floor {
					m.push(bt{kind: btGreedy, pc: e.pc, pos: int32(np), a: e.a})
				}
			}
			return int(e.pc) + 2, np, true
		case btLazy:
			// take one more character
			in := &m.prog[e.pc]
			cnt := int(e.a)
			if in.d >= 0 && cnt >= int(in.d) {
				continue
			}
			np := m.step(&m.prog[e.pc+1], int(e.pos))
			if np < 0 {
				continue
			}
			cnt++
			if in.d < 0 || cnt < int(in.d) {
				m.push(bt{kind: btLazy, pc: e.pc, pos: int32(np), a: int32(cnt)})
			}
			return int(e.pc) + 2, np, true
		}
	}
	return 0, 0, false
}

// simpleRep runs a repeat of a single-character test.
func (m *Machine) simpleRep(pc, pos int) (int, bool) {
	in := &m.prog[pc]
	t := &m.prog[pc+1]
	min, max := int(in.c), int(in.d)
	if in.fl&fGreedy == 0 {
		p := pos
		for i := 0; i < min; i++ {
			if p = m.step(t, p); p < 0 {
				return 0, false
			}
		}
		if max < 0 || min < max {
			m.push(bt{kind: btLazy, pc: int32(pc), pos: int32(p), a: int32(min)})
		}
		return p, true
	}
	p := pos
	cnt := 0
	floor := pos
	if t.op == opClass && t.fl&fBack == 0 && !m.wide {
		// ASCII fast path
		lo := &m.re.classes[t.a].lo
		s := m.s
		limit := m.n
		if max >= 0 && pos+max < limit {
			limit = pos + max
		}
		for p < limit {
			c := s[p]
			if lo[c>>6]&(1<<(c&63)) == 0 {
				break
			}
			p++
		}
		cnt = p - pos
		if cnt < min {
			return 0, false
		}
		floor = pos + min
	} else {
		for max < 0 || cnt < max {
			np := m.step(t, p)
			if np < 0 {
				break
			}
			p = np
			cnt++
			if cnt == min {
				floor = p
			}
		}
		if cnt < min {
			return 0, false
		}
	}
	if cnt > min && in.fl&fPossessive == 0 {
		m.push(bt{kind: btGreedy, pc: int32(pc), pos: int32(p), a: int32(floor)})
	}
	return p, true
}

// backref matches a backreference at pos.
func (m *Machine) backref(in *inst, pos int) int {
	st, en := -1, -1
	for _, i := range m.re.brefs[in.a] {
		if m.caps[2*i] >= 0 && m.caps[2*i+1] >= 0 {
			st, en = m.caps[2*i], m.caps[2*i+1]
			break
		}
	}
	if st < 0 {
		return pos
	}
	l := en - st
	back := in.fl&fBack != 0
	from := pos
	if back {
		if pos-l < 0 {
			return -1
		}
		from = pos - l
	} else if pos+l > m.n {
		return -1
	}
	icase := in.fl&fICase != 0
	if m.wide && m.unicode {
		// A backreference may not consume half of a surrogate pair,
		// including when matching backwards in a lookbehind.
		end := from + l
		if back {
			end = from
		}
		if end > 0 && end < m.n && isHigh(m.u[end-1]) && isLow(m.u[end]) {
			return -1
		}
		for i := 0; i < l; {
			a, na := m.fwd(st + i)
			b, nb := m.fwd(from + i)
			if na != nb || a != b && (!icase || canonicalize(a, true) != canonicalize(b, true)) {
				return -1
			}
			i += na
		}
	} else {
		for i := 0; i < l; i++ {
			a, b := m.at(st+i), m.at(from+i)
			if a == b {
				continue
			}
			if !icase || canonicalize(rune(a), m.unicode) != canonicalize(rune(b), m.unicode) {
				return -1
			}
		}
	}
	if back {
		return pos - l
	}
	return pos + l
}

// firstNode returns the node that must match first in n, looking through
// groups and sequences (nil when not a single node).
func firstNode(n *node) *node {
	for {
		switch n.kind {
		case nGroup:
			n = n.subs[0]
		case nSeq:
			if len(n.subs) == 0 {
				return nil
			}
			n = n.subs[0]
		default:
			return n
		}
	}
}
