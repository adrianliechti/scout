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
	return new(cvGeometry).strokeOutline([]polyline{l}, cvStrokeStyle{width: r.Float64() * 5, cap: []string{"butt", "round", "square"}[r.IntN(3)],
		join: []string{"miter", "round", "bevel"}[r.IntN(3)], miterLimit: 10}, 0.05)
}

func TestRasterize(t *testing.T) {
	for seed := range uint64(4000) {
		r := rand.New(rand.NewPCG(seed, 3))
		polys, evenOdd := randomPolys(r), r.IntN(3) == 0
		in := polysBounds(polys).Intersect(image.Rect(r.IntN(10)-5, r.IntN(10)-5, 20+r.IntN(40), 10+r.IntN(40)))
		want, got := rasterizeSlow(polys, evenOdd, in), cvShape{polys: polys}.rasterize(evenOdd, in)
		if exact, ok := rasterizeExact(polys, in); ok { // (TestRasterizeExact)
			exact.release()
			got.release()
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

func TestStrokeStrip(t *testing.T) {
	st := cvStrokeStyle{width: 2, cap: "square", join: "bevel", miterLimit: 10}
	for _, pts := range [][]vec{
		{{50, 27}, {60, 17}, {59, 18}},   // nearly zero 1+dot at a reversal
		{{0, 2}, {10, 2}, {10.2, 2.06}},  // inside corner past the end cap
		{{0, 0}, {5, 0}, {5, 1}, {3, 1}}, // overlapping joins
	} {
		if new(cvGeometry).strokeStrip(pts, st) {
			t.Fatalf("need separate joins for %v", pts)
		}
	}
	// Compare the continuous outline with the union of the original
	// rectangles and joins, including square caps and clipped strokes.
	rnd := rand.New(rand.NewPCG(12, 49))
	in := image.Rect(0, 0, 56, 48)
	strips := 0
	for i := range 800 {
		pts := []vec{{rnd.Float64() * 48, rnd.Float64() * 48}}
		dir := rnd.Float64() * 2 * math.Pi
		for range 1 + i%8 {
			dir += rnd.Float64()*2 - 1
			sn, cs := math.Sincos(dir)
			pts = append(pts, pts[len(pts)-1].add(vec{cs, sn}.mul(1+rnd.Float64()*14)))
		}
		st.width = 0.2 + rnd.Float64()*9
		st.cap = []string{"square", "butt"}[i%2]
		st.join = []string{"miter", "bevel"}[(i/2)%2]
		st.miterLimit = 1 + rnd.Float64()
		g := new(cvGeometry)
		if !g.strokeStrip(pts, st) {
			continue
		}
		strips++
		var pieces cvGeometry
		pieces.strokePieces([]polyline{{pts: pts}}, st, cvTol)
		want, got := pieces.rasterize(false, in), g.rasterize(false, in)
		for k, v := range want.a {
			if d := math.Abs(float64(v - got.a[k])); d > 1e-5 {
				t.Fatalf("case %d pixel %d: strip coverage %v, parts %v", i, k, got.a[k], v)
			}
		}
		want.release()
		got.release()
	}
	if strips < 200 {
		t.Fatalf("only %d continuous strokes", strips)
	}
}

// A full-canvas clip leaves every pixel unchanged but goes through
// coverage and compositing even for pixel-aligned rectangles.
func TestCanvasPixelRect(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>")
	got := eval(t, p, `(() => {
		function draw(opaque, clip) {
			const c = document.createElement("canvas");
			c.width = 22; c.height = 18;
			const ctx = c.getContext("2d", {alpha: !opaque});
			if (clip) { ctx.rect(-.5,-.5,23,19); ctx.clip(); }
			ctx.fillStyle = "#e4723a"; ctx.fillRect(-4,0,30,18);
			ctx.clearRect(0,3,22,2);
			ctx.clearRect(12,11,-7,-4);
			ctx.setTransform(0,1,-2,0,20,3);
			ctx.fillStyle = "#176bce"; ctx.fillRect(1,1,3,5);
			ctx.clearRect(2,1,1,4);
			ctx.setTransform(1,0,0,1,.3,.5);
			ctx.fillRect(1,13,8,7);
			ctx.clearRect(4,14,10,2);
			return ctx.getImageData(0,0,22,18).data.join();
		}
		return [true,false].every(opaque => draw(opaque,false) === draw(opaque,true));
	})()`)
	if got != "true" {
		t.Fatalf("rectangle pixels with and without a full clip: %s", got)
	}
}

// A clip keeps no more than its bounds, which also limit what is drawn: it
// does the same as one whose bounds are the whole canvas.
func TestCanvasClipBounds(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>")
	got := eval(t, p, `(() => {
		let seed = 1;
		const rnd = n => (seed = seed * 48271 % 2147483647) % n;
		const im = document.createElement("canvas");
		im.width = im.height = 16;
		const ix = im.getContext("2d");
		ix.fillStyle = "#2a8"; ix.fillRect(0, 0, 16, 9); ix.fillStyle = "#d4309080"; ix.fillRect(5, 4, 11, 12);
		const ops = ["source-over", "source-over", "source-over", "copy", "source-in", "destination-atop", "destination-out", "multiply", "lighter"];
		const bad = [];
		for (let i = 0; i < 400; i++) {
			const at = seed, wide = [];
			for (const whole of [false, true]) {
				seed = at;
				const c = document.createElement("canvas");
				c.width = 60; c.height = 50;
				const x = c.getContext("2d", {alpha: rnd(4) > 0, colorType: rnd(5) ? "unorm8" : "float16"});
				x.fillStyle = "#ddd8"; x.fillRect(3, 3, 50, 44);
				const line = new Path2D("M5 7L55 41L20 45");
				for (let k = 0; k < 14; k++) {
					switch (rnd(12)) {
					case 0: x.save(); break;
					case 1: x.restore(); break;
					case 2: case 3: {
						const part = rnd(2) ? 0 : rnd(10) / 10, w = 10 + rnd(50), h = 10 + rnd(40);
						x.beginPath();
						const round = !rnd(4);
						if (round) x.arc(30, 25, 8 + rnd(20), 0, 7); else x.rect(rnd(30) - 5 + part, rnd(25) - 5, w, h);
						// (a line covers nothing; two polygons are sampled, one isn't)
						if (whole) { x.moveTo(0, 0); x.lineTo(60, 50); x.closePath(); }
						else if (round || part) { x.moveTo(30, 25); x.lineTo(31, 26); x.closePath(); }
						x.clip(rnd(2) ? "evenodd" : "nonzero");
						break;
					}
					case 4: x.globalCompositeOperation = ops[rnd(ops.length)]; break;
					case 5: x.shadowColor = rnd(2) ? "#0008" : "transparent"; x.shadowBlur = rnd(7); x.shadowOffsetX = rnd(30) - 15; break;
					case 6: x.fillStyle = ["#e41", "#17c", "#1a37"][rnd(3)]; x.fillRect(rnd(40) - 4, rnd(30) - 4, rnd(60), rnd(40)); break;
					case 7: x.clearRect(rnd(30), rnd(30) + rnd(2) / 2, rnd(40), 9); break;
					case 8: x.drawImage(im, rnd(30), rnd(30), 25, 20); break;
					case 9: x.lineWidth = 4; for (let j = rnd(4); j >= 0; j--) x.stroke(line); break;
					case 10: x.globalAlpha = rnd(2) ? 1 : .5; x.font = "20px sans-serif"; x.fillText("clip", rnd(30), 10 + rnd(40)); break;
					case 11: x.beginPath(); x.ellipse(rnd(60), rnd(50), 20, 12, 1, 0, 7); x.fill(); break;
					}
				}
				wide.push(x.getImageData(0, 0, 60, 50).data);
			}
			const ink = (d, k) => k % 4 == 3 ? d[k] : d[k] * d[k | 3] / 255;
			const n = wide[0].reduce((n, v, k) => n + (Math.abs(ink(wide[0], k) - ink(wide[1], k)) > 2), 0);
			if (n) bad.push(i + ": " + n);
		}
		return bad.join();
	})()`)
	if got != "" {
		t.Fatalf("clips differ from those over the whole canvas: %s", got)
	}
}

// What is off the canvas or the clip casts its shadow into it, and an
// operator that clears what a source doesn't cover does so for a shadow
// that is elsewhere (all as in Chrome).
func TestCanvasShadowOutside(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><script>
		function draw(f, at) {
			const x = document.createElement("canvas").getContext("2d");
			x.shadowColor = "#000";
			f(x);
			return at.map(at => x.getImageData(at, 20, 1, 1).data.join("/")).join(" ");
		}
		const alphas = s => s.split(" ").map(s => +s.split("/")[3]);
		const falls = (a, from) => Math.abs(a[0] - from) < 4 && a.every((v, i) => !i || v < a[i - 1]) && a.at(-1) > 0;
	</script>`)
	for _, test := range []struct{ expr, want string }{
		{`falls(alphas(draw(x => { x.shadowBlur = 12; x.fillRect(-30, 5, 28, 30) }, [0, 2, 4, 8])), 85)`, "true"},
		{`falls(alphas(draw(x => { x.rect(10, 0, 30, 40); x.clip(); x.shadowBlur = 12; x.fillRect(-20, 5, 28, 30) }, [10, 12, 14, 18])), 85)`, "true"},
		{`["copy", "destination-atop", "source-in", "destination-in", "source-out"].map(op => draw(x => {
			x.fillStyle = "#00f8"; x.fillRect(0, 0, 40, 40);
			x.globalCompositeOperation = op; x.shadowOffsetX = -500;
			x.fillStyle = "#f008"; x.fillRect(10, 10, 20, 20);
		}, [5, 20])).join()`, "0/0/0/0 255/0/0/136,0/0/0/0 255/0/0/136,0/0/0/0 0/0/0/0,0/0/0/0 0/0/0/0,0/0/0/0 255/0/0/136"},
	} {
		if got := eval(t, p, test.expr); got != test.want {
			t.Errorf("%s = %s, want %s", test.expr, got, test.want)
		}
	}
}

// The regions of most clips keep a few rows.
func TestCanvasClipRows(t *testing.T) {
	rect := func(x0, y0, x1, y1 float64) cvShape {
		return cvShape{polys: [][]vec{{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}}}
	}
	a := newClip(100, 80, rect(10.5, 5, 90, 70.25), false, nil)
	b := newClip(100, 80, rect(20, 0, 200, 60.5), false, a)
	c := newClip(100, 80, rect(20, 10, 80, 50), false, b)
	for i, test := range []struct {
		cl   *cvClip
		r    image.Rectangle
		kept int
	}{
		{a, image.Rect(10, 5, 90, 71), 2},
		{b, image.Rect(20, 5, 90, 61), 1},
		{c, image.Rect(20, 10, 80, 50), 0},
		{newClip(100, 80, rect(200, 0, 300, 50), false, a), image.Rectangle{}, 0},
	} {
		if test.cl.r != test.r || len(test.cl.a) != test.kept*test.r.Dx() || test.cl.whole() != (test.kept == 0) {
			t.Errorf("region %d is in %v, with %d values", i, test.cl.r, len(test.cl.a))
		}
	}
	if v := a.row(10, 5)[0]; v != .5 {
		t.Errorf("coverage at the left edge = %v", v)
	}
	if v := a.row(10, 70); v[0] != .125 || v[1] != .25 {
		t.Errorf("coverage at the bottom edge = %v, %v", v[0], v[1])
	}
	if v := b.row(30, 60)[0]; v != .5 || b.row(30, 59) != nil {
		t.Errorf("coverage of the region they share = %v", v)
	}
}

// A stroke drawn again and again within a clip is whole without it.
func TestCanvasStrokeCacheClip(t *testing.T) {
	c := &Context{docState: new(docState)}
	p := cvPaint{col: [4]float32{0, 0, 0, 1}}
	draw := func(s *cvSurface, clip *cvClip) {
		g := newGeometry()
		defer g.release()
		g.commands = append(g.commands[:0], cvMove, 1, 4, cvLine, 59, 12)
		st := cvState{m: identity6, alpha: 1, stroke: cvStrokeStyle{width: 3, cap: "square", join: "bevel", miterLimit: 10}, clip: clip}
		c.strokePath(s, g, identity6, &p, &st)
	}
	want, got := &cvSurface{w: 60, h: 20}, &cvSurface{w: 60, h: 20}
	draw(want, nil)
	c = &Context{docState: new(docState)}
	for range 3 {
		draw(&cvSurface{w: 60, h: 20}, &cvClip{w: 60, h: 20, r: image.Rect(10, 0, 20, 20)})
	}
	draw(got, nil)
	if !slices.Equal(got.display().Pix, want.display().Pix) {
		t.Fatal("a stroke cached within a clip lacks what was outside")
	}
}

func TestCanvasStrokeCache(t *testing.T) {
	c := &Context{docState: new(docState)}
	path := []float64{cvMove, 1, 4, cvCubic, 3, 27, 28, 17, 39, 42, cvLine, 59, 12}
	for i := range 12 {
		st := cvState{m: identity6, alpha: 1, stroke: cvStrokeStyle{width: 3, cap: "square", join: "bevel", miterLimit: 10}}
		m, d := identity6, slices.Clone(path)
		w, h := 52, 48
		switch i {
		case 2:
			st.clip = &cvClip{w: w, h: h, r: image.Rect(0, 0, w, h), rows: make([]int32, h), a: make([]float32, w*h)}
			for y := range st.clip.rows {
				st.clip.rows[y] = int32(y * w)
			}
			for j := range st.clip.a {
				st.clip.a[j] = float32(j%4) / 3
			}
			st.alpha = .7
		case 3:
			st.stroke.width = 7
		case 4:
			st.m[3] = 1.7
		case 5:
			m[4] = 5
		case 6:
			d[4] += 7
		case 7:
			st.stroke.dash = []float64{3, 4}
		case 8:
			st.shadow, st.shadowX = [4]float64{0, 0, 0, 1}, -8
		case 9:
			w = 64
		case 10:
			st.op = cvOps["copy"]
		}
		p := cvPaint{col: [4]float32{float32(i) / 12, .4, .9, 1}}
		want, got := &cvSurface{w: w, h: h, float: i == 11}, &cvSurface{w: w, h: h, float: i == 11}
		g := newGeometry()
		g.commands = append(g.commands[:0], d...)
		c.strokePath(got, g, m, &p, &st)
		if i == 2 && len(g.subs) != 0 {
			t.Fatal("a paint or clip change missed the cached stroke")
		}
		g.release()
		g = newGeometry()
		want.fillPolys(g.strokePolys(g.parse(d), m, &st), false, &p, &st)
		g.release()
		if !slices.Equal(got.display().Pix, want.display().Pix) || !slices.Equal(got.f, want.f) {
			t.Fatalf("case %d: cached and fresh stroke differ", i)
		}
	}
}

func TestCanvasStrokeCacheBudget(t *testing.T) {
	cache := new(cvStrokeCache)
	key := cvStrokeKey{w: 256, h: 256}
	d := []float64{cvMove, 0, 0, cvLine, 256, 256}
	cov := newCover(image.Rect(0, 0, 256, 256))
	defer cov.release()
	for y := range 256 {
		cov.span[2*y+1] = 256
	}
	cache.keep(0, key, d, cov)
	if cache.bytes != 0 {
		t.Fatal("cached an oversized stroke")
	}
	for y := range 256 {
		cov.span[2*y+1] = 128
	}
	for i := range 64 {
		cache.keep(uint64(i), key, d, cov)
	}
	if cache.bytes > cvStrokeBytes || cache.slots[0].stroke == nil || cache.slots[63].stroke != nil {
		t.Fatal("cache exceeded its budget or evicted a recent stroke")
	}
	// Once the old strokes are cold a new path can take their place.
	cache.draws += uint64(len(cache.slots)) + 1
	for range cache.slots {
		cache.keep(64, key, d, cov)
		if cache.slots[64].stroke != nil {
			break
		}
	}
	if cache.bytes > cvStrokeBytes || cache.slots[64].stroke == nil {
		t.Fatal("cache did not reclaim a cold entry")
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
			cov := cvShape{polys: polys}.rasterize(false, polysBounds(polys).Intersect(surfaces[0].bounds()))
			surfaces[0].drawCover(cov, p, st)
			l := paintLayer(cov, p)
			surfaces[1].draw(l, st)
			l.release()
			cov.release()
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
		g := newGeometry()
		s.fillPolys(g.devicePolys(subs, identity6), false, fill, st)
		g.release()
		g = newGeometry()
		s.fillPolys(g.strokePolys(subs, identity6, st), false, line, st)
		g.release()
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
		g := newGeometry()
		s.fillPolys(g.strokePolys([]cvSub{sub}, identity6, st), false, line, st)
		g.release()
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
			polys = new(cvGeometry).strokeOutline([]polyline{{pts: slices.Clone(p), closed: true}}, st, 0.05)
			if len(polys) == 2 {
				rings++
				// as the segments and joins that it is made of
				var parts [][]vec
				for i := range p {
					l := []vec{p[i], p[(i+1)%len(p)], p[(i+2)%len(p)]}
					parts = append(parts, new(cvGeometry).strokeOutline([]polyline{{pts: l}}, st, 0.05)...)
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
