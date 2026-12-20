package font

import (
	"math"
	"sort"
)

// The COLR table (OpenType 1.9 §COLR): version 0 lists a base glyph's
// layers, outline glyphs each filled with a CPAL color; version 1 gives a
// base glyph a graph of paints: fills (solid, linear, radial and sweep
// gradients), glyph clips, layer lists, affine transforms and Porter-Duff
// and blend compositing. A variable font's paints are read at their
// default instance (the deltas of Var* paints are not applied).

type colrTable struct {
	b []byte
	// version 0
	baseRecs  []byte // BaseGlyphRecords, sorted by glyph
	numBase   int
	layerRecs []byte
	numLayers int
	// version 1
	baseList    []byte // BaseGlyphList
	numV1       int
	layerList   []byte // LayerList
	numV1Layers int
	clipList    []byte
}

func parseCOLR(b []byte) colrTable {
	t := colrTable{}
	if len(b) < 14 {
		return t
	}
	t.b = b
	version := u16(b, 0)
	if n, off := int(u16(b, 2)), int(u32(b, 4)); n > 0 && off > 0 && off+6*n <= len(b) {
		t.baseRecs, t.numBase = b[off:off+6*n], n
	}
	if n, off := int(u16(b, 12)), int(u32(b, 8)); n > 0 && off > 0 && off+4*n <= len(b) {
		t.layerRecs, t.numLayers = b[off:off+4*n], n
	}
	if version >= 1 && len(b) >= 34 {
		if off := int(u32(b, 14)); off > 0 && off+4 <= len(b) {
			t.baseList = b[off:]
			t.numV1 = int(u32(t.baseList, 0))
			if 4+6*t.numV1 > len(t.baseList) {
				t.numV1 = (len(t.baseList) - 4) / 6
			}
		}
		if off := int(u32(b, 18)); off > 0 && off+4 <= len(b) {
			t.layerList = b[off:]
			t.numV1Layers = int(u32(t.layerList, 0))
			if 4+4*t.numV1Layers > len(t.layerList) {
				t.numV1Layers = (len(t.layerList) - 4) / 4
			}
		}
		if off := int(u32(b, 22)); off > 0 && off+5 <= len(b) {
			t.clipList = b[off:]
		}
	}
	return t
}

func (t *colrTable) ok() bool { return t.numBase > 0 || t.numV1 > 0 }

func (t *colrTable) has(g uint16) bool {
	if _, ok := t.paint(g); ok {
		return true
	}
	_, n := t.layers(g)
	return n > 0
}

// layers returns glyph g's COLR v0 layers: the index of the first layer
// record and their count.
func (t *colrTable) layers(g uint16) (first, n int) {
	k := sort.Search(t.numBase, func(i int) bool { return uint16(u16(t.baseRecs, 6*i)) >= g })
	if k >= t.numBase || uint16(u16(t.baseRecs, 6*k)) != g {
		return 0, 0
	}
	first, n = int(u16(t.baseRecs, 6*k+2)), int(u16(t.baseRecs, 6*k+4))
	if first+n > t.numLayers {
		return 0, 0
	}
	return first, n
}

// layer returns layer record i: its glyph and palette index.
func (t *colrTable) layer(i int) (g uint16, pal uint16) {
	return uint16(u16(t.layerRecs, 4*i)), uint16(u16(t.layerRecs, 4*i+2))
}

// paint returns the offset in the table of glyph g's root paint (COLR
// v1), ok false when it has none.
func (t *colrTable) paint(g uint16) (int, bool) {
	if t.numV1 == 0 {
		return 0, false
	}
	k := sort.Search(t.numV1, func(i int) bool { return uint16(u16(t.baseList, 4+6*i)) >= g })
	if k >= t.numV1 || uint16(u16(t.baseList, 4+6*k)) != g {
		return 0, false
	}
	off := int(u32(t.baseList, 4+6*k+2))
	abs := len(t.b) - len(t.baseList) + off
	if off <= 0 || abs >= len(t.b) {
		return 0, false
	}
	return abs, true
}

// layerPaint returns the offset of LayerList paint i.
func (t *colrTable) layerPaint(i int) (int, bool) {
	if i < 0 || i >= t.numV1Layers {
		return 0, false
	}
	off := int(u32(t.layerList, 4+4*i))
	abs := len(t.b) - len(t.layerList) + off
	if off <= 0 || abs >= len(t.b) {
		return 0, false
	}
	return abs, true
}

