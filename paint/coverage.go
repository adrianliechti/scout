package paint

import (
	"image"
	"math"
)

// coverage rasterizes lines into how much of each pixel they cover: the
// signed areas their edges cover are accumulated along each row, as font
// rasterizers do, into windings.
type coverage struct {
	x0, y0, w, h int
	acc          []float32 // rows of w+2 cells
	lo, hi       []int32   // the cells of each row that edges cover
	row          []uint8
}

// reset starts a shape in the pixels of b.
func (z *coverage) reset(b image.Rectangle) {
	z.x0, z.y0, z.w, z.h = b.Min.X, b.Min.Y, b.Dx(), b.Dy()
	if n := (z.w + 2) * z.h; cap(z.acc) < n {
		z.acc = make([]float32, n)
	} else {
		z.acc = z.acc[:n] // (cleared as it is read)
	}
	if cap(z.lo) < z.h {
		z.lo, z.hi = make([]int32, z.h), make([]int32, z.h)
	}
	z.lo, z.hi = z.lo[:z.h], z.hi[:z.h]
	for i := range z.lo {
		z.lo[i], z.hi[i] = math.MaxInt32, 0
	}
	if cap(z.row) < z.w {
		z.row = make([]uint8, z.w)
	}
	z.row = z.row[:z.w]
}

// add adds the edges of lines in pixels, each closed.
func (z *coverage) add(p lines) {
	for _, s := range p.subs {
		n := len(s.pts)
		if n < 2 {
			continue
		}
		a := s.pts[n-1]
		for _, b := range s.pts {
			z.edge(a[0], a[1], b[0], b[1])
			a = b
		}
	}
}

// edge adds an edge: what is beyond the left side counts for all of the
// row, beyond the right for none of it.
func (z *coverage) edge(x0, y0, x1, y1 float64) {
	x0, x1 = x0-float64(z.x0), x1-float64(z.x0)
	y0, y1 = y0-float64(z.y0), y1-float64(z.y0)
	dir := float32(1)
	if y0 > y1 {
		x0, y0, x1, y1, dir = x1, y1, x0, y0, -1
	}
	h, w := float64(z.h), float64(z.w)
	if y0 == y1 || y1 <= 0 || y0 >= h || !(y1-y0 < 1e9) {
		return
	}
	k := (x1 - x0) / (y1 - y0)
	if y0 < 0 {
		x0, y0 = x0-y0*k, 0
	}
	if y1 > h {
		x1, y1 = x0+(h-y0)*k, h
	}
	// cut where it crosses the sides
	cut := func(side float64) float64 { return min(max(y0+(side-x0)/k, y0), y1) }
	clamp := func(x float64) float64 { return min(max(x, 0), w) }
	if x0 >= 0 && x0 <= w && x1 >= 0 && x1 <= w {
		z.inside(x0, y0, x1, y1, k, dir)
		return
	}
	if k == 0 {
		z.inside(clamp(x0), y0, clamp(x0), y1, 0, dir)
		return
	}
	ya, yb := cut(0), cut(w)
	if ya > yb {
		ya, yb = yb, ya
	}
	at := func(y float64) float64 { return x0 + (y-y0)*k }
	if ya > y0 {
		x := clamp(at((y0 + ya) / 2))
		z.inside(x, y0, x, ya, 0, dir)
	}
	if yb > ya {
		z.inside(clamp(at(ya)), ya, clamp(at(yb)), yb, k, dir)
	}
	if y1 > yb {
		x := clamp(at((yb + y1) / 2))
		z.inside(x, yb, x, y1, 0, dir)
	}
}

func (z *coverage) inside(x0, y0, x1, y1, k float64, dir float32) {
	stride := z.w + 2
	x := x0
	for y := int(y0); y < z.h && float64(y) < y1; y++ {
		dy := min(float64(y+1), y1) - max(float64(y), y0)
		xn := min(max(x+k*dy, 0), float64(z.w))
		d := float32(dy) * dir
		xa, xb := x, xn
		if xa > xb {
			xa, xb = xb, xa
		}
		i0, i1 := int(xa), int(math.Ceil(xb))
		row := z.acc[y*stride:][:stride]
		z.lo[y] = min(z.lo[y], int32(i0))
		z.hi[y] = max(z.hi[y], int32(max(i1, i0+1)+1))
		if i1 <= i0+1 {
			m := float32((x+xn)/2 - float64(i0))
			row[i0] += d * (1 - m)
			row[i0+1] += d * m
		} else {
			s := float32(1 / (xb - xa))
			f0 := float32(xa - float64(i0))
			f1 := float32(xb - float64(i1-1))
			a0 := .5 * s * (1 - f0) * (1 - f0)
			am := .5 * s * f1 * f1
			row[i0] += d * a0
			if i1 == i0+2 {
				row[i0+1] += d * (1 - a0 - am)
			} else {
				a1 := s * (1.5 - f0)
				row[i0+1] += d * (a1 - a0)
				for i := i0 + 2; i < i1-1; i++ {
					row[i] += d * s
				}
				a2 := a1 + float32(i1-i0-3)*s
				row[i1-1] += d * (1 - a2 - am)
			}
			row[i1] += d * am
		}
		x = xn
	}
}

