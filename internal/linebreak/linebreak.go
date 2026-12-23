// Package linebreak finds the places where a line of text may be broken:
// by the Unicode line breaking algorithm (UAX #14), as State, and as
// browsers do, which set ASCII text by a table of their own, as Breaker.
package linebreak

import "unicode/utf8"

// The Line_Break classes, those rule LB1 resolves to others left out (SA
// stays, to find the breaks of the scripts written without spaces); QU by
// its general category (QI: Pi, QF: Pf); DC is the dotted circle, UP the
// unassigned pictographs.
const (
	al = iota
	ak
	ap
	as
	b2
	ba
	bb
	bk
	cb
	cj
	cl
	cm
	cp
	cr
	dc
	eb
	em
	ex
	gl
	h2
	h3
	hh
	hl
	hy
	id
	in
	is
	jl
	jt
	jv
	lf
	nl
	ns
	nu
	op
	po
	pr
	qf
	qi
	qu
	ri
	sa
	sp
	sy
	up
	vf
	vi
	wj
	zw
	zwj
	none // before the text's first character

	eastAsian = 64 // East_Asian_Width is F, W or H
	classMask = eastAsian - 1
)

func property(r rune) byte { return classes[index[r>>8]][r&255] }

// set is a set of classes.
type set uint64

func of(cs ...byte) set {
	var s set
	for _, c := range cs {
		s |= 1 << c
	}
	return s
}

func (s set) has(c byte) bool { return s>>c&1 != 0 }

var (
	hard     = of(bk, cr, lf, nl)
	letters  = of(al, up, dc, hl, sa)
	hangul   = of(jl, jv, jt, h2, h3)
	ideo     = of(id, eb, em)
	aksara   = of(ak, as, dc)
	quotes   = of(qu, qi, qf)
	noSpaced = of(cl, cp, ex, sy) // no break before them, even after spaces (LB13)
	// what a final quotation mark holds on to before it (LB15b)
	afterQF = hard | noSpaced | quotes | of(sp, gl, wj, is, zw)
	// what an initial one may follow to hold on to what is after it (LB15a)
	beforeQI = hard | quotes | of(none, op, gl, sp, zw)
	hyphens  = of(hy, hh)
)

// State is the text before a position, as far as the breaks after it
// depend on it. The zero State is the start of a text.
type State struct {
	last, prev byte // the classes of the last two characters, combining marks aside
	flags      uint16
}

const (
	started  = 1 << iota
	wide     // the last character is East Asian
	prevWide // the one before it is
	spaced   // spaces follow the last character
	joined   // the last character is a joiner (LB8a)
	number   // the last characters are a number (LB25)
	closed   // … and a bracket after it
	openQI   // an initial quotation mark that holds on to what follows (LB15a)
	hyphen   // a hyphen at the start of a word (LB20a)
	hebrew   // a Hebrew letter and a hyphen (LB21a)
	oddRI    // an odd number of regional indicators (LB30a)
	virama   // an aksara and a virama (LB28a)
)

func (s State) has(f uint16) bool { return s.flags&f != 0 }

// Next adds a character to the text and reports whether a line may be
// broken before it; rest is the text after it.
func (s *State) Next(c rune, rest string) bool { return s.next(property(c), rest) }

// next is Next for a character with property p.
func (s *State) next(p byte, rest string) bool {
	x := p & classMask
	if x == cj {
		x = ns
	}
	last, prev := s.last, s.prev
	if !s.has(started) {
		last, prev = none, none
	} else if s.has(spaced) {
		prev = last
	}
	if x == sp {
		s.last, s.prev = last, prev
		if last == none || hard.has(last) {
			s.last, s.flags = sp, started|spaced
			return hard.has(last)
		}
		s.flags = s.flags&^joined | spaced
		return false
	}
	if (x == cm || x == zwj) && !(last == none || last == zw || last == sp || hard.has(last) || s.has(spaced)) {
		// a combining mark belongs to the character before it (LB9)
		if s.flags &^= joined; x == zwj {
			s.flags |= joined
		}
		return false
	}
	joiner := x == zwj
	if x == cm || x == zwj {
		x, p = al, al // (LB10)
	}
	brk := s.before(last, prev, x, p&eastAsian != 0, rest)
	// add it
	f := uint16(started)
	if p&eastAsian != 0 {
		f |= wide
	}
	if s.has(wide) && !s.has(spaced) {
		f |= prevWide
	}
	if joiner {
		f |= joined
	}
	pl := last
	if s.has(spaced) {
		pl = sp
	}
	switch {
	case x == nu:
		f |= number
	case s.has(number) && !s.has(closed|spaced) && (x == sy || x == is):
		f |= number
	case s.has(number) && !s.has(closed|spaced) && (x == cl || x == cp):
		f |= number | closed
	case x == qi && (beforeQI.has(pl) || s.has(openQI)):
		f |= openQI
	case hyphens.has(x):
		if hard.has(pl) || of(none, sp, zw, cb, gl).has(pl) {
			f |= hyphen
		}
		if pl == hl {
			f |= hebrew
		}
	case x == ri && !(pl == ri && s.has(oddRI)):
		f |= oddRI
	case x == vi && aksara.has(pl):
		f |= virama
	}
	s.last, s.prev, s.flags = x, pl, f
	return brk
}

