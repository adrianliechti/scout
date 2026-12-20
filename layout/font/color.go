package font

import (
	"encoding/binary"
	"io"
	"sort"
)

// Color fonts (OpenType 1.9): glyphs drawn in their own colors rather
// than filled with the text color. Emoji fonts are color fonts, in one of
// these formats:
//
//   - CBDT/CBLC: PNG bitmaps in strikes of a size (Noto Color Emoji, on
//     Linux and Android, has one strike of 109 px per em and no outlines);
//   - sbix: PNG (or JPEG) bitmaps in strikes (Apple Color Emoji);
//   - COLR v0 with CPAL: layers of outline glyphs, each filled with a
//     palette color (Segoe UI Emoji, Twemoji);
//   - COLR v1: a graph of paints, with gradients, transforms and
//     compositing (Noto Color Emoji's COLRv1 build).
//
// The SVG table is not read. colorglyph.go draws the glyphs.
//
// Chrome on Linux loads fonts with FreeType: a font without outlines takes
// its glyphs' advances from its bitmap strike (CBDT metrics) rather than
// hmtx, the strike scaled to the font size, so Noto Color Emoji's emoji
// are 136/109 em wide (hmtx has 2550/2048). Its line metrics stay those
// of hhea.

// blob is a table's data: in memory, or read from a file when needed (the
// bitmaps of a system emoji font, which can be hundreds of megabytes).
type blob struct {
	b   []byte
	r   io.ReaderAt
	off int64
	n   int
}

func (b *blob) len() int {
	if b.r != nil {
		return b.n
	}
	return len(b.b)
}

// slice returns n bytes from off, nil when they are out of range.
func (b *blob) slice(off, n int) []byte {
	if off < 0 || n < 0 || off+n > b.len() {
		return nil
	}
	if b.r == nil {
		return b.b[off : off+n]
	}
	out := make([]byte, n)
	if _, err := b.r.ReadAt(out, b.off+int64(off)); err != nil && err != io.EOF {
		return nil
	}
	return out
}

// colorFont is a font's color tables.
type colorFont struct {
	cbdt    blob
	strikes []cbStrike // CBLC's, ascending by ppem
	// bitmapOnly: the font has bitmaps and no outlines; its advances are
	// those of its largest strike
	bitmapOnly bool

	sbixStrikes []sbixStrike // ascending by ppem

	colr colrTable
	cpal [][4]uint8 // the first palette, RGBA
}

// cbStrike is a CBLC bitmap size table.
type cbStrike struct {
	ppem      int
	ascender  int // hori line metrics, px at ppem
	descender int
	subs      []cbIndex
}

// cbIndex is a CBLC index subtable: where the bitmaps of a range of
// glyphs are.
type cbIndex struct {
	first, last uint16
	indexFormat int
	imageFormat int
	dataOff     int    // imageDataOffset in CBDT
	sub         []byte // the index subtable
	big         [8]byte
}

type sbixStrike struct {
	ppem    int
	offsets []byte // its glyph data offsets
	data    blob   // the sbix table
	at      int    // the strike's offset in it
}

// cbGlyph is a bitmap glyph: its PNG (or JPEG) data and placement, in
// pixels at the strike's ppem from the pen, y up: its top left corner
// (CBDT), or bottom left corner (sbix, whose size is the image's).
type cbGlyph struct {
	png             []byte
	w, h            int
	bearingX, bearY int
	adv             int
	ppem            int
	sbix            bool
	jpeg            bool
}

// parseColor reads a font's color tables; lazy has the tables read from
// its file when needed (CBDT, sbix), by tag.
func parseColor(tables map[string][]byte, lazy map[string]blob, numGlyphs int) *colorFont {
	c := &colorFont{}
	table := func(tag string) blob {
		if b, ok := lazy[tag]; ok {
			return b
		}
		return blob{b: tables[tag]}
	}
	if cblc, cbdt := tables["CBLC"], table("CBDT"); len(cblc) >= 8 && cbdt.len() >= 4 {
		c.cbdt = cbdt
		c.strikes = parseCBLC(cblc)
	}
	if sb := table("sbix"); sb.len() >= 8 {
		hdr := sb.slice(0, 8)
		n := int(u32(hdr, 4))
		offs := sb.slice(8, 4*min(n, 64))
		for i := 0; i < len(offs)/4; i++ {
			off := int(u32(offs, 4*i))
			st := sb.slice(off, 4+4*(numGlyphs+1))
			if st == nil {
				continue
			}
			c.sbixStrikes = append(c.sbixStrikes, sbixStrike{ppem: int(u16(st, 0)), offsets: st[4:], data: sb, at: off})
		}
		sort.SliceStable(c.sbixStrikes, func(i, j int) bool { return c.sbixStrikes[i].ppem < c.sbixStrikes[j].ppem })
	}
	c.colr = parseCOLR(tables["COLR"])
	c.cpal = parseCPAL(tables["CPAL"])
	if len(c.strikes) == 0 && len(c.sbixStrikes) == 0 && !c.colr.ok() {
		return nil
	}
	_, hasGlyf := tables["glyf"]
	_, hasCFF := tables["CFF "]
	_, hasCFF2 := tables["CFF2"]
	c.bitmapOnly = len(c.strikes) > 0 && !hasGlyf && !hasCFF && !hasCFF2
	return c
}

