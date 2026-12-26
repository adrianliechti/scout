package regexp

import (
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unsafe"
)

// Regexp is a compiled ECMAScript regular expression. It does not change and
// may be used concurrently (each match uses its own Machine).
type Regexp struct {
	ngroups int
	names   []string
	flags   Flags
	unicode bool

	// The rest is made of the pattern when it is first used (generate): a
	// script has many regular expressions that never run, such as those that
	// tell the browsers from each other.
	pattern *node
	once    sync.Once

	prog    []inst
	classes []*class
	lits    []lit
	brefs   [][]int
	nregs   int

	// prefilters (see candidate)
	prefix   lit       // literal every match starts with (may be empty)
	first    firstInfo // possible first code units of a match at index > 0
	useFirst bool
	anchored bool       // only index 0 can match
	begin    firstInfo  // possible first code units of a match at index 0
	ahead    *lookahead // more of what a match at index > 0 starts with
	required lit        // literal every match contains (may be empty)

	code [2]code // for ASCII inputs, and others
}

// code is the machine code of a Regexp, if it has been used often enough.
type code struct {
	native atomic.Pointer[native]
	uses   atomic.Int32 // -1: it cannot be compiled
}

// CompileAfter is how often a regular expression is used before it is
// compiled to machine code (-1: none is). A use with a long input counts as
// many.
var CompileAfter int32 = 50

// nativeCode returns the machine code of re when it is to be used for an
// input of n characters.
func (re *Regexp) nativeCode(n int, wide bool) *native {
	c := &re.code[0]
	if wide {
		c = &re.code[1]
	}
	if code := c.native.Load(); code != nil {
		return code
	}
	if CompileAfter < 0 || c.uses.Load() < 0 {
		return nil
	}
	if c.uses.Add(int32(1+min(n, 1<<16)/64)) <= CompileAfter {
		return nil
	}
	code := compileNative(re, wide)
	if code == nil {
		c.uses.Store(-1)
		return nil
	}
	c.native.Store(code)
	return code
}

// A lookahead finds where a match may start by the code units that the first
// few of it can be: bit i of set[c] says that c can be the i-th. The start is
// where that holds for n of them in a row (this is how the Bitap algorithm
// finds strings).
type lookahead struct {
	set  [256]uint8
	high uint8 // set of code units >= 256
	n    int
}

func (l *lookahead) find(s string, i int) int {
	last, found := uint(1)<<(l.n-1), uint(0)
	for ; i < len(s); i++ {
		found = (found<<1 | 1) & uint(l.set[s[i]])
		if found&last != 0 {
			return i - l.n + 1
		}
	}
	return -1
}

func (l *lookahead) findWide(u []uint16, i int) int {
	last, found := uint(1)<<(l.n-1), uint(0)
	for ; i < len(u); i++ {
		set := l.high
		if c := u[i]; c < 256 {
			set = l.set[c]
		}
		found = (found<<1 | 1) & uint(set)
		if found&last != 0 {
			return i - l.n + 1
		}
	}
	return -1
}

// lookaheadOf returns the lookahead for n, nil if it would tell no more than
// the first code unit.
func (c *compiler) lookaheadOf(n *node, f Flags) *lookahead {
	starts, _, never := c.starts(n, f, 8)
	if never || len(starts) < 2 {
		return nil
	}
	l := &lookahead{n: len(starts)}
	for i, fi := range starts {
		for ch := range l.set {
			if fi.set[ch>>6]&(1<<(ch&63)) != 0 {
				l.set[ch] |= 1 << i
			}
		}
		if fi.high {
			l.high |= 1 << i
		}
	}
	return l
}

