package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"sync"

	"github.com/adrianliechti/scout/layout"
)

// Shadows (CSS Backgrounds 3 §7.1): an outer box-shadow is the border box
// grown by the spread, offset and blurred, drawn below the background and
// outside the border box only; an inset one darkens the padding box
// outside the padding box shrunk by the spread and offset. The blur is a
// Gaussian with a standard deviation of half the blur radius, as in
// Chrome, approximated by three box blurs.

// boxShadows paints a box's outer (inset false) or inset shadows, the
// bottom one first; o is its border box in device pixels.
func (p *painter) boxShadows(dst *image.RGBA, b *layout.Box, o frect, rad radii, bw [4]float64, inset bool) {
	sh := b.Style.BoxShadow
	if len(sh) == 0 {
		return
	}
	// what the border box covers for certain: outer shadows are clipped
	// out there (most of a large box's tiles)
	covered := insideOf(o, rad, 0)
	for i := len(sh) - 1; i >= 0; i-- {
		s := sh[i]
		if s.Inset != inset || s.Color.A == 0 {
			continue
		}
		c := p.col(s.Color)
		spread, sigma := s.Spread*p.s, s.Blur*p.s/2
		dx, dy := s.X*p.s, s.Y*p.s
		margin := int(math.Ceil(3*sigma)) + 1
		if !inset {
			shape := frect{o.x0 - spread + dx, o.y0 - spread + dy, o.x1 + spread + dx, o.y1 + spread + dy}
			if shape.empty() {
				continue
			}
			area := shape.snap().Inset(-margin)
			draw := area.Intersect(dst.Bounds())
			if draw.Empty() || draw.In(covered) {
				continue
			}
			area = draw
			m := p.shadowMask(area, shape, spreadRadii(rad, spread), sigma)
			// clipped out by the border box
			subMask(m, p.roundedMask(area, o, rad))
			p.drawMasked(dst, draw, m, c)
			continue
		}
		pb := o.inset(bw[0], bw[1], bw[2], bw[3])
		prad := rad.shrink(bw[0], bw[1], bw[2], bw[3])
		if pb.empty() {
			continue
		}
		draw := pb.snap().Intersect(dst.Bounds())
		if draw.Empty() {
			continue
		}
		area := draw.Inset(-margin)
		hole := frect{pb.x0 + spread + dx, pb.y0 + spread + dy, pb.x1 - spread + dx, pb.y1 - spread + dy}
		if draw.In(insideOf(hole, spreadRadii(prad, -spread), float64(margin))) {
			continue // (inside the hole, further from its edges than the blur reaches)
		}
		m := image.NewAlpha(area)
		if !hole.empty() {
			m = p.roundedMask(area, hole, spreadRadii(prad, -spread))
		}
		for i := range m.Pix {
			m.Pix[i] = 255 - m.Pix[i]
		}
		blurAlpha(m, sigma)
		mulMask(m, p.roundedMask(area, pb, prad))
		p.drawMasked(dst, draw, m, c)
	}
}

// shadowKey identifies the blurred mask of a rounded rectangle whose middle
// is cut out (shadowMask).
type shadowKey struct {
	r     frect
	rad   radii
	sigma float64
}

