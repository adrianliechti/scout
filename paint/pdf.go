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
	out := dst.SubImage(area).(*image.RGBA)
	if p.alpha < 1 {
		out = image.NewRGBA(area)
	}
	draw.Draw(out, area, image.White, image.Point{}, draw.Src)
	view := svgMatrix{float64(dr.Dx()) / page.Width, 0, 0, float64(dr.Dy()) / page.Height, float64(dr.Min.X), float64(dr.Min.Y)}
	rect := func(r layout.Rect) frect { return view.box(frect{r.X, r.Y, r.Right(), r.Bottom()}) }
	sp := svgPainter{px: 1}
	var clip *pdf.Clip
	var mask *image.Alpha
	visible := area
	for i := range page.Items {
		it := &page.Items[i]
		bounds := rect(it.Bounds).out()
		if !bounds.Overlaps(area) {
			continue
		}
		// Rectangular clips need only a subimage. More complex clips
		// share their coverage across consecutive items in this band.
		if clip != it.Clip {
			clip, visible, mask = it.Clip, area, nil
			if clip != nil {
				visible = area.Intersect(rect(clip.Bounds).snap())
				if !visible.Empty() {
					for c := clip; c != nil; c = c.Parent {
						if len(c.Path) > 0 {
							m := view.mul(pdfMatrix(c.Transform))
							mask = both(mask, sp.maskOf(pdfPath(c.Path), m, c.EvenOdd, visible))
						}
					}
				}
			}
		}
		r := bounds.Intersect(visible)
		if r.Empty() {
			continue
		}
		m := view.mul(pdfMatrix(it.Transform))
		target := out.SubImage(visible).(*image.RGBA)
		if mask != nil {
			target = image.NewRGBA(r)
		}
		switch {
		case it.Image != nil:
			if im := it.Image.Raster(it.Fill); im != nil {
				opacity := float64(it.Fill.A) / 255
				if m[1] == 0 && m[2] == 0 && m[0] > 0 && m[3] > 0 {
					prev := p.alpha
					p.alpha = opacity
					p.drawImage(target, im, frect{m[4], m[5], m[4] + m[0], m[5] + m[3]}, true)
					p.alpha = prev
				} else {
					sp.image(target, &svgNode{img: im, imgBox: frect{0, 0, 1, 1}}, m, opacity)
				}
			}
		case len(it.Path) > 0:
			n := svgNode{path: pdfPath(it.Path), look: pdfLook(it, 1)}
			sp.shape(target, &n, m, 1)
		case len(it.Glyphs) > 0:
			p.pdfText(target, &sp, it, m)
		}
		if mask != nil {
			draw.DrawMask(out, r, target, r.Min, mask, r.Min, draw.Over)
		}
	}
	if p.alpha < 1 {
		composite(dst, area, out, p.alpha, nil, layout.BlendNormal)
	}
}

func (p *painter) pdfText(dst *image.RGBA, sp *svgPainter, it *pdf.Item, m svgMatrix) {
	// Use the same subpixel glyph cache as ordinary text. Transformed
	// and stroked glyphs go through the vector outline painter instead.
	plain := it.Stroke == nil && m[3] > 0 && m[3] < 512 && m[1] == 0 && m[2] == 0 && math.Abs(m[0]-m[3]) < 0.01*m[3]
	ink := image.NewUniform(it.Fill)
	for _, g := range it.Glyphs {
		x, y := m.apply(g.X, g.Y)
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
