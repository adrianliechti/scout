package font

import (
	"unicode"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/image/font/sfnt"
)

// Substitutions that depend on what is around a glyph, in text whose
// script needs no shaper of its own (Latin, Greek, Cyrillic, CJK): the
// arrows and other ligatures of coding fonts ('calt'), fractions,
// discretionary ligatures, letters of a language ('locl'), widths of
// adjacent punctuation. Few words have any, so runs look each word of a
// face up once: one with a glyph such a lookup may start at is shaped
// whole by the layout engine (as HarfBuzz would), the others keep the
// character-by-character path, which joins the plain ligatures and
// kerns pairs.

// The scripts the engine shapes so. (Their letters need no shaper; the
// fonts' features may differ.)
var (
	scriptLatin    = &otScript{name: "Latin", tags: []uint32{tag("latn")}}
	scriptGreek    = &otScript{name: "Greek", tags: []uint32{tag("grek")}}
	scriptCyrillic = &otScript{name: "Cyrillic", tags: []uint32{tag("cyrl")}}
	scriptHan      = &otScript{name: "Han", tags: []uint32{tag("hani")}}
	scriptKana     = &otScript{name: "Kana", tags: []uint32{tag("kana")}}
	scriptHangul   = &otScript{name: "Hangul", tags: []uint32{tag("hang")}}
	scriptDefault  = &otScript{name: "Common", tags: []uint32{tagDFLT}}

	simpleScripts = []*otScript{scriptLatin, scriptGreek, scriptCyrillic, scriptHan, scriptKana, scriptHangul, scriptDefault}
)

// simpleScript returns the script of c, nil for characters that take the
// script around them (digits, punctuation, marks); ok is false for one
// that runs set apart: a space, a complex script's or right-to-left.
func simpleScript(c rune) (sc *otScript, ok bool) {
	switch {
	case c < 0x80:
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			return scriptLatin, true
		}
		return nil, c > ' '
	case c <= 0xa0:
		return nil, false
	case c < 0xc0:
		if c == 0xaa || c == 0xba {
			return scriptLatin, true
		}
		return nil, true
	case c < 0x2b0:
		if c == 0xd7 || c == 0xf7 {
			return nil, true
		}
		return scriptLatin, true
	case c < 0x370:
		return nil, true
	case c < 0x590:
		switch {
		case c < 0x400:
			return scriptGreek, true
		case c < 0x530:
			return scriptCyrillic, true
		}
		return scriptDefault, true
	case c < 0x10a0:
		return nil, false // (right-to-left and complex scripts)
	case complexScript(c) != nil:
		return nil, false
	case c >= 0x2000 && c < 0x2c00:
		return nil, !unicode.Is(unicode.Zs, c) && c != 0x2028 && c != 0x2029
	case c >= 0x1e00 && c < 0x1f00, c >= 0x2c60 && c < 0x2c80, c >= 0xa720 && c < 0xa800, c >= 0xfb00 && c < 0xfb07:
		return scriptLatin, true
	case c >= 0x1f00 && c < 0x2000:
		return scriptGreek, true
	case c >= 0x1c80 && c < 0x1c90, c >= 0x2de0 && c < 0x2e00, c >= 0xa640 && c < 0xa6a0:
		return scriptCyrillic, true
	case c >= 0x3041 && c <= 0x30ff && c != 0x30fb && c != 0x30fc && (c < 0x3099 || c > 0x309c), c >= 0x31f0 && c < 0x3200, c >= 0xff66 && c < 0xffa0 && c != 0xff70:
		return scriptKana, true
	case c >= 0x3400 && c < 0xa000, c >= 0xf900 && c < 0xfb00, c >= 0x20000 && c < 0x40000, c == 0x3005 || c == 0x3007, c >= 0x2e80 && c < 0x2fe0:
		return scriptHan, true
	case c >= 0xac00 && c < 0xd7a4, c >= 0x1100 && c < 0x1200, c >= 0x3130 && c < 0x3190:
		return scriptHangul, true
	case c == 0x3000:
		return nil, false
	case c >= 0x3000 && c < 0x3400, c >= 0xfe00 && c < 0xfe70, c >= 0xff00 && c < 0xfff0:
		return nil, true
	case c >= 0xfb1d && c < 0xff00, c >= 0x10800 && c < 0x11000, c >= 0x1e800 && c < 0x1f000:
		return nil, false
	}
	return scriptDefault, true
}

