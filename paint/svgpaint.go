package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/font/sfnt"

	"github.com/adrianliechti/scout/layout"
)

// svgPainter paints the scenes of SVGs.
type svgPainter struct {
	z         coverage
	span      []uint8
	fillLines lines
	gradient  gradientShader
	px        float64 // device pixels per CSS px, for strokes that don't scale
	buf       sfnt.Buffer
	deep      int
}

// svgTolerance is how far the lines drawn for a curve stray from it, in
// pixels.
const svgTolerance = .04

func (r frect) out() image.Rectangle {
	const lim = 1 << 24
	c := func(v float64) int { return int(min(max(v, -lim), lim)) }
	return image.Rect(c(math.Floor(r.x0+1e-4)), c(math.Floor(r.y0+1e-4)), c(math.Ceil(r.x1-1e-4)), c(math.Ceil(r.y1-1e-4)))
}

func (r frect) union(o frect) frect {
	return frect{min(r.x0, o.x0), min(r.y0, o.y0), max(r.x1, o.x1), max(r.y1, o.y1)}
}

func (r frect) intersect(o frect) frect {
	return frect{max(r.x0, o.x0), max(r.y0, o.y0), min(r.x1, o.x1), min(r.y1, o.y1)}
}

// box returns the bounding box of a mapped rectangle.
func (m svgMatrix) box(r frect) frect {
	x0, y0 := m.apply(r.x0, r.y0)
	out := frect{x0, y0, x0, y0}
	for _, p := range [3][2]float64{{r.x1, r.y0}, {r.x1, r.y1}, {r.x0, r.y1}} {
		x, y := m.apply(p[0], p[1])
		out = out.union(frect{x, y, x, y})
	}
	return out
}

// upright tells whether rectangles stay rectangles.
func (m svgMatrix) upright() bool { return m[1] == 0 && m[2] == 0 || m[0] == 0 && m[3] == 0 }

func (m svgMatrix) inverse() (svgMatrix, bool) {
	d := m[0]*m[3] - m[1]*m[2]
	if d == 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return m, false
	}
	return svgMatrix{m[3] / d, -m[1] / d, -m[2] / d, m[0] / d, (m[2]*m[5] - m[3]*m[4]) / d, (m[1]*m[4] - m[0]*m[5]) / d}, true
}

// scales returns how long the units of the axes become.
func (m svgMatrix) scales() (x, y float64) { return math.Hypot(m[0], m[1]), math.Hypot(m[2], m[3]) }

// ofBox is the matrix from the unit square to a box.
func ofBox(r frect) svgMatrix { return svgMatrix{r.w(), 0, 0, r.h(), r.x0, r.y0} }

// bounds returns the object bounding box of the node in its own space:
// that of what it fills, without strokes, markers, clips and effects.
func (n *svgNode) bounds() (frect, bool) {
	if n.hasBox == 0 {
		n.hasBox = -1
		grow := func(r frect) {
			if n.hasBox < 0 {
				n.box, n.hasBox = r, 1
				return
			}
			n.box = n.box.union(r)
		}
		if n.path != nil {
			if r, ok := n.path.extent(svgIdentity); ok {
				grow(r)
			}
		}
		if n.img != nil {
			grow(n.imgBox)
		}
		for _, k := range n.kids {
			if r, ok := k.bounds(); ok {
				grow(k.m.box(r))
			}
		}
	}
	return n.box, n.hasBox > 0
}

// strokeBounds is bounds with the strokes.
func (n *svgNode) strokeBounds() (frect, bool) {
	r, ok := n.bounds()
	if !ok {
		return r, false
	}
	if n.path != nil && !n.look.stroke.none() {
		l := n.look.line
		l.scale = 1
		tol := max(r.w(), r.h(), l.width) / 1e4
		if s, ok := n.path.lines(svgIdentity, tol, l.turn()).stroked(l).extent(); ok {
			r = r.union(s)
		}
	}
	for _, k := range n.kids {
		if s, ok := k.strokeBounds(); ok {
			r = r.union(k.m.box(s))
		}
	}
	return r, true
}

