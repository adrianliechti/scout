package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"unicode/utf8"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Text in vertical lines (css-writing-modes-4 §5): a fragment runs down
// its rectangle (up in sideways-lr). Upright characters (CJK with
// text-orientation: mixed, all with upright) are drawn one by one, in
// their 'vert' alternates, centered on the line's central baseline and
// advancing by their vertical advance, as HarfBuzz and Blink set them;
// the runs of the others are drawn horizontally and turned a quarter
// turn clockwise (counterclockwise in sideways-lr), which is exact on
// pixels.

// verticalText paints a text fragment of a vertical line, its shadows
// and decorations.
func (p *painter) verticalText(dst *image.RGBA, b *layout.Box, fr *layout.Frag, over *color.NRGBA) {
	st := b.Style
	if st.FontSize <= 0 {
		return
	}
	if e := fr.Ellipsis; e != nil && e.Style != nil && e.Style.Visibility == layout.Visible {
		// text-overflow's marker, after the last character that fits
		ef, eobl := e.Style.Font()
		defer p.drawVertical(dst, e.Text, ef, eobl, e.Style.FontSize*p.s, e.Style, p.fx(b, fr.Baseline), p.fy(b, e.X), 0, 0, p.col(e.Style.Color))
	}
	text := fr.Text
	if fr.Trunc {
		text = fr.Text[:fr.TruncN]
	}
	if text == "" {
		return
	}
	f, obl := st.Font()
	size := st.FontSize * p.s
	x0, y0 := p.fx(b, fr.X), p.fy(b, fr.Y)
	w, h := fr.W*p.s, fr.H*p.s
	base := p.fx(b, fr.Baseline)
	tc, dc, ec := st.Color, st.DecoColor, st.EmphasisColor
	if over != nil {
		tc, dc, ec = *over, *over, *over
	}
	if dc.A == 0 {
		dc = tc
	}
	run := func(dst *image.RGBA, dx, dy float64, c, deco, em color.NRGBA) {
		p.drawVertical(dst, text, f, obl, size, st, base+dx, y0+dy, h, fr.WordGap*p.s, c)
		if st.Emphasis != "" {
			p.verticalEmphasis(dst, b, f, obl, text, base+dx, fr.Baseline, y0+dy, h, fr.WordGap*p.s, em)
		}
		if st.Decoration != 0 {
			dh := h
			if fr.Trunc {
				dh = fr.TruncW * p.s
			}
			p.decorateVertical(dst, st, f, size, x0+dx, y0+dy, w, dh, deco)
		}
	}
	if len(st.TextShadow) > 0 {
		pad := size / 2
		if st.Emphasis != "" {
			pad = size // (the marks beside the text)
		}
		ext := p.boxRect(b, fr.Rect).Inset(-int(math.Ceil(pad)))
		p.textShadows(dst, st, ext, func(dst *image.RGBA, dx, dy float64, c color.NRGBA) { run(dst, dx, dy, c, c, c) })
	}
	run(dst, 0, 0, p.col(tc), p.col(dc), p.col(ec))
}

