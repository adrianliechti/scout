package font

import (
	"math"
	"unicode/utf8"
)

// Run measures text set in one font at one size, character by character
// or cluster by cluster, kerning each glyph against the one before it (in
// the same face of a composite).
//
// Cluster and GlyphCluster also join characters into the font's
// ligatures, within one face; Next and Glyph take one character and never
// do.
type Run struct {
	f     *Font
	scale float64 // of a font that is no composite
	size  float64
	// LetterSpacing is added after every character, WordSpacing after
	// every space (CSS letter-spacing and word-spacing).
	LetterSpacing, WordSpacing float64
	// Ligatures are the ligature features Cluster applies, DefaultFeatures
	// from NewRun. (Browsers turn the optional ones, Liga and Clig, off
	// under letter spacing unless font-feature-settings turns them on;
	// the caller decides.)
	Ligatures Features
	prev      uint16
	prevFace  *Font // the face of prev, in a composite
	joinPrev  bool  // the previous character joins the next (arabic.go)

	// Emoji is font-variant-emoji: which characters and sequences show as
	// emoji (emoji.go), set as one cluster in a color font.
	Emoji EmojiVariant
	// Lang is the text's language (BCP 47), whose glyph forms complex
	// scripts take (lang.go).
	Lang string
	// NoKern sets the run without kerning.
	NoKern bool
	// Caps sets the run in small capitals (smallcaps.go), CapsScale is
	// their size to the run's (0 is 0.7; SmallCapsScale).
	Caps      Caps
	capsKind  uint8 // the kind of the text before
	CapsScale float64
	capsFull  float64 // the size of the text that isn't small
	// Hinted rounds the advances of a run in one face to whole pixels
	// (Part.Hinted).
	Hinted bool
	// the faces other than the primary one that set glyphs, when tracked
	track bool
	used  []*Font
	ubuf  [8]ligUnit
	gbuf  [4]Glyph

	// the span of complex-script text being set and its next cluster
	// (complex.go), and the last character set (its context); cplx says
	// the run may set such text (a face of its font has its glyphs)
	cx   *complexSpan
	cxAt int32
	last rune
	cplx bool
	// the joining type of the last character that isn't transparent
	joinLast uint8
	joinPost uint8 // that of what follows the piece of text being set (SetRest)
	joinEnd  uint8 // that of what follows the text (SetContext)
	script   uint8 // the kind of the script around spaces and digits (unspaced)

	// words the layout engine shapes (context.go): whether the run may
	// have any, the word being set or looked up last, the span it is set
	// from and its next cluster, and what follows the piece of text being
	// set (SetRest)
	ctx     bool
	ctxFace *Font
	ctxOf   *context
	word    string
	rest    string
	sp      *complexSpan
	spAt    int32
	over    string // the rest of a ligature's text, in the next piece
}

// FreeTypeSizes has runs cut font sizes to 1/64 px, as FreeType does and so
// Chrome on Linux (not on a Mac): set before any text is measured, to
// compare layouts with one.
var FreeTypeSizes bool

// NewRun starts measuring text in f at size px.
func (f *Font) NewRun(size float64) Run {
	f.load()
	if FreeTypeSizes {
		size = math.Floor(size*64) / 64
	}
	r := Run{f: f, size: size, Ligatures: DefaultFeatures, cplx: true}
	if f.comp == nil {
		r.scale = f.advanceScale(size)
		r.ctx = f.contextual()
		r.cplx = f.complex || r.ctx
	} else {
		r.ctx = f.comp.contextual()
	}
	return r
}

// TrackFaces starts noting the faces other than the font's primary one
// that set glyphs (UsedFaces): the fallback fonts whose line metrics a
// line of line-height normal takes (Chrome's
// InlineBoxState::AccumulateUsedFonts).
func (r *Run) TrackFaces() { r.track, r.used = true, r.used[:0] }

// UsedFaces returns the faces noted since TrackFaces or the last call,
// and forgets them.
func (r *Run) UsedFaces() []*Font {
	u := r.used
	r.used = r.used[:0]
	return u
}

