package font

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"sync"

	"golang.org/x/image/vector"
)

// Drawing color glyphs (color.go, colr.go) as images, as Chrome's Skia
// does:
//
//   - a bitmap glyph (CBDT, sbix) is its strike's PNG scaled to the font
//     size: Skia draws it with bilinear filtering from the nearest
//     mipmap level (SkSamplingOptions(kLinear, kNearest); a level is
//     picked from the scale with a -0.5 bias, levels are 2×2 box
//     filtered), at a quarter pixel's horizontal offset;
//   - a COLR glyph is painted from its layers or paint graph, outlines
//     rasterized with nonzero winding, colors interpolated unpremultiplied.
//
// Images are premultiplied RGBA. A color glyph ignores the text color,
// except for the COLR palette entry 0xFFFF that stands for it; painting
// modulates it by the color's alpha (transparent text hides it).

// ColorGlyph is a color glyph drawn at a size.
type ColorGlyph struct {
	Img *image.RGBA // premultiplied
	// Off is the image's top left corner relative to the pen on the
	// baseline (device pixels, y down).
	Off image.Point
}

type colorKey struct {
	f    *Font
	g    uint16
	size int32 // 26.6
	sub  uint8 // quarter pixel
	obl  bool
	fg   color.NRGBA
}

var colorCache struct {
	sync.Mutex
	m     map[colorKey]ColorGlyph
	bytes int
}

// maxColorCache bounds the memory of the color glyphs kept.
const maxColorCache = 48 << 20

// obliqueSkew is the slant of a synthesized italic color glyph: Chrome's
// (SkFont's skew x -1/4).
const obliqueSkew = 0.25

// ColorGlyph draws glyph g of f in color at size px (device), its pen
// sub/4 px right of a whole pixel, slanted for a synthesized italic
// (oblique); fg is the text color, for COLR's foreground palette entry.
// ok is false when g has no color glyph.
func (f *Font) ColorGlyph(g uint16, size float64, sub uint8, fg color.NRGBA, oblique bool) (cg ColorGlyph, ok bool) {
	f.load()
	c := f.color
	if c == nil || g == 0 || !(size > 0) || size > 4000 {
		return cg, false
	}
	fg.A = 255
	k := colorKey{f, g, int32(math.Round(size * 64)), sub & 3, oblique, color.NRGBA{}}
	isColr := c.colr.ok() && c.colr.has(g)
	if isColr {
		k.fg = fg
	}
	colorCache.Lock()
	cg, ok = colorCache.m[k]
	colorCache.Unlock()
	if ok {
		return cg, cg.Img != nil
	}
	func() {
		// (fonts are untrusted: a malformed glyph draws nothing)
		defer func() {
			if recover() != nil {
				cg = ColorGlyph{}
			}
		}()
		dx := float64(sub&3) / 4
		skew := 0.0
		if oblique {
			skew = obliqueSkew
		}
		if isColr {
			cg = f.drawCOLR(g, size, dx, skew, fg)
		} else if bm, ok := f.colorBitmap(g, size); ok {
			cg = drawBitmap(f, g, bm, size, dx, skew)
		}
	}()
	colorCache.Lock()
	if colorCache.m == nil || colorCache.bytes > maxColorCache {
		colorCache.m, colorCache.bytes = map[colorKey]ColorGlyph{}, 0
	}
	colorCache.m[k] = cg
	if cg.Img != nil {
		colorCache.bytes += len(cg.Img.Pix)
	}
	colorCache.Unlock()
	return cg, cg.Img != nil
}

// ColorBounds returns the ink bounds of color glyph g at size px relative
// to the pen (whole pixels, y down), as TextMetrics reports them; ok is
// false when g has no color glyph.
func (f *Font) ColorBounds(g uint16, size float64) (x0, y0, x1, y1 float64, ok bool) {
	f.load()
	c := f.color
	if c == nil || g == 0 || !(size > 0) {
		return 0, 0, 0, 0, false
	}
	if c.colr.ok() && c.colr.has(g) {
		cg, ok := f.ColorGlyph(g, size, 0, color.NRGBA{A: 255}, false)
		if !ok {
			return 0, 0, 0, 0, false
		}
		r := cg.Img.Bounds().Add(cg.Off)
		return float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y), true
	}
	bm, ok := f.colorBitmap(g, size)
	if !ok {
		return 0, 0, 0, 0, false
	}
	if bm.sbix {
		img := decodedBitmap(f, g, bm)
		if img == nil {
			return 0, 0, 0, 0, false
		}
		bm.w, bm.h = img.base.Rect.Dx(), img.base.Rect.Dy()
	}
	left, top, right, bottom := bitmapRect(bm, size, 0)
	return math.Floor(left), math.Floor(top), math.Ceil(right), math.Ceil(bottom), true
}

