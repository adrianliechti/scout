package font

// Run measures text set in one font at one size, rune by rune, kerning each
// glyph against the one before it (in the same face of a composite).
type Run struct {
	f     *Font
	scale float64
	size  float64
	// LetterSpacing is added after every character, WordSpacing after
	// every space (CSS letter-spacing and word-spacing).
	LetterSpacing, WordSpacing float64
	prev                       uint16
	prevFace                   *Font
}

// NewRun starts measuring text in f at size px.
func (f *Font) NewRun(size float64) Run {
	f.load()
	r := Run{f: f, size: size}
	if f.comp == nil {
		r.scale = size / f.upem
	}
	return r
}

// Font returns the run's font.
func (r *Run) Font() *Font { return r.f }

// Size returns the run's font size in px.
func (r *Run) Size() float64 { return r.size }

// Break ends kerning: the next rune isn't kerned against the previous one.
func (r *Run) Break() { r.prev = 0 }

// face returns the face of a composite that sets c, its glyph and the
// run's scale in it.
func (r *Run) face(c rune) (*Font, *segment, glyphInfo, float64) {
	f, s := r.f.comp.pick(c)
	return f, s, f.glyph(c), r.size / f.upem
}

// Next returns the advance of c, including its kerning against the
// previous rune and letter and word spacing.
func (r *Run) Next(c rune) float64 {
	if r.f.comp != nil {
		_, kern, adv := r.Glyph(c)
		return kern + adv
	}
	gi := r.f.glyph(c)
	if gi.g == 0 {
		r.prev = 0
		w := Fallback(c) * r.size
		if w == 0 {
			return 0
		}
		return w + r.LetterSpacing
	}
	adv := float64(gi.adv)
	if r.prev != 0 && len(r.f.kern.subs) > 0 {
		adv += float64(r.f.kern.kern(r.prev, gi.g))
	}
	r.prev = gi.g
	w := adv * r.scale
	w += r.LetterSpacing
	if c == ' ' || c == 0xa0 {
		w += r.WordSpacing
	}
	return w
}

// Kern returns the kerning between two runes at size px.
func (f *Font) Kern(a, b rune, size float64) float64 {
	f.load()
	fa, fb := f, f
	if f.comp != nil {
		fa, _ = f.comp.pick(a)
		fb, _ = f.comp.pick(b)
		if fa != fb {
			return 0
		}
	}
	ga, gb := fa.glyph(a).g, fb.glyph(b).g
	if ga == 0 || gb == 0 {
		return 0
	}
	return float64(fa.kern.kern(ga, gb)) * size / fa.upem
}

// Advance returns the advance of a single rune at size px (no kerning).
func (f *Font) Advance(c rune, size float64) float64 {
	f.load()
	if f.comp != nil {
		f, _ = f.comp.pick(c)
	}
	gi := f.glyph(c)
	if gi.g == 0 {
		return Fallback(c) * size
	}
	return float64(gi.adv) * size / f.upem
}

// Measure returns the width of s at size px.
func (f *Font) Measure(s string, size float64) float64 {
	r := f.NewRun(size)
	w := 0.0
	for _, c := range s {
		w += r.Next(c)
	}
	return w
}

// Fallback returns the advance in em of a rune no embedded font has:
// zero for invisible and combining characters, an em for East Asian wide
// ones (CJK, Hangul, Kana, emoji), a little over half an em otherwise.
func Fallback(c rune) float64 {
	switch {
	case IsZeroWidth(c):
		return 0
	case IsWide(c):
		return 1
	}
	return 0.55
}

// IsZeroWidth reports whether c renders with no advance: format and
// combining characters, variation selectors.
func IsZeroWidth(c rune) bool {
	switch {
	case c < 0x20, c >= 0x7f && c < 0xa0:
		return c != '\t'
	case c == 0xad, c >= 0x200b && c <= 0x200f, c >= 0x2028 && c <= 0x202e, c >= 0x2060 && c <= 0x206f,
		c == 0xfeff, c >= 0xfe00 && c <= 0xfe0f, c >= 0xe0100 && c <= 0xe01ef, c >= 0xe0000 && c <= 0xe007f:
		return true
	case c >= 0x300 && c <= 0x36f, c >= 0x1ab0 && c <= 0x1aff, c >= 0x1dc0 && c <= 0x1dff,
		c >= 0x20d0 && c <= 0x20ff, c >= 0xfe20 && c <= 0xfe2f:
		return true
	}
	return false
}

// IsWide reports whether c is an East Asian wide or fullwidth character
// (or an emoji), set an em wide.
func IsWide(c rune) bool {
	switch {
	case c < 0x1100:
		return false
	case c <= 0x115f, c >= 0x2e80 && c <= 0xa4cf && c != 0x303f, c >= 0xac00 && c <= 0xd7a3,
		c >= 0xf900 && c <= 0xfaff, c >= 0xfe30 && c <= 0xfe4f, c >= 0xff00 && c <= 0xff60,
		c >= 0xffe0 && c <= 0xffe6, c >= 0x1f300 && c <= 0x1f64f, c >= 0x1f900 && c <= 0x1f9ff,
		c >= 0x1f680 && c <= 0x1f6ff, c >= 0x2600 && c <= 0x27bf, c >= 0x1fa70 && c <= 0x1faff,
		c >= 0x20000 && c <= 0x3fffd:
		return true
	}
	return false
}

// IsCJK reports whether c is an ideograph or kana, characters between which
// a line may break.
func IsCJK(c rune) bool {
	return c >= 0x2e80 && c <= 0x9fff && c != 0x303f || c >= 0xf900 && c <= 0xfaff ||
		c >= 0xff00 && c <= 0xff60 || c >= 0x20000 && c <= 0x3fffd || c >= 0xac00 && c <= 0xd7a3
}

// Glyph is a glyph a run sets: its face, its index there (0: the fonts
// lack the character) and the styles to synthesize when drawing it.
type Glyph struct {
	Font          *Font
	ID            uint16
	Bold, Oblique bool
}

// Glyph returns the glyph of c with its kerning against the previous rune
// and its advance (letter and word spacing included), advancing the run:
// the glyph is drawn at the pen position plus kern.
func (r *Run) Glyph(c rune) (g Glyph, kern, adv float64) {
	f, scale := r.f, r.scale
	var gi glyphInfo
	if f.comp == nil {
		gi = f.glyph(c)
	} else {
		var s *segment
		f, s, gi, scale = r.face(c)
		g.Bold, g.Oblique = s.Bold, s.Oblique
	}
	g.Font = f
	if gi.g == 0 {
		r.prev = 0
		w := Fallback(c) * r.size
		if w == 0 {
			return g, 0, 0
		}
		return g, 0, w + r.LetterSpacing
	}
	if r.prev != 0 && r.prevFace == f && len(f.kern.subs) > 0 {
		kern = float64(f.kern.kern(r.prev, gi.g)) * scale
	}
	r.prev, r.prevFace = gi.g, f
	g.ID = gi.g
	adv = float64(gi.adv)*scale + r.LetterSpacing
	if c == ' ' || c == 0xa0 {
		adv += r.WordSpacing
	}
	return g, kern, adv
}
