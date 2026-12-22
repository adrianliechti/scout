package paint

import (
	"image"
	"math/rand"
	"testing"

	"golang.org/x/image/vector"
)

// The mask of a shadow is that of its whole shape blurred, though it is
// made of a smaller one.
func TestShadowMask(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	for i := range 400 {
		p := &painter{sh: &shared{}, rz: vector.NewRasterizer(1, 1)}
		num := func(m float64) float64 {
			v := rnd.Float64() * m
			if rnd.Intn(2) == 0 {
				v = float64(int(v))
			}
			return v
		}
		r := frect{x0: num(80) - 20, y0: num(80) - 20}
		r.x1, r.y1 = r.x0+1+num(260), r.y0+1+num(200)
		var rad radii
		for k := range rad {
			if rnd.Intn(3) > 0 {
				rad[k] = [2]float64{min(num(40), r.w()/2), min(num(40), r.h()/2)}
			}
		}
		sigma := num(14)
		area := image.Rect(0, 0, 20+rnd.Intn(200), 20+rnd.Intn(200)).Add(image.Pt(rnd.Intn(150)-60, rnd.Intn(150)-60))
		got := p.shadowMask(area, r, rad, sigma)

		b := r.snap().Inset(-60)
		want := p.roundedMask(b, r, rad)
		blurAlpha(want, sigma)
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				g, w := int(got.AlphaAt(x, y).A), int(want.AlphaAt(x, y).A)
				if d := g - w; d < -1 || d > 1 {
					t.Fatalf("%d: shape %v radii %v sigma %.2f: %d at (%d, %d) of %v, want %d", i, r, rad, sigma, g, x, y, area, w)
				}
			}
		}
	}
}