// colorBitmap returns glyph g's bitmap for size px: CBDT's, else sbix's.
func (f *Font) colorBitmap(g uint16, size float64) (cbGlyph, bool) {
	c := f.color
	if len(c.strikes) > 0 {
		if bm, ok := c.bitmap(c.strikeFor(size), g); ok {
			return bm, true
		}
	}
	if len(c.sbixStrikes) > 0 {
		return c.sbixGlyph(g, size, f.sf.NumGlyphs())
	}
	return cbGlyph{}, false
}

// bitmapRect returns where a bitmap glyph lies at size px, relative to the
// pen (y down), dx px right of it.
func bitmapRect(bm cbGlyph, size, dx float64) (left, top, right, bottom float64) {
	k := size / float64(bm.ppem)
	left = float64(bm.bearingX)*k + dx
	if bm.sbix {
		// sbix: the origin offset places the bitmap's bottom left corner
		bottom = -float64(bm.bearY) * k
		top = bottom - float64(bm.h)*k
	} else {
		top = -float64(bm.bearY) * k
		bottom = top + float64(bm.h)*k
	}
	return left, top, left + float64(bm.w)*k, bottom
}

// ---------------------------------------------------------------------------
// Bitmaps

// mipImage is a decoded bitmap with its mipmap levels.
type mipImage struct {
	base   *image.RGBA // premultiplied
	once   sync.Once
	levels []*image.RGBA
}

type bitmapKey struct {
	f    *Font
	g    uint16
	ppem int
}

var bitmapCache struct {
	sync.Mutex
	m     map[bitmapKey]*mipImage
	bytes int
}

const maxBitmapCache = 64 << 20

// decodedBitmap returns a bitmap glyph's image, decoded once.
func decodedBitmap(f *Font, g uint16, bm cbGlyph) *mipImage {
	k := bitmapKey{f, g, bm.ppem}
	bitmapCache.Lock()
	mi, ok := bitmapCache.m[k]
	bitmapCache.Unlock()
	if ok {
		return mi
	}
	var src image.Image
	var err error
	if bm.jpeg {
		src, err = jpeg.Decode(bytes.NewReader(bm.png))
	} else {
		src, err = png.Decode(bytes.NewReader(bm.png))
	}
	if err == nil && src.Bounds().Dx()*src.Bounds().Dy() <= 2048*2048 {
		r := src.Bounds()
		img := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		draw.Draw(img, img.Rect, src, r.Min, draw.Src) // (premultiplies)
		mi = &mipImage{base: img}
	}
	bitmapCache.Lock()
	if bitmapCache.m == nil || bitmapCache.bytes > maxBitmapCache {
		bitmapCache.m, bitmapCache.bytes = map[bitmapKey]*mipImage{}, 0
	}
	bitmapCache.m[k] = mi
	if mi != nil {
		bitmapCache.bytes += 2 * len(mi.base.Pix)
	}
	bitmapCache.Unlock()
	return mi
}

// level returns mipmap level l (0: the base image), as Skia's SkMipmap
// builds them: each half the size of the one before (rounded down, at
// least a pixel), its pixels the average of 2 or 3 (weighted 1-2-1) of
// the larger's in each direction, truncated.
func (mi *mipImage) level(l int) *image.RGBA {
	if l <= 0 {
		return mi.base
	}
	mi.once.Do(func() {
		cur := mi.base
		for cur.Rect.Dx() > 1 || cur.Rect.Dy() > 1 {
			cur = downsample(cur)
			mi.levels = append(mi.levels, cur)
		}
	})
	if l > len(mi.levels) {
		l = len(mi.levels)
	}
	if l == 0 {
		return mi.base
	}
	return mi.levels[l-1]
}

func downsample(src *image.RGBA) *image.RGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := max(1, sw/2), max(1, sh/2)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// taps: 2 (1, 1) for an even size, 3 (1, 2, 1) for an odd one, 1
	// for a single pixel
	taps := func(n int) []int {
		switch {
		case n == 1:
			return []int{1}
		case n%2 == 1:
			return []int{1, 2, 1}
		}
		return []int{1, 1}
	}
	tx, ty := taps(sw), taps(sh)
	shift := 0 // log2 of the weights' sum: 1, 2, 4, 8 or 16
	wsum := 0
	for _, a := range tx {
		for _, b := range ty {
			wsum += a * b
		}
	}
	for 1<<shift < wsum {
		shift++
	}
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var s [4]int
			for j, wy := range ty {
				sy := min(2*y+j, sh-1)
				row := src.Pix[sy*src.Stride:]
				for i, wx := range tx {
					sx := min(2*x+i, sw-1)
					p := row[4*sx : 4*sx+4]
					w := wx * wy
					s[0] += int(p[0]) * w
					s[1] += int(p[1]) * w
					s[2] += int(p[2]) * w
					s[3] += int(p[3]) * w
				}
			}
			o := dst.Pix[y*dst.Stride+4*x:]
			o[0], o[1], o[2], o[3] = uint8(s[0]>>shift), uint8(s[1]>>shift), uint8(s[2]>>shift), uint8(s[3]>>shift)
		}
	}
	return dst
}

