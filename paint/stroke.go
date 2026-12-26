package paint

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/font/sfnt"

	"github.com/adrianliechti/scout/layout"
)

// strokeStyle is how a path is stroked.
type strokeStyle struct {
	width     float64
	join, cap uint8
	miter     float64 // the miter limit
	dash      []float64
	offset    float64 // into the dashes
	// scale is how many device pixels a unit of the path is (0: one), for
	// how finely round joins and caps are drawn.
	scale float64
}

const (
	joinMiter uint8 = iota
	joinRound
	joinBevel
)

const (
	capButt uint8 = iota
	capRound
	capSquare
)

// stroked returns the outline of the stroke of lines, to fill by the nonzero
// rule: all its parts wind the same way.
func (p lines) stroked(s strokeStyle) lines {
	if s.scale <= 0 {
		s.scale = 1
	}
	p = p.dashed(&s)
	var out lines
	if s.width <= 0 {
		return out
	}
	points := 0
	for _, sub := range p.subs {
		pts := distinct(sub.pts)
		if sub.closed && len(pts) > 1 && samePoint(pts[0], pts[len(pts)-1]) {
			pts = pts[:len(pts)-1]
		}
		if len(sub.pts) > 1 {
			i := len(out.subs)
			s.outline(&out, pts, sub.closed)
			for _, side := range out.subs[i:] {
				points += len(side.pts)
			}
			if points > maxPathPoints*2 {
				return lines{}
			}
		}
	}
	return out
}

// dashed returns the dashes of the lines, or them if they are solid.
func (p lines) dashed(s *strokeStyle) lines {
	dashes := s.dashes()
	if dashes == nil {
		return p
	}
	var out lines
	for _, sub := range p.subs {
		pts := distinct(sub.pts)
		if len(pts) < 2 {
			out.subs = append(out.subs, sub)
			continue
		}
		if sub.closed && samePoint(pts[0], pts[len(pts)-1]) {
			pts = pts[:len(pts)-1]
		}
		out.subs = append(out.subs, s.dashed(pts, sub.closed, dashes)...)
		if len(out.subs) > 1e5 {
			return p // as for a single excessively dashed subpath
		}
	}
	return out
}

func samePoint(a, b [2]float64) bool { return math.Abs(a[0]-b[0]) < 1e-6 && math.Abs(a[1]-b[1]) < 1e-6 }

func distinct(pts [][2]float64) [][2]float64 {
	out := make([][2]float64, 0, len(pts))
	for _, p := range pts {
		if len(out) == 0 || !samePoint(out[len(out)-1], p) {
			out = append(out, p)
		}
	}
	return out
}

// arc adds the points of an arc around c from c+from to c+to, turning by
// angle.
func (s *strokeStyle) arc(pts [][2]float64, c, from [2]float64, angle float64) [][2]float64 {
	r := s.width / 2 * s.scale
	step := math.Pi / 4
	if r > 0.2 {
		step = 2 * math.Acos(1-svgTolerance/r)
	}
	n := min(4096, int(math.Ceil(math.Abs(angle)/step)))
	if len(pts) > maxPathPoints {
		return pts
	}
	for i := 1; i < n; i++ {
		sin, cos := math.Sincos(angle * float64(i) / float64(n))
		pts = append(pts, [2]float64{c[0] + from[0]*cos - from[1]*sin, c[1] + from[0]*sin + from[1]*cos})
	}
	return pts
}

