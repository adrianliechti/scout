package browser

// Geometry for the 2D canvas: paths as the context's API builds them,
// flattening, the stroker ("trace a path": pruning, dashes, joins, caps)
// and an antialiasing scanline rasterizer for the nonzero and even-odd
// fill rules.

import (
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

func (m mat6) rect(x, y, w, h float64) [4]vec {
	return [4]vec{m.apply(vec{x, y}), m.apply(vec{x + w, y}), m.apply(vec{x + w, y + h}), m.apply(vec{x, y + h})}
}

// pixelRect reports whether the four edges lie on pixel boundaries, so
// that every pixel inside the bounds is fully covered.
func pixelRect(p []vec) bool {
	if len(p) != 4 {
		return false
	}
	a, b, c, d := p[0], p[1], p[2], p[3]
	if !(a.x == b.x && b.y == c.y && c.x == d.x && d.y == a.y ||
		a.y == b.y && b.x == c.x && c.y == d.y && d.x == a.x) {
		return false
	}
	whole := func(v float64) bool { return math.Abs(v) <= 1<<24 && v == math.Trunc(v) }
	return whole(a.x) && whole(a.y) && whole(c.x) && whole(c.y)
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

// cvShape holds the device polygons for one draw. A stroke simplified
// from several overlapping polygons keeps their sample-line coverage,
// even if the result happens to be convex.
type cvShape struct {
	polys   [][]vec
	sampled bool
}

// cvGeometry owns the scratch space for one path, up to and including
// rasterization or hit testing. The subs, lines and polygons are views
// into the point and segment buffers and must not outlive the draw.
type cvGeometry struct {
	cvShape
	commands []float64
	subs     []cvSub
	segs     []cvSeg
	lines    []polyline
	points   []vec
	outline  []vec
	round    []vec
}

var cvGeometries = sync.Pool{New: func() any { return new(cvGeometry) }}

func newGeometry() *cvGeometry { return cvGeometries.Get().(*cvGeometry) }

func (g *cvGeometry) release() {
	// Don't retain unusually large paths or older arrays from before a grow.
	if cap(g.commands) > 1<<16 || cap(g.segs) > 1<<14 || cap(g.subs) > 1<<14 ||
		cap(g.lines) > 1<<14 || cap(g.polys) > 1<<15 || cap(g.points) > 1<<16 || cap(g.outline) > 1<<16 {
		return
	}
	clear(g.subs)
	clear(g.lines)
	clear(g.polys)
	g.sampled = false
	g.subs, g.segs = g.subs[:0], g.segs[:0]
	g.lines, g.points = g.lines[:0], g.points[:0]
	g.polys, g.outline = g.polys[:0], g.outline[:0]
	cvGeometries.Put(g)
}

// Path commands as canvas.js encodes them in an array of numbers.
const (
	cvMove  = 0 // x y
	cvLine  = 1 // x y
	cvCubic = 2 // x1 y1 x2 y2 x y
	cvClose = 3
)

// parse decodes the commands.
func (g *cvGeometry) parse(d []float64) []cvSub {
	n := len(d)
	f := func(i int) float64 { return d[i] }
	var cur *cvSub
	start := 0
	for i := 0; i < n; {
		switch int(f(i)) {
		case cvMove:
			if i+2 >= n {
				return g.subs
			}
			g.subs = append(g.subs, cvSub{start: vec{f(i + 1), f(i + 2)}})
			cur, start = &g.subs[len(g.subs)-1], len(g.segs)
			i += 3
		case cvLine:
			if i+2 >= n {
				return g.subs
			}
			if cur != nil {
				g.segs = append(g.segs, cvSeg{p: [3]vec{{f(i + 1), f(i + 2)}}})
				cur.segs = g.segs[start:]
			}
			i += 3
		case cvCubic:
			if i+6 >= n {
				return g.subs
			}
			if cur != nil {
				g.segs = append(g.segs, cvSeg{cubic: true, p: [3]vec{{f(i + 1), f(i + 2)}, {f(i + 3), f(i + 4)}, {f(i + 5), f(i + 6)}}})
				cur.segs = g.segs[start:]
			}
			i += 7
		case cvClose:
			if cur != nil {
				cur.closed = true
			}
			i++
		default:
			return g.subs
		}
	}
	return g.subs
}

// polyline is a flattened subpath.
type polyline struct {
	pts    []vec
	closed bool
}

// flatten turns curves into lines no further than tol from them.
func (g *cvGeometry) flatten(subs []cvSub, m mat6, tol float64) []polyline {
	transform := m != identity6
	pts := g.points
	for _, s := range subs {
		start := len(pts)
		cur := s.start
		if transform {
			cur = m.apply(cur)
		}
		pts = append(pts, cur)
		for _, sg := range s.segs {
			if transform {
				sg.p[0] = m.apply(sg.p[0])
				if sg.cubic {
					sg.p[1], sg.p[2] = m.apply(sg.p[1]), m.apply(sg.p[2])
				}
			}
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
		g.lines = append(g.lines, polyline{pts: pts[start:len(pts):len(pts)], closed: s.closed})
	}
	g.points = pts
	return g.lines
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

// reserveOutline allocates n consecutive points in this draw's outline.
func (g *cvGeometry) reserveOutline(n int) []vec {
	start := len(g.outline)
	g.outline = slices.Grow(g.outline, n)[:start+n]
	return g.outline[start : start+n : start+n]
}

// strokeStrip traces both sides of a continuous stroke. At each bend
// the inner edges meet at the intersection of the two offset lines.
// If adjacent bends would use up a segment, keep the separate segment
// and join polygons instead: the inner edge could otherwise turn back.
func (g *cvGeometry) strokeStrip(pts []vec, st cvStrokeStyle) bool {
	if len(pts) == 2 {
		if st.cap != "square" {
			return false
		}
	} else if st.cap == "round" || st.join == "round" {
		return false
	}
	hw := st.width / 2
	d := pts[1].sub(pts[0])
	length := d.len()
	if !(length > 0) || math.IsInf(length, 0) {
		return false
	}
	d = d.mul(1 / length)
	normal := func(d vec) vec { return vec{d.y, -d.x}.mul(hw) }
	n := normal(d)
	a := pts[0]
	if st.cap == "square" {
		a = a.sub(d.mul(hw))
	}
	// Build the two sides from opposite ends, allowing for bevels.
	size := len(g.outline)
	p := g.reserveOutline(3*len(pts) - 2)
	lo, hi := 1, len(p)-1
	p[0], p[hi] = a.add(n), a.sub(n)
	used := 0.0
	for i := 1; i < len(pts)-1; i++ {
		v := pts[i]
		next := pts[i+1].sub(v)
		l := next.len()
		next = next.mul(1 / l)
		cross, denom := d.cross(next), 1+d.dot(next)
		// The old inside corner must also fit in the adjoining segment,
		// even when it projects past the intersection at a shallow bend.
		run := hw * math.Abs(cross) / min(1, denom)
		// At a reversal even a zero cross product can have a nonzero
		// denominator from rounding the two unit vectors.
		if !(denom > 1e-6 && used+run < length && run < l) {
			g.outline = g.outline[:size]
			return false
		}
		n1 := normal(next)
		off := n.add(n1).mul(1 / denom)
		bevel := st.join != "miter" || 1/math.Sqrt(denom/2) > st.miterLimit
		if bevel && cross > 0 {
			p[lo], p[lo+1] = v.add(n), v.add(n1)
			lo += 2
		} else {
			p[lo] = v.add(off)
			lo++
		}
		if bevel && cross < 0 {
			p[hi-1], p[hi-2] = v.sub(n), v.sub(n1)
			hi -= 2
		} else {
			hi--
			p[hi] = v.sub(off)
		}
		d, n, used, length = next, n1, run, l
	}
	b := pts[len(pts)-1]
	if st.cap == "square" {
		b = b.add(d.mul(hw))
	}
	p[lo], p[lo+1] = b.add(n), b.sub(n)
	end := lo + 2 + copy(p[lo+2:], p[hi:])
	g.outline = g.outline[:size+end]
	g.polys = append(g.polys, p[:end:end])
	g.sampled = true
	return true
}

// strokeOutline consumes the flattened lines and returns polygons whose
// nonzero union is the stroke. tol is the flattening tolerance.
func (g *cvGeometry) strokeOutline(lines []polyline, st cvStrokeStyle, tol float64) [][]vec {
	subs := pruneLines(lines)
	if len(st.dash) > 0 {
		subs = pruneLines(dashLines(subs, st.dash, st.dashOffset))
	} else if len(subs) == 1 && !subs[0].closed && g.strokeStrip(subs[0].pts, st) {
		return g.polys
	}
	return g.strokePieces(subs, st, tol)
}

// strokePieces builds the stroke from the union of its segments, joins
// and end caps. Adjacent segments may overlap arbitrarily.
func (g *cvGeometry) strokePieces(subs []polyline, st cvStrokeStyle, tol float64) [][]vec {
	hw := st.width / 2
	add := func(pts ...vec) {
		area := 0.0
		for i := 1; i < len(pts); i++ {
			area += pts[i-1].cross(pts[i])
		}
		area += pts[len(pts)-1].cross(pts[0])
		if area == 0 || math.IsNaN(area) {
			return
		}
		if area < 0 {
			slices.Reverse(pts)
		}
		p := g.reserveOutline(len(pts))
		copy(p, pts)
		g.polys = append(g.polys, p)
	}
	disc := func(c vec) {
		n := 8
		if hw > tol {
			n = int(math.Ceil(math.Pi / math.Acos(1-tol/hw)))
		}
		n = max(8, min(n, 360))
		g.round = slices.Grow(g.round[:0], n)[:n]
		pts := g.round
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
				if g.strokeRing(pts, hw, st.miterLimit) {
					continue
				}
			}
		}
		var first, prev vec
		for i := 0; i < nseg; i++ {
			j := i + 1
			if j == k {
				j = 0
			}
			a, b := pts[i], pts[j]
			d := b.sub(a)
			d = d.mul(1 / d.len())
			n := normal(d)
			add(a.add(n), b.add(n), b.sub(n), a.sub(n))
			if i == 0 {
				first = d
			} else {
				join(a, prev, d)
			}
			prev = d
		}
		if s.closed {
			join(pts[0], prev, first)
		} else {
			capAt(pts[0], first.mul(-1))
			capAt(pts[k-1], prev)
		}
	}
	return g.polys
}

// pruneLines drops zero-length segments and subpaths without lines in place.
func pruneLines(lines []polyline) []polyline {
	subs := lines[:0]
	for _, l := range lines {
		pts := slices.Compact(l.pts)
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
			minX, minY = min(minX, v.x), min(minY, v.y)
			maxX, maxY = max(maxX, v.x), max(maxY, v.y)
		}
	}
	if minX > maxX || minY > maxY {
		return image.Rectangle{}
	}
	clamp := func(v float64) int { return int(max(-1<<30, min(1<<30, v))) }
	return image.Rect(clamp(math.Floor(minX)), clamp(math.Floor(minY)), clamp(math.Ceil(maxX)), clamp(math.Ceil(maxY)))
}

// cvCover is the antialiased coverage (0-1) of a shape in r, row by row.
// What isn't 0 in the row y from the top is in [span[2y], span[2y+1]).
type cvCover struct {
	r      image.Rectangle
	a      []float32
	span   []int32
	offset []int32 // start of each span in a when packed for the cache
}

var cvCovers = sync.Pool{New: func() any { return new(cvCover) }}

func newCover(r image.Rectangle) *cvCover {
	c := cvCovers.Get().(*cvCover)
	c.r = r
	c.a = zeroFloats(c.a, r.Dx()*r.Dy())
	c.span = slices.Grow(c.span[:0], 2*r.Dy())[:2*r.Dy()]
	clear(c.span)
	return c
}

// release returns the coverage to the pool; it is unusable then.
func (c *cvCover) release() {
	if cap(c.a) <= cvMaxFloats && cap(c.span) <= 1<<17 {
		cvCovers.Put(c)
	}
}

// row returns the covered span of row y and its bounds relative to r.
func (c *cvCover) row(y int) (row []float32, lo, hi int) {
	y -= c.r.Min.Y
	lo, hi = int(c.span[2*y]), int(c.span[2*y+1])
	start := y*c.r.Dx() + lo
	if c.offset != nil {
		start = int(c.offset[y])
	}
	return c.a[start : start+hi-lo], lo, hi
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
		at := 2 * (y - c.r.Min.Y)
		a, b := int(c.span[at]), int(c.span[at+1])
		start := (y-c.r.Min.Y)*c.r.Dx() + dx + lo
		to := c.a[start : start+len(from)]
		for i, v := range from {
			to[i] = max(to[i], v)
		}
		if a < b {
			lo, hi = min(lo, a-dx), max(hi, b-dx)
		}
		c.span[at], c.span[at+1] = int32(lo+dx), int32(hi+dx)
	}
}

