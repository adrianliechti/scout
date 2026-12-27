package layout

import (
	"github.com/adrianliechti/scout/internal/grapheme"
	"unicode/utf8"

	"github.com/adrianliechti/scout/layout/font"
)

// Text in vertical lines (css-writing-modes-4 §5): with text-orientation:
// mixed, the characters UAX #50 sets upright (CJK, kana, fullwidth
// forms...) advance by their vertical advance, the others are turned 90°
// clockwise and advance by their width; upright sets every character
// upright, sideways (and the sideways-* writing modes) none.

// uprightText reports whether text of style st may have upright
// characters.
func uprightText(st *Style) bool {
	wm := st.WritingMode
	return (wm == VerticalRL || wm == VerticalLR) && st.TextOrientation != OrientSideways
}

// Combined reports whether text of the style is set by
// text-combine-upright: all, in vertical-rl and vertical-lr.
func (s *Style) Combined() bool { return s.TextCombine && uprightText(s) }

func combined(st *Style) bool { return st.Combined() }

// Upright reports whether character c of text in style st is set
// upright in a vertical line, its glyph g in its face f. As in Blink
// (Character::IsUprightInMixedVertical), the characters UAX #50 turns
// only when the font has no vertical alternate (Tr) are set upright
// whatever the font has.
func Upright(st *Style, c rune, f *font.Font, g uint16) bool {
	if !uprightText(st) {
		return false
	}
	return st.TextOrientation == OrientUpright || font.VerticalOrientation(c) != font.OrientR
}

// verticalCluster is font.Run's Cluster for text set in a vertical line
// with upright characters: an upright character advances by its vertical
// advance (and letter spacing).
func verticalCluster(run *font.Run, st *Style, s string) (int, float64) {
	c, _ := utf8.DecodeRuneInString(s)
	if c < 0xa7 && st.TextOrientation != OrientUpright {
		return run.Cluster(s) // (sideways)
	}
	before := *run
	g, n, _, _ := run.GlyphCluster(s)
	if g.ID == 0 || !Upright(st, c, g.Font, g.ID) {
		*run = before
		return run.Cluster(s)
	}
	// no kerning across an upright glyph; its advance is that of the
	// glyph HarfBuzz substitutes for it
	run.Break()
	id := g.Font.VerticalGlyph(c, g.ID)
	w := g.Font.VerticalAdvance(id, g.At(run.Size())) + run.LetterSpacing
	if c == ' ' || c == 0xa0 || c == 0x3000 {
		w += run.WordSpacing
	}
	return n, w
}

// LineLength returns the length of s on a line of style st, set in font
// f at size (CSS px): its width, in vertical text with the vertical
// advances of the characters set upright, as form controls lay out their
// text.
func LineLength(st *Style, f *font.Font, size float64, s string) float64 {
	run := st.NewRun(f, size)
	vert := uprightText(st)
	w := 0.0
	for pos := 0; pos < len(s); {
		n, cw := clusterIn(&run, st, vert, s[pos:])
		w += cw
		pos += n
	}
	return w
}

// graphemeIn is clusterIn for as many clusters as the user-perceived
// character that starts s has: a line never breaks before a mark.
func graphemeIn(run *font.Run, st *Style, vertical bool, s string) (n int, w float64) {
	for g := grapheme.Next(s); n < g; {
		cn, cw := clusterIn(run, st, vertical, s[n:])
		n += cn
		w += cw
	}
	return n, w
}

// clusterIn measures the cluster that starts s in style st: vertical
// advances for upright characters of vertical text.
func clusterIn(run *font.Run, st *Style, vertical bool, s string) (int, float64) {
	if vertical {
		return verticalCluster(run, st, s)
	}
	return run.Cluster(s)
}
