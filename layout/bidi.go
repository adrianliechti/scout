package layout

import (
	"slices"

	"golang.org/x/text/unicode/bidi"
)

// Bidirectional text (UAX #9, CSS Writing Modes §2): the characters of an
// inline formatting context get embedding levels from the paragraph's
// base direction (direction) and their bidi classes; each line's atoms are
// then shown in visual order (rule L2), right-to-left runs reversed, and
// their text drawn right to left (Frag.RTL). The implicit rules are
// resolved (W1-W7, N0-N2, I1-I2); explicit embeddings, overrides and
// isolates count as neutrals.

// bidiClass returns the bidi class of r for the implicit rules.
func bidiClass(r rune) bidi.Class {
	p, _ := bidi.LookupRune(r)
	switch c := p.Class(); c {
	case bidi.LRE, bidi.RLE, bidi.LRO, bidi.RLO, bidi.PDF, bidi.LRI, bidi.RLI, bidi.FSI, bidi.PDI:
		return bidi.ON
	default:
		return c
	}
}

// strongRTL reports whether r is a right-to-left letter (Hebrew, Arabic).
func strongRTL(r rune) bool {
	if r < 0x0590 {
		return false
	}
	switch bidiClass(r) {
	case bidi.R, bidi.AL:
		return true
	}
	return false
}

// bidiLevels resolves the embedding levels of a paragraph's characters
// whose base level is base (0: left to right, 1: right to left).
func bidiLevels(rs []rune, base uint8) []uint8 {
	n := len(rs)
	cls := make([]bidi.Class, n)
	for i, r := range rs {
		cls[i] = bidiClass(r)
	}
	sos := bidi.L
	if base&1 == 1 {
		sos = bidi.R
	}
	// W1: a mark takes the class of what precedes it
	for i := range cls {
		if cls[i] == bidi.NSM {
			if i == 0 {
				cls[i] = sos
			} else {
				cls[i] = cls[i-1]
			}
		}
	}
	// W2, W3: European numbers after Arabic letters are Arabic numbers
	last := sos
	for i, c := range cls {
		switch c {
		case bidi.L, bidi.R:
			last = c
		case bidi.AL:
			last = c
			cls[i] = bidi.R
		case bidi.EN:
			if last == bidi.AL {
				cls[i] = bidi.AN
			}
		}
	}
	// W4: a single separator between two numbers of a kind
	for i := 1; i+1 < n; i++ {
		switch {
		case cls[i] == bidi.ES && cls[i-1] == bidi.EN && cls[i+1] == bidi.EN:
			cls[i] = bidi.EN
		case cls[i] == bidi.CS && cls[i-1] == bidi.EN && cls[i+1] == bidi.EN:
			cls[i] = bidi.EN
		case cls[i] == bidi.CS && cls[i-1] == bidi.AN && cls[i+1] == bidi.AN:
			cls[i] = bidi.AN
		}
	}
	// W5: terminators next to European numbers
	for i := 0; i < n; {
		if cls[i] != bidi.ET {
			i++
			continue
		}
		j := i
		for j < n && cls[j] == bidi.ET {
			j++
		}
		if i > 0 && cls[i-1] == bidi.EN || j < n && cls[j] == bidi.EN {
			for k := i; k < j; k++ {
				cls[k] = bidi.EN
			}
		}
		i = j
	}
	// W6: other separators and terminators are neutrals
	for i, c := range cls {
		switch c {
		case bidi.ES, bidi.ET, bidi.CS:
			cls[i] = bidi.ON
		}
	}
	// W7: European numbers after left-to-right text are left to right
	last = sos
	for i, c := range cls {
		switch c {
		case bidi.L, bidi.R:
			last = c
		case bidi.EN:
			if last == bidi.L {
				cls[i] = bidi.L
			}
		}
	}
	// N1, N2: neutrals between two strong types of one direction take it,
	// others the embedding direction (numbers count as right to left)
	strong := func(c bidi.Class) (bidi.Class, bool) {
		switch c {
		case bidi.L:
			return bidi.L, true
		case bidi.R, bidi.AN, bidi.EN:
			return bidi.R, true
		}
		return 0, false
	}
	// N0: a pair of brackets takes the embedding direction when text of it
	// is inside, else that of the text inside when the text before it is of
	// that direction too
	for _, p := range bracketPairs(rs, cls) {
		var in, against bool
		for _, c := range cls[p[0]+1 : p[1]] {
			if d, ok := strong(c); ok {
				in, against = in || d == sos, against || d != sos
			}
		}
		dir := sos
		if !in {
			if !against {
				continue
			}
			for i := p[0] - 1; i >= 0; i-- {
				if d, ok := strong(cls[i]); ok {
					dir = d
					break
				}
			}
		}
		cls[p[0]], cls[p[1]] = dir, dir
	}
	for i := 0; i < n; {
		if _, ok := strong(cls[i]); ok {
			i++
			continue
		}
		j := i
		for j < n {
			if _, ok := strong(cls[j]); ok {
				break
			}
			j++
		}
		before, after := sos, sos
		if i > 0 {
			before, _ = strong(cls[i-1])
		}
		if j < n {
			after, _ = strong(cls[j])
		}
		dir := sos
		if before == after {
			dir = before
		}
		for k := i; k < j; k++ {
			cls[k] = dir
		}
		i = j
	}
	// I1, I2
	lv := make([]uint8, n)
	for i, c := range cls {
		l := base
		if base&1 == 0 {
			switch c {
			case bidi.R:
				l++
			case bidi.AN, bidi.EN:
				l += 2
			}
		} else if c == bidi.L || c == bidi.EN || c == bidi.AN {
			l++
		}
		lv[i] = l
	}
	// L1: tabs and the spaces before them take the paragraph's level
	for i, r := range rs {
		if r == '\t' {
			for k := i; k >= 0 && (k == i || rs[k] == ' '); k-- {
				lv[k] = base
			}
		}
	}
	return lv
}

