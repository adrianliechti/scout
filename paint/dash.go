package paint

import (
	"image"
	"image/color"
	"math"
	"slices"
	"sort"

	"github.com/adrianliechti/scout/layout"
)

// Dashed and dotted lines, as Blink's GraphicsContext and StyledStrokeData
// draw them: dashes two (thin lines: three) times as long as the line is
// thick, gaps as long as it (thin: twice) and stretched so that the line
// starts and ends with a dash; dots at both ends, square ones up to a
// thickness of 3 pixels.

// dashGap returns the gap between dashes of a line length long that comes
// nearest to gap.
func dashGap(length, dash, gap float64) float64 {
	few := math.Floor((length + gap) / (dash + gap))
	many := few + 1
	g0 := (length - few*dash) / (few - 1)
	g1 := (length - many*dash) / (many - 1)
	if g1 <= 0 || math.Abs(g0-gap) < math.Abs(g1-gap) {
		return g0
	}
	return g1
}

// dashes calls f with the dashes [from, to) of a line length long and w
// thick, or the centers of its dots (round; from == to): those that reach
// into the part of the line from lo to hi, and maybe some next to it (the
// lines beside a page may be as long as the page, and are painted in tiles).
func dashes(length, w float64, dotted bool, lo, hi float64, f func(from, to float64)) (round bool) {
	if length <= 0 || w <= 0 {
		return false
	}
	run := func(at, step, end float64, f func(at float64)) {
		if !(step < length) { // (also where there is room for one only)
			step = length + 1
		}
		k := math.Max(0, math.Floor((lo-at)/step)-1)
		for end = math.Min(end, hi+step); at+k*step < end; k++ {
			f(at + k*step)
		}
	}
	if dotted && w > 3 {
		if length < 2*w {
			f(length/2, length/2)
			return true
		}
		step := dashGap(length, w, w) + w
		run(w/2, step, length-w/2+0.05, func(at float64) { f(at, at) })
		return true
	}
	dash, gap := w, w
	if dotted {
		// (whole dots and gaps: the first and the last take up the rest)
		from, to := squareDots(int(math.Round(length)), int(math.Round(w)), f)
		run(from, dash+gap, to, func(at float64) { f(at, math.Min(to, at+dash)) })
		return false
	}
	if dash, gap = 2*w, w; w < 3 {
		dash, gap = 3*w, 2*w
	}
	switch two := 2*dash + gap; {
	case length <= 2*dash:
		f(0, length)
		return false
	case length <= two:
		dash, gap = dash*length/two, gap*length/two
	default:
		gap = dashGap(length, dash, gap)
	}
	run(0, dash+gap, length-0.01, func(at float64) { f(at, math.Min(length, at+dash)) })
	return false
}

// squareDots draws the dots at the ends of a thin dotted line that have to
// be larger, or further from the next, for all to be whole, and returns
// where those between them start and end.
func squareDots(length, w int, f func(from, to float64)) (float64, float64) {
	start, end := false, false
	grow0, off0, grow1, off1 := 0, 0, 0, 0
	m4, m6 := length%4, length%6
	switch {
	case w == 1 && length%2 == 0 || w == 3 && m6 == 0:
		start, grow0, off0 = true, 1, 1
	case w == 2 && (m4 == 0 || m4 == 1) || w == 3 && (m6 == 1 || m6 == 2):
		start, off0 = true, -1
	case w == 2 && m4 == 3 || w == 3 && (m6 == 4 || m6 == 5):
		start, off0 = true, 1
	}
	switch {
	case w == 2 && m4 == 0 || w == 3 && m6 == 1:
		end, off1 = true, -1
	case w == 3 && m6 == 5:
		end, off1 = true, 1
	case w == 3 && m6 == 0:
		end, grow1, off1 = true, 1, 1
	}
	from, to := 0, length
	if start {
		f(0, float64(min(length, w+grow0)))
		from = 2*w + off0
	}
	if end {
		f(float64(max(0, length-w-grow1)), float64(length))
		to = length - (w + grow1 + off1)
	}
	return float64(from), float64(to)
}

// dashedLine adds the dashes or dots of a line that fills the rectangle o
// in its length (along: horizontally) to a path: those that show in clip.
func (pa *path) dashedLine(o frect, along, dotted bool, clip image.Rectangle) {
	length, w := o.h(), o.w()
	lo, hi := float64(clip.Min.Y)-o.y0, float64(clip.Max.Y)-o.y0
	if along {
		length, w = w, length
		lo, hi = float64(clip.Min.X)-o.x0, float64(clip.Max.X)-o.x0
	}
	rect := func(from, to float64) frect {
		if along {
			return frect{o.x0 + from, o.y0, o.x0 + to, o.y1}
		}
		return frect{o.x0, o.y0 + from, o.x1, o.y0 + to}
	}
	dashes(length, w, dotted, lo, hi, func(from, to float64) {
		if from == to {
			pa.ellipse(rect(from-w/2, from+w/2), false)
			return
		}
		pa.roundRect(rect(from, to), radii{}, false)
	})
}

