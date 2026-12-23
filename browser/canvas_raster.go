package browser

// Geometry for the 2D canvas: paths as the context's API builds them,
// flattening, the stroker ("trace a path": pruning, dashes, joins, caps)
// and an antialiasing scanline rasterizer for the nonzero and even-odd
// fill rules.

import (
	"encoding/binary"
	"image"
	"math"
	"slices"
	"sync"
)

type vec struct{ x, y float64 }

func (a vec) add(b vec) vec       { return vec{a.x + b.x, a.y + b.y} }
func (a vec) sub(b vec) vec       { return vec{a.x - b.x, a.y - b.y} }
func (a vec) mul(k float64) vec   { return vec{a.x * k, a.y * k} }
func (a vec) dot(b vec) float64   { return a.x*b.x + a.y*b.y }
func (a vec) cross(b vec) float64 { return a.x*b.y - a.y*b.x }
func (a vec) len() float64        { return math.Hypot(a.x, a.y) }

// mat6 is a 2D affine transform [a b c d e f] as canvas uses it:
// x' = a x + c y + e, y' = b x + d y + f.
type mat6 [6]float64

var identity6 = mat6{1, 0, 0, 1, 0, 0}

func (m mat6) apply(p vec) vec {
	return vec{m[0]*p.x + m[2]*p.y + m[4], m[1]*p.x + m[3]*p.y + m[5]}
}

// mul returns m·n: n applies first.
func (m mat6) mul(n mat6) mat6 {
	return mat6{
		m[0]*n[0] + m[2]*n[1], m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3], m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4], m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

func (m mat6) invert() (mat6, bool) {
	d := m[0]*m[3] - m[1]*m[2]
	if d == 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return mat6{}, false
	}
	inv := mat6{m[3] / d, -m[1] / d, -m[2] / d, m[0] / d, (m[2]*m[5] - m[3]*m[4]) / d, (m[1]*m[4] - m[0]*m[5]) / d}
	for _, v := range inv {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return mat6{}, false
		}
	}
	return inv, true
}

// maxScale is the largest factor by which m stretches a length.
func (m mat6) maxScale() float64 {
	s1 := m[0]*m[0] + m[1]*m[1]
	s2 := m[2]*m[2] + m[3]*m[3]
	s12 := m[0]*m[2] + m[1]*m[3]
	h := (s1 - s2) / 2
	return math.Sqrt((s1+s2)/2 + math.Sqrt(h*h+s12*s12))
}

// ---------------------------------------------------------------------------
// Paths

// cvSeg is a line (p[0] the end) or a cubic Bézier (p[0], p[1] the control
// points, p[2] the end).
type cvSeg struct {
	cubic bool
	p     [3]vec
}

type cvSub struct {
	start  vec
	segs   []cvSeg
	closed bool
}

// Path commands as canvas.js encodes them in a Float64Array.
const (
	cvMove  = 0 // x y
	cvLine  = 1 // x y
	cvCubic = 2 // x1 y1 x2 y2 x y
	cvClose = 3
)

// parseCvPath decodes the commands in the bytes of a Float64Array.
func parseCvPath(b []byte) []cvSub {
	n := len(b) / 8
	f := func(i int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b[i*8:])) }
	var subs []cvSub
	cur := -1
	for i := 0; i < n; {
		switch int(f(i)) {
		case cvMove:
			if i+2 >= n {
				return subs
			}
			subs = append(subs, cvSub{start: vec{f(i + 1), f(i + 2)}})
			cur = len(subs) - 1
			i += 3
		case cvLine:
			if i+2 >= n {
				return subs
			}
			if cur >= 0 {
				subs[cur].segs = append(subs[cur].segs, cvSeg{p: [3]vec{{f(i + 1), f(i + 2)}}})
			}
			i += 3
		case cvCubic:
			if i+6 >= n {
				return subs
			}
			if cur >= 0 {
				subs[cur].segs = append(subs[cur].segs, cvSeg{cubic: true, p: [3]vec{{f(i + 1), f(i + 2)}, {f(i + 3), f(i + 4)}, {f(i + 5), f(i + 6)}}})
			}
			i += 7
		case cvClose:
			if cur >= 0 {
				subs[cur].closed = true
			}
			i++
		default:
			return subs
		}
	}
	return subs
}

