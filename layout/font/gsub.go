package font

import (
	"slices"
	"sort"
	"unicode/utf8"

	"golang.org/x/image/font/sfnt"
)

// Ligatures from the GSUB table: the ligature substitutions (lookup type
// 4, also wrapped in type 7 extensions) of the features browsers apply by
// default ('liga', 'clig' and 'rlig'), per the OpenType specification.
// Other lookup types ('clig' is often contextual) and lookup flags are not
// read: a ligature joins consecutive glyphs.
//
// The ligatures of 'ccmp' (glyph composition, which HarfBuzz applies to
// all text) are kept apart: they join the characters of a cluster set as
// one (Run.Glyphs, shapeCluster), such as the emoji sequences of Noto
// Color Emoji, skipping the joiners and variation selectors a ligature
// does not list as HarfBuzz does (auto-ZWJ).
//
// HarfBuzz picks a script's features by the text's script, falling back
// to the DFLT script, and applies the enabled lookups in lookup order,
// each over the whole text. Run applies them the same way over the few
// glyphs around a ligature (Run.Cluster).

// Features are OpenType ligature features.
type Features uint8

const (
	Liga Features = 1 << iota // standard ligatures
	Clig                      // contextual ligatures (their ligature lookups)
	Rlig                      // required ligatures
	Ccmp                      // glyph composition (the ligatures of clusters)
	Kern                      // kerning (Run.NoKern)
	Calt                      // contextual alternates (context.go)

	// DefaultFeatures are the ligature features browsers apply by default
	// (Ccmp, which they apply too, joins the characters of a cluster).
	DefaultFeatures = Liga | Clig | Rlig | Calt
)

func featureOf(tag string) Features {
	switch tag {
	case "liga":
		return Liga
	case "clig":
		return Clig
	case "rlig":
		return Rlig
	case "ccmp":
		return Ccmp
	}
	return 0
}

// Script classes of text, by which a font's GSUB script is picked.
const (
	scLatin = iota // also common characters (digits, punctuation)
	scGreek
	scCyrillic
	scArabic
	scHebrew
	scOther
	numScripts
)

// scriptTags are the GSUB script tags tried for a script class, in
// HarfBuzz's order (hb_ot_layout_table_select_script).
var scriptTags = [numScripts][]string{
	scLatin:    {"latn", "DFLT", "dflt"},
	scGreek:    {"grek", "DFLT", "dflt", "latn"},
	scCyrillic: {"cyrl", "DFLT", "dflt", "latn"},
	scArabic:   {"arab", "DFLT", "dflt", "latn"},
	scHebrew:   {"hebr", "DFLT", "dflt", "latn"},
	scOther:    {"DFLT", "dflt", "latn"},
}

// scriptOf returns the script class of a character.
func scriptOf(c rune) int {
	switch {
	case c < 0x370:
		return scLatin
	case c < 0x400:
		return scGreek
	case c < 0x530:
		return scCyrillic
	case c >= 0x590 && c < 0x600, c >= 0xfb1d && c < 0xfb50:
		return scHebrew
	case c >= 0x600 && c < 0x700, c >= 0x750 && c < 0x780, c >= 0x8a0 && c < 0x900,
		c >= 0xfb50 && c < 0xfe00, c >= 0xfe70 && c < 0xff00:
		return scArabic
	case c >= 0x1c80 && c < 0x1c90, c >= 0x2de0 && c < 0x2e00, c >= 0xa640 && c < 0xa6a0:
		return scCyrillic
	case c >= 0x1f00 && c < 0x2000:
		return scGreek
	case c >= 0x1e00 && c < 0x1f00, c >= 0x2000 && c < 0x2c00, c >= 0x2c60 && c < 0x2c80,
		c >= 0xa720 && c < 0xa800, c >= 0xfb00 && c < 0xfb07, c >= 0xff00 && c < 0xff5f:
		return scLatin
	}
	return scOther
}

// ligTable is a font's ligature lookups.
type ligTable struct {
	lookups []ligLookup // in lookup order
	// role says by glyph whether it starts a ligature (roleFirst) or
	// continues one (roleComp) in some lookup
	role []uint8
}

const (
	roleFirst = 1 << iota
	roleComp
)

type ligLookup struct {
	index int                  // in the GSUB lookup list
	feats [numScripts]Features // the features enabling it, by script class
	first []uint16             // the glyphs ligatures start with, ascending
	sets  [][]ligature         // their ligatures, in order of preference
}