// drawBitmap scales a bitmap glyph to size px, dx px right of the pen,
// slanted by skew (x moves right by skew per pixel above the baseline).
func drawBitmap(f *Font, g uint16, bm cbGlyph, size, dx, skew float64) ColorGlyph {
	mi := decodedBitmap(f, g, bm)
	if mi == nil {
		return ColorGlyph{}
	}
	bw, bh := mi.base.Rect.Dx(), mi.base.Rect.Dy()
	if bm.sbix || bm.w == 0 {
		bm.w, bm.h = bw, bh
	}
	left, top, right, bottom := bitmapRect(bm, size, dx)
	x0, y0 := int(math.Floor(left-skew*bottom)), int(math.Floor(top))
	x1, y1 := int(math.Ceil(right-skew*top)), int(math.Ceil(bottom))
	if x1 <= x0 || y1 <= y0 {
		return ColorGlyph{}
	}
	kx := (right - left) / float64(bw) // device px per bitmap px
	ky := (bottom - top) / float64(bh)
	// the mipmap level: Skia's SkMipmap::ComputeLevel, rounded for
	// kNearest
	lvl := 0
	if k := math.Min(kx, ky); k < 1 {
		if l := -math.Log2(k) - 0.5; l > 0 {
			lvl = int(math.Floor(l + 0.5))
		}
	}
	src := mi.level(lvl)
	lw, lh := src.Rect.Dx(), src.Rect.Dy()
	sx, sy := float64(lw)/float64(bw), float64(lh)/float64(bh)
	out := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	at := func(x, y int) []uint8 {
		x = min(max(x, 0), lw-1)
		y = min(max(y, 0), lh-1)
		return src.Pix[y*src.Stride+4*x : y*src.Stride+4*x+4]
	}
	for y := y0; y < y1; y++ {
		cy := float64(y) + 0.5
		if cy < top || cy >= bottom {
			continue
		}
		v := (cy-top)/ky*sy - 0.5
		fy := math.Floor(v)
		ty := v - fy
		iy := int(fy)
		for x := x0; x < x1; x++ {
			cx := float64(x) + 0.5 + skew*cy
			if cx < left || cx >= right {
				continue
			}
			u := (cx-left)/kx*sx - 0.5
			fx := math.Floor(u)
			tx := u - fx
			ix := int(fx)
			p00, p10, p01, p11 := at(ix, iy), at(ix+1, iy), at(ix, iy+1), at(ix+1, iy+1)
			o := out.Pix[(y-y0)*out.Stride+4*(x-x0):]
			for c := 0; c < 4; c++ {
				top := float64(p00[c])*(1-tx) + float64(p10[c])*tx
				bot := float64(p01[c])*(1-tx) + float64(p11[c])*tx
				o[c] = uint8(math.Min(255, math.Max(0, math.Round(top*(1-ty)+bot*ty))))
			}
		}
	}
	return ColorGlyph{Img: out, Off: image.Pt(x0, y0)}
}

// ---------------------------------------------------------------------------
// COLR

// colrPainter paints a COLR glyph into a premultiplied float layer.
type colrPainter struct {
	f      *Font
	t      *colrTable
	fg     [4]float64 // the foreground color, unpremultiplied
	w, h   int
	dev    affine // font units (y up) to the layer's pixels
	budget int
	depth  int
	stack  []uint16 // the PaintColrGlyph glyphs being painted
}

// maxColrPaints bounds the paints a glyph's graph runs.
const maxColrPaints = 1 << 14

