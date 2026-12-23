package layout

import "strings"

// Soft hyphens (css-text-4 §6): a line that ends at one shows the
// hyphenate-character there, which its fragment has room for after its
// rectangle.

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
