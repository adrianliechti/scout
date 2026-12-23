package font

import (
	"sort"
	"unicode/utf8"
)

// Shaping Arabic and Syriac with the layout engine (HarfBuzz's
// hb-ot-shaper-arabic.cc): each letter gets the feature of the form its
// neighbors give it by Unicode's joining types (joining_table.go),
// isolated, final, medial or initial, Syriac's alaph two more, and the
// font's lookups for these run one after the other, then its required
// ligatures, contextual forms and the optional ligatures. Combining
// marks are ordered as Unicode's UTR 53 says. A font without the features
// takes the presentation forms instead (arabic.go).

// Joining types: those of the columns of joinStates first. Join-causing
// characters are dual-joining.
const (
	joinU          = iota // non-joining
	joinL                 // left-joining
	joinR                 // right-joining
	joinD                 // dual-joining
	joinAlaph             // the Syriac alaph (right-joining)
	joinDalathRish        // the Syriac dalath and rish (right-joining)
	joinT                 // transparent
)

type joinRange struct {
	lo, hi rune
	t      uint8
}

// joiningTypeOf returns the joining type of c. Marks and format
// characters the table lacks are transparent.
func joiningTypeOf(c rune) uint8 {
	if c < 0x0300 {
		if c == 0xad {
			return joinT
		}
		return joinU
	}
	i := sort.Search(len(joinRanges), func(i int) bool { return joinRanges[i].hi >= c })
	if i < len(joinRanges) && joinRanges[i].lo <= c {
		return joinRanges[i].t
	}
	switch genCatOf(c) {
	case gcNonSpacingMark, gcEnclosingMark, gcFormat:
		return joinT
	}
	return joinU
}

// The forms of a letter, in the order their features apply.
const (
	formIsol = iota
	formFina
	formFin2
	formFin3
	formMedi
	formMed2
	formInit
	formNone
)

var joinFeatures = [formNone]string{"isol", "fina", "fin2", "fin3", "medi", "med2", "init"}

// joinStates is the joining state machine: by state and the joining type
// of a letter, the form the letter before takes now, the letter's own and
// the next state.
var joinStates = [7][6]struct{ prev, cur, next uint8 }{
	// 0: after a non-joining character
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formNone, formIsol, 1}, {formNone, formIsol, 2}, {formNone, formIsol, 1}, {formNone, formIsol, 6}},
	// 1: after a right-joining letter or an isolated alaph
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formNone, formIsol, 1}, {formNone, formIsol, 2}, {formNone, formFin2, 5}, {formNone, formIsol, 6}},
	// 2: after an isolated dual- or left-joining letter
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formInit, formFina, 1}, {formInit, formFina, 3}, {formInit, formFina, 4}, {formInit, formFina, 6}},
	// 3: after a final dual-joining letter
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formMedi, formFina, 1}, {formMedi, formFina, 3}, {formMedi, formFina, 4}, {formMedi, formFina, 6}},
	// 4: after a final alaph
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formMed2, formIsol, 1}, {formMed2, formIsol, 2}, {formMed2, formFin2, 5}, {formMed2, formIsol, 6}},
	// 5: after an alaph in the form fin2 or fin3
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formIsol, formIsol, 1}, {formIsol, formIsol, 2}, {formIsol, formFin2, 5}, {formIsol, formIsol, 6}},
	// 6: after a dalath or rish
	{{formNone, formNone, 0}, {formNone, formIsol, 2}, {formNone, formIsol, 1}, {formNone, formIsol, 2}, {formNone, formFin3, 5}, {formNone, formIsol, 6}},
}

// joinPlan are the masks of the forms' features (formNone: 0).
type joinPlan [formNone + 1]uint32

var (
	scriptArabic = &otScript{name: "Arabic", tags: []uint32{tag("arab")}, rtl: true, joins: true,
		shaper: func(uint32) *otShaper { return arabicShaper }}
	scriptSyriac = &otScript{name: "Syriac", tags: []uint32{tag("syrc")}, rtl: true, joins: true,
		shaper: func(chosen uint32) *otShaper {
			if chosen == tag("DFLT") {
				return defaultShaper
			}
			return syriacShaper
		}}
)