// drawCOLR paints COLR glyph g at size px, dx px right of the pen,
// slanted by skew.
func (f *Font) drawCOLR(g uint16, size, dx, skew float64, fg color.NRGBA) ColorGlyph {
	t := &f.color.colr
	s := size / f.upem
	p := &colrPainter{f: f, t: t, budget: maxColrPaints,
		fg: [4]float64{float64(fg.R) / 255, float64(fg.G) / 255, float64(fg.B) / 255, 1}}
	// the glyph's bounds: its clip box, else its outlines'
	var x0, y0, x1, y1 float64
	root, v1 := t.paint(g)
	if bx0, by0, bx1, by1, ok := t.clipBox(g); v1 && ok {
		x0, y0, x1, y1 = bx0*s+dx+math.Min(0, skew*by0*s), -by1*s, bx1*s+dx+math.Max(0, skew*by1*s), -by0*s
	} else {
		pen := affine{xx: s, xy: skew * s, yy: -s, dx: dx}
		bb := bounds{x0: math.Inf(1), y0: math.Inf(1), x1: math.Inf(-1), y1: math.Inf(-1)}
		if v1 {
			p.measure(root, pen, &bb)
		} else {
			first, n := t.layers(g)
			for i := first; i < first+n; i++ {
				lg, _ := t.layer(i)
				p.glyphBounds(lg, pen, &bb)
			}
		}
		if bb.x0 > bb.x1 {
			return ColorGlyph{}
		}
		x0, y0, x1, y1 = bb.x0, bb.y0, bb.x1, bb.y1
	}
	ix0, iy0 := int(math.Floor(x0)), int(math.Floor(y0))
	ix1, iy1 := int(math.Ceil(x1)), int(math.Ceil(y1))
	if ix1 <= ix0 || iy1 <= iy0 || (ix1-ix0)*(iy1-iy0) > 4096*4096 {
		return ColorGlyph{}
	}
	p.w, p.h = ix1-ix0, iy1-iy0
	p.dev = affine{xx: s, xy: skew * s, yy: -s, dx: dx - float64(ix0), dy: -float64(iy0)}
	p.budget = maxColrPaints
	dst := make([]float32, 4*p.w*p.h)
	if v1 {
		p.stack = append(p.stack, g)
		p.paint(root, identity, dst)
	} else {
		first, n := t.layers(g)
		for i := first; i < first+n; i++ {
			lg, pal := t.layer(i)
			c := p.color(pal, 1)
			p.fillGlyph(lg, identity, dst, c)
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, p.w, p.h))
	for i := 0; i < p.w*p.h; i++ {
		for c := 0; c < 4; c++ {
			img.Pix[4*i+c] = uint8(math.Min(255, math.Max(0, math.Round(float64(dst[4*i+c])*255))))
		}
	}
	return ColorGlyph{Img: img, Off: image.Pt(ix0, iy0)}
}

type bounds struct{ x0, y0, x1, y1 float64 }

func (b *bounds) add(x, y float64) {
	b.x0, b.y0, b.x1, b.y1 = math.Min(b.x0, x), math.Min(b.y0, y), math.Max(b.x1, x), math.Max(b.y1, y)
}

// glyphBounds adds outline glyph g's control box, transformed by m (font
// units, y up, to device), to bb.
func (p *colrPainter) glyphBounds(g uint16, m affine, bb *bounds) {
	segs := p.f.Outline(g)
	for i := range segs {
		for j := 0; j < segPoints(&segs[i]); j++ {
			bb.add(m.apply(float64(segs[i].P[j][0]), -float64(segs[i].P[j][1])))
		}
	}
}

// measure adds the device bounds of the glyphs paint pt draws under m.
func (p *colrPainter) measure(pt int, m affine, bb *bounds) {
	if p.budget--; p.budget < 0 || p.depth > 64 {
		return
	}
	p.depth++
	defer func() { p.depth-- }()
	t := p.t
	b := t.b
	switch b[pt] {
	case 1: // PaintColrLayers
		if pt+6 > len(b) {
			return
		}
		n, first := int(b[pt+1]), int(u32(b, pt+2))
		for i := first; i < first+n; i++ {
			if lp, ok := t.layerPaint(i); ok {
				p.measure(lp, m, bb)
			}
		}
	case 10: // PaintGlyph
		if pt+6 > len(b) {
			return
		}
		p.glyphBounds(uint16(u16(b, pt+4)), m, bb)
	case 11: // PaintColrGlyph
		if pt+3 > len(b) {
			return
		}
		g := uint16(u16(b, pt+1))
		if x0, y0, x1, y1, ok := t.clipBox(g); ok {
			bb.add(m.apply(x0, y0))
			bb.add(m.apply(x1, y0))
			bb.add(m.apply(x0, y1))
			bb.add(m.apply(x1, y1))
			return
		}
		for _, s := range p.stack {
			if s == g {
				return
			}
		}
		if root, ok := t.paint(g); ok {
			p.stack = append(p.stack, g)
			p.measure(root, m, bb)
			p.stack = p.stack[:len(p.stack)-1]
		}
	case 32: // PaintComposite
		if src, ok := t.off24(pt, 1); ok {
			p.measure(src, m, bb)
		}
		if bd, ok := t.off24(pt, 5); ok {
			p.measure(bd, m, bb)
		}
	default:
		if child, cm, ok := p.transform(pt); ok {
			p.measure(child, m.mul(cm), bb)
		}
	}
}

