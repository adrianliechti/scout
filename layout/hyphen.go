package layout

import (
	"strings"
	"unicode/utf8"
)

// Hyphens (css-text-4 §6): a line that ends at a soft hyphen, or in a word
// broken by its language's dictionary, shows the hyphenate-character there,
// which its fragment has room for after its rectangle.

const softHyphen = "\u00ad"

// Hyphen returns what a line broken at a soft hyphen ends with.
func (s *Style) Hyphen() string {
	if s.HyphenatorSet {
		return s.Hyphenator
	}
	if f, _ := s.Font(); f.HasGlyph('\u2010') {
		return "\u2010"
	}
	return "-"
}

// hyphenWidth returns the width of the hyphen of a line that ends with
// word, a text of style st: 0 when it has none.
func (lc *lctx) hyphenWidth(word string, st *Style) float64 {
	if !strings.HasSuffix(word, softHyphen) || st.NoHyphens || !st.WhiteSpace.wraps() {
		return 0
	}
	return lc.widthOfHyphen(st)
}

// widthOfHyphen returns the width of the hyphen of text of style st, which
// has no letter spacing.
func (lc *lctx) widthOfHyphen(st *Style) float64 {
	if st.LetterSpacing != 0 {
		plain := *st
		plain.LetterSpacing = 0
		st = &plain
	}
	return snapWidth(lc.measureText(st.Hyphen(), st))
}

// hyphenated returns the atom whose hyphen a line of atoms that breaks at
// its end shows, -1 for none.
func hyphenated(atoms []atom) int {
	for i := len(atoms) - 1; i >= 0; i-- {
		switch a := &atoms[i]; a.kind {
		case iText:
			if a.hyphen > 0 {
				return i
			}
			if a.twe > a.ts {
				return -1
			}
		case iClose, iFloat, iAbs:
		default:
			return -1
		}
	}
	return -1
}

// HyphenRect returns the rectangle of the hyphen a text box's fragment
// shows after its text, ok false if it has none.
func (b *Box) HyphenRect(f *Frag) (r Rect, ok bool) {
	if f.Hyphen == 0 {
		return r, false
	}
	r = f.Rect
	switch up := b.Style.WritingMode == SidewaysLR; {
	case f.Vertical && up:
		r.Y, r.H = r.Y+f.Hang-f.Hyphen, f.Hyphen
	case f.Vertical:
		r.Y, r.H = r.Y+r.H-f.Hang, f.Hyphen
	case f.RTL:
		r.X, r.W = r.X+f.Hang-f.Hyphen, f.Hyphen
	default:
		r.X, r.W = r.X+r.W-f.Hang, f.Hyphen
	}
	return r, true
}

// hyphenPoints appends to dst where the dictionary lets a line break in the
// text atom j: byte offsets in its item's text. The word looked up starts
// where the atom does, so with what is left of one an earlier line broke,
// and goes on in the texts after it; ends reports whether no other content
// of the paragraph follows it.
func (d *ifcData) hyphenPoints(dst []int, j int) (points []int, ends bool) {
	a := &d.atoms[j]
	if a.kind != iText || a.twe <= a.ts {
		return dst, false
	}
	st := d.items[a.it].box.Style
	if st.Hyphens == nil || !st.WhiteSpace.wraps() {
		return dst, false
	}
	word := d.items[a.it].text[a.ts:a.twe]
	k := j
	for whole := false; !whole; {
		b := &d.atoms[k]
		if b.kind == iText {
			if k > j {
				word += d.items[b.it].text[b.ts:b.twe]
			}
			whole = b.brk || b.forced || b.spaces > 0
		} else {
			whole = b.kind == iAtomic || b.kind == iBreak
		}
		if k++; k == len(d.atoms) {
			break
		}
	}
	ends = d.endsAt(k)
	points = st.Hyphens.Points(dst, word, st.HyphenLimits)
	n := len(points)
	for n > 0 && points[n-1] >= a.twe-a.ts {
		n--
	}
	for i := range points[:n] {
		points[i] += a.ts
	}
	return points[:n], ends
}

