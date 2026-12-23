package font

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/text/unicode/norm"
)

// Shaping text with the layout engine, as HarfBuzz shapes it
// (hb_ot_shape_internal): the characters' Unicode properties, clusters
// formed of a base and its marks, normalization (decomposition, mark
// reordering, recomposition) against the glyphs the font has, the
// shaper's preprocessing and masks, GSUB, glyph advances and GPOS, and
// default ignorables hidden. Chrome shapes all text with HarfBuzz; scout
// shapes only the scripts whose shaping needs more than ligatures and
// kerning (complex.go), so Latin and CJK text keeps its fast path.

// Normalization modes (hb_ot_shape_normalization_mode_t).
const (
	normComposedDiacritics = iota
	normComposedDiacriticsNoShortCircuit
)

// Mark zeroing (hb_ot_shape_zero_width_marks_type_t).
const (
	zeroMarksNone = iota
	zeroMarksByGDEFEarly
	zeroMarksByGDEFLate
)

// otShaper is a script's shaper (hb_ot_shaper_t).
type otShaper struct {
	name             string
	collectFeatures  func(m *mapBuilder, p *otPlan)
	overrideFeatures func(m *mapBuilder, p *otPlan)
	dataCreate       func(p *otPlan) any
	preprocessText   func(p *otPlan, b *otBuffer, f *Font)
	decompose        func(ab rune) (a, b rune, ok bool)
	compose          func(a, b rune) (rune, bool)
	setupMasks       func(p *otPlan, b *otBuffer, f *Font)
	reorderMarks     func(b *otBuffer, start, end int) // the marks of a base, sorted by class
	normalization    int
	zeroWidthMarks   int
}

var defaultShaper = &otShaper{name: "default", normalization: normComposedDiacritics, zeroWidthMarks: zeroMarksByGDEFLate}

// otScript is a script scout shapes with the engine.
type otScript struct {
	name string
	tags []uint32 // its OpenType script tags, preferred first
	// shaper returns the script's shaper for a font whose GSUB has the
	// script tag chosen (hb_ot_shaper_categorize); nil: the default
	shaper func(chosen uint32) *otShaper
	data   any // the shaper's configuration of the script
	rtl    bool
	joins  bool // its letters join (joining.go)
}

func (s *otScript) shaperFor(chosen uint32) *otShaper {
	if s.shaper == nil {
		return defaultShaper
	}
	return s.shaper(chosen)
}

// shapedGlyph is a glyph shaping output: its glyph, the byte offset of
// its cluster in the text, its advance and offsets in font units (y up).
type shapedGlyph struct {
	gid              uint16
	cluster          int32
	xAdv, xOff, yOff int32
}

var bufferPool = sync.Pool{New: func() any { return new(otBuffer) }}

// maxShapeCache bounds the texts a plan remembers the shaping of.
const maxShapeCache = 4096

type shapeKey struct {
	text string
	pre  uint8 // the context: none, a letter, mark or format character, another
	join uint8 // joinCtx
}

// joinCtx is the joining context of a text shaped: the joining types of
// the characters before and after it.
type joinCtx struct{ pre, post uint8 }

// shapeCached is shape for text set again and again (words: layout
// measures them, painting draws them, and pages repeat them, as
// Chrome's word cache does): it returns the glyphs of text, which the
// caller must not change.
func (f *Font) shapeCached(text string, pre rune, jc joinCtx, sc *otScript, lang [2]uint32, disabled Features) []shapedGlyph {
	f.load()
	p := f.ot().plan(f, planKey{script: sc, lang: lang, disabled: disabled, feats: f.feats})
	k := shapeKey{text: text, join: jc.pre<<4 | jc.post}
	switch gc := genCatOf(pre); {
	case pre == 0:
	case gc >= gcFormat && gc <= gcNonSpacingMark:
		k.pre = 1
	default:
		k.pre = 2
	}
	p.cacheMu.Lock()
	gs, ok := p.cache[k]
	p.cacheMu.Unlock()
	if ok {
		return gs
	}
	gs = f.shape(text, pre, jc, sc, lang, disabled, nil)
	k.text = strings.Clone(text) // (not the page's text it is part of)
	p.cacheMu.Lock()
	if p.cache == nil || len(p.cache) >= maxShapeCache {
		p.cache = map[shapeKey][]shapedGlyph{}
	}
	p.cache[k] = gs
	p.cacheMu.Unlock()
	return gs
}

