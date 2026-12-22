package paint

import (
	"image"
	"image/color"
	"math"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/layout"
)

// Outlines: around a box, or around all that an inline box has in its lines
// as one shape. A focus ring (outline-style: auto) is 2px wide on the edge
// of what it is around, or on its border, in the outline's color, with 1px
// of white or black around it that has it stand out from the page.

// outlineItem paints the outline of b.
func (p *painter) outlineItem(dst *image.RGBA, b *layout.Box) {
	ol := &b.Style.Outline
	if ol.Color.A == 0 {
		return
	}
	rects := b.OutlineRects()
	if len(rects) == 0 {
		return
	}
	snapped := make([]frect, 0, len(rects))
	for _, r := range rects {
		sr := p.frect(b, r).snap()
		snapped = append(snapped, frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)})
	}
	rad := p.boxRadii(b.Style, rects[0].W, rects[0].H, true, true)
	if ol.Auto {
		p.focusRing(dst, b, snapped, rad)
		return
	}
	if len(snapped) == 1 {
		p.outline(dst, b, snapped[0], rad)
		return
	}
	w, off := math.Max(1, math.Floor(ol.Width*p.s)), ol.Offset*p.s
	shapes := rectShapes(snapped, off+w) // (the outer edge: narrower gaps are not seen)
	if shapes == nil || ol.Style != layout.BorderSolid && ol.Style != layout.BorderDouble {
		// (in another style, around each)
		for _, r := range snapped {
			p.outline(dst, b, r, radii{})
		}
		return
	}
	c := p.col(ol.Color)
	r := spreadRadii(rad, off+w)[0][0]
	if ol.Style == layout.BorderDouble {
		t := math.Max(1, math.Round(w/3))
		p.fillRing(dst, shapes, -t, 0, r, c)
		p.fillRing(dst, shapes, -w, t-w, r, c)
		return
	}
	p.fillRing(dst, shapes, -w, 0, r, c)
}

// focusRing paints a focus ring around rects.
func (p *painter) focusRing(dst *image.RGBA, b *layout.Box, rects []frect, rad radii) {
	st := b.Style
	native := nativeControl(b)
	// it takes up to a pixel of the border
	least := 1.0
	for _, w := range b.Border {
		least = math.Min(least, w)
	}
	if native && selfPainted(b.Node) || b.IsInline() {
		least = 0
	}
	off := st.Outline.Offset - least
	around := color.NRGBA{255, 255, 255, 255}
	if st.Outline.Dark {
		around = color.NRGBA{16, 16, 16, 255}
	}
	corner := 3 * p.s
	if native {
		t, _ := attr(b.Node, "type")
		switch t = strings.ToLower(strings.TrimSpace(t)); {
		case b.Node.Data == "input" && t == "radio":
			corner, rad = math.Inf(1), radii{}
		case b.Node.Data == "input" && t != "range" && t != "file", b.Node.Data == "textarea", b.Node.Data == "button":
			corner = 2 * p.s
		}
	}
	at := off * p.s
	if len(rects) > 1 {
		if shapes := rectShapes(rects, at); shapes != nil {
			r := math.Max(corner, rad[0][0]+st.Outline.Offset*p.s)
			p.fillRing(dst, shapes, 0, 2*p.zs(st), r-p.zs(st), p.col(around))
			p.fillRing(dst, shapes, -p.s, p.s, r, p.col(st.Outline.Color))
			return
		}
	}
	for _, r := range rects {
		mid := r.inset(-at, -at, -at, -at)
		if mid.x1-mid.x0 < 0 || mid.y1-mid.y0 < 0 {
			continue
		}
		cr := spreadRadii(rad, st.Outline.Offset*p.s)
		w, h := mid.x1-mid.x0, mid.y1-mid.y0
		fit := 1.0
		for i := range cr {
			for j := range cr[i] {
				cr[i][j] = math.Max(cr[i][j], math.Min(corner, math.Min(w, h)/2))
			}
		}
		for i := range cr { // (corners that meet share the side)
			next := cr[(i+1)%4]
			side, a, z := w, cr[i][0], next[0]
			if i%2 == 1 {
				side, a, z = h, cr[i][1], next[1]
			}
			if a+z > side {
				fit = math.Min(fit, side/(a+z))
			}
		}
		for i := range cr {
			cr[i][0], cr[i][1] = cr[i][0]*fit, cr[i][1]*fit
		}
		ring := func(in, out float64, cr radii, c color.NRGBA) {
			var pa path
			pa.roundRect(mid.inset(-out, -out, -out, -out), grow(cr, out), false)
			if hole := mid.inset(-in, -in, -in, -in); !hole.empty() {
				pa.roundRect(hole, grow(cr, in), true)
			}
			p.fillPath(dst, &pa, p.col(c))
		}
		ring(0, 2*p.zs(st), grow(cr, -p.zs(st)), around)
		ring(-p.s, p.s, cr, st.Outline.Color)
	}
}

// grow returns the radii of a curve d outside one with radii r.
func grow(r radii, d float64) radii {
	for i := range r {
		for j := range r[i] {
			r[i][j] = math.Max(0, r[i][j]+d)
		}
	}
	return r
}