type ligature struct {
	glyph uint16
	adv   uint16   // font units
	comps []uint16 // the components after the first
}

// ligUnit is a glyph of text being shaped and the characters it stands
// for.
type ligUnit struct {
	g, adv   uint16
	n, chars int  // length in bytes and characters
	ign      bool // a default ignorable (shapeCluster)
}

// apply substitutes the lookup's ligatures in u, left to right.
func (lk *ligLookup) apply(u []ligUnit) []ligUnit {
	w := 0
	for i := 0; i < len(u); {
		k, lig := lk.match(u[i:])
		if k == 0 {
			u[w] = u[i]
			w++
			i++
			continue
		}
		m := ligUnit{g: lig.glyph, adv: lig.adv}
		for _, x := range u[i : i+k] {
			m.n += x.n
			m.chars += x.chars
		}
		u[w] = m
		w++
		i += k
	}
	return u[:w]
}

// match returns the number of glyphs at the start of u that a ligature
// joins, and the ligature (0 for none).
func (lk *ligLookup) match(u []ligUnit) (int, *ligature) {
	i, ok := slices.BinarySearch(lk.first, u[0].g)
	if !ok {
		return 0, nil
	}
	set := lk.sets[i]
next:
	for j := range set {
		lig := &set[j]
		if len(lig.comps) >= len(u) {
			continue
		}
		for k, c := range lig.comps {
			if u[1+k].g != c {
				continue next
			}
		}
		return 1 + len(lig.comps), lig
	}
	return 0, nil
}