// use notes that face f set a glyph.
func (r *Run) use(f *Font) {
	if !r.track || r.f.comp == nil || f == r.f.comp.segs[r.f.comp.primary].Font {
		return
	}
	for _, u := range r.used {
		if u == f {
			return
		}
	}
	r.used = append(r.used, f)
}

// Font returns the run's font.
func (r *Run) Font() *Font { return r.f }

// Size returns the run's font size in px.
func (r *Run) Size() float64 { return r.size }

// Break ends kerning: the next rune isn't kerned against the previous one.
func (r *Run) Break() {
	r.prev, r.joinPrev, r.last, r.joinLast = 0, false, 0, joinU
	r.sp, r.word = nil, ""
}

// joined notes that c was set: whether the next letter joins to it (a
// mark leaves it as it was).
func (r *Run) joined(c rune) {
	if c < 0x0300 {
		r.joinPrev = false
		return
	}
	if jt := joiningType(c); jt != jtT {
		r.joinPrev = jt == jtD || jt == jtC
	}
}

// arabic sets the Arabic letter c (n bytes) that starts s in its joined
// form, when the face that has c has the form: ok false otherwise.
func (r *Run) arabic(c rune, n int, s string) (g Glyph, size int, kern, adv float64, ok bool) {
	form, size, ok := arabicForm(c, n, s, r.joinPrev)
	if !ok {
		return g, 0, 0, 0, false
	}
	f, scale := r.f, r.scale
	var seg *segment
	if f.comp != nil {
		f, seg = f.comp.pick(c)
		scale = f.advanceScale(r.size)
		r.use(f)
	}
	gi := f.glyph(form)
	if gi.g == 0 {
		return g, 0, 0, 0, false
	}
	g = Glyph{Font: f, ID: gi.g}
	if seg != nil {
		g.Bold, g.Oblique = seg.Bold, seg.Oblique
	}
	if r.kerns(f) {
		kern = float64(f.kern.kern(r.prev, gi.g)) * scale
	}
	r.prev, r.prevFace = gi.g, f
	adv = (float64(gi.adv) + f.advanceDelta(gi.g)) * scale
	r.joinPrev = size == n && joinsNext(c) // (a lam-alef ends with an alef)
	return g, size, kern, adv, true
}

// Ligating reports whether the run may join characters into ligatures:
// a face of its font has some of its features.
func (r *Run) Ligating() bool {
	if r.Ligatures == 0 {
		return false
	}
	if r.f.comp == nil {
		return ligating(r.f.lig, r.Ligatures)
	}
	for i := range r.f.comp.segs {
		if f := r.f.comp.segs[i].Font; f != nil && ligating(f.lig, r.Ligatures) {
			return true
		}
	}
	return false
}

func ligating(t *ligTable, feats Features) bool {
	if t == nil {
		return false
	}
	for i := range t.lookups {
		for _, ft := range t.lookups[i].feats {
			if ft&feats != 0 {
				return true
			}
		}
	}
	return false
}

// face returns the face of a composite that sets c, its glyph and the
// run's scale in it.
func (r *Run) face(c rune) (*Font, *segment, glyphInfo, float64) {
	f, s := r.f.comp.pick(c)
	return f, s, f.glyph(c), f.advanceScale(r.size)
}

// kerns reports whether the glyph of face f kerns against the previous
// one: a glyph of the same face.
func (r *Run) kerns(f *Font) bool {
	return r.prev != 0 && !r.NoKern && (r.f.comp == nil || r.prevFace == f) && f.kern.any
}

// Kerns reports whether the run may kern glyphs.
func (r *Run) Kerns() bool {
	if r.NoKern {
		return false
	}
	if r.f.comp == nil {
		return r.f.kern.any
	}
	for i := range r.f.comp.segs {
		if f := r.f.comp.segs[i].Font; f != nil && f.kern.any {
			return true
		}
	}
	return false
}