// rectShapes returns the outlines of the union of rects, each grown by d
// first: closed lines of horizontal and vertical edges in turn, with the
// inside on the right. nil: too many.
func rectShapes(rects []frect, d float64) [][][2]float64 {
	if len(rects) > 200 {
		return nil
	}
	var xs, ys []float64
	in := make([]frect, 0, len(rects))
	for _, r := range rects {
		if r = r.inset(-d, -d, -d, -d); r.empty() {
			continue
		}
		in = append(in, r)
		xs, ys = append(xs, r.x0, r.x1), append(ys, r.y0, r.y1)
	}
	if len(in) == 0 {
		return [][][2]float64{}
	}
	slices.Sort(xs)
	slices.Sort(ys)
	xs, ys = slices.Compact(xs), slices.Compact(ys)
	// the cells of the grid that the edges make, with a margin
	w, h := len(xs)+1, len(ys)+1
	cells := make([]bool, w*h)
	for _, r := range in {
		i0, _ := slices.BinarySearch(xs, r.x0)
		i1, _ := slices.BinarySearch(xs, r.x1)
		j0, _ := slices.BinarySearch(ys, r.y0)
		j1, _ := slices.BinarySearch(ys, r.y1)
		for j := j0; j < j1; j++ {
			for i := i0; i < i1; i++ {
				cells[(j+1)*w+i+1] = true
			}
		}
	}
	at := func(i, j int) bool { return cells[(j+1)*w+i+1] } // the cell right of xs[i], below ys[j]
	// follow the edges from each corner where one goes right with a cell
	// below and none above
	seen := map[[2]int]bool{}
	var out [][][2]float64
	for j := 0; j < len(ys); j++ {
		for i := 0; i < len(xs); i++ {
			if !at(i, j) || at(i, j-1) || seen[[2]int{i, j}] {
				continue
			}
			var line [][2]float64
			x, y, dir := i, j, 0 // right, down, left, up
			for {
				if dir == 0 {
					if seen[[2]int{x, y}] {
						break
					}
					seen[[2]int{x, y}] = true
				}
				switch dir {
				case 0:
					x++
				case 1:
					y++
				case 2:
					x--
				case 3:
					y--
				}
				// the cells ahead, on the left and on the right
				var l, r bool
				switch dir {
				case 0:
					l, r = at(x, y-1), at(x, y)
				case 1:
					l, r = at(x, y), at(x-1, y)
				case 2:
					l, r = at(x-1, y), at(x-1, y-1)
				case 3:
					l, r = at(x-1, y-1), at(x, y-1)
				}
				switch {
				case !r: // around the corner
					dir = (dir + 1) % 4
				case l:
					dir = (dir + 3) % 4
				default:
					continue
				}
				line = append(line, [2]float64{xs[x], ys[y]})
			}
			if len(line) >= 4 {
				out = append(out, line)
			}
		}
	}
	return out
}

// fillRing paints what is between shapes grown by from and by to, their
// corners rounded by r.
func (p *painter) fillRing(dst *image.RGBA, shapes [][][2]float64, from, to, r float64, c color.NRGBA) {
	var pa path
	for _, s := range shapes {
		pa.shape(s, to, r, false)
		pa.shape(s, from, r, true)
	}
	p.fillPath(dst, &pa, c)
}

// shape adds a line of rectShapes, d outside, with corners rounded by r at
// the line itself.
func (pa *path) shape(s [][2]float64, d, r float64, rev bool) {
	n := len(s)
	sign := func(v float64) float64 {
		switch {
		case v > 0:
			return 1
		case v < 0:
			return -1
		}
		return 0
	}
	type corner struct{ in, at, out [2]float64 }
	cs := make([]corner, n)
	for i, v := range s {
		a, b := s[(i+n-1)%n], s[(i+1)%n]
		// the ways the edges go; the outside is on their left
		ux, uy := sign(v[0]-a[0]), sign(v[1]-a[1])
		wx, wy := sign(b[0]-v[0]), sign(b[1]-v[1])
		at := [2]float64{v[0] + d*(uy+wy), v[1] - d*(ux+wx)}
		cr := r
		if r > 0 {
			la, lb := math.Abs(v[0]-a[0])+math.Abs(v[1]-a[1]), math.Abs(b[0]-v[0])+math.Abs(b[1]-v[1])
			cr = math.Min(r, math.Min(la, lb)/2)
			if ux*wy-uy*wx > 0 { // (turns right: a corner of the shape)
				cr += d
			} else {
				cr -= d
			}
			cr = math.Max(0, cr)
		}
		cs[i] = corner{[2]float64{at[0] - cr*ux, at[1] - cr*uy}, at, [2]float64{at[0] + cr*wx, at[1] + cr*wy}}
	}
	for k := range cs {
		c := cs[k]
		if rev {
			c = cs[n-1-k]
			c.in, c.out = c.out, c.in
		}
		if k == 0 {
			pa.moveTo(c.in[0], c.in[1])
		} else {
			pa.lineTo(c.in[0], c.in[1])
		}
		if c.in != c.at {
			pa.cubeTo(c.in[0]+(c.at[0]-c.in[0])*kappa, c.in[1]+(c.at[1]-c.in[1])*kappa,
				c.out[0]+(c.at[0]-c.out[0])*kappa, c.out[1]+(c.at[1]-c.out[1])*kappa, c.out[0], c.out[1])
		}
	}
	pa.close()
}