// transform returns the child and the transform of a transform paint
// (formats 12-31), ok false for another paint.
func (p *colrPainter) transform(pt int) (child int, m affine, ok bool) {
	t := p.t
	f := t.b[pt]
	if f < 12 || f > 31 {
		return 0, m, false
	}
	child, ok = t.off24(pt, 1)
	if !ok {
		return 0, m, false
	}
	switch f {
	case 12, 13: // PaintTransform: an Affine2x3
		a, ok := t.off24(pt, 4)
		if !ok {
			return 0, m, false
		}
		m = affine{xx: t.fixed(a, 0), yx: t.fixed(a, 4), xy: t.fixed(a, 8), yy: t.fixed(a, 12),
			dx: t.fixed(a, 16), dy: t.fixed(a, 20)}
	case 14, 15:
		m = translate(t.fword(pt, 4), t.fword(pt, 6))
	case 16, 17:
		m = scaling(t.f2dot14(pt, 4), t.f2dot14(pt, 6))
	case 18, 19:
		m = around(scaling(t.f2dot14(pt, 4), t.f2dot14(pt, 6)), t.fword(pt, 8), t.fword(pt, 10))
	case 20, 21:
		s := t.f2dot14(pt, 4)
		m = scaling(s, s)
	case 22, 23:
		s := t.f2dot14(pt, 4)
		m = around(scaling(s, s), t.fword(pt, 6), t.fword(pt, 8))
	case 24, 25:
		m = rotation(t.f2dot14(pt, 4) * 180)
	case 26, 27:
		m = around(rotation(t.f2dot14(pt, 4)*180), t.fword(pt, 6), t.fword(pt, 8))
	case 28, 29:
		m = skewing(t.f2dot14(pt, 4)*180, t.f2dot14(pt, 6)*180)
	case 30, 31:
		m = around(skewing(t.f2dot14(pt, 4)*180, t.f2dot14(pt, 6)*180), t.fword(pt, 8), t.fword(pt, 10))
	}
	return child, m, true
}

// color returns palette entry pal (0xFFFF: the foreground) with alpha a,
// unpremultiplied.
func (p *colrPainter) color(pal uint16, a float64) [4]float64 {
	if pal == 0xffff {
		c := p.fg
		c[3] *= a
		return c
	}
	if int(pal) >= len(p.f.color.cpal) {
		return [4]float64{0, 0, 0, 0}
	}
	e := p.f.color.cpal[pal]
	return [4]float64{float64(e[0]) / 255, float64(e[1]) / 255, float64(e[2]) / 255, float64(e[3]) / 255 * a}
}

// coverage rasterizes outline glyph g under m (font units, y up) into a
// mask of the layer, nil when it covers nothing.
func (p *colrPainter) coverage(g uint16, m affine) []float32 {
	segs := p.f.Outline(g)
	if len(segs) == 0 {
		return nil
	}
	dm := p.dev.mul(m)
	var z vector.Rasterizer
	z.Reset(p.w, p.h)
	pt := func(q [2]float32) (float32, float32) {
		x, y := dm.apply(float64(q[0]), -float64(q[1]))
		return float32(x), float32(y)
	}
	for i := range segs {
		s := &segs[i]
		switch s.Op {
		case MoveTo:
			z.MoveTo(pt(s.P[0]))
		case LineTo:
			z.LineTo(pt(s.P[0]))
		case QuadTo:
			bx, by := pt(s.P[0])
			cx, cy := pt(s.P[1])
			z.QuadTo(bx, by, cx, cy)
		case CubicTo:
			bx, by := pt(s.P[0])
			cx, cy := pt(s.P[1])
			dx, dy := pt(s.P[2])
			z.CubeTo(bx, by, cx, cy, dx, dy)
		}
	}
	z.ClosePath()
	mask := image.NewAlpha(image.Rect(0, 0, p.w, p.h))
	z.DrawOp = draw.Src
	z.Draw(mask, mask.Rect, image.Opaque, image.Point{})
	cov := make([]float32, p.w*p.h)
	any := false
	for i, a := range mask.Pix {
		if a != 0 {
			cov[i] = float32(a) / 255
			any = true
		}
	}
	if !any {
		return nil
	}
	return cov
}

// fillGlyph composites over dst glyph g's outline under m filled with the
// solid color c (COLR v0's layers).
func (p *colrPainter) fillGlyph(g uint16, m affine, dst []float32, c [4]float64) {
	cov := p.coverage(g, m)
	if cov == nil {
		return
	}
	a := float32(c[3])
	r, gg, b := float32(c[0])*a, float32(c[1])*a, float32(c[2])*a
	for i, cv := range cov {
		if cv == 0 {
			continue
		}
		over(dst[4*i:4*i+4], r*cv, gg*cv, b*cv, a*cv)
	}
}

func over(d []float32, r, g, b, a float32) {
	k := 1 - a
	d[0] = r + d[0]*k
	d[1] = g + d[1]*k
	d[2] = b + d[2]*k
	d[3] = a + d[3]*k
}

