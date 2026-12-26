package paint

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/internal/svgpath"
)

// lines are polylines, as paths are stroked and filled: in units of the
// path or in pixels.
type lines struct{ subs []line }

// One PDF or SVG path can expand into thousands of points per curve.
// Bound the whole path as well as each individual subdivision.
const maxPathPoints = 1 << 19

type line struct {
	pts    [][2]float64
	closed bool
}

// pen draws a path from relative steps and arcs, as SVG path data does.
type pen struct {
	path
	x, y   float64 // the current point
	sx, sy float64 // where the subpath started
	open   bool
}

func (p *pen) move(x, y float64) {
	p.moveTo(x, y)
	p.x, p.y, p.sx, p.sy, p.open = x, y, x, y, true
}

// start begins a subpath where the one before was closed.
func (p *pen) start() {
	if !p.open {
		p.move(p.x, p.y)
	}
}

func (p *pen) line(x, y float64) {
	p.start()
	p.lineTo(x, y)
	p.x, p.y = x, y
}

func (p *pen) quad(x1, y1, x, y float64) {
	p.start()
	p.quadTo(x1, y1, x, y)
	p.x, p.y = x, y
}

func (p *pen) cubic(x1, y1, x2, y2, x, y float64) {
	p.start()
	p.cubeTo(x1, y1, x2, y2, x, y)
	p.x, p.y = x, y
}

func (p *pen) end() {
	if p.open {
		p.close()
		p.x, p.y, p.open = p.sx, p.sy, false
	}
}