// extent returns the pixels that the node, whose parent's space m maps to
// pixels, may paint in; false for none.
func (p *svgPainter) extent(n *svgNode, m svgMatrix) (out frect, some bool) {
	m = m.mul(n.m)
	grow := func(r frect, ok bool) {
		if ok {
			if some {
				r = out.union(r)
			}
			out, some = r, true
		}
	}
	if n.path != nil {
		var r frect
		ok := false
		for _, op := range n.path.ops {
			for i := range [5]int{1, 1, 2, 3, 0}[op.kind] {
				x, y := m.apply(op.p[i][0], op.p[i][1])
				q := frect{x, y, x, y}
				if ok {
					q = r.union(q)
				}
				r, ok = q, true
			}
		}
		if ok && !n.look.stroke.none() {
			l := &n.look.line
			sx, sy := m.scales()
			d := l.width / 2 * max(sx, sy)
			if n.look.fixed {
				d = l.width / 2 * p.px
			}
			switch {
			case l.join == joinMiter:
				d *= max(l.miter, math.Sqrt2)
			case l.cap == capSquare:
				d *= math.Sqrt2
			}
			d = max(d, 1)
			r = frect{r.x0 - d, r.y0 - d, r.x1 + d, r.y1 + d}
		}
		grow(r, ok)
	}
	if n.img != nil {
		grow(m.box(n.imgBox), true)
	}
	for _, k := range n.kids {
		grow(p.extent(k, m))
	}
	for _, k := range n.marks {
		grow(p.extent(k, m))
	}
	if some && n.view != nil {
		if out = out.intersect(m.box(*n.view)); out.empty() {
			return out, false
		}
	}
	if some && n.fx != nil {
		if len(n.fx.filters) > 0 {
			out, some = p.filterExtent(n, m, out)
		}
		if n.fx.opacity == 0 {
			return out, false
		}
	}
	return out, some
}

// node paints a node, whose parent's space m maps to pixels.
func (p *svgPainter) node(dst *image.RGBA, n *svgNode, m svgMatrix) {
	if p.deep > 200 || dst.Rect.Empty() {
		return
	}
	p.deep++
	defer func() { p.deep-- }()
	m = m.mul(n.m)
	if n.fx == nil {
		p.content(dst, n, m, 1)
		return
	}
	fx := n.fx
	if fx.opacity == 0 {
		return
	}
	area := dst.Rect
	alone := *n
	alone.fx, alone.m = nil, svgIdentity
	ext, ok := p.extent(&alone, m)
	if len(fx.filters) > 0 {
		ext, ok = p.filterExtent(n, m, ext)
	}
	if !ok {
		return
	}
	area = area.Intersect(ext.out())
	clip := fx.clip
	if clip != nil {
		if r, ok := clip.rect(n, m); ok {
			area = area.Intersect(r.out())
			if s := r.snap(); onPixel(r.x0, s.Min.X) && onPixel(r.y0, s.Min.Y) && onPixel(r.x1, s.Max.X) && onPixel(r.y1, s.Max.Y) ||
				r.x0 <= float64(area.Min.X) && r.y0 <= float64(area.Min.Y) && r.x1 >= float64(area.Max.X) && r.y1 >= float64(area.Max.Y) {
				clip = nil // (whole pixels)
			}
		}
	}
	if area.Empty() {
		return
	}
	if fx.blend == layout.BlendNormal && len(fx.masks) == 0 && len(fx.filters) == 0 && clip == nil && !fx.isolated {
		sub := dst.SubImage(area).(*image.RGBA)
		if fx.opacity == 1 {
			p.content(sub, n, m, 1)
			return
		}
		if n.single() {
			p.content(sub, n, m, fx.opacity)
			return
		}
	}
	var l *image.RGBA
	if len(fx.filters) > 0 {
		if l = p.filtered(n, m, area); l == nil {
			return
		}
	} else {
		l = takeLayer(area)
		defer giveLayer(l)
		p.content(l, n, m, 1)
	}
	var mask *image.Alpha
	if clip != nil {
		mask = p.clipMask(clip, n, m, area)
	}
	for _, k := range fx.masks {
		mask = both(mask, p.mask(k, n, m, area))
	}
	composite(dst, area, l, fx.opacity, mask, fx.blend)
	giveMask(mask)
}

func onPixel(v float64, i int) bool { return math.Abs(v-float64(i)) < 1e-3 }

// single tells whether the node's content is one coat of paint, to which
// an opacity can apply without a layer.
func (n *svgNode) single() bool {
	if n.path != nil {
		return len(n.marks) == 0 && len(n.kids) == 0 && (n.look.fill.none() || n.look.stroke.none())
	}
	if len(n.kids) == 0 {
		return true
	}
	return len(n.kids) == 1 && n.kids[0].fx == nil && n.kids[0].single()
}

// plain tells whether the node, of a clip path, is just the inside of its
// path.
func (n *svgNode) plain() bool {
	return n.path != nil && n.fx == nil && n.view == nil && n.base == nil && len(n.kids)+len(n.marks) == 0 &&
		n.look.stroke.none() && n.look.fill == svgPaint{c: color.NRGBA{A: 255}}
}