// paint composites paint pt, under m (paint space to font space), over
// dst.
func (p *colrPainter) paint(pt int, m affine, dst []float32) {
	if p.budget--; p.budget < 0 || p.depth > 64 {
		return
	}
	p.depth++
	defer func() { p.depth-- }()
	t := p.t
	b := t.b
	switch f := b[pt]; f {
	case 1: // PaintColrLayers
		if pt+6 > len(b) {
			return
		}
		n, first := int(b[pt+1]), int(u32(b, pt+2))
		for i := first; i < first+n; i++ {
			if lp, ok := t.layerPaint(i); ok {
				p.paint(lp, m, dst)
			}
		}
	case 10: // PaintGlyph: the child paint clipped to the glyph's outline
		child, ok := t.off24(pt, 1)
		if !ok || pt+6 > len(b) {
			return
		}
		cov := p.coverage(uint16(u16(b, pt+4)), m)
		if cov == nil {
			return
		}
		// a solid child fills directly
		if cf := b[child]; cf == 2 || cf == 3 {
			c := p.color(uint16(u16(b, child+1)), t.f2dot14(child, 3))
			a := float32(c[3])
			r, g, bl := float32(c[0])*a, float32(c[1])*a, float32(c[2])*a
			for i, cv := range cov {
				if cv != 0 {
					over(dst[4*i:4*i+4], r*cv, g*cv, bl*cv, a*cv)
				}
			}
			return
		}
		layer := make([]float32, len(dst))
		p.paint(child, m, layer)
		for i, cv := range cov {
			if cv == 0 {
				continue
			}
			l := layer[4*i : 4*i+4]
			over(dst[4*i:4*i+4], l[0]*cv, l[1]*cv, l[2]*cv, l[3]*cv)
		}
	case 11: // PaintColrGlyph
		if pt+3 > len(b) {
			return
		}
		g := uint16(u16(b, pt+1))
		for _, s := range p.stack {
			if s == g {
				return // a cycle
			}
		}
		root, ok := t.paint(g)
		if !ok {
			return
		}
		p.stack = append(p.stack, g)
		if x0, y0, x1, y1, ok := t.clipBox(g); ok {
			layer := make([]float32, len(dst))
			p.paint(root, m, layer)
			p.clipRect(layer, m, x0, y0, x1, y1)
			for i := 0; i < len(dst); i += 4 {
				over(dst[i:i+4], layer[i], layer[i+1], layer[i+2], layer[i+3])
			}
		} else {
			p.paint(root, m, dst)
		}
		p.stack = p.stack[:len(p.stack)-1]
	case 2, 3: // PaintSolid: fills the layer
		c := p.color(uint16(u16(b, pt+1)), t.f2dot14(pt, 3))
		a := float32(c[3])
		r, g, bl := float32(c[0])*a, float32(c[1])*a, float32(c[2])*a
		for i := 0; i < len(dst); i += 4 {
			over(dst[i:i+4], r, g, bl, a)
		}
	case 4, 5, 6, 7, 8, 9: // gradients
		p.gradient(pt, m, dst)
	case 32: // PaintComposite
		src, ok1 := t.off24(pt, 1)
		bd, ok2 := t.off24(pt, 5)
		if pt+8 > len(b) {
			return
		}
		mode := int(b[pt+4])
		sl, bl := make([]float32, len(dst)), make([]float32, len(dst))
		if ok1 {
			p.paint(src, m, sl)
		}
		if ok2 {
			p.paint(bd, m, bl)
		}
		for i := 0; i < len(dst); i += 4 {
			r := compositeColr(mode, sl[i:i+4], bl[i:i+4])
			over(dst[i:i+4], r[0], r[1], r[2], r[3])
		}
	default:
		if child, cm, ok := p.transform(pt); ok {
			p.paint(child, m.mul(cm), dst)
		}
	}
}

// clipRect clears the pixels of layer outside the rectangle (font units
// under m).
func (p *colrPainter) clipRect(layer []float32, m affine, x0, y0, x1, y1 float64) {
	dm := p.dev.mul(m)
	inv, ok := dm.invert()
	if !ok {
		return
	}
	for y := 0; y < p.h; y++ {
		for x := 0; x < p.w; x++ {
			u, v := inv.apply(float64(x)+0.5, float64(y)+0.5)
			if u < x0 || u > x1 || v < y0 || v > y1 {
				i := 4 * (y*p.w + x)
				layer[i], layer[i+1], layer[i+2], layer[i+3] = 0, 0, 0, 0
			}
		}
	}
}