// arc adds an elliptical arc to (x, y) (SVG's endpoint parameterization),
// as cubic curves of at most a quarter each.
func (p *pen) arc(rx, ry, rot float64, large, sweep bool, x, y float64) {
	p.start()
	x0, y0 := p.x, p.y
	if x0 == x && y0 == y {
		return // (an arc to its start is none)
	}
	if rx == 0 || ry == 0 {
		p.line(x, y)
		return
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	sin, cos := math.Sincos(rot * math.Pi / 180)
	dx, dy := (x0-x)/2, (y0-y)/2
	x1, y1 := cos*dx+sin*dy, -sin*dx+cos*dy
	if l := x1*x1/(rx*rx) + y1*y1/(ry*ry); l > 1 {
		s := math.Sqrt(l)
		rx, ry = rx*s, ry*s
	}
	num := rx*rx*ry*ry - rx*rx*y1*y1 - ry*ry*x1*x1
	den := rx*rx*y1*y1 + ry*ry*x1*x1
	coef := 0.0
	if den != 0 && num > 0 {
		coef = math.Sqrt(num / den)
	}
	if large == sweep {
		coef = -coef
	}
	cxp, cyp := coef*rx*y1/ry, -coef*ry*x1/rx
	cx, cy := cos*cxp-sin*cyp+(x0+x)/2, sin*cxp+cos*cyp+(y0+y)/2
	a0 := math.Atan2((y1-cyp)/ry, (x1-cxp)/rx)
	d := math.Atan2((-y1-cyp)/ry, (-x1-cxp)/rx) - a0
	if sweep && d < 0 {
		d += 2 * math.Pi
	} else if !sweep && d > 0 {
		d -= 2 * math.Pi
	}
	n := max(1, int(math.Ceil(math.Abs(d)/(math.Pi/2)-1e-9)))
	step := d / float64(n)
	k := 4.0 / 3 * math.Tan(step/4)
	at := func(ex, ey float64) (float64, float64) {
		ex, ey = ex*rx, ey*ry
		return cos*ex - sin*ey + cx, sin*ex + cos*ey + cy
	}
	for i := range n {
		s0, c0 := math.Sincos(a0 + step*float64(i))
		s1, c1 := math.Sincos(a0 + step*float64(i+1))
		ax, ay := at(c0-k*s0, s0+k*c0)
		bx, by := at(c1+k*s1, s1-k*c1)
		ex, ey := at(c1, s1)
		if i == n-1 {
			ex, ey = x, y
		}
		p.cubic(ax, ay, bx, by, ex, ey)
	}
}

// svgEllipse adds an ellipse as SVG strokes and dashes it: clockwise from
// its rightmost point.
func (p *pen) svgEllipse(cx, cy, rx, ry float64) {
	kx, ky := rx*kappa, ry*kappa
	p.round = true
	p.move(cx+rx, cy)
	p.cubic(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry)
	p.cubic(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy)
	p.cubic(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry)
	p.cubic(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy)
	p.end()
}

// svgRect adds a rectangle with round corners as SVG strokes and dashes
// it: clockwise from the end of its top left corner.
func (p *pen) svgRect(x, y, w, h, rx, ry float64) {
	if rx <= 0 || ry <= 0 {
		p.move(x, y)
		p.line(x+w, y)
		p.line(x+w, y+h)
		p.line(x, y+h)
		p.end()
		return
	}
	kx, ky := rx*(1-kappa), ry*(1-kappa)
	p.round = true
	p.move(x+rx, y)
	p.line(x+w-rx, y)
	p.cubic(x+w-kx, y, x+w, y+ky, x+w, y+ry)
	p.line(x+w, y+h-ry)
	p.cubic(x+w, y+h-ky, x+w-kx, y+h, x+w-rx, y+h)
	p.line(x+rx, y+h)
	p.cubic(x+kx, y+h, x, y+h-ky, x, y+h-ry)
	p.line(x, y+ry)
	p.cubic(x, y+ky, x+kx, y, x+rx, y)
	p.end()
}

// lines returns the path, its points mapped by m, as lines that stray at
// most about tol from its curves, and with turn > 0 turn at most by that
// angle from one to the next: for the stroke's edge, away from the line.
// The curves a subpath begins and ends with keep their directions there.
func (pa *path) lines(m svgMatrix, tol, turn float64) lines {
	return pa.flatten(lines{}, m, tol, turn)
}

// flatten reuses the subpaths and points from the previous fill.
func (pa *path) flatten(out lines, m svgMatrix, tol, turn float64) lines {
	prev := out.subs
	out.subs = out.subs[:0]
	var cur *line
	var x0, y0 float64
	points := 0
	add := func(x, y float64) {
		points++
		cur.pts = append(cur.pts, [2]float64{x, y})
		x0, y0 = x, y
	}
	begin := func(x, y float64) {
		var pts [][2]float64
		if i := len(out.subs); i < len(prev) {
			pts = prev[i].pts[:0]
		} else {
			pts = make([][2]float64, 0, 8)
		}
		out.subs = append(out.subs, line{pts: pts})
		cur = &out.subs[len(out.subs)-1]
		add(x, y)
	}
	for _, op := range pa.ops {
		if points > maxPathPoints {
			return lines{}
		}
		var q [3][2]float64
		for i := range [5]int{1, 1, 2, 3, 0}[op.kind] {
			q[i][0], q[i][1] = m.apply(op.p[i][0], op.p[i][1])
		}
		if op.kind != 0 && cur == nil {
			begin(0, 0)
		}
		switch op.kind {
		case 0:
			begin(q[0][0], q[0][1])
		case 1:
			add(q[0][0], q[0][1])
		case 2:
			q = [3][2]float64{
				{x0 + (q[0][0]-x0)*2/3, y0 + (q[0][1]-y0)*2/3},
				{q[1][0] + (q[0][0]-q[1][0])*2/3, q[1][1] + (q[0][1]-q[1][1])*2/3},
				q[1],
			}
			fallthrough
		case 3:
			f := flattener{tol: tol, turn: turn, add: add}
			p0 := [2]float64{x0, y0}
			if turn > 0 {
				f.tip(p0, q[0], q[1], q[2])
			}
			if turn > 0 {
				f.curve(p0, q[0], q[1], q[2], 0)
			} else {
				f.even(p0, q[0], q[1], q[2])
			}
			if turn > 0 {
				last := cur.pts[len(cur.pts)-1]
				cur.pts = cur.pts[:len(cur.pts)-1]
				f.tip(last, q[1], q[0], p0)
				cur.pts = append(cur.pts, last)
			}
			x0, y0 = q[2][0], q[2][1]
		case 4:
			cur.closed = true
			x, y := cur.pts[0][0], cur.pts[0][1]
			if x0 != x || y0 != y {
				add(x, y)
			}
			cur = nil
			x0, y0 = x, y
		}
	}
	return out
}

type flattener struct {
	tol, turn float64
	add       func(x, y float64)
}

// tip adds a point next to p, the end of a curve, in the curve's direction
// there: that of the first of its control points after p that is elsewhere.
func (f *flattener) tip(p [2]float64, next ...[2]float64) {
	for _, q := range next {
		dx, dy := q[0]-p[0], q[1]-p[1]
		if l := math.Hypot(dx, dy); l > 1e-5 {
			f.add(p[0]+dx/l*4e-6, p[1]+dy/l*4e-6)
			return
		}
	}
}

// even adds as many points, at even steps, as keep the lines within the
// tolerance (Wang's formula).
func (f *flattener) even(p0, p1, p2, p3 [2]float64) {
	ax, ay := p0[0]-2*p1[0]+p2[0], p0[1]-2*p1[1]+p2[1]
	bx, by := p1[0]-2*p2[0]+p3[0], p1[1]-2*p2[1]+p3[1]
	n := math.Ceil(math.Sqrt(.75 * math.Sqrt(max(ax*ax+ay*ay, bx*bx+by*by)) / f.tol))
	if n > 1 {
		n = min(n, 4096)
		// the polynomial's coefficients
		c1x, c1y := 3*(p1[0]-p0[0]), 3*(p1[1]-p0[1])
		c2x, c2y := 3*ax, 3*ay
		c3x, c3y := p3[0]-p0[0]+3*(p1[0]-p2[0]), p3[1]-p0[1]+3*(p1[1]-p2[1])
		for i := 1.0; i < n; i++ {
			t := i / n
			f.add(p0[0]+t*(c1x+t*(c2x+t*c3x)), p0[1]+t*(c1y+t*(c2y+t*c3y)))
		}
	}
	f.add(p3[0], p3[1])
}

func (f *flattener) curve(p0, p1, p2, p3 [2]float64, depth int) {
	if depth >= 12 || f.flat(p0, p1, p2, p3) && depth > 0 {
		f.add(p3[0], p3[1])
		return
	}
	mid := func(a, b [2]float64) [2]float64 { return [2]float64{(a[0] + b[0]) / 2, (a[1] + b[1]) / 2} }
	a, b, c := mid(p0, p1), mid(p1, p2), mid(p2, p3)
	ab, bc := mid(a, b), mid(b, c)
	m := mid(ab, bc)
	f.curve(p0, a, ab, m, depth+1)
	f.curve(m, bc, c, p3, depth+1)
}

// flat reports whether a line can stand for a curve.
func (f *flattener) flat(p0, p1, p2, p3 [2]float64) bool {
	dx, dy := p3[0]-p0[0], p3[1]-p0[1]
	l := math.Sqrt(dx*dx + dy*dy)
	if l < 1e-9 {
		return math.Hypot(p1[0]-p0[0], p1[1]-p0[1]) <= f.tol && math.Hypot(p2[0]-p0[0], p2[1]-p0[1]) <= f.tol
	}
	for _, p := range [2][2]float64{p1, p2} {
		x, y := p[0]-p0[0], p[1]-p0[1]
		if math.Abs(x*dy-y*dx) > f.tol*4/3*l {
			return false
		}
		if t := (x*dx + y*dy) / l; t < -f.tol || t > l+f.tol {
			return false
		}
	}
	if f.turn > 0 {
		ax, ay := p1[0]-p0[0], p1[1]-p0[1]
		bx, by := p3[0]-p2[0], p3[1]-p2[1]
		if c, d := ax*by-ay*bx, ax*bx+ay*by; (c != 0 || d < 0) && math.Abs(math.Atan2(c, d)) > f.turn {
			return false
		}
	}
	return true
}

func (p lines) transform(m svgMatrix) lines {
	for _, s := range p.subs {
		for i, pt := range s.pts {
			s.pts[i][0], s.pts[i][1] = m.apply(pt[0], pt[1])
		}
	}
	return p
}

// extent returns the bounding box of the lines, false if there are none.
func (p lines) extent() (r frect, ok bool) {
	for _, s := range p.subs {
		for _, q := range s.pts {
			if !ok {
				r, ok = frect{q[0], q[1], q[0], q[1]}, true
				continue
			}
			r.x0, r.y0 = min(r.x0, q[0]), min(r.y0, q[1])
			r.x1, r.y1 = max(r.x1, q[0]), max(r.y1, q[1])
		}
	}
	return r, ok
}

// length returns the length of the lines.
func (p lines) length() (sum float64) {
	for _, s := range p.subs {
		for i := 1; i < len(s.pts); i++ {
			sum += math.Hypot(s.pts[i][0]-s.pts[i-1][0], s.pts[i][1]-s.pts[i-1][1])
		}
	}
	return sum
}

// extent returns the bounding box of the path's points mapped by m: tight,
// its curves cut where they turn back. ok is false for a path without any.
func (pa *path) extent(m svgMatrix) (r frect, ok bool) {
	var x0, y0 float64
	ext := func(x, y float64) {
		if !ok {
			r, ok = frect{x, y, x, y}, true
			return
		}
		r = frect{math.Min(r.x0, x), math.Min(r.y0, y), math.Max(r.x1, x), math.Max(r.y1, y)}
	}
	for i, op := range pa.ops {
		var q [3][2]float64
		n := [5]int{1, 1, 2, 3, 0}[op.kind]
		for i := range n {
			q[i][0], q[i][1] = m.apply(op.p[i][0], op.p[i][1])
		}
		if op.kind == 0 && i+1 < len(pa.ops) && pa.ops[i+1].kind == 0 {
			x0, y0 = q[0][0], q[0][1]
			continue // (a place moved from again)
		}
		switch op.kind {
		case 2:
			for _, t := range [2]float64{turnQuad(x0, q[0][0], q[1][0]), turnQuad(y0, q[0][1], q[1][1])} {
				if t > 0 && t < 1 {
					u := 1 - t
					ext(u*u*x0+2*u*t*q[0][0]+t*t*q[1][0], u*u*y0+2*u*t*q[0][1]+t*t*q[1][1])
				}
			}
		case 3:
			tx := turnCubic(x0, q[0][0], q[1][0], q[2][0])
			ty := turnCubic(y0, q[0][1], q[1][1], q[2][1])
			for _, t := range [4]float64{tx[0], tx[1], ty[0], ty[1]} {
				if t > 0 && t < 1 {
					u := 1 - t
					ext(u*u*u*x0+3*u*u*t*q[0][0]+3*u*t*t*q[1][0]+t*t*t*q[2][0], u*u*u*y0+3*u*u*t*q[0][1]+3*u*t*t*q[1][1]+t*t*t*q[2][1])
				}
			}
		}
		if n > 0 {
			x0, y0 = q[n-1][0], q[n-1][1]
			ext(x0, y0)
		}
	}
	return r, ok
}

// turnQuad returns where a quadratic curve's coordinate turns back.
func turnQuad(a, b, c float64) float64 {
	d := a - 2*b + c
	if d == 0 {
		return -1
	}
	return (a - b) / d
}

// turnCubic returns where a cubic curve's coordinate turns back. Only
// roots strictly between 0 and 1 matter, so unused entries can be zero.
func turnCubic(p0, p1, p2, p3 float64) [2]float64 {
	a := -p0 + 3*p1 - 3*p2 + p3
	b := 2 * (p0 - 2*p1 + p2)
	c := p1 - p0
	if math.Abs(a) < 1e-12 {
		if b == 0 {
			return [2]float64{}
		}
		return [2]float64{-c / b}
	}
	d := b*b - 4*a*c
	if d < 0 {
		return [2]float64{}
	}
	d = math.Sqrt(d)
	return [2]float64{(-b + d) / (2 * a), (-b - d) / (2 * a)}
}

// parsePathData parses SVG path data, up to its first error.
func parsePathData(d string) path {
	return parsePathAt(d, 0, 0)
}

func parsePathAt(d string, x, y float64) path {
	var p pathPen
	p.x, p.y = x, y
	scan := svgpath.New(d)
	for scan.Next() {
		cmd, v := scan.Cmd, &scan.Args
		if p.last == 0 {
			if cmd|0x20 != 'm' {
				break
			}
			// Reserve a modest initial block for icon paths. The bound
			// keeps long or malformed data from inflating a short path.
			p.ops = make([]pathOp, 0, min(len(d)/18, 256))
		}
		p.command(cmd, v, x, y)
	}
	return p.path
}

// pathPen shares control-point reflection and arc handling between
// SVG paths and CSS shape() commands.
type pathPen struct {
	pen
	cx, cy float64 // last control point
	last   byte
}

func (p *pathPen) command(cmd byte, v *[7]float64, ox, oy float64) {
	if cmd >= 'a' {
		ox, oy = p.x, p.y
	}
	switch cmd | 0x20 {
	case 'm':
		p.move(ox+v[0], oy+v[1])
	case 'z':
		p.end()
	case 'l':
		p.line(ox+v[0], oy+v[1])
	case 'h':
		p.line(ox+v[0], p.y)
	case 'v':
		p.line(p.x, oy+v[0])
	case 'c':
		p.cx, p.cy = ox+v[2], oy+v[3]
		p.cubic(ox+v[0], oy+v[1], p.cx, p.cy, ox+v[4], oy+v[5])
	case 's':
		x1, y1 := p.x, p.y
		if p.last|0x20 == 'c' || p.last|0x20 == 's' {
			x1, y1 = 2*p.x-p.cx, 2*p.y-p.cy
		}
		p.cx, p.cy = ox+v[0], oy+v[1]
		p.cubic(x1, y1, p.cx, p.cy, ox+v[2], oy+v[3])
	case 'q':
		p.cx, p.cy = ox+v[0], oy+v[1]
		p.quad(p.cx, p.cy, ox+v[2], oy+v[3])
	case 't':
		if p.last|0x20 == 'q' || p.last|0x20 == 't' {
			p.cx, p.cy = 2*p.x-p.cx, 2*p.y-p.cy
		} else {
			p.cx, p.cy = p.x, p.y
		}
		p.quad(p.cx, p.cy, ox+v[0], oy+v[1])
	case 'a':
		p.arc(v[0], v[1], v[2], v[3] != 0, v[4] != 0, ox+v[5], oy+v[6])
	}
	p.last = cmd
}

// numberEnd is shared with the path command scanner.
func numberEnd(d string, i int) int { return svgpath.NumberEnd(d, i) }

// svgNumbers returns the numbers of a list, up to its first error.
func svgNumbers(s string) []float64 {
	var out []float64
	for i := 0; i < len(s); {
		if c := s[i]; c == ' ' || c == ',' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
			i++
			continue
		}
		j := numberEnd(s, i)
		if j == i {
			break
		}
		f, _ := strconv.ParseFloat(s[i:j], 64)
		out = append(out, f)
		i = j
	}
	return out
}