// both returns the product of two masks (nil: all), which it takes.
func both(a, b *image.Alpha) *image.Alpha {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	for i, v := range b.Pix {
		a.Pix[i] = uint8(div255(uint32(a.Pix[i]) * uint32(v)))
	}
	giveMask(b)
	return a
}

// content paints a node without its effects; m maps its own space.
func (p *svgPainter) content(dst *image.RGBA, n *svgNode, m svgMatrix, alpha float64) {
	if n.view != nil {
		r := m.box(*n.view)
		area := dst.Rect.Intersect(r.out())
		if area.Empty() {
			return
		}
		s := r.snap()
		whole := onPixel(r.x0, s.Min.X) && onPixel(r.y0, s.Min.Y) && onPixel(r.x1, s.Max.X) && onPixel(r.y1, s.Max.Y)
		if !m.upright() || !whole {
			// the edge cuts pixels: does anything reach it?
			in := *n
			in.view, in.m = nil, svgIdentity
			e, ok := p.extent(&in, m)
			if !ok {
				return
			}
			if !m.upright() || e.x0 < r.x0 || e.y0 < r.y0 || e.x1 > r.x1 || e.y1 > r.y1 {
				if area = area.Intersect(e.out()); area.Empty() {
					return
				}
				l := takeLayer(area)
				defer giveLayer(l)
				p.inner(l, n, m, alpha)
				var pa pen
				pa.svgRect(n.view.x0, n.view.y0, n.view.w(), n.view.h(), 0, 0)
				mask := p.maskOf(&pa.path, m, false, area)
				composite(dst, area, l, 1, mask, layout.BlendNormal)
				giveMask(mask)
				return
			}
		}
		dst = dst.SubImage(area).(*image.RGBA)
	}
	p.inner(dst, n, m, alpha)
}

func (p *svgPainter) inner(dst *image.RGBA, n *svgNode, m svgMatrix, alpha float64) {
	switch {
	case n.path != nil:
		p.shape(dst, n, m, alpha)
	case n.img != nil:
		p.image(dst, n, m, alpha)
	}
	for _, k := range n.kids {
		if alpha < 1 { // (single)
			p.content(dst, k, m.mul(k.m), alpha)
		} else {
			p.node(dst, k, m)
		}
	}
}

// maskOf returns the coverage of a path in area.
func (p *svgPainter) maskOf(pa *path, m svgMatrix, evenOdd bool, area image.Rectangle) *image.Alpha {
	out := takeMask(area)
	p.z.reset(area)
	p.z.add(pa.lines(m, svgTolerance, 0))
	p.z.rows(evenOdd, func(x, y int, cov []uint8) { copy(out.Pix[out.PixOffset(x, y):], cov) })
	return out
}

// shape paints a path's fill, stroke and markers.
func (p *svgPainter) shape(dst *image.RGBA, n *svgNode, m svgMatrix, alpha float64) {
	l := &n.look
	if n.base != nil {
		x, y := m.apply(n.base[0], n.base[1])
		if m[1] == 0 && m[2] == 0 {
			m[5] += math.Round(y) - y
		} else if m[0] == 0 && m[3] == 0 {
			m[4] += math.Round(x) - x
		}
	}
	for _, what := range [...]string{orderFSM: "fsm", orderFMS: "fms", orderSFM: "sfm", orderSMF: "smf", orderMFS: "mfs", orderMSF: "msf"}[l.order] {
		switch what {
		case 'f':
			if !l.fill.none() {
				p.fillLines = n.path.flatten(p.fillLines, m, svgTolerance, 0)
				p.fill(dst, p.fillLines, l.evenOdd, l.fill, n, m, alpha)
			}
		case 's':
			if !l.stroke.none() && l.line.width > 0 {
				ls, k := p.strokeLines(n, m)
				p.fill(dst, ls, false, l.stroke, n, m, alpha*k)
			}
		case 'm':
			for _, k := range n.marks {
				p.node(dst, k, m)
			}
		}
	}
}