func transformSubs(subs []cvSub, m mat6) []cvSub {
	if m == identity6 {
		return subs
	}
	out := make([]cvSub, len(subs))
	for i, s := range subs {
		t := cvSub{start: m.apply(s.start), closed: s.closed, segs: make([]cvSeg, len(s.segs))}
		for j, sg := range s.segs {
			t.segs[j] = cvSeg{cubic: sg.cubic, p: [3]vec{m.apply(sg.p[0]), m.apply(sg.p[1]), m.apply(sg.p[2])}}
		}
		out[i] = t
	}
	return out
}

// polyline is a flattened subpath.
type polyline struct {
	pts    []vec
	closed bool
}

// flatten turns curves into lines no further than tol from them.
func flatten(subs []cvSub, tol float64) []polyline {
	out := make([]polyline, 0, len(subs))
	for _, s := range subs {
		pts := []vec{s.start}
		cur := s.start
		for _, sg := range s.segs {
			if !sg.cubic {
				pts = append(pts, sg.p[0])
				cur = sg.p[0]
				continue
			}
			p0, p1, p2, p3 := cur, sg.p[0], sg.p[1], sg.p[2]
			dd := math.Max(p0.sub(p1.mul(2)).add(p2).len(), p1.sub(p2.mul(2)).add(p3).len())
			n := int(math.Ceil(math.Sqrt(0.75 * dd / tol)))
			if n < 1 || math.IsNaN(dd) {
				n = 1
			}
			if n > 1000 {
				n = 1000
			}
			for i := 1; i <= n; i++ {
				t := float64(i) / float64(n)
				u := 1 - t
				a, b, c, d := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
				pts = append(pts, vec{a*p0.x + b*p1.x + c*p2.x + d*p3.x, a*p0.y + b*p1.y + c*p2.y + d*p3.y})
			}
			cur = p3
		}
		out = append(out, polyline{pts: pts, closed: s.closed})
	}
	return out
}

// ---------------------------------------------------------------------------
// Stroking

type cvStrokeStyle struct {
	width      float64
	cap        string // butt, round, square
	join       string // round, bevel, miter
	miterLimit float64
	dash       []float64
	dashOffset float64
}

// strokeOutline returns polygons whose nonzero union is the stroke of the
// polylines (all in the same space; tol is the flattening tolerance).
func strokeOutline(lines []polyline, st cvStrokeStyle, tol float64) [][]vec {
	subs := pruneLines(lines)
	if len(st.dash) > 0 {
		subs = pruneLines(dashLines(subs, st.dash, st.dashOffset))
	}
	hw := st.width / 2
	var out [][]vec
	var arena []vec // the points of the polygons
	add := func(pts ...vec) {
		area := 0.0
		for i := range pts {
			j := (i + 1) % len(pts)
			area += pts[i].cross(pts[j])
		}
		if area == 0 || math.IsNaN(area) {
			return
		}
		if area < 0 {
			for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
				pts[i], pts[j] = pts[j], pts[i]
			}
		}
		if len(arena)+len(pts) > cap(arena) {
			arena = make([]vec, 0, max(2*cap(arena), 32, len(pts)))
		}
		k := len(arena)
		arena = append(arena, pts...)
		out = append(out, arena[k:len(arena):len(arena)])
	}
	var round []vec
	disc := func(c vec) {
		n := 8
		if hw > tol {
			n = int(math.Ceil(math.Pi / math.Acos(1-tol/hw)))
		}
		n = max(8, min(n, 360))
		if cap(round) < n {
			round = make([]vec, n)
		}
		pts := round[:n]
		for i := range pts {
			a := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = vec{c.x + hw*math.Cos(a), c.y + hw*math.Sin(a)}
		}
		add(pts...)
	}
	normal := func(d vec) vec { return vec{-d.y, d.x}.mul(hw) }
	join := func(p, d0, d1 vec) {
		cross := d0.cross(d1)
		dot := d0.dot(d1)
		if st.join == "round" {
			if cross != 0 || dot < 0 {
				disc(p)
			}
			return
		}
		if cross == 0 {
			return // straight on, or a reversal whose bevel is empty
		}
		s := 1.0
		if cross > 0 {
			s = -1
		}
		n0, n1 := normal(d0).mul(s), normal(d1).mul(s)
		o0, o1 := p.add(n0), p.add(n1)
		if st.join == "miter" {
			ratio := 1 / math.Sqrt((1+dot)/2)
			if ratio <= st.miterLimit {
				b := n0.add(n1)
				if l := b.len(); l > 0 {
					m := p.add(b.mul(hw * ratio / l))
					add(p, o0, m, o1)
					return
				}
			}
		}
		add(p, o0, o1)
	}
	capAt := func(p, d vec) { // d points away from the line
		switch st.cap {
		case "round":
			disc(p)
		case "square":
			n := normal(d)
			e := d.mul(hw)
			add(p.add(n), p.add(n).add(e), p.sub(n).add(e), p.sub(n))
		}
	}
	for _, s := range subs {
		pts := s.pts
		k := len(pts)
		nseg := k - 1
		if s.closed {
			nseg = k
			if st.join == "miter" {
				if ring := strokeRing(pts, hw, st.miterLimit); ring != nil {
					out = append(out, ring...)
					continue
				}
			}
		}
		dir := func(i int) vec { // direction of segment i
			a, b := pts[i], pts[(i+1)%k]
			d := b.sub(a)
			return d.mul(1 / d.len())
		}
		for i := 0; i < nseg; i++ {
			a, b := pts[i], pts[(i+1)%k]
			n := normal(dir(i))
			add(a.add(n), b.add(n), b.sub(n), a.sub(n))
		}
		for i := 1; i < nseg; i++ {
			join(pts[i], dir(i-1), dir(i))
		}
		if s.closed {
			join(pts[0], dir(nseg-1), dir(0))
		} else {
			capAt(pts[0], dir(0).mul(-1))
			capAt(pts[k-1], dir(nseg-1))
		}
	}
	return out
}