// shape shapes text, all of script sc and set in face f, appending its
// glyphs to out; pre is the character before the text (0: none).
func (f *Font) shape(text string, pre rune, jc joinCtx, sc *otScript, lang [2]uint32, disabled Features, out []shapedGlyph) []shapedGlyph {
	f.load()
	o := f.ot()
	p := o.plan(f, planKey{script: sc, lang: lang, disabled: disabled, feats: f.feats})
	if f.base != nil {
		f = f.base // (the plan replaces the glyphs)
	}
	b := bufferPool.Get().(*otBuffer)
	defer bufferPool.Put(b)
	b.reset()
	b.pre, b.preJoin, b.postJoin = pre, jc.pre, jc.post
	b.rtl = sc.rtl && !numericSpan(text)
	b.maxOps = max(len(text)*64, 16384)
	b.maxLen = max(len(text)*64, 16384)
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		b.info = append(b.info, otGlyph{cp: r, cluster: int32(i)})
		i += n
	}
	if len(b.info) == 0 {
		return out
	}
	// Unicode properties and graphemes
	for i := range b.info {
		g := &b.info[i]
		g.mask = p.globalMask
		b.setUnicodeProps(g)
		if g.cp >= 0x80 && g.isZWJ() {
			b.setContinuation(g)
		}
	}
	b.insertDottedCircle(f)
	b.formClusters()
	if p.shaper.preprocessText != nil {
		p.shaper.preprocessText(p, b, f)
	}
	if b.rtl {
		b.mirror(f)
	}
	b.normalize(p, f)
	b.fractions(p)
	if p.shaper.setupMasks != nil {
		p.shaper.setupMasks(p, b, f)
	}
	// glyph classes
	for i := range b.info {
		g := &b.info[i]
		g.props, g.lig = o.gdef.props(g.gid), 0
		if p.fallbackGDE {
			g.props = gpBase
			if g.genCat() == gcNonSpacingMark && !g.isDefaultIgnorable() {
				g.props = gpMark
			}
		}
	}
	p.apply(0, f, b)
	// positions
	b.pos = b.pos[:0]
	adv := o.advances(f)
	for i := range b.info {
		a := int32(0)
		if g := int(b.info[i].gid); g < len(adv) {
			a = int32(adv[g])
		}
		b.pos = append(b.pos, otPos{xAdv: a})
	}
	if p.zeroMarks && p.shaper.zeroWidthMarks == zeroMarksByGDEFEarly {
		b.zeroMarkWidths(!p.applyGPOS && !b.rtl)
	}
	if p.applyGPOS {
		p.apply(1, f, b)
	}
	if p.zeroMarks && p.shaper.zeroWidthMarks == zeroMarksByGDEFLate {
		b.zeroMarkWidths(!p.applyGPOS && !b.rtl)
	}
	if b.hasIgnorables {
		for i := range b.info {
			if b.info[i].isDefaultIgnorable() {
				b.pos[i].xAdv, b.pos[i].yAdv, b.pos[i].xOff = 0, 0, 0
			}
		}
	}
	if b.hasAttachment {
		propagateAttachments(b.pos, b.rtl)
	}
	// default ignorables hidden: the space glyph, else removed
	if b.hasIgnorables {
		if space := f.glyph(' ').g; space != 0 {
			for i := range b.info {
				if b.info[i].isDefaultIgnorable() {
					b.info[i].gid = space
				}
			}
		} else {
			b.deleteGlyphsInplace((*otGlyph).isDefaultIgnorable)
		}
	}
	for i := range b.info {
		p := &b.pos[i]
		out = append(out, shapedGlyph{gid: b.info[i].gid, cluster: b.info[i].cluster, xAdv: p.xAdv, xOff: p.xOff,
			yOff: p.yOff})
	}
	return out
}

