package font

import (
	"slices"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Standard ligatures from the GSUB table's "liga" and "rlig" features
// (lookup type 4, also wrapped in type 7 extensions), per the OpenType
// specification. Icon fonts set each icon from its name ("home") as one
// ligature glyph; scout forms them for icon font text only and sets other
// text without ligatures. The table is read the first time a font is
// asked for a ligature.

type ligature struct {
	comps []uint16 // the components after the first
	glyph uint16
}

// maxLigatures bounds the ligatures read from a font.
const maxLigatures = 1 << 17

// parseLigatures reads the standard ligatures of a GSUB table, by their
// first component.
func parseLigatures(gsub []byte) map[uint16][]ligature {
	out := map[uint16][]ligature{}
	if len(gsub) < 10 {
		return out
	}
	g := reader{gsub}
	features := g.sub(g.u16(6))
	lookups := g.sub(g.u16(8))
	var want []int
	for i, n := 0, features.u16(0); i < n; i++ {
		rec := 2 + 6*i
		if rec+6 > len(features.b) {
			break
		}
		if tag := string(features.b[rec : rec+4]); tag != "liga" && tag != "rlig" {
			continue
		}
		ft := features.sub(features.u16(rec + 4))
		for j, m := 0, ft.u16(2); j < m; j++ {
			if li := ft.u16(4 + 2*j); !slices.Contains(want, li) {
				want = append(want, li)
			}
		}
	}
	slices.Sort(want) // lookups apply in the lookup list's order
	total, subtables := 0, 0
	for _, li := range want {
		if li >= lookups.u16(0) {
			continue
		}
		lk := lookups.sub(lookups.u16(2 + 2*li))
		typ := lk.u16(0)
		for si, n := 0, lk.u16(4); si < n && subtables < maxSubtables; si++ {
			subtables++
			st := lk.sub(lk.u16(6 + 2*si))
			t := typ
			if t == 7 && st.u16(0) == 1 {
				t = st.u16(2)
				st = st.sub(st.u32(4))
			}
			if t != 4 || st.u16(0) != 1 {
				continue
			}
			sets := st.u16(4)
			coverageGlyphs(st.sub(st.u16(2)), func(first, idx int) {
				if idx >= sets || total >= maxLigatures {
					return
				}
				set := st.sub(st.u16(6 + 2*idx))
				for k, m := 0, set.u16(0); k < m && total < maxLigatures; k++ {
					l := set.sub(set.u16(2 + 2*k))
					cnt := l.u16(2)
					if cnt < 2 || 4+2*(cnt-1) > len(l.b) {
						continue
					}
					lig := ligature{glyph: uint16(l.u16(0)), comps: make([]uint16, cnt-1)}
					for c := range lig.comps {
						lig.comps[c] = uint16(l.u16(4 + 2*c))
					}
					out[uint16(first)] = append(out[uint16(first)], lig)
					total++
				}
			})
		}
	}
	return out
}

// coverageGlyphs calls fn with the glyphs of a coverage table and their
// coverage indexes.
func coverageGlyphs(c reader, fn func(g, idx int)) {
	switch c.u16(0) {
	case 1:
		for i, n := 0, min(c.u16(2), max(len(c.b)-4, 0)/2); i < n; i++ {
			fn(c.u16(4+2*i), i)
		}
	case 2:
		budget := maxRangeGlyphs
		for i, n := 0, min(c.u16(2), max(len(c.b)-4, 0)/6); i < n; i++ {
			o := 4 + 6*i
			start, end, idx := c.u16(o), c.u16(o+2), c.u16(o+4)
			for g := start; g <= end && budget > 0; g++ {
				fn(g, idx+g-start)
				budget--
			}
		}
	}
}

// maxRangeGlyphs bounds the glyphs the ranges of a coverage or class
// table count (a malformed table's ranges may overlap many times).
const maxRangeGlyphs = 1 << 17

// Ligature returns the glyph the standard ligatures of the face that sets
// s's first character form of the whole of s, as icon fonts set icon
// names, and its advance at size px. ok is false when they form none.
func (f *Font) Ligature(s string, size float64) (g Glyph, adv float64, ok bool) {
	if len(s) < 2 {
		return g, 0, false
	}
	face := f
	var seg *segment
	for _, r := range s {
		if f.comp != nil {
			face, seg = f.comp.pick(r)
		}
		break
	}
	face.load()
	if face.sf == nil {
		return g, 0, false
	}
	face.ligOnce.Do(func() { face.ligs = parseLigatures(tableDir(face.data)["GSUB"]) })
	if len(face.ligs) == 0 {
		return g, 0, false
	}
	var ids []uint16
	for _, r := range s {
		gi := face.glyph(r)
		if gi.g == 0 {
			return g, 0, false
		}
		ids = append(ids, gi.g)
	}
	for _, l := range face.ligs[ids[0]] {
		if !slices.Equal(l.comps, ids[1:]) {
			continue
		}
		var buf sfnt.Buffer
		a, err := face.sf.GlyphAdvance(&buf, sfnt.GlyphIndex(l.glyph), fixed.Int26_6(face.upem*64), 0)
		if err != nil {
			return g, 0, false
		}
		g = Glyph{Font: face, ID: l.glyph}
		if seg != nil {
			g.Bold, g.Oblique = seg.Bold, seg.Oblique
		}
		return g, float64(a) / 64 * size / face.upem, true
	}
	return g, 0, false
}
