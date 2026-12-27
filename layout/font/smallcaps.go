package font

import (
	"math"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/uni"
)

// Caps are the small capitals a run sets text in (font-variant-caps). They
// are the font's capitals at a smaller size, as browsers synthesize them for
// fonts without small capitals of their own.
type Caps uint8

const (
	NoCaps       Caps = iota
	SmallCaps         // the letters that have a capital
	AllSmallCaps      // these, and everything else small, too
	Unicase           // everything but these small
)

// SmallCapsScale returns the size of small capitals in text of the given
// size, as a fraction of it: 0.7 of it, in whole device pixels, of which
// there are density to a px (Blink's CreateScaledFontData).
func SmallCapsScale(size, density float64) float64 {
	if !(size > 0) || !(density > 0) {
		return smallCapsScale
	}
	return math.Round(size*density*smallCapsScale) / density / size
}

const smallCapsScale = 0.7

// the kinds of text a run of small capitals sets apart: none kerns or
// ligates with the other
const (
	capsNone  = iota
	capsLower // letters that have a capital
	capsOther
)

// startCaps readies the run for the character c: its size, and nothing to
// kern with where its kind changes. It reports whether c is set small, and
// as its capital.
func (r *Run) startCaps(c rune) (small, upper bool) {
	kind := uint8(capsOther)
	if uni.HasUpper(c) {
		kind = capsLower
	}
	if r.CapsScale <= 0 {
		r.CapsScale = smallCapsScale
	}
	switch r.Caps {
	case SmallCaps:
		small = kind == capsLower
	case AllSmallCaps:
		small = true
	case Unicase:
		small = kind == capsOther
	}
	if kind != r.capsKind {
		r.Break()
		r.cx = nil
		r.capsKind = kind
		if r.capsFull == 0 {
			r.capsFull = r.size
		}
		if r.size = r.capsFull; small {
			r.size *= r.CapsScale
		}
		if r.f.comp == nil {
			r.scale = r.f.advanceScale(r.size)
		}
	}
	return small, kind == capsLower && r.Caps != Unicase
}

// capsGlyphs is Glyphs in small capitals.
func (r *Run) capsGlyphs(s string, out []Glyph) (gs []Glyph, n int, kern, adv float64) {
	c, n := utf8.DecodeRuneInString(s)
	small, upper := r.startCaps(c)
	caps := r.Caps
	r.Caps = NoCaps
	gs = out
	if upper {
		for n < len(s) {
			m, mn := utf8.DecodeRuneInString(s[n:])
			if !unicode.Is(unicode.M, m) {
				break
			}
			n += mn
		}
		up := uni.Upper(s[:n], r.Lang)
		for i := 0; i < len(up); {
			from := len(gs)
			var m int
			var k, a float64
			if gs, m, k, a = r.Glyphs(up[i:], gs); i == 0 {
				kern = k
			} else {
				adv += k - r.LetterSpacing // (one cluster)
			}
			for j := from; j < len(gs); j++ {
				gs[j].X += adv
			}
			adv += a
			i += m
		}
	} else {
		gs, n, kern, adv = r.Glyphs(s[:capsKindEnd(s)], gs)
	}
	r.Caps = caps
	if small {
		for j := len(out); j < len(gs); j++ {
			gs[j].Scale = r.CapsScale
		}
	}
	return gs, n, kern, adv
}

// capsKindEnd returns where the letters that have a capital start in s, or
// end when it starts with one: a ligature joins none across. (Far from the
// start it doesn't matter.)
func capsKindEnd(s string) int {
	first := true
	var lower bool
	for i, c := range s {
		if i > 64 {
			break
		}
		if c >= 0x300 && unicode.Is(unicode.M, c) {
			continue
		}
		if l := uni.HasUpper(c); first {
			first, lower = false, l
		} else if l != lower {
			return i
		}
	}
	return len(s)
}

// capsKernOf is KernOf in small capitals.
func (r *Run) capsKernOf(c rune) float64 {
	if lower := uni.HasUpper(c); lower != (r.capsKind == capsLower) {
		return 0
	} else if lower && r.Caps != Unicase {
		c, _ = utf8.DecodeRuneInString(uni.Upper(string(c), r.Lang))
	}
	caps := r.Caps
	r.Caps = NoCaps
	k := r.KernOf(c)
	r.Caps = caps
	return k
}

// At returns the size to draw g at in a run of the given size.
func (g Glyph) At(size float64) float64 {
	if g.Scale != 0 {
		size *= g.Scale
	}
	return g.Font.adjustedSize(size)
}