// bracketPairs returns the pairs of brackets that match (BD16), in the order
// of the opening ones.
func bracketPairs(rs []rune, cls []bidi.Class) (pairs [][2]int) {
	var open []int // of pairs, that are not closed yet
	closing := func(r rune) rune {
		if r == '[' || r == '{' {
			return r + 2
		}
		return r + 1
	}
	for i, r := range rs {
		if cls[i] != bidi.ON {
			continue
		}
		p, _ := bidi.LookupRune(r)
		if !p.IsBracket() {
			continue
		}
		if p.IsOpeningBracket() {
			open = append(open, len(pairs))
			pairs = append(pairs, [2]int{i, -1})
			continue
		}
		for k := len(open) - 1; k >= 0; k-- {
			if x := open[k]; closing(rs[pairs[x][0]]) == r {
				pairs[x][1], open = i, open[:k]
				break
			}
		}
	}
	return slices.DeleteFunc(pairs, func(p [2]int) bool { return p[1] < 0 })
}

// visualOrder returns the order in which items at levels are shown (rule
// L2): from the highest level down to the lowest odd one, every run of
// items at that level or higher is reversed.
func visualOrder(levels []uint8) []int {
	order := make([]int, len(levels))
	for i := range order {
		order[i] = i
	}
	hi, lo := uint8(0), uint8(255)
	for _, l := range levels {
		hi = max(hi, l)
		if l&1 == 1 {
			lo = min(lo, l)
		}
	}
	if lo == 255 {
		return order
	}
	lv := append([]uint8(nil), levels...)
	for l := hi; l >= lo && l > 0; l-- {
		for i := 0; i < len(lv); {
			if lv[i] < l {
				i++
				continue
			}
			j := i
			for j < len(lv) && lv[j] >= l {
				j++
			}
			for a, b := i, j-1; a < b; a, b = a+1, b-1 {
				order[a], order[b] = order[b], order[a]
				lv[a], lv[b] = lv[b], lv[a]
			}
			i = j
		}
	}
	return order
}