// KernOf returns the kerning of c against the previous rune, which its
// advance includes: 0 in a run it would start.
func (r *Run) KernOf(c rune) float64 {
	if r.prev == 0 || r.NoKern || r.leavesScript(c) {
		return 0
	}
	if r.Caps != NoCaps {
		return r.capsKernOf(c)
	}
	f, scale := r.f, r.scale
	if f.comp != nil {
		if r.prevFace == nil || !r.prevFace.kern.any {
			return 0
		}
		if f, _ = f.comp.pick(c); f != r.prevFace {
			return 0
		}
		scale = f.advanceScale(r.size)
	}
	if !f.kern.any {
		return 0
	}
	return float64(f.kern.kern(r.prev, f.glyph(c).g)) * scale
}

// Next returns the advance of c, including its kerning against the
// previous rune and letter and word spacing.
func (r *Run) Next(c rune) float64 {
	if r.f.comp != nil || r.Caps != NoCaps {
		_, kern, adv := r.Glyph(c)
		return kern + adv
	}
	r.joined(c)
	gi := r.f.glyph(c)
	if gi.g == 0 || c >= 0x34f && ignored(c) {
		if !kernsAcross(c) {
			r.prev = 0
		}
		w := Fallback(c) * r.size
		if w == 0 {
			return 0
		}
		return w + r.LetterSpacing
	}
	adv := float64(gi.adv) + r.f.advanceDelta(gi.g)
	if r.prev != 0 && !r.NoKern && r.f.kern.any {
		adv += float64(r.f.kern.kern(r.prev, gi.g))
	}
	r.prev = gi.g
	w := adv * r.scale
	w += r.LetterSpacing + r.f.tracking(r.size)
	if c == ' ' || c == 0xa0 {
		w += r.WordSpacing
	}
	return w
}

// Cluster measures the cluster that starts s (which isn't empty): its
// first character, or the characters a ligature joins (never past the end
// of s, nor across a space or tab, nor into another face of a composite).
// It returns the cluster's length in bytes and its advance, kerning and
// spacing included (a ligature's letter spacing once, as Chrome spaces
// clusters).
func (r *Run) Cluster(s string) (n int, w float64) {
	if r.f.comp != nil || r.Caps != NoCaps {
		_, n, kern, adv := r.GlyphCluster(s)
		return n, kern + adv
	}
	if r.cplx {
		// (apart: the calls would slow the path most text takes)
		return r.complexCluster(s)
	}
	c, n := rune(s[0]), 1
	if c >= utf8.RuneSelf {
		c, n = utf8.DecodeRuneInString(s)
		if arabicLetter(c) {
			if _, size, kern, adv, ok := r.arabic(c, n, s); ok {
				return size, kern + adv
			}
		}
		if c >= 0xa9 && mayStartEmoji(c, s) {
			if _, size, adv, ok := r.emoji(s, c, n, r.gbuf[:0]); ok {
				return size, adv
			}
		}
	} else if c <= '9' && len(s) > 1 && s[1] >= 0xe2 && mayStartEmoji(c, s) {
		if _, size, adv, ok := r.emoji(s, c, n, r.gbuf[:0]); ok {
			return size, adv
		}
	}
	gi := r.f.glyph(c)
	if t := r.f.lig; t != nil && r.Ligatures != 0 && int(gi.g) < len(t.role) && t.role[gi.g]&roleFirst != 0 {
		if u := r.ligature(r.f, s, gi); u.n > 0 {
			kern, adv := r.ligatureAdvance(r.f, r.scale, u)
			r.joinPrev = false
			return u.n, kern + adv
		}
	}
	r.joined(c)
	// (Next, inlined by hand: most text takes this path)
	if gi.g == 0 || c >= 0x34f && ignored(c) {
		if !kernsAcross(c) {
			r.prev = 0
		}
		if w = Fallback(c) * r.size; w == 0 {
			return n, 0
		}
		return n, w + r.LetterSpacing
	}
	adv := float64(gi.adv) + r.f.advanceDelta(gi.g)
	if r.prev != 0 && !r.NoKern && r.f.kern.any {
		adv += float64(r.f.kern.kern(r.prev, gi.g))
	}
	r.prev = gi.g
	w = adv*r.scale + r.LetterSpacing + r.f.tracking(r.size)
	if c == ' ' || c == 0xa0 {
		w += r.WordSpacing
	}
	return n, w
}