// strokeLines returns the outline of a shape's stroke in pixels, and the
// opacity to fill it at: a stroke thinner than a pixel is drawn a pixel
// wide, as faint as it is thin (as Skia does).
func (p *svgPainter) strokeLines(n *svgNode, m svgMatrix) (lines, float64) {
	line := n.look.line
	sx, sy := m.scales()
	k := m.scale()
	if n.look.fixed {
		// the width and dashes are in pixels, whatever the scale
		line.width *= p.px
		line.scale = 1
		line.offset *= p.px
		line.dash = scaled(line.dash, p.px)
		sx, sy, k = 1, 1, 1
	} else {
		line.scale = max(sx, sy)
	}
	thin := line.width*sx <= 1 && line.width*sy <= 1
	if n.look.fixed {
		ls := n.path.lines(m, svgTolerance, line.turn())
		if thin {
			w := line.width
			ls = ls.dashed(&line)
			line.dash, line.width = nil, 1
			return ls.stroked(line), w
		}
		return ls.stroked(line), 1
	}
	if k == 0 {
		return lines{}, 0
	}
	ls := n.path.lines(svgIdentity, svgTolerance/max(sx, sy), line.turn())
	if thin {
		w := line.width * (sx + sy) / 2
		ls = ls.dashed(&line).transform(m)
		line.dash, line.width, line.scale = nil, 1, 1
		return ls.stroked(line), w
	}
	return ls.stroked(line).transform(m), 1
}

func scaled(v []float64, k float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		out[i] = v[i] * k
	}
	return out
}

// svgShader gives the premultiplied colors of the pixels from (x, y) on.
type svgShader interface{ colors(x, y int, out []uint8) }

// fill fills lines in pixels with a paint of the shape n, whose space m
// maps to pixels.
func (p *svgPainter) fill(dst *image.RGBA, ls lines, evenOdd bool, paint svgPaint, n *svgNode, m svgMatrix, alpha float64) {
	r, ok := ls.extent()
	if !ok {
		return
	}
	bounds := r.out()
	area := bounds.Intersect(dst.Rect)
	k := uint32(math.Round(float64(paint.c.A) * alpha))
	if area.Empty() || k == 0 {
		return
	}
	var sh svgShader
	if paint.grad != nil || paint.tile != nil {
		box, ok := frect{}, false
		if n.in != nil {
			box, ok = *n.in, true
		} else {
			box, ok = n.bounds()
		}
		if paint.grad != nil {
			sh = paint.grad.shader(&p.gradient, box, ok, m)
		} else {
			sh = p.tiles(paint.tile, box, ok, m)
		}
		if sh == nil {
			return
		}
	}
	// Rectangles on pixel boundaries cover every pixel in area. Reuse
	// one row instead of allocating and scanning a winding per pixel.
	rect := ls.pixelRect(r, bounds)
	crisp := n.look.crisp && !rect
	if sh == nil {
		c := paint.c
		c.A = uint8(k)
		s := premulRound(c)
		if rect && k == 255 {
			draw.Draw(dst, area, image.NewUniform(s), image.Point{}, draw.Src)
			return
		}
		p.z.fillRows(ls, area, rect, evenOdd, func(x, y int, cov []uint8) {
			if crisp {
				sharpen(cov)
			}
			blendColor(dst.Pix[dst.PixOffset(x, y):], s, cov)
		})
		return
	}
	g, _ := sh.(*gradientShader)
	uniform := k == 255 && g != nil && g.vertical()
	p.z.fillRows(ls, area, rect, evenOdd, func(x, y int, cov []uint8) {
		if crisp {
			sharpen(cov)
		}
		if uniform {
			var q [4]uint8
			g.colors(x, y, q[:])
			if q[3] != 0 {
				blendColor(dst.Pix[dst.PixOffset(x, y):], color.RGBA{q[0], q[1], q[2], q[3]}, cov)
			}
			return
		}
		if cap(p.span) < 4*len(cov) {
			p.span = make([]uint8, 4*len(cov))
		}
		s := p.span[:4*len(cov)]
		sh.colors(x, y, s)
		blendSpan(dst.Pix[dst.PixOffset(x, y):], s, cov, k)
	})
}

// sharpen rounds coverages to all or none (shape-rendering: crispEdges).
func sharpen(cov []uint8) {
	for i, c := range cov {
		if c >= 128 {
			cov[i] = 255
		} else {
			cov[i] = 0
		}
	}
}

func premulRound(c color.NRGBA) color.RGBA {
	a := uint32(c.A)
	return color.RGBA{uint8(div255(uint32(c.R) * a)), uint8(div255(uint32(c.G) * a)), uint8(div255(uint32(c.B) * a)), c.A}
}

// blendColor draws a premultiplied color over pixels where it covers them.
func blendColor(d []uint8, s color.RGBA, cov []uint8) {
	r, g, b, a := uint32(s.R), uint32(s.G), uint32(s.B), uint32(s.A)
	for i, c := range cov {
		if c == 0 {
			continue
		}
		q := d[4*i : 4*i+4 : 4*i+4]
		if c == 255 {
			if a == 255 {
				q[0], q[1], q[2], q[3] = s.R, s.G, s.B, 255
				continue
			}
			k := 255 - a
			q[0] = uint8(r + div255(uint32(q[0])*k))
			q[1] = uint8(g + div255(uint32(q[1])*k))
			q[2] = uint8(b + div255(uint32(q[2])*k))
			q[3] = uint8(a + div255(uint32(q[3])*k))
			continue
		}
		v := uint32(c)
		sa := div255(a * v)
		k := 255 - sa
		q[0] = uint8(div255(r*v) + div255(uint32(q[0])*k))
		q[1] = uint8(div255(g*v) + div255(uint32(q[1])*k))
		q[2] = uint8(div255(b*v) + div255(uint32(q[2])*k))
		q[3] = uint8(sa + div255(uint32(q[3])*k))
	}
}