// outline adds the outline of the stroke of a polyline.
func (s *strokeStyle) outline(out *lines, pts [][2]float64, closed bool) {
	hw := s.width / 2
	if len(pts) == 1 {
		p := pts[0]
		switch s.cap {
		case capRound:
			n := [2]float64{hw, 0}
			c := append(s.arc([][2]float64{{p[0] + hw, p[1]}}, p, n, 2*math.Pi), [2]float64{p[0] + hw, p[1]})
			out.subs = append(out.subs, line{pts: c, closed: true})
		case capSquare:
			out.subs = append(out.subs, line{pts: [][2]float64{{p[0] - hw, p[1] - hw}, {p[0] + hw, p[1] - hw}, {p[0] + hw, p[1] + hw}, {p[0] - hw, p[1] + hw}}, closed: true})
		}
		return
	}
	if len(pts) < 2 {
		return
	}
	n := len(pts)
	segs := n - 1
	if closed && n > 2 {
		segs = n
	} else {
		closed = false
	}
	norm := make([][2]float64, segs) // each segment's, half the width long
	for i := range norm {
		a, b := pts[i], pts[(i+1)%n]
		dx, dy := b[0]-a[0], b[1]-a[1]
		l := math.Hypot(dx, dy)
		norm[i] = [2]float64{dy / l * hw, -dx / l * hw}
	}
	// side adds one side of the line, that of the normals or (sign -1) the
	// other
	side := func(line [][2]float64, sign float64) [][2]float64 {
		add := func(p, n [2]float64) { line = append(line, [2]float64{p[0] + n[0]*sign, p[1] + n[1]*sign}) }
		first, last := 1, segs-1
		if closed {
			first, last = 0, segs-1
		} else {
			add(pts[0], norm[0])
		}
		for i := first; i <= last; i++ {
			p, n0, n1 := pts[i], norm[(i+segs-1)%segs], norm[i]
			cross, dot := (n0[0]*n1[1]-n0[1]*n1[0])/(hw*hw), (n0[0]*n1[0]+n0[1]*n1[1])/(hw*hw)
			if cross*sign <= 0 && (dot > 0 || cross != 0) { // the inner side
				add(p, n0)
				if dot < 0.999 {
					line = append(line, p)
				}
				add(p, n1)
				continue
			}
			add(p, n0)
			switch {
			case s.join == joinRound:
				a := math.Atan2(cross, dot)
				line = s.arc(line, p, [2]float64{n0[0] * sign, n0[1] * sign}, a)
			case s.join == joinMiter && 2 <= s.miter*s.miter*(1+dot):
				k := 1 / (1 + dot)
				add(p, [2]float64{(n0[0] + n1[0]) * k, (n0[1] + n1[1]) * k})
			}
			add(p, n1)
		}
		if !closed {
			add(pts[n-1], norm[segs-1])
		}
		return line
	}
	reverse := func(l [][2]float64) {
		for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
			l[i], l[j] = l[j], l[i]
		}
	}
	// (up to 3 points where segments meet, but for arcs; an open line's left
	// side goes on around it)
	size := 3*segs + 4
	right := side(make([][2]float64, 0, size), -1)
	if !closed {
		size += len(right)
	}
	left := side(make([][2]float64, 0, size), 1)
	if closed {
		reverse(right)
		out.subs = append(out.subs, line{pts: left, closed: true}, line{pts: right, closed: true})
		return
	}
	// end adds a cap from a side of the line to the other: at p, whose
	// normal is n on the side left
	end := func(line [][2]float64, p, n [2]float64) [][2]float64 {
		switch s.cap {
		case capRound:
			return s.arc(line, p, n, math.Pi)
		case capSquare:
			dx, dy := -n[1], n[0]
			return append(line, [2]float64{p[0] + n[0] + dx, p[1] + n[1] + dy}, [2]float64{p[0] - n[0] + dx, p[1] - n[1] + dy})
		}
		return line
	}
	around := end(left, pts[n-1], norm[segs-1])
	reverse(right)
	around = append(around, right...)
	around = end(around, pts[0], [2]float64{-norm[0][0], -norm[0][1]})
	out.subs = append(out.subs, line{pts: around, closed: true})
}

// dashes returns the dash lengths, an even number of them, or nil for a
// solid line.
func (s *strokeStyle) dashes() []float64 {
	sum := 0.0
	for _, d := range s.dash {
		if d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			return nil
		}
		sum += d
	}
	if sum <= 0 {
		return nil
	}
	if len(s.dash)%2 == 1 {
		return append(append([]float64(nil), s.dash...), s.dash...)
	}
	return s.dash
}

// dashed cuts a polyline into its dashes.
func (s *strokeStyle) dashed(pts [][2]float64, closed bool, dashes []float64) []line {
	sum := 0.0
	for _, d := range dashes {
		sum += d
	}
	if closed {
		pts = append(pts[:len(pts):len(pts)], pts[0])
	}
	length := 0.0
	for i := 1; i < len(pts); i++ {
		length += math.Hypot(pts[i][0]-pts[i-1][0], pts[i][1]-pts[i-1][1])
	}
	if length/sum*float64(len(dashes)) > 1e5 {
		return []line{{pts: pts, closed: false}}
	}
	at := math.Mod(s.offset, sum)
	if at < 0 {
		at += sum
	}
	i := 0
	for at > 0 && at >= dashes[i] {
		at -= dashes[i]
		i = (i + 1) % len(dashes)
	}
	left := dashes[i] - at // of the current dash or gap
	started := i%2 == 0
	var out []line
	var cur [][2]float64
	if started {
		cur = append(cur, pts[0])
	}
	for k := 1; k < len(pts); k++ {
		a, b := pts[k-1], pts[k]
		l := math.Hypot(b[0]-a[0], b[1]-a[1])
		done := 0.0
		for l-done > left {
			done += left
			p := [2]float64{a[0] + (b[0]-a[0])*done/l, a[1] + (b[1]-a[1])*done/l}
			if i%2 == 0 {
				cur = append(cur, p)
				out = append(out, line{pts: s.dash1(cur, a, b)})
				cur = nil
			} else {
				cur = [][2]float64{p}
			}
			i = (i + 1) % len(dashes)
			left = dashes[i]
		}
		left -= l - done
		if i%2 == 0 {
			cur = append(cur, b)
		}
	}
	if len(cur) > 1 {
		if closed && started && len(out) > 0 {
			// (the last dash goes on in the first)
			out[0].pts = distinct(append(cur, out[0].pts...))
		} else {
			out = append(out, line{pts: distinct(cur)})
		}
	}
	return out
}