// gradient fills the layer with gradient paint pt (formats 4-9) under m.
func (p *colrPainter) gradient(pt int, m affine, dst []float32) {
	t := p.t
	f := t.b[pt]
	variable := f%2 == 1
	cl, ok := t.off24(pt, 1)
	if !ok {
		return
	}
	extend, stops := t.colorLine(cl, variable)
	if len(stops) == 0 {
		return
	}
	cols := make([][4]float64, len(stops))
	for i, s := range stops {
		cols[i] = p.color(s.pal, s.a)
	}
	inv, ok := p.dev.mul(m).invert()
	if !ok {
		return
	}
	var tAt func(x, y float64) (float64, bool)
	switch f {
	case 4, 5: // linear: p0, p1, and p2 fixing the isolines' angle
		x0, y0 := t.fword(pt, 4), t.fword(pt, 6)
		x1, y1 := t.fword(pt, 8), t.fword(pt, 10)
		x2, y2 := t.fword(pt, 12), t.fword(pt, 14)
		// p3: p1 projected onto the perpendicular to p0p2 through p0
		px, py := y2-y0, -(x2 - x0)
		l2 := px*px + py*py
		if l2 == 0 {
			return
		}
		k := ((x1-x0)*px + (y1-y0)*py) / l2
		dx, dy := px*k, py*k
		d2 := dx*dx + dy*dy
		if d2 == 0 {
			return
		}
		tAt = func(x, y float64) (float64, bool) { return ((x-x0)*dx + (y-y0)*dy) / d2, true }
	case 6, 7: // radial: two circles
		cx0, cy0, r0 := t.fword(pt, 4), t.fword(pt, 6), t.ufword(pt, 8)
		cx1, cy1, r1 := t.fword(pt, 10), t.fword(pt, 12), t.ufword(pt, 14)
		cdx, cdy, dr := cx1-cx0, cy1-cy0, r1-r0
		a := cdx*cdx + cdy*cdy - dr*dr
		tAt = func(x, y float64) (float64, bool) {
			pdx, pdy := x-cx0, y-cy0
			b := pdx*cdx + pdy*cdy + r0*dr
			c := pdx*pdx + pdy*pdy - r0*r0
			if math.Abs(a) < 1e-9 {
				if b == 0 {
					return 0, false
				}
				tt := c / (2 * b)
				return tt, r0+tt*dr >= 0
			}
			disc := b*b - a*c
			if disc < 0 {
				return 0, false
			}
			sq := math.Sqrt(disc)
			t1, t2 := (b+sq)/a, (b-sq)/a
			if t1 < t2 {
				t1, t2 = t2, t1
			}
			if r0+t1*dr >= 0 {
				return t1, true
			}
			if r0+t2*dr >= 0 {
				return t2, true
			}
			return 0, false
		}
	case 8, 9: // sweep: angles counter-clockwise from the x axis
		cx, cy := t.fword(pt, 4), t.fword(pt, 6)
		start, end := t.f2dot14(pt, 8)*180+180, t.f2dot14(pt, 10)*180+180
		if start == end {
			return
		}
		tAt = func(x, y float64) (float64, bool) {
			a := math.Atan2(y-cy, x-cx) * 180 / math.Pi
			if a < 0 {
				a += 360
			}
			return (a - start) / (end - start), true
		}
	}
	for y := 0; y < p.h; y++ {
		for x := 0; x < p.w; x++ {
			u, v := inv.apply(float64(x)+0.5, float64(y)+0.5)
			tt, ok := tAt(u, v)
			if !ok {
				continue
			}
			c := lineColor(extend, stops, cols, tt)
			a := float32(c[3])
			i := 4 * (y*p.w + x)
			over(dst[i:i+4], float32(c[0])*a, float32(c[1])*a, float32(c[2])*a, a)
		}
	}
}

// lineColor returns the color of a color line at t, extended past its
// stops by pad (0), repeat (1) or reflect (2); unpremultiplied.
func lineColor(extend int, stops []colorStop, cols [][4]float64, t float64) [4]float64 {
	first, last := stops[0].t, stops[len(stops)-1].t
	if span := last - first; span > 0 && (t < first || t > last) {
		switch extend {
		case 1:
			t = first + span*(((t-first)/span)-math.Floor((t-first)/span))
		case 2:
			u := math.Mod(math.Abs(t-first), 2*span)
			if u > span {
				u = 2*span - u
			}
			t = first + u
		}
	}
	if t <= first {
		return cols[0]
	}
	if t >= last {
		return cols[len(cols)-1]
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].t {
			a, b := stops[i-1].t, stops[i].t
			k := 0.0
			if b > a {
				k = (t - a) / (b - a)
			}
			var c [4]float64
			for j := range c {
				c[j] = cols[i-1][j] + (cols[i][j]-cols[i-1][j])*k
			}
			return c
		}
	}
	return cols[len(cols)-1]
}

