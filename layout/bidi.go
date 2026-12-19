package layout

import (
	"golang.org/x/text/unicode/bidi"
)

// Bidirectional text (UAX #9, CSS Writing Modes §2): the characters of an
// inline formatting context get embedding levels from the paragraph's
// base direction (direction) and their bidi classes; each line's atoms are
// then shown in visual order (rule L2), right-to-left runs reversed, and
// their text drawn right to left (Frag.RTL). The implicit rules are
// resolved (W1-W7, N1-N2, I1-I2); explicit embeddings, overrides and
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
	return lv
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
func (d *ifcData) setBidiLevels(rtl bool) {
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
	// character for each atomic inline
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
		case iAtomic, iBreak:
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
		case iAtomic, iBreak:
			if k := starts[a.it]; k < len(lv) {
				a.level = lv[k]
			}
		default:
			a.level = base
		}
	}
	// a word's trailing spaces take their own level: after a number in
	// right-to-left text they sit right to left, apart from the number
	var split []atom
	for i, a := range d.atoms {
		if a.kind == iText && a.twe > a.ts && a.te > a.twe {
			if idx := byteRune[a.it]; a.twe < len(idx) {
				if k := starts[a.it] + int(idx[a.twe]); k < len(lv) && lv[k] != a.level {
					if split == nil {
						split = append(make([]atom, 0, len(d.atoms)+8), d.atoms[:i]...)
					}
					word, space := a, a
					word.te, word.se, word.sw, word.spaces, word.brk, word.forced = a.twe, a.swe, 0, 0, false, false
					space.ts, space.ss, space.w, space.level = a.twe, a.swe, 0, lv[k]
					space.brkBefore = false
					split = append(split, word, space)
					continue
				}
			}
		}
		if split != nil {
			split = append(split, a)
		}
	}
	if split != nil {
		d.atoms = split
	}
}