// blendSpan draws premultiplied colors over pixels where they cover them,
// at an opacity (of 255).
func blendSpan(d, s, cov []uint8, alpha uint32) {
	for i, c := range cov {
		if c == 0 {
			continue
		}
		v := uint32(c)
		if alpha != 255 {
			v = div255(v * alpha)
		}
		q, o := d[4*i:4*i+4:4*i+4], s[4*i:4*i+4:4*i+4]
		if v == 255 && o[3] == 255 {
			copy(q, o)
			continue
		}
		sa := div255(uint32(o[3]) * v)
		k := 255 - sa
		q[0] = uint8(min(div255(uint32(o[0])*v)+div255(uint32(q[0])*k), 255))
		q[1] = uint8(min(div255(uint32(o[1])*v)+div255(uint32(q[1])*k), 255))
		q[2] = uint8(min(div255(uint32(o[2])*v)+div255(uint32(q[2])*k), 255))
		q[3] = uint8(sa + div255(uint32(q[3])*k))
	}
}

// gradientShader gives a gradient's colors: between its stops not
// premultiplied (as Blink's SVG gradients, unlike CSS ones).
type gradientShader struct {
	inv    svgMatrix // pixels to the gradient's space
	spread uint8
	radial bool
	pos    []float64
	c      [][4]float64
	opaque bool
	// of a linear gradient the start and the direction over its length
	// squared; of a radial one the focal circle, and the way to the other
	x0, y0, dx, dy, r0, dr, a float64
	last                      int
}

func (g *svgGradient) shader(s *gradientShader, box frect, has bool, m svgMatrix) svgShader {
	if g.inBox {
		if !has || box.w() <= 0 || box.h() <= 0 {
			return nil
		}
		m = m.mul(ofBox(box))
	}
	inv, ok := m.mul(g.m).inverse()
	if !ok {
		return nil
	}
	*s = gradientShader{inv: inv, spread: g.spread, radial: g.radial, opaque: true, pos: s.pos[:0], c: s.c[:0]}
	for _, st := range g.stops {
		s.pos = append(s.pos, st.Pos)
		s.c = append(s.c, [4]float64{float64(st.Color.R), float64(st.Color.G), float64(st.Color.B), float64(st.Color.A) / 255})
		s.opaque = s.opaque && st.Color.A == 255
	}
	if !g.radial {
		dx, dy := g.at[2]-g.at[0], g.at[3]-g.at[1]
		l := dx*dx + dy*dy
		s.x0, s.y0, s.dx, s.dy = g.at[0], g.at[1], dx/l, dy/l
		return s
	}
	cx, cy, r, fx, fy, fr := g.at[0], g.at[1], g.at[2], g.at[3], g.at[4], g.at[5]
	s.x0, s.y0, s.r0 = fx, fy, fr
	s.dx, s.dy, s.dr = cx-fx, cy-fy, r-fr
	s.a = s.dx*s.dx + s.dy*s.dy - s.dr*s.dr
	return s
}

// at returns how far along the gradient a point is, false for nowhere.
func (s *gradientShader) at(x, y float64) (float64, bool) {
	x, y = x-s.x0, y-s.y0
	if !s.radial {
		return x*s.dx + y*s.dy, true
	}
	if s.dx == 0 && s.dy == 0 {
		if s.dr == 0 {
			return 0, false
		}
		return (math.Hypot(x, y) - s.r0) / s.dr, true
	}
	// the largest t whose circle, between the two, has the point on it
	b := x*s.dx + y*s.dy + s.r0*s.dr
	c := x*x + y*y - s.r0*s.r0
	if math.Abs(s.a) < 1e-9*s.dr*s.dr {
		if b == 0 {
			return 0, false
		}
		t := c / (2 * b)
		return t, s.r0+t*s.dr >= 0
	}
	d := b*b - s.a*c
	if d < 0 {
		return 0, false
	}
	d = math.Sqrt(d)
	t0, t1 := (b+d)/s.a, (b-d)/s.a
	if t0 < t1 {
		t0, t1 = t1, t0
	}
	if s.r0+t0*s.dr >= 0 {
		return t0, true
	}
	return t1, s.r0+t1*s.dr >= 0
}

