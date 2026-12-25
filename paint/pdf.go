package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/adrianliechti/scout/internal/pdf"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// PDFPage is a scalable replaced image. As with SVG, the paint pass
// supplies its final size. No page-sized bitmap is needed for scrolling,
// HiDPI displays or a document with many pages.
func PDFPage(page *pdf.Page) image.Image { return &pdfPage{page} }

type pdfPage struct{ *pdf.Page }

func (im *pdfPage) ColorModel() color.Model { return color.RGBAModel }

func (im *pdfPage) Bounds() image.Rectangle {
	return image.Rect(0, 0, max(1, int(math.Round(im.Width*96/72))), max(1, int(math.Round(im.Height*96/72))))
}

func (im *pdfPage) At(x, y int) color.Color {
	if !image.Pt(x, y).In(im.Bounds()) {
		return color.RGBA{}
	}
	b := image.NewRGBA(image.Rect(x, y, x+1, y+1))
	p := painter{alpha: 1, s: 1, sh: &shared{}}
	p.drawPDF(b, im.Bounds(), im.Page)
	return b.RGBAAt(x, y)
}

func pdfPath(segments []pdf.Segment) *path {
	pa := &path{ops: make([]pathOp, 0, len(segments))}
	for _, seg := range segments {
		a := seg.P
		switch seg.Op {
		case 'm':
			pa.moveTo(a[0], a[1])
		case 'l':
			pa.lineTo(a[0], a[1])
		case 'c':
			pa.cubeTo(a[0], a[1], a[2], a[3], a[4], a[5])
		case 'h':
			pa.close()
		}
	}
	return pa
}

func pdfMatrix(m layout.Xform) svgMatrix { return svgMatrix{m.A, m.B, m.C, m.D, m.E, m.F} }

func pdfLook(it *pdf.Item, units float64) svgLook {
	var l svgLook
	l.fill.c, l.evenOdd = it.Fill, it.EvenOdd
	if s := it.Stroke; s != nil {
		l.stroke.c = s.Color
		l.line = strokeStyle{width: s.Width * units, join: s.Join, cap: s.Cap, miter: s.Miter, dash: s.Dash, offset: s.Offset * units}
		if units != 1 && len(s.Dash) > 0 {
			l.line.dash = scaled(s.Dash, units)
		}
		if s.Width == 0 {
			l.fixed = true
			l.line.width = 1
		}
	}
	return l
}

func (p *painter) drawPDF(dst *image.RGBA, dr image.Rectangle, page *pdf.Page) {
	area := dr.Intersect(dst.Bounds())
	if area.Empty() || p.alpha == 0 {
		return
	}
	// Transparency groups and masks need scratch pixels. Bound each
	// surface even for a large full-page capture or a high zoom level.
	if rows := max(1, (1<<20)/area.Dx()); area.Dy() > rows {
		for i := range page.Items {
			it := &page.Items[i]
			if it.Mask == nil && it.Group == nil && p.alpha == 1 {
				continue
			}
			for y := area.Min.Y; y < area.Max.Y; y += rows {
				band := image.Rect(area.Min.X, y, area.Max.X, min(area.Max.Y, y+rows))
				p.drawPDF(dst.SubImage(band).(*image.RGBA), dr, page)
			}
			return
		}
	}
	out := dst.SubImage(area).(*image.RGBA)
	if p.alpha < 1 {
		out = image.NewRGBA(area)
	}
	draw.Draw(out, area, image.White, image.Point{}, draw.Src)
	view := svgMatrix{float64(dr.Dx()) / page.Width, 0, 0, float64(dr.Dy()) / page.Height, float64(dr.Min.X), float64(dr.Min.Y)}
	p.pdfItems(out, page.Items, view)
	if p.alpha < 1 {
		composite(dst, area, out, p.alpha, nil, layout.BlendNormal)
	}
}