// starts returns what up to limit code units can be that a match of n at an
// index > 0 starts with. all says that it has no more, and never that there
// is no such match. (In unicode mode this is only for ASCII inputs, where no
// character has two units.)
func (c *compiler) starts(n *node, f Flags, limit int) (units []firstInfo, all, never bool) {
	switch n.kind {
	case nEmpty, nEOL, nEndInput, nFinalEnd, nWordB, nNotWordB, nLook:
		return nil, true, false
	case nBOL, nStartInput:
		return nil, true, n.kind == nStartInput || !f.Multiline
	case nAny:
		cl := newClass(c.charTest(n, f), false)
		return []firstInfo{{set: cl.lo, high: true}}, true, false
	case nChar, nSet:
		if n.kind == nSet && len(n.set.strs) > 0 {
			return nil, false, false
		}
		return []firstInfo{c.firstOf(n, f)}, true, false
	case nGroup:
		return c.starts(n.subs[0], f, limit)
	case nMods:
		return c.starts(n.subs[0], modFlags(n, f), limit)
	case nSeq:
		for _, s := range n.subs {
			more, all, never := c.starts(s, f, limit-len(units))
			if never {
				return nil, false, true
			}
			units = append(units, more...)
			if !all || len(units) >= limit {
				return units, false, false
			}
		}
		return units, true, false
	case nAlt:
		all, never = true, true
		for _, s := range n.subs {
			more, a, nv := c.starts(s, f, limit)
			if nv {
				continue
			}
			if never {
				units, all, never = more, a, false
				continue
			}
			all = all && a && len(more) == len(units)
			units = units[:min(len(units), len(more))]
			for i := range units {
				units[i].union(more[i])
			}
		}
		return units, all, never
	case nRepeat:
		if n.min == 0 {
			return nil, n.max == 0, false
		}
		for range n.min {
			more, all, never := c.starts(n.subs[0], f, limit-len(units))
			if never {
				return nil, false, true
			}
			units = append(units, more...)
			if !all || len(units) >= limit {
				return units, false, false
			}
			if len(more) == 0 {
				break
			}
		}
		return units, n.min == n.max, false
	}
	return nil, false, false
}

// NumGroups returns the number of capturing groups.
func (re *Regexp) NumGroups() int { return re.ngroups }

// GroupNames returns the group names indexed by group number (index 0 and
// unnamed groups are "").
func (re *Regexp) GroupNames() []string { return re.names }

// HasNamedGroups reports whether any group is named.
func (re *Regexp) HasNamedGroups() bool {
	for _, n := range re.names {
		if n != "" {
			return true
		}
	}
	return false
}

// Compile compiles a pattern (UTF-16 code units) with the given flags. It
// checks the pattern: the program that matches it is made when it is first
// used.
func Compile(pattern []uint16, flags string) (*Regexp, error) {
	f, err := ParseFlags(flags)
	if err != nil {
		return nil, err
	}
	n, p, err := parse(pattern, f)
	if err != nil {
		return nil, err
	}
	return &Regexp{pattern: n, ngroups: p.ngroups, names: p.names[:p.ngroups+1], flags: f, unicode: f.Unicode || f.UnicodeSets}, nil
}

// generate makes the program and the prefilters of the pattern.
func (re *Regexp) generate() {
	n, f := re.pattern, re.flags
	c := &compiler{unicode: re.unicode}
	c.gen(n, f, false)
	c.emit(inst{op: opMatch})
	re.prog, re.classes, re.lits, re.brefs, re.nregs = c.prog, c.classes, c.lits, c.brefs, c.nregs
	if !f.IgnoreCase {
		u, _ := c.literalPrefix(n)
		re.prefix = makeLit(u)
	}
	if len(re.prefix.u) == 0 {
		fi := c.firstOf(n, f)
		if !fi.any && !fi.null {
			re.first, re.useFirst = fi, true
			re.anchored = fi.set == [4]uint64{} && !fi.high
			c.atStart = true
			if re.begin = c.firstOf(n, f); re.begin.null {
				re.begin.any = true
			}
			c.atStart = false
			if !re.anchored {
				re.ahead = c.lookaheadOf(n, f)
			}
		}
		if !f.IgnoreCase {
			var best []uint16
			c.requiredLiteral(n, &best)
			re.required = makeLit(best)
		}
	}
	re.pattern = nil
}

// requiredLiteral finds the longest literal run that every match of n
// contains (outside lookarounds, alternations and optional parts).
func (c *compiler) requiredLiteral(n *node, best *[]uint16) {
	switch n.kind {
	case nSeq:
		var run []uint16
		flush := func() {
			if len(run) > len(*best) {
				*best = append([]uint16(nil), run...)
			}
			run = run[:0]
		}
		for _, s := range n.subs {
			if s.kind == nChar && s.c < 0x10000 && !(c.unicode && s.c >= 0xd800 && s.c <= 0xdfff) {
				run = append(run, uint16(s.c))
				continue
			}
			flush()
			c.requiredLiteral(s, best)
		}
		flush()
	case nChar:
		if len(*best) == 0 && n.c < 0x10000 && !(c.unicode && n.c >= 0xd800 && n.c <= 0xdfff) {
			*best = []uint16{uint16(n.c)}
		}
	case nGroup:
		c.requiredLiteral(n.subs[0], best)
	case nRepeat:
		if n.min >= 1 {
			c.requiredLiteral(n.subs[0], best)
		}
	}
}