// A vertical linear gradient needs one sample per device row. Check
// the two terms separately so a nearly vertical ramp can't qualify
// through cancellation, especially near a hard stop.
func (s *gradientShader) vertical() bool {
	return !s.radial && (s.dx == 0 || s.inv[0] == 0) && (s.dy == 0 || s.inv[1] == 0)
}

func (s *gradientShader) colors(px, py int, out []uint8) {
	x, y := s.inv.apply(float64(px)+.5, float64(py)+.5)
	// An opaque linear gradient with just its two endpoint colors
	// needs neither a stop search nor alpha interpolation. Step x and y
	// as in the general case to preserve rounding at pixel centers.
	if !s.radial && s.opaque && s.spread == spreadPad && len(s.pos) == 2 && s.pos[0] == 0 && s.pos[1] == 1 {
		a, b := s.c[0], s.c[1]
		dr, dg, db := b[0]-a[0], b[1]-a[1], b[2]-a[2]
		for i := 0; i < len(out); i += 4 {
			t := (x-s.x0)*s.dx + (y-s.y0)*s.dy
			t = max(0, min(1, t))
			x, y = x+s.inv[0], y+s.inv[1]
			q := out[i : i+4]
			q[0], q[1], q[2], q[3] = uint8(a[0]+dr*t+.5), uint8(a[1]+dg*t+.5), uint8(a[2]+db*t+.5), 255
		}
		return
	}
	for i := 0; i < len(out); i += 4 {
		t, ok := s.at(x, y)
		x, y = x+s.inv[0], y+s.inv[1]
		q := out[i : i+4 : i+4]
		if !ok {
			q[0], q[1], q[2], q[3] = 0, 0, 0, 0
			continue
		}
		switch s.spread {
		case spreadRepeat:
			t -= math.Floor(t)
		case spreadReflect:
			if t = math.Abs(math.Mod(t, 2)); t > 1 {
				t = 2 - t
			}
		}
		k, n := s.last, len(s.pos)
		for k > 0 && t < s.pos[k] {
			k--
		}
		for k+1 < n && t >= s.pos[k+1] {
			k++
		}
		s.last = k
		c := s.c[k]
		if k+1 < n && t > s.pos[k] {
			f := (t - s.pos[k]) / (s.pos[k+1] - s.pos[k])
			e := &s.c[k+1]
			for j := range c {
				c[j] += (e[j] - c[j]) * f
			}
		}
		a := c[3]
		if s.opaque {
			a = 1
		}
		q[0], q[1], q[2], q[3] = uint8(c[0]*a+.5), uint8(c[1]*a+.5), uint8(c[2]*a+.5), uint8(a*255+.5)
	}
}

// imageShader gives the colors of an image, between its pixels.
type imageShader struct {
	img     *image.RGBA
	inv     svgMatrix // pixels to those of the image
	repeat  bool
	nearest bool
}

func (s *imageShader) colors(px, py int, out []uint8) {
	b := s.img.Rect
	w, h := b.Dx(), b.Dy()
	x, y := s.inv.apply(float64(px)+.5, float64(py)+.5)
	wrap := func(v, n int) int {
		if s.repeat {
			if v %= n; v < 0 {
				v += n
			}
			return v
		}
		return min(max(v, 0), n-1)
	}
	at := func(x, y int) []uint8 {
		i := (wrap(y, h))*s.img.Stride + 4*wrap(x, w)
		return s.img.Pix[i : i+4 : i+4]
	}
	for i := 0; i < len(out); i += 4 {
		q := out[i : i+4 : i+4]
		if s.nearest {
			copy(q, at(int(math.Floor(x)), int(math.Floor(y))))
		} else {
			u, v := x-.5, y-.5
			fx, fy := math.Floor(u), math.Floor(v)
			tx, ty := uint32((u-fx)*256+.5), uint32((v-fy)*256+.5)
			x0, y0 := int(fx), int(fy)
			if tx == 0 && ty == 0 {
				copy(q, at(x0, y0))
			} else {
				a, b, c, d := at(x0, y0), at(x0+1, y0), at(x0, y0+1), at(x0+1, y0+1)
				for j := range q {
					q[j] = uint8(((uint32(a[j])*(256-tx)+uint32(b[j])*tx)*(256-ty) + (uint32(c[j])*(256-tx)+uint32(d[j])*tx)*ty + 1<<15) >> 16)
				}
			}
		}
		x, y = x+s.inv[0], y+s.inv[1]
	}
}