// clipBox returns glyph g's clip box (font units, y up), ok false for
// none.
func (t *colrTable) clipBox(g uint16) (x0, y0, x1, y1 float64, ok bool) {
	b := t.clipList
	if len(b) < 5 || b[0] != 1 {
		return 0, 0, 0, 0, false
	}
	n := int(u32(b, 1))
	for i := 0; i < n && 5+7*i+7 <= len(b); i++ {
		r := b[5+7*i:]
		start, end := uint16(u16(r, 0)), uint16(u16(r, 2))
		if g < start || g > end {
			continue
		}
		off := int(r[4])<<16 | int(r[5])<<8 | int(r[6])
		if off+9 > len(b) {
			return 0, 0, 0, 0, false
		}
		c := b[off:]
		return float64(i16(c, 1)), float64(i16(c, 3)), float64(i16(c, 5)), float64(i16(c, 7)), true
	}
	return 0, 0, 0, 0, false
}

// off24 reads an Offset24 at i of the paint at p, as an offset in the
// table; ok false for null or out of range.
func (t *colrTable) off24(p, i int) (int, bool) {
	if p+i+3 > len(t.b) {
		return 0, false
	}
	o := int(t.b[p+i])<<16 | int(t.b[p+i+1])<<8 | int(t.b[p+i+2])
	if o == 0 || p+o >= len(t.b) {
		return 0, false
	}
	return p + o, true
}

func (t *colrTable) fword(p, i int) float64 {
	if p+i+2 > len(t.b) {
		return 0
	}
	return float64(i16(t.b, p+i))
}

func (t *colrTable) ufword(p, i int) float64 {
	if p+i+2 > len(t.b) {
		return 0
	}
	return float64(u16(t.b, p+i))
}

func (t *colrTable) f2dot14(p, i int) float64 {
	if p+i+2 > len(t.b) {
		return 0
	}
	return float64(i16(t.b, p+i)) / 16384
}

func (t *colrTable) fixed(p, i int) float64 {
	if p+i+4 > len(t.b) {
		return 0
	}
	return float64(int32(u32(t.b, p+i))) / 65536
}

// colorStop is a stop of a color line.
type colorStop struct {
	t   float64
	pal uint16
	a   float64
}

// colorLine reads the (Var)ColorLine at p: its extend mode and stops,
// sorted.
func (t *colrTable) colorLine(p int, variable bool) (extend int, stops []colorStop) {
	if p+3 > len(t.b) {
		return 0, nil
	}
	extend = int(t.b[p])
	n := int(u16(t.b, p+1))
	size := 6
	if variable {
		size = 10
	}
	for i := 0; i < n && p+3+size*i+6 <= len(t.b) && i < 256; i++ {
		o := p + 3 + size*i
		stops = append(stops, colorStop{t: float64(i16(t.b, o)) / 16384, pal: uint16(u16(t.b, o+2)),
			a: float64(i16(t.b, o+4)) / 16384})
	}
	sort.SliceStable(stops, func(i, j int) bool { return stops[i].t < stops[j].t })
	return extend, stops
}

// affine is a 2D affine transform: x' = xx*x + xy*y + dx, y' = yx*x +
// yy*y + dy.
type affine struct{ xx, yx, xy, yy, dx, dy float64 }

var identity = affine{xx: 1, yy: 1}

// mul returns a·b: b applied first.
func (a affine) mul(b affine) affine {
	return affine{
		xx: a.xx*b.xx + a.xy*b.yx, yx: a.yx*b.xx + a.yy*b.yx,
		xy: a.xx*b.xy + a.xy*b.yy, yy: a.yx*b.xy + a.yy*b.yy,
		dx: a.xx*b.dx + a.xy*b.dy + a.dx, dy: a.yx*b.dx + a.yy*b.dy + a.dy,
	}
}

func (a affine) apply(x, y float64) (float64, float64) {
	return a.xx*x + a.xy*y + a.dx, a.yx*x + a.yy*y + a.dy
}

func (a affine) invert() (affine, bool) {
	det := a.xx*a.yy - a.xy*a.yx
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return affine{}, false
	}
	i := affine{xx: a.yy / det, yx: -a.yx / det, xy: -a.xy / det, yy: a.xx / det}
	i.dx = -(i.xx*a.dx + i.xy*a.dy)
	i.dy = -(i.yx*a.dx + i.yy*a.dy)
	return i, true
}

func translate(x, y float64) affine { return affine{xx: 1, yy: 1, dx: x, dy: y} }
func scaling(x, y float64) affine   { return affine{xx: x, yy: y} }
func rotation(deg float64) affine {
	s, c := math.Sincos(deg * math.Pi / 180)
	return affine{xx: c, yx: s, xy: -s, yy: c}
}
func skewing(xdeg, ydeg float64) affine {
	// PaintSkew: x' = x + tan(-xSkew)·y... per the spec, a positive x
	// skew angle skews clockwise, a positive y skew counter-clockwise
	return affine{xx: 1, yx: math.Tan(ydeg * math.Pi / 180), xy: -math.Tan(xdeg * math.Pi / 180), yy: 1}
}

// around returns m applied around the center (cx, cy).
func around(m affine, cx, cy float64) affine {
	return translate(cx, cy).mul(m).mul(translate(-cx, -cy))
}