// fractions turns on the features of fractions for the digits around a
// fraction slash (hb_ot_shape_setup_masks_fraction).
func (b *otBuffer) fractions(p *otPlan) {
	slash := false
	for i := range b.info {
		slash = slash || b.info[i].cp == 0x2044
	}
	if !slash {
		return
	}
	frac, numr, dnom := p.oneMask(tag("frac")), p.oneMask(tag("numr")), p.oneMask(tag("dnom"))
	if frac == 0 && (numr == 0 || dnom == 0) {
		return
	}
	pre, post := numr|frac, frac|dnom
	if b.rtl {
		pre, post = frac|dnom, numr|frac
	}
	digit := func(i int) bool { return b.info[i].genCat() == gcDecimalNumber }
	for i := 0; i < len(b.info); i++ {
		if b.info[i].cp != 0x2044 {
			continue
		}
		start, end := i, i+1
		for start > 0 && digit(start-1) {
			start--
		}
		for end < len(b.info) && digit(end) {
			end++
		}
		if start == i || end == i+1 {
			continue
		}
		for j := start; j < i; j++ {
			b.info[j].mask |= pre
		}
		b.info[i].mask |= frac
		for j := i + 1; j < end; j++ {
			b.info[j].mask |= post
		}
		i = end - 1
	}
}

var tagENG = tag("ENG ")

// spaceGlyph returns the glyph and advance (font units) a space set
// alone in script sc gets (shaped once per plan).
func (f *Font) spaceGlyph(sc *otScript, lang [2]uint32, disabled Features) (uint16, int32) {
	p := f.ot().plan(f, planKey{script: sc, lang: lang, disabled: disabled, feats: f.feats})
	p.spaceOnce.Do(func() {
		if gs := f.shape(" ", ' ', joinCtx{}, sc, lang, disabled, nil); len(gs) == 1 {
			p.space, p.spaceAdv = gs[0].gid, gs[0].xAdv
		} else {
			gi := f.glyph(' ')
			p.space, p.spaceAdv = gi.g, int32(gi.adv)
		}
	})
	return p.space, p.spaceAdv
}

// zeroMarkWidths takes the advances of marks away; a font without GPOS
// leaves them hanging over the glyph before (adjust).
func (b *otBuffer) zeroMarkWidths(adjust bool) {
	for i := range b.info {
		if b.info[i].isMark() {
			if adjust {
				b.pos[i].xOff -= b.pos[i].xAdv
			}
			b.pos[i].xAdv, b.pos[i].yAdv = 0, 0
		}
	}
}

// advances returns the advances of the face's glyphs in font units (the
// hmtx table), read once.
func (o *otFace) advances(f *Font) []uint16 {
	o.advOnce.Do(func() {
		tables := tableDir(f.data)
		hhea, hmtx := tables["hhea"], tables["hmtx"]
		if len(hhea) >= 36 && f.advUpem == f.upem {
			n := int(u16(hhea, 34))
			if n > 0 && 4*n <= len(hmtx) {
				o.adv = make([]uint16, o.numGlyphs)
				last := uint16(0)
				for g := range o.adv {
					if g < n {
						last = u16(hmtx, 4*g)
					}
					o.adv[g] = last
				}
				return
			}
		}
		var buf sfnt.Buffer
		o.adv = make([]uint16, o.numGlyphs)
		for g := range o.adv {
			o.adv[g], _ = f.glyphAdvance(&buf, sfnt.GlyphIndex(g))
		}
	})
	return o.adv
}

