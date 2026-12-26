package browser

import (
	"image"
	"math"
)

// The coverage of simple shapes, computed from their areas instead of on
// sample lines (rasterize): what charts draw thousands of are discs, their
// outlines and rectangles.

// convexTurn returns 1 or -1 for a convex polygon, by the sign of its area,
// and 0 for any other.
func convexTurn(p []vec) int {
	n := len(p)
	if n < 3 {
		return 0
	}
	turn, flipsX, flipsY := 0, 0, 0
	var last vec // the last edge
	for i := n - 1; i >= 0; i-- {
		if last = p[(i+1)%n].sub(p[i]); last.x != 0 || last.y != 0 {
			break
		}
	}
	// the last directions that were not level or upright
	var sx, sy float64
	for i := n - 1; i >= 0 && (sx == 0 || sy == 0); i-- {
		e := p[(i+1)%n].sub(p[i])
		if sx == 0 {
			sx = e.x
		}
		if sy == 0 {
			sy = e.y
		}
	}
	for i := range p {
		j := i + 1
		if j == n {
			j = 0
		}
		e := p[j].sub(p[i])
		if e.x == 0 && e.y == 0 {
			continue
		}
		switch c := last.cross(e); {
		case c > 0:
			if turn < 0 {
				return 0
			}
			turn = 1
		case c < 0:
			if turn > 0 {
				return 0
			}
			turn = -1
		case c != 0 || last.dot(e) < 0: // NaN, or it goes back
			return 0
		}
		if e.x*sx < 0 {
			flipsX++
		}
		if e.y*sy < 0 {
			flipsY++
		}
		if e.x != 0 {
			sx = e.x
		}
		if e.y != 0 {
			sy = e.y
		}
		last = e
	}
	if flipsX > 2 || flipsY > 2 { // it goes round more than once
		return 0
	}
	return turn
}

// convexInside reports whether the convex polygon b is in the convex polygon
// a, whose turn is given.
func convexInside(b, a []vec, turn int) bool {
	n, step := len(b), 1
	if convexTurn(b) != turn {
		step = n - 1
	}
	at := -1
	for i := range a {
		j := (i + 1) % len(a)
		d := a[j].sub(a[i])
		if d.x == 0 && d.y == 0 {
			continue
		}
		out := vec{d.y, -d.x}.mul(float64(turn)) // away from a
		if at < 0 {
			at = 0
			for k := range b {
				if b[k].dot(out) > b[at].dot(out) {
					at = k
				}
			}
		}
		// the point of b that is farthest out moves round with the edge
		for range n {
			next := (at + step) % n
			if b[next].dot(out) < b[at].dot(out) {
				break
			}
			at = next
		}
		if !(b[at].sub(a[i]).dot(out) <= 0) {
			return false
		}
	}
	return at >= 0
}