// Match runs the matcher starting at index start (trying successive
// positions unless sticky). It returns the capture array (2*(n+1) ints,
// -1 for unmatched) or nil. check, if non-nil, is called periodically
// during matching (used for interrupts); it may panic to abort.
func (re *Regexp) Match(input []uint16, start int, sticky bool, check func()) []int {
	m := &Machine{}
	caps := m.Exec(re, "", input, start, sticky, check)
	if caps == nil {
		return nil
	}
	return append([]int(nil), caps...)
}

func isHigh(c uint16) bool { return c >= 0xd800 && c <= 0xdbff }
func isLow(c uint16) bool  { return c >= 0xdc00 && c <= 0xdfff }

// canonicalize implements §22.2.2.7.3 Canonicalize.
func canonicalize(c rune, unicodeMode bool) rune {
	if c < 128 {
		if c >= 'a' && c <= 'z' {
			return c - 32
		}
		if !unicodeMode {
			return c
		}
	}
	if unicodeMode {
		// simple case folding: use the smallest member of the case orbit
		// as the canonical representative
		m := c
		for f := unicode.SimpleFold(c); f != c; f = unicode.SimpleFold(f) {
			if f < m {
				m = f
			}
		}
		if m >= 'a' && m <= 'z' {
			m -= 32
		}
		return m
	}
	if c >= 0xd800 && c <= 0xdfff {
		return c
	}
	u := unicode.ToUpper(c)
	if u == c || upperSpecial[c] || c >= 128 && u < 128 {
		return c
	}
	return u
}

// characters whose full uppercase mapping is not a single code point
var upperSpecial = map[rune]bool{
	0xdf: true, 0x149: true, 0x1f0: true, 0x390: true, 0x3b0: true, 0x587: true, 0x1e96: true, 0x1e97: true,
	0x1e98: true, 0x1e99: true, 0x1e9a: true, 0xfb00: true, 0xfb01: true, 0xfb02: true, 0xfb03: true, 0xfb04: true,
	0xfb05: true, 0xfb06: true, 0xfb13: true, 0xfb14: true, 0xfb15: true, 0xfb16: true, 0xfb17: true,
}

func isLineTerm(c uint16) bool { return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029 }

// charTest returns a predicate for single-character atoms (used to build
// classes; the bitmap answers code points below 256).
func (c *compiler) charTest(n *node, f Flags) func(rune) bool {
	icase := f.IgnoreCase
	um := c.unicode
	switch n.kind {
	case nAny:
		if f.DotAll {
			return func(rune) bool { return true }
		}
		return func(ch rune) bool { return !(ch == '\n' || ch == '\r' || ch == 0x2028 || ch == 0x2029) }
	case nChar:
		want := n.c
		if !icase {
			return func(ch rune) bool { return ch == want }
		}
		cw := canonicalize(want, um)
		return func(ch rune) bool { return ch == want || canonicalize(ch, um) == cw }
	}
	set := n.set
	if !icase {
		return set.contains
	}
	if set.not != nil {
		listed := c.charTest(&node{kind: nSet, set: set.not}, f)
		return func(ch rune) bool { return !listed(ch) }
	}
	return func(ch rune) bool {
		if set.contains(ch) {
			return true
		}
		cc := canonicalize(ch, um)
		for f := unicode.SimpleFold(ch); f != ch; f = unicode.SimpleFold(f) {
			if canonicalize(f, um) == cc && set.contains(f) {
				return true
			}
		}
		if !um {
			// characters whose uppercase is ch
			if u := unicode.ToUpper(ch); u != ch && canonicalize(u, um) == cc && set.contains(u) {
				return true
			}
		}
		return false
	}
}

// ---------------------------------------------------------------------------
// classes and literals

// class is a compiled character class: a bitmap for code points below 256
// plus a predicate for the rest.
type class struct {
	lo   [4]uint64
	test func(rune) bool
	// hiNone: no code point >= 256 is a member
	hiNone bool
	// high are the ranges of members >= 256 (for compiling, if known)
	high      []rng
	highKnown bool
}

func (cl *class) has(c rune) bool {
	if c < 256 {
		return cl.lo[c>>6]&(1<<(uint(c)&63)) != 0
	}
	return !cl.hiNone && cl.test(c)
}

