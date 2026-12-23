package paint

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"testing"

	"golang.org/x/image/vector"
)

// Dashed lines painted in tiles are those painted at once, though each tile
// draws its own dashes only.
func TestDashesInTiles(t *testing.T) {
	black := color.NRGBA{A: 255}
	paint := func(img *image.RGBA, o frect, w float64, dotted, round bool) {
		p := &painter{rz: new(vector.Rasterizer), alpha: 1, s: 1, sh: &shared{}}
		if round {
			var pa path
			pa.dashedRing(o.inset(w/2, w/2, w/2, w/2), radii{{20, 20}, {30, 15}, {20, 20}, {5, 5}}, w, dotted, false, img.Bounds())
			p.fillPath(img, &pa, black)
			return
		}
		p.dashedRect(img, o, [4]float64{w, w, w, w}, [4]bool{dotted, dotted, dotted, dotted}, black)
	}
	for _, w := range []float64{1, 2, 3, 4, 7.5, 16} {
		for i, o := range []frect{{10, 20, 190, 900}, {-300, -50, 170, 440.5}, {20, 30, 50, 60}, {5, 5, 5 + 2*w, 5 + 3*w}} {
			for style := range 4 {
				whole := image.NewRGBA(image.Rect(0, 0, 200, 1000))
				tiles := image.NewRGBA(whole.Rect)
				paint(whole, o, w, style&1 != 0, style&2 != 0)
				for y := 0; y < 1000; y += 70 {
					paint(tiles.SubImage(image.Rect(0, y, 200, y+70)).(*image.RGBA), o, w, style&1 != 0, style&2 != 0)
				}
				for i, v := range whole.Pix {
					if math.Abs(float64(v)-float64(tiles.Pix[i])) > 4 { // (the rasterizer rounds)
						t.Fatalf("%v wide, box %v, style %d: %d ≠ %d at %d, %d", w, o, style, tiles.Pix[i], v, i/4%200, i/800)
					}
				}
				if i < 3 && bytes.Count(whole.Pix, []byte{0}) == len(whole.Pix) {
					t.Fatalf("%v wide, box %v, style %d: nothing painted", w, o, style)
				}
			}
		}
	}
	var pa path
	pa.dashedLine(frect{0, 0, 5, 50000}, false, true, image.Rect(0, 1000, 100, 1100))
	if n := len(pa.ops); n > 200 {
		t.Errorf("%d operations for the dots that show", n)
	}
}
