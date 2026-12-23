package paint

import (
	"image"
	"image/color"
	"math"
	"slices"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// Text decorations, as Blink's TextDecorationInfo and TextDecorationOffset
// place them: a line is a tenth of an em thick, starts half of that below
// the baseline (or where text-underline-offset says) and leaves out the
// parts of the glyphs that cross it. Its thickness and place are those of
// the box that has the decoration, for all the text in it.

// maxInkGap is the most a line keeps away from the glyphs crossing it.
const maxInkGap = 13

// decoration is a text decoration with the metrics of its box.
type decoration struct {
	*layout.TextDecoration
	base   float64 // device position of the box's baseline
	ascent float64
	thick  float64
	st     *layout.Style // of the box
	font   *font.Font
	size   float64
}

// decoratingBox returns the style and the baseline, on the line of text
// fragment fr of b, of the box that has the i-th decoration of b's style:
// an inline box, or for a block's the line itself.
func decoratingBox(b *layout.Box, fr *layout.Frag, i int) (*layout.Style, float64) {
	st, base := b.Style, fr.Baseline
	c := b.Parent
	for ; c != nil && c.IsInline(); c = c.Parent {
		if len(c.Style.Decorations) <= i {
			return st, base
		}
		for j := range c.Frags {
			if c.Frags[j].Line == fr.Line {
				st, base = c.Style, c.Frags[j].Baseline
				break
			}
		}
	}
	if c == nil || fr.Line >= len(c.Lines) {
		return st, base
	}
	a := c
	for a.Node == nil && a.Parent != nil {
		a = a.Parent // (an anonymous box has none of its own)
	}
	if len(a.Style.Decorations) <= i {
		return st, base
	}
	return c.Style, c.Lines[fr.Line].Baseline
}

// decoration returns the i-th decoration of the text of fragment fr.
func (p *painter) decoration(b *layout.Box, fr *layout.Frag, i int) decoration {
	st, base := decoratingBox(b, fr, i)
	d := decoration{TextDecoration: &b.Style.Decorations[i], st: st, size: st.FontSize * p.s}
	d.font, _ = st.Font()
	d.ascent = d.font.Metrics(d.size).Ascent
	if fr.Vertical {
		d.base = p.fx(b, base)
	} else {
		d.base = p.fy(b, base)
	}
	d.thick = d.size / 10
	switch d.Thickness {
	case layout.DecoAuto:
	case layout.DecoFromFont:
		if _, t := d.font.Underline(d.size); t > 0 {
			d.thick = t
		}
	default:
		d.thick = math.Floor(d.Thickness*p.s + 0.5)
	}
	d.thick = math.Max(1, d.thick)
	return d
}

// under returns how far below the baseline the underline starts.
func (d *decoration) under(scale float64) float64 {
	off := d.Offset * scale
	switch d.st.UnderlinePos {
	case layout.UnderlineFromFont:
		if pos, t := d.font.Underline(d.size); t > 0 {
			return pos + off
		}
	case layout.UnderlineUnder:
		return math.Floor(d.font.Descent(d.size)+off) + 1
	}
	off = math.Floor(off + 0.5)
	if d.OffsetAuto {
		off += math.Max(1, math.Ceil(d.thick/2))
	}
	return off
}

// decorate draws the lines of a horizontal text fragment whose text starts
// at device x and is w wide: those over the text (through), or under it.
// ink calls its argument's glyph function for every glyph of the text;
// over is the color of all, if any (a selection's, a shadow's).
func (p *painter) decorate(dst *image.RGBA, b *layout.Box, fr *layout.Frag, x, dy, w float64, through bool, over *color.NRGBA, ink func()) {
	for i := range b.Style.Decorations {
		lines := b.Style.Decorations[i].Lines & layout.DecoLineThrough
		if !through {
			lines = b.Style.Decorations[i].Lines &^ layout.DecoLineThrough
		}
		if lines == 0 {
			continue
		}
		d := p.decoration(b, fr, i)
		c := p.col(d.Color)
		if over != nil {
			c = *over
		}
		line := func(top, second, wave float64, skip bool) {
			l := decoLine{style: d.Style, from: x, to: x + w, at: top, th: d.thick, second: second, wave: wave}
			if skip && !b.Style.InkOverlap && ink != nil {
				a, z := l.extent()
				p.ink = &inkGaps{from: a, to: z, dy: dy}
				ink()
				l.gaps = p.ink.gaps
				p.ink = nil
			}
			l.at += dy
			p.decoLine(dst, &l, c)
		}
		gap := d.thick + 1
		if lines&layout.DecoUnderline != 0 {
			line(d.base+d.under(p.s), gap, gap, true)
		}
		if lines&layout.DecoOverline != 0 {
			line(d.base-d.ascent-math.Floor(d.thick), -gap, -gap, true)
		}
		if lines&layout.DecoLineThrough != 0 {
			line(d.base-d.ascent+2*d.ascent/3-d.thick/2, math.Floor(gap), 0, false)
		}
	}
}

// decorateVertical draws the lines of a vertical text fragment (device
// rectangle x, y, w, h): along it, the underline on the line's under side,
// the left (the right in sideways-lr, and in Japanese and Korean,
// UnderlineRight), the overline on the other.
func (p *painter) decorateVertical(dst *image.RGBA, b *layout.Box, fr *layout.Frag, x, y, w, h float64, over *color.NRGBA) {
	st := b.Style
	for i := range st.Decorations {
		d := p.decoration(b, fr, i)
		c := p.col(d.Color)
		if over != nil {
			c = *over
		}
		th := math.Floor(d.thick)
		line := func(left, second, wave float64) {
			p.decoLine(dst, &decoLine{style: d.Style, vertical: true, from: y, to: y + h, at: left, th: d.thick, second: second, wave: wave}, c)
		}
		under, over, out := x, x+w-th, -(d.thick + 1)
		if st.WritingMode == layout.SidewaysLR || st.UnderlineRight {
			under, over, out = over, under, -out
		}
		if d.Lines&layout.DecoUnderline != 0 {
			line(under, out, out)
		}
		if d.Lines&layout.DecoOverline != 0 {
			line(over, -out, -out)
		}
		if d.Lines&layout.DecoLineThrough != 0 {
			line(x+w/2-d.thick/2, math.Floor(d.thick+1), 0)
		}
	}
}

// decoLine is a decoration line along text from from to to (device px).
type decoLine struct {
	style    layout.DecoStyle
	vertical bool
	from, to float64
	at       float64 // where it starts across the text
	th       float64
	second   float64 // the distance of a double line's second
	wave     float64 // the distance of a wavy line's axis
	gaps     [][2]float64
}

// extent returns the stripe the line covers across the text.
func (l *decoLine) extent() (from, to float64) {
	switch l.style {
	case layout.DecoDouble:
		return min(l.at, l.at+l.second), max(l.at, l.at+l.second) + l.th
	case layout.DecoWavy:
		r := waveHeight(l.th)
		return l.at + l.wave + math.Floor(0.5-r), l.at + l.wave + math.Ceil(0.5+r)
	}
	return l.at, l.at + l.th
}

// rect returns the rectangle from a0 to a1 along the text and from v0 to v1
// across it.
func (l *decoLine) rect(a0, a1, v0, v1 float64) frect {
	if l.vertical {
		return frect{v0, a0, v1, a1}
	}
	return frect{a0, v0, a1, v1}
}

// decoLine draws a decoration line but for its gaps.
func (p *painter) decoLine(dst *image.RGBA, l *decoLine, c color.NRGBA) {
	if c.A == 0 || l.to <= l.from {
		return
	}
	draw := func(dst *image.RGBA, c color.NRGBA) {
		top := math.Floor(l.at + 0.5)
		th := math.Max(1, math.Floor(l.th))
		switch l.style {
		case layout.DecoSolid:
			fillStripe(dst, l.rect(l.from, l.to, top, top+th), c)
		case layout.DecoDouble:
			fillStripe(dst, l.rect(l.from, l.to, top, top+th), c)
			top = math.Floor(l.at + l.second + 0.5)
			fillStripe(dst, l.rect(l.from, l.to, top, top+th), c)
		case layout.DecoDotted, layout.DecoDashed:
			var pa path
			l.dashed(&pa)
			p.fillPath(dst, &pa, c)
		case layout.DecoWavy:
			var pa path
			l.wavy(&pa)
			p.fillPath(dst, &pa, c)
		}
	}
	if len(l.gaps) == 0 && l.style != layout.DecoWavy {
		draw(dst, c)
		return
	}
	// a wavy line's pixels at the ends are cut through (the paths of the
	// others end there)
	first, last := l.from, l.to
	if l.style != layout.DecoWavy {
		first, last = math.Floor(first), math.Ceil(last)
	}
	var keep func(from, to int)
	keep = func(from, to int) {
		if from >= to {
			return
		}
		c := c
		if cover := min(float64(to), last) - max(float64(from), first); cover < float64(to-from) {
			if to-from > 1 {
				keep(from, from+1)
				keep(from+1, to-1)
				keep(to-1, to)
				return
			}
			c.A = uint8(float64(c.A)*max(0, cover) + 0.5)
		}
		r := image.Rect(from, dst.Rect.Min.Y, to, dst.Rect.Max.Y)
		if l.vertical {
			r = image.Rect(dst.Rect.Min.X, from, dst.Rect.Max.X, to)
		}
		if r = r.Intersect(dst.Rect); !r.Empty() {
			draw(dst.SubImage(r).(*image.RGBA), c)
		}
	}
	slices.SortFunc(l.gaps, func(a, b [2]float64) int { return int(math.Copysign(1, a[0]-b[0])) })
	at, end := int(math.Floor(l.from)), int(math.Ceil(l.to))
	pad := min(l.th, maxInkGap)
	for _, g := range l.gaps {
		from, to := int(math.Floor(g[0]-pad+0.5)), int(math.Floor(g[1]+pad+0.5))
		if from > at {
			keep(at, min(from, end))
		}
		at = max(at, to)
	}
	if at < end {
		keep(at, end)
	}
}

// fillStripe fills a rectangle on whole pixels across and with antialiased
// ends.
func fillStripe(dst *image.RGBA, r frect, c color.NRGBA) {
	in := image.Rect(int(math.Ceil(r.x0)), int(math.Ceil(r.y0)), int(math.Floor(r.x1)), int(math.Floor(r.y1)))
	out := image.Rect(int(math.Floor(r.x0)), int(math.Floor(r.y0)), int(math.Ceil(r.x1)), int(math.Ceil(r.y1)))
	if in == out {
		fillRect(dst, in, c)
		return
	}
	part := func(r image.Rectangle, cover float64) {
		c := c
		c.A = uint8(float64(c.A)*cover + 0.5)
		fillRect(dst, r, c)
	}
	if out.Min.X != in.Min.X || out.Max.X != in.Max.X {
		if in.Max.X < in.Min.X { // within a pixel
			part(out, r.x1-r.x0)
			return
		}
		fillRect(dst, in, c)
		part(image.Rect(out.Min.X, out.Min.Y, in.Min.X, out.Max.Y), float64(in.Min.X)-r.x0)
		part(image.Rect(in.Max.X, out.Min.Y, out.Max.X, out.Max.Y), r.x1-float64(in.Max.X))
		return
	}
	if in.Max.Y < in.Min.Y {
		part(out, r.y1-r.y0)
		return
	}
	fillRect(dst, in, c)
	part(image.Rect(out.Min.X, out.Min.Y, out.Max.X, in.Min.Y), float64(in.Min.Y)-r.y0)
	part(image.Rect(out.Min.X, in.Max.Y, out.Max.X, out.Max.Y), r.y1-float64(in.Max.Y))
}

// A wave of a wavy line is a Bézier curve whose two control points are
// half a wave from its ends, about three times the line's thickness from
// its axis (WavyPath in Blink's text_decoration_info.cc).
func waveShape(th float64) (control, step float64) {
	return 0.5 + math.Floor(3*th+1), 0.5 + math.Floor(2*th+1)
}

// waveHeight is how far a wavy line th thick reaches from its axis.
func waveHeight(th float64) float64 {
	d, _ := waveShape(th)
	return d*math.Sqrt(3)/6 + th/2
}

// dashed adds the line's dashes or dots, as long as whole pixels of its
// thickness say (dashes); square dots follow each other from the start.
func (l *decoLine) dashed(pa *path) {
	th := math.Max(1, math.Floor(l.th+0.5))
	mid := math.Floor(l.at + math.Max(l.th/2, 0.5))
	if math.Mod(th, 2) == 1 {
		mid += 0.5
	}
	from, to := math.Floor(l.from), math.Floor(l.to)
	dash := func(a, b float64) { pa.roundRect(l.rect(a, b, mid-l.th/2, mid+l.th/2), radii{}, false) }
	dotted := l.style == layout.DecoDotted
	if dotted && th <= 3 {
		for at := from; at < to; at += 2 * th {
			dash(at, min(at+th, to))
		}
		return
	}
	dashes(to-from, th, dotted, 0, to-from, func(a, b float64) {
		if a == b {
			pa.ellipse(l.rect(from+a-l.th/2, from+a+l.th/2, mid-l.th/2, mid+l.th/2), false)
			return
		}
		dash(from+a, from+b)
	})
}

// wavy adds the outline of the line's waves.
func (l *decoLine) wavy(pa *path) {
	d, step := waveShape(l.th)
	axis := math.Floor(l.at+l.wave+0.5) + 0.5
	at := func(t float64) (x, y, dx, dy float64) {
		u := 1 - t
		x = 3*t*u*step + 2*t*t*t*step
		y = 3 * t * u * (u - t) * d
		dx = 3*step*(u*u-t*t) + 6*t*t*step
		dy = 3 * d * (1 - 6*t + 6*t*t)
		return
	}
	pt := func(x, y float64) {
		if l.vertical {
			x, y = y, x
		}
		if len(pa.ops) == 0 {
			pa.moveTo(x, y)
		} else {
			pa.lineTo(x, y)
		}
	}
	const parts = 16
	first := l.from - 2*step
	n := int(math.Ceil((l.to-first)/(2*step))) * parts
	side := func(i int, off float64) {
		x, y, dx, dy := at(float64(i%parts) / parts)
		h := math.Hypot(dx, dy)
		pt(first+float64(i/parts)*2*step+x-dy/h*off, axis+y+dx/h*off)
	}
	for i := 0; i <= n; i++ {
		side(i, l.th/2)
	}
	for i := n; i >= 0; i-- {
		side(i, -l.th/2)
	}
	pa.close()
}

// inkGaps collects where the glyphs of a text cross a stripe along it, in
// place of drawing them.
type inkGaps struct {
	from, to float64 // the stripe (device y)
	dy       float64 // how far the text is moved from where it is measured
	whole    bool    // the character's glyphs don't interrupt lines (CJK)
	gaps     [][2]float64
}

// add adds the part of the stripe glyph g covers with its pen at device
// (x, y): one stretch from its leftmost to its rightmost crossing, as
// Skia's SkTextBlob::getIntercepts has it.
func (k *inkGaps) add(g font.Glyph, x, y, size float64, obl bool) {
	if k.whole || g.Font.IsColor() && g.Font.HasColorGlyph(g.ID) {
		return
	}
	upem := g.Font.UnitsPerEm()
	if upem <= 0 {
		return
	}
	s := size / upem
	from, to := (k.from+k.dy-y)/s, (k.to+k.dy-y)/s
	x0, x1 := math.Inf(1), math.Inf(-1)
	hit := func(x float64) { x0, x1 = min(x0, x), max(x1, x) }
	var last [2]float64
	for _, seg := range g.Font.Outline(g.ID) {
		n := 1
		switch seg.Op {
		case font.QuadTo:
			n = 2
		case font.CubicTo:
			n = 3
		}
		var pts [4][2]float64
		pts[0] = last
		for i := range n {
			px, py := float64(seg.P[i][0]), float64(seg.P[i][1])
			if obl {
				px -= py * obliqueSlant
			}
			pts[i+1] = [2]float64{px, py}
		}
		last = pts[n]
		if seg.Op == font.MoveTo {
			continue
		}
		above, below := true, true
		for _, q := range pts[:n+1] {
			above = above && q[1] <= from
			below = below && q[1] >= to
			if from < q[1] && q[1] < to {
				hit(q[0])
			}
		}
		if above || below {
			continue
		}
		for _, at := range [2]float64{from, to} {
			crossings(pts[:n+1], at, hit)
		}
	}
	if x0 <= x1 {
		k.gaps = append(k.gaps, [2]float64{x + x0*s, x + x1*s})
	}
}

// crossings calls hit with the x of the points where a line or Bézier
// curve is at y.
func crossings(p [][2]float64, y float64, hit func(x float64)) {
	eval := func(t float64, k int) float64 {
		var q [4]float64
		for i := range p {
			q[i] = p[i][k]
		}
		for n := len(p) - 1; n > 0; n-- {
			for i := range n {
				q[i] += (q[i+1] - q[i]) * t
			}
		}
		return q[0]
	}
	if len(p) == 2 {
		if t := (y - p[0][1]) / (p[1][1] - p[0][1]); t >= 0 && t < 1 {
			hit(eval(t, 0))
		}
		return
	}
	if len(p) == 3 {
		a, b, c := p[0][1]-2*p[1][1]+p[2][1], 2*(p[1][1]-p[0][1]), p[0][1]-y
		ts := [2]float64{-1, -1}
		if math.Abs(a) < 1e-9 {
			ts[0] = -c / b
		} else if q := b*b - 4*a*c; q >= 0 {
			q = math.Sqrt(q)
			ts = [2]float64{(-b - q) / (2 * a), (-b + q) / (2 * a)}
		}
		for _, t := range ts {
			if t >= 0 && t < 1 {
				hit(eval(t, 0))
			}
		}
		return
	}
	// a cubic curve: by halves
	const parts = 8
	prev := eval(0, 1) - y
	for i := 1; i <= parts; i++ {
		t0, t1 := float64(i-1)/parts, float64(i)/parts
		cur := eval(t1, 1) - y
		if (prev < 0) != (cur < 0) {
			lo, hi := t0, t1
			for range 20 {
				m := (lo + hi) / 2
				if (eval(m, 1)-y < 0) == (prev < 0) {
					lo = m
				} else {
					hi = m
				}
			}
			hit(eval(lo, 0))
		}
		prev = cur
	}
}