// dashedRect paints the dashed or dotted sides of a border without rounded
// corners, all in the color c.
func (p *painter) dashedRect(dst *image.RGBA, o frect, bw [4]float64, dotted [4]bool, c color.NRGBA) {
	var pa path
	for i, w := range bw {
		if w <= 0 {
			continue
		}
		pa.dashedLine(borderStrip(o, bw, i), i == layout.Top || i == layout.Bottom, dotted[i], dst.Bounds())
		if c.A == 255 {
			p.fillPath(dst, &pa, c)
			pa = path{}
		}
	}
	p.fillPath(dst, &pa, c) // (where sides overlap, once)
}

// dashedRing adds the dashes or dots of a line w thick along a rounded
// rectangle, from the end of its first corner clockwise, to a path; clipped
// says that dashes are clipped to the line: they are wider then. Only
// those that may show in clip are added.
func (pa *path) dashedRing(r frect, rad radii, w float64, dotted, clipped bool, clip image.Rectangle) {
	var line path
	line.roundRect(r, rad, false)
	pts, length := line.outline()
	if length <= 0 || w <= 0 {
		return
	}
	dash, gap, round := 2*w, w, dotted && w > 3
	switch {
	case dotted:
		dash = w
	case w < 3:
		dash, gap = 3*w, 2*w
	}
	n := math.Floor(length / (dash + gap))
	g0, g1 := length/n-dash, length/(n+1)-dash
	if gap0 := gap; n >= 1 && (g1 <= 0 || math.Abs(g0-gap0) < math.Abs(g1-gap0)) {
		gap = g0
	} else {
		gap = g1
	}
	if gap <= 0 {
		gap = 0
	}
	rd := w / 2
	if clipped {
		w *= 1.2
	}
	at := func(d float64) (x, y, nx, ny float64) {
		i := sort.Search(len(pts), func(i int) bool { return pts[i].d > d })
		i = min(max(i, 1), len(pts)-1)
		a, b := pts[i-1], pts[i]
		l := b.d - a.d
		t := math.Min(1, (d-a.d)/l)
		return a.x + (b.x-a.x)*t, a.y + (b.y-a.y)*t, -(b.y - a.y) / l, (b.x - a.x) / l
	}
	reach := dash + w
	near := frect{float64(clip.Min.X) - reach, float64(clip.Min.Y) - reach, float64(clip.Max.X) + reach, float64(clip.Max.Y) + reach}
	for d := 0.0; d < length-0.01; d += dash + gap {
		x, y, _, _ := at(d)
		if !near.has(x, y) {
			continue
		}
		if round {
			pa.ellipse(frect{x - rd, y - rd, x + rd, y + rd}, false)
			continue
		}
		// the dash: out along one side of the line, back along the other
		end := math.Min(length, d+dash)
		stops := []float64{d}
		for _, p := range pts {
			if p.d > d+0.01 && p.d < end-0.01 {
				stops = append(stops, p.d-0.005, p.d+0.005)
			}
		}
		stops = append(stops, end-0.001)
		for i, s := range stops {
			x, y, nx, ny := at(s)
			if x, y = x-nx*w/2, y-ny*w/2; i == 0 {
				pa.moveTo(x, y)
			} else {
				pa.lineTo(x, y)
			}
		}
		for _, s := range slices.Backward(stops) {
			x, y, nx, ny := at(s)
			pa.lineTo(x+nx*w/2, y+ny*w/2)
		}
		pa.close()
	}
}

// linePoint is a point of a path cut into lines, d from its start.
type linePoint struct{ x, y, d float64 }

// outline returns the points of a path's first contour, cut into lines,
// and its length.
func (pa path) outline() (pts []linePoint, length float64) {
	add := func(x, y float64) {
		if n := len(pts); n > 0 {
			l := math.Hypot(x-pts[n-1].x, y-pts[n-1].y)
			if l < 1e-6 {
				return
			}
			length += l
		}
		pts = append(pts, linePoint{x, y, length})
	}
	for _, op := range pa.flattened(0.02).ops {
		switch op.kind {
		case 0, 1:
			add(op.p[0][0], op.p[0][1])
		case 4:
			if len(pts) > 0 {
				add(pts[0].x, pts[0].y)
			}
			return pts, length
		}
	}
	return pts, length
}
