package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
)

// path is a vector path in device pixels.
type path struct {
	ops                    []pathOp
	minX, minY, maxX, maxY float64
	started                bool
	round                  bool // its curves are quarters of ellipses
}

type pathOp struct {
	kind uint8 // 0 move, 1 line, 2 quad, 3 cube, 4 close
	p    [3][2]float64
}

func (pa *path) ext(x, y float64) {
	if !pa.started {
		pa.minX, pa.minY, pa.maxX, pa.maxY = x, y, x, y
		pa.started = true
		return
	}
	pa.minX = math.Min(pa.minX, x)
	pa.minY = math.Min(pa.minY, y)
	pa.maxX = math.Max(pa.maxX, x)
	pa.maxY = math.Max(pa.maxY, y)
}

func (pa *path) moveTo(x, y float64) {
	pa.ext(x, y)
	pa.ops = append(pa.ops, pathOp{kind: 0, p: [3][2]float64{{x, y}}})
}

func (pa *path) lineTo(x, y float64) {
	pa.ext(x, y)
	pa.ops = append(pa.ops, pathOp{kind: 1, p: [3][2]float64{{x, y}}})
}

func (pa *path) quadTo(x1, y1, x, y float64) {
	pa.ext(x1, y1)
	pa.ext(x, y)
	pa.ops = append(pa.ops, pathOp{kind: 2, p: [3][2]float64{{x1, y1}, {x, y}}})
}

func (pa *path) cubeTo(x1, y1, x2, y2, x, y float64) {
	pa.ext(x1, y1)
	pa.ext(x2, y2)
	pa.ext(x, y)
	pa.ops = append(pa.ops, pathOp{kind: 3, p: [3][2]float64{{x1, y1}, {x2, y2}, {x, y}}})
}

func (pa *path) close() { pa.ops = append(pa.ops, pathOp{kind: 4}) }

// kappa is the control point distance of a cubic quarter circle.
const kappa = 0.5522847498

// roundRect adds a rectangle with elliptical corners, clockwise (or
// counter-clockwise with rev, to cut a hole).
func (pa *path) roundRect(r frect, rad radii, rev bool) {
	if r.empty() {
		return
	}
	pa.round = true
	pa.ops = slices.Grow(pa.ops, 10)
	tl, tr, br, bl := rad[0], rad[1], rad[2], rad[3]
	if !rev {
		pa.moveTo(r.x0+tl[0], r.y0)
		pa.lineTo(r.x1-tr[0], r.y0)
		pa.corner(r.x1-tr[0], r.y0, r.x1, r.y0+tr[1], tr, 1)
		pa.lineTo(r.x1, r.y1-br[1])
		pa.corner(r.x1, r.y1-br[1], r.x1-br[0], r.y1, br, 2)
		pa.lineTo(r.x0+bl[0], r.y1)
		pa.corner(r.x0+bl[0], r.y1, r.x0, r.y1-bl[1], bl, 3)
		pa.lineTo(r.x0, r.y0+tl[1])
		pa.corner(r.x0, r.y0+tl[1], r.x0+tl[0], r.y0, tl, 0)
		pa.close()
		return
	}
	pa.moveTo(r.x0+tl[0], r.y0)
	pa.corner(r.x0+tl[0], r.y0, r.x0, r.y0+tl[1], tl, 4)
	pa.lineTo(r.x0, r.y1-bl[1])
	pa.corner(r.x0, r.y1-bl[1], r.x0+bl[0], r.y1, bl, 5)
	pa.lineTo(r.x1-br[0], r.y1)
	pa.corner(r.x1-br[0], r.y1, r.x1, r.y1-br[1], br, 6)
	pa.lineTo(r.x1, r.y0+tr[1])
	pa.corner(r.x1, r.y0+tr[1], r.x1-tr[0], r.y0, tr, 7)
	pa.close()
}

// corner adds a quarter ellipse from (x0, y0) to (x1, y1); which says how
// the tangents run (0-3 clockwise from top-left, 4-7 counter-clockwise).
func (pa *path) corner(x0, y0, x1, y1 float64, c [2]float64, which int) {
	if c[0] <= 0 || c[1] <= 0 {
		pa.lineTo(x1, y1)
		return
	}
	kx, ky := c[0]*kappa, c[1]*kappa
	switch which {
	case 1: // top-right, going down: horizontal then vertical tangent
		pa.cubeTo(x0+kx, y0, x1, y1-ky, x1, y1)
	case 2: // bottom-right, going left
		pa.cubeTo(x0, y0+ky, x1+kx, y1, x1, y1)
	case 3: // bottom-left, going up
		pa.cubeTo(x0-kx, y0, x1, y1+ky, x1, y1)
	case 0: // top-left, going right
		pa.cubeTo(x0, y0-ky, x1-kx, y1, x1, y1)
	case 4: // top-left, from the top edge down
		pa.cubeTo(x0-kx, y0, x1, y1-ky, x1, y1)
	case 5: // bottom-left, from the left edge right
		pa.cubeTo(x0, y0+ky, x1-kx, y1, x1, y1)
	case 6: // bottom-right, from the bottom edge up
		pa.cubeTo(x0+kx, y0, x1, y1+ky, x1, y1)
	case 7: // top-right, from the right edge left
		pa.cubeTo(x0, y0-ky, x1+kx, y1, x1, y1)
	}
}