// setBidiLevels gives d's atoms their embedding levels when the paragraph
// is right to left or has right-to-left text (else they stay 0).
func (lc *lctx) setBidiLevels(d *ifcData, rtl bool) {
	var base uint8
	if rtl {
		base = 1
	}
	need := rtl
	for i := range d.items {
		if it := &d.items[i]; it.kind == iText && !need {
			for _, r := range it.text {
				if strongRTL(r) {
					need = true
					break
				}
			}
		}
	}
	if !need {
		return
	}
	d.bidi, d.base = true, base
	// the paragraph's characters: text, and an object replacement
	// character for each atomic inline, float and positioned box
	var rs []rune
	starts := make([]int, len(d.items))       // each item's first character
	byteRune := make([][]int32, len(d.items)) // a text item's character at each byte
	for i := range d.items {
		it := &d.items[i]
		starts[i] = len(rs)
		switch it.kind {
		case iText:
			idx := make([]int32, len(it.text)+1)
			k := int32(0)
			for j, r := range it.text {
				idx[j] = k
				rs = append(rs, r)
				k++
			}
			idx[len(it.text)] = k
			byteRune[i] = idx
		case iAtomic, iBreak, iFloat, iAbs:
			rs = append(rs, 0xfffc)
		}
	}
	lv := bidiLevels(rs, base)
	// an atom's level: that of its first character
	for i := range d.atoms {
		a := &d.atoms[i]
		switch a.kind {
		case iText:
			if idx := byteRune[a.it]; a.ts < len(idx) {
				if k := starts[a.it] + int(idx[a.ts]); k < len(lv) {
					a.level = lv[k]
				}
			}
		case iAtomic, iBreak, iFloat, iAbs:
			if k := starts[a.it]; k < len(lv) {
				a.level = lv[k]
			}
		default:
			a.level = base
		}
	}
	// a word whose characters are at several levels is an atom per level, as
	// is one with its trailing spaces: after a number in right-to-left text
	// they sit right to left, apart from the number
	var split []atom
	for i, a := range d.atoms {
		var ls []uint8 // the levels of the word's and spaces' characters
		if a.kind == iText && a.twe > a.ts {
			if idx := byteRune[a.it]; a.te < len(idx) {
				k := starts[a.it]
				ls = lv[k+int(idx[a.ts]) : k+int(idx[a.te])]
			}
		}
		if !slices.ContainsFunc(ls, func(l uint8) bool { return l != ls[0] }) {
			if split != nil {
				split = append(split, a)
			}
			continue
		}
		if split == nil {
			split = append(make([]atom, 0, len(d.atoms)+8), d.atoms[:i]...)
		}
		it := &d.items[a.it]
		word := a
		word.te, word.se, word.sw, word.spaces, word.brk, word.forced = a.twe, a.swe, 0, 0, false, false
		k, x := 0, 0.0
		for at := range it.text[a.ts:a.twe] {
			if ls[k] != word.level {
				w := lc.widthTo(it, a.ts, a.twe, at)
				piece := word
				piece.twe, piece.te = a.ts+at, a.ts+at
				piece.swe, piece.se = a.ss+at, a.ss+at
				piece.w, piece.hyphen = snapWidth(w-x), 0
				split = append(split, piece)
				word.ts, word.ss, word.level, word.brkBefore = piece.te, piece.se, ls[k], false
				word.kern = 0
				word.w = max(0, word.w-piece.w)
				x = w
			}
			k++
		}
		if a.te > a.twe && ls[k] != word.level {
			space := a
			space.ts, space.ss, space.w, space.level, space.brkBefore = a.twe, a.swe, 0, ls[k], false
			space.hyphen, space.kern = 0, 0
			split = append(split, word, space)
			continue
		}
		word.te, word.se, word.sw, word.spaces, word.brk, word.forced = a.te, a.se, a.sw, a.spaces, a.brk, a.forced
		split = append(split, word)
	}
	if split != nil {
		d.atoms = split
	}
}

// widthTo returns the x of the byte at in the word it.text[from:to].
func (lc *lctx) widthTo(it *item, from, to, at int) float64 {
	st, text := it.box.Style, it.text[from:to]
	if !uprightText(st) {
		return lc.measureTo(text, st, at, it.context(from, to))
	}
	run := st.NewRun(it.m.f, it.m.size)
	x := 0.0
	for p := 0; p < at; {
		n, w := verticalCluster(&run, st, text[p:])
		p, x = p+n, x+w
	}
	return x
}
