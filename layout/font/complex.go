package font

import (
	"math"
	"unicode/utf8"
)

// Complex scripts in runs: text in a script whose shaping needs the
// layout engine (otshape.go) is shaped a span at a time, a span being
// the characters from a cluster's start that one face sets in that
// script (with the joiners and punctuation between them), up to a space
// or the end of the text measured, as Chrome shapes a run of one script
// and font. Run.Cluster and Run.Glyphs then return the span's clusters
// one by one: the glyphs HarfBuzz would give each cluster (a syllable
// whose characters were reordered or joined is one), with their offsets.
// Other text keeps the character-by-character path.

// complexScript returns the script of c when it is shaped by the engine,
// nil otherwise.
func complexScript(c rune) *otScript {
	if c < 0x0900 || c > 0x0eff {
		switch {
		case c < 0x0900:
			return joiningScript(c)
		case c < 0x1000:
			return nil
		case c <= 0x109f, c >= 0xa9e0 && c <= 0xa9ff, c >= 0xaa60 && c <= 0xaa7f:
			return scriptMyanmar
		case c >= 0x1780 && c <= 0x17ff, c >= 0x19e0 && c <= 0x19ff:
			return scriptKhmer
		case c >= 0xa8e0 && c <= 0xa8ff:
			return scriptDevanagari // Devanagari Extended
		case c == 0xa9cf:
			return nil // the Javanese pangrangkep: Common
		case c >= 0xfb50 && c <= 0xfdff, c >= 0xfe70 && c <= 0xfefc:
			return scriptArabic // presentation forms
		}
		return useScriptOf(c)
	}
	switch c >> 7 {
	case 0x0900 >> 7:
		if c == 0x0964 || c == 0x0965 {
			return nil // dandas: Common, for all Indic scripts
		}
		return scriptDevanagari
	case 0x0980 >> 7:
		return scriptBengali
	case 0x0a00 >> 7:
		return scriptGurmukhi
	case 0x0a80 >> 7:
		return scriptGujarati
	case 0x0b00 >> 7:
		return scriptOriya
	case 0x0b80 >> 7:
		return scriptTamil
	case 0x0c00 >> 7:
		return scriptTelugu
	case 0x0c80 >> 7:
		return scriptKannada
	case 0x0d00 >> 7:
		return scriptMalayalam
	case 0x0d80 >> 7:
		return scriptSinhala
	case 0x0e00 >> 7:
		if c == 0x0e3f {
			return nil // the baht sign: Common
		}
		return scriptThai
	}
	return scriptLao
}

// IsComplex reports whether c is of a script runs shape with the layout
// engine (cluster by cluster, a cluster possibly several glyphs with
// offsets: Run.Glyphs).
func IsComplex(c rune) bool { return complexScript(c) != nil }

// spanCommon reports whether c may continue a span of a complex script
// (in its face): joiners and the dotted circle (in any face), Vedic
// signs, dandas, digits and punctuation, which Chrome's script
// itemization gives the script around them.
func spanCommon(c rune, sc *otScript) (anyFace, ok bool) {
	switch {
	case c == 0x200c || c == 0x200d || c == 0x25cc:
		return true, true
	case c >= 0x1cd0 && c <= 0x1cff, c == 0x0964 || c == 0x0965:
		return false, true
	case c < 0x80:
		return false, c > ' ' && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
	case c >= 0x2010 && c <= 0x2027 || c >= 0x2030 && c <= 0x205e:
		return false, true
	}
	return false, false
}

// fallsBack reports whether a composite sets c, picked in segment seg,
// in a fallback font: Chrome sets the characters its fonts lack in the
// fallback font it found for the first of them, where that font has
// them (HarfBuzzShaper reshapes all .notdef ranges of a run with each
// fallback font in turn), so a span's fallback font takes them too.
func (r *Run) fallsBack(c rune, seg *segment) bool {
	return seg.Dynamic != nil || seg == &r.f.comp.segs[len(r.f.comp.segs)-1] && seg.Font.glyph(c).g == 0
}

// complexSpan is a span shaped, its clusters measured and drawn from it.
type complexSpan struct {
	text     string // the span
	stop     rune   // the character after it in the text shaped, -1: none
	face     *Font
	seg      *segment
	script   *otScript
	lang     [2]uint32
	disabled Features
	clusters []complexCluster
	glyphs   []Glyph
}