// dash1 returns the points of a dash; one of no length has a direction,
// that of the line from a to b, for a square cap.
func (s *strokeStyle) dash1(pts [][2]float64, a, b [2]float64) [][2]float64 {
	d := distinct(pts)
	if len(d) == 1 {
		k := 0.0
		if s.cap == capSquare {
			k = 1e-4 / math.Hypot(b[0]-a[0], b[1]-a[1])
		}
		d = append(d, [2]float64{d[0][0] + (b[0]-a[0])*k, d[0][1] + (b[1]-a[1])*k})
	}
	return d
}

// glyphPath returns the outline of a glyph, its points mapped by tr.
func glyphPath(segs sfnt.Segments, tr func(x, y float64) (float64, float64)) path {
	var p pen
	for i := range segs {
		s := &segs[i]
		var q [3][2]float64
		for k := range q {
			q[k][0], q[k][1] = tr(float64(s.Args[k].X)/64, float64(s.Args[k].Y)/64)
		}
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			p.end()
			p.move(q[0][0], q[0][1])
		case sfnt.SegmentOpLineTo:
			p.line(q[0][0], q[0][1])
		case sfnt.SegmentOpQuadTo:
			p.quad(q[0][0], q[0][1], q[1][0], q[1][1])
		case sfnt.SegmentOpCubeTo:
			p.cubic(q[0][0], q[0][1], q[1][0], q[1][1], q[2][0], q[2][1])
		}
	}
	p.end()
	return p.path
}

// glyphStroke rasterizes the stroke of a glyph's outline, w wide.
func glyphStroke(segs sfnt.Segments, w float64, tr func(x, y float64) (float64, float64)) glyphImg {
	pa := glyphPath(segs, tr)
	line := strokeStyle{width: w, miter: 4}
	ls := pa.lines(svgIdentity, .05, line.turn()).stroked(line)
	b, _ := ls.extent()
	bounds := b.out()
	if bounds.Empty() || bounds.Dx() > 4096 || bounds.Dy() > 4096 {
		return glyphImg{}
	}
	m := image.NewAlpha(bounds)
	var z coverage
	z.reset(bounds)
	z.add(ls)
	z.rows(false, func(x, y int, cov []uint8) { copy(m.Pix[m.PixOffset(x, y):], cov) })
	m.Rect = m.Rect.Sub(bounds.Min)
	return glyphImg{mask: m, off: bounds.Min}
}

// turn returns the angle by which a line of a curve may turn from the one
// before for the stroke's edge to look round.
func (s *strokeStyle) turn() float64 {
	r := s.width / 2 * max(s.scale, 1e-9)
	if s.scale == 0 {
		r = s.width / 2
	}
	t := math.Pi / 4
	if r > .4 {
		t = 2 * math.Acos(1-.06/r)
	}
	if len(s.dash) > 0 {
		t = min(t, .06) // (the ends of dashes are across the lines)
	}
	return t
}

// inked draws glyphs in color c and, with -webkit-text-stroke, their
// outlines, in own if not nil (the color of a shadow).
func (p *painter) inked(st *layout.Style, c color.NRGBA, own *color.NRGBA, draw func(c color.NRGBA)) {
	k := st.TextStroke
	if k == nil || k.Width <= 0 {
		draw(c)
		return
	}
	outline := func() {
		sc := p.col(k.Color)
		if own != nil {
			sc = *own
		}
		p.strokeW = k.Width * p.s
		draw(sc)
		p.strokeW = 0
	}
	if k.First {
		outline()
		draw(c)
		return
	}
	draw(c)
	outline()
}