// endsAt reports whether the paragraph's content ends before atom k, but for
// spaces and a line break.
func (d *ifcData) endsAt(k int) bool {
	if d.atoms[k-1].kind == iAtomic {
		return false
	}
	for ; k < len(d.atoms); k++ {
		switch a := &d.atoms[k]; a.kind {
		case iText:
			if a.twe > a.ts {
				return false
			}
		case iAtomic:
			return false
		}
	}
	return true
}

// hyphenate returns the last place in the word that starts with atom from
// and overflows a line at x in atom j where its hyphen fits in w: the atom
// and where to split it, -1 if there is none. The paragraph's last word is
// only hyphenated when it is the first of its line or of its text (box).
func (lc *lctx) hyphenate(d *ifcData, from, j int, x, w float64, first bool) (int, wordCut) {
	var buf [16]int
	for k := j; k >= from; k-- {
		a := &d.atoms[k]
		if k < j {
			x -= a.w + a.sw
		}
		points, ends := d.hyphenPoints(buf[:0], k)
		if len(points) == 0 {
			continue
		}
		if ends && !first && a.ts > 0 {
			continue
		}
		st := d.items[a.it].box.Style
		hyphen := lc.widthOfHyphen(st)
		for i := len(points) - 1; i >= 0; i-- {
			if c := lc.cutAt(d, a, points[i]); x+snapWidth(c.w)+hyphen <= w+1.0/64+0.001 {
				c.hyphen = hyphen
				return k, c
			}
		}
	}
	return -1, wordCut{}
}

// firstHyphen returns the first place where the word of atom j is
// hyphenated.
func (lc *lctx) firstHyphen(d *ifcData, j int) (wordCut, bool) {
	var buf [16]int
	points, _ := d.hyphenPoints(buf[:0], j)
	if len(points) == 0 {
		return wordCut{}, false
	}
	a := &d.atoms[j]
	st := d.items[a.it].box.Style
	c := lc.cutAt(d, a, points[0])
	c.hyphen = lc.widthOfHyphen(st)
	return c, true
}

// hyphenParts calls f with the width of each part of a text atom's word but
// the last where its dictionary hyphenates it, and with its hyphen's.
func (lc *lctx) hyphenParts(d *ifcData, a *atom, f func(part, hyphen float64)) {
	st := d.items[a.it].box.Style
	if a.twe <= a.ts || st.Hyphens == nil || !st.WhiteSpace.wraps() {
		return
	}
	var buf [16]int
	it := &d.items[a.it]
	word, ctx := it.text[a.ts:a.twe], it.context(a.ts, a.twe)
	points := st.Hyphens.Points(buf[:0], word, st.HyphenLimits)
	if len(points) == 0 {
		return
	}
	hyphen := lc.widthOfHyphen(st)
	x := 0.0
	for _, p := range points {
		to := lc.measureTo(word, st, p, ctx)
		f(to-x, hyphen)
		x = to
	}
}

// cutAt returns the place at in text atom a to split it at.
func (lc *lctx) cutAt(d *ifcData, a *atom, at int) wordCut {
	it := &d.items[a.it]
	st := it.box.Style
	text := it.text[:a.twe]
	run := st.NewRun(it.m.f, it.m.size)
	run.SetContext(it.context(a.ts, a.twe), text[a.ts:])
	vert := uprightText(st)
	c := wordCut{at: at}
	for p := a.ts; p < at; {
		before := run
		n, w := graphemeIn(&run, st, vert, text[p:])
		if p+n > at { // in a ligature
			for c.reshaped = true; p < at; p += n {
				n, w = before.Cluster(text[p:at])
				c.w += w
			}
			return c
		}
		c.w += w
		p += n
	}
	if !vert {
		next, _ := utf8.DecodeRuneInString(text[at:])
		c.kern = run.KernOf(next)
	}
	return c
}