type complexCluster struct {
	off, n int     // byte range in text
	adv    float64 // px
	g0, g1 int     // its glyphs
}

// keepsContext reports whether c, set outside a span, leaves the run in
// the script of the span before it: spaces, digits and punctuation, which
// Chrome's script itemization gives the script before them.
func keepsContext(c rune) bool {
	if c < 0x80 {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
	}
	return c >= 0xa0 && c < 0xc0 && c != 0xaa && c != 0xba || c >= 0x2000 && c <= 0x206f
}

// mayComplex reports whether s may start a cluster complexText sets: a
// span is being set, or s starts with a character from U+0600 on (bytes
// from d8 on), an ASCII digit or punctuation (the test is inlined in the
// runs' paths, which most text takes).
func (r *Run) mayComplex(s string) bool {
	b := s[0]
	return r.cx != nil || b >= 0xd8 || b > ' ' && b < 'A' || b > 'Z' && b < 'a' || b > 'z' && b < 0x80
}

// complexCluster is Cluster for a run that may set complex-script text
// (and a font that is no composite): the cluster complexText sets, else
// the character.
func (r *Run) complexCluster(s string) (n int, w float64) {
	if r.LetterSpacing != 0 && r.unspaced(s) {
		ls := r.LetterSpacing
		r.LetterSpacing = 0
		n, w = r.complexCluster(s)
		r.LetterSpacing = ls
		return n, w
	}
	if r.mayComplex(s) {
		if cl, _, _, adv, ok := r.complexText(s); ok {
			if cl == nil {
				return 1, adv // a space
			}
			return cl.n, adv
		}
	}
	// (the character as Cluster sets it, through Glyphs)
	_, n, kern, adv := r.Glyphs(s, r.gbuf[:0])
	return n, kern + adv
}

// leavesScript reports whether c is of another script than the spaces and
// punctuation before it, which are in that of a span: Chrome shapes them
// apart, without kerning between them.
func (r *Run) leavesScript(c rune) bool { return r.cx != nil && !keepsContext(c) }

// noteContext notes c, set outside a span: the context of the next span,
// and the end of the script of the span before when c is of another.
func (r *Run) noteContext(c rune) {
	r.last = c
	if t := joiningTypeOf(c); t != joinT {
		r.joinLast = t
	}
	if r.cx != nil && !keepsContext(c) {
		r.cx = nil
	}
}

// complexText sets the cluster of complex-script text that starts s:
// the next cluster of the span being set, a cluster of a span shaped now
// (complex-script text, or digits and punctuation in the script of the
// text before or after them), or a space after a span (cl nil, its
// glyph space). ok is false for other text.
func (r *Run) complexText(s string) (cl *complexCluster, sp *complexSpan, space Glyph, adv float64, ok bool) {
	if r.cx != nil && int(r.cxAt) < len(r.cx.clusters) {
		if cl, sp := r.spanNext(s); cl != nil {
			return cl, sp, space, cl.adv, true
		}
	}
	c, n := rune(s[0]), 1
	switch {
	case c >= utf8.RuneSelf:
		if c, n = utf8.DecodeRuneInString(s); c < 0x0600 {
			return nil, nil, space, 0, false
		}
	case c == ' ':
		if r.cx == nil {
			return nil, nil, space, 0, false
		}
		space, adv, ok = r.complexSpace()
		return nil, nil, space, adv, ok
	case c < ' ', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return nil, nil, space, 0, false
	default:
		if r.cx == nil && !r.leadsComplex(s) {
			return nil, nil, space, 0, false
		}
	}
	if cl, sp, ok = r.complex(s, c, n); !ok {
		return nil, nil, space, 0, false
	}
	return cl, sp, space, cl.adv, true
}