// parseCBLC reads the strikes of a CBLC (or EBLC) table.
func parseCBLC(b []byte) []cbStrike {
	n := int(u32(b, 4))
	var out []cbStrike
	for i := 0; i < n && i < 64; i++ {
		rec := 8 + 48*i
		if rec+48 > len(b) {
			break
		}
		listOff, nSubs := int(u32(b, rec)), int(u32(b, rec+8))
		s := cbStrike{ppem: int(b[rec+45]), ascender: int(int8(b[rec+16])), descender: int(int8(b[rec+17]))}
		if bitDepth := b[rec+46]; bitDepth != 32 || s.ppem == 0 {
			continue // (EBLC's monochrome and gray bitmaps are not drawn)
		}
		for j := 0; j < nSubs && j < 1<<16; j++ {
			e := listOff + 8*j
			if e+8 > len(b) || e < 0 {
				break
			}
			first, last := uint16(u16(b, e)), uint16(u16(b, e+2))
			so := listOff + int(u32(b, e+4))
			if so+8 > len(b) || so < 0 || last < first {
				continue
			}
			ix := cbIndex{first: first, last: last, indexFormat: int(u16(b, so)), imageFormat: int(u16(b, so+2)),
				dataOff: int(u32(b, so+4)), sub: b[so:]}
			if (ix.indexFormat == 2 || ix.indexFormat == 5) && len(ix.sub) >= 20 {
				copy(ix.big[:], ix.sub[12:20])
			}
			s.subs = append(s.subs, ix)
		}
		if len(s.subs) > 0 {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ppem < out[j].ppem })
	return out
}

// locate returns the CBDT offset and length of glyph g's data in the
// index subtable, ok false when it has none.
func (ix *cbIndex) locate(g uint16) (off, n int, ok bool) {
	b := ix.sub
	i := int(g - ix.first)
	switch ix.indexFormat {
	case 1:
		if 8+4*i+8 > len(b) {
			return 0, 0, false
		}
		a, z := int(u32(b, 8+4*i)), int(u32(b, 8+4*i+4))
		return ix.dataOff + a, z - a, z > a
	case 2:
		if len(b) < 20 {
			return 0, 0, false
		}
		size := int(u32(b, 8))
		return ix.dataOff + size*i, size, size > 0
	case 3:
		if 8+2*i+4 > len(b) {
			return 0, 0, false
		}
		a, z := int(u16(b, 8+2*i)), int(u16(b, 8+2*i+2))
		return ix.dataOff + a, z - a, z > a
	case 4:
		if len(b) < 12 {
			return 0, 0, false
		}
		num := int(u32(b, 8))
		lo, hi := 0, num
		for lo < hi {
			m := (lo + hi) / 2
			if 12+4*m+4 > len(b) {
				return 0, 0, false
			}
			if gm := uint16(u16(b, 12+4*m)); gm < g {
				lo = m + 1
			} else {
				hi = m
			}
		}
		if lo >= num || 12+4*lo+8 > len(b) || uint16(u16(b, 12+4*lo)) != g {
			return 0, 0, false
		}
		a, z := int(u16(b, 12+4*lo+2)), int(u16(b, 12+4*lo+6))
		return ix.dataOff + a, z - a, z > a
	case 5:
		if len(b) < 24 {
			return 0, 0, false
		}
		size, num := int(u32(b, 8)), int(u32(b, 20))
		k := sort.Search(num, func(k int) bool { return 24+2*k+2 > len(b) || uint16(u16(b, 24+2*k)) >= g })
		if k >= num || 24+2*k+2 > len(b) || uint16(u16(b, 24+2*k)) != g {
			return 0, 0, false
		}
		return ix.dataOff + size*k, size, size > 0
	}
	return 0, 0, false
}