// shadowMask returns the blurred mask of a rounded rectangle in area. Along
// its straight edges the mask is the same everywhere: a rectangle with a
// short middle is blurred, once for all the tiles and frames that show the
// shadow, and its middle repeated.
func (p *painter) shadowMask(area image.Rectangle, r frect, rad radii, sigma float64) *image.Alpha {
	margin := int(math.Ceil(3*sigma)) + 1
	reach := margin + 3 // (what the blur's passes reach at most)
	x0, y0 := int(math.Floor(r.x0)), int(math.Floor(r.y0))
	x1, y1 := int(math.Ceil(r.x1)), int(math.Ceil(r.y1))
	// the ends of the rows and columns in which corners and edges show
	l := x0 + int(math.Ceil(max(rad[0][0], rad[3][0]))) + reach
	t := y0 + int(math.Ceil(max(rad[0][1], rad[1][1]))) + reach
	cutX := max(0, x1-int(math.Ceil(max(rad[1][0], rad[2][0])))-reach-l-1)
	cutY := max(0, y1-int(math.Ceil(max(rad[2][1], rad[3][1])))-reach-t-1)

	small := frect{r.x0 - float64(x0), r.y0 - float64(y0), r.x1 - float64(x0+cutX), r.y1 - float64(y0+cutY)}
	blur := func() *image.Alpha {
		b := image.Rect(0, 0, x1-x0-cutX, y1-y0-cutY).Inset(-reach)
		m := p.roundedMask(b, small, rad)
		blurAlpha(m, sigma)
		return m
	}
	var src *image.Alpha
	if w, h := x1-x0-cutX+2*reach, y1-y0-cutY+2*reach; w*h > 4*(area.Dx()+2*reach)*(area.Dy()+2*reach) {
		// a large corner in a small area: just that
		b := area.Inset(-reach)
		src = p.roundedMask(b, r, rad)
		blurAlpha(src, sigma)
		m := image.NewAlpha(area)
		for y := area.Min.Y; y < area.Max.Y; y++ {
			copy(m.Pix[m.PixOffset(area.Min.X, y):][:area.Dx()], src.Pix[src.PixOffset(area.Min.X, y):])
		}
		return m
	}
	src = p.cache(true).mask(cacheKey{from: shadowKey{small, rad, sigma}}, blur)
	m := image.NewAlpha(area)
	sb := src.Bounds()
	at := func(v, o, end, cut int) int { // the coordinate in src of one in r's
		if v >= end {
			v = max(end, v-cut)
		}
		return v - o
	}
	var last []byte
	lastY := math.MinInt
	for y := area.Min.Y; y < area.Max.Y; y++ {
		row := m.Pix[m.PixOffset(area.Min.X, y):][:area.Dx()]
		sy := at(y, y0, t, cutY)
		if sy < sb.Min.Y || sy >= sb.Max.Y {
			continue
		}
		if sy == lastY {
			copy(row, last)
			continue
		}
		in := src.Pix[src.PixOffset(sb.Min.X, sy):][:sb.Dx()]
		// before the middle, the middle, and after it
		copyTo := func(from, to, shift int) {
			from, to = max(from, area.Min.X, sb.Min.X+shift), min(to, area.Max.X, sb.Max.X+shift)
			if from < to {
				copy(row[from-area.Min.X:to-area.Min.X], in[from-shift-sb.Min.X:])
			}
		}
		copyTo(math.MinInt, l, x0)
		if from, to := max(l, area.Min.X), min(l+cutX, area.Max.X); from < to {
			v := in[l-x0-sb.Min.X]
			for i := range row[from-area.Min.X : to-area.Min.X] {
				row[from-area.Min.X+i] = v
			}
		}
		copyTo(l+cutX, math.MaxInt, x0+cutX)
		last, lastY = row, sy
	}
	return m
}

// insideOf returns pixels that are inside a rounded rectangle for certain, at
// least by px from its edges.
func insideOf(r frect, rad radii, by float64) image.Rectangle {
	for _, c := range rad {
		by = max(by, c[0], c[1])
	}
	if r.w() <= 2*by || r.h() <= 2*by {
		return image.Rectangle{}
	}
	return image.Rectangle{
		Min: image.Pt(int(math.Ceil(r.x0+by)), int(math.Ceil(r.y0+by))),
		Max: image.Pt(int(math.Floor(r.x1-by)), int(math.Floor(r.y1-by)))}
}

// spreadRadii returns the radii of a shadow shape grown by spread (shrunk
// when negative): a radius smaller than the spread grows by less, so that
// sharp corners stay sharp.
func spreadRadii(r radii, spread float64) radii {
	if spread == 0 || r.zero() {
		return r
	}
	var out radii
	for i, c := range r {
		for j, v := range c {
			if v <= 0 {
				continue
			}
			if spread < 0 {
				out[i][j] = math.Max(0, v+spread)
				continue
			}
			f := 1.0
			if v < spread {
				q := v/spread - 1
				f = 1 + q*q*q
			}
			out[i][j] = v + spread*f
		}
	}
	return out
}