// pruneLines drops zero-length segments and subpaths without lines.
func pruneLines(lines []polyline) []polyline {
	var subs []polyline
	for _, l := range lines {
		pts := make([]vec, 0, len(l.pts))
		for _, p := range l.pts {
			if len(pts) == 0 || p != pts[len(pts)-1] {
				pts = append(pts, p)
			}
		}
		if l.closed && len(pts) > 1 && pts[len(pts)-1] == pts[0] {
			pts = pts[:len(pts)-1]
		}
		if len(pts) < 2 {
			continue
		}
		subs = append(subs, polyline{pts: pts, closed: l.closed})
	}
	return subs
}

// dashLines splits polylines into the open dashes of the pattern.
func dashLines(subs []polyline, pattern []float64, offset float64) []polyline {
	total := 0.0
	for _, v := range pattern {
		total += v
	}
	if total <= 0 || math.IsInf(total, 0) || math.IsNaN(total) {
		return subs
	}
	var out []polyline
	for _, s := range subs {
		pts := s.pts
		if s.closed {
			pts = append(pts[:len(pts):len(pts)], pts[0])
		}
		// Find where the pattern starts.
		pos := math.Mod(offset, total)
		if pos < 0 {
			pos += total
		}
		idx := 0
		for pos >= pattern[idx] {
			pos -= pattern[idx]
			idx = (idx + 1) % len(pattern)
		}
		remaining := pattern[idx] - pos
		on := idx%2 == 0
		var cur []vec
		if on {
			cur = []vec{pts[0]}
		}
		for i := 0; i+1 < len(pts); i++ {
			a, b := pts[i], pts[i+1]
			seg := b.sub(a)
			l := seg.len()
			t := 0.0
			for l-t > remaining {
				t += remaining
				p := a.add(seg.mul(t / l))
				if on {
					cur = append(cur, p)
					if len(cur) > 1 {
						out = append(out, polyline{pts: cur})
					}
					cur = nil
				} else {
					cur = []vec{p}
				}
				on = !on
				idx = (idx + 1) % len(pattern)
				remaining = pattern[idx]
			}
			remaining -= l - t
			if on {
				cur = append(cur, b)
			}
		}
		if on && len(cur) > 1 {
			out = append(out, polyline{pts: cur})
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Rasterization

const cvSubsamples = 16

// polysBounds returns the pixel bounds of the polygons.
func polysBounds(polys [][]vec) image.Rectangle {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range polys {
		for _, v := range p {
			minX, minY = math.Min(minX, v.x), math.Min(minY, v.y)
			maxX, maxY = math.Max(maxX, v.x), math.Max(maxY, v.y)
		}
	}
	if minX > maxX || minY > maxY {
		return image.Rectangle{}
	}
	clamp := func(v float64) int { return int(math.Max(-1<<30, math.Min(1<<30, v))) }
	return image.Rect(clamp(math.Floor(minX)), clamp(math.Floor(minY)), clamp(math.Ceil(maxX)), clamp(math.Ceil(maxY)))
}

// cvCover is the antialiased coverage (0-1) of a shape in r, row by row.
// What isn't 0 in the row y from the top is in [span[2y], span[2y+1]).
type cvCover struct {
	r    image.Rectangle
	a    []float32
	span []int32
}

// release returns the coverage to the pool; it is unusable then.
func (c *cvCover) release() {
	putF32(c.a)
	c.a = nil
}

// row returns the row y and where its first and last covered pixels are.
func (c *cvCover) row(y int) (row []float32, lo, hi int) {
	y -= c.r.Min.Y
	w := c.r.Dx()
	return c.a[y*w : (y+1)*w], int(c.span[2*y]), int(c.span[2*y+1])
}

// union adds the coverage of a shape whose rectangle is in c's: the larger
// of both at each pixel.
func (c *cvCover) union(o *cvCover) {
	dx := o.r.Min.X - c.r.Min.X
	for y := o.r.Min.Y; y < o.r.Max.Y; y++ {
		from, lo, hi := o.row(y)
		if lo >= hi {
			continue
		}
		to, a, b := c.row(y)
		for i := lo; i < hi; i++ {
			to[i+dx] = max(to[i+dx], from[i])
		}
		if a < b {
			lo, hi = min(lo, a-dx), max(hi, b-dx)
		}
		at := 2 * (y - c.r.Min.Y)
		c.span[at], c.span[at+1] = int32(lo+dx), int32(hi+dx)
	}
}

// cvEdge is an edge of a polygon on the sample lines it crosses.
type cvEdge struct {
	x0, y0, slope float64
	x             float64 // on the current line
	end           int32   // the first line past it
	dir           int32
	next          int32 // the next edge that starts on the same line
}

// cvRaster is the working memory of rasterize.
type cvRaster struct {
	edges, active []cvEdge
	starts        []int32 // the first edge that starts on each line, -1 none
	acc, diff     []float32
}

var cvRasters = sync.Pool{New: func() any { return new(cvRaster) }}

// rasterize returns the coverage of the polygons in r. Each polygon is
// implicitly closed. The coverage of simple shapes is exact; of others, a row
// is sampled on cvSubsamples lines, on each of which it is exact.
func rasterize(polys [][]vec, evenOdd bool, r image.Rectangle) cvCover {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return cvCover{r: r}
	}
	if cov, ok := rasterizeExact(polys, r); ok {
		return cov
	}
	cov := cvCover{r: r, a: getF32(w * h), span: make([]int32, 2*h)}
	z := cvRasters.Get().(*cvRaster)
	defer cvRasters.Put(z)

	// The edges, by the line they start on.
	const lim = 1 << 24 // keeps far-away coordinates finite and exact enough
	clampc := func(v float64) float64 { return max(-lim, min(lim, v)) }
	z.edges, z.active = z.edges[:0], z.active[:0]
	z.starts = slices.Grow(z.starts[:0], h*cvSubsamples)[:h*cvSubsamples]
	for i := range z.starts {
		z.starts[i] = -1
	}
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
	lines := float64(len(z.starts))
	// the first line at or below y
	lineAt := func(y float64) float64 { return math.Ceil((y-oy)*cvSubsamples - 0.5) }
	first, last := len(z.starts), 0
	for _, p := range polys {
		if len(p) == 0 {
			continue
		}
		a := p[len(p)-1]
		for _, b := range p {
			a0, b0 := a, b
			a = b
			if a0.y == b0.y || a0.x != a0.x || a0.y != a0.y || b0.x != b0.x || b0.y != b0.y { // (level, or NaN)
				continue
			}
			x0, y0, x1, y1, dir := clampc(a0.x), clampc(a0.y), clampc(b0.x), clampc(b0.y), int32(1)
			if y0 > y1 {
				x0, y0, x1, y1, dir = x1, y1, x0, y0, -1
			}
			from, to := max(lineAt(y0), 0), min(lineAt(y1), lines)
			if !(from < to) {
				continue
			}
			l := int(from)
			first, last = min(first, l), max(last, int(to))
			z.edges = append(z.edges, cvEdge{x0: x0 - ox, y0: y0, slope: (x1 - x0) / (y1 - y0), end: int32(to), dir: dir, next: z.starts[l]})
			z.starts[l] = int32(len(z.edges) - 1)
		}
	}
	if len(z.edges) == 0 {
		return cov
	}

	z.acc = slices.Grow(z.acc[:0], w+1)[:w+1]
	z.diff = slices.Grow(z.diff[:0], w+1)[:w+1]
	acc, diff := z.acc, z.diff
	clear(acc)
	clear(diff)
	active := z.active
	const inv = float32(1.0 / cvSubsamples)
	fw := float64(w)
	for row := first / cvSubsamples; row*cvSubsamples < last; row++ {
		lo, hi := w, 0
		for s := 0; s < cvSubsamples; s++ {
			l := row*cvSubsamples + s
			for i := z.starts[l]; i >= 0; i = z.edges[i].next {
				active = append(active, z.edges[i])
			}
			// Where the edges cross the line, from left to right: they are
			// mostly in the order they had on the line before.
			sy := float64(r.Min.Y+row) + (float64(s)+0.5)/cvSubsamples
			k := 0
			for i := range active {
				if int(active[i].end) <= l {
					continue
				}
				x := active[i].x0 + (sy-active[i].y0)*active[i].slope
				if k == i && (k == 0 || active[k-1].x <= x) {
					active[k].x = x
					k++
					continue
				}
				e := active[i]
				e.x = x
				j := k
				for ; j > 0 && active[j-1].x > x; j-- {
					active[j] = active[j-1]
				}
				active[j] = e
				k++
			}
			active = active[:k]
			wind, in, from := int32(0), false, 0.0
			for i := range active {
				wind += active[i].dir
				inside := wind != 0
				if evenOdd {
					inside = wind&1 != 0
				}
				if inside == in {
					continue
				}
				if in = inside; in {
					from = active[i].x
					continue
				}
				xa, xb := max(from, 0), min(active[i].x, fw)
				if xb <= xa {
					continue
				}
				ia, ib := int(xa), int(xb)
				lo, hi = min(lo, ia), max(hi, ib+1)
				if ia == ib {
					acc[ia] += float32(xb-xa) * inv
					continue
				}
				acc[ia] += float32(float64(ia+1)-xa) * inv
				diff[ia+1] += inv
				diff[ib] -= inv
				acc[ib] += float32(xb-float64(ib)) * inv
			}
		}
		if lo >= hi {
			continue
		}
		hi = min(hi, w)
		line := cov.a[row*w+lo : row*w+hi]
		ac, df := acc[lo:hi], diff[lo:hi]
		run := float32(0)
		for x := range line {
			run += df[x]
			line[x] = min(run+ac[x], 1)
		}
		clear(acc[lo : hi+1])
		clear(diff[lo : hi+1])
		cov.span[2*row], cov.span[2*row+1] = int32(lo), int32(hi)
	}
	z.active = active
	return cov
}

// windingAt is the winding number of the polygons around p; onEdge reports
// whether p lies on one of their edges.
func windingAt(polys [][]vec, p vec, evenOdd bool) (inside bool) {
	wind := 0
	for _, poly := range polys {
		for i := range poly {
			a, b := poly[i], poly[(i+1)%len(poly)]
			// On the edge?
			d := b.sub(a)
			if math.Abs(d.cross(p.sub(a))) <= 1e-9*math.Max(1, d.len()) {
				if l2 := d.dot(d); l2 > 0 {
					t := p.sub(a).dot(d) / l2
					if t >= 0 && t <= 1 {
						return true
					}
				} else if p == a {
					return true
				}
			}
			if a.y <= p.y {
				if b.y > p.y && d.cross(p.sub(a)) > 0 {
					wind++
				}
			} else if b.y <= p.y && d.cross(p.sub(a)) < 0 {
				wind--
			}
		}
	}
	if evenOdd {
		return wind&1 != 0
	}
	return wind != 0
}
