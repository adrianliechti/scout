package font

import (
	"sync"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Vertical text (css-writing-modes-4 §5): the orientation of characters
// in vertical lines (UAX #50), the vertical metrics of faces (vhea, vmtx
// and VORG, as Blink's OpenTypeVerticalData reads them) and the vertical
// alternates of the 'vert' feature (GSUB single substitutions), which
// HarfBuzz applies to text set vertically.

// Orientation is a character's Vertical_Orientation (UAX #50).
type Orientation uint8

const (
	OrientR  Orientation = iota // rotated 90° clockwise
	OrientU                     // upright
	OrientTu                    // upright, a vertical alternate if the font has one, else upright
	OrientTr                    // a vertical alternate, else rotated
)

// VerticalOrientation returns c's Vertical_Orientation.
func VerticalOrientation(c rune) Orientation {
	if c < 0xa7 {
		return OrientR
	}
	lo, hi := 0, len(voRanges)
	for lo < hi {
		m := (lo + hi) / 2
		switch r := voRanges[m]; {
		case c < r.lo:
			hi = m
		case c > r.hi:
			lo = m + 1
		default:
			return r.o
		}
	}
	return OrientR
}

// vertData are a face's vertical metrics and alternates.
type vertData struct {
	adv  []uint16 // advance heights by glyph (the last for the glyphs after)
	tsb  []int16  // top side bearings
	vorg map[uint16]int16
	// vorgDef is VORG's default vertical origin, hasVORG whether the font
	// has the table
	vorgDef int16
	hasVORG bool
	vert    map[uint16]uint16 // 'vert' substitutions
}

var vertCache sync.Map // *Font → *vertData

func (f *Font) vertical() *vertData {
	if v, ok := vertCache.Load(f); ok {
		return v.(*vertData)
	}
	f.load()
	v := &vertData{}
	t := tableDir(f.data)
	if vh, vm := t["vhea"], t["vmtx"]; len(vh) >= 36 && len(vm) >= 4 {
		n := int(u16(vh, 34))
		if n > 0 && 4*n <= len(vm) {
			v.adv, v.tsb = make([]uint16, n), make([]int16, 0, len(vm)/2)
			for i := range n {
				v.adv[i] = u16(vm, 4*i)
				v.tsb = append(v.tsb, i16(vm, 4*i+2))
			}
			for o := 4 * n; o+2 <= len(vm); o += 2 { // the glyphs without an advance
				v.tsb = append(v.tsb, i16(vm, o))
			}
		}
	}
	if vo := t["VORG"]; len(vo) >= 8 {
		v.hasVORG, v.vorgDef = true, i16(vo, 4)
		n := int(u16(vo, 6))
		v.vorg = make(map[uint16]int16, n)
		for i := 0; i < n && 8+4*i+4 <= len(vo); i++ {
			v.vorg[u16(vo, 8+4*i)] = i16(vo, 8+4*i+2)
		}
	}
	v.vert = parseVert(t["GSUB"], f.sf.NumGlyphs())
	vertCache.Store(f, v)
	return v
}

// HasVerticalMetrics reports whether the face has vertical metrics (vhea
// and vmtx).
func (f *Font) HasVerticalMetrics() bool { return len(f.face().vertical().adv) > 0 }

// face returns the face of a non-composite font: f itself, or a
// composite's primary face.
func (f *Font) face() *Font {
	if f.comp != nil {
		return f.comp.primaryFace()
	}
	return f
}

// VerticalAdvance returns the advance of glyph g of the face set
// upright in a vertical line at size px: its vmtx advance height, else
// the font's height (Blink's fallback: ascent plus descent, rounded).
func (f *Font) VerticalAdvance(g uint16, size float64) float64 {
	f = f.face()
	v := f.vertical()
	if n := len(v.adv); n > 0 {
		return float64(v.adv[min(int(g), n-1)]) * size / f.upem
	}
	m := f.metricsAt(size)
	return m.Ascent + m.Descent
}

// VerticalOrigin returns how far below the pen the baseline of glyph g
// set upright in a vertical line goes, at size px (its horizontal origin
// is half its advance left of the line's middle): VORG's vertical origin,
// else the glyph's top plus its top side bearing in vmtx, else the
// font's ascent.
func (f *Font) VerticalOrigin(g uint16, size float64) float64 {
	f = f.face()
	v := f.vertical()
	s := size / f.upem
	if v.hasVORG {
		if o, ok := v.vorg[g]; ok && g != 0 && o != 0 {
			return float64(o) * s
		}
		return float64(v.vorgDef) * s
	}
	if n := len(v.tsb); n > 0 {
		if b := f.box(g); !b.empty {
			// (outlines are y down: the top is -y0)
			return (float64(-b.y0) + float64(v.tsb[min(int(g), n-1)])) * s
		}
		return float64(v.tsb[min(int(g), n-1)])*s + f.metricsAt(size).Ascent
	}
	return f.metricsAt(size).Ascent
}

// GlyphAdvance returns the horizontal advance of glyph g of the face at
// size px.
func (f *Font) GlyphAdvance(g uint16, size float64) float64 {
	f = f.face()
	f.load()
	var buf sfnt.Buffer
	adv, err := f.sf.GlyphAdvance(&buf, sfnt.GlyphIndex(g), fixed.Int26_6(f.upem*64), 0)
	if err != nil {
		return 0
	}
	return (float64(adv)/64 + f.advanceDelta(g)) * size / f.upem
}

// VerticalAlternate returns the glyph the face's 'vert' feature
// substitutes for g in vertical text (ok false: none).
func (f *Font) VerticalAlternate(g uint16) (uint16, bool) {
	a, ok := f.face().vertical().vert[g]
	return a, ok
}

// VerticalGlyph returns the glyph character c (glyph g of the face) is
// set with upright in a vertical line: its 'vert' alternate; with a face
// that has none, the glyph of its vertical presentation form, as
// HarfBuzz's hb_ot_rotate_chars substitutes it (「 by ﹁).
func (f *Font) VerticalGlyph(c rune, g uint16) uint16 {
	v := f.face().vertical()
	if a, ok := v.vert[g]; ok {
		return a
	}
	if len(v.vert) == 0 {
		if vc, ok := verticalForms[c]; ok {
			if vg := f.face().Glyph(vc); vg != 0 {
				return uint16(vg)
			}
		}
	}
	return g
}

// verticalForms are the vertical presentation forms of characters
// (HarfBuzz's hb_vert_char_for).
var verticalForms = map[rune]rune{
	0x2013: 0xfe32, 0x2014: 0xfe31, 0x2025: 0xfe30, 0x2026: 0xfe19,
	0x3001: 0xfe11, 0x3002: 0xfe12, 0x3008: 0xfe3f, 0x3009: 0xfe40, 0x300a: 0xfe3d, 0x300b: 0xfe3e,
	0x300c: 0xfe41, 0x300d: 0xfe42, 0x300e: 0xfe43, 0x300f: 0xfe44, 0x3010: 0xfe3b, 0x3011: 0xfe3c,
	0x3014: 0xfe39, 0x3015: 0xfe3a, 0x3016: 0xfe17, 0x3017: 0xfe18,
	0xfe4f: 0xfe34,
	0xff01: 0xfe15, 0xff08: 0xfe35, 0xff09: 0xfe36, 0xff0c: 0xfe10, 0xff1a: 0xfe13, 0xff1b: 0xfe14,
	0xff1f: 0xfe16, 0xff3b: 0xfe47, 0xff3d: 0xfe48, 0xff3f: 0xfe33, 0xff5b: 0xfe37, 0xff5d: 0xfe38,
}

// parseVert reads the single substitutions of a GSUB table's 'vert'
// features, of all its scripts.
func parseVert(gsub []byte, numGlyphs int) map[uint16]uint16 {
	if len(gsub) < 10 {
		return nil
	}
	g := reader{gsub}
	features := g.sub(g.u16(6))
	lookups := g.sub(g.u16(8))
	var idx []int
	seen := map[int]bool{}
	for i, n := 0, features.u16(0); i < n; i++ {
		rec := 2 + 6*i
		if rec+6 > len(features.b) || string(features.b[rec:rec+4]) != "vert" {
			continue
		}
		fr := features.sub(features.u16(rec + 4))
		for j, m := 0, fr.u16(2); j < m; j++ {
			if li := fr.u16(4 + 2*j); !seen[li] {
				seen[li] = true
				idx = append(idx, li)
			}
		}
	}
	var out map[uint16]uint16
	subtables := maxSubtables
	for _, li := range idx {
		if li >= lookups.u16(0) {
			continue
		}
		lk := lookups.sub(lookups.u16(2 + 2*li))
		typ := lk.u16(0)
		for si, n := 0, lk.u16(4); si < n && subtables > 0; si++ {
			subtables--
			st := lk.sub(lk.u16(6 + 2*si))
			if typ == 7 && st.u16(0) == 1 {
				if st.u16(2) != 1 {
					continue
				}
				st = st.sub(st.u32(4))
			} else if typ != 1 {
				continue
			}
			cov := coverageGlyphs(st.sub(st.u16(2)))
			if out == nil {
				out = map[uint16]uint16{}
			}
			switch st.u16(0) {
			case 1:
				d := uint16(st.u16(4))
				for _, c := range cov {
					if _, ok := out[c]; !ok && int(c+d) < numGlyphs {
						out[c] = c + d
					}
				}
			case 2:
				for i, c := range cov {
					if i >= st.u16(4) {
						break
					}
					if a := st.u16(6 + 2*i); a < numGlyphs {
						if _, ok := out[c]; !ok {
							out[c] = uint16(a)
						}
					}
				}
			}
		}
	}
	return out
}

type voRange struct {
	lo, hi rune
	o      Orientation
}

const (
	voU  = OrientU
	voTu = OrientTu
	voTr = OrientTr
)

// voRanges are the characters whose Vertical_Orientation is not R
// (VerticalOrientation.txt, Unicode 17).
var voRanges = [...]voRange{
	{0x00a7, 0x00a7, voU},
	{0x00a9, 0x00a9, voU},
	{0x00ae, 0x00ae, voU},
	{0x00b1, 0x00b1, voU},
	{0x00bc, 0x00be, voU},
	{0x00d7, 0x00d7, voU},
	{0x00f7, 0x00f7, voU},
	{0x02ea, 0x02eb, voU},
	{0x1100, 0x11ff, voU},
	{0x1401, 0x167f, voU},
	{0x18b0, 0x18ff, voU},
	{0x2016, 0x2016, voU},
	{0x2018, 0x2019, voTr},
	{0x201c, 0x201d, voTr},
	{0x2020, 0x2021, voU},
	{0x2030, 0x2031, voU},
	{0x203b, 0x203c, voU},
	{0x2042, 0x2042, voU},
	{0x2047, 0x2049, voU},
	{0x2051, 0x2051, voU},
	{0x2065, 0x2065, voU},
	{0x20dd, 0x20e0, voU},
	{0x20e2, 0x20e4, voU},
	{0x2100, 0x2101, voU},
	{0x2103, 0x2109, voU},
	{0x210f, 0x210f, voU},
	{0x2113, 0x2114, voU},
	{0x2116, 0x2117, voU},
	{0x211e, 0x2123, voU},
	{0x2125, 0x2125, voU},
	{0x2127, 0x2127, voU},
	{0x2129, 0x2129, voU},
	{0x212e, 0x212e, voU},
	{0x2135, 0x213f, voU},
	{0x2145, 0x214a, voU},
	{0x214c, 0x214d, voU},
	{0x214f, 0x2189, voU},
	{0x218c, 0x218f, voU},
	{0x221e, 0x221e, voU},
	{0x2234, 0x2235, voU},
	{0x2300, 0x2307, voU},
	{0x230c, 0x231f, voU},
	{0x2324, 0x2328, voU},
	{0x2329, 0x232a, voTr},
	{0x232b, 0x232b, voU},
	{0x237d, 0x239a, voU},
	{0x23be, 0x23cd, voU},
	{0x23cf, 0x23cf, voU},
	{0x23d1, 0x23db, voU},
	{0x23e2, 0x2422, voU},
	{0x2424, 0x24ff, voU},
	{0x25a0, 0x2619, voU},
	{0x2620, 0x2767, voU},
	{0x2776, 0x2793, voU},
	{0x2b12, 0x2b2f, voU},
	{0x2b50, 0x2b59, voU},
	{0x2b97, 0x2b97, voU},
	{0x2bb8, 0x2bd1, voU},
	{0x2bd3, 0x2beb, voU},
	{0x2bf0, 0x2bff, voU},
	{0x2e50, 0x2e51, voU},
	{0x2e80, 0x3000, voU},
	{0x3001, 0x3002, voTu},
	{0x3003, 0x3007, voU},
	{0x3008, 0x3011, voTr},
	{0x3012, 0x3013, voU},
	{0x3014, 0x301f, voTr},
	{0x3020, 0x302f, voU},
	{0x3030, 0x3030, voTr},
	{0x3031, 0x3040, voU},
	{0x3041, 0x3041, voTu},
	{0x3042, 0x3042, voU},
	{0x3043, 0x3043, voTu},
	{0x3044, 0x3044, voU},
	{0x3045, 0x3045, voTu},
	{0x3046, 0x3046, voU},
	{0x3047, 0x3047, voTu},
	{0x3048, 0x3048, voU},
	{0x3049, 0x3049, voTu},
	{0x304a, 0x3062, voU},
	{0x3063, 0x3063, voTu},
	{0x3064, 0x3082, voU},
	{0x3083, 0x3083, voTu},
	{0x3084, 0x3084, voU},
	{0x3085, 0x3085, voTu},
	{0x3086, 0x3086, voU},
	{0x3087, 0x3087, voTu},
	{0x3088, 0x308d, voU},
	{0x308e, 0x308e, voTu},
	{0x308f, 0x3094, voU},
	{0x3095, 0x3096, voTu},
	{0x3097, 0x309a, voU},
	{0x309b, 0x309c, voTu},
	{0x309d, 0x309f, voU},
	{0x30a0, 0x30a0, voTr},
	{0x30a1, 0x30a1, voTu},
	{0x30a2, 0x30a2, voU},
	{0x30a3, 0x30a3, voTu},
	{0x30a4, 0x30a4, voU},
	{0x30a5, 0x30a5, voTu},
	{0x30a6, 0x30a6, voU},
	{0x30a7, 0x30a7, voTu},
	{0x30a8, 0x30a8, voU},
	{0x30a9, 0x30a9, voTu},
	{0x30aa, 0x30c2, voU},
	{0x30c3, 0x30c3, voTu},
	{0x30c4, 0x30e2, voU},
	{0x30e3, 0x30e3, voTu},
	{0x30e4, 0x30e4, voU},
	{0x30e5, 0x30e5, voTu},
	{0x30e6, 0x30e6, voU},
	{0x30e7, 0x30e7, voTu},
	{0x30e8, 0x30ed, voU},
	{0x30ee, 0x30ee, voTu},
	{0x30ef, 0x30f4, voU},
	{0x30f5, 0x30f6, voTu},
	{0x30f7, 0x30fb, voU},
	{0x30fc, 0x30fc, voTr},
	{0x30fd, 0x3126, voU},
	{0x3127, 0x3127, voTu},
	{0x3128, 0x31b3, voU},
	{0x31b4, 0x31b7, voTu},
	{0x31b8, 0x31ba, voU},
	{0x31bb, 0x31bb, voTu},
	{0x31bc, 0x31ef, voU},
	{0x31f0, 0x31ff, voTu},
	{0x3200, 0x32fe, voU},
	{0x32ff, 0x3357, voTu},
	{0x3358, 0x337a, voU},
	{0x337b, 0x337f, voTu},
	{0x3380, 0xa4cf, voU},
	{0xa960, 0xa97f, voU},
	{0xac00, 0xd7ff, voU},
	{0xe000, 0xfaff, voU},
	{0xfe10, 0xfe1f, voU},
	{0xfe30, 0xfe48, voU},
	{0xfe50, 0xfe52, voTu},
	{0xfe53, 0xfe57, voU},
	{0xfe59, 0xfe5e, voTr},
	{0xfe5f, 0xfe62, voU},
	{0xfe67, 0xfe6f, voU},
	{0xff01, 0xff01, voTu},
	{0xff02, 0xff07, voU},
	{0xff08, 0xff09, voTr},
	{0xff0a, 0xff0b, voU},
	{0xff0c, 0xff0c, voTu},
	{0xff0e, 0xff0e, voTu},
	{0xff0f, 0xff19, voU},
	{0xff1a, 0xff1b, voTr},
	{0xff1f, 0xff1f, voTu},
	{0xff20, 0xff3a, voU},
	{0xff3b, 0xff3b, voTr},
	{0xff3c, 0xff3c, voU},
	{0xff3d, 0xff3d, voTr},
	{0xff3e, 0xff3e, voU},
	{0xff3f, 0xff3f, voTr},
	{0xff40, 0xff5a, voU},
	{0xff5b, 0xff60, voTr},
	{0xffe0, 0xffe2, voU},
	{0xffe3, 0xffe3, voTr},
	{0xffe4, 0xffe7, voU},
	{0xfff0, 0xfff8, voU},
	{0xfffc, 0xfffd, voU},
	{0x10980, 0x1099f, voU},
	{0x11580, 0x115ff, voU},
	{0x11a00, 0x11abf, voU},
	{0x13000, 0x1467f, voU},
	{0x16fe0, 0x191df, voU},
	{0x1aff0, 0x1b131, voU},
	{0x1b132, 0x1b132, voTu},
	{0x1b133, 0x1b14f, voU},
	{0x1b150, 0x1b152, voTu},
	{0x1b153, 0x1b154, voU},
	{0x1b155, 0x1b155, voTu},
	{0x1b156, 0x1b163, voU},
	{0x1b164, 0x1b168, voTu},
	{0x1b169, 0x1b2ff, voU},
	{0x1cec0, 0x1cedc, voU},
	{0x1cee0, 0x1cef0, voU},
	{0x1cefe, 0x1cfcf, voU},
	{0x1d000, 0x1d1ff, voU},
	{0x1d250, 0x1d281, voU},
	{0x1d2e0, 0x1d37f, voU},
	{0x1d800, 0x1daaf, voU},
	{0x1f000, 0x1f1ff, voU},
	{0x1f200, 0x1f201, voTu},
	{0x1f202, 0x1f7ff, voU},
	{0x1f900, 0x1faff, voU},
	{0x20000, 0x2fffd, voU},
	{0x30000, 0x3fffd, voU},
	{0xf0000, 0xffffd, voU},
	{0x100000, 0x10fffd, voU}}