// ellipse adds an ellipse inscribed in r.
func (pa *path) ellipse(r frect, rev bool) {
	rx, ry := r.w()/2, r.h()/2
	pa.roundRect(r, radii{{rx, ry}, {rx, ry}, {rx, ry}, {rx, ry}}, rev)
}

// rasterize sizes the rasterizer to bounds and adds the path.
func (p *painter) rasterize(bounds image.Rectangle, pa *path) {
	z := p.rz
	z.Reset(bounds.Dx(), bounds.Dy())
	ox, oy := float64(bounds.Min.X), float64(bounds.Min.Y)
	f := func(x, y float64) (float32, float32) { return float32(x - ox), float32(y - oy) }
	open := false
	for _, op := range pa.ops {
		switch op.kind {
		case 0:
			if open {
				z.ClosePath()
			}
			z.MoveTo(f(op.p[0][0], op.p[0][1]))
			open = true
		case 1:
			z.LineTo(f(op.p[0][0], op.p[0][1]))
		case 2:
			x1, y1 := f(op.p[0][0], op.p[0][1])
			x, y := f(op.p[1][0], op.p[1][1])
			z.QuadTo(x1, y1, x, y)
		case 3:
			x1, y1 := f(op.p[0][0], op.p[0][1])
			x2, y2 := f(op.p[1][0], op.p[1][1])
			x, y := f(op.p[2][0], op.p[2][1])
			z.CubeTo(x1, y1, x2, y2, x, y)
		case 4:
			if open {
				z.ClosePath()
			}
			open = false
		}
	}
	if open {
		z.ClosePath()
	}
}

// pathBounds returns the pixel bounds of a path within dst.
func pathBounds(pa *path, clip image.Rectangle) image.Rectangle {
	if !pa.started {
		return image.Rectangle{}
	}
	r := image.Rect(int(math.Floor(pa.minX)), int(math.Floor(pa.minY)), int(math.Ceil(pa.maxX)), int(math.Ceil(pa.maxY)))
	return r.Intersect(clip)
}

// A rounded corner often straddles two tiles or a partial repaint. Flatten
// the curves before clipping and accumulate coverage one row at a time.
// Translating the control points into a clipped vector.Rasterizer instead
// can change the low bits of a pixel when the clip changes.
type roundRaster struct {
	lines lines
	z     coverage
}

func (p *painter) roundRows(pa *path, parts []image.Rectangle, row func(int, int, []uint8)) {
	var rr *roundRaster
	for _, r := range parts {
		if r.Empty() {
			continue
		}
		if rr == nil {
			if p.curves == nil {
				p.curves = new(roundRaster)
			}
			rr = p.curves
			rr.lines = pa.flatten(rr.lines, svgIdentity, .2, 0)
		}
		rr.z.fillRows(rr.lines, r, false, false, row)
	}
}

func (p *painter) fillCurves(dst *image.RGBA, pa *path, c color.NRGBA, parts []image.Rectangle) {
	s := premulRound(c)
	p.roundRows(pa, parts, func(x, y int, cov []uint8) {
		blendColor(dst.Pix[dst.PixOffset(x, y):], s, cov)
	})
}

func (p *painter) maskCurves(m *image.Alpha, pa *path, parts []image.Rectangle) {
	p.roundRows(pa, parts, func(x, y int, cov []uint8) {
		copy(m.Pix[m.PixOffset(x, y):], cov)
	})
}

// fillPath fills a path with a color (source-over, antialiased).
func (p *painter) fillPath(dst *image.RGBA, pa *path, c color.NRGBA) {
	if c.A == 0 {
		return
	}
	r := pathBounds(pa, dst.Bounds())
	if r.Empty() {
		return
	}
	if pa.round {
		p.fillCurves(dst, pa, c, []image.Rectangle{r})
		return
	}
	p.rasterize(r, pa)
	p.rz.DrawOp = draw.Over
	p.rz.Draw(dst, r, image.NewUniform(c), image.Point{})
}

// maskPath rasterizes a path into an alpha mask with the given bounds.
func (p *painter) maskPath(bounds image.Rectangle, pa *path) *image.Alpha {
	return p.maskPathInto(image.NewAlpha(bounds), pa)
}

// maskPathInto fills a cleared mask.
func (p *painter) maskPathInto(m *image.Alpha, pa *path) *image.Alpha {
	bounds := m.Bounds()
	if bounds.Empty() || !pa.started {
		return m
	}
	if pa.round {
		p.maskCurves(m, pa, []image.Rectangle{bounds})
		return m
	}
	p.rasterize(bounds, pa)
	p.rz.DrawOp = draw.Src
	p.rz.Draw(m, bounds, image.Opaque, image.Point{})
	return m
}