// compositeColr combines premultiplied source s and backdrop d by a COLR
// composite mode: Porter-Duff operators (0-12) and blend modes (13-27),
// as in Skia's SkBlendMode.
func compositeColr(mode int, s, d []float32) [4]float32 {
	sa, da := s[3], d[3]
	pd := func(fs, fd float32) [4]float32 {
		return [4]float32{s[0]*fs + d[0]*fd, s[1]*fs + d[1]*fd, s[2]*fs + d[2]*fd, sa*fs + da*fd}
	}
	switch mode {
	case 0: // clear
		return [4]float32{}
	case 1: // src
		return [4]float32{s[0], s[1], s[2], sa}
	case 2: // dest
		return [4]float32{d[0], d[1], d[2], da}
	case 3: // src over
		return pd(1, 1-sa)
	case 4: // dest over
		return pd(1-da, 1)
	case 5: // src in
		return pd(da, 0)
	case 6: // dest in
		return pd(0, sa)
	case 7: // src out
		return pd(1-da, 0)
	case 8: // dest out
		return pd(0, 1-sa)
	case 9: // src atop
		return pd(da, 1-sa)
	case 10: // dest atop
		return pd(1-da, sa)
	case 11: // xor
		return pd(1-da, 1-sa)
	case 12: // plus
		return [4]float32{min(1, s[0]+d[0]), min(1, s[1]+d[1]), min(1, s[2]+d[2]), min(1, sa+da)}
	}
	// blend modes: B(Cb, Cs) on unpremultiplied colors, composited
	// source over (W3C Compositing and Blending)
	un := func(c []float32, a float32) [3]float64 {
		if a == 0 {
			return [3]float64{}
		}
		return [3]float64{float64(c[0] / a), float64(c[1] / a), float64(c[2] / a)}
	}
	cs, cb := un(s, sa), un(d, da)
	var bl [3]float64
	sep := func(f func(b, s float64) float64) {
		for i := range bl {
			bl[i] = f(cb[i], cs[i])
		}
	}
	switch mode {
	case 13: // screen
		sep(func(b, s float64) float64 { return b + s - b*s })
	case 14: // overlay
		sep(func(b, s float64) float64 { return hardLight(s, b) })
	case 15: // darken
		sep(math.Min)
	case 16: // lighten
		sep(math.Max)
	case 17: // color dodge
		sep(func(b, s float64) float64 {
			switch {
			case b == 0:
				return 0
			case s >= 1:
				return 1
			}
			return math.Min(1, b/(1-s))
		})
	case 18: // color burn
		sep(func(b, s float64) float64 {
			switch {
			case b >= 1:
				return 1
			case s <= 0:
				return 0
			}
			return 1 - math.Min(1, (1-b)/s)
		})
	case 19: // hard light
		sep(func(b, s float64) float64 { return hardLight(b, s) })
	case 20: // soft light
		sep(func(b, s float64) float64 {
			if s <= 0.5 {
				return b - (1-2*s)*b*(1-b)
			}
			d := math.Sqrt(b)
			if b <= 0.25 {
				d = ((16*b-12)*b + 4) * b
			}
			return b + (2*s-1)*(d-b)
		})
	case 21: // difference
		sep(func(b, s float64) float64 { return math.Abs(b - s) })
	case 22: // exclusion
		sep(func(b, s float64) float64 { return b + s - 2*b*s })
	case 23: // multiply
		sep(func(b, s float64) float64 { return b * s })
	case 24: // hue
		bl = setLum(setSat(cs, sat(cb)), lum(cb))
	case 25: // saturation
		bl = setLum(setSat(cb, sat(cs)), lum(cb))
	case 26: // color
		bl = setLum(cs, lum(cb))
	case 27: // luminosity
		bl = setLum(cb, lum(cs))
	default:
		return pd(1, 1-sa)
	}
	var out [4]float32
	a := sa + da - sa*da
	for i := 0; i < 3; i++ {
		// (1 - αb)·Cs + αb·B(Cb, Cs), premultiplied by αs, over the backdrop
		c := (1-float64(da))*cs[i] + float64(da)*bl[i]
		out[i] = float32(c)*sa + d[i]*(1-sa)
	}
	out[3] = a
	return out
}

func hardLight(b, s float64) float64 {
	if s <= 0.5 {
		return b * 2 * s
	}
	return b + (2*s - 1) - b*(2*s-1)
}

func lum(c [3]float64) float64 { return 0.3*c[0] + 0.59*c[1] + 0.11*c[2] }

func clipColor(c [3]float64) [3]float64 {
	l := lum(c)
	n := math.Min(c[0], math.Min(c[1], c[2]))
	x := math.Max(c[0], math.Max(c[1], c[2]))
	for i := range c {
		if n < 0 {
			c[i] = l + (c[i]-l)*l/(l-n)
		}
		if x > 1 {
			c[i] = l + (c[i]-l)*(1-l)/(x-l)
		}
	}
	return c
}

func setLum(c [3]float64, l float64) [3]float64 {
	d := l - lum(c)
	return clipColor([3]float64{c[0] + d, c[1] + d, c[2] + d})
}

func sat(c [3]float64) float64 {
	return math.Max(c[0], math.Max(c[1], c[2])) - math.Min(c[0], math.Min(c[1], c[2]))
}

func setSat(c [3]float64, s float64) [3]float64 {
	imax, imin := 0, 0
	for i := range c {
		if c[i] > c[imax] {
			imax = i
		}
		if c[i] < c[imin] {
			imin = i
		}
	}
	if imax == imin {
		return [3]float64{}
	}
	imid := 3 - imax - imin
	var out [3]float64
	out[imid] = (c[imid] - c[imin]) * s / (c[imax] - c[imin])
	out[imax] = s
	return out
}