// ctxKey is what the glyphs that need the engine depend on in a font.
type ctxKey struct {
	lang     [2]uint32
	disabled Features
}

// context is the characters of a font whose words the engine shapes.
type context struct {
	dense [denseRunes / 64]uint64 // the runes below denseRunes
	glyph []uint64                // by glyph of the font without its features
}

// has reports whether r starts something the engine does, in font f.
func (x *context) has(f *Font, r rune) bool {
	if uint32(r) < denseRunes {
		return x.dense[r>>6]&(1<<(r&63)) != 0
	}
	if f.base != nil {
		f = f.base
	}
	g := f.glyph(r).g
	return int(g>>6) < len(x.glyph) && x.glyph[g>>6]&(1<<(g&63)) != 0
}

// ctxFlag remembers whether a font may have a context in some language.
type ctxFlag uint8

const (
	ctxUnknown ctxFlag = iota
	ctxNever
	ctxMay
)

// contextual reports whether the font may have words the engine shapes,
// in some language.
func (f *Font) contextual() bool {
	if f.embedded || f.comp != nil {
		return false // (the embedded fonts have nothing of the kind)
	}
	f.ctxMu.Lock()
	has := f.ctxHas
	f.ctxMu.Unlock()
	if has == ctxUnknown {
		o := f.ot()
		has = ctxNever
		if len(o.gsub.lookups) > 0 && (o.gsub.findFeatureAnywhere(tag("locl")) >= 0 || f.context(ctxKey{lang: otLanguage("")}) != nil) ||
			(f.feats != "" || o.gpos.findFeatureAnywhere(tag("kern")) >= 0) && f.context(ctxKey{lang: otLanguage("")}) != nil {
			has = ctxMay
		}
		f.ctxMu.Lock()
		f.ctxHas = has
		f.ctxMu.Unlock()
	}
	return has == ctxMay
}

// context returns the font's characters whose words the engine shapes, in
// a language and with features turned off: nil for none.
func (f *Font) context(k ctxKey) *context {
	f.ctxMu.Lock()
	defer f.ctxMu.Unlock()
	if x, ok := f.ctxs[k]; ok {
		return x
	}
	x := f.newContext(k)
	if f.ctxs == nil {
		f.ctxs = map[ctxKey]*context{}
	}
	f.ctxs[k] = x
	return x
}