// joiningScript returns the script of c below U+0900 when the engine
// shapes it.
func joiningScript(c rune) *otScript {
	switch {
	case c < 0x0600:
	case c < 0x0700, c >= 0x0750 && c < 0x0780, c >= 0x0870:
		return scriptArabic
	case c < 0x0750, c >= 0x0860:
		return scriptSyriac
	}
	return nil
}

func newArabicShaper(name string, pause bool) *otShaper {
	return &otShaper{
		name: name,
		collectFeatures: func(m *mapBuilder, p *otPlan) {
			m.enableFeature(tag("ccmp"), fManualZWJ)
			m.enableFeature(tag("locl"), fManualZWJ)
			m.addGSUBPause(nil)
			for _, t := range joinFeatures {
				m.addFeature(tag(t), fManualZWJ, 1)
				m.addGSUBPause(nil)
			}
			// (a ZWJ asks for joined forms, but for no ligature)
			m.enableFeature(tag("rlig"), fManualZWJ)
			if pause {
				m.addGSUBPause(nil)
			}
			m.enableFeature(tag("calt"), fManualZWJ)
			m.addGSUBPause(nil)
			m.enableFeature(tag("liga"), fManualZWJ)
			m.enableFeature(tag("clig"), fManualZWJ)
			m.enableFeature(tag("mset"), fManualZWJ)
		},
		dataCreate: func(p *otPlan) any {
			jp := new(joinPlan)
			for i, t := range joinFeatures {
				jp[i] = p.oneMask(tag(t))
			}
			return jp
		},
		setupMasks: func(p *otPlan, b *otBuffer, f *Font) {
			b.join()
			jp := p.data.(*joinPlan)
			for i := range b.info {
				b.info[i].mask |= jp[b.info[i].cat]
			}
		},
		reorderMarks:   reorderMarksArabic,
		normalization:  normComposedDiacritics,
		zeroWidthMarks: zeroMarksByGDEFLate,
	}
}

var (
	arabicShaper = newArabicShaper("arabic", true)
	syriacShaper = newArabicShaper("syriac", false)
)

// join sets each glyph's cat to the form it takes among its neighbors,
// those before and after the text shaped (preJoin, postJoin) included
// (arabic_joining).
func (b *otBuffer) join() {
	prev, state := -1, joinStates[0][b.preJoin].next
	info := b.info
	for i := range info {
		t := joiningTypeOf(info[i].cp)
		if t == joinT {
			info[i].cat = formNone
			continue
		}
		e := &joinStates[state][t]
		if e.prev != formNone && prev >= 0 {
			info[prev].cat = e.prev
		}
		info[i].cat = e.cur
		prev, state = i, e.next
	}
	if e := &joinStates[state][b.postJoin]; e.prev != formNone && prev >= 0 {
		info[prev].cat = e.prev
	}
}

// joinsForms reports whether the face has forms of its own for the
// letters of script sc, a joining one.
func (f *Font) joinsForms(sc *otScript) bool {
	jp, ok := f.ot().plan(f, planKey{script: sc}).data.(*joinPlan)
	return ok && *jp != joinPlan{}
}

// joinContext returns the joining type of the first character of s that
// isn't transparent, which may join to the text before s: ok is false
// when s has none among its first few.
func joinContext(s string) (t uint8, ok bool) {
	n := 0
	for _, c := range s {
		if t := joiningTypeOf(c); t != joinT {
			return t, true
		}
		if n++; n == 5 {
			return joinU, true
		}
	}
	return joinU, false
}

// isModifierMark reports whether c is one of Unicode's modifier combining
// marks (Modifier_Combining_Mark), which stay next to their letter.
func isModifierMark(c rune) bool {
	switch c {
	case 0x0654, 0x0655, 0x0658, 0x06dc, 0x06e3, 0x06e7, 0x06e8, 0x08ca, 0x08cb, 0x08cd, 0x08ce, 0x08cf, 0x08d3,
		0x08f3, 0x10ef4, 0x10ef6, 0x10ef9:
		return true
	}
	return false
}

