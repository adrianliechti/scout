package browser

import (
	"cmp"
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

type slowEdge struct {
	x0, y0, x1, y1 float64 // y0 < y1
	dir            int
}

// rasterizeSlow is rasterize written plainly: the coverage of the polygons
// in r, each line sampled on its own.
func rasterizeSlow(polys [][]vec, evenOdd bool, r image.Rectangle) []float32 {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	cov := make([]float32, w*h)
	var edges []slowEdge
	const lim = 1 << 24 // keeps far-away coordinates finite and exact enough
	clampc := func(v float64) float64 { return math.Max(-lim, math.Min(lim, v)) }
	for _, p := range polys {
		for i := range p {
			a, b := p[i], p[(i+1)%len(p)]
			if math.IsNaN(a.x) || math.IsNaN(a.y) || math.IsNaN(b.x) || math.IsNaN(b.y) || a.y == b.y {
				continue
			}
			e := slowEdge{x0: clampc(a.x), y0: clampc(a.y), x1: clampc(b.x), y1: clampc(b.y), dir: 1}
			if e.y0 > e.y1 {
				e.x0, e.y0, e.x1, e.y1, e.dir = e.x1, e.y1, e.x0, e.y0, -1
			}
			if e.y1 <= float64(r.Min.Y) || e.y0 >= float64(r.Max.Y) || e.y0 == e.y1 {
				continue
			}
			edges = append(edges, e)
		}
	}
	if len(edges) == 0 {
		return cov
	}
	slices.SortFunc(edges, func(a, b slowEdge) int { return cmp.Compare(a.y0, b.y0) })
	acc := make([]float32, w+1)
	diff := make([]float32, w+1)
	type xing struct {
		x   float64
		dir int
	}
	var xs []xing
	var active []int
	next := 0
	const inv = float32(1.0 / cvSubsamples)
	ox := float64(r.Min.X)
	for row := r.Min.Y; row < r.Max.Y; row++ {
		top, bottom := float64(row), float64(row+1)
		for next < len(edges) && edges[next].y0 < bottom {
			active = append(active, next)
			next++
		}
		// Drop edges that ended above this row.
		k := 0
		for _, i := range active {
			if edges[i].y1 > top {
				active[k] = i
				k++
			}
		}
		active = active[:k]
		if len(active) == 0 {
			if next >= len(edges) {
				break
			}
			continue
		}
		clear(acc)
		clear(diff)
		any := false
		for s := 0; s < cvSubsamples; s++ {
			sy := top + (float64(s)+0.5)/cvSubsamples
			xs = xs[:0]
			for _, i := range active {
				e := &edges[i]
				if sy >= e.y0 && sy < e.y1 {
					x := e.x0 + (sy-e.y0)*(e.x1-e.x0)/(e.y1-e.y0)
					xs = append(xs, xing{x - ox, e.dir})
				}
			}
			if len(xs) < 2 {
				continue
			}
			// Insertion sort: there are few crossings, mostly in order.
			for j := 1; j < len(xs); j++ {
				for k := j; k > 0 && xs[k].x < xs[k-1].x; k-- {
					xs[k], xs[k-1] = xs[k-1], xs[k]
				}
			}
			wind := 0
			for j := 0; j < len(xs)-1; j++ {
				wind += xs[j].dir
				inside := wind != 0
				if evenOdd {
					inside = wind&1 != 0
				}
				if !inside {
					continue
				}
				xa, xb := math.Max(xs[j].x, 0), math.Min(xs[j+1].x, float64(w))
				if xb <= xa {
					continue
				}
				any = true
				ia, ib := int(xa), int(xb)
				if ia == ib {
					acc[ia] += float32(xb-xa) * inv
					continue
				}
				acc[ia] += float32(float64(ia+1)-xa) * inv
				diff[ia+1] += inv
				diff[ib] -= inv
				if ib < w {
					acc[ib] += float32(xb-float64(ib)) * inv
				}
			}
		}
		if !any {
			continue
		}
		run := float32(0)
		line := cov[(row-r.Min.Y)*w:]
		for x := 0; x < w; x++ {
			run += diff[x]
			v := run + acc[x]
			if v > 1 {
				v = 1
			}
			if v > 0 {
				line[x] = v
			}
		}
	}
	return cov
}

// randomPolys returns shapes as canvas draws them, and others.
func randomPolys(r *rand.Rand) [][]vec {
	at := func() vec { return vec{r.Float64()*80 - 15, r.Float64()*60 - 12} }
	switch r.IntN(6) {
	case 0: // any polygons
		var out [][]vec
		for range 1 + r.IntN(4) {
			var p []vec
			for range r.IntN(9) {
				p = append(p, at())
			}
			out = append(out, p)
		}
		return out
	case 1: // on whole and half pixels and sample lines
		p := make([]vec, 3+r.IntN(5))
		for i := range p {
			p[i] = vec{float64(r.IntN(120))/2 - 5, float64(r.IntN(1600)) / 32}
		}
		return [][]vec{p}
	case 2: // a rectangle
		a, b := at(), at()
		return [][]vec{{a, {b.x, a.y}, b, {a.x, b.y}}}
	case 3: // a disc
		c, rad, n := at(), r.Float64()*20, 8+r.IntN(40)
		p := make([]vec, n)
		for i := range p {
			s, co := math.Sincos(2 * math.Pi * float64(i) / float64(n))
			p[i] = vec{c.x + rad*co, c.y + rad*s}
		}
		return [][]vec{p}
	case 4: // extremes
		return [][]vec{{at(), {math.NaN(), 3}, at(), {1e30, 20}, {-1e30, math.Inf(1)}, at(), at()}}
	}
	l := polyline{closed: r.IntN(2) == 0}
	for range 2 + r.IntN(40) {
		l.pts = append(l.pts, at())
	}
	return strokeOutline([]polyline{l}, cvStrokeStyle{width: r.Float64() * 5, cap: []string{"butt", "round", "square"}[r.IntN(3)],
		join: []string{"miter", "round", "bevel"}[r.IntN(3)], miterLimit: 10}, 0.05)
}

func TestRasterize(t *testing.T) {
	for seed := range uint64(4000) {
		r := rand.New(rand.NewPCG(seed, 3))
		polys, evenOdd := randomPolys(r), r.IntN(3) == 0
		in := polysBounds(polys).Intersect(image.Rect(r.IntN(10)-5, r.IntN(10)-5, 20+r.IntN(40), 10+r.IntN(40)))
		want, got := rasterizeSlow(polys, evenOdd, in), rasterize(polys, evenOdd, in)
		if exact, ok := rasterizeExact(polys, in); ok { // (TestRasterizeExact)
			exact.release()
			continue
		}
		if len(want) != len(got.a) {
			t.Fatalf("seed %d: %d pixels, want %d", seed, len(got.a), len(want))
		}
		for i, v := range want {
			if d := math.Abs(float64(got.a[i] - v)); d > 1e-5 {
				t.Fatalf("seed %d: coverage %v at %d,%d of %v, want %v", seed, got.a[i], i%in.Dx(), i/in.Dx(), in, v)
			}
			if x, y := i%in.Dx(), i/in.Dx(); got.a[i] != 0 && (x < int(got.span[2*y]) || x >= int(got.span[2*y+1])) {
				t.Fatalf("seed %d: covered %d,%d outside of its row's span %v", seed, x, y, got.span[2*y:2*y+2])
			}
		}
		got.release()
	}
}

// drawCover draws what draw does with a layer of the same coverage.
func TestDrawCover(t *testing.T) {
	for seed := range uint64(600) {
		r := rand.New(rand.NewPCG(seed, 5))
		surfaces := [2]*cvSurface{{}, {}}
		for _, s := range surfaces {
			s.opaque = seed%5 == 0
			s.resize(48, 40)
			s.alloc()
		}
		for i := range surfaces[0].img.Pix {
			v := uint8(0)
			if a := surfaces[0].img.Pix[i&^3+3]; i&3 == 3 {
				v = uint8(r.IntN(256))
			} else if a > 0 {
				v = uint8(r.IntN(int(a) + 1))
			}
			surfaces[0].img.Pix[i], surfaces[1].img.Pix[i] = v, v
		}
		for range 3 {
			st := &cvState{alpha: []float64{1, 1, 0.4}[r.IntN(3)], op: []int{0, 0, 0, 3, 4, 7, 8, 11, 15, 1, 9}[r.IntN(11)]}
			if r.IntN(3) == 0 {
				st.clip = &cvClip{w: 48, h: 40, a: make([]float32, 48*40)}
				for i := range st.clip.a {
					st.clip.a[i] = []float32{0, 1, 1, 0.3}[r.IntN(4)]
				}
			}
			a := []float32{1, 1, 0.5}[r.IntN(3)]
			p := &cvPaint{kind: 0, col: [4]float32{r.Float32() * a, r.Float32() * a, r.Float32() * a, a}}
			polys := randomPolys(r)
			cov := rasterize(polys, false, polysBounds(polys).Intersect(surfaces[0].bounds()))
			surfaces[0].drawCover(&cov, p, st)
			surfaces[1].draw(paintLayer(&cov, p), st)
			if !slices.Equal(surfaces[0].img.Pix, surfaces[1].img.Pix) {
				t.Fatalf("seed %d: operator %d, alpha %v, paint %v: other pixels", seed, st.op, st.alpha, p.col)
			}
		}
	}
}

func BenchmarkCanvasPoint(b *testing.B) { // a point of a scatter chart: a disc with an outline
	const k = 0.5522847498
	disc := func(x, y, r float64) []cvSub {
		s := cvSub{start: vec{x + r, y}, closed: true}
		for i := range 4 {
			sn, cs := math.Sincos(float64(i) * math.Pi / 2)
			at := func(u, v float64) vec { return vec{x + r*(u*cs-v*sn), y + r*(u*sn+v*cs)} }
			s.segs = append(s.segs, cvSeg{cubic: true, p: [3]vec{at(1, k), at(k, 1), at(0, 1)}})
		}
		return []cvSub{s}
	}
	s := &cvSurface{}
	s.resize(800, 400)
	st := &cvState{alpha: 1, m: identity6, stroke: cvStrokeStyle{width: 1, cap: "butt", join: "miter", miterLimit: 10}}
	fill, line := &cvPaint{col: [4]float32{0.2, 0.1, 0, 0.5}}, &cvPaint{col: [4]float32{0, 0, 1, 1}}
	b.ReportAllocs()
	for i := range b.N {
		subs := disc(20+float64(i%700)+0.3, 20+float64(i%350)+0.7, 3)
		s.fillPolys(devicePolys(subs, identity6), false, fill, st)
		s.fillPolys(strokePolys(subs, identity6, st), false, line, st)
	}
}

func BenchmarkCanvasPolyline(b *testing.B) { // the line of a time series
	sub := cvSub{start: vec{0, 200}}
	r := rand.New(rand.NewPCG(1, 1))
	for i := range 2000 {
		sub.segs = append(sub.segs, cvSeg{p: [3]vec{{float64(i) * 0.4, 200 + 80*math.Sin(float64(i)/90) + r.Float64()*30}}})
	}
	s := &cvSurface{}
	s.resize(800, 400)
	st := &cvState{alpha: 1, m: identity6, stroke: cvStrokeStyle{width: 1.5, cap: "butt", join: "miter", miterLimit: 10}}
	line := &cvPaint{col: [4]float32{0, 0, 1, 1}}
	b.ReportAllocs()
	for range b.N {
		s.fillPolys(strokePolys([]cvSub{sub}, identity6, st), false, line, st)
	}
}

// Simple shapes are computed from areas: with many more sample lines the
// general algorithm gets near that.
func TestRasterizeExact(t *testing.T) {
	exact, rings := 0, 0
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 9))
		at := func() vec { return vec{r.Float64()*30 + 3, r.Float64()*20 + 3} }
		var polys [][]vec
		convex := func() []vec {
			switch r.IntN(4) {
			case 0: // a rectangle, on whole pixels or not
				a, b := at(), at()
				if r.IntN(2) == 0 {
					a, b = vec{math.Floor(a.x), math.Floor(a.y)}, vec{math.Ceil(b.x), math.Ceil(b.y)}
				}
				return []vec{a, {b.x, a.y}, b, {a.x, b.y}}
			case 1:
				return []vec{at(), at(), at()}
			}
			c, rx, ry, n, turn := at(), r.Float64()*12, r.Float64()*12, 3+r.IntN(30), r.Float64()*7
			p := make([]vec, n)
			for i := range p {
				s, co := math.Sincos(turn + 2*math.Pi*float64(i)/float64(n))
				p[i] = vec{c.x + rx*co, c.y + ry*s}
			}
			if r.IntN(2) == 0 {
				slices.Reverse(p)
			}
			return p
		}
		p := convex()
		if r.IntN(3) == 0 {
			polys = [][]vec{p}
		} else {
			st := cvStrokeStyle{width: r.Float64() * 4, cap: "butt", join: "miter", miterLimit: 10}
			polys = strokeOutline([]polyline{{pts: p, closed: true}}, st, 0.05)
			if len(polys) == 2 {
				rings++
				// as the segments and joins that it is made of
				var parts [][]vec
				for i := range p {
					l := []vec{p[i], p[(i+1)%len(p)], p[(i+2)%len(p)]}
					parts = append(parts, strokeOutline([]polyline{{pts: l}}, st, 0.05)...)
				}
				in := polysBounds(polys).Intersect(image.Rect(0, 0, 40, 30))
				want, got := rasterizeScaled(parts, in), rasterizeScaled(polys, in)
				for i := range want {
					if d := math.Abs(float64(want[i] - got[i])); d > 0.004 {
						t.Fatalf("seed %d: the ring %v covers %v at %d, its parts %v", seed, polys, got[i], i, want[i])
					}
				}
			}
		}
		in := polysBounds(polys).Inset(-r.IntN(2))
		cov, ok := rasterizeExact(polys, in)
		if !ok {
			continue
		}
		exact++
		want := rasterizeScaled(polys, in)
		for i, v := range want {
			if d := math.Abs(float64(cov.a[i] - v)); d > 0.004 {
				t.Fatalf("seed %d: %v covers %v at %d,%d of %v, want %v", seed, polys, cov.a[i], i%in.Dx(), i/in.Dx(), in, v)
			}
			if x, y := i%in.Dx(), i/in.Dx(); cov.a[i] != 0 && (x < int(cov.span[2*y]) || x >= int(cov.span[2*y+1])) {
				t.Fatalf("seed %d: covered %d,%d outside of its row's span %v", seed, x, y, cov.span[2*y:2*y+2])
			}
		}
		cov.release()
	}
	if exact < 2000 || rings < 800 {
		t.Errorf("only %d exact shapes, %d rings", exact, rings)
	}
	for _, p := range [][]vec{
		{{0, 0}, {9, 0}, {9, 9}, {4, 3}},                         // a dent
		{{0, 0}, {9, 9}, {9, 0}, {0, 9}},                         // a cross
		{{5, 0}, {8, 9}, {0, 3}, {10, 3}, {2, 9}},                // a star
		{{0, 0}, {9, 0}, {9, 9}, {0, 9}, {0, 0}, {9, 0}, {9, 9}}, // more than once
		{{0, 0}, {9, 0}}, {{0, 0}, {9, 9}, {4, 4}}, {{1, 1}, {1, 1}}, // flat
		{{0, 0}, {math.NaN(), 0}, {9, 9}}, {{0, 0}, {math.Inf(1), 0}, {9, 9}},
	} {
		if convexTurn(p) != 0 {
			t.Errorf("%v is not convex", p)
		}
	}
}

// rasterizeScaled is the nonzero coverage in r, of 40 times as many rows.
func rasterizeScaled(polys [][]vec, r image.Rectangle) []float32 {
	const k = 40
	tall := make([][]vec, len(polys))
	for i, p := range polys {
		for _, v := range p {
			tall[i] = append(tall[i], vec{v.x, v.y * k})
		}
	}
	w := r.Dx()
	a := rasterizeSlow(tall, false, image.Rect(r.Min.X, r.Min.Y*k, r.Max.X, r.Max.Y*k))
	out := make([]float32, w*r.Dy())
	for i, v := range a {
		out[i/w/k*w+i%w] += v / k
	}
	return out
}