// tiles returns the shader of a pattern: its tile, painted at the size it
// shows, repeated.
func (p *svgPainter) tiles(t *svgPattern, box frect, has bool, m svgMatrix) svgShader {
	r := frect{t.rect[0], t.rect[1], t.rect[0] + t.rect[2], t.rect[1] + t.rect[3]}
	if t.inBox || t.contentInBox && t.view == nil {
		if !has || box.w() <= 0 || box.h() <= 0 {
			return nil
		}
	}
	if t.inBox {
		r = ofBox(box).box(r)
		r = frect{r.x0, r.y0, r.x0 + t.rect[2]*box.w(), r.y0 + t.rect[3]*box.h()}
	}
	pm := m.mul(t.m).mul(svgMatrix{1, 0, 0, 1, r.x0, r.y0})
	sx, sy := pm.scales()
	const most = 4096
	w, h := math.Ceil(r.w()*sx-1e-6), math.Ceil(r.h()*sy-1e-6)
	if !(w >= 1) || !(h >= 1) {
		return nil
	}
	w, h = min(w, most), min(h, most)
	kx, ky := w/r.w(), h/r.h()
	inv, ok := pm.mul(svgMatrix{1 / kx, 0, 0, 1 / ky, 0, 0}).inverse()
	if !ok {
		return nil
	}
	cm := svgMatrix{kx, 0, 0, ky, 0, 0}
	switch {
	case t.view != nil:
		cm = cm.mul(aspectMatrix(t.aspect, *t.view, r.w(), r.h()))
	case t.contentInBox:
		cm = cm.mul(svgMatrix{box.w(), 0, 0, box.h(), 0, 0})
	}
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	z, span, outer := p.z, p.span, p.fillLines // in use by the shape that has the pattern
	p.z, p.span, p.fillLines = coverage{}, nil, lines{}
	for _, k := range t.kids {
		p.node(img, k, cm)
	}
	p.z, p.span, p.fillLines = z, span, outer
	return &imageShader{img: img, inv: inv, repeat: true}
}

// image paints an image scaled into its box.
func (p *svgPainter) image(dst *image.RGBA, n *svgNode, m svgMatrix, alpha float64) {
	sx, sy := m.scales()
	r := n.imgBox
	w, h := max(1, math.Round(r.w()*sx)), max(1, math.Round(r.h()*sy))
	if !(w*h < maxRaster) {
		return
	}
	area := m.box(r).out().Intersect(dst.Rect)
	if area.Empty() {
		return
	}
	var im *image.RGBA
	b := n.img.Bounds()
	switch sv, ok := n.img.(*SVG); {
	case ok:
		im = sv.RenderAt(int(w), int(h), r.w(), r.h())
	case w < float64(b.Dx()) || h < float64(b.Dy()):
		im = downscale(n.img, min(int(w), b.Dx()), min(int(h), b.Dy()))
	default:
		if im, ok = n.img.(*image.RGBA); !ok {
			im = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(im, im.Rect, n.img, b.Min, draw.Src)
		}
	}
	b = im.Bounds()
	im = &image.RGBA{Pix: im.Pix[im.PixOffset(b.Min.X, b.Min.Y):], Stride: im.Stride, Rect: image.Rect(0, 0, b.Dx(), b.Dy())}
	inv, ok := m.mul(svgMatrix{r.w() / float64(b.Dx()), 0, 0, r.h() / float64(b.Dy()), r.x0, r.y0}).inverse()
	if !ok {
		return
	}
	sh := &imageShader{img: im, inv: inv, nearest: n.pixel}
	var pa pen
	pa.svgRect(r.x0, r.y0, r.w(), r.h(), 0, 0)
	k := uint32(math.Round(alpha * 255))
	p.z.reset(area)
	p.z.add(pa.lines(m, 1, 0))
	p.z.rows(false, func(x, y int, cov []uint8) {
		if cap(p.span) < 4*len(cov) {
			p.span = make([]uint8, 4*len(cov))
		}
		s := p.span[:4*len(cov)]
		sh.colors(x, y, s)
		blendSpan(dst.Pix[dst.PixOffset(x, y):], s, cov, k)
	})
}

// maxRaster bounds how many pixels an image is rendered with.
const maxRaster = 8192 * 8192

// matrix returns what maps the space of a clip path's content to pixels:
// that of the element n it clips, or its box; false for an empty box.
func (c *svgClip) matrix(n *svgNode, m svgMatrix) (svgMatrix, bool) {
	if c.inBox {
		b, ok := n.bounds()
		if !ok {
			return m, false
		}
		m = m.mul(ofBox(b))
	}
	return m.mul(c.m), true
}