// cvEdge is an edge of a polygon on the sample lines it crosses.
type cvEdge struct {
	x0, y0, slope float64
	end           int32 // the first line past it
	dir           int32
	next          int32 // the next edge that starts on the same line
}

func (e *cvEdge) at(y float64) float64 {
	return e.x0 + (y-e.y0)*e.slope
}

// cvCrossing is the sortable part of an active edge. The edge geometry stays
// in place as crossings move past one another.
type cvCrossing struct {
	x         float64
	edge, dir int32
}

// cvRaster is the working memory of rasterize.
type cvRaster struct {
	edges  []cvEdge
	active []cvCrossing
	pairs  [][2]int32 // the two edges of each visible span
	starts []int32    // first edge index + 1 on each line, 0 if none
	diff   []float32
}

var cvRasters = sync.Pool{New: func() any { return new(cvRaster) }}

func (z *cvRaster) release() {
	if cap(z.edges) <= 1<<16 && cap(z.starts) <= 1<<20 && cap(z.diff) <= 1<<17 {
		cvRasters.Put(z)
	}
}

// orderedUntil finds a run of sample lines with the same crossings in
// the same order. Two straight edges ordered at both ends stay ordered
// in between, so the winding and span boundaries can be reused.
func (z *cvRaster) orderedUntil(active []cvCrossing, l, end int, oy float64) int {
	stop := l + 1
	for stop < end && z.starts[stop] == 0 {
		stop++
	}
	if stop <= l+2 {
		return l + 1
	}
	for _, hit := range active {
		stop = min(stop, int(z.edges[hit.edge].end))
	}
	last := oy + (float64(stop)-0.5)/cvSubsamples
	prev := math.Inf(-1)
	for _, hit := range active {
		x := z.edges[hit.edge].at(last)
		if x < prev {
			return l + 1
		}
		prev = x
	}
	return stop
}