func (p *painter) pdfItems(out *image.RGBA, items []pdf.Item, view svgMatrix) {
	area := out.Rect
	rect := func(r layout.Rect) frect { return view.box(frect{r.X, r.Y, r.Right(), r.Bottom()}) }
	sp := svgPainter{px: 1}
	var clip *pdf.Clip
	var soft *pdf.SoftMask
	var maskEnd int
	var mask *image.Alpha
	visible := area
	for i := range items {
		it := &items[i]
		box := rect(it.Bounds)
		bounds := box.out()
		if !bounds.Overlaps(area) {
			continue
		}
		// Rectangular clips need only a subimage. More complex clips
		// share their coverage across consecutive items in this band.
		if clip != it.Clip || soft != it.Mask || soft != nil && i >= maskEnd {
			clip, soft, visible, mask = it.Clip, it.Mask, area, nil
			if soft != nil {
				// A small masked icon should not allocate page-sized buffers.
				run := bounds
				maskEnd = i + 1
				for maskEnd < len(items) && items[maskEnd].Clip == clip && items[maskEnd].Mask == soft {
					run = run.Union(rect(items[maskEnd].Bounds).out())
					maskEnd++
				}
				visible = visible.Intersect(run)
			}
			if clip != nil {
				visible = visible.Intersect(rect(clip.Bounds).snap())
				if !visible.Empty() {
					for c := clip; c != nil; c = c.Parent {
						if len(c.Path) > 0 {
							m := view.mul(pdfMatrix(c.Transform))
							mask = both(mask, sp.maskOf(pdfPath(c.Path), m, c.EvenOdd, visible))
						}
					}
				}
			}
			if soft != nil && !visible.Empty() {
				alpha, anyInk := p.pdfMask(visible, soft, view)
				mask = both(mask, alpha)
				if !anyInk {
					visible = image.Rectangle{}
				}
			}
		}
		r := bounds.Intersect(visible)
		if r.Empty() {
			continue
		}
		if it.Rectangle {
			if g := it.Shading; g != nil && !g.Radial {
				pdfLinear(out, box.snap().Intersect(visible), view, g, it.Fill.A, mask)
				continue
			}
			// Preserve sub-pixel coverage on fine rules and small shapes.
			if it.Shading == nil && box.snap() == bounds && box.w() >= 4 && box.h() >= 4 {
				if mask == nil {
					fillRect(out, r, it.Fill)
				} else {
					draw.DrawMask(out, r, image.NewUniform(it.Fill), image.Point{}, mask, r.Min, draw.Over)
				}
				continue
			}
		}
		m := view.mul(pdfMatrix(it.Transform))
		target := out.SubImage(visible).(*image.RGBA)
		if mask != nil || it.Group != nil && it.Fill.A != 255 {
			target = image.NewRGBA(r)
		}
		switch {
		case it.Group != nil:
			p.pdfItems(target, it.Group, view)
			if mask != nil || it.Fill.A != 255 {
				composite(out, r, target, float64(it.Fill.A)/255, mask, layout.BlendNormal)
			}
			continue
		case it.Image != nil:
			if im := it.Image.Raster(it.Fill); im != nil {
				opacity := float64(it.Fill.A) / 255
				if m[1] == 0 && m[2] == 0 && m[0] > 0 && m[3] > 0 {
					prev := p.alpha
					p.alpha = opacity
					r := frect{m[4], m[5], m[4] + m[0], m[5] + m[3]}
					if it.Image.Banded() {
						// Cache a reduced strip by its source descriptor. A
						// key containing the full raster would pin it for the
						// entire capture, even after the strip was evicted.
						size := r.snap().Size()
						if size.X > 0 && size.Y > 0 && size.X <= scaledLimit/size.Y &&
							(im.Rect.Dx() > 2*size.X || im.Rect.Dy() > 2*size.Y) {
							key := cacheKey{from: it.Image, w: size.X, h: size.Y}
							im = p.cache(false).get(key, nil, func() *image.RGBA { return downscale(im, size.X, size.Y) })
						}
					}
					p.drawImage(target, im, r, !it.Image.Banded())
					p.alpha = prev
				} else {
					sp.image(target, &svgNode{img: im, imgBox: frect{0, 0, 1, 1}}, m, opacity)
				}
			}
		case len(it.Path) > 0 || it.Shading != nil:
			n := svgNode{path: pdfPath(it.Path), look: pdfLook(it, 1)}
			if g := it.Shading; g != nil {
				if len(it.Path) == 0 { // sh fills the current clip
					b := it.Bounds
					n.path.moveTo(b.X, b.Y)
					n.path.lineTo(b.Right(), b.Y)
					n.path.lineTo(b.Right(), b.Bottom())
					n.path.lineTo(b.X, b.Bottom())
					n.path.close()
				}
				if inv, ok := m.inverse(); ok {
					at := g.Coords
					if g.Radial {
						at = [6]float64{at[3], at[4], at[5], at[0], at[1], at[2]}
					}
					n.look.fill.grad = &svgGradient{radial: g.Radial, at: at, stops: pdfStops(g), m: inv.mul(view).mul(pdfMatrix(g.Matrix))}
				}
			}
			sp.shape(target, &n, m, 1)
		case len(it.Glyphs) > 0:
			p.pdfText(target, &sp, it, m)
		}
		if mask != nil {
			draw.DrawMask(out, r, target, r.Min, mask, r.Min, draw.Over)
		}
	}
}