// rect returns the rectangle a clip path is, in pixels, if it is one.
func (c *svgClip) rect(n *svgNode, m svgMatrix) (frect, bool) {
	if c.shape != nil || c.clip != nil || len(c.kids) != 1 {
		return frect{}, false
	}
	k := c.kids[0]
	if k.path == nil || k.fx != nil || k.look.fill.none() || k.src.Data != "rect" || len(k.path.ops) != 5 {
		return frect{}, false
	}
	m, ok := c.matrix(n, m)
	if !ok {
		return frect{}, true
	}
	if m = m.mul(k.m); !m.upright() {
		return frect{}, false
	}
	r, _ := k.bounds()
	return m.box(r), true
}

// clipMask returns the coverage of the clip path of n in area.
func (p *svgPainter) clipMask(c *svgClip, n *svgNode, m svgMatrix, area image.Rectangle) *image.Alpha {
	if c.shape != nil {
		r := c.view
		switch c.ref {
		case "fill-box", "content-box", "padding-box":
			r, _ = n.bounds()
		case "view-box":
		default:
			r, _ = n.strokeBounds()
		}
		z := c.zoom
		g := c.shape.In(layout.Rect{X: r.x0 * z, Y: r.y0 * z, W: r.w() * z, H: r.h() * z})
		pa := shapePath(&g)
		return p.maskOf(&pa, m.mul(svgMatrix{1 / z, 0, 0, 1 / z, 0, 0}), g.EvenOdd, area)
	}
	out := takeMask(area)
	if cm, ok := c.matrix(n, m); !ok {
	} else if len(c.kids) == 1 && c.kids[0].plain() {
		k := c.kids[0]
		p.fillLines = k.path.flatten(p.fillLines, cm.mul(k.m), svgTolerance, 0)
		if r, ok := p.fillLines.extent(); ok {
			bounds := r.out()
			p.z.fillRows(p.fillLines, bounds.Intersect(area), p.fillLines.pixelRect(r, bounds), k.look.evenOdd, func(x, y int, cov []uint8) {
				if k.look.crisp {
					sharpen(cov)
				}
				copy(out.Pix[out.PixOffset(x, y):], cov)
			})
		}
	} else {
		l := takeLayer(area)
		for _, k := range c.kids {
			p.node(l, k, cm)
		}
		for i := range out.Pix {
			out.Pix[i] = l.Pix[4*i+3]
		}
		giveLayer(l)
	}
	if c.clip != nil {
		out = both(out, p.clipMask(c.clip, n, m, area))
	}
	return out
}

// mask returns the coverage of a mask of n in area.
func (p *svgPainter) mask(k *svgMask, n *svgNode, m svgMatrix, area image.Rectangle) *image.Alpha {
	out := takeMask(area)
	box, ok := n.bounds()
	if !ok && (k.inBox || k.contentInBox) {
		return out
	}
	r := frect{k.rect[0], k.rect[1], k.rect[0] + k.rect[2], k.rect[1] + k.rect[3]}
	if k.inBox {
		r = ofBox(box).box(r)
	}
	if r.empty() {
		return out
	}
	d := area.Intersect(m.box(r).out())
	if d.Empty() {
		return out
	}
	cm := m
	if k.contentInBox {
		cm = m.mul(ofBox(box))
	}
	l := takeLayer(d)
	defer giveLayer(l)
	c := svgNode{m: svgIdentity, view: &r, kids: []*svgNode{{m: svgIdentity, kids: k.kids}}}
	if k.contentInBox {
		c.kids[0].m = ofBox(box)
		cm = m
	}
	p.content(l, &c, cm, 1)
	for y := d.Min.Y; y < d.Max.Y; y++ {
		s := l.Pix[l.PixOffset(d.Min.X, y):][:4*d.Dx()]
		o := out.Pix[out.PixOffset(d.Min.X, y):][:d.Dx()]
		for x := range o {
			q := s[4*x : 4*x+4 : 4*x+4]
			switch {
			case q[3] == 0:
			case k.alpha:
				o[x] = q[3]
			case k.linear:
				a := float64(q[3])
				v := .2125*linearOf(float64(q[0])/a) + .7154*linearOf(float64(q[1])/a) + .0721*linearOf(float64(q[2])/a)
				o[x] = uint8(min(v*a+.5, 255))
			default:
				o[x] = uint8((uint32(q[0])*13927 + uint32(q[1])*46885 + uint32(q[2])*4725 + 1<<15) >> 16)
			}
		}
	}
	return out
}

// linearOf returns the linear light of an sRGB value.
func linearOf(v float64) float64 {
	if v <= .04045 {
		return v / 12.92
	}
	return math.Pow((v+.055)/1.055, 2.4)
}