func (f *Font) newContext(k ctxKey) *context {
	o := f.ot()
	set := make([]uint64, (o.numGlyphs+63)/64)
	any := false
	add := func(g uint16) bool {
		if int(g) >= o.numGlyphs || set[g>>6]&(1<<(g&63)) != 0 {
			return false
		}
		set[g>>6] |= 1 << (g & 63)
		any = true
		return true
	}
	has := func(g uint16) bool { return int(g) < o.numGlyphs && set[g>>6]&(1<<(g&63)) != 0 }
	b := f
	if f.base != nil {
		b = f.base
	}
	marks := map[uint16]bool{}
	for r := range rune(denseRunes) {
		if r >= 0x300 && isCombining(r) && b.dense[r].g != 0 {
			marks[b.dense[r].g] = true
		}
	}
	mark := func(g uint16) bool { return marks[g] || o.gdef.props(g)&gpMark != 0 }
	frac := false
	var plans []*otPlan
	for _, sc := range simpleScripts {
		p := o.plan(f, planKey{script: sc, lang: k.lang, disabled: k.disabled, feats: f.feats})
		if p.found == [2]bool{} && sc != scriptLatin {
			continue // (what other scripts have: Latin's)
		}
		plans = append(plans, p)
		frac = frac || p.oneMask(tag("frac")) != 0 || p.oneMask(tag("numr")) != 0 && p.oneMask(tag("dnom")) != 0
		for t := range 2 {
			tbl := &o.gsub
			if t == 1 {
				tbl = &o.gpos
			}
			for _, lm := range p.lookups[t] {
				if lm.mask&p.globalMask == 0 {
					continue
				}
				lk := &tbl.lookups[lm.index]
				// The pair cache covers only PairPos. Some fonts use the
				// kern feature for single or contextual positions as well.
				all := t == 1 && p.userGPOS(lm) || t == 0 && !f.runsDo(p, lm, lk)
				for i := range lk.subs {
					st := &lk.subs[i]
					if all || t == 1 && lm.tag == tag("kern") && st.typ != 2 {
						st.starts(t == 0, mark, add)
					}
				}
			}
		}
	}
	if len(marks) > 0 && (len(o.gpos.lookups) > 0 || any) {
		for g := range marks {
			add(g)
		}
	}
	if !any && !frac {
		return nil
	}
	// the glyphs that are first replaced by such ones
	for range 4 {
		more := false
		for _, p := range plans {
			for _, lm := range p.lookups[0] {
				if lm.mask&p.globalMask == 0 {
					continue
				}
				for _, sub := range o.gsub.lookups[lm.index].subs {
					more = sub.leadsTo(has, add) || more
				}
			}
		}
		if !more {
			break
		}
	}
	x := &context{glyph: set}
	var buf sfnt.Buffer
	for r := range rune(denseRunes) {
		g := b.dense[r].g
		if g == 0 && r > 0xad && ignored(r) {
			gi, _ := b.sf.GlyphIndex(&buf, r)
			g = uint16(gi)
		}
		if g != 0 && has(g) {
			x.dense[r>>6] |= 1 << (r & 63)
		}
	}
	if frac && b.dense[0x2044].g != 0 {
		x.dense[0x2044>>6] |= 1 << (0x2044 & 63)
	}
	return x
}

// userGPOS reports whether a GPOS lookup is of a feature a style sets.
func (p *otPlan) userGPOS(lm lookupMap) bool {
	for _, ft := range p.user {
		if fm := p.feature(tag(ft.Tag)); fm != nil && fm.index[1] >= 0 && ft.Value > 0 {
			for _, li := range p.face.gpos.featureLookups(fm.index[1]) {
				if li == lm.index {
					return true
				}
			}
		}
	}
	return false
}

// runsDo reports whether runs do what a GSUB lookup does without the
// engine: the plain ligatures of the default features (gsub.go), and glyphs
// replaced by the features set (Featured).
func (f *Font) runsDo(p *otPlan, lm lookupMap, lk *otLookup) bool {
	if len(lk.subs) == 0 {
		return true
	}
	if p.userValue(lm) != 0 {
		_, ok := lk.singles(1)
		return ok
	}
	if f.lig == nil {
		return false
	}
	for i := range f.lig.lookups {
		if f.lig.lookups[i].index != lm.index {
			continue
		}
		for j := range lk.subs {
			if lk.subs[j].typ != 4 {
				return false
			}
			if f.subst == nil {
				continue
			}
			// (one that joins glyphs a feature replaces: their order
			// matters)
			for _, sets := range f.lig.lookups[i].sets {
				for k := range sets {
					for _, c := range sets[k].comps {
						if _, ok := f.subst[c]; ok {
							return false
						}
					}
				}
			}
			for _, g := range f.lig.lookups[i].first {
				if _, ok := f.subst[g]; ok {
					return false
				}
			}
		}
		return true
	}
	return false
}