func newClass(test func(rune) bool, hiNone bool) *class {
	cl := &class{test: test, hiNone: hiNone}
	for c := rune(0); c < 256; c++ {
		if test(c) {
			cl.lo[c>>6] |= 1 << (uint(c) & 63)
		}
	}
	return cl
}

// lit is a literal string of code units.
type lit struct {
	u     []uint16
	s     string // the same as an ASCII string, when ascii
	ascii bool
}

func makeLit(u []uint16) lit {
	l := lit{u: u, ascii: true}
	b := make([]byte, len(u))
	for i, c := range u {
		if c >= 128 {
			l.ascii = false
			return l
		}
		b[i] = byte(c)
	}
	l.s = string(b)
	return l
}

// ---------------------------------------------------------------------------
// first-character analysis

// firstInfo describes the code units a match can start with.
type firstInfo struct {
	set  [4]uint64 // units < 256
	high bool      // some unit >= 256
	null bool      // may match the empty string
	any  bool      // unknown
}

func (a *firstInfo) union(b firstInfo) {
	for i := range a.set {
		a.set[i] |= b.set[i]
	}
	a.high = a.high || b.high
	a.any = a.any || b.any
}

func (c *compiler) firstOf(n *node, f Flags) firstInfo {
	switch n.kind {
	case nEmpty, nEOL, nEndInput, nFinalEnd, nWordB, nNotWordB, nLook:
		return firstInfo{null: true}
	case nBOL, nStartInput:
		if n.kind == nBOL && f.Multiline {
			return firstInfo{null: true}
		}
		// only matches at index 0, which Regexp.begin is for
		return firstInfo{null: c.atStart}
	case nChar, nSet:
		if n.kind == nSet && len(n.set.strs) > 0 {
			return firstInfo{any: true}
		}
		if n.kind == nChar && !f.IgnoreCase {
			var fi firstInfo
			if ch := n.c; ch < 256 {
				fi.set[ch>>6] |= 1 << (uint(ch) & 63)
			} else {
				fi.high = true
			}
			return fi
		}
		cl := c.classFor(n, f)
		return firstInfo{set: cl.lo, high: !cl.hiNone}
	case nAny:
		return firstInfo{any: true}
	case nSeq:
		var acc firstInfo
		for _, s := range n.subs {
			fi := c.firstOf(s, f)
			acc.union(fi)
			if !fi.null {
				return acc
			}
		}
		acc.null = true
		return acc
	case nAlt:
		var acc firstInfo
		for _, s := range n.subs {
			fi := c.firstOf(s, f)
			acc.union(fi)
			acc.null = acc.null || fi.null
		}
		return acc
	case nGroup:
		return c.firstOf(n.subs[0], f)
	case nMods:
		return c.firstOf(n.subs[0], modFlags(n, f))
	case nRepeat:
		if n.max == 0 {
			return firstInfo{null: true}
		}
		fi := c.firstOf(n.subs[0], f)
		if n.min == 0 {
			fi.null = true
		}
		return fi
	}
	return firstInfo{any: true}
}

// literalPrefix returns the literal code units every match starts with;
// complete reports that n matches exactly that literal.
func (c *compiler) literalPrefix(n *node) (u []uint16, complete bool) {
	switch n.kind {
	case nEmpty:
		return nil, true
	case nChar:
		if n.c < 0x10000 && !(c.unicode && n.c >= 0xd800 && n.c <= 0xdfff) {
			return []uint16{uint16(n.c)}, true
		}
		return nil, false
	case nGroup:
		return c.literalPrefix(n.subs[0])
	case nSeq:
		var out []uint16
		for _, s := range n.subs {
			p, comp := c.literalPrefix(s)
			out = append(out, p...)
			if !comp {
				return out, false
			}
		}
		return out, true
	case nRepeat:
		if n.min >= 1 {
			p, comp := c.literalPrefix(n.subs[0])
			return p, comp && n.min == 1 && n.max == 1
		}
	}
	return nil, false
}

func modFlags(n *node, f Flags) Flags {
	nf := f
	if n.addMods.IgnoreCase {
		nf.IgnoreCase = true
	}
	if n.addMods.Multiline {
		nf.Multiline = true
	}
	if n.addMods.DotAll {
		nf.DotAll = true
	}
	if n.remMods.IgnoreCase {
		nf.IgnoreCase = false
	}
	if n.remMods.Multiline {
		nf.Multiline = false
	}
	if n.remMods.DotAll {
		nf.DotAll = false
	}
	return nf
}

// ---------------------------------------------------------------------------
// search