func maskValue(m *pdf.SoftMask, r, g, b, a uint8) uint8 {
	if m.Luminosity {
		// PDF luminosity on black. Channels are premultiplied.
		a = uint8((30*uint32(r) + 59*uint32(g) + 11*uint32(b) + 50) / 100)
	}
	if m.Transfer != nil {
		a = m.Transfer[a]
	}
	return a
}

func (p *painter) pdfMask(area image.Rectangle, m *pdf.SoftMask, view svgMatrix) (*image.Alpha, bool) {
	// Many masks are a single solid or vertical ramp. Convert those
	// rows straight to coverage, without an intermediate color surface.
	if len(m.Items) == 1 {
		it := &m.Items[0]
		b := it.Bounds
		rect := view.box(frect{b.X, b.Y, b.Right(), b.Bottom()}).snap()
		if it.Rectangle && it.Mask == nil && it.Fill.A == 255 && area.In(rect) &&
			(it.Clip == nil || it.Clip.Parent == nil && len(it.Clip.Path) == 0) {
			if g := it.Shading; g == nil {
				c := it.Fill
				v := maskValue(m, c.R, c.G, c.B, 255)
				if v == 0 || v == 255 {
					return nil, v != 0
				}
			} else if !g.Radial {
				if ramp, ok := linearRamp(view, g); ok && ramp.dx == 0 {
					a := image.NewAlpha(area)
					var ink uint8
					for y := range area.Dy() {
						t := ramp.offset + float64(area.Min.Y+y)*ramp.dy
						c := g.Colors[max(0, min(256, int(t+.5)))]
						if t < 0 && !g.Extend[0] || t > 256 && !g.Extend[1] {
							c = color.NRGBA{}
						}
						v := maskValue(m, c.R, c.G, c.B, c.A)
						row := a.Pix[y*a.Stride:][:a.Stride]
						for i := range row {
							row[i] = v
						}
						ink |= v
					}
					return a, ink != 0
				}
			}
		}
	}
	buf := image.NewRGBA(area)
	p.pdfItems(buf, m.Items, view)
	a := image.NewAlpha(area)
	var ink uint8
	for i := range a.Pix {
		c := buf.Pix[4*i:][:4]
		v := maskValue(m, c[0], c[1], c[2], c[3])
		a.Pix[i] = v
		ink |= v
	}
	return a, ink != 0
}

func (p *painter) pdfText(dst *image.RGBA, sp *svgPainter, it *pdf.Item, m svgMatrix) {
	// Use the same subpixel glyph cache as ordinary text. Transformed
	// and stroked glyphs go through the vector outline painter instead.
	plain := it.Stroke == nil && m[3] > 0 && m[3] < 512 && m[1] == 0 && m[2] == 0 && math.Abs(m[0]-m[3]) < 0.01*m[3]
	ink := image.NewUniform(it.Fill)
	for _, g := range it.Glyphs {
		x, y := m.apply(g.X, g.Y)
		if o := g.Outline; o != nil {
			if plain && p.pdfOutline(dst, sp, o, x, y, m[3], ink) {
				continue
			}
			n := svgNode{path: pdfPath(o.Path), look: pdfLook(it, 1)}
			n.look.evenOdd = o.EvenOdd
			sp.shape(dst, &n, svgMatrix{m[0], m[1], m[2], m[3], x, y}, 1)
			continue
		}
		if plain {
			p.drawGlyph(dst, font.Glyph{Font: g.Face, ID: g.ID}, x, y, m[3], false, ink, it.Fill, dst.Rect)
			continue
		}
		u := g.Face.UnitsPerEm()
		if pa, ok := glyphOutline(&sp.buf, g.Face, g.ID); ok && u > 0 {
			n := svgNode{path: pa, look: pdfLook(it, u)}
			sp.shape(dst, &n, svgMatrix{m[0] / u, m[1] / u, m[2] / u, m[3] / u, x, y}, 1)
		}
	}
}