// bitmap returns glyph g's bitmap in strike s, ok false when it has none
// there.
func (c *colorFont) bitmap(s *cbStrike, g uint16) (bm cbGlyph, ok bool) {
	for i := range s.subs {
		ix := &s.subs[i]
		if g < ix.first || g > ix.last {
			continue
		}
		off, n, ok := ix.locate(g)
		if !ok || n > 1<<24 {
			return bm, false
		}
		d := c.cbdt.slice(off, n)
		if d == nil {
			return bm, false
		}
		bm.ppem = s.ppem
		switch ix.imageFormat {
		case 17: // small metrics, PNG
			if len(d) < 9 {
				return bm, false
			}
			bm.h, bm.w = int(d[0]), int(d[1])
			bm.bearingX, bm.bearY, bm.adv = int(int8(d[2])), int(int8(d[3])), int(d[4])
			l := int(u32(d, 5))
			if 9+l > len(d) {
				return bm, false
			}
			bm.png = d[9 : 9+l]
		case 18: // big metrics, PNG
			if len(d) < 12 {
				return bm, false
			}
			bm.h, bm.w = int(d[0]), int(d[1])
			bm.bearingX, bm.bearY, bm.adv = int(int8(d[2])), int(int8(d[3])), int(d[4])
			l := int(u32(d, 8))
			if 12+l > len(d) {
				return bm, false
			}
			bm.png = d[12 : 12+l]
		case 19: // metrics in the index subtable, PNG
			if len(d) < 4 || ix.indexFormat != 2 && ix.indexFormat != 5 {
				return bm, false
			}
			m := ix.big
			bm.h, bm.w = int(m[0]), int(m[1])
			bm.bearingX, bm.bearY, bm.adv = int(int8(m[2])), int(int8(m[3])), int(m[4])
			l := int(u32(d, 0))
			if 4+l > len(d) {
				return bm, false
			}
			bm.png = d[4 : 4+l]
		default:
			return bm, false
		}
		return bm, bm.w > 0 && bm.h > 0
	}
	return bm, false
}

// strikeFor returns the strike FreeType (Skia's chooseBitmapStrike)
// picks for size px: the smallest at least as large, else the largest.
func (c *colorFont) strikeFor(size float64) *cbStrike {
	for i := range c.strikes {
		if float64(c.strikes[i].ppem) >= size {
			return &c.strikes[i]
		}
	}
	return &c.strikes[len(c.strikes)-1]
}

// sbixGlyph returns glyph g's sbix bitmap in the strike for size px
// (as strikeFor picks), following 'dupe' references.
func (c *colorFont) sbixGlyph(g uint16, size float64, numGlyphs int) (bm cbGlyph, ok bool) {
	if len(c.sbixStrikes) == 0 || int(g) >= numGlyphs {
		return bm, false
	}
	k := len(c.sbixStrikes) - 1
	for i := range c.sbixStrikes {
		if float64(c.sbixStrikes[i].ppem) >= size {
			k = i
			break
		}
	}
	// a strike may lack the glyph: try the larger ones, then the smaller
	order := make([]int, 0, len(c.sbixStrikes))
	for i := k; i < len(c.sbixStrikes); i++ {
		order = append(order, i)
	}
	for i := k - 1; i >= 0; i-- {
		order = append(order, i)
	}
	for _, i := range order {
		s := &c.sbixStrikes[i]
		for hops := 0; hops < 4; hops++ {
			a := 4 * int(g)
			if a+8 > len(s.offsets) {
				break
			}
			from, to := int(u32(s.offsets, a)), int(u32(s.offsets, a+4))
			if to-from < 8 || to-from > 1<<24 {
				break
			}
			d := s.data.slice(s.at+from, to-from)
			if d == nil {
				break
			}
			switch string(d[4:8]) {
			case "dupe":
				if len(d) < 10 {
					break
				}
				g = uint16(u16(d, 8))
				continue
			case "png ", "jpg ":
				bm = cbGlyph{png: d[8:], ppem: s.ppem, sbix: true, jpeg: string(d[4:8]) == "jpg ",
					bearingX: int(i16(d, 0)), bearY: int(i16(d, 2))}
				return bm, true
			}
			break
		}
	}
	return bm, false
}

// bitmapAdvance returns glyph g's advance in the units of advUpem: its
// advance in the largest strike, for a font without outlines.
func (c *colorFont) bitmapAdvance(g uint16) (int, bool) {
	if !c.bitmapOnly {
		return 0, false
	}
	s := &c.strikes[len(c.strikes)-1]
	bm, ok := c.bitmap(s, g)
	if !ok {
		return 0, false
	}
	return bm.adv, true
}

