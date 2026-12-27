// Package regexp implements ECMAScript regular expressions (ECMA-262 §22.2)
// over UTF-16 code units, including Annex B web-compatibility syntax, the
// u and v (unicodeSets) modes, named groups, lookbehind and modifiers.
//
// The pattern is parsed into a node tree that is compiled (vm.go) into a
// flat program for a backtracking VM with an explicit backtrack stack,
// following the spec's Matcher semantics (§22.2.2). The compiler merges
// literals, makes quantifiers possessive when their follower cannot overlap
// them, and derives prefilters (literal prefix, first-unit bitmap, a
// required literal, anchoring). A Regexp is immutable and may be shared
// between goroutines; matching state lives in a reusable Machine, which
// matches ASCII Go strings and UTF-16 slices without allocating.
package regexp

import (
	"fmt"
	"strings"
	"unicode"
)

// Flags of a regular expression.
type Flags struct {
	Global, IgnoreCase, Multiline, DotAll, Unicode, UnicodeSets, Sticky, HasIndices bool
}

// ParseFlags validates a flags string.
func ParseFlags(s string) (Flags, error) {
	var f Flags
	seen := map[rune]bool{}
	for _, c := range s {
		if seen[c] {
			return f, &Error{"invalid regular expression flags"}
		}
		seen[c] = true
		switch c {
		case 'g':
			f.Global = true
		case 'i':
			f.IgnoreCase = true
		case 'm':
			f.Multiline = true
		case 's':
			f.DotAll = true
		case 'u':
			f.Unicode = true
		case 'v':
			f.UnicodeSets = true
		case 'y':
			f.Sticky = true
		case 'd':
			f.HasIndices = true
		default:
			return f, &Error{"invalid regular expression flags"}
		}
	}
	if f.Unicode && f.UnicodeSets {
		return f, &Error{"invalid regular expression flags"}
	}
	return f, nil
}

// Error is a regular expression syntax error.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

type nodeKind uint8

const (
	nEmpty nodeKind = iota
	nChar           // single code point / code unit
	nSet            // character class
	nAny            // .
	nSeq
	nAlt
	nGroup // capturing group
	nBackref
	nBOL
	nEOL
	nStartInput // \A
	nEndInput   // \z
	nFinalEnd   // \Z, also before a final LineTerminatorSequence
	nWordB
	nNotWordB
	nLook // lookaround
	nRepeat
	nMods // modifier group (?ims-ims:...)
)

type node struct {
	kind     nodeKind
	c        rune
	set      *charSet
	subs     []*node
	idx      int   // group index / backref index
	names    []int // backref by name: candidate group indices
	min, max int   // repeat; max < 0 = infinity
	greedy   bool
	neg      bool // negative lookaround
	behind   bool // lookbehind
	gfirst   int  // first group index inside repeat
	glast    int  // last group index + 1 inside repeat
	addMods  Flags
	remMods  Flags
}

type parser struct {
	src       []rune // pattern as code points (unicode mode) or code units
	pos       int
	unicode   bool // u or v
	vmode     bool
	icase     bool // the case is ignored here (modifiers change it)
	ngroups   int
	names     []string // group index (1-based) -> name
	hasNamed  bool
	totalCaps int
	backNames []*node
	nameAlts  map[string][]int
	inClass   int // nesting of character classes
}

func (p *parser) errorf(format string, args ...any) {
	panic(&Error{fmt.Sprintf(format, args...)})
}

func (p *parser) propertyError() {
	if p.inClass > 0 {
		p.errorf("Invalid property name in character class")
	}
	p.errorf("Invalid property name")
}

func (p *parser) eof() bool { return p.pos >= len(p.src) }

func (p *parser) peek() rune {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return -1
}

func (p *parser) peekAt(i int) rune {
	if p.pos+i < len(p.src) {
		return p.src[p.pos+i]
	}
	return -1
}

func (p *parser) lookingAt(s string) bool {
	i := 0
	for _, c := range s {
		if p.peekAt(i) != c {
			return false
		}
		i++
	}
	return true
}