// rasterize returns the coverage of the polygons in r. Each polygon is
// implicitly closed. The coverage of simple shapes is exact; of others, a row
// is sampled on cvSubsamples lines, on each of which it is exact.
func (shape cvShape) rasterize(evenOdd bool, r image.Rectangle) *cvCover {
	polys := shape.polys
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return newCover(image.Rectangle{})
	}
	if !shape.sampled {
		if cov, ok := rasterizeExact(polys, r); ok {
			return cov
		}
	}
	cov := newCover(r)
	z := cvRasters.Get().(*cvRaster)
	defer z.release()

	// The edges, by the line they start on.
	const lim = 1 << 24 // keeps far-away coordinates finite and exact enough
	clampc := func(v float64) float64 { return max(-lim, min(lim, v)) }
	z.edges, z.active = z.edges[:0], z.active[:0]
	z.starts = slices.Grow(z.starts[:0], h*cvSubsamples)[:h*cvSubsamples]
	clear(z.starts)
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
			z.edges = append(z.edges, cvEdge{x0: x0 - ox, y0: y0, slope: (x1 - x0) / (y1 - y0), end: int32(to), dir: dir, next: z.starts[l] - 1})
			z.starts[l] = int32(len(z.edges))
		}
	}
	if len(z.edges) == 0 {
		return cov
	}

	z.diff = slices.Grow(z.diff[:0], w+1)[:w+1]
	diff := z.diff
	var acc []float32 // accumulate partial pixels directly in the output row
	clear(diff)
	active := z.active
	rowSpan := func(from, to float64, lo, hi int) (int, int) {
		const inv = float32(1.0 / cvSubsamples)
		xa, xb := max(from, 0), min(to, float64(w))
		if xb <= xa {
			return lo, hi
		}
		ia, ib := int(xa), int(xb)
		if ia == ib {
			acc[ia] += float32(xb-xa) * inv
		} else {
			acc[ia] += float32(float64(ia+1)-xa) * inv
			diff[ia+1] += inv
			diff[ib] -= inv
			if ib < w {
				acc[ib] += float32(xb-float64(ib)) * inv
			}
		}
		return min(lo, ia), max(hi, ib+1)
	}
	windingMask := int32(-1)
	if evenOdd {
		windingMask = 1
	}
	for row := first / cvSubsamples; row*cvSubsamples < last; row++ {
		lo, hi := w, 0
		acc = cov.a[row*w : row*w+w]
		end := (row + 1) * cvSubsamples
		for l := row * cvSubsamples; l < end; {
			for i := z.starts[l] - 1; i >= 0; i = z.edges[i].next {
				active = append(active, cvCrossing{edge: i, dir: z.edges[i].dir})
			}
			// Two opposite edges enclose a single span. Stay on them
			// until either ends or another edge starts.
			if len(active) == 2 && (evenOdd || active[0].dir != active[1].dir) {
				a, b := &z.edges[active[0].edge], &z.edges[active[1].edge]
				stop := min(end, int(a.end), int(b.end))
				if l < stop {
					for {
						sy := oy + (float64(l)+0.5)/cvSubsamples
						x1, x2 := a.at(sy), b.at(sy)
						lo, hi = rowSpan(min(x1, x2), max(x1, x2), lo, hi)
						l++
						if l >= stop || z.starts[l] != 0 {
							break
						}
					}
					continue
				}
			}
			// Where the edges cross the line, from left to right: they are
			// mostly in the order they had on the line before.
			sy := oy + (float64(l)+0.5)/cvSubsamples
			k := 0
			for _, hit := range active {
				edge := &z.edges[hit.edge]
				if int(edge.end) <= l {
					continue
				}
				hit.x = edge.at(sy)
				j := k
				for ; j > 0 && active[j-1].x > hit.x; j-- {
					active[j] = active[j-1]
				}
				active[j] = hit
				k++
			}
			active = active[:k]
			stop := z.orderedUntil(active, l, end, oy)
			z.pairs = z.pairs[:0]
			var wind int32
			var from cvCrossing
			for _, hit := range active {
				before := wind
				wind += hit.dir
				if wind&windingMask != 0 {
					if before&windingMask == 0 {
						from = hit
					}
					continue
				}
				// A crossing changes wind by one, so this ends an inside span.
				lo, hi = rowSpan(from.x, hit.x, lo, hi)
				if stop > l+1 {
					z.pairs = append(z.pairs, [2]int32{from.edge, hit.edge})
				}
			}
			l++
			for ; l < stop; l++ {
				sy := oy + (float64(l)+0.5)/cvSubsamples
				for _, pair := range z.pairs {
					lo, hi = rowSpan(z.edges[pair[0]].at(sy), z.edges[pair[1]].at(sy), lo, hi)
				}
			}
		}
		if lo >= hi {
			continue
		}
		hi = min(hi, w)
		line, df := acc[lo:hi], diff[lo:hi]
		run := float32(0)
		for x := range line {
			run += df[x]
			line[x] = min(run+line[x], 1)
		}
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