// numericSpan reports whether text, in a right-to-left script, is set
// left to right all the same: it has digits and no letters
// (hb_ensure_native_direction).
func numericSpan(text string) bool {
	digits := false
	for _, c := range text {
		switch genCatOf(c) {
		case gcDecimalNumber:
			digits = true
		case gcLowercaseLetter, gcModifierLetter, gcOtherLetter, gcTitlecaseLetter, gcUppercaseLetter:
			return false
		}
	}
	return digits
}

// mirror replaces brackets by those they show as in right-to-left text.
func (b *otBuffer) mirror(f *Font) {
	for i := range b.info {
		if m, ok := Mirrored(b.info[i].cp); ok && f.glyph(m).g != 0 {
			b.info[i].cp = m
		}
	}
}

// setUnicodeProps sets a glyph's Unicode properties
// (_hb_glyph_info_set_unicode_props).
func (b *otBuffer) setUnicodeProps(g *otGlyph) {
	u := g.cp
	gc := genCatOf(u)
	props := uint16(gc)
	if u >= 0x80 {
		if isDefaultIgnorable(u) {
			b.hasIgnorables = true
			props |= upIgnorable
			switch {
			case u == 0x200c:
				props |= upZWNJ
			case u == 0x200d:
				props |= upZWJ
			case u >= 0x180b && u <= 0x180d || u == 0x180f, u >= 0xe0020 && u <= 0xe007f:
				props |= upHidden
			case u == 0x034f:
				b.hasCGJ = true
				props |= upHidden
			}
		}
		if gc == gcSpacingMark || gc == gcEnclosingMark || gc == gcNonSpacingMark {
			b.hasContinuations = true
			props |= upContinuation
			props |= uint16(modifiedCCC(u)) << 8
		}
	}
	g.uprops = props
}

func (b *otBuffer) setContinuation(g *otGlyph) {
	g.uprops |= upContinuation
	b.hasContinuations = true
}

// insertDottedCircle puts a dotted circle before a mark that starts the
// text, when no text precedes it (hb_insert_dotted_circle; Chrome marks
// the start of a text so).
func (b *otBuffer) insertDottedCircle(f *Font) {
	if b.pre != 0 || !b.info[0].isUnicodeMark() {
		return
	}
	dc := f.glyph(0x25cc).g
	if dc == 0 {
		return
	}
	g := otGlyph{cp: 0x25cc, cluster: b.info[0].cluster, mask: b.info[0].mask}
	b.setUnicodeProps(&g)
	b.info = append(b.info, otGlyph{})
	copy(b.info[1:], b.info)
	b.info[0] = g
}

// formClusters merges the clusters of each base and its continuations
// (hb_form_clusters).
func (b *otBuffer) formClusters() {
	if !b.hasContinuations {
		return
	}
	b.info[0].uprops &^= upContinuation
	for start := 0; start < len(b.info); {
		end := start + 1
		for end < len(b.info) && b.info[end].uprops&upContinuation != 0 {
			end++
		}
		b.mergeClusters(start, end)
		start = end
	}
}

// isDefaultIgnorable is HarfBuzz's is_default_ignorable.
func isDefaultIgnorable(c rune) bool {
	switch c >> 8 {
	case 0x00:
		return c == 0xad
	case 0x03:
		return c == 0x34f
	case 0x06:
		return c == 0x61c
	case 0x17:
		return c == 0x17b4 || c == 0x17b5
	case 0x18:
		return c >= 0x180b && c <= 0x180f
	case 0x20:
		return c >= 0x200b && c <= 0x200f || c >= 0x202a && c <= 0x202e || c >= 0x2060 && c <= 0x206f
	case 0xfe:
		return c >= 0xfe00 && c <= 0xfe0f || c == 0xfeff
	case 0xff:
		return c >= 0xfff0 && c <= 0xfff8
	}
	return c >= 0x1d173 && c <= 0x1d17a || c >= 0xe0000 && c <= 0xe0fff
}