// drawMasked fills r with c through a mask.
func (p *painter) drawMasked(dst *image.RGBA, r image.Rectangle, m *image.Alpha, c color.NRGBA) {
	r = r.Intersect(dst.Bounds()).Intersect(m.Bounds())
	if r.Empty() {
		return
	}
	draw.DrawMask(dst, r, image.NewUniform(c), image.Point{}, m, r.Min, draw.Over)
}

// textShadows paints the shadows of a text run, the bottom one first;
// paint draws the run (and its decorations) in a color at an offset.
func (p *painter) textShadows(dst *image.RGBA, st *layout.Style, ext image.Rectangle, paint func(dst *image.RGBA, dx, dy float64, c color.NRGBA)) {
	sh := st.TextShadow
	for i := len(sh) - 1; i >= 0; i-- {
		s := sh[i]
		if s.Color.A == 0 {
			continue
		}
		c := p.col(s.Color)
		sigma := s.Blur * p.s / 2
		dx, dy := s.X*p.s, s.Y*p.s
		margin := int(math.Ceil(3*sigma)) + 1
		area := ext.Add(image.Pt(int(math.Floor(dx)), int(math.Floor(dy)))).Inset(-margin - 1)
		draw := area.Intersect(dst.Bounds())
		if draw.Empty() {
			continue
		}
		area = area.Intersect(dst.Bounds().Inset(-margin))
		if sigma < 0.1 {
			paint(dst.SubImage(draw).(*image.RGBA), dx, dy, c)
			continue
		}
		tmp := image.NewRGBA(area)
		paint(tmp, dx, dy, color.NRGBA{0, 0, 0, 255})
		m := image.NewAlpha(area)
		for y := 0; y < area.Dy(); y++ {
			for x := 0; x < area.Dx(); x++ {
				m.Pix[y*m.Stride+x] = tmp.Pix[y*tmp.Stride+4*x+3]
			}
		}
		blurAlpha(m, sigma)
		p.drawMasked(dst, draw, m, c)
	}
}

// blurAlpha blurs a mask in place with a Gaussian of standard deviation
// sigma (pixels), approximated by three box blurs in each direction.
func blurAlpha(m *image.Alpha, sigma float64) {
	if sigma < 0.3 {
		return
	}
	w, h := m.Rect.Dx(), m.Rect.Dy()
	if w == 0 || h == 0 {
		return
	}
	// box sizes whose three passes approximate the Gaussian
	n := 3.0
	wIdeal := math.Sqrt(12*sigma*sigma/n + 1)
	wl := int(math.Floor(wIdeal))
	if wl%2 == 0 {
		wl--
	}
	wu := wl + 2
	mIdeal := (12*sigma*sigma - n*float64(wl*wl) - 4*n*float64(wl) - 3*n) / (-4*float64(wl) - 4)
	mm := int(math.Round(mIdeal))
	var size, off [3]int
	for pass := range size {
		size[pass] = wu
		if pass < mm {
			size[pass] = wl
		}
		size[pass] = max(size[pass], 1)
		off[pass] = (size[pass] - 1) / 2
	}
	// rows, then columns, in strips of them
	const strip = 32
	fb := floatBufs.Get().(*floatBuf)
	defer floatBufs.Put(fb)
	src := fb.take(&fb.src, w*h)
	buf, tmp := fb.take(&fb.buf, max(w, h*strip)), fb.take(&fb.tmp, max(w, h*strip))
	for y := range h {
		in := buf[:w]
		some := false
		for x, v := range m.Pix[y*m.Stride:][:w] {
			in[x] = float32(v)
			some = some || v != 0
		}
		if !some {
			clear(src[y*w:][:w])
			continue
		}
		copy(src[y*w:][:w], boxPasses1(in, tmp[:w], size, off))
	}
	for x0 := 0; x0 < w; x0 += strip {
		n := min(strip, w-x0)
		in := buf[:h*n]
		for y := range h {
			copy(in[y*n:][:n], src[y*w+x0:][:n])
		}
		out := boxPasses(in, tmp[:h*n], n, size, off)
		for y := range h {
			row := m.Pix[y*m.Stride+x0:][:n]
			for i, v := range out[y*n:][:n] {
				row[i] = round8(v)
			}
		}
	}
}