// rasterizeExact returns the coverage in r of a convex polygon or of a ring,
// one convex polygon in another that turns the other way. ok is false for
// other shapes and for those that are not in r.
func rasterizeExact(polys [][]vec, r image.Rectangle) (cov *cvCover, ok bool) {
	if len(polys) == 0 || len(polys) > 2 {
		return cov, false
	}
	turn := convexTurn(polys[0])
	if turn == 0 {
		return cov, false
	}
	if len(polys) == 2 {
		if convexTurn(polys[1]) != -turn {
			return cov, false
		}
		switch {
		case convexInside(polys[1], polys[0], turn):
		case convexInside(polys[0], polys[1], -turn):
			turn = -turn
		default:
			return cov, false
		}
	}
	ox, oy, fw, fh := float64(r.Min.X), float64(r.Min.Y), float64(r.Dx()), float64(r.Dy())
	for _, p := range polys {
		for _, v := range p {
			if !(v.x >= ox && v.x <= ox+fw && v.y >= oy && v.y <= oy+fh) {
				return cov, false
			}
		}
	}

	// Accumulate the difference in coverage from each pixel's left
	// neighbour, then turn the differences into coverage in place.
	w, h := r.Dx(), r.Dy()
	cov = newCover(r)
	span := cov.span
	for y := range h {
		span[2*y] = int32(w)
	}
	for _, p := range polys {
		a := p[len(p)-1]
		for _, b := range p {
			from, to, dir := a, b, float64(-turn)
			a = b
			if from.y == to.y {
				continue
			}
			if from.y > to.y {
				from, to, dir = to, from, -dir
			}
			x0, y0, x1, y1 := from.x-ox, from.y-oy, to.x-ox, to.y-oy
			slope := (x1 - x0) / (y1 - y0)
			x, y := x0, y0
			for row := int(y0); y < y1; row++ {
				yn := min(float64(row+1), y1)
				xn := x1
				if yn < y1 {
					xn = max(min(x0, x1), min(max(x0, x1), x0+(yn-y0)*slope))
				}
				d := (yn - y) * dir
				xl, xr := min(x, xn), max(x, xn)
				x, y = xn, yn
				il := int(xl)
				line := cov.a[row*w : (row+1)*w]
				if il == w {
					span[2*row+1] = int32(w)
					continue
				}
				span[2*row] = min(span[2*row], int32(il))
				if fl := float64(il); xr <= fl+1 { // in one pixel
					m := d * ((xl+xr)/2 - fl)
					line[il] += float32(d - m)
					if il+1 < w {
						line[il+1] += float32(m)
					}
					span[2*row+1] = max(span[2*row+1], int32(il+1))
					continue
				}
				// The edge crosses pixels: the part on its right grows by a
				// triangle, trapezoids and what is left.
				ir := int(math.Ceil(xr)) // the pixel after the last
				s := 1 / (xr - xl)
				covered := 0.0 // of the pixel before, times d
				for i := il; i < ir; i++ {
					l, rt := max(xl, float64(i)), min(xr, float64(i+1))
					// the edge is over [l, rt] in this pixel: all of what it
					// went down before is covered, and half of this
					c := (l-xl)*s + (rt-l)*s*(1-((l+rt)/2-float64(i)))
					line[i] += float32(d * (c - covered))
					covered = c
				}
				if ir < w {
					line[ir] += float32(d * (1 - covered))
				}
				span[2*row+1] = max(span[2*row+1], int32(ir))
			}
		}
	}

	for y := range h {
		lo, hi := int(span[2*y]), int(span[2*y+1])
		if lo >= hi {
			span[2*y], span[2*y+1] = 0, 0
			continue
		}
		if hi < w {
			cov.a[y*w+hi] = 0 // the final difference, outside the span
		}
		line, run := cov.a[y*w+lo:y*w+hi], float32(0)
		for i, v := range line {
			run += v
			switch { // (rounding must not make a difference to drawCover)
			case run > 1-1e-5:
				line[i] = 1
			case run > 1e-5:
				line[i] = run
			default:
				line[i] = 0
			}
		}
	}
	return cov, true
}

// strokeRing adds the outline of a closed convex polygon with mitered
// joins: the polygon hw further out, and the one hw further in, the other way
// round. It returns false when that isn't what the outline is.
func (g *cvGeometry) strokeRing(pts []vec, hw, miterLimit float64) bool {
	turn := convexTurn(pts)
	if turn == 0 {
		return false
	}
	n := len(pts)
	ring := g.reserveOutline(2 * n)
	outer, inner := ring[:n:n], ring[n:]
	dir := func(i int) vec {
		d := pts[(i+1)%n].sub(pts[i])
		return d.mul(1 / d.len())
	}
	d0 := dir(n - 1)
	for i, p := range pts {
		d1 := dir(i)
		half := (1 + d0.dot(d1)) / 2 // the square of the cosine of half the turn
		if !(half > 0) || !(1/math.Sqrt(half) <= miterLimit) {
			return false
		}
		// from p to where the lines hw off both sides cross
		off := vec{d0.y + d1.y, -d0.x - d1.x}.mul(hw / (2 * half) * float64(turn))
		// outer goes round with a positive area
		o, in := i, n-1-i
		if turn < 0 {
			o, in = in, o
		}
		outer[o], inner[in] = p.add(off), p.sub(off)
		d0 = d1
	}
	// Where the polygon is too narrow the inner one turns inside out.
	for i := range inner {
		j, a, b := (i+1)%n, n-1-i, n-1-(i+1)%n // (inner[i] belongs to pts[a])
		if turn < 0 {
			a, b = i, j
		}
		if !(inner[j].sub(inner[i]).dot(pts[b].sub(pts[a])) > 0) {
			return false
		}
	}
	g.polys = append(g.polys, outer, inner)
	return true
}