// leadsComplex reports whether the ASCII digits and punctuation that
// start s lead to complex-script text in the same face (Chrome's script
// itemization gives them the script after them; a face's features may
// differ by script).
func (r *Run) leadsComplex(s string) bool {
	if len(s) < 2 {
		return false
	}
	if a, ok := spanCommon(rune(s[0]), nil); !ok || a {
		return false
	}
	if r.f.comp != nil {
		if cf, _ := r.f.comp.pick(rune(s[0])); !cf.complex {
			return false
		}
	}
	for i := 1; i < len(s); {
		if s[i] < 0x80 {
			if c := rune(s[i]); c <= ' ' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
				return false
			}
			i++
			continue
		}
		d, dn := utf8.DecodeRuneInString(s[i:])
		if complexScript(d) != nil {
			if r.f.comp == nil {
				return true
			}
			df, _ := r.f.comp.pick(d)
			cf, _ := r.f.comp.pick(rune(s[0]))
			return df == cf
		}
		if _, ok := spanCommon(d, nil); !ok {
			return false
		}
		i += dn
	}
	return false
}

// complexSpace returns the glyph and advance of a space that follows a
// span in its face: set in the span's script, as Chrome shapes the
// spaces between words of one script and font (a font may substitute
// the space in a script).
func (r *Run) complexSpace() (Glyph, float64, bool) {
	sp := r.cx
	f := sp.face
	var seg *segment
	if r.f.comp != nil {
		var sf *Font
		if sf, seg = r.f.comp.pick(' '); sf != f {
			return Glyph{}, 0, false
		}
	} else if r.f != f {
		return Glyph{}, 0, false
	}
	g, a := f.spaceGlyph(sp.script, sp.lang, sp.disabled)
	gl := Glyph{Font: f, ID: g}
	if seg != nil {
		gl.Bold, gl.Oblique = seg.Bold, seg.Oblique
	}
	adv := (float64(a)+f.advanceDelta(g))*f.advanceScale(r.size) + r.LetterSpacing + r.WordSpacing + f.tracking(r.size)
	r.prev, r.prevFace, r.last, r.joinLast = 0, nil, ' ', joinU
	return gl, adv, true
}

// complex returns the cluster of complex-script text that starts s, with
// c (n bytes) its first character, from the span the run is setting or a
// span it shapes now. ok is false when c is not shaped so; c may be a
// digit or punctuation that leads to such text (leadsComplex).
func (r *Run) complex(s string, c rune, n int) (cl *complexCluster, sp *complexSpan, ok bool) {
	if r.cx != nil && int(r.cxAt) < len(r.cx.clusters) {
		if cl, sp := r.spanNext(s); cl != nil {
			return cl, sp, true
		}
	}
	sc := complexScript(c)
	context := false
	if sc == nil {
		// digits and punctuation: in the script of the span before them,
		// else of the text after them in the word (Chrome's script
		// itemization)
		if _, ok := spanCommon(c, nil); !ok {
			return nil, nil, false
		}
		if r.cx != nil {
			sc, context = r.cx.script, true
		}
		for i := n; i < len(s) && sc == nil; {
			d, dn := utf8.DecodeRuneInString(s[i:])
			if sc = complexScript(d); sc == nil {
				if _, ok := spanCommon(d, nil); !ok {
					break
				}
			}
			i += dn
		}
		if sc == nil {
			return nil, nil, false
		}
	}
	f := r.f
	var seg *segment
	if f.comp != nil {
		f, seg = f.comp.pick(c)
		if context && f != r.cx.face && r.fallsBack(c, seg) && r.cx.face.glyph(c).g != 0 {
			f, seg = r.cx.face, r.cx.seg
		}
	}
	if f == nil || f.glyph(c).g == 0 || context && f != r.cx.face || sc.joins && !f.joinsForms(sc) {
		return nil, nil, false
	}
	// the span
	end := n
	stop := rune(-1)
	for end < len(s) {
		d, dn := utf8.DecodeRuneInString(s[end:])
		anyFace := false
		if complexScript(d) != sc {
			var ok bool
			if anyFace, ok = spanCommon(d, sc); !ok {
				stop = d
				break
			}
		}
		if !anyFace && r.f.comp != nil {
			if df, dseg := r.f.comp.pick(d); df != f && !(r.fallsBack(d, dseg) && f.glyph(d).g != 0) {
				stop = d
				break
			}
		}
		end += dn
	}
	jc := joinCtx{pre: r.joinLast}
	if sc.joins {
		var ok bool
		if jc.post, ok = joinContext(s[end:]); !ok {
			jc.post = r.joinPost
		}
	}
	sp = r.shapeSpan(s[:end], f, seg, sc, jc)
	sp.stop = stop
	r.cx, r.cxAt = sp, 1
	return &sp.clusters[0], sp, true
}