// before reports a break between the text and a character of class x that
// is not a space nor a combining mark; last and prev are the classes of the
// last two characters, spaces aside.
func (s State) before(last, prev, x byte, eaX bool, rest string) bool {
	after := s.has(spaced)
	switch {
	case last == none:
		return false
	case last == cr && x == lf:
		return false // LB5
	case hard.has(last):
		return true // LB4
	case hard.has(x), x == zw:
		return false // LB6, LB7
	case last == zw:
		return true // LB8
	case s.has(joined):
		return false // LB8a
	case x == wj, last == wj && !after:
		return false // LB11
	case last == gl && !after:
		return false // LB12
	case x == gl && !after && last != ba && !hyphens.has(last):
		return false // LB12a
	case noSpaced.has(x):
		return false // LB13
	case last == op:
		return false // LB14
	case s.has(openQI):
		return false // LB15a
	case x == qf:
		if n, _, _ := following(rest); n == none || afterQF.has(n) {
			return false // LB15b
		}
	case x == is:
		if after {
			n, _, _ := following(rest)
			return n == nu // LB15c
		}
		return false // LB15d
	}
	switch {
	case x == ns && (last == cl || last == cp):
		return false // LB16
	case x == b2 && last == b2:
		return false // LB17
	case after || last == sp:
		return true // LB18
	case x == qu, x == qf, last == qu, last == qi:
		return false // LB19
	case x == qi:
		if !s.has(wide) {
			return false // LB19a
		}
		if n, ea, _ := following(rest); n == none || !ea {
			return false
		}
	case last == qf:
		if !eaX || !s.has(prevWide) {
			return false
		}
	}
	switch {
	case x == cb, last == cb:
		return true // LB20
	case s.has(hyphen) && letters.has(x):
		return false // LB20a
	case x == ba, x == hh, x == hy, x == ns, last == bb:
		return false // LB21
	case s.has(hebrew) && x != hl:
		return false // LB21a
	case last == sy && x == hl:
		return false // LB21b
	case x == in:
		return false // LB22
	case letters.has(last) && x == nu, last == nu && letters.has(x):
		return false // LB23
	case last == pr && ideo.has(x), ideo.has(last) && x == po:
		return false // LB23a
	case (last == pr || last == po) && letters.has(x), letters.has(last) && (x == pr || x == po):
		return false // LB24
	case s.has(number) && (x == po || x == pr):
		return false // LB25
	case x == nu && (s.has(number) && !s.has(closed) || last == po || last == pr || last == hy || last == is):
		return false
	case x == op && (last == po || last == pr):
		n, _, rest := following(rest)
		if n == is {
			n, _, _ = following(rest)
		}
		if n == nu {
			return false
		}
	}
	switch {
	case last == jl && of(jl, jv, h2, h3).has(x), (last == jv || last == h2) && (x == jv || x == jt), (last == jt || last == h3) && x == jt:
		return false // LB26
	case hangul.has(last) && x == po, last == pr && hangul.has(x):
		return false // LB27
	case letters.has(last) && letters.has(x):
		return false // LB28
	case last == ap && aksara.has(x), aksara.has(last) && (x == vf || x == vi):
		return false // LB28a
	case s.has(virama) && (x == ak || x == dc):
		return false
	case aksara.has(last) && aksara.has(x):
		if n, _, _ := following(rest); n == vf {
			return false
		}
	}
	switch {
	case last == is && letters.has(x):
		return false // LB29
	case x == op && !eaX && (letters.has(last) || last == nu), last == cp && !s.has(wide) && (letters.has(x) || x == nu):
		return false // LB30
	case last == ri && x == ri && s.has(oddRI):
		return false // LB30a
	case x == em && (last == eb || last == up):
		return false // LB30b
	}
	return true // LB31
}

// following returns the class of the character text goes on with (none at
// its end) and whether it is East Asian, combining marks skipped, and the
// text after it.
func following(text string) (byte, bool, string) {
	for text != "" {
		r, n := utf8.DecodeRuneInString(text)
		text = text[n:]
		if p := property(r); p&classMask != cm && p&classMask != zwj {
			return p & classMask, p&eastAsian != 0, text
		}
	}
	return none, false, ""
}