// floatBuf are the buffers of a blur, kept for others.
type floatBuf struct{ src, buf, tmp []float32 }

var floatBufs = sync.Pool{New: func() any { return new(floatBuf) }}

// take returns n samples of a buffer, not cleared.
func (*floatBuf) take(b *[]float32, n int) []float32 {
	if cap(*b) < n {
		*b = make([]float32, n)
	}
	return (*b)[:n]
}

// outline paints a box's outline outside its border box, following its
// border radii.
func (p *painter) outline(dst *image.RGBA, b *layout.Box, o frect, rad radii) {
	ol := b.Style.Outline
	if ol.Style <= layout.BorderHidden || ol.Width <= 0 || ol.Color.A == 0 {
		return
	}
	w := math.Max(1, math.Floor(ol.Width*p.s))
	off := ol.Offset * p.s
	inner := frect{o.x0 - off, o.y0 - off, o.x1 + off, o.y1 + off}
	outer := frect{inner.x0 - w, inner.y0 - w, inner.x1 + w, inner.y1 + w}
	if outer.empty() {
		return
	}
	irad := spreadRadii(rad, off)
	orad := spreadRadii(rad, off+w)
	c := p.col(ol.Color)
	ring := func(out, in frect, ro, ri radii) {
		var pa path
		pa.roundRect(out, ro, false)
		if !in.empty() {
			pa.roundRect(in, ri, true)
		}
		p.fillPath(dst, &pa, c)
	}
	switch ol.Style {
	case layout.BorderDouble:
		t := math.Max(1, math.Round(w/3))
		ring(outer, frect{outer.x0 + t, outer.y0 + t, outer.x1 - t, outer.y1 - t}, orad, spreadRadii(rad, off+w-t))
		ring(frect{inner.x0 + t, inner.y0 + t, inner.x1 - t, inner.y1 - t}, inner, spreadRadii(rad, off+t), irad)
	case layout.BorderDotted, layout.BorderDashed:
		area := outer.snap().Inset(-1).Intersect(dst.Bounds())
		if area.Empty() {
			return
		}
		m := image.NewAlpha(area)
		for side := 0; side < 4; side++ {
			var sp path
			sidePoly(&sp, outer, inner, side)
			sm := p.maskPath(area, &sp)
			dashMask(sm, outer, w, side, ol.Style == layout.BorderDotted)
			for i, v := range sm.Pix {
				m.Pix[i] = max(m.Pix[i], v)
			}
		}
		p.drawMasked(dst, area, m, c)
	case layout.BorderInset, layout.BorderOutset, layout.BorderGroove, layout.BorderRidge:
		// each side in the dark or light shade of a 3D border (the
		// outer and inner halves of a groove or ridge in opposite ones)
		dark, light := insetShades(ol.Color)
		dark, light = p.col(dark), p.col(light)
		h := w / 2
		mid := frect{outer.x0 + h, outer.y0 + h, outer.x1 - h, outer.y1 - h}
		for side := range 4 {
			topLeft := side == layout.Top || side == layout.Left
			out, in := pick(topLeft, dark, light), pick(topLeft, dark, light)
			switch ol.Style {
			case layout.BorderOutset:
				out, in = pick(topLeft, light, dark), pick(topLeft, light, dark)
			case layout.BorderGroove:
				in = pick(topLeft, light, dark)
			case layout.BorderRidge:
				out = pick(topLeft, light, dark)
			}
			if out == in {
				var sp path
				sidePoly(&sp, outer, inner, side)
				p.fillPath(dst, &sp, out)
				continue
			}
			var so, si path
			sidePoly(&so, outer, mid, side)
			p.fillPath(dst, &so, out)
			sidePoly(&si, mid, inner, side)
			p.fillPath(dst, &si, in)
		}
	default:
		ring(outer, inner, orad, irad)
	}
}