// Cache small Type 3 masks at the same subpixel positions as other
// glyphs. A large or transformed outline is clipped to the painted area.
func (p *painter) pdfOutline(dst *image.RGBA, sp *svgPainter, o *pdf.Outline, x, y, size float64, ink *image.Uniform) bool {
	em := int(math.Round(size * 64))
	size = float64(em) / 64
	sub := int(math.Floor((x - math.Floor(x)) * 4))
	base := image.Pt(int(math.Floor(x)), int(math.Round(y)))
	m := svgMatrix{size, 0, 0, size, float64(sub) / 4, 0}
	b := o.Bounds
	r := m.box(frect{b.X, b.Y, b.Right(), b.Bottom()}).out()
	if r.Empty() || !r.Add(base).Overlaps(dst.Rect) {
		return true
	}
	if r.Dx() > 256 || r.Dy() > 256 {
		return false
	}
	mask := p.cache(true).mask(cacheKey{from: o, w: em, h: sub}, func() *image.Alpha {
		return sp.maskOf(pdfPath(o.Path), m, o.EvenOdd, r)
	})
	draw.DrawMask(dst, r.Add(base), ink, image.Point{}, mask, r.Min, draw.Over)
	return true
}

type pdfRamp struct{ offset, dx, dy float64 }

// Project device pixel centers onto the shading's axis.
func linearRamp(view svgMatrix, g *pdf.Shading) (pdfRamp, bool) {
	inv, ok := view.mul(pdfMatrix(g.Matrix)).inverse()
	if !ok {
		return pdfRamp{}, false
	}
	x0, y0 := g.Coords[0], g.Coords[1]
	dx, dy := g.Coords[2]-x0, g.Coords[3]-y0
	scale := 256 / (dx*dx + dy*dy)
	x, y := inv.apply(.5, .5)
	return pdfRamp{((x-x0)*dx + (y-y0)*dy) * scale,
		(inv[0]*dx + inv[1]*dy) * scale, (inv[2]*dx + inv[3]*dy) * scale}, true
}

// A PDF shading already has uniformly spaced samples. For rectangular
// axial fills (including masks), advance directly through their color
// table in device pixels. A vertical ramp needs just one lookup per row.
func pdfLinear(dst *image.RGBA, r image.Rectangle, view svgMatrix, g *pdf.Shading, opacity uint8, mask *image.Alpha) {
	ramp, ok := linearRamp(view, g)
	if !ok || r.Empty() || opacity == 0 {
		return
	}
	var solid color.NRGBA
	ink := image.NewUniform(&solid)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		t := ramp.offset + float64(y)*ramp.dy + float64(r.Min.X)*ramp.dx
		if ramp.dx == 0 && mask == nil {
			if t < 0 && !g.Extend[0] || t > 256 && !g.Extend[1] {
				continue
			}
			solid = g.Colors[max(0, min(256, int(t+.5)))]
			solid.A = opacity
			draw.Draw(dst, image.Rect(r.Min.X, y, r.Max.X, y+1), ink, image.Point{}, draw.Over)
			continue
		}
		row := dst.Pix[dst.PixOffset(r.Min.X, y):][:4*r.Dx()]
		var coverage []byte
		if mask != nil {
			coverage = mask.Pix[mask.PixOffset(r.Min.X, y):][:r.Dx()]
		}
		for x := 0; x < len(row); x += 4 {
			at := t
			t += ramp.dx
			if at < 0 && !g.Extend[0] || at > 256 && !g.Extend[1] {
				continue
			}
			c := g.Colors[max(0, min(256, int(at+.5)))]
			p := row[x : x+4 : x+4]
			a := uint32(opacity)
			if coverage != nil {
				a = div255(a * uint32(coverage[x/4]))
			}
			if a == 255 {
				p[0], p[1], p[2], p[3] = c.R, c.G, c.B, 255
				continue
			}
			k := 255 - a
			p[0] = uint8(div255(uint32(c.R)*a + uint32(p[0])*k))
			p[1] = uint8(div255(uint32(c.G)*a + uint32(p[1])*k))
			p[2] = uint8(div255(uint32(c.B)*a + uint32(p[2])*k))
			p[3] = uint8(a + div255(uint32(p[3])*k))
		}
	}
}

// Radial and non-rectangular shadings use the vector painter.
func pdfStops(g *pdf.Shading) []layout.GradientStop {
	stops := make([]layout.GradientStop, 0, len(g.Colors)+2)
	if !g.Extend[0] {
		stops = append(stops, layout.GradientStop{})
	}
	for i, c := range g.Colors {
		stops = append(stops, layout.GradientStop{Pos: float64(i) / 256, Color: c})
	}
	if !g.Extend[1] {
		stops = append(stops, layout.GradientStop{Pos: math.Nextafter(1, 2)})
	}
	return stops
}