// GlyphCluster is Cluster for drawing: it returns the cluster's glyph
// (ID 0 for a character the fonts lack), its length in bytes, its kerning
// against the glyph before (drawn at the pen position plus kern) and its
// advance. A cluster set as several glyphs (Glyphs) returns its first.
func (r *Run) GlyphCluster(s string) (g Glyph, n int, kern, adv float64) {
	gs, n, kern, adv := r.Glyphs(s, r.gbuf[:0])
	if len(gs) > 0 {
		g = gs[0]
	}
	return g, n, kern, adv
}

// Glyphs is Cluster for drawing: it appends the cluster's glyphs to out
// (one, ID 0 for a character the fonts lack, but an emoji sequence its
// font forms no ligature of sets as several, each at its X from the
// cluster's pen position) and returns them with the cluster's length in
// bytes, its kerning against the glyph before (the cluster is drawn at
// the pen position plus kern) and its advance.
func (r *Run) Glyphs(s string, out []Glyph) (gs []Glyph, n int, kern, adv float64) {
	if r.Caps != NoCaps {
		return r.capsGlyphs(s, out)
	}
	if r.LetterSpacing != 0 && r.cplx && r.unspaced(s) {
		ls := r.LetterSpacing
		r.LetterSpacing = 0
		gs, n, kern, adv = r.Glyphs(s, out)
		r.LetterSpacing = ls
		return gs, n, kern, adv
	}
	if r.cplx && r.mayComplex(s) {
		if cl, sp, space, adv, ok := r.complexText(s); ok {
			if cl == nil {
				return append(out, space), 1, 0, adv
			}
			return sp.clusterGlyphs(cl, out), cl.n, 0, adv
		}
	}
	if r.ctx {
		if gs, n, kern, adv, ok := r.contextGlyphs(s, out); ok {
			return gs, n, kern, adv
		}
	}
	c, n := rune(s[0]), 1
	if c >= utf8.RuneSelf {
		c, n = utf8.DecodeRuneInString(s)
		if arabicLetter(c) {
			if g, size, kern, adv, ok := r.arabic(c, n, s); ok {
				return append(out, g), size, kern, adv
			}
		}
	}
	if (c >= 0xa9 || c <= '9' && len(s) > 1 && s[1] >= 0xe2) && mayStartEmoji(c, s) {
		if gs, size, adv, ok := r.emoji(s, c, n, out); ok {
			return gs, size, 0, adv
		}
	}
	if r.leavesScript(c) {
		r.prev = 0
	}
	f, scale := r.f, r.scale
	var seg *segment
	if f.comp != nil {
		f, seg = f.comp.pick(c)
		scale = f.advanceScale(r.size)
	}
	if t := f.lig; t != nil && r.Ligatures != 0 {
		if gi := f.glyph(c); int(gi.g) < len(t.role) && t.role[gi.g]&roleFirst != 0 {
			if u := r.ligature(f, s, gi); u.n > 0 {
				kern, adv := r.ligatureAdvance(f, scale, u)
				r.joinPrev = false
				g := Glyph{Font: f, ID: u.g, X: f.tracking(r.size) / 2}
				if seg != nil {
					g.Bold, g.Oblique = seg.Bold, seg.Oblique
					r.use(f)
				}
				return append(out, g), u.n, kern, adv
			}
		}
	}
	g, kern, adv := r.Glyph(c)
	if r.cplx {
		r.noteContext(c)
	}
	return append(out, g), n, kern, adv
}