// genCatOf returns the general category of c, in HarfBuzz's order.
func genCatOf(c rune) int {
	if c < 0x80 {
		switch {
		case c < 0x20 || c == 0x7f:
			return gcControl
		case c == ' ':
			return gcSpaceSeparator
		case c >= '0' && c <= '9':
			return gcDecimalNumber
		case c >= 'a' && c <= 'z':
			return gcLowercaseLetter
		case c >= 'A' && c <= 'Z':
			return gcUppercaseLetter
		}
	}
	for _, t := range genCats {
		if unicode.Is(t.t, c) {
			return t.gc
		}
	}
	return gcUnassigned
}

var genCats = []struct {
	t  *unicode.RangeTable
	gc int
}{
	{unicode.Lo, gcOtherLetter}, {unicode.Mn, gcNonSpacingMark}, {unicode.Mc, gcSpacingMark},
	{unicode.Me, gcEnclosingMark}, {unicode.Po, gcOtherPunct}, {unicode.Nd, gcDecimalNumber},
	{unicode.Cf, gcFormat}, {unicode.Zs, gcSpaceSeparator}, {unicode.Ll, gcLowercaseLetter},
	{unicode.Lu, gcUppercaseLetter}, {unicode.Lt, gcTitlecaseLetter}, {unicode.Lm, gcModifierLetter},
	{unicode.Nl, gcLetterNumber}, {unicode.No, gcOtherNumber}, {unicode.Pc, gcConnectPunct},
	{unicode.Pd, gcDashPunct}, {unicode.Pe, gcClosePunct}, {unicode.Pf, gcFinalPunct},
	{unicode.Pi, gcInitialPunct}, {unicode.Ps, gcOpenPunct}, {unicode.Sc, gcCurrencySymbol},
	{unicode.Sk, gcModifierSymbol}, {unicode.Sm, gcMathSymbol}, {unicode.So, gcOtherSymbol},
	{unicode.Zl, gcLineSeparator}, {unicode.Zp, gcParagraphSeparator}, {unicode.Cc, gcControl},
	{unicode.Co, gcPrivateUse}, {unicode.Cs, gcSurrogate},
}

// modifiedCCC returns HarfBuzz's modified combining class of c: the
// canonical combining class, but some reordered for shaping.
func modifiedCCC(c rune) uint8 {
	switch c {
	case 0x1a60, 0x0fc6:
		return 254
	case 0x0f39:
		return 127
	}
	switch ccc := cccOf(c); ccc {
	case 84:
		return 4 // Telugu length marks
	case 91:
		return 5
	case 103:
		return 3 // Thai sara u, uu
	case 130:
		return 132 // Tibetan
	case 132:
		return 131
	default:
		if ccc >= 10 && ccc <= 36 {
			return hebrewArabicCCC[ccc-10]
		}
		return ccc
	}
}

var hebrewArabicCCC = [...]uint8{22, 15, 16, 17, 23, 18, 19, 20, 21, 14, 24, 12, 25, 13, 10, 11, 26,
	28, 29, 30, 31, 32, 33, 27, 34, 35, 36}

// Unicode normalization data for the characters shaped, from
// golang.org/x/text: canonical combining classes (a table below
// denseRunes, read once), decompositions into two characters and the
// compositions NFC forms (remembered as asked).
var unorm struct {
	once   sync.Once
	dense  []uint8
	mu     sync.Mutex
	ccc    map[rune]uint8
	decomp map[rune][2]rune
	comp   map[[2]rune]rune // -1: none
}

func cccOf(c rune) uint8 {
	if c >= 0 && c < denseRunes {
		unorm.once.Do(func() {
			unorm.dense = make([]uint8, denseRunes)
			for r := rune(0x300); r < denseRunes; r++ {
				unorm.dense[r] = norm.NFD.PropertiesString(string(r)).CCC()
			}
		})
		return unorm.dense[c]
	}
	unorm.mu.Lock()
	defer unorm.mu.Unlock()
	if v, ok := unorm.ccc[c]; ok {
		return v
	}
	if unorm.ccc == nil {
		unorm.ccc = map[rune]uint8{}
	}
	v := norm.NFD.PropertiesString(string(c)).CCC()
	unorm.ccc[c] = v
	return v
}