// Exec matches re against the input starting at index start (trying
// successive positions unless sticky). The input is the ASCII string s
// when u is nil, else the UTF-16 code units u. It returns the capture
// array (2*(n+1) ints, -1 for unmatched), owned by m and valid until its
// next use, or nil. check, if non-nil, is called periodically (for
// interrupts) and may panic to abort.
func (m *Machine) Exec(re *Regexp, s string, u []uint16, start int, sticky bool, check func()) []int {
	re.once.Do(re.generate)
	if !m.Interpret {
		if c := re.nativeCode(len(s)+len(u), u != nil); c != nil {
			caps := m.execNative(re, c, s, u, start, sticky, check)
			m.releaseNative()
			return caps
		}
	}
	m.setInput(re, s, u, check)
	defer m.release()
	n := m.n
	if start == 0 && re.useFirst && !re.begin.any && !m.begins() {
		if sticky || re.anchored {
			return nil
		}
		start = 1
	}
	if l := &re.required; len(l.u) > 0 && start <= n && !sticky && !m.contains(l, start) {
		return nil
	}
	for i := start; i <= n; {
		if !sticky {
			if i = m.candidate(i); i < 0 {
				return nil
			}
		}
		m.stack = m.stack[:0]
		if m.run(0, i) {
			m.caps[0] = i
			m.caps[1] = m.end
			return m.caps
		}
		if sticky {
			return nil
		}
		if m.wide && re.unicode && i+1 < n && isHigh(m.u[i]) && isLow(m.u[i+1]) {
			i += 2
		} else {
			i++
		}
	}
	return nil
}

// begins says whether a match may start at index 0.
func (m *Machine) begins() bool {
	if m.n == 0 {
		return false
	}
	c := m.at(0)
	if c >= 256 {
		return m.re.begin.high
	}
	return m.re.begin.set[c>>6]&(1<<(c&63)) != 0
}

// candidate returns the next index >= i where a match may start, or -1.
func (m *Machine) candidate(i int) int {
	re := m.re
	n := m.n
	if p := &re.prefix; len(p.u) > 0 {
		if !m.wide {
			if !p.ascii {
				return -1
			}
			j := strings.Index(m.s[i:], p.s)
			if j < 0 {
				return -1
			}
			return i + j
		}
		u := m.u
		c0 := p.u[0]
	outer:
		for j := i; j+len(p.u) <= n; j++ {
			if u[j] != c0 {
				continue
			}
			for k := 1; k < len(p.u); k++ {
				if u[j+k] != p.u[k] {
					continue outer
				}
			}
			return j
		}
		return -1
	}
	if !re.useFirst || i == 0 {
		return i
	}
	if re.anchored {
		return -1
	}
	set := &re.first.set
	if l := re.ahead; l != nil {
		if !m.wide {
			return l.find(m.s, i)
		}
		if !re.unicode {
			return l.findWide(m.u, i)
		}
	}
	if !m.wide {
		s := m.s
		for ; i < n; i++ {
			c := s[i]
			if set[c>>6]&(1<<(c&63)) != 0 {
				return i
			}
		}
		return -1
	}
	high := re.first.high
	for j := i; j < n; j++ {
		c := m.u[j]
		if c < 256 {
			if set[c>>6]&(1<<(c&63)) != 0 {
				return j
			}
		} else if high {
			if j > i && re.unicode && isLow(c) && isHigh(m.u[j-1]) {
				continue // inside a surrogate pair
			}
			return j
		}
	}
	return -1
}

// contains reports whether the literal occurs in the input at or after
// index from.
func (m *Machine) contains(l *lit, from int) bool {
	if !m.wide {
		// (Matching goes on in the same input often, and the literal may be
		// far away. The address may be that of another input by now, and l not
		// there: then matching finds that out.)
		s := uintptr(unsafe.Pointer(unsafe.StringData(m.s)))
		if f := &m.found; f.l == l && f.s == s && f.n == m.n && f.at >= from {
			return true
		}
		if !l.ascii {
			return false
		}
		i := strings.Index(m.s[from:], l.s)
		if i > 64 {
			m.found.l, m.found.s, m.found.n, m.found.at = l, s, m.n, from+i
		}
		return i >= 0
	}
	u := m.u
	c0 := l.u[0]
outer:
	for j := from; j+len(l.u) <= m.n; j++ {
		if u[j] != c0 {
			continue
		}
		for k := 1; k < len(l.u); k++ {
			if u[j+k] != l.u[k] {
				continue outer
			}
		}
		return true
	}
	return false
}