// leadsTo adds the glyphs a GSUB subtable replaces by one that has has:
// the first of a ligature. It reports whether it added any.
func (s *otSubtable) leadsTo(has, add func(uint16) bool) (more bool) {
	st := s.r
	if s.typ > 4 {
		return false
	}
	for i, g := range coverageGlyphs(st.sub(st.u16(2))) {
		if has(g) {
			continue
		}
		leads := false
		switch {
		case s.typ == 1 && st.u16(0) == 1:
			leads = has(uint16(int(g) + int(st.i16(4))))
		case s.typ == 1:
			leads = i < st.u16(4) && has(uint16(st.u16(6+2*i)))
		case i >= st.u16(4):
		case s.typ == 4:
			set := st.sub(st.u16(6 + 2*i))
			for j, n := 0, count(set, 0, 2); j < n && !leads; j++ {
				leads = has(uint16(set.sub(set.u16(2 + 2*j)).u16(0)))
			}
		default:
			set := st.sub(st.u16(6 + 2*i))
			for j, n := 0, count(set, 0, 2); j < n && !leads; j++ {
				leads = has(uint16(set.u16(2 + 2*j)))
			}
		}
		if leads {
			more = add(g) || more
		}
	}
	return more
}

// isCombining reports whether c is a combining mark of the scripts that
// need no shaper.
func isCombining(c rune) bool {
	return c >= 0x300 && c <= 0x36f || c >= 0x483 && c <= 0x489 || c >= 0x1ab0 && c <= 0x1aff || c >= 0x1dc0 && c <= 0x1dff ||
		c >= 0x20d0 && c <= 0x20ff || c >= 0x302a && c <= 0x302f || c == 0x3099 || c == 0x309a || c >= 0xfe20 && c <= 0xfe2f
}

// contextOf returns the characters of face f whose words the engine
// shapes in the run.
func (r *Run) contextOf(f *Font) *context {
	if f != r.ctxFace {
		r.ctxFace, r.ctxOf = f, nil
		if f.contextual() {
			r.ctxOf = f.context(ctxKey{lang: otLanguage(r.Lang), disabled: r.disabled()})
		}
	}
	return r.ctxOf
}

// disabled returns the features of the engine the run turns off.
func (r *Run) disabled() Features {
	d := DefaultFeatures &^ r.Ligatures
	if r.NoKern {
		d |= Kern
	}
	return d
}

// within reports whether s starts in text, a part of the same string, and
// where.
func within(s, text string) (off int, ok bool) {
	d := uintptr(unsafe.Pointer(unsafe.StringData(s))) - uintptr(unsafe.Pointer(unsafe.StringData(text)))
	return int(d), d < uintptr(len(text))
}

// contextGlyphs is Glyphs for the words the engine shapes.
func (r *Run) contextGlyphs(s string, out []Glyph) (gs []Glyph, n int, kern, adv float64, ok bool) {
	if r.over != "" {
		over := r.over
		r.over = ""
		if unsafe.StringData(s) == unsafe.StringData(over) {
			n = min(len(s), len(over))
			r.over = over[n:]
			f := r.prevFace
			if r.sp != nil {
				f = r.sp.face
			}
			return append(out, Glyph{Font: f, ID: f.glyph(' ').g}), n, 0, 0, true
		}
	}
	cl, sp, kern, ok := r.contextText(s)
	if !ok {
		return nil, 0, 0, 0, false
	}
	if r.cx != nil {
		r.noteContext('a')
	}
	out = sp.clusterGlyphs(cl, out)
	if n = cl.n; n > len(s) {
		// (a ligature across the end of the piece: its glyph is the first
		// part's)
		r.over = sp.text[cl.off+len(s) : cl.off+n]
		n = len(s)
	}
	return out, n, kern, cl.adv, true
}