// emoji sets the emoji presentation sequence that starts s (with c, cn
// bytes long) as one cluster: in the face that sets it (the run's, or a
// composite's pickEmoji), its characters joined by the face's ligatures
// (shapeCluster). It appends the cluster's glyphs to out and returns its
// length and advance (letter spacing once); ok is false for text that
// is no such sequence, or that no face has.
func (r *Run) emoji(s string, c rune, cn int, out []Glyph) (gs []Glyph, n int, adv float64, ok bool) {
	n, emoji := emojiSequence(s, c, cn, r.Emoji)
	if !emoji {
		return out, 0, 0, false
	}
	seq := s[:n]
	f, hinted := r.f, r.Hinted
	var seg *segment
	if f.comp != nil {
		if f, seg = f.comp.pickEmoji(seq, c); f == nil {
			return out, 0, 0, false
		}
		hinted = seg.Hinted
	} else if f.glyph(c).g == 0 {
		return out, 0, 0, false
	}
	units := f.shapeCluster(seq, r.Ligatures, r.ubuf[:0])
	scale := f.advanceScale(r.size)
	x := 0.0
	start := len(out)
	for _, u := range units {
		if u.ign {
			continue // a joiner or variation selector no ligature took
		}
		a := (float64(u.adv) + f.advanceDelta(u.g)) * scale
		if u.g == 0 {
			a = Fallback(c) * r.size
		}
		if hinted {
			a = math.Round(a)
		}
		g := Glyph{Font: f, ID: u.g, X: x}
		if seg != nil {
			g.Bold, g.Oblique = seg.Bold, seg.Oblique
		}
		out = append(out, g)
		x += a
	}
	if len(out) == start {
		return out, 0, 0, false
	}
	r.prev, r.prevFace, r.joinPrev = 0, nil, false
	if seg != nil {
		r.use(f)
	}
	return out, n, x + r.LetterSpacing, true
}

// maxLigatureWindow bounds the characters shaped together to find the
// ligature at a position.
const maxLigatureWindow = 16

// ligature returns the ligature of face f that starts s, whose first
// character has the glyph gi, one some ligature starts with (n 0 for
// none). The run's lookups are applied in order, each over the characters
// from there that some ligature has, as HarfBuzz applies them to a whole
// text: the text before s ends no ligature inside s (s starts a cluster),
// and no ligature crosses a character no ligature has, or one another face
// of a composite sets.
func (r *Run) ligature(f *Font, s string, gi glyphInfo) ligUnit {
	t := f.lig
	c, _ := utf8.DecodeRuneInString(s)
	sc := scriptOf(c)
	var buf [maxLigatureWindow]ligUnit
	u := buf[:0]
	for i := 0; i < len(s) && len(u) < len(buf); {
		cr, cn := rune(s[i]), 1
		if cr >= utf8.RuneSelf {
			cr, cn = utf8.DecodeRuneInString(s[i:])
		}
		if i > 0 {
			if cr == ' ' || cr == '\t' {
				break
			}
			if r.f.comp != nil {
				if pf, _ := r.f.comp.pick(cr); pf != f {
					break
				}
			}
			gi = f.glyph(cr)
			if gi.g == 0 || int(gi.g) >= len(t.role) || t.role[gi.g] == 0 {
				break
			}
		}
		u = append(u, ligUnit{g: gi.g, adv: gi.adv, n: cn, chars: 1})
		i += cn
	}
	first := u[0].g
	for i := range t.lookups {
		if lk := &t.lookups[i]; lk.feats[sc]&r.Ligatures != 0 {
			u = lk.apply(u)
		}
	}
	if u[0].chars == 1 && u[0].g == first {
		return ligUnit{}
	}
	return u[0]
}

// ligatureAdvance kerns a ligature's glyph of face f against the glyph
// before it and returns its kerning and advance.
func (r *Run) ligatureAdvance(f *Font, scale float64, u ligUnit) (kern, adv float64) {
	if r.kerns(f) {
		kern = float64(f.kern.kern(r.prev, u.g)) * scale
	}
	r.prev, r.prevFace = u.g, f
	return kern, (float64(u.adv)+f.advanceDelta(u.g))*scale + r.LetterSpacing + f.tracking(r.size)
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
	return float64(fa.kern.kern(ga, gb)) * fa.adjustedSize(size) / fa.upem
}

