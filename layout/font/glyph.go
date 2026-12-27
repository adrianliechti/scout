package font

import (
	"math"
	"sync"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Glyph outlines and their bounds, for text drawn as shapes (the 2D
// canvas) and measured by its ink (TextMetrics).

// SegOp is the kind of an outline segment.
type SegOp uint8

const (
	MoveTo SegOp = iota
	LineTo
	QuadTo  // P[0] the control point, P[1] the end
	CubicTo // P[0], P[1] the control points, P[2] the end
)

// Segment is a piece of a glyph outline in font units, x to the right and
// y down from the pen on the baseline.
type Segment struct {
	Op SegOp
	P  [3][2]float32
}

type glyphCache struct {
	mu    sync.Mutex
	paths map[uint16][]Segment
	boxes map[uint16]glyphBox
}

// glyphBox is the control box of an outline in font units, y down.
type glyphBox struct {
	x0, y0, x1, y1 int32
	empty          bool
}

const maxCachedOutlines = 4096

// Outline returns the outline of glyph g (nil for an empty glyph, such as
// a space). The segments are shared: callers must not change them.
func (f *Font) Outline(g uint16) []Segment {
	if f.base != nil {
		f = f.base
	}
	f.load()
	c := &f.glyphs
	c.mu.Lock()
	p, ok := c.paths[g]
	c.mu.Unlock()
	if ok {
		return p
	}
	var buf sfnt.Buffer
	// at a ppem of the units per em, sfnt leaves coordinates in font units
	segs, err := f.sf.LoadGlyph(&buf, sfnt.GlyphIndex(g), fixed.Int26_6(f.sf.UnitsPerEm()), nil)
	if err == nil && len(segs) > 0 {
		p = make([]Segment, len(segs))
		for i, s := range segs {
			p[i].Op = SegOp(s.Op)
			for j := range s.Args {
				p[i].P[j] = [2]float32{float32(s.Args[j].X), float32(s.Args[j].Y)}
			}
		}
	}
	c.mu.Lock()
	if c.paths == nil || len(c.paths) >= maxCachedOutlines {
		c.paths = map[uint16][]Segment{}
	}
	c.paths[g] = p
	c.mu.Unlock()
	return p
}

func segPoints(s *Segment) int {
	switch s.Op {
	case QuadTo:
		return 2
	case CubicTo:
		return 3
	}
	return 1
}

// box returns the control box of glyph g in font units: the extent of its
// outline's points, off-curve ones included, as FreeType's
// FT_Outline_Get_CBox has it.
func (f *Font) box(g uint16) glyphBox {
	c := &f.glyphs
	c.mu.Lock()
	b, ok := c.boxes[g]
	c.mu.Unlock()
	if ok {
		return b
	}
	b = glyphBox{x0: math.MaxInt32, y0: math.MaxInt32, x1: math.MinInt32, y1: math.MinInt32}
	segs := f.Outline(g)
	for i := range segs {
		for j := 0; j < segPoints(&segs[i]); j++ {
			x, y := int32(segs[i].P[j][0]), int32(segs[i].P[j][1])
			b.x0, b.y0, b.x1, b.y1 = min(b.x0, x), min(b.y0, y), max(b.x1, x), max(b.y1, y)
		}
	}
	b.empty = len(segs) == 0 || b.x0 > b.x1
	c.mu.Lock()
	if c.boxes == nil {
		c.boxes = map[uint16]glyphBox{}
	}
	c.boxes[g] = b
	c.mu.Unlock()
	return b
}

// GlyphBounds returns the ink bounds of glyph g at size px relative to the
// pen (x right, y down): the control box of its outline scaled to 1/64 px
// and rounded out to whole pixels, the bounds Skia gives glyphs FreeType
// loads, which Chrome's TextMetrics reports. ok is false for a glyph that
// draws nothing.
func (f *Font) GlyphBounds(g uint16, size float64) (x0, y0, x1, y1 float64, ok bool) {
	f.load()
	b := f.box(g)
	if b.empty || !(size > 0) {
		return 0, 0, 0, 0, false
	}
	ppem := int64(math.Round(size * 64))
	upem := int64(f.sf.UnitsPerEm())
	px := func(u int32) float64 { return float64(scale26(int64(u)*ppem, upem)) / 64 }
	return math.Floor(px(b.x0)), math.Floor(px(b.y0)), math.Ceil(px(b.x1)), math.Ceil(px(b.y1)), true
}

// scale26 divides x by upem, rounding half away from zero, as sfnt scales
// outline points to 26.6 fixed point.
func scale26(x, upem int64) int64 {
	if x >= 0 {
		x += upem / 2
	} else {
		x -= upem / 2
	}
	return x / upem
}

// EmBox returns the ascent and descent of the em box at size px: the em
// split in the ratio of the OS/2 typographic ascender and descender (else
// of the line ascent and descent), in 1/64 px as Chrome keeps them. Canvas
// text sits on its top, middle or bottom for those text baselines. A
// composite's is its primary face's.
func (f *Font) EmBox(size float64) (ascent, descent float64) {
	if f.comp != nil {
		f = f.comp.primaryFace()
	}
	f.load()
	a, d := f.typoAscent, f.typoDescent
	if !(a > 0 && a+d > 0 && d >= 0) {
		m := f.Metrics(size)
		a, d = m.Ascent, m.Descent
	}
	h := a + d
	if !(h > 0) || a < 0 || a > h {
		return 0, 0
	}
	size = f.adjustedSize(size)
	ascent = layoutUnit(a * size / h)
	return ascent, layoutUnit(size) - ascent
}

// layoutUnit rounds to Chrome's layout precision, 1/64 px.
func layoutUnit(x float64) float64 { return math.Round(x*64) / 64 }
