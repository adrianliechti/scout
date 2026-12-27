package font

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/image/font/sfnt"
)

// Optional features: text styles turn on or off features of a font
// (font-variant-numeric: tabular-nums, font-feature-settings: "ss01").
// Featured returns the font with its features set so. Most such features
// replace single glyphs by others, whatever is around them, so the font
// returned maps the characters to the glyphs that replace theirs, and
// its text is as fast as any other. What else they do (fractions,
// discretionary ligatures, contextual forms) the layout engine does, for
// the words that have a glyph it may happen to (context.go).

// Feature is a feature a style sets: its tag and value, 0 for off.
type Feature struct {
	Tag   string
	Value int
}

// FeatureSet returns features in the form Featured takes them: a later
// one of a tag wins, and those that change nothing (off, and not on by
// default) are left out.
func FeatureSet(fs []Feature) string {
	var out []Feature
	for _, f := range fs {
		if len(f.Tag) != 4 {
			continue
		}
		if i := slices.IndexFunc(out, func(o Feature) bool { return o.Tag == f.Tag }); i >= 0 {
			out[i] = f
		} else {
			out = append(out, f)
		}
	}
	out = slices.DeleteFunc(out, func(f Feature) bool { return f.Value <= 0 && !onByDefault(f.Tag) })
	slices.SortFunc(out, func(a, b Feature) int { return strings.Compare(a.Tag, b.Tag) })
	var sb strings.Builder
	for _, f := range out {
		fmt.Fprintf(&sb, "%s%d ", f.Tag, max(f.Value, 0))
	}
	return sb.String()
}

// JoinFeatureSets returns the features of two sets, those of b winning.
func JoinFeatureSets(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return FeatureSet(append(parseFeatureSet(a), parseFeatureSet(b)...))
}

// parseFeatureSet reads what FeatureSet returned.
func parseFeatureSet(set string) (fs []Feature) {
	for len(set) > 4 {
		v, rest, _ := strings.Cut(set[4:], " ")
		n, err := strconv.Atoi(v)
		if err != nil {
			break
		}
		fs = append(fs, Feature{set[:4], n})
		set = rest
	}
	return fs
}

// onByDefault reports whether text has a feature on that no style asks
// for (those styles set as Features aside).
func onByDefault(tg string) bool {
	switch tg {
	case "ccmp", "locl", "mark", "mkmk", "abvm", "blwm", "curs", "dist", "rclt", "rvrn", "ltra", "ltrm", "rtla", "rtlm",
		"numr", "dnom", "frac":
		return true
	}
	return complexFeatures[tg]
}

// complexFeatures are the features the shapers of complex scripts turn on.
var complexFeatures = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields("nukt akhn rphf rkrf pref blwf abvf half pstf vatu cjct cfar init medi fina isol med2 fin2 fin3 " +
		"pres abvs blws psts haln mset stch ljmo vjmo tjmo") {
		m[t] = true
	}
	return m
}()

// SetOwnCaps notes that a composite's primary face has the capitals its
// style asks for (font-variant-caps), so that runs synthesize none.
func (f *Font) SetOwnCaps() { f.comp.ownCaps = true }

// OwnCaps reports whether SetOwnCaps was called.
func (f *Font) OwnCaps() bool { return f.comp != nil && f.comp.ownCaps }

// HasFeature reports whether the font (of a composite, its primary face)
// has a feature of its own to substitute or position glyphs with.
func (f *Font) HasFeature(tg string) bool {
	f = f.primary()
	f.load()
	o := f.ot()
	t := tag(tg)
	return o.gsub.findFeatureAnywhere(t) >= 0 || o.gpos.findFeatureAnywhere(t) >= 0
}

// Featured returns the font with features set (FeatureSet): the font
// itself if it has none of them.
func (f *Font) Featured(set string) *Font {
	if set == "" || f.comp != nil {
		return f
	}
	if f.base != nil {
		f = f.base
	}
	f.load()
	f.instMu.Lock()
	defer f.instMu.Unlock()
	if g, ok := f.featured[set]; ok {
		return g
	}
	g := f
	o := f.ot()
	var has []Feature
	for _, ft := range parseFeatureSet(set) {
		if t := tag(ft.Tag); o.gsub.findFeatureAnywhere(t) >= 0 || o.gpos.findFeatureAnywhere(t) >= 0 {
			has = append(has, ft)
		}
	}
	if len(has) > 0 {
		own := FeatureSet(has)
		if g = f.featured[own]; g == nil {
			g = f.withFeatures(own, has)
		}
		if f.featured == nil {
			f.featured = map[string]*Font{}
		}
		f.featured[own] = g
	}
	if f.featured == nil {
		f.featured = map[string]*Font{}
	}
	f.featured[set] = g
	return g
}

