package soft

import (
	"math/rand"
	"testing"
)

// The pixels and samples of triangles are those inside of their edges.
func TestCoverage(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	d := New()
	defer d.Close()
	w := d.workers[0]
	hit := 0
	for n := range 400000 {
		multi := n%2 == 0
		var j job
		j.target = &target{samples: 1}
		j.sampleMask = 15
		if multi {
			j.target.samples = 4
		}
		j.fs = &code{}
		// a window of at most 12 quads, as 16 start the shader
		x0, y0 := rnd.Int31n(300), rnd.Int31n(300)
		x1, y1 := x0+rnd.Int31n(7), y0+rnd.Int31n(5)
		size := []int32{1, 4, 40, 3000}[rnd.Intn(4)] * sub
		grid := []int32{1, sub / 16, sub / 2, sub}[rnd.Intn(4)]
		var p [3][2]int32
		for i := range p {
			p[i] = [2]int32{(x0*sub + 4*sub + rnd.Int31n(2*size) - size) / grid * grid, (y0*sub + 3*sub + rnd.Int31n(2*size) - size) / grid * grid}
		}
		if n%3 == 0 { // a thin one
			p[2] = [2]int32{p[1][0] + rnd.Int31n(sub), p[1][1] + rnd.Int31n(sub)}
		}
		area := int64(p[1][0]-p[0][0])*int64(p[2][1]-p[0][1]) - int64(p[2][0]-p[0][0])*int64(p[1][1]-p[0][1])
		if area == 0 {
			continue
		}
		if area < 0 {
			p[1], p[2] = p[2], p[1]
		}
		var tr triangle
		for i := range 3 {
			s, e := p[(i+1)%3], p[(i+2)%3]
			tr.a[i], tr.b[i] = s[1]-e[1], e[0]-s[0]
			tr.c[i] = -(int64(tr.a[i])*int64(s[0]) + int64(tr.b[i])*int64(s[1]))
			if !(tr.a[i] > 0 || tr.a[i] == 0 && tr.b[i] > 0) {
				tr.c[i]--
			}
		}
		inside := func(x, y int64) bool {
			for i := range 3 {
				if int64(tr.a[i])*x+int64(tr.b[i])*y+tr.c[i] < 0 {
					return false
				}
			}
			return true
		}
		type at struct{ x, y int32 }
		want := map[at]uint32{}
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				q := at{x &^ 1, y &^ 1}
				k := x&1 + 2*(y&1)
				px, py := int64(x)*sub+sub/2, int64(y)*sub+sub/2
				if !multi {
					if inside(px, py) {
						want[q] |= 1 << k
					}
					continue
				}
				for s, o := range samples4 {
					if inside(px+int64(o[0])*sub/16, py+int64(o[1])*sub/16) {
						want[q] |= 1 << (4*k + int32(s))
					}
				}
			}
		}
		w.raster.job, w.raster.n = &j, 0
		w.fill(&tr, x0, y0, x1, y1, multi)
		if w.raster.n != len(want) {
			t.Fatalf("%d: %d quads, want %d: %v in %d,%d to %d,%d, samples %v", n, w.raster.n, len(want), p, x0, y0, x1, y1, multi)
		}
		for i := range w.raster.n {
			q := at{w.raster.x[i], w.raster.y[i]}
			if m := w.raster.mask[i]; m != want[q] {
				t.Fatalf("%d: %x at %v, want %x: %v in %d,%d to %d,%d", n, m, q, want[q], p, x0, y0, x1, y1)
			}
			hit++
		}
	}
	w.raster.job, w.raster.n = nil, 0
	if hit < 100000 {
		t.Errorf("only %d quads hit", hit)
	}
}