// reorderMarksArabic moves the modifier marks that start the marks of the
// combining classes 220 and 230 among the marks from start to end (sorted
// by class) to their front (UTR 53).
func reorderMarksArabic(b *otBuffer, start, end int) {
	info := b.info
	i := start
	for cc := uint8(220); cc <= 230; cc += 10 {
		for i < end && info[i].ccc() < cc {
			i++
		}
		if i == end {
			return
		}
		if info[i].ccc() > cc {
			continue
		}
		j := i
		for j < end && info[j].ccc() == cc && isModifierMark(info[j].cp) {
			j++
		}
		if i == j {
			continue
		}
		b.mergeClusters(start, j)
		moved := append([]otGlyph(nil), info[i:j]...)
		copy(info[start+j-i:j], info[start:i])
		copy(info[start:], moved)
		// (classes that keep the marks sorted: the recomposition needs it)
		class := uint16(22)
		if cc == 230 {
			class = 26
		}
		for k := start; k < start+j-i; k++ {
			info[k].uprops = info[k].uprops&0xff | class<<8
		}
		start += j - i
		i = j
	}
}

// mirrors are the characters right-to-left text shows mirrored (pairs of
// Unicode's Bidi_Mirroring_Glyph).
var mirrors = map[rune]rune{'(': ')', ')': '(', '[': ']', ']': '[', '{': '}', '}': '{', '<': '>', '>': '<',
	'«': '»', '»': '«', '‹': '›', '›': '‹'}

// Mirrored returns the character right-to-left text shows for c; ok is
// false when that is c itself.
func Mirrored(c rune) (m rune, ok bool) {
	if c >= 0x80 && c != '«' && c != '»' && c < 0x2000 {
		return c, false
	}
	if m, ok = mirrors[c]; !ok {
		return c, false
	}
	return m, true
}

// GlyphsRTL is Glyphs for drawing text right to left: brackets are set
// mirrored.
func (r *Run) GlyphsRTL(s string, out []Glyph) (gs []Glyph, n int, kern, adv float64) {
	c, n := utf8.DecodeRuneInString(s)
	m, ok := Mirrored(c)
	if !ok {
		return r.Glyphs(s, out)
	}
	if r.LetterSpacing != 0 && r.cplx && r.unspaced(s) {
		ls := r.LetterSpacing
		r.LetterSpacing = 0
		gs, n, kern, adv = r.GlyphsRTL(s, out)
		r.LetterSpacing = ls
		return gs, n, kern, adv
	}
	if r.cplx && r.mayComplex(s) && r.Caps == NoCaps {
		if cl, sp, _, adv, ok := r.complexText(s); ok && cl != nil {
			if sp.script.rtl && !numericSpan(sp.text) {
				return sp.clusterGlyphs(cl, out), cl.n, 0, adv
			}
		}
	}
	g, kern, adv := r.Glyph(m)
	return append(out, g), n, kern, adv
}

// Context is what a text set in a run of its own has before and after it
// in its paragraph: text of other elements or lines, which the first and
// last letters of a joining script join to, and which a mark at the start
// belongs to. The zero Context is none.
type Context uint16

const (
	ctxPre    = 0x07 // the joining type before
	ctxPost   = 0x38 // that after (<< 3)
	ctxText   = 0x40 // there is text before
	ctxLetter = 0x80 // it ends with a letter or mark
	// the script of the last text before that has one, and of the first
	// after (<< 2): whether its letters join, 0 for none
	ctxScript     = 0x300
	ctxScriptPost = 0xc00
)

// Script kinds.
const (
	scriptNone = iota
	scriptOther
	scriptJoins
)

// scriptKind returns the kind of the script of c: none for spaces, digits
// and punctuation, which take the script around them.
func scriptKind(c rune) Context {
	if c < 0x0600 {
		if keepsContext(c) {
			return scriptNone
		}
		return scriptOther
	}
	if keepsContext(c) {
		return scriptNone
	}
	if sc := complexScript(c); sc != nil && sc.joins {
		return scriptJoins
	}
	return scriptOther
}