// rows calls f with the coverage of each row's pixels from x on, and
// clears the shape.
func (z *coverage) rows(evenOdd bool, f func(x, y int, cov []uint8)) {
	stride := z.w + 2
	for y := range z.h {
		lo, hi := int(z.lo[y]), min(int(z.hi[y]), stride)
		if lo >= hi {
			continue
		}
		acc := z.acc[y*stride:][lo:hi]
		out := z.row[:min(hi, z.w)-lo]
		var sum float32
		some := uint8(0)
		for i := range out {
			sum += acc[i]
			a := sum
			if a < 0 {
				a = -a
			}
			if evenOdd {
				if a > 1 {
					if a -= float32(int(a/2)) * 2; a > 1 {
						a = 2 - a
					}
				}
			} else if a > 1 {
				a = 1
			}
			v := uint8(a*255 + .5)
			out[i] = v
			some |= v
		}
		clear(acc)
		if some != 0 {
			f(z.x0+lo, z.y0+y, out)
		}
	}
}

// pixelRect reports whether a single subpath traces its pixel-aligned
// bounds once. Filling also closes an open subpath.
func (ls lines) pixelRect(r frect, bounds image.Rectangle) bool {
	if len(ls.subs) != 1 || r.x0 != float64(bounds.Min.X) || r.y0 != float64(bounds.Min.Y) ||
		r.x1 != float64(bounds.Max.X) || r.y1 != float64(bounds.Max.Y) {
		return false
	}
	p := ls.subs[0].pts
	if len(p) == 5 && p[4] == p[0] {
		p = p[:4]
	}
	if len(p) != 4 {
		return false
	}
	a, b, c, d := p[0], p[1], p[2], p[3]
	return a[1] == b[1] && b[0] == c[0] && c[1] == d[1] && d[0] == a[0] ||
		a[0] == b[0] && b[1] == c[1] && c[0] == d[0] && d[1] == a[1]
}

// fillRows gives f the covered rows of a fill. For pixel rectangles all
// rows share the same coverage and f must leave it unchanged.
func (z *coverage) fillRows(ls lines, area image.Rectangle, rect, evenOdd bool, f func(x, y int, cov []uint8)) {
	if !rect {
		// Vertical edges have the same x in every row. Splitting at a
		// row boundary leaves coverage unchanged. A sloping edge would
		// accumulate different rounding errors if restarted midway.
		const cells = 128 << 10 // 512 KiB of winding values
		h := area.Dy()
		if rows := max(1, cells/(area.Dx()+2)); h > rows && ls.orthogonal(cells/8) {
			h = rows
		}
		for area.Min.Y < area.Max.Y {
			band := area
			band.Max.Y = min(area.Min.Y+h, area.Max.Y)
			z.reset(band)
			z.add(ls)
			z.rows(evenOdd, f)
			area.Min.Y = band.Max.Y
		}
		return
	}
	if cap(z.row) < area.Dx() {
		z.row = make([]uint8, area.Dx())
	}
	z.row = z.row[:area.Dx()]
	for i := range z.row {
		z.row[i] = 255
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		f(area.Min.X, y, z.row)
	}
}

// orthogonal checks all edges, including the closing one. Bound the
// work of visiting the same path for each band.
func (ls lines) orthogonal(limit int) bool {
	for _, s := range ls.subs {
		if limit -= len(s.pts) + 1; limit < 0 {
			return false
		}
		if len(s.pts) < 2 {
			continue
		}
		a := s.pts[len(s.pts)-1]
		for _, b := range s.pts {
			if a[0] != b[0] && a[1] != b[1] {
				return false
			}
			a = b
		}
	}
	return true
}