// prescan counts capturing groups and collects group names so that
// backreferences can be resolved during parsing (§22.2.1 early errors).
func (p *parser) prescan() {
	inClass := false
	depth := 0
	for i := 0; i < len(p.src); i++ {
		c := p.src[i]
		switch {
		case c == '\\':
			i++
		case c == '[' && !inClass:
			inClass = true
			depth = 1
		case c == '[' && inClass && p.vmode:
			depth++
		case c == ']' && inClass:
			depth--
			if depth == 0 || !p.vmode {
				inClass = false
			}
		case c == '(' && !inClass:
			if i+1 < len(p.src) && p.src[i+1] == '?' {
				if i+2 < len(p.src) && p.src[i+2] == '<' && i+3 < len(p.src) && p.src[i+3] != '=' && p.src[i+3] != '!' {
					p.totalCaps++
					p.hasNamed = true
				}
			} else {
				p.totalCaps++
			}
		}
	}
}

// Parse parses a pattern given as UTF-16 code units.
func parse(pattern []uint16, flags Flags) (n *node, p *parser, err error) {
	p = &parser{unicode: flags.Unicode || flags.UnicodeSets, vmode: flags.UnicodeSets, icase: flags.IgnoreCase}
	if p.unicode {
		for i := 0; i < len(pattern); i++ {
			c := rune(pattern[i])
			if c >= 0xd800 && c <= 0xdbff && i+1 < len(pattern) && pattern[i+1] >= 0xdc00 && pattern[i+1] <= 0xdfff {
				c = 0x10000 + (c-0xd800)<<10 + rune(pattern[i+1]-0xdc00)
				i++
			}
			p.src = append(p.src, c)
		}
	} else {
		p.src = make([]rune, len(pattern))
		for i, c := range pattern {
			p.src[i] = rune(c)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	p.prescan()
	p.names = make([]string, p.totalCaps+1)
	p.nameAlts = map[string][]int{}
	n = p.parseDisjunction()
	if !p.eof() {
		if p.peek() == ')' {
			p.errorf("Unmatched ')'")
		}
		p.errorf("Unexpected character")
	}
	if err := p.resolveNamed(); err != nil {
		return nil, nil, err
	}
	return n, p, nil
}

func (p *parser) resolveNamed() error {
	for _, b := range p.backNames {
		name := b.set.name
		var idx []int
		for i, nm := range p.names {
			if nm == name && i > 0 {
				idx = append(idx, i)
			}
		}
		if len(idx) == 0 {
			return &Error{"Invalid named capture referenced"}
		}
		b.names = idx
		b.set = nil
	}
	return nil
}

func (p *parser) parseDisjunction() *node {
	alts := []*node{p.parseAlternative()}
	for p.peek() == '|' {
		p.pos++
		alts = append(alts, p.parseAlternative())
	}
	if len(alts) == 1 {
		return alts[0]
	}
	return &node{kind: nAlt, subs: alts}
}

func (p *parser) parseAlternative() *node {
	var items []*node
	for !p.eof() && p.peek() != '|' && p.peek() != ')' {
		t := p.parseTerm()
		if t != nil {
			items = append(items, t)
		}
	}
	if len(items) == 1 {
		return items[0]
	}
	return &node{kind: nSeq, subs: items}
}

func isSyntaxChar(c rune) bool {
	return strings.ContainsRune("^$\\.*+?()[]{}|", c)
}

func (p *parser) parseTerm() *node {
	c := p.peek()
	groupsBefore := p.ngroups
	var atom *node
	quantifiable := true
	switch c {
	case '^':
		p.pos++
		return &node{kind: nBOL}
	case '$':
		p.pos++
		return &node{kind: nEOL}
	case '\\':
		if p.unicode {
			switch p.peekAt(1) {
			case 'A':
				p.pos += 2
				return &node{kind: nStartInput}
			case 'z':
				p.pos += 2
				return &node{kind: nEndInput}
			case 'Z':
				p.pos += 2
				return &node{kind: nFinalEnd}
			}
		}
		if p.peekAt(1) == 'b' {
			p.pos += 2
			return &node{kind: nWordB}
		}
		if p.peekAt(1) == 'B' {
			p.pos += 2
			return &node{kind: nNotWordB}
		}
		p.pos++
		atom = p.parseAtomEscape()
	case '(':
		if p.lookingAt("(?=") || p.lookingAt("(?!") || p.lookingAt("(?<=") || p.lookingAt("(?<!") {
			behind := p.peekAt(2) == '<'
			neg := false
			if behind {
				neg = p.peekAt(3) == '!'
				p.pos += 4
			} else {
				neg = p.peekAt(2) == '!'
				p.pos += 3
			}
			d := p.parseDisjunction()
			if p.peek() != ')' {
				p.errorf("Unterminated group")
			}
			p.pos++
			atom = &node{kind: nLook, subs: []*node{d}, neg: neg, behind: behind}
			// Annex B: lookaheads are quantifiable in non-unicode mode
			quantifiable = !behind && !p.unicode
			if !quantifiable {
				if q := p.peek(); q == '*' || q == '+' || q == '?' || (q == '{' && p.unicode) {
					p.errorf("Invalid quantifier")
				}
				if q := p.peek(); q == '{' && behind {
					if _, _, ok := p.tryQuantifierBraces(); ok {
						p.errorf("Invalid quantifier")
					}
				}
				return atom
			}
		} else {
			atom = p.parseGroup()
		}
	case '.':
		p.pos++
		atom = &node{kind: nAny}
	case '[':
		p.pos++
		atom = &node{kind: nSet, set: p.parseClass()}
	case '*', '+', '?':
		p.errorf("Nothing to repeat")
	case '{':
		if _, _, ok := p.tryQuantifierBraces(); ok {
			p.errorf("Nothing to repeat")
		}
		if p.unicode {
			p.errorf("Lone quantifier brackets")
		}
		p.pos++
		atom = &node{kind: nChar, c: '{'}
	case '}', ']':
		if p.unicode {
			p.errorf("Lone quantifier brackets")
		}
		p.pos++
		atom = &node{kind: nChar, c: c}
	default:
		p.pos++
		atom = &node{kind: nChar, c: c}
	}
	_ = quantifiable
	return p.parseQuantifier(atom, groupsBefore)
}

// tryQuantifierBraces parses {n}, {n,}, {n,m} at the current position
// without consuming input.
func (p *parser) tryQuantifierBraces() (int, int, bool) {
	i := p.pos
	if i >= len(p.src) || p.src[i] != '{' {
		return 0, 0, false
	}
	i++
	readInt := func() (int, bool) {
		start := i
		n := 0
		for i < len(p.src) && p.src[i] >= '0' && p.src[i] <= '9' {
			if n < 1<<30 {
				n = n*10 + int(p.src[i]-'0')
			}
			i++
		}
		if n >= 1<<30 {
			n = 1<<31 - 1
		}
		return n, i > start
	}
	min, ok := readInt()
	if !ok {
		return 0, 0, false
	}
	max := min
	if i < len(p.src) && p.src[i] == ',' {
		i++
		if i < len(p.src) && p.src[i] == '}' {
			max = -1
		} else {
			max, ok = readInt()
			if !ok {
				return 0, 0, false
			}
		}
	}
	if i >= len(p.src) || p.src[i] != '}' {
		return 0, 0, false
	}
	return min, max, true
}

func (p *parser) parseQuantifier(atom *node, groupsBefore int) *node {
	var min, max int
	switch p.peek() {
	case '*':
		min, max = 0, -1
		p.pos++
	case '+':
		min, max = 1, -1
		p.pos++
	case '?':
		min, max = 0, 1
		p.pos++
	case '{':
		mn, mx, ok := p.tryQuantifierBraces()
		if !ok {
			if p.unicode {
				p.errorf("Incomplete quantifier")
			}
			return atom
		}
		for p.src[p.pos] != '}' {
			p.pos++
		}
		p.pos++
		min, max = mn, mx
		if max >= 0 && max < min {
			p.errorf("numbers out of order in {} quantifier")
		}
	default:
		return atom
	}
	greedy := true
	if p.peek() == '?' {
		p.pos++
		greedy = false
	}
	return &node{kind: nRepeat, subs: []*node{atom}, min: min, max: max, greedy: greedy, gfirst: groupsBefore + 1, glast: p.ngroups + 1}
}

func (p *parser) parseGroup() *node {
	p.pos++ // (
	if p.peek() == '?' {
		switch p.peekAt(1) {
		case ':':
			p.pos += 2
			d := p.parseDisjunction()
			p.expectClose()
			return d
		case '<':
			p.pos += 2
			name := p.parseGroupName()
			p.ngroups++
			idx := p.ngroups
			p.ensureNames()
			if p.nameDefinedInSameAlt(name) {
				p.errorf("Duplicate capture group name")
			}
			p.names[idx] = name
			p.nameAlts[name] = append(p.nameAlts[name], idx)
			d := p.parseDisjunction()
			p.expectClose()
			return &node{kind: nGroup, idx: idx, subs: []*node{d}}
		}
		// modifiers (?ims-ims:...)
		p.pos++
		var add, rem Flags
		seen := map[rune]bool{}
		neg := false
		for {
			c := p.peek()
			if c == ':' {
				p.pos++
				break
			}
			if c == '-' && !neg {
				neg = true
				p.pos++
				continue
			}
			if c == '-' {
				p.errorf("Multiple dashes in flag group")
			}
			if c != 'i' && c != 'm' && c != 's' {
				p.errorf("Invalid group")
			}
			if seen[c] {
				p.errorf("Repeated flag in flag group")
			}
			seen[c] = true
			f := &add
			if neg {
				f = &rem
			}
			switch c {
			case 'i':
				f.IgnoreCase = true
			case 'm':
				f.Multiline = true
			case 's':
				f.DotAll = true
			}
			p.pos++
		}
		if neg && !rem.IgnoreCase && !rem.Multiline && !rem.DotAll && !add.IgnoreCase && !add.Multiline && !add.DotAll {
			p.errorf("Invalid flag group")
		}
		icase := p.icase
		p.icase = (icase || add.IgnoreCase) && !rem.IgnoreCase
		d := p.parseDisjunction()
		p.icase = icase
		p.expectClose()
		return &node{kind: nMods, subs: []*node{d}, addMods: add, remMods: rem}
	}
	p.ngroups++
	idx := p.ngroups
	p.ensureNames()
	d := p.parseDisjunction()
	p.expectClose()
	return &node{kind: nGroup, idx: idx, subs: []*node{d}}
}

func (p *parser) ensureNames() {
	for len(p.names) <= p.ngroups {
		p.names = append(p.names, "")
	}
}

// nameDefinedInSameAlt is a conservative duplicate-name check: duplicate
// names are only allowed in different alternatives. We approximate by
// rejecting a duplicate if the previous definition is still "open" on the
// current alternative path (tracked via altEpoch).
func (p *parser) nameDefinedInSameAlt(name string) bool {
	prev := p.nameAlts[name]
	if len(prev) == 0 {
		return false
	}
	// Scan the source between the previous group and here for a '|' at the
	// nesting depth of the previous group; if none, they share an
	// alternative.
	return !p.separatedByAlt(prev[len(prev)-1])
}

func (p *parser) separatedByAlt(prevIdx int) bool {
	// find the position of the opening paren of group prevIdx
	count := 0
	inClass := false
	start := -1
	for i := 0; i < p.pos; i++ {
		c := p.src[i]
		if c == '\\' {
			i++
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		if c == '[' {
			inClass = true
			continue
		}
		if c == '(' {
			if i+1 < len(p.src) && p.src[i+1] == '?' {
				if !(i+2 < len(p.src) && p.src[i+2] == '<' && i+3 < len(p.src) && p.src[i+3] != '=' && p.src[i+3] != '!') {
					continue
				}
			}
			count++
			if count == prevIdx {
				start = i
				break
			}
		}
	}
	if start < 0 {
		return false
	}
	// walk forward tracking depth; a '|' at depth <= depth of the group's
	// enclosing level separates the alternatives.
	depth := 0
	inClass = false
	minDepth := 0
	for i := start; i < p.pos; i++ {
		c := p.src[i]
		if c == '\\' {
			i++
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		switch c {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			depth--
			if depth < minDepth {
				minDepth = depth
			}
		case '|':
			if depth <= minDepth && depth <= 0 {
				return true
			}
		}
	}
	return false
}

func (p *parser) expectClose() {
	if p.peek() != ')' {
		p.errorf("Unterminated group")
	}
	p.pos++
}

func (p *parser) parseGroupName() string {
	var b []rune
	first := true
	for {
		c := p.peek()
		if c == '>' {
			p.pos++
			break
		}
		if c == -1 {
			p.errorf("Invalid capture group name")
		}
		p.pos++
		if c == '\\' {
			if p.peek() != 'u' {
				p.errorf("Invalid capture group name")
			}
			p.pos++
			c = p.parseUnicodeEscapeInName()
		} else if c >= 0xd800 && c <= 0xdbff && !p.unicode {
			if d := p.peek(); d >= 0xdc00 && d <= 0xdfff {
				p.pos++
				c = 0x10000 + (c-0xd800)<<10 + (d - 0xdc00)
			}
		}
		if first {
			if !isIDStart(c) {
				p.errorf("Invalid capture group name")
			}
		} else if !isIDPart(c) {
			p.errorf("Invalid capture group name")
		}
		first = false
		b = append(b, c)
	}
	if len(b) == 0 {
		p.errorf("Invalid capture group name")
	}
	return string(b)
}

func (p *parser) parseUnicodeEscapeInName() rune {
	if p.peek() == '{' {
		p.pos++
		v := 0
		n := 0
		for p.peek() != '}' {
			d := hexVal(p.peek())
			if d < 0 {
				p.errorf("Invalid Unicode escape")
			}
			v = v*16 + d
			if v > 0x10ffff {
				p.errorf("Invalid Unicode escape")
			}
			p.pos++
			n++
		}
		p.pos++
		if n == 0 {
			p.errorf("Invalid Unicode escape")
		}
		return rune(v)
	}
	v, ok := p.hex(4)
	if !ok {
		p.errorf("Invalid Unicode escape")
	}
	if v >= 0xd800 && v <= 0xdbff && p.peek() == '\\' && p.peekAt(1) == 'u' {
		save := p.pos
		p.pos += 2
		if w, ok := p.hex(4); ok && w >= 0xdc00 && w <= 0xdfff {
			return 0x10000 + (rune(v)-0xd800)<<10 + rune(w-0xdc00)
		}
		p.pos = save
	}
	return rune(v)
}

func isIDStart(c rune) bool {
	return c == '$' || c == '_' || unicode.IsLetter(c) || unicode.Is(unicode.Nl, c) || unicode.Is(unicode.Other_ID_Start, c)
}

func isIDPart(c rune) bool {
	return isIDStart(c) || unicode.IsDigit(c) || unicode.Is(unicode.Mn, c) || unicode.Is(unicode.Mc, c) ||
		unicode.Is(unicode.Pc, c) || c == 0x200c || c == 0x200d || unicode.Is(unicode.Other_ID_Continue, c)
}

func hexVal(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func (p *parser) hex(n int) (int, bool) {
	v := 0
	for i := 0; i < n; i++ {
		d := hexVal(p.peekAt(i))
		if d < 0 {
			return 0, false
		}
		v = v*16 + d
	}
	p.pos += n
	return v, true
}

// parseAtomEscape parses after a backslash outside a class.
func (p *parser) parseAtomEscape() *node {
	c := p.peek()
	if c == -1 {
		p.errorf("\\ at end of pattern")
	}
	// backreferences
	if c >= '1' && c <= '9' {
		save := p.pos
		n := 0
		for p.peek() >= '0' && p.peek() <= '9' {
			if n < 1<<20 {
				n = n*10 + int(p.peek()-'0')
			}
			p.pos++
		}
		if n <= p.totalCaps {
			return &node{kind: nBackref, idx: n}
		}
		if p.unicode {
			p.errorf("Invalid escape")
		}
		p.pos = save
		// legacy octal escape or identity
		if c >= '8' {
			p.pos++
			return &node{kind: nChar, c: c}
		}
		return &node{kind: nChar, c: p.legacyOctal()}
	}
	if c == 'k' {
		if p.unicode || p.hasNamed {
			p.pos++
			if p.peek() != '<' {
				p.errorf("Invalid named reference")
			}
			p.pos++
			name := p.parseGroupName()
			n := &node{kind: nBackref, set: &charSet{name: name}}
			p.backNames = append(p.backNames, n)
			return n
		}
		p.pos++
		return &node{kind: nChar, c: 'k'}
	}
	if set := p.parseClassEscape(); set != nil {
		return &node{kind: nSet, set: set}
	}
	r, ok := p.parseCharacterEscape(false)
	if !ok {
		// Annex B: "\c" not followed by a letter matches a backslash
		return &node{kind: nChar, c: '\\'}
	}
	return &node{kind: nChar, c: r}
}

func (p *parser) legacyOctal() rune {
	v := 0
	c := p.peek()
	v = int(c - '0')
	p.pos++
	if d := p.peek(); d >= '0' && d <= '7' {
		v = v*8 + int(d-'0')
		p.pos++
		if e := p.peek(); e >= '0' && e <= '7' && c <= '3' {
			v = v*8 + int(e-'0')
			p.pos++
		}
	}
	return rune(v)
}

// parseClassEscape parses \d \D \s \S \w \W \p{..} \P{..}; returns nil if
// the escape is not a class escape (position unchanged).
func (p *parser) parseClassEscape() *charSet {
	c := p.peek()
	switch c {
	case 'd', 'D', 's', 'S', 'w', 'W':
		p.pos++
		var s *charSet
		switch c | 0x20 {
		case 'd':
			s = digitSet()
		case 's':
			s = spaceSet()
		case 'w':
			s = wordSet()
			if p.unicode && p.icase {
				s.closeCase() // (ſ and the Kelvin sign)
			}
		}
		if c >= 'A' && c <= 'Z' {
			s = s.complement()
		}
		return s
	case 'p', 'P':
		if !p.unicode {
			return nil
		}
		p.pos++
		if p.peek() != '{' {
			p.propertyError()
		}
		p.pos++
		start := p.pos
		for p.peek() != '}' {
			if p.peek() == -1 {
				p.propertyError()
			}
			p.pos++
		}
		body := string(p.src[start:p.pos])
		p.pos++
		s, strs := lookupProperty(body, p.vmode)
		if s == nil {
			p.propertyError()
		}
		if p.vmode && p.icase {
			s = &charSet{ranges: s.ranges, strs: s.strs} // (it may be shared)
			s.closeCase()
		}
		if c == 'P' {
			if strs {
				p.propertyError()
			}
			s = s.complement()
		}
		return s
	}
	return nil
}

// parseCharacterEscape parses a CharacterEscape (after '\'); returns
// ok=false for Annex B "\c" without control letter (nothing consumed).
func (p *parser) parseCharacterEscape(inClass bool) (rune, bool) {
	c := p.peek()
	switch c {
	case 'f':
		p.pos++
		return '\f', true
	case 'n':
		p.pos++
		return '\n', true
	case 'r':
		p.pos++
		return '\r', true
	case 't':
		p.pos++
		return '\t', true
	case 'v':
		p.pos++
		return '\v', true
	case 'c':
		d := p.peekAt(1)
		if d >= 'a' && d <= 'z' || d >= 'A' && d <= 'Z' {
			p.pos += 2
			return d % 32, true
		}
		if inClass && !p.unicode && (d >= '0' && d <= '9' || d == '_') {
			p.pos += 2
			return d % 32, true
		}
		if p.unicode {
			p.errorf("Invalid Unicode escape")
		}
		return 0, false
	case '0':
		if d := p.peekAt(1); d >= '0' && d <= '9' {
			if p.unicode {
				p.errorf("Invalid decimal escape")
			}
			return p.legacyOctal(), true
		}
		p.pos++
		return 0, true
	case 'x':
		p.pos++
		if v, ok := p.hex(2); ok {
			return rune(v), true
		}
		if p.unicode {
			p.errorf("Invalid escape")
		}
		return 'x', true
	case 'u':
		p.pos++
		if p.unicode && p.peek() == '{' {
			p.pos++
			v := 0
			n := 0
			for p.peek() != '}' {
				d := hexVal(p.peek())
				if d < 0 {
					p.errorf("Invalid Unicode escape")
				}
				v = v*16 + d
				if v > 0x10ffff {
					p.errorf("Invalid Unicode escape")
				}
				p.pos++
				n++
			}
			if n == 0 {
				p.errorf("Invalid Unicode escape")
			}
			p.pos++
			return rune(v), true
		}
		if v, ok := p.hex(4); ok {
			if p.unicode && v >= 0xd800 && v <= 0xdbff && p.peek() == '\\' && p.peekAt(1) == 'u' {
				save := p.pos
				p.pos += 2
				if w, ok := p.hex(4); ok && w >= 0xdc00 && w <= 0xdfff {
					return 0x10000 + (rune(v)-0xd800)<<10 + rune(w-0xdc00), true
				}
				p.pos = save
			}
			return rune(v), true
		}
		if p.unicode {
			p.errorf("Invalid Unicode escape")
		}
		return 'u', true
	}
	if c >= '1' && c <= '9' && inClass {
		if p.unicode {
			if c >= '8' {
				p.errorf("Invalid escape")
			}
			p.errorf("Invalid decimal escape")
		}
		if c >= '8' {
			p.pos++
			return c, true
		}
		return p.legacyOctal(), true
	}
	// identity escape
	if p.unicode {
		if isSyntaxChar(c) || c == '/' || (inClass && c == '-') {
			p.pos++
			return c, true
		}
		p.errorf("Invalid escape")
	}
	if c == 'k' && p.hasNamed && !inClass {
		p.errorf("Invalid named reference")
	}
	p.pos++
	return c, true
}

// ---------------------------------------------------------------------------
// character classes

func (p *parser) parseClass() *charSet {
	p.inClass++
	defer func() { p.inClass-- }()
	if p.vmode {
		return p.parseClassSetExpression()
	}
	neg := false
	if p.peek() == '^' {
		neg = true
		p.pos++
	}
	s := &charSet{}
	for {
		if p.eof() {
			p.errorf("Unterminated character class")
		}
		if p.peek() == ']' {
			p.pos++
			break
		}
		a, aset := p.parseClassAtom()
		if p.peek() == '-' && p.peekAt(1) != ']' && p.peekAt(1) != -1 {
			p.pos++
			b, bset := p.parseClassAtom()
			if aset != nil || bset != nil {
				if p.unicode {
					p.errorf("Invalid character class")
				}
				// Annex B: treat '-' literally
				if aset != nil {
					s.addSet(aset)
				} else {
					s.addRange(a, a)
				}
				s.addRange('-', '-')
				if bset != nil {
					s.addSet(bset)
				} else {
					s.addRange(b, b)
				}
				continue
			}
			if a > b {
				p.errorf("Range out of order in character class")
			}
			s.addRange(a, b)
			continue
		}
		if aset != nil {
			s.addSet(aset)
		} else {
			s.addRange(a, a)
		}
	}
	s.normalize()
	if neg {
		listed := s
		s = s.complement()
		s.not = listed
	}
	return s
}

// folded returns s as the v flag's set operations see it: with everything
// equal to its members when the case is ignored (MaybeSimpleCaseFolding;
// the folded characters stand for all that fold to them).
func (p *parser) folded(s *charSet) *charSet {
	if p.vmode && p.icase {
		s.closeCase()
	}
	return s
}

// parseClassAtom returns a single character or a class escape set.
func (p *parser) parseClassAtom() (rune, *charSet) {
	c := p.peek()
	p.pos++
	if c != '\\' {
		return c, nil
	}
	if p.eof() {
		p.errorf("\\ at end of pattern")
	}
	if p.peek() == 'b' {
		p.pos++
		return '\b', nil
	}
	if p.unicode && p.peek() == '-' {
		p.pos++
		return '-', nil
	}
	if set := p.parseClassEscape(); set != nil {
		return 0, set
	}
	if !p.unicode && p.peek() == 'k' {
		p.pos++
		return 'k', nil
	}
	r, ok := p.parseCharacterEscape(true)
	if !ok {
		return '\\', nil
	}
	return r, nil
}

// v-mode: ClassSetExpression (§22.2.1): a ClassUnion, ClassIntersection
// or ClassSubtraction (mixing operators is an error).
func (p *parser) parseClassSetExpression() *charSet {
	neg := false
	if p.peek() == '^' {
		neg = true
		p.pos++
	}
	var result *charSet
	if p.peek() == ']' {
		p.pos++
		result = &charSet{}
	} else {
		first, isRange := p.parseClassSetItem()
		switch {
		case p.lookingAt("&&"):
			if isRange {
				p.errorf("Invalid set operation in character class")
			}
			result = first
			for p.lookingAt("&&") {
				p.pos += 2
				if p.peek() == '&' {
					p.errorf("Invalid character in character class")
				}
				result = result.intersect(p.parseClassSetOperand())
			}
			if p.peek() != ']' {
				p.errorf("Invalid set operation in character class")
			}
			p.pos++
		case p.lookingAt("--"):
			if isRange {
				p.errorf("Invalid set operation in character class")
			}
			result = first
			for p.lookingAt("--") {
				p.pos += 2
				result = result.subtract(p.parseClassSetOperand())
			}
			if p.peek() != ']' {
				p.errorf("Invalid set operation in character class")
			}
			p.pos++
		default:
			result = first
			for {
				if p.eof() {
					p.errorf("Unterminated character class")
				}
				if p.peek() == ']' {
					p.pos++
					break
				}
				if p.lookingAt("&&") || p.lookingAt("--") {
					p.errorf("Invalid set operation in character class")
				}
				item, _ := p.parseClassSetItem()
				result.addSet(item)
			}
		}
	}
	result.normalize()
	if neg {
		if len(result.strs) > 0 {
			p.errorf("Negated character class may contain strings")
		}
		result = result.complement()
	}
	return result
}

// parseClassSetItem parses a ClassSetRange or ClassSetOperand.
func (p *parser) parseClassSetItem() (*charSet, bool) {
	if p.eof() {
		p.errorf("Unterminated character class")
	}
	save := p.pos
	a, isChar := p.parseClassSetCharacterMaybe()
	if isChar {
		if p.peek() == '-' && p.peekAt(1) != '-' {
			p.pos++
			b, ok := p.parseClassSetCharacterMaybe()
			if !ok {
				p.errorf("Invalid character class")
			}
			if a > b {
				p.errorf("Range out of order in character class")
			}
			s := &charSet{}
			s.addRange(a, b)
			return p.folded(s), true
		}
		s := &charSet{}
		s.addRange(a, a)
		return p.folded(s), false
	}
	p.pos = save
	s := p.parseClassSetOperand()
	if p.peek() == '-' && p.peekAt(1) != '-' {
		p.errorf("Invalid character class") // a range needs characters
	}
	return s, false
}

func isClassSetSyntax(c rune) bool {
	return strings.ContainsRune("()[]{}/-\\|", c)
}

func isClassSetReservedDouble(c rune) bool {
	return strings.ContainsRune("&!#$%*+,.:;<=>?@^`~", c)
}

// parseClassSetCharacterMaybe parses a ClassSetCharacter if present.
func (p *parser) parseClassSetCharacterMaybe() (rune, bool) {
	c := p.peek()
	if c == '[' {
		return 0, false
	}
	if c == '\\' {
		d := p.peekAt(1)
		switch d {
		case 'd', 'D', 's', 'S', 'w', 'W', 'p', 'P', 'q':
			return 0, false
		case 'b':
			p.pos += 2
			return '\b', true
		}
		if isClassSetReservedPunct(d) {
			p.pos += 2
			return d, true
		}
		p.pos++
		r, ok := p.parseCharacterEscape(true)
		if !ok {
			p.errorf("Invalid escape")
		}
		return r, true
	}
	if isClassSetSyntax(c) && c != '-' {
		p.errorf("Invalid character in character class")
	}
	if c == '-' {
		p.errorf("Invalid character in character class")
	}
	if isClassSetReservedDouble(c) && p.peekAt(1) == c {
		p.errorf("Invalid set operation in character class")
	}
	p.pos++
	return c, true
}

func isClassSetReservedPunct(c rune) bool {
	return strings.ContainsRune("&-!#%,:;<=>@`~", c)
}

func (p *parser) parseClassSetOperand() *charSet {
	c := p.peek()
	if c == '[' {
		p.pos++
		return p.parseClassSetExpression()
	}
	if c == '\\' {
		d := p.peekAt(1)
		if d == 'q' {
			p.pos += 2
			if p.peek() != '{' {
				p.errorf("Invalid escape")
			}
			p.pos++
			s := &charSet{}
			var cur []rune
			for {
				if p.eof() {
					p.errorf("Unterminated character class")
				}
				c := p.peek()
				if c == '}' || c == '|' {
					p.pos++
					// Set operations compare multi-code-point alternatives
					// before the matcher applies its case folding.
					if p.icase && len(cur) > 1 {
						for j := range cur {
							cur[j] = canonicalize(cur[j], true)
						}
					}
					s.addString(cur)
					if c == '}' {
						break
					}
					cur = cur[:0]
					continue
				}
				if c == '\\' {
					p.pos++
					if p.peek() == 'b' {
						p.pos++
						cur = append(cur, '\b')
						continue
					}
					r, ok := p.parseCharacterEscape(true)
					if !ok {
						p.errorf("Invalid escape")
					}
					cur = append(cur, r)
					continue
				}
				p.pos++
				cur = append(cur, c)
			}
			s.normalize()
			return p.folded(s)
		}
		p.pos++
		if set := p.parseClassEscape(); set != nil {
			return set
		}
		p.pos--
	}
	r, ok := p.parseClassSetCharacterMaybe()
	if !ok {
		p.errorf("Invalid character in character class")
	}
	s := &charSet{}
	s.addRange(r, r)
	return s
}