// decomposeUnicode returns the canonical decomposition of ab into a and
// b (b 0 for a singleton): the last character of its full decomposition
// and what the others compose to.
func decomposeUnicode(ab rune) (a, b rune, ok bool) {
	unorm.mu.Lock()
	defer unorm.mu.Unlock()
	if d, ok := unorm.decomp[ab]; ok {
		return d[0], d[1], d[0] != 0
	}
	if unorm.decomp == nil {
		unorm.decomp = map[rune][2]rune{}
	}
	var d [2]rune
	if ab < 0xac00 || ab > 0xd7a3 { // (Hangul syllables are not shaped here)
		if full := norm.NFD.PropertiesString(string(ab)).Decomposition(); len(full) > 0 {
			last, n := utf8.DecodeLastRune(full)
			if n == len(full) {
				d = [2]rune{last, 0} // a singleton
			} else {
				first := norm.NFC.String(string(full[:len(full)-n]))
				if r, m := utf8.DecodeRuneInString(first); m == len(first) && r != ab {
					d = [2]rune{r, last}
				}
			}
		}
	}
	unorm.decomp[ab] = d
	return d[0], d[1], d[0] != 0
}

// composeUnicode returns the canonical composition of a and b that NFC
// forms.
func composeUnicode(a, b rune) (rune, bool) {
	k := [2]rune{a, b}
	unorm.mu.Lock()
	ab, ok := unorm.comp[k]
	unorm.mu.Unlock()
	if ok {
		return ab, ab > 0
	}
	ab = -1
	s := norm.NFC.String(string(a) + string(b))
	if r, n := utf8.DecodeRuneInString(s); n == len(s) && n > 0 {
		ab = r
	}
	unorm.mu.Lock()
	if unorm.comp == nil {
		unorm.comp = map[[2]rune]rune{}
	}
	unorm.comp[k] = ab
	unorm.mu.Unlock()
	return ab, ab > 0
}