// drawVertical draws the text of a vertical fragment whose baseline is at
// device x base (its central baseline where text-orientation sets
// characters upright) and which spans device y from y to y+length.
func (p *painter) drawVertical(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style,
	base, y, length, wordGap float64, c color.NRGBA) {
	if c.A == 0 || size <= 0 {
		return
	}
	cssSize := size / p.s
	up := st.WritingMode == layout.SidewaysLR // the text runs up
	m := f.Metrics(size)
	central := st.CentralBaseline()
	if st.Combined() {
		p.drawCombined(dst, s, f, obl, size, st, base, y, length, c)
		return
	}
	run := st.NewRun(f, cssSize)
	pen := 0.0 // CSS px from the fragment's start
	start, startPen := -1, 0.0
	flush := func(end int) {
		if start < 0 {
			return
		}
		bx := base
		if central {
			// a sideways run's alphabetic baseline: its em box centered on
			// the central baseline
			bx = base - (m.Ascent-m.Descent)/2
		}
		p.drawSideways(dst, s[start:end], f, obl, size, st, bx, y, startPen*p.s, length, up, wordGap, c)
		start = -1
	}
	lim := 0
	for i := 0; i < len(s); {
		if i >= lim {
			lim = st.ShapeEnd(s, i)
		}
		r, _ := utf8.DecodeRuneInString(s[i:])
		before := run
		g, n, _, adv := run.GlyphCluster(s[i:lim])
		if g.ID == 0 || !layout.Upright(st, r, g.Font, g.ID) {
			run = before
			n, adv = run.Cluster(s[i:lim])
			if start < 0 {
				start, startPen = i, pen
			}
			pen += adv
			if r == ' ' || r == 0xa0 {
				pen += wordGap / p.s
			}
			i += n
			continue
		}
		flush(i)
		run.Break()
		id := g.Font.VerticalGlyph(r, g.ID)
		va := g.Font.VerticalAdvance(id, cssSize) + run.LetterSpacing
		// the glyph's horizontal center on the central baseline, its
		// vertical origin at the pen (OpenTypeVerticalData)
		hw := g.Font.GlyphAdvance(id, size)
		gx := base - hw/2
		gy := y + pen*p.s + g.Font.VerticalOrigin(id, size)
		if up {
			gy = y + length - (pen+va)*p.s + g.Font.VerticalOrigin(id, size)
		}
		ix := math.Floor(gx)
		gi := p.glyph(g.Font, id, size, uint8(math.Floor((gx-ix)*4)), obl || g.Oblique, g.Bold)
		if gi.mask != nil {
			rr := gi.mask.Bounds().Add(image.Pt(int(ix)+gi.off.X, int(math.Round(gy))+gi.off.Y))
			if rr.Overlaps(dst.Bounds()) {
				drawMaskOver(dst, rr, c, gi.mask)
			}
		}
		pen += va
		_ = adv
		i += n
	}
	flush(len(s))
}

// drawSideways draws a run of text set sideways in a vertical line: its
// alphabetic baseline at device x bx, starting off device px down the
// fragment that starts at y (up from y+length when up).
func (p *painter) drawSideways(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style,
	bx, y, off, length float64, up bool, wordGap float64, c color.NRGBA) {
	// draw the run horizontally into a mask, then turn it
	pad := int(math.Ceil(size))
	asc, desc := int(math.Ceil(size*1.25)), int(math.Ceil(size*0.6))
	cssSize := size / p.s
	run := st.NewRun(f, cssSize)
	adv := 0.0
	for i := 0; i < len(s); {
		n, w := run.Cluster(s[i:])
		adv += w
		if s[i] == ' ' {
			adv += wordGap / p.s
		}
		i += n
	}
	wpx := int(math.Ceil(adv*p.s)) + 2*pad
	if wpx <= 0 || wpx > 1<<15 {
		return
	}
	// where the run starts on the device's y axis, and where its pen goes
	start := y + off
	if up {
		start = y + length - off
	}
	iy := math.Floor(start)
	frac := start - iy
	if up {
		frac = math.Ceil(start) - start
		iy = math.Ceil(start)
	}
	tmp := image.NewRGBA(image.Rect(0, 0, wpx, asc+desc))
	p.drawText(tmp, s, f, obl, size, st, float64(pad)+frac, float64(asc), wordGap, c, true)
	ibx := int(math.Round(bx))
	b := dst.Bounds()
	for v := 0; v < asc+desc; v++ {
		for u := 0; u < wpx; u++ {
			i := tmp.PixOffset(u, v)
			if tmp.Pix[i+3] == 0 {
				continue
			}
			var X, Y int
			if up {
				// a quarter turn counterclockwise: up is left
				X, Y = ibx-asc+v, int(iy)-(u-pad)-1
			} else {
				// clockwise: up is right
				X, Y = ibx+asc-v-1, int(iy)+(u-pad)
			}
			if !(image.Point{X, Y}).In(b) {
				continue
			}
			j := dst.PixOffset(X, Y)
			a := 255 - uint32(tmp.Pix[i+3])
			for k := 0; k < 4; k++ {
				dst.Pix[j+k] = uint8(uint32(tmp.Pix[i+k]) + uint32(dst.Pix[j+k])*a/255)
			}
		}
	}
}