// IsColor reports whether f is a color font: it has CBDT, sbix or COLR
// glyphs.
func (f *Font) IsColor() bool {
	if f.comp != nil {
		f = f.primary()
	}
	f.load()
	return f.color != nil
}

// HasColorGlyph reports whether glyph g of f draws in color.
func (f *Font) HasColorGlyph(g uint16) bool {
	f.load()
	c := f.color
	if c == nil || g == 0 {
		return false
	}
	if c.colr.ok() && c.colr.has(g) {
		return true
	}
	if len(c.strikes) > 0 {
		if _, ok := c.bitmap(&c.strikes[len(c.strikes)-1], g); ok {
			return true
		}
	}
	if len(c.sbixStrikes) > 0 {
		if _, ok := c.sbixGlyph(g, 1e9, f.sf.NumGlyphs()); ok {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// CPAL

// parseCPAL reads the first palette of a CPAL table.
func parseCPAL(b []byte) [][4]uint8 {
	if len(b) < 12 {
		return nil
	}
	nEntries, nPalettes := int(u16(b, 2)), int(u16(b, 4))
	recs := int(u32(b, 8))
	if nPalettes == 0 || 12+2 > len(b) {
		return nil
	}
	first := int(u16(b, 12))
	out := make([][4]uint8, 0, nEntries)
	for i := 0; i < nEntries; i++ {
		o := recs + 4*(first+i)
		if o+4 > len(b) || o < 0 {
			break
		}
		// BGRA
		out = append(out, [4]uint8{b[o+2], b[o+1], b[o], b[o+3]})
	}
	return out
}

// ---------------------------------------------------------------------------
// cmap format 14: Unicode variation sequences

// uvsTable is a font's variation sequences, by variation selector.
type uvsTable struct {
	sels []uvsSel
}

type uvsSel struct {
	vs     rune
	def    []Range         // default: the character's own glyph
	nondef map[rune]uint16 // non-default: another glyph
}

// parseUVS reads the format 14 subtable of a cmap table, nil for none.
func parseUVS(cmap []byte) *uvsTable {
	if len(cmap) < 4 {
		return nil
	}
	be := binary.BigEndian
	n := int(be.Uint16(cmap[2:]))
	for i := 0; i < n && 4+8*i+8 <= len(cmap); i++ {
		rec := cmap[4+8*i:]
		if be.Uint16(rec) != 0 || be.Uint16(rec[2:]) != 5 {
			continue
		}
		off := int(be.Uint32(rec[4:]))
		if off+10 > len(cmap) || be.Uint16(cmap[off:]) != 14 {
			continue
		}
		st := cmap[off:]
		t := &uvsTable{}
		num := int(be.Uint32(st[6:]))
		for j := 0; j < num && 10+11*j+11 <= len(st) && j < 256; j++ {
			r := st[10+11*j:]
			s := uvsSel{vs: rune(r[0])<<16 | rune(r[1])<<8 | rune(r[2])}
			if d := int(be.Uint32(r[3:])); d > 0 && d+4 <= len(st) {
				cnt := int(be.Uint32(st[d:]))
				for k := 0; k < cnt && d+4+4*k+4 <= len(st); k++ {
					e := st[d+4+4*k:]
					lo := rune(e[0])<<16 | rune(e[1])<<8 | rune(e[2])
					s.def = append(s.def, Range{lo, lo + rune(e[3])})
				}
			}
			if nd := int(be.Uint32(r[7:])); nd > 0 && nd+4 <= len(st) {
				cnt := int(be.Uint32(st[nd:]))
				s.nondef = map[rune]uint16{}
				for k := 0; k < cnt && nd+4+5*k+5 <= len(st); k++ {
					e := st[nd+4+5*k:]
					s.nondef[rune(e[0])<<16|rune(e[1])<<8|rune(e[2])] = be.Uint16(e[3:])
				}
			}
			t.sels = append(t.sels, s)
		}
		return t
	}
	return nil
}

// variant returns the glyph of the variation sequence c vs, ok false when
// the font does not map the sequence.
func (f *Font) variant(c, vs rune) (uint16, bool) {
	if f.uvs == nil {
		return 0, false
	}
	for i := range f.uvs.sels {
		s := &f.uvs.sels[i]
		if s.vs != vs {
			continue
		}
		if g, ok := s.nondef[c]; ok {
			return g, true
		}
		k := sort.Search(len(s.def), func(k int) bool { return s.def[k].Hi >= c })
		if k < len(s.def) && s.def[k].Lo <= c {
			if g := f.glyph(c).g; g != 0 {
				return g, true
			}
		}
		return 0, false
	}
	return 0, false
}