// Joins reports whether letters of the text may join to those around it.
func (c Context) Joins() bool {
	pre, post := c&ctxPre, c&ctxPost>>3
	return pre == joinL || pre >= joinD || post >= joinR
}

// After returns the context of text that comes after the text s, which is
// itself in context c.
func (c Context) After(s string) Context {
	if s == "" {
		return c &^ (ctxPost | ctxScriptPost)
	}
	out := Context(ctxText)
	for t := s; ; {
		r, n := utf8.DecodeLastRuneInString(t)
		if k := scriptKind(r); k != scriptNone {
			out |= k << 8
			break
		}
		if t = t[:len(t)-n]; t == "" {
			out |= c & ctxScript
			break
		}
	}
	r, n := utf8.DecodeLastRuneInString(s)
	if r < 0x0300 {
		if gc := genCatOf(r); gc >= gcFormat && gc <= gcNonSpacingMark {
			out |= ctxLetter
		}
		return out
	}
	if gc := genCatOf(r); gc >= gcFormat && gc <= gcNonSpacingMark {
		out |= ctxLetter
	}
	for i := 0; ; i++ {
		if t := joiningTypeOf(r); t != joinT {
			return out | Context(t)
		}
		if s = s[:len(s)-n]; s == "" {
			return out | c&ctxPre
		}
		if i == 4 {
			return out
		}
		r, n = utf8.DecodeLastRuneInString(s)
	}
}

// Before returns c with what comes after the text replaced: the text s,
// itself in context after.
func (c Context) Before(s string, after Context) Context {
	c &^= ctxPost | ctxScriptPost
	post, script := after&ctxPost, after&ctxScriptPost
	if t, ok := joinContext(s); ok {
		post = Context(t) << 3
	}
	if k := firstScript(s); k != scriptNone {
		script = k << 10
	}
	return c | post | script
}

// firstScript returns the kind of the script of the first text of s that
// has one.
func firstScript(s string) Context {
	for _, c := range s {
		if k := scriptKind(c); k != scriptNone {
			return k
		}
	}
	return scriptNone
}

// unspaced reports whether the character that starts s, set by a run with
// letter spacing, gets none: Chrome spaces no text in a script whose
// letters join, nor the digits and punctuation in it, only its spaces.
func (r *Run) unspaced(s string) bool {
	c, _ := utf8.DecodeRuneInString(s)
	if k := scriptKind(c); k != scriptNone {
		r.script = uint8(k)
		return k == scriptJoins
	}
	if c == ' ' || c == 0xa0 {
		return false
	}
	if r.script == scriptNone {
		r.leads(s, 0)
	}
	return r.script == scriptJoins
}

// leads notes the kind of the script of the first text of s that has one,
// post without one: that of the digits and punctuation before it.
func (r *Run) leads(s string, post Context) {
	k := firstScript(s)
	if k == scriptNone {
		k = max(post, scriptOther)
	}
	r.script = uint8(k)
}

// Cursive reports whether digits and punctuation at the start of the text
// are in a script whose letters join.
func (c Context) Cursive() bool {
	k := c & ctxScript >> 8
	return k == scriptJoins || k == scriptNone && c&ctxScriptPost>>10 == scriptJoins
}

// SetRest gives a run what follows the piece of its text it sets next, for
// a text set in pieces: letters join across their ends.
func (r *Run) SetRest(rest string) {
	r.rest = rest
	if !r.cplx {
		return
	}
	var ok bool
	if r.joinPost, ok = joinContext(rest); !ok {
		r.joinPost = r.joinEnd
	}
}

// SetContext gives a run that starts to set the text s its context.
func (r *Run) SetContext(c Context, s string) {
	r.joinLast, r.joinPost = uint8(c&ctxPre), uint8(c&ctxPost>>3)
	r.joinEnd = r.joinPost
	if r.script = uint8(c & ctxScript >> 8); r.script == scriptNone && r.LetterSpacing != 0 {
		r.leads(s, c&ctxScriptPost>>10)
	}
	switch {
	case c&ctxLetter != 0:
		r.last = 'a'
	case c&ctxText != 0:
		r.last = ' '
	}
}