// normalize decomposes the characters into those the font has, reorders
// marks by combining class and recomposes what the font has composed
// (_hb_ot_shape_normalize), mapping characters to glyphs.
func (b *otBuffer) normalize(p *otPlan, f *Font) {
	sh := p.shaper
	shortCircuit := sh.normalization != normComposedDiacriticsNoShortCircuit
	decompose := sh.decompose
	if decompose == nil {
		decompose = decomposeUnicode
	}
	compose := sh.compose
	if compose == nil {
		compose = composeUnicode
	}
	glyphOf := func(r rune) (uint16, bool) {
		g := f.glyph(r).g
		return g, g != 0
	}
	output := func(u rune, g uint16) {
		o := b.outputGlyph(g)
		o.cp = u
		b.setUnicodeProps(o)
	}
	var dec func(shortest bool, ab rune) int
	dec = func(shortest bool, ab rune) int {
		a, c, ok := decompose(ab)
		if !ok {
			return 0
		}
		var cg uint16
		if c != 0 {
			if cg, ok = glyphOf(c); !ok {
				return 0
			}
		}
		ag, hasA := glyphOf(a)
		if shortest && hasA {
			output(a, ag)
			if c != 0 {
				output(c, cg)
				return 2
			}
			return 1
		}
		if n := dec(shortest, a); n > 0 {
			if c != 0 {
				output(c, cg)
				return n + 1
			}
			return n
		}
		if hasA {
			output(a, ag)
			if c != 0 {
				output(c, cg)
				return 2
			}
			return 1
		}
		return 0
	}
	decomposeCurrent := func(shortest bool) {
		u := b.cur().cp
		if g, ok := glyphOf(u); shortest && ok {
			b.cur().gid = g
			b.nextGlyph()
			return
		}
		if dec(shortest, u) > 0 {
			b.skipGlyph()
			return
		}
		g, _ := glyphOf(u)
		if g == 0 && u == 0x2011 {
			g, _ = glyphOf(0x2010)
		}
		b.cur().gid = g
		b.nextGlyph()
	}
	// first round: decompose
	allSimple := true
	b.clearOutput()
	count := len(b.info)
	b.idx = 0
	for b.idx < count && b.successful {
		end := b.idx + 1
		for end < count && !b.info[end].isUnicodeMark() {
			end++
		}
		if end < count {
			end-- // a base for the marks to cluster with
		}
		for b.idx < end && b.successful {
			decomposeCurrent(shortCircuit)
		}
		if b.idx == count {
			break
		}
		allSimple = false
		for end = b.idx + 1; end < count && b.info[end].isUnicodeMark(); end++ {
		}
		b.decomposeCluster(end, f, decomposeCurrent)
	}
	b.sync()
	// second round: reorder marks
	if !allSimple {
		info := b.info
		for i := 0; i < len(info); i++ {
			if info[i].ccc() == 0 {
				continue
			}
			end := i + 1
			for end < len(info) && info[end].ccc() != 0 {
				end++
			}
			if end-i <= 32 {
				b.sort(i, end, func(x, y *otGlyph) int { return int(x.ccc()) - int(y.ccc()) })
				if p.shaper.reorderMarks != nil {
					p.shaper.reorderMarks(b, i, end)
				}
			}
			i = end
		}
	}
	if b.hasCGJ {
		// a CGJ that prevented no reordering may be skipped
		info := b.info
		for i := 1; i+1 < len(info); i++ {
			if info[i].cp == 0x034f && (info[i+1].ccc() == 0 || info[i-1].ccc() <= info[i+1].ccc()) {
				info[i].uprops &^= upHidden
			}
		}
	}
	// third round: recompose
	if allSimple || !b.successful {
		return
	}
	b.clearOutput()
	count = len(b.info)
	starter := 0
	b.nextGlyph()
	for b.idx < count {
		cur := b.cur()
		if cur.isUnicodeMark() && (starter == len(b.out)-1 || b.prev().ccc() < cur.ccc()) {
			if ab, ok := compose(b.out[starter].cp, cur.cp); ok {
				if g, ok := glyphOf(ab); ok {
					b.nextGlyph()
					b.mergeOutClusters(starter, len(b.out))
					b.out = b.out[:len(b.out)-1]
					s := &b.out[starter]
					s.cp, s.gid = ab, g
					b.setUnicodeProps(s)
					continue
				}
			}
		}
		b.nextGlyph()
		if b.prev().ccc() == 0 {
			starter = len(b.out) - 1
		}
	}
	b.sync()
}

// decomposeCluster decomposes a base and its marks (to end); a variation
// selector among them leaves them as they are, the sequence's glyph from
// the font's cmap format 14 if it has one.
func (b *otBuffer) decomposeCluster(end int, f *Font, decomposeCurrent func(bool)) {
	for i := b.idx; i < end; i++ {
		if c := b.info[i].cp; c >= 0xfe00 && c <= 0xfe0f || c >= 0xe0100 && c <= 0xe01ef {
			for b.idx < end {
				g := b.cur()
				g.gid = f.glyph(g.cp).g
				if b.idx+1 < end {
					vs := b.info[b.idx+1].cp
					if vs >= 0xfe00 && vs <= 0xfe0f || vs >= 0xe0100 && vs <= 0xe01ef {
						if v, ok := f.variant(g.cp, vs); ok {
							g.gid = v
							b.nextGlyph()
							b.skipGlyph()
							continue
						}
					}
				}
				b.nextGlyph()
			}
			return
		}
	}
	for b.idx < end && b.successful {
		decomposeCurrent(false)
	}
}