// drawCombined draws text-combine-upright text (tate-chu-yoko): the
// whole text set horizontally in the line's 1em, compressed to fit, as
// Chrome does when the font has no half- or third-width forms.
func (p *painter) drawCombined(dst *image.RGBA, s string, f *font.Font, obl bool, size float64, st *layout.Style,
	base, y, length float64, c color.NRGBA) {
	cssSize := size / p.s
	run := st.NewRun(f, cssSize)
	adv := 0.0
	for i := 0; i < len(s); {
		n, w := run.Cluster(s[i:])
		adv += w
		i += n
	}
	if adv <= 0 {
		return
	}
	wpx := int(math.Ceil(adv*p.s)) + 2
	m := f.Metrics(size)
	asc, desc := int(math.Ceil(m.Ascent))+1, int(math.Ceil(m.Descent))+1
	tmp := image.NewRGBA(image.Rect(0, 0, wpx, asc+desc))
	p.drawText(tmp, s, f, obl, size, st, 1, float64(asc), 0, c, true)
	// scale the run's width down to 1em, centered on the central
	// baseline, its em box centered in the fragment's length
	scale := math.Min(1, size/(adv*p.s))
	ox := base - adv*p.s*scale/2
	oy := y + (length-(m.Ascent+m.Descent))/2 + m.Ascent - float64(asc)
	b := dst.Bounds()
	for v := 0; v < asc+desc; v++ {
		Y := int(math.Round(oy)) + v
		for X := int(math.Floor(ox)); X < int(math.Ceil(ox+adv*p.s*scale)); X++ {
			u := int((float64(X)+0.5-ox)/scale) + 1
			if u < 0 || u >= wpx || !(image.Point{X, Y}).In(b) {
				continue
			}
			i := tmp.PixOffset(u, v)
			if tmp.Pix[i+3] == 0 {
				continue
			}
			j := dst.PixOffset(X, Y)
			a := 255 - uint32(tmp.Pix[i+3])
			for k := 0; k < 4; k++ {
				dst.Pix[j+k] = uint8(uint32(tmp.Pix[i+k]) + uint32(dst.Pix[j+k])*a/255)
			}
		}
	}
}

// drawMaskOver draws color c through mask m into r of dst.
func drawMaskOver(dst *image.RGBA, r image.Rectangle, c color.NRGBA, m *image.Alpha) {
	draw.DrawMask(dst, r, image.NewUniform(c), image.Point{}, m, image.Point{}, draw.Over)
}

// decorateVertical draws the text decorations of a vertical fragment
// (device rectangle x, y, w, h): lines along it, the underline on the
// line's under side, the left (the right in sideways-lr, and in
// Japanese and Korean, UnderlineRight), the overline on the other.
func (p *painter) decorateVertical(dst *image.RGBA, st *layout.Style, f *font.Font, size, x, y, w, h float64, c color.NRGBA) {
	th := math.Max(1, math.Round(size/16))
	line := func(left float64) {
		fillRect(dst, image.Rect(int(math.Round(left)), int(math.Round(y)), int(math.Round(left))+int(th), int(math.Round(y+h))), c)
	}
	under, over := x, x+w-th
	if st.WritingMode == layout.SidewaysLR || st.UnderlineRight {
		under, over = over, under
	}
	if st.Decoration&layout.DecoUnderline != 0 {
		line(under)
	}
	if st.Decoration&layout.DecoOverline != 0 {
		line(over)
	}
	if st.Decoration&layout.DecoLineThrough != 0 {
		line(x + w/2 - th/2)
	}
}