// contextText sets the cluster that starts s when it is in a word the
// engine shapes: the next of the word being set, or the first of one
// that starts with s. kern is its kerning against the glyph before.
func (r *Run) contextText(s string) (cl *complexCluster, sp *complexSpan, kern float64, ok bool) {
	if r.sp != nil {
		if off, ok := within(s, r.word); ok && int(r.spAt) < len(r.sp.clusters) && r.sp.clusters[r.spAt].off == off {
			cl, sp = r.nextInWord()
			return cl, sp, 0, true
		}
		r.sp, r.word = nil, ""
	}
	if _, ok := within(s, r.word); ok {
		return nil, nil, 0, false // (looked up before)
	}
	// the text with what follows the piece being set
	text := s
	if len(r.rest) > 0 && unsafe.StringData(r.rest) == (*byte)(unsafe.Add(unsafe.Pointer(unsafe.StringData(s)), len(s))) {
		text = unsafe.String(unsafe.StringData(s), len(s)+len(r.rest))
	}
	c, end := rune(text[0]), 1
	if c >= utf8.RuneSelf {
		c, end = utf8.DecodeRuneInString(text)
	}
	r.word = text[:end]
	sc, ok := simpleScript(c)
	space := c == ' ' || c == 0xa0
	if !ok && !space {
		return nil, nil, 0, false
	}
	f, seg := r.f, (*segment)(nil)
	if f.comp != nil {
		f, seg = f.comp.pick(c)
	}
	x := r.contextOf(f)
	if x == nil {
		return nil, nil, 0, false
	}
	if f.glyph(c).g == 0 || r.startsEmoji(c, end, text) {
		return nil, nil, 0, false
	}
	hit := x.has(f, c)
	for !space && end < len(text) {
		d, n := rune(text[end]), 1
		if d >= utf8.RuneSelf {
			d, n = utf8.DecodeRuneInString(text[end:])
		}
		dsc, ok := simpleScript(d)
		if !ok || dsc != nil && sc != nil && dsc != sc {
			break
		}
		if d < 0xad || !ignored(d) {
			df := f
			if r.f.comp != nil {
				df, _ = r.f.comp.pick(d)
			}
			if df != f || f.glyph(d).g == 0 || r.startsEmoji(d, n, text[end:]) {
				break
			}
			hit = hit || x.has(f, d)
		}
		if sc == nil {
			sc = dsc
		}
		end += n
	}
	r.word = text[:end]
	if !hit {
		return nil, nil, 0, false
	}
	if sc == nil {
		sc = scriptLatin
	}
	prev, kerns := r.prev, r.kerns(f)
	sp = r.shapeSpan(r.word, f, seg, sc, joinCtx{})
	if len(sp.clusters) == 0 {
		return nil, nil, 0, false
	}
	if space {
		sp.clusters[0].adv += r.WordSpacing
	}
	if kerns {
		kern = float64(f.kern.kern(prev, sp.glyphs[0].ID)) * f.advanceScale(r.size)
	}
	r.sp, r.spAt = sp, 0
	cl, sp = r.nextInWord()
	return cl, sp, kern, true
}

// Contextual reports whether the run's fonts may have words whose
// characters depend on each other, which Glyphs then sets.
func (r *Run) Contextual() bool { return r.ctx }

// startsEmoji reports whether s, which starts with c (n bytes), starts a
// sequence set as an emoji.
func (r *Run) startsEmoji(c rune, n int, s string) bool {
	if !mayStartEmoji(c, s) {
		return false
	}
	_, emoji := emojiSequence(s, c, n, r.Emoji)
	return emoji
}

// nextInWord returns the next cluster of the word being set. After the
// last, what follows kerns against its last glyph.
func (r *Run) nextInWord() (*complexCluster, *complexSpan) {
	sp := r.sp
	cl := &sp.clusters[r.spAt]
	if r.spAt++; int(r.spAt) == len(sp.clusters) {
		r.sp, r.word = nil, ""
		r.prev, r.prevFace = sp.glyphs[len(sp.glyphs)-1].ID, sp.face
	}
	return cl, sp
}