// parseGSUBLigatures reads the ligature lookups of the features want of
// a GSUB table; advance returns a glyph's advance in font units.
func parseGSUBLigatures(gsub []byte, numGlyphs int, want Features, advance func(uint16) uint16) *ligTable {
	if len(gsub) < 10 {
		return nil
	}
	g := reader{gsub}
	scripts := g.sub(g.u16(4))
	features := g.sub(g.u16(6))
	lookups := g.sub(g.u16(8))
	nFeatures := features.u16(0)
	// the features enabling each lookup, by script class
	enabled := map[int]*[numScripts]Features{}
	for sc := range numScripts {
		ls := defaultLangSys(scripts, scriptTags[sc])
		if ls.b == nil {
			continue
		}
		idx := make([]int, 0, 1+ls.u16(4))
		if req := ls.u16(2); req != 0xffff {
			idx = append(idx, req)
		}
		for i, n := 0, ls.u16(4); i < n; i++ {
			idx = append(idx, ls.u16(6+2*i))
		}
		for _, fi := range idx {
			rec := 2 + 6*fi
			if fi >= nFeatures || rec+6 > len(features.b) {
				continue
			}
			ft := featureOf(string(features.b[rec:rec+4])) & want
			if ft == 0 {
				continue
			}
			fr := features.sub(features.u16(rec + 4))
			for j, m := 0, fr.u16(2); j < m; j++ {
				li := fr.u16(4 + 2*j)
				e := enabled[li]
				if e == nil {
					e = new([numScripts]Features)
					enabled[li] = e
				}
				e[sc] |= ft
			}
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	order := make([]int, 0, len(enabled))
	for li := range enabled {
		order = append(order, li)
	}
	sort.Ints(order)
	t := &ligTable{role: make([]uint8, numGlyphs)}
	advs := map[uint16]uint16{}
	// (a malformed font's counts are bounded by these, not by its data)
	budget := ligBudget{subtables: maxSubtables, ligatures: maxLigatures}
	for _, li := range order {
		if li >= lookups.u16(0) {
			continue
		}
		lk := lookups.sub(lookups.u16(2 + 2*li))
		typ := lk.u16(0)
		sets := map[uint16][]ligature{}
		for si, n := 0, lk.u16(4); si < n && budget.subtables > 0; si++ {
			budget.subtables--
			st := lk.sub(lk.u16(6 + 2*si))
			if typ == 7 && st.u16(0) == 1 {
				if st.u16(2) != 4 {
					continue
				}
				st = st.sub(st.u32(4))
			} else if typ != 4 {
				continue
			}
			parseLigatureSubst(st, numGlyphs, sets, &budget)
		}
		if len(sets) == 0 {
			continue
		}
		l := ligLookup{index: li, feats: *enabled[li]}
		for first := range sets {
			l.first = append(l.first, first)
		}
		slices.Sort(l.first)
		for _, first := range l.first {
			set := sets[first]
			for i := range set {
				a, ok := advs[set[i].glyph]
				if !ok {
					a = advance(set[i].glyph)
					advs[set[i].glyph] = a
				}
				set[i].adv = a
				for _, c := range set[i].comps {
					t.role[c] |= roleComp
				}
			}
			t.role[first] |= roleFirst
			l.sets = append(l.sets, set)
		}
		t.lookups = append(t.lookups, l)
	}
	if len(t.lookups) == 0 {
		return nil
	}
	return t
}

// defaultLangSys returns the default language system of the first of
// tags the script list has (a script without one has no features).
func defaultLangSys(scripts reader, tags []string) reader {
	n := scripts.u16(0)
	for _, tag := range tags {
		for i := range n {
			rec := 2 + 6*i
			if rec+6 > len(scripts.b) || string(scripts.b[rec:rec+4]) != tag {
				continue
			}
			s := scripts.sub(scripts.u16(rec + 4))
			if s.b == nil {
				return reader{}
			}
			if off := s.u16(0); off != 0 {
				return s.sub(off)
			}
			for j, m := 0, s.u16(2); j < m; j++ { // a 'dflt' language system
				lr := 4 + 6*j
				if lr+6 <= len(s.b) && string(s.b[lr:lr+4]) == "dflt" {
					return s.sub(s.u16(lr + 4))
				}
			}
			return reader{}
		}
	}
	return reader{}
}

// maxLigatures bounds the ligatures read from a font.
const maxLigatures = 1 << 17

type ligBudget struct{ subtables, ligatures int }

// parseLigatureSubst adds the ligatures of a ligature substitution
// subtable to sets, after those of earlier subtables.
func parseLigatureSubst(st reader, numGlyphs int, sets map[uint16][]ligature, budget *ligBudget) {
	if st.u16(0) != 1 {
		return
	}
	cov := coverageGlyphs(st.sub(st.u16(2)))
	for i, n := 0, st.u16(4); i < n && i < len(cov); i++ {
		first := cov[i]
		if first == 0 || int(first) >= numGlyphs {
			continue
		}
		ls := st.sub(st.u16(6 + 2*i))
		for j, m := 0, ls.u16(0); j < m && budget.ligatures > 0; j++ {
			budget.ligatures--
			lg := ls.sub(ls.u16(2 + 2*j))
			cnt := lg.u16(2)
			if cnt < 1 || 4+2*(cnt-1) > len(lg.b) {
				continue
			}
			lig := ligature{glyph: uint16(lg.u16(0)), comps: make([]uint16, cnt-1)}
			ok := int(lig.glyph) < numGlyphs
			for k := range lig.comps {
				c := lg.u16(4 + 2*k)
				ok = ok && c != 0 && c < numGlyphs
				lig.comps[k] = uint16(c)
			}
			if ok {
				sets[first] = append(sets[first], lig)
			}
		}
	}
}

// coverageGlyphs returns the glyphs of a coverage table by coverage index.
func coverageGlyphs(c reader) []uint16 {
	var out []uint16
	switch c.u16(0) {
	case 1:
		n := c.u16(2)
		out = make([]uint16, 0, n)
		for i := range n {
			out = append(out, uint16(c.u16(4+2*i)))
		}
	case 2:
		for i, n := 0, c.u16(2); i < n; i++ {
			o := 4 + 6*i
			start, end, idx := c.u16(o), c.u16(o+2), c.u16(o+4)
			if end < start || idx != len(out) || end-start > 0xffff {
				continue
			}
			for g := start; g <= end; g++ {
				out = append(out, uint16(g))
			}
		}
	}
	return out
}

// maxIconName bounds the characters of an icon font's ligature name.
const maxIconName = 64

// Ligature returns the glyph the ligatures of the face that sets s's
// first character form of the whole of s, as icon fonts set icon names
// ("home"), and its advance at size px. ok is false when they form none.
func (f *Font) Ligature(s string, size float64) (g Glyph, adv float64, ok bool) {
	c, _ := utf8.DecodeRuneInString(s)
	if len(s) < 2 || utf8.RuneCountInString(s) > maxIconName {
		return g, 0, false
	}
	face := f
	var seg *segment
	if f.comp != nil {
		face, seg = f.comp.pick(c)
	}
	face.load()
	t := face.lig
	if t == nil {
		return g, 0, false
	}
	u := make([]ligUnit, 0, len(s))
	for _, r := range s {
		gi := face.glyph(r)
		if gi.g == 0 {
			return g, 0, false
		}
		u = append(u, ligUnit{g: gi.g, adv: gi.adv, n: utf8.RuneLen(r), chars: 1})
	}
	sc := scriptOf(c)
	for i := range t.lookups {
		if lk := &t.lookups[i]; lk.feats[sc] != 0 {
			u = lk.apply(u)
		}
	}
	if len(u) != 1 {
		return g, 0, false
	}
	g = Glyph{Font: face, ID: u[0].g}
	if seg != nil {
		g.Bold, g.Oblique = seg.Bold, seg.Oblique
	}
	return g, (float64(u[0].adv) + face.advanceDelta(u[0].g)) * face.advanceScale(size), true
}

// shapeCluster sets s, the characters of a cluster, in face f: their
// glyphs (a variation sequence's from cmap format 14, else the
// character's, its selector consumed), joined by the
// face's 'ccmp' and ligature lookups of feats, in lookup order, a
// ligature skipping the default ignorables it does not list (HarfBuzz's
// auto-ZWJ matching; it takes those between its components). Ignorables
// no ligature took are hidden by the caller. It appends to buf.
func (f *Font) shapeCluster(s string, feats Features, buf []ligUnit) []ligUnit {
	u := buf
	for i := 0; i < len(s) && len(u) < 64; {
		c, cn := utf8.DecodeRuneInString(s[i:])
		if i+cn < len(s) {
			if vs, vn := utf8.DecodeRuneInString(s[i+cn:]); vs >= 0xfe00 && vs <= 0xfe0f || vs >= 0xe0100 && vs <= 0xe01ef {
				// the sequence's glyph; else, as Blink's HarfBuzz callbacks
				// answer, the character's own, the selector consumed
				// (a ligature listing it does not form, as in Chrome)
				g, ok := f.variant(c, vs)
				if !ok {
					g = f.glyph(c).g
				}
				if g != 0 {
					var buf sfnt.Buffer
					adv, _ := f.glyphAdvance(&buf, sfnt.GlyphIndex(g))
					u = append(u, ligUnit{g: g, adv: adv, n: cn + vn, chars: 2})
					i += cn + vn
					continue
				}
			}
		}
		gi := f.glyph(c)
		u = append(u, ligUnit{g: gi.g, adv: gi.adv, n: cn, chars: 1, ign: isIgnorable(c)})
		i += cn
	}
	if len(u) == len(buf) {
		return u
	}
	base, _ := utf8.DecodeRuneInString(s)
	sc := scriptOf(base)
	// the lookups of both tables, in lookup order
	var a, b []ligLookup
	if f.ccmp != nil {
		a = f.ccmp.lookups
	}
	if f.lig != nil {
		b = f.lig.lookups
	}
	shaped := u[len(buf):]
	for len(a) > 0 || len(b) > 0 {
		var lk *ligLookup
		if len(b) == 0 || len(a) > 0 && a[0].index < b[0].index {
			lk, a = &a[0], a[1:]
			if lk.feats[sc]&Ccmp == 0 {
				continue
			}
		} else {
			lk, b = &b[0], b[1:]
			if lk.feats[sc]&feats == 0 {
				continue
			}
		}
		shaped = lk.applySkipping(shaped)
	}
	return u[:len(buf)+len(shaped)]
}

// applySkipping is apply for shapeCluster: a ligature's components may be
// separated by default ignorables, which it takes.
func (lk *ligLookup) applySkipping(u []ligUnit) []ligUnit {
	w := 0
	for i := 0; i < len(u); {
		k := 0
		var lig *ligature
		if !u[i].ign {
			k, lig = lk.matchSkipping(u[i:])
		}
		if k == 0 {
			u[w] = u[i]
			w++
			i++
			continue
		}
		m := ligUnit{g: lig.glyph, adv: lig.adv}
		for _, x := range u[i : i+k] {
			m.n += x.n
			m.chars += x.chars
		}
		u[w] = m
		w++
		i += k
	}
	return u[:w]
}

// matchSkipping returns the number of units at the start of u a ligature
// takes (its components and the ignorables between them), and the
// ligature (0 for none).
func (lk *ligLookup) matchSkipping(u []ligUnit) (int, *ligature) {
	i, ok := slices.BinarySearch(lk.first, u[0].g)
	if !ok {
		return 0, nil
	}
	set := lk.sets[i]
next:
	for j := range set {
		lig := &set[j]
		p := 1
		for _, c := range lig.comps {
			for p < len(u) && u[p].g != c && u[p].ign {
				p++
			}
			if p >= len(u) || u[p].g != c {
				continue next
			}
			p++
		}
		return p, lig
	}
	return 0, nil
}