// SplitKerning reports whether the face setting c uses legacy 'kern'
// pairs. HarfBuzz distributes these over both glyph advances, unlike
// a GPOS adjustment to the first glyph.
func (f *Font) SplitKerning(c rune) bool {
	f.load()
	if f.comp != nil {
		f, _ = f.comp.pick(c)
	}
	return f.kern.legacy
}

// Advance returns the advance of a single rune at size px (no kerning).
func (f *Font) Advance(c rune, size float64) float64 {
	return f.advance(c, size, true)
}

// UntrackedAdvance returns the font metric before any size-dependent
// tracking. Text controls use this to size columns.
func (f *Font) UntrackedAdvance(c rune, size float64) float64 {
	return f.advance(c, size, false)
}

func (f *Font) advance(c rune, size float64, track bool) float64 {
	f.load()
	if f.comp != nil {
		f, _ = f.comp.pick(c)
	}
	gi := f.glyph(c)
	if gi.g == 0 {
		return Fallback(c) * size
	}
	adv := (float64(gi.adv) + f.advanceDelta(gi.g)) * f.advanceScale(size)
	if track {
		adv += f.tracking(size)
	}
	return adv
}

// Measure returns the width of s at size px, with the font's default
// ligatures.
func (f *Font) Measure(s string, size float64) float64 {
	r := f.NewRun(size)
	w := 0.0
	for i := 0; i < len(s); {
		n, cw := r.Cluster(s[i:])
		w += cw
		i += n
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

// ignored reports whether nothing shows c, whatever glyph a font has for
// it (Unicode's Default_Ignorable_Code_Point, those that occur in text).
func ignored(c rune) bool {
	return c >= 0xad && (c == 0xad || c == 0x34f || c >= 0x200b && c <= 0x200f || c >= 0x202a && c <= 0x202e ||
		c >= 0x2060 && c <= 0x206f || c >= 0xfe00 && c <= 0xfe0f || c == 0xfeff)
}

// kernsAcross reports whether the characters around c, one ignored, kern
// with each other: HarfBuzz passes over all but the zero-width non-joiner.
func kernsAcross(c rune) bool { return c != 0x200c && ignored(c) }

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
	// X and Y are the glyph's offset from its cluster's pen position on
	// the baseline (Run.Glyphs; Y down), in px
	X, Y float64
	// Scale is the glyph's size to its run's, 0 the same (small capitals;
	// At).
	Scale float64
}

// Glyph returns the glyph of c with its kerning against the previous rune
// and its advance (letter and word spacing included), advancing the run:
// the glyph is drawn at the pen position plus kern.
func (r *Run) Glyph(c rune) (g Glyph, kern, adv float64) {
	if r.Caps != NoCaps {
		g, _, kern, adv = r.GlyphCluster(string(c))
		return g, kern, adv
	}
	r.joined(c)
	f, scale := r.f, r.scale
	var gi glyphInfo
	hinted := r.Hinted
	if f.comp == nil {
		gi = f.glyph(c)
	} else {
		var s *segment
		f, s, gi, scale = r.face(c)
		g.Bold, g.Oblique, hinted = s.Bold, s.Oblique, s.Hinted
		if gi.g != 0 {
			r.use(f)
		}
	}
	g.Font = f
	if gi.g == 0 || c >= 0x34f && ignored(c) {
		if !kernsAcross(c) {
			r.prev = 0
		}
		w := Fallback(c) * r.size
		if w == 0 {
			return g, 0, 0
		}
		return g, 0, w + r.LetterSpacing
	}
	if r.kerns(f) {
		kern = float64(f.kern.kern(r.prev, gi.g)) * scale
	}
	r.prev, r.prevFace = gi.g, f
	g.ID = gi.g
	adv = (float64(gi.adv) + f.advanceDelta(gi.g)) * scale
	if hinted {
		adv = math.Round(adv)
	}
	tracking := f.tracking(r.size)
	g.X = tracking / 2
	adv += r.LetterSpacing + tracking
	if c == ' ' || c == 0xa0 {
		adv += r.WordSpacing
	}
	return g, kern, adv
}