// derive shares the face's immutable data, with separate caches.
func (f *Font) derive() *Font {
	g := &Font{file: f.file, class: f.class, bold: f.bold, ital: f.ital, embedded: f.embedded,
		sf: f.sf, data: f.data, upem: f.upem, ascent: f.ascent, descent: f.descent, lineGap: f.lineGap,
		xHeight: f.xHeight, capHeight: f.capHeight, avgCharWidth: f.avgCharWidth, maxCharWidth: f.maxCharWidth,
		typoAscent: f.typoAscent, typoDescent: f.typoDescent, tall: f.tall, trak: f.trak, advUpem: f.advUpem, advanceDeltas: f.advanceDeltas,
		kern: f.kern, lig: f.lig, ccmp: f.ccmp, color: f.color, uvs: f.uvs, lazy: f.lazy, complex: f.complex,
		overrides: f.overrides, dense: f.dense, other: map[rune]glyphInfo{}}
	g.once.Do(func() {})
	return g
}

// withFeatures returns a font of f's data with features set.
func (f *Font) withFeatures(set string, fs []Feature) *Font {
	g := f.derive()
	g.base, g.feats = f, set
	if g.subst = f.singles(set, fs); g.subst != nil {
		var buf sfnt.Buffer
		g.dense = slices.Clone(f.dense)
		for r := range g.dense {
			if gi := &g.dense[r]; gi.g != 0 {
				*gi = g.substituted(&buf, *gi)
			}
		}
	}
	return g
}

// substituted returns the glyph the font's features replace gi by.
func (f *Font) substituted(buf *sfnt.Buffer, gi glyphInfo) glyphInfo {
	to, ok := f.subst[gi.g]
	if !ok {
		return gi
	}
	adv, ok := f.glyphAdvance(buf, sfnt.GlyphIndex(to))
	if !ok {
		return gi
	}
	return glyphInfo{g: to, adv: adv}
}

// singles returns the glyphs that features replace one by one whatever is
// around them, by the lookups of the features in their order.
func (f *Font) singles(set string, fs []Feature) map[uint16]uint16 {
	o := f.ot()
	p := o.plan(f, planKey{script: scriptLatin, lang: otLanguage(""), feats: set})
	var m map[uint16]uint16
	for _, lm := range p.lookups[0] {
		v := p.userValue(lm)
		if v == 0 {
			continue
		}
		one, ok := o.gsub.lookups[lm.index].singles(v)
		if !ok {
			continue // (the engine's: context.go)
		}
		if m == nil {
			m = map[uint16]uint16{}
		}
		for g, to := range m {
			if t, ok := one[to]; ok {
				m[g] = t
			}
		}
		for g, to := range one {
			if _, ok := m[g]; !ok {
				m[g] = to
			}
		}
	}
	return m
}

// userValue returns the value a style's features give a lookup, 0 for one
// that none of them turns on.
func (p *otPlan) userValue(lm lookupMap) int {
	for _, ft := range p.user {
		if fm := p.feature(tag(ft.Tag)); fm != nil && fm.global && fm.index[0] >= 0 && ft.Value > 0 &&
			slices.Contains(p.face.gsub.featureLookups(fm.index[0]), lm.index) {
			return ft.Value
		}
	}
	return 0
}

// singles returns what a lookup that replaces glyphs one by one replaces
// them by, at a feature value (which picks among alternates); ok is false
// for another lookup.
func (l *otLookup) singles(value int) (m map[uint16]uint16, ok bool) {
	for i := range l.subs {
		if t := l.subs[i].typ; t != 1 && t != 3 {
			return nil, false
		}
	}
	m = map[uint16]uint16{}
	for i := range l.subs {
		st := l.subs[i].r
		for j, g := range coverageGlyphs(st.sub(st.u16(2))) {
			if _, ok := m[g]; ok {
				continue // (an earlier subtable's)
			}
			switch format := st.u16(0); {
			case l.subs[i].typ == 3:
				if format != 1 || j >= st.u16(4) {
					continue
				}
				if set := st.sub(st.u16(6 + 2*j)); value <= set.u16(0) {
					m[g] = uint16(set.u16(2 * value))
				}
			case format == 1:
				m[g] = uint16(int(g) + int(st.i16(4)))
			case format == 2 && j < st.u16(4):
				m[g] = uint16(st.u16(6 + 2*j))
			}
		}
	}
	return m, true
}