// shapeSpan shapes a span of script sc in face f.
func (r *Run) shapeSpan(text string, f *Font, seg *segment, sc *otScript, jc joinCtx) *complexSpan {
	disabled := r.disabled()
	lang := otLanguage(r.Lang)
	gs := f.shapeCached(text, r.last, jc, sc, lang, disabled)
	rtl := sc.rtl && !numericSpan(text)
	sp := &complexSpan{text: text, face: f, seg: seg, script: sc, lang: lang, disabled: disabled,
		glyphs: make([]Glyph, len(gs))}
	scale := f.advanceScale(r.size)
	var bold, oblique bool
	if seg != nil {
		bold, oblique = seg.Bold, seg.Oblique
	}
	track := f.tracking(r.size)
	spacing := r.LetterSpacing + track
	for i := 0; i < len(gs); {
		// a cluster: the glyphs of one cluster value (they are in order;
		// one that goes back joins the cluster before)
		j := i + 1
		for j < len(gs) && gs[j].cluster <= gs[i].cluster {
			j++
		}
		x := 0.0
		for k := i; k < j; k++ {
			g := &gs[k]
			if rtl { // (from the left: the last glyph first)
				g = &gs[i+j-1-k]
			}
			sp.glyphs[k] = Glyph{Font: f, ID: g.gid, Bold: bold, Oblique: oblique,
				X: x + float64(g.xOff)*scale + track/2, Y: -float64(g.yOff) * scale}
			if g.xAdv != 0 { // preserve zero advances for marks
				x += (float64(g.xAdv) + f.advanceDelta(g.gid)) * scale
			}
		}
		off := int(gs[i].cluster)
		if len(sp.clusters) > 0 {
			// (clusters merged by shaping may start before this one)
			off = max(off, sp.clusters[len(sp.clusters)-1].off+1)
		}
		sp.clusters = append(sp.clusters, complexCluster{off: off, adv: x + spacing, g0: i, g1: j})
		i = j
	}
	for i := range sp.clusters {
		end := len(text)
		if i+1 < len(sp.clusters) {
			end = sp.clusters[i+1].off
		}
		sp.clusters[i].n = end - sp.clusters[i].off
	}
	if len(sp.clusters) > 0 {
		sp.clusters[0].n += sp.clusters[0].off
		sp.clusters[0].off = 0
	}
	if seg != nil {
		r.use(f)
	}
	r.prev, r.prevFace, r.joinPrev = 0, nil, false
	if c, _ := utf8.DecodeLastRuneInString(text); c != utf8.RuneError {
		r.last = c
	}
	if r.joinLast = joinU; sc.joins {
		for i := len(text); i > 0; {
			c, n := utf8.DecodeLastRuneInString(text[:i])
			if t := joiningTypeOf(c); t != joinT {
				r.joinLast = t
				break
			}
			i -= n
		}
	}
	return sp
}

// spanNext returns the next cluster of the span being set when s is the
// rest of its text (and what followed it when it was shaped), nil
// otherwise.
func (r *Run) spanNext(s string) (*complexCluster, *complexSpan) {
	sp := r.cx
	cl := &sp.clusters[r.cxAt]
	rest := sp.text[cl.off:]
	if len(s) < len(rest) || s[:len(rest)] != rest {
		return nil, nil
	}
	var next rune = -1
	if len(s) > len(rest) {
		next, _ = utf8.DecodeRuneInString(s[len(rest):])
	}
	if next != sp.stop {
		return nil, nil
	}
	r.cxAt++
	return cl, sp
}

// clusterGlyphs appends the glyphs of cluster cl.
func (sp *complexSpan) clusterGlyphs(cl *complexCluster, out []Glyph) []Glyph {
	out = append(out, sp.glyphs[cl.g0:cl.g1]...)
	if sp.seg != nil && sp.seg.Hinted {
		for i := len(out) - (cl.g1 - cl.g0); i < len(out); i++ {
			out[i].X = math.Round(out[i].X)
		}
	}
	return out
}
